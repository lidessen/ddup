package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
)

type mutationFlags struct {
	categories []string
	ids        []string
	riskRaw    string
	dryRun     bool
	yes        bool
	permanent  bool
	verbose    bool
}

func newCleanCommand(st *cliState) *cobra.Command {
	var flags mutationFlags
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Clean caches, logs, build artifacts, and developer leftovers",
		Long: `Clean runs Scan → Plan → Execute for cleanup entries.

In an interactive terminal it opens an inline multi-select picker with safe
entries pre-selected (caution entries opt-in) so you can toggle items and
press Enter to clean (or Esc to cancel with zero changes). In non-interactive
environments or with --yes it executes directly under the C2 safety policy.
Pass --dry-run (-n) for a pure zero-mutation preview. Deletions are Trash-first
unless --permanent is set.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runClean(cmd.Context(), st, flags)
		},
	}
	cmd.Flags().StringSliceVar(&flags.categories, "category", nil, "Only clean entries in these categories (repeatable or comma-separated)")
	cmd.Flags().StringSliceVar(&flags.ids, "id", nil, "Only clean these entry IDs (repeatable or comma-separated)")
	cmd.Flags().StringVar(&flags.riskRaw, "risk", "", "Limit cleanup to entries at or below this risk tier (safe|caution|destructive)")
	cmd.Flags().BoolVarP(&flags.dryRun, "dry-run", "n", false, "Preview cleanup candidates without making any changes")
	cmd.Flags().BoolVarP(&flags.yes, "yes", "y", false, "Skip interactive selection and clean matching entries directly")
	cmd.Flags().BoolVar(&flags.permanent, "permanent", false, "Disable Trash-first and remove targets permanently")
	cmd.Flags().BoolVar(&flags.verbose, "verbose", false, "Show every matched item without collapsing long lists")
	return cmd
}

func newUpgradeCommand(st *cliState) *cobra.Command {
	var flags mutationFlags
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Check and upgrade outdated packages, apps, and toolchains",
		Long: `Upgrade runs Scan → Plan → Execute for upgrade entries.

In an interactive terminal it opens an inline multi-select picker so you can
review available versions, toggle individual items, and press Enter to apply
(or Esc to cancel with zero changes). In non-interactive environments or with
--yes it executes available upgrades directly. Pass --dry-run (-n) for a
read-only preview with zero mutation.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runUpgrade(cmd.Context(), st, flags)
		},
	}
	cmd.Flags().StringSliceVar(&flags.categories, "category", nil, "Only check/upgrade entries in these categories (repeatable or comma-separated)")
	cmd.Flags().StringSliceVar(&flags.ids, "id", nil, "Only check/upgrade these entry IDs (repeatable or comma-separated)")
	cmd.Flags().BoolVarP(&flags.dryRun, "dry-run", "n", false, "Preview available upgrades without making any changes")
	cmd.Flags().BoolVarP(&flags.yes, "yes", "y", false, "Skip interactive confirmation and upgrade all available items directly")
	cmd.Flags().BoolVar(&flags.verbose, "verbose", false, "Show every matched item including managed apps without update info")
	return cmd
}

