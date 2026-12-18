package linear

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/credentialstore"
)

func TestLinkPullsReadsNamedIssuesInBatches(t *testing.T) {
	p := New(t.Context(), "public")
	p.store = &memoryStore{}
	pulls := []bundle.PullRequest{
		// By branch, in lower case.
		{Title: "Code anchoring", HeadRef: "paul/team-2479-code-anchoring"},
		// By key in the body; JIRA-5 and UTF-8 name no team and are never
		// asked; TEAM-9 names no issue.
		// TEAM-012 is TEAM-12, asked once.
		{Title: "Tidy", Body: "Fixes TEAM-12, TEAM-012, TEAM-9 and JIRA-5, in UTF-8."},
		// By link to this workspace's issue; another workspace's is ignored.
		{Title: "Ops", Body: "https://linear.app/acme/issue/ops-3/x and https://linear.app/other/issue/OPS-4"},
		{Title: "Nothing named"},
		// By key in the title, written with a leading zero.
		{Title: "TEAM-012: twelve again", Body: "See TEAM-12."},
	}
	if _, err := p.LinkPulls(t.Context(), pulls); err != ErrNotConnected {
		t.Fatal("not connected", err)
	}
	p.credential = &credential{Access: "access", Refresh: "refresh", Expires: time.Now().Add(time.Hour), Workspace: "acme"}
	issues := map[string]string{
		"TEAM-2479": `{"identifier":"TEAM-2479","title":"Store issues","url":"https://linear.app/acme/issue/TEAM-2479","description":"Keep them.","state":{"name":"In Progress","type":"started"},
			"project":{"id":"p1","name":"Feature directory","description":"Directory.","url":"https://linear.app/acme/project/p1","status":{"name":"Planned","type":"planned"}}}`,
		"TEAM-12": `{"identifier":"TEAM-12","title":"Twelve","url":"https://linear.app/acme/issue/TEAM-12","description":"` + strings.Repeat("x", 2000) + `","state":{"name":"Done","type":"completed"},"project":null}`,
		"OPS-3":   `{"identifier":"OPS-3","title":"Bad","url":"https://evil.example/OPS-3","state":{"name":"Done","type":"completed"}}`,
	}
	var asked []string
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Query     string
			Variables struct {
				Team    string
				Numbers []int
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.Query, "teams") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"teams":{"nodes":[{"key":"TEAM"},{"key":"OPS"}]}}}`))}, nil
		}
		var nodes []string
		for _, n := range req.Variables.Numbers {
			key := fmt.Sprintf("%s-%d", req.Variables.Team, n)
			asked = append(asked, key)
			if i, ok := issues[key]; ok {
				nodes = append(nodes, i)
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"issues":{"nodes":[` + strings.Join(nodes, ",") + `]}}}`))}, nil
	})
	linked, err := p.LinkPulls(t.Context(), pulls)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"OPS-3", "TEAM-12", "TEAM-2479", "TEAM-9"}) {
		t.Fatal("asked", asked)
	}
	if len(linked) != 5 || len(linked[0]) != 1 || len(linked[1]) != 1 || len(linked[2]) != 0 || len(linked[3]) != 0 ||
		len(linked[4]) != 1 || linked[4][0].NamedIn != "title" {
		t.Fatalf("linked %+v", linked)
	}
	first := linked[0][0]
	if first.Key != "TEAM-2479" || first.NamedIn != "branch" || first.StateType != "started" || first.Description != "Keep them." || first.Project == nil ||
		*first.Project != (Project{ID: "p1", Name: "Feature directory", Description: "Directory.", State: "Planned", StateType: "planned", URL: "https://linear.app/acme/project/p1"}) {
		t.Fatalf("TEAM-2479 = %+v", first)
	}
	if twelve := linked[1][0]; twelve.Key != "TEAM-12" || twelve.NamedIn != "text" || twelve.Project != nil || len(twelve.Description) > maxDescriptionBytes {
		t.Fatalf("TEAM-12 = %+v", twelve)
	}
	// An outage fails the whole read.
	p.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader("bad gateway"))}, nil
	})
	if linked, err := p.LinkPulls(t.Context(), pulls[2:]); err == nil || linked != nil {
		t.Fatal("outage", linked, err)
	}
	// A 401 is not connected, and the connection waits for reconnecting.
	p.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	if _, err := p.LinkPulls(t.Context(), pulls[2:]); err != ErrNotConnected || !p.reconnect {
		t.Fatal("refused", err, p.reconnect)
	}
}

