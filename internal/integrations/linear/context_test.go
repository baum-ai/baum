package linear

import (
	"encoding/json"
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
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct{ Variables struct{ ID string } }
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		asked = append(asked, req.Variables.ID)
		mu.Unlock()
		body := `{"data":null,"errors":[{"message":"Entity not found: Issue"}]}`
		if a, ok := answers[req.Variables.ID]; ok {
			body = `{"data":{"issue":` + a + `}}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	pr.Body += " Also TEAM-9."
	items, err := p.Context(t.Context(), pr)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"TEAM-1", "TEAM-2", "TEAM-3", "TEAM-9"}) {
		t.Errorf("asked for %v", asked)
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
