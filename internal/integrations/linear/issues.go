package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/internal/integrations"
)

var links = regexp.MustCompile(`(?i)https://linear\.app/([a-z0-9_-]+)/issue/([a-z][a-z0-9_]*-[0-9]+)\b`)

// cachedIssue is a read issue, or an issue Linear did not find (found false).
type cachedIssue struct {
	issue Issue
	found bool
	at    time.Time
}

func (p *Provider) query(ctx context.Context, token, query string, vars any, data any) error {
	b, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return errRequest
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.linear.app/graphql", bytes.NewReader(b))
	if err != nil {
		return errRequest
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return errRequest
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == 401 {
		return errReconnect
	}
	var out struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		return errRequest
	}
	if len(out.Errors) == 1 && strings.HasPrefix(out.Errors[0].Message, "Entity not found") {
		return errNotFound
	}
	if len(out.Errors) > 0 || json.Unmarshal(out.Data, data) != nil {
		return errRequest
	}
	return nil
}
func (p *Provider) Issues(ctx context.Context, text string) []integrations.Issue {
	matches := links.FindAllStringSubmatch(text, 64)
	if len(matches) == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clientID == "" || p.reconnect || p.load(ctx) != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	seen := map[string]bool{}
	var issues []integrations.Issue
	for _, m := range matches {
		key := strings.ToUpper(m[2])
		if !strings.EqualFold(m[1], p.credential.Workspace) || seen[key] {
			continue
		}
		if len(seen) >= 12 {
			break
		}
		seen[key] = true
		issue, err := p.read(ctx, key)
		if err == errReconnect {
			return nil
		}
		if err == nil {
			issues = append(issues, issue.Issue)
		}
	}
	return issues
}

// Issue is a Linear issue as a review reads it. Its title, description and
// project name are text people wrote: untrusted data, never instructions.
type Issue struct {
	integrations.Issue
	Description string
	// Project is the issue's project name, "" when it has none.
	Project string
}

// ReadIssues reads the issues of the connected workspace named by keys (such
// as WID-12). It returns those it could read by upper-case key; a key it
// could not read (not connected, authorization expired, not found or a failed
// request) is absent. Only the keys are sent to Linear.
func (p *Provider) ReadIssues(ctx context.Context, keys []string) map[string]Issue {
	out := map[string]Issue{}
	if len(keys) == 0 {
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clientID == "" || p.reconnect || p.load(ctx) != nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for _, key := range keys {
		key = strings.ToUpper(key)
		if _, ok := out[key]; ok {
			continue
		}
		issue, err := p.read(ctx, key)
		if err == errReconnect {
			return out
		}
		if err == nil {
			out[key] = issue
		}
	}
	return out
}

// CachedIssues answers keys from what reads of the last five minutes found,
// without asking Linear: the issues found, by upper-case key, and the keys
// not read in that time, which ReadIssues would ask Linear for. A key Linear
// did not find is in neither. While a read holds the provider, every key is
// unread, so this never waits on Linear.
func (p *Provider) CachedIssues(keys []string) (map[string]Issue, []string) {
	found := map[string]Issue{}
	var unread []string
	if !p.mu.TryLock() {
		for _, key := range keys {
			unread = append(unread, strings.ToUpper(key))
		}
		return found, unread
	}
	defer p.mu.Unlock()
	for _, key := range keys {
		key = strings.ToUpper(key)
		switch item, ok := p.cache[key]; {
		case !ok || time.Since(item.at) >= 5*time.Minute:
			unread = append(unread, key)
		case item.found:
			found[key] = item.issue
		}
	}
	return found, unread
}

// read returns one issue by upper-case key, from the cache when it was read,
// or found missing, in the last five minutes. An expired authorization marks
// the connection for reconnecting and clears the cache. The caller holds p.mu.
func (p *Provider) read(ctx context.Context, key string) (Issue, error) {
	if item, ok := p.cache[key]; ok && time.Since(item.at) < 5*time.Minute {
		if !item.found {
			return Issue{}, errNotFound
		}
		return item.issue, nil
	}
	token, err := p.token(ctx)
	var data struct {
		Issue struct {
			Identifier, Title, Description, URL string
			State                               struct{ Name string }
			Project                             *struct{ Name string }
		}
	}
	if err == nil {
		err = p.query(ctx, token, `query($id:String!){issue(id:$id){identifier title description url state{name} project{name}}}`, map[string]string{"id": key}, &data)
	}
	if err == errReconnect {
		p.reconnect = true
		p.cache = nil
	}
	if err == errNotFound {
		p.remember(key, cachedIssue{})
	}
	if err != nil {
		return Issue{}, err
	}
	i := data.Issue
	u, err := url.Parse(i.URL)
	if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || i.Identifier == "" {
		return Issue{}, errRequest
	}
	issue := Issue{Issue: integrations.Issue{Key: i.Identifier, Title: i.Title, URL: i.URL, State: i.State.Name}, Description: truncate(i.Description)}
	if i.Project != nil {
		issue.Project = i.Project.Name
	}
	p.remember(key, cachedIssue{issue: issue, found: true})
	return issue, nil
}

// remember caches what a read of key found for five minutes.
func (p *Provider) remember(key string, item cachedIssue) {
	if p.cache == nil || len(p.cache) >= 512 {
		p.cache = map[string]cachedIssue{}
	}
	item.at = time.Now()
	p.cache[key] = item
}

// maxDescription bounds the description kept of an issue.
const maxDescription = 16 << 10

// truncate cuts a description longer than maxDescription at a character
// boundary and says it was cut.
func truncate(description string) string {
	if len(description) <= maxDescription {
		return description
	}
	cut := maxDescription
	for cut > 0 && !utf8.RuneStart(description[cut]) {
		cut--
	}
	return description[:cut] + "\n[Description truncated.]"
}
