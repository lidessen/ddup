package tui

import (
	"fmt"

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
// is returned only when the user confirms; canceling discards it.
type confirmDialog struct {
	title        string
	lines        []string
	confirmLabel string
	danger       bool
	action       tea.Cmd
}

var _ dialog = (*confirmDialog)(nil)

func (d *confirmDialog) Hints() string {
	return "y/enter confirm · n/esc cancel"
}

func (d *confirmDialog) Update(msg tea.Msg) (bool, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false, nil
	}
	switch key.String() {
	case "y", "Y", "enter":
		return true, d.action
	case "n", "N", "esc", "q":
		return true, nil
	}
	return false, nil
}

func (d *confirmDialog) Draw(scr uv.ScreenBuffer, bounds uv.Rectangle) {
	available := bounds.Dy() - 2
	if bounds.Dx() < 24 || available < 4 {
		return
	}

	maxBody := available - 4
	body := d.lines
	if maxBody <= 0 {
		body = nil
	} else if len(body) > maxBody {
		if maxBody == 1 {
			body = []string{fmt.Sprintf("… %s lines hidden — preview the plan first", itoa(len(d.lines)))}
		} else {
			kept := append([]string(nil), body[:maxBody-1]...)
			kept = append(kept, fmt.Sprintf("… %s more line(s) hidden", itoa(len(d.lines)-(maxBody-1))))
			body = kept
		}
	}

	maxW := ansi.StringWidth(d.confirmLabel)
	for _, line := range body {
		if w := ansi.StringWidth(line); w > maxW {
			maxW = w
		}
	}
	w := maxW + 4
	if w < 40 {
		w = 40
	}
	if w > 84 {
		w = 84
	}
	if maxW := bounds.Dx() - 4; w > maxW {
		w = maxW
	}
	if w < 20 {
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

	lines := make([]textLine, 0, len(body)+2)
	for _, l := range body {
		lines = append(lines, textLine{text: l, style: styles.body})
	}
	lines = append(lines, textLine{text: "", style: styles.body})
	label := d.confirmLabel
	if label == "" {
		label = "y/enter confirm · n/esc cancel"
	}
	lines = append(lines, textLine{text: label, style: confirmStyle})

	outer := centerRect(bounds, w, len(lines)+2)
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
