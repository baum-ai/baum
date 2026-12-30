package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/features/summary"
)

// People's responses to change records (README.md, "Responses"): Keep pins
// what a change did, Move puts its pull request or paths elsewhere, Undo
// reverts it and Wrong records that it was wrong, then puts it elsewhere or
// lets the model place it again. Each is a person's record answering the
// change (responds_to), written in the transaction of what it does.

// Response actions.
const (
	ResponseKeep  = "keep"
	ResponseMove  = "move"
	ResponseUndo  = "undo"
	ResponseWrong = "wrong"
)

// TargetNone and TargetNew put a pull request in no feature or a new one.
const (
	TargetNone = "none"
	TargetNew  = "new"
)

// assignedByPerson marks a placement a person made.
const assignedByPerson = "person"

// kindArea is a rejection of an area for paths.
const kindArea = "area"

// maxNote bounds a Wrong note, in characters.
const maxNote = 2000

var (
	// ErrChangeNotFound is a change record that does not exist.
	ErrChangeNotFound = errors.New("no such entry")
	// ErrResponse is a response that cannot be made, with why.
	ErrResponse = errors.New("invalid response")
	// ErrResponseStale is a response to a change whose result has changed
	// since, with what changed.
	ErrResponseStale = errors.New("changed since")
	// ErrFeatureEdit is a feature edit that cannot be made, with why.
	ErrFeatureEdit = errors.New("invalid feature edit")
)

// Response is a person's response to a change record. Target is a feature
// id, TargetNew or TargetNone for a pull request, an area id for an area's
// change. Retry, on Wrong, lets the model place the pull request again in
// place of a target. Note, on Wrong, is kept with the rejection only.
type Response struct {
	Action string `json:"action"`
	Target string `json:"target"`
	Retry  bool   `json:"retry"`
	Note   string `json:"note"`
}

// ChangeRepository is the repository of a change record.
func (s *Store) ChangeRepository(ctx context.Context, id string) (string, error) {
	var repository string
	err := s.db.QueryRowContext(ctx, `SELECT repository FROM feature_area_change WHERE id=?`, id).Scan(&repository)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrChangeNotFound
	}
	return repository, err
}

// answerable is whether the change takes every response: the model made it,
// or it is an area seeded from a history build's scopes, which no person
// made either (the code creates no other area).
func (c AreaChange) answerable() bool {
	return c.Actor == ActorModel || (c.Actor == ActorCode && c.Kind == ChangeCreate)
}

// takes is whether the change takes the response: every change takes Keep,
// and an answerable one the rest. A person's setting of a feature's area
// also takes Undo, and the code's move of a feature Move, which sets its
// area.
func (c AreaChange) takes(action string) bool {
	switch {
	case action == ResponseKeep, c.answerable():
		return true
	case c.Kind == ChangeFeatureAreaSet:
		return action == ResponseUndo
	case c.Kind == ChangeFeatureMoved:
		return action == ResponseMove
	}
	return false
}

// Respond is a person's response to the change record id. It reports
// whether the response asks the model to place a pull request again.
func (s *Store) Respond(ctx context.Context, id, login string, r Response) (bool, error) {
	repository, err := s.ChangeRepository(ctx, id)
	if err != nil {
		return false, err
	}
	entry, err := s.AreaChange(ctx, id)
	if err != nil {
		return false, err
	}
	switch {
	case entry.RespondsTo != "":
		return false, fmt.Errorf("%w: a response is not answered", ErrResponse)
	case !slices.Contains([]string{ResponseKeep, ResponseMove, ResponseUndo, ResponseWrong}, r.Action):
		return false, fmt.Errorf("%w: the action is keep, move, undo or wrong", ErrResponse)
	case !entry.takes(r.Action) && entry.takes(ResponseUndo):
		return false, fmt.Errorf("%w: only Keep and Undo answer this entry", ErrResponse)
	case !entry.takes(r.Action) && entry.takes(ResponseMove):
		return false, fmt.Errorf("%w: only Keep and Move answer this entry", ErrResponse)
	case !entry.takes(r.Action):
		return false, fmt.Errorf("%w: only Keep answers what the %s did", ErrResponse, entry.Actor)
	case r.Action != ResponseWrong && (r.Retry || r.Note != ""):
		return false, fmt.Errorf("%w: only Wrong takes a note or a retry", ErrResponse)
	case r.Retry && r.Target != "":
		return false, fmt.Errorf("%w: Wrong either puts it somewhere or lets the model retry", ErrResponse)
	case utf8.RuneCountInString(r.Note) > maxNote:
		return false, fmt.Errorf("%w: a note of at most %d characters", ErrResponse, maxNote)
	}
	who := person(login, "")
	who.Area, who.RespondsTo = entry.Area, entry.ID
	switch entry.Kind {
	case ChangePullPlaced, ChangePullMoved, ChangeFeatureStarted:
		return s.respondPull(ctx, repository, entry, who, r)
	case ChangeFeatureMerged:
		return false, s.respondMerge(ctx, repository, entry, who, r)
	case ChangeFeatureSplit:
		return false, s.respondSplit(ctx, repository, entry, who, r)
	case ChangeFeatureAreaSet:
		if r.Action == ResponseUndo {
			return false, s.undoFeatureArea(ctx, repository, entry, who)
		}
	case ChangeFeatureMoved:
		return false, s.respondFeatureMoved(ctx, repository, entry, who, r)
	case ChangeCreate, ChangePaths, ChangeSplit:
		if entry.answerable() {
			return false, s.respondArea(ctx, repository, entry, who, r)
		}
	}
	if r.Action != ResponseKeep {
		return false, fmt.Errorf("%w: only Keep answers this entry", ErrResponse)
	}
	who.Kind, who.Reason = ChangeKept, "Kept"
	return false, s.inTx(ctx, func(tx *sql.Tx) error {
		return addChange(ctx, tx, repository, who, map[string]any{}, s.now())
	})
}

