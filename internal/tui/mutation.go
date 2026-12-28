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
	exec *executionScope

	entries  []registry.Entry
	selected map[string]bool
	cursor   int
	scroll   int
	listRows int

	categories   []string
	categoryIdx  int
	sortMode     int // 0: default (ID), 1: size desc, 2: name, 3: risk
	searchActive bool
	searchQuery  string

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

var (
	_ component        = (*mutationTab)(nil)
	_ textInputCapture = (*mutationTab)(nil)
)

func newMutationTab(ctx context.Context, opts Options, kind registry.Kind, exec *executionScope) *mutationTab {
	t := &mutationTab{
		opts:     opts,
		ctx:      ctx,
		th:       styles,
		kind:     kind,
		exec:     exec,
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
	catSet := make(map[string]struct{})
	for _, e := range t.entries {
		if cat := strings.TrimSpace(e.Category); cat != "" {
			catSet[cat] = struct{}{}
		}
	}
	cats := make([]string, 0, len(catSet))
	for cat := range catSet {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	t.categories = append([]string{"all"}, cats...)
	return t
}

func (t *mutationTab) Init() tea.Cmd { return nil }

func (t *mutationTab) CapturesTextInput() bool { return t.searchActive }

func (t *mutationTab) KeyHints() string {
	if t.kind == registry.KindUpgrade {
		return "space select · a available · enter execute · d info · / search · c category · r scan · ↑↓ move"
	}
	return "space select · a safe · enter execute · d info · / search · c category · o sort · r scan · p preview · ↑↓ move"
}

func (t *mutationTab) setStatus(text string, isErr bool) {
	t.status = text
	t.statusErr = isErr
}

func (t *mutationTab) trashFirst() bool {
	if t.opts.Config != nil {
		return t.opts.Config.Safety.TrashFirst
	}
	return true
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

// upgradeGroup classifies an upgrade entry into the Homebrew / App / CLI
// groups shown as headers in the Upgrades tab.
func upgradeGroup(e registry.Entry) string {
	tags := make(map[string]bool, len(e.Tags))
	for _, tag := range e.Tags {
		tags[strings.ToLower(strings.TrimSpace(tag))] = true
	}
	id := strings.ToLower(e.ID)
	name := strings.ToLower(e.Name)
	category := strings.ToLower(e.Category)
	if tags["brew"] || tags["homebrew"] || strings.Contains(id, "homebrew") ||
		strings.HasPrefix(id, "brew") || strings.Contains(id, "brew-") ||
		strings.Contains(name, "homebrew") {
		return "Homebrew"
	}
	if e.Primitive.Type == registry.PrimitiveAppBundle || category == "app-updates" ||
		tags["apps"] || tags["app"] || tags["sparkle"] || tags["mas"] || tags["app-store"] {
		return "App"
	}
	return "CLI"
}

func upgradeGroupRank(group string) int {
	switch group {
	case "Homebrew":
		return 0
	case "App":
		return 1
	default:
		return 2
	}
}

// fuzzySubsequence reports whether every rune of needle appears in haystack
// in order, case-insensitively.
func fuzzySubsequence(needle, haystack string) bool {
	if needle == "" {
		return true
	}
	want := []rune(strings.ToLower(needle))
	got := 0
	for _, r := range strings.ToLower(haystack) {
		if r == want[got] {
			got++
			if got == len(want) {
				return true
			}
		}
	}
	return false
}

func fuzzyMatchesEntry(e registry.Entry, query string) bool {
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return true
	}
	fields := []string{e.ID, e.Name, e.Category, e.Description}
	fields = append(fields, e.Tags...)
	for _, tok := range tokens {
		matched := false
		for _, field := range fields {
			if field != "" && fuzzySubsequence(tok, field) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (t *mutationTab) currentCategory() string {
	if t.categoryIdx >= 0 && t.categoryIdx < len(t.categories) {
		return t.categories[t.categoryIdx]
	}
	return "all"
}

// visibleEntries applies the category filter and fuzzy query, then orders
// upgrades so their Homebrew / App / CLI groups are contiguous.
func (t *mutationTab) visibleEntries() []registry.Entry {
	cat := ""
	if t.categoryIdx > 0 && t.categoryIdx < len(t.categories) {
		cat = t.categories[t.categoryIdx]
	}
	query := strings.TrimSpace(t.searchQuery)
	out := make([]registry.Entry, 0, len(t.entries))
	for _, e := range t.entries {
		if cat != "" && e.Category != cat {
			continue
		}
		if query != "" && !fuzzyMatchesEntry(e, query) {
			continue
		}
		out = append(out, e)
	}
	if t.kind == registry.KindUpgrade {
		sort.SliceStable(out, func(i, j int) bool {
			ri, rj := upgradeGroupRank(upgradeGroup(out[i])), upgradeGroupRank(upgradeGroup(out[j]))
			if ri != rj {
				return ri < rj
			}
			return out[i].ID < out[j].ID
		})
	} else {
		switch t.sortMode {
		case 1: // size descending
			sort.SliceStable(out, func(i, j int) bool {
				bi := t.scannedBytes(out[i].ID)
				bj := t.scannedBytes(out[j].ID)
				if bi != bj {
					return bi > bj
				}
				return out[i].ID < out[j].ID
			})
		case 2: // alphabetical by name
			sort.SliceStable(out, func(i, j int) bool {
				li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
				if li != lj {
					return li < lj
				}
				return out[i].ID < out[j].ID
			})
		case 3: // risk tier ascending (safe -> caution -> destructive)
			sort.SliceStable(out, func(i, j int) bool {
				if out[i].Risk.Severity() != out[j].Risk.Severity() {
					return out[i].Risk.Severity() < out[j].Risk.Severity()
				}
				return out[i].ID < out[j].ID
			})
		}
	}
	return out
}

func (t *mutationTab) scannedBytes(id string) int64 {
	es, ok := t.scanFor(id)
	if !ok || es.Result == nil {
		return 0
	}
	return es.Result.TotalBytes
}

func (t *mutationTab) entryAtCursor() (registry.Entry, bool) {
	entries := t.visibleEntries()
	if len(entries) == 0 || t.cursor < 0 || t.cursor >= len(entries) {
		return registry.Entry{}, false
	}
	return entries[t.cursor], true
}

func (t *mutationTab) scanFor(id string) (engine.EntryScan, bool) {
	if t.scanReport == nil {
		return engine.EntryScan{}, false
	}
	return t.scanReport.Entry(id)
}

func (t *mutationTab) clampCursor() {
	n := len(t.visibleEntries())
	if n == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= n {
		t.cursor = n - 1
	}
}

func (t *mutationTab) resetFilterPosition() {
	t.cursor = 0
	t.scroll = 0
}

func (t *mutationTab) page() int {
	if t.listRows > 1 {
		return t.listRows - 1
	}
	return 10
}

type mutationDisplayRow struct {
	header     string
	entry      registry.Entry
	entryIndex int
	isHeader   bool
}

func (t *mutationTab) displayRows() []mutationDisplayRow {
	entries := t.visibleEntries()
	if t.kind != registry.KindUpgrade || len(entries) == 0 {
		rows := make([]mutationDisplayRow, len(entries))
		for i, e := range entries {
			rows[i] = mutationDisplayRow{entry: e, entryIndex: i}
		}
		return rows
	}
	rows := make([]mutationDisplayRow, 0, len(entries)+3)
	lastGroup := ""
	for i, e := range entries {
		group := upgradeGroup(e)
		if group != lastGroup {
			rows = append(rows, mutationDisplayRow{header: "── " + group + " ──", isHeader: true})
			lastGroup = group
		}
		rows = append(rows, mutationDisplayRow{entry: e, entryIndex: i})
	}
	return rows
}

func (t *mutationTab) ensureVisible() {
	t.clampCursor()
	rows := t.displayRows()
	if len(rows) == 0 {
		t.scroll = 0
		return
	}
	cursorRow := 0
	for i, r := range rows {
		if !r.isHeader && r.entryIndex == t.cursor {
			cursorRow = i
			break
		}
	}
	visibleRows := t.listRows
	if visibleRows < 1 {
		visibleRows = 10
	}
	if cursorRow < t.scroll {
		t.scroll = cursorRow
	}
	if cursorRow >= t.scroll+visibleRows {
		t.scroll = cursorRow - visibleRows + 1
	}
	maxScroll := len(rows) - visibleRows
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

func (t *mutationTab) moveCursor(delta int) {
	t.cursor += delta
	t.clampCursor()
	t.ensureVisible()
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
		t.clampCursor()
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
		content := buildConfirmContent(plan, t.trashFirst())
		action := func() tea.Msg { return executeRequestMsg{kind: kind, plan: plan} }
		return requestConfirm(confirmRequestMsg{
			title:        "Execute " + strings.ToLower(kindTitle(t.kind)) + " plan?",
			summary:      content.summary,
			warning:      content.warning,
			lines:        content.body,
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
		if pe.Risk == safety.RiskDestructive || pe.Entry.Risk == registry.RiskDestructive {
			return true
		}
	}
	return false
}

func destructiveEntries(plan *engine.Plan) []engine.PlannedEntry {
	if plan == nil {
		return nil
	}
	var out []engine.PlannedEntry
	for _, pe := range plan.Entries {
		if pe.Risk == safety.RiskDestructive || pe.Entry.Risk == registry.RiskDestructive {
			out = append(out, pe)
		}
	}
	return out
}

func planDeletionMode(plan *engine.Plan, trashFirst bool) safety.DeletionMode {
	if plan != nil {
		for _, pe := range plan.Entries {
			if pe.DeletionMode == safety.DeletionPermanent {
				return safety.DeletionPermanent
			}
		}
		for _, pe := range plan.Entries {
			if pe.DeletionMode == safety.DeletionTrash {
				return safety.DeletionTrash
			}
		}
	}
	return safety.ResolveDeletionMode(trashFirst)
}

// confirmContent splits a confirmation modal into the pinned header (plan
// summary, deletion mode, destructive warning) and the scrollable entry/target
// detail body.
type confirmContent struct {
	summary []string
	warning []string
	body    []string
}

// buildConfirmContent renders the confirmation modal content: the pinned
// summary and deletion mode, an explicit destructive warning when needed, and
// every selected entry with its risk badge, size, and selected items.
func buildConfirmContent(plan *engine.Plan, trashFirst bool) confirmContent {
	if plan == nil {
		return confirmContent{body: []string{"(no plan)"}}
	}
	content := confirmContent{
		summary: []string{
			fmt.Sprintf("Dry run: no · %s executable · %s selected · estimated %s reclaimable",
				plural(plan.Summary.ExecutableEntries, "entry", "entries"),
				plural(plan.Summary.ExecutableItems, "item", "items"),
				formatBytes(plan.Summary.EstimatedBytes)),
		},
	}
	mode := planDeletionMode(plan, trashFirst)
	if mode == safety.DeletionPermanent {
		content.summary = append(content.summary, "Deletion mode: Permanent (permanent) — irreversible removal")
	} else {
		content.summary = append(content.summary, "Deletion mode: Trash-first (trash) — deletions move to Trash")
	}
	if destructive := destructiveEntries(plan); len(destructive) > 0 {
		content.warning = append(content.warning, fmt.Sprintf("!! DESTRUCTIVE WARNING: %s included — data may be permanently lost !!",
			plural(len(destructive), "destructive entry", "destructive entries")))
	}
	for _, pe := range plan.Entries {
		risk := string(pe.Risk)
		if risk == "" {
			risk = string(pe.Entry.Risk)
		}
		selected := 0
		for _, pi := range pe.Items {
			if pi.Selected {
				selected++
			}
		}
		line := fmt.Sprintf("[%s] %s — %s · %s · %s",
			risk, pe.Entry.ID, pe.Entry.Name,
			plural(selected, "item", "items"),
			formatBytes(pe.EstimatedBytes))
		if !pe.Allowed {
			line += " · blocked: " + pe.BlockedReason
		}
		content.body = append(content.body, line)
		for _, pi := range pe.Items {
			if !pi.Selected {
				continue
			}
			target := nonEmpty(pi.Item.Target, pi.Item.ID)
			var itemLine string
			if pi.Item.CurrentVersion != "" || pi.Item.LatestVersion != "" {
				cur := pi.Item.CurrentVersion
				if cur == "" {
					cur = "?"
				}
				latest := pi.Item.LatestVersion
				if latest == "" {
					latest = "?"
				}
				itemLine = fmt.Sprintf("  - %s %s → %s (%s)", target, cur, latest, formatBytes(pi.Item.Bytes))
			} else {
				itemLine = fmt.Sprintf("  - %s (%s)", target, formatBytes(pi.Item.Bytes))
			}
			if pi.Blocked {
				itemLine += " [blocked: " + nonEmpty(pi.BlockReason, "blocked") + "]"
			}
			content.body = append(content.body, itemLine)
		}
	}
	if len(plan.Entries) == 0 {
		content.body = append(content.body, "  (no entries in plan)")
	}
	return content
}

// formatConfirmLines flattens the pinned header and scrollable body into the
// full confirmation text in display order.
func formatConfirmLines(plan *engine.Plan, trashFirst bool) []string {
	content := buildConfirmContent(plan, trashFirst)
	lines := make([]string, 0, len(content.summary)+len(content.warning)+len(content.body))
	lines = append(lines, content.summary...)
	lines = append(lines, content.warning...)
	lines = append(lines, content.body...)
	return lines
}

// selectAll resets selection according to the tab's safety rule: Cleanup only
// ever selects safe entries, and Upgrades only selects available upgrades.
func (t *mutationTab) selectAll() {
	if t.kind == registry.KindCleanup {
		targets := make(map[string]bool)
		for _, e := range t.entries {
			if e.Risk == registry.RiskSafe {
				targets[e.ID] = true
			}
		}
		t.selected = targets
		if len(targets) == 0 {
			t.setStatus("No safe entries to select", false)
		} else {
			t.setStatus(fmt.Sprintf("Selected %s (safe only)",
				plural(len(targets), "safe entry", "safe entries")), false)
		}
		return
	}
	if t.scanReport == nil {
		t.setStatus("Scan first (r) to find available upgrades", true)
		return
	}
	targets := make(map[string]bool)
	for _, e := range t.entries {
		es, ok := t.scanFor(e.ID)
		if ok && es.Status == engine.ScanStatusScanned && len(es.Items()) > 0 {
			targets[e.ID] = true
		}
	}
	t.selected = targets
	if len(targets) == 0 {
		t.setStatus("No available upgrades to select", false)
	} else {
		t.setStatus(fmt.Sprintf("Selected %s",
			plural(len(targets), "available upgrade", "available upgrades")), false)
	}
}

func (t *mutationTab) cycleCategory() {
	if len(t.categories) <= 1 {
		t.setStatus("Category filter: all", false)
		return
	}
	t.categoryIdx = (t.categoryIdx + 1) % len(t.categories)
	t.resetFilterPosition()
	t.setStatus("Category filter: "+t.currentCategory(), false)
}

func (t *mutationTab) beginPlan(dryRun bool) tea.Cmd {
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
		if dryRun {
			t.setStatus("Scan first (r) before planning", true)
		} else {
			t.setStatus("Scan first (r) before executing", true)
		}
		return nil
	}
	ids := t.selectedIDs()
	if len(ids) == 0 {
		t.setStatus("Select at least one entry (space / a)", true)
		return nil
	}
	t.planning = true
	if dryRun {
		t.setStatus("Building plan preview…", false)
	} else {
		t.setStatus("Building execution plan…", false)
	}
	return t.planCmd(dryRun, ids)
}

func (t *mutationTab) deleteSearchRune() {
	runes := []rune(t.searchQuery)
	if len(runes) == 0 {
		return
	}
	t.searchQuery = string(runes[:len(runes)-1])
	t.resetFilterPosition()
}

// keyInputText extracts the printable text of a key press while the search
// input owns the keyboard.
func keyInputText(msg tea.KeyPressMsg, key string) string {
	if key == "space" {
		return " "
	}
	if msg.Text != "" {
		var b strings.Builder
		for _, r := range msg.Text {
			if r >= 0x20 && r != 0x7f {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	if runes := []rune(key); len(runes) == 1 {
		r := runes[0]
		if r >= 0x20 && r != 0x7f {
			return key
		}
	}
	return ""
}

func (t *mutationTab) handleSearchKey(msg tea.KeyPressMsg) {
	key := msg.String()
	switch key {
	case "esc":
		t.searchActive = false
		t.searchQuery = ""
		t.resetFilterPosition()
		return
	case "enter":
		t.searchActive = false
		return
	case "backspace", "ctrl+h":
		t.deleteSearchRune()
		return
	case "ctrl+u":
		t.searchQuery = ""
		t.resetFilterPosition()
		return
	case "up":
		t.moveCursor(-1)
		return
	case "down":
		t.moveCursor(1)
		return
	case "pgup":
		t.moveCursor(-t.page())
		return
	case "pgdown":
		t.moveCursor(t.page())
		return
	case "home":
		t.cursor = 0
		t.clampCursor()
		t.ensureVisible()
		return
	case "end":
		t.cursor = len(t.visibleEntries()) - 1
		t.clampCursor()
		t.ensureVisible()
		return
	}
	if text := keyInputText(msg, key); text != "" {
		t.searchQuery += text
		t.resetFilterPosition()
	}
}

func (t *mutationTab) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	if t.searchActive {
		t.handleSearchKey(msg)
		return nil
	}
	switch msg.String() {
	case "up", "k":
		t.moveCursor(-1)
		return nil
	case "down", "j":
		t.moveCursor(1)
		return nil
	case "pgup", "ctrl+u":
		t.moveCursor(-t.page())
		return nil
	case "pgdown", "ctrl+d":
		t.moveCursor(t.page())
		return nil
	case "home":
		t.cursor = 0
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "end":
		t.cursor = len(t.visibleEntries()) - 1
		t.clampCursor()
		t.ensureVisible()
		return nil
	case "space":
		if e, ok := t.entryAtCursor(); ok {
			t.selected[e.ID] = !t.selected[e.ID]
		}
		return nil
	case "a":
		t.selectAll()
		return nil
	case "o":
		if t.kind == registry.KindCleanup {
			t.sortMode = (t.sortMode + 1) % 4
			labels := []string{"default", "size", "name", "risk"}
			t.setStatus("Sort order: "+labels[t.sortMode], false)
			t.resetFilterPosition()
		}
		return nil
	case "enter", "x":
		return t.beginPlan(false)
	case "d", "i":
		e, ok := t.entryAtCursor()
		if !ok {
			return nil
		}
		var scan *engine.EntryScan
		if es, found := t.scanFor(e.ID); found {
			scan = &es
		}
		return requestDetail(kindTitle(t.kind)+" entry: "+e.ID, formatEntryDetail(e, scan))
	case "c":
		t.cycleCategory()
		return nil
	case "/":
		t.searchActive = true
		return nil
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
		return t.beginPlan(true)
	case "esc":
		t.status = ""
		t.statusErr = false
		if t.searchQuery != "" {
			t.searchQuery = ""
			t.resetFilterPosition()
		}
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
	execCtx, done, ok := t.exec.start()
	if !ok {
		t.setStatus("shutting down — cannot start execution", true)
		return nil
	}
	t.executing = true
	t.execErr = nil
	t.lastReport = nil
	t.setStatus("Executing…", false)
	t.appendLog("Starting execution…")

	ch := make(chan tea.Msg, 64)
	t.logCh = ch
	eng, kind := t.opts.Engine, t.kind
	send := func(msg tea.Msg) {
		select {
		case ch <- msg:
		case <-execCtx.Done():
		}
	}
	go func() {
		defer done()
		defer close(ch)
		report, err := eng.Execute(execCtx, plan, engine.ExecuteRequest{
			DryRun:             false,
			ConfirmCaution:     true,
			ConfirmDestructive: true,
			OnProgress: func(ev engine.ProgressEvent) {
				send(progressMsg{kind: kind, event: ev})
			},
		})
		// Persist non-cancellation failures (for example an audit write or
		// flock release error) before done() unblocks Shutdown, in addition to
		// delivering the result to the UI.
		t.exec.recordError(executionShutdownError(err))
		send(executeDoneMsg{kind: kind, report: report, err: err})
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

func (t *mutationTab) filterBar() string {
	search := fmt.Sprintf("%q", t.searchQuery)
	if t.searchActive {
		search += "▌"
	}
	bar := fmt.Sprintf("filter: category=%s · search=%s · showing %d/%d",
		t.currentCategory(), search, len(t.visibleEntries()), len(t.entries))
	if t.searchActive {
		bar += " · typing (enter done · esc clear)"
	} else if t.searchQuery != "" {
		bar += " · / edit · esc clear"
	}
	return bar
}

const (
	mutationFixedWidth        = 2 + 4 + 1 + 11 + 1 + 22 + 1 + 6 + 1 + 9 + 1 + 12
	mutationUpgradeFixedWidth = 2 + 4 + 1 + 11 + 1 + 18 + 1 + 16 + 1 + 5 + 1 + 8 + 1 + 10
)

func mutationNameWidth(width int) int {
	w := width - mutationFixedWidth - 1
	if w < 8 {
		w = 8
	}
	return w
}

func mutationUpgradeNameWidth(width int) int {
	w := width - mutationUpgradeFixedWidth - 1
	if w < 8 {
		w = 8
	}
	return w
}

func (t *mutationTab) columnHeader(width int) string {
	if t.kind == registry.KindUpgrade {
		nameW := mutationUpgradeNameWidth(width)
		header := "  " + fit("SEL", 4) + " " + fit("RISK", 11) + " " + fit("ID", 18) + " " +
			fit("NAME", nameW) + " " + fit("VERSION", 16) + " " + fit("ITEMS", 5) + " " +
			fit("SIZE", 8) + " " + fit("SCAN", 10)
		return truncate(header, width)
	}
	nameW := mutationNameWidth(width)
	header := "  " + fit("SEL", 4) + " " + fit("RISK", 11) + " " + fit("ID", 22) + " " +
		fit("NAME", nameW) + " " + fit("ITEMS", 6) + " " + fit("SIZE", 9) + " " + fit("SCAN", 12)
	return truncate(header, width)
}

func scanCells(scan *engine.EntryScan) (items, size, status string) {
	items = "—"
	size = "—"
	status = "not scanned"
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
	return items, size, status
}

func formatMutationRow(e registry.Entry, selected bool, scan *engine.EntryScan, width int) string {
	sel := "[ ]"
	if selected {
		sel = "[x]"
	}
	items, size, status := scanCells(scan)
	nameW := mutationNameWidth(width)
	row := "  " + fit(sel, 4) + " " + fit(string(e.Risk), 11) + " " + fit(e.ID, 22) + " " +
		fit(e.Name, nameW) + " " + fit(items, 6) + " " + fit(size, 9) + " " + fit(status, 12)
	return truncate(row, width)
}

// upgradeVersionSummary renders the inline current → latest comparison shown
// on every Upgrade row.
func upgradeVersionSummary(scan *engine.EntryScan) string {
	if scan == nil || scan.Status != engine.ScanStatusScanned {
		return "—"
	}
	var parts []string
	for _, it := range scan.Items() {
		if it.CurrentVersion == "" && it.LatestVersion == "" {
			continue
		}
		cur := it.CurrentVersion
		if cur == "" {
			cur = "?"
		}
		latest := it.LatestVersion
		if latest == "" {
			latest = "?"
		}
		parts = append(parts, cur+" → "+latest)
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, ", ")
}

func formatUpgradeRow(e registry.Entry, selected bool, scan *engine.EntryScan, width int) string {
	sel := "[ ]"
	if selected {
		sel = "[x]"
	}
	items, size, status := scanCells(scan)
	nameW := mutationUpgradeNameWidth(width)
	version := upgradeVersionSummary(scan)
	row := "  " + fit(sel, 4) + " " + fit(string(e.Risk), 11) + " " + fit(e.ID, 18) + " " +
		fit(e.Name, nameW) + " " + fit(version, 16) + " " + fit(items, 5) + " " +
		fit(size, 8) + " " + fit(status, 10)
	return truncate(row, width)
}

func (t *mutationTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return
	}
	width := area.Dx()
	bottom := area.Min.Y + area.Dy()
	y := area.Min.Y

	drawLine(scr, area.Min.X, y, width, t.th.header.Render(truncate(t.summaryLine(), width)))
	y++
	if y < bottom {
		drawLine(scr, area.Min.X, y, width, t.th.muted.Render(truncate(t.filterBar(), width)))
		y++
	}
	if t.status != "" && y < bottom {
		style := t.th.muted
		if t.statusErr {
			style = t.th.danger
		}
		drawLine(scr, area.Min.X, y, width, style.Render(truncate(t.status, width)))
		y++
	}
	if y >= bottom {
		t.listRows = 0
		return
	}
	drawLine(scr, area.Min.X, y, width, t.th.muted.Render(truncate(t.columnHeader(width), width)))
	y++

	remaining := bottom - y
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

	visible := t.visibleEntries()
	if len(visible) == 0 {
		msg := "  No " + strings.ToLower(kindTitle(t.kind)) + " entries match the current filter."
		if len(t.entries) == 0 {
			msg = "  No " + strings.ToLower(kindTitle(t.kind)) + " entries in the resolved registry."
		}
		drawLine(scr, area.Min.X, y, width, t.th.muted.Render(truncate(msg, width)))
	} else {
		rows := t.displayRows()
		for i := 0; i < listRows; i++ {
			idx := t.scroll + i
			if idx >= len(rows) {
				break
			}
			r := rows[idx]
			if r.isHeader {
				drawLine(scr, area.Min.X, y+i, width, t.th.section.Render(truncate(r.header, width)))
				continue
			}
			var scan *engine.EntryScan
			if es, ok := t.scanFor(r.entry.ID); ok {
				scan = &es
			}
			var row string
			if t.kind == registry.KindUpgrade {
				row = formatUpgradeRow(r.entry, t.selected[r.entry.ID], scan, width)
			} else {
				row = formatMutationRow(r.entry, t.selected[r.entry.ID], scan, width)
			}
			style := t.th.body
			if t.selected[r.entry.ID] {
				style = t.th.selected
			}
			if r.entryIndex == t.cursor {
				style = t.th.cursor
			}
			drawLine(scr, area.Min.X, y+i, width, style.Render(padRight(row, width)))
		}
	}

	if logPanel >= 2 && logLines > 0 {
		logTop := y + listRows
		if logTop < bottom {
			title := "── Execution log (" + itoa(len(t.logs)) + " lines)"
			drawLine(scr, area.Min.X, logTop, width, t.th.muted.Render(truncate(title, width)))
			start := len(t.logs) - logLines
			if start < 0 {
				start = 0
			}
			shown := t.logs[start:]
			for i, line := range shown {
				if i >= logLines || logTop+1+i >= bottom {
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
}
