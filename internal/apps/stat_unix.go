//go:build unix

package apps

import (
	"os"
	"syscall"
	"time"
)

func allocatedFileBytes(info os.FileInfo) int64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return info.Size()
	}
	if st.Blocks > 0 {
		return st.Blocks * 512
	}
	return info.Size()
}

func fileAccessTime(info os.FileInfo) time.Time {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return time.Time{}
	}
	return statAtime(st)
}

func statDevice(info os.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return uint64(st.Dev), true
}

type inodeKey struct {
	dev uint64
	ino uint64
}

func hardlinkIdentity(info os.FileInfo) (inodeKey, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil || st.Nlink <= 1 {
		return inodeKey{}, false
	}
	return inodeKey{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}
