package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/lidessen/ddup/internal/apps"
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
	if t.loaded || t.loading {
		return nil
	}
	return t.loadCmd()
}

func (t *appsTab) KeyHints() string {
	return "↑↓ move · enter/d info · x uninstall · f kind · s sort · / search · r refresh"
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

func (t *appsTab) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	if t.searchOn {
		key := msg.String()
		switch key {
		case "esc":
			t.searchOn = false
			t.searchStr = ""
			t.cursor = 0
			t.scroll = 0
		case "enter":
			t.searchOn = false
		case "backspace", "ctrl+h":
			runes := []rune(t.searchStr)
			if len(runes) > 0 {
				t.searchStr = string(runes[:len(runes)-1])
				t.cursor = 0
				t.scroll = 0
			}
		case "ctrl+u":
			t.searchStr = ""
			t.cursor = 0
			t.scroll = 0
		default:
			if text := keyInputText(msg, key); text != "" {
				t.searchStr += text
				t.cursor = 0
				t.scroll = 0
			}
		}
		return nil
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
	x, y, w := area.Min.X, area.Min.Y, area.Dx()
	vis := t.visible()
	var totalBytes int64
	for _, it := range vis {
		totalBytes += it.TotalBytes
	}

	hdr := fmt.Sprintf("Apps — %d items · %s · kind:%s · sort:%s",
		len(vis), formatBytes(totalBytes), appsKindFilters[t.kindIdx], appsSortModes[t.sortIdx])
	if t.loading {
		hdr += " (loading…)"
	}
	drawLine(scr, x, y, w, t.th.section.Render(truncate(hdr, w)))
	y++

	if y < area.Max.Y {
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
