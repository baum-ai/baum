package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/internal/gitlocal"
)

// The areas' pass (README.md, "Areas"): it follows renamed area paths,
// derives the features' areas, and asks the model for areas when a
// repository has features but none, or later when much of its feature
// work is under no area, one area holds too much of it, or a source has new
// entries (featureareasource.go).

// StageAreas is the ledger stage of the suggestion call.
const StageAreas = "feature_areas"

// The suggestion's choices.
const (
	// AreaVersion is the suggestion prompt.
	AreaVersion = areas.Version
	// AreaUnmappedShare is the share of the feature work in the default
	// branch's tree under no area, strictly more, that asks for a
	// suggestion; AreaLargeShare the share one area may hold, with at least
	// AreaLargeFeatures features in it, before it is split.
	AreaUnmappedShare = 0.1
	AreaLargeShare    = 0.4
	AreaLargeFeatures = 30
	// AreaSuggestEvery is how often a suggestion may run after one
	// succeeded. A failed one, and the one after the first map, wait
	// FeatureBackoff.
	AreaSuggestEvery = 7 * 24 * time.Hour
	// Bounds of the input besides the tree's (areas.TreeDepth and the
	// rest): the product headings, the features and their descriptions.
	AreaProductRunes    = 6000
	AreaFeatures        = 300
	AreaOutputTokens    = 32000
	areaFeatureTextRune = 200
	// areaFirst is the suggestion key of a first map; areaFailed the key
	// after a failed call, which is tried again after FeatureBackoff.
	areaFirst  = "first"
	areaFailed = "failed"
)

// AreasReport says what an areas' pass did.
type AreasReport struct {
	Renamed int `json:"renamed"`
	Gone    int `json:"gone"`
	// Moved is how many features' areas changed.
	Moved     int     `json:"moved"`
	Suggested bool    `json:"suggested"`
	Created   int     `json:"created"`
	Changed   int     `json:"changed"`
	Spent     float64 `json:"spent_usd"`
	// Stopped is why a due suggestion was not made, or failed.
	Stopped string `json:"stopped,omitempty"`
	// Seeded is how many areas the history build's scopes made.
	Seeded int `json:"seeded"`
}

// areaTree is the default branch's layout and which paths are in it.
type areaTree struct {
	layout MapLayout
	has    func(string) bool
}

// Areas runs the areas' pass for the repository's clone in dir.
func (w *FeatureWorker) Areas(ctx context.Context, repository, dir string) (AreasReport, error) {
	var report AreasReport
	s := w.Store
	state, err := readAreaState(ctx, s.db, repository)
	if err != nil {
		return report, err
	}
	list, err := s.FeatureAreas(ctx, repository)
	if err != nil {
		return report, err
	}
	var read *areaTree
	tree := func() (*areaTree, error) {
		if read == nil {
			layout, err := w.Layouts.Read(ctx, dir, repository)
			if err != nil {
				return nil, err
			}
			files := make([]string, len(layout.Files))
			for i, f := range layout.Files {
				files[i] = f.Path
			}
			read = &areaTree{layout: layout, has: areas.Tree(files)}
		}
		return read, nil
	}
	if len(areaOwners(list)) > 0 {
		t, err := tree()
		if err != nil {
			return report, err
		}
		if commit := t.layout.Commit; commit != state.commit && len(t.layout.Files) > 0 {
			checked := true
			if state.commit != "" {
				if report.Renamed, report.Gone, checked, err = w.followRenames(ctx, repository, dir, t.has, state.commit, commit); err != nil {
					return report, err
				}
			}
			if checked {
				if err := setAreaState(ctx, s.db, repository, "commit_sha", commit); err != nil {
					return report, err
				}
			}
		}
	}
	if report.Moved, err = s.RefreshAreaMembers(ctx, repository); err != nil {
		return report, err
	}
	due, err := w.areasDue(ctx, repository, dir, state, list, tree)
	if err != nil {
		return report, err
	}
	if due != nil {
		report.Suggested = true
		if err := w.suggestAreas(ctx, repository, dir, due, &report); err != nil {
			return report, err
		}
	}
	report.Seeded, err = w.seedScopes(ctx, repository, tree)
	return report, err
}

