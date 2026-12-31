package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/config"
	"github.com/lidessen/ddup/internal/primitives"
	"github.com/lidessen/ddup/internal/registry"
	"github.com/lidessen/ddup/internal/registry/embedded"
	"github.com/lidessen/ddup/internal/safety"
	"github.com/lidessen/ddup/internal/store"
)

// --- helpers ---------------------------------------------------------------

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func fsEntry(id string, risk registry.Risk, action string, paths ...string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             "Entry " + id,
		Description:      "test entry " + id,
		Kind:             registry.KindCleanup,
		Category:         "test",
		Risk:             risk,
		EnabledByDefault: true,
		Platforms:        []string{"darwin", "linux"},
		Tags:             []string{"test"},
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveFS,
			FS:   &registry.FSSpec{Paths: paths, Action: action},
		},
	}
}

func probeCmdEntry(id string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             "Probe " + id,
		Kind:             registry.KindUpgrade,
		Category:         "test",
		Risk:             registry.RiskSafe,
		EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveCmd,
			Cmd:  &registry.CmdSpec{Probe: &registry.CmdProbeSpec{Command: "tool", Parser: "lines"}},
		},
	}
}

func runCmdEntry(id, command string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             "Run " + id,
		Kind:             registry.KindUpgrade,
		Category:         "test",
		Risk:             registry.RiskSafe,
		EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{
			Type: registry.PrimitiveCmd,
			Cmd:  &registry.CmdSpec{Command: command},
		},
	}
}

func appBundleEntry(id string, detect []string, scanPaths []string, bundleIDs []string) registry.Entry {
	return registry.Entry{
		ID:               id,
		Name:             "Bundle " + id,
		Kind:             registry.KindUpgrade,
		Category:         "test",
		Risk:             registry.RiskSafe,
		EnabledByDefault: true,
		Detect:           registry.DetectSpec{Bundles: detect},
		Primitive: registry.PrimitiveSpec{
			Type:      registry.PrimitiveAppBundle,
			AppBundle: &registry.AppBundleSpec{ScanPaths: scanPaths, BundleIDs: bundleIDs},
		},
	}
}

func withDetect(e registry.Entry, d registry.DetectSpec) registry.Entry {
	e.Detect = d
	return e
}

func withPlatforms(e registry.Entry, platforms ...string) registry.Entry {
	e.Platforms = platforms
	return e
}

func withPatterns(e registry.Entry, patterns ...string) registry.Entry {
	e.Primitive.FS.Patterns = patterns
	return e
}

func writeFile(t *testing.T, path string, size int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
	return path
}

func pathExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err == nil {
		return true
	}
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	t.Fatalf("Lstat(%q): %v", path, err)
	return false
}

func openStore(t *testing.T, home string, clock *testClock) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(home, ".ddup", "state.db"), store.WithNow(clock.Now))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newTestEngine(t *testing.T, opts Options) *Engine {
	t.Helper()
	if opts.HomeDir == "" {
		opts.HomeDir = t.TempDir()
	}
	if opts.OS == "" {
		opts.OS = "darwin"
	}
	if opts.Now == nil {
		opts.Now = newTestClock().Now
	}
	if opts.LookPath == nil {
		opts.LookPath = func(string) (string, error) { return "/usr/bin/true", nil }
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = func(string) (string, bool) { return "", false }
	}
	eng, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return eng
}

func holdLock(t *testing.T, path string) *store.ProcessLock {
	t.Helper()
	lock, err := store.TryAcquireProcessLock(path)
	if err != nil {
		t.Fatalf("TryAcquireProcessLock(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	return lock
}

func ptr[T any](v T) *T { return &v }

type eventRecorder struct {
	mu     sync.Mutex
	events []ProgressEvent
}

func (r *eventRecorder) record(ev ProgressEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *eventRecorder) snapshot() []ProgressEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ProgressEvent(nil), r.events...)
}

func (r *eventRecorder) kinds() []string {
	var out []string
	for _, ev := range r.snapshot() {
		out = append(out, ev.Kind)
	}
	return out
}

// barrierRunner is a fake ExecRunner that tracks in-flight runs and requires
// `parties` runs to be concurrently in flight before any of them proceeds.
type barrierRunner struct {
	mu           sync.Mutex
	cond         *sync.Cond
	parties      int
	count        int
	gen          int
	inFlight     int
	maxInFlight  int
	calls        int
	aborted      bool
	probeOutput  []byte
	probeCommand string
}

func newBarrierRunner(parties int) *barrierRunner {
	r := &barrierRunner{parties: parties, probeOutput: []byte("ok\n"), probeCommand: "tool"}
	r.cond = sync.NewCond(&r.mu)
	return r
}

func (r *barrierRunner) Run(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
	r.mu.Lock()
	r.calls++
	r.inFlight++
	if r.inFlight > r.maxInFlight {
		r.maxInFlight = r.inFlight
	}
	gen := r.gen
	r.count++
	if r.count == r.parties {
		r.count = 0
		r.gen++
		r.cond.Broadcast()
	} else {
		for gen == r.gen && !r.aborted {
			r.cond.Wait()
		}
	}
	r.inFlight--
	aborted := r.aborted
	r.mu.Unlock()
	if aborted {
		return primitives.ExecOutput{}, errors.New("barrier aborted: not enough concurrent runs")
	}
	if cmd.Name == r.probeCommand {
		return primitives.ExecOutput{Stdout: r.probeOutput}, nil
	}
	return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
}

func (r *barrierRunner) abort() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.aborted = true
	r.cond.Broadcast()
}

func (r *barrierRunner) stats() (maxInFlight, calls int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.maxInFlight, r.calls
}

func (r *barrierRunner) watchdog(t *testing.T) {
	t.Helper()
	timer := time.AfterFunc(15*time.Second, r.abort)
	t.Cleanup(func() { timer.Stop() })
}

func auditByEntry(t *testing.T, st *store.Store) map[string][]store.AuditRecord {
	t.Helper()
	records, err := st.QueryAudit(context.Background(), store.AuditFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	out := make(map[string][]store.AuditRecord)
	for _, rec := range records {
		out[rec.EntryID] = append(out[rec.EntryID], rec)
	}
	return out
}

func entryIDs[T any](items []T, id func(T) string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, id(it))
	}
	return out
}

func scanEntryIDs(report *ScanReport) []string {
	return entryIDs(report.Entries, func(es EntryScan) string { return es.Entry.ID })
}

func execEntryIDs(report *ExecuteReport) []string {
	return entryIDs(report.Entries, func(ex EntryExecution) string { return ex.EntryID })
}

func mustScan(t *testing.T, eng *Engine, req ScanRequest) *ScanReport {
	t.Helper()
	report, err := eng.Scan(context.Background(), req)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return report
}

func mustPlan(t *testing.T, eng *Engine, scan *ScanReport, req PlanRequest) *Plan {
	t.Helper()
	plan, err := eng.Plan(scan, req)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return plan
}

func mustExecute(t *testing.T, eng *Engine, plan *Plan, req ExecuteRequest) *ExecuteReport {
	t.Helper()
	report, err := eng.Execute(context.Background(), plan, req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return report
}

// --- 1. end-to-end ---------------------------------------------------------

func TestScanPlanExecuteEndToEnd(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	alpha := filepath.Join(home, "cache", "alpha")
	beta := filepath.Join(home, "cache", "beta")
	writeFile(t, filepath.Join(alpha, "a.bin"), 100)
	writeFile(t, filepath.Join(beta, "b.bin"), 200)

	// Deliberately unsorted: the engine must produce ID-sorted output.
	entries := []registry.Entry{
		fsEntry("cache-beta", registry.RiskSafe, "remove", beta),
		fsEntry("cache-alpha", registry.RiskSafe, "trash", alpha),
	}
	eng := newTestEngine(t, Options{Entries: entries, Store: st, HomeDir: home, Now: clock.Now})

	scan := mustScan(t, eng, ScanRequest{UseCache: true})
	if got, want := scanEntryIDs(scan), []string{"cache-alpha", "cache-beta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("scan order = %v, want %v", got, want)
	}
	if scan.TotalItems != 2 || scan.TotalBytes != 300 {
		t.Fatalf("scan totals = %d items / %d bytes, want 2 / 300", scan.TotalItems, scan.TotalBytes)
	}
	if scan.OS != "darwin" {
		t.Errorf("scan OS = %q, want darwin", scan.OS)
	}
	for _, es := range scan.Entries {
		if es.Status != ScanStatusScanned || es.Cached {
			t.Errorf("entry %s: status=%q cached=%v", es.Entry.ID, es.Status, es.Cached)
		}
		if len(es.Items()) != 1 {
			t.Errorf("entry %s: %d items, want 1", es.Entry.ID, len(es.Items()))
		}
	}

	plan := mustPlan(t, eng, scan, PlanRequest{})
	if plan.DryRun {
		t.Error("plan must not be dry-run by default")
	}
	wantSummary := PlanSummary{
		TotalEntries: 2, ExecutableEntries: 2, BlockedEntries: 0,
		TotalItems: 2, ExecutableItems: 2, BlockedItems: 0, EstimatedBytes: 300,
	}
	if plan.Summary != wantSummary {
		t.Fatalf("plan summary = %+v, want %+v", plan.Summary, wantSummary)
	}
	for _, pe := range plan.Entries {
		if pe.DeletionMode != safety.DeletionTrash {
			t.Errorf("entry %s deletion mode = %q, want trash (Trash-first)", pe.Entry.ID, pe.DeletionMode)
		}
		if !pe.Allowed || pe.RequiresConfirmation {
			t.Errorf("entry %s: allowed=%v requiresConfirmation=%v", pe.Entry.ID, pe.Allowed, pe.RequiresConfirmation)
		}
	}

	report := mustExecute(t, eng, plan, ExecuteRequest{})
	if report.DryRun {
		t.Error("report must not be dry-run")
	}
	if got, want := execEntryIDs(report), []string{"cache-alpha", "cache-beta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("execute order = %v, want %v", got, want)
	}
	if report.BytesReclaimed != 300 {
		t.Errorf("bytes reclaimed = %d, want 300", report.BytesReclaimed)
	}
	if report.AuditRecords != 2 {
		t.Errorf("audit records = %d, want 2", report.AuditRecords)
	}
	for _, ex := range report.Entries {
		if ex.Status != ExecStatusExecuted {
			t.Errorf("entry %s status = %q, want executed", ex.EntryID, ex.Status)
		}
		if len(ex.Results) != 1 || ex.Results[0].Status != primitives.StatusOK {
			t.Errorf("entry %s results = %+v", ex.EntryID, ex.Results)
		}
	}

	// Trash-first: both directories moved to the Trash, including the entry
	// whose descriptor says action: remove.
	trash := filepath.Join(home, ".Trash")
	if pathExists(t, alpha) || pathExists(t, beta) {
		t.Error("source directories still exist after execution")
	}
	if !pathExists(t, filepath.Join(trash, "alpha", "a.bin")) {
		t.Error("alpha was not moved to the Trash")
	}
	if !pathExists(t, filepath.Join(trash, "beta", "b.bin")) {
		t.Error("beta (fs.action: remove) was not moved to the Trash under TrashFirst")
	}

	audit := auditByEntry(t, st)
	for id, wantBytes := range map[string]int64{"cache-alpha": 100, "cache-beta": 200} {
		records := audit[id]
		if len(records) != 1 {
			t.Fatalf("entry %s: %d audit records, want 1", id, len(records))
		}
		rec := records[0]
		if rec.Kind != "cleanup" || rec.Action != primitives.ActionTrash || rec.Risk != "safe" {
			t.Errorf("entry %s audit = %+v", id, rec)
		}
		if rec.Status != primitives.StatusOK || rec.DryRun || rec.Error != "" {
			t.Errorf("entry %s audit status = %+v", id, rec)
		}
		if rec.BytesReclaimed != wantBytes {
			t.Errorf("entry %s bytes = %d, want %d", id, rec.BytesReclaimed, wantBytes)
		}
		var meta map[string]any
		if err := json.Unmarshal([]byte(rec.MetadataJSON), &meta); err != nil {
			t.Fatalf("entry %s metadata %q: %v", id, rec.MetadataJSON, err)
		}
		if trashPath, _ := meta["trash_path"].(string); !strings.HasPrefix(trashPath, trash) {
			t.Errorf("entry %s trash_path = %v, want prefix %q", id, meta["trash_path"], trash)
		}
	}

	// Scan cache invalidation: no stale pre-cleanup state may remain.
	for _, entry := range entries {
		key := eng.scanCacheKey(entry, scan.OS)
		if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
			t.Errorf("entry %s cache after execute: err = %v, want ErrCacheMiss", entry.ID, err)
		}
	}
	rescan := mustScan(t, eng, ScanRequest{UseCache: true})
	if rescan.TotalItems != 0 {
		t.Errorf("rescan items = %d, want 0", rescan.TotalItems)
	}
	for _, es := range rescan.Entries {
		if es.Cached {
			t.Errorf("entry %s served stale cached state after execute", es.Entry.ID)
		}
	}

	// The mutating run released the lock.
	lock := holdLock(t, eng.LockPath())
	if err := lock.Release(); err != nil {
		t.Errorf("Release: %v", err)
	}
}

