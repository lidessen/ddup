package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// dialog is a modal overlay owned by the root Model. While a dialog is open it
// receives key presses before the active tab.
type dialog interface {
	// Update handles a message and reports whether the dialog should close.
	// The returned command (if any) runs only when the dialog closes, e.g. the
	// confirmed action of a confirm dialog.
	Update(msg tea.Msg) (closed bool, cmd tea.Cmd)
	Draw(scr uv.ScreenBuffer, bounds uv.Rectangle)
	Hints() string
}

// confirmDialog asks the user to confirm a mutating action. The action command
// is returned only when the user confirms; canceling discards it. The pinned
// summary (plus any destructive warning) and the confirm label always stay
// visible above a scrollable entry/target body, so confirmation is refused
// only when the terminal cannot show that pinned header and its controls.
type confirmDialog struct {
	title        string
	summary      []string
	warning      []string
	lines        []string
	confirmLabel string
	danger       bool
	action       tea.Cmd
	bounds       uv.Rectangle
	notice       string

	scroll  int
	visible int
}

const (
	confirmMinWidth  = 40
	confirmMinHeight = 5
)

type confirmLayout struct {
	width      int
	height     int
	innerWidth int
	bodyRows   int
	pinnedRows int
	scrollable bool
	needW      int
	needH      int
	fits       bool
}

var _ dialog = (*confirmDialog)(nil)

func (d *confirmDialog) Hints() string {
	return "↑↓ scroll · y/enter confirm · n/esc cancel"
}

func (d *confirmDialog) label() string {
	if d.confirmLabel != "" {
		return d.confirmLabel
	}
	return "y/enter confirm · n/esc cancel"
}

func (d *confirmDialog) pinnedLines() []string {
	lines := make([]string, 0, len(d.summary)+len(d.warning))
	lines = append(lines, d.summary...)
	lines = append(lines, d.warning...)
	return lines
}

// wrapLine word-wraps a plain modal line into display rows no wider than
// width, hard-splitting tokens that are themselves wider than a row.
func wrapLine(line string, width int) []string {
	if width <= 0 || ansi.StringWidth(line) <= width {
		return []string{line}
	}
	words := strings.Fields(line)
	if len(words) == 0 {
		return []string{""}
	}
	var rows []string
	cur := ""
	curW := 0
	flush := func() {
		if cur != "" {
			rows = append(rows, cur)
			cur = ""
			curW = 0
		}
	}
	for _, word := range words {
		if cur != "" {
			ww := ansi.StringWidth(word)
			if curW+1+ww <= width {
				cur += " " + word
				curW += 1 + ww
				continue
			}
			flush()
		}
		for ansi.StringWidth(word) > width {
			part, rest := splitByWidth(word, width)
			if part == "" {
				break
			}
			rows = append(rows, part)
			word = rest
		}
		cur = word
		curW = ansi.StringWidth(word)
	}
	flush()
	if len(rows) == 0 {
		rows = []string{""}
	}
	return rows
}

func splitByWidth(s string, width int) (prefix, rest string) {
	if width <= 0 {
		return "", s
	}
	var b strings.Builder
	w := 0
	for i, r := range s {
		rw := ansi.StringWidth(string(r))
		if w+rw > width {
			return b.String(), s[i:]
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String(), ""
}

func wrapLines(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, wrapLine(line, width)...)
	}
	return out
}

// wrapBodyLines hard-wraps scrollable body lines to width, preserving every
// character (including indentation and long paths without spaces) so no
// target path or filename is ever clipped away.
func wrapBodyLines(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if width <= 0 || ansi.StringWidth(line) <= width {
			out = append(out, line)
			continue
		}
		out = append(out, strings.Split(ansi.Hardwrap(line, width, true), "\n")...)
	}
	return out
}

// confirmNeedHeight returns the smallest modal height that renders the pinned
// summary/warning, the confirm controls, and (when present) at least one body
// row with a scroll indicator if the body is clipped.
func confirmNeedHeight(pinnedRows, bodyRows int) int {
	h := 2 + pinnedRows + 1 // border + pinned rows + confirm label
	switch {
	case bodyRows == 1:
		h++ // one body row fits without a scroll indicator
	case bodyRows > 1:
		h += 2 // one body row plus the scroll indicator row
	}
	if h < confirmMinHeight {
		h = confirmMinHeight
	}
	return h
}

