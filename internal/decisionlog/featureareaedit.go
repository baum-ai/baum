package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/baum-ai/baum/features/areas"
)

// People's edits of the areas (README.md, "Areas"). Each is a person's
// change record and pins the fields it touched, which the model never
// changes again; the features' areas are derived again after it.

var (
	// ErrAreaNotFound is an area the repository does not have, or not as
	// an active one.
	ErrAreaNotFound = errors.New("no such active area")
	// ErrAreaEdit is an edit that cannot be made, with why.
	ErrAreaEdit = errors.New("invalid area edit")
)

// AreaUpdate is a person's edit of one area: a new name or description,
// paths added (taken from the area holding them, if any) and removed, or
// the area it sits in ("" for the top level).
type AreaUpdate struct {
	Name        *string  `json:"name"`
	Description *string  `json:"description"`
	ParentID    *string  `json:"parent_id"`
	AddPaths    []string `json:"add_paths"`
	RemovePaths []string `json:"remove_paths"`
	Reason      string   `json:"reason"`
}

// areaEdit runs an edit of the repository's areas and derives the
// features' areas again, in one transaction.
func (s *Store) areaEdit(ctx context.Context, repository string, edit func(tx *sql.Tx, byID map[string]*FeatureArea) error) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		list, err := featureAreas(ctx, tx, repository)
		if err != nil {
			return err
		}
		byID := map[string]*FeatureArea{}
		for i := range list {
			byID[list[i].ID] = &list[i]
		}
		if err := edit(tx, byID); err != nil {
			return err
		}
		_, err = refreshMembers(ctx, tx, repository, s.now(), nil)
		return err
	})
}

// heldBy maps each path of the active areas to its area.
func heldBy(byID map[string]*FeatureArea) map[string]string {
	held := map[string]string{}
	for id, a := range byID {
		if a.State == AreaActive {
			for _, p := range a.Paths {
				held[p] = id
			}
		}
	}
	return held
}

// AreaRepository is the repository of an area, active or retired.
func (s *Store) AreaRepository(ctx context.Context, id string) (string, error) {
	var repository string
	err := s.db.QueryRowContext(ctx, `SELECT repository FROM feature_area WHERE id=?`, id).Scan(&repository)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAreaNotFound
	}
	return repository, err
}

func active(byID map[string]*FeatureArea, id string) (*FeatureArea, error) {
	a := byID[id]
	if a == nil || a.State != AreaActive {
		return nil, ErrAreaNotFound
	}
	return a, nil
}

func cleanPaths(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		clean, ok := areas.Clean(strings.TrimSuffix(p, "/"))
		if !ok {
			return nil, fmt.Errorf("%w: %q is not a repository path", ErrAreaEdit, p)
		}
		out = append(out, clean)
	}
	return slices.Compact(slices.Sorted(slices.Values(out))), nil
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > areas.MaxName {
		return "", fmt.Errorf("%w: a name of 1 to %d characters", ErrAreaEdit, areas.MaxName)
	}
	return name, nil
}

func checkDescription(description string) (string, error) {
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > areas.MaxDescription {
		return "", fmt.Errorf("%w: a description of at most %d characters", ErrAreaEdit, areas.MaxDescription)
	}
	return description, nil
}

