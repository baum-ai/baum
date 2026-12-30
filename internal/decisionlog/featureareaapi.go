package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/baum-ai/baum/features/areas"
)

// The areas' routes (README.md, "Timeline API"): the areas with their
// features and the code under no area, the change records, and people's
// edits.

// AreaFeature is a feature of an area and the share of its footprint
// weight the area holds. SetByPerson is whether a person set the area,
// its primary one, rather than its code.
type AreaFeature struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Share       float64 `json:"share"`
	SetByPerson bool    `json:"area_set_by_person"`
}

// AreaView is an active area with the feature weight its paths hold, the
// features whose primary area it is and those it is a secondary area of,
// each by share, and its paths the branch viewed lacks. TreeCount, the
// features homed at or below it, and TreeWeight, the weight at or below
// it, roll up the nesting; Depth is how deep it sits, 0 at the top, and
// ParentID is as the nesting reads it (areaNesting).
type AreaView struct {
	FeatureArea
	Weight     float64       `json:"weight"`
	TreeWeight float64       `json:"tree_weight"`
	TreeCount  int           `json:"tree_count"`
	Depth      int           `json:"depth"`
	Features   []AreaFeature `json:"features"`
	Secondary  []AreaFeature `json:"secondary"`
	Elsewhere  []AreaPath    `json:"elsewhere"`
}

// AreaFolder is a folder of feature work under no area.
type AreaFolder struct {
	Path   string  `json:"path"`
	Weight float64 `json:"weight"`
}

// UnmappedView is the feature work under no area: its weight and share of
// all, the features in no area, and the folders holding it, heaviest
// first, at most AreaUnmappedFolders.
type UnmappedView struct {
	Weight   float64       `json:"weight"`
	Share    float64       `json:"share"`
	Features []AreaFeature `json:"features"`
	Folders  []AreaFolder  `json:"folders"`
}

// AreasView answers GET /areas, viewed from a branch (Branch, "" for the
// default branch): the feature work under no area that the branch holds
// (Unmapped), and apart from it that the branch lacks, only on other
// branches (NotOnBranch), with the branches to view from.
type AreasView struct {
	Repository    string        `json:"repository"`
	Areas         []AreaView    `json:"areas"`
	Retired       []FeatureArea `json:"retired"`
	Unmapped      UnmappedView  `json:"unmapped"`
	NotOnBranch   UnmappedView  `json:"not_on_branch"`
	DefaultBranch string        `json:"default_branch"`
	Branch        string        `json:"branch"`
	Branches      []AreaBranch  `json:"branches"`
}

// AreaUnmappedFolders bounds the folders the unmapped view lists.
const AreaUnmappedFolders = 50

