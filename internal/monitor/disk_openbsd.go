//go:build openbsd

package monitor

import (
	"context"
	"fmt"
	"syscall"
)

// collectDisk reads filesystem capacity via statfs. OpenBSD's
// syscall.Statfs_t exposes F_-prefixed counters, and F_bavail is signed.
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
	bavail := uint64(0)
	if st.F_bavail > 0 {
		bavail = uint64(st.F_bavail)
	}
	return diskStatsFromStatfs(m.diskPath, uint64(st.F_bsize), st.F_blocks, st.F_bfree, bavail)
}
