package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// maxLogLines bounds the retained execution log so long sessions do not grow
// memory without limit while still streaming live output.
const maxLogLines = 500

type scanResultMsg struct {
	kind   registry.Kind
	report *engine.ScanReport
	err    error
}

type planResultMsg struct {
	kind   registry.Kind
	plan   *engine.Plan
	dryRun bool
	err    error
}

// executeRequestMsg is produced by the confirm dialog's action command and
// handled on the Update goroutine so execution state is mutated race-free.
type executeRequestMsg struct {
	kind registry.Kind
	plan *engine.Plan
}

type progressMsg struct {
	kind  registry.Kind
	event engine.ProgressEvent
}

type executeDoneMsg struct {
	kind   registry.Kind
	report *engine.ExecuteReport
	err    error
}

// mutationTab implements the Cleanup and Upgrades tabs. Both share the same
// Scan → Plan → (confirm) → Execute workflow over the shared engine.
type mutationTab struct {
	opts Options
	ctx  context.Context
	th   theme
	kind registry.Kind

	entries  []registry.Entry
	selected map[string]bool
	cursor   int
	scroll   int
	listRows int

	scanReport *engine.ScanReport
	scanning   bool
	scanErr    error

	planning bool

	executing  bool
	logs       []string
	logCh      <-chan tea.Msg
	execErr    error
	lastReport *engine.ExecuteReport

	status    string
	statusErr bool
}

var _ component = (*mutationTab)(nil)

func newMutationTab(ctx context.Context, opts Options, kind registry.Kind) *mutationTab {
	t := &mutationTab{
		opts:     opts,
		ctx:      ctx,
		th:       styles,
		kind:     kind,
		selected: make(map[string]bool),
	}
	for _, e := range opts.Entries {
		if e.Kind == kind {
			t.entries = append(t.entries, e)
		}
	}
	sort.SliceStable(t.entries, func(i, j int) bool { return t.entries[i].ID < t.entries[j].ID })
	for _, e := range t.entries {
		if e.EnabledByDefault {
			t.selected[e.ID] = true
		}
	}
	return t
}

func (t *mutationTab) Init() tea.Cmd { return nil }

func (t *mutationTab) KeyHints() string {
	return "space select · a all · enter details · r scan · p preview · x execute · ↑↓ move"
}

func (t *mutationTab) setStatus(text string, isErr bool) {
	t.status = text
	t.statusErr = isErr
}

