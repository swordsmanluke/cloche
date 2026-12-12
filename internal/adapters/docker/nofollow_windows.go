//go:build windows

package docker

// openNoFollow is 0 on Windows: O_NOFOLLOW does not exist there. The caller
// has already Lstat-checked that the file is regular, not a symlink.
const openNoFollow = 0
