package livesessions

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/hookevents"
)

func antigravityEvent(id, name string, at time.Time, cwd string, terminal *hookevents.Terminal) hookevents.Event {
	e := hookevents.New(hookevents.KindAgent, AgentAntigravity, name, cwd, "test")
	e.Time = at
	e.Session = &hookevents.Session{ID: id, Cwd: cwd}
	e.Terminal = terminal
	return e
}

func TestAntigravityProcessesPresenceAndFallback(t *testing.T) {
	home := t.TempDir()
	const id = "3bf0a775-a142-4edd-aff0-3406ba95cdf5"
	cliLock := filepath.Join(home, ".gemini", "antigravity-cli", "presence", id+".lock")

	locks := map[string]presenceLock{cliLock: presenceLocked}
	procAlive := true
	procKnown := true
	agy := &AntigravityProcesses{
		Home: home,
		lockState: func(path string) presenceLock {
			return locks[path]
		},
		processAlive: func(hookevents.Process) (bool, bool) {
			return procAlive, procKnown
		},
	}
	term := &hookevents.Terminal{
		Processes: []hookevents.Process{
			{PID: 4200, Start: "100.1", Name: "antigravity"},
		},
	}

	// Non-antigravity and unsafe IDs are ignored.
	if agy.Alive(AgentClaudeCode, id) || agy.Closed(AgentClaudeCode, id, term) {
		t.Fatal("non-antigravity agent must be ignored")
	}
	if agy.Alive(AgentAntigravity, "../escape") || agy.Closed(AgentAntigravity, "../escape", term) {
		t.Fatal("unsafe session id must be ignored")
	}

	// Held presence lock => alive, not closed.
	if !agy.Alive(AgentAntigravity, id) || agy.Closed(AgentAntigravity, id, term) {
		t.Fatal("locked presence file must report alive and not closed")
	}

	// Released presence lock => closed even if the ancestor process is still alive
	// (e.g. user ran /new or /resume inside the same agy terminal).
	locks[cliLock] = presenceUnlocked
	if agy.Alive(AgentAntigravity, id) || !agy.Closed(AgentAntigravity, id, term) {
		t.Fatal("unlocked presence file must report closed even while process lives")
	}

	// Missing presence lock falls back to ancestor process liveness.
	delete(locks, cliLock)
	if agy.Alive(AgentAntigravity, id) {
		t.Fatal("missing presence file must not claim Alive")
	}
	if agy.Closed(AgentAntigravity, id, term) {
		t.Fatal("live ancestor process must not report closed")
	}
	procAlive = false
	if !agy.Closed(AgentAntigravity, id, term) {
		t.Fatal("exited ancestor process must report closed")
	}
	// Unknown platform / missing terminal / non-antigravity ancestor never close.
	procKnown = false
	if agy.Closed(AgentAntigravity, id, term) {
		t.Fatal("unknown process check must not report closed")
	}
	procKnown = true
	if agy.Closed(AgentAntigravity, id, nil) {
		t.Fatal("nil terminal without presence lock must not report closed")
	}
	otherTerm := &hookevents.Terminal{
		Processes: []hookevents.Process{{PID: 4200, Start: "100.1", Name: "zsh"}},
	}
	if agy.Closed(AgentAntigravity, id, otherTerm) {
		t.Fatal("non-antigravity ancestor must not report closed")
	}
}

func TestTrackerMarksClosedAntigravitySessionEnded(t *testing.T) {
	c := &clock{t0}
	closed := map[string]bool{}
	tr := &Tracker{
		Source: &source{},
		Linker: newLinker(),
		Now:    c.Now,
		Closed: func(agent, id string, _ *hookevents.Terminal) bool {
			return agent == AgentAntigravity && closed[id]
		},
	}

	// Grace period right after EventStart prevents closing before agy acquires its lock.
	apply(tr, antigravityEvent("agy-1", "session-start", c.now, "/work/demo", nil))
	closed["agy-1"] = true
	if tr.Sweep() {
		t.Fatal("Sweep closed session during start grace period")
	}
	if s := only(t, tr); s.State != StateRunning {
		t.Fatalf("state during grace = %q, want running", s.State)
	}

	// After the start grace passes, Sweep marks it ended.
	c.advance(closeStartGrace)
	if !tr.Sweep() {
		t.Fatal("Sweep did not report change when agy session closed")
	}
	s := only(t, tr)
	if s.State != StateEnded || s.LastEvent != EventEnd || s.WaitingReason != "" || !s.EndedAt.Equal(c.now) {
		t.Fatalf("closed session = %+v", s)
	}

	// Resuming the same conversation later starts a fresh run cleanly.
	closed["agy-1"] = false
	c.advance(time.Minute)
	apply(tr, antigravityEvent("agy-1", "user-prompt-submit", c.now, "/work/demo", nil))
	apply(tr, antigravityEvent("agy-1", "stop", c.now.Add(time.Second), "/work/demo", nil))
	c.advance(time.Second)
	if s = only(t, tr); s.State != StateIdle || s.WaitingReason != WaitTurnFinished {
		t.Fatalf("resumed session = %+v", s)
	}

	// After Stop there is no start grace: closing is detected immediately on the next check.
	closed["agy-1"] = true
	if !tr.Sweep() {
		t.Fatal("Sweep did not detect closed idle agy session")
	}
	if s = only(t, tr); s.State != StateEnded || s.WaitingReason != "" {
		t.Fatalf("re-closed session = %+v", s)
	}
}

