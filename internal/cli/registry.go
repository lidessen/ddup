package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/registry/embedded"
)

func newRegistryCommand(st *cliState) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "registry",
		Short: "Inspect, validate, and manage the declarative registry and config",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return fmt.Errorf("cli: registry requires a subcommand: list, show, validate, config-path, init")
		},
	}
	cmd.AddCommand(
		newRegistryListCommand(st),
		newRegistryShowCommand(st),
		newRegistryValidateCommand(st),
		newRegistryConfigPathCommand(st),
		newRegistryInitCommand(st),
	)
	return cmd
}

// ---- list ----

type registryListEntryOutput struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	Category         string   `json:"category"`
	Risk             string   `json:"risk"`
	Enabled          bool     `json:"enabled"`
	EnabledByDefault bool     `json:"enabled_by_default"`
	Source           string   `json:"source"`
	Platforms        []string `json:"platforms"`
	Tags             []string `json:"tags"`
	RequiresFDA      bool     `json:"requires_fda"`
}

type registryListOutput struct {
	ConfigPath string                    `json:"config_path"`
	Count      int                       `json:"count"`
	Entries    []registryListEntryOutput `json:"entries"`
}

func newRegistryListCommand(st *cliState) *cobra.Command {
	var kindFilter, catFilter, query string
	var enabledOnly bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List resolved registry entries (built-ins + overrides + custom)",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if kindFilter != "" && kindFilter != "cleanup" && kindFilter != "upgrade" {
				return fmt.Errorf("cli: --kind must be cleanup or upgrade (got %q)", kindFilter)
			}
			cfg, cfgPath, err := st.loadConfig()
			if err != nil {
				return err
			}
			entries, err := resolveEntries(cfg)
			if err != nil {
				return err
			}
			q := strings.ToLower(strings.TrimSpace(query))
			filtered := make([]registryListEntryOutput, 0, len(entries))
			for _, e := range entries {
				if kindFilter != "" && string(e.Kind) != kindFilter {
					continue
				}
				if catFilter != "" && !strings.EqualFold(e.Category, catFilter) {
					continue
				}
				if enabledOnly && !e.EnabledByDefault {
					continue
				}
				if q != "" {
					hay := strings.ToLower(e.ID + " " + e.Name + " " + e.Category + " " + strings.Join(e.Tags, " "))
					if !strings.Contains(hay, q) {
						continue
					}
				}
				filtered = append(filtered, registryListEntryOutput{
					ID:               e.ID,
					Name:             e.Name,
					Kind:             string(e.Kind),
					Category:         e.Category,
					Risk:             string(e.Risk),
					Enabled:          e.EnabledByDefault,
					EnabledByDefault: e.EnabledByDefault,
					Source:           e.Source,
					Platforms:        nonNilStrings(e.Platforms),
					Tags:             nonNilStrings(e.Tags),
					RequiresFDA:      e.RequiresFDA,
				})
			}
			out := registryListOutput{
				ConfigPath: cfgPath,
				Count:      len(filtered),
				Entries:    filtered,
			}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeRegistryListHuman(st.out(), out, st.palette())
			return nil
		},
	}
	cmd.Flags().StringVar(&kindFilter, "kind", "", "Filter by kind (cleanup|upgrade)")
	cmd.Flags().StringVar(&catFilter, "category", "", "Filter by category")
	cmd.Flags().StringVarP(&query, "query", "q", "", "Filter by substring match on ID, name, category, or tags")
	cmd.Flags().BoolVar(&enabledOnly, "enabled", false, "Only show entries enabled by default")
	return cmd
}

func writeRegistryListHuman(out io.Writer, res registryListOutput, pal cliPalette) {
	if res.ConfigPath == "" {
		writeLine(out, "%s", pal.Muted("config: none (built-in defaults)"))
	} else {
		writeLine(out, "%s", pal.Muted("config: "+res.ConfigPath))
	}
	idW, catW := 24, 14
	for _, e := range res.Entries {
		if len(e.ID) > idW {
			idW = len(e.ID)
		}
		if len(e.Category) > catW {
			catW = len(e.Category)
		}
	}
	writeLine(out, "%s", pal.Muted(fmt.Sprintf("%-*s  %-8s  %-*s  %-11s  %-7s  %s",
		idW, "ID", "KIND", catW, "CATEGORY", "RISK", "ENABLED", "SOURCE")))
	for _, e := range res.Entries {
		riskPadded := fmt.Sprintf("%-11s", e.Risk)
		var riskStyled string
		switch e.Risk {
		case "destructive":
			riskStyled = pal.Danger(riskPadded)
		case "caution":
			riskStyled = pal.Warn(riskPadded)
		case "safe":
			riskStyled = pal.Ok(riskPadded)
		default:
			riskStyled = pal.Muted(riskPadded)
		}
		enabledStr := fmt.Sprintf("%-7t", e.Enabled)
		if e.Enabled {
			enabledStr = pal.Ok(enabledStr)
		} else {
			enabledStr = pal.Muted(enabledStr)
		}
		writeLine(out, "%-*s  %s  %s  %s  %s  %s",
			idW, e.ID,
			pal.Muted(fmt.Sprintf("%-8s", e.Kind)),
			pal.Muted(fmt.Sprintf("%-*s", catW, e.Category)),
			riskStyled,
			enabledStr,
			pal.Muted(e.Source),
		)
	}
}