func (t *mutationTab) selectedIDs() []string {
	var ids []string
	for _, e := range t.entries {
		if t.selected[e.ID] {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

func (t *mutationTab) selectedCount() int {
	n := 0
	for _, e := range t.entries {
		if t.selected[e.ID] {
			n++
		}
	}
	return n
}

func (t *mutationTab) entryAtCursor() (registry.Entry, bool) {
	if len(t.entries) == 0 || t.cursor < 0 || t.cursor >= len(t.entries) {
		return registry.Entry{}, false
	}
	return t.entries[t.cursor], true
}

func (t *mutationTab) scanFor(id string) (engine.EntryScan, bool) {
	if t.scanReport == nil {
		return engine.EntryScan{}, false
	}
	return t.scanReport.Entry(id)
}

func (t *mutationTab) clampCursor() {
	if len(t.entries) == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= len(t.entries) {
		t.cursor = len(t.entries) - 1
	}
}

func (t *mutationTab) page() int {
	if t.listRows > 1 {
		return t.listRows - 1
	}
	return 10
}

func (t *mutationTab) ensureVisible() {
	rows := t.listRows
	if rows < 1 {
		rows = 10
	}
	if t.cursor < t.scroll {
		t.scroll = t.cursor
	}
	if t.cursor >= t.scroll+rows {
		t.scroll = t.cursor - rows + 1
	}
	maxScroll := len(t.entries) - rows
	if maxScroll < 0 {
		maxScroll = 0
	}
	if t.scroll > maxScroll {
		t.scroll = maxScroll
	}
	if t.scroll < 0 {
		t.scroll = 0
	}
}

func (t *mutationTab) scanCmd() tea.Cmd {
	if t.opts.Engine == nil {
		return nil
	}
	eng, ctx, kind := t.opts.Engine, t.ctx, t.kind
	return func() tea.Msg {
		report, err := eng.Scan(ctx, engine.ScanRequest{
			Kind:            kind,
			IncludeDisabled: true,
			UseCache:        true,
		})
		return scanResultMsg{kind: kind, report: report, err: err}
	}
}

func (t *mutationTab) planCmd(dryRun bool, ids []string) tea.Cmd {
	if t.opts.Engine == nil || t.scanReport == nil {
		return nil
	}
	eng, kind, scan := t.opts.Engine, t.kind, t.scanReport
	req := engine.PlanRequest{
		EntryIDs: append([]string(nil), ids...),
		DryRun:   dryRun,
	}
	if !dryRun {
		// The confirmation dialog is the user's confirmation; the engine still
		// re-evaluates policy and blocks destructive entries when configured.
		req.ConfirmCaution = true
		req.ConfirmDestructive = true
	}
	return func() tea.Msg {
		plan, err := eng.Plan(scan, req)
		return planResultMsg{kind: kind, plan: plan, dryRun: dryRun, err: err}
	}
}

func (t *mutationTab) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case scanResultMsg:
		if msg.kind != t.kind {
			return nil
		}
		t.scanning = false
		if msg.err != nil {
			t.scanErr = msg.err
			t.setStatus("scan failed: "+msg.err.Error(), true)
			return nil
		}
		t.scanErr = nil
		t.scanReport = msg.report
		if msg.report != nil {
			t.setStatus(fmt.Sprintf("Scan complete — %s · %s",
				plural(msg.report.TotalItems, "item", "items"), formatBytes(msg.report.TotalBytes)), false)
		} else {
			t.setStatus("Scan complete", false)
		}
		return nil

	case planResultMsg:
		if msg.kind != t.kind {
			return nil
		}
		t.planning = false
		if msg.err != nil {
			t.setStatus("plan failed: "+msg.err.Error(), true)
			return nil
		}
		if msg.plan == nil {
			t.setStatus("plan failed: empty plan", true)
			return nil
		}
		if msg.dryRun {
			t.setStatus("Plan preview ready", false)
			return requestDetail(kindTitle(t.kind)+" plan (dry run)", formatPlanLines(msg.plan))
		}
		if msg.plan.Summary.ExecutableEntries == 0 {
			t.setStatus("Nothing executable — check selection or safety policy", true)
			return nil
		}
		plan := msg.plan
		kind := t.kind
		action := func() tea.Msg { return executeRequestMsg{kind: kind, plan: plan} }
		return requestConfirm(confirmRequestMsg{
			title:        "Execute " + strings.ToLower(kindTitle(t.kind)) + " plan?",
			lines:        formatPlanLines(plan),
			confirmLabel: "y/enter execute · n/esc cancel",
			danger:       planHasDestructive(plan),
			action:       action,
		})

	case executeRequestMsg:
		if msg.kind != t.kind {
			return nil
		}
		return t.startExecute(msg.plan)

	case progressMsg:
		if msg.kind != t.kind || t.logCh == nil {
			return nil
		}
		t.appendLog(formatProgressEvent(msg.event, t.opts.Now))
		return waitMsg(t.logCh)

	case executeDoneMsg:
		if msg.kind != t.kind || t.logCh == nil {
			return nil
		}
		t.finishExecute(msg.report, msg.err)
		return nil

	case tea.KeyPressMsg:
		return t.handleKey(msg)
	}
	return nil
}

func planHasDestructive(plan *engine.Plan) bool {
	if plan == nil {
		return false
	}
	for _, pe := range plan.Entries {
		if pe.Allowed && pe.Risk == safety.RiskDestructive {
			return true
		}
	}
	return false
}

func (t *mutationTab) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		t.cursor--
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "down", "j":
		t.cursor++
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "pgup", "ctrl+u":
		t.cursor -= t.page()
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "pgdown", "ctrl+d":
		t.cursor += t.page()
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "home":
		t.cursor = 0
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "end":
		t.cursor = len(t.entries) - 1
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "space":
		if e, ok := t.entryAtCursor(); ok {
			t.selected[e.ID] = !t.selected[e.ID]
		}
		return nil
	case "a":
		if len(t.entries) == 0 {
			return nil
		}
		all := true
		for _, e := range t.entries {
			if !t.selected[e.ID] {
				all = false
				break
			}
		}
		for _, e := range t.entries {
			t.selected[e.ID] = !all
		}
		return nil
	case "enter", "d":
		e, ok := t.entryAtCursor()
		if !ok {
			return nil
		}
		var scan *engine.EntryScan
		if es, found := t.scanFor(e.ID); found {
			scan = &es
		}
		return requestDetail(kindTitle(t.kind)+" entry: "+e.ID, formatEntryDetail(e, scan))
	case "r", "s":
		if t.executing {
			t.setStatus("execution in progress — wait for it to finish", false)
			return nil
		}
		if t.opts.Engine == nil {
			t.setStatus("engine unavailable", true)
			return nil
		}
		t.scanning = true
		t.scanErr = nil
		t.setStatus("Scanning "+strings.ToLower(kindTitle(t.kind))+" entries…", false)
		return t.scanCmd()
	case "p":
		if t.executing {
			t.setStatus("execution in progress — wait for it to finish", false)
			return nil
		}
		if t.planning || t.scanning {
			return nil
		}
		if t.opts.Engine == nil {
			t.setStatus("engine unavailable", true)
			return nil
		}
		if t.scanReport == nil {
			t.setStatus("Scan first (r) before planning", true)
			return nil
		}
		ids := t.selectedIDs()
		if len(ids) == 0 {
			t.setStatus("Select at least one entry (space / a)", true)
			return nil
		}
		t.planning = true
		t.setStatus("Building plan preview…", false)
		return t.planCmd(true, ids)
	case "x":
		if t.executing {
			t.setStatus("execution in progress — wait for it to finish", false)
			return nil
		}
		if t.planning || t.scanning {
			return nil
		}
		if t.opts.Engine == nil {
			t.setStatus("engine unavailable", true)
			return nil
		}
		if t.scanReport == nil {
			t.setStatus("Scan first (r) before executing", true)
			return nil
		}
		ids := t.selectedIDs()
		if len(ids) == 0 {
			t.setStatus("Select at least one entry (space / a)", true)
			return nil
		}
		t.planning = true
		t.setStatus("Building execution plan…", false)
		return t.planCmd(false, ids)
	case "esc":
		t.status = ""
		t.statusErr = false
		return nil
	}
	return nil
}

