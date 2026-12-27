package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/registry"
)

// overviewTickInterval is the live telemetry refresh cadence while the
// Overview tab is active.
var overviewTickInterval = 2 * time.Second

type overviewSampleMsg struct {
	snap monitor.Snapshot
	err  error
}

type overviewTickMsg struct {
	gen int
	at  time.Time
}

type overviewScanResultMsg struct {
	report *engine.ScanReport
	err    error
}

type awakeStatusMsg struct {
	status awake.Status
	err    error
}

type awakeToggledMsg struct {
	status         awake.Status
	err            error
	preventDisplay bool
}

// overviewTab is the landing tab: host telemetry, maintenance totals,
// keep-awake control, and registry/config summary.
type overviewTab struct {
	opts Options
	ctx  context.Context
	th   theme

	snap        monitor.Snapshot
	hasSnap     bool
	snapLoading bool
	snapErr     error

	awakeStatus awake.Status
	awakeKnown  bool
	awakeBusy   bool
	awakeErr    error

	scanning   bool
	scanReport *engine.ScanReport
	scanErr    error

	scroll  int
	visible int
}

var _ component = (*overviewTab)(nil)

func newOverviewTab(ctx context.Context, opts Options) *overviewTab {
	return &overviewTab{opts: opts, ctx: ctx, th: styles}
}

func (t *overviewTab) Init() tea.Cmd {
	var cmds []tea.Cmd
	if t.opts.Monitor != nil {
		t.snapLoading = true
		cmds = append(cmds, t.sampleCmd())
	}
	if t.opts.Awake != nil {
		cmds = append(cmds, t.awakeStatusCmd())
	}
	return tea.Batch(cmds...)
}

func (t *overviewTab) sampleCmd() tea.Cmd {
	if t.opts.Monitor == nil {
		return nil
	}
	mon, ctx := t.opts.Monitor, t.ctx
	return func() tea.Msg {
		snap, err := mon.Sample(ctx)
		return overviewSampleMsg{snap: snap, err: err}
	}
}

func (t *overviewTab) awakeStatusCmd() tea.Cmd {
	if t.opts.Awake == nil {
		return nil
	}
	aw := t.opts.Awake
	return func() tea.Msg {
		return awakeStatusMsg{status: aw.Status()}
	}
}

func (t *overviewTab) toggleAwakeCmd(preventDisplay bool) tea.Cmd {
	if t.opts.Awake == nil {
		return nil
	}
	aw, ctx := t.opts.Awake, t.ctx
	return func() tea.Msg {
		st, err := aw.Toggle(ctx, awake.Options{PreventDisplay: preventDisplay})
		return awakeToggledMsg{status: st, err: err, preventDisplay: preventDisplay}
	}
}

func (t *overviewTab) scanAllCmd() tea.Cmd {
	if t.opts.Engine == nil {
		return nil
	}
	eng, ctx := t.opts.Engine, t.ctx
	return func() tea.Msg {
		report, err := eng.Scan(ctx, engine.ScanRequest{
			Kind:            "",
			IncludeDisabled: true,
			UseCache:        false,
		})
		return overviewScanResultMsg{report: report, err: err}
	}
}

func (t *overviewTab) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case overviewSampleMsg:
		t.snapLoading = false
		if msg.err != nil {
			t.snapErr = msg.err
		} else {
			t.snap = msg.snap
			t.hasSnap = true
			t.snapErr = nil
		}
		return nil
	case overviewTickMsg:
		if t.opts.Monitor == nil || t.snapLoading {
			return nil
		}
		t.snapLoading = true
		t.snapErr = nil
		return t.sampleCmd()
	case overviewScanResultMsg:
		t.scanning = false
		if msg.err != nil {
			t.scanErr = msg.err
		} else {
			t.scanReport = msg.report
			t.scanErr = nil
		}
		return nil
	case awakeStatusMsg:
		t.awakeKnown = true
		t.awakeStatus = msg.status
		t.awakeErr = msg.err
		return nil
	case awakeToggledMsg:
		t.awakeBusy = false
		t.awakeKnown = true
		t.awakeStatus = msg.status
		t.awakeErr = msg.err
		return nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "r":
			if t.opts.Monitor != nil {
				t.snapLoading = true
				t.snapErr = nil
				return t.sampleCmd()
			}
		case "s":
			if t.opts.Engine == nil || t.scanning {
				return nil
			}
			t.scanning = true
			t.scanErr = nil
			return t.scanAllCmd()
		case "k":
			if t.opts.Awake != nil {
				t.awakeBusy = true
				t.awakeErr = nil
				return t.toggleAwakeCmd(false)
			}
		case "K":
			if t.opts.Awake != nil {
				t.awakeBusy = true
				t.awakeErr = nil
				return t.toggleAwakeCmd(true)
			}
		case "up":
			t.scroll--
		case "down":
			t.scroll++
		case "pgup", "ctrl+u":
			t.scroll -= t.page()
		case "pgdown", "ctrl+d", "space":
			t.scroll += t.page()
		case "home":
			t.scroll = 0
		case "end":
			t.scroll = len(t.lines())
		}
		t.clampScroll(len(t.lines()))
	}
	return nil
}

