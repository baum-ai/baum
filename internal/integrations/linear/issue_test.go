package linear

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/integrations"
)

func TestIssueDetail(t *testing.T) {
	ctx := context.Background()
	p := New(ctx, "public")
	p.store = &memoryStore{value: json.RawMessage(`{"Access":"access","Refresh":"refresh","Expires":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `","Account":"Sam","Workspace":"acme"}`)}
	var queries []string
	reply := `{"data":{"issue":{"identifier":"DEMO-12","title":"Example","url":"https://linear.app/acme/issue/DEMO-12/example","description":"**Do** it","createdAt":"2026-11-01T10:00:00Z",
		"creator":{"name":"Sam"},"state":{"name":"In Progress","type":"started"},"labels":{"nodes":[{"name":"bug"}]},
		"comments":{"nodes":[{"body":"First","createdAt":"2026-11-02T10:00:00Z","url":"https://linear.app/acme/issue/DEMO-12#comment-1","user":{"name":"Ann"}},{"body":"Bot","createdAt":"2026-11-03T10:00:00Z","url":"u","user":null}]}}}}`
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Query     string
			Variables map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		queries = append(queries, req.Query+" "+req.Variables["id"])
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	got, err := p.Issue(ctx, "demo-12")
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "DEMO-12" || got.State != "In Progress" || got.StateType != "started" || got.Author != "Sam" || got.Body != "**Do** it" || len(got.Labels) != 1 ||
		len(got.Comments) != 2 || got.Comments[0].Author != "Ann" || got.Comments[1].Author != "" || got.CreatedAt.Year() != 2026 {
		t.Fatalf("%+v", got)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "comments(first:50,orderBy:createdAt)") || !strings.HasSuffix(queries[0], " DEMO-12") {
		t.Fatalf("queries %v", queries)
	}
	for _, key := range []string{"", "DEMO", "12", "DEMO-12 ", "DEMO-1\"){x}", "../x-1"} {
		if _, err := p.Issue(ctx, key); !errors.Is(err, integrations.ErrIssueNotFound) {
			t.Errorf("key %q: %v", key, err)
		}
	}
	if len(queries) != 1 {
		t.Fatal("a malformed key is never sent to Linear")
	}
	reply = `{"data":{"issue":{"identifier":"DEMO-12","title":"x","url":"https://evil.example/acme/issue/DEMO-12","state":{"name":"Done"}}}}`
	if _, err := p.Issue(ctx, "DEMO-12"); !errors.Is(err, integrations.ErrIssueNotFound) {
		t.Fatalf("a foreign URL: %v", err)
	}
	reply = `{"data":{"issue":null}}`
	if _, err := p.Issue(ctx, "DEMO-13"); !errors.Is(err, integrations.ErrIssueNotFound) {
		t.Fatalf("no issue: %v", err)
	}
	reply = `{"data":null,"errors":[{"message":"Entity not found: Issue"}]}`
	if _, err := p.Issue(ctx, "DEMO-14"); !errors.Is(err, integrations.ErrIssueNotFound) {
		t.Fatalf("unknown issue: %v", err)
	}
	// An outage is not an unknown issue.
	reply = `{"errors":[{"message":"Internal server error"}]}`
	if _, err := p.Issue(ctx, "DEMO-12"); !errors.Is(err, integrations.ErrIssueUnavailable) {
		t.Fatalf("outage: %v", err)
	}
	if err := p.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Issue(ctx, "DEMO-12"); !errors.Is(err, integrations.ErrIssueNotFound) {
		t.Fatalf("not connected: %v", err)
	}
}
