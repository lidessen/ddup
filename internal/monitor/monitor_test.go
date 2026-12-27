package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/store"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTestClock(t time.Time) *testClock { return &testClock{t: t} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func failingRunner() CommandRunner {
	return CommandRunnerFunc(func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("stub: %s unavailable", name)
	})
}

func instantBluetoothProbe(stats BluetoothStats) BluetoothProbe {
	return func(ctx context.Context) BluetoothStats { return stats }
}

func unavailableBluetoothProbe() BluetoothProbe {
	return instantBluetoothProbe(BluetoothStats{Status: StatusUnavailable, Diagnostic: "bluetooth unavailable in test"})
}

func newFastMonitor(t *testing.T, opts ...Option) *Monitor {
	t.Helper()
	base := []Option{
		WithCommandRunner(failingRunner()),
		WithDiskPath(t.TempDir()),
		WithBluetoothProbe(unavailableBluetoothProbe()),
	}
	return New(append(base, opts...)...)
}

func recvSnapshot(t *testing.T, ch <-chan Snapshot, timeout time.Duration) (Snapshot, bool) {
	t.Helper()
	select {
	case snap, ok := <-ch:
		return snap, ok
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for snapshot after %s", timeout)
		return Snapshot{}, false
	}
}

func waitClosed(t *testing.T, ch <-chan Snapshot, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("channel did not close within %s", timeout)
		}
	}
}

func waitProbeDone(t *testing.T, m *Monitor, timeout time.Duration) {
	t.Helper()
	select {
	case <-m.bluetoothProbeDone():
	case <-time.After(timeout):
		t.Fatalf("bluetooth probe did not complete within %s", timeout)
	}
}

func assertStatusValid(t *testing.T, name string, status CapabilityStatus, diag string) {
	t.Helper()
	if !status.Valid() {
		t.Errorf("%s status = %q, invalid", name, status)
	}
	if status != StatusAvailable && diag == "" {
		t.Errorf("%s status = %q without diagnostic", name, status)
	}
}

func TestComputeByteRate(t *testing.T) {
	if rate, reset := computeByteRate(1000, 3000, 2*time.Second); rate != 1000 || reset {
		t.Errorf("rate = (%v, %v), want (1000, false)", rate, reset)
	}
	if rate, reset := computeByteRate(0, 500, time.Second); rate != 500 || reset {
		t.Errorf("rate = (%v, %v), want (500, false)", rate, reset)
	}
	if rate, reset := computeByteRate(100, 100, time.Second); rate != 0 || reset {
		t.Errorf("equal counters = (%v, %v), want (0, false)", rate, reset)
	}
	// Counter wrap/reset yields zero, never a negative rate.
	if rate, reset := computeByteRate(5000, 100, time.Second); rate != 0 || !reset {
		t.Errorf("reset = (%v, %v), want (0, true)", rate, reset)
	}
	if rate, reset := computeByteRate(10, 20, 0); rate != 0 || reset {
		t.Errorf("zero elapsed = (%v, %v), want (0, false)", rate, reset)
	}
	if rate, reset := computeByteRate(10, 20, -time.Second); rate != 0 || reset {
		t.Errorf("negative elapsed = (%v, %v), want (0, false)", rate, reset)
	}
}

func TestNetworkRatesBaselineOrdering(t *testing.T) {
	base := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	m := New()

	rx, tx, computed, diag := m.networkRates("en0", 1000, 500, base)
	if computed || rx != 0 || tx != 0 || !strings.Contains(diag, "priming") {
		t.Fatalf("first sample = (%v, %v, %v, %q), want priming", rx, tx, computed, diag)
	}

	rx, tx, computed, diag = m.networkRates("en0", 3000, 1500, base.Add(2*time.Second))
	if !computed || rx != 1000 || tx != 500 || diag != "" {
		t.Fatalf("second sample = (%v, %v, %v, %q), want rates 1000/500", rx, tx, computed, diag)
	}

	// A delayed sample (counters read before the stored baseline) computes no
	// rate and must not replace the newer baseline.
	rx, tx, computed, diag = m.networkRates("en0", 2500, 1200, base.Add(time.Second))
	if computed || rx != 0 || tx != 0 || !strings.Contains(diag, "out-of-order") {
		t.Fatalf("delayed sample = (%v, %v, %v, %q), want out-of-order degradation", rx, tx, computed, diag)
	}
	if m.netPrev.iface != "en0" || !m.netPrev.at.Equal(base.Add(2*time.Second)) || m.netPrev.rx != 3000 || m.netPrev.tx != 1500 {
		t.Fatalf("baseline after delayed sample = %+v, want the newer en0 sample", *m.netPrev)
	}

	// An equal timestamp is out of order too.
	if _, _, computed, diag = m.networkRates("en0", 3500, 1600, base.Add(2*time.Second)); computed || !strings.Contains(diag, "out-of-order") {
		t.Fatalf("equal-timestamp sample = (%v, %q), want out-of-order degradation", computed, diag)
	}

	// The next in-order sample still measures against the newest baseline:
	// (4000-3000)/1s = 1000, never (4000-2500)/1s.
	rx, tx, computed, diag = m.networkRates("en0", 4000, 2000, base.Add(3*time.Second))
	if !computed || rx != 1000 || tx != 500 || diag != "" {
		t.Fatalf("post-delay sample = (%v, %v, %v, %q), want rates 1000/500", rx, tx, computed, diag)
	}
}

