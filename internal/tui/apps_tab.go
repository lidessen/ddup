package tui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/apps"
	"github.com/lidessen/ddup/internal/running"
	"github.com/lidessen/ddup/internal/store"
)

type appsLoadedMsg struct {
	gen int
	inv *apps.Inventory
	err error
}

type appInspectedMsg struct {
	item *apps.SoftwareItem
	err  error
}

type appUninstallPlanMsg struct {
	plan *apps.UninstallPlan
	err  error
}

type appUninstallExecReqMsg struct {
	plan *apps.UninstallPlan
}

type appUninstallDoneMsg struct {
	report *apps.UninstallReport
	err    error
}

type runningLoadedMsg struct {
	gen    int
	result running.ScanResult
	err    error
}

type runningLockDoneMsg struct {
	app  running.App
	lock bool
	err  error
}

type runningLockAllDoneMsg struct {
	locks []store.AppLock
	err   error
}

type runningSweepPlanMsg struct {
	plan running.SweepPlan
	err  error
}

type runningSweepExecReqMsg struct {
	plan  running.SweepPlan
	force bool
}

type runningSweepDoneMsg struct {
	plan   running.SweepPlan
	force  bool
	result running.SweepResult
	err    error
}

type runningQuitPlanMsg struct {
	plan running.QuitPlan
	app  running.App
	err  error
}

type runningQuitExecReqMsg struct {
	plan running.QuitPlan
}

type runningQuitDoneMsg struct {
	app    running.App
	result running.TerminateResult
	err    error
}

type appsMode int

const (
	appsModeInstalled appsMode = iota
	appsModeRunning
)

var appsKindFilters = []string{"all", "app", "brew-cask", "brew-formula", "toolchain", "cli"}
var appsSortModes = []string{"size", "last-used", "name"}

// appsTab implements the interactive Apps / Homebrew / Toolchain / CLI manager
// tab backed by internal/apps.
type appsTab struct {
	opts Options
	ctx  context.Context
	th   theme
	exec *executionScope

	loaded  bool
	loading bool
	loadGen int
	err     error

	all       []apps.SoftwareItem
	kindIdx   int
	sortIdx   int
	searchOn  bool
	searchStr string
	cursor    int
	scroll    int
	rows      int

	mode       appsMode
	runLoaded  bool
	runLoading bool
	runGen     int
	runErr     error
	runResult  running.ScanResult
	runCursor  int
	runScroll  int

	busy      bool
	status    string
	statusErr bool
}

var (
	_ component        = (*appsTab)(nil)
	_ textInputCapture = (*appsTab)(nil)
)

func newAppsTab(ctx context.Context, opts Options, exec *executionScope) *appsTab {
	return &appsTab{
		opts: opts,
		ctx:  ctx,
		th:   styles,
		exec: exec,
	}
}

func (t *appsTab) Init() tea.Cmd { return nil }

func (t *appsTab) CapturesTextInput() bool { return t.searchOn }

func (t *appsTab) onActivate() tea.Cmd {
	if t.mode == appsModeRunning {
		if t.opts.Running == nil {
			t.status = "Running service unavailable"
			t.statusErr = true
			return nil
		}
		if t.runLoaded || t.runLoading {
			return nil
		}
		return t.loadRunningCmd()
	}
	if t.loaded || t.loading {
		return nil
	}
	return t.loadCmd()
}

func (t *appsTab) KeyHints() string {
	if t.mode == appsModeRunning {
		return "space/l lock · L lock all · S sweep · x quit · / search · r refresh · m installed · ↑↓ move"
	}
	return "↑↓ move · enter/d info · x uninstall · f kind · s sort · / search · r refresh · m running"
}

func (t *appsTab) loadCmd() tea.Cmd {
	t.loading = true
	t.err = nil
	t.loadGen++
	gen := t.loadGen
	ctx := t.ctx
	opts := apps.DiscoverOptions{
		HomeDir: t.opts.HomeDir,
		Now:     t.opts.Now,
	}
	return func() tea.Msg {
		inv, err := apps.Discover(ctx, opts)
		return appsLoadedMsg{gen: gen, inv: inv, err: err}
	}
}

func (t *appsTab) loadRunningCmd() tea.Cmd {
	if t.opts.Running == nil {
		t.status = "Running service unavailable"
		t.statusErr = true
		return nil
	}
	t.runLoading = true
	t.runErr = nil
	t.runGen++
	gen := t.runGen
	ctx := t.ctx
	svc := t.opts.Running
	return func() tea.Msg {
		result, err := svc.Scan(ctx)
		return runningLoadedMsg{gen: gen, result: result, err: err}
	}
}

func isForegroundRunningApp(app running.App) bool {
	// Empty Type is tolerated for lightweight test doubles; real discovery
	// always populates one of the explicit running.AppType values.
	return app.Type == running.TypeForeground || app.Type == ""
}

func (t *appsTab) foregroundApps() []running.App {
	out := make([]running.App, 0, len(t.runResult.Apps))
	for _, app := range t.runResult.Apps {
		if isForegroundRunningApp(app) {
			out = append(out, app)
		}
	}
	return out
}

func (t *appsTab) runningVisible() []running.App {
	query := strings.ToLower(strings.TrimSpace(t.searchStr))
	out := make([]running.App, 0, len(t.runResult.Apps))
	for _, app := range t.runResult.Apps {
		if !isForegroundRunningApp(app) {
			continue
		}
		if query != "" {
			hay := strings.ToLower(app.Name + " " + app.BundleID + " " + app.LockKey + " " + app.BundlePath + " " + app.ExecPath + " " + strconv.Itoa(app.PID))
			if !fuzzySubsequence(query, hay) {
				continue
			}
		}
		out = append(out, app)
	}
	return out
}

