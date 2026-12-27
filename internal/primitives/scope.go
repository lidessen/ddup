package primitives

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// pathScope answers one question for Execute: would this descriptor's scan
// have produced this exact target?
//
// Execute re-validates every item against the scope of the descriptor it is
// executing, so a tampered, stale, or hand-crafted plan can never widen what
// an entry is allowed to touch. Matching mirrors Scan and is performed on
// symlink-resolved paths only: a target whose parent resolves outside the
// descriptor root is rejected even when it looks lexically inside it.
type pathScope struct {
	guard       *safety.PathGuard
	roots       []scopeRoot
	patterns    []string
	excludes    []string
	maxDepth    int
	selectors   bool
	includeDirs bool
	// descendants marks scopes that only bound targets by root containment
	// (git.worktree). fs scopes additionally mirror Scan's item-selection
	// rules: selectors, Exclude on every ancestor, depth, and IncludeDirs.
	descendants bool
	// followRootSymlinks decides whether a configured root that is itself a
	// symlink also authorizes the resolved referent subtree (git.worktree
	// discovery follows such roots) or only the link itself (fs).
	followRootSymlinks bool
}

type scopeRoot struct {
	// resolved is the symlink-resolved root, or for a glob root the resolved
	// literal prefix joined with the remaining pattern.
	resolved string
	// lexical is the expanded, lexically cleaned root (or glob pattern).
	lexical string
	// link is the symlink itself as Scan sees it (resolved parent plus the
	// link's own name) when the configured root is a symlink. Scan records
	// such a root as a direct item without ever walking through it.
	link string
	glob bool
}

// newFSScope builds the scope of an fs descriptor. fs scans record a
// configured symlink root as the symlink item itself and never walk through
// it, so an explicit symlink root is an exact-only match on the link and does
// not authorize its referent.
func newFSScope(guard *safety.PathGuard, spec *registry.FSSpec) pathScope {
	return pathScope{
		guard:              guard,
		roots:              newScopeRoots(guard, spec.Paths, false),
		patterns:           spec.Patterns,
		excludes:           spec.Exclude,
		maxDepth:           spec.MaxDepth,
		selectors:          hasSelectors(spec),
		includeDirs:        spec.IncludeDirs,
		followRootSymlinks: false,
	}
}

// newRootScope builds a scope of plain roots: a target is in scope when its
// resolved path is equal to or below one of the configured paths. Git
// discovery follows a symlinked root directory (for example a workspace root
// mounted elsewhere), so a symlink root also authorizes the referent subtree.
func newRootScope(guard *safety.PathGuard, paths []string) pathScope {
	return pathScope{
		guard:              guard,
		roots:              newScopeRoots(guard, paths, true),
		descendants:        true,
		followRootSymlinks: true,
	}
}

func newScopeRoots(guard *safety.PathGuard, paths []string, followRootSymlinks bool) []scopeRoot {
	var roots []scopeRoot
	for _, raw := range paths {
		expanded, err := guard.Expand(raw)
		if err != nil {
			// An unexpandable root can never contain a target.
			continue
		}
		root := scopeRoot{glob: hasGlobMeta(expanded), lexical: expanded}
		if root.glob {
			prefix, rest := splitGlobPrefix(expanded)
			if prefix == "" {
				continue
			}
			assessment, assessErr := guard.Assess(prefix)
			if assessErr != nil {
				continue
			}
			root.resolved = filepath.Join(assessment.Resolved, rest)
		} else if info, lerr := os.Lstat(expanded); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			// Scan records a configured symlink root as the symlink itself
			// and never walks through it, so the root is an exact-only match
			// on the link's identity; its referent is NOT a valid target.
			parent, perr := guard.Assess(filepath.Dir(expanded))
			if perr != nil {
				continue
			}
			root.link = filepath.Join(parent.Resolved, filepath.Base(expanded))
			if followRootSymlinks {
				assessment, assessErr := guard.Assess(expanded)
				if assessErr != nil {
					continue
				}
				root.resolved = assessment.Resolved
			}
		} else {
			assessment, assessErr := guard.Assess(expanded)
			if assessErr != nil {
				continue
			}
			root.resolved = assessment.Resolved
		}
		roots = append(roots, root)
	}
	return roots
}

// contains reports whether target lies within the descriptor's scope.
func (s pathScope) contains(target string) bool {
	if s.guard == nil {
		return false
	}
	resolved, lexical, isDir, ok := s.resolveTarget(target)
	if !ok {
		return false
	}
	for _, root := range s.roots {
		// A configured symlink root is recorded by Scan as the symlink item
		// itself, never as something reached through it.
		if root.link != "" && root.link == resolved {
			return true
		}
		if root.resolved == "" {
			continue
		}
		matched, ok := root.match(root.resolved, resolved)
		if !ok {
			continue
		}
		if s.accepts(root, matched, lexical, isDir) {
			return true
		}
	}
	return false
}

