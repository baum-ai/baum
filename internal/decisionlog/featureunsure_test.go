package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/repos"
)

// timelineOf serves the repositories' Timeline API as paul.
func (f *featureFixture) timelineOf(repositories ...string) func(method, path, body string, want int) []byte {
	f.t.Helper()
	var list []repos.Repository
	for _, r := range repositories {
		list = append(list, repos.Repository{Repository: r})
	}
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: list},
		Login: func(context.Context) string { return "paul" }}).Handler()
	return func(method, path, body string, want int) []byte {
		f.t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "/api/timeline"+path, strings.NewReader(body)))
		if w.Code != want {
			f.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
}

// unsure are the records the API lists under the Unsure filter.
func (f *featureFixture) unsure(repository, query string) []AreaChange {
	f.t.Helper()
	var answer struct{ Changes []AreaChange }
	if err := json.Unmarshal(f.timelineOf(repo, otherRepo)("GET", "/areas/changes?filter=unsure&repository="+repository+query, "", 200), &answer); err != nil || answer.Changes == nil {
		f.t.Fatalf("changes %+v (%v)", answer, err)
	}
	return answer.Changes
}

const otherRepo = "acme/other"

func recordIDs(list []AreaChange) []string {
	out := []string{}
	for _, c := range list {
		out = append(out, c.ID)
	}
	return out
}

func (f *featureFixture) listsUnsure(when string, want ...string) {
	f.t.Helper()
	if got := recordIDs(f.unsure(repo, "")); !slices.Equal(got, want) {
		f.t.Fatalf("%s: unsure lists %v, want %v", when, got, want)
	}
}

// onlyUnsure makes the records the only ones stored as unsure, whatever the
// rule would say of them.
func (f *featureFixture) onlyUnsure(records ...AreaChange) {
	f.t.Helper()
	f.exec(`UPDATE feature_area_change SET unsure=0`)
	for _, c := range records {
		f.exec(`UPDATE feature_area_change SET unsure=1 WHERE id=?`, c.ID)
	}
}

// An unsure placement is listed until a person responds, in any way, by the
// route All uses; All keeps it with the response.
func TestUnsureFilterUntilAnswered(t *testing.T) {
	for name, c := range map[string]struct {
		body func(sync string) string
		kind string
	}{
		"keep":               {func(string) string { return `{"action":"keep"}` }, ChangeKept},
		"undo":               {func(string) string { return `{"action":"undo"}` }, ChangeUndone},
		"move":               {func(sync string) string { return `{"action":"move","target":"` + sync + `"}` }, ChangeMoved},
		"move to a new one":  {func(string) string { return `{"action":"move","target":"new"}` }, ChangeMoved},
		"move to none":       {func(string) string { return `{"action":"move","target":"none"}` }, ChangeMoved},
		"move where it is":   {nil, ChangeMoved},
		"wrong, put in":      {func(sync string) string { return `{"action":"wrong","target":"` + sync + `"}` }, ChangeWrong},
		"wrong, placed anew": {func(string) string { return `{"action":"wrong","retry":true}` }, ChangeWrong},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeatureFixture(t)
			widgets, sync := f.threePulls()
			placed := f.entry(ChangePullPlaced, 3)
			f.onlyUnsure(placed)
			got := f.unsure(repo, "")
			if len(got) != 1 || got[0].ID != placed.ID || !got[0].Unsure || len(got[0].Responses) != 0 {
				t.Fatalf("before: %+v", got)
			}
			body := `{"action":"move","target":"` + widgets + `"}`
			if c.body != nil {
				body = c.body(sync)
			}
			f.timelineOf(repo)("POST", "/areas/changes/"+placed.ID+"/respond", body, 200)
			f.listsUnsure("after")
			if r := f.response(placed, c.kind); r.Unsure {
				t.Fatalf("the response is unsure: %+v", r)
			}
			if all := f.entry(ChangePullPlaced, 3); all.ID != placed.ID || !all.Unsure || len(all.Responses) != 1 {
				t.Fatalf("under All: %+v", all)
			}
			if name != "wrong, placed anew" {
				return
			}
			// The retry's placement is a record of its own.
			var inputs []string
			f.backend.assign = pickTitle(&inputs, "Widget sync")
			f.assign(FeatureOptions{})
			again := f.entry(ChangePullPlaced, 3)
			if again.ID == placed.ID {
				t.Fatal("the retry made no record")
			}
			f.onlyUnsure(placed, again)
			f.listsUnsure("after the retry", again.ID)
		})
	}
}