func (t *appsTab) selectedRunningApp() (running.App, bool) {
	items := t.runningVisible()
	if len(items) == 0 || t.runCursor < 0 || t.runCursor >= len(items) {
		return running.App{}, false
	}
	return items[t.runCursor], true
}

func (t *appsTab) clampRunning() {
	n := len(t.runningVisible())
	if n == 0 {
		t.runCursor = 0
		t.runScroll = 0
		return
	}
	if t.runCursor < 0 {
		t.runCursor = 0
	}
	if t.runCursor >= n {
		t.runCursor = n - 1
	}
	rows := t.rows
	if rows < 1 {
		rows = 10
	}
	if t.runCursor < t.runScroll {
		t.runScroll = t.runCursor
	}
	if t.runCursor >= t.runScroll+rows {
		t.runScroll = t.runCursor - rows + 1
	}
	if maxScroll := n - rows; maxScroll < 0 {
		t.runScroll = 0
	} else if t.runScroll > maxScroll {
		t.runScroll = maxScroll
	}
}

func runningProcessCount(app running.App) int {
	if len(app.CoalitionPIDs) > 0 {
		return len(app.CoalitionPIDs)
	}
	if app.PID > 0 {
		return 1
	}
	return 0
}

func runningAppLabel(app running.App) string {
	if name := strings.TrimSpace(app.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(app.BundleID); id != "" {
		return id
	}
	return fmt.Sprintf("PID %d", app.PID)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return "—"
}

func (t *appsTab) visible() []apps.SoftwareItem {
	kindFilter := appsKindFilters[t.kindIdx]
	query := strings.ToLower(strings.TrimSpace(t.searchStr))
	out := make([]apps.SoftwareItem, 0, len(t.all))
	for _, it := range t.all {
		if kindFilter != "all" && string(it.Kind) != kindFilter {
			continue
		}
		if query != "" {
			hay := strings.ToLower(it.ID + " " + it.Name + " " + it.BundleID + " " + it.Manager)
			if !fuzzySubsequence(query, hay) {
				continue
			}
		}
		out = append(out, it)
	}
	switch appsSortModes[t.sortIdx] {
	case "last-used":
		sort.SliceStable(out, func(i, j int) bool {
			iz, jz := out[i].LastUsedAt.IsZero(), out[j].LastUsedAt.IsZero()
			if iz != jz {
				return iz
			}
			if !iz && !out[i].LastUsedAt.Equal(out[j].LastUsedAt) {
				return out[i].LastUsedAt.Before(out[j].LastUsedAt)
			}
			return out[i].TotalBytes > out[j].TotalBytes
		})
	case "name":
		sort.SliceStable(out, func(i, j int) bool {
			li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
			if li != lj {
				return li < lj
			}
			return out[i].ID < out[j].ID
		})
	default: // size
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].TotalBytes != out[j].TotalBytes {
				return out[i].TotalBytes > out[j].TotalBytes
			}
			return out[i].ID < out[j].ID
		})
	}
	return out
}

func (t *appsTab) selectedItem() (apps.SoftwareItem, bool) {
	items := t.visible()
	if len(items) == 0 || t.cursor < 0 || t.cursor >= len(items) {
		return apps.SoftwareItem{}, false
	}
	return items[t.cursor], true
}

