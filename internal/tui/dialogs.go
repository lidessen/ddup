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
// is returned only when the user confirms; canceling discards it. Confirmation
// is refused unless the complete plan body (including any destructive warning)
// fits visibly on screen.
type confirmDialog struct {
	title        string
	lines        []string
	confirmLabel string
	danger       bool
	action       tea.Cmd
	bounds       uv.Rectangle
	notice       string
}

const (
	confirmMinWidth  = 40
	confirmMinHeight = 5
)

type confirmLayout struct {
	width      int
	height     int
	innerWidth int
	needW      int
	needH      int
	fits       bool
}

var _ dialog = (*confirmDialog)(nil)

func (d *confirmDialog) Hints() string {
	return "y/enter confirm · n/esc cancel"
}

func (d *confirmDialog) label() string {
	if d.confirmLabel != "" {
		return d.confirmLabel
	}
	return "y/enter confirm · n/esc cancel"
}

// layout computes the box geometry needed to show every plan line and the
// confirm label without truncation. fits is true only when the whole dialog
// fits inside bounds, so Enter/y can never authorize a partially hidden plan.
func (d *confirmDialog) layout(bounds uv.Rectangle) confirmLayout {
	maxW := ansi.StringWidth(d.label())
	for _, line := range d.lines {
		if w := ansi.StringWidth(line); w > maxW {
			maxW = w
		}
	}
	needW := maxW + 4
	if needW < confirmMinWidth {
		needW = confirmMinWidth
	}
	needH := len(d.lines) + 4 // body + blank + label + border rows
	if needH < confirmMinHeight {
		needH = confirmMinHeight
	}
	layout := confirmLayout{needW: needW, needH: needH}
	if bounds.Dx() < confirmMinWidth || bounds.Dy() < needH || bounds.Dx() < needW {
		return layout
	}
	layout.width = needW
	layout.height = needH
	layout.innerWidth = needW - 2
	layout.fits = true
	return layout
}

func (d *confirmDialog) layoutNotice(layout confirmLayout) string {
	return fmt.Sprintf("Resize needed: too small (need %dx%d)", layout.needW, layout.needH)
}

func (d *confirmDialog) canConfirm() bool {
	return d.layout(d.bounds).fits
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
	}
	return false, nil
}

func (d *confirmDialog) Draw(scr uv.ScreenBuffer, bounds uv.Rectangle) {
	d.bounds = bounds
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return
	}
	layout := d.layout(bounds)
	if !layout.fits {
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

	border := styles.modalBorder
	titleStyle := styles.title
	confirmStyle := styles.success
	if d.danger {
		border = styles.modalDanger
		titleStyle = styles.danger
		confirmStyle = styles.danger
	}

	lines := make([]textLine, 0, len(d.lines)+2)
	for _, l := range d.lines {
		style := styles.body
		if strings.HasPrefix(l, "!! DESTRUCTIVE") {
			style = styles.danger
		}
		lines = append(lines, textLine{text: l, style: style})
	}
	lines = append(lines, textLine{text: "", style: styles.body})
	lines = append(lines, textLine{text: d.label(), style: confirmStyle})

	outer := centerRect(bounds, layout.width, layout.height)
	drawBox(scr, outer, d.title, lines, border, titleStyle, styles.body)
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
		lines = append(lines, textLine{text: l, style: styles.body})
	}
	lines = append(lines, textLine{text: footer, style: styles.muted})

	outer := centerRect(bounds, w, len(lines)+2)
	drawBox(scr, outer, d.title, lines, styles.modalBorder, styles.title, styles.body)
}
