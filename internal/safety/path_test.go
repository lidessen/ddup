package safety

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newTestGuard(t *testing.T, extra ...string) (*PathGuard, string) {
	t.Helper()
	home := t.TempDir()
	// Resolve the temp dir so assertions can compare against stable paths
	// (on macOS t.TempDir() may live under a symlinked parent such as
	// /tmp -> /private/tmp or /var -> /private/var). The guard itself is
	// configured with the raw temp dir so lexical expansion is exercised.
	resolvedHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatalf("EvalSymlinks(home): %v", err)
	}
	g, err := NewPathGuard(Options{HomeDir: home, ExtraProtectedPaths: extra})
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	return g, resolvedHome
}

func TestPathGuardProtectedRoots(t *testing.T) {
	g, home := newTestGuard(t)

	blocked := []struct {
		path   string
		reason string
	}{
		{"/", "exact"},
		{"/Users", "exact"},
		{"/Library", "exact"},
		{"/Applications", "exact"},
		{"/var", "exact"},
		{"/private/var", "exact"},
		{home, "exact"},
		{filepath.Join(home, "Library"), "exact"},
		{filepath.Join(home, "Library", "Caches"), "exact"},
		{filepath.Join(home, "Library", "Application Support"), "exact"},
		{"~", "exact"},
		{"$HOME", "exact"},
		{"/System", "subtree"},
		{"/System/Library/CoreServices", "subtree"},
		{"/usr", "subtree"},
		{"/usr/local/bin/tool", "subtree"},
		{"/bin", "subtree"},
		{"/bin/zsh", "subtree"},
		{"/sbin", "subtree"},
		{"/etc", "subtree"},
		{"/etc/hosts", "subtree"},
		{"/private/etc", "subtree"},
		{"/private/etc/hosts", "subtree"},
		{"/Library/Keychains", "subtree"},
		{"/Library/Keychains/System.keychain", "subtree"},
		{filepath.Join(home, ".ssh"), "subtree"},
		{filepath.Join(home, ".ssh", "id_ed25519"), "subtree"},
		{filepath.Join(home, ".gnupg", "pubring.kbx"), "subtree"},
		{filepath.Join(home, ".aws", "credentials"), "subtree"},
		{filepath.Join(home, "Library", "Keychains", "login.keychain-db"), "subtree"},
		{filepath.Join(home, "Desktop"), "subtree"},
		{filepath.Join(home, "Desktop", "note.txt"), "subtree"},
		{filepath.Join(home, "Documents"), "subtree"},
		{filepath.Join(home, "Documents", "a.txt"), "subtree"},
		{filepath.Join(home, "Downloads"), "subtree"},
		{filepath.Join(home, "Downloads", "file.dmg"), "subtree"},
		{filepath.Join(home, "Pictures"), "subtree"},
		{filepath.Join(home, "Movies"), "subtree"},
		{filepath.Join(home, "Music"), "subtree"},
	}
	for _, tc := range blocked {
		a, err := g.Assess(tc.path)
		if err != nil {
			t.Errorf("Assess(%q) unexpected error: %v", tc.path, err)
			continue
		}
		if a.Allowed {
			t.Errorf("Assess(%q) allowed, want blocked (%s)", tc.path, tc.reason)
			continue
		}
		if a.Reason != tc.reason {
			t.Errorf("Assess(%q).Reason = %q, want %q", tc.path, a.Reason, tc.reason)
		}
		if err := g.Check(tc.path); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want ErrProtectedPath", tc.path, err)
		}
	}

	allowed := []string{
		filepath.Join(home, "Library", "Caches", "com.example.app"),
		filepath.Join(home, "Library", "Caches", "com.example.app", "nested", "file.db"),
		filepath.Join(home, "Library", "Application Support", "com.example.app"),
		"~/Library/Caches/com.example.app",
		"$HOME/Library/Caches/com.example.app",
		filepath.Join(home, "Code", "project"),
		filepath.Join(home, "Library", "Logs"),
		"/tmp/ddup-safety-test",
		"/private/tmp/ddup-safety-test",
	}
	for _, p := range allowed {
		a, err := g.Assess(p)
		if err != nil {
			t.Errorf("Assess(%q) unexpected error: %v", p, err)
			continue
		}
		if !a.Allowed {
			t.Errorf("Assess(%q) blocked by %s %q, want allowed", p, a.Reason, a.Matched)
		}
		if err := g.Check(p); err != nil {
			t.Errorf("Check(%q) = %v, want nil", p, err)
		}
	}
}

