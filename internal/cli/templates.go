package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lidessen/ddup/internal/config"
)

var standardConfigNames = []string{"config.yaml", "config.yml", "config.toml"}

func formatExt(format config.Format) string {
	if format == config.FormatTOML {
		return "toml"
	}
	return "yaml"
}

func parseConfigFormat(raw string) (config.Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "yaml", "yml":
		return config.FormatYAML, nil
	case "toml":
		return config.FormatTOML, nil
	default:
		return "", fmt.Errorf("%w: --format %q must be yaml or toml", config.ErrUnsupportedFormat, raw)
	}
}

func formatFromConfigExt(path string) (config.Format, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		return config.FormatYAML, nil
	case ".toml":
		return config.FormatTOML, nil
	default:
		return "", fmt.Errorf("%w: %q must end in .yaml, .yml, or .toml", config.ErrUnsupportedFormat, path)
	}
}

// resolveConfigTarget resolves a --path/--to target plus --format flag into a
// concrete file path and format. Empty rawPath uses DDUP_CONFIG when set and
// otherwise the C3 default location ($XDG_CONFIG_HOME/ddup/config.<ext>).
func (s *cliState) resolveConfigTarget(rawPath, rawFormat string) (string, config.Format, error) {
	var explicitFormat config.Format
	formatSet := false
	if strings.TrimSpace(rawFormat) != "" {
		f, err := parseConfigFormat(rawFormat)
		if err != nil {
			return "", "", err
		}
		explicitFormat = f
		formatSet = true
	}

	home, err := s.homeDir()
	if err != nil {
		return "", "", err
	}
	target := strings.TrimSpace(rawPath)
	if target == "" {
		if envPath := strings.TrimSpace(s.getenv("DDUP_CONFIG")); envPath != "" {
			target = expandUserPath(home, envPath)
		}
	}
	if target == "" {
		f := config.FormatYAML
		if formatSet {
			f = explicitFormat
		}
		p, err := s.defaultConfigPath(f)
		if err != nil {
			return "", "", err
		}
		return p, f, nil
	}

	target = expandUserPath(home, target)
	if isDirectoryTarget(target) {
		f := config.FormatYAML
		if formatSet {
			f = explicitFormat
		}
		return filepath.Join(target, "config."+formatExt(f)), f, nil
	}
	extFormat, err := formatFromConfigExt(target)
	if err != nil {
		return "", "", fmt.Errorf("cli: unsupported config target: %w", err)
	}
	if formatSet && explicitFormat != extFormat {
		return "", "", fmt.Errorf("cli: --format %s conflicts with target path %q", explicitFormat, target)
	}
	return target, extFormat, nil
}

func isDirectoryTarget(path string) bool {
	if strings.HasSuffix(path, string(os.PathSeparator)) || strings.HasSuffix(path, "/") {
		return true
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// checkConfigTargetConflict enforces C3's single-file rule: never create a
// second config format in a directory that already has a different one.
func checkConfigTargetConflict(target string) error {
	base := filepath.Base(target)
	standard := false
	for _, name := range standardConfigNames {
		if name == base {
			standard = true
			break
		}
	}
	if !standard {
		return nil
	}
	dir := filepath.Dir(target)
	var found []string
	for _, name := range standardConfigNames {
		if name == base {
			continue
		}
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err == nil {
			if !info.IsDir() {
				found = append(found, p)
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("%w: %v (refusing to create %s alongside another format)", config.ErrConfigConflict, found, target)
	}
	return nil
}

// canonicalPath resolves a path to an absolute, symlink-resolved form. When
// the path itself does not exist yet, symlinks in its nearest existing
// ancestor are resolved so alias paths compare equal to their real target.
func canonicalPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	dir := abs
	var suffix []string
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		suffix = append([]string{filepath.Base(dir)}, suffix...)
		dir = parent
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(append([]string{resolved}, suffix...)...)
		}
	}
	return abs
}

// sameConfigFile reports whether two paths refer to the same file, including
// symlink aliases and hard links.
func sameConfigFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if canonicalPath(a) == canonicalPath(b) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA == nil && errB == nil && os.SameFile(infoA, infoB) {
		return true
	}
	return false
}

// Test hooks for deterministic atomic-write failure injection.
var (
	createConfigTempFile = func(dir string) (*os.File, error) {
		return os.CreateTemp(dir, ".ddup-config-*.tmp")
	}
	renameConfigFile = os.Rename
)

// writeConfigTarget writes a config file atomically: data is written, synced,
// and closed in a temporary file in the destination directory and then
// published into place. With force the temp file atomically replaces the
// destination via rename; without force it is published with a hard link
// (os.Link), which fails with EEXIST rather than overwriting a file that
// appeared concurrently (including a dangling symlink). An existing config is
// never truncated or removed if any step fails. It refuses to overwrite unless
// force is set and reports whether an existing file was replaced.
func writeConfigTarget(path string, data []byte, force bool) (overwritten bool, err error) {
	info, statErr := os.Lstat(path)
	exists := false
	switch {
	case statErr == nil:
		if info.IsDir() {
			return false, fmt.Errorf("cli: config target %q is a directory", path)
		}
		exists = true
		if !force {
			return false, fmt.Errorf("%w: refusing to overwrite %q (pass --force to replace it)", os.ErrExist, path)
		}
	case errors.Is(statErr, os.ErrNotExist):
	default:
		return false, statErr
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("cli: create config directory: %w", err)
	}
	f, err := createConfigTempFile(dir)
	if err != nil {
		return false, fmt.Errorf("cli: create temp config for %q: %w", path, err)
	}
	tmp := f.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("cli: write config %q: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("cli: sync config %q: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("cli: close config %q: %w", path, err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return false, fmt.Errorf("cli: chmod config %q: %w", path, err)
	}
	if force {
		if err := renameConfigFile(tmp, path); err != nil {
			return false, fmt.Errorf("cli: replace config %q: %w", path, err)
		}
		removeTmp = false
		return exists, nil
	}
	// Atomic no-replace publication: os.Link fails with EEXIST if path appeared
	// after the Lstat check above, so concurrent writers cannot overwrite one
	// another and a dangling symlink is never replaced.
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, fmt.Errorf("%w: refusing to overwrite %q (pass --force to replace it)", os.ErrExist, path)
		}
		return false, fmt.Errorf("cli: publish config %q: %w", path, err)
	}
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("cli: remove temp config %q: %w", tmp, err)
	}
	removeTmp = false
	return false, nil
}

