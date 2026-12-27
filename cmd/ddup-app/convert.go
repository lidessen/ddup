package main

import (
	"sort"
	"strings"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
)

func nonNilStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func diagnosticsDTO(in []primitives.Diagnostic) []DiagnosticDTO {
	out := make([]DiagnosticDTO, 0, len(in))
	for _, d := range in {
		out = append(out, DiagnosticDTO{
			Level:   d.Level,
			Code:    d.Code,
			Message: d.Message,
			Target:  d.Target,
		})
	}
	return out
}

func itemDTO(it primitives.Item) ItemDTO {
	var metadata map[string]string
	if len(it.Metadata) > 0 {
		metadata = make(map[string]string, len(it.Metadata))
		for k, v := range it.Metadata {
			metadata[k] = v
		}
	}
	return ItemDTO{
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
		Metadata:       metadata,
	}
}

func itemResultDTO(r primitives.ItemResult) ItemResultDTO {
	return ItemResultDTO{
		Item:           itemDTO(r.Item),
		Action:         r.Action,
		Status:         r.Status,
		BytesReclaimed: r.BytesReclaimed,
		TrashPath:      r.TrashPath,
		Output:         r.Output,
		Error:          r.Error,
	}
}

func progressDTO(ev engine.ProgressEvent) ProgressEventDTO {
	return ProgressEventDTO{
		Phase:     ev.Phase,
		Kind:      ev.Kind,
		EntryID:   ev.EntryID,
		EntryName: ev.EntryName,
		Completed: ev.Completed,
		Total:     ev.Total,
		Bytes:     ev.Bytes,
		Cached:    ev.Cached,
		Message:   ev.Message,
		Error:     ev.Error,
		Timestamp: ev.Timestamp,
	}
}

func scanReportDTO(scanID string, report *engine.ScanReport) ScanReportDTO {
	dto := ScanReportDTO{
		ScanID:     scanID,
		OS:         report.OS,
		TotalItems: report.TotalItems,
		TotalBytes: report.TotalBytes,
		StartedAt:  report.StartedAt,
		FinishedAt: report.FinishedAt,
		Entries:    make([]ScanEntryDTO, 0, len(report.Entries)),
	}
	for _, es := range report.Entries {
		entry := ScanEntryDTO{
			EntryID:     es.Entry.ID,
			EntryName:   es.Entry.Name,
			Kind:        string(es.Entry.Kind),
			Category:    es.Entry.Category,
			Risk:        string(es.Entry.Risk),
			Status:      es.Status,
			SkipReason:  es.SkipReason,
			Error:       es.Error,
			Cached:      es.Cached,
			Items:       make([]ItemDTO, 0),
			Diagnostics: []DiagnosticDTO{},
		}
		if es.Result != nil {
			entry.TotalBytes = es.Result.TotalBytes
			entry.Items = make([]ItemDTO, 0, len(es.Result.Items))
			for _, it := range es.Result.Items {
				entry.Items = append(entry.Items, itemDTO(it))
			}
			entry.Diagnostics = diagnosticsDTO(es.Result.Diagnostics)
		}
		if len(es.Diagnostics) > 0 {
			entry.Diagnostics = append(entry.Diagnostics, diagnosticsDTO(es.Diagnostics)...)
		}
		dto.Entries = append(dto.Entries, entry)
	}
	return dto
}

func planDecisionLabel(pe engine.PlannedEntry) string {
	switch {
	case !pe.Allowed:
		return "blocked"
	case pe.RequiresConfirmation && !pe.Confirmed:
		return "confirm"
	default:
		return "allowed"
	}
}

