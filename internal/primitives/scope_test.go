package primitives

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lidessen/ddup/internal/safety"
)

func TestScopeContainmentIsCaseExact(t *testing.T) {
	home := t.TempDir()
	guard, err := safety.NewPathGuard(safety.Options{HomeDir: home})
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	data := filepath.Join(home, "data")
	workspaces := filepath.Join(data, "Workspaces")
	if err := os.MkdirAll(workspaces, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	assessment, err := guard.Assess(workspaces)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	root := assessment.Resolved

	scope := pathScope{
		guard:       guard,
		roots:       []scopeRoot{{resolved: root, lexical: workspaces}},
		descendants: true,
	}
	if !scope.contains(filepath.Join(workspaces, "wt")) {
		t.Fatalf("in-scope target %q was rejected", filepath.Join(workspaces, "wt"))
	}
	if scope.contains(filepath.Join(data, "workspaces", "wt")) {
		t.Fatalf("differently cased sibling %q was accepted inside root %q", filepath.Join(data, "workspaces", "wt"), root)
	}

	// Glob roots are allow-list matches too and must not fold case.
	globScope := pathScope{
		guard: guard,
		roots: []scopeRoot{{resolved: filepath.Join(root, "*.log"), lexical: filepath.Join(workspaces, "*.log"), glob: true}},
	}
	if !globScope.contains(filepath.Join(workspaces, "a.log")) {
		t.Fatalf("in-scope glob match %q was rejected", filepath.Join(workspaces, "a.log"))
	}
	if globScope.contains(filepath.Join(data, "workspaces", "a.log")) {
		t.Fatalf("differently cased sibling glob match %q was accepted", filepath.Join(data, "workspaces", "a.log"))
	}

	// Synthetic canonical paths independent of the filesystem: /data/Workspaces
	// authorizes /data/Workspaces/wt but never /data/workspaces/wt.
	synthetic := pathScope{
		guard:       guard,
		roots:       []scopeRoot{{resolved: "/data/Workspaces", lexical: "/data/Workspaces"}},
		descendants: true,
	}
	if !synthetic.contains("/data/Workspaces/wt") {
		t.Fatal("/data/Workspaces/wt was rejected for root /data/Workspaces")
	}
	if synthetic.contains("/data/workspaces/wt") {
		t.Fatal("/data/workspaces/wt was accepted for root /data/Workspaces")
	}
}

func TestProtectedDescendantStillMatchesCaseInsensitively(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "cache")
	keep := filepath.Join(parent, "keep")
	writeTestFile(t, filepath.Join(keep, "secret.txt"), "secret")
	guard, err := safety.NewPathGuard(safety.Options{HomeDir: home, ExtraProtectedPaths: []string{filepath.Join(parent, "KEEP")}})
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	root, protected := protectedDescendant(guard, parent)
	if !protected {
		t.Fatalf("protected descendant of %q was not detected", parent)
	}
	if root == "" {
		t.Fatal("protected root is empty")
	}
}
