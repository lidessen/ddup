package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAuditSummaryEmpty(t *testing.T) {
	s, _ := openTestStore(t, nil)
	ctx := context.Background()

	got, err := s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("AuditSummary: %v", err)
	}
	if got.CleanedBytes != 0 || got.UpgradedCount != 0 || got.CleanedRuns != 0 {
		t.Errorf("empty summary counts = %+v, want zeros", got)
	}
	if !got.LastCleanupAt.IsZero() || !got.LastUpgradeAt.IsZero() {
		t.Errorf("empty summary times = (%v, %v), want zero", got.LastCleanupAt, got.LastUpgradeAt)
	}

	// A nil context is tolerated rather than panicking in database/sql.
	if _, err := s.AuditSummary(nil); err != nil {
		t.Errorf("AuditSummary(nil ctx): %v", err)
	}
}

func TestAuditSummaryNilAndClosedStore(t *testing.T) {
	ctx := context.Background()

	var nilStore *Store
	if _, err := nilStore.AuditSummary(ctx); !errors.Is(err, ErrClosed) {
		t.Errorf("nil store AuditSummary = %v, want ErrClosed", err)
	}
	if _, err := (&Store{}).AuditSummary(ctx); !errors.Is(err, ErrClosed) {
		t.Errorf("zero store AuditSummary = %v, want ErrClosed", err)
	}

	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := s.AuditSummary(ctx)
	if err == nil {
		t.Fatal("closed store AuditSummary succeeded")
	}
	if got != (AuditSummary{}) {
		t.Errorf("closed store returned partial summary: %+v", got)
	}
}