func planDTO(planID, scanID string, plan *engine.Plan) PlanDTO {
	dto := PlanDTO{
		PlanID:      planID,
		ScanID:      scanID,
		DryRun:      plan.DryRun,
		OS:          plan.OS,
		GeneratedAt: plan.GeneratedAt,
		Summary: PlanSummaryDTO{
			TotalEntries:      plan.Summary.TotalEntries,
			ExecutableEntries: plan.Summary.ExecutableEntries,
			BlockedEntries:    plan.Summary.BlockedEntries,
			TotalItems:        plan.Summary.TotalItems,
			ExecutableItems:   plan.Summary.ExecutableItems,
			BlockedItems:      plan.Summary.BlockedItems,
			EstimatedBytes:    plan.Summary.EstimatedBytes,
		},
		Entries: make([]PlanEntryDTO, 0, len(plan.Entries)),
	}
	for _, pe := range plan.Entries {
		entry := PlanEntryDTO{
			EntryID:              pe.Entry.ID,
			EntryName:            pe.Entry.Name,
			Kind:                 string(pe.Entry.Kind),
			Category:             pe.Entry.Category,
			Risk:                 string(pe.Risk),
			Decision:             planDecisionLabel(pe),
			Allowed:              pe.Allowed,
			BlockedReason:        pe.BlockedReason,
			RequiresConfirmation: pe.RequiresConfirmation,
			Confirmed:            pe.Confirmed,
			DeletionMode:         string(pe.DeletionMode),
			EstimatedBytes:       pe.EstimatedBytes,
			Cached:               pe.Cached,
			Items:                make([]PlanItemDTO, 0, len(pe.Items)),
			Diagnostics:          diagnosticsDTO(pe.Diagnostics),
		}
		for _, pi := range pe.Items {
			entry.Items = append(entry.Items, PlanItemDTO{
				Item:        itemDTO(pi.Item),
				Selected:    pi.Selected,
				Blocked:     pi.Blocked,
				BlockReason: pi.BlockReason,
				Forced:      pi.Forced,
				Executable:  pi.Executable(),
			})
		}
		dto.Entries = append(dto.Entries, entry)
	}
	return dto
}

func executeReportDTO(planID, scanID string, kind registry.Kind, plan *engine.Plan, report *engine.ExecuteReport) ExecuteReportDTO {
	planEntries := make(map[string]engine.PlannedEntry, len(plan.Entries))
	for _, pe := range plan.Entries {
		planEntries[pe.Entry.ID] = pe
	}
	dto := ExecuteReportDTO{
		PlanID:         planID,
		ScanID:         scanID,
		Kind:           string(kind),
		DryRun:         report.DryRun,
		BytesReclaimed: report.BytesReclaimed,
		AuditRecords:   report.AuditRecords,
		Entries:        make([]ExecuteEntryDTO, 0, len(report.Entries)),
		Problems:       make([]ProblemDTO, 0, len(report.Problems)),
		Diagnostics:    []DiagnosticDTO{},
		StartedAt:      report.StartedAt,
		FinishedAt:     report.FinishedAt,
	}
	for _, ex := range report.Entries {
		entry := ExecuteEntryDTO{
			EntryID:        ex.EntryID,
			EntryName:      ex.EntryName,
			Kind:           string(kind),
			Status:         ex.Status,
			Reason:         ex.Reason,
			Error:          ex.Error,
			Results:        make([]ItemResultDTO, 0, len(ex.Results)),
			BytesReclaimed: ex.BytesReclaimed,
			EstimatedBytes: ex.EstimatedBytes,
			Diagnostics:    diagnosticsDTO(ex.Diagnostics),
		}
		if pe, ok := planEntries[ex.EntryID]; ok {
			entry.Kind = string(pe.Entry.Kind)
			entry.Risk = string(pe.Risk)
		}
		for _, r := range ex.Results {
			entry.Results = append(entry.Results, itemResultDTO(r))
		}
		dto.Diagnostics = append(dto.Diagnostics, entry.Diagnostics...)
		dto.Entries = append(dto.Entries, entry)
	}
	for _, p := range report.Problems {
		msg := ""
		if p.Err != nil {
			msg = p.Err.Error()
		}
		dto.Problems = append(dto.Problems, ProblemDTO{
			Stage:   p.Stage,
			EntryID: p.EntryID,
			Message: msg,
		})
	}
	return dto
}

func safetyDTO(s config.SafetyConfig) SafetyConfigDTO {
	return SafetyConfigDTO{
		TrashFirst:          s.TrashFirst,
		ExtraProtectedPaths: nonNilStrings(s.ExtraProtectedPaths),
		AllowDestructive:    s.AllowDestructive,
		MaxConcurrency:      s.MaxConcurrency,
	}
}

func safetyConfigFromDTO(d SafetyConfigDTO) config.SafetyConfig {
	return config.SafetyConfig{
		TrashFirst:          d.TrashFirst,
		ExtraProtectedPaths: nonNilStrings(d.ExtraProtectedPaths),
		AllowDestructive:    d.AllowDestructive,
		MaxConcurrency:      d.MaxConcurrency,
	}
}

