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
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/registry"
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
	Awake    Awake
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

// Run launches the interactive TUI until the user quits or ctx is canceled.
// It always releases Keep Awake before returning, including on errors and
// interrupts.
func Run(ctx context.Context, opts Options) error {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = opts.withDefaults()
	runCtx, cancel := context.WithCancel(ctx)
	m := NewModel(runCtx, opts)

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

	runErr := runner(runCtx, m)
	stopErr := m.Shutdown()
	cancel()
	return errors.Join(runErr, stopErr)
}
