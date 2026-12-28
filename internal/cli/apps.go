package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lidessen/ddup/internal/apps"
	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

type appsListFlags struct {
	kinds       []string
	managers    []string
	sortBy      string
	unusedDays  int
	query       string
	includeDeps bool
	withData    bool
	inactive    bool
	topN        int
}

type appsUninstallFlags struct {
	withData  bool
	permanent bool
	force     bool
	apply     bool
}

func newAppsCommand(st *cliState) *cobra.Command {
	var listFlags appsListFlags

	cmd := &cobra.Command{
		Use:   "apps",
		Short: "Inspect and safely uninstall apps, Homebrew packages, toolchains, and CLIs",
		Long: `Apps inventories installed macOS applications, Homebrew casks and formulae,
developer toolchains (mise, rustup, CoreSimulator runtimes, Android SDK), and
CLI tools (npm, uv, pipx, gh extensions, ~/.local/bin, ~/go/bin, ~/.cargo/bin)
with disk usage and last-used timestamps.

Running ` + "`ddup apps`" + ` with no subcommand lists installed software. Use
` + "`ddup apps info <target>`" + ` to inspect leftovers and ` + "`ddup apps uninstall <target...>`" + `
(dry-run by default; pass --apply to execute) to safely uninstall.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAppsList(cmd, st, listFlags)
		},
	}

	bindAppsListFlags(cmd, &listFlags)
	cmd.AddCommand(
		newAppsListSubcommand(st),
		newAppsInfoSubcommand(st),
		newAppsUninstallSubcommand(st, "uninstall"),
	)
	return cmd
}

func newUninstallCommand(st *cliState) *cobra.Command {
	return newAppsUninstallSubcommand(st, "uninstall")
}

func bindAppsListFlags(cmd *cobra.Command, f *appsListFlags) {
	cmd.Flags().StringSliceVar(&f.kinds, "kind", nil, "Filter by kind: app, brew-cask, brew-formula, toolchain, cli")
	cmd.Flags().StringSliceVar(&f.managers, "manager", nil, "Filter by manager: macos, homebrew, mise, rustup, simctl, android-sdk, npm, uv, pipx, gh, local-bin, go-bin, cargo-bin")
	cmd.Flags().StringVar(&f.sortBy, "sort", "size", "Sort order: size, last-used, name, kind")
	cmd.Flags().IntVar(&f.unusedDays, "unused", 0, "Only show items unused for at least N days (e.g. --unused 30)")
	cmd.Flags().StringVarP(&f.query, "query", "q", "", "Filter items by substring match on name, ID, or bundle ID")
	cmd.Flags().BoolVar(&f.includeDeps, "all", false, "Include transitive Homebrew dependency formulae")
	cmd.Flags().BoolVar(&f.withData, "with-data", false, "Include associated ~/Library leftover data sizes for apps and casks")
	cmd.Flags().BoolVar(&f.inactive, "inactive", false, "Only show inactive/non-running items (useful for spotting old runtimes and unused apps)")
	cmd.Flags().IntVar(&f.topN, "top", 0, "Maximum number of items to display (0 for all)")
}

func newAppsListSubcommand(st *cliState) *cobra.Command {
	var f appsListFlags
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed apps, Homebrew packages, toolchains, and CLIs",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAppsList(cmd, st, f)
		},
	}
	bindAppsListFlags(cmd, &f)
	return cmd
}

func newAppsInfoSubcommand(st *cliState) *cobra.Command {
	return &cobra.Command{
		Use:     "info <target>",
		Aliases: []string{"show"},
		Short:   "Show detailed size, last-used date, leftovers, and uninstall plan for one item",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, guard, err := appsRuntimeContext(st)
			if err != nil {
				return err
			}
			item, diags, err := apps.Inspect(cmd.Context(), args[0], apps.DiscoverOptions{
				HomeDir: home,
				Now:     st.opts.Now,
				Guard:   guard,
			})
			if err != nil {
				return err
			}
			if st.jsonOutput {
				return writeJSON(st.out(), struct {
					Item        *apps.SoftwareItem `json:"item"`
					Diagnostics []apps.Diagnostic  `json:"diagnostics,omitempty"`
				}{Item: item, Diagnostics: diags})
			}
			writeAppInfoHuman(st.out(), item, diags, st.opts.Now)
			return nil
		},
	}
}

func newAppsUninstallSubcommand(st *cliState, use string) *cobra.Command {
	var f appsUninstallFlags
	cmd := &cobra.Command{
		Use:     use + " <target...>",
		Aliases: []string{"rm", "remove"},
		Short:   "Preview or safely uninstall apps, Homebrew packages, toolchains, or CLIs",
		Long: `Uninstall follows Scan → Plan → Execute.

Without --apply it prints a pure dry-run preview with zero mutation, showing
every command or file path that would be removed and any personal data kept.
With --apply it acquires the C6 process lock, executes Trash-first deletions
(or native manager commands), and records audit rows in ~/.ddup/state.db.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, guard, err := appsRuntimeContext(st)
			if err != nil {
				return err
			}
			trashDir := st.opts.TrashDir
			if trashDir == "" {
				trashDir = expandUserPath(home, "~/.Trash")
			}
			opts := apps.UninstallOptions{
				HomeDir:   home,
				TrashDir:  trashDir,
				WithData:  f.withData,
				Permanent: f.permanent,
				Force:     f.force,
				DryRun:    !f.apply,
				Now:       st.opts.Now,
				Guard:     guard,
			}

			plan, err := apps.PlanUninstall(cmd.Context(), args, opts)
			if err != nil {
				return err
			}
			if !f.apply {
				if st.jsonOutput {
					return writeJSON(st.out(), plan)
				}
				writeUninstallPlanHuman(st.out(), plan)
				return nil
			}

			var stHandle *store.Store
			stHandle, _, err = st.openStore()
			if err != nil {
				return err
			}
			defer stHandle.Close()
			opts.Store = stHandle

			rep, execErr := apps.ExecuteUninstall(cmd.Context(), plan, opts)
			if rep == nil {
				return execErr
			}
			if st.jsonOutput {
				if err := writeJSON(st.out(), rep); err != nil {
					return err
				}
			} else {
				writeUninstallReportHuman(st.out(), rep)
			}
			if execErr != nil {
				return reportErr(execErr)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&f.withData, "with-data", false, "Also remove associated user data (Application Support, Preferences, Containers, LaunchAgents, zap paths)")
	cmd.Flags().BoolVar(&f.permanent, "permanent", false, "Permanently remove files/bundles instead of moving to Trash")
	cmd.Flags().BoolVar(&f.force, "force", false, "Allow uninstalling running apps or Homebrew formulae with reverse dependencies (never bypasses system protection)")
	cmd.Flags().BoolVar(&f.apply, "apply", false, "Execute the uninstall plan (default is a pure dry-run preview)")
	return cmd
}

func runAppsList(cmd *cobra.Command, st *cliState, f appsListFlags) error {
	if f.topN < 0 {
		return fmt.Errorf("cli: --top must be >= 0")
	}
	if f.unusedDays < 0 {
		return fmt.Errorf("cli: --unused must be >= 0")
	}
	kinds, err := parseAppKinds(f.kinds)
	if err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(f.sortBy)) {
	case "", "size", "last-used", "used", "age", "name", "kind":
	default:
		return fmt.Errorf("cli: --sort must be size, last-used, name, or kind (got %q)", f.sortBy)
	}

	home, guard, err := appsRuntimeContext(st)
	if err != nil {
		return err
	}
	discoverTop := f.topN
	if f.inactive {
		discoverTop = 0
	}
	inv, err := apps.Discover(cmd.Context(), apps.DiscoverOptions{
		HomeDir:       home,
		Kinds:         kinds,
		Managers:      f.managers,
		Query:         f.query,
		IncludeDeps:   f.includeDeps,
		UnusedDays:    f.unusedDays,
		WithLeftovers: f.withData,
		SortBy:        f.sortBy,
		TopN:          discoverTop,
		Now:           st.opts.Now,
		Guard:         guard,
	})
	if err != nil {
		return err
	}
	if f.inactive {
		filtered := make([]apps.SoftwareItem, 0, len(inv.Items))
		for _, it := range inv.Items {
			if it.Active || it.Running {
				continue
			}
			filtered = append(filtered, it)
		}
		if f.topN > 0 && len(filtered) > f.topN {
			filtered = filtered[:f.topN]
		}
		var totalBytes int64
		for _, it := range filtered {
			totalBytes += it.TotalBytes
		}
		inv.Items = filtered
		inv.TotalItems = len(filtered)
		inv.TotalBytes = totalBytes
	}
	if st.jsonOutput {
		return writeJSON(st.out(), inv)
	}
	writeAppsListHuman(st.out(), inv, st.opts.Now)
	return nil
}

