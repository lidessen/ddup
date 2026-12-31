package main

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/registry"
)

func registryEntry(view RegistryViewDTO, id string) (RegistryEntryDTO, bool) {
	for _, e := range view.Entries {
		if e.ID == id {
			return e, true
		}
	}
	return RegistryEntryDTO{}, false
}

func findRegistryEntry(entries []registry.Entry, id string) (registry.Entry, bool) {
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	return registry.Entry{}, false
}

func TestPrimitiveDTOHTTPSummaryAndSpec(t *testing.T) {
	dto := primitiveDTO(registry.PrimitiveSpec{
		Type: registry.PrimitiveHTTPRelease,
		HTTPRelease: &registry.HTTPReleaseSpec{
			URL:                "https://example.com/releases",
			AssetPattern:       "*.zip",
			InstallPath:        "~/bin/tool",
			Format:             "json",
			JSONVersionField:   "tag_name",
			CurrentVersionArgs: []string{"--version"},
			Headers:            map[string]string{"Accept": "application/json"},
		},
	})
	if dto.Type != "http.release" {
		t.Fatalf("type = %q", dto.Type)
	}
	if dto.Summary != "http.release: https://example.com/releases" {
		t.Fatalf("summary = %q", dto.Summary)
	}
	if dto.Spec["url"] != "https://example.com/releases" || dto.Spec["assetPattern"] != "*.zip" ||
		dto.Spec["installPath"] != "~/bin/tool" || dto.Spec["jsonVersionField"] != "tag_name" {
		t.Fatalf("spec = %#v", dto.Spec)
	}
	headers, ok := dto.Spec["headers"].(map[string]string)
	if !ok || headers["Accept"] != "application/json" {
		t.Fatalf("headers spec = %#v", dto.Spec["headers"])
	}
}

func TestGetRegistryBuiltins(t *testing.T) {
	home := t.TempDir()
	b := newTestBridge(t, BridgeOptions{HomeDir: home})
	view, err := b.GetRegistry()
	if err != nil {
		t.Fatalf("GetRegistry: %v", err)
	}
	if len(view.Entries) == 0 {
		t.Fatal("no registry entries")
	}
	if !sort.StringsAreSorted(view.Categories) {
		t.Fatalf("categories are not sorted: %v", view.Categories)
	}
	if view.Categories == nil {
		t.Fatal("categories must be a non-nil slice")
	}
	primitiveTypes := map[string]bool{}
	for _, e := range view.Entries {
		if e.ID == "" || e.Name == "" {
			t.Fatalf("incomplete entry: %+v", e)
		}
		switch e.Kind {
		case "cleanup", "upgrade":
		default:
			t.Fatalf("entry %s has invalid kind %q", e.ID, e.Kind)
		}
		switch e.Risk {
		case "safe", "caution", "destructive":
		default:
			t.Fatalf("entry %s has invalid risk %q", e.ID, e.Risk)
		}
		if e.Source != "builtin" {
			t.Fatalf("entry %s source = %q, want builtin", e.ID, e.Source)
		}
		if e.Overridden {
			t.Fatalf("entry %s overridden with no overrides", e.ID)
		}
		if e.Enabled != e.EnabledByDefault {
			t.Fatalf("entry %s enabled = %v, enabledByDefault = %v", e.ID, e.Enabled, e.EnabledByDefault)
		}
		if e.Platforms == nil || e.Tags == nil || e.Detect.Binaries == nil || e.Detect.Paths == nil ||
			e.Detect.Bundles == nil || e.Detect.Env == nil {
			t.Fatalf("entry %s has nil slices: %+v", e.ID, e)
		}
		if e.Primitive.Type == "" || e.Primitive.Summary == "" || e.Primitive.Spec == nil {
			t.Fatalf("entry %s primitive = %+v", e.ID, e.Primitive)
		}
		primitiveTypes[e.Primitive.Type] = true
	}
	for _, want := range []string{"fs", "cmd", "git.worktree", "app.bundle"} {
		if !primitiveTypes[want] {
			t.Errorf("no builtin entry uses primitive %q; got %v", want, primitiveTypes)
		}
	}

	c := view.Counts
	if c.Total != len(view.Entries) || c.Builtin != c.Total || c.Custom != 0 {
		t.Fatalf("counts = %+v entries=%d", c, len(view.Entries))
	}
	if c.Cleanup+c.Upgrade != c.Total {
		t.Fatalf("kind counts = %+v", c)
	}
	if c.Safe+c.Caution+c.Destructive != c.Total {
		t.Fatalf("risk counts = %+v", c)
	}
	if c.Enabled+c.Disabled != c.Total {
		t.Fatalf("enabled counts = %+v", c)
	}
	if c.RequiresFDA < 0 || c.RequiresFDA > c.Total {
		t.Fatalf("requiresFda count = %d", c.RequiresFDA)
	}
	if len(view.Categories) == 0 {
		t.Fatal("no categories")
	}

	goCache, ok := registryEntry(view, "go-build-cache")
	if !ok {
		t.Fatal("missing go-build-cache")
	}
	if goCache.Kind != "cleanup" || goCache.Primitive.Type != "fs" || goCache.RequiresFDA {
		t.Fatalf("go-build-cache = %+v", goCache)
	}
	paths, ok := goCache.Primitive.Spec["paths"].([]string)
	if !ok || len(paths) == 0 {
		t.Fatalf("go-build-cache paths spec = %#v", goCache.Primitive.Spec["paths"])
	}
	if !strings.Contains(goCache.Primitive.Summary, "fs trash:") {
		t.Fatalf("go-build-cache summary = %q", goCache.Primitive.Summary)
	}

	brew, ok := registryEntry(view, "brew-formulae")
	if !ok {
		t.Fatal("missing brew-formulae")
	}
	if brew.Kind != "upgrade" || brew.Risk != "caution" || brew.Primitive.Type != "cmd" {
		t.Fatalf("brew-formulae = %+v", brew)
	}
	if !strings.Contains(brew.Primitive.Summary, "cmd probe brew outdated") ||
		!strings.Contains(brew.Primitive.Summary, "-> run brew upgrade") {
		t.Fatalf("brew-formulae summary = %q", brew.Primitive.Summary)
	}
	probe, ok := brew.Primitive.Spec["probe"].(map[string]any)
	if !ok {
		t.Fatalf("brew-formulae probe spec = %#v", brew.Primitive.Spec["probe"])
	}
	if probe["command"] != "brew" || probe["jsonPath"] != "formulae" {
		t.Fatalf("brew-formulae probe = %#v", probe)
	}
	run, ok := brew.Primitive.Spec["run"].(map[string]any)
	if !ok || run["command"] != "brew" || run["perItem"] != true {
		t.Fatalf("brew-formulae run spec = %#v", run)
	}
}

