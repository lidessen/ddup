package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
)

func testSnapshot() monitor.Snapshot {
	temp := 52.5
	fan := 1200
	limit := 100
	return monitor.Snapshot{
		Timestamp: time.Unix(1000, 0).UTC(),
		Host: monitor.HostInfo{
			Hostname: "mac-test", ChipModel: "Apple M3", OSVersion: "macOS 15", Arch: "arm64",
			Uptime: 3*time.Hour + 20*time.Minute, Status: monitor.StatusAvailable,
		},
		Health: monitor.HealthScore{Score: 88, Tier: monitor.TierExcellent, Reasons: []string{"Disk usage 50% is elevated"}},
		CPU:    monitor.CPUStats{UsageAvailable: true, UsagePercent: 21.5, UserPercent: 15, SystemPercent: 6.5, LoadAvg: [3]float64{1.2, 0.9, 0.7}, Status: monitor.StatusAvailable},
		Memory: monitor.MemoryStats{UsedBytes: 8 << 30, TotalBytes: 16 << 30, UsedPercent: 50, PressureLevel: monitor.PressureNormal, Status: monitor.StatusAvailable},
		Disk:   monitor.DiskStats{MountPoint: "/", UsedBytes: 200 << 30, TotalBytes: 500 << 30, UsedPercent: 40, Status: monitor.StatusAvailable},
		Thermal: monitor.ThermalStats{
			ThermalLevel: monitor.ThermalLevelNormal, TempCelsius: &temp, FanRPM: &fan,
			CPUSpeedLimitPercent: &limit, Status: monitor.StatusAvailable,
		},
		Maintenance: monitor.MaintenanceStats{
			CleanedBytes: 2 << 30, CleanedRuns: 4, UpgradedCount: 7, Status: monitor.StatusAvailable,
		},
	}
}

func TestOverviewShowsTelemetryConfigAndAwakeStatus(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Safety.AllowDestructive = false
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) {
		return testSnapshot(), nil
	}}
	aw := &fakeAwake{status: awake.Status{Platform: "darwin", Supported: true, Backend: "caffeinate"}}

	m := newTestModel(t, Options{
		Config:       cfg,
		ConfigPath:   "/tmp/config.yaml",
		ConfigExists: true,
		Entries:      sampleEntries(),
		Monitor:      mon,
		Awake:        aw,
		HomeDir:      "/Users/tester",
		TrashDir:     "/Users/tester/.Trash",
	})
	pump(t, m, m.Init())

	view := plainView(m)
	for _, want := range []string{
		"DDUP test",
		"config: /tmp/config.yaml",
		"88/100 (Excellent)",
		"Disk usage 50% is elevated",
		"mac-test",
		"Apple M3",
		"cpu: 21.5%",
		"memory: 8.0 GB used of 16.0 GB (50%)",
		"disk (/): 200 GB used of 500 GB (40%)",
		"thermal: Normal",
		"52.5°C",
		"fan 1200 rpm",
		"cpu limit 100%",
		"cleaned 2.0 GB across 4 runs",
		"upgraded 7 items",
		"inactive (caffeinate)",
		"3 cleanup entries",
		"2 upgrade entries",
		"5 total entries",
		"safety: trash-first yes · destructive blocked · max concurrency 4",
		"/Users/tester",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("overview missing %q:\n%s", want, view)
		}
	}
	assertViewFits(t, m)
}

