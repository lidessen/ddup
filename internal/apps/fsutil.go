package apps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type osCmdRunner struct{}

func (osCmdRunner) Run(ctx context.Context, name string, args []string, env []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func defaultRunner(r CmdRunner) CmdRunner {
	if r != nil {
		return r
	}
	return osCmdRunner{}
}

func nowFunc(fn func() time.Time) time.Time {
	if fn != nil {
		return fn()
	}
	return time.Now()
}

// runXcrunSimctl invokes `xcrun simctl ...` with automatic fallback to
// /Applications/Xcode.app when xcode-select points to CommandLineTools.
func runXcrunSimctl(ctx context.Context, runner CmdRunner, args []string) ([]byte, []byte, error) {
	stdout, stderr, err := runner.Run(ctx, "xcrun", append([]string{"simctl"}, args...), nil)
	if err == nil || runtime.GOOS != "darwin" || os.Getenv("DEVELOPER_DIR") != "" {
		return stdout, stderr, err
	}
	const xcodeDevDir = "/Applications/Xcode.app/Contents/Developer"
	if _, statErr := os.Stat(filepath.Join(xcodeDevDir, "usr", "bin", "simctl")); statErr != nil {
		return stdout, stderr, err
	}
	return runner.Run(ctx, "xcrun", append([]string{"simctl"}, args...), []string{"DEVELOPER_DIR=" + xcodeDevDir})
}

// batchMDLS queries one Spotlight metadata attribute across many paths in a
// single `mdls -name <attr> -raw -nullMarker "(null)"` invocation.
func batchMDLS(ctx context.Context, runner CmdRunner, attr string, paths []string) map[string]string {
	result := make(map[string]string, len(paths))
	if runtime.GOOS != "darwin" || len(paths) == 0 {
		return result
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	args := make([]string, 0, len(paths)+5)
	args = append(args, "-name", attr, "-raw", "-nullMarker", "(null)")
	args = append(args, paths...)
	stdout, _, err := runner.Run(tctx, "mdls", args, nil)
	if err != nil && len(stdout) == 0 {
		return result
	}
	parts := bytes.Split(stdout, []byte{0})
	if len(parts) != len(paths) {
		return result
	}
	for i, p := range paths {
		val := strings.TrimSpace(string(parts[i]))
		if val != "" && val != "(null)" {
			result[p] = val
		}
	}
	return result
}

// parseMDLSDate parses macOS `mdls` timestamps such as "2026-12-27 08:06:05 +0000".
func parseMDLSDate(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" || s == "(null)" {
		return time.Time{}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05 -0700",
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func parseMDLSInt(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" || s == "(null)" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// pathDiskSize computes allocated disk bytes for a file or directory on the
// same filesystem device, deduplicating hardlinks.
func pathDiskSize(ctx context.Context, root string) int64 {
	fi, err := os.Lstat(root)
	if err != nil {
		return 0
	}
	if !fi.IsDir() {
		return allocatedFileBytes(fi)
	}
	rootDev, hasRootDev := statDevice(fi)
	seen := make(map[inodeKey]struct{})
	var total int64
	_ = filepath.WalkDir(root, func(current string, d fs.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if current != root && d.IsDir() && hasRootDev {
			if info, ierr := d.Info(); ierr == nil {
				if dev, ok := statDevice(info); ok && dev != rootDev {
					return filepath.SkipDir
				}
			}
		}
		if d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if id, ok := hardlinkIdentity(info); ok {
			if _, dup := seen[id]; dup {
				return nil
			}
			seen[id] = struct{}{}
		}
		total += allocatedFileBytes(info)
		return nil
	})
	return total
}

// newestBinAccess inspects executable files under dir (such as Cellar/<pkg>/<ver>/bin
// or mise/installs/<tool>/<ver>/bin) and returns the newest access time.
func newestBinAccess(dirs ...string) (time.Time, string) {
	var best time.Time
	source := ""
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			info, err := os.Stat(filepath.Join(dir, de.Name()))
			if err != nil {
				continue
			}
			if at := fileAccessTime(info); !at.IsZero() && at.After(best) {
				best = at
				source = "atime"
			}
		}
	}
	return best, source
}

// fileLastUsed returns the access time (or mtime fallback) for a single file.
func fileLastUsed(path string) (time.Time, string) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, ""
	}
	at := fileAccessTime(info)
	mt := info.ModTime()
	if !at.IsZero() && !at.Before(mt) {
		return at, "atime"
	}
	if !mt.IsZero() {
		return mt, "mtime"
	}
	return time.Time{}, ""
}

// expandHomePath expands ~ or $HOME prefixes using homeDir.
func expandHomePath(homeDir, raw string) string {
	p := strings.TrimSpace(raw)
	switch {
	case p == "~" || p == "$HOME" || p == "${HOME}":
		return homeDir
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(homeDir, p[2:])
	case strings.HasPrefix(p, "$HOME/"):
		return filepath.Join(homeDir, p[len("$HOME/"):])
	case strings.HasPrefix(p, "${HOME}/"):
		return filepath.Join(homeDir, p[len("${HOME}/"):])
	default:
		return p
	}
}

// slugID converts a human name into a lowercase kebab-case token for stable IDs.
func slugID(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '@' || r == '.' || r == '_' || r == '+':
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// moveToTrash moves target into trashDir using a collision-safe unique name.
func moveToTrash(target, trashDir string) (string, error) {
	if trashDir == "" {
		return "", errors.New("apps: trash directory is empty")
	}
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return "", fmt.Errorf("create trash directory %q: %w", trashDir, err)
	}
	base := filepath.Base(target)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = base
		ext = ""
	}
	dest := filepath.Join(trashDir, base)
	for n := 1; n <= 10000; n++ {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			break
		}
		dest = filepath.Join(trashDir, fmt.Sprintf("%s %d%s", stem, n, ext))
	}
	if err := os.Rename(target, dest); err != nil {
		return "", fmt.Errorf("move %q to trash %q: %w", target, dest, err)
	}
	return dest, nil
}
