//go:build windows

package generic

import "os/exec"

// configureProcessGroup is a no-op on windows: exec.CommandContext's default
// cancel (kill the process) applies.
func configureProcessGroup(cmd *exec.Cmd) {}
