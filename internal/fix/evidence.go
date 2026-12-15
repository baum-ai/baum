package fix

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/baum-ai/baum/internal/github"
)

// Reader is the GitHub REST access a fix needs; *github.RESTReader is one.
type Reader interface {
	Read(ctx context.Context, path, etag string) (int, http.Header, []byte, error)
	Download(ctx context.Context, path string, w io.Writer) (int, error)
}

// PullRequest is what GitHub reports of a pull request a fix is for.
type PullRequest struct {
	// Title is the pull request's, untrusted.
	Title   string
	State   string
	Draft   bool
	HeadSHA string
	// HeadRef is the head branch; HeadRepository and BaseRepository are
	// "owner/name", and differ for a fork.
	HeadRef, HeadRepository string
	BaseRef, BaseRepository string
	// Mergeable is nil while GitHub has not computed it.
	Mergeable      *bool
	MergeableState string
	URL            string
}

// Conflicts reports whether GitHub says the pull request cannot be merged
// cleanly into its base.
func (p PullRequest) Conflicts() bool {
	return (p.Mergeable != nil && !*p.Mergeable) || p.MergeableState == "dirty"
}

// Fork reports a head branch in another repository than the base, which a
// fix never pushes to.
func (p PullRequest) Fork() bool {
	return p.HeadRepository == "" || !strings.EqualFold(p.HeadRepository, p.BaseRepository)
}

func repositoryPath(repository github.Repository) string {
	return "/repos/" + url.PathEscape(repository.Owner) + "/" + url.PathEscape(repository.Name)
}

func readJSON(ctx context.Context, r Reader, path string, v any) error {
	status, _, raw, err := r.Read(ctx, path, "")
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("GitHub answered HTTP %d", status)
	}
	return json.Unmarshal(raw, v)
}

// ReadPullRequest reads an open pull request.
func ReadPullRequest(ctx context.Context, r Reader, repository github.Repository, number int) (PullRequest, error) {
	var raw struct {
		Title, State   string
		Draft          bool
		Mergeable      *bool
		MergeableState string `json:"mergeable_state"`
		HTML           string `json:"html_url"`
		Head, Base     struct {
			SHA, Ref string
			Repo     *struct {
				FullName string `json:"full_name"`
			}
		}
	}
	if err := readJSON(ctx, r, fmt.Sprintf("%s/pulls/%d", repositoryPath(repository), number), &raw); err != nil {
		return PullRequest{}, errors.New("pull request evidence unavailable")
	}
	if raw.State != "open" || raw.Head.SHA == "" || raw.Head.Ref == "" || raw.Base.Ref == "" || raw.Base.Repo == nil {
		return PullRequest{}, errors.New("open pull request evidence required")
	}
	p := PullRequest{Title: bounded(raw.Title, 512), State: raw.State, Draft: raw.Draft, HeadSHA: raw.Head.SHA, HeadRef: raw.Head.Ref, BaseRef: raw.Base.Ref, BaseRepository: raw.Base.Repo.FullName, Mergeable: raw.Mergeable, MergeableState: raw.MergeableState, URL: raw.HTML}
	if raw.Head.Repo != nil {
		p.HeadRepository = raw.Head.Repo.FullName
	}
	return p, nil
}

// CanPush reports whether the signed-in account may push to the repository:
// GitHub's permissions.push, which write, maintain and admin access give.
// Who wrote the pull request does not matter; whoever confirms the fix pushes.
func CanPush(ctx context.Context, r Reader, repository github.Repository) (bool, error) {
	var raw struct {
		Permissions *struct {
			Push bool `json:"push"`
		} `json:"permissions"`
	}
	if err := readJSON(ctx, r, repositoryPath(repository), &raw); err != nil {
		return false, err
	}
	return raw.Permissions != nil && raw.Permissions.Push, nil
}

