package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/features/adaptive"
	"github.com/baum-ai/baum/internal/github"
)

// rebuiltAs is a build's result: its features, by id, with their pull
// requests.
type rebuiltAs map[string][]int

// startBuild is a build that has placed its pull requests and not switched.
// finish switches it.
type startBuild func(f *featureFixture, features rebuiltAs) (finish func())

// legacyBuild and adaptiveBuild end in the two places a version is switched.
func legacyBuild(f *featureFixture, features rebuiltAs) func() {
	f.t.Helper()
	ctx := context.Background()
	version, err := featureVersion(ctx, f.store.db, repo, VersionBuilding, true, f.clock.now)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, id := range slices.Sorted(maps.Keys(features)) {
		f.feature(version, id, features[id]...)
		f.exec(`UPDATE feature SET title=?, description='Rebuilt.' WHERE id=?`, "Rebuilt "+id, id)
	}
	return func() {
		f.t.Helper()
		if err := f.store.switchVersion(ctx, repo, version, f.clock.now); err != nil {
			f.t.Fatal(err)
		}
	}
}

func adaptiveBuild(f *featureFixture, features rebuiltAs) func() {
	f.t.Helper()
	ctx := context.Background()
	version, err := featureVersion(ctx, f.store.db, repo, VersionAdaptiveBuilding, true, f.clock.now)
	if err != nil {
		f.t.Fatal(err)
	}
	a := newAdaptiveState()
	for id, numbers := range features {
		a.IDs[id] = id
		a.Scopes[id] = adaptive.Scope{Key: id, Title: "Rebuilt " + id, Purpose: "Rebuilt.", Digest: "d"}
		for _, n := range numbers {
			a.Catalog[n] = github.ListedPull{Number: n, State: "open", HeadSHA: fmt.Sprint("h", n), CreatedAt: t0, UpdatedAt: t0}
			a.Code[n] = adaptiveCode{Paths: []string{"a.go"}}
			a.Selected[n] = true
			a.Assignments[n] = adaptive.Assignment{Number: n, Scope: id}
		}
	}
	if err := f.store.saveAdaptive(ctx, version, repo, a, false, f.clock.now); err != nil {
		f.t.Fatal(err)
	}
	a.Complete = true
	return func() {
		f.t.Helper()
		if err := f.store.saveAdaptive(ctx, version, repo, a, true, f.clock.now); err != nil {
			f.t.Fatal(err)
		}
	}
}

// onBothBuilds runs the test on each path to a version switch.
func onBothBuilds(t *testing.T, run func(t *testing.T, build startBuild)) {
	t.Run("legacy", func(t *testing.T) { run(t, legacyBuild) })
	t.Run("adaptive", func(t *testing.T) { run(t, adaptiveBuild) })
}

// carryFixture has the features, each named by its id.
func carryFixture(t *testing.T, features rebuiltAs) *featureFixture {
	t.Helper()
	f := newFeatureFixture(t)
	for _, id := range slices.Sorted(maps.Keys(features)) {
		for _, n := range features[id] {
			f.pull(n, fmt.Sprint("Pull ", n), t0, fmt.Sprint("h", n), nil)
		}
		f.feature(f.live(), id, features[id]...)
	}
	return f
}

func (f *featureFixture) pin(numbers ...int) {
	f.t.Helper()
	for _, n := range numbers {
		f.exec(`INSERT INTO feature_pull_pin(version_id, repository, number, login, at) VALUES (?,?,?,'paul',7)`, f.live(), repo, n)
	}
}

func (f *featureFixture) rename(feature, title string) {
	f.t.Helper()
	if _, err := f.store.EditFeature(context.Background(), feature, "paul", FeatureEdit{Title: &title}); err != nil {
		f.t.Fatal(err)
	}
}

// now is the live version's features with their pull requests.
func (f *featureFixture) now() rebuiltAs {
	f.t.Helper()
	got, _, err := carryFeaturesOf(f)
	if err != nil {
		f.t.Fatal(err)
	}
	out := rebuiltAs{}
	for id, feature := range got {
		out[id] = feature.pulls
	}
	return out
}

func carryFeaturesOf(f *featureFixture) (list map[string]*carryFeature, in map[int]string, err error) {
	version := f.live()
	err = f.store.inTx(context.Background(), func(tx *sql.Tx) error {
		list, in, err = carryFeatures(context.Background(), tx, version, repo)
		return err
	})
	return list, in, err
}

func (f *featureFixture) wantNow(want rebuiltAs) {
	f.t.Helper()
	if got := f.now(); !maps.EqualFunc(got, want, slices.Equal[[]int]) {
		f.t.Fatalf("features %v, want %v", got, want)
	}
}

// in is the live feature of the pull request, "" for none.
func (f *featureFixture) in(number int) string {
	f.t.Helper()
	_, in, err := carryFeaturesOf(f)
	if err != nil {
		f.t.Fatal(err)
	}
	return in[number]
}

func (f *featureFixture) livePins() []int {
	f.t.Helper()
	pins, err := pinnedPulls(context.Background(), f.store.db, f.live(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(pins)
	return pins
}

// liveRejections are the live version's, as "item not in feature", with
// "retry" for one to be placed again and else the final feature.
func (f *featureFixture) liveRejections() []string {
	f.t.Helper()
	out, err := collect(func(rows *sql.Rows) (string, error) {
		var text string
		return text, rows.Scan(&text)
	})(f.store.db.Query(`SELECT kind || ':' || item || ' not in ' || rejected_feature || CASE WHEN final_feature IS NOT NULL THEN ' but ' || final_feature WHEN retry THEN ' retry' ELSE '' END
FROM feature_rejection WHERE version_id=? ORDER BY id`, f.live()))
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *featureFixture) carried() []AreaChange {
	f.t.Helper()
	return slices.DeleteFunc(f.changes(), func(c AreaChange) bool { return c.Kind != ChangeCarriedOver })
}

// lastCarried is the newest carried_over record, checked as the code's.
func (f *featureFixture) lastCarried() (AreaChange, carriedOver) {
	f.t.Helper()
	list := f.carried()
	if len(list) == 0 {
		f.t.Fatal("no carried_over record")
	}
	var d carriedOver
	if err := json.Unmarshal(list[0].Detail, &d); err != nil {
		f.t.Fatal(err)
	}
	if list[0].Actor != ActorCode || d.Version != f.live() {
		f.t.Fatalf("record %+v, detail %+v", list[0], d)
	}
	return list[0], d
}

func (f *featureFixture) resolved(id string) ResolvedFeature {
	f.t.Helper()
	r, err := f.store.ResolveFeature(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// A rebuild keeps pins, text, areas and rejections, on the features with the
// same pull requests, and leaves the rest where it put it.
func TestRebuildCarriesOver(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"a": {1, 2, 3}, "b": {4, 5, 6}, "c": {7, 8}, "d": {9, 10}})
		area, err := f.store.CreateArea(context.Background(), repo, "paul", "Picked", "", []string{"picked"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		f.pin(1, 2)
		f.rename("a", "Exports")
		description := "What people said."
		if _, err := f.store.EditFeature(context.Background(), "b", "paul", FeatureEdit{Description: &description}); err != nil {
			t.Fatal(err)
		}
		f.setArea("b", area.ID)
		f.exec(`DELETE FROM feature_pull WHERE number=8`)
		f.pin(8)
		f.reject(9, "b", false)
		f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, final_feature, note, login, at) VALUES (?,?,'feature','c','a','c','apart','paul',3)`, f.live(), repo)
		f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, login, at) VALUES (?,?,'area','src','area_gone','paul',3)`, f.live(), repo)

		// 2 lands away from 1 and 3, 8 in a feature, 6 elsewhere.
		finish := build(f, rebuiltAs{"A": {1, 3}, "B": {4, 5}, "C": {2, 7, 8}, "D": {6, 9, 10}, "E": {20}})
		finish()
		f.wantNow(rebuiltAs{"A": {1, 2, 3}, "B": {4, 5}, "C": {7}, "D": {6, 9, 10}, "E": {20}})
		if got := f.livePins(); !slices.Equal(got, []int{1, 2, 8}) {
			t.Fatalf("pins %v", got)
		}
		for id, want := range map[string][5]string{
			"A": {"Exports", "Rebuilt.", `["title"]`, "", "a"},
			"B": {"Rebuilt B", description, `["description"]`, area.ID, "b"},
			"C": {"Rebuilt C", "Rebuilt.", "[]", "", "c"},
			"D": {"Rebuilt D", "Rebuilt.", "[]", "", "d"},
			"E": {"Rebuilt E", "Rebuilt.", "[]", "", ""},
		} {
			var got [5]string
			if err := f.store.db.QueryRow(`SELECT title, description, pinned_json, area_override, carried_from FROM feature WHERE id=?`, id).
				Scan(&got[0], &got[1], &got[2], &got[3], &got[4]); err != nil || got != want {
				t.Fatalf("%s is %q (%v), want %q", id, got, err, want)
			}
		}
		if got, want := f.liveRejections(), []string{"pull:9 not in B", "feature:C not in A but C", "area:src not in area_gone"}; !slices.Equal(got, want) {
			t.Fatalf("rejections %v, want %v", got, want)
		}
		// Who, when and why are kept, and a moved pull request's features are
		// written again.
		var login, note string
		var at int64
		if err := f.store.db.QueryRow(`SELECT login, note, at FROM feature_rejection WHERE version_id=? AND kind='feature'`, f.live()).Scan(&login, &note, &at); err != nil || login != "paul" || note != "apart" || at != 3 {
			t.Fatalf("rejection by %q at %d: %q, %v", login, at, note, err)
		}
		if err := f.store.db.QueryRow(`SELECT login, at FROM feature_pull_pin WHERE version_id=? AND number=2`, f.live()).Scan(&login, &at); err != nil || login != "paul" || at != 7 {
			t.Fatalf("pin by %q at %d, %v", login, at, err)
		}
		for _, id := range []string{"A", "C"} {
			if _, _, clean := f.text(id); clean {
				t.Fatalf("%s is not to be written again", id)
			}
		}
		// The area set is its home before areas are derived too.
		f.wantHome("B", area.ID, true)
		f.refresh()
		f.wantHome("B", area.ID, true)

		record, d := f.lastCarried()
		if want := "Carried over to the rebuilt changes: 3 pinned pull requests, 2 titles and descriptions, 1 set area, 3 rejections"; record.Reason != want {
			t.Fatalf("reason %q", record.Reason)
		}
		if len(f.carried()) != 1 || len(d.NotCarried) != 0 || !slices.Equal(d.NoFeature, []int{8}) || len(d.Features) != 2 || len(d.Rejections) != 3 ||
			d.Features[0].From != "a" || d.Features[0].Feature != "A" || d.Features[0].Title != "Exports" || !slices.Equal(d.Features[0].Pulls, []int{1, 2}) ||
			d.Features[1].Override != area.ID {
			t.Fatalf("detail %+v", d)
		}
	})
}

