package main

import (
	"testing"
	"time"

	"github.com/lidessen/ddup/internal/cli"
	"github.com/lidessen/ddup/internal/running"
)

func TestTUIInjectionIncludesRunningService(t *testing.T) {
	now := func() time.Time { return time.Unix(123, 0).UTC() }
	svc := running.NewService(running.WithNow(now))
	t.Cleanup(func() { _ = svc.Close() })

	got := tuiOptionsFromDeps(cli.TUIDeps{
		Running:  svc,
		HomeDir:  "/tmp/home",
		TrashDir: "/tmp/trash",
		Version:  "test-version",
		Now:      now,
	})
	if got.Running != svc {
		t.Fatalf("Running = %v, want injected service", got.Running)
	}
	if got.HomeDir != "/tmp/home" || got.TrashDir != "/tmp/trash" || got.Version != "test-version" {
		t.Fatalf("mapped options = %+v", got)
	}
	if got.Now == nil {
		t.Fatal("Now is nil")
	}
	if got.Now().Unix() != 123 {
		t.Fatalf("Now() = %v", got.Now())
	}
}
