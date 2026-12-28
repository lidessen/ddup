package cli

import (
	"context"
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

type mutationFlags struct {
	categories []string
	ids        []string
	riskRaw    string
	apply      bool
	permanent  bool
	verbose    bool
}

func newCleanCommand(st *cliState) *cobra.Command {
	var flags mutationFlags
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Scan, plan, and (with --apply) execute cleanup entries",
		Long: `Clean runs Scan → Plan → Execute for cleanup entries.

Without --apply it is a pure dry-run Plan preview: nothing is mutated and no
state database is created. With --apply it acquires the C6 process lock,
executes with the C2 safety policy, and records audit rows in the state store.
Deletions are Trash-first unless --permanent is set.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMutation(cmd.Context(), st, "clean", registry.KindCleanup, flags)
		},
	}
	cmd.Flags().StringSliceVar(&flags.categories, "category", nil, "Only plan entries in these categories (repeatable or comma-separated)")
	cmd.Flags().StringSliceVar(&flags.ids, "id", nil, "Only plan these entry IDs (repeatable or comma-separated)")
	cmd.Flags().StringVar(&flags.riskRaw, "risk", "", "Limit planning to entries at or below this risk tier (safe|caution|destructive)")
	cmd.Flags().BoolVar(&flags.apply, "apply", false, "Execute the plan (default is a dry-run preview with zero mutation)")
	cmd.Flags().BoolVar(&flags.permanent, "permanent", false, "Disable Trash-first and remove targets permanently")
	cmd.Flags().BoolVar(&flags.verbose, "verbose", false, "Show every matched item without collapsing long lists")
	return cmd
}

func newUpgradeCommand(st *cliState) *cobra.Command {
	var flags mutationFlags
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Scan, plan, and (with --apply) execute upgrade entries",
		Long: `Upgrade runs Scan → Plan → Execute for upgrade entries.

Without --apply it is a pure dry-run Plan preview (including current -> latest
version information where available) with zero mutation. With --apply it
acquires the C6 process lock, executes the controlled commands, and records
audit rows in the state store.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMutation(cmd.Context(), st, "upgrade", registry.KindUpgrade, flags)
		},
	}
	cmd.Flags().StringSliceVar(&flags.categories, "category", nil, "Only plan entries in these categories (repeatable or comma-separated)")
	cmd.Flags().StringSliceVar(&flags.ids, "id", nil, "Only plan these entry IDs (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&flags.apply, "apply", false, "Execute the plan (default is a dry-run preview with zero mutation)")
	cmd.Flags().BoolVar(&flags.verbose, "verbose", false, "Show every matched item without collapsing long lists")
	return cmd
}

func runMutation(ctx context.Context, st *cliState, mode string, kind registry.Kind, flags mutationFlags) error {
	riskMax, err := parseRiskMax(flags.riskRaw)
	if err != nil {
		return err
	}

	cfg, _, err := st.loadConfig()
	if err != nil {
		return err
	}
	entries, err := resolveEntries(cfg)
	if err != nil {
		return err
	}
	if err := validateExplicitIDs(entries, flags.ids, kind, riskMax); err != nil {
		return err
	}

	// Work on a copy: --permanent disables Trash-first for this run only.
	effective := *cfg
	if flags.permanent {
		effective.Safety.TrashFirst = false
	}
	trashFirst := effective.Safety.TrashFirst

	var stHandle *store.Store
	if flags.apply {
		stHandle, _, err = st.openStore()
		if err != nil {
			return err
		}
		defer stHandle.Close()
	}

	var eng *engine.Engine
	if flags.apply {
		eng, err = st.newEngine(&effective, entries, stHandle)
	} else {
		// Dry-run preview never opens or creates the state database.
		eng, err = st.newEngine(&effective, entries, nil)
	}
	if err != nil {
		return err
	}

	scanReport, err := eng.Scan(ctx, engine.ScanRequest{
		EntryIDs:        flags.ids,
		Kind:            kind,
		Categories:      flags.categories,
		IncludeDisabled: len(flags.ids) > 0,
	})
	if err != nil {
		return err
	}
	if riskMax != nil {
		scanReport = filterScanByRisk(scanReport, *riskMax)
	}

	planReq := engine.PlanRequest{
		DryRun:             !flags.apply,
		ConfirmCaution:     flags.apply,
		ConfirmDestructive: flags.apply,
	}
	plan, err := eng.Plan(scanReport, planReq)
	if err != nil {
		return err
	}

	if !flags.apply {
		out := toPlanOutput(mode, plan, trashFirst)
		if st.jsonOutput {
			return writeJSON(st.out(), out)
		}
		writePlanHuman(st.out(), out, flags.verbose)
		return nil
	}

	report, execErr := eng.Execute(ctx, plan, engine.ExecuteRequest{
		DryRun:             false,
		ConfirmCaution:     true,
		ConfirmDestructive: true,
	})
	if report == nil {
		return execErr
	}
	out := toMutationOutput(mode, plan, report, trashFirst)
	if st.jsonOutput {
		if err := writeJSON(st.out(), out); err != nil {
			return err
		}
	} else {
		writeMutationHuman(st.out(), out)
	}
	if execErr != nil {
		return reportErr(execErr)
	}
	return nil
}

