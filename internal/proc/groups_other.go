//go:build !linux && !darwin

package proc

import "os/exec"

// RecordGroups does nothing here: no start time identifies a process group's
// leader (and Windows has no group to kill).
func RecordGroups(string) {}

// Track records nothing here.
func Track(*exec.Cmd) (untrack func()) { return func() {} }

// KillOrphans kills nothing here.
func KillOrphans(string) ([]int, error) { return nil, nil }
