package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// LegacyConfig is the read-only representation of a v1 ~/.ddup.yml file.
type LegacyConfig struct {
	Tasks []LegacyTask `yaml:"tasks"`
}

// LegacyTask is one v1 task entry.
type LegacyTask struct {
	Name         string `yaml:"name"`
	Command      string `yaml:"command"`
	CheckCommand string `yaml:"check_command"`
	// Disabled is the canonical v1 flag.
	Disabled bool `yaml:"disabled"`
	// Enabled appears in v1 README examples and is honored as drift:
	// enabled: false disables the task when disabled is omitted.
	Enabled     *bool  `yaml:"enabled"`
	Description string `yaml:"description"`
}

// IsDisabled reports whether the task is effectively disabled. disabled: true
// wins over enabled: true; enabled: false disables when disabled is omitted.
func (t LegacyTask) IsDisabled() bool {
	if t.Disabled {
		return true
	}
	return t.Enabled != nil && !*t.Enabled
}

// ParseLegacyConfig parses v1 ~/.ddup.yml data read-only. Unknown fields are
// ignored for compatibility with older v1 files. Each task must have a name
// and command.
func ParseLegacyConfig(data []byte) (*LegacyConfig, error) {
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	var cfg LegacyConfig
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return &LegacyConfig{}, nil
		}
		return nil, fmt.Errorf("config: parse legacy v1 config: %w", err)
	}
	for i := range cfg.Tasks {
		t := &cfg.Tasks[i]
		// Normalize README drift (enabled: false with disabled omitted) into
		// the canonical Disabled flag while preserving disabled-wins semantics.
		if !t.Disabled && t.Enabled != nil && !*t.Enabled {
			t.Disabled = true
		}
		if strings.TrimSpace(t.Name) == "" {
			return nil, fmt.Errorf("config: legacy task %d: name is required", i)
		}
		if strings.TrimSpace(t.Command) == "" {
			return nil, fmt.Errorf("config: legacy task %d (%q): command is required", i, t.Name)
		}
	}
	return &cfg, nil
}

// LoadLegacyConfigFile reads and parses a legacy v1 config file without
// modifying it.
func LoadLegacyConfigFile(path string) (*LegacyConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseLegacyConfig(data)
}
