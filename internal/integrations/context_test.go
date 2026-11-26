package integrations

import (
	"context"
	"errors"
	"testing"

	"github.com/baum-ai/baum/bundle"
)

type contextProvider struct {
	Provider
	items []bundle.ContextItem
	err   error
}

func (p contextProvider) Context(context.Context, bundle.PullRequest) ([]bundle.ContextItem, error) {
	return p.items, p.err
}

func TestContextKeepsWorkingSources(t *testing.T) {
	failed := errors.New("tracker down")
	items, err := Context{
		contextProvider{items: []bundle.ContextItem{{Key: "A-1"}}},
		contextProvider{err: failed},
		struct{ Provider }{},
		contextProvider{items: []bundle.ContextItem{{Key: "B-2"}}},
	}.Context(t.Context(), bundle.PullRequest{})
	if !errors.Is(err, failed) || len(items) != 2 || items[0].Key != "A-1" || items[1].Key != "B-2" {
		t.Fatal(items, err)
	}
}