func runUpgrade(ctx context.Context, st *cliState, flags mutationFlags) error {
	cfg, _, err := st.loadConfig()
	if err != nil {
		return err
	}
	entries, err := resolveEntries(cfg)
	if err != nil {
		return err
	}
	if err := validateExplicitIDs(entries, flags.ids, registry.KindUpgrade, nil); err != nil {
		return err
	}

	effective := *cfg
	trashFirst := effective.Safety.TrashFirst

	// Phase 1: strictly read-only scan + preview plan (never creates state.db).
	scanEng, err := st.newEngine(&effective, entries, nil)
	if err != nil {
		return err
	}

	scanProg := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Checking upgrades")
	scanReport, err := scanEng.Scan(ctx, engine.ScanRequest{
		EntryIDs:        flags.ids,
		Kind:            registry.KindUpgrade,
		Categories:      flags.categories,
		IncludeDisabled: len(flags.ids) > 0,
		OnProgress:      scanProg.OnProgress,
	})
	scanProg.Stop()
	if err != nil {
		return err
	}

	previewPlan, err := scanEng.Plan(scanReport, engine.PlanRequest{DryRun: true})
	if err != nil {
		return err
	}
	planOut := toPlanOutput("upgrade", previewPlan, trashFirst)
	pal := st.palette()

	if flags.dryRun {
		if st.jsonOutput {
			return writeJSON(st.out(), planOut)
		}
		writePlanHuman(st.out(), planOut, flags.verbose, pal, "")
		return nil
	}

	// Count auto-upgradeable items vs manual-only items.
	autoItems := 0
	var manualReminders []pickerManualItem
	for _, e := range planOut.Entries {
		if !e.Allowed {
			continue
		}
		for _, it := range e.Items {
			if !it.Selected || it.Blocked {
				continue
			}
			if isDiscoveryOnlyUpgradeItem(it.LatestVersion, it.Metadata) {
				continue
			}
			if hint := upgradeManualHint(it.Metadata); hint != "" {
				dl := ""
				if it.Metadata != nil {
					dl = it.Metadata["download_url"]
				}
				manualReminders = append(manualReminders, pickerManualItem{
					entryName:   e.Name,
					label:       displayItemLabel(it.Title, it.Target, it.Metadata),
					ver:         formatVersionSpan(it.CurrentVersion, it.LatestVersion),
					hint:        hint,
					downloadURL: dl,
				})
				continue
			}
			autoItems++
		}
	}

	// When nothing can be auto-upgraded in human mode, avoid opening state.db
	// or launching an empty picker: print the clean status / manual links directly.
	if !st.jsonOutput && autoItems == 0 {
		writeUpgradeManualOrUpToDate(st.out(), planOut, flags.verbose, pal)
		return nil
	}
	if st.jsonOutput && len(previewPlan.Entries) == 0 {
		empty := mutationOutput{
			Mode:         "upgrade",
			DryRun:       false,
			Applied:      true,
			TrashFirst:   trashFirst,
			DeletionMode: deletionModeFor(trashFirst),
			OS:           previewPlan.OS,
			Summary:      planOut.Summary,
			StartedAt:    st.now()(),
			FinishedAt:   st.now()(),
			Entries:      make([]mutationEntryOutput, 0),
			Problems:     make([]problemOutput, 0),
			Diagnostics:  planOut.Diagnostics,
			Degraded:     planOut.Degraded,
		}
		return writeJSON(st.out(), empty)
	}

	// Interactive TTY selection unless --yes or --json is set.
	var selectedEntryIDs []string
	var selectedItemIDs map[string][]string
	usedInteractive := false
	if st.isTTY() && !flags.yes && !st.jsonOutput {
		usedInteractive = true
		selector := st.opts.UpgradeSelector
		if selector == nil {
			selector = func(ctx context.Context, p planOutput, verbose bool, pal cliPalette) (upgradeSelection, error) {
				return runInlineUpgradePicker(ctx, st.in(), st.out(), p, verbose, pal)
			}
		}
		sel, selErr := selector(ctx, planOut, flags.verbose, pal)
		if selErr != nil {
			return selErr
		}
		if !sel.Confirmed || len(sel.EntryIDs) == 0 {
			writeLine(st.out(), "%s", pal.Muted("Upgrade cancelled — no changes were made."))
			return nil
		}
		selectedEntryIDs = sel.EntryIDs
		selectedItemIDs = sel.ItemIDs
	}

	// Phase 2: acquire state store + process lock and execute selected upgrades.
	stHandle, _, err := st.openStore()
	if err != nil {
		return err
	}
	defer stHandle.Close()

	execEng, err := st.newEngine(&effective, entries, stHandle)
	if err != nil {
		return err
	}
	execPlan, err := execEng.Plan(scanReport, engine.PlanRequest{
		EntryIDs:           selectedEntryIDs,
		ItemIDs:            selectedItemIDs,
		DryRun:             false,
		ConfirmCaution:     true,
		ConfirmDestructive: true,
	})
	if err != nil {
		return err
	}

	execProg := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Upgrading")
	report, execErr := execEng.Execute(ctx, execPlan, engine.ExecuteRequest{
		DryRun:             false,
		ConfirmCaution:     true,
		ConfirmDestructive: true,
		OnProgress:         execProg.OnProgress,
	})
	execProg.Stop()
	if report == nil {
		return execErr
	}
	out := toMutationOutput("upgrade", execPlan, report, trashFirst)
	if st.jsonOutput {
		if err := writeJSON(st.out(), out); err != nil {
			return err
		}
	} else {
		writeMutationHuman(st.out(), out, flags.verbose, pal, "")
		if usedInteractive && len(manualReminders) > 0 {
			writeLine(st.out(), "")
			writeLine(st.out(), "%s", pal.Muted("Manual updates (not auto-installed):"))
			for _, man := range manualReminders {
				line := "  " + pal.Muted("·") + " " + man.label
				if man.ver != "" {
					line += "  " + pal.Muted(man.ver)
				}
				if man.hint != "" {
					line += "  " + pal.Warn("["+man.hint+"]")
				}
				writeLine(st.out(), "%s", line)
				if man.downloadURL != "" {
					writeLine(st.out(), "    %s %s", pal.Muted("↳"), pal.Accent(man.downloadURL))
				}
			}
		}
	}
	if execErr != nil {
		return reportErr(execErr)
	}
	return nil
}

