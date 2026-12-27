package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/registry/embedded"
	"github.com/lidessen/ddup/internal/safety"
)

type configSnapshot struct {
	cfg      *config.Config
	path     string
	exists   bool
	raw      string
	format   config.Format
	err      error
	conflict bool
}

func (b *Bridge) getenv(name string) string {
	if b.opts.Getenv != nil {
		return b.opts.Getenv(name)
	}
	return os.Getenv(name)
}

func (b *Bridge) configLoadOptions() config.LoadOptions {
	return config.LoadOptions{
		Path:          b.opts.ConfigPath,
		Getenv:        b.opts.Getenv,
		HomeDir:       b.homeDir,
		XDGConfigHome: b.opts.XDGConfigHome,
	}
}

// defaultConfigPath is the single-file target used when no config exists:
// explicit --config, then DDUP_CONFIG, then ~/.config/ddup/config.yaml.
func (b *Bridge) defaultConfigPath() string {
	if b.opts.ConfigPath != "" {
		return b.opts.ConfigPath
	}
	if env := b.getenv("DDUP_CONFIG"); env != "" {
		return env
	}
	return filepath.Join(b.homeDir, ".config", "ddup", "config.yaml")
}

// encodeConfig serializes a normalized config in the requested format.
func encodeConfig(cfg *config.Config, format config.Format) string {
	switch format {
	case config.FormatTOML:
		data, err := toml.Marshal(cfg)
		if err != nil {
			return ""
		}
		return string(data)
	default:
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(cfg); err != nil {
			return ""
		}
		if err := enc.Close(); err != nil {
			return ""
		}
		return buf.String()
	}
}

func defaultConfigYAML() string {
	if out := encodeConfig(config.DefaultConfig(), config.FormatYAML); out != "" {
		return out
	}
	return "version: 1\nsafety:\n  trash_first: true\n  allow_destructive: false\n  max_concurrency: 4\n"
}

// loadConfigSnapshot reads and strictly validates the single user config
// file via config.Load without modifying bridge state. Missing config yields
// defaults; conflicts and invalid files are reported in the snapshot and the
// caller keeps running on defaults (C3/C7).
func (b *Bridge) loadConfigSnapshot() configSnapshot {
	defaultPath := b.defaultConfigPath()
	defaultYAML := defaultConfigYAML()
	defaults := func() configSnapshot {
		return configSnapshot{
			cfg:    config.DefaultConfig(),
			path:   defaultPath,
			exists: false,
			raw:    defaultYAML,
			format: config.FormatYAML,
		}
	}

	cfg, path, err := config.Load(b.configLoadOptions())
	if err != nil {
		if errors.Is(err, config.ErrConfigNotFound) {
			return defaults()
		}
		snap := defaults()
		snap.err = err
		snap.conflict = errors.Is(err, config.ErrConfigConflict)
		if path != "" {
			snap.path = path
			snap.exists = true
			if data, readErr := os.ReadFile(path); readErr == nil {
				snap.raw = string(data)
			}
			if format, ferr := config.FormatFromPath(path); ferr == nil {
				snap.format = format
			}
		}
		return snap
	}
	if path == "" {
		return defaults()
	}

	data, readErr := os.ReadFile(path)
	if readErr != nil {
		snap := defaults()
		snap.path = path
		snap.exists = true
		snap.err = readErr
		if format, ferr := config.FormatFromPath(path); ferr == nil {
			snap.format = format
		}
		return snap
	}
	format, ferr := config.FormatFromPath(path)
	if ferr != nil {
		return configSnapshot{
			cfg:    config.DefaultConfig(),
			path:   path,
			exists: true,
			raw:    string(data),
			format: config.FormatYAML,
			err:    ferr,
		}
	}
	return configSnapshot{
		cfg:    cfg,
		path:   path,
		exists: true,
		raw:    string(data),
		format: format,
	}
}

func (b *Bridge) configViewFrom(snap configSnapshot) ConfigViewDTO {
	view := ConfigViewDTO{
		Exists:         snap.exists,
		Path:           snap.path,
		Format:         string(snap.format),
		Raw:            snap.raw,
		Safety:         safetyDTO(snap.cfg.Safety),
		Version:        snap.cfg.Version,
		OverrideCount:  len(snap.cfg.Overrides),
		CustomEntries:  len(snap.cfg.Entries),
		DefaultPath:    b.defaultConfigPath(),
		DefaultContent: defaultConfigYAML(),
	}
	if view.Format == "" {
		view.Format = string(config.FormatYAML)
	}
	if snap.err != nil {
		view.Error = snap.err.Error()
		view.Conflict = snap.conflict
	}
	return view
}

