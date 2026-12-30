package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// cleanSelection captures the user's confirmed entry choices from the
// interactive cleanup picker.
type cleanSelection struct {
	EntryIDs  []string
	Confirmed bool
}

// cleanSelectorFunc prompts the user interactively to select cleanup entries.
// Production uses the inline Bubble Tea v2 picker; tests may inject a stub via
// Options.CleanSelector.
type cleanSelectorFunc func(ctx context.Context, plan planOutput, explicitIDs bool, pal cliPalette, home string) (cleanSelection, error)

type cleanPickerEntry struct {
	entry    planEntryOutput
	selected bool
	canPick  bool
}

const cleanPickerPageSize = 14

// cleanPickerModel is an inline (non-AltScreen) Bubble Tea v2 multi-select
// picker for `ddup clean`. Safe entries start pre-selected while caution and
// allowed destructive entries start unchecked (opt-in) so a single Enter cleans
// safe caches without touching Xcode DeviceSupport or browser binaries unless
// explicitly chosen.
type cleanPickerModel struct {
	pal        cliPalette
	home       string
	trashFirst bool
	entries    []cleanPickerEntry
	cursor     int
	scroll     int
	notice     string
	confirmed  bool
	cancelled  bool
	done       bool
}

func newCleanPickerModel(plan planOutput, explicitIDs bool, pal cliPalette, home string) *cleanPickerModel {
	sorted := make([]planEntryOutput, len(plan.Entries))
	copy(sorted, plan.Entries)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].EstimatedBytes != sorted[j].EstimatedBytes {
			return sorted[i].EstimatedBytes > sorted[j].EstimatedBytes
		}
		return sorted[i].ID < sorted[j].ID
	})

	m := &cleanPickerModel{
		pal:        pal,
		home:       home,
		trashFirst: plan.TrashFirst,
		entries:    make([]cleanPickerEntry, 0, len(sorted)),
	}
	for _, e := range sorted {
		// Policy-allowed entries (or destructive entries allowed by config but
		// waiting on confirmation) are pickable; entries disallowed by policy
		// stay blocked.
		canPick := e.Allowed || (e.Risk == "destructive" && strings.Contains(e.BlockedReason, "requires explicit confirmation"))
		preselect := false
		if canPick {
			if explicitIDs || e.Risk == "safe" {
				preselect = true
			}
		}
		m.entries = append(m.entries, cleanPickerEntry{
			entry:    e,
			selected: preselect,
			canPick:  canPick,
		})
	}
	return m
}

func (m *cleanPickerModel) pickableCount() int {
	n := 0
	for _, ce := range m.entries {
		if ce.canPick {
			n++
		}
	}
	return n
}

func (m *cleanPickerModel) selectedStats() (count int, bytes int64, hasDestructive bool) {
	for _, ce := range m.entries {
		if ce.selected && ce.canPick {
			count++
			bytes += ce.entry.EstimatedBytes
			if ce.entry.Risk == "destructive" {
				hasDestructive = true
			}
		}
	}
	return count, bytes, hasDestructive
}

func (m *cleanPickerModel) selection() cleanSelection {
	if !m.confirmed {
		return cleanSelection{Confirmed: false}
	}
	var ids []string
	for _, ce := range m.entries {
		if ce.selected && ce.canPick {
			ids = append(ids, ce.entry.ID)
		}
	}
	return cleanSelection{EntryIDs: ids, Confirmed: len(ids) > 0}
}

func (m *cleanPickerModel) ensureVisible() {
	if len(m.entries) == 0 {
		m.cursor = 0
		m.scroll = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.entries) {
		m.cursor = len(m.entries) - 1
	}
	if m.cursor < m.scroll {
		m.scroll = m.cursor
	}
	if m.cursor >= m.scroll+cleanPickerPageSize {
		m.scroll = m.cursor - cleanPickerPageSize + 1
	}
	maxScroll := len(m.entries) - cleanPickerPageSize
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}

func (m *cleanPickerModel) Init() tea.Cmd { return nil }

