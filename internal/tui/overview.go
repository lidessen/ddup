package tui

import (
	"context"
	"fmt"
	"path/filepath"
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
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return
	}
	t.visible = area.Dy()
	if t.scroll == 0 && area.Dx() >= 104 && area.Dy() >= 18 {
		if t.drawTwoColumnCards(scr, area) {
			return
		}
	}
	lines := t.lines()
	t.clampScroll(len(lines))
	for row := 0; row < area.Dy(); row++ {
		idx := t.scroll + row
		if idx >= len(lines) {
			break
		}
		line := lines[idx]
		if isOverviewSection(line) {
			drawSectionRule(scr, area.Min.X, area.Min.Y+row, area.Dx(), line, t.th)
			continue
		}
		drawLine(scr, area.Min.X, area.Min.Y+row, area.Dx(), t.renderOverviewLine(line, false))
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

func (t *overviewTab) renderOverviewLine(line string, compact bool) string {
	trimmed := strings.TrimSpace(line)
	out := line
	if compact {
		out = strings.TrimPrefix(out, " ")
	}
	switch {
	case trimmed == "":
		return ""
	case strings.HasPrefix(line, "  ACTIVE"):
		return t.th.success.Render(out)
	case strings.HasPrefix(line, "  error:"), strings.HasPrefix(line, "  telemetry error:"),
		strings.HasPrefix(line, "  scan error:"):
		return t.th.danger.Render(out)
	case strings.HasPrefix(line, "  unsupported"),
		strings.HasPrefix(line, "  processes unavailable"),
		strings.HasPrefix(line, "  processes degraded"):
		return t.th.warning.Render(out)
	case strings.HasPrefix(line, "    ") && strings.Contains(line, "diagnostic:"):
		return t.th.muted.Render(out)
	case strings.HasPrefix(line, "  keys:"):
		return t.th.muted.Render(out)
	case strings.HasPrefix(line, "  by CPU:"), strings.HasPrefix(line, "  by memory:"):
		return t.th.accent.Render(out)
	}
	// Highlight "  label: value" pairs and threshold-color metric bars.
	if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
		if idx := strings.Index(out, ": "); idx > 0 {
			lbl := out[:idx+1]
			val := out[idx+1:]
			styledVal := val
			switch {
			case strings.HasPrefix(line, "  health:") && t.hasSnap:
				st := t.th.success
				if t.snap.Health.Score < 60 {
					st = t.th.danger
				} else if t.snap.Health.Score < 80 {
					st = t.th.warning
				}
				styledVal = st.Render(val)
			case strings.HasPrefix(line, "  cpu:") && t.hasSnap && t.snap.CPU.UsageAvailable:
				styledVal = t.colorizeMetricBar(val, t.snap.CPU.UsagePercent)
			case strings.HasPrefix(line, "  memory:") && t.hasSnap:
				styledVal = t.colorizeMetricBar(val, t.snap.Memory.UsedPercent)
			case strings.HasPrefix(line, "  disk (") && t.hasSnap:
				styledVal = t.colorizeMetricBar(val, t.snap.Disk.UsedPercent)
			}
			return t.th.muted.Render(lbl) + styledVal
		}
	}
	return t.th.body.Render(out)
}

func (t *overviewTab) colorizeMetricBar(val string, pct float64) string {
	start := strings.IndexAny(val, "█░")
	if start < 0 {
		return val
	}
	end := start
	for end < len(val) {
		r := val[end:]
		if strings.HasPrefix(r, "█") {
			end += len("█")
		} else if strings.HasPrefix(r, "░") {
			end += len("░")
		} else {
			break
		}
	}
	return val[:start] + t.th.percentStyle(pct).Render(val[start:end]) + val[end:]
}