// GetConfig returns the current single-file configuration (or defaults when
// missing), plus the default path and default YAML content. Config conflicts
// and invalid files are surfaced in Error/Conflict without crashing.
func (b *Bridge) GetConfig() (ConfigViewDTO, error) {
	return b.configViewFrom(b.loadConfigSnapshot()), nil
}

func parseConfigFormat(s string) (config.Format, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case "yaml", "yml":
		return config.FormatYAML, nil
	case "toml":
		return config.FormatTOML, nil
	default:
		return "", fmt.Errorf("%w: %q (want yaml or toml)", config.ErrUnsupportedFormat, s)
	}
}

// checkConfigDirConflict enforces the single-file rule (C3) for canonical
// config filenames: at most one of config.yaml/config.yml/config.toml may
// coexist in a directory, and it must be the save target.
func checkConfigDirConflict(target string) error {
	base := filepath.Base(target)
	if base != "config.yaml" && base != "config.yml" && base != "config.toml" {
		return nil
	}
	dir := filepath.Dir(target)
	var found []string
	for _, name := range []string{"config.yaml", "config.yml", "config.toml"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if !info.IsDir() {
			found = append(found, path)
		}
	}
	if len(found) > 1 {
		return fmt.Errorf("%w: %v", config.ErrConfigConflict, found)
	}
	if len(found) == 1 && filepath.Clean(found[0]) != filepath.Clean(target) {
		return fmt.Errorf("%w: existing %s; cannot also write %s in the same directory", config.ErrConfigConflict, found[0], target)
	}
	return nil
}

// resolveConfigTarget picks the single file to save and its encoding.
func (b *Bridge) resolveConfigTarget(current configSnapshot, reqFormat config.Format) (string, config.Format, error) {
	target := b.defaultConfigPath()
	if current.exists && current.path != "" {
		target = current.path
	}
	if reqFormat == "" {
		if current.exists && current.format != "" {
			return current.path, current.format, nil
		}
		f, err := config.FormatFromPath(target)
		if err != nil {
			return "", "", err
		}
		return target, f, nil
	}
	if current.exists {
		if current.format != "" && current.format != reqFormat {
			return "", "", fmt.Errorf("%w: existing config %s is %s; cannot save %s content",
				config.ErrConfigConflict, current.path, current.format, reqFormat)
		}
		return current.path, reqFormat, nil
	}
	base := filepath.Base(target)
	canonical := base == "config.yaml" || base == "config.yml" || base == "config.toml"
	if canonical {
		isTOML := filepath.Ext(target) == ".toml"
		if (reqFormat == config.FormatTOML) != isTOML {
			name := "config.yaml"
			if reqFormat == config.FormatTOML {
				name = "config.toml"
			}
			target = filepath.Join(filepath.Dir(target), name)
		}
	}
	f, err := config.FormatFromPath(target)
	if err != nil {
		return "", "", err
	}
	if f != reqFormat {
		return "", "", fmt.Errorf("%w: path %q has the extension for %s, not %s",
			config.ErrUnsupportedFormat, target, f, reqFormat)
	}
	return target, reqFormat, nil
}

// writeFileAtomic writes data to a temp file in the target directory, fsyncs
// it, and renames it over path, creating the parent directory when needed.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".ddup-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace config %q: %w", path, err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// reloadConfig swaps the bridge's config, path guard, and engine after a
// successful config save, and drops scan/plan handles built against the old
// registry.
func (b *Bridge) reloadConfig() error {
	snap := b.loadConfigSnapshot()
	if snap.err != nil {
		return snap.err
	}
	guard, err := safety.NewPathGuard(safety.Options{
		HomeDir:             b.homeDir,
		ExtraProtectedPaths: snap.cfg.Safety.ExtraProtectedPaths,
	})
	if err != nil {
		return err
	}
	eng, err := b.buildEngine(snap.cfg, guard)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.cfg = snap.cfg
	b.guard = guard
	b.engine = eng
	b.configErr = nil
	b.configConflict = false
	b.scans = make(map[string]*storedScan)
	b.plans = make(map[string]*storedPlan)
	b.latestScanID = ""
	b.latestPlanID = ""
	b.mu.Unlock()
	return nil
}

