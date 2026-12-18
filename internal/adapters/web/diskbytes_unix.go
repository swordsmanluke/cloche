//go:build !windows

package web

import "syscall"

// diskBytes is the used and total bytes of the filesystem holding dir, with
// the same used/(used+available) basis as diskPercent.
func diskBytes(dir string) (used, total int64, ok bool) {
	if dir == "" {
		dir = "/"
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil || fs.Blocks == 0 {
		return 0, 0, false
	}
	bs := int64(fs.Bsize)
	u := int64(fs.Blocks-fs.Bfree) * bs
	return u, u + int64(fs.Bavail)*bs, true
}
