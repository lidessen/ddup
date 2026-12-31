package running

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/store"
)

type fakeRunner struct {
	mu    sync.Mutex
	ls    []byte
	ps    []byte
	lsErr error
	psErr error
	calls []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.mu.Unlock()
	switch name {
	case "/usr/bin/lsappinfo":
		if f.lsErr != nil {
			return nil, f.lsErr
		}
		return f.ls, nil
	case "/bin/ps":
		if f.psErr != nil {
			return nil, f.psErr
		}
		return f.ps, nil
	default:
		return nil, fmt.Errorf("unexpected command %s %v", name, args)
	}
}

func (f *fakeRunner) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type fakeTerminator struct {
	mu       sync.Mutex
	calls    int
	targets  []TerminateTarget
	force    bool
	timeout  time.Duration
	outcomes func([]TerminateTarget) []TerminateResult
}

func (f *fakeTerminator) Terminate(_ context.Context, targets []TerminateTarget, force bool, timeout time.Duration) []TerminateResult {
	f.mu.Lock()
	f.calls++
	f.targets = append([]TerminateTarget(nil), targets...)
	f.force = force
	f.timeout = timeout
	fn := f.outcomes
	f.mu.Unlock()
	if fn != nil {
		return fn(targets)
	}
	results := make([]TerminateResult, len(targets))
	for i, target := range targets {
		results[i] = TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: defaultTestTerminateStatus(force)}
	}
	return results
}

func defaultTestTerminateStatus(force bool) TerminateStatus {
	if force {
		return TerminateForceQuit
	}
	return TerminateTerminated
}

func (f *fakeTerminator) snapshot() (calls int, targets []TerminateTarget, force bool, timeout time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]TerminateTarget(nil), f.targets...), f.force, f.timeout
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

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

func requireDarwin(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("macOS discovery fixture test")
	}
}

func newTestService(t *testing.T, runner CommandRunner, terminator Terminator, opts ...Option) (*Service, string, *testClock) {
	t.Helper()
	clock := &testClock{t: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}
	path := filepath.Join(t.TempDir(), "state", "state.db")
	all := []Option{
		WithRunner(runner),
		WithTerminator(terminator),
		WithStorePath(path),
		WithSelfPID(2100),
		WithNow(clock.Now),
	}
	all = append(all, opts...)
	svc := NewService(all...)
	t.Cleanup(func() { _ = svc.Close() })
	return svc, path, clock
}

func appByPID(t *testing.T, apps []App, pid int) App {
	t.Helper()
	for _, app := range apps {
		if app.PID == pid {
			return app
		}
	}
	t.Fatalf("app PID %d not found in %+v", pid, apps)
	return App{}
}

func TestScanFixtureCommandsProtectionAndReadOnlyStore(t *testing.T) {
	requireDarwin(t)
	runner := &fakeRunner{ls: []byte(fixtureLSAppInfo), ps: []byte(fixturePS)}
	svc, path, _ := newTestService(t, runner, &fakeTerminator{})
	ctx := context.Background()

	result, err := svc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !result.Supported || result.Diagnostic != "" {
		t.Fatalf("Scan status = supported:%v diag:%q", result.Supported, result.Diagnostic)
	}
	if len(result.Apps) != 11 {
		t.Fatalf("Scan apps = %d, want 11", len(result.Apps))
	}
	calls := runner.Calls()
	wantCalls := []string{
		"/usr/bin/lsappinfo list",
		"/bin/ps -axo pid=,ppid=,pcpu=,rss=,comm=",
	}
	if len(calls) != 2 || calls[0] != wantCalls[0] || calls[1] != wantCalls[1] {
		t.Fatalf("runner calls = %#v, want %#v", calls, wantCalls)
	}

	terminal := appByPID(t, result.Apps, 2000)
	if !terminal.Protected || !strings.Contains(terminal.ProtectReason, "2000") {
		t.Errorf("Terminal should be host-terminal protected: %+v", terminal)
	}
	testApp := appByPID(t, result.Apps, 2200)
	if testApp.Protected {
		t.Errorf("shared-coalition child app must not be protected: %+v", testApp)
	}
	finder := appByPID(t, result.Apps, 500)
	if !finder.Protected {
		t.Errorf("Finder should be hard protected: %+v", finder)
	}
	calc := appByPID(t, result.Apps, 710)
	if calc.Protected {
		t.Errorf("Calculator is a user app, not hard protected: %+v", calc)
	}
	hidden := appByPID(t, result.Apps, 2300)
	if !hidden.Hidden || hidden.Protected {
		t.Errorf("hidden Foreground app mismatch: %+v", hidden)
	}

	// Read-only paths must not create state.db or its directory when missing.
	if _, err := svc.ListLocks(ctx); err != nil {
		t.Fatalf("ListLocks: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Scan/ListLocks created state.db: stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Scan/ListLocks created state directory: stat err=%v", err)
	}
}

