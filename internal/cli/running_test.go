package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/running"
)

const cliRunningFixtureLS = ` 1) "Finder" ASN:0x0-0x1001: 
    bundleID="com.apple.finder"
    bundle path="/System/Library/CoreServices/Finder.app"
    executable path="/System/Library/CoreServices/Finder.app/Contents/MacOS/Finder"
    pid = 500 token=[sess=100 pid=500] type="Foreground" flavor=3 Version="1" fileType="FNDR"
    coalition: 404
 2) "Dock" ASN:0x0-0x2002: 
    bundleID="com.apple.dock"
    bundle path="/System/Library/CoreServices/Dock.app"
    executable path="/System/Library/CoreServices/Dock.app/Contents/MacOS/Dock"
    pid = 892 token=[sess=100 pid=892] type="UIElement" flavor=4 Version="1" fileType="APPL"
    coalition: 919  { 892 929 930 }
 3) "Terminal" ASN:0x0-0x3003: 
    bundleID="com.apple.Terminal"
    bundle path="/Applications/Utilities/Terminal.app"
    executable path="/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal"
    pid = 2000 token=[sess=100 pid=2000] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2000  { 2000 2001 2100 2200 }
 4) "Test App" ASN:0x0-0x4004: 
    bundleID="local.test.app"
    bundle path="/Applications/Test.app"
    executable path="/Applications/Test.app/Contents/MacOS/Test"
    pid = 2200 token=[sess=100 pid=2200] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2000  { 2000 2001 2100 2200 }
 5) "HiddenApp" ASN:0x0-0x5005: (hidden) 
    bundleID="dev.hidden.app"
    bundle path="/Applications/Hidden.app"
    executable path="/Applications/Hidden.app/Contents/MacOS/Hidden"
    pid = 2300 token=[sess=100 pid=2300] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2350  { 2300 2305 }
 6) "Calculator" ASN:0x0-0x6006: (in front) 
    bundleID="com.apple.calculator"
    bundle path="/System/Applications/Calculator.app"
    executable path="/System/Applications/Calculator.app/Contents/MacOS/Calculator"
    pid = 710 token=[sess=100 pid=710] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 710
 7) "MultiApp" ASN:0x0-0x7007: 
    bundleID="com.example.multi"
    bundle path="/Applications/Multi.app"
    executable path="/Applications/Multi.app/Contents/MacOS/Multi"
    pid = 2500 token=[sess=100 pid=2500] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2500
 8) "MultiApp" ASN:0x0-0x8008: 
    bundleID="com.example.multi"
    bundle path="/Applications/Multi.app"
    executable path="/Applications/Multi.app/Contents/MacOS/Multi"
    pid = 2501 token=[sess=100 pid=2501] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2501
 9) "My Tool" ASN:0x0-0x9009: 
    bundleID=[ NULL ] 
    bundle path=[ NULL ] 
    executable path="/opt/tools/My Tool"
    pid = 2410 token=[sess=100 pid=2410] type="Foreground" flavor=3 Version=[ NULL ]  fileType="????"
    coalition: 2410  { 2410 }
10) "bare-modifier-monitor" ASN:0x0-0xa00a: 
    bundleID=[ NULL ] 
    bundle path="/Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor"
    executable path="/Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor"
    pid = 2400 token=[sess=100 pid=2400] type="BackgroundOnly" flavor=3 Version=[ NULL ]  fileType="????"
    coalition: 1242
11) "Safari" ASN:0x0-0xb00b: 
    bundleID="com.apple.Safari"
    bundle path="/Applications/Safari.app"
    executable path="/Applications/Safari.app/Contents/MacOS/Safari"
    pid = 700 token=[sess=100 pid=700] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 913  { 700 701 }
`

