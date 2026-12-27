package registry

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lidessen/ddup/internal/safety"
)

// Validation sentinel errors.
var (
	ErrInvalidRegistry  = errors.New("registry: invalid registry")
	ErrInvalidID        = errors.New("registry: invalid entry id")
	ErrDuplicateID      = errors.New("registry: duplicate entry id")
	ErrInvalidEntry     = errors.New("registry: invalid entry")
	ErrInvalidKind      = errors.New("registry: invalid kind")
	ErrInvalidRisk      = errors.New("registry: invalid risk")
	ErrInvalidPrimitive = errors.New("registry: invalid primitive")
	ErrUnsafeTarget     = errors.New("registry: unsafe target path")
	ErrInvalidOverride  = errors.New("registry: invalid override")
	ErrUnknownOverride  = errors.New("registry: override references unknown entry")
	ErrRiskDowngrade    = errors.New("registry: override cannot weaken risk tier")
)

var (
	idPattern       = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	bundleIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	validPlatforms  = map[string]bool{"darwin": true, "linux": true}
	validParsers    = map[string]bool{"": true, "lines": true, "json": true, "regex": true, "semver": true}
	validFormats    = map[string]bool{"": true, "sparkle": true, "github": true, "json": true}
	shellBinaries   = map[string]bool{"sh": true, "bash": true, "zsh": true, "fish": true}
)

// targetHome is a synthetic home used to validate declarative target paths
// without touching the real user directory.
const targetHome = "/__ddup_home__"

func targetGuard() (*safety.PathGuard, error) {
	return safety.NewPathGuard(safety.Options{HomeDir: targetHome})
}

func validateTargetPath(guard *safety.PathGuard, field, path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%w: %s: empty path", ErrUnsafeTarget, field)
	}
	if err := guard.Check(path); err != nil {
		return fmt.Errorf("%w: %s %q: %v", ErrUnsafeTarget, field, path, err)
	}
	return nil
}

// validateScanPath checks a read-only discovery directory. Unlike target
// paths, exact-protected roots such as /Applications are permitted because
// scanning never mutates them; only empty or non-absolute/relative paths are
// rejected.
func validateScanPath(guard *safety.PathGuard, field, path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%w: %s: empty path", ErrUnsafeTarget, field)
	}
	if _, err := guard.Expand(path); err != nil {
		return fmt.Errorf("%w: %s %q: %v", ErrUnsafeTarget, field, path, err)
	}
	return nil
}

// isShellWrapper reports whether command invokes a POSIX shell, optionally
// via an absolute path, and therefore could smuggle arbitrary shell syntax.
func isShellWrapper(command string, args []string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	if shellBinaries[base] {
		return true
	}
	for _, arg := range args {
		if arg == "-c" {
			for shell := range shellBinaries {
				if strings.HasSuffix(base, shell) {
					return true
				}
			}
		}
	}
	return false
}

// ValidID reports whether id is kebab-case.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Validate checks the Registry version and every entry.
func (r *Registry) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil registry", ErrInvalidRegistry)
	}
	if r.Version != Version {
		return fmt.Errorf("%w: unsupported version %d (want %d)", ErrInvalidRegistry, r.Version, Version)
	}
	if err := ValidateEntries(r.Entries); err != nil {
		return err
	}
	return nil
}

// ValidateEntries validates a list of entries, including unique IDs.
func ValidateEntries(entries []Entry) error {
	seen := make(map[string]struct{}, len(entries))
	for i := range entries {
		e := &entries[i]
		if err := ValidateEntry(*e); err != nil {
			return fmt.Errorf("entry %d (%q): %w", i, e.ID, err)
		}
		if _, dup := seen[e.ID]; dup {
			return fmt.Errorf("%w: %q", ErrDuplicateID, e.ID)
		}
		seen[e.ID] = struct{}{}
	}
	return nil
}

