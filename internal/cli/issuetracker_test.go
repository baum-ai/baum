package cli

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/integrations"
	"github.com/baum-ai/baum/internal/integrations/linear"
)

// linearReads answers LookupIssues with issues and err.
type linearReads struct {
	issues map[string]linear.Issue
	err    error
}

func (l linearReads) LookupIssues(context.Context, []string) (map[string]linear.Issue, error) {
	return l.issues, l.err
}

// Linear is the issue scopers' tracker: its issues read as tracker issues,
// what it read before failing is kept, and Linear not connected is the
// tracker not connected.
func TestLinearTrackerReadsLinearIssuesAsTrackerIssues(t *testing.T) {
	read := map[string]linear.Issue{"WID-2": {Issue: integrations.Issue{Key: "WID-2", Title: "Index", State: "Todo", URL: "https://linear.app/w/issue/WID-2"},
		Description: "Index sessions.", Project: "Speed", ProjectID: "p1", ProjectDescription: "Make it fast.", Parent: "WID-1", Labels: []string{"Bug"}}}
	got, err := linearTracker{linearReads{issues: read}}.LookupIssues(context.Background(), []string{"WID-2"})
	want := decisionlog.TrackerIssue{Key: "WID-2", Title: "Index", Description: "Index sessions.", URL: "https://linear.app/w/issue/WID-2",
		Project: "Speed", ProjectID: "p1", ProjectDescription: "Make it fast.", Parent: "WID-1", Labels: []string{"Bug"}}
	if issue := got["WID-2"]; err != nil || len(got) != 1 || issue.Key != want.Key || issue.Title != want.Title || issue.Description != want.Description ||
		issue.URL != want.URL || issue.Project != want.Project || issue.ProjectID != want.ProjectID ||
		issue.ProjectDescription != want.ProjectDescription || issue.Parent != want.Parent || !slices.Equal(issue.Labels, want.Labels) {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = linearTracker{linearReads{issues: read, err: linear.ErrUnavailable}}.LookupIssues(context.Background(), []string{"WID-2", "WID-3"})
	if len(got) != 1 || !errors.Is(err, linear.ErrUnavailable) || errors.Is(err, decisionlog.ErrTrackerNotConnected) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := (linearTracker{linearReads{err: linear.ErrNotConnected}}).LookupIssues(context.Background(), []string{"WID-2"}); !errors.Is(err, decisionlog.ErrTrackerNotConnected) {
		t.Fatal(err)
	}
}