const cliRunningFixturePS = `500 1 0.5 50000 /System/Library/CoreServices/Finder.app/Contents/MacOS/Finder
892 1 0.1 10000 /System/Library/CoreServices/Dock.app/Contents/MacOS/Dock
2000 1 1.0 100000 /Applications/Utilities/Terminal.app/Contents/MacOS/Terminal
2001 2000 0.2 10000 /bin/zsh
2100 2001 0.1 5000 /usr/local/bin/ddup
2200 2001 2.0 50000 /Applications/Test.app/Contents/MacOS/Test
2300 1 0.3 30000 /Applications/Hidden.app/Contents/MacOS/Hidden
2305 2300 0.1 5000 /Applications/Hidden.app/Contents/MacOS/Hidden Helper
710 1 0.1 20000 /System/Applications/Calculator.app/Contents/MacOS/Calculator
2500 1 0.5 40000 /Applications/Multi.app/Contents/MacOS/Multi
2501 1 0.5 40000 /Applications/Multi.app/Contents/MacOS/Multi
2410 1 0.2 15000 /opt/tools/My Tool
2400 1 0.0 8000 /Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor
700 1 1.5 150000 /Applications/Safari.app/Contents/MacOS/Safari
701 700 0.4 20000 /Applications/Safari.app/Contents/PlugIns/WebKit Helper
1 0 0.0 100 /sbin/launchd
`

type cliRunningRunner struct{}

func (cliRunningRunner) Run(_ context.Context, name string, _ ...string) ([]byte, error) {
	switch name {
	case "/usr/bin/lsappinfo":
		return []byte(cliRunningFixtureLS), nil
	case "/bin/ps":
		return []byte(cliRunningFixturePS), nil
	default:
		return nil, fmt.Errorf("unexpected command %s", name)
	}
}

type cliRunningTerminator struct {
	mu       sync.Mutex
	calls    int
	targets  []running.TerminateTarget
	force    bool
	timeout  time.Duration
	outcomes func([]running.TerminateTarget, bool) []running.TerminateResult
}

func (f *cliRunningTerminator) Terminate(_ context.Context, targets []running.TerminateTarget, force bool, timeout time.Duration) []running.TerminateResult {
	f.mu.Lock()
	f.calls++
	f.targets = append([]running.TerminateTarget(nil), targets...)
	f.force = force
	f.timeout = timeout
	fn := f.outcomes
	f.mu.Unlock()
	if fn != nil {
		return fn(targets, force)
	}
	status := running.TerminateTerminated
	if force {
		status = running.TerminateForceQuit
	}
	results := make([]running.TerminateResult, len(targets))
	for i, target := range targets {
		results[i] = running.TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: status}
	}
	return results
}

func (f *cliRunningTerminator) snapshot() (int, []running.TerminateTarget, bool, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]running.TerminateTarget(nil), f.targets...), f.force, f.timeout
}

func requireCLIRunningDarwin(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("macOS running-app fixture test")
	}
}

func newCLIRunningService(t *testing.T, env *testEnv, term *cliRunningTerminator) *running.Service {
	t.Helper()
	if term == nil {
		term = &cliRunningTerminator{}
	}
	svc := running.NewService(
		running.WithRunner(cliRunningRunner{}),
		running.WithTerminator(term),
		running.WithStorePath(env.storePath),
		running.WithSelfPID(2100),
		running.WithGetenv(func(string) string { return "" }),
		running.WithNow(func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) }),
	)
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func assertNoANSI(t *testing.T, out string) {
	t.Helper()
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("output contains ANSI escapes: %q", out)
	}
}

func assertNoStore(t *testing.T, env *testEnv) {
	t.Helper()
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only operation created state db: stat err=%v", err)
	}
}

