// Package registry defines DDUP's declarative Registry schema: typed entry
// descriptors, strict YAML parsing, validation, and deterministic Resolve/Merge
// of built-in entries with user overrides and custom entries.
package registry

import "github.com/lidessen/ddup/internal/safety"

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

// ToSafetyRisk converts the Registry risk tier into the safety package's risk
// tier. Unknown tiers return safety.ErrInvalidRisk.
func (r Risk) ToSafetyRisk() (safety.Risk, error) {
	return safety.ParseRisk(string(r))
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
	// Exclude is an optional list of glob patterns to skip within Paths.
	Exclude []string `yaml:"exclude,omitempty" toml:"exclude,omitempty"`
	// Action is "trash" (default) or "remove".
	Action string `yaml:"action" toml:"action"`
	// MaxDepth limits recursive traversal (0 means primitive default).
	MaxDepth int `yaml:"max_depth" toml:"max_depth"`
	// MinAgeDays only considers files at least this old (0 disables).
	MinAgeDays int `yaml:"min_age_days" toml:"min_age_days"`
	// MinSizeBytes only considers files at least this large (0 disables).
	MinSizeBytes int64 `yaml:"min_size_bytes,omitempty" toml:"min_size_bytes,omitempty"`
	// IncludeDirs allows directory entries themselves to match, not just files.
	IncludeDirs bool `yaml:"include_dirs,omitempty" toml:"include_dirs,omitempty"`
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
	// MaxDepth limits repository discovery depth (0 means primitive default).
	MaxDepth int `yaml:"max_depth,omitempty" toml:"max_depth,omitempty"`
	// IncludeMerged includes worktrees whose branch has been merged.
	IncludeMerged *bool `yaml:"include_merged,omitempty" toml:"include_merged,omitempty"`
	// IncludePrunable includes worktrees whose checkout is missing or broken.
	IncludePrunable *bool `yaml:"include_prunable,omitempty" toml:"include_prunable,omitempty"`
	// IncludeStale includes worktrees whose checkout has stale metadata.
	IncludeStale *bool `yaml:"include_stale,omitempty" toml:"include_stale,omitempty"`
}

// CmdSpec runs a command-line program. At least one of the top-level Command,
// Probe, or Run fields must be configured. Top-level Command/Args/WorkingDir/
// TimeoutSeconds remain supported for simple entries; Probe and Run describe
// structured read-only discovery and controlled execution.
type CmdSpec struct {
	Command string   `yaml:"command" toml:"command"`
	Args    []string `yaml:"args" toml:"args"`
	// WorkingDir is optional; when set it must be a safe target path.
	WorkingDir     string `yaml:"working_dir" toml:"working_dir"`
	TimeoutSeconds int    `yaml:"timeout_seconds" toml:"timeout_seconds"`
	// Probe is an optional structured, strictly read-only discovery command.
	Probe *CmdProbeSpec `yaml:"probe,omitempty" toml:"probe,omitempty"`
	// Run is an optional controlled execution command.
	Run *CmdRunSpec `yaml:"run,omitempty" toml:"run,omitempty"`
}

// CmdProbeSpec describes a structured read-only command used to discover
// upgrade candidates. It is executed without a shell.
type CmdProbeSpec struct {
	Command        string   `yaml:"command" toml:"command"`
	Args           []string `yaml:"args,omitempty" toml:"args,omitempty"`
	WorkingDir     string   `yaml:"working_dir,omitempty" toml:"working_dir,omitempty"`
	TimeoutSeconds int      `yaml:"timeout_seconds,omitempty" toml:"timeout_seconds,omitempty"`
	// Parser is one of "", "lines", "json", "regex", or "semver".
	Parser string `yaml:"parser,omitempty" toml:"parser,omitempty"`
	// Pattern is an optional regular expression for regex/line parsing.
	Pattern string `yaml:"pattern,omitempty" toml:"pattern,omitempty"`
	// JSONPath optionally selects a subtree of JSON output.
	JSONPath string `yaml:"json_path,omitempty" toml:"json_path,omitempty"`
	// NameField names the extracted item name field.
	NameField string `yaml:"name_field,omitempty" toml:"name_field,omitempty"`
	// CurrentField names the currently installed version field.
	CurrentField string `yaml:"current_field,omitempty" toml:"current_field,omitempty"`
	// LatestField names the latest available version field.
	LatestField string `yaml:"latest_field,omitempty" toml:"latest_field,omitempty"`
	// SizeField is the optional size field reported by the probe.
	SizeField string `yaml:"size_field,omitempty" toml:"size_field,omitempty"`
	// FilterField and FilterValue optionally filter JSON probe records so only
	// objects where FilterField equals FilterValue (case-insensitively) are kept.
	FilterField string `yaml:"filter_field,omitempty" toml:"filter_field,omitempty"`
	FilterValue string `yaml:"filter_value,omitempty" toml:"filter_value,omitempty"`
	// SkipZeroSize omits parsed records whose reported size is 0 bytes.
	SkipZeroSize bool `yaml:"skip_zero_size,omitempty" toml:"skip_zero_size,omitempty"`
	// AllowNonZeroExit accepts non-zero exit codes from tools that use them
	// to report "outdated found" (for example npm outdated).
	AllowNonZeroExit bool `yaml:"allow_non_zero_exit,omitempty" toml:"allow_non_zero_exit,omitempty"`
}

