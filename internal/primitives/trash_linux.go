//go:build linux

package primitives

import "golang.org/x/sys/unix"

// exclusiveRenameSupported reports whether the platform provides an atomic
// rename that refuses an existing destination.
const exclusiveRenameSupported = true

// renameExclusive atomically renames src to dst and fails with EEXIST instead
// of overwriting an existing dst. Linux's renameat2 with RENAME_NOREPLACE is
// the kernel equivalent of macOS RENAME_EXCL and covers files, symlinks, and
// directories.
func renameExclusive(src, dst string) error {
	return unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
}
