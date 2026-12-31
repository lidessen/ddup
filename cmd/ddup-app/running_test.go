package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

type scriptedRunningService struct {
	mu sync.Mutex

	scanResult running.ScanResult
	scanErr    error
	locks      []store.AppLock
	listErr    error
	lockErr    error
	unlockErr  error
	lockAllErr error
	planErr    error
	execErr    error

	lockCalls       []running.App
	unlockCalls     []string
	lockAllCalls    [][]string
	planOpts        []running.SweepOptions
	execPlans       []running.SweepPlan
	executeOutcomes map[string][]running.TerminateResult
}

func (f *scriptedRunningService) Scan(context.Context) (running.ScanResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scanResult, f.scanErr
}

func (f *scriptedRunningService) ListLocks(context.Context) ([]store.AppLock, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]store.AppLock(nil), f.locks...), nil
}

func (f *scriptedRunningService) Lock(_ context.Context, app running.App) (store.AppLock, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lockCalls = append(f.lockCalls, app)
	if f.lockErr != nil {
		return store.AppLock{}, f.lockErr
	}
	lock := store.AppLock{LockKey: app.LockKey, BundleID: app.BundleID, AppName: app.Name, BundlePath: app.BundlePath}
	f.locks = append(f.locks, lock)
	f.applyLockLocked(app.LockKey, true)
	return lock, nil
}

func (f *scriptedRunningService) Unlock(_ context.Context, lockKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlockCalls = append(f.unlockCalls, lockKey)
	if f.unlockErr != nil {
		return f.unlockErr
	}
	kept := f.locks[:0]
	for _, lock := range f.locks {
		if lock.LockKey != lockKey {
			kept = append(kept, lock)
		}
	}
	f.locks = kept
	f.applyLockLocked(lockKey, false)
	return nil
}

func (f *scriptedRunningService) LockAllCurrent(_ context.Context, excludeKeys []string) ([]store.AppLock, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lockAllCalls = append(f.lockAllCalls, append([]string(nil), excludeKeys...))
	if f.lockAllErr != nil {
		return nil, f.lockAllErr
	}
	excluded := map[string]bool{}
	for _, key := range excludeKeys {
		excluded[key] = true
	}
	var added []store.AppLock
	for i := range f.scanResult.Apps {
		app := &f.scanResult.Apps[i]
		if app.Type != running.TypeForeground || app.Protected || excluded[app.LockKey] || app.LockKey == "" {
			continue
		}
		found := false
		for j := range f.locks {
			if f.locks[j].LockKey == app.LockKey {
				found = true
				break
			}
		}
		if !found {
			lock := store.AppLock{LockKey: app.LockKey, BundleID: app.BundleID, AppName: app.Name, BundlePath: app.BundlePath}
			f.locks = append(f.locks, lock)
			added = append(added, lock)
		}
		app.Locked = true
	}
	return added, nil
}

func (f *scriptedRunningService) applyLockLocked(lockKey string, locked bool) {
	for i := range f.scanResult.Apps {
		if f.scanResult.Apps[i].LockKey == lockKey {
			f.scanResult.Apps[i].Locked = locked
		}
	}
}

func (f *scriptedRunningService) PlanSweep(_ context.Context, opts running.SweepOptions) (running.SweepPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.planOpts = append(f.planOpts, opts)
	if f.planErr != nil {
		return running.SweepPlan{}, f.planErr
	}
	plan := running.SweepPlan{
		GeneratedAt: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		Supported:   f.scanResult.Supported,
		Diagnostic:  f.scanResult.Diagnostic,
		Force:       opts.Force,
		Timeout:     opts.Timeout,
		Targets:     []running.App{},
	}
	only := map[string]bool{}
	for _, key := range opts.OnlyKeys {
		only[key] = true
	}
	exclude := map[string]bool{}
	for _, key := range opts.ExcludeKeys {
		exclude[key] = true
	}
	for _, app := range f.scanResult.Apps {
		switch {
		case app.Type != running.TypeForeground:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipNotForeground})
		case app.Protected:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipProtected, Detail: app.ProtectReason})
		case app.Locked:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipLocked, Detail: app.LockKey})
		case exclude[app.LockKey]:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipExcluded, Detail: app.LockKey})
		case len(only) > 0 && !only[app.LockKey]:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipNotSelected, Detail: app.LockKey})
		default:
			plan.Targets = append(plan.Targets, app)
		}
	}
	return plan, nil
}