func appsRuntimeContext(st *cliState) (string, *safety.PathGuard, error) {
	home, err := st.homeDir()
	if err != nil {
		return "", nil, err
	}
	var extra []string
	if cfg, _, cfgErr := st.loadConfig(); cfgErr == nil && cfg != nil {
		extra = cfg.Safety.ExtraProtectedPaths
	}
	guard, err := safety.NewPathGuard(safety.Options{
		HomeDir:             home,
		ExtraProtectedPaths: extra,
	})
	if err != nil {
		return "", nil, err
	}
	return home, guard, nil
}

func parseAppKinds(raw []string) ([]apps.Kind, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]apps.Kind, 0, len(raw))
	for _, r := range raw {
		k := apps.Kind(strings.ToLower(strings.TrimSpace(r)))
		if !apps.ValidKind(k) {
			return nil, fmt.Errorf("cli: invalid --kind %q (want app, brew-cask, brew-formula, toolchain, or cli)", r)
		}
		out = append(out, k)
	}
	return out, nil
}

func formatRelativeLastUsed(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	if now.IsZero() {
		now = time.Now()
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	days := int(d.Hours() / 24)
	switch {
	case days == 0:
		return "today"
	case days < 30:
		return fmt.Sprintf("%dd ago", days)
	case days < 365:
		return fmt.Sprintf("%dmo ago", days/30)
	default:
		return fmt.Sprintf("%dy ago", days/365)
	}
}

func writeAppsListHuman(out io.Writer, inv *apps.Inventory, nowFn func() time.Time) {
	now := time.Now()
	if nowFn != nil {
		now = nowFn()
	}
	writeLine(out, "Installed software (%s): %d items, %s total (%dms)",
		inv.OS, inv.TotalItems, formatBytes(inv.TotalBytes), inv.DurationMS)
	if len(inv.Items) == 0 {
		writeLine(out, "  (no matching items)")
		return
	}
	counts := make(map[apps.Kind]int)
	for _, it := range inv.Items {
		counts[it.Kind]++
	}
	var breakdown []string
	for _, k := range apps.AllKinds {
		if n := counts[k]; n > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d %s", n, k))
		}
	}
	if len(breakdown) > 1 {
		writeLine(out, "breakdown: %s", strings.Join(breakdown, " · "))
	}
	writeLine(out, "")
	writeLine(out, "  %10s  %-9s  %-12s  %-11s  %-14s  %s",
		"SIZE", "LAST USED", "KIND", "MANAGER", "VERSION", "ID / NAME")
	for _, it := range inv.Items {
		ver := it.Version
		if len(ver) > 14 {
			ver = ver[:13] + "…"
		}
		if ver == "" {
			ver = "-"
		}
		var notes []string
		if it.Running {
			notes = append(notes, "running")
		} else if it.Active {
			notes = append(notes, "active")
		}
		if it.BrewCask != "" && it.Kind == apps.KindApp {
			notes = append(notes, "brew:"+it.BrewCask)
		}
		if it.DataBytes > 0 {
			notes = append(notes, "+"+formatBytes(it.DataBytes)+" data")
		}
		if len(it.RequiredBy) > 0 {
			notes = append(notes, fmt.Sprintf("req by %d", len(it.RequiredBy)))
		}
		if it.Protected {
			notes = append(notes, "protected")
		}
		noteStr := ""
		if len(notes) > 0 {
			noteStr = "  [" + strings.Join(notes, ", ") + "]"
		}
		writeLine(out, "  %10s  %-9s  %-12s  %-11s  %-14s  %s (%s)%s",
			formatBytes(it.TotalBytes),
			formatRelativeLastUsed(it.LastUsedAt, now),
			string(it.Kind),
			it.Manager,
			ver,
			it.ID,
			it.Name,
			noteStr,
		)
	}
	for _, d := range inv.Diagnostics {
		writeLine(out, "  ! [%s] %s", d.Source, d.Message)
	}
}

