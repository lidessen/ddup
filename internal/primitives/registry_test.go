package primitives

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/registry/embedded"
)

func TestNewSetWiringAndDefaults(t *testing.T) {
	home := t.TempDir()
	set, err := NewSet(Dependencies{HomeDir: home})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	if set.deps.Guard == nil || set.deps.Now == nil || set.deps.HTTPClient == nil || set.deps.ExecRunner == nil {
		t.Errorf("defaults not populated: %+v", set.deps)
	}
	if want := filepath.Join(home, ".Trash"); set.deps.TrashDir != want {
		t.Errorf("TrashDir = %q, want %q", set.deps.TrashDir, want)
	}
	if set.deps.Guard.HomeDir() != filepath.Clean(home) {
		t.Errorf("Guard home = %q, want %q", set.deps.Guard.HomeDir(), filepath.Clean(home))
	}

	types := []registry.PrimitiveType{
		registry.PrimitiveFS,
		registry.PrimitiveGitWorktree,
		registry.PrimitiveCmd,
		registry.PrimitiveAppBundle,
		registry.PrimitiveHTTPRelease,
	}
	for _, pt := range types {
		p, err := set.Get(pt)
		if err != nil {
			t.Errorf("Get(%q): %v", pt, err)
			continue
		}
		if p.Type() != pt {
			t.Errorf("Get(%q).Type() = %q", pt, p.Type())
		}
	}
	if _, err := set.Get(registry.PrimitiveType("bogus")); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("Get(bogus) err = %v, want ErrInvalidSpec", err)
	}
}

func TestEmbeddedDescriptorsDispatchAndExactPlaceholders(t *testing.T) {
	entries, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	set, err := NewSet(Dependencies{HomeDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	exactPlaceholder := regexp.MustCompile(`^\{\{[A-Za-z0-9_]+\}\}$`)
	for _, e := range entries {
		p, err := set.Get(e.Primitive.Type)
		if err != nil {
			t.Errorf("entry %q primitive %q: %v", e.ID, e.Primitive.Type, err)
			continue
		}
		if p.Type() != e.Primitive.Type {
			t.Errorf("entry %q resolved to primitive %q", e.ID, p.Type())
		}
		if e.Primitive.Type != registry.PrimitiveCmd || e.Primitive.Cmd == nil || e.Primitive.Cmd.Run == nil {
			continue
		}
		run := e.Primitive.Cmd.Run
		usesPlaceholder := false
		for _, arg := range run.Args {
			if strings.Contains(arg, "{{") || strings.Contains(arg, "}}") {
				usesPlaceholder = true
				if !exactPlaceholder.MatchString(arg) {
					t.Errorf("entry %q run arg %q must be an exact {{var}} placeholder", e.ID, arg)
				}
			}
		}
		if usesPlaceholder && !run.PerItem {
			t.Errorf("entry %q run args use placeholders without per_item", e.ID)
		}
	}
}