// ---- show ----

type registryShowOutput struct {
	ConfigPath string      `json:"config_path"`
	Entry      entryOutput `json:"entry"`
}

func newRegistryShowCommand(st *cliState) *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show the full descriptor for one resolved entry",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id := args[0]
			cfg, cfgPath, err := st.loadConfig()
			if err != nil {
				return err
			}
			entries, err := resolveEntries(cfg)
			if err != nil {
				return err
			}
			var found *registry.Entry
			for i := range entries {
				if entries[i].ID == id {
					found = &entries[i]
					break
				}
			}
			if found == nil {
				return fmt.Errorf("cli: registry entry %q not found", id)
			}
			out := registryShowOutput{ConfigPath: cfgPath, Entry: toEntryOutput(*found)}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			pal := st.palette()
			writeLine(st.out(), "%s %s %s %s",
				pal.Title(found.ID), pal.Muted("—"), pal.Bold(found.Name),
				pal.Muted(fmt.Sprintf("(source: %s · enabled: %t)", found.Source, found.EnabledByDefault)))
			data, err := yaml.Marshal(*found)
			if err != nil {
				return fmt.Errorf("cli: render entry: %w", err)
			}
			_, _ = st.out().Write(data)
			return nil
		},
	}
}

// ---- validate ----

type validationDiagnostic struct {
	Level   string `json:"level"`
	Source  string `json:"source"`
	Path    string `json:"path,omitempty"`
	EntryID string `json:"entry_id,omitempty"`
	Message string `json:"message"`
}

type validateOutput struct {
	Valid           bool                   `json:"valid"`
	ConfigPath      string                 `json:"config_path"`
	BuiltinEntries  int                    `json:"builtin_entries"`
	ResolvedEntries int                    `json:"resolved_entries"`
	Diagnostics     []validationDiagnostic `json:"diagnostics"`
}

func newRegistryValidateCommand(st *cliState) *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Strictly validate built-in descriptors and the active user config",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			out := validateOutput{Diagnostics: make([]validationDiagnostic, 0)}
			addError := func(source, path, message string) {
				out.Diagnostics = append(out.Diagnostics, validationDiagnostic{
					Level:   "error",
					Source:  source,
					Path:    path,
					Message: message,
				})
			}

			builtins, err := embedded.LoadBuiltins()
			if err != nil {
				addError("builtin", "", err.Error())
			} else {
				out.BuiltinEntries = len(builtins.Entries)
			}

			cfg, cfgPath, cfgErr := st.loadConfig()
			if cfgPath != "" {
				out.ConfigPath = cfgPath
			} else {
				out.ConfigPath = st.configPath
			}
			if cfgErr != nil {
				addError("config", out.ConfigPath, cfgErr.Error())
			} else {
				resolved, resolveErr := embedded.Resolve(cfg.Overrides, cfg.Entries)
				if resolveErr != nil {
					addError("registry", out.ConfigPath, resolveErr.Error())
				} else {
					out.ResolvedEntries = len(resolved)
				}
			}

			out.Valid = len(out.Diagnostics) == 0
			if st.jsonOutput {
				if err := writeJSON(st.out(), out); err != nil {
					return err
				}
			} else {
				writeValidateHuman(st.out(), out)
			}
			if !out.Valid {
				return reportErr(fmt.Errorf("registry validation failed: %d error(s)", len(out.Diagnostics)))
			}
			return nil
		},
	}
}

func writeValidateHuman(out io.Writer, res validateOutput) {
	if res.Valid {
		writeLine(out, "registry valid: %d built-in entries, %d resolved entries", res.BuiltinEntries, res.ResolvedEntries)
	} else {
		writeLine(out, "registry invalid: %d error(s)", len(res.Diagnostics))
	}
	if res.ConfigPath == "" {
		writeLine(out, "config: none (built-in defaults)")
	} else {
		writeLine(out, "config: %s", res.ConfigPath)
	}
	for _, d := range res.Diagnostics {
		writeLine(out, "  [%s] %s: %s", d.Level, d.Source, d.Message)
	}
}

// ---- config-path ----

type configCandidateOutput struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	Exists bool   `json:"exists"`
}

type configPathOutput struct {
	Explicit       string                  `json:"explicit,omitempty"`
	EnvConfig      string                  `json:"env_config,omitempty"`
	XDGConfigHome  string                  `json:"xdg_config_home"`
	HomeDir        string                  `json:"home_dir"`
	DiscoveredPath string                  `json:"discovered_path"`
	Format         string                  `json:"format,omitempty"`
	Exists         bool                    `json:"exists"`
	DefaultPath    string                  `json:"default_path"`
	Candidates     []configCandidateOutput `json:"candidates"`
	Precedence     []string                `json:"precedence"`
}

