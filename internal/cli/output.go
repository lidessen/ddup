package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// writeJSON writes one compact JSON value followed by a newline. It is used
// for both single-shot --json output and NDJSON streams (monitor --watch).
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("cli: encode json output: %w", err)
	}
	return nil
}

// reportedError marks an error whose machine-readable report was already
// written to stdout, so the global error handler must not append a second
// JSON object.
type reportedError struct {
	err error
}

func (e *reportedError) Error() string { return e.err.Error() }
func (e *reportedError) Unwrap() error { return e.err }

func reportErr(err error) error {
	if err == nil {
		return nil
	}
	return &reportedError{err: err}
}

func isReported(err error) bool {
	var r *reportedError
	return errors.As(err, &r)
}

// ---- shared output models ----

type diagnosticOutput struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Target  string `json:"target,omitempty"`
	EntryID string `json:"entry_id,omitempty"`
}

func toDiagnosticOutputs(diags []primitives.Diagnostic, entryID string) []diagnosticOutput {
	out := make([]diagnosticOutput, 0, len(diags))
	for _, d := range diags {
		out = append(out, diagnosticOutput{
			Level:   d.Level,
			Code:    d.Code,
			Message: d.Message,
			Target:  d.Target,
			EntryID: entryID,
		})
	}
	return out
}

func diagnosticIsDegraded(d primitives.Diagnostic) bool {
	switch d.Level {
	case primitives.LevelWarn, primitives.LevelDegraded, primitives.LevelError:
		return true
	default:
		return false
	}
}

func anyDiagnosticDegraded(diags []primitives.Diagnostic) bool {
	for _, d := range diags {
		if diagnosticIsDegraded(d) {
			return true
		}
	}
	return false
}

