package reviewgroups

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// scopedUnits scopes two sessions' units with the test session scoper: s1
// opened #1 and #2, s2 opened #3.
func scopedUnits(t *testing.T, s *Store) (sessionScoper, Unit, Unit) {
	t.Helper()
	scoper := sessionScoper{created: map[string][]int{"s1": {1, 2}, "s2": {3}}}
	units := scope(t, s, scoper, "acme/demo")
	if len(units) != 2 {
		t.Fatalf("units %+v", units)
	}
	return scoper, units[0], units[1]
}

func refs(u Unit) []Ref {
	out := []Ref{}
	for _, m := range u.Members {
		out = append(out, m.Ref)
	}
	slices.SortFunc(out, func(a, b Ref) int { return strings.Compare(string(a.Type)+"\x00"+a.ID, string(b.Type)+"\x00"+b.ID) })
	return out
}

// A person's change makes a scoper's unit theirs: it stays a unit, its
// scoper's next run leaves it as it is and makes no second unit of the same
// work, and its review versions stay with its ID.
func TestAPersonsChangeSurvivesTheScoper(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	scoper, first, _ := scopedUnits(t, s)
	if err := s.Put(ctx, first.ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 1, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	name := "Ship the notes"
	g, err := s.UpdateWith(ctx, first.ID, func(g Group) (*string, []int, error) {
		if !slices.Equal(g.Members, []int{1, 2}) {
			t.Errorf("the unit read as a group: %+v", g)
		}
		return &name, []int{1, 4}, nil
	})
	if err != nil || g.Name != name || !slices.Equal(g.Members, []int{1, 4}) || g.Stack {
		t.Fatalf("changed %+v %v", g, err)
	}
	unit, err := chosenByID(ctx, s, first.ID)
	if err != nil || unit.Scoper != ScoperManual || unit.TakenFrom != scoper.Name() || unit.Kind != KindFeature || !slices.Contains(unit.Reasons, takenReason) {
		t.Fatalf("taken unit %+v %v", unit, err)
	}
	added := unit.Members[slices.IndexFunc(unit.Members, func(m Member) bool { return m.Ref == PullRequestRef(4) })]
	kept := unit.Members[slices.IndexFunc(unit.Members, func(m Member) bool { return m.Ref == PullRequestRef(1) })]
	if added.Method != methodAdded || kept.Method != "pr_created" || kept.AddedBy != ScoperManual {
		t.Fatalf("members %+v", unit.Members)
	}

	// The scoper's unit of s1 keeps only #2, which the person removed: it
	// is reviewed apart from the person's unit, never in it again.
	again := scope(t, s, scoper, "acme/demo")
	if len(again) != 2 || !slices.Equal(refs(again[0]), []Ref{PullRequestRef(2)}) {
		t.Fatalf("the scoper made the person's work again: %+v", again)
	}
	if after, err := chosenByID(ctx, s, first.ID); err != nil || after.Title != name || !slices.Equal(refs(after), refs(unit)) {
		t.Fatalf("the scoper changed the person's unit: %+v %v", after, err)
	}
	// A pull request s1 opens later gets a unit, without the person's members.
	scoper.created["s1"] = []int{1, 2, 5}
	again = scope(t, s, scoper, "acme/demo")
	if len(again) != 2 || !slices.Equal(refs(again[0]), []Ref{PullRequestRef(2), PullRequestRef(5)}) {
		t.Fatalf("s1's later pull request %+v", again)
	}
	if after, _ := chosenByID(ctx, s, first.ID); !slices.Equal(refs(after), refs(unit)) {
		t.Fatalf("the scoper changed the person's unit: %+v", after.Members)
	}
	// It is still a unit: the lookups find it, Get does not read it as a group.
	if units, err := s.ChosenOfPullRequest(ctx, "acme/demo", 4); err != nil || len(units) != 1 || units[0].ID != first.ID {
		t.Fatalf("units of #4 %+v %v", units, err)
	}
	if _, unit, err := s.Reviewable(ctx, first.ID); err != nil || unit == nil {
		t.Fatalf("reviewable %+v %v", unit, err)
	}
	if _, err := s.Get(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a unit read as a group: %v", err)
	}
	if latest, err := s.Latest(ctx, first.ID); err != nil || latest.Metadata.Version != 1 {
		t.Fatalf("its versions %+v %v", latest.Metadata, err)
	}
	// Switching the scoper removes its units, never the person's, which
	// holds its members against the new scoper too.
	if _, err := s.ReplaceUnits(ctx, "acme/demo", scoper.Name(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := chosenByID(ctx, s, first.ID); err != nil {
		t.Fatalf("switching the scoper removed the person's unit: %v", err)
	}
	other := scope(t, s, namedScoper{scoper, "test_other"}, "acme/demo")
	if len(other) != 2 || slices.ContainsFunc(other, func(u Unit) bool {
		return slices.ContainsFunc(u.Members, func(m Member) bool { return slices.Contains(refs(unit), m.Ref) })
	}) {
		t.Fatalf("another scoper made the person's work again: %+v", other)
	}
}

// namedScoper is a scoper under another name.
type namedScoper struct {
	sessionScoper
	name string
}

func (s namedScoper) Name() string { return s.name }

func TestRemovingAUnitsMembers(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	scoper, first, second := scopedUnits(t, s)
	keep := func(Group) (*string, []int, error) { return nil, nil, nil }
	if _, err := s.UpdateWith(ctx, first.ID, keep, SessionRef("s1")); err != nil {
		t.Fatal(err)
	}
	unit, _ := chosenByID(ctx, s, first.ID)
	if slices.Contains(refs(unit), SessionRef("s1")) || len(unit.Members) != 2 {
		t.Fatalf("members %+v", unit.Members)
	}
	// The removed session comes back neither in the unit nor in a new one.
	again := scope(t, s, scoper, "acme/demo")
	if len(again) != 1 || slices.ContainsFunc(again[0].Members, func(m Member) bool { return m.Ref == SessionRef("s1") }) {
		t.Fatalf("the scoper made the removed session's unit again: %+v", again)
	}
	if after, _ := chosenByID(ctx, s, first.ID); !slices.Equal(refs(after), refs(unit)) {
		t.Fatalf("the scoper changed the person's unit: %+v", after.Members)
	}
	var refused *InvalidError
	if _, err := s.UpdateWith(ctx, first.ID, keep, SessionRef("s9")); !errors.As(err, &refused) {
		t.Fatalf("removed a member it does not hold: %v", err)
	}
	if _, err := s.UpdateWith(ctx, first.ID, func(Group) (*string, []int, error) { return nil, []int{}, nil }); !errors.As(err, &refused) {
		t.Fatalf("left a unit without members: %v", err)
	}
	if _, err := s.UpdateWith(ctx, second.ID, keep, PullRequestRef(3)); !errors.As(err, &refused) {
		t.Fatalf("left a unit with a session and no pull request: %v", err)
	}
	if _, err := s.UpdateWith(ctx, first.ID, func(Group) (*string, []int, error) { return nil, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}, nil }); !errors.As(err, &refused) {
		t.Fatalf("held more pull requests than a review reads: %v", err)
	}
	// A person's group has its own members only.
	g, err := s.Create(ctx, "acme/demo", "Mine", []int{5, 6})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateWith(ctx, g.ID, keep, PullRequestRef(5)); !errors.As(err, &refused) {
		t.Fatalf("a group took remove: %v", err)
	}
}

// Combining keeps the unit's ID and versions and removes the other, whose
// scoper does not make it again; splitting makes a new unit of the members
// picked, which the scoper leaves too.
func TestCombiningAndSplittingUnits(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	scoper, first, second := scopedUnits(t, s)
	if err := s.Put(ctx, first.ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 1, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	g, _, err := s.Combine(ctx, first.ID, second.ID)
	if err != nil || g.ID != first.ID || !slices.Equal(g.Members, []int{1, 2, 3}) {
		t.Fatalf("combined %+v %v", g, err)
	}
	if _, err := chosenByID(ctx, s, second.ID); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("the other unit stayed: %v", err)
	}
	if latest, err := s.Latest(ctx, first.ID); err != nil || latest.Metadata.Version != 1 {
		t.Fatalf("its versions %+v %v", latest.Metadata, err)
	}
	if again := scope(t, s, scoper, "acme/demo"); len(again) != 0 {
		t.Fatalf("the scoper made combined work again: %+v", again)
	}

	split, err := s.Split(ctx, first.ID, "The notes page", []Ref{PullRequestRef(3), SessionRef("s2")})
	if err != nil || split.ID == first.ID || split.Name != "The notes page" || !slices.Equal(split.Members, []int{3}) {
		t.Fatalf("split %+v %v", split, err)
	}
	unit, err := chosenByID(ctx, s, split.ID)
	if err != nil || unit.Scoper != ScoperManual || unit.TakenFrom != scoper.Name() || unit.Kind != KindFeature {
		t.Fatalf("split unit %+v %v", unit, err)
	}
	if left, _ := chosenByID(ctx, s, first.ID); !slices.Equal(left.PullRequests(), []int{1, 2}) || slices.Contains(refs(left), SessionRef("s2")) {
		t.Fatalf("left %+v", left.Members)
	}
	if versions, err := s.Versions(ctx, split.ID); err != nil || len(versions) != 0 {
		t.Fatalf("the new unit has versions %+v %v", versions, err)
	}
	if again := scope(t, s, scoper, "acme/demo"); len(again) != 0 {
		t.Fatalf("the scoper made split work again: %+v", again)
	}
	if left, _ := chosenByID(ctx, s, first.ID); !slices.Equal(left.PullRequests(), []int{1, 2}) {
		t.Fatalf("the scoper changed the unit split from: %+v", left.Members)
	}
	if after, _ := chosenByID(ctx, s, split.ID); !slices.Equal(after.PullRequests(), []int{3}) || after.Title != "The notes page" {
		t.Fatalf("the scoper changed the split unit: %+v", after)
	}

	var refused *InvalidError
	if _, err := s.Split(ctx, split.ID, "All", []Ref{PullRequestRef(3), SessionRef("s2")}); !errors.As(err, &refused) {
		t.Fatalf("split off every member: %v", err)
	}
	if _, err := s.Split(ctx, first.ID, "Session", []Ref{SessionRef("s1")}); !errors.As(err, &refused) {
		t.Fatalf("split off a unit without a pull request: %v", err)
	}
	if _, _, err := s.Combine(ctx, first.ID, first.ID); !errors.As(err, &refused) {
		t.Fatalf("combined a unit with itself: %v", err)
	}
	group, err := s.Create(ctx, "acme/demo", "Mine", []int{5, 6})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Combine(ctx, first.ID, group.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("combined a group: %v", err)
	}
	// A person's group, unlike a unit taken over, keeps no work from a scoper.
	scoper.created["s3"] = []int{5}
	if again := scope(t, s, scoper, "acme/demo"); len(again) != 1 {
		t.Fatalf("a group kept a scoper's unit away: %+v", again)
	}
}

func TestEditingUnitsOverHTTP(t *testing.T) {
	f := newAPI(t)
	_, first, second := scopedUnits(t, f.store)
	status, raw := f.do(t, http.MethodPatch, "/api/groups/"+first.ID, `{"name":"Notes","remove":[{"type":"session","id":"s1"}]}`)
	var v View
	if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || v.Name != "Notes" || v.Unit == nil || v.Unit.Scoper != ScoperManual {
		t.Fatalf("patch %d %s", status, raw)
	}
	status, raw = f.do(t, http.MethodPost, "/api/groups/"+first.ID+"/combine", `{"unit":"`+second.ID+`"}`)
	if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || !slices.Equal(v.Members, []int{1, 2, 3}) || v.Unit == nil {
		t.Fatalf("combine %d %s", status, raw)
	}
	status, raw = f.do(t, http.MethodPost, "/api/groups/"+first.ID+"/split", `{"name":"Part","members":[{"type":"pull_request","id":"3"}]}`)
	if err := json.Unmarshal(raw, &v); status != http.StatusCreated || err != nil || v.ID == first.ID || !slices.Equal(v.Members, []int{3}) || v.Unit == nil {
		t.Fatalf("split %d %s", status, raw)
	}
	if status, raw := f.do(t, http.MethodPost, "/api/groups/missing/use", `{}`); status != http.StatusNotFound {
		t.Fatalf("use a missing unit %d %s", status, raw)
	}
	status, raw = f.do(t, http.MethodPost, "/api/groups/"+v.ID+"/use", `{}`)
	if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || v.Unit == nil || v.Unit.Scoper != ScoperManual {
		t.Fatalf("use %d %s", status, raw)
	}
	if status, raw := f.do(t, http.MethodPost, "/api/groups/"+first.ID+"/combine", `{"unit":"missing"}`); status != http.StatusNotFound {
		t.Fatalf("combine a missing unit %d %s", status, raw)
	}
	// A pull request joins only when the index has it open in the repository.
	f.heads[7] = "ccccccc"
	if status, raw := f.do(t, http.MethodPatch, "/api/groups/"+first.ID, `{"members":[1,2,9]}`); status != http.StatusBadRequest {
		t.Fatalf("added a pull request the index lacks %d %s", status, raw)
	}
	status, raw = f.do(t, http.MethodPatch, "/api/groups/"+first.ID, `{"members":[1,2,7]}`)
	if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || !slices.Equal(v.Members, []int{1, 2, 7}) {
		t.Fatalf("add an open pull request %d %s", status, raw)
	}
	// The split took work out of the unit: its scoper ran again after the
	// answer. No change took work from another unit.
	if changed, named := f.settle(); changed != 6 || len(named) != 1 || !slices.Equal(named[0], []string{"test_session"}) {
		t.Fatalf("changed %d times, rescoped %v", changed, named)
	}
}

// Using another grouping over HTTP runs the scopers of the units it
// replaced, so the work only they held has a unit at once.
func TestUsingAGroupingOverHTTP(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	feature, err := f.store.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Sync", Members: []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}}}})
	if err != nil {
		t.Fatal(err)
	}
	week, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: []Member{{Ref: PullRequestRef(1)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", map[int]bool{1: true, 2: true}); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, http.MethodPost, "/api/groups/"+week[0].ID+"/use", `{"from":"`+feature[0].ID+`"}`)
	var v View
	if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || v.ID != week[0].ID || v.Unit == nil || v.Unit.Scoper != ScoperManual {
		t.Fatalf("use %d %s", status, raw)
	}
	if changed, named := f.settle(); len(named) != 1 || !slices.Equal(named[0], []string{"feature"}) || changed != 1 {
		t.Fatalf("rescoped %v, changed %d", named, changed)
	}
	// The unit left is the person's candidate.
	if left, _ := f.store.Candidates(ctx, "acme/demo"); !slices.ContainsFunc(left, func(u Unit) bool {
		return u.ID == feature[0].ID && !u.Chosen && u.Scoper == ScoperManual && u.TakenFrom == "feature"
	}) {
		t.Fatalf("candidates %+v", left)
	}
}

// doneFacts reads the pull requests in merged as merged and the rest as
// open, as Store.Facts.
func doneFacts(merged ...int) func(context.Context, string, []int, []string, []string) (MemberFacts, error) {
	return func(_ context.Context, _ string, pulls []int, _, _ []string) (MemberFacts, error) {
		out := MemberFacts{Pulls: map[int]PullFacts{}}
		for _, n := range pulls {
			state := "open"
			if slices.Contains(merged, n) {
				state = "merged"
			}
			out.Pulls[n] = PullFacts{State: state}
		}
		return out, nil
	}
}

func pullMembers(numbers ...int) []Member {
	out := []Member{}
	for _, n := range numbers {
		out = append(out, Member{Ref: PullRequestRef(n), Method: "pr_created", Confidence: 1, Reason: "Opened in the session."})
	}
	return out
}

// A person's change takes from other units only the open work it adds: a
// rename takes none, so a sprint sharing only a merged pull request with the
// unit stays chosen, through later choices too. Adding an open pull request
// takes the choice from the unit holding it, whose scoper runs again; its
// run gives the rest of that unit's work a unit.
func TestAChangeTakesOnlyTheOpenWorkItAdds(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	f.store.Facts = doneFacts(9)
	open := openPulls(1, 5, 6)
	session, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Session A", Members: pullMembers(1, 9)}})
	if err != nil {
		t.Fatal(err)
	}
	sprint := Unit{Title: "Sprint", Members: pullMembers(9, 5, 6)}
	saved, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{sprint})
	if err != nil {
		t.Fatal(err)
	}
	sprint.ID = saved[0].ID
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", open); err != nil {
		t.Fatal(err)
	}
	shown := func(n int) []string {
		t.Helper()
		got, err := f.store.ChosenOfPullRequest(ctx, "acme/demo", n)
		if err != nil {
			t.Fatal(err)
		}
		return unitIDs(got)
	}
	a := session[0].ID
	if status, raw := f.do(t, http.MethodPatch, "/api/groups/"+a, `{"name":"Notes"}`); status != http.StatusOK {
		t.Fatalf("rename %d %s", status, raw)
	}
	for _, n := range []int{5, 6} {
		if !slices.Equal(shown(n), []string{sprint.ID}) {
			t.Fatalf("after the rename #%d is in %v", n, shown(n))
		}
	}
	if _, named := f.settle(); len(named) != 0 {
		t.Fatalf("a rename ran scopers %v", named)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", open); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(shown(5), []string{sprint.ID}) || !slices.Equal(shown(9), []string{a, sprint.ID}) {
		t.Fatalf("after choosing again #5 is in %v, #9 in %v", shown(5), shown(9))
	}

	f.heads[5] = "eeeeeee"
	if status, raw := f.do(t, http.MethodPatch, "/api/groups/"+a, `{"members":[1,9,5]}`); status != http.StatusOK {
		t.Fatalf("add %d %s", status, raw)
	}
	if _, named := f.settle(); !slices.Equal(shown(5), []string{a}) || len(named) != 1 || !slices.Equal(named[0], []string{"time_window"}) {
		t.Fatalf("after adding #5 it is in %v, rescoped %v", shown(5), named)
	}
	// The sprint scoper's run, as Rescope runs it, leaves out the person's
	// work: the rest of the sprint is a unit again.
	if _, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{sprint}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", open); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(shown(6), []string{sprint.ID}) || !slices.Equal(shown(5), []string{a}) {
		t.Fatalf("after the sprint's run #6 is in %v, #5 in %v", shown(6), shown(5))
	}
	// Merged #9 stays in the sprint as context: only open work is the person's.
	if rest, err := chosenByID(ctx, f.store, sprint.ID); err != nil || !slices.Equal(rest.PullRequests(), []int{6, 9}) {
		t.Fatalf("the sprint after its run %+v %v", rest, err)
	}
}

// Combining takes the other unit's open work: the units holding it lose the
// choice and their scopers run again. A unit sharing only merged work with
// it keeps the choice.
func TestCombiningTakesTheOtherUnitsOpenWork(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	f.store.Facts = doneFacts(9)
	units, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", []Unit{
		{Title: "A", Members: pullMembers(1)}, {Title: "B", Members: pullMembers(2, 9)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Sprint", Members: pullMembers(9, 6)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", openPulls(1, 2, 6)); err != nil {
		t.Fatal(err)
	}
	if status, raw := f.do(t, http.MethodPost, "/api/groups/"+units[0].ID+"/combine", `{"unit":"`+units[1].ID+`"}`); status != http.StatusOK {
		t.Fatalf("combine %d %s", status, raw)
	}
	if _, named := f.settle(); len(named) != 0 {
		t.Fatalf("rescoped %v", named)
	}
	if got, _ := f.store.ChosenOfPullRequest(ctx, "acme/demo", 6); len(got) != 1 || got[0].Title != "Sprint" {
		t.Fatalf("units of #6 %+v", got)
	}
}

// A unit keeps at least one open pull request or commit: a change that
// leaves it merged work alone is refused, as it would go away and a merged
// pull request cannot be added back.
func TestAUnitKeepsOpenWork(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	s.Facts = doneFacts(9)
	units, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "A", Members: append(pullMembers(1, 9), Member{Ref: SessionRef("s1"), Method: "session", Confidence: 1, Reason: "Its session."})}})
	if err != nil {
		t.Fatal(err)
	}
	id := units[0].ID
	var refused *InvalidError
	if _, err := s.UpdateWith(ctx, id, func(Group) (*string, []int, error) { return nil, []int{9}, nil }); !errors.As(err, &refused) || refused.Message != keepsOpenWork {
		t.Fatalf("removed the last open pull request: %v", err)
	}
	if _, err := s.UpdateWith(ctx, id, func(Group) (*string, []int, error) { return nil, nil, nil }, PullRequestRef(1)); !errors.As(err, &refused) {
		t.Fatalf("removed the last open pull request by ref: %v", err)
	}
	if _, err := s.Split(ctx, id, "Done", []Ref{PullRequestRef(9)}); !errors.As(err, &refused) {
		t.Fatalf("split off merged work alone: %v", err)
	}
	if _, err := s.Split(ctx, id, "Open", []Ref{PullRequestRef(1)}); !errors.As(err, &refused) {
		t.Fatalf("split off the open work, leaving merged work alone: %v", err)
	}
	if left, err := chosenByID(ctx, s, id); err != nil || !slices.Equal(left.PullRequests(), []int{1, 9}) {
		t.Fatalf("a refused change changed the unit: %+v %v", left, err)
	}
	// Removing the merged one, or anything but the open work, goes through.
	if g, err := s.UpdateWith(ctx, id, func(Group) (*string, []int, error) { return nil, []int{1}, nil }, SessionRef("s1")); err != nil || !slices.Equal(g.Members, []int{1}) {
		t.Fatalf("removed merged work %+v %v", g, err)
	}
}

