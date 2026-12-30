package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// upgradeSelection captures the user's confirmed per-entry and per-item
// choices from the interactive upgrade picker.
type upgradeSelection struct {
	EntryIDs  []string
	ItemIDs   map[string][]string
	Confirmed bool
}

// upgradeSelectorFunc prompts the user interactively to select upgrades from
// a scanned plan. Production uses the inline Bubble Tea v2 picker; tests may
// inject a stub via Options.UpgradeSelector.
type upgradeSelectorFunc func(ctx context.Context, plan planOutput, verbose bool, pal cliPalette) (upgradeSelection, error)

type pickerItem struct {
	entryID   string
	entryName string
	item      planItemOutput
	selected  bool
}

type pickerManualItem struct {
	entryName   string
	label       string
	ver         string
	hint        string
	downloadURL string
}

// upgradePickerModel is an inline (non-AltScreen) Bubble Tea v2 multi-select
// picker for `ddup upgrade`. All auto-upgradeable items start selected so a
// single Enter upgrades everything, while Space toggles individual items and
// Esc/q cancels cleanly with zero mutation.
type upgradePickerModel struct {
	pal             cliPalette
	items           []pickerItem
	manual          []pickerManualItem
	hiddenDiscovery int
	cursor          int
	notice          string
	confirmed       bool
	cancelled       bool
	done            bool
}

func newUpgradePickerModel(plan planOutput, verbose bool, pal cliPalette) *upgradePickerModel {
	m := &upgradePickerModel{pal: pal}
	for _, e := range plan.Entries {
		if !e.Allowed {
			continue
		}
		for _, it := range e.Items {
			if !it.Selected || it.Blocked {
				continue
			}
			if isDiscoveryOnlyUpgradeItem(it.LatestVersion, it.Metadata) {
				if !verbose {
					m.hiddenDiscovery++
					continue
				}
				m.manual = append(m.manual, pickerManualItem{
					entryName: e.Name,
					label:     displayItemLabel(it.Title, it.Target, it.Metadata),
					ver:       formatVersionSpan(it.CurrentVersion, it.LatestVersion),
					hint:      upgradeManualHint(it.Metadata),
				})
				continue
			}
			if hint := upgradeManualHint(it.Metadata); hint != "" {
				dl := ""
				if it.Metadata != nil {
					dl = it.Metadata["download_url"]
				}
				m.manual = append(m.manual, pickerManualItem{
					entryName:   e.Name,
					label:       displayItemLabel(it.Title, it.Target, it.Metadata),
					ver:         formatVersionSpan(it.CurrentVersion, it.LatestVersion),
					hint:        hint,
					downloadURL: dl,
				})
				continue
			}
			m.items = append(m.items, pickerItem{
				entryID:   e.ID,
				entryName: e.Name,
				item:      it,
				selected:  true,
			})
		}
	}
	return m
}

func (m *upgradePickerModel) selectedCount() int {
	n := 0
	for _, it := range m.items {
		if it.selected {
			n++
		}
	}
	return n
}

func (m *upgradePickerModel) selection() upgradeSelection {
	if !m.confirmed {
		return upgradeSelection{Confirmed: false}
	}
	seen := make(map[string]bool)
	var entryIDs []string
	itemIDs := make(map[string][]string)
	for _, it := range m.items {
		if !it.selected {
			continue
		}
		if !seen[it.entryID] {
			seen[it.entryID] = true
			entryIDs = append(entryIDs, it.entryID)
		}
		itemIDs[it.entryID] = append(itemIDs[it.entryID], it.item.ID)
	}
	return upgradeSelection{
		EntryIDs:  entryIDs,
		ItemIDs:   itemIDs,
		Confirmed: len(entryIDs) > 0,
	}
}

func (m *upgradePickerModel) Init() tea.Cmd { return nil }