func writeAppInfoHuman(out io.Writer, it *apps.SoftwareItem, diags []apps.Diagnostic, nowFn func() time.Time) {
	now := time.Now()
	if nowFn != nil {
		now = nowFn()
	}
	writeLine(out, "%s — %s (%s / %s)", it.ID, it.Name, it.Kind, it.Manager)
	if it.Version != "" {
		writeLine(out, "  version:    %s", it.Version)
	}
	if it.BundleID != "" {
		writeLine(out, "  bundle_id:  %s", it.BundleID)
	}
	if it.BrewCask != "" {
		writeLine(out, "  brew_cask:  %s", it.BrewCask)
	}
	if it.Path != "" {
		writeLine(out, "  path:       %s", it.Path)
	}
	writeLine(out, "  size:       %s (primary: %s, associated: %s)",
		formatBytes(it.TotalBytes), formatBytes(it.SizeBytes), formatBytes(it.DataBytes))
	if !it.LastUsedAt.IsZero() {
		writeLine(out, "  last_used:  %s (%s, via %s)",
			formatRelativeLastUsed(it.LastUsedAt, now),
			it.LastUsedAt.Local().Format("2006-01-02 15:04"),
			it.LastUsedSource)
	} else {
		writeLine(out, "  last_used:  unknown")
	}
	if !it.InstalledAt.IsZero() {
		writeLine(out, "  installed:  %s", it.InstalledAt.Local().Format("2006-01-02"))
	}
	if it.Running {
		writeLine(out, "  status:     running")
	} else if it.Active {
		writeLine(out, "  status:     active")
	}
	if it.Protected {
		writeLine(out, "  protected:  %s", it.ProtectReason)
	}
	if len(it.RequiredBy) > 0 {
		writeLine(out, "  required_by: %s", strings.Join(it.RequiredBy, ", "))
	}
	if it.UninstallHint != "" {
		writeLine(out, "  uninstall:  %s", it.UninstallHint)
	}
	if len(it.AssociatedFiles) > 0 {
		writeLine(out, "")
		writeLine(out, "Associated Files (%d):", len(it.AssociatedFiles))
		for _, af := range it.AssociatedFiles {
			scope := "data (--with-data)"
			if af.Kind.IsRegenerable() {
				scope = "cache/log (default)"
			}
			writeLine(out, "  %10s  [%-12s | %s]  %s", formatBytes(af.SizeBytes), string(af.Kind), scope, af.Path)
		}
	}
	for _, d := range diags {
		writeLine(out, "  ! [%s] %s", d.Source, d.Message)
	}
}

