package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

type fakeRunningService struct {
	apps       []running.App
	scanErr    error
	supported  bool
	diagnostic string

	scanCalls    int
	lockCalls    []running.App
	unlockCalls  []string
	lockAllCalls int
	sweepOpts    []running.SweepOptions
	sweepPlans   []running.SweepPlan
	quitPlans    []running.QuitPlan
	quitOpts     []running.QuitOptions

	executeSweepFn func(running.SweepPlan) (running.SweepResult, error)
	executeQuitFn  func(running.QuitPlan) (running.TerminateResult, error)
	planQuitFn     func(running.App, running.QuitOptions) (running.QuitPlan, error)
}

func newFakeRunningService(apps ...running.App) *fakeRunningService {
	return &fakeRunningService{apps: apps, supported: true}
}

func (f *fakeRunningService) Scan(context.Context) (running.ScanResult, error) {
	f.scanCalls++
	if f.scanErr != nil {
		return running.ScanResult{Platform: "darwin", Supported: false}, f.scanErr
	}
	apps := make([]running.App, len(f.apps))
	copy(apps, f.apps)
	return running.ScanResult{
		Platform:   "darwin",
		Supported:  f.supported,
		Diagnostic: f.diagnostic,
		ScannedAt:  time.Unix(1000, 0).UTC(),
		Apps:       apps,
	}, nil
}

func (f *fakeRunningService) Lock(_ context.Context, app running.App) (store.AppLock, error) {
	f.lockCalls = append(f.lockCalls, app)
	for i := range f.apps {
		if f.apps[i].PID == app.PID {
			f.apps[i].Locked = true
		}
	}
	return store.AppLock{LockKey: app.LockKey, AppName: app.Name, BundleID: app.BundleID}, nil
}

func (f *fakeRunningService) Unlock(_ context.Context, lockKey string) error {
	f.unlockCalls = append(f.unlockCalls, lockKey)
	for i := range f.apps {
		if f.apps[i].LockKey == lockKey {
			f.apps[i].Locked = false
		}
	}
	return nil
}

func (f *fakeRunningService) LockAllCurrent(_ context.Context, _ []string) ([]store.AppLock, error) {
	f.lockAllCalls++
	locks := make([]store.AppLock, 0)
	for i := range f.apps {
		app := &f.apps[i]
		if app.Type != running.TypeForeground || app.Protected {
			continue
		}
		app.Locked = true
		locks = append(locks, store.AppLock{LockKey: app.LockKey, AppName: app.Name, BundleID: app.BundleID})
	}
	return locks, nil
}

func (f *fakeRunningService) PlanSweep(_ context.Context, opts running.SweepOptions) (running.SweepPlan, error) {
	f.sweepOpts = append(f.sweepOpts, opts)
	plan := running.SweepPlan{
		GeneratedAt: time.Unix(2000, 0).UTC(),
		Supported:   f.supported,
		Diagnostic:  f.diagnostic,
		Force:       opts.Force,
		Targets:     []running.App{},
	}
	for _, app := range f.apps {
		switch {
		case app.Type != running.TypeForeground && app.Type != "":
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipNotForeground, Detail: string(app.Type)})
		case app.Protected:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipProtected, Detail: app.ProtectReason})
		case app.Locked:
			plan.Skipped = append(plan.Skipped, running.SkippedApp{App: app, Reason: running.SkipLocked, Detail: app.LockKey})
		default:
			plan.Targets = append(plan.Targets, app)
		}
	}
	return plan, nil
}

func (f *fakeRunningService) ExecuteSweep(_ context.Context, plan running.SweepPlan) (running.SweepResult, error) {
	f.sweepPlans = append(f.sweepPlans, plan)
	if f.executeSweepFn != nil {
		return f.executeSweepFn(plan)
	}
	result := running.SweepResult{Force: plan.Force, Results: make([]running.TerminateResult, 0, len(plan.Targets))}
	for _, target := range plan.Targets {
		result.Results = append(result.Results, running.TerminateResult{
			PID:     target.PID,
			LockKey: target.LockKey,
			Status:  running.TerminateTerminated,
		})
		f.removeApp(target.PID)
	}
	return result, nil
}