func TestExecutePermanentDeletionWhenTrashFirstDisabled(t *testing.T) {
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	removeDir := filepath.Join(home, "cache", "remove-me")
	trashDir := filepath.Join(home, "cache", "trash-me")
	writeFile(t, filepath.Join(removeDir, "r.bin"), 10)
	writeFile(t, filepath.Join(trashDir, "t.bin"), 20)

	cfg := config.DefaultConfig()
	cfg.Safety.TrashFirst = false
	entries := []registry.Entry{
		fsEntry("perm-remove", registry.RiskSafe, "remove", removeDir),
		fsEntry("perm-trash", registry.RiskSafe, "trash", trashDir),
	}
	eng := newTestEngine(t, Options{Config: cfg, Entries: entries, Store: st, HomeDir: home, Now: clock.Now})

	scan := mustScan(t, eng, ScanRequest{})
	plan := mustPlan(t, eng, scan, PlanRequest{})
	for _, pe := range plan.Entries {
		if pe.DeletionMode != safety.DeletionPermanent {
			t.Errorf("entry %s deletion mode = %q, want permanent", pe.Entry.ID, pe.DeletionMode)
		}
	}
	report := mustExecute(t, eng, plan, ExecuteRequest{})
	if report.BytesReclaimed != 30 {
		t.Errorf("bytes reclaimed = %d, want 30", report.BytesReclaimed)
	}
	if pathExists(t, removeDir) || pathExists(t, trashDir) {
		t.Error("targets still exist after permanent deletion")
	}
	if pathExists(t, filepath.Join(home, ".Trash")) {
		t.Error("Trash directory was created for permanent deletion")
	}
	audit := auditByEntry(t, st)
	if len(audit) != 2 {
		t.Fatalf("audit entries = %+v, want 2", audit)
	}
	for id := range audit {
		if audit[id][0].Action != primitives.ActionRemove {
			t.Errorf("entry %s audit action = %q, want remove", id, audit[id][0].Action)
		}
	}
}

// --- 2. scan cache ---------------------------------------------------------

func TestScanCacheHitExpiryAndBypass(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	target := filepath.Join(home, "cache", "cached")
	writeFile(t, filepath.Join(target, "one.bin"), 10)

	entry := fsEntry("cached-entry", registry.RiskSafe, "trash", target)
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Store: st, HomeDir: home, Now: clock.Now})
	key := eng.scanCacheKey(entry, "darwin")

	first := mustScan(t, eng, ScanRequest{UseCache: true})
	if first.Entries[0].Cached {
		t.Fatal("first scan must be fresh")
	}
	if first.TotalItems != 1 {
		t.Fatalf("first scan items = %d, want 1", first.TotalItems)
	}
	if _, err := st.GetScanCache(ctx, key); err != nil {
		t.Fatalf("cache entry missing after fresh scan: %v", err)
	}

	// A new file is invisible while the cached payload is fresh.
	writeFile(t, filepath.Join(target, "two.bin"), 20)
	cached := mustScan(t, eng, ScanRequest{UseCache: true})
	if !cached.Entries[0].Cached {
		t.Fatal("second scan must be served from cache")
	}
	if cached.TotalItems != 1 || cached.TotalBytes != 10 {
		t.Fatalf("cached scan = %d items / %d bytes, want 1 / 10", cached.TotalItems, cached.TotalBytes)
	}

	// BypassCache forces a fresh scan and refreshes the cache.
	bypassed := mustScan(t, eng, ScanRequest{UseCache: true, BypassCache: true})
	if bypassed.Entries[0].Cached {
		t.Fatal("BypassCache must not serve cached state")
	}
	if bypassed.TotalItems != 1 || bypassed.TotalBytes != 30 {
		t.Fatalf("bypassed scan = %d items / %d bytes, want 1 / 30", bypassed.TotalItems, bypassed.TotalBytes)
	}
	refreshed := mustScan(t, eng, ScanRequest{UseCache: true})
	if !refreshed.Entries[0].Cached || refreshed.TotalBytes != 30 {
		t.Fatalf("cache was not refreshed by BypassCache: cached=%v bytes=%d", refreshed.Entries[0].Cached, refreshed.TotalBytes)
	}

	// TTL expiry.
	clock.Advance(DefaultCacheTTL + time.Second)
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheExpired) {
		t.Fatalf("expired cache err = %v, want ErrCacheExpired", err)
	}
	writeFile(t, filepath.Join(target, "three.bin"), 5)
	expired := mustScan(t, eng, ScanRequest{UseCache: true})
	if expired.Entries[0].Cached {
		t.Fatal("expired cache must not be served")
	}
	if expired.TotalBytes != 35 {
		t.Fatalf("post-expiry scan bytes = %d, want 35", expired.TotalBytes)
	}

	// Custom TTL: a one-second entry expires after two seconds.
	clock.Advance(DefaultCacheTTL + time.Second)
	short := mustScan(t, eng, ScanRequest{UseCache: true, CacheTTL: time.Second})
	if short.Entries[0].Cached {
		t.Fatal("expired cache must not be served")
	}
	writeFile(t, filepath.Join(target, "four.bin"), 1)
	clock.Advance(2 * time.Second)
	afterShort := mustScan(t, eng, ScanRequest{UseCache: true, CacheTTL: time.Second})
	if afterShort.Entries[0].Cached || afterShort.TotalBytes != 36 {
		t.Fatalf("short TTL not honoured: cached=%v bytes=%d", afterShort.Entries[0].Cached, afterShort.TotalBytes)
	}

	// Without UseCache nothing is read from or written to the cache.
	if err := st.InvalidateScanCache(ctx, key); err != nil {
		t.Fatalf("InvalidateScanCache: %v", err)
	}
	stale := mustScan(t, eng, ScanRequest{})
	if stale.Entries[0].Cached || stale.TotalBytes != 36 {
		t.Errorf("scan without UseCache: cached=%v bytes=%d", stale.Entries[0].Cached, stale.TotalBytes)
	}
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Errorf("cache after non-cached scan: err = %v, want ErrCacheMiss", err)
	}

	// An engine without a store scans normally.
	noStore := newTestEngine(t, Options{Entries: []registry.Entry{entry}, HomeDir: home, Now: clock.Now})
	if report := mustScan(t, noStore, ScanRequest{UseCache: true}); report.Entries[0].Cached {
		t.Error("engine without store must never report cached results")
	}
}

func TestScanCacheKeyDiscriminators(t *testing.T) {
	home := t.TempDir()
	other := t.TempDir()
	entry := fsEntry("keyed", registry.RiskSafe, "trash", filepath.Join(home, "cache"))
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, HomeDir: home})
	otherHome := newTestEngine(t, Options{Entries: []registry.Entry{entry}, HomeDir: other})

	base := eng.scanCacheKey(entry, "darwin")
	if base != eng.scanCacheKey(entry, "darwin") {
		t.Error("cache key must be stable for identical inputs")
	}
	if base == eng.scanCacheKey(entry, "linux") {
		t.Error("cache key must include the platform")
	}
	if base == otherHome.scanCacheKey(entry, "darwin") {
		t.Error("cache key must include the home directory")
	}
	changed := entry
	changed.Primitive.FS = &registry.FSSpec{Paths: []string{filepath.Join(home, "other")}, Action: "trash"}
	if base == eng.scanCacheKey(changed, "darwin") {
		t.Error("cache key must include the primitive spec")
	}
	renamed := entry
	renamed.Name = "Renamed"
	if base != eng.scanCacheKey(renamed, "darwin") {
		t.Error("cache key must not depend on display-only fields")
	}
	if !strings.HasPrefix(base, "engine.scan:v1:keyed:") {
		t.Errorf("cache key %q must be namespaced and identify the entry", base)
	}
}

func TestScanCacheUnusablePayloadIsDiscarded(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	target := filepath.Join(home, "cache", "poisoned")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	entry := fsEntry("poisoned", registry.RiskSafe, "trash", target)
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Store: st, HomeDir: home, Now: clock.Now})

	key := eng.scanCacheKey(entry, "darwin")
	if err := st.PutScanCache(ctx, key, []byte(`{"entry_id":"poisoned","items":"not-an-array"}`), time.Minute); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	report := mustScan(t, eng, ScanRequest{UseCache: true})
	es := report.Entries[0]
	if es.Cached || es.Status != ScanStatusScanned || len(es.Items()) != 1 || es.Result.TotalBytes != 10 {
		t.Fatalf("poisoned cache must be discarded: %+v", es)
	}
	if len(es.Diagnostics) != 1 || es.Diagnostics[0].Code != CodeScanCacheReadFailed {
		t.Fatalf("diagnostics = %+v, want one %s", es.Diagnostics, CodeScanCacheReadFailed)
	}
}

// --- 3. bounded concurrency ------------------------------------------------

func TestRunBoundedLimitsInFlight(t *testing.T) {
	for _, tc := range []struct{ limit, parties, n int }{
		{limit: 1, parties: 1, n: 8},
		{limit: 4, parties: 4, n: 32},
	} {
		runner := newBarrierRunner(tc.parties)
		runner.watchdog(t)

		var mu sync.Mutex
		visited := make(map[int]int)
		err := runBounded(context.Background(), tc.limit, tc.n, func(_ context.Context, i int) {
			if _, runErr := runner.Run(context.Background(), primitives.Command{Name: "work"}); runErr != nil {
				t.Errorf("task %d: %v", i, runErr)
			}
			mu.Lock()
			visited[i]++
			mu.Unlock()
		})
		if err != nil {
			t.Fatalf("runBounded: %v", err)
		}
		maxInFlight, calls := runner.stats()
		if maxInFlight != tc.limit {
			t.Errorf("limit %d: max in-flight = %d, want %d", tc.limit, maxInFlight, tc.limit)
		}
		if calls != tc.n || len(visited) != tc.n {
			t.Errorf("limit %d: ran %d tasks over %d indices, want %d", tc.limit, calls, len(visited), tc.n)
		}
		for i, count := range visited {
			if count != 1 {
				t.Errorf("index %d ran %d times", i, count)
			}
		}
	}
}

func TestRunBoundedStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// With a single worker the cancellation sequence is deterministic: the
	// first task cancels, and no later task may start.
	const limit, n = 1, 50
	var mu sync.Mutex
	ran := 0
	err := runBounded(ctx, limit, n, func(_ context.Context, i int) {
		mu.Lock()
		ran++
		mu.Unlock()
		if i == 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if ran != 1 {
		t.Fatalf("ran %d tasks after cancellation, want exactly 1", ran)
	}
}

func TestConcurrencyResolution(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Safety.MaxConcurrency = 2
	eng := newTestEngine(t, Options{Config: cfg, Entries: []registry.Entry{}})
	for _, tc := range []struct {
		requested, def, want int
	}{
		{0, 4, 2},  // default falls back to configured maximum
		{0, 1, 1},  // mutating default
		{1, 4, 1},  // explicit
		{8, 1, 2},  // capped at configured maximum
		{-3, 1, 1}, // invalid request falls back to default
	} {
		if got := eng.concurrency(tc.requested, tc.def); got != tc.want {
			t.Errorf("concurrency(%d, %d) = %d, want %d", tc.requested, tc.def, got, tc.want)
		}
	}
	zero := &config.Config{}
	unlimited := newTestEngine(t, Options{Config: zero, Entries: []registry.Entry{}})
	if got := unlimited.concurrency(0, 0); got != config.DefaultMaxConcurrency {
		t.Errorf("zero-value config concurrency = %d, want %d", got, config.DefaultMaxConcurrency)
	}
}

func TestScanBoundedConcurrency(t *testing.T) {
	home := t.TempDir()
	ids := []string{"probe-f", "probe-a", "probe-e", "probe-b", "probe-d", "probe-c"}
	for _, tc := range []struct{ limit, parties int }{
		{limit: 1, parties: 1},
		{limit: 2, parties: 2},
		{limit: 3, parties: 3},
	} {
		runner := newBarrierRunner(tc.parties)
		runner.watchdog(t)
		set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner})
		if err != nil {
			t.Fatalf("NewSet: %v", err)
		}
		entries := make([]registry.Entry, 0, len(ids))
		for _, id := range ids {
			entries = append(entries, probeCmdEntry(id))
		}
		eng := newTestEngine(t, Options{Entries: entries, Primitives: set, HomeDir: home})

		report := mustScan(t, eng, ScanRequest{MaxConcurrency: tc.limit})
		for _, es := range report.Entries {
			if es.Status != ScanStatusScanned {
				t.Fatalf("limit %d: entry %s status %q (%s)", tc.limit, es.Entry.ID, es.Status, es.Error)
			}
		}
		want := append([]string(nil), ids...)
		sort.Strings(want)
		if got := scanEntryIDs(report); !reflect.DeepEqual(got, want) {
			t.Errorf("limit %d: order = %v, want %v", tc.limit, got, want)
		}
		maxInFlight, calls := runner.stats()
		if maxInFlight != tc.limit {
			t.Errorf("limit %d: max in-flight = %d, want %d", tc.limit, maxInFlight, tc.limit)
		}
		if calls != len(ids) {
			t.Errorf("limit %d: %d probe runs, want %d", tc.limit, calls, len(ids))
		}
	}
}

func TestExecuteConcurrencyDefaultsToSerial(t *testing.T) {
	home := t.TempDir()
	ids := []string{"run-d", "run-a", "run-c", "run-b"}
	entries := make([]registry.Entry, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, runCmdEntry(id, "tool"))
	}

	t.Run("mutating default is serial", func(t *testing.T) {
		runner := newBarrierRunner(1)
		runner.watchdog(t)
		set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner})
		if err != nil {
			t.Fatalf("NewSet: %v", err)
		}
		eng := newTestEngine(t, Options{Entries: entries, Primitives: set, HomeDir: home})
		scan := mustScan(t, eng, ScanRequest{})
		plan := mustPlan(t, eng, scan, PlanRequest{})
		report := mustExecute(t, eng, plan, ExecuteRequest{})
		if maxInFlight, calls := runner.stats(); maxInFlight != 1 || calls != len(ids) {
			t.Fatalf("max in-flight = %d, calls = %d, want 1 and %d", maxInFlight, calls, len(ids))
		}
		want := append([]string(nil), ids...)
		sort.Strings(want)
		if got := execEntryIDs(report); !reflect.DeepEqual(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
		for _, ex := range report.Entries {
			if ex.Status != ExecStatusExecuted {
				t.Errorf("entry %s status = %q", ex.EntryID, ex.Status)
			}
		}
	})

	t.Run("explicit concurrency is honoured", func(t *testing.T) {
		runner := newBarrierRunner(2)
		runner.watchdog(t)
		set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner})
		if err != nil {
			t.Fatalf("NewSet: %v", err)
		}
		eng := newTestEngine(t, Options{Entries: entries, Primitives: set, HomeDir: home})
		scan := mustScan(t, eng, ScanRequest{})
		plan := mustPlan(t, eng, scan, PlanRequest{})
		report := mustExecute(t, eng, plan, ExecuteRequest{MaxConcurrency: 2})
		if maxInFlight, _ := runner.stats(); maxInFlight != 2 {
			t.Fatalf("max in-flight = %d, want 2", maxInFlight)
		}
		want := append([]string(nil), ids...)
		sort.Strings(want)
		if got := execEntryIDs(report); !reflect.DeepEqual(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
	})
}