var configPrecedence = []string{
	"--config",
	"DDUP_CONFIG",
	"$XDG_CONFIG_HOME/ddup/config.{yaml,yml,toml}",
	"~/.config/ddup/config.{yaml,yml,toml}",
}

func newRegistryConfigPathCommand(st *cliState) *cobra.Command {
	return &cobra.Command{
		Use:   "config-path",
		Short: "Show discovered/default config paths and C3 precedence",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			home, err := st.homeDir()
			if err != nil {
				return err
			}
			xdg, err := st.xdgConfigHome()
			if err != nil {
				return err
			}
			out := configPathOutput{
				Explicit:      st.configPath,
				EnvConfig:     st.getenv("DDUP_CONFIG"),
				XDGConfigHome: xdg,
				HomeDir:       home,
				DefaultPath:   filepath.Join(xdg, "ddup", "config.yaml"),
				Candidates:    make([]configCandidateOutput, 0),
				Precedence:    append([]string(nil), configPrecedence...),
			}
			addCandidate := func(path, source string) {
				if path == "" {
					return
				}
				info, statErr := os.Stat(path)
				out.Candidates = append(out.Candidates, configCandidateOutput{
					Path:   path,
					Source: source,
					Exists: statErr == nil && !info.IsDir(),
				})
			}
			addCandidate(out.Explicit, "--config")
			addCandidate(out.EnvConfig, "DDUP_CONFIG")
			dirs := []struct {
				path   string
				source string
			}{
				{filepath.Join(xdg, "ddup"), "$XDG_CONFIG_HOME/ddup"},
				{filepath.Join(home, ".config", "ddup"), "~/.config/ddup"},
			}
			seenDirs := make(map[string]struct{}, len(dirs))
			for _, d := range dirs {
				clean := filepath.Clean(d.path)
				if _, dup := seenDirs[clean]; dup {
					continue
				}
				seenDirs[clean] = struct{}{}
				for _, name := range standardConfigNames {
					addCandidate(filepath.Join(clean, name), d.source)
				}
			}

			discovered, err := config.Discover(config.LoadOptions{
				Path:          st.configPath,
				Getenv:        st.opts.Getenv,
				HomeDir:       home,
				XDGConfigHome: st.opts.XDGConfigHome,
			})
			if err != nil {
				return err
			}
			out.DiscoveredPath = discovered
			if discovered != "" {
				out.Exists = true
				if format, err := config.FormatFromPath(discovered); err == nil {
					out.Format = string(format)
				}
			}

			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeConfigPathHuman(st.out(), out)
			return nil
		},
	}
}

func writeConfigPathHuman(out io.Writer, res configPathOutput) {
	writeLine(out, "precedence: --config > DDUP_CONFIG > $XDG_CONFIG_HOME/ddup > ~/.config/ddup")
	if res.Explicit != "" {
		writeLine(out, "--config: %s", res.Explicit)
	}
	if res.EnvConfig != "" {
		writeLine(out, "DDUP_CONFIG: %s", res.EnvConfig)
	}
	if res.DiscoveredPath != "" {
		writeLine(out, "discovered: %s (%s)", res.DiscoveredPath, res.Format)
	} else {
		writeLine(out, "discovered: none")
	}
	writeLine(out, "default: %s", res.DefaultPath)
}

// ---- init ----

type initConfigOutput struct {
	Path        string `json:"path"`
	Format      string `json:"format"`
	Created     bool   `json:"created"`
	Overwritten bool   `json:"overwritten"`
}

func newRegistryInitCommand(st *cliState) *cobra.Command {
	var formatFlag, pathFlag string
	var forceFlag bool

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Generate a clean single-file config.yaml or config.toml template",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			target, format, err := st.resolveConfigTarget(pathFlag, formatFlag)
			if err != nil {
				return err
			}
			if err := checkConfigTargetConflict(target); err != nil {
				return err
			}
			data, err := renderInitConfig(format)
			if err != nil {
				return err
			}
			overwritten, err := writeConfigTarget(target, data, forceFlag)
			if err != nil {
				return err
			}
			out := initConfigOutput{
				Path:        target,
				Format:      string(format),
				Created:     !overwritten,
				Overwritten: overwritten,
			}
			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			verb := "Wrote"
			if overwritten {
				verb = "Overwrote"
			}
			writeLine(st.out(), "%s %s config: %s", verb, out.Format, out.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&formatFlag, "format", "", "Config format: yaml or toml (inferred from --path when omitted)")
	cmd.Flags().StringVar(&pathFlag, "path", "", "Target config file or directory (defaults to the C3 config location)")
	cmd.Flags().BoolVar(&forceFlag, "force", false, "Overwrite an existing target config file")
	return cmd
}
