package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/config"
)

const migrateTaskReason = "v1 tasks are shell commands and are not representable as declarative v2 entries; recreate manually if still needed"

type migrateTaskOutput struct {
	Index        int    `json:"index"`
	Name         string `json:"name"`
	Command      string `json:"command"`
	CheckCommand string `json:"check_command,omitempty"`
	Description  string `json:"description,omitempty"`
	Disabled     bool   `json:"disabled"`
	Enabled      bool   `json:"enabled"`
	DisabledFlag *bool  `json:"disabled_flag,omitempty"`
	EnabledFlag  *bool  `json:"enabled_flag,omitempty"`
	Disposition  string `json:"disposition"`
	Reason       string `json:"reason,omitempty"`
}

type migrateOutput struct {
	From          string              `json:"from"`
	To            string              `json:"to"`
	Format        string              `json:"format"`
	DryRun        bool                `json:"dry_run"`
	Written       bool                `json:"written"`
	Overwritten   bool                `json:"overwritten"`
	TargetExisted bool                `json:"target_existed"`
	TasksTotal    int                 `json:"tasks_total"`
	TasksEnabled  int                 `json:"tasks_enabled"`
	TasksDisabled int                 `json:"tasks_disabled"`
	Tasks         []migrateTaskOutput `json:"tasks"`
	Warnings      []string            `json:"warnings"`
	ConfigPreview string              `json:"config_preview"`
}

func newMigrateCommand(st *cliState) *cobra.Command {
	var fromFlag, toFlag, formatFlag string
	var writeFlag, forceFlag bool

	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "One-way migration preview/write from legacy v1 ~/.ddup.yml to v2 config",
		Long: `Migrate reads a legacy v1 ~/.ddup.yml with the isolated read-only parser
(CORE-DESIGN C7) and renders a clean v2 single-file config.

The legacy file is never modified. Without --write this is a dry-run preview
with zero mutation. With --write a v2 config is written only when the target
does not already exist unless --force is passed.

Legacy v1 task semantics are intentionally not imported into the v2 runtime
schema; each task is listed in the output and as comments in the generated
config for manual recreation as declarative v2 entries.`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			home, err := st.homeDir()
			if err != nil {
				return err
			}
			from := fromFlag
			if from == "" {
				from = filepath.Join(home, ".ddup.yml")
			} else {
				from = expandUserPath(home, from)
			}

			legacy, err := config.LoadLegacyConfigFile(from)
			if err != nil {
				return fmt.Errorf("cli: read legacy config %q: %w", from, err)
			}

			target, format, err := st.resolveConfigTarget(toFlag, formatFlag)
			if err != nil {
				return err
			}
			if sameConfigFile(from, target) {
				return fmt.Errorf("cli: migrate --from %q and --to %q refer to the same file; refusing to overwrite the legacy config source", from, target)
			}
			data, err := renderMigrateConfig(format, from, legacy.Tasks)
			if err != nil {
				return err
			}

			out := migrateOutput{
				From:          from,
				To:            target,
				Format:        string(format),
				DryRun:        !writeFlag,
				TargetExisted: fileExists(target),
				Tasks:         make([]migrateTaskOutput, 0, len(legacy.Tasks)),
				Warnings:      make([]string, 0),
				ConfigPreview: string(data),
			}
			for i, t := range legacy.Tasks {
				disabled := t.IsDisabled()
				if disabled {
					out.TasksDisabled++
				} else {
					out.TasksEnabled++
				}
				out.Tasks = append(out.Tasks, migrateTaskOutput{
					Index:        i,
					Name:         t.Name,
					Command:      t.Command,
					CheckCommand: t.CheckCommand,
					Description:  t.Description,
					Disabled:     disabled,
					Enabled:      !disabled,
					DisabledFlag: cloneBoolPtr(t.Disabled),
					EnabledFlag:  cloneBoolPtr(t.Enabled),
					Disposition:  "manual",
					Reason:       migrateTaskReason,
				})
			}
			out.TasksTotal = len(out.Tasks)
			if out.TasksTotal > 0 {
				out.Warnings = append(out.Warnings,
					"legacy v1 task semantics are not imported into the v2 runtime schema (CORE-DESIGN C7); recreate needed tasks as declarative v2 entries",
				)
			}

			if writeFlag {
				if err := checkConfigTargetConflict(target); err != nil {
					return err
				}
				overwritten, err := writeConfigTarget(target, data, forceFlag)
				if err != nil {
					return err
				}
				out.Written = true
				out.Overwritten = overwritten
			}

			if st.jsonOutput {
				return writeJSON(st.out(), out)
			}
			writeMigrateHuman(st.out(), out, st.palette())
			return nil
		},
	}

	cmd.Flags().StringVar(&fromFlag, "from", "", "Legacy v1 config path (default ~/.ddup.yml)")
	cmd.Flags().BoolVar(&writeFlag, "write", false, "Write the v2 config (default is a zero-mutation preview)")
	cmd.Flags().StringVar(&toFlag, "to", "", "Target v2 config file or directory (defaults to the C3 config location)")
	cmd.Flags().StringVar(&formatFlag, "format", "", "Target format: yaml or toml (inferred from --to when omitted)")
	cmd.Flags().BoolVar(&forceFlag, "force", false, "Overwrite an existing target config file")
	return cmd
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func writeMigrateHuman(out io.Writer, res migrateOutput, pal cliPalette) {
	if res.DryRun {
		writeLine(out, "%s", pal.Title("Migration preview (dry run)")+pal.Muted(" — no files have been written."))
	} else if res.Written {
		verb := "Wrote"
		if res.Overwritten {
			verb = "Overwrote"
		}
		writeLine(out, "%s", pal.Ok(fmt.Sprintf("%s v2 %s config: %s", verb, res.Format, res.To)))
	}
	writeLine(out, "%s %s", pal.Muted("from:"), res.From+pal.Muted(" (legacy v1, read-only)"))
	writeLine(out, "%s %s", pal.Muted("to:  "), fmt.Sprintf("%s (%s)", res.To, res.Format))
	writeLine(out, "%s %d total (%d enabled, %d disabled)", pal.Muted("legacy tasks:"), res.TasksTotal, res.TasksEnabled, res.TasksDisabled)
	for _, t := range res.Tasks {
		state := pal.Ok("enabled")
		if t.Disabled {
			state = pal.Muted("disabled")
		}
		writeLine(out, "  %s %s (%s): %s", pal.Muted(fmt.Sprintf("[%d]", t.Index)), pal.Bold(t.Name), state, t.Command)
	}
	for _, w := range res.Warnings {
		writeLine(out, "%s %s", pal.Warn("warning:"), w)
	}
	if res.DryRun {
		writeLine(out, "\n%s\n%s", pal.Heading("Generated config preview:"), res.ConfigPreview)
		writeLine(out, "%s", pal.Muted("Run with --write to write this config."))
	}
}
