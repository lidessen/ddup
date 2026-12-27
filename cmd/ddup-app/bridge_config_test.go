package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
)

func TestGetConfigMissingDefaults(t *testing.T) {
	home := t.TempDir()
	b := newTestBridge(t, BridgeOptions{HomeDir: home})
	view, err := b.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	wantDefaultPath := filepath.Join(home, ".config", "ddup", "config.yaml")
	if view.Exists {
		t.Fatal("Exists = true for missing config")
	}
	if view.Path != wantDefaultPath || view.DefaultPath != wantDefaultPath {
		t.Fatalf("paths = %q default %q, want %q", view.Path, view.DefaultPath, wantDefaultPath)
	}
	if view.Format != "yaml" {
		t.Fatalf("Format = %q, want yaml", view.Format)
	}
	if view.Error != "" || view.Conflict {
		t.Fatalf("unexpected error/conflict: %q %v", view.Error, view.Conflict)
	}
	if view.Raw == "" || view.Raw != view.DefaultContent {
		t.Fatalf("Raw should equal default content:\nraw=%q\ndefault=%q", view.Raw, view.DefaultContent)
	}
	for _, want := range []string{"version: 1", "trash_first: true", "allow_destructive: false", "max_concurrency: 4"} {
		if !strings.Contains(view.DefaultContent, want) {
			t.Errorf("default content missing %q:\n%s", want, view.DefaultContent)
		}
	}
	if _, err := config.ParseYAML([]byte(view.DefaultContent)); err != nil {
		t.Fatalf("default content does not parse: %v", err)
	}
	if view.Version != 1 || !view.Safety.TrashFirst || view.Safety.AllowDestructive ||
		view.Safety.MaxConcurrency != 4 || view.Safety.ExtraProtectedPaths == nil ||
		len(view.Safety.ExtraProtectedPaths) != 0 {
		t.Fatalf("default safety = %+v version=%d", view.Safety, view.Version)
	}
	if view.OverrideCount != 0 || view.CustomEntries != 0 {
		t.Fatalf("counts = overrides %d custom %d", view.OverrideCount, view.CustomEntries)
	}

	// Explicit --config path that does not exist is also reported cleanly.
	explicit := filepath.Join(home, "custom", "ddup.yaml")
	b2 := newTestBridge(t, BridgeOptions{HomeDir: home, ConfigPath: explicit})
	view2, err := b2.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig explicit: %v", err)
	}
	if view2.Exists || view2.Path != explicit || view2.DefaultPath != explicit {
		t.Fatalf("explicit view = %+v", view2)
	}
	if view2.Raw != view2.DefaultContent {
		t.Fatal("explicit missing config should expose default content")
	}
}

