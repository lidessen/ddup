//go:build !(darwin || linux || freebsd || openbsd || dragonfly)

package monitor

import (
	"context"
	"runtime"
)

func (m *Monitor) collectDisk(ctx context.Context) DiskStats {
	return DiskStats{
		MountPoint: m.diskPath,
		Status:     StatusUnavailable,
		Diagnostic: "disk telemetry requires unix statfs; unsupported on " + runtime.GOOS,
	}
}