// followRenames checks the active areas' paths against the default
// branch's tree. A path that left the tree between the commit the paths
// were last checked at and now follows git's rename detection when most of
// its renamed files went to one path no area holds: the area takes that
// path too. The old path stays, as the pull requests that built the
// features name it. Without a clear rename the path's new code is under no
// area, for the next suggestion. Each is code's change record. checked is
// false when the changes could not be read, so the paths are checked from
// the same commit again.
func (w *FeatureWorker) followRenames(ctx context.Context, repository, dir string, has func(string) bool, from, to string) (renamed, gone int, checked bool, err error) {
	list, err := w.Store.FeatureAreas(ctx, repository)
	if err != nil {
		return 0, 0, false, err
	}
	missing := slices.ContainsFunc(list, func(a FeatureArea) bool {
		return a.State == AreaActive && slices.ContainsFunc(a.Paths, func(p string) bool { return !has(p) })
	})
	if !missing {
		return 0, 0, true, nil
	}
	changed, ok := w.renames(ctx, dir, repository, from, to)
	if !ok {
		return 0, 0, false, nil
	}
	err = w.Store.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		held := heldBy(byID)
		for _, a := range slices.SortedFunc(maps.Values(byID), func(a, b *FeatureArea) int { return strings.Compare(a.ID, b.ID) }) {
			if a.State != AreaActive {
				continue
			}
			var added []string
			for _, p := range a.Paths {
				left, next := renamedPath(changed, p)
				if has(p) || !left {
					// In the tree, or gone before: already handled.
					continue
				}
				c := AreaChange{Kind: ChangePathGone, Actor: ActorCode, Area: a.ID,
					Reason: fmt.Sprintf("%s left the default branch, with no clear rename", p)}
				detail := map[string]any{"path": p, "from_commit": from, "to_commit": to}
				owner := areas.Owner(held, next)
				switch {
				case next == "" || !has(next):
					gone++
				case owner != "" && (owner != a.ID || held[next] == a.ID):
					c.Reason, detail["to"] = fmt.Sprintf("%s was renamed to %s, which %s holds already", p, next, byID[owner].Name), next
					gone++
				default:
					added, held[next] = append(added, next), a.ID
					c.Kind, c.Reason, detail["to"] = ChangePathRenamed, fmt.Sprintf("%s was renamed to %s", p, next), next
					renamed++
				}
				if err := addChange(ctx, tx, repository, c, detail, w.now()); err != nil {
					return err
				}
			}
			if len(added) > 0 {
				a.Paths = append(a.Paths, added...)
				if err := saveArea(ctx, tx, *a, w.now()); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return renamed, gone, err == nil, err
}

// renames are the files changed between two commits with git's rename
// detection; false when they cannot be read.
func (w *FeatureWorker) renames(ctx context.Context, dir, repository, from, to string) (map[string]gitlocal.ChangedFile, bool) {
	clone, _, err := openClone(ctx, dir, repository)
	if err == nil {
		defer func() { _ = clone.Close() }()
		var changed map[string]gitlocal.ChangedFile
		if changed, err = clone.ChangedFiles(ctx, from, to); err == nil {
			return changed, true
		}
	}
	w.logger().Info("areas: renames not read; the paths are checked again next time", "repository", repository, "error", err)
	return nil, false
}

// renamedPath reads the changes of a path no longer in the tree: left, when
// a file at or under it was removed or renamed in them (so it left the
// tree in this range), and where most of its renamed files went: the path
// that, with each file's remainder below p, names its new path; "" when no
// path holds more than half of them.
func renamedPath(changed map[string]gitlocal.ChangedFile, p string) (left bool, next string) {
	under := func(file string) bool { return file == p || strings.HasPrefix(file, p+"/") }
	votes := map[string]int{}
	total := 0
	for _, c := range changed {
		switch {
		case c.OldPath != "" && under(c.OldPath):
		case c.OldPath == "" && under(c.Path):
			// Gone now, so a deletion.
			left = true
			total++
			continue
		default:
			continue
		}
		left = true
		total++
		rest := strings.TrimPrefix(c.OldPath, p)
		if strings.HasSuffix(c.Path, rest) && len(c.Path) > len(rest) {
			votes[strings.TrimSuffix(c.Path, rest)]++
		}
	}
	for _, candidate := range slices.Sorted(maps.Keys(votes)) {
		if votes[candidate]*2 > total {
			return left, candidate
		}
	}
	return left, ""
}

// areasDue is what a due suggestion is about, with the version's
// footprints and the feature weight of each file, both only of files in
// the default branch's tree; nil when none is due. sourceOnly is one only
// the sources' new entries ask for.
type areasDue struct {
	sources    areaSourceRead
	sourceOnly bool

	first    bool
	key      string
	large    map[string]bool
	unmapped []string
	tree     *areaTree
	version  int64
	stored   map[string][]FootprintFile
	weights  map[string]float64
}

// areasDue reads whether a suggestion is due: the first when the
// repository has feature work in its tree but no area, a later one when
// more than AreaUnmappedShare of that work is under no area, leaving out
// the paths of retired areas and those undone (undoneSourcePaths), or an
// area is large, and what that is about
// changed since the last, or a source has new entries. A failed call, and
// one after a first map, wait FeatureBackoff; one after any other successful
// call AreaSuggestEvery, or FeatureBackoff for the first entries of a source
// never read before. One suggestion is about all that is due then.
func (w *FeatureWorker) areasDue(ctx context.Context, repository, dir string, state areaState, list []FeatureArea, tree func() (*areaTree, error)) (*areasDue, error) {
	s, now := w.Store, w.now()
	none := len(list) == 0
	wait := AreaSuggestEvery
	if state.sources.Last == areaFailed || (state.sources.Last == "" &&
		(state.suggestKey == "" || state.suggestKey == areaFailed || (!none && state.suggestKey == areaFirst))) {
		wait = FeatureBackoff
	}
	since := now.Sub(state.suggestedAt)
	waited := since >= wait
	unread := slices.ContainsFunc(w.AreaSources, func(source AreaSource) bool { return !state.sources.read(source.Kind()) })
	if !waited && (!unread || since < FeatureBackoff) {
		return nil, nil
	}
	version, err := liveVersion(ctx, s.db, repository, false, now)
	if err != nil || version == 0 {
		return nil, err
	}
	stored, err := s.footprints(ctx, version, repository, "")
	if err != nil || len(stored) == 0 {
		return nil, err
	}
	t, err := tree()
	if err != nil {
		return nil, err
	}
	due := &areasDue{key: areaFirst, first: none, large: map[string]bool{}, tree: t, version: version, stored: map[string][]FootprintFile{}, weights: map[string]float64{}}
	for feature, files := range stored {
		for _, f := range files {
			if t.has(f.Path) {
				due.stored[feature] = append(due.stored[feature], f)
				due.weights[f.Path] += f.Weight
			}
		}
	}
	if len(due.weights) == 0 {
		return nil, nil
	}
	if due.sources, err = w.readAreaSources(ctx, repository, dir, state.sources, t, waited); err != nil {
		return nil, err
	}
	if !waited && !due.sources.fresh {
		return nil, nil
	}
	if none {
		return due, nil
	}
	owners, retired := areaOwners(list), map[string]string{}
	for _, a := range list {
		if a.State == AreaRetired {
			for _, p := range a.Paths {
				retired[p] = a.ID
			}
		}
	}
	undone, err := undoneSourcePaths(ctx, s.db, repository)
	if err != nil {
		return nil, err
	}
	for _, p := range undone {
		retired[p] = "undone"
	}
	weights, folders := map[string]float64{}, map[string]float64{}
	var total, unmapped float64
	for file, w := range due.weights {
		area := areas.Owner(owners, file)
		weights[area] += w
		total += w
		if area == "" && areas.Owner(retired, file) == "" {
			unmapped += w
			folders[areas.TopFolder(file)] += w
		}
	}
	type count struct {
		area string
		n    int
	}
	members, err := collect(func(rows *sql.Rows) (count, error) {
		var c count
		return c, rows.Scan(&c.area, &c.n)
	})(s.db.QueryContext(ctx, `SELECT area_id, COUNT(*) FROM feature_area_member WHERE version_id=? AND repository=? AND primary_area=1 GROUP BY area_id`, version, repository))
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, m := range members {
		counts[m.area] = m.n
	}
	var key []string
	if unmapped/total > AreaUnmappedShare {
		for _, folder := range slices.Sorted(maps.Keys(folders)) {
			if folders[folder] >= unmapped*0.05 {
				due.unmapped = append(due.unmapped, folder)
				key = append(key, "unmapped:"+folder)
			}
		}
	}
	for _, area := range slices.Sorted(maps.Keys(weights)) {
		if area != "" && weights[area]/total > AreaLargeShare && counts[area] >= AreaLargeFeatures {
			due.large[area] = true
			key = append(key, "large:"+area)
		}
	}
	due.key = strings.Join(key, "\n")
	if len(key) == 0 || due.key == state.suggestKey {
		if !due.sources.fresh {
			return nil, nil
		}
		due.sourceOnly = true
	}
	return due, nil
}

// suggestAreas makes the suggestion call and applies its reply as the
// model's change. A call that could not be made or failed is reported in
// Stopped; the error is a store or clone failure, or an interruption.
func (w *FeatureWorker) suggestAreas(ctx context.Context, repository, dir string, due *areasDue, report *AreasReport) error {
	s := w.Store
	input, flat, err := w.areaInput(ctx, repository, dir, due)
	if err != nil {
		return err
	}
	request, err := areas.Request(input, AreaOutputTokens)
	if err != nil {
		return err
	}
	r, err := w.newRun(ctx, repository, dir, FeatureOptions{})
	if err != nil {
		return err
	}
	item := due.key
	if due.sourceOnly {
		item = "sources"
	}
	result, callErr := r.calls.complete(ctx, r.opts.Backend, r.opts.Model, Attempt{Repository: repository, Stage: StageAreas, Item: item}, request)
	if result.Cost != nil {
		report.Spent += *result.Cost
	}
	write := context.WithoutCancel(ctx)
	if result.Called || callErr != nil {
		if err := setAreaState(write, s.db, repository, "suggested_at", w.now().UnixMilli()); err != nil {
			return err
		}
	}
	var reply areas.Reply
	if callErr == nil && result.Skip == "" {
		reply, callErr = areas.Parse(result.JSON)
	}
	switch {
	case result.Skip != "":
		report.Stopped = result.Skip
		return callErr
	case callErr != nil && ctx.Err() != nil:
		return ctx.Err()
	case callErr != nil:
		report.Stopped = "areas_failed: " + failureReason(callErr)
		if err := s.inTx(write, func(tx *sql.Tx) error { return due.settle(write, tx, repository, areaFailed) }); err != nil {
			return err
		}
		w.logger().Warn("areas: suggestion failed", "repository", repository, "error", callErr)
		return nil
	}
	plan := areaPlan{has: due.tree.has, weight: areas.WeightAt(due.weights), flat: flat, large: due.large, version: due.version,
		sources: due.sources.entries, sourceOnly: due.sourceOnly,
		who: AreaChange{Actor: ActorModel, PromptVersion: AreaVersion, Model: result.Model}, now: w.now()}
	return s.areaEdit(write, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		created, changed, err := plan.apply(write, tx, repository, byID, reply)
		if err != nil {
			return err
		}
		report.Created, report.Changed = created, changed
		if due.first {
			// The first map's paths hold at the commit it was read at, which
			// later renames are followed from.
			if err := setAreaState(write, tx, repository, "commit_sha", due.tree.layout.Commit); err != nil {
				return err
			}
		}
		return due.settle(write, tx, repository, due.key)
	})
}

// settle writes how the suggestion ended: key, its own or areaFailed, as the
// suggestion key, or, for one only sources asked for, in the sources' state,
// so what the last one about the map was about stays; and, unless it failed,
// the entries sent as seen. The sources' state is read again, as another
// daemon may have written it during the call.
func (due *areasDue) settle(ctx context.Context, tx *sql.Tx, repository, key string) error {
	state, err := readAreaState(ctx, tx, repository)
	if err != nil {
		return err
	}
	after := state.sources
	if key != areaFailed {
		after = due.sources.mark(after)
	}
	after.Last = ""
	if due.sourceOnly {
		after.Last = areaSourcesDone
		if key == areaFailed {
			after.Last = areaFailed
		}
	} else if err := setAreaState(ctx, tx, repository, "suggest_key", key); err != nil {
		return err
	}
	return saveAreaSources(ctx, tx, repository, state.sources, after)
}

// areaPlan is what a reply is applied with: which paths are in the tree,
// the feature weight at each, the flat folders whose files the input
// listed, the large areas, the feature version memberships are derived
// for, the source entries sent, whether only those asked for it, and who
// the change is by.
type areaPlan struct {
	sources    []areas.SourceEntry
	sourceOnly bool

	has     func(string) bool
	weight  map[string]float64
	flat    map[string]bool
	large   map[string]bool
	version int64
	who     AreaChange
	now     time.Time
}

// apply applies a reply as the model's change: new areas, and paths added
// to existing ones, each recorded. Left out are paths not in the tree; code
// of another area, unless that area is large and a person did not pin its
// paths; a path at or above a flat folder whose files the reply gives to
// another area, which would be a catch-all; a new area without feature
// work, or that no feature would be in once the reply applies, its paths
// then free for the reply's other areas; and a new area named as a retired
// one. A new area named as an active one, in any case, adds its paths to
// that one. A path the area holds through a folder above it is left out.
// Existing areas are never renamed, described again, moved or retired; a
// large one's paths may move to others.
//
// An area keeps the source entries its reply names that were sent. A path
// held back (heldBack) is left out; it is from sources when its area names
// such an entry or only sources asked for the suggestion, whose records then
// have sources, even none.
//
// A new area sits where the reply says (README.md, "Nesting"): in an
// active area or a new one of the reply, else, for a parent unknown or in a
// loop of parents, at the top level; under a new parent left out, in that
// one's parent. A new top-level area whose code all comes from one large
// area sits in it. An area, new or existing, may take code strictly below
// the paths of an area above it, even pinned ones, which keep their paths.
func (p areaPlan) apply(ctx context.Context, tx *sql.Tx, repository string, byID map[string]*FeatureArea, reply areas.Reply) (created, changed int, err error) {
	holder := heldBy(byID)
	retired := map[string]bool{}
	for _, a := range byID {
		if a.State == AreaRetired {
			retired[strings.ToLower(a.Name)] = true
		}
	}
	record := func(kind, area, reason string, detail any) error {
		c := p.who
		c.Kind, c.Area, c.Reason = kind, area, reason
		return addChange(ctx, tx, repository, c, detail, p.now)
	}
	done, err := madeAreas(ctx, tx, repository)
	if err != nil {
		return 0, 0, err
	}
	held, err := heldBack(ctx, tx, repository, done, byID)
	if err != nil {
		return 0, 0, err
	}
	// sources are the entries each area of the reply names that were sent.
	sources := make([][]string, len(reply.Areas))
	for i, suggested := range reply.Areas {
		for _, e := range p.sources {
			if slices.Contains(suggested.Sources, e.ID) {
				sources[i] = append(sources[i], e.ID)
			}
		}
	}
	// targetOf is the existing area a suggestion changes: by its id, else
	// the active one named as it.
	targetOf := func(suggested areas.Suggested) *FeatureArea {
		if target := byID[suggested.ID]; target != nil {
			return target
		}
		return activeNamed(byID, suggested.Name, "")
	}
	// The new areas' ids, so membership is read as it will be; new areas
	// named alike are one.
	ids := make([]string, len(reply.Areas))
	named := map[string]string{}
	for i, suggested := range reply.Areas {
		if target := targetOf(suggested); target != nil {
			ids[i] = target.ID
		} else if id, ok := named[strings.ToLower(suggested.Name)]; ok {
			ids[i] = id
		} else {
			ids[i] = newAreaID()
			named[strings.ToLower(suggested.Name)] = ids[i]
		}
	}
	proposed := p.proposedParents(byID, reply, ids, targetOf)
	// tree is the nesting the reply proposes, read for the code a new area
	// may take from an area above it.
	tree := nestingOf(byID)
	maps.Copy(tree, proposed)
	// plan is the reply's areas as they would apply, but those in skip.
	plan := func(skip map[int]bool) []areaPlanned {
		// splitBy are the reply's areas given code below each flat folder.
		splitBy := map[string]map[int]bool{}
		for i, suggested := range reply.Areas {
			if skip[i] {
				continue
			}
			for _, q := range suggested.Paths {
				for f := path.Dir(q); f != "."; f = path.Dir(f) {
					if p.flat[f] {
						if splitBy[f] == nil {
							splitBy[f] = map[int]bool{}
						}
						splitBy[f][i] = true
					}
				}
			}
		}
		catchAll := func(q string, i int) bool {
			for f, by := range splitBy {
				if f == q || strings.HasPrefix(f, q+"/") {
					for j := range by {
						if j != i {
							return true
						}
					}
				}
			}
			return false
		}
		claimed := map[string]bool{}
		var plans []areaPlanned
		for i, suggested := range reply.Areas {
			target := targetOf(suggested)
			if skip[i] {
				continue
			}
			if (target != nil && target.State != AreaActive) || (target == nil && retired[strings.ToLower(suggested.Name)]) {
				continue
			}
			var add []string
			taken := map[string][]string{}
			for _, q := range suggested.Paths {
				if claimed[q] || !p.has(q) || catchAll(q, i) || held(q, p.sourceOnly || len(sources[i]) > 0) {
					continue
				}
				if owner := areas.Owner(holder, q); owner != "" && (target == nil || owner != target.ID) {
					below := holder[q] != owner && tree.Within(ids[i], owner)
					if !below && (byID[owner].pinned(PinPaths) || !p.large[owner]) {
						continue
					}
					if !below && holder[q] == owner {
						taken[owner] = append(taken[owner], q)
					}
				}
				if target == nil || !slices.Contains(target.Paths, q) {
					add = append(add, q)
				}
			}
			// A path the area holds already, through a folder above it of its
			// own or of this reply, is left out.
			self, mine := ids[i], maps.Clone(holder)
			for _, q := range add {
				mine[q] = self
			}
			add = slices.DeleteFunc(add, func(q string) bool { return areas.Owner(mine, path.Dir(q)) == self })
			weight := 0.0
			for _, q := range add {
				weight += p.weight[q]
			}
			if len(add) == 0 || (target == nil && weight == 0) {
				continue
			}
			for _, q := range add {
				claimed[q] = true
			}
			plans = append(plans, areaPlanned{index: i, id: ids[i], suggested: suggested, target: target, add: add, taken: taken})
		}
		return plans
	}
	basis, err := readMemberBasis(ctx, tx, p.version, repository)
	if err != nil {
		return 0, 0, err
	}
	// A new area no feature would be in is left out, and the reply read
	// again without it: its paths may go to another of its areas, and
	// another may then be left empty.
	skip := map[int]bool{}
	plans := plan(skip)
	for {
		empty := homeless(basis, holder, plans)
		if len(empty) == 0 {
			break
		}
		for _, i := range empty {
			skip[i] = true
		}
		plans = plan(skip)
	}
	parents := p.parents(holder, plans, proposed)
	lost := map[string][]string{}
	for _, planned := range plans {
		suggested, target, add, from := planned.suggested, planned.target, planned.add, sources[planned.index]
		detail := map[string]any{}
		if p.sourceOnly || len(from) > 0 {
			detail["sources"] = orEmpty(from)
		}
		for owner, paths := range planned.taken {
			lost[owner] = append(lost[owner], paths...)
		}
		if target == nil {
			// Created by an earlier area of the reply named alike.
			target = byID[planned.id]
		}
		if target == nil {
			a := FeatureArea{ID: planned.id, Repository: repository, Name: suggested.Name, Description: suggested.Description, Paths: add, State: AreaActive,
				ParentID: parents[planned.id], Sources: from}
			byID[a.ID] = &a
			created++
			if err := saveArea(ctx, tx, a, p.now); err != nil {
				return created, changed, err
			}
			detail["name"], detail["description"], detail["paths"], detail["parent"] = a.Name, a.Description, a.Paths, a.ParentID
			if err := record(ChangeCreate, a.ID, cmp.Or(suggested.Reason, "Suggested "+a.Name), detail); err != nil {
				return created, changed, err
			}
			continue
		}
		target.Paths = append(target.Paths, add...)
		for _, id := range from {
			if !slices.Contains(target.Sources, id) {
				target.Sources = append(target.Sources, id)
			}
		}
		detail["added"] = add
		changed++
		if err := saveArea(ctx, tx, *target, p.now); err != nil {
			return created, changed, err
		}
		if err := record(ChangePaths, target.ID, cmp.Or(suggested.Reason, "Added paths to "+target.Name), detail); err != nil {
			return created, changed, err
		}
	}
	for id, paths := range lost {
		byID[id].Paths = slices.DeleteFunc(byID[id].Paths, func(q string) bool { return slices.Contains(paths, q) })
	}
	// Where each path taken went, for an undo: an area that left it out, its
	// own folder above holding it, may have lost it to one with a closer
	// folder. One only the area itself would hold then, it keeps.
	holders := heldBy(byID)
	for _, id := range slices.Sorted(maps.Keys(lost)) {
		a, to := byID[id], map[string]string{}
		var removed []string
		for _, q := range lost[id] {
			if owner := areas.Owner(holders, q); owner != id {
				removed, to[q] = append(removed, q), owner
			} else {
				a.Paths = append(a.Paths, q)
			}
		}
		if len(removed) == 0 {
			continue
		}
		changed++
		if err := saveArea(ctx, tx, *a, p.now); err != nil {
			return created, changed, err
		}
		if err := record(ChangeSplit, id, fmt.Sprintf("Split %s: it held too much of the code", a.Name), map[string]any{"removed": removed, "to": to}); err != nil {
			return created, changed, err
		}
	}
	return created, changed, nil
}

// proposedParents are the parents the reply proposes for its new areas, by
// their ids: an active area by its id, or an area of the reply, else an
// active one, by its name, in any case; "" for one unknown, not active, or
// in a loop of parents.
// New areas named alike take the first's parent.
func (p areaPlan) proposedParents(byID map[string]*FeatureArea, reply areas.Reply, ids []string, targetOf func(areas.Suggested) *FeatureArea) map[string]string {
	resolve := func(parent string) string {
		if parent == "" {
			return ""
		}
		id := ""
		if byID[parent] != nil {
			id = parent
		} else if j := slices.IndexFunc(reply.Areas, func(s areas.Suggested) bool { return strings.EqualFold(s.Name, parent) }); j >= 0 {
			id = ids[j]
		} else if a := activeNamed(byID, parent, ""); a != nil {
			id = a.ID
		}
		if a := byID[id]; a != nil && a.State != AreaActive {
			return ""
		}
		return id
	}
	proposed := map[string]string{}
	for i, suggested := range reply.Areas {
		if _, seen := proposed[ids[i]]; !seen && targetOf(suggested) == nil {
			proposed[ids[i]] = resolve(suggested.Parent)
		}
	}
	// Only new areas can make a loop: an existing one never sits in a new
	// one. Each area in a loop goes to the top level.
	var looped []string
	for id := range proposed {
		parent := proposed[id]
		for range len(proposed) {
			if _, isNew := proposed[parent]; parent == id || !isNew {
				break
			}
			parent = proposed[parent]
		}
		if parent == id {
			looped = append(looped, id)
		}
	}
	for _, id := range looped {
		proposed[id] = ""
	}
	return proposed
}

// parents are where the planned new areas sit, by id: the proposed parent,
// up past new areas left out; for a top-level one whose paths all come from
// one large area, that area.
func (p areaPlan) parents(holder map[string]string, plans []areaPlanned, proposed map[string]string) map[string]string {
	kept := map[string]bool{}
	for _, planned := range plans {
		if planned.target == nil {
			kept[planned.id] = true
		}
	}
	out := map[string]string{}
	for _, planned := range plans {
		if planned.target != nil {
			continue
		}
		parent := proposed[planned.id]
		for {
			if _, isNew := proposed[parent]; !isNew || kept[parent] {
				break
			}
			parent = proposed[parent]
		}
		if parent == "" {
			from := map[string]bool{}
			for _, q := range planned.add {
				from[areas.Owner(holder, q)] = true
			}
			if len(from) == 1 {
				for large := range from {
					if p.large[large] {
						parent = large
					}
				}
			}
		}
		out[planned.id] = parent
	}
	return out
}

// areaPlanned is a reply's area as it would apply: its index in the reply,
// its id, the existing area it changes (nil for a new one), the paths it
// adds and those it takes from large areas, by area.
type areaPlanned struct {
	index     int
	id        string
	suggested areas.Suggested
	target    *FeatureArea
	add       []string
	taken     map[string][]string
}

// homeless are the reply indices of the planned new areas no feature would
// be in once the plans apply, read as membership reads it.
func homeless(basis memberBasis, holder map[string]string, plans []areaPlanned) []int {
	owners := maps.Clone(holder)
	for _, planned := range plans {
		for _, q := range planned.add {
			owners[q] = planned.id
		}
	}
	homes := map[string]bool{}
	for _, m := range basis.members(owners, nil) {
		homes[m.Primary] = true
	}
	var out []int
	for _, planned := range plans {
		if planned.target == nil && !homes[planned.id] {
			out = append(out, planned.index)
		}
	}
	return out
}

// areaInput is the suggestion's input and the flat folders whose files it
// lists.
func (w *FeatureWorker) areaInput(ctx context.Context, repository, dir string, due *areasDue) (areas.Input, map[string]bool, error) {
	s := w.Store
	in := areas.Input{Features: []areas.Feature{}, Areas: []areas.Area{}, Unmapped: due.unmapped, Sources: due.sources.entries}
	layout := due.tree.layout
	var code []areas.CodeFile
	readmes := map[string]string{}
	for _, f := range layout.Files {
		folder, base := path.Split(f.Path)
		if strings.EqualFold(base, "README.md") {
			readmes[cmp.Or(strings.TrimSuffix(folder, "/"), ".")] = f.Path
		}
		if counted(f.Path) {
			code = append(code, areas.CodeFile{Path: f.Path, Lines: f.Lines})
		}
	}
	clone, _, err := openClone(ctx, dir, repository)
	if err != nil {
		return in, nil, err
	}
	defer func() { _ = clone.Close() }()
	blob := func(p string) string {
		data, err := clone.Blob(ctx, layout.Commit, p)
		if err != nil {
			return ""
		}
		return string(data)
	}
	readme := func(folder string) string {
		if p, ok := readmes[folder]; ok {
			return areas.Opening(blob(p), areas.ReadmeRunes)
		}
		return ""
	}
	list, err := s.FeatureAreas(ctx, repository)
	if err != nil {
		return in, nil, err
	}
	owners := areaOwners(list)
	folders, files, flat := areas.Layout(code, due.weights, readme, func(file string) bool { return areas.Owner(owners, file) != "" })
	in.Folders, in.Files = orEmpty(folders), files
	if p, ok := readmes["."]; ok {
		in.Readme = areas.Opening(blob(p), areas.ReadmeRunes*3)
	}
	in.Product = areas.Headings(blob("PRODUCT.md"), AreaProductRunes)
	if in.Features, err = s.areaFeatures(ctx, due.version, repository, due.stored); err != nil {
		return in, nil, err
	}
	nesting := areaNesting(list)
	for _, a := range list {
		if a.State == AreaActive {
			in.Areas = append(in.Areas, areas.Area{ID: a.ID, Parent: nesting[a.ID], Name: a.Name, Description: a.Description, Boundaries: a.Boundaries,
				Paths: a.Paths, Pinned: a.Pinned, Large: due.large[a.ID]})
		} else {
			in.Retired = append(in.Retired, areas.Retired{Name: a.Name, Paths: a.Paths})
		}
	}
	return in, flat, nil
}

// areaFeatures are the version's features as the suggestion sees it,
// heaviest first: each with its three heaviest folders, hub files weighing
// less, and its Linear projects.
func (s *Store) areaFeatures(ctx context.Context, version int64, repository string, stored map[string][]FootprintFile) ([]areas.Feature, error) {
	type row struct {
		id, title, description string
		weight                 float64
	}
	rows, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		var title, description sql.NullString
		err := rows.Scan(&r.id, &title, &description)
		r.title, r.description = title.String, description.String
		return r, err
	})(s.db.QueryContext(ctx, `SELECT id, title, description FROM feature WHERE version_id=? AND repository=? AND merged_into IS NULL`, version, repository))
	if err != nil {
		return nil, err
	}
	projects, err := collect(func(rows *sql.Rows) ([2]string, error) {
		var pair [2]string
		return pair, rows.Scan(&pair[0], &pair[1])
	})(s.db.QueryContext(ctx, `SELECT DISTINCT fp.feature_id, lp.name FROM feature_pull fp
JOIN pull_request_issue i ON i.repository=fp.repository AND i.number=fp.number
JOIN linear_project lp ON lp.id=i.project_id
WHERE fp.version_id=? AND fp.repository=? ORDER BY lp.name`, version, repository))
	if err != nil {
		return nil, err
	}
	byFeature := map[string][]string{}
	for _, p := range projects {
		byFeature[p[0]] = append(byFeature[p[0]], p[1])
	}
	for i := range rows {
		for _, f := range stored[rows[i].id] {
			rows[i].weight += f.Weight
		}
	}
	rows = slices.DeleteFunc(rows, func(r row) bool { return r.weight == 0 || r.title == "" })
	slices.SortFunc(rows, func(a, b row) int { return cmp.Or(cmp.Compare(b.weight, a.weight), strings.Compare(a.id, b.id)) })
	// Its folders as membership weighs them: hub files most features touch
	// count less.
	weighed := map[string][]areas.Weighed{}
	for id, files := range stored {
		for _, f := range files {
			weighed[id] = append(weighed[id], areas.Weighed{Path: f.Path, Weight: f.Weight})
		}
	}
	distinctive := areas.Distinctive(weighed)
	out := []areas.Feature{}
	for _, r := range rows[:min(len(rows), AreaFeatures)] {
		folders := map[string]float64{}
		for _, f := range distinctive[r.id] {
			folders[path.Dir(f.Path)] += f.Weight
		}
		top := slices.SortedFunc(maps.Keys(folders), func(a, b string) int { return cmp.Or(cmp.Compare(folders[b], folders[a]), strings.Compare(a, b)) })
		out = append(out, areas.Feature{Title: r.title, Description: areas.Shorten(r.description, areaFeatureTextRune), Folders: top[:min(3, len(top))], Projects: byFeature[r.id]})
	}
	return out, nil
}
