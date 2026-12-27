// Package monitor implements DDUP's first-class system telemetry core (C5).
//
// The package is macOS-first and honest about platform limits (C7): every
// subsystem reports a CapabilityStatus and, whenever telemetry is degraded or
// unavailable, a non-empty Diagnostic. macOS-only collectors (sysctl, vm_stat,
// netstat, ps, ioreg, pmset, system_profiler) degrade cleanly on other
// platforms; platform-neutral pieces (Snapshot health scoring, disk statfs on
// Unix, maintenance summaries from internal/store, and the Watch stream) keep
// working.
//
// Snapshots are returned as independently owned values; mutating a Snapshot
// never affects Monitor caches or later samples. Bluetooth probing runs in a
// low-frequency background TTL cache so slow system_profiler scans never stall
// Sample.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lidessen/ddup/internal/store"
)

// Defaults and limits.
const (
	DefaultBluetoothTTL  = 30 * time.Second
	DefaultTopN          = 5
	DefaultWatchInterval = 2 * time.Second
	DefaultDiskPath      = "/"

	// bluetoothProbeTimeout bounds asynchronous background Bluetooth probes
	// started by Sample so a stuck helper process cannot leak a goroutine.
	bluetoothProbeTimeout = 5 * time.Second
)

// ErrInvalidInterval is returned by Watch/Subscribe when interval is negative.
// A zero interval selects DefaultWatchInterval.
var ErrInvalidInterval = errors.New("monitor: invalid watch interval")

// CommandRunner executes read-only telemetry commands. It is injectable so
// tests can drive the macOS collectors deterministically without spawning
// processes.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// CommandRunnerFunc adapts a function to CommandRunner.
type CommandRunnerFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// Run implements CommandRunner.
func (f CommandRunnerFunc) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if f == nil {
		return nil, errors.New("monitor: nil command runner")
	}
	return f(ctx, name, args...)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		label := filepath.Base(name) + " " + strings.Join(args, " ")
		if exitErr, ok := err.(*exec.ExitError); ok {
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				return nil, fmt.Errorf("%s: %w: %s", label, err, stderr)
			}
		}
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return out, nil
}

// BluetoothProbe collects one Bluetooth snapshot. The default darwin probe
// runs system_profiler SPBluetoothDataType -json; Sample calls it only from a
// background goroutine behind the TTL cache.
type BluetoothProbe func(ctx context.Context) BluetoothStats

// MaintenanceStore provides aggregated DDUP audit history. *store.Store
// satisfies it.
type MaintenanceStore interface {
	AuditSummary(ctx context.Context) (store.AuditSummary, error)
}

var _ MaintenanceStore = (*store.Store)(nil)

// hostCacheEntry caches static host identity; uptime is derived per sample
// from bootTime and the Monitor clock.
type hostCacheEntry struct {
	info     HostInfo
	bootTime time.Time
	hasBoot  bool
}

type networkPrevSample struct {
	iface string
	at    time.Time
	rx    uint64
	tx    uint64
}

// Monitor samples host telemetry. It is safe for concurrent use.
type Monitor struct {
	runner   CommandRunner
	store    MaintenanceStore
	diskPath string
	topN     int
	btTTL    time.Duration
	btProbe  BluetoothProbe
	now      func() time.Time

	mu               sync.Mutex
	hostCache        *hostCacheEntry
	cpuPrev          map[int]time.Duration
	cpuPrevAt        time.Time
	netPrev          *networkPrevSample
	ifacePorts       map[string]string
	ifacePortsLoaded bool
	ifacePortsDiag   string

	btMu       sync.Mutex
	btCached   BluetoothStats
	btFreshAt  time.Time
	btHas      bool
	btInFlight bool
	btDone     chan struct{}
}

// Option configures a Monitor.
type Option func(*Monitor)

// WithStore connects a maintenance audit store. Passing nil disables
// maintenance summaries (reported as unavailable with a diagnostic).
func WithStore(s MaintenanceStore) Option {
	return func(m *Monitor) { m.store = s }
}

// WithDiskPath sets the filesystem path queried by the disk collector.
// Empty paths are ignored.
func WithDiskPath(path string) Option {
	return func(m *Monitor) {
		if strings.TrimSpace(path) != "" {
			m.diskPath = path
		}
	}
}

