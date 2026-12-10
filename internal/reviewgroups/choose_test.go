package reviewgroups

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// candidate is a unit of scoper holding pull requests pulls.
func candidate(id, scoper, title string, pulls ...int) Unit {
	u := Unit{ID: id, Repository: "acme/widgets", Scoper: scoper, Title: title, Chosen: true, CreatedAt: time.Unix(0, 0)}
	for _, n := range pulls {
		u.Members = append(u.Members, Member{Ref: PullRequestRef(n), Method: "test", Confidence: 1})
	}
	return u
}

func openPulls(numbers ...int) map[int]bool {
	out := map[int]bool{}
	for _, n := range numbers {
		out[n] = true
	}
	return out
}

func chosenIDs(units []Unit) []string {
	out := []string{}
	for _, u := range units {
		if u.Chosen {
			out = append(out, u.ID)
		}
	}
	slices.Sort(out)
	return out
}

func TestChooseScoring(t *testing.T) {
	for _, tc := range []struct {
		name   string
		units  []Unit
		open   map[int]bool
		chosen []string
	}{{
		name:   "the firmer link wins at equal coverage",
		units:  []Unit{candidate("p", "linear_project", "Project", 1, 2), candidate("i", "linear_issue", "Issue", 1, 2)},
		open:   openPulls(1, 2),
		chosen: []string{"i"},
	}, {
		name: "coverage outweighs a step of firmness",
		units: []Unit{
			candidate("f", "feature", "Feature", 1, 2, 3, 4),
			candidate("s1", "session", "Session one", 1, 2),
			candidate("s2", "session", "Session two", 3, 4),
		},
		open:   openPulls(1, 2, 3, 4),
		chosen: []string{"f"},
	}, {
		name: "a sprint gets no coverage over a firmer unit's work",
		units: []Unit{
			candidate("w", "time_window", "Week", 1, 2, 3, 4, 5, 6, 7, 8),
			candidate("s", "session", "Session", 1),
		},
		open:   openPulls(1, 2, 3, 4, 5, 6, 7, 8),
		chosen: []string{"s"},
	}, {
		name: "an issue unit wins over its project unit, even with one pull request",
		units: []Unit{
			candidate("i", "linear_issue", "Issue", 1),
			candidate("p", "linear_project", "Project", 1, 2, 3, 4, 5, 6),
		},
		open:   openPulls(1, 2, 3, 4, 5, 6),
		chosen: []string{"i"},
	}, {
		name: "a whole unit holding all of a firmer unit's work and more wins",
		units: []Unit{
			candidate("i", "linear_issue", "Issue", 1),
			candidate("f", "feature", "Feature", 1, 2),
		},
		open:   openPulls(1, 2),
		chosen: []string{"f"},
	}, {
		name: "a project holding all of a feature's work and more wins",
		units: []Unit{
			candidate("f", "feature", "Feature", 1, 2),
			candidate("p", "linear_project", "Project", 1, 2, 3),
		},
		open:   openPulls(1, 2, 3),
		chosen: []string{"p"},
	}, {
		name: "a project holding all of a session's work and more wins",
		units: []Unit{
			candidate("s", "session", "Session", 1, 2),
			candidate("p", "linear_project", "Project", 1, 2, 3),
		},
		open:   openPulls(1, 2, 3),
		chosen: []string{"p"},
	}, {
		name: "a project holding an issue unit's work is not raised by holding more",
		units: []Unit{
			candidate("i", "linear_issue", "Issue", 1),
			candidate("f", "feature", "Feature", 1, 2),
			candidate("p", "linear_project", "Project", 1, 2, 3),
		},
		open:   openPulls(1, 2, 3),
		chosen: []string{"f"},
	}, {
		name: "a split loses to the whole",
		units: []Unit{
			candidate("f", "feature", "Sync (1 of 3)", 1, 2, 3, 4, 5, 6, 7, 8),
			candidate("p", "linear_project", "Sync", 1, 2, 3, 4, 5, 6, 7, 8),
		},
		open:   openPulls(1, 2, 3, 4, 5, 6, 7, 8),
		chosen: []string{"p"},
	}, {
		name: "a catch-all project loses to the features it packs",
		units: []Unit{
			candidate("p", "linear_project", "Sync: Store and 2 more", 1, 2, 3, 4),
			candidate("a", "feature", "Store", 1, 2),
			candidate("b", "feature", "Blobs", 3, 4),
		},
		open:   openPulls(1, 2, 3, 4),
		chosen: []string{"a", "b"},
	}, {
		name: "done work stays in one unit without keeping open work out",
		units: []Unit{
			candidate("a", "session", "A", 1),
			candidate("b", "linear_issue", "B", 2),
			candidate("c", "feature", "C", 2, 3),
			candidate("e", "time_window", "E", 2),
			{ID: "d", Scoper: "session", Title: "Sessions alone", Members: []Member{{Ref: SessionRef("s")}}},
		},
		open:   openPulls(1, 3),
		chosen: []string{"a", "b", "c", "d"},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			got := Choose(tc.units, tc.open)
			if ids := chosenIDs(got); !slices.Equal(ids, tc.chosen) {
				t.Fatalf("chosen %v, want %v: %+v", ids, tc.chosen, got)
			}
			// Each open pull request is in one chosen unit at most.
			seen := map[Ref]string{}
			for _, u := range got {
				for _, m := range u.Members {
					if !u.Chosen || !tc.open[pullNumber(m.Ref)] {
						continue
					}
					if prev, ok := seen[m.Ref]; ok {
						t.Fatalf("#%s is in %s and %s", m.ID, prev, u.ID)
					}
					seen[m.Ref] = u.ID
				}
			}
		})
	}
}

