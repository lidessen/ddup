package tui

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/engine"
	"github.com/lidessen/ddup/internal/registry"
)

// cleanupExecutionRunner drives a cleanup scan -> plan -> confirm -> execute
// flow, waits for the execution goroutine to start, then quits the TUI.
func cleanupExecutionRunner(started <-chan struct{}) func(context.Context, tea.Model) error {
	return func(_ context.Context, model tea.Model) error {
		m := model.(*Model)
		send(m, tea.WindowSizeMsg{Width: 140, Height: 40})
		press(m, "2")
		send(m, scanResultMsg{kind: registry.KindCleanup, report: sampleScanReport()})
		planCmd := press(m, "enter")
		if planCmd == nil {
			return errors.New("enter returned nil plan command")
		}
		_, confirmCmd := m.Update(planCmd())
		if confirmCmd == nil {
			return errors.New("plan result did not open confirmation")
		}
		m.Update(confirmCmd())
		action := press(m, "y")
		if action == nil {
			return errors.New("confirm y returned nil action")
		}
		if _, cmd := m.Update(action()); cmd == nil {
			return errors.New("execute request did not start streaming")
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			return errors.New("execution goroutine did not start")
		}
		if cmd := press(m, "q"); cmd == nil {
			return errors.New("q returned nil command")
		}
		return nil
	}
}

// TestRunGracefulShutdownWaitsForExecutionAuditWrite verifies that Run does
// not return (and therefore the CLI cannot close SQLite) until an in-flight
// engine execution has completed its audit write and lock cleanup.
func TestRunGracefulShutdownWaitsForExecutionAuditWrite(t *testing.T) {
	started := make(chan struct{})
	ctxCanceled := make(chan struct{})
	auditGate := make(chan struct{})
	var auditDone atomic.Bool

	eng := &fakeEngine{}
	eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
		return samplePlan(req.DryRun), nil
	}
	eng.executeFn = func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
		close(started)
		<-ctx.Done()
		close(ctxCanceled)
		<-auditGate
		// Simulated engine audit write + flock release happening after cancel.
		auditDone.Store(true)
		return sampleReport(), nil
	}

	resultCh := make(chan error, 1)
	go func() {
		resultCh <- Run(context.Background(), Options{
			Entries:    sampleEntries(),
			Engine:     eng,
			runProgram: cleanupExecutionRunner(started),
		})
	}()

	select {
	case <-ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("execution context was not canceled on quit")
	}
	select {
	case err := <-resultCh:
		t.Fatalf("Run returned before in-flight execution finished audit/cleanup: %v", err)
	default:
	}
	if auditDone.Load() {
		t.Fatal("audit gate was bypassed")
	}
	close(auditGate)
	select {
	case err := <-resultCh:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after execution finished")
	}
	if !auditDone.Load() {
		t.Fatal("Run returned before the audit write/cleanup completed")
	}
	if got := len(eng.executes()); got != 1 {
		t.Fatalf("execute calls = %d, want 1", got)
	}
}