// ValidateAndSaveConfig validates raw YAML/TOML content or a structured
// safety patch against config.Parse, Config.Validate, embedded.Resolve, and
// safety.NewPathGuard. With ValidateOnly it writes nothing; otherwise it
// enforces the single-file format rule, writes atomically, and reloads the
// bridge's engine, config, and path guard.
//
// Validation failures and format conflicts are returned in the result
// (valid=false, errors non-empty) with a nil error. A non-nil error is
// reserved for unexpected I/O failures.
func (b *Bridge) ValidateAndSaveConfig(req SaveConfigRequestDTO) (SaveConfigResultDTO, error) {
	current := b.loadConfigSnapshot()
	currentView := b.configViewFrom(current)
	fail := func(path string, format config.Format, errs ...string) SaveConfigResultDTO {
		return SaveConfigResultDTO{
			Valid:  false,
			Saved:  false,
			Path:   path,
			Format: string(format),
			Errors: errs,
			Config: currentView,
		}
	}

	if current.conflict {
		msg := "multiple config files found in the same directory"
		if current.err != nil {
			msg = current.err.Error()
		}
		if req.Safety != nil {
			msg += "; resolve the conflicting config files and fix the raw config file first"
		}
		return fail(current.path, current.format, msg), nil
	}
	if req.Safety != nil && current.err != nil {
		return fail(current.path, current.format, fmt.Sprintf(
			"cannot save structured safety settings while the existing config file is invalid: %v; fix the raw config file first",
			current.err)), nil
	}

	reqFormat, err := parseConfigFormat(req.Format)
	if err != nil {
		return fail(current.path, current.format, err.Error()), nil
	}
	target, format, err := b.resolveConfigTarget(current, reqFormat)
	if err != nil {
		msg := err.Error()
		if req.Safety != nil && errors.Is(err, config.ErrConfigConflict) {
			msg += "; fix the raw config file first"
		}
		return fail(current.path, current.format, msg), nil
	}

	// Single-file conflict check: config.Discover ran above (loadConfigSnapshot),
	// and canonical filenames are additionally checked for sibling formats.
	if err := checkConfigDirConflict(target); err != nil {
		msg := err.Error()
		if req.Safety != nil {
			msg += "; fix the raw config file first"
		}
		return fail(target, format, msg), nil
	}

	if req.RawContent != "" && req.Safety != nil {
		return fail(target, format, "provide either rawContent or safety, not both"), nil
	}
	if req.RawContent == "" && req.Safety == nil {
		return fail(target, format, "rawContent or safety is required"), nil
	}

	var data []byte
	if req.RawContent != "" {
		data = []byte(req.RawContent)
	} else {
		base := config.DefaultConfig()
		if current.err == nil && current.cfg != nil {
			base = current.cfg
		}
		merged := *base
		merged.Safety = safetyConfigFromDTO(*req.Safety)
		encoded := encodeConfig(&merged, format)
		if encoded == "" {
			return fail(target, format, fmt.Sprintf("encode %s config failed", format)), nil
		}
		data = []byte(encoded)
	}

	parsed, perr := config.Parse(data, format)
	var errs []string
	if perr != nil {
		errs = append(errs, perr.Error())
	} else {
		if err := parsed.Validate(); err != nil {
			errs = append(errs, err.Error())
		}
		if _, err := embedded.Resolve(parsed.Overrides, parsed.Entries); err != nil {
			errs = append(errs, err.Error())
		}
		if _, err := safety.NewPathGuard(safety.Options{
			HomeDir:             b.homeDir,
			ExtraProtectedPaths: parsed.Safety.ExtraProtectedPaths,
		}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fail(target, format, errs...), nil
	}

	preview := configSnapshot{
		cfg:    parsed,
		path:   target,
		exists: current.exists,
		raw:    string(data),
		format: format,
	}
	if req.ValidateOnly {
		return SaveConfigResultDTO{
			Valid:  true,
			Saved:  false,
			Path:   target,
			Format: string(format),
			Errors: []string{},
			Config: b.configViewFrom(preview),
		}, nil
	}

	if err := writeFileAtomic(target, data); err != nil {
		return SaveConfigResultDTO{
			Valid:  true,
			Saved:  false,
			Path:   target,
			Format: string(format),
			Errors: []string{err.Error()},
			Config: currentView,
		}, err
	}
	if err := b.reloadConfig(); err != nil {
		return SaveConfigResultDTO{
			Valid:  true,
			Saved:  true,
			Path:   target,
			Format: string(format),
			Errors: []string{err.Error()},
			Config: b.configViewFrom(b.loadConfigSnapshot()),
		}, err
	}
	return SaveConfigResultDTO{
		Valid:  true,
		Saved:  true,
		Path:   target,
		Format: string(format),
		Errors: []string{},
		Config: b.configViewFrom(b.loadConfigSnapshot()),
	}, nil
}
