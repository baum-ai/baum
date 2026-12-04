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
// members and the issue keys its title and intent name. It adds no members:
// which issues belong to a unit is its scoper's call.
type Source struct{ issues IssueReader }

// IssueReader reads Linear issues by key (Provider.ReadIssues); *Provider is
// one.
type IssueReader interface {
	ReadIssues(ctx context.Context, keys []string) map[string]Issue
}

// cachedReader answers from what reads found lately (Provider.CachedIssues):
// a key it neither found nor lists as unread, Linear did not find.
type cachedReader interface {
	CachedIssues(keys []string) (map[string]Issue, []string)
}

// NewSource returns the Linear issue source reading through issues.
func NewSource(issues IssueReader) Source { return Source{issues} }

// Name is the source's name.
func (Source) Name() string { return "linear" }

// Gather reads the unit's Linear issues. Every Linear issue member gets
// evidence: its title, state, project and description, or all four listed as
// missing when Linear could not be read (not connected, authorization expired,
// not found or a failed request), so the member keeps its key only, except a
// member its sessions named (reviewgroups.MethodSessionNamed) that Linear
// answered it does not know, which is text such as UTF-8 and left out. A key the
// unit's title or intent names gets evidence only when Linear reads it, so
// text such as UTF-8 is never taken for an issue. Evidence of an issue read
// is keyed by its current identifier, once, so an old key Linear resolves to
// a moved issue does not repeat it. Gather never fails a unit.
func (s Source) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	members := map[string]bool{}
	named := map[string]bool{}
	var keys []string
	for _, m := range unit.Members {
		if m.Type == reviewgroups.MemberLinearIssue && !members[strings.ToUpper(m.ID)] {
			members[strings.ToUpper(m.ID)] = true
			named[strings.ToUpper(m.ID)] = m.Method == reviewgroups.MethodSessionNamed
			keys = append(keys, m.ID)
		}
	}
	extra := 0
	for _, text := range []string{unit.Title, unit.Intent} {
		for _, ref := range bundle.ExtractReferences(text, "") {
			if _, ok := members[ref.Value]; ref.Kind != bundle.ReferenceIssueKey || ok || extra >= maxNamed {
				continue
			}
			members[ref.Value] = false
			extra++
			keys = append(keys, ref.Value)
		}
	}
	got := reviewgroups.Gathered{}
	if len(keys) == 0 {
		return got, nil
	}
	issues := s.issues.ReadIssues(ctx, keys)
	unknown := map[string]bool{}
	if cached, ok := s.issues.(cachedReader); ok {
		var missed []string
		for _, key := range keys {
			if _, ok := issues[strings.ToUpper(key)]; !ok && named[strings.ToUpper(key)] {
				missed = append(missed, key)
			}
		}
		if len(missed) > 0 {
			found, unread := cached.CachedIssues(missed)
			for _, key := range missed {
				key = strings.ToUpper(key)
				_, ok := found[key]
				unknown[key] = !ok && !slices.Contains(unread, key)
			}
		}
	}
	seen := map[string]bool{}
	for _, key := range keys {
		issue, ok := issues[strings.ToUpper(key)]
		switch {
		case ok && !seen[issue.Key]:
			seen[issue.Key] = true
			got.Evidence = append(got.Evidence, reviewgroups.Evidence{Member: ref(issue.Key), Title: issue.Title,
				Text: reviewgroups.Clip(issueText(issue), reviewgroups.MaxEvidenceText)})
		case !ok && members[strings.ToUpper(key)] && !unknown[strings.ToUpper(key)]:
			got.Evidence = append(got.Evidence, reviewgroups.Evidence{Member: ref(key), Missing: slices.Clone(issueParts)})
		}
	}
	return got, nil
}

func ref(key string) reviewgroups.Ref {
	return reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: key}
}

// issueText is the evidence text of an issue: its state, project and link,
// then its description, quoted.
func issueText(issue Issue) string {
	text := "State: " + issue.State + "\n"
	if issue.Project != "" {
		text += "Project: " + issue.Project + "\n"
	}
	text += "URL: " + issue.URL
	if issue.Description != "" {
		text += "\n\n" + reviewgroups.Quote(issue.Description)
	}
	return text
}