func TestNetworkRatesConcurrentSamplesKeepNewestBaseline(t *testing.T) {
	base := time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC)
	m := New()

	const samples = 16
	// Fixed shuffled submission order so delayed samples interleave with
	// newer ones on every run.
	order := []int{7, 2, 15, 0, 11, 4, 9, 1, 14, 6, 3, 12, 8, 5, 13, 10}
	type result struct {
		rx, tx   float64
		computed bool
		diag     string
	}
	results := make([]result, samples)
	var wg sync.WaitGroup
	for _, i := range order {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Counters grow linearly with time, so every genuine pair of
			// samples yields exactly 1000 rx and 500 tx per second.
			at := base.Add(time.Duration(i) * time.Second)
			rx, tx, computed, diag := m.networkRates("en0", uint64(1000*(i+1)), uint64(500*(i+1)), at)
			results[i] = result{rx: rx, tx: tx, computed: computed, diag: diag}
		}(i)
	}
	wg.Wait()

	for i, r := range results {
		switch {
		case r.computed:
			if r.rx != 1000 || r.tx != 500 {
				t.Errorf("sample %d rates = (%v, %v), want (1000, 500)", i, r.rx, r.tx)
			}
			if r.diag != "" {
				t.Errorf("sample %d diagnostic = %q, want none", i, r.diag)
			}
		default:
			if r.rx != 0 || r.tx != 0 {
				t.Errorf("uncomputed sample %d carried rates (%v, %v)", i, r.rx, r.tx)
			}
			if !strings.Contains(r.diag, "priming") && !strings.Contains(r.diag, "out-of-order") {
				t.Errorf("sample %d diagnostic = %q, want priming or out-of-order", i, r.diag)
			}
		}
	}

	// The surviving baseline is exactly the newest sample, counters and
	// timestamp paired; a stale baseline would make the follow-up rate wrong.
	m.mu.Lock()
	prev := *m.netPrev
	m.mu.Unlock()
	newest := base.Add((samples - 1) * time.Second)
	if !prev.at.Equal(newest) || prev.rx != uint64(1000*samples) || prev.tx != uint64(500*samples) {
		t.Fatalf("baseline = %+v, want newest sample at %v (rx %d tx %d)", prev, newest, 1000*samples, 500*samples)
	}
	rx, tx, computed, diag := m.networkRates("en0", uint64(1000*samples)+900, uint64(500*samples)+300, newest.Add(time.Second))
	if !computed || rx != 900 || tx != 300 || diag != "" {
		t.Errorf("follow-up = (%v, %v, %v, %q), want rates 900/300 against the newest baseline", rx, tx, computed, diag)
	}
}