// writeUpgradeManualOrUpToDate renders a clean non-dry-run summary when no
// auto-upgradeable items exist (either everything is up to date, or only
// manual-install updates such as Sparkle apps are available).
func writeUpgradeManualOrUpToDate(out io.Writer, res planOutput, verbose bool, pal cliPalette) {
	sorted := make([]planEntryOutput, len(res.Entries))
	copy(sorted, res.Entries)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	writeUpgradePlanBody(out, res, sorted, verbose, pal, false)
}

func runClean(ctx context.Context, st *cliState, flags mutationFlags) error {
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
	if err := validateExplicitIDs(entries, flags.ids, registry.KindCleanup, riskMax); err != nil {
		return err
	}

	// Work on a copy: --permanent disables Trash-first for this run only.
	effective := *cfg
	if flags.permanent {
		effective.Safety.TrashFirst = false
	}
	trashFirst := effective.Safety.TrashFirst

	// Phase 1: strictly read-only scan + preview plan (never creates state.db).
	scanEng, err := st.newEngine(&effective, entries, nil)
	if err != nil {
		return err
	}

	scanProg := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Scanning cleanup")
	scanReport, err := scanEng.Scan(ctx, engine.ScanRequest{
		EntryIDs:        flags.ids,
		Kind:            registry.KindCleanup,
		Categories:      flags.categories,
		IncludeDisabled: len(flags.ids) > 0,
		OnProgress:      scanProg.OnProgress,
	})
	scanProg.Stop()
	if err != nil {
		return err
	}
	if riskMax != nil {
		scanReport = filterScanByRisk(scanReport, *riskMax)
	}

	previewPlan, err := scanEng.Plan(scanReport, engine.PlanRequest{DryRun: true})
	if err != nil {
		return err
	}
	planOut := toPlanOutput("clean", previewPlan, trashFirst)
	pal := st.palette()
	home := st.displayHome()

	if flags.dryRun {
		if st.jsonOutput {
			return writeJSON(st.out(), planOut)
		}
		writePlanHuman(st.out(), planOut, flags.verbose, pal, home)
		return nil
	}

	if !st.jsonOutput && len(planOut.Entries) == 0 {
		writeLine(st.out(), "%s", pal.Ok("Nothing to clean — no matching items found."))
		if planOut.Degraded {
			writeLine(st.out(), "%s", pal.Warn("degraded: one or more entries reported diagnostics"))
		}
		return nil
	}

	// Interactive TTY multi-select unless --yes or --json is set.
	var selectedEntryIDs []string
	if st.isTTY() && !flags.yes && !st.jsonOutput {
		pickerModel := newCleanPickerModel(planOut, len(flags.ids) > 0, pal, home)
		if pickerModel.pickableCount() == 0 {
			writePlanHuman(st.out(), planOut, flags.verbose, pal, home)
			return nil
		}
		selector := st.opts.CleanSelector
		if selector == nil {
			selector = func(ctx context.Context, p planOutput, explicit bool, pal cliPalette, home string) (cleanSelection, error) {
				return runInlineCleanPicker(ctx, st.in(), st.out(), p, explicit, pal, home)
			}
		}
		sel, selErr := selector(ctx, planOut, len(flags.ids) > 0, pal, home)
		if selErr != nil {
			return selErr
		}
		if !sel.Confirmed || len(sel.EntryIDs) == 0 {
			writeLine(st.out(), "%s", pal.Muted("Cleanup cancelled — no changes were made."))
			return nil
		}
		selectedEntryIDs = sel.EntryIDs
	}

	// Phase 2: open state store, acquire flock, and execute.
	stHandle, _, err := st.openStore()
	if err != nil {
		return err
	}
	defer stHandle.Close()

	execEng, err := st.newEngine(&effective, entries, stHandle)
	if err != nil {
		return err
	}
	execPlan, err := execEng.Plan(scanReport, engine.PlanRequest{
		EntryIDs:           selectedEntryIDs,
		DryRun:             false,
		ConfirmCaution:     true,
		ConfirmDestructive: true,
	})
	if err != nil {
		return err
	}

	execProg := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Cleaning")
	report, execErr := execEng.Execute(ctx, execPlan, engine.ExecuteRequest{
		DryRun:             false,
		ConfirmCaution:     true,
		ConfirmDestructive: true,
		OnProgress:         execProg.OnProgress,
	})
	execProg.Stop()
	if report == nil {
		return execErr
	}
	out := toMutationOutput("clean", execPlan, report, trashFirst)
	if st.jsonOutput {
		if err := writeJSON(st.out(), out); err != nil {
			return err
		}
	} else {
		writeMutationHuman(st.out(), out, flags.verbose, pal, home)
	}
	if execErr != nil {
		return reportErr(execErr)
	}
	return nil
}