func (m *cleanPickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	m.notice = ""
	switch key.String() {
	case "ctrl+c", "esc", "q":
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		} else if len(m.entries) > 0 {
			m.cursor = len(m.entries) - 1
		}
		m.ensureVisible()
	case "down", "j":
		if len(m.entries) > 0 {
			m.cursor = (m.cursor + 1) % len(m.entries)
		}
		m.ensureVisible()
	case "pgup", "ctrl+u":
		m.cursor -= cleanPickerPageSize
		if m.cursor < 0 {
			m.cursor = 0
		}
		m.ensureVisible()
	case "pgdown", "ctrl+d":
		m.cursor += cleanPickerPageSize
		if m.cursor >= len(m.entries) {
			m.cursor = len(m.entries) - 1
		}
		m.ensureVisible()
	case "space", "x":
		if m.cursor >= 0 && m.cursor < len(m.entries) {
			ce := &m.entries[m.cursor]
			if !ce.canPick {
				m.notice = "Blocked by safety policy: " + ce.entry.BlockedReason
			} else {
				ce.selected = !ce.selected
			}
		}
	case "s":
		for i := range m.entries {
			m.entries[i].selected = m.entries[i].canPick && m.entries[i].entry.Risk == "safe"
		}
	case "a":
		selCount, _, _ := m.selectedStats()
		selectAll := selCount < m.pickableCount()
		for i := range m.entries {
			if m.entries[i].canPick {
				m.entries[i].selected = selectAll
			}
		}
	case "enter", "y":
		selCount, _, _ := m.selectedStats()
		if selCount == 0 {
			m.notice = "Select at least one cleanup entry (space / s), or press esc to cancel."
			return m, nil
		}
		m.confirmed = true
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m *cleanPickerModel) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	p := m.pal
	selCount, selBytes, hasDest := m.selectedStats()
	modeLabel := p.Muted("Trash-first")
	if !m.trashFirst {
		modeLabel = p.Danger("PERMANENT")
	}

	var b strings.Builder
	b.WriteString(p.Title(fmt.Sprintf("Select cleanup targets (%d/%d selected · %s)",
		selCount, len(m.entries), formatBytes(selBytes))))
	b.WriteString(p.Muted(" · "))
	b.WriteString(modeLabel)
	b.WriteByte('\n')

	if hasDest {
		b.WriteString(p.Danger("  ! Includes destructive entries — review carefully before pressing Enter."))
		b.WriteByte('\n')
	}

	riskW := 9
	for _, ce := range m.entries {
		if w := len(ce.entry.Risk) + 2; w > riskW {
			riskW = w
		}
	}

	m.ensureVisible()
	end := m.scroll + cleanPickerPageSize
	if end > len(m.entries) {
		end = len(m.entries)
	}
	for i := m.scroll; i < end; i++ {
		ce := m.entries[i]
		e := ce.entry
		cursor := "  "
		if i == m.cursor {
			cursor = p.Accent("▸ ")
		}
		var box string
		switch {
		case !ce.canPick:
			box = p.Danger("⊘  ")
		case ce.selected:
			box = p.Ok("[x]")
		default:
			box = p.Muted("[ ]")
		}
		sizeStr := p.Bold(fmt.Sprintf("%9s", formatBytes(e.EstimatedBytes)))
		name := e.ID + p.Muted(" — "+e.Name)
		if i == m.cursor {
			name = p.Bold(e.ID) + p.Muted(" — ") + p.Bold(e.Name)
		}
		b.WriteString("  ")
		b.WriteString(cursor)
		b.WriteString(box)
		b.WriteByte(' ')
		b.WriteString(p.RiskBadgePadded(e.Risk, riskW))
		b.WriteString("  ")
		b.WriteString(sizeStr)
		b.WriteString("  ")
		b.WriteString(name)
		if !ce.canPick {
			b.WriteString(" ")
			b.WriteString(p.Danger("(blocked)"))
		} else if len(e.Items) > 1 {
			b.WriteString(" ")
			b.WriteString(p.Muted(fmt.Sprintf("(%d items)", len(e.Items))))
		}
		b.WriteByte('\n')
	}

	if len(m.entries) > cleanPickerPageSize {
		b.WriteString(p.Muted(fmt.Sprintf("  showing %d-%d of %d · ↑↓/pgup/pgdn scroll\n", m.scroll+1, end, len(m.entries))))
	}
	if m.cursor >= 0 && m.cursor < len(m.entries) {
		cur := m.entries[m.cursor].entry
		if len(cur.Items) == 1 {
			path := shortenHome(displayItemLabel(cur.Items[0].Title, cur.Items[0].Target, cur.Items[0].Metadata), m.home)
			b.WriteString(p.Muted("  target: " + path))
			b.WriteByte('\n')
		}
	}
	if m.notice != "" {
		b.WriteString(p.Warn("  " + m.notice))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(p.Muted("↑↓ move · space toggle · s safe only · a all/none · enter clean · esc cancel"))
	return tea.NewView(b.String())
}

func runInlineCleanPicker(ctx context.Context, in io.Reader, out io.Writer, plan planOutput, explicitIDs bool, pal cliPalette, home string) (cleanSelection, error) {
	model := newCleanPickerModel(plan, explicitIDs, pal, home)
	if model.pickableCount() == 0 {
		return cleanSelection{Confirmed: false}, nil
	}
	prog := tea.NewProgram(
		model,
		tea.WithContext(ctx),
		tea.WithInput(in),
		tea.WithOutput(out),
	)
	finalModel, err := prog.Run()
	if err != nil {
		if errors.Is(err, tea.ErrInterrupted) {
			return cleanSelection{Confirmed: false}, nil
		}
		return cleanSelection{}, err
	}
	if fm, ok := finalModel.(*cleanPickerModel); ok {
		return fm.selection(), nil
	}
	return model.selection(), nil
}
