package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/locallink/linktest"
	"github.com/baum-ai/baum/internal/repos"
)

// areaClone is a clone of a repository holding the files, its remote
// named as repo, and the remote's directory.
func areaClone(t *testing.T, files map[string]string) (remote, clone string) {
	t.Helper()
	remote = filepath.Join(t.TempDir(), "remote")
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(remote, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(remote, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linktest.Git(t, remote, "init", "-q", "-b", "main")
	linktest.Git(t, remote, "add", ".")
	linktest.Git(t, remote, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init")
	clone = filepath.Join(t.TempDir(), "clone")
	linktest.Git(t, remote, "clone", "-q", remote, clone)
	linktest.Git(t, clone, "remote", "set-url", "origin", "https://github.com/acme/widgets.git")
	linktest.Git(t, clone, "config", "url."+remote+".insteadOf", "https://github.com/acme/widgets.git")
	return remote, clone
}

// areaSetup is a fixture with two features, reviews (pull request 1 under
// app/reviews) and inbox (2 under app/inbox), their footprints, a clone
// and a model that suggests Reviews and Inbox, and a path not in the tree.
func areaSetup(t *testing.T) (*featureFixture, string, string, *[]string) {
	t.Helper()
	f := newFeatureFixture(t)
	remote, clone := areaClone(t, map[string]string{
		"app/reviews/review.go": "package reviews\n", "app/reviews/panel.go": "package reviews\n",
		"app/reviews/README.md": "# Reviews\n\nReviews pull requests.\n",
		"app/inbox/inbox.go":    "package inbox\n", "tools/gen.go": "package tools\n", "lib/util.go": "package lib\n",
		"PRODUCT.md": "# Product\n\nWords.\n\n## Reviews\n\n## Inbox\n",
	})
	version := f.live()
	f.pull(1, "Review panel", t0, "h1", nil)
	f.pull(2, "Inbox list", t0, "h2", nil)
	f.feature(version, "reviews", 1)
	f.feature(version, "inbox", 2)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["app/reviews/review.go","app/reviews/panel.go"]' WHERE number=1`)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["app/inbox/inbox.go"]' WHERE number=2`)
	f.footprints()
	var inputs []string
	f.backend.areas = func(user string) (string, error) {
		inputs = append(inputs, user)
		return `{"areas":[{"id":"","name":"Reviews","description":"Reviewing pull requests.","paths":["app/reviews","nope/x"],"reason":"The review code."},` +
			`{"id":"","name":"Inbox","description":"What needs you.","paths":["app/inbox/"],"reason":"The inbox code."}]}`, nil
	}
	return f, remote, clone, &inputs
}

func (f *featureFixture) footprints() {
	f.t.Helper()
	if _, err := f.store.RefreshFootprints(context.Background(), repo); err != nil {
		f.t.Fatal(err)
	}
}

func (f *featureFixture) areas(dir string) AreasReport {
	f.t.Helper()
	report, err := f.worker.Areas(context.Background(), repo, dir)
	if err != nil {
		f.t.Fatal(err)
	}
	return report
}

func (f *featureFixture) areaID(name string) string {
	f.t.Helper()
	list, err := f.store.FeatureAreas(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, a := range list {
		if a.Name == name {
			return a.ID
		}
	}
	f.t.Fatalf("no area %s in %+v", name, list)
	return ""
}

func (f *featureFixture) primary(feature string) string {
	f.t.Helper()
	var area string
	if err := f.store.db.QueryRow(`SELECT area_id FROM feature_area_member WHERE feature_id=? AND primary_area=1`, feature).Scan(&area); err != nil {
		f.t.Fatal(err)
	}
	return area
}

func (f *featureFixture) changes() []AreaChange {
	f.t.Helper()
	changes, err := f.store.AreaChanges(context.Background(), repo, "", "", 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return changes
}

// A repository with features and no areas gets the model's suggestion,
// applied at once as its records; features fall into the areas by their
// footprints; passes with nothing new make no call and write nothing.
func TestAreasSuggestedOnceAndHoldStill(t *testing.T) {
	f, _, clone, inputs := areaSetup(t)
	// Before any area, every feature is in no area.
	if _, err := f.store.RefreshAreaMembers(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if view, err := f.store.AreasView(context.Background(), repo, nil, nil); err != nil || len(view.Unmapped.Features) != 2 {
		t.Fatalf("view before areas %+v %v", view, err)
	}
	report := f.areas(clone)
	if !report.Suggested || report.Created != 2 || f.backend.calls["areas"] != 1 || report.Stopped != "" {
		t.Fatalf("first pass %+v, calls %v", report, f.backend.calls)
	}
	input := (*inputs)[0]
	for _, want := range []string{`\n## Reviews`, `"title":"Feature reviews"`, `"readme":"Reviews pull requests."`, `"path":"app/reviews"`} {
		if !strings.Contains(input, want) {
			t.Errorf("input lacks %s: %s", want, input)
		}
	}
	reviews, inbox := f.areaID("Reviews"), f.areaID("Inbox")
	if f.primary("reviews") != reviews || f.primary("inbox") != inbox {
		t.Fatalf("members %s %s", f.primary("reviews"), f.primary("inbox"))
	}
	changes := f.changes()
	if len(changes) != 2 || changes[0].Actor != ActorModel || changes[0].PromptVersion != AreaVersion || changes[0].Model != "claude-haiku-5-5" ||
		changes[0].Kind != ChangeCreate {
		t.Fatalf("changes %+v", changes)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	for _, a := range list {
		if slices.Contains(a.Paths, "nope/x") || len(a.Pinned) != 0 {
			t.Fatalf("area %+v", a)
		}
	}
	for range 2 {
		if report := f.areas(clone); report.Suggested || report.Moved != 0 {
			t.Fatalf("later pass %+v", report)
		}
	}
	if len(f.changes()) != 2 || f.backend.calls["areas"] != 1 {
		t.Fatalf("passes with nothing new wrote %d records, %v calls", len(f.changes()), f.backend.calls)
	}
	view, err := f.store.AreasView(context.Background(), repo, nil, nil)
	if err != nil || len(view.Areas) != 2 || view.Areas[1].Name != "Reviews" || len(view.Areas[1].Features) != 1 ||
		view.Areas[1].Features[0].ID != "reviews" || view.Unmapped.Weight != 0 {
		t.Fatalf("view %+v %v", view, err)
	}
}

// A suggested path the area holds through a folder above it is left out;
// a new area no feature would be in, here one of a file a feature shares,
// is left out, and a path it claimed goes to another area that listed it.
func TestSuggestedAreasCleanedUp(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["app/reviews/review.go","app/reviews/panel.go","lib/util.go"]' WHERE number=1`)
	f.footprints()
	f.backend.areas = func(string) (string, error) {
		return `{"areas":[{"id":"","name":"Reviews","description":"d","paths":["app/reviews","app/reviews/panel.go"],"reason":"r"},` +
			`{"id":"","name":"Library","description":"d","paths":["lib"],"reason":"r"},` +
			`{"id":"","name":"Inbox","description":"d","paths":["app/inbox","lib"],"reason":"r"}]}`, nil
	}
	if report := f.areas(clone); report.Created != 2 {
		t.Fatalf("report %+v", report)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	got := map[string][]string{}
	for _, a := range list {
		got[a.Name] = a.Paths
	}
	if len(got) != 2 || !slices.Equal(got["Reviews"], []string{"app/reviews"}) || !slices.Equal(got["Inbox"], []string{"app/inbox", "lib"}) {
		t.Fatalf("areas %v", got)
	}
	// The tree orders areas by their features, not by weight, nor by those
	// a search keeps: Inbox's two features before Reviews' one, heavier,
	// though the search keeps only Reviews'.
	version := f.live()
	for _, n := range []int{3, 4, 5} {
		f.pull(n, fmt.Sprintf("Pull %d", n), t0, fmt.Sprintf("h%d", n), nil)
	}
	f.feature(version, "inbox2", 5)
	f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json)
VALUES (?,?,3,'reviews','assigner',0,'["app/reviews/review.go"]'), (?,?,4,'reviews','assigner',0,'["app/reviews/panel.go"]')`, version, repo, version, repo)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["app/inbox/inbox.go"]' WHERE number=5`)
	f.footprints()
	if _, err := f.store.RefreshAreaMembers(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}}}).Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/timeline/areas/features?q=reviews&repository="+repo, nil))
	var tree struct{ Groups []AreaGroup }
	if err := json.Unmarshal(w.Body.Bytes(), &tree); err != nil {
		t.Fatal(err, w.Body)
	}
	var order []string
	for _, g := range tree.Groups {
		order = append(order, fmt.Sprintf("%s:%d", g.AreaID, g.Count))
	}
	if want := []string{f.areaID("Inbox") + ":0", f.areaID("Reviews") + ":1", ":0"}; !slices.Equal(order, want) {
		t.Fatalf("groups %v, want %v", order, want)
	}
}