// layout computes the modal geometry. The pinned summary/warning wraps to the
// modal width, while the body scrolls inside whatever height remains. fits is
// true only when the pinned summary, destructive warning, confirm controls,
// and (when the plan has details) at least one body row fit inside bounds.
func (d *confirmDialog) layout(bounds uv.Rectangle) confirmLayout {
	labelW := ansi.StringWidth(d.label())
	minW := confirmMinWidth
	if labelW+4 > minW {
		minW = labelW + 4
	}
	pinnedRaw := d.pinnedLines()
	widest := 0
	for _, line := range pinnedRaw {
		if w := ansi.StringWidth(line); w > widest {
			widest = w
		}
	}
	preferredW := minW
	if widest+4 > preferredW {
		preferredW = widest + 4
	}

	modalW := preferredW
	if modalW > bounds.Dx() {
		modalW = bounds.Dx()
	}
	if modalW < minW {
		modalW = minW
	}
	innerW := modalW - 2
	if innerW < 1 {
		innerW = 1
	}
	pinnedRows := len(wrapLines(pinnedRaw, innerW))
	bodyRows := len(wrapBodyLines(d.lines, innerW))

	needH := confirmNeedHeight(pinnedRows, bodyRows)
	layout := confirmLayout{
		width:      modalW,
		innerWidth: innerW,
		pinnedRows: pinnedRows,
		needW:      minW,
		needH:      needH,
	}
	if bounds.Dx() < minW || bounds.Dy() < needH {
		return layout
	}

	if bodyRows == 0 {
		layout.height = 2 + pinnedRows + 1
		if layout.height < confirmMinHeight {
			layout.height = confirmMinHeight
		}
		layout.fits = true
		return layout
	}
	fullH := 2 + pinnedRows + bodyRows + 1
	if bounds.Dy() >= fullH {
		layout.height = fullH
		layout.bodyRows = bodyRows
		layout.fits = true
		return layout
	}
	layout.scrollable = true
	layout.height = bounds.Dy()
	layout.bodyRows = bounds.Dy() - 2 - pinnedRows - 1 - 1
	layout.fits = layout.bodyRows >= 1
	return layout
}

func (d *confirmDialog) layoutNotice(layout confirmLayout) string {
	return fmt.Sprintf("Resize needed: too small (need %dx%d)", layout.needW, layout.needH)
}

func (d *confirmDialog) canConfirm() bool {
	return d.layout(d.bounds).fits
}

func (d *confirmDialog) page() int {
	if d.visible > 1 {
		return d.visible
	}
	if l := d.layout(d.bounds); l.bodyRows > 1 {
		return l.bodyRows
	}
	return 10
}

func (d *confirmDialog) clampScroll() {
	if d.scroll < 0 {
		d.scroll = 0
	}
	visible := d.visible
	if visible < 1 {
		visible = d.layout(d.bounds).bodyRows
	}
	if visible < 1 {
		visible = 1
	}
	total := len(wrapBodyLines(d.lines, d.layout(d.bounds).innerWidth))
	maxScroll := total - visible
	if maxScroll < 0 {
		maxScroll = 0
	}
	if d.scroll > maxScroll {
		d.scroll = maxScroll
	}
}

func (d *confirmDialog) Update(msg tea.Msg) (bool, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false, nil
	}
	switch key.String() {
	case "y", "Y", "enter":
		layout := d.layout(d.bounds)
		if !layout.fits {
			d.notice = d.layoutNotice(layout)
			return false, nil
		}
		d.notice = ""
		return true, d.action
	case "n", "N", "esc", "q":
		return true, nil
	case "up", "k":
		d.scroll--
	case "down", "j":
		d.scroll++
	case "pgup", "ctrl+u":
		d.scroll -= d.page()
	case "pgdown", "ctrl+d", "space":
		d.scroll += d.page()
	case "home", "g":
		d.scroll = 0
	case "end", "G":
		d.scroll = len(wrapBodyLines(d.lines, d.layout(d.bounds).innerWidth))
	}
	d.clampScroll()
	return false, nil
}

func (d *confirmDialog) Draw(scr uv.ScreenBuffer, bounds uv.Rectangle) {
	d.bounds = bounds
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return
	}
	layout := d.layout(bounds)
	if !layout.fits {
		d.visible = 0
		msg := d.layoutNotice(layout)
		boxW := ansi.StringWidth(msg) + 4
		if boxW < 20 {
			boxW = 20
		}
		if maxW := bounds.Dx() - 2; boxW > maxW {
			boxW = maxW
		}
		if boxW < 12 || bounds.Dy() < 3 {
			drawLine(scr, bounds.Min.X, bounds.Min.Y, bounds.Dx(), styles.danger.Render(truncate(msg, bounds.Dx())))
			return
		}
		outer := centerRect(bounds, boxW, 3)
		drawBox(scr, outer, "Resize needed", []textLine{{text: msg, style: styles.danger}},
			styles.modalDanger, styles.danger, styles.danger)
		return
	}
	d.visible = layout.bodyRows
	d.clampScroll()

	border := styles.modalBorder
	titleStyle := styles.title
	confirmStyle := styles.success
	if d.danger {
		border = styles.modalDanger
		titleStyle = styles.danger
		confirmStyle = styles.danger
	}

	innerW := layout.innerWidth
	rows := make([]textLine, 0, layout.height-2)
	for _, l := range wrapLines(d.summary, innerW) {
		rows = append(rows, textLine{text: l, style: styles.body})
	}
	for _, l := range wrapLines(d.warning, innerW) {
		rows = append(rows, textLine{text: l, style: styles.danger})
	}
	if len(d.lines) > 0 {
		body := wrapBodyLines(d.lines, innerW)
		start := d.scroll
		if start > len(body) {
			start = len(body)
		}
		end := start + layout.bodyRows
		if end > len(body) {
			end = len(body)
		}
		for _, l := range body[start:end] {
			rows = append(rows, textLine{text: l, style: styles.body})
		}
		if layout.scrollable {
			indicator := fmt.Sprintf("lines %d-%d of %d · ↑↓ scroll", start+1, end, len(body))
			rows = append(rows, textLine{text: indicator, style: styles.muted})
		}
	}
	rows = append(rows, textLine{text: d.label(), style: confirmStyle})

	outer := centerRect(bounds, layout.width, layout.height)
	drawBox(scr, outer, d.title, rows, border, titleStyle, styles.body)
}