func TestBluetoothSlowProbeNeverBlocksSample(t *testing.T) {
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clock := newTestClock(base)
	var probeCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseProbe := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseProbe()
	var startedOnce sync.Once

	probe := func(ctx context.Context) BluetoothStats {
		probeCalls.Add(1)
		startedOnce.Do(func() { close(started) })
		<-release
		return BluetoothStats{
			Status: StatusAvailable,
			Devices: []BluetoothDevice{{
				Name:                "AirPods Pro",
				Address:             "A1:B2:C3:D4:E5:F6",
				Kind:                DeviceKindAirPods,
				Connected:           true,
				LeftBatteryPercent:  intPtr(85),
				RightBatteryPercent: intPtr(80),
				CaseBatteryPercent:  intPtr(100),
			}},
		}
	}

	m := newFastMonitor(t,
		WithNow(clock.Now),
		WithBluetoothTTL(30*time.Second),
		WithBluetoothProbe(probe),
	)

	type sampleResult struct {
		snap    Snapshot
		err     error
		elapsed time.Duration
	}
	done := make(chan sampleResult, 1)
	go func() {
		start := time.Now()
		snap, err := m.Sample(context.Background())
		done <- sampleResult{snap: snap, err: err, elapsed: time.Since(start)}
	}()

	var first sampleResult
	select {
	case first = <-done:
	case <-time.After(2 * time.Second):
		releaseProbe()
		t.Fatal("Sample blocked on slow Bluetooth probe")
	}
	if first.err != nil {
		t.Fatalf("Sample: %v", first.err)
	}
	if first.elapsed > 500*time.Millisecond {
		t.Errorf("Sample took %s with slow Bluetooth probe; want non-blocking", first.elapsed)
	}

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background Bluetooth probe was not started")
	}

	if first.snap.Bluetooth.Status != StatusDegraded {
		t.Errorf("cold Bluetooth status = %q, want degraded", first.snap.Bluetooth.Status)
	}
	if !strings.Contains(first.snap.Bluetooth.Diagnostic, "warming") {
		t.Errorf("cold Bluetooth diagnostic = %q", first.snap.Bluetooth.Diagnostic)
	}
	if len(first.snap.Bluetooth.Devices) != 0 || !first.snap.Bluetooth.UpdatedAt.IsZero() {
		t.Errorf("cold Bluetooth fabricated data: %+v", first.snap.Bluetooth)
	}

	releaseProbe()
	waitProbeDone(t, m, 2*time.Second)
	if got := probeCalls.Load(); got != 1 {
		t.Errorf("probe calls = %d, want 1", got)
	}

	second, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("second Sample: %v", err)
	}
	bt := second.Bluetooth
	if bt.Status != StatusAvailable || bt.Diagnostic != "" {
		t.Errorf("warmed Bluetooth = (%q, %q), want available", bt.Status, bt.Diagnostic)
	}
	if !bt.UpdatedAt.Equal(base) || bt.UpdatedAt.Location() != time.UTC {
		t.Errorf("UpdatedAt = %v, want %v UTC", bt.UpdatedAt, base)
	}
	if len(bt.Devices) != 1 || bt.Devices[0].Name != "AirPods Pro" ||
		bt.Devices[0].LeftBatteryPercent == nil || *bt.Devices[0].LeftBatteryPercent != 85 ||
		bt.Devices[0].RightBatteryPercent == nil || *bt.Devices[0].RightBatteryPercent != 80 ||
		bt.Devices[0].CaseBatteryPercent == nil || *bt.Devices[0].CaseBatteryPercent != 100 {
		t.Errorf("warmed devices = %+v", bt.Devices)
	}

	// Cached snapshots are independent copies.
	bt.Devices[0].Name = "mutated"
	*bt.Devices[0].LeftBatteryPercent = 1
	third, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("third Sample: %v", err)
	}
	if third.Bluetooth.Devices[0].Name != "AirPods Pro" || *third.Bluetooth.Devices[0].LeftBatteryPercent != 85 {
		t.Errorf("cache was mutated through returned snapshot: %+v", third.Bluetooth.Devices[0])
	}
	if got := probeCalls.Load(); got != 1 {
		t.Errorf("fresh cache triggered extra probe: calls = %d", got)
	}
}

