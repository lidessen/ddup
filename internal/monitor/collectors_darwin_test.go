//go:build darwin

package monitor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixtureRunner struct {
	mu           sync.Mutex
	sysctlCalls  int
	psOut        string
	netstatIBOut string
	gpuOut       string
	pmsetOut     string
	smcOut       string
	audioOut     string
	cameraOut    string
	bluetoothOut string
}

func newFixtureRunner() *fixtureRunner {
	return &fixtureRunner{
		psOut:        fixturePS,
		netstatIBOut: fixtureNetstatIB,
		gpuOut:       fixtureIORegGPU,
		pmsetOut:     fixturePMSetTherm,
		smcOut:       fixtureIORegThermal,
		audioOut:     fixtureMediaAudioActive,
		cameraOut:    fixtureMediaCameraIdle,
		bluetoothOut: fixtureBluetoothJSON,
	}
}

func (r *fixtureRunner) setPS(out string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.psOut = out
}

func (r *fixtureRunner) setNetstatIB(out string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.netstatIBOut = out
}

func (r *fixtureRunner) setMediaOutputs(audio, camera string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.audioOut = audio
	r.cameraOut = camera
}

func (r *fixtureRunner) sysctlCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sysctlCalls
}

func (r *fixtureRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch name {
	case cmdSysctl:
		if len(args) < 2 || args[0] != "-n" {
			return nil, fmt.Errorf("fixture runner: unexpected sysctl args %v", args)
		}
		r.sysctlCalls++
		switch args[1] {
		case "kern.hostname":
			return []byte("test-mac.local\n"), nil
		case "machdep.cpu.brand_string":
			return []byte("Apple M3 Pro\n"), nil
		case "hw.memsize":
			return []byte("25769803776\n"), nil
		case "hw.logicalcpu", "hw.physicalcpu":
			return []byte("12\n"), nil
		case "hw.nperflevels":
			return []byte("2\n"), nil
		case "hw.perflevel0.name":
			return []byte("Performance\n"), nil
		case "hw.perflevel0.physicalcpu", "hw.perflevel1.physicalcpu":
			return []byte("6\n"), nil
		case "hw.perflevel1.name":
			return []byte("Efficiency\n"), nil
		case "kern.boottime":
			return []byte(fixtureSysctlBootTime + "\n"), nil
		case "kern.osproductversion":
			return []byte("15.0\n"), nil
		case "kern.osversion":
			return []byte("24A335\n"), nil
		case "vm.loadavg":
			return []byte("{ 2.00 1.50 1.00 }\n"), nil
		case "kern.memorystatus_vm_pressure_level":
			return []byte("1\n"), nil
		default:
			return nil, fmt.Errorf("fixture runner: unknown sysctl %q", args[1])
		}
	case cmdVMStat:
		return []byte(fixtureVMStat), nil
	case cmdNetstat:
		if len(args) >= 1 && args[0] == "-ibn" {
			return []byte(r.netstatIBOut), nil
		}
		if len(args) >= 1 && args[0] == "-rn" {
			return []byte(fixtureNetstatRoutes), nil
		}
		return nil, fmt.Errorf("fixture runner: unexpected netstat args %v", args)
	case cmdNetworksetup:
		return []byte(fixtureHardwarePorts), nil
	case cmdPS:
		return []byte(r.psOut), nil
	case cmdIOReg:
		class := ""
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-c" {
				class = args[i+1]
			}
		}
		switch class {
		case "IOAccelerator":
			return []byte(r.gpuOut), nil
		case "AppleSMC":
			return []byte(r.smcOut), nil
		case "IOAudioEngine":
			return []byte(r.audioOut), nil
		case "AppleCameraInterface":
			return []byte(r.cameraOut), nil
		default:
			return nil, fmt.Errorf("fixture runner: unexpected ioreg class %q", class)
		}
	case cmdPMSet:
		return []byte(r.pmsetOut), nil
	case cmdSystemProfiler:
		return []byte(r.bluetoothOut), nil
	default:
		return nil, fmt.Errorf("fixture runner: unhandled command %s %v", name, args)
	}
}

