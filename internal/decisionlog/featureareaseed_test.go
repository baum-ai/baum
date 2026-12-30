package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/features/adaptive"
	"github.com/baum-ai/baum/features/areas"
)

// A reply's new areas sit where it says: under a large area by its id,
// under a new area of the same reply by its name, and a top-level one made
// of a large area's code goes under it; a loop of parents and an unknown
// parent are the top level; an existing area's parent is never changed. A
// new area takes a folder strictly below a pinned parent's path, which
// keeps its paths, but never that path itself.
func TestSuggestedNesting(t *testing.T) {
	features := map[string][][]string{
		"inv1": {{"app/billing/inv/a.go"}}, "inv2": {{"app/billing/inv/b.go"}},
		"pay1": {{"app/billing/pay/a.go"}}, "pay2": {{"app/billing/pay/b.go"}},
		"card1": {{"app/billing/pay/card/a.go"}}, "card2": {{"app/billing/pay/card/b.go"}},
		"bill": {{"app/billing/c.go"}},
		"gen1": {{"tools/gen/a.go"}}, "gen2": {{"tools/gen/b.go"}}, "tool": {{"tools/t.go"}},
		"exta1": {{"lib/ext/a.go"}}, "exta2": {{"lib/ext/b.go"}}, "extb1": {{"lib/more/a.go"}}, "extb2": {{"lib/more/b.go"}},
		"misc1": {{"lib/misc/a.go"}}, "misc2": {{"lib/misc/b.go"}}, "script": {{"scripts/s.go"}},
		"fmt": {{"tools/fmt/a.go"}}, "lint": {{"tools/lint/a.go"}},
		"mix1": {{"app/billing/mix/a.go"}}, "free1": {{"lib/free/a.go"}},
		"ops": {{"ops/o.go"}}, "deploy1": {{"ops/deploy/a.go"}}, "deploy2": {{"ops/deploy/b.go"}},
	}
	f, ids := nestedFixture(t, features, []nestedArea{{"Billing", "app/billing", ""}, {"Tools", "tools", ""}, {"Formatters", "tools/fmt", "Tools"},
		{"Ops", "ops", ""}})
	billing, tools, formatters := ids["Billing"], ids["Tools"], ids["Formatters"]
	// Billing's paths are the model's to split; Tools' a person pinned.
	f.exec(`UPDATE feature_area SET pinned_json='[]' WHERE id=?`, billing)
	var files []string
	weights := map[string]float64{}
	for _, lists := range features {
		for _, list := range lists {
			for _, file := range list {
				files = append(files, file)
				weights[file] = 1
			}
		}
	}
	plan := areaPlan{has: areas.Tree(files), weight: areas.WeightAt(weights), large: map[string]bool{billing: true, ids["Ops"]: true}, version: f.live(),
		who: AreaChange{Actor: ActorModel, PromptVersion: AreaVersion}, now: f.clock.now}
	reply := areas.Reply{Areas: []areas.Suggested{
		{Name: "Invoices", Parent: billing, Paths: []string{"app/billing/inv"}},
		{Name: "Payments", Paths: []string{"app/billing/pay"}},
		{Name: "Card payments", Parent: "PAYMENTS", Paths: []string{"app/billing/pay/card"}},
		{Name: "Ext A", Parent: "Ext B", Paths: []string{"lib/ext"}},
		{Name: "Ext B", Parent: "Ext A", Paths: []string{"lib/more"}},
		{Name: "Misc", Parent: "area_nowhere", Paths: []string{"lib/misc"}},
		{ID: tools, Parent: billing, Name: "Tools", Paths: []string{"scripts"}},
		{Name: "Generators", Parent: tools, Paths: []string{"tools/gen"}},
		{Name: "All tools", Parent: tools, Paths: []string{"tools"}},
		// An existing child takes a folder below its pinned parent's path.
		{ID: formatters, Name: "Formatters", Paths: []string{"tools/lint"}},
		// Code of a large area and code under none: the top level.
		{Name: "Mixed", Paths: []string{"app/billing/mix", "lib/free"}},
		// A large area whose paths a person pinned keeps its code from a
		// new area outside it.
		{Name: "Deploys", Paths: []string{"ops/deploy"}},
	}}
	var created, changed int
	err := f.store.areaEdit(context.Background(), repo, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		var err error
		created, changed, err = plan.apply(context.Background(), tx, repo, byID, reply)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	byName := map[string]FeatureArea{}
	for _, a := range list {
		byName[a.Name] = a
	}
	id := func(name string) string { return byName[name].ID }
	want := map[string]string{
		"Invoices": billing, "Payments": billing, "Card payments": id("Payments"), "Ext A": "", "Ext B": "", "Misc": "",
		"Tools": "", "Generators": tools, "Billing": "", "Formatters": tools, "Mixed": "", "Ops": "",
	}
	got := map[string]string{}
	for _, a := range list {
		got[a.Name] = a.ParentID
	}
	if !maps.Equal(got, want) || created != 8 || changed != 2 {
		t.Fatalf("parents %v, want %v (created %d, changed %d)", got, want, created, changed)
	}
	if a := byName["Tools"]; !slices.Equal(a.Paths, []string{"scripts", "tools"}) || !a.pinned(PinPaths) {
		t.Fatalf("tools %+v", a)
	}
	if a := byName["Billing"]; !slices.Equal(a.Paths, []string{"app/billing"}) {
		t.Fatalf("billing %+v", a)
	}
	if a := byName["Formatters"]; !slices.Equal(a.Paths, []string{"tools/fmt", "tools/lint"}) || f.primary("lint") != formatters {
		t.Fatalf("formatters %+v", a)
	}
	if f.primary("gen1") != id("Generators") || f.primary("card1") != id("Card payments") || f.primary("pay1") != id("Payments") ||
		f.primary("bill") != billing {
		t.Fatalf("homes %v", f.homes())
	}
	// The create record names where the area sits.
	for _, c := range f.changes() {
		if c.Kind == ChangeCreate && c.Area == id("Generators") {
			if d := detailOf(t, c); d["parent"] != tools {
				t.Fatalf("create detail %v", d)
			}
		}
	}
}

// Once a repository has areas, the history build's scopes seed areas
// inside their features' homes, once per version: a scope's paths are
// kept when strictly below its home's, a name an area has, retired ones
// too, is left out, and so is a scope only one feature would live in.
func TestSeedScopes(t *testing.T) {
	f := newFeatureFixture(t)
	files := map[string][]string{
		"panel1": {"app/reviews/panel/a.go"}, "panel2": {"app/reviews/panel/b.go"}, "review": {"app/reviews/r.go"},
		"list1": {"app/inbox/list/a.go"}, "list2": {"app/inbox/list/b.go"}, "solo": {"app/inbox/solo/x.go"}, "inbox": {"app/inbox/i.go"},
		"shell1": {"app/main.go"}, "shell2": {"app/util.go"},
	}
	content := map[string]string{}
	version := f.live()
	n := 0
	for _, id := range slices.Sorted(maps.Keys(files)) {
		for _, file := range files[id] {
			content[file] = "package x\n"
		}
		n++
		f.pull(n, "Pull "+id, t0, "h", nil)
		f.feature(version, id, n)
		paths, _ := json.Marshal(files[id])
		f.exec(`UPDATE feature_pull SET assigned_paths_json=? WHERE number=?`, string(paths), n)
	}
	_, clone := areaClone(t, content)
	// list2 has no title, so its scope is left out.
	f.exec(`UPDATE feature SET title='' WHERE id='list2'`)
	f.footprints()
	// The shell's code under no area asks for a suggestion, which adds
	// nothing.
	f.backend.areas = func(string) (string, error) { return `{"areas":[]}`, nil }
	ctx := context.Background()
	// Without areas nothing is seeded, and the version stays unseeded.
	if seeded, err := f.worker.seedScopes(ctx, repo, func() (*areaTree, error) { t.Fatal("tree read"); return nil, nil }); err != nil || seeded != 0 {
		t.Fatalf("seeded %d %v", seeded, err)
	}
	ids := map[string]string{}
	for _, a := range []nestedArea{{"Reviews", "app/reviews", ""}, {"Inbox", "app/inbox", ""}, {"Old inbox", "legacy", ""}} {
		created, err := f.store.CreateArea(ctx, repo, "paul", a.name, "", []string{a.path}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		ids[a.name] = created.ID
	}
	if err := f.store.RetireArea(ctx, ids["Old inbox"], "paul", ""); err != nil {
		t.Fatal(err)
	}
	for feature, scope := range map[string]adaptive.Scope{
		"panel1": {Key: "panel", Title: "Review panel", Purpose: "Shows the review.", Boundaries: "Not the inbox.", Examples: []int{1, 2},
			Paths: []string{"app/reviews/panel/", "nope", "app/inbox", "app/reviews"}},
		"panel2": {Key: "panel-again", Title: "review PANEL", Paths: []string{"app/reviews/panel"}},
		"list1":  {Key: "old", Title: "OLD INBOX", Paths: []string{"app/inbox/list"}},
		"list2":  {Key: "lists", Title: "Lists", Paths: []string{"app/inbox/list"}},
		// A folder above the areas' paths would be a catch-all.
		"review": {Key: "app", Title: "Whole app", Paths: []string{"app"}},
		"solo":   {Key: "solo", Title: "Solo", Paths: []string{"app/inbox/solo"}},
	} {
		data, _ := json.Marshal(scope)
		f.exec(`INSERT INTO feature_scope(feature_id,version_id,repository,revision,scope_json)VALUES(?,?,?,?,?)`, feature, version, repo, "rev1", string(data))
	}
	// A default branch whose layout has no files seeds nothing and leaves
	// the version for the next pass.
	empty := func() (*areaTree, error) { return &areaTree{has: func(string) bool { return false }}, nil }
	if seeded, err := f.worker.seedScopes(ctx, repo, empty); err != nil || seeded != 0 {
		t.Fatalf("empty layout seeded %d %v", seeded, err)
	}
	var mark int64
	if err := f.store.db.QueryRow(`SELECT seeded_version FROM feature_area_state WHERE repository=?`, repo).Scan(&mark); err != nil || mark != 0 {
		t.Fatalf("empty layout marked %d %v", mark, err)
	}
	before := len(f.changes())
	report := f.areas(clone)
	if report.Seeded != 1 {
		t.Fatalf("report %+v", report)
	}
	panel := f.areaByID(f.areaID("Review panel"))
	if panel.ParentID != ids["Reviews"] || !slices.Equal(panel.Paths, []string{"app/reviews/panel"}) || panel.Description != "Shows the review." ||
		panel.Boundaries != "Not the inbox." || !slices.Equal(panel.Examples, []int{1, 2}) || len(panel.Pinned) != 0 {
		t.Fatalf("seeded %+v", panel)
	}
	if reviews := f.areaByID(ids["Reviews"]); !slices.Equal(reviews.Paths, []string{"app/reviews"}) {
		t.Fatalf("reviews %+v", reviews)
	}
	if f.primary("panel1") != panel.ID || f.primary("panel2") != panel.ID || f.primary("solo") != ids["Inbox"] || f.primary("list1") != ids["Inbox"] {
		t.Fatalf("homes %v", f.homes())
	}
	for _, name := range []string{"Whole app", "Lists", "Solo"} {
		if list, _ := f.store.FeatureAreas(ctx, repo); slices.ContainsFunc(list, func(a FeatureArea) bool { return a.Name == name }) {
			t.Fatalf("seeded %s: %+v", name, list)
		}
	}
	c := lastOf(f, ChangeCreate)
	d := detailOf(t, c)
	if c.Actor != ActorCode || c.Area != panel.ID || d["source"] != "scope" || d["scope"] != "panel" || d["feature"] != "panel1" ||
		d["version"] != float64(version) || d["build"] != "rev1" || d["parent"] != ids["Reviews"] {
		t.Fatalf("record %+v %v", c, d)
	}
	// Once per version: the next pass seeds nothing and writes nothing.
	after := len(f.changes())
	if report := f.areas(clone); report.Seeded != 0 || len(f.changes()) != after || after <= before {
		t.Fatalf("second pass %+v, records %d then %d", report, after, len(f.changes()))
	}

	// A new live version seeds again. A scope key or a feature that seeded
	// an area once seeds none again, though that area was renamed.
	if err := f.store.UpdateArea(ctx, panel.ID, "paul", AreaUpdate{Name: ptr("Panels")}); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO feature_area_change(id,repository,at,kind,actor,area_id,detail_json)VALUES('change_earlier',?,0,'create','code','area_gone',?)`,
		repo, `{"source":"scope","scope":"gone","feature":"v2-misc1"}`)
	f.exec(`UPDATE feature_version SET state='retired' WHERE id=?`, version)
	f.exec(`INSERT INTO feature_version(repository, state, created_at) VALUES (?, 'current', 0)`, repo)
	rebuilt := f.live()
	for i, id := range []string{"v2-panel1", "v2-panel2", "v2-list1", "v2-list2", "v2-misc1", "v2-misc2"} {
		f.feature(rebuilt, id, i+1)
	}
	for number, file := range []string{"app/reviews/panel/a.go", "app/reviews/panel/b.go", "app/inbox/list/a.go", "app/inbox/list/b.go",
		"app/inbox/solo/x.go", "app/inbox/solo/x.go"} {
		f.exec(`UPDATE feature_pull SET assigned_paths_json=? WHERE version_id=? AND number=?`, `["`+file+`"]`, rebuilt, number+1)
	}
	for feature, scope := range map[string]adaptive.Scope{
		"v2-list1": {Key: "panel", Title: "Review Panel", Paths: []string{"app/inbox/list"}},
		"v2-list2": {Key: "lists", Title: "Inbox lists", Paths: []string{"app/inbox/list"}},
		"v2-misc1": {Key: "misc", Title: "Misc inbox", Paths: []string{"app/inbox/solo"}},
	} {
		data, _ := json.Marshal(scope)
		f.exec(`INSERT INTO feature_scope(feature_id,version_id,repository,revision,scope_json)VALUES(?,?,?,?,?)`, feature, rebuilt, repo, "rev2", string(data))
	}
	f.footprints()
	if report := f.areas(clone); report.Seeded != 1 {
		t.Fatalf("new version %+v", report)
	}
	lists := f.areaByID(f.areaID("Inbox lists"))
	list, _ := f.store.FeatureAreas(ctx, repo)
	again := slices.ContainsFunc(list, func(a FeatureArea) bool {
		return strings.EqualFold(a.Name, "Review panel") || a.Name == "Misc inbox"
	})
	if lists.ParentID != ids["Inbox"] || again || f.homes()["v2-list1"] != lists.ID {
		t.Fatalf("new version areas %+v", list)
	}
}
