package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// ErrInvalidAppLock is returned when an app lock record is missing its key.
var ErrInvalidAppLock = errors.New("store: invalid app lock")

// AppLock is a durable user lock on a running application. The lock is keyed
// by CanonicalLockKey (bundle:<id> or path:<path>) so multiple running
// instances of the same app share one lock.
type AppLock struct {
	LockKey    string    `json:"lock_key"`
	BundleID   string    `json:"bundle_id"`
	AppName    string    `json:"app_name"`
	BundlePath string    `json:"bundle_path"`
	CreatedAt  time.Time `json:"created_at"`
}

// ListAppLocks returns all user app locks ordered by lock_key. A database that
// predates the app_locks migration (read-only v1) is treated as having zero
// locks rather than failing or mutating state.
func (s *Store) ListAppLocks(ctx context.Context) ([]AppLock, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store: list app locks: %w", ErrClosed)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'app_locks'`,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return []AppLock{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: inspect app_locks table: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT lock_key, bundle_id, app_name, bundle_path, created_at FROM app_locks ORDER BY lock_key ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list app locks: %w", err)
	}
	defer rows.Close()

	locks := make([]AppLock, 0)
	for rows.Next() {
		var lock AppLock
		var created string
		if err := rows.Scan(&lock.LockKey, &lock.BundleID, &lock.AppName, &lock.BundlePath, &created); err != nil {
			return nil, fmt.Errorf("store: scan app lock: %w", err)
		}
		lock.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, fmt.Errorf("store: parse app lock created_at: %w", err)
		}
		locks = append(locks, lock)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate app locks: %w", err)
	}
	return locks, nil
}

// PutAppLock inserts or updates a user app lock. An existing lock's metadata
// (bundle_id, app_name, bundle_path) is refreshed while its original created_at
// timestamp is preserved.
func (s *Store) PutAppLock(ctx context.Context, lock AppLock) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("store: put app lock: %w", ErrClosed)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lock.LockKey = strings.TrimSpace(lock.LockKey)
	if lock.LockKey == "" {
		return fmt.Errorf("%w: lock_key is required", ErrInvalidAppLock)
	}
	created := lock.CreatedAt
	if created.IsZero() {
		created = s.now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_locks (
		lock_key, bundle_id, app_name, bundle_path, created_at
	) VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(lock_key) DO UPDATE SET
		bundle_id = excluded.bundle_id,
		app_name = excluded.app_name,
		bundle_path = excluded.bundle_path`,
		lock.LockKey, lock.BundleID, lock.AppName, lock.BundlePath, formatTime(created),
	)
	if err != nil {
		return fmt.Errorf("store: put app lock: %w", err)
	}
	return nil
}

// DeleteAppLock removes the lock with lockKey; removing an absent lock is a
// no-op.
func (s *Store) DeleteAppLock(ctx context.Context, lockKey string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("store: delete app lock: %w", ErrClosed)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lockKey = strings.TrimSpace(lockKey)
	if lockKey == "" {
		return fmt.Errorf("%w: lock_key is required", ErrInvalidAppLock)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM app_locks WHERE lock_key = ?`, lockKey); err != nil {
		return fmt.Errorf("store: delete app lock: %w", err)
	}
	return nil
}

// ClearAppLocks removes every user app lock.
func (s *Store) ClearAppLocks(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("store: clear app locks: %w", ErrClosed)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM app_locks`); err != nil {
		return fmt.Errorf("store: clear app locks: %w", err)
	}
	return nil
}

// ReadAppLocks reads app locks directly from the state database at path
// without creating the database or its parent directories. A missing database
// or a database without the app_locks table is treated as zero locks.
func ReadAppLocks(ctx context.Context, path string, opts ...Option) ([]AppLock, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("store: empty database path")
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return []AppLock{}, nil
			}
			return nil, fmt.Errorf("store: stat state database: %w", err)
		}
	}
	s, err := OpenReadOnly(path, opts...)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AppLock{}, nil
		}
		return nil, err
	}
	defer s.Close()
	return s.ListAppLocks(ctx)
}
