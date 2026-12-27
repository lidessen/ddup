package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func openTestStore(t *testing.T, clock *fakeClock) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state.db")
	var opts []Option
	if clock != nil {
		opts = append(opts, WithNow(clock.Now))
	}
	s, err := Open(path, opts...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestOpenCreatesStateAndAppliesPragmas(t *testing.T) {
	s, path := openTestStore(t, nil)

	if _, err := os.Stat(path); err != nil {
		t.Errorf("database file not created: %v", err)
	}
	if got := s.Path(); got != path {
		t.Errorf("Path() = %q, want %q", got, path)
	}
	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
	var timeout int
	if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout < 5000 {
		t.Errorf("busy_timeout = %d, want >= 5000", timeout)
	}
	version, err := s.SchemaVersion(context.Background())
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", version, SchemaVersion)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopening an existing database is idempotent and keeps the schema.
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if version, err := reopened.SchemaVersion(context.Background()); err != nil || version != SchemaVersion {
		t.Errorf("reopened SchemaVersion = (%d, %v), want (%d, nil)", version, err, SchemaVersion)
	}
}

func TestOpenInvalidPath(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Error("Open(empty) succeeded")
	}
}

func TestRecordAndQueryAudit(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	id1, err := s.RecordAudit(ctx, AuditRecord{
		EntryID:        "brew-cache",
		Kind:           "cleanup",
		Action:         "clean",
		Risk:           "safe",
		Target:         "~/Library/Caches/Homebrew",
		BytesReclaimed: 1024,
		Status:         "success",
		DryRun:         false,
		MetadataJSON:   `{"files":2}`,
	})
	if err != nil {
		t.Fatalf("RecordAudit 1: %v", err)
	}
	clock.Advance(time.Hour)
	id2, err := s.RecordAudit(ctx, AuditRecord{
		EntryID:        "brew-upgrade",
		Kind:           "upgrade",
		Action:         "upgrade",
		Risk:           "caution",
		Target:         "brew",
		BytesReclaimed: 0,
		Status:         "failed",
		DryRun:         true,
		Error:          "boom",
		MetadataJSON:   `{"exit":1}`,
	})
	if err != nil {
		t.Fatalf("RecordAudit 2: %v", err)
	}
	clock.Advance(time.Hour)
	id3, err := s.RecordAudit(ctx, AuditRecord{
		EntryID: "brew-cache",
		Kind:    "cleanup",
		Action:  "clean",
		Risk:    "safe",
		Status:  "success",
	})
	if err != nil {
		t.Fatalf("RecordAudit 3: %v", err)
	}
	if !(id1 < id2 && id2 < id3) {
		t.Errorf("IDs not increasing: %d %d %d", id1, id2, id3)
	}

	all, err := s.QueryAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("QueryAudit all: %v", err)
	}
	if got := auditIDs(all); len(got) != 3 || got[0] != id3 || got[1] != id2 || got[2] != id1 {
		t.Fatalf("all order = %v, want [%d %d %d]", got, id3, id2, id1)
	}
	rec := all[1]
	wantCreated := base.Add(time.Hour)
	if rec.EntryID != "brew-upgrade" || rec.Kind != "upgrade" || rec.Action != "upgrade" ||
		rec.Risk != "caution" || rec.Target != "brew" || rec.BytesReclaimed != 0 ||
		rec.Status != "failed" || !rec.DryRun || rec.Error != "boom" ||
		rec.MetadataJSON != `{"exit":1}` || !rec.CreatedAt.Equal(wantCreated) {
		t.Errorf("roundtrip mismatch: %+v", rec)
	}
	if all[0].MetadataJSON != "{}" {
		t.Errorf("default MetadataJSON = %q, want {}", all[0].MetadataJSON)
	}
	if all[0].Target != "" || all[0].DryRun || all[0].Error != "" {
		t.Errorf("zero fields not preserved: %+v", all[0])
	}
	if all[2].BytesReclaimed != 1024 || all[2].MetadataJSON != `{"files":2}` || !all[2].CreatedAt.Equal(base) {
		t.Errorf("first record mismatch: %+v", all[2])
	}

	filters := []struct {
		name string
		f    AuditFilter
		want []int64
	}{
		{"entry id", AuditFilter{EntryID: "brew-cache"}, []int64{id3, id1}},
		{"kind", AuditFilter{Kind: "upgrade"}, []int64{id2}},
		{"status", AuditFilter{Status: "success"}, []int64{id3, id1}},
		{"limit", AuditFilter{Limit: 2}, []int64{id3, id2}},
		{"since exact", AuditFilter{Since: base.Add(time.Hour)}, []int64{id3, id2}},
		{"since later", AuditFilter{Since: base.Add(time.Hour + time.Second)}, []int64{id3}},
		{"combined", AuditFilter{EntryID: "brew-cache", Limit: 1}, []int64{id3}},
		{"no match", AuditFilter{EntryID: "missing"}, []int64{}},
	}
	for _, tc := range filters {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.QueryAudit(ctx, tc.f)
			if err != nil {
				t.Fatalf("QueryAudit: %v", err)
			}
			if got == nil {
				t.Fatal("QueryAudit returned nil slice")
			}
			gotIDs := auditIDs(got)
			if len(gotIDs) != len(tc.want) {
				t.Fatalf("IDs = %v, want %v", gotIDs, tc.want)
			}
			for i := range tc.want {
				if gotIDs[i] != tc.want[i] {
					t.Fatalf("IDs = %v, want %v", gotIDs, tc.want)
				}
			}
		})
	}
	if _, err := s.QueryAudit(ctx, AuditFilter{Limit: -1}); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("negative limit = %v, want ErrInvalidFilter", err)
	}
}