func writePlanHuman(out io.Writer, res planOutput, verbose bool) {
	writeLine(out, "Dry run preview (%s) — no changes have been made.", res.Mode)
	writeLine(out, "deletion mode: %s | entries: %d executable, %d blocked | items: %d executable, %d blocked | estimated: %s",
		res.DeletionMode, res.Summary.ExecutableEntries, res.Summary.BlockedEntries,
		res.Summary.ExecutableItems, res.Summary.BlockedItems, formatBytes(res.Summary.EstimatedBytes))
	sorted := make([]planEntryOutput, len(res.Entries))
	copy(sorted, res.Entries)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].EstimatedBytes != sorted[j].EstimatedBytes {
			return sorted[i].EstimatedBytes > sorted[j].EstimatedBytes
		}
		return sorted[i].ID < sorted[j].ID
	})
	for _, e := range sorted {
		state := "allowed"
		if !e.Allowed {
			state = "blocked: " + e.BlockedReason
		} else if e.RequiresConfirmation && !e.Confirmed {
			state = "allowed (requires confirmation)"
		}
		writeLine(out, "  [%s] %s — %s (%s, %s, %s, %s, %s)",
			e.Risk, e.ID, e.Name, e.Kind, e.Category, e.DeletionMode, state, formatBytes(e.EstimatedBytes))
		limit := len(e.Items)
		if !verbose && limit > maxCompactItems {
			limit = maxCompactItems
		}
		for _, it := range e.Items[:limit] {
			versions := ""
			if it.CurrentVersion != "" || it.LatestVersion != "" {
				versions = fmt.Sprintf(" (%s -> %s)", it.CurrentVersion, it.LatestVersion)
			}
			flag := "would run"
			if !it.Selected {
				flag = "not selected"
			} else if it.Blocked {
				flag = "blocked: " + it.BlockReason
			}
			writeLine(out, "      - %s%s [%s] — %s", it.Target, versions, formatBytes(it.Bytes), flag)
		}
		if limit < len(e.Items) {
			writeLine(out, "      ... and %d more items (pass --verbose to list all)", len(e.Items)-limit)
		}
		for _, d := range e.Diagnostics {
			writeLine(out, "      ! [%s] %s: %s", d.Level, d.Code, d.Message)
		}
	}
	if res.Degraded {
		writeLine(out, "degraded: one or more entries reported diagnostics")
	}
	if res.Mode == "clean" && res.TrashFirst {
		writeLine(out, "Run with --apply to execute (Trash-first), or add --permanent to free disk space immediately.")
	} else {
		writeLine(out, "Run with --apply to execute this plan.")
	}
}

func writeMutationHuman(out io.Writer, res mutationOutput) {
	writeLine(out, "Executed %s: %d entries, %d audit records, %s reclaimed (deletion mode: %s).",
		res.Mode, len(res.Entries), res.AuditRecords, formatBytes(res.BytesReclaimed), res.DeletionMode)
	for _, e := range res.Entries {
		writeLine(out, "  [%s] %s — %s: %s", e.Risk, e.ID, e.Name, e.Status)
		if e.Reason != "" {
			writeLine(out, "      reason: %s", e.Reason)
		}
		if e.Error != "" {
			writeLine(out, "      error: %s", e.Error)
		}
		for _, r := range e.Results {
			line := fmt.Sprintf("      - %s: %s %s", r.Target, r.Action, r.Status)
			if r.BytesReclaimed > 0 {
				line += fmt.Sprintf(" (%s)", formatBytes(r.BytesReclaimed))
			}
			if r.TrashPath != "" {
				line += " -> " + r.TrashPath
			}
			if r.Error != "" {
				line += ": " + r.Error
			}
			writeLine(out, "%s", line)
		}
		for _, d := range e.Diagnostics {
			writeLine(out, "      ! [%s] %s: %s", d.Level, d.Code, d.Message)
		}
	}
	for _, p := range res.Problems {
		writeLine(out, "  ! problem [%s] %s: %s", p.Stage, p.EntryID, p.Error)
	}
	if res.Degraded {
		writeLine(out, "degraded: one or more entries reported diagnostics; see above")
	}
}