func TestPathGuardInvalidInputs(t *testing.T) {
	g, _ := newTestGuard(t)

	if _, err := g.Assess(""); !errors.Is(err, ErrEmptyPath) {
		t.Errorf("Assess(empty) = %v, want ErrEmptyPath", err)
	}
	if _, err := g.Assess("   "); !errors.Is(err, ErrEmptyPath) {
		t.Errorf("Assess(blank) = %v, want ErrEmptyPath", err)
	}
	for _, rel := range []string{"relative/path", "./foo", "../foo"} {
		if err := g.Check(rel); !errors.Is(err, ErrRelativePath) {
			t.Errorf("Check(%q) = %v, want ErrRelativePath", rel, err)
		}
	}
	if err := g.Check("~/Library/Caches/bad\x00name"); !errors.Is(err, ErrRelativePath) {
		t.Errorf("Check(NUL) = %v, want invalid path error", err)
	}
}

func TestPathGuardExpand(t *testing.T) {
	g, resolvedHome := newTestGuard(t)

	// Expand is lexical: it uses the guard's configured home without resolving
	// symlinks in it (e.g. a temp dir under /tmp -> /private/tmp or
	// /var -> /private/var).
	home := g.HomeDir()
	cases := map[string]string{
		"~":                              home,
		"~/Library/Caches":               filepath.Join(home, "Library", "Caches"),
		"$HOME/foo":                      filepath.Join(home, "foo"),
		"${HOME}/bar":                    filepath.Join(home, "bar"),
		"/tmp/a/../b":                    "/tmp/b",
		filepath.Join(home, "x") + "/..": home,
	}
	for in, want := range cases {
		got, err := g.Expand(in)
		if err != nil {
			t.Errorf("Expand(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := g.Expand("relative"); !errors.Is(err, ErrRelativePath) {
		t.Errorf("Expand(relative) = %v, want ErrRelativePath", err)
	}

	// Assessment resolves symlinks separately from lexical expansion.
	a, err := g.Assess("~")
	if err != nil {
		t.Fatalf("Assess(~) error: %v", err)
	}
	if a.Expanded != home {
		t.Errorf("Assess(~).Expanded = %q, want %q", a.Expanded, home)
	}
	if a.Resolved != resolvedHome {
		t.Errorf("Assess(~).Resolved = %q, want %q", a.Resolved, resolvedHome)
	}

	t.Run("symlinked home", func(t *testing.T) {
		base := t.TempDir()
		realHome := filepath.Join(base, "real-home")
		linkHome := filepath.Join(base, "link-home")
		mustMkdirAll(t, realHome)
		mustSymlink(t, realHome, linkHome)

		resolvedRealHome, err := filepath.EvalSymlinks(realHome)
		if err != nil {
			t.Fatalf("EvalSymlinks(realHome): %v", err)
		}
		symlinked, err := NewPathGuard(Options{HomeDir: linkHome})
		if err != nil {
			t.Fatalf("NewPathGuard: %v", err)
		}
		if got := symlinked.HomeDir(); got != linkHome {
			t.Errorf("HomeDir() = %q, want lexically cleaned %q", got, linkHome)
		}

		cases := map[string]string{
			"~":                linkHome,
			"~/Library/Caches": filepath.Join(linkHome, "Library", "Caches"),
			"$HOME/foo":        filepath.Join(linkHome, "foo"),
			"${HOME}/bar":      filepath.Join(linkHome, "bar"),
		}
		for in, want := range cases {
			got, err := symlinked.Expand(in)
			if err != nil {
				t.Errorf("Expand(%q) error: %v", in, err)
				continue
			}
			if got != want {
				t.Errorf("Expand(%q) = %q, want lexical %q", in, got, want)
			}
		}

		a, err := symlinked.Assess("~/Documents/secret.txt")
		if err != nil {
			t.Fatalf("Assess(~/Documents/secret.txt) error: %v", err)
		}
		if a.Allowed || a.Reason != "subtree" {
			t.Errorf("Assess(~/Documents/secret.txt) = (%+v), want blocked subtree", a)
		}
		if want := filepath.Join(linkHome, "Documents", "secret.txt"); a.Expanded != want {
			t.Errorf("Assess(~/Documents/secret.txt).Expanded = %q, want %q", a.Expanded, want)
		}
		if want := filepath.Join(resolvedRealHome, "Documents", "secret.txt"); a.Resolved != want {
			t.Errorf("Assess(~/Documents/secret.txt).Resolved = %q, want %q", a.Resolved, want)
		}

		a, err = symlinked.Assess("~/Library/Caches/com.example.app")
		if err != nil {
			t.Fatalf("Assess(~/Library/Caches/com.example.app) error: %v", err)
		}
		if !a.Allowed {
			t.Errorf("Assess(~/Library/Caches/com.example.app) blocked by %s %q, want allowed", a.Reason, a.Matched)
		}
		if want := filepath.Join(resolvedRealHome, "Library", "Caches", "com.example.app"); a.Resolved != want {
			t.Errorf("Assess(~/Library/Caches/com.example.app).Resolved = %q, want %q", a.Resolved, want)
		}
	})
}

func TestPathGuardSymlinkEscape(t *testing.T) {
	g, home := newTestGuard(t)
	caches := filepath.Join(home, "Library", "Caches")
	docs := filepath.Join(home, "Documents")
	data := filepath.Join(home, "data")
	mustMkdirAll(t, caches)
	mustMkdirAll(t, docs)
	mustMkdirAll(t, data)

	// Symlink inside an allowed subtree pointing at a protected subtree.
	escape := filepath.Join(caches, "escape")
	mustSymlink(t, docs, escape)

	for _, p := range []string{escape, filepath.Join(escape, "secret.txt")} {
		a, err := g.Assess(p)
		if err != nil {
			t.Fatalf("Assess(%q) error: %v", p, err)
		}
		if a.Allowed {
			t.Errorf("Assess(%q) allowed, want blocked symlink escape (resolved=%q)", p, a.Resolved)
		}
		if a.Reason != "subtree" {
			t.Errorf("Assess(%q).Reason = %q, want subtree", p, a.Reason)
		}
	}

	// Symlink pointing at "/" must be blocked as the exact root.
	toRoot := filepath.Join(caches, "to-root")
	mustSymlink(t, "/", toRoot)
	if a, err := g.Assess(toRoot); err != nil || a.Allowed {
		t.Errorf("Assess(to-root) = (%+v, %v), want blocked", a, err)
	}

	// Symlink pointing at another allowed location stays allowed.
	linkData := filepath.Join(caches, "link-data")
	mustSymlink(t, data, linkData)
	if err := g.Check(filepath.Join(linkData, "file.bin")); err != nil {
		t.Errorf("Check(allowed symlink) = %v, want nil", err)
	}

	// A non-existent leaf below a symlinked ancestor must still be checked
	// against the resolved ancestor.
	deep := filepath.Join(caches, "escape", "new", "deeper", "file")
	if a, err := g.Assess(deep); err != nil || a.Allowed {
		t.Errorf("Assess(deep escape) = (%+v, %v), want blocked", a, err)
	}
}

func TestPathGuardDanglingSymlinkEscape(t *testing.T) {
	g, home := newTestGuard(t)
	caches := filepath.Join(home, "Library", "Caches")
	mustMkdirAll(t, caches)

	// Absolute dangling symlink into a protected subtree whose target (and
	// intermediate segments) do not exist on disk.
	dangling := filepath.Join(caches, "dangling")
	mustSymlink(t, filepath.Join(home, "Documents", "nonexistent", "sub"), dangling)
	for _, p := range []string{
		dangling,
		filepath.Join(dangling, "child"),
		filepath.Join(dangling, "child", "deeper", "file"),
	} {
		a, err := g.Assess(p)
		if err != nil {
			t.Fatalf("Assess(%q) error: %v", p, err)
		}
		if a.Allowed {
			t.Errorf("Assess(%q) allowed, want blocked dangling escape (resolved=%q)", p, a.Resolved)
		}
		if a.Reason != "subtree" {
			t.Errorf("Assess(%q).Reason = %q, want subtree", p, a.Reason)
		}
		if err := g.Check(p); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want ErrProtectedPath", p, err)
		}
	}

	// Relative dangling symlink into a protected subtree.
	relDangling := filepath.Join(caches, "rel-dangling")
	mustSymlink(t, "../../Documents/missing-tree", relDangling)
	for _, p := range []string{relDangling, filepath.Join(relDangling, "leaf")} {
		if err := g.Check(p); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want ErrProtectedPath", p, err)
		}
	}

	// Dangling symlink to a safe location remains allowed.
	safeDangling := filepath.Join(caches, "safe-dangling")
	mustSymlink(t, filepath.Join(home, "future-cache-dir", "x"), safeDangling)
	for _, p := range []string{safeDangling, filepath.Join(safeDangling, "leaf")} {
		if err := g.Check(p); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", p, err)
		}
	}
}