// One of the person's units taking an open pull request from another of
// theirs: the other gives it up and keeps the rest, so no pull request is in
// two chosen units.
func TestAPersonsUnitGivesUpWhatAnotherOfTheirsTakes(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	_, first, second := scopedUnits(t, s)
	if _, err := s.UpdateWith(ctx, second.ID, func(Group) (*string, []int, error) { return nil, []int{3, 4}, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateWith(ctx, first.ID, func(Group) (*string, []int, error) { return nil, []int{1, 2, 4}, nil }); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ChosenOfPullRequest(ctx, "acme/demo", 4); !slices.Equal(unitIDs(got), []string{first.ID}) {
		t.Fatalf("#4 is in %v", unitIDs(got))
	}
	if other, err := chosenByID(ctx, s, second.ID); err != nil || !slices.Equal(other.PullRequests(), []int{3}) {
		t.Fatalf("the other unit %+v %v", other, err)
	}
}

// A change that would leave another of the person's units no open work is
// refused, naming it: the person combines that unit instead.
func TestAChangeKeepsAnotherOfThePersonsUnitsOpenWork(t *testing.T) {
	ctx := context.Background()
	for name, second := range map[string][]int{"only merged work left": {3, 4}, "nothing left": {4}} {
		s := openStore(t)
		s.Facts = doneFacts(3)
		_, first, other := scopedUnits(t, s)
		if _, err := s.UpdateWith(ctx, other.ID, func(Group) (*string, []int, error) { return nil, second, nil }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var refused *InvalidError
		if _, err := s.UpdateWith(ctx, first.ID, func(Group) (*string, []int, error) { return nil, []int{1, 2, 4}, nil }); !errors.As(err, &refused) || !strings.Contains(refused.Message, "combine") {
			t.Fatalf("%s: took the other unit's last open work: %v", name, err)
		}
		if kept, err := chosenByID(ctx, s, other.ID); err != nil || !slices.Equal(kept.PullRequests(), second) {
			t.Fatalf("%s: the other unit %+v %v", name, kept, err)
		}
		if g, _, err := s.Combine(ctx, first.ID, other.ID); err != nil || !slices.Contains(g.Members, 4) {
			t.Fatalf("%s: combine %+v %v", name, g, err)
		}
	}
}

// A candidate the person keeps after "Use this grouping" stays one when
// they change it: it takes no work from the unit they chose.
func TestChangingAKeptCandidateKeepsTheChoice(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	feature, err := s.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Sync", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	week, err := s.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pullMembers(1, 5)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", openPulls(1, 2, 5)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UseUnit(ctx, week[0].ID, feature[0].ID); err != nil {
		t.Fatal(err)
	}
	name := "Sync, kept"
	if _, err := s.UpdateWith(ctx, feature[0].ID, func(Group) (*string, []int, error) { return &name, []int{1}, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Split(ctx, week[0].ID, "Five", []Ref{PullRequestRef(5)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ChosenOfPullRequest(ctx, "acme/demo", 1); !slices.Equal(unitIDs(got), []string{week[0].ID}) {
		t.Fatalf("#1 is in %v", unitIDs(got))
	}
	if chosen, err := chosenByID(ctx, s, week[0].ID); err != nil || !slices.Equal(chosen.PullRequests(), []int{1}) {
		t.Fatalf("the chosen unit %+v %v", chosen, err)
	}
	candidates, _ := s.Candidates(ctx, "acme/demo")
	if !slices.ContainsFunc(candidates, func(u Unit) bool { return u.ID == feature[0].ID && !u.Chosen && u.Title == name }) {
		t.Fatalf("candidates %+v", candidates)
	}
}

// A candidate the person keeps stays one when split, and becomes the chosen
// unit when a chosen unit is combined into it, so that unit's work stays in
// a chosen unit.
func TestSplittingAndCombiningIntoAKeptCandidate(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	feature, err := s.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Sync", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	week, err := s.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pullMembers(1, 5)}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Session", Members: pullMembers(7, 8)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", openPulls(1, 2, 5, 7, 8)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UseUnit(ctx, week[0].ID, feature[0].ID); err != nil {
		t.Fatal(err)
	}
	shown := func(n int) []string {
		got, _ := s.ChosenOfPullRequest(ctx, "acme/demo", n)
		return unitIDs(got)
	}
	part, err := s.Split(ctx, feature[0].ID, "Two", []Ref{PullRequestRef(2)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(shown(1), []string{week[0].ID}) || len(shown(2)) != 0 {
		t.Fatalf("after splitting the candidate #1 is in %v, #2 in %v", shown(1), shown(2))
	}
	if _, _, err := s.Combine(ctx, part.ID, session[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{2, 7, 8} {
		if !slices.Equal(shown(n), []string{part.ID}) {
			t.Fatalf("after combining #%d is in %v", n, shown(n))
		}
	}
	if !slices.Equal(shown(1), []string{week[0].ID}) {
		t.Fatalf("#1 is in %v", shown(1))
	}
}

// Splitting a scoper's unit not chosen takes the open work of both parts,
// as any change of such a unit does.
func TestSplittingAUnitNotChosenTakesItsWork(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	issue, err := s.ReplaceUnits(ctx, "acme/widgets", "linear_issue", []Unit{{Title: "Issue", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.ReplaceUnits(ctx, "acme/widgets", "linear_project", []Unit{{Title: "Project", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2)); err != nil {
		t.Fatal(err)
	}
	part, err := s.Split(ctx, project[0].ID, "Two", []Ref{PullRequestRef(2)})
	if err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{1: project[0].ID, 2: part.ID} {
		if got, _ := s.ChosenOfPullRequest(ctx, "acme/widgets", n); !slices.Equal(unitIDs(got), []string{want}) {
			t.Fatalf("#%d is in %v, want %s (the issue was %s)", n, unitIDs(got), want, issue[0].ID)
		}
	}
}

// Combining a chosen unit into one not chosen makes it chosen and takes its
// open work: a scoper's unit holding it is chosen no more, and the person's
// unit holding it gives it up.
func TestCombiningIntoAUnitNotChosenTakesItsWork(t *testing.T) {
	ctx := context.Background()
	shown := func(s *Store, n int) []string {
		got, _ := s.ChosenOfPullRequest(ctx, "acme/demo", n)
		return unitIDs(got)
	}
	// A: a scoper's unit not chosen.
	s := openStore(t)
	if _, err := s.ReplaceUnits(ctx, "acme/demo", "linear_issue", []Unit{{Title: "Issue", Members: pullMembers(1, 2)}}); err != nil {
		t.Fatal(err)
	}
	project, err := s.ReplaceUnits(ctx, "acme/demo", "linear_project", []Unit{{Title: "Project", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Session", Members: pullMembers(7)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", openPulls(1, 2, 7)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Combine(ctx, project[0].ID, session[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 7} {
		if !slices.Equal(shown(s, n), []string{project[0].ID}) {
			t.Fatalf("A: #%d is in %v", n, shown(s, n))
		}
	}

	// B: a candidate the person keeps, beside the unit they chose.
	s = openStore(t)
	feature, err := s.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Sync", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	week, err := s.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pullMembers(1, 5)}})
	if err != nil {
		t.Fatal(err)
	}
	session, err = s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Session", Members: pullMembers(7)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", openPulls(1, 2, 5, 7)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UseUnit(ctx, week[0].ID, feature[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Combine(ctx, feature[0].ID, session[0].ID); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{1: feature[0].ID, 2: feature[0].ID, 7: feature[0].ID, 5: week[0].ID} {
		if !slices.Equal(shown(s, n), []string{want}) {
			t.Fatalf("B: #%d is in %v, want %s", n, shown(s, n), want)
		}
	}
}

// A change of a candidate the person keeps answers its view, though it
// stays not chosen.
func TestChangingAKeptCandidateOverHTTP(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	feature, err := f.store.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Sync", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	week, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pullMembers(1)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.UseUnit(ctx, week[0].ID, feature[0].ID); err != nil {
		t.Fatal(err)
	}
	if status, raw := f.do(t, http.MethodPatch, "/api/groups/"+feature[0].ID, `{"name":"Sync, kept"}`); status != http.StatusOK {
		t.Fatalf("rename %d %s", status, raw)
	}
	status, raw := f.do(t, http.MethodPost, "/api/groups/"+feature[0].ID+"/split", `{"name":"Two","members":[{"type":"pull_request","id":"2"}]}`)
	var v View
	if err := json.Unmarshal(raw, &v); status != http.StatusCreated || err != nil || v.ID == "" || !slices.Equal(v.Members, []int{2}) {
		t.Fatalf("split %d %s", status, raw)
	}
	f.settle()
}

// A change of members leaves no claim of the scoper's that no longer holds:
// the unit's reasons say a person changed it, and a unit split off says
// where it came from as its intent. A rename alone keeps them.
func TestAChangeOfMembersReplacesTheScopersReasons(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	_, first, _ := scopedUnits(t, s)
	scopers := first.Reasons
	if len(scopers) == 0 {
		t.Fatal("the scoper gave no reasons")
	}
	name := "Ship the notes"
	if _, err := s.UpdateWith(ctx, first.ID, func(Group) (*string, []int, error) { return &name, nil, nil }); err != nil {
		t.Fatal(err)
	}
	// A scoper's reasons may name its title ("The title and intent are the
	// feature's."): a rename replaces them too.
	if u, _ := chosenByID(ctx, s, first.ID); !slices.Equal(u.Reasons, []string{takenReason}) {
		t.Fatalf("renamed: reasons %q", u.Reasons)
	}
	if _, err := s.UpdateWith(ctx, first.ID, func(g Group) (*string, []int, error) { return nil, append(g.Members, 4), nil }); err != nil {
		t.Fatal(err)
	}
	if u, _ := chosenByID(ctx, s, first.ID); !slices.Equal(u.Reasons, []string{takenReason}) {
		t.Fatalf("members changed: reasons %q", u.Reasons)
	}
	split, err := s.Split(ctx, first.ID, "Two", []Ref{PullRequestRef(2)})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := chosenByID(ctx, s, split.ID)
	if u.Intent != "Split from “Ship the notes”." || !slices.Equal(u.Reasons, []string{takenReason}) {
		t.Fatalf("split unit: intent %q reasons %q", u.Intent, u.Reasons)
	}
	if left, _ := chosenByID(ctx, s, first.ID); left.Intent != first.Intent || !slices.Equal(left.Reasons, []string{takenReason}) {
		t.Fatalf("unit split from: intent %q reasons %q", left.Intent, left.Reasons)
	}
}

// A unit combined into another leads to it, through later combines too; a
// live unit, or one removed otherwise, leads nowhere, and one removed
// otherwise says it was removed.
func TestACombinedUnitLeadsToTheUnitItWentInto(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	_, first, second := scopedUnits(t, s)
	if _, err := s.CombinedInto(ctx, first.ID); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("a live unit led somewhere: %v", err)
	}
	if _, _, err := s.Combine(ctx, first.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	if into, err := s.CombinedInto(ctx, second.ID); err != nil || into.ID != first.ID {
		t.Fatalf("combined into %+v %v", into, err)
	}
	third, err := s.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Third", Members: pullMembers(9)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Combine(ctx, third[0].ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if into, err := s.CombinedInto(ctx, second.ID); err != nil || into.ID != third[0].ID {
		t.Fatalf("through two combines %+v %v", into, err)
	}
	if _, err := s.CombinedInto(ctx, "missing"); !errors.Is(err, ErrUnitNotFound) || errors.Is(err, ErrUnitRemoved) {
		t.Fatalf("a missing unit led somewhere: %v", err)
	}
	// A unit its scoper dropped was a unit, and says so.
	gone, err := s.ReplaceUnits(ctx, "acme/demo", "linear", []Unit{{Title: "Gone", Members: pullMembers(11)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceUnits(ctx, "acme/demo", "linear", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CombinedInto(ctx, gone[0].ID); !errors.Is(err, ErrUnitRemoved) || !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("a removed unit: %v", err)
	}
}

// A rename rewrites only the choices of the units not chosen that share the
// unit's open work, saying the person's change won.
func TestARenameRewritesOnlyItsAlternativesChoices(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	session, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Retry", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	week, err := s.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pullMembers(1, 5)}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Other", Members: pullMembers(9)}})
	if err != nil {
		t.Fatal(err)
	}
	old := `"Retry" (agent session) was chosen over it.`
	for _, id := range []string{week[0].ID, other[0].ID} {
		if _, err := s.db.ExecContext(ctx, `UPDATE units SET chosen=0, choice=? WHERE id=?`, old+" It covers more.", id); err != nil {
			t.Fatal(err)
		}
	}
	name := "Retry uploads"
	if _, err := s.UpdateWith(ctx, session[0].ID, func(Group) (*string, []int, error) { return &name, nil, nil }); err != nil {
		t.Fatal(err)
	}
	choice := func(id string) string {
		var c string
		if err := s.db.QueryRowContext(ctx, `SELECT choice FROM units WHERE id=?`, id).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if got := choice(week[0].ID); got != `"Retry uploads" (agent session, yours) was chosen over it. `+personWins {
		t.Errorf("the alternative's choice = %q", got)
	}
	if got := choice(other[0].ID); got != old+" It covers more." {
		t.Errorf("a unit sharing no work had its choice rewritten: %q", got)
	}
}