// A rebuild of features people set nothing on records nothing,
// and still keeps its links.
func TestRebuildCarriesNothing(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"a": {1, 2}})
		build(f, rebuiltAs{"A": {1, 2}})()
		f.wantNow(rebuiltAs{"A": {1, 2}})
		if got := f.carried(); len(got) != 0 || f.resolved("a").ID != "A" || f.resolved("a").Archived {
			t.Fatalf("records %+v, a is %+v", got, f.resolved("a"))
		}
	})
}

// Old features take rebuilt ones one to one, the same way each time.
func TestMatchFeatures(t *testing.T) {
	old := func(id string, held []int, pulls ...int) *carryFeature {
		return &carryFeature{id: id, pinned: []string{"title"}, pulls: pulls, held: held}
	}
	named := func(id string, pulls ...int) *carryFeature { return &carryFeature{id: id, pulls: pulls} }
	for name, c := range map[string]struct {
		olds    []*carryFeature
		rebuilt rebuiltAs
		want    map[string]string
	}{
		"most of its pull requests":              {[]*carryFeature{old("a", nil, 1, 2, 3)}, rebuiltAs{"A": {1}, "B": {2, 3}}, map[string]string{"a": "B"}},
		"most of the pinned ones":                {[]*carryFeature{old("a", []int{3}, 1, 2, 3)}, rebuiltAs{"A": {1}, "B": {2}, "C": {3}}, map[string]string{"a": "C"}},
		"the rest together, not the pinned ones": {[]*carryFeature{old("a", []int{1}, 1, 2, 3)}, rebuiltAs{"A": {1}, "B": {2, 3}}, map[string]string{"a": "B"}},
		"not a small part of the rest":           {[]*carryFeature{old("a", []int{1}, 1, 2, 3, 4), named("b", 5, 6, 7, 8)}, rebuiltAs{"A": {2}, "B": {3, 4, 5, 6, 7, 8}}, map[string]string{"b": "B"}},
		"the pinned ones when they are more":     {[]*carryFeature{old("a", []int{1, 2}, 1, 2, 3)}, rebuiltAs{"A": {1, 2}, "B": {3}}, map[string]string{"a": "A"}},
		"all when no pinned one is there":        {[]*carryFeature{old("a", []int{1}, 1, 2, 3)}, rebuiltAs{"B": {2, 3}}, map[string]string{"a": "B"}},
		"a tie has the first pull":               {[]*carryFeature{old("a", nil, 1, 2)}, rebuiltAs{"Z": {1}, "B": {2}}, map[string]string{"a": "Z"}},
		"a tie has the smaller feature":          {[]*carryFeature{old("a", nil, 1, 2)}, rebuiltAs{"A": {1, 9}, "B": {2}}, map[string]string{"a": "B"}},
		"the larger part has it":                 {[]*carryFeature{old("a", nil, 1), old("b", nil, 2, 3)}, rebuiltAs{"A": {1, 2, 3}}, map[string]string{"b": "A"}},
		"two with the same have the first": {[]*carryFeature{old("b", nil, 1), old("a", nil, 2)}, rebuiltAs{"A": {1, 2}},
			map[string]string{"b": "A"}},
		"one that cannot be made again has it": {[]*carryFeature{old("a", []int{1}, 1), old("b", nil, 2)}, rebuiltAs{"A": {1, 2}}, map[string]string{"b": "A"}},
		"a tie leaves one for each":            {[]*carryFeature{old("a", nil, 1, 2), old("b", nil, 3, 4)}, rebuiltAs{"A": {1, 3, 4}, "B": {2}}, map[string]string{"a": "B", "b": "A"}},
		"an edited one has a tie only":         {[]*carryFeature{named("a", 1, 2), old("b", nil, 3, 4)}, rebuiltAs{"A": {1, 2, 3, 4}}, map[string]string{"b": "A"}},
		"the next one when the best is taken": {[]*carryFeature{old("a", nil, 3, 4, 5), old("b", nil, 1, 2)}, rebuiltAs{"A": {1, 2, 3, 4}, "B": {5}},
			map[string]string{"b": "A", "a": "B"}},
		"too little of either": {[]*carryFeature{old("a", nil, 1, 2, 3)}, rebuiltAs{"A": {1, 7, 8}, "B": {2, 10, 11}, "C": {3, 13, 14}}, map[string]string{}},
		"few of them placed":   {[]*carryFeature{old("a", nil, 1, 2, 3, 4, 5, 6, 7, 8)}, rebuiltAs{"A": {1, 11, 12, 13, 14, 15, 16, 17, 18, 19}}, map[string]string{}},
		"half of the old one":  {[]*carryFeature{old("a", nil, 1, 2, 3, 4)}, rebuiltAs{"A": {1, 2, 7, 8, 9}}, map[string]string{"a": "A"}},
		"all of the old one but more of another, edited or not": {[]*carryFeature{old("a", nil, 1), named("b", 2, 3, 4, 5, 6, 7, 8, 9)}, rebuiltAs{"A": {1, 2, 3, 4, 5, 6, 7, 8, 9}},
			map[string]string{"b": "A"}},
		"all of the old one but more of another elsewhere": {[]*carryFeature{old("a", nil, 1), named("b", 2, 3, 4, 5, 6)}, rebuiltAs{"A": {1, 2, 3}, "B": {4, 5, 6}},
			map[string]string{"b": "B"}},
		"half of the rebuilt one": {[]*carryFeature{old("a", nil, 1, 2, 3)}, rebuiltAs{"A": {1, 7}, "B": {2, 10, 11}, "C": {3, 13, 14}}, map[string]string{"a": "A"}},
		"a pin does not weaken a claim": {[]*carryFeature{old("a", []int{1}, 1, 2, 3, 4, 5, 6, 7, 8), old("b", nil, 9, 10)}, rebuiltAs{"A": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
			map[string]string{"a": "A"}},
		"a pinned one in little of another": {[]*carryFeature{old("a", []int{1}, 1, 2, 3)}, rebuiltAs{"A": {1, 7, 8, 9}, "B": {2, 3}}, map[string]string{"a": "B"}},
		"none":                              {[]*carryFeature{old("a", nil, 1), old("b", nil)}, rebuiltAs{"A": {2}}, map[string]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			rebuilt, in := map[string]*carryFeature{}, map[int]string{}
			for id, numbers := range c.rebuilt {
				rebuilt[id] = &carryFeature{id: id, pulls: numbers}
				for _, n := range numbers {
					in[n] = id
				}
			}
			oldIn := map[int]string{}
			for _, f := range c.olds {
				for _, n := range f.pulls {
					oldIn[n] = f.id
				}
			}
			for range 10 {
				if got := matchFeatures(c.olds, rebuilt, in, mostFrom(oldIn, in)); !maps.Equal(got, c.want) {
					t.Fatalf("matched %v, want %v", got, c.want)
				}
				slices.Reverse(c.olds)
			}
		})
	}
}

// Pinned pull requests stay together when the rebuild has no feature for
// them and there is no other work of theirs to follow, or a person set
// something on their feature: it is made again with just those.
func TestRebuildMakesPinnedFeatureAgain(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		// The rebuild puts a and b together, and leaves c's out.
		f := carryFixture(t, rebuiltAs{"a": {1, 2, 3}, "b": {4, 5}, "c": {6, 7}, "e": {8}})
		f.pin(1, 2, 4, 5, 6, 8)
		f.rename("c", "Left out")
		build(f, rebuiltAs{"AB": {1, 2, 3, 4, 5}, "X": {8, 9}, "Y": {10}})()
		b, c := f.in(4), f.in(6)
		f.wantNow(rebuiltAs{"AB": {1, 2, 3}, b: {4, 5}, c: {6}, "X": {8, 9}, "Y": {10}})
		_, d := f.lastCarried()
		if len(d.NotCarried) != 0 || len(d.Features) != 4 {
			t.Fatalf("detail %+v", d)
		}
		for _, feature := range d.Features {
			if feature.Created != (feature.Feature == b || feature.Feature == c) {
				t.Fatalf("feature %+v", feature)
			}
		}
		if title, _, clean := f.text(c); title != "Left out" || clean {
			t.Fatalf("%q, clean %v", title, clean)
		}
		if title, _, _ := f.text(b); title != "Feature b" {
			t.Fatalf("%q", title)
		}
		// With what it was placed on, so it is no update to judge.
		var head, paths string
		if err := f.store.db.QueryRow(`SELECT assigned_head_sha, assigned_paths_json FROM feature_pull WHERE feature_id=?`, c).Scan(&head, &paths); err != nil || paths != `["a.go"]` {
			t.Fatalf("head %q, paths %s, %v", head, paths, err)
		}
	})
}

