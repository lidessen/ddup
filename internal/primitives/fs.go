package primitives

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

type fsPrimitive struct {
	deps Dependencies
}

func fsSpecFor(entry registry.Entry) (*registry.FSSpec, error) {
	if entry.Primitive.FS == nil || entry.Primitive.Type != registry.PrimitiveFS {
		return nil, fmt.Errorf("%w: entry %q: missing fs spec", ErrInvalidSpec, entry.ID)
	}
	return entry.Primitive.FS, nil
}

func fsAction(spec *registry.FSSpec) string {
	if spec.Action == "remove" {
		return ActionRemove
	}
	return ActionTrash
}

func hasGlobMeta(p string) bool {
	return strings.ContainsAny(p, "*?[")
}

func hasSelectors(spec *registry.FSSpec) bool {
	return len(spec.Patterns) > 0 || len(spec.Exclude) > 0 || spec.MaxDepth > 0 ||
		spec.MinAgeDays > 0 || spec.MinSizeBytes > 0 || spec.IncludeDirs
}

// matchPattern matches a glob pattern against a basename and, when the pattern
// contains a slash, against the slash-separated relative path.
func matchPattern(pattern, rel, name string) bool {
	p := filepath.ToSlash(pattern)
	if ok, err := path.Match(p, name); err == nil && ok {
		return true
	}
	if strings.Contains(p, "/") {
		if ok, err := path.Match(p, rel); err == nil && ok {
			return true
		}
	}
	return false
}

func matchesAnyPattern(patterns []string, rel, name string) bool {
	for _, p := range patterns {
		if matchPattern(p, rel, name) {
			return true
		}
	}
	return false
}

func guardDiagnostic(entry registry.Entry, target string, err error) Diagnostic {
	switch {
	case isProtectedErr(err):
		return Diagnostic{Level: LevelWarn, Code: CodePathProtected, Message: err.Error(), Target: target}
	case isPermissionErr(err):
		return permissionDiagnostic(entry, target, err)
	default:
		return Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: target}
	}
}

// Scan performs a strictly read-only filesystem scan.
func (p *fsPrimitive) Scan(ctx context.Context, entry registry.Entry) (*ScanResult, error) {
	spec, err := fsSpecFor(entry)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }
	seen := make(map[string]struct{})
	cutoff := time.Time{}
	if spec.MinAgeDays > 0 {
		cutoff = nowFunc(p.deps).Add(-time.Duration(spec.MinAgeDays) * 24 * time.Hour)
	}

	for _, rawRoot := range spec.Paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		expanded, err := p.deps.Guard.Expand(rawRoot)
		if err != nil {
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: rawRoot})
			continue
		}
		if hasGlobMeta(expanded) {
			for _, m := range p.expandGlob(entry, expanded, addDiag) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				p.considerGlobMatch(ctx, entry, spec, m, cutoff, res, seen, addDiag)
			}
			continue
		}
		if err := p.deps.Guard.Check(expanded); err != nil {
			addDiag(guardDiagnostic(entry, expanded, err))
			continue
		}
		info, statErr := os.Lstat(expanded)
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
			p.recordDirectFile(entry, spec, expanded, info, cutoff, res, seen)
			continue
		}
		if !hasSelectors(spec) {
			if root, protected := protectedDescendant(p.deps.Guard, expanded); protected {
				addDiag(protectedDescendantDiagnostic(entry, expanded, root))
				continue
			}
			stats := p.dirStats(ctx, expanded, entry, addDiag)
			p.recordItem(entry, spec, expanded, stats.size, stats.modTime(info.ModTime()), res, seen)
			continue
		}
		if walkErr := p.walkRoot(ctx, entry, spec, expanded, cutoff, res, seen, addDiag); walkErr != nil {
			return nil, walkErr
		}
	}

	sortItems(res.Items)
	res.TotalBytes = totalItemBytes(res.Items)
	return res, nil
}

func (p *fsPrimitive) recordDirectFile(entry registry.Entry, spec *registry.FSSpec, target string, info os.FileInfo, cutoff time.Time, res *ScanResult, seen map[string]struct{}) {
	if err := p.deps.Guard.Check(target); err != nil {
		res.Diagnostics = append(res.Diagnostics, guardDiagnostic(entry, target, err))
		return
	}
	if spec.MinSizeBytes > 0 && info.Size() < spec.MinSizeBytes {
		return
	}
	if spec.MinAgeDays > 0 && info.ModTime().After(cutoff) {
		return
	}
	p.recordItem(entry, spec, target, info.Size(), info.ModTime(), res, seen)
}

