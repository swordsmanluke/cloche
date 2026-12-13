//go:build !windows

package web

import "syscall"

// diskPercent reports used disk space for dir like df.
func diskPercent(dir string) int {
	if dir == "" {
		dir = "/"
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil || fs.Blocks == 0 {
		return 0
	}
	used := fs.Blocks - fs.Bfree
	avail := fs.Bavail
	// Same as df: used / (used + available to unprivileged users), rounded up.
	den := used + avail
	if den == 0 {
		return 0
	}
	return int((used*100 + den - 1) / den)
}

// DiskPercent is how full the disk holding dir is, as df reports it; negative
// when it cannot be read.
func DiskPercent(dir string) int {
	var fs syscall.Statfs_t
	if dir == "" {
		dir = "/"
	}
	if err := syscall.Statfs(dir, &fs); err != nil || fs.Blocks == 0 {
		return DiskUnknown
	}
	return diskPercent(dir)
}