func TestBluetoothTTLRefreshAndBoundary(t *testing.T) {
	base := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	clock := newTestClock(base)
	var calls atomic.Int32
	probe := func(ctx context.Context) BluetoothStats {
		n := calls.Add(1)
		return BluetoothStats{
			Status: StatusAvailable,
			Devices: []BluetoothDevice{{
				Name:      fmt.Sprintf("Device-%d", n),
				Address:   "AA:BB:CC:DD:EE:FF",
				Kind:      DeviceKindHeadphones,
				Connected: true,
			}},
		}
	}
	m := newFastMonitor(t,
		WithNow(clock.Now),
		WithBluetoothTTL(30*time.Second),
		WithBluetoothProbe(probe),
	)

	// Cold sample triggers the first probe.
	snap, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	if snap.Bluetooth.Status != StatusDegraded {
		t.Fatalf("cold status = %q, want degraded", snap.Bluetooth.Status)
	}
	waitProbeDone(t, m, time.Second)

	snap, err = m.Sample(context.Background())
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	if snap.Bluetooth.Status != StatusAvailable || snap.Bluetooth.Devices[0].Name != "Device-1" {
		t.Fatalf("warm Bluetooth = %+v", snap.Bluetooth)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	// Still fresh just before the TTL.
	clock.Advance(29 * time.Second)
	snap, _ = m.Sample(context.Background())
	if snap.Bluetooth.Status != StatusAvailable || snap.Bluetooth.Devices[0].Name != "Device-1" {
		t.Errorf("before TTL = %+v", snap.Bluetooth)
	}
	if calls.Load() != 1 {
		t.Errorf("before TTL calls = %d, want 1", calls.Load())
	}

	// Past the TTL: serve stale immediately and refresh in the background.
	clock.Advance(2 * time.Second)
	start := time.Now()
	snap, _ = m.Sample(context.Background())
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("stale Sample took %s", elapsed)
	}
	if snap.Bluetooth.Status != StatusDegraded {
		t.Errorf("stale status = %q, want degraded", snap.Bluetooth.Status)
	}
	if !strings.Contains(snap.Bluetooth.Diagnostic, "stale") || !strings.Contains(snap.Bluetooth.Diagnostic, "refresh") {
		t.Errorf("stale diagnostic = %q", snap.Bluetooth.Diagnostic)
	}
	if len(snap.Bluetooth.Devices) != 1 || snap.Bluetooth.Devices[0].Name != "Device-1" {
		t.Errorf("stale snapshot did not return cached device: %+v", snap.Bluetooth)
	}
	waitProbeDone(t, m, time.Second)
	if calls.Load() != 2 {
		t.Fatalf("calls after stale refresh = %d, want 2", calls.Load())
	}
	snap, _ = m.Sample(context.Background())
	if snap.Bluetooth.Status != StatusAvailable || snap.Bluetooth.Devices[0].Name != "Device-2" {
		t.Errorf("refreshed Bluetooth = %+v", snap.Bluetooth)
	}
	if want := base.Add(31 * time.Second); !snap.Bluetooth.UpdatedAt.Equal(want) {
		t.Errorf("UpdatedAt = %v, want %v", snap.Bluetooth.UpdatedAt, want)
	}

	// Exactly at the TTL boundary counts as stale and triggers a refresh.
	clock.Advance(30 * time.Second)
	snap, _ = m.Sample(context.Background())
	if snap.Bluetooth.Status != StatusDegraded || !strings.Contains(snap.Bluetooth.Diagnostic, "stale") {
		t.Errorf("boundary status = %+v", snap.Bluetooth)
	}
	waitProbeDone(t, m, time.Second)
	if calls.Load() != 3 {
		t.Errorf("calls at TTL boundary = %d, want 3", calls.Load())
	}
}

func TestBluetoothProbeFailureCachedWithDiagnostic(t *testing.T) {
	base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	clock := newTestClock(base)
	var calls atomic.Int32
	probe := func(ctx context.Context) BluetoothStats {
		calls.Add(1)
		return BluetoothStats{Status: StatusUnavailable, Diagnostic: "no Bluetooth controller"}
	}
	m := newFastMonitor(t,
		WithNow(clock.Now),
		WithBluetoothTTL(30*time.Second),
		WithBluetoothProbe(probe),
	)

	if _, err := m.Sample(context.Background()); err != nil {
		t.Fatalf("Sample: %v", err)
	}
	waitProbeDone(t, m, time.Second)

	snap, _ := m.Sample(context.Background())
	if snap.Bluetooth.Status != StatusUnavailable || snap.Bluetooth.Diagnostic != "no Bluetooth controller" {
		t.Errorf("failed probe cached = %+v", snap.Bluetooth)
	}
	if snap.Bluetooth.UpdatedAt.IsZero() {
		t.Error("failed probe did not record UpdatedAt")
	}
	if len(snap.Bluetooth.Devices) != 0 {
		t.Errorf("failed probe fabricated devices: %+v", snap.Bluetooth.Devices)
	}

	clock.Advance(5 * time.Second)
	snap, _ = m.Sample(context.Background())
	if snap.Bluetooth.Status != StatusUnavailable || calls.Load() != 1 {
		t.Errorf("fresh failure cache = %+v calls=%d", snap.Bluetooth, calls.Load())
	}

	clock.Advance(26 * time.Second) // total 31s -> stale
	snap, _ = m.Sample(context.Background())
	if snap.Bluetooth.Status != StatusUnavailable {
		t.Errorf("stale failure status = %q, want unavailable", snap.Bluetooth.Status)
	}
	if !strings.Contains(snap.Bluetooth.Diagnostic, "no Bluetooth controller") ||
		!strings.Contains(snap.Bluetooth.Diagnostic, "stale") {
		t.Errorf("stale failure diagnostic = %q", snap.Bluetooth.Diagnostic)
	}
	waitProbeDone(t, m, time.Second)
	if calls.Load() != 2 {
		t.Errorf("stale failure refresh calls = %d, want 2", calls.Load())
	}
}

