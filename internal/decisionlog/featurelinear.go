package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/features"
	"github.com/baum-ai/baum/internal/integrations/linear"
)

// LinearIssues reads the Linear issues pull requests name, with the
// person's own connection; *linear.Provider is one. Workspace is the
// connected workspace, "" without one.
type LinearIssues interface {
	Workspace(context.Context) string
	LinkPulls(context.Context, []bundle.PullRequest) ([][]linear.LinkedIssue, error)
}

// Linear issues are read again for a pull request that changed, and every
// linearRecheck for one with an issue not yet completed or canceled, so its
// state stays current. linearBatch pull requests are read together.
const (
	linearRecheck = 6 * time.Hour
	linearBatch   = 200
)

// linkIssues stores the Linear issues and projects of the repository's pull
// requests that are due (README.md, "Linear issues"). Without a connection
// it does nothing; a failed read is logged and tried on the next pass.
func (w *FeatureWorker) linkIssues(ctx context.Context, repository string) {
	if w.Linear == nil {
		return
	}
	workspace := w.Linear.Workspace(ctx)
	if workspace == "" {
		return
	}
	for {
		n, err := w.Store.linkIssues(ctx, w.Linear, repository, workspace, w.now())
		if errors.Is(err, linear.ErrNotConnected) {
			return
		}
		// A read Linear's disconnect overtook leaves nothing behind.
		if w.Linear.Workspace(ctx) == "" {
			if err := w.Store.ForgetLinear(ctx); err != nil {
				w.logger().Warn("feature log: Linear issues read before the disconnect not dropped", "error", err)
			}
			return
		}
		if err != nil && ctx.Err() != nil || err == nil && n == 0 {
			return
		}
		// A lasting outage or rate limit is logged when it starts and ends.
		w.mu.Lock()
		changed := w.linearFailing != (err != nil)
		w.linearFailing = err != nil
		w.mu.Unlock()
		if changed && err != nil {
			w.logger().Warn("feature log: linked Linear issues not read, tried again each pass", "repository", repository, "error", err)
		} else if changed {
			w.logger().Info("feature log: linked Linear issues read again", "repository", repository)
		}
		if err != nil || n < linearBatch {
			return
		}
	}
}

