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

	"golang.org/x/sys/unix"
)

// The daemon records the process group of every agent it runs in a file
// (RecordGroups, Track). A daemon that crashes or is killed leaves the file
// behind, and the next start kills the groups still running (KillOrphans)
// before it retries their jobs, so two agents never work on one pull request.
//
// A group is named by its leader's pid and the leader's start time, on this
// boot, in the daemon's pid namespace (Linux) and session. KillOrphans kills a
// group when its leader is still that process, or when the leader is gone and
// a live member of the group is in the recorded session. Agents get their own
// group (Setpgid) but keep the daemon's session. The pid of a leader that
// exited can go to an unrelated process that leads its own group and exits
// before the rest of it (the first command of `a | b`, a daemon that forks
// twice); that group is in another session. A detached daemon leads its own
// session, and the system gives no new process that session's id while any
// member lives, so a member in it is the daemon's. When this cannot be
// checked the group is left: killing someone else's processes is worse than
// leaving an agent running.

// groupsFile is what the file holds.
type groupsFile struct {
	Boot string `json:"boot"`
	// Session is the daemon's session id, which its agents share.
	Session int `json:"session"`
	// PidNS names the daemon's pid namespace on Linux: a container that
	// restarts shares the boot but numbers its processes afresh.
	PidNS  string        `json:"pid_ns,omitempty"`
	Groups []groupRecord `json:"groups"`
}

type groupRecord struct {
	PGID  int    `json:"pgid"`
	Start string `json:"start"`
}

type recorder struct {
	path    string
	boot    string
	session int
	pidNS   string
	mu      sync.Mutex
	next    uint64
	// running is keyed by Track call, not pid: a pid freed by one command can
	// be the next one's before the first is untracked.
	running map[uint64]groupRecord
}

var current atomic.Pointer[recorder]

// RecordGroups makes Track record the process groups it is given in path.
// The daemon calls it once it holds its lock, after KillOrphans. Nothing is
// recorded when the boot, session or pid namespace cannot be read, since
// KillOrphans could not tell the groups apart from others.
func RecordGroups(path string) {
	r := &recorder{path: path, boot: bootID(), running: map[uint64]groupRecord{}}
	if session, err := unix.Getsid(0); err == nil {
		r.session = session
	}
	if ns, err := pidNamespace(); err == nil {
		r.pidNS = ns
	} else {
		r.boot = ""
	}
	current.Store(r)
}

// Track records the process group of cmd, which Configure set up and which
// has started, until the returned function is called once cmd has exited. It
// records nothing unless RecordGroups was called.
func Track(cmd *exec.Cmd) (untrack func()) {
	r := current.Load()
	if r == nil || cmd.Process == nil || r.boot == "" || r.session <= 0 {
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
	file := groupsFile{Boot: r.boot, Session: r.session, PidNS: r.pidNS, Groups: make([]groupRecord, 0, len(r.running))}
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

// killGroup sends SIGKILL to a process group; tests replace it.
var killGroup = func(pgid int) error { return syscall.Kill(-pgid, syscall.SIGKILL) }

// KillOrphans kills the process groups path records that are still the
// daemon's, removes the file and returns the ids of the groups it signalled.
// Groups another boot or pid namespace recorded are left alone. A group that
// cannot be signalled does not stop the others; their errors are joined.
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
	if file.Boot == "" || file.Boot != bootID() || file.Session <= 0 {
		return nil, nil
	}
	if ns, err := pidNamespace(); err != nil || ns != file.PidNS {
		return nil, nil
	}
	var killed []int
	var errs []error
	for _, g := range file.Groups {
		if g.PGID <= 1 {
			continue
		}
		start, err := processStart(g.PGID)
		switch {
		case err == nil && start == g.Start:
			// The leader is still the agent.
		case errors.Is(err, errGone) && groupInSession(g.PGID, file.Session):
			// The leader is gone (on Linux it died with the daemon) and a
			// member of its group is still in the daemon's session.
		default:
			// Another process has the pid, the leader cannot be read, or
			// nothing shows the group is the daemon's: leave it.
			continue
		}
		if err := killGroup(g.PGID); err == nil {
			killed = append(killed, g.PGID)
		} else if !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("killing process group %d: %w", g.PGID, err))
		}
	}
	return killed, errors.Join(errs...)
}
