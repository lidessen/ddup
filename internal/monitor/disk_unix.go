//go:build darwin || linux || freebsd || dragonfly

package monitor

import (
	"context"
	"fmt"
	"syscall"
)

// collectDisk reads filesystem capacity via statfs. Platforms whose
// syscall.Statfs_t uses different field names (OpenBSD) or does not exist at
// all (NetBSD) are handled by disk_openbsd.go and disk_other.go.
func (m *Monitor) collectDisk(ctx context.Context) DiskStats {
	if stats, canceled := diskStatsCanceled(ctx, m.diskPath); canceled {
		return stats
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(m.diskPath, &st); err != nil {
		return DiskStats{
			MountPoint: m.diskPath,
			Status:     StatusUnavailable,
			Diagnostic: fmt.Sprintf("statfs %q unavailable: %v", m.diskPath, err),
		}
	}
	return diskStatsFromStatfs(m.diskPath, uint64(st.Bsize), uint64(st.Blocks), uint64(st.Bfree), uint64(st.Bavail))
}
