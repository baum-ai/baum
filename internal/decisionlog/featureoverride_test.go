package decisionlog

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// grow adds a pull request touching the paths to the feature and derives
// the areas again, as a pass does.
func (f *featureFixture) grow(feature string, number int, paths ...string) {
	f.t.Helper()
	f.late(feature, number, paths...)
	f.refresh()
}

// late adds a pull request touching the paths to the feature, its
// footprint derived and its areas not yet.
func (f *featureFixture) late(feature string, number int, paths ...string) {
	f.t.Helper()
	list, _ := json.Marshal(paths)
	f.pull(number, fmt.Sprintf("More %d", number), t0, fmt.Sprintf("h%d", number), nil)
	f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json) VALUES (?,?,?,?,'assigner',0,?)`,
		f.live(), repo, number, feature, string(list))
	f.footprints()
}

func (f *featureFixture) refresh() {
	f.t.Helper()
	f.footprints()
	if _, err := f.store.RefreshAreaMembers(context.Background(), repo); err != nil {
		f.t.Fatal(err)
	}
}

func (f *featureFixture) setArea(feature, area string) {
	f.t.Helper()
	if set, err := f.store.SetFeatureArea(context.Background(), feature, "paul", area); err != nil || !set {
		f.t.Fatalf("set %s to %q: %v, %v", feature, area, set, err)
	}
}

// override is the area set for the feature as stored.
func (f *featureFixture) override(feature string) string {
	f.t.Helper()
	var area string
	if err := f.store.db.QueryRow(`SELECT area_override FROM feature WHERE id=?`, feature).Scan(&area); err != nil {
		f.t.Fatal(err)
	}
	return area
}

// mark is the newest record's id, for movesSince.
func (f *featureFixture) mark() string {
	f.t.Helper()
	if c := f.changes(); len(c) > 0 {
		return c[0].ID
	}
	return ""
}

// movesSince are the kinds of the code's records after mark that say the
// feature moved, newest first.
func (f *featureFixture) movesSince(mark, feature string) []string {
	f.t.Helper()
	kinds := []string{}
	for _, c := range f.changes() {
		if c.ID > mark && c.Actor == ActorCode && strings.Contains(string(c.Detail), `"feature":"`+feature+`"`) {
			kinds = append(kinds, c.Kind)
		}
	}
	return kinds
}

func (f *featureFixture) wantMoves(mark, feature string, want ...string) {
	f.t.Helper()
	if got := f.movesSince(mark, feature); !slices.Equal(got, want) {
		f.t.Fatalf("%s moved %v, want %v", feature, got, want)
	}
}

func (f *featureFixture) wantHome(feature, area string, byPerson bool) {
	f.t.Helper()
	h, err := f.store.featureHome(context.Background(), feature)
	if err != nil || h != (featureHome{AreaID: area, SetByPerson: byPerson}) {
		f.t.Fatalf("%s is in %+v (%v), want %q, by a person %v", feature, h, err, area, byPerson)
	}
}

func settingOf(t *testing.T, c AreaChange) areaSetting {
	t.Helper()
	var d areaSetting
	if err := json.Unmarshal(c.Detail, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// A feature put in an area by hand stays there when new pull requests move
// its code, with no record of a move; given back, it goes where its code is.
func TestSetFeatureAreaHolds(t *testing.T) {
	f, ids := nestedSetup(t)
	mark := f.mark()
	f.setArea("review", ids["Panel"])
	f.wantHome("review", ids["Panel"], true)
	set := f.changes()[0]
	if set.Kind != ChangeFeatureAreaSet || set.Actor != ActorPerson || set.Login != "paul" || set.Area != ids["Panel"] || set.Reason != "Put Feature review in Panel" {
		t.Fatalf("record %+v", set)
	}
	if d := settingOf(t, set); d != (areaSetting{Feature: "review", Title: "Feature review", Override: ids["Panel"], From: ids["Reviews"], To: ids["Panel"]}) {
		t.Fatalf("detail %+v", d)
	}
	f.grow("review", 50, "tools/a.go")
	f.grow("review", 51, "tools/b.go")
	f.grow("review", 52, "tools/c.go")
	f.wantHome("review", ids["Panel"], true)
	// One whose areas are not derived yet, as it is given back.
	f.late("review", 59, "tools/late.go")
	f.wantMoves(mark, "review")
	// The same area again is no change.
	records := len(f.changes())
	if again, err := f.store.SetFeatureArea(context.Background(), "review", "paul", ids["Panel"]); err != nil || again || len(f.changes()) != records {
		t.Fatalf("again %v, %v", again, err)
	}
	f.setArea("review", "")
	f.wantHome("review", ids["Tools"], false)
	cleared := f.changes()[0]
	if d := settingOf(t, cleared); cleared.Kind != ChangeFeatureAreaSet || cleared.Area != "" || d.Previous != ids["Panel"] || d.Override != "" || d.To != ids["Tools"] ||
		cleared.Reason != "Put Feature review back in the area of its code" {
		t.Fatalf("record %+v, detail %+v", cleared, d)
	}
	f.wantMoves(mark, "review")
	// Its code moves it again from here on, and says so.
	for n := 53; n < 58; n++ {
		f.grow("review", n, fmt.Sprintf("app/inbox/%d.go", n))
	}
	f.wantHome("review", ids["Inbox"], false)
	f.wantMoves(mark, "review", ChangeFeatureMoved)
}

// Undo of a set area sets back the one before, a person's or the code's,
// and is refused once the area changed since or the feature was merged.
func TestUndoFeatureArea(t *testing.T) {
	f, ids := nestedSetup(t)
	mark := f.mark()
	f.setArea("review", ids["Panel"])
	first := f.changes()[0]
	f.setArea("review", ids["Tools"])
	second := f.changes()[0]
	for _, r := range []Response{{Action: ResponseMove, Target: ids["App"]}, {Action: ResponseWrong, Target: ids["App"]}} {
		if _, err := f.respond(second, r); !errors.Is(err, ErrResponse) {
			t.Fatalf("%s: %v", r.Action, err)
		}
	}
	if _, err := f.respond(first, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("a stale undo: %v", err)
	}
	f.wantHome("review", ids["Tools"], true)
	f.mustRespond(second, Response{Action: ResponseUndo})
	f.wantHome("review", ids["Panel"], true)
	if r := f.response(second, ChangeUndone); r.Reason != "Undid: set the area of Feature review back to Panel" || settingOf(t, r).Override != ids["Panel"] {
		t.Fatalf("response %+v", r)
	}
	if _, err := f.respond(second, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("a second undo: %v", err)
	}
	// The second undone, the first stands again and is undone too, once.
	f.mustRespond(first, Response{Action: ResponseUndo})
	f.wantHome("review", ids["Reviews"], false)
	for _, c := range []AreaChange{first, second} {
		if _, err := f.respond(c, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("a second undo: %v", err)
		}
	}
	// Nor when a rebuild put the area back since, which writes no record:
	// its own undo counts, as one of a later record does not.
	f.exec(`UPDATE feature SET area_override=? WHERE id='review'`, ids["Panel"])
	if _, err := f.respond(first, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("a second undo with the area back: %v", err)
	}
	f.setArea("review", "")
	// Set to the same area again since, it is not.
	f.setArea("review", ids["Panel"])
	first = f.changes()[0]
	f.setArea("review", ids["Tools"])
	f.setArea("review", ids["Panel"])
	if _, err := f.respond(first, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("an undo once the same area was set again: %v", err)
	}
	f.setArea("review", "")
	f.setArea("review", ids["Tools"])
	if _, err := f.respond(second, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("an undo once the same area was set again: %v", err)
	}
	// Keep and another feature's setting are no change of it.
	again := f.changes()[0]
	f.mustRespond(again, Response{Action: ResponseKeep})
	f.setArea("app", ids["Tools"])
	f.mustRespond(again, Response{Action: ResponseUndo})
	f.wantHome("review", ids["Reviews"], false)
	f.setArea("review", ids["Panel"])
	if _, err := f.respond(again, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("a second undo: %v", err)
	}
	f.setArea("review", "")
	// Clearing is undone too.
	f.setArea("review", ids["Panel"])
	f.setArea("review", "")
	f.mustRespond(f.changes()[0], Response{Action: ResponseUndo})
	f.wantHome("review", ids["Panel"], true)
	f.wantMoves(mark, "review")
	f.exec(`UPDATE feature SET merged_into='app' WHERE id='review'`)
	if _, err := f.respond(f.entry(ChangeFeatureAreaSet, 0), Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo on a merged feature: %v", err)
	}
}

// Undo puts a feature whose code is even between two areas back in the one
// it was in.
func TestUndoFeatureAreaTie(t *testing.T) {
	for _, first := range []string{"app/inbox", "tools"} {
		f, ids := nestedSetup(t)
		home := map[string]string{"app/inbox": "Inbox", "tools": "Tools"}[first]
		f.feature(f.live(), "even")
		f.grow("even", 60, first+"/even.go")
		f.grow("even", 61, map[string]string{"app/inbox": "tools", "tools": "app/inbox"}[first]+"/even.go")
		f.wantHome("even", ids[home], false)
		f.setArea("even", ids["Panel"])
		f.mustRespond(f.changes()[0], Response{Action: ResponseUndo})
		f.wantHome("even", ids[home], false)
	}
}

// movedByCode is review moved from Reviews to Tools by a pull request, and
// the record.
func movedByCode(t *testing.T) (*featureFixture, map[string]string, AreaChange) {
	t.Helper()
	f, ids := nestedSetup(t)
	f.grow("review", 50, "tools/a.go")
	f.grow("review", 51, "tools/b.go")
	f.wantHome("review", ids["Tools"], false)
	return f, ids, f.entry(ChangeFeatureMoved, 0)
}

// Keep on a move the code made sets the area it moved to, followed over a
// merge of that area, while the feature is there; Move sets the one picked.
func TestRespondFeatureMoved(t *testing.T) {
	back := func(f *featureFixture) {
		for n := 70; n < 76; n++ {
			f.grow("review", n, fmt.Sprintf("app/reviews/%d.go", n))
		}
	}
	t.Run("keep", func(t *testing.T) {
		f, ids, moved := movedByCode(t)
		f.mustRespond(moved, Response{Action: ResponseKeep})
		f.wantHome("review", ids["Tools"], true)
		if r := f.response(moved, ChangeKept); r.Reason != "Kept Feature review in Tools" || settingOf(t, r).Override != ids["Tools"] {
			t.Fatalf("response %+v", r)
		}
		back(f)
		f.wantHome("review", ids["Tools"], true)
	})
	t.Run("keep after the area was merged", func(t *testing.T) {
		f, ids, moved := movedByCode(t)
		if err := f.store.MergeArea(context.Background(), ids["Tools"], ids["Inbox"], "paul", ""); err != nil {
			t.Fatal(err)
		}
		f.mustRespond(moved, Response{Action: ResponseKeep})
		f.wantHome("review", ids["Inbox"], true)
	})
	t.Run("stale keep", func(t *testing.T) {
		f, ids, moved := movedByCode(t)
		back(f)
		if _, err := f.respond(moved, Response{Action: ResponseKeep}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("keep: %v", err)
		}
		f.wantHome("review", ids["Reviews"], false)
	})
	t.Run("keep in no area only records", func(t *testing.T) {
		f, ids, _ := movedByCode(t)
		f.exec(`INSERT INTO feature_area_change(id, repository, at, kind, actor, detail_json) VALUES ('out', ?, ?, ?, ?, ?)`, repo, f.clock.now.UnixMilli(),
			ChangeFeatureMoved, ActorCode, `{"feature":"lib","from":"`+ids["Tools"]+`","to":""}`)
		f.mustRespond(AreaChange{ID: "out", Kind: ChangeFeatureMoved}, Response{Action: ResponseKeep})
		f.wantHome("lib", "", false)
	})
	t.Run("move", func(t *testing.T) {
		f, ids, moved := movedByCode(t)
		for _, r := range []Response{{Action: ResponseMove}, {Action: ResponseMove, Target: "nope"}, {Action: ResponseUndo}, {Action: ResponseWrong, Target: ids["App"]}} {
			if _, err := f.respond(moved, r); !errors.Is(err, ErrResponse) {
				t.Fatalf("%+v: %v", r, err)
			}
		}
		f.mustRespond(moved, Response{Action: ResponseMove, Target: ids["Panel"]})
		f.wantHome("review", ids["Panel"], true)
		if r := f.response(moved, ChangeMoved); r.Reason != "Put Feature review in Panel" || settingOf(t, r).From != ids["Tools"] {
			t.Fatalf("response %+v", r)
		}
		f.wantMoves(moved.ID, "review")
	})
	t.Run("the feature was merged", func(t *testing.T) {
		for _, r := range []Response{{Action: ResponseKeep}, {Action: ResponseMove, Target: "Panel"}} {
			f, ids, moved := movedByCode(t)
			f.exec(`UPDATE feature_pull SET feature_id='tool1' WHERE feature_id='review'`)
			f.exec(`UPDATE feature SET merged_into='tool1' WHERE id='review'`)
			f.refresh()
			home := cmp.Or(r.Target, "Tools")
			r.Target = ids[r.Target]
			f.mustRespond(moved, r)
			f.wantHome("tool1", ids[home], true)
			if f.override("review") != "" {
				t.Fatalf("set on the merged feature: %s", f.override("review"))
			}
		}
	})
	t.Run("gone", func(t *testing.T) {
		f, ids, moved := movedByCode(t)
		f.exec(`UPDATE feature_version SET state='retired'`)
		if _, err := f.respond(moved, Response{Action: ResponseMove, Target: ids["Panel"]}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("move: %v", err)
		}
	})
}

// A set area that is retired leaves the feature to its code until it is
// restored; one merged into another is that one, over several merges, and
// itself again once restored. Each is told as a change of the map, never as
// the pull requests'.
func TestSetAreaFollowsTheMap(t *testing.T) {
	ctx := context.Background()
	f, ids := nestedSetup(t)
	mark := f.mark()
	f.setArea("review", ids["Panel"])
	// New pull requests whose areas are not derived yet when the map changes.
	f.late("review", 80, "app/reviews/late.go")
	if err := f.store.RetireArea(ctx, ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.wantHome("review", ids["Reviews"], false)
	f.wantMoves(mark, "review", ChangeFeaturesFollowed)
	if _, err := f.store.SetFeatureArea(ctx, "app", "paul", ids["Panel"]); !errors.Is(err, ErrFeatureEdit) {
		t.Fatalf("a retired area: %v", err)
	}
	// Left to its code, its pull requests move it, and say so.
	f.grow("review", 81, "tools/a.go", "tools/b.go")
	f.grow("review", 82, "tools/c.go")
	f.grow("review", 83, "tools/d.go")
	f.wantHome("review", ids["Tools"], false)
	f.wantMoves(mark, "review", ChangeFeatureMoved, ChangeFeaturesFollowed)
	mark = f.mark()
	f.late("review", 84, "tools/late.go")
	if err := f.store.RestoreArea(ctx, ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.wantHome("review", ids["Panel"], true)

	f.late("review", 85, "tools/later.go")
	if err := errors.Join(f.store.MergeArea(ctx, ids["Panel"], ids["Inbox"], "paul", ""), f.store.MergeArea(ctx, ids["Inbox"], ids["App"], "paul", "")); err != nil {
		t.Fatal(err)
	}
	f.wantHome("review", ids["App"], true)
	if f.override("review") != ids["Panel"] {
		t.Fatalf("stored %s", f.override("review"))
	}
	// Back in Panel, then into Inbox, then App.
	f.wantMoves(mark, "review", ChangeFeaturesFollowed, ChangeFeaturesFollowed, ChangeFeaturesFollowed)
	if err := f.store.RestoreArea(ctx, ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.wantHome("review", ids["Panel"], true)
}

// A feature whose code no area holds comes back from no area when the area
// set is restored, and the record of that change lists it.
func TestSetAreaRestoredFromNoArea(t *testing.T) {
	ctx := context.Background()
	f, ids := nestedSetup(t)
	f.setArea("lib", ids["Panel"])
	if err := f.store.RetireArea(ctx, ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.wantHome("lib", "", false)
	mark := f.mark()
	if err := f.store.RestoreArea(ctx, ids["Panel"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.wantHome("lib", ids["Panel"], true)
	f.wantMoves(mark, "lib", ChangeFeaturesFollowed)
}

// Undo of the area the model made leaves the features set to it to their
// code.
func TestSetAreaUndone(t *testing.T) {
	f, _, app, mid, _, midMade, _ := middle(t)
	f.setArea("other", mid)
	f.setArea("app1", mid)
	f.mustRespond(midMade, Response{Action: ResponseUndo})
	f.wantHome("app1", app, false)
	f.wantHome("other", f.areaID("Other"), false)
}

// The map lists a feature under the area set, counted by every area above,
// and marks it; what the areas hold of its code stays.
func TestSetAreaInTheTree(t *testing.T) {
	f, ids := nestedSetup(t)
	f.setArea("tool1", ids["Panel"])
	view, err := f.store.AreasView(context.Background(), repo, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range view.Areas {
		got = append(got, fmt.Sprintf("%s:%d:%d", a.Name, a.TreeCount, len(a.Features)))
		for _, feature := range append(slices.Clone(a.Features), a.Secondary...) {
			if feature.SetByPerson != (feature.ID == "tool1" && a.Name == "Panel") {
				t.Errorf("%s in %s: %+v", feature.ID, a.Name, feature)
			}
		}
		// Its code still weighs in Tools, now a secondary area.
		if a.Name == "Tools" && (a.Weight != 2 || len(a.Secondary) != 1 || a.Secondary[0].ID != "tool1" || a.Secondary[0].Share != 1) {
			t.Errorf("secondary %+v", a.Secondary)
		}
	}
	if want := []string{"App:7:1", "Inbox:2:2", "Reviews:4:1", "Panel:3:3", "Tools:1:1"}; !slices.Equal(got, want) {
		t.Fatalf("areas %v", got)
	}
	groups := groupsOf(t, f, namesOf(ids), "&per=5")
	if !slices.Contains(groups, "Panel<Reviews:2:3/3:3") || !slices.Contains(groups, "App<none:0:1/7:1") || !slices.Contains(groups, "Tools<none:0:1/1:1") {
		t.Fatalf("groups %v", groups)
	}
}

// PATCH sets the area with "area_id", gives it back with "", leaves it
// without or with null, and refuses an area that is not active with
// nothing of the edit made; the feature's answers say who set it.
func TestFeatureAreaRoute(t *testing.T) {
	f, ids := nestedSetup(t)
	do := nestRoutes(f)
	patch := func(body string, want int) map[string]any {
		t.Helper()
		code, answer := do("PATCH", "/api/timeline/features/review", body)
		var out map[string]any
		if err := json.Unmarshal([]byte(answer), &out); code != want || err != nil {
			t.Fatalf("PATCH %s: %d %s", body, code, answer)
		}
		return out
	}
	is := func(got map[string]any, area string, byPerson bool) {
		t.Helper()
		if got["area_id"] != area || got["area_set_by_person"] != byPerson {
			t.Fatalf("answer %v, want %s %v", got, area, byPerson)
		}
	}
	read := func() map[string]any {
		t.Helper()
		code, answer := do("GET", "/api/timeline/features/review", "")
		var out struct{ Feature map[string]any }
		if err := json.Unmarshal([]byte(answer), &out); code != 200 || err != nil {
			t.Fatalf("GET: %d %s", code, answer)
		}
		return out.Feature
	}
	is(read(), ids["Reviews"], false)
	is(patch(`{"area_id":"`+ids["Panel"]+`"}`, 200), ids["Panel"], true)
	is(read(), ids["Panel"], true)
	for _, body := range []string{`{}`, `{"area_id":null}`, `{"title":"Reviewing"}`} {
		is(patch(body, 200), ids["Panel"], true)
	}
	if err := f.store.RetireArea(context.Background(), ids["Inbox"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO feature_area(id, repository, name, created_at, updated_at) VALUES ('area_elsewhere', 'acme/other', 'Elsewhere', 0, 0)`)
	records := len(f.changes())
	for _, area := range []string{"nope", ids["Inbox"], "area_elsewhere"} {
		if got := patch(`{"title":"Half","area_id":"`+area+`"}`, 400); got["message"] != "Pick an active area" {
			t.Fatalf("answer %v", got)
		}
	}
	if got := read(); got["title"] != "Reviewing" || len(f.changes()) != records {
		t.Fatalf("half an edit: %v, %d records, had %d", got, len(f.changes()), records)
	}
	is(patch(`{"area_id":""}`, 200), ids["Reviews"], false)
	if code, _ := do("PATCH", "/api/timeline/features/nope", `{"area_id":""}`); code != 404 {
		t.Fatalf("an unknown feature: %d", code)
	}
}

