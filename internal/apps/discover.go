package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lidessen/ddup/internal/safety"
)

// Sentinel errors returned by Inspect and PlanUninstall.
var (
	ErrNotFound  = errors.New("apps: target not found")
	ErrAmbiguous = errors.New("apps: target matched multiple items")
)

// Discover scans all selected software sources concurrently (strictly read-only)
// and returns a sorted, filtered Inventory.
func Discover(ctx context.Context, opts DiscoverOptions) (*Inventory, error) {
	started := time.Now()
	if opts.HomeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	runner := defaultRunner(opts.Runner)
	guard := opts.Guard
	if guard == nil {
		if g, err := safety.NewPathGuard(safety.Options{HomeDir: opts.HomeDir}); err == nil {
			guard = g
			opts.Guard = g
		}
	}

	wantKind := buildKindFilter(opts.Kinds)
	wantMgr := buildManagerFilter(opts.Managers)

	needApps := wantKind[KindApp] && managerAllows(wantMgr, "macos", "homebrew")
	needBrewCask := wantKind[KindBrewCask] && managerAllows(wantMgr, "homebrew")
	needBrewFormula := wantKind[KindBrewFormula] && managerAllows(wantMgr, "homebrew")
	needBrew := needApps || needBrewCask || needBrewFormula
	needToolchains := wantKind[KindToolchain] && managerAllows(wantMgr, "mise", "rustup", "simctl", "android-sdk")
	needCLI := wantKind[KindCLI] && managerAllows(wantMgr, "npm", "uv", "pipx", "gh", "local-bin", "go-bin", "cargo-bin")

	var (
		appItems   []SoftwareItem
		appDiags   []Diagnostic
		brewOut    brewScanOutput
		brewDiags  []Diagnostic
		tcItems    []SoftwareItem
		tcDiags    []Diagnostic
		cliItems   []SoftwareItem
		cliDiags   []Diagnostic
	)

	var wg sync.WaitGroup
	if needApps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			appItems, appDiags = scanMacOSApps(ctx, opts, runner, guard)
		}()
	}
	if needBrew {
		wg.Add(1)
		go func() {
			defer wg.Done()
			brewOut, brewDiags = scanHomebrew(ctx, opts, runner, needBrewCask, needBrewFormula)
		}()
	}
	if needToolchains {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tcItems, tcDiags = scanToolchains(ctx, opts, runner)
		}()
	}
	if needCLI {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cliItems, cliDiags = scanCLIs(ctx, opts, runner)
		}()
	}
	wg.Wait()

	// Link Homebrew Casks onto their corresponding macOS .app items.
	if len(appItems) > 0 && len(brewOut.AppToCask) > 0 {
		for i := range appItems {
			appBase := strings.ToLower(filepath.Base(appItems[i].Path))
			if link, ok := brewOut.AppToCask[appBase]; ok {
				appItems[i].BrewCask = link.Token
				appItems[i].UninstallHint = "brew uninstall --cask " + link.Token
				if opts.WithLeftovers && len(link.ZapPaths) > 0 {
					appItems[i].AssociatedFiles = mergeAssociatedFiles(
						appItems[i].AssociatedFiles,
						resolveZapPaths(ctx, opts.HomeDir, link.ZapPaths, guard),
					)
					var dataBytes int64
					for _, af := range appItems[i].AssociatedFiles {
						dataBytes += af.SizeBytes
					}
					appItems[i].DataBytes = dataBytes
					appItems[i].TotalBytes = appItems[i].SizeBytes + dataBytes
				}
			}
		}
	}

	all := make([]SoftwareItem, 0, len(appItems)+len(brewOut.Casks)+len(brewOut.Formulae)+len(tcItems)+len(cliItems))
	all = append(all, appItems...)
	all = append(all, brewOut.Casks...)
	all = append(all, brewOut.Formulae...)
	all = append(all, tcItems...)
	all = append(all, cliItems...)

	var diags []Diagnostic
	diags = append(diags, appDiags...)
	diags = append(diags, brewDiags...)
	diags = append(diags, tcDiags...)
	diags = append(diags, cliDiags...)

	// Filter by kind, manager, query, and unused-days threshold.
	now := nowFunc(opts.Now)
	var unusedCutoff time.Time
	if opts.UnusedDays > 0 {
		unusedCutoff = now.Add(-time.Duration(opts.UnusedDays) * 24 * time.Hour)
	}
	query := strings.ToLower(strings.TrimSpace(opts.Query))

	filtered := make([]SoftwareItem, 0, len(all))
	for _, it := range all {
		if !wantKind[it.Kind] {
			continue
		}
		if len(wantMgr) > 0 && !wantMgr[strings.ToLower(it.Manager)] {
			// Also allow --manager homebrew to match macOS apps managed by a Brew Cask.
			if !(wantMgr["homebrew"] && it.BrewCask != "") {
				continue
			}
		}
		if query != "" && !matchesQuery(it, query) {
			continue
		}
		if opts.UnusedDays > 0 {
			// Exclude actively running/default items or items used more recently than cutoff.
			if it.Running {
				continue
			}
			if !it.LastUsedAt.IsZero() && it.LastUsedAt.After(unusedCutoff) {
				continue
			}
		}
		filtered = append(filtered, it)
	}

	sortItems(filtered, opts.SortBy)
	if opts.TopN > 0 && len(filtered) > opts.TopN {
		filtered = filtered[:opts.TopN]
	}

	var totalBytes int64
	for _, it := range filtered {
		totalBytes += it.TotalBytes
	}

	return &Inventory{
		OS:          runtime.GOOS,
		ScannedAt:   now,
		DurationMS:  time.Since(started).Milliseconds(),
		TotalItems:  len(filtered),
		TotalBytes:  totalBytes,
		Items:       filtered,
		Diagnostics: diags,
	}, nil
}

