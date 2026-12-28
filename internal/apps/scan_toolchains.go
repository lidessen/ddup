package apps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

func scanToolchains(ctx context.Context, opts DiscoverOptions, runner CmdRunner) ([]SoftwareItem, []Diagnostic) {
	var items []SoftwareItem
	var diags []Diagnostic

	miseItems, miseDiags := scanMiseToolchains(ctx, runner)
	items = append(items, miseItems...)
	diags = append(diags, miseDiags...)

	rustItems, rustDiags := scanRustupToolchains(ctx, opts.HomeDir, runner)
	items = append(items, rustItems...)
	diags = append(diags, rustDiags...)

	if runtime.GOOS == "darwin" {
		simItems, simDiags := scanSimctlRuntimes(ctx, runner)
		items = append(items, simItems...)
		diags = append(diags, simDiags...)
	}

	androidItems := scanAndroidSDKComponents(ctx, opts.HomeDir)
	items = append(items, androidItems...)

	return items, diags
}

type miseToolEntry struct {
	Version     string `json:"version"`
	InstallPath string `json:"install_path"`
	Installed   bool   `json:"installed"`
	Active      bool   `json:"active"`
}

func scanMiseToolchains(ctx context.Context, runner CmdRunner) ([]SoftwareItem, []Diagnostic) {
	stdout, _, err := runner.Run(ctx, "mise", []string{"ls", "--json"}, nil)
	if err != nil || len(stdout) == 0 {
		return nil, nil
	}
	var parsed map[string][]miseToolEntry
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return nil, []Diagnostic{{Source: "mise", Message: "parse mise ls --json: " + err.Error()}}
	}
	var tools []string
	for k := range parsed {
		tools = append(tools, k)
	}
	sort.Strings(tools)

	var out []SoftwareItem
	for _, tool := range tools {
		for _, entry := range parsed[tool] {
			if !entry.Installed || entry.InstallPath == "" {
				continue
			}
			sz := pathDiskSize(ctx, entry.InstallPath)
			lastUsed, lastUsedSrc := newestBinAccess(filepath.Join(entry.InstallPath, "bin"))
			if lastUsed.IsZero() {
				lastUsed, lastUsedSrc = fileLastUsed(entry.InstallPath)
			}
			spec := tool + "@" + entry.Version
			var installedAt = lastUsed
			if fi, err := os.Stat(entry.InstallPath); err == nil {
				installedAt = fi.ModTime()
			}
			out = append(out, SoftwareItem{
				ID:             "toolchain:mise/" + spec,
				Name:           spec,
				Kind:           KindToolchain,
				Manager:        "mise",
				Version:        entry.Version,
				Path:           entry.InstallPath,
				SizeBytes:      sz,
				TotalBytes:     sz,
				LastUsedAt:     lastUsed,
				LastUsedSource: lastUsedSrc,
				InstalledAt:    installedAt,
				Active:         entry.Active,
				UninstallHint:  "mise uninstall " + spec,
				Metadata: map[string]string{
					"tool": tool,
					"spec": spec,
				},
			})
		}
	}
	return out, nil
}

func scanRustupToolchains(ctx context.Context, homeDir string, runner CmdRunner) ([]SoftwareItem, []Diagnostic) {
	stdout, _, err := runner.Run(ctx, "rustup", []string{"toolchain", "list"}, nil)
	if err != nil || len(stdout) == 0 {
		return nil, nil
	}
	tcRoot := filepath.Join(homeDir, ".rustup", "toolchains")
	var out []SoftwareItem
	for _, rawLine := range strings.Split(string(stdout), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		active := strings.Contains(line, "(active") || strings.Contains(line, "default")
		dir := filepath.Join(tcRoot, name)
		sz := pathDiskSize(ctx, dir)
		lastUsed, lastUsedSrc := newestBinAccess(filepath.Join(dir, "bin"))
		var installedAt = lastUsed
		if fi, err := os.Stat(dir); err == nil {
			installedAt = fi.ModTime()
		}
		out = append(out, SoftwareItem{
			ID:             "toolchain:rustup/" + name,
			Name:           "rustup:" + name,
			Kind:           KindToolchain,
			Manager:        "rustup",
			Version:        name,
			Path:           dir,
			SizeBytes:      sz,
			TotalBytes:     sz,
			LastUsedAt:     lastUsed,
			LastUsedSource: lastUsedSrc,
			InstalledAt:    installedAt,
			Active:         active,
			UninstallHint:  "rustup toolchain uninstall " + name,
			Metadata: map[string]string{
				"toolchain": name,
			},
		})
	}
	return out, nil
}

