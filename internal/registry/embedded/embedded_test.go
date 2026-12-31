package embedded_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/registry/embedded"
	"github.com/lidessen/ddup/internal/safety"
)

var (
	requiredUpgrades = []string{
		"brew-formulae",
		"brew-casks",
		"mas-apps",
		"macos-sparkle-apps",
		"rustup-toolchain",
		"bun-cli",
		"npm-global",
		"pnpm-global",
		"uv-tools",
		"pipx-packages",
		"mise-tools",
		"gh-extensions",
		"claude-cli",
		"codex-cli",
	}
	requiredCleanups = []string{
		"macos-temp-items",
		"macos-user-logs",
		"macos-user-crash-reports",
		"macos-system-crash-reports",
		"stale-git-worktrees",
		"homebrew-cache",
		"go-build-cache",
		"go-mod-cache",
		"bun-cache",
		"npm-cache",
		"pnpm-store-cache",
		"yarn-cache",
		"cargo-cache",
		"pip-cache",
		"uv-cache",
		"cocoapods-cache",
		"gradle-cache",
		"xcode-derived-data",
		"docker-build-cache",
		"docker-dangling-images",
		"orbstack-cache",
		"podman-prune",
		"coresimulator-unavailable",
		"coresimulator-caches",
		"ios-mobilesync-backups",
		"xcode-ios-device-support",
		"xcode-archives",
		"ios-ipsw-firmware",
		"rust-incremental-cache",
	}
)

func TestLoadBuiltins(t *testing.T) {
	first, err := embedded.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins: %v", err)
	}
	if first.Version != registry.Version {
		t.Errorf("Version = %d, want %d", first.Version, registry.Version)
	}
	if len(first.Entries) == 0 {
		t.Fatal("LoadBuiltins returned no entries")
	}
	if err := first.Validate(); err != nil {
		t.Errorf("loaded registry does not validate: %v", err)
	}
	if !sort.SliceIsSorted(first.Entries, func(i, j int) bool {
		return first.Entries[i].ID < first.Entries[j].ID
	}) {
		t.Error("LoadBuiltins entries are not sorted by ID")
	}
	seen := make(map[string]int, len(first.Entries))
	for _, e := range first.Entries {
		if !registry.ValidID(e.ID) {
			t.Errorf("builtin id %q is not kebab-case", e.ID)
		}
		seen[e.ID]++
		if e.Source != "" {
			t.Errorf("builtin %q has Source %q before Resolve", e.ID, e.Source)
		}
		if !hasString(e.Platforms, "darwin") {
			t.Errorf("builtin %q platforms %v do not include darwin", e.ID, e.Platforms)
		}
	}
	for id, count := range seen {
		if count != 1 {
			t.Errorf("builtin id %q appears %d times", id, count)
		}
	}

	// Deterministic ordering and content across calls.
	second, err := embedded.LoadBuiltins()
	if err != nil {
		t.Fatalf("second LoadBuiltins: %v", err)
	}
	if !reflect.DeepEqual(first.Entries, second.Entries) {
		t.Error("LoadBuiltins is not deterministic across calls")
	}

	// Each call must return fresh, unshared data.
	first.Entries[0].Name = "mutated"
	for i := range first.Entries {
		e := &first.Entries[i]
		switch {
		case e.Primitive.FS != nil && len(e.Primitive.FS.Paths) > 0:
			e.Primitive.FS.Paths[0] = "/mutated"
		case e.Primitive.GitWorktree != nil && len(e.Primitive.GitWorktree.Paths) > 0:
			e.Primitive.GitWorktree.Paths[0] = "/mutated"
		case e.Primitive.Cmd != nil:
			if e.Primitive.Cmd.Probe != nil && len(e.Primitive.Cmd.Probe.Args) > 0 {
				e.Primitive.Cmd.Probe.Args[0] = "mutated"
			}
			if e.Primitive.Cmd.Run != nil && len(e.Primitive.Cmd.Run.Args) > 0 {
				e.Primitive.Cmd.Run.Args[0] = "mutated"
			}
		case e.Primitive.AppBundle != nil && len(e.Primitive.AppBundle.ScanPaths) > 0:
			e.Primitive.AppBundle.ScanPaths[0] = "/mutated"
		}
	}
	third, err := embedded.LoadBuiltins()
	if err != nil {
		t.Fatalf("third LoadBuiltins: %v", err)
	}
	if !reflect.DeepEqual(second.Entries, third.Entries) {
		t.Error("mutating a loaded Registry affected a later LoadBuiltins call")
	}

	entries, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	if !reflect.DeepEqual(entries, second.Entries) {
		t.Error("BuiltinEntries differs from LoadBuiltins entries")
	}
}

