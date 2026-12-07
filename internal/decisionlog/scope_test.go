package decisionlog

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

const scopeReplyJSON = `{"intent":"Cache sessions in SQLite.","title":"SQLite session cache.","kind":"feature","other_work":["Fix the login page."]}`

func newScopeFixture(t *testing.T) (*fixture, *Scopes) {
	t.Helper()
	f := newFixture(t)
	f.backend.document = scopeReplyJSON
	write(t, f.path, claudeTurn("s1", 1, "Use SQLite for the cache, not Redis. Mail "+plantedMail+" when done.", "Done."))
	return f, &Scopes{Store: f.store, Registry: f.registry, Config: f.capturer.Config, Backends: f.capturer.Backends, Home: f.home}
}

func TestScopeExtractsOnceAndAgainWhenTheSessionChanges(t *testing.T) {
	ctx := context.Background()
	f, scopes := newScopeFixture(t)
	report, err := scopes.Extract(ctx, f.target)
	if err != nil || report.Outcome != OutcomeExtracted || report.Cost == nil || f.backend.calls != 1 {
		t.Fatalf("%+v %v calls=%d", report, err, f.backend.calls)
	}
	scope, err := f.store.SessionScope(ctx, "claude-code", "s1")
	if err != nil || scope == nil {
		t.Fatalf("%+v %v", scope, err)
	}
	if scope.Kind != reviewgroups.KindFeature || len(scope.OtherWork) != 1 || scope.OtherWork[0] != "Fix the login page" || scope.Title != "SQLite session cache" || scope.Intent != "Cache sessions in SQLite." ||
		scope.Prompt != ScopePromptVersion || scope.Repository != "o/r" || scope.Fingerprint == "" || !scope.ExtractedAt.Equal(f.clock.now) {
		t.Fatalf("%+v", scope)
	}
	// The prompts are data, redacted, in the user message; the published
	// prompt is the system one.
	var input scopeInput
	if err := json.Unmarshal([]byte(f.backend.users[0]), &input); err != nil {
		t.Fatal(err)
	}
	if len(input.Prompts) != 1 || !strings.HasPrefix(input.Prompts[0], "Use SQLite for the cache") || strings.Contains(f.backend.users[0], plantedMail) {
		t.Fatalf("%+v", input)
	}
	if f.backend.systems[0] != scopePrompt {
		t.Fatal("the system prompt is not the published one")
	}
	// The call is in the ledger under its own stage, apart from the session's
	// capture attempts, which throttle capture.
	var stage, item, session string
	if err := f.store.db.QueryRow(`SELECT stage, item, session_id FROM capture_attempt WHERE state=?`, AttemptSucceeded).Scan(&stage, &item, &session); err != nil {
		t.Fatal(err)
	}
	if stage != StageSessionScope || item != "session:claude-code:s1" || session != "" {
		t.Fatalf("%s %s %q", stage, item, session)
	}

	f.later(time.Hour)
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeUnchanged || f.backend.calls != 1 {
		t.Fatalf("%+v %v", report, err)
	}
	// A scope stored before its issue keys and branches were kept gets them
	// on an unchanged pass, without a call.
	if _, err := f.store.db.Exec(`UPDATE session_scope SET issue_keys=NULL, branches=NULL`); err != nil {
		t.Fatal(err)
	}
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeUnchanged || f.backend.calls != 1 {
		t.Fatalf("%+v %v", report, err)
	}
	if scope, _ := f.store.SessionScope(ctx, "claude-code", "s1"); scope.IssueKeys == nil || scope.Branches == nil {
		t.Fatal("the issue keys or branches were not stored")
	}
	f.appendTurn(t, 2, "Also keep the TTL at one hour.")
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeExtracted || f.backend.calls != 2 {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestScopeKeepsTheLastScopeThroughFailures(t *testing.T) {
	ctx := context.Background()
	f, scopes := newScopeFixture(t)
	if _, err := scopes.Extract(ctx, f.target); err != nil {
		t.Fatal(err)
	}
	f.appendTurn(t, 2, "Now make it Postgres.")
	f.backend.document = `{"intent":"x","title":"y","kind":"epic"}`
	for i := range MaxFailures {
		report, err := scopes.Extract(ctx, f.target)
		if err == nil || report.Outcome != OutcomeFailed {
			t.Fatalf("%d: %+v %v", i, report, err)
		}
		// A failure is not tried again at once.
		if report, _ := scopes.Extract(ctx, f.target); i < MaxFailures-1 && report.Outcome != OutcomeThrottled {
			t.Fatalf("%+v", report)
		}
		f.later(FailureDelay)
	}
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeUnchanged || report.Reason != ReasonFailed {
		t.Fatalf("%+v %v", report, err)
	}
	calls := f.backend.calls
	// The scope before the failures stands, for a review that needs it.
	scope, report, err := scopes.Ensure(ctx, f.target)
	if err != nil || scope == nil || scope.Title != "SQLite session cache" || report.Outcome != OutcomeHit || f.backend.calls != calls {
		t.Fatalf("%+v %+v %v", scope, report, err)
	}
	// A change gives the session its tries again.
	f.appendTurn(t, 3, "Use the pool.")
	f.backend.document = scopeReplyJSON
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeExtracted {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestScopeEnsureExtractsANewSession(t *testing.T) {
	ctx := context.Background()
	f, scopes := newScopeFixture(t)
	scope, report, err := scopes.Ensure(ctx, f.target)
	if err != nil || scope == nil || report.Outcome != OutcomeExtracted || f.backend.calls != 1 {
		t.Fatalf("%+v %+v %v", scope, report, err)
	}
	// A failed call leaves the review without a scope, and an error.
	if _, err := f.store.db.Exec(`DELETE FROM session_scope`); err != nil {
		t.Fatal(err)
	}
	f.backend.fail = errors.New("provider down")
	if scope, _, err := scopes.Ensure(ctx, f.target); err == nil || scope != nil {
		t.Fatalf("%+v %v", scope, err)
	}
}

func TestScopeEnsureDoesNotWaitForAnotherExtraction(t *testing.T) {
	f, scopes := newScopeFixture(t)
	scopes.mu.Lock()
	defer scopes.mu.Unlock()
	if scope, report, err := scopes.Ensure(context.Background(), f.target); err != nil || scope != nil || report.Outcome != OutcomeThrottled || f.backend.calls != 0 {
		t.Fatalf("%+v %+v %v", scope, report, err)
	}
}

// A transcript that is gone leaves the store's signals; with none of those
// there is nothing to call for.
func TestScopeWithoutATranscriptReadsTheStore(t *testing.T) {
	f, scopes := newScopeFixture(t)
	if err := os.Remove(f.path); err != nil {
		t.Fatal(err)
	}
	if report, err := scopes.Extract(context.Background(), f.target); err != nil || report.Outcome != OutcomeSkipped || report.Reason != ReasonNoSignals {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestScopeFollowsItsSwitches(t *testing.T) {
	ctx := context.Background()
	f, scopes := newScopeFixture(t)
	f.registry.prefs.Decisions.Scope = new(false)
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeDisabled {
		t.Fatalf("%+v %v", report, err)
	}
	f.registry.prefs.Decisions.Scope = nil
	f.registry.prefs.Decisions.Enabled = new(false)
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeDisabled {
		t.Fatalf("%+v %v", report, err)
	}
	f.registry.prefs.Decisions.Enabled = nil
	f.registry.picked = false
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeDisabled || f.backend.calls != 0 {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestScopeSkipsASessionWithNothingToRead(t *testing.T) {
	ctx := context.Background()
	f, scopes := newScopeFixture(t)
	// Only another agent's message, which nobody typed.
	write(t, f.path, claudeTurn("s1", 1, `<agent-message from="worker">All done.</agent-message>`, "Thanks."))
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeSkipped || report.Reason != ReasonNoSignals {
		t.Fatalf("%+v %v", report, err)
	}
	if report, err := scopes.Extract(ctx, f.target); err != nil || report.Outcome != OutcomeUnchanged || f.backend.calls != 0 {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestParseScope(t *testing.T) {
	for _, reply := range []string{
		`{"intent":"Do it.","title":"T","kind":"epic"}`,
		`{"intent":"","title":"T","kind":"fix"}`,
		`{"intent":"Do it.","title":"` + strings.Repeat("t", maxScopeTitleRunes+1) + `","kind":"fix"}`,
		`{"intent":"Do it.","title":"T","kind":"fix","other_work":[],"why":"extra"}`,
		`{"intent":"Do it.","title":"T","kind":"fix","other_work":[""]}`,
		`{"intent":"Do it.","title":"T","kind":"fix","other_work":["a","b","c","d","e","f"]}`,
	} {
		if _, err := parseScope([]byte(reply)); err == nil {
			t.Errorf("accepted %s", reply)
		}
	}
	reply, err := parseScope([]byte(`{"intent":" Fix  the\nmenus. ","title":"Menus over panels.","kind":"fix"}`))
	if err != nil || reply.Kind != reviewgroups.KindFix || reply.Title != "Menus over panels" || reply.Intent != "Fix the menus." || reply.OtherWork == nil {
		t.Fatalf("%+v %v", reply, err)
	}
}

func TestScopeRequestKeepsTheEnds(t *testing.T) {
	signals := ScopeSignals{Missing: map[string]string{SignalCommits: MissingNotLinked}}
	for i := range maxScopePrompts + 5 {
		signals.Prompts = append(signals.Prompts, ScopePrompt{Text: strings.Repeat("p", i+1)})
	}
	signals.Prompts[0].Text = strings.Repeat("first ", 2000)
	redactor, err := bundle.NewRedactor()
	if err != nil {
		t.Fatal(err)
	}
	request, err := scopeRequest(context.Background(), redactor, signals)
	if err != nil {
		t.Fatal(err)
	}
	var input scopeInput
	if err := json.Unmarshal([]byte(request.User), &input); err != nil {
		t.Fatal(err)
	}
	last := strings.Repeat("p", maxScopePrompts+5)
	if len(input.Prompts) != maxScopePrompts || input.PromptsLeftOut != 5 || input.Prompts[len(input.Prompts)-1] != last ||
		!strings.HasSuffix(input.Prompts[0], "…") || input.LinkedCommits != nil || input.Missing[SignalCommits] != MissingNotLinked {
		t.Fatalf("%d prompts, %d left out, %+v", len(input.Prompts), input.PromptsLeftOut, input.Missing)
	}
}

// fakeScopes records the scope extractions the scheduler asks for.
type fakeScopes struct {
	mu        sync.Mutex
	extracted []string
	// fail fails the extractions of these sessions.
	fail map[string]bool
}

func (s *fakeScopes) Extract(_ context.Context, t Target) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extracted = append(s.extracted, t.ID)
	if s.fail[t.ID] {
		return Report{Outcome: OutcomeFailed}, errors.New("provider down")
	}
	return Report{Outcome: OutcomeExtracted}, nil
}

// fakeUnits records the repositories whose units the scheduler scopes.
type fakeUnits struct {
	mu    sync.Mutex
	repos []string
}

func (u *fakeUnits) Run(_ context.Context, repository string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.repos = append(u.repos, repository)
	return nil
}

func (u *fakeUnits) runs() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.repos...)
}

func (s *fakeScopes) ids() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.extracted...)
}

func TestSchedulerExtractsTheScopeOfIdleSessions(t *testing.T) {
	c := &clock{t0}
	var clockMu sync.Mutex
	now := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return c.now
	}
	quiet := livesessions.Session{Agent: "claude-code", ID: "quiet", State: livesessions.StateIdle, LastActivityAt: t0.Add(-10 * time.Minute), Repository: "o/r"}
	ended := livesessions.Session{Agent: "claude-code", ID: "ended", State: livesessions.StateEnded, LastActivityAt: t0, Repository: "o/r"}
	running := livesessions.Session{Agent: "claude-code", ID: "busy", State: livesessions.StateRunning, LastActivityAt: t0.Add(-time.Hour), Repository: "o/r"}
	tracker := &fakeTracker{sessions: []livesessions.Session{quiet, ended, running}}
	worker, scopes, units := &fakeWorker{outcome: OutcomeUnchanged}, &fakeScopes{}, &fakeUnits{}
	s := &Scheduler{Tracker: tracker, Worker: worker, Scope: scopes, Units: units, Now: now, Tick: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// An ended session at once, after its capture.
	waitFor(t, "the ended session", func() bool { return len(scopes.ids()) == 1 })
	if got := scopes.ids(); got[0] != "ended" || len(worker.targets()) < 2 {
		t.Fatalf("%v, %d captures", got, len(worker.targets()))
	}
	// Its repository's units follow the new scope.
	waitFor(t, "the units", func() bool { return slices.Equal(units.runs(), []string{"o/r"}) })
	// A quiet one once it has been idle long enough, and only once.
	clockMu.Lock()
	c.now = c.now.Add(ScopeIdleAfter)
	clockMu.Unlock()
	waitFor(t, "the idle session", func() bool { return len(scopes.ids()) == 2 })
	time.Sleep(20 * time.Millisecond)
	if got := scopes.ids(); len(got) != 2 || got[1] != "quiet" {
		t.Fatalf("%v", got)
	}
}

func TestSchedulerRetriesAFailedScope(t *testing.T) {
	ended := livesessions.Session{Agent: "claude-code", ID: "ended", State: livesessions.StateEnded, LastActivityAt: t0, Repository: "o/r"}
	scopes, units := &fakeScopes{fail: map[string]bool{"ended": true}}, &fakeUnits{}
	s := &Scheduler{Tracker: &fakeTracker{sessions: []livesessions.Session{ended}}, Worker: &fakeWorker{outcome: OutcomeUnchanged}, Scope: scopes, Units: units,
		Now: (&clock{t0}).Now, Tick: time.Millisecond, scopeRetry: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "the first try", func() bool { return len(scopes.ids()) == 1 })
	waitFor(t, "the retry", func() bool { return len(scopes.ids()) == 2 })
	// A failed scope changes no unit.
	if got := units.runs(); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

// A capture that saved decisions after the session went idle queues its
// scope again: the first one may have read the session before them.
func TestSchedulerRescopesAfterALateCapture(t *testing.T) {
	ended := livesessions.Session{Agent: "claude-code", ID: "ended", State: livesessions.StateEnded, LastActivityAt: t0, Repository: "o/r"}
	scopes, source := &fakeScopes{}, &fakeSource{}
	worker := &fakeWorker{outcome: OutcomeUnchanged}
	s := &Scheduler{Tracker: &fakeTracker{sessions: []livesessions.Session{ended}}, Source: source, Worker: worker, Scope: scopes,
		Now: (&clock{t0}).Now, Tick: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "the scope", func() bool { return len(scopes.ids()) == 1 })
	waitFor(t, "the subscription", func() bool { source.mu.Lock(); defer source.mu.Unlock(); return source.ch != nil })
	worker.mu.Lock()
	worker.outcome = OutcomeExtracted
	worker.mu.Unlock()
	source.send("claude-code", "ended")
	waitFor(t, "the scope after the capture", func() bool { return len(scopes.ids()) == 2 })
}
