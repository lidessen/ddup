// Package apps provides read-only discovery, inspection, and safe-by-default
// uninstallation for macOS applications, Homebrew casks/formulae, developer
// toolchains (mise, rustup, CoreSimulator runtimes, Android SDK), and CLI
// packages (npm, uv, pipx, gh extensions, ~/.local/bin, ~/go/bin, ~/.cargo/bin).
package apps

import (
	"context"
	"time"

	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// Kind classifies a managed software item.
type Kind string

const (
	KindApp         Kind = "app"
	KindBrewCask    Kind = "brew-cask"
	KindBrewFormula Kind = "brew-formula"
	KindToolchain   Kind = "toolchain"
	KindCLI         Kind = "cli"
)

// AllKinds lists every supported software kind in canonical display order.
var AllKinds = []Kind{
	KindApp,
	KindBrewCask,
	KindBrewFormula,
	KindToolchain,
	KindCLI,
}

// ValidKind reports whether k is a supported Kind.
func ValidKind(k Kind) bool {
	switch k {
	case KindApp, KindBrewCask, KindBrewFormula, KindToolchain, KindCLI:
		return true
	default:
		return false
	}
}

// AssociatedKind classifies a leftover/associated path owned by an app or cask.
type AssociatedKind string

const (
	AssociatedCache       AssociatedKind = "cache"
	AssociatedLogs        AssociatedKind = "logs"
	AssociatedSavedState  AssociatedKind = "saved-state"
	AssociatedData        AssociatedKind = "data"
	AssociatedPrefs       AssociatedKind = "prefs"
	AssociatedContainer   AssociatedKind = "container"
	AssociatedLaunchAgent AssociatedKind = "launch-agent"
	AssociatedZap         AssociatedKind = "zap"
)

// IsRegenerable reports whether removing this associated file kind loses only
// regenerable caches/logs/window state rather than durable user data.
func (k AssociatedKind) IsRegenerable() bool {
	switch k {
	case AssociatedCache, AssociatedLogs, AssociatedSavedState:
		return true
	default:
		return false
	}
}

// AssociatedFile describes one cache, data, preference, container, or launch
// agent path associated with an installed application or cask.
type AssociatedFile struct {
	Path      string         `json:"path"`
	Kind      AssociatedKind `json:"kind"`
	SizeBytes int64          `json:"size_bytes"`
}

// SoftwareItem represents one discovered app, Homebrew package, toolchain, or CLI.
type SoftwareItem struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Kind            Kind             `json:"kind"`
	Manager         string           `json:"manager"`
	Version         string           `json:"version,omitempty"`
	BundleID        string           `json:"bundle_id,omitempty"`
	BrewCask        string           `json:"brew_cask,omitempty"`
	Path            string           `json:"path,omitempty"`
	SizeBytes       int64            `json:"size_bytes"`
	DataBytes       int64            `json:"data_bytes,omitempty"`
	TotalBytes      int64            `json:"total_bytes"`
	LastUsedAt      time.Time        `json:"last_used_at,omitzero"`
	LastUsedSource  string           `json:"last_used_source,omitempty"`
	InstalledAt     time.Time        `json:"installed_at,omitzero"`
	Active          bool             `json:"active,omitempty"`
	Running         bool             `json:"running,omitempty"`
	Protected       bool             `json:"protected,omitempty"`
	ProtectReason   string           `json:"protect_reason,omitempty"`
	RequiredBy      []string         `json:"required_by,omitempty"`
	AssociatedFiles []AssociatedFile `json:"associated_files,omitempty"`
	UninstallHint   string           `json:"uninstall_hint,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// Diagnostic captures a non-fatal discovery or execution warning.
type Diagnostic struct {
	Source  string `json:"source"`
	Message string `json:"message"`
}

// Inventory is the result of a read-only Discover run.
type Inventory struct {
	OS          string         `json:"os"`
	ScannedAt   time.Time      `json:"scanned_at"`
	DurationMS  int64          `json:"duration_ms"`
	TotalItems  int            `json:"total_items"`
	TotalBytes  int64          `json:"total_bytes"`
	Items       []SoftwareItem `json:"items"`
	Diagnostics []Diagnostic   `json:"diagnostics,omitempty"`
}

// DiscoverOptions controls which software sources are scanned and filtered.
type DiscoverOptions struct {
	HomeDir       string
	AppDirs       []string
	Kinds         []Kind
	Managers      []string
	Query         string
	IncludeDeps   bool
	UnusedDays    int
	WithLeftovers bool
	SortBy        string // "size" (default), "last-used", "name", "kind"
	TopN          int
	Now           func() time.Time
	Runner        CmdRunner
	Guard         *safety.PathGuard
}

// ActionType describes one planned or executed removal step.
type ActionType string

const (
	ActionTrash   ActionType = "trash"
	ActionRemove  ActionType = "remove"
	ActionCommand ActionType = "command"
)

// PlannedAction is one concrete removal step inside an UninstallPlanItem.
type PlannedAction struct {
	Type      ActionType     `json:"type"`
	Target    string         `json:"target"`
	Command   string         `json:"command,omitempty"`
	Args      []string       `json:"args,omitempty"`
	Env       []string       `json:"env,omitempty"`
	Kind      AssociatedKind `json:"kind,omitempty"`
	SizeBytes int64          `json:"size_bytes"`
	Blocked   bool           `json:"blocked,omitempty"`
	Reason    string         `json:"reason,omitempty"`
}

// UninstallPlanItem is the planned uninstall for one resolved SoftwareItem.
type UninstallPlanItem struct {
	Item          SoftwareItem    `json:"item"`
	Allowed       bool            `json:"allowed"`
	BlockedReason string          `json:"blocked_reason,omitempty"`
	EstimatedSize int64           `json:"estimated_bytes"`
	Actions       []PlannedAction `json:"actions"`
	KeptData      []AssociatedFile `json:"kept_data,omitempty"`
}

// UninstallPlan is the pure dry-run plan produced before any mutation.
type UninstallPlan struct {
	GeneratedAt    time.Time           `json:"generated_at"`
	DryRun         bool                `json:"dry_run"`
	WithData       bool                `json:"with_data"`
	Permanent      bool                `json:"permanent"`
	Force          bool                `json:"force"`
	TotalItems     int                 `json:"total_items"`
	AllowedItems   int                 `json:"allowed_items"`
	BlockedItems   int                 `json:"blocked_items"`
	EstimatedBytes int64               `json:"estimated_bytes"`
	Items          []UninstallPlanItem `json:"items"`
	Diagnostics    []Diagnostic        `json:"diagnostics,omitempty"`
}

// ActionResult records the outcome of one PlannedAction during Execute.
type ActionResult struct {
	Action         PlannedAction `json:"action"`
	Status         string        `json:"status"` // "ok", "skipped", "blocked", "failed", "dry_run"
	BytesReclaimed int64         `json:"bytes_reclaimed"`
	TrashPath      string        `json:"trash_path,omitempty"`
	Output         string        `json:"output,omitempty"`
	Error          string        `json:"error,omitempty"`
}

// UninstallItemResult records the outcome of uninstalling one SoftwareItem.
type UninstallItemResult struct {
	Item           SoftwareItem   `json:"item"`
	Status         string         `json:"status"` // "ok", "blocked", "partial", "failed", "dry_run"
	BlockedReason  string         `json:"blocked_reason,omitempty"`
	BytesReclaimed int64          `json:"bytes_reclaimed"`
	Results        []ActionResult `json:"results"`
}

// UninstallReport is the result of ExecuteUninstall.
type UninstallReport struct {
	StartedAt      time.Time             `json:"started_at"`
	FinishedAt     time.Time             `json:"finished_at"`
	DryRun         bool                  `json:"dry_run"`
	WithData       bool                  `json:"with_data"`
	Permanent      bool                  `json:"permanent"`
	BytesReclaimed int64                 `json:"bytes_reclaimed"`
	AuditRecords   int                   `json:"audit_records"`
	Items          []UninstallItemResult `json:"items"`
	Diagnostics    []Diagnostic          `json:"diagnostics,omitempty"`
}

// UninstallOptions configures planning and execution of uninstalls.
type UninstallOptions struct {
	HomeDir   string
	TrashDir  string
	AppDirs   []string
	WithData  bool
	Permanent bool
	Force     bool
	DryRun    bool
	Now       func() time.Time
	Runner    CmdRunner
	Guard     *safety.PathGuard
	Store     *store.Store
}

// CmdRunner executes external programs directly without a shell.
type CmdRunner interface {
	Run(ctx context.Context, name string, args []string, env []string) (stdout, stderr []byte, err error)
}
