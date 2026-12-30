package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/apps"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/monitor"
	"github.com/lidessen/ddup/internal/primitives"
)

func TestFormatVersionSpan(t *testing.T) {
	cases := []struct {
		cur, lat, want string
	}{
		{"2.1.353", "2.1.358", "2.1.353 → 2.1.358"},
		{"2.1.353", "", "2.1.353"},
		{"", "2.1.358", "→ 2.1.358"},
		{"", "", ""},
	}
	for _, tc := range cases {
		if got := formatVersionSpan(tc.cur, tc.lat); got != tc.want {
			t.Errorf("formatVersionSpan(%q, %q) = %q, want %q", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestUpgradePlanHumanOutputCleanAndInformative(t *testing.T) {
	res := planOutput{
		Mode:         "upgrade",
		DryRun:       true,
		TrashFirst:   true,
		DeletionMode: "trash",
		Summary: planSummaryOutput{
			TotalEntries:      3,
			ExecutableEntries: 3,
			TotalItems:        4,
			ExecutableItems:   4,
		},
		Entries: []planEntryOutput{
			{
				ID:           "brew-casks",
				Name:         "Homebrew Casks",
				Kind:         "upgrade",
				Category:     "package-managers",
				Risk:         "caution",
				Allowed:      true,
				DeletionMode: "trash",
				Items: []planItemOutput{
					{ID: "codex", Title: "codex", Target: "codex", CurrentVersion: "0.179.0", LatestVersion: "0.180.0", Selected: true, Executable: true},
				},
			},
			{
				ID:           "claude-cli",
				Name:         "Claude Code CLI",
				Kind:         "upgrade",
				Category:     "toolchains",
				Risk:         "caution",
				Allowed:      true,
				DeletionMode: "trash",
				Items: []planItemOutput{
					{ID: "claude", Title: "Claude Code CLI", Target: "Claude Code CLI", CurrentVersion: "2.1.353", Selected: true, Executable: true},
				},
			},
			{
				ID:           "macos-sparkle-apps",
				Name:         "macOS Sparkle Apps",
				Kind:         "upgrade",
				Category:     "app-updates",
				Risk:         "caution",
				Allowed:      true,
				DeletionMode: "trash",
				Items: []planItemOutput{
					{
						ID: "com.nssurge.surge-mac", Title: "Surge", Target: "/Applications/Surge.app",
						CurrentVersion: "6.12.0", LatestVersion: "6.13.1", Selected: true, Executable: true,
						Metadata: map[string]string{"source": "sparkle", "download_url": "https://dl.nssurge.com/surge.zip"},
					},
					{
						ID: "com.apple.dt.Xcode", Title: "Xcode", Target: "/Applications/Xcode.app",
						CurrentVersion: "27.2", Selected: true, Executable: true,
						Metadata: map[string]string{"source": "mas"},
					},
				},
			},
		},
	}

	var buf bytes.Buffer
	writePlanHuman(&buf, res, false, newCLIPalette(false), "")
	got := buf.String()

	for _, forbidden := range []string{
		"deletion mode: trash",
		"[0 B]",
		"estimated: 0 B",
		"2.1.353 -> )",
		"27.2 -> )",
		"would run",
		"/Applications/Surge.app",
		"Xcode  27.2",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("upgrade preview should not contain %q:\n%s", forbidden, got)
		}
	}
	for _, want := range []string{
		"Dry run preview (upgrade)",
		"2 auto, 1 manual",
		"codex  0.179.0 → 0.180.0",
		"Claude Code CLI  2.1.353  (checks for update)",
		"Surge  6.12.0 → 6.13.1  [manual update]",
		"https://dl.nssurge.com/surge.zip",
		"hidden: 1 managed app(s) without update info",
		"Run `ddup upgrade` to apply these updates.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("upgrade preview missing %q:\n%s", want, got)
		}
	}

	// Verbose mode lists discovery-only MAS apps too.
	buf.Reset()
	writePlanHuman(&buf, res, true, newCLIPalette(false), "")
	if !strings.Contains(buf.String(), "Xcode  27.2  [Mac App Store · manual]") {
		t.Errorf("verbose upgrade preview missing MAS app:\n%s", buf.String())
	}
}

func TestUpgradeEmptyPlanHumanOutput(t *testing.T) {
	var buf bytes.Buffer
	writePlanHuman(&buf, planOutput{Mode: "upgrade", DryRun: true}, false, newCLIPalette(false), "")
	got := buf.String()
	if !strings.Contains(got, "Everything is up to date") {
		t.Fatalf("empty upgrade preview = %q", got)
	}
	if strings.Contains(got, "Run with --apply") {
		t.Fatalf("empty upgrade preview should not prompt --apply: %q", got)
	}
}

func TestCleanPlanHumanShortensHomeAndShowsSafeHint(t *testing.T) {
	res := planOutput{
		Mode:         "clean",
		DryRun:       true,
		TrashFirst:   true,
		DeletionMode: "trash",
		Summary: planSummaryOutput{
			TotalEntries:      2,
			ExecutableEntries: 2,
			TotalItems:        2,
			ExecutableItems:   2,
			EstimatedBytes:    3_000_000_000,
		},
		Entries: []planEntryOutput{
			{
				ID: "go-build-cache", Name: "Go Build Cache", Kind: "cleanup", Category: "dev-caches",
				Risk: "safe", Allowed: true, DeletionMode: "trash", EstimatedBytes: 1_000_000_000,
				Items: []planItemOutput{{Target: "/Users/alice/Library/Caches/go-build", Bytes: 1_000_000_000, Selected: true, Executable: true}},
			},
			{
				ID: "xcode-ios", Name: "Xcode iOS", Kind: "cleanup", Category: "ios-devices",
				Risk: "caution", Allowed: true, DeletionMode: "trash", EstimatedBytes: 2_000_000_000,
				Items: []planItemOutput{{Target: "/Users/alice/Library/Developer/Xcode/iOS", Bytes: 2_000_000_000, Selected: true, Executable: true}},
			},
		},
	}
	var buf bytes.Buffer
	writePlanHuman(&buf, res, false, newCLIPalette(false), "/Users/alice")
	got := buf.String()
	for _, want := range []string{
		"1 safe, 1 caution",
		"~/Library/Caches/go-build",
		"`ddup clean --risk safe` for safe-only (1.00 GB)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("clean preview missing %q:\n%s", want, got)
		}
	}
}

func TestUpgradeMutationHumanOutput(t *testing.T) {
	now := time.Now()
	res := mutationOutput{
		Mode:         "upgrade",
		Applied:      true,
		TrashFirst:   true,
		DeletionMode: "trash",
		StartedAt:    now,
		FinishedAt:   now.Add(4200 * time.Millisecond),
		AuditRecords: 3,
		Entries: []mutationEntryOutput{
			{
				ID: "brew-casks", Name: "Homebrew Casks", Kind: "upgrade", Risk: "caution", Status: engine.ExecStatusExecuted,
				Results: []executionItemOutput{
					{Target: "codex", Title: "codex", CurrentVersion: "0.179.0", LatestVersion: "0.180.0", Action: "run", Status: primitives.StatusOK},
				},
			},
			{
				ID: "macos-sparkle-apps", Name: "macOS Sparkle Apps", Kind: "upgrade", Risk: "caution", Status: engine.ExecStatusExecuted,
				Results: []executionItemOutput{
					{
						Target: "/Applications/Surge.app", Title: "Surge",
						CurrentVersion: "6.12.0", LatestVersion: "6.13.1",
						Action: "upgrade", Status: primitives.StatusSkipped,
						metadata: map[string]string{"source": "sparkle", "download_url": "https://dl.nssurge.com/surge.zip"},
					},
				},
				Diagnostics: []diagnosticOutput{
					{Level: "info", Code: primitives.CodeManualInstall, Target: "/Applications/Surge.app", Message: "Surge 6.12.0 -> 6.13.1; automatic installation is not performed"},
				},
			},
		},
	}

	var buf bytes.Buffer
	writeMutationHuman(&buf, res, false, newCLIPalette(false), "")
	got := buf.String()

	for _, forbidden := range []string{"0 B reclaimed", "deletion mode: trash", "manual_install"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("upgrade apply output should not contain %q:\n%s", forbidden, got)
		}
	}
	for _, want := range []string{
		"1 updated, 1 skipped",
		"in 4.2s",
		"codex  0.179.0 → 0.180.0",
		"Surge  6.12.0 → 6.13.1  (manual update)",
		"https://dl.nssurge.com/surge.zip",
		"manual/skipped",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("upgrade apply output missing %q:\n%s", want, got)
		}
	}
}

