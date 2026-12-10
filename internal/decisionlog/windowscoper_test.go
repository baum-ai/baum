package decisionlog

import (
	"context"
	"fmt"
	"maps"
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

// Cycles answers the team's cycles overlapping since to until, as Linear
// does.
func (c *fakeCycles) Cycles(_ context.Context, team string, since, until time.Time) ([]linear.Cycle, error) {
	c.asked = append(c.asked, team)
	var out []linear.Cycle
	for _, cy := range c.cycles[team] {
		if cy.EndsAt.After(since) && cy.StartsAt.Before(until) {
			out = append(out, cy)
		}
	}
	return out, c.err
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
	// The intent says what the unit holds, naming its first members; the
	// reasons hold no note on how windows start.
	if current.Intent != "The work of Oct 19 – Nov 1, 2026: 2 pull requests merged, 1 open pull request and 2 commits that landed on main without a pull request. Among them: “Edit README.md in the browser”, “PR 28”, “PR 20” and 2 more." ||
		!strings.Contains(current.Reasons[0], "14-day window") || len(current.Reasons) != 1 {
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
	if u.Title != "Sprint 7 · Oct 17 – Oct 31" || u.Intent != "Ship the cache." || !strings.Contains(u.Reasons[0], "Linear cycle Sprint 7 of team WID") ||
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
	cache := trackerIssue("WID-9", "Cache sessions", "Keep sessions in a cache.", "p1", "Speed")
	more := trackerIssue("WID-10", "More cache", "", "p1", "Speed")
	more.Parent = "WID-9"
	scoper.Issues = &fakeIssueTracker{issues: map[string]TrackerIssue{"WID-9": cache, "WID-10": more,
		"WID-11": trackerIssue("WID-11", "Index", "", "p1", "Speed"), "WID-12": trackerIssue("WID-12", "Search", "", "p1", "Speed")}}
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
	if len(got) != 6 || issue.Title != "WID-9 Cache sessions · Oct 19 – Nov 1" || session.Kind != reviewgroups.KindFix || rest.Kind != reviewgroups.KindFeature ||
		session.Title != "PR 43 · Oct 19 – Nov 1" || rest.Title != "Other work · Oct 19 – Nov 1" ||
		last(issue) != "Its pull requests belong together: they name the Linear issue WID-9 or its sub-issues and are stacked on each other's branches." ||
		last(session) != "Its pull requests belong together: they came from the same agent session." ||
		target.Title != "branch units · Oct 19 – Nov 1" || last(target) != "Its pull requests belong together: they target the branch units." ||
		project.Title != "Speed · Oct 19 – Nov 1" || issue.Intent != "Keep sessions in a cache." || project.Intent != "Make Speed work." {
		t.Fatalf("%+v", got)
	}
}

// unitsByTitle runs the scoper and returns its units by title.
func unitsByTitle(t *testing.T, scoper *WindowScoper) map[string]reviewgroups.Unit {
	t.Helper()
	if err := scoper.Run(context.Background(), "o/r"); err != nil {
		t.Fatal(err)
	}
	got, err := scoper.Units.Units(context.Background(), "o/r", WindowScoperName)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]reviewgroups.Unit{}
	for _, u := range got {
		out[u.Title] = u
	}
	return out
}

// Open pull requests are cut into parts in the order they were opened, so
// an update to one (a comment, a push) leaves every part as it was. Without
// Linear a part is named by its first pull request naming the issue, its
// key first and the part last.
func TestWindowScoperKeepsPartsWhenAnOpenPullRequestIsUpdated(t *testing.T) {
	f, scoper, _ := newWindowFixture(t)
	now := f.clock.now
	for n := 60; n < 78; n++ {
		windowPullRow(t, f, n, "open", false, false, time.Time{}, now.Add(-time.Duration((n*7)%18)*time.Hour), "")
	}
	if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref='sam/wid-9-'||number, created_at=?-(78-number)*3600000 WHERE number BETWEEN 60 AND 77`, now.Add(-20*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	before := unitsByTitle(t, scoper)
	first := before["WID-9 PR 60 · Oct 19 – Nov 1 (1 of 3)"]
	if !slices.Equal(first.PullRequests(), []int{60, 61, 62, 63, 64, 65}) {
		t.Fatalf("%v", slices.Collect(maps.Keys(before)))
	}
	if _, err := f.store.db.Exec(`UPDATE pull_request SET updated_at=? WHERE number=70`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	after := unitsByTitle(t, scoper)
	for title, u := range before {
		if a := after[title]; a.ID != u.ID || !slices.Equal(unitMembers(a), unitMembers(u)) {
			t.Fatalf("%s: %v, was %v", title, unitMembers(a), unitMembers(u))
		}
	}
}

// The sprint before the one under way is read whole, however far back it
// starts: with 28-day windows, from up to eight weeks back.
func TestWindowScoperReadsAllOfTheSprintBefore(t *testing.T) {
	f, scoper, mainline := newWindowFixture(t)
	f.registry.settings.UnitWindowDays = 28
	now := f.clock.now
	mainline.commits = append(mainline.commits, mainCommit("e1", "Early fix", now.Add(-41*24*time.Hour)))
	units := unitsByTitle(t, scoper)
	// #26 merged and e1 landed 40 and 41 days ago, more than IssueWindow.
	if m := unitMembers(units["Sep 7 – Oct 4, 2026"]); !slices.Equal(m, []string{"ce1", "p26"}) {
		t.Fatalf("%v %v", m, slices.Collect(maps.Keys(units)))
	}
	if _, ok := units["Oct 5 – Nov 1, 2026"]; !ok {
		t.Fatalf("%v", slices.Collect(maps.Keys(units)))
	}
}

// In a cycle a unit of an issue takes the issue's description as its
// intent, a project's unit the project's, and only the sprint's other unit
// the cycle's.
func TestWindowScoperTakesIntentsFromIssuesProjectsAndTheCycle(t *testing.T) {
	f, scoper, _ := newWindowFixture(t)
	now := f.clock.now
	start := now.Add(-3 * 24 * time.Hour)
	scoper.Cycles = &fakeCycles{cycles: map[string][]linear.Cycle{"WID": {{ID: "cy", Team: "WID", Number: 7, Name: "Sprint 7", Description: "Ship the cache.",
		StartsAt: start, EndsAt: start.Add(14 * 24 * time.Hour)}}}}
	scoper.Issues = &fakeIssueTracker{issues: map[string]TrackerIssue{"WID-9": trackerIssue("WID-9", "Cache sessions", "Keep sessions in a cache.", "", ""),
		"WID-11": trackerIssue("WID-11", "Index", "", "p1", "Speed"), "WID-12": trackerIssue("WID-12", "Search", "", "p1", "Speed")}}
	for n, head := range map[int]string{40: "sam/wid-9-a", 41: "sam/wid-9-b", 51: "sam/wid-11-index", 52: "sam/wid-12-search"} {
		windowPullRow(t, f, n, "closed", false, false, now.Add(-time.Hour), time.Time{}, fmt.Sprintf("m%d", n))
		if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref=? WHERE number=?`, head, n); err != nil {
			t.Fatal(err)
		}
	}
	units := unitsByTitle(t, scoper)
	issue, project, other := units["WID-9 Cache sessions · Oct 17 – Oct 31"], units["Speed · Oct 17 – Oct 31"], units["Sprint 7 · Oct 17 – Oct 31"]
	if issue.Intent != "Keep sessions in a cache." || project.Intent != "Make Speed work." || other.Intent != "Ship the cache." {
		t.Fatalf("%+v", units)
	}
}