func TestAppsRunningListFiltersFlagsAndReadOnly(t *testing.T) {
	requireCLIRunningDarwin(t)
	env := newTestEnv(t)
	svc := newCLIRunningService(t, env, nil)

	res := runCLI(t, func() Options {
		opts := env.opts("apps", "running", "--json")
		opts.Running = svc
		return opts
	}())
	if res.err != nil {
		t.Fatalf("apps running --json: %v (stderr %s)", res.err, res.stderr)
	}
	assertNoANSI(t, res.stdout)
	out := parseJSON[runningListOutput](t, res.stdout)
	if !out.Supported || out.TotalApps != 9 {
		t.Fatalf("running summary = %+v, want 9 Foreground apps", out)
	}
	if out.TotalRSSBytes <= 0 || out.TotalProcesses == 0 {
		t.Fatalf("aggregates missing: %+v", out)
	}
	var finder, hidden, dock runningAppOutput
	for _, app := range out.Apps {
		switch app.PID {
		case 500:
			finder = app
		case 2300:
			hidden = app
		case 892:
			dock = app
		}
	}
	if !finder.Protected || finder.SweepEligible {
		t.Errorf("Finder should be SYSTEM/protected and sweep-ineligible: %+v", finder)
	}
	if !hidden.Hidden || hidden.Name != "HiddenApp" {
		t.Errorf("HiddenApp flag missing: %+v", hidden)
	}
	if dock.PID != 0 {
		t.Errorf("default running list must exclude UIElement Dock: %+v", dock)
	}
	assertNoStore(t, env)

	allRes := runCLI(t, func() Options {
		opts := env.opts("apps", "running", "--all", "--json")
		opts.Running = svc
		return opts
	}())
	if allRes.err != nil {
		t.Fatalf("apps running --all: %v", allRes.err)
	}
	all := parseJSON[runningListOutput](t, allRes.stdout)
	if all.TotalApps != 11 {
		t.Fatalf("--all apps = %d, want 11", all.TotalApps)
	}
	foundDock := false
	for _, app := range all.Apps {
		if app.PID == 892 {
			foundDock = true
			if app.SweepEligible || app.ExclusionReason != string(running.SkipNotForeground) {
				t.Errorf("Dock exclusion metadata = %+v", app)
			}
		}
	}
	if !foundDock {
		t.Error("--all missing UIElement Dock")
	}

	// Lock MultiApp and verify --locked / --unlocked filters.
	if _, err := svc.LockCurrent(context.Background(), "com.example.multi"); err != nil {
		t.Fatalf("LockCurrent: %v", err)
	}
	lockedRes := runCLI(t, func() Options {
		opts := env.opts("apps", "running", "--locked", "--json")
		opts.Running = svc
		return opts
	}())
	if lockedRes.err != nil {
		t.Fatalf("--locked: %v", lockedRes.err)
	}
	locked := parseJSON[runningListOutput](t, lockedRes.stdout)
	if locked.TotalApps != 2 {
		t.Fatalf("--locked apps = %+v, want 2 MultiApp instances", locked.Apps)
	}
	for _, app := range locked.Apps {
		if !app.Locked || app.BundleID != "com.example.multi" {
			t.Errorf("unexpected locked app: %+v", app)
		}
	}
	unlockedRes := runCLI(t, func() Options {
		opts := env.opts("apps", "running", "--unlocked", "--json")
		opts.Running = svc
		return opts
	}())
	if unlockedRes.err != nil {
		t.Fatalf("--unlocked: %v", unlockedRes.err)
	}
	unlocked := parseJSON[runningListOutput](t, unlockedRes.stdout)
	if unlocked.TotalApps != 7 {
		t.Fatalf("--unlocked apps = %d, want 7", unlocked.TotalApps)
	}
	mutual := runCLI(t, func() Options {
		opts := env.opts("apps", "running", "--locked", "--unlocked")
		opts.Running = svc
		return opts
	}())
	if mutual.err == nil {
		t.Fatal("expected error for --locked --unlocked")
	}

	human := runCLI(t, func() Options {
		opts := env.opts("apps", "running", "--all")
		opts.Running = svc
		return opts
	}())
	if human.err != nil {
		t.Fatalf("apps running human: %v", human.err)
	}
	assertNoANSI(t, human.stdout)
	for _, want := range []string{"LOCKED", "SYSTEM", "HIDDEN", "RSS", "CPU", "PID", "BUNDLE ID", "excluded from sweep", "UIElement"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("running human output missing %q:\n%s", want, human.stdout)
		}
	}
}