func TestGetConfigExistingYAMLAndTOML(t *testing.T) {
	t.Run("yaml", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".config", "ddup", "config.yaml")
		content := `version: 1
safety:
  trash_first: false
  extra_protected_paths:
    - ~/keep
  allow_destructive: true
  max_concurrency: 2
overrides:
  go-build-cache:
    enabled: false
`
		writeFileString(t, path, content)
		b := newTestBridge(t, BridgeOptions{HomeDir: home})
		view, err := b.GetConfig()
		if err != nil {
			t.Fatalf("GetConfig: %v", err)
		}
		if !view.Exists || view.Path != path || view.Format != "yaml" || view.Raw != content {
			t.Fatalf("view header = %+v", view)
		}
		if view.Error != "" || view.Conflict {
			t.Fatalf("unexpected error: %q conflict=%v", view.Error, view.Conflict)
		}
		if view.Safety.TrashFirst || !view.Safety.AllowDestructive || view.Safety.MaxConcurrency != 2 ||
			len(view.Safety.ExtraProtectedPaths) != 1 || view.Safety.ExtraProtectedPaths[0] != "~/keep" {
			t.Fatalf("safety = %+v", view.Safety)
		}
		if view.OverrideCount != 1 {
			t.Fatalf("OverrideCount = %d, want 1", view.OverrideCount)
		}
		reg, err := b.GetRegistry()
		if err != nil {
			t.Fatalf("GetRegistry: %v", err)
		}
		entry, ok := registryEntry(reg, "go-build-cache")
		if !ok || entry.Enabled || !entry.Overridden || entry.Source != "builtin" {
			t.Fatalf("go-build-cache = %+v ok=%v", entry, ok)
		}
		if !b.engineSnapshot().Policy().AllowDestructive {
			t.Fatal("engine policy did not pick up allow_destructive")
		}
	})

	t.Run("toml", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".config", "ddup", "config.toml")
		content := `version = 1

[safety]
trash_first = false
extra_protected_paths = ["~/keep"]
allow_destructive = true
max_concurrency = 3

[overrides.go-build-cache]
enabled = false
`
		writeFileString(t, path, content)
		b := newTestBridge(t, BridgeOptions{HomeDir: home})
		view, err := b.GetConfig()
		if err != nil {
			t.Fatalf("GetConfig: %v", err)
		}
		if !view.Exists || view.Path != path || view.Format != "toml" || view.Raw != content {
			t.Fatalf("view header = %+v", view)
		}
		if view.Safety.TrashFirst || !view.Safety.AllowDestructive || view.Safety.MaxConcurrency != 3 ||
			len(view.Safety.ExtraProtectedPaths) != 1 || view.Safety.ExtraProtectedPaths[0] != "~/keep" {
			t.Fatalf("safety = %+v", view.Safety)
		}
		if view.OverrideCount != 1 {
			t.Fatalf("OverrideCount = %d", view.OverrideCount)
		}
	})

	t.Run("explicit path", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, "alt", "myconf.yaml")
		content := "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 6\n"
		writeFileString(t, path, content)
		b := newTestBridge(t, BridgeOptions{HomeDir: home, ConfigPath: path})
		view, err := b.GetConfig()
		if err != nil {
			t.Fatalf("GetConfig: %v", err)
		}
		if !view.Exists || view.Path != path || view.Safety.MaxConcurrency != 6 {
			t.Fatalf("explicit view = %+v", view)
		}
	})
}

func TestGetConfigConflictSurfacesHonestly(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "ddup")
	yamlPath := filepath.Join(dir, "config.yaml")
	tomlPath := filepath.Join(dir, "config.toml")
	writeFileString(t, yamlPath, "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 4\n")
	writeFileString(t, tomlPath, "version = 1\n\n[safety]\ntrash_first = true\nallow_destructive = false\nmax_concurrency = 4\n")

	b := newTestBridge(t, BridgeOptions{HomeDir: home})
	view, err := b.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig must not fail on conflict: %v", err)
	}
	if !view.Conflict || view.Error == "" || !strings.Contains(view.Error, "multiple config files") {
		t.Fatalf("conflict view = conflict %v error %q", view.Conflict, view.Error)
	}
	if view.Safety.TrashFirst != true || view.Safety.MaxConcurrency != 4 {
		t.Fatalf("expected default safety on conflict, got %+v", view.Safety)
	}
	if view.DefaultContent == "" {
		t.Fatal("expected default content on conflict")
	}
	// The bridge keeps working on defaults.
	if _, err := b.GetRegistry(); err != nil {
		t.Fatalf("GetRegistry after conflict: %v", err)
	}
	if _, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"go-build-cache"}}); err != nil {
		t.Fatalf("Scan after conflict: %v", err)
	}

	res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
		RawContent:   "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 2\n",
		Format:       "yaml",
		ValidateOnly: false,
	})
	if err != nil {
		t.Fatalf("ValidateAndSaveConfig returned transport error: %v", err)
	}
	if res.Valid || res.Saved || len(res.Errors) == 0 || !strings.Contains(strings.Join(res.Errors, "\n"), "multiple config files") {
		t.Fatalf("conflict save result = %+v", res)
	}
	if !pathExists(yamlPath) || !pathExists(tomlPath) {
		t.Fatal("conflict save modified existing files")
	}
}