// Pinned pull requests go with the rest of their feature's work into the
// feature a rebuild merged it into, still pinned, over the next rebuild too,
// and so do its links.
func TestRebuildPinsFollow(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}, "also": {7, 8}})
		f.rename("large", "Larger")
		f.pin(4, 7)
		// 4 lands elsewhere and 7 in none.
		build(f, rebuiltAs{"N": {1, 2, 3, 5, 6, 8, 9}, "X": {4, 20, 21}})()
		f.wantNow(rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 7, 8, 9}, "X": {20, 21}})
		record, d := f.lastCarried()
		if want := "Carried over to the rebuilt changes: 2 pinned pull requests, 1 title or description"; record.Reason != want || len(d.NotCarried) != 0 || len(d.Features) != 3 {
			t.Fatalf("%q, detail %+v", record.Reason, d)
		}
		for i, want := range []carriedFeature{{From: "also", Pulls: []int{7}}, {From: "kept", Pulls: []int{4}}, {From: "large"}} {
			if got := d.Features[i]; got.From != want.From || got.Feature != "N" || got.Title != "Larger" || got.Created || !slices.Equal(got.Pulls, want.Pulls) {
				t.Fatalf("feature %+v, want %+v", got, want)
			}
		}
		if _, _, clean := f.text("N"); clean {
			t.Fatal("N is not to be written again")
		}
		build(f, rebuiltAs{"N2": {1, 2, 3, 5, 6, 8, 9}, "X2": {4, 7, 20, 21, 22}})()
		f.wantNow(rebuiltAs{"N2": {1, 2, 3, 4, 5, 6, 7, 8, 9}, "X2": {20, 21, 22}})
		if got := f.livePins(); !slices.Equal(got, []int{4, 7}) {
			t.Fatalf("pins %v", got)
		}
		// The two that followed were merged into another, and say so.
		for id, rebuilt := range map[string]bool{"large": true, "kept": false, "also": false, "N": true} {
			if r := f.resolved(id); r.ID != "N2" || r.Archived || r.Rebuilt != rebuilt {
				t.Fatalf("%s resolves to %+v", id, r)
			}
		}
	})
}

// A rebuilt feature with little but the pinned pull requests does not hold
// them back from the rest of their feature's work, nor does the rest pull
// them out of one with more of it.
func TestRebuildPinsFollowTheLargerPart(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		merged := rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}}
		for name, c := range map[string]struct {
			old, rebuilt rebuiltAs
			pins         []int
			set          func(f *featureFixture)
			// to is where kept goes, "" for a feature made again with the pins.
			to, title string
		}{
			"alone":                 {merged, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "T": {4}}, []int{4}, nil, "N", "Rebuilt N"},
			"with one of another":   {merged, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "T": {4, 20}}, []int{4}, nil, "N", "Rebuilt N"},
			"with some of the rest": {rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6, 7}}, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "T": {7}}, []int{4}, nil, "N", "Rebuilt N"},
			"renamed, the rest its own": {rebuiltAs{"kept": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}, rebuiltAs{"N": {2, 3, 4, 5, 6, 7, 8, 9, 10}, "T": {1}}, []int{1},
				func(f *featureFixture) { f.rename("kept", "Named") }, "N", "Named"},
			"renamed, the rest merged":    {merged, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "T": {4}}, []int{4}, func(f *featureFixture) { f.rename("kept", "Named") }, "", "Named"},
			"held apart, the rest merged": {merged, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "T": {4}}, []int{4}, func(f *featureFixture) { f.reject(4, "large", false) }, "", "Feature kept"},
			"the pinned ones are more": {rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6, 7, 8, 10}}, rebuiltAs{"N": {1, 2, 3, 9, 10}, "X": {4, 5, 6, 7, 8, 20, 21}},
				[]int{4, 5, 6, 7, 8}, nil, "X", "Rebuilt X"},
			"the pinned ones are more, in a larger": {rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6, 7, 8, 10}, "x": {20, 21, 22, 23, 24, 25, 26}},
				rebuiltAs{"N": {1, 2, 3, 9, 10}, "X": {4, 5, 6, 7, 8, 20, 21, 22, 23, 24, 25, 26}}, []int{4, 5, 6, 7, 8}, nil, "X", "Rebuilt X"},
			"the pinned ones are more, renamed": {rebuiltAs{"kept": {4, 5, 6, 7, 8, 10}, "x": {20, 21, 22, 23, 24, 25, 26}},
				rebuiltAs{"N": {1, 2, 3, 9, 10}, "X": {4, 5, 6, 7, 8, 20, 21, 22, 23, 24, 25, 26}}, []int{4, 5, 6, 7, 8}, func(f *featureFixture) { f.rename("kept", "Named") }, "", "Named"},
			"the pinned ones are more, held apart": {rebuiltAs{"kept": {4, 5, 6, 7, 8, 10}, "x": {20, 21, 22, 23, 24, 25, 26}},
				rebuiltAs{"N": {1, 2, 3, 9, 10}, "X": {4, 5, 6, 7, 8, 20, 21, 22, 23, 24, 25, 26}}, []int{4, 5, 6, 7, 8}, func(f *featureFixture) { f.reject(4, "x", false) }, "", "Feature kept"},
		} {
			t.Run(name, func(t *testing.T) {
				f := carryFixture(t, c.old)
				f.pin(c.pins...)
				if c.set != nil {
					c.set(f)
				}
				build(f, c.rebuilt)()
				home := f.in(c.pins[0])
				if c.to == "" && c.rebuilt[home] != nil || c.to != "" && home != c.to || f.resolved("kept").ID != home {
					t.Fatalf("pins in %s of %v, kept is %+v", home, f.now(), f.resolved("kept"))
				}
				for _, n := range c.pins {
					if f.in(n) != home {
						t.Fatalf("%d is in %s, not %s", n, f.in(n), home)
					}
				}
				if title, _, _ := f.text(home); title != c.title {
					t.Fatalf("%q, want %q", title, c.title)
				}
				if c.to == "" && !slices.Equal(f.now()[home], c.pins) {
					t.Fatalf("made again with %v", f.now()[home])
				}
				if f.now()["T"] != nil && slices.Equal(c.rebuilt["T"], []int{4}) {
					t.Fatal("T is left empty")
				}
			})
		}
	})
}

// Small features with a pinned pull request each leave nothing behind when
// they are rebuilt into fewer.
func TestRebuildPinsFollowWithoutLeftovers(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		old, first, second := rebuiltAs{}, rebuiltAs{}, rebuiltAs{}
		var pins []int
		for i := range 12 {
			n := 3*i + 1
			pins = append(pins, n)
			old[fmt.Sprintf("old%02d", i)] = []int{n, n + 1, n + 2}
			into := fmt.Sprint("new", i/3)
			first[into] = append(first[into], n, n+1, n+2)
			second["again"+into] = first[into]
		}
		f := carryFixture(t, old)
		f.pin(pins...)
		build(f, first)()
		f.wantNow(first)
		build(f, second)()
		f.wantNow(second)
		if got := f.livePins(); !slices.Equal(got, pins) {
			t.Fatalf("pins %v", got)
		}
		for i := range 12 {
			if r := f.resolved(fmt.Sprintf("old%02d", i)); r.ID != fmt.Sprint("againnew", i/3) || r.Archived {
				t.Fatalf("old%02d resolves to %+v", i, r)
			}
		}
	})
}