// respondPull answers a placement of a pull request: Keep pins it where the
// change put it, Undo puts it back where it was, Move and Wrong's Put it
// in… put it in the target, each pinned; Wrong's retry takes it out of the
// feature and asks the model to place it again without that one. A feature
// the pull request leaves empty, as one the change started, is deleted.
func (s *Store) respondPull(ctx context.Context, repository string, entry, who AreaChange, r Response) (bool, error) {
	var d struct {
		Pull int    `json:"pull_request"`
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.Unmarshal(entry.Detail, &d); err != nil {
		return false, err
	}
	now := s.now()
	version, err := liveVersion(ctx, s.db, repository, false, now)
	if err != nil {
		return false, err
	}
	pull, err := s.placedPull(ctx, version, repository, d.Pull)
	if errors.Is(err, sql.ErrNoRows) || version == 0 {
		return false, fmt.Errorf("%w: pull request #%d is no longer read", ErrResponseStale, d.Pull)
	}
	if err != nil {
		return false, err
	}
	retry := false
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if live, err := writable(ctx, tx, version); err != nil || !live {
			return cmp.Or(err, fmt.Errorf("%w: the changes were rebuilt", ErrResponseStale))
		}
		var current string
		if err := tx.QueryRowContext(ctx, `SELECT feature_id FROM feature_pull WHERE version_id=? AND repository=? AND number=?`,
			version, repository, d.Pull).Scan(&current); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		moved := fmt.Errorf("%w: pull request #%d has moved since", ErrResponseStale, d.Pull)
		// Where it was, followed over merges and rebuilds since, for Undo.
		if d.From, err = followFeature(ctx, tx, d.From); err != nil {
			return err
		}
		// Over a rebuild, the feature is the one it was carried over to.
		if d.To, _, err = carriedTo(ctx, tx, d.To); err != nil {
			return err
		}
		// Where the change put it, followed to the feature it was merged
		// into since, for Keep and Wrong.
		placedIn, err := followFeature(ctx, tx, d.To)
		if err != nil {
			return err
		}
		// put puts the pull request in the target, pinned there.
		put := func(target string, missing error) (string, error) {
			id := ""
			switch target {
			case "":
				return "", fmt.Errorf("%w: pick a change, a new one or none", ErrResponse)
			case TargetNone:
				if _, err := removePull(ctx, tx, version, repository, d.Pull, "", now); err != nil {
					return "", err
				}
			default:
				t := placeTarget{FeatureID: target, By: assignedByPerson}
				if target == TargetNew {
					t = placeTarget{Title: pull.Title, By: assignedByPerson}
				} else if !featureIn(ctx, tx, version, target) {
					return "", missing
				}
				var err error
				if id, err = placePullTx(ctx, tx, version, repository, pull, t, now); err != nil {
					return "", err
				}
			}
			// A person's placement ends a retry they asked for before.
			if err := endRetry(ctx, tx, version, repository, d.Pull, math.MaxInt64, id); err != nil {
				return "", err
			}
			return id, pinPull(ctx, tx, version, repository, d.Pull, who.Login, now)
		}
		noFeature := fmt.Errorf("%w: no such change", ErrResponse)
		to := current
		detail := map[string]any{"pull_request": d.Pull, "from": current}
		switch r.Action {
		case ResponseKeep:
			if current != placedIn {
				return moved
			}
			who.Kind = ChangeKept
			err = pinPull(ctx, tx, version, repository, d.Pull, who.Login, now)
		case ResponseUndo:
			if current != d.To {
				return moved
			}
			if current != "" && current == d.From {
				return fmt.Errorf("%w: the change it came from is merged into this one", ErrResponseStale)
			}
			who.Kind = ChangeUndone
			to, err = put(cmp.Or(d.From, TargetNone), fmt.Errorf("%w: the change it came from is gone", ErrResponseStale))
		case ResponseMove:
			who.Kind = ChangeMoved
			to, err = put(r.Target, noFeature)
		case ResponseWrong:
			who.Kind = ChangeWrong
			if current != placedIn {
				return moved
			}
			if target, err := followFeature(ctx, tx, r.Target); err != nil || target == placedIn {
				return cmp.Or(err, fmt.Errorf("%w: pick another change than the one it was wrong in", ErrResponse))
			}
			var final any
			if r.Retry {
				if _, err := removePull(ctx, tx, version, repository, d.Pull, current, now); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM feature_pull_pin WHERE version_id=? AND repository=? AND number=?`, version, repository, d.Pull); err != nil {
					return err
				}
				to, retry, detail["retry"] = "", true, true
			} else {
				if to, err = put(r.Target, noFeature); err != nil {
					return err
				}
				final = to
			}
			if err := reject(ctx, tx, version, repository, kindPull, fmt.Sprint(d.Pull), placedIn, final, r, who.Login, now); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		// A feature the pull request leaves empty, such as one the model
		// started for it, is not left behind.
		for _, left := range []string{current, d.To} {
			if left != "" && left != to {
				if err := dropEmpty(ctx, tx, version, repository, left); err != nil {
					return err
				}
			}
		}
		detail["to"] = to
		title, err := featureTitle(ctx, tx, to)
		if err != nil {
			return err
		}
		did, place := "Put", "in "+title
		if to == "" {
			did, place = "Left", "out of any change"
		}
		switch {
		case who.Kind == ChangeKept:
			who.Reason = fmt.Sprintf("Kept #%d %s", d.Pull, place)
		case retry:
			who.Reason = fmt.Sprintf("Marked wrong: #%d is placed again", d.Pull)
		case who.Kind == ChangeWrong:
			who.Reason = fmt.Sprintf("Marked wrong: %s #%d %s", strings.ToLower(did), d.Pull, place)
		default:
			who.Reason = fmt.Sprintf("%s #%d %s", did, d.Pull, place)
		}
		return addChange(ctx, tx, repository, who, detail, now)
	})
	return retry, err
}

// respondMerge answers a consolidation merge: Keep pins the pull requests
// it moved in the survivor; Undo and Wrong separate the features again as
// they were, the pull requests pinned in the duplicate and the pair held
// apart, Wrong with the person's note.
func (s *Store) respondMerge(ctx context.Context, repository string, entry, who AreaChange, r Response) error {
	if r.Action == ResponseMove || r.Target != "" || r.Retry {
		return fmt.Errorf("%w: a merge is kept or undone", ErrResponse)
	}
	var d struct {
		Survivor  string `json:"survivor"`
		Duplicate string `json:"duplicate"`
		Pulls     []struct {
			Number     int    `json:"number"`
			AssignedBy string `json:"assigned_by"`
			AssignedAt int64  `json:"assigned_at"`
		} `json:"pulls"`
		Sessions []struct {
			Session    string `json:"session"`
			AssignedAt int64  `json:"assigned_at"`
		} `json:"sessions"`
		Aliases       []string `json:"aliases"`
		SurvivorSplit struct {
			From string `json:"from"`
			At   int64  `json:"at"`
		} `json:"survivor_split"`
	}
	if err := json.Unmarshal(entry.Detail, &d); err != nil {
		return err
	}
	now := s.now()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		changed := fmt.Errorf("%w: what was merged is no longer as the merge left it", ErrResponseStale)
		var version int64
		var into, survivorInto sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT d.version_id, d.merged_into, s.merged_into FROM feature d JOIN feature s ON s.id=?2 WHERE d.id=?1`,
			d.Duplicate, d.Survivor).Scan(&version, &into, &survivorInto)
		if errors.Is(err, sql.ErrNoRows) {
			return changed
		}
		if err != nil {
			return err
		}
		if live, err := writable(ctx, tx, version); err != nil || !live {
			return cmp.Or(err, changed)
		}
		detail := map[string]any{"survivor": d.Survivor, "duplicate": d.Duplicate}
		if r.Action == ResponseKeep {
			// Kept as it stands: the pull requests it moved still in the
			// survivor, or the feature that was merged into since.
			numbers := make([]int, len(d.Pulls))
			for i, p := range d.Pulls {
				numbers[i] = p.Number
			}
			if err := pinStillIn(ctx, tx, version, repository, cmp.Or(survivorInto.String, d.Survivor), numbers, who.Login, now); err != nil {
				return err
			}
			who.Kind, who.Reason = ChangeKept, "Kept the merge"
			return addChange(ctx, tx, repository, who, detail, now)
		}
		if into.String != d.Survivor || survivorInto.Valid {
			return changed
		}
		numbers := make([]int, len(d.Pulls))
		for i, p := range d.Pulls {
			numbers[i] = p.Number
			var in string
			if err := tx.QueryRowContext(ctx, `SELECT feature_id FROM feature_pull WHERE version_id=? AND repository=? AND number=?`,
				version, repository, p.Number).Scan(&in); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if in != d.Survivor {
				return changed
			}
		}
		for _, m := range d.Sessions {
			var in string
			if err := tx.QueryRowContext(ctx, `SELECT feature_id FROM feature_session WHERE version_id=? AND repository=? AND agent || '/' || session_id = ?`,
				version, repository, m.Session).Scan(&in); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if in != d.Survivor {
				return changed
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feature SET merged_into=NULL WHERE id=?`, d.Duplicate); err != nil {
			return err
		}
		for _, alias := range d.Aliases {
			if _, err := tx.ExecContext(ctx, `UPDATE feature SET merged_into=? WHERE id=? AND merged_into=?`, d.Duplicate, alias, d.Survivor); err != nil {
				return err
			}
		}
		for _, p := range d.Pulls {
			if _, err := tx.ExecContext(ctx, `UPDATE feature_pull SET feature_id=?, assigned_by=?, assigned_at=? WHERE version_id=? AND repository=? AND number=?`,
				d.Duplicate, p.AssignedBy, p.AssignedAt, version, repository, p.Number); err != nil {
				return err
			}
			if err := pinPull(ctx, tx, version, repository, p.Number, who.Login, now); err != nil {
				return err
			}
		}
		for _, m := range d.Sessions {
			if _, err := tx.ExecContext(ctx, `UPDATE feature_session SET feature_id=?, assigned_at=? WHERE version_id=? AND repository=? AND agent || '/' || session_id = ?`,
				d.Duplicate, m.AssignedAt, version, repository, m.Session); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feature SET split_from=NULLIF(?, ''), split_at=NULLIF(?, 0) WHERE id=?`,
			d.SurvivorSplit.From, d.SurvivorSplit.At, d.Survivor); err != nil {
			return err
		}
		if err := reject(ctx, tx, version, repository, kindFeature, d.Duplicate, d.Survivor, d.Duplicate, r, who.Login, now); err != nil {
			return err
		}
		linked, err := movedSessionFeatures(ctx, tx, version, repository, numbers)
		if err != nil {
			return err
		}
		if err := markFeatures(ctx, tx, append(linked, d.Survivor, d.Duplicate), now); err != nil {
			return err
		}
		who.Kind, who.Reason = ChangeUndone, "Undid the merge"
		if r.Action == ResponseWrong {
			who.Kind, who.Reason = ChangeWrong, "Marked wrong: the changes are separate again"
		}
		return addChange(ctx, tx, repository, who, detail, now)
	})
}

// respondSplit answers a consolidation split: Keep pins each part's pull
// requests in it; Undo moves the parts' pull requests back to the feature
// split, pinned, deletes the parts and restores its text.
func (s *Store) respondSplit(ctx context.Context, repository string, entry, who AreaChange, r Response) error {
	switch r.Action {
	case ResponseMove:
		return fmt.Errorf("%w: a split is kept or undone", ErrResponse)
	case ResponseWrong:
		return fmt.Errorf("%w: Undo puts a split back together", ErrResponse)
	}
	var d struct {
		Feature  string `json:"feature"`
		Previous struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			// The area a person had set, which the parts started with.
			AreaOverride string `json:"area_override"`
		} `json:"previous"`
		Parts []struct {
			ID    string `json:"id"`
			Pulls []int  `json:"pulls"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(entry.Detail, &d); err != nil {
		return err
	}
	now := s.now()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		changed := fmt.Errorf("%w: what was split is no longer as the split left it", ErrResponseStale)
		var version int64
		var into sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT version_id, merged_into FROM feature WHERE id=?`, d.Feature).Scan(&version, &into)
		if errors.Is(err, sql.ErrNoRows) {
			return changed
		}
		if err != nil {
			return err
		}
		if live, err := writable(ctx, tx, version); err != nil || !live {
			return cmp.Or(err, changed)
		}
		detail := map[string]any{"feature": d.Feature}
		if r.Action == ResponseKeep {
			// Kept as it stands: each part's pull requests still in it.
			for _, part := range d.Parts {
				if err := pinStillIn(ctx, tx, version, repository, part.ID, part.Pulls, who.Login, now); err != nil {
					return err
				}
			}
			who.Kind, who.Reason = ChangeKept, "Kept the split"
			return addChange(ctx, tx, repository, who, detail, now)
		}
		if into.Valid {
			return changed
		}
		var all, moved []int
		for _, part := range d.Parts {
			held, err := collect(scanInt)(tx.QueryContext(ctx, `SELECT number FROM feature_pull WHERE version_id=? AND repository=? AND feature_id=? ORDER BY number`,
				version, repository, part.ID))
			if err != nil {
				return err
			}
			all = append(all, part.Pulls...)
			if part.ID == d.Feature {
				if slices.ContainsFunc(part.Pulls, func(n int) bool { return !slices.Contains(held, n) }) {
					return changed
				}
				continue
			}
			// A part is as the split left it: the same pull requests, and
			// nothing a person or a merge added since.
			var untouched bool
			if err := tx.QueryRowContext(ctx, `SELECT merged_into IS NULL AND pinned_json='[]' AND area_override=?2
AND NOT EXISTS (SELECT 1 FROM feature_session WHERE feature_id=?1) AND NOT EXISTS (SELECT 1 FROM feature WHERE merged_into=?1)
FROM feature WHERE id=?1`, part.ID, d.Previous.AreaOverride).Scan(&untouched); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if !untouched || !slices.Equal(held, slices.Sorted(slices.Values(part.Pulls))) {
				return changed
			}
			moved = append(moved, part.Pulls...)
		}
		for _, n := range all {
			if err := pinPull(ctx, tx, version, repository, n, who.Login, now); err != nil {
				return err
			}
		}
		for _, part := range d.Parts {
			if part.ID == d.Feature {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE feature_pull SET feature_id=?, assigned_by=?, assigned_at=? WHERE version_id=? AND repository=? AND feature_id=?`,
				d.Feature, assignedByPerson, now.UnixMilli(), version, repository, part.ID); err != nil {
				return err
			}
			// Scope context the split rehomed to the part goes back with it.
			if _, err := tx.ExecContext(ctx, `UPDATE feature_scope_target SET target_id=? WHERE version_id=? AND repository=? AND target_id=?`,
				d.Feature, version, repository, part.ID); err != nil {
				return err
			}
			// The area it started with, not one set for it.
			if _, err := tx.ExecContext(ctx, `UPDATE feature SET area_override='' WHERE id=?`, part.ID); err != nil {
				return err
			}
			if err := dropEmpty(ctx, tx, version, repository, part.ID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feature SET title=`+unlessPinned("title", "?1")+`, description=`+unlessPinned("description", "?2")+` WHERE id=?3`,
			d.Previous.Title, d.Previous.Description, d.Feature); err != nil {
			return err
		}
		linked, err := movedSessionFeatures(ctx, tx, version, repository, moved)
		if err != nil {
			return err
		}
		if err := markFeatures(ctx, tx, append(linked, d.Feature), now); err != nil {
			return err
		}
		who.Kind, who.Reason = ChangeUndone, "Undid the split"
		return addChange(ctx, tx, repository, who, detail, now)
	})
}