func TestValidateAndSaveConfigYAML(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "nested", "ddup", "config.yaml")
	b := newTestBridge(t, BridgeOptions{HomeDir: home, ConfigPath: path})
	content := `version: 1
safety:
  trash_first: false
  allow_destructive: false
  max_concurrency: 2
overrides:
  go-build-cache:
    enabled: false
`

	validate, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
		RawContent:   content,
		Format:       "yaml",
		ValidateOnly: true,
	})
	if err != nil {
		t.Fatalf("validate-only: %v", err)
	}
	if !validate.Valid || validate.Saved || len(validate.Errors) != 0 {
		t.Fatalf("validate-only result = %+v", validate)
	}
	if pathExists(path) {
		t.Fatal("validate-only wrote the config file")
	}
	if validate.Path != path || validate.Format != "yaml" || validate.Config.Raw != content ||
		validate.Config.Safety.TrashFirst || validate.Config.Safety.MaxConcurrency != 2 {
		t.Fatalf("validate-only preview = %+v", validate)
	}

	saved, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{RawContent: content, Format: "yaml"})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !saved.Valid || !saved.Saved || len(saved.Errors) != 0 {
		t.Fatalf("save result = %+v", saved)
	}
	if saved.Path != path || saved.Format != "yaml" {
		t.Fatalf("save path/format = %q %q", saved.Path, saved.Format)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != content {
		t.Fatalf("saved content = %q, want %q", data, content)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("Stat parent: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o755 {
		t.Fatalf("parent dir mode = %o, want 755", dirInfo.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.yaml" {
		t.Fatalf("temp files left behind: %v", entries)
	}
	if !saved.Config.Exists || saved.Config.Path != path || saved.Config.Raw != content ||
		saved.Config.Safety.TrashFirst || saved.Config.Safety.MaxConcurrency != 2 ||
		saved.Config.OverrideCount != 1 {
		t.Fatalf("saved config view = %+v", saved.Config)
	}
	view, err := b.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if !view.Exists || view.Raw != content || view.Safety.MaxConcurrency != 2 {
		t.Fatalf("GetConfig after save = %+v", view)
	}
	reg, err := b.GetRegistry()
	if err != nil {
		t.Fatalf("GetRegistry after save: %v", err)
	}
	entry, ok := registryEntry(reg, "go-build-cache")
	if !ok || entry.Enabled || !entry.Overridden {
		t.Fatalf("go-build-cache after reload = %+v ok=%v", entry, ok)
	}
}

func TestValidateAndSaveConfigTOML(t *testing.T) {
	t.Run("explicit toml", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".config", "ddup", "config.toml")
		b := newTestBridge(t, BridgeOptions{HomeDir: home, ConfigPath: path})
		content := "version = 1\n\n[safety]\ntrash_first = false\nallow_destructive = false\nmax_concurrency = 5\n\n[overrides.go-build-cache]\nenabled = false\n"
		res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{RawContent: content, Format: "toml"})
		if err != nil {
			t.Fatalf("save toml: %v", err)
		}
		if !res.Valid || !res.Saved || res.Path != path || res.Format != "toml" {
			t.Fatalf("toml save result = %+v", res)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != content {
			t.Fatalf("saved toml = %q err=%v", data, err)
		}
		parsed, err := config.ParseTOML(data)
		if err != nil {
			t.Fatalf("saved toml does not parse: %v", err)
		}
		if len(parsed.Overrides) != 1 {
			t.Fatalf("saved toml overrides = %+v", parsed.Overrides)
		}
		view, err := b.GetConfig()
		if err != nil {
			t.Fatalf("GetConfig: %v", err)
		}
		if !view.Exists || view.Format != "toml" || view.Safety.TrashFirst || view.Safety.MaxConcurrency != 5 ||
			view.OverrideCount != 1 {
			t.Fatalf("toml view = %+v", view)
		}

		// A structured safety patch round-trips the TOML config and keeps
		// existing overrides.
		patched, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{Safety: &SafetyConfigDTO{
			TrashFirst:          true,
			ExtraProtectedPaths: []string{},
			AllowDestructive:    true,
			MaxConcurrency:      2,
		}})
		if err != nil || !patched.Valid || !patched.Saved {
			t.Fatalf("toml safety patch = %+v err=%v", patched, err)
		}
		patchedData, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile patched: %v", err)
		}
		patchedCfg, err := config.ParseTOML(patchedData)
		if err != nil {
			t.Fatalf("patched toml does not parse: %v\n%s", err, patchedData)
		}
		if patchedCfg.Safety.TrashFirst != true || !patchedCfg.Safety.AllowDestructive || patchedCfg.Safety.MaxConcurrency != 2 {
			t.Fatalf("patched toml safety = %+v", patchedCfg.Safety)
		}
		if _, ok := patchedCfg.Overrides["go-build-cache"]; !ok {
			t.Fatalf("patched toml lost override: %+v", patchedCfg.Overrides)
		}
	})

	t.Run("format derived from extension", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, "custom", "config.toml")
		b := newTestBridge(t, BridgeOptions{HomeDir: home, ConfigPath: path})
		content := "version = 1\n\n[safety]\ntrash_first = true\nallow_destructive = false\nmax_concurrency = 3\n"
		res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{RawContent: content})
		if err != nil {
			t.Fatalf("save toml without format: %v", err)
		}
		if !res.Valid || !res.Saved || res.Format != "toml" || res.Path != path {
			t.Fatalf("derived toml result = %+v", res)
		}
	})

	t.Run("safety patch picks canonical toml filename", func(t *testing.T) {
		home := t.TempDir()
		b := newTestBridge(t, BridgeOptions{HomeDir: home})
		res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
			Safety: &SafetyConfigDTO{
				TrashFirst:          false,
				ExtraProtectedPaths: []string{"~/keep"},
				AllowDestructive:    true,
				MaxConcurrency:      2,
			},
			Format: "toml",
		})
		if err != nil {
			t.Fatalf("save structured toml: %v", err)
		}
		wantPath := filepath.Join(home, ".config", "ddup", "config.toml")
		if !res.Valid || !res.Saved || res.Path != wantPath || res.Format != "toml" {
			t.Fatalf("structured toml result = %+v", res)
		}
		if pathExists(filepath.Join(home, ".config", "ddup", "config.yaml")) {
			t.Fatal("wrote config.yaml alongside config.toml")
		}
		view, err := b.GetConfig()
		if err != nil {
			t.Fatalf("GetConfig: %v", err)
		}
		if !view.Exists || view.Path != wantPath || view.Format != "toml" ||
			view.Safety.TrashFirst || !view.Safety.AllowDestructive || view.Safety.MaxConcurrency != 2 ||
			len(view.Safety.ExtraProtectedPaths) != 1 || view.Safety.ExtraProtectedPaths[0] != "~/keep" {
			t.Fatalf("toml structured view = %+v", view)
		}
	})
}

