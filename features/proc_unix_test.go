//go:build !windows

package features_test

import "syscall"

func killPID(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }

func pidExists(pid int) bool { return syscall.Kill(pid, 0) == nil }
