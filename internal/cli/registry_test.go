package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/registry"
)

func TestRegistryListAndShow(t *testing.T) {
	env := newTestEnv(t)
	customTarget := filepath.Join(env.home, "custom-cache")
	cfgPath := env.configPath()
	cfg := newConfig()
	disabled := false
	cfg.Overrides = map[string]registry.Override{
		"go-build-cache": {Enabled: &disabled},
	}
	cfg.Entries = []registry.Entry{
		fsEntry("custom-entry", "Custom Entry", registry.KindCleanup, "custom-cat", registry.RiskSafe, customTarget),
	}
	writeConfig(t, cfgPath, cfg)

	listRes := runCLI(t, env.opts("registry", "list", "--json", "--config", cfgPath))
	if listRes.err != nil {
		t.Fatalf("registry list: %v (stderr %s)", listRes.err, listRes.stderr)
	}
	list := parseJSON[registryListOutput](t, listRes.stdout)
	if list.ConfigPath != cfgPath {
		t.Fatalf("config_path = %q, want %q", list.ConfigPath, cfgPath)
	}
	if list.Count == 0 || list.Count != len(list.Entries) {
		t.Fatalf("unexpected count: %d entries %d", list.Count, len(list.Entries))
	}
	byID := make(map[string]registryListEntryOutput, len(list.Entries))
	for _, e := range list.Entries {
		byID[e.ID] = e
	}
	builtin, ok := byID["go-build-cache"]
	if !ok {
		t.Fatal("built-in go-build-cache missing")
	}
	if builtin.Enabled || builtin.Source != registry.SourceBuiltin || builtin.Kind != "cleanup" {
		t.Fatalf("override not reflected: %+v", builtin)
	}
	custom, ok := byID["custom-entry"]
	if !ok {
		t.Fatal("custom-entry missing from list")
	}
	if !custom.Enabled || custom.Source != registry.SourceCustom || custom.Kind != "cleanup" ||
		custom.Category != "custom-cat" || custom.Risk != "safe" {
		t.Fatalf("unexpected custom entry: %+v", custom)
	}

	showRes := runCLI(t, env.opts("registry", "show", "custom-entry", "--json", "--config", cfgPath))
	if showRes.err != nil {
		t.Fatalf("registry show: %v (stderr %s)", showRes.err, showRes.stderr)
	}
	show := parseJSON[registryShowOutput](t, showRes.stdout)
	if show.ConfigPath != cfgPath || show.Entry.ID != "custom-entry" || show.Entry.Name != "Custom Entry" {
		t.Fatalf("unexpected show output: %+v", show)
	}
	if show.Entry.Primitive.Type != "fs" || show.Entry.Primitive.FS == nil ||
		len(show.Entry.Primitive.FS.Paths) != 1 || show.Entry.Primitive.FS.Paths[0] != customTarget {
		t.Fatalf("show primitive details incomplete: %+v", show.Entry.Primitive)
	}
	if show.Entry.Detect.Binaries == nil || show.Entry.Detect.Paths == nil {
		t.Fatalf("detect arrays should be non-nil: %+v", show.Entry.Detect)
	}

	// Show a built-in descriptor with a cmd probe/run spec as well.
	builtinShow := runCLI(t, env.opts("registry", "show", "brew-formulae", "--json", "--config", cfgPath))
	if builtinShow.err != nil {
		t.Fatalf("registry show builtin: %v", builtinShow.err)
	}
	bshow := parseJSON[registryShowOutput](t, builtinShow.stdout)
	if bshow.Entry.Primitive.Type != "cmd" || bshow.Entry.Primitive.Cmd == nil ||
		bshow.Entry.Primitive.Cmd.Probe == nil || bshow.Entry.Primitive.Cmd.Run == nil {
		t.Fatalf("builtin cmd descriptor missing probe/run: %+v", bshow.Entry.Primitive)
	}
	if bshow.Entry.Source != registry.SourceBuiltin {
		t.Fatalf("builtin source = %q", bshow.Entry.Source)
	}

	missing := runCLI(t, env.opts("registry", "show", "no-such-entry", "--json", "--config", cfgPath))
	if missing.err == nil {
		t.Fatal("expected error for missing show id")
	}
	envErr := parseJSON[map[string]string](t, missing.stdout)
	if !strings.Contains(envErr["error"], "not found") {
		t.Fatalf("unexpected error envelope: %v", envErr)
	}

	human := runCLI(t, env.opts("registry", "list", "--config", cfgPath))
	if human.err != nil {
		t.Fatalf("registry list human: %v", human.err)
	}
	for _, want := range []string{"ID", "custom-entry", "go-build-cache"} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("human list missing %q", want)
		}
	}
	showHuman := runCLI(t, env.opts("registry", "show", "custom-entry", "--config", cfgPath))
	if showHuman.err != nil {
		t.Fatalf("registry show human: %v", showHuman.err)
	}
	if !strings.Contains(showHuman.stdout, "source: custom") || !strings.Contains(showHuman.stdout, "primitive:") {
		t.Fatalf("unexpected human show: %q", showHuman.stdout)
	}
}

