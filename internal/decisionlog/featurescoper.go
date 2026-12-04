package decisionlog

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/baum-ai/baum/internal/reviewgroups"
)

// FeatureScoperName names the feature scoper on its units, as a
// repository's settings turn it on (repos.Settings.UnitScopers).
const FeatureScoperName = "feature"

// MethodInFeature is a feature unit's open pull request: the feature log
// placed it in the feature.
const MethodInFeature = "in_feature"

// FeatureScoper is the feature review unit scoper (README.md, "Feature
// scoper"): a unit per feature of the feature log's current version with
// open pull requests, of those pull requests. Its merged ones are the
// feature's, which the feature source reads as context. It makes no model
// call.
type FeatureScoper struct {
	Store *Store
	Units *reviewgroups.Store

	mu sync.Mutex
}

// Name is the scoper's name on its units.
func (x *FeatureScoper) Name() string { return FeatureScoperName }

// Run scopes the repository's units and saves them, one run at a time.
func (x *FeatureScoper) Run(ctx context.Context, repository string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	current, err := x.Units.Units(ctx, repository, x.Name())
	if err != nil {
		return err
	}
	units, err := x.Scope(ctx, repository, current)
	if err != nil {
		return err
	}
	saved, err := x.Units.ReplaceUnits(ctx, repository, x.Name(), units)
	if err != nil {
		return err
	}
	if !sameUnits(current, saved) {
		_ = x.Store.changed(nil)
	}
	return nil
}

// Scope returns a unit per feature with open pull requests, a feature of
// more than reviewgroups.MaxUnitPullRequests cut into the fewest even parts
// of consecutive numbers. A unit keeps the ID of the current unit, else of
// the removed one, it shares most pull requests with; one sharing none takes
// the ID of a unit whose pull requests are in its feature now, so it goes on
// as its pull requests merge and others open.
func (x *FeatureScoper) Scope(ctx context.Context, repository string, current []reviewgroups.Unit) ([]reviewgroups.Unit, error) {
	// The feature log's version in use, as the feature source reads it.
	version, err := liveVersion(ctx, x.Store.db, repository, false, x.Store.now())
	if err != nil {
		return nil, err
	}
	rows, err := x.Store.db.QueryContext(ctx, `SELECT f.id, f.title, f.description, fp.number, p.state='open' AND p.bot=0
FROM feature f
JOIN feature_pull fp ON fp.version_id=f.version_id AND fp.feature_id=f.id
JOIN pull_request p ON p.repository=fp.repository AND p.number=fp.number
WHERE f.version_id=? AND f.repository=? AND f.merged_into IS NULL
ORDER BY f.id, fp.number`, version, repository)
	if err != nil {
		return nil, err
	}
	type feature struct {
		title, description string
		open               []int
	}
	var order []string
	features := map[string]*feature{}
	featureOf := map[int]string{}
	for rows.Next() {
		var id, title, description string
		var number int
		var open bool
		if err := rows.Scan(&id, &title, &description, &number, &open); err != nil {
			_ = rows.Close()
			return nil, err
		}
		featureOf[number] = id
		f := features[id]
		if f == nil {
			f = &feature{title: title, description: description}
			features[id] = f
			order = append(order, id)
		}
		if open {
			f.open = append(f.open, number)
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var units []reviewgroups.Unit
	var unitFeature []string
	for _, id := range order {
		f := features[id]
		if len(f.open) == 0 {
			continue
		}
		title := cmp.Or(strings.TrimSpace(f.title), "Unnamed feature")
		reasons := []string{
			"The open pull requests of a feature of the feature log; its merged pull requests are read as context.",
			"The title and intent are the feature's.",
		}
		parts := (len(f.open) + reviewgroups.MaxUnitPullRequests - 1) / reviewgroups.MaxUnitPullRequests
		size := (len(f.open) + parts - 1) / parts
		for part := range parts {
			u := reviewgroups.Unit{Repository: repository, Kind: reviewgroups.KindFeature, Title: title,
				Intent: cmp.Or(brief(f.description), "The open work of the feature "+title+"."), Reasons: reasons}
			for _, number := range f.open[part*size : min(len(f.open), (part+1)*size)] {
				u.Members = append(u.Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(number), Method: MethodInFeature, Confidence: 1,
					Reason: "The feature log placed it in this feature."})
			}
			if parts > 1 {
				u.Title = fmt.Sprintf("%s (%d of %d)", title, part+1, parts)
				u.Reasons = append(reasons[:2:2], fmt.Sprintf("Its %d open pull requests are more than a unit holds (%d); this is part %d of %d, by number.",
					len(f.open), reviewgroups.MaxUnitPullRequests, part+1, parts))
			}
			units = append(units, u)
			unitFeature = append(unitFeature, id)
		}
	}
	removed, err := x.Units.RemovedUnits(ctx, repository, x.Name())
	if err != nil {
		return nil, err
	}
	// Parts of one feature tell apart by the pull requests they share with
	// a unit; a unit sharing none, as after its pull requests merged, takes
	// the ID of one whose pull requests are, by most, in its feature now.
	weight := func(m reviewgroups.Member) int {
		if m.AddedBy == "" || m.AddedBy == x.Name() {
			return 1
		}
		return 0
	}
	carryIDs(units, current, weight)
	carryIDs(units, removed, weight)
	used := map[string]bool{}
	for _, u := range units {
		used[u.ID] = u.ID != ""
	}
	for _, pool := range [][]reviewgroups.Unit{current, removed} {
		for _, c := range pool {
			if used[c.ID] {
				continue
			}
			// The feature most of its pull requests are in now.
			count := map[string]int{}
			best := ""
			for _, number := range c.PullRequests() {
				if id := featureOf[number]; id != "" {
					count[id]++
					if count[id] > count[best] || (count[id] == count[best] && id < best) {
						best = id
					}
				}
			}
			for i := range units {
				if best != "" && units[i].ID == "" && unitFeature[i] == best {
					units[i].ID, used[c.ID] = c.ID, true
					break
				}
			}
		}
	}
	return units, nil
}

var _ reviewgroups.Scoper = (*FeatureScoper)(nil)
