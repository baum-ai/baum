package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The area a person set for a feature (README.md, "Areas", "Set areas"):
// feature.area_override, its home ahead of the area its code gives it.

// featureHome is a feature's home area, "" for none, and whether a person
// set it.
type featureHome struct {
	AreaID      string `json:"area_id"`
	SetByPerson bool   `json:"area_set_by_person"`
}

// featureHome is the feature's home: the area set, else as last derived.
func (s *Store) featureHome(ctx context.Context, id string) (featureHome, error) {
	var h featureHome
	var repository, override string
	if err := s.db.QueryRowContext(ctx, `SELECT f.repository, f.area_override, COALESCE(m.area_id, '') FROM feature f
LEFT JOIN feature_area_member m ON m.version_id=f.version_id AND m.repository=f.repository AND m.feature_id=f.id AND m.primary_area=1 WHERE f.id=?`, id).
		Scan(&repository, &override, &h.AreaID); err != nil || override == "" {
		return h, err
	}
	list, err := s.FeatureAreas(ctx, repository)
	// The area set is its home, also before a rebuild's features have theirs
	// derived.
	if area := standingArea(list)(override); err == nil && area != "" {
		h = featureHome{AreaID: area, SetByPerson: true}
	}
	return h, err
}

// areaSetting is a feature_area_set record's detail, and what a response
// that sets a feature's area did: the area set and the one set before (""
// for the code's), and the feature's home before and after.
type areaSetting struct {
	Feature  string `json:"feature"`
	Title    string `json:"title"`
	Override string `json:"area_override"`
	Previous string `json:"previous"`
	From     string `json:"from"`
	To       string `json:"to"`
}

// editableFeature is what setting a feature's area reads of it: its title,
// the area set and its home; sql.ErrNoRows when it is merged into another
// or not of the current version.
func editableFeature(ctx context.Context, tx *sql.Tx, id string) (areaSetting, error) {
	d := areaSetting{Feature: id}
	err := tx.QueryRowContext(ctx, `SELECT f.title, f.area_override, COALESCE(m.area_id, '') FROM feature f JOIN feature_version v ON v.id=f.version_id
LEFT JOIN feature_area_member m ON m.version_id=f.version_id AND m.repository=f.repository AND m.feature_id=f.id AND m.primary_area=1
WHERE f.id=? AND f.merged_into IS NULL AND v.state=?`, id, VersionCurrent).Scan(&d.Title, &d.Previous, &d.From)
	return d, err
}

// setFeatureArea sets the area of the feature d describes
// (editableFeature), "" for its code's, and derives its home again. tie is
// the area its code then keeps it in on a tie.
func setFeatureArea(ctx context.Context, tx *sql.Tx, repository string, d areaSetting, area, tie string, now time.Time) (areaSetting, error) {
	d.Override = area
	if _, err := tx.ExecContext(ctx, `UPDATE feature SET area_override=?, updated_at=? WHERE id=?`, area, now.UnixMilli(), d.Feature); err != nil {
		return d, err
	}
	if _, err := refreshMembers(ctx, tx, repository, now, map[string]string{d.Feature: tie}); err != nil {
		return d, err
	}
	after, err := editableFeature(ctx, tx, d.Feature)
	d.To = after.From
	return d, err
}

// activeArea is the name of the repository's active area; invalid, wrapped
// with why, for another.
func activeArea(ctx context.Context, tx *sql.Tx, repository, id string, invalid error) (string, error) {
	var name string
	err := tx.QueryRowContext(ctx, `SELECT name FROM feature_area WHERE id=? AND repository=? AND state=?`, id, repository, AreaActive).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: pick an active area", invalid)
	}
	return name, err
}

// SetFeatureArea sets the area of a feature of a live version, not merged
// into another, or with "" gives it back the area of its code, as a
// person's record. It reports whether it changed anything; sql.ErrNoRows
// for a feature it cannot edit.
func (s *Store) SetFeatureArea(ctx context.Context, id, login, area string) (bool, error) {
	return s.EditFeature(ctx, id, login, FeatureEdit{AreaID: &area})
}

// editFeatureArea is SetFeatureArea within an edit's transaction.
func editFeatureArea(ctx context.Context, tx *sql.Tx, repository, id, login, area string, now time.Time) (bool, error) {
	d, err := editableFeature(ctx, tx, id)
	if err != nil {
		return false, err
	}
	title := cmp.Or(d.Title, "a new change")
	reason := fmt.Sprintf("Put %s back in the area of its code", title)
	if area != "" {
		name, err := activeArea(ctx, tx, repository, area, ErrFeatureEdit)
		if err != nil {
			return false, err
		}
		reason = fmt.Sprintf("Put %s in %s", title, name)
	}
	if area == d.Previous {
		return false, nil
	}
	if d, err = setFeatureArea(ctx, tx, repository, d, area, "", now); err != nil {
		return false, err
	}
	who := person(login, "")
	who.Kind, who.Area, who.Reason = ChangeFeatureAreaSet, area, reason
	if err := addChange(ctx, tx, repository, who, d, now); err != nil {
		return false, err
	}
	return true, dropUnset(ctx, tx, repository, d, now)
}

// dropUnset deletes a feature only its set area kept, once that is given
// back to its code (dropEmpty).
func dropUnset(ctx context.Context, tx *sql.Tx, repository string, d areaSetting, now time.Time) error {
	if d.Override != "" {
		return nil
	}
	version, err := liveVersion(ctx, tx, repository, false, now)
	if err != nil {
		return err
	}
	return dropEmpty(ctx, tx, version, repository, d.Feature)
}

