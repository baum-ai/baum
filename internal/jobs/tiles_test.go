package jobs

import (
	"context"
	"strings"
	"testing"

	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/internal/generate"
)

// A single pull request's review resolves v2 prompts for the repository,
// and a custom one marks the version's prompt source; a group review does
// not use them.
func TestTileReviewUsesTheRepositorysPrompts(t *testing.T) {
	registry, clone := registeredClone(t)
	setOverride(t, registry, clone.Repository, prompt.IDReviewMap, "MAP FOR ACME")
	o := generate.Options{Tiles: &generate.Tiles{}, V2: &generate.V2{}}
	if err := (&Local{Registry: registry}).applyPrompts(context.Background(), clone.Repository, &o); err != nil {
		t.Fatal(err)
	}
	p, err := o.V2.Prompts.ReviewV2Instructions(context.Background(), "claude")
	if err != nil || !strings.Contains(p.Map, "MAP FOR ACME") || o.PromptSource != "repository" {
		t.Errorf("%v %q", err, o.PromptSource)
	}
	group := generate.Options{Group: &generate.Group{}}
	// A group's review composes the same level prompts, with the unit text.
	if err := (&Local{Registry: registry}).applyPrompts(context.Background(), clone.Repository, &group); err != nil || group.PromptSource != "repository" {
		t.Errorf("group review: %v %q", err, group.PromptSource)
	}
}
