package primitives

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/store"
)

const testAppcast = `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>Example App</title>
    <item>
      <title>Old Release</title>
      <sparkle:shortVersionString>1.9.0</sparkle:shortVersionString>
      <sparkle:version>190</sparkle:version>
      <enclosure url="https://example.com/old.zip" sparkle:shortVersionString="1.9.0" sparkle:version="190" length="10" type="application/octet-stream"/>
    </item>
    <item>
      <title>Attr Only</title>
      <enclosure url="https://example.com/attr.zip" sparkle:shortVersionString="2.1.0" sparkle:version="210" length="10" type="application/octet-stream"/>
    </item>
    <item>
      <title>New Release</title>
      <sparkle:shortVersionString>2.3.4</sparkle:shortVersionString>
      <sparkle:version>234</sparkle:version>
      <enclosure url="https://example.com/new.zip" length="123" type="application/octet-stream"/>
      <link>https://example.com/releases/2.3.4</link>
      <pubDate>Mon, 01 Jan 2024 12:00:00 +0000</pubDate>
      <description>Release notes</description>
    </item>
  </channel>
</rss>`

func httpReleaseEntry(id string, spec *registry.HTTPReleaseSpec) registry.Entry {
	return registry.Entry{
		ID:   id,
		Name: "Tool Release",
		Kind: registry.KindUpgrade,
		Primitive: registry.PrimitiveSpec{
			Type:        registry.PrimitiveHTTPRelease,
			HTTPRelease: spec,
		},
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.0.10", "1.0.9", 1},
		{"v1.2.3", "1.2.3", 0},
		{"2.0.0", "1.9.9", 1},
		{"1.0.0-beta.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-beta.1", 1},
		{"1.0.0-beta.2", "1.0.0-beta.10", -1},
		{"1.0.0+build1", "1.0.0+build2", 0},
		{"2024.1", "2023.12", 1},
		{"1.0", "1.0.0", 0},
		{"1.0.0.1", "1.0.0", 1},
		{"", "1.0.0", -1},
		{"1.0.0", "", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestHTTPReleaseSparkleAppcast(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(testAppcast))
	}))
	defer server.Close()

	set, _, _ := newTestSet(t, func(deps *Dependencies) {
		deps.HTTPClient = server.Client()
	})

	spec := &registry.HTTPReleaseSpec{URL: server.URL, Format: "sparkle"}
	check, err := set.CheckRelease(context.Background(), spec, "2.0.0")
	if err != nil {
		t.Fatalf("CheckRelease: %v", err)
	}
	if check.Latest == nil {
		t.Fatal("Latest is nil")
	}
	if check.Latest.Version != "2.3.4" || check.Latest.BuildVersion != "234" {
		t.Errorf("Latest = %+v", check.Latest)
	}
	if check.Latest.DownloadURL != "https://example.com/new.zip" ||
		check.Latest.URL != "https://example.com/releases/2.3.4" ||
		check.Latest.Title != "New Release" ||
		check.Latest.Notes != "Release notes" {
		t.Errorf("Latest metadata = %+v", check.Latest)
	}
	if check.Latest.PublishedAt.IsZero() {
		t.Errorf("PublishedAt not parsed: %+v", check.Latest)
	}
	if !check.UpdateAvailable {
		t.Error("UpdateAvailable = false, want true")
	}

	upToDate, err := set.CheckRelease(context.Background(), spec, "2.3.4")
	if err != nil {
		t.Fatalf("CheckRelease up to date: %v", err)
	}
	if upToDate.UpdateAvailable {
		t.Error("UpdateAvailable = true for the same version")
	}

	// Scan auto-detects the Sparkle feed and reports the latest version.
	entry := httpReleaseEntry("sparkle", &registry.HTTPReleaseSpec{URL: server.URL})
	scan, err := set.httpRelease.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 {
		t.Fatalf("items = %+v, want 1", scan.Items)
	}
	it := scan.Items[0]
	if it.LatestVersion != "2.3.4" || it.CurrentVersion != "" || it.Reason != "latest release" {
		t.Errorf("item = %+v", it)
	}
	if it.Metadata["format"] != "sparkle" || it.Metadata["download_url"] != "https://example.com/new.zip" {
		t.Errorf("metadata = %+v", it.Metadata)
	}
}

