//go:build !windows

package docker

import "syscall"

// openNoFollow makes open fail on a symlink as the final path component.
const openNoFollow = syscall.O_NOFOLLOW
