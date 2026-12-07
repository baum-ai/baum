package linear

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/integrations"
)

// keyPattern is a Linear issue identifier, as in DEMO-12.
var keyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)

var links = regexp.MustCompile(`(?i)https://linear\.app/([a-z0-9_-]+)/issue/([a-z][a-z0-9_]*-[0-9]+)\b`)

type cachedIssue struct {
	issue integrations.Issue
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
		if item, ok := p.cache[key]; ok && time.Since(item.at) < 5*time.Minute {
			issues = append(issues, item.issue)
			continue
		}
		token, err := p.token(ctx)
		var data struct {
			Issue struct {
				Identifier, Title, URL string
				State                  struct{ Name, Type string }
			}
		}
		if err == nil {
			err = p.query(ctx, token, `query($id:String!){issue(id:$id){identifier title url state{name type}}}`, map[string]string{"id": key}, &data)
		}
		if err == errReconnect {
			p.reconnect = true
			p.cache = nil
			return nil
		}
		if err != nil {
			continue
		}
		i := data.Issue
		u, err := url.Parse(i.URL)
		if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || i.Identifier == "" {
			continue
		}
		issue := integrations.Issue{Key: i.Identifier, Title: i.Title, URL: i.URL, State: i.State.Name, StateType: i.State.Type}
		if p.cache == nil || len(p.cache) >= 512 {
			p.cache = map[string]cachedIssue{}
		}
		p.cache[key] = cachedIssue{issue, time.Now()}
		issues = append(issues, issue)
	}
	return issues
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
