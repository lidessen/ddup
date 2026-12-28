package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/registry"
)

// commandOrder is the stable list of CLI commands reported by root summaries.
var commandOrder = []string{
	"analyze",
	"apps",
	"scan",
	"clean",
	"uninstall",
	"upgrade",
	"registry",
	"history",
	"migrate",
	"monitor",
	"awake",
	"tui",
}

// Execute builds the Cobra command tree, applies Fang styling/version/signal
// handling, and runs the CLI with opts.Args (or os.Args[1:] when nil).
//
// All command output goes to opts.Out (stdout) and opts.Err (stderr). In
// --json mode every command writes a single JSON document (or NDJSON for
// monitor --watch) to stdout; errors are also rendered as a JSON object on
// stdout while remaining non-zero exit statuses.
func Execute(ctx context.Context, opts Options) error {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = opts.withDefaults()
	st := newCLIState(opts)
	root := buildRoot(st)
	args := resolveArgs(opts.Args)
	if opts.Args != nil {
		root.SetArgs(opts.Args)
	}
	// Pre-scan the raw arguments for --json so flag-parse failures (before
	// pflag finishes binding --json) still emit a JSON envelope. This value is
	// kept separate from Cobra's bound st.jsonOutput: if Cobra parsed flags and
	// entered command execution, the parsed value is authoritative; if parsing
	// stopped partway through, the raw pre-scan decides because Cobra may have
	// applied only the flags preceding the failure.
	rawJSON := argsRequestJSON(args)
	return fang.Execute(
		ctx,
		root,
		fang.WithVersion(opts.Version),
		fang.WithNotifySignal(os.Interrupt, syscall.SIGTERM),
		fang.WithErrorHandler(func(_ io.Writer, _ fang.Styles, err error) {
			if err == nil {
				return
			}
			useJSON := rawJSON
			if st.flagParsed {
				useJSON = st.jsonOutput
			}
			if useJSON && !isReported(err) {
				if writeErr := writeJSON(st.out(), map[string]string{"error": err.Error()}); writeErr != nil {
					_, _ = fmt.Fprintf(st.errOut(), "Error: %v (and failed to encode JSON error: %v)\n", err, writeErr)
					return
				}
			}
			_, _ = fmt.Fprintf(st.errOut(), "Error: %v\n", err)
		}),
	)
}

// resolveArgs returns the arguments Cobra will parse: the explicit Options.Args
// when provided, otherwise the process arguments.
func resolveArgs(args []string) []string {
	if args != nil {
		return args
	}
	return os.Args[1:]
}

// argsRequestJSON mirrors pflag's boolean parsing for the persistent --json
// flag before Cobra binds it: a bare --json means true, a value after "=" is
// parsed with strconv.ParseBool (pflag's exact parser), and the last
// occurrence before "--" wins.
func argsRequestJSON(args []string) bool {
	enabled := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--json" {
			enabled = true
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--json="); ok {
			if parsed, err := strconv.ParseBool(val); err == nil {
				enabled = parsed
			}
		}
	}
	return enabled
}