// ValidateEntry validates a single entry against the Registry schema.
func ValidateEntry(e Entry) error {
	if !ValidID(e.ID) {
		return fmt.Errorf("%w: %q (must be kebab-case)", ErrInvalidID, e.ID)
	}
	if strings.TrimSpace(e.Name) == "" {
		return fmt.Errorf("%w: entry %q: name is required", ErrInvalidEntry, e.ID)
	}
	if strings.TrimSpace(e.Category) == "" {
		return fmt.Errorf("%w: entry %q: category is required", ErrInvalidEntry, e.ID)
	}
	if e.Kind != KindCleanup && e.Kind != KindUpgrade {
		return fmt.Errorf("%w: entry %q: %q", ErrInvalidKind, e.ID, e.Kind)
	}
	if e.Risk != RiskSafe && e.Risk != RiskCaution && e.Risk != RiskDestructive {
		return fmt.Errorf("%w: entry %q: %q", ErrInvalidRisk, e.ID, e.Risk)
	}
	for _, p := range e.Platforms {
		if !validPlatforms[p] {
			return fmt.Errorf("%w: entry %q: unsupported platform %q", ErrInvalidEntry, e.ID, p)
		}
	}
	guard, err := targetGuard()
	if err != nil {
		return err
	}
	if err := validateDetect(guard, e); err != nil {
		return err
	}
	if err := validatePrimitive(guard, e); err != nil {
		return err
	}
	return nil
}

func validateDetect(guard *safety.PathGuard, e Entry) error {
	for _, b := range e.Detect.Binaries {
		if strings.TrimSpace(b) == "" {
			return fmt.Errorf("%w: entry %q: detect.binaries contains an empty value", ErrInvalidEntry, e.ID)
		}
	}
	for _, p := range e.Detect.Paths {
		if err := validateTargetPath(guard, "detect.paths", p); err != nil {
			return fmt.Errorf("entry %q: %w", e.ID, err)
		}
	}
	for _, b := range e.Detect.Bundles {
		if strings.TrimSpace(b) == "" {
			return fmt.Errorf("%w: entry %q: detect.bundles contains an empty value", ErrInvalidEntry, e.ID)
		}
	}
	for _, env := range e.Detect.Env {
		if strings.TrimSpace(env) == "" {
			return fmt.Errorf("%w: entry %q: detect.env contains an empty value", ErrInvalidEntry, e.ID)
		}
	}
	return nil
}

