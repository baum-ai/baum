//go:build unix && !linux

package proc

import "syscall"

// sysProcAttr puts the command in its own process group. Other systems have
// no parent-death signal: KillOrphans stops what a crash left running.
func sysProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
