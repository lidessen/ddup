package primitives

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lidessen/ddup/internal/registry"
)

type appBundlePrimitive struct {
	deps    Dependencies
	fs      *fsPrimitive
	release *httpReleasePrimitive
}

type bundleInfo struct {
	Path         string
	Name         string
	BundleID     string
	Version      string
	BuildVersion string
	FeedURL      string
	ModTime      time.Time
}

// defaultBundleScanPaths are macOS's generic user/system application folders.
// They are only used when a descriptor filters by bundle_ids without listing
// explicit discovery directories.
var defaultBundleScanPaths = []string{"/Applications", "~/Applications"}

func appBundleSpecFor(entry registry.Entry) (*registry.AppBundleSpec, error) {
	if entry.Primitive.AppBundle == nil || entry.Primitive.Type != registry.PrimitiveAppBundle {
		return nil, fmt.Errorf("%w: entry %q: missing app_bundle spec", ErrInvalidSpec, entry.ID)
	}
	return entry.Primitive.AppBundle, nil
}

func (p *appBundlePrimitive) discoverBundles(ctx context.Context, entry registry.Entry, scanPaths, bundleIDs []string, addDiag func(Diagnostic)) ([]bundleInfo, error) {
	var candidates []string
	seenPaths := make(map[string]struct{})
	addCandidate := func(path string) {
		if _, dup := seenPaths[path]; dup {
			return
		}
		seenPaths[path] = struct{}{}
		candidates = append(candidates, path)
	}

	for _, raw := range scanPaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		expanded, err := p.deps.Guard.Expand(raw)
		if err != nil {
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: raw})
			continue
		}
		info, statErr := os.Stat(expanded)
		if statErr != nil {
			if isMissingErr(statErr) {
				continue
			}
			if isPermissionErr(statErr) {
				addDiag(permissionDiagnostic(entry, expanded, statErr))
				continue
			}
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: statErr.Error(), Target: expanded})
			continue
		}
		if !info.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(expanded), ".app") {
			if guardErr := p.deps.Guard.Check(expanded); guardErr != nil {
				addDiag(guardDiagnostic(entry, expanded, guardErr))
				continue
			}
			addCandidate(expanded)
			continue
		}
		entries, readErr := os.ReadDir(expanded)
		if readErr != nil {
			if isPermissionErr(readErr) {
				addDiag(permissionDiagnostic(entry, expanded, readErr))
				continue
			}
			if isMissingErr(readErr) {
				continue
			}
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: readErr.Error(), Target: expanded})
			continue
		}
		for _, de := range entries {
			if !strings.EqualFold(filepath.Ext(de.Name()), ".app") {
				continue
			}
			full := filepath.Join(expanded, de.Name())
			appInfo, appErr := os.Stat(full)
			if appErr != nil {
				switch {
				case isMissingErr(appErr):
				case isPermissionErr(appErr):
					addDiag(permissionDiagnostic(entry, full, appErr))
				default:
					addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: appErr.Error(), Target: full})
				}
				continue
			}
			if !appInfo.IsDir() {
				continue
			}
			if guardErr := p.deps.Guard.Check(full); guardErr != nil {
				if isProtectedErr(guardErr) {
					// Directory scans (e.g. /Applications) routinely contain
					// OS-protected system bundles such as Safari.app (which
					// resolves under /System). Skip them silently instead of
					// marking every scan degraded.
					continue
				}
				addDiag(guardDiagnostic(entry, full, guardErr))
				continue
			}
			addCandidate(full)
		}
	}
	sort.Strings(candidates)

	filter := make(map[string]struct{}, len(bundleIDs))
	for _, id := range bundleIDs {
		filter[id] = struct{}{}
	}

	var bundles []bundleInfo
	seenReal := make(map[string]struct{})
	for _, path := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		real := path
		if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil {
			real = resolved
		}
		if _, dup := seenReal[real]; dup {
			continue
		}
		seenReal[real] = struct{}{}

		plistPath := filepath.Join(path, "Contents", "Info.plist")
		m, plistErr := p.readPlist(ctx, plistPath)
		if plistErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			switch {
			case isMissingErr(plistErr):
				addDiag(Diagnostic{Level: LevelWarn, Code: CodePlistMissing, Message: plistErr.Error(), Target: path})
			case isPermissionErr(plistErr):
				addDiag(permissionDiagnostic(entry, plistPath, plistErr))
			default:
				addDiag(Diagnostic{Level: LevelWarn, Code: CodePlistParseFailed, Message: plistErr.Error(), Target: plistPath})
			}
			continue
		}
		bundleID := plistString(m, "CFBundleIdentifier")
		if len(filter) > 0 {
			if _, ok := filter[bundleID]; !ok {
				continue
			}
		}
		name := firstNonEmpty(
			plistString(m, "CFBundleDisplayName"),
			plistString(m, "CFBundleName"),
			strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
		)
		version := plistString(m, "CFBundleShortVersionString")
		build := plistString(m, "CFBundleVersion")
		if version == "" {
			version = build
		}
		var modTime time.Time
		if fi, err := os.Stat(path); err == nil {
			modTime = fi.ModTime()
		}
		bundles = append(bundles, bundleInfo{
			Path:         path,
			Name:         name,
			BundleID:     bundleID,
			Version:      version,
			BuildVersion: build,
			FeedURL:      plistString(m, "SUFeedURL"),
			ModTime:      modTime,
		})
	}
	return bundles, nil
}