func writeUninstallPlanHuman(out io.Writer, plan *apps.UninstallPlan) {
	mode := "trash"
	if plan.Permanent {
		mode = "permanent"
	}
	writeLine(out, "Dry run preview (uninstall) — no changes have been made.")
	writeLine(out, "deletion mode: %s | with-data: %v | items: %d allowed, %d blocked | estimated: %s",
		mode, plan.WithData, plan.AllowedItems, plan.BlockedItems, formatBytes(plan.EstimatedBytes))
	for _, pi := range plan.Items {
		if !pi.Allowed {
			writeLine(out, "  [blocked] %s — %s: %s", pi.Item.ID, pi.Item.Name, pi.BlockedReason)
			continue
		}
		writeLine(out, "  [allowed] %s — %s (%s/%s, estimated %s)",
			pi.Item.ID, pi.Item.Name, pi.Item.Kind, pi.Item.Manager, formatBytes(pi.EstimatedSize))
		for _, act := range pi.Actions {
			desc := act.Target
			if act.Type == apps.ActionCommand {
				desc = act.Command + " " + strings.Join(act.Args, " ")
			}
			state := "would " + string(act.Type)
			if act.Blocked {
				state = "blocked: " + act.Reason
			}
			writeLine(out, "      - %s [%s] — %s", desc, formatBytes(act.SizeBytes), state)
		}
		if len(pi.KeptData) > 0 {
			writeLine(out, "      kept user data (%d, pass --with-data to also remove):", len(pi.KeptData))
			for _, kd := range pi.KeptData {
				writeLine(out, "        · [%s] %s (%s)", kd.Kind, kd.Path, formatBytes(kd.SizeBytes))
			}
		}
	}
	writeLine(out, "Run with --apply to execute this plan.")
}

func writeUninstallReportHuman(out io.Writer, rep *apps.UninstallReport) {
	mode := "trash"
	if rep.Permanent {
		mode = "permanent"
	}
	writeLine(out, "Executed uninstall: %d items, %d audit records, %s reclaimed (deletion mode: %s).",
		len(rep.Items), rep.AuditRecords, formatBytes(rep.BytesReclaimed), mode)
	for _, ir := range rep.Items {
		writeLine(out, "  [%s] %s — %s (%s reclaimed)",
			ir.Status, ir.Item.ID, ir.Item.Name, formatBytes(ir.BytesReclaimed))
		if ir.BlockedReason != "" {
			writeLine(out, "      blocked: %s", ir.BlockedReason)
		}
		for _, ar := range ir.Results {
			desc := ar.Action.Target
			if ar.Action.Type == apps.ActionCommand {
				desc = ar.Action.Command + " " + strings.Join(ar.Action.Args, " ")
			}
			line := fmt.Sprintf("      - %s: %s %s", desc, ar.Action.Type, ar.Status)
			if ar.BytesReclaimed > 0 {
				line += fmt.Sprintf(" (%s)", formatBytes(ar.BytesReclaimed))
			}
			if ar.TrashPath != "" {
				line += " -> " + ar.TrashPath
			}
			if ar.Error != "" {
				line += ": " + ar.Error
			}
			writeLine(out, "%s", line)
		}
	}
	for _, d := range rep.Diagnostics {
		writeLine(out, "  ! [%s] %s", d.Source, d.Message)
	}
}
