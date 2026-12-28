package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/awake"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/store"
)

func TestModelRendersFiveTabsAndSwitches(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	view := plainView(m)
	for _, tab := range []string{"Overview", "Cleanup", "Upgrades", "Registry", "History", "Disk", "Apps"} {
		if !strings.Contains(view, tab) {
			t.Fatalf("view missing tab %q:\n%s", tab, view)
		}
	}
	if m.activeTab != tabOverview {
		t.Fatalf("initial tab = %v, want Overview", m.activeTab)
	}
	if !strings.Contains(view, "SYSTEM HEALTH") || !strings.Contains(view, "KEEP AWAKE") {
		t.Fatalf("overview content missing sections:\n%s", view)
	}

	press(m, "tab")
	if m.activeTab != tabCleanup {
		t.Fatalf("tab -> %v, want Cleanup", m.activeTab)
	}
	view = plainView(m)
	if !strings.Contains(view, "Cleanup — 3 entries") {
		t.Fatalf("cleanup view missing summary:\n%s", view)
	}
	if strings.Contains(view, "Homebrew Outdated") {
		t.Fatalf("cleanup view must not list upgrade entries:\n%s", view)
	}

	press(m, "3")
	if m.activeTab != tabUpgrades {
		t.Fatalf("3 -> %v, want Upgrades", m.activeTab)
	}
	view = plainView(m)
	if !strings.Contains(view, "Upgrades — 2 entries") || !strings.Contains(view, "Homebrew Outdated") {
		t.Fatalf("upgrades view missing entries:\n%s", view)
	}

	press(m, "shift+tab")
	if m.activeTab != tabCleanup {
		t.Fatalf("shift+tab -> %v, want Cleanup", m.activeTab)
	}
	press(m, "shift+tab")
	if m.activeTab != tabOverview {
		t.Fatalf("shift+tab wrap -> %v, want Overview", m.activeTab)
	}
	press(m, "4")
	if m.activeTab != tabRegistry {
		t.Fatalf("4 -> %v, want Registry", m.activeTab)
	}
	press(m, "5")
	if m.activeTab != tabHistory {
		t.Fatalf("5 -> %v, want History", m.activeTab)
	}
	press(m, "6")
	if m.activeTab != tabDisk {
		t.Fatalf("6 -> %v, want Disk", m.activeTab)
	}
	press(m, "7")
	if m.activeTab != tabApps {
		t.Fatalf("7 -> %v, want Apps", m.activeTab)
	}
	press(m, "1")
	if m.activeTab != tabOverview {
		t.Fatalf("1 -> %v, want Overview", m.activeTab)
	}
}

func TestModelInitPrimesCollaborators(t *testing.T) {
	mon := &fakeMonitor{sampleFn: func(context.Context) (monitor.Snapshot, error) {
		return monitor.Snapshot{
			Host:        monitor.HostInfo{Hostname: "test-host", ChipModel: "Test Chip", OSVersion: "macOS", Arch: "arm64"},
			Health:      monitor.HealthScore{Score: 91, Tier: monitor.TierExcellent},
			Memory:      monitor.MemoryStats{UsedBytes: 1024, TotalBytes: 4096, UsedPercent: 25, PressureLevel: monitor.PressureNormal},
			Disk:        monitor.DiskStats{MountPoint: "/", UsedBytes: 2048, TotalBytes: 8192, UsedPercent: 25},
			CPU:         monitor.CPUStats{UsageAvailable: true, UsagePercent: 12.5},
			Maintenance: monitor.MaintenanceStats{CleanedBytes: 2048, CleanedRuns: 2, UpgradedCount: 3, Status: monitor.StatusAvailable},
		}, nil
	}}
	st := &fakeStore{queryFn: func(context.Context, store.AuditFilter) ([]store.AuditRecord, error) {
		return []store.AuditRecord{{ID: 1, EntryID: "cache", Kind: "cleanup", Action: "trash", Status: "ok"}}, nil
	}}
	aw := &fakeAwake{status: awake.Status{Platform: "darwin", Supported: true, Backend: "caffeinate"}}

	m := newTestModel(t, Options{
		Entries:   sampleEntries(),
		Monitor:   mon,
		Store:     st,
		Awake:     aw,
		StorePath: "/tmp/state.db",
	})
	pump(t, m, m.Init())

	if mon.callCount() != 1 {
		t.Fatalf("monitor Sample calls = %d, want 1", mon.callCount())
	}
	if st.callCount() != 1 {
		t.Fatalf("store QueryAudit calls = %d, want 1", st.callCount())
	}
	if f := st.lastFilter(); f.Limit != historyLimit {
		t.Fatalf("history filter limit = %d, want %d", f.Limit, historyLimit)
	}
	view := plainView(m)
	for _, want := range []string{"test-host", "91/100", "Excellent", "12.5%", "2.0 KB", "inactive", "caffeinate"} {
		if !strings.Contains(view, want) {
			t.Errorf("overview missing %q after init:\n%s", want, view)
		}
	}
	press(m, "5")
	view = plainView(m)
	if !strings.Contains(view, "cache") || !strings.Contains(view, "1 record") {
		t.Fatalf("history missing loaded record:\n%s", view)
	}
}

