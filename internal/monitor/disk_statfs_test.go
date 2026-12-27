//go:build darwin || linux || freebsd || openbsd || dragonfly

package monitor

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestCollectDiskCanceledContextSkipsStatfs proves a cancelled sample never
// enters statfs: on a path that does not exist statfs reports its own error,
// so the cancellation diagnostic can only appear if the syscall was skipped.
func TestCollectDiskCanceledContextSkipsStatfs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-a-mount")
	m := New(WithDiskPath(missing))

	live := m.collectDisk(context.Background())
	if live.Status != StatusUnavailable || !strings.Contains(live.Diagnostic, "statfs") ||
		strings.Contains(live.Diagnostic, "canceled") {
		t.Fatalf("control sample on a missing path = (%q, %q), want a statfs error", live.Status, live.Diagnostic)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := m.collectDisk(ctx)
	if got.Status != StatusUnavailable || got.Diagnostic != "disk statfs canceled: context canceled" {
		t.Errorf("cancelled sample = (%q, %q), want the cancellation diagnostic without a statfs call", got.Status, got.Diagnostic)
	}
	if got.MountPoint != missing || got.TotalBytes != 0 || got.UsedBytes != 0 || got.AvailableBytes != 0 {
		t.Errorf("cancelled sample carried values: %+v", got)
	}

	// A live context on a real directory still reads capacity.
	ok := New(WithDiskPath(t.TempDir())).collectDisk(context.Background())
	if ok.Status != StatusAvailable || ok.TotalBytes == 0 || ok.UsedBytes > ok.TotalBytes {
		t.Errorf("live sample = (%q, %+v), want available capacity", ok.Status, ok)
	}
}