// Only an answer to the record itself counts as one, even where nothing is
// pinned, and a record not stored as unsure is never listed.
func TestUnsureFilterLeavesOutOthers(t *testing.T) {
	f := newFeatureFixture(t)
	f.threePulls()
	placed, started := f.entry(ChangePullPlaced, 3), f.entry(ChangeFeatureStarted, 1)
	write := func(c AreaChange, detail any) {
		t.Helper()
		if err := f.store.inTx(context.Background(), func(tx *sql.Tx) error {
			return addChange(context.Background(), tx, repo, c, detail, f.clock.now)
		}); err != nil {
			t.Fatal(err)
		}
	}
	f.onlyUnsure()
	write(AreaChange{Kind: ChangePullPlaced, Actor: ActorPerson, Login: "paul", Reason: "by a person"}, placed.Detail)
	write(AreaChange{Kind: ChangeFeatureMoved, Actor: ActorCode, Reason: "by the code"}, placed.Detail)
	f.listsUnsure("none unsure")
	f.exec(`DELETE FROM feature_area_change WHERE reason IN ('by a person', 'by the code')`)
	f.onlyUnsure(placed, started)
	f.listsUnsure("both", placed.ID, started.ID)
	write(AreaChange{Kind: ChangeKept, Actor: ActorPerson, Login: "paul", RespondsTo: started.ID}, map[string]any{})
	f.listsUnsure("one answered", placed.ID)
}

