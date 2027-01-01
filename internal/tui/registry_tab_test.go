package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/registry"
)

func TestRegistryTabListsFiltersAndOpensDetails(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	press(m, "4")
	tab := m.tabs[tabRegistry].(*registryTab)

	view := plainView(m)
	for _, want := range []string{
		"Registry — 5 entries · filter: all · showing 5",
		"RISK", "ID", "NAME", "KIND", "CATEGORY", "SOURCE", "ENABLED",
		"big", "Dangerous Cleanup", "brew", "Homebrew Outdated",
		"cache", "User Caches", "logs", "Old Logs", "npm", "Global npm",
		"cleanup", "upgrade", "builtin", "custom", "yes", "no",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("registry view missing %q:\n%s", want, view)
		}
	}
	assertViewFits(t, m)

	// Sorted by ID: big, brew, cache, logs, npm.
	if tab.cursor != 0 || tab.filtered()[0].ID != "big" {
		t.Fatalf("initial registry cursor=%d first=%q", tab.cursor, tab.filtered()[0].ID)
	}
	cmd := press(m, "enter")
	if cmd == nil {
		t.Fatal("enter returned nil")
	}
	msg, ok := cmd().(detailRequestMsg)
	if !ok {
		t.Fatalf("enter returned %T, want detailRequestMsg", msg)
	}
	send(m, msg)
	view = plainView(m)
	for _, want := range []string{
		"Registry entry: big",
		"Dangerous Cleanup",
		"Removes everything in the target directory",
		"Risk: destructive",
		"Enabled by default: no",
		"Source: custom",
		"Primitive: fs",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("registry detail missing %q:\n%s", want, view)
		}
	}
	press(m, "esc")
	if m.dialog != nil {
		t.Fatal("esc did not close registry detail")
	}

	// Cycle filters: cleanup -> upgrade -> all.
	press(m, "f")
	if registryFilters[tab.filter] != "cleanup" {
		t.Fatalf("filter = %q", registryFilters[tab.filter])
	}
	view = plainView(m)
	if !strings.Contains(view, "filter: cleanup · showing 3") {
		t.Fatalf("cleanup filter summary:\n%s", view)
	}
	if strings.Contains(view, "Homebrew Outdated") || strings.Contains(view, "Global npm") {
		t.Fatalf("cleanup filter leaked upgrade entries:\n%s", view)
	}
	if tab.cursor != 0 || tab.scroll != 0 {
		t.Fatalf("filter change did not reset cursor/scroll: %d/%d", tab.cursor, tab.scroll)
	}

	press(m, "f")
	if registryFilters[tab.filter] != "upgrade" {
		t.Fatalf("filter = %q", registryFilters[tab.filter])
	}
	view = plainView(m)
	if !strings.Contains(view, "filter: upgrade · showing 2") {
		t.Fatalf("upgrade filter summary:\n%s", view)
	}
	if !strings.Contains(view, "Homebrew Outdated") || strings.Contains(view, "User Caches") {
		t.Fatalf("upgrade filter entries wrong:\n%s", view)
	}

	press(m, "f")
	if registryFilters[tab.filter] != "all" {
		t.Fatalf("filter = %q", registryFilters[tab.filter])
	}

	// Navigation clamps at both ends.
	press(m, "up")
	if tab.cursor != 0 {
		t.Fatalf("cursor = %d after up at top", tab.cursor)
	}
	press(m, "end")
	if tab.cursor != 4 {
		t.Fatalf("end cursor = %d, want 4", tab.cursor)
	}
	press(m, "down")
	if tab.cursor != 4 {
		t.Fatalf("cursor = %d after down at bottom", tab.cursor)
	}
	press(m, "home")
	if tab.cursor != 0 {
		t.Fatalf("home cursor = %d, want 0", tab.cursor)
	}
	press(m, "down")
	if tab.cursor != 1 {
		t.Fatalf("down cursor = %d, want 1", tab.cursor)
	}
}

func TestRegistryTabEmptyFilterAndScroll(t *testing.T) {
	entries := []registry.Entry{sampleEntries()[0], sampleEntries()[1]}
	m := newTestModel(t, Options{Entries: entries})
	press(m, "4")
	press(m, "f")
	press(m, "f")
	view := plainView(m)
	if !strings.Contains(view, "filter: upgrade · showing 0") || !strings.Contains(view, "No entries match this filter.") {
		t.Fatalf("empty upgrade filter view:\n%s", view)
	}
	tab := m.tabs[tabRegistry].(*registryTab)
	if cmd := press(m, "enter"); cmd != nil {
		t.Fatal("enter on empty filter returned a command")
	}
	if cmd := press(m, "down"); cmd != nil {
		t.Fatal("down on empty filter returned a command")
	}
	press(m, "f") // back to all

	// Scrolling with many entries keeps the cursor visible.
	many := newTestModel(t, Options{Entries: manyEntries(40)})
	press(many, "4")
	send(many, tea.WindowSizeMsg{Width: 90, Height: 14})
	plainView(many)
	tab = many.tabs[tabRegistry].(*registryTab)
	press(many, "end")
	view = plainView(many)
	if tab.cursor != 39 || tab.scroll == 0 {
		t.Fatalf("end cursor=%d scroll=%d", tab.cursor, tab.scroll)
	}
	if !strings.Contains(view, "entry-b39") {
		t.Fatalf("end view missing last entry:\n%s", view)
	}
	if strings.Contains(view, "entry-a0") {
		t.Fatalf("end view should not show first entry:\n%s", view)
	}
	press(many, "home")
	view = plainView(many)
	if tab.cursor != 0 || tab.scroll != 0 || !strings.Contains(view, "entry-a0") {
		t.Fatalf("home view missing first entry:\n%s", view)
	}
	press(many, "pgdown")
	if tab.cursor == 0 {
		t.Fatal("pgdown did not move the cursor")
	}
	press(many, "pgup")
	assertViewFits(t, many)
}