func (t *mutationTab) appendLog(line string) {
	t.logs = append(t.logs, line)
	if len(t.logs) > maxLogLines {
		trimmed := make([]string, maxLogLines)
		copy(trimmed, t.logs[len(t.logs)-maxLogLines:])
		t.logs = trimmed
	}
}

func (t *mutationTab) startExecute(plan *engine.Plan) tea.Cmd {
	if t.opts.Engine == nil {
		t.setStatus("engine unavailable", true)
		return nil
	}
	if plan == nil {
		t.setStatus("no plan to execute", true)
		return nil
	}
	if t.executing {
		t.setStatus("execution already in progress", false)
		return nil
	}
	t.executing = true
	t.execErr = nil
	t.lastReport = nil
	t.setStatus("Executing…", false)
	t.appendLog("Starting execution…")

	ch := make(chan tea.Msg, 64)
	t.logCh = ch
	eng, ctx, kind := t.opts.Engine, t.ctx, t.kind
	send := func(msg tea.Msg) {
		select {
		case ch <- msg:
		case <-ctx.Done():
		}
	}
	go func() {
		report, err := eng.Execute(ctx, plan, engine.ExecuteRequest{
			DryRun:             false,
			ConfirmCaution:     true,
			ConfirmDestructive: true,
			OnProgress: func(ev engine.ProgressEvent) {
				send(progressMsg{kind: kind, event: ev})
			},
		})
		send(executeDoneMsg{kind: kind, report: report, err: err})
		close(ch)
	}()
	return waitMsg(ch)
}

