package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

// truncate fits a single styled or plain line into width display columns using
// x/ansi's width-aware truncation. ANSI sequences are preserved and closed, so
// callers may pass lipgloss-rendered strings. When width <= 0 it returns "".
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= width {
		return s
	}
	return ansi.Truncate(s, width, "…")
}

// padRight truncates s to width and pads it with spaces to exactly width
// display columns.
func padRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = truncate(s, width)
	if w := ansi.StringWidth(s); w < width {
		s += strings.Repeat(" ", width-w)
	}
	return s
}

// padLeft right-aligns s within width display columns.
func padLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = truncate(s, width)
	if w := ansi.StringWidth(s); w < width {
		s = strings.Repeat(" ", width-w) + s
	}
	return s
}

// fit is an alias for padRight used at table column sites.
func fit(s string, width int) string { return padRight(s, width) }

// formatBytes renders a byte count using binary units.
func formatBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	v := float64(n) / 1024
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// formatDuration renders a duration compactly (for example 1h2m, 45s).
func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Second {
		return "<1s"
	}
	total := int64(d / time.Second)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	var b strings.Builder
	if h > 0 {
		fmt.Fprintf(&b, "%dh", h)
	}
	if m > 0 {
		fmt.Fprintf(&b, "%dm", m)
	}
	if s > 0 && h == 0 {
		fmt.Fprintf(&b, "%ds", s)
	}
	return b.String()
}

// formatTimestamp renders a UTC timestamp compactly for list rows.
func formatTimestamp(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format("01-02 15:04:05")
}

// formatFullTimestamp renders a UTC timestamp with date for detail views.
func formatFullTimestamp(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format("2006-01-02 15:04:05Z")
}

