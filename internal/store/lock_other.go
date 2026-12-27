//go:build !unix

package store

import "os"

func tryLockFile(*os.File) error {
	return ErrLockUnsupported
}

func unlockFile(*os.File) error {
	return nil
}