func (t *overviewTab) drawTwoColumnCards(scr uv.ScreenBuffer, area uv.Rectangle) bool {
	dashW := area.Dx()
	if dashW > 144 {
		dashW = 144
	}
	const colGap = 2
	leftW := (dashW - colGap) / 2
	rightW := dashW - colGap - leftW
	if leftW < 48 || rightW < 48 {
		return false
	}

	leftInner := leftW - 2
	rightInner := rightW - 2

	healthRows := t.healthCardLines(leftInner)
	procRows := t.processCardLines(rightInner)
	cfgRows := t.configCardLines(leftInner)
	ctrlRows := t.controlCardLines(rightInner)

	row1H := max(len(healthRows), len(procRows)) + 2
	row2H := max(len(cfgRows), len(ctrlRows)) + 2
	rowGap := 1
	if row1H+rowGap+row2H > area.Dy() {
		rowGap = 0
	}
	if row1H+rowGap+row2H > area.Dy() {
		return false
	}

	xL := area.Min.X
	xR := area.Min.X + leftW + colGap
	y1 := area.Min.Y
	y2 := y1 + row1H + rowGap

	drawBox(scr, uv.Rect(xL, y1, leftW, row1H), "SYSTEM HEALTH", healthRows, t.th.border, t.th.section, t.th.body)
	drawBox(scr, uv.Rect(xR, y1, rightW, row1H), "TOP PROCESSES", procRows, t.th.border, t.th.section, t.th.body)
	drawBox(scr, uv.Rect(xL, y2, leftW, row2H), "REGISTRY & CONFIG", cfgRows, t.th.border, t.th.section, t.th.body)
	drawBox(scr, uv.Rect(xR, y2, rightW, row2H), "KEEP AWAKE & SCAN", ctrlRows, t.th.border, t.th.section, t.th.body)
	return true
}

func (t *overviewTab) cardKV(label, val string) textLine {
	return textLine{
		text:  " " + t.th.muted.Render(fit(label, 10)) + "  " + val,
		style: t.th.body,
	}
}

