package decisionlog

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// windowPull stores a pull request as the feature log lists it: merged at
// merged (zero for not merged), else updated at updated.
func windowPullRow(t *testing.T, f *fixture, number int, state string, draft, bot bool, merged, updated time.Time, mergeCommit string) {
	t.Helper()
	var mergedAt any
	if !merged.IsZero() {
		mergedAt, updated = merged.UnixMilli(), merged
	}
	if _, err := f.store.db.Exec(`INSERT INTO pull_request(repository, number, title, state, draft, bot, head_ref, head_sha, base_sha, merge_commit_sha, created_at, updated_at, merged_at, default_branch)
VALUES ('o/r',?,?,?,?,?,?,'h','b',?,?,?,?,'main')`, number, fmt.Sprintf("PR %d", number), state, draft, bot, fmt.Sprintf("sam/wid-%d-work", number), mergeCommit,
		updated.UnixMilli(), updated.UnixMilli(), mergedAt); err != nil {
		t.Fatal(err)
	}
}

// fakeMainline answers the default branch's commits, newest first.
type fakeMainline struct {
	commits []gitlocal.LogCommit
	asked   []string
}

func (m *fakeMainline) read(_ context.Context, repository, branch string, since, until time.Time) ([]gitlocal.LogCommit, error) {
	m.asked = append(m.asked, branch)
	var out []gitlocal.LogCommit
	for _, c := range m.commits {
		at, _ := time.Parse(time.RFC3339, c.Date)
		if !at.Before(since) && at.Before(until) {
			out = append(out, c)
		}
	}
	return out, nil
}

func mainCommit(sha, subject string, at time.Time) gitlocal.LogCommit {
	return gitlocal.LogCommit{SHA: sha, Author: "Sam", Date: at.UTC().Format(time.RFC3339), Subject: subject}
}

type fakeCycles struct {
	cycles map[string][]linear.Cycle
	err    error
	asked  []string
}

func (c *fakeCycles) Cycles(_ context.Context, team string, _, _ time.Time) ([]linear.Cycle, error) {
	c.asked = append(c.asked, team)
	return c.cycles[team], c.err
}

func newWindowFixture(t *testing.T) (*fixture, *WindowScoper, *fakeMainline) {
	t.Helper()
	f, session := newScoperFixture(t)
	f.registry.settings = repos.Settings{UnitScopers: []string{WindowScoperName}}
	now := f.clock.now // Tuesday 2026-10-20: the current two-week window began on Monday Oct 19.
	day := 24 * time.Hour
	windowPullRow(t, f, 20, "closed", false, false, now.Add(-20*time.Hour), time.Time{}, "m20")
	windowPullRow(t, f, 21, "closed", false, false, now.Add(-10*day), time.Time{}, "m21")
	windowPullRow(t, f, 22, "open", false, false, time.Time{}, now, "")
	// A draft, a bot's, one closed unmerged and one merged before the
	// lookback: none is in a window.
	windowPullRow(t, f, 23, "open", true, false, time.Time{}, now, "")
	windowPullRow(t, f, 24, "closed", false, true, now.Add(-day), time.Time{}, "m24")
	windowPullRow(t, f, 25, "closed", false, false, time.Time{}, now.Add(-day), "")
	windowPullRow(t, f, 26, "closed", false, false, now.Add(-40*day), time.Time{}, "m26")
	windowPullRow(t, f, 28, "closed", false, false, now.Add(-day), time.Time{}, "rb3")
	if _, err := f.store.db.Exec(`INSERT INTO pull_commit(repository, number, sha, committed_at) VALUES ('o/r', 21, 'p21', 0),
('o/r', 28, 'o1', 0), ('o/r', 28, 'o2', 0), ('o/r', 28, 'o3', 0)`); err != nil {
		t.Fatal(err)
	}
	landed := func(sha, subject string, at time.Time) gitlocal.LogCommit {
		return gitlocal.LogCommit{SHA: sha, Parents: []string{"x"}, Author: "Sam", Committer: "noreply@github.com", Date: at.UTC().Format(time.RFC3339), Subject: subject}
	}
	mainline := &fakeMainline{commits: []gitlocal.LogCommit{
		mainCommit("c1", "Fix the typo in the docs", now.Add(-2*time.Hour)),
		mainCommit("m20", "Merge pull request #20 from sam/wid-20-work", now.Add(-20*time.Hour)),
		mainCommit("m24", "Bump a dependency", now.Add(-day)),
		mainCommit("s30", "Squashed work (#30)", now.Add(-day)),
		// #28 was rebased onto main as three commits GitHub committed at
		// once; the commit GitHub committed the second before is a web edit.
		landed("rb3", "Rebased 3", now.Add(-day)), landed("rb2", "Rebased 2", now.Add(-day)), landed("rb1", "Rebased 1", now.Add(-day)),
		landed("w1", "Edit README.md in the browser", now.Add(-day-time.Second)),
		{SHA: "bot1", Author: "dependabot[bot]", Committer: "noreply@github.com", Date: now.Add(-day).UTC().Format(time.RFC3339), Subject: "Bump x"},
		mainCommit("p21", "A commit of #21, rebased", now.Add(-10*day)),
		mainCommit("c2", "Tune the cache", now.Add(-11*day)),
	}}
	scoper := &WindowScoper{Store: f.store, Units: session.Units, Registry: f.registry, Mainline: mainline.read}
	return f, scoper, mainline
}