func TestLinkPullsBatchesAndNeedsTheTeamKeys(t *testing.T) {
	p := New(t.Context(), "public")
	p.store = &memoryStore{}
	p.credential = &credential{Access: "access", Refresh: "refresh", Expires: time.Now().Add(time.Hour), Workspace: "acme"}
	var pulls []bundle.PullRequest
	for n := range 60 {
		pulls = append(pulls, bundle.PullRequest{HeadRef: fmt.Sprintf("sam/team-%d-x", n+1)})
	}
	teams, requests := 502, 0
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Query     string
			Variables struct{ Numbers []int }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.Query, "teams") {
			return &http.Response{StatusCode: teams, Body: io.NopCloser(strings.NewReader(`{"data":{"teams":{"nodes":[{"key":"TEAM"}]}}}`))}, nil
		}
		requests++
		var nodes []string
		for _, n := range req.Variables.Numbers {
			nodes = append(nodes, fmt.Sprintf(`{"identifier":"TEAM-%d","title":"T","url":"https://linear.app/acme/issue/TEAM-%d","state":{"name":"Todo","type":"unstarted"}}`, n, n))
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"issues":{"nodes":[` + strings.Join(nodes, ",") + `]}}}`))}, nil
	})
	// Without the team keys nothing is read: a pass that read only links
	// would leave the pull requests' other issues out until they changed.
	if linked, err := p.LinkPulls(t.Context(), pulls); err == nil || linked != nil || requests != 0 {
		t.Fatal("team keys unavailable", linked, err, requests)
	}
	teams = 200
	linked, err := p.LinkPulls(t.Context(), pulls)
	if err != nil || requests != 2 || len(linked) != 60 || linked[59][0].Key != "TEAM-60" {
		t.Fatal("batched", err, requests, len(linked))
	}
}

// countingStore counts its reads, and fails them when err is set.
type countingStore struct {
	memoryStore
	loads int
	err   error
}

func (s *countingStore) Load(ctx context.Context) (json.RawMessage, error) {
	s.loads++
	if s.err != nil {
		return nil, s.err
	}
	return s.memoryStore.Load(ctx)
}

func TestLinkPullsLeavesAStoreWithoutACredentialAlone(t *testing.T) {
	pulls := []bundle.PullRequest{{HeadRef: "sam/team-1-x"}}
	// Not connected: the store is read once, until the person connects.
	store := &countingStore{}
	p := New(t.Context(), "public")
	p.store = store
	for range 3 {
		if _, err := p.LinkPulls(t.Context(), pulls); err != ErrNotConnected {
			t.Fatal(err)
		}
	}
	if store.loads != 1 || p.Status(t.Context()).State != "disconnected" || store.loads != 1 {
		t.Fatal("read the store", store.loads)
	}
	// A store that fails, such as a locked keyring, is read again by the
	// app at once, but by the feature log only hourly.
	locked := &countingStore{err: credentialstore.ErrStore}
	p = New(t.Context(), "public")
	p.store = locked
	for range 3 {
		if _, err := p.LinkPulls(t.Context(), pulls); err != ErrNotConnected {
			t.Fatal(err)
		}
	}
	if locked.loads != 1 || p.Status(t.Context()).State != "unavailable" || locked.loads != 2 {
		t.Fatal("read the locked store", locked.loads)
	}
}

func TestCanonicalKey(t *testing.T) {
	for in, want := range map[string]string{"TEAM-12": "TEAM-12", "team-012": "TEAM-12", " Demo-0 ": "DEMO-0", "TEAM": "", "TEAM-x": "", "-12": "", "TEAM-+1": ""} {
		if got := CanonicalKey(in); got != want {
			t.Errorf("CanonicalKey(%q) = %q, want %q", in, got, want)
		}
	}
}