func (t *overviewTab) healthCardLines(innerW int) []textLine {
	var out []textLine
	switch {
	case t.hasSnap:
		s := t.snap
		scoreStyle := t.th.success
		if s.Health.Score < 60 {
			scoreStyle = t.th.danger
		} else if s.Health.Score < 80 {
			scoreStyle = t.th.warning
		}
		bar := scoreStyle.Render(renderBar(float64(s.Health.Score), 10))
		out = append(out, t.cardKV("Health", bar+"  "+scoreStyle.Render(fmt.Sprintf("%d/100 (%s)", s.Health.Score, nonEmpty(s.Health.Tier, "unknown")))))
		for _, reason := range s.Health.Reasons {
			out = append(out, textLine{text: " " + strings.Repeat(" ", 12) + t.th.warning.Render("· "+reason), style: t.th.body})
		}
		host := strings.TrimSuffix(nonEmpty(s.Host.Hostname, "unknown"), ".local")
		out = append(out, t.cardKV("Host", fmt.Sprintf("%s · %s · %s %s · up %s",
			host,
			nonEmpty(s.Host.ChipModel, "unknown"),
			nonEmpty(s.Host.OSVersion, "unknown"),
			nonEmpty(s.Host.Arch, ""),
			formatDuration(s.Host.Uptime))))
		if s.CPU.UsageAvailable {
			cpuBar := t.th.percentStyle(s.CPU.UsagePercent).Render(renderBar(s.CPU.UsagePercent, 10))
			detail := fmt.Sprintf("%5.1f%%  · load %.2f %.2f %.2f", s.CPU.UsagePercent, s.CPU.LoadAvg[0], s.CPU.LoadAvg[1], s.CPU.LoadAvg[2])
			if s.CPU.SplitStatus == "" || s.CPU.SplitStatus == monitor.StatusAvailable {
				if innerW >= 68 {
					detail = fmt.Sprintf("%5.1f%%  · usr %.0f%% sys %.0f%% · load %.2f %.2f", s.CPU.UsagePercent, s.CPU.UserPercent, s.CPU.SystemPercent, s.CPU.LoadAvg[0], s.CPU.LoadAvg[1])
				}
			}
			out = append(out, t.cardKV("CPU", cpuBar+" "+detail))
		} else {
			out = append(out, t.cardKV("CPU", t.th.warning.Render("unavailable"+diagSuffix(s.CPU.Diagnostic))))
		}
		memBar := t.th.percentStyle(s.Memory.UsedPercent).Render(renderBar(s.Memory.UsedPercent, 10))
		out = append(out, t.cardKV("Memory", fmt.Sprintf("%s %5.0f%%  · %s / %s · %s",
			memBar, s.Memory.UsedPercent,
			formatBytes(int64(s.Memory.UsedBytes)), formatBytes(int64(s.Memory.TotalBytes)),
			nonEmpty(s.Memory.PressureLevel, "unknown"))))
		diskBar := t.th.percentStyle(s.Disk.UsedPercent).Render(renderBar(s.Disk.UsedPercent, 10))
		diskLbl := "Disk (" + nonEmpty(s.Disk.MountPoint, "/") + ")"
		out = append(out, t.cardKV(diskLbl, fmt.Sprintf("%s %5.0f%%  · %s / %s",
			diskBar, s.Disk.UsedPercent,
			formatBytes(int64(s.Disk.UsedBytes)), formatBytes(int64(s.Disk.TotalBytes)))))
		thermal := nonEmpty(s.Thermal.ThermalLevel, "unknown")
		if s.Thermal.TempCelsius != nil {
			thermal += fmt.Sprintf(" · %.1f°C", *s.Thermal.TempCelsius)
		}
		if s.Thermal.FanRPM != nil {
			thermal += fmt.Sprintf(" · fan %d rpm", *s.Thermal.FanRPM)
		}
		if s.Thermal.CPUSpeedLimitPercent != nil {
			thermal += fmt.Sprintf(" · limit %d%%", *s.Thermal.CPUSpeedLimitPercent)
		}
		out = append(out, t.cardKV("Thermal", thermal))
		m := s.Maintenance
		switch m.Status {
		case monitor.StatusAvailable:
			out = append(out, t.cardKV("History", fmt.Sprintf("cleaned %s (%s) · upgraded %s",
				formatBytes(m.CleanedBytes),
				plural(int(m.CleanedRuns), "run", "runs"),
				plural(int(m.UpgradedCount), "item", "items"))))
		case monitor.StatusDegraded, monitor.StatusUnavailable:
			out = append(out, t.cardKV("History", t.th.muted.Render(string(m.Status)+diagSuffix(m.Diagnostic))))
		default:
			out = append(out, t.cardKV("History", t.th.muted.Render("no data")))
		}
	case t.snapErr != nil:
		out = append(out, textLine{text: " " + t.th.danger.Render("telemetry error: "+t.snapErr.Error()), style: t.th.body})
	case t.snapLoading:
		out = append(out, textLine{text: " " + t.th.muted.Render("sampling telemetry…"), style: t.th.body})
	case t.opts.Monitor == nil:
		out = append(out, textLine{text: " " + t.th.muted.Render("monitor unavailable"), style: t.th.body})
	default:
		out = append(out, textLine{text: " " + t.th.muted.Render("press r to sample telemetry"), style: t.th.body})
	}
	return out
}

func shortProcessName(name string) string {
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 && idx+1 < len(name) {
		name = name[idx+1:]
	}
	for _, prefix := range []string{"com.apple.", "org.mozilla.", "com.google.", "com.microsoft."} {
		if strings.HasPrefix(name, prefix) && len(name) > len(prefix)+2 {
			return strings.TrimPrefix(name, prefix)
		}
	}
	return name
}

