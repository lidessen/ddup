package apps

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lidessen/ddup/internal/safety"
)

func scanMacOSApps(ctx context.Context, opts DiscoverOptions, runner CmdRunner, guard *safety.PathGuard) ([]SoftwareItem, []Diagnostic) {
	if runtime.GOOS != "darwin" && len(opts.AppDirs) == 0 {
		return nil, nil
	}
	appDirs := opts.AppDirs
	if len(appDirs) == 0 {
		appDirs = []string{"/Applications", filepath.Join(opts.HomeDir, "Applications")}
	}

	var appPaths []string
	seen := make(map[string]struct{})
	for _, dir := range appDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			name := de.Name()
			if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".app") {
				continue
			}
			full := filepath.Join(dir, name)
			if _, dup := seen[full]; dup {
				continue
			}
			seen[full] = struct{}{}
			appPaths = append(appPaths, full)
		}
	}
	if len(appPaths) == 0 {
		return nil, nil
	}
	sort.Strings(appPaths)

	// Fast batch Spotlight metadata lookups (2 subprocesses total for all apps).
	var lastUsedMap, sizeMap map[string]string
	var runningProcs []string
	var metaWg sync.WaitGroup
	metaWg.Add(3)
	go func() {
		defer metaWg.Done()
		lastUsedMap = batchMDLS(ctx, runner, "kMDItemLastUsedDate", appPaths)
	}()
	go func() {
		defer metaWg.Done()
		sizeMap = batchMDLS(ctx, runner, "kMDItemPhysicalSize", appPaths)
	}()
	go func() {
		defer metaWg.Done()
		runningProcs = listRunningProcessPaths(ctx, runner)
	}()
	metaWg.Wait()

	items := make([]SoftwareItem, len(appPaths))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i, appPath := range appPaths {
		wg.Add(1)
		go func(idx int, p string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			items[idx] = buildMacOSAppItem(ctx, opts, runner, guard, p, lastUsedMap[p], sizeMap[p], runningProcs)
		}(i, appPath)
	}
	wg.Wait()

	out := make([]SoftwareItem, 0, len(items))
	for _, it := range items {
		if it.ID != "" {
			out = append(out, it)
		}
	}
	return out, nil
}

func buildMacOSAppItem(
	ctx context.Context,
	opts DiscoverOptions,
	runner CmdRunner,
	guard *safety.PathGuard,
	appPath string,
	rawLastUsed string,
	rawSize string,
	runningProcs []string,
) SoftwareItem {
	baseName := strings.TrimSuffix(filepath.Base(appPath), ".app")
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	pinfo, _ := readAppInfoPlist(ctx, runner, plistPath)

	displayName := pinfo.DisplayName
	if displayName == "" {
		displayName = pinfo.Name
	}
	if displayName == "" {
		displayName = baseName
	}

	sizeBytes := parseMDLSInt(rawSize)
	if sizeBytes == 0 {
		// Symlinks into /System (e.g. Safari) should not trigger a deep walk.
		if fi, err := os.Lstat(appPath); err == nil && fi.Mode()&os.ModeSymlink == 0 {
			sizeBytes = pathDiskSize(ctx, appPath)
		}
	}

	lastUsed := parseMDLSDate(rawLastUsed)
	lastUsedSrc := ""
	if !lastUsed.IsZero() {
		lastUsedSrc = "spotlight"
	} else if pinfo.Executable != "" {
		execPath := filepath.Join(appPath, "Contents", "MacOS", pinfo.Executable)
		if t, src := fileLastUsed(execPath); !t.IsZero() {
			lastUsed = t
			lastUsedSrc = src
		}
	}

	var installedAt time.Time
	if fi, err := os.Stat(appPath); err == nil {
		installedAt = fi.ModTime()
	}

	protected, protectReason := isProtectedApp(pinfo.BundleID, appPath)
	running := isAppRunning(appPath, runningProcs)

	idSlug := slugID(baseName)
	if idSlug == "" {
		idSlug = slugID(displayName)
	}
	item := SoftwareItem{
		ID:             "app:" + idSlug,
		Name:           displayName,
		Kind:           KindApp,
		Manager:        "macos",
		Version:        pinfo.Version,
		BundleID:       pinfo.BundleID,
		Path:           appPath,
		SizeBytes:      sizeBytes,
		TotalBytes:     sizeBytes,
		LastUsedAt:     lastUsed,
		LastUsedSource: lastUsedSrc,
		InstalledAt:    installedAt,
		Active:         running,
		Running:        running,
		Protected:      protected,
		ProtectReason:  protectReason,
		UninstallHint:  "trash " + appPath,
	}

	if opts.WithLeftovers && !protected {
		assoc := findAppAssociatedFiles(ctx, opts.HomeDir, pinfo.BundleID, displayName, baseName, guard)
		var dataBytes int64
		for _, af := range assoc {
			dataBytes += af.SizeBytes
		}
		item.AssociatedFiles = assoc
		item.DataBytes = dataBytes
		item.TotalBytes = item.SizeBytes + dataBytes
	}
	return item
}

