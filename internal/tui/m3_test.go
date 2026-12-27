package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// TestRunGracefulShutdownWaitsForExecutionAuditWrite verifies that Run does
// not return (and therefore the CLI cannot close SQLite) until an in-flight
// engine execution has completed its audit write and lock cleanup.
func TestRunGracefulShutdownWaitsForExecutionAuditWrite(t *testing.T) {
	started := make(chan struct{})
	ctxCanceled := make(chan struct{})
	auditGate := make(chan struct{})
	var auditDone atomic.Bool

	eng := &fakeEngine{}
	eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
		return samplePlan(req.DryRun), nil
	}
	eng.executeFn = func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		close(started)
		<-ctx.Done()
		close(ctxCanceled)
		<-auditGate
		// Simulated engine audit write + flock release happening after cancel.
		auditDone.Store(true)
		return sampleReport(), nil
	}

	runner := func(_ context.Context, model tea.Model) error {
		m := model.(*Model)
		send(m, tea.WindowSizeMsg{Width: 140, Height: 40})
		press(m, "2")
		send(m, scanResultMsg{kind: registry.KindCleanup, report: sampleScanReport()})
		planCmd := press(m, "enter")
		if planCmd == nil {
			return errors.New("enter returned nil plan command")
		}
		_, confirmCmd := m.Update(planCmd())
		if confirmCmd == nil {
			return errors.New("plan result did not open confirmation")
		}
		m.Update(confirmCmd())
		action := press(m, "y")
		if action == nil {
			return errors.New("confirm y returned nil action")
		}
		if _, cmd := m.Update(action()); cmd == nil {
			return errors.New("execute request did not start streaming")
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			return errors.New("execution goroutine did not start")
		}
		if cmd := press(m, "q"); cmd == nil {
			return errors.New("q returned nil command")
		}
		return nil
	}

	resultCh := make(chan error, 1)
	go func() {
		resultCh <- Run(context.Background(), Options{
			Entries:    sampleEntries(),
			Engine:     eng,
			runProgram: runner,
		})
	}()

	select {
	case <-ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("execution context was not canceled on quit")
	}
	select {
	case err := <-resultCh:
		t.Fatalf("Run returned before in-flight execution finished audit/cleanup: %v", err)
	default:
	}
	if auditDone.Load() {
		t.Fatal("audit gate was bypassed")
	}
	close(auditGate)
	select {
	case err := <-resultCh:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after execution finished")
	}
	if !auditDone.Load() {
		t.Fatal("Run returned before the audit write/cleanup completed")
	}
	if got := len(eng.executes()); got != 1 {
		t.Fatalf("execute calls = %d, want 1", got)
	}
}

// TestRunSurfacesExecutionFailuresRecordedDuringShutdown proves that an audit
// write or flock release failure discovered while an in-flight execution
// winds down is returned from Run instead of being swallowed by the quit path,
// while a clean context cancellation stays benign.
func TestRunSurfacesExecutionFailuresRecordedDuringShutdown(t *testing.T) {
	auditErr := errors.New("disk full")
	lockErr := errors.New("flock release failed")
	cases := []struct {
		name    string
		result  func(ctx context.Context) error
		wantErr error
	}{
		{
			name: "clean cancellation",
			result: func(ctx context.Context) error {
				return fmt.Errorf("engine: execute: %w", ctx.Err())
			},
		},
		{
			name: "audit write failure joined with cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: audit log write failed: %w", auditErr),
				)
			},
			wantErr: auditErr,
		},
		{
			name: "audit write deadline exceeded joined with cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: audit log write failed: %w", context.DeadlineExceeded),
				)
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "audit write failure wrapping cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: audit log write failed: %w", context.Canceled),
				)
			},
			wantErr: context.Canceled,
		},
		{
			name: "lock release failure wrapping cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: release state lock: %w", context.Canceled),
				)
			},
			wantErr: context.Canceled,
		},
		{
			name: "deadline exceeded without audit failure",
			result: func(ctx context.Context) error {
				return fmt.Errorf("engine: execute: %w", context.DeadlineExceeded)
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "lock release failure",
			result: func(ctx context.Context) error {
				return fmt.Errorf("engine: release state lock: %w", lockErr)
			},
			wantErr: lockErr,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			eng := &fakeEngine{}
			eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
				return samplePlan(req.DryRun), nil
			}
			eng.executeFn = func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
				close(started)
				<-ctx.Done()
				if err := tc.result(ctx); err != nil {
					return sampleReport(), err
				}
				return sampleReport(), nil
			}

			runner := func(_ context.Context, model tea.Model) error {
				m := model.(*Model)
				send(m, tea.WindowSizeMsg{Width: 140, Height: 40})
				press(m, "2")
				send(m, scanResultMsg{kind: registry.KindCleanup, report: sampleScanReport()})
				planCmd := press(m, "enter")
				if planCmd == nil {
					return errors.New("enter returned nil plan command")
				}
				_, confirmCmd := m.Update(planCmd())
				if confirmCmd == nil {
					return errors.New("plan result did not open confirmation")
				}
				m.Update(confirmCmd())
				action := press(m, "y")
				if action == nil {
					return errors.New("confirm y returned nil action")
				}
				if _, cmd := m.Update(action()); cmd == nil {
					return errors.New("execute request did not start streaming")
				}
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					return errors.New("execution goroutine did not start")
				}
				if cmd := press(m, "q"); cmd == nil {
					return errors.New("q returned nil command")
				}
				return nil
			}

			errCh := make(chan error, 1)
			go func() {
				errCh <- Run(context.Background(), Options{
					Entries:    sampleEntries(),
					Engine:     eng,
					runProgram: runner,
				})
			}()
			select {
			case err := <-errCh:
				if tc.wantErr == nil {
					if err != nil {
						t.Fatalf("Run = %v, want nil", err)
					}
					return
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Run = %v, want error wrapping %v", err, tc.wantErr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Run did not return after shutdown")
			}
		})
	}
}