// --- Registry --------------------------------------------------------------

func registryViewDTO(entries []registry.Entry, overrides map[string]registry.Override) RegistryViewDTO {
	view := RegistryViewDTO{
		Entries:    make([]RegistryEntryDTO, 0, len(entries)),
		Categories: []string{},
	}
	categories := make(map[string]struct{})
	for _, e := range entries {
		overridden := false
		if e.Source == registry.SourceBuiltin {
			_, overridden = overrides[e.ID]
		}
		dto := RegistryEntryDTO{
			ID:               e.ID,
			Name:             e.Name,
			Description:      e.Description,
			Kind:             string(e.Kind),
			Category:         e.Category,
			Risk:             string(e.Risk),
			Enabled:          e.EnabledByDefault,
			EnabledByDefault: e.EnabledByDefault,
			Platforms:        nonNilStrings(e.Platforms),
			Tags:             nonNilStrings(e.Tags),
			RequiresFDA:      e.RequiresFDA,
			Notes:            e.Notes,
			Detect: DetectDTO{
				Binaries: nonNilStrings(e.Detect.Binaries),
				Paths:    nonNilStrings(e.Detect.Paths),
				Bundles:  nonNilStrings(e.Detect.Bundles),
				Env:      nonNilStrings(e.Detect.Env),
			},
			Primitive:  primitiveDTO(e.Primitive),
			Source:     e.Source,
			Overridden: overridden,
		}
		view.Entries = append(view.Entries, dto)
		if e.Category != "" {
			categories[e.Category] = struct{}{}
		}
		view.Counts.Total++
		if e.EnabledByDefault {
			view.Counts.Enabled++
		} else {
			view.Counts.Disabled++
		}
		switch e.Kind {
		case registry.KindCleanup:
			view.Counts.Cleanup++
		case registry.KindUpgrade:
			view.Counts.Upgrade++
		}
		switch e.Risk {
		case registry.RiskSafe:
			view.Counts.Safe++
		case registry.RiskCaution:
			view.Counts.Caution++
		case registry.RiskDestructive:
			view.Counts.Destructive++
		}
		switch e.Source {
		case registry.SourceBuiltin:
			view.Counts.Builtin++
		case registry.SourceCustom:
			view.Counts.Custom++
		}
		if e.RequiresFDA {
			view.Counts.RequiresFDA++
		}
	}
	view.Categories = make([]string, 0, len(categories))
	for c := range categories {
		view.Categories = append(view.Categories, c)
	}
	sort.Strings(view.Categories)
	return view
}

