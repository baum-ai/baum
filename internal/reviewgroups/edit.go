package reviewgroups

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"
)

// A person's changes to a review unit of a scoper: renaming it, adding and
// removing members, combining two units and splitting one. Each makes the
// unit the person's (takeOver): it moves to the manual scoper, which no
// scoper's run changes, and stays a unit. See README.md, "Review units".

// takenReason is the reason a unit the person changed adds to its scoper's.
const takenReason = "A person changed this unit, so baum's scopers leave it as it is."

// methodAdded is a member a person added to a unit.
const methodAdded = "manual"

// takeOver makes u the person's in tx: the manual scoper's, recording the
// scoper it came from, with every member the person's, and chosen. Its kind
// and intent stay.
func takeOver(ctx context.Context, tx *sql.Tx, u *Unit, now time.Time) error {
	if u.Scoper != ScoperManual {
		u.TakenFrom, u.Scoper = u.Scoper, ScoperManual
	}
	if !slices.Contains(u.Reasons, takenReason) {
		u.Reasons = append(slices.Clone(u.Reasons), takenReason)
	}
	u.updated = now
	reasons, _ := json.Marshal(u.Reasons)
	_, err := tx.ExecContext(ctx, `UPDATE units SET scoper=?, taken_from=?, title=?, reasons=?, updated=?, chosen=1 WHERE id=?`,
		u.Scoper, u.TakenFrom, u.Title, string(reasons), now.UnixMilli(), u.ID)
	return err
}

// writeMembers replaces the members of the person's unit u with its
// members, each keeping why it is in the unit. The person's choice wins at
// once (Choose): a scoper's chosen unit sharing any of its work is chosen
// no more, and so is a unit the person changed before when people is set.
func writeMembers(ctx context.Context, tx *sql.Tx, u Unit, people bool) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE unit_id=?`, u.ID); err != nil {
		return err
	}
	for _, m := range u.Members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason,added_by) VALUES(?,?,?,?,?,?,?)`,
			u.ID, string(m.Type), m.ID, m.Method, m.Confidence, m.Reason, ScoperManual); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE units SET chosen=0, choice=? WHERE repository=? AND chosen=1 AND `+scoperUnits+` AND (taken_from='' OR ?) AND id<>? AND `+sharesWork,
		describe(u)+" was chosen over it.", u.Repository, people, u.ID, u.ID, string(MemberPullRequest), string(MemberCommit))
	return err
}

// sharesWork is the condition that reads the units sharing a pull request
// or a commit with a unit, given its ID and the two member types (its
// arguments are unitID, MemberPullRequest, MemberCommit).
const sharesWork = `id IN (SELECT unit_id FROM unit_members WHERE (type,ref) IN (SELECT type,ref FROM unit_members WHERE unit_id=? AND type IN (?,?)))`

// holdsWork reports whether members hold work to review: a pull request or
// a commit.
func holdsWork(members []Member) bool {
	return slices.ContainsFunc(members, func(m Member) bool { return m.Type == MemberPullRequest || m.Type == MemberCommit })
}

// checkPulls refuses a unit with no work to review, or holding more pull
// requests than one review reads.
func checkPulls(u Unit) error {
	if !holdsWork(u.Members) {
		return invalid("A review unit keeps at least one pull request or commit.")
	}
	if len(u.PullRequests()) > MaxUnitPullRequests {
		return invalid("A review unit holds at most %d pull requests.", MaxUnitPullRequests)
	}
	return nil
}

// editUnit is UpdateWith for a unit that is not a group, read in tx: edit
// chooses its title and pull requests from it read as a group, and remove
// takes out members of any type. A pull request that joins is the person's
// (methodAdded); the members that stay keep why they are in it. The unit
// keeps at least one pull request or commit and at most MaxUnitPullRequests
// pull requests.
func editUnit(ctx context.Context, tx *sql.Tx, u Unit, edit func(Group) (*string, []int, error), remove []Ref) (Group, error) {
	name, pulls, err := edit(u.Group())
	if err != nil {
		return Group{}, err
	}
	if name == nil && pulls == nil && len(remove) == 0 {
		return u.Group(), nil
	}
	if name != nil {
		if u.Title, err = cleanName(*name); err != nil {
			return Group{}, err
		}
	}
	members := slices.Clone(u.Members)
	if pulls != nil {
		keep := map[string]bool{}
		for _, n := range pulls {
			ref := PullRequestRef(n)
			if n <= 0 || keep[ref.ID] {
				return Group{}, invalid("Pull request numbers are positive, each once.")
			}
			keep[ref.ID] = true
			if !slices.ContainsFunc(members, func(m Member) bool { return m.Ref == ref }) {
				members = append(members, Member{Ref: ref, Method: methodAdded, Confidence: 1, Reason: "Added by a person."})
			}
		}
		members = slices.DeleteFunc(members, func(m Member) bool { return m.Type == MemberPullRequest && !keep[m.ID] })
	}
	for _, ref := range remove {
		if !slices.ContainsFunc(members, func(m Member) bool { return m.Ref == ref }) {
			return Group{}, invalid("%s %s is not in the unit.", ref.Type, ref.ID)
		}
		members = slices.DeleteFunc(members, func(m Member) bool { return m.Ref == ref })
	}
	u.Members = members
	if err := checkPulls(u); err != nil {
		return Group{}, err
	}
	if err := takeOver(ctx, tx, &u, time.Now().UTC().Truncate(time.Millisecond)); err != nil {
		return Group{}, err
	}
	if err := writeMembers(ctx, tx, u, false); err != nil {
		return Group{}, err
	}
	return u.Group(), tx.Commit()
}

// editable reads two live units of one repository by ID in tx, neither a
// group: a stack's or a person's group has its own controls.
func editable(ctx context.Context, tx *sql.Tx, ids ...string) ([]Unit, error) {
	out := make([]Unit, 0, len(ids))
	for _, id := range ids {
		units, err := readUnits(ctx, tx, liveUnits, `id=?`, id)
		if err != nil {
			return nil, err
		}
		if len(units) == 0 || units[0].isGroup() {
			return nil, ErrNotFound
		}
		if len(out) > 0 && units[0].Repository != out[0].Repository {
			return nil, &InvalidError{Code: CodeCrossRepository, Message: "Units of different repositories cannot be combined."}
		}
		out = append(out, units[0])
	}
	return out, nil
}

// Combine adds every member of unit other to unit id and removes other: id
// keeps its ID, title, kind and intent, so its review versions stay with it
// (a review read before is outdated by the members that joined), and other
// is marked deleted. Both become the person's. Neither may be a group, and
// together they hold at most MaxUnitPullRequests pull requests.
func (s *Store) Combine(ctx context.Context, id, other string) (Group, error) {
	if id == other {
		return Group{}, invalid("Pick another unit to combine with.")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := editable(ctx, tx, id, other)
	if err != nil {
		return Group{}, err
	}
	into, from := units[0], units[1]
	for _, m := range from.Members {
		if !slices.ContainsFunc(into.Members, func(n Member) bool { return n.Ref == m.Ref }) {
			into.Members = append(into.Members, m)
		}
	}
	if err := checkPulls(into); err != nil {
		return Group{}, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	// The other unit is taken over too, so its scoper does not make it again.
	for _, u := range []*Unit{&into, &from} {
		if err := takeOver(ctx, tx, u, now); err != nil {
			return Group{}, err
		}
	}
	if err := writeMembers(ctx, tx, into, false); err != nil {
		return Group{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE units SET deleted=? WHERE id=?`, now.UnixMilli(), from.ID); err != nil {
		return Group{}, err
	}
	return into.Group(), tx.Commit()
}

