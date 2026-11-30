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

// zombie is a kinfo_proc p_stat that has exited (SZOMB).
const zombie = 5

// groupInSession reports whether a live process is in process group pgid and
// session, from sysctl kern.proc.pgrp and getsid.
func groupInSession(pgid, session int) bool {
	members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return false
	}
	for _, member := range members {
		if member.Proc.P_stat == zombie {
			continue
		}
		if sid, err := unix.Getsid(int(member.Proc.P_pid)); err == nil && sid == session {
			return true
		}
	}
	return false
}

// pidNamespace is "": macOS has no pid namespaces.
func pidNamespace() (string, error) { return "", nil }

// bootID names this boot, or is "" when it cannot be read.
func bootID() string {
	id, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return id
}
