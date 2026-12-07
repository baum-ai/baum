package linear

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/bundle"
)

var (
	// keys are issue identifiers as people write them in text; a branch
	// Linear names carries one in lower case.
	keys       = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,9}-[0-9]+\b`)
	branchKeys = regexp.MustCompile(`(?i)\b[a-z][a-z0-9]{1,9}-[0-9]+\b`)
)

// Up to maxCandidates identifiers are looked up, as one that names no issue
// finds nothing; the first maxContextIssues found are kept.
const (
	maxContextIssues = 12
	maxCandidates    = 30
)

type issueNode struct {
	Identifier, Title, URL, Description string
	State                               struct{ Name string }
	Comments                            struct{ Nodes []comment }
}

// teamKeys are a workspace's team keys, read at most hourly.
type teamKeys struct {
	workspace string
	keys      map[string]bool
	at        time.Time
}

type comment struct {
	Body      string
	CreatedAt time.Time
	User      struct{ Name string }
}

// Context reads the issues of the connected workspace that the pull request
// names, by link or identifier in its title, description, commits or branch,
// with their descriptions and comments. Identifiers of other trackers find
// nothing.
func (p *Provider) Context(ctx context.Context, pr bundle.PullRequest) ([]bundle.ContextItem, error) {
	text := []string{pr.Title, pr.Body}
	for _, c := range pr.Commits {
		text = append(text, c.Subject)
	}
	joined := strings.Join(text, "\n")
	// The lock covers the credential only, so a slow query never holds up
	// the page's lookups or another review.
	p.mu.Lock()
	if p.clientID == "" || p.reconnect || p.load(ctx) != nil {
		p.mu.Unlock()
		return nil, nil
	}
	workspace := p.credential.Workspace
	p.mu.Unlock()
	// Links name this workspace's issues. The branch and text only name
	// candidates, kept when their team is one of the workspace's, so a Jira
	// key or a version string is never looked up.
	var linked, named []string
	for _, m := range links.FindAllStringSubmatch(joined, 64) {
		if strings.EqualFold(m[1], workspace) {
			linked = append(linked, strings.ToUpper(m[2]))
		}
	}
	for _, k := range branchKeys.FindAllString(pr.HeadRef, 8) {
		named = append(named, strings.ToUpper(k))
	}
	// A link names its workspace, so its identifier is not read again.
	named = append(named, keys.FindAllString(links.ReplaceAllString(joined, ""), 64)...)
	if len(linked)+len(named) == 0 {
		return nil, nil
	}
	// The person may have disconnected or switched workspaces meanwhile.
	p.mu.Lock()
	if p.reconnect || p.load(ctx) != nil || p.credential.Workspace != workspace {
		p.mu.Unlock()
		return nil, nil
	}
	token, err := p.token(ctx)
	if err == errReconnect {
		p.reconnect = true
		p.cache = nil
	}
	teams := p.teams
	p.mu.Unlock()
	// Without the team keys, which only filter identifiers in text, links
	// are still read, and the last keys read for the workspace still serve.
	var teamsErr error
	if err == nil && len(named) > 0 && (teams == nil || teams.workspace != workspace || time.Since(teams.at) > time.Hour) {
		var data struct {
			Teams struct{ Nodes []struct{ Key string } }
		}
		if teamsErr = p.query(ctx, token, `query{teams(first:250){nodes{key}}}`, nil, &data); teamsErr == nil {
			teams = &teamKeys{workspace: workspace, at: time.Now(), keys: map[string]bool{}}
			for _, t := range data.Teams.Nodes {
				teams.keys[strings.ToUpper(t.Key)] = true
			}
			p.mu.Lock()
			p.teams = teams
			p.mu.Unlock()
		} else if teamsErr == errReconnect {
			err = teamsErr
		}
	}
	if teams != nil && teams.workspace != workspace {
		teams = nil
	}
	var candidates []string
	seen := map[string]bool{}
	for n, key := range append(linked, named...) {
		team, _, _ := strings.Cut(key, "-")
		if seen[key] || len(seen) >= maxCandidates || n >= len(linked) && (teams == nil || !teams.keys[team]) {
			continue
		}
		seen[key] = true
		candidates = append(candidates, key)
	}
	// One request per identifier, a few at a time: issue(id:) is non-null,
	// so in one shared request a single identifier that names no issue
	// would void every answer. Here it is answered with an error and only
	// skipped.
	issues := make([]*issueNode, len(candidates))
	if err == nil {
		errs := make([]error, len(candidates))
		var wg sync.WaitGroup
		slots := make(chan struct{}, 6)
		for n, key := range candidates {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				var data struct{ Issue *issueNode }
				errs[n] = p.query(ctx, token, `query($id:String!){issue(id:$id){identifier title url description state{name} comments(first:50,orderBy:createdAt){nodes{body createdAt user{name}}}}}`, map[string]string{"id": key}, &data)
				issues[n] = data.Issue
			})
		}
		wg.Wait()
		for _, e := range errs {
			if e != nil && e != errAnswered && (err == nil || e == errReconnect) {
				err = e
			}
		}
	}
	// A refused token marks only the connection it came from: the person
	// may have connected again meanwhile.
	if err == errReconnect && token != "" {
		p.mu.Lock()
		if current := cmp.Or(p.rotated, p.credential); current != nil && current.Access == token {
			p.reconnect = true
			p.cache = nil
		}
		p.mu.Unlock()
	}
	if err != nil {
		return nil, fmt.Errorf("linked Linear issues unavailable: %w", err)
	}
	// In the order the pull request names them, so the first named keeps
	// its text when the caps cut. An old identifier of a moved issue finds
	// it under its new one.
	var items []bundle.ContextItem
	found := map[string]bool{}
	for _, i := range issues {
		if i == nil || found[i.Identifier] {
			continue
		}
		found[i.Identifier] = true
		u, err := url.Parse(i.URL)
		if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || i.Identifier == "" {
			continue
		}
		items = append(items, bundle.ContextItem{Source: "linear", Kind: "issue", Key: i.Identifier, Title: i.Title, State: i.State.Name, URL: i.URL, Body: issueBody(i)})
	}
	items = items[:min(len(items), maxContextIssues)]
	// Identifiers in text went unread without the team keys.
	if teamsErr != nil && teams == nil {
		return items, fmt.Errorf("Linear issues named in text unavailable: %w", teamsErr)
	}
	return items, nil
}

// issueBody is the description, then the newest comments that fit in
// bundle.MaxContextBodyBytes, oldest first: a long discussion loses its
// earliest comments, never the latest decisions.
func issueBody(i *issueNode) string {
	description := strings.TrimSpace(i.Description)
	if len(description) > bundle.MaxContextBodyBytes/2 {
		description = bundle.CutText(description, bundle.MaxContextBodyBytes/2)
	}
	// Room for the omission note, so the bundle's own cap never cuts the
	// newest comment off the end.
	budget := bundle.MaxContextBodyBytes - len(description) - 64
	comments := slices.Clone(i.Comments.Nodes)
	slices.SortFunc(comments, func(a, b comment) int { return b.CreatedAt.Compare(a.CreatedAt) })
	var kept []string
	for _, c := range comments {
		entry := fmt.Sprintf("Comment by %s, %s:\n%s", cmp.Or(c.User.Name, "someone"), c.CreatedAt.Format(time.DateOnly), strings.TrimSpace(c.Body))
		if len(entry)+2 > budget {
			if len(kept) > 0 || budget < 512 {
				break
			}
			entry = bundle.CutText(entry, budget-2)
		}
		budget -= len(entry) + 2
		kept = append(kept, entry)
	}
	slices.Reverse(kept)
	parts := []string{description}
	if omitted := len(comments) - len(kept); omitted > 0 {
		parts = append(parts, fmt.Sprintf("[%d earlier comment(s) omitted]", omitted))
	}
	return strings.TrimSpace(strings.Join(append(parts, kept...), "\n\n"))
}