func TestBluetoothConcurrentSamplesSingleProbe(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC))
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	probe := func(ctx context.Context) BluetoothStats {
		calls.Add(1)
		startedOnce.Do(func() { close(started) })
		<-release
		return BluetoothStats{Status: StatusAvailable}
	}
	m := newFastMonitor(t, WithNow(clock.Now), WithBluetoothProbe(probe))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()

	const goroutines = 8
	snaps := make([]Snapshot, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func(i int) {
			defer wg.Done()
			snap, err := m.Sample(context.Background())
			if err != nil {
				t.Errorf("Sample %d: %v", i, err)
				return
			}
			snaps[i] = snap
		}(i)
	}
	allDone := make(chan struct{})
	go func() { wg.Wait(); close(allDone) }()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	select {
	case <-allDone:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("concurrent Sample blocked on Bluetooth probe")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("probe calls = %d, want 1", got)
	}
	for i, snap := range snaps {
		if snap.Bluetooth.Status != StatusDegraded || !strings.Contains(snap.Bluetooth.Diagnostic, "warming") {
			t.Errorf("snapshot %d Bluetooth = %+v, want warming degraded", i, snap.Bluetooth)
		}
	}
	close(release)
	waitProbeDone(t, m, time.Second)
}

func TestMaintenanceStatsIntegration(t *testing.T) {
	cleanup := time.Date(2026, 11, 2, 3, 4, 5, 0, time.FixedZone("UTC+8", 8*3600))
	upgrade := time.Date(2026, 11, 3, 4, 5, 6, 0, time.UTC)

	t.Run("populated", func(t *testing.T) {
		fake := &fakeMaintenanceStore{sum: store.AuditSummary{
			CleanedBytes:  123456,
			UpgradedCount: 7,
			CleanedRuns:   4,
			LastCleanupAt: cleanup,
			LastUpgradeAt: upgrade,
		}}
		m := newFastMonitor(t, WithStore(fake))
		snap, err := m.Sample(context.Background())
		if err != nil {
			t.Fatalf("Sample: %v", err)
		}
		ms := snap.Maintenance
		if ms.Status != StatusAvailable || ms.Diagnostic != "" {
			t.Errorf("maintenance status = (%q, %q)", ms.Status, ms.Diagnostic)
		}
		if ms.CleanedBytes != 123456 || ms.UpgradedCount != 7 || ms.CleanedRuns != 4 {
			t.Errorf("maintenance counts = %+v", ms)
		}
		if !ms.LastCleanupAt.Equal(cleanup) || ms.LastCleanupAt.Location() != time.UTC {
			t.Errorf("LastCleanupAt = %v (loc %v), want UTC instant", ms.LastCleanupAt, ms.LastCleanupAt.Location())
		}
		if !ms.LastUpgradeAt.Equal(upgrade) || ms.LastUpgradeAt.Location() != time.UTC {
			t.Errorf("LastUpgradeAt = %v (loc %v), want UTC instant", ms.LastUpgradeAt, ms.LastUpgradeAt.Location())
		}
		if fake.calls != 1 {
			t.Errorf("store calls = %d, want 1", fake.calls)
		}
	})

	t.Run("empty history", func(t *testing.T) {
		fake := &fakeMaintenanceStore{}
		m := newFastMonitor(t, WithStore(fake))
		snap, err := m.Sample(context.Background())
		if err != nil {
			t.Fatalf("Sample: %v", err)
		}
		ms := snap.Maintenance
		if ms.Status != StatusAvailable || !strings.Contains(ms.Diagnostic, "no successful") {
			t.Errorf("empty maintenance = (%q, %q)", ms.Status, ms.Diagnostic)
		}
		if !ms.LastCleanupAt.IsZero() || !ms.LastUpgradeAt.IsZero() {
			t.Errorf("empty maintenance times = (%v, %v)", ms.LastCleanupAt, ms.LastUpgradeAt)
		}
	})

	t.Run("store error", func(t *testing.T) {
		fake := &fakeMaintenanceStore{err: errors.New("database locked")}
		m := newFastMonitor(t, WithStore(fake))
		snap, err := m.Sample(context.Background())
		if err != nil {
			t.Fatalf("Sample: %v", err)
		}
		ms := snap.Maintenance
		if ms.Status != StatusUnavailable || !strings.Contains(ms.Diagnostic, "database locked") {
			t.Errorf("error maintenance = (%q, %q)", ms.Status, ms.Diagnostic)
		}
		if ms.CleanedBytes != 0 || ms.UpgradedCount != 0 || ms.CleanedRuns != 0 {
			t.Errorf("error maintenance fabricated counts: %+v", ms)
		}
	})

	t.Run("nil store", func(t *testing.T) {
		m := newFastMonitor(t)
		snap, err := m.Sample(context.Background())
		if err != nil {
			t.Fatalf("Sample: %v", err)
		}
		ms := snap.Maintenance
		if ms.Status != StatusUnavailable || !strings.Contains(ms.Diagnostic, "not configured") {
			t.Errorf("nil store maintenance = (%q, %q)", ms.Status, ms.Diagnostic)
		}
	})
}