func TestHTTPReleaseGitHubReleases(t *testing.T) {
	const releasesJSON = `[
	  {"tag_name":"v9.0.0","draft":true,"assets":[{"name":"tool-darwin-arm64.tar.gz","browser_download_url":"https://example.com/9"}]},
	  {"tag_name":"v8.0.0","prerelease":true,"assets":[{"name":"tool-darwin-arm64.tar.gz","browser_download_url":"https://example.com/8"}]},
	  {"tag_name":"v1.0.0","assets":[{"name":"tool-darwin-arm64.tar.gz","browser_download_url":"https://example.com/1"}]},
	  {"tag_name":"v2.5.0","name":"Release 2.5.0","html_url":"https://example.com/releases/v2.5.0","published_at":"2024-02-03T04:05:06Z","body":"notes",
	   "assets":[
	     {"name":"tool-linux.tar.gz","browser_download_url":"https://example.com/linux"},
	     {"name":"tool-darwin-arm64.tar.gz","browser_download_url":"https://example.com/darwin"}
	   ]}
	]`
	const singleJSON = `{"tag_name":"v2.5.0","html_url":"https://example.com/releases/v2.5.0","assets":[{"name":"tool-darwin-arm64.tar.gz","browser_download_url":"https://example.com/darwin"}]}`

	mux := http.NewServeMux()
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(releasesJSON)) })
	mux.HandleFunc("/single", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(singleJSON)) })
	server := httptest.NewServer(mux)
	defer server.Close()

	set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })

	spec := &registry.HTTPReleaseSpec{URL: server.URL + "/releases", Format: "github", AssetPattern: "tool-darwin-*.tar.gz"}
	check, err := set.CheckRelease(context.Background(), spec, "2.0.0")
	if err != nil {
		t.Fatalf("CheckRelease: %v", err)
	}
	if check.Latest.Version != "v2.5.0" {
		t.Errorf("Latest version = %q, want v2.5.0", check.Latest.Version)
	}
	if check.Latest.DownloadURL != "https://example.com/darwin" || check.Latest.Name != "tool-darwin-arm64.tar.gz" {
		t.Errorf("Latest = %+v", check.Latest)
	}
	if check.Latest.URL != "https://example.com/releases/v2.5.0" || check.Latest.Title != "Release 2.5.0" {
		t.Errorf("Latest url/title = %+v", check.Latest)
	}
	if !check.UpdateAvailable {
		t.Error("UpdateAvailable = false, want true")
	}
	if check.Latest.PublishedAt.IsZero() {
		t.Error("PublishedAt not parsed")
	}

	upToDate, err := set.CheckRelease(context.Background(), spec, "v2.5.0")
	if err != nil {
		t.Fatalf("CheckRelease equal: %v", err)
	}
	if upToDate.UpdateAvailable {
		t.Error("UpdateAvailable = true for the same tag")
	}

	// Single release object, auto-detected as GitHub format.
	single, err := set.CheckRelease(context.Background(), &registry.HTTPReleaseSpec{
		URL:          server.URL + "/single",
		AssetPattern: "tool-darwin-*.tar.gz",
	}, "1.0.0")
	if err != nil {
		t.Fatalf("CheckRelease single: %v", err)
	}
	if single.Latest.Version != "v2.5.0" || single.Latest.Format != "github" {
		t.Errorf("single Latest = %+v", single.Latest)
	}

	// No asset matches the pattern.
	_, err = set.CheckRelease(context.Background(), &registry.HTTPReleaseSpec{
		URL:          server.URL + "/releases",
		Format:       "github",
		AssetPattern: "tool-windows-*.exe",
	}, "1.0.0")
	if !errors.Is(err, ErrNoMatchingRelease) {
		t.Errorf("err = %v, want ErrNoMatchingRelease", err)
	}
}