func TestScanPropagatesDiscoveryErrors(t *testing.T) {
	requireDarwin(t)
	for _, tc := range []struct {
		name string
		ls   error
		ps   error
	}{
		{"lsappinfo fails", errors.New("lsappinfo boom"), nil},
		{"ps fails", nil, errors.New("ps boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{ls: []byte(fixtureLSAppInfo), ps: []byte(fixturePS), lsErr: tc.ls, psErr: tc.ps}
			svc, _, _ := newTestService(t, runner, &fakeTerminator{})
			if _, err := svc.Scan(context.Background()); err == nil {
				t.Fatal("Scan succeeded despite command failure")
			}
		})
	}
}

func TestLockUnlockLockCurrentMultiInstanceAndMetadata(t *testing.T) {
	requireDarwin(t)
	runner := &fakeRunner{ls: []byte(fixtureLSAppInfo), ps: []byte(fixturePS)}
	svc, path, clock := newTestService(t, runner, &fakeTerminator{})
	ctx := context.Background()

	lock, err := svc.LockCurrent(ctx, "com.example.multi")
	if err != nil {
		t.Fatalf("LockCurrent multi: %v", err)
	}
	if lock.LockKey != "bundle:com.example.multi" || lock.AppName != "MultiApp" || !lock.CreatedAt.Equal(clock.Now()) {
		t.Fatalf("locked record = %+v", lock)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Lock did not create state database: %v", err)
	}

	// Refreshing metadata preserves created_at.
	clock.Advance(time.Hour)
	updated, err := svc.Lock(ctx, App{PID: 2500, Name: "Multi Renamed", BundleID: "com.example.multi", BundlePath: "/Applications/Multi.app"})
	if err != nil {
		t.Fatalf("Lock refresh: %v", err)
	}
	if updated.AppName != "Multi Renamed" {
		t.Errorf("refreshed name = %q", updated.AppName)
	}
	if !updated.CreatedAt.Equal(lock.CreatedAt) {
		t.Errorf("created_at = %v, want preserved %v", updated.CreatedAt, lock.CreatedAt)
	}

	scan, err := svc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan after lock: %v", err)
	}
	for _, pid := range []int{2500, 2501} {
		app := appByPID(t, scan.Apps, pid)
		if !app.Locked || app.LockKey != "bundle:com.example.multi" {
			t.Errorf("multi instance PID %d not locked: %+v", pid, app)
		}
	}
	if appByPID(t, scan.Apps, 2200).Locked {
		t.Error("unrelated app marked locked")
	}

	// Lock a NULL-bundle fallback app via its name/path key.
	pathLock, err := svc.LockCurrent(ctx, "My Tool")
	if err != nil {
		t.Fatalf("LockCurrent null bundle: %v", err)
	}
	if pathLock.LockKey != "path:/opt/tools/My Tool" || pathLock.BundleID != "" {
		t.Errorf("path lock = %+v", pathLock)
	}
	locks, err := svc.ListLocks(ctx)
	if err != nil {
		t.Fatalf("ListLocks: %v", err)
	}
	if len(locks) != 2 {
		t.Fatalf("locks = %+v, want 2", locks)
	}

	if _, err := svc.ResolveTarget(ctx, "2410"); err != nil {
		t.Fatalf("ResolveTarget PID: %v", err)
	}
	if app, err := svc.ResolveTarget(ctx, "bundle:com.example.multi"); err != nil || app.PID != 2500 {
		t.Fatalf("ResolveTarget shared key = (%+v, %v), want PID 2500", app, err)
	}
	if _, err := svc.ResolveTarget(ctx, "missing-app"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("ResolveTarget missing = %v, want ErrTargetNotFound", err)
	}
	if _, err := svc.ResolveTarget(ctx, ""); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("ResolveTarget empty = %v, want ErrInvalidTarget", err)
	}
	if _, err := svc.ResolveTarget(ctx, "999999"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("ResolveTarget unknown PID = %v, want ErrTargetNotFound", err)
	}
	if _, err := svc.Lock(ctx, App{PID: 1}); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("Lock without key = %v, want ErrInvalidTarget", err)
	}

	ambiguous, err := resolveTargetFromApps([]App{
		{PID: 10, Name: "Same", LockKey: "bundle:a"},
		{PID: 11, Name: "Same", LockKey: "bundle:b"},
	}, "Same")
	if !errors.Is(err, ErrAmbiguousTarget) || ambiguous.PID != 0 {
		t.Errorf("ambiguous resolution = (%+v, %v), want ErrAmbiguousTarget", ambiguous, err)
	}

	if err := svc.Unlock(ctx, "bundle:com.example.multi"); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if err := svc.Unlock(ctx, "bundle:absent"); err != nil {
		t.Fatalf("Unlock absent: %v", err)
	}
	if err := svc.Unlock(ctx, " "); !errors.Is(err, store.ErrInvalidAppLock) {
		t.Errorf("Unlock blank = %v, want ErrInvalidAppLock", err)
	}
	scan, err = svc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan after unlock: %v", err)
	}
	if appByPID(t, scan.Apps, 2500).Locked || appByPID(t, scan.Apps, 2501).Locked {
		t.Error("multi instances stayed locked after unlock")
	}
	if !appByPID(t, scan.Apps, 2410).Locked {
		t.Error("unrelated path lock was removed")
	}
}