// Pinned pull requests stay in a feature of their own when a person set
// something on it, or said it does not belong with the one its other work
// went to.
func TestRebuildPinsStay(t *testing.T) {
	apart := func(kind, item, rejected string) func(f *featureFixture) {
		return func(f *featureFixture) {
			f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, login, at) VALUES (?,?,?,?,?,'paul',3)`, f.live(), repo, kind, item, rejected)
		}
	}
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		for name, set := range map[string]func(f *featureFixture){
			"a title": func(f *featureFixture) { f.rename("kept", "Small") },
			"a description": func(f *featureFixture) {
				description := "Said."
				if _, err := f.store.EditFeature(context.Background(), "kept", "paul", FeatureEdit{Description: &description}); err != nil {
					t.Fatal(err)
				}
			},
			"an area":         func(f *featureFixture) { f.exec(`UPDATE feature SET area_override='area_x' WHERE id='kept'`) },
			"an undone merge": apart(kindFeature, "kept", "large"),
			"an undone split": apart(kindFeature, "large", "kept"),
			"rejected there":  apart(kindPull, "4", "large"),
			"another of its pull requests rejected there": apart(kindPull, "5", "large"),
			"one from there rejected here":                apart(kindPull, "1", "kept"),
		} {
			t.Run(name, func(t *testing.T) {
				f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}})
				f.pin(4)
				set(f)
				for _, id := range []string{"N", "N2"} {
					build(f, rebuiltAs{id: {1, 2, 3, 4, 5, 6, 9}})()
					own := f.in(4)
					f.wantNow(rebuiltAs{id: {1, 2, 3, 5, 6, 9}, own: {4}})
					if f.resolved("kept").ID != own || f.resolved("large").ID != id {
						t.Fatalf("kept is %+v, large %+v", f.resolved("kept"), f.resolved("large"))
					}
				}
			})
		}
		// Its work was in a feature a person renamed, whose title waits.
		t.Run("a title waiting", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "small": {4, 5, 6}})
			f.rename("small", "Small")
			build(f, rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 9}})()
			f.exec(`DELETE FROM feature_pull WHERE version_id=? AND number IN (4, 5, 6)`, f.live())
			f.feature(f.live(), "kept", 4, 5, 6)
			f.pin(4)
			build(f, rebuiltAs{"N2": {1, 2, 3, 4, 5, 6, 9}})()
			own := f.in(4)
			f.wantNow(rebuiltAs{"N2": {1, 2, 3, 5, 6, 9}, own: {4}})
			if title, _, _ := f.text(own); title != "Small" {
				t.Fatalf("%q", title)
			}
		})
		// One waiting that the rebuilt features could not take, for other
		// pull requests than the pinned one, is put on it too.
		t.Run("a title waiting for the others", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "small": {5, 6}})
			f.pull(4, "Pull 4", t0, "h4", nil)
			f.rename("small", "Small")
			f.exec(`UPDATE feature SET area_override='area_x' WHERE id='small'`)
			build(f, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}})()
			f.exec(`DELETE FROM feature_pull WHERE version_id=? AND number IN (5, 6)`, f.live())
			f.feature(f.live(), "kept", 4, 5, 6)
			f.pin(4)
			build(f, rebuiltAs{"N2": {1, 2, 3, 4, 5, 6, 9}})()
			own := f.in(4)
			f.wantNow(rebuiltAs{"N2": {1, 2, 3, 5, 6, 9}, own: {4}})
			if title, _, _ := f.text(own); title != "Small" || f.override(own) != "area_x" || f.count(`SELECT count(*) FROM feature WHERE waiting_json != '[]'`) != 0 {
				t.Fatalf("%q in %q", title, f.override(own))
			}
			if _, d := f.lastCarried(); len(d.Features) != 2 || d.Features[0].From != "kept" || d.Features[0].Title != "Small" || len(d.Features[0].Fields) != 0 || d.Features[0].Override != "" || !slices.Equal(d.Features[0].Pulls, []int{4}) ||
				d.Features[1].From != "small" || d.Features[1].Feature != own || d.Features[1].Title != "Small" || !slices.Equal(d.Features[1].Fields, []string{"title"}) || d.Features[1].Override != "area_x" {
				t.Fatalf("detail %+v", d)
			}
		})
		for name, c := range map[string]struct {
			pins    []int
			rebuilt rebuiltAs
			off     []int
		}{
			"all pinned":             {[]int{4, 5, 6}, rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 9}}, []int{4, 5, 6}},
			"the rest spread out":    {[]int{4}, rebuiltAs{"N": {1, 2, 3, 4, 5, 9}, "M": {6, 20, 21, 22}}, []int{4}},
			"the rest in no feature": {[]int{4}, rebuiltAs{"N": {1, 2, 3, 4, 9}}, []int{4}},
		} {
			t.Run(name, func(t *testing.T) {
				f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}})
				f.pin(c.pins...)
				build(f, c.rebuilt)()
				if own := f.in(4); c.rebuilt[own] != nil || !slices.Equal(f.now()[own], c.off) || f.resolved("kept").ID != own {
					t.Fatalf("features %v", f.now())
				}
			})
		}
	})
}

// Pinned pull requests of two features go to one, unless a person holds the
// two apart: then neither goes.
func TestRebuildPinsOfTwoFollow(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		for _, pair := range [][]any{nil, {"a", "b"}, {"b", "a"}} {
			f := carryFixture(t, rebuiltAs{"a": {1, 2}, "b": {3, 4}, "c": {5, 6, 7}, "d": {8, 9}})
			f.pin(1, 3, 8)
			if pair != nil {
				f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, login, at) VALUES (?,?,'feature',?,?,'paul',3)`, append([]any{f.live(), repo}, pair...)...)
			}
			for _, id := range []string{"N", "N2"} {
				build(f, rebuiltAs{id: {1, 2, 3, 4, 5, 6, 7, 8, 9}})()
				if pair == nil {
					f.wantNow(rebuiltAs{id: {1, 2, 3, 4, 5, 6, 7, 8, 9}})
				} else {
					f.wantNow(rebuiltAs{id: {2, 4, 5, 6, 7, 8, 9}, f.in(1): {1}, f.in(3): {3}})
				}
			}
		}
	})
}

// Where the rest of a feature's work went.
func TestFollows(t *testing.T) {
	f := &carryFeature{pulls: []int{1, 2, 3, 4, 5}, held: []int{1}}
	for name, c := range map[string]struct {
		in   map[int]string
		want string
	}{
		"most of it":               {map[int]string{1: "B", 2: "A", 3: "A", 4: "B"}, "A"},
		"two with as many":         {map[int]string{1: "B", 2: "A", 3: "A", 4: "B", 5: "B"}, ""},
		"less than half":           {map[int]string{1: "A", 2: "A", 3: "B", 4: "C", 5: "D"}, ""},
		"most of it in no feature": {map[int]string{1: "A", 2: "A"}, ""},
		"only the pinned one":      {map[int]string{1: "A"}, ""},
	} {
		if got := f.follows(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// The first three are pinned: one holding more of all of them has it, with
	// at least half and more than any other, when the rest is in one place.
	for at, want := range map[string]string{"BBBA": "B", "BBCA": "B", "BCDA": "A", "BBCCAA": "A", "BBBAAC": "B", "BBBAACC": "", "BBB": "", "BBBAAD--": "", "BBBA--": "", "BBBAA--": ""} {
		several, in := &carryFeature{held: []int{1, 2, 3}}, map[int]string{}
		for i, c := range at {
			several.pulls = append(several.pulls, i+1)
			if c != '-' {
				in[i+1] = string(c)
			}
		}
		if got := several.follows(in); got != want {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
	if got := (&carryFeature{pulls: []int{1}, held: []int{1}}).follows(map[int]string{1: "A"}); got != "" {
		t.Errorf("all pinned: %q", got)
	}
}

// A rebuilt feature whose pull requests are all pinned elsewhere goes.
func TestRebuildLeavesNoEmptyFeature(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"a": {1, 2, 3}, "b": {4}})
		f.pin(1, 2, 3)
		f.exec(`DELETE FROM feature_pull WHERE number=4`)
		f.pin(4)
		build(f, rebuiltAs{"A": {1, 2}, "B": {3}, "C": {4}})()
		f.wantNow(rebuiltAs{"A": {1, 2, 3}})
	})
}

// What no rebuilt feature can take is listed with why, and makes none.
func TestRebuildListsWhatItCannotCarry(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"a": {1, 2}, "b": {3}, "gone": {4}, "c": {5}})
		f.rename("a", "Exports")
		f.rename("b", "Smaller")
		f.rename("gone", "Gone")
		f.exec(`UPDATE feature SET area_override='area_x' WHERE id='gone'`)
		f.reject(5, "gone", false)
		f.reject(5, "never", false)
		f.pin(5)
		f.reject(5, "a", false)
		build(f, rebuiltAs{"A": {1, 2, 3}, "C": {5}})()
		f.wantNow(rebuiltAs{"A": {1, 2, 3}, "C": {5}})
		record, d := f.lastCarried()
		want := []notCarried{
			{What: "title", Feature: "b", Title: "Smaller", Value: "Smaller", Reason: tooLittle, Waiting: true},
			{What: "title", Feature: "gone", Title: "Gone", Value: "Gone", Reason: notRebuilt, Waiting: true},
			{What: "area", Feature: "gone", Title: "Gone", Value: "area_x", Reason: notRebuilt, Waiting: true},
			{What: "rejection", Feature: "gone", Title: "Gone", Item: "pull:5", Reason: notRebuilt},
			{What: "rejection", Feature: "never", Item: "pull:5", Reason: rejectGone},
		}
		if !slices.Equal(d.NotCarried, want) {
			t.Fatalf("not carried %+v", d.NotCarried)
		}
		if !strings.HasSuffix(record.Reason, "; 3 waiting for a later rebuild; 2 not carried") || !slices.Equal(f.liveRejections(), []string{"pull:5 not in A"}) {
			t.Fatalf("%q, %v", record.Reason, f.liveRejections())
		}
		// No link of the two leads to another's feature.
		if !f.resolved("b").Archived || !f.resolved("gone").Archived {
			t.Fatalf("b %+v, gone %+v", f.resolved("b"), f.resolved("gone"))
		}
	})
}

// An unpinned pull request the rebuild put where a person said it is not is
// placed again; a pinned one is not, and one waiting still waits.
func TestRebuildRetriesRejected(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"a": {1, 2}, "b": {3, 4}, "c": {5}, "gone": {6}, "d": {7}})
		f.reject(3, "a", false)
		f.exec(`UPDATE feature_rejection SET final_feature='b'`)
		f.reject(4, "a", false)
		f.exec(`UPDATE feature_rejection SET final_feature='b' WHERE item='4'`)
		f.reject(5, "a", true)
		f.reject(7, "gone", true)
		build(f, rebuiltAs{"A": {1, 2, 3}, "B": {4}, "C": {5}, "D": {7}})()
		want := []string{"pull:3 not in A retry", "pull:4 not in A but B", "pull:5 not in A retry", "pull:7 not in gone retry"}
		if got := f.liveRejections(); !slices.Equal(got, want) {
			t.Fatalf("rejections %v", got)
		}
		pending := f.pending()
		for _, n := range []int{3, 5, 7} {
			if !slices.Contains(pending, fmt.Sprintf("%s:%d", TriggerRetry, n)) {
				t.Fatalf("%d is not to be placed again: %v", n, pending)
			}
		}
		if slices.Contains(pending, TriggerRetry+":4") {
			t.Fatalf("pending %v", pending)
		}
		// Over another rebuild too.
		build(f, rebuiltAs{"A2": {1, 2}, "B2": {3, 4}, "C2": {5}, "D2": {7}})()
		want = []string{"pull:3 not in A2 retry", "pull:4 not in A2 but B2", "pull:5 not in A2 retry", "pull:7 not in gone retry"}
		if got := f.liveRejections(); !slices.Equal(got, want) {
			t.Fatalf("rejections after another rebuild %v", got)
		}
	})
}

