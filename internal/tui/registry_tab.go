package tui

import (
	"sort"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/registry"
)

var registryFilters = []string{"all", "cleanup", "upgrade"}

// registryTab browses the resolved Registry entries and opens a detail modal
// for the selected entry.
type registryTab struct {
	opts Options
	th   theme

	all    []registry.Entry
	filter int
	cursor int
	scroll int
	rows   int
}

var _ component = (*registryTab)(nil)

func newRegistryTab(opts Options) *registryTab {
	all := make([]registry.Entry, len(opts.Entries))
	copy(all, opts.Entries)
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return &registryTab{opts: opts, th: styles, all: all}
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
	entries := t.filtered()
	summary := "Registry — " + plural(len(t.all), "entry", "entries") + " · filter: " + registryFilters[t.filter] +
		" · showing " + itoa(len(entries))
	drawLine(scr, area.Min.X, area.Min.Y, width, t.th.header.Render(truncate(summary, width)))
	if area.Dy() < 2 {
		return
	}

	nameW := registryNameWidth(width)
	header := "  " + fit("RISK", 11) + " " + fit("ID", 24) + " " + fit("NAME", nameW) + " " +
		fit("KIND", 8) + " " + fit("CATEGORY", 14) + " " + fit("SOURCE", 8) + " " + fit("ENABLED", 7)
	drawLine(scr, area.Min.X, area.Min.Y+1, width, t.th.muted.Render(truncate(header, width)))

	t.rows = area.Dy() - 2
	if t.rows < 1 {
		t.rows = 1
	}
	t.clamp()

	if len(entries) == 0 {
		if area.Dy() >= 3 {
			drawLine(scr, area.Min.X, area.Min.Y+2, width, t.th.muted.Render(truncate("  No entries match this filter.", width)))
		}
		return
	}
	for i := 0; i < t.rows; i++ {
		idx := t.scroll + i
		if idx >= len(entries) {
			break
		}
		row := formatRegistryRow(entries[idx], width)
		style := t.th.body
		if idx == t.cursor {
			style = t.th.cursor
		}
		drawLine(scr, area.Min.X, area.Min.Y+2+i, width, style.Render(padRight(row, width)))
	}
}
