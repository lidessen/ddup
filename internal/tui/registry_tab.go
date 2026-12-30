package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/registry"
)

var registryFilters = []string{"all", "cleanup", "upgrade"}

// registryDiagnostics summarizes registry and user config validation for the
// Validation Diagnostics banner.
type registryDiagnostics struct {
	ValidEntries   int
	BuiltinEntries int
	CustomEntries  int
	OverrideCount  int
	ConfigLabel    string
	ConfigValid    bool
	Warnings       []string
	Errors         []string
}

// registryTab browses the resolved Registry entries and opens a detail modal
// for the selected entry.
type registryTab struct {
	opts Options
	th   theme

	all         []registry.Entry
	filter      int
	searchOn    bool
	searchStr   string
	cursor      int
	scroll      int
	rows        int
	diagnostics registryDiagnostics
}

var (
	_ component        = (*registryTab)(nil)
	_ textInputCapture = (*registryTab)(nil)
)

func newRegistryTab(opts Options) *registryTab {
	all := make([]registry.Entry, len(opts.Entries))
	copy(all, opts.Entries)
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	t := &registryTab{opts: opts, th: styles, all: all}
	t.diagnostics = buildRegistryDiagnostics(opts, all)
	return t
}

func buildRegistryDiagnostics(opts Options, entries []registry.Entry) registryDiagnostics {
	d := registryDiagnostics{ValidEntries: len(entries), ConfigValid: true}
	ids := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		ids[e.ID] = struct{}{}
		if e.Source == registry.SourceCustom {
			d.CustomEntries++
		} else {
			d.BuiltinEntries++
		}
	}
	if len(entries) == 0 {
		d.Warnings = append(d.Warnings, "registry has no resolved entries")
	}
	cfg := opts.Config
	d.ConfigLabel = "defaults (no config file)"
	if cfg != nil {
		d.OverrideCount = len(cfg.Overrides)
		if err := cfg.Validate(); err != nil {
			d.ConfigValid = false
			d.Errors = append(d.Errors, "config: "+err.Error())
		}
		for id := range cfg.Overrides {
			if _, ok := ids[id]; !ok {
				d.Warnings = append(d.Warnings, fmt.Sprintf("override %q does not match any resolved entry", id))
			}
		}
		if opts.ConfigPath != "" {
			d.ConfigLabel = opts.ConfigPath
		}
	} else if opts.ConfigPath != "" {
		d.ConfigValid = false
		d.ConfigLabel = opts.ConfigPath
		d.Warnings = append(d.Warnings, "config file not loaded: "+opts.ConfigPath)
	}
	if opts.ConfigPath != "" && !opts.ConfigExists {
		d.ConfigValid = false
		d.Warnings = append(d.Warnings, "config file missing: "+opts.ConfigPath)
	}
	sort.Strings(d.Warnings)
	sort.Strings(d.Errors)
	return d
}

func (d registryDiagnostics) status() string {
	switch {
	case len(d.Errors) > 0:
		return "FAILED"
	case len(d.Warnings) > 0:
		return "ATTENTION"
	default:
		return "OK"
	}
}

func (d registryDiagnostics) lines() []string {
	configLine := d.ConfigLabel
	if d.ConfigValid && d.ConfigLabel != "defaults (no config file)" {
		configLine += " (valid)"
	} else if !d.ConfigValid {
		configLine += " (invalid)"
	}
	lines := []string{
		"VALIDATION DIAGNOSTICS: " + d.status(),
		fmt.Sprintf("  entries: %d valid · built-in %d · user overrides %d · custom %d",
			d.ValidEntries, d.BuiltinEntries, d.OverrideCount, d.CustomEntries),
		"  config: " + configLine,
	}
	for _, errText := range d.Errors {
		lines = append(lines, "  error: "+errText)
	}
	for _, warn := range d.Warnings {
		lines = append(lines, "  warning: "+warn)
	}
	if len(d.Errors) == 0 && len(d.Warnings) == 0 {
		lines = append(lines, "  no validation warnings or errors")
	}
	return lines
}

func (t *registryTab) Init() tea.Cmd { return nil }

func (t *registryTab) CapturesTextInput() bool { return t.searchOn }

func (t *registryTab) KeyHints() string {
	return "↑↓ move · enter details · f filter · / search"
}

