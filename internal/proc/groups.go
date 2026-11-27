//go:build linux || darwin

package proc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
)

// The daemon records the process group of every agent it runs in a file
// (RecordGroups, Track). A daemon that crashes or is killed leaves the file
// behind, and the next start kills the groups still running (KillOrphans)
// before it retries their jobs, so two agents never work on one pull request.
//
// A group is named by its leader's pid and the leader's start time, on this
// boot. KillOrphans kills a group when its leader is still that process, or
// when no process has the leader's pid: the system does not give a pid to a
// new process while a group of that id exists, so the group can then only be
// the one recorded.

// groupsFile is what the file holds.
type groupsFile struct {
	Boot   string        `json:"boot"`
	Groups []groupRecord `json:"groups"`
}

type groupRecord struct {
	PGID  int    `json:"pgid"`
	Start string `json:"start"`
}

type recorder struct {
	path string
	boot string
	mu   sync.Mutex
	next uint64
	// running is keyed by Track call, not pid: a pid freed by one command can
	// be the next one's before the first is untracked.
	running map[uint64]groupRecord
}

var current atomic.Pointer[recorder]

// RecordGroups makes Track record the process groups it is given in path.
// The daemon calls it once it holds its lock, after KillOrphans.
func RecordGroups(path string) {
	current.Store(&recorder{path: path, boot: bootID(), running: map[uint64]groupRecord{}})
}

// Track records the process group of cmd, which Configure set up and which
// has started, until the returned function is called once cmd has exited. It
// records nothing unless RecordGroups was called.
func Track(cmd *exec.Cmd) (untrack func()) {
	r := current.Load()
	if r == nil || cmd.Process == nil || r.boot == "" {
		return func() {}
	}
	pid := cmd.Process.Pid
	start, err := processStart(pid)
	if err != nil {
		// It exited already; Wait reaps it.
		return func() {}
	}
	r.mu.Lock()
	r.next++
	key := r.next
	r.running[key] = groupRecord{PGID: pid, Start: start}
	r.write()
	r.mu.Unlock()
	return sync.OnceFunc(func() {
		r.mu.Lock()
		delete(r.running, key)
		r.write()
		r.mu.Unlock()
	})
}

// write replaces the file with the running groups. A failed write is not an
// error: a crash then leaves those groups to finish on their own, as before.
func (r *recorder) write() {
	file := groupsFile{Boot: r.boot, Groups: make([]groupRecord, 0, len(r.running))}
	for _, g := range r.running {
		file.Groups = append(file.Groups, g)
	}
	slices.SortFunc(file.Groups, func(a, b groupRecord) int { return a.PGID - b.PGID })
	data, err := json.Marshal(file)
	if err != nil {
		return
	}
	tmp := r.path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) != nil {
		return
	}
	_ = os.Rename(tmp, r.path)
}

// errGone is processStart finding no process with the pid.
var errGone = errors.New("no such process")

// KillOrphans kills the process groups path records that are still running,
// removes the file and returns the ids of the groups it signalled. Groups a
// previous boot recorded are long gone and left alone.
func KillOrphans(path string) ([]int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(path) }()
	var file groupsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if file.Boot == "" || file.Boot != bootID() {
		return nil, nil
	}
	var killed []int
	for _, g := range file.Groups {
		if g.PGID <= 1 {
			continue
		}
		start, err := processStart(g.PGID)
		if !errors.Is(err, errGone) && (err != nil || start != g.Start) {
			// Another process has the pid now, so the group ended, or
			// the leader cannot be read: leave it.
			continue
		}
		if err := syscall.Kill(-g.PGID, syscall.SIGKILL); err == nil {
			killed = append(killed, g.PGID)
		} else if !errors.Is(err, syscall.ESRCH) {
			return killed, fmt.Errorf("killing process group %d: %w", g.PGID, err)
		}
	}
	return killed, nil
}
