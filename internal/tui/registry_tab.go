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
	cursor      int
	scroll      int
	rows        int
	diagnostics registryDiagnostics
}

var _ component = (*registryTab)(nil)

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

func (t *registryTab) KeyHints() string {
	return "↑↓ move · enter details · f filter · tab/1-5 switch · q quit"
}

func (t *registryTab) filtered() []registry.Entry {
	switch registryFilters[t.filter] {
	case "cleanup":
		out := make([]registry.Entry, 0, len(t.all))
		for _, e := range t.all {
			if e.Kind == registry.KindCleanup {
				out = append(out, e)
			}
		}
		return out
	case "upgrade":
		out := make([]registry.Entry, 0, len(t.all))
		for _, e := range t.all {
			if e.Kind == registry.KindUpgrade {
				out = append(out, e)
			}
		}
		return out
	default:
		return t.all
	}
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

func registryNameWidth(width int) int {
	fixed := 2 + 11 + 1 + 24 + 1 + 8 + 1 + 14 + 1 + 8 + 1 + 7
	w := width - fixed - 1
	if w < 8 {
		w = 8
	}
	return w
}

func formatRegistryRow(e registry.Entry, width int) string {
	nameW := registryNameWidth(width)
	row := "  " + fit(string(e.Risk), 11) + " " + fit(e.ID, 24) + " " + fit(e.Name, nameW) + " " +
		fit(string(e.Kind), 8) + " " + fit(e.Category, 14) + " " + fit(nonEmpty(e.Source, "—"), 8) + " " +
		fit(yesNo(e.EnabledByDefault), 7)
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

	nameW := registryNameWidth(width)
	header := "  " + fit("RISK", 11) + " " + fit("ID", 24) + " " + fit("NAME", nameW) + " " +
		fit("KIND", 8) + " " + fit("CATEGORY", 14) + " " + fit("SOURCE", 8) + " " + fit("ENABLED", 7)
	drawLine(scr, area.Min.X, row, width, t.th.muted.Render(truncate(header, width)))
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
		line := formatRegistryRow(entries[idx], width)
		style := t.th.body
		if idx == t.cursor {
			style = t.th.cursor
		}
		drawLine(scr, area.Min.X, row+i, width, style.Render(padRight(line, width)))
	}
}