func plural(n int, singular, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func joinNonEmpty(sep string, parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// kindTitle returns the display name for a registry kind.
func kindTitle(kind registry.Kind) string {
	switch kind {
	case registry.KindCleanup:
		return "Cleanup"
	case registry.KindUpgrade:
		return "Upgrades"
	default:
		return string(kind)
	}
}

// formatEntryDetail renders the modal detail lines for a registry entry and
// its optional scan outcome.
func formatEntryDetail(entry registry.Entry, scan *engine.EntryScan) []string {
	lines := []string{
		"ID: " + entry.ID,
		"Name: " + entry.Name,
		"Kind: " + string(entry.Kind),
		"Risk: " + string(entry.Risk),
		"Category: " + entry.Category,
		"Source: " + entry.Source,
		"Enabled by default: " + yesNo(entry.EnabledByDefault),
		"Platforms: " + joinNonEmpty(", ", entry.Platforms...),
		"Tags: " + joinNonEmpty(", ", entry.Tags...),
		"Requires FDA: " + yesNo(entry.RequiresFDA),
		"Primitive: " + string(entry.Primitive.Type),
	}
	if entry.Description != "" {
		lines = append(lines, "", "Description:", entry.Description)
	}
	if entry.Notes != "" {
		lines = append(lines, "", "Notes:", entry.Notes)
	}
	if scan != nil {
		lines = append(lines, "", "SCAN")
		switch scan.Status {
		case engine.ScanStatusScanned:
			cached := ""
			if scan.Cached {
				cached = " (cached)"
			}
			lines = append(lines, fmt.Sprintf("Status: scanned%s · %s · %s",
				cached, plural(len(scan.Items()), "item", "items"), formatBytes(scanTotalBytes(scan))))
			for _, it := range scan.Items() {
				lines = append(lines, "  - "+formatScanItem(it))
			}
			if len(scan.Items()) == 0 {
				lines = append(lines, "  (no items found)")
			}
		case engine.ScanStatusSkipped:
			lines = append(lines, "Status: skipped", "Reason: "+scan.SkipReason)
		case engine.ScanStatusFailed:
			lines = append(lines, "Status: failed", "Error: "+scan.Error)
		default:
			lines = append(lines, "Status: "+scan.Status)
		}
		for _, d := range scan.Diagnostics {
			lines = append(lines, fmt.Sprintf("  ! [%s] %s: %s", d.Level, d.Code, d.Message))
		}
	}
	return lines
}

func scanTotalBytes(scan *engine.EntryScan) int64 {
	if scan == nil || scan.Result == nil {
		return 0
	}
	return scan.Result.TotalBytes
}

// formatVersionSpan renders a clean version transition without dangling arrows
// when only one side is known.
func formatVersionSpan(current, latest string) string {
	cur := strings.TrimSpace(current)
	lat := strings.TrimSpace(latest)
	switch {
	case cur != "" && lat != "":
		return cur + " → " + lat
	case cur != "":
		return cur
	case lat != "":
		return "→ " + lat
	default:
		return ""
	}
}

// renderBar draws a compact Unicode meter of width cells for pct in [0, 100].
func renderBar(pct float64, width int) string {
	if width <= 0 {
		width = 10
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int((pct/100.0)*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func formatScanItem(it primitives.Item) string {
	parts := []string{it.Target}
	if it.Title != "" && it.Title != it.Target {
		parts = append(parts, "("+it.Title+")")
	}
	if ver := formatVersionSpan(it.CurrentVersion, it.LatestVersion); ver != "" {
		parts = append(parts, ver)
	}
	if it.Bytes > 0 {
		parts = append(parts, "["+formatBytes(it.Bytes)+"]")
	}
	if it.Blocked {
		parts = append(parts, "BLOCKED: "+it.BlockReason)
	}
	return strings.Join(parts, " ")
}

func planIsUpgradeOnly(plan *engine.Plan) bool {
	if plan == nil || len(plan.Entries) == 0 {
		return false
	}
	for _, pe := range plan.Entries {
		if pe.Entry.Kind != registry.KindUpgrade {
			return false
		}
	}
	return true
}

// formatPlanLines renders a plan as human-readable lines for detail modals and
// confirmation prompts.
func formatPlanLines(plan *engine.Plan) []string {
	if plan == nil {
		return []string{"(no plan)"}
	}
	dryRun := "no"
	if plan.DryRun {
		dryRun = "yes"
	}
	isUpgrade := planIsUpgradeOnly(plan)
	summary := fmt.Sprintf("Dry run: %s · %s executable, %s blocked · %s executable, %s blocked",
		dryRun,
		plural(plan.Summary.ExecutableEntries, "entry", "entries"),
		plural(plan.Summary.BlockedEntries, "entry", "entries"),
		plural(plan.Summary.ExecutableItems, "item", "items"),
		plural(plan.Summary.BlockedItems, "item", "items"),
	)
	if !isUpgrade || plan.Summary.EstimatedBytes > 0 {
		summary += " · estimated " + formatBytes(plan.Summary.EstimatedBytes)
	}
	lines := []string{summary}
	for _, pe := range plan.Entries {
		state := "allowed"
		if !pe.Allowed {
			state = "blocked: " + pe.BlockedReason
		} else if pe.RequiresConfirmation && !pe.Confirmed {
			state = "allowed (requires confirmation)"
		}
		if pe.Entry.Kind == registry.KindUpgrade {
			lines = append(lines, fmt.Sprintf("[%s] %s — %s (%s, %s)", pe.Risk, pe.Entry.ID, pe.Entry.Name, pe.Entry.Kind, state))
		} else {
			lines = append(lines, fmt.Sprintf("[%s] %s — %s (%s, deletion: %s, %s)", pe.Risk, pe.Entry.ID, pe.Entry.Name, pe.Entry.Kind, pe.DeletionMode, state))
		}
		for _, pi := range pe.Items {
			flag := "would run"
			if !pi.Selected {
				flag = "not selected"
			} else if pi.Blocked {
				flag = "blocked: " + pi.BlockReason
			}
			lines = append(lines, "  - ["+flag+"] "+formatScanItem(pi.Item))
		}
		for _, d := range pe.Diagnostics {
			lines = append(lines, fmt.Sprintf("  ! [%s] %s: %s", d.Level, d.Code, d.Message))
		}
	}
	if len(plan.Entries) == 0 {
		lines = append(lines, "  (no entries in plan)")
	}
	return lines
}

// formatAuditRecordDetail renders a single audit row for the detail modal.
func formatAuditRecordDetail(rec store.AuditRecord) []string {
	lines := []string{
		fmt.Sprintf("Record: #%d", rec.ID),
		"Created: " + formatFullTimestamp(rec.CreatedAt),
		"Entry: " + rec.EntryID,
		"Kind: " + rec.Kind,
		"Action: " + rec.Action,
		"Risk: " + rec.Risk,
		"Status: " + rec.Status,
		"Dry run: " + yesNo(rec.DryRun),
		"Bytes reclaimed: " + formatBytes(rec.BytesReclaimed),
		"Target: " + rec.Target,
	}
	if rec.Error != "" {
		lines = append(lines, "Error: "+rec.Error)
	}
	if rec.MetadataJSON != "" {
		lines = append(lines, "", "Metadata:", rec.MetadataJSON)
	}
	return lines
}
