package apps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func scanCLIs(ctx context.Context, opts DiscoverOptions, runner CmdRunner) ([]SoftwareItem, []Diagnostic) {
	var items []SoftwareItem
	var diags []Diagnostic

	npmItems := scanNPMGlobal(ctx, runner)
	items = append(items, npmItems...)

	uvItems := scanUVTools(ctx, opts.HomeDir, runner)
	items = append(items, uvItems...)

	pipxItems := scanPipxPackages(ctx, opts.HomeDir, runner)
	items = append(items, pipxItems...)

	ghItems := scanGHExtensions(ctx, opts.HomeDir, runner)
	items = append(items, ghItems...)

	localItems := scanStandaloneBins(ctx, opts.HomeDir)
	items = append(items, localItems...)

	return items, diags
}

func scanNPMGlobal(ctx context.Context, runner CmdRunner) []SoftwareItem {
	stdout, _, err := runner.Run(ctx, "npm", []string{"ls", "-g", "--depth=0", "--json"}, nil)
	if err != nil && len(stdout) == 0 {
		return nil
	}
	var parsed struct {
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return nil
	}
	var npmRoot string
	if rootOut, _, rerr := runner.Run(ctx, "npm", []string{"root", "-g"}, nil); rerr == nil {
		npmRoot = strings.TrimSpace(string(rootOut))
	}

	var names []string
	for name := range parsed.Dependencies {
		if name == "npm" || name == "corepack" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	var out []SoftwareItem
	for _, name := range names {
		dep := parsed.Dependencies[name]
		pkgPath := ""
		var sz int64
		var lastUsed, installedAt time.Time
		lastUsedSrc := ""
		if npmRoot != "" {
			pkgPath = filepath.Join(npmRoot, filepath.FromSlash(name))
			sz = pathDiskSize(ctx, pkgPath)
			lastUsed, lastUsedSrc = fileLastUsed(pkgPath)
			if fi, err := os.Stat(pkgPath); err == nil {
				installedAt = fi.ModTime()
			}
		}
		out = append(out, SoftwareItem{
			ID:             "cli:npm/" + name,
			Name:           name,
			Kind:           KindCLI,
			Manager:        "npm",
			Version:        dep.Version,
			Path:           pkgPath,
			SizeBytes:      sz,
			TotalBytes:     sz,
			LastUsedAt:     lastUsed,
			LastUsedSource: lastUsedSrc,
			InstalledAt:    installedAt,
			UninstallHint:  "npm uninstall -g " + name,
			Metadata:       map[string]string{"package": name},
		})
	}
	return out
}

func scanUVTools(ctx context.Context, homeDir string, runner CmdRunner) []SoftwareItem {
	stdout, _, err := runner.Run(ctx, "uv", []string{"tool", "list"}, nil)
	if err != nil || len(stdout) == 0 {
		return nil
	}
	toolsRoot := filepath.Join(homeDir, ".local", "share", "uv", "tools")
	var out []SoftwareItem
	for _, rawLine := range strings.Split(string(stdout), "\n") {
		if strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "-") {
			continue
		}
		fields := strings.Fields(strings.TrimSpace(rawLine))
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		if strings.EqualFold(name, "No") {
			continue
		}
		ver := ""
		if len(fields) >= 2 {
			ver = strings.TrimPrefix(fields[1], "v")
		}
		dir := filepath.Join(toolsRoot, name)
		sz := pathDiskSize(ctx, dir)
		lastUsed, src := newestBinAccess(filepath.Join(dir, "bin"))
		var installedAt = lastUsed
		if fi, err := os.Stat(dir); err == nil {
			installedAt = fi.ModTime()
		}
		out = append(out, SoftwareItem{
			ID:             "cli:uv/" + name,
			Name:           name,
			Kind:           KindCLI,
			Manager:        "uv",
			Version:        ver,
			Path:           dir,
			SizeBytes:      sz,
			TotalBytes:     sz,
			LastUsedAt:     lastUsed,
			LastUsedSource: src,
			InstalledAt:    installedAt,
			UninstallHint:  "uv tool uninstall " + name,
			Metadata:       map[string]string{"package": name},
		})
	}
	return out
}

func scanPipxPackages(ctx context.Context, homeDir string, runner CmdRunner) []SoftwareItem {
	stdout, _, err := runner.Run(ctx, "pipx", []string{"list", "--json"}, nil)
	if err != nil || len(stdout) == 0 {
		return nil
	}
	var parsed struct {
		Venvs map[string]struct {
			Metadata struct {
				MainPackage struct {
					PackageVersion string `json:"package_version"`
				} `json:"main_package"`
			} `json:"metadata"`
		} `json:"venvs"`
	}
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return nil
	}
	venvsRoot := filepath.Join(homeDir, ".local", "pipx", "venvs")
	var names []string
	for k := range parsed.Venvs {
		names = append(names, k)
	}
	sort.Strings(names)

	var out []SoftwareItem
	for _, name := range names {
		v := parsed.Venvs[name]
		dir := filepath.Join(venvsRoot, name)
		sz := pathDiskSize(ctx, dir)
		lastUsed, src := newestBinAccess(filepath.Join(dir, "bin"))
		out = append(out, SoftwareItem{
			ID:             "cli:pipx/" + name,
			Name:           name,
			Kind:           KindCLI,
			Manager:        "pipx",
			Version:        v.Metadata.MainPackage.PackageVersion,
			Path:           dir,
			SizeBytes:      sz,
			TotalBytes:     sz,
			LastUsedAt:     lastUsed,
			LastUsedSource: src,
			UninstallHint:  "pipx uninstall " + name,
			Metadata:       map[string]string{"package": name},
		})
	}
	return out
}