// Each part of linked work is named from its own pull requests: a part
// none of whose pull requests name the group's issue is not named by it.
func TestWindowScoperNamesEachPartFromItsOwnPullRequests(t *testing.T) {
	f, scoper, _ := newWindowFixture(t)
	now := f.clock.now
	scoper.Issues = &fakeIssueTracker{issues: map[string]TrackerIssue{"WID-9": trackerIssue("WID-9", "Cache sessions", "", "", "")}}
	for n := 60; n <= 68; n++ {
		windowPullRow(t, f, n, "closed", false, false, now.Add(-time.Duration(70-n)*time.Minute), time.Time{}, fmt.Sprintf("m%d", n))
		head := fmt.Sprintf("sam/cache-%c", 'a'+n-60)
		if n < 62 {
			head = fmt.Sprintf("sam/wid-9-%d", n)
		}
		if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref=? WHERE number=?`, head, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.putScope(context.Background(), SessionScope{Agent: "claude-code", SessionID: "s9", Repository: "o/r", Kind: reviewgroups.KindFix,
		Title: "t", Intent: "i", CreatedPullRequests: []int{60, 61, 62, 63, 64, 65, 66, 67, 68}, ExtractedAt: now}); err != nil {
		t.Fatal(err)
	}
	units := unitsByTitle(t, scoper)
	first, second := units["WID-9 Cache sessions · Oct 19 – Nov 1 (1 of 2)"], units["PR 65 · Oct 19 – Nov 1 (2 of 2)"]
	if !slices.Equal(first.PullRequests(), []int{60, 61, 62, 63, 64}) || !slices.Equal(second.PullRequests(), []int{65, 66, 67, 68}) ||
		second.Reasons[len(second.Reasons)-1] != "The linked work (9 pull requests) is cut into 2 parts; this is part 2." {
		t.Fatalf("%+v", units)
	}
}

// A title leads with the work, the issue's key first, then the sprint's
// dates; a long name is cut so the dates and part stay in sight.
func TestWindowScoperCutsLongTitles(t *testing.T) {
	f, scoper, _ := newWindowFixture(t)
	now := f.clock.now
	long := "Cache the sessions in SQLite so the timeline loads without waiting for the daemon"
	for _, n := range []int{40, 41} {
		windowPullRow(t, f, n, "closed", false, false, now.Add(-time.Hour), time.Time{}, fmt.Sprintf("m%d", n))
		if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref=?, title=? WHERE number=?`, fmt.Sprintf("sam/wid-9-%d", n), long, n); err != nil {
			t.Fatal(err)
		}
	}
	units := unitsByTitle(t, scoper)
	if _, ok := units["WID-9 Cache the sessions in SQLite so the timeline loads wi… · Oct 19 – Nov 1"]; !ok {
		t.Fatalf("%v", slices.Collect(maps.Keys(units)))
	}
}

