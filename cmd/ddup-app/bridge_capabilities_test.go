package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/store"
)

func TestBridgeGetHistoryQueriesAndSummary(t *testing.T) {
	home := t.TempDir()
	b := newTestBridge(t, BridgeOptions{HomeDir: home})
	ctx := context.Background()
	base := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)

	records := []store.AuditRecord{
		{EntryID: "test-a", Kind: "cleanup", Action: "trash", Risk: "safe", Target: "/tmp/a", BytesReclaimed: 100, Status: "ok", CreatedAt: base},
		{EntryID: "test-b", Kind: "cleanup", Action: "trash", Risk: "safe", Target: "/tmp/b", BytesReclaimed: 50, Status: "ok", CreatedAt: base.Add(10 * time.Second)},
		{EntryID: "test-up", Kind: "upgrade", Action: "upgrade", Risk: "caution", Target: "tool", Status: "ok", CreatedAt: base.Add(20 * time.Second)},
		{EntryID: "test-a", Kind: "cleanup", Action: "trash", Risk: "safe", Target: "/tmp/c", BytesReclaimed: 999, Status: "failed", Error: "boom", CreatedAt: base.Add(30 * time.Second)},
		{EntryID: "test-dry", Kind: "cleanup", Action: "trash", Risk: "safe", Target: "/tmp/d", BytesReclaimed: 777, Status: "ok", DryRun: true, CreatedAt: base.Add(40 * time.Second)},
	}
	for _, rec := range records {
		if _, err := b.store.RecordAudit(ctx, rec); err != nil {
			t.Fatalf("RecordAudit(%s): %v", rec.EntryID, err)
		}
	}

	all, err := b.GetHistory(HistoryQueryDTO{})
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	if len(all.Records) != 5 || all.Total != 5 || all.Limit != store.DefaultLimit {
		t.Fatalf("history = len %d total %d limit %d", len(all.Records), all.Total, all.Limit)
	}
	if all.Records[0].EntryID != "test-dry" {
		t.Fatalf("records not newest-first: first = %+v", all.Records[0])
	}
	if all.Summary.CleanedBytes != 150 || all.Summary.UpgradedCount != 1 || all.Summary.CleanedRuns != 1 {
		t.Fatalf("summary = %+v", all.Summary)
	}

	byKind, err := b.GetHistory(HistoryQueryDTO{Kind: "upgrade"})
	if err != nil {
		t.Fatalf("GetHistory kind: %v", err)
	}
	if len(byKind.Records) != 1 || byKind.Records[0].EntryID != "test-up" || byKind.Records[0].Kind != "upgrade" {
		t.Fatalf("upgrade records = %+v", byKind.Records)
	}

	byEntry, err := b.GetHistory(HistoryQueryDTO{EntryID: "test-a"})
	if err != nil {
		t.Fatalf("GetHistory entry: %v", err)
	}
	if len(byEntry.Records) != 2 {
		t.Fatalf("test-a records = %d, want 2", len(byEntry.Records))
	}
	for _, rec := range byEntry.Records {
		if rec.EntryID != "test-a" {
			t.Fatalf("filtered record = %+v", rec)
		}
	}

	failed, err := b.GetHistory(HistoryQueryDTO{Status: "failed"})
	if err != nil {
		t.Fatalf("GetHistory status: %v", err)
	}
	if len(failed.Records) != 1 || failed.Records[0].Error != "boom" {
		t.Fatalf("failed records = %+v", failed.Records)
	}

	limited, err := b.GetHistory(HistoryQueryDTO{Limit: 2})
	if err != nil {
		t.Fatalf("GetHistory limit: %v", err)
	}
	if len(limited.Records) != 2 || limited.Limit != 2 || limited.Total != 2 {
		t.Fatalf("limited history = len %d limit %d total %d", len(limited.Records), limited.Limit, limited.Total)
	}

	since := base.Add(15 * time.Second)
	recent, err := b.GetHistory(HistoryQueryDTO{Since: &since})
	if err != nil {
		t.Fatalf("GetHistory since: %v", err)
	}
	if len(recent.Records) != 3 {
		t.Fatalf("since records = %d, want 3", len(recent.Records))
	}
	for _, rec := range recent.Records {
		if rec.CreatedAt.Before(since) {
			t.Fatalf("record before since: %+v", rec)
		}
	}

	if err := b.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := b.GetHistory(HistoryQueryDTO{}); err == nil {
		t.Fatal("GetHistory succeeded on a closed bridge")
	}
	if err := b.close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestBridgeGetMonitorSnapshotAndTelemetry(t *testing.T) {
	now := testClock()
	opts := []monitor.Option{
		monitor.WithNow(func() time.Time { return now }),
		monitor.WithCommandRunner(monitor.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("test: command unavailable")
		})),
		monitor.WithBluetoothProbe(func(context.Context) monitor.BluetoothStats {
			return monitor.BluetoothStats{Status: monitor.StatusUnavailable, Diagnostic: "test: no bluetooth"}
		}),
		monitor.WithDiskPath(t.TempDir()),
	}
	b := newTestBridge(t, BridgeOptions{HomeDir: t.TempDir(), MonitorOptions: opts})

	snap, err := b.GetMonitorSnapshot()
	if err != nil {
		t.Fatalf("GetMonitorSnapshot: %v", err)
	}
	if !snap.Timestamp.Equal(now) {
		t.Fatalf("snapshot timestamp = %v, want %v", snap.Timestamp, now)
	}
	if snap.Host.Platform == "" {
		t.Fatal("host platform is empty")
	}
	if !snap.Host.Status.Valid() || (snap.Host.Status != monitor.StatusAvailable && snap.Host.Diagnostic == "") {
		t.Fatalf("host capability = %+v", snap.Host)
	}
	if snap.Health.Score < 0 || snap.Health.Score > 100 || snap.Health.Tier == "" {
		t.Fatalf("health = %+v", snap.Health)
	}
	for name, status := range map[string]struct {
		status     monitor.CapabilityStatus
		diagnostic string
	}{
		"cpu":       {snap.CPU.Status, snap.CPU.Diagnostic},
		"gpu":       {snap.GPU.Status, snap.GPU.Diagnostic},
		"memory":    {snap.Memory.Status, snap.Memory.Diagnostic},
		"disk":      {snap.Disk.Status, snap.Disk.Diagnostic},
		"network":   {snap.Network.Status, snap.Network.Diagnostic},
		"thermal":   {snap.Thermal.Status, snap.Thermal.Diagnostic},
		"process":   {snap.TopProcesses.Status, snap.TopProcesses.Diagnostic},
		"bluetooth": {snap.Bluetooth.Status, snap.Bluetooth.Diagnostic},
	} {
		if !status.status.Valid() {
			t.Errorf("%s has invalid capability status %q", name, status.status)
		}
		if status.status != monitor.StatusAvailable && status.diagnostic == "" {
			t.Errorf("%s is %s without a diagnostic", name, status.status)
		}
	}
	if snap.Memory.Status == monitor.StatusAvailable {
		t.Fatalf("memory should be degraded when vm_stat fails: %+v", snap.Memory)
	}
	if snap.Memory.Diagnostic == "" {
		t.Fatal("degraded memory lacks a diagnostic")
	}
	if snap.Maintenance.Status != monitor.StatusAvailable {
		t.Fatalf("maintenance with store = %+v", snap.Maintenance)
	}
	if snap.Maintenance.CleanedBytes != 0 || snap.Maintenance.UpgradedCount != 0 {
		t.Fatalf("maintenance totals = %+v", snap.Maintenance)
	}

	payload, err := b.sampleTelemetry(context.Background())
	if err != nil {
		t.Fatalf("sampleTelemetry: %v", err)
	}
	if !payload.Snapshot.Timestamp.Equal(now) {
		t.Fatalf("telemetry snapshot timestamp = %v", payload.Snapshot.Timestamp)
	}
	if !payload.Awake.Supported || payload.Awake.Active || payload.Awake.Backend == "" {
		t.Fatalf("telemetry awake = %+v", payload.Awake)
	}
}

