package registry

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/safety"
)

func validEntry(id string) Entry {
	return Entry{
		ID:               id,
		Name:             "Example Entry",
		Description:      "Example description",
		Kind:             KindCleanup,
		Category:         "caches",
		Risk:             RiskSafe,
		EnabledByDefault: true,
		Platforms:        []string{"darwin"},
		Tags:             []string{"example"},
		Detect: DetectSpec{
			Binaries: []string{"example"},
			Paths:    []string{"~/Library/Caches/com.example.app"},
		},
		Primitive: PrimitiveSpec{
			Type: PrimitiveFS,
			FS: &FSSpec{
				Paths:  []string{"~/Library/Caches/com.example.app"},
				Action: "trash",
			},
		},
	}
}

func TestParseYAMLValid(t *testing.T) {
	data := []byte(`
version: 1
entries:
  - id: brew-cache
    name: Homebrew Cache
    description: Remove old Homebrew downloads
    kind: cleanup
    category: package-managers
    risk: safe
    enabled_by_default: true
    platforms: [darwin]
    tags: [brew, cache]
    requires_fda: false
    notes: Safe to clean
    detect:
      binaries: [brew]
      paths: [~/Library/Caches/Homebrew]
    primitive:
      type: fs
      fs:
        paths: [~/Library/Caches/Homebrew]
        patterns: ["*.bottle.*"]
        action: trash
        max_depth: 2
        min_age_days: 7
  - id: git-worktrees
    name: Git Worktrees
    kind: cleanup
    category: dev-tools
    risk: caution
    enabled_by_default: false
    primitive:
      type: git.worktree
      git_worktree:
        paths: ["~/Code"]
        command: prune
        older_than_days: 30
  - id: brew-upgrade
    name: Homebrew Upgrade
    kind: upgrade
    category: package-managers
    risk: caution
    primitive:
      type: cmd
      cmd:
        command: brew
        args: [upgrade]
        working_dir: /tmp
        timeout_seconds: 3600
  - id: xcode-caches
    name: Xcode Caches
    kind: cleanup
    category: dev-tools
    risk: caution
    requires_fda: true
    primitive:
      type: app.bundle
      app_bundle:
        bundle_ids: [com.apple.dt.Xcode]
        caches: [~/Library/Developer/Xcode/DerivedData]
        max_age_days: 14
  - id: tool-release
    name: Tool Release
    kind: upgrade
    category: dev-tools
    risk: caution
    primitive:
      type: http.release
      http_release:
        url: https://example.com/releases/latest
        asset_pattern: "tool-*.tar.gz"
        checksum_url: https://example.com/releases/latest/SHA256SUMS
        install_path: "~/bin/tool"
        version_command: "tool --version"
`)
	reg, err := ParseYAML(data)
	if err != nil {
		t.Fatalf("ParseYAML: %v", err)
	}
	if reg.Version != 1 {
		t.Errorf("Version = %d, want 1", reg.Version)
	}
	if len(reg.Entries) != 5 {
		t.Fatalf("len(Entries) = %d, want 5", len(reg.Entries))
	}
	fs := reg.Entries[0].Primitive.FS
	if fs == nil || len(fs.Paths) != 1 || fs.Action != "trash" || fs.MaxDepth != 2 || fs.MinAgeDays != 7 {
		t.Errorf("unexpected fs spec: %+v", fs)
	}
	if reg.Entries[0].Detect.Binaries[0] != "brew" || reg.Entries[0].RequiresFDA {
		t.Errorf("unexpected detect/RequiresFDA: %+v", reg.Entries[0])
	}
	if reg.Entries[3].Primitive.AppBundle == nil || !reg.Entries[3].RequiresFDA {
		t.Errorf("unexpected app bundle entry: %+v", reg.Entries[3])
	}
	if reg.Entries[4].Primitive.HTTPRelease == nil || reg.Entries[4].Primitive.HTTPRelease.URL == "" {
		t.Errorf("unexpected http release entry: %+v", reg.Entries[4])
	}
}

func TestParseYAMLStrictUnknownFields(t *testing.T) {
	cases := map[string]struct {
		doc            string
		wantUnknownFld bool
	}{
		"top-level": {doc: `version: 1
entries: []
bogus: true
`, wantUnknownFld: true},
		"entry field": {doc: `version: 1
entries:
  - id: a
    name: A
    kind: cleanup
    category: c
    risk: safe
    unexpected: 1
    primitive:
      type: cmd
      cmd:
        command: echo
`, wantUnknownFld: true},
		"detect field": {doc: `version: 1
entries:
  - id: a
    name: A
    kind: cleanup
    category: c
    risk: safe
    detect:
      binary: [echo]
    primitive:
      type: cmd
      cmd:
        command: echo
`, wantUnknownFld: true},
		"primitive field": {doc: `version: 1
entries:
  - id: a
    name: A
    kind: cleanup
    category: c
    risk: safe
    primitive:
      type: cmd
      cmd:
        command: echo
        shell: true
`, wantUnknownFld: true},
		"multiple documents": {doc: `version: 1
entries: []
---
version: 1
entries: []
`, wantUnknownFld: false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseYAML([]byte(tc.doc))
			if !errors.Is(err, ErrInvalidRegistry) {
				t.Errorf("ParseYAML = %v, want ErrInvalidRegistry", err)
			}
			if errors.Is(err, ErrUnknownField) != tc.wantUnknownFld {
				t.Errorf("errors.Is(err, ErrUnknownField) = %v, want %v (err=%v)", errors.Is(err, ErrUnknownField), tc.wantUnknownFld, err)
			}
		})
	}
}

func TestValidateEntryErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Entry)
		want   error
	}{
		{"empty id", func(e *Entry) { e.ID = "" }, ErrInvalidID},
		{"uppercase id", func(e *Entry) { e.ID = "Bad-ID" }, ErrInvalidID},
		{"underscore id", func(e *Entry) { e.ID = "bad_id" }, ErrInvalidID},
		{"double dash id", func(e *Entry) { e.ID = "bad--id" }, ErrInvalidID},
		{"leading dash id", func(e *Entry) { e.ID = "-bad" }, ErrInvalidID},
		{"empty name", func(e *Entry) { e.Name = " " }, ErrInvalidEntry},
		{"empty category", func(e *Entry) { e.Category = "" }, ErrInvalidEntry},
		{"invalid kind", func(e *Entry) { e.Kind = "delete" }, ErrInvalidKind},
		{"invalid risk", func(e *Entry) { e.Risk = "extreme" }, ErrInvalidRisk},
		{"invalid platform", func(e *Entry) { e.Platforms = []string{"windows"} }, ErrInvalidEntry},
		{"unknown primitive type", func(e *Entry) { e.Primitive.Type = "magic" }, ErrInvalidPrimitive},
		{"missing matching spec", func(e *Entry) { e.Primitive.FS = nil }, ErrInvalidPrimitive},
		{"mismatched spec", func(e *Entry) {
			e.Primitive.Type = PrimitiveCmd
			e.Primitive.Cmd = &CmdSpec{Command: "echo"}
			e.Primitive.FS = &FSSpec{Paths: []string{"~/x"}}
		}, ErrInvalidPrimitive},
		{"fs without paths", func(e *Entry) { e.Primitive.FS.Paths = nil }, ErrInvalidPrimitive},
		{"fs invalid action", func(e *Entry) { e.Primitive.FS.Action = "shred" }, ErrInvalidPrimitive},
		{"fs negative depth", func(e *Entry) { e.Primitive.FS.MaxDepth = -1 }, ErrInvalidPrimitive},
		{"fs negative age", func(e *Entry) { e.Primitive.FS.MinAgeDays = -1 }, ErrInvalidPrimitive},
		{"fs unsafe root", func(e *Entry) { e.Primitive.FS.Paths = []string{"/"} }, ErrUnsafeTarget},
		{"fs unsafe home", func(e *Entry) { e.Primitive.FS.Paths = []string{"~"} }, ErrUnsafeTarget},
		{"fs unsafe env home", func(e *Entry) { e.Primitive.FS.Paths = []string{"$HOME"} }, ErrUnsafeTarget},
		{"fs unsafe system", func(e *Entry) { e.Primitive.FS.Paths = []string{"/System/Library"} }, ErrUnsafeTarget},
		{"fs unsafe documents", func(e *Entry) { e.Primitive.FS.Paths = []string{"~/Documents"} }, ErrUnsafeTarget},
		{"fs unsafe dotdot escape", func(e *Entry) { e.Primitive.FS.Paths = []string{"~/Library/Caches/../../Documents/x"} }, ErrUnsafeTarget},
		{"fs relative path", func(e *Entry) { e.Primitive.FS.Paths = []string{"Library/Caches/foo"} }, ErrUnsafeTarget},
		{"fs empty path", func(e *Entry) { e.Primitive.FS.Paths = []string{""} }, ErrUnsafeTarget},
		{"detect unsafe root", func(e *Entry) { e.Detect.Paths = []string{"/"} }, ErrUnsafeTarget},
		{"detect empty binary", func(e *Entry) { e.Detect.Binaries = []string{""} }, ErrInvalidEntry},
		{"cmd empty command", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{}}
		}, ErrInvalidPrimitive},
		{"cmd unsafe workdir", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Command: "echo", WorkingDir: "/"}}
		}, ErrUnsafeTarget},
		{"git worktree no paths", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{Command: "prune"}}
		}, ErrInvalidPrimitive},
		{"git worktree no command", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{Paths: []string{"~/Code"}}}
		}, ErrInvalidPrimitive},
		{"git worktree unsafe path", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{Paths: []string{"~/Documents"}, Command: "prune"}}
		}, ErrUnsafeTarget},
		{"app bundle no ids", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{}}
		}, ErrInvalidPrimitive},
		{"app bundle bad id", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{BundleIDs: []string{"bad id!"}}}
		}, ErrInvalidPrimitive},
		{"app bundle unsafe cache", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{BundleIDs: []string{"com.example.app"}, Caches: []string{"/"}}}
		}, ErrUnsafeTarget},
		{"http release no url", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{}}
		}, ErrInvalidPrimitive},
		{"http release bad scheme", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "ftp://example.com/x"}}
		}, ErrInvalidPrimitive},
		{"http release no host", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "https:///path"}}
		}, ErrInvalidPrimitive},
		{"http release unsafe install path", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "https://example.com/x", InstallPath: "/usr/local/bin/tool"}}
		}, ErrUnsafeTarget},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := validEntry("example-entry")
			tc.mutate(&e)
			if err := ValidateEntry(e); !errors.Is(err, tc.want) {
				t.Errorf("ValidateEntry = %v, want %v", err, tc.want)
			}
		})
	}

	if err := ValidateEntry(validEntry("example-entry")); err != nil {
		t.Errorf("valid entry rejected: %v", err)
	}
}

func TestRegistryValidate(t *testing.T) {
	reg := &Registry{Version: 1, Entries: []Entry{validEntry("a"), validEntry("b")}}
	if err := reg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	dup := &Registry{Version: 1, Entries: []Entry{validEntry("a"), validEntry("a")}}
	if err := dup.Validate(); !errors.Is(err, ErrDuplicateID) {
		t.Errorf("duplicate IDs: %v, want ErrDuplicateID", err)
	}
	badVersion := &Registry{Version: 99}
	if err := badVersion.Validate(); !errors.Is(err, ErrInvalidRegistry) {
		t.Errorf("bad version: %v, want ErrInvalidRegistry", err)
	}
	var nilReg *Registry
	if err := nilReg.Validate(); !errors.Is(err, ErrInvalidRegistry) {
		t.Errorf("nil registry: %v, want ErrInvalidRegistry", err)
	}
}

