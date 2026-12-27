package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/monitor"
)

func newFakeMonitor(t *testing.T) *monitor.Monitor {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	runner := monitor.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("telemetry command unavailable in test")
	})
	probe := func(context.Context) monitor.BluetoothStats {
		return monitor.BluetoothStats{Status: monitor.StatusUnavailable, Diagnostic: "bluetooth not available in test"}
	}
	return monitor.New(
		monitor.WithNow(func() time.Time { return now }),
		monitor.WithCommandRunner(runner),
		monitor.WithBluetoothProbe(probe),
		monitor.WithDiskPath(t.TempDir()),
	)
}

func TestMonitorOneShotJSONAndDiagnostics(t *testing.T) {
	env := newTestEnv(t)
	opts := env.opts("monitor", "--json")
	opts.Monitor = newFakeMonitor(t)
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("monitor one-shot: %v (stderr %s)", res.err, res.stderr)
	}
	if strings.Contains(res.stdout, "\x1b[") {
		t.Fatalf("monitor JSON contains ANSI escapes")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(res.stdout), &raw); err != nil {
		t.Fatalf("monitor stdout is not valid JSON: %v", err)
	}
	for _, key := range []string{
		"timestamp", "host", "health", "cpu", "gpu", "memory", "disk",
		"network", "thermal", "bluetooth", "top_processes", "media",
		"maintenance", "degraded", "diagnostics",
	} {
		if _, ok := raw[key]; !ok {
			t.Errorf("monitor JSON missing top-level key %q", key)
		}
	}

	out := parseJSON[monitorOutput](t, res.stdout)
	if out.Timestamp.IsZero() {
		t.Fatal("monitor timestamp missing")
	}
	if !out.Degraded {
		t.Fatal("fake degraded monitor should report degraded=true")
	}
	if len(out.Diagnostics) == 0 {
		t.Fatal("expected degraded diagnostics")
	}
	foundMaintenance := false
	for _, d := range out.Diagnostics {
		if d.Subsystem == "maintenance" && d.Status == string(monitor.StatusUnavailable) && d.Diagnostic != "" {
			foundMaintenance = true
		}
	}
	if !foundMaintenance {
		t.Fatalf("expected maintenance unavailable diagnostic, got %+v", out.Diagnostics)
	}
	if _, err := os.Stat(env.storePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("monitor should not create state db, stat err=%v", err)
	}

	hopts := env.opts("monitor")
	hopts.Monitor = newFakeMonitor(t)
	hres := runCLI(t, hopts)
	if hres.err != nil {
		t.Fatalf("monitor human: %v", hres.err)
	}
	if !strings.Contains(hres.stdout, "ddup monitor") || !strings.Contains(hres.stdout, "degraded") {
		t.Fatalf("unexpected human monitor output: %q", hres.stdout)
	}
}

func TestMonitorWatchJSONCancel(t *testing.T) {
	env := newTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &cancelAfterLines{buf: &bytes.Buffer{}, target: 2, cancel: cancel}
	opts := env.opts("monitor", "--watch", "--interval", "5ms", "--json")
	opts.Monitor = newFakeMonitor(t)
	opts.Out = writer
	errBuf := &bytes.Buffer{}
	opts.Err = errBuf
	err := Execute(ctx, opts)
	if err != nil {
		t.Fatalf("monitor --watch cancel: %v (stderr %s)", err, errBuf.String())
	}
	got := writer.String()
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 NDJSON ticks, got %d: %q", len(lines), got)
	}
	for i, line := range lines {
		if strings.Contains(line, "\x1b[") {
			t.Fatalf("tick %d contains ANSI escapes", i)
		}
		var tick map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &tick); err != nil {
			t.Fatalf("tick %d is not valid JSON: %v (%q)", i, err, line)
		}
		if _, ok := tick["timestamp"]; !ok {
			t.Fatalf("tick %d missing timestamp", i)
		}
		if _, ok := tick["diagnostics"]; !ok {
			t.Fatalf("tick %d missing diagnostics", i)
		}
	}
}

type cancelAfterLines struct {
	mu     sync.Mutex
	buf    *bytes.Buffer
	lines  int
	target int
	cancel context.CancelFunc
}

func (w *cancelAfterLines) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	w.lines += bytes.Count(p, []byte("\n"))
	if w.lines >= w.target && w.cancel != nil {
		w.cancel()
	}
	return n, err
}