// AreasView is the repository's areas for its current version, with the
// paths on the branch viewed (has) and on other branches (elsewhere); both
// nil when not known, which holds all. Features are filed in areas by
// their files whatever the branch. Work under no area that the branch
// lacks and another branch holds is apart; work no branch holds, such as
// files since deleted, is in neither. A feature under no area with none of
// its files on the branch and one on another is apart.
func (s *Store) AreasView(ctx context.Context, repository string, has, elsewhere func(string) bool) (AreasView, error) {
	view := AreasView{Repository: repository, Areas: []AreaView{}, Retired: []FeatureArea{},
		Unmapped:    UnmappedView{Features: []AreaFeature{}, Folders: []AreaFolder{}},
		NotOnBranch: UnmappedView{Features: []AreaFeature{}, Folders: []AreaFolder{}}, Branches: []AreaBranch{}}
	on := func(p string) bool { return has == nil || has(p) }
	other := func(p string) bool { return elsewhere != nil && elsewhere(p) }
	list, err := s.FeatureAreas(ctx, repository)
	if err != nil {
		return view, err
	}
	byID := map[string]*AreaView{}
	nesting := areaNesting(list)
	for _, a := range list {
		if a.State != AreaActive {
			view.Retired = append(view.Retired, a)
			continue
		}
		a.ParentID = nesting[a.ID]
		view.Areas = append(view.Areas, AreaView{FeatureArea: a, Depth: len(nesting.Ancestors(a.ID)),
			Features: []AreaFeature{}, Secondary: []AreaFeature{}, Elsewhere: []AreaPath{}})
	}
	// In pre-order, siblings by name as listed.
	view.Areas = preOrder(view.Areas, func(a AreaView) string { return a.ID }, nesting, func(AreaView, AreaView) int { return 0 })
	for i := range view.Areas {
		byID[view.Areas[i].ID] = &view.Areas[i]
	}
	version, err := liveVersion(ctx, s.db, repository, false, s.now())
	if err != nil || version == 0 {
		return view, err
	}
	stored, err := s.footprints(ctx, version, repository, "")
	if err != nil {
		return view, err
	}
	owners := areaOwners(list)
	folders, apart := map[string]float64{}, map[string]float64{}
	var total float64
	for _, files := range stored {
		for _, f := range files {
			total += f.Weight
			switch a := byID[areas.Owner(owners, f.Path)]; {
			case a != nil:
				a.Weight += f.Weight
			case on(f.Path):
				view.Unmapped.Weight += f.Weight
				folders[path.Dir(f.Path)] += f.Weight
			case other(f.Path):
				view.NotOnBranch.Weight += f.Weight
				apart[path.Dir(f.Path)] += f.Weight
			}
		}
	}
	for _, u := range []struct {
		view    *UnmappedView
		folders map[string]float64
	}{{&view.Unmapped, folders}, {&view.NotOnBranch, apart}} {
		if total > 0 {
			u.view.Share = u.view.Weight / total
		}
		for _, p := range slices.SortedFunc(maps.Keys(u.folders), func(a, b string) int { return cmp.Or(cmp.Compare(u.folders[b], u.folders[a]), strings.Compare(a, b)) }) {
			if len(u.view.Folders) == AreaUnmappedFolders {
				break
			}
			u.view.Folders = append(u.view.Folders, AreaFolder{Path: p, Weight: u.folders[p]})
		}
	}
	// A feature is apart when none of its files is on the branch and one is
	// on another.
	apartFrom := func(feature string) bool {
		files := stored[feature]
		return !slices.ContainsFunc(files, func(f FootprintFile) bool { return on(f.Path) }) &&
			slices.ContainsFunc(files, func(f FootprintFile) bool { return other(f.Path) })
	}
	type member struct {
		AreaFeature
		area    string
		primary bool
	}
	standing := standingArea(list)
	members, err := collect(func(rows *sql.Rows) (member, error) {
		var m member
		var title sql.NullString
		var override string
		err := rows.Scan(&m.ID, &title, &m.area, &m.Share, &m.primary, &override)
		m.Title = title.String
		m.SetByPerson = m.primary && standing(override) != ""
		return m, err
	})(s.db.QueryContext(ctx, `SELECT m.feature_id, f.title, m.area_id, m.share, m.primary_area, f.area_override FROM feature_area_member m
JOIN feature f ON f.id=m.feature_id AND f.merged_into IS NULL
WHERE m.version_id=? AND m.repository=? ORDER BY m.share DESC, m.feature_id`, version, repository))
	if err != nil {
		return view, err
	}
	for _, m := range members {
		a := byID[m.area]
		switch {
		case a == nil && m.primary && apartFrom(m.ID):
			view.NotOnBranch.Features = append(view.NotOnBranch.Features, m.AreaFeature)
		case a == nil && m.primary:
			view.Unmapped.Features = append(view.Unmapped.Features, m.AreaFeature)
		case a == nil:
		case m.primary:
			a.Features = append(a.Features, m.AreaFeature)
		default:
			a.Secondary = append(a.Secondary, m.AreaFeature)
		}
	}
	for _, a := range view.Areas {
		for _, id := range append([]string{a.ID}, nesting.Ancestors(a.ID)...) {
			byID[id].TreeWeight += a.Weight
			byID[id].TreeCount += len(a.Features)
		}
	}
	return view, nil
}

