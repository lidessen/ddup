package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func testScreen(width, height int) uv.ScreenBuffer {
	return uv.NewScreenBuffer(width, height)
}

func assertScreenFits(t *testing.T, scr uv.ScreenBuffer) {
	t.Helper()
	text := scr.String()
	lines := strings.Split(text, "\n")
	if len(lines) != scr.Bounds().Dy() {
		t.Fatalf("screen lines = %d, want %d", len(lines), scr.Bounds().Dy())
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > scr.Bounds().Dx() {
			t.Fatalf("line %d width %d exceeds %d: %q", i, w, scr.Bounds().Dx(), line)
		}
	}
}

func TestConfirmDialogUpdate(t *testing.T) {
	action := func() tea.Msg { return "confirmed-action" }
	newDialog := func() *confirmDialog {
		return &confirmDialog{
			title:        "Confirm?",
			lines:        []string{"Do it"},
			confirmLabel: "y confirm",
			action:       action,
		}
	}

	d := newDialog()
	if closed, cmd := d.Update("not a key"); closed || cmd != nil {
		t.Fatalf("non-key message: closed=%v cmd=%v", closed, cmd)
	}
	if closed, cmd := d.Update(keyPress("x")); closed || cmd != nil {
		t.Fatalf("unrelated key: closed=%v cmd=%v", closed, cmd)
	}
	for _, k := range []string{"y", "Y", "enter"} {
		d = newDialog()
		closed, cmd := d.Update(keyPress(k))
		if !closed {
			t.Fatalf("%s did not close confirm dialog", k)
		}
		if cmd == nil || cmd() != "confirmed-action" {
			t.Fatalf("%s did not return the action command", k)
		}
	}
	for _, k := range []string{"n", "N", "esc", "q"} {
		d = newDialog()
		closed, cmd := d.Update(keyPress(k))
		if !closed || cmd != nil {
			t.Fatalf("%s cancel: closed=%v cmd=%v", k, closed, cmd)
		}
	}
	if got := d.Hints(); !strings.Contains(got, "confirm") || !strings.Contains(got, "cancel") {
		t.Fatalf("confirm hints = %q", got)
	}
}

func TestConfirmDialogDraw(t *testing.T) {
	d := &confirmDialog{
		title:        "Execute cleanup plan?",
		lines:        []string{"Dry run: no · 1 entry executable", "[safe] cache — User Caches"},
		confirmLabel: "y/enter execute · n/esc cancel",
		danger:       true,
	}
	scr := testScreen(80, 24)
	d.Draw(scr, scr.Bounds())
	text := scr.String()
	for _, want := range []string{"Execute cleanup plan?", "Dry run: no", "[safe] cache", "y/enter execute", "╭", "╰"} {
		if !strings.Contains(text, want) {
			t.Errorf("confirm dialog draw missing %q:\n%s", want, text)
		}
	}
	assertScreenFits(t, scr)

	// Too many lines are clipped with an explicit hidden-lines note.
	many := &confirmDialog{title: "Big plan"}
	for i := 0; i < 40; i++ {
		many.lines = append(many.lines, "plan line "+itoa(i))
	}
	small := testScreen(40, 12)
	many.Draw(small, small.Bounds())
	text = small.String()
	if !strings.Contains(text, "more line(s) hidden") {
		t.Fatalf("clipped confirm dialog missing hidden-lines note:\n%s", text)
	}
	assertScreenFits(t, small)

	// Tiny bounds are a no-op rather than a panic.
	tiny := testScreen(20, 5)
	many.Draw(tiny, tiny.Bounds())
	assertScreenFits(t, tiny)
}