func (t *registryTab) filtered() []registry.Entry {
	kind := registryFilters[t.filter]
	query := strings.TrimSpace(t.searchStr)
	if kind == "all" && query == "" {
		return t.all
	}
	out := make([]registry.Entry, 0, len(t.all))
	for _, e := range t.all {
		if kind == "cleanup" && e.Kind != registry.KindCleanup {
			continue
		}
		if kind == "upgrade" && e.Kind != registry.KindUpgrade {
			continue
		}
		if query != "" && !fuzzyMatchesEntry(e, query) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (t *registryTab) clamp() {
	entries := t.filtered()
	if len(entries) == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= len(entries) {
		t.cursor = len(entries) - 1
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
	maxScroll := len(entries) - rows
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

func (t *registryTab) Update(msg tea.Msg) tea.Cmd {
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
	entries := t.filtered()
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
		t.cursor = len(entries) - 1
	case "f":
		t.filter = (t.filter + 1) % len(registryFilters)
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
	case "enter", "d":
		if len(entries) == 0 || t.cursor < 0 || t.cursor >= len(entries) {
			return nil
		}
		entry := entries[t.cursor]
		return requestDetail("Registry entry: "+entry.ID, formatEntryDetail(entry, nil))
	}
	t.clamp()
	return nil
}

func registryCategoryWidth(width int) int {
	if width >= 110 {
		return 18
	}
	return 14
}

func registryNameWidth(width int) int {
	fixed := 2 + 11 + 1 + 24 + 1 + 8 + 1 + registryCategoryWidth(width) + 1 + 8 + 1 + 7
	w := width - fixed - 1
	if w < 8 {
		w = 8
	}
	return w
}

func formatRegistryRow(e registry.Entry, width int) string {
	catW := registryCategoryWidth(width)
	nameW := registryNameWidth(width)
	row := "  " + fit(string(e.Risk), 11) + " " + fit(e.ID, 24) + " " + fit(e.Name, nameW) + " " +
		fit(string(e.Kind), 8) + " " + fit(e.Category, catW) + " " + fit(nonEmpty(e.Source, "—"), 8) + " " +
		fit(yesNo(e.EnabledByDefault), 7)
	return truncate(row, width)
}

func renderRegistryRow(e registry.Entry, width int, th theme) string {
	catW := registryCategoryWidth(width)
	nameW := registryNameWidth(width)
	riskCell := th.riskStyle(string(e.Risk)).Render(fit(string(e.Risk), 11))
	enabledStyle := th.muted
	if e.EnabledByDefault {
		enabledStyle = th.success
	}
	row := "  " + riskCell + " " + fit(e.ID, 24) + " " + fit(e.Name, nameW) + " " +
		th.muted.Render(fit(string(e.Kind), 8)) + " " +
		th.muted.Render(fit(e.Category, catW)) + " " +
		th.muted.Render(fit(nonEmpty(e.Source, "—"), 8)) + " " +
		enabledStyle.Render(fit(yesNo(e.EnabledByDefault), 7))
	return truncate(row, width)
}

func (t *registryTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return
	}
	width := area.Dx()
	bottom := area.Min.Y + area.Dy()
	entries := t.filtered()
	summary := "Registry — " + plural(len(t.all), "entry", "entries") + " · filter: " + registryFilters[t.filter] +
		" · showing " + itoa(len(entries))
	if t.searchOn {
		summary += fmt.Sprintf(" · search: %q▌", t.searchStr)
	} else if t.searchStr != "" {
		summary += fmt.Sprintf(" · search: %q", t.searchStr)
	}
	drawLine(scr, area.Min.X, area.Min.Y, width, t.th.header.Render(truncate(summary, width)))
	if area.Dy() < 2 {
		return
	}

	row := area.Min.Y + 1
	diagLines := t.diagnostics.lines()
	maxDiag := bottom - row - 2
	if maxDiag < 0 {
		maxDiag = 0
	}
	if len(diagLines) > maxDiag {
		diagLines = diagLines[:maxDiag]
	}
	for _, line := range diagLines {
		if row >= bottom {
			break
		}
		style := t.th.muted
		switch {
		case strings.HasPrefix(line, "VALIDATION DIAGNOSTICS: FAILED"):
			style = t.th.danger
		case strings.HasPrefix(line, "VALIDATION DIAGNOSTICS:"):
			style = t.th.section
		case strings.HasPrefix(line, "  error:"):
			style = t.th.danger
		case strings.HasPrefix(line, "  warning:"):
			style = t.th.warning
		}
		drawLine(scr, area.Min.X, row, width, style.Render(truncate(line, width)))
		row++
	}
	if row >= bottom {
		t.rows = 0
		return
	}

	catW := registryCategoryWidth(width)
	nameW := registryNameWidth(width)
	header := "  " + fit("RISK", 11) + " " + fit("ID", 24) + " " + fit("NAME", nameW) + " " +
		fit("KIND", 8) + " " + fit("CATEGORY", catW) + " " + fit("SOURCE", 8) + " " + fit("ENABLED", 7)
	drawLine(scr, area.Min.X, row, width, t.th.colHeader.Render(truncate(header, width)))
	row++

	t.rows = bottom - row
	if t.rows < 1 {
		t.rows = 1
	}
	t.clamp()

	if len(entries) == 0 {
		if row < bottom {
			drawLine(scr, area.Min.X, row, width, t.th.muted.Render(truncate("  No entries match this filter.", width)))
		}
		return
	}
	for i := 0; i < t.rows; i++ {
		if row+i >= bottom {
			break
		}
		idx := t.scroll + i
		if idx >= len(entries) {
			break
		}
		if idx == t.cursor {
			line := formatRegistryRow(entries[idx], width)
			if strings.HasPrefix(line, "  ") {
				line = "▸ " + line[2:]
			}
			drawLine(scr, area.Min.X, row+i, width, t.th.cursor.Render(padRight(line, width)))
			continue
		}
		drawLine(scr, area.Min.X, row+i, width, renderRegistryRow(entries[idx], width, t.th))
	}
}