type itemOutput struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Target         string            `json:"target"`
	Kind           string            `json:"kind"`
	Bytes          int64             `json:"bytes"`
	CurrentVersion string            `json:"current_version,omitempty"`
	LatestVersion  string            `json:"latest_version,omitempty"`
	ModTime        time.Time         `json:"mod_time,omitzero"`
	Reason         string            `json:"reason,omitempty"`
	Blocked        bool              `json:"blocked"`
	BlockReason    string            `json:"block_reason,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

func toItemOutput(it primitives.Item) itemOutput {
	return itemOutput{
		ID:             it.ID,
		Title:          it.Title,
		Target:         it.Target,
		Kind:           string(it.Kind),
		Bytes:          it.Bytes,
		CurrentVersion: it.CurrentVersion,
		LatestVersion:  it.LatestVersion,
		ModTime:        it.ModTime,
		Reason:         it.Reason,
		Blocked:        it.Blocked,
		BlockReason:    it.BlockReason,
		Metadata:       it.Metadata,
	}
}

// ---- scan output ----

type scanEntryOutput struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Description      string             `json:"description,omitempty"`
	Kind             string             `json:"kind"`
	Category         string             `json:"category"`
	Risk             string             `json:"risk"`
	Source           string             `json:"source,omitempty"`
	EnabledByDefault bool               `json:"enabled_by_default"`
	Status           string             `json:"status"`
	SkipReason       string             `json:"skip_reason,omitempty"`
	Error            string             `json:"error,omitempty"`
	Cached           bool               `json:"cached"`
	RequiresFDA      bool               `json:"requires_fda"`
	Tags             []string           `json:"tags"`
	TotalBytes       int64              `json:"total_bytes"`
	Items            []itemOutput       `json:"items"`
	Diagnostics      []diagnosticOutput `json:"diagnostics"`
}

type scanOutput struct {
	OS           string             `json:"os"`
	StartedAt    time.Time          `json:"started_at"`
	FinishedAt   time.Time          `json:"finished_at"`
	TotalEntries int                `json:"total_entries"`
	TotalItems   int                `json:"total_items"`
	TotalBytes   int64              `json:"total_bytes"`
	Entries      []scanEntryOutput  `json:"entries"`
	Diagnostics  []diagnosticOutput `json:"diagnostics"`
	Degraded     bool               `json:"degraded"`

	// disabledHints is human-output-only context for default-off entries with
	// reclaimable space; it never changes the machine-readable JSON schema.
	disabledHints []disabledSpaceHint
}

func toScanOutput(report *engine.ScanReport) scanOutput {
	out := scanOutput{
		OS:           report.OS,
		StartedAt:    report.StartedAt,
		FinishedAt:   report.FinishedAt,
		TotalEntries: len(report.Entries),
		TotalItems:   report.TotalItems,
		TotalBytes:   report.TotalBytes,
		Entries:      make([]scanEntryOutput, 0, len(report.Entries)),
		Diagnostics:  make([]diagnosticOutput, 0),
	}
	for _, es := range report.Entries {
		diags := make([]primitives.Diagnostic, 0, len(es.Diagnostics))
		diags = append(diags, es.Diagnostics...)
		var items []itemOutput
		var totalBytes int64
		if es.Result != nil {
			diags = append(diags, es.Result.Diagnostics...)
			totalBytes = es.Result.TotalBytes
			items = make([]itemOutput, 0, len(es.Result.Items))
			for _, it := range es.Result.Items {
				items = append(items, toItemOutput(it))
			}
		}
		if items == nil {
			items = make([]itemOutput, 0)
		}
		entryDiags := toDiagnosticOutputs(diags, es.Entry.ID)
		out.Diagnostics = append(out.Diagnostics, entryDiags...)
		if anyDiagnosticDegraded(diags) || es.Status == engine.ScanStatusFailed {
			out.Degraded = true
		}
		tags := append([]string(nil), es.Entry.Tags...)
		if tags == nil {
			tags = make([]string, 0)
		}
		out.Entries = append(out.Entries, scanEntryOutput{
			ID:               es.Entry.ID,
			Name:             es.Entry.Name,
			Description:      es.Entry.Description,
			Kind:             string(es.Entry.Kind),
			Category:         es.Entry.Category,
			Risk:             string(es.Entry.Risk),
			Source:           es.Entry.Source,
			EnabledByDefault: es.Entry.EnabledByDefault,
			Status:           es.Status,
			SkipReason:       es.SkipReason,
			Error:            es.Error,
			Cached:           es.Cached,
			RequiresFDA:      es.Entry.RequiresFDA,
			Tags:             tags,
			TotalBytes:       totalBytes,
			Items:            items,
			Diagnostics:      entryDiags,
		})
	}
	return out
}

// ---- plan / mutation output ----

type planSummaryOutput struct {
	TotalEntries      int   `json:"total_entries"`
	ExecutableEntries int   `json:"executable_entries"`
	BlockedEntries    int   `json:"blocked_entries"`
	TotalItems        int   `json:"total_items"`
	ExecutableItems   int   `json:"executable_items"`
	BlockedItems      int   `json:"blocked_items"`
	EstimatedBytes    int64 `json:"estimated_bytes"`
}

func toPlanSummaryOutput(s engine.PlanSummary) planSummaryOutput {
	return planSummaryOutput{
		TotalEntries:      s.TotalEntries,
		ExecutableEntries: s.ExecutableEntries,
		BlockedEntries:    s.BlockedEntries,
		TotalItems:        s.TotalItems,
		ExecutableItems:   s.ExecutableItems,
		BlockedItems:      s.BlockedItems,
		EstimatedBytes:    s.EstimatedBytes,
	}
}

type planItemOutput struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Target         string            `json:"target"`
	Kind           string            `json:"kind"`
	Bytes          int64             `json:"bytes"`
	CurrentVersion string            `json:"current_version,omitempty"`
	LatestVersion  string            `json:"latest_version,omitempty"`
	ModTime        time.Time         `json:"mod_time,omitzero"`
	Reason         string            `json:"reason,omitempty"`
	Blocked        bool              `json:"blocked"`
	BlockReason    string            `json:"block_reason,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Selected       bool              `json:"selected"`
	Executable     bool              `json:"executable"`
	Forced         bool              `json:"forced"`
}

