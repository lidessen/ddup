package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

func cleanupTab(m *Model) *mutationTab {
	return m.tabs[tabCleanup].(*mutationTab)
}

func upgradesTab(m *Model) *mutationTab {
	return m.tabs[tabUpgrades].(*mutationTab)
}

func TestCleanupScanSelectionAndDetail(t *testing.T) {
	eng := &fakeEngine{scanFn: func(_ context.Context, req engine.ScanRequest) (*engine.ScanReport, error) {
		return sampleScanReport(), nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	tab := cleanupTab(m)

	if len(tab.entries) != 3 {
		t.Fatalf("cleanup entries = %d, want 3", len(tab.entries))
	}
	if tab.selected["cache"] != true || tab.selected["logs"] != true || tab.selected["big"] != false {
		t.Fatalf("initial selection = %+v", tab.selected)
	}

	// Planning before a scan is rejected with a helpful status.
	press(m, "p")
	if !tab.statusErr || !strings.Contains(tab.status, "Scan first") {
		t.Fatalf("pre-scan plan status = %q (err=%v)", tab.status, tab.statusErr)
	}

	// r runs a scan over the kind using the shared engine.
	cmd := press(m, "r")
	if cmd == nil {
		t.Fatal("scan command is nil")
	}
	pump(t, m, cmd)
	scans := eng.scans()
	if len(scans) != 1 {
		t.Fatalf("scan calls = %d, want 1", len(scans))
	}
	if scans[0].Kind != registry.KindCleanup || !scans[0].IncludeDisabled || !scans[0].UseCache {
		t.Fatalf("scan request = %+v", scans[0])
	}
	if tab.scanReport == nil || tab.scanning {
		t.Fatalf("scan state report=%v scanning=%v", tab.scanReport, tab.scanning)
	}
	if !strings.Contains(tab.status, "Scan complete") {
		t.Fatalf("status = %q", tab.status)
	}

	view := plainView(m)
	for _, want := range []string{
		"Cleanup — 3 entries · 2 selected",
		"scan: 3 items · 7.0 KB",
		"SEL", "RISK", "ID", "NAME", "ITEMS", "SIZE", "SCAN",
		"cache", "User Caches", "logs", "Old Logs", "big", "Dangerous Cleanup",
		"scanned", "skipped",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("cleanup view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Homebrew Outdated") || strings.Contains(view, "Global npm") {
		t.Fatalf("cleanup tab leaked upgrade entries:\n%s", view)
	}
	assertViewFits(t, m)

	// Entries are sorted by ID: big (disabled), cache, logs.
	if tab.entries[0].ID != "big" || tab.entries[1].ID != "cache" || tab.entries[2].ID != "logs" {
		t.Fatalf("entries not sorted by ID: %v", []string{tab.entries[0].ID, tab.entries[1].ID, tab.entries[2].ID})
	}

	// Selection toggles: space selects the disabled cursor entry first.
	press(m, "space")
	if !tab.selected["big"] || tab.selectedCount() != 3 {
		t.Fatalf("space did not select cursor entry: %+v", tab.selected)
	}
	if !strings.Contains(plainView(m), "Cleanup — 3 entries · 3 selected") {
		t.Fatalf("selection count did not update:\n%s", plainView(m))
	}
	// 'a' on Cleanup selects ONLY safe entries and clears caution/destructive.
	press(m, "a")
	if !tab.selected["cache"] || tab.selected["logs"] || tab.selected["big"] || tab.selectedCount() != 1 {
		t.Fatalf("a did not select safe-only entries: %+v", tab.selected)
	}
	if !strings.Contains(tab.status, "safe") {
		t.Fatalf("safe-only selection status = %q", tab.status)
	}
	// Pressing 'a' repeatedly keeps the same safe-only invariant.
	press(m, "a")
	if !tab.selected["cache"] || tab.selected["logs"] || tab.selected["big"] || tab.selectedCount() != 1 {
		t.Fatalf("second a changed safe-only selection: %+v", tab.selected)
	}
	press(m, "down") // cursor on cache
	if tab.cursor != 1 {
		t.Fatalf("down cursor = %d, want 1", tab.cursor)
	}
	press(m, "space")
	if tab.selected["cache"] || tab.selectedCount() != 0 {
		t.Fatalf("space did not deselect cache: %+v", tab.selected)
	}
	if !strings.Contains(plainView(m), "Cleanup — 3 entries · 0 selected") {
		t.Fatalf("selection count did not update after deselect:\n%s", plainView(m))
	}

	// Cursor navigation.
	press(m, "end")
	if tab.cursor != 2 {
		t.Fatalf("end cursor = %d, want 2", tab.cursor)
	}
	press(m, "down")
	if tab.cursor != 2 {
		t.Fatalf("cursor exceeded last entry: %d", tab.cursor)
	}
	press(m, "home")
	if tab.cursor != 0 {
		t.Fatalf("home cursor = %d, want 0", tab.cursor)
	}
	press(m, "up")
	if tab.cursor != 0 {
		t.Fatalf("up cursor = %d, want 0", tab.cursor)
	}
	press(m, "down") // cursor on cache
	if tab.cursor != 1 {
		t.Fatalf("cursor = %d, want 1", tab.cursor)
	}

	// 'd' opens the item detail modal with the scan outcome.
	cmd = press(m, "d")
	if cmd == nil {
		t.Fatal("d returned nil command")
	}
	msg, ok := cmd().(detailRequestMsg)
	if !ok {
		t.Fatalf("d returned %T, want detailRequestMsg", cmd())
	}
	if !strings.Contains(msg.title, "cache") {
		t.Fatalf("detail title = %q", msg.title)
	}
	send(m, msg)
	if m.dialog == nil {
		t.Fatal("detail dialog not opened")
	}
	view = plainView(m)
	for _, want := range []string{"User Caches", "Clear regenerable user caches", "Status: scanned", "~/Library/Caches/go-build", "6.0 KB"} {
		if !strings.Contains(view, want) {
			t.Errorf("detail dialog missing %q:\n%s", want, view)
		}
	}
	press(m, "esc")
	if m.dialog != nil {
		t.Fatal("esc did not close detail dialog")
	}
	// 'i' is an alias for the item detail modal.
	cmd = press(m, "i")
	if cmd == nil {
		t.Fatal("i returned nil command")
	}
	msg, ok = cmd().(detailRequestMsg)
	if !ok || !strings.Contains(msg.title, "cache") {
		t.Fatalf("i returned %T title=%q", msg, msg.title)
	}
}

func TestUpgradesTabIsIndependentOfCleanup(t *testing.T) {
	eng := &fakeEngine{scanFn: func(_ context.Context, req engine.ScanRequest) (*engine.ScanReport, error) {
		if req.Kind != registry.KindUpgrade {
			t.Errorf("upgrade scan kind = %q", req.Kind)
		}
		entries := sampleEntries()
		report := &engine.ScanReport{OS: "darwin"}
		for _, e := range entries {
			if e.Kind != registry.KindUpgrade {
				continue
			}
			report.Entries = append(report.Entries, engine.EntryScan{
				Entry:  e,
				Status: engine.ScanStatusScanned,
				Result: &primitives.ScanResult{
					EntryID:    e.ID,
					Items:      []primitives.Item{{ID: "i1", Target: "~/" + e.ID, Kind: e.Kind, Bytes: 42}},
					TotalBytes: 42,
				},
			})
		}
		return report, nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "3")
	tab := upgradesTab(m)
	if len(tab.entries) != 2 {
		t.Fatalf("upgrade entries = %d, want 2", len(tab.entries))
	}
	pump(t, m, press(m, "r"))
	view := plainView(m)
	if !strings.Contains(view, "Upgrades — 2 entries") || !strings.Contains(view, "Homebrew Outdated") {
		t.Fatalf("upgrades view:\n%s", view)
	}
	// A cleanup scan result message must not mutate the upgrades tab.
	cleanupMsg := scanResultMsg{kind: registry.KindCleanup, report: sampleScanReport()}
	if cmd := upgradesTab(m).Update(cleanupMsg); cmd != nil {
		t.Fatal("upgrades tab reacted to cleanup scan result")
	}
	if upgradesTab(m).scanReport == nil || cleanupTab(m).scanReport != nil {
		t.Fatal("scan results crossed tabs")
	}
}

func TestMutationPlanPreview(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
		planFn: func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
			return samplePlan(req.DryRun), nil
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	pump(t, m, press(m, "r"))

	pump(t, m, press(m, "p"))
	plans := eng.plans()
	if len(plans) != 1 {
		t.Fatalf("plan calls = %d, want 1", len(plans))
	}
	if !plans[0].DryRun {
		t.Fatal("preview plan request must be DryRun")
	}
	if strings.Join(plans[0].EntryIDs, ",") != "cache,logs" {
		t.Fatalf("plan EntryIDs = %v, want [cache logs]", plans[0].EntryIDs)
	}
	dd, ok := m.dialog.(*detailDialog)
	if !ok {
		t.Fatalf("plan preview dialog = %T, want *detailDialog", m.dialog)
	}
	view := plainView(m)
	if !strings.Contains(view, "Cleanup plan (dry run)") {
		t.Fatalf("plan dialog title missing:\n%s", view)
	}
	for _, want := range []string{"Dry run: yes", "cache", "User Caches", "would run", "6.0 KB"} {
		if !strings.Contains(view, want) {
			t.Errorf("plan preview missing %q:\n%s", want, view)
		}
	}
	if dd.title == "" {
		t.Fatal("detail dialog title empty")
	}

	// Zero selection blocks planning.
	press(m, "esc")
	tab := cleanupTab(m)
	tab.selected = map[string]bool{}
	before := len(eng.plans())
	if cmd := press(m, "p"); cmd != nil {
		t.Fatal("plan command returned with no selection")
	}
	if len(eng.plans()) != before {
		t.Fatal("engine Plan called with no selection")
	}
	if !tab.statusErr || !strings.Contains(tab.status, "Select at least one entry") {
		t.Fatalf("empty selection status = %q", tab.status)
	}

	// Plan errors surface in the status line.
	eng.planFn = func(*engine.ScanReport, engine.PlanRequest) (*engine.Plan, error) {
		return nil, errors.New("plan boom")
	}
	tab.selected["cache"] = true
	pump(t, m, press(m, "p"))
	if !tab.statusErr || !strings.Contains(tab.status, "plan failed: plan boom") {
		t.Fatalf("plan error status = %q", tab.status)
	}

	// Missing engine is reported cleanly.
	press(m, "esc")
	m2 := newTestModel(t, Options{Entries: sampleEntries()})
	press(m2, "2")
	press(m2, "p")
	tab2 := cleanupTab(m2)
	if !tab2.statusErr || !strings.Contains(tab2.status, "engine unavailable") {
		t.Fatalf("nil engine status = %q", tab2.status)
	}
}

func TestCleanupExecuteConfirmAndStreamingLogs(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
		planFn: func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
			return samplePlan(req.DryRun), nil
		},
	}
	eng.executeFn = func(_ context.Context, plan *engine.Plan, req engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		base := time.Unix(1000, 0).UTC()
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressStarted, Total: 1, Timestamp: base})
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressEntryStarted, EntryID: "cache", EntryName: "User Caches", Timestamp: base.Add(time.Second)})
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressEntryCompleted, EntryID: "cache", EntryName: "User Caches", Bytes: 6144, Completed: 1, Total: 1, Timestamp: base.Add(2 * time.Second)})
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressCompleted, Bytes: 6144, Timestamp: base.Add(3 * time.Second)})
		return sampleReport(), nil
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	pump(t, m, press(m, "r"))
	tab := cleanupTab(m)

	// Enter builds a non-dry-run execution plan and opens a confirmation modal.
	pump(t, m, press(m, "enter"))
	plans := eng.plans()
	if len(plans) != 1 {
		t.Fatalf("plan calls = %d, want 1", len(plans))
	}
	if plans[0].DryRun || !plans[0].ConfirmCaution || !plans[0].ConfirmDestructive {
		t.Fatalf("execution plan request = %+v", plans[0])
	}
	cd, ok := m.dialog.(*confirmDialog)
	if !ok {
		t.Fatalf("dialog = %T, want *confirmDialog", m.dialog)
	}
	if cd.danger {
		t.Fatal("safe plan should not use danger styling")
	}
	view := plainView(m)
	for _, want := range []string{
		"Execute cleanup plan?", "Dry run: no", "cache", "6.0 KB",
		"Deletion mode: Trash-first", "items selected", "y/enter execute",
		"[safe] cache", "~/Library/Caches/go-build", "~/.npm/_cacache",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("confirm dialog missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "DESTRUCTIVE WARNING") {
		t.Errorf("safe plan must not show a destructive warning:\n%s", view)
	}
	assertViewFits(t, m)

	// Cancel must not execute anything.
	if cmd := press(m, "n"); cmd != nil {
		t.Fatal("cancel returned a command")
	}
	if m.dialog != nil || len(eng.executes()) != 0 {
		t.Fatalf("cancel opened execution: dialog=%v executes=%d", m.dialog, len(eng.executes()))
	}

	// Re-open the confirm dialog and confirm this time.
	pump(t, m, press(m, "enter"))
	if _, ok := m.dialog.(*confirmDialog); !ok {
		t.Fatalf("second confirm dialog = %T", m.dialog)
	}
	action := press(m, "y")
	if action == nil {
		t.Fatal("confirm y returned nil action")
	}
	if m.dialog != nil {
		t.Fatal("confirm must close the dialog")
	}
	reqMsg := action()
	if _, ok := reqMsg.(executeRequestMsg); !ok {
		t.Fatalf("action produced %T, want executeRequestMsg", reqMsg)
	}
	_, wait := m.Update(reqMsg)
	if wait == nil {
		t.Fatal("execute request did not return a streaming command")
	}
	if !tab.executing || tab.logCh == nil {
		t.Fatalf("executing=%v logCh=%v", tab.executing, tab.logCh)
	}
	if !strings.Contains(plainView(m), "Execution log (") {
		t.Fatalf("log panel not rendered while executing:\n%s", plainView(m))
	}

	// Stream progress messages one at a time, asserting logs grow each time.
	lens := []int{}
	progressSeen := 0
	for step := 0; wait != nil && step < 50; step++ {
		msg := wait()
		if msg == nil {
			break
		}
		before := len(tab.logs)
		_, next := m.Update(msg)
		switch msg.(type) {
		case progressMsg:
			progressSeen++
			if len(tab.logs) <= before {
				t.Fatalf("progress message did not append a log line")
			}
			lens = append(lens, len(tab.logs))
		}
		wait = next
	}
	if progressSeen != 4 {
		t.Fatalf("progress messages = %d, want 4", progressSeen)
	}
	for i := 1; i < len(lens); i++ {
		if lens[i] <= lens[i-1] {
			t.Fatalf("logs did not grow monotonically: %v", lens)
		}
	}
	if tab.executing || tab.logCh != nil {
		t.Fatalf("execution state not cleared: executing=%v logCh=%v", tab.executing, tab.logCh)
	}
	if tab.execErr != nil {
		t.Fatalf("execErr = %v", tab.execErr)
	}
	if tab.lastReport == nil || tab.lastReport.BytesReclaimed != 6144 {
		t.Fatalf("last report = %+v", tab.lastReport)
	}
	execReqs := eng.executes()
	if len(execReqs) != 1 {
		t.Fatalf("execute calls = %d, want 1", len(execReqs))
	}
	if execReqs[0].DryRun || !execReqs[0].ConfirmCaution || !execReqs[0].ConfirmDestructive {
		t.Fatalf("execute request = %+v", execReqs[0])
	}

	logText := strings.Join(tab.logs, "\n")
	for _, want := range []string{
		"Starting execution…",
		"execute: started 1 entry",
		"→ cache (User Caches)",
		"✓ cache (User Caches) — 6.0 KB (1/1)",
		"execute: complete — 6.0 KB",
		"Execution complete — 1 entry, 2 audit records, 6.0 KB reclaimed (dry-run: no)",
		"~/Library/Caches/go-build",
	} {
		if !strings.Contains(logText, want) {
			t.Errorf("streamed logs missing %q:\n%s", want, logText)
		}
	}

	view = plainView(m)
	for _, want := range []string{"Execution log (", "✓ cache (User Caches)", "Execution complete", "press r to re-scan"} {
		if !strings.Contains(view, want) {
			t.Errorf("final view missing %q:\n%s", want, view)
		}
	}
	assertViewFits(t, m)
}

