//go:build !darwin

package primitives

import "errors"

// exclusiveRenameSupported reports whether the platform provides an atomic
// rename that refuses an existing destination.
const exclusiveRenameSupported = false

var errExclusiveRenameUnsupported = errors.New("primitives: exclusive rename is not supported on this platform")

// renameExclusive is unavailable outside macOS; callers fall back to the
// portable link/reservation path.
func renameExclusive(src, dst string) error {
	return errExclusiveRenameUnsupported
}
