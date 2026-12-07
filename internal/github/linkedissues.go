package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const pullRequestIssuesQuery = `query PullRequestIssues($owner: String!, $name: String!, $number: Int!) {
 repository(owner: $owner, name: $name) {
  pullRequest(number: $number) {
   body
   closingIssuesReferences(first: 25) { nodes { ` + linkedIssueSelection + ` } }
  }
 }
}`

const linkedIssueSelection = `number title state stateReason url repository { nameWithOwner }`

// IssueRef names an issue by repository and number.
type IssueRef struct {
	Owner, Name string
	Number      int
}

// IssueSummary is an issue as a list shows it. Title is untrusted; State and
// StateReason are GitHub's upper-case enums.
type IssueSummary struct {
	Repository  string
	Number      int
	Title       string
	State       string
	StateReason string
	URL         string
}

// PullRequestIssues is a pull request's description and the issues GitHub
// links to it (closing keywords and the sidebar's development links).
type PullRequestIssues struct {
	Body    string
	Closing []IssueSummary
}

type issueSummaryNode struct {
	Number                         int
	Title, State, StateReason, URL string
	Repository                     *struct{ NameWithOwner string }
}

func (n issueSummaryNode) summary() (IssueSummary, bool) {
	if n.Number < 1 || n.Repository == nil || n.Repository.NameWithOwner == "" {
		return IssueSummary{}, false
	}
	return IssueSummary{Repository: n.Repository.NameWithOwner, Number: n.Number, Title: n.Title, State: n.State, StateReason: n.StateReason, URL: n.URL}, true
}

// ReadPullRequestIssues reads the pull request's body and its closing issue
// references in one request.
func (c *Client) ReadPullRequestIssues(ctx context.Context, repository Repository, number int) (PullRequestIssues, error) {
	reply, err := c.post(ctx, repository, pullRequestIssuesQuery, map[string]any{"owner": repository.Owner, "name": repository.Name, "number": number})
	if err != nil {
		return PullRequestIssues{}, err
	}
	if len(reply.Errors) > 0 {
		if reply.Errors[0].Type == "NOT_FOUND" {
			return PullRequestIssues{}, fmt.Errorf("%w: pull request %s#%d", ErrNotFound, repository, number)
		}
		return PullRequestIssues{}, fmt.Errorf("reading the linked issues: GitHub refused the request (%s)", errorType(reply.Errors[0].Type))
	}
	var data struct {
		Repository *struct {
			PullRequest *struct {
				Body                    string
				ClosingIssuesReferences struct{ Nodes []issueSummaryNode }
			}
		}
	}
	if json.Unmarshal(reply.Data, &data) != nil {
		return PullRequestIssues{}, errors.New("GitHub's answer could not be read")
	}
	if data.Repository == nil || data.Repository.PullRequest == nil {
		return PullRequestIssues{}, fmt.Errorf("%w: pull request %s#%d", ErrNotFound, repository, number)
	}
	pr := data.Repository.PullRequest
	out := PullRequestIssues{Body: pr.Body}
	for _, n := range pr.ClosingIssuesReferences.Nodes {
		if s, ok := n.summary(); ok {
			out.Closing = append(out.Closing, s)
		}
	}
	return out, nil
}

// ReadIssueSummaries reads the issues in refs with one aliased request, sent
// through repository's host. A reference that is a pull request, does not
// exist or is not visible is left out without failing the rest. Results keep
// the order of refs.
func (c *Client) ReadIssueSummaries(ctx context.Context, repository Repository, refs []IssueRef) ([]IssueSummary, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	var decls, fields []string
	variables := map[string]any{}
	for i, ref := range refs {
		n := strconv.Itoa(i)
		decls = append(decls, "$o"+n+": String!, $n"+n+": String!, $i"+n+": Int!")
		fields = append(fields, "i"+n+": repository(owner: $o"+n+", name: $n"+n+") { issue(number: $i"+n+") { "+linkedIssueSelection+" } }")
		variables["o"+n], variables["n"+n], variables["i"+n] = ref.Owner, ref.Name, ref.Number
	}
	query := "query MentionedIssues(" + strings.Join(decls, ", ") + ") {\n " + strings.Join(fields, "\n ") + "\n}"
	reply, err := c.post(ctx, repository, query, variables)
	if err != nil {
		return nil, err
	}
	// Errors are per alias (NOT_FOUND for a pull request or a missing
	// repository), and their aliases come back null. Only an answer with no
	// data at all is a failure.
	var data map[string]*struct{ Issue *issueSummaryNode }
	if json.Unmarshal(reply.Data, &data) != nil || len(data) == 0 {
		if len(reply.Errors) > 0 && reply.Errors[0].Type != "NOT_FOUND" {
			return nil, fmt.Errorf("reading the mentioned issues: GitHub refused the request (%s)", errorType(reply.Errors[0].Type))
		}
		if len(reply.Errors) == 0 && len(reply.Data) > 0 && string(reply.Data) != "null" {
			return nil, errors.New("GitHub's answer could not be read")
		}
	}
	var out []IssueSummary
	for i := range refs {
		if alias := data["i"+strconv.Itoa(i)]; alias != nil && alias.Issue != nil {
			if s, ok := alias.Issue.summary(); ok {
				out = append(out, s)
			}
		}
	}
	return out, nil
}
