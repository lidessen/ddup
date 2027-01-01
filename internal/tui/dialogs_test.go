package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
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
			bounds:       uv.Rect(0, 0, 100, 30),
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
		summary:      []string{"Dry run: no · 1 entry executable"},
		lines:        []string{"[safe] cache — User Caches"},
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

	// A long body scrolls inside the modal with a visible scroll indicator
	// instead of hiding the pinned summary or blocking approval.
	action := func() tea.Msg { return "big-confirm" }
	many := &confirmDialog{
		title:        "Big plan",
		summary:      []string{"Big plan summary"},
		confirmLabel: "y confirm",
		action:       action,
	}
	for i := 0; i < 40; i++ {
		many.lines = append(many.lines, "plan line "+itoa(i))
	}
	small := testScreen(40, 12)
	many.Draw(small, small.Bounds())
	text = small.String()
	if strings.Contains(text, "Resize needed") {
		t.Fatalf("scrollable confirm dialog unexpectedly blocked:\n%s", text)
	}
	for _, want := range []string{"Big plan summary", "plan line 0", "lines 1-", "of 40", "y confirm"} {
		if !strings.Contains(text, want) {
			t.Errorf("scrollable confirm dialog missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "plan line 39") {
		t.Fatalf("scrollable confirm dialog showed off-screen line:\n%s", text)
	}
	assertScreenFits(t, small)
	if closed, cmd := many.Update(keyPress("y")); !closed || cmd == nil || cmd() != "big-confirm" {
		t.Fatalf("y on scrollable dialog: closed=%v cmd=%v", closed, cmd)
	}

	// A terminal too small to show the pinned summary, destructive warning,
	// and controls refuses confirmation instead of clipping them.
	tiny := &confirmDialog{
		title: "Tiny",
		summary: []string{
			"Dry run: no · 1 entry executable · 22 items selected · estimated 6.0 KB reclaimable",
			"Deletion mode: Trash-first (trash) — deletions move to Trash",
		},
		warning: []string{"!! DESTRUCTIVE WARNING: 1 destructive entry included — data may be permanently lost !!"},
		lines:   []string{"[destructive] big — Dangerous Cleanup · 22 items selected · 6.0 KB"},
		danger:  true,
	}
	tight := testScreen(40, 6)
	tiny.Draw(tight, tight.Bounds())
	text = tight.String()
	if !strings.Contains(text, "Resize needed") || !strings.Contains(text, "too small") {
		t.Fatalf("too-small confirm dialog missing resize-needed message:\n%s", text)
	}
	if closed, cmd := tiny.Update(keyPress("y")); closed || cmd != nil {
		t.Fatalf("y on too-small dialog: closed=%v cmd=%v", closed, cmd)
	}
	if tiny.notice == "" || !strings.Contains(tiny.notice, "Resize") {
		t.Fatalf("rejected confirmation did not record resize notice: %q", tiny.notice)
	}
	assertScreenFits(t, tight)

	// Degenerate bounds are a no-op rather than a panic.
	degenerate := testScreen(20, 5)
	many.Draw(degenerate, degenerate.Bounds())
	assertScreenFits(t, degenerate)
}

func TestConfirmDialogRejectsUntilFullBodyAndWarningVisible(t *testing.T) {
	action := func() tea.Msg { return "execute-destructive" }
	d := &confirmDialog{
		title: "Execute cleanup plan?",
		summary: []string{
			"Dry run: no · 1 entry executable · 2 items selected · estimated 6.0 KB reclaimable",
			"Deletion mode: Trash-first (trash) — deletions move to Trash",
		},
		warning: []string{
			"!! DESTRUCTIVE WARNING: 1 destructive entry included — data may be permanently lost !!",
		},
		lines: []string{
			"[destructive] big — Dangerous Cleanup · 2 items selected · 6.0 KB · allowed · deletion: trash",
			"  - /tmp/a (2.0 KB)",
			"  - /tmp/b (4.0 KB)",
		},
		confirmLabel: "y/enter execute · n/esc cancel",
		danger:       true,
		action:       action,
	}

	// Too narrow to show the pinned summary, warning, and controls.
	narrow := testScreen(34, 20)
	d.Draw(narrow, narrow.Bounds())
	if text := narrow.String(); !strings.Contains(text, "Resize needed") || !strings.Contains(text, "too small") {
		t.Fatalf("narrow dialog missing resize message:\n%s", text)
	}
	if closed, cmd := d.Update(keyPress("y")); closed || cmd != nil {
		t.Fatalf("y on narrow dialog: closed=%v cmd=%v", closed, cmd)
	}
	if closed, cmd := d.Update(keyPress("enter")); closed || cmd != nil {
		t.Fatalf("enter on narrow dialog: closed=%v cmd=%v", closed, cmd)
	}

	// Wide enough but too short for the pinned header, warning, controls, and
	// one scrollable body row.
	short := testScreen(120, 7)
	d.Draw(short, short.Bounds())
	if text := short.String(); !strings.Contains(text, "Resize needed") {
		t.Fatalf("short dialog missing resize message:\n%s", text)
	}
	if closed, cmd := d.Update(keyPress("enter")); closed || cmd != nil {
		t.Fatalf("enter on short dialog: closed=%v cmd=%v", closed, cmd)
	}

	// One row taller shows the complete pinned header/warning/controls and a
	// scrollable body, so confirmation is allowed.
	compact := testScreen(120, 8)
	d.Draw(compact, compact.Bounds())
	text := compact.String()
	for _, want := range []string{
		"Dry run: no",
		"estimated 6.0 KB",
		"Deletion mode: Trash-first",
		"!! DESTRUCTIVE WARNING",
		"lines 1-1 of 4",
		"y/enter execute",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("compact confirm dialog missing %q:\n%s", want, text)
		}
	}
	assertScreenFits(t, compact)

	// Once everything is visible, the warning and every required detail are
	// shown and confirmation is accepted.
	big := testScreen(120, 40)
	d.Draw(big, big.Bounds())
	text = big.String()
	for _, want := range []string{
		"Execute cleanup plan?",
		"Dry run: no",
		"estimated 6.0 KB",
		"Deletion mode: Trash-first",
		"!! DESTRUCTIVE WARNING",
		"[destructive] big",
		"2 items selected",
		"/tmp/a",
		"/tmp/b",
		"y/enter execute",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("full confirm dialog missing %q:\n%s", want, text)
		}
	}
	closed, cmd := d.Update(keyPress("y"))
	if !closed || cmd == nil || cmd() != "execute-destructive" {
		t.Fatalf("confirm after resize: closed=%v cmd=%v", closed, cmd)
	}
	assertScreenFits(t, big)
}

