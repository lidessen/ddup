// Package store persists DDUP's local state in pure-Go SQLite
// (modernc.org/sqlite): the versioned schema, audit log, TTL scan cache, and
// an OS file lock that prevents overlapping executions.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store sentinel errors.
var (
	ErrInvalidRecord = errors.New("store: invalid audit record")
	ErrInvalidTTL    = errors.New("store: invalid cache TTL")
	ErrCacheMiss     = errors.New("store: scan cache miss")
	ErrCacheExpired  = errors.New("store: scan cache expired")
	ErrInvalidFilter = errors.New("store: invalid audit filter")
)

// timeLayout is fixed-width RFC3339 in UTC so stored timestamps compare
// lexicographically as well as parse cleanly.
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// DefaultLimit is applied to QueryAudit when Limit is zero.
const DefaultLimit = 100

// SchemaVersion is the latest schema migration version.
const SchemaVersion = 1

type migration struct {
	version    int
	statements []string
}

var migrations = []migration{
	{
		version: 1,
		statements: []string{
			`CREATE TABLE IF NOT EXISTS audit_log (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				entry_id TEXT NOT NULL,
				kind TEXT NOT NULL,
				action TEXT NOT NULL,
				risk TEXT NOT NULL,
				target TEXT NOT NULL DEFAULT '',
				bytes_reclaimed INTEGER NOT NULL DEFAULT 0,
				status TEXT NOT NULL,
				dry_run INTEGER NOT NULL DEFAULT 0,
				"error" TEXT NOT NULL DEFAULT '',
				metadata_json TEXT NOT NULL DEFAULT '{}',
				created_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_audit_log_entry_id ON audit_log(entry_id)`,
			`CREATE INDEX IF NOT EXISTS idx_audit_log_kind ON audit_log(kind)`,
			`CREATE INDEX IF NOT EXISTS idx_audit_log_status ON audit_log(status)`,
			`CREATE INDEX IF NOT EXISTS idx_audit_log_created_at ON audit_log(created_at)`,
			`CREATE TABLE IF NOT EXISTS scan_cache (
				cache_key TEXT PRIMARY KEY,
				payload_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				expires_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_scan_cache_expires_at ON scan_cache(expires_at)`,
		},
	},
}

// Store is a handle to the local SQLite state database.
type Store struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

// Option configures Open.
type Option func(*Store)

// WithNow injects a clock (used by tests to control TTL/expiry).
func WithNow(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// DefaultDBPath returns ~/.ddup/state.db for the given home directory.
func DefaultDBPath(homeDir string) (string, error) {
	if homeDir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("store: resolve home directory: %w", err)
		}
		homeDir = h
	}
	return filepath.Join(homeDir, ".ddup", "state.db"), nil
}

// Open opens (and creates if needed) the SQLite state database at path,
// enables WAL mode and a busy timeout, and applies versioned migrations.
func Open(path string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("store: empty database path")
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("store: resolve database path: %w", err)
		}
		path = abs
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("store: create state directory: %w", err)
		}
	}

	s := &Store{path: path, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}

	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: ping sqlite: %w", err)
	}
	s.db = db

	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func sqliteDSN(path string) string {
	if path == ":memory:" {
		return "file::memory:?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}

	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}

	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin migration %d: %w", m.version, err)
		}
		if err := applyMigration(ctx, tx, m, s.now()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %d: %w", m.version, err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, tx *sql.Tx, m migration, now time.Time) error {
	for _, stmt := range m.statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: migration %d: %w", m.version, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
		m.version, formatTime(now),
	); err != nil {
		return fmt.Errorf("store: record migration %d: %w", m.version, err)
	}
	return nil
}

// SchemaVersion returns the highest applied migration version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("store: read schema version: %w", err)
	}
	return v, nil
}

// Path returns the database path.
func (s *Store) Path() string { return s.path }