func TestRegistryTabNarrowWidths(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	press(m, "4")
	for _, size := range []tea.WindowSizeMsg{
		{Width: 60, Height: 12},
		{Width: 35, Height: 8},
		{Width: 120, Height: 30},
	} {
		send(m, size)
		plainView(m)
		assertViewFits(t, m)
	}
}

func TestRegistryTabFuzzySearch(t *testing.T) {
	m := newTestModel(t, Options{Entries: sampleEntries()})
	press(m, "4")
	tab := m.tabs[tabRegistry].(*registryTab)

	press(m, "/")
	if !tab.CapturesTextInput() {
		t.Fatal("registry search should capture text input")
	}
	for _, ch := range []string{"b", "r", "w"} {
		press(m, ch)
	}
	if got := len(tab.filtered()); got != 1 || tab.filtered()[0].ID != "brew" {
		t.Fatalf("registry search filtered = %+v, want [brew]", tab.filtered())
	}
	press(m, "enter")
	if tab.CapturesTextInput() || tab.searchStr != "brw" {
		t.Fatalf("after enter: searchOn=%v searchStr=%q", tab.searchOn, tab.searchStr)
	}
	press(m, "esc")
	if tab.searchStr != "" || len(tab.filtered()) != 5 {
		t.Fatalf("esc did not clear registry search: str=%q len=%d", tab.searchStr, len(tab.filtered()))
	}
}

func TestRegistryTabDiagnosticsReflectConfigHealth(t *testing.T) {
	disabled := false
	cfg := config.DefaultConfig()
	cfg.Overrides = map[string]registry.Override{"cache": {Enabled: &disabled}}
	m := newTestModel(t, Options{
		Config:       cfg,
		ConfigPath:   "/tmp/config.yaml",
		ConfigExists: true,
		Entries:      sampleEntries(),
	})
	press(m, "4")
	valid := m.tabs[tabRegistry].(*registryTab).diagnostics
	if valid.status() != "OK" || len(valid.Warnings) != 0 || len(valid.Errors) != 0 {
		t.Fatalf("valid config diagnostics = %+v", valid)
	}
	if valid.ValidEntries != 5 || valid.BuiltinEntries != 3 || valid.CustomEntries != 2 ||
		valid.OverrideCount != 1 || !valid.ConfigValid || valid.ConfigLabel != "/tmp/config.yaml" {
		t.Fatalf("valid config diagnostics fields = %+v", valid)
	}
	if view := plainView(m); !strings.Contains(view, "VALIDATION DIAGNOSTICS: OK") {
		t.Fatalf("diagnostics status not rendered:\n%s", view)
	}

	// Invalid config reports explicit errors.
	bad := config.DefaultConfig()
	bad.Safety.MaxConcurrency = 0
	m2 := newTestModel(t, Options{
		Config:       bad,
		ConfigPath:   "/tmp/bad.yaml",
		ConfigExists: true,
		Entries:      sampleEntries(),
	})
	press(m2, "4")
	invalid := m2.tabs[tabRegistry].(*registryTab).diagnostics
	if invalid.status() != "FAILED" || invalid.ConfigValid {
		t.Fatalf("invalid config diagnostics = %+v", invalid)
	}
	if len(invalid.Errors) == 0 || !strings.Contains(strings.Join(invalid.Errors, "\n"), "max_concurrency") {
		t.Fatalf("invalid config errors = %v", invalid.Errors)
	}

	// A missing config file and an unmatched override surface warnings.
	missing := config.DefaultConfig()
	missing.Overrides = map[string]registry.Override{"ghost-entry": {Enabled: &disabled}}
	m3 := newTestModel(t, Options{
		Config:       missing,
		ConfigPath:   "/tmp/missing.yaml",
		ConfigExists: false,
		Entries:      sampleEntries(),
	})
	press(m3, "4")
	warnings := m3.tabs[tabRegistry].(*registryTab).diagnostics
	if warnings.status() != "ATTENTION" || warnings.ConfigValid {
		t.Fatalf("missing config diagnostics = %+v", warnings)
	}
	joined := strings.Join(warnings.Warnings, "\n")
	if !strings.Contains(joined, "missing: /tmp/missing.yaml") || !strings.Contains(joined, "ghost-entry") {
		t.Fatalf("missing config warnings = %v", warnings.Warnings)
	}
	assertViewFits(t, m3)
}
