// Package config loads DDUP's single-file user configuration (config.yaml,
// config.yml, or config.toml) with strict decoding, and provides an isolated,
// read-only parser for legacy v1 ~/.ddup.yml files.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// Defaults applied when fields are omitted from a config file.
const (
	DefaultVersion        = 1
	DefaultTrashFirst     = true
	DefaultMaxConcurrency = 4
)

// Config is the normalized user configuration.
type Config struct {
	Version   int                          `yaml:"version" toml:"version"`
	Safety    SafetyConfig                 `yaml:"safety" toml:"safety"`
	Overrides map[string]registry.Override `yaml:"overrides" toml:"overrides"`
	Entries   []registry.Entry             `yaml:"entries" toml:"entries"`
}

// SafetyConfig controls guardrail behavior.
type SafetyConfig struct {
	// TrashFirst moves deletions to the Trash before permanent removal.
	TrashFirst bool `yaml:"trash_first" toml:"trash_first"`
	// ExtraProtectedPaths add protections on top of the core defaults.
	ExtraProtectedPaths []string `yaml:"extra_protected_paths" toml:"extra_protected_paths"`
	// AllowDestructive permits destructive entries.
	AllowDestructive bool `yaml:"allow_destructive" toml:"allow_destructive"`
	// MaxConcurrency limits concurrent execution (>= 1).
	MaxConcurrency int `yaml:"max_concurrency" toml:"max_concurrency"`
}

// Policy converts SafetyConfig into a safety.Policy.
func (s SafetyConfig) Policy() safety.Policy {
	return safety.Policy{
		AllowDestructive: s.AllowDestructive,
		TrashFirst:       s.TrashFirst,
	}
}

// Format identifies a configuration encoding.
type Format string

const (
	FormatYAML Format = "yaml"
	FormatTOML Format = "toml"
)

// Config discovery/loading errors.
var (
	ErrConfigConflict     = errors.New("config: multiple config files found in the same directory")
	ErrUnsupportedFormat  = errors.New("config: unsupported config format")
	ErrInvalidConfig      = errors.New("config: invalid config")
	ErrUnsupportedVersion = errors.New("config: unsupported config version")
	ErrConfigNotFound     = errors.New("config: config file not found")
)

// raw structs use pointers to distinguish omitted safety fields from explicit
// zero values while still rejecting unknown keys during strict decoding.
type rawConfig struct {
	Version   int                          `yaml:"version" toml:"version"`
	Safety    rawSafety                    `yaml:"safety" toml:"safety"`
	Overrides map[string]registry.Override `yaml:"overrides" toml:"overrides"`
	Entries   []registry.Entry             `yaml:"entries" toml:"entries"`
}

type rawSafety struct {
	TrashFirst          *bool    `yaml:"trash_first" toml:"trash_first"`
	ExtraProtectedPaths []string `yaml:"extra_protected_paths" toml:"extra_protected_paths"`
	AllowDestructive    bool     `yaml:"allow_destructive" toml:"allow_destructive"`
	MaxConcurrency      *int     `yaml:"max_concurrency" toml:"max_concurrency"`
}

// DefaultConfig returns a config with all defaults applied.
func DefaultConfig() *Config {
	return &Config{
		Version: DefaultVersion,
		Safety: SafetyConfig{
			TrashFirst:     DefaultTrashFirst,
			MaxConcurrency: DefaultMaxConcurrency,
		},
		Overrides: map[string]registry.Override{},
	}
}

// FormatFromPath derives the format from a file extension.
func FormatFromPath(path string) (Format, error) {
	switch filepath.Ext(path) {
	case ".yaml", ".yml":
		return FormatYAML, nil
	case ".toml":
		return FormatTOML, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedFormat, path)
	}
}

// Parse decodes and validates config data in the given format.
func Parse(data []byte, format Format) (*Config, error) {
	var raw rawConfig
	switch format {
	case FormatYAML:
		if err := decodeYAMLStrict(data, &raw); err != nil {
			return nil, err
		}
	case FormatTOML:
		if err := decodeTOMLStrict(data, &raw); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedFormat, format)
	}
	return normalize(&raw)
}

// ParseYAML strictly parses YAML config data.
func ParseYAML(data []byte) (*Config, error) { return Parse(data, FormatYAML) }

// ParseTOML strictly parses TOML config data.
func ParseTOML(data []byte) (*Config, error) { return Parse(data, FormatTOML) }

func decodeYAMLStrict(data []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("%w: yaml: %v", ErrInvalidConfig, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: yaml: %v", ErrInvalidConfig, err)
	} else if err == nil {
		return fmt.Errorf("%w: yaml: multiple documents are not allowed", ErrInvalidConfig)
	}
	return nil
}

func decodeTOMLStrict(data []byte, out any) error {
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: toml: %v", ErrInvalidConfig, err)
	}
	return nil
}