// displayItemLabel returns a concise human-friendly label for a plan or result
// item, preferring the clean app title over a full /Applications/*.app path.
func displayItemLabel(title, target string, md map[string]string) string {
	if title != "" && title != target {
		if strings.HasSuffix(strings.ToLower(target), ".app") {
			return title
		}
		if md != nil {
			switch md["source"] {
			case "sparkle", "mas", "brew_cask":
				return title
			}
		}
	}
	if target != "" {
		return target
	}
	return title
}

// upgradeManualHint describes why an upgrade item will not be auto-installed
// (e.g. Sparkle app updates, Mac App Store apps, or Homebrew Cask discovery).
func upgradeManualHint(md map[string]string) string {
	if md == nil {
		return ""
	}
	switch md["source"] {
	case "sparkle":
		return "manual update"
	case "mas":
		return "Mac App Store · manual"
	case "brew_cask":
		if cask := md["brew_cask"]; cask != "" {
			return "Homebrew Cask (" + cask + ") · manual"
		}
		return "Homebrew Cask · manual"
	default:
		return ""
	}
}

func isManualUpgradeItem(md map[string]string) bool {
	return upgradeManualHint(md) != ""
}

// isDiscoveryOnlyUpgradeItem reports whether an upgrade item is an inventory
// record (e.g. a Mac App Store or Homebrew Cask app discovered in /Applications)
// that has no known newer version available.
func isDiscoveryOnlyUpgradeItem(latestVersion string, md map[string]string) bool {
	if strings.TrimSpace(latestVersion) != "" || md == nil {
		return false
	}
	switch md["source"] {
	case "mas", "brew_cask":
		return true
	default:
		return false
	}
}

func writePlanHuman(out io.Writer, res planOutput, verbose bool, pal cliPalette, home string) {
	isUpgrade := res.Mode == "upgrade"

	writeLine(out, "%s", pal.Title(fmt.Sprintf("Dry run preview (%s)", res.Mode))+pal.Muted(" — no changes have been made."))
	if len(res.Entries) == 0 {
		if isUpgrade {
			writeLine(out, "%s", pal.Ok("Everything is up to date — no upgrades available."))
		} else {
			writeLine(out, "%s", pal.Ok("Nothing to clean — no matching items found."))
		}
		if res.Degraded {
			writeLine(out, "%s", pal.Warn("degraded: one or more entries reported diagnostics"))
		}
		return
	}

	sorted := make([]planEntryOutput, len(res.Entries))
	copy(sorted, res.Entries)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].EstimatedBytes != sorted[j].EstimatedBytes {
			return sorted[i].EstimatedBytes > sorted[j].EstimatedBytes
		}
		return sorted[i].ID < sorted[j].ID
	})

	if isUpgrade {
		writeUpgradePlanBody(out, res, sorted, verbose, pal, true)
		return
	}

	// Clean preview summary with risk breakdown.
	safeEntries, cautionEntries, destEntries := 0, 0, 0
	var safeBytes int64
	for _, e := range sorted {
		if !e.Allowed {
			continue
		}
		switch e.Risk {
		case "safe":
			safeEntries++
			safeBytes += e.EstimatedBytes
		case "caution":
			cautionEntries++
		case "destructive":
			destEntries++
		}
	}
	var riskBreakdown []string
	if safeEntries > 0 {
		riskBreakdown = append(riskBreakdown, fmt.Sprintf("%d safe", safeEntries))
	}
	if cautionEntries > 0 {
		riskBreakdown = append(riskBreakdown, fmt.Sprintf("%d caution", cautionEntries))
	}
	if destEntries > 0 {
		riskBreakdown = append(riskBreakdown, fmt.Sprintf("%d destructive", destEntries))
	}
	var summaryParts []string
	summaryParts = append(summaryParts, "deletion mode: "+res.DeletionMode)
	if len(riskBreakdown) > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf("entries: %d (%s)", res.Summary.ExecutableEntries, strings.Join(riskBreakdown, ", ")))
	} else {
		summaryParts = append(summaryParts, fmt.Sprintf("entries: %d executable", res.Summary.ExecutableEntries))
	}
	if res.Summary.BlockedEntries > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf("blocked: %d", res.Summary.BlockedEntries))
	}
	summaryParts = append(summaryParts, "estimated: "+formatBytes(res.Summary.EstimatedBytes))
	writeLine(out, "%s", pal.Muted(strings.Join(summaryParts, " · ")))

	riskW := 9 // len("[caution]")
	for _, e := range sorted {
		if w := len(e.Risk) + 2; w > riskW {
			riskW = w
		}
	}
	for _, e := range sorted {
		writeCleanPlanEntry(out, e, riskW, verbose, pal, home)
	}

	if res.Degraded {
		writeLine(out, "%s", pal.Warn("degraded: one or more entries reported diagnostics"))
	}
	switch {
	case res.Summary.ExecutableEntries == 0:
		writeLine(out, "%s", pal.Muted("No executable entries in this plan."))
	case res.TrashFirst && safeEntries > 0 && (cautionEntries > 0 || destEntries > 0):
		writeLine(out, "%s", pal.Muted(fmt.Sprintf(
			"Run `ddup clean` to select & execute (Trash-first), `ddup clean --risk safe` for safe-only (%s), or add --permanent to free disk space immediately.",
			formatBytes(safeBytes))))
	case res.TrashFirst:
		writeLine(out, "%s", pal.Muted("Run `ddup clean` to select & execute (Trash-first), or add --permanent to free disk space immediately."))
	default:
		writeLine(out, "%s", pal.Muted("Run `ddup clean` to execute this plan."))
	}
}