func TestChooseRecordsWhy(t *testing.T) {
	got := Choose([]Unit{candidate("p", "linear_project", "Project", 1, 2), candidate("i", "linear_issue", "Issue", 1, 2)}, openPulls(1, 2))
	if got[1].Choice != `Chosen over "Project" (Linear project).` || got[0].Choice != `"Issue" (Linear issue) was chosen over it. A Linear issue wins over its project.` {
		t.Fatalf("choices %q, %q", got[0].Choice, got[1].Choice)
	}
	if again := Choose(got, openPulls(1, 2)); !slices.Equal(chosenIDs(again), []string{"i"}) || again[1].Choice != got[1].Choice {
		t.Fatalf("a second run chose %v: %+v", chosenIDs(again), again)
	}
}

func TestChooseKeepsTheCurrentChoice(t *testing.T) {
	// The project unit holds one open pull request more than the feature:
	// enough to win a fresh choice, not to replace the feature.
	// A new unit is stored chosen, without a choice: it gets no bonus.
	project := candidate("p", "linear_project", "Project", 1, 2, 3, 4, 5)
	feature := candidate("f", "feature", "Feature", 1, 2, 3, 6)
	feature.Choice = "No other unit holds its work."
	if got := Choose([]Unit{project, feature}, openPulls(1, 2, 3, 4, 5, 6)); !slices.Equal(chosenIDs(got), []string{"f"}) {
		t.Fatalf("chosen %v, want the current feature", chosenIDs(got))
	}
	feature.Choice = ""
	if got := Choose([]Unit{project, feature}, openPulls(1, 2, 3, 4, 5, 6)); !slices.Equal(chosenIDs(got), []string{"p"}) {
		t.Fatalf("fresh choice %v, want the project", chosenIDs(got))
	}
	feature.Choice = "No other unit holds its work."
	// A clearly better unit replaces the current one.
	issue := candidate("i", "linear_issue", "Issue", 1, 2, 3, 4, 5)
	if got := Choose([]Unit{project, feature, issue}, openPulls(1, 2, 3, 4, 5, 6)); !slices.Equal(chosenIDs(got), []string{"i"}) {
		t.Fatalf("chosen %v, want the issue", chosenIDs(got))
	}
}