func (w *cancelAfterLines) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestMonitorInvalidInterval(t *testing.T) {
	env := newTestEnv(t)
	opts := env.opts("monitor", "--watch", "--interval", "-1s", "--json")
	opts.Monitor = newFakeMonitor(t)
	res := runCLI(t, opts)
	if res.err == nil {
		t.Fatal("expected invalid interval error")
	}
	if !errors.Is(res.err, monitor.ErrInvalidInterval) {
		t.Fatalf("err = %v, want monitor.ErrInvalidInterval", res.err)
	}
	_ = parseJSON[map[string]string](t, res.stdout)
}

// ---- awake fixtures ----

type fakeAssertion struct {
	done    chan struct{}
	once    sync.Once
	stopErr error
}

func (a *fakeAssertion) Done() <-chan struct{} { return a.done }
func (a *fakeAssertion) Err() error {
	<-a.done
	return nil
}
func (a *fakeAssertion) Stop() error {
	a.once.Do(func() {
		if a.stopErr == nil {
			close(a.done)
		}
	})
	return a.stopErr
}

type fakeAwakeBackend struct {
	mu          sync.Mutex
	supported   bool
	diagnostic  string
	stopErr     error
	started     chan struct{}
	startedOnce sync.Once
	starts      int
	lastOpts    awake.Options
	assertions  []*fakeAssertion
}

func newFakeAwakeBackend() *fakeAwakeBackend {
	return &fakeAwakeBackend{supported: true, started: make(chan struct{})}
}

func (b *fakeAwakeBackend) Platform() string   { return "testos" }
func (b *fakeAwakeBackend) Name() string       { return "fake" }
func (b *fakeAwakeBackend) Supported() bool    { return b.supported }
func (b *fakeAwakeBackend) Diagnostic() string { return b.diagnostic }
func (b *fakeAwakeBackend) Start(_ context.Context, opts awake.Options) (awake.Assertion, error) {
	b.mu.Lock()
	b.starts++
	b.lastOpts = opts
	a := &fakeAssertion{done: make(chan struct{}), stopErr: b.stopErr}
	b.assertions = append(b.assertions, a)
	b.mu.Unlock()
	b.startedOnce.Do(func() { close(b.started) })
	return a, nil
}

func (b *fakeAwakeBackend) snapshot() (int, awake.Options, []*fakeAssertion) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts, b.lastOpts, append([]*fakeAssertion(nil), b.assertions...)
}

