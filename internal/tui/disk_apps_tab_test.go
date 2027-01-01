package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/apps"
)

func TestDiskTabLazyScanAndDrillDown(t *testing.T) {
	// Keep the fixture home under a /T/ path so macOS overview scans stay
	// isolated from real /Applications regardless of the host TMPDIR.
	home := filepath.Join(t.TempDir(), "T", "home")
	sub := filepath.Join(home, "big-folder")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "blob.bin"), bytes.Repeat([]byte("a"), 32*1024), 0o644); err != nil {
		t.Fatal(err)
	}

	m := newTestModel(t, Options{
		HomeDir: home,
		Entries: sampleEntries(),
	})

	// Press "6" to enter Disk tab and trigger lazy scan.
	cmd := press(m, "6")
	if m.activeTab != tabDisk {
		t.Fatalf("6 -> %v, want tabDisk", m.activeTab)
	}
	pump(t, m, cmd)

	view := plainView(m)
	if !strings.Contains(view, "Disk — Overview") || !strings.Contains(view, "big-folder") {
		t.Fatalf("disk overview missing expected folder:\n%s", view)
	}

	// Press enter to drill down into big-folder.
	drillCmd := press(m, "enter")
	pump(t, m, drillCmd)
	view = plainView(m)
	if !strings.Contains(view, "blob.bin") {
		t.Fatalf("drill-down missing blob.bin:\n%s", view)
	}

	// Press backspace to return to Overview.
	backCmd := press(m, "backspace")
	pump(t, m, backCmd)
	if !strings.Contains(plainView(m), "Disk — Overview") {
		t.Fatalf("backspace did not return to overview:\n%s", plainView(m))
	}
}

func TestAppsTabFilterSortAndSearch(t *testing.T) {
	m := newTestModel(t, Options{
		HomeDir: t.TempDir(),
		Entries: sampleEntries(),
		Now:     func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
	})
	tab := m.tabs[tabApps].(*appsTab)
	tab.loaded = true
	tab.all = []apps.SoftwareItem{
		{ID: "app:alpha", Name: "Alpha", Kind: apps.KindApp, Manager: "macos", TotalBytes: 1000, LastUsedAt: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
		{ID: "toolchain:mise/node@20", Name: "node@20", Kind: apps.KindToolchain, Manager: "mise", TotalBytes: 5000, LastUsedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)},
	}

	press(m, "7")
	if m.activeTab != tabApps {
		t.Fatalf("7 -> %v, want tabApps", m.activeTab)
	}
	view := plainView(m)
	if !strings.Contains(view, "node@20") || !strings.Contains(view, "Alpha") {
		t.Fatalf("apps tab missing items:\n%s", view)
	}

	// Filter to app only via 'f'.
	press(m, "f")
	view = plainView(m)
	if !strings.Contains(view, "kind:app") || strings.Contains(view, "node@20") {
		t.Fatalf("apps kind filter failed:\n%s", view)
	}

	// Cycle sort via 's'.
	press(m, "s")
	if !strings.Contains(plainView(m), "sort:last-used") {
		t.Fatalf("apps sort toggle failed:\n%s", plainView(m))
	}
}