type planEntryOutput struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name"`
	Kind                 string             `json:"kind"`
	Category             string             `json:"category"`
	Risk                 string             `json:"risk"`
	Allowed              bool               `json:"allowed"`
	BlockedReason        string             `json:"blocked_reason,omitempty"`
	RequiresConfirmation bool               `json:"requires_confirmation"`
	Confirmed            bool               `json:"confirmed"`
	DeletionMode         string             `json:"deletion_mode"`
	EstimatedBytes       int64              `json:"estimated_bytes"`
	Cached               bool               `json:"cached"`
	Items                []planItemOutput   `json:"items"`
	Diagnostics          []diagnosticOutput `json:"diagnostics"`
}

type planOutput struct {
	Mode         string             `json:"mode"`
	DryRun       bool               `json:"dry_run"`
	Applied      bool               `json:"applied"`
	TrashFirst   bool               `json:"trash_first"`
	DeletionMode string             `json:"deletion_mode"`
	OS           string             `json:"os"`
	GeneratedAt  time.Time          `json:"generated_at"`
	Summary      planSummaryOutput  `json:"summary"`
	Entries      []planEntryOutput  `json:"entries"`
	Diagnostics  []diagnosticOutput `json:"diagnostics"`
	Degraded     bool               `json:"degraded"`
}

func deletionModeFor(trashFirst bool) string {
	return string(safety.ResolveDeletionMode(trashFirst))
}

func toPlanOutput(mode string, plan *engine.Plan, trashFirst bool) planOutput {
	out := planOutput{
		Mode:         mode,
		DryRun:       true,
		Applied:      false,
		TrashFirst:   trashFirst,
		DeletionMode: deletionModeFor(trashFirst),
		OS:           plan.OS,
		GeneratedAt:  plan.GeneratedAt,
		Summary:      toPlanSummaryOutput(plan.Summary),
		Entries:      make([]planEntryOutput, 0, len(plan.Entries)),
		Diagnostics:  make([]diagnosticOutput, 0),
	}
	for _, pe := range plan.Entries {
		items := make([]planItemOutput, 0, len(pe.Items))
		for _, pi := range pe.Items {
			it := pi.Item
			blockReason := pi.BlockReason
			if blockReason == "" {
				blockReason = it.BlockReason
			}
			items = append(items, planItemOutput{
				ID:             it.ID,
				Title:          it.Title,
				Target:         it.Target,
				Kind:           string(it.Kind),
				Bytes:          it.Bytes,
				CurrentVersion: it.CurrentVersion,
				LatestVersion:  it.LatestVersion,
				ModTime:        it.ModTime,
				Reason:         it.Reason,
				Blocked:        pi.Blocked,
				BlockReason:    blockReason,
				Metadata:       it.Metadata,
				Selected:       pi.Selected,
				Executable:     pi.Executable(),
				Forced:         pi.Forced,
			})
		}
		diags := toDiagnosticOutputs(pe.Diagnostics, pe.Entry.ID)
		out.Diagnostics = append(out.Diagnostics, diags...)
		if anyDiagnosticDegraded(pe.Diagnostics) {
			out.Degraded = true
		}
		out.Entries = append(out.Entries, planEntryOutput{
			ID:                   pe.Entry.ID,
			Name:                 pe.Entry.Name,
			Kind:                 string(pe.Entry.Kind),
			Category:             pe.Entry.Category,
			Risk:                 string(pe.Entry.Risk),
			Allowed:              pe.Allowed,
			BlockedReason:        pe.BlockedReason,
			RequiresConfirmation: pe.RequiresConfirmation,
			Confirmed:            pe.Confirmed,
			DeletionMode:         string(pe.DeletionMode),
			EstimatedBytes:       pe.EstimatedBytes,
			Cached:               pe.Cached,
			Items:                items,
			Diagnostics:          diags,
		})
	}
	return out
}

