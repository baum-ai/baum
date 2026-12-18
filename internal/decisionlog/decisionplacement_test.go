package decisionlog

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/features/adaptive"
	"github.com/baum-ai/baum/features/consolidate"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/repos"
)

// placement is the stored placement of a decision in the repository's
// current version, the zero one without a row.
func (f *featureFixture) placement(decision string) placement {
	f.t.Helper()
	rows, err := placements(context.Background(), f.store.db, f.live(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	return rows[decision]
}

func (f *featureFixture) place() int {
	f.t.Helper()
	n, err := f.store.PlaceDecisions(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *featureFixture) revision() int64 {
	f.t.Helper()
	revision, err := f.store.revision(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	return revision
}

// list saves pull request number as a sync lists it, with a title and head.
func (f *featureFixture) list(number int, title, head string) {
	f.t.Helper()
	p := github.ListedPull{Number: number, Title: title, HeadSHA: head, HeadRef: "b", BaseRef: "main", BaseSHA: "base", DefaultBranch: "main", UpdatedAt: f.clock.now}
	if err := f.store.db.QueryRow(`SELECT body, state FROM pull_request WHERE number=?`, number).Scan(&p.Body, &p.State); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.SavePulls(context.Background(), repo, []github.ListedPull{p}, "", time.Time{}); err != nil {
		f.t.Fatal(err)
	}
}

// link captures session s1, whose decision cites file, and links it to pull
// request number.
func (f *featureFixture) link(number int, file string) {
	f.t.Helper()
	f.saveSession("s1", file)
	f.exec(`INSERT INTO pull_commit(repository, number, sha, committed_at) VALUES (?, ?, 'c1', 0)`, repo, number)
	f.exec(`INSERT INTO session_commit(agent, session_id, repository, sha, method, confidence) VALUES ('claude-code','s1',?,'c1','entire',1)`, repo)
}

// placer is a worker whose stages are paused and have no clone: it only
// places decisions.
func (f *featureFixture) placer(changed func()) *FeatureWorker {
	return &FeatureWorker{Store: f.store, Now: f.clock.Now, Changed: changed,
		Registry: featureRegistry{prefs: repos.Preferences{Automatic: false}, repositories: []repos.Repository{{Repository: repo}}}}
}

// shown are the ids of the decisions a feature's detail lists, a key one
// with a star.
func (f *timelineFixture) shown(feature string) string {
	f.t.Helper()
	var detail struct {
		PullRequests []struct{ Decisions []timelineDecision } `json:"pull_requests"`
		Sessions     []timelineSession                        `json:"sessions"`
	}
	if code := f.get("/api/timeline/features/"+feature, nil, &detail); code != http.StatusOK {
		f.t.Fatalf("feature %s = %d", feature, code)
	}
	var listed []timelineDecision
	for _, p := range detail.PullRequests {
		listed = append(listed, p.Decisions...)
	}
	for _, session := range detail.Sessions {
		listed = append(listed, session.Decisions...)
	}
	var ids []string
	for _, d := range listed {
		id := d.ID
		if d.Key {
			id += "*"
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ",")
}

// The Timeline shows the stored placements alone. A store without any, as an
// earlier version left it, is filled by the feature worker's next pass, also
// while its stages are paused and without a clone; the passes after it write
// nothing.
func TestTimelineReadsStoredPlacements(t *testing.T) {
	f := newTimelineFixture(t)
	if got := f.shown("F1"); got != "d-s1*" {
		t.Fatalf("seeded F1 = %q", got)
	}
	f.exec(`DELETE FROM feature_decision`)
	if got := f.shown("F1"); got != "" {
		t.Fatalf("F1 without placements = %q: the read placed them", got)
	}
	changed := 0
	w := f.placer(func() { changed++ })
	w.RunOnce(context.Background())
	if got := f.shown("F1"); got != "d-s1" {
		t.Fatalf("F1 after a pass = %q, want file evidence's placement, no key", got)
	}
	if p := f.placement("d-s1"); p.version != fallbackVersion || p.Pull != 1 || changed != 1 {
		t.Fatalf("placement %+v, %d changes", p, changed)
	}
	// Fileless, so no evidence: no row.
	if p := f.placement("d-s2"); p != (placement{}) {
		t.Fatalf("fileless decision placed %+v", p)
	}
	before := f.revision()
	w.RunOnce(context.Background())
	w.RunOnce(context.Background())
	if n := f.place(); n != 0 || f.revision() != before || changed != 1 {
		t.Fatalf("settled placements written again: %d rows, revision %d to %d, %d changes", n, before, f.revision(), changed)
	}
	// At the revision they were found settled at, they are not read again.
	f.exec(`DELETE FROM feature_decision WHERE decision_id='d-s1'`)
	f.exec(`UPDATE timeline_revision SET revision=? WHERE repository=?`, before, repo)
	w.RunOnce(context.Background())
	if p := f.placement("d-s1"); p != (placement{}) {
		t.Fatalf("placed again at an unchanged revision: %+v", p)
	}
	f.exec(`UPDATE timeline_revision SET revision=revision+1 WHERE repository=?`, repo)
	w.RunOnce(context.Background())
	if got := f.shown("F1"); got != "d-s1" {
		t.Fatalf("F1 at a new revision = %q", got)
	}
	// A session captured again in another repository takes its decisions along.
	f.exec(`UPDATE capture_session SET repository=? WHERE session_id='s1'`, gadgets)
	if got := f.shown("F1"); got != "" {
		t.Fatalf("F1 once its session is another repository's = %q", got)
	}
}

// A decision keeps file evidence's placement while the semantic call fails
// and backs off; the answer then replaces it, and stands until its input
// changes.
func TestFallbackPlacementUntilAnswered(t *testing.T) {
	f := newFeatureFixture(t)
	feature := f.placed()
	attribute := func() {
		t.Helper()
		if _, err := f.worker.AttributeDecisions(context.Background(), repo, "", FeatureOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	f.backend.attribute = func(string) (string, error) { return "", errors.New("unavailable") }
	changed := 0
	f.worker.Changed = func() { changed++ }
	attribute()
	if changed != 1 {
		t.Fatalf("%d change events for the stored fallback", changed)
	}
	if p := f.placement("d-s1"); f.backend.calls["attribution"] == 0 || p.version != fallbackVersion || p.FeatureID != feature || p.KeyEligible {
		t.Fatalf("after a failed call %+v", p)
	}
	calls := f.backend.calls["attribution"]
	attribute()
	if p := f.placement("d-s1"); f.backend.calls["attribution"] != calls || p.FeatureID != feature {
		t.Fatalf("backing off: %d calls, then %d, %+v", calls, f.backend.calls["attribution"], p)
	}

	f.backend.attribute = nil
	f.clock.now = f.clock.now.Add(48 * time.Hour)
	attribute()
	answer := f.placement("d-s1")
	if answer.version != attributionVersion || answer.FeatureID != feature || !answer.KeyEligible || answer.Hash == "" {
		t.Fatalf("answered %+v", answer)
	}
	revision := f.revision()
	if n := f.place(); n != 0 || f.revision() != revision || f.placement("d-s1") != answer {
		t.Fatalf("a current answer was replaced: %d rows, %+v", n, f.placement("d-s1"))
	}
	f.exec(`UPDATE pull_request SET title='Export gadgets' WHERE number=1`)
	if n := f.place(); n != 1 {
		t.Fatalf("stale answer: %d rows written", n)
	}
	if p := f.placement("d-s1"); p.version != fallbackVersion || p.FeatureID != feature || p.KeyEligible {
		t.Fatalf("stale answer placed %+v", p)
	}
}

// An input too large to ask about leaves the fallback.
func TestFallbackPlacementOfAnOversizedInput(t *testing.T) {
	f := newFeatureFixture(t)
	feature := f.placed()
	f.exec(`UPDATE pull_request SET body=? WHERE number=1`, strings.Repeat("x", 600<<10))
	if _, err := f.worker.AttributeDecisions(context.Background(), repo, "", FeatureOptions{}); err != nil {
		t.Fatal(err)
	}
	if p := f.placement("d-s1"); f.backend.calls["attribution"] != 0 || p.version != fallbackVersion || p.FeatureID != feature {
		t.Fatalf("%d calls, %+v", f.backend.calls["attribution"], p)
	}
}

// A stale answer's fallback leaves the feature's text alone. Text is written
// once for the new head, from the next answer, and keeps its key decisions.
func TestStaleAnswerRewritesTextOnce(t *testing.T) {
	f := newFeatureFixture(t)
	feature := f.placed()
	f.clock.now = f.clock.now.Add(FeatureQuiet)
	f.summarize(FeatureOptions{})
	_, written, _ := f.text(feature)
	if f.backend.calls["text"] != 1 || !strings.Contains(written, "d-s1") {
		t.Fatalf("%d text calls, keys %s", f.backend.calls["text"], written)
	}
	// A new head stales the answer and, unlike a new title, marks nothing.
	f.backend.attribute = func(string) (string, error) { return "", errors.New("unavailable") }
	f.list(1, "Export widgets", "h2")
	if n := f.place(); n != 1 || f.placement("d-s1").version != fallbackVersion {
		t.Fatalf("%d rows written, %+v", n, f.placement("d-s1"))
	}
	f.clock.now = f.clock.now.Add(FeatureQuiet)
	f.summarize(FeatureOptions{})
	if _, keys, _ := f.text(feature); f.backend.calls["text"] != 1 || keys != written {
		t.Fatalf("while stale: %d text calls, keys %s", f.backend.calls["text"], keys)
	}
	f.backend.attribute = nil
	f.clock.now = f.clock.now.Add(48 * time.Hour)
	f.summarize(FeatureOptions{})
	f.summarize(FeatureOptions{})
	if _, keys, clean := f.text(feature); !f.placement("d-s1").KeyEligible || f.backend.calls["text"] != 2 || keys != written || !clean {
		t.Fatalf("answered again: %+v, %d text calls, keys %s", f.placement("d-s1"), f.backend.calls["text"], keys)
	}
}

// An answer that moves a decision puts behind the text of the feature the
// last answer named, although fallbacks were stored in between.
func TestAnswerAfterFallbackMarksTheFeatureItLeft(t *testing.T) {
	f, dir, head := semanticFixture(t)
	from, to := `"feature_id":"settings","pull_number":1`, `"feature_id":"settings","pull_number":1`
	f.worker.Backends.Claude = func(string) generate.CheckedBackend {
		return &sourceBackend{read: func(req agent.Request) (agent.Result, error) {
			result := attributionAnswer(t, req)
			if !strings.Contains(string(result.Document), from) {
				t.Fatalf("no answer to move in %s", result.Document)
			}
			result.Document = []byte(strings.Replace(string(result.Document), from, to, 1))
			return result, nil
		}}
	}
	attribute := func() {
		t.Helper()
		if _, err := f.worker.AttributeDecisions(context.Background(), repo, dir, FeatureOptions{Manual: true}); err != nil {
			t.Fatal(err)
		}
	}
	attribute()
	f.exec(`UPDATE feature SET summarized_version=membership_version`)
	// Both features' pull requests touch the decision's file, so the first
	// fallback names neither; the second, with one left, names settings.
	f.list(2, "AppImage builds", head)
	f.place()
	if p := f.placement("settings-choice"); p.version != fallbackVersion || p.FeatureID != "" || p.answered != "settings" {
		t.Fatalf("first fallback %+v", p)
	}
	f.exec(`UPDATE pull_request SET paths_json='["packaging.go"]' WHERE number=1`)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='[]'`)
	f.place()
	if p := f.placement("settings-choice"); p.version != fallbackVersion || p.FeatureID != "appimage" || p.answered != "settings" {
		t.Fatalf("second fallback %+v", p)
	}
	if _, _, clean := f.text("settings"); !clean {
		t.Fatal("a fallback put the text behind")
	}
	to = `"feature_id":"appimage","pull_number":2`
	attribute()
	if p := f.placement("settings-choice"); p.version != attributionVersion || p.FeatureID != "appimage" {
		t.Fatalf("moved %+v", p)
	}
	if _, _, clean := f.text("settings"); clean {
		t.Fatal("settings' text still counts as current without the decision it cites")
	}
}

// A placing that read the rows before a semantic answer was stored keeps the
// answer.
func TestPlacingKeepsANewerAnswer(t *testing.T) {
	f := newFeatureFixture(t)
	ctx := context.Background()
	feature := f.placed()
	before, err := placements(ctx, f.store.db, f.live(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.worker.AttributeDecisions(ctx, repo, "", FeatureOptions{}); err != nil {
		t.Fatal(err)
	}
	answer := f.placement("d-s1")
	late := placement{version: fallbackVersion, decisionResolution: decisionResolution{DecisionID: "d-s1", FeatureID: feature}}
	n, err := f.store.storeFallbacks(ctx, f.live(), repo, before, []placement{late})
	if err != nil || n != 0 || answer.version != attributionVersion || f.placement("d-s1") != answer {
		t.Fatalf("%d rows written, %v: %+v was %+v", n, err, f.placement("d-s1"), answer)
	}
}

// A built version has its decisions placed at the moment it goes live.
func TestBuiltVersionGoesLivePlaced(t *testing.T) {
	build := func(t *testing.T, f *featureFixture, dir string, o BuildOptions) {
		// The trigger counts the rows inside the switch's own transaction.
		f.exec(`CREATE TABLE at_switch(placed INTEGER)`)
		f.exec(`CREATE TRIGGER at_switch AFTER UPDATE OF state ON feature_version WHEN NEW.state='current' BEGIN
INSERT INTO at_switch SELECT COUNT(*) FROM feature_decision WHERE version_id=NEW.id AND feature_id!=''; END`)
		report, err := f.worker.Build(context.Background(), repo, dir, o)
		if err != nil || !report.Current {
			t.Fatalf("%+v %v", report, err)
		}
		if n := f.count(`SELECT placed FROM at_switch`); n != 1 {
			t.Fatalf("%d decisions placed at the switch", n)
		}
	}
	t.Run("legacy", func(t *testing.T) {
		f := newFeatureFixture(t)
		f.clock.now = t0.Add(200 * 24 * time.Hour)
		f.history(3)
		f.link(1, "p1.go")
		f.backend.batch = func(user string) (string, error) { return batchReply(t, user, ""), nil }
		build(t, f, t.TempDir(), BuildOptions{Taxonomy: TaxonomyNone})
	})
	t.Run("adaptive", func(t *testing.T) {
		f, dir, _ := adaptiveFixture(t)
		f.pull(1, "PR 1", f.clock.now.Add(-time.Hour), "h", []string{"src/search/a.go"})
		f.link(1, "src/search/a.go")
		f.backend.task = func(agent.Request) (agent.Result, error) {
			return adaptiveTaskReply(t, adaptive.Reply{Action: "finish", Selected: []int{1}, Scopes: []adaptive.Scope{widgetScope()},
				Assignments: []adaptive.Assignment{{Number: 1, Scope: "widgets", Reason: "Builds widget search"}}}), nil
		}
		build(t, f, dir, BuildOptions{Adaptive: true})
	})
}

// When a decision's pull request moves to another feature, or its link goes,
// it stays where it was until it is placed again. The writer puts behind the
// text of the features it was in and is in.
func TestPlacementFollowsPullRequestLinks(t *testing.T) {
	f := newTimelineFixture(t)
	ctx := context.Background()
	f.exec(`DELETE FROM feature_decision`)
	f.place()
	for _, step := range []struct {
		name          string
		write         func() error
		before, after [2]string
		behind        string
	}{
		{"moved", func() error {
			_, err := f.store.placePull(ctx, f.live(), repo, placedPull{Number: 1, HeadSHA: "h1", Paths: []string{"export.go"}}, placeTarget{FeatureID: "F2"}, f.clock.now)
			return err
		}, [2]string{"d-s1", ""}, [2]string{"", "d-s1"}, "F1,F2"},
		{"unlinked", func() error { return f.store.ReplaceSessionCommits(ctx, repo, []string{"c1"}, nil, time.Time{}) },
			[2]string{"", "d-s1"}, [2]string{"", ""}, "F2"},
	} {
		f.exec(`UPDATE feature SET summarized_version=membership_version`)
		if err := step.write(); err != nil {
			t.Fatal(err)
		}
		if got := [2]string{f.shown("F1"), f.shown("F2")}; got != step.before {
			t.Fatalf("%s, before placing: %q", step.name, got)
		}
		if n := f.place(); n != 1 {
			t.Fatalf("%s: %d rows written", step.name, n)
		}
		if got := [2]string{f.shown("F1"), f.shown("F2")}; got != step.after {
			t.Fatalf("%s, after placing: %q", step.name, got)
		}
		behind, err := collect(scanString)(f.store.db.Query(`SELECT id FROM feature WHERE summarized_version<membership_version ORDER BY id`))
		if err != nil || strings.Join(behind, ",") != step.behind {
			t.Fatalf("%s: text behind of %v, %v", step.name, behind, err)
		}
	}
}

// A split's decisions follow at the worker's next tick, without a wake or
// any new activity.
func TestPlacementFollowsSplitAtTheNextTick(t *testing.T) {
	f := newTimelineFixture(t)
	f.exec(`DELETE FROM feature_decision`)
	ctx, cancel := context.WithCancel(context.Background())
	placed, done := make(chan struct{}, 8), make(chan struct{})
	w := f.placer(func() { placed <- struct{}{} })
	w.Tick = 10 * time.Millisecond
	go func() { w.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	wait := func(what string) {
		t.Helper()
		select {
		case <-placed:
		case <-time.After(10 * time.Second):
			t.Fatalf("no placing after %s", what)
		}
	}
	wait("the start")
	expected := map[string]int64{"F1": int64(f.membership("F1"))}
	partition := consolidate.Partition{Parts: []consolidate.Part{{Title: "Button", Description: "Button.", PullRequests: []int{1}},
		{Title: "Export", Description: "Export.", PullRequests: []int{0}}}}
	if created, err := f.store.splitFeature(ctx, f.live(), repo, "F1", []consolidationPull{{Number: 1}, {Number: 2}}, partition, expected, AreaChange{}, t0); err != nil || created != 1 {
		t.Fatalf("split = %d, %v", created, err)
	}
	wait("the split")
	if part := f.featureOf(1); part == "F1" || f.shown("F1") != "" || f.shown(part) != "d-s1" {
		t.Fatalf("F1 = %q, the new part %s = %q", f.shown("F1"), part, f.shown(part))
	}
}

// A merged feature's decisions show under the survivor at once, and are
// stored there by the next placing.
func TestPlacementFollowsMerge(t *testing.T) {
	f := newTimelineFixture(t)
	expected := map[string]int64{"F1": int64(f.membership("F1")), "F2": int64(f.membership("F2"))}
	if done, err := f.store.mergeFeature(context.Background(), f.live(), repo, "F2", "F1", expected, AreaChange{}, f.clock.now); err != nil || !done {
		t.Fatalf("merge %v %v", done, err)
	}
	if got := f.shown("F2"); !strings.Contains(got, "d-s1*") {
		t.Fatalf("survivor = %q", got)
	}
	f.place()
	if p := f.placement("d-s1"); p.FeatureID != "F2" || !strings.Contains(f.shown("F2"), "d-s1") {
		t.Fatalf("placed %+v, survivor = %q", p, f.shown("F2"))
	}
}

// A capture places the session's decisions as it saves them.
func TestCapturePlacesDecisions(t *testing.T) {
	f := newFixture(t)
	// The turn edits the file its decision cites; other files are dropped.
	edit := strings.Replace(claudeTurn("s1", 1, "Use SQLite for the cache.", "Done."), `{"type":"text","text":"Done."}`,
		`{"type":"tool_use","id":"t1","name":"Write","input":{"file_path":"/work/demo/cache.go","content":"package cache"}}`, 1)
	write(t, f.path, edit)
	f.backend.document = `{"decisions":[{"title":"T","summary":"Cache in SQLite.","who":"human","category":"implementation","trigger":"request","rationale":"","rejected_alternative":"","superseded":false,"turns":[1],"decided_turn":1,"evidence":"","files":["cache.go"]}],"superseded_existing":[]}`
	version, err := f.store.LiveVersion(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.store.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO pull_request(repository,number,title,body,state,head_ref,head_sha,base_ref,base_sha,created_at,updated_at,paths_head_sha,paths_json,default_branch)
VALUES('o/r',1,'Cache','','open','b','h','main','base',0,0,'h','["cache.go"]','main')`)
	exec(`INSERT INTO pull_commit(repository,number,sha,committed_at) VALUES('o/r',1,'c1',0)`)
	exec(`INSERT INTO session_commit(agent,session_id,repository,sha,method,confidence) VALUES('claude-code','s1','o/r','c1','checkpoint',1)`)
	exec(`INSERT INTO feature(id,version_id,repository,title,description,changed_at,created_at,updated_at) VALUES('cache',?,'o/r','Cache','',0,0,0)`, version)
	exec(`INSERT INTO feature_pull(version_id,repository,number,feature_id,assigned_by,assigned_at) VALUES(?,'o/r',1,'cache','assigner',0)`, version)
	f.capture(t, Options{})
	rows, err := placements(context.Background(), f.store.db, version, "o/r")
	if err != nil || len(rows) != 1 {
		t.Fatalf("placements %+v, %v", rows, err)
	}
	for _, p := range rows {
		if p.version != fallbackVersion || p.FeatureID != "cache" || p.Pull != 1 {
			t.Fatalf("captured decision placed %+v", p)
		}
	}
}