func (f *fakeRunningService) PlanQuit(_ context.Context, app running.App, opts running.QuitOptions) (running.QuitPlan, error) {
	f.quitOpts = append(f.quitOpts, opts)
	if f.planQuitFn != nil {
		return f.planQuitFn(app, opts)
	}
	plan := running.QuitPlan{
		GeneratedAt: time.Unix(3000, 0).UTC(),
		Supported:   f.supported,
		Diagnostic:  f.diagnostic,
		Force:       opts.Force,
		Target:      app,
	}
	if app.Protected {
		reason := app.ProtectReason
		if reason == "" {
			reason = "protected"
		}
		plan.Skipped = &running.SkippedApp{App: app, Reason: running.SkipProtected, Detail: reason}
		return plan, errors.New("running: target is protected: " + reason)
	}
	if app.Locked && !opts.Force {
		plan.Skipped = &running.SkippedApp{App: app, Reason: running.SkipLocked, Detail: app.LockKey}
		return plan, errors.New("running: target is locked: " + app.LockKey)
	}
	return plan, nil
}

func (f *fakeRunningService) ExecuteQuit(_ context.Context, plan running.QuitPlan) (running.TerminateResult, error) {
	f.quitPlans = append(f.quitPlans, plan)
	if f.executeQuitFn != nil {
		return f.executeQuitFn(plan)
	}
	f.removeApp(plan.Target.PID)
	return running.TerminateResult{
		PID:     plan.Target.PID,
		LockKey: plan.Target.LockKey,
		Status:  running.TerminateTerminated,
	}, nil
}

func (f *fakeRunningService) removeApp(pid int) {
	out := f.apps[:0]
	for _, app := range f.apps {
		if app.PID != pid {
			out = append(out, app)
		}
	}
	f.apps = out
}

func runningTestApp(pid int, name string, locked, protected, hidden bool) running.App {
	return running.App{
		PID:           pid,
		Name:          name,
		BundleID:      "test." + strings.ToLower(strings.ReplaceAll(name, " ", "")),
		LockKey:       "bundle:test." + strings.ToLower(strings.ReplaceAll(name, " ", "")),
		Type:          running.TypeForeground,
		Hidden:        hidden,
		Locked:        locked,
		Protected:     protected,
		ProtectReason: map[bool]string{true: "macOS system-critical bundle"}[protected],
		CPUPercent:    float64(pid%10) + 0.5,
		RSSBytes:      int64(pid) * 1024 * 1024,
		CoalitionPIDs: []int{pid, pid + 1},
	}
}

func enterRunningApps(t *testing.T, svc RunningService) (*Model, *appsTab) {
	t.Helper()
	m := newTestModel(t, Options{HomeDir: t.TempDir(), Entries: sampleEntries(), Running: svc})
	tab := m.tabs[tabApps].(*appsTab)
	tab.loaded = true
	press(m, "7")
	pump(t, m, press(m, "m"))
	if tab.mode != appsModeRunning {
		t.Fatalf("mode = %v, want running", tab.mode)
	}
	return m, tab
}