func (t *appsTab) clamp() {
	n := len(t.visible())
	if n == 0 {
		t.cursor = 0
		t.scroll = 0
		return
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= n {
		t.cursor = n - 1
	}
	rows := t.rows
	if rows < 1 {
		rows = 10
	}
	if t.cursor < t.scroll {
		t.scroll = t.cursor
	}
	if t.cursor >= t.scroll+rows {
		t.scroll = t.cursor - rows + 1
	}
	if maxScroll := n - rows; maxScroll < 0 {
		t.scroll = 0
	} else if t.scroll > maxScroll {
		t.scroll = maxScroll
	}
}

func (t *appsTab) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case appsLoadedMsg:
		if msg.gen != t.loadGen {
			return nil
		}
		t.loading = false
		t.loaded = true
		if msg.err != nil {
			t.err = msg.err
			t.status = "inventory failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		t.err = nil
		if msg.inv != nil {
			t.all = msg.inv.Items
			t.status = fmt.Sprintf("Loaded %d items (%s) in %dms", msg.inv.TotalItems, formatBytes(msg.inv.TotalBytes), msg.inv.DurationMS)
		}
		t.statusErr = false
		t.clamp()
		return nil

	case appInspectedMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "inspect failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		if msg.item == nil {
			return nil
		}
		return requestDetail(msg.item.ID+" — "+msg.item.Name, formatAppDetailLines(msg.item, t.opts.Now))

	case appUninstallPlanMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "uninstall plan failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		if msg.plan == nil || len(msg.plan.Items) == 0 {
			return nil
		}
		pi := msg.plan.Items[0]
		if !pi.Allowed {
			t.status = "blocked: " + pi.BlockedReason
			t.statusErr = true
			return requestDetail("Uninstall blocked: "+pi.Item.Name, []string{
				"Target: " + pi.Item.ID,
				"Reason: " + pi.BlockedReason,
			})
		}
		var body []string
		for _, act := range pi.Actions {
			if act.Type == apps.ActionCommand {
				body = append(body, fmt.Sprintf("  - %s %s (%s)", act.Command, strings.Join(act.Args, " "), formatBytes(act.SizeBytes)))
			} else {
				body = append(body, fmt.Sprintf("  - %s %s (%s)", act.Type, act.Target, formatBytes(act.SizeBytes)))
			}
		}
		if len(pi.KeptData) > 0 {
			body = append(body, "", fmt.Sprintf("Kept personal data (%d paths, untouched):", len(pi.KeptData)))
			for _, kd := range pi.KeptData {
				body = append(body, fmt.Sprintf("  · [%s] %s (%s)", kd.Kind, kd.Path, formatBytes(kd.SizeBytes)))
			}
		}
		plan := msg.plan
		return func() tea.Msg {
			return confirmRequestMsg{
				title: "Uninstall " + pi.Item.Name,
				summary: []string{
					fmt.Sprintf("Target: %s (%s / %s) · estimated %s", pi.Item.ID, pi.Item.Kind, pi.Item.Manager, formatBytes(pi.EstimatedSize)),
					"Deletion mode: Trash-first for files; native CLI for Homebrew/toolchains",
				},
				lines:        body,
				confirmLabel: "Uninstall",
				danger:       true,
				action: func() tea.Msg {
					return appUninstallExecReqMsg{plan: plan}
				},
			}
		}

	case appUninstallExecReqMsg:
		return t.executeUninstallCmd(msg.plan)

	case appUninstallDoneMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "uninstall failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		if msg.report != nil {
			t.status = fmt.Sprintf("Uninstalled — %s reclaimed (%d audit records)",
				formatBytes(msg.report.BytesReclaimed), msg.report.AuditRecords)
			t.statusErr = false
		}
		return t.loadCmd()

	case runningLoadedMsg:
		if msg.gen != t.runGen {
			return nil
		}
		t.runLoading = false
		hadLoaded := t.runLoaded
		t.runLoaded = true
		if msg.err != nil {
			t.runErr = msg.err
			t.status = "running scan failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		t.runErr = nil
		t.runResult = msg.result
		if !msg.result.Supported {
			diag := strings.TrimSpace(msg.result.Diagnostic)
			if diag == "" {
				diag = "not supported on this platform"
			}
			t.status = "Running apps unavailable: " + diag
			t.statusErr = true
		} else if !hadLoaded || t.status == "" {
			t.status = fmt.Sprintf("Running — %d foreground apps", len(t.foregroundApps()))
			t.statusErr = false
		}
		t.clampRunning()
		return nil

	case runningLockDoneMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "lock action failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		if msg.lock {
			t.status = "Locked " + runningAppLabel(msg.app)
		} else {
			t.status = "Unlocked " + runningAppLabel(msg.app)
		}
		t.statusErr = false
		return t.loadRunningCmd()

	case runningLockAllDoneMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "lock all failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		if len(msg.locks) == 0 {
			t.status = "No unlocked non-protected Foreground apps to lock"
		} else {
			t.status = fmt.Sprintf("Locked %d Foreground apps", len(msg.locks))
		}
		t.statusErr = false
		return t.loadRunningCmd()

	case runningSweepPlanMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "sweep plan failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		plan := msg.plan
		if !plan.Supported {
			diag := strings.TrimSpace(plan.Diagnostic)
			if diag == "" {
				diag = "not supported on this platform"
			}
			t.status = "Running apps unavailable: " + diag
			t.statusErr = true
			return nil
		}
		locked, protected, other := sweepSkipCounts(plan.Skipped)
		if len(plan.Targets) == 0 {
			t.status = fmt.Sprintf("Sweep: no unlocked apps to quit · skipped %d locked, %d system/protected", locked, protected)
			if other > 0 {
				t.status += fmt.Sprintf(", %d other", other)
			}
			t.statusErr = false
			return nil
		}
		return requestConfirm(t.sweepConfirm(plan, locked, protected, other))

	case runningSweepExecReqMsg:
		return t.executeSweepCmd(msg.plan, msg.force)

	case runningSweepDoneMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "sweep failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		status, stuck, forcePlan := summarizeSweepDone(msg.plan, msg.result, msg.force, t.opts.Now)
		t.status = status
		t.statusErr = false
		if !msg.force && len(stuck) > 0 {
			t.status = fmt.Sprintf("Sweep complete — %d needs attention · Force Quit available", len(stuck))
			return tea.Batch(t.loadRunningCmd(), requestConfirm(t.forceQuitConfirm(forcePlan, msg.result)))
		}
		return t.loadRunningCmd()

	case runningQuitPlanMsg:
		t.busy = false
		if msg.err != nil {
			prefix := "quit plan failed: "
			if msg.plan.Skipped != nil || errors.Is(msg.err, running.ErrLockedTarget) || errors.Is(msg.err, running.ErrProtectedTarget) {
				prefix = "quit blocked: "
			}
			t.status = prefix + msg.err.Error()
			t.statusErr = true
			return nil
		}
		plan := msg.plan
		if plan.Skipped != nil {
			detail := string(plan.Skipped.Reason)
			if plan.Skipped.Detail != "" {
				detail += ": " + plan.Skipped.Detail
			}
			t.status = "quit blocked: " + detail
			t.statusErr = true
			return nil
		}
		if !plan.Supported {
			diag := strings.TrimSpace(plan.Diagnostic)
			if diag == "" {
				diag = "not supported on this platform"
			}
			t.status = "Running apps unavailable: " + diag
			t.statusErr = true
			return nil
		}
		return requestConfirm(t.quitConfirm(plan, msg.app))

	case runningQuitExecReqMsg:
		return t.executeQuitCmd(msg.plan)

	case runningQuitDoneMsg:
		t.busy = false
		if msg.err != nil {
			t.status = "quit failed: " + msg.err.Error()
			t.statusErr = true
			return nil
		}
		t.status, t.statusErr = quitResultStatus(msg.app, msg.result)
		return t.loadRunningCmd()

	case tea.KeyPressMsg:
		return t.handleKey(msg)
	}
	return nil
}