// A feature whose new pull requests move most of its weight to another
// area moves there, in a record naming them; a tie keeps its area.
func TestAreaMoveNamesThePullRequests(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	version := f.live()
	add := func(number int, paths string) {
		f.pull(number, fmt.Sprintf("More %d", number), t0, fmt.Sprintf("h%d", number), nil)
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json) VALUES (?,?,?,'reviews','assigner',0,?)`,
			version, repo, number, paths)
		f.footprints()
		f.areas(clone)
	}
	add(4, `["app/inbox/a.go","app/inbox/b.go"]`)
	if f.primary("reviews") != f.areaID("Reviews") || len(f.changes()) != 2 {
		t.Fatalf("a tie moved it: %s, %+v", f.primary("reviews"), f.changes())
	}
	add(5, `["app/inbox/c.go"]`)
	if f.primary("reviews") != f.areaID("Inbox") {
		t.Fatal("not moved")
	}
	moved := f.changes()[0]
	if moved.Kind != ChangeFeatureMoved || moved.Actor != ActorCode || moved.Reason != "Moved from Reviews to Inbox: #5 changed app/inbox" {
		t.Fatalf("record %+v", moved)
	}
}

// A person's edits are records that pin what they touched; a later
// suggestion never changes those, and a rebuild keeps every area and
// writes one record.
func TestPeoplesEditsPinnedAndRebuildKeepsAreas(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	ctx := context.Background()
	reviews := f.areaID("Reviews")
	name := "Code review"
	if err := f.store.UpdateArea(ctx, reviews, "paul", AreaUpdate{Name: &name, AddPaths: []string{"lib/"}}); err != nil {
		t.Fatal(err)
	}
	if c := f.changes(); c[0].Kind != ChangePaths || c[1].Kind != ChangeRename || c[0].Login != "paul" || c[0].Actor != ActorPerson {
		t.Fatalf("records %+v", c)
	}

	// Feature work under no area: a later suggestion is due after a week.
	version := f.live()
	f.pull(6, "Generator", t0, "h6", nil)
	f.feature(version, "tools", 6)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["tools/gen.go"]' WHERE number=6`)
	f.footprints()
	if report := f.areas(clone); report.Suggested {
		t.Fatal("suggested again within a week")
	}
	f.clock.now = f.clock.now.Add(AreaSuggestEvery)
	var input string
	f.backend.areas = func(user string) (string, error) {
		input = user
		return fmt.Sprintf(`{"areas":[{"id":%q,"name":"Renamed","description":"x","paths":["app/inbox","PRODUCT.md"],"reason":"r"},`+
			`{"id":"","name":"Tooling","description":"Generators.","paths":["tools","lib","app/inbox","app/inbox/inbox.go","app/reviews/panel.go"],"reason":"r"}]}`, reviews), nil
	}
	report := f.areas(clone)
	if !report.Suggested || report.Created != 1 || report.Changed != 1 || !strings.Contains(input, `"unmapped":["tools"]`) {
		t.Fatalf("report %+v input %s", report, input)
	}
	list, _ := f.store.FeatureAreas(ctx, repo)
	for _, a := range list {
		switch a.Name {
		case "Code review":
			// A person's area keeps its name and code, and may take code
			// under no area.
			if !slices.Equal(a.Paths, []string{"PRODUCT.md", "app/reviews", "lib"}) || !slices.Equal(a.Pinned, []string{PinName, PinPaths}) {
				t.Fatalf("pinned area changed: %+v", a)
			}
		case "Tooling":
			if !slices.Equal(a.Paths, []string{"tools"}) {
				t.Fatalf("new area took held paths: %+v", a)
			}
		case "Inbox":
			if !slices.Equal(a.Paths, []string{"app/inbox"}) {
				t.Fatalf("an existing area lost a path: %+v", a)
			}
		default:
			t.Fatalf("area %+v", a)
		}
	}
	if f.primary("tools") != f.areaID("Tooling") {
		t.Fatal("tools not placed")
	}
	f.clock.now = f.clock.now.Add(AreaSuggestEvery)
	if report := f.areas(clone); report.Suggested {
		t.Fatalf("suggested with nothing under no area: %+v", report)
	}

	// A rebuild: a new current version with its own features.
	before := len(f.changes())
	f.exec(`UPDATE feature_version SET state='retired' WHERE id=?`, version)
	f.exec(`INSERT INTO feature_version(repository, state, created_at) VALUES (?, 'current', 0)`, repo)
	rebuilt := f.live()
	f.feature(rebuilt, "reviews-2", 1)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["app/reviews/review.go"]' WHERE version_id=?`, rebuilt)
	f.footprints()
	f.areas(clone)
	f.areas(clone)
	changes := f.changes()
	if len(changes) != before+1 || changes[0].Kind != ChangeRebuild || f.primary("reviews-2") != reviews {
		t.Fatalf("rebuild records %+v", changes[:len(changes)-before])
	}
	if got, _ := f.store.FeatureAreas(ctx, repo); len(got) != 3 {
		t.Fatalf("areas after rebuild %+v", got)
	}
}