func TestAppsLockUnlockLocksAndOffline(t *testing.T) {
	requireCLIRunningDarwin(t)
	env := newTestEnv(t)
	svc := newCLIRunningService(t, env, nil)

	// Read-only locks listing must not create state.db.
	emptyLocks := runCLI(t, func() Options {
		opts := env.opts("apps", "locks", "--json")
		opts.Running = svc
		return opts
	}())
	if emptyLocks.err != nil {
		t.Fatalf("apps locks empty: %v", emptyLocks.err)
	}
	if got := parseJSON[locksListOutput](t, emptyLocks.stdout); got.Count != 0 {
		t.Fatalf("expected zero locks: %+v", got)
	}
	assertNoStore(t, env)

	lockRes := runCLI(t, func() Options {
		opts := env.opts("apps", "lock", "Calculator", "--json")
		opts.Running = svc
		return opts
	}())
	if lockRes.err != nil {
		t.Fatalf("apps lock Calculator: %v (stderr %s)", lockRes.err, lockRes.stderr)
	}
	locked := parseJSON[lockMutationOutput](t, lockRes.stdout)
	if locked.Count != 1 || locked.Lock == nil || locked.Lock.LockKey != "bundle:com.apple.calculator" {
		t.Fatalf("lock output = %+v", locked)
	}

	offlineBundle := runCLI(t, func() Options {
		opts := env.opts("apps", "lock", "com.example.offline", "--json")
		opts.Running = svc
		return opts
	}())
	if offlineBundle.err != nil {
		t.Fatalf("offline bundle lock: %v", offlineBundle.err)
	}
	offline := parseJSON[lockMutationOutput](t, offlineBundle.stdout)
	if offline.Lock == nil || offline.Lock.LockKey != "bundle:com.example.offline" || offline.Lock.BundleID != "com.example.offline" {
		t.Fatalf("offline bundle lock = %+v", offline)
	}

	offlinePath := runCLI(t, func() Options {
		opts := env.opts("apps", "lock", "/Applications/Offline.app", "--json")
		opts.Running = svc
		return opts
	}())
	offlinePathRes := parseJSON[lockMutationOutput](t, offlinePath.stdout)
	if offlinePath.err != nil || offlinePathRes.Lock == nil || offlinePathRes.Lock.LockKey != "path:/Applications/Offline.app" {
		t.Fatalf("offline path lock = %+v (err %v)", offlinePathRes, offlinePath.err)
	}

	// --current locks all non-hard-protected Foreground apps, honoring --except.
	currentRes := runCLI(t, func() Options {
		opts := env.opts("apps", "lock", "--current", "--except", "Calculator", "--except", "com.example.multi", "--json")
		opts.Running = svc
		return opts
	}())
	if currentRes.err != nil {
		t.Fatalf("lock --current: %v (stderr %s)", currentRes.err, currentRes.stderr)
	}
	current := parseJSON[lockMutationOutput](t, currentRes.stdout)
	if current.Count != 5 {
		t.Fatalf("lock --current count = %d (%+v), want 5", current.Count, current.Locks)
	}
	for _, lock := range current.Locks {
		if lock.LockKey == "bundle:com.apple.calculator" || lock.LockKey == "bundle:com.example.multi" {
			t.Errorf("excluded app was locked: %+v", lock)
		}
	}
	beforeCount := runCLI(t, func() Options {
		opts := env.opts("apps", "locks", "--json")
		opts.Running = svc
		return opts
	}())
	listed := parseJSON[locksListOutput](t, beforeCount.stdout)
	if listed.Count != 8 {
		t.Fatalf("locks count = %d, want 8: %+v", listed.Count, listed.Locks)
	}
	var calcStatus, offlineStatus, myToolStatus appLockStatusOutput
	for _, lock := range listed.Locks {
		switch lock.LockKey {
		case "bundle:com.apple.calculator":
			calcStatus = lock
		case "bundle:com.example.offline":
			offlineStatus = lock
		case "path:/opt/tools/My Tool":
			myToolStatus = lock
		}
	}
	if !calcStatus.Running || len(calcStatus.PIDs) != 1 || calcStatus.PIDs[0] != 710 {
		t.Errorf("Calculator running status = %+v", calcStatus)
	}
	if offlineStatus.Running {
		t.Errorf("offline lock should not be running: %+v", offlineStatus)
	}
	if !myToolStatus.Running || len(myToolStatus.PIDs) != 1 || myToolStatus.PIDs[0] != 2410 {
		t.Errorf("My Tool status = %+v", myToolStatus)
	}

	// Human locks listing.
	locksHuman := runCLI(t, func() Options {
		opts := env.opts("apps", "locks")
		opts.Running = svc
		return opts
	}())
	if locksHuman.err != nil {
		t.Fatalf("apps locks human: %v", locksHuman.err)
	}
	assertNoANSI(t, locksHuman.stdout)
	for _, want := range []string{"App locks", "Calculator", "running", "not running", "bundle:com.apple.calculator"} {
		if !strings.Contains(locksHuman.stdout, want) {
			t.Errorf("locks human missing %q:\n%s", want, locksHuman.stdout)
		}
	}

	unlockRes := runCLI(t, func() Options {
		opts := env.opts("apps", "unlock", "Calculator", "--json")
		opts.Running = svc
		return opts
	}())
	if unlockRes.err != nil {
		t.Fatalf("apps unlock Calculator: %v", unlockRes.err)
	}
	unlocked := parseJSON[lockMutationOutput](t, unlockRes.stdout)
	if unlocked.Count != 1 || len(unlocked.Removed) != 1 || unlocked.Removed[0] != "bundle:com.apple.calculator" || len(unlocked.Locks) != 7 {
		t.Fatalf("unlock output = %+v", unlocked)
	}

	// Offline target unlock by path and bundle ID.
	for _, target := range []string{"/Applications/Offline.app", "com.example.offline"} {
		res := runCLI(t, func() Options {
			opts := env.opts("apps", "unlock", target, "--json")
			opts.Running = svc
			return opts
		}())
		if res.err != nil {
			t.Fatalf("unlock %q: %v", target, res.err)
		}
	}
	notLocked := runCLI(t, func() Options {
		opts := env.opts("apps", "unlock", "com.example.never", "--json")
		opts.Running = svc
		return opts
	}())
	if notLocked.err == nil {
		t.Fatal("expected error unlocking an absent app lock")
	}

	allRes := runCLI(t, func() Options {
		opts := env.opts("apps", "unlock", "--all", "--json")
		opts.Running = svc
		return opts
	}())
	if allRes.err != nil {
		t.Fatalf("apps unlock --all: %v", allRes.err)
	}
	allOut := parseJSON[lockMutationOutput](t, allRes.stdout)
	if allOut.Count != 5 || len(allOut.Locks) != 0 {
		t.Fatalf("unlock --all output = %+v", allOut)
	}

	// TTY --all confirmation defaults to no and allows -y.
	if _, err := svc.LockCurrent(context.Background(), "com.apple.calculator"); err != nil {
		t.Fatalf("relock: %v", err)
	}
	cancelOpts := env.opts("apps", "unlock", "--all")
	cancelOpts.Running = svc
	cancelOpts.IsTTY = func() bool { return true }
	cancelOpts.In = strings.NewReader("n\n")
	cancel := runCLI(t, cancelOpts)
	if cancel.err != nil || !strings.Contains(cancel.stdout, "cancelled") {
		t.Fatalf("unlock --all cancel = err %v stdout %q", cancel.err, cancel.stdout)
	}
	if locks, err := svc.ListLocks(context.Background()); err != nil || len(locks) != 1 {
		t.Fatalf("cancel removed locks: %+v err=%v", locks, err)
	}
	yesOpts := env.opts("apps", "unlock", "--all", "-y")
	yesOpts.Running = svc
	yesOpts.IsTTY = func() bool { return true }
	yesOpts.In = strings.NewReader("")
	yes := runCLI(t, yesOpts)
	if yes.err != nil {
		t.Fatalf("unlock --all -y: %v (stderr %s)", yes.err, yes.stderr)
	}
	if locks, err := svc.ListLocks(context.Background()); err != nil || len(locks) != 0 {
		t.Fatalf("-y did not clear locks: %+v err=%v", locks, err)
	}
}