// Consolidation does not merge away a feature whose area a person set,
// unless the survivor is set to the same; a survivor keeps its own.
func TestSetAreaAndMerges(t *testing.T) {
	for name, c := range map[string]struct {
		survivor, duplicate string
		merged              bool
	}{"the duplicate's": {"", "Tools", false}, "another": {"Inbox", "Tools", false}, "the same": {"Tools", "Tools", true}, "the survivor's": {"Tools", "", true}} {
		t.Run(name, func(t *testing.T) {
			f, ids := nestedSetup(t)
			for feature, area := range map[string]string{"panel1": c.survivor, "panel2": c.duplicate} {
				if area != "" {
					f.setArea(feature, ids[area])
				}
			}
			expected := map[string]int64{}
			for _, id := range []string{"panel1", "panel2"} {
				var v int64
				_ = f.store.db.QueryRow(`SELECT membership_version FROM feature WHERE id=?`, id).Scan(&v)
				expected[id] = v
			}
			merged, err := f.store.mergeFeature(context.Background(), f.live(), repo, "panel1", "panel2", expected, AreaChange{Actor: ActorModel}, f.clock.now)
			if err != nil || merged != c.merged {
				t.Fatalf("merged %v, %v", merged, err)
			}
			f.refresh()
			if c.survivor != "" {
				f.wantHome("panel1", ids[c.survivor], true)
			}
			if !merged {
				return
			}
			// Undone, each has the area it had.
			f.mustRespond(f.entry(ChangeFeatureMerged, 0), Response{Action: ResponseUndo})
			f.refresh()
			f.wantHome("panel1", ids[c.survivor], true)
			if c.duplicate != "" {
				f.wantHome("panel2", ids[c.duplicate], true)
			} else {
				f.wantHome("panel2", ids["Panel"], false)
			}
		})
	}
}