// areaSetSinceQuery finds a record after one, a response included, that set
// the feature's area or gave it back, also as the features it was carried
// over to by rebuilds. A record undone since and its undo leave the area as
// it was, so neither counts. The terms on ” are for the partial indexes.
const areaSetSinceQuery = `SELECT EXISTS (SELECT 1 FROM feature_area_change c WHERE c.repository=?1 AND (c.at, c.id) > (?2, ?3)
AND json_type(c.detail_json, '$.area_override')='text' AND json_extract(c.detail_json, '$.feature') IN (
  WITH RECURSIVE was(id) AS (SELECT ?4 UNION SELECT f.id FROM was JOIN feature f ON f.carried_from=was.id AND f.carried_from != '') SELECT id FROM was)
AND NOT EXISTS (SELECT 1 FROM feature_area_change u WHERE u.responds_to=c.id AND u.responds_to != '' AND u.kind=?5)
AND NOT (c.kind=?5 AND EXISTS (SELECT 1 FROM feature_area_change a WHERE a.id=c.responds_to AND (a.at, a.id) > (?2, ?3))))`

// areaSetSince is whether a record after entry set the feature's area
// (areaSetSinceQuery).
func areaSetSince(ctx context.Context, tx *sql.Tx, repository string, entry AreaChange, feature string) (bool, error) {
	var since bool
	err := tx.QueryRowContext(ctx, areaSetSinceQuery, repository, entry.At.UnixMilli(), entry.ID, feature, ChangeUndone).Scan(&since)
	return since, err
}

// undoFeatureArea answers a person's setting of a feature's area: it sets
// back the area set before, or the code's, unless the feature's area was set
// again since, to the same one too, and that was not undone.
func (s *Store) undoFeatureArea(ctx context.Context, repository string, entry, who AreaChange) error {
	var set areaSetting
	if err := json.Unmarshal(entry.Detail, &set); err != nil {
		return err
	}
	now := s.now()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		changed := fmt.Errorf("%w: the area set for the change is another one now", ErrResponseStale)
		// Over a rebuild, the feature it was carried over to, unless it was
		// merged into another.
		id, merged, err := carriedTo(ctx, tx, set.Feature)
		if err != nil {
			return err
		}
		if merged {
			return fmt.Errorf("%w: the change is merged into another", ErrResponseStale)
		}
		d, err := editableFeature(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) || err == nil && d.Previous != set.Override {
			return changed
		}
		if err != nil {
			return err
		}
		if since, err := areaSetSince(ctx, tx, repository, entry, set.Feature); err != nil || since {
			return cmp.Or(err, changed)
		}
		if d, err = setFeatureArea(ctx, tx, repository, d, set.Previous, set.From, now); err != nil {
			return err
		}
		who.Kind, who.Reason = ChangeUndone, fmt.Sprintf("Undid: put %s back in the area of its code", cmp.Or(d.Title, "a new change"))
		if d.Override != "" {
			var name string
			if err := tx.QueryRowContext(ctx, `SELECT name FROM feature_area WHERE id=?`, d.Override).Scan(&name); err != nil {
				return err
			}
			who.Reason = fmt.Sprintf("Undid: set the area of %s back to %s", cmp.Or(d.Title, "a new change"), name)
		}
		if err := addChange(ctx, tx, repository, who, d, now); err != nil {
			return err
		}
		return dropUnset(ctx, tx, repository, d, now)
	})
}

// respondFeatureMoved answers the code's move of a feature to another
// area: Keep sets the area it moved to, or the one that was merged into
// since, while it is still its home (a move to no area is only recorded),
// and Move sets the target. A feature merged into another since, or carried
// over by a rebuild, is that one.
func (s *Store) respondFeatureMoved(ctx context.Context, repository string, entry, who AreaChange, r Response) error {
	var m areaMove
	if err := json.Unmarshal(entry.Detail, &m); err != nil {
		return err
	}
	if r.Action == ResponseKeep && r.Target != "" {
		return fmt.Errorf("%w: only Move takes a target", ErrResponse)
	}
	now := s.now()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		id, err := followFeature(ctx, tx, m.Feature)
		if err != nil {
			return err
		}
		d, err := editableFeature(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: the change is gone", ErrResponseStale)
		}
		if err != nil {
			return err
		}
		area := r.Target
		who.Kind = ChangeMoved
		if r.Action == ResponseKeep {
			list, err := featureAreas(ctx, tx, repository)
			if err != nil {
				return err
			}
			who.Kind, area = ChangeKept, standingArea(list)(m.To)
			if d.From != area || m.To != "" && area == "" {
				return fmt.Errorf("%w: the change is no longer in the area it moved to", ErrResponseStale)
			}
			if area == "" {
				who.Reason = "Kept"
				return addChange(ctx, tx, repository, who, map[string]any{}, now)
			}
		}
		name, err := activeArea(ctx, tx, repository, area, ErrResponse)
		if err != nil {
			return err
		}
		if d, err = setFeatureArea(ctx, tx, repository, d, area, "", now); err != nil {
			return err
		}
		verb := map[string]string{ChangeKept: "Kept", ChangeMoved: "Put"}[who.Kind]
		who.Reason = fmt.Sprintf("%s %s in %s", verb, cmp.Or(d.Title, "a new change"), name)
		return addChange(ctx, tx, repository, who, d, now)
	})
}
