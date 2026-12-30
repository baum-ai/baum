package decisionlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/internal/repos"
)

// nestedSetup is a fixture with a three-level map made by hand: App holds
// Reviews, which holds Panel; App also holds Inbox; Tools is top-level.
// Features, each one pull request: panel1 and panel2 under Panel, review
// under Reviews, app under App, inbox under Inbox, mixed with two files
// under Inbox and one under Panel, tool1 and tool2 under Tools, lib under
// no area. It returns the areas' ids by name.
func nestedSetup(t *testing.T) (*featureFixture, map[string]string) {
	t.Helper()
	return nestedFixture(t, map[string][][]string{
		"panel1": {{"app/reviews/panel/a.go"}}, "panel2": {{"app/reviews/panel/b.go"}}, "review": {{"app/reviews/r.go"}},
		"app": {{"app/main.go"}}, "inbox": {{"app/inbox/i.go"}}, "mixed": {{"app/inbox/j.go", "app/inbox/k.go", "app/reviews/panel/c.go"}},
		"tool1": {{"tools/t.go"}}, "tool2": {{"tools/u.go"}}, "lib": {{"lib/x.go"}},
	}, []nestedArea{
		{"App", "app", ""}, {"Reviews", "app/reviews", "App"}, {"Panel", "app/reviews/panel", "Reviews"},
		{"Inbox", "app/inbox", "App"}, {"Tools", "tools", ""},
	})
}

// nestedArea is an area a fixture makes: its name, one path and its
// parent's name.
type nestedArea struct{ name, path, parent string }

// nestedFixture has the features, each with one pull request per list of
// files, and the areas made in order, each in its parent, with
// the features' areas derived. It returns the areas' ids by name.
func nestedFixture(t *testing.T, features map[string][][]string, list []nestedArea) (*featureFixture, map[string]string) {
	t.Helper()
	f := newFeatureFixture(t)
	version := f.live()
	n := 0
	for _, id := range slices.Sorted(maps.Keys(features)) {
		var numbers []int
		for range features[id] {
			n++
			numbers = append(numbers, n)
			f.pull(n, "Pull "+id, t0, fmt.Sprint("h", n), nil)
		}
		f.feature(version, id, numbers...)
		for i, files := range features[id] {
			paths, _ := json.Marshal(files)
			f.exec(`UPDATE feature_pull SET assigned_paths_json=? WHERE number=?`, string(paths), numbers[i])
		}
	}
	f.footprints()
	ctx := context.Background()
	ids := map[string]string{}
	for _, a := range list {
		created, err := f.store.CreateArea(ctx, repo, "paul", a.name, "", []string{a.path}, ids[a.parent], "")
		if err != nil {
			t.Fatal(err)
		}
		ids[a.name] = created.ID
	}
	if _, err := f.store.RefreshAreaMembers(ctx, repo); err != nil {
		t.Fatal(err)
	}
	return f, ids
}

// groupsOf reads GET /areas/features with the query, each group as
// "name<parent:depth:count/total:listed", areas named by names ("" is
// "none").
func groupsOf(t *testing.T, f *featureFixture, names map[string]string, query string) []string {
	t.Helper()
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}}}).Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/timeline/areas/features?repository="+repo+query, nil))
	var tree struct{ Groups []AreaGroup }
	if err := json.Unmarshal(w.Body.Bytes(), &tree); err != nil {
		t.Fatal(err, w.Body)
	}
	var out []string
	for _, g := range tree.Groups {
		if names[g.ParentID] == "" {
			t.Fatalf("parent %q", g.ParentID)
		}
		out = append(out, fmt.Sprintf("%s<%s:%d:%d/%d:%d", names[g.AreaID], names[g.ParentID], g.Depth, g.Count, g.Total, len(g.Features)))
	}
	return out
}

// namesOf are the areas' names by id, "none" for "".
func namesOf(ids map[string]string) map[string]string {
	names := map[string]string{"": "none"}
	for name, id := range ids {
		names[id] = name
	}
	return names
}