// TestModelShutdownReturnsInFlightExecutionAuditError verifies Shutdown itself
// waits for an in-flight execution and returns its audit failure rather than
// nil, including on repeated calls.
func TestModelShutdownReturnsInFlightExecutionAuditError(t *testing.T) {
	auditErr := errors.New("sqlite busy")
	started := make(chan struct{})
	eng := &fakeEngine{
		executeFn: func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
			close(started)
			<-ctx.Done()
			return sampleReport(), fmt.Errorf("engine: audit log write failed: %w", auditErr)
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	tab := cleanupTab(m)
	if cmd := tab.startExecute(samplePlan(false)); cmd == nil {
		t.Fatal("startExecute returned nil command")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("execution goroutine did not start")
	}
	if err := m.Shutdown(); !errors.Is(err, auditErr) {
		t.Fatalf("Shutdown = %v, want error wrapping %v", err, auditErr)
	}
	if err := m.Shutdown(); !errors.Is(err, auditErr) {
		t.Fatalf("second Shutdown = %v, want persistent error wrapping %v", err, auditErr)
	}
}

// TestModelShutdownSurfacesAuditDeadlineExceededJoinedWithCanceled proves that
// an audit write timing out (context.DeadlineExceeded) while shutdown cancels
// the execution is never mistaken for benign cancellation and is returned by
// Shutdown.
func TestModelShutdownSurfacesAuditDeadlineExceededJoinedWithCanceled(t *testing.T) {
	started := make(chan struct{})
	eng := &fakeEngine{
		executeFn: func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
			close(started)
			<-ctx.Done()
			return sampleReport(), errors.Join(
				fmt.Errorf("engine: execute: %w", ctx.Err()),
				fmt.Errorf("engine: audit log write failed: %w", context.DeadlineExceeded),
			)
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	tab := cleanupTab(m)
	if cmd := tab.startExecute(samplePlan(false)); cmd == nil {
		t.Fatal("startExecute returned nil command")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("execution goroutine did not start")
	}
	err := m.Shutdown()
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want error wrapping context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "audit log write failed") {
		t.Fatalf("Shutdown = %v, want audit write failure preserved", err)
	}
}

func TestExecutionShutdownErrorKeepsPersistenceFailures(t *testing.T) {
	clean := fmt.Errorf("engine: execute: %w", context.Canceled)
	if got := executionShutdownError(clean); got != nil {
		t.Fatalf("clean cancellation = %v, want nil", got)
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{
			name: "audit wrapping canceled",
			err:  errors.Join(clean, fmt.Errorf("engine: audit log write failed: %w", context.Canceled)),
			want: "audit log write failed",
		},
		{
			name: "lock wrapping canceled",
			err:  errors.Join(clean, fmt.Errorf("engine: release state lock: %w", context.Canceled)),
			want: "release state lock",
		},
		{
			name: "audit deadline exceeded joined with canceled",
			err:  errors.Join(clean, fmt.Errorf("engine: audit log write failed: %w", context.DeadlineExceeded)),
			want: "audit log write failed",
		},
		{
			name: "deadline exceeded alone",
			err:  fmt.Errorf("engine: execute: %w", context.DeadlineExceeded),
			want: "context deadline exceeded",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := executionShutdownError(tc.err)
			if got == nil {
				t.Fatalf("executionShutdownError(%v) = nil, want error", tc.err)
			}
			if !strings.Contains(got.Error(), tc.want) {
				t.Fatalf("executionShutdownError = %v, want %q preserved", got, tc.want)
			}
		})
	}
}

