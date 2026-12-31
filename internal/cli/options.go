package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/registry/embedded"
	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

// DefaultVersion is used when Options.Version is empty.
const DefaultVersion = "2.0.0-dev"

// Sentinel errors returned by the CLI surface.
var (
	// ErrTUINotImplemented is returned when the interactive TUI is requested
	// but no TUIRunner was wired in (Stage 1 default; internal/tui is wired in
	// Stage 2).
	ErrTUINotImplemented = errors.New("cli: TUI runner is not configured (interactive TUI wiring arrives in Stage 2)")
	// ErrTUINonInteractive is returned when `ddup tui` runs without a TTY.
	ErrTUINonInteractive = errors.New("cli: interactive TUI requires a terminal")
)

// TUIRunner launches the interactive Bubble Tea TUI. cmd/ddup wires
// internal/tui into this hook; tests inject a mock runner.
type TUIRunner func(ctx context.Context, deps TUIDeps) error

// TUIDeps is the shared-core dependency bundle handed to a TUIRunner.
//
// Stage 2's internal/tui consumes the same typed models and core objects the
// CLI commands use; it never re-implements scanning, safety, or persistence.
// The CLI owns Store and closes it after the runner returns.
type TUIDeps struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer

	// Config is the loaded single-file user configuration (defaults applied).
	Config *config.Config
	// ConfigPath is the discovered/active config path, empty when no file was
	// found and defaults are in effect.
	ConfigPath   string
	ConfigExists bool

	// Entries is the resolved registry (built-ins + user overrides/custom).
	Entries []registry.Entry
	// Engine is the shared Scan → Plan → Execute orchestrator.
	Engine *engine.Engine
	// Store is the open local state database (audit log + scan cache).
	Store     *store.Store
	StorePath string
	// Monitor is the shared system telemetry monitor (C5).
	Monitor *monitor.Monitor
	// Awake is the shared keep-awake manager (C5).
	Awake *awake.Manager
	// Running is the shared running-app lock/sweep/quit service.
	Running *running.Service

	HomeDir  string
	TrashDir string
	Version  string
	Now      func() time.Time
}

// Options configures the CLI surface. Every field is optional; zero values
// fall back to process stdin/stdout/stderr, standard config discovery, and
// ~/.ddup/state.db. Tests override paths and IO to avoid touching $HOME.
type Options struct {
	// Args overrides os.Args[1:]. Nil uses the process arguments.
	Args []string

	In  io.Reader
	Out io.Writer
	Err io.Writer
	// IsTTY reports whether the session is interactive. Nil checks whether In
	// and Out are both terminal *os.File values.
	IsTTY func() bool

	// ConfigPath is the explicit --config value (highest C3 precedence).
	ConfigPath string
	// StorePath overrides ~/.ddup/state.db.
	StorePath string
	// LockPath overrides the mutating-run flock path.
	LockPath string
	// TrashDir overrides $HOME/.Trash.
	TrashDir string
	// HomeDir overrides os.UserHomeDir.
	HomeDir string
	// XDGConfigHome overrides $XDG_CONFIG_HOME.
	XDGConfigHome string
	// Getenv overrides os.Getenv for DDUP_CONFIG and XDG_CONFIG_HOME.
	Getenv func(string) string

	// TUIRunner launches the interactive TUI when wired.
	TUIRunner TUIRunner
	// CleanSelector overrides the interactive `ddup clean` picker in tests.
	CleanSelector cleanSelectorFunc
	// UpgradeSelector overrides the interactive `ddup upgrade` picker in tests.
	UpgradeSelector upgradeSelectorFunc
	// UninstallSelector overrides the interactive `ddup uninstall` picker in tests.
	UninstallSelector uninstallSelectorFunc
	// UninstallConfirmer overrides the interactive `ddup uninstall` confirmation in tests.
	UninstallConfirmer uninstallConfirmerFunc

	// Monitor overrides the monitor constructed for the `monitor` command.
	Monitor *monitor.Monitor
	// Awake overrides the awake manager constructed for the `awake` command.
	Awake *awake.Manager
	// Running overrides the running-app service constructed for app running,
	// lock, unlock, locks, sweep, and quit commands (useful for side-effect-free tests).
	Running *running.Service

	// OS overrides runtime.GOOS for scanning and engine construction.
	OS string
	// Now overrides the clock used by core constructors.
	Now func() time.Time
	// LookPath and LookupEnv override detect preconditions in the engine.
	LookPath  func(string) (string, error)
	LookupEnv func(string) (string, bool)

	// Version is reported by --version and root summaries.
	Version string
}

func (o Options) withDefaults() Options {
	if o.In == nil {
		o.In = os.Stdin
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Err == nil {
		o.Err = os.Stderr
	}
	if o.Version == "" {
		o.Version = DefaultVersion
	}
	return o
}

// cliState holds per-execution flag values bound to a freshly built command
// tree, so every Execute call is independent and safe for tests.
type cliState struct {
	opts       Options
	jsonOutput bool
	configPath string
	flagParsed bool
}

func newCLIState(opts Options) *cliState {
	opts = opts.withDefaults()
	return &cliState{opts: opts, configPath: opts.ConfigPath}
}

func (s *cliState) out() io.Writer    { return s.opts.Out }
func (s *cliState) errOut() io.Writer { return s.opts.Err }
func (s *cliState) in() io.Reader     { return s.opts.In }

func (s *cliState) getenv(key string) string {
	if s.opts.Getenv != nil {
		return s.opts.Getenv(key)
	}
	return os.Getenv(key)
}

func (s *cliState) isTTY() bool {
	if s.opts.IsTTY != nil {
		return s.opts.IsTTY()
	}
	return isTerminal(s.opts.In) && isTerminal(s.opts.Out)
}

func isTerminal(w any) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

func (s *cliState) now() func() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now
	}
	return time.Now
}

