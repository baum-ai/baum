package linear

import (
	"context"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/bundle"
)

// LinkedIssue is an issue a pull request names, with its project, as the
// feature log keeps it.
type LinkedIssue struct {
	Key, Title, Description, State, StateType, URL string
	// NamedIn is where the pull request names it: "branch", "title", or
	// "text" (only its description or commits). A pull request is for the
	// issues its branch or title names; the rest it mentions.
	NamedIn string
	// Project is nil for an issue in no project.
	Project *Project
}

// Project is an issue's Linear project. State is its status, such as
// "In Progress"; StateType that status's type, such as "started".
type Project struct {
	ID, Name, Description, State, StateType, URL string
}

// maxDescriptionBytes caps an issue's stored description: the feature log
// keeps what an issue is for, not its whole text.
const maxDescriptionBytes = 600

// linkFields are what LinkPulls asks Linear for of each issue.
const linkFields = `identifier title url description state{name type} project{id name description url status{name type}}`

// linkNode is an issue as Linear answers linkFields.
type linkNode struct {
	Identifier, Title, URL, Description string
	State                               struct{ Name, Type string }
	Project                             *struct {
		ID, Name, Description, URL string
		Status                     struct{ Name, Type string }
	}
}

// LinkPulls reads the issues each pull request names, linked as Context
// links them, in the order named and at most maxContextIssues each. The
// identifiers of all the pull requests are read together, one request per
// team for up to 50 of them, so many pull requests cost few requests. An
// identifier that names no issue, or names one that has since moved to
// another identifier, finds nothing. Without the team keys nothing is read.
func (p *Provider) LinkPulls(ctx context.Context, pulls []bundle.PullRequest) ([][]LinkedIssue, error) {
	issues, err := p.linkPulls(ctx, pulls)
	if err == errReconnect {
		err = ErrNotConnected
	}
	return issues, err
}

// Workspace is the connected workspace's URL key, "" without a connection
// or with one that needs reconnecting. It makes no request to Linear. A
// store that failed to read, such as a locked keyring, is read again for it
// only hourly; the app's reads try it at once.
func (p *Provider) Workspace(ctx context.Context) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clientID == "" || p.reconnect || p.credential == nil && time.Since(p.storeFailed) < time.Hour || p.load(ctx) != nil {
		return ""
	}
	return p.credential.Workspace
}

func (p *Provider) linkPulls(ctx context.Context, pulls []bundle.PullRequest) ([][]LinkedIssue, error) {
	if p.Workspace(ctx) == "" {
		return nil, ErrNotConnected
	}
	workspace, token, ok, err := p.access(ctx)
	if !ok {
		return nil, ErrNotConnected
	}
	if err != nil {
		return nil, err
	}
	var teams *teamKeys
	wanted := make([][]string, len(pulls))
	byTeam := map[string][]int{}
	asked := map[string]bool{}
	for n, pr := range pulls {
		linked, named := names(pr, workspace)
		if len(named) > 0 && teams == nil {
			if teams, err = p.workspaceTeams(ctx, workspace, token); err != nil {
				return nil, err
			}
		}
		wanted[n] = candidates(linked, named, teams)
		for _, key := range wanted[n] {
			team, number, _ := strings.Cut(key, "-")
			if !asked[key] {
				asked[key] = true
				i, _ := strconv.Atoi(number)
				byTeam[team] = append(byTeam[team], i)
			}
		}
	}
	found := map[string]LinkedIssue{}
	for _, team := range slices.Sorted(maps.Keys(byTeam)) {
		for chunk := range slices.Chunk(byTeam[team], 50) {
			var data struct{ Issues struct{ Nodes []linkNode } }
			err := p.query(ctx, token, `query($team:String!,$numbers:[Float!]){issues(first:50,includeArchived:true,filter:{team:{key:{eq:$team}},number:{in:$numbers}}){nodes{`+linkFields+`}}}`,
				map[string]any{"team": team, "numbers": chunk}, &data)
			if err == errReconnect {
				p.refused(token)
			}
			if err != nil {
				return nil, err
			}
			for _, i := range data.Issues.Nodes {
				if issue, ok := linkedIssue(i); ok {
					found[issue.Key] = issue
				}
			}
		}
	}
	out := make([][]LinkedIssue, len(pulls))
	for n, keys := range wanted {
		for _, key := range keys {
			if i, ok := found[key]; ok && len(out[n]) < maxContextIssues {
				i.NamedIn = namedIn(pulls[n], workspace, key)
				out[n] = append(out[n], i)
			}
		}
	}
	return out, nil
}

// namedIn is where the pull request names key: its branch, else its title
// (as an identifier or a link to the workspace's issue), else "text".
func namedIn(pr bundle.PullRequest, workspace, key string) string {
	for _, k := range branchKeys.FindAllString(pr.HeadRef, 8) {
		if CanonicalKey(k) == key {
			return "branch"
		}
	}
	for _, m := range links.FindAllStringSubmatch(pr.Title, 8) {
		if strings.EqualFold(m[1], workspace) && CanonicalKey(m[2]) == key {
			return "title"
		}
	}
	for _, k := range keys.FindAllString(links.ReplaceAllString(pr.Title, ""), 8) {
		if CanonicalKey(k) == key {
			return "title"
		}
	}
	return "text"
}

// linkedIssue is the issue Linear answered, false when its or its project's
// link is not Linear's.
func linkedIssue(i linkNode) (LinkedIssue, bool) {
	if i.Identifier == "" || !linearURL(i.URL) {
		return LinkedIssue{}, false
	}
	description := strings.TrimSpace(i.Description)
	if len(description) > maxDescriptionBytes {
		description = bundle.CutText(description, maxDescriptionBytes)
	}
	issue := LinkedIssue{Key: i.Identifier, Title: i.Title, Description: description, State: i.State.Name, StateType: i.State.Type, URL: i.URL}
	if pr := i.Project; pr != nil && pr.ID != "" && linearURL(pr.URL) {
		issue.Project = &Project{ID: pr.ID, Name: pr.Name, Description: strings.TrimSpace(pr.Description), State: pr.Status.Name, StateType: pr.Status.Type, URL: pr.URL}
	}
	return issue, true
}

func linearURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "linear.app" && u.User == nil
}