// Check is a failing check of a pull request's head commit. Everything but
// Name and Conclusion comes from the check's own output and is untrusted.
type Check struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	// Status is queued, in_progress or completed; AllChecks sets it, and
	// Conclusion is then empty until the check completes.
	Status string `json:"status,omitempty"`
	// Title, Summary and Text are a check run's output; a commit status has
	// its description in Summary.
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Text    string `json:"text,omitempty"`
	// Log is the part of a GitHub Actions job's log that shows the failure,
	// read by Logs.
	Log string `json:"log,omitempty"`
	// JobID is the GitHub Actions job behind a check run, 0 for another app.
	JobID int64 `json:"-"`
	// ID is the check run's ID, set by AllChecks; 0 for a commit status.
	ID int64 `json:"-"`
	// Actions reports a check run of GitHub Actions, whose ID is the job
	// whose log GitHub keeps; set by AllChecks.
	Actions bool `json:"-"`
	// URL is where the check's details are: the app's details page, else
	// the check run on GitHub, or a commit status's target. The app links it;
	// the prompt leaves it out.
	URL string `json:"-"`
}

// Bounds on what a check contributes to a prompt.
const (
	maxCheckField = 4 << 10
	maxChecks     = 20
	MaxLogChecks  = 4
	MaxLogLines   = 200
	maxLogBytes   = 32 << 10
)

// failing are the check-run conclusions and commit-status states that make
// the checks fail.
var failing = map[string]bool{"failure": true, "timed_out": true, "startup_failure": true, "action_required": true, "error": true}

// rerunnable says whether a GitHub Actions run that ended with conclusion can
// be re-run from the app: a failing one, or one that was cancelled.
func rerunnable(conclusion string) bool { return failing[conclusion] || conclusion == "cancelled" }

// FailingChecks lists the head commit's failing check runs (their latest
// attempt) and commit statuses, at most 20, with their output bounded.
func FailingChecks(ctx context.Context, r Reader, repository github.Repository, sha string) ([]Check, error) {
	var checks []Check
	workflows := workflowNames{ctx: ctx, r: r, repository: repository, sha: sha}
	path := repositoryPath(repository) + "/commits/" + url.PathEscape(sha)
	for page := 1; len(checks) < maxChecks && page <= maxCheckPages; page++ {
		var runs struct {
			CheckRuns []struct {
				ID         int64
				Name       string
				Conclusion string
				HTMLURL    string `json:"html_url"`
				DetailsURL string `json:"details_url"`
				App        *struct{ Slug string }
				CheckSuite *struct{ ID int64 } `json:"check_suite"`
				Output     struct{ Title, Summary, Text string }
			} `json:"check_runs"`
		}
		if err := readJSON(ctx, r, fmt.Sprintf("%s/check-runs?per_page=100&filter=latest&page=%d", path, page), &runs); err != nil {
			return nil, fmt.Errorf("reading the checks: %w", err)
		}
		for _, run := range runs.CheckRuns {
			if !failing[run.Conclusion] {
				continue
			}
			actions := run.App != nil && run.App.Slug == "github-actions"
			check := Check{Name: bounded(workflows.name(actions, run.CheckSuite, run.Name), 256), Conclusion: run.Conclusion, Title: bounded(run.Output.Title, 512), Summary: bounded(run.Output.Summary, maxCheckField), Text: bounded(run.Output.Text, maxCheckField), URL: cmp.Or(run.DetailsURL, run.HTMLURL)}
			if actions {
				check.JobID = run.ID
			}
			checks = append(checks, check)
			if len(checks) == maxChecks {
				break
			}
		}
		if len(runs.CheckRuns) < 100 {
			break
		}
	}
	statuses, _, err := readStatuses(ctx, r, path)
	if err != nil {
		return nil, err
	}
	for _, status := range statuses {
		if failing[status.State] {
			checks = append(checks, Check{Name: bounded(status.Context, 256), Conclusion: status.State, Summary: bounded(status.Description, maxCheckField), URL: status.TargetURL})
		}
	}
	return checks[:min(len(checks), maxChecks)], nil
}

