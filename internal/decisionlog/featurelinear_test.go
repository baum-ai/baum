package decisionlog

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/features"
	"github.com/baum-ai/baum/internal/integrations/linear"
)

// fakeLinker links a pull request to the issues its title names, as
// "TEAM-n", each in project P when the issue's state type says so.
type fakeLinker struct {
	asked     [][]int
	connected bool
	// disconnects drops the connection while a read is under way.
	disconnects bool
	workspace   string
	states      map[string]string
}

func (l *fakeLinker) Workspace(context.Context) string {
	if !l.connected {
		return ""
	}
	return cmp.Or(l.workspace, "acme")
}

func (l *fakeLinker) LinkPulls(_ context.Context, pulls []bundle.PullRequest) ([][]linear.LinkedIssue, error) {
	if !l.connected {
		return nil, linear.ErrNotConnected
	}
	var numbers []int
	out := make([][]linear.LinkedIssue, len(pulls))
	for n, pr := range pulls {
		numbers = append(numbers, pr.Number)
		for _, word := range strings.Fields(pr.Title) {
			if !strings.HasPrefix(word, "TEAM-") {
				continue
			}
			state := l.states[word]
			issue := linear.LinkedIssue{Key: word, Title: "Issue " + word, State: state, StateType: state, URL: "https://linear.app/acme/issue/" + word, NamedIn: "title"}
			if state == "started" {
				issue.Project = &linear.Project{ID: "p1", Name: "Exports", State: "In Progress", StateType: "started", URL: "https://linear.app/acme/project/p1"}
			}
			out[n] = append(out[n], issue)
		}
	}
	slices.Sort(numbers)
	l.asked = append(l.asked, numbers)
	if l.disconnects {
		l.connected = false
	}
	return out, nil
}