// linkIssues reads and stores the issues of up to linearBatch due pull
// requests, and says how many it read. A pull request read with another
// workspace is due.
func (s *Store) linkIssues(ctx context.Context, l LinearIssues, repository, workspace string, now time.Time) (int, error) {
	type due struct {
		number  int
		updated int64
		pr      bundle.PullRequest
	}
	pulls, err := collect(func(rows *sql.Rows) (due, error) {
		var d due
		err := rows.Scan(&d.number, &d.pr.Title, &d.pr.Body, &d.pr.HeadRef, &d.updated)
		d.pr.Number = d.number
		return d, err
	})(s.db.QueryContext(ctx, `SELECT p.number, p.title, p.body, p.head_ref, p.updated_at FROM pull_request p
LEFT JOIN pull_issue_read r ON r.repository=p.repository AND r.number=p.number
WHERE p.repository=?1 AND (r.number IS NULL OR r.workspace!=?4 OR r.pull_updated_at!=p.updated_at OR r.read_at<?2 AND EXISTS(
  SELECT 1 FROM pull_request_issue i WHERE i.repository=p.repository AND i.number=p.number AND i.state_type NOT IN ('completed','canceled')))
ORDER BY p.updated_at DESC LIMIT ?3`, repository, now.Add(-linearRecheck).UnixMilli(), linearBatch, workspace))
	if err != nil || len(pulls) == 0 {
		return 0, err
	}
	asked := make([]bundle.PullRequest, len(pulls))
	for i, p := range pulls {
		asked[i] = p.pr
	}
	issues, err := l.LinkPulls(ctx, asked)
	if err != nil {
		return 0, err
	}
	at := now.UnixMilli()
	return len(pulls), s.inTx(ctx, func(tx *sql.Tx) error {
		for n, p := range pulls {
			if _, err := tx.ExecContext(ctx, `DELETE FROM pull_request_issue WHERE repository=? AND number=?`, repository, p.number); err != nil {
				return err
			}
			for position, i := range issues[n] {
				var project string
				if i.Project != nil {
					project = i.Project.ID
					if _, err := tx.ExecContext(ctx, `INSERT INTO linear_project(id, name, description, state, state_type, url, read_at) VALUES (?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description, state=excluded.state, state_type=excluded.state_type,
url=excluded.url, read_at=excluded.read_at`, project, i.Project.Name, i.Project.Description, i.Project.State, i.Project.StateType, i.Project.URL, at); err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO pull_request_issue(repository, number, key, position, title, description, state, state_type,
project_id, url, read_at, named_in) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, repository, p.number, i.Key, position, i.Title, i.Description, i.State, i.StateType,
					project, i.URL, at, cmp.Or(i.NamedIn, "text")); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO pull_issue_read(repository, number, workspace, pull_updated_at, read_at) VALUES (?,?,?,?,?)
ON CONFLICT(repository, number) DO UPDATE SET workspace=excluded.workspace, pull_updated_at=excluded.pull_updated_at, read_at=excluded.read_at`,
				repository, p.number, workspace, p.updated, at); err != nil {
				return err
			}
		}
		return nil
	})
}

// IssueLink is a Linear issue a pull request names, as the Timeline lists
// it. Named is set when its branch or title names it, the pull request is
// for it; else it only mentions it in its description or commits.
type IssueLink struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	URL   string `json:"url"`
	State string `json:"state"`
	Named bool   `json:"named"`
}

// pullIssues are the stored issues of the repository's pull requests by
// number, in the order each names them.
func (s *Store) pullIssues(ctx context.Context, repository string, numbers []int) (map[int][]IssueLink, error) {
	out := map[int][]IssueLink{}
	if len(numbers) == 0 {
		return out, nil
	}
	args := []any{repository}
	for _, n := range numbers {
		args = append(args, n)
	}
	type row struct {
		number int
		link   IssueLink
	}
	rows, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		return r, rows.Scan(&r.number, &r.link.Key, &r.link.Title, &r.link.URL, &r.link.State, &r.link.Named)
	})(s.db.QueryContext(ctx, `SELECT number, key, title, url, state, named_in IN ('branch','title') FROM pull_request_issue WHERE repository=?1 AND number IN (`+
		placeholders(2, len(numbers))+`) ORDER BY number, position`, args...))
	for _, r := range rows {
		out[r.number] = append(out[r.number], r.link)
	}
	return out, err
}

// linearContext is the stored Linear context of some pull requests, as the
// feature prompts read it (README.md, "Linear context"): each pull
// request's issues in the order it names them, and their projects by name.
type linearContext struct {
	issues   map[int][]features.Issue
	projects map[string]features.Project
	// order names the projects in the order their issues are first named.
	order []string
}

// linearContext reads the stored Linear context of the repository's pull
// requests numbers; empty without any.
func (s *Store) linearContext(ctx context.Context, repository string, numbers []int) (linearContext, error) {
	out := linearContext{issues: map[int][]features.Issue{}, projects: map[string]features.Project{}}
	if len(numbers) == 0 {
		return out, nil
	}
	type row struct {
		number  int
		issue   features.Issue
		project features.Project
	}
	var rows []row
	for chunk := range slices.Chunk(numbers, 500) {
		args := []any{repository}
		for _, n := range chunk {
			args = append(args, n)
		}
		read, err := collect(func(rows *sql.Rows) (row, error) {
			var r row
			return r, rows.Scan(&r.number, &r.issue.Key, &r.issue.Title, &r.issue.Description, &r.issue.State, &r.issue.Project,
				&r.project.Description, &r.project.Status)
		})(s.db.QueryContext(ctx, `SELECT i.number, i.key, i.title, i.description, i.state, COALESCE(p.name, ''), COALESCE(p.description, ''), COALESCE(p.state, '')
FROM pull_request_issue i LEFT JOIN linear_project p ON p.id=i.project_id
WHERE i.repository=?1 AND i.number IN (`+placeholders(2, len(chunk))+`) ORDER BY i.number, i.position`, args...))
		if err != nil {
			return out, err
		}
		rows = append(rows, read...)
	}
	for _, r := range rows {
		out.issues[r.number] = append(out.issues[r.number], r.issue)
		if name := r.issue.Project; name != "" {
			if _, ok := out.projects[name]; !ok {
				r.project.Name = name
				out.projects[name] = r.project
				out.order = append(out.order, name)
			}
		}
	}
	return out, nil
}

// of are the issues of numbers, in order, and their projects, most issues
// first.
func (l linearContext) of(numbers []int) ([]features.Issue, []features.Project) {
	var issues []features.Issue
	for _, n := range numbers {
		issues = append(issues, l.issues[n]...)
	}
	var projects []features.Project
	for _, name := range l.ranked(numbers, func(i features.Issue) string { return i.Project }, nil) {
		projects = append(projects, l.projects[name])
	}
	return issues, projects
}

// keys are the issue keys and project names of numbers: those first named
// in first, then those of most of numbers.
func (l linearContext) keys(numbers []int, first []features.Issue) ([]string, []string) {
	key, project := func(i features.Issue) string { return i.Key }, func(i features.Issue) string { return i.Project }
	return l.ranked(numbers, key, first), l.ranked(numbers, project, first)
}

// shown reports whether there is any Linear context: a call then uses its
// stage's Linear version, and a call without any is as before.
func (l linearContext) shown() bool { return len(l.issues) > 0 }

// ranked are the distinct non-empty values of numbers' issues: those of
// first first, then those of most pull requests, ties in the order first
// named.
func (l linearContext) ranked(numbers []int, value func(features.Issue) string, first []features.Issue) []string {
	counts := map[string]int{}
	var order []string
	for _, n := range numbers {
		seen := map[string]bool{}
		for _, i := range l.issues[n] {
			if v := value(i); v != "" && !seen[v] {
				seen[v] = true
				if counts[v] == 0 {
					order = append(order, v)
				}
				counts[v]++
			}
		}
	}
	named := func(v string) bool {
		return slices.ContainsFunc(first, func(i features.Issue) bool { return value(i) == v })
	}
	slices.SortStableFunc(order, func(a, b string) int {
		switch na, nb := named(a), named(b); {
		case na && !nb:
			return -1
		case nb && !na:
			return 1
		}
		return counts[b] - counts[a]
	})
	return order
}

// pullNumbers are the pull request numbers of items, in order.
func pullNumbers[T any](items []T, number func(T) int) []int {
	out := make([]int, len(items))
	for i, item := range items {
		out[i] = number(item)
	}
	return out
}

// ForgetLinear drops every Linear issue and project the feature log keeps,
// and which pull requests were read, so with Linear disconnected features
// read as they do without it; a new connection reads them all again.
func (s *Store) ForgetLinear(ctx context.Context) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM pull_request_issue; DELETE FROM pull_issue_read; DELETE FROM linear_project;`)
		return err
	})
}

// migrateLinear gives a store's linked issues where each pull request
// names them (named_in), and reads them all again to fill it.
func migrateLinear(ctx context.Context, db *sql.DB) error {
	var found int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('pull_request_issue') WHERE name='named_in'`).Scan(&found); err != nil || found > 0 {
		return err
	}
	_, err := db.ExecContext(ctx, `ALTER TABLE pull_request_issue ADD COLUMN named_in TEXT NOT NULL DEFAULT 'text'; DELETE FROM pull_issue_read;`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		// Another process opening the store added it first.
		return nil
	}
	return err
}
