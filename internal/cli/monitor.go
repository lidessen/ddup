package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	var watch bool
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
				return writeMonitorTick(st, snap, false)
			}

			ch, err := mon.Watch(ctx, interval)
			if err != nil {
				return err
			}
			first := true
			for snap := range ch {
				if err := writeMonitorTick(st, snap, !first); err != nil {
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
	return cmd
}

func writeMonitorTick(st *cliState, snap monitor.Snapshot, separate bool) error {
	out := toMonitorOutput(snap)
	if st.jsonOutput {
		return writeJSON(st.out(), out)
	}
	if separate {
		writeLine(st.out(), "")
	}
	writeMonitorHuman(st.out(), out)
	return nil
}

func writeMonitorHuman(out io.Writer, res monitorOutput) {
	writeLine(out, "ddup monitor — %s (%s)", res.Timestamp.Format(time.RFC3339), res.Host.Hostname)
	writeLine(out, "health: %d/100 (%s)", res.Health.Score, res.Health.Tier)
	cpu := "cpu: unavailable"
	if res.CPU.UsageAvailable {
		cpu = fmt.Sprintf("cpu: %.1f%% (load %.2f %.2f %.2f)", res.CPU.UsagePercent,
			res.CPU.LoadAvg[0], res.CPU.LoadAvg[1], res.CPU.LoadAvg[2])
	}
	writeLine(out, "%s [%s]", cpu, res.CPU.Status)
	writeLine(out, "memory: %.1f%% used (%d/%d bytes) [%s]", res.Memory.UsedPercent, res.Memory.UsedBytes, res.Memory.TotalBytes, res.Memory.Status)
	writeLine(out, "disk %s: %.1f%% used (%d/%d bytes) [%s]", res.Disk.MountPoint, res.Disk.UsedPercent, res.Disk.UsedBytes, res.Disk.TotalBytes, res.Disk.Status)
	writeLine(out, "network: %s rx %.0f B/s tx %.0f B/s [%s]", res.Network.ActiveInterface, res.Network.RxBytesPerSec, res.Network.TxBytesPerSec, res.Network.Status)
	writeLine(out, "thermal: %s [%s]", res.Thermal.ThermalLevel, res.Thermal.Status)
	writeLine(out, "gpu: %s [%s]", res.GPU.Name, res.GPU.Status)
	writeLine(out, "bluetooth: %d device(s) [%s]", len(res.Bluetooth.Devices), res.Bluetooth.Status)
	writeLine(out, "top processes: %d by cpu, %d by memory [%s]", len(res.TopProcesses.ByCPU), len(res.TopProcesses.ByMemory), res.TopProcesses.Status)
	if res.Maintenance.Status != "" {
		writeLine(out, "maintenance: %d cleaned run(s), %d upgraded [%s]", res.Maintenance.CleanedRuns, res.Maintenance.UpgradedCount, res.Maintenance.Status)
	}
	for _, d := range res.Diagnostics {
		writeLine(out, "  ! [%s] %s: %s", d.Status, d.Subsystem, d.Diagnostic)
	}
	if res.Degraded {
		writeLine(out, "degraded: one or more subsystems are degraded or unavailable; see diagnostics above")
	}
}