func TestOverviewTopProcessesPanel(t *testing.T) {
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
	for _, want := range []string{
		"TOP PROCESSES", "by CPU:", "Safari", "pid 101", "12.5%", "512 MB",
		"by memory:", "Xcode", "pid 202", "2.0 GB", "4.0%",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("top processes missing %q:\n%s", want, view)
		}
	}

	// Unavailable capability is shown with its diagnostic.
	snap.TopProcesses = monitor.ProcessStats{
		Status:     monitor.StatusUnavailable,
		Diagnostic: "ps failed",
	}
	mon.sampleFn = func(context.Context) (monitor.Snapshot, error) { return snap, nil }
	pump(t, m, press(m, "r"))
	view = plainView(m)
	if !strings.Contains(view, "TOP PROCESSES") || !strings.Contains(view, "processes unavailable — ps failed") {
		t.Fatalf("unavailable top processes not shown:\n%s", view)
	}

	// An available but empty sample degrades gracefully instead of pretending
	// there are processes.
	snap.TopProcesses = monitor.ProcessStats{Status: monitor.StatusAvailable}
	mon.sampleFn = func(context.Context) (monitor.Snapshot, error) { return snap, nil }
	pump(t, m, press(m, "r"))
	if view := plainView(m); !strings.Contains(view, "no top process samples available") {
		t.Fatalf("empty top processes not reported:\n%s", view)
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
	if view := plainView(m); !strings.Contains(view, "scanning all entries") {
		t.Fatalf("live scanning status missing:\n%s", view)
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
	view := plainView(m)
	for _, want := range []string{"last scan: 5 entries", "4 items", "2.0 KB"} {
		if !strings.Contains(view, want) {
			t.Errorf("scan result missing %q:\n%s", want, view)
		}
	}

	// Scan failures are surfaced in the SCAN section.
	eng.scanFn = func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return nil, errors.New("scan boom")
	}
	pump(t, m, press(m, "s"))
	if view := plainView(m); !strings.Contains(view, "scan error: scan boom") {
		t.Fatalf("overview scan error missing:\n%s", view)
	}
}