func TestPathGuardSymlinkLoop(t *testing.T) {
	g, home := newTestGuard(t)
	caches := filepath.Join(home, "Library", "Caches")
	mustMkdirAll(t, caches)

	a := filepath.Join(caches, "loop-a")
	b := filepath.Join(caches, "loop-b")
	mustSymlink(t, b, a)
	mustSymlink(t, a, b)

	for _, p := range []string{a, filepath.Join(a, "child")} {
		assessment, err := g.Assess(p)
		if !errors.Is(err, ErrSymlinkLoop) {
			t.Errorf("Assess(%q) = %v, want ErrSymlinkLoop", p, err)
		}
		if !errors.Is(err, ErrPathUnresolvable) {
			t.Errorf("Assess(%q) = %v, want ErrPathUnresolvable", p, err)
		}
		if assessment.Allowed {
			t.Errorf("Assess(%q).Allowed = true, want false", p)
		}
		if err := g.Check(p); !errors.Is(err, ErrSymlinkLoop) {
			t.Errorf("Check(%q) = %v, want ErrSymlinkLoop", p, err)
		}
	}

	self := filepath.Join(caches, "self-loop")
	mustSymlink(t, self, self)
	if _, err := g.Assess(self); !errors.Is(err, ErrSymlinkLoop) {
		t.Errorf("Assess(self-loop) = %v, want ErrSymlinkLoop", err)
	}
}