func listRunningProcessPaths(ctx context.Context, runner CmdRunner) []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	stdout, _, err := runner.Run(ctx, "ps", []string{"-ax", "-o", "comm="}, nil)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(stdout), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if strings.Contains(s, ".app/Contents/") {
			out = append(out, s)
		}
	}
	return out
}

func isAppRunning(appPath string, runningProcs []string) bool {
	prefix := filepath.Clean(appPath) + "/Contents/"
	for _, proc := range runningProcs {
		if strings.HasPrefix(proc, prefix) {
			return true
		}
	}
	return false
}

// findAppAssociatedFiles discovers ~/Library caches, logs, saved state,
// Application Support, Preferences, Containers, Group Containers, and
// LaunchAgents associated with an app bundle. Every candidate is verified
// against safety.PathGuard.
func findAppAssociatedFiles(
	ctx context.Context,
	homeDir string,
	bundleID string,
	displayName string,
	baseName string,
	guard *safety.PathGuard,
) []AssociatedFile {
	if homeDir == "" || (bundleID == "" && len(baseName) < 3) {
		return nil
	}
	lib := filepath.Join(homeDir, "Library")

	nameVariants := buildAppNameVariants(displayName, baseName)
	lowBundle := strings.ToLower(strings.TrimSpace(bundleID))

	type scanDir struct {
		dir       string
		kind      AssociatedKind
		matchFile bool // match files directly (e.g. .plist)
		matchSub  bool // match substring containing bundleID (e.g. Group Containers)
	}
	roots := []scanDir{
		{filepath.Join(lib, "Caches"), AssociatedCache, false, false},
		{filepath.Join(lib, "HTTPStorages"), AssociatedCache, false, false},
		{filepath.Join(lib, "WebKit"), AssociatedCache, false, false},
		{filepath.Join(lib, "Logs"), AssociatedLogs, false, false},
		{filepath.Join(lib, "Saved Application State"), AssociatedSavedState, false, false},
		{filepath.Join(lib, "Application Support"), AssociatedData, false, false},
		{filepath.Join(lib, "Containers"), AssociatedContainer, false, false},
		{filepath.Join(lib, "Group Containers"), AssociatedContainer, false, true},
		{filepath.Join(lib, "Preferences"), AssociatedPrefs, true, false},
		{filepath.Join(lib, "LaunchAgents"), AssociatedLaunchAgent, true, true},
	}

	seen := make(map[string]struct{})
	var found []AssociatedFile

	for _, r := range roots {
		entries, err := os.ReadDir(r.dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			ename := de.Name()
			if !matchesAppEntry(ename, lowBundle, nameVariants, r.matchFile, r.matchSub) {
				continue
			}
			full := filepath.Join(r.dir, ename)
			if _, dup := seen[full]; dup {
				continue
			}
			if guard != nil {
				if err := guard.Check(full); err != nil {
					continue
				}
			}
			seen[full] = struct{}{}
			found = append(found, AssociatedFile{
				Path:      full,
				Kind:      r.kind,
				SizeBytes: pathDiskSize(ctx, full),
			})
		}
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].SizeBytes != found[j].SizeBytes {
			return found[i].SizeBytes > found[j].SizeBytes
		}
		return found[i].Path < found[j].Path
	})
	return found
}

func buildAppNameVariants(displayName, baseName string) map[string]struct{} {
	out := make(map[string]struct{})
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if len(s) >= 3 {
			out[s] = struct{}{}
			noSpace := strings.ReplaceAll(s, " ", "")
			if len(noSpace) >= 3 {
				out[noSpace] = struct{}{}
			}
			hyphen := strings.ReplaceAll(s, " ", "-")
			if len(hyphen) >= 3 {
				out[hyphen] = struct{}{}
			}
		}
	}
	add(displayName)
	add(baseName)
	return out
}

func matchesAppEntry(entryName, lowBundle string, nameVariants map[string]struct{}, matchFile, matchSub bool) bool {
	low := strings.ToLower(entryName)
	if lowBundle != "" {
		if low == lowBundle ||
			low == lowBundle+".plist" ||
			low == lowBundle+".savedstate" ||
			strings.HasPrefix(low, lowBundle+".") {
			return true
		}
		if matchSub && strings.Contains(low, lowBundle) {
			return true
		}
	}
	if !matchFile {
		if _, ok := nameVariants[low]; ok {
			return true
		}
	}
	return false
}