func TestPlanSweepFiltersForegroundLocksAndProtection(t *testing.T) {
	requireDarwin(t)
	runner := &fakeRunner{ls: []byte(fixtureLSAppInfo), ps: []byte(fixturePS)}
	svc, _, _ := newTestService(t, runner, &fakeTerminator{})
	ctx := context.Background()

	plan, err := svc.PlanSweep(ctx, SweepOptions{})
	if err != nil {
		t.Fatalf("PlanSweep: %v", err)
	}
	if !plan.Supported {
		t.Fatal("plan not supported on darwin fixture")
	}
	wantTargets := map[int]bool{700: true, 710: true, 2200: true, 2300: true, 2410: true, 2500: true, 2501: true}
	if len(plan.Targets) != len(wantTargets) {
		t.Fatalf("targets = %+v, want PIDs %v", plan.Targets, wantTargets)
	}
	for _, target := range plan.Targets {
		if !wantTargets[target.PID] {
			t.Errorf("unexpected sweep target PID %d", target.PID)
		}
		if target.Type != TypeForeground {
			t.Errorf("non-Foreground target included: %+v", target)
		}
		if target.Protected || target.Locked {
			t.Errorf("protected/locked target included: %+v", target)
		}
	}
	if len(plan.Skipped) != 4 {
		t.Fatalf("skipped = %+v, want 4", plan.Skipped)
	}
	reasons := make(map[int]SkipReason)
	for _, skip := range plan.Skipped {
		reasons[skip.App.PID] = skip.Reason
	}
	if reasons[500] != SkipProtected || reasons[2000] != SkipProtected || reasons[892] != SkipNotForeground || reasons[2400] != SkipNotForeground {
		t.Errorf("skip reasons = %+v", reasons)
	}

	if _, err := svc.LockCurrent(ctx, "com.example.multi"); err != nil {
		t.Fatalf("Lock multi: %v", err)
	}
	forcedPlan, err := svc.PlanSweep(ctx, SweepOptions{Force: true})
	if err != nil {
		t.Fatalf("PlanSweep forced: %v", err)
	}
	if !forcedPlan.Force {
		t.Fatal("plan Force flag not set")
	}
	lockedSkipped := 0
	for _, skip := range forcedPlan.Skipped {
		if skip.Reason == SkipLocked {
			lockedSkipped++
			if skip.App.PID != 2500 && skip.App.PID != 2501 {
				t.Errorf("unexpected locked app PID %d", skip.App.PID)
			}
		}
	}
	if lockedSkipped != 2 {
		t.Errorf("locked skipped = %d, want 2 even with --force", lockedSkipped)
	}
	if len(forcedPlan.Targets) != len(wantTargets)-2 {
		t.Errorf("forced targets = %d, want %d", len(forcedPlan.Targets), len(wantTargets)-2)
	}
}

