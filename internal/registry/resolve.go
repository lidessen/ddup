package registry

import (
	"fmt"
	"sort"
)

// Resolve merges user overrides and custom entries onto built-in entries.
//
// Rules:
//   - Built-ins and custom entries are validated.
//   - Custom entries must have unique IDs that do not collide with built-ins
//     (adjust a built-in with an override instead).
//   - Overrides must reference a known built-in.
//   - An override may keep or raise a risk tier, never lower it.
//   - Overrides cannot alter primitive, detect, platforms, or RequiresFDA
//     because the Override type does not expose them.
//   - The result is sorted by ID for deterministic output.
//
// Inputs are never mutated.
func Resolve(builtins []Entry, overrides map[string]Override, custom []Entry) ([]Entry, error) {
	if err := ValidateEntries(builtins); err != nil {
		return nil, err
	}
	builtinIDs := make(map[string]struct{}, len(builtins))
	resolved := make([]Entry, 0, len(builtins)+len(custom))
	for _, e := range builtins {
		e = cloneEntry(e)
		e.Source = SourceBuiltin
		builtinIDs[e.ID] = struct{}{}
		resolved = append(resolved, e)
	}

	// Validate overrides (including keys referencing built-ins).
	overrideIDs := make([]string, 0, len(overrides))
	for id := range overrides {
		overrideIDs = append(overrideIDs, id)
	}
	sort.Strings(overrideIDs)
	for _, id := range overrideIDs {
		ov := overrides[id]
		if err := ValidateOverride(id, ov); err != nil {
			return nil, err
		}
		if _, ok := builtinIDs[id]; !ok {
			return nil, fmt.Errorf("%w: %q", ErrUnknownOverride, id)
		}
	}

	// Apply overrides by ID (build index).
	index := make(map[string]int, len(resolved))
	for i := range resolved {
		index[resolved[i].ID] = i
	}
	for _, id := range overrideIDs {
		ov := overrides[id]
		i := index[id]
		cur := &resolved[i]
		if ov.Risk != nil {
			if ov.Risk.Severity() < cur.Risk.Severity() {
				return nil, fmt.Errorf("%w: entry %q: cannot downgrade risk from %s to %s", ErrRiskDowngrade, id, cur.Risk, *ov.Risk)
			}
			cur.Risk = *ov.Risk
		}
		if ov.Enabled != nil {
			cur.EnabledByDefault = *ov.Enabled
		}
		if ov.Name != nil {
			cur.Name = *ov.Name
		}
		if ov.Description != nil {
			cur.Description = *ov.Description
		}
		if ov.Category != nil {
			cur.Category = *ov.Category
		}
		if ov.Tags != nil {
			cur.Tags = append([]string(nil), ov.Tags...)
		}
		if ov.Notes != nil {
			cur.Notes = *ov.Notes
		}
	}

	// Validate and append custom entries.
	customIDs := make(map[string]struct{}, len(custom))
	for _, e := range custom {
		e = cloneEntry(e)
		if err := ValidateEntry(e); err != nil {
			return nil, fmt.Errorf("custom entry %q: %w", e.ID, err)
		}
		if _, ok := builtinIDs[e.ID]; ok {
			return nil, fmt.Errorf("%w: custom entry %q collides with a built-in entry; use an override", ErrDuplicateID, e.ID)
		}
		if _, ok := customIDs[e.ID]; ok {
			return nil, fmt.Errorf("%w: custom entry %q", ErrDuplicateID, e.ID)
		}
		customIDs[e.ID] = struct{}{}
		e.Source = SourceCustom
		resolved = append(resolved, e)
	}

	// Re-validate merged entries so overrides cannot leave an invalid entry.
	if err := ValidateEntries(resolved); err != nil {
		return nil, err
	}

	sort.Slice(resolved, func(i, j int) bool { return resolved[i].ID < resolved[j].ID })
	return resolved, nil
}

// Resolve applies overrides and custom entries to the registry's entries.
func (r *Registry) Resolve(overrides map[string]Override, custom []Entry) ([]Entry, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil registry", ErrInvalidRegistry)
	}
	return Resolve(r.Entries, overrides, custom)
}

func cloneEntry(e Entry) Entry {
	out := e
	out.Platforms = append([]string(nil), e.Platforms...)
	out.Tags = append([]string(nil), e.Tags...)
	out.Detect.Binaries = append([]string(nil), e.Detect.Binaries...)
	out.Detect.Paths = append([]string(nil), e.Detect.Paths...)
	out.Detect.Bundles = append([]string(nil), e.Detect.Bundles...)
	out.Detect.Env = append([]string(nil), e.Detect.Env...)
	if e.Primitive.FS != nil {
		src := e.Primitive.FS
		s := *src
		s.Paths = append([]string(nil), src.Paths...)
		s.Patterns = append([]string(nil), src.Patterns...)
		s.Exclude = append([]string(nil), src.Exclude...)
		out.Primitive.FS = &s
	}
	if e.Primitive.GitWorktree != nil {
		src := e.Primitive.GitWorktree
		s := *src
		s.Paths = append([]string(nil), src.Paths...)
		s.IncludeMerged = cloneBoolPtr(src.IncludeMerged)
		s.IncludePrunable = cloneBoolPtr(src.IncludePrunable)
		s.IncludeStale = cloneBoolPtr(src.IncludeStale)
		out.Primitive.GitWorktree = &s
	}
	if e.Primitive.Cmd != nil {
		src := e.Primitive.Cmd
		s := *src
		s.Args = append([]string(nil), src.Args...)
		if src.Probe != nil {
			probe := *src.Probe
			probe.Args = append([]string(nil), src.Probe.Args...)
			s.Probe = &probe
		}
		if src.Run != nil {
			run := *src.Run
			run.Args = append([]string(nil), src.Run.Args...)
			s.Run = &run
		}
		out.Primitive.Cmd = &s
	}
	if e.Primitive.AppBundle != nil {
		src := e.Primitive.AppBundle
		s := *src
		s.BundleIDs = append([]string(nil), src.BundleIDs...)
		s.ScanPaths = append([]string(nil), src.ScanPaths...)
		s.CaskroomPaths = append([]string(nil), src.CaskroomPaths...)
		s.Caches = append([]string(nil), src.Caches...)
		out.Primitive.AppBundle = &s
	}
	if e.Primitive.HTTPRelease != nil {
		src := e.Primitive.HTTPRelease
		s := *src
		s.CurrentVersionArgs = append([]string(nil), src.CurrentVersionArgs...)
		if src.Headers != nil {
			headers := make(map[string]string, len(src.Headers))
			for k, v := range src.Headers {
				headers[k] = v
			}
			s.Headers = headers
		}
		out.Primitive.HTTPRelease = &s
	}
	return out
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