// Two features a person held apart, or a pinned pull request and one, are
// not one rebuilt feature: the one with fewer pull requests in it is split
// off, with its pinned ones or else all it has there.
func TestRebuildKeepsFeaturesApart(t *testing.T) {
	pair := func(item, rejected string) func(f *featureFixture) {
		return func(f *featureFixture) {
			f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, login, at) VALUES (?,?,'feature',?,?,'paul',3)`, f.live(), repo, item, rejected)
		}
	}
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		for name, c := range map[string]struct {
			old    rebuiltAs
			pins   []int
			set    func(f *featureFixture)
			whole  string
			off    []int
			reject string
		}{
			"a pull request pinned in the larger":  {rebuiltAs{"a": {1, 2}, "b": {3, 4, 5}}, []int{3, 4}, func(f *featureFixture) { f.reject(3, "a", false) }, "b", []int{1, 2}, "pull:3 not in %s"},
			"a pull request pinned in the smaller": {rebuiltAs{"a": {1, 2, 5}, "b": {3, 4}}, []int{3}, func(f *featureFixture) { f.reject(3, "a", false) }, "a", []int{3}, "pull:3 not in N"},
			"an undone merge":                      {rebuiltAs{"a": {1, 2, 5}, "b": {3, 4}}, []int{3, 4}, pair("b", "a"), "a", []int{3, 4}, "feature:%s not in N"},
			"an undone split":                      {rebuiltAs{"a": {1, 2}, "b": {3, 4, 5}}, []int{3}, pair("a", "b"), "b", []int{1, 2}, "feature:%s not in N"},
			"both pinned":                          {rebuiltAs{"a": {1}, "b": {2, 3, 4, 5}}, []int{1, 2, 3}, pair("a", "b"), "b", []int{1}, "feature:%s not in N"},
			"one pinned and neither the most":      {rebuiltAs{"a": {1}, "b": {2}, "c": {3, 4, 5}}, []int{1}, pair("a", "b"), "c", []int{1}, "feature:%s not in N"},
			"neither pinned":                       {rebuiltAs{"a": {1, 2}, "b": {3, 4, 5}}, nil, pair("b", "a"), "b", []int{1, 2}, "feature:N not in %s"},
		} {
			t.Run(name, func(t *testing.T) {
				f := carryFixture(t, c.old)
				f.pin(c.pins...)
				c.set(f)
				build(f, rebuiltAs{"N": {1, 2, 3, 4, 5}})()
				off := f.in(c.off[0])
				left := slices.DeleteFunc([]int{1, 2, 3, 4, 5}, func(n int) bool { return slices.Contains(c.off, n) })
				f.wantNow(rebuiltAs{"N": left, off: c.off})
				want := strings.Replace(c.reject, "%s", off, 1)
				if got := f.liveRejections(); !slices.Equal(got, []string{want}) {
					t.Fatalf("rejections %v, want %s", got, want)
				}
				other := map[string]string{"a": "b", "b": "a", "c": "a"}[c.whole]
				if _, d := f.lastCarried(); len(d.NotCarried) != 0 || f.resolved(c.whole).ID != "N" || f.resolved(other).ID != off {
					t.Fatalf("detail %+v", d)
				}
			})
		}
	})
}

// Of two held apart that both land in a third's feature, neither with pinned
// pull requests, the smaller is split off, whichever the rejection names
// first.
func TestRebuildSplitsTheSmallerOff(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		for _, pair := range [][2]string{{"a", "b"}, {"b", "a"}} {
			f := carryFixture(t, rebuiltAs{"a": {1}, "b": {2, 3}, "c": {4, 5, 6}})
			f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, login, at) VALUES (?,?,'feature',?,?,'paul',3)`, f.live(), repo, pair[0], pair[1])
			build(f, rebuiltAs{"N": {1, 2, 3, 4, 5, 6}})()
			f.wantNow(rebuiltAs{"N": {2, 3, 4, 5, 6}, f.in(1): {1}})
		}
	})
}

// A title never moves to a feature that is little of its own, over
// rebuilds that group the same too, nor over a larger one's link.
func TestRebuildTitleStaysWithItsWork(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		t.Run("a pin in another feature", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"a": {1, 2, 3, 4, 5, 6}})
			f.pin(1)
			f.rename("a", "Exports")
			for _, v := range []string{"x", "y"} {
				build(f, rebuiltAs{v + "1": {1, 2, 20, 21, 22, 23}, v + "2": {3, 4, 30, 31, 32, 33}, v + "3": {5, 6, 40, 41, 42, 43}})()
				own := f.in(1)
				if title, _, _ := f.text(own); title != "Exports" || own == v+"1" || !slices.Equal(f.now()[own], []int{1}) || f.resolved("a").ID != own {
					t.Fatalf("%q in %v", title, f.now())
				}
				if title, _, _ := f.text(v + "1"); title != "Rebuilt "+v+"1" {
					t.Fatalf("%s is %q", v+"1", title)
				}
			}
		})
		t.Run("a small one in a larger", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"typo": {1}, "large": {2, 3, 4, 5, 6, 7, 8, 9}})
			f.rename("typo", "Fix typo")
			build(f, rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 7, 8, 9}})()
			if _, d := f.lastCarried(); len(d.NotCarried) != 1 || !d.NotCarried[0].Waiting || f.resolved("large").ID != "N" || !f.resolved("typo").Archived {
				t.Fatalf("detail %+v", d)
			}
		})
	})
}