func writeUpgradePlanBody(out io.Writer, res planOutput, sorted []planEntryOutput, verbose bool, pal cliPalette, isDryRun bool) {
	// Filter out discovery-only MAS/Cask items without update info unless --verbose.
	type visibleEntry struct {
		entry planEntryOutput
		items []planItemOutput
	}
	visible := make([]visibleEntry, 0, len(sorted))
	hiddenDiscovery := 0
	autoItems, manualItems, blockedItems := 0, 0, 0

	for _, e := range sorted {
		var kept []planItemOutput
		for _, it := range e.Items {
			if !verbose && isDiscoveryOnlyUpgradeItem(it.LatestVersion, it.Metadata) {
				hiddenDiscovery++
				continue
			}
			kept = append(kept, it)
			if !it.Selected {
				continue
			}
			if it.Blocked {
				blockedItems++
			} else if isManualUpgradeItem(it.Metadata) {
				manualItems++
			} else {
				autoItems++
			}
		}
		if len(kept) == 0 && len(e.Diagnostics) == 0 {
			continue
		}
		visible = append(visible, visibleEntry{entry: e, items: kept})
	}

	if len(visible) == 0 {
		writeLine(out, "%s", pal.Ok("Everything is up to date — no upgrades available."))
		if hiddenDiscovery > 0 {
			writeLine(out, "%s", pal.Muted(fmt.Sprintf("hidden: %d managed app(s) without update info (pass --verbose to list)", hiddenDiscovery)))
		}
		if res.Degraded {
			writeLine(out, "%s", pal.Warn("degraded: one or more entries reported diagnostics"))
		}
		return
	}

	if !isDryRun {
		writeLine(out, "%s", pal.Title("Upgrades")+pal.Muted(" — manual installation required for remaining updates."))
	}

	var parts []string
	parts = append(parts, fmt.Sprintf("entries: %d", len(visible)))
	totalShown := autoItems + manualItems
	if manualItems > 0 {
		parts = append(parts, fmt.Sprintf("items: %d (%d auto, %d manual)", totalShown, autoItems, manualItems))
	} else {
		parts = append(parts, fmt.Sprintf("items: %d", totalShown))
	}
	if blockedItems > 0 {
		parts = append(parts, fmt.Sprintf("blocked: %d", blockedItems))
	}
	if res.Summary.EstimatedBytes > 0 {
		parts = append(parts, fmt.Sprintf("estimated: %s", formatBytes(res.Summary.EstimatedBytes)))
	}
	writeLine(out, "%s", pal.Muted(strings.Join(parts, " · ")))

	for _, ve := range visible {
		e := ve.entry
		writeUpgradePlanEntryHeader(out, e, len(ve.items), pal)
		limit := len(ve.items)
		if !verbose && limit > maxCompactItems {
			limit = maxCompactItems
		}
		for _, it := range ve.items[:limit] {
			writePlanItemLine(out, it, true, pal, "", "      ")
		}
		if limit < len(ve.items) {
			writeLine(out, "      %s", pal.Muted(fmt.Sprintf("... and %d more items (pass --verbose to list all)", len(ve.items)-limit)))
		}
		for _, d := range e.Diagnostics {
			writeLine(out, "      %s %s %s: %s", pal.Warn("!"), pal.DiagLevel(d.Level), d.Code, d.Message)
		}
	}

	if hiddenDiscovery > 0 {
		writeLine(out, "%s", pal.Muted(fmt.Sprintf("hidden: %d managed app(s) without update info (pass --verbose to list)", hiddenDiscovery)))
	}
	if res.Degraded {
		writeLine(out, "%s", pal.Warn("degraded: one or more entries reported diagnostics"))
	}
	switch {
	case autoItems == 0 && manualItems > 0:
		writeLine(out, "%s", pal.Muted("All listed updates require manual installation."))
	case res.Summary.ExecutableEntries == 0:
		writeLine(out, "%s", pal.Muted("No executable entries in this plan."))
	case isDryRun:
		writeLine(out, "%s", pal.Muted("Run `ddup upgrade` to apply these updates."))
	}
}