func primitiveDTO(p registry.PrimitiveSpec) PrimitiveDTO {
	dto := PrimitiveDTO{
		Type:    string(p.Type),
		Summary: primitiveSummary(p),
		Spec:    map[string]any{},
	}
	switch p.Type {
	case registry.PrimitiveFS:
		if s := p.FS; s != nil {
			action := s.Action
			if action == "" {
				action = "trash"
			}
			dto.Spec = map[string]any{
				"paths":        nonNilStrings(s.Paths),
				"patterns":     nonNilStrings(s.Patterns),
				"exclude":      nonNilStrings(s.Exclude),
				"action":       action,
				"maxDepth":     s.MaxDepth,
				"minAgeDays":   s.MinAgeDays,
				"minSizeBytes": s.MinSizeBytes,
				"includeDirs":  s.IncludeDirs,
			}
		}
	case registry.PrimitiveGitWorktree:
		if s := p.GitWorktree; s != nil {
			dto.Spec = map[string]any{
				"paths":           nonNilStrings(s.Paths),
				"command":         s.Command,
				"olderThanDays":   s.OlderThanDays,
				"force":           s.Force,
				"maxDepth":        s.MaxDepth,
				"includeMerged":   s.IncludeMerged,
				"includePrunable": s.IncludePrunable,
				"includeStale":    s.IncludeStale,
			}
		}
	case registry.PrimitiveCmd:
		if s := p.Cmd; s != nil {
			spec := map[string]any{
				"command":        s.Command,
				"args":           nonNilStrings(s.Args),
				"workingDir":     s.WorkingDir,
				"timeoutSeconds": s.TimeoutSeconds,
			}
			if s.Probe != nil {
				spec["probe"] = map[string]any{
					"command":          s.Probe.Command,
					"args":             nonNilStrings(s.Probe.Args),
					"workingDir":       s.Probe.WorkingDir,
					"timeoutSeconds":   s.Probe.TimeoutSeconds,
					"parser":           s.Probe.Parser,
					"pattern":          s.Probe.Pattern,
					"jsonPath":         s.Probe.JSONPath,
					"nameField":        s.Probe.NameField,
					"currentField":     s.Probe.CurrentField,
					"latestField":      s.Probe.LatestField,
					"sizeField":        s.Probe.SizeField,
					"allowNonZeroExit": s.Probe.AllowNonZeroExit,
				}
			}
			if s.Run != nil {
				spec["run"] = map[string]any{
					"command":        s.Run.Command,
					"args":           nonNilStrings(s.Run.Args),
					"workingDir":     s.Run.WorkingDir,
					"timeoutSeconds": s.Run.TimeoutSeconds,
					"perItem":        s.Run.PerItem,
				}
			}
			dto.Spec = spec
		}
	case registry.PrimitiveAppBundle:
		if s := p.AppBundle; s != nil {
			dto.Spec = map[string]any{
				"bundleIds":     nonNilStrings(s.BundleIDs),
				"scanPaths":     nonNilStrings(s.ScanPaths),
				"caskroomPaths": nonNilStrings(s.CaskroomPaths),
				"caches":        nonNilStrings(s.Caches),
				"maxAgeDays":    s.MaxAgeDays,
				"checkSparkle":  s.CheckSparkle,
				"checkMas":      s.CheckMAS,
				"checkBrewCask": s.CheckBrewCask,
			}
		}
	case registry.PrimitiveHTTPRelease:
		if s := p.HTTPRelease; s != nil {
			headers := make(map[string]string, len(s.Headers))
			for k, v := range s.Headers {
				headers[k] = v
			}
			dto.Spec = map[string]any{
				"url":                 s.URL,
				"assetPattern":        s.AssetPattern,
				"checksumUrl":         s.ChecksumURL,
				"installPath":         s.InstallPath,
				"versionCommand":      s.VersionCommand,
				"format":              s.Format,
				"jsonVersionField":    s.JSONVersionField,
				"currentVersionArgs":  nonNilStrings(s.CurrentVersionArgs),
				"currentVersionRegex": s.CurrentVersionRegex,
				"timeoutSeconds":      s.TimeoutSeconds,
				"cacheTtlSeconds":     s.CacheTTLSeconds,
				"headers":             headers,
			}
		}
	}
	return dto
}

func primitiveSummary(p registry.PrimitiveSpec) string {
	switch p.Type {
	case registry.PrimitiveFS:
		if s := p.FS; s != nil {
			action := s.Action
			if action == "" {
				action = "trash"
			}
			out := "fs " + action + ": " + strings.Join(s.Paths, ", ")
			if len(s.Patterns) > 0 {
				out += " [" + strings.Join(s.Patterns, ", ") + "]"
			}
			return out
		}
	case registry.PrimitiveGitWorktree:
		if s := p.GitWorktree; s != nil {
			return "git.worktree " + s.Command + ": " + strings.Join(s.Paths, ", ")
		}
	case registry.PrimitiveCmd:
		if s := p.Cmd; s != nil {
			switch {
			case s.Probe != nil && s.Run != nil:
				return "cmd probe " + commandLine(s.Probe.Command, s.Probe.Args) + " -> run " + commandLine(s.Run.Command, s.Run.Args)
			case s.Probe != nil:
				return "cmd probe " + commandLine(s.Probe.Command, s.Probe.Args)
			default:
				return "cmd " + commandLine(s.Command, s.Args)
			}
		}
	case registry.PrimitiveAppBundle:
		if s := p.AppBundle; s != nil {
			parts := make([]string, 0, 2)
			if len(s.BundleIDs) > 0 {
				parts = append(parts, "bundles "+strings.Join(s.BundleIDs, ", "))
			}
			if len(s.ScanPaths) > 0 {
				parts = append(parts, "scan "+strings.Join(s.ScanPaths, ", "))
			}
			return "app.bundle: " + strings.Join(parts, "; ")
		}
	case registry.PrimitiveHTTPRelease:
		if s := p.HTTPRelease; s != nil {
			return "http.release: " + s.URL
		}
	}
	return string(p.Type)
}

func commandLine(name string, args []string) string {
	if len(args) == 0 {
		return name
	}
	return name + " " + strings.Join(args, " ")
}