func TestAwakeStatusJSONAndHuman(t *testing.T) {
	env := newTestEnv(t)
	backend := newFakeAwakeBackend()
	mgr := awake.New(awake.WithBackend(backend))

	opts := env.opts("awake", "status", "--json")
	opts.Awake = mgr
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("awake status: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[awakeOutput](t, res.stdout)
	if out.Action != "status" || out.Active || !out.Supported || out.Backend != "fake" || out.Platform != "testos" {
		t.Fatalf("unexpected awake status: %+v", out)
	}

	defaultOpts := env.opts("awake", "--json")
	defaultOpts.Awake = mgr
	def := runCLI(t, defaultOpts)
	if def.err != nil {
		t.Fatalf("awake default: %v", def.err)
	}
	if dout := parseJSON[awakeOutput](t, def.stdout); dout.Action != "status" {
		t.Fatalf("default awake action = %q, want status", dout.Action)
	}

	humanOpts := env.opts("awake", "status")
	humanOpts.Awake = mgr
	human := runCLI(t, humanOpts)
	if human.err != nil {
		t.Fatalf("awake status human: %v", human.err)
	}
	if !strings.Contains(human.stdout, "Keep awake: active=false") {
		t.Fatalf("unexpected awake human output: %q", human.stdout)
	}

	// Unsupported backend reports honest status diagnostic without failing.
	unsupported := newFakeAwakeBackend()
	unsupported.supported = false
	unsupported.diagnostic = "keep-awake requires macOS (caffeinate)"
	umgr := awake.New(awake.WithBackend(unsupported))
	uopts := env.opts("awake", "status", "--json")
	uopts.Awake = umgr
	ures := runCLI(t, uopts)
	if ures.err != nil {
		t.Fatalf("unsupported status should not error: %v", ures.err)
	}
	uout := parseJSON[awakeOutput](t, ures.stdout)
	if uout.Supported || !strings.Contains(uout.Diagnostic, "requires macOS") {
		t.Fatalf("unexpected unsupported status: %+v", uout)
	}
	uhumanOpts := env.opts("awake", "status")
	uhumanOpts.Awake = umgr
	uhuman := runCLI(t, uhumanOpts)
	if !strings.Contains(uhuman.stdout, "unsupported") || !strings.Contains(uhuman.stdout, "requires macOS") {
		t.Fatalf("unexpected unsupported human output: %q", uhuman.stdout)
	}
}

func TestAwakeOnForDurationDisplayAndRelease(t *testing.T) {
	env := newTestEnv(t)
	backend := newFakeAwakeBackend()
	mgr := awake.New(awake.WithBackend(backend))
	opts := env.opts("awake", "on", "--for", "20ms", "--display", "--json")
	opts.Awake = mgr

	start := time.Now()
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("awake on: %v (stderr %s)", res.err, res.stderr)
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Fatalf("awake on returned before --for elapsed: %s", elapsed)
	}
	out := parseJSON[awakeOutput](t, res.stdout)
	if out.Action != "on" || out.Active || !out.Released || out.Reason != "expired" {
		t.Fatalf("unexpected awake on output: %+v", out)
	}
	if out.InitialStatus == nil || !out.InitialStatus.Active || !out.InitialStatus.PreventDisplay {
		t.Fatalf("initial status wrong: %+v", out.InitialStatus)
	}
	if !out.InitialStatus.ExpiresAt.After(out.InitialStatus.StartedAt) {
		t.Fatalf("expires_at not set from duration: %+v", out.InitialStatus)
	}
	starts, lastOpts, assertions := backend.snapshot()
	if starts != 1 || len(assertions) != 1 {
		t.Fatalf("backend starts = %d assertions = %d, want 1", starts, len(assertions))
	}
	if !lastOpts.PreventDisplay || lastOpts.Duration != 20*time.Millisecond {
		t.Fatalf("backend options wrong: %+v", lastOpts)
	}
	select {
	case <-assertions[0].Done():
	default:
		t.Fatal("assertion was not released after expiry")
	}
	if mgr.Status().Active {
		t.Fatal("manager still active after expiry")
	}

	// Indefinite hold is released cleanly when the context is cancelled.
	cancelBackend := newFakeAwakeBackend()
	cancelMgr := awake.New(awake.WithBackend(cancelBackend))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		<-cancelBackend.started
		cancel()
		close(done)
	}()
	copts := env.opts("awake", "on", "--json")
	copts.Awake = cancelMgr
	cres := runCLIContext(t, ctx, copts)
	<-done
	if cres.err != nil {
		t.Fatalf("awake on cancel: %v (stderr %s)", cres.err, cres.stderr)
	}
	cout := parseJSON[awakeOutput](t, cres.stdout)
	if cout.Action != "on" || cout.Active || !cout.Released || cout.Reason != "interrupted" {
		t.Fatalf("unexpected cancelled awake on output: %+v", cout)
	}
	_, _, cancelAssertions := cancelBackend.snapshot()
	if len(cancelAssertions) != 1 {
		t.Fatalf("cancel assertion count = %d, want 1", len(cancelAssertions))
	}
	select {
	case <-cancelAssertions[0].Done():
	default:
		t.Fatal("assertion was not released after context cancel")
	}
	if cancelMgr.Status().Active {
		t.Fatal("manager still active after context cancel")
	}
}