func TestDetailDialogScrollingAndDraw(t *testing.T) {
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "detail-line-" + itoa(i)
	}
	d := &detailDialog{title: "Entry details", lines: lines}

	scr := testScreen(80, 12)
	d.Draw(scr, scr.Bounds())
	text := scr.String()
	if !strings.Contains(text, "Entry details") || !strings.Contains(text, "detail-line-0") {
		t.Fatalf("detail dialog missing header/first line:\n%s", text)
	}
	if strings.Contains(text, "detail-line-29") {
		t.Fatalf("detail dialog should not show off-screen lines:\n%s", text)
	}
	if !strings.Contains(text, "lines 1-") || !strings.Contains(text, "of 30") {
		t.Fatalf("detail dialog missing scroll indicator:\n%s", text)
	}
	assertScreenFits(t, scr)

	// Non-key messages are ignored.
	if closed, cmd := d.Update("ignored"); closed || cmd != nil {
		t.Fatalf("non-key message: closed=%v cmd=%v", closed, cmd)
	}

	// PgDn moves the window and the next draw reflects it.
	if closed, cmd := d.Update(keyPress("pgdown")); closed || cmd != nil {
		t.Fatalf("pgdown closed=%v cmd=%v", closed, cmd)
	}
	if d.scroll == 0 {
		t.Fatal("pgdown did not scroll")
	}
	d.Draw(scr, scr.Bounds())
	text = scr.String()
	if strings.Contains(text, "detail-line-0") {
		t.Fatalf("pgdown did not advance the visible lines:\n%s", text)
	}
	if !strings.Contains(text, "detail-line-10") && !strings.Contains(text, "detail-line-8") {
		t.Fatalf("pgdown view missing later lines:\n%s", text)
	}

	// End clamps to the last page; Home returns to the top.
	d.Update(keyPress("end"))
	d.Draw(scr, scr.Bounds())
	text = scr.String()
	if !strings.Contains(text, "detail-line-29") {
		t.Fatalf("end did not show the last line:\n%s", text)
	}
	if !strings.Contains(text, "lines 24-30 of 30") {
		t.Fatalf("end scroll indicator wrong:\n%s", text)
	}
	d.Update(keyPress("up"))
	d.Update(keyPress("down"))
	d.Update(keyPress("down"))
	if d.scroll < 0 {
		t.Fatal("scroll went negative")
	}
	d.Update(keyPress("home"))
	d.Draw(scr, scr.Bounds())
	if !strings.Contains(scr.String(), "detail-line-0") {
		t.Fatalf("home did not return to the top:\n%s", scr.String())
	}

	// Esc/enter/q close the dialog.
	for _, k := range []string{"esc", "enter", "q"} {
		dd := &detailDialog{title: "x", lines: lines}
		closed, cmd := dd.Update(keyPress(k))
		if !closed || cmd != nil {
			t.Fatalf("%s close: closed=%v cmd=%v", k, closed, cmd)
		}
	}
	if got := d.Hints(); !strings.Contains(got, "esc close") {
		t.Fatalf("detail hints = %q", got)
	}
}

func TestDetailDialogLongLinesTruncateAndEmptyState(t *testing.T) {
	long := strings.Repeat("x", 300)
	d := &detailDialog{title: "Long", lines: []string{long}}
	scr := testScreen(80, 10)
	d.Draw(scr, scr.Bounds())
	text := scr.String()
	if strings.Contains(text, strings.Repeat("x", 75)) {
		t.Fatalf("long detail line was not truncated:\n%s", text)
	}
	if !strings.Contains(text, "…") {
		t.Fatalf("truncated detail line missing ellipsis:\n%s", text)
	}
	assertScreenFits(t, scr)

	empty := &detailDialog{title: "Empty"}
	empty.Draw(scr, scr.Bounds())
	if !strings.Contains(scr.String(), "(no details)") {
		t.Fatalf("empty detail dialog missing placeholder:\n%s", scr.String())
	}

	// Tiny bounds never panic.
	tiny := testScreen(10, 4)
	empty.Draw(tiny, tiny.Bounds())
	assertScreenFits(t, tiny)
}

func TestDrawBoxBoundsAndFormatting(t *testing.T) {
	scr := testScreen(50, 12)
	lines := []textLine{
		{text: "first line", style: styles.body},
		{text: strings.Repeat("y", 200)},
		{text: "third line", style: styles.muted},
	}
	outer := centerRect(scr.Bounds(), 40, 7)
	drawBox(scr, outer, "A very long modal title that must be truncated", lines, styles.modalBorder, styles.title, styles.body)
	text := scr.String()
	for _, want := range []string{"first line", "third line", "…"} {
		if !strings.Contains(text, want) {
			t.Errorf("drawBox missing %q:\n%s", want, text)
		}
	}
	assertScreenFits(t, scr)

	// Degenerate rectangles are ignored.
	drawBox(scr, uv.Rect(0, 0, 2, 2), "t", lines, styles.modalBorder, styles.title, styles.body)
	drawBox(scr, uv.Rect(-5, -5, 10, 10), "t", lines, styles.modalBorder, styles.title, styles.body)
	assertScreenFits(t, scr)

	if got := centerRect(uv.Rect(0, 0, 80, 24), 20, 10); got != uv.Rect(30, 7, 20, 10) {
		t.Fatalf("centerRect = %v", got)
	}
	if got := centerRect(uv.Rect(0, 0, 10, 5), 20, 10); got != uv.Rect(0, 0, 10, 5) {
		t.Fatalf("centerRect clamp = %v", got)
	}
	if _, ok := contentRect(10, 5); ok {
		t.Fatal("contentRect should be unavailable on tiny screens")
	}
	if area, ok := contentRect(80, 24); !ok || area != uv.Rect(0, 2, 80, 20) {
		t.Fatalf("contentRect = %v, %v", area, ok)
	}
}