// takePaths removes the paths from every other active area holding them
// exactly, pins those areas' paths (as Undo does, for who's undo) and saves
// them, recording each.
func takePaths(ctx context.Context, tx *sql.Tx, repository string, byID map[string]*FeatureArea, to *FeatureArea, paths []string, who AreaChange, s *Store) error {
	undo := who.Kind == ChangeUndone
	for _, other := range byID {
		if other.ID == to.ID || other.State != AreaActive {
			continue
		}
		var taken []string
		other.Paths = slices.DeleteFunc(other.Paths, func(p string) bool {
			if slices.Contains(paths, p) {
				taken = append(taken, p)
				return true
			}
			return false
		})
		if len(taken) == 0 {
			continue
		}
		if undo {
			other.pinPathsBy(pinnedByUndo)
		} else {
			other.pin(PinPaths)
		}
		if err := saveArea(ctx, tx, *other, s.now()); err != nil {
			return err
		}
		who.Kind, who.Area = ChangePaths, other.ID
		who.Reason = fmt.Sprintf("%s moved to %s", strings.Join(taken, ", "), to.Name)
		if err := addChange(ctx, tx, repository, who, map[string]any{"removed": taken, "to": to.ID}, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// activeNamed is the active area of that name, in any case, other than
// except; nil when there is none.
func activeNamed(byID map[string]*FeatureArea, name, except string) *FeatureArea {
	for _, a := range byID {
		if a.ID != except && a.State == AreaActive && strings.EqualFold(a.Name, name) {
			return a
		}
	}
	return nil
}

// nameFree refuses a name another active area has, in any case.
func nameFree(byID map[string]*FeatureArea, name, except string) error {
	if a := activeNamed(byID, name, except); a != nil {
		return fmt.Errorf("%w: another area is already named %s", ErrAreaEdit, a.Name)
	}
	return nil
}

func person(login, reason string) AreaChange {
	return AreaChange{Actor: ActorPerson, Login: login, Reason: areas.Clip(reason, areas.MaxReason)}
}

// CreateArea is a person's new area with its paths, taken from the areas
// holding them, inside parent ("" for the top level).
func (s *Store) CreateArea(ctx context.Context, repository, login, name, description string, paths []string, parent, reason string) (FeatureArea, error) {
	var created FeatureArea
	name, err := checkName(name)
	if err != nil {
		return created, err
	}
	if paths, err = cleanPaths(paths); err != nil {
		return created, err
	}
	if description, err = checkDescription(description); err != nil {
		return created, err
	}
	err = s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		if err := nameFree(byID, name, ""); err != nil {
			return err
		}
		created = FeatureArea{ID: newAreaID(), Repository: repository, Name: name, Description: description, Paths: paths,
			State: AreaActive, ParentID: parent, Pinned: []string{PinDescription, PinName, PinParent, PinPaths, PinState}}
		if err := checkParent(byID, &created, parent); err != nil {
			return err
		}
		who := person(login, reason)
		if err := takePaths(ctx, tx, repository, byID, &created, paths, who, s); err != nil {
			return err
		}
		if err := saveArea(ctx, tx, created, s.now()); err != nil {
			return err
		}
		who.Kind, who.Area = ChangeCreate, created.ID
		who.Reason = cmp.Or(who.Reason, "Created "+name)
		return addChange(ctx, tx, repository, who, map[string]any{"name": name, "description": created.Description, "paths": paths, "parent": parent}, s.now())
	})
	return created, err
}

// UpdateArea is a person's rename, description or move of paths of one
// area.
func (s *Store) UpdateArea(ctx context.Context, id, login string, u AreaUpdate) error {
	repository, err := s.AreaRepository(ctx, id)
	if err != nil {
		return err
	}
	add, err := cleanPaths(u.AddPaths)
	if err != nil {
		return err
	}
	remove, err := cleanPaths(u.RemovePaths)
	if err != nil {
		return err
	}
	if u.Name != nil {
		name, err := checkName(*u.Name)
		if err != nil {
			return err
		}
		u.Name = &name
	}
	if u.Description != nil {
		description, err := checkDescription(*u.Description)
		if err != nil {
			return err
		}
		u.Description = &description
	}
	return s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		a, err := active(byID, id)
		if err != nil {
			return err
		}
		who := person(login, u.Reason)
		now := s.now()
		record := func(kind, fallback string, detail any) error {
			c := who
			c.Kind, c.Area, c.Reason = kind, id, cmp.Or(who.Reason, fallback)
			return addChange(ctx, tx, repository, c, detail, now)
		}
		if u.Name != nil && *u.Name != a.Name {
			if err := nameFree(byID, *u.Name, id); err != nil {
				return err
			}
			if err := record(ChangeRename, fmt.Sprintf("Renamed %s to %s", a.Name, *u.Name), map[string]any{"from": a.Name, "to": *u.Name}); err != nil {
				return err
			}
			a.Name = *u.Name
			a.pin(PinName)
		}
		if u.Description != nil && *u.Description != a.Description {
			description := *u.Description
			if err := record(ChangeDescribe, "Described "+a.Name, map[string]any{"from": a.Description, "to": description}); err != nil {
				return err
			}
			a.Description = description
			a.pin(PinDescription)
		}
		if from := nestingOf(byID)[id]; u.ParentID != nil && *u.ParentID != from {
			to := *u.ParentID
			if err := checkParent(byID, a, to); err != nil {
				return err
			}
			fromName, toName, reason := "", "", "Moved "+a.Name+" to the top level"
			if from != "" {
				fromName = byID[from].Name
			}
			if to != "" {
				toName, reason = byID[to].Name, fmt.Sprintf("Moved %s under %s", a.Name, byID[to].Name)
			}
			if err := record(ChangeNest, reason, map[string]any{"from": from, "from_name": fromName, "to": to, "to_name": toName}); err != nil {
				return err
			}
			a.ParentID = to
			a.pin(PinParent)
		}
		// A path both added and removed, as when respelled ("app/sync/" for
		// "app/sync"), stays.
		removed := slices.DeleteFunc(remove, func(p string) bool { return !slices.Contains(a.Paths, p) || slices.Contains(add, p) })
		added := slices.DeleteFunc(add, func(p string) bool { return slices.Contains(a.Paths, p) })
		if len(added) > 0 || len(removed) > 0 {
			if err := takePaths(ctx, tx, repository, byID, a, added, who, s); err != nil {
				return err
			}
			a.Paths = append(slices.DeleteFunc(a.Paths, func(p string) bool { return slices.Contains(removed, p) }), added...)
			a.pin(PinPaths)
			if err := record(ChangePaths, "Moved paths of "+a.Name, map[string]any{"added": added, "removed": removed}); err != nil {
				return err
			}
		}
		return saveArea(ctx, tx, *a, now)
	})
}