func TestCleanupConfirmDestructivePlanUsesDanger(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
		planFn: func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
			plan := samplePlan(req.DryRun)
			plan.Entries[0].Risk = safety.RiskDestructive
			plan.Entries[0].Entry.Risk = registry.RiskDestructive
			plan.Entries[0].RequiresConfirmation = true
			plan.Entries[0].Confirmed = true
			return plan, nil
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	pump(t, m, press(m, "r"))
	pump(t, m, press(m, "enter"))
	cd, ok := m.dialog.(*confirmDialog)
	if !ok {
		t.Fatalf("dialog = %T, want *confirmDialog", m.dialog)
	}
	if !cd.danger {
		t.Fatal("destructive plan confirm dialog should be danger styled")
	}
	view := plainView(m)
	for _, want := range []string{"DESTRUCTIVE WARNING", "[destructive] cache", "estimated 6.0 KB", "Deletion mode: Trash-first"} {
		if !strings.Contains(view, want) {
			t.Errorf("destructive confirm dialog missing %q:\n%s", want, view)
		}
	}
}

func TestCleanupConfirmRejectedUntilVisibleAfterResize(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
		planFn: func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
			plan := samplePlan(req.DryRun)
			plan.Entries[0].Risk = safety.RiskDestructive
			plan.Entries[0].Entry.Risk = registry.RiskDestructive
			plan.Entries[0].RequiresConfirmation = true
			plan.Entries[0].Confirmed = true
			return plan, nil
		},
	}
	eng.executeFn = func(_ context.Context, _ *engine.Plan, req engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressCompleted, Bytes: 6144})
		return sampleReport(), nil
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	pump(t, m, press(m, "r"))
	pump(t, m, press(m, "enter"))
	cd, ok := m.dialog.(*confirmDialog)
	if !ok {
		t.Fatalf("dialog = %T, want *confirmDialog", m.dialog)
	}

	// Shrinking the terminal below the pinned summary/destructive warning and
	// controls: Enter and y must be refused and the dialog must explain that a
	// resize is needed.
	for _, size := range []tea.WindowSizeMsg{{Width: 34, Height: 24}, {Width: 120, Height: 7}} {
		send(m, size)
		view := plainView(m)
		if !strings.Contains(view, "Resize needed") && !strings.Contains(view, "too small") {
			t.Fatalf("small %dx%d view missing resize message:\n%s", size.Width, size.Height, view)
		}
		for _, k := range []string{"y", "enter"} {
			if cmd := press(m, k); cmd != nil {
				t.Fatalf("%s at %dx%d returned a command; confirmation must be refused", k, size.Width, size.Height)
			}
			if m.dialog == nil {
				t.Fatalf("%s at %dx%d closed the dialog instead of refusing", k, size.Width, size.Height)
			}
		}
	}
	if len(eng.executes()) != 0 {
		t.Fatalf("hidden destructive plan executed: %d", len(eng.executes()))
	}
	if cd.notice == "" || !strings.Contains(cd.notice, "Resize") {
		t.Fatalf("dialog notice = %q", cd.notice)
	}

	// Enlarging the terminal shows the whole plan and warning, and Enter is
	// then accepted to start the streaming execution.
	send(m, tea.WindowSizeMsg{Width: 140, Height: 40})
	view := plainView(m)
	for _, want := range []string{
		"Execute cleanup plan?",
		"DESTRUCTIVE WARNING",
		"Deletion mode: Trash-first",
		"estimated 6.0 KB",
		"[destructive] cache",
		"~/Library/Caches/go-build",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("resized confirm view missing %q:\n%s", want, view)
		}
	}
	action := press(m, "enter")
	if action == nil {
		t.Fatal("enter after resize returned nil action")
	}
	if m.dialog != nil {
		t.Fatal("enter after resize did not close the dialog")
	}
	reqMsg, ok := action().(executeRequestMsg)
	if !ok {
		t.Fatalf("confirm action produced %T", action())
	}
	_, wait := m.Update(reqMsg)
	if wait == nil {
		t.Fatal("execute request did not start streaming")
	}
	for steps := 0; wait != nil && steps < 50; steps++ {
		msg := wait()
		if msg == nil {
			break
		}
		_, wait = m.Update(msg)
	}
	if len(eng.executes()) != 1 {
		t.Fatalf("execute calls = %d, want 1", len(eng.executes()))
	}
}

