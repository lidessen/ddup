package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/store"
)

const historyLimit = 200

var historyKindFilters = []string{"all", "cleanup", "upgrade"}

type historyLoadedMsg struct {
	records []store.AuditRecord
	err     error
}

// historyTab reads the append-only audit log from the shared store and opens
// a detail modal for the selected row.
type historyTab struct {
	opts Options
	ctx  context.Context
	th   theme

	records []store.AuditRecord
	loading bool
	err     error

	filterIdx int
	searchOn  bool
	searchStr string
	cursor    int
	scroll    int
	rows      int
}

var (
	_ component        = (*historyTab)(nil)
	_ textInputCapture = (*historyTab)(nil)
)

func newHistoryTab(ctx context.Context, opts Options) *historyTab {
	return &historyTab{opts: opts, ctx: ctx, th: styles}
}

func (t *historyTab) Init() tea.Cmd {
	if t.opts.Store == nil {
		return nil
	}
	t.loading = true
	return t.loadCmd()
}

func (t *historyTab) loadCmd() tea.Cmd {
	if t.opts.Store == nil {
		return nil
	}
	st, ctx := t.opts.Store, t.ctx
	return func() tea.Msg {
		records, err := st.QueryAudit(ctx, store.AuditFilter{Limit: historyLimit})
		return historyLoadedMsg{records: records, err: err}
	}
}

func (t *historyTab) CapturesTextInput() bool { return t.searchOn }

func (t *historyTab) KeyHints() string {
	return "↑↓ move · enter details · f filter · / search · r refresh"
}