func writeUpgradePlanEntryHeader(out io.Writer, e planEntryOutput, itemCount int, pal cliPalette) {
	var meta []string
	if e.Category != "" {
		meta = append(meta, e.Category)
	}
	if e.EstimatedBytes > 0 {
		meta = append(meta, formatBytes(e.EstimatedBytes))
	}
	if itemCount == 1 {
		meta = append(meta, "1 item")
	} else {
		meta = append(meta, fmt.Sprintf("%d items", itemCount))
	}
	line := fmt.Sprintf("  %s %s %s %s",
		pal.RiskBadge(e.Risk),
		pal.Bold(e.ID),
		pal.Muted("—"),
		e.Name,
	)
	if len(meta) > 0 {
		line += " " + pal.Muted("("+strings.Join(meta, " · ")+")")
	}
	if !e.Allowed {
		line += " " + pal.Danger("— blocked: "+e.BlockedReason)
	}
	writeLine(out, "%s", line)
}

func writeCleanPlanEntry(out io.Writer, e planEntryOutput, riskW int, verbose bool, pal cliPalette, home string) {
	var meta []string
	if e.Category != "" {
		meta = append(meta, e.Category)
	}
	if e.DeletionMode == "permanent" {
		meta = append(meta, "permanent")
	}
	if len(e.Items) > 1 {
		meta = append(meta, fmt.Sprintf("%d items", len(e.Items)))
	}

	sizeStr := pal.Bold(fmt.Sprintf("%9s", formatBytes(e.EstimatedBytes)))
	line := fmt.Sprintf("  %s  %s  %s %s %s",
		pal.RiskBadgePadded(e.Risk, riskW),
		sizeStr,
		pal.Bold(e.ID),
		pal.Muted("—"),
		e.Name,
	)
	if len(meta) > 0 {
		line += " " + pal.Muted("("+strings.Join(meta, " · ")+")")
	}
	if !e.Allowed {
		line += " " + pal.Danger("— blocked: "+e.BlockedReason)
	}
	writeLine(out, "%s", line)

	indent := strings.Repeat(" ", 2+riskW+2+9+2)
	// Single-item clean entries show their path cleanly right beneath the title
	// without repeating the exact same size badge.
	if len(e.Items) == 1 && e.Items[0].Selected && !e.Items[0].Blocked {
		p := shortenHome(displayItemLabel(e.Items[0].Title, e.Items[0].Target, e.Items[0].Metadata), home)
		writeLine(out, "%s%s", indent, pal.Muted(p))
	} else {
		limit := len(e.Items)
		if !verbose && limit > maxCompactItems {
			limit = maxCompactItems
		}
		for _, it := range e.Items[:limit] {
			writePlanItemLine(out, it, false, pal, home, indent)
		}
		if limit < len(e.Items) {
			writeLine(out, "%s%s", indent, pal.Muted(fmt.Sprintf("... and %d more items (pass --verbose to list all)", len(e.Items)-limit)))
		}
	}
	for _, d := range e.Diagnostics {
		writeLine(out, "%s%s %s %s: %s", indent, pal.Warn("!"), pal.DiagLevel(d.Level), d.Code, d.Message)
	}
}

func writePlanItemLine(out io.Writer, it planItemOutput, isUpgrade bool, pal cliPalette, home, indent string) {
	label := displayItemLabel(it.Title, it.Target, it.Metadata)
	if !isUpgrade {
		label = shortenHome(label, home)
	}
	ver := pal.VersionSpan(it.CurrentVersion, it.LatestVersion)

	var b strings.Builder
	b.WriteString(indent)
	b.WriteString(pal.Muted("·"))
	b.WriteByte(' ')
	b.WriteString(label)
	if ver != "" {
		b.WriteString("  ")
		b.WriteString(ver)
	}
	if !isUpgrade || it.Bytes > 0 {
		b.WriteString(" ")
		b.WriteString(pal.Muted("[" + formatBytes(it.Bytes) + "]"))
	}

	switch {
	case !it.Selected:
		b.WriteString(" ")
		b.WriteString(pal.Muted("— not selected"))
	case it.Blocked:
		b.WriteString(" ")
		b.WriteString(pal.Danger("— blocked: " + it.BlockReason))
	case isUpgrade:
		if hint := upgradeManualHint(it.Metadata); hint != "" {
			b.WriteString("  ")
			b.WriteString(pal.Warn("[" + hint + "]"))
		} else if it.CurrentVersion != "" && it.LatestVersion == "" {
			b.WriteString("  ")
			b.WriteString(pal.Muted("(checks for update)"))
		}
	}
	writeLine(out, "%s", b.String())

	if isUpgrade && it.Metadata != nil {
		if dl := it.Metadata["download_url"]; dl != "" {
			writeLine(out, "        %s %s", pal.Muted("↳"), pal.Accent(dl))
		}
	}
}

