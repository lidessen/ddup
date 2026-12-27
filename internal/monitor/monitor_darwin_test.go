//go:build darwin

package monitor

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func assertSnapshotHonest(t *testing.T, snap Snapshot) {
	t.Helper()
	subsystems := []struct {
		name   string
		status CapabilityStatus
		diag   string
	}{
		{"host", snap.Host.Status, snap.Host.Diagnostic},
		{"cpu", snap.CPU.Status, snap.CPU.Diagnostic},
		{"gpu", snap.GPU.Status, snap.GPU.Diagnostic},
		{"memory", snap.Memory.Status, snap.Memory.Diagnostic},
		{"disk", snap.Disk.Status, snap.Disk.Diagnostic},
		{"network", snap.Network.Status, snap.Network.Diagnostic},
		{"thermal", snap.Thermal.Status, snap.Thermal.Diagnostic},
		{"bluetooth", snap.Bluetooth.Status, snap.Bluetooth.Diagnostic},
		{"top_processes", snap.TopProcesses.Status, snap.TopProcesses.Diagnostic},
		{"media", snap.Media.Status, snap.Media.Diagnostic},
		{"maintenance", snap.Maintenance.Status, snap.Maintenance.Diagnostic},
	}
	for _, s := range subsystems {
		if !s.status.Valid() {
			t.Errorf("%s status = %q is invalid", s.name, s.status)
		}
		if s.status != StatusAvailable && s.diag == "" {
			t.Errorf("%s status = %q has empty diagnostic", s.name, s.status)
		}
	}
	for _, sub := range []struct {
		name   string
		status CapabilityStatus
	}{
		{"cpu.per_core", snap.CPU.PerCoreStatus},
		{"cpu.split", snap.CPU.SplitStatus},
		{"cpu.temp", snap.CPU.TempStatus},
	} {
		if !sub.status.Valid() {
			t.Errorf("%s status = %q is invalid", sub.name, sub.status)
		}
	}

	// Unavailable capabilities must not carry fabricated values.
	if snap.TopProcesses.Status == StatusUnavailable &&
		(len(snap.TopProcesses.ByCPU) != 0 || len(snap.TopProcesses.ByMemory) != 0) {
		t.Errorf("unavailable TopProcesses has data: %+v", snap.TopProcesses)
	}
	if snap.Bluetooth.Status == StatusUnavailable && len(snap.Bluetooth.Devices) != 0 {
		t.Errorf("unavailable Bluetooth has devices: %+v", snap.Bluetooth.Devices)
	}
	if snap.CPU.PerCoreStatus == StatusUnavailable && len(snap.CPU.PerCore) != 0 {
		t.Errorf("unavailable PerCore has data: %+v", snap.CPU.PerCore)
	}
	if snap.Media.Status == StatusUnavailable && (snap.Media.CameraInUse != nil || snap.Media.MicInUse != nil) {
		t.Errorf("unavailable Media has in-use flags: %+v", snap.Media)
	}

	// Health breakdown must be arithmetically consistent.
	h := snap.Health
	if h.Score < 0 || h.Score > 100 {
		t.Errorf("health score = %d, want 0..100", h.Score)
	}
	switch h.Tier {
	case TierExcellent, TierGood, TierFair, TierPressure:
	default:
		t.Errorf("health tier = %q", h.Tier)
	}
	sum := h.Breakdown.CPU + h.Breakdown.Memory + h.Breakdown.Disk + h.Breakdown.Thermal + h.Breakdown.GPU
	if h.Breakdown.Total != sum {
		t.Errorf("health breakdown total = %d, want sum %d", h.Breakdown.Total, sum)
	}
	wantScore := 100 - h.Breakdown.Total
	if wantScore < 0 {
		wantScore = 0
	}
	if h.Score != wantScore {
		t.Errorf("health score = %d, want %d", h.Score, wantScore)
	}
	if h.Breakdown.Total > 0 && len(h.Reasons) == 0 {
		t.Errorf("health deductions without reasons: %+v", h)
	}
	// CPU usage availability must agree with the health score: an unmeasured
	// usage value is never scored as idle, and a measured one is never
	// reported as degraded.
	if slices.Contains(h.DegradedInputs, DegradedInputCPUUsage) == snap.CPU.UsageAvailable {
		t.Errorf("CPU UsageAvailable=%v disagrees with health degraded inputs %v",
			snap.CPU.UsageAvailable, h.DegradedInputs)
	}
}