func (t *historyTab) visible() []store.AuditRecord {
	kind := historyKindFilters[t.filterIdx]
	query := strings.ToLower(strings.TrimSpace(t.searchStr))
	if kind == "all" && query == "" {
		return t.records
	}
	out := make([]store.AuditRecord, 0, len(t.records))
	for _, r := range t.records {
		if kind != "all" && r.Kind != kind {
			continue
		}
		if query != "" {
			matched := false
			for _, field := range []string{r.EntryID, r.Kind, r.Action, r.Status, r.Target} {
				if field != "" && fuzzySubsequence(query, field) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (t *historyTab) clamp() {
	vis := t.visible()
	if len(vis) == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= len(vis) {
		t.cursor = len(vis) - 1
	}
	rows := t.rows
	if rows < 1 {
		rows = 10
	}
	if t.cursor < t.scroll {
		t.scroll = t.cursor
	}
	if t.cursor >= t.scroll+rows {
		t.scroll = t.cursor - rows + 1
	}
	maxScroll := len(vis) - rows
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

func (t *historyTab) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case historyLoadedMsg:
		t.loading = false
		t.err = msg.err
		t.records = msg.records
		t.clamp()
		return nil
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	if t.searchOn {
		ks := key.String()
		switch ks {
		case "esc":
			t.searchOn = false
			t.searchStr = ""
			t.cursor = 0
			t.scroll = 0
		case "enter":
			t.searchOn = false
		case "backspace", "ctrl+h":
			runes := []rune(t.searchStr)
			if len(runes) > 0 {
				t.searchStr = string(runes[:len(runes)-1])
				t.cursor = 0
				t.scroll = 0
			}
		case "ctrl+u":
			t.searchStr = ""
			t.cursor = 0
			t.scroll = 0
		default:
			if text := keyInputText(key, ks); text != "" {
				t.searchStr += text
				t.cursor = 0
				t.scroll = 0
			}
		}
		return nil
	}
	vis := t.visible()
	page := t.rows
	if page < 2 {
		page = 10
	} else {
		page--
	}
	switch key.String() {
	case "up", "k":
		t.cursor--
	case "down", "j":
		t.cursor++
	case "pgup", "ctrl+u":
		t.cursor -= page
	case "pgdown", "ctrl+d":
		t.cursor += page
	case "home":
		t.cursor = 0
	case "end":
		t.cursor = len(vis) - 1
	case "f":
		t.filterIdx = (t.filterIdx + 1) % len(historyKindFilters)
		t.cursor = 0
		t.scroll = 0
		return nil
	case "/":
		t.searchOn = true
		return nil
	case "esc":
		if t.searchStr != "" {
			t.searchStr = ""
			t.cursor = 0
			t.scroll = 0
		}
		return nil
	case "r":
		if t.opts.Store == nil {
			return nil
		}
		t.loading = true
		t.err = nil
		return t.loadCmd()
	case "enter", "d":
		if len(vis) == 0 || t.cursor < 0 || t.cursor >= len(vis) {
			return nil
		}
		rec := vis[t.cursor]
		return requestDetail("Audit record #"+itoa(int(rec.ID)), formatAuditRecordDetail(rec))
	}
	t.clamp()
	return nil
}

func historyEntryWidth(width int) int {
	if width >= 120 {
		return 28
	}
	return 20
}

func historyTargetWidth(width int) int {
	fixed := 2 + 14 + 1 + 8 + 1 + 7 + 1 + historyEntryWidth(width) + 1 + 9 + 1 + 8 + 1
	w := width - fixed
	if w < 8 {
		w = 8
	}
	return w
}

func formatHistoryRow(rec store.AuditRecord, width int) string {
	entryW := historyEntryWidth(width)
	targetW := historyTargetWidth(width)
	status := rec.Status
	if rec.DryRun {
		status = "D " + status
	}
	if rec.Error != "" {
		status = "! " + status
	}
	bytesStr := formatBytes(rec.BytesReclaimed)
	if rec.Kind == "upgrade" && rec.BytesReclaimed == 0 {
		bytesStr = "—"
	}
	row := "  " + fit(formatTimestamp(rec.CreatedAt), 14) + " " + fit(status, 8) + " " +
		fit(rec.Kind, 7) + " " + fit(rec.EntryID, entryW) + " " + fit(rec.Action, 9) + " " +
		padLeft(bytesStr, 8) + " " + fit(rec.Target, targetW)
	return truncate(row, width)
}

func renderHistoryRow(rec store.AuditRecord, width int, th theme) string {
	entryW := historyEntryWidth(width)
	targetW := historyTargetWidth(width)
	status := rec.Status
	if rec.DryRun {
		status = "D " + status
	}
	if rec.Error != "" {
		status = "! " + status
	}
	statusStyle := th.muted
	switch {
	case rec.Status == "failed" || rec.Status == "error" || rec.Error != "":
		statusStyle = th.danger
	case rec.DryRun:
		statusStyle = th.muted
	case rec.Status == "ok":
		statusStyle = th.success
	case rec.Status == "skipped":
		statusStyle = th.warning
	}
	bytesStr := formatBytes(rec.BytesReclaimed)
	if rec.Kind == "upgrade" && rec.BytesReclaimed == 0 {
		bytesStr = "—"
	}
	row := "  " + th.muted.Render(fit(formatTimestamp(rec.CreatedAt), 14)) + " " +
		statusStyle.Render(fit(status, 8)) + " " +
		th.muted.Render(fit(rec.Kind, 7)) + " " +
		fit(rec.EntryID, entryW) + " " +
		th.muted.Render(fit(rec.Action, 9)) + " " +
		padLeft(bytesStr, 8) + " " +
		fit(rec.Target, targetW)
	return truncate(row, width)
}

func (t *historyTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return
	}
	width := area.Dx()
	vis := t.visible()
	summary := "History — " + plural(len(t.records), "record", "records")
	if t.filterIdx != 0 {
		summary += " · filter: " + historyKindFilters[t.filterIdx] + " (" + itoa(len(vis)) + ")"
	}
	if t.searchOn {
		summary += fmt.Sprintf(" · search: %q▌", t.searchStr)
	} else if t.searchStr != "" {
		summary += fmt.Sprintf(" · search: %q (%d)", t.searchStr, len(vis))
	}
	switch {
	case t.opts.Store == nil:
		summary = "History — state store unavailable"
	case t.loading:
		summary += " · loading…"
	case t.err != nil:
		summary += " · error: " + t.err.Error()
	default:
		if t.opts.StorePath != "" && t.filterIdx == 0 && !t.searchOn && t.searchStr == "" {
			summary += " · store: " + t.opts.StorePath
		}
	}
	drawLine(scr, area.Min.X, area.Min.Y, width, t.th.header.Render(truncate(summary, width)))
	if area.Dy() < 2 {
		return
	}

	entryW := historyEntryWidth(width)
	targetW := historyTargetWidth(width)
	header := "  " + fit("TIME", 14) + " " + fit("STATUS", 8) + " " + fit("KIND", 7) + " " +
		fit("ENTRY", entryW) + " " + fit("ACTION", 9) + " " + padLeft("BYTES", 8) + " " + fit("TARGET", targetW)
	drawLine(scr, area.Min.X, area.Min.Y+1, width, t.th.colHeader.Render(truncate(header, width)))

	t.rows = area.Dy() - 2
	if t.rows < 1 {
		t.rows = 1
	}
	t.clamp()

	if len(vis) == 0 {
		if area.Dy() >= 3 {
			msg := "  No audit records yet."
			if t.opts.Store == nil {
				msg = "  State store is unavailable."
			} else if t.loading {
				msg = "  Loading audit history…"
			} else if len(t.records) > 0 {
				msg = "  No audit records match the current filter."
			}
			drawLine(scr, area.Min.X, area.Min.Y+2, width, t.th.muted.Render(truncate(msg, width)))
		}
		return
	}
	for i := 0; i < t.rows; i++ {
		idx := t.scroll + i
		if idx >= len(vis) {
			break
		}
		rec := vis[idx]
		if idx == t.cursor {
			row := formatHistoryRow(rec, width)
			if strings.HasPrefix(row, "  ") {
				row = "▸ " + row[2:]
			}
			drawLine(scr, area.Min.X, area.Min.Y+2+i, width, t.th.cursor.Render(padRight(row, width)))
			continue
		}
		drawLine(scr, area.Min.X, area.Min.Y+2+i, width, renderHistoryRow(rec, width, t.th))
	}
}
