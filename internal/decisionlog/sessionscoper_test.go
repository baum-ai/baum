package decisionlog

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/reviewgroups"
)

func newScoperFixture(t *testing.T) (*fixture, *SessionScoper) {
	t.Helper()
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "units")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	units, err := reviewgroups.Open(filepath.Join(dir, "app.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = units.Close() })
	scopes := &Scopes{Store: f.store, Registry: f.registry, Config: f.capturer.Config, Backends: f.capturer.Backends, Home: f.home}
	return f, &SessionScoper{Scopes: scopes, Units: units}
}

// scoped stores a session's scope as an extraction would.
func scoped(t *testing.T, f *fixture, id string, created []int, other ...string) {
	t.Helper()
	f.later(time.Minute)
	if err := f.store.putScope(context.Background(), SessionScope{Agent: "claude-code", SessionID: id, Repository: "o/r", Kind: reviewgroups.KindFeature,
		Title: "Work of " + id, Intent: "Do the work of " + id + ".", OtherWork: other, CreatedPullRequests: created, ExtractedAt: f.clock.now}); err != nil {
		t.Fatal(err)
	}
}

// committed links a commit of the session to pull request number.
func committed(t *testing.T, f *fixture, id string, number int, sha, method string) {
	t.Helper()
	if _, err := f.store.db.Exec(`INSERT INTO session_commit(agent, session_id, repository, sha, method, confidence) VALUES ('claude-code',?,'o/r',?,?,0.95)`, id, sha, method); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.Exec(`INSERT OR IGNORE INTO pull_commit(repository, number, sha, committed_at) VALUES ('o/r',?,?,0)`, number, sha); err != nil {
		t.Fatal(err)
	}
}

func unitMembers(u reviewgroups.Unit) []string {
	var refs []string
	for _, m := range u.Members {
		refs = append(refs, string(m.Type[0])+m.ID)
	}
	return refs
}

func TestSessionScoperJoinsSessionsThroughTheirPullRequests(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	f.backend.document = `{"units":[{"title":"Session cache.","intent":"Cache sessions in SQLite.","kind":"feature","sessions":["s1","s2"],"pull_requests":[10,11]}]}`
	scoped(t, f, "a", []int{10, 11})
	// b carries on a's pull request 11 with a commit of its own.
	scoped(t, f, "b", nil)
	committed(t, f, "b", 11, "c1", "commit_ref")
	// c worked without a pull request; d only edited the files of 12, a
	// heuristic that joins nothing.
	scoped(t, f, "c", nil)
	scoped(t, f, "d", nil)
	committed(t, f, "d", 12, "c2", "files_overlap")
	// 13 holds a commit of no session: no unit.
	if _, err := f.store.db.Exec(`INSERT INTO pull_commit(repository, number, sha, committed_at) VALUES ('o/r',13,'c3',0)`); err != nil {
		t.Fatal(err)
	}

	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, err := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 3 || f.backend.calls != 1 {
		t.Fatalf("%d units, %d calls: %+v", len(units), f.backend.calls, units)
	}
	byTitle := map[string]reviewgroups.Unit{}
	for _, u := range units {
		byTitle[u.Title] = u
		for _, m := range u.Members {
			if m.Method == "" || m.Reason == "" || m.Confidence <= 0 {
				t.Fatalf("member without why: %+v", m)
			}
		}
	}
	joined := byTitle["Session cache"]
	if got := unitMembers(joined); !slices.Equal(got, []string{"p10", "p11", "sa", "sb"}) || joined.Intent != "Cache sessions in SQLite." {
		t.Fatalf("%v %+v", got, joined)
	}
	// A session alone with no other work is its scope, without a call.
	if got := unitMembers(byTitle["Work of c"]); !slices.Equal(got, []string{"sc"}) {
		t.Fatalf("%v", got)
	}
	if got := unitMembers(byTitle["Work of d"]); !slices.Equal(got, []string{"sd"}) {
		t.Fatalf("%v", got)
	}
	// The call saw the redacted titles and each session's pull requests.
	var input unitInput
	if err := json.Unmarshal([]byte(f.backend.users[0]), &input); err != nil || len(input.Sessions) != 2 || !slices.Equal(input.Sessions[1].PullRequests, []int{11}) ||
		f.backend.systems[0] != unitPrompt {
		t.Fatalf("%+v %v", input, err)
	}

	// Run again: the same units keep their IDs, and the reply is reused.
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	again, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	if len(again) != 3 || f.backend.calls != 1 || again[0].ID != units[0].ID {
		t.Fatalf("%d calls %+v", f.backend.calls, again)
	}

	// A later session on pull request 10 joins its unit, which keeps its ID.
	f.backend.document = `{"units":[{"title":"Session cache","intent":"Cache sessions in SQLite.","kind":"feature","sessions":["s1","s2","s3"],"pull_requests":[10,11]}]}`
	scoped(t, f, "e", nil)
	committed(t, f, "e", 10, "c4", "commit_ref")
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	later, err := scoper.Units.UnitsOfSession(ctx, "e")
	if err != nil || len(later) != 1 || later[0].ID != joined.ID || f.backend.calls != 2 {
		t.Fatalf("%+v %v calls=%d", later, err, f.backend.calls)
	}
	// The reply to the old member set is no longer kept.
	var replies int
	if err := f.store.db.QueryRow(`SELECT COUNT(*) FROM session_unit_call`).Scan(&replies); err != nil || replies != 1 {
		t.Fatalf("%d %v", replies, err)
	}
}

func TestSessionScoperSplitsASessionsOtherWork(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	scoped(t, f, "a", []int{20, 21}, "Recheck remote aliases")
	f.backend.document = `{"units":[{"title":"Faster feature text","intent":"Write feature text four features at once.","kind":"fix","sessions":["s1"],"pull_requests":[20]},` +
		`{"title":"Recheck aliases","intent":"Recheck remote aliases with GitHub.","kind":"fix","sessions":["s1"],"pull_requests":[21]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	slices.SortFunc(units, func(a, b reviewgroups.Unit) int { return strings.Compare(a.Title, b.Title) })
	if len(units) != 2 || !slices.Equal(unitMembers(units[0]), []string{"p20", "sa"}) || !slices.Equal(unitMembers(units[1]), []string{"p21", "sa"}) {
		t.Fatalf("%+v", units)
	}
	for _, m := range units[1].Members {
		if m.Type == reviewgroups.MemberSession && m.Method != MethodUnitCall {
			t.Fatalf("%+v", m)
		}
	}

	// A reply that puts a pull request with a session that has none of it is
	// refused, and the unit falls back to the session's scope.
	if err := f.store.putScope(ctx, SessionScope{Agent: "claude-code", SessionID: "a", Repository: "o/r", Kind: reviewgroups.KindFix, Title: "Faster feature text",
		Intent: "Write feature text faster.", OtherWork: []string{"Recheck remote aliases"}, CreatedPullRequests: []int{20, 21}, ExtractedAt: f.clock.now}); err != nil {
		t.Fatal(err)
	}
	f.backend.document = `{"units":[{"title":"Faster feature text","intent":"Write it faster.","kind":"fix","sessions":["s1"],"pull_requests":[20,21,99]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ = scoper.Units.Units(ctx, "o/r", SessionScoperName)
	if len(units) != 1 || units[0].Intent != "Write feature text faster." || !slices.Equal(unitMembers(units[0]), []string{"p20", "p21", "sa"}) {
		t.Fatalf("%+v", units)
	}
}

// keyed stores a session's scope naming issue keys.
func keyed(t *testing.T, f *fixture, id string, created []int, keys []ScopeIssueKey, other ...string) {
	t.Helper()
	f.later(time.Minute)
	if err := f.store.putScope(context.Background(), SessionScope{Agent: "claude-code", SessionID: id, Repository: "o/r", Kind: reviewgroups.KindFeature,
		Title: "Work of " + id, Intent: "Do the work of " + id + ".", OtherWork: other, CreatedPullRequests: created, IssueKeys: keys, ExtractedAt: f.clock.now}); err != nil {
		t.Fatal(err)
	}
}

func TestSessionScoperAddsTheIssuesItsSessionsName(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	keyed(t, f, "a", []int{10}, []ScopeIssueKey{{Key: "WID-7", Sources: []string{"prompt", "branch"}}, {Key: "WID-8", Sources: []string{"prompt"}}})
	// b's prompts named only keys the signals dropped (UTF-8 and the like).
	keyed(t, f, "b", []int{11}, []ScopeIssueKey{})
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	slices.SortFunc(units, func(a, b reviewgroups.Unit) int { return strings.Compare(a.Title, b.Title) })
	if len(units) != 2 || !slices.Equal(unitMembers(units[0]), []string{"lWID-7", "lWID-8", "p10", "sa"}) || !slices.Equal(unitMembers(units[1]), []string{"p11", "sb"}) {
		t.Fatalf("%+v", units)
	}
	want := []reviewgroups.Member{
		{Ref: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: "WID-7"}, Method: MethodSessionNamed, Confidence: 0.9, Reason: `Named in the prompts and branch of session “Work of a”.`, AddedBy: SessionScoperName},
		{Ref: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: "WID-8"}, Method: MethodSessionNamed, Confidence: 0.7, Reason: `Named in the prompts of session “Work of a”.`, AddedBy: SessionScoperName},
	}
	if !slices.Equal(units[0].Members[:2], want) {
		t.Fatalf("%+v", units[0].Members[:2])
	}
}

// A key only branches name is left out when unrelated units' sessions share
// that branch, as a long-lived checkout branch; one named otherwise stays.
func TestSessionScoperLeavesOutABranchKeyOfUnrelatedUnits(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	branch := func(key string) ScopeIssueKey { return ScopeIssueKey{Key: key, Sources: []string{"branch"}} }
	keyed(t, f, "a", []int{10}, []ScopeIssueKey{branch("WID-5"), branch("WID-6")})
	keyed(t, f, "b", []int{11}, []ScopeIssueKey{branch("WID-5")})
	keyed(t, f, "c", []int{12}, []ScopeIssueKey{{Key: "WID-5", Sources: []string{"prompt", "branch"}}})
	// d and e share #13 and its branch's key: one unit, named by both.
	keyed(t, f, "d", []int{13}, []ScopeIssueKey{branch("WID-7")})
	keyed(t, f, "e", nil, []ScopeIssueKey{branch("WID-7")})
	committed(t, f, "e", 13, "c1", "commit_ref")
	f.backend.document = `{"units":[{"title":"Work of d","intent":"Do it.","kind":"feature","sessions":["s1","s2"],"pull_requests":[13]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	slices.SortFunc(units, func(a, b reviewgroups.Unit) int { return strings.Compare(a.Title, b.Title) })
	if len(units) != 4 || !slices.Equal(unitMembers(units[0]), []string{"lWID-6", "p10", "sa"}) || !slices.Equal(unitMembers(units[1]), []string{"p11", "sb"}) ||
		!slices.Equal(unitMembers(units[2]), []string{"lWID-5", "p12", "sc"}) || !slices.Equal(unitMembers(units[3]), []string{"lWID-7", "p13", "sd", "se"}) {
		t.Fatalf("%+v", units)
	}
	if r := units[3].Members[0].Reason; r != `Named in the branch of sessions “Work of d”, “Work of e”.` {
		t.Fatal(r)
	}
}

// A part the unit call split off without a pull request says so, and the
// session's issues go to each part with less confidence.
func TestSessionScoperSplitPartWithoutAPullRequest(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	keyed(t, f, "a", []int{20}, []ScopeIssueKey{{Key: "WID-9", Sources: []string{"branch"}}}, "Answer a question")
	f.backend.document = `{"units":[{"title":"Faster feature text","intent":"Write feature text faster.","kind":"fix","sessions":["s1"],"pull_requests":[20]},` +
		`{"title":"Answer a question","intent":"Explain the cache.","kind":"investigation","sessions":["s1"],"pull_requests":[]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	slices.SortFunc(units, func(a, b reviewgroups.Unit) int { return strings.Compare(a.Title, b.Title) })
	if len(units) != 2 || units[0].Reasons[0] != `Session “Work of a”; this part of its work has no pull request.` ||
		units[1].Reasons[0] != `Session “Work of a” and the pull requests it opened or made commits in.` {
		t.Fatalf("%+v", units)
	}
	for _, u := range units {
		if m := u.Members[0]; m.ID != "WID-9" || m.Confidence != 0.5 {
			t.Fatalf("%+v", u.Members)
		}
	}
}

// One session's work of more pull requests than a unit holds is cut into
// even parts by number.
func TestSessionScoperCutsALargeSessionUnit(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	var created []int
	for n := 1; n <= reviewgroups.MaxUnitPullRequests+2; n++ {
		created = append(created, n)
	}
	// Keys only its pull requests name stay with the units API, which lists
	// each part's own; the prompts' go to every part.
	keyed(t, f, "a", created, []ScopeIssueKey{{Key: "WID-1", Sources: []string{"pull_request"}}, {Key: "WID-2", Sources: []string{"prompt"}}})
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	slices.SortFunc(units, func(a, b reviewgroups.Unit) int { return strings.Compare(a.Title, b.Title) })
	if len(units) != 2 || f.backend.calls != 0 || units[0].Title != "Work of a (1 of 2)" || units[1].Title != "Work of a (2 of 2)" {
		t.Fatalf("%+v", units)
	}
	if got := unitMembers(units[0]); !slices.Equal(got, []string{"lWID-2", "p1", "p2", "p3", "p4", "p5", "sa"}) {
		t.Fatalf("%v", got)
	}
	if got := unitMembers(units[1]); !slices.Equal(got, []string{"lWID-2", "p10", "p6", "p7", "p8", "p9", "sa"}) {
		t.Fatalf("%v", got)
	}
}

// Only open pull requests cut a session's work: merged ones join beside
// them as far as there is room, the latest first, closed ones are left out,
// and a session whose pull requests all merged makes no unit.
func TestSessionScoperCutsByOpenWork(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	var created []int
	for n := 1; n <= 12; n++ {
		state := "open"
		if n <= 9 {
			state = "closed"
		}
		pull(t, f, n, state, "PR "+strconv.Itoa(n), "", "b", f.clock.now)
		created = append(created, n)
	}
	pull(t, f, 20, "closed", "Done", "", "c", f.clock.now)
	// All closed ones merged but #8, which closed unmerged.
	if _, err := f.store.db.Exec(`UPDATE pull_request SET merged_at=1 WHERE state='closed' AND number<>8`); err != nil {
		t.Fatal(err)
	}
	scoped(t, f, "a", created)
	scoped(t, f, "b", []int{20})
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	if len(units) != 1 || units[0].Title != "Work of a" {
		t.Fatalf("%+v", units)
	}
	if got := units[0].PullRequests(); !slices.Equal(got, []int{4, 5, 6, 7, 9, 10, 11, 12}) {
		t.Fatalf("%v", got)
	}
}

// With session scope off, the units come from the stored scopes and unit
// replies, without a model call.
func TestSessionScoperBuildsFromStoredScopesWhileScopeIsOff(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	f.backend.document = `{"units":[{"title":"Session cache","intent":"Cache sessions in SQLite.","kind":"feature","sessions":["s1","s2"],"pull_requests":[10]}]}`
	scoped(t, f, "a", []int{10})
	scoped(t, f, "b", nil)
	committed(t, f, "b", 10, "c1", "commit_ref")
	if err := scoper.Run(ctx, "o/r"); err != nil || f.backend.calls != 1 {
		t.Fatalf("%v calls=%d", err, f.backend.calls)
	}
	f.registry.prefs.Decisions.Scope = new(false)
	// The stored reply names the unit; a new session gets its own unit from
	// its scope.
	scoped(t, f, "c", []int{11})
	if _, err := scoper.Units.ReplaceUnits(ctx, "o/r", SessionScoperName, nil); err != nil {
		t.Fatal(err)
	}
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	titles := func() []string {
		units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
		var out []string
		for _, u := range units {
			out = append(out, u.Title)
		}
		slices.Sort(out)
		return out
	}
	if got := titles(); !slices.Equal(got, []string{"Session cache", "Work of c"}) || f.backend.calls != 1 {
		t.Fatalf("%v calls=%d", got, f.backend.calls)
	}
	// Work no reply covers takes its leading session's scope, still without
	// a call.
	scoped(t, f, "d", nil)
	committed(t, f, "d", 11, "c2", "commit_ref")
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if got := titles(); !slices.Equal(got, []string{"Session cache", "Work of c"}) || f.backend.calls != 1 {
		t.Fatalf("%v calls=%d", got, f.backend.calls)
	}
}

func TestSessionScoperLeavesARepositoryNotPicked(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	scoped(t, f, "a", []int{10})
	f.registry.picked = false
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if units, _ := scoper.Units.Units(ctx, "o/r", ""); len(units) != 0 {
		t.Fatalf("%+v", units)
	}
}

func TestComponentsStopGrowingAtTheCap(t *testing.T) {
	var sessions []unitSession
	for i := range maxUnitSessions + 2 {
		sessions = append(sessions, unitSession{scope: SessionScope{SessionID: strconv.Itoa(i)}, pulls: []unitPull{{Number: 1}}})
	}
	got := components(sessions)
	if len(got) != 3 || len(got[0]) != maxUnitSessions || len(got[1]) != 1 {
		t.Fatalf("%v", got)
	}
	// Done pull requests do not count toward the cap of open ones.
	a := unitSession{scope: SessionScope{SessionID: "a"}, pulls: []unitPull{{Number: 1}}}
	b := unitSession{scope: SessionScope{SessionID: "b"}, pulls: []unitPull{{Number: 1}}}
	for n := 2; n <= reviewgroups.MaxUnitPullRequests+4; n++ {
		b.pulls = append(b.pulls, unitPull{Number: n, Done: n > 2})
	}
	if got := components([]unitSession{a, b}); len(got) != 1 {
		t.Fatalf("%v", got)
	}
}

func TestNoScopeForASessionWithoutWork(t *testing.T) {
	one := []ScopePrompt{{Text: "hello"}}
	if got := noScope(ScopeSignals{Prompts: one, Decisions: []ScopeDecision{}}); got != ReasonNoWork {
		t.Fatal(got)
	}
	// Decisions never read are unknown, and a second prompt is work.
	if got := noScope(ScopeSignals{Prompts: one}); got != "" {
		t.Fatal(got)
	}
	if got := noScope(ScopeSignals{Prompts: append(one, one...), Decisions: []ScopeDecision{}}); got != "" {
		t.Fatal(got)
	}
}

// A failed call merges units a session's work was split into; once a call
// succeeds they come apart under their old IDs. The failed input waits
// before it is paid for again.
func TestSessionScoperKeepsIDsThroughAFailedCall(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	scoped(t, f, "a", []int{20, 21}, "Recheck remote aliases")
	f.backend.document = `{"units":[{"title":"One","intent":"Do one.","kind":"fix","sessions":["s1"],"pull_requests":[20]},` +
		`{"title":"Two","intent":"Do two.","kind":"fix","sessions":["s1"],"pull_requests":[21]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	ids := func() []string {
		units, err := scoper.Units.Units(ctx, "o/r", SessionScoperName)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, u := range units {
			out = append(out, u.ID)
		}
		slices.Sort(out)
		return out
	}
	split := ids()
	if len(split) != 2 {
		t.Fatal(split)
	}

	scoped(t, f, "b", nil)
	committed(t, f, "b", 21, "c1", "commit_ref")
	f.backend.fail = errors.New("provider down")
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	merged := ids()
	if len(merged) != 1 || !slices.Contains(split, merged[0]) {
		t.Fatalf("%v from %v", merged, split)
	}
	calls := f.backend.calls
	if err := scoper.Run(ctx, "o/r"); err != nil || f.backend.calls != calls {
		t.Fatalf("%v: the failed call was made again at once (%d calls)", err, f.backend.calls)
	}

	f.later(FailureDelay)
	f.backend.fail = nil
	f.backend.document = `{"units":[{"title":"One","intent":"Do one.","kind":"fix","sessions":["s1"],"pull_requests":[20]},` +
		`{"title":"Two","intent":"Do two.","kind":"fix","sessions":["s1","s2"],"pull_requests":[21]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, split) {
		t.Fatalf("%v, want %v", got, split)
	}
}

// A review readies the units of its sessions: one never extracted gets its
// scope and a unit at once; one with a stored scope costs no extraction.
func TestSessionScoperEnsureUnitsExtractsOnlyWhatIsMissing(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	write(t, f.path, claudeTurn("s1", 1, "Use SQLite for the cache.", "Done."))
	f.backend.document = `{"intent":"Cache sessions in SQLite.","title":"SQLite session cache.","kind":"feature","other_work":[]}`
	scoper.EnsureUnits(ctx, "o/r", []Target{{Agent: f.target.Agent, ID: f.target.ID}})
	units, err := scoper.Units.UnitsOfSession(ctx, f.target.ID)
	if err != nil || len(units) != 1 || units[0].Title != "SQLite session cache" || f.backend.calls != 1 {
		t.Fatalf("%+v %v calls=%d", units, err, f.backend.calls)
	}
	// A pull request linked to the session later, through its commits,
	// joins its unit at the next review without extracting again.
	committed(t, f, f.target.ID, 12, "c9", "commit_ref")
	scoper.EnsureUnits(ctx, "o/r", []Target{{Agent: f.target.Agent, ID: f.target.ID}})
	units, err = scoper.Units.UnitsOfSession(ctx, f.target.ID)
	if err != nil || len(units) != 1 || !slices.Contains(unitMembers(units[0]), "p12") || f.backend.calls != 1 {
		t.Fatalf("%+v %v calls=%d", units, err, f.backend.calls)
	}
}

// A scoper's run tells the app nothing; the choice after the scopers ran
// does, once, so an open pull request page reads its units again only when
// no two of them hold the same work.
func TestSessionScoperReportsSavedUnits(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	scoped(t, f, "a", []int{10})
	pull(t, f, 10, "open", "Ten", "", "ten", f.clock.now)
	pull(t, f, 11, "open", "Eleven", "", "eleven", f.clock.now)
	// Another scoper's unit holds #10 too: one of the two is chosen.
	other := &savingRunner{units: scoper.Units, scoper: LinearProjectScoperName, pulls: []int{10, 11}}
	scopers := &UnitScopers{Registry: f.registry, Store: f.store, Units: scoper.Units, Session: scoper,
		Others: map[string]UnitRunner{LinearProjectScoperName: other}}
	changed := 0
	f.store.Changed = func() {
		changed++
		// The app reads the units only once they were chosen among: no two
		// shown units hold #10.
		if shown, _ := scoper.Units.UnitsOfPullRequest(ctx, "o/r", 10); len(shown) != 1 {
			t.Errorf("the app was told while %d units hold #10", len(shown))
		}
	}
	// A scoper's run alone tells the app nothing: the choice does.
	if err := scoper.Run(ctx, "o/r"); err != nil || changed != 0 || f.backend.calls != 0 {
		t.Fatalf("a scoper's run told the app %d times with %d calls: %v", changed, f.backend.calls, err)
	}
	scopers.Refresh(ctx, "o/r", true, LinearProjectScoperName)
	if changed != 1 {
		t.Errorf("changed %d times, want once", changed)
	}
	// The same units again change nothing.
	scopers.Refresh(ctx, "o/r", false, LinearProjectScoperName)
	if err := scopers.Run(ctx, "o/r"); err != nil || changed != 1 {
		t.Errorf("an unchanged run sent a change (%d), err %v", changed, err)
	}
}

// savingRunner is a scoper that saves one unit of pulls, under the ID of the
// one it saved before.
type savingRunner struct {
	units  *reviewgroups.Store
	scoper string
	pulls  []int
	// err fails the run after it saved its unit.
	err error
}

func (r *savingRunner) Run(ctx context.Context, repository string) error {
	unit := reviewgroups.Unit{Title: r.scoper}
	for _, n := range r.pulls {
		unit.Members = append(unit.Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n)})
	}
	if own, _ := r.units.Units(ctx, repository, r.scoper); len(own) > 0 {
		unit.ID = own[0].ID
	}
	if _, err := r.units.ReplaceUnits(ctx, repository, r.scoper, []reviewgroups.Unit{unit}); err != nil {
		return err
	}
	return r.err
}

// A scoper run by hand that fails after saving its units still has them
// chosen among, and the app told.
func TestRunScoperChoosesAfterAFailedRun(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	pull(t, f, 10, "open", "Ten", "", "ten", f.clock.now)
	first := &savingRunner{units: scoper.Units, scoper: LinearIssueScoperName, pulls: []int{10}}
	failing := &savingRunner{units: scoper.Units, scoper: LinearProjectScoperName, pulls: []int{10}, err: errors.New("Linear went away")}
	scopers := &UnitScopers{Store: f.store, Units: scoper.Units,
		Others: map[string]UnitRunner{LinearIssueScoperName: first, LinearProjectScoperName: failing}}
	if err := scopers.RunScoper(ctx, "o/r", LinearIssueScoperName); err != nil {
		t.Fatal(err)
	}
	changed := 0
	f.store.Changed = func() { changed++ }
	if err := scopers.RunScoper(ctx, "o/r", LinearProjectScoperName); err == nil || changed != 1 {
		t.Fatalf("failed run: %v, told the app %d times", err, changed)
	}
	if shown, _ := scoper.Units.UnitsOfPullRequest(ctx, "o/r", 10); len(shown) != 1 || shown[0].Scoper != LinearIssueScoperName {
		t.Fatalf("units of #10 after a failed run: %+v", shown)
	}
}

// pulled stores pull request number as opened from branch head, open,
// merged or closed.
func pulled(t *testing.T, f *fixture, number int, head, state string) {
	t.Helper()
	var at any
	if state == "merged" {
		state, at = "closed", 1
	}
	if _, err := f.store.db.Exec(`INSERT INTO pull_request(repository,number,title,state,head_ref,head_sha,base_sha,created_at,updated_at,merged_at) VALUES ('o/r',?,'t',?,?,'h','b',0,0,?)`,
		number, state, head, at); err != nil {
		t.Fatal(err)
	}
}

// branched stores a session's scope as an extraction on branches would.
func branched(t *testing.T, f *fixture, id string, created []int, branches ...string) {
	t.Helper()
	f.later(time.Minute)
	if err := f.store.putScope(context.Background(), SessionScope{Agent: "claude-code", SessionID: id, Repository: "o/r", Kind: reviewgroups.KindFeature,
		Title: "Work of " + id, Intent: "Do the work of " + id + ".", CreatedPullRequests: created, Branches: branches, ExtractedAt: f.clock.now}); err != nil {
		t.Fatal(err)
	}
}

// A session with no pull request joins the unit of the pull request opened
// from its branch, unless other units' pull requests or sessions are on that
// branch too, or that pull request is done: a unit of merged work only is
// not made, and the session would be in no unit.
func TestSessionScoperJoinsASessionOnAUnitsBranch(t *testing.T) {
	ctx := context.Background()
	f, scoper := newScoperFixture(t)
	pulled(t, f, 10, "paul/context", "open")
	branched(t, f, "a", []int{10}, "paul/context")
	branched(t, f, "b", nil, "paul/context")
	branched(t, f, "b2", nil, "paul/context")
	// dev is the branch of #11 and #12, which are not one unit's.
	pulled(t, f, 11, "dev", "open")
	pulled(t, f, 12, "dev", "open")
	branched(t, f, "c", []int{11})
	branched(t, f, "d", []int{12})
	branched(t, f, "e", nil, "dev")
	// #13's session also worked on f's branch, the branch of #14.
	pulled(t, f, 13, "sam/thirteen", "open")
	pulled(t, f, 14, "sam/shared", "open")
	branched(t, f, "g", []int{13}, "sam/thirteen", "sam/shared")
	branched(t, f, "h", []int{14}, "sam/shared")
	branched(t, f, "i", nil, "sam/shared")
	// #15 on j's branch is merged.
	pulled(t, f, 15, "paul/wip", "merged")
	branched(t, f, "m", []int{15}, "paul/wip")
	branched(t, f, "j", nil, "paul/wip")
	// #16 on k's branch was closed without merging.
	pulled(t, f, 16, "paul/dropped", "closed")
	branched(t, f, "n", []int{16}, "paul/dropped")
	branched(t, f, "k", nil, "paul/dropped")
	f.backend.document = `{"units":[{"title":"Review context","intent":"Give reviews the connector context.","kind":"feature","sessions":["s1","s2","s3"],"pull_requests":[10]}]}`
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, _ := scoper.Units.Units(ctx, "o/r", SessionScoperName)
	byMembers := map[string]reviewgroups.Unit{}
	for _, u := range units {
		byMembers[strings.Join(unitMembers(u), " ")] = u
	}
	joined, ok := byMembers["p10 sa sb sb2"]
	if !ok {
		t.Fatalf("%+v", slices.Collect(maps.Keys(byMembers)))
	}
	if want := `Session “Work of b” worked on paul/context, the branch of #10. Session “Work of b2” worked on paul/context, the branch of #10.`; joined.Reasons[0] != want {
		t.Fatal(joined.Reasons)
	}
	for _, m := range joined.Members {
		if m.ID == "b" && (m.Confidence != 0.8 || m.Reason != "Worked on paul/context, the branch of #10.") {
			t.Fatalf("%+v", m)
		}
	}
	for _, alone := range []string{"se", "si", "sj", "sk"} {
		if _, ok := byMembers[alone]; !ok {
			t.Fatalf("%s joined: %+v", alone, slices.Collect(maps.Keys(byMembers)))
		}
	}
}

// A session whose scope has no title is named by its ID.
func TestSessionScoperNamesAnUntitledSessionByID(t *testing.T) {
	sessions := []unitSession{{scope: SessionScope{SessionID: "7ac595cb-1234"}}, {scope: SessionScope{SessionID: "x", Title: "Add videos"}}}
	if got := joinReason(sessions, []int{0}); got != "Session 7ac595cb, which opened no pull request." {
		t.Fatal(got)
	}
	if got := joinReason(sessions, []int{1}); got != `Session “Add videos”, which opened no pull request.` {
		t.Fatal(got)
	}
}
