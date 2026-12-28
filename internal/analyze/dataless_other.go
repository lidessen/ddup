//go:build unix && !darwin

package analyze

import "syscall"

func isDataless(_ *syscall.Stat_t) bool { return false }