func TestRequiredBuiltinEntries(t *testing.T) {
	entries, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	byID := indexEntries(entries)
	for _, id := range requiredUpgrades {
		e, ok := byID[id]
		if !ok {
			t.Errorf("missing required upgrade entry %q", id)
			continue
		}
		if e.Kind != registry.KindUpgrade {
			t.Errorf("entry %q kind = %q, want upgrade", id, e.Kind)
		}
	}
	for _, id := range requiredCleanups {
		e, ok := byID[id]
		if !ok {
			t.Errorf("missing required cleanup entry %q", id)
			continue
		}
		if e.Kind != registry.KindCleanup {
			t.Errorf("entry %q kind = %q, want cleanup", id, e.Kind)
		}
	}
}

func TestBuiltinTargetsPassSafetyGuard(t *testing.T) {
	entries, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	synthetic, err := safety.NewPathGuard(safety.Options{HomeDir: "/__ddup_home__"})
	if err != nil {
		t.Fatalf("NewPathGuard synthetic: %v", err)
	}
	realHome := t.TempDir()
	realGuard, err := safety.NewPathGuard(safety.Options{HomeDir: realHome})
	if err != nil {
		t.Fatalf("NewPathGuard temp home: %v", err)
	}
	guards := []struct {
		name  string
		guard *safety.PathGuard
	}{
		{"synthetic", synthetic},
		{"temp-home", realGuard},
	}
	check := func(g *safety.PathGuard, guardName, entryID, field, path string) {
		t.Helper()
		if err := g.Check(path); err != nil {
			t.Errorf("%s guard rejected %s %s %q: %v", guardName, entryID, field, path, err)
		}
	}
	checked := 0
	for _, e := range entries {
		for _, gv := range guards {
			for _, p := range e.Detect.Paths {
				check(gv.guard, gv.name, e.ID, "detect.paths", p)
			}
			switch e.Primitive.Type {
			case registry.PrimitiveFS:
				s := e.Primitive.FS
				if s == nil {
					t.Fatalf("%s: nil fs spec", e.ID)
				}
				for _, p := range s.Paths {
					check(gv.guard, gv.name, e.ID, "fs.paths", p)
					checked++
				}
				if s.Action != "trash" {
					t.Errorf("%s: fs.action = %q, want trash-first", e.ID, s.Action)
				}
			case registry.PrimitiveGitWorktree:
				s := e.Primitive.GitWorktree
				if s == nil {
					t.Fatalf("%s: nil git_worktree spec", e.ID)
				}
				for _, p := range s.Paths {
					check(gv.guard, gv.name, e.ID, "git_worktree.paths", p)
					checked++
				}
			case registry.PrimitiveCmd:
				s := e.Primitive.Cmd
				if s == nil {
					t.Fatalf("%s: nil cmd spec", e.ID)
				}
				if s.WorkingDir != "" {
					check(gv.guard, gv.name, e.ID, "cmd.working_dir", s.WorkingDir)
					checked++
				}
				if s.Probe != nil {
					if s.Probe.WorkingDir != "" {
						check(gv.guard, gv.name, e.ID, "cmd.probe.working_dir", s.Probe.WorkingDir)
						checked++
					}
					assertNoShell(t, e.ID, "probe", s.Probe.Command, s.Probe.Args)
				}
				if s.Run != nil {
					if s.Run.WorkingDir != "" {
						check(gv.guard, gv.name, e.ID, "cmd.run.working_dir", s.Run.WorkingDir)
						checked++
					}
					assertNoShell(t, e.ID, "run", s.Run.Command, s.Run.Args)
				}
				if s.Command != "" {
					assertNoShell(t, e.ID, "command", s.Command, s.Args)
				}
			case registry.PrimitiveAppBundle:
				s := e.Primitive.AppBundle
				if s == nil {
					t.Fatalf("%s: nil app_bundle spec", e.ID)
				}
				for _, p := range s.Caches {
					check(gv.guard, gv.name, e.ID, "app_bundle.caches", p)
					checked++
				}
				for _, p := range s.ScanPaths {
					if strings.TrimSpace(p) == "" {
						t.Errorf("%s: empty app_bundle.scan_paths entry", e.ID)
						continue
					}
					expanded, err := gv.guard.Expand(p)
					if err != nil {
						t.Errorf("%s guard: %s app_bundle.scan_paths %q: %v", gv.name, e.ID, p, err)
						continue
					}
					if !filepath.IsAbs(expanded) {
						t.Errorf("%s guard: %s app_bundle.scan_paths %q expanded to non-absolute %q", gv.name, e.ID, p, expanded)
					}
					checked++
				}
			case registry.PrimitiveHTTPRelease:
				s := e.Primitive.HTTPRelease
				if s == nil {
					t.Fatalf("%s: nil http_release spec", e.ID)
				}
				if s.InstallPath != "" {
					check(gv.guard, gv.name, e.ID, "http_release.install_path", s.InstallPath)
					checked++
				}
			default:
				t.Errorf("%s: unknown primitive type %q", e.ID, e.Primitive.Type)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no builtin targets were checked")
	}
}

func TestBuiltinUpgradeSemantics(t *testing.T) {
	entries, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	byID := indexEntries(entries)

	// Homebrew formulae.
	brewF := byID["brew-formulae"]
	requireCmd(t, brewF, "probe")
	if brewF.Primitive.Cmd.Probe.Command != "brew" ||
		!reflect.DeepEqual(brewF.Primitive.Cmd.Probe.Args, []string{"outdated", "--formula", "--json=v2"}) ||
		brewF.Primitive.Cmd.Probe.Parser != "json" ||
		brewF.Primitive.Cmd.Probe.JSONPath != "formulae" {
		t.Errorf("brew-formulae probe = %+v", brewF.Primitive.Cmd.Probe)
	}
	if brewF.Primitive.Cmd.Run.Command != "brew" ||
		!reflect.DeepEqual(brewF.Primitive.Cmd.Run.Args, []string{"upgrade", "--formula", "{{name}}"}) ||
		!brewF.Primitive.Cmd.Run.PerItem {
		t.Errorf("brew-formulae run = %+v", brewF.Primitive.Cmd.Run)
	}

	// Homebrew casks.
	brewC := byID["brew-casks"]
	requireCmd(t, brewC, "probe")
	if brewC.Primitive.Cmd.Probe.Command != "brew" ||
		!reflect.DeepEqual(brewC.Primitive.Cmd.Probe.Args, []string{"outdated", "--cask", "--json=v2"}) ||
		brewC.Primitive.Cmd.Probe.Parser != "json" {
		t.Errorf("brew-casks probe = %+v", brewC.Primitive.Cmd.Probe)
	}
	if brewC.Primitive.Cmd.Run.Command != "brew" ||
		!reflect.DeepEqual(brewC.Primitive.Cmd.Run.Args, []string{"upgrade", "--cask", "{{name}}"}) ||
		!brewC.Primitive.Cmd.Run.PerItem {
		t.Errorf("brew-casks run = %+v", brewC.Primitive.Cmd.Run)
	}

	// Mac App Store.
	mas := byID["mas-apps"]
	requireCmd(t, mas, "probe")
	if mas.Primitive.Cmd.Probe.Command != "mas" ||
		!reflect.DeepEqual(mas.Primitive.Cmd.Probe.Args, []string{"outdated"}) ||
		mas.Primitive.Cmd.Probe.Parser != "regex" || mas.Primitive.Cmd.Probe.Pattern == "" {
		t.Errorf("mas-apps probe = %+v", mas.Primitive.Cmd.Probe)
	}
	if mas.Primitive.Cmd.Run.Command != "mas" ||
		!reflect.DeepEqual(mas.Primitive.Cmd.Run.Args, []string{"upgrade"}) {
		t.Errorf("mas-apps run = %+v", mas.Primitive.Cmd.Run)
	}

	// Sparkle / MAS / cask app discovery.
	sparkle := byID["macos-sparkle-apps"]
	if sparkle.Primitive.Type != registry.PrimitiveAppBundle || sparkle.Primitive.AppBundle == nil {
		t.Fatalf("macos-sparkle-apps primitive = %+v", sparkle.Primitive)
	}
	ab := sparkle.Primitive.AppBundle
	if !reflect.DeepEqual(ab.ScanPaths, []string{"/Applications", "~/Applications"}) ||
		!ab.CheckSparkle || !ab.CheckMAS || !ab.CheckBrewCask {
		t.Errorf("macos-sparkle-apps app_bundle = %+v", ab)
	}

	// CLI toolchains: probe + controlled run, no shell.
	toolchains := []struct {
		id            string
		probeBinary   string
		runBinary     string
		allowNonZero  bool
		wantProbeArgs []string
	}{
		{"rustup-toolchain", "rustup", "rustup", true, []string{"check"}},
		{"bun-cli", "bun", "bun", false, []string{"--version"}},
		{"npm-global", "npm", "npm", true, []string{"outdated", "-g", "--json"}},
		{"pnpm-global", "pnpm", "pnpm", true, []string{"outdated", "-g", "--format", "json"}},
		{"uv-tools", "uv", "uv", false, nil},
		{"pipx-packages", "pipx", "pipx", false, nil},
		{"mise-tools", "mise", "mise", false, nil},
		{"gh-extensions", "gh", "gh", false, nil},
		{"claude-cli", "claude", "claude", false, nil},
		{"codex-cli", "codex", "npm", false, nil},
	}
	for _, tc := range toolchains {
		t.Run(tc.id, func(t *testing.T) {
			e := byID[tc.id]
			if e.Primitive.Type != registry.PrimitiveCmd || e.Primitive.Cmd == nil {
				t.Fatalf("primitive = %+v, want cmd", e.Primitive)
			}
			requireCmd(t, e, "probe")
			requireCmd(t, e, "run")
			if e.Primitive.Cmd.Probe.Command != tc.probeBinary {
				t.Errorf("probe command = %q, want %q", e.Primitive.Cmd.Probe.Command, tc.probeBinary)
			}
			if e.Primitive.Cmd.Run.Command != tc.runBinary {
				t.Errorf("run command = %q, want %q", e.Primitive.Cmd.Run.Command, tc.runBinary)
			}
			if !hasString(e.Detect.Binaries, tc.probeBinary) {
				t.Errorf("detect.binaries = %v, want %q", e.Detect.Binaries, tc.probeBinary)
			}
			if e.Primitive.Cmd.Probe.AllowNonZeroExit != tc.allowNonZero {
				t.Errorf("probe AllowNonZeroExit = %v, want %v", e.Primitive.Cmd.Probe.AllowNonZeroExit, tc.allowNonZero)
			}
			if tc.wantProbeArgs != nil && !reflect.DeepEqual(e.Primitive.Cmd.Probe.Args, tc.wantProbeArgs) {
				t.Errorf("probe args = %v, want %v", e.Primitive.Cmd.Probe.Args, tc.wantProbeArgs)
			}
			if e.Primitive.Cmd.Probe.Parser == "" {
				t.Error("probe parser is empty")
			}
		})
	}

	// rustup check reports available updates with a lowercase phrase and exits
	// 100 when updates exist, so the probe must accept non-zero exits.
	rustup := byID["rustup-toolchain"]
	if got := rustup.Primitive.Cmd.Probe.Pattern; got != `^(?P<name>\S+)\s+-\s+update available` {
		t.Errorf("rustup-toolchain probe pattern = %q", got)
	}

	// bun-cli probes the CLI version without requiring a package.json.
	bun := byID["bun-cli"]
	if bun.Primitive.Cmd.Probe.Parser != "semver" {
		t.Errorf("bun-cli probe parser = %q, want semver", bun.Primitive.Cmd.Probe.Parser)
	}
	if !reflect.DeepEqual(bun.Primitive.Cmd.Run.Args, []string{"upgrade"}) {
		t.Errorf("bun-cli run args = %v, want [upgrade]", bun.Primitive.Cmd.Run.Args)
	}
}

func TestBuiltinCleanupSemantics(t *testing.T) {
	entries, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	byID := indexEntries(entries)

	// System logs.
	logCases := []struct {
		id          string
		paths       []string
		minAge      int
		risk        registry.Risk
		requiresFDA bool
	}{
		{"macos-temp-items", []string{"~/Library/Caches/TemporaryItems"}, 0, registry.RiskSafe, false},
		{"macos-user-logs", []string{"~/Library/Logs"}, 7, registry.RiskSafe, false},
		{"macos-user-crash-reports", []string{"~/Library/Logs/DiagnosticReports"}, 7, registry.RiskSafe, false},
		{"macos-system-crash-reports", []string{"/Library/Logs/DiagnosticReports"}, 14, registry.RiskCaution, true},
	}
	for _, tc := range logCases {
		t.Run(tc.id, func(t *testing.T) {
			e := byID[tc.id]
			fs := requireFS(t, e)
			if !reflect.DeepEqual(fs.Paths, tc.paths) {
				t.Errorf("paths = %v, want %v", fs.Paths, tc.paths)
			}
			if fs.MinAgeDays != tc.minAge {
				t.Errorf("min_age_days = %d, want %d", fs.MinAgeDays, tc.minAge)
			}
			if fs.Action != "trash" {
				t.Errorf("action = %q, want trash", fs.Action)
			}
			if e.Risk != tc.risk {
				t.Errorf("risk = %q, want %q", e.Risk, tc.risk)
			}
			if e.RequiresFDA != tc.requiresFDA {
				t.Errorf("requires_fda = %v, want %v", e.RequiresFDA, tc.requiresFDA)
			}
			if !e.EnabledByDefault {
				t.Error("enabled_by_default = false, want true")
			}
		})
	}

	// Stale Git worktrees.
	wt := byID["stale-git-worktrees"]
	if wt.Primitive.Type != registry.PrimitiveGitWorktree || wt.Primitive.GitWorktree == nil {
		t.Fatalf("stale-git-worktrees primitive = %+v", wt.Primitive)
	}
	w := wt.Primitive.GitWorktree
	wantPaths := []string{"~/workspaces", "~/Projects", "~/Developer", "~/src", "~/code"}
	if !reflect.DeepEqual(w.Paths, wantPaths) {
		t.Errorf("git_worktree.paths = %v, want %v", w.Paths, wantPaths)
	}
	if w.Command != "remove-and-prune" || w.OlderThanDays != 14 || w.Force {
		t.Errorf("git_worktree spec = %+v", w)
	}
	if wt.Risk != registry.RiskCaution {
		t.Errorf("stale-git-worktrees risk = %q, want caution", wt.Risk)
	}

	// Cache and artifact entries.
	fsCases := []struct {
		id               string
		paths            []string
		patterns         []string
		risk             registry.Risk
		includeDirs      bool
		requiresFDA      bool
		enabledByDefault bool
	}{
		{"homebrew-cache", []string{"~/Library/Caches/Homebrew"}, nil, registry.RiskSafe, false, false, true},
		{"go-build-cache", []string{"~/Library/Caches/go-build"}, nil, registry.RiskSafe, false, false, true},
		{"go-mod-cache", []string{"~/go/pkg/mod/cache"}, nil, registry.RiskSafe, false, false, true},
		{"bun-cache", []string{"~/.bun/install/cache"}, nil, registry.RiskSafe, false, false, true},
		{"npm-cache", []string{"~/.npm/_cacache"}, nil, registry.RiskSafe, false, false, true},
		{"pnpm-store-cache", []string{"~/Library/pnpm/store"}, nil, registry.RiskCaution, false, false, true},
		{"yarn-cache", []string{"~/Library/Caches/Yarn"}, nil, registry.RiskSafe, false, false, true},
		{"cargo-cache", []string{"~/.cargo/registry/cache", "~/.cargo/git/checkouts"}, nil, registry.RiskSafe, false, false, true},
		{"pip-cache", []string{"~/Library/Caches/pip"}, nil, registry.RiskSafe, false, false, true},
		{"uv-cache", []string{"~/Library/Caches/uv", "~/.cache/uv"}, nil, registry.RiskSafe, false, false, true},
		{"cocoapods-cache", []string{"~/Library/Caches/CocoaPods"}, nil, registry.RiskSafe, false, false, true},
		{"gradle-cache", []string{"~/.gradle/caches"}, nil, registry.RiskCaution, false, false, true},
		{"xcode-derived-data", []string{"~/Library/Developer/Xcode/DerivedData"}, nil, registry.RiskSafe, true, false, true},
		{"orbstack-cache", []string{"~/Library/Caches/dev.kdrag0n.MacVirt", "~/Library/Caches/OrbStack"}, nil, registry.RiskSafe, false, false, true},
		{"coresimulator-caches", []string{"~/Library/Developer/CoreSimulator/Caches"}, nil, registry.RiskSafe, false, false, true},
		{"ios-mobilesync-backups", []string{"~/Library/Application Support/MobileSync/Backup"}, nil, registry.RiskDestructive, true, true, false},
		{"xcode-ios-device-support", []string{"~/Library/Developer/Xcode/iOS DeviceSupport"}, nil, registry.RiskCaution, true, false, true},
		{"xcode-archives", []string{"~/Library/Developer/Xcode/Archives"}, nil, registry.RiskDestructive, true, false, false},
		{"ios-ipsw-firmware", []string{"~/Library/iTunes/iPhone Software Updates", "~/Library/iTunes/iPad Software Updates"}, []string{"*.ipsw"}, registry.RiskCaution, false, false, true},
		{"rust-incremental-cache", []string{"~/workspaces/*/target/*/incremental", "~/Projects/*/target/*/incremental", "~/Developer/*/target/*/incremental"}, nil, registry.RiskCaution, true, false, false},
	}
	for _, tc := range fsCases {
		t.Run(tc.id, func(t *testing.T) {
			e := byID[tc.id]
			fs := requireFS(t, e)
			if !reflect.DeepEqual(fs.Paths, tc.paths) {
				t.Errorf("paths = %v, want %v", fs.Paths, tc.paths)
			}
			if tc.patterns != nil && !reflect.DeepEqual(fs.Patterns, tc.patterns) {
				t.Errorf("patterns = %v, want %v", fs.Patterns, tc.patterns)
			}
			if fs.Action != "trash" {
				t.Errorf("action = %q, want trash", fs.Action)
			}
			if fs.IncludeDirs != tc.includeDirs {
				t.Errorf("include_dirs = %v, want %v", fs.IncludeDirs, tc.includeDirs)
			}
			if e.Risk != tc.risk {
				t.Errorf("risk = %q, want %q", e.Risk, tc.risk)
			}
			if e.RequiresFDA != tc.requiresFDA {
				t.Errorf("requires_fda = %v, want %v", e.RequiresFDA, tc.requiresFDA)
			}
			if e.EnabledByDefault != tc.enabledByDefault {
				t.Errorf("enabled_by_default = %v, want %v", e.EnabledByDefault, tc.enabledByDefault)
			}
		})
	}

	// Container and simulator command entries.
	cmdCases := []struct {
		id          string
		risk        registry.Risk
		probeCmd    string
		probeArgs   []string
		probeParser string
		runCmd      string
		runArgs     []string
	}{
		{"docker-build-cache", registry.RiskCaution, "docker", []string{"system", "df", "--format", "{{json .}}"}, "json", "docker", []string{"builder", "prune", "-f"}},
		{"docker-dangling-images", registry.RiskSafe, "docker", []string{"images", "-f", "dangling=true", "--format", "{{json .}}"}, "json", "docker", []string{"image", "prune", "-f"}},
		{"docker-stopped-containers", registry.RiskCaution, "docker", []string{"system", "df", "--format", "{{json .}}"}, "json", "docker", []string{"container", "prune", "-f"}},
		{"docker-unused-images", registry.RiskCaution, "docker", []string{"system", "df", "--format", "{{json .}}"}, "json", "docker", []string{"image", "prune", "-a", "-f"}},
		{"docker-unused-volumes", registry.RiskDestructive, "docker", []string{"system", "df", "--format", "{{json .}}"}, "json", "docker", []string{"volume", "prune", "-a", "-f"}},
		{"podman-prune", registry.RiskCaution, "podman", []string{"system", "df", "--format", "json"}, "json", "podman", []string{"system", "prune", "-f"}},
		{"coresimulator-unavailable", registry.RiskSafe, "xcrun", []string{"simctl", "list", "devices", "unavailable", "-j"}, "json", "xcrun", []string{"simctl", "delete", "unavailable"}},
	}
	for _, tc := range cmdCases {
		t.Run(tc.id, func(t *testing.T) {
			e := byID[tc.id]
			if e.Primitive.Type != registry.PrimitiveCmd || e.Primitive.Cmd == nil {
				t.Fatalf("primitive = %+v, want cmd", e.Primitive)
			}
			requireCmd(t, e, "probe")
			requireCmd(t, e, "run")
			if e.Primitive.Cmd.Probe.Command != tc.probeCmd ||
				!reflect.DeepEqual(e.Primitive.Cmd.Probe.Args, tc.probeArgs) ||
				e.Primitive.Cmd.Probe.Parser != tc.probeParser {
				t.Errorf("probe = %+v", e.Primitive.Cmd.Probe)
			}
			if e.Primitive.Cmd.Run.Command != tc.runCmd ||
				!reflect.DeepEqual(e.Primitive.Cmd.Run.Args, tc.runArgs) {
				t.Errorf("run = %+v", e.Primitive.Cmd.Run)
			}
			if e.Risk != tc.risk {
				t.Errorf("risk = %q, want %q", e.Risk, tc.risk)
			}
		})
	}
}

func TestResolveMergesConfigYAMLAndTOML(t *testing.T) {
	builtins, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}

	t.Run("yaml", func(t *testing.T) {
		const doc = `
version: 1
overrides:
  brew-formulae:
    enabled: false
    risk: destructive
  homebrew-cache:
    name: Renamed Homebrew Cache
    tags: [brew, custom]
entries:
  - id: custom-fs-entry
    name: Custom FS Entry
    description: User-defined cleanup entry
    kind: cleanup
    category: custom
    risk: caution
    enabled_by_default: true
    platforms: [darwin]
    tags: [custom]
    primitive:
      type: fs
      fs:
        paths: [~/Library/Caches/com.example.custom]
        exclude: ["keep"]
        min_size_bytes: 2048
        include_dirs: true
        action: trash
`
		cfg, err := config.ParseYAML([]byte(doc))
		if err != nil {
			t.Fatalf("config.ParseYAML: %v", err)
		}
		resolved, err := embedded.Resolve(cfg.Overrides, cfg.Entries)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if len(resolved) != len(builtins)+1 {
			t.Fatalf("len(resolved) = %d, want %d", len(resolved), len(builtins)+1)
		}
		if !sort.SliceIsSorted(resolved, func(i, j int) bool { return resolved[i].ID < resolved[j].ID }) {
			t.Error("resolved entries are not sorted by ID")
		}
		byID := indexEntries(resolved)
		bf := byID["brew-formulae"]
		if bf.Source != registry.SourceBuiltin {
			t.Errorf("brew-formulae Source = %q, want builtin", bf.Source)
		}
		if bf.EnabledByDefault {
			t.Error("brew-formulae override enabled=false not applied")
		}
		if bf.Risk != registry.RiskDestructive {
			t.Errorf("brew-formulae risk = %q, want destructive", bf.Risk)
		}
		hc := byID["homebrew-cache"]
		if hc.Name != "Renamed Homebrew Cache" || !reflect.DeepEqual(hc.Tags, []string{"brew", "custom"}) {
			t.Errorf("homebrew-cache override not applied: name=%q tags=%v", hc.Name, hc.Tags)
		}
		custom := byID["custom-fs-entry"]
		if custom.Source != registry.SourceCustom {
			t.Errorf("custom Source = %q, want custom", custom.Source)
		}
		fs := requireFS(t, custom)
		if !reflect.DeepEqual(fs.Exclude, []string{"keep"}) || fs.MinSizeBytes != 2048 || !fs.IncludeDirs {
			t.Errorf("custom fs fields not decoded: %+v", fs)
		}
	})

	t.Run("toml", func(t *testing.T) {
		const doc = `
version = 1

[overrides.npm-cache]
enabled = false
risk = "caution"

[overrides.macos-sparkle-apps]
tags = ["apps", "priority"]

[[entries]]
id = "custom-toml-entry"
name = "Custom TOML Entry"
description = "User-defined upgrade entry"
kind = "upgrade"
category = "custom"
risk = "caution"
enabled_by_default = true
platforms = ["darwin"]
tags = ["custom"]

[entries.primitive]
type = "cmd"

[entries.primitive.cmd.probe]
command = "mytool"
args = ["outdated"]
parser = "json"
allow_non_zero_exit = true

[entries.primitive.cmd.run]
command = "mytool"
args = ["upgrade", "{{name}}"]
per_item = true
`
		cfg, err := config.ParseTOML([]byte(doc))
		if err != nil {
			t.Fatalf("config.ParseTOML: %v", err)
		}
		resolved, err := embedded.Resolve(cfg.Overrides, cfg.Entries)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if len(resolved) != len(builtins)+1 {
			t.Fatalf("len(resolved) = %d, want %d", len(resolved), len(builtins)+1)
		}
		byID := indexEntries(resolved)
		nc := byID["npm-cache"]
		if nc.EnabledByDefault || nc.Risk != registry.RiskCaution {
			t.Errorf("npm-cache override not applied: enabled=%v risk=%q", nc.EnabledByDefault, nc.Risk)
		}
		ms := byID["macos-sparkle-apps"]
		if !reflect.DeepEqual(ms.Tags, []string{"apps", "priority"}) {
			t.Errorf("macos-sparkle-apps tags = %v", ms.Tags)
		}
		custom := byID["custom-toml-entry"]
		if custom.Source != registry.SourceCustom {
			t.Errorf("custom Source = %q, want custom", custom.Source)
		}
		if custom.Primitive.Type != registry.PrimitiveCmd || custom.Primitive.Cmd == nil ||
			custom.Primitive.Cmd.Probe == nil || custom.Primitive.Cmd.Run == nil {
			t.Fatalf("custom cmd probe/run not decoded: %+v", custom.Primitive)
		}
		if custom.Primitive.Cmd.Probe.Command != "mytool" ||
			custom.Primitive.Cmd.Probe.Parser != "json" ||
			!custom.Primitive.Cmd.Probe.AllowNonZeroExit {
			t.Errorf("custom probe = %+v", custom.Primitive.Cmd.Probe)
		}
		if custom.Primitive.Cmd.Run.Command != "mytool" ||
			!reflect.DeepEqual(custom.Primitive.Cmd.Run.Args, []string{"upgrade", "{{name}}"}) ||
			!custom.Primitive.Cmd.Run.PerItem {
			t.Errorf("custom run = %+v", custom.Primitive.Cmd.Run)
		}
	})

	t.Run("risk downgrade blocked", func(t *testing.T) {
		for _, tc := range []struct {
			id   string
			risk registry.Risk
		}{
			{"ios-mobilesync-backups", registry.RiskSafe},
			{"ios-mobilesync-backups", registry.RiskCaution},
			{"xcode-archives", registry.RiskSafe},
			{"xcode-archives", registry.RiskCaution},
		} {
			r := tc.risk
			_, err := embedded.Resolve(map[string]registry.Override{tc.id: {Risk: &r}}, nil)
			if !errors.Is(err, registry.ErrRiskDowngrade) {
				t.Errorf("downgrade %s -> %s = %v, want ErrRiskDowngrade", tc.id, tc.risk, err)
			}
		}
		cautionToSafe := registry.RiskSafe
		_, err := embedded.Resolve(map[string]registry.Override{"gradle-cache": {Risk: &cautionToSafe}}, nil)
		if !errors.Is(err, registry.ErrRiskDowngrade) {
			t.Errorf("downgrade gradle-cache caution -> safe = %v, want ErrRiskDowngrade", err)
		}

		// Raising risk and equal risk remain allowed.
		raised := registry.RiskDestructive
		if _, err := embedded.Resolve(map[string]registry.Override{"homebrew-cache": {Risk: &raised}}, nil); err != nil {
			t.Errorf("raising homebrew-cache risk rejected: %v", err)
		}
		same := registry.RiskDestructive
		if _, err := embedded.Resolve(map[string]registry.Override{"xcode-archives": {Risk: &same}}, nil); err != nil {
			t.Errorf("keeping xcode-archives risk rejected: %v", err)
		}
	})

	t.Run("unknown override and custom collision", func(t *testing.T) {
		enabled := false
		_, err := embedded.Resolve(map[string]registry.Override{"does-not-exist": {Enabled: &enabled}}, nil)
		if !errors.Is(err, registry.ErrUnknownOverride) {
			t.Errorf("unknown override = %v, want ErrUnknownOverride", err)
		}

		const doc = `
version: 1
entries:
  - id: homebrew-cache
    name: Colliding Custom Entry
    kind: cleanup
    category: custom
    risk: safe
    primitive:
      type: fs
      fs:
        paths: [~/Library/Caches/com.example.custom]
`
		cfg, err := config.ParseYAML([]byte(doc))
		if err != nil {
			t.Fatalf("config.ParseYAML: %v", err)
		}
		if _, err := embedded.Resolve(nil, cfg.Entries); !errors.Is(err, registry.ErrDuplicateID) {
			t.Errorf("custom collision = %v, want ErrDuplicateID", err)
		}
	})

	t.Run("resolve without overrides", func(t *testing.T) {
		resolved, err := embedded.Resolve(nil, nil)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if len(resolved) != len(builtins) {
			t.Fatalf("len(resolved) = %d, want %d", len(resolved), len(builtins))
		}
		for i, e := range resolved {
			if e.Source != registry.SourceBuiltin {
				t.Errorf("resolved[%d] Source = %q, want builtin", i, e.Source)
			}
		}
	})
}

func indexEntries(entries []registry.Entry) map[string]registry.Entry {
	out := make(map[string]registry.Entry, len(entries))
	for _, e := range entries {
		out[e.ID] = e
	}
	return out
}

func hasString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func requireFS(t *testing.T, e registry.Entry) *registry.FSSpec {
	t.Helper()
	if e.Primitive.Type != registry.PrimitiveFS || e.Primitive.FS == nil {
		t.Fatalf("%s primitive = %+v, want fs", e.ID, e.Primitive)
	}
	return e.Primitive.FS
}

func requireCmd(t *testing.T, e registry.Entry, part string) {
	t.Helper()
	if e.Primitive.Type != registry.PrimitiveCmd || e.Primitive.Cmd == nil {
		t.Fatalf("%s primitive = %+v, want cmd", e.ID, e.Primitive)
	}
	switch part {
	case "probe":
		if e.Primitive.Cmd.Probe == nil {
			t.Fatalf("%s has no cmd.probe", e.ID)
		}
		if strings.TrimSpace(e.Primitive.Cmd.Probe.Command) == "" {
			t.Fatalf("%s has empty cmd.probe.command", e.ID)
		}
	case "run":
		if e.Primitive.Cmd.Run == nil {
			t.Fatalf("%s has no cmd.run", e.ID)
		}
		if strings.TrimSpace(e.Primitive.Cmd.Run.Command) == "" {
			t.Fatalf("%s has empty cmd.run.command", e.ID)
		}
	}
}

func assertNoShell(t *testing.T, entryID, field, command string, args []string) {
	t.Helper()
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	switch base {
	case "sh", "bash", "zsh", "fish":
		t.Errorf("%s %s command %q invokes a shell", entryID, field, command)
	}
	for _, arg := range args {
		if arg == "-c" {
			t.Errorf("%s %s args %v contain shell -c flag", entryID, field, args)
		}
	}
}

func TestRustIncrementalCacheTargetsOnlyIncrementalDirs(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspaces", "demo")
	incremental := filepath.Join(workspace, "target", "debug", "incremental")
	deps := filepath.Join(workspace, "target", "debug", "deps")
	artifact := filepath.Join(workspace, "target", "debug", "demo")
	files := []string{
		filepath.Join(incremental, "cache.bin"),
		filepath.Join(deps, "lib.rlib"),
		artifact,
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(f), err)
		}
		if err := os.WriteFile(f, []byte("0123456789"), 0o600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}

	eng, err := engine.New(engine.Options{
		HomeDir:  home,
		TrashDir: filepath.Join(home, ".Trash"),
		OS:       "darwin",
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	report, err := eng.Scan(context.Background(), engine.ScanRequest{
		EntryIDs:        []string{"rust-incremental-cache"},
		IncludeDisabled: true,
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(report.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(report.Entries))
	}
	es := report.Entries[0]
	if es.Status != "scanned" || es.Result == nil {
		t.Fatalf("entry scan = %+v, want scanned", es)
	}
	if len(es.Result.Items) != 1 || es.Result.Items[0].Target != incremental {
		t.Fatalf("items = %+v, want only %s", es.Result.Items, incremental)
	}
	for _, item := range es.Result.Items {
		if strings.Contains(item.Target, string(filepath.Separator)+"deps"+string(filepath.Separator)) ||
			item.Target == filepath.Join(workspace, "target") {
			t.Errorf("item %q would touch deps/ or target/ root", item.Target)
		}
	}
	for _, keep := range []string{deps, artifact} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("scan mutated or missed %s: %v", keep, err)
		}
	}
}