// WithTopN limits each TopProcesses list. Non-positive values are ignored.
func WithTopN(n int) Option {
	return func(m *Monitor) {
		if n > 0 {
			m.topN = n
		}
	}
}

// WithBluetoothTTL sets how long a cached Bluetooth snapshot is served before
// a background refresh starts. Non-positive values are ignored.
func WithBluetoothTTL(d time.Duration) Option {
	return func(m *Monitor) {
		if d > 0 {
			m.btTTL = d
		}
	}
}

// WithNow injects the clock used for timestamps, uptime, TTLs, and deltas.
// The function must be safe for concurrent use if the Monitor is shared.
func WithNow(now func() time.Time) Option {
	return func(m *Monitor) {
		if now != nil {
			m.now = now
		}
	}
}

// WithCommandRunner injects the command executor used by platform collectors.
// A nil runner is ignored.
func WithCommandRunner(r CommandRunner) Option {
	return func(m *Monitor) {
		if r != nil {
			m.runner = r
		}
	}
}

// WithBluetoothProbe overrides the background Bluetooth probe. A nil probe is
// ignored.
func WithBluetoothProbe(p BluetoothProbe) Option {
	return func(m *Monitor) {
		if p != nil {
			m.btProbe = p
		}
	}
}

// New constructs a Monitor with defaults and applies opts in order.
func New(opts ...Option) *Monitor {
	m := &Monitor{
		runner:   execRunner{},
		diskPath: DefaultDiskPath,
		topN:     DefaultTopN,
		btTTL:    DefaultBluetoothTTL,
		now:      time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.runner == nil {
		m.runner = execRunner{}
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.diskPath == "" {
		m.diskPath = DefaultDiskPath
	}
	if m.topN <= 0 {
		m.topN = DefaultTopN
	}
	if m.btTTL <= 0 {
		m.btTTL = DefaultBluetoothTTL
	}
	if m.btProbe == nil {
		m.btProbe = defaultBluetoothProbe(m)
	}
	return m
}

// Sample collects one snapshot. Collector failures are represented as
// degraded/unavailable subsystem statuses with diagnostics rather than
// returned errors; Sample only returns an error when ctx is already cancelled
// or becomes cancelled during collection.
func (m *Monitor) Sample(ctx context.Context) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}

	snap := Snapshot{Timestamp: m.now().UTC()}
	snap.Host = m.collectHost(ctx)
	snap.Memory = m.collectMemory(ctx)
	snap.Disk = m.collectDisk(ctx)
	snap.Network = m.collectNetwork(ctx)
	snap.CPU = m.collectCPU(ctx)
	snap.GPU = m.collectGPU(ctx)
	snap.Thermal = m.collectThermal(ctx)
	snap.Bluetooth = m.bluetoothSnapshot()
	snap.TopProcesses = m.collectTopProcesses(ctx)
	snap.Media = m.collectMedia(ctx)
	snap.Maintenance = m.collectMaintenance(ctx)

	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	snap = cloneSnapshot(snap)
	snap.Health = ComputeHealthScore(snap)
	return snap, nil
}

// Watch streams snapshots: one initial snapshot promptly, then one per
// interval. The channel has a one-snapshot buffer; if the consumer is slow,
// stale buffered snapshots are dropped in favor of the newest sample. The
// returned channel is closed when ctx is cancelled. interval == 0 uses
// DefaultWatchInterval; negative intervals return ErrInvalidInterval.
func (m *Monitor) Watch(ctx context.Context, interval time.Duration) (<-chan Snapshot, error) {
	if interval < 0 {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInterval, interval)
	}
	if interval == 0 {
		interval = DefaultWatchInterval
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ch := make(chan Snapshot, 1)
	go func() {
		defer close(ch)
		emit := func(s Snapshot) {
			select {
			case ch <- s:
				return
			default:
			}
			// Drop the stale snapshot to make room for the latest one.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- s:
			default:
			}
		}

		if snap, err := m.Sample(ctx); err == nil {
			emit(snap)
		} else if ctx.Err() != nil {
			return
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				snap, err := m.Sample(ctx)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					continue
				}
				emit(snap)
			}
		}
	}()
	return ch, nil
}

