package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/apps"
)

type uninstallSelectorFunc func(ctx context.Context, inv *apps.Inventory, nowFn func() time.Time, pal cliPalette) ([]string, bool, error)
type uninstallConfirmerFunc func(ctx context.Context, plan *apps.UninstallPlan, pal cliPalette) (bool, error)

const uninstallPickerPageSize = 14

var uninstallKindFilters = []string{"all", "app", "brew-cask", "brew-formula", "toolchain", "cli"}

// uninstallPickerModel is an inline (non-AltScreen) Bubble Tea v2 searchable
// multi-select picker for bare `ddup uninstall` in an interactive terminal.
type uninstallPickerModel struct {
	pal       cliPalette
	now       time.Time
	all       []apps.SoftwareItem
	selected  map[string]bool
	kindIdx   int
	searchOn  bool
	searchStr string
	cursor    int
	scroll    int
	notice    string
	confirmed bool
	cancelled bool
	done      bool
}

func newUninstallPickerModel(inv *apps.Inventory, nowFn func() time.Time, pal cliPalette) *uninstallPickerModel {
	now := time.Now()
	if nowFn != nil {
		now = nowFn()
	}
	var items []apps.SoftwareItem
	if inv != nil {
		items = append([]apps.SoftwareItem(nil), inv.Items...)
	}
	return &uninstallPickerModel{
		pal:      pal,
		now:      now,
		all:      items,
		selected: make(map[string]bool),
	}
}

