package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// textLine is one styled body row passed to drawBox.
type textLine struct {
	text  string
	style lipgloss.Style
}

// drawStyled clears area and writes a styled string into it. Newlines are
// honored by uv.StyledString; callers usually pass a single line.
func drawStyled(scr uv.ScreenBuffer, area uv.Rectangle, styled string) {
	if area.Dx() <= 0 || area.Dy() <= 0 {
		return
	}
	uv.NewStyledString(styled).Draw(scr, area)
}

// drawLine draws one styled line in the given width, truncating through
// x/ansi so wide graphemes and ANSI sequences never overflow the cell area.
func drawLine(scr uv.ScreenBuffer, x, y, width int, styled string) {
	if width <= 0 {
		return
	}
	drawStyled(scr, uv.Rect(x, y, width, 1), truncate(styled, width))
}

// drawText renders plain text with style in the given width.
func drawText(scr uv.ScreenBuffer, x, y, width int, text string, style lipgloss.Style) {
	if width <= 0 {
		return
	}
	drawLine(scr, x, y, width, style.Render(truncate(text, width)))
}

// drawBox draws a rounded single-line border box with a title embedded in the
// top border. Every cell inside outer is overwritten so a box can be used as a
// modal overlay. lines are plain or pre-styled; each row is truncated to the
// interior width using x/ansi.
func drawBox(scr uv.ScreenBuffer, outer uv.Rectangle, title string, lines []textLine, border, titleStyle, bodyStyle lipgloss.Style) {
	w, h := outer.Dx(), outer.Dy()
	if w < 4 || h < 3 {
		return
	}
	innerW := w - 2

	// Top border with embedded title.
	top := "╭" + strings.Repeat("─", innerW) + "╮"
	drawLine(scr, outer.Min.X, outer.Min.Y, w, border.Render(top))
	if title != "" {
		label := " " + truncate(title, max(0, w-5)) + " "
		// Place the title over the top border starting after "╭─", clearing
		// only the cells the label occupies so the border dashes remain.
		lw := ansi.StringWidth(label)
		if maxW := w - 4; lw > maxW {
			lw = maxW
		}
		if lw > 0 {
			drawLine(scr, outer.Min.X+2, outer.Min.Y, lw, titleStyle.Render(truncate(label, lw)))
		}
	}

	// Body rows.
	for row := 0; row < h-2; row++ {
		y := outer.Min.Y + 1 + row
		drawLine(scr, outer.Min.X, y, 1, border.Render("│"))
		line := textLine{style: bodyStyle}
		if row < len(lines) {
			line = lines[row]
			if line.style.GetForeground() == nil && !line.style.GetBold() {
				line.style = bodyStyle
			}
		}
		content := fit(line.text, innerW)
		drawLine(scr, outer.Min.X+1, y, innerW, line.style.Render(content))
		drawLine(scr, outer.Min.X+w-1, y, 1, border.Render("│"))
	}

	// Bottom border.
	bottom := "╰" + strings.Repeat("─", innerW) + "╯"
	drawLine(scr, outer.Min.X, outer.Min.Y+h-1, w, border.Render(bottom))
}

// centerRect returns a width x height rectangle centered within bounds,
// clamped so it never exceeds bounds.
func centerRect(bounds uv.Rectangle, width, height int) uv.Rectangle {
	if width > bounds.Dx() {
		width = bounds.Dx()
	}
	if height > bounds.Dy() {
		height = bounds.Dy()
	}
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	x := bounds.Min.X + (bounds.Dx()-width)/2
	y := bounds.Min.Y + (bounds.Dy()-height)/2
	return uv.Rect(x, y, width, height)
}

// contentRect is the main pane area between the tab bar and the footer rows:
// header row 0, tab bar row 1, footer rows height-2 and height-1.
func contentRect(width, height int) (uv.Rectangle, bool) {
	if width < 4 || height < 6 {
		return uv.Rectangle{}, false
	}
	return uv.Rect(0, 2, width, height-4), true
}

// drawTabs renders the numbered tab bar with a subtle hairline fill to the right edge.
func drawTabs(scr uv.ScreenBuffer, width, y int, active int, titles []string, th theme) {
	if width <= 0 || y < 0 {
		return
	}
	var b strings.Builder
	used := 0
	for i, title := range titles {
		label := " " + itoa(i+1) + " " + title + " "
		if i == active {
			b.WriteString(th.tabActive.Render(label))
		} else {
			b.WriteString(th.tabInactive.Render(label))
		}
		b.WriteByte(' ')
		used += ansi.StringWidth(label) + 1
	}
	if rem := width - used; rem > 1 {
		b.WriteString(th.border.Render(strings.Repeat("─", rem)))
	}
	drawLine(scr, 0, y, width, b.String())
}

// drawDividerWithLabel draws a sleek full-width hairline divider with an
// optional right-aligned muted label embedded into the rule.
func drawDividerWithLabel(scr uv.ScreenBuffer, x, y, width int, label string, th theme) {
	if width <= 0 {
		return
	}
	if label == "" {
		drawLine(scr, x, y, width, th.border.Render(strings.Repeat("─", width)))
		return
	}
	trimmed := truncate(label, max(0, width-6))
	lw := ansi.StringWidth(trimmed)
	leftLen := width - lw - 4
	if leftLen < 1 {
		drawLine(scr, x, y, width, th.muted.Render(truncate(label, width)))
		return
	}
	line := th.border.Render(strings.Repeat("─", leftLen)) +
		" " + th.muted.Render(trimmed) + " " +
		th.border.Render("──")
	drawLine(scr, x, y, width, line)
}

// drawSectionRule draws a styled section heading with a trailing hairline rule.
func drawSectionRule(scr uv.ScreenBuffer, x, y, width int, title string, th theme) {
	if width <= 0 {
		return
	}
	tw := ansi.StringWidth(title)
	if tw+2 >= width {
		drawLine(scr, x, y, width, th.section.Render(truncate(title, width)))
		return
	}
	rule := strings.Repeat("─", width-tw-1)
	drawLine(scr, x, y, width, th.section.Render(title)+" "+th.border.Render(rule))
}

// renderKeyHints styles a " · "-separated key-hint bar so each key token is
// highlighted while its description stays muted, preserving exact plain text.
func renderKeyHints(hints string, th theme) string {
	if hints == "" {
		return ""
	}
	parts := strings.Split(hints, " · ")
	styled := make([]string, len(parts))
	for i, part := range parts {
		if idx := strings.IndexByte(part, ':'); idx > 0 {
			styled[i] = th.keyHint.Render(part[:idx]) + th.muted.Render(part[idx:])
		} else if idx := strings.IndexByte(part, ' '); idx > 0 {
			styled[i] = th.keyHint.Render(part[:idx]) + th.muted.Render(part[idx:])
		} else {
			styled[i] = th.muted.Render(part)
		}
	}
	return strings.Join(styled, th.muted.Render(" · "))
}

// itoa is a tiny integer formatter avoiding fmt allocations in hot draw paths.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
