//go:build unix

package monitor

import (
	"context"
	"fmt"
	"syscall"
)

func (m *Monitor) collectDisk(ctx context.Context) DiskStats {
	stats := DiskStats{MountPoint: m.diskPath, Status: StatusUnavailable}
	if err := ctx.Err(); err != nil {
		stats.Diagnostic = "disk statfs canceled: " + err.Error()
		return stats
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(m.diskPath, &st); err != nil {
		stats.Diagnostic = fmt.Sprintf("statfs %q unavailable: %v", m.diskPath, err)
		return stats
	}
	bsize := uint64(st.Bsize)
	total := uint64(st.Blocks) * bsize
	free := uint64(st.Bfree) * bsize
	avail := uint64(st.Bavail) * bsize
	if bsize == 0 || total == 0 {
		stats.Diagnostic = fmt.Sprintf("statfs %q reported zero capacity", m.diskPath)
		return stats
	}
	used := uint64(0)
	if total > free {
		used = total - free
	}
	stats.TotalBytes = total
	stats.UsedBytes = used
	stats.AvailableBytes = avail
	stats.UsedPercent = percentOf(used, total)
	stats.Status = StatusAvailable
	return stats
}
