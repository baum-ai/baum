package uiserver

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/githubreads"
	"github.com/baum-ai/baum/internal/integrations"
	"github.com/baum-ai/baum/internal/prupdate"
	"github.com/baum-ai/baum/internal/repos"
)

type fakeLinkedReads struct {
	calls []string
	err   error
	body  string
}

func (f *fakeLinkedReads) LinkedIssues(_ context.Context, r github.Repository, number int) (githubreads.LinkedIssues, error) {
	f.calls = append(f.calls, fmt.Sprintf("linked %s#%d", r, number))
	return githubreads.LinkedIssues{Body: f.body, Issues: []githubreads.LinkedIssue{
		{ID: "github:acme/bare#1", Provider: "github", Key: "#1", Title: "Closing", State: "open", URL: "u1", Repository: "acme/bare", Number: 1, Closes: true},
		{ID: "github:other/repo#3", Provider: "github", Key: "other/repo#3", Title: "Mention", State: "closed", StateReason: "completed", URL: "u3", Repository: "other/repo", Number: 3},
	}}, f.err
}

func (f *fakeLinkedReads) IssueMarkdown(_ context.Context, r github.Repository, number int) (githubreads.IssueMarkdown, error) {
	f.calls = append(f.calls, fmt.Sprintf("issue %s#%d", r, number))
	if f.err != nil {
		return githubreads.IssueMarkdown{}, f.err
	}
	return githubreads.IssueMarkdown{Repository: r.String(), Number: number, Title: "Bug", State: "open", URL: "u", Author: "octocat", CreatedAt: "2026-11-01T10:00:00Z", Body: "**md**",
		Labels: []string{}, CommentsTotal: 3, Comments: []githubreads.IssueComment{{Author: "octocat", Body: "`c`", CreatedAt: "2026-11-02T10:00:00Z", URL: "cu"}}}, nil
}

type fakeTracker struct {
	connected bool
}

func (fakeTracker) ID() string                                     { return "linear" }
func (fakeTracker) Name() string                                   { return "Linear" }
func (fakeTracker) Status(context.Context) integrations.Connection { return integrations.Connection{} }
func (fakeTracker) Connect(context.Context) (string, error)        { return "", nil }
func (fakeTracker) Disconnect(context.Context) error               { return nil }
func (t fakeTracker) Issues(_ context.Context, text string) []integrations.Issue {
	if !t.connected || !strings.Contains(text, "DEMO-12") {
		return nil
	}
	return []integrations.Issue{{Key: "DEMO-12", Title: "Lin", State: "In Progress", StateType: "started", URL: "https://linear.app/ws/issue/DEMO-12/x"}, {Key: "DEMO-12"}}
}
func (t fakeTracker) Issue(_ context.Context, key string) (integrations.IssueDetail, error) {
	if !t.connected || key != "DEMO-12" {
		return integrations.IssueDetail{}, integrations.ErrIssueNotFound
	}
	return integrations.IssueDetail{Issue: integrations.Issue{Key: "DEMO-12", Title: "Lin", State: "In Progress", StateType: "started", URL: "https://linear.app/ws/issue/DEMO-12/x"},
		Author: "Sam", CreatedAt: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), Body: "desc\xff" + strings.Repeat("x", issueBodyLimit),
		Comments: []integrations.IssueComment{{Body: "hi", CreatedAt: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC), URL: "cu"}}}, nil
}