func buildRoot(st *cliState) *cobra.Command {
	root := &cobra.Command{
		Use:   "ddup",
		Short: "DDUP — declarative, safe-by-default macOS cleanup and upgrade workbench",
		Long: `DDUP (DayDayUp) v2 is a declarative, safe-by-default macOS cleanup,
upgrade, and system utility workbench.

Every mutating command follows Scan → Plan → Execute. Cleanup and upgrade
commands preview with a pure Plan unless --apply is passed, deletions are
Trash-first by default, and all executions are audited in ~/.ddup/state.db.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			st.flagParsed = true
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if st.jsonOutput {
				return runRootSummary(st, true)
			}
			if st.isTTY() {
				return st.launchTUI(ctx)
			}
			return runRootSummary(st, false)
		},
	}
	root.SetOut(st.out())
	root.SetErr(st.errOut())
	root.PersistentFlags().StringVar(&st.configPath, "config", st.opts.ConfigPath,
		"Path to an explicit config.yaml/config.toml file (overrides C3 discovery)")
	root.PersistentFlags().BoolVar(&st.jsonOutput, "json", false,
		"Write machine-readable JSON output to stdout")

	root.AddCommand(
		newAnalyzeCommand(st),
		newAppsCommand(st),
		newScanCommand(st),
		newCleanCommand(st),
		newUninstallCommand(st),
		newUpgradeCommand(st),
		newRegistryCommand(st),
		newHistoryCommand(st),
		newMigrateCommand(st),
		newMonitorCommand(st),
		newAwakeCommand(st),
		newTUICommand(st),
	)
	return root
}

type rootSummaryOutput struct {
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	ConfigPath     string   `json:"config_path"`
	ConfigExists   bool     `json:"config_exists"`
	StorePath      string   `json:"store_path"`
	StoreExists    bool     `json:"store_exists"`
	EntryCount     int      `json:"entries"`
	BuiltinEntries int      `json:"builtin_entries"`
	CustomEntries  int      `json:"custom_entries"`
	CleanupEntries int      `json:"cleanup_entries"`
	UpgradeEntries int      `json:"upgrade_entries"`
	Commands       []string `json:"commands"`
	TUI            bool     `json:"tui"`
}

func runRootSummary(st *cliState, asJSON bool) error {
	cfg, cfgPath, err := st.loadConfig()
	if err != nil {
		return err
	}
	entries, err := resolveEntries(cfg)
	if err != nil {
		return err
	}
	storePath, err := st.storePath()
	if err != nil {
		return err
	}
	storeExists := fileExists(storePath)

	summary := rootSummaryOutput{
		Name:         "ddup",
		Version:      st.opts.Version,
		ConfigPath:   cfgPath,
		ConfigExists: cfgPath != "",
		StorePath:    storePath,
		StoreExists:  storeExists,
		EntryCount:   len(entries),
		Commands:     append([]string(nil), commandOrder...),
		TUI:          false,
	}
	for _, e := range entries {
		if e.Source == registry.SourceCustom {
			summary.CustomEntries++
		} else {
			summary.BuiltinEntries++
		}
		switch e.Kind {
		case registry.KindCleanup:
			summary.CleanupEntries++
		case registry.KindUpgrade:
			summary.UpgradeEntries++
		}
	}
	if asJSON {
		return writeJSON(st.out(), summary)
	}

	w := st.out()
	writeLine(w, "ddup %s", summary.Version)
	if summary.ConfigExists {
		writeLine(w, "config:  %s", summary.ConfigPath)
	} else {
		writeLine(w, "config:  none found (using defaults; create one with `ddup registry init`)")
	}
	writeLine(w, "state:   %s", summary.StorePath)
	writeLine(w, "entries: %d (%d cleanup, %d upgrade)", summary.EntryCount, summary.CleanupEntries, summary.UpgradeEntries)
	writeLine(w, "commands: analyze, apps, scan, clean, uninstall, upgrade, registry, history, migrate, monitor, awake, tui")
	writeLine(w, "run `ddup <command> --help` for details, or `ddup --json` for machine-readable output")
	return nil
}

func newTUICommand(st *cliState) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Launch the interactive Bubble Tea TUI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if st.jsonOutput {
				return errors.New("cli: tui is interactive and does not produce --json output; use the other subcommands with --json")
			}
			if !st.isTTY() {
				return fmt.Errorf("%w (no interactive terminal detected)", ErrTUINonInteractive)
			}
			return st.launchTUI(cmd.Context())
		},
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// expandUserPath expands a leading ~ or $HOME using the provided home dir.
func expandUserPath(home, raw string) string {
	if raw == "" || home == "" {
		return raw
	}
	switch {
	case raw == "~" || raw == "$HOME" || raw == "${HOME}":
		return home
	case len(raw) > 2 && raw[:2] == "~/" && raw[0] == '~':
		return filepath.Join(home, raw[2:])
	case len(raw) > 6 && raw[:6] == "$HOME/":
		return filepath.Join(home, raw[6:])
	case len(raw) > 8 && raw[:8] == "${HOME}/":
		return filepath.Join(home, raw[8:])
	default:
		return raw
	}
}
