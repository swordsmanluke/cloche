//go:build !windows

package safefile

import "syscall"

// NoFollow makes open fail on a symlink as the final path component.
const NoFollow = syscall.O_NOFOLLOW