func TestRegistryValidate(t *testing.T) {
	env := newTestEnv(t)
	cfgPath := env.configPath()
	cfg := newConfig()
	cfg.Entries = []registry.Entry{
		fsEntry("custom-entry", "Custom Entry", registry.KindCleanup, "custom-cat", registry.RiskSafe, filepath.Join(env.home, "x")),
	}
	writeConfig(t, cfgPath, cfg)

	res := runCLI(t, env.opts("registry", "validate", "--json", "--config", cfgPath))
	if res.err != nil {
		t.Fatalf("registry validate valid: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[validateOutput](t, res.stdout)
	if !out.Valid || len(out.Diagnostics) != 0 {
		t.Fatalf("expected valid config: %+v", out)
	}
	if out.BuiltinEntries == 0 || out.ResolvedEntries != out.BuiltinEntries+1 {
		t.Fatalf("unexpected entry counts: %+v", out)
	}
	if out.ConfigPath != cfgPath {
		t.Fatalf("config_path = %q, want %q", out.ConfigPath, cfgPath)
	}

	// Unknown field in config -> strict validation error, non-zero exit, JSON report.
	badPath := filepath.Join(env.home, "bad", "config.yaml")
	writeFile(t, badPath, "version: 1\nsafety:\n  trash_first: true\n  unknown_setting: true\n")
	bad := runCLI(t, env.opts("registry", "validate", "--json", "--config", badPath))
	if bad.err == nil {
		t.Fatal("expected validation error for unknown config field")
	}
	badOut := parseJSON[validateOutput](t, bad.stdout)
	if badOut.Valid || len(badOut.Diagnostics) == 0 {
		t.Fatalf("expected invalid report: %+v", badOut)
	}
	if badOut.Diagnostics[0].Source != "config" || badOut.Diagnostics[0].Level != "error" {
		t.Fatalf("unexpected diagnostic: %+v", badOut.Diagnostics[0])
	}
	if !strings.Contains(badOut.Diagnostics[0].Message, "unknown_setting") {
		t.Fatalf("diagnostic message = %q", badOut.Diagnostics[0].Message)
	}

	// Risk-downgrade override is caught by Resolve and surfaced by validate.
	downgrade := registry.RiskSafe
	cfg2 := newConfig()
	cfg2.Overrides = map[string]registry.Override{
		"docker-build-cache": {Risk: &downgrade},
	}
	downgradePath := filepath.Join(env.home, "downgrade", "config.yaml")
	writeConfig(t, downgradePath, cfg2)
	dg := runCLI(t, env.opts("registry", "validate", "--json", "--config", downgradePath))
	if dg.err == nil {
		t.Fatal("expected risk downgrade validation error")
	}
	dgOut := parseJSON[validateOutput](t, dg.stdout)
	if dgOut.Valid || len(dgOut.Diagnostics) == 0 || dgOut.Diagnostics[0].Source != "registry" {
		t.Fatalf("unexpected downgrade report: %+v", dgOut)
	}
	if !strings.Contains(dgOut.Diagnostics[0].Message, "cannot downgrade risk") {
		t.Fatalf("downgrade diagnostic = %q", dgOut.Diagnostics[0].Message)
	}

	human := runCLI(t, env.opts("registry", "validate", "--config", cfgPath))
	if human.err != nil {
		t.Fatalf("validate human: %v", human.err)
	}
	if !strings.Contains(human.stdout, "registry valid") {
		t.Fatalf("unexpected human validate output: %q", human.stdout)
	}
	badHuman := runCLI(t, env.opts("registry", "validate", "--config", badPath))
	if badHuman.err == nil {
		t.Fatal("expected human validation error")
	}
	if !strings.Contains(badHuman.stdout, "registry invalid") {
		t.Fatalf("unexpected human invalid output: %q", badHuman.stdout)
	}
}

func TestRegistryConfigPath(t *testing.T) {
	env := newTestEnv(t)
	res := runCLI(t, env.opts("registry", "config-path", "--json"))
	if res.err != nil {
		t.Fatalf("config-path: %v", res.err)
	}
	out := parseJSON[configPathOutput](t, res.stdout)
	if out.DiscoveredPath != "" || out.Exists {
		t.Fatalf("expected no discovered config: %+v", out)
	}
	wantDefault := filepath.Join(env.xdg, "ddup", "config.yaml")
	if out.DefaultPath != wantDefault {
		t.Fatalf("default_path = %q, want %q", out.DefaultPath, wantDefault)
	}
	if out.HomeDir != env.home || out.XDGConfigHome != env.xdg {
		t.Fatalf("home/xdg mismatch: %+v", out)
	}
	if len(out.Precedence) == 0 || out.Precedence[0] != "--config" {
		t.Fatalf("precedence missing: %+v", out.Precedence)
	}
	if len(out.Candidates) == 0 {
		t.Fatalf("candidates missing: %+v", out)
	}

	// Explicit --config takes top precedence.
	explicit := filepath.Join(env.home, "explicit", "custom.yaml")
	writeFile(t, explicit, "version: 1\n")
	res = runCLI(t, env.opts("registry", "config-path", "--json", "--config", explicit))
	if res.err != nil {
		t.Fatalf("config-path explicit: %v", res.err)
	}
	out = parseJSON[configPathOutput](t, res.stdout)
	if out.DiscoveredPath != explicit || !out.Exists || out.Format != "yaml" || out.Explicit != explicit {
		t.Fatalf("explicit config-path output: %+v", out)
	}

	// DDUP_CONFIG is next, then XDG discovery.
	envDir := filepath.Join(env.xdg, "ddup")
	xdgPath := filepath.Join(envDir, "config.toml")
	writeFile(t, xdgPath, "version = 1\n")
	res = runCLI(t, env.opts("registry", "config-path", "--json"))
	if res.err != nil {
		t.Fatalf("config-path xdg: %v", res.err)
	}
	out = parseJSON[configPathOutput](t, res.stdout)
	if out.DiscoveredPath != xdgPath || out.Format != "toml" || !out.Exists {
		t.Fatalf("xdg discovery output: %+v", out)
	}

	envPath := filepath.Join(env.home, "env", "config.yml")
	writeFile(t, envPath, "version: 1\n")
	env.env["DDUP_CONFIG"] = envPath
	res = runCLI(t, env.opts("registry", "config-path", "--json"))
	if res.err != nil {
		t.Fatalf("config-path env: %v", res.err)
	}
	out = parseJSON[configPathOutput](t, res.stdout)
	if out.DiscoveredPath != envPath || out.EnvConfig != envPath || out.Format != "yaml" {
		t.Fatalf("env discovery output: %+v", out)
	}
	delete(env.env, "DDUP_CONFIG")

	// Multiple formats in the same directory conflict (C3).
	writeFile(t, filepath.Join(envDir, "config.yaml"), "version: 1\n")
	conflict := runCLI(t, env.opts("registry", "config-path", "--json"))
	if conflict.err == nil {
		t.Fatal("expected config conflict error")
	}
	if !errors.Is(conflict.err, config.ErrConfigConflict) {
		t.Fatalf("err = %v, want config.ErrConfigConflict", conflict.err)
	}
	envErr := parseJSON[map[string]string](t, conflict.stdout)
	if !strings.Contains(envErr["error"], "multiple config files") {
		t.Fatalf("unexpected conflict envelope: %v", envErr)
	}

	// Human output.
	_ = os.Remove(filepath.Join(envDir, "config.yaml"))
	_ = os.Remove(xdgPath)
	human := runCLI(t, env.opts("registry", "config-path"))
	if human.err != nil {
		t.Fatalf("config-path human: %v", human.err)
	}
	if !strings.Contains(human.stdout, "precedence:") || !strings.Contains(human.stdout, "default:") {
		t.Fatalf("unexpected human config-path: %q", human.stdout)
	}
}

func TestRegistryInitTemplatesOverwriteAndConflict(t *testing.T) {
	env := newTestEnv(t)
	cfgPath := env.configPath()

	res := runCLI(t, env.opts("registry", "init", "--json"))
	if res.err != nil {
		t.Fatalf("registry init: %v (stderr %s)", res.err, res.stderr)
	}
	out := parseJSON[initConfigOutput](t, res.stdout)
	if out.Path != cfgPath || out.Format != "yaml" || !out.Created || out.Overwritten {
		t.Fatalf("unexpected init output: %+v", out)
	}
	if _, err := config.LoadFile(cfgPath); err != nil {
		t.Fatalf("generated yaml config does not parse: %v", err)
	}
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Refuse overwrite without --force.
	refuse := runCLI(t, env.opts("registry", "init", "--json"))
	if refuse.err == nil {
		t.Fatal("expected overwrite refusal")
	}
	if !errors.Is(refuse.err, os.ErrExist) {
		t.Fatalf("err = %v, want os.ErrExist", refuse.err)
	}
	after, _ := os.ReadFile(cfgPath)
	if string(before) != string(after) {
		t.Fatal("refused init changed existing config")
	}
	envErr := parseJSON[map[string]string](t, refuse.stdout)
	if !strings.Contains(envErr["error"], "refusing to overwrite") {
		t.Fatalf("unexpected refusal envelope: %v", envErr)
	}

	// --force overwrites.
	writeFile(t, cfgPath, "sentinel: true\n")
	forced := runCLI(t, env.opts("registry", "init", "--json", "--force"))
	if forced.err != nil {
		t.Fatalf("registry init --force: %v", forced.err)
	}
	fout := parseJSON[initConfigOutput](t, forced.stdout)
	if !fout.Overwritten || fout.Created {
		t.Fatalf("unexpected force output: %+v", fout)
	}
	if _, err := config.LoadFile(cfgPath); err != nil {
		t.Fatalf("forced config does not parse: %v", err)
	}

	// Explicit path and TOML format inference.
	customDir := filepath.Join(env.home, "toml-dir")
	tomlPath := filepath.Join(customDir, "config.toml")
	tomlRes := runCLI(t, env.opts("registry", "init", "--json", "--path", tomlPath))
	if tomlRes.err != nil {
		t.Fatalf("init toml: %v", tomlRes.err)
	}
	tout := parseJSON[initConfigOutput](t, tomlRes.stdout)
	if tout.Format != "toml" || tout.Path != tomlPath || !tout.Created {
		t.Fatalf("unexpected toml init output: %+v", tout)
	}
	if _, err := config.LoadFile(tomlPath); err != nil {
		t.Fatalf("generated toml config does not parse: %v", err)
	}

	// Mismatched explicit --format vs path extension.
	mismatch := runCLI(t, env.opts("registry", "init", "--json", "--path", filepath.Join(env.home, "mismatch.toml"), "--format", "yaml"))
	if mismatch.err == nil {
		t.Fatal("expected format/path mismatch error")
	}
	_ = parseJSON[map[string]string](t, mismatch.stdout)

	// Creating yaml alongside toml in the same directory is a C3 conflict,
	// even with --force.
	conflictPath := filepath.Join(customDir, "config.yaml")
	conflict := runCLI(t, env.opts("registry", "init", "--json", "--path", conflictPath, "--force"))
	if conflict.err == nil {
		t.Fatal("expected multi-format conflict error")
	}
	if !errors.Is(conflict.err, config.ErrConfigConflict) {
		t.Fatalf("err = %v, want config.ErrConfigConflict", conflict.err)
	}
	if _, err := os.Stat(conflictPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conflicting config must not be created: %v", err)
	}

	// Passing an existing directory writes config.<ext> inside it.
	dirTarget := filepath.Join(env.home, "as-dir")
	if err := os.MkdirAll(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	dirRes := runCLI(t, env.opts("registry", "init", "--json", "--path", dirTarget, "--format", "yaml"))
	if dirRes.err != nil {
		t.Fatalf("init dir: %v", dirRes.err)
	}
	dout := parseJSON[initConfigOutput](t, dirRes.stdout)
	if dout.Path != filepath.Join(dirTarget, "config.yaml") || dout.Format != "yaml" {
		t.Fatalf("unexpected dir init output: %+v", dout)
	}
	if _, err := config.LoadFile(dout.Path); err != nil {
		t.Fatalf("dir init config does not parse: %v", err)
	}

	// DDUP_CONFIG is honored as the default init target.
	envTarget := filepath.Join(env.home, "env-init", "config.toml")
	env.env["DDUP_CONFIG"] = envTarget
	envRes := runCLI(t, env.opts("registry", "init", "--json"))
	if envRes.err != nil {
		t.Fatalf("init DDUP_CONFIG: %v", envRes.err)
	}
	eout := parseJSON[initConfigOutput](t, envRes.stdout)
	if eout.Path != envTarget || eout.Format != "toml" {
		t.Fatalf("unexpected DDUP_CONFIG init output: %+v", eout)
	}
	if _, err := config.LoadFile(envTarget); err != nil {
		t.Fatalf("DDUP_CONFIG init config does not parse: %v", err)
	}

	// Human output smoke test.
	humanPath := filepath.Join(env.home, "human-init", "config.yaml")
	human := runCLI(t, env.opts("registry", "init", "--path", humanPath))
	if human.err != nil {
		t.Fatalf("init human: %v", human.err)
	}
	if !strings.Contains(human.stdout, "Wrote yaml config") {
		t.Fatalf("unexpected init human output: %q", human.stdout)
	}
}
