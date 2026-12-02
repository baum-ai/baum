package githubreads

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/baum-ai/baum/internal/github"
)

// queryService answers each GraphQL request with reply(query, variables) and
// records the queries.
func queryService(reply func(query string, variables map[string]any) string, sent *[]string) *Service {
	var mu sync.Mutex
	client := github.New(func(context.Context, string) (string, error) { return "t", nil }, github.Options{Transport: transport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Query     string
			Variables map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		*sent = append(*sent, body.Query)
		mu.Unlock()
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply(body.Query, body.Variables))), Request: r}, nil
	})})
	return &Service{Client: client}
}

func TestLinkedIssuesClosingThenMentions(t *testing.T) {
	body := "Fixes #1 and acme/other#3.\n\n```\n#99\n```\nThe `#98` span is code. See https://github.com/acme/app/issues/2, #7 (a pull request) and #2 again.\n" +
		"~~~\nacme/x#97\n~~~\n"
	var sent []string
	s := queryService(func(query string, v map[string]any) string {
		switch {
		case strings.Contains(query, "query PullRequestIssues("):
			b, _ := json.Marshal(body)
			return `{"data":{"repository":{"pullRequest":{"body":` + string(b) + `,"closingIssuesReferences":{"nodes":[` +
				`{"number":1,"title":"Closing","state":"OPEN","stateReason":null,"url":"https://github.com/acme/app/issues/1","repository":{"nameWithOwner":"acme/app"}}]}}}}}`
		case strings.Contains(query, "query MentionedIssues("):
			// Mentions are acme/other#3, acme/app#2 and acme/app#7 (#1 is
			// known); #7 is a pull request: null with a NOT_FOUND error.
			if v["o0"] != "acme" || v["n0"] != "other" || v["i0"] != float64(3) || v["i1"] != float64(2) || v["i2"] != float64(7) || v["i3"] != nil {
				t.Errorf("variables %v", v)
			}
			return `{"data":{"i0":{"issue":{"number":3,"title":"Other","state":"CLOSED","stateReason":"NOT_PLANNED","url":"https://github.com/acme/other/issues/3","repository":{"nameWithOwner":"acme/other"}}},` +
				`"i1":{"issue":{"number":2,"title":"Mentioned","state":"OPEN","stateReason":null,"url":"https://github.com/acme/app/issues/2","repository":{"nameWithOwner":"acme/app"}}},"i2":{"issue":null}},` +
				`"errors":[{"type":"NOT_FOUND","message":"Could not resolve to an Issue with the number of 7.","path":["i2","issue"]}]}`
		}
		t.Errorf("query %s", query)
		return `{}`
	}, &sent)
	for range 2 {
		got, err := s.LinkedIssues(context.Background(), repo, 5)
		if err != nil {
			t.Fatal(err)
		}
		if got.Body != body || len(got.Issues) != 3 {
			t.Fatalf("%+v", got)
		}
		want := []LinkedIssue{
			{ID: "github:acme/app#1", Provider: "github", Key: "#1", Title: "Closing", State: "open", URL: "https://github.com/acme/app/issues/1", Repository: "acme/app", Number: 1, Closes: true},
			{ID: "github:acme/other#3", Provider: "github", Key: "acme/other#3", Title: "Other", State: "closed", StateReason: "not_planned", URL: "https://github.com/acme/other/issues/3", Repository: "acme/other", Number: 3},
			{ID: "github:acme/app#2", Provider: "github", Key: "#2", Title: "Mentioned", State: "open", URL: "https://github.com/acme/app/issues/2", Repository: "acme/app", Number: 2},
		}
		for i, w := range want {
			if got.Issues[i] != w {
				t.Errorf("issue %d: %+v, want %+v", i, got.Issues[i], w)
			}
		}
	}
	if len(sent) != 2 {
		t.Errorf("two reads, cached the second time: %d requests", len(sent))
	}
}

