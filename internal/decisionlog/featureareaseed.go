package decisionlog

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/features/areas"
)

// Seeding (README.md, "Areas", "Seeding"): once a repository has areas,
// the scopes of the live version's history build become areas inside the
// areas their features live in, as capabilities, once per version.

// seedScopes seeds areas from the live version's scopes when the
// repository has active areas and that version has not seeded yet, and
// says how many it made. The version is marked seeded in the same
// transaction, also when no scope made an area.
func (w *FeatureWorker) seedScopes(ctx context.Context, repository string, tree func() (*areaTree, error)) (int, error) {
	s := w.Store
	state, err := readAreaState(ctx, s.db, repository)
	if err != nil {
		return 0, err
	}
	list, err := s.FeatureAreas(ctx, repository)
	if err != nil || !slices.ContainsFunc(list, func(a FeatureArea) bool { return a.State == AreaActive }) {
		return 0, err
	}
	version, err := liveVersion(ctx, s.db, repository, false, w.now())
	if err != nil || version == 0 || version == state.seeded {
		return 0, err
	}
	scopes, err := s.FeatureScopes(ctx, version, repository)
	if err != nil {
		return 0, err
	}
	var has func(string) bool
	if len(scopes) > 0 {
		t, err := tree()
		if err != nil || len(t.layout.Files) == 0 {
			// An unread default branch seeds nothing and leaves the version
			// for the next pass.
			return 0, err
		}
		has = t.has
	}
	seeded := 0
	err = s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		seeded = 0
		if len(scopes) > 0 {
			n, err := seedAreas(ctx, tx, repository, version, scopes, has, byID, w.now())
			if err != nil {
				return err
			}
			seeded = n
		}
		return setAreaState(ctx, tx, repository, "seeded_version", version)
	})
	return seeded, err
}

// madeArea is the create record of an area people did not make: seeded from
// a scope, or the model's, sourced when it was made from sources: it named
// entries, or only sources asked for the suggestion.
type madeArea struct {
	area, scope, feature string
	seed, sourced        bool
}

func madeAreas(ctx context.Context, tx *sql.Tx, repository string) ([]madeArea, error) {
	return collect(func(rows *sql.Rows) (madeArea, error) {
		var m madeArea
		return m, rows.Scan(&m.area, &m.scope, &m.feature, &m.seed, &m.sourced)
	})(tx.QueryContext(ctx, `SELECT area_id, COALESCE(json_extract(detail_json, '$.scope'), ''), COALESCE(json_extract(detail_json, '$.feature'), ''),
COALESCE(json_extract(detail_json, '$.source'), '')='scope' AS seed, json_type(detail_json, '$.sources') IS NOT NULL
FROM feature_area_change WHERE repository=? AND kind=? AND (seed OR actor=?)`, repository, ChangeCreate, ActorModel))
}

// undoneSourcePaths are the paths a suggestion added to areas from sources
// that a person undid, and those it split into areas from sources (the
// record of the area a split's to names has them) that Undo of the split gave
// back.
func undoneSourcePaths(ctx context.Context, q rowsQuerier, repository string) ([]string, error) {
	return collect(func(rows *sql.Rows) (string, error) {
		var p string
		return p, rows.Scan(&p)
	})(q.QueryContext(ctx, `SELECT p.value FROM feature_area_change c, json_each(c.detail_json, '$.added') p
WHERE c.repository=?1 AND c.kind=?2 AND c.actor=?3 AND json_type(c.detail_json, '$.sources') IS NOT NULL
AND EXISTS (SELECT 1 FROM feature_area_change u WHERE u.responds_to=c.id AND u.responds_to != '' AND u.kind=?4)
UNION SELECT t.key FROM feature_area_change s, json_each(s.detail_json, '$.to') t
WHERE s.repository=?1 AND s.kind=?5 AND s.actor=?3
AND EXISTS (SELECT 1 FROM feature_area_change u WHERE u.responds_to=s.id AND u.responds_to != '' AND u.kind=?4)
AND EXISTS (SELECT 1 FROM feature_area_change c WHERE c.repository=?1 AND c.at=s.at AND c.actor=?3 AND c.area_id=t.value
  AND c.kind IN (?2, ?6) AND json_type(c.detail_json, '$.sources') IS NOT NULL)`,
		repository, ChangePaths, ActorModel, ChangeUndone, ChangeSplit, ChangeCreate))
}

// heldBack says whether a path is held back, so that what a person undid,
// retired or put in another area does not come back under another name.
// Always held is one at or below a path of a retired area made from sources,
// or one sources added that was undone, until an active area holds exactly
// that path, as when a person maps it again; not one whose paths Undo alone
// pinned, as it gave the path back. Only when the path comes from a list
// that is read again (listed: a scope or source entries) is one at or below
// a path of a retired area seeded from a scope held, or exactly one of
// another of the model's. An area a person made holds nothing back.
func heldBack(ctx context.Context, tx *sql.Tx, repository string, done []madeArea, byID map[string]*FeatureArea) (func(q string, listed bool) bool, error) {
	undone, err := undoneSourcePaths(ctx, tx, repository)
	if err != nil {
		return nil, err
	}
	always, seeds, exact := map[string]string{}, map[string]string{}, map[string]bool{}
	for _, p := range undone {
		always[p] = "undone"
	}
	for _, m := range done {
		a := byID[m.area]
		if a == nil || a.State != AreaRetired {
			continue
		}
		for _, p := range a.Paths {
			switch {
			case m.sourced:
				always[p] = a.ID
			case m.seed:
				seeds[p] = a.ID
			default:
				exact[p] = true
			}
		}
	}
	for _, a := range byID {
		if a.State == AreaActive && a.PathsPinnedBy != pinnedByUndo {
			for _, p := range a.Paths {
				delete(always, p)
			}
		}
	}
	return func(q string, listed bool) bool {
		return areas.Owner(always, q) != "" || (listed && (exact[q] || areas.Owner(seeds, q) != ""))
	}, nil
}

