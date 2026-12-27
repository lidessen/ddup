package primitives

import (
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
// an entry is allowed to touch. Matching mirrors Scan: roots are expanded and
// compared in both their lexical and symlink-resolved forms, case-insensitively
// like PathGuard, globs match whole paths without crossing separators, and the
// descriptor's Exclude/Patterns/MaxDepth selectors are applied again.
type pathScope struct {
	roots     []scopeRoot
	patterns  []string
	excludes  []string
	maxDepth  int
	selectors bool
}

type scopeRoot struct {
	// variants holds the lexical and symlink-resolved forms of the root.
	variants []string
	glob     bool
}

// newFSScope builds the scope of an fs descriptor.
func newFSScope(guard *safety.PathGuard, spec *registry.FSSpec) pathScope {
	return pathScope{
		roots:     newScopeRoots(guard, spec.Paths),
		patterns:  spec.Patterns,
		excludes:  spec.Exclude,
		maxDepth:  spec.MaxDepth,
		selectors: hasSelectors(spec),
	}
}

// newRootScope builds a scope of plain roots: a target is in scope when it is
// equal to or below one of the configured paths.
func newRootScope(guard *safety.PathGuard, paths []string) pathScope {
	return pathScope{roots: newScopeRoots(guard, paths)}
}

func newScopeRoots(guard *safety.PathGuard, paths []string) []scopeRoot {
	var roots []scopeRoot
	for _, raw := range paths {
		expanded, err := guard.Expand(raw)
		if err != nil {
			// An unexpandable root can never contain a target.
			continue
		}
		roots = append(roots, scopeRoot{variants: scopeVariants(expanded), glob: hasGlobMeta(expanded)})
	}
	return roots
}

// contains reports whether target lies within the descriptor's scope.
func (s pathScope) contains(target string) bool {
	targetVariants := scopeVariants(target)
	for _, root := range s.roots {
		for _, rv := range root.variants {
			for _, tv := range targetVariants {
				if !root.matches(rv, tv) {
					continue
				}
				if s.accepts(root, rv, tv) {
					return true
				}
			}
		}
	}
	return false
}

func (r scopeRoot) matches(root, target string) bool {
	if r.glob {
		return matchPathFold(root, target)
	}
	return underPathFold(root, target)
}

// accepts applies the descriptor's selectors to a target that matched a root.
func (s pathScope) accepts(root scopeRoot, rootPath, target string) bool {
	base := filepath.Base(target)
	var rel string
	depth := 0
	if root.glob {
		// Glob matches are never deeper than the matched path itself.
		rel = base
		depth = 1
	} else {
		computed, err := filepath.Rel(rootPath, target)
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
	}
	if len(s.excludes) > 0 && matchesAnyPattern(s.excludes, rel, base) {
		return false
	}
	if len(s.patterns) > 0 && !matchesAnyPattern(s.patterns, rel, base) {
		return false
	}
	if s.selectors {
		// With selectors the walk root itself is never an item, and items
		// are bounded by the traversal depth.
		if depth == 0 {
			return false
		}
		maxDepth := s.maxDepth
		if maxDepth <= 0 {
			maxDepth = defaultFSMaxDepth
		}
		if depth > maxDepth {
			return false
		}
	}
	return true
}

// scopeVariants returns the lexical and symlink-resolved forms of path. For a
// glob pattern only the literal prefix is resolved.
func scopeVariants(path string) []string {
	clean := filepath.Clean(path)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		out = append(out, resolved)
	}
	if prefix, rest := splitGlobPrefix(clean); rest != "" {
		if resolved, err := filepath.EvalSymlinks(prefix); err == nil {
			if variant := filepath.Join(resolved, rest); variant != clean {
				out = append(out, variant)
			}
		}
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

// matchPathFold matches a glob pattern against a whole path, falling back to a
// case-insensitive comparison like PathGuard's protection matching.
func matchPathFold(pattern, name string) bool {
	if ok, err := filepath.Match(pattern, name); err == nil && ok {
		return true
	}
	ok, err := filepath.Match(strings.ToLower(pattern), strings.ToLower(name))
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