func (t *appsTab) executeUninstallCmd(plan *apps.UninstallPlan) tea.Cmd {
	if plan == nil {
		return nil
	}
	execCtx, done, ok := t.exec.start()
	if !ok {
		return nil
	}
	t.busy = true
	t.status = "Uninstalling…"
	t.statusErr = false
	var stHandle *store.Store
	if s, ok := t.opts.Store.(*store.Store); ok {
		stHandle = s
	}
	opts := apps.UninstallOptions{
		HomeDir:  t.opts.HomeDir,
		TrashDir: t.opts.TrashDir,
		DryRun:   false,
		Now:      t.opts.Now,
		Store:    stHandle,
	}
	return func() tea.Msg {
		defer done()
		rep, err := apps.ExecuteUninstall(execCtx, plan, opts)
		if err != nil {
			t.exec.recordError(executionShutdownError(err))
		}
		return appUninstallDoneMsg{report: rep, err: err}
	}
}

func (t *appsTab) runningUnavailable() bool {
	if t.opts.Running != nil {
		return false
	}
	t.status = "Running service unavailable"
	t.statusErr = true
	return true
}

func sweepSkipCounts(skipped []running.SkippedApp) (locked, protected, other int) {
	for _, sk := range skipped {
		switch sk.Reason {
		case running.SkipLocked:
			locked++
		case running.SkipProtected:
			protected++
		default:
			other++
		}
	}
	return locked, protected, other
}

func runningSweepTargetLine(app running.App) string {
	return fmt.Sprintf("%s (PID %d) · %s · CPU %.1f%% · %d proc(s)",
		runningAppLabel(app), app.PID, formatBytes(app.RSSBytes), app.CPUPercent, runningProcessCount(app))
}

func (t *appsTab) sweepConfirm(plan running.SweepPlan, locked, protected, other int) confirmRequestMsg {
	var estimated int64
	for _, app := range plan.Targets {
		estimated += app.RSSBytes
	}
	summary := []string{
		fmt.Sprintf("Targets: %d unlocked app(s) · Estimated release: %s", len(plan.Targets), formatBytes(estimated)),
		fmt.Sprintf("Skipped: %d locked · %d system/protected", locked, protected),
	}
	if other > 0 {
		summary = append(summary, fmt.Sprintf("Other skipped: %d (non-foreground/invalid)", other))
	}
	lines := []string{"Apps to quit:"}
	for _, app := range plan.Targets {
		lines = append(lines, "  - "+runningSweepTargetLine(app))
	}
	if locked > 0 || protected > 0 {
		lines = append(lines, "", "Skipped:")
		for _, sk := range plan.Skipped {
			switch sk.Reason {
			case running.SkipLocked:
				lines = append(lines, fmt.Sprintf("  · locked: %s (PID %d)", runningAppLabel(sk.App), sk.App.PID))
			case running.SkipProtected:
				reason := firstNonEmpty(sk.Detail, sk.App.ProtectReason, "protected")
				lines = append(lines, fmt.Sprintf("  · system/protected: %s (PID %d) — %s", runningAppLabel(sk.App), sk.App.PID, reason))
			}
		}
	}
	return confirmRequestMsg{
		title:        "Sweep unlocked running apps",
		summary:      summary,
		lines:        lines,
		confirmLabel: fmt.Sprintf("Sweep %d app(s)", len(plan.Targets)),
		danger:       true,
		action: func() tea.Msg {
			return runningSweepExecReqMsg{plan: plan, force: false}
		},
	}
}

func summarizeSweepDone(plan running.SweepPlan, result running.SweepResult, force bool, now func() time.Time) (string, []running.App, running.SweepPlan) {
	targetByPID := make(map[int]running.App, len(plan.Targets))
	for _, app := range plan.Targets {
		targetByPID[app.PID] = app
	}
	var terminated, forceQuit, alreadyExited, needsAttention, skipped, failed int
	var stuck []running.App
	var released int64
	for _, res := range result.Results {
		switch res.Status {
		case running.TerminateTerminated:
			terminated++
		case running.TerminateForceQuit:
			forceQuit++
		case running.TerminateAlreadyExited:
			alreadyExited++
		case running.TerminateNeedsAttention:
			needsAttention++
			app, ok := targetByPID[res.PID]
			if !ok {
				app = running.App{PID: res.PID, LockKey: res.LockKey, Name: fmt.Sprintf("PID %d", res.PID)}
			}
			stuck = append(stuck, app)
		case running.TerminateSkipped:
			skipped++
		default:
			failed++
		}
		if res.Status == running.TerminateTerminated || res.Status == running.TerminateForceQuit {
			if app, ok := targetByPID[res.PID]; ok {
				released += app.RSSBytes
			}
		}
	}
	verb := "Sweep"
	if force {
		verb = "Force quit"
	}
	summary := fmt.Sprintf("%s complete — %d quit", verb, terminated+forceQuit)
	if alreadyExited > 0 {
		summary += fmt.Sprintf(", %d already exited", alreadyExited)
	}
	if needsAttention > 0 {
		summary += fmt.Sprintf(", %d needs attention", needsAttention)
	}
	if skipped > 0 {
		summary += fmt.Sprintf(", %d skipped", skipped)
	}
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
	}
	if released > 0 {
		summary += fmt.Sprintf(" · ~%s released", formatBytes(released))
	}
	forcePlan := plan
	if len(stuck) > 0 {
		forcePlan.Force = true
		forcePlan.Targets = append([]running.App(nil), stuck...)
		forcePlan.Skipped = nil
		forcePlan.Timeout = 0
		if now != nil {
			forcePlan.GeneratedAt = now().UTC()
		}
	}
	if force {
		stuck = nil
	}
	return summary, stuck, forcePlan
}