// Inspect resolves one software target by exact ID, bundle ID, path, or
// case-insensitive name and populates full associated/leftover file details.
func Inspect(ctx context.Context, target string, opts DiscoverOptions) (*SoftwareItem, []Diagnostic, error) {
	q := strings.TrimSpace(target)
	if q == "" {
		return nil, nil, fmt.Errorf("%w: empty target", ErrNotFound)
	}
	// Include transitive deps during single-target lookup so explicit formula
	// names always resolve cleanly.
	opts.IncludeDeps = true
	opts.TopN = 0
	opts.Query = ""
	opts.UnusedDays = 0

	inv, err := Discover(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	matched, err := resolveTargetItem(inv.Items, q)
	if err != nil {
		return nil, inv.Diagnostics, err
	}

	// Populate full associated files if not already scanned.
	if !opts.WithLeftovers && (matched.Kind == KindApp || matched.Kind == KindBrewCask) && !matched.Protected {
		if opts.HomeDir == "" {
			if h, herr := os.UserHomeDir(); herr == nil {
				opts.HomeDir = h
			}
		}
		guard := opts.Guard
		if guard == nil {
			guard, _ = safety.NewPathGuard(safety.Options{HomeDir: opts.HomeDir})
		}
		if matched.Kind == KindApp {
			baseName := strings.TrimSuffix(filepath.Base(matched.Path), ".app")
			assoc := findAppAssociatedFiles(ctx, opts.HomeDir, matched.BundleID, matched.Name, baseName, guard)
			if matched.BrewCask != "" {
				// Also include Homebrew Cask zap paths if available.
				if brewOut, _ := scanHomebrew(ctx, opts, defaultRunner(opts.Runner), true, false); len(brewOut.AppToCask) > 0 {
					if link, ok := brewOut.AppToCask[strings.ToLower(filepath.Base(matched.Path))]; ok {
						assoc = mergeAssociatedFiles(assoc, resolveZapPaths(ctx, opts.HomeDir, link.ZapPaths, guard))
					}
				}
			}
			matched.AssociatedFiles = assoc
		} else if matched.Kind == KindBrewCask && matched.BrewCask != "" {
			optsWithData := opts
			optsWithData.WithLeftovers = true
			if brewOut, _ := scanHomebrew(ctx, optsWithData, defaultRunner(opts.Runner), true, false); len(brewOut.Casks) > 0 {
				for _, c := range brewOut.Casks {
					if c.ID == matched.ID {
						matched.AssociatedFiles = c.AssociatedFiles
						break
					}
				}
			}
		}
		var dataBytes int64
		for _, af := range matched.AssociatedFiles {
			dataBytes += af.SizeBytes
		}
		matched.DataBytes = dataBytes
		matched.TotalBytes = matched.SizeBytes + dataBytes
	}
	return &matched, inv.Diagnostics, nil
}

func resolveTargetItem(items []SoftwareItem, target string) (SoftwareItem, error) {
	low := strings.ToLower(strings.TrimSpace(target))
	cleanPath := filepath.Clean(target)

	// Priority 1: exact ID, exact Path, or exact BundleID.
	for _, it := range items {
		if strings.EqualFold(it.ID, low) {
			return it, nil
		}
		if it.Path != "" && filepath.Clean(it.Path) == cleanPath {
			return it, nil
		}
		if it.BundleID != "" && strings.EqualFold(it.BundleID, low) {
			return it, nil
		}
	}

	// Priority 2: exact Name, BrewCask token, or stripped ID suffix (e.g. "cursor" -> "app:cursor").
	var matches []SoftwareItem
	for _, it := range items {
		if strings.EqualFold(it.Name, low) ||
			(it.BrewCask != "" && strings.EqualFold(it.BrewCask, low)) ||
			strings.EqualFold(strings.TrimSuffix(filepath.Base(it.Path), ".app"), low) {
			matches = append(matches, it)
			continue
		}
		if idx := strings.Index(it.ID, ":"); idx >= 0 && strings.EqualFold(it.ID[idx+1:], low) {
			matches = append(matches, it)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		return SoftwareItem{}, fmt.Errorf("%w: %q matched %s (specify the full ID)", ErrAmbiguous, target, strings.Join(ids, ", "))
	}
	return SoftwareItem{}, fmt.Errorf("%w: %q", ErrNotFound, target)
}

func buildKindFilter(kinds []Kind) map[Kind]bool {
	out := make(map[Kind]bool, len(AllKinds))
	if len(kinds) == 0 {
		for _, k := range AllKinds {
			out[k] = true
		}
		return out
	}
	for _, k := range kinds {
		out[k] = true
	}
	return out
}

func buildManagerFilter(managers []string) map[string]bool {
	if len(managers) == 0 {
		return nil
	}
	out := make(map[string]bool, len(managers))
	for _, m := range managers {
		s := strings.ToLower(strings.TrimSpace(m))
		if s != "" {
			out[s] = true
		}
	}
	return out
}

func managerAllows(filter map[string]bool, candidates ...string) bool {
	if len(filter) == 0 {
		return true
	}
	for _, c := range candidates {
		if filter[c] {
			return true
		}
	}
	return false
}

func matchesQuery(it SoftwareItem, q string) bool {
	fields := []string{it.ID, it.Name, it.BundleID, it.BrewCask, it.Manager, it.Path}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func sortItems(items []SoftwareItem, sortBy string) {
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "last-used", "used", "age":
		sort.Slice(items, func(i, j int) bool {
			// Never/unknown last-used first (oldest unused candidates at top),
			// then oldest timestamp first, tie-break by size desc.
			iz, jz := items[i].LastUsedAt.IsZero(), items[j].LastUsedAt.IsZero()
			if iz != jz {
				return iz
			}
			if !iz && !items[i].LastUsedAt.Equal(items[j].LastUsedAt) {
				return items[i].LastUsedAt.Before(items[j].LastUsedAt)
			}
			if items[i].TotalBytes != items[j].TotalBytes {
				return items[i].TotalBytes > items[j].TotalBytes
			}
			return items[i].ID < items[j].ID
		})
	case "name":
		sort.Slice(items, func(i, j int) bool {
			li, lj := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
			if li != lj {
				return li < lj
			}
			return items[i].ID < items[j].ID
		})
	case "kind":
		sort.Slice(items, func(i, j int) bool {
			if items[i].Kind != items[j].Kind {
				return items[i].Kind < items[j].Kind
			}
			if items[i].TotalBytes != items[j].TotalBytes {
				return items[i].TotalBytes > items[j].TotalBytes
			}
			return items[i].ID < items[j].ID
		})
	default: // "size"
		sort.Slice(items, func(i, j int) bool {
			if items[i].TotalBytes != items[j].TotalBytes {
				return items[i].TotalBytes > items[j].TotalBytes
			}
			return items[i].ID < items[j].ID
		})
	}
}

func mergeAssociatedFiles(existing, extra []AssociatedFile) []AssociatedFile {
	seen := make(map[string]struct{}, len(existing)+len(extra))
	out := make([]AssociatedFile, 0, len(existing)+len(extra))
	for _, af := range existing {
		clean := filepath.Clean(af.Path)
		seen[clean] = struct{}{}
		out = append(out, af)
	}
	for _, af := range extra {
		clean := filepath.Clean(af.Path)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, af)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SizeBytes != out[j].SizeBytes {
			return out[i].SizeBytes > out[j].SizeBytes
		}
		return out[i].Path < out[j].Path
	})
	return out
}
