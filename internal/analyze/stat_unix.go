//go:build unix

package analyze

import (
	"os"
	"syscall"
)

type fileIdentity struct {
	dev uint64
	ino uint64
}

func statDevice(info os.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return uint64(st.Dev), true
}

func statIdentity(info os.FileInfo) (fileIdentity, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil || st.Nlink <= 1 {
		return fileIdentity{}, false
	}
	return fileIdentity{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}

// allocatedBytes returns the actual disk space consumed by a file using
// st_blocks * 512 so sparse VM disk images are measured honestly, while
// preserving logical size for tiny inline files if st_blocks is 0 on
// non-dataless filesystems.
func allocatedBytes(info os.FileInfo) int64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return info.Size()
	}
	// On macOS, UF_DATALESS (0x40000000) marks cloud-evicted files that
	// occupy zero local blocks.
	if isDataless(st) {
		return 0
	}
	if st.Blocks > 0 {
		return st.Blocks * 512
	}
	return info.Size()
}

func volumeInfo(path string) *VolumeInfo {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return nil
	}
	bsize := uint64(stat.Bsize)
	total := stat.Blocks * bsize
	// Bavail reflects space available to non-root users, matching df/Finder.
	free := stat.Bavail * bsize
	var used uint64
	if total >= free {
		used = total - free
	}
	var pct float64
	if total > 0 {
		pct = (float64(used) / float64(total)) * 100
	}
	return &VolumeInfo{
		MountPoint:  path,
		TotalBytes:  total,
		UsedBytes:   used,
		FreeBytes:   free,
		UsedPercent: pct,
	}
}
