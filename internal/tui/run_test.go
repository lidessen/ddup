package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/lidessen/ddup/internal/awake"
)

func TestRunReleasesKeepAwakeWhenUserQuits(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{Active: true, Platform: "darwin", Supported: true}}
	var gotCtx context.Context
	var gotModel *Model
	opts := Options{
		Awake: aw,
		runProgram: func(ctx context.Context, model tea.Model) error {
			gotCtx = ctx
			m, ok := model.(*Model)
			if !ok {
				t.Fatalf("runner got model %T", model)
			}
			gotModel = m
			cmd := press(m, "q")
			if cmd == nil {
				t.Fatal("q returned nil command")
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatalf("q command returned %T, want tea.QuitMsg", cmd())
			}
			return nil
		},
	}
	if err := Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotModel == nil {
		t.Fatal("runner did not receive a model")
	}
	if gotModel.opts.Version != DefaultVersion {
		t.Fatalf("default version = %q, want %q", gotModel.opts.Version, DefaultVersion)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Stop calls = %d, want 1", aw.stopCount())
	}
	if gotCtx == nil || gotCtx.Err() == nil {
		t.Fatalf("run context was not canceled after Run returned: %v", gotCtx)
	}
}

func TestRunReleasesKeepAwakeOnRunnerError(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{Active: true, Supported: true}}
	runErr := errors.New("program crashed")
	if err := Run(context.Background(), Options{
		Awake: aw,
		runProgram: func(context.Context, tea.Model) error {
			return runErr
		},
	}); !errors.Is(err, runErr) {
		t.Fatalf("Run error = %v, want %v", err, runErr)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Stop calls = %d, want 1", aw.stopCount())
	}
}

func TestRunReleasesKeepAwakeEvenWithoutExplicitQuit(t *testing.T) {
	aw := &fakeAwake{status: awake.Status{Active: true, Supported: true}}
	if err := Run(context.Background(), Options{
		Awake:      aw,
		runProgram: func(context.Context, tea.Model) error { return nil },
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if aw.stopCount() != 1 {
		t.Fatalf("Stop calls = %d, want 1", aw.stopCount())
	}
}

func TestRunJoinsAwakeStopError(t *testing.T) {
	aw := &fakeAwake{stopErr: errors.New("stop failed")}
	err := Run(context.Background(), Options{
		Awake:      aw,
		runProgram: func(context.Context, tea.Model) error { return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "stop failed") {
		t.Fatalf("Run error = %v, want stop failed", err)
	}
}

func TestRunNilContextAndCustomVersion(t *testing.T) {
	var gotVersion string
	err := Run(nil, Options{
		Version: "v9.9.9",
		runProgram: func(ctx context.Context, model tea.Model) error {
			if ctx == nil {
				t.Fatal("runner context is nil")
			}
			gotVersion = model.(*Model).opts.Version
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotVersion != "v9.9.9" {
		t.Fatalf("version = %q", gotVersion)
	}
}

func TestOptionsWithDefaults(t *testing.T) {
	o := Options{}.withDefaults()
	if o.Version != DefaultVersion {
		t.Fatalf("Version = %q", o.Version)
	}
	if o.Now == nil {
		t.Fatal("Now default is nil")
	}
	if o.Now().IsZero() {
		t.Fatal("default Now returned zero time")
	}
	custom := Options{Version: "custom"}
	if got := custom.withDefaults(); got.Version != "custom" {
		t.Fatalf("Version = %q", got.Version)
	}
}