func TestModelInitWithoutCollaboratorsIsNoop(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	if cmd := m.Init(); cmd != nil {
		t.Fatalf("Init without collaborators returned %T, want nil", cmd())
	}
}

func TestModelResizeAndViewFits(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	for _, size := range []tea.WindowSizeMsg{
		{Width: 60, Height: 12},
		{Width: 40, Height: 8},
		{Width: 20, Height: 6},
		{Width: 1, Height: 1},
		{Width: 0, Height: 0},
	} {
		send(m, size)
		if m.width < 1 || m.height < 1 {
			t.Fatalf("resize produced %dx%d", m.width, m.height)
		}
		if b := m.scr.Bounds(); b.Dx() != m.width || b.Dy() != m.height {
			t.Fatalf("screen buffer bounds %v do not match %dx%d", b, m.width, m.height)
		}
		assertViewFits(t, m)
	}
}

func TestModelViewUsesAltScreenAndTruncatesLongLines(t *testing.T) {
	entries := sampleEntries()
	entries[0].Description = strings.Repeat("long description ", 20)
	m := newTestModel(t, Options{Entries: entries})
	send(m, tea.WindowSizeMsg{Width: 70, Height: 14})
	press(m, "4")
	view := m.View()
	if !view.AltScreen {
		t.Fatal("View must request AltScreen")
	}
	assertViewFits(t, m)
	plain := plainView(m)
	if strings.Contains(plain, "long description long description long description") {
		t.Fatalf("registry list should not show descriptions")
	}
	// Open details and verify the long description is truncated in the modal.
	cmd := press(m, "enter")
	msg := cmd()
	if _, ok := msg.(detailRequestMsg); !ok {
		t.Fatalf("enter returned %T, want detailRequestMsg", msg)
	}
	send(m, msg)
	assertViewFits(t, m)
}

func TestModelQuitDefersKeepAwakeReleaseToShutdown(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{Active: true, Platform: "darwin", Supported: true}}
	m := newTestModel(t, Options{Awake: aw})

	cmd := press(m, "q")
	if cmd == nil {
		t.Fatal("q returned nil command, want tea.Quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("q command returned %T, want tea.QuitMsg", cmd())
	}
	if aw.stopCount() != 0 {
		t.Fatalf("Update(q) must not stop Keep Awake synchronously, Stop calls = %d", aw.stopCount())
	}
	if err := m.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Stop calls after Shutdown = %d, want 1", aw.stopCount())
	}
	if err := m.Shutdown(); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Shutdown must be idempotent, Stop calls = %d", aw.stopCount())
	}

	// Ctrl+C also defers Keep Awake release to Shutdown.
	aw2 := &fakeAwake{status: awake.Status{Active: true, Platform: "darwin", Supported: true}}
	m2 := newTestModel(t, Options{Awake: aw2})
	cmd = press(m2, "ctrl+c")
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c did not return tea.QuitMsg")
	}
	if aw2.stopCount() != 0 {
		t.Fatalf("Update(ctrl+c) must not stop Keep Awake synchronously, Stop calls = %d", aw2.stopCount())
	}
	if err := m2.Shutdown(); err != nil {
		t.Fatalf("Shutdown after ctrl+c: %v", err)
	}
	if aw2.stopCount() != 1 {
		t.Fatalf("Stop calls after ctrl+c Shutdown = %d, want 1", aw2.stopCount())
	}
}