// An area path that left the default branch follows git's rename
// detection, as code's record, and keeps its old path for the features
// built on it.
func TestAreaPathFollowsRename(t *testing.T) {
	f, remote, clone, _ := areaSetup(t)
	f.areas(clone) // the first map records the commit its paths hold at
	linktest.Git(t, remote, "mv", "app/inbox", "app/mailbox")
	linktest.Git(t, remote, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "rename")
	linktest.Git(t, clone, "fetch", "-q", "origin")
	report := f.areas(clone)
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	i := slices.IndexFunc(list, func(a FeatureArea) bool { return a.Name == "Inbox" })
	if report.Renamed != 1 || !slices.Equal(list[i].Paths, []string{"app/inbox", "app/mailbox"}) || f.primary("inbox") != list[i].ID {
		t.Fatalf("report %+v area %+v", report, list[i])
	}
	if c := f.changes()[0]; c.Kind != ChangePathRenamed || c.Actor != ActorCode || c.Reason != "app/inbox was renamed to app/mailbox" {
		t.Fatalf("record %+v", c)
	}
	changed := map[string]gitlocal.ChangedFile{
		"x/a.go": {Path: "x/a.go", OldPath: "old/a.go"}, "y/b.go": {Path: "y/b.go", OldPath: "old/b.go"}, "old2/c.go": {Path: "old2/c.go"},
	}
	if left, next := renamedPath(changed, "old"); !left || next != "" {
		t.Fatalf("no clear rename gave %v %q", left, next)
	}
	if left, _ := renamedPath(changed, "elsewhere"); left {
		t.Fatal("a path gone earlier left again")
	}
	if report := f.areas(clone); report.Renamed != 0 || report.Gone != 0 {
		t.Fatalf("the same commit again %+v", report)
	}

	// A rename to a path another area holds is not followed: one path is
	// never in two areas.
	linktest.Git(t, remote, "mv", "app/reviews", "app/inbox")
	linktest.Git(t, remote, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "rename again")
	linktest.Git(t, clone, "fetch", "-q", "origin")
	if report := f.areas(clone); report.Renamed != 0 || report.Gone != 1 {
		t.Fatalf("rename into a held path %+v", report)
	}
	if c := f.changes()[0]; c.Kind != ChangePathGone || c.Reason != "app/reviews was renamed to app/inbox, which Inbox holds already" {
		t.Fatalf("record %+v", c)
	}
}