func TestOverviewKeepAwakeToggleAndRefresh(t *testing.T) {
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) {
		return testSnapshot(), nil
	}}
	aw := &fakeAwake{status: awake.Status{Platform: "darwin", Supported: true, Backend: "caffeinate"}}
	aw.toggleFn = func(_ context.Context, opts awake.Options) (awake.Status, error) {
		if aw.Status().Active {
			return awake.Status{Platform: "darwin", Supported: true, Backend: "caffeinate"}, nil
		}
		return awake.Status{
			Active:         true,
			Platform:       "darwin",
			Supported:      true,
			Backend:        "caffeinate",
			PreventDisplay: opts.PreventDisplay,
			StartedAt:      time.Unix(500, 0).UTC(),
		}, nil
	}

	m := newTestModel(t, Options{Entries: sampleEntries(), Monitor: mon, Awake: aw})
	pump(t, m, m.Init())
	if mon.callCount() != 1 {
		t.Fatalf("monitor calls = %d, want 1", mon.callCount())
	}

	// k starts keep-awake with system sleep only.
	pump(t, m, press(m, "k"))
	toggles := aw.toggleCalls()
	if len(toggles) != 1 || toggles[0].PreventDisplay || toggles[0].Duration != 0 {
		t.Fatalf("toggle options = %+v, want PreventDisplay=false Duration=0", toggles)
	}
	view := plainView(m)
	if !strings.Contains(view, "ACTIVE (caffeinate)") || !strings.Contains(view, "system sleep only") {
		t.Fatalf("overview does not show active keep awake:\n%s", view)
	}

	// K toggles while active using PreventDisplay=true (stops the assertion).
	pump(t, m, press(m, "K"))
	toggles = aw.toggleCalls()
	if len(toggles) != 2 || !toggles[1].PreventDisplay {
		t.Fatalf("second toggle options = %+v, want PreventDisplay=true", toggles)
	}
	if view := plainView(m); !strings.Contains(view, "inactive") {
		t.Fatalf("overview should show inactive after toggle off:\n%s", view)
	}

	// r re-samples telemetry.
	pump(t, m, press(m, "r"))
	if mon.callCount() != 2 {
		t.Fatalf("monitor calls after r = %d, want 2", mon.callCount())
	}
}

func TestOverviewKeepAwakeActiveDetails(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{
		Active: true, Platform: "darwin", Supported: true, Backend: "caffeinate",
		PreventDisplay: true, StartedAt: time.Unix(500, 0).UTC(), ExpiresAt: time.Unix(500+3600, 0).UTC(),
		Remaining: 90 * time.Second,
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Awake: aw})
	pump(t, m, m.Init())
	view := plainView(m)
	for _, want := range []string{"ACTIVE (caffeinate)", "prevents display sleep", "since 1970-01-01", "remaining 1m30s"} {
		if !strings.Contains(view, want) {
			t.Errorf("active overview missing %q:\n%s", want, view)
		}
	}
}

func TestOverviewUnsupportedAndDiagnostics(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{
		Platform: "linux", Supported: false, Diagnostic: "awake: no power assertions on linux",
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Awake: aw})
	pump(t, m, m.Init())
	view := plainView(m)
	if !strings.Contains(view, "unsupported on linux") || !strings.Contains(view, "diagnostic: awake: no power assertions on linux") {
		t.Fatalf("unsupported awake state not shown:\n%s", view)
	}
}

func TestOverviewAwakeToggleError(t *testing.T) {
	aw := &fakeAwake{}
	aw.toggleFn = func(context.Context, awake.Options) (awake.Status, error) {
		return awake.Status{Platform: "linux", Supported: false, Diagnostic: "not supported"}, errors.New("boom")
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Awake: aw})
	pump(t, m, m.Init())
	pump(t, m, press(m, "k"))
	view := plainView(m)
	if !strings.Contains(view, "error: boom") {
		t.Fatalf("toggle error not shown:\n%s", view)
	}
}

func TestOverviewMonitorUnavailableAndError(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	pump(t, m, m.Init())
	if view := plainView(m); !strings.Contains(view, "monitor unavailable") {
		t.Fatalf("nil monitor not reported:\n%s", view)
	}

	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) {
		return monitor.Snapshot{}, errors.New("sample exploded")
	}}
	m2 := newTestModel(t, Options{Entries: sampleEntries(), Monitor: mon})
	pump(t, m2, m2.Init())
	if view := plainView(m2); !strings.Contains(view, "telemetry error: sample exploded") {
		t.Fatalf("monitor error not reported:\n%s", view)
	}

	// A later successful refresh clears the error.
	mon.sampleFn = func(context.Context) (monitor.Snapshot, error) { return testSnapshot(), nil }
	pump(t, m2, press(m2, "r"))
	if view := plainView(m2); strings.Contains(view, "telemetry error") || !strings.Contains(view, "88/100") {
		t.Fatalf("refresh did not recover from monitor error:\n%s", view)
	}
}