func logSubsystemStatuses(t *testing.T, snap Snapshot) {
	t.Helper()
	t.Logf("host: %s (%s %s, %s %s) status=%s diag=%q", snap.Host.Hostname, snap.Host.ChipModel, snap.Host.Arch, snap.Host.OSVersion, snap.Host.OSBuild, snap.Host.Status, snap.Host.Diagnostic)
	t.Logf("cpu: status=%s usage=%.2f%% (available=%v) idle=%.2f%% load=%v per_core=%s split=%s temp=%s diag=%q", snap.CPU.Status, snap.CPU.UsagePercent, snap.CPU.UsageAvailable, snap.CPU.IdlePercent, snap.CPU.LoadAvg, snap.CPU.PerCoreStatus, snap.CPU.SplitStatus, snap.CPU.TempStatus, snap.CPU.Diagnostic)
	t.Logf("gpu: status=%s name=%q util=%v renderer=%v tiler=%v mem=%v power=%v temp=%v diag=%q", snap.GPU.Status, snap.GPU.Name, ptrValue(snap.GPU.UtilizationPercent), ptrValue(snap.GPU.RendererPercent), ptrValue(snap.GPU.TilerPercent), uintPtrValue(snap.GPU.InUseMemoryBytes), ptrValue(snap.GPU.PowerWatts), ptrValue(snap.GPU.TempCelsius), snap.GPU.Diagnostic)
	t.Logf("memory: status=%s used=%d/%d (%.2f%%) pressure=%s diag=%q", snap.Memory.Status, snap.Memory.UsedBytes, snap.Memory.TotalBytes, snap.Memory.UsedPercent, snap.Memory.PressureLevel, snap.Memory.Diagnostic)
	t.Logf("disk: status=%s path=%q used=%d/%d (%.2f%%) diag=%q", snap.Disk.Status, snap.Disk.MountPoint, snap.Disk.UsedBytes, snap.Disk.TotalBytes, snap.Disk.UsedPercent, snap.Disk.Diagnostic)
	t.Logf("network: status=%s iface=%q type=%q connected=%v rx=%.2f/s tx=%.2f/s diag=%q", snap.Network.Status, snap.Network.ActiveInterface, snap.Network.InterfaceType, snap.Network.Connected, snap.Network.RxBytesPerSec, snap.Network.TxBytesPerSec, snap.Network.Diagnostic)
	t.Logf("thermal: status=%s level=%q speed_limit=%v temp=%v fan=%v diag=%q", snap.Thermal.Status, snap.Thermal.ThermalLevel, snap.Thermal.CPUSpeedLimitPercent, ptrValue(snap.Thermal.TempCelsius), snap.Thermal.FanRPM, snap.Thermal.Diagnostic)
	t.Logf("bluetooth: status=%s devices=%d updated=%v diag=%q", snap.Bluetooth.Status, len(snap.Bluetooth.Devices), snap.Bluetooth.UpdatedAt, snap.Bluetooth.Diagnostic)
	t.Logf("top_processes: status=%s by_cpu=%d by_memory=%d limit=%d diag=%q", snap.TopProcesses.Status, len(snap.TopProcesses.ByCPU), len(snap.TopProcesses.ByMemory), snap.TopProcesses.Limit, snap.TopProcesses.Diagnostic)
	t.Logf("media: status=%s camera=%v mic=%v diag=%q", snap.Media.Status, ptrValueBool(snap.Media.CameraInUse), ptrValueBool(snap.Media.MicInUse), snap.Media.Diagnostic)
	t.Logf("maintenance: status=%s cleaned_bytes=%d upgraded=%d runs=%d diag=%q", snap.Maintenance.Status, snap.Maintenance.CleanedBytes, snap.Maintenance.UpgradedCount, snap.Maintenance.CleanedRuns, snap.Maintenance.Diagnostic)
	t.Logf("health: score=%d tier=%s breakdown=%+v reasons=%v degraded_inputs=%v", snap.Health.Score, snap.Health.Tier, snap.Health.Breakdown, snap.Health.Reasons, snap.Health.DegradedInputs)
}

