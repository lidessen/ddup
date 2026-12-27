// Package registry defines DDUP's declarative Registry schema: typed entry
// descriptors, strict YAML parsing, validation, and deterministic Resolve/Merge
// of built-in entries with user overrides and custom entries.
package registry

// Kind is the high-level purpose of a Registry entry.
type Kind string

const (
	KindCleanup Kind = "cleanup"
	KindUpgrade Kind = "upgrade"
)

// Risk is the risk tier of a Registry entry.
type Risk string

const (
	RiskSafe        Risk = "safe"
	RiskCaution     Risk = "caution"
	RiskDestructive Risk = "destructive"
)

// Severity orders risk tiers from least to most dangerous.
func (r Risk) Severity() int {
	switch r {
	case RiskSafe:
		return 0
	case RiskCaution:
		return 1
	case RiskDestructive:
		return 2
	default:
		return -1
	}
}

// PrimitiveType identifies one of the five generic primitives.
type PrimitiveType string

const (
	PrimitiveFS          PrimitiveType = "fs"
	PrimitiveGitWorktree PrimitiveType = "git.worktree"
	PrimitiveCmd         PrimitiveType = "cmd"
	PrimitiveAppBundle   PrimitiveType = "app.bundle"
	PrimitiveHTTPRelease PrimitiveType = "http.release"
)

// Entry source markers assigned by Resolve.
const (
	SourceBuiltin = "builtin"
	SourceCustom  = "custom"
)

// Version is the current Registry schema version.
const Version = 1

// Registry is a set of declarative entries.
type Registry struct {
	Version int     `yaml:"version" toml:"version"`
	Entries []Entry `yaml:"entries" toml:"entries"`
}

// Entry describes one cleanup or upgrade capability.
type Entry struct {
	ID               string        `yaml:"id" toml:"id"`
	Name             string        `yaml:"name" toml:"name"`
	Description      string        `yaml:"description" toml:"description"`
	Kind             Kind          `yaml:"kind" toml:"kind"`
	Category         string        `yaml:"category" toml:"category"`
	Risk             Risk          `yaml:"risk" toml:"risk"`
	EnabledByDefault bool          `yaml:"enabled_by_default" toml:"enabled_by_default"`
	Platforms        []string      `yaml:"platforms" toml:"platforms"`
	Tags             []string      `yaml:"tags" toml:"tags"`
	RequiresFDA      bool          `yaml:"requires_fda" toml:"requires_fda"`
	Notes            string        `yaml:"notes" toml:"notes"`
	Detect           DetectSpec    `yaml:"detect" toml:"detect"`
	Primitive        PrimitiveSpec `yaml:"primitive" toml:"primitive"`
	// Source is assigned by Resolve ("builtin" or "custom"); it is never read
	// from configuration files.
	Source string `yaml:"-" toml:"-"`
}

// DetectSpec declares preconditions that must hold for an entry to apply.
type DetectSpec struct {
	Binaries []string `yaml:"binaries" toml:"binaries"`
	Paths    []string `yaml:"paths" toml:"paths"`
	Bundles  []string `yaml:"bundles" toml:"bundles"`
	Env      []string `yaml:"env" toml:"env"`
}

// PrimitiveSpec selects a primitive type and carries its typed spec. Exactly
// one spec matching Type must be present.
type PrimitiveSpec struct {
	Type        PrimitiveType    `yaml:"type" toml:"type"`
	FS          *FSSpec          `yaml:"fs,omitempty" toml:"fs,omitempty"`
	GitWorktree *GitWorktreeSpec `yaml:"git_worktree,omitempty" toml:"git_worktree,omitempty"`
	Cmd         *CmdSpec         `yaml:"cmd,omitempty" toml:"cmd,omitempty"`
	AppBundle   *AppBundleSpec   `yaml:"app_bundle,omitempty" toml:"app_bundle,omitempty"`
	HTTPRelease *HTTPReleaseSpec `yaml:"http_release,omitempty" toml:"http_release,omitempty"`
}

// FSSpec removes or trashes filesystem paths.
type FSSpec struct {
	// Paths are absolute, ~/$HOME-prefixed targets to operate on.
	Paths []string `yaml:"paths" toml:"paths"`
	// Patterns are optional glob patterns applied within Paths.
	Patterns []string `yaml:"patterns" toml:"patterns"`
	// Action is "trash" (default) or "remove".
	Action string `yaml:"action" toml:"action"`
	// MaxDepth limits recursive traversal (0 means primitive default).
	MaxDepth int `yaml:"max_depth" toml:"max_depth"`
	// MinAgeDays only considers files at least this old (0 disables).
	MinAgeDays int `yaml:"min_age_days" toml:"min_age_days"`
}

// GitWorktreeSpec manages Git worktrees for repositories.
type GitWorktreeSpec struct {
	// Paths are repository paths (absolute or ~/$HOME-prefixed).
	Paths []string `yaml:"paths" toml:"paths"`
	// Command is the worktree operation, e.g. "prune".
	Command string `yaml:"command" toml:"command"`
	// OlderThanDays only targets worktrees older than this (0 disables).
	OlderThanDays int `yaml:"older_than_days" toml:"older_than_days"`
	// Force passes force flags where the command supports it.
	Force bool `yaml:"force" toml:"force"`
}

// CmdSpec runs a command-line program.
type CmdSpec struct {
	Command string   `yaml:"command" toml:"command"`
	Args    []string `yaml:"args" toml:"args"`
	// WorkingDir is optional; when set it must be a safe target path.
	WorkingDir     string `yaml:"working_dir" toml:"working_dir"`
	TimeoutSeconds int    `yaml:"timeout_seconds" toml:"timeout_seconds"`
}

// AppBundleSpec targets macOS application bundles by bundle identifier.
type AppBundleSpec struct {
	BundleIDs []string `yaml:"bundle_ids" toml:"bundle_ids"`
	// Caches are optional cache paths associated with the bundle.
	Caches     []string `yaml:"caches" toml:"caches"`
	MaxAgeDays int      `yaml:"max_age_days" toml:"max_age_days"`
}

// HTTPReleaseSpec checks or downloads a release over HTTP(S).
type HTTPReleaseSpec struct {
	URL            string `yaml:"url" toml:"url"`
	AssetPattern   string `yaml:"asset_pattern" toml:"asset_pattern"`
	ChecksumURL    string `yaml:"checksum_url" toml:"checksum_url"`
	InstallPath    string `yaml:"install_path" toml:"install_path"`
	VersionCommand string `yaml:"version_command" toml:"version_command"`
}

// Override adjusts a built-in entry from user configuration. It deliberately
// cannot touch the primitive, detect spec, platforms, or RequiresFDA, and can
// only keep or raise the risk tier.
type Override struct {
	Enabled     *bool    `yaml:"enabled,omitempty" toml:"enabled,omitempty"`
	Risk        *Risk    `yaml:"risk,omitempty" toml:"risk,omitempty"`
	Name        *string  `yaml:"name,omitempty" toml:"name,omitempty"`
	Description *string  `yaml:"description,omitempty" toml:"description,omitempty"`
	Category    *string  `yaml:"category,omitempty" toml:"category,omitempty"`
	Tags        []string `yaml:"tags,omitempty" toml:"tags,omitempty"`
	Notes       *string  `yaml:"notes,omitempty" toml:"notes,omitempty"`
}
