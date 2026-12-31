package main

import (
	"time"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/store"
)

// This file defines every JSON DTO crossing the MyGo bridge.
//
// Naming conventions:
//   - DTO fields are camelCase JSON (Go structs use exported PascalCase
//     fields with explicit json tags) so the generated TypeScript client is
//     ergonomic.
//   - Core types whose JSON contract is already stable and shared with the
//     CLI/TUI are returned directly and keep their existing snake_case json
//     tags: monitor.Snapshot, awake.Status, store.AuditRecord and
//     store.AuditSummary.
//
// All DTO slice fields are populated with non-nil empty slices so frontend
// code never needs null checks for arrays.

// --- Scan ------------------------------------------------------------------

// ScanRequestDTO selects and configures a read-only scan. Empty fields mirror
// the zero values of engine.ScanRequest (all entries, both kinds, no cache).
type ScanRequestDTO struct {
	EntryIDs        []string `json:"entryIds,omitempty"`
	Kind            string   `json:"kind,omitempty"`
	Categories      []string `json:"categories,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	IncludeDisabled bool     `json:"includeDisabled,omitempty"`
	UseCache        bool     `json:"useCache,omitempty"`
	BypassCache     bool     `json:"bypassCache,omitempty"`
	MaxConcurrency  int      `json:"maxConcurrency,omitempty"`
}

// DiagnosticDTO is a non-fatal scan or execute observation. Permission and
// Full Disk Access problems are surfaced as degraded diagnostics rather than
// silent empty results.
type DiagnosticDTO struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Target  string `json:"target,omitempty"`
}

// ItemDTO is one discovered unit of work (file, directory, worktree, package,
// app, ...).
type ItemDTO struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Target         string            `json:"target"`
	Kind           string            `json:"kind"`
	Bytes          int64             `json:"bytes"`
	CurrentVersion string            `json:"currentVersion,omitempty"`
	LatestVersion  string            `json:"latestVersion,omitempty"`
	ModTime        time.Time         `json:"modTime,omitzero"`
	Reason         string            `json:"reason,omitempty"`
	Blocked        bool              `json:"blocked"`
	BlockReason    string            `json:"blockReason,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// ScanEntryDTO is the scan outcome for one Registry entry.
type ScanEntryDTO struct {
	EntryID     string          `json:"entryId"`
	EntryName   string          `json:"entryName"`
	Kind        string          `json:"kind"`
	Category    string          `json:"category"`
	Risk        string          `json:"risk"`
	Status      string          `json:"status"`
	SkipReason  string          `json:"skipReason,omitempty"`
	Error       string          `json:"error,omitempty"`
	Cached      bool            `json:"cached"`
	TotalBytes  int64           `json:"totalBytes"`
	Items       []ItemDTO       `json:"items"`
	Diagnostics []DiagnosticDTO `json:"diagnostics"`
}

// ScanReportDTO is the bridge-facing scan report. ScanID is the handle passed
// to Plan/Execute requests.
type ScanReportDTO struct {
	ScanID     string         `json:"scanId"`
	OS         string         `json:"os"`
	TotalItems int            `json:"totalItems"`
	TotalBytes int64          `json:"totalBytes"`
	StartedAt  time.Time      `json:"startedAt"`
	FinishedAt time.Time      `json:"finishedAt"`
	Entries    []ScanEntryDTO `json:"entries"`
}

// ProgressEventDTO streams live scan/execute progress over the
// "ddup:progress" event.
type ProgressEventDTO struct {
	Phase     string    `json:"phase"`
	Kind      string    `json:"kind"`
	EntryID   string    `json:"entryId,omitempty"`
	EntryName string    `json:"entryName,omitempty"`
	Completed int       `json:"completed"`
	Total     int       `json:"total"`
	Bytes     int64     `json:"bytes"`
	Cached    bool      `json:"cached"`
	Message   string    `json:"message,omitempty"`
	Error     string    `json:"error,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// --- Plan ------------------------------------------------------------------

// PlanRequestDTO asks the engine for a pure, read-only plan. When ScanID is
// empty the latest stored scan is used, and when no scan exists a fresh scan
// is performed for EntryIDs/Kind first.
type PlanRequestDTO struct {
	ScanID                     string              `json:"scanId,omitempty"`
	EntryIDs                   []string            `json:"entryIds,omitempty"`
	ItemIDs                    map[string][]string `json:"itemIds,omitempty"`
	Kind                       string              `json:"kind,omitempty"`
	IncludeBlocked             bool                `json:"includeBlocked,omitempty"`
	Force                      bool                `json:"force,omitempty"`
	ConfirmDestructive         bool                `json:"confirmDestructive,omitempty"`
	ConfirmCaution             bool                `json:"confirmCaution,omitempty"`
	ConfirmedEntryIDs          []string            `json:"confirmedEntryIds,omitempty"`
	RequireCautionConfirmation bool                `json:"requireCautionConfirmation,omitempty"`
	DryRun                     bool                `json:"dryRun,omitempty"`
}

// PlanItemDTO is one scanned item with its planned disposition.
type PlanItemDTO struct {
	Item        ItemDTO `json:"item"`
	Selected    bool    `json:"selected"`
	Blocked     bool    `json:"blocked"`
	BlockReason string  `json:"blockReason,omitempty"`
	Forced      bool    `json:"forced"`
	Executable  bool    `json:"executable"`
}

// PlanEntryDTO is one planned entry with its risk policy decision and items.
type PlanEntryDTO struct {
	EntryID              string          `json:"entryId"`
	EntryName            string          `json:"entryName"`
	Kind                 string          `json:"kind"`
	Category             string          `json:"category"`
	Risk                 string          `json:"risk"`
	Decision             string          `json:"decision"`
	Allowed              bool            `json:"allowed"`
	BlockedReason        string          `json:"blockedReason,omitempty"`
	RequiresConfirmation bool            `json:"requiresConfirmation"`
	Confirmed            bool            `json:"confirmed"`
	DeletionMode         string          `json:"deletionMode"`
	EstimatedBytes       int64           `json:"estimatedBytes"`
	Cached               bool            `json:"cached"`
	Items                []PlanItemDTO   `json:"items"`
	Diagnostics          []DiagnosticDTO `json:"diagnostics"`
}

// PlanSummaryDTO aggregates plan totals.
type PlanSummaryDTO struct {
	TotalEntries      int   `json:"totalEntries"`
	ExecutableEntries int   `json:"executableEntries"`
	BlockedEntries    int   `json:"blockedEntries"`
	TotalItems        int   `json:"totalItems"`
	ExecutableItems   int   `json:"executableItems"`
	BlockedItems      int   `json:"blockedItems"`
	EstimatedBytes    int64 `json:"estimatedBytes"`
}

// PlanDTO is a deterministic, read-only preview of what Execute would do.
type PlanDTO struct {
	PlanID      string         `json:"planId"`
	ScanID      string         `json:"scanId"`
	DryRun      bool           `json:"dryRun"`
	OS          string         `json:"os"`
	Summary     PlanSummaryDTO `json:"summary"`
	Entries     []PlanEntryDTO `json:"entries"`
	GeneratedAt time.Time      `json:"generatedAt"`
}

// --- Execute ---------------------------------------------------------------

// ExecuteRequestDTO requests execution of a plan. With PlanID set the stored
// plan is executed (restricted to the call's kind: cleanup or upgrade).
// Otherwise a fresh plan is built from the selected scan plus the confirm
// flags in this request.
type ExecuteRequestDTO struct {
	PlanID                     string              `json:"planId,omitempty"`
	ScanID                     string              `json:"scanId,omitempty"`
	EntryIDs                   []string            `json:"entryIds,omitempty"`
	ItemIDs                    map[string][]string `json:"itemIds,omitempty"`
	ConfirmDestructive         bool                `json:"confirmDestructive,omitempty"`
	ConfirmCaution             bool                `json:"confirmCaution,omitempty"`
	ConfirmedEntryIDs          []string            `json:"confirmedEntryIds,omitempty"`
	RequireCautionConfirmation bool                `json:"requireCautionConfirmation,omitempty"`
	DryRun                     bool                `json:"dryRun,omitempty"`
	Force                      bool                `json:"force,omitempty"`
	MaxConcurrency             int                 `json:"maxConcurrency,omitempty"`
}

// ItemResultDTO is the outcome for a single item. Output carries captured
// command output for upgrade runs and a human summary for filesystem moves.
type ItemResultDTO struct {
	Item           ItemDTO `json:"item"`
	Action         string  `json:"action"`
	Status         string  `json:"status"`
	BytesReclaimed int64   `json:"bytesReclaimed"`
	TrashPath      string  `json:"trashPath,omitempty"`
	Output         string  `json:"output,omitempty"`
	Error          string  `json:"error,omitempty"`
}

// ExecuteEntryDTO is the execution outcome for one planned entry.
type ExecuteEntryDTO struct {
	EntryID        string          `json:"entryId"`
	EntryName      string          `json:"entryName"`
	Kind           string          `json:"kind"`
	Risk           string          `json:"risk"`
	Status         string          `json:"status"`
	Reason         string          `json:"reason,omitempty"`
	Error          string          `json:"error,omitempty"`
	Results        []ItemResultDTO `json:"results"`
	BytesReclaimed int64           `json:"bytesReclaimed"`
	EstimatedBytes int64           `json:"estimatedBytes"`
	Diagnostics    []DiagnosticDTO `json:"diagnostics"`
}

// ProblemDTO reports a non-fatal persistence failure surfaced by Execute.
type ProblemDTO struct {
	Stage   string `json:"stage"`
	EntryID string `json:"entryId,omitempty"`
	Message string `json:"message"`
}

// ExecuteReportDTO is the bridge-facing execution outcome. For
// ExecuteUpgrade, each item's command output is in Results[].output.
type ExecuteReportDTO struct {
	PlanID         string            `json:"planId"`
	ScanID         string            `json:"scanId"`
	Kind           string            `json:"kind"`
	DryRun         bool              `json:"dryRun"`
	BytesReclaimed int64             `json:"bytesReclaimed"`
	AuditRecords   int               `json:"auditRecords"`
	Entries        []ExecuteEntryDTO `json:"entries"`
	Problems       []ProblemDTO      `json:"problems"`
	Diagnostics    []DiagnosticDTO   `json:"diagnostics"`
	StartedAt      time.Time         `json:"startedAt"`
	FinishedAt     time.Time         `json:"finishedAt"`
}

// --- Registry --------------------------------------------------------------

// DetectDTO mirrors the non-destructive Registry detect preconditions.
type DetectDTO struct {
	Binaries []string `json:"binaries"`
	Paths    []string `json:"paths"`
	Bundles  []string `json:"bundles"`
	Env      []string `json:"env"`
}

// PrimitiveDTO describes a Registry entry's primitive. Summary is a compact
// human-readable description; Spec is the typed primitive configuration as a
// JSON object keyed by camelCase field names.
type PrimitiveDTO struct {
	Type    string         `json:"type"`
	Summary string         `json:"summary"`
	Spec    map[string]any `json:"spec"`
}

// RegistryEntryDTO is one resolved Registry entry (built-in or custom).
type RegistryEntryDTO struct {
	ID               string       `json:"id"`
	Name             string       `json:"name"`
	Description      string       `json:"description"`
	Kind             string       `json:"kind"`
	Category         string       `json:"category"`
	Risk             string       `json:"risk"`
	Enabled          bool         `json:"enabled"`
	EnabledByDefault bool         `json:"enabledByDefault"`
	Platforms        []string     `json:"platforms"`
	Tags             []string     `json:"tags"`
	RequiresFDA      bool         `json:"requiresFda"`
	Notes            string       `json:"notes"`
	Detect           DetectDTO    `json:"detect"`
	Primitive        PrimitiveDTO `json:"primitive"`
	Source           string       `json:"source"`
	Overridden       bool         `json:"overridden"`
}

// RegistryCountsDTO summarizes the resolved Registry.
type RegistryCountsDTO struct {
	Total       int `json:"total"`
	Enabled     int `json:"enabled"`
	Disabled    int `json:"disabled"`
	Cleanup     int `json:"cleanup"`
	Upgrade     int `json:"upgrade"`
	Safe        int `json:"safe"`
	Caution     int `json:"caution"`
	Destructive int `json:"destructive"`
	Builtin     int `json:"builtin"`
	Custom      int `json:"custom"`
	RequiresFDA int `json:"requiresFda"`
}

// RegistryViewDTO lists all resolved entries plus categories and counts.
type RegistryViewDTO struct {
	Entries    []RegistryEntryDTO `json:"entries"`
	Categories []string           `json:"categories"`
	Counts     RegistryCountsDTO  `json:"counts"`
}

// --- Config ----------------------------------------------------------------

// SafetyConfigDTO is the structured safety configuration block.
type SafetyConfigDTO struct {
	TrashFirst          bool     `json:"trashFirst"`
	ExtraProtectedPaths []string `json:"extraProtectedPaths"`
	AllowDestructive    bool     `json:"allowDestructive"`
	MaxConcurrency      int      `json:"maxConcurrency"`
}

// ConfigViewDTO describes the single user configuration file. When no file
// exists, Exists is false and Raw holds the default formatted YAML that an
// editor can save. Config errors (including multi-format conflicts) are
// reported in Error/Conflict and the bridge keeps running on defaults.
type ConfigViewDTO struct {
	Exists         bool            `json:"exists"`
	Path           string          `json:"path"`
	Format         string          `json:"format"`
	Raw            string          `json:"raw"`
	Safety         SafetyConfigDTO `json:"safety"`
	Version        int             `json:"version"`
	OverrideCount  int             `json:"overrideCount"`
	CustomEntries  int             `json:"customEntries"`
	DefaultPath    string          `json:"defaultPath"`
	DefaultContent string          `json:"defaultContent"`
	Error          string          `json:"error,omitempty"`
	Conflict       bool            `json:"conflict,omitempty"`
}

// SaveConfigRequestDTO asks to validate and optionally save configuration.
// Provide either RawContent (+ optional Format "yaml"|"toml") or a structured
// Safety patch (merged with the current config), never both.
type SaveConfigRequestDTO struct {
	RawContent   string           `json:"rawContent,omitempty"`
	Format       string           `json:"format,omitempty"`
	Safety       *SafetyConfigDTO `json:"safety,omitempty"`
	ValidateOnly bool             `json:"validateOnly,omitempty"`
}

// SaveConfigResultDTO reports validation and save outcomes. Validation and
// conflict failures are normal results (Valid=false with Errors), not
// transport errors; err is reserved for unexpected I/O failures.
type SaveConfigResultDTO struct {
	Valid  bool          `json:"valid"`
	Saved  bool          `json:"saved"`
	Path   string        `json:"path"`
	Format string        `json:"format"`
	Errors []string      `json:"errors"`
	Config ConfigViewDTO `json:"config"`
}

// --- History ---------------------------------------------------------------

// HistoryQueryDTO filters audit history. Since is optional.
type HistoryQueryDTO struct {
	EntryID string     `json:"entryId,omitempty"`
	Kind    string     `json:"kind,omitempty"`
	Status  string     `json:"status,omitempty"`
	Limit   int        `json:"limit,omitempty"`
	Since   *time.Time `json:"since,omitempty"`
}

// HistoryResponseDTO carries the audit records (newest first) and aggregate
// maintenance summary. store.AuditRecord and store.AuditSummary keep their
// existing snake_case json tags.
type HistoryResponseDTO struct {
	Records []store.AuditRecord `json:"records"`
	Summary store.AuditSummary  `json:"summary"`
	Total   int                 `json:"total"`
	Limit   int                 `json:"limit"`
}

// --- Telemetry / Keep Awake ------------------------------------------------

// TelemetryEventDTO is the "ddup:telemetry" event payload.
type TelemetryEventDTO struct {
	Snapshot monitor.Snapshot `json:"snapshot"`
	Awake    awake.Status     `json:"awake"`
}

// SetAwakeRequestDTO explicitly starts or stops Keep Awake. DurationSeconds
// <= 0 means indefinite.
type SetAwakeRequestDTO struct {
	Active          bool `json:"active"`
	PreventDisplay  bool `json:"preventDisplay,omitempty"`
	DurationSeconds int  `json:"durationSeconds,omitempty"`
}

// ToggleAwakeRequestDTO flips Keep Awake. DurationSeconds <= 0 means
// indefinite.
type ToggleAwakeRequestDTO struct {
	PreventDisplay  bool `json:"preventDisplay,omitempty"`
	DurationSeconds int  `json:"durationSeconds,omitempty"`
}

// --- Running Apps ----------------------------------------------------------

// RunningAppDTO is one running macOS Foreground app instance. Multiple
// instances of the same bundle share LockKey and are aggregated by the UI.
type RunningAppDTO struct {
	PID           int     `json:"pid"`
	Name          string  `json:"name"`
	BundleID      string  `json:"bundleId"`
	BundlePath    string  `json:"bundlePath"`
	ExecPath      string  `json:"execPath"`
	Type          string  `json:"type"`
	Hidden        bool    `json:"hidden"`
	InFront       bool    `json:"inFront"`
	CPUPercent    float64 `json:"cpuPercent"`
	RSSBytes      int64   `json:"rssBytes"`
	LockKey       string  `json:"lockKey"`
	Locked        bool    `json:"locked"`
	Protected     bool    `json:"protected"`
	ProtectReason string  `json:"protectReason,omitempty"`
}

// AppLockDTO is a durable user lock on an application. It survives app exit
// so a locked app stays protected across restarts.
type AppLockDTO struct {
	LockKey    string    `json:"lockKey"`
	BundleID   string    `json:"bundleId"`
	AppName    string    `json:"appName"`
	BundlePath string    `json:"bundlePath"`
	CreatedAt  time.Time `json:"createdAt"`
}

// RunningAppsSummaryDTO aggregates the Foreground app snapshot. Counts are
// per unique lock key (multiple instances of one app count once).
type RunningAppsSummaryDTO struct {
	Total            int   `json:"total"`
	Locked           int   `json:"locked"`
	Protected        int   `json:"protected"`
	Unlocked         int   `json:"unlocked"`
	ReclaimableBytes int64 `json:"reclaimableBytes"`
}

// RunningAppsSnapshotDTO is returned by GetRunningApps, SetAppLock, and
// LockCurrentApps, and is the "ddup:running-apps" event payload.
type RunningAppsSnapshotDTO struct {
	Apps       []RunningAppDTO       `json:"apps"`
	Locks      []AppLockDTO          `json:"locks"`
	Summary    RunningAppsSummaryDTO `json:"summary"`
	Supported  bool                  `json:"supported"`
	Diagnostic string                `json:"diagnostic,omitempty"`
	Platform   string                `json:"platform"`
	ScannedAt  time.Time             `json:"scannedAt"`
}

// SetAppLockRequestDTO locks or unlocks one app. LockKey is the canonical key
// returned in RunningAppDTO/AppLockDTO; PID is an optional fallback target.
type SetAppLockRequestDTO struct {
	LockKey string `json:"lockKey,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Locked  bool   `json:"locked"`
}

// LockCurrentAppsRequestDTO locks all current non-hard-protected Foreground
// apps, optionally excluding keys.
type LockCurrentAppsRequestDTO struct {
	ExcludeKeys []string `json:"excludeKeys,omitempty"`
}

// SweepAppsRequestDTO requests a preview (DryRun) or execution of the safe
// unlocked Foreground app sweep. OnlyKeys restricts the sweep to specific
// lock keys (single quit or Force Quit on needs_attention items).
type SweepAppsRequestDTO struct {
	DryRun      bool     `json:"dryRun,omitempty"`
	Force       bool     `json:"force,omitempty"`
	OnlyKeys    []string `json:"onlyKeys,omitempty"`
	ExcludeKeys []string `json:"excludeKeys,omitempty"`
	TimeoutMs   int      `json:"timeoutMs,omitempty"`
}

// SweepSkippedDTO records an app deliberately omitted from a sweep plan.
type SweepSkippedDTO struct {
	App    RunningAppDTO `json:"app"`
	Reason string        `json:"reason"`
	Detail string        `json:"detail,omitempty"`
}

// SweepResultDTO is the termination outcome for one planned target.
type SweepResultDTO struct {
	PID     int    `json:"pid"`
	LockKey string `json:"lockKey"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
}

// SweepReportDTO is the dry-run plan or execution outcome of SweepApps.
type SweepReportDTO struct {
	DryRun         bool              `json:"dryRun"`
	Supported      bool              `json:"supported"`
	Diagnostic     string            `json:"diagnostic,omitempty"`
	Force          bool              `json:"force"`
	TimeoutMs      int64             `json:"timeoutMs"`
	Targets        []RunningAppDTO   `json:"targets"`
	Skipped        []SweepSkippedDTO `json:"skipped"`
	Results        []SweepResultDTO  `json:"results"`
	NeedsAttention []SweepResultDTO  `json:"needsAttention"`
	Terminated     int               `json:"terminated"`
	ForceQuit      int               `json:"forceQuit"`
	AlreadyExited  int               `json:"alreadyExited"`
	Failed         int               `json:"failed"`
}