func TestCleanupExecuteBlockedPlanAndErrors(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
		planFn: func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
			plan := samplePlan(req.DryRun)
			plan.Summary.ExecutableEntries = 0
			plan.Summary.ExecutableItems = 0
			return plan, nil
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	pump(t, m, press(m, "r"))
	tab := cleanupTab(m)

	// Plan with nothing executable must not open a confirm dialog.
	pump(t, m, press(m, "x"))
	if m.dialog != nil {
		t.Fatalf("blocked plan opened dialog %T", m.dialog)
	}
	if !tab.statusErr || !strings.Contains(tab.status, "Nothing executable") {
		t.Fatalf("blocked plan status = %q", tab.status)
	}

	// Execution returning an error without a report is surfaced.
	eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
		return samplePlan(req.DryRun), nil
	}
	eng.executeFn = func(context.Context, *engine.Plan, engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		return nil, errors.New("lock held")
	}
	pump(t, m, press(m, "x"))
	if _, ok := m.dialog.(*confirmDialog); !ok {
		t.Fatalf("confirm dialog = %T", m.dialog)
	}
	pump(t, m, press(m, "y"))
	if tab.executing {
		t.Fatal("tab still executing after failed run")
	}
	if tab.execErr == nil || !strings.Contains(tab.execErr.Error(), "lock held") {
		t.Fatalf("execErr = %v", tab.execErr)
	}
	if !tab.statusErr || !strings.Contains(tab.status, "execution failed: lock held") {
		t.Fatalf("failed execution status = %q", tab.status)
	}
	if !strings.Contains(strings.Join(tab.logs, "\n"), "Execution failed: lock held") {
		t.Fatalf("logs missing failure:\n%s", strings.Join(tab.logs, "\n"))
	}

	// Execution returning a report plus an error is recorded honestly.
	eng.executeFn = func(context.Context, *engine.Plan, engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		rep := sampleReport()
		rep.Problems = []engine.Problem{{Stage: engine.StageAudit, EntryID: "cache", Err: errors.New("audit full")}}
		return rep, errors.New("persistence failed")
	}
	pump(t, m, press(m, "x"))
	pump(t, m, press(m, "y"))
	if tab.execErr == nil || !strings.Contains(strings.Join(tab.logs, "\n"), "Execution reported error: persistence failed") {
		t.Fatalf("partial failure not logged:\n%s", strings.Join(tab.logs, "\n"))
	}
	if !strings.Contains(strings.Join(tab.logs, "\n"), "problem [audit] cache: audit full") {
		t.Fatalf("problem not logged:\n%s", strings.Join(tab.logs, "\n"))
	}
	if !tab.statusErr {
		t.Fatal("partial execution status should be an error")
	}
}