// resolveTarget returns the resolved and lexical paths used for scope
// comparison. A symlink is compared by its resolved parent plus its own name,
// so deleting a symlink that lives inside the root stays in scope while a
// file reached through a symlinked directory that escapes the root does not.
// Everything else is compared by its fully resolved path.
func (s pathScope) resolveTarget(target string) (resolved, lexical string, isDir bool, ok bool) {
	expanded, err := s.guard.Expand(target)
	if err != nil {
		expanded = filepath.Clean(target)
	}
	info, lstatErr := os.Lstat(target)
	if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
		parent, err := s.guard.Assess(filepath.Dir(target))
		if err != nil {
			return "", "", false, false
		}
		return filepath.Join(parent.Resolved, filepath.Base(target)), expanded, false, true
	}
	assessment, err := s.guard.Assess(target)
	if err != nil {
		return "", "", false, false
	}
	return assessment.Resolved, expanded, lstatErr == nil && info.IsDir(), true
}

// match reports whether target lies within this root and returns the target
// re-anchored on the root's spelling for selector evaluation.
//
// Plain roots compare canonical paths case-exactly first. A case-only prefix
// difference is accepted only when the target's prefix at the root's depth is
// literally the same on-disk directory inode as the root: on case-insensitive
// filesystems two spellings of one directory share their (dev, ino), while on
// case-sensitive filesystems distinct siblings do not and stay rejected.
func (r scopeRoot) match(root, target string) (string, bool) {
	if r.glob {
		if matchPath(root, target) {
			return target, true
		}
		return "", false
	}
	return samePathContained(root, target)
}

// samePathContained reports whether target is root itself or lies below it,
// returning target re-anchored on root's spelling.
func samePathContained(root, target string) (string, bool) {
	if underPath(root, target) {
		return target, true
	}
	if !underPathFold(root, target) {
		return "", false
	}
	prefix, ok := ancestorAtRootDepth(root, target)
	if !ok {
		return "", false
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	prefixInfo, err := os.Stat(prefix)
	if err != nil {
		return "", false
	}
	if !os.SameFile(rootInfo, prefixInfo) {
		return "", false
	}
	rest := target[len(prefix):]
	if rest == "" {
		return root, true
	}
	return root + rest, true
}

// ancestorAtRootDepth returns the prefix of target with the same number of
// path components as root, or false when target is shallower than root or
// the volumes differ.
func ancestorAtRootDepth(root, target string) (string, bool) {
	rootVol, rootParts := splitPathComponents(root)
	targetVol, targetParts := splitPathComponents(target)
	if rootVol != targetVol || len(rootParts) == 0 || len(targetParts) < len(rootParts) {
		return "", false
	}
	prefix := rootVol + string(filepath.Separator) + strings.Join(targetParts[:len(rootParts)], string(filepath.Separator))
	return prefix, true
}

func splitPathComponents(p string) (string, []string) {
	vol := filepath.VolumeName(p)
	rest := strings.TrimPrefix(p[len(vol):], string(filepath.Separator))
	rest = strings.TrimSuffix(rest, string(filepath.Separator))
	if rest == "" {
		return vol, nil
	}
	return vol, strings.Split(rest, string(filepath.Separator))
}

// accepts applies the descriptor's item-selection rules to a resolved target
// that matched a root. Exclude is evaluated against both the resolved and the
// lexical path relative to the root, so an excluded symlink ancestor cannot be
// bypassed by pointing inside the root.
func (s pathScope) accepts(root scopeRoot, target, lexical string, isDir bool) bool {
	if s.descendants {
		return true
	}
	base := filepath.Base(target)
	var rel, lexRel string
	depth := 0
	if root.glob {
		// Glob matches are never deeper than the matched path itself.
		rel = base
		lexRel = base
		depth = 1
	} else {
		computed, err := filepath.Rel(root.resolved, target)
		if err != nil {
			return false
		}
		rel = filepath.ToSlash(computed)
		switch {
		case rel == ".":
			depth = 0
		case rel == ".." || strings.HasPrefix(rel, "../"):
			return false
		default:
			depth = strings.Count(rel, "/") + 1
		}
		if root.lexical != "" {
			if computedLex, ok := relativeUnder(root.lexical, lexical); ok {
				lexRel = computedLex
			}
		}
	}
	if s.excluded(rel) || (lexRel != "" && s.excluded(lexRel)) {
		return false
	}
	if len(s.patterns) > 0 && !matchesAnyPattern(s.patterns, rel, base) {
		return false
	}
	if root.glob {
		return !isDir || s.includeDirs
	}
	if !s.selectors {
		// Without selectors Scan records only the root itself.
		return depth == 0
	}
	// With selectors the walk root itself is never an item, traversal depth
	// bounds items, and directories are only recorded with IncludeDirs.
	if depth == 0 || depth > s.effectiveMaxDepth() {
		return false
	}
	return !isDir || s.includeDirs
}

func relEscapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, "../")
}

