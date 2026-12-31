package cli

import (
	"context"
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
	dryRun    bool
	yes       bool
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
` + "`ddup apps info <target>`" + ` to inspect leftovers and ` + "`ddup apps uninstall [target...]`" + `
(interactive in a terminal; pass -n/--dry-run to preview or -y/--yes to skip confirmation)
to safely uninstall.

Running-app care lives under ` + "`ddup apps running|lock|unlock|locks|sweep|quit`" + `:
pin apps you want to keep open, then quit all unlocked Foreground apps in one
shot with ` + "`ddup sweep`" + ` (or ` + "`ddup apps sweep`" + `).`,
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
		newAppsRunningSubcommand(st),
		newAppsLockSubcommand(st),
		newAppsUnlockSubcommand(st),
		newAppsLocksSubcommand(st),
		newAppsSweepSubcommand(st),
		newAppsQuitSubcommand(st),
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
			writeAppInfoHuman(st.out(), item, diags, st.opts.Now, st.palette(), st.displayHome())
			return nil
		},
	}
}

func newAppsUninstallSubcommand(st *cliState, use string) *cobra.Command {
	var f appsUninstallFlags
	cmd := &cobra.Command{
		Use:     use + " [target...]",
		Aliases: []string{"rm", "remove"},
		Short:   "Safely uninstall apps, Homebrew packages, toolchains, or CLIs",
		Long: `Uninstall follows Scan → Plan → Execute.

In an interactive terminal:
  - Running without targets opens a searchable multi-select software picker.
  - Passing one or more targets displays the plan and prompts to confirm.

In non-interactive mode (or with --yes / -y) it executes directly under the C2
safety policy. Pass --dry-run (-n) for a pure zero-mutation preview. File
deletions are Trash-first unless --permanent is set.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			home, guard, err := appsRuntimeContext(st)
			if err != nil {
				return err
			}
			pal := st.palette()
			dispHome := st.displayHome()
			targets := args

			if len(targets) == 0 {
				if !st.isTTY() || st.jsonOutput {
					return fmt.Errorf("cli: uninstall requires at least one target in non-interactive mode")
				}
				prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Scanning installed software")
				inv, invErr := apps.Discover(cmd.Context(), apps.DiscoverOptions{
					HomeDir: home,
					Now:     st.opts.Now,
					Guard:   guard,
				})
				prog.Stop()
				if invErr != nil {
					return invErr
				}
				selector := st.opts.UninstallSelector
				if selector == nil {
					selector = func(ctx context.Context, inv *apps.Inventory, nowFn func() time.Time, pal cliPalette) ([]string, bool, error) {
						return runInlineUninstallPicker(ctx, st.in(), st.out(), inv, nowFn, pal)
					}
				}
				picked, ok, pickErr := selector(cmd.Context(), inv, st.opts.Now, pal)
				if pickErr != nil {
					return pickErr
				}
				if !ok || len(picked) == 0 {
					writeLine(st.out(), "%s", pal.Muted("Uninstall cancelled — no changes were made."))
					return nil
				}
				targets = picked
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
				DryRun:    f.dryRun,
				Now:       st.opts.Now,
				Guard:     guard,
			}

			plan, err := apps.PlanUninstall(cmd.Context(), targets, opts)
			if err != nil {
				return err
			}
			if f.dryRun {
				if st.jsonOutput {
					return writeJSON(st.out(), plan)
				}
				writeUninstallPlanHuman(st.out(), plan, pal, dispHome, true)
				return nil
			}

			if !st.jsonOutput && plan.AllowedItems == 0 {
				writeUninstallPlanHuman(st.out(), plan, pal, dispHome, false)
				return nil
			}

			// Interactive confirmation in TTY unless --yes or --json is set.
			if st.isTTY() && !f.yes && !st.jsonOutput {
				writeUninstallPlanHuman(st.out(), plan, pal, dispHome, false)
				confirmer := st.opts.UninstallConfirmer
				if confirmer == nil {
					confirmer = func(ctx context.Context, p *apps.UninstallPlan, pal cliPalette) (bool, error) {
						return runInlineUninstallConfirm(ctx, st.in(), st.out(), p, pal)
					}
				}
				ok, confErr := confirmer(cmd.Context(), plan, pal)
				if confErr != nil {
					return confErr
				}
				if !ok {
					writeLine(st.out(), "%s", pal.Muted("Uninstall cancelled — no changes were made."))
					return nil
				}
			}

			var stHandle *store.Store
			stHandle, _, err = st.openStore()
			if err != nil {
				return err
			}
			defer stHandle.Close()
			opts.Store = stHandle
			opts.DryRun = false

			prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Uninstalling")
			rep, execErr := apps.ExecuteUninstall(cmd.Context(), plan, opts)
			prog.Stop()
			if rep == nil {
				return execErr
			}
			if st.jsonOutput {
				if err := writeJSON(st.out(), rep); err != nil {
					return err
				}
			} else {
				writeUninstallReportHuman(st.out(), rep, pal, dispHome)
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
	cmd.Flags().BoolVarP(&f.dryRun, "dry-run", "n", false, "Preview uninstall actions without making any changes")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "Skip interactive confirmation and uninstall directly")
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
	prog := startCLIProgress(st.errOut(), st.useProgress(), st.useColor(), "Scanning installed software")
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
	prog.Stop()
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
	writeAppsListHuman(st.out(), inv, st.opts.Now, st.palette())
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

func writeAppsListHuman(out io.Writer, inv *apps.Inventory, nowFn func() time.Time, pal cliPalette) {
	now := time.Now()
	if nowFn != nil {
		now = nowFn()
	}
	writeLine(out, "%s", pal.Title(fmt.Sprintf("Installed software (%s): %d items, %s total",
		inv.OS, inv.TotalItems, formatBytes(inv.TotalBytes)))+pal.Muted(fmt.Sprintf(" (%dms)", inv.DurationMS)))
	if len(inv.Items) == 0 {
		writeLine(out, "  %s", pal.Muted("(no matching items)"))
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
		writeLine(out, "%s", pal.Muted("breakdown: "+strings.Join(breakdown, " · ")))
	}
	writeLine(out, "")
	writeLine(out, "%s", pal.Muted(fmt.Sprintf("  %10s  %-9s  %-12s  %-11s  %-14s  %s",
		"SIZE", "LAST USED", "KIND", "MANAGER", "VERSION", "ID / NAME")))
	for _, it := range inv.Items {
		ver := truncateRunes(it.Version, 14)
		if ver == "" {
			ver = "-"
		}
		var notes []string
		if it.Running {
			notes = append(notes, pal.Ok("running"))
		} else if it.Active {
			notes = append(notes, pal.Accent("active"))
		}
		if it.BrewCask != "" && it.Kind == apps.KindApp {
			notes = append(notes, pal.Muted("brew:"+it.BrewCask))
		}
		if it.DataBytes > 0 {
			notes = append(notes, pal.Muted("+"+formatBytes(it.DataBytes)+" data"))
		}
		if len(it.RequiredBy) > 0 {
			notes = append(notes, pal.Muted(fmt.Sprintf("req by %d", len(it.RequiredBy))))
		}
		if it.Protected {
			notes = append(notes, pal.Warn("protected"))
		}
		noteStr := ""
		if len(notes) > 0 {
			noteStr = "  " + pal.Muted("[") + strings.Join(notes, pal.Muted(", ")) + pal.Muted("]")
		}
		writeLine(out, "  %s  %s  %s  %s  %s  %s %s%s",
			pal.Bold(fmt.Sprintf("%10s", formatBytes(it.TotalBytes))),
			pal.Muted(fmt.Sprintf("%-9s", formatRelativeLastUsed(it.LastUsedAt, now))),
			pal.Muted(fmt.Sprintf("%-12s", string(it.Kind))),
			pal.Muted(fmt.Sprintf("%-11s", it.Manager)),
			pal.Muted(fmt.Sprintf("%-14s", ver)),
			it.ID,
			pal.Muted("("+it.Name+")"),
			noteStr,
		)
	}
	for _, d := range inv.Diagnostics {
		writeLine(out, "  %s %s %s", pal.Warn("!"), pal.Muted("["+d.Source+"]"), d.Message)
	}
}

func writeAppInfoHuman(out io.Writer, it *apps.SoftwareItem, diags []apps.Diagnostic, nowFn func() time.Time, pal cliPalette, home string) {
	now := time.Now()
	if nowFn != nil {
		now = nowFn()
	}
	kv := func(k string) string { return pal.Muted(fmt.Sprintf("  %-12s", k)) }
	writeLine(out, "%s %s %s %s", pal.Title(it.ID), pal.Muted("—"), pal.Bold(it.Name), pal.Muted(fmt.Sprintf("(%s / %s)", it.Kind, it.Manager)))
	if it.Version != "" {
		writeLine(out, "%s %s", kv("version:"), it.Version)
	}
	if it.BundleID != "" {
		writeLine(out, "%s %s", kv("bundle_id:"), it.BundleID)
	}
	if it.BrewCask != "" {
		writeLine(out, "%s %s", kv("brew_cask:"), it.BrewCask)
	}
	if it.Path != "" {
		writeLine(out, "%s %s", kv("path:"), shortenHome(it.Path, home))
	}
	writeLine(out, "%s %s %s", kv("size:"), pal.Bold(formatBytes(it.TotalBytes)),
		pal.Muted(fmt.Sprintf("(primary: %s, associated: %s)", formatBytes(it.SizeBytes), formatBytes(it.DataBytes))))
	if !it.LastUsedAt.IsZero() {
		writeLine(out, "%s %s %s", kv("last_used:"),
			formatRelativeLastUsed(it.LastUsedAt, now),
			pal.Muted(fmt.Sprintf("(%s, via %s)", it.LastUsedAt.Local().Format("2006-01-02 15:04"), it.LastUsedSource)))
	} else {
		writeLine(out, "%s %s", kv("last_used:"), pal.Muted("unknown"))
	}
	if !it.InstalledAt.IsZero() {
		writeLine(out, "%s %s", kv("installed:"), it.InstalledAt.Local().Format("2006-01-02"))
	}
	if it.Running {
		writeLine(out, "%s %s", kv("status:"), pal.Ok("running"))
	} else if it.Active {
		writeLine(out, "%s %s", kv("status:"), pal.Accent("active"))
	}
	if it.Protected {
		writeLine(out, "%s %s", kv("protected:"), pal.Warn(it.ProtectReason))
	}
	if len(it.RequiredBy) > 0 {
		writeLine(out, "%s %s", kv("required_by:"), strings.Join(it.RequiredBy, ", "))
	}
	if it.UninstallHint != "" {
		writeLine(out, "%s %s", kv("uninstall:"), pal.Accent(it.UninstallHint))
	}
	if len(it.AssociatedFiles) > 0 {
		writeLine(out, "")
		writeLine(out, "%s", pal.Heading(fmt.Sprintf("Associated Files (%d):", len(it.AssociatedFiles))))
		for _, af := range it.AssociatedFiles {
			scope := "data (--with-data)"
			if af.Kind.IsRegenerable() {
				scope = "cache/log (default)"
			}
			writeLine(out, "  %s  %s  %s",
				pal.Bold(fmt.Sprintf("%10s", formatBytes(af.SizeBytes))),
				pal.Muted(fmt.Sprintf("[%-12s | %s]", string(af.Kind), scope)),
				shortenHome(af.Path, home))
		}
	}
	for _, d := range diags {
		writeLine(out, "  %s %s %s", pal.Warn("!"), pal.Muted("["+d.Source+"]"), d.Message)
	}
}

func writeUninstallPlanHuman(out io.Writer, plan *apps.UninstallPlan, pal cliPalette, home string, isDryRun bool) {
	mode := "trash"
	if plan.Permanent {
		mode = "permanent"
	}
	if isDryRun {
		writeLine(out, "%s", pal.Title("Dry run preview (uninstall)")+pal.Muted(" — no changes have been made."))
	} else {
		writeLine(out, "%s", pal.Title("Uninstall plan"))
	}
	writeLine(out, "%s", pal.Muted(fmt.Sprintf("deletion mode: %s | with-data: %v | items: %d allowed, %d blocked | estimated: %s",
		mode, plan.WithData, plan.AllowedItems, plan.BlockedItems, formatBytes(plan.EstimatedBytes))))
	for _, pi := range plan.Items {
		if !pi.Allowed {
			writeLine(out, "  %s %s %s %s: %s", pal.Danger("[blocked]"), pal.Bold(pi.Item.ID), pal.Muted("—"), pi.Item.Name, pal.Danger(pi.BlockedReason))
			continue
		}
		writeLine(out, "  %s %s %s %s %s",
			pal.Ok("[allowed]"), pal.Bold(pi.Item.ID), pal.Muted("—"), pi.Item.Name,
			pal.Muted(fmt.Sprintf("(%s/%s, estimated %s)", pi.Item.Kind, pi.Item.Manager, formatBytes(pi.EstimatedSize))))
		for _, act := range pi.Actions {
			desc := shortenHome(act.Target, home)
			if act.Type == apps.ActionCommand {
				desc = act.Command + " " + strings.Join(act.Args, " ")
			}
			if act.Blocked {
				writeLine(out, "      %s %s %s %s", pal.Danger("⊘"), desc, pal.Muted("["+formatBytes(act.SizeBytes)+"]"), pal.Danger("— blocked: "+act.Reason))
			} else {
				writeLine(out, "      %s %s %s %s", pal.Muted("·"), desc, pal.Muted("["+formatBytes(act.SizeBytes)+"]"), pal.Muted("— "+string(act.Type)))
			}
		}
		if len(pi.KeptData) > 0 {
			writeLine(out, "      %s", pal.Muted(fmt.Sprintf("kept user data (%d, pass --with-data to also remove):", len(pi.KeptData))))
			for _, kd := range pi.KeptData {
				writeLine(out, "        %s %s %s %s", pal.Muted("·"), pal.Muted("["+string(kd.Kind)+"]"), shortenHome(kd.Path, home), pal.Muted("("+formatBytes(kd.SizeBytes)+")"))
			}
		}
	}
	if isDryRun {
		writeLine(out, "%s", pal.Muted("Run `ddup uninstall` without --dry-run to execute."))
	}
}

func writeUninstallReportHuman(out io.Writer, rep *apps.UninstallReport, pal cliPalette, home string) {
	mode := "trash"
	if rep.Permanent {
		mode = "permanent"
	}
	writeLine(out, "%s", pal.Ok(fmt.Sprintf("Executed uninstall: %d items, %d audit records, %s reclaimed (deletion mode: %s).",
		len(rep.Items), rep.AuditRecords, formatBytes(rep.BytesReclaimed), mode)))
	for _, ir := range rep.Items {
		statusBadge := pal.Ok("[" + ir.Status + "]")
		if ir.Status == "blocked" || ir.Status == "failed" {
			statusBadge = pal.Danger("[" + ir.Status + "]")
		}
		writeLine(out, "  %s %s %s %s %s",
			statusBadge, pal.Bold(ir.Item.ID), pal.Muted("—"), ir.Item.Name,
			pal.Muted("("+formatBytes(ir.BytesReclaimed)+" reclaimed)"))
		if ir.BlockedReason != "" {
			writeLine(out, "      %s", pal.Danger("blocked: "+ir.BlockedReason))
		}
		for _, ar := range ir.Results {
			desc := shortenHome(ar.Action.Target, home)
			if ar.Action.Type == apps.ActionCommand {
				desc = ar.Action.Command + " " + strings.Join(ar.Action.Args, " ")
			}
			icon := pal.Ok("✓")
			if ar.Status == "failed" || ar.Status == "blocked" {
				icon = pal.Danger("✗")
			} else if ar.Status == "skipped" {
				icon = pal.Warn("–")
			}
			line := fmt.Sprintf("      %s %s: %s %s", icon, desc, ar.Action.Type, ar.Status)
			if ar.BytesReclaimed > 0 {
				line += " " + pal.Muted("("+formatBytes(ar.BytesReclaimed)+")")
			}
			if ar.TrashPath != "" {
				line += " " + pal.Muted("→ "+shortenHome(ar.TrashPath, home))
			}
			if ar.Error != "" {
				line += ": " + pal.Danger(ar.Error)
			}
			writeLine(out, "%s", line)
		}
	}
	for _, d := range rep.Diagnostics {
		writeLine(out, "  %s %s %s", pal.Warn("!"), pal.Muted("["+d.Source+"]"), d.Message)
	}
}
