//go:build !unix

package analyze

import "os"

type fileIdentity struct {
	dev uint64
	ino uint64
}

func statDevice(_ os.FileInfo) (uint64, bool)         { return 0, false }
func statIdentity(_ os.FileInfo) (fileIdentity, bool) { return fileIdentity{}, false }
func allocatedBytes(info os.FileInfo) int64           { return info.Size() }
func volumeInfo(_ string) *VolumeInfo                 { return nil }
