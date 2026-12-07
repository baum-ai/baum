package linear

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/bundle"
)

func TestContextReadsNamedIssues(t *testing.T) {
	p := New(t.Context(), "public")
	p.store = &memoryStore{}
	pr := bundle.PullRequest{Title: "TEAM-2: tidy", Body: "See https://linear.app/acme/issue/team-1/x and https://linear.app/other/issue/OPS-9, in UTF-8.", HeadRef: "sam/team-3-tidy", Commits: []bundle.Commit{{Subject: "TEAM-2 again"}}}
	if items, err := p.Context(t.Context(), pr); items != nil || err != nil {
		t.Fatal("not connected", items, err)
	}
	p.credential = &credential{Access: "access", Refresh: "refresh", Expires: time.Now().Add(time.Hour), Workspace: "acme"}
	var mu sync.Mutex
	var asked []string
	status := 200
	// TEAM-1 by link, TEAM-3 by branch, then TEAM-2 and TEAM-9 by text;
	// TEAM-9 names no issue, and Linear answers it with an error.
	answers := map[string]string{
		"TEAM-1": `{"identifier":"TEAM-1","title":"One","url":"https://linear.app/acme/issue/TEAM-1","description":"","state":{"name":"Done"},"comments":{"nodes":[]}}`,
		"TEAM-3": `{"identifier":"TEAM-3","title":"Bad","url":"https://evil.example/TEAM-3","state":{"name":"Done"},"comments":{"nodes":[]}}`,
		"TEAM-2": `{"identifier":"TEAM-2","title":"Two","url":"https://linear.app/acme/issue/TEAM-2","description":"Do two.","state":{"name":"Todo"},"comments":{"nodes":[
			{"body":"Use the cache.","createdAt":"2026-11-21T10:00:00Z","user":{"name":"Kim"}},
			{"body":"Agreed.","createdAt":"2026-11-20T10:00:00Z","user":{"name":"Sam"}}]}}`,
	}
	var requests int
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Query     string
			Variables map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		defer mu.Unlock()
		requests++
		if strings.Contains(req.Query, "teams") {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"data":{"teams":{"nodes":[{"key":"TEAM"},{"key":"ops"}]}}}`))}, nil
		}
		// Like Linear: an identifier that names no issue voids the answer.
		body := `{"data":null,"errors":[{"message":"Entity not found: Issue"}]}`
		if a, ok := answers[req.Variables["id"]]; ok {
			body = `{"data":{"issue":` + a + `}}`
		}
		asked = append(asked, req.Variables["id"])
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	// JIRA-5 and UTF-8 name no team of the workspace and are never asked.
	pr.Body += " Also TEAM-9 and JIRA-5."
	items, err := p.Context(t.Context(), pr)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"TEAM-1", "TEAM-2", "TEAM-3", "TEAM-9"}) || requests != 5 {
		t.Errorf("asked for %v in %d requests", asked, requests)
	}
	want := []bundle.ContextItem{
		{Source: "linear", Kind: "issue", Key: "TEAM-1", Title: "One", State: "Done", URL: "https://linear.app/acme/issue/TEAM-1"},
		{Source: "linear", Kind: "issue", Key: "TEAM-2", Title: "Two", State: "Todo", URL: "https://linear.app/acme/issue/TEAM-2",
			Body: "Do two.\n\nComment by Sam, 2026-11-20:\nAgreed.\n\nComment by Kim, 2026-11-21:\nUse the cache."},
	}
	if len(items) != len(want) {
		t.Fatal(items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d: %+v, want %+v", i, items[i], want[i])
		}
	}
	// The team keys are read once.
	if _, err := p.Context(t.Context(), pr); err != nil || requests != 9 {
		t.Fatal("teams read again", requests, err)
	}
	// Without the team keys, links are still read and the rest is noted.
	p.teams = nil
	asked = nil
	inner := p.client.Transport
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "teams") {
			return &http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader("bad gateway"))}, nil
		}
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		return inner.RoundTrip(r)
	})
	if items, err := p.Context(t.Context(), pr); err == nil || len(items) != 1 || items[0].Key != "TEAM-1" || !slices.Equal(asked, []string{"TEAM-1"}) {
		t.Fatal("team keys unavailable", items, err, asked)
	}
	// An outage and a rate limit are failures, never "no such issue".
	for _, failed := range []struct {
		status int
		body   string
	}{{502, "bad gateway"}, {503, `{"errors":[{"message":"down"}]}`}, {400, `{"errors":[{"extensions":{"code":"RATELIMITED"}}]}`}} {
		p.client.Transport = transport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: failed.status, Body: io.NopCloser(strings.NewReader(failed.body))}, nil
		})
		if items, err := p.Context(t.Context(), pr); items != nil || err == nil || p.reconnect {
			t.Fatal("Linear failing with", failed.status, items, err)
		}
	}
	p.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	status = 401
	if _, err := p.Context(t.Context(), pr); err == nil || !p.reconnect {
		t.Fatal("expired authorization", err)
	}
	p.reconnect = false
	p.credential.Expires = time.Now()
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/oauth/token" {
			t.Error("queried with a refused refresh token")
		}
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`))}, nil
	})
	if _, err := p.Context(t.Context(), pr); err == nil || !p.reconnect {
		t.Fatal("refused refresh", err)
	}
}

func TestIssueBodyKeepsTheNewestComments(t *testing.T) {
	i := &detailNode{Description: "Build it."}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for n := range 40 {
		i.Comments.Nodes = append(i.Comments.Nodes, commentNode{Body: fmt.Sprintf("note %d ", n) + strings.Repeat("x", 400), CreatedAt: start.AddDate(0, 0, n)})
	}
	slices.Reverse(i.Comments.Nodes)
	body := issueBody(i)
	if len(body) > bundle.MaxContextBodyBytes || !strings.HasPrefix(body, "Build it.\n\n[") || !strings.Contains(body, "earlier comment(s) omitted]") {
		t.Fatalf("%d bytes: %.80q", len(body), body)
	}
	if !strings.HasSuffix(body, "note 39 "+strings.Repeat("x", 400)) || strings.Contains(body, "note 0 ") {
		t.Fatal("the newest comments were not the ones kept")
	}
	long := &detailNode{Comments: struct{ Nodes []commentNode }{[]commentNode{{Body: strings.Repeat("y", 3*bundle.MaxContextBodyBytes)}}}}
	if body := issueBody(long); len(body) > bundle.MaxContextBodyBytes || !strings.HasSuffix(body, "[…]") {
		t.Fatalf("a long newest comment was not cut: %d bytes", len(body))
	}
}
