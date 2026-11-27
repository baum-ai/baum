package linear

import (
	"context"
	"slices"
	"strings"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// issueParts are the parts of an issue a review reads, as Evidence.Missing
// names them.
var issueParts = []string{"title", "description", "state", "project"}

// maxNamed bounds the keys a unit's title and intent may name, each a read.
const maxNamed = 12

// Source is the review unit source for Linear issues. It reads the issues a
// unit references through the Linear connection: the unit's Linear issue
// members and the issue keys its title and intent name.
type Source struct{ provider *Provider }

// NewSource returns the Linear issue source reading through provider.
func NewSource(provider *Provider) Source { return Source{provider} }

// Name is the source's name, recorded on the members it adds.
func (Source) Name() string { return "linear" }

// Gather reads the unit's Linear issues. Every Linear issue member gets
// evidence: its title, state, project and description, or all four listed as
// missing when Linear could not be read (not connected, authorization expired,
// not found or a failed request), so the member keeps its key only. A key the
// unit's title or intent names becomes a member only once Linear reads it, so
// text such as UTF-8 is never taken for an issue. Gather never fails a unit.
func (s Source) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	members := map[string]bool{}
	var keys []string
	for _, m := range unit.Members {
		if m.Type == reviewgroups.MemberLinearIssue && !members[strings.ToUpper(m.ID)] {
			members[strings.ToUpper(m.ID)] = true
			keys = append(keys, m.ID)
		}
	}
	named := map[string]string{}
	for _, field := range []struct{ name, text string }{{"title", unit.Title}, {"intent", unit.Intent}} {
		for _, ref := range bundle.ExtractReferences(field.text, field.name) {
			if ref.Kind != bundle.ReferenceIssueKey || members[ref.Value] || named[ref.Value] != "" || len(named) >= maxNamed {
				continue
			}
			named[ref.Value] = field.name
			keys = append(keys, ref.Value)
		}
	}
	got := reviewgroups.Gathered{}
	if len(keys) == 0 {
		return got, nil
	}
	issues := s.provider.ReadIssues(ctx, keys)
	for _, key := range keys {
		issue, ok := issues[strings.ToUpper(key)]
		field, isNamed := named[key]
		if isNamed {
			if !ok {
				continue
			}
			got.Members = append(got.Members, reviewgroups.Member{
				Ref:        reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: key},
				Method:     "unit_" + field,
				Confidence: 0.8,
				Reason:     "The unit's " + field + " names " + key + ".",
			})
		}
		evidence := reviewgroups.Evidence{Member: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: key}}
		if ok {
			evidence.Title = issue.Title
			evidence.Text = issueText(issue)
		} else {
			evidence.Missing = slices.Clone(issueParts)
		}
		got.Evidence = append(got.Evidence, evidence)
	}
	return got, nil
}

// issueText is the evidence text of an issue: its state, project and link,
// then its description.
func issueText(issue Issue) string {
	text := "State: " + issue.State + "\n"
	if issue.Project != "" {
		text += "Project: " + issue.Project + "\n"
	}
	return text + "URL: " + issue.URL + "\n\n" + issue.Description
}
