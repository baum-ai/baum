package linear

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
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

// teamKeys are a workspace's team keys, read at most hourly.
type teamKeys struct {
	workspace string
	keys      map[string]bool
	at        time.Time
}

// Context reads the issues of the connected workspace that the pull request
// names, by link or identifier in its title, description, commits or branch,
// with their descriptions and comments. Identifiers of other trackers find
// nothing.
func (p *Provider) Context(ctx context.Context, pr bundle.PullRequest) ([]bundle.ContextItem, error) {
	workspace, token, ok, err := p.access(ctx)
	if !ok {
		return nil, nil
	}
	linked, named := names(pr, workspace)
	if len(linked)+len(named) == 0 {
		return nil, nil
	}
	// Without the team keys, which only filter identifiers in text, links
	// are still read, and the last keys read for the workspace still serve.
	var teams *teamKeys
	var teamsErr error
	if err == nil && len(named) > 0 {
		if teams, teamsErr = p.workspaceTeams(ctx, workspace, token); teamsErr == errReconnect {
			err = teamsErr
		}
	}
	candidates := candidates(linked, named, teams)
	// One request per identifier, a few at a time: issue(id:) is non-null,
	// so in one shared request a single identifier that names no issue
	// would void every answer. Here it is answered with an error and only
	// skipped.
	issues := make([]*detailNode, len(candidates))
	if err == nil {
		errs := make([]error, len(candidates))
		var wg sync.WaitGroup
		slots := make(chan struct{}, 6)
		for n, key := range candidates {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				issues[n], errs[n] = p.fetchIssue(ctx, token, key)
			})
		}
		wg.Wait()
		for _, e := range errs {
			if e != nil && e != errNotFound && (err == nil || e == errReconnect) {
				err = e
			}
		}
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
		items = append(items, bundle.ContextItem{Source: "linear", Kind: "issue", Key: i.Identifier, Title: i.Title, State: i.State.Name, URL: i.URL, Body: issueBody(i)})
	}
	items = items[:min(len(items), maxContextIssues)]
	// Identifiers in text went unread without the team keys.
	if teamsErr != nil && teams == nil {
		return items, fmt.Errorf("Linear issues named in text unavailable: %w", teamsErr)
	}
	return items, nil
}

// names are the identifiers the pull request names: linked, by links to the
// workspace's issues in its title, description or commits, and named, in its
// branch (in any case) and as written in that text.
func names(pr bundle.PullRequest, workspace string) (linked, named []string) {
	text := []string{pr.Title, pr.Body}
	for _, c := range pr.Commits {
		text = append(text, c.Subject)
	}
	joined := strings.Join(text, "\n")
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
	return linked, named
}

// workspaceTeams are the workspace's team keys, read at most hourly. When a
// read fails, the last keys read for the workspace, or nil, come with the
// error.
func (p *Provider) workspaceTeams(ctx context.Context, workspace, token string) (*teamKeys, error) {
	p.mu.Lock()
	teams := p.teams
	p.mu.Unlock()
	if teams != nil && teams.workspace != workspace {
		teams = nil
	}
	if teams != nil && time.Since(teams.at) <= time.Hour {
		return teams, nil
	}
	var data struct {
		Teams struct{ Nodes []struct{ Key string } }
	}
	if err := p.query(ctx, token, `query{teams(first:250){nodes{key}}}`, nil, &data); err != nil {
		if err == errReconnect {
			p.refused(token)
		}
		return teams, err
	}
	teams = &teamKeys{workspace: workspace, at: time.Now(), keys: map[string]bool{}}
	for _, t := range data.Teams.Nodes {
		teams.keys[strings.ToUpper(t.Key)] = true
	}
	p.mu.Lock()
	p.teams = teams
	p.mu.Unlock()
	return teams, nil
}

// CanonicalKey is an issue identifier as Linear writes it, in upper case
// and without leading zeros (team-012 is TEAM-12); "" when it is none.
func CanonicalKey(key string) string {
	team, digits, ok := strings.Cut(strings.ToUpper(strings.TrimSpace(key)), "-")
	number, err := strconv.Atoi(digits)
	if !ok || team == "" || err != nil || number < 0 || strings.ContainsAny(digits, "+-") {
		return ""
	}
	return team + "-" + strconv.Itoa(number)
}

// candidates are the identifiers to look up, at most maxCandidates, each
// once: every linked one, and a named one only when its team is one of
// teams, so a Jira key or a version string is never looked up. Each is
// written as Linear writes it, without leading zeros.
func candidates(linked, named []string, teams *teamKeys) []string {
	var out []string
	seen := map[string]bool{}
	for n, key := range append(linked, named...) {
		key = CanonicalKey(key)
		team, _, _ := strings.Cut(key, "-")
		if key == "" || seen[key] || len(seen) >= maxCandidates || n >= len(linked) && (teams == nil || !teams.keys[team]) {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// issueBody is the description, then the newest comments that fit in
// bundle.MaxContextBodyBytes, oldest first: a long discussion loses its
// earliest comments, never the latest decisions.
func issueBody(i *detailNode) string {
	description := strings.TrimSpace(i.Description)
	if len(description) > bundle.MaxContextBodyBytes/2 {
		description = bundle.CutText(description, bundle.MaxContextBodyBytes/2)
	}
	// Room for the omission note, so the bundle's own cap never cuts the
	// newest comment off the end.
	budget := bundle.MaxContextBodyBytes - len(description) - 64
	comments := slices.Clone(i.Comments.Nodes)
	slices.SortFunc(comments, func(a, b commentNode) int { return b.CreatedAt.Compare(a.CreatedAt) })
	var kept []string
	for _, c := range comments {
		author := "someone"
		if c.User != nil && c.User.Name != "" {
			author = c.User.Name
		}
		entry := fmt.Sprintf("Comment by %s, %s:\n%s", author, c.CreatedAt.Format(time.DateOnly), strings.TrimSpace(c.Body))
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
