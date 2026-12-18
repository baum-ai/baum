package decisionlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/repos"
)

// feature adds a feature to version holding the pull requests numbers.
func (f *featureFixture) feature(version int64, id string, numbers ...int) {
	f.t.Helper()
	now := f.clock.now.UnixMilli()
	f.exec(`INSERT INTO feature(id, version_id, repository, title, description, changed_at, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, version, repo, "Feature "+id, "Does "+id+".", now, now, now)
	for _, n := range numbers {
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json)
VALUES (?,?,?,?,'assigner',?,'["a.go"]')`, version, repo, n, id, now)
	}
}

func (f *featureFixture) live() int64 {
	f.t.Helper()
	v, err := f.store.LiveVersion(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *featureFixture) consolidate(o FeatureOptions) ConsolidateReport {
	f.t.Helper()
	report, err := f.worker.Consolidate(context.Background(), repo, f.t.TempDir(), o)
	if err != nil {
		f.t.Fatal(err)
	}
	return report
}

// mergeRefs names the merge input's features by title.
func mergeRefs(t *testing.T, user string) map[string]string {
	var input struct {
		Features []struct{ ID, Title string } `json:"features"`
	}
	if err := json.Unmarshal([]byte(user), &input); err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{}
	for _, f := range input.Features {
		refs[f.Title] = f.ID
	}
	return refs
}

func mergeReply(survivor, duplicate string) string {
	return fmt.Sprintf(`{"groups":[{"reason":"r","survivor":%q,"duplicates":[%q]}]}`, survivor, duplicate)
}

// A pass is made at most every week, and only when the features changed.
func TestConsolidationCadence(t *testing.T) {
	f := newFeatureFixture(t)
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	version := f.live()
	f.pull(1, "One", t0, "h1", []string{"a.go"})
	f.pull(2, "Two", t0, "h2", []string{"b.go"})
	f.feature(version, "A", 1)
	f.feature(version, "B", 2)
	if got := f.consolidate(FeatureOptions{}); got.Outcome != ConsolidationDone || f.backend.calls["merge"] != 1 {
		t.Fatalf("first pass = %+v, merge calls %d", got, f.backend.calls["merge"])
	}
	f.clock.now = t0.Add(6 * 24 * time.Hour)
	f.exec(`UPDATE feature SET membership_version=membership_version+1 WHERE id='A'`)
	if got := f.consolidate(FeatureOptions{}); got.Outcome != ConsolidationNotDue {
		t.Fatalf("within the week: %+v", got)
	}
	f.clock.now = t0.Add(8 * 24 * time.Hour)
	if got := f.consolidate(FeatureOptions{}); got.Outcome != ConsolidationDone || f.backend.calls["merge"] != 2 {
		t.Fatalf("changed after the week: %+v", got)
	}
	f.clock.now = t0.Add(16 * 24 * time.Hour)
	if got := f.consolidate(FeatureOptions{}); got.Outcome != ConsolidationUnchanged || f.backend.calls["merge"] != 2 {
		t.Fatalf("unchanged after the week: %+v", got)
	}
}

// A merge moves the duplicate's members to the survivor as consolidation's,
// marks both and points the duplicate at the survivor, which a link to it
// resolves to.
func TestConsolidationMerge(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	f.pull(1, "One", t0, "h1", []string{"a.go"})
	f.pull(2, "Two", t0, "h2", []string{"a.go"})
	f.feature(version, "A", 1)
	f.feature(version, "B", 2)
	f.feature(version, "C")
	f.exec(`UPDATE feature SET merged_into='B' WHERE id='C'`)
	f.exec(`INSERT INTO feature_session(version_id, repository, agent, session_id, feature_id, assigned_at) VALUES (?,?,'claude-code','s1','B',7)`, version, repo)
	f.exec(`UPDATE feature SET split_from='Z', split_at=5 WHERE id='A'`)
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		return strings.Replace(mergeReply(refs["Feature A"], refs["Feature B"]), `"r"`, `"Both export widgets."`, 1), nil
	}
	if got := f.consolidate(FeatureOptions{Manual: true}); got.Merged != 1 || got.Changed != 0 {
		t.Fatalf("report = %+v", got)
	}
	var by, into, session string
	if err := f.store.db.QueryRow(`SELECT assigned_by FROM feature_pull WHERE number=2`).Scan(&by); err != nil || by != assignedByConsolidation || f.featureOf(2) != "A" {
		t.Fatalf("pull request 2 is in %s, by %s (%v)", f.featureOf(2), by, err)
	}
	_ = f.store.db.QueryRow(`SELECT merged_into FROM feature WHERE id='B'`).Scan(&into)
	_ = f.store.db.QueryRow(`SELECT feature_id FROM feature_session WHERE session_id='s1'`).Scan(&session)
	if into != "A" || session != "A" || f.membership("A") != 1 || f.membership("B") != 1 {
		t.Fatalf("merged_into %q, session in %q, versions %d %d", into, session, f.membership("A"), f.membership("B"))
	}
	resolved, err := f.store.ResolveFeature(context.Background(), "B")
	if err != nil || resolved.ID != "A" || resolved.Archived {
		t.Fatalf("resolved = %+v, %v", resolved, err)
	}
	// The model's change record, with what an undo needs.
	changes := f.changes()
	if len(changes) != 1 || changes[0].Kind != ChangeFeatureMerged || changes[0].Actor != ActorModel || changes[0].Reason != "Both export widgets." ||
		changes[0].PromptVersion != ConsolidateVersion || changes[0].Model != "claude-haiku-5-5" || changes[0].Area != "" {
		t.Fatalf("changes = %+v", changes)
	}
	if got, want := string(changes[0].Detail), fmt.Sprintf(`{"aliases":["C"],"duplicate":"B","pulls":[{"number":2,"assigned_by":"assigner","assigned_at":%d}],`+
		`"sessions":[{"session":"claude-code/s1","assigned_at":7}],"survivor":"A","survivor_split":{"from":"Z","at":5},`+
		`"titles":{"duplicate":"Feature B","survivor":"Feature A"}}`, t0.UnixMilli()); got != want {
		t.Fatalf("detail = %s\nwant %s", got, want)
	}
}

