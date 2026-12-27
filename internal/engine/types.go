package engine

import (
	"errors"
	"time"

	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// Sentinel errors returned by the engine.
var (
	// ErrNilPlan is returned when Execute receives a nil plan.
	ErrNilPlan = errors.New("engine: nil plan")
	// ErrNilScanReport is returned when Plan receives a nil scan report.
	ErrNilScanReport = errors.New("engine: nil scan report")
	// ErrUnknownEntry is returned when a request or plan references an entry
	// ID that the engine's resolved Registry does not contain.
	ErrUnknownEntry = errors.New("engine: unknown entry")
	// ErrUnknownItem is returned when a plan request selects an item ID that
	// the scan report does not contain for that entry.
	ErrUnknownItem = errors.New("engine: unknown item")
	// ErrEntryDisabled is returned when an entry is requested explicitly but
	// disabled by configuration and IncludeDisabled is not set.
	ErrEntryDisabled = errors.New("engine: entry is disabled by configuration")
	// ErrInvalidFilter is returned for malformed request filters.
	ErrInvalidFilter = errors.New("engine: invalid filter")
	// ErrInvalidPlan is returned when a plan is structurally unusable, for
	// example when it lists the same entry twice.
	ErrInvalidPlan = errors.New("engine: invalid plan")
)

// Progress phases.
const (
	PhaseScan    = "scan"
	PhaseExecute = "execute"
)

// Progress event kinds. Every phase emits exactly one started event first,
// then one entry_started plus exactly one terminal event per entry, and
// exactly one completed event last.
const (
	ProgressStarted        = "started"
	ProgressEntryStarted   = "entry_started"
	ProgressEntryCompleted = "entry_completed"
	ProgressEntrySkipped   = "entry_skipped"
	ProgressEntryFailed    = "entry_failed"
	ProgressCompleted      = "completed"
)

// ProgressEvent is one real-time progress notification for CLI/TUI/App
// surfaces. Callbacks are invoked serially (mutex-serialized) by the engine,
// so a callback may mutate its own state without locking, but it must never
// call back into the same Engine.
type ProgressEvent struct {
	// Phase is PhaseScan or PhaseExecute.
	Phase string
	// Kind is one of the Progress* kinds.
	Kind string
	// EntryID and EntryName identify the entry for entry_* events.
	EntryID   string
	EntryName string
	// Completed counts entries that reached a terminal event in this phase.
	Completed int
	// Total is the number of entries in this phase.
	Total int
	// Bytes is the bytes scanned (scan) or reclaimed (execute) for the entry.
	// In a dry-run execute it is the planned estimate instead.
	Bytes int64
	// Cached reports that the scan result was served from the scan cache.
	Cached bool
	// Message carries human-readable context (skip reasons, abort notices).
	Message string
	// Error carries the failure text for entry_failed events.
	Error string
	// Timestamp is taken from the engine clock.
	Timestamp time.Time
}

// Engine-level diagnostic codes attached to EntryScan.Diagnostics.
const (
	CodeScanCacheReadFailed  = "scan_cache_read_failed"
	CodeScanCacheWriteFailed = "scan_cache_write_failed"
	CodeDetectFailed         = "detect_failed"
)

// Scan entry statuses.
const (
	// ScanStatusScanned means the primitive produced a scan result.
	ScanStatusScanned = "scanned"
	// ScanStatusSkipped means the entry does not apply (platform mismatch,
	// unmet detect preconditions, or a primitive-reported skip).
	ScanStatusSkipped = "skipped"
	// ScanStatusFailed means scanning the entry returned an error.
	ScanStatusFailed = "failed"
)

// ScanRequest selects and configures a read-only scan.
type ScanRequest struct {
	// EntryIDs restricts the scan to these entry IDs (empty means all).
	EntryIDs []string
	// Kind restricts the scan to cleanup or upgrade entries ("" means both).
	Kind registry.Kind
	// Categories restricts the scan to entries in any of these categories.
	Categories []string
	// Tags restricts the scan to entries carrying any of these tags.
	Tags []string
	// IncludeDisabled also scans entries with enabled_by_default false.
	IncludeDisabled bool
	// OS overrides the engine's platform for the platform filter.
	OS string
	// UseCache enables the store-backed TTL scan cache. It is only used when
	// the engine has a Store.
	UseCache bool
	// BypassCache forces a fresh scan of every entry. Fresh results are still
	// written back to the cache so later scans observe them.
	BypassCache bool
	// CacheTTL overrides DefaultCacheTTL for freshly cached results.
	CacheTTL time.Duration
	// MaxConcurrency bounds concurrent entry scans. Zero uses the configured
	// safety.max_concurrency; the result is always clamped to [1, configured].
	MaxConcurrency int
	// OnProgress receives serialized real-time progress events.
	OnProgress func(ProgressEvent)
}

// EntryScan is the scan outcome for one Registry entry.
type EntryScan struct {
	Entry registry.Entry
	// Status is one of the ScanStatus* values.
	Status string
	// SkipReason explains Status == ScanStatusSkipped.
	SkipReason string
	// Error explains Status == ScanStatusFailed.
	Error string
	// Cached reports that Result was served from the scan cache.
	Cached bool
	// Diagnostics carries engine-level observations (cache problems, detect
	// failures) that are not part of the primitive's own result.
	Diagnostics []primitives.Diagnostic
	// Result is the primitive scan result; nil for failed entries.
	Result *primitives.ScanResult
}

// Items returns the scanned items, or nil when the entry was not scanned.
func (s EntryScan) Items() []primitives.Item {
	if s.Result == nil {
		return nil
	}
	return s.Result.Items
}

// ScanReport is the deterministic (entry-ID sorted) result of a scan.
type ScanReport struct {
	Entries []EntryScan
	// OS is the platform the scan's platform filter used.
	OS         string
	TotalItems int
	TotalBytes int64
	StartedAt  time.Time
	FinishedAt time.Time
}

// Entry looks up a scanned entry by ID.
func (r *ScanReport) Entry(id string) (EntryScan, bool) {
	if r == nil {
		return EntryScan{}, false
	}
	for _, es := range r.Entries {
		if es.Entry.ID == id {
			return es, true
		}
	}
	return EntryScan{}, false
}

// PlanRequest selects and configures a pure, read-only plan.
type PlanRequest struct {
	// EntryIDs restricts the plan to these scanned entry IDs.
	EntryIDs []string
	// ItemIDs optionally restricts selected items per entry ID. An entry that
	// is absent from the map keeps all of its items; an entry mapped to an
	// empty slice selects none.
	ItemIDs map[string][]string
	// IncludeBlocked keeps scan-blocked items in the plan (still blocked).
	IncludeBlocked bool
	// Force allows scan-blocked items (e.g. dirty or unpushed worktrees) to
	// be planned. It never overrides risk policy or confirmation.
	Force bool
	// ConfirmDestructive confirms all destructive entries.
	ConfirmDestructive bool
	// ConfirmCaution confirms all caution entries.
	ConfirmCaution bool
	// ConfirmedEntryIDs confirms the listed entry IDs individually.
	ConfirmedEntryIDs []string
	// RequireCautionConfirmation blocks caution entries that are not
	// confirmed via ConfirmCaution or ConfirmedEntryIDs.
	RequireCautionConfirmation bool
	// DryRun stamps the plan as dry-run only: Execute will never mutate.
	DryRun bool
}

// PlannedItem is one scanned item with its planned disposition.
type PlannedItem struct {
	Item primitives.Item
	// Selected reports whether the item was selected by ItemIDs.
	Selected bool
	// Blocked reports that the item must not be executed. The reason is
	// either the item's own scan block (dirty/unpushed worktree) or the
	// entry-level policy block. Execute re-derives both: the entry block
	// from its own policy check and the item block from Item.Blocked.
	Blocked bool
	// BlockReason explains Blocked.
	BlockReason string
	// Forced reports that a scan-blocked item was allowed by PlanRequest.Force.
	Forced bool
}

// Executable reports whether the item would be executed: selected and not
// blocked.
func (p PlannedItem) Executable() bool { return p.Selected && !p.Blocked }

// PlannedEntry is one scanned entry with its policy decision and items.
type PlannedEntry struct {
	Entry registry.Entry
	// Risk is the entry's risk tier as evaluated by internal/safety.
	Risk safety.Risk
	// Decision is the raw safety.Policy decision for Risk.
	Decision safety.Decision
	// Allowed reports whether the entry may run under policy and confirmation.
	Allowed bool
	// BlockedReason explains Allowed == false.
	BlockedReason string
	// RequiresConfirmation reports that the risk tier needs confirmation.
	RequiresConfirmation bool
	// Confirmed reports whether the request confirmed this entry.
	Confirmed bool
	// DeletionMode is the resolved deletion mode for this entry.
	DeletionMode safety.DeletionMode
	// Items are the scanned items with their planned disposition.
	Items []PlannedItem
	// EstimatedBytes sums the bytes of executable items.
	EstimatedBytes int64
	// Cached reports that the underlying scan was served from cache.
	Cached bool
	// Diagnostics are the primitive scan diagnostics for this entry.
	Diagnostics []primitives.Diagnostic
}

// ExecutableItems returns the items that would be executed.
func (p PlannedEntry) ExecutableItems() []primitives.Item {
	var out []primitives.Item
	for _, it := range p.Items {
		if it.Executable() {
			out = append(out, it.Item)
		}
	}
	return out
}

// PlanSummary aggregates plan totals. Item totals count selected items only;
// unselected items are listed for preview but never counted or executed.
type PlanSummary struct {
	TotalEntries      int
	ExecutableEntries int
	BlockedEntries    int
	TotalItems        int
	ExecutableItems   int
	BlockedItems      int
	EstimatedBytes    int64
}

// Plan is a deterministic, read-only preview of what Execute would do.
type Plan struct {
	// DryRun marks the plan as preview-only; Execute will never mutate.
	DryRun bool
	// Entries are sorted by entry ID.
	Entries []PlannedEntry
	// OS is the platform of the underlying scan; Execute uses it to
	// invalidate exactly the scan cache keys that scan would consult.
	OS          string
	Summary     PlanSummary
	GeneratedAt time.Time
}

// Entry looks up a planned entry by ID.
func (p *Plan) Entry(id string) (PlannedEntry, bool) {
	if p == nil {
		return PlannedEntry{}, false
	}
	for _, pe := range p.Entries {
		if pe.Entry.ID == id {
			return pe, true
		}
	}
	return PlannedEntry{}, false
}

// Execute entry statuses.
const (
	// ExecStatusExecuted means the primitive ran for a mutating execution.
	ExecStatusExecuted = "executed"
	// ExecStatusDryRun means the primitive ran in dry-run mode.
	ExecStatusDryRun = "dry_run"
	// ExecStatusBlocked means policy or confirmation blocked the entry.
	ExecStatusBlocked = "blocked"
	// ExecStatusFailed means the entry could not be executed at all.
	ExecStatusFailed = "failed"
	// ExecStatusSkipped means there was nothing to execute for the entry.
	ExecStatusSkipped = "skipped"
	// ExecStatusAborted means the entry was never started because the run
	// was cancelled or stopped after a persistence failure.
	ExecStatusAborted = "aborted"
)

// Problem stages recorded in ExecuteReport.Problems.
const (
	StageAudit             = "audit"
	StageCacheInvalidation = "cache_invalidation"
	StageLockRelease       = "lock_release"
)

// Problem is a non-fatal persistence failure surfaced honestly by Execute.
// Any Problem also makes Execute return a non-nil error.
type Problem struct {
	Stage   string
	EntryID string
	Err     error
}

// ExecuteRequest configures execution of a plan.
type ExecuteRequest struct {
	// DryRun forces preview-only execution: no mutation and no state lock.
	DryRun bool
	// MaxConcurrency bounds concurrent entries. Zero defaults to 1 for
	// mutating runs (the configured maximum for dry-runs) and is capped at
	// the configured safety.max_concurrency.
	MaxConcurrency int
	// Force allows scan-blocked items to be executed. It never overrides
	// risk policy or confirmation.
	Force bool
	// ConfirmDestructive confirms all destructive entries.
	ConfirmDestructive bool
	// ConfirmCaution confirms all caution entries.
	ConfirmCaution bool
	// ConfirmedEntryIDs confirms the listed entry IDs individually.
	ConfirmedEntryIDs []string
	// RequireCautionConfirmation blocks caution entries that are not
	// confirmed via ConfirmCaution or ConfirmedEntryIDs.
	RequireCautionConfirmation bool
	// OnProgress receives serialized real-time progress events.
	OnProgress func(ProgressEvent)
}

// EntryExecution is the outcome for one planned entry.
type EntryExecution struct {
	EntryID   string
	EntryName string
	// Status is one of the ExecStatus* values.
	Status string
	// Reason explains blocked, skipped, and aborted entries.
	Reason string
	// Error explains failed entries.
	Error string
	// Results are the per-item primitive results, in primitive order.
	Results []primitives.ItemResult
	// BytesReclaimed is the actual reclaimed byte total (0 in dry-run).
	BytesReclaimed int64
	// EstimatedBytes is the planned byte estimate for this entry.
	EstimatedBytes int64
	// Diagnostics are the primitive execution diagnostics.
	Diagnostics []primitives.Diagnostic
}

// ExecuteReport is the deterministic (entry-ID sorted) execution outcome.
type ExecuteReport struct {
	DryRun  bool
	Entries []EntryExecution
	// BytesReclaimed totals actual reclaimed bytes (0 in dry-run).
	BytesReclaimed int64
	// AuditRecords counts audit rows written to the store.
	AuditRecords int
	// Problems lists persistence failures; non-empty means Execute also
	// returned an error.
	Problems   []Problem
	StartedAt  time.Time
	FinishedAt time.Time
}

// Entry looks up an executed entry by ID.
func (r *ExecuteReport) Entry(id string) (EntryExecution, bool) {
	if r == nil {
		return EntryExecution{}, false
	}
	for _, ex := range r.Entries {
		if ex.EntryID == id {
			return ex, true
		}
	}
	return EntryExecution{}, false
}