func TestAuditSummaryCancelledContext(t *testing.T) {
	s, _ := openTestStore(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.AuditSummary(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled AuditSummary = %v, want context.Canceled", err)
	}
}

func TestAuditSummaryAggregatesBeyondQueryLimit(t *testing.T) {
	base := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	record := func(rec AuditRecord) {
		t.Helper()
		if _, err := s.RecordAudit(ctx, rec); err != nil {
			t.Fatalf("RecordAudit(%+v): %v", rec, err)
		}
	}

	var wantCleaned int64
	successStatuses := []string{"success", "ok", "COMPLETED", "Succeeded"}
	// Run A: 50 rows sharing run_id "run-a" spread over 25 seconds.
	for i := 0; i < 50; i++ {
		bytes := int64((i%10)+1) * 100
		wantCleaned += bytes
		record(AuditRecord{
			EntryID:        fmt.Sprintf("cleanup-a-%d", i),
			Kind:           "cleanup",
			Action:         "clean",
			Risk:           "safe",
			BytesReclaimed: bytes,
			Status:         successStatuses[i%len(successStatuses)],
			MetadataJSON:   fmt.Sprintf(`{"run_id":"run-a","entry":%d}`, i),
			CreatedAt:      base.Add(time.Duration(i) * 500 * time.Millisecond),
		})
	}
	// Run B: 40 rows with a numeric run_id.
	for i := 0; i < 40; i++ {
		bytes := int64((i%7)+1) * 250
		wantCleaned += bytes
		record(AuditRecord{
			EntryID:        fmt.Sprintf("cleanup-b-%d", i),
			Kind:           "cleanup",
			Action:         "clean",
			Risk:           "safe",
			BytesReclaimed: bytes,
			Status:         "success",
			MetadataJSON:   fmt.Sprintf(`{"run_id":42,"entry":%d}`, i),
			CreatedAt:      base.Add(10*time.Minute + time.Duration(i)*250*time.Millisecond),
		})
	}
	// Unkeyed rows: 20 clustered at base+20m, 20 clustered at base+30m.
	for i := 0; i < 20; i++ {
		bytes := int64(1000 + i)
		wantCleaned += bytes
		record(AuditRecord{
			EntryID:        fmt.Sprintf("cleanup-unkeyed-1-%d", i),
			Kind:           "cleanup",
			Action:         "clean",
			Risk:           "safe",
			BytesReclaimed: bytes,
			Status:         "success",
			MetadataJSON:   fmt.Sprintf(`{"entry":%d}`, i),
			CreatedAt:      base.Add(20*time.Minute + time.Duration(i)*time.Second),
		})
	}
	for i := 0; i < 20; i++ {
		bytes := int64(2000 + i)
		wantCleaned += bytes
		record(AuditRecord{
			EntryID:        fmt.Sprintf("cleanup-unkeyed-2-%d", i),
			Kind:           "cleanup",
			Action:         "clean",
			Risk:           "safe",
			BytesReclaimed: bytes,
			Status:         "success",
			MetadataJSON:   `{"entry":"second-session"}`,
			CreatedAt:      base.Add(30*time.Minute + time.Duration(i)*time.Second),
		})
	}
	// Last successful cleanup (its own run_id) and last successful upgrades.
	wantCleaned += 777
	record(AuditRecord{
		EntryID: "cleanup-last", Kind: "cleanup", Action: "clean", Risk: "safe",
		BytesReclaimed: 777, Status: "ok",
		MetadataJSON: `{"run_id":"run-last"}`, CreatedAt: base.Add(45 * time.Minute),
	})
	record(AuditRecord{
		EntryID: "upgrade-1", Kind: "upgrade", Action: "upgrade", Risk: "caution",
		Status: "success", CreatedAt: base.Add(5 * time.Minute),
	})
	record(AuditRecord{
		EntryID: "upgrade-2", Kind: "upgrade", Action: "upgrade", Risk: "caution",
		Status: "ok", CreatedAt: base.Add(20 * time.Minute),
	})
	record(AuditRecord{
		EntryID: "upgrade-3", Kind: "upgrade", Action: "upgrade", Risk: "caution",
		Status: "completed", CreatedAt: base.Add(15 * time.Minute),
	})

	// Excluded rows: dry-run flags, non-success statuses, and bytes/upgrade
	// noise that must not move the totals or last timestamps.
	excluded := []AuditRecord{
		{EntryID: "dry", Kind: "cleanup", Action: "clean", Risk: "safe", BytesReclaimed: 999999, Status: "success", DryRun: true, MetadataJSON: `{"run_id":"dry"}`, CreatedAt: base.Add(2 * time.Hour)},
		{EntryID: "fail", Kind: "cleanup", Action: "clean", Risk: "safe", BytesReclaimed: 888888, Status: "failed", MetadataJSON: `{"run_id":"fail"}`, CreatedAt: base.Add(2 * time.Hour)},
		{EntryID: "err", Kind: "cleanup", Action: "clean", Risk: "safe", BytesReclaimed: 777777, Status: "error", CreatedAt: base.Add(2 * time.Hour)},
		{EntryID: "skip", Kind: "cleanup", Action: "clean", Risk: "safe", BytesReclaimed: 666666, Status: "skipped", CreatedAt: base.Add(2 * time.Hour)},
		{EntryID: "dry-status", Kind: "cleanup", Action: "clean", Risk: "safe", BytesReclaimed: 555555, Status: "dry-run", CreatedAt: base.Add(2 * time.Hour)},
		{EntryID: "partial", Kind: "cleanup", Action: "clean", Risk: "safe", BytesReclaimed: 444444, Status: "partial", CreatedAt: base.Add(2 * time.Hour)},
		{EntryID: "up-dry", Kind: "upgrade", Action: "upgrade", Risk: "caution", Status: "success", DryRun: true, CreatedAt: base.Add(3 * time.Hour)},
		{EntryID: "up-fail", Kind: "upgrade", Action: "upgrade", Risk: "caution", Status: "failed", CreatedAt: base.Add(3 * time.Hour)},
		{EntryID: "up-err", Kind: "upgrade", Action: "upgrade", Risk: "caution", Status: "error", CreatedAt: base.Add(3 * time.Hour)},
		{EntryID: "up-skip", Kind: "upgrade", Action: "upgrade", Risk: "caution", Status: "skipped", CreatedAt: base.Add(3 * time.Hour)},
	}
	for _, rec := range excluded {
		record(rec)
	}

	got, err := s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("AuditSummary: %v", err)
	}

	// Confirm the summary actually bypasses QueryAudit's 100-row cap.
	page, err := s.QueryAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(page) != DefaultLimit {
		t.Fatalf("QueryAudit default page = %d rows, want %d", len(page), DefaultLimit)
	}
	if got.CleanedBytes != wantCleaned {
		t.Errorf("CleanedBytes = %d, want %d", got.CleanedBytes, wantCleaned)
	}
	if got.UpgradedCount != 3 {
		t.Errorf("UpgradedCount = %d, want 3", got.UpgradedCount)
	}
	// run-a, numeric 42, two unkeyed sessions, run-last.
	if got.CleanedRuns != 5 {
		t.Errorf("CleanedRuns = %d, want 5", got.CleanedRuns)
	}
	wantCleanup := base.Add(45 * time.Minute)
	if !got.LastCleanupAt.Equal(wantCleanup) || got.LastCleanupAt.Location() != time.UTC {
		t.Errorf("LastCleanupAt = %v (loc %v), want %v UTC", got.LastCleanupAt, got.LastCleanupAt.Location(), wantCleanup)
	}
	wantUpgrade := base.Add(20 * time.Minute)
	if !got.LastUpgradeAt.Equal(wantUpgrade) || got.LastUpgradeAt.Location() != time.UTC {
		t.Errorf("LastUpgradeAt = %v (loc %v), want %v UTC", got.LastUpgradeAt, got.LastUpgradeAt.Location(), wantUpgrade)
	}
}

