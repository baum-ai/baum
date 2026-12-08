package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

type oneUnit reviewgroups.Unit

func (u oneUnit) UnitsOfPullRequest(context.Context, string, int) ([]reviewgroups.Unit, error) {
	return []reviewgroups.Unit{reviewgroups.Unit(u)}, nil
}

// slowLinear answers only once its read is cut off.
type slowLinear struct{}

func (slowLinear) Name() string { return "linear" }
func (slowLinear) Gather(ctx context.Context, _ reviewgroups.Unit) (reviewgroups.Gathered, error) {
	<-ctx.Done()
	return reviewgroups.Gathered{}, ctx.Err()
}

// A staged review of one pull request reads its units too, with scoping its
// sessions and reading Linear bounded so a slow part still leaves the
// intent and the siblings.
func TestStagedReviewReadsItsUnitsWithinBounds(t *testing.T) {
	if (&Local{}).reviewUnits("a/b", true) != nil {
		t.Fatal("a review without a unit context reads one")
	}
	ensure, linear := stagedEnsureWait, stagedLinearWait
	stagedEnsureWait, stagedLinearWait = 50*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { stagedEnsureWait, stagedLinearWait = ensure, linear })
	release := make(chan struct{})
	defer close(release)
	unit := oneUnit{ID: "u1", Title: "Videos", Intent: "Show description videos.", Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(7)}, {Ref: reviewgroups.PullRequestRef(8)}}}
	l := &Local{UnitContext: &assemble.UnitContext{Units: unit, Linear: slowLinear{},
		Ensure: func(context.Context, string, []bundle.Session) { <-release }}}
	read := l.reviewUnits("a/b", true)
	if read == nil {
		t.Fatal("a staged review reads no units")
	}
	started := time.Now()
	text := read(context.Background(), &bundle.Bundle{PullRequest: bundle.PullRequest{Number: 7}})
	if took := time.Since(started); took > stagedEnsureWait+stagedLinearWait+500*time.Millisecond {
		t.Fatalf("took %s", took)
	}
	if !strings.Contains(text, "Show description videos.") || !strings.Contains(text, "#8") || !strings.Contains(text, "(not read)") {
		t.Fatalf("%s", text)
	}
}