func (t *appsTab) forceQuitConfirm(plan running.SweepPlan, result running.SweepResult) confirmRequestMsg {
	details := make(map[int]string, len(result.Results))
	for _, res := range result.Results {
		if res.Detail != "" {
			details[res.PID] = res.Detail
		}
	}
	lines := []string{"Stuck apps (graceful quit timed out):"}
	for _, app := range plan.Targets {
		line := fmt.Sprintf("  - %s · PID %d · %s", runningAppLabel(app), app.PID, formatBytes(app.RSSBytes))
		if detail := details[app.PID]; detail != "" {
			line += " · " + detail
		}
		lines = append(lines, line)
	}
	return confirmRequestMsg{
		title:        "Force quit stuck apps",
		summary:      []string{fmt.Sprintf("Force Quit: %d app(s) did not quit gracefully", len(plan.Targets))},
		warning:      []string{"Force Quit sends SIGKILL to this batch only; unsaved data may be lost."},
		lines:        lines,
		confirmLabel: "Force Quit",
		danger:       true,
		action: func() tea.Msg {
			return runningSweepExecReqMsg{plan: plan, force: true}
		},
	}
}

func (t *appsTab) quitConfirm(plan running.QuitPlan, fallbackApp running.App) confirmRequestMsg {
	target := plan.Target
	if target.PID == 0 {
		target = fallbackApp
	}
	plan.Target = target
	lockState := "unlocked"
	if target.Locked {
		lockState = "locked"
	}
	protState := "none"
	if target.Protected {
		protState = firstNonEmpty(target.ProtectReason, "protected")
	}
	return confirmRequestMsg{
		title: "Quit " + runningAppLabel(target),
		summary: []string{
			fmt.Sprintf("Target: %s (PID %d) · estimated release %s", runningAppLabel(target), target.PID, formatBytes(target.RSSBytes)),
			fmt.Sprintf("Memory: %s · CPU: %.1f%% · Processes: %d", formatBytes(target.RSSBytes), target.CPUPercent, runningProcessCount(target)),
		},
		lines: []string{
			"Bundle: " + firstNonEmpty(target.BundleID),
			"Path: " + firstNonEmpty(target.BundlePath, target.ExecPath),
			"Lock: " + lockState + " · Protection: " + protState,
		},
		confirmLabel: "Quit",
		danger:       true,
		action: func() tea.Msg {
			return runningQuitExecReqMsg{plan: plan}
		},
	}
}

func quitResultStatus(app running.App, res running.TerminateResult) (string, bool) {
	pid := res.PID
	if pid == 0 {
		pid = app.PID
	}
	target := fmt.Sprintf("%s (PID %d)", runningAppLabel(app), pid)
	detail := ""
	if strings.TrimSpace(res.Detail) != "" {
		detail = " — " + res.Detail
	}
	switch res.Status {
	case running.TerminateTerminated:
		return "Quit " + target + ": terminated" + detail, false
	case running.TerminateForceQuit:
		return "Quit " + target + ": force quit" + detail, false
	case running.TerminateAlreadyExited:
		return "Quit " + target + ": already exited" + detail, false
	case running.TerminateNeedsAttention:
		return "Quit " + target + ": needs attention" + detail, false
	case running.TerminateFailed, running.TerminateSkipped:
		return "Quit " + target + ": " + string(res.Status) + detail, true
	default:
		return fmt.Sprintf("Quit %s: %s%s", target, res.Status, detail), false
	}
}

func (t *appsTab) toggleLockSelected() tea.Cmd {
	if t.runningUnavailable() {
		return nil
	}
	app, ok := t.selectedRunningApp()
	if !ok || t.busy {
		return nil
	}
	if app.Protected {
		reason := strings.TrimSpace(app.ProtectReason)
		if reason == "" {
			reason = "system protection"
		}
		t.status = fmt.Sprintf("Protected: no lock needed; cannot unlock %s (%s)", runningAppLabel(app), reason)
		t.statusErr = false
		return nil
	}
	execCtx, done, ok := t.exec.start()
	if !ok {
		return nil
	}
	t.busy = true
	locking := !app.Locked
	if locking {
		t.status = "Locking " + runningAppLabel(app) + "…"
	} else {
		t.status = "Unlocking " + runningAppLabel(app) + "…"
	}
	t.statusErr = false
	svc := t.opts.Running
	return func() tea.Msg {
		defer done()
		var err error
		if locking {
			_, err = svc.Lock(execCtx, app)
		} else {
			err = svc.Unlock(execCtx, app.LockKey)
		}
		return runningLockDoneMsg{app: app, lock: locking, err: err}
	}
}

func (t *appsTab) lockAllRunning() tea.Cmd {
	if t.runningUnavailable() || t.busy {
		return nil
	}
	execCtx, done, ok := t.exec.start()
	if !ok {
		return nil
	}
	t.busy = true
	t.status = "Locking all unlocked Foreground apps…"
	t.statusErr = false
	svc := t.opts.Running
	return func() tea.Msg {
		defer done()
		locks, err := svc.LockAllCurrent(execCtx, nil)
		return runningLockAllDoneMsg{locks: locks, err: err}
	}
}

func (t *appsTab) beginSweep() tea.Cmd {
	if t.runningUnavailable() || t.busy || t.runLoading {
		return nil
	}
	execCtx, done, ok := t.exec.start()
	if !ok {
		return nil
	}
	t.busy = true
	t.status = "Planning sweep for unlocked apps…"
	t.statusErr = false
	svc := t.opts.Running
	return func() tea.Msg {
		defer done()
		plan, err := svc.PlanSweep(execCtx, running.SweepOptions{})
		return runningSweepPlanMsg{plan: plan, err: err}
	}
}

func (t *appsTab) executeSweepCmd(plan running.SweepPlan, force bool) tea.Cmd {
	if t.runningUnavailable() {
		return nil
	}
	execCtx, done, ok := t.exec.start()
	if !ok {
		return nil
	}
	t.busy = true
	if force {
		t.status = "Force quitting stuck apps…"
	} else {
		t.status = "Sweeping unlocked apps…"
	}
	t.statusErr = false
	svc := t.opts.Running
	return func() tea.Msg {
		defer done()
		result, err := svc.ExecuteSweep(execCtx, plan)
		return runningSweepDoneMsg{plan: plan, force: force, result: result, err: err}
	}
}