func TestWindowScoperMakesAUnitPerWindow(t *testing.T) {
	ctx := context.Background()
	f, scoper, mainline := newWindowFixture(t)
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	got, err := scoper.Units.Units(ctx, "o/r", WindowScoperName)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %+v", err, got)
	}
	byTitle := map[string]reviewgroups.Unit{}
	for _, u := range got {
		byTitle[u.Title] = u
	}
	current, earlier := byTitle["Oct 19 – Nov 1, 2026"], byTitle["Oct 5 – Oct 18, 2026"]
	// Merge commits, a bot's pull request's merge, a rebase merge's run,
	// squashed subjects, bots' commits and a pull request's commits are not
	// commits without a pull request; a web edit GitHub committed is.
	if m := unitMembers(current); !slices.Equal(m, []string{"cc1", "cw1", "p20", "p22", "p28"}) {
		t.Fatalf("%v", m)
	}
	if m := unitMembers(earlier); !slices.Equal(m, []string{"cc2", "p21"}) {
		t.Fatalf("%v", m)
	}
	if !slices.Equal(mainline.asked, []string{"main"}) {
		t.Fatalf("%v", mainline.asked)
	}
	if current.Intent != "The work of Oct 19 – Nov 1, 2026: 2 pull requests merged, 1 open pull request and 2 commits that landed on main without a pull request." ||
		!strings.Contains(current.Reasons[0], "14-day window") {
		t.Fatalf("%+v", current)
	}
	for _, m := range current.Members {
		want := map[string]string{"c1": MethodPushedInWindow + " Landed on main on Oct 20, in no pull request.",
			"w1": MethodPushedInWindow + " Landed on main on Oct 19, in no pull request.", "28": MethodMergedInWindow + " Merged on Oct 19.",
			"20": MethodMergedInWindow + " Merged on Oct 19.", "22": MethodOpenInWindow + " Open, last updated on Oct 20."}[m.ID]
		if m.Method+" "+m.Reason != want {
			t.Fatalf("%+v", m)
		}
	}
	// The unit page reads the commits' subjects.
	facts, err := f.store.UnitFacts(ctx, "o/r", nil, nil, []string{"c1", "c2"})
	if err != nil || facts.Commits["c1"].Subject != "Fix the typo in the docs" || facts.Commits["c2"].Author != "Sam" {
		t.Fatalf("%v %+v", err, facts)
	}

	// A window keeps its unit's ID as work joins.
	windowPullRow(t, f, 27, "closed", false, false, f.clock.now.Add(-time.Hour), time.Time{}, "m27")
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	again, err := scoper.Units.Units(ctx, "o/r", WindowScoperName)
	if err != nil || len(again) != 2 {
		t.Fatalf("%v %+v", err, again)
	}
	for _, u := range again {
		if u.Title == current.Title && (u.ID != current.ID || !slices.Contains(unitMembers(u), "p27")) {
			t.Fatalf("%+v", u)
		}
	}
}

func TestWindowScoperFollowsTheSettingsWindowAndCutsBigWindows(t *testing.T) {
	ctx := context.Background()
	f, scoper, mainline := newWindowFixture(t)
	f.registry.settings.UnitWindowDays = 7
	for n := range maxUnitCommits + 1 {
		mainline.commits = append(mainline.commits, mainCommit(fmt.Sprintf("x%02d", n), "Direct work", f.clock.now.Add(-time.Duration(n+1)*time.Minute)))
	}
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	got, err := scoper.Units.Units(ctx, "o/r", WindowScoperName)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, u := range got {
		titles = append(titles, u.Title)
	}
	slices.Sort(titles)
	// The week of Oct 19 holds 27 commits: more than a unit holds, so two
	// parts cut by time. Oct 12 – Oct 18 holds nothing, and Oct 5 – Oct 11
	// (c2) is older than the week before the current one.
	if !slices.Equal(titles, []string{"Oct 19 – Oct 25, 2026 (1 of 2)", "Oct 19 – Oct 25, 2026 (2 of 2)"}) {
		t.Fatalf("%v", titles)
	}
	for _, u := range got {
		if strings.HasSuffix(u.Title, "of 2)") && (len(u.Commits()) < 13 || len(u.Commits()) > maxUnitCommits || len(u.PullRequests()) == 0 || !strings.Contains(u.Reasons[len(u.Reasons)-1], "part")) {
			t.Fatalf("%+v", u)
		}
	}
}

