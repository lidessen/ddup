package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/lidessen/ddup/internal/registry"
)

type tabID int

const (
	tabOverview tabID = iota
	tabCleanup
	tabUpgrades
	tabRegistry
	tabHistory
	tabDisk
	tabApps
	tabCount
)

var tabTitles = [tabCount]string{
	"Overview",
	"Cleanup",
	"Upgrades",
	"Registry",
	"History",
	"Disk",
	"Apps",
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
	exec *executionScope

	width  int
	height int
	scr    uv.ScreenBuffer

	activeTab tabID
	tabs      [tabCount]component

	dialog dialog

	quitting bool

	overviewTickGen       int
	overviewTickScheduled bool

	awakeMu     sync.Mutex
	awakeClosed bool
	releaseErr  error
	status      string
	statusErr   bool
}

// NewModel constructs the top-level TUI model from opts.
func NewModel(ctx context.Context, opts Options) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = opts.withDefaults()
	exec := newExecutionScope(ctx)
	m := &Model{
		opts:   opts,
		ctx:    ctx,
		th:     styles,
		exec:   exec,
		width:  defaultWidth,
		height: defaultHeight,
		scr:    uv.NewScreenBuffer(defaultWidth, defaultHeight),
	}
	m.tabs[tabOverview] = newOverviewTab(ctx, opts)
	m.tabs[tabCleanup] = newMutationTab(ctx, opts, registry.KindCleanup, exec)
	m.tabs[tabUpgrades] = newMutationTab(ctx, opts, registry.KindUpgrade, exec)
	m.tabs[tabRegistry] = newRegistryTab(opts)
	m.tabs[tabHistory] = newHistoryTab(ctx, opts)
	m.tabs[tabDisk] = newDiskTab(ctx, opts)
	m.tabs[tabApps] = newAppsTab(ctx, opts, exec)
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
		if cd, ok := m.dialog.(*confirmDialog); ok {
			cd.bounds = uv.Rect(0, 0, m.width, m.height)
		}
		cmd := m.forwardAll(msg)
		var tick tea.Cmd
		if m.activeTab == tabOverview && !m.quitting && m.opts.Monitor != nil &&
			!m.overviewTickScheduled && msg.Width > 0 && msg.Height > 0 {
			m.overviewTickScheduled = true
			tick = m.scheduleOverviewTick()
		}
		return m, tea.Batch(cmd, tick)
	case overviewTickMsg:
		return m, m.handleOverviewTick(msg)
	case detailRequestMsg:
		m.dialog = &detailDialog{title: msg.title, lines: msg.lines}
		return m, nil
	case confirmRequestMsg:
		m.dialog = &confirmDialog{
			title:        msg.title,
			summary:      msg.summary,
			warning:      msg.warning,
			lines:        msg.lines,
			confirmLabel: msg.confirmLabel,
			danger:       msg.danger,
			action:       msg.action,
			bounds:       uv.Rect(0, 0, m.width, m.height),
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

// scheduleOverviewTick starts the next periodic telemetry tick for Overview.
// Each tick carries the generation it was scheduled with, so a stale tick that
// resolves after leaving the tab or quitting can never reschedule itself.
func (m *Model) scheduleOverviewTick() tea.Cmd {
	if m.opts.Monitor == nil {
		return nil
	}
	m.overviewTickGen++
	gen := m.overviewTickGen
	return tea.Tick(overviewTickInterval, func(at time.Time) tea.Msg {
		return overviewTickMsg{gen: gen, at: at}
	})
}

func (m *Model) handleOverviewTick(msg overviewTickMsg) tea.Cmd {
	if msg.gen == 0 || msg.gen != m.overviewTickGen || m.quitting ||
		m.activeTab != tabOverview || m.opts.Monitor == nil {
		return nil
	}
	ov, ok := m.tabs[tabOverview].(*overviewTab)
	if !ok {
		return nil
	}
	sample := ov.Update(msg)
	next := m.scheduleOverviewTick()
	return tea.Batch(sample, next)
}

type activatableTab interface {
	onActivate() tea.Cmd
}

func (m *Model) setActiveTab(idx tabID) tea.Cmd {
	if idx < 0 || idx >= tabCount {
		return nil
	}
	prev := m.activeTab
	m.activeTab = idx
	if prev != idx && prev == tabOverview {
		m.overviewTickGen++
		m.overviewTickScheduled = false
	}
	var cmds []tea.Cmd
	if idx == tabOverview && !m.quitting && m.opts.Monitor != nil && !m.overviewTickScheduled {
		m.overviewTickScheduled = true
		if c := m.scheduleOverviewTick(); c != nil {
			cmds = append(cmds, c)
		}
	}
	if at, ok := m.tabs[idx].(activatableTab); ok {
		if c := at.onActivate(); c != nil {
			cmds = append(cmds, c)
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Ctrl+C always quits, even from a modal or a text input.
	if key == "ctrl+c" {
		m.quit()
		return m, tea.Quit
	}

	if m.dialog != nil {
		if cd, ok := m.dialog.(*confirmDialog); ok {
			cd.bounds = uv.Rect(0, 0, m.width, m.height)
		}
		closed, cmd := m.dialog.Update(msg)
		if closed {
			m.dialog = nil
		}
		return m, cmd
	}

	// While a tab is capturing text (for example fuzzy search input), every
	// key except Ctrl+C belongs to the input, never to global hotkeys.
	if m.activeTabCapturesText() {
		return m, m.tabs[m.activeTab].Update(msg)
	}

	switch key {
	case "q":
		m.quit()
		return m, tea.Quit
	case "tab":
		return m, m.setActiveTab((m.activeTab + 1) % tabCount)
	case "shift+tab":
		return m, m.setActiveTab((m.activeTab + tabCount - 1) % tabCount)
	case "1", "2", "3", "4", "5", "6", "7":
		idx := tabID(int(key[0] - '1'))
		if idx >= 0 && idx < tabCount {
			return m, m.setActiveTab(idx)
		}
		return m, nil
	}

	if m.activeTab >= 0 && int(m.activeTab) < len(m.tabs) && m.tabs[m.activeTab] != nil {
		return m, m.tabs[m.activeTab].Update(msg)
	}
	return m, nil
}

// textInputCapture is implemented by tabs that temporarily own raw key input
// (such as fuzzy search) so global hotkeys do not steal typed characters.
type textInputCapture interface {
	CapturesTextInput() bool
}

func (m *Model) activeTabCapturesText() bool {
	if m.activeTab < 0 || int(m.activeTab) >= len(m.tabs) || m.tabs[m.activeTab] == nil {
		return false
	}
	ti, ok := m.tabs[m.activeTab].(textInputCapture)
	return ok && ti.CapturesTextInput()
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

// quit stops background work without blocking Bubble Tea's Update loop. Keep
// Awake teardown runs in Shutdown, which Run defers until after the program
// loop has returned.
func (m *Model) quit() {
	m.quitting = true
	m.overviewTickScheduled = false
	m.overviewTickGen++
	m.exec.cancelNow()
}

// releaseAwake stops any active Keep Awake assertion exactly once.
func (m *Model) releaseAwake() error {
	m.awakeMu.Lock()
	defer m.awakeMu.Unlock()
	if m.awakeClosed {
		return m.releaseErr
	}
	m.awakeClosed = true
	if m.opts.Awake == nil {
		return nil
	}
	if err := m.opts.Awake.Stop(); err != nil {
		m.releaseErr = err
		m.status = "keep awake release failed: " + err.Error()
		m.statusErr = true
	}
	return m.releaseErr
}

// Shutdown waits for in-flight executions to finish their audit write and
// lock cleanup, then releases Keep Awake. Any audit, lock release, or other
// execution failure recorded during shutdown is joined with any Keep Awake
// error so a failed write never returns nil. It is idempotent; Run defers it
// so it executes on normal quit, Ctrl+C, and program errors alike.
func (m *Model) Shutdown() error {
	m.quitting = true
	m.overviewTickScheduled = false
	m.overviewTickGen++
	execErr := m.exec.shutdown()
	return errors.Join(execErr, m.releaseAwake())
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
		brandLabel := " DDUP "
		if m.opts.Version != "" {
			brandLabel = " DDUP " + m.opts.Version + " "
		}
		left := m.th.brand.Render(brandLabel) +
			m.th.muted.Render(" · config: ") + m.configLabel()
		right := ""
		if ov, ok := m.tabs[tabOverview].(*overviewTab); ok && ov.awakeKnown && ov.awakeStatus.Active {
			right = m.th.success.Render("AWAKE") + "  "
		}
		right += m.th.muted.Render(itoa(int(m.activeTab)+1) + "/" + itoa(int(tabCount)))
		drawLine(m.scr, 0, 0, m.width, left)
		if rw := ansi.StringWidth(right); rw > 0 && m.width-rw > 20 {
			drawLine(m.scr, m.width-rw, 0, rw, right)
		}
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
	// Status row / bottom divider and key-hint row.
	if m.height >= 4 {
		statusRow := m.height - 2
		if m.status != "" {
			style := m.th.muted
			if m.statusErr {
				style = m.th.danger
			}
			drawLine(m.scr, 0, statusRow, m.width, style.Render(truncate(m.status, m.width)))
		} else {
			drawDividerWithLabel(m.scr, 0, statusRow, m.width, m.contextSummary(), m.th)
		}
	}
	if m.height >= 1 {
		hints := ""
		if m.dialog != nil {
			hints = m.dialog.Hints() + " · ctrl+c: quit"
		} else if m.activeTab >= 0 && int(m.activeTab) < len(m.tabs) && m.tabs[m.activeTab] != nil {
			hints = m.tabs[m.activeTab].KeyHints() + " · tab/1-7: switch · q: quit"
		}
		drawLine(m.scr, 0, m.height-1, m.width, renderKeyHints(hints, m.th))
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