func TestAuditSummaryRunIDGroupingAndTimestampClustering(t *testing.T) {
	base := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	insert := func(metadata string, created time.Time) {
		t.Helper()
		if _, err := s.RecordAudit(ctx, AuditRecord{
			EntryID: "cleanup", Kind: "cleanup", Action: "clean", Risk: "safe",
			BytesReclaimed: 10, Status: "success", MetadataJSON: metadata, CreatedAt: created,
		}); err != nil {
			t.Fatalf("RecordAudit(%s): %v", metadata, err)
		}
	}

	// Same run_id far apart in time is still one run.
	insert(`{"run_id":"far-apart"}`, base)
	insert(`{"run_id":"far-apart"}`, base.Add(4*time.Hour))
	// Numeric run_id and whitespace-padded run_id collapse to their canonical keys.
	insert(`{"run_id":7}`, base)
	insert(`{"run_id":7}`, base.Add(time.Hour))
	insert(`{"run_id":"  padded  "}`, base)
	insert(`{"run_id":"padded"}`, base.Add(time.Hour))

	// Unkeyed rows: consecutive gaps <= cleanupSessionWindow stay in one
	// session; a gap larger than the window starts a new one.
	t0 := base.Add(10 * time.Hour)
	insert(`{"entry":1}`, t0)
	insert(`{"entry":2}`, t0.Add(30*time.Second))
	insert(`{"entry":3}`, t0.Add(90*time.Second)) // exactly cleanupSessionWindow after previous
	insert(`{"entry":4}`, t0.Add(90*time.Second+cleanupSessionWindow+time.Second))
	// Empty/whitespace/null/non-object run_id values fall back to timestamp
	// clustering; identical timestamps group into the same session.
	t1 := base.Add(12 * time.Hour)
	insert(`{"run_id":""}`, t1)
	insert(`{"run_id":"   "}`, t1)
	insert(`{"run_id":null}`, t1.Add(time.Second))

	got, err := s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("AuditSummary: %v", err)
	}
	// 3 keyed runs + 3 unkeyed sessions (two in the t0 cluster, one at t1).
	if got.CleanedRuns != 6 {
		t.Errorf("CleanedRuns = %d, want 6", got.CleanedRuns)
	}

	// Malformed metadata inserted directly (bypassing RecordAudit validation)
	// must not break aggregation; it clusters by timestamp like unkeyed rows.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO audit_log (
		entry_id, kind, action, risk, target, bytes_reclaimed, status, dry_run, "error", metadata_json, created_at
	) VALUES ('raw', 'cleanup', 'clean', 'safe', '', 50, 'success', 0, '', '{not-json', ?)`,
		formatTime(base.Add(13*time.Hour)),
	); err != nil {
		t.Fatalf("raw insert: %v", err)
	}
	got, err = s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("AuditSummary after malformed metadata: %v", err)
	}
	if got.CleanedRuns != 7 {
		t.Errorf("CleanedRuns after malformed metadata = %d, want 7", got.CleanedRuns)
	}
	if got.CleanedBytes != 10*13+50 {
		t.Errorf("CleanedBytes = %d, want %d", got.CleanedBytes, 10*13+50)
	}
}

func TestAuditSummaryStatusCaseInsensitiveAndLatestFiltered(t *testing.T) {
	base := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	rows := []struct {
		kind    string
		status  string
		bytes   int64
		dry     bool
		created time.Time
	}{
		{"cleanup", "OK", 100, false, base},
		{"cleanup", "Success", 200, false, base.Add(time.Minute)},
		{"cleanup", "succeeded", 300, false, base.Add(2 * time.Minute)},
		{"cleanup", "Completed", 400, false, base.Add(3 * time.Minute)},
		{"cleanup", "failed", 900, false, base.Add(time.Hour)},
		{"cleanup", "SUCCESS", 800, true, base.Add(time.Hour)},
		{"upgrade", "ok", 0, false, base.Add(4 * time.Minute)},
		{"upgrade", "Failed", 0, false, base.Add(2 * time.Hour)},
	}
	for i, row := range rows {
		if _, err := s.RecordAudit(ctx, AuditRecord{
			EntryID: fmt.Sprintf("e-%d", i), Kind: row.kind, Action: row.kind, Risk: "safe",
			BytesReclaimed: row.bytes, Status: row.status, DryRun: row.dry, CreatedAt: row.created,
		}); err != nil {
			t.Fatalf("RecordAudit row %d: %v", i, err)
		}
	}

	got, err := s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("AuditSummary: %v", err)
	}
	if got.CleanedBytes != 1000 {
		t.Errorf("CleanedBytes = %d, want 1000", got.CleanedBytes)
	}
	if got.UpgradedCount != 1 {
		t.Errorf("UpgradedCount = %d, want 1", got.UpgradedCount)
	}
	// Four unkeyed cleanup rows all within one minute of each other.
	if got.CleanedRuns != 1 {
		t.Errorf("CleanedRuns = %d, want 1", got.CleanedRuns)
	}
	if want := base.Add(3 * time.Minute); !got.LastCleanupAt.Equal(want) {
		t.Errorf("LastCleanupAt = %v, want %v", got.LastCleanupAt, want)
	}
	if want := base.Add(4 * time.Minute); !got.LastUpgradeAt.Equal(want) {
		t.Errorf("LastUpgradeAt = %v, want %v", got.LastUpgradeAt, want)
	}
}

// TestAuditSummarySnapshotConsistencyUnderConcurrentAppends proves the totals
// query and the run-count query observe one snapshot: every row carries a
// distinct run_id and a fixed byte count, so CleanedBytes must always be
// exactly CleanedRuns*bytesPerRow no matter how many appends commit while the
// summary is being computed.
func TestAuditSummarySnapshotConsistencyUnderConcurrentAppends(t *testing.T) {
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)
	ctx := context.Background()

	const rows = 400
	const bytesPerRow = int64(1024)

	firstRead := make(chan struct{})
	writerDone := make(chan struct{})
	var writerOnce sync.Once
	var writerErr error
	go func() {
		defer close(writerDone)
		<-firstRead // guarantee the reader overlaps the appends
		for i := 0; i < rows; i++ {
			if _, err := s.RecordAudit(ctx, AuditRecord{
				EntryID:        fmt.Sprintf("concurrent-%d", i),
				Kind:           "cleanup",
				Action:         "clean",
				Risk:           "safe",
				BytesReclaimed: bytesPerRow,
				Status:         "success",
				MetadataJSON:   fmt.Sprintf(`{"run_id":"run-%d"}`, i),
				CreatedAt:      base.Add(time.Duration(i) * time.Second),
			}); err != nil {
				writerErr = err
				return
			}
		}
	}()

	reads := 0
	var prev AuditSummary
	for {
		select {
		case <-writerDone:
			goto verify
		default:
		}
		got, err := s.AuditSummary(ctx)
		if err != nil {
			t.Fatalf("AuditSummary: %v", err)
		}
		reads++
		if got.CleanedBytes != got.CleanedRuns*bytesPerRow {
			t.Fatalf("inconsistent snapshot after %d reads: CleanedBytes=%d CleanedRuns=%d (want bytes = runs*%d)",
				reads, got.CleanedBytes, got.CleanedRuns, bytesPerRow)
		}
		if got.CleanedBytes < prev.CleanedBytes || got.CleanedRuns < prev.CleanedRuns {
			t.Fatalf("summary went backwards after %d reads: %+v then %+v", reads, prev, got)
		}
		prev = got
		writerOnce.Do(func() { close(firstRead) })
	}

verify:
	if writerErr != nil {
		t.Fatalf("RecordAudit: %v", writerErr)
	}
	if reads < 2 {
		t.Fatalf("only %d summary read(s); want the reader to overlap the appends", reads)
	}
	final, err := s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("final AuditSummary: %v", err)
	}
	if final.CleanedRuns != rows || final.CleanedBytes != rows*bytesPerRow {
		t.Errorf("final summary = %+v, want %d runs and %d bytes", final, rows, rows*bytesPerRow)
	}
	if !final.LastCleanupAt.Equal(base.Add((rows - 1) * time.Second)) {
		t.Errorf("LastCleanupAt = %v, want %v", final.LastCleanupAt, base.Add((rows-1)*time.Second))
	}
}