// --- 4. progress events ----------------------------------------------------

func TestScanProgressEvents(t *testing.T) {
	home := t.TempDir()
	clock := newTestClock()
	alpha := filepath.Join(home, "cache", "alpha")
	beta := filepath.Join(home, "cache", "beta")
	writeFile(t, filepath.Join(alpha, "one.bin"), 10)
	writeFile(t, filepath.Join(beta, "two.bin"), 20)

	entries := []registry.Entry{
		fsEntry("alpha", registry.RiskSafe, "trash", alpha),
		fsEntry("beta", registry.RiskSafe, "trash", beta),
		withDetect(fsEntry("gamma", registry.RiskSafe, "trash", filepath.Join(home, "cache", "gamma")),
			registry.DetectSpec{Binaries: []string{"missing-tool"}}),
	}
	eng := newTestEngine(t, Options{
		Entries: entries,
		HomeDir: home,
		Now:     clock.Now,
		LookPath: func(name string) (string, error) {
			return "", fmt.Errorf("not found: %s", name)
		},
	})

	rec := &eventRecorder{}
	report := mustScan(t, eng, ScanRequest{MaxConcurrency: 1, OnProgress: rec.record})
	if gamma, _ := report.Entry("gamma"); gamma.Status != ScanStatusSkipped {
		t.Fatalf("gamma status = %q, want skipped", gamma.Status)
	}
	events := rec.snapshot()

	type step struct {
		kind, entryID string
		completed     int
		bytes         int64
	}
	want := []step{
		{ProgressStarted, "", 0, 0},
		{ProgressEntryStarted, "alpha", 0, 0},
		{ProgressEntryCompleted, "alpha", 1, 10},
		{ProgressEntryStarted, "beta", 1, 0},
		{ProgressEntryCompleted, "beta", 2, 20},
		{ProgressEntryStarted, "gamma", 2, 0},
		{ProgressEntrySkipped, "gamma", 3, 0},
		{ProgressCompleted, "", 3, 0},
	}
	if len(events) != len(want) {
		t.Fatalf("got %d events %v, want %d", len(events), rec.kinds(), len(want))
	}
	for i, w := range want {
		ev := events[i]
		if ev.Kind != w.kind || ev.EntryID != w.entryID || ev.Completed != w.completed || ev.Bytes != w.bytes {
			t.Errorf("event %d = %+v, want %+v", i, ev, w)
		}
		if ev.Phase != PhaseScan || ev.Total != 3 {
			t.Errorf("event %d phase/total = %q/%d", i, ev.Phase, ev.Total)
		}
		if !ev.Timestamp.Equal(clock.Now()) {
			t.Errorf("event %d timestamp = %v, want %v", i, ev.Timestamp, clock.Now())
		}
	}
	if events[2].EntryName != "Entry alpha" {
		t.Errorf("entry name = %q", events[2].EntryName)
	}
	if !strings.Contains(events[6].Message, "missing-tool") {
		t.Errorf("skip event message = %q", events[6].Message)
	}
	if events[7].Message != "" {
		t.Errorf("completed message = %q, want empty", events[7].Message)
	}

	// Cached flag is surfaced on completion events.
	st := openStore(t, home, clock)
	cachedEngine := newTestEngine(t, Options{
		Entries: entries,
		Store:   st,
		HomeDir: home,
		Now:     clock.Now,
		LookPath: func(name string) (string, error) {
			return "", fmt.Errorf("not found: %s", name)
		},
	})
	mustScan(t, cachedEngine, ScanRequest{UseCache: true})
	rec2 := &eventRecorder{}
	mustScan(t, cachedEngine, ScanRequest{UseCache: true, MaxConcurrency: 1, OnProgress: rec2.record})
	for _, ev := range rec2.snapshot() {
		if ev.Kind == ProgressEntryCompleted && !ev.Cached {
			t.Errorf("entry %s completion must report Cached", ev.EntryID)
		}
	}

	// Thread safety and invariants under concurrency.
	rec3 := &eventRecorder{}
	mustScan(t, eng, ScanRequest{MaxConcurrency: 3, OnProgress: rec3.record})
	assertProgressInvariants(t, rec3.snapshot(), 3, PhaseScan)
}

func TestExecuteProgressEvents(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	eng := newTestEngine(t, Options{
		Entries: []registry.Entry{fsEntry("alpha", registry.RiskSafe, "trash", target)},
		HomeDir: home,
	})
	scan := mustScan(t, eng, ScanRequest{})
	plan := mustPlan(t, eng, scan, PlanRequest{})

	rec := &eventRecorder{}
	report := mustExecute(t, eng, plan, ExecuteRequest{OnProgress: rec.record})
	want := []string{ProgressStarted, ProgressEntryStarted, ProgressEntryCompleted, ProgressCompleted}
	if got := rec.kinds(); !reflect.DeepEqual(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	events := rec.snapshot()
	if events[2].Phase != PhaseExecute || events[2].EntryID != "alpha" || events[2].Bytes != 10 || events[2].Completed != 1 || events[2].Total != 1 {
		t.Errorf("completion event = %+v", events[2])
	}
	if report.Entries[0].Status != ExecStatusExecuted {
		t.Errorf("status = %q", report.Entries[0].Status)
	}

	dryRec := &eventRecorder{}
	mustExecute(t, eng, plan, ExecuteRequest{DryRun: true, OnProgress: dryRec.record})
	dryEvents := dryRec.snapshot()
	if len(dryEvents) != 4 || dryEvents[2].Message != "dry run" || dryEvents[2].Bytes != 10 {
		t.Errorf("dry-run events = %+v", dryEvents)
	}
}

func assertProgressInvariants(t *testing.T, events []ProgressEvent, total int, phase string) {
	t.Helper()
	if len(events) < 3 {
		t.Fatalf("too few events: %v", events)
	}
	if events[0].Kind != ProgressStarted || events[len(events)-1].Kind != ProgressCompleted {
		t.Fatalf("first/last events = %q/%q", events[0].Kind, events[len(events)-1].Kind)
	}
	started := map[string]bool{}
	terminals := 0
	lastCompleted := 0
	for _, ev := range events {
		if ev.Phase != phase || ev.Total != total {
			t.Fatalf("event %+v: phase/total mismatch", ev)
		}
		switch ev.Kind {
		case ProgressEntryStarted:
			if started[ev.EntryID] {
				t.Fatalf("entry %s started twice", ev.EntryID)
			}
			started[ev.EntryID] = true
		case ProgressEntryCompleted, ProgressEntrySkipped, ProgressEntryFailed:
			if !started[ev.EntryID] {
				t.Fatalf("terminal event for %s before entry_started", ev.EntryID)
			}
			terminals++
			if ev.Completed != terminals {
				t.Fatalf("terminal event %d reports Completed=%d", terminals, ev.Completed)
			}
			lastCompleted = ev.Completed
		}
		if ev.Completed < lastCompleted {
			t.Fatalf("Completed went backwards: %d after %d", ev.Completed, lastCompleted)
		}
		lastCompleted = ev.Completed
	}
	if terminals != total {
		t.Fatalf("%d terminal events, want %d", terminals, total)
	}
	if events[len(events)-1].Completed != total {
		t.Fatalf("completed event Completed = %d, want %d", events[len(events)-1].Completed, total)
	}
}

// --- 5. dry-run guarantees -------------------------------------------------

func TestExecuteDryRunGuarantees(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	entry := fsEntry("alpha", registry.RiskSafe, "trash", target)
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Store: st, HomeDir: home, Now: clock.Now})

	scan := mustScan(t, eng, ScanRequest{UseCache: true})
	plan := mustPlan(t, eng, scan, PlanRequest{})
	key := eng.scanCacheKey(entry, scan.OS)
	if _, err := st.GetScanCache(ctx, key); err != nil {
		t.Fatalf("scan cache not populated: %v", err)
	}

	// A held lock proves dry-run never contends for the mutating lock.
	held := holdLock(t, eng.LockPath())

	rec := &eventRecorder{}
	report, err := eng.Execute(ctx, plan, ExecuteRequest{DryRun: true, OnProgress: rec.record})
	if err != nil {
		t.Fatalf("dry-run Execute with held lock: %v", err)
	}
	if !report.DryRun {
		t.Error("report must be marked dry-run")
	}
	if report.BytesReclaimed != 0 || report.AuditRecords != 1 {
		t.Errorf("dry-run report = %+v", report)
	}
	ex := report.Entries[0]
	if ex.Status != ExecStatusDryRun || ex.EstimatedBytes != 10 || len(ex.Results) != 1 || ex.Results[0].Status != primitives.StatusDryRun {
		t.Errorf("dry-run entry = %+v", ex)
	}
	if !pathExists(t, filepath.Join(target, "one.bin")) {
		t.Error("dry-run mutated the filesystem")
	}
	if pathExists(t, filepath.Join(home, ".Trash")) {
		t.Error("dry-run created the Trash directory")
	}
	if got := rec.kinds(); !reflect.DeepEqual(got, []string{ProgressStarted, ProgressEntryStarted, ProgressEntryCompleted, ProgressCompleted}) {
		t.Errorf("dry-run progress = %v", got)
	}

	// Dry-run does not invalidate the scan cache.
	if _, err := st.GetScanCache(ctx, key); err != nil {
		t.Errorf("dry-run invalidated the scan cache: %v", err)
	}

	// Audit records are persisted with DryRun: true.
	audit := auditByEntry(t, st)
	if len(audit["alpha"]) != 1 {
		t.Fatalf("audit records = %+v", audit)
	}
	rec0 := audit["alpha"][0]
	if !rec0.DryRun || rec0.Status != primitives.StatusDryRun || rec0.BytesReclaimed != 0 {
		t.Errorf("dry-run audit record = %+v", rec0)
	}

	// A dry-run plan can never be executed mutating, even without req.DryRun.
	dryPlan := mustPlan(t, eng, scan, PlanRequest{DryRun: true})
	if !dryPlan.DryRun {
		t.Fatal("plan must carry the dry-run stamp")
	}
	dryReport := mustExecute(t, eng, dryPlan, ExecuteRequest{})
	if !dryReport.DryRun || dryReport.Entries[0].Status != ExecStatusDryRun {
		t.Errorf("dry-run plan report = %+v", dryReport)
	}
	if !pathExists(t, filepath.Join(target, "one.bin")) {
		t.Error("dry-run plan mutated the filesystem")
	}

	// The held lock is untouched and still blocks mutating runs.
	if _, err := eng.Execute(ctx, plan, ExecuteRequest{}); !errors.Is(err, store.ErrLockHeld) {
		t.Fatalf("mutating Execute with held lock: err = %v, want ErrLockHeld", err)
	}
	if err := held.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if !pathExists(t, filepath.Join(target, "one.bin")) {
		t.Error("target disappeared after blocked run")
	}
}

// --- 6. risk policy & confirmation guardrails ------------------------------