func (t *mutationTab) finishExecute(report *engine.ExecuteReport, err error) {
	t.executing = false
	t.logCh = nil
	t.execErr = err
	if report == nil {
		if err != nil {
			t.appendLog("Execution failed: " + err.Error())
			t.setStatus("execution failed: "+err.Error(), true)
		} else {
			t.appendLog("Execution finished without a report")
			t.setStatus("execution finished without a report", true)
		}
		return
	}
	t.lastReport = report

	dryRun := "no"
	if report.DryRun {
		dryRun = "yes"
	}
	t.appendLog(fmt.Sprintf("Execution complete — %s, %s, %s reclaimed (dry-run: %s)",
		plural(len(report.Entries), "entry", "entries"),
		plural(report.AuditRecords, "audit record", "audit records"),
		formatBytes(report.BytesReclaimed), dryRun))
	for _, ex := range report.Entries {
		line := fmt.Sprintf("  [%s] %s — %s", ex.Status, ex.EntryID, ex.EntryName)
		if ex.Reason != "" {
			line += " — " + ex.Reason
		}
		if ex.Error != "" {
			line += " — error: " + ex.Error
		}
		if ex.BytesReclaimed > 0 {
			line += " (" + formatBytes(ex.BytesReclaimed) + ")"
		}
		t.appendLog(line)
		for _, r := range ex.Results {
			itemLine := fmt.Sprintf("      - %s: %s %s", nonEmpty(r.Item.Target, r.Item.ID), r.Action, r.Status)
			if r.BytesReclaimed > 0 {
				itemLine += " (" + formatBytes(r.BytesReclaimed) + ")"
			}
			if r.TrashPath != "" {
				itemLine += " -> " + r.TrashPath
			}
			if r.Error != "" {
				itemLine += " — " + r.Error
			}
			t.appendLog(itemLine)
		}
	}
	for _, p := range report.Problems {
		t.appendLog(fmt.Sprintf("  ! problem [%s] %s: %v", p.Stage, p.EntryID, p.Err))
	}
	if err != nil {
		t.appendLog("Execution reported error: " + err.Error())
		t.setStatus("execution completed with errors — press r to re-scan", true)
	} else {
		t.setStatus(fmt.Sprintf("Execution complete — %s reclaimed · press r to re-scan", formatBytes(report.BytesReclaimed)), false)
	}
}

func formatProgressEvent(ev engine.ProgressEvent, now func() time.Time) string {
	ts := ev.Timestamp
	if ts.IsZero() && now != nil {
		ts = now()
	}
	prefix := ""
	if !ts.IsZero() {
		prefix = ts.UTC().Format("15:04:05") + " "
	}
	label := ev.EntryID
	if ev.EntryName != "" {
		label += " (" + ev.EntryName + ")"
	}
	switch ev.Kind {
	case engine.ProgressStarted:
		return prefix + fmt.Sprintf("%s: started %s", ev.Phase, plural(ev.Total, "entry", "entries"))
	case engine.ProgressEntryStarted:
		return prefix + "→ " + label
	case engine.ProgressEntryCompleted:
		cached := ""
		if ev.Cached {
			cached = " (cached)"
		}
		return prefix + fmt.Sprintf("✓ %s — %s%s (%d/%d)", label, formatBytes(ev.Bytes), cached, ev.Completed, ev.Total)
	case engine.ProgressEntrySkipped:
		msg := nonEmpty(ev.Message, "skipped")
		return prefix + fmt.Sprintf("– %s — %s (%d/%d)", label, msg, ev.Completed, ev.Total)
	case engine.ProgressEntryFailed:
		errText := nonEmpty(ev.Error, nonEmpty(ev.Message, "failed"))
		return prefix + fmt.Sprintf("✗ %s — %s (%d/%d)", label, errText, ev.Completed, ev.Total)
	case engine.ProgressCompleted:
		msg := nonEmpty(ev.Message, "complete")
		return prefix + fmt.Sprintf("%s: %s — %s", ev.Phase, msg, formatBytes(ev.Bytes))
	default:
		return prefix + fmt.Sprintf("%s %s %s", ev.Phase, ev.Kind, label)
	}
}

func (t *mutationTab) summaryLine() string {
	parts := []string{
		fmt.Sprintf("%s — %s · %d selected", kindTitle(t.kind), plural(len(t.entries), "entry", "entries"), t.selectedCount()),
	}
	switch {
	case t.scanning:
		parts = append(parts, "scanning…")
	case t.scanReport != nil:
		parts = append(parts, fmt.Sprintf("scan: %s · %s",
			plural(t.scanReport.TotalItems, "item", "items"), formatBytes(t.scanReport.TotalBytes)))
	default:
		parts = append(parts, "press r to scan")
	}
	if t.planning {
		parts = append(parts, "planning…")
	}
	if t.executing {
		parts = append(parts, "executing…")
	}
	return strings.Join(parts, " · ")
}

const mutationFixedWidth = 2 + 4 + 1 + 11 + 1 + 22 + 1 + 6 + 1 + 9 + 1 + 12

func mutationNameWidth(width int) int {
	w := width - mutationFixedWidth - 1
	if w < 8 {
		w = 8
	}
	return w
}