func (p *fsPrimitive) considerGlobMatch(ctx context.Context, entry registry.Entry, spec *registry.FSSpec, target string, cutoff time.Time, res *ScanResult, seen map[string]struct{}, addDiag func(Diagnostic)) {
	if _, dup := seen[target]; dup {
		return
	}
	if err := p.deps.Guard.Check(target); err != nil {
		addDiag(guardDiagnostic(entry, target, err))
		return
	}
	info, err := os.Lstat(target)
	if err != nil {
		if isMissingErr(err) {
			return
		}
		if isPermissionErr(err) {
			addDiag(permissionDiagnostic(entry, target, err))
			return
		}
		addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: target})
		return
	}
	isDir := info.IsDir()
	if isDir && !spec.IncludeDirs {
		return
	}
	if isDir {
		if root, protected := protectedDescendant(p.deps.Guard, target); protected {
			addDiag(protectedDescendantDiagnostic(entry, target, root))
			return
		}
	}
	base := filepath.Base(target)
	if len(spec.Patterns) > 0 && !matchesAnyPattern(spec.Patterns, base, base) {
		return
	}
	if len(spec.Exclude) > 0 && matchesAnyPattern(spec.Exclude, base, base) {
		return
	}
	size := info.Size()
	modTime := info.ModTime()
	if isDir {
		stats := p.dirStats(ctx, target, entry, addDiag)
		size = stats.size
		modTime = stats.modTime(modTime)
	}
	if spec.MinSizeBytes > 0 && size < spec.MinSizeBytes {
		return
	}
	if spec.MinAgeDays > 0 && modTime.After(cutoff) {
		return
	}
	p.recordItem(entry, spec, target, size, modTime, res, seen)
}

func (p *fsPrimitive) walkRoot(ctx context.Context, entry registry.Entry, spec *registry.FSSpec, root string, cutoff time.Time, res *ScanResult, seen map[string]struct{}, addDiag func(Diagnostic)) error {
	maxDepth := spec.MaxDepth
	if maxDepth <= 0 {
		maxDepth = defaultFSMaxDepth
	}
	walkErr := filepath.WalkDir(root, func(current string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if isPermissionErr(err) {
				addDiag(permissionDiagnostic(entry, current, err))
			} else if !isMissingErr(err) {
				addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: current})
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if current == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, current)
		if relErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		depth := strings.Count(relSlash, "/") + 1
		isDir := d.IsDir()
		if depth > maxDepth {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if len(spec.Exclude) > 0 && matchesAnyPattern(spec.Exclude, relSlash, d.Name()) {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if isDir && !spec.IncludeDirs {
			return nil
		}
		if len(spec.Patterns) > 0 && !matchesAnyPattern(spec.Patterns, relSlash, d.Name()) {
			return nil
		}
		if _, dup := seen[current]; dup {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if guardErr := p.deps.Guard.Check(current); guardErr != nil {
			addDiag(guardDiagnostic(entry, current, guardErr))
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			if isPermissionErr(infoErr) {
				addDiag(permissionDiagnostic(entry, current, infoErr))
			} else if !isMissingErr(infoErr) {
				addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: infoErr.Error(), Target: current})
			}
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		size := info.Size()
		modTime := info.ModTime()
		if isDir {
			if root, protected := protectedDescendant(p.deps.Guard, current); protected {
				addDiag(protectedDescendantDiagnostic(entry, current, root))
				return filepath.SkipDir
			}
			stats := p.dirStats(ctx, current, entry, addDiag)
			size = stats.size
			modTime = stats.modTime(modTime)
		}
		if spec.MinSizeBytes > 0 && size < spec.MinSizeBytes {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if spec.MinAgeDays > 0 && modTime.After(cutoff) {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		p.recordItem(entry, spec, current, size, modTime, res, seen)
		if isDir {
			return filepath.SkipDir
		}
		return nil
	})
	if walkErr != nil {
		if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
			return walkErr
		}
		addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: walkErr.Error(), Target: root})
	}
	return nil
}

func (p *fsPrimitive) recordItem(entry registry.Entry, spec *registry.FSSpec, target string, size int64, modTime time.Time, res *ScanResult, seen map[string]struct{}) {
	if _, dup := seen[target]; dup {
		return
	}
	seen[target] = struct{}{}
	res.Items = append(res.Items, Item{
		ID:       target,
		Title:    filepath.Base(target),
		Target:   target,
		Kind:     entry.Kind,
		Bytes:    size,
		ModTime:  modTime,
		Metadata: map[string]string{"action": fsAction(spec)},
	})
}