// On an Enterprise server GitHub still names repositories owner/name, so the
// pull request's own issues keep their short key.
func TestLinkedIssuesOnEnterprise(t *testing.T) {
	t.Setenv("GH_HOST", "ghe.example.com")
	var sent []string
	s := queryService(func(string, map[string]any) string {
		return `{"data":{"repository":{"pullRequest":{"body":"","closingIssuesReferences":{"nodes":[` +
			`{"number":1,"title":"Closing","state":"OPEN","stateReason":null,"url":"https://ghe.example.com/acme/app/issues/1","repository":{"nameWithOwner":"acme/app"}},` +
			`{"number":2,"title":"Elsewhere","state":"OPEN","stateReason":null,"url":"https://ghe.example.com/acme/lib/issues/2","repository":{"nameWithOwner":"acme/lib"}}]}}}}}`
	}, &sent)
	got, err := s.LinkedIssues(context.Background(), github.Repository{Host: "ghe.example.com", Owner: "acme", Name: "app"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Issues) != 2 || got.Issues[0].Key != "#1" || got.Issues[0].ID != "github:acme/app#1" || got.Issues[1].Key != "acme/lib#2" {
		t.Errorf("enterprise: %+v", got.Issues)
	}
}

func TestLinkedIssuesWithoutMentionsIsOneRequestAndNeverNull(t *testing.T) {
	var sent []string
	s := queryService(func(string, map[string]any) string {
		return `{"data":{"repository":{"pullRequest":{"body":"nothing here","closingIssuesReferences":{"nodes":[]}}}}}`
	}, &sent)
	got, err := s.LinkedIssues(context.Background(), repo, 5)
	if err != nil || got.Issues == nil || len(got.Issues) != 0 || len(sent) != 1 {
		t.Fatalf("%+v %v %d", got, err, len(sent))
	}
}

func TestLinkedIssuesFailure(t *testing.T) {
	var sent []string
	s := queryService(func(string, map[string]any) string {
		return `{"data":{"repository":{"pullRequest":null}}}`
	}, &sent)
	if _, err := s.LinkedIssues(context.Background(), repo, 5); err == nil {
		t.Fatal("a missing pull request is an error")
	}
}

func TestMentions(t *testing.T) {
	text := "Closes #1, fixes acme/app#2 and Other-Org/lib.js#3. https://github.com/x/y/issues/4#issuecomment-5 `#5` ``#6 ` #7`` `unclosed #10\n" +
		"```\n#8\n```\n&#11 a#12 x/y/#13 #9\n```go\n#14\n```\n#15"
	var got []string
	for _, r := range mentions(text, repo) {
		got = append(got, r.Owner+"/"+r.Name+"#"+itoa(r.Number))
	}
	want := "acme/app#1 acme/app#2 Other-Org/lib.js#3 x/y#4 acme/app#10 acme/app#9 acme/app#15"
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	// On an Enterprise server, issue URLs on that host count and github.com's
	// do not.
	ghe := github.Repository{Host: "ghe.example.com", Owner: "acme", Name: "app"}
	got = nil
	for _, r := range mentions("https://github.com/x/y/issues/4 https://GHE.example.com/x/y/issues/5 #6", ghe) {
		got = append(got, r.Owner+"/"+r.Name+"#"+itoa(r.Number))
	}
	if strings.Join(got, " ") != "x/y#5 acme/app#6" {
		t.Errorf("enterprise: %v", got)
	}
	var many strings.Builder
	for i := 1; i <= 30; i++ {
		many.WriteString("#" + itoa(i) + " ")
	}
	if n := len(mentions(many.String(), repo)); n != maxMentions {
		t.Errorf("%d mentions, want the first %d", n, maxMentions)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestIssueMarkdownKeepsMarkdownAndSharesTheIssueCache(t *testing.T) {
	long := strings.Repeat("é", maxIssueBody)
	reply := `{"data":{"repository":{"issue":{"number":3,"title":"Bug","state":"CLOSED","stateReason":"COMPLETED","url":"https://x/3","createdAt":"2026-01-01T00:00:00Z","closedAt":null,"body":"**It** breaks.\u0000 ` + long + `",
	"author":{"login":"alice"},"labels":{"nodes":[{"name":"bug"}]},
	"comments":{"totalCount":9,"nodes":[{"author":null,"body":"` + "`code`" + ` ` + strings.Repeat("x", maxIssueReply) + `","createdAt":"2026-01-01T01:00:00Z","url":"u"}]},
	"closedByPullRequestsReferences":{"nodes":[]},"timelineItems":{"nodes":[]}}}}}`
	var sent []string
	s := queryService(func(string, map[string]any) string { return reply }, &sent)
	md, err := s.IssueMarkdown(context.Background(), repo, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(md.Body, "**It** breaks.") || !strings.HasSuffix(md.Body, "…") || len(md.Body) > maxIssueBody+len("…") || md.State != "closed" || md.StateReason != "completed" || md.Author != "alice" || md.CommentsTotal != 9 {
		t.Fatalf("%.60q %+v", md.Body, md)
	}
	if c := md.Comments[0]; c.Author != "" || !strings.HasPrefix(c.Body, "`code` ") || len(c.Body) > maxIssueReply+len("…") || !strings.HasSuffix(c.Body, "…") {
		t.Fatalf("comment %.40q", c.Body)
	}
	if _, err := s.Issue(context.Background(), repo, 3); err != nil || len(sent) != 1 {
		t.Fatalf("the agents' issue read shares the entry: %v, %d requests", err, len(sent))
	}
}
