package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/safety"
)

const validYAML = `
version: 1
safety:
  trash_first: false
  extra_protected_paths:
    - ~/Projects
    - $HOME/work
  allow_destructive: true
  max_concurrency: 2
overrides:
  brew-cache:
    enabled: false
    risk: caution
    name: Renamed Brew Cache
    description: Adjusted description
    category: package-managers
    tags: [brew, cache]
    notes: override note
entries:
  - id: my-custom-entry
    name: My Custom Entry
    description: A custom cleanup entry
    kind: cleanup
    category: custom
    risk: safe
    enabled_by_default: true
    platforms: [darwin]
    tags: [custom]
    requires_fda: false
    notes: ""
    detect:
      binaries: [mycli]
    primitive:
      type: cmd
      cmd:
        command: mycli
        args: [clean]
`

const validTOML = `
version = 1

[safety]
trash_first = false
extra_protected_paths = ["~/Projects", "$HOME/work"]
allow_destructive = true
max_concurrency = 8

[overrides.brew-cache]
enabled = false
risk = "caution"
name = "Renamed Brew Cache"
tags = ["brew", "cache"]

[[entries]]
id = "my-custom-entry"
name = "My Custom Entry"
description = "A custom cleanup entry"
kind = "cleanup"
category = "custom"
risk = "safe"
enabled_by_default = true
platforms = ["darwin"]
tags = ["custom"]
requires_fda = false
notes = ""

[entries.detect]
binaries = ["mycli"]

[entries.primitive]
type = "cmd"

[entries.primitive.cmd]
command = "mycli"
args = ["clean"]
`

func TestParseYAMLFull(t *testing.T) {
	cfg, err := ParseYAML([]byte(validYAML))
	if err != nil {
		t.Fatalf("ParseYAML: %v", err)
	}
	if cfg.Version != 1 {
		t.Errorf("Version = %d, want 1", cfg.Version)
	}
	if cfg.Safety.TrashFirst {
		t.Error("TrashFirst = true, want false")
	}
	if !cfg.Safety.AllowDestructive {
		t.Error("AllowDestructive = false, want true")
	}
	if cfg.Safety.MaxConcurrency != 2 {
		t.Errorf("MaxConcurrency = %d, want 2", cfg.Safety.MaxConcurrency)
	}
	if !reflect.DeepEqual(cfg.Safety.ExtraProtectedPaths, []string{"~/Projects", "$HOME/work"}) {
		t.Errorf("ExtraProtectedPaths = %v", cfg.Safety.ExtraProtectedPaths)
	}
	policy := cfg.Safety.Policy()
	if policy.TrashFirst || !policy.AllowDestructive {
		t.Errorf("Policy() = %+v", policy)
	}
	ov, ok := cfg.Overrides["brew-cache"]
	if !ok {
		t.Fatal("missing override brew-cache")
	}
	if ov.Enabled == nil || *ov.Enabled {
		t.Errorf("override Enabled = %v, want false", ov.Enabled)
	}
	if ov.Risk == nil || *ov.Risk != "caution" {
		t.Errorf("override Risk = %v, want caution", ov.Risk)
	}
	if ov.Name == nil || *ov.Name != "Renamed Brew Cache" {
		t.Errorf("override Name = %v", ov.Name)
	}
	if len(cfg.Entries) != 1 || cfg.Entries[0].ID != "my-custom-entry" {
		t.Fatalf("Entries = %+v", cfg.Entries)
	}
	if cfg.Entries[0].Primitive.Cmd == nil || cfg.Entries[0].Primitive.Cmd.Command != "mycli" {
		t.Errorf("custom entry primitive = %+v", cfg.Entries[0].Primitive)
	}
}

