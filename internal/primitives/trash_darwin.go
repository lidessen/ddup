//go:build darwin

package primitives

import "golang.org/x/sys/unix"

// exclusiveRenameSupported reports whether the platform provides an atomic
// rename that refuses an existing destination.
const exclusiveRenameSupported = true

// renameExclusive atomically renames src to dst and fails with EEXIST instead
// of overwriting an existing dst. macOS exposes this through renameatx_np
// with RENAME_EXCL for every file type, including symlinks and directories.
func renameExclusive(src, dst string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_EXCL)
}