func TestExecuteSweepUsesFreshScanAndPropagatesOutcomes(t *testing.T) {
	requireDarwin(t)
	runner := &fakeRunner{ls: []byte(fixtureLSAppInfo), ps: []byte(fixturePS)}
	terminator := &fakeTerminator{outcomes: func(targets []TerminateTarget) []TerminateResult {
		results := make([]TerminateResult, len(targets))
		for i, target := range targets {
			status := TerminateTerminated
			detail := ""
			if target.PID == 710 {
				status = TerminateNeedsAttention
				detail = "still running"
			}
			results[i] = TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: status, Detail: detail}
		}
		return results
	}}
	svc, _, _ := newTestService(t, runner, terminator)
	ctx := context.Background()

	plan, err := svc.PlanSweep(ctx, SweepOptions{})
	if err != nil {
		t.Fatalf("PlanSweep: %v", err)
	}
	if err := svc.Unlock(ctx, "bundle:com.example.multi"); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	result, err := svc.ExecuteSweep(ctx, plan)
	if err != nil {
		t.Fatalf("ExecuteSweep graceful: %v", err)
	}
	calls, targets, force, timeout := terminator.snapshot()
	if calls != 1 || len(targets) != len(plan.Targets) || force || timeout != DefaultGracefulTimeout {
		t.Fatalf("terminator call = calls:%d targets:%d force:%v timeout:%v", calls, len(targets), force, timeout)
	}
	if result.Force || result.Timeout != DefaultGracefulTimeout || len(result.Results) != len(plan.Targets) {
		t.Fatalf("sweep result = %+v", result)
	}
	var calcResult TerminateResult
	for _, r := range result.Results {
		if r.PID == 710 {
			calcResult = r
		}
	}
	if calcResult.Status != TerminateNeedsAttention || calcResult.Detail != "still running" {
		t.Errorf("Calculator outcome = %+v", calcResult)
	}

	forcePlan := plan
	forcePlan.Force = true
	forcePlan.Timeout = 0
	forceResult, err := svc.ExecuteSweep(ctx, forcePlan)
	if err != nil {
		t.Fatalf("ExecuteSweep force: %v", err)
	}
	_, _, force, timeout = terminator.snapshot()
	if !force || timeout != DefaultForceTimeout || !forceResult.Force {
		t.Fatalf("force sweep call force=%v timeout=%v result.Force=%v", force, timeout, forceResult.Force)
	}
}

