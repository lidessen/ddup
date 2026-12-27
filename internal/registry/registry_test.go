package registry

import (
	"errors"
	"reflect"
	"strings"
	"testing"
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

func ids(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}
