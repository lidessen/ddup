// Package safety holds DDUP's guardrails: path protection, risk-tier policy,
// and Trash-first deletion mode resolution. It is a leaf package with no
// dependencies on other ddup packages so no surface or registry descriptor can
// bypass it.
package safety

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Sentinel errors returned by the path guard.
var (
	ErrEmptyPath        = errors.New("safety: empty path")
	ErrRelativePath     = errors.New("safety: path must be absolute or start with ~ or $HOME")
	ErrProtectedPath    = errors.New("safety: protected path")
	ErrInvalidExtra     = errors.New("safety: invalid extra protected path")
	ErrPathUnresolvable = errors.New("safety: unable to resolve path")
	ErrSymlinkLoop      = errors.New("safety: too many levels of symbolic links")
)

// maxSymlinkHops bounds symlink chasing, matching common OS limits.
const maxSymlinkHops = 40

// Assessment describes the outcome of evaluating a path against a PathGuard.
type Assessment struct {
	// Requested is the raw input path.
	Requested string
	// Expanded is the lexically cleaned path after ~ / $HOME expansion.
	Expanded string
	// Resolved is Expanded with symlinks resolved (including the nearest
	// existing ancestor for paths that do not exist yet).
	Resolved string
	// Allowed is true when neither Expanded nor Resolved is protected.
	Allowed bool
	// Matched names the protection root that blocked the path, if any.
	Matched string
	// Reason is "exact" or "subtree" when blocked, empty otherwise.
	Reason string
}

// ProtectedPathError is returned by Check when a path is protected.
type ProtectedPathError struct {
	Path    string
	Matched string
	Reason  string
}

func (e *ProtectedPathError) Error() string {
	kind := "protected root"
	if e.Reason == "subtree" {
		kind = "protected subtree"
	}
	return fmt.Sprintf("safety: path %q is blocked by %s %q", e.Path, kind, e.Matched)
}

// Unwrap allows errors.Is(err, ErrProtectedPath).
func (e *ProtectedPathError) Unwrap() error { return ErrProtectedPath }

// Options configures a PathGuard.
type Options struct {
	// HomeDir is the user's home directory. Defaults to os.UserHomeDir.
	HomeDir string
	// ExtraProtectedPaths are additive protections from user configuration.
	// They can only add protection; they can never remove core defaults.
	ExtraProtectedPaths []string
}

// PathGuard evaluates whether paths are safe to operate on.
type PathGuard struct {
	home    string
	exact   []string
	subtree []string
}

// NewPathGuard builds a PathGuard with the core protected roots/zones plus any
// additive ExtraProtectedPaths.
func NewPathGuard(opts Options) (*PathGuard, error) {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("safety: resolve home directory: %w", err)
		}
		home = h
	}
	if !filepath.IsAbs(home) {
		abs, err := filepath.Abs(home)
		if err != nil {
			return nil, fmt.Errorf("safety: resolve home directory: %w", err)
		}
		home = abs
	}
	home = filepath.Clean(home)
	homeVariants := pathVariants(home)

	g := &PathGuard{home: home}

	// Exact-protected roots: the root itself cannot be targeted, but meaningful
	// subpaths (e.g. $HOME/Library/Caches/com.example.app) are permitted unless
	// they fall under a subtree-protected zone.
	exactRoots := []string{
		"/",
		"/Users",
		"/Library",
		"/Applications",
		"/var",
		"/private/var",
	}
	for _, v := range homeVariants {
		exactRoots = append(exactRoots,
			v,
			filepath.Join(v, "Library"),
			filepath.Join(v, "Library", "Caches"),
			filepath.Join(v, "Library", "Application Support"),
		)
	}
	g.exact = dedupeClean(expandSymlinkVariants(exactRoots))

	// Subtree-protected zones: the root and all descendants are blocked.
	subtreeRoots := []string{
		"/System",
		"/usr",
		"/bin",
		"/sbin",
		"/etc",
		"/private/etc",
		"/Library/Keychains",
	}
	for _, v := range homeVariants {
		subtreeRoots = append(subtreeRoots,
			filepath.Join(v, ".ssh"),
			filepath.Join(v, ".gnupg"),
			filepath.Join(v, ".aws"),
			filepath.Join(v, "Library", "Keychains"),
			filepath.Join(v, "Desktop"),
			filepath.Join(v, "Documents"),
			filepath.Join(v, "Downloads"),
			filepath.Join(v, "Pictures"),
			filepath.Join(v, "Movies"),
			filepath.Join(v, "Music"),
		)
	}
	subtreeRoots = expandSymlinkVariants(subtreeRoots)

	for _, raw := range opts.ExtraProtectedPaths {
		if strings.TrimSpace(raw) == "" {
			return nil, fmt.Errorf("%w: empty entry", ErrInvalidExtra)
		}
		expanded, err := expandPath(raw, home)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %v", ErrInvalidExtra, raw, err)
		}
		variants := []string{expanded}
		resolved, err := resolvePath(expanded)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %v", ErrInvalidExtra, raw, err)
		}
		variants = append(variants, resolved)
		for _, v := range variants {
			if !containsFold(subtreeRoots, v) {
				subtreeRoots = append(subtreeRoots, v)
			}
		}
	}
	g.subtree = dedupeClean(subtreeRoots)

	return g, nil
}

// HomeDir returns the guard's normalized home directory.
func (g *PathGuard) HomeDir() string { return g.home }

// ExactProtectedRoots returns a copy of the exact-protected roots.
func (g *PathGuard) ExactProtectedRoots() []string {
	return append([]string(nil), g.exact...)
}

// SubtreeProtectedRoots returns a copy of the subtree-protected roots.
func (g *PathGuard) SubtreeProtectedRoots() []string {
	return append([]string(nil), g.subtree...)
}