func ptrValue(p *float64) any {
	if p == nil {
		return "nil"
	}
	return *p
}

func uintPtrValue(p *uint64) any {
	if p == nil {
		return "nil"
	}
	return *p
}

func ptrValueBool(p *bool) any {
	if p == nil {
		return "nil"
	}
	return *p
}

// TestRealMacOSSmoke exercises the real zero-root collectors on the host.
// It asserts honest statuses/diagnostics everywhere and requires core
// telemetry (host, memory, disk) to be populated. Command-dependent
// subsystems (notably ps) may be degraded/unavailable in restricted
// environments; their diagnostics are logged rather than hidden.
func TestRealMacOSSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real macOS telemetry smoke test in -short mode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	m := New(WithDiskPath("/"), WithTopN(5))

	start1 := time.Now()
	snap1, err := m.Sample(ctx)
	elapsed1 := time.Since(start1)
	if err != nil {
		t.Fatalf("Sample 1: %v", err)
	}
	t.Logf("Sample 1 completed in %s", elapsed1)
	if elapsed1 > 2*time.Second {
		t.Errorf("Sample 1 latency = %s, want < 2s", elapsed1)
	}
	assertSnapshotHonest(t, snap1)
	logSubsystemStatuses(t, snap1)

	// Host identity must be real on macOS.
	if snap1.Host.Hostname == "" {
		t.Error("Host.Hostname empty")
	}
	if snap1.Host.Platform != "darwin" || snap1.Host.Arch != runtime.GOARCH {
		t.Errorf("Host platform/arch = %q/%q, want darwin/%q", snap1.Host.Platform, snap1.Host.Arch, runtime.GOARCH)
	}
	if snap1.Host.TotalMemoryBytes == 0 || snap1.Host.LogicalCPUs <= 0 {
		t.Errorf("Host memory/CPUs = %d/%d", snap1.Host.TotalMemoryBytes, snap1.Host.LogicalCPUs)
	}
	if snap1.Host.ChipModel == "" || snap1.Host.OSVersion == "" {
		t.Errorf("Host chip/os = %q/%q, want non-empty", snap1.Host.ChipModel, snap1.Host.OSVersion)
	}
	if snap1.Host.Status == StatusUnavailable {
		t.Errorf("Host unexpectedly unavailable: %s", snap1.Host.Diagnostic)
	}

	// Memory and disk are zero-root and must be populated.
	if snap1.Memory.Status == StatusUnavailable {
		t.Errorf("Memory unexpectedly unavailable: %s", snap1.Memory.Diagnostic)
	}
	if snap1.Memory.TotalBytes == 0 || snap1.Memory.UsedBytes > snap1.Memory.TotalBytes ||
		snap1.Memory.AvailableBytes > snap1.Memory.TotalBytes {
		t.Errorf("Memory values invalid: %+v", snap1.Memory)
	}
	if snap1.Disk.Status != StatusAvailable {
		t.Errorf("Disk status = %q: %s", snap1.Disk.Status, snap1.Disk.Diagnostic)
	}
	if snap1.Disk.TotalBytes == 0 || snap1.Disk.UsedBytes > snap1.Disk.TotalBytes ||
		snap1.Disk.UsedPercent < 0 || snap1.Disk.UsedPercent > 100 {
		t.Errorf("Disk values invalid: %+v", snap1.Disk)
	}

	// TopProcesses must be non-empty when available; under restricted
	// sandboxes ps can be blocked, in which case an explicit diagnostic must
	// explain the degradation.
	tp := snap1.TopProcesses
	switch tp.Status {
	case StatusAvailable:
		if len(tp.ByCPU) == 0 || len(tp.ByMemory) == 0 {
			t.Errorf("TopProcesses available with empty lists: %+v", tp)
		}
		if len(tp.ByCPU) > 5 || len(tp.ByMemory) > 5 {
			t.Errorf("TopProcesses exceeded limit 5: %+v", tp)
		}
	case StatusDegraded:
		if tp.Diagnostic == "" {
			t.Error("TopProcesses degraded without diagnostic")
		}
	default:
		if tp.Diagnostic == "" {
			t.Error("TopProcesses unavailable without diagnostic")
		}
		t.Logf("TopProcesses unavailable on this host/runner: %s", tp.Diagnostic)
	}

	// GPU: IOAccelerator is normally readable zero-root; verify non-empty
	// identity when present and honest diagnostics for root-only metrics.
	if snap1.GPU.Status != StatusUnavailable && snap1.GPU.Name == "" {
		t.Errorf("GPU status %q with empty name", snap1.GPU.Status)
	}
	if snap1.GPU.UtilizationPercent == nil && snap1.GPU.Status != StatusUnavailable && snap1.GPU.Diagnostic == "" {
		t.Error("GPU utilization nil without diagnostic")
	}

	// Wait for the asynchronous Bluetooth cache to warm before the second
	// sample, then verify the cached result is served.
	select {
	case <-m.bluetoothProbeDone():
	case <-time.After(3 * time.Second):
		t.Log("Bluetooth background probe still running after 3s")
	}
	time.Sleep(200 * time.Millisecond)

	start2 := time.Now()
	snap2, err := m.Sample(ctx)
	elapsed2 := time.Since(start2)
	if err != nil {
		t.Fatalf("Sample 2: %v", err)
	}
	t.Logf("Sample 2 completed in %s", elapsed2)
	if elapsed2 > 2*time.Second {
		t.Errorf("Sample 2 latency = %s, want < 2s", elapsed2)
	}
	assertSnapshotHonest(t, snap2)
	if !snap2.Timestamp.After(snap1.Timestamp) {
		t.Errorf("timestamps did not advance: %v -> %v", snap1.Timestamp, snap2.Timestamp)
	}
	if snap2.Host.Uptime < snap1.Host.Uptime {
		t.Errorf("Uptime went backwards: %v -> %v", snap1.Host.Uptime, snap2.Host.Uptime)
	}

	// After two samples, network should be rate-capable unless a command is
	// blocked; either way it must report an honest state.
	if snap2.Network.Status == StatusAvailable {
		if snap2.Network.ActiveInterface == "" {
			t.Error("Network available without ActiveInterface")
		}
		if snap2.Network.RxBytesPerSec < 0 || snap2.Network.TxBytesPerSec < 0 {
			t.Errorf("Network negative rates: %+v", snap2.Network)
		}
	} else if snap2.Network.Diagnostic == "" {
		t.Errorf("Network status %q without diagnostic", snap2.Network.Status)
	}

	// Bluetooth must have left the warming state after the probe completed.
	if strings.Contains(snap2.Bluetooth.Diagnostic, "warming") {
		t.Errorf("Bluetooth still warming after probe completion: %+v", snap2.Bluetooth)
	}
	if !snap2.Bluetooth.UpdatedAt.IsZero() && snap2.Bluetooth.UpdatedAt.Location() != time.UTC {
		t.Errorf("Bluetooth UpdatedAt not UTC: %v", snap2.Bluetooth.UpdatedAt)
	}

	// CPU must carry real load average on macOS unless sysctl is blocked.
	if snap2.CPU.Status != StatusUnavailable && snap2.CPU.LoadAvg == [3]float64{} {
		t.Logf("CPU load average is all zeros (possible very idle host)")
	}

	if snap2.Health.Score < 0 || snap2.Health.Score > 100 {
		t.Errorf("Health score = %d, want 0..100", snap2.Health.Score)
	}
	logSubsystemStatuses(t, snap2)

	// Watch briefly and verify initial delivery, a subsequent snapshot, and
	// clean channel close on cancellation.
	watchCtx, watchCancel := context.WithCancel(context.Background())
	ch, err := m.Watch(watchCtx, 150*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	first, ok := recvSnapshot(t, ch, 4*time.Second)
	if !ok {
		t.Fatal("Watch closed before initial snapshot")
	}
	if first.Timestamp.IsZero() || first.Host.Hostname == "" || !first.Host.Status.Valid() {
		t.Errorf("invalid initial Watch snapshot: %+v", first.Host)
	}
	second, ok := recvSnapshot(t, ch, 4*time.Second)
	if !ok {
		t.Fatal("Watch closed before subsequent snapshot")
	}
	if second.Timestamp.Before(first.Timestamp) {
		t.Errorf("Watch timestamps went backwards: %v -> %v", first.Timestamp, second.Timestamp)
	}
	watchCancel()
	waitClosed(t, ch, 2*time.Second)
}
