package jobs

import (
	"context"
	"strings"
	"testing"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

type oneUnit reviewgroups.Unit

func (u oneUnit) ChosenOfPullRequest(context.Context, string, int) ([]reviewgroups.Unit, error) {
	return []reviewgroups.Unit{reviewgroups.Unit(u)}, nil
}

// A review of one pull request reads its units when a UnitContext is wired,
// and skips it otherwise.
func TestReviewReadsItsUnits(t *testing.T) {
	if (&Local{}).reviewUnits("a/b") != nil {
		t.Fatal("a review without a unit context reads one")
	}
	unit := oneUnit{ID: "u1", Title: "Videos", Intent: "Show description videos.", Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(7)}, {Ref: reviewgroups.PullRequestRef(8)}}}
	l := &Local{UnitContext: &assemble.UnitContext{Units: unit}}
	read := l.reviewUnits("a/b")
	if read == nil {
		t.Fatal("a review reads no units")
	}
	text := read(context.Background(), &bundle.Bundle{PullRequest: bundle.PullRequest{Number: 7}})
	if !strings.Contains(text, "Show description videos.") || !strings.Contains(text, "#8") {
		t.Fatalf("%s", text)
	}
}