func (t *mutationTab) columnHeader(width int) string {
	nameW := mutationNameWidth(width)
	header := "  " + fit("SEL", 4) + " " + fit("RISK", 11) + " " + fit("ID", 22) + " " +
		fit("NAME", nameW) + " " + fit("ITEMS", 6) + " " + fit("SIZE", 9) + " " + fit("SCAN", 12)
	return truncate(header, width)
}

func formatMutationRow(e registry.Entry, selected bool, scan *engine.EntryScan, width int) string {
	sel := "[ ]"
	if selected {
		sel = "[x]"
	}
	items := "—"
	size := "—"
	status := "not scanned"
	if scan != nil {
		switch scan.Status {
		case engine.ScanStatusScanned:
			items = itoa(len(scan.Items()))
			size = formatBytes(scanTotalBytes(scan))
			status = "scanned"
			if scan.Cached {
				status += "*"
			}
		case engine.ScanStatusSkipped:
			status = "skipped"
		case engine.ScanStatusFailed:
			status = "failed"
		default:
			status = nonEmpty(scan.Status, "unknown")
		}
	}
	nameW := mutationNameWidth(width)
	row := "  " + fit(sel, 4) + " " + fit(string(e.Risk), 11) + " " + fit(e.ID, 22) + " " +
		fit(e.Name, nameW) + " " + fit(items, 6) + " " + fit(size, 9) + " " + fit(status, 12)
	return truncate(row, width)
}

func (t *mutationTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return
	}
	width := area.Dx()
	y := area.Min.Y

	drawLine(scr, area.Min.X, y, width, t.th.header.Render(truncate(t.summaryLine(), width)))
	y++
	if t.status != "" && y < area.Min.Y+area.Dy() {
		style := t.th.muted
		if t.statusErr {
			style = t.th.danger
		}
		drawLine(scr, area.Min.X, y, width, style.Render(truncate(t.status, width)))
		y++
	}
	if y >= area.Min.Y+area.Dy() {
		t.listRows = 0
		return
	}
	drawLine(scr, area.Min.X, y, width, t.th.muted.Render(truncate(t.columnHeader(width), width)))
	y++

	remaining := (area.Min.Y + area.Dy()) - y
	if remaining <= 0 {
		t.listRows = 0
		return
	}

	// Reserve a live log panel when execution output exists.
	logPanel, logLines := 0, 0
	if len(t.logs) > 0 || t.executing {
		logPanel = remaining / 3
		if logPanel < 3 {
			logPanel = 3
		}
		if logPanel > 9 {
			logPanel = 9
		}
		if logPanel >= remaining {
			logPanel = remaining - 1
		}
		if logPanel < 2 {
			logPanel = 0
		} else {
			logLines = logPanel - 1
		}
	}
	listRows := remaining - logPanel
	if listRows < 1 {
		listRows = 1
	}
	t.listRows = listRows
	t.ensureVisible()

	if len(t.entries) == 0 {
		msg := "  No " + strings.ToLower(kindTitle(t.kind)) + " entries in the resolved registry."
		drawLine(scr, area.Min.X, y, width, t.th.muted.Render(truncate(msg, width)))
	} else {
		for i := 0; i < listRows; i++ {
			idx := t.scroll + i
			if idx >= len(t.entries) {
				break
			}
			e := t.entries[idx]
			var scan *engine.EntryScan
			if es, ok := t.scanFor(e.ID); ok {
				scan = &es
			}
			row := formatMutationRow(e, t.selected[e.ID], scan, width)
			style := t.th.body
			if t.selected[e.ID] {
				style = t.th.selected
			}
			if idx == t.cursor {
				style = t.th.cursor
			}
			drawLine(scr, area.Min.X, y+i, width, style.Render(padRight(row, width)))
		}
	}

	if logPanel >= 2 && logLines > 0 {
		logTop := y + listRows
		title := "── Execution log (" + itoa(len(t.logs)) + " lines)"
		drawLine(scr, area.Min.X, logTop, width, t.th.muted.Render(truncate(title, width)))
		start := len(t.logs) - logLines
		if start < 0 {
			start = 0
		}
		shown := t.logs[start:]
		for i, line := range shown {
			if i >= logLines {
				break
			}
			style := t.th.log
			if strings.Contains(line, "✗") || strings.Contains(line, "failed") || strings.Contains(line, "error") {
				style = t.th.danger
			}
			drawLine(scr, area.Min.X, logTop+1+i, width, style.Render(truncate("  "+line, width)))
		}
	}
}