func TestAwakeOffReleasesActiveAssertion(t *testing.T) {
	env := newTestEnv(t)
	backend := newFakeAwakeBackend()
	mgr := awake.New(awake.WithBackend(backend))
	if _, err := mgr.Start(context.Background(), awake.Options{}); err != nil {
		t.Fatalf("start manager: %v", err)
	}
	if !mgr.Status().Active {
		t.Fatal("manager not active after Start")
	}

	opts := env.opts("awake", "off", "--json")
	opts.Awake = mgr
	res := runCLI(t, opts)
	if res.err != nil {
		t.Fatalf("awake off: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[awakeOutput](t, res.stdout)
	if out.Action != "off" || out.Active || !out.Released {
		t.Fatalf("unexpected awake off output: %+v", out)
	}
	if mgr.Status().Active {
		t.Fatal("manager still active after off")
	}

	againOpts := env.opts("awake", "off", "--json")
	againOpts.Awake = mgr
	again := runCLI(t, againOpts)
	if again.err != nil {
		t.Fatalf("awake off again: %v", again.err)
	}
	aout := parseJSON[awakeOutput](t, again.stdout)
	if aout.Released || aout.Active {
		t.Fatalf("second off should not report release: %+v", aout)
	}

	humanOpts := env.opts("awake", "off")
	humanOpts.Awake = mgr
	human := runCLI(t, humanOpts)
	if human.err != nil {
		t.Fatalf("awake off human: %v", human.err)
	}
	if !strings.Contains(human.stdout, "not active") {
		t.Fatalf("unexpected human off output: %q", human.stdout)
	}
}

func TestAwakeOnReleaseFailureReportsDiagnosticWithoutHanging(t *testing.T) {
	env := newTestEnv(t)
	backend := newFakeAwakeBackend()
	backend.stopErr = errors.New("stop denied")
	mgr := awake.New(awake.WithBackend(backend))
	opts := env.opts("awake", "on", "--for", "10ms", "--json")
	opts.Awake = mgr

	res := runCLI(t, opts)
	if res.err == nil {
		t.Fatal("expected release failure error")
	}
	// The report is already written, so stdout must contain exactly one JSON
	// document (no duplicate global error envelope).
	out := parseJSON[awakeOutput](t, res.stdout)
	if out.Action != "on" || !out.Active || out.Released || out.Reason != "expired" {
		t.Fatalf("unexpected release failure output: %+v", out)
	}
	if !strings.Contains(out.ReleaseError, "stop denied") {
		t.Fatalf("release_error missing stop failure: %+v", out)
	}
	if !strings.Contains(out.Diagnostic, "still active") {
		t.Fatalf("status diagnostic missing teardown detail: %+v", out)
	}
	if !strings.Contains(res.stderr, "release keep-awake assertion") {
		t.Fatalf("stderr missing release error: %q", res.stderr)
	}
	_, _, assertions := backend.snapshot()
	if len(assertions) != 1 {
		t.Fatalf("assertions = %d, want 1", len(assertions))
	}
	select {
	case <-assertions[0].Done():
		t.Fatal("failing assertion should not report Done")
	default:
	}
}

func TestAwakeOnUnsupportedAndInvalidInputs(t *testing.T) {
	env := newTestEnv(t)
	unsupported := newFakeAwakeBackend()
	unsupported.supported = false
	unsupported.diagnostic = "keep-awake requires macOS (caffeinate)"
	umgr := awake.New(awake.WithBackend(unsupported))
	uopts := env.opts("awake", "on", "--for", "10ms", "--json")
	uopts.Awake = umgr
	ures := runCLI(t, uopts)
	if ures.err == nil {
		t.Fatal("expected unsupported platform error")
	}
	if !errors.Is(ures.err, awake.ErrUnsupportedPlatform) {
		t.Fatalf("err = %v, want awake.ErrUnsupportedPlatform", ures.err)
	}
	uerr := parseJSON[map[string]string](t, ures.stdout)
	if !strings.Contains(uerr["error"], "requires macOS") {
		t.Fatalf("unexpected unsupported envelope: %v", uerr)
	}

	backend := newFakeAwakeBackend()
	mgr := awake.New(awake.WithBackend(backend))
	negOpts := env.opts("awake", "on", "--for", "-1s", "--json")
	negOpts.Awake = mgr
	neg := runCLI(t, negOpts)
	if neg.err == nil {
		t.Fatal("expected negative --for error")
	}
	if !errors.Is(neg.err, awake.ErrInvalidDuration) {
		t.Fatalf("err = %v, want awake.ErrInvalidDuration", neg.err)
	}
	_ = parseJSON[map[string]string](t, neg.stdout)
	if starts, _, _ := backend.snapshot(); starts != 0 {
		t.Fatalf("backend started %d times on invalid duration", starts)
	}

	badAction := env.opts("awake", "bogus", "--json")
	badAction.Awake = mgr
	bres := runCLI(t, badAction)
	if bres.err == nil {
		t.Fatal("expected invalid action error")
	}
	berr := parseJSON[map[string]string](t, bres.stdout)
	if !strings.Contains(berr["error"], "on, off, or status") {
		t.Fatalf("unexpected action envelope: %v", berr)
	}
}
