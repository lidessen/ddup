//go:build !unix

package primitives

import "os"

type fileIdentity struct {
	dev uint64
	ino uint64
}

func statIdentity(_ os.FileInfo) (fileIdentity, bool) { return fileIdentity{}, false }
func allocatedBytes(info os.FileInfo) int64           { return info.Size() }
