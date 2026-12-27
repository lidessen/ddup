package monitor

import (
	"context"
	"fmt"
)

// diskStatsFromStatfs converts raw statfs counters into DiskStats. The
// per-platform collectors extract the fields (whose names differ between
// macOS, Linux, and the BSDs) and share this arithmetic so capacity handling
// stays identical on every platform that supports it.
func diskStatsFromStatfs(ctx context.Context, path string, bsize, blocks, bfree, bavail uint64) DiskStats {
	stats := DiskStats{MountPoint: path, Status: StatusUnavailable}
	if err := ctx.Err(); err != nil {
		stats.Diagnostic = "disk statfs canceled: " + err.Error()
		return stats
	}
	total := blocks * bsize
	free := bfree * bsize
	if bsize == 0 || total == 0 {
		stats.Diagnostic = fmt.Sprintf("statfs %q reported zero capacity", path)
		return stats
	}
	used := uint64(0)
	if total > free {
		used = total - free
	}
	stats.TotalBytes = total
	stats.UsedBytes = used
	stats.AvailableBytes = bavail * bsize
	stats.UsedPercent = percentOf(used, total)
	stats.Status = StatusAvailable
	return stats
}