func (t *overviewTab) processCardLines(innerW int) []textLine {
	var out []textLine
	switch {
	case !t.hasSnap:
		if t.snapErr != nil {
			return []textLine{{text: " " + t.th.muted.Render("unavailable"), style: t.th.body}}
		}
		if t.snapLoading {
			return []textLine{{text: " " + t.th.muted.Render("sampling processes…"), style: t.th.body}}
		}
		return []textLine{{text: " " + t.th.muted.Render("monitor unavailable"), style: t.th.body}}
	}
	p := t.snap.TopProcesses
	if p.Status == monitor.StatusUnavailable {
		return []textLine{{text: " " + t.th.warning.Render("processes unavailable"+diagSuffix(p.Diagnostic)), style: t.th.body}}
	}
	if len(p.ByCPU) == 0 && len(p.ByMemory) == 0 {
		return []textLine{{text: " " + t.th.muted.Render("no top process samples available"), style: t.th.body}}
	}

	// Columns inside card: " " + NAME + " " + PID(6) + " " + COL1(7) + " " + COL2(8) + " "
	const (
		pidW  = 6
		col1W = 7
		col2W = 8
	)
	nameW := innerW - 2 - pidW - 1 - col1W - 1 - col2W - 1
	if nameW < 10 {
		nameW = 10
	}

	limit := 3
	if len(p.ByCPU) > 0 {
		hdr := " " + t.th.accent.Render(fit("By CPU", nameW)) + " " +
			t.th.colHeader.Render(padLeft("PID", pidW)+" "+padLeft("CPU", col1W)+" "+padLeft("MEM", col2W))
		out = append(out, textLine{text: hdr, style: t.th.body})
		for i, proc := range p.ByCPU {
			if i >= limit {
				break
			}
			cpuStr := fmt.Sprintf("%.1f%%", proc.CPUPercent)
			cpuStyled := padLeft(cpuStr, col1W)
			if proc.CPUPercent >= 80 {
				cpuStyled = t.th.danger.Render(cpuStyled)
			} else if proc.CPUPercent >= 30 {
				cpuStyled = t.th.warning.Render(cpuStyled)
			}
			row := " " + fit(shortProcessName(nonEmpty(proc.Name, "unknown")), nameW) + " " +
				t.th.muted.Render(padLeft(itoa(proc.PID), pidW)) + " " +
				cpuStyled + " " +
				t.th.muted.Render(padLeft(formatBytes(int64(proc.MemoryBytes)), col2W))
			out = append(out, textLine{text: row, style: t.th.body})
		}
	}
	if len(p.ByMemory) > 0 {
		if len(out) > 0 {
			out = append(out, textLine{text: "", style: t.th.body})
		}
		hdr := " " + t.th.accent.Render(fit("By Memory", nameW)) + " " +
			t.th.colHeader.Render(padLeft("PID", pidW)+" "+padLeft("MEM", col2W)+" "+padLeft("CPU", col1W))
		out = append(out, textLine{text: hdr, style: t.th.body})
		for i, proc := range p.ByMemory {
			if i >= limit {
				break
			}
			row := " " + fit(shortProcessName(nonEmpty(proc.Name, "unknown")), nameW) + " " +
				t.th.muted.Render(padLeft(itoa(proc.PID), pidW)) + " " +
				t.th.header.Render(padLeft(formatBytes(int64(proc.MemoryBytes)), col2W)) + " " +
				t.th.muted.Render(padLeft(fmt.Sprintf("%.1f%%", proc.CPUPercent), col1W))
			out = append(out, textLine{text: row, style: t.th.body})
		}
	}
	return out
}