func (f *scriptedRunningService) ExecuteSweep(_ context.Context, plan running.SweepPlan) (running.SweepResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execPlans = append(f.execPlans, plan)
	timeout := plan.Timeout
	if timeout <= 0 {
		if plan.Force {
			timeout = running.DefaultForceTimeout
		} else {
			timeout = running.DefaultGracefulTimeout
		}
	}
	result := running.SweepResult{Force: plan.Force, Timeout: timeout, Results: make([]running.TerminateResult, len(plan.Targets))}
	if f.execErr != nil {
		return result, f.execErr
	}
	for i, target := range plan.Targets {
		status := running.TerminateTerminated
		if plan.Force {
			status = running.TerminateForceQuit
		}
		if outcomes, ok := f.executeOutcomes[target.LockKey]; ok && i < len(outcomes) {
			status = outcomes[i].Status
		}
		result.Results[i] = running.TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: status}
	}
	return result, nil
}

func newSlice4RunningBridge(t *testing.T, svc RunningService, rec *eventRecorder) *Bridge {
	t.Helper()
	opts := BridgeOptions{RunningService: svc}
	if rec != nil {
		opts.Emit = rec.emit
	}
	return newTestBridge(t, opts)
}

func slice4RunningFixture() running.ScanResult {
	return running.ScanResult{
		Platform:  "darwin",
		Supported: true,
		ScannedAt: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		Apps: []running.App{
			{PID: 500, Name: "Finder", BundleID: "com.apple.finder", Type: running.TypeForeground, LockKey: "bundle:com.apple.finder", Protected: true, ProtectReason: "system", RSSBytes: 50_000},
			{PID: 700, Name: "Safari", BundleID: "com.apple.Safari", Type: running.TypeForeground, LockKey: "bundle:com.apple.safari", RSSBytes: 1_000_000},
			{PID: 710, Name: "MultiApp", BundleID: "com.example.multi", Type: running.TypeForeground, LockKey: "bundle:com.example.multi", RSSBytes: 40_000, Hidden: true},
			{PID: 711, Name: "MultiApp", BundleID: "com.example.multi", Type: running.TypeForeground, LockKey: "bundle:com.example.multi", RSSBytes: 60_000},
			{PID: 892, Name: "Dock", BundleID: "com.apple.dock", Type: running.TypeUIElement, LockKey: "bundle:com.apple.dock"},
		},
	}
}

func TestBridgeGetRunningAppsFiltersForegroundAndSummarizes(t *testing.T) {
	svc := &scriptedRunningService{scanResult: slice4RunningFixture()}
	b := newSlice4RunningBridge(t, svc, nil)

	snap, err := b.GetRunningApps()
	if err != nil {
		t.Fatalf("GetRunningApps: %v", err)
	}
	if !snap.Supported || snap.Platform != "darwin" {
		t.Fatalf("snapshot support = %+v", snap)
	}
	if len(snap.Apps) != 4 {
		t.Fatalf("apps = %d, want 4 foreground instances: %+v", len(snap.Apps), snap.Apps)
	}
	for _, app := range snap.Apps {
		if app.Type != string(running.TypeForeground) {
			t.Fatalf("non-foreground app leaked: %+v", app)
		}
	}
	want := RunningAppsSummaryDTO{Total: 3, Locked: 0, Protected: 1, Unlocked: 2, ReclaimableBytes: 1_100_000}
	if snap.Summary != want {
		t.Fatalf("summary = %+v, want %+v", snap.Summary, want)
	}
	if snap.Locks == nil || snap.Apps == nil {
		t.Fatal("snapshot slices must be non-nil")
	}
}