func validatePrimitive(guard *safety.PathGuard, e Entry) error {
	p := e.Primitive
	specCount := 0
	if p.FS != nil {
		specCount++
	}
	if p.GitWorktree != nil {
		specCount++
	}
	if p.Cmd != nil {
		specCount++
	}
	if p.AppBundle != nil {
		specCount++
	}
	if p.HTTPRelease != nil {
		specCount++
	}

	var want *bool
	switch p.Type {
	case PrimitiveFS:
		want = boolPtr(p.FS != nil)
	case PrimitiveGitWorktree:
		want = boolPtr(p.GitWorktree != nil)
	case PrimitiveCmd:
		want = boolPtr(p.Cmd != nil)
	case PrimitiveAppBundle:
		want = boolPtr(p.AppBundle != nil)
	case PrimitiveHTTPRelease:
		want = boolPtr(p.HTTPRelease != nil)
	default:
		return fmt.Errorf("%w: entry %q: unknown primitive type %q", ErrInvalidPrimitive, e.ID, p.Type)
	}
	if !*want {
		return fmt.Errorf("%w: entry %q: primitive type %q requires a matching %s spec", ErrInvalidPrimitive, e.ID, p.Type, specFieldName(p.Type))
	}
	if specCount != 1 {
		return fmt.Errorf("%w: entry %q: primitive must specify exactly one spec matching type %q", ErrInvalidPrimitive, e.ID, p.Type)
	}

	switch p.Type {
	case PrimitiveFS:
		s := p.FS
		if len(s.Paths) == 0 {
			return fmt.Errorf("%w: entry %q: fs.paths is required", ErrInvalidPrimitive, e.ID)
		}
		for _, path := range s.Paths {
			if err := validateTargetPath(guard, "fs.paths", path); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		switch s.Action {
		case "", "trash", "remove":
		default:
			return fmt.Errorf("%w: entry %q: fs.action %q must be trash or remove", ErrInvalidPrimitive, e.ID, s.Action)
		}
		if s.MaxDepth < 0 {
			return fmt.Errorf("%w: entry %q: fs.max_depth must be >= 0", ErrInvalidPrimitive, e.ID)
		}
		if s.MinAgeDays < 0 {
			return fmt.Errorf("%w: entry %q: fs.min_age_days must be >= 0", ErrInvalidPrimitive, e.ID)
		}
		for _, pattern := range s.Exclude {
			if strings.TrimSpace(pattern) == "" {
				return fmt.Errorf("%w: entry %q: fs.exclude contains an empty pattern", ErrInvalidPrimitive, e.ID)
			}
		}
		if s.MinSizeBytes < 0 {
			return fmt.Errorf("%w: entry %q: fs.min_size_bytes must be >= 0", ErrInvalidPrimitive, e.ID)
		}
	case PrimitiveGitWorktree:
		s := p.GitWorktree
		if len(s.Paths) == 0 {
			return fmt.Errorf("%w: entry %q: git_worktree.paths is required", ErrInvalidPrimitive, e.ID)
		}
		for _, path := range s.Paths {
			if err := validateTargetPath(guard, "git_worktree.paths", path); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		if strings.TrimSpace(s.Command) == "" {
			return fmt.Errorf("%w: entry %q: git_worktree.command is required", ErrInvalidPrimitive, e.ID)
		}
		switch s.Command {
		case "prune", "remove", "remove-and-prune":
		default:
			return fmt.Errorf("%w: entry %q: git_worktree.command %q must be prune, remove, or remove-and-prune", ErrInvalidPrimitive, e.ID, s.Command)
		}
		if s.OlderThanDays < 0 {
			return fmt.Errorf("%w: entry %q: git_worktree.older_than_days must be >= 0", ErrInvalidPrimitive, e.ID)
		}
		if s.MaxDepth < 0 {
			return fmt.Errorf("%w: entry %q: git_worktree.max_depth must be >= 0", ErrInvalidPrimitive, e.ID)
		}
	case PrimitiveCmd:
		s := p.Cmd
		hasCommand := strings.TrimSpace(s.Command) != ""
		if !hasCommand && s.Probe == nil && s.Run == nil {
			return fmt.Errorf("%w: entry %q: cmd.command, cmd.probe, or cmd.run is required", ErrInvalidPrimitive, e.ID)
		}
		if hasCommand {
			if isShellWrapper(s.Command, s.Args) {
				return fmt.Errorf("%w: entry %q: cmd.command %q must not invoke a shell", ErrInvalidPrimitive, e.ID, s.Command)
			}
		}
		if s.WorkingDir != "" {
			if err := validateTargetPath(guard, "cmd.working_dir", s.WorkingDir); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		if s.TimeoutSeconds < 0 {
			return fmt.Errorf("%w: entry %q: cmd.timeout_seconds must be >= 0", ErrInvalidPrimitive, e.ID)
		}
		if s.Probe != nil {
			if err := validateCmdProbe(guard, e.ID, s.Probe); err != nil {
				return err
			}
		}
		if s.Run != nil {
			if err := validateCmdRun(guard, e.ID, s.Run); err != nil {
				return err
			}
		}
	case PrimitiveAppBundle:
		s := p.AppBundle
		if len(s.BundleIDs) == 0 && len(s.ScanPaths) == 0 {
			return fmt.Errorf("%w: entry %q: app_bundle requires bundle_ids or scan_paths", ErrInvalidPrimitive, e.ID)
		}
		for _, id := range s.BundleIDs {
			if !bundleIDPattern.MatchString(id) {
				return fmt.Errorf("%w: entry %q: invalid bundle id %q", ErrInvalidPrimitive, e.ID, id)
			}
		}
		for _, path := range s.ScanPaths {
			if err := validateScanPath(guard, "app_bundle.scan_paths", path); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		for _, path := range s.CaskroomPaths {
			if err := validateScanPath(guard, "app_bundle.caskroom_paths", path); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		for _, path := range s.Caches {
			if err := validateTargetPath(guard, "app_bundle.caches", path); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		if s.MaxAgeDays < 0 {
			return fmt.Errorf("%w: entry %q: app_bundle.max_age_days must be >= 0", ErrInvalidPrimitive, e.ID)
		}
	case PrimitiveHTTPRelease:
		s := p.HTTPRelease
		if strings.TrimSpace(s.URL) == "" {
			return fmt.Errorf("%w: entry %q: http_release.url is required", ErrInvalidPrimitive, e.ID)
		}
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%w: entry %q: http_release.url %q must be an absolute http(s) URL", ErrInvalidPrimitive, e.ID, s.URL)
		}
		if s.InstallPath != "" {
			if err := validateTargetPath(guard, "http_release.install_path", s.InstallPath); err != nil {
				return fmt.Errorf("entry %q: %w", e.ID, err)
			}
		}
		if !validFormats[s.Format] {
			return fmt.Errorf("%w: entry %q: http_release.format %q must be sparkle, github, or json", ErrInvalidPrimitive, e.ID, s.Format)
		}
		if s.CurrentVersionRegex != "" {
			if _, err := regexp.Compile(s.CurrentVersionRegex); err != nil {
				return fmt.Errorf("%w: entry %q: http_release.current_version_regex: %v", ErrInvalidPrimitive, e.ID, err)
			}
		}
		if s.TimeoutSeconds < 0 {
			return fmt.Errorf("%w: entry %q: http_release.timeout_seconds must be >= 0", ErrInvalidPrimitive, e.ID)
		}
		if s.CacheTTLSeconds < 0 {
			return fmt.Errorf("%w: entry %q: http_release.cache_ttl_seconds must be >= 0", ErrInvalidPrimitive, e.ID)
		}
	}
	return nil
}

func validateCmdProbe(guard *safety.PathGuard, entryID string, s *CmdProbeSpec) error {
	if strings.TrimSpace(s.Command) == "" {
		return fmt.Errorf("%w: entry %q: cmd.probe.command is required", ErrInvalidPrimitive, entryID)
	}
	if isShellWrapper(s.Command, s.Args) {
		return fmt.Errorf("%w: entry %q: cmd.probe.command %q must not invoke a shell", ErrInvalidPrimitive, entryID, s.Command)
	}
	if !validParsers[s.Parser] {
		return fmt.Errorf("%w: entry %q: cmd.probe.parser %q must be lines, json, regex, or semver", ErrInvalidPrimitive, entryID, s.Parser)
	}
	if s.Pattern != "" {
		if _, err := regexp.Compile(s.Pattern); err != nil {
			return fmt.Errorf("%w: entry %q: cmd.probe.pattern: %v", ErrInvalidPrimitive, entryID, err)
		}
	}
	if s.TimeoutSeconds < 0 {
		return fmt.Errorf("%w: entry %q: cmd.probe.timeout_seconds must be >= 0", ErrInvalidPrimitive, entryID)
	}
	if s.WorkingDir != "" {
		if err := validateTargetPath(guard, "cmd.probe.working_dir", s.WorkingDir); err != nil {
			return fmt.Errorf("entry %q: %w", entryID, err)
		}
	}
	return nil
}

func validateCmdRun(guard *safety.PathGuard, entryID string, s *CmdRunSpec) error {
	if strings.TrimSpace(s.Command) == "" {
		return fmt.Errorf("%w: entry %q: cmd.run.command is required", ErrInvalidPrimitive, entryID)
	}
	if isShellWrapper(s.Command, s.Args) {
		return fmt.Errorf("%w: entry %q: cmd.run.command %q must not invoke a shell", ErrInvalidPrimitive, entryID, s.Command)
	}
	if s.TimeoutSeconds < 0 {
		return fmt.Errorf("%w: entry %q: cmd.run.timeout_seconds must be >= 0", ErrInvalidPrimitive, entryID)
	}
	if s.WorkingDir != "" {
		if err := validateTargetPath(guard, "cmd.run.working_dir", s.WorkingDir); err != nil {
			return fmt.Errorf("entry %q: %w", entryID, err)
		}
	}
	return nil
}

func specFieldName(t PrimitiveType) string {
	switch t {
	case PrimitiveFS:
		return "fs"
	case PrimitiveGitWorktree:
		return "git_worktree"
	case PrimitiveCmd:
		return "cmd"
	case PrimitiveAppBundle:
		return "app_bundle"
	case PrimitiveHTTPRelease:
		return "http_release"
	default:
		return string(t)
	}
}

func boolPtr(v bool) *bool { return &v }

// ValidateOverride validates a user override keyed by entry ID.
func ValidateOverride(id string, ov Override) error {
	if !ValidID(id) {
		return fmt.Errorf("%w: %q (must be kebab-case)", ErrInvalidOverride, id)
	}
	if ov.Risk != nil && *ov.Risk != RiskSafe && *ov.Risk != RiskCaution && *ov.Risk != RiskDestructive {
		return fmt.Errorf("%w: entry %q: invalid risk %q", ErrInvalidOverride, id, *ov.Risk)
	}
	if ov.Name != nil && strings.TrimSpace(*ov.Name) == "" {
		return fmt.Errorf("%w: entry %q: name cannot be empty", ErrInvalidOverride, id)
	}
	if ov.Category != nil && strings.TrimSpace(*ov.Category) == "" {
		return fmt.Errorf("%w: entry %q: category cannot be empty", ErrInvalidOverride, id)
	}
	for _, tag := range ov.Tags {
		if strings.TrimSpace(tag) == "" {
			return fmt.Errorf("%w: entry %q: tags contain an empty value", ErrInvalidOverride, id)
		}
	}
	return nil
}