func initConfigYAML() string {
	return `# DDUP v2 user configuration (single file).
#
# Discovery order (C3): --config -> DDUP_CONFIG -> $XDG_CONFIG_HOME/ddup/ -> ~/.config/ddup/.
# Keep exactly one of config.yaml, config.yml, or config.toml in a directory.
# Overrides may add protections or raise risk, never weaken core safety.
version: 1

safety:
  # Move deletions to the Trash before permanent removal (Trash-first default).
  trash_first: true
  # Destructive entries stay blocked unless this is true and the run confirms them.
  allow_destructive: false
  # Maximum concurrent entry workers (>= 1).
  max_concurrency: 4
  # Additive protected paths; core protections always remain in force.
  extra_protected_paths: []

# Disable or raise the risk of built-in entries (risk can never be lowered):
# overrides:
#   go-build-cache:
#     enabled: false
#     risk: caution
#
# Declarative custom entries are merged with built-ins and overrides:
# entries:
#   - id: my-cache
#     name: My Cache
#     description: Example custom cleanup entry.
#     kind: cleanup
#     category: dev-caches
#     risk: safe
#     enabled_by_default: true
#     platforms: [darwin]
#     primitive:
#       type: fs
#       fs:
#         paths: ["~/Library/Caches/com.example.app"]
#         action: trash
`
}

func initConfigTOML() string {
	return `# DDUP v2 user configuration (single file).
#
# Discovery order (C3): --config -> DDUP_CONFIG -> $XDG_CONFIG_HOME/ddup/ -> ~/.config/ddup/.
# Keep exactly one of config.yaml, config.yml, or config.toml in a directory.
# Overrides may add protections or raise risk, never weaken core safety.
version = 1

[safety]
# Move deletions to the Trash before permanent removal (Trash-first default).
trash_first = true
# Destructive entries stay blocked unless this is true and the run confirms them.
allow_destructive = false
# Maximum concurrent entry workers (>= 1).
max_concurrency = 4
# Additive protected paths; core protections always remain in force.
extra_protected_paths = []

# Disable or raise the risk of built-in entries (risk can never be lowered):
# [overrides.go-build-cache]
# enabled = false
# risk = "caution"
#
# Declarative custom entries are appended with [[entries]] tables.
`
}

func renderInitConfig(format config.Format) ([]byte, error) {
	var content string
	switch format {
	case config.FormatTOML:
		content = initConfigTOML()
	default:
		content = initConfigYAML()
	}
	data := []byte(content)
	if _, err := config.Parse(data, format); err != nil {
		return nil, fmt.Errorf("cli: generated config template failed validation: %w", err)
	}
	return data, nil
}

// sanitizeCommentLine makes arbitrary legacy text safe inside a single-line
// YAML or TOML comment.
func sanitizeCommentLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
}

func renderMigrateComments(legacyPath string, tasks []config.LegacyTask) string {
	var b strings.Builder
	b.WriteString("# DDUP v2 user configuration generated by `ddup migrate`.\n")
	fmt.Fprintf(&b, "# Source: %s (read-only; never modified).\n", sanitizeCommentLine(legacyPath))
	b.WriteString("#\n")
	b.WriteString("# Legacy v1 task semantics are not imported into the v2 runtime schema (CORE-DESIGN C7).\n")
	if len(tasks) == 0 {
		b.WriteString("# The legacy file contained no tasks.\n")
	} else {
		b.WriteString("# Review the v1 tasks below and recreate any still needed as declarative v2 entries.\n")
		for i, t := range tasks {
			state := "enabled"
			if t.IsDisabled() {
				state = "disabled"
			}
			fmt.Fprintf(&b, "#   [%d] %s (%s)\n", i, sanitizeCommentLine(t.Name), state)
			fmt.Fprintf(&b, "#       command: %s\n", sanitizeCommentLine(t.Command))
			if strings.TrimSpace(t.CheckCommand) != "" {
				fmt.Fprintf(&b, "#       check_command: %s\n", sanitizeCommentLine(t.CheckCommand))
			}
			if strings.TrimSpace(t.Description) != "" {
				fmt.Fprintf(&b, "#       description: %s\n", sanitizeCommentLine(t.Description))
			}
		}
	}
	b.WriteString("\n")
	return b.String()
}

func renderMigrateConfig(format config.Format, legacyPath string, tasks []config.LegacyTask) ([]byte, error) {
	base, err := renderInitConfig(format)
	if err != nil {
		return nil, err
	}
	data := []byte(renderMigrateComments(legacyPath, tasks) + string(base))
	if _, err := config.Parse(data, format); err != nil {
		return nil, fmt.Errorf("cli: generated migrated config failed validation: %w", err)
	}
	return data, nil
}