type simctlRuntime struct {
	Identifier        string `json:"identifier"`
	RuntimeIdentifier string `json:"runtimeIdentifier"`
	Version           string `json:"version"`
	Build             string `json:"build"`
	Path              string `json:"path"`
	SizeBytes         int64  `json:"sizeBytes"`
	State             string `json:"state"`
	Deletable         bool   `json:"deletable"`
}

func scanSimctlRuntimes(ctx context.Context, runner CmdRunner) ([]SoftwareItem, []Diagnostic) {
	stdout, _, err := runXcrunSimctl(ctx, runner, []string{"runtime", "list", "-j"})
	if err != nil || len(stdout) == 0 {
		return nil, nil
	}
	var parsed map[string]simctlRuntime
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		return nil, nil
	}
	var ids []string
	for k := range parsed {
		ids = append(ids, k)
	}
	sort.Strings(ids)

	var out []SoftwareItem
	for _, k := range ids {
		rt := parsed[k]
		if rt.Identifier == "" {
			rt.Identifier = k
		}
		short := strings.TrimPrefix(rt.RuntimeIdentifier, "com.apple.CoreSimulator.SimRuntime.")
		if short == "" {
			short = rt.Version
		}
		out = append(out, SoftwareItem{
			ID:            "toolchain:simruntime/" + slugID(short),
			Name:          "Simulator Runtime " + short,
			Kind:          KindToolchain,
			Manager:       "simctl",
			Version:       rt.Version,
			Path:          rt.Path,
			SizeBytes:     rt.SizeBytes,
			TotalBytes:    rt.SizeBytes,
			Protected:     !rt.Deletable,
			ProtectReason: protectReasonIf(!rt.Deletable, "simulator runtime is marked non-deletable by CoreSimulator"),
			UninstallHint: "xcrun simctl runtime delete " + rt.Identifier,
			Metadata: map[string]string{
				"runtime_id": rt.Identifier,
				"build":      rt.Build,
				"state":      rt.State,
			},
		})
	}
	return out, nil
}

func scanAndroidSDKComponents(ctx context.Context, homeDir string) []SoftwareItem {
	sdkRoot := filepath.Join(homeDir, "Library", "Android", "sdk")
	if fi, err := os.Stat(sdkRoot); err != nil || !fi.IsDir() {
		return nil
	}

	var out []SoftwareItem
	// System images: sdk/system-images/<api>/<tag>/<abi>
	if matches, err := filepath.Glob(filepath.Join(sdkRoot, "system-images", "*", "*", "*")); err == nil {
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || !fi.IsDir() {
				continue
			}
			rel, _ := filepath.Rel(filepath.Join(sdkRoot, "system-images"), m)
			relSlash := filepath.ToSlash(rel)
			sz := pathDiskSize(ctx, m)
			lastUsed, src := fileLastUsed(m)
			out = append(out, SoftwareItem{
				ID:             "toolchain:android/image-" + slugID(relSlash),
				Name:           "Android System Image (" + relSlash + ")",
				Kind:           KindToolchain,
				Manager:        "android-sdk",
				Version:        relSlash,
				Path:           m,
				SizeBytes:      sz,
				TotalBytes:     sz,
				LastUsedAt:     lastUsed,
				LastUsedSource: src,
				InstalledAt:    fi.ModTime(),
				UninstallHint:  "trash " + m,
			})
		}
	}
	// NDK versions: sdk/ndk/<ver>
	if entries, err := os.ReadDir(filepath.Join(sdkRoot, "ndk")); err == nil {
		for _, de := range entries {
			if !de.IsDir() {
				continue
			}
			p := filepath.Join(sdkRoot, "ndk", de.Name())
			sz := pathDiskSize(ctx, p)
			lastUsed, src := fileLastUsed(p)
			fi, _ := os.Stat(p)
			var inst = lastUsed
			if fi != nil {
				inst = fi.ModTime()
			}
			out = append(out, SoftwareItem{
				ID:             "toolchain:android/ndk-" + slugID(de.Name()),
				Name:           "Android NDK " + de.Name(),
				Kind:           KindToolchain,
				Manager:        "android-sdk",
				Version:        de.Name(),
				Path:           p,
				SizeBytes:      sz,
				TotalBytes:     sz,
				LastUsedAt:     lastUsed,
				LastUsedSource: src,
				InstalledAt:    inst,
				UninstallHint:  "trash " + p,
			})
		}
	}
	return out
}

func protectReasonIf(cond bool, reason string) string {
	if cond {
		return reason
	}
	return ""
}