type executionItemOutput struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Target         string    `json:"target"`
	Bytes          int64     `json:"bytes"`
	CurrentVersion string    `json:"current_version,omitempty"`
	LatestVersion  string    `json:"latest_version,omitempty"`
	Action         string    `json:"action"`
	Status         string    `json:"status"`
	BytesReclaimed int64     `json:"bytes_reclaimed"`
	TrashPath      string    `json:"trash_path,omitempty"`
	Output         string            `json:"output,omitempty"`
	Error          string            `json:"error,omitempty"`
	ModTime        time.Time         `json:"mod_time,omitzero"`
	metadata       map[string]string
}

type mutationEntryOutput struct {
	ID             string                `json:"id"`
	Name           string                `json:"name"`
	Kind           string                `json:"kind"`
	Category       string                `json:"category"`
	Risk           string                `json:"risk"`
	Status         string                `json:"status"`
	Reason         string                `json:"reason,omitempty"`
	Error          string                `json:"error,omitempty"`
	Allowed        bool                  `json:"allowed"`
	BlockedReason  string                `json:"blocked_reason,omitempty"`
	DeletionMode   string                `json:"deletion_mode"`
	EstimatedBytes int64                 `json:"estimated_bytes"`
	BytesReclaimed int64                 `json:"bytes_reclaimed"`
	Results        []executionItemOutput `json:"results"`
	Diagnostics    []diagnosticOutput    `json:"diagnostics"`
}

type problemOutput struct {
	Stage   string `json:"stage"`
	EntryID string `json:"entry_id,omitempty"`
	Error   string `json:"error"`
}

type mutationOutput struct {
	Mode           string                `json:"mode"`
	DryRun         bool                  `json:"dry_run"`
	Applied        bool                  `json:"applied"`
	TrashFirst     bool                  `json:"trash_first"`
	DeletionMode   string                `json:"deletion_mode"`
	OS             string                `json:"os"`
	Summary        planSummaryOutput     `json:"summary"`
	StartedAt      time.Time             `json:"started_at"`
	FinishedAt     time.Time             `json:"finished_at"`
	Entries        []mutationEntryOutput `json:"entries"`
	BytesReclaimed int64                 `json:"bytes_reclaimed"`
	AuditRecords   int                   `json:"audit_records"`
	Problems       []problemOutput       `json:"problems"`
	Diagnostics    []diagnosticOutput    `json:"diagnostics"`
	Degraded       bool                  `json:"degraded"`
}

func toMutationOutput(mode string, plan *engine.Plan, report *engine.ExecuteReport, trashFirst bool) mutationOutput {
	out := mutationOutput{
		Mode:           mode,
		DryRun:         report.DryRun,
		Applied:        !report.DryRun,
		TrashFirst:     trashFirst,
		DeletionMode:   deletionModeFor(trashFirst),
		OS:             plan.OS,
		Summary:        toPlanSummaryOutput(plan.Summary),
		StartedAt:      report.StartedAt,
		FinishedAt:     report.FinishedAt,
		Entries:        make([]mutationEntryOutput, 0, len(report.Entries)),
		BytesReclaimed: report.BytesReclaimed,
		AuditRecords:   report.AuditRecords,
		Problems:       make([]problemOutput, 0, len(report.Problems)),
		Diagnostics:    make([]diagnosticOutput, 0),
	}
	for _, p := range report.Problems {
		out.Problems = append(out.Problems, problemOutput{
			Stage:   p.Stage,
			EntryID: p.EntryID,
			Error:   p.Err.Error(),
		})
	}
	for _, ex := range report.Entries {
		pe, ok := plan.Entry(ex.EntryID)
		diags := make([]primitives.Diagnostic, 0, len(ex.Diagnostics))
		diags = append(diags, ex.Diagnostics...)
		if ok {
			diags = append(diags, pe.Diagnostics...)
		}
		entryDiags := toDiagnosticOutputs(diags, ex.EntryID)
		out.Diagnostics = append(out.Diagnostics, entryDiags...)
		degraded := anyDiagnosticDegraded(diags) || ex.Status == engine.ExecStatusFailed || ex.Status == engine.ExecStatusAborted
		for _, r := range ex.Results {
			if r.Status == primitives.StatusFailed {
				degraded = true
			}
		}
		if degraded {
			out.Degraded = true
		}
		results := make([]executionItemOutput, 0, len(ex.Results))
		for _, r := range ex.Results {
			results = append(results, executionItemOutput{
				ID:             r.Item.ID,
				Title:          r.Item.Title,
				Target:         r.Item.Target,
				Bytes:          r.Item.Bytes,
				CurrentVersion: r.Item.CurrentVersion,
				LatestVersion:  r.Item.LatestVersion,
				Action:         r.Action,
				Status:         r.Status,
				BytesReclaimed: r.BytesReclaimed,
				TrashPath:      r.TrashPath,
				Output:         r.Output,
				Error:          r.Error,
				ModTime:        r.Item.ModTime,
				metadata:       r.Item.Metadata,
			})
		}
		me := mutationEntryOutput{
			ID:             ex.EntryID,
			Name:           ex.EntryName,
			Status:         ex.Status,
			Reason:         ex.Reason,
			Error:          ex.Error,
			EstimatedBytes: ex.EstimatedBytes,
			BytesReclaimed: ex.BytesReclaimed,
			Results:        results,
			Diagnostics:    entryDiags,
		}
		if ok {
			me.Name = pe.Entry.Name
			me.Kind = string(pe.Entry.Kind)
			me.Category = pe.Entry.Category
			me.Risk = string(pe.Entry.Risk)
			me.Allowed = pe.Allowed
			me.BlockedReason = pe.BlockedReason
			me.DeletionMode = string(pe.DeletionMode)
			if me.EstimatedBytes == 0 {
				me.EstimatedBytes = pe.EstimatedBytes
			}
		}
		out.Entries = append(out.Entries, me)
	}
	return out
}