func TestWindowScoperTakesLinearCycles(t *testing.T) {
	ctx := context.Background()
	f, scoper, _ := newWindowFixture(t)
	start := f.clock.now.Add(-3 * 24 * time.Hour)
	cycles := &fakeCycles{cycles: map[string][]linear.Cycle{"WID": {{ID: "cy", Team: "WID", Number: 7, Name: "Sprint 7", Description: "Ship the cache.",
		StartsAt: start, EndsAt: start.Add(14 * 24 * time.Hour)}}}}
	scoper.Cycles = cycles
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	got, err := scoper.Units.Units(ctx, "o/r", WindowScoperName)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	u := got[0]
	if u.Title != "Sprint 7 · Oct 17 – Oct 31, 2026" || u.Intent != "Ship the cache." || !strings.Contains(u.Reasons[0], "Linear cycle Sprint 7 of team WID") ||
		!slices.Equal(unitMembers(u), []string{"cc1", "cw1", "p20", "p22", "p28"}) {
		t.Fatalf("%+v %v", u, unitMembers(u))
	}
	// Linear not connected: date windows.
	cycles.err = linear.ErrNotConnected
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if got, err := scoper.Units.Units(ctx, "o/r", WindowScoperName); err != nil || len(got) != 2 {
		t.Fatalf("%v %+v", err, got)
	}
	// A failed Linear request leaves the units as they are.
	cycles.err = linear.ErrUnavailable
	if err := scoper.Run(ctx, "o/r"); err == nil {
		t.Fatal("a failed request scoped")
	}
}

func TestWindowScoperGroupsLinkedWorkBeforeCuttingByTime(t *testing.T) {
	ctx := context.Background()
	f, scoper, _ := newWindowFixture(t)
	now := f.clock.now
	cache := linearIssue("WID-9", "Cache sessions", "", "p1", "Speed")
	more := linearIssue("WID-10", "More cache", "", "p1", "Speed")
	more.Parent = "WID-9"
	scoper.Issues = &fakeLinear{issues: map[string]linear.Issue{"WID-9": cache, "WID-10": more,
		"WID-11": linearIssue("WID-11", "Index", "", "p1", "Speed"), "WID-12": linearIssue("WID-12", "Search", "", "p1", "Speed")}}
	for n := 40; n <= 52; n++ {
		windowPullRow(t, f, n, "closed", false, false, now.Add(-time.Duration(n)*time.Minute), time.Time{}, fmt.Sprintf("m%d", n))
	}
	// 40 names WID-9 and 41 its sub-issue WID-10; 42 is stacked on 41; a
	// session opened 43 and 44; 45 and 46 target an integration branch;
	// 47 and 48 name a key Linear does not know; 49 and 50 are forks' main
	// branches; 51 and 52 name issues of the project Speed.
	if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref='sam/wid-9-cache', base_ref='main' WHERE number=40;
UPDATE pull_request SET head_ref='sam/cache-2', title='WID-10: more cache', base_ref='main' WHERE number=41;
UPDATE pull_request SET head_ref='sam/cache-3', base_ref='sam/cache-2' WHERE number=42;
UPDATE pull_request SET head_ref='sam/units-'||number, base_ref='units' WHERE number IN (45, 46);
UPDATE pull_request SET head_ref='gpt-'||number, title='GPT-6 support' WHERE number IN (47, 48);
UPDATE pull_request SET head_ref='main', base_ref='main', cross_repository=1 WHERE number IN (49, 50);
UPDATE pull_request SET head_ref='sam/wid-11-index' WHERE number=51;
UPDATE pull_request SET head_ref='sam/wid-12-search' WHERE number=52`); err != nil {
		t.Fatal(err)
	}
	if err := f.store.putScope(ctx, SessionScope{Agent: "claude-code", SessionID: "s9", Repository: "o/r", Kind: reviewgroups.KindFix,
		Title: "t", Intent: "i", CreatedPullRequests: []int{43, 44}, ExtractedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := scoper.Run(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	got, err := scoper.Units.Units(ctx, "o/r", WindowScoperName)
	if err != nil {
		t.Fatal(err)
	}
	byMembers := map[string]reviewgroups.Unit{}
	for _, u := range got {
		byMembers[strings.Join(unitMembers(u), " ")] = u
	}
	last := func(u reviewgroups.Unit) string { return u.Reasons[len(u.Reasons)-1] }
	issue, session, target, project := byMembers["p40 p41 p42"], byMembers["p43 p44"], byMembers["p45 p46"], byMembers["p51 p52"]
	rest := byMembers["cc1 cw1 p20 p22 p28 p47 p48 p49 p50"]
	if len(got) != 6 || issue.Title != "Oct 19 – Nov 1, 2026 · WID-9 Cache sessions" || session.Kind != reviewgroups.KindFix || rest.Kind != reviewgroups.KindFeature ||
		last(issue) != "Its pull requests belong together: they name the Linear issue WID-9 or its sub-issues and are stacked on each other's branches." ||
		last(session) != "Its pull requests belong together: they came from the same agent session." ||
		target.Title != "Oct 19 – Nov 1, 2026 · branch units" || last(target) != "Its pull requests belong together: they target the branch units." ||
		project.Title != "Oct 19 – Nov 1, 2026 · Speed" || issue.Intent != "The work of Oct 19 – Nov 1, 2026: 3 pull requests merged." {
		t.Fatalf("%+v", got)
	}
}
