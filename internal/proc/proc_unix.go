//go:build unix

// Package proc makes cancelling a command stop its descendants where the
// platform allows, and lets the daemon stop the agents a crash left running
// (Track, KillOrphans).
package proc

import (
	"errors"
	"os/exec"
	"syscall"
)

// Configure starts cmd in its own process group and makes cancelling its
// context kill the whole group, so subprocesses it spawned stop too. On Linux
// the command is also killed when the process that started it dies, so a
// crashed daemon does not leave it running; its own subprocesses are left to
// KillOrphans.
func Configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = sysProcAttr()
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
}