// Close closes the underlying database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// AuditRecord is one row of the append-only audit log.
type AuditRecord struct {
	ID             int64     `json:"id"`
	EntryID        string    `json:"entry_id"`
	Kind           string    `json:"kind"`
	Action         string    `json:"action"`
	Risk           string    `json:"risk"`
	Target         string    `json:"target"`
	BytesReclaimed int64     `json:"bytes_reclaimed"`
	Status         string    `json:"status"`
	DryRun         bool      `json:"dry_run"`
	Error          string    `json:"error"`
	MetadataJSON   string    `json:"metadata_json"`
	CreatedAt      time.Time `json:"created_at"`
}

// AuditFilter filters QueryAudit results. Zero values mean "no filter";
// Limit == 0 applies DefaultLimit.
type AuditFilter struct {
	EntryID string
	Kind    string
	Status  string
	Limit   int
	Since   time.Time
}

// RecordAudit validates and appends an audit record, returning its ID.
// CreatedAt defaults to the store clock when zero.
func (s *Store) RecordAudit(ctx context.Context, rec AuditRecord) (int64, error) {
	if err := validateAuditRecord(&rec, s.now()); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO audit_log (
		entry_id, kind, action, risk, target, bytes_reclaimed, status, dry_run, "error", metadata_json, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.EntryID, rec.Kind, rec.Action, rec.Risk, rec.Target, rec.BytesReclaimed,
		rec.Status, boolToInt(rec.DryRun), rec.Error, rec.MetadataJSON, formatTime(rec.CreatedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("store: record audit: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: record audit id: %w", err)
	}
	return id, nil
}

func validateAuditRecord(rec *AuditRecord, now time.Time) error {
	if strings.TrimSpace(rec.EntryID) == "" {
		return fmt.Errorf("%w: entry_id is required", ErrInvalidRecord)
	}
	if rec.Kind != "cleanup" && rec.Kind != "upgrade" {
		return fmt.Errorf("%w: kind %q must be cleanup or upgrade", ErrInvalidRecord, rec.Kind)
	}
	if strings.TrimSpace(rec.Action) == "" {
		return fmt.Errorf("%w: action is required", ErrInvalidRecord)
	}
	switch rec.Risk {
	case "safe", "caution", "destructive":
	default:
		return fmt.Errorf("%w: risk %q must be safe, caution, or destructive", ErrInvalidRecord, rec.Risk)
	}
	if strings.TrimSpace(rec.Status) == "" {
		return fmt.Errorf("%w: status is required", ErrInvalidRecord)
	}
	if rec.BytesReclaimed < 0 {
		return fmt.Errorf("%w: bytes_reclaimed must be >= 0", ErrInvalidRecord)
	}
	if rec.MetadataJSON == "" {
		rec.MetadataJSON = "{}"
	} else if !json.Valid([]byte(rec.MetadataJSON)) {
		return fmt.Errorf("%w: metadata_json is not valid JSON", ErrInvalidRecord)
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now.UTC()
	} else {
		rec.CreatedAt = rec.CreatedAt.UTC()
	}
	return nil
}

// QueryAudit returns audit records matching the filter, newest first.
func (s *Store) QueryAudit(ctx context.Context, f AuditFilter) ([]AuditRecord, error) {
	if f.Limit < 0 {
		return nil, fmt.Errorf("%w: limit must be >= 0", ErrInvalidFilter)
	}
	limit := f.Limit
	if limit == 0 {
		limit = DefaultLimit
	}

	var where []string
	var args []any
	if f.EntryID != "" {
		where = append(where, "entry_id = ?")
		args = append(args, f.EntryID)
	}
	if f.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.Status != "" {
		where = append(where, "status = ?")
		args = append(args, f.Status)
	}
	if !f.Since.IsZero() {
		where = append(where, "created_at >= ?")
		args = append(args, formatTime(f.Since))
	}

	query := `SELECT id, entry_id, kind, action, risk, target, bytes_reclaimed, status, dry_run, "error", metadata_json, created_at FROM audit_log`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: query audit: %w", err)
	}
	defer rows.Close()

	records := make([]AuditRecord, 0)
	for rows.Next() {
		var rec AuditRecord
		var dryRun int
		var created string
		if err := rows.Scan(
			&rec.ID, &rec.EntryID, &rec.Kind, &rec.Action, &rec.Risk, &rec.Target,
			&rec.BytesReclaimed, &rec.Status, &dryRun, &rec.Error, &rec.MetadataJSON, &created,
		); err != nil {
			return nil, fmt.Errorf("store: scan audit row: %w", err)
		}
		rec.DryRun = dryRun != 0
		rec.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, fmt.Errorf("store: parse audit created_at: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate audit rows: %w", err)
	}
	return records, nil
}

