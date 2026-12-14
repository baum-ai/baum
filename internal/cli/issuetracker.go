package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/integrations/linear"
)

// linearIssues reads many Linear issues by key; *linear.Provider is one.
type linearIssues interface {
	LookupIssues(ctx context.Context, keys []string) (map[string]linear.Issue, error)
}

// linearTracker is Linear as the issue tracker the issue scopers and the
// sprint scoper read (decisionlog.IssueTracker). Linear not connected is
// decisionlog.ErrTrackerNotConnected.
type linearTracker struct{ linear linearIssues }

func (t linearTracker) LookupIssues(ctx context.Context, keys []string) (map[string]decisionlog.TrackerIssue, error) {
	read, err := t.linear.LookupIssues(ctx, keys)
	if errors.Is(err, linear.ErrNotConnected) {
		err = fmt.Errorf("%w: %w", decisionlog.ErrTrackerNotConnected, err)
	}
	out := make(map[string]decisionlog.TrackerIssue, len(read))
	for key, i := range read {
		out[key] = decisionlog.TrackerIssue{Key: i.Key, Title: i.Title, Description: i.Description, URL: i.URL,
			Project: i.Project, ProjectID: i.ProjectID, ProjectDescription: i.ProjectDescription, Parent: i.Parent, Labels: i.Labels}
	}
	return out, err
}
