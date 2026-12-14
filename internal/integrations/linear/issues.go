package linear

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/internal/credentialstore"
	"github.com/baum-ai/baum/internal/integrations"
)

// keyPattern is a Linear issue identifier, as in DEMO-12.
var keyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)

var links = regexp.MustCompile(`(?i)https://linear\.app/([a-z0-9_-]+)/issue/([a-z][a-z0-9_]*-[0-9]+)\b`)

// cachedIssue is a read issue, or an issue Linear did not find (found false).
type cachedIssue struct {
	issue Issue
	found bool
	at    time.Time
}

// query posts a GraphQL query. An identifier that names no issue is
// errNotFound; an outage, a rate limit or any other error is errRequest.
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
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out) != nil {
		return errRequest
	}
	if resp.StatusCode < 500 && len(out.Errors) == 1 && strings.HasPrefix(out.Errors[0].Message, "Entity not found") {
		return errNotFound
	}
	if resp.StatusCode != 200 || len(out.Errors) > 0 || json.Unmarshal(out.Data, data) != nil {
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
	// Project is the issue's project name, "" when it has none;
	// ProjectID and ProjectDescription are its ID and short description.
	Project, ProjectID, ProjectDescription string
	// Parent is the key of the issue this one is a sub-issue of, "" for
	// none.
	Parent string
	// Labels are the names of the issue's labels, the first 10.
	Labels []string
}

// issueFields are the fields of an issue a read asks Linear for.
const issueFields = `identifier title description url state{name type} project{id name description} parent{identifier} labels(first:10){nodes{name}}`

// ReadIssues reads the issues of the connected workspace named by keys (such
// as WID-12). It returns those it could read by upper-case key; a key it
// could not read (not connected, authorization expired, not found or a failed
// request) is absent. Only the keys are sent to Linear.
func (p *Provider) ReadIssues(ctx context.Context, keys []string) map[string]Issue {
	out, _ := p.ReadIssuesFailed(ctx, keys)
	return out
}