func (s *cliState) homeDir() (string, error) {
	if s.opts.HomeDir != "" {
		return s.opts.HomeDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cli: resolve home directory: %w", err)
	}
	return home, nil
}

func (s *cliState) xdgConfigHome() (string, error) {
	if s.opts.XDGConfigHome != "" {
		return s.opts.XDGConfigHome, nil
	}
	if xdg := s.getenv("XDG_CONFIG_HOME"); xdg != "" {
		return xdg, nil
	}
	home, err := s.homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config"), nil
}

func (s *cliState) defaultConfigPath(format config.Format) (string, error) {
	xdg, err := s.xdgConfigHome()
	if err != nil {
		return "", err
	}
	ext := "yaml"
	if format == config.FormatTOML {
		ext = "toml"
	}
	return filepath.Join(xdg, "ddup", "config."+ext), nil
}

func (s *cliState) storePath() (string, error) {
	if s.opts.StorePath != "" {
		return s.opts.StorePath, nil
	}
	home, err := s.homeDir()
	if err != nil {
		return "", err
	}
	return store.DefaultDBPath(home)
}

func (s *cliState) trashDir() (string, error) {
	if s.opts.TrashDir != "" {
		return s.opts.TrashDir, nil
	}
	home, err := s.homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".Trash"), nil
}

// loadConfig loads the single-file user config using C3 precedence.
func (s *cliState) loadConfig() (*config.Config, string, error) {
	home, err := s.homeDir()
	if err != nil {
		return nil, "", err
	}
	cfg, path, err := config.Load(config.LoadOptions{
		Path:          s.configPath,
		Getenv:        s.opts.Getenv,
		HomeDir:       home,
		XDGConfigHome: s.opts.XDGConfigHome,
	})
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

func resolveEntries(cfg *config.Config) ([]registry.Entry, error) {
	entries, err := embedded.Resolve(cfg.Overrides, cfg.Entries)
	if err != nil {
		return nil, fmt.Errorf("cli: resolve registry: %w", err)
	}
	return entries, nil
}

func (s *cliState) newEngine(cfg *config.Config, entries []registry.Entry, st *store.Store) (*engine.Engine, error) {
	home, err := s.homeDir()
	if err != nil {
		return nil, err
	}
	trash, err := s.trashDir()
	if err != nil {
		return nil, err
	}
	eng, err := engine.New(engine.Options{
		Config:    cfg,
		Entries:   entries,
		Store:     st,
		LockPath:  s.opts.LockPath,
		HomeDir:   home,
		TrashDir:  trash,
		OS:        s.opts.OS,
		Now:       s.opts.Now,
		LookPath:  s.opts.LookPath,
		LookupEnv: s.opts.LookupEnv,
	})
	if err != nil {
		return nil, fmt.Errorf("cli: build engine: %w", err)
	}
	return eng, nil
}

// openStore opens (creating if needed) the SQLite state database.
func (s *cliState) openStore() (*store.Store, string, error) {
	path, err := s.storePath()
	if err != nil {
		return nil, "", err
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, path, err
	}
	return st, path, nil
}

// openExistingStore opens the state database only when the file already
// exists, so read-only commands never create ~/.ddup state as a side effect.
func (s *cliState) openExistingStore() (*store.Store, string, error) {
	path, err := s.storePath()
	if err != nil {
		return nil, "", err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	if info.IsDir() {
		return nil, path, fmt.Errorf("cli: state path %q is a directory", path)
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, path, err
	}
	return st, path, nil
}

// launchTUI prepares the shared core dependencies and invokes the wired TUI
// runner. The runner nil check happens before any state is created.
func (s *cliState) launchTUI(ctx context.Context) error {
	if s.opts.TUIRunner == nil {
		return ErrTUINotImplemented
	}
	cfg, cfgPath, err := s.loadConfig()
	if err != nil {
		return err
	}
	entries, err := resolveEntries(cfg)
	if err != nil {
		return err
	}
	st, storePath, err := s.openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	eng, err := s.newEngine(cfg, entries, st)
	if err != nil {
		return err
	}
	home, err := s.homeDir()
	if err != nil {
		return err
	}
	trash, err := s.trashDir()
	if err != nil {
		return err
	}
	mon := monitor.New(monitor.WithStore(st))
	aw := s.opts.Awake
	if aw == nil {
		aw = awake.New()
	}
	runSvc := running.NewService(
		running.WithStore(st),
		running.WithNow(s.now()),
		running.WithGetenv(s.getenv),
	)
	defer runSvc.Close()
	deps := TUIDeps{
		In:           s.in(),
		Out:          s.out(),
		Err:          s.errOut(),
		Config:       cfg,
		ConfigPath:   cfgPath,
		ConfigExists: cfgPath != "",
		Entries:      entries,
		Engine:       eng,
		Store:        st,
		StorePath:    storePath,
		Monitor:      mon,
		Awake:        aw,
		Running:      runSvc,
		HomeDir:      home,
		TrashDir:     trash,
		Version:      s.opts.Version,
		Now:          s.now(),
	}
	if err := s.opts.TUIRunner(ctx, deps); err != nil {
		return err
	}
	return nil
}
