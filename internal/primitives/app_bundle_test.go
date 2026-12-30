package primitives

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

func infoPlistXML(id, displayName, bundleName, shortVersion, buildVersion, feedURL string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	add := func(key, val string) {
		if val == "" {
			return
		}
		fmt.Fprintf(&b, "  <key>%s</key>\n  <string>%s</string>\n", key, xmlEscape(val))
	}
	add("CFBundleIdentifier", id)
	add("CFBundleDisplayName", displayName)
	add("CFBundleName", bundleName)
	add("CFBundleShortVersionString", shortVersion)
	add("CFBundleVersion", buildVersion)
	add("SUFeedURL", feedURL)
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

func writeTestBundle(t *testing.T, parent, appName, plist string) string {
	t.Helper()
	bundle := filepath.Join(parent, appName)
	contents := filepath.Join(bundle, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", contents, err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatalf("WriteFile(Info.plist): %v", err)
	}
	return bundle
}

func addMASReceipt(t *testing.T, bundle string) {
	t.Helper()
	writeTestFile(t, filepath.Join(bundle, "Contents", "_MASReceipt", "receipt"), "receipt-data")
}

func testAppcastXML(version, downloadURL string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <item>
      <title>Test App</title>
      <sparkle:shortVersionString>%s</sparkle:shortVersionString>
      <sparkle:version>100</sparkle:version>
      <enclosure url="%s" sparkle:shortVersionString="%s" sparkle:version="100" length="10" type="application/octet-stream"/>
    </item>
  </channel>
</rss>`, version, downloadURL, version)
}

func appBundleEntry(id string, spec *registry.AppBundleSpec) registry.Entry {
	return registry.Entry{
		ID:   id,
		Name: "macOS Apps",
		Kind: registry.KindUpgrade,
		Primitive: registry.PrimitiveSpec{
			Type:      registry.PrimitiveAppBundle,
			AppBundle: spec,
		},
	}
}

func TestAppBundleScanSparkleMASAndCask(t *testing.T) {
	var alphaHits, noUpdateHits int32
	mux := http.NewServeMux()
	mux.HandleFunc("/alpha.xml", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&alphaHits, 1)
		_, _ = w.Write([]byte(testAppcastXML("2.0.0", "https://download.example/alpha-2.0.0.dmg")))
	})
	mux.HandleFunc("/noupdate.xml", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&noUpdateHits, 1)
		_, _ = w.Write([]byte(testAppcastXML("5.0.0", "https://download.example/noupdate.dmg")))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	set, home, _ := newTestSet(t, func(deps *Dependencies) {
		deps.Store = st
		deps.HTTPClient = server.Client()
	})
	appsDir := filepath.Join(home, "Applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	alpha := writeTestBundle(t, appsDir, "Alpha.app", infoPlistXML("com.example.alpha", "Alpha", "Alpha", "1.0.0", "100", server.URL+"/alpha.xml"))
	addMASReceipt(t, alpha)
	beta := writeTestBundle(t, appsDir, "Beta.app", infoPlistXML("com.example.beta", "Beta", "Beta", "3.0.0", "300", ""))
	addMASReceipt(t, beta)
	writeTestBundle(t, appsDir, "NoUpdate.app", infoPlistXML("com.example.noupdate", "No Update", "NoUpdate", "5.0.0", "500", server.URL+"/noupdate.xml"))
	if err := os.MkdirAll(filepath.Join(appsDir, "NoPlist.app", "Contents"), 0o755); err != nil {
		t.Fatalf("MkdirAll(NoPlist): %v", err)
	}
	writeTestFile(t, filepath.Join(appsDir, "README.txt"), "not an app")

	gammaReal := writeTestBundle(t, filepath.Join(home, "Caskroom", "gamma", "1.2.0"), "Gamma.app", infoPlistXML("com.example.gamma", "Gamma", "Gamma", "1.2.0", "120", ""))
	gammaLink := filepath.Join(appsDir, "Gamma.app")
	relTarget, err := filepath.Rel(appsDir, gammaReal)
	if err != nil {
		t.Fatalf("Rel: %v", err)
	}
	if err := os.Symlink(relTarget, gammaLink); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	entry := appBundleEntry("apps", &registry.AppBundleSpec{
		ScanPaths:     []string{appsDir},
		CaskroomPaths: []string{filepath.Join(home, "Caskroom")},
		CheckSparkle:  true,
		CheckMAS:      true,
		CheckBrewCask: true,
	})
	res, err := set.appBundle.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 3 {
		t.Fatalf("items = %+v, want 3", res.Items)
	}

	alphaItem, ok := itemByID(res.Items, "com.example.alpha")
	if !ok {
		t.Fatalf("missing alpha item: %+v", res.Items)
	}
	if alphaItem.CurrentVersion != "1.0.0" || alphaItem.LatestVersion != "2.0.0" || alphaItem.Reason != "sparkle update available" {
		t.Errorf("alpha item = %+v", alphaItem)
	}
	if alphaItem.Target != alpha {
		t.Errorf("alpha Target = %q, want %q", alphaItem.Target, alpha)
	}
	if alphaItem.Metadata["source"] != "sparkle" || alphaItem.Metadata["mas_receipt"] != "true" ||
		alphaItem.Metadata["download_url"] != "https://download.example/alpha-2.0.0.dmg" ||
		alphaItem.Metadata["feed_url"] != server.URL+"/alpha.xml" ||
		alphaItem.Metadata["cached"] != "false" {
		t.Errorf("alpha metadata = %+v", alphaItem.Metadata)
	}

	betaItem, ok := itemByID(res.Items, "com.example.beta")
	if !ok {
		t.Fatalf("missing beta item: %+v", res.Items)
	}
	if betaItem.CurrentVersion != "3.0.0" || betaItem.LatestVersion != "" ||
		betaItem.Reason != "managed by Mac App Store" || betaItem.Metadata["source"] != "mas" ||
		betaItem.Metadata["mas_receipt"] != "true" {
		t.Errorf("beta item = %+v", betaItem)
	}

	gammaItem, ok := itemByID(res.Items, "com.example.gamma")
	if !ok {
		t.Fatalf("missing gamma item: %+v", res.Items)
	}
	if gammaItem.Reason != "managed by Homebrew Cask" || gammaItem.Metadata["source"] != "brew_cask" ||
		gammaItem.Metadata["brew_cask"] != "gamma" || gammaItem.CurrentVersion != "1.2.0" {
		t.Errorf("gamma item = %+v", gammaItem)
	}

	if _, ok := itemByID(res.Items, "com.example.noupdate"); ok {
		t.Errorf("up-to-date Sparkle app should not produce an item: %+v", res.Items)
	}
	if !hasDiagnostic(res.Diagnostics, CodePlistMissing) {
		t.Errorf("diagnostics = %+v, want %s", res.Diagnostics, CodePlistMissing)
	}
	if atomic.LoadInt32(&alphaHits) != 1 || atomic.LoadInt32(&noUpdateHits) != 1 {
		t.Errorf("server hits alpha=%d noupdate=%d, want 1/1", alphaHits, noUpdateHits)
	}

	// A second scan hits the store TTL cache and does not contact the server.
	res2, err := set.appBundle.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan 2: %v", err)
	}
	if atomic.LoadInt32(&alphaHits) != 1 || atomic.LoadInt32(&noUpdateHits) != 1 {
		t.Errorf("cached scan contacted server: alpha=%d noupdate=%d", alphaHits, noUpdateHits)
	}
	alpha2, ok := itemByID(res2.Items, "com.example.alpha")
	if !ok || alpha2.Metadata["cached"] != "true" {
		t.Errorf("second scan alpha = %+v ok=%v", alpha2, ok)
	}

	// Bundle ID filtering keeps only the requested bundle.
	filtered := appBundleEntry("apps-filtered", &registry.AppBundleSpec{
		BundleIDs:     []string{"com.example.beta"},
		ScanPaths:     []string{appsDir},
		CheckSparkle:  true,
		CheckMAS:      true,
		CheckBrewCask: true,
	})
	fres, err := set.appBundle.Scan(context.Background(), filtered)
	if err != nil {
		t.Fatalf("Scan filtered: %v", err)
	}
	if len(fres.Items) != 1 || fres.Items[0].ID != "com.example.beta" {
		t.Errorf("filtered items = %+v", fres.Items)
	}

	// With all checks disabled only cache items would appear (none configured).
	plain := appBundleEntry("apps-plain", &registry.AppBundleSpec{ScanPaths: []string{appsDir}})
	pres, err := set.appBundle.Scan(context.Background(), plain)
	if err != nil {
		t.Fatalf("Scan plain: %v", err)
	}
	if len(pres.Items) != 0 {
		t.Errorf("plain items = %+v, want none without checks or caches", pres.Items)
	}
}

func TestAppBundleCaskroomPrefixMatch(t *testing.T) {
	set, home, _ := newTestSet(t)
	caskroom := filepath.Join(home, "brew", "Caskroom")
	appsDir := filepath.Join(home, "Applications")
	writeTestBundle(t, filepath.Join(caskroom, "delta", "2.0.0"), "Delta.app", infoPlistXML("com.example.delta", "Delta", "Delta", "2.0.0", "200", ""))
	writeTestBundle(t, appsDir, "Delta.app", infoPlistXML("com.example.delta", "Delta", "Delta", "2.0.0", "200", ""))

	// Caskroom locations are declarative: an ambient HOMEBREW_PREFIX is never
	// consulted, so an entry without caskroom_paths finds nothing.
	t.Setenv("HOMEBREW_PREFIX", filepath.Join(home, "brew"))
	guessing := appBundleEntry("delta-guess", &registry.AppBundleSpec{
		ScanPaths:     []string{appsDir},
		CheckBrewCask: true,
	})
	gres, err := set.appBundle.Scan(context.Background(), guessing)
	if err != nil {
		t.Fatalf("Scan without caskroom_paths: %v", err)
	}
	if len(gres.Items) != 0 {
		t.Fatalf("items without caskroom_paths = %+v, want none", gres.Items)
	}

	entry := appBundleEntry("delta", &registry.AppBundleSpec{
		ScanPaths:     []string{appsDir},
		CaskroomPaths: []string{caskroom},
		CheckBrewCask: true,
	})
	res, err := set.appBundle.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %+v, want 1", res.Items)
	}
	it := res.Items[0]
	if it.ID != "com.example.delta" || it.Metadata["source"] != "brew_cask" || it.Metadata["brew_cask"] != "delta" {
		t.Errorf("item = %+v metadata=%+v", it, it.Metadata)
	}
}

func TestAppBundleUndeclaredCaskroomIsNotTreatedAsCask(t *testing.T) {
	set, home, _ := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	undeclaredRoot := filepath.Join(t.TempDir(), "foo", "Caskroom")
	undeclared := filepath.Join(undeclaredRoot, "bar")
	writeTestBundle(t, undeclared, "Bar.app", infoPlistXML("com.example.bar", "Bar", "Bar", "1.0.0", "100", ""))
	real := filepath.Join(undeclared, "Bar.app")
	relTarget, err := filepath.Rel(appsDir, real)
	if err != nil {
		t.Fatalf("Rel: %v", err)
	}
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Symlink(relTarget, filepath.Join(appsDir, "Bar.app")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	// The symlink target contains a "Caskroom" component, but that root is
	// not declared, so the bundle must not be classified as a Cask.
	guessing := appBundleEntry("bar-guess", &registry.AppBundleSpec{
		ScanPaths:     []string{appsDir},
		CheckBrewCask: true,
	})
	res, err := set.appBundle.Scan(context.Background(), guessing)
	if err != nil {
		t.Fatalf("Scan without caskroom_paths: %v", err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %+v, want none for an undeclared Caskroom", res.Items)
	}

	declared := appBundleEntry("bar", &registry.AppBundleSpec{
		ScanPaths:     []string{appsDir},
		CaskroomPaths: []string{undeclaredRoot},
		CheckBrewCask: true,
	})
	res, err = set.appBundle.Scan(context.Background(), declared)
	if err != nil {
		t.Fatalf("Scan with caskroom_paths: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Metadata["source"] != "brew_cask" || res.Items[0].Metadata["brew_cask"] != "bar" {
		t.Fatalf("items = %+v, want one brew_cask item for token bar", res.Items)
	}
}

func TestAppBundleCaskroomPermissionDegraded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	set, home, _ := newTestSet(t)
	caskroom := filepath.Join(home, "brew", "Caskroom")
	appsDir := filepath.Join(home, "Applications")
	writeTestBundle(t, filepath.Join(caskroom, "delta", "2.0.0"), "Delta.app", infoPlistXML("com.example.delta", "Delta", "Delta", "2.0.0", "200", ""))
	writeTestBundle(t, appsDir, "Delta.app", infoPlistXML("com.example.delta", "Delta", "Delta", "2.0.0", "200", ""))
	if err := os.Chmod(caskroom, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(caskroom, 0o755) })

	entry := appBundleEntry("delta", &registry.AppBundleSpec{
		ScanPaths:     []string{appsDir},
		CaskroomPaths: []string{caskroom},
		CheckBrewCask: true,
	})
	entry.RequiresFDA = true
	res, err := set.appBundle.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	diag, ok := diagnosticByCode(res.Diagnostics, CodeFDARequired)
	if !ok || diag.Level != LevelDegraded || diag.Target != caskroom {
		t.Fatalf("diagnostics = %+v, want degraded %s for %s", res.Diagnostics, CodeFDARequired, caskroom)
	}
}

func TestAppBundleInfoPlistPermissionDegraded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	set, home, _ := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	bundle := writeTestBundle(t, appsDir, "Locked.app", infoPlistXML("com.example.locked", "Locked", "Locked", "1.0.0", "100", ""))
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	if err := os.Chmod(plist, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(plist, 0o644) })

	entry := appBundleEntry("locked", &registry.AppBundleSpec{ScanPaths: []string{appsDir}})
	res, err := set.appBundle.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	diag, ok := diagnosticByCode(res.Diagnostics, CodePermissionDenied)
	if !ok || diag.Level != LevelDegraded || diag.Target != plist {
		t.Fatalf("diagnostics = %+v, want degraded %s for %s", res.Diagnostics, CodePermissionDenied, plist)
	}
}

func TestAppBundleExecuteRejectsForgedCacheItems(t *testing.T) {
	set, home, trashDir := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	cacheDir := filepath.Join(home, "Library", "Caches", "com.example.cached")
	writeTestFile(t, filepath.Join(cacheDir, "real.bin"), "real")
	outsider := filepath.Join(home, "elsewhere", "secret.bin")
	writeTestFile(t, outsider, "secret")
	protected := filepath.Join(home, "Documents", "keep.bin")
	writeTestFile(t, protected, "keep")

	entry := appBundleEntry("cached", &registry.AppBundleSpec{
		BundleIDs: []string{"com.example.cached"},
		ScanPaths: []string{appsDir},
		Caches:    []string{cacheDir},
	})
	items := []Item{
		{ID: outsider, Target: outsider, Metadata: map[string]string{"cache": "true", "source": "cache"}},
		{ID: protected, Target: protected, Metadata: map[string]string{"cache": "true", "source": "cache"}},
		{ID: cacheDir, Target: cacheDir, Metadata: map[string]string{"cache": "true", "source": "cache"}},
	}
	res, err := set.appBundle.Execute(context.Background(), entry, items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Results) != 3 {
		t.Fatalf("results = %+v, want 3", res.Results)
	}
	for _, id := range []string{outsider, protected} {
		r, _ := resultByID(res.Results, id)
		if r.Status != StatusBlocked {
			t.Errorf("forged item %s status = %q, want blocked", id, r.Status)
		}
	}
	if !pathExists(outsider) || !pathExists(protected) {
		t.Error("forged cache item was executed")
	}
	if !hasDiagnostic(res.Diagnostics, CodeOutOfScope) || !hasDiagnostic(res.Diagnostics, CodePathProtected) {
		t.Errorf("diagnostics = %+v, want out_of_scope and path_protected", res.Diagnostics)
	}
	real, _ := resultByID(res.Results, cacheDir)
	if real.Status != StatusOK || !pathExists(real.TrashPath) || pathExists(cacheDir) {
		t.Errorf("declared cache result = %+v", real)
	}
	if !strings.HasPrefix(real.TrashPath, trashDir+string(os.PathSeparator)) {
		t.Errorf("TrashPath = %q, want under %q", real.TrashPath, trashDir)
	}
}

func TestAppBundleExecuteCancellationReturnsCompletedResults(t *testing.T) {
	set, home, _ := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	cacheA := filepath.Join(home, "Library", "Caches", "com.example.a")
	cacheB := filepath.Join(home, "Library", "Caches", "com.example.b")
	writeTestFile(t, filepath.Join(cacheA, "a.bin"), "a")
	writeTestFile(t, filepath.Join(cacheB, "b.bin"), "b")

	entry := appBundleEntry("caches", &registry.AppBundleSpec{
		BundleIDs: []string{"com.example.a"},
		ScanPaths: []string{appsDir},
		Caches:    []string{cacheA, cacheB},
	})
	items := []Item{
		{ID: cacheA, Target: cacheA, Metadata: map[string]string{"cache": "true"}},
		{ID: cacheB, Target: cacheB, Metadata: map[string]string{"cache": "true"}},
	}

	res, err := set.appBundle.Execute(&vanishContext{Context: context.Background(), path: cacheA}, entry, items, ExecuteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res == nil {
		t.Fatal("completed results were discarded on cancellation")
	}
	if len(res.Results) != 1 || res.Results[0].Item.ID != cacheA || res.Results[0].Status != StatusOK {
		t.Fatalf("partial results = %+v, want the completed first cache", res.Results)
	}
	if pathExists(cacheA) || !pathExists(cacheB) {
		t.Error("unexpected cache state after cancellation")
	}
}

func TestAppBundleBinaryPlistFallback(t *testing.T) {
	_, home, _ := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	bundle := writeTestBundle(t, appsDir, "Binary.app", "bplist00\x00\x01binary-garbage")
	addMASReceipt(t, bundle)

	plistPath := filepath.Join(bundle, "Contents", "Info.plist")
	converted := infoPlistXML("com.example.binary", "Binary App", "Binary", "6.0.0", "600", "")

	t.Run("plutil fallback succeeds", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			if cmd.Name != "plutil" {
				return ExecOutput{}, fmt.Errorf("unexpected command %q", cmd.Name)
			}
			return ExecOutput{Stdout: []byte(converted)}, nil
		}}
		setWithRunner := newTestSetAt(t, home, withRunner(runner))
		entry := appBundleEntry("bin", &registry.AppBundleSpec{ScanPaths: []string{appsDir}, CheckMAS: true})
		res, err := setWithRunner.appBundle.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 {
			t.Fatalf("items = %+v, want 1", res.Items)
		}
		if res.Items[0].ID != "com.example.binary" || res.Items[0].Title != "Binary App" || res.Items[0].CurrentVersion != "6.0.0" {
			t.Errorf("item = %+v", res.Items[0])
		}
		calls := runner.Calls()
		if len(calls) != 1 || calls[0].Name != "plutil" || strings.Join(calls[0].Args, " ") != "-convert xml1 -o - "+plistPath {
			t.Errorf("runner calls = %+v", calls)
		}
	})

	t.Run("plutil failure is diagnosed", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{}, errBoom
		}}
		setWithRunner := newTestSetAt(t, home, withRunner(runner))
		entry := appBundleEntry("bin", &registry.AppBundleSpec{ScanPaths: []string{appsDir}, CheckMAS: true})
		res, err := setWithRunner.appBundle.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 0 || !hasDiagnostic(res.Diagnostics, CodePlistParseFailed) {
			t.Errorf("result = %+v, want plist_parse_failed", res)
		}
	})
}

func TestParsePlistXMLTypes(t *testing.T) {
	data := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key><string>com.example.types</string>
  <key>CFBundleVersion</key><integer>42</integer>
  <key>Real</key><real>1.5</real>
  <key>Flag</key><false/>
  <key>List</key>
  <array>
    <string>a</string>
    <dict><key>nested</key><true/></dict>
  </array>
</dict>
</plist>`)
	m, err := parsePlistXML(data)
	if err != nil {
		t.Fatalf("parsePlistXML: %v", err)
	}
	if got := plistString(m, "CFBundleIdentifier"); got != "com.example.types" {
		t.Errorf("CFBundleIdentifier = %q", got)
	}
	if got := plistString(m, "CFBundleVersion"); got != "42" {
		t.Errorf("CFBundleVersion = %q", got)
	}
	if got, ok := m["Real"].(float64); !ok || got != 1.5 {
		t.Errorf("Real = %#v", m["Real"])
	}
	if got, ok := m["Flag"].(bool); !ok || got {
		t.Errorf("Flag = %#v", m["Flag"])
	}
	list, ok := m["List"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("List = %#v", m["List"])
	}
	if list[0] != "a" {
		t.Errorf("List[0] = %#v", list[0])
	}
	nested, ok := list[1].(map[string]any)
	if !ok || nested["nested"] != true {
		t.Errorf("List[1] = %#v", list[1])
	}
}