// TestRunSurfacesExecutionFailuresRecordedDuringShutdown proves that an audit
// write or flock release failure discovered while an in-flight execution
// winds down is returned from Run instead of being swallowed by the quit path,
// while a clean context cancellation stays benign.
func TestRunSurfacesExecutionFailuresRecordedDuringShutdown(t *testing.T) {
	auditErr := errors.New("disk full")
	lockErr := errors.New("flock release failed")
	cases := []struct {
		name    string
		result  func(ctx context.Context) error
		wantErr error
	}{
		{
			name: "clean cancellation",
			result: func(ctx context.Context) error {
				return fmt.Errorf("engine: execute: %w", ctx.Err())
			},
		},
		{
			name: "audit write failure joined with cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: audit log write failed: %w", auditErr),
				)
			},
			wantErr: auditErr,
		},
		{
			name: "audit write deadline exceeded joined with cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: audit log write failed: %w", context.DeadlineExceeded),
				)
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "audit write failure wrapping cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: audit log write failed: %w", context.Canceled),
				)
			},
			wantErr: context.Canceled,
		},
		{
			name: "lock release failure wrapping cancellation",
			result: func(ctx context.Context) error {
				return errors.Join(
					fmt.Errorf("engine: execute: %w", ctx.Err()),
					fmt.Errorf("engine: release state lock: %w", context.Canceled),
				)
			},
			wantErr: context.Canceled,
		},
		{
			name: "deadline exceeded without audit failure",
			result: func(ctx context.Context) error {
				return fmt.Errorf("engine: execute: %w", context.DeadlineExceeded)
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "lock release failure",
			result: func(ctx context.Context) error {
				return fmt.Errorf("engine: release state lock: %w", lockErr)
			},
			wantErr: lockErr,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			eng := &fakeEngine{}
			eng.planFn = func(_ *engine.ScanReport, req engine.PlanRequest) (*engine.Plan, error) {
				return samplePlan(req.DryRun), nil
			}
			eng.executeFn = func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
				close(started)
				<-ctx.Done()
				if err := tc.result(ctx); err != nil {
					return sampleReport(), err
				}
				return sampleReport(), nil
			}

			errCh := make(chan error, 1)
			go func() {
				errCh <- Run(context.Background(), Options{
					Entries:    sampleEntries(),
					Engine:     eng,
					runProgram: cleanupExecutionRunner(started),
				})
			}()
			select {
			case err := <-errCh:
				if tc.wantErr == nil {
					if err != nil {
						t.Fatalf("Run = %v, want nil", err)
					}
					return
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Run = %v, want error wrapping %v", err, tc.wantErr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Run did not return after shutdown")
			}
		})
	}
}

// TestModelShutdownReturnsInFlightExecutionAuditError verifies Shutdown itself
// waits for an in-flight execution and returns its audit failure rather than
// nil, including on repeated calls.
func TestModelShutdownReturnsInFlightExecutionAuditError(t *testing.T) {
	auditErr := errors.New("sqlite busy")
	started := make(chan struct{})
	eng := &fakeEngine{
		executeFn: func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
			close(started)
			<-ctx.Done()
			return sampleReport(), fmt.Errorf("engine: audit log write failed: %w", auditErr)
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	tab := cleanupTab(m)
	if cmd := tab.startExecute(samplePlan(false)); cmd == nil {
		t.Fatal("startExecute returned nil command")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("execution goroutine did not start")
	}
	if err := m.Shutdown(); !errors.Is(err, auditErr) {
		t.Fatalf("Shutdown = %v, want error wrapping %v", err, auditErr)
	}
	if err := m.Shutdown(); !errors.Is(err, auditErr) {
		t.Fatalf("second Shutdown = %v, want persistent error wrapping %v", err, auditErr)
	}
}

// TestModelShutdownSurfacesAuditDeadlineExceededJoinedWithCanceled proves that
// an audit write timing out (context.DeadlineExceeded) while shutdown cancels
// the execution is never mistaken for benign cancellation and is returned by
// Shutdown.
func TestModelShutdownSurfacesAuditDeadlineExceededJoinedWithCanceled(t *testing.T) {
	started := make(chan struct{})
	eng := &fakeEngine{
		executeFn: func(ctx context.Context, _ *engine.Plan, _ engine.ExecuteRequest) (*engine.ExecuteReport, error) {
			close(started)
			<-ctx.Done()
			return sampleReport(), errors.Join(
				fmt.Errorf("engine: execute: %w", ctx.Err()),
				fmt.Errorf("engine: audit log write failed: %w", context.DeadlineExceeded),
			)
		},
	}
	m := newTestModel(t, Options{Entries: sampleEntries(), Engine: eng})
	tab := cleanupTab(m)
	if cmd := tab.startExecute(samplePlan(false)); cmd == nil {
		t.Fatal("startExecute returned nil command")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("execution goroutine did not start")
	}
	err := m.Shutdown()
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want error wrapping context.DeadlineExceeded", err)
	}
}