func TestRiskPolicyAndConfirmationGuardrails(t *testing.T) {
	type fixture struct {
		eng     *Engine
		st      *store.Store
		home    string
		danger  string
		caution string
	}
	newFixture := func(t *testing.T, allowDestructive bool) fixture {
		t.Helper()
		home := t.TempDir()
		clock := newTestClock()
		st := openStore(t, home, clock)
		danger := filepath.Join(home, "cache", "danger")
		caution := filepath.Join(home, "cache", "caution")
		writeFile(t, filepath.Join(danger, "d.bin"), 10)
		writeFile(t, filepath.Join(caution, "c.bin"), 20)
		cfg := config.DefaultConfig()
		cfg.Safety.AllowDestructive = allowDestructive
		entries := []registry.Entry{
			fsEntry("danger-zone", registry.RiskDestructive, "trash", danger),
			fsEntry("caution-zone", registry.RiskCaution, "trash", caution),
		}
		eng := newTestEngine(t, Options{Config: cfg, Entries: entries, Store: st, HomeDir: home, Now: clock.Now})
		return fixture{eng: eng, st: st, home: home, danger: danger, caution: caution}
	}

	t.Run("policy disallows destructive", func(t *testing.T) {
		f := newFixture(t, false)
		scan := mustScan(t, f.eng, ScanRequest{})
		plan := mustPlan(t, f.eng, scan, PlanRequest{})

		danger, ok := plan.Entry("danger-zone")
		if !ok || danger.Allowed || !strings.Contains(danger.BlockedReason, "allow_destructive") {
			t.Fatalf("planned destructive entry = %+v", danger)
		}
		if !danger.RequiresConfirmation || danger.Confirmed {
			t.Errorf("destructive confirmation flags = %+v", danger)
		}
		if danger.DeletionMode != safety.DeletionTrash {
			t.Errorf("deletion mode = %q", danger.DeletionMode)
		}
		caution, _ := plan.Entry("caution-zone")
		if !caution.Allowed || !caution.RequiresConfirmation || caution.Confirmed {
			t.Errorf("planned caution entry = %+v", caution)
		}
		want := PlanSummary{TotalEntries: 2, ExecutableEntries: 1, BlockedEntries: 1, TotalItems: 2, ExecutableItems: 1, BlockedItems: 1, EstimatedBytes: 20}
		if plan.Summary != want {
			t.Fatalf("summary = %+v, want %+v", plan.Summary, want)
		}

		report := mustExecute(t, f.eng, plan, ExecuteRequest{})
		byID := map[string]EntryExecution{}
		for _, ex := range report.Entries {
			byID[ex.EntryID] = ex
		}
		if byID["danger-zone"].Status != ExecStatusBlocked || !strings.Contains(byID["danger-zone"].Reason, "allow_destructive") {
			t.Errorf("destructive execution = %+v", byID["danger-zone"])
		}
		if byID["caution-zone"].Status != ExecStatusExecuted {
			t.Errorf("caution execution = %+v", byID["caution-zone"])
		}
		if !pathExists(t, filepath.Join(f.danger, "d.bin")) {
			t.Error("blocked destructive entry mutated its target")
		}
		if pathExists(t, filepath.Join(f.caution, "c.bin")) {
			t.Error("allowed caution entry did not run")
		}
		audit := auditByEntry(t, f.st)
		if len(audit["danger-zone"]) != 1 || audit["danger-zone"][0].Status != primitives.StatusBlocked || audit["danger-zone"][0].Risk != "destructive" {
			t.Errorf("blocked audit record = %+v", audit["danger-zone"])
		}
		if len(audit["caution-zone"]) != 1 || audit["caution-zone"][0].Status != primitives.StatusOK {
			t.Errorf("caution audit record = %+v", audit["caution-zone"])
		}
	})

	t.Run("tampered plan cannot bypass policy", func(t *testing.T) {
		f := newFixture(t, false)
		scan := mustScan(t, f.eng, ScanRequest{})
		plan := mustPlan(t, f.eng, scan, PlanRequest{EntryIDs: []string{"danger-zone"}})

		// Hand-crafted "allowed" plan with a downgraded risk and a swapped
		// target: Execute must ignore all of it.
		plan.Entries[0].Allowed = true
		plan.Entries[0].BlockedReason = ""
		plan.Entries[0].Confirmed = true
		plan.Entries[0].Items[0].Blocked = false
		plan.Entries[0].Entry.Risk = registry.RiskSafe
		plan.Entries[0].Entry.Primitive.FS.Paths = []string{f.caution}

		report := mustExecute(t, f.eng, plan, ExecuteRequest{Force: true})
		if len(report.Entries) != 1 || report.Entries[0].Status != ExecStatusBlocked {
			t.Fatalf("tampered plan execution = %+v", report.Entries)
		}
		if !pathExists(t, filepath.Join(f.danger, "d.bin")) || !pathExists(t, filepath.Join(f.caution, "c.bin")) {
			t.Error("tampered plan mutated the filesystem")
		}
		audit := auditByEntry(t, f.st)
		if len(audit["danger-zone"]) != 1 || audit["danger-zone"][0].Status != primitives.StatusBlocked || audit["danger-zone"][0].Risk != "destructive" {
			t.Errorf("audit record = %+v", audit["danger-zone"])
		}
		if len(audit["caution-zone"]) != 0 {
			t.Errorf("tampered target was executed: %+v", audit["caution-zone"])
		}
	})

	t.Run("policy allows but confirmation missing", func(t *testing.T) {
		f := newFixture(t, true)
		scan := mustScan(t, f.eng, ScanRequest{})
		plan := mustPlan(t, f.eng, scan, PlanRequest{EntryIDs: []string{"danger-zone"}})
		danger, _ := plan.Entry("danger-zone")
		if danger.Allowed || !strings.Contains(danger.BlockedReason, "confirmation") {
			t.Fatalf("planned destructive entry = %+v", danger)
		}
		report := mustExecute(t, f.eng, plan, ExecuteRequest{Force: true})
		if report.Entries[0].Status != ExecStatusBlocked {
			t.Fatalf("execution = %+v", report.Entries[0])
		}
		if !pathExists(t, filepath.Join(f.danger, "d.bin")) {
			t.Error("unconfirmed destructive entry mutated its target")
		}
	})

	t.Run("policy allows and user confirms", func(t *testing.T) {
		f := newFixture(t, true)
		scan := mustScan(t, f.eng, ScanRequest{})
		plan := mustPlan(t, f.eng, scan, PlanRequest{EntryIDs: []string{"danger-zone"}, ConfirmDestructive: true})
		danger, _ := plan.Entry("danger-zone")
		if !danger.Allowed || !danger.Confirmed {
			t.Fatalf("planned destructive entry = %+v", danger)
		}

		// Execute re-checks: a confirmed plan is not enough without the
		// request's own confirmation.
		blocked := mustExecute(t, f.eng, plan, ExecuteRequest{})
		if blocked.Entries[0].Status != ExecStatusBlocked || !pathExists(t, filepath.Join(f.danger, "d.bin")) {
			t.Fatalf("unconfirmed execute = %+v", blocked.Entries[0])
		}

		report := mustExecute(t, f.eng, plan, ExecuteRequest{ConfirmDestructive: true})
		if report.Entries[0].Status != ExecStatusExecuted {
			t.Fatalf("confirmed execute = %+v", report.Entries[0])
		}
		if pathExists(t, f.danger) {
			t.Error("confirmed destructive entry did not run")
		}
		if !pathExists(t, filepath.Join(f.home, ".Trash", "danger", "d.bin")) {
			t.Error("destructive target was not moved to the Trash")
		}
	})

	t.Run("per-entry confirmation", func(t *testing.T) {
		f := newFixture(t, true)
		scan := mustScan(t, f.eng, ScanRequest{})
		plan := mustPlan(t, f.eng, scan, PlanRequest{EntryIDs: []string{"danger-zone"}})

		wrong := mustExecute(t, f.eng, plan, ExecuteRequest{ConfirmedEntryIDs: []string{"caution-zone"}})
		if wrong.Entries[0].Status != ExecStatusBlocked {
			t.Fatalf("wrong confirmation executed: %+v", wrong.Entries[0])
		}
		right := mustExecute(t, f.eng, plan, ExecuteRequest{ConfirmedEntryIDs: []string{"danger-zone"}})
		if right.Entries[0].Status != ExecStatusExecuted {
			t.Fatalf("per-entry confirmation did not execute: %+v", right.Entries[0])
		}
	})

	t.Run("caution confirmation can be required", func(t *testing.T) {
		f := newFixture(t, false)
		scan := mustScan(t, f.eng, ScanRequest{})
		plan := mustPlan(t, f.eng, scan, PlanRequest{EntryIDs: []string{"caution-zone"}, RequireCautionConfirmation: true})
		caution, _ := plan.Entry("caution-zone")
		if caution.Allowed || !strings.Contains(caution.BlockedReason, "confirmation") {
			t.Fatalf("planned caution entry = %+v", caution)
		}
		blocked := mustExecute(t, f.eng, plan, ExecuteRequest{RequireCautionConfirmation: true})
		if blocked.Entries[0].Status != ExecStatusBlocked || !pathExists(t, filepath.Join(f.caution, "c.bin")) {
			t.Fatalf("unconfirmed caution execute = %+v", blocked.Entries[0])
		}
		allowed := mustExecute(t, f.eng, plan, ExecuteRequest{RequireCautionConfirmation: true, ConfirmCaution: true})
		if allowed.Entries[0].Status != ExecStatusExecuted || pathExists(t, f.caution) {
			t.Fatalf("confirmed caution execute = %+v", allowed.Entries[0])
		}
	})

	t.Run("trash first overrides fs action remove", func(t *testing.T) {
		home := t.TempDir()
		target := filepath.Join(home, "cache", "danger")
		writeFile(t, filepath.Join(target, "d.bin"), 10)
		cfg := config.DefaultConfig()
		cfg.Safety.AllowDestructive = true
		cfg.Safety.TrashFirst = true
		eng := newTestEngine(t, Options{
			Config:  cfg,
			Entries: []registry.Entry{fsEntry("danger-remove", registry.RiskDestructive, "remove", target)},
			HomeDir: home,
		})
		scan := mustScan(t, eng, ScanRequest{})
		plan := mustPlan(t, eng, scan, PlanRequest{ConfirmDestructive: true})
		if plan.Entries[0].DeletionMode != safety.DeletionTrash {
			t.Fatalf("deletion mode = %q, want trash", plan.Entries[0].DeletionMode)
		}
		report := mustExecute(t, eng, plan, ExecuteRequest{ConfirmDestructive: true})
		if report.Entries[0].Results[0].Action != primitives.ActionTrash {
			t.Fatalf("action = %q, want trash", report.Entries[0].Results[0].Action)
		}
		if pathExists(t, target) {
			t.Error("target still exists")
		}
		if !pathExists(t, filepath.Join(home, ".Trash", "danger", "d.bin")) {
			t.Error("target was not moved to the Trash")
		}
	})
}

// --- 7. lock contention ----------------------------------------------------

func TestExecuteLockContentionFailsFast(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	eng := newTestEngine(t, Options{
		Entries: []registry.Entry{fsEntry("alpha", registry.RiskSafe, "trash", target)},
		Store:   st,
		HomeDir: home,
		Now:     clock.Now,
	})
	if want := store.LockPathForDB(st.Path()); eng.LockPath() != want {
		t.Fatalf("lock path = %q, want %q", eng.LockPath(), want)
	}

	scan := mustScan(t, eng, ScanRequest{})
	plan := mustPlan(t, eng, scan, PlanRequest{})

	held := holdLock(t, eng.LockPath())

	started := time.Now()
	report, err := eng.Execute(ctx, plan, ExecuteRequest{})
	if err == nil {
		t.Fatal("mutating Execute must fail while the lock is held")
	}
	if report != nil {
		t.Errorf("report = %+v, want nil on lock contention", report)
	}
	if !errors.Is(err, store.ErrLockHeld) {
		t.Fatalf("err = %v, want store.ErrLockHeld", err)
	}
	var lockErr *LockHeldError
	if !errors.As(err, &lockErr) {
		t.Fatalf("err = %v, want *LockHeldError", err)
	}
	if !lockErr.OwnerKnown || lockErr.Owner.PID != os.Getpid() {
		t.Errorf("owner metadata = %+v", lockErr.Owner)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("pid %d", os.Getpid())) {
		t.Errorf("error %q must name the owner pid", err)
	}
	unknownOwner := &LockHeldError{Path: "/tmp/state.lock"}
	if !errors.Is(unknownOwner, store.ErrLockHeld) || !strings.Contains(unknownOwner.Error(), "/tmp/state.lock") {
		t.Errorf("owner-less error = %q", unknownOwner)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("Execute took %s; contention must fail fast", elapsed)
	}

	// Scan and dry-run Execute are unaffected by the held lock.
	mustScan(t, eng, ScanRequest{})
	dry := mustExecute(t, eng, plan, ExecuteRequest{DryRun: true})
	if !dry.DryRun || dry.Entries[0].Status != ExecStatusDryRun {
		t.Errorf("dry-run under contention = %+v", dry)
	}
	if !pathExists(t, filepath.Join(target, "one.bin")) {
		t.Error("target was mutated while the lock was held")
	}

	if err := held.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	ok := mustExecute(t, eng, plan, ExecuteRequest{})
	if ok.Entries[0].Status != ExecStatusExecuted {
		t.Fatalf("execute after release = %+v", ok.Entries[0])
	}
	// The run released the lock again.
	after := holdLock(t, eng.LockPath())
	if err := after.Release(); err != nil {
		t.Errorf("Release: %v", err)
	}
}

func TestExecuteHoldsLockDuringMutatingRun(t *testing.T) {
	home := t.TempDir()
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if _, err := store.TryAcquireProcessLock(lockPathOf(home)); !errors.Is(err, store.ErrLockHeld) {
			return primitives.ExecOutput{}, fmt.Errorf("second lock acquisition: err = %v, want ErrLockHeld", err)
		}
		return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
	}}
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	eng := newTestEngine(t, Options{
		Entries:    []registry.Entry{runCmdEntry("runner", "tool")},
		Primitives: set,
		HomeDir:    home,
		LockPath:   lockPathOf(home),
	})
	scan := mustScan(t, eng, ScanRequest{})
	plan := mustPlan(t, eng, scan, PlanRequest{})
	report := mustExecute(t, eng, plan, ExecuteRequest{})
	if report.Entries[0].Status != ExecStatusExecuted {
		t.Fatalf("entry = %+v", report.Entries[0])
	}
}

func lockPathOf(home string) string { return filepath.Join(home, ".ddup", "state.lock") }

type probeRunner struct {
	run func(context.Context, primitives.Command) (primitives.ExecOutput, error)
}

func (r *probeRunner) Run(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
	return r.run(ctx, cmd)
}

// --- 8. detect preconditions ----------------------------------------------