func (t *overviewTab) configCardLines(_ int) []textLine {
	cleanupN, upgradeN := 0, 0
	for _, e := range t.opts.Entries {
		switch e.Kind {
		case registry.KindCleanup:
			cleanupN++
		case registry.KindUpgrade:
			upgradeN++
		}
	}
	home := nonEmpty(t.opts.HomeDir, "—")
	trash := nonEmpty(t.opts.TrashDir, "—")
	if t.opts.HomeDir != "" && strings.HasPrefix(trash, t.opts.HomeDir+"/") {
		trash = "~" + strings.TrimPrefix(trash, t.opts.HomeDir)
	}
	safetyLine := "trash-first · destructive blocked"
	if cfg := t.opts.Config; cfg != nil {
		del := "trash-first"
		if !cfg.Safety.TrashFirst {
			del = "permanent"
		}
		destructive := "destructive blocked"
		if cfg.Safety.AllowDestructive {
			destructive = "destructive allowed"
		}
		safetyLine = fmt.Sprintf("%s · %s · %d workers", del, destructive, cfg.Safety.MaxConcurrency)
	}
	return []textLine{
		t.cardKV("Registry", fmt.Sprintf("%d cleanup · %d upgrade · %d total", cleanupN, upgradeN, cleanupN+upgradeN)),
		t.cardKV("Paths", fmt.Sprintf("home %s · trash %s", home, trash)),
		t.cardKV("Safety", safetyLine),
	}
}