// Split moves members (of any type) of unit id into a new unit named name,
// with id's kind, intent and reasons, and returns the new unit read as a
// group. id keeps its ID and versions, which the members that left outdate;
// the new unit has a new ID and no review yet. Both are the person's. Each
// keeps at least one pull request or commit.
func (s *Store) Split(ctx context.Context, id, name string, members []Ref) (Group, error) {
	name, err := cleanName(name)
	if err != nil {
		return Group{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := editable(ctx, tx, id)
	if err != nil {
		return Group{}, err
	}
	u := units[0]
	var moved []Member
	for _, ref := range members {
		i := slices.IndexFunc(u.Members, func(m Member) bool { return m.Ref == ref })
		if i < 0 {
			return Group{}, invalid("%s %s is not in the unit.", ref.Type, ref.ID)
		}
		moved = append(moved, u.Members[i])
		u.Members = slices.Delete(u.Members, i, i+1)
	}
	if !holdsWork(moved) || !holdsWork(u.Members) {
		return Group{}, invalid("Each unit keeps at least one pull request or commit: pick some of them, not all.")
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := takeOver(ctx, tx, &u, now); err != nil {
		return Group{}, err
	}
	if err := writeMembers(ctx, tx, u, false); err != nil {
		return Group{}, err
	}
	split := Unit{ID: newID(), Repository: u.Repository, Scoper: ScoperManual, TakenFrom: u.TakenFrom, Kind: u.Kind, Title: name,
		Intent: u.Intent, Reasons: append(slices.Clone(u.Reasons), "A person split it from the unit "+u.Title+"."),
		Members: moved, CreatedAt: now, updated: now}
	reasons, _ := json.Marshal(split.Reasons)
	if _, err := tx.ExecContext(ctx, `INSERT INTO units(id,repository,scoper,taken_from,kind,title,intent,reasons,created,updated) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		split.ID, split.Repository, split.Scoper, split.TakenFrom, string(split.Kind), split.Title, split.Intent, string(reasons), now.UnixMilli(), now.UnixMilli()); err != nil {
		return Group{}, err
	}
	if err := writeMembers(ctx, tx, split, false); err != nil {
		return Group{}, err
	}
	return split.Group(), tx.Commit()
}

// UseUnit makes unit id the chosen one of its work, as "Use this grouping"
// on the page of unit from does: id becomes the person's (takeOver), so no
// scoper's run or choice changes it, and every chosen unit sharing its work
// is chosen no more. from, when it is one of those, is taken over too, so
// it keeps its members, ID and reviews as the person's candidate to switch
// back to; the others are left to their scopers, as after any change. It
// returns the units id replaced: their scopers' next run gives a unit to
// their work id does not hold. id may be a unit not chosen, but not a group.
func (s *Store) UseUnit(ctx context.Context, id, from string) (Group, []Unit, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := editable(ctx, tx, id)
	if err != nil {
		return Group{}, nil, err
	}
	u := units[0]
	replaced, err := readUnits(ctx, tx, shownUnits, `repository=? AND id<>? AND `+scoperUnits+` AND `+sharesWork,
		u.Repository, u.ID, u.ID, string(MemberPullRequest), string(MemberCommit))
	if err != nil {
		return Group{}, nil, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	for i := range replaced {
		if replaced[i].ID != from {
			continue
		}
		if err := takeOver(ctx, tx, &replaced[i], now); err != nil {
			return Group{}, nil, err
		}
	}
	if err := takeOver(ctx, tx, &u, now); err != nil {
		return Group{}, nil, err
	}
	if err := writeMembers(ctx, tx, u, true); err != nil {
		return Group{}, nil, err
	}
	return u.Group(), replaced, tx.Commit()
}