func TestResolveOverridesAndCustom(t *testing.T) {
	a := validEntry("a-builtin")
	b := validEntry("b-builtin")
	b.Risk = RiskDestructive
	b.EnabledByDefault = true

	disabled := false
	raised := RiskCaution
	newName := "Renamed"
	newDesc := "New description"
	newCat := "custom-cat"
	newNotes := "note"

	custom := validEntry("c-custom")
	custom.Kind = KindUpgrade

	resolved, err := Resolve([]Entry{b, a}, map[string]Override{
		"a-builtin": {
			Enabled:     &disabled,
			Risk:        &raised,
			Name:        &newName,
			Description: &newDesc,
			Category:    &newCat,
			Tags:        []string{"one", "two"},
			Notes:       &newNotes,
		},
	}, []Entry{custom})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(resolved) != 3 {
		t.Fatalf("len(resolved) = %d, want 3", len(resolved))
	}
	wantIDs := []string{"a-builtin", "b-builtin", "c-custom"}
	for i, want := range wantIDs {
		if resolved[i].ID != want {
			t.Errorf("resolved[%d].ID = %q, want %q", i, resolved[i].ID, want)
		}
	}
	if resolved[0].Source != SourceBuiltin {
		t.Errorf("a-builtin Source = %q, want builtin", resolved[0].Source)
	}
	if resolved[0].EnabledByDefault {
		t.Error("a-builtin override enable=false not applied")
	}
	if resolved[0].Risk != RiskCaution {
		t.Errorf("a-builtin Risk = %q, want caution", resolved[0].Risk)
	}
	if resolved[0].Name != newName || resolved[0].Description != newDesc || resolved[0].Category != newCat || resolved[0].Notes != newNotes {
		t.Errorf("a-builtin override fields not applied: %+v", resolved[0])
	}
	if !reflect.DeepEqual(resolved[0].Tags, []string{"one", "two"}) {
		t.Errorf("a-builtin Tags = %v", resolved[0].Tags)
	}
	if resolved[2].Source != SourceCustom {
		t.Errorf("c-custom Source = %q, want custom", resolved[2].Source)
	}
	if resolved[1].Risk != RiskDestructive {
		t.Errorf("b-builtin Risk = %q, want destructive", resolved[1].Risk)
	}

	// Inputs must not be mutated.
	if a.EnabledByDefault != true || a.Risk != RiskSafe || a.Name != "Example Entry" {
		t.Errorf("builtin input mutated: %+v", a)
	}
	if b.Source != "" {
		t.Errorf("builtin input Source mutated: %q", b.Source)
	}
	if resolved[0].Primitive.FS == nil || resolved[0].Primitive.FS == a.Primitive.FS {
		t.Error("resolved entry shares primitive spec pointer with builtin")
	}
}

func TestResolveDeterministicOrdering(t *testing.T) {
	entries := []Entry{validEntry("z"), validEntry("a"), validEntry("m")}
	first, err := Resolve(entries, nil, []Entry{validEntry("b"), validEntry("y")})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	reversed := []Entry{validEntry("m"), validEntry("z"), validEntry("a")}
	second, err := Resolve(reversed, nil, []Entry{validEntry("y"), validEntry("b")})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := ids(first); strings.Join(got, ",") != "a,b,m,y,z" {
		t.Errorf("first order = %v", got)
	}
	if !reflect.DeepEqual(ids(first), ids(second)) {
		t.Errorf("orders differ: %v vs %v", ids(first), ids(second))
	}
}

func TestResolveRiskGuardrails(t *testing.T) {
	builtins := []Entry{validEntry("safe-entry"), validEntry("destructive-entry")}
	builtins[1].Risk = RiskDestructive

	// Raising risk is allowed.
	raise := RiskCaution
	if _, err := Resolve(builtins, map[string]Override{"safe-entry": {Risk: &raise}}, nil); err != nil {
		t.Errorf("raising safe -> caution rejected: %v", err)
	}
	toDestructive := RiskDestructive
	if _, err := Resolve(builtins, map[string]Override{"safe-entry": {Risk: &toDestructive}}, nil); err != nil {
		t.Errorf("raising safe -> destructive rejected: %v", err)
	}
	// Keeping risk is allowed.
	same := RiskDestructive
	if _, err := Resolve(builtins, map[string]Override{"destructive-entry": {Risk: &same}}, nil); err != nil {
		t.Errorf("same risk rejected: %v", err)
	}

	// Downgrading risk is rejected.
	for _, tc := range []struct {
		id   string
		risk Risk
	}{
		{"destructive-entry", RiskSafe},
		{"destructive-entry", RiskCaution},
	} {
		r := tc.risk
		if _, err := Resolve(builtins, map[string]Override{tc.id: {Risk: &r}}, nil); !errors.Is(err, ErrRiskDowngrade) {
			t.Errorf("downgrade %s -> %s = %v, want ErrRiskDowngrade", tc.id, tc.risk, err)
		}
	}
	// Caution cannot be downgraded to safe.
	cautionBuiltins := []Entry{validEntry("caution-entry")}
	cautionBuiltins[0].Risk = RiskCaution
	safe := RiskSafe
	if _, err := Resolve(cautionBuiltins, map[string]Override{"caution-entry": {Risk: &safe}}, nil); !errors.Is(err, ErrRiskDowngrade) {
		t.Errorf("downgrade caution -> safe = %v, want ErrRiskDowngrade", err)
	}
}