func TestMacOSCollectorsWithFixtures(t *testing.T) {
	base := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	clock := newTestClock(base)
	runner := newFixtureRunner()
	diskPath := t.TempDir()
	m := New(
		WithCommandRunner(runner),
		WithNow(clock.Now),
		WithDiskPath(diskPath),
		WithTopN(2),
	)

	ctx := context.Background()
	snap1, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("first Sample: %v", err)
	}

	// Host: static fields cached and derived uptime.
	host := snap1.Host
	if host.Status != StatusAvailable || host.Diagnostic != "" {
		t.Errorf("host status = (%q, %q)", host.Status, host.Diagnostic)
	}
	boot, _ := parseBootTime(fixtureSysctlBootTime)
	if host.Hostname != "test-mac.local" || host.ChipModel != "Apple M3 Pro" ||
		host.OSVersion != "15.0" || host.OSBuild != "24A335" ||
		host.Platform != "darwin" || host.Arch == "" ||
		host.TotalMemoryBytes != 25769803776 ||
		host.LogicalCPUs != 12 || host.PhysicalCPUs != 12 ||
		host.PerformanceCPUs != 6 || host.EfficiencyCPUs != 6 {
		t.Errorf("host = %+v", host)
	}
	if want := base.Sub(boot); host.Uptime != want {
		t.Errorf("Uptime = %v, want %v", host.Uptime, want)
	}
	firstSysctlCalls := runner.sysctlCallCount()
	if firstSysctlCalls < 10 {
		t.Errorf("first sample sysctl calls = %d, want host probe calls", firstSysctlCalls)
	}

	// CPU: first-sample estimate from ps %cpu, with explicit sub-statuses.
	cpu := snap1.CPU
	if cpu.Status != StatusDegraded {
		t.Errorf("CPU status = %q, want degraded", cpu.Status)
	}
	if cpu.UsagePercent != 1.31 || cpu.IdlePercent != 98.69 {
		t.Errorf("CPU usage/idle = (%v, %v), want (1.31, 98.69)", cpu.UsagePercent, cpu.IdlePercent)
	}
	if !cpu.UsageAvailable {
		t.Error("CPU usage measured from ps but reported unavailable")
	}
	if len(snap1.Health.DegradedInputs) != 0 {
		t.Errorf("health degraded inputs = %v, want none with measured CPU usage", snap1.Health.DegradedInputs)
	}
	if cpu.UserPercent != 0 || cpu.SystemPercent != 0 {
		t.Errorf("CPU split fabricated: user=%v system=%v", cpu.UserPercent, cpu.SystemPercent)
	}
	if cpu.LoadAvg != [3]float64{2.00, 1.50, 1.00} {
		t.Errorf("LoadAvg = %v", cpu.LoadAvg)
	}
	if cpu.PerCoreStatus != StatusUnavailable || len(cpu.PerCore) != 0 {
		t.Errorf("PerCore = (%q, %+v), want unavailable + empty", cpu.PerCoreStatus, cpu.PerCore)
	}
	if cpu.SplitStatus != StatusUnavailable || cpu.TempStatus != StatusUnavailable || cpu.TempCelsius != nil {
		t.Errorf("CPU sub-statuses = split:%q temp:%q tempVal:%v", cpu.SplitStatus, cpu.TempStatus, cpu.TempCelsius)
	}
	for _, want := range []string{"first sample", "per-core", "user/system", "temperature"} {
		if !strings.Contains(cpu.Diagnostic, want) {
			t.Errorf("CPU diagnostic %q missing %q", cpu.Diagnostic, want)
		}
	}

	// Memory: exact formula over the captured vm_stat fixture.
	mem := snap1.Memory
	const page = uint64(16384)
	wantApp := uint64(464940-2858) * page
	wantWired := uint64(205200) * page
	wantCompressed := uint64(447253) * page
	wantCached := uint64(333956+2858) * page
	wantUsed := wantApp + wantWired + wantCompressed
	wantTotal := uint64(25769803776)
	if wantUsed > wantTotal {
		wantUsed = wantTotal
	}
	if mem.Status != StatusAvailable || mem.Diagnostic != "" {
		t.Errorf("memory status = (%q, %q)", mem.Status, mem.Diagnostic)
	}
	if mem.TotalBytes != wantTotal || mem.UsedBytes != wantUsed ||
		mem.AvailableBytes != wantTotal-wantUsed ||
		mem.AppBytes != wantApp || mem.WiredBytes != wantWired ||
		mem.CompressedBytes != wantCompressed || mem.CachedBytes != wantCached {
		t.Errorf("memory = %+v", mem)
	}
	if mem.PressureLevel != PressureNormal {
		t.Errorf("pressure = %q, want Normal", mem.PressureLevel)
	}
	if wantPct := percentOf(wantUsed, wantTotal); mem.UsedPercent != wantPct {
		t.Errorf("UsedPercent = %v, want %v", mem.UsedPercent, wantPct)
	}

	// Disk.
	if snap1.Disk.Status != StatusAvailable || snap1.Disk.MountPoint != diskPath || snap1.Disk.TotalBytes == 0 {
		t.Errorf("disk = %+v", snap1.Disk)
	}
	if snap1.Disk.UsedPercent < 0 || snap1.Disk.UsedPercent > 100 || snap1.Disk.UsedBytes > snap1.Disk.TotalBytes {
		t.Errorf("disk percentages = %+v", snap1.Disk)
	}

	// Network: first sample primes rates.
	net1 := snap1.Network
	if net1.Status != StatusDegraded || net1.ActiveInterface != "en0" || net1.InterfaceType != InterfaceEthernet || !net1.Connected {
		t.Errorf("network first = %+v", net1)
	}
	if net1.TotalRxBytes != 10088407766 || net1.TotalTxBytes != 20298859451 {
		t.Errorf("network totals = rx %d tx %d", net1.TotalRxBytes, net1.TotalTxBytes)
	}
	if net1.RxBytesPerSec != 0 || net1.TxBytesPerSec != 0 || !strings.Contains(net1.Diagnostic, "priming") {
		t.Errorf("network priming = %+v", net1)
	}

	// GPU.
	gpu := snap1.GPU
	if gpu.Status != StatusDegraded || gpu.Name != "Apple M6" {
		t.Errorf("GPU = %+v", gpu)
	}
	if gpu.UtilizationPercent == nil || *gpu.UtilizationPercent != 27 ||
		gpu.RendererPercent == nil || *gpu.RendererPercent != 17 ||
		gpu.TilerPercent == nil || *gpu.TilerPercent != 9 ||
		gpu.InUseMemoryBytes == nil || *gpu.InUseMemoryBytes != 91144192 {
		t.Errorf("GPU stats = %+v", gpu)
	}
	if gpu.PowerWatts != nil || gpu.TempCelsius != nil || !strings.Contains(gpu.Diagnostic, "power and temperature") {
		t.Errorf("GPU power/temp honesty = %+v", gpu)
	}

	// Thermal: pmset notes + ioreg sensors, degraded for missing speed limit.
	thermal := snap1.Thermal
	if thermal.ThermalLevel != ThermalLevelNormal {
		t.Errorf("ThermalLevel = %q", thermal.ThermalLevel)
	}
	if thermal.CPUSpeedLimitPercent != nil {
		t.Errorf("CPUSpeedLimitPercent = %v, want nil", *thermal.CPUSpeedLimitPercent)
	}
	if thermal.TempCelsius == nil || *thermal.TempCelsius != 45.5 || thermal.FanRPM == nil || *thermal.FanRPM != 1800 {
		t.Errorf("thermal sensors = temp %v fan %v", thermal.TempCelsius, thermal.FanRPM)
	}
	if thermal.Status != StatusDegraded || !strings.Contains(thermal.Diagnostic, "CPU speed limit not reported") {
		t.Errorf("thermal = (%q, %q)", thermal.Status, thermal.Diagnostic)
	}

	// Top processes.
	tp := snap1.TopProcesses
	if tp.Status != StatusAvailable || tp.Limit != 2 || len(tp.ByCPU) != 2 || len(tp.ByMemory) != 2 {
		t.Errorf("top processes = %+v", tp)
	}
	if tp.ByCPU[0].PID != 496 || tp.ByCPU[1].PID != 512 || tp.ByMemory[0].PID != 496 || tp.ByMemory[1].PID != 512 {
		t.Errorf("top processes order = %+v", tp)
	}

	// Media: mic active, camera idle.
	media := snap1.Media
	if media.Status != StatusAvailable || media.MicInUse == nil || !*media.MicInUse ||
		media.CameraInUse == nil || *media.CameraInUse {
		t.Errorf("media = %+v", media)
	}
	if len(media.MicClients) != 1 || media.MicClients[0] != "pid 1234, Zoom" {
		t.Errorf("media clients = %+v", media.MicClients)
	}

	// Bluetooth is warming on the first sample (async), then cached.
	if snap1.Bluetooth.Status != StatusDegraded || !strings.Contains(snap1.Bluetooth.Diagnostic, "warming") {
		t.Errorf("first Bluetooth = %+v", snap1.Bluetooth)
	}
	waitProbeDone(t, m, 2*time.Second)

	// Second sample: advance two seconds, bump network counters and CPU time.
	updatedNetstat := strings.NewReplacer(
		"10088407766", fmt.Sprintf("%d", 10088407766+10*1024*1024),
		"20298859451", fmt.Sprintf("%d", 20298859451+2*1024*1024),
	).Replace(fixtureNetstatIB)
	runner.setNetstatIB(updatedNetstat)
	runner.setPS(strings.Replace(fixturePS, "0:05.50", "0:06.50", 1))
	clock.Advance(2 * time.Second)

	snap2, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("second Sample: %v", err)
	}

	// Static host info is cached; only per-sample sysctls run again.
	if got := runner.sysctlCallCount() - firstSysctlCalls; got != 2 {
		t.Errorf("second sample sysctl delta = %d, want 2 (loadavg, pressure)", got)
	}
	if want := snap1.Host.Uptime + 2*time.Second; snap2.Host.Uptime != want {
		t.Errorf("second Uptime = %v, want %v", snap2.Host.Uptime, want)
	}

	// CPU delta: +1s CPU time across 2s wall on 12 logical CPUs = 4.17%.
	cpu2 := snap2.CPU
	if cpu2.UsagePercent != 4.17 || cpu2.IdlePercent != 95.83 {
		t.Errorf("second CPU usage/idle = (%v, %v), want (4.17, 95.83)", cpu2.UsagePercent, cpu2.IdlePercent)
	}
	if !cpu2.UsageAvailable {
		t.Error("second CPU sample measured from ps deltas but reported unavailable")
	}
	if !strings.Contains(cpu2.Diagnostic, "per-process CPU-time deltas") || strings.Contains(cpu2.Diagnostic, "first sample") {
		t.Errorf("second CPU diagnostic = %q", cpu2.Diagnostic)
	}

	// Network delta: +10 MiB rx and +2 MiB tx over 2s.
	net2 := snap2.Network
	if net2.Status != StatusAvailable || net2.Diagnostic != "" {
		t.Errorf("second network = (%q, %q)", net2.Status, net2.Diagnostic)
	}
	if net2.RxBytesPerSec != 5*1024*1024 || net2.TxBytesPerSec != 1024*1024 {
		t.Errorf("network rates = rx %v tx %v, want %d/%d", net2.RxBytesPerSec, net2.TxBytesPerSec, 5*1024*1024, 1024*1024)
	}
	if net2.TotalRxBytes != 10088407766+10*1024*1024 || net2.TotalTxBytes != 20298859451+2*1024*1024 {
		t.Errorf("network totals = %+v", net2)
	}

	// Bluetooth warmed cache is served without another probe.
	bt2 := snap2.Bluetooth
	if bt2.Status != StatusAvailable || bt2.Diagnostic != "" || len(bt2.Devices) != 5 {
		t.Errorf("second Bluetooth = %+v", bt2)
	}
	if want := base.UTC(); !bt2.UpdatedAt.Equal(want) {
		t.Errorf("Bluetooth UpdatedAt = %v, want %v", bt2.UpdatedAt, want)
	}

	// Third sample: a counter reset is clamped to zero, never negative.
	resetNetstat := strings.NewReplacer(
		"10088407766", "100",
		"20298859451", "50",
	).Replace(fixtureNetstatIB)
	runner.setNetstatIB(resetNetstat)
	clock.Advance(time.Second)
	snap3, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("third Sample: %v", err)
	}
	net3 := snap3.Network
	if net3.Status != StatusDegraded || net3.RxBytesPerSec != 0 || net3.TxBytesPerSec != 0 {
		t.Errorf("reset network = %+v", net3)
	}
	if !strings.Contains(net3.Diagnostic, "counter reset") {
		t.Errorf("reset network diagnostic = %q", net3.Diagnostic)
	}
	if snap3.Health.Score < 0 || snap3.Health.Score > 100 || snap3.Health.Tier == "" {
		t.Errorf("health = %+v", snap3.Health)
	}
}