func TestPathGuardDotDotAfterSymlinkInInput(t *testing.T) {
	g, home := newTestGuard(t)
	caches := filepath.Join(home, "Library", "Caches")
	docs := filepath.Join(home, "Documents")
	mustMkdirAll(t, caches)
	mustMkdirAll(t, filepath.Join(docs, "sub"))

	link := filepath.Join(caches, "link-to-docs-sub")
	mustSymlink(t, filepath.Join(docs, "sub"), link)

	// ".." after a symlink applies to the symlink target's parent, not to the
	// lexical parent directory, so these escape into ~/Documents. The bare
	// ".../link/.." path also cleans lexically to the exact-protected caches
	// root, so it is blocked by an exact root before the resolved subtree.
	cases := []struct {
		path       string
		want       string
		wantReason string
	}{
		{link + "/..", docs, "exact"},
		{link + "/../secret", filepath.Join(docs, "secret"), "subtree"},
		{link + "/../not-yet-created/leaf", filepath.Join(docs, "not-yet-created", "leaf"), "subtree"},
	}
	for _, tc := range cases {
		a, err := g.Assess(tc.path)
		if err != nil {
			t.Fatalf("Assess(%q) error: %v", tc.path, err)
		}
		if a.Allowed {
			t.Errorf("Assess(%q) allowed (resolved=%q), want blocked", tc.path, a.Resolved)
		}
		if a.Reason != tc.wantReason {
			t.Errorf("Assess(%q).Reason = %q, want %q", tc.path, a.Reason, tc.wantReason)
		}
		if a.Resolved != tc.want {
			t.Errorf("Assess(%q).Resolved = %q, want %q", tc.path, a.Resolved, tc.want)
		}
		if err := g.Check(tc.path); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want ErrProtectedPath", tc.path, err)
		}
	}

	// Dangling target: the subdirectory does not exist yet, but ".." must
	// still resolve through the symlink target into ~/Documents.
	dangling := filepath.Join(caches, "link-to-missing-sub")
	mustSymlink(t, filepath.Join(docs, "missing-sub"), dangling)
	for _, tc := range []struct {
		path       string
		want       string
		wantReason string
	}{
		{dangling + "/..", docs, "exact"},
		{dangling + "/../secret", filepath.Join(docs, "secret"), "subtree"},
	} {
		a, err := g.Assess(tc.path)
		if err != nil {
			t.Fatalf("Assess(%q) error: %v", tc.path, err)
		}
		if a.Allowed || a.Reason != tc.wantReason {
			t.Errorf("Assess(%q) = (%+v), want blocked %s", tc.path, a, tc.wantReason)
		}
		if a.Resolved != tc.want {
			t.Errorf("Assess(%q).Resolved = %q, want %q", tc.path, a.Resolved, tc.want)
		}
		if err := g.Check(tc.path); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want ErrProtectedPath", tc.path, err)
		}
	}
}