func (m *upgradePickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
		} else if len(m.items) > 0 {
			m.cursor = len(m.items) - 1
		}
	case "down", "j":
		if len(m.items) > 0 {
			m.cursor = (m.cursor + 1) % len(m.items)
		}
	case "space", "x":
		if m.cursor >= 0 && m.cursor < len(m.items) {
			m.items[m.cursor].selected = !m.items[m.cursor].selected
		}
	case "a":
		selectAll := m.selectedCount() < len(m.items)
		for i := range m.items {
			m.items[i].selected = selectAll
		}
	case "enter", "y":
		if m.selectedCount() == 0 {
			m.notice = "Select at least one upgrade (space), or press esc to cancel."
			return m, nil
		}
		m.confirmed = true
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m *upgradePickerModel) View() tea.View {
	if m.done {
		// Clear the inline picker cleanly once confirmed or cancelled so the
		// terminal scrollback only keeps the final upgrade report.
		return tea.NewView("")
	}
	var b strings.Builder
	p := m.pal
	b.WriteString(p.Title(fmt.Sprintf("Select upgrades to apply (%d/%d selected)", m.selectedCount(), len(m.items))))
	b.WriteByte('\n')

	lastEntry := ""
	for i, pi := range m.items {
		if pi.entryID != lastEntry {
			lastEntry = pi.entryID
			b.WriteString("  ")
			b.WriteString(p.Bold(pi.entryID))
			b.WriteString(p.Muted(" — " + pi.entryName))
			b.WriteByte('\n')
		}
		cursor := "  "
		if i == m.cursor {
			cursor = p.Accent("▸ ")
		}
		box := p.Muted("[ ]")
		if pi.selected {
			box = p.Ok("[x]")
		}
		label := displayItemLabel(pi.item.Title, pi.item.Target, pi.item.Metadata)
		if i == m.cursor {
			label = p.Bold(label)
		}
		ver := p.VersionSpan(pi.item.CurrentVersion, pi.item.LatestVersion)
		b.WriteString("  ")
		b.WriteString(cursor)
		b.WriteString(box)
		b.WriteByte(' ')
		b.WriteString(label)
		if ver != "" {
			b.WriteString("  ")
			b.WriteString(ver)
		} else if pi.item.CurrentVersion == "" && pi.item.LatestVersion == "" {
			// no version metadata
		}
		if pi.item.CurrentVersion != "" && pi.item.LatestVersion == "" {
			b.WriteString("  ")
			b.WriteString(p.Muted("(checks for update)"))
		}
		b.WriteByte('\n')
	}

	if len(m.manual) > 0 {
		b.WriteByte('\n')
		b.WriteString(p.Muted("Manual updates (not auto-installed):"))
		b.WriteByte('\n')
		for _, man := range m.manual {
			b.WriteString("    ")
			b.WriteString(p.Muted("· "))
			b.WriteString(man.label)
			if man.ver != "" {
				b.WriteString("  ")
				b.WriteString(p.Muted(man.ver))
			}
			if man.hint != "" {
				b.WriteString("  ")
				b.WriteString(p.Warn("[" + man.hint + "]"))
			}
			b.WriteByte('\n')
			if man.downloadURL != "" {
				b.WriteString("      ")
				b.WriteString(p.Muted("↳ "))
				b.WriteString(p.Accent(man.downloadURL))
				b.WriteByte('\n')
			}
		}
	}
	if m.hiddenDiscovery > 0 {
		b.WriteString(p.Muted(fmt.Sprintf("hidden: %d managed app(s) without update info (pass --verbose to list)\n", m.hiddenDiscovery)))
	}
	if m.notice != "" {
		b.WriteString(p.Warn(m.notice))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(p.Muted("↑↓ move · space toggle · a all/none · enter upgrade · esc cancel"))
	return tea.NewView(b.String())
}

func runInlineUpgradePicker(ctx context.Context, in io.Reader, out io.Writer, plan planOutput, verbose bool, pal cliPalette) (upgradeSelection, error) {
	model := newUpgradePickerModel(plan, verbose, pal)
	if len(model.items) == 0 {
		return upgradeSelection{Confirmed: false}, nil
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
			return upgradeSelection{Confirmed: false}, nil
		}
		return upgradeSelection{}, err
	}
	if fm, ok := finalModel.(*upgradePickerModel); ok {
		return fm.selection(), nil
	}
	return model.selection(), nil
}