func TestConfirmDialogScrollsLongTargetListOn80x24(t *testing.T) {
	plan := &engine.Plan{OS: "darwin"}
	entry := registry.Entry{
		ID:   "big",
		Name: "Big Cleanup",
		Risk: registry.RiskDestructive,
	}
	const targets = 22
	pe := engine.PlannedEntry{
		Entry:          entry,
		Risk:           safety.RiskDestructive,
		Allowed:        true,
		DeletionMode:   safety.DeletionTrash,
		EstimatedBytes: targets * 1024,
	}
	for i := 0; i < targets; i++ {
		pe.Items = append(pe.Items, engine.PlannedItem{
			Item: primitives.Item{
				ID:     "t" + itoa(i),
				Target: "/tmp/target-" + itoa(i),
				Bytes:  1024,
			},
			Selected: true,
		})
	}
	plan.Entries = []engine.PlannedEntry{pe}
	plan.Summary = engine.PlanSummary{
		TotalEntries:      1,
		ExecutableEntries: 1,
		TotalItems:        targets,
		ExecutableItems:   targets,
		EstimatedBytes:    targets * 1024,
	}

	content := buildConfirmContent(plan, true)
	newDialog := func() *confirmDialog {
		return &confirmDialog{
			title:        "Execute cleanup plan?",
			summary:      content.summary,
			warning:      content.warning,
			lines:        content.body,
			confirmLabel: "y/enter execute · n/esc cancel",
			danger:       planHasDestructive(plan),
			action:       func() tea.Msg { return "approved" },
		}
	}

	d := newDialog()
	scr := testScreen(80, 24)
	d.Draw(scr, scr.Bounds())
	text := scr.String()
	for _, want := range []string{
		"Execute cleanup plan?",
		"Dry run: no",
		"22 items selected",
		"estimated 22.0 KB",
		"reclaimable",
		"Deletion mode: Trash-first",
		"!! DESTRUCTIVE WARNING",
		"/tmp/target-0",
		"lines 1-",
		"of 23",
		"y/enter execute",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("80x24 confirm dialog missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "/tmp/target-21") {
		t.Fatalf("80x24 confirm dialog showed off-screen target:\n%s", text)
	}
	assertScreenFits(t, scr)
	if closed, cmd := d.Update(keyPress("y")); !closed || cmd == nil || cmd() != "approved" {
		t.Fatalf("approval on 80x24: closed=%v cmd=%v", closed, cmd)
	}

	// j/k, arrows, pgup/pgdown, and home/end scroll the body while the pinned
	// header stays visible and the indicator tracks the viewport.
	d = newDialog()
	d.Draw(scr, scr.Bounds())
	for _, tc := range []struct {
		key  string
		want int
	}{
		{"down", 1},
		{"j", 2},
		{"up", 1},
		{"k", 0},
	} {
		if closed, _ := d.Update(keyPress(tc.key)); closed || d.scroll != tc.want {
			t.Fatalf("%s scroll = %d, want %d (closed=%v)", tc.key, d.scroll, tc.want, closed)
		}
	}
	if closed, _ := d.Update(keyPress("pgdown")); closed || d.scroll == 0 {
		t.Fatalf("pgdown scroll = %d (closed=%v), want > 0", d.scroll, closed)
	}
	d.Draw(scr, scr.Bounds())
	text = scr.String()
	for _, want := range []string{
		"Dry run: no",
		"Deletion mode: Trash-first",
		"!! DESTRUCTIVE WARNING",
		"/tmp/target-21",
		"lines ",
		"of 23",
		"y/enter execute",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("scrolled confirm dialog missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "/tmp/target-0 (") {
		t.Fatalf("pgdown did not advance past the first target:\n%s", text)
	}
	assertScreenFits(t, scr)
	if closed, _ := d.Update(keyPress("pgup")); closed || d.scroll != 0 {
		t.Fatalf("pgup scroll = %d (closed=%v), want 0", d.scroll, closed)
	}
	if closed, _ := d.Update(keyPress("end")); closed {
		t.Fatal("end closed the dialog")
	}
	wantEnd := len(content.body) - d.visible
	if d.scroll != wantEnd {
		t.Fatalf("end scroll = %d, want %d", d.scroll, wantEnd)
	}
	if closed, _ := d.Update(keyPress("home")); closed || d.scroll != 0 {
		t.Fatalf("home scroll = %d (closed=%v), want 0", d.scroll, closed)
	}

	// A terminal too small to show the pinned summary, destructive warning,
	// and controls still refuses approval.
	small := newDialog()
	smallScr := testScreen(80, 8)
	small.Draw(smallScr, smallScr.Bounds())
	if text := smallScr.String(); !strings.Contains(text, "Resize needed") || !strings.Contains(text, "too small") {
		t.Fatalf("too-small confirm dialog missing resize message:\n%s", text)
	}
	for _, key := range []string{"y", "enter"} {
		if closed, cmd := small.Update(keyPress(key)); closed || cmd != nil {
			t.Fatalf("%s on too-small dialog: closed=%v cmd=%v", key, closed, cmd)
		}
		if small.notice == "" || !strings.Contains(small.notice, "Resize") {
			t.Fatalf("rejected %s notice = %q", key, small.notice)
		}
	}
	narrow := newDialog()
	narrowScr := testScreen(30, 24)
	narrow.Draw(narrowScr, narrowScr.Bounds())
	if text := narrowScr.String(); !strings.Contains(text, "Resize needed") {
		t.Fatalf("narrow confirm dialog missing resize message:\n%s", text)
	}
	if closed, cmd := narrow.Update(keyPress("enter")); closed || cmd != nil {
		t.Fatalf("enter on narrow dialog: closed=%v cmd=%v", closed, cmd)
	}
}

// TestConfirmDialogWrapsLongTargetPathsOn80x24 proves that scrollable
// confirmation body lines wrap instead of clipping, so two long target paths
// that differ only in their final filename both render their complete
// filenames on an 80x24 terminal when scrolled into view.
func TestConfirmDialogWrapsLongTargetPathsOn80x24(t *testing.T) {
	const (
		alphaName = "alpha-final.bin"
		betaName  = "bravo-final.bin"
	)
	prefix := "/tmp/" + strings.Repeat("segment/", 12)
	alpha := prefix + alphaName
	beta := prefix + betaName
	if len(alpha) <= 90 || len(beta) <= 90 || len(alpha) != len(beta) {
		t.Fatalf("fixture paths must both exceed 90 chars and share a length: %q, %q", alpha, beta)
	}
	if strings.TrimSuffix(alpha, alphaName) != strings.TrimSuffix(beta, betaName) {
		t.Fatalf("fixture paths must differ only in the final filename: %q, %q", alpha, beta)
	}

	plan := &engine.Plan{OS: "darwin"}
	entry := registry.Entry{ID: "big", Name: "Big Cleanup", Risk: registry.RiskDestructive}
	pe := engine.PlannedEntry{
		Entry:          entry,
		Risk:           safety.RiskDestructive,
		Allowed:        true,
		DeletionMode:   safety.DeletionTrash,
		EstimatedBytes: 18 * 1024,
	}
	for i := 0; i < 16; i++ {
		pe.Items = append(pe.Items, engine.PlannedItem{
			Item:     primitives.Item{ID: "f" + itoa(i), Target: "/tmp/filler-" + itoa(i), Bytes: 1024},
			Selected: true,
		})
	}
	for i, target := range []string{alpha, beta} {
		pe.Items = append(pe.Items, engine.PlannedItem{
			Item:     primitives.Item{ID: "long" + itoa(i), Target: target, Bytes: 1024},
			Selected: true,
		})
	}
	plan.Entries = []engine.PlannedEntry{pe}
	plan.Summary = engine.PlanSummary{
		TotalEntries:      1,
		ExecutableEntries: 1,
		TotalItems:        len(pe.Items),
		ExecutableItems:   len(pe.Items),
		EstimatedBytes:    int64(len(pe.Items)) * 1024,
	}

	content := buildConfirmContent(plan, true)
	d := &confirmDialog{
		title:        "Execute cleanup plan?",
		summary:      content.summary,
		warning:      content.warning,
		lines:        content.body,
		confirmLabel: "y/enter execute · n/esc cancel",
		danger:       true,
		action:       func() tea.Msg { return "approved" },
	}

	scr := testScreen(80, 24)
	d.Draw(scr, scr.Bounds())
	seen := scr.String()
	for i := 0; i < 100; i++ {
		before := d.scroll
		if closed, _ := d.Update(keyPress("down")); closed {
			t.Fatal("scrolling closed the dialog")
		}
		if d.scroll == before {
			break
		}
		scr = testScreen(80, 24)
		d.Draw(scr, scr.Bounds())
		assertScreenFits(t, scr)
		seen += "\n" + scr.String()
	}
	if d.scroll == 0 {
		t.Fatal("expected the wrapped target list to require scrolling on 80x24")
	}
	for _, want := range []string{alphaName, betaName} {
		if !strings.Contains(seen, want) {
			t.Errorf("80x24 scroll sweep missing complete filename %q:\n%s", want, seen)
		}
	}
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

func TestConfirmContentDisclosesPermanentDeletionWithoutDestructiveWarning(t *testing.T) {
	plan := samplePlan(false)
	plan.Entries[0].Risk = safety.RiskCaution
	plan.Entries[0].DeletionMode = safety.DeletionPermanent
	content := buildConfirmContent(plan, true)
	summary := strings.Join(content.summary, "\n")
	if !strings.Contains(summary, "Deletion mode: Permanent") {
		t.Fatalf("permanent deletion mode not disclosed:\n%s", summary)
	}
	if len(content.warning) != 0 {
		t.Fatalf("caution-only plan showed destructive warning: %v", content.warning)
	}
	if body := strings.Join(content.body, "\n"); !strings.Contains(body, "[caution] cache") {
		t.Fatalf("caution risk badge missing:\n%s", body)
	}
}