func TestOverviewDegradedSubsystemsAndMaintenanceStatus(t *testing.T) {
	snap := testSnapshot()
	snap.CPU = monitor.CPUStats{UsageAvailable: false, Status: monitor.StatusDegraded, Diagnostic: "ps failed"}
	snap.Memory.Diagnostic = "vm_stat failed"
	snap.Disk.Diagnostic = "statfs failed"
	snap.Thermal.Diagnostic = "pmset failed"
	snap.Maintenance = monitor.MaintenanceStats{Status: monitor.StatusUnavailable, Diagnostic: "no store"}
	snap.Host.Diagnostic = "model unknown"
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) { return snap, nil }}
	m := newTestModel(t, Options{Entries: sampleEntries(), Monitor: mon})
	pump(t, m, m.Init())
	view := plainView(m)
	for _, want := range []string{
		"cpu: unavailable — ps failed",
		"memory diagnostic: — vm_stat failed",
		"disk diagnostic: — statfs failed",
		"thermal diagnostic: — pmset failed",
		"maintenance: unavailable — no store",
		"host diagnostic: — model unknown",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("degraded overview missing %q:\n%s", want, view)
		}
	}
}

func TestOverviewScrollsWithSmallViewport(t *testing.T) {
	snap := testSnapshot()
	for i := 0; i < 40; i++ {
		snap.Health.Reasons = append(snap.Health.Reasons, "reason "+itoa(i))
	}
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) { return snap, nil }}
	m := newTestModel(t, Options{Entries: sampleEntries(), Monitor: mon})
	pump(t, m, m.Init())
	send(m, tea.WindowSizeMsg{Width: 80, Height: 10})
	first := plainView(m)
	if !strings.Contains(first, "reason 0") {
		t.Fatalf("viewport should start at top:\n%s", first)
	}
	press(m, "down")
	press(m, "pgdown")
	view := plainView(m)
	if view == first {
		t.Fatalf("scrolling did not change the view")
	}
	ov := m.tabs[tabOverview].(*overviewTab)
	if ov.scroll == 0 {
		t.Fatal("scroll offset stayed at zero")
	}
	press(m, "end")
	last := plainView(m)
	if !strings.Contains(last, "safety:") && !strings.Contains(last, "trash") {
		// End should land on the final config lines.
		t.Fatalf("end did not scroll to bottom:\n%s", last)
	}
	press(m, "home")
	if ov.scroll != 0 {
		t.Fatalf("home scroll = %d, want 0", ov.scroll)
	}
	assertViewFits(t, m)
}

func TestOverviewTwoColumnCardsOnWideTerminal(t *testing.T) {
	cfg := config.DefaultConfig()
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) {
		snap := testSnapshot()
		snap.TopProcesses = monitor.ProcessStats{
			Status:   monitor.StatusAvailable,
			ByCPU:    []monitor.ProcessInfo{{Name: "WindowServer", PID: 100, CPUPercent: 14.2, MemoryBytes: 120 << 20}},
			ByMemory: []monitor.ProcessInfo{{Name: "Cursor", PID: 200, CPUPercent: 4.5, MemoryBytes: 2 << 30}},
		}
		return snap, nil
	}}
	aw := &fakeAwake{status: awake.Status{Active: true, Platform: "darwin", Supported: true, Backend: "caffeinate"}}
	m := newTestModel(t, Options{
		Config:   cfg,
		Entries:  sampleEntries(),
		Monitor:  mon,
		Awake:    aw,
		HomeDir:  "/Users/tester",
		TrashDir: "/Users/tester/.Trash",
	})
	send(m, tea.WindowSizeMsg{Width: 124, Height: 28})
	pump(t, m, m.Init())
	view := plainView(m)
	for _, want := range []string{"╭─", "SYSTEM HEALTH", "TOP PROCESSES", "REGISTRY & CONFIG", "KEEP AWAKE & SCAN", "AWAKE", "WindowServer", "Cursor"} {
		if !strings.Contains(view, want) {
			t.Errorf("wide 2-column overview missing %q:\n%s", want, view)
		}
	}
	// Verify true 2x2 symmetry: every box bottom line has two aligned ╰...╯ corners.
	bottomLines := 0
	for _, line := range strings.Split(view, "\n") {
		if strings.Count(line, "╰") == 2 && strings.Count(line, "╯") == 2 {
			bottomLines++
		}
	}
	if bottomLines != 2 {
		t.Errorf("expected 2 symmetrical card rows with paired bottom borders, got %d:\n%s", bottomLines, view)
	}
	assertViewFits(t, m)
}

