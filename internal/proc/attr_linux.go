//go:build linux

package proc

import "syscall"

// sysProcAttr puts the command in its own process group and kills it when
// its parent dies. Linux sends the signal when the thread that started the
// command exits; the Go runtime keeps its threads unless a goroutine exits
// while locked to one, which nothing that starts these commands does.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
