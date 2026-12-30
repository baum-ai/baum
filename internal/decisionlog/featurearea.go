package decisionlog

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/baum-ai/baum/features/areas"
)

// Areas (README.md, "Areas"): product areas defined by code paths, which a
// model suggests and people edit, each change a record. Areas and records
// are per repository and outlive feature versions; a feature's membership
// is derived from its footprint for each version.

const areaSchema = `
CREATE TABLE IF NOT EXISTS feature_area(
  id TEXT PRIMARY KEY, repository TEXT NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
  paths_json TEXT NOT NULL DEFAULT '[]', merged_into TEXT, state TEXT NOT NULL DEFAULT 'active',
  pinned_json TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  parent_id TEXT NOT NULL DEFAULT '', boundaries TEXT NOT NULL DEFAULT '', examples_json TEXT NOT NULL DEFAULT '[]',
  paths_pinned_by TEXT NOT NULL DEFAULT '', sources_json TEXT NOT NULL DEFAULT '[]');
CREATE INDEX IF NOT EXISTS feature_area_repository ON feature_area(repository);
CREATE TABLE IF NOT EXISTS feature_area_change(
  id TEXT PRIMARY KEY, repository TEXT NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL,
  actor TEXT NOT NULL, login TEXT NOT NULL DEFAULT '', prompt_version TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
  area_id TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '', detail_json TEXT NOT NULL DEFAULT '{}',
  responds_to TEXT NOT NULL DEFAULT '', unsure INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS feature_area_change_repository ON feature_area_change(repository, at, id);
CREATE INDEX IF NOT EXISTS feature_area_change_pull ON feature_area_change(repository, CASE WHEN json_valid(detail_json) THEN json_extract(detail_json, '$.pull_request') END, at, id);
CREATE TABLE IF NOT EXISTS feature_area_member(
  version_id INTEGER NOT NULL, repository TEXT NOT NULL, feature_id TEXT NOT NULL, area_id TEXT NOT NULL,
  share REAL NOT NULL, primary_area INTEGER NOT NULL, pulls_json TEXT NOT NULL DEFAULT '[]',
  PRIMARY KEY(version_id, repository, feature_id, area_id));
CREATE TABLE IF NOT EXISTS feature_area_state(
  repository TEXT PRIMARY KEY, version_id INTEGER NOT NULL DEFAULT 0, commit_sha TEXT NOT NULL DEFAULT '',
  suggested_at INTEGER NOT NULL DEFAULT 0, suggest_key TEXT NOT NULL DEFAULT '', seeded_version INTEGER NOT NULL DEFAULT 0,
  sources_seen_json TEXT NOT NULL DEFAULT '{}');`

// Area states and the fields a person's edit pins.
const (
	AreaActive  = "active"
	AreaRetired = "retired"

	PinName        = "name"
	PinDescription = "description"
	PinPaths       = "paths"
	PinState       = "state"
)

// Who made a change.
const (
	ActorPerson = "person"
	ActorModel  = "model"
	ActorCode   = "code"
)

// Kinds of change record.
const (
	ChangeCreate       = "create"
	ChangeRename       = "rename"
	ChangeDescribe     = "describe"
	ChangePaths        = "paths"
	ChangeMerge        = "merge"
	ChangeSplit        = "split"
	ChangeRetire       = "retire"
	ChangeRestore      = "restore"
	ChangePathRenamed  = "path_renamed"
	ChangePathGone     = "path_gone"
	ChangeFeatureMoved = "feature_moved"
	// ChangeFeaturesFollowed is the features that moved because the map
	// changed, in one record.
	ChangeFeaturesFollowed = "features_followed"
	ChangeRebuild          = "rebuild"
	// ChangeCarriedOver is what a rebuild kept of what people set on
	// features, and what it could not keep.
	ChangeCarriedOver = "carried_over"

	// Feature changes, with area_id '' and the feature in the detail.
	ChangePullPlaced       = "pull_placed"
	ChangePullMoved        = "pull_moved"
	ChangeFeatureStarted   = "feature_started"
	ChangeFeatureMerged    = "feature_merged"
	ChangeFeatureSplit     = "feature_split"
	ChangeFeatureRenamed   = "feature_renamed"
	ChangeFeatureDescribed = "feature_described"
	// ChangeFeatureAreaSet is a person's setting of a feature's area, or
	// back to its code's; area_id is the area set.
	ChangeFeatureAreaSet = "feature_area_set"

	// Responses to another record, which responds_to names.
	ChangeKept   = "kept"
	ChangeMoved  = "moved"
	ChangeUndone = "undone"
	ChangeWrong  = "wrong"
)

