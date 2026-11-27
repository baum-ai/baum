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

// notIssues are prefixes of identifiers that are standards and versions.
var notIssues = map[string]bool{"UTF": true, "SHA": true, "ISO": true, "CVE": true, "RFC": true, "GPT": true, "HTTP": true, "TLS": true}

type issueNode struct {
	Identifier, Title, URL, Description string
	State                               struct{ Name string }
	Comments                            struct{ Nodes []comment }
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
	// Links and the branch first: they name this workspace's issues, where an
	// identifier in text may be another tracker's or no issue at all.
	var wanted []string
	for _, m := range links.FindAllStringSubmatch(joined, 64) {
		if strings.EqualFold(m[1], workspace) {
			wanted = append(wanted, strings.ToUpper(m[2]))
		}
	}
	for _, k := range branchKeys.FindAllString(pr.HeadRef, 8) {
		wanted = append(wanted, strings.ToUpper(k))
	}
	// A link names its workspace, so its identifier is not read again.
	wanted = append(wanted, keys.FindAllString(links.ReplaceAllString(joined, ""), 64)...)
	var candidates []string
	seen := map[string]bool{}
	for _, key := range wanted {
		team, _, _ := strings.Cut(key, "-")
		if seen[key] || notIssues[team] || len(seen) >= maxCandidates {
			continue
		}
		seen[key] = true
		candidates = append(candidates, key)
	}
	if len(candidates) == 0 {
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
	p.mu.Unlock()
	// One request per identifier, a few at a time: an identifier that
	// names no issue is answered with an error and only skipped.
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
				errs[n] = p.query(ctx, token, `query($id:String!){issue(id:$id){identifier title url description state{name} comments(first:20,orderBy:createdAt){nodes{body createdAt user{name}}}}}`, map[string]string{"id": key}, &data)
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
	if err != nil && !slices.ContainsFunc(issues, func(i *issueNode) bool { return i != nil }) {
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
		body := []string{strings.TrimSpace(i.Description)}
		comments := i.Comments.Nodes
		slices.SortFunc(comments, func(a, b comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
		for _, c := range comments {
			body = append(body, fmt.Sprintf("Comment by %s, %s:\n%s", cmp.Or(c.User.Name, "someone"), c.CreatedAt.Format(time.DateOnly), strings.TrimSpace(c.Body)))
		}
		items = append(items, bundle.ContextItem{Source: "linear", Kind: "issue", Key: i.Identifier, Title: i.Title, State: i.State.Name, URL: i.URL, Body: strings.TrimSpace(strings.Join(body, "\n\n"))})
	}
	if err != nil {
		err = fmt.Errorf("some linked Linear issues unavailable: %w", err)
	}
	return items[:min(len(items), maxContextIssues)], err
}