// Subscribe is an alias for Watch.
func (m *Monitor) Subscribe(ctx context.Context, interval time.Duration) (<-chan Snapshot, error) {
	return m.Watch(ctx, interval)
}

// ---- Bluetooth TTL cache ----

// bluetoothSnapshot serves a fresh cached Bluetooth snapshot or triggers a
// non-blocking background probe. It never waits for the probe.
func (m *Monitor) bluetoothSnapshot() BluetoothStats {
	m.btMu.Lock()
	defer m.btMu.Unlock()

	now := m.now()
	if m.btHas {
		age := now.Sub(m.btFreshAt)
		if age >= 0 && age < m.btTTL {
			return cloneBluetooth(m.btCached)
		}
		if !m.btInFlight {
			m.startBluetoothProbeLocked()
		}
		stale := cloneBluetooth(m.btCached)
		note := "stale Bluetooth cache; background refresh in progress"
		if stale.Diagnostic != "" {
			stale.Diagnostic += "; "
		}
		stale.Diagnostic += note
		if stale.Status == StatusAvailable {
			stale.Status = StatusDegraded
		}
		return stale
	}

	if !m.btInFlight {
		m.startBluetoothProbeLocked()
	}
	return BluetoothStats{
		Status:     StatusDegraded,
		Diagnostic: "Bluetooth telemetry cache is warming; background scan in progress",
	}
}

func (m *Monitor) startBluetoothProbeLocked() {
	m.btInFlight = true
	done := make(chan struct{})
	m.btDone = done
	probe := m.btProbe
	if probe == nil {
		probe = func(context.Context) BluetoothStats {
			return BluetoothStats{Status: StatusUnavailable, Diagnostic: "Bluetooth probe not configured"}
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), bluetoothProbeTimeout)
		defer cancel()
		res := cloneBluetooth(probe(ctx))
		completed := m.now().UTC()
		res.UpdatedAt = completed

		m.btMu.Lock()
		m.btCached = res
		m.btFreshAt = completed
		m.btHas = true
		m.btInFlight = false
		m.btMu.Unlock()
		close(done)
	}()
}

// bluetoothProbeDone returns the completion channel of the latest background
// probe. It is closed when no probe has run yet.
func (m *Monitor) bluetoothProbeDone() <-chan struct{} {
	m.btMu.Lock()
	defer m.btMu.Unlock()
	if m.btDone == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return m.btDone
}

// ---- Maintenance ----

func (m *Monitor) collectMaintenance(ctx context.Context) MaintenanceStats {
	if m.store == nil {
		return MaintenanceStats{
			Status:     StatusUnavailable,
			Diagnostic: "maintenance store not configured",
		}
	}
	sum, err := m.store.AuditSummary(ctx)
	if err != nil {
		return MaintenanceStats{
			Status:     StatusUnavailable,
			Diagnostic: "audit summary unavailable: " + err.Error(),
		}
	}
	stats := MaintenanceStats{
		CleanedBytes:  sum.CleanedBytes,
		UpgradedCount: sum.UpgradedCount,
		CleanedRuns:   sum.CleanedRuns,
		LastCleanupAt: sum.LastCleanupAt.UTC(),
		LastUpgradeAt: sum.LastUpgradeAt.UTC(),
		Status:        StatusAvailable,
	}
	if stats.CleanedRuns == 0 && stats.UpgradedCount == 0 {
		stats.Diagnostic = "no successful cleanup or upgrade runs recorded"
	}
	return stats
}

// ---- Clock and delta helpers ----

// computeByteRate converts two cumulative counter readings into bytes/sec.
// A counter that moves backwards signals an interface reset or wrap and
// yields zero with reset=true instead of a negative or bogus rate.
func computeByteRate(prev, curr uint64, elapsed time.Duration) (rate float64, reset bool) {
	if elapsed <= 0 {
		return 0, false
	}
	if curr < prev {
		return 0, true
	}
	return round2(float64(curr-prev) / elapsed.Seconds()), false
}

// ---- Network rate baseline ----

