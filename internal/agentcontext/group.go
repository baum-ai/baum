package agentcontext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// groupTools are the tools of the review group page. A group belongs to one
// repository, so these are repository-scoped: an action never reads a group
// of another.
func (s *Server) groupTools() []Tool {
	schema := json.RawMessage(`{"type":"object","properties":{` +
		`"repository":{"type":"string","description":"The group's repository as owner/name. Defaults to the page's, or for an action its own."},` +
		`"id":{"type":"string","description":"The group's id. Defaults to the open group page's, or for an action the one group its pull request is in."}},"additionalProperties":false}`)
	return []Tool{{
		Name:        "group",
		Description: "A review group as the app's group page shows it: its name, the pull requests that are its members, whether baum made it for a stack, the members that landed, and whether its review is outdated. A stack has no combined review: its overview names its riskiest pull request, with that review's risk score, and the summary of the whole stack written from its members' reviews.",
		InputSchema: schema,
		Scope:       ScopeRepository,
		Reads:       []string{"/api/groups"},
		Call:        callGroup,
	}, {
		Name:        "group_versions",
		Description: "The saved combined reviews of a review group a person made. A stack has none.",
		InputSchema: schema,
		Scope:       ScopeRepository,
		Reads:       []string{"/api/groups"},
		Call:        callGroupVersions,
	}}
}

// groupOf finds the group the call names and checks that it belongs to the
// call's repository.
func groupOf(ctx context.Context, c CallContext, args json.RawMessage) (id string, group json.RawMessage, err error) {
	var a struct {
		Repository string `json:"repository"`
		ID         string `json:"id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", nil, err
	}
	return groupFor(ctx, c, a.Repository, a.ID)
}

// errUnitFixed refuses a chat's change to a review unit, which the group
// routes read: the person changes a unit on its page.
var errUnitFixed = errors.New("this is a review unit: the chat cannot rename, change or delete it; the person changes it on its page (Rename, Add pull request, Remove, Combine, Split)")

// refuseUnit refuses a chat's change to group id when it is a review unit,
// and when the group cannot be read to tell. A group that is missing is no
// unit: the change itself then finds it gone.
func refuseUnit(ctx context.Context, c CallContext, id string) error {
	body, _, err := c.get(ctx, "/api/groups/"+id, nil)
	if err != nil {
		return fmt.Errorf("the group could not be read to check it is not a review unit, so it is left as it is: %w", err)
	}
	if isUnit(body) {
		return errUnitFixed
	}
	return nil
}

// isUnit says a group route's answer is a review unit's.
func isUnit(group json.RawMessage) bool {
	var v struct {
		Unit json.RawMessage `json:"unit"`
	}
	return json.Unmarshal(group, &v) == nil && len(v.Unit) > 0 && string(v.Unit) != "null"
}

// groupFor resolves a group by id, an empty id meaning the open group page's
// or, for an action, the one group its pull request is in, and checks that
// the group belongs to the call's repository.
func groupFor(ctx context.Context, c CallContext, repository, id string) (string, json.RawMessage, error) {
	repository, _, err := c.Target(repository, 0)
	if err != nil {
		return "", nil, err
	}
	if id == "" && !c.bound() && c.HasPage {
		id = c.Page.Group
	}
	if id == "" && c.bound() {
		// An action's group is the one its pull request is in, when it is in
		// exactly one; a group or stack before the review units it is in.
		groups, err := c.groupsOf(ctx, repository, c.Consumer.PullRequest)
		if err != nil {
			return "", nil, err
		}
		if plain := slices.DeleteFunc(slices.Clone(groups), func(g groupRef) bool { return g.Unit }); len(plain) > 0 {
			groups = plain
		}
		switch len(groups) {
		case 1:
			id = groups[0].ID
		case 0:
			return "", nil, errors.New("name a group: the pull request is in none")
		default:
			ids := make([]string, len(groups))
			for i, g := range groups {
				ids[i] = g.ID
			}
			return "", nil, fmt.Errorf("name a group: the pull request is in several (%s)", strings.Join(ids, ", "))
		}
	}
	if id == "" {
		return "", nil, errors.New("name a group: no group page is open")
	}
	if err := segment("group", id); err != nil {
		return "", nil, err
	}
	group, missing, err := c.get(ctx, "/api/groups/"+url.PathEscape(id), nil)
	if err != nil {
		return "", nil, err
	}
	var v struct {
		Repository string `json:"repository"`
	}
	if missing || json.Unmarshal(group, &v) != nil || !strings.EqualFold(v.Repository, repository) {
		return "", nil, fmt.Errorf("group %s is not a group of %s", id, repository)
	}
	return id, group, nil
}

func callGroup(ctx context.Context, c CallContext, args json.RawMessage) (string, error) {
	_, group, err := groupOf(ctx, c, args)
	return string(group), err
}

func callGroupVersions(ctx context.Context, c CallContext, args json.RawMessage) (string, error) {
	id, _, err := groupOf(ctx, c, args)
	if err != nil {
		return "", err
	}
	body, missing, err := c.get(ctx, "/api/groups/"+url.PathEscape(id)+"/versions", nil)
	if err != nil {
		return "", err
	}
	if missing {
		return "", fmt.Errorf("group %s has no versions route", id)
	}
	return string(body), nil
}