func TestPathGuardExpandedCleanedWhileSymlinkEscapeBlocked(t *testing.T) {
	g, home := newTestGuard(t)
	caches := filepath.Join(home, "Library", "Caches")
	docs := filepath.Join(home, "Documents")
	mustMkdirAll(t, caches)
	mustMkdirAll(t, filepath.Join(docs, "sub"))

	// Documents is a normal directory, so ".." from it lands back at $HOME and
	// the raw path is cleaned for Assessment.Expanded and lexical matching.
	allowedPath := docs + "/../Library/Caches/safe-app"
	a, err := g.Assess(allowedPath)
	if err != nil {
		t.Fatalf("Assess(%q) error: %v", allowedPath, err)
	}
	wantCleaned := filepath.Join(home, "Library", "Caches", "safe-app")
	if !a.Allowed {
		t.Errorf("Assess(%q) blocked by %s %q, want allowed", allowedPath, a.Reason, a.Matched)
	}
	if a.Expanded != wantCleaned {
		t.Errorf("Assess(%q).Expanded = %q, want cleaned %q", allowedPath, a.Expanded, wantCleaned)
	}
	if a.Resolved != wantCleaned {
		t.Errorf("Assess(%q).Resolved = %q, want %q", allowedPath, a.Resolved, wantCleaned)
	}
	if err := g.Check(allowedPath); err != nil {
		t.Errorf("Check(%q) = %v, want nil", allowedPath, err)
	}

	// Symlink-based ".." must still resolve through the target and stay blocked.
	link := filepath.Join(caches, "link_to_docs_sub")
	mustSymlink(t, filepath.Join(docs, "sub"), link)
	escapePath := link + "/../secret"
	a, err = g.Assess(escapePath)
	if err != nil {
		t.Fatalf("Assess(%q) error: %v", escapePath, err)
	}
	if a.Allowed || a.Reason != "subtree" {
		t.Errorf("Assess(%q) = (%+v), want blocked subtree", escapePath, a)
	}
	if want := filepath.Join(docs, "secret"); a.Resolved != want {
		t.Errorf("Assess(%q).Resolved = %q, want %q", escapePath, a.Resolved, want)
	}
	if err := g.Check(escapePath); !errors.Is(err, ErrProtectedPath) {
		t.Errorf("Check(%q) = %v, want ErrProtectedPath", escapePath, err)
	}
}