// respondArea answers the model's change of an area, or an area seeded from
// a history build, through the area edits: Keep pins what it set; Undo
// retires an area it created (the areas inside it move up to its parent,
// and paths split into it go back to the area they came from), removes
// paths it added (those split into it go back too) or gives back paths it
// took, pinned, and retires an area made for them that this leaves empty
// (retireEmptied); Move and Wrong's Put it in… give its paths to the target
// area (an area it created is merged into it, as MergeArea does, with the areas inside it). The model
// cannot place paths again yet, so Wrong takes a target. A split takes no
// Wrong: the area it took paths from is not where they went. Undo needs the
// area, or the paths taken, still as the change left them, but for what Undo
// of later changes gave back.
func (s *Store) respondArea(ctx context.Context, repository string, entry, who AreaChange, r Response) error {
	switch {
	case r.Retry:
		return fmt.Errorf("%w: pick the area the paths belong in", ErrResponse)
	case r.Action == ResponseWrong && entry.Kind == ChangeSplit:
		return fmt.Errorf("%w: Undo gives the paths back, and Move puts them in another area", ErrResponse)
	}
	var d struct {
		Paths   []string `json:"paths"`
		Added   []string `json:"added"`
		Removed []string `json:"removed"`
		// To is the area each path removed went to.
		To map[string]string `json:"to"`
	}
	if err := json.Unmarshal(entry.Detail, &d); err != nil {
		return err
	}
	paths := map[string][]string{ChangeCreate: d.Paths, ChangePaths: d.Added, ChangeSplit: d.Removed}[entry.Kind]
	return s.areaEdit(ctx, repository, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		now := s.now()
		a := byID[entry.Area]
		// Undo of a split may have undone the area's creation already.
		undone := false
		if a != nil && a.State == AreaRetired && r.Action == ResponseUndo && entry.Kind != ChangeSplit {
			by, _, _, err := lastRetire(ctx, tx, repository, a.ID)
			if err != nil {
				return err
			}
			undone = by == ChangeUndone
		}
		if a == nil || (a.State != AreaActive && !undone) {
			return fmt.Errorf("%w: the area has changed since", ErrResponseStale)
		}
		if undone && entry.Kind == ChangeCreate {
			return nil
		}
		detail := map[string]any{"paths": paths}
		changed := fmt.Errorf("%w: %s has changed since", ErrResponseStale, a.Name)
		switch r.Action {
		case ResponseKeep:
			who.Kind, who.Reason = ChangeKept, "Kept "+a.Name
			if entry.Kind == ChangeCreate {
				a.pin(PinPaths, PinName, PinDescription, PinParent, PinState)
			} else {
				a.pinPathsBy(entry.ID)
			}
			if entry.Kind == ChangeSplit {
				// The areas the paths went to keep them too.
				owners, err := splitOwners(byID, a, paths, d.To)
				if err != nil {
					return err
				}
				for _, owner := range owners {
					owner.pinPathsBy(entry.ID)
					if err := saveArea(ctx, tx, *owner, now); err != nil {
						return err
					}
				}
			}
		case ResponseUndo:
			who.Kind = ChangeUndone
			// A Keep of the change goes with it.
			for _, o := range byID {
				if o.PathsPinnedBy == entry.ID {
					o.PathsPinnedBy = pinnedByUndo
					if err := saveArea(ctx, tx, *o, now); err != nil {
						return err
					}
				}
			}
			switch entry.Kind {
			case ChangeCreate:
				back, err := givenBack(ctx, tx, repository, byID, a, entry)
				if err != nil {
					return err
				}
				if !asMade(byID, a, d.Paths, back) {
					return changed
				}
				if detail, err = retire(ctx, tx, byID, a, now); err != nil {
					return err
				}
				if err := s.returnSplit(ctx, tx, repository, byID, a, a.Paths, entry.At, who); err != nil {
					return err
				}
				who.Reason = "Undid: retired " + a.Name
			case ChangePaths:
				back, err := givenBack(ctx, tx, repository, byID, a, entry)
				if err != nil {
					return err
				}
				if slices.ContainsFunc(paths, func(p string) bool { return !slices.Contains(a.Paths, p) && !back[p] }) {
					return changed
				}
				a.Paths = slices.DeleteFunc(a.Paths, func(p string) bool { return slices.Contains(paths, p) })
				a.pinPathsBy(pinnedByUndo)
				if err := s.returnSplit(ctx, tx, repository, byID, a, paths, entry.At, who); err != nil {
					return err
				}
				who.Reason = "Undid: removed " + strings.Join(paths, ", ") + " from " + a.Name
			case ChangeSplit:
				// Paths already back, as undoing an area they went to gives
				// them, are done; a record without to cannot tell.
				held := heldBy(byID)
				left := slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return d.To[p] != "" && areas.Owner(held, p) == a.ID })
				owners, err := splitOwners(byID, a, left, d.To)
				if err != nil {
					return err
				}
				for _, owner := range owners {
					// Made for the split, and kept or restored since.
					if made, _, err := madeWith(ctx, tx, repository, owner.ID, entry.At); err != nil || (made != "" && owner.pinned(PinState)) {
						return cmp.Or(err, fmt.Errorf("%w: %s was kept or restored since", ErrResponseStale, owner.Name))
					}
				}
				if err := takePaths(ctx, tx, repository, byID, a, left, who, s); err != nil {
					return err
				}
				a.Paths = append(a.Paths, left...)
				a.pinPathsBy(pinnedByUndo)
				retired, err := s.retireEmptied(ctx, tx, repository, byID, entry, d.To, who)
				if err != nil {
					return err
				}
				who.Reason = "Undid: gave " + strings.Join(paths, ", ") + " back to " + a.Name
				if len(retired) > 0 {
					who.Reason += " and retired " + strings.Join(retired, ", ")
				}
			}
		default:
			to := byID[r.Target]
			if to == nil || to.State != AreaActive || to.ID == a.ID {
				return fmt.Errorf("%w: pick another active area", ErrResponse)
			}
			if entry.Kind == ChangeCreate {
				// The area's paths as they are: those a person moved since
				// stay where they are.
				paths = slices.Clone(a.Paths)
				var err error
				if detail, err = mergeArea(ctx, tx, byID, a, to, now); err != nil {
					return err
				}
			} else {
				if err := takePaths(ctx, tx, repository, byID, to, paths, who, s); err != nil {
					return err
				}
				to.Paths = append(to.Paths, paths...)
				to.pin(PinPaths)
				if err := saveArea(ctx, tx, *to, now); err != nil {
					return err
				}
			}
			who.Kind, who.Reason, detail["to"] = ChangeMoved, "Put "+cmp.Or(strings.Join(paths, ", "), a.Name)+" in "+to.Name, to.ID
			if r.Action == ResponseWrong {
				version, err := liveVersion(ctx, tx, repository, false, now)
				if err != nil {
					return err
				}
				if err := reject(ctx, tx, version, repository, kindArea, strings.Join(paths, "\n"), a.ID, to.ID, r, who.Login, now); err != nil {
					return err
				}
				who.Kind, who.Reason = ChangeWrong, "Marked wrong: "+who.Reason
			}
		}
		if err := saveArea(ctx, tx, *a, now); err != nil {
			return err
		}
		return addChange(ctx, tx, repository, who, detail, now)
	})
}