// clonedRegistry lists the fixture's repository with a clone in dir.
type clonedRegistry struct {
	FeatureRegistry
	dir string
}

func (r clonedRegistry) Repositories(context.Context) ([]repos.Repository, error) {
	return []repos.Repository{{Repository: repo, Clones: []repos.Clone{{Path: r.dir, Available: true}}}}, nil
}

// A pass whose only change is consolidation's merge still reports it, after
// the merge is written.
func TestRunOnceReportsAConsolidationChange(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	f.pull(1, "One", t0, "h1", []string{"a.go"})
	f.pull(2, "Two", t0, "h2", []string{"a.go"})
	f.feature(version, "A", 1)
	f.feature(version, "B", 2)
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		return mergeReply(refs["Feature A"], refs["Feature B"]), nil
	}
	reader := &fakeReader{}
	reader.set()
	f.worker.GitHub = func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }
	f.worker.Registry = clonedRegistry{registryOf(f), t.TempDir()}
	var merged []string
	f.worker.Changed = func() { merged = append(merged, f.featureOf(2)) }
	f.worker.RunOnce(context.Background())
	if len(merged) != 1 || merged[0] != "A" {
		t.Fatalf("changed with pull request 2 in %v; want once, in A", merged)
	}
}

// A merge whose features changed after they were read is skipped; the pass
// still completes.
func TestConsolidationSkipsChangedMerge(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	f.pull(1, "One", t0, "h1", []string{"a.go"})
	f.pull(2, "Two", t0, "h2", []string{"a.go"})
	f.feature(version, "A", 1)
	f.feature(version, "B", 2)
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		f.exec(`UPDATE feature SET membership_version=membership_version+1 WHERE id='B'`)
		return mergeReply(refs["Feature A"], refs["Feature B"]), nil
	}
	got := f.consolidate(FeatureOptions{Manual: true})
	if got.Outcome != ConsolidationDone || got.Merged != 0 || got.Changed != 1 || f.featureOf(2) != "B" {
		t.Fatalf("report = %+v, pull request 2 in %s", got, f.featureOf(2))
	}
}