// AreaGroup is one heading of the area tree: an area's features
// (AreaID), those of a repository with areas under none of them (AreaID ""),
// those under none with no code on the branch viewed (NotOnBranch), or
// every feature of a repository without areas; with how many the list's
// filters keep, and the first of them. An area's group has its parent and
// depth in the nesting, and Total, the features the filters keep at or
// below it; Count and Features are its own.
type AreaGroup struct {
	Repository  string            `json:"repository"`
	AreaID      string            `json:"area_id,omitempty"`
	ParentID    string            `json:"parent_id,omitempty"`
	Depth       int               `json:"depth"`
	NotOnBranch bool              `json:"not_on_branch,omitempty"`
	Count       int               `json:"count"`
	Total       int               `json:"total"`
	Features    []timelineFeature `json:"features"`
}

// key is how the tree names the group: its area, or "none:" or "pending:"
// with its repository.
func (g AreaGroup) key() string {
	switch {
	case g.AreaID != "":
		return g.AreaID
	case g.NotOnBranch:
		return "pending:" + g.Repository
	}
	return "none:" + g.Repository
}

// AreaGroupMax bounds the features an opened group lists.
const AreaGroupMax = TimelineMaxPage

// areaGroups is the list's features, under its filters and sort, grouped
// by their primary area: each repository's areas in pre-order, siblings
// by the features at or below them, most first (heaviest first on a tie),
// whatever the filters keep, so the order holds while a search is typed;
// then its features under no area, then
// those under none with no code on the branch viewed. per bounds each
// group's features, AreaGroupMax for each time a group is opened; byShare
// orders an area's features by the share of their code it holds.
func (t *Timeline) areaGroups(ctx context.Context, repositories []string, q url.Values, per int, opened []string, byShare bool, branch string) ([]AreaGroup, error) {
	listed, err := t.listed(ctx, repositories, q)
	if err != nil {
		return nil, err
	}
	if _, err := t.directory(&listed, q); err != nil {
		return nil, err
	}
	if statuses := multi(q, "status"); len(statuses) > 0 {
		listed = slices.DeleteFunc(listed, func(f *snapshotFeature) bool { return !slices.Contains(statuses, string(f.row.Status)) })
	}
	type home struct {
		group int
		share float64
	}
	homes := map[string]home{}
	groups := []AreaGroup{}
	rest := map[string]int{}
	// above are the groups of each area group's ancestors.
	above := map[int][]int{}
	for _, repository := range repositories {
		view, err := t.areasView(ctx, repository, branch)
		if err != nil {
			return nil, err
		}
		active := make([]FeatureArea, len(view.Areas))
		for i, a := range view.Areas {
			active[i] = a.FeatureArea
		}
		nesting := areaNesting(active)
		view.Areas = preOrder(view.Areas, func(a AreaView) string { return a.ID }, nesting, func(a, b AreaView) int {
			return cmp.Or(cmp.Compare(b.TreeCount, a.TreeCount), cmp.Compare(b.TreeWeight, a.TreeWeight))
		})
		at := map[string]int{}
		for _, a := range view.Areas {
			for _, f := range a.Features {
				homes[f.ID] = home{len(groups), f.Share}
			}
			at[a.ID] = len(groups)
			for _, id := range nesting.Ancestors(a.ID) {
				above[len(groups)] = append(above[len(groups)], at[id])
			}
			groups = append(groups, AreaGroup{Repository: repository, AreaID: a.ID, ParentID: nesting[a.ID], Depth: a.Depth})
		}
		rest[repository] = len(groups)
		groups = append(groups, AreaGroup{Repository: repository})
		if len(view.NotOnBranch.Features) > 0 {
			for _, f := range view.NotOnBranch.Features {
				homes[f.ID] = home{len(groups), 0}
			}
			groups = append(groups, AreaGroup{Repository: repository, NotOnBranch: true})
		}
	}
	// Each time a group is named in opened lists AreaGroupMax more of it.
	shown := map[string]int{}
	for _, key := range opened {
		shown[key]++
	}
	members := make([][]*snapshotFeature, len(groups))
	for _, f := range listed {
		at, ok := homes[f.row.ID]
		if !ok {
			if f.row.Repository == nil {
				continue
			}
			if at.group, ok = rest[f.row.Repository.FullName]; !ok {
				continue
			}
		}
		members[at.group] = append(members[at.group], f)
	}
	for i := range groups {
		in := members[i]
		if byShare {
			slices.SortStableFunc(in, func(a, b *snapshotFeature) int { return cmp.Compare(homes[b.row.ID].share, homes[a.row.ID].share) })
		}
		limit := per
		if n := shown[groups[i].key()]; n > 0 {
			limit = n * AreaGroupMax
		}
		groups[i].Count = len(in)
		groups[i].Total += len(in)
		for _, j := range above[i] {
			groups[j].Total += len(in)
		}
		groups[i].Features = []timelineFeature{}
		for _, f := range in[:min(limit, len(in))] {
			groups[i].Features = append(groups[i].Features, f.row)
		}
	}
	return groups, nil
}