// workflowNames names a GitHub Actions job's check run as GitHub lists it,
// after its workflow: "API CI / lint". The commit's workflow runs are read
// once, on the first job asked about; a failed read leaves the jobs their own
// names, as other apps' checks keep theirs.
type workflowNames struct {
	ctx        context.Context
	r          Reader
	repository github.Repository
	sha        string
	read       bool
	bySuite    map[int64]string
	runs       []workflowRun
}

type workflowRun struct {
	Name, Event  string
	WorkflowID   int64 `json:"workflow_id"`
	RunNumber    int   `json:"run_number"`
	CheckSuiteID int64 `json:"check_suite_id"`
}

// replaced is whether a later run of the same workflow, for the same event,
// replaced the one suite belongs to.
func (w *workflowNames) replaced(suite int64) bool {
	i := slices.IndexFunc(w.runs, func(run workflowRun) bool { return run.CheckSuiteID == suite })
	if suite == 0 || i < 0 || w.runs[i].WorkflowID == 0 {
		return false
	}
	run := w.runs[i]
	return slices.ContainsFunc(w.runs, func(later workflowRun) bool {
		return later.WorkflowID == run.WorkflowID && later.Event == run.Event && later.RunNumber > run.RunNumber
	})
}

func (w *workflowNames) name(actions bool, suite *struct{ ID int64 }, job string) string {
	if !actions || suite == nil || suite.ID == 0 {
		return job
	}
	if !w.read {
		w.read = true
		w.bySuite = map[int64]string{}
		for page := 1; page <= maxWorkflowPages; page++ {
			var list struct {
				WorkflowRuns []workflowRun `json:"workflow_runs"`
			}
			if readJSON(w.ctx, w.r, fmt.Sprintf("%s/actions/runs?head_sha=%s&per_page=100&page=%d", repositoryPath(w.repository), url.QueryEscape(w.sha), page), &list) != nil {
				break
			}
			w.runs = append(w.runs, list.WorkflowRuns...)
			for _, run := range list.WorkflowRuns {
				if run.Name != "" && run.CheckSuiteID != 0 {
					w.bySuite[run.CheckSuiteID] = run.Name
				}
			}
			if len(list.WorkflowRuns) < 100 {
				break
			}
		}
	}
	if workflow := w.bySuite[suite.ID]; workflow != "" {
		return workflow + " / " + job
	}
	return job
}

// MaxAllChecks bounds how many checks the app lists; AllChecks reads more, up
// to maxCheckPages and maxStatusPages, so that sorting can choose which stay.
const MaxAllChecks = 100

// Bounds on the pages AllChecks reads, 100 entries each: check runs, commit
// statuses and, for naming Actions jobs, workflow runs. A head past them is
// reported as having more checks than were read.
const (
	maxCheckPages    = 5
	maxStatusPages   = 3
	maxWorkflowPages = 3
)

// commitStatus is one commit status of a head, as GitHub's combined status
// lists it.
type commitStatus struct {
	Context, State, Description string
	TargetURL                   string `json:"target_url"`
}

// readStatuses reads the head's commit statuses, at most maxStatusPages pages
// of 100; total is how many GitHub reports, never fewer than returned.
func readStatuses(ctx context.Context, r Reader, path string) (statuses []commitStatus, total int, err error) {
	for page := 1; page <= maxStatusPages; page++ {
		var combined struct {
			TotalCount int `json:"total_count"`
			Statuses   []commitStatus
		}
		if err := readJSON(ctx, r, fmt.Sprintf("%s/status?per_page=100&page=%d", path, page), &combined); err != nil {
			return nil, 0, fmt.Errorf("reading the commit statuses: %w", err)
		}
		total = max(total, combined.TotalCount)
		statuses = append(statuses, combined.Statuses...)
		if len(combined.Statuses) < 100 || len(statuses) >= combined.TotalCount {
			break
		}
	}
	return statuses, max(total, len(statuses)), nil
}