func TestRecordAuditExplicitCreatedAtAndValidation(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	explicit := time.Date(2025, 12, 31, 23, 59, 59, 123456789, time.UTC)
	if _, err := s.RecordAudit(ctx, AuditRecord{
		EntryID: "x", Kind: "cleanup", Action: "clean", Risk: "safe", Status: "success",
		CreatedAt: explicit,
	}); err != nil {
		t.Fatalf("RecordAudit explicit: %v", err)
	}
	recs, err := s.QueryAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(recs) != 1 || !recs[0].CreatedAt.Equal(explicit) {
		t.Errorf("CreatedAt = %v, want %v", recs[0].CreatedAt, explicit)
	}

	base := AuditRecord{EntryID: "x", Kind: "cleanup", Action: "clean", Risk: "safe", Status: "success"}
	cases := []struct {
		name   string
		mutate func(*AuditRecord)
	}{
		{"missing entry id", func(r *AuditRecord) { r.EntryID = "" }},
		{"invalid kind", func(r *AuditRecord) { r.Kind = "delete" }},
		{"missing kind", func(r *AuditRecord) { r.Kind = "" }},
		{"missing action", func(r *AuditRecord) { r.Action = " " }},
		{"invalid risk", func(r *AuditRecord) { r.Risk = "extreme" }},
		{"missing status", func(r *AuditRecord) { r.Status = "" }},
		{"negative bytes", func(r *AuditRecord) { r.BytesReclaimed = -1 }},
		{"invalid metadata", func(r *AuditRecord) { r.MetadataJSON = "{not json" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := base
			tc.mutate(&rec)
			if _, err := s.RecordAudit(ctx, rec); !errors.Is(err, ErrInvalidRecord) {
				t.Errorf("RecordAudit = %v, want ErrInvalidRecord", err)
			}
		})
	}

	// Valid metadata JSON roundtrips and stays valid JSON.
	if _, err := s.RecordAudit(ctx, AuditRecord{
		EntryID: "y", Kind: "upgrade", Action: "upgrade", Risk: "destructive", Status: "dry-run",
		MetadataJSON: `{"nested":{"ok":true},"items":[1,2,3]}`,
	}); err != nil {
		t.Fatalf("RecordAudit valid metadata: %v", err)
	}
	recs, _ = s.QueryAudit(ctx, AuditFilter{EntryID: "y"})
	if len(recs) != 1 || !json.Valid([]byte(recs[0].MetadataJSON)) {
		t.Errorf("metadata not preserved as JSON: %+v", recs)
	}
}

