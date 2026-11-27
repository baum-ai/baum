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

// processStart is the process's starttime field in /proc/<pid>/stat: clock
// ticks since boot.
func processStart(pid int) (string, error) {
	stat, err := os.ReadFile(procRoot + "/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return "", errGone
	}
	if err != nil {
		return "", err
	}
	// The command name, in parentheses, can hold anything; the fields after
	// it start with the third, and starttime is the 22nd.
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return "", fmt.Errorf("unreadable %s/%d/stat", procRoot, pid)
	}
	fields := strings.Fields(string(stat[i+1:]))
	if len(fields) < 20 {
		return "", fmt.Errorf("unreadable %s/%d/stat", procRoot, pid)
	}
	return fields[19], nil
}

// bootID names this boot, or is "" when it cannot be read.
func bootID() string {
	data, err := os.ReadFile(procRoot + "/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