func TestGetRegistryCustomEntryAndRiskRaise(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".config", "ddup", "config.yaml")
	content := `version: 1
overrides:
  coresimulator-caches:
    risk: caution
    tags: [ios, raised]
entries:
  - id: custom-cleanup
    name: Custom Cleanup
    description: custom test cleanup
    kind: cleanup
    category: custom-cat
    risk: safe
    enabled_by_default: true
    platforms: [darwin, linux]
    tags: [custom]
    requires_fda: true
    notes: needs FDA
    primitive:
      type: fs
      fs:
        paths: ["~/custom-cache"]
        patterns: ["*.tmp"]
        action: trash
`
	writeFileString(t, path, content)
	b := newTestBridge(t, BridgeOptions{HomeDir: home})
	view, err := b.GetRegistry()
	if err != nil {
		t.Fatalf("GetRegistry: %v", err)
	}
	raised, ok := registryEntry(view, "coresimulator-caches")
	if !ok {
		t.Fatal("missing coresimulator-caches")
	}
	if raised.Risk != "caution" || !raised.Overridden || raised.Source != "builtin" {
		t.Fatalf("raised entry = %+v", raised)
	}
	if len(raised.Tags) != 2 || raised.Tags[1] != "raised" {
		t.Fatalf("raised tags = %v", raised.Tags)
	}

	custom, ok := registryEntry(view, "custom-cleanup")
	if !ok {
		t.Fatal("missing custom-cleanup")
	}
	if custom.Source != "custom" || custom.Overridden || !custom.Enabled ||
		custom.Category != "custom-cat" || !custom.RequiresFDA || custom.Notes != "needs FDA" {
		t.Fatalf("custom entry = %+v", custom)
	}
	if custom.Primitive.Type != "fs" || !strings.Contains(custom.Primitive.Summary, "*.tmp") {
		t.Fatalf("custom primitive = %+v", custom.Primitive)
	}
	if patterns, ok := custom.Primitive.Spec["patterns"].([]string); !ok || len(patterns) != 1 || patterns[0] != "*.tmp" {
		t.Fatalf("custom patterns = %#v", custom.Primitive.Spec["patterns"])
	}
	if view.Counts.Custom != 1 || view.Counts.RequiresFDA < 1 {
		t.Fatalf("counts = %+v", view.Counts)
	}
	foundCategory := false
	for _, c := range view.Categories {
		if c == "custom-cat" {
			foundCategory = true
		}
	}
	if !foundCategory {
		t.Fatalf("categories = %v, missing custom-cat", view.Categories)
	}
}