// People merge, split and retire areas through the API; each edit is a
// record with their login, and the features follow.
func TestAreaEditRoutes(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	edits := 0
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Login: func(context.Context) string { return "paul" }, Changed: func() { edits++ }}).Handler()
	do := func(method, target, body string, want int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	reviews, inbox := f.areaID("Reviews"), f.areaID("Inbox")
	// The tree's read: each area's features, the rest last; an opened one
	// lists them all.
	var tree struct{ Groups []AreaGroup }
	if err := json.Unmarshal(do("GET", "/api/timeline/areas/features?repository="+repo+"&per=1&sort=share", "", 200), &tree); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range tree.Groups {
		ids := []string{}
		for _, f := range g.Features {
			ids = append(ids, f.ID)
		}
		got = append(got, fmt.Sprintf("%s:%d:%s", g.AreaID, g.Count, strings.Join(ids, ",")))
	}
	if want := []string{inbox + ":1:inbox", reviews + ":1:reviews", ":0:"}; !slices.Equal(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
	do("GET", "/api/timeline/areas/features?repository="+repo+"&per=0", "", 400)
	// A path respelled stays, and is not a change.
	do("PATCH", "/api/timeline/areas/"+inbox, `{"add_paths":["app/inbox/"],"remove_paths":["app/inbox"]}`, 200)
	if list, _ := f.store.FeatureAreas(context.Background(), repo); !slices.ContainsFunc(list, func(a FeatureArea) bool {
		return a.ID == inbox && slices.Equal(a.Paths, []string{"app/inbox"})
	}) {
		t.Fatalf("respelled paths %+v", list)
	}
	// Why an edit cannot be made reads as a sentence.
	if body := string(do("PATCH", "/api/timeline/areas/"+inbox, `{"name":""}`, 400)); !strings.Contains(body, `"message":"A name of 1 to`) {
		t.Fatalf("error %s", body)
	}
	var split struct {
		Area    FeatureArea
		Unknown []string `json:"unknown_paths"`
	}
	if err := json.Unmarshal(do("POST", "/api/timeline/areas/"+reviews+"/split", `{"name":"Review panel","paths":["app/reviews/panel.go"]}`, 200), &split); err != nil {
		t.Fatal(err)
	}
	created := split.Area
	do("POST", "/api/timeline/areas/"+inbox+"/split", `{"name":"Wrong","paths":["app/reviews"]}`, 400)
	do("POST", "/api/timeline/areas/"+created.ID+"/merge", `{"into":"`+inbox+`","reason":"One page"}`, 200)
	do("POST", "/api/timeline/areas/"+inbox+"/retire", ``, 200)
	do("POST", "/api/timeline/areas?repository="+repo, `{"name":"Long","description":"`+strings.Repeat("d", 301)+`","paths":["lib"]}`, 400)
	do("PATCH", "/api/timeline/areas/"+inbox, `{"name":"Again"}`, 404)
	do("POST", "/api/timeline/areas?repository="+repo, `{"name":"Lib","paths":["lib"]}`, 200)
	do("POST", "/api/timeline/areas?repository=other/repo", `{"name":"Lib","paths":["lib"]}`, 400)
	// Each edit made, and only those, tells the Timeline page.
	if edits != 5 {
		t.Fatalf("%d edits told, want 5", edits)
	}
	var view AreasView
	if err := json.Unmarshal(do("GET", "/api/timeline/areas?repository="+repo, "", 200), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Areas) != 2 || len(view.Retired) != 2 || len(view.Unmapped.Features) != 1 || view.Unmapped.Features[0].ID != "inbox" {
		t.Fatalf("view %+v", view)
	}
	var answer struct{ Changes []AreaChange }
	if err := json.Unmarshal(do("GET", "/api/timeline/areas/changes?repository="+repo, "", 200), &answer); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, c := range answer.Changes {
		if c.Actor == ActorPerson && c.Login != "paul" {
			t.Fatalf("record %+v", c)
		}
		kinds = append(kinds, c.Kind)
	}
	want := []string{ChangeCreate, ChangeFeaturesFollowed, ChangeRetire, ChangeMerge, ChangeSplit, ChangeCreate, ChangeCreate}
	if !slices.Equal(kinds, want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
}

// A first map that applies nothing waits a week; one that leaves much of
// the feature work under no area is followed by one more call about that
// work on a later pass. A path at or above a shared folder whose files go
// to several areas, a new area without feature work and one named as a
// retired area are left out.
func TestFirstAreasFollowedUp(t *testing.T) {
	f, _, clone, inputs := areaSetup(t)
	replies := []string{
		`{"areas":[]}`,
		`{"areas":[{"id":"","name":"Shell","description":"d","paths":["app"],"reason":"r"},` +
			`{"id":"","name":"Panel","description":"d","paths":["app/reviews/panel.go"],"reason":"r"},` +
			`{"id":"","name":"Tools","description":"d","paths":["tools"],"reason":"r"}]}`,
		`{"areas":[{"id":"","name":"Inbox","description":"d","paths":["app/inbox"],"reason":"r"},` +
			`{"id":"","name":"Panel","description":"d","paths":["app/reviews/review.go"],"reason":"r"}]}`,
	}
	f.backend.areas = func(user string) (string, error) {
		*inputs = append(*inputs, user)
		return replies[len(*inputs)-1], nil
	}
	pass := func(wait time.Duration, calls int) AreasReport {
		t.Helper()
		f.clock.now = f.clock.now.Add(wait)
		report := f.areas(clone)
		if f.backend.calls["areas"] != calls {
			t.Fatalf("after %v: %d calls, want %d (%+v)", wait, f.backend.calls["areas"], calls, report)
		}
		return report
	}
	pass(0, 1)
	pass(FeatureBackoff, 1)
	if report := pass(AreaSuggestEvery, 2); report.Created != 1 {
		t.Fatalf("second first map %+v", report)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	if len(list) != 1 || list[0].Name != "Panel" {
		t.Fatalf("areas %+v", list)
	}
	pass(0, 2)
	if err := f.store.RetireArea(context.Background(), list[0].ID, "paul", ""); err != nil {
		t.Fatal(err)
	}
	report := pass(FeatureBackoff, 3)
	if report.Created != 1 || !strings.Contains((*inputs)[2], `"unmapped":["app/inbox","app/reviews"]`) || !strings.Contains((*inputs)[2], `"retired":[{"name":"Panel"`) ||
		f.primary("inbox") != f.areaID("Inbox") {
		t.Fatalf("report %+v, input %s", report, (*inputs)[2])
	}
	pass(FeatureBackoff, 3)
}

// A new area left out can leave another empty: a split whose code stays in
// the large area takes back the weight a second new area won by.
func TestAreaHomelessReadAgain(t *testing.T) {
	basis := memberBasis{all: []*derivedFeature{{id: "f"}}, current: map[string]string{"f": "large"},
		stored: map[string][]FootprintFile{"f": {{Path: "app/sub/x.go", Weight: 0.3}, {Path: "app/y.go", Weight: 0.3}, {Path: "other/z.go", Weight: 0.4}}}}
	holder := map[string]string{"app": "large"}
	a, b := areaPlanned{index: 0, id: "A", add: []string{"app/sub"}}, areaPlanned{index: 1, id: "B", add: []string{"other"}}
	if got := homeless(basis, holder, []areaPlanned{a, b}); !slices.Equal(got, []int{0}) {
		t.Fatalf("first read %v", got)
	}
	if got := homeless(basis, holder, []areaPlanned{b}); !slices.Equal(got, []int{1}) {
		t.Fatalf("read again %v", got)
	}
}

// A name another area has, in any case, is refused; an edit says which
// paths it took from another area; a retired area comes back with its
// paths; an edit without a GitHub login is the clone's person's.
func TestAreaNamesTakenPathsAndRestore(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	// Most of reviews' work is in review.go, so Panel, taking panel.go,
	// never ties with the area holding it (a tie goes by the random ids).
	f.pull(3, "Review fix", t0, "h3", nil)
	f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json)
VALUES (?,?,3,'reviews','assigner',0,'["app/reviews/review.go"]')`, f.live(), repo)
	f.footprints()
	f.areas(clone)
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Clone: func(context.Context, string) TimelineClone { return fakeClone{} }}).Handler()
	do := func(method, target, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
		}
		return w.Body.String()
	}
	reviews, inbox := f.areaID("Reviews"), f.areaID("Inbox")
	if body := do("POST", "/api/timeline/areas?repository="+repo, `{"name":"inbox","paths":["lib"]}`, 400); !strings.Contains(body, `"message":"Another area is already named Inbox"`) {
		t.Fatalf("duplicate create %s", body)
	}
	do("PATCH", "/api/timeline/areas/"+reviews, `{"name":" INBOX "}`, 400)
	do("POST", "/api/timeline/areas/"+reviews+"/split", `{"name":"Inbox","paths":["app/reviews/panel.go"]}`, 400)
	// Its own name in another case is a rename.
	do("PATCH", "/api/timeline/areas/"+inbox, `{"name":"INBOX"}`, 200)
	if body := do("POST", "/api/timeline/areas?repository="+repo, `{"name":"Panel","paths":["app/reviews/panel.go","lib"]}`, 200); !strings.Contains(body, `"taken":[{"path":"app/reviews/panel.go","from":"Reviews"}]`) {
		t.Fatalf("taken %s", body)
	}
	if body := do("PATCH", "/api/timeline/areas/"+inbox, `{"add_paths":["app/inbox","lib/util.go"]}`, 200); !strings.Contains(body, `"taken":[{"path":"lib/util.go","from":"Panel"}]`) {
		t.Fatalf("taken %s", body)
	}
	if got := f.changes()[1]; got.Login != "Ada" {
		t.Fatalf("person %+v", got)
	}

	// Merged, then restored, the area takes its paths back.
	do("POST", "/api/timeline/areas/"+reviews+"/merge", `{"into":"`+inbox+`"}`, 200)
	if body := do("POST", "/api/timeline/areas/"+reviews+"/restore", ``, 200); !strings.Contains(body, `"taken":[{"path":"app/reviews","from":"INBOX"}]`) {
		t.Fatalf("restore taken %s", body)
	}
	do("POST", "/api/timeline/areas/"+reviews+"/restore", ``, 400)
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	for _, a := range list {
		if a.ID == inbox && !slices.Equal(a.Paths, []string{"app/inbox", "lib/util.go"}) || a.ID == reviews && (a.State != AreaActive || !slices.Equal(a.Paths, []string{"app/reviews"})) {
			t.Fatalf("after restore %+v", list)
		}
	}
	// The features that followed, the restore, and the move of its paths
	// back out of INBOX.
	if c := f.changes(); c[0].Kind != ChangeFeaturesFollowed || c[1].Kind != ChangeRestore || c[1].Area != reviews || c[2].Kind != ChangePaths || c[2].Area != inbox {
		t.Fatalf("records %+v", c[:3])
	}
	// Retired, its name is free, and a restore under it is refused.
	do("POST", "/api/timeline/areas/"+reviews+"/retire", ``, 200)
	do("PATCH", "/api/timeline/areas/"+inbox, `{"name":"Reviews"}`, 200)
	if body := do("POST", "/api/timeline/areas/"+reviews+"/restore", ``, 400); !strings.Contains(body, "already named Reviews") {
		t.Fatalf("restore over a name %s", body)
	}
}

// A new area the model names as an active one, in any case, adds its
// paths to that one rather than making a second area of that name.
func TestSuggestedAreaNamedAsActiveOne(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	version := f.live()
	f.pull(6, "Generator", t0, "h6", nil)
	f.feature(version, "tools", 6)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["tools/gen.go"]' WHERE number=6`)
	f.footprints()
	f.clock.now = f.clock.now.Add(AreaSuggestEvery)
	f.backend.areas = func(string) (string, error) {
		return `{"areas":[{"id":"","name":"INBOX","description":"x","paths":["tools"],"reason":"r"}]}`, nil
	}
	if report := f.areas(clone); !report.Suggested || report.Created != 0 || report.Changed != 1 {
		t.Fatalf("report %+v", report)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	if len(list) != 2 || !slices.ContainsFunc(list, func(a FeatureArea) bool {
		return a.Name == "Inbox" && slices.Equal(a.Paths, []string{"app/inbox", "tools"})
	}) {
		t.Fatalf("areas %+v", list)
	}
}

// The New filter lists only the model's creations of the last two weeks,
// each with the responses to it.
func TestAreaChangesFilterNew(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(30 * 24 * time.Hour)
	write := func(at time.Time, c AreaChange) {
		t.Helper()
		if err := f.store.inTx(context.Background(), func(tx *sql.Tx) error {
			return addChange(context.Background(), tx, repo, c, map[string]any{}, at)
		}); err != nil {
			t.Fatal(err)
		}
	}
	now := f.clock.now
	write(now.Add(-15*24*time.Hour), AreaChange{Kind: ChangeCreate, Actor: ActorModel, Reason: "old area"})
	write(now.Add(-3*time.Hour), AreaChange{Kind: ChangeCreate, Actor: ActorModel, Reason: "area"})
	write(now.Add(-3*time.Hour), AreaChange{Kind: ChangeCreate, Actor: ActorPerson, Login: "paul", Reason: "person's area"})
	write(now.Add(-2*time.Hour), AreaChange{Kind: ChangeFeatureStarted, Actor: ActorModel, Reason: "feature"})
	write(now.Add(-2*time.Hour), AreaChange{Kind: ChangePullPlaced, Actor: ActorModel, Reason: "placed"})
	write(now.Add(-2*time.Hour), AreaChange{Kind: ChangeFeatureMoved, Actor: ActorCode, Reason: "moved"})
	write(now.Add(-time.Hour), AreaChange{Kind: ChangeFeatureSplit, Actor: ActorModel, Reason: "split"})
	all, err := f.store.AreaChanges(context.Background(), repo, "", ChangeFilterNew, 100)
	if err != nil {
		t.Fatal(err)
	}
	reasons := func(list []AreaChange) []string {
		var out []string
		for _, c := range list {
			out = append(out, c.Reason)
		}
		return out
	}
	if got, want := reasons(all), []string{"split", "feature", "area"}; !slices.Equal(got, want) {
		t.Fatalf("new = %v, want %v", got, want)
	}
	write(now, AreaChange{Kind: ChangeKept, Actor: ActorPerson, Login: "paul", Reason: "kept", RespondsTo: all[1].ID})
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}}}).Handler()
	get := func(query string, want int) []AreaChange {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/timeline/areas/changes?repository="+repo+query, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
		var answer struct{ Changes []AreaChange }
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		return answer.Changes
	}
	got := get("&filter=new&limit=2", 200)
	if !slices.Equal(reasons(got), []string{"split", "feature"}) || len(got[0].Responses) != 0 || len(got[1].Responses) != 1 ||
		got[1].Responses[0].Kind != ChangeKept || got[1].Responses[0].Login != "paul" || got[1].Responses[0].RespondsTo != got[1].ID {
		t.Fatalf("first page = %+v", got)
	}
	if next := get("&filter=new&before="+got[1].ID, 200); !slices.Equal(reasons(next), []string{"area"}) {
		t.Fatalf("next page = %+v", next)
	}
	// A response is listed only with the record it answers.
	if all := get("", 200); len(all) != 7 || slices.ContainsFunc(all, func(c AreaChange) bool { return c.Kind == ChangeKept }) {
		t.Fatalf("unfiltered = %+v", all)
	}
	get("&filter=old", 400)
}