func TestScanCacheLifecycleAndTTL(t *testing.T) {
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	if err := s.PutScanCache(ctx, "k1", []byte(`{"count":1}`), time.Hour); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	entry, err := s.GetScanCache(ctx, "k1")
	if err != nil {
		t.Fatalf("GetScanCache: %v", err)
	}
	if entry.Key != "k1" || string(entry.Payload) != `{"count":1}` {
		t.Errorf("unexpected entry: %+v", entry)
	}
	if !entry.CreatedAt.Equal(base) || !entry.ExpiresAt.Equal(base.Add(time.Hour)) {
		t.Errorf("timestamps = (%v, %v)", entry.CreatedAt, entry.ExpiresAt)
	}
	if _, err := s.GetScanCache(ctx, "missing"); !errors.Is(err, ErrCacheMiss) {
		t.Errorf("GetScanCache(missing) = %v, want ErrCacheMiss", err)
	}

	// Still fresh at 30m; overwrite with a longer TTL.
	clock.Advance(30 * time.Minute)
	if _, err := s.GetScanCache(ctx, "k1"); err != nil {
		t.Fatalf("GetScanCache at 30m: %v", err)
	}
	if err := s.PutScanCache(ctx, "k1", []byte(`{"count":2}`), 2*time.Hour); err != nil {
		t.Fatalf("PutScanCache overwrite: %v", err)
	}
	entry, err = s.GetScanCache(ctx, "k1")
	if err != nil {
		t.Fatalf("GetScanCache after overwrite: %v", err)
	}
	if string(entry.Payload) != `{"count":2}` || !entry.CreatedAt.Equal(base.Add(30*time.Minute)) ||
		!entry.ExpiresAt.Equal(base.Add(150*time.Minute)) {
		t.Errorf("overwritten entry mismatch: %+v", entry)
	}

	// k2 expires and is lazily deleted on first read.
	if err := s.PutScanCache(ctx, "k2", []byte(`{"count":3}`), 10*time.Minute); err != nil {
		t.Fatalf("PutScanCache k2: %v", err)
	}
	clock.Advance(15 * time.Minute) // now base+45m
	if _, err := s.GetScanCache(ctx, "k2"); !errors.Is(err, ErrCacheExpired) {
		t.Errorf("GetScanCache(k2 expired) = %v, want ErrCacheExpired", err)
	}
	if _, err := s.GetScanCache(ctx, "k2"); !errors.Is(err, ErrCacheMiss) {
		t.Errorf("GetScanCache(k2 after delete) = %v, want ErrCacheMiss", err)
	}
	if _, err := s.GetScanCache(ctx, "k1"); err != nil {
		t.Errorf("GetScanCache(k1) should still be fresh: %v", err)
	}

	// Prune removes only expired rows.
	if err := s.PutScanCache(ctx, "k3", []byte(`{}`), 5*time.Minute); err != nil {
		t.Fatalf("PutScanCache k3: %v", err)
	}
	if err := s.PutScanCache(ctx, "k4", []byte(`{}`), 2*time.Hour); err != nil {
		t.Fatalf("PutScanCache k4: %v", err)
	}
	clock.Advance(10 * time.Minute) // now base+55m; k3 expired at base+50m
	n, err := s.PruneExpiredCache(ctx)
	if err != nil {
		t.Fatalf("PruneExpiredCache: %v", err)
	}
	if n != 1 {
		t.Errorf("PruneExpiredCache deleted %d, want 1", n)
	}
	if _, err := s.GetScanCache(ctx, "k3"); !errors.Is(err, ErrCacheMiss) {
		t.Errorf("k3 after prune = %v, want ErrCacheMiss", err)
	}
	if _, err := s.GetScanCache(ctx, "k1"); err != nil {
		t.Errorf("k1 after prune = %v, want fresh", err)
	}
	if _, err := s.GetScanCache(ctx, "k4"); err != nil {
		t.Errorf("k4 after prune = %v, want fresh", err)
	}
	if n, err := s.PruneExpiredCache(ctx); err != nil || n != 0 {
		t.Errorf("second prune = (%d, %v), want (0, nil)", n, err)
	}

	// Exact expiry boundary counts as expired.
	if err := s.PutScanCache(ctx, "k5", []byte(`{}`), time.Hour); err != nil {
		t.Fatalf("PutScanCache k5: %v", err)
	}
	clock.Advance(time.Hour) // now base+1h55m == k5 expiry
	if _, err := s.GetScanCache(ctx, "k5"); !errors.Is(err, ErrCacheExpired) {
		t.Errorf("k5 at exact expiry = %v, want ErrCacheExpired", err)
	}

	// Invalidate removes entries and is idempotent.
	if err := s.InvalidateScanCache(ctx, "k4"); err != nil {
		t.Fatalf("InvalidateScanCache: %v", err)
	}
	if _, err := s.GetScanCache(ctx, "k4"); !errors.Is(err, ErrCacheMiss) {
		t.Errorf("k4 after invalidate = %v, want ErrCacheMiss", err)
	}
	if err := s.InvalidateScanCache(ctx, "k4"); err != nil {
		t.Errorf("second invalidate = %v, want nil", err)
	}
	if err := s.InvalidateScanCache(ctx, ""); err == nil {
		t.Error("InvalidateScanCache(empty) succeeded")
	}
}