func (m *uninstallPickerModel) visible() []apps.SoftwareItem {
	kind := uninstallKindFilters[m.kindIdx]
	query := strings.ToLower(strings.TrimSpace(m.searchStr))
	out := make([]apps.SoftwareItem, 0, len(m.all))
	for _, it := range m.all {
		if kind != "all" && string(it.Kind) != kind {
			continue
		}
		if query != "" {
			matched := false
			for _, field := range []string{it.Name, it.ID, it.BundleID, it.Manager} {
				if field != "" && strings.Contains(strings.ToLower(field), query) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

func (m *uninstallPickerModel) selectedStats() (count int, bytes int64) {
	for _, it := range m.all {
		if m.selected[it.ID] {
			count++
			bytes += it.TotalBytes
		}
	}
	return count, bytes
}

func (m *uninstallPickerModel) selectedIDs() []string {
	if !m.confirmed {
		return nil
	}
	var ids []string
	for _, it := range m.all {
		if m.selected[it.ID] {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

func (m *uninstallPickerModel) clamp(n int) {
	if n == 0 {
		m.cursor = 0
		m.scroll = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < m.scroll {
		m.scroll = m.cursor
	}
	if m.cursor >= m.scroll+uninstallPickerPageSize {
		m.scroll = m.cursor - uninstallPickerPageSize + 1
	}
	if maxScroll := n - uninstallPickerPageSize; maxScroll < 0 {
		m.scroll = 0
	} else if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
}

func (m *uninstallPickerModel) Init() tea.Cmd { return nil }

func (m *uninstallPickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	m.notice = ""
	ks := key.String()

	if m.searchOn {
		switch ks {
		case "ctrl+c":
			m.cancelled = true
			m.done = true
			return m, tea.Quit
		case "esc":
			m.searchOn = false
			m.searchStr = ""
			m.cursor = 0
			m.scroll = 0
		case "enter":
			m.searchOn = false
		case "backspace", "ctrl+h":
			r := []rune(m.searchStr)
			if len(r) > 0 {
				m.searchStr = string(r[:len(r)-1])
				m.cursor = 0
				m.scroll = 0
			}
		case "ctrl+u":
			m.searchStr = ""
			m.cursor = 0
			m.scroll = 0
		default:
			if key.Text != "" {
				for _, r := range key.Text {
					if r >= 0x20 && r != 0x7f {
						m.searchStr += string(r)
					}
				}
				m.cursor = 0
				m.scroll = 0
			} else if len([]rune(ks)) == 1 {
				r := []rune(ks)[0]
				if r >= 0x20 && r != 0x7f {
					m.searchStr += ks
					m.cursor = 0
					m.scroll = 0
				}
			}
		}
		return m, nil
	}

	vis := m.visible()
	switch ks {
	case "ctrl+c", "esc", "q":
		if ks == "esc" && m.searchStr != "" {
			m.searchStr = ""
			m.cursor = 0
			m.scroll = 0
			return m, nil
		}
		m.cancelled = true
		m.done = true
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		} else if len(vis) > 0 {
			m.cursor = len(vis) - 1
		}
		m.clamp(len(vis))
	case "down", "j":
		if len(vis) > 0 {
			m.cursor = (m.cursor + 1) % len(vis)
		}
		m.clamp(len(vis))
	case "pgup", "ctrl+u":
		m.cursor -= uninstallPickerPageSize
		m.clamp(len(vis))
	case "pgdown", "ctrl+d":
		m.cursor += uninstallPickerPageSize
		m.clamp(len(vis))
	case "f":
		m.kindIdx = (m.kindIdx + 1) % len(uninstallKindFilters)
		m.cursor = 0
		m.scroll = 0
	case "/":
		m.searchOn = true
	case "space", "x":
		if m.cursor >= 0 && m.cursor < len(vis) {
			it := vis[m.cursor]
			if it.Protected {
				m.notice = "Protected: " + it.ProtectReason
			} else {
				m.selected[it.ID] = !m.selected[it.ID]
			}
		}
	case "enter":
		selCount, _ := m.selectedStats()
		if selCount == 0 {
			m.notice = "Select at least one item (space), or press esc to cancel."
			return m, nil
		}
		m.confirmed = true
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m *uninstallPickerModel) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	p := m.pal
	vis := m.visible()
	m.clamp(len(vis))
	selCount, selBytes := m.selectedStats()

	var b strings.Builder
	b.WriteString(p.Title(fmt.Sprintf("Select software to uninstall (%d selected · %s)", selCount, formatBytes(selBytes))))
	b.WriteString(p.Muted(fmt.Sprintf(" · kind:%s · %d/%d", uninstallKindFilters[m.kindIdx], len(vis), len(m.all))))
	b.WriteByte('\n')

	if m.searchOn {
		b.WriteString(p.Accent("  / " + m.searchStr + "▌"))
		b.WriteString(p.Muted("  (enter done · esc clear)"))
		b.WriteByte('\n')
	} else if m.searchStr != "" {
		b.WriteString(p.Muted(fmt.Sprintf("  search: %q  (/ edit · esc clear)", m.searchStr)))
		b.WriteByte('\n')
	}

	if len(vis) == 0 {
		b.WriteString(p.Muted("  (no matching software)"))
		b.WriteByte('\n')
	} else {
		end := m.scroll + uninstallPickerPageSize
		if end > len(vis) {
			end = len(vis)
		}
		for i := m.scroll; i < end; i++ {
			it := vis[i]
			cursor := "  "
			if i == m.cursor {
				cursor = p.Accent("▸ ")
			}
			var box string
			switch {
			case it.Protected:
				box = p.Warn("⊘  ")
			case m.selected[it.ID]:
				box = p.Danger("[x]")
			default:
				box = p.Muted("[ ]")
			}
			name := it.Name
			if i == m.cursor {
				name = p.Bold(name)
			}
			var tags []string
			if it.Running {
				tags = append(tags, p.Ok("running"))
			}
			if it.Protected {
				tags = append(tags, p.Warn("protected"))
			}
			tagStr := ""
			if len(tags) > 0 {
				tagStr = "  " + p.Muted("[") + strings.Join(tags, p.Muted(", ")) + p.Muted("]")
			}
			b.WriteString(fmt.Sprintf("  %s%s %s  %s  %s  %s%s\n",
				cursor,
				box,
				p.Bold(fmt.Sprintf("%9s", formatBytes(it.TotalBytes))),
				p.Muted(fmt.Sprintf("%-8s", formatRelativeLastUsed(it.LastUsedAt, m.now))),
				p.Muted(fmt.Sprintf("%-12s", string(it.Kind))),
				name,
				tagStr,
			))
		}
		if len(vis) > uninstallPickerPageSize {
			b.WriteString(p.Muted(fmt.Sprintf("  showing %d-%d of %d · ↑↓/pgup/pgdn scroll\n", m.scroll+1, end, len(vis))))
		}
	}
	if m.notice != "" {
		b.WriteString(p.Warn("  " + m.notice))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(p.Muted("↑↓ move · space select · / search · f kind · enter review · esc cancel"))
	return tea.NewView(b.String())
}

func runInlineUninstallPicker(ctx context.Context, in io.Reader, out io.Writer, inv *apps.Inventory, nowFn func() time.Time, pal cliPalette) ([]string, bool, error) {
	model := newUninstallPickerModel(inv, nowFn, pal)
	if len(model.all) == 0 {
		return nil, false, nil
	}
	prog := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out))
	finalModel, err := prog.Run()
	if err != nil {
		if errors.Is(err, tea.ErrInterrupted) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if fm, ok := finalModel.(*uninstallPickerModel); ok {
		ids := fm.selectedIDs()
		return ids, fm.confirmed && len(ids) > 0, nil
	}
	ids := model.selectedIDs()
	return ids, model.confirmed && len(ids) > 0, nil
}

// inlineConfirmModel is a minimal 1-keypress inline confirmation prompt.
type inlineConfirmModel struct {
	prompt    string
	pal       cliPalette
	confirmed bool
	done      bool
}

func (m *inlineConfirmModel) Init() tea.Cmd { return nil }

func (m *inlineConfirmModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "y", "Y":
		m.confirmed = true
		m.done = true
		return m, tea.Quit
	case "n", "N", "esc", "q", "ctrl+c", "enter":
		m.confirmed = false
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m *inlineConfirmModel) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	return tea.NewView(m.pal.Warn(m.prompt) + " " + m.pal.Muted("[y/N]"))
}

func runInlineUninstallConfirm(ctx context.Context, in io.Reader, out io.Writer, plan *apps.UninstallPlan, pal cliPalette) (bool, error) {
	mode := "move to Trash"
	if plan.Permanent {
		mode = "PERMANENTLY remove"
	}
	prompt := fmt.Sprintf("Proceed to uninstall %d item(s) (%s, %s)?",
		plan.AllowedItems, formatBytes(plan.EstimatedBytes), mode)
	model := &inlineConfirmModel{prompt: prompt, pal: pal}
	prog := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out))
	finalModel, err := prog.Run()
	if err != nil {
		if errors.Is(err, tea.ErrInterrupted) {
			return false, nil
		}
		return false, err
	}
	if fm, ok := finalModel.(*inlineConfirmModel); ok {
		return fm.confirmed, nil
	}
	return model.confirmed, nil
}