// Expand expands ~/$HOME and lexically cleans the path.
func (g *PathGuard) Expand(path string) (string, error) {
	return expandPath(path, g.home)
}

// Assess evaluates a path without converting a blocked path into an error.
// It returns an error only when the input is invalid or cannot be resolved.
func (g *PathGuard) Assess(path string) (Assessment, error) {
	if strings.TrimSpace(path) == "" {
		return Assessment{Requested: path}, ErrEmptyPath
	}
	if strings.ContainsRune(path, 0) {
		return Assessment{Requested: path}, fmt.Errorf("%w: contains NUL byte", ErrRelativePath)
	}
	expanded, err := expandPath(path, g.home)
	if err != nil {
		return Assessment{Requested: path}, err
	}
	resolved, err := resolvePath(expanded)
	if err != nil {
		return Assessment{Requested: path, Expanded: expanded}, fmt.Errorf("%w: %q: %w", ErrPathUnresolvable, path, err)
	}
	a := Assessment{
		Requested: path,
		Expanded:  expanded,
		Resolved:  resolved,
		Allowed:   true,
	}
	for _, candidate := range uniqueFold(expanded, resolved) {
		if root, ok := matchExact(candidate, g.exact); ok {
			a.Allowed = false
			a.Matched = root
			a.Reason = "exact"
			return a, nil
		}
		if root, ok := matchSubtree(candidate, g.subtree); ok {
			a.Allowed = false
			a.Matched = root
			a.Reason = "subtree"
			return a, nil
		}
	}
	return a, nil
}

// Check returns nil if the path is allowed, or a *ProtectedPathError if it is
// protected. Invalid inputs return their sentinel errors.
func (g *PathGuard) Check(path string) error {
	a, err := g.Assess(path)
	if err != nil {
		return err
	}
	if !a.Allowed {
		return &ProtectedPathError{Path: a.Expanded, Matched: a.Matched, Reason: a.Reason}
	}
	return nil
}

func expandPath(path, home string) (string, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return "", ErrEmptyPath
	}
	switch {
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(home, p[2:])
	case p == "$HOME" || p == "${HOME}":
		p = home
	case strings.HasPrefix(p, "$HOME/"):
		p = filepath.Join(home, p[len("$HOME/"):])
	case strings.HasPrefix(p, "${HOME}/"):
		p = filepath.Join(home, p[len("${HOME}/"):])
	case !filepath.IsAbs(p):
		return "", fmt.Errorf("%w: %q", ErrRelativePath, path)
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%w: %q", ErrRelativePath, path)
	}
	return filepath.Clean(p), nil
}

// resolvePath resolves symlinks component by component. Unlike
// filepath.EvalSymlinks, it follows symlinks even when the final target does
// not exist yet: a dangling symlink pointing into a protected zone resolves to
// that protected target instead of being treated as an opaque filename.
// Non-existent components below the first missing one are appended lexically.
func resolvePath(path string) (string, error) {
	return resolvePathHops(filepath.Clean(path), 0)
}

func resolvePathHops(path string, hops int) (string, error) {
	if hops > maxSymlinkHops {
		return "", fmt.Errorf("%w: exceeded %d hops resolving %q", ErrSymlinkLoop, maxSymlinkHops, path)
	}
	path = filepath.Clean(path)
	volume := filepath.VolumeName(path)
	sep := string(filepath.Separator)
	resolved := volume + sep
	rest := strings.TrimPrefix(path[len(volume):], sep)
	if rest == "" {
		return resolved, nil
	}

	parts := strings.Split(rest, sep)
	for i, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		candidate := filepath.Join(resolved, part)
		info, err := os.Lstat(candidate)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Nothing below a missing component can exist, so the rest of
				// the path is necessarily lexical.
				tail := append([]string{candidate}, parts[i+1:]...)
				return filepath.Clean(filepath.Join(tail...)), nil
			}
			return "", fmt.Errorf("safety: lstat %q: %w", candidate, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			resolved = candidate
			continue
		}
		target, err := os.Readlink(candidate)
		if err != nil {
			return "", fmt.Errorf("safety: readlink %q: %w", candidate, err)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(resolved, target)
		}
		next := append([]string{target}, parts[i+1:]...)
		return resolvePathHops(filepath.Join(next...), hops+1)
	}
	return filepath.Clean(resolved), nil
}

// pathVariants returns both the lexical path and, when resolvable, its
// symlink-resolved form so protection lists cover symlinked locations (e.g.
// /var -> /private/var on macOS, or ~/Documents symlinked to another volume).
func pathVariants(p string) []string {
	out := []string{p}
	if resolved, err := resolvePath(p); err == nil && resolved != p {
		out = append(out, resolved)
	}
	return out
}

// expandSymlinkVariants returns each path together with its resolved variants.
func expandSymlinkVariants(paths []string) []string {
	out := make([]string, 0, len(paths)*2)
	for _, p := range paths {
		out = append(out, pathVariants(p)...)
	}
	return out
}

func dedupeClean(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		c := filepath.Clean(p)
		key := strings.ToLower(c)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}
	return out
}

func uniqueFold(paths ...string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}

func containsFold(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return false
}

func matchExact(path string, roots []string) (string, bool) {
	for _, root := range roots {
		if strings.EqualFold(path, root) {
			return root, true
		}
	}
	return "", false
}

func matchSubtree(path string, roots []string) (string, bool) {
	for _, root := range roots {
		if root == "/" {
			return root, true
		}
		if strings.EqualFold(path, root) {
			return root, true
		}
		prefix := root + string(filepath.Separator)
		if len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix) {
			return root, true
		}
	}
	return "", false
}