// A duplicate holding a pull request or text a person pinned, or a pull
// request a person rejected from the survivor, is not merged.
func TestConsolidationKeepsPins(t *testing.T) {
	for name, pin := range map[string]string{
		"pull request": `INSERT INTO feature_pull_pin(version_id, repository, number, at) VALUES (?1, ?2, 2, 0)`,
		"title":        `UPDATE feature SET pinned_json='["title"]' WHERE id='B' AND version_id=?1 AND repository=?2`,
		"description":  `UPDATE feature SET pinned_json='["description"]' WHERE id='B' AND version_id=?1 AND repository=?2`,
		// Rejected from a feature merged into the survivor since.
		"rejected member": `INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, at) VALUES (?1, ?2, 'pull', '2', 'Y', 0)`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeatureFixture(t)
			version := f.live()
			f.pull(1, "One", t0, "h1", []string{"a.go"})
			f.pull(2, "Two", t0, "h2", []string{"a.go"})
			f.feature(version, "A", 1)
			f.feature(version, "B", 2)
			f.feature(version, "Y")
			f.exec(`UPDATE feature SET merged_into='A' WHERE id='Y'`)
			f.exec(pin, version, repo)
			f.backend.merge = func(user string) (string, error) {
				refs := mergeRefs(t, user)
				return mergeReply(refs["Feature A"], refs["Feature B"]), nil
			}
			if got := f.consolidate(FeatureOptions{Manual: true}); got.Merged != 0 || got.HeldMerges != 1 || f.featureOf(2) != "B" || len(f.changes()) != 0 {
				t.Fatalf("report = %+v, pull request 2 in %s", got, f.featureOf(2))
			}
		})
	}
}