func TestResolveErrors(t *testing.T) {
	builtins := []Entry{validEntry("a")}

	// Unknown override target.
	t.Run("unknown override", func(t *testing.T) {
		enabled := true
		_, err := Resolve(builtins, map[string]Override{"missing": {Enabled: &enabled}}, nil)
		if !errors.Is(err, ErrUnknownOverride) {
			t.Errorf("err = %v, want ErrUnknownOverride", err)
		}
	})

	// Invalid override key/value.
	t.Run("invalid override id", func(t *testing.T) {
		enabled := true
		_, err := Resolve(builtins, map[string]Override{"Bad_ID": {Enabled: &enabled}}, nil)
		if !errors.Is(err, ErrInvalidOverride) {
			t.Errorf("err = %v, want ErrInvalidOverride", err)
		}
	})
	t.Run("empty override name", func(t *testing.T) {
		empty := " "
		_, err := Resolve(builtins, map[string]Override{"a": {Name: &empty}}, nil)
		if !errors.Is(err, ErrInvalidOverride) {
			t.Errorf("err = %v, want ErrInvalidOverride", err)
		}
	})
	t.Run("invalid override risk", func(t *testing.T) {
		bad := Risk("wild")
		_, err := Resolve(builtins, map[string]Override{"a": {Risk: &bad}}, nil)
		if !errors.Is(err, ErrInvalidOverride) {
			t.Errorf("err = %v, want ErrInvalidOverride", err)
		}
	})

	// Custom entries colliding with built-ins or each other.
	t.Run("custom collides with builtin", func(t *testing.T) {
		_, err := Resolve(builtins, nil, []Entry{validEntry("a")})
		if !errors.Is(err, ErrDuplicateID) {
			t.Errorf("err = %v, want ErrDuplicateID", err)
		}
	})
	t.Run("duplicate custom", func(t *testing.T) {
		_, err := Resolve(builtins, nil, []Entry{validEntry("x"), validEntry("x")})
		if !errors.Is(err, ErrDuplicateID) {
			t.Errorf("err = %v, want ErrDuplicateID", err)
		}
	})
	t.Run("invalid custom", func(t *testing.T) {
		bad := validEntry("x")
		bad.Primitive.FS.Paths = []string{"/"}
		if _, err := Resolve(builtins, nil, []Entry{bad}); !errors.Is(err, ErrUnsafeTarget) {
			t.Errorf("err = %v, want ErrUnsafeTarget", err)
		}
	})
	t.Run("duplicate builtin", func(t *testing.T) {
		if _, err := Resolve([]Entry{validEntry("a"), validEntry("a")}, nil, nil); !errors.Is(err, ErrDuplicateID) {
			t.Errorf("err = %v, want ErrDuplicateID", err)
		}
	})
}

func TestRegistryResolveMethod(t *testing.T) {
	reg := &Registry{Version: 1, Entries: []Entry{validEntry("a")}}
	out, err := reg.Resolve(nil, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(out) != 1 || out[0].Source != SourceBuiltin {
		t.Errorf("unexpected resolved output: %+v", out)
	}
	var nilReg *Registry
	if _, err := nilReg.Resolve(nil, nil); !errors.Is(err, ErrInvalidRegistry) {
		t.Errorf("nil registry Resolve = %v, want ErrInvalidRegistry", err)
	}
}

func TestValidID(t *testing.T) {
	valid := []string{"a", "a-b", "brew-cache", "xcode-16-cache", "a1-b2"}
	for _, id := range valid {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false, want true", id)
		}
	}
	invalid := []string{"", "A", "a_b", "a--b", "-a", "a-", "a b", "a.b"}
	for _, id := range invalid {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true, want false", id)
		}
	}
}