// ---- registry descriptor output ----

type detectSpecOutput struct {
	Binaries []string `json:"binaries"`
	Paths    []string `json:"paths"`
	Bundles  []string `json:"bundles"`
	Env      []string `json:"env"`
}

type fsSpecOutput struct {
	Paths        []string `json:"paths"`
	Patterns     []string `json:"patterns"`
	Exclude      []string `json:"exclude"`
	Action       string   `json:"action"`
	MaxDepth     int      `json:"max_depth"`
	MinAgeDays   int      `json:"min_age_days"`
	MinSizeBytes int64    `json:"min_size_bytes"`
	IncludeDirs  bool     `json:"include_dirs"`
}

type gitWorktreeSpecOutput struct {
	Paths           []string `json:"paths"`
	Command         string   `json:"command"`
	OlderThanDays   int      `json:"older_than_days"`
	Force           bool     `json:"force"`
	MaxDepth        int      `json:"max_depth"`
	IncludeMerged   *bool    `json:"include_merged,omitempty"`
	IncludePrunable *bool    `json:"include_prunable,omitempty"`
	IncludeStale    *bool    `json:"include_stale,omitempty"`
}

type cmdProbeSpecOutput struct {
	Command          string   `json:"command"`
	Args             []string `json:"args"`
	WorkingDir       string   `json:"working_dir,omitempty"`
	TimeoutSeconds   int      `json:"timeout_seconds"`
	Parser           string   `json:"parser,omitempty"`
	Pattern          string   `json:"pattern,omitempty"`
	JSONPath         string   `json:"json_path,omitempty"`
	NameField        string   `json:"name_field,omitempty"`
	CurrentField     string   `json:"current_field,omitempty"`
	LatestField      string   `json:"latest_field,omitempty"`
	SizeField        string   `json:"size_field,omitempty"`
	FilterField      string   `json:"filter_field,omitempty"`
	FilterValue      string   `json:"filter_value,omitempty"`
	SkipZeroSize     bool     `json:"skip_zero_size,omitempty"`
	AllowNonZeroExit bool     `json:"allow_non_zero_exit"`
}