// An entry leaves the filter once the pull request is elsewhere, pinned by
// another answer or in a replaced version, and stays through a merge.
func TestUnsureFilterFollowsThePresent(t *testing.T) {
	setup := func(t *testing.T) (f *featureFixture, widgets, sync string, placed AreaChange) {
		f = newFeatureFixture(t)
		widgets, sync = f.threePulls()
		placed = f.entry(ChangePullPlaced, 3)
		f.onlyUnsure(placed)
		f.listsUnsure("at first", placed.ID)
		return f, widgets, sync, placed
	}
	t.Run("moved by the model", func(t *testing.T) {
		f, _, sync, placed := setup(t)
		var inputs []string
		f.backend.assign = pickTitle(&inputs, "Widget sync")
		f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h4", []string{"x", "y", "z"})
		f.assign(FeatureOptions{})
		moved := f.entry(ChangePullMoved, 3)
		if f.featureOf(3) != sync {
			t.Fatalf("pull request 3 in %s", f.featureOf(3))
		}
		f.onlyUnsure(placed)
		f.listsUnsure("moved")
		f.onlyUnsure(placed, moved)
		f.listsUnsure("moved, unsure again", moved.ID)
	})
	// moveTo has the model move pull request 3 for new files.
	moveTo := func(t *testing.T, f *featureFixture, title, head string, paths ...string) AreaChange {
		t.Helper()
		var inputs []string
		f.clock.now = f.clock.now.Add(time.Minute)
		f.backend.assign = pickTitle(&inputs, title)
		f.pull(3, "Export more widgets", t0.Add(3*time.Minute), head, paths)
		f.assign(FeatureOptions{})
		return f.entry(ChangePullMoved, 3)
	}
	t.Run("moved and back", func(t *testing.T) {
		f, widgets, _, placed := setup(t)
		moveTo(t, f, "Widget sync", "h4", "x", "y", "z")
		back := moveTo(t, f, "Widgets", "h5", "k", "l", "m")
		if f.featureOf(3) != widgets {
			t.Fatalf("pull request 3 in %s", f.featureOf(3))
		}
		f.onlyUnsure(placed)
		f.listsUnsure("back, sure")
		f.onlyUnsure(placed, back)
		f.listsUnsure("back, unsure too", back.ID)
	})
	t.Run("moved, then merged", func(t *testing.T) {
		f, widgets, sync, placed := setup(t)
		moved := moveTo(t, f, "Widget sync", "h4", "x", "y", "z")
		f.exec(`UPDATE feature SET merged_into=? WHERE id=?`, widgets, sync)
		f.exec(`UPDATE feature_pull SET feature_id=? WHERE feature_id=?`, widgets, sync)
		f.onlyUnsure(placed)
		f.listsUnsure("merged back, sure")
		f.onlyUnsure(placed, moved)
		f.listsUnsure("merged back, unsure too", moved.ID)
	})
	t.Run("moved by a person, and back", func(t *testing.T) {
		f, widgets, sync, placed := setup(t)
		f.exec(`UPDATE feature_area_change SET unsure=1 WHERE id=?`, f.entry(ChangeFeatureStarted, 1).ID)
		// At the time of the placement, after it by its id.
		f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json, responds_to) VALUES ('moved', ?, ?, 'moved', 'person', ?, 'another')`,
			repo, f.clock.now.UnixMilli(), `{"pull_request":3,"from":"`+widgets+`","to":"`+sync+`"}`)
		f.listsUnsure("a later record by a person", f.entry(ChangeFeatureStarted, 1).ID)
		f.exec(`UPDATE feature_area_change SET at=0 WHERE id='moved'`)
		if got := recordIDs(f.unsure(repo, "")); len(got) != 2 || got[0] != placed.ID {
			t.Fatalf("an earlier one: %v", got)
		}
	})
	t.Run("in no feature", func(t *testing.T) {
		f, _, _, _ := setup(t)
		f.exec(`DELETE FROM feature_pull WHERE number=3`)
		f.listsUnsure("unplaced")
	})
	t.Run("merged", func(t *testing.T) {
		f, widgets, sync, placed := setup(t)
		f.exec(`UPDATE feature SET merged_into=? WHERE id=?`, sync, widgets)
		f.exec(`UPDATE feature_pull SET feature_id=? WHERE feature_id=?`, sync, widgets)
		f.listsUnsure("merged", placed.ID)
		f.mustRespond(placed, Response{Action: ResponseKeep})
		f.listsUnsure("kept")
	})
	t.Run("pinned", func(t *testing.T) {
		f, _, _, placed := setup(t)
		f.exec(`INSERT INTO feature_pull_pin(version_id, repository, number, at) VALUES (?,?,2,0), (?,?,3,0), (?,?,3,0)`, f.live(), repo, f.live()+1, repo, f.live(), otherRepo)
		f.listsUnsure("others pinned", placed.ID)
		f.exec(`INSERT INTO feature_pull_pin(version_id, repository, number, at) VALUES (?,?,3,0)`, f.live(), repo)
		f.listsUnsure("pinned")
	})
	t.Run("rebuilt", func(t *testing.T) {
		f, widgets, _, placed := setup(t)
		old := f.live()
		f.exec(`INSERT INTO feature_version(id, repository, state, created_at) VALUES (?,?,'building',0)`, old+1, repo)
		f.feature(old+1, "rebuilt")
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,3,'rebuilt','adaptive',0)`, old+1, repo)
		f.listsUnsure("while it builds", placed.ID)
		f.exec(`UPDATE feature_version SET state='retired' WHERE id=?`, old)
		f.exec(`UPDATE feature_version SET state='current' WHERE id=?`, old+1)
		f.listsUnsure("rebuilt")
		f.exec(`UPDATE feature_version SET state='retired' WHERE id=?`, old+1)
		f.exec(`UPDATE feature_version SET state='current' WHERE id=?`, old)
		if f.featureOf(3) == "" || widgets == "" {
			t.Fatal("the placement is gone")
		}
		f.listsUnsure("made current again", placed.ID)
	})
}