func TestOverviewTopProcessesStates(t *testing.T) {
	snap := testSnapshot()
	snap.TopProcesses = monitor.ProcessStats{
		Limit:  2,
		Status: monitor.StatusAvailable,
		ByCPU: []monitor.ProcessInfo{
			{PID: 101, Name: "Safari", CPUPercent: 12.5, MemoryBytes: 512 << 20},
		},
		ByMemory: []monitor.ProcessInfo{
			{PID: 202, Name: "Xcode", CPUPercent: 4.0, MemoryBytes: 2 << 30},
		},
	}
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) { return snap, nil }}
	m := newTestModel(t, Options{Entries: sampleEntries(), Monitor: mon})
	pump(t, m, m.Init())
	view := plainView(m)
	for _, want := range []string{"Safari", "Xcode", "512 MB", "2.0 GB"} {
		if !strings.Contains(view, want) {
			t.Errorf("top processes missing %q:\n%s", want, view)
		}
	}

	// Unavailable capability surfaces its diagnostic instead of stale samples.
	snap.TopProcesses = monitor.ProcessStats{
		Status:     monitor.StatusUnavailable,
		Diagnostic: "ps failed",
	}
	mon.sampleFn = func(context.Context) (monitor.Snapshot, error) { return snap, nil }
	pump(t, m, press(m, "r"))
	view = plainView(m)
	if !strings.Contains(view, "ps failed") {
		t.Fatalf("unavailable top processes diagnostic missing:\n%s", view)
	}
	if strings.Contains(view, "Safari") || strings.Contains(view, "Xcode") {
		t.Fatalf("unavailable top processes showed stale samples:\n%s", view)
	}

	// An available but empty sample degrades without fabricating processes.
	snap.TopProcesses = monitor.ProcessStats{Status: monitor.StatusAvailable}
	mon.sampleFn = func(context.Context) (monitor.Snapshot, error) { return snap, nil }
	pump(t, m, press(m, "r"))
	view = plainView(m)
	if strings.Contains(view, "Safari") || strings.Contains(view, "Xcode") {
		t.Fatalf("empty top processes showed stale samples:\n%s", view)
	}
}

func runBatchMessages(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range batch {
		if c == nil {
			continue
		}
		done := make(chan tea.Msg, 1)
		go func(c tea.Cmd) { done <- c() }(c)
		select {
		case m := <-done:
			if m != nil {
				out = append(out, m)
			}
		case <-time.After(time.Second):
			t.Fatal("batch command timed out")
		}
	}
	return out
}

