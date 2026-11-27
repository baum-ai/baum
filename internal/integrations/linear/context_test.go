package linear

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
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
	var filter string
	status := 200
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct{ Variables json.RawMessage }
		_ = json.NewDecoder(r.Body).Decode(&req)
		filter = string(req.Variables)
		// TEAM-1 by link, TEAM-3 by branch, then TEAM-2 by text; an
		// identifier that names no issue errs beside the others' data.
		body := `{"data":{
			"i0":{"identifier":"TEAM-1","title":"One","url":"https://linear.app/acme/issue/TEAM-1","description":"","state":{"name":"Done"},"comments":{"nodes":[]}},
			"i1":{"identifier":"TEAM-3","title":"Bad","url":"https://evil.example/TEAM-3","state":{"name":"Done"},"comments":{"nodes":[]}},
			"i2":{"identifier":"TEAM-2","title":"Two","url":"https://linear.app/acme/issue/TEAM-2","description":"Do two.","state":{"name":"Todo"},"comments":{"nodes":[
				{"body":"Use the cache.","createdAt":"2026-11-21T10:00:00Z","user":{"name":"Kim"}},
				{"body":"Agreed.","createdAt":"2026-11-20T10:00:00Z","user":{"name":"Sam"}}]}},
			"i3":null},
			"errors":[{"message":"Entity not found: Issue","path":["i3"]}]}`
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	items, err := p.Context(t.Context(), pr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filter, `"k0":"TEAM-1"`) || !strings.Contains(filter, `"k1":"TEAM-3"`) || !strings.Contains(filter, `"k2":"TEAM-2"`) ||
		strings.Contains(filter, "OPS") || strings.Contains(filter, "UTF") || strings.Count(filter, "TEAM-2") != 1 {
		t.Errorf("variables %s", filter)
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