func TestRunningModeListsForegroundAppsWithMarkersAndSearch(t *testing.T) {
	calc := runningTestApp(710, "Calculator", true, false, false)
	hidden := runningTestApp(2300, "HiddenApp", false, true, true)
	background := runningTestApp(2400, "BackgroundHelper", false, false, false)
	background.Type = running.TypeBackgroundOnly
	background.Name = "BackgroundHelper"
	svc := newFakeRunningService(calc, hidden, background)

	m, tab := enterRunningApps(t, svc)
	view := plainView(m)
	for _, want := range []string{
		"Apps — Running", "switch to Installed", "Calculator", "HiddenApp",
		"LOCKED", "PROTECTED", "HIDDEN", "PID", "PROCS", "710",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("running view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "BackgroundHelper") {
		t.Fatalf("running view listed non-Foreground app:\n%s", view)
	}
	if !strings.Contains(view, "710 MB") || !strings.Contains(view, "0.5%") {
		t.Fatalf("running row missing aggregate metrics:\n%s", view)
	}

	// Fuzzy search narrows running rows.
	press(m, "/")
	press(m, "h")
	press(m, "i")
	press(m, "d")
	view = plainView(m)
	if !strings.Contains(view, "HiddenApp") || strings.Contains(view, "Calculator") {
		t.Fatalf("running search failed:\n%s", view)
	}
	press(m, "esc")
	view = plainView(m)
	if !strings.Contains(view, "Calculator") {
		t.Fatalf("esc did not clear running search:\n%s", view)
	}

	// r refreshes running scan.
	before := svc.scanCalls
	pump(t, m, press(m, "r"))
	if svc.scanCalls <= before {
		t.Fatalf("r did not refresh running scan: calls %d -> %d", before, svc.scanCalls)
	}

	// m returns to Installed mode.
	pump(t, m, press(m, "m"))
	if tab.mode != appsModeInstalled {
		t.Fatalf("mode = %v, want installed", tab.mode)
	}
	view = plainView(m)
	if !strings.Contains(view, "Apps — Installed") || !strings.Contains(view, "switch to Running") {
		t.Fatalf("installed mode header missing:\n%s", view)
	}
}

func TestRunningModeLockToggleProtectedAndLockAll(t *testing.T) {
	calc := runningTestApp(710, "Calculator", false, false, false)
	finder := runningTestApp(500, "Finder", false, true, false)
	svc := newFakeRunningService(calc, finder)

	m, _ := enterRunningApps(t, svc)

	// space locks the highlighted unlocked app and refreshes the row.
	pump(t, m, press(m, "space"))
	if len(svc.lockCalls) != 1 || svc.lockCalls[0].PID != 710 {
		t.Fatalf("space lock calls = %+v, want Calculator", svc.lockCalls)
	}
	if view := plainView(m); !strings.Contains(view, "LOCKED") || !strings.Contains(view, "Locked Calculator") {
		t.Fatalf("locked row/status missing:\n%s", view)
	}

	// l unlocks the same highlighted app.
	pump(t, m, press(m, "l"))
	if len(svc.unlockCalls) != 1 || svc.unlockCalls[0] != calc.LockKey {
		t.Fatalf("l unlock calls = %v, want %q", svc.unlockCalls, calc.LockKey)
	}
	if view := plainView(m); strings.Contains(view, "Locked Calculator") {
		t.Fatalf("unlock status not updated:\n%s", view)
	}

	// Protected rows refuse lock/unlock with a clear explanation.
	press(m, "down")
	press(m, "space")
	view := plainView(m)
	if !strings.Contains(view, "Protected") || !strings.Contains(view, "no lock needed") || !strings.Contains(view, "cannot unlock") {
		t.Fatalf("protected status missing clear message:\n%s", view)
	}
	if len(svc.lockCalls) != 1 || len(svc.unlockCalls) != 1 {
		t.Fatalf("protected toggle must not mutate locks: lock=%d unlock=%d", len(svc.lockCalls), len(svc.unlockCalls))
	}

	// L locks all currently unlocked non-protected Foreground apps.
	pump(t, m, press(m, "L"))
	if svc.lockAllCalls != 1 {
		t.Fatalf("L lock all calls = %d, want 1", svc.lockAllCalls)
	}
	if view := plainView(m); !strings.Contains(view, "Locked 1 Foreground apps") {
		t.Fatalf("lock all status missing:\n%s", view)
	}
}

func TestRunningModeSweepConfirmAndForceStuckBatch(t *testing.T) {
	calc := runningTestApp(710, "Calculator", false, false, false)
	notes := runningTestApp(720, "Notes", true, false, false)
	finder := runningTestApp(500, "Finder", false, true, false)
	svc := newFakeRunningService(calc, notes, finder)
	svc.executeSweepFn = func(plan running.SweepPlan) (running.SweepResult, error) {
		result := running.SweepResult{Force: plan.Force, Results: make([]running.TerminateResult, 0, len(plan.Targets))}
		for _, target := range plan.Targets {
			status := running.TerminateTerminated
			if !plan.Force {
				status = running.TerminateNeedsAttention
			} else {
				status = running.TerminateForceQuit
				svc.removeApp(target.PID)
			}
			result.Results = append(result.Results, running.TerminateResult{
				PID:     target.PID,
				LockKey: target.LockKey,
				Status:  status,
				Detail:  map[bool]string{true: "", false: "graceful timeout"}[plan.Force],
			})
		}
		return result, nil
	}

	m, _ := enterRunningApps(t, svc)
	pump(t, m, press(m, "S"))
	cd, ok := m.dialog.(*confirmDialog)
	if !ok {
		t.Fatalf("S dialog = %T, want *confirmDialog", m.dialog)
	}
	view := plainView(m)
	for _, want := range []string{
		"Sweep unlocked running apps", "Calculator", "Estimated release", "710 MB",
		"1 locked", "1 system/protected", "Notes", "Finder",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("sweep confirmation missing %q:\n%s", want, view)
		}
	}
	if len(svc.sweepPlans) != 0 {
		t.Fatalf("sweep executed before confirmation")
	}

	// Confirm graceful sweep; needs_attention must open a targeted Force Quit dialog.
	cmd := press(m, "y")
	if cmd == nil {
		t.Fatalf("confirm did not return action")
	}
	pump(t, m, cmd)
	if len(svc.sweepPlans) != 1 || svc.sweepPlans[0].Force {
		t.Fatalf("first sweep plans = %+v, want one graceful plan", svc.sweepPlans)
	}
	if len(svc.sweepPlans[0].Targets) != 1 || svc.sweepPlans[0].Targets[0].PID != calc.PID {
		t.Fatalf("graceful sweep targets = %+v, want only Calculator", svc.sweepPlans[0].Targets)
	}
	forceDialog, ok := m.dialog.(*confirmDialog)
	if !ok {
		t.Fatalf("needs_attention dialog = %T, want *confirmDialog", m.dialog)
	}
	if !strings.Contains(forceDialog.title, "Force quit") || forceDialog.confirmLabel != "Force Quit" {
		t.Fatalf("force dialog = title %q label %q", forceDialog.title, forceDialog.confirmLabel)
	}
	view = plainView(m)
	if !strings.Contains(view, "Calculator") || !strings.Contains(view, "graceful timeout") || !strings.Contains(view, "Force Quit") {
		t.Fatalf("force dialog missing stuck app details:\n%s", view)
	}

	// Confirm Force Quit: only the stuck batch is targeted with Force=true.
	cmd = press(m, "y")
	if cmd == nil {
		t.Fatalf("force confirm did not return action")
	}
	pump(t, m, cmd)
	if len(svc.sweepPlans) != 2 {
		t.Fatalf("sweep plan calls = %d, want 2", len(svc.sweepPlans))
	}
	forcePlan := svc.sweepPlans[1]
	if !forcePlan.Force || len(forcePlan.Targets) != 1 || forcePlan.Targets[0].PID != calc.PID {
		t.Fatalf("force plan = %+v, want Force=true targeting Calculator only", forcePlan)
	}
	if m.dialog != nil {
		t.Fatalf("dialog still open after force quit: %T", m.dialog)
	}
	if view := plainView(m); !strings.Contains(view, "Force quit complete") {
		t.Fatalf("force quit status missing:\n%s", view)
	}
	_ = cd
}