// The sprint's other unit, cut into parts, says how: no note on how
// windows start, and nothing on what a unit holds.
func TestWindowScoperSaysHowTheOtherWorkIsCut(t *testing.T) {
	f, scoper, mainline := newWindowFixture(t)
	now := f.clock.now
	for n := range 25 {
		mainline.commits = append(mainline.commits, mainCommit(fmt.Sprintf("x%02d", n), "Direct work", now.Add(-time.Duration(n+1)*time.Minute)))
	}
	for _, n := range []int{40, 41} {
		windowPullRow(t, f, n, "closed", false, false, now.Add(-time.Hour), time.Time{}, fmt.Sprintf("m%d", n))
		if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref=? WHERE number=?`, fmt.Sprintf("sam/wid-9-%d", n), n); err != nil {
			t.Fatal(err)
		}
	}
	units := unitsByTitle(t, scoper)
	u, ok := units["Other work · Oct 19 – Nov 1 (2 of 2)"]
	if !ok || !slices.Equal(u.Reasons[1:], []string{"Its pull requests share no Linear issue, project, session or branch with others of the window.",
		"The sprint's other work (3 pull requests and 27 commits) is cut into 2 parts; this is part 2."}) {
		t.Fatalf("%+v", units)
	}
}

// cycleScoper is the window fixture's scoper reading the team WID's cycles,
// each named and running from start up to end days from now.
func cycleScoper(t *testing.T, spans ...[2]int) (*fixture, *WindowScoper, *fakeMainline) {
	t.Helper()
	f, scoper, mainline := newWindowFixture(t)
	day := 24 * time.Hour
	var cycles []linear.Cycle
	for i, s := range spans {
		cycles = append(cycles, linear.Cycle{ID: fmt.Sprint(i), Team: "WID", Number: i + 1, Name: fmt.Sprintf("C%d", i+1),
			StartsAt: f.clock.now.Add(time.Duration(s[0]) * day), EndsAt: f.clock.now.Add(time.Duration(s[1]) * day)})
	}
	scoper.Cycles = &fakeCycles{cycles: map[string][]linear.Cycle{"WID": cycles}}
	return f, scoper, mainline
}

// A team whose last cycle ended more than IssueWindow ago has stopped
// using cycles: the sprints are date windows.
func TestWindowScoperFallsBackWhenCyclesStopped(t *testing.T) {
	_, scoper, _ := cycleScoper(t, [2]int{-60, -46}, [2]int{-46, -32})
	units := unitsByTitle(t, scoper)
	if _, ok := units["Oct 19 – Nov 1, 2026"]; !ok || len(units) != 2 {
		t.Fatalf("%v", slices.Collect(maps.Keys(units)))
	}
}

// Of the cycles found, only the one under way and the one before it make
// units.
func TestWindowScoperTakesTheLastTwoCycles(t *testing.T) {
	_, scoper, _ := cycleScoper(t, [2]int{-17, -10}, [2]int{-10, -3}, [2]int{-3, 4})
	units := unitsByTitle(t, scoper)
	// c2, 11 days ago, is in C1.
	if len(units) != 2 || units["C2 · Oct 10 – Oct 17"].ID == "" || units["C3 · Oct 17 – Oct 24"].ID == "" {
		t.Fatalf("%v", slices.Collect(maps.Keys(units)))
	}
}

// An eight-week cycle before the one under way, which started and ended
// more than IssueWindow ago, is found and read whole.
func TestWindowScoperReadsALongCycleBefore(t *testing.T) {
	f, scoper, mainline := cycleScoper(t, [2]int{-96, -40}, [2]int{-40, 16})
	mainline.commits = append(mainline.commits, mainCommit("e1", "Early fix", f.clock.now.Add(-50*24*time.Hour)))
	units := unitsByTitle(t, scoper)
	if m := unitMembers(units["C1 · Jul 16 – Sep 10"]); !slices.Equal(m, []string{"ce1"}) {
		t.Fatalf("%v %v", m, slices.Collect(maps.Keys(units)))
	}
	if !slices.Contains(unitMembers(units["C2 · Sep 10 – Nov 5"]), "p26") {
		t.Fatalf("%v", slices.Collect(maps.Keys(units)))
	}
}

// A sprint part ends its title with its part, so the chooser weighs it as a
// split: a feature's part holding the same work wins, by firmness.
func TestWindowScoperPartsAreSplitsToTheChooser(t *testing.T) {
	f, scoper, _ := newWindowFixture(t)
	now := f.clock.now
	for n := 60; n < 69; n++ {
		windowPullRow(t, f, n, "open", false, false, time.Time{}, now.Add(-time.Hour), "")
		if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref=?, created_at=? WHERE number=?`, fmt.Sprintf("sam/wid-9-%d", n), now.Add(-time.Duration(70-n)*time.Hour).UnixMilli(), n); err != nil {
			t.Fatal(err)
		}
	}
	units := unitsByTitle(t, scoper)
	part, ok := units["WID-9 PR 60 · Oct 19 – Nov 1 (1 of 2)"]
	if !ok {
		t.Fatalf("%v", slices.Collect(maps.Keys(units)))
	}
	feature := reviewgroups.Unit{ID: "f", Scoper: FeatureScoperName, Title: "Sync (1 of 2)", Members: part.Members}
	open := map[int]bool{}
	for _, n := range part.PullRequests() {
		open[n] = true
	}
	got := reviewgroups.Choose([]reviewgroups.Unit{part, feature}, open)
	if got[0].Chosen || !got[1].Chosen {
		t.Fatalf("%+v", got)
	}
}