func TestTrackerCheckClosedIgnoresSessionUpdatedConcurrently(t *testing.T) {
	c := &clock{t0}
	var tr *Tracker
	tr = &Tracker{
		Source: &source{},
		Linker: newLinker(),
		Now:    c.Now,
		Closed: func(agent, id string, _ *hookevents.Terminal) bool {
			// Simulate a newer hook arriving while Closed is probing outside the lock.
			c.advance(time.Second)
			tr.Apply(context.Background(), antigravityEvent(id, "user-prompt-submit", c.now, "/work/demo", nil))
			return true
		},
	}
	apply(tr, antigravityEvent("agy-1", "stop", c.now, "/work/demo", nil))
	if tr.Sweep() {
		t.Fatal("Sweep must not close a session that received a newer event while probing")
	}
	if s := only(t, tr); s.State != StateRunning || s.LastEvent != EventPrompt {
		t.Fatalf("session = %+v, want running prompt", s)
	}
}

func TestTrackerRebuildAndRunDetectClosedAntigravitySession(t *testing.T) {
	dir := t.TempDir()
	c := &clock{t0}
	var isClosed atomic.Bool
	alive := map[string]bool{"agy-open": true}

	tr := &Tracker{
		Source:   &source{},
		Linker:   newLinker(),
		Now:      c.Now,
		StateDir: dir,
		Alive:    func(agent, id string) bool { return agent == AgentAntigravity && alive[id] },
		Closed: func(agent, id string, _ *hookevents.Terminal) bool {
			return agent == AgentAntigravity && id == "agy-gone"
		},
	}
	apply(tr, antigravityEvent("agy-open", "stop", c.now, "/work/demo", nil))
	apply(tr, antigravityEvent("agy-gone", "stop", c.now, "/work/demo", nil))
	tr.persist()

	// Daemon restarts past DropAfter: agy-open stays open via Alive, agy-gone (active within DropAfter) becomes ended on Rebuild.
	c.advance(10 * time.Minute)
	rebuilt := &Tracker{
		Source:   &source{},
		Linker:   newLinker(),
		Now:      c.Now,
		StateDir: dir,
		Alive:    func(agent, id string) bool { return agent == AgentAntigravity && alive[id] },
		Closed: func(agent, id string, _ *hookevents.Terminal) bool {
			return agent == AgentAntigravity && id == "agy-gone"
		},
	}
	rebuilt.Rebuild(context.Background())
	got := map[string]Session{}
	for _, s := range rebuilt.Sessions() {
		got[s.ID] = s
	}
	if got["agy-open"].State != StateIdle || got["agy-gone"].State != StateEnded {
		t.Fatalf("rebuilt sessions = %+v", got)
	}

	// Run's fast closeCheckEvery tick transitions a session promptly when it closes.
	src := &source{ready: make(chan struct{})}
	notified := make(chan struct{}, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &Tracker{
		Source: src,
		Linker: newLinker(),
		Notify: func() {
			select {
			case notified <- struct{}{}:
			default:
			}
		},
		Closed: func(agent, id string, _ *hookevents.Terminal) bool {
			return agent == AgentAntigravity && isClosed.Load()
		},
		closeCheckEvery: 15 * time.Millisecond,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.Run(ctx)
	}()
	<-src.ready

	src.ch <- record(antigravityEvent("agy-live", "stop", time.Now(), "/work/demo", nil))
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial notification")
	}
	if s, _, ok := runner.Lookup(AgentAntigravity, "agy-live"); !ok || s.State != StateIdle {
		t.Fatalf("initial session = %+v, ok=%v", s, ok)
	}

	isClosed.Store(true)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if s, _, ok := runner.Lookup(AgentAntigravity, "agy-live"); ok && s.State == StateEnded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Run close-check tick to end agy-live")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for close notification")
	}
	cancel()
	<-done
}