func TestScanCacheValidation(t *testing.T) {
	s, _ := openTestStore(t, nil)
	ctx := context.Background()

	if err := s.PutScanCache(ctx, "k", []byte("x"), 0); !errors.Is(err, ErrInvalidTTL) {
		t.Errorf("ttl=0 = %v, want ErrInvalidTTL", err)
	}
	if err := s.PutScanCache(ctx, "k", []byte("x"), -time.Second); !errors.Is(err, ErrInvalidTTL) {
		t.Errorf("ttl<0 = %v, want ErrInvalidTTL", err)
	}
	if err := s.PutScanCache(ctx, "", []byte("x"), time.Minute); err == nil {
		t.Error("empty key accepted")
	}
	if _, err := s.GetScanCache(ctx, ""); err == nil {
		t.Error("empty key Get accepted")
	}
}

func TestGetScanCacheExpiredReadDoesNotDeleteRefreshedEntry(t *testing.T) {
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	cur := base
	var hook func()
	var s *Store
	now := func() time.Time {
		tNow := cur
		if hook != nil {
			h := hook
			hook = nil
			h()
		}
		return tNow
	}

	var err error
	s, err = Open(filepath.Join(t.TempDir(), "state.db"), WithNow(now))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if err := s.PutScanCache(ctx, "k", []byte(`{"v":1}`), time.Hour); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	cur = base.Add(2 * time.Hour) // original entry is now expired

	// GetScanCache calls now() after reading the row and before cleaning it
	// up. Use that instant to simulate a concurrent refresh landing between
	// the read and the DELETE.
	hook = func() {
		if err := s.PutScanCache(ctx, "k", []byte(`{"v":2}`), 2*time.Hour); err != nil {
			t.Errorf("concurrent PutScanCache: %v", err)
		}
	}
	if _, err := s.GetScanCache(ctx, "k"); !errors.Is(err, ErrCacheExpired) {
		t.Fatalf("GetScanCache(stale read) = %v, want ErrCacheExpired", err)
	}
	if hook != nil {
		t.Fatal("test hook did not run; GetScanCache no longer calls now() between read and cleanup")
	}

	entry, err := s.GetScanCache(ctx, "k")
	if err != nil {
		t.Fatalf("fresh entry was deleted by stale expiry cleanup: %v", err)
	}
	if string(entry.Payload) != `{"v":2}` {
		t.Errorf("payload = %q, want fresh payload", entry.Payload)
	}
	if !entry.ExpiresAt.Equal(cur.Add(2 * time.Hour)) {
		t.Errorf("ExpiresAt = %v, want %v", entry.ExpiresAt, cur.Add(2*time.Hour))
	}
}

func TestConcurrentStoreWrites(t *testing.T) {
	s, _ := openTestStore(t, nil)
	ctx := context.Background()

	const goroutines = 8
	const perGoroutine = 5
	var wg sync.WaitGroup
	errCh := make(chan error, goroutines*perGoroutine*2)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				if _, err := s.RecordAudit(ctx, AuditRecord{
					EntryID: "concurrent-entry",
					Kind:    "cleanup",
					Action:  "clean",
					Risk:    "safe",
					Status:  "success",
				}); err != nil {
					errCh <- err
				}
				if err := s.PutScanCache(ctx, "shared-key", []byte(`{"ok":true}`), time.Hour); err != nil {
					errCh <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent operation failed: %v", err)
	}
	recs, err := s.QueryAudit(ctx, AuditFilter{EntryID: "concurrent-entry", Limit: 1000})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(recs) != goroutines*perGoroutine {
		t.Errorf("audit rows = %d, want %d", len(recs), goroutines*perGoroutine)
	}
	if _, err := s.GetScanCache(ctx, "shared-key"); err != nil {
		t.Errorf("GetScanCache shared-key: %v", err)
	}
}

