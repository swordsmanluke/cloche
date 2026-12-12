//go:build !windows

package generic

import (
	"errors"
	"os/exec"
	"syscall"
)

// configureProcessGroup runs cmd in its own process group and kills the whole
// group on cancel, so children of sh (e.g. sleep) don't outlive a cancelled
// step and keep the output pipe open.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil // group already gone
		}
		return err
	}
}