func TestLinkIssuesStoresAndRefreshes(t *testing.T) {
	f := newFeatureFixture(t)
	ctx := context.Background()
	f.pull(1, "TEAM-1 and TEAM-2 export", t0, "h1", nil)
	f.pull(2, "No issue", t0, "h2", nil)
	l := &fakeLinker{states: map[string]string{"TEAM-1": "started", "TEAM-2": "completed"}}
	f.worker.Linear = l
	stored := func() []string {
		var out []string
		rows, err := f.store.db.Query(`SELECT i.number||' '||i.key||' '||i.state_type||' '||coalesce(p.name,'-') FROM pull_request_issue i
LEFT JOIN linear_project p ON p.id=i.project_id ORDER BY i.number, i.position`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			out = append(out, s)
		}
		return out
	}
	// Without a connection nothing is stored, and nothing is marked read.
	f.worker.linkIssues(ctx, repo)
	if got := stored(); len(got) != 0 {
		t.Fatal("stored without Linear", got)
	}
	l.connected = true
	f.worker.linkIssues(ctx, repo)
	want := []string{"1 TEAM-1 started Exports", "1 TEAM-2 completed -"}
	if got := stored(); !slices.Equal(got, want) || len(l.asked) != 1 || !slices.Equal(l.asked[0], []int{1, 2}) {
		t.Fatalf("stored %v after asking %v", got, l.asked)
	}
	// Nothing changed: nothing is asked.
	f.worker.linkIssues(ctx, repo)
	if len(l.asked) != 1 {
		t.Fatal("asked again", l.asked)
	}
	// A pull request with an issue still open is read again after
	// linearRecheck; one whose issues are done, or with none, is not.
	l.states["TEAM-1"] = "completed"
	f.clock.now = t0.Add(linearRecheck + time.Minute)
	f.worker.linkIssues(ctx, repo)
	if len(l.asked) != 2 || !slices.Equal(l.asked[1], []int{1}) || stored()[0] != "1 TEAM-1 completed -" {
		t.Fatal("recheck", l.asked, stored())
	}
	// A changed pull request is read again, and loses the issues it no
	// longer names.
	f.exec(`UPDATE pull_request SET title='TEAM-2 only', updated_at=updated_at+1 WHERE number=1`)
	f.exec(`UPDATE pull_request SET title='TEAM-3 now', updated_at=updated_at+1 WHERE number=2`)
	f.worker.linkIssues(ctx, repo)
	if got := stored(); len(l.asked) != 3 || !slices.Equal(got, []string{"1 TEAM-2 completed -", "2 TEAM-3  -"}) {
		t.Fatal("changed", l.asked, got)
	}
	links, err := f.store.pullIssues(ctx, repo, []int{1, 2, 3})
	if err != nil || len(links) != 2 || links[2][0] != (IssueLink{Key: "TEAM-3", Title: "Issue TEAM-3", URL: "https://linear.app/acme/issue/TEAM-3", Named: true}) {
		t.Fatal(links, err)
	}
	// Another workspace reads every pull request again.
	l.workspace = "other"
	f.worker.linkIssues(ctx, repo)
	if len(l.asked) != 4 || !slices.Equal(l.asked[3], []int{1, 2}) {
		t.Fatal("workspace changed", l.asked)
	}
	if n := f.count(`SELECT count(*) FROM pull_request_issue WHERE named_in='title'`); n != 2 {
		t.Fatal("named in the title", n)
	}
	// Disconnecting forgets every issue, project and read, so a new
	// connection reads them all again.
	if err := f.store.ForgetLinear(ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT (SELECT count(*) FROM pull_request_issue)+(SELECT count(*) FROM pull_issue_read)+(SELECT count(*) FROM linear_project)`); n != 0 {
		t.Fatal("left after forgetting", n)
	}
	// A read the disconnect overtakes leaves nothing behind.
	l.disconnects = true
	f.worker.linkIssues(ctx, repo)
	if got := stored(); len(l.asked) != 5 || len(got) != 0 || f.count(`SELECT count(*) FROM pull_issue_read`) != 0 {
		t.Fatal("read during the disconnect", l.asked, got)
	}
}

// linkIssue stores issue key, in project (by name, "" for none), as the
// last issue pull request number names.
func (f *featureFixture) linkIssue(number int, key, title, project string) {
	position := f.count(`SELECT count(*) FROM pull_request_issue WHERE repository=? AND number=?`, repo, number)
	id := ""
	if project != "" {
		id = "p-" + project
		f.exec(`INSERT OR IGNORE INTO linear_project(id, name, description, state, url, read_at) VALUES (?, ?, 'Goal of '||?, 'In Progress', '', 0)`, id, project, project)
	}
	f.exec(`INSERT INTO pull_request_issue(repository, number, key, position, title, description, state, project_id, url, read_at)
VALUES (?, ?, ?, ?, ?, 'Why '||?, 'Done', ?, '', 0)`, repo, number, key, position, title, key, id)
}

// Placement shows a pull request's issues and projects, and its candidates'
// issue keys and projects, only when there are any.
func TestPlacementShowsLinearContext(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(time.Hour)
	f.pull(1, "Export widgets", t0.Add(time.Minute), "h1", []string{"a"})
	var seen string
	f.backend.assign = func(user string) (string, error) { seen = user; return choose("new", "", "Widget export"), nil }
	f.assign(FeatureOptions{})
	if strings.Contains(seen, "linear") {
		t.Fatal("Linear context without Linear:", seen)
	}
	f.linkIssue(1, "TEAM-1", "Export widgets as CSV", "Exports")
	f.pull(2, "Export more widgets", t0.Add(2*time.Minute), "h2", []string{"a"})
	f.linkIssue(2, "TEAM-2", "Export as JSON", "Exports")
	f.assign(FeatureOptions{})
	for _, want := range []string{`"linear_issues":[{"description":"Why TEAM-2","key":"TEAM-2","project":"Exports","state":"Done","title":"Export as JSON"}]`,
		`"linear_projects":[{"description":"Goal of Exports","name":"Exports","status":"In Progress"}]`, `"linear_issues":["TEAM-1"],"linear_projects":["Exports"]`} {
		if !strings.Contains(seen, want) {
			t.Fatalf("the input lacks %s: %s", want, seen)
		}
	}
}

func TestLinearContextRanksKeysAndProjects(t *testing.T) {
	f := newFeatureFixture(t)
	f.linkIssue(1, "TEAM-1", "One", "Exports")
	f.linkIssue(1, "TEAM-9", "Nine", "Billing")
	f.linkIssue(2, "TEAM-2", "Two", "Billing")
	f.linkIssue(3, "TEAM-2", "Two", "Billing")
	l, err := f.store.linearContext(context.Background(), repo, []int{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	issues, projects := l.keys([]int{1, 2, 3}, nil)
	if !slices.Equal(issues, []string{"TEAM-2", "TEAM-1", "TEAM-9"}) || !slices.Equal(projects, []string{"Billing", "Exports"}) {
		t.Fatal(issues, projects)
	}
	// Those the item names come first, so the bound never cuts them.
	issues, projects = l.keys([]int{1, 2, 3}, []features.Issue{{Key: "TEAM-9", Project: "Exports"}})
	if !slices.Equal(issues, []string{"TEAM-9", "TEAM-2", "TEAM-1"}) || !slices.Equal(projects, []string{"Exports", "Billing"}) {
		t.Fatal(issues, projects)
	}
	all, described := l.of([]int{1})
	if len(all) != 2 || len(described) != 2 || described[0].Name != "Exports" || described[0].Description != "Goal of Exports" {
		t.Fatal(all, described)
	}
}