type fakeMaintenanceStore struct {
	sum   store.AuditSummary
	err   error
	calls int
}

func (f *fakeMaintenanceStore) AuditSummary(ctx context.Context) (store.AuditSummary, error) {
	f.calls++
	return f.sum, f.err
}

func TestSampleFailingCollectorsAreHonest(t *testing.T) {
	m := newFastMonitor(t)
	snap, err := m.Sample(context.Background())
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	if snap.Timestamp.IsZero() || snap.Timestamp.Location() != time.UTC {
		t.Errorf("Timestamp = %v, want non-zero UTC", snap.Timestamp)
	}
	assertStatusValid(t, "host", snap.Host.Status, snap.Host.Diagnostic)
	assertStatusValid(t, "cpu", snap.CPU.Status, snap.CPU.Diagnostic)
	assertStatusValid(t, "gpu", snap.GPU.Status, snap.GPU.Diagnostic)
	assertStatusValid(t, "memory", snap.Memory.Status, snap.Memory.Diagnostic)
	assertStatusValid(t, "disk", snap.Disk.Status, snap.Disk.Diagnostic)
	assertStatusValid(t, "network", snap.Network.Status, snap.Network.Diagnostic)
	assertStatusValid(t, "thermal", snap.Thermal.Status, snap.Thermal.Diagnostic)
	assertStatusValid(t, "bluetooth", snap.Bluetooth.Status, snap.Bluetooth.Diagnostic)
	assertStatusValid(t, "top_processes", snap.TopProcesses.Status, snap.TopProcesses.Diagnostic)
	assertStatusValid(t, "media", snap.Media.Status, snap.Media.Diagnostic)
	assertStatusValid(t, "maintenance", snap.Maintenance.Status, snap.Maintenance.Diagnostic)
	for _, sub := range []struct {
		name   string
		status CapabilityStatus
	}{
		{"cpu.per_core", snap.CPU.PerCoreStatus},
		{"cpu.split", snap.CPU.SplitStatus},
		{"cpu.temp", snap.CPU.TempStatus},
	} {
		if !sub.status.Valid() {
			t.Errorf("%s status = %q, invalid", sub.name, sub.status)
		}
	}

	if snap.CPU.PerCoreStatus == StatusUnavailable && len(snap.CPU.PerCore) != 0 {
		t.Errorf("unavailable per-core status has fabricated data: %+v", snap.CPU.PerCore)
	}
	// No collector could measure CPU usage, so it must be reported as such
	// rather than as a healthy zero.
	if snap.CPU.UsageAvailable {
		t.Errorf("CPU usage reported available with every command failing: %+v", snap.CPU)
	}
	if !slices.Contains(snap.Health.DegradedInputs, DegradedInputCPUUsage) {
		t.Errorf("health degraded inputs = %v, want %s", snap.Health.DegradedInputs, DegradedInputCPUUsage)
	}
	if snap.TopProcesses.Status == StatusUnavailable && (len(snap.TopProcesses.ByCPU) != 0 || len(snap.TopProcesses.ByMemory) != 0) {
		t.Errorf("unavailable process stats fabricated data: %+v", snap.TopProcesses)
	}
	if snap.TopProcesses.Limit != DefaultTopN {
		t.Errorf("TopProcesses.Limit = %d, want %d", snap.TopProcesses.Limit, DefaultTopN)
	}
	if snap.Disk.MountPoint == "" {
		t.Error("Disk.MountPoint empty")
	}
	if snap.Health.Score < 0 || snap.Health.Score > 100 || snap.Health.Tier == "" {
		t.Errorf("Health = %+v", snap.Health)
	}
}

func TestSampleCanceledAndNilContext(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Sample(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled Sample = %v, want context.Canceled", err)
	}

	// A nil context is treated as Background instead of panicking.
	snap, err := m.Sample(nil)
	if err != nil {
		t.Fatalf("Sample(nil): %v", err)
	}
	if snap.Timestamp.IsZero() {
		t.Error("Sample(nil) returned zero snapshot")
	}
}