func TestBridgeSetAppLockAndUnlockBroadcastsSnapshot(t *testing.T) {
	rec := &eventRecorder{}
	svc := &scriptedRunningService{scanResult: slice4RunningFixture()}
	b := newSlice4RunningBridge(t, svc, rec)

	snap, err := b.SetAppLock(SetAppLockRequestDTO{LockKey: "bundle:com.apple.safari", Locked: true})
	if err != nil {
		t.Fatalf("SetAppLock lock: %v", err)
	}
	if len(svc.lockCalls) != 1 || svc.lockCalls[0].PID != 700 {
		t.Fatalf("Lock calls = %+v", svc.lockCalls)
	}
	if snap.Summary.Locked != 1 || len(snap.Locks) != 1 || snap.Locks[0].LockKey != "bundle:com.apple.safari" {
		t.Fatalf("snapshot after lock = %+v", snap)
	}
	events := rec.payloads(EventRunningApps)
	if len(events) != 1 {
		t.Fatalf("running-apps events = %d, want 1", len(events))
	}
	if ev, ok := events[0].(RunningAppsSnapshotDTO); !ok || ev.Summary.Locked != 1 {
		t.Fatalf("event payload = %#v", events[0])
	}

	unlocked, err := b.SetAppLock(SetAppLockRequestDTO{LockKey: "bundle:com.apple.safari", Locked: false})
	if err != nil {
		t.Fatalf("SetAppLock unlock: %v", err)
	}
	if len(svc.unlockCalls) != 1 || svc.unlockCalls[0] != "bundle:com.apple.safari" {
		t.Fatalf("Unlock calls = %+v", svc.unlockCalls)
	}
	if unlocked.Summary.Locked != 0 || len(unlocked.Locks) != 0 {
		t.Fatalf("snapshot after unlock = %+v", unlocked)
	}
	if len(rec.payloads(EventRunningApps)) != 2 {
		t.Fatalf("running-apps events after unlock = %d, want 2", len(rec.payloads(EventRunningApps)))
	}

	if _, err := b.SetAppLock(SetAppLockRequestDTO{LockKey: "bundle:missing", Locked: true}); err == nil {
		t.Fatal("SetAppLock accepted unknown app")
	}
	if _, err := b.SetAppLock(SetAppLockRequestDTO{Locked: false}); !errors.Is(err, store.ErrInvalidAppLock) {
		t.Fatalf("SetAppLock empty unlock error = %v, want ErrInvalidAppLock", err)
	}
}

func TestBridgeLockCurrentAppsHonorsExclusionsAndBroadcasts(t *testing.T) {
	rec := &eventRecorder{}
	svc := &scriptedRunningService{scanResult: slice4RunningFixture()}
	b := newSlice4RunningBridge(t, svc, rec)

	snap, err := b.LockCurrentApps(LockCurrentAppsRequestDTO{ExcludeKeys: []string{"bundle:com.example.multi"}})
	if err != nil {
		t.Fatalf("LockCurrentApps: %v", err)
	}
	if len(svc.lockAllCalls) != 1 || len(svc.lockAllCalls[0]) != 1 || svc.lockAllCalls[0][0] != "bundle:com.example.multi" {
		t.Fatalf("LockAllCurrent calls = %+v", svc.lockAllCalls)
	}
	if snap.Summary.Locked != 1 || snap.Summary.Unlocked != 1 {
		t.Fatalf("summary after lock current = %+v", snap.Summary)
	}
	if len(rec.payloads(EventRunningApps)) != 1 {
		t.Fatalf("running-apps events = %d, want 1", len(rec.payloads(EventRunningApps)))
	}
}

