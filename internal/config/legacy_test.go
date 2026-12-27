package config

import (
	"os"
	"path/filepath"
	"testing"
)

const legacyYAML = `# DDUP v1 configuration
tasks:
  - name: Disabled By Flag
    command: echo one
    disabled: true
    description: Explicitly disabled
  - name: Disabled By README Drift
    command: echo two
    check_command: echo
    enabled: false
    description: Uses enabled false
  - name: Enabled Explicitly
    command: echo three
    enabled: true
  - name: Default Enabled
    command: echo four
    check_command: tool
    description: No enabled or disabled field
  - name: Disabled Wins Over Enabled
    command: echo five
    disabled: true
    enabled: true
  - name: Legacy Unknown Field
    command: echo six
    some_future_field: ignored
`

func TestParseLegacyConfig(t *testing.T) {
	cfg, err := ParseLegacyConfig([]byte(legacyYAML))
	if err != nil {
		t.Fatalf("ParseLegacyConfig: %v", err)
	}
	if len(cfg.Tasks) != 6 {
		t.Fatalf("len(Tasks) = %d, want 6", len(cfg.Tasks))
	}

	byName := make(map[string]LegacyTask, len(cfg.Tasks))
	for _, task := range cfg.Tasks {
		byName[task.Name] = task
	}

	cases := []struct {
		name         string
		wantDisabled bool
		check        string
		desc         string
	}{
		{"Disabled By Flag", true, "", "Explicitly disabled"},
		{"Disabled By README Drift", true, "echo", "Uses enabled false"},
		{"Enabled Explicitly", false, "", ""},
		{"Default Enabled", false, "tool", "No enabled or disabled field"},
		{"Disabled Wins Over Enabled", true, "", ""},
		{"Legacy Unknown Field", false, "", ""},
	}
	for _, tc := range cases {
		task, ok := byName[tc.name]
		if !ok {
			t.Fatalf("missing task %q", tc.name)
		}
		if task.IsDisabled() != tc.wantDisabled {
			t.Errorf("%q IsDisabled() = %v, want %v", tc.name, task.IsDisabled(), tc.wantDisabled)
		}
		if task.Disabled != tc.wantDisabled {
			t.Errorf("%q Disabled = %v, want %v (normalized)", tc.name, task.Disabled, tc.wantDisabled)
		}
		if task.CheckCommand != tc.check {
			t.Errorf("%q CheckCommand = %q, want %q", tc.name, task.CheckCommand, tc.check)
		}
		if task.Description != tc.desc {
			t.Errorf("%q Description = %q, want %q", tc.name, task.Description, tc.desc)
		}
	}
	if byName["Default Enabled"].Enabled != nil {
		t.Errorf("Default Enabled Enabled = %v, want nil", *byName["Default Enabled"].Enabled)
	}
	if byName["Disabled By README Drift"].Enabled == nil || *byName["Disabled By README Drift"].Enabled {
		t.Errorf("Enabled pointer not preserved for README drift task")
	}
}

func TestParseLegacyConfigEmpty(t *testing.T) {
	for _, doc := range []string{"", "tasks: []\n", "{}\n"} {
		cfg, err := ParseLegacyConfig([]byte(doc))
		if err != nil {
			t.Errorf("ParseLegacyConfig(%q) error: %v", doc, err)
			continue
		}
		if len(cfg.Tasks) != 0 {
			t.Errorf("ParseLegacyConfig(%q) tasks = %d, want 0", doc, len(cfg.Tasks))
		}
	}
}

func TestParseLegacyConfigValidation(t *testing.T) {
	if _, err := ParseLegacyConfig([]byte("tasks:\n  - command: echo hi\n")); err == nil {
		t.Error("missing name accepted")
	}
	if _, err := ParseLegacyConfig([]byte("tasks:\n  - name: No Command\n")); err == nil {
		t.Error("missing command accepted")
	}
	if _, err := ParseLegacyConfig([]byte("tasks:\n  - name: Blank Command\n    command: \"   \"\n")); err == nil {
		t.Error("blank command accepted")
	}
	if _, err := ParseLegacyConfig([]byte("tasks: not-a-list\n")); err == nil {
		t.Error("malformed tasks accepted")
	}
}

func TestLoadLegacyConfigFileReadOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".ddup.yml")
	if err := os.WriteFile(path, []byte(legacyYAML), 0o444); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadLegacyConfigFile(path)
	if err != nil {
		t.Fatalf("LoadLegacyConfigFile: %v", err)
	}
	if len(cfg.Tasks) != 6 {
		t.Errorf("len(Tasks) = %d, want 6", len(cfg.Tasks))
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("legacy config file was modified")
	}
	if _, err := LoadLegacyConfigFile(filepath.Join(dir, "missing.yml")); err == nil {
		t.Error("missing legacy config returned nil error")
	}
}