// MergeArea is a person's merge of one area into another, at any level:
// the other takes its paths and the areas inside it, and it is retired,
// merged into the other. When the other sits inside it, the other first
// takes its place.
func (s *Store) MergeArea(ctx context.Context, id, into, login, reason string) error {
	repository, err := s.AreaRepository(ctx, id)
	if err != nil {
		return err
	}
	if id == into {
		return fmt.Errorf("%w: an area is not merged into itself", ErrAreaEdit)
	}
	return s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		from, err := active(byID, id)
		if err != nil {
			return err
		}
		to, err := active(byID, into)
		if err != nil {
			return err
		}
		now := s.now()
		detail, err := mergeArea(ctx, tx, byID, from, to, now)
		if err != nil {
			return err
		}
		who := person(login, reason)
		who.Kind, who.Area, who.Reason = ChangeMerge, to.ID, cmp.Or(who.Reason, fmt.Sprintf("Merged %s into %s", from.Name, to.Name))
		detail["from"], detail["from_name"], detail["into"] = from.ID, from.Name, to.ID
		return addChange(ctx, tx, repository, who, detail, now)
	})
}

// SplitArea is a person's split of an area: a new area takes the paths
// given, each the area's own path or one below it. It sits beside the area
// unless parent names where (the area itself to sit inside it).
func (s *Store) SplitArea(ctx context.Context, id, login, name, description string, paths []string, parent *string, reason string) (FeatureArea, error) {
	var created FeatureArea
	repository, err := s.AreaRepository(ctx, id)
	if err != nil {
		return created, err
	}
	if name, err = checkName(name); err != nil {
		return created, err
	}
	if paths, err = cleanPaths(paths); err != nil {
		return created, err
	}
	if len(paths) == 0 {
		return created, fmt.Errorf("%w: a split names the paths that move", ErrAreaEdit)
	}
	if description, err = checkDescription(description); err != nil {
		return created, err
	}
	err = s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		source, err := active(byID, id)
		if err != nil {
			return err
		}
		if err := nameFree(byID, name, ""); err != nil {
			return err
		}
		owners := heldBy(byID)
		for _, p := range paths {
			if areas.Owner(owners, p) != id {
				return fmt.Errorf("%w: %s is not in %s", ErrAreaEdit, p, source.Name)
			}
		}
		source.Paths = slices.DeleteFunc(source.Paths, func(p string) bool { return slices.Contains(paths, p) })
		source.pin(PinPaths)
		created = FeatureArea{ID: newAreaID(), Repository: repository, Name: name, Description: description, Paths: paths,
			State: AreaActive, ParentID: nestingOf(byID)[id], Pinned: []string{PinDescription, PinName, PinParent, PinPaths, PinState}}
		if parent != nil {
			created.ParentID = *parent
		}
		if err := checkParent(byID, &created, created.ParentID); err != nil {
			return err
		}
		now := s.now()
		if err := errors.Join(saveArea(ctx, tx, *source, now), saveArea(ctx, tx, created, now)); err != nil {
			return err
		}
		who := person(login, reason)
		who.Kind, who.Area, who.Reason = ChangeSplit, created.ID, cmp.Or(who.Reason, fmt.Sprintf("Split %s out of %s", name, source.Name))
		return addChange(ctx, tx, repository, who, map[string]any{"from": source.ID, "from_name": source.Name, "name": name, "paths": paths, "parent": created.ParentID}, now)
	})
	return created, err
}

