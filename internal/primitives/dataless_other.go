//go:build unix && !darwin

package primitives

import "syscall"

func isDataless(_ *syscall.Stat_t) bool { return false }