func (t *appsTab) beginQuitSelected() tea.Cmd {
	if t.runningUnavailable() || t.busy {
		return nil
	}
	app, ok := t.selectedRunningApp()
	if !ok {
		return nil
	}
	t.busy = true
	t.status = "Planning quit for " + runningAppLabel(app) + "…"
	t.statusErr = false
	ctx := t.ctx
	svc := t.opts.Running
	return func() tea.Msg {
		plan, err := svc.PlanQuit(ctx, app, running.QuitOptions{})
		return runningQuitPlanMsg{plan: plan, app: app, err: err}
	}
}

func (t *appsTab) executeQuitCmd(plan running.QuitPlan) tea.Cmd {
	if t.runningUnavailable() {
		return nil
	}
	execCtx, done, ok := t.exec.start()
	if !ok {
		return nil
	}
	t.busy = true
	t.status = "Quitting " + runningAppLabel(plan.Target) + "…"
	t.statusErr = false
	svc := t.opts.Running
	return func() tea.Msg {
		defer done()
		result, err := svc.ExecuteQuit(execCtx, plan)
		return runningQuitDoneMsg{app: plan.Target, result: result, err: err}
	}
}

func (t *appsTab) toggleMode() tea.Cmd {
	t.searchOn = false
	t.searchStr = ""
	t.status = ""
	t.statusErr = false
	if t.mode == appsModeInstalled {
		t.mode = appsModeRunning
		t.runCursor = 0
		t.runScroll = 0
		if t.runningUnavailable() {
			return nil
		}
		if !t.runLoaded && !t.runLoading {
			return t.loadRunningCmd()
		}
		return nil
	}
	t.mode = appsModeInstalled
	t.cursor = 0
	t.scroll = 0
	return nil
}

func (t *appsTab) handleRunningKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		t.runCursor--
		t.clampRunning()
	case "down", "j":
		t.runCursor++
		t.clampRunning()
	case "pgup", "ctrl+u":
		step := t.rows - 1
		if step < 1 {
			step = 10
		}
		t.runCursor -= step
		t.clampRunning()
	case "pgdown", "ctrl+d":
		step := t.rows - 1
		if step < 1 {
			step = 10
		}
		t.runCursor += step
		t.clampRunning()
	case "home":
		t.runCursor = 0
		t.clampRunning()
	case "end":
		t.runCursor = len(t.runningVisible()) - 1
		t.clampRunning()
	case "/":
		t.searchOn = true
	case "r":
		if !t.runLoading && !t.busy {
			if t.runningUnavailable() {
				return nil
			}
			t.status = ""
			t.statusErr = false
			return t.loadRunningCmd()
		}
	case "m":
		return t.toggleMode()
	case "space", "l":
		return t.toggleLockSelected()
	case "L":
		return t.lockAllRunning()
	case "S":
		return t.beginSweep()
	case "x":
		return t.beginQuitSelected()
	}
	return nil
}

func (t *appsTab) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	if t.searchOn {
		key := msg.String()
		resetSearchCursor := func() {
			t.cursor = 0
			t.scroll = 0
			t.runCursor = 0
			t.runScroll = 0
		}
		switch key {
		case "esc":
			t.searchOn = false
			t.searchStr = ""
			resetSearchCursor()
		case "enter":
			t.searchOn = false
		case "backspace", "ctrl+h":
			runes := []rune(t.searchStr)
			if len(runes) > 0 {
				t.searchStr = string(runes[:len(runes)-1])
				resetSearchCursor()
			}
		case "ctrl+u":
			t.searchStr = ""
			resetSearchCursor()
		default:
			if text := keyInputText(msg, key); text != "" {
				t.searchStr += text
				resetSearchCursor()
			}
		}
		return nil
	}
	if t.mode == appsModeRunning {
		return t.handleRunningKey(msg)
	}

	switch msg.String() {
	case "up", "k":
		t.cursor--
		t.clamp()
	case "down", "j":
		t.cursor++
		t.clamp()
	case "pgup", "ctrl+u":
		step := t.rows - 1
		if step < 1 {
			step = 10
		}
		t.cursor -= step
		t.clamp()
	case "pgdown", "ctrl+d":
		step := t.rows - 1
		if step < 1 {
			step = 10
		}
		t.cursor += step
		t.clamp()
	case "home":
		t.cursor = 0
		t.clamp()
	case "end":
		t.cursor = len(t.visible()) - 1
		t.clamp()
	case "f":
		t.kindIdx = (t.kindIdx + 1) % len(appsKindFilters)
		t.cursor = 0
		t.scroll = 0
	case "s":
		t.sortIdx = (t.sortIdx + 1) % len(appsSortModes)
		t.cursor = 0
		t.scroll = 0
	case "/":
		t.searchOn = true
	case "r":
		if !t.loading && !t.busy {
			return t.loadCmd()
		}
	case "m":
		return t.toggleMode()
	case "enter", "d":
		if it, ok := t.selectedItem(); ok && !t.busy {
			t.busy = true
			t.status = "Inspecting " + it.Name + "…"
			t.statusErr = false
			ctx := t.ctx
			opts := apps.DiscoverOptions{HomeDir: t.opts.HomeDir, Now: t.opts.Now}
			id := it.ID
			return func() tea.Msg {
				item, _, err := apps.Inspect(ctx, id, opts)
				return appInspectedMsg{item: item, err: err}
			}
		}
	case "x":
		if it, ok := t.selectedItem(); ok && !t.busy {
			t.busy = true
			t.status = "Planning uninstall for " + it.Name + "…"
			t.statusErr = false
			ctx := t.ctx
			opts := apps.UninstallOptions{
				HomeDir:  t.opts.HomeDir,
				TrashDir: t.opts.TrashDir,
				DryRun:   true,
				Now:      t.opts.Now,
			}
			id := it.ID
			return func() tea.Msg {
				plan, err := apps.PlanUninstall(ctx, []string{id}, opts)
				return appUninstallPlanMsg{plan: plan, err: err}
			}
		}
	}
	return nil
}