func (t *overviewTab) page() int {
	if t.visible > 1 {
		return t.visible - 1
	}
	return 10
}

func (t *overviewTab) clampScroll(total int) {
	if t.scroll < 0 {
		t.scroll = 0
	}
	maxScroll := total - t.visible
	if maxScroll < 0 {
		maxScroll = 0
	}
	if t.scroll > maxScroll {
		t.scroll = maxScroll
	}
}

func (t *overviewTab) KeyHints() string {
	return "r refresh · s scan all · k keep awake · K keep awake+display · ↑↓ scroll"
}

func (t *overviewTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dy() <= 0 {
		return
	}
	t.visible = area.Dy()
	lines := t.lines()
	t.clampScroll(len(lines))
	for row := 0; row < area.Dy(); row++ {
		idx := t.scroll + row
		if idx >= len(lines) {
			break
		}
		line := lines[idx]
		style := t.th.body
		switch {
		case isOverviewSection(line):
			style = t.th.section
		case strings.HasPrefix(line, "  ACTIVE"):
			style = t.th.success
		case strings.HasPrefix(line, "  error:"), strings.HasPrefix(line, "  telemetry error:"),
			strings.HasPrefix(line, "  scan error:"):
			style = t.th.danger
		case strings.HasPrefix(line, "  unsupported"),
			strings.HasPrefix(line, "  processes unavailable"),
			strings.HasPrefix(line, "  processes degraded"):
			style = t.th.warning
		}
		drawLine(scr, area.Min.X, area.Min.Y+row, area.Dx(), style.Render(truncate(line, area.Dx())))
	}
}

