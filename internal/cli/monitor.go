package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/monitor"
)

type monitorDiagnostic struct {
	Subsystem  string `json:"subsystem"`
	Status     string `json:"status"`
	Diagnostic string `json:"diagnostic"`
}

// monitorOutput embeds the shared core Snapshot so its JSON fields appear at
// the top level, with honest degraded diagnostics alongside.
type monitorOutput struct {
	monitor.Snapshot
	Degraded    bool                `json:"degraded"`
	Diagnostics []monitorDiagnostic `json:"diagnostics"`
}

func toMonitorOutput(snap monitor.Snapshot) monitorOutput {
	diags := make([]monitorDiagnostic, 0)
	add := func(subsystem string, status monitor.CapabilityStatus, diagnostic string) {
		if status == monitor.StatusAvailable && diagnostic == "" {
			return
		}
		if status == "" && diagnostic == "" {
			return
		}
		msg := diagnostic
		if msg == "" {
			msg = fmt.Sprintf("capability status is %s", status)
		}
		diags = append(diags, monitorDiagnostic{
			Subsystem:  subsystem,
			Status:     string(status),
			Diagnostic: msg,
		})
	}
	add("host", snap.Host.Status, snap.Host.Diagnostic)
	add("cpu", snap.CPU.Status, snap.CPU.Diagnostic)
	add("cpu.per_core", snap.CPU.PerCoreStatus, "")
	add("cpu.split", snap.CPU.SplitStatus, "")
	add("cpu.temperature", snap.CPU.TempStatus, "")
	add("gpu", snap.GPU.Status, snap.GPU.Diagnostic)
	add("memory", snap.Memory.Status, snap.Memory.Diagnostic)
	add("disk", snap.Disk.Status, snap.Disk.Diagnostic)
	add("network", snap.Network.Status, snap.Network.Diagnostic)
	add("thermal", snap.Thermal.Status, snap.Thermal.Diagnostic)
	add("bluetooth", snap.Bluetooth.Status, snap.Bluetooth.Diagnostic)
	add("top_processes", snap.TopProcesses.Status, snap.TopProcesses.Diagnostic)
	add("media", snap.Media.Status, snap.Media.Diagnostic)
	add("maintenance", snap.Maintenance.Status, snap.Maintenance.Diagnostic)
	if len(snap.Health.DegradedInputs) > 0 {
		add("health", monitor.StatusDegraded, "health inputs not measured: "+strings.Join(snap.Health.DegradedInputs, ", "))
	}
	return monitorOutput{Snapshot: snap, Degraded: len(diags) > 0, Diagnostics: diags}
}

func (s *cliState) monitorInstance() (*monitor.Monitor, func(), error) {
	if s.opts.Monitor != nil {
		return s.opts.Monitor, func() {}, nil
	}
	stHandle, _, err := s.openExistingStore()
	if err != nil {
		return nil, nil, err
	}
	var opts []monitor.Option
	if stHandle != nil {
		opts = append(opts, monitor.WithStore(stHandle))
	}
	mon := monitor.New(opts...)
	cleanup := func() {
		if stHandle != nil {
			_ = stHandle.Close()
		}
	}
	return mon, cleanup, nil
}