func TestUpdateQuitDoesNotBlockOnSlowAwakeBackend(t *testing.T) {
	stopStarted := make(chan struct{})
	stopRelease := make(chan struct{})
	aw := &fakeAwake{status: awake.Status{Active: true, Platform: "darwin", Supported: true}}
	aw.stopFn = func() error {
		close(stopStarted)
		<-stopRelease
		return nil
	}

	m := newTestModel(t, Options{Awake: aw})
	updateDone := make(chan tea.Cmd, 1)
	go func() { updateDone <- press(m, "q") }()
	select {
	case cmd := <-updateDone:
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("q did not return tea.QuitMsg")
		}
	case <-time.After(time.Second):
		t.Fatal("Update(q) blocked on the Keep Awake backend")
	}
	if aw.stopCount() != 0 {
		t.Fatalf("Update(q) called Stop preconditionally: %d", aw.stopCount())
	}

	ctrl := newTestModel(t, Options{Awake: aw})
	ctrlDone := make(chan tea.Cmd, 1)
	go func() { ctrlDone <- press(ctrl, "ctrl+c") }()
	select {
	case cmd := <-ctrlDone:
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("ctrl+c did not return tea.QuitMsg")
		}
	case <-time.After(time.Second):
		t.Fatal("Update(ctrl+c) blocked on the Keep Awake backend")
	}
	if aw.stopCount() != 0 {
		t.Fatalf("Update(ctrl+c) called Stop preconditionally: %d", aw.stopCount())
	}

	// Run still waits for the release before returning.
	runDone := make(chan error, 1)
	go func() {
		runDone <- Run(context.Background(), Options{
			Awake: aw,
			runProgram: func(_ context.Context, model tea.Model) error {
				m := model.(*Model)
				press(m, "q")
				return nil
			},
		})
	}()
	select {
	case <-stopStarted:
	case <-time.After(time.Second):
		t.Fatal("Run did not attempt Keep Awake release")
	}
	select {
	case err := <-runDone:
		t.Fatalf("Run returned before Awake.Stop finished: %v", err)
	default:
	}
	close(stopRelease)
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after Awake.Stop finished")
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Stop calls after Run = %d, want 1", aw.stopCount())
	}
}

func TestModelShutdownReportsAwakeStopError(t *testing.T) {
	aw := &fakeAwake{stopErr: errors.New("boom")}
	m := newTestModel(t, Options{Awake: aw})
	if err := m.Shutdown(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Shutdown error = %v, want boom", err)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Stop calls = %d, want 1", aw.stopCount())
	}
}

func TestModelDialogRouting(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{Active: true, Supported: true}}
	m := newTestModel(t, Options{Awake: aw})

	// Detail dialog captures keys and closes without quitting.
	send(m, detailRequestMsg{title: "Details", lines: []string{"line one", "line two"}})
	if m.dialog == nil {
		t.Fatal("detail dialog not opened")
	}
	if view := plainView(m); !strings.Contains(view, "Details") || !strings.Contains(view, "line one") {
		t.Fatalf("detail dialog not rendered:\n%s", view)
	}
	if cmd := press(m, "q"); cmd != nil {
		t.Fatalf("q inside detail dialog returned a command")
	}
	if m.dialog != nil {
		t.Fatal("q should close the detail dialog")
	}
	if aw.stopCount() != 0 {
		t.Fatalf("closing a dialog must not release Keep Awake")
	}

	// Confirm dialog only runs its action on confirmation.
	actionRan := false
	action := func() tea.Msg {
		actionRan = true
		return "action-msg"
	}
	send(m, confirmRequestMsg{title: "Confirm?", lines: []string{"do the thing"}, confirmLabel: "y confirm", danger: true, action: action})
	if m.dialog == nil {
		t.Fatal("confirm dialog not opened")
	}
	if cmd := press(m, "n"); cmd != nil {
		t.Fatalf("cancel returned a command")
	}
	if actionRan || m.dialog != nil {
		t.Fatal("cancel must close without running the action")
	}

	send(m, confirmRequestMsg{title: "Confirm?", lines: []string{"do the thing"}, confirmLabel: "y confirm", action: action})
	cmd := press(m, "y")
	if cmd == nil {
		t.Fatal("confirm returned nil command")
	}
	if msg := cmd(); msg != "action-msg" {
		t.Fatalf("confirm action returned %v", msg)
	}
	if !actionRan || m.dialog != nil {
		t.Fatal("confirm must run the action and close the dialog")
	}

	// Ctrl+C while a dialog is open quits and defers Keep Awake release to
	// Shutdown.
	send(m, detailRequestMsg{title: "Details", lines: []string{"x"}})
	cmd = press(m, "ctrl+c")
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c with dialog did not quit")
	}
	if aw.stopCount() != 0 {
		t.Fatalf("ctrl+c with dialog must not stop synchronously, Stop calls = %d", aw.stopCount())
	}
	if err := m.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("ctrl+c with dialog Shutdown Stop calls = %d, want 1", aw.stopCount())
	}
}

func TestModelKeyHintsFollowActiveTabAndDialog(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	overview := plainView(m)
	if !strings.Contains(overview, "keep awake") || !strings.Contains(overview, "tab/1-7: switch") {
		t.Fatalf("overview hints missing:\n%s", overview)
	}
	press(m, "2")
	cleanup := plainView(m)
	if !strings.Contains(cleanup, "r scan") || !strings.Contains(cleanup, "enter execute") || !strings.Contains(cleanup, "/ search") {
		t.Fatalf("cleanup hints missing:\n%s", cleanup)
	}
	send(m, detailRequestMsg{title: "T", lines: []string{"a"}})
	modal := plainView(m)
	if !strings.Contains(modal, "esc close") || !strings.Contains(modal, "ctrl+c: quit") {
		t.Fatalf("dialog hints missing:\n%s", modal)
	}
}