// ReadIssuesFailed is ReadIssues that also returns the keys whose request to
// Linear failed, which a later read may answer. A key Linear does not know,
// and every key while Linear is not connected or needs reconnecting, is
// neither read nor failed.
func (p *Provider) ReadIssuesFailed(ctx context.Context, keys []string) (map[string]Issue, []string) {
	out := map[string]Issue{}
	var failed []string
	if len(keys) == 0 {
		return out, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clientID == "" || p.reconnect || p.load(ctx) != nil {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for _, key := range keys {
		key = strings.ToUpper(key)
		if _, ok := out[key]; ok || slices.Contains(failed, key) {
			continue
		}
		issue, err := p.read(ctx, key)
		switch {
		case err == errReconnect:
			return out, nil
		case err == nil:
			out[key] = issue
		case err != errNotFound:
			failed = append(failed, key)
		}
	}
	return out, failed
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
	var data struct{ Issue linearIssue }
	if err == nil {
		err = p.query(ctx, token, `query($id:String!){issue(id:$id){`+issueFields+`}}`, map[string]string{"id": key}, &data)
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
	issue, ok := data.Issue.issue()
	if !ok {
		return Issue{}, errRequest
	}
	p.remember(key, cachedIssue{issue: issue, found: true})
	return issue, nil
}

// linearIssue is an issue as Linear answers issueFields.
type linearIssue struct {
	Identifier, Title, Description, URL string
	State                               struct{ Name, Type string }
	Project                             *struct{ ID, Name, Description string }
	Parent                              *struct{ Identifier string }
	Labels                              struct{ Nodes []struct{ Name string } }
}

// issue is the Issue Linear answered, false when its link is not Linear's.
func (i linearIssue) issue() (Issue, bool) {
	u, err := url.Parse(i.URL)
	if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || i.Identifier == "" {
		return Issue{}, false
	}
	issue := Issue{Issue: integrations.Issue{Key: i.Identifier, Title: i.Title, URL: i.URL, State: i.State.Name, StateType: i.State.Type}, Description: truncate(i.Description)}
	if i.Project != nil {
		issue.Project, issue.ProjectID, issue.ProjectDescription = i.Project.Name, i.Project.ID, truncate(i.Project.Description)
	}
	if i.Parent != nil {
		issue.Parent = strings.ToUpper(i.Parent.Identifier)
	}
	for _, l := range i.Labels.Nodes {
		issue.Labels = append(issue.Labels, l.Name)
	}
	return issue, true
}

// ErrUnavailable is a lookup that could not ask Linear: it is not connected,
// its authorization expired or a request failed.
var ErrUnavailable = errors.New("Linear could not be read")

// ErrNotConnected is a lookup that could not ask Linear because it is not
// connected or needs reconnecting, not because a request failed. It is an
// ErrUnavailable.
var ErrNotConnected = fmt.Errorf("%w: Linear is not connected", ErrUnavailable)

// lookupBatch bounds the keys one LookupIssues request asks for, so a reply
// stays within the read limit and Linear's query complexity.
const lookupBatch = 25

// lookupTimeout bounds one LookupIssues call, all its requests together.
const lookupTimeout = 45 * time.Second

// LookupIssues reads many issues by key (such as WID-12) for a scoper, in few
// requests: keys read in the last five minutes come from the cache, the rest
// are asked for together, lookupBatch a request, by team key and number. It
// returns those Linear has by upper-case key. A key it does not answer (no
// such team or issue, an archived issue or the old key of a moved one) is
// absent, and remembered as not found for five minutes, as a single read's
// is. The provider is held only between requests, so a status or a single
// read never waits on a whole lookup. ErrNotConnected, or ErrUnavailable when
// a request failed, with what was read before, when Linear could not be
// asked.
func (p *Provider) LookupIssues(ctx context.Context, keys []string) (map[string]Issue, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	out := map[string]Issue{}
	p.mu.Lock()
	if err := p.ready(ctx); err != nil {
		p.mu.Unlock()
		return out, err
	}
	var unread []string
	seen := map[string]bool{}
	for _, key := range keys {
		key = strings.ToUpper(key)
		team, number, ok := splitKey(key)
		if seen[key] || !ok || team == "" || number <= 0 {
			continue
		}
		seen[key] = true
		if item, ok := p.cache[key]; ok && time.Since(item.at) < 5*time.Minute {
			if item.found {
				out[key] = item.issue
			}
			continue
		}
		unread = append(unread, key)
	}
	p.mu.Unlock()
	for start := 0; start < len(unread); start += lookupBatch {
		if err := p.lookup(ctx, unread[start:min(start+lookupBatch, len(unread))], out); err != nil {
			return out, readFailure(err)
		}
	}
	return out, nil
}

// lookup asks Linear for keys in one request and adds the issues it answers
// to out: a filter per team, each team and number condition under "and" (in
// an "or" Linear ignores the conditions of one object). It holds p.mu for the
// token and the cache, not the request.
func (p *Provider) lookup(ctx context.Context, keys []string, out map[string]Issue) error {
	numbers := map[string][]int{}
	var teams []string
	for _, key := range keys {
		team, number, _ := splitKey(key)
		if numbers[team] == nil {
			teams = append(teams, team)
		}
		numbers[team] = append(numbers[team], number)
	}
	filters := make([]map[string]any, 0, len(teams))
	for _, team := range teams {
		filters = append(filters, map[string]any{"and": []map[string]any{{"team": map[string]any{"key": map[string]string{"eq": team}}}, {"number": map[string]any{"in": numbers[team]}}}})
	}
	filter := filters[0]
	if len(filters) > 1 {
		filter = map[string]any{"or": filters}
	}
	access, err := p.accessToken(ctx)
	if err != nil {
		return err
	}
	var data struct {
		Issues struct{ Nodes []linearIssue }
	}
	err = p.query(ctx, access, `query($filter:IssueFilter!,$first:Int!){issues(filter:$filter,first:$first){nodes{`+issueFields+`}}}`,
		map[string]any{"filter": filter, "first": len(keys)}, &data)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == errReconnect {
		p.reconnect = true
		p.cache = nil
	}
	if err != nil {
		return err
	}
	for _, node := range data.Issues.Nodes {
		if issue, ok := node.issue(); ok {
			key := strings.ToUpper(issue.Key)
			p.remember(key, cachedIssue{issue: issue, found: true})
			out[key] = issue
		}
	}
	for _, key := range keys {
		if _, ok := out[key]; !ok {
			p.remember(key, cachedIssue{})
		}
	}
	return nil
}

// ready checks that Linear is connected and loads its credential; the caller
// holds p.mu. A locked or failing credential store is not a missing
// connection.
func (p *Provider) ready(ctx context.Context) error {
	if p.clientID == "" || p.reconnect {
		return ErrNotConnected
	}
	if err := p.load(ctx); err != nil {
		if errors.Is(err, credentialstore.ErrNotConnected) {
			return ErrNotConnected
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

// accessToken takes a token for one request, holding p.mu only meanwhile:
// ErrNotConnected when disconnected or marked for reconnecting since the
// read began, and errReconnect, marking it so, when Linear refuses the
// refresh.
func (p *Provider) accessToken(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.credential == nil || p.reconnect {
		return "", ErrNotConnected
	}
	access, err := p.token(ctx)
	if err == errReconnect {
		p.reconnect, p.cache = true, nil
	}
	return access, err
}

// readFailure is a failed read's error for the caller: ErrNotConnected when
// Linear needs connecting again, else ErrUnavailable.
func readFailure(err error) error {
	if err == errReconnect || errors.Is(err, ErrNotConnected) {
		return ErrNotConnected
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

// splitKey reads a key's team key and number.
func splitKey(key string) (string, int, bool) {
	i := strings.LastIndexByte(key, '-')
	if i <= 0 {
		return "", 0, false
	}
	number, err := strconv.Atoi(key[i+1:])
	return key[:i], number, err == nil
}

// maxCached bounds the issues remembered, a scoper run's keys and more.
const maxCached = 4096

// remember caches what a read of key found for five minutes.
func (p *Provider) remember(key string, item cachedIssue) {
	if p.cache == nil {
		p.cache = map[string]cachedIssue{}
	}
	// Expired reads go first; only a cache full of fresh ones starts over.
	if len(p.cache) >= maxCached {
		for k, c := range p.cache {
			if time.Since(c.at) >= 5*time.Minute {
				delete(p.cache, k)
			}
		}
		if len(p.cache) >= maxCached {
			p.cache = map[string]cachedIssue{}
		}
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

// detailFields are what an issue read asks Linear for.
const detailFields = `identifier title url description createdAt creator{name} state{name type} labels{nodes{name}} comments(first:50,orderBy:createdAt){nodes{body createdAt url user{name}}}`

// detailNode is an issue as Linear answers detailFields.
type detailNode struct {
	Identifier, Title, URL, Description string
	CreatedAt                           time.Time
	Creator                             *struct{ Name string }
	State                               struct{ Name, Type string }
	Labels                              struct{ Nodes []struct{ Name string } }
	Comments                            struct{ Nodes []commentNode }
}

type commentNode struct {
	Body, URL string
	CreatedAt time.Time
	User      *struct{ Name string }
}

// access returns the connected workspace and a token for it, holding p.mu
// only meanwhile, so a slow query never holds up another read. ok is false
// when Linear is not connected or needs reconnecting.
func (p *Provider) access(ctx context.Context) (workspace, token string, ok bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clientID == "" || p.reconnect || p.load(ctx) != nil {
		return "", "", false, nil
	}
	token, err = p.token(ctx)
	if err == errReconnect {
		p.reconnect = true
		p.cache = nil
	}
	return p.credential.Workspace, token, true, err
}

// refused marks the connection for reconnecting when Linear refused token
// and it is still the current one: the person may have connected again
// meanwhile.
func (p *Provider) refused(token string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if current := cmp.Or(p.rotated, p.credential); current != nil && current.Access == token {
		p.reconnect = true
		p.cache = nil
	}
}

// fetchIssue reads one issue by upper-case key, without p.mu. An issue
// whose link is not Linear's is errNotFound.
func (p *Provider) fetchIssue(ctx context.Context, token, key string) (*detailNode, error) {
	var data struct{ Issue *detailNode }
	err := p.query(ctx, token, `query($id:String!){issue(id:$id){`+detailFields+`}}`, map[string]string{"id": key}, &data)
	if err == errReconnect {
		p.refused(token)
	}
	if err != nil {
		return nil, err
	}
	i := data.Issue
	if i == nil || i.Identifier == "" {
		return nil, errNotFound
	}
	if u, err := url.Parse(i.URL); err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil {
		return nil, errNotFound
	}
	return i, nil
}

// Issue reads one issue of the connected workspace with its description and
// its first 50 comments. An unknown issue, or Linear not connected, is
// integrations.ErrIssueNotFound; a failed read is
// integrations.ErrIssueUnavailable.
func (p *Provider) Issue(ctx context.Context, key string) (integrations.IssueDetail, error) {
	none := integrations.IssueDetail{}
	if !keyPattern.MatchString(key) {
		return none, integrations.ErrIssueNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_, token, ok, err := p.access(ctx)
	if !ok {
		return none, integrations.ErrIssueNotFound
	}
	var i *detailNode
	if err == nil {
		i, err = p.fetchIssue(ctx, token, strings.ToUpper(key))
	}
	if err == errNotFound {
		return none, integrations.ErrIssueNotFound
	}
	if err != nil {
		return none, integrations.ErrIssueUnavailable
	}
	detail := integrations.IssueDetail{
		Issue:     integrations.Issue{Key: i.Identifier, Title: i.Title, URL: i.URL, State: i.State.Name, StateType: i.State.Type},
		CreatedAt: i.CreatedAt, Body: i.Description, Labels: []string{}, Comments: []integrations.IssueComment{},
	}
	if i.Creator != nil {
		detail.Author = i.Creator.Name
	}
	for _, l := range i.Labels.Nodes {
		detail.Labels = append(detail.Labels, l.Name)
	}
	for _, c := range i.Comments.Nodes {
		comment := integrations.IssueComment{Body: c.Body, CreatedAt: c.CreatedAt, URL: c.URL}
		if c.User != nil {
			comment.Author = c.User.Name
		}
		detail.Comments = append(detail.Comments, comment)
	}
	return detail, nil
}