func TestValidateAndSaveConfigRejectsInvalid(t *testing.T) {
	cases := []struct {
		name    string
		req     SaveConfigRequestDTO
		wantErr string
	}{
		{
			name: "risk downgrade",
			req: SaveConfigRequestDTO{RawContent: `version: 1
overrides:
  ios-mobilesync-backups:
    risk: safe
`, Format: "yaml", ValidateOnly: true},
			wantErr: "cannot downgrade risk",
		},
		{
			name:    "unknown yaml field",
			req:     SaveConfigRequestDTO{RawContent: "version: 1\nunknown_field: true\n", Format: "yaml", ValidateOnly: true},
			wantErr: "unknown_field",
		},
		{
			name:    "unknown toml field",
			req:     SaveConfigRequestDTO{RawContent: "version = 1\nunknown_field = true\n", Format: "toml", ValidateOnly: true},
			wantErr: "strict mode",
		},
		{
			name: "max_concurrency zero",
			req: SaveConfigRequestDTO{Safety: &SafetyConfigDTO{
				TrashFirst: true, AllowDestructive: false, MaxConcurrency: 0, ExtraProtectedPaths: []string{},
			}, ValidateOnly: true},
			wantErr: "max_concurrency",
		},
		{
			name:    "unsupported format",
			req:     SaveConfigRequestDTO{RawContent: "{}", Format: "json", ValidateOnly: true},
			wantErr: "unsupported config format",
		},
		{
			name:    "both raw and safety",
			req:     SaveConfigRequestDTO{RawContent: "version: 1\n", Safety: &SafetyConfigDTO{MaxConcurrency: 4}, ValidateOnly: true},
			wantErr: "either rawContent or safety",
		},
		{
			name:    "neither raw nor safety",
			req:     SaveConfigRequestDTO{ValidateOnly: true},
			wantErr: "rawContent or safety is required",
		},
		{
			name:    "unknown override entry",
			req:     SaveConfigRequestDTO{RawContent: "version: 1\noverrides:\n  no-such-entry:\n    enabled: false\n", Format: "yaml", ValidateOnly: true},
			wantErr: "no-such-entry",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".config", "ddup", "config.yaml")
			b := newTestBridge(t, BridgeOptions{HomeDir: home})
			res, err := b.ValidateAndSaveConfig(tc.req)
			if err != nil {
				t.Fatalf("unexpected transport error: %v", err)
			}
			if res.Valid || res.Saved || len(res.Errors) == 0 {
				t.Fatalf("result = %+v", res)
			}
			if !strings.Contains(strings.Join(res.Errors, "\n"), tc.wantErr) {
				t.Fatalf("errors = %v, want substring %q", res.Errors, tc.wantErr)
			}
			if pathExists(path) {
				t.Fatal("invalid config was written")
			}
		})
	}

	t.Run("existing file is untouched on validation failure", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".config", "ddup", "config.yaml")
		original := "version: 1\nsafety:\n  trash_first: false\n  allow_destructive: false\n  max_concurrency: 3\n"
		writeFileString(t, path, original)
		b := newTestBridge(t, BridgeOptions{HomeDir: home})
		res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
			RawContent: "version: 1\nunknown_field: true\n",
			Format:     "yaml",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Valid || res.Saved {
			t.Fatalf("result = %+v", res)
		}
		data, _ := os.ReadFile(path)
		if string(data) != original {
			t.Fatalf("existing config changed: %q", data)
		}
	})

	t.Run("format mismatch against existing config", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".config", "ddup", "config.yaml")
		original := "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 4\n"
		writeFileString(t, path, original)
		b := newTestBridge(t, BridgeOptions{HomeDir: home})
		res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{
			RawContent: "version = 1\n\n[safety]\ntrash_first = true\nallow_destructive = false\nmax_concurrency = 4\n",
			Format:     "toml",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Valid || res.Saved || !strings.Contains(strings.Join(res.Errors, "\n"), "cannot save toml content") {
			t.Fatalf("format mismatch result = %+v", res)
		}
		if pathExists(filepath.Join(home, ".config", "ddup", "config.toml")) {
			t.Fatal("wrote config.toml next to config.yaml")
		}
		data, _ := os.ReadFile(path)
		if string(data) != original {
			t.Fatalf("existing config changed: %q", data)
		}
	})
}

