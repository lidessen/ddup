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
  - name: Explicit Disabled False Beats Enabled False
    command: echo seven
    disabled: false
    enabled: false
  - name: Explicit Disabled False Alone
    command: echo eight
    disabled: false
  - name: Legacy Unknown Field
    command: echo six
    some_future_field: ignored
`

func boolPtrT(b bool) *bool { return &b }

func sameBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func TestParseLegacyConfig(t *testing.T) {
	cfg, err := ParseLegacyConfig([]byte(legacyYAML))
	if err != nil {
		t.Fatalf("ParseLegacyConfig: %v", err)
	}
	if len(cfg.Tasks) != 8 {
		t.Fatalf("len(Tasks) = %d, want 8", len(cfg.Tasks))
	}

	byName := make(map[string]LegacyTask, len(cfg.Tasks))
	for _, task := range cfg.Tasks {
		byName[task.Name] = task
	}

	cases := []struct {
		name             string
		wantDisabled     bool
		wantDisabledFlag *bool
		wantEnabledFlag  *bool
		check            string
		desc             string
	}{
		{"Disabled By Flag", true, boolPtrT(true), nil, "", "Explicitly disabled"},
		{"Disabled By README Drift", true, nil, boolPtrT(false), "echo", "Uses enabled false"},
		{"Enabled Explicitly", false, nil, boolPtrT(true), "", ""},
		{"Default Enabled", false, nil, nil, "tool", "No enabled or disabled field"},
		{"Disabled Wins Over Enabled", true, boolPtrT(true), boolPtrT(true), "", ""},
		{"Explicit Disabled False Beats Enabled False", false, boolPtrT(false), boolPtrT(false), "", ""},
		{"Explicit Disabled False Alone", false, boolPtrT(false), nil, "", ""},
		{"Legacy Unknown Field", false, nil, nil, "", ""},
	}
	for _, tc := range cases {
		task, ok := byName[tc.name]
		if !ok {
			t.Fatalf("missing task %q", tc.name)
		}
		if task.IsDisabled() != tc.wantDisabled {
			t.Errorf("%q IsDisabled() = %v, want %v", tc.name, task.IsDisabled(), tc.wantDisabled)
		}
		if !sameBoolPtr(task.Disabled, tc.wantDisabledFlag) {
			t.Errorf("%q Disabled = %s, want %s", tc.name, formatBoolPtr(task.Disabled), formatBoolPtr(tc.wantDisabledFlag))
		}
		if !sameBoolPtr(task.Enabled, tc.wantEnabledFlag) {
			t.Errorf("%q Enabled = %s, want %s", tc.name, formatBoolPtr(task.Enabled), formatBoolPtr(tc.wantEnabledFlag))
		}
		if task.CheckCommand != tc.check {
			t.Errorf("%q CheckCommand = %q, want %q", tc.name, task.CheckCommand, tc.check)
		}
		if task.Description != tc.desc {
			t.Errorf("%q Description = %q, want %q", tc.name, task.Description, tc.desc)
		}
	}
}

func formatBoolPtr(p *bool) string {
	if p == nil {
		return "nil"
	}
	if *p {
		return "ptr(true)"
	}
	return "ptr(false)"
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
	if len(cfg.Tasks) != 8 {
		t.Errorf("len(Tasks) = %d, want 8", len(cfg.Tasks))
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
