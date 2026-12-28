//go:build !unix

package apps

import (
	"os"
	"time"
)

type inodeKey struct {
	dev uint64
	ino uint64
}

func allocatedFileBytes(info os.FileInfo) int64         { return info.Size() }
func fileAccessTime(_ os.FileInfo) time.Time            { return time.Time{} }
func statDevice(_ os.FileInfo) (uint64, bool)           { return 0, false }
func hardlinkIdentity(_ os.FileInfo) (inodeKey, bool)   { return inodeKey{}, false }