func (t *overviewTab) controlCardLines(_ int) []textLine {
	var awakeVal string
	switch {
	case t.opts.Awake == nil:
		awakeVal = t.th.muted.Render("unavailable")
	case t.awakeErr != nil:
		awakeVal = t.th.danger.Render("error: " + t.awakeErr.Error())
	case t.awakeBusy:
		awakeVal = t.th.muted.Render("working…")
	case !t.awakeKnown:
		awakeVal = t.th.muted.Render("loading…")
	case t.awakeStatus.Active:
		active := "ACTIVE"
		if t.awakeStatus.Backend != "" {
			active += " (" + t.awakeStatus.Backend + ")"
		}
		if t.awakeStatus.PreventDisplay {
			active += " · +display"
		} else {
			active += " · system sleep"
		}
		if !t.awakeStatus.ExpiresAt.IsZero() {
			active += " · " + formatDuration(t.awakeStatus.Remaining) + " left"
		}
		awakeVal = t.th.success.Render(active)
	case !t.awakeStatus.Supported && t.awakeStatus.Platform != "":
		awakeVal = t.th.warning.Render("unsupported on " + t.awakeStatus.Platform)
	default:
		inactive := "inactive"
		if t.awakeStatus.Backend != "" {
			inactive += " (" + t.awakeStatus.Backend + ")"
		}
		awakeVal = t.th.muted.Render(inactive)
	}

	var scanVal string
	switch {
	case t.opts.Engine == nil:
		scanVal = t.th.muted.Render("engine unavailable")
	case t.scanning:
		scanVal = t.th.section.Render("scanning all entries…")
	case t.scanErr != nil:
		scanVal = t.th.danger.Render("error: " + t.scanErr.Error())
	case t.scanReport != nil:
		scanVal = fmt.Sprintf("%s · %s · %s",
			plural(len(t.scanReport.Entries), "entry", "entries"),
			plural(t.scanReport.TotalItems, "item", "items"),
			formatBytes(t.scanReport.TotalBytes))
	default:
		scanVal = t.th.muted.Render("press s to scan all entries")
	}

	out := []textLine{t.cardKV("Keep Awake", awakeVal)}
	if t.opts.Awake != nil {
		out = append(out, textLine{text: " " + strings.Repeat(" ", 12) + t.th.muted.Render("k toggle · K +display sleep"), style: t.th.body})
	}
	out = append(out, t.cardKV("Scan", scanVal))
	return out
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

// lines builds the full Overview document shown in the scrollable single-column pane.
func (t *overviewTab) lines() []string {
	var lines []string
	lines = append(lines, "SYSTEM HEALTH")
	lines = append(lines, t.healthSectionLines()...)

	lines = append(lines, "", "TOP PROCESSES")
	lines = append(lines, t.processSectionLines()...)

	lines = append(lines, "", "SCAN")
	lines = append(lines, t.scanSectionLines()...)

	lines = append(lines, "", "KEEP AWAKE")
	lines = append(lines, t.awakeSectionLines()...)

	lines = append(lines, "", "REGISTRY & CONFIG")
	lines = append(lines, t.configSectionLines()...)
	return lines
}

func (t *overviewTab) healthSectionLines() []string {
	var lines []string
	switch {
	case t.hasSnap:
		s := t.snap
		lines = append(lines, fmt.Sprintf("  health: %d/100 (%s)  %s",
			s.Health.Score, nonEmpty(s.Health.Tier, "unknown"), renderBar(float64(s.Health.Score), 10)))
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
			split := ""
			if s.CPU.SplitStatus == "" || s.CPU.SplitStatus == monitor.StatusAvailable {
				split = fmt.Sprintf(" (user %.1f%% · sys %.1f%%)", s.CPU.UserPercent, s.CPU.SystemPercent)
			}
			lines = append(lines, fmt.Sprintf("  cpu: %.1f%% %s%s · load %.2f %.2f %.2f",
				s.CPU.UsagePercent, renderBar(s.CPU.UsagePercent, 10), split,
				s.CPU.LoadAvg[0], s.CPU.LoadAvg[1], s.CPU.LoadAvg[2]))
		} else {
			lines = append(lines, "  cpu: unavailable"+diagSuffix(s.CPU.Diagnostic))
		}
		lines = append(lines, fmt.Sprintf("  memory: %s used of %s (%.0f%%) %s · pressure %s",
			formatBytes(int64(s.Memory.UsedBytes)), formatBytes(int64(s.Memory.TotalBytes)),
			s.Memory.UsedPercent, renderBar(s.Memory.UsedPercent, 10), nonEmpty(s.Memory.PressureLevel, "unknown")))
		if s.Memory.Diagnostic != "" {
			lines = append(lines, "    memory diagnostic:"+diagSuffix(s.Memory.Diagnostic))
		}
		lines = append(lines, fmt.Sprintf("  disk (%s): %s used of %s (%.0f%%) %s",
			nonEmpty(s.Disk.MountPoint, "/"), formatBytes(int64(s.Disk.UsedBytes)),
			formatBytes(int64(s.Disk.TotalBytes)), s.Disk.UsedPercent, renderBar(s.Disk.UsedPercent, 10)))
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
	return lines
}

func (t *overviewTab) processSectionLines() []string {
	return t.appendTopProcesses(nil)
}

func (t *overviewTab) scanSectionLines() []string {
	switch {
	case t.opts.Engine == nil:
		return []string{"  engine unavailable"}
	case t.scanning:
		return []string{"  scanning all entries…"}
	case t.scanErr != nil:
		return []string{"  scan error: " + t.scanErr.Error()}
	case t.scanReport != nil:
		return []string{fmt.Sprintf("  last scan: %s · %s · %s",
			plural(len(t.scanReport.Entries), "entry", "entries"),
			plural(t.scanReport.TotalItems, "item", "items"),
			formatBytes(t.scanReport.TotalBytes))}
	default:
		return []string{"  press s to scan all entries"}
	}
}

func (t *overviewTab) awakeSectionLines() []string {
	var lines []string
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
		lines = append(lines, "  keys: k toggle · K +display sleep")
	}
	return lines
}

func (t *overviewTab) configSectionLines() []string {
	var lines []string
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
			shortProcName(p.Name), p.PID, p.CPUPercent, formatBytes(int64(p.MemoryBytes))))
	}
	lines = append(lines, "  by memory:")
	if len(tp.ByMemory) == 0 {
		lines = append(lines, "    (none)")
	}
	for _, p := range tp.ByMemory {
		lines = append(lines, fmt.Sprintf("    %s · pid %d · mem %s · cpu %.1f%%",
			shortProcName(p.Name), p.PID, formatBytes(int64(p.MemoryBytes)), p.CPUPercent))
	}
	return lines
}

func shortProcName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "unknown"
	}
	if strings.Contains(name, "/") {
		if base := filepath.Base(name); base != "" && base != "." && base != "/" {
			return base
		}
	}
	return name
}