// ChangeFilterNew lists only what was created in the last ChangeNewWindow
// and not by a person: areas, features and the parts of a split.
const ChangeFilterNew = "new"

// ChangeFilterUnsure lists only the placements stored as unsure that still
// need an answer (README.md, "Placement evidence").
const ChangeFilterUnsure = "unsure"

// ChangeNewWindow is how far back ChangeFilterNew reaches.
const ChangeNewWindow = 14 * 24 * time.Hour

// FeatureArea is an area.
type FeatureArea struct {
	ID          string   `json:"id"`
	Repository  string   `json:"repository"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Paths       []string `json:"paths"`
	MergedInto  string   `json:"merged_into,omitempty"`
	State       string   `json:"state"`
	// Pinned are the fields a person set, which the model never changes.
	Pinned    []string  `json:"pinned"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// ParentID is the area it is nested in, "" for a top-level one
	// (README.md, "Nesting"); Boundaries say what it leaves to other
	// areas, and Examples are pull requests typical of it.
	ParentID   string `json:"parent_id,omitempty"`
	Boundaries string `json:"boundaries,omitempty"`
	Examples   []int  `json:"examples,omitempty"`
	// Sources are the source entries the model made it or added paths from
	// (README.md, "Sources").
	Sources []string `json:"sources,omitempty"`
	// PathsPinnedBy says what alone pinned its paths: pinnedByUndo, or the
	// record whose Keep did, until that record is undone. "" is anything
	// else, as a person's edit, or no pin.
	PathsPinnedBy string `json:"-"`
}

func (a FeatureArea) pinned(field string) bool { return slices.Contains(a.Pinned, field) }

func (a *FeatureArea) pin(fields ...string) {
	a.Pinned = slices.Compact(slices.Sorted(slices.Values(append(a.Pinned, fields...))))
	if slices.Contains(fields, PinPaths) {
		a.PathsPinnedBy = ""
	}
}

// pinnedByUndo is PathsPinnedBy of paths Undo gave back or took out.
const pinnedByUndo = "undo"

// pinPathsBy pins the area's paths as Undo does (pinnedByUndo), or Keep of
// the record by. Undo leaves another pin as it is, and Keep one of a person's
// edit; Keeps of two records are like an edit, as undoing one leaves the
// other's.
func (a *FeatureArea) pinPathsBy(by string) {
	switch {
	case !a.pinned(PinPaths) || a.PathsPinnedBy == pinnedByUndo:
	case by == pinnedByUndo:
		return
	case a.PathsPinnedBy != by:
		by = ""
	}
	a.pin(PinPaths)
	a.PathsPinnedBy = by
}

// AreaChange is a change record: who made it (a person by login, the model
// with its prompt version and model, or code), when, what and why.
type AreaChange struct {
	ID            string          `json:"id"`
	At            time.Time       `json:"at"`
	Kind          string          `json:"kind"`
	Actor         string          `json:"actor"`
	Login         string          `json:"login,omitempty"`
	PromptVersion string          `json:"prompt_version,omitempty"`
	Model         string          `json:"model,omitempty"`
	Area          string          `json:"area_id,omitempty"`
	Reason        string          `json:"reason"`
	Detail        json.RawMessage `json:"detail"`
	// RespondsTo is the record a response (kept, undone, wrong) answers.
	RespondsTo string `json:"responds_to,omitempty"`
	// Unsure marks a model's placement a check counts against and none
	// supports; the detail says why.
	Unsure bool `json:"unsure,omitempty"`
	// Responses are the records answering this one, oldest first, as
	// AreaChanges lists them.
	Responses []AreaChange `json:"responses,omitempty"`
}

func newAreaID() string { return randomID("area_") }

func randomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// changeID is a change record's id: unique across computers, and in the
// order they were written on one, for records written in one millisecond.
func changeID() string {
	n := time.Now().UnixNano()
	for {
		last := lastChange.Load()
		n = max(n, last+1)
		if lastChange.CompareAndSwap(last, n) {
			return fmt.Sprintf("change_%016x", n) + randomID("")[:8]
		}
	}
}

var lastChange atomic.Int64

// rowsQuerier reads rows, from the store or within a transaction.
type rowsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// featureAreas are the repository's areas, active and retired, by name
// then id.
func featureAreas(ctx context.Context, q rowsQuerier, repository string) ([]FeatureArea, error) {
	return collect(func(rows *sql.Rows) (FeatureArea, error) {
		var a FeatureArea
		var paths, pinned, examples, sources string
		var merged sql.NullString
		var created, updated int64
		if err := rows.Scan(&a.ID, &a.Repository, &a.Name, &a.Description, &paths, &merged, &a.State, &pinned, &created, &updated,
			&a.ParentID, &a.Boundaries, &examples, &a.PathsPinnedBy, &sources); err != nil {
			return a, err
		}
		a.MergedInto, a.CreatedAt, a.UpdatedAt = merged.String, time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
		return a, errors.Join(json.Unmarshal([]byte(paths), &a.Paths), json.Unmarshal([]byte(pinned), &a.Pinned), json.Unmarshal([]byte(examples), &a.Examples),
			json.Unmarshal([]byte(sources), &a.Sources))
	})(q.QueryContext(ctx, `SELECT id, repository, name, description, paths_json, merged_into, state, pinned_json, created_at, updated_at,
parent_id, boundaries, examples_json, paths_pinned_by, sources_json FROM feature_area WHERE repository=? ORDER BY name, id`, repository))
}

// FeatureAreas are the repository's areas, active and retired.
func (s *Store) FeatureAreas(ctx context.Context, repository string) ([]FeatureArea, error) {
	return featureAreas(ctx, s.db, repository)
}

