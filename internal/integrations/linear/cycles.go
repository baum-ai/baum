package linear

import (
	"context"
	"slices"
	"time"
)

// Cycle is a Linear cycle, a team's sprint: it runs from StartsAt up to
// EndsAt.
type Cycle struct {
	ID          string
	Team        string
	Number      int
	Name        string
	Description string
	StartsAt    time.Time
	EndsAt      time.Time
}

// maxCycles bounds the cycles one read asks for.
const maxCycles = 50

// Cycles reads the cycles of the team whose key is team (such as ENG) that
// overlap since to until, earliest first. Like LookupIssues it fails with
// ErrNotConnected when Linear is not connected or needs reconnecting, and
// with ErrUnavailable when it could not be asked. A team Linear does not
// know has none.
func (p *Provider) Cycles(ctx context.Context, team string, since, until time.Time) ([]Cycle, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	p.mu.Lock()
	err := p.ready(ctx)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	access, err := p.accessToken(ctx)
	if err != nil {
		return nil, readFailure(err)
	}
	var data struct {
		Cycles struct {
			Nodes []struct {
				ID, Name, Description string
				Number                float64
				StartsAt, EndsAt      time.Time
				Team                  struct{ Key string }
			}
		}
	}
	filter := map[string]any{
		"team":     map[string]any{"key": map[string]string{"eq": team}},
		"endsAt":   map[string]string{"gt": since.UTC().Format(time.RFC3339)},
		"startsAt": map[string]string{"lt": until.UTC().Format(time.RFC3339)},
	}
	err = p.query(ctx, access, `query($filter:CycleFilter!,$first:Int!){cycles(filter:$filter,first:$first){nodes{id number name description startsAt endsAt team{key}}}}`,
		map[string]any{"filter": filter, "first": maxCycles}, &data)
	if err == errReconnect {
		p.mu.Lock()
		p.reconnect, p.cache = true, nil
		p.mu.Unlock()
	}
	if err != nil {
		return nil, readFailure(err)
	}
	out := make([]Cycle, 0, len(data.Cycles.Nodes))
	for _, n := range data.Cycles.Nodes {
		if n.StartsAt.IsZero() || !n.EndsAt.After(n.StartsAt) {
			continue
		}
		out = append(out, Cycle{ID: n.ID, Team: n.Team.Key, Number: int(n.Number), Name: n.Name, Description: truncate(n.Description), StartsAt: n.StartsAt, EndsAt: n.EndsAt})
	}
	slices.SortFunc(out, func(a, b Cycle) int { return a.StartsAt.Compare(b.StartsAt) })
	return out, nil
}
