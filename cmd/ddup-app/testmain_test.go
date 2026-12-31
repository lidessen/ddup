package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/apptest"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/running"
)

func TestMain(m *testing.M) {
	os.Exit(apptest.Run(m))
}

// --- events ----------------------------------------------------------------

type recordedEvent struct {
	Name    string
	Payload any
}

type eventRecorder struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (r *eventRecorder) emit(name string, payload any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, recordedEvent{Name: name, Payload: payload})
}

func (r *eventRecorder) snapshot() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedEvent(nil), r.events...)
}

func (r *eventRecorder) payloads(name string) []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []any
	for _, ev := range r.events {
		if ev.Name == name {
			out = append(out, ev.Payload)
		}
	}
	return out
}

func (r *eventRecorder) reset() {
	r.mu.Lock()
	r.events = nil
	r.mu.Unlock()
}

// --- fake effective runner --------------------------------------------------

type fakeExecRunner struct {
	mu    sync.Mutex
	calls []primitives.Command
	run   func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error)
}

func (r *fakeExecRunner) Run(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
	r.mu.Lock()
	r.calls = append(r.calls, cmd)
	fn := r.run
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, cmd)
	}
	return primitives.ExecOutput{}, nil
}

func (r *fakeExecRunner) snapshotCalls() []primitives.Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]primitives.Command(nil), r.calls...)
}

// --- fake Keep Awake backend ------------------------------------------------

type fakeAwakeAssertion struct {
	done    chan struct{}
	once    sync.Once
	stopErr error
	mu      sync.Mutex
	stopped bool
}

func newFakeAwakeAssertion() *fakeAwakeAssertion {
	return &fakeAwakeAssertion{done: make(chan struct{})}
}

func (a *fakeAwakeAssertion) Done() <-chan struct{} { return a.done }
func (a *fakeAwakeAssertion) Err() error            { return nil }
func (a *fakeAwakeAssertion) Stop() error {
	a.once.Do(func() {
		a.mu.Lock()
		a.stopped = true
		a.mu.Unlock()
		close(a.done)
	})
	return a.stopErr
}
func (a *fakeAwakeAssertion) isStopped() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

type fakeAwakeBackend struct {
	mu         sync.Mutex
	supported  bool
	platform   string
	name       string
	diagnostic string
	startErr   error

	starts     int
	assertions []*fakeAwakeAssertion
}

func newFakeAwakeBackend() *fakeAwakeBackend {
	return &fakeAwakeBackend{supported: true, platform: "testos", name: "fake-assertion"}
}

func newUnsupportedAwakeBackend() *fakeAwakeBackend {
	return &fakeAwakeBackend{
		supported:  false,
		platform:   "testos",
		name:       "unsupported",
		diagnostic: "keep-awake requires macOS in this test environment",
	}
}

func (b *fakeAwakeBackend) Platform() string { return b.platform }
func (b *fakeAwakeBackend) Name() string     { return b.name }
func (b *fakeAwakeBackend) Supported() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.supported
}

func (b *fakeAwakeBackend) Diagnostic() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.supported {
		return ""
	}
	return b.diagnostic
}

func (b *fakeAwakeBackend) Start(_ context.Context, _ awake.Options) (awake.Assertion, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.supported {
		return nil, fmt.Errorf("%w: %s", awake.ErrUnsupportedPlatform, b.diagnostic)
	}
	if b.startErr != nil {
		return nil, b.startErr
	}
	b.starts++
	a := newFakeAwakeAssertion()
	b.assertions = append(b.assertions, a)
	return a, nil
}

func (b *fakeAwakeBackend) lastAssertion() *fakeAwakeAssertion {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.assertions) == 0 {
		return nil
	}
	return b.assertions[len(b.assertions)-1]
}

func (b *fakeAwakeBackend) startCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts
}

// --- bridge fixtures --------------------------------------------------------

func testClock() time.Time {
	return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
}

func failingMonitorOptions() []monitor.Option {
	return []monitor.Option{
		monitor.WithCommandRunner(monitor.CommandRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("test: command unavailable")
		})),
	}
}

func newTestBridge(t *testing.T, opts BridgeOptions) *Bridge {
	t.Helper()
	if opts.HomeDir == "" {
		opts.HomeDir = t.TempDir()
	}
	if opts.Getenv == nil {
		opts.Getenv = func(string) string { return "" }
	}
	if opts.XDGConfigHome == "" {
		opts.XDGConfigHome = filepath.Join(opts.HomeDir, ".config")
	}
	if opts.OS == "" {
		opts.OS = "darwin"
	}
	if opts.Now == nil {
		fixed := testClock()
		opts.Now = func() time.Time { return fixed }
	}
	if opts.LookPath == nil {
		opts.LookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = func(string) (string, bool) { return "", false }
	}
	if opts.MonitorOptions == nil {
		opts.MonitorOptions = failingMonitorOptions()
	}
	if opts.AwakeBackend == nil && len(opts.AwakeOptions) == 0 {
		opts.AwakeBackend = newFakeAwakeBackend()
	}
	if opts.RunningService == nil {
		opts.RunningService = &scriptedRunningService{
			scanResult: running.ScanResult{
				Platform:  "darwin",
				Supported: true,
				ScannedAt: testClock(),
				Apps:      []running.App{},
			},
		}
	}
	b, err := NewBridge(opts)
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(func() { _ = b.close() })
	return b
}

func writeTestFile(t *testing.T, path string, size int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
	return path
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func fsCleanupEntry(id string, risk registry.Risk, paths ...string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             "Entry " + id,
		Description:      "test cleanup " + id,
		Kind:             registry.KindCleanup,
		Category:         "test",
		Risk:             risk,
		EnabledByDefault: true,
		Platforms:        []string{"darwin", "linux"},
		Tags:             []string{"test"},
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveFS,
			FS:   &registry.FSSpec{Paths: paths, Action: "trash"},
		},
	}
}

func cmdUpgradeEntry(id string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             "Upgrade " + id,
		Description:      "test upgrade " + id,
		Kind:             registry.KindUpgrade,
		Category:         "test",
		Risk:             registry.RiskSafe,
		EnabledByDefault: true,
		Platforms:        []string{"darwin", "linux"},
		Tags:             []string{"test"},
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveCmd,
			Cmd: &registry.CmdSpec{
				Probe: &registry.CmdProbeSpec{
					Command:      "testtool",
					Args:         []string{"outdated"},
					Parser:       "json",
					JSONPath:     "packages",
					NameField:    "name",
					CurrentField: "current",
					LatestField:  "latest",
				},
				Run: &registry.CmdRunSpec{
					Command: "testtool",
					Args:    []string{"upgrade", "{{name}}"},
					PerItem: true,
				},
			},
		},
	}
}
