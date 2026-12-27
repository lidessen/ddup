package engine

import (
	"fmt"
	"sort"

	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/safety"
)

// confirmation captures the user's explicit confirmation for one planning or
// execution request.
type confirmation struct {
	destructive    bool
	caution        bool
	entryIDs       map[string]struct{}
	requireCaution bool
}

func newConfirmation(destructive, caution bool, entryIDs []string, requireCaution bool) confirmation {
	c := confirmation{
		destructive:    destructive,
		caution:        caution,
		entryIDs:       toSet(entryIDs),
		requireCaution: requireCaution,
	}
	return c
}

// confirmed reports whether the entry's risk tier was explicitly confirmed.
func (c confirmation) confirmed(entryID string, risk safety.Risk) bool {
	if _, ok := c.entryIDs[entryID]; ok {
		return true
	}
	switch risk {
	case safety.RiskDestructive:
		return c.destructive
	case safety.RiskCaution:
		return c.caution
	default:
		return true
	}
}

// gate applies policy plus confirmation to one entry.
//
// Destructive entries need BOTH safety.Policy.AllowDestructive and explicit
// confirmation. Caution entries always require confirmation; when
// requireCaution is set they are blocked until confirmed.
func (e *Engine) gate(entryID string, decision safety.Decision, c confirmation) (allowed, requiresConfirmation, confirmed bool, reason string) {
	requiresConfirmation = decision.RequiresConfirmation
	if !decision.Allowed {
		return false, requiresConfirmation, false,
			"policy disallows destructive entries (safety.allow_destructive is false)"
	}
	confirmed = c.confirmed(entryID, decision.Risk)
	switch decision.Risk {
	case safety.RiskSafe:
		return true, false, true, ""
	case safety.RiskCaution:
		if c.requireCaution && !confirmed {
			return false, true, false, "caution entry requires explicit confirmation"
		}
		return true, true, confirmed, ""
	case safety.RiskDestructive:
		if !confirmed {
			return false, true, false, "destructive entry requires explicit confirmation"
		}
		return true, true, true, ""
	default:
		return false, requiresConfirmation, false, fmt.Sprintf("unknown risk tier %q", decision.Risk)
	}
}

// Plan turns a scan report into a deterministic, read-only execution preview.
//
// Plan never touches the filesystem, the store, or any external state, and it
// never mutates its inputs. Only scanned entries with at least one item are
// planned; skipped, failed, and empty entries are omitted.
//
// Risk policy is evaluated here so surfaces can present a faithful preview:
// destructive entries are blocked unless policy allows them and the user
// confirmed them, and scan-blocked items stay blocked unless Force is set.
// Execute re-evaluates the same policy and never trusts this plan.
func (e *Engine) Plan(scan *ScanReport, req PlanRequest) (*Plan, error) {
	if scan == nil {
		return nil, ErrNilScanReport
	}

	var wanted map[string]struct{}
	if len(req.EntryIDs) > 0 {
		wanted = toSet(req.EntryIDs)
		for _, id := range sortedKeys(wanted) {
			if _, ok := scan.Entry(id); !ok {
				return nil, fmt.Errorf("%w: %q is not part of the scan report", ErrUnknownEntry, id)
			}
		}
	}
	for _, id := range sortedStringKeys(req.ItemIDs) {
		if _, ok := scan.Entry(id); !ok {
			return nil, fmt.Errorf("%w: item selection references %q, which is not part of the scan report", ErrUnknownEntry, id)
		}
	}

	confirm := newConfirmation(req.ConfirmDestructive, req.ConfirmCaution,
		req.ConfirmedEntryIDs, req.RequireCautionConfirmation)

	ordered := make([]EntryScan, 0, len(scan.Entries))
	ordered = append(ordered, scan.Entries...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Entry.ID < ordered[j].Entry.ID })

	plan := &Plan{DryRun: req.DryRun, OS: scan.OS, GeneratedAt: e.now()}
	for _, es := range ordered {
		if wanted != nil {
			if _, ok := wanted[es.Entry.ID]; !ok {
				continue
			}
		}
		if es.Status != ScanStatusScanned || es.Result == nil || len(es.Result.Items) == 0 {
			continue
		}
		entry := cloneEntry(es.Entry)
		risk, err := entry.Risk.ToSafetyRisk()
		if err != nil {
			return nil, fmt.Errorf("engine: plan entry %q: %w", entry.ID, err)
		}
		decision, err := e.policy.Evaluate(risk)
		if err != nil {
			return nil, fmt.Errorf("engine: plan entry %q: %w", entry.ID, err)
		}
		allowed, requiresConfirmation, confirmed, reason := e.gate(entry.ID, decision, confirm)

		selection, hasSelection := req.ItemIDs[entry.ID]
		if hasSelection {
			known := make(map[string]struct{}, len(es.Result.Items))
			for _, it := range es.Result.Items {
				known[it.ID] = struct{}{}
			}
			for _, id := range selection {
				if _, ok := known[id]; !ok {
					return nil, fmt.Errorf("%w: entry %q has no item %q", ErrUnknownItem, entry.ID, id)
				}
			}
		}

		pe := PlannedEntry{
			Entry:                entry,
			Risk:                 risk,
			Decision:             decision,
			Allowed:              allowed,
			BlockedReason:        reason,
			RequiresConfirmation: requiresConfirmation,
			Confirmed:            confirmed,
			DeletionMode:         decision.DeletionMode,
			Cached:               es.Cached,
			Diagnostics:          cloneSlice(es.Result.Diagnostics),
		}
		for _, item := range es.Result.Items {
			selected := true
			if hasSelection {
				selected = containsString(selection, item.ID)
			}
			pi := PlannedItem{Item: cloneItem(item), Selected: selected}
			switch {
			case !allowed:
				pi.Blocked = true
				pi.BlockReason = reason
			case item.Blocked && req.Force:
				pi.Forced = true
				pi.BlockReason = item.BlockReason
			case item.Blocked:
				if !req.IncludeBlocked {
					continue
				}
				pi.Blocked = true
				pi.BlockReason = blockReasonFor(item)
			}
			if pi.Executable() {
				pe.EstimatedBytes += item.Bytes
			}
			pe.Items = append(pe.Items, pi)
		}
		plan.Entries = append(plan.Entries, pe)
	}

	plan.Summary = summarize(plan.Entries)
	return plan, nil
}

func blockReasonFor(item primitives.Item) string {
	if item.BlockReason != "" {
		return item.BlockReason
	}
	return "item was blocked during scan"
}

func summarize(entries []PlannedEntry) PlanSummary {
	var s PlanSummary
	s.TotalEntries = len(entries)
	for _, pe := range entries {
		if !pe.Allowed {
			s.BlockedEntries++
		}
		executable := 0
		for _, pi := range pe.Items {
			if !pi.Selected {
				continue
			}
			s.TotalItems++
			if pi.Blocked {
				s.BlockedItems++
				continue
			}
			executable++
			s.ExecutableItems++
			if pi.Item.Bytes > 0 {
				s.EstimatedBytes += pi.Item.Bytes
			}
		}
		if pe.Allowed && executable > 0 {
			s.ExecutableEntries++
		}
	}
	return s
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedStringKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