func TestCleanupCategoryFilterAndFuzzySearch(t *testing.T) {
	eng := &fakeEngine{scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return sampleScanReport(), nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	tab := cleanupTab(m)

	view := plainView(m)
	for _, want := range []string{"filter: category=all", `search=""`, "showing 3/3"} {
		if !strings.Contains(view, want) {
			t.Errorf("filter bar missing %q:\n%s", want, view)
		}
	}

	// 'c' cycles all -> dev -> system -> all.
	press(m, "c")
	if tab.currentCategory() != "dev" {
		t.Fatalf("category after c = %q, want dev", tab.currentCategory())
	}
	view = plainView(m)
	for _, want := range []string{"filter: category=dev", "showing 1/3", "User Caches"} {
		if !strings.Contains(view, want) {
			t.Errorf("dev filter view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Old Logs") || strings.Contains(view, "Dangerous Cleanup") {
		t.Fatalf("dev filter leaked other categories:\n%s", view)
	}
	press(m, "c")
	if tab.currentCategory() != "system" {
		t.Fatalf("category after second c = %q, want system", tab.currentCategory())
	}
	view = plainView(m)
	if !strings.Contains(view, "category=system") || !strings.Contains(view, "showing 2/3") ||
		!strings.Contains(view, "Old Logs") || strings.Contains(view, "User Caches") {
		t.Fatalf("system filter view wrong:\n%s", view)
	}
	press(m, "c")
	if tab.currentCategory() != "all" {
		t.Fatalf("category after third c = %q, want all", tab.currentCategory())
	}

	// '/' enters fuzzy search: single-letter hotkeys type instead of firing.
	scansBefore := len(eng.scans())
	press(m, "/")
	if !tab.searchActive {
		t.Fatal("/ did not enter search mode")
	}
	press(m, "r")
	if len(eng.scans()) != scansBefore {
		t.Fatal("r hotkey triggered a scan while typing a search query")
	}
	if tab.searchQuery != "r" {
		t.Fatalf("search query = %q, want r", tab.searchQuery)
	}
	press(m, "backspace")
	if tab.searchQuery != "" {
		t.Fatalf("backspace did not edit query: %q", tab.searchQuery)
	}
	for _, ch := range []string{"o", "l", "d"} {
		press(m, ch)
	}
	if tab.searchQuery != "old" {
		t.Fatalf("search query = %q, want old", tab.searchQuery)
	}
	view = plainView(m)
	for _, want := range []string{`search="old"`, "showing 1/3", "Old Logs"} {
		if !strings.Contains(view, want) {
			t.Errorf("fuzzy search view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "User Caches") || strings.Contains(view, "Dangerous Cleanup") {
		t.Fatalf("fuzzy search leaked non-matching entries:\n%s", view)
	}

	// Backspace immediately updates the visible list: a non-matching suffix
	// empties it and removing the suffix restores the match.
	press(m, "z")
	if tab.searchQuery != "oldz" || len(tab.visibleEntries()) != 0 {
		t.Fatalf("query=%q visible=%d, want oldz/0", tab.searchQuery, len(tab.visibleEntries()))
	}
	if view := plainView(m); !strings.Contains(view, "No cleanup entries match the current filter.") {
		t.Fatalf("empty fuzzy search message missing:\n%s", view)
	}
	press(m, "backspace")
	if tab.searchQuery != "old" || len(tab.visibleEntries()) != 1 {
		t.Fatalf("after backspace query=%q visible=%d, want old/1", tab.searchQuery, len(tab.visibleEntries()))
	}

	// Esc exits and clears the search query, restoring all entries.
	press(m, "esc")
	if tab.searchActive || tab.searchQuery != "" {
		t.Fatalf("esc did not clear search: active=%v query=%q", tab.searchActive, tab.searchQuery)
	}
	if got := len(tab.visibleEntries()); got != 3 {
		t.Fatalf("visible entries after esc = %d, want 3", got)
	}

	// Fuzzy subsequence matching works across name fields ("usr" -> User Caches).
	press(m, "/")
	for _, ch := range []string{"u", "s", "r"} {
		press(m, ch)
	}
	if got := len(tab.visibleEntries()); got != 1 || tab.visibleEntries()[0].ID != "cache" {
		t.Fatalf("fuzzy subsequence visible = %+v", tab.visibleEntries())
	}
	// Enter leaves search input mode but keeps the active filter.
	press(m, "enter")
	if tab.searchActive || tab.searchQuery != "usr" {
		t.Fatalf("enter search state: active=%v query=%q", tab.searchActive, tab.searchQuery)
	}
	press(m, "esc")
	if tab.searchQuery != "" {
		t.Fatalf("esc did not clear retained query: %q", tab.searchQuery)
	}
}

func TestCleanupSearchCapturesGlobalHotkeys(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	press(m, "2")
	press(m, "/")
	for _, key := range []string{"q", "1", "a", "c", "r"} {
		if cmd := press(m, key); cmd != nil {
			t.Fatalf("key %q in search mode returned a command", key)
		}
	}
	tab := cleanupTab(m)
	if m.activeTab != tabCleanup {
		t.Fatalf("active tab changed while typing search: %v", m.activeTab)
	}
	if tab.searchQuery != "q1acr" {
		t.Fatalf("search query = %q, want q1acr", tab.searchQuery)
	}
}

func TestUpgradesGroupedBySourceAndInlineVersions(t *testing.T) {
	entries := []registry.Entry{
		{
			ID: "brew-formulae", Name: "Homebrew Formulae", Kind: registry.KindUpgrade,
			Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true,
			Tags: []string{"brew", "formulae", "upgrade"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd},
		},
		{
			ID: "macos-sparkle-apps", Name: "macOS Sparkle Apps", Kind: registry.KindUpgrade,
			Category: "app-updates", Risk: registry.RiskCaution, EnabledByDefault: true,
			Tags: []string{"apps", "sparkle"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveAppBundle},
		},
		{
			ID: "npm-global", Name: "npm Global", Kind: registry.KindUpgrade,
			Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true,
			Tags: []string{"npm", "node", "global"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd},
		},
		{
			ID: "idle-tool", Name: "Idle Tool", Kind: registry.KindUpgrade,
			Category: "toolchains", Risk: registry.RiskCaution, EnabledByDefault: true,
			Tags: []string{"idle"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd},
		},
	}
	report := &engine.ScanReport{OS: "darwin"}
	addScan := func(e registry.Entry, status string, item *primitives.Item) {
		es := engine.EntryScan{Entry: e, Status: status}
		if item != nil {
			es.Result = &primitives.ScanResult{EntryID: e.ID, Items: []primitives.Item{*item}, TotalBytes: item.Bytes}
			report.TotalItems++
			report.TotalBytes += item.Bytes
		}
		report.Entries = append(report.Entries, es)
	}
	addScan(entries[0], engine.ScanStatusScanned, &primitives.Item{ID: "p1", Target: "brew", Kind: registry.KindUpgrade, Bytes: 1024, CurrentVersion: "1.2.3", LatestVersion: "1.3.0"})
	addScan(entries[1], engine.ScanStatusScanned, &primitives.Item{ID: "p2", Target: "app", Kind: registry.KindUpgrade, Bytes: 2048, CurrentVersion: "2.0", LatestVersion: "2.1"})
	addScan(entries[2], engine.ScanStatusScanned, &primitives.Item{ID: "p3", Target: "npm", Kind: registry.KindUpgrade, Bytes: 512, CurrentVersion: "3.0", LatestVersion: "4.0"})
	addScan(entries[3], engine.ScanStatusSkipped, nil)

	eng := &fakeEngine{scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return report, nil
	}}
	m := newTestModel(t, Options{Entries: entries, Engine: eng})
	press(m, "3")
	tab := upgradesTab(m)
	pump(t, m, press(m, "r"))
	view := plainView(m)

	homeIdx := strings.Index(view, "── Homebrew ──")
	appIdx := strings.Index(view, "── App ──")
	cliIdx := strings.Index(view, "── CLI ──")
	if homeIdx < 0 || appIdx < 0 || cliIdx < 0 {
		t.Fatalf("missing upgrade group headers:\n%s", view)
	}
	if !(homeIdx < appIdx && appIdx < cliIdx) {
		t.Fatalf("upgrade groups out of order (%d, %d, %d):\n%s", homeIdx, appIdx, cliIdx, view)
	}
	if home := view[homeIdx:appIdx]; !strings.Contains(home, "Homebrew Formulae") {
		t.Errorf("Homebrew group missing its entry:\n%s", home)
	}
	if app := view[appIdx:cliIdx]; !strings.Contains(app, "macOS Sparkle Apps") {
		t.Errorf("App group missing its entry:\n%s", app)
	}
	if cli := view[cliIdx:]; !strings.Contains(cli, "npm Global") || !strings.Contains(cli, "Idle Tool") {
		t.Errorf("CLI group missing entries:\n%s", cli)
	}
	for _, want := range []string{"VERSION", "1.2.3 → 1.3.0", "2.0 → 2.1", "3.0 → 4.0"} {
		if !strings.Contains(view, want) {
			t.Errorf("upgrade row missing inline version %q:\n%s", want, view)
		}
	}

	// Space toggles the cursor's selection.
	if !tab.selected["brew-formulae"] {
		t.Fatalf("initial selection = %+v", tab.selected)
	}
	press(m, "space")
	if tab.selected["brew-formulae"] {
		t.Fatalf("space did not deselect cursor upgrade: %+v", tab.selected)
	}

	// 'a' selects only available upgrades (scanned entries with items).
	press(m, "a")
	if !tab.selected["brew-formulae"] || !tab.selected["macos-sparkle-apps"] || !tab.selected["npm-global"] {
		t.Fatalf("a did not select available upgrades: %+v", tab.selected)
	}
	if tab.selected["idle-tool"] {
		t.Fatalf("a selected an unavailable upgrade: %+v", tab.selected)
	}

	// 'd' and 'i' open the detail modal; Enter does not.
	cmd := press(m, "d")
	if cmd == nil {
		t.Fatal("d returned nil command")
	}
	msg, ok := cmd().(detailRequestMsg)
	if !ok || !strings.Contains(msg.title, "brew-formulae") {
		t.Fatalf("d detail = %#v", msg)
	}
	send(m, msg)
	if m.dialog == nil {
		t.Fatal("detail dialog not opened")
	}
	press(m, "esc")
	cmd = press(m, "i")
	if cmd == nil {
		t.Fatal("i returned nil command")
	}
	if msg, ok := cmd().(detailRequestMsg); !ok || !strings.Contains(msg.title, "brew-formulae") {
		t.Fatalf("i detail = %#v", msg)
	}
}

func TestUpgradesEnterConfirmStreamsLogs(t *testing.T) {
	entries := []registry.Entry{
		{
			ID: "brew-formulae", Name: "Homebrew Formulae", Kind: registry.KindUpgrade,
			Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true,
			Tags: []string{"brew", "formulae"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd},
		},
	}
	scan := &engine.ScanReport{
		OS: "darwin",
		Entries: []engine.EntryScan{{
			Entry:  entries[0],
			Status: engine.ScanStatusScanned,
			Result: &primitives.ScanResult{
				EntryID:    entries[0].ID,
				Items:      []primitives.Item{{ID: "p1", Target: "brew", Kind: registry.KindUpgrade, Bytes: 1024, CurrentVersion: "1.2.3", LatestVersion: "1.3.0"}},
				TotalBytes: 1024,
			},
		}},
		TotalItems: 1,
		TotalBytes: 1024,
	}
	eng := &fakeEngine{}
	eng.scanFn = func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) { return scan, nil }
	eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
		plan := &engine.Plan{DryRun: req.DryRun, OS: "darwin"}
		plan.Summary = engine.PlanSummary{TotalEntries: 1, ExecutableEntries: 1, TotalItems: 1, ExecutableItems: 1, EstimatedBytes: 1024}
		plan.Entries = []engine.PlannedEntry{{
			Entry:                entries[0],
			Risk:                 safety.RiskCaution,
			Allowed:              true,
			RequiresConfirmation: true,
			Confirmed:            true,
			DeletionMode:         safety.DeletionTrash,
			EstimatedBytes:       1024,
			Items: []engine.PlannedItem{{
				Item:     scan.Entries[0].Result.Items[0],
				Selected: true,
			}},
		}}
		return plan, nil
	}
	eng.executeFn = func(_ context.Context, _ *engine.Plan, req engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressEntryCompleted, EntryID: "brew-formulae", EntryName: "Homebrew Formulae", Bytes: 1024, Completed: 1, Total: 1})
		rep := sampleReport()
		rep.Entries[0].EntryID = "brew-formulae"
		rep.Entries[0].EntryName = "Homebrew Formulae"
		return rep, nil
	}

	m := newTestModel(t, Options{Entries: entries, Engine: eng})
	press(m, "3")
	pump(t, m, press(m, "r"))
	tab := upgradesTab(m)

	pump(t, m, press(m, "enter"))
	cd, ok := m.dialog.(*confirmDialog)
	if !ok {
		t.Fatalf("enter dialog = %T, want *confirmDialog", m.dialog)
	}
	if !strings.Contains(cd.title, "upgrades") {
		t.Fatalf("upgrade confirm title = %q", cd.title)
	}
	view := plainView(m)
	if !strings.Contains(view, "Execute upgrades plan?") || !strings.Contains(view, "1.2.3") {
		t.Fatalf("upgrade confirm view:\n%s", view)
	}
	action := press(m, "y")
	if action == nil {
		t.Fatal("y returned nil action")
	}
	reqMsg, ok := action().(executeRequestMsg)
	if !ok {
		t.Fatalf("confirm action produced %T", action())
	}
	_, wait := m.Update(reqMsg)
	if wait == nil {
		t.Fatal("upgrade execute did not stream")
	}
	for steps := 0; wait != nil && steps < 50; steps++ {
		msg := wait()
		if msg == nil {
			break
		}
		_, wait = m.Update(msg)
	}
	if tab.executing {
		t.Fatal("upgrade tab still executing")
	}
	logText := strings.Join(tab.logs, "\n")
	for _, want := range []string{"Starting execution…", "✓ brew-formulae (Homebrew Formulae)", "Execution complete"} {
		if !strings.Contains(logText, want) {
			t.Errorf("upgrade streamed logs missing %q:\n%s", want, logText)
		}
	}
	if len(eng.executes()) != 1 {
		t.Fatalf("upgrade execute calls = %d, want 1", len(eng.executes()))
	}
}