// Text and an area no rebuilt feature can take wait for a later rebuild,
// told once, until they are carried or a person sets others.
func TestRebuildKeepsWhatWaits(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		setup := func(t *testing.T) (*featureFixture, string) {
			f := carryFixture(t, rebuiltAs{"a": {1, 2, 3}, "b": {4, 5}})
			area, err := f.store.CreateArea(context.Background(), repo, "paul", "Picked", "", []string{"picked"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			f.rename("a", "Larger")
			f.rename("b", "Smaller")
			f.setArea("b", area.ID)
			build(f, rebuiltAs{"AB": {1, 2, 3, 4, 5}})()
			if _, d := f.lastCarried(); len(d.NotCarried) != 2 || !d.NotCarried[0].Waiting || !d.NotCarried[1].Waiting {
				t.Fatalf("detail %+v", d)
			}
			return f, area.ID
		}
		check := func(t *testing.T, f *featureFixture, id, title, override string) {
			t.Helper()
			var gotTitle, gotOverride string
			if err := f.store.db.QueryRow(`SELECT title, area_override FROM feature WHERE id=?`, id).Scan(&gotTitle, &gotOverride); err != nil || gotTitle != title || gotOverride != override {
				t.Fatalf("%s is %q in %q (%v), want %q in %q", id, gotTitle, gotOverride, err, title, override)
			}
		}
		t.Run("carried later", func(t *testing.T) {
			f, area := setup(t)
			// Still one feature: nothing is told again.
			build(f, rebuiltAs{"AB2": {1, 2, 3, 4, 5}})()
			if _, d := f.lastCarried(); len(d.NotCarried) != 0 || len(d.Features) != 1 {
				t.Fatalf("detail %+v", d)
			}
			build(f, rebuiltAs{"A": {1, 2, 3}, "B": {4, 5}})()
			check(t, f, "A", "Larger", "")
			check(t, f, "B", "Smaller", area)
			if _, d := f.lastCarried(); len(d.Features) != 2 || d.Features[1].From != "b" || d.Features[1].Feature != "B" {
				t.Fatalf("detail %+v", d)
			}
			if f.resolved("b").ID != "B" {
				t.Fatalf("b is %+v", f.resolved("b"))
			}
			if n := f.count(`SELECT count(*) FROM feature WHERE waiting_json != '[]'`); n != 0 {
				t.Fatalf("%d still waiting", n)
			}
			// Carried once: given back, it does not return.
			f.setArea("B", "")
			build(f, rebuiltAs{"A3": {1, 2, 3}, "B3": {4, 5}})()
			check(t, f, "B3", "Smaller", "")
		})
		t.Run("replaced", func(t *testing.T) {
			f, area := setup(t)
			// The one with b's work has a title set since; its area waits on.
			f.rename("AB", "Newer")
			build(f, rebuiltAs{"A": {1, 2, 3}, "B": {4, 5}})()
			check(t, f, "A", "Newer", "")
			check(t, f, "B", "Rebuilt B", area)
			if _, d := f.lastCarried(); !slices.Equal(d.NotCarried, []notCarried{{What: "title", Feature: "b", Title: "Smaller", Value: "Smaller", Reason: replaced}}) {
				t.Fatalf("detail %+v", d)
			}
		})
		t.Run("an area on a feature with a title", func(t *testing.T) {
			f, area := setup(t)
			f.rename("AB", "Newer")
			build(f, rebuiltAs{"A": {1, 2}, "B": {3, 4, 5}})()
			check(t, f, "B", "Newer", area)
			if n := f.count(`SELECT count(*) FROM feature WHERE waiting_json != '[]'`); n != 0 || f.resolved("AB").ID != "B" {
				t.Fatalf("%d still waiting, AB is %+v", n, f.resolved("AB"))
			}
			var pinned string
			if err := f.store.db.QueryRow(`SELECT pinned_json FROM feature WHERE id='B'`).Scan(&pinned); err != nil || pinned != `["title"]` {
				t.Fatalf("pinned %s, %v", pinned, err)
			}
		})
		t.Run("one field lands and the other waits on", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"b": {1, 2, 3, 4, 5}})
			area, err := f.store.CreateArea(context.Background(), repo, "paul", "Picked", "", []string{"picked"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			f.rename("b", "Waiting")
			f.setArea("b", area.ID)
			build(f, rebuiltAs{"P": {1, 2, 10, 11, 12}, "Q": {3, 13, 14}, "R": {4, 15, 16}, "S": {5, 17, 18}})()
			// Set on one with less than half of b, so b's title waits on,
			// also where that title is.
			f.rename("P", "Newer")
			build(f, rebuiltAs{"B": {1, 2, 3, 4, 5, 10, 11, 12}})()
			check(t, f, "B", "Newer", area.ID)
			var waiting string
			if err := f.store.db.QueryRow(`SELECT waiting_json FROM feature WHERE id='b'`).Scan(&waiting); err != nil || waiting != `["title"]` {
				t.Fatalf("waiting %s, %v", waiting, err)
			}
			build(f, rebuiltAs{"P3": {1, 2, 10, 11, 12}, "B3": {3, 4, 5}})()
			check(t, f, "P3", "Newer", area.ID)
			check(t, f, "B3", "Waiting", "")
		})
		t.Run("a title set on one with less than half replaces nothing", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"b": {1, 2, 3, 4, 5}})
			f.rename("b", "Smaller")
			build(f, rebuiltAs{"P": {1, 2, 10, 11, 12}, "Q": {3, 13, 14}, "R": {4, 15, 16}, "S": {5, 17, 18}})()
			f.rename("P", "Newer")
			build(f, rebuiltAs{"B": {1, 2, 3, 4, 5}, "P2": {10, 11, 12}})()
			check(t, f, "B", "Smaller", "")
			check(t, f, "P2", "Newer", "")
		})
		t.Run("the newest first", func(t *testing.T) {
			large := []int{30, 31, 32, 33, 34, 35, 36, 37, 38, 39}
			f := carryFixture(t, rebuiltAs{"a": large, "b": {4, 5, 6, 7, 8}})
			f.rename("a", "Larger")
			f.rename("b", "Older")
			build(f, rebuiltAs{"AB": slices.Concat(large, []int{4, 5, 6}), "X": {7, 8, 20, 21, 22}})()
			f.rename("X", "Newer")
			build(f, rebuiltAs{"ABX": slices.Concat(large, []int{4, 5, 6, 7, 8, 20, 21, 22})})()
			if n := f.count(`SELECT count(*) FROM feature WHERE waiting_json = '["title"]' AND id IN ('b', 'X')`); n != 2 {
				t.Fatalf("%d of 2 waiting", n)
			}
			build(f, rebuiltAs{"A": large, "B": {4, 5, 6, 7, 8, 20, 21, 22}})()
			check(t, f, "A", "Larger", "")
			check(t, f, "B", "Newer", "")
		})
		t.Run("an undone area replaces nothing", func(t *testing.T) {
			f, area := setup(t)
			f.refresh()
			f.setArea("AB", area)
			f.mustRespond(f.changes()[0], Response{Action: ResponseUndo})
			build(f, rebuiltAs{"A": {1, 2, 3}, "B": {4, 5}})()
			check(t, f, "B", "Smaller", area)
		})
		t.Run("from a version with a later id", func(t *testing.T) {
			f, area := setup(t)
			f.exec(`UPDATE feature_version SET id=99 WHERE id=(SELECT version_id FROM feature WHERE id='b')`)
			f.exec(`UPDATE feature_pull SET version_id=99 WHERE version_id=(SELECT version_id FROM feature WHERE id='b')`)
			f.exec(`UPDATE feature SET version_id=99 WHERE id IN ('a', 'b')`)
			build(f, rebuiltAs{"A": {1, 2, 3}, "B": {4, 5}})()
			check(t, f, "B", "Smaller", area)
		})
	})
}

// What people set while the build runs is carried, and a build that does
// not end in a switch changes nothing.
func TestRebuildCarriesEditsDuringBuild(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		f := carryFixture(t, rebuiltAs{"a": {1, 2, 3}, "b": {4}})
		finish := build(f, rebuiltAs{"A": {1, 2}, "B": {3, 4}})
		f.rename("a", "Meanwhile")
		f.pin(3)
		f.exec(`UPDATE feature_pull SET feature_id='b' WHERE version_id=? AND number=2`, f.live())
		f.pin(2)
		f.wantNow(rebuiltAs{"a": {1, 3}, "b": {2, 4}})
		if len(f.carried()) != 0 || f.resolved("a").ID != "a" {
			t.Fatal("carried before the switch")
		}
		finish()
		a, b := f.in(3), f.in(2)
		if title, _, _ := f.text(a); title != "Meanwhile" || a == b || f.resolved("a").ID != a || f.resolved("b").ID != b {
			t.Fatalf("features %v, %q", f.now(), title)
		}
	})
}

// Two rebuilds in a row keep everything, and links and the responses on old
// records follow the feature.
func TestRebuildTwice(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		ctx := context.Background()
		f := carryFixture(t, rebuiltAs{"a": {1, 2}, "b": {3, 4}, "merged": {}})
		area, err := f.store.CreateArea(ctx, repo, "paul", "Picked", "", []string{"picked"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		other, err := f.store.CreateArea(ctx, repo, "paul", "Other", "", []string{"other"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		f.exec(`UPDATE feature SET merged_into='a' WHERE id='merged'`)
		f.setArea("a", area.ID)
		set := f.changes()[0]
		f.rename("a", "Exports")
		f.pin(1, 2, 4)
		f.exec(`DELETE FROM feature_pull WHERE number=4`)
		f.reject(3, "a", false)
		// The second leaves every pinned pull request out, and the third has
		// them again.
		build(f, rebuiltAs{"A": {1}, "B": {2, 3, 4}})()
		build(f, rebuiltAs{"C": {3, 4}})()
		build(f, rebuiltAs{"D": {1, 2}, "E": {3, 4}})()
		f.wantNow(rebuiltAs{"D": {1, 2}, "E": {3}})
		var title, override string
		if err := f.store.db.QueryRow(`SELECT title, area_override FROM feature WHERE id='D'`).Scan(&title, &override); err != nil || title != "Exports" || override != area.ID {
			t.Fatalf("%q in %q, %v", title, override, err)
		}
		if got := f.liveRejections(); !slices.Equal(got, []string{"pull:3 not in D"}) || !slices.Equal(f.livePins(), []int{1, 2, 4}) {
			t.Fatalf("rejections %v, pins %v", got, f.livePins())
		}
		for _, id := range []string{"a", "A", "merged"} {
			if r := f.resolved(id); r.ID != "D" || r.Archived {
				t.Fatalf("%s resolves to %+v", id, r)
			}
		}
		// Set again since, as the feature it is now: the old Undo is stale.
		f.refresh()
		f.setArea("D", other.ID)
		f.setArea("D", area.ID)
		if _, err := f.respond(set, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("an undo after a later change: %v", err)
		}
	})
}

// A response to a record of before a rebuild is on the features of now.
func TestRespondOverRebuild(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		t.Run("placement", func(t *testing.T) {
			for _, renamed := range []string{"neither", "one", "both"} {
				for _, action := range []string{ResponseKeep, ResponseWrong} {
					f := newFeatureFixture(t)
					widgets, sync := f.threePulls()
					if renamed != "neither" {
						f.rename(sync, "Syncing")
					}
					if renamed == "both" {
						f.rename(widgets, "Exports")
					}
					placed := f.entry(ChangePullPlaced, 3)
					build(f, rebuiltAs{"W": {1, 3}, "S": {2}})()
					f.mustRespond(placed, Response{Action: action, Retry: action == ResponseWrong})
					if action == ResponseKeep {
						if f.in(3) != "W" || !slices.Contains(f.livePins(), 3) {
							t.Fatalf("3 in %q, pins %v", f.in(3), f.livePins())
						}
					} else if got := f.liveRejections(); !slices.Equal(got, []string{"pull:3 not in W retry"}) {
						t.Fatalf("rejections %v", got)
					}
				}
			}
		})
		t.Run("placement that followed", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}, "other": {7, 8}})
			f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('moved', ?, ?, ?, 'model', '{"pull_request":4,"from":"other","to":"kept"}')`,
				repo, f.clock.now.UnixMilli(), ChangePullMoved)
			moved := AreaChange{ID: "moved", Kind: ChangePullMoved}
			f.mustRespond(moved, Response{Action: ResponseKeep})
			build(f, rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "O": {4, 7, 8}})()
			f.wantNow(rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 9}, "O": {7, 8}})
			f.mustRespond(moved, Response{Action: ResponseUndo})
			f.wantNow(rebuiltAs{"N": {1, 2, 3, 5, 6, 9}, "O": {4, 7, 8}})
			build(f, rebuiltAs{"N2": {1, 2, 3, 4, 5, 6, 9}, "O2": {7, 8}})()
			f.wantNow(rebuiltAs{"N2": {1, 2, 3, 5, 6, 9}, "O2": {4, 7, 8}})
		})
		t.Run("other answers to a placement that followed", func(t *testing.T) {
			for _, r := range []Response{{Action: ResponseKeep}, {Action: ResponseMove, Target: "O"}, {Action: ResponseWrong, Target: "O"}} {
				f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}, "other": {7, 8}})
				f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('moved', ?, ?, ?, 'model', '{"pull_request":5,"from":"other","to":"kept"}')`,
					repo, f.clock.now.UnixMilli(), ChangePullMoved)
				f.pin(4)
				build(f, rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 9}, "O": {7, 8}})()
				f.mustRespond(AreaChange{ID: "moved", Kind: ChangePullMoved}, r)
				want, rejected := cmp.Or(r.Target, "N"), []string{}
				if r.Action == ResponseWrong {
					rejected = []string{"pull:5 not in N but O"}
				}
				if f.in(5) != want || !slices.Equal(f.livePins(), []int{4, 5}) || !slices.Equal(f.liveRejections(), rejected) {
					t.Fatalf("%s: 5 in %s, pins %v, rejections %v", r.Action, f.in(5), f.livePins(), f.liveRejections())
				}
			}
		})
		t.Run("placement in a feature merged before", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"from": {}, "into": {1}, "to": {2, 3}})
			f.exec(`UPDATE feature SET merged_into='into' WHERE id='from'`)
			f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('moved', ?, ?, ?, 'model', '{"pull_request":3,"from":"from","to":"to"}')`,
				repo, f.clock.now.UnixMilli(), ChangePullMoved)
			build(f, rebuiltAs{"I": {1}, "T": {2, 3}})()
			f.mustRespond(AreaChange{ID: "moved", Kind: ChangePullMoved}, Response{Action: ResponseUndo})
			f.wantNow(rebuiltAs{"I": {1, 3}, "T": {2}})
		})
		t.Run("wrong in a feature merged before", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"to": {}, "into": {1, 3}})
			f.exec(`UPDATE feature SET merged_into='into' WHERE id='to'`)
			f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('placed', ?, ?, ?, 'model', '{"pull_request":3,"from":"","to":"to"}')`,
				repo, f.clock.now.UnixMilli(), ChangePullPlaced)
			build(f, rebuiltAs{"I": {1, 3}})()
			f.mustRespond(AreaChange{ID: "placed", Kind: ChangePullPlaced}, Response{Action: ResponseWrong, Retry: true})
			if got := f.liveRejections(); !slices.Equal(got, []string{"pull:3 not in I retry"}) {
				t.Fatalf("rejections %v", got)
			}
		})
		t.Run("set area", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"a": {1}})
			area, err := f.store.CreateArea(context.Background(), repo, "paul", "Picked", "", []string{"picked"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			f.setArea("a", area.ID)
			set := f.changes()[0]
			build(f, rebuiltAs{"A": {1}})()
			f.refresh()
			f.mustRespond(set, Response{Action: ResponseUndo})
			if got := f.override("A"); got != "" {
				t.Fatalf("still set to %s", got)
			}
		})
		t.Run("set area of one that followed", func(t *testing.T) {
			f := carryFixture(t, rebuiltAs{"large": {1, 2, 3, 9}, "kept": {4, 5, 6}})
			area, err := f.store.CreateArea(context.Background(), repo, "paul", "Picked", "", []string{"picked"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			f.pin(4)
			f.setArea("kept", area.ID)
			f.setArea("kept", "")
			back := f.changes()[0]
			build(f, rebuiltAs{"N": {1, 2, 3, 4, 5, 6, 9}})()
			if _, err := f.respond(back, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) || !strings.Contains(err.Error(), "merged into another") || f.override("N") != "" {
				t.Fatalf("undo: %v, N set to %q", err, f.override("N"))
			}
		})
		t.Run("moved by code", func(t *testing.T) {
			f, ids, moved := movedByCode(t)
			f.rename("review", "Reviews")
			var numbers []int
			for id, feature := range f.now() {
				if id == "review" {
					numbers = feature
				}
			}
			build(f, rebuiltAs{"R": numbers})()
			// The build reads the same paths.
			f.exec(`UPDATE feature_pull SET assigned_paths_json=(SELECT o.assigned_paths_json FROM feature_pull o WHERE o.number=feature_pull.number AND o.version_id!=feature_pull.version_id) WHERE version_id=?`, f.live())
			f.refresh()
			f.mustRespond(moved, Response{Action: ResponseKeep})
			if got := f.override("R"); got != ids["Tools"] {
				t.Fatalf("set to %q", got)
			}
		})
	})
}