// relativeUnder returns target's slash-separated path relative to root.
// Exact containment is the fast path; a case-only prefix difference is
// accepted only when the target's prefix is the same on-disk directory inode
// as root (case-insensitive filesystems), mirroring samePathContained. It
// returns false when target is not under root.
func relativeUnder(root, target string) (string, bool) {
	if underPath(root, target) {
		rel, err := filepath.Rel(root, target)
		if err != nil {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	if !underPathFold(root, target) {
		return "", false
	}
	prefix, ok := ancestorAtRootDepth(root, target)
	if !ok {
		return "", false
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	prefixInfo, err := os.Stat(prefix)
	if err != nil {
		return "", false
	}
	if !os.SameFile(rootInfo, prefixInfo) {
		return "", false
	}
	rest := strings.TrimPrefix(target[len(prefix):], string(filepath.Separator))
	if rest == "" {
		return ".", true
	}
	return filepath.ToSlash(rest), true
}

func (s pathScope) effectiveMaxDepth() int {
	if s.maxDepth <= 0 {
		return defaultFSMaxDepth
	}
	return s.maxDepth
}

// excluded reports whether rel or any of its ancestor directories matches the
// descriptor's Exclude patterns. Scan skips a matching directory together
// with its whole subtree, so nothing below an excluded ancestor is in scope.
func (s pathScope) excluded(rel string) bool {
	if len(s.excludes) == 0 || rel == "." || rel == "" {
		return false
	}
	parts := strings.Split(rel, "/")
	for i := 1; i <= len(parts); i++ {
		prefix := strings.Join(parts[:i], "/")
		if matchesAnyPattern(s.excludes, prefix, parts[i-1]) {
			return true
		}
	}
	return false
}

// protectedDescendant reports the first protected root (core or
// user-configured extra_protected_paths) that lies inside dir. Trashing or
// removing dir would take that root with it, so whole-directory operations on
// dir are refused. This is a deny list, so it matches case-insensitively like
// PathGuard's own protection checks.
func protectedDescendant(guard *safety.PathGuard, dir string) (string, bool) {
	roots := append(guard.ExactProtectedRoots(), guard.SubtreeProtectedRoots()...)
	for _, variant := range scopeVariants(dir) {
		for _, root := range roots {
			if root == string(filepath.Separator) {
				continue
			}
			if !strings.EqualFold(variant, root) && underPathFold(variant, root) {
				return root, true
			}
		}
	}
	return "", false
}

// scopeVariants returns the lexical and symlink-resolved forms of a concrete
// path.
func scopeVariants(path string) []string {
	clean := filepath.Clean(path)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		out = append(out, resolved)
	}
	return out
}

// splitGlobPrefix splits a pattern into its literal directory prefix and the
// remaining components (the first of which contains glob metacharacters).
// It returns an empty rest when the path has no metacharacters.
func splitGlobPrefix(pattern string) (prefix, rest string) {
	sep := string(filepath.Separator)
	volume := filepath.VolumeName(pattern)
	components := strings.Split(strings.TrimPrefix(pattern[len(volume):], sep), sep)
	for i, component := range components {
		if !hasGlobMeta(component) {
			continue
		}
		prefix = volume + sep
		if i > 0 {
			prefix = filepath.Join(append([]string{volume + sep}, components[:i]...)...)
		}
		return prefix, filepath.Join(components[i:]...)
	}
	return "", ""
}

// matchPath matches a glob pattern against a whole canonical path,
// case-sensitively.
func matchPath(pattern, name string) bool {
	ok, err := filepath.Match(pattern, name)
	return err == nil && ok
}

// underPathFold reports whether target is root itself or lies below it,
// comparing case-insensitively.
func underPathFold(root, target string) bool {
	if strings.EqualFold(root, target) {
		return true
	}
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return len(target) > len(prefix) && strings.EqualFold(target[:len(prefix)], prefix)
}

// underPath reports whether target is root itself or lies below it, comparing
// case-sensitively. Callers use it on canonical paths whose casing already
// reflects the on-disk names.
func underPath(root, target string) bool {
	if root == target {
		return true
	}
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return len(target) > len(prefix) && target[:len(prefix)] == prefix
}