// psBlockedRunner fails every ps invocation, as a sandbox or restricted
// environment would, while leaving the other collectors on fixtures.
type psBlockedRunner struct{ *fixtureRunner }

func (r psBlockedRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == cmdPS {
		return nil, errors.New("operation not permitted")
	}
	return r.fixtureRunner.Run(ctx, name, args...)
}

func TestMacOSCPUUsageUnavailableWhenPSFails(t *testing.T) {
	runner := psBlockedRunner{newFixtureRunner()}
	clock := newTestClock(time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC))
	m := New(
		WithCommandRunner(runner),
		WithNow(clock.Now),
		WithDiskPath(t.TempDir()),
		WithBluetoothProbe(unavailableBluetoothProbe()),
	)
	ctx := context.Background()

	for sample := 1; sample <= 2; sample++ {
		snap, err := m.Sample(ctx)
		if err != nil {
			t.Fatalf("Sample %d: %v", sample, err)
		}
		cpu := snap.CPU
		// Load average comes from sysctl, so the subsystem is degraded rather
		// than unavailable, but the usage percentage was never measured.
		if cpu.Status != StatusDegraded {
			t.Errorf("sample %d CPU status = %q, want degraded", sample, cpu.Status)
		}
		if cpu.UsageAvailable {
			t.Errorf("sample %d CPU usage reported available with ps blocked: %+v", sample, cpu)
		}
		if cpu.UsagePercent != 0 || cpu.IdlePercent != 0 {
			t.Errorf("sample %d unmeasured usage = (%v, %v), want zero placeholders", sample, cpu.UsagePercent, cpu.IdlePercent)
		}
		if cpu.LoadAvg != [3]float64{2.00, 1.50, 1.00} {
			t.Errorf("sample %d LoadAvg = %v, want the measured sysctl value", sample, cpu.LoadAvg)
		}
		if !strings.Contains(cpu.Diagnostic, "CPU usage unavailable") {
			t.Errorf("sample %d CPU diagnostic = %q", sample, cpu.Diagnostic)
		}
		if snap.TopProcesses.Status != StatusUnavailable {
			t.Errorf("sample %d TopProcesses status = %q, want unavailable", sample, snap.TopProcesses.Status)
		}
		// 2.00/12 logical CPUs is well below 1.0x, so no load deduction.
		if snap.Health.Breakdown.CPU != 0 {
			t.Errorf("sample %d CPU breakdown = %d, want 0", sample, snap.Health.Breakdown.CPU)
		}
		if !slices.Contains(snap.Health.DegradedInputs, DegradedInputCPUUsage) {
			t.Errorf("sample %d degraded inputs = %v, want %s", sample, snap.Health.DegradedInputs, DegradedInputCPUUsage)
		}
		clock.Advance(time.Second)
	}
}