// expandGlob expands a path containing glob metacharacters one component at a
// time. Unlike filepath.Glob it reports unreadable directories instead of
// silently returning no matches, so permission problems surface as explicit
// degraded diagnostics rather than an empty scan.
func (p *fsPrimitive) expandGlob(entry registry.Entry, pattern string, addDiag func(Diagnostic)) []string {
	sep := string(filepath.Separator)
	volume := filepath.VolumeName(pattern)
	components := strings.Split(strings.TrimPrefix(pattern[len(volume):], sep), sep)
	matches := []string{volume + sep}
	for i, component := range components {
		if component == "" || component == "." {
			continue
		}
		hasMore := i < len(components)-1
		if !hasGlobMeta(component) {
			next := make([]string, 0, len(matches))
			for _, m := range matches {
				next = append(next, filepath.Join(m, component))
			}
			matches = next
			continue
		}
		var next []string
		for _, dir := range matches {
			entries, err := os.ReadDir(dir)
			if err != nil {
				if isMissingErr(err) || errors.Is(err, syscall.ENOTDIR) {
					continue
				}
				if isPermissionErr(err) {
					addDiag(permissionDiagnostic(entry, dir, err))
					continue
				}
				addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: dir})
				continue
			}
			for _, de := range entries {
				ok, matchErr := filepath.Match(component, de.Name())
				if matchErr != nil {
					addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: matchErr.Error(), Target: pattern})
					return nil
				}
				if !ok {
					continue
				}
				if hasMore && !de.IsDir() && de.Type()&fs.ModeSymlink == 0 {
					continue
				}
				next = append(next, filepath.Join(dir, de.Name()))
			}
		}
		matches = next
	}
	sort.Strings(matches)
	return matches
}

func protectedDescendantDiagnostic(entry registry.Entry, dir, root string) Diagnostic {
	return Diagnostic{
		Level: LevelWarn,
		Code:  CodePathProtected,
		Message: fmt.Sprintf("directory %q contains protected path %q; whole-directory cleanup of %q is refused",
			dir, root, entry.ID),
		Target: dir,
	}
}

// dirStats computes the recursive byte size of root and the newest modification
// time anywhere in its tree without following symlinks out of the tree.
// Permission failures are reported as degraded diagnostics.
type dirStats struct {
	size   int64
	newest time.Time
}

// modTime returns the newest observed modification time, falling back to
// fallback when the tree could not be inspected.
func (s dirStats) modTime(fallback time.Time) time.Time {
	if s.newest.IsZero() {
		return fallback
	}
	return s.newest
}

func (p *fsPrimitive) dirStats(ctx context.Context, root string, entry registry.Entry, addDiag func(Diagnostic)) dirStats {
	var stats dirStats
	track := func(t time.Time) {
		if stats.newest.IsZero() || t.After(stats.newest) {
			stats.newest = t
		}
	}
	if info, err := os.Lstat(root); err == nil {
		track(info.ModTime())
	}
	_ = filepath.WalkDir(root, func(current string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if isPermissionErr(err) {
				addDiag(permissionDiagnostic(entry, current, err))
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			if isPermissionErr(infoErr) {
				addDiag(permissionDiagnostic(entry, current, infoErr))
			}
			return nil
		}
		track(info.ModTime())
		if d.IsDir() {
			return nil
		}
		if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			stats.size += info.Size()
		}
		return nil
	})
	return stats
}

// dirSize computes the recursive byte size of root without following symlinks
// out of the tree. Permission failures are reported as degraded diagnostics.
func (p *fsPrimitive) dirSize(ctx context.Context, root string, entry registry.Entry, addDiag func(Diagnostic)) int64 {
	return p.dirStats(ctx, root, entry, addDiag).size
}