// The parts of a split stay in the area a person set, with no record of a
// move; Undo puts them back together, unless the part's area was changed.
func TestSetAreaAndSplits(t *testing.T) {
	setup := func(t *testing.T) (*featureFixture, string, AreaChange, FeatureArea, FeatureArea) {
		f := newFeatureFixture(t)
		ctx := context.Background()
		f.live()
		code, err := f.store.CreateArea(ctx, repo, "paul", "Code", "", []string{"a.go"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		picked, err := f.store.CreateArea(ctx, repo, "paul", "Picked", "", []string{"b.go"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		// splitPair makes A and splits it; the area is set in between.
		f.exec(`CREATE TRIGGER set_a AFTER INSERT ON feature WHEN NEW.id='A' BEGIN UPDATE feature SET area_override='` + picked.ID + `' WHERE id='A';
INSERT INTO feature_area_member(version_id, repository, feature_id, area_id, share, primary_area) VALUES (NEW.version_id, NEW.repository, 'A', '` + picked.ID + `', 0, 1); END`)
		part, split := f.splitPair()
		f.refresh()
		return f, part, split, code, picked
	}
	t.Run("undo", func(t *testing.T) {
		f, part, split, _, picked := setup(t)
		f.wantHome("A", picked.ID, true)
		f.wantHome(part, picked.ID, true)
		f.wantMoves("", part)
		f.clock.now = f.clock.now.Add(time.Minute)
		f.setArea("A", "")
		f.mustRespond(split, Response{Action: ResponseUndo})
		if f.featureExists(part) || f.override("A") != "" {
			t.Fatalf("part kept %v, A set to %q", f.featureExists(part), f.override("A"))
		}
	})
	t.Run("the part's area changed", func(t *testing.T) {
		f, part, split, code, _ := setup(t)
		f.setArea(part, code.ID)
		if _, err := f.respond(split, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("undo: %v", err)
		}
		f.wantHome(part, code.ID, true)
	})
}

// A feature left without pull requests is kept while a person has set its
// area, as one whose text they set is, and goes when the area is given
// back or undone.
func TestSetAreaKeepsAnEmptiedFeature(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	area, err := f.store.CreateArea(context.Background(), repo, "paul", "Picked", "", []string{"picked"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	do := nestRoutes(f)
	for i, back := range []string{"clear", "undo"} {
		feature := []string{sync, widgets}[i]
		if feature == widgets {
			// Text a person set keeps it too, whatever its area.
			f.exec(`UPDATE feature SET pinned_json='["title"]' WHERE id=?`, widgets)
		}
		f.setArea(feature, area.ID)
		set := f.changes()[0]
		for _, number := range map[string][]int{sync: {2}, widgets: {1, 3}}[feature] {
			kind := map[int]string{1: ChangeFeatureStarted, 2: ChangeFeatureStarted, 3: ChangePullPlaced}[number]
			f.mustRespond(f.entry(kind, number), Response{Action: ResponseMove, Target: TargetNone})
		}
		if !f.featureExists(feature) {
			t.Fatal("deleted while its area was set")
		}
		if back == "undo" {
			f.mustRespond(set, Response{Action: ResponseUndo})
			if !f.featureExists(feature) {
				t.Fatal("deleted with text a person set")
			}
			f.exec(`UPDATE feature SET pinned_json='[]' WHERE id=?`, feature)
			f.setArea(feature, area.ID)
			f.mustRespond(f.changes()[0], Response{Action: ResponseUndo})
		} else if code, answer := do("PATCH", "/api/timeline/features/"+feature, `{"area_id":""}`); code != 200 || answer != `{"deleted":true,"id":"`+feature+`"}`+"\n" {
			t.Fatalf("PATCH: %d %s", code, answer)
		}
		if f.featureExists(feature) {
			t.Fatalf("%s left it behind", back)
		}
	}
}