func (p *appBundlePrimitive) hasMASReceipt(bundlePath string) (bool, error) {
	receipt := filepath.Join(bundlePath, "Contents", "_MASReceipt", "receipt")
	info, err := os.Stat(receipt)
	if err != nil {
		if isMissingErr(err) {
			return false, nil
		}
		return false, err
	}
	return !info.IsDir(), nil
}

// caskTokenUnderRoot returns the Cask token directory when path lies strictly
// below one of the declared, already-resolved Caskroom roots. Symlinks are
// resolved on path first, so a link stored inside a Caskroom that points to a
// bundle elsewhere is never classified by its lexical location. Only declared
// roots count: a path that merely contains a "Caskroom" component somewhere
// else is never treated as a Cask.
func caskTokenUnderRoot(roots []string, path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return caskTokenUnderResolvedRoots(roots, resolved)
}

// caskTokenUnderResolvedRoots matches an already symlink-resolved path against
// already symlink-resolved Caskroom roots. Containment is compared case-
// exactly: EvalSymlinks yields the canonical on-disk casing, so a differently
// cased sibling (only possible on a case-sensitive filesystem) is not inside
// the declared root.
func caskTokenUnderResolvedRoots(roots []string, resolved string) string {
	clean := filepath.Clean(resolved)
	for _, root := range roots {
		if root == clean || !underPath(root, clean) {
			continue
		}
		rel, err := filepath.Rel(root, clean)
		if err != nil {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) == 0 || parts[0] == "" || parts[0] == "." || parts[0] == ".." {
			continue
		}
		return parts[0]
	}
	return ""
}

// caskroomRoots expands and symlink-resolves the descriptor's declared
// Caskroom directories.
func (p *appBundlePrimitive) caskroomRoots(caskroomPaths []string) []string {
	var roots []string
	for _, raw := range caskroomPaths {
		expanded, err := p.deps.Guard.Expand(raw)
		if err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(expanded)
		if err != nil {
			continue
		}
		roots = append(roots, filepath.Clean(resolved))
	}
	return roots
}

// detectBrewCask finds a Homebrew Cask association for a bundle that lives in
// (or symlinks into) one of the descriptor's declared caskroom_paths, or by
// matching installed bundle identifiers inside those declared roots. Search
// locations are strictly declarative: this package never guesses a Homebrew
// prefix and never treats an undeclared "Caskroom" directory as one.
func (p *appBundlePrimitive) detectBrewCask(ctx context.Context, entry registry.Entry, bundlePath, bundleID string, caskroomPaths []string, addDiag func(Diagnostic)) (string, error) {
	roots := p.caskroomRoots(caskroomPaths)
	if len(roots) == 0 {
		return "", nil
	}
	if token := caskTokenUnderRoot(roots, bundlePath); token != "" {
		return token, nil
	}
	if bundleID == "" {
		return "", nil
	}
	return p.caskFromCaskroomPaths(ctx, entry, caskroomPaths, bundleID, addDiag)
}

