package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

func TestUnitsCLIListsARepositorysUnits(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path, err := appdb.Path()
	if err != nil {
		t.Fatal(err)
	}
	store, err := reviewgroups.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReplaceUnits(context.Background(), "o/r", "session", []reviewgroups.Unit{{Title: "Cache", Kind: reviewgroups.KindFeature,
		Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(7), Method: "pr_created", Confidence: 1, Reason: "Opened by session a."}}}}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	var out, errOut bytes.Buffer
	if err := Run([]string{"internal", "units", "O/R", "--scoper", "session"}, nil, &out, &errOut); err != nil {
		t.Fatal(err, errOut.String())
	}
	var units []reviewgroups.Unit
	if err := json.Unmarshal(out.Bytes(), &units); err != nil || len(units) != 1 || units[0].Title != "Cache" || units[0].Members[0].Reason == "" {
		t.Fatalf("%s %v", out.String(), err)
	}
}

func TestUnitsCLIRunsALinearScoperOnlyThroughLinear(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out, errOut bytes.Buffer
	if err := Run([]string{"internal", "units", "o/r", "--run", "sprint"}, nil, &out, &errOut); err == nil {
		t.Fatal("an unknown scoper ran")
	}
	// Without a Linear connection nothing is saved.
	original := linearLookup
	t.Cleanup(func() { linearLookup = original })
	linearLookup = func(context.Context) linearConnection { return disconnected{} }
	if err := Run([]string{"internal", "units", "o/r", "--run", "linear_issue"}, nil, &out, &errOut); !errors.Is(err, linear.ErrNotConnected) {
		t.Fatal(err)
	}
}

// --run saves the scoper's units as picking it would: the other pickable
// scopers' units are removed, a stack's stay.
func TestUnitsCLIRunRemovesTheOtherScopersUnits(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path, err := appdb.Path()
	if err != nil {
		t.Fatal(err)
	}
	store, err := reviewgroups.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()
	for i, scoper := range []string{"session", "linear_issue", reviewgroups.ScoperStack} {
		if _, err := store.ReplaceUnits(ctx, "o/r", scoper, []reviewgroups.Unit{{Title: scoper, Kind: reviewgroups.KindFeature,
			Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(i + 1), Method: "pr_created", Confidence: 1, Reason: "Test."}}}}); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	if err := Run([]string{"internal", "units", "o/r", "--run", "feature"}, nil, &out, &errOut); err != nil {
		t.Fatal(err, errOut.String())
	}
	for scoper, want := range map[string]int{"": 0, reviewgroups.ScoperStack: 1} {
		if units, err := store.Units(ctx, "o/r", scoper); err != nil || len(units) != want {
			t.Fatalf("%q units %+v %v", scoper, units, err)
		}
	}
}

type disconnected struct{}

func (disconnected) LookupIssues(context.Context, []string) (map[string]linear.Issue, error) {
	return nil, linear.ErrNotConnected
}

func (disconnected) Cycles(context.Context, string, time.Time, time.Time) ([]linear.Cycle, error) {
	return nil, linear.ErrNotConnected
}