func TestHTTPReleaseJSONDotPathAndHeaders(t *testing.T) {
	var gotHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-DDUP")
		switch r.URL.Path {
		case "/nested":
			_, _ = w.Write([]byte(`{"data":{"latest":{"version":"3.1.4"}}}`))
		case "/plain":
			_, _ = w.Write([]byte(`{"version":"4.0.0"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })
	spec := &registry.HTTPReleaseSpec{
		URL:              server.URL + "/nested",
		Format:           "json",
		JSONVersionField: "data.latest.version",
		Headers:          map[string]string{"X-DDUP": "test"},
	}
	check, err := set.CheckRelease(context.Background(), spec, "3.1.0")
	if err != nil {
		t.Fatalf("CheckRelease: %v", err)
	}
	if gotHeader != "test" {
		t.Errorf("custom header = %q, want test", gotHeader)
	}
	if check.Latest.Version != "3.1.4" || !check.UpdateAvailable {
		t.Errorf("check = %+v latest=%+v", check, check.Latest)
	}
	if check.Latest.URL != server.URL+"/nested" {
		t.Errorf("source URL = %q", check.Latest.URL)
	}

	// Auto-detected plain JSON with the default version field.
	plain, err := set.CheckRelease(context.Background(), &registry.HTTPReleaseSpec{URL: server.URL + "/plain"}, "")
	if err != nil {
		t.Fatalf("CheckRelease plain: %v", err)
	}
	if plain.Latest.Version != "4.0.0" || plain.Latest.Format != "json" {
		t.Errorf("plain latest = %+v", plain.Latest)
	}

	// Missing configured field is a parse failure.
	_, err = set.CheckRelease(context.Background(), &registry.HTTPReleaseSpec{
		URL:              server.URL + "/plain",
		Format:           "json",
		JSONVersionField: "missing.field",
	}, "")
	if !errors.Is(err, ErrParseFailed) {
		t.Errorf("err = %v, want ErrParseFailed", err)
	}
}

func TestHTTPReleaseStoreCacheTTL(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"version":"2.0.0"}`))
	}))
	defer server.Close()

	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"), store.WithNow(func() time.Time { return clock }))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	set, _, _ := newTestSet(t, func(deps *Dependencies) {
		deps.Store = st
		deps.HTTPClient = server.Client()
	})
	spec := &registry.HTTPReleaseSpec{
		URL:              server.URL,
		Format:           "json",
		JSONVersionField: "version",
		CacheTTLSeconds:  60,
	}
	entry := httpReleaseEntry("cached", spec)

	first, err := set.httpRelease.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan 1: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("hits after first scan = %d, want 1", hits)
	}
	if len(first.Items) != 1 || first.Items[0].LatestVersion != "2.0.0" || first.Items[0].Metadata["cached"] != "false" {
		t.Fatalf("first scan item = %+v", first.Items)
	}

	second, err := set.httpRelease.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan 2: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("cache miss on second scan: hits = %d", hits)
	}
	if len(second.Items) != 1 || second.Items[0].Metadata["cached"] != "true" {
		t.Fatalf("second scan item = %+v", second.Items)
	}

	clock = clock.Add(30 * time.Second)
	third, err := set.httpRelease.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan 3: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 || third.Items[0].Metadata["cached"] != "true" {
		t.Fatalf("within-ttl scan missed cache: hits=%d items=%+v", hits, third.Items)
	}

	clock = clock.Add(31 * time.Second)
	fourth, err := set.httpRelease.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan 4: %v", err)
	}
	if atomic.LoadInt32(&hits) != 2 {
		t.Fatalf("expired cache did not refetch: hits = %d, want 2", hits)
	}
	if fourth.Items[0].Metadata["cached"] != "false" {
		t.Errorf("expired cache item metadata = %+v", fourth.Items[0].Metadata)
	}
}

func TestHTTPReleaseTimeoutAndHTTPErrors(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		var sawDeadline bool
		client := &http.Client{Transport: funcTransport(func(req *http.Request) (*http.Response, error) {
			_, sawDeadline = req.Context().Deadline()
			return nil, context.DeadlineExceeded
		})}
		set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = client })
		entry := httpReleaseEntry("timeout", &registry.HTTPReleaseSpec{
			URL:            "https://example.invalid/release.json",
			Format:         "json",
			TimeoutSeconds: 5,
		})
		res, err := set.httpRelease.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !sawDeadline {
			t.Error("HTTP request did not receive a timeout-bounded context")
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeTimeout) {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("http status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "nope", http.StatusInternalServerError)
		}))
		defer server.Close()
		set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })
		entry := httpReleaseEntry("status", &registry.HTTPReleaseSpec{URL: server.URL, Format: "json"})
		res, err := set.httpRelease.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeHTTPFailed) {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("parse failure", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("<not-a-valid-appcast"))
		}))
		defer server.Close()
		set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })
		entry := httpReleaseEntry("parse", &registry.HTTPReleaseSpec{URL: server.URL, Format: "sparkle"})
		res, err := set.httpRelease.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeParseFailed) {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("response too large", func(t *testing.T) {
		big := strings.Repeat("a", maxResponseBytes+10)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(fmt.Sprintf(`{"version":"1.0.0","pad":"%s"}`, big)))
		}))
		defer server.Close()
		set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })
		entry := httpReleaseEntry("large", &registry.HTTPReleaseSpec{URL: server.URL, Format: "json"})
		res, err := set.httpRelease.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if !res.Skipped || !hasDiagnostic(res.Diagnostics, CodeHTTPTooLarge) {
			t.Fatalf("result = %+v", res)
		}
	})
}

func TestHTTPReleaseCurrentVersionProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"2.0.0"}`))
	}))
	defer server.Close()

	t.Run("version command and regex", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{Stdout: []byte("mytool v1.2.3\n")}, nil
		}}
		set, _, _ := newTestSet(t, func(deps *Dependencies) {
			deps.ExecRunner = runner
			deps.HTTPClient = server.Client()
		})
		entry := httpReleaseEntry("tool", &registry.HTTPReleaseSpec{
			URL:                 server.URL,
			Format:              "json",
			JSONVersionField:    "version",
			VersionCommand:      "mytool --version",
			CurrentVersionArgs:  []string{"--json"},
			CurrentVersionRegex: `v(\d+\.\d+\.\d+)`,
		})
		res, err := set.httpRelease.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(res.Items) != 1 {
			t.Fatalf("items = %+v", res.Items)
		}
		it := res.Items[0]
		if it.CurrentVersion != "1.2.3" || it.LatestVersion != "2.0.0" || !strings.Contains(it.Reason, "update available") {
			t.Errorf("item = %+v", it)
		}
		if it.Metadata["update_available"] != "true" {
			t.Errorf("metadata = %+v", it.Metadata)
		}
		calls := runner.Calls()
		if len(calls) != 1 || calls[0].Name != "mytool" || strings.Join(calls[0].Args, " ") != "--version --json" {
			t.Errorf("calls = %+v", calls)
		}
	})

	t.Run("version probe failure yields diagnostic and unknown update state", func(t *testing.T) {
		runner := &fakeRunner{run: func(ctx context.Context, cmd Command) (ExecOutput, error) {
			return ExecOutput{}, errBoom
		}}
		set, _, _ := newTestSet(t, func(deps *Dependencies) {
			deps.ExecRunner = runner
			deps.HTTPClient = server.Client()
		})
		entry := httpReleaseEntry("tool", &registry.HTTPReleaseSpec{
			URL:              server.URL,
			Format:           "json",
			JSONVersionField: "version",
			VersionCommand:   "mytool --version",
		})
		res, err := set.httpRelease.Scan(context.Background(), entry)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		diag, ok := diagnosticByCode(res.Diagnostics, CodeVersionProbe)
		if !ok || diag.Level != LevelWarn {
			t.Errorf("diagnostics = %+v", res.Diagnostics)
		}
		if len(res.Items) != 1 || res.Items[0].Metadata["update_available"] != "unknown" || res.Items[0].CurrentVersion != "" {
			t.Errorf("items = %+v", res.Items)
		}
	})

	t.Run("shell in version command rejected", func(t *testing.T) {
		set, _, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })
		entry := httpReleaseEntry("tool", &registry.HTTPReleaseSpec{
			URL:            server.URL,
			Format:         "json",
			VersionCommand: "sh -c 'mytool --version'",
		})
		if _, err := set.httpRelease.Scan(context.Background(), entry); !errors.Is(err, ErrShellExecution) {
			t.Errorf("err = %v, want ErrShellExecution", err)
		}
	})
}

func TestHTTPReleaseExecuteNeverMutates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"2.0.0"}`))
	}))
	defer server.Close()

	set, home, _ := newTestSet(t, func(deps *Dependencies) { deps.HTTPClient = server.Client() })
	installPath := filepath.Join(home, "bin", "tool")
	writeTestFile(t, installPath, "original-binary")
	spec := &registry.HTTPReleaseSpec{
		URL:              server.URL,
		Format:           "json",
		JSONVersionField: "version",
		InstallPath:      installPath,
	}
	entry := httpReleaseEntry("tool", spec)
	scan, err := set.httpRelease.Scan(context.Background(), entry)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(scan.Items) != 1 {
		t.Fatalf("items = %+v", scan.Items)
	}
	item := scan.Items[0]
	if item.Target != installPath || item.Metadata["install_path"] != installPath {
		t.Errorf("item target/metadata = %+v / %+v", item, item.Metadata)
	}

	dry, err := set.httpRelease.Execute(context.Background(), entry, scan.Items, ExecuteOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Execute dry run: %v", err)
	}
	if dry.Results[0].Status != StatusDryRun || !strings.Contains(dry.Results[0].Output, "2.0.0") {
		t.Errorf("dry result = %+v", dry.Results[0])
	}

	res, err := set.httpRelease.Execute(context.Background(), entry, scan.Items, ExecuteOptions{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	r := res.Results[0]
	if r.Status != StatusSkipped || r.Action != ActionUpgrade {
		t.Errorf("result = %+v", r)
	}
	if !strings.Contains(r.Output, "2.0.0") {
		t.Errorf("output = %q, should mention latest version", r.Output)
	}
	diag, ok := diagnosticByCode(res.Diagnostics, CodeManualInstall)
	if !ok || diag.Level != LevelInfo {
		t.Errorf("diagnostics = %+v", res.Diagnostics)
	}
	if got := mustRead(t, installPath); got != "original-binary" {
		t.Errorf("install path was mutated: %q", got)
	}
}

func TestHTTPReleaseExecuteCancellationKeepsResult(t *testing.T) {
	set, _, _ := newTestSet(t)
	entry := httpReleaseEntry("rel", &registry.HTTPReleaseSpec{URL: "https://example.invalid/releases.json"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := set.httpRelease.Execute(ctx, entry, []Item{{ID: "x", Title: "x"}}, ExecuteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res == nil {
		t.Fatal("Execute must return a result alongside the cancellation error")
	}
}
