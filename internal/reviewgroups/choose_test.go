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
		name: "a whole unit holding all of a firmer unit's work and more wins",
		units: []Unit{
			candidate("i", "linear_issue", "Issue", 1, 2, 3),
			candidate("p", "linear_project", "Project", 1, 2, 3, 4),
			candidate("w", "time_window", "Week", 1, 2, 3, 4, 5),
		},
		open:   openPulls(1, 2, 3, 4, 5),
		chosen: []string{"p"},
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
	if got[1].Choice != `Chosen over "Project" (linear_project).` || got[0].Choice != `"Issue" (linear_issue) was chosen over it.` {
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
	person.TakenFrom, person.Chosen = "time_window", false
	other := candidate("m2", ScoperManual, "Also mine", 2, 3)
	other.TakenFrom = "session"
	// The window shares only #5, merged, with the person's unit: it loses too.
	window := candidate("w", "time_window", "Window", 5, 6)
	person.Members = append(person.Members, Member{Ref: PullRequestRef(5)})
	got := Choose([]Unit{candidate("i", "linear_issue", "Issue", 1, 2), person, other, candidate("s", "session", "Session", 4), window}, openPulls(1, 2, 3, 4, 6))
	if ids := chosenIDs(got); !slices.Equal(ids, []string{"m", "m2", "s"}) {
		t.Fatalf("chosen %v", ids)
	}
	if got[1].Choice != `A person changed it. Chosen over "Issue" (linear_issue), "Window" (time_window).` {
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
	if _, err := s.Unit(ctx, project[0].ID); !errors.Is(err, ErrUnitNotFound) {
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
	if shown, _ := s.Units(ctx, "acme/widgets", ""); !slices.Equal(unitIDs(shown), []string{project[0].ID}) {
		t.Fatalf("after the person's edit %v, want the project's %s", unitIDs(shown), project[0].ID)
	}
}