func saveArea(ctx context.Context, tx *sql.Tx, a FeatureArea, now time.Time) error {
	slices.Sort(a.Paths)
	a.Paths = slices.Compact(a.Paths)
	paths, _ := json.Marshal(orEmpty(a.Paths))
	pinned, _ := json.Marshal(orEmpty(a.Pinned))
	examples, _ := json.Marshal(orEmpty(a.Examples))
	sources, _ := json.Marshal(orEmpty(a.Sources))
	var merged any
	if a.MergedInto != "" {
		merged = a.MergedInto
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO feature_area(id, repository, name, description, paths_json, merged_into, state, pinned_json, created_at, updated_at,
parent_id, boundaries, examples_json, paths_pinned_by, sources_json)
VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?9,?10,?11,?12,?13,?14) ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description,
paths_json=excluded.paths_json, merged_into=excluded.merged_into, state=excluded.state, pinned_json=excluded.pinned_json, updated_at=excluded.updated_at,
parent_id=excluded.parent_id, boundaries=excluded.boundaries, examples_json=excluded.examples_json,
paths_pinned_by=excluded.paths_pinned_by, sources_json=excluded.sources_json`,
		a.ID, a.Repository, a.Name, a.Description, string(paths), merged, a.State, string(pinned), now.UnixMilli(), a.ParentID, a.Boundaries, string(examples), a.PathsPinnedBy, string(sources))
	return err
}

func addChange(ctx context.Context, tx *sql.Tx, repository string, c AreaChange, detail any, now time.Time) error {
	data, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO feature_area_change(id, repository, at, kind, actor, login, prompt_version, model, area_id, reason, detail_json, responds_to, unsure)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, changeID(), repository, now.UnixMilli(), c.Kind, c.Actor, c.Login, c.PromptVersion, c.Model, c.Area, c.Reason, string(data), c.RespondsTo, c.Unsure)
	return err
}

const areaChangeColumns = `id, at, kind, actor, login, prompt_version, model, area_id, reason, detail_json, responds_to, unsure`

func scanAreaChange(rows *sql.Rows) (AreaChange, error) {
	var c AreaChange
	var at int64
	var detail string
	err := rows.Scan(&c.ID, &at, &c.Kind, &c.Actor, &c.Login, &c.PromptVersion, &c.Model, &c.Area, &c.Reason, &detail, &c.RespondsTo, &c.Unsure)
	c.At, c.Detail = time.UnixMilli(at).UTC(), json.RawMessage(detail)
	return c, err
}

// unsureOpen keeps the unsure placements no response answers that are the
// last record naming their pull request, a person's included, when it is in
// the feature they put it in, followed to the one that was merged into, in
// the current version and not pinned by a person. Its first term is the
// condition of the index feature_area_change_unsure, and the later records
// are found by feature_area_change_pull, whose expression it repeats: a
// record whose detail is no JSON names no pull request, where json_extract
// alone would fail the query and, in the index, keep the store from opening.
const unsureOpen = ` AND c.unsure != 0
AND NOT EXISTS (SELECT 1 FROM feature_area_change r WHERE r.responds_to=c.id AND r.responds_to != '')
AND NOT EXISTS (SELECT 1 FROM feature_area_change l WHERE l.repository=c.repository
  AND CASE WHEN json_valid(l.detail_json) THEN json_extract(l.detail_json, '$.pull_request') END=CASE WHEN json_valid(c.detail_json) THEN json_extract(c.detail_json, '$.pull_request') END AND (l.at, l.id) > (c.at, c.id))
AND EXISTS (SELECT 1 FROM feature_version v
  JOIN feature_pull fp ON fp.version_id=v.id AND fp.repository=v.repository AND fp.number=CASE WHEN json_valid(c.detail_json) THEN json_extract(c.detail_json, '$.pull_request') END
  JOIN feature f ON f.id=CASE WHEN json_valid(c.detail_json) THEN json_extract(c.detail_json, '$.to') END AND fp.feature_id=COALESCE(f.merged_into, f.id)
  WHERE v.repository=c.repository AND v.state='current'
  AND NOT EXISTS (SELECT 1 FROM feature_pull_pin pin WHERE pin.version_id=fp.version_id AND pin.repository=fp.repository AND pin.number=fp.number))`

// areaChangesQuery is AreaChanges' query and its arguments.
func areaChangesQuery(repository, before, filter string, limit int, now time.Time) (string, []any) {
	where, args := "", []any{repository, before, limit}
	switch filter {
	case ChangeFilterNew:
		where = ` AND ((c.actor=?4 AND c.kind IN (?5, ?6, ?7)) OR (c.actor=?9 AND c.kind=?5)) AND c.at >= ?8`
		args = append(args, ActorModel, ChangeCreate, ChangeFeatureStarted, ChangeFeatureSplit, now.Add(-ChangeNewWindow).UnixMilli(), ActorCode)
	case ChangeFilterUnsure:
		where = unsureOpen
	}
	return `SELECT ` + areaChangeColumns + ` FROM feature_area_change c
WHERE c.repository=?1 AND c.responds_to = '' AND (?2 = '' OR (c.at, c.id) < (SELECT at, id FROM feature_area_change WHERE id=?2))` +
		where + ` ORDER BY c.at DESC, c.id DESC LIMIT ?3`, args
}

// AreaChanges are the repository's change records, newest first by time
// then id: at most limit, those after the record before when it is set,
// with filter ChangeFilterNew only the creations of the last
// ChangeNewWindow people did not make: the model's, and the areas seeded
// from a history build, and with ChangeFilterUnsure only the unsure
// placements that still need an answer. A response is not listed on its
// own: each record carries the responses to it.
func (s *Store) AreaChanges(ctx context.Context, repository, before, filter string, limit int) ([]AreaChange, error) {
	query, args := areaChangesQuery(repository, before, filter, limit, s.now())
	found, err := collect(scanAreaChange)(s.db.QueryContext(ctx, query, args...))
	if err != nil || len(found) == 0 {
		return orEmpty(found), err
	}
	return s.withResponses(ctx, repository, found)
}

// AreaChange is one change record with its responses; ErrChangeNotFound
// when there is none.
func (s *Store) AreaChange(ctx context.Context, id string) (AreaChange, error) {
	repository, err := s.ChangeRepository(ctx, id)
	if err != nil {
		return AreaChange{}, err
	}
	found, err := collect(scanAreaChange)(s.db.QueryContext(ctx, `SELECT `+areaChangeColumns+` FROM feature_area_change WHERE id=?`, id))
	if err == nil {
		found, err = s.withResponses(ctx, repository, found)
	}
	if err != nil || len(found) == 0 {
		return AreaChange{}, cmp.Or(err, ErrChangeNotFound)
	}
	return found[0], nil
}

// withResponses gives each record the responses answering it.
func (s *Store) withResponses(ctx context.Context, repository string, found []AreaChange) ([]AreaChange, error) {
	ids := make([]string, len(found))
	for i, c := range found {
		ids[i] = c.ID
	}
	list, _ := json.Marshal(ids)
	responses, err := collect(scanAreaChange)(s.db.QueryContext(ctx, `SELECT `+areaChangeColumns+` FROM feature_area_change
WHERE repository=? AND responds_to != '' AND responds_to IN (SELECT value FROM json_each(?)) ORDER BY at, id`, repository, string(list)))
	byID := map[string][]AreaChange{}
	for _, r := range responses {
		byID[r.RespondsTo] = append(byID[r.RespondsTo], r)
	}
	for i := range found {
		found[i].Responses = byID[found[i].ID]
	}
	return found, err
}

// areaState is a repository's area bookkeeping: the feature version its
// membership was last derived for, the default branch commit its paths
// were last checked at, its last suggestion, the feature version whose
// scopes last seeded areas, and what the suggestion was sent from sources.
type areaState struct {
	version     int64
	commit      string
	suggestedAt time.Time
	suggestKey  string
	seeded      int64
	sources     areaSourcesSeen
}

func readAreaState(ctx context.Context, q querier, repository string) (areaState, error) {
	var st areaState
	var at int64
	var sources string
	err := q.QueryRowContext(ctx, `SELECT version_id, commit_sha, suggested_at, suggest_key, seeded_version, sources_seen_json FROM feature_area_state WHERE repository=?`, repository).
		Scan(&st.version, &st.commit, &at, &st.suggestKey, &st.seeded, &sources)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(sources), &st.sources)
	}
	if at > 0 {
		st.suggestedAt = time.UnixMilli(at)
	}
	return st, err
}

// setAreaState writes one column of the repository's area state.
func setAreaState(ctx context.Context, q querier, repository, column string, value any) error {
	_, err := q.ExecContext(ctx, `INSERT INTO feature_area_state(repository) VALUES (?) ON CONFLICT(repository) DO NOTHING`, repository)
	if err == nil {
		_, err = q.ExecContext(ctx, `UPDATE feature_area_state SET `+column+`=? WHERE repository=?`, value, repository)
	}
	return err
}

// areaOwners maps each path of the active areas to its area.
func areaOwners(list []FeatureArea) map[string]string {
	owners := map[string]string{}
	for _, a := range list {
		if a.State == AreaActive {
			for _, p := range a.Paths {
				owners[p] = a.ID
			}
		}
	}
	return owners
}

// standingArea gives the active area an area stands for: itself, or the
// one it was merged into, over as many merges as there were; "" when
// neither is active.
func standingArea(list []FeatureArea) func(id string) string {
	byID := map[string]FeatureArea{}
	for _, a := range list {
		byID[a.ID] = a
	}
	return func(id string) string {
		for range len(list) {
			a := byID[id]
			if a.State == AreaActive {
				return id
			}
			id = a.MergedInto
		}
		return ""
	}
}

// memberBasis is what the features' areas are derived from: the
// version's features, their footprints, the stored membership rows,
// each feature's primary area so far (a part split from a feature starts
// from the feature's), and the active areas people set (overrides), with
// the areas they were read from.
type memberBasis struct {
	list      []FeatureArea
	overrides map[string]string
	all       []*derivedFeature
	stored    map[string][]FootprintFile
	prior     map[string][]memberRow
	current   map[string]string
}

func readMemberBasis(ctx context.Context, tx *sql.Tx, version int64, repository string) (memberBasis, error) {
	var b memberBasis
	var err error
	if b.list, err = featureAreas(ctx, tx, repository); err != nil {
		return b, err
	}
	b.all, err = collect(func(rows *sql.Rows) (*derivedFeature, error) {
		f := &derivedFeature{}
		var title sql.NullString
		err := rows.Scan(&f.id, &title, &f.mergedInto, &f.splitFrom, &f.override)
		f.title = title.String
		return f, err
	})(tx.QueryContext(ctx, `SELECT id, title, COALESCE(merged_into, ''), COALESCE(split_from, ''), area_override FROM feature WHERE version_id=? AND repository=? ORDER BY id`, version, repository))
	if err != nil {
		return b, err
	}
	if b.stored, err = readFootprints(ctx, tx, version, repository, ""); err != nil {
		return b, err
	}
	if b.prior, err = areaMembers(ctx, tx, version, repository); err != nil {
		return b, err
	}
	b.current, b.overrides = map[string]string{}, map[string]string{}
	standing := standingArea(b.list)
	for _, f := range b.all {
		if set := standing(f.override); set != "" {
			b.overrides[f.id] = set
		}
		before, had := b.prior[f.id]
		current, _ := primaryOf(before)
		if !had && f.splitFrom != "" {
			current, _ = primaryOf(b.prior[f.splitFrom])
		}
		b.current[f.id] = current
	}
	return b, nil
}

// members are the memberships of the features not merged into another,
// under owners (areas.Members), with their shares rolled up the nesting.
func (b memberBasis) members(owners map[string]string, nesting areas.Nesting) map[string]areas.Membership {
	footprints := map[string][]areas.Weighed{}
	for _, f := range b.all {
		if f.mergedInto != "" {
			continue
		}
		weighed := []areas.Weighed{}
		for _, file := range b.stored[f.id] {
			weighed = append(weighed, areas.Weighed{Path: file.Path, Weight: file.Weight})
		}
		footprints[f.id] = weighed
	}
	out := areas.Members(owners, footprints, b.current, b.overrides)
	for id, m := range out {
		out[id] = nesting.Nest(m)
	}
	return out
}

// primaryOf is the primary area of a feature's membership rows, and its
// pull requests; "" without one.
func primaryOf(rows []memberRow) (string, []int) {
	for _, row := range rows {
		if row.primary {
			return row.area, row.pulls
		}
	}
	return "", nil
}

// memberRow is a stored membership row of a feature.
type memberRow struct {
	area    string
	share   float64
	primary bool
	pulls   []int
}

// derivedFeature is a feature of the version with its footprint and
// membership.
type derivedFeature struct {
	id, title, mergedInto, splitFrom string
	// override is the area a person set, active or not.
	override string
	files    []FootprintFile
	member   areas.Membership
	pulls    []int
}

// areaMove is a feature whose primary area changed.
type areaMove struct {
	Feature string `json:"feature"`
	Title   string `json:"title"`
	From    string `json:"from"`
	To      string `json:"to"`
}

// RefreshAreaMembers derives the areas of the repository's current
// version's features from their footprints and writes those that changed,
// in one transaction. It returns how many features changed.
func (s *Store) RefreshAreaMembers(ctx context.Context, repository string) (changed int, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		changed, err = refreshMembers(ctx, tx, repository, s.now(), nil)
		return err
	})
	return changed, err
}

// refreshMembers derives the features' areas. A primary area that changed
// is a record: one naming the pull requests added since; one for a feature
// merged into another or split from one, from its area to the other's;
// else one for all that followed a change of the map, or of the code
// they share (a file becoming a hub), out of an area. The
// first derivation of a new version is one record for the rebuild. Before
// any area exists every feature is in no area. The area of a feature a
// person set moves only with the map, so its pull requests are never the
// reason. set are the features whose area a person is setting, each with
// the area its code keeps it in on a tie: their own record says where they
// went.
func refreshMembers(ctx context.Context, tx *sql.Tx, repository string, now time.Time, set map[string]string) (int, error) {
	version, err := liveVersion(ctx, tx, repository, false, now)
	if err != nil || version == 0 {
		return 0, err
	}
	basis, err := readMemberBasis(ctx, tx, version, repository)
	if err != nil {
		return 0, err
	}
	maps.Copy(basis.current, set)
	all, prior, list := basis.all, basis.prior, basis.list
	owners, standing := areaOwners(list), standingArea(list)
	names := map[string]string{"": "no area"}
	for _, a := range list {
		names[a.ID] = a.Name
	}
	state, err := readAreaState(ctx, tx, repository)
	if err != nil {
		return 0, err
	}
	byID := map[string]*derivedFeature{}
	for _, f := range all {
		byID[f.id] = f
	}
	nesting := areaNesting(list)
	members := basis.members(owners, nesting)
	recording := state.version == version
	record := func(kind, area, reason string, detail any) error {
		return addChange(ctx, tx, repository, AreaChange{Kind: kind, Actor: ActorCode, Area: area, Reason: reason}, detail, now)
	}
	moved := func(m areaMove, reason string, extra map[string]any) error {
		detail := map[string]any{"feature": m.Feature, "title": m.Title, "from": m.From, "to": m.To}
		maps.Copy(detail, extra)
		return record(ChangeFeatureMoved, m.To, fmt.Sprintf("Moved from %s to %s: %s", names[m.From], names[m.To], reason), detail)
	}
	changed := 0
	var followed []areaMove
	for _, f := range all {
		if f.mergedInto != "" {
			continue
		}
		f.files = basis.stored[f.id]
		for _, file := range f.files {
			f.pulls = append(f.pulls, file.PullRequests...)
		}
		f.pulls = slices.Compact(slices.Sorted(slices.Values(f.pulls)))
		before, had := prior[f.id]
		_, pullsBefore := primaryOf(before)
		current := basis.current[f.id]
		source := byID[f.splitFrom]
		f.member = members[f.id]
		want := memberRows(f, nesting)
		if had && slices.EqualFunc(before, want, func(a, b memberRow) bool {
			return a.area == b.area && a.share == b.share && a.primary == b.primary && slices.Equal(a.pulls, b.pulls)
		}) {
			continue
		}
		changed++
		if err := writeMembers(ctx, tx, version, repository, f.id, want); err != nil {
			return changed, err
		}
		m := areaMove{Feature: f.id, Title: f.title, From: current, To: f.member.Primary}
		_, setting := set[f.id]
		// The area a person set was merged, retired or restored.
		withMap := basis.overrides[f.id] != "" || (f.override != "" && current != "" && standing(current) != current)
		switch {
		case !recording || setting || current == f.member.Primary:
		case !had && source != nil:
			if err := moved(m, "split from "+cmp.Or(source.title, source.id), map[string]any{"split_from": source.id}); err != nil {
				return changed, err
			}
		case !had:
		default:
			added := slices.DeleteFunc(slices.Clone(f.pulls), func(n int) bool { return slices.Contains(pullsBefore, n) })
			if len(added) == 0 || withMap {
				// A feature from no area into one follows that area's
				// record, unless it is there because a person set it.
				if m.From != "" || withMap {
					followed = append(followed, m)
				}
				continue
			}
			reason := fmt.Sprintf("%s changed %s", pullList(added), movedPath(owners, f.files, added, f.member.Primary))
			if err := moved(m, reason, map[string]any{"pull_requests": added}); err != nil {
				return changed, err
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(prior)) {
		f := byID[id]
		if f != nil && f.mergedInto == "" {
			continue
		}
		changed++
		if err := writeMembers(ctx, tx, version, repository, id, nil); err != nil {
			return changed, err
		}
		// A feature merged into another: its area moves to the survivor's.
		survivor := f
		for range 8 {
			if survivor == nil || survivor.mergedInto == "" {
				break
			}
			survivor = byID[survivor.mergedInto]
		}
		from, _ := primaryOf(prior[id])
		if !recording || survivor == nil || survivor.mergedInto != "" || survivor.member.Primary == from {
			continue
		}
		m := areaMove{Feature: id, Title: f.title, From: from, To: survivor.member.Primary}
		if err := moved(m, "merged into "+cmp.Or(survivor.title, survivor.id), map[string]any{"merged_into": survivor.id}); err != nil {
			return changed, err
		}
	}
	if len(followed) > 0 {
		if err := record(ChangeFeaturesFollowed, "", fmt.Sprintf("%s moved to another area after an edit of the map or of the code they share", featureCount(len(followed))),
			map[string]any{"features": followed}); err != nil {
			return changed, err
		}
	}
	if recording {
		return changed, nil
	}
	if state.version != 0 && len(list) > 0 {
		live, placed := 0, 0
		for _, f := range all {
			if f.mergedInto == "" {
				live++
				if f.member.Primary != "" {
					placed++
				}
			}
		}
		if err := record(ChangeRebuild, "", fmt.Sprintf("Changes rebuilt: %d of %s fall into areas by their code", placed, featureCount(live)),
			map[string]any{"version": version, "previous_version": state.version, "features": live, "placed": placed}); err != nil {
			return changed, err
		}
	}
	return changed, setAreaState(ctx, tx, repository, "version_id", version)
}

func featureCount(n int) string {
	if n == 1 {
		return "1 change"
	}
	return fmt.Sprintf("%d changes", n)
}

func pullList(numbers []int) string {
	parts := make([]string, len(numbers))
	for i, n := range numbers {
		parts[i] = fmt.Sprintf("#%d", n)
	}
	return strings.Join(parts, ", ")
}

// movedPath is the area path under which the pull requests added most
// weight to the feature's new area; the heaviest file's folder without one.
func movedPath(owners map[string]string, files []FootprintFile, added []int, area string) string {
	byPath := map[string]float64{}
	for _, f := range files {
		if !slices.ContainsFunc(f.PullRequests, func(n int) bool { return slices.Contains(added, n) }) {
			continue
		}
		key := path.Dir(f.Path)
		if held := areas.Holding(owners, f.Path); held != "" && owners[held] == area {
			key = held
		}
		byPath[key] += f.Weight
	}
	best, weight := "", -1.0
	for _, p := range slices.Sorted(maps.Keys(byPath)) {
		if byPath[p] > weight {
			best, weight = p, byPath[p]
		}
	}
	return best
}

// memberRows are the rows a feature's nested membership is stored as: its
// primary area ("" when none) with the pull requests it was derived from,
// and its secondary areas, by area; each with its rolled share.
func memberRows(f *derivedFeature, nesting areas.Nesting) []memberRow {
	rows := []memberRow{{area: f.member.Primary, share: f.member.Shares[f.member.Primary], primary: true, pulls: orEmpty(f.pulls)}}
	for _, area := range nesting.Secondary(f.member) {
		rows = append(rows, memberRow{area: area, share: f.member.Shares[area], pulls: []int{}})
	}
	slices.SortFunc(rows, func(a, b memberRow) int { return strings.Compare(a.area, b.area) })
	return rows
}

func writeMembers(ctx context.Context, tx *sql.Tx, version int64, repository, feature string, rows []memberRow) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM feature_area_member WHERE version_id=? AND repository=? AND feature_id=?`, version, repository, feature); err != nil {
		return err
	}
	for _, row := range rows {
		pulls, _ := json.Marshal(row.pulls)
		if _, err := tx.ExecContext(ctx, `INSERT INTO feature_area_member(version_id, repository, feature_id, area_id, share, primary_area, pulls_json) VALUES (?,?,?,?,?,?,?)`,
			version, repository, feature, row.area, row.share, row.primary, string(pulls)); err != nil {
			return err
		}
	}
	return nil
}

// areaMembers are the stored membership rows of the version's features,
// by feature, each sorted by area.
func areaMembers(ctx context.Context, q rowsQuerier, version int64, repository string) (map[string][]memberRow, error) {
	type row struct {
		feature string
		memberRow
	}
	rows, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		var pulls string
		if err := rows.Scan(&r.feature, &r.area, &r.share, &r.primary, &pulls); err != nil {
			return r, err
		}
		return r, json.Unmarshal([]byte(pulls), &r.pulls)
	})(q.QueryContext(ctx, `SELECT feature_id, area_id, share, primary_area, pulls_json FROM feature_area_member
WHERE version_id=? AND repository=? ORDER BY feature_id, area_id`, version, repository))
	out := map[string][]memberRow{}
	for _, r := range rows {
		out[r.feature] = append(out[r.feature], r.memberRow)
	}
	return out, err
}