func TestParseTOMLFull(t *testing.T) {
	cfg, err := ParseTOML([]byte(validTOML))
	if err != nil {
		t.Fatalf("ParseTOML: %v", err)
	}
	if cfg.Version != 1 || cfg.Safety.TrashFirst || !cfg.Safety.AllowDestructive || cfg.Safety.MaxConcurrency != 8 {
		t.Errorf("unexpected safety: %+v version=%d", cfg.Safety, cfg.Version)
	}
	if !reflect.DeepEqual(cfg.Safety.ExtraProtectedPaths, []string{"~/Projects", "$HOME/work"}) {
		t.Errorf("ExtraProtectedPaths = %v", cfg.Safety.ExtraProtectedPaths)
	}
	ov := cfg.Overrides["brew-cache"]
	if ov.Enabled == nil || *ov.Enabled || ov.Risk == nil || *ov.Risk != "caution" || ov.Name == nil || *ov.Name != "Renamed Brew Cache" {
		t.Errorf("unexpected override: %+v", ov)
	}
	if len(cfg.Entries) != 1 || cfg.Entries[0].ID != "my-custom-entry" {
		t.Fatalf("Entries = %+v", cfg.Entries)
	}
	if cfg.Entries[0].Primitive.Cmd == nil || len(cfg.Entries[0].Primitive.Cmd.Args) != 1 {
		t.Errorf("custom entry primitive = %+v", cfg.Entries[0].Primitive)
	}
}

func TestDefaults(t *testing.T) {
	for name, cfg := range map[string]*Config{
		"empty yaml": mustParseYAML(t, ""),
		"empty toml": mustParseTOML(t, ""),
	} {
		t.Run(name, func(t *testing.T) {
			if cfg.Version != DefaultVersion {
				t.Errorf("Version = %d, want %d", cfg.Version, DefaultVersion)
			}
			if !cfg.Safety.TrashFirst {
				t.Error("TrashFirst default = false, want true")
			}
			if cfg.Safety.AllowDestructive {
				t.Error("AllowDestructive default = true, want false")
			}
			if cfg.Safety.MaxConcurrency != DefaultMaxConcurrency {
				t.Errorf("MaxConcurrency = %d, want %d", cfg.Safety.MaxConcurrency, DefaultMaxConcurrency)
			}
			if cfg.Overrides == nil {
				t.Error("Overrides map is nil")
			}
			if len(cfg.Safety.ExtraProtectedPaths) != 0 || len(cfg.Entries) != 0 {
				t.Errorf("unexpected defaults: %+v", cfg.Safety)
			}
		})
	}

	// Partial safety table: omitted fields keep their defaults.
	cfg := mustParseYAML(t, "safety:\n  max_concurrency: 3\n")
	if !cfg.Safety.TrashFirst {
		t.Error("partial safety: TrashFirst = false, want default true")
	}
	if cfg.Safety.MaxConcurrency != 3 {
		t.Errorf("partial safety: MaxConcurrency = %d, want 3", cfg.Safety.MaxConcurrency)
	}

	explicitFalse := mustParseYAML(t, "safety:\n  trash_first: false\n")
	if explicitFalse.Safety.TrashFirst {
		t.Error("explicit trash_first: false not honored")
	}
}

func TestStrictUnknownKeysYAML(t *testing.T) {
	cases := map[string]string{
		"top-level":             "unknown_key: true\n",
		"safety":                "safety:\n  unknown_safety: 1\n",
		"override":              "overrides:\n  brew-cache:\n    primitive: {}\n",
		"override enabled typo": "overrides:\n  brew-cache:\n    enable: false\n",
		"entry":                 "entries:\n  - id: x\n    bogus: 1\n    name: X\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        command: echo\n",
		"primitive":             "entries:\n  - id: x\n    name: X\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        command: echo\n        unknown_cmd_field: 1\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseYAML([]byte(doc)); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("ParseYAML = %v, want ErrInvalidConfig", err)
			}
		})
	}

	// Multiple YAML documents are rejected.
	if _, err := ParseYAML([]byte("version: 1\n---\nversion: 1\n")); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("multi-doc YAML = %v, want ErrInvalidConfig", err)
	}
}