func TestAwakeLifecycleWithMockBackend(t *testing.T) {
	backend := newFakeAwakeBackend()
	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{AwakeBackend: backend, Emit: rec.emit})

	var listenerMu sync.Mutex
	var listenerStatuses []awake.Status
	b.setAwakeListener(func(st awake.Status) {
		listenerMu.Lock()
		listenerStatuses = append(listenerStatuses, st)
		listenerMu.Unlock()
	})
	lastListener := func() awake.Status {
		listenerMu.Lock()
		defer listenerMu.Unlock()
		if len(listenerStatuses) == 0 {
			return awake.Status{}
		}
		return listenerStatuses[len(listenerStatuses)-1]
	}
	lastAwakeEvent := func() awake.Status {
		payloads := rec.payloads(EventAwake)
		if len(payloads) == 0 {
			return awake.Status{}
		}
		st, _ := payloads[len(payloads)-1].(awake.Status)
		return st
	}

	initial, err := b.GetAwakeStatus()
	if err != nil {
		t.Fatalf("GetAwakeStatus: %v", err)
	}
	if initial.Active || !initial.Supported || initial.Backend != "fake-assertion" ||
		initial.Platform != "testos" || initial.Diagnostic != "" {
		t.Fatalf("initial status = %+v", initial)
	}

	started, err := b.SetAwake(SetAwakeRequestDTO{Active: true, PreventDisplay: true, DurationSeconds: 60})
	if err != nil {
		t.Fatalf("SetAwake start: %v", err)
	}
	if !started.Active || !started.PreventDisplay || !started.Supported {
		t.Fatalf("started status = %+v", started)
	}
	if started.StartedAt.IsZero() || started.ExpiresAt.IsZero() {
		t.Fatalf("started timestamps = %+v", started)
	}
	if got := started.ExpiresAt.Sub(started.StartedAt); got != 60*time.Second {
		t.Fatalf("duration = %v, want 60s", got)
	}
	if started.Remaining <= 0 || started.Remaining > 60*time.Second {
		t.Fatalf("remaining = %v", started.Remaining)
	}
	if backend.startCount() != 1 {
		t.Fatalf("backend starts = %d, want 1", backend.startCount())
	}
	assertion := backend.lastAssertion()
	if assertion == nil || assertion.isStopped() {
		t.Fatalf("assertion = %+v", assertion)
	}
	if ev := lastAwakeEvent(); !ev.Active || !ev.PreventDisplay {
		t.Fatalf("awake event = %+v", ev)
	}
	if l := lastListener(); !l.Active || !l.PreventDisplay {
		t.Fatalf("listener status = %+v", l)
	}

	// Toggle while active stops the assertion.
	stopped, err := b.ToggleAwake(ToggleAwakeRequestDTO{PreventDisplay: true, DurationSeconds: 30})
	if err != nil {
		t.Fatalf("ToggleAwake stop: %v", err)
	}
	if stopped.Active {
		t.Fatalf("toggled status still active: %+v", stopped)
	}
	if !assertion.isStopped() {
		t.Fatal("assertion was not stopped on toggle")
	}
	if ev := lastAwakeEvent(); ev.Active {
		t.Fatalf("awake stop event = %+v", ev)
	}
	if l := lastListener(); l.Active {
		t.Fatalf("listener stop status = %+v", l)
	}

	// Toggle while inactive starts a new assertion (indefinite).
	restarted, err := b.ToggleAwake(ToggleAwakeRequestDTO{PreventDisplay: false, DurationSeconds: 0})
	if err != nil {
		t.Fatalf("ToggleAwake start: %v", err)
	}
	if !restarted.Active || restarted.PreventDisplay || !restarted.ExpiresAt.IsZero() || restarted.Remaining != 0 {
		t.Fatalf("restarted status = %+v", restarted)
	}
	if backend.startCount() != 2 {
		t.Fatalf("backend starts = %d, want 2", backend.startCount())
	}
	second := backend.lastAssertion()
	if second == nil || second.isStopped() {
		t.Fatalf("second assertion = %+v", second)
	}

	// Explicit stop.
	off, err := b.SetAwake(SetAwakeRequestDTO{Active: false})
	if err != nil {
		t.Fatalf("SetAwake stop: %v", err)
	}
	if off.Active || !second.isStopped() {
		t.Fatalf("explicit stop status = %+v stopped=%v", off, second.isStopped())
	}

	// Timed toggle start.
	timed, err := b.ToggleAwake(ToggleAwakeRequestDTO{DurationSeconds: 30})
	if err != nil || !timed.Active {
		t.Fatalf("timed toggle = %+v err=%v", timed, err)
	}
	if got := timed.ExpiresAt.Sub(timed.StartedAt); got != 30*time.Second {
		t.Fatalf("timed duration = %v, want 30s", got)
	}
	third := backend.lastAssertion()

	// Closing the bridge stops the assertion and releases resources (C6).
	if err := b.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !third.isStopped() {
		t.Fatal("close did not stop the active assertion")
	}
	final, err := b.GetAwakeStatus()
	if err != nil || final.Active {
		t.Fatalf("status after close = %+v err=%v", final, err)
	}
	if err := b.close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestAwakeUnsupportedPlatformDegradesHonestly(t *testing.T) {
	backend := newUnsupportedAwakeBackend()
	rec := &eventRecorder{}
	b := newTestBridge(t, BridgeOptions{AwakeBackend: backend, Emit: rec.emit})

	var notified []awake.Status
	b.setAwakeListener(func(st awake.Status) { notified = append(notified, st) })

	status, err := b.GetAwakeStatus()
	if err != nil {
		t.Fatalf("GetAwakeStatus: %v", err)
	}
	if status.Supported || status.Active || status.Diagnostic == "" ||
		!strings.Contains(status.Diagnostic, "macOS") {
		t.Fatalf("unsupported status = %+v", status)
	}

	started, err := b.SetAwake(SetAwakeRequestDTO{Active: true})
	if err == nil || !errors.Is(err, awake.ErrUnsupportedPlatform) {
		t.Fatalf("SetAwake unsupported error = %v", err)
	}
	if started.Active || started.Supported || started.Diagnostic == "" {
		t.Fatalf("SetAwake unsupported status = %+v", started)
	}
	if len(rec.payloads(EventAwake)) == 0 {
		t.Fatal("unsupported SetAwake did not emit ddup:awake")
	}
	if len(notified) != 1 || notified[0].Supported {
		t.Fatalf("listener notifications = %+v", notified)
	}

	toggled, err := b.ToggleAwake(ToggleAwakeRequestDTO{})
	if err == nil || !errors.Is(err, awake.ErrUnsupportedPlatform) {
		t.Fatalf("ToggleAwake unsupported error = %v", err)
	}
	if toggled.Active || toggled.Diagnostic == "" {
		t.Fatalf("ToggleAwake unsupported status = %+v", toggled)
	}

	stopped, err := b.SetAwake(SetAwakeRequestDTO{Active: false})
	if err != nil {
		t.Fatalf("SetAwake false on unsupported platform: %v", err)
	}
	if stopped.Active || stopped.Supported || stopped.Diagnostic == "" {
		t.Fatalf("unsupported stop status = %+v", stopped)
	}
}