// returnSplit gives the paths the model split out of other areas into a back
// to those areas, pinned, each a record answering the same change, once a
// lost the paths gone: a path whose source is active, that a held as one of
// those or under one, and that no other area holds itself. Only splits of
// the time at count: those of the suggestion that gave a the paths gone.
func (s *Store) returnSplit(ctx context.Context, tx *sql.Tx, repository string, byID map[string]*FeatureArea, a *FeatureArea, gone []string, at time.Time, who AreaChange) error {
	splits, err := splitsInto(ctx, tx, repository, a.ID, at, "")
	if err != nil {
		return err
	}
	held, returned := heldBy(byID), map[string][]string{}
	before := maps.Clone(held)
	for _, p := range gone {
		before[p] = a.ID
	}
	for _, pair := range splits {
		source, p := byID[pair[0]], pair[1]
		if source == nil || source.State != AreaActive || held[p] != "" || !slices.Contains(gone, areas.Holding(before, p)) || areas.Owner(held, p) == source.ID {
			continue
		}
		held[p] = source.ID
		returned[source.ID] = append(returned[source.ID], p)
	}
	for _, id := range slices.Sorted(maps.Keys(returned)) {
		source, paths := byID[id], returned[id]
		source.Paths = append(source.Paths, paths...)
		source.pinPathsBy(pinnedByUndo)
		if err := saveArea(ctx, tx, *source, s.now()); err != nil {
			return err
		}
		who.Kind, who.Area, who.Reason = ChangePaths, id, "Gave "+strings.Join(paths, ", ")+" back to "+source.Name
		if err := addChange(ctx, tx, repository, who, map[string]any{"added": paths, "from": a.ID}, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// splitsInto are the paths the suggestion applied at that time split into
// the area, each after the area it split it out of; and is a further
// condition on the split records c.
func splitsInto(ctx context.Context, tx *sql.Tx, repository, area string, at time.Time, and string, args ...any) ([][2]string, error) {
	return collect(func(rows *sql.Rows) ([2]string, error) {
		var pair [2]string
		return pair, rows.Scan(&pair[0], &pair[1])
	})(tx.QueryContext(ctx, `SELECT c.area_id, t.key FROM feature_area_change c, json_each(c.detail_json, '$.to') t
WHERE c.repository=? AND c.kind=? AND c.actor=? AND t.value=? AND c.at=?`+and+` ORDER BY c.at DESC, c.id DESC, t.key`,
		append([]any{repository, ChangeSplit, ActorModel, area, at.UnixMilli()}, args...)...))
}

// givenBack are the paths the suggestion of the change split into a that
// Undo of the split, the change itself when it is being undone, gave back to
// the area split, which still holds them.
func givenBack(ctx context.Context, tx *sql.Tx, repository string, byID map[string]*FeatureArea, a *FeatureArea, change AreaChange) (map[string]bool, error) {
	splits, err := splitsInto(ctx, tx, repository, a.ID, change.At,
		` AND (c.id=? OR EXISTS (SELECT 1 FROM feature_area_change u WHERE u.responds_to=c.id AND u.responds_to != '' AND u.kind=?))`, change.ID, ChangeUndone)
	held, back := heldBy(byID), map[string]bool{}
	for _, pair := range splits {
		if held[pair[1]] == pair[0] {
			back[pair[1]] = true
		}
	}
	return back, err
}

// asMade is whether the area is as its creation with the paths made left
// it, but for what Undo of later changes did: no person pinned a field of
// it, no area is merged into it, and it holds those paths except ones given
// back.
func asMade(byID map[string]*FeatureArea, a *FeatureArea, made []string, back map[string]bool) bool {
	for _, o := range byID {
		if o.MergedInto == a.ID {
			return false
		}
	}
	if slices.ContainsFunc(a.Pinned, func(field string) bool { return field != PinPaths || a.PathsPinnedBy != pinnedByUndo }) {
		return false
	}
	left := slices.DeleteFunc(slices.Sorted(slices.Values(made)), func(p string) bool { return back[p] && !slices.Contains(a.Paths, p) })
	return slices.Equal(slices.Sorted(slices.Values(a.Paths)), left)
}

// madeWith is the record of the model's creation of the area by the
// suggestion applied at that time, and the paths it was made with; "" when
// it was not made then.
func madeWith(ctx context.Context, tx *sql.Tx, repository, area string, at time.Time) (id string, paths []string, err error) {
	var detail string
	err = tx.QueryRowContext(ctx, `SELECT id, detail_json FROM feature_area_change WHERE repository=? AND area_id=? AND kind=? AND actor=? AND at=?`,
		repository, area, ChangeCreate, ActorModel, at.UnixMilli()).Scan(&id, &detail)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var d struct {
		Paths []string `json:"paths"`
	}
	err = json.Unmarshal([]byte(detail), &d)
	return id, d.Paths, err
}

// retireEmptied undoes the creation of each area the split's suggestion
// made and put paths in (to) that Undo of the split leaves as made but
// empty, every path it was made with given back: it was made for them. One a
// person set as a feature's area stays. Each is a record answering
// the area's creation, and keeps its paths as undoing that does, for a
// restore. It returns their names.
func (s *Store) retireEmptied(ctx context.Context, tx *sql.Tx, repository string, byID map[string]*FeatureArea, split AreaChange, to map[string]string, who AreaChange) ([]string, error) {
	var retired []string
	for _, id := range slices.Compact(slices.Sorted(maps.Values(to))) {
		a := byID[id]
		if a == nil || a.State != AreaActive || len(a.Paths) > 0 {
			continue
		}
		made, paths, err := madeWith(ctx, tx, repository, id, split.At)
		if err != nil {
			return nil, err
		}
		var set bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM feature f JOIN feature_version v ON v.id=f.version_id
WHERE f.repository=? AND f.area_override=? AND v.state=?)`, repository, id, VersionCurrent).Scan(&set); err != nil {
			return nil, err
		}
		back, err := givenBack(ctx, tx, repository, byID, a, split)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 || set || !asMade(byID, a, paths, back) {
			continue
		}
		a.Paths = paths
		record, err := retire(ctx, tx, byID, a, s.now())
		if err != nil {
			return nil, err
		}
		who.RespondsTo, who.Area, who.Reason = made, id, "Undid: retired "+a.Name
		if err := addChange(ctx, tx, repository, who, record, s.now()); err != nil {
			return nil, err
		}
		retired = append(retired, a.Name)
	}
	return retired, nil
}

// splitOwners are the areas holding the paths a split took from a, each
// itself or through a folder above it, and each the area the split's to
// names for it (any other active area for a record without one);
// ErrResponseStale when a path is no longer there.
func splitOwners(byID map[string]*FeatureArea, a *FeatureArea, paths []string, to map[string]string) ([]*FeatureArea, error) {
	held := heldBy(byID)
	var owners []*FeatureArea
	for _, p := range paths {
		owner := areas.Owner(held, p)
		if owner == "" || owner == a.ID || (to[p] != "" && owner != to[p]) {
			return nil, fmt.Errorf("%w: %s is no longer where this entry put it", ErrResponseStale, p)
		}
		if !slices.Contains(owners, byID[owner]) {
			owners = append(owners, byID[owner])
		}
	}
	return owners, nil
}

// FeatureEdit is a person's new title, description or area of a feature.
// AreaID "" gives the feature back the area of its code.
type FeatureEdit struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	AreaID      *string `json:"area_id"`
}

// EditFeature renames and describes a feature of a live version, not
// merged into another, pinning each field it changed, which the feature's
// text then keeps, and sets its area (setFeatureArea), each change a
// person's record, all or none. It reports whether it
// changed anything; sql.ErrNoRows for a feature it cannot edit.
func (s *Store) EditFeature(ctx context.Context, id, login string, e FeatureEdit) (bool, error) {
	if e.Title != nil {
		title := strings.TrimSpace(*e.Title)
		if title == "" || utf8.RuneCountInString(title) > summary.MaxTitleRunes {
			return false, fmt.Errorf("%w: a title of 1 to %d characters", ErrFeatureEdit, summary.MaxTitleRunes)
		}
		e.Title = &title
	}
	if e.Description != nil {
		description := strings.TrimSpace(*e.Description)
		if utf8.RuneCountInString(description) > summary.MaxDescriptionRunes {
			return false, fmt.Errorf("%w: a description of at most %d characters", ErrFeatureEdit, summary.MaxDescriptionRunes)
		}
		e.Description = &description
	}
	now := s.now()
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var repository, title, description, data string
		if err := tx.QueryRowContext(ctx, `SELECT f.repository, f.title, f.description, f.pinned_json FROM feature f
JOIN feature_version v ON v.id=f.version_id WHERE f.id=? AND f.merged_into IS NULL AND v.state=?`, id, VersionCurrent).
			Scan(&repository, &title, &description, &data); err != nil {
			return err
		}
		var pinned []string
		if err := json.Unmarshal([]byte(data), &pinned); err != nil {
			return err
		}
		who := person(login, "")
		record := func(kind, field, from, to, reason string) error {
			pinned, changed = append(pinned, field), true
			who.Kind, who.Reason = kind, reason
			return addChange(ctx, tx, repository, who, map[string]any{"feature": id, "from": from, "to": to}, now)
		}
		if e.Title != nil && *e.Title != title {
			if err := record(ChangeFeatureRenamed, "title", title, *e.Title, fmt.Sprintf("Renamed %s to %s", title, *e.Title)); err != nil {
				return err
			}
			title = *e.Title
		}
		if e.Description != nil && *e.Description != description {
			if err := record(ChangeFeatureDescribed, "description", description, *e.Description, "Described "+title); err != nil {
				return err
			}
			description = *e.Description
		}
		if changed {
			list, _ := json.Marshal(slices.Compact(slices.Sorted(slices.Values(pinned))))
			if _, err := tx.ExecContext(ctx, `UPDATE feature SET title=?, description=?, pinned_json=?, updated_at=? WHERE id=?`,
				title, description, string(list), now.UnixMilli(), id); err != nil {
				return err
			}
		}
		if e.AreaID == nil {
			return nil
		}
		set, err := editFeatureArea(ctx, tx, repository, id, login, *e.AreaID, now)
		changed = changed || set
		return err
	})
	return changed, err
}

// answeredSessions are the sessions of repository ?2 that a response to the
// change record ?1 moved: those linked to the record's pull requests, and
// those in a merged feature on their own. A change of an area names neither.
// CROSS JOIN keeps the order written, from the few pull requests of the
// record to their commits by index; SQLite may otherwise read every linked
// commit once for each pull request.
const answeredSessions = `WITH answered AS (SELECT detail_json AS detail FROM feature_area_change WHERE id=?1),
pulls(number) AS (SELECT json_extract(detail, '$.pull_request') FROM answered
UNION SELECT json_extract(p.value, '$.number') FROM answered, json_each(detail, '$.pulls') p
UNION SELECT n.value FROM answered, json_each(detail, '$.parts') part, json_each(part.value, '$.pulls') n),
own(session) AS (SELECT json_extract(m.value, '$.session') FROM answered, json_each(detail, '$.sessions') m)
SELECT cs.agent, cs.session_id FROM pulls CROSS JOIN pull_commit pc ON pc.repository=?2 AND pc.number=pulls.number
CROSS JOIN session_commit sc ON sc.repository=pc.repository AND sc.sha=pc.sha
CROSS JOIN capture_session cs ON cs.agent=sc.agent AND cs.session_id=sc.session_id AND cs.repository=?2
UNION SELECT cs.agent, cs.session_id FROM own CROSS JOIN capture_session cs ON cs.agent=substr(own.session, 1, instr(own.session, '/')-1)
AND cs.session_id=substr(own.session, instr(own.session, '/')+1) AND cs.repository=?2`

// placeAnswered places the decisions of the sessions a person's response to
// the change record id moved. Their stored placements still name the feature
// they left, which may be gone.
func (s *Store) placeAnswered(ctx context.Context, repository, id string) error {
	sessions, err := collect(scanSession)(s.db.QueryContext(ctx, answeredSessions, id, repository))
	if err != nil || len(sessions) == 0 {
		return err
	}
	_, err = s.PlaceDecisions(ctx, repository, sessions...)
	return err
}

// reject records that the item is not in rejected, with the target it was
// put in (nil while the model places it again) and the person's note,
// which no model call reads.
func reject(ctx context.Context, tx *sql.Tx, version int64, repository, kind, item, rejected string, final any, r Response, login string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, final_feature, note, login, at, retry)
VALUES (?,?,?,?,?,?,?,?,?,?)`, version, repository, kind, item, rejected, final, strings.TrimSpace(r.Note), login, now.UnixMilli(), r.Retry)
	return err
}

// pinPull pins the pull request where its feature_pull row puts it, or in
// no feature without one.
func pinPull(ctx context.Context, tx *sql.Tx, version int64, repository string, number int, login string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO feature_pull_pin(version_id, repository, number, login, at) VALUES (?,?,?,?,?)
ON CONFLICT(version_id, repository, number) DO UPDATE SET login=excluded.login, at=excluded.at`, version, repository, number, login, now.UnixMilli())
	return err
}

// pinStillIn pins those of the pull requests numbers still in the feature.
func pinStillIn(ctx context.Context, tx *sql.Tx, version int64, repository, feature string, numbers []int, login string, now time.Time) error {
	list, err := json.Marshal(orEmpty(numbers))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO feature_pull_pin(version_id, repository, number, login, at)
SELECT version_id, repository, number, ?1, ?2 FROM feature_pull WHERE version_id=?3 AND repository=?4 AND feature_id=?5
AND number IN (SELECT value FROM json_each(?6))
ON CONFLICT(version_id, repository, number) DO UPDATE SET login=excluded.login, at=excluded.at`, login, now.UnixMilli(), version, repository, feature, string(list))
	return err
}

// dropEmpty deletes the feature when it has no pull requests, sessions,
// text or area a person set or features merged into it.
func dropEmpty(ctx context.Context, tx *sql.Tx, version int64, repository, id string) error {
	result, err := tx.ExecContext(ctx, `DELETE FROM feature WHERE id=?1 AND version_id=?2 AND pinned_json='[]' AND area_override=''
AND NOT EXISTS (SELECT 1 FROM feature_pull WHERE feature_id=?1) AND NOT EXISTS (SELECT 1 FROM feature_session WHERE feature_id=?1)
AND NOT EXISTS (SELECT 1 FROM feature WHERE merged_into=?1)`, id, version)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return nil
	}
	for _, query := range []string{
		`DELETE FROM feature_footprint WHERE version_id=? AND repository=? AND feature_id=?`,
		`DELETE FROM feature_area_member WHERE version_id=? AND repository=? AND feature_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, query, version, repository, id); err != nil {
			return err
		}
	}
	return nil
}

// followFeature is the feature id is now: merged into another, carried over
// to another by a rebuild, or both, over as many as there were.
func followFeature(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	for {
		next, err := followMerge(ctx, tx, id)
		if err == nil {
			next, _, err = carriedTo(ctx, tx, next)
		}
		if err != nil || next == id {
			return id, err
		}
		id = next
	}
}

// followMerge is the feature id was merged into, else id itself.
func followMerge(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var into string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(merged_into, id) FROM feature WHERE id=?`, id).Scan(&into)
	if errors.Is(err, sql.ErrNoRows) {
		return id, nil
	}
	return into, err
}

// featureIn reports whether the feature is in the version.
func featureIn(ctx context.Context, tx *sql.Tx, version int64, id string) bool {
	var found int
	return tx.QueryRowContext(ctx, `SELECT 1 FROM feature WHERE id=? AND version_id=?`, id, version).Scan(&found) == nil
}

// featureTitle is the feature's title, "" for none.
func featureTitle(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	var title string
	err := tx.QueryRowContext(ctx, `SELECT title FROM feature WHERE id=?`, id).Scan(&title)
	return cmp.Or(title, "a new change"), err
}