func TestMacOSNetworkOutOfOrderSample(t *testing.T) {
	base := time.Date(2026, 12, 27, 7, 0, 0, 0, time.UTC)
	clock := newTestClock(base)
	runner := newFixtureRunner()
	m := New(
		WithCommandRunner(runner),
		WithNow(clock.Now),
		WithDiskPath(t.TempDir()),
		WithBluetoothProbe(unavailableBluetoothProbe()),
	)
	ctx := context.Background()

	const rx0, tx0 = uint64(10088407766), uint64(20298859451)
	const mib = 1024 * 1024
	netstatWith := func(rx, tx uint64) string {
		return strings.NewReplacer(
			fmt.Sprintf("%d", rx0), fmt.Sprintf("%d", rx),
			fmt.Sprintf("%d", tx0), fmt.Sprintf("%d", tx),
		).Replace(fixtureNetstatIB)
	}

	snap1, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("first Sample: %v", err)
	}
	if !strings.Contains(snap1.Network.Diagnostic, "priming") {
		t.Fatalf("first network = %+v, want priming", snap1.Network)
	}

	// A delayed sample whose counters predate the stored baseline.
	runner.setNetstatIB(netstatWith(rx0+mib, tx0+mib))
	clock.Advance(-5 * time.Second)
	snap2, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("delayed Sample: %v", err)
	}
	net2 := snap2.Network
	if net2.Status != StatusDegraded || net2.RxBytesPerSec != 0 || net2.TxBytesPerSec != 0 {
		t.Errorf("delayed network = %+v, want degraded without rates", net2)
	}
	if !strings.Contains(net2.Diagnostic, "out-of-order") {
		t.Errorf("delayed network diagnostic = %q", net2.Diagnostic)
	}

	// The next in-order sample still measures against the first baseline:
	// +2 MiB over 1s, never +1 MiB over 6s from the delayed counters.
	runner.setNetstatIB(netstatWith(rx0+2*mib, tx0+2*mib))
	clock.Advance(6 * time.Second)
	snap3, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("third Sample: %v", err)
	}
	net3 := snap3.Network
	if net3.Status != StatusAvailable || net3.Diagnostic != "" {
		t.Errorf("third network = (%q, %q), want available", net3.Status, net3.Diagnostic)
	}
	if net3.RxBytesPerSec != 2*mib || net3.TxBytesPerSec != 2*mib {
		t.Errorf("third network rates = rx %v tx %v, want %d/%d", net3.RxBytesPerSec, net3.TxBytesPerSec, 2*mib, 2*mib)
	}
}

