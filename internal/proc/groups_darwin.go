package proc

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// processStart is the process's start time, in seconds and microseconds, as
// sysctl kern.proc.pid reports it.
func processStart(pid int) (string, error) {
	// A pid no process has reads as nothing.
	raw, err := unix.SysctlRaw("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "", errGone
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	if int(info.Proc.P_pid) != pid {
		return "", errGone
	}
	start := info.Proc.P_starttime
	return strconv.FormatInt(int64(start.Sec), 10) + "." + strconv.FormatInt(int64(start.Usec), 10), nil
}

// bootID names this boot, or is "" when it cannot be read.
func bootID() string {
	id, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return id
}
