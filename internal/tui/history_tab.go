package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/store"
)

const historyLimit = 200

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

	cursor int
	scroll int
	rows   int
}

var _ component = (*historyTab)(nil)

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

func (t *historyTab) KeyHints() string {
	return "↑↓ move · enter details · r refresh · tab/1-5 switch · q quit"
}

func (t *historyTab) clamp() {
	if len(t.records) == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= len(t.records) {
		t.cursor = len(t.records) - 1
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
	maxScroll := len(t.records) - rows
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
		t.cursor = len(t.records) - 1
	case "r":
		if t.opts.Store == nil {
			return nil
		}
		t.loading = true
		t.err = nil
		return t.loadCmd()
	case "enter", "d":
		if len(t.records) == 0 || t.cursor < 0 || t.cursor >= len(t.records) {
			return nil
		}
		rec := t.records[t.cursor]
		return requestDetail("Audit record #"+itoa(int(rec.ID)), formatAuditRecordDetail(rec))
	}
	t.clamp()
	return nil
}

func historyTargetWidth(width int) int {
	fixed := 2 + 14 + 1 + 8 + 1 + 7 + 1 + 20 + 1 + 9 + 1 + 8 + 1
	w := width - fixed
	if w < 8 {
		w = 8
	}
	return w
}

func formatHistoryRow(rec store.AuditRecord, width int) string {
	targetW := historyTargetWidth(width)
	status := rec.Status
	if rec.DryRun {
		status = "D " + status
	}
	if rec.Error != "" {
		status = "! " + status
	}
	row := "  " + fit(formatTimestamp(rec.CreatedAt), 14) + " " + fit(status, 8) + " " +
		fit(rec.Kind, 7) + " " + fit(rec.EntryID, 20) + " " + fit(rec.Action, 9) + " " +
		fit(formatBytes(rec.BytesReclaimed), 8) + " " + fit(rec.Target, targetW)
	return truncate(row, width)
}

func (t *historyTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return
	}
	width := area.Dx()
	summary := "History — " + plural(len(t.records), "record", "records")
	switch {
	case t.opts.Store == nil:
		summary = "History — state store unavailable"
	case t.loading:
		summary += " · loading…"
	case t.err != nil:
		summary += " · error: " + t.err.Error()
	default:
		if t.opts.StorePath != "" {
			summary += " · store: " + t.opts.StorePath
		}
	}
	drawLine(scr, area.Min.X, area.Min.Y, width, t.th.header.Render(truncate(summary, width)))
	if area.Dy() < 2 {
		return
	}

	targetW := historyTargetWidth(width)
	header := "  " + fit("TIME", 14) + " " + fit("STATUS", 8) + " " + fit("KIND", 7) + " " +
		fit("ENTRY", 20) + " " + fit("ACTION", 9) + " " + fit("BYTES", 8) + " " + fit("TARGET", targetW)
	drawLine(scr, area.Min.X, area.Min.Y+1, width, t.th.muted.Render(truncate(header, width)))

	t.rows = area.Dy() - 2
	if t.rows < 1 {
		t.rows = 1
	}
	t.clamp()

	if len(t.records) == 0 {
		if area.Dy() >= 3 {
			msg := "  No audit records yet."
			if t.opts.Store == nil {
				msg = "  State store is unavailable."
			} else if t.loading {
				msg = "  Loading audit history…"
			}
			drawLine(scr, area.Min.X, area.Min.Y+2, width, t.th.muted.Render(truncate(msg, width)))
		}
		return
	}
	for i := 0; i < t.rows; i++ {
		idx := t.scroll + i
		if idx >= len(t.records) {
			break
		}
		rec := t.records[idx]
		row := formatHistoryRow(rec, width)
		style := t.th.body
		if idx == t.cursor {
			style = t.th.cursor
		} else if rec.Status == "failed" || rec.Status == "error" || rec.Error != "" {
			style = t.th.danger
		} else if rec.DryRun {
			style = t.th.muted
		}
		drawLine(scr, area.Min.X, area.Min.Y+2+i, width, style.Render(padRight(row, width)))
	}
}