// routeDelayRunner advances the test clock while the default-route lookup
// runs, making the gap between reading counters and finishing a sample
// observable. A rate timestamped after the lookup would divide by this gap.
type routeDelayRunner struct {
	*fixtureRunner
	clock  *testClock
	delays []time.Duration
	calls  int
}

func (r *routeDelayRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == cmdNetstat && len(args) > 0 && args[0] == "-rn" && r.calls < len(r.delays) {
		r.clock.Advance(r.delays[r.calls])
		r.calls++
	}
	return r.fixtureRunner.Run(ctx, name, args...)
}

func TestMacOSNetworkRateTimestampedAtCounterRead(t *testing.T) {
	base := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	clock := newTestClock(base)
	runner := &routeDelayRunner{
		fixtureRunner: newFixtureRunner(),
		clock:         clock,
		delays:        []time.Duration{10 * time.Second, 30 * time.Second},
	}
	m := New(
		WithCommandRunner(runner),
		WithNow(clock.Now),
		WithDiskPath(t.TempDir()),
		WithBluetoothProbe(unavailableBluetoothProbe()),
	)
	ctx := context.Background()

	if _, err := m.Sample(ctx); err != nil {
		t.Fatalf("first Sample: %v", err)
	}

	const rx0, tx0 = uint64(10088407766), uint64(20298859451)
	const mib = 1024 * 1024
	runner.setNetstatIB(strings.NewReplacer(
		fmt.Sprintf("%d", rx0), fmt.Sprintf("%d", rx0+2*mib),
		fmt.Sprintf("%d", tx0), fmt.Sprintf("%d", tx0+2*mib),
	).Replace(fixtureNetstatIB))

	// Counters were read 10s after the first sample (the clock only moved
	// during that sample's route lookup), so the rate is 2 MiB / 10s. Timing
	// the sample after the 30s route lookup would report 2 MiB / 30s.
	snap, err := m.Sample(ctx)
	if err != nil {
		t.Fatalf("second Sample: %v", err)
	}
	net := snap.Network
	want := round2(float64(2*mib) / 10)
	if net.Status != StatusAvailable || net.RxBytesPerSec != want || net.TxBytesPerSec != want {
		t.Errorf("network = (%q, rx %v, tx %v), want available with rates %v", net.Status, net.RxBytesPerSec, net.TxBytesPerSec, want)
	}
}

