//go:build !windows

package safefile

import "os"

// Identity is the identity of a file captured at Lstat time. On unix the
// Lstat result carries dev/inode directly, so os.SameFile is exact.
type Identity struct{ lfi os.FileInfo }

func CaptureIdentity(_ string, lfi os.FileInfo) (Identity, error) {
	return Identity{lfi: lfi}, nil
}

// matches reports whether the opened file is the one captured.
func (id Identity) Matches(_ *os.File, fi os.FileInfo) bool {
	return os.SameFile(id.lfi, fi)
}
