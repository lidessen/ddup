//go:build darwin

package primitives

import "syscall"

// ufDataless is macOS's UF_DATALESS file flag (0x40000000) for cloud-evicted
// files that occupy zero local disk space.
const ufDataless = 0x40000000

func isDataless(st *syscall.Stat_t) bool {
	return st != nil && (st.Flags&ufDataless) != 0
}