// detailDialog shows a scrollable read-only detail view.
type detailDialog struct {
	title   string
	lines   []string
	scroll  int
	visible int
}

var _ dialog = (*detailDialog)(nil)

func (d *detailDialog) Hints() string {
	return "esc close · ↑↓ scroll"
}

func (d *detailDialog) Update(msg tea.Msg) (bool, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false, nil
	}
	page := d.visible
	if page < 1 {
		page = 10
	}
	switch key.String() {
	case "esc", "enter", "q":
		return true, nil
	case "up", "k":
		d.scroll--
	case "down", "j":
		d.scroll++
	case "pgup", "ctrl+u":
		d.scroll -= page
	case "pgdown", "ctrl+d", "space":
		d.scroll += page
	case "home", "g":
		d.scroll = 0
	case "end", "G":
		d.scroll = len(d.lines)
	}
	d.clampScroll()
	return false, nil
}

func (d *detailDialog) clampScroll() {
	if d.scroll < 0 {
		d.scroll = 0
	}
	maxScroll := len(d.lines) - d.visible
	if maxScroll < 0 {
		maxScroll = 0
	}
	if d.scroll > maxScroll {
		d.scroll = maxScroll
	}
}

func (d *detailDialog) Draw(scr uv.ScreenBuffer, bounds uv.Rectangle) {
	if bounds.Dx() < 24 || bounds.Dy() < 6 {
		return
	}
	w := bounds.Dx() - 8
	if w < 44 {
		w = bounds.Dx() - 2
	}
	if w > 96 {
		w = 96
	}
	if w < 20 {
		return
	}

	maxH := bounds.Dy() - 2
	visible := maxH - 3 // interior rows minus the footer row
	if visible < 1 {
		visible = 1
	}
	d.visible = visible
	d.clampScroll()

	shown := d.lines
	if len(shown) == 0 {
		shown = []string{"(no details)"}
	}
	end := d.scroll + visible
	if end > len(shown) {
		end = len(shown)
	}
	if d.scroll > len(shown) {
		d.scroll = len(shown)
	}
	page := shown[d.scroll:end]

	footer := "esc close · ↑↓ scroll"
	if len(shown) > visible {
		footer += fmt.Sprintf(" · lines %d-%d of %d", d.scroll+1, d.scroll+len(page), len(shown))
	}

	lines := make([]textLine, 0, len(page)+1)
	for _, l := range page {
		st := styles.body
		trimmed := strings.TrimSpace(l)
		switch {
		case trimmed == "SCAN" || trimmed == "Description:" || trimmed == "Notes:" || trimmed == "Metadata:" ||
			strings.HasPrefix(trimmed, "Associated Files") ||
			strings.HasPrefix(trimmed, "Developer / System Hotspots") ||
			strings.HasPrefix(trimmed, "Largest Files"):
			st = styles.section
		case strings.HasPrefix(trimmed, "! [error]") || strings.HasPrefix(trimmed, "Error:") || strings.Contains(trimmed, "BLOCKED:"):
			st = styles.danger
		case strings.HasPrefix(trimmed, "! [warn]") || strings.HasPrefix(trimmed, "! [degraded]"):
			st = styles.warning
		case strings.HasPrefix(trimmed, "! [info]") || strings.HasPrefix(trimmed, "(no "):
			st = styles.muted
		}
		lines = append(lines, textLine{text: l, style: st})
	}
	lines = append(lines, textLine{text: footer, style: styles.muted})

	outer := centerRect(bounds, w, len(lines)+2)
	drawBox(scr, outer, d.title, lines, styles.modalBorder, styles.title, styles.body)
}
