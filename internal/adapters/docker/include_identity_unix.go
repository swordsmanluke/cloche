//go:build !windows

package docker

import "os"

// fileIdentity is the identity of a file captured at Lstat time. On unix the
// Lstat result carries dev/inode directly, so os.SameFile is exact.
type fileIdentity struct{ lfi os.FileInfo }

func captureIdentity(_ string, lfi os.FileInfo) (fileIdentity, error) {
	return fileIdentity{lfi: lfi}, nil
}

// matches reports whether the opened file is the one captured.
func (id fileIdentity) matches(_ *os.File, fi os.FileInfo) bool {
	return os.SameFile(id.lfi, fi)
}