// RetireArea is a person's retirement of an area: its code is in no area
// until another takes it, and the areas inside it move up to its parent.
func (s *Store) RetireArea(ctx context.Context, id, login, reason string) error {
	repository, err := s.AreaRepository(ctx, id)
	if err != nil {
		return err
	}
	return s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		a, err := active(byID, id)
		if err != nil {
			return err
		}
		detail, err := retire(ctx, tx, byID, a, s.now())
		if err != nil {
			return err
		}
		who := person(login, reason)
		who.Kind, who.Area, who.Reason = ChangeRetire, id, cmp.Or(who.Reason, "Retired "+a.Name)
		return addChange(ctx, tx, repository, who, detail, s.now())
	})
}

// RestoreArea is a person's restore of a retired area: it is on the map
// again and takes its paths back from the areas holding them, and the
// areas its retirement moved up that still sit where it put them; it sits
// in its parent, or the first active area above.
func (s *Store) RestoreArea(ctx context.Context, id, login, reason string) error {
	repository, err := s.AreaRepository(ctx, id)
	if err != nil {
		return err
	}
	return s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		a := byID[id]
		if a.State != AreaRetired {
			return fmt.Errorf("%w: %s is not retired", ErrAreaEdit, a.Name)
		}
		if err := nameFree(byID, a.Name, id); err != nil {
			return err
		}
		who := person(login, reason)
		if err := takePaths(ctx, tx, repository, byID, a, a.Paths, who, s); err != nil {
			return err
		}
		_, listed, movedTo, err := lastRetire(ctx, tx, repository, id)
		if err != nil {
			return err
		}
		nesting := nestingOf(byID)
		children := slices.DeleteFunc(listed, func(child string) bool {
			c := byID[child]
			return c == nil || c.State != AreaActive || nesting[child] != movedTo
		})
		// Never inside an area it takes back, which would be a loop.
		a.ParentID = restoredParent(byID, a)
		if slices.ContainsFunc(children, func(child string) bool { return nesting.Within(a.ParentID, child) }) {
			a.ParentID = ""
		}
		// Its paths are a person's choice now, not what Undo left.
		a.State, a.MergedInto, a.PathsPinnedBy = AreaActive, "", ""
		a.pin(PinState)
		if err := errors.Join(saveArea(ctx, tx, *a, s.now()), reparent(ctx, tx, byID, children, id, s.now())); err != nil {
			return err
		}
		who.Kind, who.Area, who.Reason = ChangeRestore, id, cmp.Or(who.Reason, "Restored "+a.Name)
		return addChange(ctx, tx, repository, who, map[string]any{"name": a.Name, "paths": a.Paths, "children": orEmpty(children)}, s.now())
	})
}