func TestPathGuardDotDotInsideSymlinkTarget(t *testing.T) {
	g, home := newTestGuard(t)
	caches := filepath.Join(home, "Library", "Caches")
	docs := filepath.Join(home, "Documents")
	data := filepath.Join(home, "data")
	mustMkdirAll(t, caches)
	mustMkdirAll(t, filepath.Join(docs, "sub"))
	mustMkdirAll(t, filepath.Join(data, "sub"))

	// other_link points into a protected subtree. POSIX follows other_link
	// before applying the following "..", so the parent of its target is
	// ~/Documents rather than the directory containing tricky.
	other := filepath.Join(caches, "other_link")
	mustSymlink(t, filepath.Join(docs, "sub"), other)
	tricky := filepath.Join(caches, "tricky")
	mustSymlink(t, "other_link/../secret", tricky)

	for _, tc := range []struct {
		path string
		want string
	}{
		{tricky, filepath.Join(docs, "secret")},
		{tricky + "/new-leaf", filepath.Join(docs, "secret", "new-leaf")},
	} {
		a, err := g.Assess(tc.path)
		if err != nil {
			t.Fatalf("Assess(%q) error: %v", tc.path, err)
		}
		if a.Allowed {
			t.Errorf("Assess(%q) allowed (resolved=%q), want blocked", tc.path, a.Resolved)
		}
		if a.Reason != "subtree" {
			t.Errorf("Assess(%q).Reason = %q, want subtree", tc.path, a.Reason)
		}
		if a.Resolved != tc.want {
			t.Errorf("Assess(%q).Resolved = %q, want %q", tc.path, a.Resolved, tc.want)
		}
		if err := g.Check(tc.path); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want ErrProtectedPath", tc.path, err)
		}
	}

	// Dangling variant: other_missing points at a non-existent path inside
	// ~/Documents; ".." must still pop that target component and land in
	// ~/Documents, where the non-existent leaf is blocked.
	otherMissing := filepath.Join(caches, "other_missing")
	mustSymlink(t, filepath.Join(docs, "missing-sub"), otherMissing)
	trickyMissing := filepath.Join(caches, "tricky_missing")
	mustSymlink(t, "other_missing/../secret", trickyMissing)

	a, err := g.Assess(trickyMissing)
	if err != nil {
		t.Fatalf("Assess(tricky_missing) error: %v", err)
	}
	if a.Allowed || a.Reason != "subtree" {
		t.Errorf("Assess(tricky_missing) = (%+v), want blocked subtree", a)
	}
	if want := filepath.Join(docs, "secret"); a.Resolved != want {
		t.Errorf("Assess(tricky_missing).Resolved = %q, want %q", a.Resolved, want)
	}
	if err := g.Check(trickyMissing); !errors.Is(err, ErrProtectedPath) {
		t.Errorf("Check(tricky_missing) = %v, want ErrProtectedPath", err)
	}

	// Control: the same construct resolving through an allowed symlink stays
	// allowed and lands on the expected canonical path.
	dataLink := filepath.Join(caches, "data_link")
	mustSymlink(t, filepath.Join(data, "sub"), dataLink)
	allowedLink := filepath.Join(caches, "allowed_tricky")
	mustSymlink(t, "data_link/../keep.txt", allowedLink)
	a, err = g.Assess(allowedLink)
	if err != nil {
		t.Fatalf("Assess(allowed_tricky) error: %v", err)
	}
	if !a.Allowed {
		t.Errorf("Assess(allowed_tricky) blocked by %s %q, want allowed", a.Reason, a.Matched)
	}
	if want := filepath.Join(data, "keep.txt"); a.Resolved != want {
		t.Errorf("Assess(allowed_tricky).Resolved = %q, want %q", a.Resolved, want)
	}
}