func TestDetectPreconditions(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, "cache")
	writeFile(t, filepath.Join(cache, "present", "p.bin"), 10)

	apps := filepath.Join(home, "Applications")
	writeTestBundle(t, filepath.Join(apps, "Present.app"), "com.example.present", "Present")

	entries := []registry.Entry{
		withDetect(fsEntry("needs-binary", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{Binaries: []string{"missing-tool"}}),
		withDetect(fsEntry("needs-path", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{Paths: []string{filepath.Join(home, "missing")}}),
		withDetect(fsEntry("needs-env", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{Env: []string{"DDUP_TEST_MISSING"}}),
		withDetect(fsEntry("needs-empty-env", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{Env: []string{"DDUP_TEST_EMPTY"}}),
		withDetect(fsEntry("needs-all-binaries", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{Binaries: []string{"present-tool", "missing-tool"}}),
		withPlatforms(fsEntry("darwin-only", registry.RiskSafe, "trash", cache), "darwin"),
		withDetect(fsEntry("any-path", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{Paths: []string{filepath.Join(home, "missing"), filepath.Join(cache, "present")}}),
		withDetect(fsEntry("all-satisfied", registry.RiskSafe, "trash", cache),
			registry.DetectSpec{
				Binaries: []string{"present-tool"},
				Paths:    []string{filepath.Join(cache, "present")},
				Env:      []string{"DDUP_TEST_PRESENT"},
			}),
		appBundleEntry("bundle-present", []string{"com.example.present"}, []string{apps}, []string{"com.example.present"}),
		appBundleEntry("bundle-missing", []string{"com.example.absent"}, []string{apps}, nil),
		appBundleEntry("bundle-any", []string{"com.example.absent", "com.example.present"}, []string{apps}, nil),
	}
	eng := newTestEngine(t, Options{
		Entries: entries,
		HomeDir: home,
		OS:      "linux",
		LookPath: func(name string) (string, error) {
			if name == "present-tool" {
				return "/usr/bin/present-tool", nil
			}
			return "", fmt.Errorf("not found: %s", name)
		},
		LookupEnv: func(name string) (string, bool) {
			switch name {
			case "DDUP_TEST_PRESENT":
				return "1", true
			case "DDUP_TEST_EMPTY":
				return "", true
			default:
				return "", false
			}
		},
	})

	report := mustScan(t, eng, ScanRequest{})
	if len(report.Entries) != len(entries) {
		t.Fatalf("report has %d entries, want %d", len(report.Entries), len(entries))
	}

	wantSkipped := map[string]string{
		"needs-binary":       "missing-tool",
		"needs-path":         "none of the required paths exist",
		"needs-env":          "DDUP_TEST_MISSING",
		"needs-empty-env":    "DDUP_TEST_EMPTY",
		"needs-all-binaries": "missing-tool",
		"darwin-only":        "platform mismatch",
		"bundle-missing":     "com.example.absent",
	}
	wantScanned := []string{"all-satisfied", "any-path", "bundle-any", "bundle-present"}

	for id, fragment := range wantSkipped {
		es, ok := report.Entry(id)
		if !ok {
			t.Errorf("entry %s missing from report", id)
			continue
		}
		if es.Status != ScanStatusSkipped {
			t.Errorf("entry %s status = %q (%s), want skipped", id, es.Status, es.Error)
			continue
		}
		if !strings.Contains(es.SkipReason, fragment) {
			t.Errorf("entry %s skip reason = %q, want it to mention %q", id, es.SkipReason, fragment)
		}
		if es.Result != nil {
			t.Errorf("entry %s must not carry a scan result", id)
		}
	}
	for _, id := range wantScanned {
		es, ok := report.Entry(id)
		if !ok {
			t.Errorf("entry %s missing from report", id)
			continue
		}
		if es.Status != ScanStatusScanned {
			t.Errorf("entry %s status = %q (%s/%s), want scanned", id, es.Status, es.SkipReason, es.Error)
		}
	}

	// A single unmet precondition never fails the whole scan.
	if report.TotalItems == 0 {
		t.Error("scan produced no items at all")
	}
}

func writeTestBundle(t *testing.T, bundlePath, bundleID, name string) {
	t.Helper()
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key>
  <string>%s</string>
  <key>CFBundleName</key>
  <string>%s</string>
  <key>CFBundleShortVersionString</key>
  <string>1.0.0</string>
</dict>
</plist>
`, bundleID, name)
	plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", filepath.Dir(plistPath), err)
	}
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		t.Fatalf("WriteFile(Info.plist): %v", err)
	}
}

// --- 9. default wiring -----------------------------------------------------

func TestNewDefaultsWiring(t *testing.T) {
	home := t.TempDir()
	builtins, err := embedded.BuiltinEntries()
	if err != nil {
		t.Fatalf("BuiltinEntries: %v", err)
	}
	if len(builtins) != 85 {
		t.Fatalf("embedded built-ins = %d, want 85", len(builtins))
	}
	builtinIDs := map[string]bool{}
	for _, b := range builtins {
		builtinIDs[b.ID] = true
	}
	for _, id := range []string{"homebrew-cache", "go-build-cache"} {
		if !builtinIDs[id] {
			t.Fatalf("built-in %q not found", id)
		}
	}

	customDir := filepath.Join(home, "cache", "custom")
	writeFile(t, filepath.Join(customDir, "c.bin"), 10)
	keepDir := filepath.Join(home, "keep")
	writeFile(t, filepath.Join(keepDir, "k.bin"), 10)

	cfg := config.DefaultConfig()
	cfg.Overrides = map[string]registry.Override{
		"homebrew-cache": {Enabled: ptr(false)},
		"go-build-cache": {Risk: ptr(registry.RiskCaution)},
	}
	cfg.Entries = []registry.Entry{
		fsEntry("custom-cache", registry.RiskSafe, "trash", customDir),
		fsEntry("custom-protected", registry.RiskSafe, "trash", keepDir),
	}
	cfg.Safety.ExtraProtectedPaths = []string{keepDir}

	eng, err := New(Options{Config: cfg, HomeDir: home, OS: "darwin"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	entries := eng.Entries()
	if len(entries) != len(builtins)+len(cfg.Entries) {
		t.Fatalf("entries = %d, want %d", len(entries), len(builtins)+len(cfg.Entries))
	}
	if !sort.SliceIsSorted(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID }) {
		t.Error("entries must be sorted by ID")
	}
	brew, ok := eng.Entry("homebrew-cache")
	if !ok || brew.EnabledByDefault {
		t.Errorf("override not applied: %+v", brew)
	}
	if brew.Source != registry.SourceBuiltin {
		t.Errorf("source = %q, want builtin", brew.Source)
	}
	goCache, _ := eng.Entry("go-build-cache")
	if goCache.Risk != registry.RiskCaution {
		t.Errorf("risk override = %q, want caution", goCache.Risk)
	}
	custom, ok := eng.Entry("custom-cache")
	if !ok || custom.Source != registry.SourceCustom {
		t.Errorf("custom entry = %+v", custom)
	}
	if want := filepath.Join(home, ".ddup", "state.lock"); eng.LockPath() != want {
		t.Errorf("default lock path = %q, want %q", eng.LockPath(), want)
	}
	if eng.Policy() != (safety.Policy{AllowDestructive: false, TrashFirst: true}) {
		t.Errorf("policy = %+v", eng.Policy())
	}

	// Default guard + primitives: the custom entry scans and plans.
	scan := mustScan(t, eng, ScanRequest{EntryIDs: []string{"custom-cache", "custom-protected"}})
	customScan, _ := scan.Entry("custom-cache")
	if customScan.Status != ScanStatusScanned || len(customScan.Items()) != 1 || customScan.Items()[0].Bytes != 10 {
		t.Errorf("custom entry scan = %+v", customScan)
	}
	protected, _ := scan.Entry("custom-protected")
	if protected.Status != ScanStatusScanned || len(protected.Items()) != 0 {
		t.Errorf("protected entry scan = %+v", protected)
	}
	foundProtected := false
	for _, d := range protected.Result.Diagnostics {
		if d.Code == primitives.CodePathProtected {
			foundProtected = true
		}
	}
	if !foundProtected {
		t.Errorf("extra_protected_paths not enforced: %+v", protected.Result.Diagnostics)
	}

	// Disabled entries stay disabled unless explicitly included.
	if _, err := eng.Scan(context.Background(), ScanRequest{EntryIDs: []string{"homebrew-cache"}}); !errors.Is(err, ErrEntryDisabled) {
		t.Errorf("disabled entry err = %v, want ErrEntryDisabled", err)
	}
	if _, err := eng.Scan(context.Background(), ScanRequest{EntryIDs: []string{"homebrew-cache"}, IncludeDisabled: true}); err != nil {
		t.Errorf("IncludeDisabled scan: %v", err)
	}

	// Returned entries are isolated copies.
	customIdx := -1
	for i, e := range entries {
		if e.ID == "custom-cache" {
			customIdx = i
		}
	}
	if customIdx < 0 {
		t.Fatal("custom-cache missing from Entries()")
	}
	entries[customIdx].Platforms[0] = "tampered"
	entries[customIdx].Primitive.FS.Paths[0] = "/tampered"
	entries[customIdx].Tags[0] = "tampered"
	if again, _ := eng.Entry("custom-cache"); again.Platforms[0] == "tampered" ||
		again.Primitive.FS.Paths[0] == "/tampered" || again.Tags[0] == "tampered" {
		t.Error("Entries()/Entry() must return isolated copies")
	}

	// Invalid injected entries fail loudly.
	if _, err := New(Options{Entries: []registry.Entry{{ID: "Not Kebab"}}, HomeDir: home}); err == nil {
		t.Error("New must reject invalid injected entries")
	}
	// Unknown overrides fail loudly.
	bad := config.DefaultConfig()
	bad.Overrides = map[string]registry.Override{"nope": {Enabled: ptr(false)}}
	if _, err := New(Options{Config: bad, HomeDir: home}); err == nil {
		t.Error("New must reject overrides for unknown built-ins")
	}
	// Nil config yields defaults.
	def, err := New(Options{HomeDir: home})
	if err != nil {
		t.Fatalf("New with nil config: %v", err)
	}
	if len(def.Entries()) != len(builtins) || !def.Policy().TrashFirst {
		t.Errorf("nil-config engine = %d entries, policy %+v", len(def.Entries()), def.Policy())
	}
}

// --- selection, planning and plan validation ------------------------------

func TestScanSelectionFilters(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, "cache")
	entries := []registry.Entry{
		func() registry.Entry {
			e := fsEntry("alpha", registry.RiskSafe, "trash", cache)
			e.Category = "dev"
			e.Tags = []string{"cache", "go"}
			return e
		}(),
		func() registry.Entry {
			e := fsEntry("beta", registry.RiskSafe, "trash", cache)
			e.Category = "system"
			e.Tags = []string{"cache"}
			return e
		}(),
		func() registry.Entry {
			e := fsEntry("gamma", registry.RiskSafe, "trash", cache)
			e.Kind = registry.KindUpgrade
			e.Category = "dev"
			e.EnabledByDefault = false
			return e
		}(),
	}
	eng := newTestEngine(t, Options{Entries: entries, HomeDir: home})

	for _, tc := range []struct {
		name string
		req  ScanRequest
		want []string
	}{
		{"all enabled", ScanRequest{}, []string{"alpha", "beta"}},
		{"include disabled", ScanRequest{IncludeDisabled: true}, []string{"alpha", "beta", "gamma"}},
		{"kind", ScanRequest{Kind: registry.KindUpgrade, IncludeDisabled: true}, []string{"gamma"}},
		{"category", ScanRequest{Categories: []string{"dev"}}, []string{"alpha"}},
		{"tags any", ScanRequest{Tags: []string{"go", "unknown"}}, []string{"alpha"}},
		{"entry ids", ScanRequest{EntryIDs: []string{"beta"}}, []string{"beta"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := mustScan(t, eng, tc.req)
			if got := scanEntryIDs(report); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("entries = %v, want %v", got, tc.want)
			}
		})
	}

	if _, err := eng.Scan(context.Background(), ScanRequest{EntryIDs: []string{"nope"}}); !errors.Is(err, ErrUnknownEntry) {
		t.Errorf("unknown entry err = %v, want ErrUnknownEntry", err)
	}
	if _, err := eng.Scan(context.Background(), ScanRequest{EntryIDs: []string{"alpha", "alpha"}}); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("duplicate entry err = %v, want ErrInvalidFilter", err)
	}
	if _, err := eng.Scan(context.Background(), ScanRequest{Kind: registry.Kind("bogus")}); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("invalid kind err = %v, want ErrInvalidFilter", err)
	}
	if _, err := eng.Scan(context.Background(), ScanRequest{}); err != nil {
		t.Errorf("Scan: %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.Scan(cancelled, ScanRequest{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled scan err = %v, want context.Canceled", err)
	}
}

func TestPlanFilteringAndPurity(t *testing.T) {
	home := t.TempDir()
	clock := newTestClock()
	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	writeFile(t, filepath.Join(target, "two.bin"), 20)
	other := filepath.Join(home, "cache", "beta")
	writeFile(t, filepath.Join(other, "b.bin"), 30)

	entries := []registry.Entry{
		withPatterns(fsEntry("alpha", registry.RiskSafe, "trash", target), "*.bin"),
		fsEntry("beta", registry.RiskSafe, "trash", other),
	}
	eng := newTestEngine(t, Options{Entries: entries, HomeDir: home, Now: clock.Now})
	scan := mustScan(t, eng, ScanRequest{})
	before := fmt.Sprintf("%+v", scan.Entries)

	plan := mustPlan(t, eng, scan, PlanRequest{})
	if got, want := entryIDs(plan.Entries, func(pe PlannedEntry) string { return pe.Entry.ID }), []string{"alpha", "beta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plan order = %v, want %v", got, want)
	}
	again := mustPlan(t, eng, scan, PlanRequest{})
	if !reflect.DeepEqual(plan, again) {
		t.Error("Plan must be deterministic")
	}
	if got := fmt.Sprintf("%+v", scan.Entries); got != before {
		t.Error("Plan must not mutate the scan report")
	}

	// EntryIDs.
	only := mustPlan(t, eng, scan, PlanRequest{EntryIDs: []string{"beta"}})
	if len(only.Entries) != 1 || only.Entries[0].Entry.ID != "beta" {
		t.Errorf("entry filter = %+v", only.Entries)
	}
	if _, err := eng.Plan(scan, PlanRequest{EntryIDs: []string{"nope"}}); !errors.Is(err, ErrUnknownEntry) {
		t.Errorf("unknown entry err = %v, want ErrUnknownEntry", err)
	}

	// ItemIDs.
	first := filepath.Join(target, "one.bin")
	subset := mustPlan(t, eng, scan, PlanRequest{ItemIDs: map[string][]string{"alpha": {first}}})
	alpha, _ := subset.Entry("alpha")
	if len(alpha.Items) != 2 {
		t.Fatalf("alpha items = %d, want both listed for preview", len(alpha.Items))
	}
	if len(alpha.ExecutableItems()) != 1 || alpha.ExecutableItems()[0].ID != first {
		t.Errorf("executable items = %+v", alpha.ExecutableItems())
	}
	if subset.Summary.TotalItems != 2 || subset.Summary.ExecutableItems != 2 || subset.Summary.EstimatedBytes != 40 {
		t.Errorf("subset summary = %+v", subset.Summary)
	}
	none := mustPlan(t, eng, scan, PlanRequest{ItemIDs: map[string][]string{"alpha": {}}})
	alphaNone, _ := none.Entry("alpha")
	if len(alphaNone.ExecutableItems()) != 0 || alphaNone.EstimatedBytes != 0 {
		t.Errorf("empty selection = %+v", alphaNone)
	}
	if _, err := eng.Plan(scan, PlanRequest{ItemIDs: map[string][]string{"alpha": {"nope"}}}); !errors.Is(err, ErrUnknownItem) {
		t.Errorf("unknown item err = %v, want ErrUnknownItem", err)
	}
	if _, err := eng.Plan(scan, PlanRequest{ItemIDs: map[string][]string{"nope": {"x"}}}); !errors.Is(err, ErrUnknownEntry) {
		t.Errorf("unknown entry in ItemIDs err = %v, want ErrUnknownEntry", err)
	}
	if _, err := eng.Plan(nil, PlanRequest{}); !errors.Is(err, ErrNilScanReport) {
		t.Errorf("nil scan err = %v, want ErrNilScanReport", err)
	}

	// Entries without items are not planned.
	empty := &ScanReport{Entries: []EntryScan{
		{Entry: entries[0], Status: ScanStatusScanned, Result: &primitives.ScanResult{EntryID: "alpha"}},
		{Entry: entries[1], Status: ScanStatusSkipped, SkipReason: "nope"},
	}}
	if p := mustPlan(t, eng, empty, PlanRequest{}); len(p.Entries) != 0 {
		t.Errorf("planned entries = %+v, want none", p.Entries)
	}
}

func TestPlanBlockedItemsRequireForce(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, target, 10)
	entry := fsEntry("alpha", registry.RiskSafe, "trash", filepath.Dir(target))
	// A file item below the root is only something Scan would produce with
	// selectors, so the descriptor selects everything under the cache dir.
	entry.Primitive.FS.Patterns = []string{"*"}
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, HomeDir: home})

	item := primitives.Item{
		ID:          target,
		Title:       "alpha",
		Target:      target,
		Kind:        registry.KindCleanup,
		Bytes:       10,
		Blocked:     true,
		BlockReason: "worktree has uncommitted changes",
	}
	scan := &ScanReport{Entries: []EntryScan{{
		Entry:  entry,
		Status: ScanStatusScanned,
		Result: &primitives.ScanResult{EntryID: entry.ID, Items: []primitives.Item{item}, TotalBytes: 10},
	}}}

	omitted := mustPlan(t, eng, scan, PlanRequest{})
	if len(omitted.Entries) != 1 || len(omitted.Entries[0].Items) != 0 {
		t.Fatalf("blocked item must be omitted by default: %+v", omitted.Entries)
	}
	included := mustPlan(t, eng, scan, PlanRequest{IncludeBlocked: true})
	pi := included.Entries[0].Items[0]
	if !pi.Blocked || pi.Executable() || pi.BlockReason != item.BlockReason {
		t.Fatalf("included blocked item = %+v", pi)
	}
	if included.Summary.BlockedItems != 1 || included.Summary.ExecutableItems != 0 {
		t.Errorf("summary = %+v", included.Summary)
	}
	forced := mustPlan(t, eng, scan, PlanRequest{Force: true})
	fp := forced.Entries[0].Items[0]
	if fp.Blocked || !fp.Forced || !fp.Executable() {
		t.Fatalf("forced item = %+v", fp)
	}
	if forced.Summary.ExecutableItems != 1 || forced.Summary.EstimatedBytes != 10 {
		t.Errorf("forced summary = %+v", forced.Summary)
	}

	// Execute keeps scan-blocked items blocked unless Force is requested,
	// even if the plan's own Blocked flag was tampered with.
	tampered := mustPlan(t, eng, scan, PlanRequest{IncludeBlocked: true})
	tampered.Entries[0].Items[0].Blocked = false
	report := mustExecute(t, eng, tampered, ExecuteRequest{})
	if report.Entries[0].Status != ExecStatusSkipped || len(report.Entries[0].Results) != 0 {
		t.Fatalf("blocked execute = %+v", report.Entries[0])
	}
	if !pathExists(t, target) {
		t.Error("blocked item was executed")
	}

	forcedReport := mustExecute(t, eng, tampered, ExecuteRequest{Force: true})
	if forcedReport.Entries[0].Status != ExecStatusExecuted || pathExists(t, target) {
		t.Fatalf("forced execute = %+v", forcedReport.Entries[0])
	}
}

func TestExecuteValidatesPlan(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	entry := fsEntry("alpha", registry.RiskSafe, "trash", filepath.Join(home, "cache"))
	writeFile(t, filepath.Join(home, "cache", "one.bin"), 10)
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, HomeDir: home})
	scan := mustScan(t, eng, ScanRequest{})
	plan := mustPlan(t, eng, scan, PlanRequest{})
	if len(plan.Entries) != 1 {
		t.Fatalf("plan entries = %+v, want 1", plan.Entries)
	}

	if _, err := eng.Execute(ctx, nil, ExecuteRequest{}); !errors.Is(err, ErrNilPlan) {
		t.Errorf("nil plan err = %v, want ErrNilPlan", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := eng.Execute(cancelled, plan, ExecuteRequest{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled execute err = %v, want context.Canceled", err)
	}

	unknown := mustPlan(t, eng, scan, PlanRequest{})
	unknown.Entries[0].Entry.ID = "ghost"
	if _, err := eng.Execute(ctx, unknown, ExecuteRequest{}); !errors.Is(err, ErrUnknownEntry) {
		t.Errorf("unknown entry err = %v, want ErrUnknownEntry", err)
	}

	duplicate := mustPlan(t, eng, scan, PlanRequest{})
	duplicate.Entries = append(duplicate.Entries, duplicate.Entries[0])
	if _, err := eng.Execute(ctx, duplicate, ExecuteRequest{}); !errors.Is(err, ErrInvalidPlan) {
		t.Errorf("duplicate entry err = %v, want ErrInvalidPlan", err)
	}

	// An entry with nothing selected is skipped without touching the lock or
	// the store.
	empty := mustPlan(t, eng, scan, PlanRequest{ItemIDs: map[string][]string{"alpha": {}}})
	report := mustExecute(t, eng, empty, ExecuteRequest{})
	if report.Entries[0].Status != ExecStatusSkipped || report.AuditRecords != 0 {
		t.Errorf("empty selection report = %+v", report)
	}
}

func TestExecuteAuditFailureStopsRun(t *testing.T) {
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	first := filepath.Join(home, "cache", "a-first")
	second := filepath.Join(home, "cache", "b-second")
	writeFile(t, filepath.Join(first, "f.bin"), 10)
	writeFile(t, filepath.Join(second, "s.bin"), 20)

	entries := []registry.Entry{
		fsEntry("a-first", registry.RiskSafe, "trash", first),
		fsEntry("b-second", registry.RiskSafe, "trash", second),
	}
	eng := newTestEngine(t, Options{Entries: entries, Store: st, HomeDir: home, Now: clock.Now})
	scan := mustScan(t, eng, ScanRequest{})
	plan := mustPlan(t, eng, scan, PlanRequest{})

	// Make audit persistence fail before the run starts.
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	report, err := eng.Execute(context.Background(), plan, ExecuteRequest{})
	if err == nil {
		t.Fatal("audit failure must be surfaced as an error")
	}
	if !strings.Contains(err.Error(), "audit") {
		t.Errorf("err = %v, want it to mention the audit log", err)
	}
	if report == nil || len(report.Problems) == 0 {
		t.Fatalf("report problems = %+v", report)
	}
	sawAuditProblem := false
	for _, p := range report.Problems {
		if p.Stage == StageAudit {
			sawAuditProblem = true
		}
	}
	if !sawAuditProblem {
		t.Fatalf("report problems = %+v, want an audit problem", report.Problems)
	}
	if report.AuditRecords != 0 {
		t.Errorf("audit records = %d, want 0", report.AuditRecords)
	}
	byID := map[string]EntryExecution{}
	for _, ex := range report.Entries {
		byID[ex.EntryID] = ex
	}
	if byID["a-first"].Status != ExecStatusExecuted {
		t.Errorf("first entry = %+v", byID["a-first"])
	}
	if byID["b-second"].Status != ExecStatusAborted || !strings.Contains(byID["b-second"].Reason, "audit") {
		t.Errorf("second entry = %+v, want aborted after audit failure", byID["b-second"])
	}
	if !pathExists(t, filepath.Join(second, "s.bin")) {
		t.Error("second entry was executed despite the audit failure")
	}
	if pathExists(t, first) {
		t.Error("first entry was not executed before the audit failure")
	}
}

func TestExecuteEntryFailureIsReportedAsData(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)
	runner := newBarrierRunner(1)
	runner.watchdog(t)
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}

	// A probe-only cmd entry scans fine but has no run command, so the
	// primitive fails the whole entry at execution time.
	entry := probeCmdEntry("probe-only")
	eng := newTestEngine(t, Options{
		Entries:    []registry.Entry{entry},
		Primitives: set,
		Store:      st,
		HomeDir:    home,
		Now:        clock.Now,
	})
	scan := mustScan(t, eng, ScanRequest{})
	if es, _ := scan.Entry("probe-only"); es.Status != ScanStatusScanned || len(es.Items()) != 1 {
		t.Fatalf("scan = %+v", es)
	}
	plan := mustPlan(t, eng, scan, PlanRequest{})

	rec := &eventRecorder{}
	report, err := eng.Execute(ctx, plan, ExecuteRequest{OnProgress: rec.record})
	if err != nil {
		t.Fatalf("entry failure must be data, not an error: %v", err)
	}
	ex, ok := report.Entry("probe-only")
	if !ok || ex.Status != ExecStatusFailed || ex.Error == "" {
		t.Fatalf("entry = %+v", ex)
	}
	if report.BytesReclaimed != 0 || report.AuditRecords != 1 || len(report.Problems) != 0 {
		t.Errorf("report = %+v", report)
	}
	if got := rec.kinds(); !reflect.DeepEqual(got, []string{ProgressStarted, ProgressEntryStarted, ProgressEntryFailed, ProgressCompleted}) {
		t.Errorf("progress = %v", got)
	}
	audit := auditByEntry(t, st)
	if len(audit["probe-only"]) != 1 {
		t.Fatalf("audit = %+v", audit)
	}
	rec0 := audit["probe-only"][0]
	if rec0.Status != primitives.StatusFailed || rec0.Action != primitives.ActionRun || rec0.Kind != "upgrade" ||
		rec0.Target != "probe-only" || rec0.Error == "" || rec0.DryRun {
		t.Errorf("audit record = %+v", rec0)
	}

	// The lock is released even though the entry failed.
	lock := holdLock(t, eng.LockPath())
	if err := lock.Release(); err != nil {
		t.Errorf("Release: %v", err)
	}
}

func TestIntendedActionLabels(t *testing.T) {
	fs := fsEntry("fs", registry.RiskSafe, "remove", "/tmp/x")
	git := func(command string) registry.Entry {
		return registry.Entry{Primitive: registry.PrimitiveSpec{
			Type:        registry.PrimitiveGitWorktree,
			GitWorktree: &registry.GitWorktreeSpec{Paths: []string{"/tmp/repo"}, Command: command},
		}}
	}
	bundle := registry.Entry{Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveAppBundle}}
	release := registry.Entry{Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveHTTPRelease}}

	for _, tc := range []struct {
		name  string
		entry registry.Entry
		item  primitives.Item
		mode  safety.DeletionMode
		want  string
	}{
		{"fs trash mode overrides descriptor", fs, primitives.Item{}, safety.DeletionTrash, primitives.ActionTrash},
		{"fs permanent mode", fs, primitives.Item{}, safety.DeletionPermanent, primitives.ActionRemove},
		{"git prune", git("prune"), primitives.Item{}, safety.DeletionTrash, primitives.ActionWorktreePrune},
		{"git remove", git("remove"), primitives.Item{}, safety.DeletionTrash, primitives.ActionWorktreeRemove},
		{"git remove-and-prune", git("remove-and-prune"), primitives.Item{}, safety.DeletionTrash, primitives.ActionWorktreeRemoveAndPrune},
		{"cmd", runCmdEntry("cmd", "tool"), primitives.Item{}, safety.DeletionTrash, primitives.ActionRun},
		{"bundle cache item", bundle, primitives.Item{Metadata: map[string]string{"action": "trash"}}, safety.DeletionTrash, primitives.ActionTrash},
		{"bundle app item", bundle, primitives.Item{}, safety.DeletionTrash, primitives.ActionUpgrade},
		{"http release", release, primitives.Item{}, safety.DeletionTrash, primitives.ActionUpgrade},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := intendedAction(tc.entry, tc.item, tc.mode); got != tc.want {
				t.Errorf("intendedAction = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExecuteBlocksTamperedTargetsOutsideScope(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	alpha := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(alpha, "a.bin"), 10)
	outsider := filepath.Join(home, "elsewhere", "secret.txt")
	writeFile(t, outsider, 10)
	appCache := filepath.Join(home, "cache", "app")
	writeFile(t, filepath.Join(appCache, "c.bin"), 10)
	appOutsider := filepath.Join(home, "elsewhere", "other.txt")
	writeFile(t, appOutsider, 10)
	gitOutsider := filepath.Join(home, "elsewhere", "wt")
	writeFile(t, filepath.Join(gitOutsider, "keep.txt"), 10)
	gitRepo := filepath.Join(home, "elsewhere", "repo")
	writeFile(t, filepath.Join(gitRepo, "keep.txt"), 10)

	entries := []registry.Entry{
		fsEntry("alpha", registry.RiskSafe, "trash", alpha),
		{
			ID: "bundle", Name: "Bundle", Kind: registry.KindUpgrade, Category: "test",
			Risk: registry.RiskSafe, EnabledByDefault: true,
			Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveAppBundle, AppBundle: &registry.AppBundleSpec{
				BundleIDs: []string{"com.example.app"},
				ScanPaths: []string{filepath.Join(home, "Applications")},
				Caches:    []string{appCache},
			}},
		},
		{
			ID: "worktrees", Name: "Worktrees", Kind: registry.KindCleanup, Category: "test",
			Risk: registry.RiskSafe, EnabledByDefault: true,
			Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveGitWorktree, GitWorktree: &registry.GitWorktreeSpec{
				Paths:   []string{filepath.Join(home, "workspaces")},
				Command: "remove-and-prune",
			}},
		},
	}
	eng := newTestEngine(t, Options{Entries: entries, Store: st, HomeDir: home, Now: clock.Now})

	scan := mustScan(t, eng, ScanRequest{EntryIDs: []string{"alpha", "bundle"}})
	gitItem := primitives.Item{
		ID: gitOutsider, Title: "wt", Target: gitOutsider, Kind: registry.KindCleanup,
		Metadata: map[string]string{"repo": gitRepo, "head": "deadbeef"},
	}
	scan.Entries = append(scan.Entries, EntryScan{
		Entry:  entries[2],
		Status: ScanStatusScanned,
		Result: &primitives.ScanResult{EntryID: "worktrees", Items: []primitives.Item{gitItem}},
	})
	plan := mustPlan(t, eng, scan, PlanRequest{})

	// Swap every planned target for an unrelated, unprotected path outside the
	// descriptor's configured scope.
	swapped := map[string]string{"alpha": outsider, "bundle": appOutsider}
	for i := range plan.Entries {
		pe := &plan.Entries[i]
		if target, ok := swapped[pe.Entry.ID]; ok {
			pe.Items[0].Item.Target = target
			pe.Items[0].Item.ID = target
		}
	}

	report := mustExecute(t, eng, plan, ExecuteRequest{})
	if len(report.Entries) != 3 {
		t.Fatalf("report entries = %d, want 3", len(report.Entries))
	}
	for _, ex := range report.Entries {
		if len(ex.Results) != 1 {
			t.Fatalf("entry %s results = %+v", ex.EntryID, ex.Results)
		}
		r := ex.Results[0]
		if r.Status != primitives.StatusBlocked || !strings.Contains(r.Error, "outside the scope") {
			t.Errorf("entry %s result = %+v, want blocked as out of scope", ex.EntryID, r)
		}
	}
	for _, p := range []string{
		filepath.Join(alpha, "a.bin"), outsider,
		filepath.Join(appCache, "c.bin"), appOutsider,
		filepath.Join(gitOutsider, "keep.txt"), filepath.Join(gitRepo, "keep.txt"),
	} {
		if !pathExists(t, p) {
			t.Errorf("%s was mutated by a tampered plan", p)
		}
	}
	audit := auditByEntry(t, st)
	for _, id := range []string{"alpha", "bundle", "worktrees"} {
		if len(audit[id]) != 1 || audit[id][0].Status != primitives.StatusBlocked {
			t.Errorf("entry %s audit = %+v, want one blocked record", id, audit[id])
		}
	}
	if _, err := st.GetScanCache(ctx, eng.scanCacheKey(entries[0], scan.OS)); err != nil && !errors.Is(err, store.ErrCacheMiss) {
		t.Errorf("unexpected cache state: %v", err)
	}
}

func TestExecuteBlocksWholeDirectoryWithProtectedDescendant(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "cache")
	keep := filepath.Join(parent, "keep")
	writeFile(t, filepath.Join(parent, "other.bin"), 10)
	writeFile(t, filepath.Join(keep, "secret.txt"), 10)

	cfg := config.DefaultConfig()
	cfg.Safety.ExtraProtectedPaths = []string{keep}
	entry := fsEntry("cache", registry.RiskSafe, "trash", parent)
	eng := newTestEngine(t, Options{Config: cfg, Entries: []registry.Entry{entry}, HomeDir: home})

	scan := mustScan(t, eng, ScanRequest{})
	es := scan.Entries[0]
	if es.Status != ScanStatusScanned || len(es.Items()) != 0 {
		t.Fatalf("scan = %+v, want no items for a directory containing a protected path", es)
	}
	found := false
	for _, d := range es.Result.Diagnostics {
		if d.Code == primitives.CodePathProtected {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics = %+v, want path_protected", es.Result.Diagnostics)
	}

	// A hand-crafted plan that includes the parent directory must be blocked.
	plan := &Plan{OS: scan.OS, Entries: []PlannedEntry{{
		Entry:        entry,
		Allowed:      true,
		DeletionMode: safety.DeletionTrash,
		Items: []PlannedItem{{
			Item:     primitives.Item{ID: parent, Title: "cache", Target: parent, Kind: registry.KindCleanup},
			Selected: true,
		}},
	}}}
	report := mustExecute(t, eng, plan, ExecuteRequest{})
	results := report.Entries[0].Results
	if len(results) != 1 || results[0].Status != primitives.StatusBlocked {
		t.Fatalf("results = %+v, want blocked", results)
	}
	if !pathExists(t, filepath.Join(keep, "secret.txt")) || !pathExists(t, filepath.Join(parent, "other.bin")) {
		t.Error("whole-directory cleanup bypassed a protected descendant")
	}
}

func TestScanDoesNotRepopulateCacheAfterConcurrentExecute(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	entry := registry.Entry{
		ID: "gated", Name: "Gated", Kind: registry.KindUpgrade, Category: "test",
		Risk: registry.RiskSafe, EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd, Cmd: &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "probe", Parser: "lines"},
			Run:   &registry.CmdRunSpec{Command: "run"},
		}},
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name == "probe" {
			once.Do(func() { close(entered) })
			<-release
			return primitives.ExecOutput{Stdout: []byte("item\n")}, nil
		}
		return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
	}}
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: set, Store: st, HomeDir: home, Now: clock.Now})

	type scanOutcome struct {
		report *ScanReport
		err    error
	}
	done := make(chan scanOutcome, 1)
	go func() {
		report, scanErr := eng.Scan(ctx, ScanRequest{UseCache: true})
		done <- scanOutcome{report: report, err: scanErr}
	}()
	<-entered // the scan has snapshotted its generation and is inside the primitive

	item := primitives.Item{ID: "item", Title: "item", Target: "item", Kind: registry.KindUpgrade}
	scan := &ScanReport{OS: "darwin", Entries: []EntryScan{{
		Entry:  entry,
		Status: ScanStatusScanned,
		Result: &primitives.ScanResult{EntryID: entry.ID, Items: []primitives.Item{item}},
	}}}
	plan := mustPlan(t, eng, scan, PlanRequest{})
	mustExecute(t, eng, plan, ExecuteRequest{}) // mutating: bumps the generation and invalidates

	close(release)
	outcome := <-done
	if outcome.err != nil {
		t.Fatalf("Scan: %v", outcome.err)
	}
	if outcome.report.Entries[0].Cached {
		t.Error("scan must not report cached state")
	}
	key := eng.scanCacheKey(entry, "darwin")
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Fatalf("in-flight scan repopulated the cache after Execute invalidated it: err = %v, want ErrCacheMiss", err)
	}
	fresh := mustScan(t, eng, ScanRequest{UseCache: true})
	if fresh.Entries[0].Cached {
		t.Error("a later scan must be fresh")
	}
}

func TestExecuteCancellationPersistsCompletedWork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	victim := filepath.Join(home, "cache", "victim.txt")
	writeFile(t, victim, 10)
	entry := registry.Entry{
		ID: "per-item", Name: "Per Item", Kind: registry.KindCleanup, Category: "test",
		Risk: registry.RiskSafe, EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd, Cmd: &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "probe", Parser: "lines"},
			Run:   &registry.CmdRunSpec{Command: "run", PerItem: true},
		}},
	}
	var runs int32
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name == "probe" {
			return primitives.ExecOutput{Stdout: []byte("one\ntwo\n")}, nil
		}
		if atomic.AddInt32(&runs, 1) == 1 {
			// The first item mutates disk, then the run is cancelled.
			if err := os.Remove(victim); err != nil {
				return primitives.ExecOutput{}, err
			}
			cancel()
			return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
		}
		return primitives.ExecOutput{}, ctx.Err()
	}}
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: set, Store: st, HomeDir: home, Now: clock.Now})

	scan := mustScan(t, eng, ScanRequest{UseCache: true})
	key := eng.scanCacheKey(entry, scan.OS)
	if _, err := st.GetScanCache(context.Background(), key); err != nil {
		t.Fatalf("scan cache not populated: %v", err)
	}
	plan := mustPlan(t, eng, scan, PlanRequest{})
	if len(plan.Entries) != 1 || len(plan.Entries[0].Items) != 2 {
		t.Fatalf("plan = %+v, want two items", plan.Entries)
	}

	report, err := eng.Execute(ctx, plan, ExecuteRequest{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if report == nil {
		t.Fatal("partial report was discarded on cancellation")
	}
	ex := report.Entries[0]
	if len(ex.Results) != 1 || ex.Results[0].Item.ID != "one" || ex.Results[0].Status != primitives.StatusOK {
		t.Fatalf("results = %+v, want the completed first item", ex.Results)
	}
	if pathExists(t, victim) {
		t.Error("first item did not mutate disk")
	}
	audit := auditByEntry(t, st)
	if len(audit["per-item"]) != 1 {
		t.Fatalf("audit = %+v, want the completed item to be persisted", audit)
	}
	rec := audit["per-item"][0]
	if rec.Target != "one" || rec.Status != primitives.StatusOK || rec.DryRun || rec.Action != primitives.ActionRun {
		t.Errorf("audit record = %+v", rec)
	}
	if _, err := st.GetScanCache(context.Background(), key); !errors.Is(err, store.ErrCacheMiss) {
		t.Errorf("scan cache was not invalidated after cancellation: err = %v, want ErrCacheMiss", err)
	}
}

func TestScanDoesNotRepopulateSharedStoreCacheAfterOtherEngineExecutes(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	entry := registry.Entry{
		ID: "gated", Name: "Gated", Kind: registry.KindUpgrade, Category: "test",
		Risk: registry.RiskSafe, EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd, Cmd: &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "probe", Parser: "lines"},
			Run:   &registry.CmdRunSpec{Command: "run"},
		}},
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name == "probe" {
			once.Do(func() { close(entered) })
			<-release
			return primitives.ExecOutput{Stdout: []byte("item\n")}, nil
		}
		return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
	}}
	// Two independent engines: they share only the store, not the in-process
	// generation map.
	setA, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet A: %v", err)
	}
	setB, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet B: %v", err)
	}
	engA := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: setA, Store: st, HomeDir: home, Now: clock.Now})
	engB := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: setB, Store: st, HomeDir: home, Now: clock.Now})
	key := engA.scanCacheKey(entry, "darwin")
	if other := engB.scanCacheKey(entry, "darwin"); other != key {
		t.Fatalf("engines disagree on the cache key: %q vs %q", key, other)
	}

	type scanOutcome struct {
		report *ScanReport
		err    error
	}
	done := make(chan scanOutcome, 1)
	go func() {
		report, scanErr := engA.Scan(ctx, ScanRequest{UseCache: true})
		done <- scanOutcome{report: report, err: scanErr}
	}()
	<-entered // engine A has snapshotted its start time and is inside the primitive

	item := primitives.Item{ID: "item", Title: "item", Target: "item", Kind: registry.KindUpgrade}
	scan := &ScanReport{OS: "darwin", Entries: []EntryScan{{
		Entry:  entry,
		Status: ScanStatusScanned,
		Result: &primitives.ScanResult{EntryID: entry.ID, Items: []primitives.Item{item}},
	}}}
	plan := mustPlan(t, engB, scan, PlanRequest{})
	mustExecute(t, engB, plan, ExecuteRequest{}) // mutating: bumps B's generation and marks the shared store

	if _, err := st.GetScanCache(ctx, invalidationKey(key)); err != nil {
		t.Fatalf("engine B did not record a shared invalidation marker: %v", err)
	}

	close(release)
	outcome := <-done
	if outcome.err != nil {
		t.Fatalf("Scan: %v", outcome.err)
	}
	if outcome.report.Entries[0].Cached {
		t.Error("scan must not report cached state")
	}
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Fatalf("engine A repopulated the shared cache after engine B invalidated it: err = %v, want ErrCacheMiss", err)
	}
	fresh := mustScan(t, engA, ScanRequest{UseCache: true})
	if fresh.Entries[0].Cached {
		t.Error("a later scan must be fresh")
	}
}

func TestExecutePersistsAuditAfterLongExecutionWithShortAuditTimeout(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	entry := registry.Entry{
		ID: "slow", Name: "Slow", Kind: registry.KindUpgrade, Category: "test",
		Risk: registry.RiskSafe, EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd, Cmd: &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "probe", Parser: "lines"},
			Run:   &registry.CmdRunSpec{Command: "run"},
		}},
	}
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name == "probe" {
			return primitives.ExecOutput{Stdout: []byte("item\n")}, nil
		}
		// The execution outlives the persistence deadline.
		time.Sleep(80 * time.Millisecond)
		return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
	}}
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: set, Store: st, HomeDir: home, Now: clock.Now})
	eng.auditTimeout = 10 * time.Millisecond

	scan := mustScan(t, eng, ScanRequest{UseCache: true})
	key := eng.scanCacheKey(entry, scan.OS)
	if _, err := st.GetScanCache(ctx, key); err != nil {
		t.Fatalf("scan cache not populated: %v", err)
	}
	plan := mustPlan(t, eng, scan, PlanRequest{})

	report := mustExecute(t, eng, plan, ExecuteRequest{})
	if len(report.Problems) != 0 {
		t.Fatalf("persistence problems = %+v, want none", report.Problems)
	}
	if report.AuditRecords != 1 || report.Entries[0].Status != ExecStatusExecuted {
		t.Fatalf("report = %+v", report)
	}
	audit := auditByEntry(t, st)
	if len(audit["slow"]) != 1 || audit["slow"][0].Status != primitives.StatusOK {
		t.Fatalf("audit = %+v, want the completed item", audit)
	}
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Errorf("scan cache was not invalidated: err = %v, want ErrCacheMiss", err)
	}
}

func TestScanRejectsCachedPayloadWithInvalidationMarker(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	entry := fsEntry("alpha", registry.RiskSafe, "trash", target)
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Store: st, HomeDir: home, Now: clock.Now})
	key := eng.scanCacheKey(entry, "darwin")

	first := mustScan(t, eng, ScanRequest{UseCache: true})
	if first.TotalItems != 1 {
		t.Fatalf("first scan items = %d, want 1", first.TotalItems)
	}

	// Simulate a crash right after a mutating run wrote its start marker: the
	// marker exists but the pre-cleanup payload was never deleted.
	markerAt := clock.Now()
	if err := st.PutScanCache(ctx, invalidationKey(key), []byte(markerAt.Format(time.RFC3339Nano)), time.Hour); err != nil {
		t.Fatalf("PutScanCache marker: %v", err)
	}
	writeFile(t, filepath.Join(target, "two.bin"), 20)

	second := mustScan(t, eng, ScanRequest{UseCache: true})
	if second.Entries[0].Cached {
		t.Fatal("cached payload with a newer invalidation marker must be treated as miss")
	}
	if second.TotalItems != 1 || second.TotalBytes != 30 {
		t.Fatalf("second scan = %d items / %d bytes, want a fresh scan of the directory (1 item / 30 bytes)", second.TotalItems, second.TotalBytes)
	}
}

// slowAuditStore delays audit writes past the persistence deadline to prove
// cache invalidation still gets its own fresh deadline.
type slowAuditStore struct {
	*store.Store
	delay time.Duration
}

func (s *slowAuditStore) RecordAudit(ctx context.Context, rec store.AuditRecord) (int64, error) {
	time.Sleep(s.delay)
	return s.Store.RecordAudit(ctx, rec)
}

func TestCacheInvalidationGetsOwnDeadlineAfterSlowAudit(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	entry := registry.Entry{
		ID: "slow-audit", Name: "Slow Audit", Kind: registry.KindUpgrade, Category: "test",
		Risk: registry.RiskSafe, EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd, Cmd: &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "probe", Parser: "lines"},
			Run:   &registry.CmdRunSpec{Command: "run"},
		}},
	}
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name == "probe" {
			return primitives.ExecOutput{Stdout: []byte("item\n")}, nil
		}
		return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
	}}
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: set, Store: st, HomeDir: home, Now: clock.Now})
	eng.auditTimeout = 20 * time.Millisecond
	eng.store = &slowAuditStore{Store: st, delay: 80 * time.Millisecond}

	scan := mustScan(t, eng, ScanRequest{UseCache: true})
	key := eng.scanCacheKey(entry, scan.OS)
	if _, err := st.GetScanCache(ctx, key); err != nil {
		t.Fatalf("scan cache not populated: %v", err)
	}
	plan := mustPlan(t, eng, scan, PlanRequest{})

	report, err := eng.Execute(ctx, plan, ExecuteRequest{})
	if err == nil {
		t.Fatal("the audit timeout must surface as an error")
	}
	if report == nil {
		t.Fatal("report is nil")
	}
	sawAudit := false
	for _, p := range report.Problems {
		if p.Stage == StageCacheInvalidation {
			t.Errorf("cache invalidation failed after slow audit: %+v", p)
		}
		if p.Stage == StageAudit {
			sawAudit = true
		}
	}
	if !sawAudit {
		t.Errorf("problems = %+v, want an audit failure", report.Problems)
	}
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Errorf("scan cache was not invalidated with its own deadline: err = %v, want ErrCacheMiss", err)
	}
	if _, err := st.GetScanCache(ctx, invalidationKey(key)); err != nil {
		t.Errorf("invalidation marker missing: %v", err)
	}
}

func TestScanDuringPendingMutationCannotCache(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	entry := registry.Entry{
		ID: "gated", Name: "Gated", Kind: registry.KindUpgrade, Category: "test",
		Risk: registry.RiskSafe, EnabledByDefault: true,
		Primitive: registry.PrimitiveSpec{Type: registry.PrimitiveCmd, Cmd: &registry.CmdSpec{
			Probe: &registry.CmdProbeSpec{Command: "probe", Parser: "lines"},
			Run:   &registry.CmdRunSpec{Command: "run"},
		}},
	}
	release := make(chan struct{})
	var closeOnce sync.Once
	finish := func() { closeOnce.Do(func() { close(release) }) }
	defer finish()
	runner := &probeRunner{run: func(ctx context.Context, cmd primitives.Command) (primitives.ExecOutput, error) {
		if cmd.Name == "probe" {
			return primitives.ExecOutput{Stdout: []byte("item\n")}, nil
		}
		<-release
		return primitives.ExecOutput{Stdout: []byte("done\n")}, nil
	}}
	newEngine := func() *Engine {
		set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner, Store: st})
		if err != nil {
			t.Fatalf("NewSet: %v", err)
		}
		return newTestEngine(t, Options{Entries: []registry.Entry{entry}, Primitives: set, Store: st, HomeDir: home, Now: clock.Now})
	}
	engA := newEngine()
	engB := newEngine()
	key := engA.scanCacheKey(entry, "darwin")
	invKey := invalidationKey(key)

	item := primitives.Item{ID: "item", Title: "item", Target: "item", Kind: registry.KindUpgrade}
	scan := &ScanReport{OS: "darwin", Entries: []EntryScan{{
		Entry:  entry,
		Status: ScanStatusScanned,
		Result: &primitives.ScanResult{EntryID: entry.ID, Items: []primitives.Item{item}},
	}}}
	plan := mustPlan(t, engB, scan, PlanRequest{})

	type execOutcome struct {
		report *ExecuteReport
		err    error
	}
	execDone := make(chan execOutcome, 1)
	go func() {
		report, err := engB.Execute(ctx, plan, ExecuteRequest{})
		execDone <- execOutcome{report: report, err: err}
	}()

	// Wait for engine B's pending marker to appear while its mutation is
	// still in progress.
	deadline := time.Now().Add(5 * time.Second)
	sawPending := false
	for time.Now().Before(deadline) {
		if marker, err := st.GetScanCache(ctx, invKey); err == nil {
			if strings.HasPrefix(string(marker.Payload), "pending:") {
				sawPending = true
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !sawPending {
		t.Fatal("engine B did not record a pending mutation marker")
	}

	// Engine A scans now: it started strictly after the pending marker but
	// before the mutation completed, so it must neither serve nor cache stale
	// data even though its start time is later than the marker's timestamp.
	clock.Advance(time.Second)
	reportA := mustScan(t, engA, ScanRequest{UseCache: true})
	if reportA.Entries[0].Cached {
		t.Fatal("scan during a pending mutation served cached data")
	}
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Fatalf("scan during a pending mutation populated the cache: err = %v, want ErrCacheMiss", err)
	}

	finish()
	outcome := <-execDone
	if outcome.err != nil {
		t.Fatalf("engine B Execute: %v", outcome.err)
	}
	if outcome.report.Entries[0].Status != ExecStatusExecuted {
		t.Fatalf("engine B entry = %+v", outcome.report.Entries[0])
	}
	marker, err := st.GetScanCache(ctx, invKey)
	if err != nil || !strings.HasPrefix(string(marker.Payload), "done:") {
		t.Fatalf("marker after completion = %+v, %v, want a done marker", marker, err)
	}

	// Once the mutation completed, a fresh scan caches again.
	clock.Advance(time.Second)
	after := mustScan(t, engA, ScanRequest{UseCache: true})
	if after.Entries[0].Cached {
		t.Error("scan after completion must be fresh")
	}
	if _, err := st.GetScanCache(ctx, key); err != nil {
		t.Errorf("scan after completion did not populate the cache: %v", err)
	}
}

func TestScanRefusesStaleCacheUnderPendingMarkerAfterCrash(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock := newTestClock()
	st := openStore(t, home, clock)

	target := filepath.Join(home, "cache", "alpha")
	writeFile(t, filepath.Join(target, "one.bin"), 10)
	entry := fsEntry("alpha", registry.RiskSafe, "trash", target)
	eng := newTestEngine(t, Options{Entries: []registry.Entry{entry}, Store: st, HomeDir: home, Now: clock.Now})
	key := eng.scanCacheKey(entry, "darwin")
	invKey := invalidationKey(key)

	first := mustScan(t, eng, ScanRequest{UseCache: true})
	if first.TotalBytes != 10 {
		t.Fatalf("first scan bytes = %d, want 10", first.TotalBytes)
	}
	cached, err := st.GetScanCache(ctx, key)
	if err != nil {
		t.Fatalf("scan cache not populated: %v", err)
	}

	// Simulate a mutation that crashed before completing: its pending marker
	// remains and a stale pre-cleanup payload is still present.
	clock.Advance(time.Second)
	if err := st.MarkScanCachePending(ctx, key, invKey, clock.Now(), time.Hour); err != nil {
		t.Fatalf("MarkScanCachePending: %v", err)
	}
	// The stale row is newer than the pending marker's timestamp; only the
	// pending state itself can reject it.
	clock.Advance(time.Second)
	if err := st.PutScanCache(ctx, key, cached.Payload, time.Hour); err != nil {
		t.Fatalf("PutScanCache stale: %v", err)
	}
	writeFile(t, filepath.Join(target, "two.bin"), 20)

	second := mustScan(t, eng, ScanRequest{UseCache: true})
	if second.Entries[0].Cached {
		t.Fatal("stale cache payload was served while a pending marker remained")
	}
	if second.TotalItems != 1 || second.TotalBytes != 30 {
		t.Fatalf("second scan = %d items / %d bytes, want fresh 1 / 30", second.TotalItems, second.TotalBytes)
	}
	if _, err := st.GetScanCache(ctx, key); !errors.Is(err, store.ErrCacheMiss) {
		t.Fatalf("scan under a pending marker repopulated the cache: err = %v, want ErrCacheMiss", err)
	}
	marker, err := st.GetScanCache(ctx, invKey)
	if err != nil || !strings.HasPrefix(string(marker.Payload), "pending:") {
		t.Fatalf("pending marker = %+v, %v, want it preserved", marker, err)
	}
}

func TestScanSkipsStandaloneCLIManagedByHomebrewOrMise(t *testing.T) {
	home := t.TempDir()
	caskBin := filepath.Join(home, "homebrew", "Caskroom", "claude-code", "2.0.0", "claude")
	miseShim := filepath.Join(home, ".local", "share", "mise", "shims", "codex")
	standalone := filepath.Join(home, ".local", "bin", "custom-cli")
	for _, p := range []string{caskBin, miseShim, standalone} {
		writeFile(t, p, 1)
	}

	makeSemverEntry := func(id, bin string) registry.Entry {
		return registry.Entry{
			ID:               id,
			Name:             id,
			Kind:             registry.KindUpgrade,
			Category:         "toolchains",
			Risk:             registry.RiskCaution,
			EnabledByDefault: true,
			Detect:           registry.DetectSpec{Binaries: []string{bin}},
			Primitive: registry.PrimitiveSpec{
				Type: registry.PrimitiveCmd,
				Cmd: &registry.CmdSpec{
					Probe: &registry.CmdProbeSpec{Command: bin, Args: []string{"--version"}, Parser: "semver"},
					Run:   &registry.CmdRunSpec{Command: bin, Args: []string{"update"}},
				},
			},
		}
	}

	runner := &probeRunner{
		run: func(_ context.Context, _ primitives.Command) (primitives.ExecOutput, error) {
			return primitives.ExecOutput{Stdout: []byte("1.2.3\n")}, nil
		},
	}
	set, err := primitives.NewSet(primitives.Dependencies{HomeDir: home, ExecRunner: runner})
	if err != nil {
		t.Fatalf("NewSet: %v", err)
	}
	eng, err := New(Options{
		Config:     config.DefaultConfig(),
		Entries:    []registry.Entry{makeSemverEntry("claude-cli", "claude"), makeSemverEntry("codex-cli", "codex"), makeSemverEntry("custom-cli", "custom")},
		HomeDir:    home,
		TrashDir:   filepath.Join(home, ".Trash"),
		OS:         "darwin",
		Primitives: set,
		LookPath: func(name string) (string, error) {
			switch name {
			case "claude":
				return caskBin, nil
			case "codex":
				return miseShim, nil
			case "custom":
				return standalone, nil
			default:
				return "", errors.New("not found")
			}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Default scan skips Homebrew/mise-managed CLIs but scans standalone ones.
	rep := mustScan(t, eng, ScanRequest{Kind: registry.KindUpgrade})
	claude, _ := rep.Entry("claude-cli")
	if claude.Status != ScanStatusSkipped || !strings.Contains(claude.SkipReason, "managed by Homebrew") {
		t.Errorf("claude-cli = %+v, want skipped (Homebrew)", claude)
	}
	codex, _ := rep.Entry("codex-cli")
	if codex.Status != ScanStatusSkipped || !strings.Contains(codex.SkipReason, "managed by mise") {
		t.Errorf("codex-cli = %+v, want skipped (mise)", codex)
	}
	custom, _ := rep.Entry("custom-cli")
	if custom.Status != ScanStatusScanned || len(custom.Items()) != 1 {
		t.Errorf("custom-cli = %+v, want scanned with 1 item", custom)
	}

	// Explicit --id selection still scans the managed CLI if requested directly.
	explicit := mustScan(t, eng, ScanRequest{Kind: registry.KindUpgrade, EntryIDs: []string{"claude-cli"}})
	eClaude, _ := explicit.Entry("claude-cli")
	if eClaude.Status != ScanStatusScanned {
		t.Errorf("explicit claude-cli = %+v, want scanned", eClaude)
	}
}
