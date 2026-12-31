package cli

import (
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

func newScanCommand(st *cliState) *cobra.Command {
	var cleanup, upgrade, showAll, verbose bool
	var categories, ids []string

	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Strictly read-only scan of cleanup and upgrade candidates",
		Long: `Scan runs the registry's read-only discovery and never mutates files, Git,
or external state. Degraded capabilities and missing Full Disk Access
permissions are surfaced as explicit diagnostics.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cleanup && upgrade {
				return fmt.Errorf("cli: --cleanup and --upgrade are mutually exclusive")
			}
			var kind registry.Kind
			switch {
			case cleanup:
				kind = registry.KindCleanup
			case upgrade:
				kind = registry.KindUpgrade
			}

			cfg, _, err := st.loadConfig()
			if err != nil {
				return err
			}
			entries, err := resolveEntries(cfg)
			if err != nil {
				return err
			}
			if err := validateExplicitIDs(entries, ids, kind, nil); err != nil {
				return err
			}
			eng, err := st.newEngine(cfg, entries, nil)
			if err != nil {
				return err
			}
			scanLabel := "Scanning entries"
			switch kind {
			case registry.KindCleanup:
				scanLabel = "Scanning cleanup"
			case registry.KindUpgrade:
				scanLabel = "Checking upgrades"
			}
			prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), scanLabel)
			report, scanErr := eng.Scan(cmd.Context(), engine.ScanRequest{
				EntryIDs:        ids,
				Kind:            kind,
				Categories:      categories,
				IncludeDisabled: len(ids) > 0,
				OnProgress:      prog.OnProgress,
			})
			prog.Stop()
			if report == nil {
				return scanErr
			}
			out := toScanOutput(report)
			if st.jsonOutput {
				if err := writeJSON(st.out(), out); err != nil {
					return err
				}
			} else {
				writeScanHuman(st.out(), out, showAll || len(ids) > 0, verbose, st.palette(), st.displayHome())
			}
			if scanErr != nil {
				return reportErr(scanErr)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&cleanup, "cleanup", false, "Only scan cleanup entries")
	cmd.Flags().BoolVar(&upgrade, "upgrade", false, "Only scan upgrade entries")
	cmd.Flags().StringSliceVar(&categories, "category", nil, "Only scan entries in these categories (repeatable or comma-separated)")
	cmd.Flags().StringSliceVar(&ids, "id", nil, "Only scan these entry IDs (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&showAll, "all", false, "Include skipped and empty entries in human output")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "Show every matched file/item without collapsing long lists")
	return cmd
}

// validateExplicitIDs checks --id selectors against the resolved registry so
// mistakes fail with a clear message instead of silently scanning nothing.
func validateExplicitIDs(entries []registry.Entry, ids []string, kind registry.Kind, riskMax *safety.Risk) error {
	if len(ids) == 0 {
		return nil
	}
	index := make(map[string]registry.Entry, len(entries))
	for _, e := range entries {
		index[e.ID] = e
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%w: duplicate entry id %q", engine.ErrInvalidFilter, id)
		}
		seen[id] = struct{}{}
		entry, ok := index[id]
		if !ok {
			return fmt.Errorf("%w: %q", engine.ErrUnknownEntry, id)
		}
		if kind != "" && entry.Kind != kind {
			return fmt.Errorf("cli: entry %q has kind %q; this command only handles %q entries", id, entry.Kind, kind)
		}
		if riskMax != nil && entry.Risk.Severity() > riskMax.Severity() {
			return fmt.Errorf("cli: entry %q has risk %q which exceeds --risk %s", id, entry.Risk, *riskMax)
		}
	}
	return nil
}

func parseRiskMax(raw string) (*safety.Risk, error) {
	if raw == "" {
		return nil, nil
	}
	risk, err := safety.ParseRisk(raw)
	if err != nil {
		return nil, fmt.Errorf("cli: --risk must be safe, caution, or destructive: %w", err)
	}
	return &risk, nil
}

// filterScanByRisk drops entries above the --risk ceiling and recomputes the
// scan totals so Plan only sees entries the ceiling permits.
func filterScanByRisk(report *engine.ScanReport, max safety.Risk) *engine.ScanReport {
	if report == nil || max == "" {
		return report
	}
	out := &engine.ScanReport{
		OS:         report.OS,
		StartedAt:  report.StartedAt,
		FinishedAt: report.FinishedAt,
		Entries:    make([]engine.EntryScan, 0, len(report.Entries)),
	}
	for _, es := range report.Entries {
		if es.Entry.Risk.Severity() > max.Severity() {
			continue
		}
		out.Entries = append(out.Entries, es)
		if es.Status == engine.ScanStatusScanned && es.Result != nil {
			out.TotalItems += len(es.Result.Items)
			out.TotalBytes += es.Result.TotalBytes
		}
	}
	return out
}

const maxCompactItems = 5

func writeScanHuman(out io.Writer, res scanOutput, showAll, verbose bool, pal cliPalette, home string) {
	dur := ""
	if !res.StartedAt.IsZero() && !res.FinishedAt.IsZero() && res.FinishedAt.After(res.StartedAt) {
		if d := formatShortDuration(res.FinishedAt.Sub(res.StartedAt)); d != "" {
			dur = " · " + d
		}
	}
	header := fmt.Sprintf("scan (%s): %d entries, %d items, %s%s",
		res.OS, res.TotalEntries, res.TotalItems, formatBytes(res.TotalBytes), dur)
	writeLine(out, "%s", pal.Title(header))
	sorted := make([]scanEntryOutput, len(res.Entries))
	copy(sorted, res.Entries)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind // cleanup before upgrade
		}
		iScanned := sorted[i].Status == engine.ScanStatusScanned
		jScanned := sorted[j].Status == engine.ScanStatusScanned
		if iScanned != jScanned {
			return iScanned
		}
		if sorted[i].TotalBytes != sorted[j].TotalBytes {
			return sorted[i].TotalBytes > sorted[j].TotalBytes
		}
		return sorted[i].ID < sorted[j].ID
	})
	hasCleanup, hasUpgrade := false, false
	for _, e := range sorted {
		if e.Status == engine.ScanStatusScanned && (len(e.Items) > 0 || showAll || len(e.Diagnostics) > 0) {
			if e.Kind == string(registry.KindUpgrade) {
				hasUpgrade = true
			} else {
				hasCleanup = true
			}
		}
	}
	showKindSections := hasCleanup && hasUpgrade
	lastKind := ""
	hiddenSkipped := 0
	hiddenEmpty := 0
	for _, e := range sorted {
		isUpgrade := e.Kind == string(registry.KindUpgrade)
		switch e.Status {
		case engine.ScanStatusScanned:
			if !showAll && len(e.Items) == 0 && len(e.Diagnostics) == 0 {
				hiddenEmpty++
				continue
			}
			if showKindSections && e.Kind != lastKind {
				lastKind = e.Kind
				if isUpgrade {
					writeLine(out, "%s", pal.Heading("Upgrades:"))
				} else {
					writeLine(out, "%s", pal.Heading("Cleanup:"))
				}
			}
			meta := fmt.Sprintf("%s/%s", e.Kind, e.Category)
			if e.RequiresFDA {
				meta += ", requires FDA"
			}
			counts := fmt.Sprintf("%d items", len(e.Items))
			if len(e.Items) == 1 {
				counts = "1 item"
			}
			if !isUpgrade || e.TotalBytes > 0 {
				counts += ", " + formatBytes(e.TotalBytes)
			}
			writeLine(out, "  %s %s %s %s %s %s",
				pal.RiskBadge(e.Risk), pal.Bold(e.ID), pal.Muted("—"), e.Name,
				pal.Muted("("+meta+")"), pal.Muted(counts))
			limit := len(e.Items)
			if !verbose && limit > maxCompactItems {
				limit = maxCompactItems
			}
			for _, it := range e.Items[:limit] {
				label := displayItemLabel(it.Title, it.Target, it.Metadata)
				if !isUpgrade {
					label = shortenHome(label, home)
				}
				ver := pal.VersionSpan(it.CurrentVersion, it.LatestVersion)
				line := "      " + pal.Muted("·") + " " + label
				if ver != "" {
					line += "  " + ver
				}
				if !isUpgrade || it.Bytes > 0 {
					line += " " + pal.Muted("["+formatBytes(it.Bytes)+"]")
				}
				if isUpgrade {
					if hint := upgradeManualHint(it.Metadata); hint != "" {
						line += "  " + pal.Warn("["+hint+"]")
					}
				}
				writeLine(out, "%s", line)
			}
			if limit < len(e.Items) {
				writeLine(out, "      %s", pal.Muted(fmt.Sprintf("... and %d more items (pass --verbose to list all)", len(e.Items)-limit)))
			}
		case engine.ScanStatusSkipped:
			if !showAll && len(e.Diagnostics) == 0 {
				hiddenSkipped++
				continue
			}
			writeLine(out, "  %s %s %s %s: %s",
				pal.Muted("["+e.Status+"]"), e.ID, pal.Muted("—"), e.Name, pal.Muted(e.SkipReason))
		default:
			writeLine(out, "  %s %s %s %s: %s",
				pal.Danger("["+e.Status+"]"), e.ID, pal.Muted("—"), e.Name, pal.Danger(e.Error))
		}
		for _, d := range e.Diagnostics {
			target := ""
			if d.Target != "" {
				target = " " + d.Target
			}
			writeLine(out, "      %s %s %s%s: %s", pal.Warn("!"), pal.DiagLevel(d.Level), d.Code, target, d.Message)
		}
	}
	if hiddenSkipped > 0 || hiddenEmpty > 0 {
		writeLine(out, "%s", pal.Muted(fmt.Sprintf("hidden: %d skipped, %d empty (pass --all to show all)", hiddenSkipped, hiddenEmpty)))
	}
	if res.Degraded {
		writeLine(out, "%s", pal.Warn("degraded: one or more entries reported diagnostics; see diagnostics above"))
	}
}