func (p *appBundlePrimitive) caskFromCaskroomPaths(ctx context.Context, entry registry.Entry, caskroomPaths []string, bundleID string, addDiag func(Diagnostic)) (string, error) {
	for _, raw := range caskroomPaths {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		caskroom, err := p.deps.Guard.Expand(raw)
		if err != nil {
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: raw})
			continue
		}
		resolvedRoot, rerr := filepath.EvalSymlinks(caskroom)
		if rerr != nil {
			if isPermissionErr(rerr) {
				addDiag(permissionDiagnostic(entry, caskroom, rerr))
			} else if !isMissingErr(rerr) {
				addDiag(Diagnostic{Level: LevelWarn, Code: CodeInvalidPath, Message: rerr.Error(), Target: caskroom})
			}
			continue
		}
		tokens, err := os.ReadDir(caskroom)
		if err != nil {
			readDiagnostic(entry, caskroom, err, addDiag)
			continue
		}
		for _, tok := range tokens {
			if !tok.IsDir() {
				continue
			}
			tokenDir := filepath.Join(caskroom, tok.Name())
			versions, err := os.ReadDir(tokenDir)
			if err != nil {
				readDiagnostic(entry, tokenDir, err, addDiag)
				continue
			}
			for _, ver := range versions {
				if !ver.IsDir() || strings.HasPrefix(ver.Name(), ".") {
					continue
				}
				verDir := filepath.Join(tokenDir, ver.Name())
				apps, err := os.ReadDir(verDir)
				if err != nil {
					readDiagnostic(entry, verDir, err, addDiag)
					continue
				}
				for _, app := range apps {
					if !strings.EqualFold(filepath.Ext(app.Name()), ".app") {
						continue
					}
					bundlePath := filepath.Join(verDir, app.Name())
					// A symlink inside the Caskroom that points outside the
					// declared root must never be indexed under this token.
					resolvedBundle, serr := filepath.EvalSymlinks(bundlePath)
					if serr != nil {
						if isPermissionErr(serr) {
							addDiag(permissionDiagnostic(entry, bundlePath, serr))
						}
						continue
					}
					if resolvedRoot == resolvedBundle || !underPath(resolvedRoot, resolvedBundle) {
						continue
					}
					plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
					m, rerr := p.readPlist(ctx, plistPath)
					if rerr != nil {
						if ctx.Err() != nil {
							return "", ctx.Err()
						}
						switch {
						case isMissingErr(rerr):
						case isPermissionErr(rerr):
							addDiag(permissionDiagnostic(entry, plistPath, rerr))
						default:
							addDiag(Diagnostic{Level: LevelWarn, Code: CodePlistParseFailed, Message: rerr.Error(), Target: plistPath})
						}
						continue
					}
					if plistString(m, "CFBundleIdentifier") == bundleID {
						return tok.Name(), nil
					}
				}
			}
		}
	}
	return "", nil
}

// readDiagnostic reports a directory read failure honestly: permission
// problems become degraded diagnostics instead of a silently empty result.
func readDiagnostic(entry registry.Entry, target string, err error, addDiag func(Diagnostic)) {
	switch {
	case isMissingErr(err):
	case isPermissionErr(err):
		addDiag(permissionDiagnostic(entry, target, err))
	default:
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeInvalidPath, Message: err.Error(), Target: target})
	}
}

func bundleBaseMetadata(b bundleInfo, mas bool, cask string) map[string]string {
	m := map[string]string{
		"bundle_path":     b.Path,
		"current_version": b.Version,
	}
	if b.BundleID != "" {
		m["bundle_id"] = b.BundleID
	}
	if b.BuildVersion != "" {
		m["build_version"] = b.BuildVersion
	}
	if b.FeedURL != "" {
		m["feed_url"] = b.FeedURL
	}
	if mas {
		m["mas_receipt"] = "true"
	}
	if cask != "" {
		m["brew_cask"] = cask
	}
	return m
}

func describeAppItem(it Item) string {
	msg := it.Title
	switch {
	case it.CurrentVersion != "" && it.LatestVersion != "":
		msg += " " + it.CurrentVersion + " -> " + it.LatestVersion
	case it.CurrentVersion != "":
		msg += " " + it.CurrentVersion
	case it.LatestVersion != "":
		msg += " -> " + it.LatestVersion
	}
	if it.Metadata != nil {
		if u := it.Metadata["download_url"]; u != "" {
			msg += "; download " + u
		} else if u := it.Metadata["feed_url"]; u != "" {
			msg += "; feed " + u
		}
		switch it.Metadata["source"] {
		case "mas":
			msg += "; managed by Mac App Store"
		case "brew_cask":
			if c := it.Metadata["brew_cask"]; c != "" {
				msg += "; managed by Homebrew Cask " + c
			}
		}
	}
	msg += "; automatic installation is not performed"
	return msg
}