// Execute trashes or permanently removes the selected filesystem targets.
func (p *fsPrimitive) Execute(ctx context.Context, entry registry.Entry, items []Item, opts ExecuteOptions) (*ExecuteResult, error) {
	spec, err := fsSpecFor(entry)
	if err != nil {
		return nil, err
	}
	mode := opts.DeletionMode
	if mode == "" {
		if spec.Action == "remove" {
			mode = safety.DeletionPermanent
		} else {
			mode = safety.DeletionTrash
		}
	}
	if mode != safety.DeletionTrash && mode != safety.DeletionPermanent {
		return nil, fmt.Errorf("%w: unknown deletion mode %q", ErrInvalidSpec, mode)
	}
	action := ActionTrash
	if mode == safety.DeletionPermanent {
		action = ActionRemove
	}
	res := &ExecuteResult{EntryID: entry.ID}
	addDiag := func(d Diagnostic) { res.Diagnostics = append(res.Diagnostics, d) }
	scope := newFSScope(p.deps.Guard, spec)

	for _, it := range items {
		if err := ctx.Err(); err != nil {
			// Completed mutations are never discarded: return them with the
			// cancellation so callers can still audit what already happened.
			return res, err
		}
		if len(opts.SelectedItemIDs) > 0 && !opts.SelectedItemIDs[it.ID] {
			res.Results = append(res.Results, skippedResult(it, action))
			continue
		}
		r := p.executeItem(ctx, entry, it, mode, action, opts, scope, addDiag)
		res.Results = append(res.Results, r)
		res.BytesReclaimed += r.BytesReclaimed
	}
	return res, nil
}

func (p *fsPrimitive) executeItem(ctx context.Context, entry registry.Entry, it Item, mode safety.DeletionMode, action string, opts ExecuteOptions, scope pathScope, addDiag func(Diagnostic)) ItemResult {
	r := ItemResult{Item: it, Action: action}
	target := it.Target
	if target == "" {
		target = it.ID
	}
	if err := p.deps.Guard.Check(target); err != nil {
		switch {
		case isProtectedErr(err):
			r.Status = StatusBlocked
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelWarn, Code: CodePathProtected, Message: err.Error(), Target: target})
		case isPermissionErr(err):
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(permissionDiagnostic(entry, target, err))
		default:
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelError, Code: CodeInvalidPath, Message: err.Error(), Target: target})
		}
		return r
	}
	// Re-validate the target against the descriptor's own scope: items may
	// come from a stale or tampered plan, and must never widen what this
	// entry is allowed to touch.
	if !scope.contains(target) {
		r.Status = StatusBlocked
		r.Error = fmt.Sprintf("target %q is outside the scope of entry %q", target, entry.ID)
		addDiag(Diagnostic{Level: LevelWarn, Code: CodeOutOfScope, Message: r.Error, Target: target})
		return r
	}
	if info, statErr := os.Lstat(target); statErr == nil && info.IsDir() {
		if root, protected := protectedDescendant(p.deps.Guard, target); protected {
			r.Status = StatusBlocked
			r.Error = fmt.Sprintf("directory %q contains protected path %q", target, root)
			addDiag(protectedDescendantDiagnostic(entry, target, root))
			return r
		}
	}
	if opts.DryRun {
		r.Status = StatusDryRun
		if mode == safety.DeletionTrash {
			r.Output = "would trash " + target
		} else {
			r.Output = "would remove " + target
		}
		return r
	}
	if _, err := os.Lstat(target); err != nil {
		if isMissingErr(err) {
			r.Status = StatusSkipped
			r.Output = "target no longer exists"
			return r
		}
		r.Status = StatusFailed
		r.Error = err.Error()
		if isPermissionErr(err) {
			addDiag(permissionDiagnostic(entry, target, err))
		} else {
			addDiag(Diagnostic{Level: LevelError, Code: CodeExecuteFailed, Message: err.Error(), Target: target})
		}
		return r
	}
	size := p.pathSize(ctx, target, entry, addDiag)
	if size < 0 {
		size = 0
	}
	if mode == safety.DeletionTrash {
		trashPath, err := p.moveToTrash(ctx, target)
		if err != nil {
			r.Status = StatusFailed
			r.Error = err.Error()
			addDiag(Diagnostic{Level: LevelError, Code: CodeExecuteFailed, Message: err.Error(), Target: target})
			return r
		}
		r.Status = StatusOK
		r.TrashPath = trashPath
		r.BytesReclaimed = size
		r.Output = "moved to " + trashPath
		return r
	}
	if err := os.RemoveAll(target); err != nil {
		r.Status = StatusFailed
		r.Error = err.Error()
		addDiag(Diagnostic{Level: LevelError, Code: CodeExecuteFailed, Message: err.Error(), Target: target})
		return r
	}
	r.Status = StatusOK
	r.BytesReclaimed = size
	r.Output = "removed"
	return r
}

func (p *fsPrimitive) pathSize(ctx context.Context, target string, entry registry.Entry, addDiag func(Diagnostic)) int64 {
	info, err := os.Lstat(target)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	return p.dirSize(ctx, target, entry, addDiag)
}