func TestRunningModeSingleAppQuitConfirmation(t *testing.T) {
	calc := runningTestApp(710, "Calculator", false, false, false)
	finder := runningTestApp(500, "Finder", false, true, false)
	svc := newFakeRunningService(calc, finder)

	m, _ := enterRunningApps(t, svc)
	pump(t, m, press(m, "x"))
	if _, ok := m.dialog.(*confirmDialog); !ok {
		t.Fatalf("x dialog = %T, want *confirmDialog", m.dialog)
	}
	if len(svc.quitOpts) != 1 || svc.quitOpts[0].Force {
		t.Fatalf("PlanQuit opts = %+v, want graceful", svc.quitOpts)
	}
	view := plainView(m)
	for _, want := range []string{"Quit Calculator", "PID 710", "Bundle", "Quit"} {
		if !strings.Contains(view, want) {
			t.Fatalf("quit confirmation missing %q:\n%s", want, view)
		}
	}
	if len(svc.quitPlans) != 0 {
		t.Fatalf("ExecuteQuit called before confirmation")
	}
	pump(t, m, press(m, "y"))
	if len(svc.quitPlans) != 1 || svc.quitPlans[0].Target.PID != calc.PID {
		t.Fatalf("quit plans = %+v, want Calculator", svc.quitPlans)
	}
	if m.dialog != nil {
		t.Fatalf("dialog still open after quit: %T", m.dialog)
	}
	if view := plainView(m); !strings.Contains(view, "terminated") {
		t.Fatalf("quit status missing:\n%s", view)
	}

	// Protected app quit is refused with status feedback and no dialog.
	pump(t, m, press(m, "down"))
	pump(t, m, press(m, "x"))
	if m.dialog != nil {
		t.Fatalf("protected quit opened dialog: %T", m.dialog)
	}
	view = plainView(m)
	if !strings.Contains(view, "quit blocked") || !strings.Contains(view, "protected") {
		t.Fatalf("protected quit status missing:\n%s", view)
	}
	if len(svc.quitPlans) != 1 {
		t.Fatalf("protected quit executed: %+v", svc.quitPlans)
	}
}