func (t *appsTab) Draw(scr uv.ScreenBuffer, area uv.Rectangle) {
	if area.Dx() <= 0 || area.Dy() <= 0 {
		return
	}
	if t.mode == appsModeRunning {
		t.drawRunning(scr, area)
		return
	}
	t.drawInstalled(scr, area)
}

func (t *appsTab) drawStatusLine(scr uv.ScreenBuffer, x, y, w int) {
	if t.searchOn || t.searchStr != "" {
		prefix := "search: "
		if t.searchOn {
			prefix = "/ "
		}
		drawLine(scr, x, y, w, t.th.section.Render(truncate(prefix+t.searchStr, w)))
	} else if t.status != "" {
		st := t.th.muted
		if t.statusErr {
			st = t.th.danger
		}
		drawLine(scr, x, y, w, st.Render(truncate(t.status, w)))
	}
}

func (t *appsTab) drawRunning(scr uv.ScreenBuffer, area uv.Rectangle) {
	x, y, w := area.Min.X, area.Min.Y, area.Dx()
	vis := t.runningVisible()
	var totalBytes int64
	var totalCPU float64
	totalProcs := 0
	for _, app := range vis {
		totalBytes += app.RSSBytes
		totalCPU += app.CPUPercent
		totalProcs += runningProcessCount(app)
	}
	hdr := fmt.Sprintf("Apps — Running · %d foreground · %s · CPU %.1f%% · %d procs · m switch to Installed",
		len(vis), formatBytes(totalBytes), totalCPU, totalProcs)
	if t.runLoading {
		hdr += " (loading…)"
	}
	drawLine(scr, x, y, w, t.th.section.Render(truncate(hdr, w)))
	y++

	if y < area.Max.Y {
		t.drawStatusLine(scr, x, y, w)
		y++
	}

	if y < area.Max.Y {
		col := fmt.Sprintf("  %10s  %6s  %5s  %7s  %s", "MEMORY", "CPU%", "PROCS", "PID", "APP / STATE")
		drawLine(scr, x, y, w, t.th.colHeader.Render(truncate(col, w)))
		y++
	}

	t.rows = area.Max.Y - y
	if t.rows < 1 {
		return
	}
	t.clampRunning()

	if len(vis) == 0 {
		msg := "No Foreground running apps."
		switch {
		case t.opts.Running == nil:
			msg = "Running service unavailable."
		case t.runErr != nil:
			msg = "Running scan failed: " + t.runErr.Error()
		case t.runLoading && !t.runLoaded:
			msg = "Scanning running apps…"
		case t.runLoaded && !t.runResult.Supported:
			diag := strings.TrimSpace(t.runResult.Diagnostic)
			if diag == "" {
				diag = "not supported on this platform"
			}
			msg = "Running apps unavailable: " + diag
		case t.searchStr != "":
			msg = "No matching running apps."
		}
		drawLine(scr, x, y, w, t.th.muted.Render(truncate("  "+msg, w)))
		return
	}

	end := t.runScroll + t.rows
	if end > len(vis) {
		end = len(vis)
	}
	for i := t.runScroll; i < end; i++ {
		app := vis[i]
		if i == t.runCursor {
			var tags []string
			if app.Locked {
				tags = append(tags, "LOCKED")
			}
			if app.Protected {
				tags = append(tags, "PROTECTED")
			}
			if app.Hidden {
				tags = append(tags, "HIDDEN")
			}
			nameCol := runningAppLabel(app)
			if len(tags) > 0 {
				nameCol += "  [" + strings.Join(tags, ", ") + "]"
			}
			line := fmt.Sprintf("▸ %10s  %5.1f%%  %5d  %7d  %s",
				formatBytes(app.RSSBytes), app.CPUPercent, runningProcessCount(app), app.PID, nameCol)
			drawLine(scr, x, y+(i-t.runScroll), w, t.th.cursor.Render(padRight(truncate(line, w), w)))
			continue
		}
		var tags []string
		if app.Locked {
			tags = append(tags, t.th.success.Render("LOCKED"))
		}
		if app.Protected {
			tags = append(tags, t.th.warning.Render("PROTECTED"))
		}
		if app.Hidden {
			tags = append(tags, t.th.muted.Render("HIDDEN"))
		}
		nameCol := runningAppLabel(app)
		if len(tags) > 0 {
			nameCol += "  " + t.th.muted.Render("[") + strings.Join(tags, t.th.muted.Render(", ")) + t.th.muted.Render("]")
		}
		line := fmt.Sprintf("  %s  %s  %s  %s  %s",
			t.th.header.Render(fmt.Sprintf("%10s", formatBytes(app.RSSBytes))),
			t.th.muted.Render(fmt.Sprintf("%5.1f%%", app.CPUPercent)),
			t.th.muted.Render(fmt.Sprintf("%5d", runningProcessCount(app))),
			t.th.muted.Render(fmt.Sprintf("%7d", app.PID)),
			nameCol,
		)
		drawLine(scr, x, y+(i-t.runScroll), w, truncate(line, w))
	}
}