func newMonitorCommand(st *cliState) *cobra.Command {
	var watch, verbose bool
	var interval time.Duration

	cmd := &cobra.Command{
		Use:   "monitor",
		Short: "System telemetry snapshot (CPU, GPU, memory, disk, network, thermal, processes)",
		Long: `Monitor consumes internal/monitor (C5). One snapshot is collected by default;
with --watch snapshots refresh every --interval until cancelled (SIGINT/SIGTERM).
Degraded or unavailable subsystems are reported explicitly with diagnostics (C7).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if interval < 0 {
				return fmt.Errorf("%w: %s", monitor.ErrInvalidInterval, interval)
			}
			if interval == 0 {
				interval = monitor.DefaultWatchInterval
			}
			ctx := cmd.Context()
			mon, cleanup, err := st.monitorInstance()
			if err != nil {
				return err
			}
			defer cleanup()

			if !watch {
				snap, err := mon.Sample(ctx)
				if err != nil {
					if errors.Is(err, context.Canceled) {
						return nil
					}
					return err
				}
				return writeMonitorTick(st, snap, false, false, verbose)
			}

			ch, err := mon.Watch(ctx, interval)
			if err != nil {
				return err
			}
			first := true
			for snap := range ch {
				if err := writeMonitorTick(st, snap, true, !first, verbose); err != nil {
					return err
				}
				first = false
			}
			if err := ctx.Err(); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&watch, "watch", false, "Stream snapshots until interrupted")
	cmd.Flags().DurationVar(&interval, "interval", monitor.DefaultWatchInterval, "Refresh interval for --watch (e.g. 2s)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Show detailed per-subsystem capability diagnostics")
	return cmd
}

func writeMonitorTick(st *cliState, snap monitor.Snapshot, watching, separate, verbose bool) error {
	out := toMonitorOutput(snap)
	if st.jsonOutput {
		return writeJSON(st.out(), out)
	}
	if watching && isTerminal(st.opts.Out) && !strings.EqualFold(st.getenv("TERM"), "dumb") {
		// In interactive --watch mode, clear and redraw in-place like top/watch.
		_, _ = io.WriteString(st.out(), "\x1b[H\x1b[2J")
	} else if separate {
		writeLine(st.out(), "")
	}
	writeMonitorHuman(st.out(), out, verbose, st.palette())
	if watching && isTerminal(st.opts.Out) {
		writeLine(st.out(), "%s", st.palette().Muted("watching · press Ctrl+C to exit"))
	}
	return nil
}

func writeMonitorHuman(out io.Writer, res monitorOutput, verbose bool, pal cliPalette) {
	label := func(s string) string {
		return pal.Muted(fmt.Sprintf("%-12s", s))
	}
	statusTag := func(status monitor.CapabilityStatus) string {
		if status == monitor.StatusAvailable {
			return ""
		}
		if status == "" {
			return ""
		}
		return " " + pal.DiagLevel(string(status))
	}

	writeLine(out, "%s", pal.Title(fmt.Sprintf("ddup monitor — %s (%s)", res.Timestamp.Format(time.RFC3339), res.Host.Hostname)))

	healthStr := fmt.Sprintf("%d/100 (%s)", res.Health.Score, res.Health.Tier)
	switch {
	case res.Health.Score >= 80:
		healthStr = pal.Ok(healthStr)
	case res.Health.Score >= 60:
		healthStr = pal.Warn(healthStr)
	default:
		healthStr = pal.Danger(healthStr)
	}
	writeLine(out, "  %s %s", label("health:"), healthStr)

	if res.CPU.UsageAvailable {
		meter := ""
		if pal.enabled {
			meter = pal.Meter(res.CPU.UsagePercent, 10) + " "
		}
		writeLine(out, "  %s %s%.1f%% %s%s",
			label("cpu:"), meter, res.CPU.UsagePercent,
			pal.Muted(fmt.Sprintf("(load %.2f %.2f %.2f)", res.CPU.LoadAvg[0], res.CPU.LoadAvg[1], res.CPU.LoadAvg[2])),
			statusTag(res.CPU.Status))
	} else {
		writeLine(out, "  %s %s%s", label("cpu:"), pal.Muted("unavailable"), statusTag(res.CPU.Status))
	}

	memMeter := ""
	if pal.enabled && res.Memory.TotalBytes > 0 {
		memMeter = pal.Meter(res.Memory.UsedPercent, 10) + " "
	}
	memLine := fmt.Sprintf("%s%.1f%% used %s",
		memMeter, res.Memory.UsedPercent,
		pal.Muted(fmt.Sprintf("(%s / %s)", formatBytes(int64(res.Memory.UsedBytes)), formatBytes(int64(res.Memory.TotalBytes)))))
	if res.Memory.PressureLevel != "" {
		memLine += " " + pal.Muted("· pressure "+res.Memory.PressureLevel)
	}
	writeLine(out, "  %s %s%s", label("memory:"), memLine, statusTag(res.Memory.Status))

	diskMeter := ""
	if pal.enabled && res.Disk.TotalBytes > 0 {
		diskMeter = pal.Meter(res.Disk.UsedPercent, 10) + " "
	}
	diskLabel := "disk:"
	if res.Disk.MountPoint != "" {
		diskLabel = fmt.Sprintf("disk (%s):", res.Disk.MountPoint)
	}
	writeLine(out, "  %s %s%.1f%% used %s%s",
		label(diskLabel), diskMeter, res.Disk.UsedPercent,
		pal.Muted(fmt.Sprintf("(%s / %s)", formatBytes(int64(res.Disk.UsedBytes)), formatBytes(int64(res.Disk.TotalBytes)))),
		statusTag(res.Disk.Status))

	writeLine(out, "  %s %s ↓ %s  ↑ %s%s",
		label("network:"), res.Network.ActiveInterface,
		formatRate(res.Network.RxBytesPerSec), formatRate(res.Network.TxBytesPerSec),
		statusTag(res.Network.Status))

	thermal := res.Thermal.ThermalLevel
	if thermal == "" {
		thermal = "unknown"
	}
	if res.Thermal.TempCelsius != nil {
		thermal += fmt.Sprintf(" · %.1f°C", *res.Thermal.TempCelsius)
	}
	if res.Thermal.FanRPM != nil {
		thermal += fmt.Sprintf(" · fan %d rpm", *res.Thermal.FanRPM)
	}
	writeLine(out, "  %s %s%s", label("thermal:"), thermal, statusTag(res.Thermal.Status))

	if res.GPU.Name != "" || res.GPU.Status != monitor.StatusAvailable {
		gpuName := res.GPU.Name
		if gpuName == "" {
			gpuName = "unknown"
		}
		writeLine(out, "  %s %s%s", label("gpu:"), gpuName, statusTag(res.GPU.Status))
	}
	writeLine(out, "  %s %d device(s)%s", label("bluetooth:"), len(res.Bluetooth.Devices), statusTag(res.Bluetooth.Status))
	if len(res.TopProcesses.ByCPU) > 0 {
		limit := len(res.TopProcesses.ByCPU)
		if limit > 3 {
			limit = 3
		}
		parts := make([]string, 0, limit)
		for _, p := range res.TopProcesses.ByCPU[:limit] {
			parts = append(parts, fmt.Sprintf("%s %.1f%%", shortProcessName(p.Name), p.CPUPercent))
		}
		writeLine(out, "  %s %s", label("top cpu:"), strings.Join(parts, pal.Muted(" · ")))
	}
	if len(res.TopProcesses.ByMemory) > 0 {
		limit := len(res.TopProcesses.ByMemory)
		if limit > 3 {
			limit = 3
		}
		parts := make([]string, 0, limit)
		for _, p := range res.TopProcesses.ByMemory[:limit] {
			parts = append(parts, fmt.Sprintf("%s %s", shortProcessName(p.Name), formatBytes(int64(p.MemoryBytes))))
		}
		writeLine(out, "  %s %s", label("top mem:"), strings.Join(parts, pal.Muted(" · ")))
	}
	if len(res.TopProcesses.ByCPU) == 0 && len(res.TopProcesses.ByMemory) == 0 {
		writeLine(out, "  %s %d by cpu, %d by memory%s",
			label("processes:"), len(res.TopProcesses.ByCPU), len(res.TopProcesses.ByMemory), statusTag(res.TopProcesses.Status))
	}
	if res.Maintenance.Status != "" {
		writeLine(out, "  %s %d cleaned run(s), %d upgraded%s",
			label("maintenance:"), res.Maintenance.CleanedRuns, res.Maintenance.UpgradedCount, statusTag(res.Maintenance.Status))
	}
	if verbose {
		for _, d := range res.Diagnostics {
			writeLine(out, "  %s %s %s: %s", pal.Warn("!"), pal.DiagLevel(d.Status), d.Subsystem, d.Diagnostic)
		}
		if res.Degraded {
			writeLine(out, "%s", pal.Warn("degraded: one or more subsystems are degraded or unavailable; see diagnostics above"))
		}
	} else if res.Degraded {
		seen := make(map[string]bool)
		var names []string
		for _, d := range res.Diagnostics {
			root := d.Subsystem
			if idx := strings.IndexByte(root, '.'); idx > 0 {
				root = root[:idx]
			}
			if !seen[root] {
				seen[root] = true
				names = append(names, root)
			}
		}
		writeLine(out, "%s", pal.Muted(fmt.Sprintf("degraded: partial telemetry on %s (pass --verbose for details)", strings.Join(names, ", "))))
	}
}

func shortProcessName(name string) string {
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