// Pages hold only unsure placements of the repository, newest first by time
// then id, each once, also past a record answered since its page was read.
func TestUnsureFilterPagesWithinTheRepository(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(time.Hour)
	place := func(repository, feature string, number int, at time.Time, unsure bool) {
		t.Helper()
		version, err := f.store.LiveVersion(context.Background(), repository)
		if err != nil {
			t.Fatal(err)
		}
		f.exec(`INSERT OR IGNORE INTO feature(id, version_id, repository, title, changed_at, created_at, updated_at) VALUES (?,?,?,'F',0,0,0)`, feature, version, repository)
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,?,?,'assigner',0)`, version, repository, number, feature)
		if err := f.store.inTx(context.Background(), func(tx *sql.Tx) error {
			return addChange(context.Background(), tx, repository, AreaChange{Kind: ChangePullPlaced, Actor: ActorModel, Unsure: unsure},
				map[string]any{"pull_request": number, "to": feature}, at)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Records 1 and 2, and 3 and 4, share a time, which pages of 2 split; a
	// sure one stands between.
	for n := 1; n <= 5; n++ {
		at := t0.Add(time.Duration((n+1)/2) * time.Minute)
		place(repo, "F1", n, at, true)
		place(repo, "F1", 100+n, at, false)
		place(otherRepo, "F2", n, at, n%2 == 0)
	}
	numbers := func(list []AreaChange) []int {
		out := []int{}
		for _, c := range list {
			var d struct {
				Pull int `json:"pull_request"`
			}
			_ = json.Unmarshal(c.Detail, &d)
			out = append(out, d.Pull)
		}
		return out
	}
	if got := numbers(f.unsure(repo, "")); !slices.Equal(got, []int{5, 4, 3, 2, 1}) {
		t.Fatalf("all pages: %v", got)
	}
	if got := numbers(f.unsure(otherRepo, "")); !slices.Equal(got, []int{4, 2}) {
		t.Fatalf("the other repository: %v", got)
	}
	first := f.unsure(repo, "&limit=2")
	f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, responds_to) VALUES ('answer', ?, 0, 'kept', 'person', ?)`, repo, first[1].ID)
	second := f.unsure(repo, "&limit=2&before="+first[1].ID)
	third := f.unsure(repo, "&limit=2&before="+second[1].ID)
	if got := [][]int{numbers(first), numbers(second), numbers(third)}; !slices.EqualFunc(got, [][]int{{5, 4}, {3, 2}, {1}}, slices.Equal) {
		t.Fatalf("pages: %v", got)
	}
	// An answer in the other repository's log is that repository's.
	if got := numbers(f.unsure(otherRepo, "")); !slices.Equal(got, []int{4, 2}) {
		t.Fatalf("the other repository after an answer: %v", got)
	}
	f.timelineOf(otherRepo)("GET", "/areas/changes?filter=unsure&repository="+repo, "", 400)
	f.timelineOf(repo)("GET", "/areas/changes?filter=unsur&repository="+repo, "", 400)
}

// plan is the query's plan, a line for each step.
func (f *featureFixture) plan(query string, args ...any) string {
	f.t.Helper()
	steps, err := collect(func(rows *sql.Rows) (string, error) {
		var id, parent, unused int
		var detail string
		return detail, rows.Scan(&id, &parent, &unused, &detail)
	})(f.store.db.Query(`EXPLAIN QUERY PLAN `+query, args...))
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Join(steps, "\n")
}