func TestStructuredSafetyPatchPreservesConfigAndReloads(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".config", "ddup", "config.yaml")
	b := newTestBridge(t, BridgeOptions{HomeDir: home})

	initial := `version: 1
safety:
  trash_first: true
  allow_destructive: false
  max_concurrency: 4
overrides:
  go-build-cache:
    enabled: false
entries:
  - id: test-user-cleanup
    name: User Cleanup
    description: user-defined cleanup entry
    kind: cleanup
    category: user
    risk: safe
    enabled_by_default: true
    platforms: [darwin, linux]
    primitive:
      type: fs
      fs:
        paths: ["~/ddup-user-tmp"]
        action: trash
`
	first, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{RawContent: initial, Format: "yaml"})
	if err != nil || !first.Valid || !first.Saved {
		t.Fatalf("initial save = %+v err=%v", first, err)
	}
	if first.Config.OverrideCount != 1 || first.Config.CustomEntries != 1 {
		t.Fatalf("counts = %+v", first.Config)
	}

	patch := &SafetyConfigDTO{
		TrashFirst:          false,
		ExtraProtectedPaths: []string{"~/protected-by-user"},
		AllowDestructive:    true,
		MaxConcurrency:      2,
	}
	saved, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{Safety: patch})
	if err != nil || !saved.Valid || !saved.Saved {
		t.Fatalf("patch save = %+v err=%v", saved, err)
	}
	if saved.Path != path {
		t.Fatalf("patch path = %q, want %q", saved.Path, path)
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile after patch: %v", err)
	}
	if cfg.Safety.TrashFirst || !cfg.Safety.AllowDestructive || cfg.Safety.MaxConcurrency != 2 ||
		len(cfg.Safety.ExtraProtectedPaths) != 1 || cfg.Safety.ExtraProtectedPaths[0] != "~/protected-by-user" {
		t.Fatalf("reloaded config safety = %+v", cfg.Safety)
	}
	if _, ok := cfg.Overrides["go-build-cache"]; !ok {
		t.Fatalf("override lost after safety patch: %+v", cfg.Overrides)
	}
	if len(cfg.Entries) != 1 || cfg.Entries[0].ID != "test-user-cleanup" {
		t.Fatalf("custom entry lost after safety patch: %+v", cfg.Entries)
	}
	if saved.Config.OverrideCount != 1 || saved.Config.CustomEntries != 1 {
		t.Fatalf("saved view counts = %+v", saved.Config)
	}

	// The bridge's engine policy and path guard were rebuilt.
	eng := b.engineSnapshot()
	if eng.Policy().TrashFirst || !eng.Policy().AllowDestructive {
		t.Fatalf("engine policy not reloaded: %+v", eng.Policy())
	}
	entries := eng.Entries()
	if len(entries) < 40 {
		t.Fatalf("engine lost builtin entries after reload: %d", len(entries))
	}
	if _, ok := findRegistryEntry(entries, "go-build-cache"); !ok {
		t.Fatal("engine lost go-build-cache after reload")
	}
	if _, ok := findRegistryEntry(entries, "test-user-cleanup"); !ok {
		t.Fatal("engine lost custom entry after reload")
	}
	reg, err := b.GetRegistry()
	if err != nil {
		t.Fatalf("GetRegistry after patch: %v", err)
	}
	custom, ok := registryEntry(reg, "test-user-cleanup")
	if !ok || custom.Source != "custom" || !custom.Enabled || custom.Category != "user" {
		t.Fatalf("custom entry after reload = %+v ok=%v", custom, ok)
	}
	builtin, ok := registryEntry(reg, "go-build-cache")
	if !ok || builtin.Enabled || !builtin.Overridden || builtin.Source != "builtin" {
		t.Fatalf("builtin override after reload = %+v ok=%v", builtin, ok)
	}
	if reg.Counts.Custom != 1 {
		t.Fatalf("registry Custom count = %d, want 1", reg.Counts.Custom)
	}
}

