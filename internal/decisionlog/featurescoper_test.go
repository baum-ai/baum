package decisionlog

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/reviewgroups"
)

// A feature unit holds the feature's open pull requests; its merged and
// closed ones, and a merged feature, make none. A feature of more than a
// unit holds is cut into even parts, and a unit keeps its ID as pull
// requests merge.
func TestFeatureScoperMakesAUnitPerFeatureOfItsOpenPullRequests(t *testing.T) {
	ctx := context.Background()
	f, session := newScoperFixture(t)
	x := &FeatureScoper{Store: f.store, Units: session.Units}
	version, err := f.store.LiveVersion(ctx, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	now := f.clock.now
	for number := 1; number <= 13; number++ {
		state := "open"
		if number == 2 || number == 3 {
			state = "closed"
		}
		windowPullRow(t, f, number, state, false, false, time.Time{}, now, "")
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO feature(id, version_id, repository, title, description, changed_at, created_at, updated_at) VALUES ('A',?,'o/r','Search','Find notes fast.',0,0,0), ('B',?,'o/r','','',0,0,0), ('M',?,'o/r','Gone','',0,0,0)`, []any{version, version, version}},
		{`UPDATE feature SET merged_into='A' WHERE id='M'`, nil},
	} {
		if _, err := f.store.db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	place := func(number int, feature string) {
		if _, err := f.store.db.Exec(`INSERT OR REPLACE INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,'o/r',?,?,'test',0)`, version, number, feature); err != nil {
			t.Fatal(err)
		}
	}
	place(1, "A")
	place(2, "A") // closed: context
	place(3, "M")
	for number := 4; number <= 13; number++ {
		place(number, "B")
	}
	if err := x.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, err := session.Units.Units(ctx, "o/r", FeatureScoperName)
	if err != nil || len(units) != 3 {
		t.Fatalf("units %+v %v", units, err)
	}
	byTitle := map[string]reviewgroups.Unit{}
	for _, u := range units {
		byTitle[u.Title] = u
	}
	search := byTitle["Search"]
	if search.Kind != reviewgroups.KindFeature || search.Intent != "Find notes fast." || !slices.Equal(search.PullRequests(), []int{1}) || search.Members[0].Method != MethodInFeature {
		t.Fatalf("search %+v", search)
	}
	first, second := byTitle["Unnamed feature (1 of 2)"], byTitle["Unnamed feature (2 of 2)"]
	if !slices.Equal(first.PullRequests(), []int{4, 5, 6, 7, 8}) || !slices.Equal(second.PullRequests(), []int{9, 10, 11, 12, 13}) ||
		second.Reasons[len(second.Reasons)-1] != "The feature's open work (10 pull requests) is cut into 2 parts; this is part 2." {
		t.Fatalf("parts %+v %+v", first, second)
	}
	// #1 merges and #14 joins the feature: the unit goes on under its ID.
	if _, err := f.store.db.Exec(`UPDATE pull_request SET state='closed', merged_at=1 WHERE number=1`); err != nil {
		t.Fatal(err)
	}
	windowPullRow(t, f, 14, "open", false, false, time.Time{}, now, "")
	place(14, "A")
	if err := x.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, err = session.Units.Units(ctx, "o/r", FeatureScoperName)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(units, func(u reviewgroups.Unit) bool { return u.Title == "Search" })
	if i < 0 || units[i].ID != search.ID || !slices.Equal(units[i].PullRequests(), []int{14}) {
		t.Fatalf("after a merge %+v", units)
	}
}

// Each part of a feature cut into parts keeps its ID on a re-run, and when
// a pull request merges and another joins, by the pull requests it shares.
func TestFeatureScoperPartsKeepTheirIDs(t *testing.T) {
	ctx := context.Background()
	f, session := newScoperFixture(t)
	x := &FeatureScoper{Store: f.store, Units: session.Units}
	version, err := f.store.LiveVersion(ctx, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.Exec(`INSERT INTO feature(id, version_id, repository, title, description, changed_at, created_at, updated_at) VALUES ('A',?,'o/r','Sync','',0,0,0)`, version); err != nil {
		t.Fatal(err)
	}
	add := func(number int) {
		windowPullRow(t, f, number, "open", false, false, time.Time{}, f.clock.now, "")
		if _, err := f.store.db.Exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,'o/r',?,'A','test',0)`, version, number); err != nil {
			t.Fatal(err)
		}
	}
	for number := 1; number <= 20; number++ {
		add(number)
	}
	// The ID of the unit holding each pull request.
	ids := func() map[int]string {
		t.Helper()
		if err := x.Run(ctx, "o/r"); err != nil {
			t.Fatal(err)
		}
		units, err := session.Units.Units(ctx, "o/r", FeatureScoperName)
		if err != nil || len(units) != 3 {
			t.Fatalf("units %+v %v", units, err)
		}
		byPull := map[int]string{}
		for _, u := range units {
			for _, number := range u.PullRequests() {
				byPull[number] = u.ID
			}
		}
		return byPull
	}
	first := ids()
	for run := range 3 {
		if again := ids(); !maps.Equal(again, first) {
			t.Fatalf("run %d moved IDs: %v, was %v", run, again, first)
		}
	}
	// #1 merges and #21 joins: the parts shift by one pull request, and each
	// keeps the ID of the part it shares most with.
	if _, err := f.store.db.Exec(`UPDATE pull_request SET state='closed', merged_at=1 WHERE number=1`); err != nil {
		t.Fatal(err)
	}
	add(21)
	changed := ids()
	for _, number := range []int{2, 10, 18} {
		if changed[number] != first[number] {
			t.Fatalf("#%d moved from %s to %s: %v", number, first[number], changed[number], changed)
		}
	}
}

// A draft is no member of a feature unit, as it is of no sprint unit; a
// feature with only drafts open makes none.
func TestFeatureScoperLeavesOutDrafts(t *testing.T) {
	ctx := context.Background()
	f, session := newScoperFixture(t)
	x := &FeatureScoper{Store: f.store, Units: session.Units}
	version, err := f.store.LiveVersion(ctx, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.db.Exec(`INSERT INTO feature(id, version_id, repository, title, description, changed_at, created_at, updated_at) VALUES ('A',?,'o/r','Search','',0,0,0), ('B',?,'o/r','Drafts','',0,0,0)`, version, version); err != nil {
		t.Fatal(err)
	}
	for number, feature := range map[int]string{1: "A", 2: "A", 3: "B"} {
		windowPullRow(t, f, number, "open", number != 1, false, time.Time{}, f.clock.now, "")
		if _, err := f.store.db.Exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,'o/r',?,?,'test',0)`, version, number, feature); err != nil {
			t.Fatal(err)
		}
	}
	if err := x.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	units, err := session.Units.Units(ctx, "o/r", FeatureScoperName)
	if err != nil || len(units) != 1 || units[0].Title != "Search" || !slices.Equal(units[0].PullRequests(), []int{1}) {
		t.Fatalf("%v %+v", err, units)
	}
}
