package decisionlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/features/areas"
)

// fakeAreaSource is an area source with fixed entries.
type fakeAreaSource struct {
	kind    string
	entries []areas.SourceEntry
	absent  bool
	err     error
	reads   int
}

func (s *fakeAreaSource) Kind() string { return s.kind }

func (s *fakeAreaSource) Read(context.Context, string, string, MapLayout) ([]areas.SourceEntry, bool, error) {
	s.reads++
	return s.entries, !s.absent, s.err
}

// add adds an entry named as its id.
func (s *fakeAreaSource) add(id string, paths ...string) {
	s.entries = append(s.entries, areas.SourceEntry{ID: id, Name: id, Paths: paths})
}

// sourceFixture is a flat map of n areas, M01 on, each holding app/mNN,
// with a feature in it and one in its sub folder, every even one's fields
// pinned; nothing is under no area, and the last suggestion, about the
// folder "old", succeeded just now.
type sourceFixture struct {
	*featureFixture
	clone  string
	ids    map[string]string
	inputs []string
	// reply answers the suggestion.
	reply string
	fail  error
}

func newSourceFixture(t *testing.T, n int, sources ...AreaSource) *sourceFixture {
	t.Helper()
	features, content := map[string][][]string{}, map[string]string{"tools/gen.go": "package x\n", "docs/a.md": "Words.\n"}
	var list []nestedArea
	for i := 1; i <= n; i++ {
		folder := fmt.Sprintf("app/m%02d", i)
		for name, file := range map[string]string{"main": folder + "/a.go", "sub": folder + "/sub/s.go"} {
			features[fmt.Sprintf("%s%02d", name, i)] = [][]string{{file}}
			content[file] = "package x\n"
		}
		list = append(list, nestedArea{fmt.Sprintf("M%02d", i), folder, ""})
	}
	f := &sourceFixture{reply: `{"areas":[]}`}
	f.featureFixture, f.ids = nestedFixture(t, features, list)
	_, f.clone = areaClone(t, content)
	for i := 1; i <= n; i += 2 {
		f.exec(`UPDATE feature_area SET pinned_json='[]' WHERE id=?`, f.ids[fmt.Sprintf("M%02d", i)])
	}
	f.exec(`UPDATE feature_area_state SET suggest_key='unmapped:old', suggested_at=? WHERE repository=?`, f.clock.now.Add(-FeatureBackoff).UnixMilli(), repo)
	f.worker.AreaSources = sources
	f.backend.areas = func(user string) (string, error) {
		f.inputs = append(f.inputs, user)
		return f.reply, f.fail
	}
	return f
}

// pass runs the areas' pass after wait and wants calls suggestions in all.
func (f *sourceFixture) pass(wait time.Duration, calls int) AreasReport {
	f.t.Helper()
	f.clock.now = f.clock.now.Add(wait)
	report := f.areas(f.clone)
	if f.backend.calls["areas"] != calls {
		f.t.Fatalf("after %v: %d calls, want %d (%+v)", wait, f.backend.calls["areas"], calls, report)
	}
	return report
}