func TestCleanupScanAndPlanErrors(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return nil, errors.New("scan boom")
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	tab := cleanupTab(m)
	pump(t, m, press(m, "r"))
	if tab.scanning || tab.scanReport != nil {
		t.Fatalf("scan failure state: scanning=%v report=%v", tab.scanning, tab.scanReport)
	}
	if !tab.statusErr || !strings.Contains(tab.status, "scan failed: scan boom") {
		t.Fatalf("scan error status = %q", tab.status)
	}

	// Esc clears the status line.
	press(m, "esc")
	if tab.status != "" || tab.statusErr {
		t.Fatalf("esc did not clear status: %q", tab.status)
	}

	// Plan errors on the execute path are surfaced as well.
	eng.scanFn = func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return sampleScanReport(), nil
	}
	eng.planFn = func(*engine.ScanReport, engine.PlanRequest) (*engine.Plan, error) {
		return nil, errors.New("exec plan boom")
	}
	pump(t, m, press(m, "r"))
	pump(t, m, press(m, "x"))
	if m.dialog != nil {
		t.Fatalf("plan error opened dialog %T", m.dialog)
	}
	if !strings.Contains(tab.status, "plan failed: exec plan boom") {
		t.Fatalf("exec plan error status = %q", tab.status)
	}

	// Empty plan result is an error.
	eng.planFn = func(*engine.ScanReport, engine.PlanRequest) (*engine.Plan, error) {
		return nil, nil
	}
	pump(t, m, press(m, "x"))
	if !strings.Contains(tab.status, "empty plan") {
		t.Fatalf("empty plan status = %q", tab.status)
	}
}