type cmdRunSpecOutput struct {
	Command        string   `json:"command"`
	Args           []string `json:"args"`
	WorkingDir     string   `json:"working_dir,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	PerItem        bool     `json:"per_item"`
}

type cmdSpecOutput struct {
	Command        string              `json:"command,omitempty"`
	Args           []string            `json:"args"`
	WorkingDir     string              `json:"working_dir,omitempty"`
	TimeoutSeconds int                 `json:"timeout_seconds"`
	Probe          *cmdProbeSpecOutput `json:"probe,omitempty"`
	Run            *cmdRunSpecOutput   `json:"run,omitempty"`
}

type appBundleSpecOutput struct {
	BundleIDs     []string `json:"bundle_ids"`
	ScanPaths     []string `json:"scan_paths"`
	CaskroomPaths []string `json:"caskroom_paths"`
	Caches        []string `json:"caches"`
	MaxAgeDays    int      `json:"max_age_days"`
	CheckSparkle  bool     `json:"check_sparkle"`
	CheckMAS      bool     `json:"check_mas"`
	CheckBrewCask bool     `json:"check_brew_cask"`
}

type httpReleaseSpecOutput struct {
	URL                 string            `json:"url"`
	AssetPattern        string            `json:"asset_pattern"`
	ChecksumURL         string            `json:"checksum_url"`
	InstallPath         string            `json:"install_path"`
	VersionCommand      string            `json:"version_command"`
	Format              string            `json:"format,omitempty"`
	JSONVersionField    string            `json:"json_version_field,omitempty"`
	CurrentVersionArgs  []string          `json:"current_version_args"`
	CurrentVersionRegex string            `json:"current_version_regex,omitempty"`
	TimeoutSeconds      int               `json:"timeout_seconds"`
	CacheTTLSeconds     int               `json:"cache_ttl_seconds"`
	Headers             map[string]string `json:"headers,omitempty"`
}

type primitiveSpecOutput struct {
	Type        string                 `json:"type"`
	FS          *fsSpecOutput          `json:"fs,omitempty"`
	GitWorktree *gitWorktreeSpecOutput `json:"git_worktree,omitempty"`
	Cmd         *cmdSpecOutput         `json:"cmd,omitempty"`
	AppBundle   *appBundleSpecOutput   `json:"app_bundle,omitempty"`
	HTTPRelease *httpReleaseSpecOutput `json:"http_release,omitempty"`
}

type entryOutput struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Description      string              `json:"description,omitempty"`
	Kind             string              `json:"kind"`
	Category         string              `json:"category"`
	Risk             string              `json:"risk"`
	EnabledByDefault bool                `json:"enabled_by_default"`
	Enabled          bool                `json:"enabled"`
	Platforms        []string            `json:"platforms"`
	Tags             []string            `json:"tags"`
	RequiresFDA      bool                `json:"requires_fda"`
	Notes            string              `json:"notes,omitempty"`
	Source           string              `json:"source,omitempty"`
	Detect           detectSpecOutput    `json:"detect"`
	Primitive        primitiveSpecOutput `json:"primitive"`
}

func toEntryOutput(e registry.Entry) entryOutput {
	return entryOutput{
		ID:               e.ID,
		Name:             e.Name,
		Description:      e.Description,
		Kind:             string(e.Kind),
		Category:         e.Category,
		Risk:             string(e.Risk),
		EnabledByDefault: e.EnabledByDefault,
		Enabled:          e.EnabledByDefault,
		Platforms:        nonNilStrings(e.Platforms),
		Tags:             nonNilStrings(e.Tags),
		RequiresFDA:      e.RequiresFDA,
		Notes:            e.Notes,
		Source:           e.Source,
		Detect: detectSpecOutput{
			Binaries: nonNilStrings(e.Detect.Binaries),
			Paths:    nonNilStrings(e.Detect.Paths),
			Bundles:  nonNilStrings(e.Detect.Bundles),
			Env:      nonNilStrings(e.Detect.Env),
		},
		Primitive: toPrimitiveSpecOutput(e.Primitive),
	}
}

func toPrimitiveSpecOutput(p registry.PrimitiveSpec) primitiveSpecOutput {
	out := primitiveSpecOutput{Type: string(p.Type)}
	if s := p.FS; s != nil {
		out.FS = &fsSpecOutput{
			Paths:        nonNilStrings(s.Paths),
			Patterns:     nonNilStrings(s.Patterns),
			Exclude:      nonNilStrings(s.Exclude),
			Action:       s.Action,
			MaxDepth:     s.MaxDepth,
			MinAgeDays:   s.MinAgeDays,
			MinSizeBytes: s.MinSizeBytes,
			IncludeDirs:  s.IncludeDirs,
		}
	}
	if s := p.GitWorktree; s != nil {
		out.GitWorktree = &gitWorktreeSpecOutput{
			Paths:           nonNilStrings(s.Paths),
			Command:         s.Command,
			OlderThanDays:   s.OlderThanDays,
			Force:           s.Force,
			MaxDepth:        s.MaxDepth,
			IncludeMerged:   s.IncludeMerged,
			IncludePrunable: s.IncludePrunable,
			IncludeStale:    s.IncludeStale,
		}
	}
	if s := p.Cmd; s != nil {
		cs := &cmdSpecOutput{
			Command:        s.Command,
			Args:           nonNilStrings(s.Args),
			WorkingDir:     s.WorkingDir,
			TimeoutSeconds: s.TimeoutSeconds,
		}
		if s.Probe != nil {
			cs.Probe = &cmdProbeSpecOutput{
				Command:          s.Probe.Command,
				Args:             nonNilStrings(s.Probe.Args),
				WorkingDir:       s.Probe.WorkingDir,
				TimeoutSeconds:   s.Probe.TimeoutSeconds,
				Parser:           s.Probe.Parser,
				Pattern:          s.Probe.Pattern,
				JSONPath:         s.Probe.JSONPath,
				NameField:        s.Probe.NameField,
				CurrentField:     s.Probe.CurrentField,
				LatestField:      s.Probe.LatestField,
				SizeField:        s.Probe.SizeField,
				FilterField:      s.Probe.FilterField,
				FilterValue:      s.Probe.FilterValue,
				SkipZeroSize:     s.Probe.SkipZeroSize,
				AllowNonZeroExit: s.Probe.AllowNonZeroExit,
			}
		}
		if s.Run != nil {
			cs.Run = &cmdRunSpecOutput{
				Command:        s.Run.Command,
				Args:           nonNilStrings(s.Run.Args),
				WorkingDir:     s.Run.WorkingDir,
				TimeoutSeconds: s.Run.TimeoutSeconds,
				PerItem:        s.Run.PerItem,
			}
		}
		out.Cmd = cs
	}
	if s := p.AppBundle; s != nil {
		out.AppBundle = &appBundleSpecOutput{
			BundleIDs:     nonNilStrings(s.BundleIDs),
			ScanPaths:     nonNilStrings(s.ScanPaths),
			CaskroomPaths: nonNilStrings(s.CaskroomPaths),
			Caches:        nonNilStrings(s.Caches),
			MaxAgeDays:    s.MaxAgeDays,
			CheckSparkle:  s.CheckSparkle,
			CheckMAS:      s.CheckMAS,
			CheckBrewCask: s.CheckBrewCask,
		}
	}
	if s := p.HTTPRelease; s != nil {
		hs := &httpReleaseSpecOutput{
			URL:                 s.URL,
			AssetPattern:        s.AssetPattern,
			ChecksumURL:         s.ChecksumURL,
			InstallPath:         s.InstallPath,
			VersionCommand:      s.VersionCommand,
			Format:              s.Format,
			JSONVersionField:    s.JSONVersionField,
			CurrentVersionArgs:  nonNilStrings(s.CurrentVersionArgs),
			CurrentVersionRegex: s.CurrentVersionRegex,
			TimeoutSeconds:      s.TimeoutSeconds,
			CacheTTLSeconds:     s.CacheTTLSeconds,
			Headers:             s.Headers,
		}
		out.HTTPRelease = hs
	}
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return make([]string, 0)
	}
	return append([]string(nil), in...)
}

// ---- monochrome human output helpers ----

func writeLine(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format+"\n", args...)
}
