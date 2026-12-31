package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrationV2CreatesAppLocksAndPreservesV1Data(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")

	// Build a genuine v1 database using the v1 schema statements.
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, stmt := range migrations[0].statements {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("apply v1 statement: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)`, formatTime(time.Now())); err != nil {
		t.Fatalf("record v1: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO audit_log (entry_id, kind, action, risk, status, created_at)
		VALUES ('legacy', 'cleanup', 'clean', 'safe', 'success', ?)`, formatTime(time.Now())); err != nil {
		t.Fatalf("insert v1 audit: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw sqlite: %v", err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open v1 database: %v", err)
	}
	defer s.Close()

	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != 2 || SchemaVersion != 2 {
		t.Fatalf("SchemaVersion = %d (const %d), want 2", version, SchemaVersion)
	}
	var table string
	if err := s.db.QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'app_locks'`,
	).Scan(&table); err != nil {
		t.Fatalf("app_locks table missing: %v", err)
	}
	audit, err := s.QueryAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(audit) != 1 || audit[0].EntryID != "legacy" {
		t.Fatalf("v1 audit rows = %+v, want legacy row", audit)
	}
}

func TestAppLocksCRUDPreservesCreatedAtAndAudit(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	clock := newFakeClock(base)
	s, _ := openTestStore(t, clock)

	if err := s.PutAppLock(ctx, AppLock{
		LockKey:    "bundle:com.example.demo",
		BundleID:   "com.example.Demo",
		AppName:    "Demo",
		BundlePath: "/Applications/Demo.app",
	}); err != nil {
		t.Fatalf("PutAppLock insert: %v", err)
	}
	clock.Advance(time.Hour)
	if err := s.PutAppLock(ctx, AppLock{
		LockKey:    "bundle:com.example.demo",
		BundleID:   "com.example.Demo",
		AppName:    "Demo Renamed",
		BundlePath: "/Users/me/Applications/Demo.app",
		CreatedAt:  base.Add(5 * time.Hour),
	}); err != nil {
		t.Fatalf("PutAppLock update: %v", err)
	}
	if err := s.PutAppLock(ctx, AppLock{
		LockKey: "path:/opt/tools/helper",
		AppName: "helper",
	}); err != nil {
		t.Fatalf("PutAppLock second: %v", err)
	}

	locks, err := s.ListAppLocks(ctx)
	if err != nil {
		t.Fatalf("ListAppLocks: %v", err)
	}
	if len(locks) != 2 {
		t.Fatalf("locks = %+v, want 2", locks)
	}
	if locks[0].LockKey != "bundle:com.example.demo" {
		t.Fatalf("first lock key = %q", locks[0].LockKey)
	}
	if locks[0].AppName != "Demo Renamed" || locks[0].BundlePath != "/Users/me/Applications/Demo.app" {
		t.Errorf("metadata not refreshed: %+v", locks[0])
	}
	if !locks[0].CreatedAt.Equal(base) {
		t.Errorf("created_at = %v, want preserved %v", locks[0].CreatedAt, base)
	}
	if locks[1].AppName != "helper" || !locks[1].CreatedAt.Equal(base.Add(time.Hour)) {
		t.Errorf("second lock = %+v", locks[1])
	}

	// Lock operations must never touch audit_log.
	audit, err := s.QueryAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(audit) != 0 {
		t.Fatalf("app locks polluted audit_log: %+v", audit)
	}
	summary, err := s.AuditSummary(ctx)
	if err != nil {
		t.Fatalf("AuditSummary: %v", err)
	}
	if summary.CleanedBytes != 0 || summary.CleanedRuns != 0 || summary.UpgradedCount != 0 {
		t.Fatalf("app locks polluted audit summary: %+v", summary)
	}

	if err := s.DeleteAppLock(ctx, "bundle:com.example.demo"); err != nil {
		t.Fatalf("DeleteAppLock: %v", err)
	}
	if err := s.DeleteAppLock(ctx, "bundle:missing"); err != nil {
		t.Fatalf("DeleteAppLock absent: %v", err)
	}
	locks, err = s.ListAppLocks(ctx)
	if err != nil {
		t.Fatalf("ListAppLocks after delete: %v", err)
	}
	if len(locks) != 1 || locks[0].LockKey != "path:/opt/tools/helper" {
		t.Fatalf("locks after delete = %+v", locks)
	}

	if err := s.ClearAppLocks(ctx); err != nil {
		t.Fatalf("ClearAppLocks: %v", err)
	}
	locks, err = s.ListAppLocks(ctx)
	if err != nil {
		t.Fatalf("ListAppLocks after clear: %v", err)
	}
	if locks == nil || len(locks) != 0 {
		t.Fatalf("locks after clear = %#v, want empty non-nil", locks)
	}

	if err := s.PutAppLock(ctx, AppLock{LockKey: "  "}); !errors.Is(err, ErrInvalidAppLock) {
		t.Errorf("PutAppLock blank = %v, want ErrInvalidAppLock", err)
	}
	if err := s.DeleteAppLock(ctx, ""); !errors.Is(err, ErrInvalidAppLock) {
		t.Errorf("DeleteAppLock blank = %v, want ErrInvalidAppLock", err)
	}
}

func TestReadAppLocksMissingDatabaseDoesNotCreateIt(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state.db")

	locks, err := ReadAppLocks(ctx, path)
	if err != nil {
		t.Fatalf("ReadAppLocks missing: %v", err)
	}
	if len(locks) != 0 {
		t.Fatalf("ReadAppLocks missing = %+v, want zero locks", locks)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadAppLocks created database: stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadAppLocks created parent directory: stat err = %v", err)
	}
	if _, err := OpenReadOnly(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenReadOnly missing = %v, want ErrNotExist", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenReadOnly created database: stat err = %v", err)
	}
}

func TestReadAppLocksDoesNotMutateV1Database(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, stmt := range migrations[0].statements {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("apply v1: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)`, formatTime(time.Now())); err != nil {
		t.Fatalf("record v1: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read before: %v", err)
	}
	locks, err := ReadAppLocks(ctx, path)
	if err != nil {
		t.Fatalf("ReadAppLocks v1: %v", err)
	}
	if len(locks) != 0 {
		t.Fatalf("ReadAppLocks v1 = %+v, want zero", locks)
	}

	s, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly v1: %v", err)
	}
	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion read-only: %v", err)
	}
	if version != 1 {
		t.Fatalf("read-only v1 migrated to %d", version)
	}
	_ = s.Close()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("ReadAppLocks/OpenReadOnly mutated v1 database file")
	}
}