func TestConfigErrorBlocksPlanAndExecuteUntilRepaired(t *testing.T) {
	const (
		validYAML = "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 2\n"
		validTOML = "version = 1\n\n[safety]\ntrash_first = true\nallow_destructive = false\nmax_concurrency = 2\n"
	)
	cfgDir := func(home string) string { return filepath.Join(home, ".config", "ddup") }
	cases := []struct {
		name        string
		setup       func(t *testing.T, home string)
		unblock     func(t *testing.T, home string)
		repairRaw   string
		repairFmt   string
		wantErrPart string
	}{
		{
			name: "malformed yaml",
			setup: func(t *testing.T, home string) {
				writeFileString(t, filepath.Join(cfgDir(home), "config.yaml"), "version: 1\nbogus_field: true\n")
			},
			repairRaw:   validYAML,
			repairFmt:   "yaml",
			wantErrPart: "invalid config",
		},
		{
			name: "malformed toml",
			setup: func(t *testing.T, home string) {
				writeFileString(t, filepath.Join(cfgDir(home), "config.toml"), "version = 1\nbogus_field = true\n")
			},
			repairRaw:   validTOML,
			repairFmt:   "toml",
			wantErrPart: "invalid config",
		},
		{
			name: "format conflict",
			setup: func(t *testing.T, home string) {
				writeFileString(t, filepath.Join(cfgDir(home), "config.yaml"), validYAML)
				writeFileString(t, filepath.Join(cfgDir(home), "config.toml"), validTOML)
			},
			unblock: func(t *testing.T, home string) {
				if err := os.Remove(filepath.Join(cfgDir(home), "config.toml")); err != nil {
					t.Fatalf("remove duplicate config: %v", err)
				}
			},
			repairRaw:   validYAML,
			repairFmt:   "yaml",
			wantErrPart: "config conflict",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			tc.setup(t, home)
			targetDir := filepath.Join(home, "work", "cache")
			writeTestFile(t, filepath.Join(targetDir, "a.bin"), 64)
			runner := &fakeExecRunner{}
			runner.run = func(_ context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
				if strings.Join(cmd.Args, " ") == "outdated" {
					return primitives.ExecOutput{Stdout: []byte(`{"packages":[{"name":"alpha","current":"1","latest":"2"}]}`)}, nil
				}
				return primitives.ExecOutput{Stdout: []byte("upgraded\n")}, nil
			}
			b := newTestBridge(t, BridgeOptions{
				HomeDir: home,
				Entries: []registry.Entry{
					fsCleanupEntry("test-safe", registry.RiskSafe, targetDir),
					cmdUpgradeEntry("test-upgrade"),
				},
				ExecRunner: runner,
			})

			assertBlocked := func(name string, err error) {
				t.Helper()
				if err == nil {
					t.Fatalf("%s succeeded while config was unusable", name)
				}
				msg := err.Error()
				if !strings.Contains(msg, tc.wantErrPart) || !strings.Contains(msg, "config") ||
					!(strings.Contains(msg, "fix") || strings.Contains(msg, "resolve")) {
					t.Fatalf("%s error = %q, want %q with fix/resolve guidance", name, msg, tc.wantErrPart)
				}
			}
			_, err := b.Plan(PlanRequestDTO{EntryIDs: []string{"test-safe"}, Kind: "cleanup"})
			assertBlocked("Plan", err)
			_, err = b.ExecuteCleanup(ExecuteRequestDTO{EntryIDs: []string{"test-safe"}, DryRun: true})
			assertBlocked("ExecuteCleanup", err)
			_, err = b.ExecuteUpgrade(ExecuteRequestDTO{EntryIDs: []string{"test-upgrade"}, DryRun: true})
			assertBlocked("ExecuteUpgrade", err)
			if !pathExists(targetDir) {
				t.Fatal("blocked ExecuteCleanup mutated disk")
			}
			if calls := runner.snapshotCalls(); len(calls) != 0 {
				t.Fatalf("blocked execution ran commands: %v", calls)
			}

			// Read/inspection surfaces stay operational for diagnosis and repair.
			if _, err := b.GetConfig(); err != nil {
				t.Fatalf("GetConfig: %v", err)
			}
			if _, err := b.GetRegistry(); err != nil {
				t.Fatalf("GetRegistry: %v", err)
			}
			if _, err := b.GetHistory(HistoryQueryDTO{}); err != nil {
				t.Fatalf("GetHistory: %v", err)
			}
			if _, err := b.GetMonitorSnapshot(); err != nil {
				t.Fatalf("GetMonitorSnapshot: %v", err)
			}
			if _, err := b.GetAwakeStatus(); err != nil {
				t.Fatalf("GetAwakeStatus: %v", err)
			}

			if tc.unblock != nil {
				tc.unblock(t, home)
			}
			res, err := b.ValidateAndSaveConfig(SaveConfigRequestDTO{RawContent: tc.repairRaw, Format: tc.repairFmt})
			if err != nil || !res.Valid || !res.Saved {
				t.Fatalf("repair save = %+v err=%v", res, err)
			}

			plan, err := b.Plan(PlanRequestDTO{EntryIDs: []string{"test-safe"}, Kind: "cleanup"})
			if err != nil {
				t.Fatalf("Plan after repair: %v", err)
			}
			if len(plan.Entries) != 1 {
				t.Fatalf("plan after repair = %+v", plan.Entries)
			}
			exec, err := b.ExecuteCleanup(ExecuteRequestDTO{PlanID: plan.PlanID})
			if err != nil {
				t.Fatalf("ExecuteCleanup after repair: %v", err)
			}
			if exec.AuditRecords < 1 || len(exec.Entries) != 1 {
				t.Fatalf("cleanup report after repair = %+v", exec)
			}
			if pathExists(targetDir) {
				t.Fatal("cleanup after repair did not run")
			}
			upgradeScan, err := b.Scan(ScanRequestDTO{EntryIDs: []string{"test-upgrade"}, Kind: "upgrade"})
			if err != nil {
				t.Fatalf("Scan upgrade after repair: %v", err)
			}
			upgradeReport, err := b.ExecuteUpgrade(ExecuteRequestDTO{
				ScanID:   upgradeScan.ScanID,
				EntryIDs: []string{"test-upgrade"},
				DryRun:   true,
			})
			if err != nil {
				t.Fatalf("ExecuteUpgrade after repair: %v", err)
			}
			if len(upgradeReport.Entries) != 1 {
				t.Fatalf("upgrade report after repair = %+v", upgradeReport.Entries)
			}
		})
	}
}