func normalize(raw *rawConfig) (*Config, error) {
	cfg := DefaultConfig()
	if raw.Version != 0 {
		cfg.Version = raw.Version
	}
	if raw.Safety.TrashFirst != nil {
		cfg.Safety.TrashFirst = *raw.Safety.TrashFirst
	}
	if raw.Safety.MaxConcurrency != nil {
		cfg.Safety.MaxConcurrency = *raw.Safety.MaxConcurrency
	}
	cfg.Safety.AllowDestructive = raw.Safety.AllowDestructive
	if raw.Safety.ExtraProtectedPaths != nil {
		cfg.Safety.ExtraProtectedPaths = append([]string(nil), raw.Safety.ExtraProtectedPaths...)
	}
	if raw.Overrides != nil {
		cfg.Overrides = raw.Overrides
	}
	if raw.Entries != nil {
		cfg.Entries = raw.Entries
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks config values, custom entries, and overrides.
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("%w: nil config", ErrInvalidConfig)
	}
	if c.Version != DefaultVersion {
		return fmt.Errorf("%w: %d (want %d)", ErrUnsupportedVersion, c.Version, DefaultVersion)
	}
	if c.Safety.MaxConcurrency < 1 {
		return fmt.Errorf("%w: safety.max_concurrency must be >= 1, got %d", ErrInvalidConfig, c.Safety.MaxConcurrency)
	}
	// Validate extra protected paths with a synthetic home; the loader applies
	// the real home when constructing the PathGuard.
	if _, err := safety.NewPathGuard(safety.Options{
		HomeDir:             "/__ddup_home__",
		ExtraProtectedPaths: c.Safety.ExtraProtectedPaths,
	}); err != nil {
		return fmt.Errorf("%w: safety.extra_protected_paths: %v", ErrInvalidConfig, err)
	}
	overrideIDs := make([]string, 0, len(c.Overrides))
	for id := range c.Overrides {
		overrideIDs = append(overrideIDs, id)
	}
	sort.Strings(overrideIDs)
	for _, id := range overrideIDs {
		if err := registry.ValidateOverride(id, c.Overrides[id]); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
	}
	if len(c.Entries) > 0 {
		if err := registry.ValidateEntries(c.Entries); err != nil {
			return fmt.Errorf("%w: entries: %v", ErrInvalidConfig, err)
		}
	}
	return nil
}

// LoadOptions controls configuration discovery. Zero values use the process
// environment and os.UserHomeDir.
type LoadOptions struct {
	// Path is an explicit config file path; highest discovery priority.
	Path string
	// Getenv looks up environment variables (defaults to os.Getenv).
	Getenv func(string) string
	// HomeDir overrides the home directory (defaults to os.UserHomeDir).
	HomeDir string
	// XDGConfigHome overrides $XDG_CONFIG_HOME.
	XDGConfigHome string
}

// Load discovers and loads the single config file. If no config file exists it
// returns DefaultConfig(), an empty path, and nil error.
func Load(opts LoadOptions) (*Config, string, error) {
	path, err := Discover(opts)
	if err != nil {
		return nil, "", err
	}
	if path == "" {
		return DefaultConfig(), "", nil
	}
	cfg, err := LoadFile(path)
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

// Discover returns the config file path that would be loaded, or "" if none
// exists. It returns ErrConfigConflict when multiple formats coexist.
func Discover(opts LoadOptions) (string, error) {
	if path := opts.Path; path != "" {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%w: %q", ErrConfigNotFound, path)
			}
			return "", err
		}
		return path, nil
	}

	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if envPath := getenv("DDUP_CONFIG"); envPath != "" {
		if _, err := os.Stat(envPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%w: DDUP_CONFIG=%q", ErrConfigNotFound, envPath)
			}
			return "", err
		}
		return envPath, nil
	}

	home := opts.HomeDir
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("config: resolve home directory: %w", err)
		}
		home = h
	}
	xdg := opts.XDGConfigHome
	if xdg == "" {
		xdg = getenv("XDG_CONFIG_HOME")
	}
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}

	dirs := []string{
		filepath.Join(xdg, "ddup"),
		filepath.Join(home, ".config", "ddup"),
	}
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		clean := filepath.Clean(dir)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		path, err := findConfigInDir(clean)
		if err != nil {
			return "", err
		}
		if path != "" {
			return path, nil
		}
	}
	return "", nil
}

var configFileNames = []string{"config.yaml", "config.yml", "config.toml"}

func findConfigInDir(dir string) (string, error) {
	var found []string
	for _, name := range configFileNames {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", err
		}
		if info.IsDir() {
			continue
		}
		found = append(found, path)
	}
	if len(found) > 1 {
		return "", fmt.Errorf("%w: %v", ErrConfigConflict, found)
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return "", nil
}

// LoadFile loads and validates a single config file by extension.
func LoadFile(path string) (*Config, error) {
	format, err := FormatFromPath(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %q", ErrConfigNotFound, path)
		}
		return nil, err
	}
	return Parse(data, format)
}