// DiscoverBundleIDs performs strictly read-only application bundle discovery
// and returns the identifiers of the installed bundles whose identifier is
// listed in bundleIDs. When scanPaths is empty the default application
// folders are used. Diagnostics are returned instead of being attached to a
// scan result so callers that only need presence checks (for example detect
// preconditions) can reuse the primitive's discovery without duplicating
// Info.plist parsing.
func (s *Set) DiscoverBundleIDs(ctx context.Context, scanPaths, bundleIDs []string) ([]string, []Diagnostic, error) {
	if len(scanPaths) == 0 && len(bundleIDs) > 0 {
		scanPaths = defaultBundleScanPaths
	}
	var diags []Diagnostic
	addDiag := func(d Diagnostic) { diags = append(diags, d) }
	probe := registry.Entry{
		ID:   "discover-bundles",
		Name: "Discover Bundles",
		Kind: registry.KindUpgrade,
	}
	bundles, err := s.appBundle.discoverBundles(ctx, probe, scanPaths, bundleIDs, addDiag)
	if err != nil {
		return nil, diags, err
	}
	ids := make([]string, 0, len(bundles))
	for _, b := range bundles {
		ids = append(ids, b.BundleID)
	}
	return ids, diags, nil
}

// Scan discovers application bundles and their caches. It is strictly
// read-only: Info.plist files, MAS receipts, Caskroom metadata, and Sparkle
// feeds are only read.
func (p *appBundlePrimitive) Scan(ctx context.Context, entry registry.Entry) (*ScanResult, error) {
	spec, err := appBundleSpecFor(entry)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }

	scanPaths := spec.ScanPaths
	if len(scanPaths) == 0 && len(spec.BundleIDs) > 0 {
		scanPaths = defaultBundleScanPaths
	}
	bundles, err := p.discoverBundles(ctx, entry, scanPaths, spec.BundleIDs, addDiag)
	if err != nil {
		return nil, err
	}

	seenIDs := make(map[string]int)
	emitItem := func(it Item) {
		id := it.ID
		if id == "" {
			id = it.Target
		}
		if seenIDs[id] > 0 {
			base := id
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s#%d", base, n)
				if seenIDs[candidate] == 0 {
					id = candidate
					break
				}
			}
		}
		seenIDs[id]++
		it.ID = id
		res.Items = append(res.Items, it)
	}

	for _, b := range bundles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		mas := false
		if spec.CheckMAS {
			var merr error
			mas, merr = p.hasMASReceipt(b.Path)
			if merr != nil && isPermissionErr(merr) {
				addDiag(permissionDiagnostic(entry, filepath.Join(b.Path, "Contents", "_MASReceipt", "receipt"), merr))
			}
		}
		cask := ""
		if spec.CheckBrewCask {
			var cerr error
			cask, cerr = p.detectBrewCask(ctx, entry, b.Path, b.BundleID, spec.CaskroomPaths, addDiag)
			if cerr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				addDiag(Diagnostic{Level: LevelWarn, Code: CodeInvalidPath, Message: cerr.Error(), Target: b.Path})
			}
		}

		emitted := false
		if spec.CheckSparkle && b.FeedURL != "" {
			feedSpec := &registry.HTTPReleaseSpec{URL: b.FeedURL, Format: "sparkle"}
			check, checkErr := p.release.CheckRelease(ctx, feedSpec, b.Version)
			if checkErr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				diag := releaseErrorDiagnostic(feedSpec, checkErr)
				diag.Level = LevelWarn
				diag.Code = CodeSparkleFailed
				if b.BundleID != "" {
					diag.Target = b.BundleID
				} else {
					diag.Target = b.Path
				}
				addDiag(diag)
			} else if check.UpdateAvailable && check.Latest != nil && check.Latest.Version != "" {
				md := bundleBaseMetadata(b, mas, cask)
				md["source"] = "sparkle"
				md["feed_url"] = b.FeedURL
				md["latest_version"] = check.Latest.Version
				md["update_available"] = "true"
				if check.Latest.DownloadURL != "" {
					md["download_url"] = check.Latest.DownloadURL
				} else if check.Latest.URL != "" {
					md["download_url"] = check.Latest.URL
				}
				if check.Latest.URL != "" && check.Latest.URL != b.FeedURL {
					md["release_url"] = check.Latest.URL
				}
				md["cached"] = boolStr(check.FromCache)
				itemID := b.BundleID
				if itemID == "" {
					itemID = b.Path
				}
				emitItem(Item{
					ID:             itemID,
					Title:          b.Name,
					Target:         b.Path,
					Kind:           entry.Kind,
					CurrentVersion: b.Version,
					LatestVersion:  check.Latest.Version,
					ModTime:        b.ModTime,
					Reason:         "sparkle update available",
					Metadata:       md,
				})
				emitted = true
			}
		}

		if emitted || (!mas && cask == "") {
			continue
		}
		md := bundleBaseMetadata(b, mas, cask)
		reason := "managed by Homebrew Cask"
		switch {
		case mas && cask != "":
			md["source"] = "mas"
			reason = "managed by Mac App Store and Homebrew Cask"
		case mas:
			md["source"] = "mas"
			reason = "managed by Mac App Store"
		default:
			md["source"] = "brew_cask"
		}
		itemID := b.BundleID
		if itemID == "" {
			itemID = b.Path
		}
		emitItem(Item{
			ID:             itemID,
			Title:          b.Name,
			Target:         b.Path,
			Kind:           entry.Kind,
			CurrentVersion: b.Version,
			ModTime:        b.ModTime,
			Reason:         reason,
			Metadata:       md,
		})
	}

	if len(spec.Caches) > 0 {
		fsEntry := entry
		fsSpec := &registry.FSSpec{
			Paths:  append([]string(nil), spec.Caches...),
			Action: "trash",
		}
		if spec.MaxAgeDays > 0 {
			fsSpec.MinAgeDays = spec.MaxAgeDays
		}
		fsEntry.Primitive = registry.PrimitiveSpec{Type: registry.PrimitiveFS, FS: fsSpec}
		cacheRes, cacheErr := p.fs.Scan(ctx, fsEntry)
		if cacheErr != nil {
			return nil, cacheErr
		}
		res.Diagnostics = append(res.Diagnostics, cacheRes.Diagnostics...)
		for _, it := range cacheRes.Items {
			md := cloneMetadata(it.Metadata)
			if md == nil {
				md = make(map[string]string)
			}
			md["cache"] = "true"
			md["source"] = "cache"
			it.Metadata = md
			emitItem(it)
		}
	}

	sortItems(res.Items)
	res.TotalBytes = totalItemBytes(res.Items)
	return res, nil
}

