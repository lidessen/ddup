package primitives

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// moveToTrash moves target into the configured Trash directory using a
// collision-safe Finder-like unique name. Cross-device moves fall back to a
// copy-then-remove that preserves symlinks, modes, and directory structure.
func (p *fsPrimitive) moveToTrash(ctx context.Context, target string) (string, error) {
	trashDirRaw := p.deps.TrashDir
	if strings.TrimSpace(trashDirRaw) == "" {
		home := p.deps.HomeDir
		if home == "" {
			home = p.deps.Guard.HomeDir()
		}
		trashDirRaw = filepath.Join(home, ".Trash")
	}
	trashDir, err := p.deps.Guard.Expand(trashDirRaw)
	if err != nil {
		return "", fmt.Errorf("primitives: trash directory %q: %w", trashDirRaw, err)
	}
	if err := p.deps.Guard.Check(trashDir); err != nil {
		return "", fmt.Errorf("primitives: trash directory %q: %w", trashDir, err)
	}
	cleanTarget := filepath.Clean(target)
	if cleanTarget == trashDir || strings.HasPrefix(trashDir, cleanTarget+string(os.PathSeparator)) {
		return "", fmt.Errorf("primitives: refusing to trash %q inside trash directory %q", target, trashDir)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return "", fmt.Errorf("primitives: create trash directory %q: %w", trashDir, err)
	}
	dest, err := uniqueTrashDestination(trashDir, filepath.Base(cleanTarget))
	if err != nil {
		return "", err
	}
	if err := os.Rename(cleanTarget, dest); err == nil {
		return dest, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return "", fmt.Errorf("primitives: move %q to trash: %w", target, err)
	}
	// Cross-device: copy fully, then remove the source. The source survives any
	// copy failure, and a partially copied destination is cleaned up.
	if copyErr := copyTree(ctx, cleanTarget, dest); copyErr != nil {
		_ = os.RemoveAll(dest)
		return "", fmt.Errorf("primitives: move %q to trash across devices: %w", target, copyErr)
	}
	if rmErr := os.RemoveAll(cleanTarget); rmErr != nil {
		return "", fmt.Errorf("primitives: remove source %q after cross-device trash copy: %w", target, rmErr)
	}
	return dest, nil
}

// uniqueTrashDestination returns a non-existent destination path like
// "name.ext", "name 2.ext", "name 3.ext", ...
func uniqueTrashDestination(dir, name string) (string, error) {
	candidate := filepath.Join(dir, name)
	_, err := os.Lstat(candidate)
	if errors.Is(err, os.ErrNotExist) {
		return candidate, nil
	}
	if err != nil {
		return "", fmt.Errorf("primitives: inspect trash destination %q: %w", candidate, err)
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; i <= maxCollisionAttempts; i++ {
		candidate = filepath.Join(dir, collisionName(stem, ext, i))
		_, err := os.Lstat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", fmt.Errorf("primitives: inspect trash destination %q: %w", candidate, err)
		}
	}
	return "", fmt.Errorf("primitives: unable to find unique trash destination for %q", name)
}

// copyTree recursively copies src to dst without following symlinks.
func copyTree(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	mode := info.Mode()
	switch {
	case mode&os.ModeSymlink != 0:
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(link, dst)
	case mode.IsDir():
		if err := os.Mkdir(dst, mode.Perm()|0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyTree(ctx, filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
				return err
			}
		}
		_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
		return nil
	case mode.IsRegular():
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
		return nil
	default:
		return fmt.Errorf("unsupported file type %s", mode.Type())
	}
}