func writeMutationHuman(out io.Writer, res mutationOutput, verbose bool, pal cliPalette, home string) {
	isUpgrade := res.Mode == "upgrade"
	dur := ""
	if !res.StartedAt.IsZero() && !res.FinishedAt.IsZero() && res.FinishedAt.After(res.StartedAt) {
		if d := formatShortDuration(res.FinishedAt.Sub(res.StartedAt)); d != "" {
			dur = " in " + d
		}
	}

	hiddenDiscovery := 0
	isHiddenDiscoveryResult := func(r executionItemOutput) bool {
		return isUpgrade && !verbose && r.Status == primitives.StatusSkipped && isDiscoveryOnlyUpgradeItem(r.LatestVersion, r.metadata)
	}

	if isUpgrade {
		okN, skipN, failN, blockN := 0, 0, 0, 0
		shownEntries := 0
		for _, e := range res.Entries {
			entryHasVisible := len(e.Results) == 0 || e.Error != "" || e.Reason != ""
			for _, r := range e.Results {
				if isHiddenDiscoveryResult(r) {
					hiddenDiscovery++
					continue
				}
				entryHasVisible = true
				switch r.Status {
				case primitives.StatusOK:
					okN++
				case primitives.StatusSkipped:
					skipN++
				case primitives.StatusFailed:
					failN++
				case primitives.StatusBlocked:
					blockN++
				}
			}
			if entryHasVisible {
				shownEntries++
			}
		}
		var counts []string
		counts = append(counts, fmt.Sprintf("%d updated", okN))
		if skipN > 0 {
			counts = append(counts, fmt.Sprintf("%d skipped", skipN))
		}
		if blockN > 0 {
			counts = append(counts, fmt.Sprintf("%d blocked", blockN))
		}
		if failN > 0 {
			counts = append(counts, fmt.Sprintf("%d failed", failN))
		}
		header := fmt.Sprintf("Executed %s: %d entries (%s) · %d audit records%s.",
			res.Mode, shownEntries, strings.Join(counts, ", "), res.AuditRecords, dur)
		if failN > 0 {
			writeLine(out, "%s", pal.Warn(header))
		} else {
			writeLine(out, "%s", pal.Ok(header))
		}
	} else {
		header := fmt.Sprintf("Executed %s: %d entries, %d audit records, %s reclaimed (deletion mode: %s)%s.",
			res.Mode, len(res.Entries), res.AuditRecords, formatBytes(res.BytesReclaimed), res.DeletionMode, dur)
		writeLine(out, "%s", pal.Ok(header))
	}

	for _, e := range res.Entries {
		visibleResults := make([]executionItemOutput, 0, len(e.Results))
		suppressedTargets := make(map[string]bool)
		for _, r := range e.Results {
			if isHiddenDiscoveryResult(r) {
				suppressedTargets[r.Target] = true
				continue
			}
			visibleResults = append(visibleResults, r)
		}
		visibleDiags := make([]diagnosticOutput, 0, len(e.Diagnostics))
		for _, d := range e.Diagnostics {
			if isUpgrade && d.Code == primitives.CodeManualInstall && suppressedTargets[d.Target] {
				continue
			}
			visibleDiags = append(visibleDiags, d)
		}
		if isUpgrade && len(e.Results) > 0 && len(visibleResults) == 0 && len(visibleDiags) == 0 && e.Error == "" && e.Reason == "" {
			continue
		}

		allManualSkip := isUpgrade && e.Status == engine.ExecStatusExecuted && len(visibleResults) > 0
		anyFail := e.Status == engine.ExecStatusFailed || e.Status == engine.ExecStatusAborted
		for _, r := range visibleResults {
			if r.Status != primitives.StatusSkipped {
				allManualSkip = false
			}
			if r.Status == primitives.StatusFailed {
				anyFail = true
			}
		}

		icon := pal.Ok("✓")
		statusLabel := pal.Muted(e.Status)
		switch {
		case anyFail:
			icon = pal.Danger("✗")
			statusLabel = pal.Danger(e.Status)
		case e.Status == engine.ExecStatusBlocked:
			icon = pal.Danger("⊘")
			statusLabel = pal.Danger(e.Status)
		case e.Status == engine.ExecStatusSkipped || allManualSkip:
			icon = pal.Warn("–")
			if allManualSkip {
				statusLabel = pal.Warn("manual/skipped")
			} else {
				statusLabel = pal.Muted(e.Status)
			}
		}

		entryLine := fmt.Sprintf("  %s %s %s %s %s: %s",
			icon, pal.RiskBadge(e.Risk), pal.Bold(e.ID), pal.Muted("—"), e.Name, statusLabel)
		if !isUpgrade && e.BytesReclaimed > 0 {
			entryLine += " " + pal.Muted("("+formatBytes(e.BytesReclaimed)+")")
		}
		writeLine(out, "%s", entryLine)

		if e.Reason != "" {
			writeLine(out, "      %s", pal.Muted("reason: "+e.Reason))
		}
		if e.Error != "" {
			writeLine(out, "      %s", pal.Danger("error: "+e.Error))
		}

		renderedManualTargets := make(map[string]bool)
		for _, r := range visibleResults {
			writeMutationItemLine(out, r, isUpgrade, pal, home, renderedManualTargets)
		}
		for _, d := range visibleDiags {
			if isUpgrade && d.Code == primitives.CodeManualInstall && renderedManualTargets[d.Target] {
				continue
			}
			writeLine(out, "      %s %s %s: %s", pal.Warn("!"), pal.DiagLevel(d.Level), d.Code, d.Message)
		}
	}
	for _, p := range res.Problems {
		writeLine(out, "  %s", pal.Danger(fmt.Sprintf("! problem [%s] %s: %s", p.Stage, p.EntryID, p.Error)))
	}
	if hiddenDiscovery > 0 {
		writeLine(out, "%s", pal.Muted(fmt.Sprintf("hidden: %d managed app(s) without update info (pass --verbose to list)", hiddenDiscovery)))
	}
	if res.Degraded {
		writeLine(out, "%s", pal.Warn("degraded: one or more entries reported diagnostics; see above"))
	}
}