func scanGHExtensions(ctx context.Context, homeDir string, runner CmdRunner) []SoftwareItem {
	stdout, _, err := runner.Run(ctx, "gh", []string{"extension", "list"}, nil)
	if err != nil || len(stdout) == 0 {
		return nil
	}
	extRoot := filepath.Join(homeDir, ".local", "share", "gh", "extensions")
	var out []SoftwareItem
	for _, rawLine := range strings.Split(string(stdout), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// Format: "gh dash    dlvhdr/gh-dash    v4.x.y"
		extName := ""
		repo := ""
		ver := ""
		if fields[0] == "gh" && len(fields) >= 3 {
			extName = "gh-" + fields[1]
			repo = fields[2]
			if len(fields) >= 4 {
				ver = fields[3]
			}
		} else {
			extName = fields[0]
			repo = fields[1]
			if len(fields) >= 3 {
				ver = fields[2]
			}
		}
		dir := filepath.Join(extRoot, extName)
		sz := pathDiskSize(ctx, dir)
		lastUsed, src := fileLastUsed(dir)
		out = append(out, SoftwareItem{
			ID:             "cli:gh/" + extName,
			Name:           extName,
			Kind:           KindCLI,
			Manager:        "gh",
			Version:        ver,
			Path:           dir,
			SizeBytes:      sz,
			TotalBytes:     sz,
			LastUsedAt:     lastUsed,
			LastUsedSource: src,
			UninstallHint:  "gh extension remove " + strings.TrimPrefix(extName, "gh-"),
			Metadata: map[string]string{
				"repo": repo,
				"ext":  strings.TrimPrefix(extName, "gh-"),
			},
		})
	}
	return out
}

// rustupManagedProxies are standard rustup hardlink proxies inside ~/.cargo/bin
// that belong to rustup itself rather than user `cargo install` binaries.
var rustupManagedProxies = map[string]bool{
	"cargo":         true,
	"cargo-clippy":  true,
	"cargo-fmt":     true,
	"cargo-miri":    true,
	"clippy-driver": true,
	"rls":           true,
	"rust-analyzer": true,
	"rust-gdb":      true,
	"rust-gdbgui":   true,
	"rust-lldb":     true,
	"rustc":         true,
	"rustdoc":       true,
	"rustfmt":       true,
	"rustup":        true,
}

func scanStandaloneBins(ctx context.Context, homeDir string) []SoftwareItem {
	type binSource struct {
		dir     string
		manager string
		prefix  string
	}
	sources := []binSource{
		{filepath.Join(homeDir, ".local", "bin"), "local-bin", "local"},
		{filepath.Join(homeDir, "go", "bin"), "go-bin", "go"},
		{filepath.Join(homeDir, ".cargo", "bin"), "cargo-bin", "cargo"},
	}

	var out []SoftwareItem
	for _, src := range sources {
		entries, err := os.ReadDir(src.dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			name := de.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if src.manager == "cargo-bin" && rustupManagedProxies[name] {
				continue
			}
			full := filepath.Join(src.dir, name)
			linfo, err := os.Lstat(full)
			if err != nil {
				continue
			}
			if linfo.IsDir() {
				continue
			}
			// Skip symlinks pointing to Homebrew or mise (managed elsewhere).
			if linfo.Mode()&os.ModeSymlink != 0 {
				if resolved, rerr := filepath.EvalSymlinks(full); rerr == nil {
					if strings.HasPrefix(resolved, "/opt/homebrew/") ||
						strings.HasPrefix(resolved, "/usr/local/Cellar/") ||
						strings.Contains(resolved, "/mise/installs/") {
						continue
					}
				}
			}
			var sz int64
			if linfo.Mode()&os.ModeSymlink != 0 {
				sz = allocatedFileBytes(linfo)
			} else {
				sz = pathDiskSize(ctx, full)
			}
			lastUsed, lastSrc := fileLastUsed(full)
			protected, protectReason := isProtectedCLI(name)
			out = append(out, SoftwareItem{
				ID:             "cli:" + src.prefix + "/" + name,
				Name:           name,
				Kind:           KindCLI,
				Manager:        src.manager,
				Path:           full,
				SizeBytes:      sz,
				TotalBytes:     sz,
				LastUsedAt:     lastUsed,
				LastUsedSource: lastSrc,
				InstalledAt:    linfo.ModTime(),
				Protected:      protected,
				ProtectReason:  protectReason,
				UninstallHint:  "trash " + full,
			})
		}
	}
	return out
}