func TestConfirmDialogPermanentModeAndCautionBadge(t *testing.T) {
	plan := samplePlan(false)
	plan.Entries[0].Risk = safety.RiskCaution
	plan.Entries[0].DeletionMode = safety.DeletionPermanent
	text := strings.Join(formatConfirmLines(plan, true), "\n")
	for _, want := range []string{
		"Dry run: no",
		"Deletion mode: Permanent",
		"permanent",
		"[caution] cache",
		"2 items selected",
		"6.0 KB",
		"~/Library/Caches/go-build",
		"~/.npm/_cacache",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("confirm lines missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "DESTRUCTIVE WARNING") {
		t.Errorf("non-destructive plan showed destructive warning:\n%s", text)
	}
}

func TestRegistryValidationDiagnosticsPanel(t *testing.T) {
	disabled := false
	cfg := config.DefaultConfig()
	cfg.Overrides = map[string]registry.Override{"cache": {Enabled: &disabled}}
	m := newTestModel(t, Options{
		Config:       cfg,
		ConfigPath:   "/tmp/config.yaml",
		ConfigExists: true,
		Entries:      sampleEntries(),
	})
	press(m, "4")
	view := plainView(m)
	for _, want := range []string{
		"VALIDATION DIAGNOSTICS: OK",
		"5 valid",
		"built-in 3",
		"user overrides 1",
		"custom 2",
		"config: /tmp/config.yaml (valid)",
		"no validation warnings or errors",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("diagnostics panel missing %q:\n%s", want, view)
		}
	}

	// Invalid config reports explicit errors.
	bad := config.DefaultConfig()
	bad.Safety.MaxConcurrency = 0
	m2 := newTestModel(t, Options{
		Config:       bad,
		ConfigPath:   "/tmp/bad.yaml",
		ConfigExists: true,
		Entries:      sampleEntries(),
	})
	press(m2, "4")
	view = plainView(m2)
	for _, want := range []string{"VALIDATION DIAGNOSTICS: FAILED", "error:", "max_concurrency"} {
		if !strings.Contains(view, want) {
			t.Errorf("invalid config diagnostics missing %q:\n%s", want, view)
		}
	}

	// A missing config file and an unmatched override surface warnings.
	missing := config.DefaultConfig()
	missing.Overrides = map[string]registry.Override{"ghost-entry": {Enabled: &disabled}}
	m3 := newTestModel(t, Options{
		Config:       missing,
		ConfigPath:   "/tmp/missing.yaml",
		ConfigExists: false,
		Entries:      sampleEntries(),
	})
	press(m3, "4")
	view = plainView(m3)
	for _, want := range []string{
		"VALIDATION DIAGNOSTICS: ATTENTION",
		"warning:",
		"config file missing: /tmp/missing.yaml",
		`override "ghost-entry" does not match any resolved entry`,
	} {
		if !strings.Contains(view, want) {
			t.Errorf("warning diagnostics missing %q:\n%s", want, view)
		}
	}
	assertViewFits(t, m3)
}

func TestUpgradeGroupClassification(t *testing.T) {
	cases := []struct {
		entry registry.Entry
		want  string
	}{
		{registry.Entry{ID: "brew-formulae", Category: "package-managers", Tags: []string{"brew", "formulae"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}}, "Homebrew"},
		{registry.Entry{ID: "brew-casks", Category: "package-managers", Tags: []string{"brew", "casks"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}}, "Homebrew"},
		{registry.Entry{ID: "macos-sparkle-apps", Category: "app-updates", Tags: []string{"apps", "sparkle"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveAppBundle}}, "App"},
		{registry.Entry{ID: "mas-apps", Category: "app-updates", Tags: []string{"mas"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}}, "App"},
		{registry.Entry{ID: "npm-global", Category: "package-managers", Tags: []string{"npm", "node"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}}, "CLI"},
		{registry.Entry{ID: "claude-cli", Category: "toolchains", Tags: []string{"claude", "cli"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}}, "CLI"},
	}
	for _, tc := range cases {
		if got := upgradeGroup(tc.entry); got != tc.want {
			t.Errorf("upgradeGroup(%s) = %q, want %q", tc.entry.ID, got, tc.want)
		}
	}
}