// seedAreas makes an area of each scope, in scope order, whose feature is
// in the version, not merged and titled, and lives in an area: inside that
// area, named and described as the scope, with its boundaries and
// examples and its paths that are in the default branch's tree, above no
// area's path, and under no area or strictly below a path of that area.
// Left out are scopes named as an area, active or retired, in any case,
// those whose key or feature seeded an area before, those fewer than two
// features would live in, and paths held back (heldBack), so
// an area a person undid or put in another does not come back from a rebuild
// under a new name; one a person made and retired holds nothing back. Each is code's create record; nothing is pinned.
// A later scope reads the areas and homes as the earlier ones left them.
func seedAreas(ctx context.Context, tx *sql.Tx, repository string, version int64, scopes []FeatureScope, has func(string) bool,
	byID map[string]*FeatureArea, now time.Time) (int, error) {
	titled, err := collect(func(rows *sql.Rows) (string, error) {
		var id string
		return id, rows.Scan(&id)
	})(tx.QueryContext(ctx, `SELECT id FROM feature WHERE version_id=? AND repository=? AND merged_into IS NULL AND COALESCE(title, '')<>''`, version, repository))
	if err != nil {
		return 0, err
	}
	rows, err := areaMembers(ctx, tx, version, repository)
	if err != nil {
		return 0, err
	}
	homes := map[string]string{}
	for feature, r := range rows {
		homes[feature], _ = primaryOf(r)
	}
	basis, err := readMemberBasis(ctx, tx, version, repository)
	if err != nil {
		return 0, err
	}
	done, err := madeAreas(ctx, tx, repository)
	if err != nil {
		return 0, err
	}
	// A scope or feature that seeded an area once never seeds another, even
	// after that area was renamed.
	seededScopes, seededFeatures := map[string]bool{}, map[string]bool{}
	for _, m := range done {
		if m.seed {
			seededScopes[m.scope], seededFeatures[m.feature] = true, true
		}
	}
	held, err := heldBack(ctx, tx, repository, done, byID)
	if err != nil {
		return 0, err
	}
	named := func(name string) bool {
		return slices.ContainsFunc(slices.Collect(maps.Values(byID)), func(a *FeatureArea) bool { return strings.EqualFold(a.Name, name) })
	}
	holder := heldBy(byID)
	seeded := 0
	for _, scope := range scopes {
		home := homes[scope.FeatureID]
		parent := byID[home]
		name := areas.Clip(scope.Title, areas.MaxName)
		if !slices.Contains(titled, scope.FeatureID) || parent == nil || parent.State != AreaActive || name == "" || named(name) ||
			seededScopes[scope.Key] || seededFeatures[scope.FeatureID] {
			continue
		}
		var paths []string
		for _, raw := range scope.Paths {
			q, ok := areas.Clean(strings.TrimSuffix(raw, "/"))
			if !ok || !has(q) || held(q, true) {
				continue
			}
			// Never a folder above another area's paths: it would take the
			// rest of that folder as a catch-all.
			above := slices.ContainsFunc(slices.Collect(maps.Keys(holder)), func(held string) bool { return strings.HasPrefix(held, q+"/") })
			if at := areas.Holding(holder, q); !above && (at == "" || (holder[at] == home && at != q)) {
				paths = append(paths, q)
			}
		}
		if paths = slices.Compact(slices.Sorted(slices.Values(paths))); len(paths) == 0 {
			continue
		}
		id := newAreaID()
		owners := maps.Clone(holder)
		for _, q := range paths {
			owners[q] = id
		}
		members := basis.members(owners, nil)
		living := 0
		for _, m := range members {
			if m.Primary == id {
				living++
			}
		}
		if living < 2 {
			continue
		}
		a := FeatureArea{ID: id, Repository: repository, Name: name, Description: areas.Clip(scope.Purpose, areas.MaxDescription),
			Boundaries: areas.Clip(scope.Boundaries, areas.MaxDescription), Examples: slices.Clone(scope.Examples), Paths: paths,
			State: AreaActive, ParentID: home}
		byID[id], holder = &a, owners
		seededScopes[scope.Key], seededFeatures[scope.FeatureID] = true, true
		// The homes a later scope sits in; membership keeps reading the
		// stored ones, as the refresh after the edit does.
		for feature, m := range members {
			homes[feature] = m.Primary
		}
		if err := saveArea(ctx, tx, a, now); err != nil {
			return seeded, err
		}
		c := AreaChange{Kind: ChangeCreate, Actor: ActorCode, Area: id, Reason: fmt.Sprintf("From the history build's scope %s, inside %s", name, parent.Name)}
		detail := map[string]any{"source": "scope", "scope": scope.Key, "feature": scope.FeatureID, "version": version, "build": scope.Revision,
			"name": a.Name, "description": a.Description, "paths": a.Paths, "parent": home}
		if err := addChange(ctx, tx, repository, c, detail, now); err != nil {
			return seeded, err
		}
		seeded++
	}
	return seeded, nil
}