func TestInvalidateScanCacheWithMarkerAtomic(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	if err := s.PutScanCache(ctx, "entry-key", []byte("payload"), time.Minute); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	markerAt := clock.Now().Add(500 * time.Millisecond)
	if err := s.InvalidateScanCacheWithMarker(ctx, "entry-key", "inv:entry-key", markerAt, time.Hour); err != nil {
		t.Fatalf("InvalidateScanCacheWithMarker: %v", err)
	}
	if _, err := s.GetScanCache(ctx, "entry-key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("payload after invalidation: err = %v, want ErrCacheMiss", err)
	}
	marker, err := s.GetScanCache(ctx, "inv:entry-key")
	if err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	if want := "done:" + markerAt.Format(time.RFC3339Nano); string(marker.Payload) != want {
		t.Errorf("marker payload = %q, want %q", marker.Payload, want)
	}

	// An earlier marker must never overwrite a newer one.
	newer := markerAt.Add(time.Second)
	older := markerAt.Add(-time.Second)
	if err := s.InvalidateScanCacheWithMarker(ctx, "entry-key", "inv:entry-key", newer, time.Hour); err != nil {
		t.Fatalf("Invalidate newer: %v", err)
	}
	if err := s.InvalidateScanCacheWithMarker(ctx, "entry-key", "inv:entry-key", older, time.Hour); err != nil {
		t.Fatalf("Invalidate older: %v", err)
	}
	marker, err = s.GetScanCache(ctx, "inv:entry-key")
	if err != nil {
		t.Fatalf("Get marker: %v", err)
	}
	if want := "done:" + newer.Format(time.RFC3339Nano); string(marker.Payload) != want {
		t.Errorf("marker payload = %q, want the newer %q", marker.Payload, want)
	}

	for _, tc := range []struct {
		name, key, marker string
		ttl               time.Duration
	}{
		{"empty key", "", "inv:x", time.Minute},
		{"empty marker", "x", "", time.Minute},
		{"zero ttl", "x", "inv:x", 0},
	} {
		if err := s.InvalidateScanCacheWithMarker(ctx, tc.key, tc.marker, markerAt, tc.ttl); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestPutScanCacheIfFreshRespectsMarker(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	scanStarted := clock.Now()
	clock.Advance(time.Second)
	invalidatedAt := clock.Now()
	if err := s.InvalidateScanCacheWithMarker(ctx, "key", "inv:key", invalidatedAt, time.Hour); err != nil {
		t.Fatalf("InvalidateScanCacheWithMarker: %v", err)
	}

	// A scan that started before the invalidation must not repopulate.
	stored, err := s.PutScanCacheIfFresh(ctx, "key", []byte("stale"), time.Minute, "inv:key", scanStarted)
	if err != nil {
		t.Fatalf("PutScanCacheIfFresh: %v", err)
	}
	if stored {
		t.Fatal("stale snapshot was stored")
	}
	if _, err := s.GetScanCache(ctx, "key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("key after stale put: err = %v, want ErrCacheMiss", err)
	}

	// A scan that started after the invalidation stores normally.
	clock.Advance(time.Second)
	later := clock.Now()
	stored, err = s.PutScanCacheIfFresh(ctx, "key", []byte("fresh"), time.Minute, "inv:key", later)
	if err != nil {
		t.Fatalf("PutScanCacheIfFresh fresh: %v", err)
	}
	if !stored {
		t.Fatal("fresh snapshot was not stored")
	}
	entry, err := s.GetScanCache(ctx, "key")
	if err != nil || string(entry.Payload) != "fresh" {
		t.Fatalf("GetScanCache = %+v, %v", entry, err)
	}

	// An expired marker no longer blocks writes.
	clock.Advance(2 * time.Hour)
	stored, err = s.PutScanCacheIfFresh(ctx, "other", []byte("v"), time.Minute, "inv:key", scanStarted)
	if err != nil || !stored {
		t.Fatalf("PutScanCacheIfFresh with expired marker = (%v, %v), want (true, nil)", stored, err)
	}
}

func TestGetScanCacheIfFreshRejectsInvalidatedEntry(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	// Entry written at t0.
	if err := s.PutScanCache(ctx, "key", []byte("stale"), time.Hour); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	createdAt := clock.Now()

	// A marker written at the same instant (crash right after writing the
	// start marker) invalidates the entry even though the payload was never
	// deleted.
	if err := s.PutScanCache(ctx, "inv:key", []byte(createdAt.Format(time.RFC3339Nano)), time.Hour); err != nil {
		t.Fatalf("PutScanCache marker: %v", err)
	}
	if _, err := s.GetScanCacheIfFresh(ctx, "key", "inv:key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("GetScanCacheIfFresh = %v, want ErrCacheMiss", err)
	}
	if _, err := s.GetScanCache(ctx, "key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("invalidated payload was not removed: err = %v", err)
	}

	// A marker older than the entry does not invalidate it.
	clock.Advance(time.Second)
	if err := s.PutScanCache(ctx, "key2", []byte("fresh"), time.Hour); err != nil {
		t.Fatalf("PutScanCache key2: %v", err)
	}
	older := clock.Now().Add(-time.Minute)
	if err := s.PutScanCache(ctx, "inv:key2", []byte(older.Format(time.RFC3339Nano)), time.Hour); err != nil {
		t.Fatalf("PutScanCache marker2: %v", err)
	}
	entry, err := s.GetScanCacheIfFresh(ctx, "key2", "inv:key2")
	if err != nil || string(entry.Payload) != "fresh" {
		t.Fatalf("GetScanCacheIfFresh key2 = %+v, %v", entry, err)
	}

	// Expired entries still report ErrCacheExpired.
	if err := s.PutScanCache(ctx, "expiring", []byte("old"), time.Second); err != nil {
		t.Fatalf("PutScanCache expiring: %v", err)
	}
	clock.Advance(2 * time.Second)
	if _, err := s.GetScanCacheIfFresh(ctx, "expiring", "inv:expiring"); !errors.Is(err, ErrCacheExpired) {
		t.Fatalf("GetScanCacheIfFresh expired = %v, want ErrCacheExpired", err)
	}
}

func TestPutScanCacheIfFreshConcurrentWithInvalidation(t *testing.T) {
	s, _ := openTestStore(t, nil)
	ctx := context.Background()
	oldStart := time.Now().Add(-time.Hour)

	if err := s.InvalidateScanCacheWithMarker(ctx, "key", "inv:key", time.Now(), time.Hour); err != nil {
		t.Fatalf("InvalidateScanCacheWithMarker: %v", err)
	}
	var wg sync.WaitGroup
	results := make(chan bool, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stored, err := s.PutScanCacheIfFresh(ctx, "key", []byte("stale"), time.Minute, "inv:key", oldStart)
			if err != nil {
				t.Errorf("PutScanCacheIfFresh: %v", err)
				return
			}
			results <- stored
		}()
	}
	wg.Wait()
	close(results)
	for stored := range results {
		if stored {
			t.Error("a stale snapshot was stored after invalidation")
		}
	}
	if _, err := s.GetScanCache(ctx, "key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("key after concurrent stale puts: err = %v, want ErrCacheMiss", err)
	}
}

func TestPendingMarkerBlocksCachingUntilCompleted(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	if err := s.PutScanCache(ctx, "key", []byte("stale"), time.Hour); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	pendingAt := clock.Now()
	if err := s.MarkScanCachePending(ctx, "key", "inv:key", pendingAt, time.Hour); err != nil {
		t.Fatalf("MarkScanCachePending: %v", err)
	}
	if _, err := s.GetScanCache(ctx, "key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("payload after pending marker: err = %v, want ErrCacheMiss", err)
	}
	marker, err := s.GetScanCache(ctx, "inv:key")
	if err != nil || string(marker.Payload) != "pending:"+pendingAt.Format(time.RFC3339Nano) {
		t.Fatalf("pending marker = %+v, %v", marker, err)
	}

	// A scan that starts AFTER the pending marker still cannot cache: the
	// mutation is in progress.
	clock.Advance(time.Second)
	afterStart := clock.Now()
	stored, err := s.PutScanCacheIfFresh(ctx, "key", []byte("mid-mutation"), time.Hour, "inv:key", afterStart)
	if err != nil {
		t.Fatalf("PutScanCacheIfFresh pending: %v", err)
	}
	if stored {
		t.Fatal("a scan running during a pending mutation stored a snapshot")
	}

	// Simulate a crash before completion: a payload exists alongside the
	// pending marker, and readers must refuse it.
	if err := s.PutScanCache(ctx, "key", []byte("crashed"), time.Hour); err != nil {
		t.Fatalf("PutScanCache crashed: %v", err)
	}
	if _, err := s.GetScanCacheIfFresh(ctx, "key", "inv:key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("GetScanCacheIfFresh under pending marker: err = %v, want ErrCacheMiss", err)
	}
	if _, err := s.GetScanCache(ctx, "key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("stale payload under pending marker was not removed: err = %v", err)
	}

	// Completing the mutation at the same instant as pending replaces it with
	// done (the pending marker must not stick forever on a fixed clock).
	doneAt := clock.Now()
	if err := s.InvalidateScanCacheWithMarker(ctx, "key", "inv:key", doneAt, time.Hour); err != nil {
		t.Fatalf("InvalidateScanCacheWithMarker: %v", err)
	}
	marker, err = s.GetScanCache(ctx, "inv:key")
	if err != nil || string(marker.Payload) != "done:"+doneAt.Format(time.RFC3339Nano) {
		t.Fatalf("done marker after pending = %+v, %v", marker, err)
	}

	// A scan that starts after completion caches again.
	clock.Advance(time.Second)
	stored, err = s.PutScanCacheIfFresh(ctx, "key", []byte("fresh"), time.Hour, "inv:key", clock.Now())
	if err != nil || !stored {
		t.Fatalf("PutScanCacheIfFresh after completion = (%v, %v), want (true, nil)", stored, err)
	}
	entry, err := s.GetScanCacheIfFresh(ctx, "key", "inv:key")
	if err != nil || string(entry.Payload) != "fresh" {
		t.Fatalf("GetScanCacheIfFresh after completion = %+v, %v", entry, err)
	}
}

func TestOlderDoneMarkerCannotClearNewerPendingMarker(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	t2 := clock.Now()
	if err := s.MarkScanCachePending(ctx, "key", "inv:key", t2, time.Hour); err != nil {
		t.Fatalf("MarkScanCachePending: %v", err)
	}
	// An earlier completion (for example a stale worker finishing first) must
	// never clear the newer pending marker.
	t1 := t2.Add(-time.Second)
	clock.Advance(500 * time.Millisecond)
	if err := s.InvalidateScanCacheWithMarker(ctx, "key", "inv:key", t1, time.Hour); err != nil {
		t.Fatalf("InvalidateScanCacheWithMarker: %v", err)
	}
	marker, err := s.GetScanCache(ctx, "inv:key")
	if err != nil {
		t.Fatalf("GetScanCache marker: %v", err)
	}
	if want := "pending:" + t2.Format(time.RFC3339Nano); string(marker.Payload) != want {
		t.Fatalf("marker payload = %q, want %q preserved", marker.Payload, want)
	}

	// The pending marker keeps blocking stale writes and stale reads.
	stored, err := s.PutScanCacheIfFresh(ctx, "key", []byte("stale"), time.Hour, "inv:key", t2.Add(time.Second))
	if err != nil {
		t.Fatalf("PutScanCacheIfFresh: %v", err)
	}
	if stored {
		t.Fatal("stale snapshot was stored while the newer pending marker was active")
	}
	if err := s.PutScanCache(ctx, "key", []byte("stale"), time.Hour); err != nil {
		t.Fatalf("PutScanCache: %v", err)
	}
	if _, err := s.GetScanCacheIfFresh(ctx, "key", "inv:key"); !errors.Is(err, ErrCacheMiss) {
		t.Fatalf("GetScanCacheIfFresh = %v, want ErrCacheMiss under the preserved pending marker", err)
	}

	// A genuinely newer completion replaces the pending marker.
	t3 := t2.Add(2 * time.Second)
	if err := s.InvalidateScanCacheWithMarker(ctx, "key", "inv:key", t3, time.Hour); err != nil {
		t.Fatalf("InvalidateScanCacheWithMarker newer: %v", err)
	}
	marker, err = s.GetScanCache(ctx, "inv:key")
	if err != nil || string(marker.Payload) != "done:"+t3.Format(time.RFC3339Nano) {
		t.Fatalf("marker after newer completion = %+v, %v", marker, err)
	}
	stored, err = s.PutScanCacheIfFresh(ctx, "key", []byte("fresh"), time.Hour, "inv:key", t3.Add(time.Second))
	if err != nil || !stored {
		t.Fatalf("PutScanCacheIfFresh after newer completion = (%v, %v), want (true, nil)", stored, err)
	}
}

func auditIDs(recs []AuditRecord) []int64 {
	out := make([]int64, len(recs))
	for i, r := range recs {
		out[i] = r.ID
	}
	return out
}