// A linked part's title keeps its issue's key, which the Linear source reads
// as the unit's issue.
func TestWindowScoperTitlesKeepTheIssueKey(t *testing.T) {
	f, scoper, _ := newWindowFixture(t)
	scoper.Issues = &fakeIssueTracker{issues: map[string]TrackerIssue{"WID-9": trackerIssue("WID-9", "Cache sessions", "", "", "")}}
	for _, n := range []int{40, 41} {
		windowPullRow(t, f, n, "closed", false, false, f.clock.now.Add(-time.Hour), time.Time{}, fmt.Sprintf("m%d", n))
		if _, err := f.store.db.Exec(`UPDATE pull_request SET head_ref=? WHERE number=?`, fmt.Sprintf("sam/wid-9-%d", n), n); err != nil {
			t.Fatal(err)
		}
	}
	u := unitsByTitle(t, scoper)["WID-9 Cache sessions · Oct 19 – Nov 1"]
	var read keyReader
	if _, err := linear.NewSource(&read).Gather(context.Background(), u); err != nil || !slices.Equal(read, []string{"WID-9"}) {
		t.Fatalf("%v %q %v", err, u.Title, read)
	}
}

// keyReader records the issue keys the Linear source reads.
type keyReader []string

func (r *keyReader) ReadIssues(_ context.Context, keys []string) map[string]linear.Issue {
	*r = append(*r, keys...)
	return nil
}
