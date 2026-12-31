// Package tui implements DDUP's interactive Bubble Tea v2 terminal UI.
//
// The UI is a single top-level Model that owns one uv.ScreenBuffer and a set
// of imperative tab components (Overview, Cleanup, Upgrades, Registry,
// History). Components never touch the terminal: they draw cells into the
// shared screen buffer, emit messages for modal dialogs, and drive the shared
// core (engine, store, monitor, awake) through the interfaces in this file.
// Nothing here re-implements scanning, safety, or persistence.
package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

// DefaultVersion is reported when Options.Version is empty.
const DefaultVersion = "2.0.0-dev"

// Engine is the shared Scan → Plan → Execute core consumed by the mutation
// tabs. *engine.Engine satisfies it; tests inject fakes.
type Engine interface {
	Scan(ctx context.Context, req engine.ScanRequest) (*engine.ScanReport, error)
	Plan(scan *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error)
	Execute(ctx context.Context, plan *engine.Plan, req engine.ExecuteRequest) (*engine.ExecuteReport, error)
}

// Monitor is the shared system telemetry source consumed by Overview.
// *monitor.Monitor satisfies it.
type Monitor interface {
	Sample(ctx context.Context) (monitor.Snapshot, error)
}

// Awake is the shared Keep Awake manager. *awake.Manager satisfies it. The TUI
// releases any active assertion when the user quits.
type Awake interface {
	Status() awake.Status
	Toggle(ctx context.Context, opts awake.Options) (awake.Status, error)
	Stop() error
}

// Store is the audit persistence surface consumed by History.
// *store.Store satisfies it.
type Store interface {
	QueryAudit(ctx context.Context, f store.AuditFilter) ([]store.AuditRecord, error)
}

// RunningService is the lightweight running-app surface consumed by the Apps
// tab's Running mode. *running.Service satisfies it; tests inject fakes so
// headless TUI tests never touch real macOS processes.
type RunningService interface {
	Scan(ctx context.Context) (running.ScanResult, error)
	Lock(ctx context.Context, app running.App) (store.AppLock, error)
	Unlock(ctx context.Context, lockKey string) error
	LockAllCurrent(ctx context.Context, excludeKeys []string) ([]store.AppLock, error)
	PlanSweep(ctx context.Context, opts running.SweepOptions) (running.SweepPlan, error)
	ExecuteSweep(ctx context.Context, plan running.SweepPlan) (running.SweepResult, error)
	PlanQuit(ctx context.Context, app running.App, opts running.QuitOptions) (running.QuitPlan, error)
	ExecuteQuit(ctx context.Context, plan running.QuitPlan) (running.TerminateResult, error)
}

var _ RunningService = (*running.Service)(nil)

// Options configure Run and NewModel. Every field is optional; nil
// collaborators degrade to explicit "unavailable" states instead of panics.
type Options struct {
	// Config is the loaded single-file user configuration (defaults applied).
	Config *config.Config
	// ConfigPath is the active config path; empty means defaults are in use.
	ConfigPath   string
	ConfigExists bool
	// Entries is the resolved registry (built-ins + user overrides/custom).
	Entries []registry.Entry
	// Engine is the shared Scan → Plan → Execute orchestrator.
	Engine Engine
	// Store is the open local state database.
	Store     Store
	StorePath string
	// Monitor is the shared system telemetry monitor.
	Monitor Monitor
	// Awake is the shared keep-awake manager.
	Awake Awake
	// Running is the shared running-app lock/sweep/quit surface.
	Running  RunningService
	HomeDir  string
	TrashDir string
	Version  string
	Now      func() time.Time

	// runProgram replaces the Bubble Tea program runner in tests.
	runProgram func(ctx context.Context, model tea.Model) error
}

func (o Options) withDefaults() Options {
	if o.Version == "" {
		o.Version = DefaultVersion
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// executionScope owns the lifecycle of background engine executions started
// by the mutation tabs. The engine writes audit rows and releases its process
// lock before Execute returns, so Shutdown cancels the scope and waits for
// every in-flight execution to return before the CLI is allowed to close the
// state store.
type executionScope struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	wg      sync.WaitGroup
	closing bool
	err     error
}

func newExecutionScope(parent context.Context) *executionScope {
	ctx, cancel := context.WithCancel(parent)
	return &executionScope{ctx: ctx, cancel: cancel}
}

// start registers one background execution and returns the cancellable
// context it must use. It reports false once shutdown has begun so no new
// store-touching work can start while Shutdown is waiting.
func (s *executionScope) start() (context.Context, func(), bool) {
	if s == nil {
		return context.Background(), func() {}, true
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return nil, nil, false
	}
	s.wg.Add(1)
	ctx := s.ctx
	s.mu.Unlock()

	var once sync.Once
	done := func() { once.Do(s.wg.Done) }
	return ctx, done, true
}

// cancelNow asks in-flight executions to stop without blocking the caller.
func (s *executionScope) cancelNow() {
	if s == nil {
		return
	}
	s.cancel()
}

// recordError persists a non-cancellation execution failure (for example an
// audit write or flock release error) before the execution goroutine signals
// completion, so shutdown can surface it after waiting.
func (s *executionScope) recordError(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = errors.Join(s.err, err)
}

// shutdown cancels in-flight executions and waits for them to finish their
// audit write and lock cleanup. Any non-cancellation execution failure
// recorded while waiting is returned alongside the scope's lifecycle.
func (s *executionScope) shutdown() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// executionShutdownError filters out the benign context cancellation the
// engine returns when shutdown interrupts an execution that still audited its
// partial results and released its lock cleanly. Any audit, lock release, or
// other failure joined with (or independent of) that cancellation survives so
// quitting never hides a persistence failure. context.DeadlineExceeded is
// never benign: audit writes use a bounded timeout, so a deadline is a real
// persistence failure.
func executionShutdownError(err error) error {
	if err == nil || !hasNonCancellationError(err) {
		return nil
	}
	return err
}

func hasNonCancellationError(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range joined.Unwrap() {
			if hasNonCancellationError(inner) {
				return true
			}
		}
		return false
	}
	if describesPersistenceFailure(err) {
		return true
	}
	if inner := errors.Unwrap(err); inner != nil {
		return hasNonCancellationError(inner)
	}
	return !errors.Is(err, context.Canceled)
}

// describesPersistenceFailure reports whether err's own message names an
// audit or lock failure. Such errors are never benign even when their leaf
// cause is context.Canceled or context.DeadlineExceeded, because the engine
// wraps audit writes and flock operations with these stage descriptions.
func describesPersistenceFailure(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "audit") || strings.Contains(msg, "lock")
}

// Run launches the interactive TUI until the user quits or ctx is canceled.
// Its deferred cleanup waits for in-flight executions and releases Keep Awake
// before returning, including on normal quit, interrupts, and errors.
func Run(ctx context.Context, opts Options) (retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = opts.withDefaults()
	runCtx, cancel := context.WithCancel(ctx)
	m := NewModel(runCtx, opts)

	defer func() {
		stopErr := m.Shutdown()
		cancel()
		retErr = errors.Join(retErr, stopErr)
	}()

	runner := opts.runProgram
	if runner == nil {
		runner = func(ctx context.Context, model tea.Model) error {
			_, err := tea.NewProgram(model, tea.WithContext(ctx)).Run()
			if errors.Is(err, tea.ErrInterrupted) {
				// Ctrl+C / SIGINT is a normal way to leave the TUI.
				return nil
			}
			return err
		}
	}

	return runner(runCtx, m)
}