// ScanCacheEntry is a cached scan result with an expiry.
type ScanCacheEntry struct {
	Key       string
	Payload   []byte
	CreatedAt time.Time
	ExpiresAt time.Time
}

// PutScanCache stores or replaces a cache entry that expires after ttl.
func (s *Store) PutScanCache(ctx context.Context, key string, payload []byte, ttl time.Duration) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("store: scan cache key is required")
	}
	if ttl <= 0 {
		return fmt.Errorf("%w: ttl must be > 0", ErrInvalidTTL)
	}
	now := s.now().UTC()
	expires := now.Add(ttl)
	_, err := s.db.ExecContext(ctx, `INSERT INTO scan_cache (cache_key, payload_json, created_at, expires_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET
			payload_json = excluded.payload_json,
			created_at = excluded.created_at,
			expires_at = excluded.expires_at`,
		key, string(payload), formatTime(now), formatTime(expires),
	)
	if err != nil {
		return fmt.Errorf("store: put scan cache: %w", err)
	}
	return nil
}

// GetScanCache returns a cache entry. Missing entries return ErrCacheMiss;
// expired entries are removed and return ErrCacheExpired.
func (s *Store) GetScanCache(ctx context.Context, key string) (*ScanCacheEntry, error) {
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("store: scan cache key is required")
	}
	var entry ScanCacheEntry
	var payload, created, expires string
	err := s.db.QueryRowContext(ctx,
		`SELECT cache_key, payload_json, created_at, expires_at FROM scan_cache WHERE cache_key = ?`, key,
	).Scan(&entry.Key, &payload, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCacheMiss
	}
	if err != nil {
		return nil, fmt.Errorf("store: get scan cache: %w", err)
	}
	entry.Payload = []byte(payload)
	if entry.CreatedAt, err = parseTime(created); err != nil {
		return nil, fmt.Errorf("store: parse scan cache created_at: %w", err)
	}
	if entry.ExpiresAt, err = parseTime(expires); err != nil {
		return nil, fmt.Errorf("store: parse scan cache expires_at: %w", err)
	}
	if !s.now().UTC().Before(entry.ExpiresAt) {
		// Delete only the exact row version we observed. A concurrent
		// PutScanCache refresh replaces created_at/expires_at, so matching
		// them prevents this cleanup from deleting a fresh entry.
		if _, delErr := s.db.ExecContext(ctx,
			`DELETE FROM scan_cache WHERE cache_key = ? AND created_at = ? AND expires_at = ?`,
			key, created, expires,
		); delErr != nil {
			return nil, fmt.Errorf("store: delete expired scan cache: %w", delErr)
		}
		return nil, ErrCacheExpired
	}
	return &entry, nil
}

// InvalidateScanCache removes a cache entry; it is a no-op if absent.
func (s *Store) InvalidateScanCache(ctx context.Context, key string) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("store: scan cache key is required")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM scan_cache WHERE cache_key = ?`, key); err != nil {
		return fmt.Errorf("store: invalidate scan cache: %w", err)
	}
	return nil
}

// PruneExpiredCache removes all expired cache entries and returns how many
// were deleted.
func (s *Store) PruneExpiredCache(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM scan_cache WHERE expires_at <= ?`, formatTime(s.now().UTC()))
	if err != nil {
		return 0, fmt.Errorf("store: prune expired scan cache: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: prune expired scan cache count: %w", err)
	}
	return n, nil
}

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err == nil {
		return t.UTC(), nil
	}
	t, err = time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