func (f *sourceFixture) state() areaState {
	f.t.Helper()
	st, err := readAreaState(context.Background(), f.store.db, repo)
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

// sent are the entries of the last input, each "id" or "id new".
func (f *sourceFixture) sent() []string {
	f.t.Helper()
	var in areas.Input
	if err := json.Unmarshal([]byte(f.inputs[len(f.inputs)-1]), &in); err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, e := range in.Sources {
		id := e.ID
		if e.New {
			id += " new"
		}
		out = append(out, id)
	}
	return out
}

// original are the fixture's areas, without their times.
func (f *sourceFixture) original() map[string]FeatureArea {
	out := map[string]FeatureArea{}
	for name, id := range f.ids {
		a := f.areaByID(id)
		a.UpdatedAt = time.Time{}
		out[name] = a
	}
	return out
}

// tools puts feature work under no area, enough to ask for a suggestion.
func (f *sourceFixture) tools() {
	f.t.Helper()
	f.pull(900, "Generator", t0, "h900", nil)
	f.feature(f.live(), "tools", 900)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["tools/gen.go"]' WHERE number=900`)
	f.footprints()
}

// A source first read on a settled map of 24 flat areas gets one
// suggestion within the week, then none; entries added to it later wait the
// week. Every existing area, pinned or not, stays as it was, and the last
// suggestion's key too.
func TestSourceEntriesSuggestOnce(t *testing.T) {
	routes := &fakeAreaSource{kind: "routes"}
	routes.add("/sub", "app/m02/sub/", "nope")
	routes.add("/gone", "nope")
	f := newSourceFixture(t, 24, routes, &fakeAreaSource{kind: "owners", absent: true})
	before := f.original()
	f.reply = fmt.Sprintf(`{"areas":[
{"id":"","parent":%q,"name":"Sub pages","description":"d","paths":["app/m02/sub"],"reason":"r","sources":["routes:/sub","routes:/gone","other:/x"]},
{"id":%q,"parent":%q,"name":"Renamed","description":"new","paths":["app/m03"],"reason":"r","sources":["routes:/sub"]},
{"id":"","parent":"","name":"Taker","description":"d","paths":["app/m05","app/m06"],"reason":"r","sources":["routes:/sub"]}]}`,
		f.ids["M02"], f.ids["M04"], f.ids["M01"])
	if report := f.pass(0, 1); report.Created != 1 || report.Changed != 0 {
		t.Fatalf("report %+v", report)
	}
	if got := f.sent(); !slices.Equal(got, []string{"routes:/sub new"}) {
		t.Fatalf("sent %v", got)
	}
	if after := f.original(); !reflect.DeepEqual(before, after) {
		t.Fatalf("areas changed: %+v, were %+v", after, before)
	}
	sub := f.areaByID(f.areaID("Sub pages"))
	if sub.ParentID != f.ids["M02"] || !slices.Equal(sub.Sources, []string{"routes:/sub"}) || f.primary("sub02") != sub.ID {
		t.Fatalf("area %+v", sub)
	}
	if d := detailOf(t, lastOf(f.featureFixture, ChangeCreate)); !reflect.DeepEqual(d["sources"], []any{"routes:/sub"}) {
		t.Fatalf("record %v", d)
	}
	st := f.state()
	if st.suggestKey != "unmapped:old" || !maps.EqualFunc(st.sources.Seen, map[string][]string{"routes": {"routes:/sub"}}, slices.Equal) {
		t.Fatalf("state %+v", st)
	}
	for _, wait := range []time.Duration{0, FeatureBackoff, AreaSuggestEvery} {
		f.pass(wait, 1)
	}

	// The wait counts from the last suggestion: a new entry is due at once
	// after a week, and the next within it is not.
	f.reply = fmt.Sprintf(`{"areas":[{"id":%q,"parent":"","name":"M01","description":"","paths":["docs"],"reason":"r","sources":["routes:/docs"]}]}`, f.ids["M01"])
	routes.add("/docs", "docs")
	f.pass(0, 2)
	if got := f.sent(); !slices.Equal(got, []string{"routes:/docs new", "routes:/sub"}) {
		t.Fatalf("sent %v", got)
	}
	if a := f.areaByID(f.ids["M01"]); !slices.Equal(a.Sources, []string{"routes:/docs"}) || !slices.Equal(a.Paths, []string{"app/m01", "docs"}) {
		t.Fatalf("area %+v", a)
	}
	if d := detailOf(t, lastOf(f.featureFixture, ChangePaths)); !reflect.DeepEqual(d["sources"], []any{"routes:/docs"}) || !reflect.DeepEqual(d["added"], []any{"docs"}) {
		t.Fatalf("record %v", d)
	}
	routes.add("/three", "app/m03/sub")
	f.pass(FeatureBackoff, 2)
	f.pass(AreaSuggestEvery, 3)
	f.pass(AreaSuggestEvery, 3)
}

// After a first map, whose next suggestion waits ten minutes, one only
// sources asked for is followed by the week's wait as any other.
func TestSourceSuggestionThenWeek(t *testing.T) {
	routes := &fakeAreaSource{kind: "routes"}
	routes.add("/one", "app/m01/sub")
	f := newSourceFixture(t, 2, routes)
	f.exec(`UPDATE feature_area_state SET suggest_key=?`, areaFirst)
	f.pass(0, 1)
	routes.add("/two", "app/m02/sub")
	f.pass(FeatureBackoff, 1)
	f.pass(AreaSuggestEvery, 2)
	if st := f.state(); st.suggestKey != areaFirst {
		t.Fatalf("key %q", st.suggestKey)
	}
}

// A read that failed is tried again after the backoff, and neither it nor a
// failed call marks entries seen. A failed call waits the backoff too, and
// keeps the suggestion's key.
func TestSourceFailuresNotSeen(t *testing.T) {
	routes := &fakeAreaSource{kind: "routes", err: errors.New("no answer")}
	routes.add("/one", "app/m01/sub")
	projects := &fakeAreaSource{kind: "projects", absent: true}
	f := newSourceFixture(t, 2, routes, projects)
	for range 3 {
		f.pass(time.Minute, 0)
	}
	if st := f.state(); routes.reads != 1 || len(st.sources.Seen) != 0 {
		t.Fatalf("%d reads, state %+v", routes.reads, st)
	}
	routes.err, f.fail = nil, errors.New("overloaded")
	if report := f.pass(FeatureBackoff, 1); report.Stopped == "" {
		t.Fatalf("report %+v", report)
	}
	f.pass(time.Minute, 1)
	if st := f.state(); len(st.sources.Seen) != 0 || st.suggestKey != "unmapped:old" {
		t.Fatalf("state %+v", st)
	}
	f.fail = nil
	f.pass(FeatureBackoff, 2)
	if got := f.sent(); !slices.Equal(got, []string{"routes:/one new"}) {
		t.Fatalf("sent %v", got)
	}
	f.pass(AreaSuggestEvery, 2)

	// A source read before: a failed call is tried again after the backoff,
	// not the week.
	routes.add("/two", "app/m02/sub")
	f.fail = errors.New("overloaded")
	f.pass(0, 3)
	f.fail = nil
	f.pass(time.Minute, 3)
	f.pass(FeatureBackoff, 4)
	if got := f.sent(); !slices.Equal(got, []string{"routes:/two new", "routes:/one"}) {
		t.Fatalf("sent %v", got)
	}
	// Only the source that was read is marked: the absent one, once there,
	// skips the week.
	if st := f.state(); st.sources.read("projects") || st.suggestKey != "unmapped:old" {
		t.Fatalf("state %+v", st)
	}
	projects.absent = false
	projects.add("P1", "app/m01/sub")
	f.pass(FeatureBackoff, 5)
	if got := f.sent(); !slices.Equal(got, []string{"projects:P1 new", "routes:/one", "routes:/two"}) {
		t.Fatalf("sent %v", got)
	}
}

// undo undoes the last record of the kind.
func (f *sourceFixture) undo(kind string) {
	f.t.Helper()
	if _, err := f.store.Respond(context.Background(), lastOf(f.featureFixture, kind).ID, "paul", Response{Action: ResponseUndo}); err != nil {
		f.t.Fatal(err)
	}
}

// suggest is a reply's area with one path, naming the source entries.
func suggest(id, parent, name, path string, sources ...string) areas.Suggested {
	return areas.Suggested{ID: id, Parent: parent, Name: name, Description: "d", Paths: []string{path}, Reason: "r", Sources: sources}
}

func (f *sourceFixture) replies(list ...areas.Suggested) {
	f.t.Helper()
	data, err := json.Marshal(areas.Reply{Areas: list})
	if err != nil {
		f.t.Fatal(err)
	}
	f.reply = string(data)
}

// An area made from sources and undone, whether it named an entry or not,
// does not come back under another name, at its path or below, from any
// later suggestion: one only sources ask for, one about code under no area
// too, naming an entry or not, or one with the source gone or failing. A
// person can still map its code.
func TestUndoneSourceAreaStaysAway(t *testing.T) {
	for name, named := range map[string][]string{"naming an entry": {"routes:/one"}, "naming none": nil} {
		t.Run(name, func(t *testing.T) {
			routes := &fakeAreaSource{kind: "routes"}
			routes.add("/one", "app/m01/sub")
			f := newSourceFixture(t, 3, routes)
			m01 := f.ids["M01"]
			f.replies(suggest("", m01, "One", "app/m01/sub", named...))
			if report := f.pass(0, 1); report.Created != 1 {
				t.Fatalf("report %+v", report)
			}
			f.undo(ChangeCreate)
			again := []areas.Suggested{suggest("", m01, "Uno", "app/m01/sub", "routes:/one"), suggest("", m01, "Eins", "app/m01/sub/s.go"),
				suggest("", m01, "Ein", "app/m01/sub")}
			routes.add("/two", "app/m02/sub")
			f.replies(again...)
			if report := f.pass(AreaSuggestEvery, 2); report.Created != 0 || report.Changed != 0 || !strings.Contains(f.inputs[1], `"retired":[{"name":"One"`) {
				t.Fatalf("report %+v", report)
			}

			// Sources and code under no area in one suggestion, its key the map's.
			f.tools()
			routes.add("/three", "app/m03/sub")
			f.replies(append(again, suggest("", "", "Tooling", "tools"))...)
			if report := f.pass(AreaSuggestEvery, 3); report.Created != 1 {
				t.Fatalf("report %+v", report)
			}
			if st := f.state(); f.primary("sub01") != m01 || st.suggestKey != "unmapped:tools" || st.sources.Last != "" ||
				!slices.Equal(f.sent(), []string{"routes:/three new", "routes:/one", "routes:/two"}) || !strings.Contains(f.inputs[2], `"unmapped":["tools"]`) {
				t.Fatalf("state %+v, sent %v", st, f.sent())
			}
			f.pass(AreaSuggestEvery, 3)

			// The source gone, then failing.
			f.replies(again...)
			for i, lose := range []func(){func() { routes.absent = true }, func() { routes.err = errors.New("no answer") }} {
				lose()
				f.exec(`UPDATE feature_area SET paths_json='["docs"]' WHERE name='Tooling'`)
				f.exec(`UPDATE feature_area_state SET suggest_key='unmapped:old'`)
				if report := f.pass(AreaSuggestEvery, 4+i); report.Created != 0 || len(f.sent()) != 0 {
					t.Fatalf("report %+v, sent %v", report, f.sent())
				}
			}
			if _, err := f.store.CreateArea(context.Background(), repo, "paul", "Mine", "", []string{"app/m01/sub"}, m01, ""); err != nil {
				t.Fatal(err)
			}
			if f.primary("sub01") != f.areaID("Mine") {
				t.Fatal("a person could not map the code")
			}
		})
	}
}

// A path sources added to an area that a person undid is not added again,
// to that area or another, nor made an area of, and its code no longer asks
// for a suggestion.
func TestUndoneSourcePathStaysAway(t *testing.T) {
	for name, named := range map[string][]string{"naming an entry": {"routes:/tools"}, "naming none": nil} {
		t.Run(name, func(t *testing.T) {
			routes := &fakeAreaSource{kind: "routes"}
			routes.add("/tools", "tools")
			f := newSourceFixture(t, 3, routes)
			f.tools()
			// What is under no area was asked about before.
			f.exec(`UPDATE feature_area_state SET suggest_key='unmapped:tools'`)
			f.replies(suggest(f.ids["M01"], "", "M01", "tools", named...))
			if report := f.pass(0, 1); report.Changed != 1 || f.primary("tools") != f.ids["M01"] {
				t.Fatalf("report %+v", report)
			}
			f.undo(ChangePaths)
			f.exec(`UPDATE feature_area_state SET suggest_key='unmapped:old'`)
			f.pass(AreaSuggestEvery, 1)
			routes.add("/two", "app/m02/sub")
			for i, again := range []areas.Suggested{suggest(f.ids["M01"], "", "M01", "tools"), suggest(f.ids["M03"], "", "M03", "tools", "routes:/tools"),
				suggest("", "", "Tooling", "tools/gen.go")} {
				f.replies(again)
				routes.add(fmt.Sprint("/more", i), "docs")
				if report := f.pass(AreaSuggestEvery, 2+i); report.Created != 0 || report.Changed != 0 || f.primary("tools") != "" {
					t.Fatalf("%s: report %+v", again.Name, report)
				}
			}
		})
	}
}

// Once an area holds exactly a path that was held back, as a person put it
// back, made an area of it or merged the source's area into another, an area
// can be suggested below it; the path itself stays where the person put it.
func TestHeldPathMappedAgain(t *testing.T) {
	ctx := context.Background()
	const held = "app/m01/sub"
	// Each maps the path again and gives the area then holding it.
	for name, again := range map[string]struct {
		path bool
		do   func(f *sourceFixture) (string, error)
	}{
		"undone path put back": {true, func(f *sourceFixture) (string, error) {
			return f.ids["M02"], f.store.UpdateArea(ctx, f.ids["M02"], "paul", AreaUpdate{AddPaths: []string{held}})
		}},
		"undone path in an own area": {true, func(f *sourceFixture) (string, error) {
			a, err := f.store.CreateArea(ctx, repo, "paul", "Mine", "", []string{held}, "", "")
			return a.ID, err
		}},
		"undone area in an own area": {false, func(f *sourceFixture) (string, error) {
			f.undo(ChangeCreate)
			a, err := f.store.CreateArea(ctx, repo, "paul", "Mine", "", []string{held}, f.ids["M01"], "")
			return a.ID, err
		}},
		"area merged into another": {false, func(f *sourceFixture) (string, error) {
			return f.ids["M02"], f.store.MergeArea(ctx, f.areaID("One"), f.ids["M02"], "paul", "")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			routes := &fakeAreaSource{kind: "routes"}
			routes.add("/one", held)
			f := newSourceFixture(t, 3, routes)
			if again.path {
				// Its code under no area, for the source to add to M02.
				f.exec(`UPDATE feature_area SET paths_json='["app/m01/a.go"]' WHERE id=?`, f.ids["M01"])
				f.exec(`UPDATE feature_area_state SET suggest_key='unmapped:app/m01'`)
				f.replies(suggest(f.ids["M02"], "", "M02", held, "routes:/one"))
				if report := f.pass(0, 1); report.Changed != 1 {
					t.Fatalf("report %+v", report)
				}
				f.undo(ChangePaths)
			} else {
				f.replies(suggest("", f.ids["M01"], "One", held, "routes:/one"))
				if report := f.pass(0, 1); report.Created != 1 {
					t.Fatalf("report %+v", report)
				}
			}
			holder, err := again.do(f)
			if err != nil {
				t.Fatal(err)
			}
			before := f.areaByID(holder)
			routes.add("/below", held+"/s.go")
			f.replies(suggest("", holder, "Whole", held, "routes:/one"), suggest("", holder, "Below", held+"/s.go", "routes:/below"))
			if report := f.pass(AreaSuggestEvery, 2); report.Created != 1 || report.Changed != 0 || f.primary("sub01") != f.areaID("Below") {
				t.Fatalf("report %+v", report)
			}
			if after := f.areaByID(holder); !slices.Equal(after.Paths, before.Paths) || !after.pinned(PinPaths) {
				t.Fatalf("area %+v, was %+v", after, before)
			}
		})
	}
}

// Code a source's area took out of a large one and Undo of the split gave
// back, kept before or not, stays away from the model, at its path and below,
// also where the undone split left the area it went to empty and retired it.
// The area split holding it again is no mapping by a person; a restore of the
// retired area, or an edit giving the code to one, is. Without sources
// nothing is held.
func TestUndoneSourceSplitStaysAway(t *testing.T) {
	ctx := context.Background()
	for _, made := range []bool{true, false} {
		for _, first := range []string{"", ResponseKeep} {
			for _, sources := range [][]string{{"routes:/lib"}, nil} {
				t.Run(fmt.Sprintf("made %v, first %q, sources %v", made, first, sources), func(t *testing.T) {
					f, _ := nestedFixture(t, map[string][][]string{"core": {{"core/a.go"}}, "lib": {{"lib/a.go"}}, "in": {{"lib/in/a.go"}}, "web": {{"web/a.go"}}}, nil)
					f.suggestNew("", areas.Suggested{Name: "Big", Paths: []string{"core", "lib"}}, areas.Suggested{Name: "Site", Paths: []string{"web"}})
					big, to := f.areaID("Big"), "Site"
					if made {
						to = "Lib"
					}
					f.suggestNew(big, areas.Suggested{Name: to, Paths: []string{"lib"}, Sources: sources})
					taker, split := f.areaID(to), f.areaRecord(ChangeSplit, big)
					if first != "" {
						f.mustRespond(split, Response{Action: first})
					}
					f.mustRespond(split, Response{Action: ResponseUndo})
					if a := f.area(taker); !slices.Equal(f.area(big).Paths, []string{"core", "lib"}) || (a.State == AreaRetired) != made {
						t.Fatalf("undone %q", f.activeAreas())
					}
					before := f.activeAreas()
					f.suggestNew(big, areas.Suggested{Name: "Again", Parent: big, Paths: []string{"lib"}}, areas.Suggested{Name: "Below", Parent: big, Paths: []string{"lib/in"}})
					if held := slices.Equal(f.activeAreas(), before); held != (sources != nil) {
						t.Fatalf("held %v: %q", held, f.activeAreas())
					}
					if sources == nil {
						return
					}
					var err error
					if made {
						err = f.store.RestoreArea(ctx, taker, "paul", "")
					} else {
						err = f.store.UpdateArea(ctx, taker, "paul", AreaUpdate{AddPaths: []string{"lib"}})
					}
					if err != nil {
						t.Fatal(err)
					}
					f.suggestNew("", areas.Suggested{Name: "Below", Parent: taker, Paths: []string{"lib/in"}})
					if f.primary("in") != f.areaID("Below") {
						t.Fatalf("mapped again %q", f.activeAreas())
					}
				})
			}
		}
	}
}

// Undo of paths a source added, after a Keep of them, holds them back as
// without it.
func TestUndoneKeptSourcePathsStayAway(t *testing.T) {
	f, _ := nestedFixture(t, map[string][][]string{"lib": {{"lib/a.go"}}, "web": {{"web/a.go"}}}, nil)
	f.suggestNew("", areas.Suggested{Name: "Site", Paths: []string{"web"}})
	f.suggestNew("", areas.Suggested{Name: "Site", Paths: []string{"lib"}, Sources: []string{"routes:/lib"}})
	added := f.areaRecord(ChangePaths, f.areaID("Site"))
	f.mustRespond(added, Response{Action: ResponseKeep})
	f.mustRespond(added, Response{Action: ResponseUndo})
	f.suggestNew("", areas.Suggested{Name: "Lib", Paths: []string{"lib"}})
	if got := f.activeAreas(); !slices.Equal(got, []string{"Site<: web"}) {
		t.Fatalf("suggested again %q", got)
	}
}

// A path the reply gave one area and another with a closer folder got: the
// split's record names the one that got it, whose record has its own
// sources, and after Undo of the split the path is held back by those.
func TestSplitToACloserFolderHasItsSources(t *testing.T) {
	for _, sourced := range []string{"Lib", "Site"} {
		f, _ := nestedFixture(t, map[string][][]string{"core": {{"core/a.go"}}, "b": {{"b/a.go"}}, "x": {{"b/x/a.go"}}, "z": {{"b/x/z/a.go"}}, "in": {{"b/x/z/in/a.go"}}}, nil)
		f.suggestNew("", areas.Suggested{Name: "Big", Paths: []string{"core", "b/x/z"}})
		big := f.areaID("Big")
		list := []areas.Suggested{{Name: "Site", Paths: []string{"b", "b/x/z"}}, {Name: "Lib", Paths: []string{"b/x"}}}
		for i := range list {
			if list[i].Name == sourced {
				list[i].Sources = []string{"routes:/z"}
			}
		}
		f.suggestNew(big, list...)
		split := f.areaRecord(ChangeSplit, big)
		lib := f.areaID("Lib")
		if d := detailOf(t, split); fmt.Sprint(d["to"]) != fmt.Sprint(map[string]any{"b/x/z": lib}) {
			t.Fatalf("split %v", d)
		}
		if d := detailOf(t, f.areaRecord(ChangeCreate, lib)); (d["sources"] != nil) != (sourced == "Lib") {
			t.Fatalf("%s: created %v", sourced, d)
		}
		f.mustRespond(split, Response{Action: ResponseUndo})
		f.suggestNew("", areas.Suggested{Name: "Below", Parent: big, Paths: []string{"b/x/z/in"}})
		if held := f.primary("in") == big; held != (sourced == "Lib") {
			t.Fatalf("%s: held %v, %q", sourced, held, f.activeAreas())
		}
	}
}

// Entries past the most one suggestion is sent stay new and go in later
// ones, a week apart, until all were sent; an id that is no valid text is
// seen like any other.
func TestSourceEntriesCapped(t *testing.T) {
	routes := &fakeAreaSource{kind: "routes"}
	total := 2*AreaSourceEntries + 50
	routes.add("/caf\xe9\xff", "app/m01/sub")
	for i := 1; i < total; i++ {
		routes.add(fmt.Sprintf("/%03d", i), "app/m01/sub")
	}
	f := newSourceFixture(t, 2, routes)
	for i, want := range []struct{ fresh, seen int }{{AreaSourceEntries, AreaSourceEntries}, {AreaSourceEntries, 2 * AreaSourceEntries}, {50, total}} {
		if i > 0 {
			f.pass(FeatureBackoff, i)
		}
		f.pass(map[bool]time.Duration{true: AreaSuggestEvery}[i > 0], i+1)
		sent := f.sent()
		fresh := 0
		for _, id := range sent {
			if strings.HasSuffix(id, " new") {
				fresh++
			}
		}
		if seen := f.state().sources.Seen["routes"]; len(sent) != AreaSourceEntries || fresh != want.fresh || len(seen) != want.seen {
			t.Fatalf("suggestion %d: sent %d, %d new, %d seen, want %+v", i+1, len(sent), fresh, len(seen), want)
		}
	}
	f.pass(AreaSuggestEvery, 3)
}

// What another daemon marked during the call stays, whether the call
// succeeds or fails.
func TestSourcesSeenMerged(t *testing.T) {
	routes := &fakeAreaSource{kind: "routes"}
	routes.add("/one", "app/m01/sub")
	f := newSourceFixture(t, 2, routes)
	answer, other := f.backend.areas, ""
	f.backend.areas = func(user string) (string, error) {
		f.exec(`UPDATE feature_area_state SET sources_seen_json=?`, other)
		return answer(user)
	}
	f.fail, other = errors.New("overloaded"), `{"seen":{"projects":["projects:P1"]}}`
	f.pass(0, 1)
	if got := f.state().sources; got.Last != areaFailed || !reflect.DeepEqual(got.Seen, map[string][]string{"projects": {"projects:P1"}}) {
		t.Fatalf("after a failed call %+v", got)
	}
	f.fail, other = nil, `{"seen":{"projects":["projects:P1"],"routes":["routes:/two"]}}`
	f.pass(FeatureBackoff, 2)
	if got := f.state().sources; !reflect.DeepEqual(got.Seen, map[string][]string{"projects": {"projects:P1"}, "routes": {"routes:/one", "routes:/two"}}) {
		t.Fatalf("after the call %+v", got)
	}
}

// Without a source, or with one the repository lacks, the suggestion is due
// when it was, its input is the same, a retired area's code may come back
// under another name as before, and no sources state is written.
func TestNoSourcesUnchanged(t *testing.T) {
	var inputs []string
	for _, sources := range [][]AreaSource{nil, {&fakeAreaSource{kind: "routes", absent: true}}} {
		f := newSourceFixture(t, 2, sources...)
		f.exec(`UPDATE feature_area SET id=lower(name)`)
		f.exec(`UPDATE feature_area_change SET area_id=''`)
		f.pass(0, 0)
		f.pass(AreaSuggestEvery, 0)
		f.tools()
		f.reply = `{"areas":[{"id":"","parent":"","name":"Tooling","description":"d","paths":["tools"],"reason":"r","sources":["routes:/x"]},` +
			`{"id":"","parent":"m01","name":"One","description":"d","paths":["app/m01/sub"],"reason":"r"}]}`
		f.pass(0, 1)
		if a := f.areaByID(f.areaID("Tooling")); len(a.Sources) != 0 {
			t.Fatalf("area %+v", a)
		}
		if d := detailOf(t, lastOf(f.featureFixture, ChangeCreate)); d["sources"] != nil {
			t.Fatalf("record %v", d)
		}
		f.pass(FeatureBackoff, 1)
		// A retired model area's path, in a suggestion about other code.
		if err := f.store.RetireArea(context.Background(), f.areaID("One"), "paul", ""); err != nil {
			t.Fatal(err)
		}
		f.exec(`UPDATE feature_area_state SET suggest_key='unmapped:old'`)
		f.exec(`UPDATE feature_area SET paths_json='["docs"]' WHERE name='Tooling'`)
		f.reply = `{"areas":[{"id":"","parent":"m01","name":"Uno","description":"d","paths":["app/m01/sub"],"reason":"r"}]}`
		if report := f.pass(AreaSuggestEvery, 2); report.Created != 1 {
			t.Fatalf("report %+v", report)
		}
		var stored string
		if err := f.store.db.QueryRow(`SELECT sources_seen_json FROM feature_area_state WHERE repository=?`, repo).Scan(&stored); err != nil || stored != "{}" {
			t.Fatalf("stored %s %v", stored, err)
		}
		inputs = append(inputs, f.inputs[0])
	}
	if inputs[0] != inputs[1] || strings.Contains(inputs[0], "sources") {
		t.Fatalf("inputs %s\n%s", inputs[0], inputs[1])
	}
}
