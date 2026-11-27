package proc

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// procRoot is /proc; tests point it elsewhere.
var procRoot = "/proc"

// statFields are the fields of /proc/<name>/stat from the third (state) on.
func statFields(name string) ([]string, error) {
	stat, err := os.ReadFile(procRoot + "/" + name + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return nil, errGone
	}
	if err != nil {
		return nil, err
	}
	// The command name, in parentheses, can hold anything.
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return nil, fmt.Errorf("unreadable %s/%s/stat", procRoot, name)
	}
	fields := strings.Fields(string(stat[i+1:]))
	if len(fields) < 20 {
		return nil, fmt.Errorf("unreadable %s/%s/stat", procRoot, name)
	}
	return fields, nil
}

// processStart is the process's starttime field in /proc/<pid>/stat: clock
// ticks since boot.
func processStart(pid int) (string, error) {
	fields, err := statFields(strconv.Itoa(pid))
	if err != nil {
		return "", err
	}
	return fields[19], nil
}

// groupInSession reports whether a live process is in process group pgid and
// session: the pgrp and session fields (5 and 6) of /proc/<pid>/stat.
func groupInSession(pgid, session int) bool {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return false
	}
	group, sid := strconv.Itoa(pgid), strconv.Itoa(session)
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		fields, err := statFields(entry.Name())
		if err != nil || fields[0] == "Z" || fields[0] == "X" {
			continue
		}
		if fields[2] == group && fields[3] == sid {
			return true
		}
	}
	return false
}

// pidNamespace names the pid namespace this process sees, such as
// "pid:[4026531836]".
func pidNamespace() (string, error) {
	return os.Readlink(procRoot + "/self/ns/pid")
}

// bootID names this boot, or is "" when it cannot be read.
func bootID() string {
	data, err := os.ReadFile(procRoot + "/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