func TestOverviewPeriodicTelemetryTick(t *testing.T) {
	oldInterval := overviewTickInterval
	overviewTickInterval = 5 * time.Millisecond
	t.Cleanup(func() { overviewTickInterval = oldInterval })

	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) {
		return testSnapshot(), nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Monitor: mon})
	pump(t, m, m.Init())
	if mon.callCount() != 1 {
		t.Fatalf("monitor calls after init = %d, want 1", mon.callCount())
	}
	if !m.overviewTickScheduled || m.overviewTickGen == 0 {
		t.Fatalf("overview tick not scheduled: scheduled=%v gen=%d", m.overviewTickScheduled, m.overviewTickGen)
	}

	gen := m.overviewTickGen
	cmd := send(m, overviewTickMsg{gen: gen})
	if cmd == nil {
		t.Fatal("overview tick returned nil command")
	}
	if mon.callCount() != 1 {
		t.Fatalf("Update(tick) performed blocking telemetry IO: calls=%d", mon.callCount())
	}
	msgs := runBatchMessages(t, cmd)
	var sampleMsg tea.Msg
	var gotTick bool
	for _, msg := range msgs {
		switch msg.(type) {
		case overviewSampleMsg:
			sampleMsg = msg
		case overviewTickMsg:
			gotTick = true
		}
	}
	if sampleMsg == nil || !gotTick {
		t.Fatalf("tick batch did not return sample+next tick: %#v", msgs)
	}
	m.Update(sampleMsg)
	if mon.callCount() != 2 {
		t.Fatalf("monitor calls after tick sample = %d, want 2", mon.callCount())
	}

	// Stale ticks are ignored once the user leaves Overview.
	press(m, "2")
	before := mon.callCount()
	if cmd := send(m, overviewTickMsg{gen: m.overviewTickGen}); cmd != nil {
		t.Fatalf("tick off Overview returned a command: %T", cmd())
	}
	if mon.callCount() != before {
		t.Fatalf("tick off Overview sampled telemetry: %d -> %d", before, mon.callCount())
	}

	// Quitting stops the tick loop.
	press(m, "1")
	if cmd := press(m, "q"); cmd == nil {
		t.Fatal("q returned nil command")
	}
	if m.overviewTickScheduled {
		t.Fatal("tick still scheduled after quit")
	}
	if cmd := send(m, overviewTickMsg{gen: m.overviewTickGen}); cmd != nil {
		t.Fatal("tick after quit returned a command")
	}
}

func TestOverviewFreshScanHotkey(t *testing.T) {
	entries := sampleEntries()
	eng := &fakeEngine{}
	eng.scanFn = func(_ context.Context, req engine.ScanRequest) (*engine.ScanReport, error) {
		return &engine.ScanReport{
			OS:         "darwin",
			Entries:    make([]engine.EntryScan, len(entries)),
			TotalItems: 4,
			TotalBytes: 2048,
		}, nil
	}
	m := newTestModel(t, Options{Entries: entries, Engine: eng})
	ov := m.tabs[tabOverview].(*overviewTab)

	cmd := press(m, "s")
	if cmd == nil {
		t.Fatal("s returned nil scan command")
	}
	if !ov.scanning {
		t.Fatal("overview not marked scanning")
	}
	if len(eng.scans()) != 0 {
		t.Fatalf("scan ran synchronously inside Update: %d", len(eng.scans()))
	}

	msg := cmd()
	if _, ok := msg.(overviewScanResultMsg); !ok {
		t.Fatalf("scan command returned %T", msg)
	}
	send(m, msg)
	scans := eng.scans()
	if len(scans) != 1 {
		t.Fatalf("scan calls = %d, want 1", len(scans))
	}
	if scans[0].Kind != "" || !scans[0].IncludeDisabled || scans[0].UseCache {
		t.Fatalf("overview scan request = %+v, want all kinds fresh scan", scans[0])
	}
	if ov.scanning {
		t.Fatal("overview still scanning after result")
	}
	if ov.scanReport == nil || ov.scanReport.TotalItems != 4 || ov.scanReport.TotalBytes != 2048 {
		t.Fatalf("overview scan report = %+v", ov.scanReport)
	}
	if ov.scanErr != nil {
		t.Fatalf("overview scan error = %v", ov.scanErr)
	}

	// Scan failures are retained in state for the SCAN section.
	scanErr := errors.New("scan boom")
	eng.scanFn = func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return nil, scanErr
	}
	pump(t, m, press(m, "s"))
	if ov.scanning || !errors.Is(ov.scanErr, scanErr) {
		t.Fatalf("overview scan failure state: scanning=%v err=%v", ov.scanning, ov.scanErr)
	}
}
