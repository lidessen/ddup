package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrLockHeld is returned when another process (or another open handle in
// this process) holds the state lock.
var ErrLockHeld = errors.New("store: process lock is held")

// ErrLockUnsupported is returned on platforms without flock support.
var ErrLockUnsupported = errors.New("store: process locking is not supported on this platform")

// LockMetadata is written into the lock file while the lock is held.
type LockMetadata struct {
	PID        int       `json:"pid"`
	AcquiredAt time.Time `json:"acquired_at"`
}

// ProcessLock is an exclusive OS file lock on the DDUP state lock file.
type ProcessLock struct {
	path string
	file *os.File
	mu   sync.Mutex
}

// DefaultLockPath returns ~/.ddup/state.lock for the given home directory.
func DefaultLockPath(homeDir string) (string, error) {
	if homeDir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("store: resolve home directory: %w", err)
		}
		homeDir = h
	}
	return filepath.Join(homeDir, ".ddup", "state.lock"), nil
}

// LockPathForDB derives the lock file path as a sibling of the database path:
// /x/state.db -> /x/state.lock, /x/custom -> /x/custom.lock.
func LockPathForDB(dbPath string) string {
	base := dbPath
	switch strings.ToLower(filepath.Ext(base)) {
	case ".db", ".sqlite", ".sqlite3":
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return base + ".lock"
}

// LockPath returns the lock file path.
func (l *ProcessLock) LockPath() string {
	if l == nil {
		return ""
	}
	return l.path
}

// ReadLockMetadata reads the metadata stored in the lock file, if any.
func ReadLockMetadata(lockPath string) (LockMetadata, error) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return LockMetadata{}, err
	}
	var meta LockMetadata
	if len(strings.TrimSpace(string(data))) == 0 {
		return meta, nil
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return LockMetadata{}, fmt.Errorf("store: parse lock metadata: %w", err)
	}
	return meta, nil
}

// Release unlocks and closes the lock file. It is safe to call more than once.
func (l *ProcessLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	unlockErr := unlockFile(l.file)
	closeErr := l.file.Close()
	l.file = nil
	return errors.Join(unlockErr, closeErr)
}

// TryAcquireProcessLock attempts to take the exclusive lock without waiting.
// If the lock is held it returns ErrLockHeld immediately.
func TryAcquireProcessLock(lockPath string) (*ProcessLock, error) {
	if strings.TrimSpace(lockPath) == "" {
		return nil, fmt.Errorf("store: empty lock path")
	}
	abs, err := filepath.Abs(lockPath)
	if err != nil {
		return nil, fmt.Errorf("store: resolve lock path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, fmt.Errorf("store: create lock directory: %w", err)
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: open lock file: %w", err)
	}
	if err := tryLockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	meta := LockMetadata{PID: os.Getpid(), AcquiredAt: time.Now().UTC()}
	if err := writeLockMetadata(f, meta); err != nil {
		_ = unlockFile(f)
		f.Close()
		return nil, err
	}
	return &ProcessLock{path: abs, file: f}, nil
}

// AcquireProcessLock waits for the exclusive lock until ctx is done. If ctx is
// already cancelled it fails immediately; if ctx has a deadline and the lock is
// still held, it returns an error wrapping both ErrLockHeld and ctx.Err().
func AcquireProcessLock(ctx context.Context, lockPath string) (*ProcessLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLockHeld, err)
	}
	const retryInterval = 25 * time.Millisecond
	for {
		lock, err := TryAcquireProcessLock(lockPath)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, ErrLockHeld) {
			return nil, err
		}
		timer := time.NewTimer(retryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("%w: %w", ErrLockHeld, ctx.Err())
		case <-timer.C:
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrLockHeld, err)
			}
		}
	}
}

func writeLockMetadata(f *os.File, meta LockMetadata) error {
	data, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("store: encode lock metadata: %w", err)
	}
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("store: truncate lock file: %w", err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		return fmt.Errorf("store: seek lock file: %w", err)
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("store: write lock metadata: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("store: sync lock file: %w", err)
	}
	return nil
}