// A split leaves the pull requests and text a person pinned with the
// feature that keeps its id; a split they leave with one part is not made.
func TestConsolidationSplitKeepsPins(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	var numbers []int
	for i := 1; i <= 32; i++ {
		f.pull(i, fmt.Sprintf("Change %d", i), t0.Add(time.Duration(i)*time.Hour), fmt.Sprintf("h%d", i), []string{"a.go"})
		numbers = append(numbers, i)
	}
	f.feature(version, "A", numbers...)
	f.exec(`UPDATE feature SET pinned_json='["title","description"]' WHERE id='A'`)
	f.exec(`INSERT INTO feature_pull_pin(version_id, repository, number, at) VALUES (?,?,1,0), (?,?,2,0)`, version, repo, version, repo)
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	small := 12
	f.backend.split = func(string) (string, error) {
		var first, second []string
		for i := 1; i <= 32; i++ {
			if i <= small {
				first = append(first, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
			} else {
				second = append(second, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
			}
		}
		return `{"parts":[{"title":"Small","description":"The small part.","pull_requests":[` + strings.Join(first, ",") +
			`]},{"title":"Large","description":"The large part.","pull_requests":[` + strings.Join(second, ",") + `]}]}`, nil
	}
	// The pinned pull requests of the small part alone: kept whole, and
	// checked.
	small = 2
	if got := f.consolidate(FeatureOptions{Manual: true}); got.Split != 0 || got.KeptWhole != 1 || f.featureOf(1) != "A" || f.featureOf(3) != "A" {
		t.Fatalf("report = %+v", got)
	}
	var checked string
	if err := f.store.db.QueryRow(`SELECT feature_id FROM feature_reconcile WHERE feature_id='A'`).Scan(&checked); err != nil {
		t.Fatalf("not recorded as checked: %v", err)
	}
	f.exec(`UPDATE feature SET membership_version=membership_version+1 WHERE id='A'`)
	small = 12
	if got := f.consolidate(FeatureOptions{Manual: true}); got.Split != 1 || got.NewFeatures != 1 {
		t.Fatalf("report = %+v", got)
	}
	part := f.featureOf(3)
	if part == "A" || f.featureOf(1) != "A" || f.featureOf(2) != "A" || f.featureOf(32) != "A" {
		t.Fatalf("pull requests 1, 2, 3, 32 in %s, %s, %s, %s", f.featureOf(1), f.featureOf(2), part, f.featureOf(32))
	}
	var title, description string
	if err := f.store.db.QueryRow(`SELECT title, description FROM feature WHERE id='A'`).Scan(&title, &description); err != nil ||
		title != "Feature A" || description != "Does A." {
		t.Fatalf("keeper text %q %q (%v)", title, description, err)
	}
	var detail struct {
		Parts []struct {
			ID    string
			Pulls []int
		}
	}
	if err := json.Unmarshal(f.changes()[0].Detail, &detail); err != nil || len(detail.Parts) != 2 || len(detail.Parts[0].Pulls) != 10 ||
		detail.Parts[0].ID != part || len(detail.Parts[1].Pulls) != 22 || detail.Parts[1].Pulls[0] != 1 {
		t.Fatalf("detail = %+v (%v)", detail, err)
	}
}

// Two features a person said are not the same are not merged, whichever
// way round the model names them.
func TestConsolidationRejectedMergeHeldApart(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	f.pull(1, "One", t0, "h1", []string{"a.go"})
	f.pull(2, "Two", t0, "h2", []string{"a.go"})
	f.feature(version, "A", 1)
	f.feature(version, "B", 2)
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		return mergeReply(refs["Feature A"], refs["Feature B"]), nil
	}
	// Named the other way round, and through a feature merged into A since.
	f.feature(version, "Y")
	f.exec(`UPDATE feature SET merged_into='A' WHERE id='Y'`)
	for _, rejection := range [][2]string{{"B", "A"}, {"Y", "B"}} {
		f.exec(`DELETE FROM feature_rejection`)
		f.exec(`INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, at) VALUES (?,?,'feature',?,?,0)`, version, repo, rejection[0], rejection[1])
		f.exec(`UPDATE feature SET membership_version=membership_version+1 WHERE id='A'`)
		if got := f.consolidate(FeatureOptions{Manual: true}); got.Merged != 0 || got.HeldMerges != 1 || f.featureOf(2) != "B" {
			t.Fatalf("%v: report = %+v, pull request 2 in %s", rejection, got, f.featureOf(2))
		}
	}
}

// An oversized feature is split: the largest part keeps its id, the other
// becomes a new feature recording its origin, both are checked, and for the
// split hold a merge undoing it is dropped. A feature kept whole is not
// offered again until it changes.
func TestConsolidationSplit(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	var numbers []int
	for i := 1; i <= 32; i++ {
		f.pull(i, fmt.Sprintf("Change %d", i), t0.Add(time.Duration(i)*time.Hour), fmt.Sprintf("h%d", i), []string{"a.go"})
		numbers = append(numbers, i)
	}
	f.feature(version, "A", numbers...)
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	f.backend.split = func(string) (string, error) {
		var first, second []string
		for i := 1; i <= 32; i++ {
			if i <= 12 {
				first = append(first, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
			} else {
				second = append(second, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
			}
		}
		return `{"parts":[{"title":"Small","description":"The small part.","pull_requests":[` + strings.Join(first, ",") +
			`]},{"title":"Large","description":"The large part.","pull_requests":[` + strings.Join(second, ",") + `]}]}`, nil
	}
	got := f.consolidate(FeatureOptions{Manual: true})
	if got.Split != 1 || got.NewFeatures != 1 || f.backend.calls["split"] != 1 {
		t.Fatalf("report = %+v", got)
	}
	part := f.featureOf(1)
	if f.featureOf(32) != "A" || part == "A" {
		t.Fatalf("the largest part does not keep the id: 32 in %s, 1 in %s", f.featureOf(32), part)
	}
	var from string
	var at, checked, membership int64
	if err := f.store.db.QueryRow(`SELECT split_from, split_at, split_checked_version, membership_version FROM feature WHERE id=?`, part).
		Scan(&from, &at, &checked, &membership); err != nil || from != "A" || at != t0.UnixMilli() || checked != membership {
		t.Fatalf("new part: from %q at %d, checked %d of %d (%v)", from, at, checked, membership, err)
	}
	var keeperTitle string
	if err := f.store.db.QueryRow(`SELECT title FROM feature WHERE id='A'`).Scan(&keeperTitle); err != nil || keeperTitle != "Large" {
		t.Fatalf("keeper partition text %q %v", keeperTitle, err)
	}
	// The model's change record: the text before and the parts.
	changes := f.changes()
	if len(changes) != 1 || changes[0].Kind != ChangeFeatureSplit || changes[0].Actor != ActorModel || changes[0].Reason != "Split into 2 changes" ||
		changes[0].PromptVersion != ConsolidateVersion || changes[0].Model != "claude-haiku-5-5" {
		t.Fatalf("changes = %+v", changes)
	}
	var detail struct {
		Feature  string
		Previous struct{ Title, Description string }
		Parts    []struct {
			ID, Title string
			Pulls     []int
		}
	}
	if err := json.Unmarshal(changes[0].Detail, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Feature != "A" || detail.Previous.Title != "Feature A" || detail.Previous.Description != "Does A." || len(detail.Parts) != 2 ||
		detail.Parts[0].ID != part || detail.Parts[0].Title != "Small" || len(detail.Parts[0].Pulls) != 12 || detail.Parts[0].Pulls[0] != 1 ||
		detail.Parts[1].ID != "A" || detail.Parts[1].Title != "Large" || len(detail.Parts[1].Pulls) != 20 || detail.Parts[1].Pulls[0] != 13 {
		t.Fatalf("detail = %s", changes[0].Detail)
	}
	// Within the hold, merging the part back is dropped.
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		return mergeReply(refs["Large"], refs["Small"]), nil
	}
	if got := f.consolidate(FeatureOptions{Manual: true}); got.HeldMerges != 1 || got.Merged != 0 {
		t.Fatalf("held = %+v", got)
	}
	// Kept whole: checked, and not offered again until it changes.
	f.exec(`UPDATE feature_pull SET feature_id='A' WHERE version_id=?`, version)
	f.exec(`DELETE FROM feature WHERE id=?`, part)
	f.exec(`UPDATE feature SET membership_version=membership_version+1 WHERE id='A'`)
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	f.backend.split = func(string) (string, error) {
		var all []string
		for i := 1; i <= 32; i++ {
			all = append(all, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
		}
		return `{"parts":[{"title":"Whole","description":"All of it.","pull_requests":[` + strings.Join(all, ",") + `]}]}`, nil
	}
	if got := f.consolidate(FeatureOptions{Manual: true}); got.KeptWhole != 1 || f.backend.calls["split"] != 2 {
		t.Fatalf("kept whole = %+v", got)
	}
	f.consolidate(FeatureOptions{Manual: true})
	if f.backend.calls["split"] != 2 {
		t.Fatal("a feature kept whole is offered again unchanged")
	}
	f.exec(`UPDATE feature SET membership_version=membership_version+1 WHERE id='A'`)
	f.consolidate(FeatureOptions{Manual: true})
	if f.backend.calls["split"] != 3 {
		t.Fatal("a feature kept whole is not offered again once it changed")
	}
}

// A failed split call defers the whole pass: nothing is written.
func TestConsolidationFailedSplitDefersThePass(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	var numbers []int
	for i := 1; i <= 31; i++ {
		f.pull(i, fmt.Sprintf("Change %d", i), t0, fmt.Sprintf("h%d", i), []string{"a.go"})
		numbers = append(numbers, i)
	}
	f.pull(40, "Other", t0, "h40", []string{"a.go"})
	f.feature(version, "A", numbers...)
	f.feature(version, "B", 40)
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		return mergeReply(refs["Feature A"], refs["Feature B"]), nil
	}
	f.backend.split = func(string) (string, error) { return "", errors.New("refused") }
	got := f.consolidate(FeatureOptions{})
	if got.Outcome != FeatureDeferred || got.Merged != 0 || f.featureOf(40) != "B" {
		t.Fatalf("report = %+v, pull request 40 in %s", got, f.featureOf(40))
	}
	if last, _, _ := f.store.consolidation(context.Background(), repo); !last.IsZero() {
		t.Fatal("a deferred pass is recorded")
	}
}

// At most three split calls a pass, the largest first; a feature too large
// to offer takes no slot, and a call whose reply is invalid takes one.
func TestConsolidationSplitSlots(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	n := 0
	add := func(id string, count int) {
		var numbers []int
		for range count {
			n++
			f.pull(n, fmt.Sprintf("Change %d", n), t0, fmt.Sprintf("h%d", n), []string{"a.go"})
			numbers = append(numbers, n)
		}
		f.feature(version, id, numbers...)
	}
	add("Huge", 201)
	for _, id := range []string{"A", "B", "C", "D"} {
		add(id, 31)
	}
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	f.backend.split = func(string) (string, error) { return `{"parts":[]}`, nil }
	got := f.consolidate(FeatureOptions{})
	if f.backend.calls["split"] != 9 || got.InvalidSplits != 3 || got.KeptWhole != 1 {
		t.Fatalf("split calls %d, report %+v", f.backend.calls["split"], got)
	}
}

// Two parts of one split are held apart while either is within the hold.
func TestHeldApartSiblings(t *testing.T) {
	now := t0
	part := func(id string, age time.Duration) *consolidationFeature {
		return &consolidationFeature{candidateFeature: &candidateFeature{ID: id}, splitFrom: "O", splitAt: now.Add(-age)}
	}
	if !heldApart(part("a", 60*24*time.Hour), part("b", time.Hour), now) {
		t.Fatal("a recent part merges into an older sibling")
	}
	if heldApart(part("a", 60*24*time.Hour), part("b", 60*24*time.Hour), now) {
		t.Fatal("parts of an old split are held apart")
	}
	if heldApart(&consolidationFeature{candidateFeature: &candidateFeature{ID: "x"}}, &consolidationFeature{candidateFeature: &candidateFeature{ID: "y"}}, now) {
		t.Fatal("features never split are held apart")
	}
}