// The API opens a link of before a rebuild on the feature of now.
func TestRebuildKeepsLinks(t *testing.T) {
	f := newTimelineFixture(t)
	f.rename("F1", "Kept name")
	legacyBuild(f.featureFixture, rebuiltAs{"N": {1, 2}})()
	for _, id := range []string{"F1", "F3"} {
		var answer struct {
			Feature struct{ ID, Title string }
		}
		f.get("/api/timeline/features/"+id, nil, &answer)
		if answer.Feature.ID != "N" || answer.Feature.Title != "Kept name" {
			t.Fatalf("%s: %+v", id, answer)
		}
	}
}

// Without a rebuild too, a response is on the feature the pull request's was
// merged into.
func TestRespondPlacementOverMerge(t *testing.T) {
	setup := func(t *testing.T, from, to string) *featureFixture {
		f := carryFixture(t, rebuiltAs{"x": {}, "y": {1}, "z": {2}})
		f.exec(`UPDATE feature SET merged_into='y' WHERE id='x'`)
		f.pull(3, "Third", t0, "h3", nil)
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,3,?,'assigner',0)`, f.live(), repo, strings.Replace(to, "x", "y", 1))
		f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('moved', ?, ?, ?, 'model', ?)`,
			repo, f.clock.now.UnixMilli(), ChangePullMoved, `{"pull_request":3,"from":"`+from+`","to":"`+to+`"}`)
		return f
	}
	moved := AreaChange{ID: "moved", Kind: ChangePullMoved}
	t.Run("undo", func(t *testing.T) {
		f := setup(t, "x", "z")
		f.mustRespond(moved, Response{Action: ResponseUndo})
		if f.in(3) != "y" {
			t.Fatalf("3 in %q", f.in(3))
		}
	})
	t.Run("undo of a move within the merged feature", func(t *testing.T) {
		f := setup(t, "x", "y")
		if _, err := f.respond(moved, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("undo: %v", err)
		}
	})
	t.Run("wrong", func(t *testing.T) {
		f := setup(t, "z", "x")
		f.mustRespond(moved, Response{Action: ResponseWrong, Retry: true})
		if got := f.liveRejections(); !slices.Equal(got, []string{"pull:3 not in y retry"}) || f.in(3) != "" {
			t.Fatalf("rejections %v, 3 in %q", got, f.in(3))
		}
	})
}

// A rejection of a feature merged into another is of that one's rebuilt
// feature, and a pull request the build skipped is settled no more once
// its pin places it.
func TestRebuildFollowsMergesAndSettlesAgain(t *testing.T) {
	f := carryFixture(t, rebuiltAs{"merged": {}, "a": {1, 2}, "b": {3, 4}})
	f.exec(`UPDATE feature SET merged_into='a' WHERE id='merged'`)
	f.reject(3, "merged", false)
	f.pin(4)
	finish := legacyBuild(f, rebuiltAs{"A": {1, 2}, "B": {3}})
	f.exec(`INSERT INTO feature_settle(version_id, repository, kind, item, trigger_key, outcome) SELECT id, ?, 'pull', '4', 'h4', 'settled' FROM feature_version WHERE state='building'`, repo)
	finish()
	f.wantNow(rebuiltAs{"A": {1, 2}, "B": {3, 4}})
	if got := f.liveRejections(); !slices.Equal(got, []string{"pull:3 not in A"}) {
		t.Fatalf("rejections %v", got)
	}
	if n := f.count(`SELECT count(*) FROM feature_settle WHERE item='4'`); n != 0 {
		t.Fatal("still settled")
	}
}

// A whole build through the backend carries over what people set.
func TestFullBuildCarriesOver(t *testing.T) {
	f := newFeatureFixture(t)
	f.history(30)
	var inputs []string
	f.backend.assign = pickTitle(&inputs, "Live")
	f.backend.batch = func(user string) (string, error) { return batchReply(t, user, ""), nil }
	if first := f.build(BuildOptions{}); !first.Current {
		t.Fatalf("report %+v", first)
	}
	last := f.in(30)
	f.rename(last, "Set by hand")
	f.pin(1)
	old := f.in(1)
	f.exec(`UPDATE feature_pull SET feature_id=? WHERE version_id=? AND number=1`, last, f.live())
	f.rename(old, "The first ones")
	if second := f.build(BuildOptions{}); !second.Current {
		t.Fatalf("report %+v", second)
	}
	for id, want := range map[string]string{last: "Set by hand", old: "The first ones"} {
		r := f.resolved(id)
		if title, _, _ := f.text(r.ID); r.ID == id || r.Archived || title != want {
			t.Fatalf("%s is now %+v, %q", id, r, title)
		}
	}
	if f.in(1) != f.resolved(last).ID || !slices.Equal(f.livePins(), []int{1}) {
		t.Fatalf("1 in %s, pins %v", f.in(1), f.livePins())
	}
	if _, d := f.lastCarried(); len(d.Features) != 2 || len(d.NotCarried) != 0 {
		t.Fatalf("detail %+v", d)
	}
}

