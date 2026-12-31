//go:build unix

package primitives

import (
	"os"
	"syscall"
)

type fileIdentity struct {
	dev uint64
	ino uint64
}

func statIdentity(info os.FileInfo) (fileIdentity, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil || st.Nlink <= 1 {
		return fileIdentity{}, false
	}
	return fileIdentity{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}

// allocatedBytes returns the actual disk space consumed by a file using
// st_blocks * 512, matching internal/analyze so APFS clones and sparse files
// are measured physically rather than by logical size. Tiny inline files with
// zero allocated blocks fall back to their logical size.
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