func TestPathGuardSymlinkedProtectedDirectory(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "external-volume", "docs")
	mustMkdirAll(t, home)
	mustMkdirAll(t, outside)
	// ~/Documents is itself a symlink to a directory outside $HOME.
	mustSymlink(t, outside, filepath.Join(home, "Documents"))

	g, err := NewPathGuard(Options{HomeDir: home})
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	for _, p := range []string{
		filepath.Join(home, "Documents"),
		filepath.Join(home, "Documents", "secret.txt"),
		outside,
		filepath.Join(outside, "secret.txt"),
		filepath.Join(outside, "nested", "secret.txt"),
	} {
		if err := g.Check(p); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want protected", p, err)
		}
	}
	if err := g.Check(filepath.Join(base, "other-unprotected", "file")); err != nil {
		t.Errorf("Check(unprotected) = %v, want allowed", err)
	}

	// Exact-protected directory symlink: the resolved root itself is blocked,
	// while safe children of the cache root remain permitted.
	base2 := t.TempDir()
	home2 := filepath.Join(base2, "home")
	extCaches := filepath.Join(base2, "external-caches")
	mustMkdirAll(t, filepath.Join(home2, "Library"))
	mustMkdirAll(t, extCaches)
	mustSymlink(t, extCaches, filepath.Join(home2, "Library", "Caches"))

	g2, err := NewPathGuard(Options{HomeDir: home2})
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	if err := g2.Check(extCaches); !errors.Is(err, ErrProtectedPath) {
		t.Errorf("Check(resolved caches root) = %v, want protected", err)
	}
	if err := g2.Check(filepath.Join(extCaches, "com.example.app", "file")); err != nil {
		t.Errorf("Check(safe child of resolved caches) = %v, want allowed", err)
	}
}

func TestPathGuardSymlinkedHome(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	mustMkdirAll(t, realHome)
	linkHome := filepath.Join(base, "link-home")
	mustSymlink(t, realHome, linkHome)

	g, err := NewPathGuard(Options{HomeDir: linkHome})
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	if err := g.Check(linkHome); !errors.Is(err, ErrProtectedPath) {
		t.Errorf("Check(linkHome) = %v, want protected", err)
	}
	for _, p := range []string{
		filepath.Join(linkHome, "Documents", "x"),
		filepath.Join(realHome, "Documents", "x"),
		filepath.Join(linkHome, ".ssh", "id_rsa"),
	} {
		if err := g.Check(p); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want protected", p, err)
		}
	}
	for _, p := range []string{
		filepath.Join(linkHome, "Library", "Caches", "com.example.app"),
		filepath.Join(realHome, "Library", "Caches", "com.example.app"),
	} {
		if err := g.Check(p); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", p, err)
		}
	}
}

func TestPathGuardExtraProtectedPaths(t *testing.T) {
	g, home := newTestGuard(t, "~/Projects", "$HOME/work/secret")

	for _, p := range []string{
		filepath.Join(home, "Projects"),
		filepath.Join(home, "Projects", "ddup"),
		filepath.Join(home, "work", "secret"),
		filepath.Join(home, "work", "secret", "nested", "file"),
	} {
		if err := g.Check(p); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want protected by extra path", p, err)
		}
	}
	if err := g.Check(filepath.Join(home, "work", "other")); err != nil {
		t.Errorf("Check(work/other) = %v, want allowed", err)
	}

	// Extra paths are additive: core protections must remain in force.
	for _, p := range []string{
		"/",
		home,
		filepath.Join(home, "Documents", "x"),
		filepath.Join(home, "Library", "Caches"),
	} {
		if err := g.Check(p); !errors.Is(err, ErrProtectedPath) {
			t.Errorf("Check(%q) = %v, want core protection still active", p, err)
		}
	}

	// Invalid extras are rejected at construction.
	for _, bad := range [][]string{{""}, {"relative/path"}, {"~/x", "relative/y"}} {
		if _, err := NewPathGuard(Options{HomeDir: home, ExtraProtectedPaths: bad}); !errors.Is(err, ErrInvalidExtra) {
			t.Errorf("NewPathGuard(extra=%v) = %v, want ErrInvalidExtra", bad, err)
		}
	}
}

func TestPathGuardCaseInsensitive(t *testing.T) {
	g, home := newTestGuard(t)
	if err := g.Check(home + "/documents/file"); !errors.Is(err, ErrProtectedPath) {
		t.Errorf("Check(lowercase documents) = %v, want protected", err)
	}
	if err := g.Check("/system/library"); !errors.Is(err, ErrProtectedPath) {
		t.Errorf("Check(lowercase system) = %v, want protected", err)
	}
}

func mustMkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", path, err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink(%q, %q): %v", target, link, err)
	}
}