// networkRates converts a counter sample taken at sampleTime into bytes/sec
// against the stored baseline and replaces the baseline with the new sample.
// Callers must pass the timestamp captured together with the counters: pairing
// counters with a later clock reading understates elapsed time and inflates
// the rate.
//
// Samples are accepted in strictly increasing timestamp order only. A delayed
// (out-of-order) sample never replaces a newer baseline, because its older
// counters would then be paired with a newer timestamp and produce a bogus
// rate; it is reported as not computed with an explicit diagnostic instead.
//
// computed reports whether rates were derived. A non-empty diag explains every
// case where they were not, and also a counter reset where they were clamped.
func (m *Monitor) networkRates(iface string, rx, tx uint64, sampleTime time.Time) (rxRate, txRate float64, computed bool, diag string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	prev := m.netPrev
	if prev != nil && !sampleTime.After(prev.at) {
		return 0, 0, false, "out-of-order network sample; rate unavailable and newer baseline preserved"
	}

	next := &networkPrevSample{iface: iface, at: sampleTime, rx: rx, tx: tx}
	m.netPrev = next
	switch {
	case prev == nil:
		return 0, 0, false, "priming network rate sample; throughput available on next sample"
	case prev.iface != iface:
		return 0, 0, false, fmt.Sprintf("network interface changed from %s to %s; rate sample primed", prev.iface, iface)
	}

	elapsed := sampleTime.Sub(prev.at)
	rxRate, rxReset := computeByteRate(prev.rx, rx, elapsed)
	txRate, txReset := computeByteRate(prev.tx, tx, elapsed)
	if rxReset || txReset {
		return rxRate, txRate, true, "network counter reset detected; rate clamped to zero"
	}
	return rxRate, txRate, true, ""
}

// ---- Snapshot cloning ----

func cloneSnapshot(s Snapshot) Snapshot {
	s.CPU.PerCore = slices.Clone(s.CPU.PerCore)
	s.CPU.TempCelsius = cloneFloatPtr(s.CPU.TempCelsius)
	s.Health.Reasons = slices.Clone(s.Health.Reasons)
	s.Health.DegradedInputs = slices.Clone(s.Health.DegradedInputs)
	s.GPU = cloneGPUStats(s.GPU)
	s.Network.LatencyMs = cloneFloatPtr(s.Network.LatencyMs)
	s.Bluetooth = cloneBluetooth(s.Bluetooth)
	s.TopProcesses.ByCPU = slices.Clone(s.TopProcesses.ByCPU)
	s.TopProcesses.ByMemory = slices.Clone(s.TopProcesses.ByMemory)
	s.Thermal = cloneThermalStats(s.Thermal)
	s.Media = cloneMediaStatus(s.Media)
	return s
}

func cloneGPUStats(g GPUStats) GPUStats {
	g.UtilizationPercent = cloneFloatPtr(g.UtilizationPercent)
	g.RendererPercent = cloneFloatPtr(g.RendererPercent)
	g.TilerPercent = cloneFloatPtr(g.TilerPercent)
	g.PowerWatts = cloneFloatPtr(g.PowerWatts)
	g.TempCelsius = cloneFloatPtr(g.TempCelsius)
	g.InUseMemoryBytes = cloneUintPtr(g.InUseMemoryBytes)
	return g
}

func cloneThermalStats(t ThermalStats) ThermalStats {
	t.CPUSpeedLimitPercent = cloneIntPtr(t.CPUSpeedLimitPercent)
	t.TempCelsius = cloneFloatPtr(t.TempCelsius)
	t.FanRPM = cloneIntPtr(t.FanRPM)
	return t
}

func cloneMediaStatus(m MediaStatus) MediaStatus {
	m.CameraInUse = cloneBoolPtr(m.CameraInUse)
	m.MicInUse = cloneBoolPtr(m.MicInUse)
	m.CameraClients = slices.Clone(m.CameraClients)
	m.MicClients = slices.Clone(m.MicClients)
	return m
}

func cloneBluetooth(b BluetoothStats) BluetoothStats {
	devices := slices.Clone(b.Devices)
	for i := range devices {
		devices[i].BatteryPercent = cloneIntPtr(devices[i].BatteryPercent)
		devices[i].LeftBatteryPercent = cloneIntPtr(devices[i].LeftBatteryPercent)
		devices[i].RightBatteryPercent = cloneIntPtr(devices[i].RightBatteryPercent)
		devices[i].CaseBatteryPercent = cloneIntPtr(devices[i].CaseBatteryPercent)
	}
	b.Devices = devices
	return b
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneUintPtr(p *uint64) *uint64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