func TestMonitorHumanFormatsBytesAndRates(t *testing.T) {
	out := monitorOutput{
		Snapshot: monitor.Snapshot{
			Timestamp: time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC),
			Host:      monitor.HostInfo{Hostname: "macbook"},
			Health:    monitor.HealthScore{Score: 92, Tier: "Excellent"},
			CPU:       monitor.CPUStats{UsageAvailable: true, UsagePercent: 18.5, LoadAvg: [3]float64{1.1, 1.2, 1.3}, Status: monitor.StatusAvailable},
			Memory:    monitor.MemoryStats{UsedPercent: 50, UsedBytes: 16_000_000_000, TotalBytes: 32_000_000_000, PressureLevel: "Normal", Status: monitor.StatusAvailable},
			Disk:      monitor.DiskStats{MountPoint: "/", UsedPercent: 40, UsedBytes: 200_000_000_000, TotalBytes: 500_000_000_000, Status: monitor.StatusAvailable},
			Network:   monitor.NetworkStats{ActiveInterface: "en0", RxBytesPerSec: 1_500_000, TxBytesPerSec: 250_000, Status: monitor.StatusAvailable},
			Thermal:   monitor.ThermalStats{ThermalLevel: "Normal", Status: monitor.StatusAvailable},
			GPU:       monitor.GPUStats{Name: "Apple M4", Status: monitor.StatusAvailable},
		},
	}
	var buf bytes.Buffer
	writeMonitorHuman(&buf, out, false, newCLIPalette(false))
	got := buf.String()
	for _, want := range []string{"16.00 GB / 32.00 GB", "200.00 GB / 500.00 GB", "1.5 MB/s", "250.0 KB/s"} {
		if !strings.Contains(got, want) {
			t.Errorf("monitor human output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "16000000000") {
		t.Errorf("monitor human output leaked raw byte count:\n%s", got)
	}
}

func TestCLIProgressLifecycle(t *testing.T) {
	// Disabled progress writes nothing.
	var disabledBuf bytes.Buffer
	dp := startCLIProgress(&disabledBuf, false, false, "Checking upgrades")
	dp.OnProgress(engine.ProgressEvent{Kind: engine.ProgressStarted, Total: 2})
	dp.Stop()
	if disabledBuf.Len() != 0 {
		t.Fatalf("disabled progress wrote %q", disabledBuf.String())
	}

	// Enabled progress draws transient updates and clears cleanly on Stop.
	var buf bytes.Buffer
	p := startCLIProgress(&buf, true, true, "Checking upgrades")
	p.OnProgress(engine.ProgressEvent{Kind: engine.ProgressStarted, Total: 3})
	p.OnProgress(engine.ProgressEvent{Kind: engine.ProgressEntryStarted, EntryID: "brew-casks", EntryName: "Homebrew Casks"})
	time.Sleep(150 * time.Millisecond)
	p.OnProgress(engine.ProgressEvent{Kind: engine.ProgressEntryCompleted, EntryID: "brew-casks", Completed: 1, Total: 3})
	p.Stop()
	// Calling Stop twice is idempotent.
	p.Stop()

	got := buf.String()
	if !strings.Contains(got, "Checking upgrades") {
		t.Fatalf("progress output missing label: %q", got)
	}
	if !strings.HasSuffix(got, "\r\x1b[2K") {
		t.Fatalf("progress did not clear line on Stop: %q", got)
	}
}

func TestTruncateRunesUTF8Safe(t *testing.T) {
	if got := truncateRunes("你好世界测试", 4); got != "你好世…" {
		t.Fatalf("truncateRunes CJK = %q, want 你好世…", got)
	}
	if got := truncateRunes("short", 10); got != "short" {
		t.Fatalf("truncateRunes short = %q", got)
	}
}

func TestUpgradeMutationHidesDiscoveryOnlyMASUnlessVerbose(t *testing.T) {
	res := mutationOutput{
		Mode:         "upgrade",
		Applied:      true,
		AuditRecords: 2,
		Entries: []mutationEntryOutput{{
			ID: "macos-sparkle-apps", Name: "macOS Sparkle Apps", Kind: "upgrade", Risk: "caution", Status: engine.ExecStatusExecuted,
			Results: []executionItemOutput{
				{
					Target: "/Applications/Surge.app", Title: "Surge",
					CurrentVersion: "6.12.0", LatestVersion: "6.13.1",
					Action: "upgrade", Status: primitives.StatusSkipped,
					metadata: map[string]string{"source": "sparkle", "download_url": "https://dl.nssurge.com/surge.zip"},
				},
				{
					Target: "/Applications/Xcode.app", Title: "Xcode",
					CurrentVersion: "27.2",
					Action: "upgrade", Status: primitives.StatusSkipped,
					metadata: map[string]string{"source": "mas"},
				},
			},
			Diagnostics: []diagnosticOutput{
				{Level: "info", Code: primitives.CodeManualInstall, Target: "/Applications/Xcode.app", Message: "Xcode 27.2; managed by Mac App Store"},
			},
		}},
	}
	var compact bytes.Buffer
	writeMutationHuman(&compact, res, false, newCLIPalette(false), "")
	if strings.Contains(compact.String(), "Xcode") {
		t.Errorf("compact apply output should hide discovery-only MAS app:\n%s", compact.String())
	}
	if !strings.Contains(compact.String(), "hidden: 1 managed app(s)") {
		t.Errorf("compact apply output missing hidden note:\n%s", compact.String())
	}
	var verbose bytes.Buffer
	writeMutationHuman(&verbose, res, true, newCLIPalette(false), "")
	if !strings.Contains(verbose.String(), "Xcode  27.2  (Mac App Store · manual)") {
		t.Errorf("verbose apply output should include MAS app:\n%s", verbose.String())
	}
}

func TestUpgradePickerInteractiveState(t *testing.T) {
	plan := planOutput{
		Mode: "upgrade",
		Entries: []planEntryOutput{
			{
				ID: "brew-casks", Name: "Homebrew Casks", Allowed: true,
				Items: []planItemOutput{
					{ID: "codex", Title: "codex", Target: "codex", CurrentVersion: "0.179.0", LatestVersion: "0.180.0", Selected: true, Executable: true},
					{ID: "orbstack", Title: "orbstack", Target: "orbstack", CurrentVersion: "2.2.5", LatestVersion: "2.3.2", Selected: true, Executable: true},
				},
			},
			{
				ID: "macos-sparkle-apps", Name: "macOS Sparkle Apps", Allowed: true,
				Items: []planItemOutput{
					{ID: "surge", Title: "Surge", Target: "/Applications/Surge.app", CurrentVersion: "6.12.0", LatestVersion: "6.13.1", Selected: true, Executable: true, Metadata: map[string]string{"source": "sparkle", "download_url": "https://dl.nssurge.com/surge.zip"}},
				},
			},
		},
	}
	m := newUpgradePickerModel(plan, false, newCLIPalette(false))
	if len(m.items) != 2 || m.selectedCount() != 2 || len(m.manual) != 1 {
		t.Fatalf("picker init items=%d selected=%d manual=%d", len(m.items), m.selectedCount(), len(m.manual))
	}
	view := m.View().Content
	for _, want := range []string{"Select upgrades to apply (2/2 selected)", "codex", "orbstack", "Manual updates", "https://dl.nssurge.com/surge.zip"} {
		if !strings.Contains(view, want) {
			t.Errorf("picker view missing %q:\n%s", want, view)
		}
	}

	// Move down to orbstack and uncheck it with space.
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	if m.selectedCount() != 1 || m.items[1].selected {
		t.Fatalf("after uncheck: selected=%d items=%+v", m.selectedCount(), m.items)
	}

	// Confirm with enter -> only codex selected, and View clears cleanly.
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !m.confirmed {
		t.Fatalf("enter did not confirm: confirmed=%v cmd=%v", m.confirmed, cmd)
	}
	if m.View().Content != "" {
		t.Fatalf("completed picker view should clear, got %q", m.View().Content)
	}
	sel := m.selection()
	if !sel.Confirmed || len(sel.EntryIDs) != 1 || sel.EntryIDs[0] != "brew-casks" || len(sel.ItemIDs["brew-casks"]) != 1 || sel.ItemIDs["brew-casks"][0] != "codex" {
		t.Fatalf("unexpected selection: %+v", sel)
	}

	// Toggle all off and pressing enter shows notice instead of quitting.
	m2 := newUpgradePickerModel(plan, false, newCLIPalette(false))
	m2.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if m2.selectedCount() != 0 {
		t.Fatalf("a did not deselect all: %d", m2.selectedCount())
	}
	_, cmd = m2.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil || m2.confirmed || m2.notice == "" {
		t.Fatalf("enter with 0 selected should warn, not confirm: confirmed=%v notice=%q", m2.confirmed, m2.notice)
	}
	// Esc cancels cleanly.
	_, cmd = m2.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd == nil || !m2.cancelled || m2.selection().Confirmed {
		t.Fatalf("esc did not cancel cleanly")
	}
}

func TestCleanPickerSafeDefaultsAndSelection(t *testing.T) {
	plan := planOutput{
		Mode:       "clean",
		TrashFirst: true,
		Entries: []planEntryOutput{
			{ID: "safe-cache", Name: "Safe Cache", Risk: "safe", Allowed: true, EstimatedBytes: 2_000_000},
			{ID: "caution-xcode", Name: "Xcode DeviceSupport", Risk: "caution", Allowed: true, EstimatedBytes: 5_000_000},
			{ID: "danger-db", Name: "Danger DB", Risk: "destructive", Allowed: false, BlockedReason: "policy disallows destructive", EstimatedBytes: 1_000_000},
		},
	}
	m := newCleanPickerModel(plan, false, newCLIPalette(false), "")
	// Only safe entry is pre-selected by default.
	selCount, selBytes, hasDest := m.selectedStats()
	if selCount != 1 || selBytes != 2_000_000 || hasDest {
		t.Fatalf("initial clean picker stats = (%d, %d, %v), want (1, 2000000, false)", selCount, selBytes, hasDest)
	}
	// Cursor 0 is largest entry (caution-xcode); space opts it in.
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	selCount, selBytes, _ = m.selectedStats()
	if selCount != 2 || selBytes != 7_000_000 {
		t.Fatalf("after opting in caution: (%d, %d)", selCount, selBytes)
	}
	// 's' resets back to safe-only.
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	selCount, _, _ = m.selectedStats()
	if selCount != 1 {
		t.Fatalf("after s (safe only): count=%d, want 1", selCount)
	}
	// Trying to toggle policy-blocked destructive entry shows notice.
	m.cursor = 2
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	if m.notice == "" || m.entries[2].selected {
		t.Fatalf("blocked destructive entry should not be toggled: notice=%q selected=%v", m.notice, m.entries[2].selected)
	}
	// Confirm returns only safe-cache.
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !m.confirmed {
		t.Fatalf("enter did not confirm clean picker")
	}
	sel := m.selection()
	if !sel.Confirmed || len(sel.EntryIDs) != 1 || sel.EntryIDs[0] != "safe-cache" {
		t.Fatalf("unexpected clean selection: %+v", sel)
	}
}

func TestUninstallPickerSearchAndProtect(t *testing.T) {
	inv := &apps.Inventory{
		Items: []apps.SoftwareItem{
			{ID: "app:safari", Name: "Safari", Kind: apps.KindApp, Protected: true, ProtectReason: "macOS system app", TotalBytes: 100},
			{ID: "app:cursor", Name: "Cursor", Kind: apps.KindApp, TotalBytes: 700_000_000},
			{ID: "cli:local/demo", Name: "demo", Kind: apps.KindCLI, TotalBytes: 5_000},
		},
	}
	m := newUninstallPickerModel(inv, time.Now, newCLIPalette(false))
	// Protected item cannot be selected.
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	if m.notice == "" || len(m.selected) != 0 {
		t.Fatalf("protected item should not be selectable: notice=%q sel=%v", m.notice, m.selected)
	}
	// '/' search narrows to Cursor, Enter exits search, Space selects, Enter confirms.
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "cur" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.visible()) != 1 || m.visible()[0].ID != "app:cursor" {
		t.Fatalf("search visible = %+v", m.visible())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || !m.confirmed {
		t.Fatalf("uninstall picker did not confirm")
	}
	ids := m.selectedIDs()
	if len(ids) != 1 || ids[0] != "app:cursor" {
		t.Fatalf("selectedIDs = %v, want [app:cursor]", ids)
	}
}
