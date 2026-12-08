package uiserver

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/githubreads"
	"github.com/baum-ai/baum/internal/integrations"
	"github.com/baum-ai/baum/internal/prupdate"
	"github.com/baum-ai/baum/internal/repos"
)

// LinkedIssueReads is the GitHub half of a pull request's linked issues.
// *githubreads.Service implements it.
type LinkedIssueReads interface {
	LinkedIssues(ctx context.Context, repository github.Repository, number int) (githubreads.LinkedIssues, error)
	IssueMarkdown(ctx context.Context, repository github.Repository, number int) (githubreads.IssueMarkdown, error)
}

// Bounds on an issue's text the app shows, in bytes.
const (
	issueBodyLimit    = 64 << 10
	issueCommentLimit = 16 << 10
)

var (
	githubIssueID = regexp.MustCompile(`^github:([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+)#([1-9][0-9]{0,8})$`)
	trackerIssue  = regexp.MustCompile(`^([a-z][a-z0-9_-]*):(.+)$`)
)

// issueDetail is one linked issue with its description and comments, text in
// Markdown.
type issueDetail struct {
	ID            string         `json:"id"`
	Provider      string         `json:"provider"`
	Key           string         `json:"key"`
	Title         string         `json:"title"`
	State         string         `json:"state"`
	StateReason   string         `json:"state_reason,omitempty"`
	StateType     string         `json:"state_type,omitempty"`
	URL           string         `json:"url"`
	Repository    string         `json:"repository,omitempty"`
	Number        int            `json:"number,omitempty"`
	Author        string         `json:"author"`
	CreatedAt     string         `json:"created_at"`
	Body          string         `json:"body"`
	Labels        []string       `json:"labels"`
	CommentsTotal int            `json:"comments_total"`
	Comments      []issueComment `json:"comments"`
}

type issueComment struct {
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	URL       string `json:"url"`
}

// LinkedIssuesHandler serves GET /api/prs/issues, the issues linked to a
// pull request (GitHub's closing references, GitHub issues its description
// mentions, then the issues of each connected tracker that reads
// references from the description), and GET /api/prs/issue, one of them with
// its text and comments. The pull request's repository must be picked; the
// issue may be in another.
func LinkedIssuesHandler(registry *repos.Registry, reads LinkedIssueReads, trackers ...integrations.Provider) http.Handler {
	// pull validates the query's repository and pr.
	pull := func(w http.ResponseWriter, r *http.Request) (github.Repository, int, bool) {
		number, err := strconv.Atoi(r.URL.Query().Get("pr"))
		if err != nil || number < 1 {
			http.Error(w, "a positive pr number is required", http.StatusBadRequest)
			return github.Repository{}, 0, false
		}
		name, err := pickedRepository(r.Context(), registry, r.URL.Query().Get("repository"))
		if err != nil {
			apiError(w, err)
			return github.Repository{}, 0, false
		}
		repo, err := github.ParseRepository(name)
		if err != nil {
			apiError(w, err)
			return github.Repository{}, 0, false
		}
		return repo, number, true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/prs/issues", func(w http.ResponseWriter, r *http.Request) {
		repo, number, ok := pull(w, r)
		if !ok {
			return
		}
		linked, err := reads.LinkedIssues(r.Context(), repo, number)
		if err != nil {
			updateFailure(w, err)
			return
		}
		out := make([]githubreads.LinkedIssue, 0, len(linked.Issues))
		seen := map[string]bool{}
		add := func(i githubreads.LinkedIssue) {
			if !seen[i.ID] {
				seen[i.ID] = true
				out = append(out, i)
			}
		}
		for _, i := range linked.Issues {
			add(i)
		}
		for _, p := range trackers {
			resolver, ok := p.(integrations.IssueResolver)
			if !ok {
				continue
			}
			for _, i := range resolver.Issues(r.Context(), linked.Body) {
				add(githubreads.LinkedIssue{ID: p.ID() + ":" + i.Key, Provider: p.ID(), Key: i.Key, Title: i.Title, State: i.State, StateType: i.StateType, URL: i.URL})
			}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /api/prs/issue", func(w http.ResponseWriter, r *http.Request) {
		repo, _, ok := pull(w, r)
		if !ok {
			return
		}
		id := r.URL.Query().Get("id")
		if m := githubIssueID.FindStringSubmatch(id); m != nil {
			// The id names owner/name as GitHub's nameWithOwner does; the
			// issue is on the pull request's host, Enterprise included.
			issueRepo, err := github.ParseRepository(m[1])
			if err != nil {
				http.NotFound(w, r)
				return
			}
			issueRepo.Host = repo.Host
			name := issueRepo.Owner + "/" + issueRepo.Name
			issueNumber, _ := strconv.Atoi(m[2])
			issue, err := reads.IssueMarkdown(r.Context(), issueRepo, issueNumber)
			if err != nil {
				var refusal *prupdate.Error
				if errors.As(err, &refusal) && refusal.Code == prupdate.NotFound {
					http.NotFound(w, r)
					return
				}
				updateFailure(w, err)
				return
			}
			key := "#" + strconv.Itoa(issue.Number)
			if !strings.EqualFold(name, repo.Owner+"/"+repo.Name) {
				key = name + key
			}
			detail := issueDetail{ID: "github:" + name + "#" + strconv.Itoa(issue.Number), Provider: "github", Key: key, Title: issue.Title, State: issue.State,
				StateReason: issue.StateReason, URL: issue.URL, Repository: name, Number: issue.Number, Author: issue.Author, CreatedAt: issue.CreatedAt,
				Body: issue.Body, Labels: issue.Labels, CommentsTotal: issue.CommentsTotal, Comments: make([]issueComment, 0, len(issue.Comments))}
			for _, c := range issue.Comments {
				detail.Comments = append(detail.Comments, issueComment{Author: c.Author, Body: c.Body, CreatedAt: c.CreatedAt, URL: c.URL})
			}
			writeJSON(w, detail)
			return
		}
		m := trackerIssue.FindStringSubmatch(id)
		if m == nil {
			http.NotFound(w, r)
			return
		}
		for _, p := range trackers {
			reader, ok := p.(integrations.IssueReader)
			if !ok || p.ID() != m[1] {
				continue
			}
			issue, err := reader.Issue(r.Context(), m[2])
			if errors.Is(err, integrations.ErrIssueUnavailable) {
				http.Error(w, "The issue tracker could not be reached. Try again.", http.StatusBadGateway)
				return
			}
			if err != nil {
				http.NotFound(w, r)
				return
			}
			detail := issueDetail{ID: p.ID() + ":" + issue.Key, Provider: p.ID(), Key: issue.Key, Title: issue.Title, State: issue.State, StateType: issue.StateType,
				URL: issue.URL, Author: issue.Author, CreatedAt: formatTime(issue.CreatedAt), Body: cutBytes(issue.Body, issueBodyLimit), Labels: append([]string{}, issue.Labels...),
				CommentsTotal: len(issue.Comments), Comments: make([]issueComment, 0, len(issue.Comments))}
			for _, c := range issue.Comments {
				detail.Comments = append(detail.Comments, issueComment{Author: c.Author, Body: cutBytes(c.Body, issueCommentLimit), CreatedAt: formatTime(c.CreatedAt), URL: c.URL})
			}
			writeJSON(w, detail)
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// cutBytes is text with invalid UTF-8 dropped, at most limit bytes and an
// ellipsis when cut.
func cutBytes(text string, limit int) string {
	text = strings.ToValidUTF8(text, "")
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text + "…"
}