func TestWatchStreamLifecycle(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := m.Watch(ctx, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	first, ok := recvSnapshot(t, ch, time.Second)
	if !ok {
		t.Fatal("channel closed before initial snapshot")
	}
	if first.Timestamp.IsZero() {
		t.Error("initial snapshot has zero timestamp")
	}
	second, ok := recvSnapshot(t, ch, time.Second)
	if !ok {
		t.Fatal("channel closed before second snapshot")
	}
	if !second.Timestamp.After(first.Timestamp) {
		t.Errorf("timestamps not increasing: first=%v second=%v", first.Timestamp, second.Timestamp)
	}

	cancel()
	waitClosed(t, ch, time.Second)
}

func TestSubscribeAlias(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := m.Subscribe(ctx, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if _, ok := recvSnapshot(t, ch, time.Second); !ok {
		t.Fatal("Subscribe channel closed early")
	}
	cancel()
	waitClosed(t, ch, time.Second)
}

func TestWatchIntervalValidation(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	for _, fn := range []struct {
		name string
		call func(context.Context, time.Duration) (<-chan Snapshot, error)
	}{
		{"Watch", m.Watch},
		{"Subscribe", m.Subscribe},
	} {
		if ch, err := fn.call(ctx, -time.Millisecond); !errors.Is(err, ErrInvalidInterval) || ch != nil {
			t.Errorf("%s negative interval = (%v, %v), want ErrInvalidInterval", fn.name, ch, err)
		}
	}

	// Zero selects the default interval and still closes on cancel.
	ch, err := m.Watch(ctx, 0)
	if err != nil {
		t.Fatalf("Watch(0): %v", err)
	}
	cancel()
	waitClosed(t, ch, time.Second)
}

func TestWatchAlreadyCanceledContext(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch, err := m.Watch(ctx, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	waitClosed(t, ch, time.Second)
}

func TestWatchDropsStaleSnapshotsForSlowConsumer(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := m.Watch(ctx, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if _, ok := recvSnapshot(t, ch, time.Second); !ok {
		t.Fatal("channel closed before initial snapshot")
	}
	// Stop consuming. The buffer should keep only the newest sample rather
	// than the oldest buffered one.
	time.Sleep(150 * time.Millisecond)
	cutoff := time.Now().Add(-100 * time.Millisecond)
	latest, ok := recvSnapshot(t, ch, time.Second)
	if !ok {
		t.Fatal("channel closed while slow consumer waited")
	}
	if latest.Timestamp.Before(cutoff) {
		t.Errorf("slow consumer received stale snapshot %v (cutoff %v)", latest.Timestamp, cutoff)
	}
	cancel()
	waitClosed(t, ch, time.Second)
}

func TestWatchCancelWithFullBufferNoReader(t *testing.T) {
	m := newFastMonitor(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := m.Watch(ctx, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	cancel()
	waitClosed(t, ch, time.Second)
}

func TestOptionsAndDefaults(t *testing.T) {
	m := New()
	if m.topN != DefaultTopN || m.btTTL != DefaultBluetoothTTL || m.diskPath != DefaultDiskPath {
		t.Errorf("defaults = topN:%d ttl:%s disk:%q", m.topN, m.btTTL, m.diskPath)
	}
	if m.runner == nil || m.now == nil || m.btProbe == nil {
		t.Error("New left nil required dependency")
	}

	dir := t.TempDir()
	m = New(
		WithTopN(3),
		WithDiskPath(dir),
		WithBluetoothTTL(time.Minute),
		WithTopN(0),       // ignored
		WithTopN(-5),      // ignored
		WithDiskPath(" "), // ignored
	)
	if m.topN != 3 || m.diskPath != dir || m.btTTL != time.Minute {
		t.Errorf("configured = topN:%d ttl:%s disk:%q", m.topN, m.btTTL, m.diskPath)
	}
	// Zero or negative TTL option does not override the default.
	m = New(WithBluetoothTTL(0))
	if m.btTTL != DefaultBluetoothTTL {
		t.Errorf("ttl with zero option = %s, want default", m.btTTL)
	}
}

func TestCloneSnapshotIsDeepForMutableFields(t *testing.T) {
	orig := Snapshot{
		CPU: CPUStats{
			PerCore:     []CoreUsage{{Index: 0, UsagePercent: 10}},
			TempCelsius: floatPtr(50),
		},
		Health: HealthScore{Reasons: []string{"reason"}, DegradedInputs: []string{DegradedInputCPUUsage}},
		GPU: GPUStats{
			UtilizationPercent: floatPtr(30),
			InUseMemoryBytes:   uintPtr(1024),
		},
		Network: NetworkStats{LatencyMs: floatPtr(12.5)},
		Bluetooth: BluetoothStats{Devices: []BluetoothDevice{{
			Name:                "AirPods",
			BatteryPercent:      intPtr(50),
			LeftBatteryPercent:  intPtr(40),
			RightBatteryPercent: intPtr(45),
			CaseBatteryPercent:  intPtr(60),
		}}},
		TopProcesses: ProcessStats{
			ByCPU:    []ProcessInfo{{PID: 1}},
			ByMemory: []ProcessInfo{{PID: 2}},
		},
		Thermal: ThermalStats{
			CPUSpeedLimitPercent: intPtr(100),
			TempCelsius:          floatPtr(45),
			FanRPM:               intPtr(1200),
		},
		Media: MediaStatus{
			CameraInUse:   boolPtr(true),
			MicInUse:      boolPtr(false),
			CameraClients: []string{"cam"},
			MicClients:    []string{"mic"},
		},
	}

	cloned := cloneSnapshot(orig)
	cloned.CPU.PerCore[0].UsagePercent = 99
	*cloned.CPU.TempCelsius = 99
	cloned.Health.Reasons[0] = "changed"
	cloned.Health.DegradedInputs[0] = "changed"
	*cloned.GPU.UtilizationPercent = 99
	*cloned.GPU.InUseMemoryBytes = 9
	*cloned.Network.LatencyMs = 99
	cloned.Bluetooth.Devices[0].Name = "changed"
	*cloned.Bluetooth.Devices[0].BatteryPercent = 1
	*cloned.Bluetooth.Devices[0].LeftBatteryPercent = 1
	*cloned.Bluetooth.Devices[0].RightBatteryPercent = 1
	*cloned.Bluetooth.Devices[0].CaseBatteryPercent = 1
	cloned.TopProcesses.ByCPU[0].PID = 99
	cloned.TopProcesses.ByMemory[0].PID = 99
	*cloned.Thermal.CPUSpeedLimitPercent = 1
	*cloned.Thermal.TempCelsius = 1
	*cloned.Thermal.FanRPM = 1
	*cloned.Media.CameraInUse = false
	*cloned.Media.MicInUse = true
	cloned.Media.CameraClients[0] = "changed"
	cloned.Media.MicClients[0] = "changed"

	if orig.CPU.PerCore[0].UsagePercent != 10 || *orig.CPU.TempCelsius != 50 || orig.Health.Reasons[0] != "reason" {
		t.Errorf("orig CPU/health mutated: %+v %+v", orig.CPU, orig.Health)
	}
	if len(orig.Health.DegradedInputs) != 1 || orig.Health.DegradedInputs[0] != DegradedInputCPUUsage {
		t.Errorf("orig health degraded inputs mutated: %v", orig.Health.DegradedInputs)
	}
	if *orig.GPU.UtilizationPercent != 30 || *orig.GPU.InUseMemoryBytes != 1024 || *orig.Network.LatencyMs != 12.5 {
		t.Errorf("orig GPU/network mutated")
	}
	if orig.Bluetooth.Devices[0].Name != "AirPods" || *orig.Bluetooth.Devices[0].BatteryPercent != 50 ||
		*orig.Bluetooth.Devices[0].LeftBatteryPercent != 40 || *orig.Bluetooth.Devices[0].RightBatteryPercent != 45 ||
		*orig.Bluetooth.Devices[0].CaseBatteryPercent != 60 {
		t.Errorf("orig Bluetooth mutated: %+v", orig.Bluetooth.Devices[0])
	}
	if orig.TopProcesses.ByCPU[0].PID != 1 || orig.TopProcesses.ByMemory[0].PID != 2 {
		t.Errorf("orig processes mutated")
	}
	if *orig.Thermal.CPUSpeedLimitPercent != 100 || *orig.Thermal.TempCelsius != 45 || *orig.Thermal.FanRPM != 1200 {
		t.Errorf("orig thermal mutated")
	}
	if !*orig.Media.CameraInUse || *orig.Media.MicInUse || orig.Media.CameraClients[0] != "cam" || orig.Media.MicClients[0] != "mic" {
		t.Errorf("orig media mutated")
	}

	// Also verify the reverse direction: mutating orig leaves cloned intact.
	orig.CPU.PerCore[0].UsagePercent = 1
	orig.Media.CameraClients[0] = "orig-changed"
	if cloned.CPU.PerCore[0].UsagePercent != 99 || cloned.Media.CameraClients[0] != "changed" {
		t.Errorf("cloned mutated through orig")
	}
}

func boolPtr(v bool) *bool { return &v }

func TestSnapshotJSONTags(t *testing.T) {
	// Spot-check that exported snapshot fields serialize with stable JSON names.
	// (Round-trip behavior is covered indirectly by callers; this catches
	// accidental tag removal on the main snapshot shape.)
	snap := Snapshot{}
	rawBytes, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	raw := string(rawBytes)
	for _, key := range []string{
		`"timestamp"`, `"host"`, `"health"`, `"cpu"`, `"gpu"`, `"memory"`, `"disk"`,
		`"network"`, `"thermal"`, `"bluetooth"`, `"top_processes"`, `"media"`, `"maintenance"`,
		`"per_core_status"`, `"split_status"`, `"temp_status"`, `"usage_available"`,
	} {
		if !strings.Contains(raw, key) {
			t.Errorf("marshaled snapshot missing %s: %s", key, raw)
		}
	}
}