// areaRoutes adds the areas' routes.
func (t *Timeline) areaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/timeline/areas", func(w http.ResponseWriter, r *http.Request) {
		repository, err := t.allowed(r.Context(), r.URL.Query().Get("repository"))
		if err != nil {
			timelineError(w, err)
			return
		}
		view, err := t.areasView(r.Context(), repository, r.URL.Query().Get("branch"))
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, view)
	})
	mux.HandleFunc("GET /api/timeline/areas/features", func(w http.ResponseWriter, r *http.Request) {
		repositories, _, ok := t.listQuery(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		byShare := q.Get("sort") == "share"
		if byShare {
			q.Del("sort")
		}
		branch := q.Get("branch")
		q.Del("branch")
		per := 5
		if raw := q.Get("per"); raw != "" {
			var err error
			if per, err = strconv.Atoi(raw); err != nil || per < 1 || per > AreaGroupMax {
				http.Error(w, "invalid per", http.StatusBadRequest)
				return
			}
		}
		groups, err := t.areaGroups(r.Context(), repositories, q, per, multi(q, "open"), byShare, branch)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, map[string]any{"groups": groups})
	})
	mux.HandleFunc("GET /api/timeline/areas/changes", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		repository, err := t.allowed(r.Context(), q.Get("repository"))
		if err != nil {
			timelineError(w, err)
			return
		}
		limit := 100
		if raw := q.Get("limit"); raw != "" {
			if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > 500 {
				http.Error(w, "invalid limit", http.StatusBadRequest)
				return
			}
		}
		filter := q.Get("filter")
		if filter != "" && filter != ChangeFilterNew && filter != ChangeFilterUnsure {
			http.Error(w, "invalid filter", http.StatusBadRequest)
			return
		}
		changes, err := t.Store.AreaChanges(r.Context(), repository, q.Get("before"), filter, limit)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, map[string]any{"changes": changes})
	})
	mux.HandleFunc("POST /api/timeline/areas/changes/{id}/respond", func(w http.ResponseWriter, r *http.Request) {
		var body Response
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		ctx, id := r.Context(), r.PathValue("id")
		repository, err := t.Store.ChangeRepository(ctx, id)
		if err == nil {
			_, err = t.allowed(ctx, repository)
		}
		if errors.Is(err, errTimelineRepository) {
			err = ErrChangeNotFound
		}
		if err != nil {
			areaError(w, err)
			return
		}
		retry, err := t.Store.Respond(ctx, id, t.personLogin(ctx), body)
		if err != nil {
			areaError(w, err)
			return
		}
		if body.Action != ResponseKeep {
			// The feature worker places them on its next pass when this fails.
			if err := t.Store.placeAnswered(ctx, repository, id); err != nil {
				slog.Warn("timeline: decisions not placed in features", "repository", repository, "error", err)
			}
		}
		if t.Changed != nil {
			t.Changed()
		}
		if retry && t.Wake != nil {
			t.Wake()
		}
		// The response is made: a record that cannot be read back is null.
		var change *AreaChange
		if c, err := t.Store.AreaChange(ctx, id); err == nil {
			change = &c
		}
		writeTimeline(w, map[string]any{"change": change})
	})
	mux.HandleFunc("PATCH /api/timeline/features/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body FeatureEdit
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		ctx := r.Context()
		resolved, err := t.Store.ResolveFeature(ctx, r.PathValue("id"))
		if err == nil && !resolved.Archived {
			_, err = t.allowed(ctx, resolved.Repository)
		}
		if err != nil || resolved.Archived {
			http.NotFound(w, nil)
			return
		}
		edited, err := t.Store.EditFeature(ctx, resolved.ID, t.personLogin(ctx), body)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, nil)
			return
		}
		if err != nil {
			areaError(w, err)
			return
		}
		if edited && t.Changed != nil {
			t.Changed()
		}
		var title, description, pinned string
		err = t.Store.db.QueryRowContext(ctx, `SELECT title, description, pinned_json FROM feature WHERE id=?`, resolved.ID).
			Scan(&title, &description, &pinned)
		if errors.Is(err, sql.ErrNoRows) {
			// Only the area set kept it, and that was given back.
			writeTimeline(w, map[string]any{"id": resolved.ID, "deleted": true})
			return
		}
		if err != nil {
			timelineError(w, err)
			return
		}
		home, err := t.Store.featureHome(ctx, resolved.ID)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, map[string]any{"id": resolved.ID, "title": title, "description": description, "pinned": json.RawMessage(pinned),
			"area_id": home.AreaID, "area_set_by_person": home.SetByPerson})
	})
	type areaBody struct {
		AreaUpdate
		Into  string   `json:"into"`
		Paths []string `json:"paths"`
	}
	// An edit answers with the area it made, if any; of the paths it was
	// given that the branch viewed lacks, when its tree is known, those on
	// other branches and those on none; and those it took from the area
	// holding them.
	type answer struct {
		Area      *FeatureArea `json:"area"`
		Unknown   []string     `json:"unknown_paths"`
		Elsewhere []AreaPath   `json:"elsewhere"`
		Taken     []AreaTaken  `json:"taken"`
	}
	edit := func(pattern string, apply func(ctx context.Context, repository, id, login string, body areaBody) (*FeatureArea, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var body areaBody
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, "invalid body", http.StatusBadRequest)
				return
			}
			ctx := r.Context()
			id, asked := r.PathValue("id"), r.URL.Query().Get("repository")
			if id != "" {
				var err error
				if asked, err = t.Store.AreaRepository(ctx, id); err != nil {
					areaError(w, err)
					return
				}
			}
			repository, err := t.allowed(ctx, asked)
			if err != nil {
				areaError(w, err)
				return
			}
			login := t.personLogin(ctx)
			// A restore takes back the area's own paths.
			taken := t.Store.takenBy(ctx, repository, id, slices.Concat(body.Paths, body.AddPaths), strings.HasSuffix(pattern, "/restore"))
			area, err := apply(ctx, repository, id, login, body)
			if err != nil {
				areaError(w, err)
				return
			}
			if t.Changed != nil {
				t.Changed()
			}
			out := answer{Area: area, Unknown: []string{}, Elsewhere: []AreaPath{}, Taken: taken}
			if v, err := t.branchView(ctx, repository, r.URL.Query().Get("branch")); err == nil && v.has != nil {
				for _, p := range slices.Concat(body.Paths, body.AddPaths) {
					clean, ok := areas.Clean(strings.TrimSuffix(p, "/"))
					switch {
					case !ok || v.has(clean):
					case len(v.where(clean)) > 0:
						out.Elsewhere = append(out.Elsewhere, AreaPath{Path: clean, Branches: v.where(clean)})
					default:
						out.Unknown = append(out.Unknown, p)
					}
				}
			}
			writeTimeline(w, out)
		})
	}
	made := func(a FeatureArea, err error) (*FeatureArea, error) { return &a, err }
	edit("POST /api/timeline/areas", func(ctx context.Context, repository, _, login string, b areaBody) (*FeatureArea, error) {
		return made(t.Store.CreateArea(ctx, repository, login, deref(b.Name), deref(b.Description), b.Paths, deref(b.ParentID), b.Reason))
	})
	edit("PATCH /api/timeline/areas/{id}", func(ctx context.Context, _, id, login string, b areaBody) (*FeatureArea, error) {
		return nil, t.Store.UpdateArea(ctx, id, login, b.AreaUpdate)
	})
	edit("POST /api/timeline/areas/{id}/merge", func(ctx context.Context, _, id, login string, b areaBody) (*FeatureArea, error) {
		return nil, t.Store.MergeArea(ctx, id, b.Into, login, b.Reason)
	})
	edit("POST /api/timeline/areas/{id}/split", func(ctx context.Context, _, id, login string, b areaBody) (*FeatureArea, error) {
		return made(t.Store.SplitArea(ctx, id, login, deref(b.Name), deref(b.Description), b.Paths, b.ParentID, b.Reason))
	})
	edit("POST /api/timeline/areas/{id}/retire", func(ctx context.Context, _, id, login string, b areaBody) (*FeatureArea, error) {
		return nil, t.Store.RetireArea(ctx, id, login, b.Reason)
	})
	edit("POST /api/timeline/areas/{id}/restore", func(ctx context.Context, _, id, login string, b areaBody) (*FeatureArea, error) {
		return nil, t.Store.RestoreArea(ctx, id, login, b.Reason)
	})
}