func TestMacOSMediaPlaybackIsNotMicrophoneUse(t *testing.T) {
	runner := newFixtureRunner()
	runner.setMediaOutputs(fixtureMediaAudioOutputActive, fixtureMediaCameraIdle)
	m := New(
		WithCommandRunner(runner),
		WithDiskPath(t.TempDir()),
		WithBluetoothProbe(unavailableBluetoothProbe()),
	)
	snap, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	media := snap.Media
	if media.MicInUse != nil {
		t.Errorf("audio playback reported microphone in use: %v", *media.MicInUse)
	}
	if len(media.MicClients) != 0 {
		t.Errorf("audio playback reported microphone clients: %v", media.MicClients)
	}
	if media.CameraInUse == nil || *media.CameraInUse {
		t.Errorf("camera state = %v, want known idle", media.CameraInUse)
	}
	if media.Status != StatusDegraded {
		t.Errorf("media status = %q, want degraded (camera known, microphone unknown)", media.Status)
	}
	if !strings.Contains(media.Diagnostic, "output-only") {
		t.Errorf("media diagnostic = %q", media.Diagnostic)
	}
}

func TestMacOSMediaUnavailableFixture(t *testing.T) {
	runner := newFixtureRunner()
	runner.setMediaOutputs("", "")
	m := New(
		WithCommandRunner(runner),
		WithDiskPath(t.TempDir()),
		WithBluetoothProbe(unavailableBluetoothProbe()),
	)
	snap, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	media := snap.Media
	if media.Status != StatusUnavailable {
		t.Errorf("media status = %q, want unavailable", media.Status)
	}
	if media.CameraInUse != nil || media.MicInUse != nil {
		t.Errorf("media fabricated state: %+v", media)
	}
	if media.Diagnostic == "" || !strings.Contains(media.Diagnostic, "zero-root") {
		t.Errorf("media diagnostic = %q", media.Diagnostic)
	}
}

func TestMacOSBluetoothProbeFailureFromRunner(t *testing.T) {
	runner := newFixtureRunner()
	runner.mu.Lock()
	runner.bluetoothOut = "not valid json"
	runner.mu.Unlock()
	clock := newTestClock(time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC))
	m := New(
		WithCommandRunner(runner),
		WithNow(clock.Now),
		WithDiskPath(t.TempDir()),
	)
	if _, err := m.Sample(context.Background()); err != nil {
		t.Fatalf("Sample: %v", err)
	}
	waitProbeDone(t, m, 2*time.Second)
	snap, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("second Sample: %v", err)
	}
	bt := snap.Bluetooth
	if bt.Status != StatusUnavailable {
		t.Errorf("Bluetooth status = %q, want unavailable", bt.Status)
	}
	if !strings.Contains(bt.Diagnostic, "parse bluetooth json") {
		t.Errorf("Bluetooth diagnostic = %q", bt.Diagnostic)
	}
	if len(bt.Devices) != 0 {
		t.Errorf("failed Bluetooth probe fabricated devices: %+v", bt.Devices)
	}
	if bt.UpdatedAt.IsZero() {
		t.Error("failed probe did not record UpdatedAt")
	}
}