func TestMutationLogPanelTailAndLogCap(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	pump(t, m, press(m, "r"))
	tab := cleanupTab(m)
	for i := 0; i < 30; i++ {
		tab.appendLog("log-line-" + itoa(i))
	}
	send(m, tea.WindowSizeMsg{Width: 60, Height: 16})
	view := plainView(m)
	if !strings.Contains(view, "Execution log (30 lines)") {
		t.Fatalf("log panel title missing:\n%s", view)
	}
	if !strings.Contains(view, "log-line-29") {
		t.Fatalf("log panel should show the newest tail lines:\n%s", view)
	}
	if strings.Contains(view, "log-line-0") {
		t.Fatalf("log panel should not show the oldest trimmed lines:\n%s", view)
	}
	assertViewFits(t, m)

	for i := 0; i < maxLogLines+150; i++ {
		tab.appendLog("cap-line-" + itoa(i))
	}
	if len(tab.logs) != maxLogLines {
		t.Fatalf("log cap = %d, want %d", len(tab.logs), maxLogLines)
	}
	if tab.logs[len(tab.logs)-1] != "cap-line-"+itoa(maxLogLines+149) {
		t.Fatalf("newest log line = %q", tab.logs[len(tab.logs)-1])
	}
}

func TestMutationNarrowViewFits(t *testing.T) {
	eng := &fakeEngine{
		scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
			return sampleScanReport(), nil
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	for _, tabKey := range []string{"2", "3"} {
		press(m, tabKey)
		for _, size := range []tea.WindowSizeMsg{
			{Width: 60, Height: 14},
			{Width: 40, Height: 8},
			{Width: 120, Height: 40},
		} {
			send(m, size)
			plainView(m)
			assertViewFits(t, m)
		}
	}
	press(m, "2")
	pump(t, m, press(m, "r"))
	send(m, tea.WindowSizeMsg{Width: 50, Height: 10})
	plainView(m)
	assertViewFits(t, m)
}

func visibleEntryIDs(tab *mutationTab) string {
	entries := tab.visibleEntries()
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	return strings.Join(ids, ",")
}

func TestCleanupCategoryFilterAndFuzzySearch(t *testing.T) {
	eng := &fakeEngine{scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return sampleScanReport(), nil
	}}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	press(m, "2")
	tab := cleanupTab(m)

	if tab.currentCategory() != "all" || visibleEntryIDs(tab) != "big,cache,logs" {
		t.Fatalf("initial filter = %q visible=%q", tab.currentCategory(), visibleEntryIDs(tab))
	}

	// 'c' cycles all -> dev -> system -> all.
	press(m, "c")
	if tab.currentCategory() != "dev" || visibleEntryIDs(tab) != "cache" {
		t.Fatalf("dev filter = %q visible=%q", tab.currentCategory(), visibleEntryIDs(tab))
	}
	press(m, "c")
	if tab.currentCategory() != "system" || visibleEntryIDs(tab) != "big,logs" {
		t.Fatalf("system filter = %q visible=%q", tab.currentCategory(), visibleEntryIDs(tab))
	}
	press(m, "c")
	if tab.currentCategory() != "all" || visibleEntryIDs(tab) != "big,cache,logs" {
		t.Fatalf("wrapped filter = %q visible=%q", tab.currentCategory(), visibleEntryIDs(tab))
	}

	// '/' enters fuzzy search: single-letter hotkeys type instead of firing.
	scansBefore := len(eng.scans())
	press(m, "/")
	if !tab.searchActive {
		t.Fatal("/ did not enter search mode")
	}
	press(m, "r")
	if len(eng.scans()) != scansBefore {
		t.Fatal("r hotkey triggered a scan while typing a search query")
	}
	if tab.searchQuery != "r" {
		t.Fatalf("search query = %q, want r", tab.searchQuery)
	}
	press(m, "backspace")
	if tab.searchQuery != "" {
		t.Fatalf("backspace did not edit query: %q", tab.searchQuery)
	}
	for _, ch := range []string{"o", "l", "d"} {
		press(m, ch)
	}
	if tab.searchQuery != "old" || visibleEntryIDs(tab) != "logs" {
		t.Fatalf("query=%q visible=%q, want old/logs", tab.searchQuery, visibleEntryIDs(tab))
	}

	// Backspace immediately updates the visible list: a non-matching suffix
	// empties it and removing the suffix restores the match.
	press(m, "z")
	if tab.searchQuery != "oldz" || len(tab.visibleEntries()) != 0 {
		t.Fatalf("query=%q visible=%d, want oldz/0", tab.searchQuery, len(tab.visibleEntries()))
	}
	press(m, "backspace")
	if tab.searchQuery != "old" || visibleEntryIDs(tab) != "logs" {
		t.Fatalf("after backspace query=%q visible=%q", tab.searchQuery, visibleEntryIDs(tab))
	}

	// Esc exits and clears the search query, restoring all entries.
	press(m, "esc")
	if tab.searchActive || tab.searchQuery != "" || visibleEntryIDs(tab) != "big,cache,logs" {
		t.Fatalf("esc search state: active=%v query=%q visible=%q", tab.searchActive, tab.searchQuery, visibleEntryIDs(tab))
	}

	// Fuzzy subsequence matching works across name fields ("usr" -> User Caches).
	press(m, "/")
	for _, ch := range []string{"u", "s", "r"} {
		press(m, ch)
	}
	if visibleEntryIDs(tab) != "cache" {
		t.Fatalf("fuzzy subsequence visible = %q, want cache", visibleEntryIDs(tab))
	}
	// Enter leaves search input mode but keeps the active filter.
	press(m, "enter")
	if tab.searchActive || tab.searchQuery != "usr" || visibleEntryIDs(tab) != "cache" {
		t.Fatalf("enter search state: active=%v query=%q visible=%q", tab.searchActive, tab.searchQuery, visibleEntryIDs(tab))
	}
	press(m, "esc")
	if tab.searchQuery != "" || visibleEntryIDs(tab) != "big,cache,logs" {
		t.Fatalf("esc did not clear retained query: %q visible=%q", tab.searchQuery, visibleEntryIDs(tab))
	}
}