// AreaTaken is a path an edit gives an area that another area held, by
// that area's name.
type AreaTaken struct {
	Path string `json:"path"`
	From string `json:"from"`
}

// takenBy are the paths that an edit of the area (id, "" for a new one)
// takes from the other active areas holding them, at or above them: those
// given, and with own the area's own.
func (s *Store) takenBy(ctx context.Context, repository, id string, paths []string, own bool) []AreaTaken {
	taken := []AreaTaken{}
	list, err := s.FeatureAreas(ctx, repository)
	if err != nil {
		return taken
	}
	owners, names := areaOwners(list), map[string]string{}
	for _, a := range list {
		names[a.ID] = a.Name
		if own && a.ID == id {
			paths = append(paths, a.Paths...)
		}
	}
	for _, p := range paths {
		clean, ok := areas.Clean(strings.TrimSuffix(p, "/"))
		if owner := areas.Owner(owners, clean); ok && owner != "" && owner != id {
			taken = append(taken, AreaTaken{Path: clean, From: names[owner]})
		}
	}
	return taken
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// areaError answers an edit's or a response's error: why it cannot be made
// is said to the person as it is ("A name of 1 to 60 characters"), a 409
// when what it answers has changed since.
func areaError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAreaNotFound), errors.Is(err, ErrChangeNotFound):
		http.NotFound(w, nil)
	case errors.Is(err, ErrResponseStale):
		sayWhy(w, http.StatusConflict, err, ErrResponseStale)
	default:
		for _, sentinel := range []error{ErrAreaEdit, ErrResponse, ErrFeatureEdit} {
			if errors.Is(err, sentinel) {
				sayWhy(w, http.StatusBadRequest, err, sentinel)
				return
			}
		}
		timelineError(w, err)
	}
}

func sayWhy(w http.ResponseWriter, status int, err, sentinel error) {
	why := strings.TrimPrefix(err.Error(), sentinel.Error()+": ")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": strings.ToUpper(why[:1]) + why[1:]})
}

// personLogin names the user in a person's change: their GitHub login,
// else the name (else the address) the clones' git identity gives.
func (t *Timeline) personLogin(ctx context.Context) string {
	if t.Login != nil {
		if login := t.Login(ctx); login != "" {
			return login
		}
	}
	if self := t.reader().self(ctx); self != nil {
		return cmp.Or(deref(self.Name), self.Email)
	}
	return ""
}