func TestStructuredSafetySaveRejectsInvalidOrConflictingConfig(t *testing.T) {
	const (
		validYAML = "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 4\n"
		validTOML = "version = 1\n\n[safety]\ntrash_first = true\nallow_destructive = false\nmax_concurrency = 4\n"
		badYAML   = "version: 1\nbogus_field: true\n"
		badTOML   = "version = 1\nbogus_field = true\n"
	)
	patch := &SafetyConfigDTO{
		TrashFirst:          false,
		ExtraProtectedPaths: []string{"~/keep"},
		AllowDestructive:    true,
		MaxConcurrency:      2,
	}
	type fileCase struct {
		name       string
		files      map[string]string
		req        SaveConfigRequestDTO
		wantErrors []string
	}
	cases := []fileCase{
		{
			name:       "malformed yaml",
			files:      map[string]string{"config.yaml": badYAML},
			req:        SaveConfigRequestDTO{Safety: patch},
			wantErrors: []string{"invalid", "raw config file first"},
		},
		{
			name:       "malformed toml",
			files:      map[string]string{"config.toml": badTOML},
			req:        SaveConfigRequestDTO{Safety: patch},
			wantErrors: []string{"invalid", "raw config file first"},
		},
		{
			name:       "format conflict",
			files:      map[string]string{"config.yaml": validYAML, "config.toml": validTOML},
			req:        SaveConfigRequestDTO{Safety: patch},
			wantErrors: []string{"multiple config files", "raw config file first"},
		},
		{
			name:       "requested format conflicts with existing file",
			files:      map[string]string{"config.yaml": validYAML},
			req:        SaveConfigRequestDTO{Safety: patch, Format: "toml"},
			wantErrors: []string{"cannot save toml content", "raw config file first"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, ".config", "ddup")
			for name, content := range tc.files {
				writeFileString(t, filepath.Join(dir, name), content)
			}
			b := newTestBridge(t, BridgeOptions{HomeDir: home})
			for _, validateOnly := range []bool{true, false} {
				req := tc.req
				req.ValidateOnly = validateOnly
				res, err := b.ValidateAndSaveConfig(req)
				if err != nil {
					t.Fatalf("ValidateAndSaveConfig(validateOnly=%v): %v", validateOnly, err)
				}
				if res.Valid || res.Saved || len(res.Errors) == 0 {
					t.Fatalf("validateOnly=%v result = %+v", validateOnly, res)
				}
				joined := strings.Join(res.Errors, "\n")
				for _, want := range tc.wantErrors {
					if !strings.Contains(joined, want) {
						t.Fatalf("validateOnly=%v errors = %v, want substring %q", validateOnly, res.Errors, want)
					}
				}
				assertConfigDirUnchanged(t, dir, tc.files)
			}
		})
	}
}

func assertConfigDirUnchanged(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	if len(entries) != len(want) {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("config dir entries = %v, want %d files", names, len(want))
	}
	for name, content := range want {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", name, err)
		}
		if string(data) != content {
			t.Fatalf("config %q changed:\ngot  %q\nwant %q", name, data, content)
		}
	}
}

func writeFileString(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}