// AllChecks lists every check run (their latest attempt) and commit status
// of the head commit, passing or not, with their output bounded, in no
// particular order. It reads at most maxCheckPages pages of check runs and
// maxStatusPages of statuses, so a head with more has more checks than are
// returned; total is how many GitHub reports (never fewer than returned).
// The caller sorts and caps the list. A commit status that is pending is
// in_progress, and any other is completed; JobID is set only for a failing or
// cancelled GitHub Actions run, which the app can re-run.
// A cancelled run that a later run of its workflow replaced is left out, and
// of the total: its jobs say nothing about the commit.
func AllChecks(ctx context.Context, r Reader, repository github.Repository, sha string) (checks []Check, total int, err error) {
	workflows := workflowNames{ctx: ctx, r: r, repository: repository, sha: sha}
	path := repositoryPath(repository) + "/commits/" + url.PathEscape(sha)
	runTotal, read, replaced := 0, 0, 0
	for page := 1; page <= maxCheckPages; page++ {
		var runs struct {
			TotalCount int `json:"total_count"`
			CheckRuns  []struct {
				ID         int64
				Name       string
				Status     string
				Conclusion string
				HTMLURL    string `json:"html_url"`
				DetailsURL string `json:"details_url"`
				App        *struct{ Slug string }
				CheckSuite *struct{ ID int64 } `json:"check_suite"`
				Output     struct{ Title, Summary string }
			} `json:"check_runs"`
		}
		if err := readJSON(ctx, r, fmt.Sprintf("%s/check-runs?per_page=100&filter=latest&page=%d", path, page), &runs); err != nil {
			return nil, 0, fmt.Errorf("reading the checks: %w", err)
		}
		runTotal = max(runTotal, runs.TotalCount)
		for _, run := range runs.CheckRuns {
			actions := run.App != nil && run.App.Slug == "github-actions"
			check := Check{ID: run.ID, Actions: actions, Name: bounded(workflows.name(actions, run.CheckSuite, run.Name), 256), Status: run.Status, Title: bounded(run.Output.Title, 512), Summary: bounded(run.Output.Summary, 512), URL: cmp.Or(run.DetailsURL, run.HTMLURL)}
			// GitHub also reports waiting, requested and pending runs, which
			// have not started.
			if check.Status != "completed" && check.Status != "in_progress" {
				check.Status = "queued"
			}
			if check.Status == "completed" {
				check.Conclusion = run.Conclusion
				if actions && rerunnable(run.Conclusion) {
					check.JobID = run.ID
				}
			}
			read++
			if actions && check.Conclusion == "cancelled" && run.CheckSuite != nil && workflows.replaced(run.CheckSuite.ID) {
				replaced++
				continue
			}
			checks = append(checks, check)
		}
		if len(runs.CheckRuns) < 100 || read >= runs.TotalCount {
			break
		}
	}
	runTotal = max(runTotal, read) - replaced
	statuses, statusTotal, err := readStatuses(ctx, r, path)
	if err != nil {
		return nil, 0, err
	}
	for _, status := range statuses {
		check := Check{Name: bounded(status.Context, 256), Status: "completed", Conclusion: status.State, Summary: bounded(status.Description, 512), URL: status.TargetURL}
		if status.State == "pending" {
			check.Status, check.Conclusion = "in_progress", ""
		}
		checks = append(checks, check)
	}
	return checks, runTotal + statusTotal, nil
}

// Logs reads the job log of the first four failing GitHub Actions checks
// and keeps, of each, the last 200 lines up to the end of the step that
// failed (jobLog), at most 32 KiB. A log that cannot be read is left out.
func Logs(ctx context.Context, r Reader, repository github.Repository, checks []Check) []Check {
	out := append([]Check(nil), checks...)
	read := 0
	for i := range out {
		if out[i].JobID == 0 || read == MaxLogChecks {
			continue
		}
		read++
		var log jobLog
		status, err := r.Download(ctx, fmt.Sprintf("%s/actions/jobs/%d/logs", repositoryPath(repository), out[i].JobID), &log)
		if err != nil || status != http.StatusOK {
			continue
		}
		out[i].Log = log.String()
	}
	return out
}

func bounded(text string, limit int) string {
	text = strings.ToValidUTF8(text, "")
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "") + "…"
}