func TestBridgeSweepAppsDryRunExecuteNeedsAttentionAndForce(t *testing.T) {
	rec := &eventRecorder{}
	svc := &scriptedRunningService{
		scanResult: slice4RunningFixture(),
		executeOutcomes: map[string][]running.TerminateResult{
			"bundle:com.apple.safari":  {{Status: running.TerminateNeedsAttention, Detail: "still running"}},
			"bundle:com.example.multi": {{Status: running.TerminateTerminated}},
		},
	}
	b := newSlice4RunningBridge(t, svc, rec)

	dry, err := b.SweepApps(SweepAppsRequestDTO{
		DryRun:      true,
		Force:       false,
		ExcludeKeys: []string{"bundle:com.example.multi"},
		TimeoutMs:   2500,
	})
	if err != nil {
		t.Fatalf("SweepApps dryRun: %v", err)
	}
	if !dry.DryRun || len(dry.Targets) != 1 || dry.Targets[0].PID != 700 || len(dry.Results) != 0 {
		t.Fatalf("dry run report = %+v", dry)
	}
	if dry.TimeoutMs != 2500 || len(svc.planOpts) != 1 || svc.planOpts[0].Timeout != 2500*time.Millisecond {
		t.Fatalf("dry run timeout = %d opts=%+v", dry.TimeoutMs, svc.planOpts)
	}
	if len(svc.execPlans) != 0 {
		t.Fatal("dry run executed the sweep")
	}
	if len(rec.payloads(EventRunningApps)) != 0 {
		t.Fatal("dry run emitted a running-apps event")
	}

	// Remove exclusion so both unlocked apps are targeted by the real sweep.
	rec.reset()
	report, err := b.SweepApps(SweepAppsRequestDTO{TimeoutMs: 0})
	if err != nil {
		t.Fatalf("SweepApps execute: %v", err)
	}
	if report.DryRun || len(report.Results) != 3 {
		t.Fatalf("execute report = %+v", report)
	}
	if len(report.NeedsAttention) != 1 || report.NeedsAttention[0].LockKey != "bundle:com.apple.safari" {
		t.Fatalf("needs attention = %+v", report.NeedsAttention)
	}
	if report.Terminated != 2 {
		t.Fatalf("counts/report = %+v", report)
	}
	if report.TimeoutMs != running.DefaultGracefulTimeout.Milliseconds() {
		t.Fatalf("default timeout = %d", report.TimeoutMs)
	}
	if len(rec.payloads(EventRunningApps)) != 1 {
		t.Fatalf("running-apps events after execute = %d, want 1", len(rec.payloads(EventRunningApps)))
	}

	// Force quit only the needs_attention key.
	rec.reset()
	forced, err := b.SweepApps(SweepAppsRequestDTO{
		Force:    true,
		OnlyKeys: []string{"bundle:com.apple.safari"},
	})
	if err != nil {
		t.Fatalf("SweepApps force: %v", err)
	}
	if len(svc.planOpts) < 3 {
		t.Fatalf("PlanSweep calls = %d", len(svc.planOpts))
	}
	lastOpts := svc.planOpts[len(svc.planOpts)-1]
	if !lastOpts.Force || len(lastOpts.OnlyKeys) != 1 || lastOpts.OnlyKeys[0] != "bundle:com.apple.safari" {
		t.Fatalf("force options = %+v", lastOpts)
	}
	if len(forced.Targets) != 1 || forced.Targets[0].LockKey != "bundle:com.apple.safari" || forced.Results[0].Status != string(running.TerminateNeedsAttention) {
		// The fake's outcome map still returns needs_attention for PID 700.
		t.Fatalf("force report = %+v", forced)
	}
	if len(rec.payloads(EventRunningApps)) != 1 {
		t.Fatalf("running-apps events after force = %d, want 1", len(rec.payloads(EventRunningApps)))
	}
}

func TestBridgeSweepAppsRespectsCloseGuardAndPropagatesErrors(t *testing.T) {
	svc := &scriptedRunningService{scanResult: slice4RunningFixture(), planErr: errors.New("plan boom")}
	b := newSlice4RunningBridge(t, svc, nil)
	if _, err := b.SweepApps(SweepAppsRequestDTO{}); err == nil || !strings.Contains(err.Error(), "plan boom") {
		t.Fatalf("SweepApps error = %v", err)
	}
	if _, err := b.GetRunningApps(); err != nil {
		t.Fatalf("GetRunningApps after plan error: %v", err)
	}
	if err := b.beginExecution(); err != nil {
		t.Fatalf("beginExecution: %v", err)
	}
	b.endExecution()
	b.execMu.Lock()
	b.closing = true
	b.execMu.Unlock()
	if _, err := b.SweepApps(SweepAppsRequestDTO{}); !errors.Is(err, errBridgeClosing) {
		t.Fatalf("SweepApps closing error = %v, want errBridgeClosing", err)
	}
	if _, err := b.SetAppLock(SetAppLockRequestDTO{LockKey: "bundle:com.apple.safari", Locked: true}); !errors.Is(err, errBridgeClosing) {
		t.Fatalf("SetAppLock closing error = %v, want errBridgeClosing", err)
	}
}