func TestChooseAPersonsUnitWins(t *testing.T) {
	person := candidate("m", ScoperManual, "Mine", 2)
	person.TakenFrom = "time_window"
	other := candidate("m2", ScoperManual, "Also mine", 2, 3)
	other.TakenFrom = "session"
	// The window shares only #5, merged, with the person's unit: it keeps
	// its open #6. One holding only merged #5 is no unit.
	window := candidate("w", "time_window", "Window", 5, 6)
	merged := candidate("f", "feature", "Merged", 5)
	person.Members = append(person.Members, Member{Ref: PullRequestRef(5)})
	got := Choose([]Unit{candidate("i", "linear_issue", "Issue", 1, 2), person, other, candidate("s", "session", "Session", 4), window, merged}, openPulls(1, 2, 3, 4, 6))
	if ids := chosenIDs(got); !slices.Equal(ids, []string{"m", "m2", "s", "w"}) {
		t.Fatalf("chosen %v", ids)
	}
	if got[1].Choice != `A person changed it. Chosen over "Issue" (Linear issue), "Merged" (feature).` {
		t.Fatalf("choice %q", got[1].Choice)
	}
}

func TestChosenUnitsAreTheOnlyOnesShown(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	issue, err := s.ReplaceUnits(ctx, "acme/widgets", "linear_issue", []Unit{{Title: "Issue", Members: []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}}}})
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.ReplaceUnits(ctx, "acme/widgets", "linear_project", []Unit{{Title: "Project", Members: []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := s.ChooseUnits(ctx, "Acme/Widgets", openPulls(1, 2)); err != nil || !changed {
		t.Fatalf("choose: %v, %v", changed, err)
	}
	if changed, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2)); err != nil || changed {
		t.Fatalf("a second choice changed: %v, %v", changed, err)
	}
	want := []string{issue[0].ID}
	listed, _ := s.Units(ctx, "acme/widgets", "")
	all, _ := s.AllUnits(ctx)
	ofPull, _ := s.UnitsOfPullRequest(ctx, "acme/widgets", 1)
	for name, got := range map[string][]Unit{"Units": listed, "AllUnits": all, "UnitsOfPullRequest": ofPull} {
		if !slices.Equal(unitIDs(got), want) {
			t.Fatalf("%s = %v, want %v", name, unitIDs(got), want)
		}
	}
	if !strings.Contains(listed[0].Choice, "Chosen over") {
		t.Fatalf("choice %q", listed[0].Choice)
	}
	// The scoper still reads its unit, not chosen, so it keeps its ID.
	if own, _ := s.Units(ctx, "acme/widgets", "linear_project"); len(own) != 1 || own[0].Chosen {
		t.Fatalf("the project scoper's units %+v", own)
	}
	if _, err := chosenByID(ctx, s, project[0].ID); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("unit not chosen: %v", err)
	}
	if _, _, err := s.Reviewable(ctx, project[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("review of a unit not chosen: %v", err)
	}
	// A review that finishes after its unit lost the choice is kept.
	if err := s.Put(ctx, project[0].ID, 0, groupReview(t, "acme/widgets", 1, ReviewedMember{Number: 1, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatalf("a finished review of a unit not chosen: %v", err)
	}
	// A person renaming the project unit makes it the choice at once.
	name := "Our project"
	rename := func(Group) (*string, []int, error) { return &name, nil, nil }
	if _, err := s.UpdateWith(ctx, project[0].ID, rename); err != nil {
		t.Fatal(err)
	}
	if shown, _ := chosenIn(ctx, s, "acme/widgets"); !slices.Equal(unitIDs(shown), []string{project[0].ID}) {
		t.Fatalf("after the person's edit %v, want the project's %s", unitIDs(shown), project[0].ID)
	}
}

// Using a candidate ("Use this grouping") makes it the person's and chosen:
// the unit chosen before is a candidate, keeps its review, and is listed on
// the new unit's page. The choice holds through scoper runs and choices,
// and the person can switch back.
func TestUsingAnotherGrouping(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	members := []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}}
	// run is a scoper's run that groups #1 and #2 again, in the unit it
	// made before when it still has it.
	run := func(scoper string) []Unit {
		t.Helper()
		unit := Unit{Title: scoper, Members: members}
		if own, _ := s.Units(ctx, "acme/widgets", scoper); len(own) > 0 {
			unit.ID = own[0].ID
		}
		saved, err := s.ReplaceUnits(ctx, "acme/widgets", scoper, []Unit{unit})
		if err != nil {
			t.Fatalf("%s: %v", scoper, err)
		}
		return saved
	}
	rerun := func() {
		t.Helper()
		run("linear_issue")
		run("linear_project")
		if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2)); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(want string) {
		t.Helper()
		if got, _ := s.ChosenOfPullRequest(ctx, "acme/widgets", 1); !slices.Equal(unitIDs(got), []string{want}) {
			t.Fatalf("units of #1 %v, want %s", unitIDs(got), want)
		}
	}
	issue, project := run("linear_issue")[0], run("linear_project")[0]
	if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, issue.ID, 0, groupReview(t, "acme/widgets", 1, ReviewedMember{Number: 1, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	chosen, _ := chosenByID(ctx, s, issue.ID)
	if alts, err := s.Alternatives(ctx, chosen); err != nil || !slices.Equal(unitIDs(alts), []string{project.ID}) || alts[0].Choice != `"linear_issue" (Linear issue) was chosen over it. A Linear issue wins over its project.` {
		t.Fatalf("alternatives %+v %v", alts, err)
	}

	if _, _, err := s.UseUnit(ctx, project.ID, issue.ID); err != nil {
		t.Fatal(err)
	}
	shown(project.ID)
	used, err := chosenByID(ctx, s, project.ID)
	if err != nil || used.Scoper != ScoperManual || used.TakenFrom != "linear_project" {
		t.Fatalf("used unit %+v %v", used, err)
	}
	if alts, _ := s.Alternatives(ctx, used); !slices.Equal(unitIDs(alts), []string{issue.ID}) {
		t.Fatalf("alternatives after the switch %v", unitIDs(alts))
	}
	rerun()
	shown(project.ID)
	// The issue's unit, the person's now, stays whole, a candidate.
	if alts, _ := s.Alternatives(ctx, used); !slices.Equal(unitIDs(alts), []string{issue.ID}) {
		t.Fatalf("alternatives after the scopers ran %v", unitIDs(alts))
	}
	if latest, err := s.Latest(ctx, issue.ID); err != nil || latest.Metadata.Version != 1 {
		t.Fatalf("the unit chosen before lost its review: %+v %v", latest.Metadata, err)
	}

	// Back to the issue's unit: the person's earlier choice gives way.
	if _, _, err := s.UseUnit(ctx, issue.ID, project.ID); err != nil {
		t.Fatal(err)
	}
	shown(issue.ID)
	rerun()
	shown(issue.ID)
	back, _ := chosenByID(ctx, s, issue.ID)
	if alts, _ := s.Alternatives(ctx, back); !slices.Equal(unitIDs(alts), []string{project.ID}) {
		t.Fatalf("alternatives after switching back %v", unitIDs(alts))
	}
	if _, _, err := s.UseUnit(ctx, "missing", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("using a missing unit: %v", err)
	}
}

func TestChooseLeavesAPersonsUnitTheyChoseAgainst(t *testing.T) {
	// The person used "Between" over "Mine before", then "Mine now" over
	// "Between": the unit kept first names the unit chosen now, not
	// "Between".
	before := candidate("m", ScoperManual, "Mine before", 1, 2)
	before.TakenFrom, before.Chosen, before.Choice = "feature", false, `"Between" (sprint, yours) was chosen over it. A unit a person changed wins.`
	between := candidate("b", ScoperManual, "Between", 1, 2)
	between.TakenFrom, between.Chosen, between.Choice = "time_window", false, `"Mine now" (Linear issue, yours) was chosen over it. A unit a person changed wins.`
	now := candidate("n", ScoperManual, "Mine now", 1, 2)
	now.TakenFrom = "linear_issue"
	// One whose open work is done names no unit.
	done := candidate("d", ScoperManual, "Done", 3)
	done.TakenFrom, done.Chosen, done.Choice = "session", false, before.Choice
	got := Choose([]Unit{before, between, now, candidate("s", "session", "Session", 2), done}, openPulls(1, 2))
	if ids := chosenIDs(got); !slices.Equal(ids, []string{"n"}) ||
		got[0].Choice != between.Choice || got[1].Choice != between.Choice || got[4].Choice != keptChoice ||
		got[2].Choice != `A person changed it. Chosen over "Mine before" (feature, yours), "Between" (sprint, yours), "Session" (agent session).` {
		t.Fatalf("chosen %v: %+v", ids, got)
	}
}

// A unit holding only merged work keeps the choice made before: a new
// unit holding some of that work never takes it, however it scores, and
// one not chosen stays so. Only a person's unit takes its work.
func TestChooseKeepsTheChoiceOfAUnitWithNoOpenWork(t *testing.T) {
	session := candidate("s", "session", "Session", 1, 2, 3)
	session.Choice = "No other unit holds its work."
	issue := candidate("i", "linear_issue", "Issue", 3)
	lost := candidate("l", "feature", "Lost", 1)
	lost.Chosen, lost.Choice = false, `"Session" (agent session) was chosen over it. The firmer link wins: agent session.`
	got := Choose([]Unit{session, issue, lost}, openPulls())
	stays := `"Session" (agent session) was chosen over it. The unit chosen before stays.`
	if ids := chosenIDs(got); !slices.Equal(ids, []string{"s"}) || got[2].Choice != stays || got[1].Choice != stays {
		t.Fatalf("chosen %v: %+v", ids, got)
	}
	// A second run keeps it, now that the issue has a choice too.
	if again := Choose(got, openPulls()); !slices.Equal(chosenIDs(again), []string{"s"}) {
		t.Fatalf("a second run chose %v", chosenIDs(again))
	}
	// A unit of the person's holding its work wins over it.
	mine := candidate("m", ScoperManual, "Mine", 2, 4)
	mine.TakenFrom = "feature"
	got = Choose([]Unit{session, mine}, openPulls(4))
	if ids := chosenIDs(got); !slices.Equal(ids, []string{"m"}) || got[0].Choice != chosenOver(mine)+" "+personWins {
		t.Fatalf("chosen %v: %+v", ids, got)
	}
}

// Using a unit that holds part of the chosen unit's work, and back, round
// after round: the unit left keeps all its members and its review, as the
// person's candidate, the rest of its work gets a unit from its scoper's
// run, and no round leaves another unit behind.
func TestUsingAGroupingOfPartOfTheWork(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	pulls := func(numbers ...int) []Member {
		out := []Member{}
		for _, n := range numbers {
			out = append(out, Member{Ref: PullRequestRef(n)})
		}
		return out
	}
	// run is a scoper's run, in the unit it made before when it has one.
	run := func(scoper, title string, members []Member) []Unit {
		t.Helper()
		unit := Unit{Title: title, Members: members}
		if own, _ := s.Units(ctx, "acme/widgets", scoper); len(own) > 0 {
			unit.ID = own[0].ID
		}
		saved, err := s.ReplaceUnits(ctx, "acme/widgets", scoper, []Unit{unit})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2, 3, 4)); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	shown := func(n int) []string {
		got, _ := s.ChosenOfPullRequest(ctx, "acme/widgets", n)
		return unitIDs(got)
	}
	sync := run("feature", "Sync", pulls(1, 2, 3, 4))[0]
	week := run("time_window", "Week", pulls(1, 2))[0]
	if err := s.Put(ctx, sync.ID, 0, groupReview(t, "acme/widgets", 1, ReviewedMember{Number: 1, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	for round := range 3 {
		if _, _, err := s.UseUnit(ctx, week.ID, sync.ID); err != nil {
			t.Fatal(err)
		}
		// The feature scoper makes a unit of the work the week does not
		// hold: Sync is the person's now.
		rest := run("feature", "Sync", pulls(1, 2, 3, 4))
		if len(rest) != 1 || rest[0].ID == sync.ID || !slices.Equal(refs(rest[0]), []Ref{PullRequestRef(3), PullRequestRef(4)}) {
			t.Fatalf("round %d: the feature scoper's run %+v", round, rest)
		}
		run("time_window", "Week", pulls(1, 2))
		if !slices.Equal(shown(1), []string{week.ID}) || !slices.Equal(shown(3), []string{rest[0].ID}) {
			t.Fatalf("round %d: units of #1 %v, of #3 %v", round, shown(1), shown(3))
		}
		chosen, _ := chosenByID(ctx, s, week.ID)
		alts, _ := s.Alternatives(ctx, chosen)
		if !slices.Equal(unitIDs(alts), []string{sync.ID}) || len(alts[0].Members) != 4 {
			t.Fatalf("round %d: alternatives of the week %+v", round, alts)
		}
		if latest, err := s.Latest(ctx, sync.ID); err != nil || latest.Metadata.Version != 1 {
			t.Fatalf("round %d: the unit left lost its review: %+v %v", round, latest.Metadata, err)
		}

		// Back to the whole of Sync: the feature scoper's unit of the rest
		// goes, the week is the person's candidate.
		if _, _, err := s.UseUnit(ctx, sync.ID, week.ID); err != nil {
			t.Fatal(err)
		}
		run("feature", "Sync", pulls(1, 2, 3, 4))
		run("time_window", "Week", pulls(1, 2))
		for _, n := range []int{1, 2, 3, 4} {
			if !slices.Equal(shown(n), []string{sync.ID}) {
				t.Fatalf("round %d: units of #%d %v after switching back", round, n, shown(n))
			}
		}
		chosen, _ = chosenByID(ctx, s, sync.ID)
		if alts, _ := s.Alternatives(ctx, chosen); !slices.Equal(unitIDs(alts), []string{week.ID}) {
			t.Fatalf("round %d: alternatives of Sync %v", round, unitIDs(alts))
		}
	}
}

// The other groupings of a unit's work share its open work: a unit not
// chosen that shares only a merged pull request with it is about other work,
// and using another grouping leaves the units sharing only merged work with
// it chosen.
func TestAlternativesShareOpenWork(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	s.Facts = doneFacts(9)
	open := openPulls(1, 5, 6)
	session, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Session A", Members: pullMembers(1, 9)}})
	if err != nil {
		t.Fatal(err)
	}
	issue, err := s.ReplaceUnits(ctx, "acme/demo", "linear_issue", []Unit{{Title: "Issue C", Members: pullMembers(5, 6)}})
	if err != nil {
		t.Fatal(err)
	}
	sprint, err := s.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Sprint", Members: pullMembers(9, 5, 6)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", open); err != nil {
		t.Fatal(err)
	}
	a, err := chosenByID(ctx, s, session[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if alts, err := s.Alternatives(ctx, a); err != nil || len(alts) != 0 {
		t.Fatalf("alternatives of the session sharing only merged #9: %v %v", unitIDs(alts), err)
	}
	c, err := chosenByID(ctx, s, issue[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if alts, err := s.Alternatives(ctx, c); err != nil || !slices.Equal(unitIDs(alts), []string{sprint[0].ID}) {
		t.Fatalf("alternatives of the issue: %v %v", unitIDs(alts), err)
	}
	// Without the pull requests' states, every one counts as open.
	s.Facts = nil
	if alts, _ := s.Alternatives(ctx, a); !slices.Equal(unitIDs(alts), []string{sprint[0].ID}) {
		t.Fatalf("alternatives without facts: %v", unitIDs(alts))
	}
	s.Facts = doneFacts(9)

	_, replaced, err := s.UseUnit(ctx, sprint[0].ID, issue[0].ID)
	if err != nil || !slices.Equal(unitIDs(replaced), []string{issue[0].ID}) {
		t.Fatalf("use replaced %v: %v", unitIDs(replaced), err)
	}
	for n, want := range map[int]string{1: session[0].ID, 5: sprint[0].ID} {
		if got, _ := s.ChosenOfPullRequest(ctx, "acme/demo", n); !slices.Equal(unitIDs(got), []string{want}) {
			t.Fatalf("after using the sprint #%d is in %v, want %s", n, unitIDs(got), want)
		}
	}
}

// A unit not chosen records the rule that decided it.
func TestChooseNamesTheDecidingRule(t *testing.T) {
	sticky := candidate("b", "feature", "Before", 1, 2)
	sticky.Choice = "No other unit holds its work."
	stickyFeature := candidate("w", "feature", "W", 1, 2, 9)
	stickyFeature.Choice = "No other unit holds its work."
	stickySession := candidate("w", "session", "W", 1, 4)
	stickySession.Choice = "No other unit holds its work."
	later := candidate("l", "feature", "Later", 1, 3)
	later.CreatedAt = time.Unix(60, 0)
	for _, tc := range []struct {
		name  string
		units []Unit
		lost  string
		rule  string
	}{
		{"firmer", []Unit{candidate("f", "feature", "F", 1, 2), candidate("i", "linear_issue", "I", 1, 2)}, "f", "The firmer link wins: Linear issue."},
		{"issue over project", []Unit{candidate("i", "linear_issue", "I", 1), candidate("p", "linear_project", "P", 1, 2, 3, 4, 5)}, "p", "A Linear issue wins over its project."},
		{"holds all", []Unit{candidate("i", "linear_issue", "I", 1), candidate("f", "feature", "F", 1, 2)}, "i", "A unit holding all of another's open work and more wins."},
		{"project without size", []Unit{candidate("p", "linear_project", "P", 1, 2, 3, 4, 5, 6), candidate("i", "linear_issue", "I", 6), candidate("f", "feature", "F", 2, 3)}, "p", "A Linear project wins nothing by size over work its issues' units hold."},
		{"sprint without size", []Unit{candidate("w", "time_window", "W", 1, 2, 3, 4, 5, 6), candidate("i", "linear_issue", "I", 6), candidate("f", "feature", "F", 2, 3)}, "w", "A sprint wins nothing by size over work a firmer unit holds."},
		{"cut", []Unit{candidate("s", "feature", "F (1 of 2)", 1, 2), candidate("p", "linear_project", "P", 1, 3)}, "s", "A unit cut by count or time loses to a whole unit."},
		{"catch-all", []Unit{candidate("c", "linear_project", "P and 2 more", 1, 2), candidate("f", "feature", "F", 1, 3)}, "c", "A Linear project packing several issues loses to a narrower unit."},
		{"more work", []Unit{candidate("i", "linear_issue", "I", 1, 2), candidate("f", "feature", "F", 2, 3, 4, 5)}, "i", "The unit grouping more of the work wins."},
		{"chosen before", []Unit{candidate("a", "feature", "After", 1, 2), sticky}, "a", "The unit chosen before stays."},
		// The bonus outweighs more work of a firmer unit, and a firmer link
		// with less work. (A feature holding all of the session's work would
		// win by holding it all.)
		{"chosen before over more work", []Unit{stickyFeature, candidate("l", "linear_issue", "L", 1, 5)}, "l", "The unit chosen before stays."},
		{"chosen before over a firmer link", []Unit{stickySession, candidate("l", "feature", "L", 1, 3, 6)}, "l", "The unit chosen before stays."},
		{"made first", []Unit{later, candidate("e", "feature", "Earlier", 1, 2)}, "l", "The unit made first wins."},
		{"same rank", []Unit{candidate("y", "feature", "Y", 1, 2), candidate("x", "feature", "X", 1, 3)}, "y", "Both rank the same; the choice keeps to one."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, u := range Choose(tc.units, openPulls(1, 2, 3, 4, 5, 6, 9)) {
				if u.ID == tc.lost && u.Chosen {
					t.Fatalf("%s won: %+v", u.ID, u)
				}
				if u.ID == tc.lost && !strings.HasSuffix(u.Choice, " was chosen over it. "+tc.rule) {
					t.Fatalf("choice %q, want the rule %q", u.Choice, tc.rule)
				}
			}
		})
	}
}

// Using a third grouping after a second: the unit kept first names the
// unit chosen now at once, not the one it replaced.
func TestUsingAGroupingAgainRenamesWhatTheKeptUnitsLostTo(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	pulls := []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}}
	var ids []string
	for _, scoper := range []string{"linear_issue", "session", "feature"} {
		saved, err := s.ReplaceUnits(ctx, "acme/widgets", scoper, []Unit{{Title: scoper, Members: pulls}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, saved[0].ID)
	}
	if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UseUnit(ctx, ids[1], ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UseUnit(ctx, ids[2], ids[1]); err != nil {
		t.Fatal(err)
	}
	units, err := s.Candidates(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	want := `"feature" (feature, yours) was chosen over it. ` + personWins
	for _, u := range units {
		if u.ID != ids[2] && u.Choice != want {
			t.Errorf("%s: choice %q, want %q", u.Title, u.Choice, want)
		}
	}
	// The next choice says the same.
	if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2)); err != nil {
		t.Fatal(err)
	}
	again, _ := s.Candidates(ctx, "acme/widgets")
	for _, u := range again {
		if u.ID != ids[2] && u.Choice != want {
			t.Errorf("after choosing: %s: choice %q", u.Title, u.Choice)
		}
	}
}

// A settled unit not chosen comes back once the unit chosen over it is
// gone; of two chosen ones sharing done work, one stays chosen; a firmer
// one chosen before keeps its done work by that rule, not by firmness.
func TestChooseSettledUnitsKeepDoneWorkInOneUnit(t *testing.T) {
	issue := candidate("i", "linear_issue", "Issue", 1, 2)
	issue.Choice = "No other unit holds its work."
	session := candidate("s", "session", "Session", 1, 2)
	session.Chosen, session.Choice = false, chosenOver(issue)+" The firmer link wins: Linear issue."
	if got := Choose([]Unit{issue, session}, openPulls()); !slices.Equal(chosenIDs(got), []string{"i"}) {
		t.Fatalf("with its winner: %v", chosenIDs(got))
	}
	// The issue unit is removed: the session unit is chosen again.
	if got := Choose([]Unit{session}, openPulls()); !slices.Equal(chosenIDs(got), []string{"s"}) || got[0].Choice != "No other unit holds its work." {
		t.Fatalf("without its winner: %+v", got)
	}
	// Both chosen, sharing #2: the better ranked keeps it.
	both := candidate("s", "session", "Session", 2, 3)
	both.Choice = "No other unit holds its work."
	got := Choose([]Unit{both, issue}, openPulls())
	if !slices.Equal(chosenIDs(got), []string{"i"}) || got[0].Choice != chosenOver(issue)+" The firmer link wins: Linear issue." {
		t.Fatalf("two chosen: %+v", got)
	}
	// A project chosen before keeps its done work from a new, firmer issue
	// unit: done work stays where it was chosen.
	project := candidate("p", "linear_project", "Project", 4)
	project.Choice = "No other unit holds its work."
	got = Choose([]Unit{project, candidate("n", "linear_issue", "New issue", 4)}, openPulls())
	if !slices.Equal(chosenIDs(got), []string{"p"}) || got[1].Choice != chosenOver(project)+" The unit chosen before stays." {
		t.Fatalf("less firm: %+v", got)
	}
	// Two chosen before, as firm and as big: the older keeps it, and the
	// choice says so rather than that it was chosen before.
	older := candidate("o", "session", "Older", 5)
	older.Choice = "No other unit holds its work."
	newer := candidate("y", "session", "Newer", 5)
	newer.Choice, newer.CreatedAt = older.Choice, older.CreatedAt.Add(time.Hour)
	got = Choose([]Unit{newer, older}, openPulls())
	if !slices.Equal(chosenIDs(got), []string{"o"}) || got[0].Choice != chosenOver(older)+" The unit made first wins." {
		t.Fatalf("as firm: %+v", got)
	}
}