// The queries following features over rebuilds use their indexes.
func TestCarriedQueriesUseIndexes(t *testing.T) {
	f := newFeatureFixture(t)
	for query, c := range map[string]struct {
		args []any
		want []string
	}{
		carriedToQuery:    {[]any{"a"}, []string{"feature_carried_from"}},
		areaSetSinceQuery: {[]any{repo, 0, "c", "a", ChangeUndone}, []string{"feature_carried_from", "feature_area_change_responds_to"}},
	} {
		plan, err := collect(func(rows *sql.Rows) (string, error) {
			var id, parent, unused int
			var detail string
			return detail, rows.Scan(&id, &parent, &unused, &detail)
		})(f.store.db.Query("EXPLAIN QUERY PLAN "+query, c.args...))
		if err != nil {
			t.Fatal(err)
		}
		for _, index := range c.want {
			if !strings.Contains(strings.Join(plan, "\n"), index) {
				t.Fatalf("%s is not used:\n%s", index, strings.Join(plan, "\n"))
			}
		}
	}
}

// A link to a feature of before a rebuild says it is the same one made
// again, unless it was merged into another before or since.
func TestRebuiltLink(t *testing.T) {
	f := carryFixture(t, rebuiltAs{"a": {1}, "b": {2}, "merged": {}})
	f.exec(`UPDATE feature SET merged_into='a' WHERE id='merged'`)
	legacyBuild(f, rebuiltAs{"A": {1}, "B": {2}})()
	f.exec(`UPDATE feature SET merged_into='A' WHERE id='B'`)
	for id, rebuilt := range map[string]bool{"a": true, "A": false, "b": false, "B": false, "merged": false} {
		if r := f.resolved(id); r.ID != "A" || r.Rebuilt != rebuilt || r.Archived {
			t.Fatalf("%s resolves to %+v", id, r)
		}
	}
	// The API says so of the first, and says nothing of the others.
	for id, rebuilt := range map[string]bool{"a": true, "A": false, "B": false, "b": false} {
		var answer map[string]any
		if err := json.Unmarshal(f.timelineOf(repo)("GET", "/features/"+id, "", 200), &answer); err != nil {
			t.Fatal(err)
		}
		if got, said := answer["rebuilt"]; said != rebuilt || (rebuilt && got != true) || answer["feature"].(map[string]any)["id"] != "A" {
			t.Fatalf("%s answers rebuilt %v (%v), feature %v", id, got, said, answer["feature"])
		}
	}
	legacyBuild(f, rebuiltAs{"C": {1, 2}})()
	if r := f.resolved("a"); r.ID != "C" || !r.Rebuilt {
		t.Fatalf("over two rebuilds %+v", r)
	}
}

// The record names the features of its rejections.
func TestCarriedRejectionTitles(t *testing.T) {
	f := carryFixture(t, rebuiltAs{"a": {1}, "b": {2}, "c": {3}, "gone": {4}})
	f.rename("a", "Exports")
	f.reject(2, "a", false)
	f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, login, at) VALUES (?,?,'feature','a','b','paul',3), (?,?,'feature','gone','c','paul',3)`, f.live(), repo, f.live(), repo)
	legacyBuild(f, rebuiltAs{"A": {1}, "B": {2}, "C": {3}})()
	_, d := f.lastCarried()
	if want := []carriedRejection{{Kind: kindPull, Item: "2", Rejected: "A", Title: "Exports"},
		{Kind: kindFeature, Item: "A", ItemTitle: "Exports", Rejected: "B", Title: "Rebuilt B"}}; !slices.Equal(d.Rejections, want) {
		t.Fatalf("rejections %+v", d.Rejections)
	}
	if want := []notCarried{{What: "rejection", Feature: "c", Title: "Feature c", Item: "feature:gone", ItemTitle: "Feature gone", Reason: notRebuilt}}; !slices.Equal(d.NotCarried, want) {
		t.Fatalf("not carried %+v", d.NotCarried)
	}
}

// An unsure placement leaves the Unsure filter with the version it was made
// in, since the rebuild placed its pull request again, whichever feature
// that is in. Under All it keeps why and takes every answer, on the features
// of now, the one its checks favoured too, and its decisions follow.
func TestUnsureOverRebuild(t *testing.T) {
	onBothBuilds(t, func(t *testing.T, build startBuild) {
		for name, c := range map[string]struct {
			response Response
			// in is where the pull request and its decision go, "" for none.
			in string
		}{
			"keep":   {Response{Action: ResponseKeep}, "S"},
			"undo":   {Response{Action: ResponseUndo}, ""},
			"move":   {Response{Action: ResponseMove, Target: "favoured"}, "W"},
			"put in": {Response{Action: ResponseWrong, Target: "favoured"}, "W"},
			"retry":  {Response{Action: ResponseWrong, Retry: true}, ""},
		} {
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				f := newFeatureFixture(t)
				widgets, sync := f.threePulls()
				f.exec(`UPDATE feature_pull SET assigned_paths_json='["a","b","c"]' WHERE number=3`)
				area, err := f.store.CreateArea(ctx, repo, "paul", "App", "", []string{"other"}, "", "")
				if err != nil {
					t.Fatal(err)
				}
				var inputs []string
				f.pull(4, "Export again", t0.Add(4*60e9), "h4", []string{"a", "b", "c"})
				f.backend.assign = pickTitle(&inputs, "Widget sync")
				f.link(4, "a")
				f.assign(FeatureOptions{})
				placed := f.entry(ChangePullPlaced, 4)
				var checks struct{ Favoured string }
				if err := json.Unmarshal(placed.Detail, &checks); err != nil || !placed.Unsure || f.featureOf(4) != sync || checks.Favoured != widgets {
					t.Fatalf("placed %+v, %v", placed, err)
				}
				f.listsUnsure("before", placed.ID)
				// Set by hand, so a rebuild has something to carry.
				f.setArea(sync, area.ID)
				build(f, rebuiltAs{"W": f.now()[widgets], "S": f.now()[sync]})()
				f.refresh()
				f.place()
				f.listsUnsure("rebuilt")
				if r := f.resolved(checks.Favoured); r.ID != "W" || !r.Rebuilt {
					t.Fatalf("the favoured feature is %+v", r)
				}
				if c.response.Target == "favoured" {
					c.response.Target = f.resolved(checks.Favoured).ID
				}
				body, _ := json.Marshal(c.response)
				f.timelineOf(repo)("POST", "/areas/changes/"+placed.ID+"/respond", string(body), 200)
				if got := f.in(4); got != c.in || f.placement("d-s1").FeatureID != c.in {
					t.Fatalf("the pull request is in %q, its decision in %q, want %q", got, f.placement("d-s1").FeatureID, c.in)
				}
				if all := f.entry(ChangePullPlaced, 4); all.ID != placed.ID || !all.Unsure || len(all.Responses) != 1 {
					t.Fatalf("under All: %+v", all)
				}
				f.wantHome("S", area.ID, true)
				f.listsUnsure("answered")
				if n := f.place(); n != 0 {
					t.Fatalf("the next pass placed %d more", n)
				}
			})
		}
	})
}

// A pull request pinned elsewhere than the rebuild put it is moved by the
// switch, and its decision is there at once.
func TestBuildPlacesWhatItCarries(t *testing.T) {
	f := newFeatureFixture(t)
	f.history(30)
	var inputs []string
	f.backend.assign = pickTitle(&inputs, "Live")
	f.backend.batch = func(user string) (string, error) { return batchReply(t, user, ""), nil }
	f.build(BuildOptions{})
	f.link(1, "p1.go")
	last := f.in(30)
	f.rename(last, "Set by hand")
	f.pin(1)
	f.exec(`UPDATE feature_pull SET feature_id=? WHERE version_id=? AND number=1`, last, f.live())
	f.build(BuildOptions{})
	if in := f.in(1); in != f.resolved(last).ID || f.placement("d-s1").FeatureID != in {
		t.Fatalf("1 is in %s, its decision in %q", in, f.placement("d-s1").FeatureID)
	}
	if n := f.place(); n != 0 {
		t.Fatalf("the next pass placed %d more", n)
	}
}

// An adaptive build's switch does too.
func TestAdaptiveBuildPlacesWhatItCarries(t *testing.T) {
	f, dir, _ := adaptiveFixture(t)
	ctx := context.Background()
	for n := 1; n <= 3; n++ {
		f.pull(n, fmt.Sprint("PR ", n), f.clock.now.Add(-time.Duration(n)*time.Hour), fmt.Sprint("h", n), []string{"src/search/a.go"})
	}
	f.link(1, "src/search/a.go")
	if _, err := featureVersion(ctx, f.store.db, repo, VersionCurrent, true, f.clock.now); err != nil {
		t.Fatal(err)
	}
	f.feature(f.live(), "kept", 1)
	f.feature(f.live(), "other", 2, 3)
	f.pin(1)
	calls := 0
	f.backend.task = func(agent.Request) (agent.Result, error) {
		if calls++; calls == 1 {
			return adaptiveTaskReply(t, adaptive.Reply{Action: "catalog", Since: f.clock.now.AddDate(0, -5, 0).Format(time.DateOnly)}), nil
		}
		// All three in one feature, which continues the other.
		reply := adaptive.Reply{Action: "finish", Selected: []int{1, 2, 3}, Scopes: []adaptive.Scope{widgetScope()}}
		for _, n := range reply.Selected {
			reply.Assignments = append(reply.Assignments, adaptive.Assignment{Number: n, Scope: "widgets", Reason: "r"})
		}
		return adaptiveTaskReply(t, reply), nil
	}
	if report, err := f.worker.Build(ctx, repo, dir, BuildOptions{Adaptive: true}); err != nil || !report.Current {
		t.Fatalf("%+v, %v", report, err)
	}
	if in := f.in(1); in != f.resolved("kept").ID || in == f.in(2) || f.placement("d-s1").FeatureID != in {
		t.Fatalf("1 is in %s and 2 in %s, its decision in %q", in, f.in(2), f.placement("d-s1").FeatureID)
	}
	if n := f.place(); n != 0 {
		t.Fatalf("the next pass placed %d more", n)
	}
}