func (t *appsTab) drawInstalled(scr uv.ScreenBuffer, area uv.Rectangle) {
	x, y, w := area.Min.X, area.Min.Y, area.Dx()
	vis := t.visible()
	var totalBytes int64
	for _, it := range vis {
		totalBytes += it.TotalBytes
	}

	hdr := fmt.Sprintf("Apps — Installed · %d items · %s · kind:%s · sort:%s · m switch to Running",
		len(vis), formatBytes(totalBytes), appsKindFilters[t.kindIdx], appsSortModes[t.sortIdx])
	if t.loading {
		hdr += " (loading…)"
	}
	drawLine(scr, x, y, w, t.th.section.Render(truncate(hdr, w)))
	y++

	if y < area.Max.Y {
		t.drawStatusLine(scr, x, y, w)
		y++
	}

	if y < area.Max.Y {
		col := fmt.Sprintf("  %10s  %-9s  %-12s  %-10s  %s", "SIZE", "LAST USED", "KIND", "MANAGER", "NAME")
		drawLine(scr, x, y, w, t.th.colHeader.Render(truncate(col, w)))
		y++
	}

	t.rows = area.Max.Y - y
	if t.rows < 1 {
		return
	}
	t.clamp()

	if len(vis) == 0 {
		msg := "No matching items."
		if t.loading {
			msg = "Scanning installed apps, Homebrew, toolchains, and CLIs…"
		}
		drawLine(scr, x, y, w, t.th.muted.Render(truncate("  "+msg, w)))
		return
	}

	now := t.opts.Now()
	end := t.scroll + t.rows
	if end > len(vis) {
		end = len(vis)
	}
	for i := t.scroll; i < end; i++ {
		it := vis[i]
		if i == t.cursor {
			var tags []string
			if it.Running {
				tags = append(tags, "running")
			} else if it.Active {
				tags = append(tags, "active")
			}
			if it.BrewCask != "" && it.Kind == apps.KindApp {
				tags = append(tags, "brew:"+it.BrewCask)
			}
			if len(it.RequiredBy) > 0 {
				tags = append(tags, fmt.Sprintf("req:%d", len(it.RequiredBy)))
			}
			if it.Protected {
				tags = append(tags, "protected")
			}
			nameCol := it.Name
			if it.Version != "" {
				nameCol += " " + it.Version
			}
			if len(tags) > 0 {
				nameCol += "  [" + strings.Join(tags, ", ") + "]"
			}
			line := fmt.Sprintf("▸ %10s  %-9s  %-12s  %-10s  %s",
				formatBytes(it.TotalBytes),
				formatAppLastUsed(it.LastUsedAt, now),
				string(it.Kind),
				it.Manager,
				nameCol,
			)
			drawLine(scr, x, y+(i-t.scroll), w, t.th.cursor.Render(padRight(truncate(line, w), w)))
			continue
		}
		var tags []string
		if it.Running {
			tags = append(tags, t.th.success.Render("running"))
		} else if it.Active {
			tags = append(tags, t.th.section.Render("active"))
		}
		if it.BrewCask != "" && it.Kind == apps.KindApp {
			tags = append(tags, t.th.muted.Render("brew:"+it.BrewCask))
		}
		if len(it.RequiredBy) > 0 {
			tags = append(tags, t.th.muted.Render(fmt.Sprintf("req:%d", len(it.RequiredBy))))
		}
		if it.Protected {
			tags = append(tags, t.th.warning.Render("protected"))
		}
		nameCol := it.Name
		if it.Version != "" {
			nameCol += " " + t.th.muted.Render(it.Version)
		}
		if len(tags) > 0 {
			nameCol += "  " + t.th.muted.Render("[") + strings.Join(tags, t.th.muted.Render(", ")) + t.th.muted.Render("]")
		}
		line := fmt.Sprintf("  %s  %s  %s  %s  %s",
			t.th.header.Render(fmt.Sprintf("%10s", formatBytes(it.TotalBytes))),
			t.th.muted.Render(fmt.Sprintf("%-9s", formatAppLastUsed(it.LastUsedAt, now))),
			t.th.muted.Render(fmt.Sprintf("%-12s", string(it.Kind))),
			t.th.muted.Render(fmt.Sprintf("%-10s", it.Manager)),
			nameCol,
		)
		drawLine(scr, x, y+(i-t.scroll), w, truncate(line, w))
	}
}

func formatAppLastUsed(t, now time.Time) string {
	if t.IsZero() {
		return "unknown"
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

func formatAppDetailLines(it *apps.SoftwareItem, nowFn func() time.Time) []string {
	now := time.Now()
	if nowFn != nil {
		now = nowFn()
	}
	lines := []string{
		fmt.Sprintf("ID:       %s (%s / %s)", it.ID, it.Kind, it.Manager),
		fmt.Sprintf("Size:     %s (primary %s · associated %s)", formatBytes(it.TotalBytes), formatBytes(it.SizeBytes), formatBytes(it.DataBytes)),
		fmt.Sprintf("LastUsed: %s", formatAppLastUsed(it.LastUsedAt, now)),
	}
	if it.Version != "" {
		lines = append(lines, "Version:  "+it.Version)
	}
	if it.BundleID != "" {
		lines = append(lines, "BundleID: "+it.BundleID)
	}
	if it.BrewCask != "" {
		lines = append(lines, "BrewCask: "+it.BrewCask)
	}
	if it.Path != "" {
		lines = append(lines, "Path:     "+it.Path)
	}
	if it.Protected {
		lines = append(lines, "Protected: "+it.ProtectReason)
	}
	if len(it.RequiredBy) > 0 {
		lines = append(lines, "RequiredBy: "+strings.Join(it.RequiredBy, ", "))
	}
	if it.UninstallHint != "" {
		lines = append(lines, "Uninstall: "+it.UninstallHint)
	}
	if len(it.AssociatedFiles) > 0 {
		lines = append(lines, "", fmt.Sprintf("Associated Files (%d):", len(it.AssociatedFiles)))
		for _, af := range it.AssociatedFiles {
			lines = append(lines, fmt.Sprintf("  %10s  [%-11s]  %s", formatBytes(af.SizeBytes), af.Kind, af.Path))
		}
	}
	return lines
}
