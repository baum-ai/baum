package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/baum-ai/baum/features/areas"
)

// Nesting (README.md, "Areas", "Nesting"): an area may sit in another, to
// any depth. Shares and counts roll up to the ancestors; files and a
// feature's home stay where the flat map puts them.

const (
	// PinParent is pinned by a person's edit of where an area sits.
	PinParent = "parent"
	// ChangeNest is a record of an area moved into another or out of one.
	ChangeNest = "nest"
)

// areaNesting is the active areas' nesting. An area whose parent is not
// active, or that sits in a loop, is top-level.
func areaNesting(list []FeatureArea) areas.Nesting {
	nesting := areas.Nesting{}
	for _, a := range list {
		if a.State == AreaActive {
			nesting[a.ID] = a.ParentID
		}
	}
	for id, parent := range nesting {
		if _, ok := nesting[parent]; !ok {
			nesting[id] = ""
		}
	}
	// Sorted, so a loop is broken at the same area each time.
	for _, id := range slices.Sorted(maps.Keys(nesting)) {
		p := nesting[id]
		for range len(nesting) {
			if p == "" || p == id {
				break
			}
			p = nesting[p]
		}
		if p == id {
			nesting[id] = ""
		}
	}
	return nesting
}

// preOrder are the items in the nesting's pre-order: each node before
// those below it, siblings by order, stably.
func preOrder[T any](items []T, id func(T) string, nesting areas.Nesting, order func(a, b T) int) []T {
	children := map[string][]T{}
	for _, item := range items {
		parent := nesting[id(item)]
		children[parent] = append(children[parent], item)
	}
	out := make([]T, 0, len(items))
	var walk func(parent string)
	walk = func(parent string) {
		kids := children[parent]
		slices.SortStableFunc(kids, order)
		for _, kid := range kids {
			out = append(out, kid)
			walk(id(kid))
		}
	}
	walk("")
	return out
}

// nestingOf is the nesting of the areas an edit reads.
func nestingOf(byID map[string]*FeatureArea) areas.Nesting {
	list := make([]FeatureArea, 0, len(byID))
	for _, a := range byID {
		list = append(list, *a)
	}
	return areaNesting(list)
}

// checkParent refuses a parent of the area that is not an active area, is
// the area itself or sits inside it; "" is the top level.
func checkParent(byID map[string]*FeatureArea, a *FeatureArea, parent string) error {
	p := byID[parent]
	switch {
	case parent == "":
		return nil
	case parent == a.ID:
		return fmt.Errorf("%w: %s cannot sit inside itself", ErrAreaEdit, a.Name)
	case p == nil || p.State != AreaActive:
		return fmt.Errorf("%w: the area to put %s in is not an active area", ErrAreaEdit, a.Name)
	case nestingOf(byID).Within(parent, a.ID):
		return fmt.Errorf("%w: %s is inside %s", ErrAreaEdit, p.Name, a.Name)
	}
	return nil
}

// childrenOf are the active areas directly inside the area, by id.
func childrenOf(byID map[string]*FeatureArea, id string) []string {
	nesting := nestingOf(byID)
	children := []string{}
	for _, child := range slices.Sorted(maps.Keys(nesting)) {
		if nesting[child] == id {
			children = append(children, child)
		}
	}
	return children
}

// reparent moves the areas into parent, unpinned: they follow an edit of
// the area they sat in.
func reparent(ctx context.Context, tx *sql.Tx, byID map[string]*FeatureArea, ids []string, parent string, now time.Time) error {
	for _, id := range ids {
		byID[id].ParentID = parent
		if err := saveArea(ctx, tx, *byID[id], now); err != nil {
			return err
		}
	}
	return nil
}

// retire takes the area off the map, its state pinned, and moves the areas
// inside it up to its parent. It returns the record's detail, which a
// restore reads (lastRetire).
func retire(ctx context.Context, tx *sql.Tx, byID map[string]*FeatureArea, a *FeatureArea, now time.Time) (map[string]any, error) {
	parent, children := nestingOf(byID)[a.ID], childrenOf(byID, a.ID)
	a.State = AreaRetired
	a.pin(PinState)
	detail := map[string]any{"name": a.Name, "paths": a.Paths, "children": children, "parent": parent}
	return detail, errors.Join(saveArea(ctx, tx, *a, now), reparent(ctx, tx, byID, children, parent, now))
}

// mergeArea retires from, merged into to, which takes its paths, pinned,
// and the areas inside it. When to sits inside from, it first takes from's
// place. It returns the record's detail.
func mergeArea(ctx context.Context, tx *sql.Tx, byID map[string]*FeatureArea, from, to *FeatureArea, now time.Time) (map[string]any, error) {
	nesting := nestingOf(byID)
	detail := map[string]any{"paths": from.Paths}
	if nesting.Within(to.ID, from.ID) {
		// Unpinned; parent_from records where it sat before.
		detail["parent_from"] = nesting[to.ID]
		to.ParentID = nesting[from.ID]
	}
	children := slices.DeleteFunc(childrenOf(byID, from.ID), func(child string) bool { return child == to.ID })
	detail["children"] = orEmpty(children)
	to.Paths = append(to.Paths, from.Paths...)
	to.pin(PinPaths)
	from.State, from.MergedInto = AreaRetired, to.ID
	from.pin(PinState)
	return detail, errors.Join(saveArea(ctx, tx, *to, now), saveArea(ctx, tx, *from, now), reparent(ctx, tx, byID, children, to.ID, now))
}

// lastRetire is, when the area was last retired by a retirement, or by
// Undo of its creation, rather than a merge, that record's kind and what it
// says: the areas it held then and the parent they moved to. The kind is ""
// otherwise. The newest of those, its restore and its merge records decides.
func lastRetire(ctx context.Context, q querier, repository, id string) (kind string, children []string, parent string, err error) {
	var detail string
	err = q.QueryRowContext(ctx, `SELECT kind, detail_json FROM feature_area_change WHERE repository=?1
AND ((kind IN (?3, ?4) AND area_id=?2) OR (kind=?5 AND json_extract(detail_json, '$.from')=?2)
OR (kind=?6 AND area_id=?2 AND json_type(detail_json, '$.children')='array')) ORDER BY at DESC, id DESC LIMIT 1`,
		repository, id, ChangeRetire, ChangeRestore, ChangeMerge, ChangeUndone).Scan(&kind, &detail)
	if errors.Is(err, sql.ErrNoRows) || (kind != ChangeRetire && kind != ChangeUndone) {
		return "", nil, "", nil
	}
	if err != nil {
		return "", nil, "", err
	}
	var d struct {
		Children []string `json:"children"`
		Parent   string   `json:"parent"`
	}
	err = json.Unmarshal([]byte(detail), &d)
	return kind, d.Children, d.Parent, err
}

// restoredParent is where a restored area sits: its parent when active,
// else the first active area up through retired parents (the area merged
// into, or else the parent), else the top level.
func restoredParent(byID map[string]*FeatureArea, a *FeatureArea) string {
	p := a.ParentID
	for range len(byID) {
		up := byID[p]
		if p == "" || up == nil || p == a.ID {
			return ""
		}
		if up.State == AreaActive {
			return p
		}
		p = cmp.Or(up.MergedInto, up.ParentID)
	}
	return ""
}
