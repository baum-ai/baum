// Package integrations exposes the desktop daemon's connected services.
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/baum-ai/baum/bundle"
)

type Connection struct {
	State   string `json:"state"`
	Account string `json:"account,omitempty"`
	Message string `json:"message,omitempty"`
}

type Provider interface {
	ID() string
	Name() string
	Status(context.Context) Connection
	Connect(context.Context) (string, error)
	Disconnect(context.Context) error
}

type Issue struct {
	Key       string `json:"key"`
	Title     string `json:"title"`
	State     string `json:"state"`
	StateType string `json:"state_type,omitempty"`
	URL       string `json:"url"`
}

// IssueComment is one comment on an issue, in Markdown.
type IssueComment struct {
	Author    string
	Body      string
	CreatedAt time.Time
	URL       string
}

// IssueDetail is one issue with its description and comments, in Markdown.
// The text is untrusted.
type IssueDetail struct {
	Issue
	Author    string
	CreatedAt time.Time
	Body      string
	Labels    []string
	Comments  []IssueComment
}

// ErrIssueNotFound is an issue the provider cannot show: unknown, not
// visible, or the provider is not connected.
var ErrIssueNotFound = errors.New("issue not found")

// ErrIssueUnavailable is a read that failed, such as during an outage, so
// the issue may still exist.
var ErrIssueUnavailable = errors.New("issue unavailable")

// An IssueReader reads one issue by the key its IssueResolver lists.
type IssueReader interface {
	Issue(ctx context.Context, key string) (IssueDetail, error)
}

// An IssueResolver recognizes its own references in a pull request description.
type IssueResolver interface {
	Issues(context.Context, string) []Issue
}

// A ContextSource reads what its service holds about the work a pull request
// links to, for the pull request's review. A source that is not connected
// returns nothing and no error.
type ContextSource interface {
	Context(context.Context, bundle.PullRequest) ([]bundle.ContextItem, error)
}

// Context reads every provider that is a ContextSource, at the same time and
// each for at most contextTimeout. A failing source leaves out its items
// only.
type Context []Provider

const contextTimeout = 20 * time.Second

func (c Context) Context(ctx context.Context, pr bundle.PullRequest) ([]bundle.ContextItem, error) {
	results := make([][]bundle.ContextItem, len(c))
	errs := make([]error, len(c))
	var wg sync.WaitGroup
	for i, p := range c {
		source, ok := p.(ContextSource)
		if !ok {
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, contextTimeout)
			defer cancel()
			results[i], errs[i] = source.Context(ctx, pr)
		})
	}
	wg.Wait()
	var items []bundle.ContextItem
	for _, r := range results {
		items = append(items, r...)
	}
	return items, errors.Join(errs...)
}

type entry struct {
	ResolvesIssues bool   `json:"resolves_issues,omitempty"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	Connection
}

func Handler(providers ...Provider) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/integrations", func(w http.ResponseWriter, r *http.Request) {
		entries := make([]entry, 0, len(providers))
		for _, p := range providers {
			_, resolves := p.(IssueResolver)
			entries = append(entries, entry{ResolvesIssues: resolves, ID: p.ID(), Name: p.Name(), Connection: p.Status(r.Context())})
		}
		reply(w, entries)
	})
	for _, p := range providers {
		path := "/api/integrations/" + p.ID()
		mux.HandleFunc("POST "+path+"/connect", func(w http.ResponseWriter, r *http.Request) {
			url, err := p.Connect(r.Context())
			if err != nil {
				http.Error(w, "Could not start connection", http.StatusServiceUnavailable)
				return
			}
			reply(w, map[string]string{"url": url})
		})
		mux.HandleFunc("POST "+path+"/disconnect", func(w http.ResponseWriter, r *http.Request) {
			if err := p.Disconnect(r.Context()); err != nil {
				http.Error(w, "Could not disconnect account", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	return mux
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