func TestAppBundleCachesDelegationDryRunAndMaxAge(t *testing.T) {
	set, home, trashDir := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	writeTestBundle(t, appsDir, "Cached.app", infoPlistXML("com.example.cached", "Cached", "Cached", "1.0.0", "100", ""))

	t.Run("cache root trash and dry run", func(t *testing.T) {
		cacheDir := filepath.Join(home, "Library", "Caches", "com.example.cached")
		writeTestFile(t, filepath.Join(cacheDir, "old.bin"), strings.Repeat("x", 100))
		writeTestFile(t, filepath.Join(cacheDir, "sub", "nested.bin"), strings.Repeat("y", 50))
		entry := appBundleEntry("cached", &registry.AppBundleSpec{
			BundleIDs: []string{"com.example.cached"},
			ScanPaths: []string{appsDir},
			Caches:    []string{cacheDir},
		})
		scan, err := set.appBundle.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(scan.Items) != 1 {
			t.Fatalf("items = %+v, want 1 cache item", scan.Items)
		}
		it := scan.Items[0]
		if it.ID != cacheDir || it.Bytes != 150 || it.Metadata["cache"] != "true" || it.Metadata["source"] != "cache" {
			t.Errorf("cache item = %+v metadata=%+v", it, it.Metadata)
		}
		if scan.TotalBytes != 150 {
			t.Errorf("TotalBytes = %d, want 150", scan.TotalBytes)
		}

		dry, err := set.appBundle.Execute(context.Background(), entry, scan.Items, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute dry run: %v", err)
		}
		if dry.Results[0].Status != StatusDryRun || dry.Results[0].Action != ActionTrash {
			t.Errorf("dry result = %+v", dry.Results[0])
		}
		if !pathExists(cacheDir) {
			t.Fatal("dry run removed cache directory")
		}

		res, err := set.appBundle.Execute(context.Background(), entry, scan.Items, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		r := res.Results[0]
		if r.Status != StatusOK || r.BytesReclaimed != 150 {
			t.Fatalf("trash result = %+v", r)
		}
		if pathExists(cacheDir) {
			t.Error("cache directory still exists after trash")
		}
		if r.TrashPath == "" || !pathExists(r.TrashPath) {
			t.Errorf("TrashPath = %q not present", r.TrashPath)
		}
		if !strings.HasPrefix(r.TrashPath, trashDir+string(os.PathSeparator)) {
			t.Errorf("TrashPath = %q, want under %q", r.TrashPath, trashDir)
		}
	})

	t.Run("max age days walks cache entries", func(t *testing.T) {
		cacheDir := filepath.Join(home, "Library", "Caches", "com.example.cached-aged")
		oldFile := filepath.Join(cacheDir, "old.dat")
		newFile := filepath.Join(cacheDir, "new.dat")
		writeTestFile(t, oldFile, strings.Repeat("o", 64))
		writeTestFile(t, newFile, strings.Repeat("n", 32))
		chtimes(t, oldFile, time.Now().Add(-30*24*time.Hour))
		chtimes(t, newFile, time.Now())

		entry := appBundleEntry("cached-aged", &registry.AppBundleSpec{
			BundleIDs:  []string{"com.example.cached"},
			ScanPaths:  []string{appsDir},
			Caches:     []string{cacheDir},
			MaxAgeDays: 7,
		})
		scan, err := set.appBundle.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(scan.Items) != 1 || scan.Items[0].Target != oldFile {
			t.Fatalf("items = %+v, want only old.dat", scan.Items)
		}
		if scan.Items[0].Metadata["cache"] != "true" {
			t.Errorf("metadata = %+v", scan.Items[0].Metadata)
		}
		res, err := set.appBundle.Execute(context.Background(), entry, scan.Items, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Results[0].Status != StatusOK {
			t.Fatalf("result = %+v", res.Results[0])
		}
		if pathExists(oldFile) {
			t.Error("old cache entry was not trashed")
		}
		if !pathExists(newFile) {
			t.Error("recent cache entry was removed despite max_age_days")
		}
	})

	t.Run("protected cache path is rejected", func(t *testing.T) {
		protected := filepath.Join(home, "Documents", "cache")
		writeTestFile(t, filepath.Join(protected, "keep.dat"), "keep")
		entry := appBundleEntry("protected", &registry.AppBundleSpec{
			BundleIDs: []string{"com.example.cached"},
			ScanPaths: []string{appsDir},
			Caches:    []string{protected},
		})
		scan, err := set.appBundle.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(scan.Items) != 0 || !hasDiagnostic(scan.Diagnostics, CodePathProtected) {
			t.Errorf("scan = %+v, want path_protected diagnostic and no items", scan)
		}
		if !pathExists(filepath.Join(protected, "keep.dat")) {
			t.Error("protected cache file was removed")
		}
	})

	t.Run("app discovery item reports skipped info without mutation", func(t *testing.T) {
		manual := writeTestBundle(t, appsDir, "Manual.app", infoPlistXML("com.example.manual", "Manual", "Manual", "1.0.0", "100", ""))
		addMASReceipt(t, manual)
		entry := appBundleEntry("manual", &registry.AppBundleSpec{
			BundleIDs: []string{"com.example.manual"},
			ScanPaths: []string{appsDir},
			CheckMAS:  true,
		})
		scan, err := set.appBundle.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(scan.Items) != 1 || scan.Items[0].ID != "com.example.manual" {
			t.Fatalf("items = %+v", scan.Items)
		}
		dry, err := set.appBundle.Execute(context.Background(), entry, scan.Items, ExecuteOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Execute dry run: %v", err)
		}
		if dry.Results[0].Status != StatusDryRun || !strings.Contains(dry.Results[0].Output, "Mac App Store") {
			t.Errorf("dry result = %+v", dry.Results[0])
		}
		res, err := set.appBundle.Execute(context.Background(), entry, scan.Items, ExecuteOptions{})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		r := res.Results[0]
		if r.Status != StatusSkipped || r.Action != ActionUpgrade {
			t.Errorf("result = %+v", r)
		}
		if !strings.Contains(r.Output, "automatic installation is not performed") {
			t.Errorf("output = %q", r.Output)
		}
		diag, ok := diagnosticByCode(res.Diagnostics, CodeManualInstall)
		if !ok || diag.Level != LevelInfo {
			t.Errorf("diagnostics = %+v", res.Diagnostics)
		}
		if !pathExists(filepath.Join(manual, "Contents", "Info.plist")) {
			t.Error("app bundle was mutated")
		}
	})
}

func TestAppBundleScanPermissionDegraded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests are unreliable as root")
	}
	for _, requiresFDA := range []bool{false, true} {
		wantCode := CodePermissionDenied
		name := "permission_denied"
		if requiresFDA {
			wantCode = CodeFDARequired
			name = "fda_required"
		}
		t.Run(name, func(t *testing.T) {
			set, home, _ := newTestSet(t)
			appsDir := filepath.Join(home, "Applications")
			if err := os.MkdirAll(appsDir, 0o755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			if err := os.Chmod(appsDir, 0o000); err != nil {
				t.Fatalf("Chmod: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(appsDir, 0o755) })

			entry := appBundleEntry("perm", &registry.AppBundleSpec{ScanPaths: []string{appsDir}})
			entry.RequiresFDA = requiresFDA
			res, err := set.appBundle.Scan(context.Background(), entry)
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			diag, ok := diagnosticByCode(res.Diagnostics, wantCode)
			if !ok || diag.Level != LevelDegraded {
				t.Errorf("diagnostics = %+v, want degraded %s", res.Diagnostics, wantCode)
			}
		})
	}
}

func TestDiscoverBundleIDs(t *testing.T) {
	set, home, _ := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	writeTestBundle(t, appsDir, "Alpha.app", infoPlistXML("com.example.alpha", "Alpha", "Alpha", "1.0.0", "100", ""))
	writeTestBundle(t, appsDir, "Beta.app", infoPlistXML("com.example.beta", "Beta", "Beta", "3.0.0", "300", ""))

	ctx := context.Background()

	ids, diags, err := set.DiscoverBundleIDs(ctx, []string{appsDir}, []string{"com.example.alpha"})
	if err != nil {
		t.Fatalf("DiscoverBundleIDs: %v", err)
	}
	if len(diags) != 0 {
		t.Errorf("diagnostics = %+v, want none", diags)
	}
	if len(ids) != 1 || ids[0] != "com.example.alpha" {
		t.Errorf("ids = %v, want [com.example.alpha]", ids)
	}

	ids, _, err = set.DiscoverBundleIDs(ctx, []string{appsDir}, []string{"com.example.absent"})
	if err != nil {
		t.Fatalf("DiscoverBundleIDs: %v", err)
	}
	if len(ids) != 0 {
		t.Errorf("ids = %v, want none", ids)
	}

	ids, _, err = set.DiscoverBundleIDs(ctx, []string{appsDir}, nil)
	if err != nil {
		t.Fatalf("DiscoverBundleIDs: %v", err)
	}
	if len(ids) != 2 {
		t.Errorf("ids = %v, want both bundles", ids)
	}

	// Discovery is read-only.
	for _, name := range []string{"Alpha.app", "Beta.app"} {
		if _, err := os.Stat(filepath.Join(appsDir, name, "Contents", "Info.plist")); err != nil {
			t.Errorf("bundle %s was mutated: %v", name, err)
		}
	}
}

func TestAppBundleCaskroomSymlinkToOutsideIsNotCask(t *testing.T) {
	set, home, _ := newTestSet(t)
	ctx := context.Background()
	caskroom := filepath.Join(home, "Caskroom")
	outside := writeTestBundle(t, filepath.Join(home, "outside"), "Real.app",
		infoPlistXML("com.example.real", "Real", "Real", "1.0.0", "100", ""))
	versionDir := filepath.Join(caskroom, "fake", "1.0")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	link := filepath.Join(versionDir, "Real.app")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	roots := set.appBundle.caskroomRoots([]string{caskroom})
	if got := caskTokenUnderRoot(roots, link); got != "" {
		t.Fatalf("caskTokenUnderRoot(%q) = %q, want empty: the symlink's resolved target is outside the Caskroom", link, got)
	}
	entry := appBundleEntry("cask", &registry.AppBundleSpec{
		ScanPaths:     []string{versionDir},
		CaskroomPaths: []string{caskroom},
		CheckBrewCask: true,
	})
	noDiag := func(Diagnostic) {}
	// Pass the real CFBundleIdentifier: both the direct path lookup and the
	// bundle-ID fallback over the Caskroom must refuse the escaping symlink.
	token, err := set.appBundle.detectBrewCask(ctx, entry, link, "com.example.real", []string{caskroom}, noDiag)
	if err != nil {
		t.Fatalf("detectBrewCask: %v", err)
	}
	if token != "" {
		t.Fatalf("detectBrewCask = %q, want empty for a symlink escaping the declared Caskroom", token)
	}

	// Once the bundle really lives inside the declared Caskroom (no symlink)
	// the same classification works, and the bundle-ID fallback finds it for
	// a bundle discovered elsewhere on disk.
	inside := writeTestBundle(t, filepath.Join(caskroom, "real", "2.0"), "Real.app",
		infoPlistXML("com.example.real2", "Real", "Real", "2.0.0", "200", ""))
	token, err = set.appBundle.detectBrewCask(ctx, entry, inside, "com.example.real2", []string{caskroom}, noDiag)
	if err != nil {
		t.Fatalf("detectBrewCask inside: %v", err)
	}
	if token != "real" {
		t.Fatalf("detectBrewCask inside = %q, want real", token)
	}
	appsDir := filepath.Join(home, "Applications")
	installed := writeTestBundle(t, appsDir, "Real.app",
		infoPlistXML("com.example.real2", "Real", "Real", "2.0.0", "200", ""))
	token, err = set.appBundle.detectBrewCask(ctx, entry, installed, "com.example.real2", []string{caskroom}, noDiag)
	if err != nil {
		t.Fatalf("detectBrewCask by bundle id: %v", err)
	}
	if token != "real" {
		t.Fatalf("detectBrewCask by bundle id = %q, want real", token)
	}
}

func TestCaskTokenContainmentIsCaseExact(t *testing.T) {
	roots := []string{"/root/Caskroom"}
	if got := caskTokenUnderResolvedRoots(roots, "/root/Caskroom/real/1.0/Real.app"); got != "real" {
		t.Errorf("inside the declared root = %q, want real", got)
	}
	if got := caskTokenUnderResolvedRoots(roots, "/root/caskroom/real/1.0/Real.app"); got != "" {
		t.Errorf("differently cased sibling = %q, want empty", got)
	}
	if got := caskTokenUnderResolvedRoots(roots, "/root/Caskroom"); got != "" {
		t.Errorf("the root itself = %q, want empty", got)
	}
}

func TestCaskroomSymlinkToDifferentlyCasedSibling(t *testing.T) {
	// On a case-sensitive filesystem the on-disk symlink case is exercised
	// end to end; case-insensitive filesystems cannot hold both spellings.
	base := t.TempDir()
	declared := filepath.Join(base, "Caskroom")
	if err := os.MkdirAll(declared, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	sibling := filepath.Join(base, "caskroom")
	if err := os.Mkdir(sibling, 0o755); err != nil {
		t.Skipf("filesystem is case-insensitive: %v", err)
	}
	set, _, _ := newTestSet(t)
	real := writeTestBundle(t, sibling, "Real.app",
		infoPlistXML("com.example.case", "Real", "Real", "1.0.0", "100", ""))
	versionDir := filepath.Join(declared, "fake", "1.0")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	link := filepath.Join(versionDir, "Real.app")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	entry := appBundleEntry("cask-case", &registry.AppBundleSpec{
		ScanPaths:     []string{versionDir},
		CaskroomPaths: []string{declared},
		CheckBrewCask: true,
	})
	noDiag := func(Diagnostic) {}
	token, err := set.appBundle.detectBrewCask(context.Background(), entry, link, "com.example.case", []string{declared}, noDiag)
	if err != nil {
		t.Fatalf("detectBrewCask: %v", err)
	}
	if token != "" {
		t.Fatalf("detectBrewCask = %q, want empty for a differently cased sibling root", token)
	}
}

func TestAppBundleDirectoryScanSkipsProtectedBundleWithoutDegradedWarning(t *testing.T) {
	set, home, _ := newTestSet(t)
	appsDir := filepath.Join(home, "Applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// Normal app inside scan directory.
	regular := writeTestBundle(t, appsDir, "Regular.app", infoPlistXML("com.example.regular", "Regular", "Regular", "1.0.0", "100", ""))
	addMASReceipt(t, regular)

	// Symlink inside scan directory pointing into a protected subtree (like
	// /Applications/Safari.app -> /System/Volumes/Preboot/... on macOS).
	protectedApp := writeTestBundle(t, filepath.Join(home, "Documents"), "Protected.app", infoPlistXML("com.example.protected", "Protected", "Protected", "1.0.0", "100", ""))
	if err := os.Symlink(protectedApp, filepath.Join(appsDir, "Protected.app")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	entry := appBundleEntry("apps-dir", &registry.AppBundleSpec{
		ScanPaths: []string{appsDir},
		CheckMAS:  true,
	})
	res, err := set.appBundle.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "com.example.regular" {
		t.Fatalf("items = %+v, want only com.example.regular", res.Items)
	}
	if hasDiagnostic(res.Diagnostics, CodePathProtected) {
		t.Fatalf("directory scan unexpectedly emitted path_protected diagnostic: %+v", res.Diagnostics)
	}

	// Explicitly targeting the protected bundle directly still reports path_protected.
	explicit := appBundleEntry("apps-explicit", &registry.AppBundleSpec{
		ScanPaths: []string{filepath.Join(appsDir, "Protected.app")},
		CheckMAS:  true,
	})
	expRes, err := set.appBundle.Scan(context.Background(), explicit)
	if err != nil {
		t.Fatalf("Scan explicit: %v", err)
	}
	if len(expRes.Items) != 0 || !hasDiagnostic(expRes.Diagnostics, CodePathProtected) {
		t.Fatalf("explicit protected bundle = %+v, want path_protected diagnostic", expRes)
	}
}