func TestAppsSweepDryRunPreviewConfirmAndResults(t *testing.T) {
	requireCLIRunningDarwin(t)
	env := newTestEnv(t)
	term := &cliRunningTerminator{}
	svc := newCLIRunningService(t, env, term)

	// Dry-run via top-level alias: no state db, no terminator call, first-run hint.
	dry := runCLI(t, func() Options {
		opts := env.opts("sweep", "--dry-run", "--json")
		opts.Running = svc
		return opts
	}())
	if dry.err != nil {
		t.Fatalf("sweep --dry-run: %v (stderr %s)", dry.err, dry.stderr)
	}
	assertNoANSI(t, dry.stdout)
	plan := parseJSON[sweepOutput](t, dry.stdout)
	if !plan.DryRun || plan.Applied || len(plan.Targets) != 7 {
		t.Fatalf("dry-run plan = %+v", plan)
	}
	if plan.SkippedProtected != 2 || plan.SkippedLocked != 0 {
		t.Fatalf("dry-run skip counts = %+v", plan)
	}
	if plan.EstimatedMemoryBytes <= 0 || !strings.Contains(plan.Hint, "ddup apps lock --current") || plan.UserLockCount != 0 {
		t.Fatalf("dry-run summary/hint = %+v", plan)
	}
	if calls, _, _, _ := term.snapshot(); calls != 0 {
		t.Fatalf("dry-run called terminator %d times", calls)
	}
	assertNoStore(t, env)

	dryHuman := runCLI(t, func() Options {
		opts := env.opts("apps", "sweep", "-n")
		opts.Running = svc
		return opts
	}())
	if dryHuman.err != nil {
		t.Fatalf("apps sweep -n human: %v", dryHuman.err)
	}
	assertNoANSI(t, dryHuman.stdout)
	for _, want := range []string{"Dry run preview (sweep)", "estimated memory freed", "ddup apps lock --current", "no apps were quit"} {
		if !strings.Contains(dryHuman.stdout, want) {
			t.Errorf("sweep preview missing %q:\n%s", want, dryHuman.stdout)
		}
	}

	// Non-TTY executes directly with --except and custom timeout.
	execRes := runCLI(t, func() Options {
		opts := env.opts("sweep", "--except", "com.example.multi", "--except", "Calculator", "--timeout", "2s", "--json")
		opts.Running = svc
		return opts
	}())
	if execRes.err != nil {
		t.Fatalf("sweep execute: %v (stderr %s)", execRes.err, execRes.stderr)
	}
	execOut := parseJSON[sweepOutput](t, execRes.stdout)
	if execOut.DryRun || !execOut.Applied || len(execOut.Targets) != 4 || len(execOut.Results) != 4 {
		t.Fatalf("sweep execute output = %+v", execOut)
	}
	calls, targets, force, timeout := term.snapshot()
	if calls != 1 || len(targets) != 4 || force || timeout != 2*time.Second {
		t.Fatalf("terminator call = calls:%d targets:%d force:%v timeout:%v", calls, len(targets), force, timeout)
	}
	for _, result := range execOut.Results {
		if result.Outcome != "quit" || result.Status != running.TerminateTerminated {
			t.Errorf("unexpected result: %+v", result)
		}
	}
	assertNoStore(t, env)

	// TTY confirmation: default no cancels, yes executes.
	cancelOpts := env.opts("sweep")
	cancelOpts.Running = svc
	cancelOpts.IsTTY = func() bool { return true }
	cancelOpts.In = strings.NewReader("n\n")
	beforeCalls, _, _, _ := term.snapshot()
	cancel := runCLI(t, cancelOpts)
	if cancel.err != nil || !strings.Contains(cancel.stdout, "cancelled") {
		t.Fatalf("sweep cancel = err %v stdout %q", cancel.err, cancel.stdout)
	}
	if calls, _, _, _ := term.snapshot(); calls != beforeCalls {
		t.Fatalf("cancelled sweep called terminator")
	}

	// needs_attention produces ---force hint in human and JSON outputs.
	needsEnv := newTestEnv(t)
	needsTerm := &cliRunningTerminator{outcomes: func(targets []running.TerminateTarget, _ bool) []running.TerminateResult {
		results := make([]running.TerminateResult, len(targets))
		for i, target := range targets {
			status := running.TerminateTerminated
			if target.PID == 710 {
				status = running.TerminateNeedsAttention
			}
			results[i] = running.TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: status, Detail: "still running"}
		}
		return results
	}}
	needsSvc := newCLIRunningService(t, needsEnv, needsTerm)
	needsJSON := runCLI(t, func() Options {
		opts := needsEnv.opts("sweep", "--json", "--except", "Safari", "--except", "local.test.app", "--except", "dev.hidden.app", "--except", "My Tool", "--except", "com.example.multi")
		opts.Running = needsSvc
		return opts
	}())
	if needsJSON.err != nil {
		t.Fatalf("needs attention sweep: %v", needsJSON.err)
	}
	needsOut := parseJSON[sweepOutput](t, needsJSON.stdout)
	if len(needsOut.Results) != 1 || needsOut.Results[0].Outcome != "needs_attention" || !strings.Contains(needsOut.Hint, "--force") {
		t.Fatalf("needs attention output = %+v", needsOut)
	}
	needsHuman := runCLI(t, func() Options {
		opts := needsEnv.opts("sweep", "--except", "Safari", "--except", "local.test.app", "--except", "dev.hidden.app", "--except", "My Tool", "--except", "com.example.multi")
		opts.Running = needsSvc
		return opts
	}())
	if needsHuman.err != nil {
		t.Fatalf("needs attention human: %v", needsHuman.err)
	}
	for _, want := range []string{"needs_attention", "--force"} {
		if !strings.Contains(needsHuman.stdout, want) {
			t.Errorf("needs attention human missing %q:\n%s", want, needsHuman.stdout)
		}
	}
}

