package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLockPathHelpers(t *testing.T) {
	home := t.TempDir()
	dbPath, err := DefaultDBPath(home)
	if err != nil {
		t.Fatalf("DefaultDBPath: %v", err)
	}
	if want := filepath.Join(home, ".ddup", "state.db"); dbPath != want {
		t.Errorf("DefaultDBPath = %q, want %q", dbPath, want)
	}
	lockPath, err := DefaultLockPath(home)
	if err != nil {
		t.Fatalf("DefaultLockPath: %v", err)
	}
	if want := filepath.Join(home, ".ddup", "state.lock"); lockPath != want {
		t.Errorf("DefaultLockPath = %q, want %q", lockPath, want)
	}
	if got := LockPathForDB(dbPath); got != lockPath {
		t.Errorf("LockPathForDB(%q) = %q, want %q", dbPath, got, lockPath)
	}
	if got := LockPathForDB("/tmp/custom"); got != "/tmp/custom.lock" {
		t.Errorf("LockPathForDB(/tmp/custom) = %q", got)
	}
	if got := LockPathForDB("/tmp/.hidden"); got != "/tmp/.hidden.lock" {
		t.Errorf("LockPathForDB(/tmp/.hidden) = %q", got)
	}
	if got := LockPathForDB("/tmp/state.sqlite"); got != "/tmp/state.lock" {
		t.Errorf("LockPathForDB(/tmp/state.sqlite) = %q", got)
	}
}

func TestTryAcquireProcessLockContention(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "state", "state.lock")

	first, err := TryAcquireProcessLock(lockPath)
	if err != nil {
		t.Fatalf("TryAcquireProcessLock: %v", err)
	}
	if first.LockPath() != lockPath {
		t.Errorf("LockPath() = %q, want %q", first.LockPath(), lockPath)
	}

	meta, err := ReadLockMetadata(lockPath)
	if err != nil {
		t.Fatalf("ReadLockMetadata: %v", err)
	}
	if meta.PID != os.Getpid() {
		t.Errorf("metadata PID = %d, want %d", meta.PID, os.Getpid())
	}
	if meta.AcquiredAt.IsZero() || time.Since(meta.AcquiredAt) > time.Minute || time.Until(meta.AcquiredAt) > time.Minute {
		t.Errorf("metadata AcquiredAt = %v, want recent", meta.AcquiredAt)
	}

	// A second attempt (separate open file description) fails fast.
	if second, err := TryAcquireProcessLock(lockPath); !errors.Is(err, ErrLockHeld) {
		if second != nil {
			_ = second.Release()
		}
		t.Fatalf("second TryAcquireProcessLock = %v, want ErrLockHeld", err)
	}

	// Release is idempotent and allows reacquisition.
	if err := first.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}
	again, err := TryAcquireProcessLock(lockPath)
	if err != nil {
		t.Fatalf("TryAcquireProcessLock after release: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatalf("Release again: %v", err)
	}

	// Releasing a nil lock is safe.
	var nilLock *ProcessLock
	if err := nilLock.Release(); err != nil {
		t.Errorf("nil Release = %v", err)
	}
}

func TestAcquireProcessLockContext(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "state.lock")
	held, err := TryAcquireProcessLock(lockPath)
	if err != nil {
		t.Fatalf("TryAcquireProcessLock: %v", err)
	}
	defer held.Release()

	// Already-cancelled context fails immediately.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := AcquireProcessLock(cancelled, lockPath); !errors.Is(err, ErrLockHeld) || !errors.Is(err, context.Canceled) {
		t.Errorf("Acquire(cancelled) = %v, want ErrLockHeld + context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("cancelled acquire took too long: %v", elapsed)
	}

	// A deadline while the lock is held times out cleanly.
	ctx, cancelTimeout := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancelTimeout()
	start = time.Now()
	if _, err := AcquireProcessLock(ctx, lockPath); !errors.Is(err, ErrLockHeld) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Acquire(timeout) = %v, want ErrLockHeld + context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Errorf("timeout acquire elapsed = %v, want ~120ms", elapsed)
	}

	// Acquire succeeds once the holder releases.
	if err := held.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	acquired, err := AcquireProcessLock(ctx2, lockPath)
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	_ = acquired.Release()
}

func TestAcquireProcessLockWaitsForRelease(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "state.lock")
	held, err := TryAcquireProcessLock(lockPath)
	if err != nil {
		t.Fatalf("TryAcquireProcessLock: %v", err)
	}

	type result struct {
		lock *ProcessLock
		err  error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() {
		lock, err := AcquireProcessLock(ctx, lockPath)
		done <- result{lock, err}
	}()

	select {
	case r := <-done:
		t.Fatalf("Acquire returned while lock still held: %+v", r)
	case <-time.After(80 * time.Millisecond):
	}
	if err := held.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Acquire after release: %v", r.err)
		}
		if err := r.lock.Release(); err != nil {
			t.Fatalf("Release acquired: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Acquire did not complete after release")
	}
}

func TestProcessLockConcurrentTryAcquire(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "state.lock")
	const contenders = 8

	start := make(chan struct{})
	var wg sync.WaitGroup
	var successes atomic.Int32
	var lockMu sync.Mutex
	var winner *ProcessLock
	errs := make(chan error, contenders)
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			lock, err := TryAcquireProcessLock(lockPath)
			if err != nil {
				if !errors.Is(err, ErrLockHeld) {
					errs <- err
				}
				return
			}
			successes.Add(1)
			lockMu.Lock()
			winner = lock
			lockMu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("unexpected lock error: %v", err)
	}
	if got := successes.Load(); got != 1 {
		t.Errorf("successful TryAcquire count = %d, want 1", got)
	}
	if winner != nil {
		_ = winner.Release()
	}
}

func TestProcessLockMutualExclusion(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "state.lock")
	const workers = 6
	const iterations = 3

	var active atomic.Int32
	var maxActive atomic.Int32
	var total atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, workers*iterations)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				lock, err := AcquireProcessLock(ctx, lockPath)
				cancel()
				if err != nil {
					errs <- err
					continue
				}
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(2 * time.Millisecond)
				active.Add(-1)
				total.Add(1)
				if err := lock.Release(); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("mutual exclusion error: %v", err)
	}
	if got := maxActive.Load(); got != 1 {
		t.Errorf("max concurrent lock holders = %d, want 1", got)
	}
	if got := total.Load(); got != workers*iterations {
		t.Errorf("completed critical sections = %d, want %d", got, workers*iterations)
	}
}

func TestProcessLockInvalidPath(t *testing.T) {
	if _, err := TryAcquireProcessLock(""); err == nil {
		t.Error("TryAcquireProcessLock(empty) succeeded")
	}
}