func TestStrictUnknownKeysTOML(t *testing.T) {
	cases := map[string]string{
		"top-level":             "bogus = 1\n",
		"safety":                "[safety]\nunknown_safety = 1\n",
		"override":              "[overrides.brew-cache]\nprimitive = \"x\"\n",
		"override enabled typo": "[overrides.brew-cache]\nenable = false\n",
		"entry":                 "[[entries]]\nid = \"x\"\nname = \"X\"\nkind = \"cleanup\"\ncategory = \"c\"\nrisk = \"safe\"\nbogus = 1\n[entries.primitive]\ntype = \"cmd\"\n[entries.primitive.cmd]\ncommand = \"echo\"\n",
		"primitive":             "[[entries]]\nid = \"x\"\nname = \"X\"\nkind = \"cleanup\"\ncategory = \"c\"\nrisk = \"safe\"\n[entries.primitive]\ntype = \"cmd\"\n[entries.primitive.cmd]\ncommand = \"echo\"\nunknown_cmd_field = 1\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseTOML([]byte(doc)); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("ParseTOML = %v, want ErrInvalidConfig", err)
			}
		})
	}

	// Malformed TOML.
	if _, err := ParseTOML([]byte("version = todo\n")); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("malformed TOML = %v, want ErrInvalidConfig", err)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want error
	}{
		{"unsupported version", "version: 2\n", ErrUnsupportedVersion},
		{"negative version", "version: -1\n", ErrUnsupportedVersion},
		{"max concurrency zero", "safety:\n  max_concurrency: 0\n", ErrInvalidConfig},
		{"max concurrency negative", "safety:\n  max_concurrency: -2\n", ErrInvalidConfig},
		{"relative extra protected path", "safety:\n  extra_protected_paths: [relative/path]\n", ErrInvalidConfig},
		{"empty extra protected path", "safety:\n  extra_protected_paths: [\"\"]\n", ErrInvalidConfig},
		{"invalid override key", "overrides:\n  Bad_ID:\n    enabled: false\n", ErrInvalidConfig},
		{"invalid override risk", "overrides:\n  brew-cache:\n    risk: wild\n", ErrInvalidConfig},
		{"invalid custom entry", "entries:\n  - id: Bad_ID\n    name: X\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        command: echo\n", ErrInvalidConfig},
		{"unsafe custom entry target", "entries:\n  - id: x\n    name: X\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: fs\n      fs:\n        paths: [\"/\"]\n", ErrInvalidConfig},
		{"duplicate custom entry", "entries:\n  - id: x\n    name: X\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        command: echo\n  - id: x\n    name: X2\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        command: echo\n", ErrInvalidConfig},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseYAML([]byte(tc.doc)); !errors.Is(err, tc.want) {
				t.Errorf("ParseYAML = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestFormatFromPath(t *testing.T) {
	cases := map[string]Format{
		"config.yaml": FormatYAML,
		"config.yml":  FormatYAML,
		"config.toml": FormatTOML,
	}
	for p, want := range cases {
		got, err := FormatFromPath(p)
		if err != nil || got != want {
			t.Errorf("FormatFromPath(%q) = (%q, %v), want (%q, nil)", p, got, err, want)
		}
	}
	if _, err := FormatFromPath("config.json"); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("FormatFromPath(json) = %v, want ErrUnsupportedFormat", err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func TestLoadDiscoveryOrder(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	explicit := filepath.Join(home, "explicit.yaml")
	envFile := filepath.Join(home, "env.toml")
	xdgFile := filepath.Join(xdg, "ddup", "config.yaml")
	homeFile := filepath.Join(home, ".config", "ddup", "config.toml")

	writeFile(t, explicit, "safety:\n  max_concurrency: 11\n")
	writeFile(t, envFile, "[safety]\nmax_concurrency = 12\n")
	writeFile(t, xdgFile, "safety:\n  max_concurrency: 13\n")
	writeFile(t, homeFile, "[safety]\nmax_concurrency = 14\n")

	env := map[string]string{
		"DDUP_CONFIG":     envFile,
		"XDG_CONFIG_HOME": xdg,
	}
	getenv := func(k string) string { return env[k] }

	// 1. Explicit path wins over env and XDG.
	cfg, path, err := Load(LoadOptions{Path: explicit, Getenv: getenv, HomeDir: home})
	if err != nil {
		t.Fatalf("Load explicit: %v", err)
	}
	if path != explicit || cfg.Safety.MaxConcurrency != 11 {
		t.Errorf("explicit: path=%q max=%d", path, cfg.Safety.MaxConcurrency)
	}

	// 2. DDUP_CONFIG wins over XDG.
	cfg, path, err = Load(LoadOptions{Getenv: getenv, HomeDir: home})
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if path != envFile || cfg.Safety.MaxConcurrency != 12 {
		t.Errorf("env: path=%q max=%d", path, cfg.Safety.MaxConcurrency)
	}

	// 3. XDG wins over ~/.config.
	delete(env, "DDUP_CONFIG")
	cfg, path, err = Load(LoadOptions{Getenv: getenv, HomeDir: home})
	if err != nil {
		t.Fatalf("Load xdg: %v", err)
	}
	if path != xdgFile || cfg.Safety.MaxConcurrency != 13 {
		t.Errorf("xdg: path=%q max=%d", path, cfg.Safety.MaxConcurrency)
	}

	// 4. Fall back to ~/.config/ddup.
	delete(env, "XDG_CONFIG_HOME")
	cfg, path, err = Load(LoadOptions{Getenv: getenv, HomeDir: home})
	if err != nil {
		t.Fatalf("Load home: %v", err)
	}
	if path != homeFile || cfg.Safety.MaxConcurrency != 14 {
		t.Errorf("home: path=%q max=%d", path, cfg.Safety.MaxConcurrency)
	}

	// 5. XDGConfigHome option overrides the environment.
	otherXDG := filepath.Join(home, "other-xdg")
	otherFile := filepath.Join(otherXDG, "ddup", "config.toml")
	writeFile(t, otherFile, "[safety]\nmax_concurrency = 15\n")
	cfg, path, err = Load(LoadOptions{
		Getenv:        func(k string) string { return env[k] },
		HomeDir:       home,
		XDGConfigHome: otherXDG,
	})
	if err != nil {
		t.Fatalf("Load XDGConfigHome option: %v", err)
	}
	if path != otherFile || cfg.Safety.MaxConcurrency != 15 {
		t.Errorf("xdg option: path=%q max=%d", path, cfg.Safety.MaxConcurrency)
	}
}

func TestLoadNoConfigReturnsDefaults(t *testing.T) {
	home := t.TempDir()
	cfg, path, err := Load(LoadOptions{
		Getenv:  func(string) string { return "" },
		HomeDir: home,
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if path != "" {
		t.Errorf("path = %q, want empty", path)
	}
	if cfg.Version != DefaultVersion || !cfg.Safety.TrashFirst || cfg.Safety.MaxConcurrency != DefaultMaxConcurrency {
		t.Errorf("unexpected default config: %+v", cfg)
	}
}

func TestLoadMissingExplicitAndEnv(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "nope.yaml")
	if _, _, err := Load(LoadOptions{Path: missing, Getenv: func(string) string { return "" }, HomeDir: home}); !errors.Is(err, ErrConfigNotFound) {
		t.Errorf("missing explicit = %v, want ErrConfigNotFound", err)
	}
	envMissing := filepath.Join(home, "missing-env.toml")
	_, _, err := Load(LoadOptions{
		Getenv: func(k string) string {
			if k == "DDUP_CONFIG" {
				return envMissing
			}
			return ""
		},
		HomeDir: home,
	})
	if !errors.Is(err, ErrConfigNotFound) {
		t.Errorf("missing env = %v, want ErrConfigNotFound", err)
	}
}

func TestLoadUnsupportedExtension(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.json")
	writeFile(t, path, "{}")
	if _, _, err := Load(LoadOptions{Path: path, Getenv: func(string) string { return "" }, HomeDir: home}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("Load(json) = %v, want ErrUnsupportedFormat", err)
	}
}

func TestLoadConflictDetection(t *testing.T) {
	cases := []struct {
		name  string
		dir   string
		files []string
	}{
		{"yaml and toml", "", []string{"config.yaml", "config.toml"}},
		{"yaml and yml", "", []string{"config.yaml", "config.yml"}},
		{"yml and toml", "", []string{"config.yml", "config.toml"}},
		{"all three", "", []string{"config.yaml", "config.yml", "config.toml"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, ".config", "ddup")
			for _, f := range tc.files {
				content := "version: 1\n"
				if strings.HasSuffix(f, ".toml") {
					content = "version = 1\n"
				}
				writeFile(t, filepath.Join(dir, f), content)
			}
			cfg, path, err := Load(LoadOptions{
				Getenv:  func(string) string { return "" },
				HomeDir: home,
			})
			if !errors.Is(err, ErrConfigConflict) {
				t.Errorf("Load = (%v, %q, %v), want ErrConfigConflict", cfg, path, err)
			}
		})
	}

	// Conflict is scoped to a single directory: XDG config plus ~/.config
	// config in different directories resolves to the first directory.
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	xdgDir := filepath.Join(xdg, "ddup")
	homeDir := filepath.Join(home, ".config", "ddup")
	writeFile(t, filepath.Join(xdgDir, "config.yaml"), "safety:\n  max_concurrency: 21\n")
	writeFile(t, filepath.Join(xdgDir, "config.toml"), "[safety]\nmax_concurrency = 22\n")
	writeFile(t, filepath.Join(homeDir, "config.yaml"), "safety:\n  max_concurrency: 23\n")
	_, _, err := Load(LoadOptions{
		Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return xdg
			}
			return ""
		},
		HomeDir: home,
	})
	if !errors.Is(err, ErrConfigConflict) {
		t.Errorf("XDG dir conflict: %v, want ErrConfigConflict", err)
	}
	// Resolve the XDG conflict, then XDG wins over home dir.
	if err := os.Remove(filepath.Join(xdgDir, "config.toml")); err != nil {
		t.Fatal(err)
	}
	cfg, path, err := Load(LoadOptions{
		Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return xdg
			}
			return ""
		},
		HomeDir: home,
	})
	if err != nil {
		t.Fatalf("Load after conflict resolution: %v", err)
	}
	if path != filepath.Join(xdgDir, "config.yaml") || cfg.Safety.MaxConcurrency != 21 {
		t.Errorf("unexpected: path=%q max=%d", path, cfg.Safety.MaxConcurrency)
	}
}