func TestAppsQuitSafetyLockRulesAndForce(t *testing.T) {
	requireCLIRunningDarwin(t)
	env := newTestEnv(t)
	term := &cliRunningTerminator{}
	svc := newCLIRunningService(t, env, term)

	dry := runCLI(t, func() Options {
		opts := env.opts("apps", "quit", "Calculator", "--dry-run", "--json")
		opts.Running = svc
		return opts
	}())
	if dry.err != nil {
		t.Fatalf("apps quit --dry-run: %v (stderr %s)", dry.err, dry.stderr)
	}
	dryOut := parseJSON[quitOutput](t, dry.stdout)
	if !dryOut.DryRun || dryOut.Applied || dryOut.Target == nil || dryOut.Target.PID != 710 || len(dryOut.Results) != 0 {
		t.Fatalf("quit dry-run output = %+v", dryOut)
	}
	if calls, _, _, _ := term.snapshot(); calls != 0 {
		t.Fatal("dry-run quit called terminator")
	}
	assertNoStore(t, env)

	// Hard-protected and non-Foreground targets are always rejected.
	for _, target := range []string{"Finder", "Dock"} {
		res := runCLI(t, func() Options {
			opts := env.opts("apps", "quit", target, "--force", "--json")
			opts.Running = svc
			return opts
		}())
		if res.err == nil {
			t.Fatalf("quit %s should be refused", target)
		}
	}
	if calls, _, _, _ := term.snapshot(); calls != 0 {
		t.Fatalf("refused quit called terminator %d times", calls)
	}

	// User-locked app is rejected by default.
	if _, err := svc.LockCurrent(context.Background(), "com.example.multi"); err != nil {
		t.Fatalf("LockCurrent: %v", err)
	}
	lockedQuit := runCLI(t, func() Options {
		opts := env.opts("apps", "quit", "com.example.multi", "--json")
		opts.Running = svc
		return opts
	}())
	if lockedQuit.err == nil || !errors.Is(lockedQuit.err, running.ErrLockedTarget) {
		t.Fatalf("locked quit err = %v, want ErrLockedTarget", lockedQuit.err)
	}

	// Single-target force quit bypasses the lock.
	forceSingle := runCLI(t, func() Options {
		opts := env.opts("apps", "quit", "com.example.multi", "--force", "--json")
		opts.Running = svc
		return opts
	}())
	if forceSingle.err != nil {
		t.Fatalf("single force quit: %v (stderr %s)", forceSingle.err, forceSingle.stderr)
	}
	singleOut := parseJSON[quitOutput](t, forceSingle.stdout)
	if !singleOut.Applied || len(singleOut.Results) != 1 || singleOut.Results[0].Outcome != "force_quit" {
		t.Fatalf("single force output = %+v", singleOut)
	}
	_, targets, force, timeout := term.snapshot()
	if len(targets) != 1 || targets[0].PID != 2500 || !force || timeout != running.DefaultGracefulTimeout {
		t.Fatalf("single force terminator = targets:%+v force:%v timeout:%v", targets, force, timeout)
	}

	// Multi-target force quit must still reject locked apps.
	if _, err := svc.LockCurrent(context.Background(), "com.apple.calculator"); err != nil {
		t.Fatalf("LockCurrent calculator: %v", err)
	}
	multiLocked := runCLI(t, func() Options {
		opts := env.opts("apps", "quit", "com.example.multi", "Calculator", "--force", "--json")
		opts.Running = svc
		return opts
	}())
	if multiLocked.err == nil || !errors.Is(multiLocked.err, running.ErrLockedTarget) {
		t.Fatalf("multi force locked quit err = %v, want ErrLockedTarget", multiLocked.err)
	}

	// Multi-target force quit of unlocked apps works.
	multiForce := runCLI(t, func() Options {
		opts := env.opts("apps", "quit", "Safari", "local.test.app", "--force", "--timeout", "1s", "--json")
		opts.Running = svc
		return opts
	}())
	if multiForce.err != nil {
		t.Fatalf("multi force quit: %v", multiForce.err)
	}
	multiOut := parseJSON[quitOutput](t, multiForce.stdout)
	if len(multiOut.Results) != 2 {
		t.Fatalf("multi force results = %+v", multiOut.Results)
	}
	for _, result := range multiOut.Results {
		if result.Outcome != "force_quit" {
			t.Errorf("multi force result = %+v", result)
		}
	}

	// needs_attention hint on quit.
	needsEnv := newTestEnv(t)
	needsTerm := &cliRunningTerminator{outcomes: func(targets []running.TerminateTarget, _ bool) []running.TerminateResult {
		results := make([]running.TerminateResult, len(targets))
		for i, target := range targets {
			results[i] = running.TerminateResult{PID: target.PID, LockKey: target.LockKey, Status: running.TerminateNeedsAttention, Detail: "still running"}
		}
		return results
	}}
	needsSvc := newCLIRunningService(t, needsEnv, needsTerm)
	needsRes := runCLI(t, func() Options {
		opts := needsEnv.opts("apps", "quit", "Calculator", "--json")
		opts.Running = needsSvc
		return opts
	}())
	if needsRes.err != nil {
		t.Fatalf("needs attention quit: %v", needsRes.err)
	}
	needsOut := parseJSON[quitOutput](t, needsRes.stdout)
	if len(needsOut.Results) != 1 || needsOut.Results[0].Outcome != "needs_attention" || !strings.Contains(needsOut.Hint, "--force") {
		t.Fatalf("needs attention quit = %+v", needsOut)
	}
}

func TestSweepCommandRegisteredAndRootSummaryUpdated(t *testing.T) {
	env := newTestEnv(t)
	jsonRes := runCLI(t, env.opts("--json"))
	if jsonRes.err != nil {
		t.Fatalf("root --json: %v", jsonRes.err)
	}
	out := parseJSON[rootSummaryOutput](t, jsonRes.stdout)
	if !containsString(out.Commands, "sweep") {
		t.Fatalf("root commands missing sweep: %v", out.Commands)
	}
	human := runCLI(t, env.opts())
	if human.err != nil {
		t.Fatalf("root human: %v", human.err)
	}
	if !strings.Contains(human.stdout, "sweep") {
		t.Fatalf("root human summary missing sweep: %q", human.stdout)
	}
}