// The Unsure filter reads the index of unsure records in its order, and each
// one's answer and placement by their keys. The store has no statistics.
func TestUnsureFilterUsesItsIndex(t *testing.T) {
	f := newFeatureFixture(t)
	query, args := areaChangesQuery(repo, "c9", ChangeFilterUnsure, 100, f.clock.now)
	got := f.plan(query, args...)
	if !strings.Contains(got, "SEARCH c USING INDEX feature_area_change_unsure (repository=?)") ||
		!strings.Contains(got, "SEARCH l USING COVERING INDEX feature_area_change_pull (repository=? AND <expr>=? AND at>?)") || strings.Contains(got, "SCAN") || strings.Contains(got, "TEMP B-TREE") {
		t.Fatalf("plan:\n%s", got)
	}
}

// On a nested map, with decisions stored where they are shown, a placement
// is judged by its files alone, and stays listed while areas move and
// decisions are placed; an answer takes its decisions along.
func TestUnsureWithNestedAreasAndStoredDecisions(t *testing.T) {
	ctx := context.Background()
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["a","b","c"]' WHERE number=3`)
	area := func(name, path, parent string) string {
		t.Helper()
		a, err := f.store.CreateArea(ctx, repo, "paul", name, "", []string{path}, parent, "")
		if err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	app := area("App", "a", "")
	// The other feature's code sits in an area inside the one holding these
	// files.
	inner := area("Inner", "q", app)
	var inputs []string
	f.pull(4, "Export again", t0.Add(4*time.Minute), "h4", []string{"a", "b", "c"})
	f.backend.assign = pickTitle(&inputs, "Widget sync")
	f.link(4, "a")
	f.assign(FeatureOptions{})
	placed := f.entry(ChangePullPlaced, 4)
	checks := f.judged(kindPull, "4")
	if !placed.Unsure || f.featureOf(4) != sync || checks.Favoured == nil || checks.Favoured.ID != widgets {
		t.Fatalf("placed %+v, judged %+v", placed, checks)
	}
	f.listsUnsure("at first", placed.ID)
	f.place()
	if got := f.placement("d-s1").FeatureID; got != sync {
		t.Fatalf("the decision is in %q", got)
	}
	if code, body := nestRoutes(f)("PATCH", "/api/timeline/areas/"+inner, `{"parent_id":""}`); code != 200 {
		t.Fatalf("unnest %d %s", code, body)
	}
	f.footprints()
	if _, err := f.store.RefreshAreaMembers(ctx, repo); err != nil {
		t.Fatal(err)
	}
	f.listsUnsure("areas moved, decisions placed", placed.ID)
	f.timelineOf(repo)("POST", "/areas/changes/"+placed.ID+"/respond", `{"action":"wrong","target":"`+widgets+`"}`, 200)
	f.listsUnsure("answered")
	if got := f.placement("d-s1").FeatureID; got != widgets {
		t.Fatalf("after the answer the decision is in %q", got)
	}
}

// A record whose detail is no JSON keeps neither the store from opening, its
// index made again, nor the filter from listing the others, and names no
// pull request, unsure or not.
func TestUnsureFilterPastMalformedDetail(t *testing.T) {
	f := newFeatureFixture(t)
	f.threePulls()
	placed := f.entry(ChangePullPlaced, 3)
	f.onlyUnsure(placed)
	for _, query := range []string{
		`DROP INDEX feature_area_change_pull`,
		`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json, unsure) VALUES ('broken', '` + repo + `', 9e15, 'pull_placed', 'model', '{"pull_request":3', 1)`,
		`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('empty', '` + repo + `', 9e15, 'pull_placed', 'model', '')`,
	} {
		f.exec(query)
	}
	var path string
	if err := f.store.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if n := f.count(`SELECT count(*) FROM sqlite_master WHERE name='feature_area_change_pull'`); n != 1 {
		t.Fatal("the index was not made again")
	}
	f.listsUnsure("past the malformed", placed.ID)
}