func TestLinkedIssuesHandler(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	if _, err := registry.Pick(context.Background(), "Acme/Bare", nil); err != nil {
		t.Fatal(err)
	}
	reads := &fakeLinkedReads{body: "see DEMO-12"}
	h := LinkedIssuesHandler(registry, reads, fakeTracker{connected: true})
	do := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://local"+path, nil))
		return w
	}
	w := do("/api/prs/issues?repository=ACME/bare&pr=7")
	body := w.Body.String()
	order := []string{`"id":"github:acme/bare#1"`, `"closes":true`, `"id":"github:other/repo#3"`, `"state_reason":"completed"`, `"id":"linear:DEMO-12"`, `"state_type":"started"`}
	last := -1
	for _, want := range order {
		i := strings.Index(body, want)
		if i < 0 || i < last {
			t.Fatalf("%s missing or out of order in %s", want, body)
		}
		last = i
	}
	if w.Code != 200 || strings.Count(body, "linear:DEMO-12") != 1 || strings.Join(reads.calls, ",") != "linked acme/bare#7" {
		t.Fatalf("list: %d %s %v", w.Code, body, reads.calls)
	}
	// Linear is silent when not connected, and the list is never null.
	quiet := LinkedIssuesHandler(registry, &fakeLinkedReads{}, fakeTracker{})
	rec := httptest.NewRecorder()
	quiet.ServeHTTP(rec, httptest.NewRequest("GET", "http://local/api/prs/issues?repository=acme/bare&pr=7", nil))
	if strings.Contains(rec.Body.String(), "linear:") || rec.Code != 200 {
		t.Fatalf("not connected: %d %s", rec.Code, rec.Body.String())
	}

	w = do("/api/prs/issue?repository=acme/bare&pr=7&id=github:other/repo%233")
	for _, want := range []string{`"id":"github:other/repo#3"`, `"key":"other/repo#3"`, `"body":"**md**"`, `"labels":[]`, `"comments_total":3`, `"comments":[{"author":"octocat","body":"` + "`c`" + `"`, `"author":"octocat"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("github detail lacks %s: %s", want, w.Body.String())
		}
	}
	if w.Code != 200 || reads.calls[len(reads.calls)-1] != "issue other/repo#3" {
		t.Fatalf("github detail: %d %v", w.Code, reads.calls)
	}
	if w := do("/api/prs/issue?repository=acme/bare&pr=7&id=github:acme/bare%2312"); !strings.Contains(w.Body.String(), `"key":"#12"`) {
		t.Errorf("same repository key: %s", w.Body.String())
	}
	w = do("/api/prs/issue?repository=acme/bare&pr=7&id=linear:DEMO-12")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"linear:DEMO-12"`) || !strings.Contains(w.Body.String(), `"comments_total":1`) ||
		!strings.Contains(w.Body.String(), `"author":"Sam"`) || !strings.Contains(w.Body.String(), `"created_at":"2026-11-01T10:00:00Z"`) || !strings.Contains(w.Body.String(), `"labels":[]`) ||
		!strings.Contains(w.Body.String(), "…") || len(w.Body.String()) > issueBodyLimit+1000 || strings.Contains(w.Body.String(), "\xff") {
		t.Fatalf("linear detail: %d %.300s", w.Code, w.Body.String())
	}

	for path, status := range map[string]int{
		"/api/prs/issues?repository=acme/other&pr=7":                       404,
		"/api/prs/issue?repository=acme/other&pr=7&id=linear:DEMO-12":      404,
		"/api/prs/issues?repository=acme/bare":                             400,
		"/api/prs/issues?repository=acme/bare&pr=0":                        400,
		"/api/prs/issue?repository=acme/bare&pr=x&id=linear:DEMO-12":       400,
		"/api/prs/issue?repository=acme/bare&pr=7":                         404,
		"/api/prs/issue?repository=acme/bare&pr=7&id=bogus":                404,
		"/api/prs/issue?repository=acme/bare&pr=7&id=github:acme/bare%230": 404,
		"/api/prs/issue?repository=acme/bare&pr=7&id=github:nohash":        404,
		"/api/prs/issue?repository=acme/bare&pr=7&id=jira:DEMO-12":         404,
		"/api/prs/issue?repository=acme/bare&pr=7&id=linear:DEMO-99":       404,
	} {
		if w := do(path); w.Code != status {
			t.Errorf("%s: %d, want %d", path, w.Code, status)
		}
	}
	unconnected := LinkedIssuesHandler(registry, reads, fakeTracker{})
	rec = httptest.NewRecorder()
	unconnected.ServeHTTP(rec, httptest.NewRequest("GET", "http://local/api/prs/issue?repository=acme/bare&pr=7&id=linear:DEMO-12", nil))
	if rec.Code != 404 {
		t.Errorf("not connected: %d", rec.Code)
	}

	reads.err = &prupdate.Error{Code: prupdate.NotFound, Message: "pull request"}
	if w := do("/api/prs/issue?repository=acme/bare&pr=7&id=github:acme/bare%231"); w.Code != 404 {
		t.Errorf("issue not found: %d", w.Code)
	}
	reads.err = &prupdate.Error{Code: prupdate.Failed, Message: "limiting"}
	for _, path := range []string{"/api/prs/issues?repository=acme/bare&pr=7", "/api/prs/issue?repository=acme/bare&pr=7&id=github:acme/bare%231"} {
		if w := do(path); w.Code != 502 || !strings.Contains(w.Body.String(), `"code":"failed"`) {
			t.Errorf("%s failure: %d %s", path, w.Code, w.Body.String())
		}
	}
	reads.err = errors.New("boom")
	if w := do("/api/prs/issues?repository=acme/bare&pr=7"); w.Code != 502 {
		t.Errorf("plain error: %d", w.Code)
	}
}