// Features keep their homes under nesting; the rows hold rolled shares,
// and a secondary area is the deepest one, never the home's ancestor.
func TestNestedMembership(t *testing.T) {
	f, ids := nestedSetup(t)
	for feature, want := range map[string]string{"panel1": "Panel", "review": "Reviews", "app": "App", "mixed": "Inbox", "tool1": "Tools", "lib": ""} {
		if got := f.primary(feature); got != ids[want] {
			t.Errorf("%s homed in %q, want %s", feature, got, want)
		}
	}
	version := f.live()
	rows, err := areaMembers(context.Background(), f.store.db, version, repo)
	if err != nil {
		t.Fatal(err)
	}
	mixed := rows["mixed"]
	var got []string
	for _, r := range mixed {
		got = append(got, fmt.Sprintf("%s:%t", r.area, r.primary))
	}
	want := []string{ids["Inbox"] + ":true", ids["Panel"] + ":false"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("mixed rows %v, want %v (Inbox %s, Panel %s)", got, want, ids["Inbox"], ids["Panel"])
	}
	// panel1's home row holds its whole footprint; App's rows would too,
	// but an ancestor is not a secondary area.
	if p := rows["panel1"]; len(p) != 1 || p[0].share != 1 {
		t.Fatalf("panel1 rows %+v", p)
	}
	// An edit keeps where the area sits.
	if err := f.store.UpdateArea(context.Background(), ids["Panel"], "paul", AreaUpdate{Name: ptr("Review panel")}); err != nil {
		t.Fatal(err)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	if i := slices.IndexFunc(list, func(a FeatureArea) bool { return a.ID == ids["Panel"] }); i < 0 || list[i].ParentID != ids["Reviews"] || list[i].Name != "Review panel" {
		t.Fatalf("renamed %+v", list)
	}
}

func ptr[T any](v T) *T { return &v }

// GET /areas lists the areas in pre-order with their depth, the features
// homed at or below each (count) and their own (features), each feature
// listed once.
func TestNestedAreasView(t *testing.T) {
	f, ids := nestedSetup(t)
	view, err := f.store.AreasView(context.Background(), repo, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	seen := map[string]int{}
	for _, a := range view.Areas {
		got = append(got, fmt.Sprintf("%s:%d:%d:%d", a.Name, a.Depth, a.TreeCount, len(a.Features)))
		for _, feature := range a.Features {
			seen[feature.ID]++
		}
	}
	// Siblings by name, as a flat map lists them.
	want := []string{"App:0:6:1", "Inbox:1:2:2", "Reviews:1:3:1", "Panel:2:2:2", "Tools:0:2:2"}
	if !slices.Equal(got, want) {
		t.Fatalf("areas %v, want %v", got, want)
	}
	for feature, n := range seen {
		if n != 1 {
			t.Fatalf("%s listed %d times", feature, n)
		}
	}
	if len(seen) != 8 || len(view.Unmapped.Features) != 1 {
		t.Fatalf("listed %v, unmapped %+v", seen, view.Unmapped)
	}
	app := view.Areas[0]
	if app.ParentID != "" || view.Areas[3].ParentID != ids["Reviews"] || app.TreeWeight <= app.Weight ||
		app.TreeWeight != app.Weight+view.Areas[1].TreeWeight+view.Areas[2].TreeWeight {
		t.Fatalf("weights %+v", view.Areas)
	}
}

// GET /areas/features groups in pre-order, siblings by the features at or
// below them; total counts the filtered features at or below a group,
// count and features its own, paged per group.
func TestNestedAreaGroups(t *testing.T) {
	f, ids := nestedSetup(t)
	names := namesOf(ids)
	groups := func(query string) []string { t.Helper(); return groupsOf(t, f, names, query) }
	// Reviews (3 at or below) before Inbox (2).
	want := []string{"App<none:0:1/6:1", "Reviews<App:1:1/3:1", "Panel<Reviews:2:2/2:1", "Inbox<App:1:2/2:1", "Tools<none:0:2/2:1", "none<none:0:1/1:1"}
	if got := groups("&per=1"); !slices.Equal(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
	// Opened, Panel lists all its own; a search counts what it keeps, the
	// order holding.
	if got := groups("&per=1&open=" + ids["Panel"]); got[2] != "Panel<Reviews:2:2/2:2" || got[3] != "Inbox<App:1:2/2:1" {
		t.Fatalf("opened %v", got)
	}
	want = []string{"App<none:0:0/1:0", "Reviews<App:1:0/1:0", "Panel<Reviews:2:1/1:1", "Inbox<App:1:0/0:0", "Tools<none:0:0/0:0", "none<none:0:0/0:0"}
	if got := groups("&q=panel1"); !slices.Equal(got, want) {
		t.Fatalf("searched %v, want %v", strings.Join(got, " "), want)
	}
}

// Each time a group is named in open lists AreaGroupMax more of it, so a
// group of more than AreaGroupMax is read to its end.
func TestOpenedGroupPages(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	for n := 1; n <= AreaGroupMax+1; n++ {
		f.pull(n, fmt.Sprint("Pull ", n), t0, fmt.Sprint("h", n), nil)
		f.feature(version, fmt.Sprint("f", n), n)
	}
	names := map[string]string{"": "none"}
	none := "&open=none:" + repo
	for query, want := range map[string]string{
		"&per=1": "none<none:0:501/501:1", "&per=1" + none: "none<none:0:501/501:500", "&per=1" + none + none: "none<none:0:501/501:501",
	} {
		if got := groupsOf(t, f, names, query); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %v, want %s", query, got, want)
		}
	}
}

// A store from before nesting, before the change log, or before both gets
// the columns it lacks once, whichever build made it, keeping its rows; its
// areas read as top-level ones.
func TestOpenAddsAreaColumns(t *testing.T) {
	sources := []string{"ALTER TABLE feature_area DROP COLUMN sources_json", "ALTER TABLE feature_area_state DROP COLUMN sources_seen_json"}
	nesting := []string{"ALTER TABLE feature_area DROP COLUMN parent_id", "ALTER TABLE feature_area DROP COLUMN boundaries",
		"ALTER TABLE feature_area DROP COLUMN examples_json", "ALTER TABLE feature_area_state DROP COLUMN seeded_version"}
	changeLog := []string{"DROP INDEX feature_area_change_responds_to", "ALTER TABLE feature_area_change DROP COLUMN responds_to",
		"DROP INDEX feature_area_change_unsure", "ALTER TABLE feature_area_change DROP COLUMN unsure",
		"ALTER TABLE feature DROP COLUMN pinned_json", "ALTER TABLE feature DROP COLUMN area_override", "DROP INDEX feature_carried_from", "ALTER TABLE feature DROP COLUMN carried_from", "ALTER TABLE feature DROP COLUMN waiting_json", "ALTER TABLE feature DROP COLUMN carried_into", "DROP TABLE feature_pull_pin", "DROP TABLE feature_rejection"}
	for name, missing := range map[string][]string{"before sources": sources, "before paths pinned by Undo": {"ALTER TABLE feature_area DROP COLUMN paths_pinned_by"}, "before unsure placements": {"DROP INDEX feature_area_change_unsure", "ALTER TABLE feature_area_change DROP COLUMN unsure"}, "before carry-over": {"DROP INDEX feature_carried_from", "ALTER TABLE feature DROP COLUMN carried_from", "ALTER TABLE feature DROP COLUMN waiting_json", "ALTER TABLE feature DROP COLUMN carried_into"}, "before kept pull requests followed": {"ALTER TABLE feature DROP COLUMN carried_into"}, "before set areas": {"ALTER TABLE feature DROP COLUMN area_override"}, "before nesting": slices.Concat(nesting, sources), "before the change log": changeLog, "before both": slices.Concat(nesting, sources, changeLog)} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "decisions", "decisions.sqlite")
			s, err := Open(path, OpenOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, query := range append(slices.Clone(missing),
				`INSERT INTO feature_version(id, repository, state, created_at) VALUES (1, '`+repo+`', 'current', 0)`,
				`INSERT INTO feature(id, version_id, repository, title, changed_at, created_at, updated_at) VALUES ('old', 1, '`+repo+`', 'Old one', 0, 0, 0)`,
				`INSERT INTO feature_area(id, repository, name, created_at, updated_at) VALUES ('area_old', '`+repo+`', 'Old', 0, 0)`,
				`INSERT INTO feature_area_change(id, repository, at, kind, actor, area_id) VALUES ('change_old', '`+repo+`', 0, 'create', 'model', 'area_old')`) {
				if _, err := s.db.Exec(query); err != nil {
					t.Fatal(query, err)
				}
			}
			// The second open finds nothing to add.
			for range 2 {
				_ = s.Close()
				if s, err = Open(path, OpenOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _ = s.Close() })
			list, err := s.FeatureAreas(context.Background(), repo)
			if err != nil || len(list) != 1 || list[0].ParentID != "" || list[0].Boundaries != "" || len(list[0].Examples) != 0 || len(list[0].Sources) != 0 {
				t.Fatalf("areas %+v, %v", list, err)
			}
			var found int
			if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM pragma_table_info('feature_area') WHERE name IN ('parent_id', 'boundaries', 'examples_json', 'sources_json', 'paths_pinned_by'))
+ (SELECT count(*) FROM pragma_table_info('feature_area_state') WHERE name IN ('seeded_version', 'sources_seen_json'))
+ (SELECT count(*) FROM pragma_table_info('feature_area_change') WHERE name IN ('responds_to', 'unsure'))
+ (SELECT count(*) FROM pragma_table_info('feature') WHERE name IN ('pinned_json', 'area_override', 'carried_from', 'waiting_json', 'carried_into'))
+ (SELECT count(*) FROM sqlite_master WHERE name IN ('feature_area_change_responds_to', 'feature_area_change_unsure', 'feature_carried_from', 'feature_pull_pin', 'feature_rejection'))`).Scan(&found); err != nil || found != 19 {
				t.Fatalf("%d of 19 columns, tables and indexes, %v", found, err)
			}
			// The old feature has no area set, and takes one.
			if h, err := s.featureHome(context.Background(), "old"); err != nil || h.SetByPerson {
				t.Fatalf("home %+v, %v", h, err)
			}
			if set, err := s.SetFeatureArea(context.Background(), "old", "paul", "area_old"); err != nil || !set {
				t.Fatalf("set %v, %v", set, err)
			}
			if h, err := s.featureHome(context.Background(), "old"); err != nil || h != (featureHome{AreaID: "area_old", SetByPerson: true}) {
				t.Fatalf("home %+v, %v", h, err)
			}
			// A rebuild carries it over.
			if _, err := s.db.Exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (1, ?, 1, 'old', 'assigner', 0)`, repo); err != nil {
				t.Fatal(err)
			}
			for _, query := range []string{`INSERT INTO feature_version(id, repository, state, created_at) VALUES (2, '` + repo + `', 'building', 0)`,
				`INSERT INTO feature(id, version_id, repository, changed_at, created_at, updated_at) VALUES ('new', 2, '` + repo + `', 0, 0, 0)`,
				`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (2, '` + repo + `', 1, 'new', 'assigner', 0)`} {
				if _, err := s.db.Exec(query); err != nil {
					t.Fatal(query, err)
				}
			}
			if err := s.switchVersion(context.Background(), repo, 2, time.Now()); err != nil {
				t.Fatal(err)
			}
			if r, err := s.ResolveFeature(context.Background(), "old"); err != nil || r.ID != "new" || r.Archived {
				t.Fatalf("the old link shows %+v, %v", r, err)
			}
			// The old record takes a response.
			if _, err := s.Respond(context.Background(), "change_old", "paul", Response{Action: ResponseUndo}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// An area under a retired or merged one, or in a loop of parents, is
// top-level; a loop is broken at the same area each time.
func TestAreaNesting(t *testing.T) {
	active := func(id, parent string) FeatureArea { return FeatureArea{ID: id, ParentID: parent, State: AreaActive} }
	list := []FeatureArea{
		active("a", "retired"), active("b", "merged"), active("c", "c"), active("d", "e"), active("e", "d"), active("f", "e"),
		{ID: "retired", State: AreaRetired}, {ID: "merged", State: AreaRetired, MergedInto: "f"},
	}
	want := areas.Nesting{"a": "", "b": "", "c": "", "d": "", "e": "d", "f": "e"}
	for range 20 {
		rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		if got := areaNesting(list); !maps.Equal(got, want) {
			t.Fatalf("nesting %v, want %v", got, want)
		}
	}
}

// Under a retired parent, as a store may hold one (a retirement through
// the edits moves the children up), an area reads as top-level in both
// reads.
func TestNestedRetiredParent(t *testing.T) {
	f, ids := nestedSetup(t)
	f.exec(`UPDATE feature_area SET state=? WHERE id=?`, AreaRetired, ids["Reviews"])
	if _, err := f.store.RefreshAreaMembers(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	view, err := f.store.AreasView(context.Background(), repo, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range view.Areas {
		got = append(got, fmt.Sprintf("%s<%q:%d", a.Name, a.ParentID, a.Depth))
	}
	if want := []string{`App<"":0`, `Inbox<"` + ids["App"] + `":1`, `Panel<"":0`, `Tools<"":0`}; !slices.Equal(got, want) {
		t.Fatalf("areas %v, want %v", got, want)
	}
	// review falls to App; Panel, heavier, goes before Tools.
	want := []string{"App<none:0:2/4:1", "Inbox<App:1:2/2:1", "Panel<none:0:2/2:1", "Tools<none:0:2/2:1", "none<none:0:1/1:1"}
	if got := groupsOf(t, f, namesOf(ids), "&per=1"); !slices.Equal(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
}

// Siblings with as many features at or below them go heaviest first, then
// by name.
func TestNestedSiblingTies(t *testing.T) {
	f, ids := nestedFixture(t, map[string][][]string{
		"fa": {{"a/1.go"}}, "fb": {{"b/1.go"}}, "fc": {{"c/1.go"}, {"c/2.go"}}, "fd": {{"d/1.go"}}, "fe": {{"e/1.go"}, {"e/2.go"}},
	}, []nestedArea{{"Delta", "d", ""}, {"Beta", "b", ""}, {"Top", "e", ""}, {"Alpha", "a", "Top"}, {"Gamma", "c", "Top"}})
	want := []string{"Top<none:0:1/3:1", "Gamma<Top:1:1/1:1", "Alpha<Top:1:1/1:1", "Beta<none:0:1/1:1", "Delta<none:0:1/1:1", "none<none:0:0/0:0"}
	if got := groupsOf(t, f, namesOf(ids), "&per=1"); !slices.Equal(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
}

// A feature with most of its own weight in a parent's paths is homed
// there; a child holding more than 20% of it is its secondary area.
func TestNestedChildSecondary(t *testing.T) {
	f, ids := nestedFixture(t, map[string][][]string{"wide": {{"app/1.go", "app/2.go", "app/reviews/r.go"}}},
		[]nestedArea{{"App", "app", ""}, {"Reviews", "app/reviews", "App"}})
	rows, err := areaMembers(context.Background(), f.store.db, f.live(), repo)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows["wide"] {
		got = append(got, fmt.Sprintf("%s:%t:%.3f", r.area, r.primary, r.share))
	}
	want := []string{ids["App"] + ":true:1.000", ids["Reviews"] + ":false:0.333"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("rows %v, want %v", got, want)
	}
	view, err := f.store.AreasView(context.Background(), repo, nil, nil)
	if err != nil || len(view.Areas) != 2 || len(view.Areas[0].Features) != 1 || len(view.Areas[1].Secondary) != 1 || view.Areas[1].TreeCount != 0 || view.Areas[0].TreeCount != 1 {
		t.Fatalf("view %+v %v", view.Areas, err)
	}
}

// nestRoutes serves the timeline's routes as paul, answering the status
// and body of a request.
func nestRoutes(f *featureFixture) func(method, target, body string) (int, string) {
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Login: func(context.Context) string { return "paul" }}).Handler()
	return func(method, target, body string) (int, string) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
}

// areaByID is the stored area.
func (f *featureFixture) areaByID(id string) FeatureArea {
	f.t.Helper()
	list, err := f.store.FeatureAreas(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, a := range list {
		if a.ID == id {
			return a
		}
	}
	f.t.Fatalf("no area %s", id)
	return FeatureArea{}
}

// homes are every placed feature's primary area.
func (f *featureFixture) homes() map[string]string {
	f.t.Helper()
	rows, err := areaMembers(context.Background(), f.store.db, f.live(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	for feature := range rows {
		out[feature], _ = primaryOf(rows[feature])
	}
	return out
}

// parents are the active areas' parents by name, as the nesting reads
// them.
func parents(f *featureFixture, names map[string]string) map[string]string {
	f.t.Helper()
	list, err := f.store.FeatureAreas(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	for id, parent := range areaNesting(list) {
		out[names[id]] = names[parent]
	}
	return out
}

// lastOf is the newest change record of the kind.
func lastOf(f *featureFixture, kind string) AreaChange {
	f.t.Helper()
	for _, c := range f.changes() {
		if c.Kind == kind {
			return c
		}
	}
	f.t.Fatalf("no %s record", kind)
	return AreaChange{}
}

// detailOf is a change record's detail.
func detailOf(t *testing.T, c AreaChange) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(c.Detail, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Moving an area under another, or to the top level, is one record that
// pins where it sits; every feature keeps its home. The same parent again
// is no change.
func TestNestAndUnnest(t *testing.T) {
	f, ids := nestedSetup(t)
	do := nestRoutes(f)
	homes, before := f.homes(), len(f.changes())
	if code, body := do("PATCH", "/api/timeline/areas/"+ids["Tools"], `{"parent_id":"`+ids["Inbox"]+`"}`); code != 200 {
		t.Fatalf("nest %d %s", code, body)
	}
	changes := f.changes()
	if len(changes) != before+1 || changes[0].Kind != ChangeNest || changes[0].Reason != "Moved Tools under Inbox" || changes[0].Login != "paul" {
		t.Fatalf("records %+v", changes[:len(changes)-before])
	}
	if d := detailOf(t, changes[0]); d["from"] != "" || d["to"] != ids["Inbox"] || d["to_name"] != "Inbox" || d["from_name"] != "" {
		t.Fatalf("detail %v", d)
	}
	if tools := f.areaByID(ids["Tools"]); tools.ParentID != ids["Inbox"] || !tools.pinned(PinParent) {
		t.Fatalf("tools %+v", tools)
	}
	if got := f.homes(); !maps.Equal(got, homes) {
		t.Fatalf("homes %v, were %v", got, homes)
	}
	if code, body := do("PATCH", "/api/timeline/areas/"+ids["Tools"], `{"parent_id":"`+ids["Inbox"]+`"}`); code != 200 || len(f.changes()) != before+1 {
		t.Fatalf("the same parent again: %d %s, %d records", code, body, len(f.changes())-before)
	}
	// No parent_id, or null, leaves where it sits.
	if code, body := do("PATCH", "/api/timeline/areas/"+ids["Tools"], `{"parent_id":null,"description":"Tooling."}`); code != 200 ||
		f.areaByID(ids["Tools"]).ParentID != ids["Inbox"] || len(f.changes()) != before+2 || f.changes()[0].Kind != ChangeDescribe {
		t.Fatalf("null parent: %d %s", code, body)
	}
	before++
	if code, body := do("PATCH", "/api/timeline/areas/"+ids["Panel"], `{"parent_id":""}`); code != 200 {
		t.Fatalf("un-nest %d %s", code, body)
	}
	changes = f.changes()
	if len(changes) != before+2 || changes[0].Reason != "Moved Panel to the top level" || detailOf(t, changes[0])["from_name"] != "Reviews" {
		t.Fatalf("records %+v", changes[0])
	}
	if p := parents(f, namesOf(ids)); p["Panel"] != "none" || p["Tools"] != "Inbox" || !maps.Equal(f.homes(), homes) {
		t.Fatalf("parents %v", p)
	}
}

// An area is never moved into itself, one inside it or one not active;
// why reads as a sentence and nothing is written.
func TestNestRefusals(t *testing.T) {
	f, ids := nestedSetup(t)
	do := nestRoutes(f)
	if err := f.store.RetireArea(context.Background(), ids["Tools"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	before := len(f.changes())
	for _, c := range []struct{ area, parent, message string }{
		{"App", ids["Panel"], "Panel is inside App"},
		{"Reviews", ids["Panel"], "Panel is inside Reviews"},
		{"App", ids["App"], "App cannot sit inside itself"},
		{"Inbox", ids["Tools"], "The area to put Inbox in is not an active area"},
		{"Inbox", "area_none", "The area to put Inbox in is not an active area"},
	} {
		code, body := do("PATCH", "/api/timeline/areas/"+ids[c.area], `{"parent_id":"`+c.parent+`"}`)
		if code != 400 || !strings.Contains(body, c.message) {
			t.Errorf("%s into %s: %d %s", c.area, c.parent, code, body)
		}
	}
	if code, body := do("POST", "/api/timeline/areas?repository="+repo, `{"name":"New","paths":["new"],"parent_id":"`+ids["Tools"]+`"}`); code != 400 {
		t.Errorf("create in a retired area: %d %s", code, body)
	}
	if len(f.changes()) != before {
		t.Fatalf("refusals wrote %d records", len(f.changes())-before)
	}
}

// Merged into its ancestor, an area's children move to the ancestor;
// merged into one inside it, that one takes its place first, then its
// children.
func TestMergeNested(t *testing.T) {
	f, ids := nestedSetup(t)
	names := namesOf(ids)
	if err := f.store.MergeArea(context.Background(), ids["Reviews"], ids["App"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); !maps.Equal(p, map[string]string{"App": "none", "Panel": "App", "Inbox": "App", "Tools": "none"}) {
		t.Fatalf("into an ancestor %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeMerge)); fmt.Sprint(d["children"]) != fmt.Sprint([]any{ids["Panel"]}) {
		t.Fatalf("detail %v", d)
	}

	// Into its grandchild: Panel takes App's place, unpinned, and App's
	// children.
	f, ids = nestedSetup(t)
	names = namesOf(ids)
	homes := f.homes()
	f.exec(`UPDATE feature_area SET pinned_json='[]' WHERE id=?`, ids["Panel"])
	if err := f.store.MergeArea(context.Background(), ids["App"], ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); !maps.Equal(p, map[string]string{"Panel": "none", "Reviews": "Panel", "Inbox": "Panel", "Tools": "none"}) {
		t.Fatalf("into a descendant %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeMerge)); d["parent_from"] != ids["Reviews"] ||
		fmt.Sprint(d["children"]) != fmt.Sprint(slices.Sorted(slices.Values([]string{ids["Inbox"], ids["Reviews"]}))) {
		t.Fatalf("detail %v", d)
	}
	if panel := f.areaByID(ids["Panel"]); panel.pinned(PinParent) {
		t.Fatalf("a survivor moved up is pinned %+v", panel)
	}
	// App's own feature follows its paths to Panel.
	if got := f.homes(); got["app"] != ids["Panel"] || got["inbox"] != homes["inbox"] || got["review"] != homes["review"] {
		t.Fatalf("homes %v", got)
	}

	// Into its child: Panel takes Reviews' place under App.
	f, ids = nestedSetup(t)
	if err := f.store.MergeArea(context.Background(), ids["Reviews"], ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, namesOf(ids)); p["Panel"] != "App" {
		t.Fatalf("into a child %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeMerge)); d["parent_from"] != ids["Reviews"] || fmt.Sprint(d["children"]) != "[]" {
		t.Fatalf("detail %v", d)
	}
}

// Retired and restored again and again, an area takes its children back
// each time; restored after a merge took it, it takes none back, though an
// older retirement listed them.
func TestRestoreReadsTheLastRetirement(t *testing.T) {
	f, ids := nestedSetup(t)
	names := namesOf(ids)
	do := nestRoutes(f)
	ctx := context.Background()
	for range 2 {
		if err := errors.Join(f.store.RetireArea(ctx, ids["App"], "paul", ""), f.store.RestoreArea(ctx, ids["App"], "paul", "")); err != nil {
			t.Fatal(err)
		}
		if p := parents(f, names); p["Reviews"] != "App" || p["Inbox"] != "App" {
			t.Fatalf("restored %v", p)
		}
	}
	if err := f.store.MergeArea(ctx, ids["App"], ids["Tools"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	// Back where the old retirement put it.
	if code, body := do("PATCH", "/api/timeline/areas/"+ids["Reviews"], `{"parent_id":""}`); code != 200 {
		t.Fatalf("un-nest %d %s", code, body)
	}
	if err := f.store.RestoreArea(ctx, ids["App"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); p["Reviews"] != "none" || p["Inbox"] != "Tools" || p["App"] != "none" {
		t.Fatalf("restored after a merge %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeRestore)); fmt.Sprint(d["children"]) != "[]" {
		t.Fatalf("detail %v", d)
	}
}

// Retiring an area moves its children to its parent, unpinned; it keeps
// its own parent. A restore takes back the children still where the
// retirement put them, and sits in its parent or the first active area
// above.
func TestRetireAndRestoreNested(t *testing.T) {
	f, ids := nestedSetup(t)
	names := namesOf(ids)
	do := nestRoutes(f)
	ctx := context.Background()
	// As the model made it, nothing pinned.
	f.exec(`UPDATE feature_area SET pinned_json='[]' WHERE id=?`, ids["Reviews"])
	if err := f.store.RetireArea(ctx, ids["App"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); !maps.Equal(p, map[string]string{"Reviews": "none", "Panel": "Reviews", "Inbox": "none", "Tools": "none"}) {
		t.Fatalf("retired %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeRetire)); d["parent"] != "" || fmt.Sprint(d["children"]) != fmt.Sprint(slices.Sorted(slices.Values([]string{ids["Inbox"], ids["Reviews"]}))) {
		t.Fatalf("detail %v", d)
	}
	if r := f.areaByID(ids["Reviews"]); r.pinned(PinParent) {
		t.Fatalf("a child moved by a retirement is pinned %+v", r)
	}
	// Inbox moved on since; it stays where it is.
	if code, body := do("PATCH", "/api/timeline/areas/"+ids["Inbox"], `{"parent_id":"`+ids["Tools"]+`"}`); code != 200 {
		t.Fatalf("nest %d %s", code, body)
	}
	if err := f.store.RestoreArea(ctx, ids["App"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); !maps.Equal(p, map[string]string{"App": "none", "Reviews": "App", "Panel": "Reviews", "Inbox": "Tools", "Tools": "none"}) {
		t.Fatalf("restored %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeRestore)); fmt.Sprint(d["children"]) != fmt.Sprint([]any{ids["Reviews"]}) {
		t.Fatalf("restore detail %v", d)
	}

	// Its parent retired too, a restored area sits in the first active
	// one above.
	if err := errors.Join(f.store.RetireArea(ctx, ids["Panel"], "paul", ""), f.store.RetireArea(ctx, ids["Reviews"], "paul", "")); err != nil {
		t.Fatal(err)
	}
	if f.areaByID(ids["Panel"]).ParentID != ids["Reviews"] {
		t.Fatal("a retired area keeps its parent")
	}
	if err := f.store.RestoreArea(ctx, ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); p["Panel"] != "App" {
		t.Fatalf("restored under a retired parent %v", p)
	}
}

// A split sits beside the area split, or inside it when asked; a split
// and a create record where the new area sits.
func TestSplitNested(t *testing.T) {
	f, ids := nestedSetup(t)
	do := nestRoutes(f)
	var answer struct{ Area FeatureArea }
	code, body := do("POST", "/api/timeline/areas/"+ids["Reviews"]+"/split", `{"name":"Core","paths":["app/reviews/r.go"]}`)
	if code != 200 || json.Unmarshal([]byte(body), &answer) != nil || answer.Area.ParentID != ids["App"] || !answer.Area.pinned(PinParent) {
		t.Fatalf("beside %d %s", code, body)
	}
	code, body = do("POST", "/api/timeline/areas/"+ids["Reviews"]+"/split", `{"name":"Sub","paths":["app/reviews/sub"],"parent_id":"`+ids["Reviews"]+`"}`)
	if code != 200 || json.Unmarshal([]byte(body), &answer) != nil || answer.Area.ParentID != ids["Reviews"] {
		t.Fatalf("inside %d %s", code, body)
	}
	if p := parents(f, namesOf(map[string]string{"Core": f.areaID("Core"), "Sub": f.areaID("Sub"), "App": ids["App"], "Reviews": ids["Reviews"]})); p["Core"] != "App" || p["Sub"] != "Reviews" {
		t.Fatalf("parents %v", p)
	}
	if d := detailOf(t, lastOf(f, ChangeSplit)); d["parent"] != ids["Reviews"] {
		t.Fatalf("split detail %v", d)
	}
	if code, body := do("POST", "/api/timeline/areas?repository="+repo, `{"name":"Docs","paths":["app/docs"],"parent_id":"`+ids["App"]+`"}`); code != 200 ||
		detailOf(t, lastOf(f, ChangeCreate))["parent"] != ids["App"] {
		t.Fatalf("create %d %s", code, body)
	}
	// Never into an area not active.
	if err := f.store.RetireArea(context.Background(), ids["Tools"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	before := len(f.changes())
	for _, parent := range []string{ids["Tools"], "area_none"} {
		code, body := do("POST", "/api/timeline/areas/"+ids["Reviews"]+"/split", `{"name":"Gone","paths":["app/reviews/gone"],"parent_id":"`+parent+`"}`)
		if code != 400 || !strings.Contains(body, "The area to put Gone in is not an active area") {
			t.Errorf("split into %s: %d %s", parent, code, body)
		}
	}
	if len(f.changes()) != before {
		t.Fatal("a refused split wrote a record")
	}
}
