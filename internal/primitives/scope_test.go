package primitives

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/safety"
)

// caseInsensitiveFS reports whether the directory at path can also be reached
// through a differently cased spelling of its own name.
func caseInsensitiveFS(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	alt := filepath.Join(filepath.Dir(path), swapCase(filepath.Base(path)))
	altInfo, err := os.Stat(alt)
	return err == nil && os.SameFile(info, altInfo)
}

func swapCase(s string) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = c - 'a' + 'A'
		case c >= 'A' && c <= 'Z':
			b[i] = c - 'A' + 'a'
		}
	}
	return string(b)
}

func TestScopeContainmentUsesSameInodeForCaseDifferences(t *testing.T) {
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
	differentlyCased := filepath.Join(data, "workspaces", "wt")
	if caseInsensitiveFS(workspaces) {
		// The differently cased spelling is literally the same directory inode.
		if !scope.contains(differentlyCased) {
			t.Fatalf("same directory spelled %q was rejected inside root %q", differentlyCased, root)
		}
	} else {
		// Distinct directories on a case-sensitive filesystem must not match.
		if err := os.Mkdir(filepath.Join(data, "workspaces"), 0o755); err != nil {
			t.Fatalf("Mkdir sibling: %v", err)
		}
		if scope.contains(differentlyCased) {
			t.Fatalf("distinct sibling %q was accepted inside root %q", differentlyCased, root)
		}
	}

	// Non-existent paths have no inode to compare: a case-folded prefix is
	// rejected rather than trusted.
	missingRoot := filepath.Join(home, "missing", "Workspaces")
	if _, err := os.Stat(missingRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture %q unexpectedly exists: %v", missingRoot, err)
	}
	missingAssessment, err := guard.Assess(missingRoot)
	if err != nil {
		t.Fatalf("Assess missing root: %v", err)
	}
	synthetic := pathScope{
		guard:       guard,
		roots:       []scopeRoot{{resolved: missingAssessment.Resolved, lexical: missingRoot}},
		descendants: true,
	}
	if !synthetic.contains(filepath.Join(home, "missing", "Workspaces", "wt")) {
		t.Fatal("exact path under missing root was rejected")
	}
	if synthetic.contains(filepath.Join(home, "missing", "workspaces", "wt")) {
		t.Fatal("differently cased path under missing root was accepted")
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
}

func TestFSDifferentlyCasedSpellingOfSameDirectory(t *testing.T) {
	ctx := context.Background()
	set, home, _ := newTestSet(t)
	dir := filepath.Join(home, "data", "Workspaces")
	writeTestFile(t, filepath.Join(dir, "sub", "a.txt"), "a")

	entry := fsEntry("ws", "Workspaces", &registry.FSSpec{
		Paths:    []string{"~/data/Workspaces"},
		Patterns: []string{"*.txt"},
		Action:   "trash",
	})
	scan, err := set.fs.Scan(ctx, entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 || scan.Items[0].Target != filepath.Join(dir, "sub", "a.txt") {
		t.Fatalf("scan items = %+v, want the file below Workspaces", scan.Items)
	}

	// The scanned items execute cleanly under the descriptor's own spelling.
	dry, err := set.fs.Execute(ctx, entry, scan.Items, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute scan items: %v", err)
	}
	if dry.Results[0].Status != StatusDryRun {
		t.Fatalf("scanned item = %+v, want dry_run", dry.Results[0])
	}

	alt := filepath.Join(home, "data", "workspaces", "sub", "a.txt")
	res, err := set.fs.Execute(ctx, entry, []Item{{ID: alt, Target: alt}}, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute alternate spelling: %v", err)
	}
	if caseInsensitiveFS(dir) {
		if res.Results[0].Status != StatusDryRun {
			t.Fatalf("differently cased spelling of the same directory = %+v diagnostics=%+v, want dry_run", res.Results[0], res.Diagnostics)
		}
		return
	}
	// Case-sensitive filesystem: the alternate spelling is a different path
	// and must be rejected.
	if res.Results[0].Status != StatusBlocked {
		t.Fatalf("differently cased path on case-sensitive fs = %+v, want blocked", res.Results[0])
	}

	// Two real distinct sibling directories: only the configured one is in scope.
	sibling := filepath.Join(home, "data", "workspaces", "sub")
	writeTestFile(t, filepath.Join(sibling, "b.txt"), "b")
	res, err = set.fs.Execute(ctx, entry, []Item{{ID: filepath.Join(sibling, "b.txt"), Target: filepath.Join(sibling, "b.txt")}}, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute sibling: %v", err)
	}
	if res.Results[0].Status != StatusBlocked {
		t.Fatalf("distinct sibling directory = %+v, want blocked", res.Results[0])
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