func TestRunningModeUnavailableAndUnsupported(t *testing.T) {
	// Missing service degrades explicitly and m still toggles back.
	m := newTestModel(t, Options{HomeDir: t.TempDir(), Entries: sampleEntries()})
	tab := m.tabs[tabApps].(*appsTab)
	tab.loaded = true
	press(m, "7")
	press(m, "m")
	if view := plainView(m); !strings.Contains(view, "Apps — Running") || !strings.Contains(view, "unavailable") {
		t.Fatalf("missing Running service not surfaced:\n%s", view)
	}
	press(m, "m")
	if tab.mode != appsModeInstalled {
		t.Fatalf("m did not return to Installed without Running service")
	}

	// Unsupported scan surfaces diagnostic instead of pretending empty.
	svc := newFakeRunningService()
	svc.supported = false
	svc.diagnostic = "running-app discovery requires macOS"
	m2, _ := enterRunningApps(t, svc)
	if view := plainView(m2); !strings.Contains(view, "requires macOS") {
		t.Fatalf("unsupported diagnostic missing:\n%s", view)
	}
}

func TestAppsTabModeToggleDoesNotBreakKeys(t *testing.T) {
	// Ensure the new m shortcut does not interfere with existing tab hotkeys.
	m := newTestModel(t, Options{HomeDir: t.TempDir(), Entries: sampleEntries()})
	for i, key := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		press(m, key)
		if int(m.activeTab) != i {
			t.Fatalf("%s -> tab %d, want %d", key, m.activeTab, i)
		}
	}
	// Arbitrary key messages still route to apps search without panic.
	send(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	press(m, "m")
	press(m, "m")
	assertViewFits(t, m)
}