func TestCleanupSearchCapturesGlobalHotkeys(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	press(m, "2")
	press(m, "/")
	for _, key := range []string{"q", "1", "a", "c", "r"} {
		if cmd := press(m, key); cmd != nil {
			t.Fatalf("key %q in search mode returned a command", key)
		}
	}
	tab := cleanupTab(m)
	if m.activeTab != tabCleanup {
		t.Fatalf("active tab changed while typing search: %v", m.activeTab)
	}
	if tab.searchQuery != "q1acr" {
		t.Fatalf("search query = %q, want q1acr", tab.searchQuery)
	}
}

func TestUpgradesGroupClassificationAndOrdering(t *testing.T) {
	entries := []registry.Entry{
		{ID: "npm-global", Name: "npm Global", Kind: registry.KindUpgrade, Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"npm", "node"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
		{ID: "mas-apps", Name: "Mac App Store", Kind: registry.KindUpgrade, Category: "app-updates", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"mas"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
		{ID: "claude-cli", Name: "Claude Code CLI", Kind: registry.KindUpgrade, Category: "toolchains", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"claude", "cli"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
		{ID: "brew-casks", Name: "Homebrew Casks", Kind: registry.KindUpgrade, Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"brew", "casks"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
		{ID: "macos-sparkle-apps", Name: "macOS Sparkle Apps", Kind: registry.KindUpgrade, Category: "app-updates", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"apps", "sparkle"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveAppBundle}},
		{ID: "brew-formulae", Name: "Homebrew Formulae", Kind: registry.KindUpgrade, Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"brew", "formulae"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
	}
	m := newTestModel(t, Options{Entries: entries})
	press(m, "3")
	tab := upgradesTab(m)

	want := "brew-casks,brew-formulae,macos-sparkle-apps,mas-apps,claude-cli,npm-global"
	if got := visibleEntryIDs(tab); got != want {
		t.Fatalf("upgrade group order = %q, want %q", got, want)
	}
	rows := tab.displayRows()
	if len(rows) != 9 {
		t.Fatalf("display rows = %d, want 9", len(rows))
	}
	for _, headerIdx := range []int{0, 3, 6} {
		if !rows[headerIdx].isHeader {
			t.Fatalf("row %d = %+v, want group header", headerIdx, rows[headerIdx])
		}
	}
	var rowIDs []string
	for _, row := range rows {
		if !row.isHeader {
			rowIDs = append(rowIDs, row.entry.ID)
		}
	}
	if got := strings.Join(rowIDs, ","); got != want {
		t.Fatalf("display row entries = %q, want %q", got, want)
	}
}

func TestUpgradesSelectionInlineVersionsAndDetails(t *testing.T) {
	entries := []registry.Entry{
		{ID: "brew-formulae", Name: "Homebrew Formulae", Kind: registry.KindUpgrade, Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"brew", "formulae", "upgrade"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
		{ID: "macos-sparkle-apps", Name: "macOS Sparkle Apps", Kind: registry.KindUpgrade, Category: "app-updates", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"apps", "sparkle"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveAppBundle}},
		{ID: "npm-global", Name: "npm Global", Kind: registry.KindUpgrade, Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"npm", "node", "global"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
		{ID: "idle-tool", Name: "Idle Tool", Kind: registry.KindUpgrade, Category: "toolchains", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"idle"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
	}
	report := &engine.ScanReport{OS: "darwin"}
	addScan := func(e registry.Entry, status string, item *primitives.Item) {
		es := engine.EntryScan{Entry: e, Status: status}
		if item != nil {
			es.Result = &primitives.ScanResult{EntryID: e.ID, Items: []primitives.Item{*item}, TotalBytes: item.Bytes}
			report.TotalItems++
			report.TotalBytes += item.Bytes
		}
		report.Entries = append(report.Entries, es)
	}
	addScan(entries[0], engine.ScanStatusScanned, &primitives.Item{ID: "p1", Target: "brew", Kind: registry.KindUpgrade, Bytes: 1024, CurrentVersion: "1.2.3", LatestVersion: "1.3.0"})
	addScan(entries[1], engine.ScanStatusScanned, &primitives.Item{ID: "p2", Target: "app", Kind: registry.KindUpgrade, Bytes: 2048, CurrentVersion: "2.0", LatestVersion: "2.1"})
	addScan(entries[2], engine.ScanStatusScanned, &primitives.Item{ID: "p3", Target: "npm", Kind: registry.KindUpgrade, Bytes: 512, CurrentVersion: "3.0", LatestVersion: "4.0"})
	addScan(entries[3], engine.ScanStatusSkipped, nil)

	eng := &fakeEngine{scanFn: func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) {
		return report, nil
	}}
	m := newTestModel(t, Options{Entries: entries, Engine: eng})
	press(m, "3")
	tab := upgradesTab(m)
	pump(t, m, press(m, "r"))
	view := plainView(m)
	for _, want := range []string{"1.2.3 → 1.3.0", "2.0 → 2.1", "3.0 → 4.0"} {
		if !strings.Contains(view, want) {
			t.Errorf("upgrade row missing inline version %q:\n%s", want, view)
		}
	}

	// Space toggles the cursor's selection.
	if !tab.selected["brew-formulae"] {
		t.Fatalf("initial selection = %+v", tab.selected)
	}
	press(m, "space")
	if tab.selected["brew-formulae"] {
		t.Fatalf("space did not deselect cursor upgrade: %+v", tab.selected)
	}

	// 'a' selects only available upgrades (scanned entries with items).
	press(m, "a")
	if !tab.selected["brew-formulae"] || !tab.selected["macos-sparkle-apps"] || !tab.selected["npm-global"] {
		t.Fatalf("a did not select available upgrades: %+v", tab.selected)
	}
	if tab.selected["idle-tool"] {
		t.Fatalf("a selected an unavailable upgrade: %+v", tab.selected)
	}

	// 'd' and 'i' open the detail modal for the cursor entry.
	cmd := press(m, "d")
	if cmd == nil {
		t.Fatal("d returned nil command")
	}
	msg, ok := cmd().(detailRequestMsg)
	if !ok || !strings.Contains(msg.title, "brew-formulae") {
		t.Fatalf("d detail = %#v", msg)
	}
	send(m, msg)
	if m.dialog == nil {
		t.Fatal("detail dialog not opened")
	}
	press(m, "esc")
	cmd = press(m, "i")
	if cmd == nil {
		t.Fatal("i returned nil command")
	}
	if msg, ok := cmd().(detailRequestMsg); !ok || !strings.Contains(msg.title, "brew-formulae") {
		t.Fatalf("i detail = %#v", msg)
	}
}

func TestUpgradesEnterConfirmGateAndStreamedExecution(t *testing.T) {
	entries := []registry.Entry{
		{ID: "brew-formulae", Name: "Homebrew Formulae", Kind: registry.KindUpgrade, Category: "package-managers", Risk: registry.RiskCaution, EnabledByDefault: true, Tags: []string{"brew", "formulae"}, Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd}},
	}
	scan := &engine.ScanReport{
		OS: "darwin",
		Entries: []engine.EntryScan{{
			Entry:  entries[0],
			Status: engine.ScanStatusScanned,
			Result: &primitives.ScanResult{
				EntryID:    entries[0].ID,
				Items:      []primitives.Item{{ID: "p1", Target: "brew", Kind: registry.KindUpgrade, Bytes: 1024, CurrentVersion: "1.2.3", LatestVersion: "1.3.0"}},
				TotalBytes: 1024,
			},
		}},
		TotalItems: 1,
		TotalBytes: 1024,
	}
	eng := &fakeEngine{}
	eng.scanFn = func(context.Context, engine.ScanRequest) (*engine.ScanReport, error) { return scan, nil }
	eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
		plan := &engine.Plan{DryRun: req.DryRun, OS: "darwin"}
		plan.Summary = engine.PlanSummary{TotalEntries: 1, ExecutableEntries: 1, TotalItems: 1, ExecutableItems: 1, EstimatedBytes: 1024}
		plan.Entries = []engine.PlannedEntry{{
			Entry:                entries[0],
			Risk:                 safety.RiskCaution,
			Allowed:              true,
			RequiresConfirmation: true,
			Confirmed:            true,
			DeletionMode:         safety.DeletionTrash,
			EstimatedBytes:       1024,
			Items: []engine.PlannedItem{{
				Item:     scan.Entries[0].Result.Items[0],
				Selected: true,
			}},
		}}
		return plan, nil
	}
	eng.executeFn = func(_ context.Context, _ *engine.Plan, req engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		req.OnProgress(engine.ProgressEvent{Phase: engine.PhaseExecute, Kind: engine.ProgressEntryCompleted, EntryID: "brew-formulae", EntryName: "Homebrew Formulae", Bytes: 1024, Completed: 1, Total: 1})
		rep := sampleReport()
		rep.Entries[0].EntryID = "brew-formulae"
		rep.Entries[0].EntryName = "Homebrew Formulae"
		return rep, nil
	}

	m := newTestModel(t, Options{Entries: entries, Engine: eng})
	press(m, "3")
	pump(t, m, press(m, "r"))
	tab := upgradesTab(m)

	pump(t, m, press(m, "enter"))
	if _, ok := m.dialog.(*confirmDialog); !ok {
		t.Fatalf("enter dialog = %T, want *confirmDialog", m.dialog)
	}
	if len(eng.executes()) != 0 {
		t.Fatalf("execution started before user confirmation: %d", len(eng.executes()))
	}
	plans := eng.plans()
	if len(plans) != 1 || plans[0].DryRun || !plans[0].ConfirmCaution || !plans[0].ConfirmDestructive {
		t.Fatalf("upgrade plan requests = %+v, want one non-dry-run confirmation plan", plans)
	}
	action := press(m, "y")
	if action == nil {
		t.Fatal("y returned nil action")
	}
	reqMsg, ok := action().(executeRequestMsg)
	if !ok {
		t.Fatalf("confirm action produced %T", action())
	}
	_, wait := m.Update(reqMsg)
	if wait == nil {
		t.Fatal("upgrade execute did not stream")
	}
	for steps := 0; wait != nil && steps < 50; steps++ {
		msg := wait()
		if msg == nil {
			break
		}
		_, wait = m.Update(msg)
	}
	if tab.executing {
		t.Fatal("upgrade tab still executing")
	}
	if tab.execErr != nil || tab.lastReport == nil {
		t.Fatalf("upgrade execution state: err=%v report=%+v", tab.execErr, tab.lastReport)
	}
	if !strings.Contains(strings.Join(tab.logs, "\n"), "brew-formulae") {
		t.Fatalf("upgrade streamed logs missing entry identifier:\n%s", strings.Join(tab.logs, "\n"))
	}
	execReqs := eng.executes()
	if len(execReqs) != 1 {
		t.Fatalf("upgrade execute calls = %d, want 1", len(execReqs))
	}
	if execReqs[0].DryRun || !execReqs[0].ConfirmCaution || !execReqs[0].ConfirmDestructive {
		t.Fatalf("upgrade execute request = %+v", execReqs[0])
	}
}