// CmdRunSpec describes a controlled execution command. It is executed without
// a shell and supports {{name}} item substitution when PerItem is true.
type CmdRunSpec struct {
	Command        string   `yaml:"command" toml:"command"`
	Args           []string `yaml:"args,omitempty" toml:"args,omitempty"`
	WorkingDir     string   `yaml:"working_dir,omitempty" toml:"working_dir,omitempty"`
	TimeoutSeconds int      `yaml:"timeout_seconds,omitempty" toml:"timeout_seconds,omitempty"`
	PerItem        bool     `yaml:"per_item,omitempty" toml:"per_item,omitempty"`
}

// AppBundleSpec targets macOS application bundles by bundle identifier, or
// discovers them in read-only scan directories.
type AppBundleSpec struct {
	BundleIDs []string `yaml:"bundle_ids" toml:"bundle_ids"`
	// ScanPaths are read-only discovery directories (e.g. /Applications,
	// ~/Applications). They are scanned but never mutated.
	ScanPaths []string `yaml:"scan_paths,omitempty" toml:"scan_paths,omitempty"`
	// CaskroomPaths are optional read-only Homebrew Caskroom directories used
	// to associate installed bundles with a Cask token. They are scanned but
	// never mutated, and no location is ever guessed by code.
	CaskroomPaths []string `yaml:"caskroom_paths,omitempty" toml:"caskroom_paths,omitempty"`
	// Caches are optional cache paths associated with the bundle.
	Caches     []string `yaml:"caches" toml:"caches"`
	MaxAgeDays int      `yaml:"max_age_days" toml:"max_age_days"`
	// CheckSparkle enables Sparkle appcast update checks.
	CheckSparkle bool `yaml:"check_sparkle,omitempty" toml:"check_sparkle,omitempty"`
	// CheckMAS enables Mac App Store update checks.
	CheckMAS bool `yaml:"check_mas,omitempty" toml:"check_mas,omitempty"`
	// CheckBrewCask enables Homebrew Cask update checks.
	CheckBrewCask bool `yaml:"check_brew_cask,omitempty" toml:"check_brew_cask,omitempty"`
}

// HTTPReleaseSpec checks or downloads a release over HTTP(S).
type HTTPReleaseSpec struct {
	URL            string `yaml:"url" toml:"url"`
	AssetPattern   string `yaml:"asset_pattern" toml:"asset_pattern"`
	ChecksumURL    string `yaml:"checksum_url" toml:"checksum_url"`
	InstallPath    string `yaml:"install_path" toml:"install_path"`
	VersionCommand string `yaml:"version_command" toml:"version_command"`
	// Format is one of "", "sparkle", "github", or "json".
	Format string `yaml:"format,omitempty" toml:"format,omitempty"`
	// JSONVersionField names the version field for the json format.
	JSONVersionField string `yaml:"json_version_field,omitempty" toml:"json_version_field,omitempty"`
	// CurrentVersionArgs are arguments appended to a current-version probe.
	CurrentVersionArgs []string `yaml:"current_version_args,omitempty" toml:"current_version_args,omitempty"`
	// CurrentVersionRegex extracts the installed version from probe output.
	CurrentVersionRegex string `yaml:"current_version_regex,omitempty" toml:"current_version_regex,omitempty"`
	TimeoutSeconds      int    `yaml:"timeout_seconds,omitempty" toml:"timeout_seconds,omitempty"`
	CacheTTLSeconds     int    `yaml:"cache_ttl_seconds,omitempty" toml:"cache_ttl_seconds,omitempty"`
	// Headers are optional additional HTTP request headers.
	Headers map[string]string `yaml:"headers,omitempty" toml:"headers,omitempty"`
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