func TestParseYAMLNewSchemaFields(t *testing.T) {
	data := []byte(`
version: 1
entries:
  - id: fs-extended
    name: FS Extended
    kind: cleanup
    category: caches
    risk: safe
    primitive:
      type: fs
      fs:
        paths: [~/Library/Caches/com.example.app]
        patterns: ["*.log"]
        exclude: ["keep-me", "*.lock"]
        action: trash
        max_depth: 3
        min_age_days: 5
        min_size_bytes: 1024
        include_dirs: true
  - id: worktree-extended
    name: Worktree Extended
    kind: cleanup
    category: dev-tools
    risk: caution
    primitive:
      type: git.worktree
      git_worktree:
        paths: [~/code]
        command: remove-and-prune
        older_than_days: 14
        force: true
        max_depth: 4
        include_merged: true
        include_prunable: false
        include_stale: true
  - id: cmd-structured
    name: Cmd Structured
    kind: upgrade
    category: toolchains
    risk: caution
    primitive:
      type: cmd
      cmd:
        command: tool
        args: [status]
        working_dir: ~/code
        timeout_seconds: 30
        probe:
          command: tool
          args: [outdated, --json]
          working_dir: ~/code
          timeout_seconds: 15
          parser: json
          pattern: '^(?P<name>\S+)$'
          json_path: $.items
          name_field: name
          current_field: current
          latest_field: latest
          size_field: size
          allow_non_zero_exit: true
        run:
          command: tool
          args: [upgrade, "{{name}}"]
          working_dir: ~/code
          timeout_seconds: 600
          per_item: true
  - id: app-extended
    name: App Extended
    kind: upgrade
    category: app-updates
    risk: caution
    primitive:
      type: app.bundle
      app_bundle:
        bundle_ids: [com.example.app]
        scan_paths: [/Applications, ~/Applications]
        caskroom_paths: [/opt/homebrew/Caskroom, /usr/local/Caskroom]
        caches: [~/Library/Caches/com.example.app]
        max_age_days: 7
        check_sparkle: true
        check_mas: true
        check_brew_cask: true
  - id: http-extended
    name: HTTP Extended
    kind: upgrade
    category: toolchains
    risk: safe
    primitive:
      type: http.release
      http_release:
        url: https://example.com/releases
        asset_pattern: "tool-*.tar.gz"
        checksum_url: https://example.com/releases/SHA256SUMS
        install_path: ~/bin/tool
        version_command: tool --version
        format: json
        json_version_field: version
        current_version_args: [--version, --json]
        current_version_regex: '^v?(\d+\.\d+\.\d+)$'
        timeout_seconds: 30
        cache_ttl_seconds: 3600
        headers:
          Accept: application/json
          X-DDUP: builtin
`)
	reg, err := ParseYAML(data)
	if err != nil {
		t.Fatalf("ParseYAML: %v", err)
	}
	if len(reg.Entries) != 5 {
		t.Fatalf("len(Entries) = %d, want 5", len(reg.Entries))
	}

	fs := reg.Entries[0].Primitive.FS
	if fs == nil {
		t.Fatal("fs spec is nil")
	}
	if !reflect.DeepEqual(fs.Exclude, []string{"keep-me", "*.lock"}) {
		t.Errorf("fs.Exclude = %v", fs.Exclude)
	}
	if fs.MinSizeBytes != 1024 || !fs.IncludeDirs {
		t.Errorf("fs MinSizeBytes=%d IncludeDirs=%v", fs.MinSizeBytes, fs.IncludeDirs)
	}

	wt := reg.Entries[1].Primitive.GitWorktree
	if wt == nil {
		t.Fatal("git_worktree spec is nil")
	}
	if wt.MaxDepth != 4 {
		t.Errorf("git_worktree.MaxDepth = %d, want 4", wt.MaxDepth)
	}
	if wt.IncludeMerged == nil || !*wt.IncludeMerged {
		t.Errorf("git_worktree.IncludeMerged = %v, want true", wt.IncludeMerged)
	}
	if wt.IncludePrunable == nil || *wt.IncludePrunable {
		t.Errorf("git_worktree.IncludePrunable = %v, want false", wt.IncludePrunable)
	}
	if wt.IncludeStale == nil || !*wt.IncludeStale {
		t.Errorf("git_worktree.IncludeStale = %v, want true", wt.IncludeStale)
	}

	cmd := reg.Entries[2].Primitive.Cmd
	if cmd == nil || cmd.Probe == nil || cmd.Run == nil {
		t.Fatalf("cmd probe/run not decoded: %+v", cmd)
	}
	if cmd.Command != "tool" || cmd.WorkingDir != "~/code" || cmd.TimeoutSeconds != 30 {
		t.Errorf("cmd top-level fields = %+v", cmd)
	}
	pr := cmd.Probe
	if pr.Command != "tool" || !reflect.DeepEqual(pr.Args, []string{"outdated", "--json"}) ||
		pr.WorkingDir != "~/code" || pr.TimeoutSeconds != 15 || pr.Parser != "json" ||
		pr.Pattern != `^(?P<name>\S+)$` || pr.JSONPath != "$.items" ||
		pr.NameField != "name" || pr.CurrentField != "current" || pr.LatestField != "latest" ||
		pr.SizeField != "size" || !pr.AllowNonZeroExit {
		t.Errorf("probe spec = %+v", pr)
	}
	ru := cmd.Run
	if ru.Command != "tool" || !reflect.DeepEqual(ru.Args, []string{"upgrade", "{{name}}"}) ||
		ru.WorkingDir != "~/code" || ru.TimeoutSeconds != 600 || !ru.PerItem {
		t.Errorf("run spec = %+v", ru)
	}

	ab := reg.Entries[3].Primitive.AppBundle
	if ab == nil {
		t.Fatal("app_bundle spec is nil")
	}
	if !reflect.DeepEqual(ab.ScanPaths, []string{"/Applications", "~/Applications"}) {
		t.Errorf("app_bundle.ScanPaths = %v", ab.ScanPaths)
	}
	if !reflect.DeepEqual(ab.CaskroomPaths, []string{"/opt/homebrew/Caskroom", "/usr/local/Caskroom"}) {
		t.Errorf("app_bundle.CaskroomPaths = %v", ab.CaskroomPaths)
	}
	if !ab.CheckSparkle || !ab.CheckMAS || !ab.CheckBrewCask {
		t.Errorf("app_bundle check flags = %+v", ab)
	}

	hr := reg.Entries[4].Primitive.HTTPRelease
	if hr == nil {
		t.Fatal("http_release spec is nil")
	}
	if hr.Format != "json" || hr.JSONVersionField != "version" ||
		!reflect.DeepEqual(hr.CurrentVersionArgs, []string{"--version", "--json"}) ||
		hr.CurrentVersionRegex != `^v?(\d+\.\d+\.\d+)$` ||
		hr.TimeoutSeconds != 30 || hr.CacheTTLSeconds != 3600 ||
		!reflect.DeepEqual(hr.Headers, map[string]string{"Accept": "application/json", "X-DDUP": "builtin"}) {
		t.Errorf("http_release spec = %+v", hr)
	}
}

func TestParseYAMLNewSchemaUnknownFields(t *testing.T) {
	cases := map[string]string{
		"probe":        "version: 1\nentries:\n  - id: a\n    name: A\n    kind: upgrade\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        probe:\n          command: tool\n          bogus: 1\n",
		"run":          "version: 1\nentries:\n  - id: a\n    name: A\n    kind: upgrade\n    category: c\n    risk: safe\n    primitive:\n      type: cmd\n      cmd:\n        run:\n          command: tool\n          shell: true\n",
		"fs":           "version: 1\nentries:\n  - id: a\n    name: A\n    kind: cleanup\n    category: c\n    risk: safe\n    primitive:\n      type: fs\n      fs:\n        paths: [~/Library/Caches/x]\n        glob: true\n",
		"app bundle":   "version: 1\nentries:\n  - id: a\n    name: A\n    kind: upgrade\n    category: c\n    risk: safe\n    primitive:\n      type: app.bundle\n      app_bundle:\n        scan_paths: [/Applications]\n        check_appcast: true\n",
		"http release": "version: 1\nentries:\n  - id: a\n    name: A\n    kind: upgrade\n    category: c\n    risk: safe\n    primitive:\n      type: http.release\n      http_release:\n        url: https://example.com/x\n        etag: true\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseYAML([]byte(doc)); !errors.Is(err, ErrUnknownField) {
				t.Errorf("ParseYAML = %v, want ErrUnknownField", err)
			}
		})
	}
}

func TestValidateExtendedFieldErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Entry)
		want   error
	}{
		{"fs negative min size", func(e *Entry) { e.Primitive.FS.MinSizeBytes = -1 }, ErrInvalidPrimitive},
		{"fs empty exclude", func(e *Entry) { e.Primitive.FS.Exclude = []string{"ok", " "} }, ErrInvalidPrimitive},
		{"git worktree invalid command", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{Paths: []string{"~/code"}, Command: "delete"}}
		}, ErrInvalidPrimitive},
		{"git worktree negative max depth", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{Paths: []string{"~/code"}, Command: "prune", MaxDepth: -1}}
		}, ErrInvalidPrimitive},
		{"cmd probe missing command", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Probe: &CmdProbeSpec{Parser: "json"}}}
		}, ErrInvalidPrimitive},
		{"cmd probe invalid parser", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Probe: &CmdProbeSpec{Command: "tool", Parser: "xml"}}}
		}, ErrInvalidPrimitive},
		{"cmd probe invalid pattern", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Probe: &CmdProbeSpec{Command: "tool", Parser: "regex", Pattern: "["}}}
		}, ErrInvalidPrimitive},
		{"cmd probe negative timeout", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Probe: &CmdProbeSpec{Command: "tool", TimeoutSeconds: -1}}}
		}, ErrInvalidPrimitive},
		{"cmd probe unsafe workdir", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Probe: &CmdProbeSpec{Command: "tool", WorkingDir: "/"}}}
		}, ErrUnsafeTarget},
		{"cmd run missing command", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Run: &CmdRunSpec{PerItem: true}}}
		}, ErrInvalidPrimitive},
		{"cmd run negative timeout", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Run: &CmdRunSpec{Command: "tool", TimeoutSeconds: -1}}}
		}, ErrInvalidPrimitive},
		{"cmd run unsafe workdir", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Run: &CmdRunSpec{Command: "tool", WorkingDir: "~/Documents"}}}
		}, ErrUnsafeTarget},
		{"cmd top-level sh -c", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Command: "sh", Args: []string{"-c", "rm -rf ~"}}}
		}, ErrInvalidPrimitive},
		{"cmd top-level absolute bash -c", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Command: "/bin/bash", Args: []string{"-c", "echo hi"}}}
		}, ErrInvalidPrimitive},
		{"cmd top-level zsh", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Command: "/usr/bin/zsh"}}
		}, ErrInvalidPrimitive},
		{"cmd probe fish -c", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Probe: &CmdProbeSpec{Command: "fish", Args: []string{"-c", "echo hi"}}}}
		}, ErrInvalidPrimitive},
		{"cmd run sh -c", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Run: &CmdRunSpec{Command: "/usr/local/bin/sh", Args: []string{"-c", "echo hi"}}}}
		}, ErrInvalidPrimitive},
		{"cmd run shell suffix with -c", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{Run: &CmdRunSpec{Command: "/opt/mysh", Args: []string{"-c", "echo hi"}}}}
		}, ErrInvalidPrimitive},
		{"app bundle relative scan path", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{ScanPaths: []string{"Applications"}}}
		}, ErrUnsafeTarget},
		{"app bundle empty scan path", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{ScanPaths: []string{""}}}
		}, ErrUnsafeTarget},
		{"app bundle scan path still validates caches", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{ScanPaths: []string{"/Applications"}, Caches: []string{"/"}}}
		}, ErrUnsafeTarget},
		{"http release invalid format", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "https://example.com/x", Format: "xml"}}
		}, ErrInvalidPrimitive},
		{"http release invalid current version regex", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "https://example.com/x", CurrentVersionRegex: "("}}
		}, ErrInvalidPrimitive},
		{"http release negative timeout", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "https://example.com/x", TimeoutSeconds: -1}}
		}, ErrInvalidPrimitive},
		{"http release negative cache ttl", func(e *Entry) {
			e.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{URL: "https://example.com/x", CacheTTLSeconds: -1}}
		}, ErrInvalidPrimitive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := validEntry("example-entry")
			tc.mutate(&e)
			if err := ValidateEntry(e); !errors.Is(err, tc.want) {
				t.Errorf("ValidateEntry = %v, want %v", err, tc.want)
			}
		})
	}

	valid := []struct {
		name string
		prim PrimitiveSpec
	}{
		{"fs extended", PrimitiveSpec{Type: PrimitiveFS, FS: &FSSpec{
			Paths: []string{"~/Library/Caches/com.example.app"}, Exclude: []string{"keep"},
			Action: "trash", MinSizeBytes: 10, IncludeDirs: true,
		}}},
		{"git worktree extended", PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{
			Paths: []string{"~/code"}, Command: "remove-and-prune", MaxDepth: 2,
			IncludeMerged: boolPtr(true), IncludePrunable: boolPtr(false), IncludeStale: boolPtr(true),
		}}},
		{"cmd probe only", PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{
			Probe: &CmdProbeSpec{Command: "tool", Parser: "semver", TimeoutSeconds: 5},
		}}},
		{"cmd run only", PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{
			Run: &CmdRunSpec{Command: "tool", Args: []string{"update"}, PerItem: true},
		}}},
		{"cmd probe and run", PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{
			Probe: &CmdProbeSpec{Command: "brew", Args: []string{"outdated"}, Parser: "json", AllowNonZeroExit: true},
			Run:   &CmdRunSpec{Command: "brew", Args: []string{"upgrade", "{{name}}"}, PerItem: true},
		}}},
		{"app bundle scan paths only", PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{
			ScanPaths: []string{"/Applications", "~/Applications"}, CheckSparkle: true, CheckMAS: true, CheckBrewCask: true,
		}}},
		{"http release extended", PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{
			URL: "https://example.com/releases", Format: "github", JSONVersionField: "tag_name",
			CurrentVersionArgs: []string{"--version"}, CurrentVersionRegex: `^v?(\d+\.\d+\.\d+)$`,
			TimeoutSeconds: 30, CacheTTLSeconds: 60, Headers: map[string]string{"Accept": "application/json"},
		}}},
	}
	for _, tc := range valid {
		t.Run("valid "+tc.name, func(t *testing.T) {
			e := validEntry("example-entry")
			e.Primitive = tc.prim
			if err := ValidateEntry(e); err != nil {
				t.Errorf("ValidateEntry = %v, want nil", err)
			}
		})
	}
}