func TestLoadFileYAMLAndTOML(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "config.yaml")
	writeFile(t, yamlPath, validYAML)
	cfg, err := LoadFile(yamlPath)
	if err != nil {
		t.Fatalf("LoadFile yaml: %v", err)
	}
	if cfg.Safety.MaxConcurrency != 2 || len(cfg.Entries) != 1 {
		t.Errorf("unexpected yaml config: %+v", cfg)
	}
	tomlPath := filepath.Join(dir, "config.toml")
	writeFile(t, tomlPath, validTOML)
	cfg, err = LoadFile(tomlPath)
	if err != nil {
		t.Fatalf("LoadFile toml: %v", err)
	}
	if cfg.Safety.MaxConcurrency != 8 || len(cfg.Entries) != 1 {
		t.Errorf("unexpected toml config: %+v", cfg)
	}
	if _, err := LoadFile(filepath.Join(dir, "missing.yaml")); !errors.Is(err, ErrConfigNotFound) {
		t.Errorf("LoadFile missing = %v, want ErrConfigNotFound", err)
	}
}

func TestSafetyPolicyIntegration(t *testing.T) {
	cfg := mustParseYAML(t, "safety:\n  trash_first: false\n  allow_destructive: true\n")
	policy := cfg.Safety.Policy()
	dec, err := policy.Evaluate(safety.RiskDestructive)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !dec.Allowed || dec.DeletionMode != safety.DeletionPermanent {
		t.Errorf("unexpected decision: %+v", dec)
	}
	strict := DefaultConfig().Safety.Policy()
	dec, err = strict.Evaluate(safety.RiskDestructive)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if dec.Allowed || dec.DeletionMode != safety.DeletionTrash {
		t.Errorf("unexpected default decision: %+v", dec)
	}
}

func mustParseYAML(t *testing.T, doc string) *Config {
	t.Helper()
	cfg, err := ParseYAML([]byte(doc))
	if err != nil {
		t.Fatalf("ParseYAML: %v", err)
	}
	return cfg
}

func mustParseTOML(t *testing.T, doc string) *Config {
	t.Helper()
	cfg, err := ParseTOML([]byte(doc))
	if err != nil {
		t.Fatalf("ParseTOML: %v", err)
	}
	return cfg
}