func isOverviewSection(line string) bool {
	switch line {
	case "SYSTEM HEALTH", "TOP PROCESSES", "SCAN", "KEEP AWAKE", "REGISTRY & CONFIG":
		return true
	default:
		return false
	}
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func diagSuffix(diag string) string {
	if strings.TrimSpace(diag) == "" {
		return ""
	}
	return " — " + diag
}

// lines builds the full Overview document shown in the scrollable content pane.
func (t *overviewTab) lines() []string {
	cfgLabel := t.opts.ConfigPath
	if cfgLabel == "" {
		cfgLabel = "defaults"
	} else if !t.opts.ConfigExists {
		cfgLabel += " (missing)"
	}
	lines := []string{
		"DDUP " + t.opts.Version + " · config: " + cfgLabel,
	}

	lines = append(lines, "", "SYSTEM HEALTH")
	switch {
	case t.hasSnap:
		s := t.snap
		lines = append(lines, fmt.Sprintf("  health: %d/100 (%s)", s.Health.Score, nonEmpty(s.Health.Tier, "unknown")))
		for _, reason := range s.Health.Reasons {
			lines = append(lines, "    · "+reason)
		}
		lines = append(lines, fmt.Sprintf("  host: %s · %s · %s %s · up %s",
			nonEmpty(s.Host.Hostname, "unknown host"),
			nonEmpty(s.Host.ChipModel, "unknown chip"),
			nonEmpty(s.Host.OSVersion, "unknown OS"),
			nonEmpty(s.Host.Arch, "unknown arch"),
			formatDuration(s.Host.Uptime)))
		if s.Host.Diagnostic != "" {
			lines = append(lines, "    host diagnostic:"+diagSuffix(s.Host.Diagnostic))
		}
		if s.CPU.UsageAvailable {
			lines = append(lines, fmt.Sprintf("  cpu: %.1f%% (user %.1f%% · sys %.1f%%) · load %.2f %.2f %.2f",
				s.CPU.UsagePercent, s.CPU.UserPercent, s.CPU.SystemPercent,
				s.CPU.LoadAvg[0], s.CPU.LoadAvg[1], s.CPU.LoadAvg[2]))
		} else {
			lines = append(lines, "  cpu: unavailable"+diagSuffix(s.CPU.Diagnostic))
		}
		lines = append(lines, fmt.Sprintf("  memory: %s used of %s (%.0f%%) · pressure %s",
			formatBytes(int64(s.Memory.UsedBytes)), formatBytes(int64(s.Memory.TotalBytes)),
			s.Memory.UsedPercent, nonEmpty(s.Memory.PressureLevel, "unknown")))
		if s.Memory.Diagnostic != "" {
			lines = append(lines, "    memory diagnostic:"+diagSuffix(s.Memory.Diagnostic))
		}
		lines = append(lines, fmt.Sprintf("  disk (%s): %s used of %s (%.0f%%)",
			nonEmpty(s.Disk.MountPoint, "/"), formatBytes(int64(s.Disk.UsedBytes)),
			formatBytes(int64(s.Disk.TotalBytes)), s.Disk.UsedPercent))
		if s.Disk.Diagnostic != "" {
			lines = append(lines, "    disk diagnostic:"+diagSuffix(s.Disk.Diagnostic))
		}
		thermal := nonEmpty(s.Thermal.ThermalLevel, "unknown")
		if s.Thermal.TempCelsius != nil {
			thermal += fmt.Sprintf(" · %.1f°C", *s.Thermal.TempCelsius)
		}
		if s.Thermal.FanRPM != nil {
			thermal += fmt.Sprintf(" · fan %d rpm", *s.Thermal.FanRPM)
		}
		if s.Thermal.CPUSpeedLimitPercent != nil {
			thermal += fmt.Sprintf(" · cpu limit %d%%", *s.Thermal.CPUSpeedLimitPercent)
		}
		lines = append(lines, "  thermal: "+thermal)
		if s.Thermal.Diagnostic != "" {
			lines = append(lines, "    thermal diagnostic:"+diagSuffix(s.Thermal.Diagnostic))
		}
		m := s.Maintenance
		switch m.Status {
		case monitor.StatusAvailable:
			lines = append(lines, fmt.Sprintf("  maintenance: cleaned %s across %s · upgraded %s",
				formatBytes(m.CleanedBytes),
				plural(int(m.CleanedRuns), "run", "runs"),
				plural(int(m.UpgradedCount), "item", "items")))
		case monitor.StatusDegraded, monitor.StatusUnavailable:
			lines = append(lines, "  maintenance: "+string(m.Status)+diagSuffix(m.Diagnostic))
		default:
			lines = append(lines, "  maintenance: no data")
			if m.Diagnostic != "" {
				lines = append(lines, "    maintenance diagnostic:"+diagSuffix(m.Diagnostic))
			}
		}
	case t.snapErr != nil:
		lines = append(lines, "  telemetry error: "+t.snapErr.Error())
	case t.snapLoading:
		lines = append(lines, "  sampling telemetry…")
	case t.opts.Monitor == nil:
		lines = append(lines, "  monitor unavailable")
	default:
		lines = append(lines, "  press r to sample telemetry")
	}

	lines = append(lines, "", "TOP PROCESSES")
	lines = t.appendTopProcesses(lines)

	lines = append(lines, "", "SCAN")
	switch {
	case t.opts.Engine == nil:
		lines = append(lines, "  engine unavailable")
	case t.scanning:
		lines = append(lines, "  scanning all entries…")
	case t.scanErr != nil:
		lines = append(lines, "  scan error: "+t.scanErr.Error())
	case t.scanReport != nil:
		lines = append(lines, fmt.Sprintf("  last scan: %s · %s · %s",
			plural(len(t.scanReport.Entries), "entry", "entries"),
			plural(t.scanReport.TotalItems, "item", "items"),
			formatBytes(t.scanReport.TotalBytes)))
	default:
		lines = append(lines, "  press s to scan all entries")
	}

	lines = append(lines, "", "KEEP AWAKE")
	switch {
	case t.opts.Awake == nil:
		lines = append(lines, "  unavailable (no awake manager)")
	case t.awakeErr != nil:
		lines = append(lines, "  error: "+t.awakeErr.Error())
	case t.awakeBusy:
		lines = append(lines, "  working…")
	case !t.awakeKnown:
		lines = append(lines, "  status loading…")
	case t.awakeStatus.Active:
		active := "  ACTIVE"
		if t.awakeStatus.Backend != "" {
			active += " (" + t.awakeStatus.Backend + ")"
		}
		if t.awakeStatus.PreventDisplay {
			active += " · prevents display sleep"
		} else {
			active += " · system sleep only"
		}
		if !t.awakeStatus.StartedAt.IsZero() {
			active += " · since " + formatFullTimestamp(t.awakeStatus.StartedAt)
		}
		if !t.awakeStatus.ExpiresAt.IsZero() {
			active += " · remaining " + formatDuration(t.awakeStatus.Remaining)
		}
		lines = append(lines, active)
	case !t.awakeStatus.Supported && t.awakeStatus.Platform != "":
		lines = append(lines, "  unsupported on "+t.awakeStatus.Platform)
	default:
		inactive := "  inactive"
		if t.awakeStatus.Backend != "" {
			inactive += " (" + t.awakeStatus.Backend + ")"
		}
		lines = append(lines, inactive)
	}
	if t.awakeStatus.Diagnostic != "" && t.awakeErr == nil {
		lines = append(lines, "    diagnostic: "+t.awakeStatus.Diagnostic)
	}
	if t.opts.Awake != nil {
		lines = append(lines, "  keys: k toggle · K toggle with display sleep prevented")
	}

	lines = append(lines, "", "REGISTRY & CONFIG")
	cleanupN, upgradeN := 0, 0
	for _, e := range t.opts.Entries {
		switch e.Kind {
		case registry.KindCleanup:
			cleanupN++
		case registry.KindUpgrade:
			upgradeN++
		}
	}
	lines = append(lines, fmt.Sprintf("  registry: %s · %s · %s",
		plural(cleanupN, "cleanup entry", "cleanup entries"),
		plural(upgradeN, "upgrade entry", "upgrade entries"),
		plural(cleanupN+upgradeN, "total entry", "total entries")))
	lines = append(lines, "  home: "+nonEmpty(t.opts.HomeDir, "—")+" · trash: "+nonEmpty(t.opts.TrashDir, "—"))
	if cfg := t.opts.Config; cfg != nil {
		destructive := "blocked"
		if cfg.Safety.AllowDestructive {
			destructive = "allowed"
		}
		lines = append(lines, fmt.Sprintf("  safety: trash-first %s · destructive %s · max concurrency %d",
			yesNo(cfg.Safety.TrashFirst), destructive, cfg.Safety.MaxConcurrency))
	} else {
		lines = append(lines, "  safety: defaults (trash-first yes · destructive blocked)")
	}
	return lines
}

// appendTopProcesses renders the monitor's Top Processes panel with explicit
// empty and degraded states instead of pretending zero samples are healthy.
func (t *overviewTab) appendTopProcesses(lines []string) []string {
	if !t.hasSnap {
		switch {
		case t.snapErr != nil:
			lines = append(lines, "  no process data (telemetry error)")
		case t.snapLoading:
			lines = append(lines, "  sampling processes…")
		case t.opts.Monitor == nil:
			lines = append(lines, "  monitor unavailable")
		default:
			lines = append(lines, "  no process data yet")
		}
		return lines
	}
	tp := t.snap.TopProcesses
	degraded := tp.Status == monitor.StatusDegraded || tp.Status == monitor.StatusUnavailable
	if degraded || (tp.Status != "" && tp.Status != monitor.StatusAvailable) {
		msg := "  processes " + string(tp.Status)
		if tp.Diagnostic != "" {
			msg += " — " + tp.Diagnostic
		}
		lines = append(lines, msg)
	}
	if len(tp.ByCPU) == 0 && len(tp.ByMemory) == 0 {
		if !degraded {
			lines = append(lines, "  no top process samples available")
		}
		return lines
	}
	lines = append(lines, "  by CPU:")
	if len(tp.ByCPU) == 0 {
		lines = append(lines, "    (none)")
	}
	for _, p := range tp.ByCPU {
		lines = append(lines, fmt.Sprintf("    %s · pid %d · cpu %.1f%% · mem %s",
			nonEmpty(p.Name, "unknown"), p.PID, p.CPUPercent, formatBytes(int64(p.MemoryBytes))))
	}
	lines = append(lines, "  by memory:")
	if len(tp.ByMemory) == 0 {
		lines = append(lines, "    (none)")
	}
	for _, p := range tp.ByMemory {
		lines = append(lines, fmt.Sprintf("    %s · pid %d · mem %s · cpu %.1f%%",
			nonEmpty(p.Name, "unknown"), p.PID, formatBytes(int64(p.MemoryBytes)), p.CPUPercent))
	}
	return lines
}