func TestToSafetyRisk(t *testing.T) {
	cases := map[Risk]safety.Risk{
		RiskSafe:        safety.RiskSafe,
		RiskCaution:     safety.RiskCaution,
		RiskDestructive: safety.RiskDestructive,
	}
	for in, want := range cases {
		got, err := in.ToSafetyRisk()
		if err != nil {
			t.Errorf("%q.ToSafetyRisk() error = %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("%q.ToSafetyRisk() = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []Risk{"", "extreme"} {
		if _, err := bad.ToSafetyRisk(); !errors.Is(err, safety.ErrInvalidRisk) {
			t.Errorf("%q.ToSafetyRisk() = %v, want safety.ErrInvalidRisk", bad, err)
		}
	}
}

func TestResolveDeepCopiesExtendedSpecs(t *testing.T) {
	fsEntry := validEntry("fs-entry")
	fsEntry.Primitive.FS = &FSSpec{
		Paths:        []string{"~/Library/Caches/com.example.app"},
		Patterns:     []string{"*.tmp"},
		Exclude:      []string{"keep"},
		Action:       "trash",
		MaxDepth:     2,
		MinAgeDays:   1,
		MinSizeBytes: 10,
		IncludeDirs:  true,
	}
	wtEntry := validEntry("wt-entry")
	wtEntry.Primitive = PrimitiveSpec{Type: PrimitiveGitWorktree, GitWorktree: &GitWorktreeSpec{
		Paths:           []string{"~/code"},
		Command:         "remove-and-prune",
		OlderThanDays:   1,
		Force:           true,
		MaxDepth:        3,
		IncludeMerged:   boolPtr(true),
		IncludePrunable: boolPtr(false),
		IncludeStale:    boolPtr(true),
	}}
	cmdEntry := validEntry("cmd-entry")
	cmdEntry.Primitive = PrimitiveSpec{Type: PrimitiveCmd, Cmd: &CmdSpec{
		Command:        "tool",
		Args:           []string{"--version"},
		WorkingDir:     "~/code",
		TimeoutSeconds: 30,
		Probe: &CmdProbeSpec{
			Command:          "tool",
			Args:             []string{"outdated"},
			WorkingDir:       "~/code",
			TimeoutSeconds:   10,
			Parser:           "json",
			JSONPath:         "$.items",
			NameField:        "name",
			CurrentField:     "current",
			LatestField:      "latest",
			SizeField:        "size",
			AllowNonZeroExit: true,
		},
		Run: &CmdRunSpec{
			Command:        "tool",
			Args:           []string{"upgrade", "{{name}}"},
			WorkingDir:     "~/code",
			TimeoutSeconds: 60,
			PerItem:        true,
		},
	}}
	bundleEntry := validEntry("bundle-entry")
	bundleEntry.Primitive = PrimitiveSpec{Type: PrimitiveAppBundle, AppBundle: &AppBundleSpec{
		BundleIDs:     []string{"com.example.app"},
		ScanPaths:     []string{"/Applications", "~/Applications"},
		CaskroomPaths: []string{"/opt/homebrew/Caskroom"},
		Caches:        []string{"~/Library/Caches/com.example.app"},
		MaxAgeDays:    7,
		CheckSparkle:  true,
		CheckMAS:      true,
		CheckBrewCask: true,
	}}
	httpEntry := validEntry("http-entry")
	httpEntry.Primitive = PrimitiveSpec{Type: PrimitiveHTTPRelease, HTTPRelease: &HTTPReleaseSpec{
		URL:                 "https://example.com/releases",
		AssetPattern:        "tool-*.tar.gz",
		ChecksumURL:         "https://example.com/releases/SHA256SUMS",
		InstallPath:         "~/bin/tool",
		VersionCommand:      "tool --version",
		Format:              "json",
		JSONVersionField:    "version",
		CurrentVersionArgs:  []string{"--version"},
		CurrentVersionRegex: `^v?(\d+\.\d+\.\d+)$`,
		TimeoutSeconds:      30,
		CacheTTLSeconds:     300,
		Headers:             map[string]string{"Accept": "application/json"},
	}}

	builtins := []Entry{fsEntry, wtEntry, cmdEntry, bundleEntry, httpEntry}
	resolved, err := Resolve(builtins, nil, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	byID := make(map[string]*Entry, len(resolved))
	for i := range resolved {
		byID[resolved[i].ID] = &resolved[i]
	}

	// FS slices must not alias.
	rf := byID["fs-entry"]
	if rf.Primitive.FS == fsEntry.Primitive.FS {
		t.Fatal("resolved fs spec aliases builtin")
	}
	rf.Primitive.FS.Paths[0] = "mutated"
	rf.Primitive.FS.Patterns[0] = "mutated"
	rf.Primitive.FS.Exclude[0] = "mutated"
	if fsEntry.Primitive.FS.Paths[0] != "~/Library/Caches/com.example.app" ||
		fsEntry.Primitive.FS.Patterns[0] != "*.tmp" || fsEntry.Primitive.FS.Exclude[0] != "keep" {
		t.Errorf("fs slices shared with builtin: %+v", fsEntry.Primitive.FS)
	}

	// Worktree paths and optional bool pointers must not alias.
	rw := byID["wt-entry"]
	if rw.Primitive.GitWorktree == wtEntry.Primitive.GitWorktree {
		t.Fatal("resolved git_worktree spec aliases builtin")
	}
	rw.Primitive.GitWorktree.Paths[0] = "mutated"
	if rw.Primitive.GitWorktree.IncludeMerged == wtEntry.Primitive.GitWorktree.IncludeMerged ||
		rw.Primitive.GitWorktree.IncludePrunable == wtEntry.Primitive.GitWorktree.IncludePrunable ||
		rw.Primitive.GitWorktree.IncludeStale == wtEntry.Primitive.GitWorktree.IncludeStale {
		t.Error("git_worktree optional bool pointers alias builtin")
	}
	*rw.Primitive.GitWorktree.IncludeMerged = false
	if wtEntry.Primitive.GitWorktree.Paths[0] != "~/code" || !*wtEntry.Primitive.GitWorktree.IncludeMerged {
		t.Errorf("git_worktree shared with builtin: %+v", wtEntry.Primitive.GitWorktree)
	}

	// Cmd top-level args plus probe/run specs and their args must not alias.
	rc := byID["cmd-entry"]
	if rc.Primitive.Cmd == cmdEntry.Primitive.Cmd {
		t.Fatal("resolved cmd spec aliases builtin")
	}
	if rc.Primitive.Cmd.Probe == cmdEntry.Primitive.Cmd.Probe ||
		rc.Primitive.Cmd.Run == cmdEntry.Primitive.Cmd.Run {
		t.Fatal("resolved cmd probe/run spec aliases builtin")
	}
	rc.Primitive.Cmd.Args[0] = "mutated"
	rc.Primitive.Cmd.Probe.Args[0] = "mutated"
	rc.Primitive.Cmd.Probe.Command = "mutated"
	rc.Primitive.Cmd.Run.Args[0] = "mutated"
	rc.Primitive.Cmd.Run.PerItem = false
	if cmdEntry.Primitive.Cmd.Args[0] != "--version" ||
		cmdEntry.Primitive.Cmd.Probe.Args[0] != "outdated" ||
		cmdEntry.Primitive.Cmd.Probe.Command != "tool" ||
		cmdEntry.Primitive.Cmd.Run.Args[0] != "upgrade" ||
		!cmdEntry.Primitive.Cmd.Run.PerItem {
		t.Errorf("cmd specs shared with builtin: %+v", cmdEntry.Primitive.Cmd)
	}

	// App bundle slices must not alias.
	rb := byID["bundle-entry"]
	rb.Primitive.AppBundle.BundleIDs[0] = "mutated"
	rb.Primitive.AppBundle.ScanPaths[0] = "mutated"
	rb.Primitive.AppBundle.CaskroomPaths[0] = "mutated"
	rb.Primitive.AppBundle.Caches[0] = "mutated"
	if bundleEntry.Primitive.AppBundle.BundleIDs[0] != "com.example.app" ||
		bundleEntry.Primitive.AppBundle.ScanPaths[0] != "/Applications" ||
		bundleEntry.Primitive.AppBundle.CaskroomPaths[0] != "/opt/homebrew/Caskroom" ||
		bundleEntry.Primitive.AppBundle.Caches[0] != "~/Library/Caches/com.example.app" {
		t.Errorf("app_bundle slices shared with builtin: %+v", bundleEntry.Primitive.AppBundle)
	}

	// HTTP release args slices and header maps must not alias.
	rh := byID["http-entry"]
	if rh.Primitive.HTTPRelease == httpEntry.Primitive.HTTPRelease {
		t.Fatal("resolved http_release spec aliases builtin")
	}
	rh.Primitive.HTTPRelease.CurrentVersionArgs[0] = "mutated"
	rh.Primitive.HTTPRelease.Headers["Accept"] = "text/plain"
	rh.Primitive.HTTPRelease.Headers["X-New"] = "1"
	if httpEntry.Primitive.HTTPRelease.CurrentVersionArgs[0] != "--version" {
		t.Errorf("http_release args slice shared with builtin: %+v", httpEntry.Primitive.HTTPRelease.CurrentVersionArgs)
	}
	if !reflect.DeepEqual(httpEntry.Primitive.HTTPRelease.Headers, map[string]string{"Accept": "application/json"}) {
		t.Errorf("http_release headers map shared with builtin: %+v", httpEntry.Primitive.HTTPRelease.Headers)
	}
}

func TestAppBundleCaskroomPathsValidation(t *testing.T) {
	doc := func(caskroom string) []byte {
		return []byte("version: 1\nentries:\n  - id: apps\n    name: Apps\n    kind: upgrade\n    category: app-updates\n    risk: safe\n    primitive:\n      type: app.bundle\n      app_bundle:\n        scan_paths: [/Applications]\n        caskroom_paths: [\"" + caskroom + "\"]\n")
	}
	if _, err := ParseYAML(doc("/opt/homebrew/Caskroom")); err != nil {
		t.Fatalf("ParseYAML with caskroom_paths: %v", err)
	}
	for name, value := range map[string]string{
		"relative": "Caskroom",
		"empty":    "",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseYAML(doc(value))
			if !errors.Is(err, ErrUnsafeTarget) {
				t.Fatalf("ParseYAML(%q) = %v, want ErrUnsafeTarget", value, err)
			}
		})
	}
	unknown := []byte("version: 1\nentries:\n  - id: apps\n    name: Apps\n    kind: upgrade\n    category: app-updates\n    risk: safe\n    primitive:\n      type: app.bundle\n      app_bundle:\n        scan_paths: [/Applications]\n        cask_paths: [/opt/homebrew/Caskroom]\n")
	if _, err := ParseYAML(unknown); !errors.Is(err, ErrUnknownField) {
		t.Fatalf("ParseYAML with unknown field = %v, want ErrUnknownField", err)
	}
}

func ids(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}