func writeMutationItemLine(out io.Writer, r executionItemOutput, isUpgrade bool, pal cliPalette, home string, renderedManual map[string]bool) {
	label := displayItemLabel(r.Title, r.Target, r.metadata)
	if !isUpgrade {
		label = shortenHome(label, home)
	}

	icon := pal.Ok("✓")
	switch r.Status {
	case primitives.StatusFailed:
		icon = pal.Danger("✗")
	case primitives.StatusBlocked:
		icon = pal.Danger("⊘")
	case primitives.StatusSkipped:
		icon = pal.Warn("–")
	}

	if isUpgrade {
		ver := pal.VersionSpan(r.CurrentVersion, r.LatestVersion)
		var b strings.Builder
		b.WriteString("      ")
		b.WriteString(icon)
		b.WriteByte(' ')
		b.WriteString(label)
		if ver != "" {
			b.WriteString("  ")
			b.WriteString(ver)
		}
		switch r.Status {
		case primitives.StatusOK:
			if ver == "" {
				b.WriteString("  ")
				b.WriteString(pal.Ok("updated"))
			}
		case primitives.StatusSkipped:
			if hint := upgradeManualHint(r.metadata); hint != "" {
				b.WriteString("  ")
				b.WriteString(pal.Warn("(" + hint + ")"))
				renderedManual[r.Target] = true
			} else {
				b.WriteString("  ")
				b.WriteString(pal.Muted("skipped"))
			}
		case primitives.StatusBlocked:
			b.WriteString("  ")
			b.WriteString(pal.Danger("blocked"))
		case primitives.StatusFailed:
			b.WriteString("  ")
			b.WriteString(pal.Danger("failed"))
		default:
			b.WriteString("  ")
			b.WriteString(pal.Muted(r.Status))
		}
		if r.Error != "" {
			b.WriteString(": ")
			b.WriteString(pal.Danger(r.Error))
		}
		writeLine(out, "%s", b.String())
		if r.Status == primitives.StatusSkipped && r.metadata != nil {
			if dl := r.metadata["download_url"]; dl != "" {
				writeLine(out, "        %s %s", pal.Muted("↳"), pal.Accent(dl))
			}
		}
		return
	}

	line := fmt.Sprintf("      %s %s: %s %s", icon, label, r.Action, r.Status)
	if r.BytesReclaimed > 0 {
		line += " " + pal.Muted("("+formatBytes(r.BytesReclaimed)+")")
	}
	if r.TrashPath != "" {
		line += " " + pal.Muted("→ "+shortenHome(r.TrashPath, home))
	}
	if r.Error != "" {
		line += ": " + pal.Danger(r.Error)
	}
	writeLine(out, "%s", line)
}
