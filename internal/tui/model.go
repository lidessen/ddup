package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/registry"
)

type tabID int

const (
	tabOverview tabID = iota
	tabCleanup
	tabUpgrades
	tabRegistry
	tabHistory
	tabCount
)

var tabTitles = [tabCount]string{
	"Overview",
	"Cleanup",
	"Upgrades",
	"Registry",
	"History",
}

const (
	defaultWidth  = 80
	defaultHeight = 24
)

// Model is the single top-level Bubble Tea model. It owns the screen buffer,
// the tab components, and the active modal dialog. All state mutation happens
// inside Update on Bubble Tea's event loop; background work only communicates
// through commands and channels.
type Model struct {
	opts Options
	ctx  context.Context
	th   theme

	width  int
	height int
	scr    uv.ScreenBuffer

	activeTab tabID
	tabs      [tabCount]component

	dialog dialog

	awakeReleased bool
	releaseErr    error
	status        string
	statusErr     bool
}

// NewModel constructs the top-level TUI model from opts.
func NewModel(ctx context.Context, opts Options) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = opts.withDefaults()
	m := &Model{
		opts:   opts,
		ctx:    ctx,
		th:     styles,
		width:  defaultWidth,
		height: defaultHeight,
		scr:    uv.NewScreenBuffer(defaultWidth, defaultHeight),
	}
	m.tabs[tabOverview] = newOverviewTab(ctx, opts)
	m.tabs[tabCleanup] = newMutationTab(ctx, opts, registry.KindCleanup)
	m.tabs[tabUpgrades] = newMutationTab(ctx, opts, registry.KindUpgrade)
	m.tabs[tabRegistry] = newRegistryTab(opts)
	m.tabs[tabHistory] = newHistoryTab(ctx, opts)
	return m
}

// Init primes every tab. Each tab's command results are routed back through
// the root Update and forwarded to the owning tab.
func (m *Model) Init() tea.Cmd {
	cmds := make([]tea.Cmd, 0, tabCount)
	for _, tab := range m.tabs {
		if tab == nil {
			continue
		}
		if cmd := tab.Init(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		return m, m.forwardAll(msg)
	case detailRequestMsg:
		m.dialog = &detailDialog{title: msg.title, lines: msg.lines}
		return m, nil
	case confirmRequestMsg:
		m.dialog = &confirmDialog{
			title:        msg.title,
			lines:        msg.lines,
			confirmLabel: msg.confirmLabel,
			danger:       msg.danger,
			action:       msg.action,
		}
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	default:
		return m, m.forwardAll(msg)
	}
}

func (m *Model) resize(width, height int) {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	m.width = width
	m.height = height
	m.scr.Resize(width, height)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Ctrl+C always quits, even from a modal, and releases Keep Awake.
	if key == "ctrl+c" {
		m.quit()
		return m, tea.Quit
	}

	if m.dialog != nil {
		closed, cmd := m.dialog.Update(msg)
		if closed {
			m.dialog = nil
		}
		return m, cmd
	}

	switch key {
	case "q":
		m.quit()
		return m, tea.Quit
	case "tab":
		m.activeTab = (m.activeTab + 1) % tabCount
		return m, nil
	case "shift+tab":
		m.activeTab = (m.activeTab + tabCount - 1) % tabCount
		return m, nil
	case "1", "2", "3", "4", "5":
		idx := tabID(int(key[0] - '1'))
		if idx >= 0 && idx < tabCount {
			m.activeTab = idx
		}
		return m, nil
	}

	if m.activeTab >= 0 && int(m.activeTab) < len(m.tabs) && m.tabs[m.activeTab] != nil {
		return m, m.tabs[m.activeTab].Update(msg)
	}
	return m, nil
}

// forwardAll delivers a non-key message to every tab so background results
// (scans, executions, history loads) are never lost when the user switches
// tabs mid-flight.
func (m *Model) forwardAll(msg tea.Msg) tea.Cmd {
	cmds := make([]tea.Cmd, 0, tabCount)
	for _, tab := range m.tabs {
		if tab == nil {
			continue
		}
		if cmd := tab.Update(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// quit releases Keep Awake before the program exits.
func (m *Model) quit() {
	m.releaseAwake()
}

func (m *Model) releaseAwake() {
	if m.awakeReleased || m.opts.Awake == nil {
		return
	}
	m.awakeReleased = true
	if err := m.opts.Awake.Stop(); err != nil {
		m.releaseErr = err
		m.status = "keep awake release failed: " + err.Error()
		m.statusErr = true
	}
}

// Shutdown releases Keep Awake and is idempotent. Run calls it after the
// Bubble Tea program returns (including interrupts and errors).
func (m *Model) Shutdown() error {
	m.releaseAwake()
	return m.releaseErr
}

// View implements tea.Model. It redraws the single uv.ScreenBuffer and hands
// the rendered string to Bubble Tea.
func (m *Model) View() tea.View {
	m.draw()
	v := tea.NewView(m.scr.Render())
	v.AltScreen = true
	v.WindowTitle = "DDUP"
	return v
}

func (m *Model) draw() {
	if m.scr.Bounds().Dx() != m.width || m.scr.Bounds().Dy() != m.height {
		m.scr.Resize(m.width, m.height)
	}
	m.scr.Clear()

	// Header row.
	if m.height >= 1 {
		header := m.th.title.Render(" DDUP ") + " " + m.opts.Version + " · config: " + m.configLabel()
		drawLine(m.scr, 0, 0, m.width, header)
	}
	// Tab bar row.
	if m.height >= 2 {
		drawTabs(m.scr, m.width, 1, int(m.activeTab), tabTitles[:], m.th)
	}
	// Active tab content.
	if area, ok := contentRect(m.width, m.height); ok {
		if m.activeTab >= 0 && int(m.activeTab) < len(m.tabs) && m.tabs[m.activeTab] != nil {
			m.tabs[m.activeTab].Draw(m.scr, area)
		}
	}
	// Status row and key-hint row.
	if m.height >= 4 {
		statusRow := m.height - 2
		statusText := m.contextSummary()
		style := m.th.muted
		if m.status != "" {
			statusText = m.status
			style = m.th.muted
			if m.statusErr {
				style = m.th.danger
			}
		}
		drawLine(m.scr, 0, statusRow, m.width, style.Render(truncate(statusText, m.width)))
	}
	if m.height >= 1 {
		hints := ""
		if m.dialog != nil {
			hints = m.dialog.Hints() + " · ctrl+c: quit"
		} else if m.activeTab >= 0 && int(m.activeTab) < len(m.tabs) && m.tabs[m.activeTab] != nil {
			hints = m.tabs[m.activeTab].KeyHints() + " · tab/1-5: switch · q: quit"
		}
		drawLine(m.scr, 0, m.height-1, m.width, m.th.muted.Render(truncate(hints, m.width)))
	}
	// Modal overlay drawn last so it sits on top of everything.
	if m.dialog != nil {
		m.dialog.Draw(m.scr, uv.Rect(0, 0, m.width, m.height))
	}
}

func (m *Model) configLabel() string {
	if m.opts.ConfigPath == "" {
		return "defaults"
	}
	return m.opts.ConfigPath
}

func (m *Model) contextSummary() string {
	parts := []string{"config: " + m.configLabel()}
	if m.opts.StorePath != "" {
		parts = append(parts, "store: "+m.opts.StorePath)
	}
	if m.opts.HomeDir != "" {
		parts = append(parts, "home: "+m.opts.HomeDir)
	}
	return strings.Join(parts, " · ")
}
