package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

// TestTUIWithRealEngineScanAndDryRunPlan exercises the Cleanup tab against the
// real shared engine and state store, proving the TUI consumes the same typed
// Scan → Plan core the CLI uses without re-implementing it.
func TestTUIWithRealEngineScanAndDryRunPlan(t *testing.T) {
	home := t.TempDir()
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	home = resolved

	cacheFile := filepath.Join(home, "cache", "a.bin")
	if err := os.MkdirAll(filepath.Dir(cacheFile), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(cacheFile, make([]byte, 100), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	entry := registry.Entry{
		ID:               "cache",
		Name:             "Cache",
		Description:      "Test cache entry",
		Kind:             registry.KindCleanup,
		Category:         "test",
		Risk:             registry.RiskSafe,
		EnabledByDefault: true,
		Platforms:        []string{runtime.GOOS},
		Tags:             []string{"test"},
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveFS,
			FS:   &registry.FSSpec{Paths: []string{filepath.Join(home, "cache", "a.bin")}, Action: "trash"},
		},
	}

	st, err := store.Open(filepath.Join(home, ".ddup", "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := config.DefaultConfig()
	eng, err := engine.New(engine.Options{
		Config:   cfg,
		Entries:  []registry.Entry{entry},
		Store:    st,
		HomeDir:  home,
		TrashDir: filepath.Join(home, ".Trash"),
		OS:       runtime.GOOS,
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	m := newTestModel(t, Options{
		Config:  cfg,
		Entries: []registry.Entry{entry},
		Engine:  eng,
		Store:   st,
		HomeDir: home,
	})
	press(m, "2")
	pump(t, m, press(m, "r"))
	tab := cleanupTab(m)
	if tab.scanReport == nil {
		t.Fatalf("scan did not populate report; status=%q", tab.status)
	}
	if tab.scanReport.TotalItems != 1 || tab.scanReport.TotalBytes != 100 {
		t.Fatalf("scan totals = %d items / %d bytes, want 1 / 100", tab.scanReport.TotalItems, tab.scanReport.TotalBytes)
	}
	view := plainView(m)
	for _, want := range []string{"cache", "Cache", "100 B", "scanned"} {
		if !strings.Contains(view, want) {
			t.Errorf("real-engine cleanup view missing %q:\n%s", want, view)
		}
	}

	pump(t, m, press(m, "p"))
	dd, ok := m.dialog.(*detailDialog)
	if !ok {
		t.Fatalf("plan preview dialog = %T, want *detailDialog", m.dialog)
	}
	if !strings.Contains(dd.title, "plan (dry run)") {
		t.Fatalf("plan dialog title = %q", dd.title)
	}
	preview := plainView(m)
	for _, want := range []string{"Dry run: yes", "[would run]"} {
		if !strings.Contains(preview, want) {
			t.Errorf("real-engine dry-run plan missing %q:\n%s", want, preview)
		}
	}
	es, ok := tab.scanReport.Entry("cache")
	if !ok || len(es.Items()) != 1 || es.Items()[0].Target != cacheFile {
		t.Fatalf("scanned items = %+v, want target %q", es.Items(), cacheFile)
	}

	// A dry-run preview must never mutate user files.
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("dry-run plan removed the target file: %v", err)
	}
}