// Execute cleans cache items through the fs primitive and reports application
// discovery items as skipped/info results without touching /Applications.
//
// Cache items are only routed to the fs primitive by metadata; the fs
// primitive then re-validates every target against spec.Caches and the path
// guard, so a forged cache item can never reach outside the descriptor's
// declared caches.
func (p *appBundlePrimitive) Execute(ctx context.Context, entry registry.Entry, items []Item, opts ExecuteOptions) (*ExecuteResult, error) {
	spec, err := appBundleSpecFor(entry)
	if err != nil {
		return nil, err
	}
	res := &ExecuteResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }

	var cacheItems, appItems []Item
	for _, it := range items {
		if it.Metadata != nil && it.Metadata["cache"] == "true" {
			cacheItems = append(cacheItems, it)
		} else {
			appItems = append(appItems, it)
		}
	}

	if len(cacheItems) > 0 {
		fsEntry := entry
		fsSpec := &registry.FSSpec{
			Paths:  append([]string(nil), spec.Caches...),
			Action: "trash",
		}
		if spec.MaxAgeDays > 0 {
			fsSpec.MinAgeDays = spec.MaxAgeDays
		}
		fsEntry.Primitive = registry.PrimitiveSpec{Type: registry.PrimitiveFS, FS: fsSpec}
		cacheRes, cacheErr := p.fs.Execute(ctx, fsEntry, cacheItems, opts)
		if cacheRes != nil {
			res.Results = append(res.Results, cacheRes.Results...)
			res.BytesReclaimed += cacheRes.BytesReclaimed
			res.Diagnostics = append(res.Diagnostics, cacheRes.Diagnostics...)
		}
		if cacheErr != nil {
			// Completed cache cleanups are kept in the partial result.
			return res, cacheErr
		}
	}

	for _, it := range appItems {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if len(opts.SelectedItemIDs) > 0 && !opts.SelectedItemIDs[it.ID] {
			res.Results = append(res.Results, skippedResult(it, ActionUpgrade))
			continue
		}
		r := ItemResult{Item: it, Action: ActionUpgrade}
		msg := describeAppItem(it)
		if opts.DryRun {
			r.Status = StatusDryRun
			r.Output = msg
			res.Results = append(res.Results, r)
			continue
		}
		r.Status = StatusSkipped
		r.Output = msg
		addDiag(Diagnostic{Level: LevelInfo, Code: CodeManualInstall, Message: msg, Target: it.Target})
		res.Results = append(res.Results, r)
	}
	return res, nil
}