func TestExecuteSweepRevalidatesForgedPlan(t *testing.T) {
	requireDarwin(t)
	runner := &fakeRunner{ls: []byte(fixtureLSAppInfo), ps: []byte(fixturePS)}
	terminator := &fakeTerminator{}
	svc, _, _ := newTestService(t, runner, terminator)
	ctx := context.Background()

	if _, err := svc.LockCurrent(ctx, "com.example.multi"); err != nil {
		t.Fatalf("Lock multi: %v", err)
	}
	scan, err := svc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	finder := appByPID(t, scan.Apps, 500)
	terminal := appByPID(t, scan.Apps, 2000)
	dock := appByPID(t, scan.Apps, 892)
	multi := appByPID(t, scan.Apps, 2500)
	testApp := appByPID(t, scan.Apps, 2200)

	forged := SweepPlan{
		Force: true,
		Targets: []App{
			finder,
			terminal,
			dock,
			multi,
			{PID: 700, LockKey: "bundle:com.evil", BundleID: "com.evil"},
			{PID: 999999, LockKey: "bundle:missing"},
			testApp,
		},
	}
	result, err := svc.ExecuteSweep(ctx, forged)
	if err != nil {
		t.Fatalf("ExecuteSweep forged: %v", err)
	}
	calls, targets, force, _ := terminator.snapshot()
	if calls != 1 || len(targets) != 1 || targets[0].PID != 2200 || !force {
		t.Fatalf("terminator call = calls:%d targets:%+v force:%v", calls, targets, force)
	}
	wantStatuses := []TerminateStatus{
		TerminateSkipped, // Finder protected
		TerminateSkipped, // Terminal host protected
		TerminateSkipped, // Dock UIElement
		TerminateSkipped, // Multi locked
		TerminateFailed,  // identity mismatch
		TerminateAlreadyExited,
		TerminateForceQuit,
	}
	if len(result.Results) != len(wantStatuses) {
		t.Fatalf("results = %+v", result.Results)
	}
	for i, want := range wantStatuses {
		if result.Results[i].Status != want {
			t.Errorf("result[%d] PID %d status = %q, want %q (detail %q)", i, result.Results[i].PID, result.Results[i].Status, want, result.Results[i].Detail)
		}
	}

	// Even a forged force plan containing only hard-protected apps never calls
	// the terminator.
	terminator2 := &fakeTerminator{}
	svc2, _, _ := newTestService(t, runner, terminator2)
	onlyProtected := SweepPlan{Force: true, Targets: []App{finder, terminal}}
	res2, err := svc2.ExecuteSweep(ctx, onlyProtected)
	if err != nil {
		t.Fatalf("ExecuteSweep protected: %v", err)
	}
	if calls, _, _, _ := terminator2.snapshot(); calls != 0 {
		t.Fatalf("terminator called %d times for protected-only plan", calls)
	}
	for i, r := range res2.Results {
		if r.Status != TerminateSkipped {
			t.Errorf("protected result[%d] = %+v, want skipped", i, r)
		}
	}
}

func TestScanRexAncestorPathProtection(t *testing.T) {
	requireDarwin(t)
	const ls = ` 1) "Rex" ASN:0x0-0x1001: 
    bundleID="com.superlogical.rex"
    bundle path="/Applications/Rex.app"
    executable path="/Applications/Rex.app/Contents/MacOS/Rex"
    pid = 879 token=[sess=100 pid=879] type="Foreground" flavor=3 Version="1"
    coalition: 893  { 879 1393 1394 }
 2) "Other" ASN:0x0-0x2002: 
    bundleID="com.example.other"
    bundle path="/Applications/Other.app"
    executable path="/Applications/Other.app/Contents/MacOS/Other"
    pid = 900 token=[sess=100 pid=900] type="Foreground" flavor=3 Version="1"
    coalition: 900
`
	const ps = `879 1 0.5 1000 /Applications/Rex.app/Contents/MacOS/Rex
900 1 0.5 1000 /Applications/Other.app/Contents/MacOS/Other
2600 1 0.1 500 /Users/lidessen/Library/Application Support/com.superlogical.rex/RexServer/Versions/1/RexServer
2700 2600 0.1 500 /bin/zsh
2800 2700 0.1 500 /usr/local/bin/ddup
1 0 0.0 100 /sbin/launchd
`
	runner := &fakeRunner{ls: []byte(ls), ps: []byte(ps)}
	svc, _, _ := newTestService(t, runner, &fakeTerminator{}, WithSelfPID(2800))
	result, err := svc.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	rex := appByPID(t, result.Apps, 879)
	if !rex.Protected || !strings.Contains(rex.ProtectReason, "host ancestor") {
		t.Errorf("Rex should be protected through ancestor Application Support path: %+v", rex)
	}
	other := appByPID(t, result.Apps, 900)
	if other.Protected {
		t.Errorf("unrelated app wrongly protected: %+v", other)
	}
}
