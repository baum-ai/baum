package reviewgroups

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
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
// scoper it came from, with every member the person's, and chosen, unless
// it is a candidate the person keeps (keptCandidate), which stays one. Its
// kind and intent stay. A caller that changed u clears its reasons first:
// the scoper's reasons were about the unit it made. A
// unit's choice that named u as the one chosen over it names it as it is
// now, renamed or the person's, by the person's rule; done is which of u's pull requests are
// done (doneOf).
func takeOver(ctx context.Context, tx *sql.Tx, u *Unit, now time.Time, done map[Ref]bool) error {
	var was Unit
	if err := tx.QueryRowContext(ctx, `SELECT title, scoper, taken_from FROM units WHERE id=?`, u.ID).Scan(&was.Title, &was.Scoper, &was.TakenFrom); err != nil {
		return err
	}
	u.Chosen = !keptCandidate(*u)
	if u.Scoper != ScoperManual {
		u.TakenFrom, u.Scoper = u.Scoper, ScoperManual
	}
	if !slices.Contains(u.Reasons, takenReason) {
		u.Reasons = append(slices.Clone(u.Reasons), takenReason)
	}
	u.updated = now
	reasons, _ := json.Marshal(u.Reasons)
	if _, err := tx.ExecContext(ctx, `UPDATE units SET scoper=?, taken_from=?, title=?, reasons=?, updated=?, chosen=? WHERE id=?`,
		u.Scoper, u.TakenFrom, u.Title, string(reasons), now.UnixMilli(), u.Chosen, u.ID); err != nil {
		return err
	}
	before, after := chosenOver(was), chosenOver(*u)
	open := openWork(u.Members, done)
	if before == after || len(open) == 0 {
		return nil
	}
	// Only the units not chosen that share its open work (Alternatives)
	// name it. u is the person's now, so they say what Choose would.
	held, args := holding(open)
	_, err := tx.ExecContext(ctx, `UPDATE units SET choice=? WHERE repository=? AND id<>? AND chosen=0 AND substr(choice,1,length(?))=? AND `+held,
		append([]any{after + " " + personWins, u.Repository, u.ID, before, before}, args...)...)
	return err
}

// keptCandidate reports whether u is a unit the person keeps as a
// candidate: theirs, with another chosen over it ("Use this grouping"). A
// change keeps it one: it stays not chosen and takes no work.
func keptCandidate(u Unit) bool { return u.TakenFrom != "" && !u.Chosen }

// writeMembers replaces the members of the person's unit u with its
// members, each keeping why it is in the unit. The person's choice wins at
// once (Choose) over the open work the change took (taken): a scoper's
// chosen unit holding any of it is chosen no more, and so is a unit the
// person changed before when people is set. Without people, such a unit
// gives up the work taken and keeps the rest, so no two chosen units hold
// the same open work; a change that would leave it no open work (by done,
// doneOf) is refused: the person combines it instead. A unit that shares
// only other or done work with u stays chosen. It returns the units no
// longer chosen.
func writeMembers(ctx context.Context, tx *sql.Tx, u Unit, taken []Ref, people bool, done map[Ref]bool) ([]Unit, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE unit_id=?`, u.ID); err != nil {
		return nil, err
	}
	for _, m := range u.Members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason,added_by) VALUES(?,?,?,?,?,?,?)`,
			u.ID, string(m.Type), m.ID, m.Method, m.Confidence, m.Reason, ScoperManual); err != nil {
			return nil, err
		}
	}
	if len(taken) == 0 {
		return nil, nil
	}
	held, args := holding(taken)
	displaced, err := readUnits(ctx, tx, shownUnits, `repository=? AND id<>? AND `+scoperUnits+` AND (taken_from='' OR ?) AND `+held,
		append([]any{u.Repository, u.ID, people}, args...)...)
	if err != nil {
		return nil, err
	}
	for _, d := range displaced {
		if _, err := tx.ExecContext(ctx, `UPDATE units SET chosen=0, choice=? WHERE id=?`, chosenOver(u)+" "+personWins, d.ID); err != nil {
			return nil, err
		}
	}
	if !people {
		others, err := readUnits(ctx, tx, shownUnits, `repository=? AND id<>? AND scoper=? AND taken_from<>'' AND `+held,
			append([]any{u.Repository, u.ID, ScoperManual}, args...)...)
		if err != nil {
			return nil, err
		}
		for _, o := range others {
			rest := slices.DeleteFunc(slices.Clone(o.Members), func(m Member) bool { return slices.Contains(taken, m.Ref) })
			if len(openWork(rest, done)) == 0 {
				title := cmp.Or(strings.TrimSpace(o.Title), "Review unit")
				return nil, invalid("Your unit \u201c%s\u201d would keep no open pull request or commit: combine \u201c%s\u201d into this unit instead.", title, title)
			}
		}
		member, refs := memberIn(taken)
		if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE `+member+` AND unit_id IN (SELECT id FROM units WHERE `+shownUnits+` AND repository=? AND id<>? AND scoper=? AND taken_from<>'')`,
			append(refs, u.Repository, u.ID, ScoperManual)...); err != nil {
			return nil, err
		}
	}
	return displaced, nil
}

// holding is the condition that reads the units holding any of refs, with
// its arguments.
func holding(refs []Ref) (string, []any) {
	member, args := memberIn(refs)
	return `id IN (SELECT unit_id FROM unit_members WHERE ` + member + `)`, args
}

// memberIn is the condition that reads the unit members that are any of
// refs, with its arguments.
func memberIn(refs []Ref) (string, []any) {
	conditions := make([]string, len(refs))
	args := make([]any, 0, 2*len(refs))
	for i, ref := range refs {
		conditions[i] = `(type=? AND ref=?)`
		args = append(args, string(ref.Type), ref.ID)
	}
	return `(` + strings.Join(conditions, " OR ") + `)`, args
}

// holdsWork reports whether members hold work to review: a pull request or
// a commit.
func holdsWork(members []Member) bool {
	return slices.ContainsFunc(members, func(m Member) bool { return m.Type == MemberPullRequest || m.Type == MemberCommit })
}

// doneWork reads which pull requests of members are merged or closed
// (Store.Facts). Without Facts none is: every pull request counts as open.
func (s *Store) doneWork(ctx context.Context, repository string, members ...[]Member) (map[Ref]bool, error) {
	done := map[Ref]bool{}
	var pulls []int
	for _, ms := range members {
		for _, m := range ms {
			if m.Type == MemberPullRequest {
				pulls = append(pulls, pullNumber(m.Ref))
			}
		}
	}
	if s.Facts == nil || len(pulls) == 0 {
		return done, nil
	}
	facts, err := s.Facts(ctx, repository, pulls, nil, nil)
	if err != nil {
		return nil, err
	}
	for n, f := range facts.Pulls {
		if f.State == "merged" || f.State == "closed" {
			done[PullRequestRef(n)] = true
		}
	}
	return done, nil
}

// doneOf is doneWork for the members of the live units ids, read before a
// change's transaction: it holds the database's write lock, which Facts (the
// decision log, on its own connection) may wait on. A pull request a change
// adds is not read: it counts as open.
func (s *Store) doneOf(ctx context.Context, ids ...string) (map[Ref]bool, error) {
	if s.Facts == nil {
		return map[Ref]bool{}, nil
	}
	repository := ""
	var members [][]Member
	for _, id := range ids {
		units, err := readUnits(ctx, s.db, liveUnits, `id=?`, id)
		if err != nil {
			return nil, err
		}
		if len(units) > 0 {
			repository = units[0].Repository
			members = append(members, units[0].Members)
		}
	}
	if repository == "" {
		return map[Ref]bool{}, nil
	}
	// The person's other units, which a change may take work from.
	people, err := readUnits(ctx, s.db, shownUnits, `repository=? AND scoper=? AND taken_from<>''`, repository, ScoperManual)
	if err != nil {
		return nil, err
	}
	for _, p := range people {
		members = append(members, p.Members)
	}
	// A pull request that merges or reopens between this read and the change
	// is taken as read; the next change or scoper run reads it again.
	return s.doneWork(ctx, repository, members...)
}

// openWork is the open work of members: their commits, and their pull
// requests that are not done.
func openWork(members []Member, done map[Ref]bool) []Ref {
	var out []Ref
	for _, m := range members {
		if m.Type == MemberCommit || m.Type == MemberPullRequest && !done[m.Ref] {
			out = append(out, m.Ref)
		}
	}
	return out
}

// chosenWork is the work u holds as the choice: its members when it is chosen,
// none when it is not, so making it the choice takes all its open work.
func chosenWork(u Unit) []Member {
	if !u.Chosen {
		return nil
	}
	return u.Members
}

// newWork is the open work of members that before does not hold: what a
// change takes from other units.
func newWork(members, before []Member, done map[Ref]bool) []Ref {
	return slices.DeleteFunc(openWork(members, done), func(ref Ref) bool {
		return slices.ContainsFunc(before, func(m Member) bool { return m.Ref == ref })
	})
}

// keepsOpenWork is the refusal of a unit left with no open work: one of
// merged or closed pull requests alone is no unit (Choose), so it would go
// away, and a merged pull request cannot be added back.
const keepsOpenWork = "A review unit keeps at least one open pull request or commit."

// checkPulls refuses a unit with no open work to review, or holding more
// pull requests than one review reads.
func checkPulls(u Unit, done map[Ref]bool) error {
	if len(openWork(u.Members, done)) == 0 {
		return invalid(keepsOpenWork)
	}
	if len(u.PullRequests()) > MaxUnitPullRequests {
		return invalid("A review unit holds at most %d pull requests.", MaxUnitPullRequests)
	}
	return nil
}

// editUnit is UpdateWith for a unit that is not a group, read in tx: edit
// chooses its title and pull requests from it read as a group, and remove
// takes out members of any type. A pull request that joins is the person's
// (methodAdded); the members that stay keep why they are in it. A change of
// members keeps at least one open pull request or commit and at most
// MaxUnitPullRequests pull requests. A rename alone changes no members and
// takes no work from another unit, unless the unit was not chosen: then it
// takes all its open work. It returns the units whose scopers run again
// (API.Rescope): those the change took open work from (writeMembers) and,
// when it took work out of the unit (freed), the unit itself. A candidate
// the person keeps stays one (keptCandidate). done is doneOf the unit.
func editUnit(ctx context.Context, tx *sql.Tx, u Unit, edit func(Group) (*string, []int, error), remove []Ref, done map[Ref]bool) (g Group, displaced []Unit, freed bool, err error) {
	name, pulls, err := edit(u.Group())
	if err != nil {
		return Group{}, nil, false, err
	}
	if name == nil && pulls == nil && len(remove) == 0 {
		return u.Group(), nil, false, nil
	}
	if name != nil {
		if u.Title, err = cleanName(*name); err != nil {
			return Group{}, nil, false, err
		}
	}
	original := u.Members
	before := chosenWork(u)
	members := slices.Clone(u.Members)
	if pulls != nil {
		keep := map[string]bool{}
		for _, n := range pulls {
			ref := PullRequestRef(n)
			if n <= 0 || keep[ref.ID] {
				return Group{}, nil, false, invalid("Pull request numbers are positive, each once.")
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
			return Group{}, nil, false, invalid("%s %s is not in the unit.", ref.Type, ref.ID)
		}
		members = slices.DeleteFunc(members, func(m Member) bool { return m.Ref == ref })
	}
	u.Members = members
	var taken []Ref
	changed := pulls != nil || len(remove) > 0
	// The scoper's reasons were about the unit it made: its members, title
	// and intent ("The title and intent are the feature's.").
	u.Reasons = nil
	if changed || !u.Chosen {
		if err := checkPulls(u, done); changed && err != nil {
			return Group{}, nil, false, err
		}
		if !keptCandidate(u) {
			taken = newWork(u.Members, before, done)
		}
	}
	freed = slices.ContainsFunc(original, func(m Member) bool {
		return (m.Type == MemberPullRequest || m.Type == MemberCommit) && !slices.ContainsFunc(u.Members, func(n Member) bool { return n.Ref == m.Ref })
	})
	if err := takeOver(ctx, tx, &u, time.Now().UTC().Truncate(time.Millisecond), done); err != nil {
		return Group{}, nil, false, err
	}
	if displaced, err = writeMembers(ctx, tx, u, taken, false, done); err != nil {
		return Group{}, nil, false, err
	}
	if freed {
		// Its own scoper's run gives the work it left a unit.
		displaced = append(displaced, u)
	}
	return u.Group(), displaced, freed, tx.Commit()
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
// is marked deleted, combined into id (CombinedInto). Both become the
// person's. Neither may be a group, and together they hold at most
// MaxUnitPullRequests pull requests. It returns the units the combine took
// open work from (writeMembers).
func (s *Store) Combine(ctx context.Context, id, other string) (Group, []Unit, error) {
	if id == other {
		return Group{}, nil, invalid("Pick another unit to combine with.")
	}
	done, err := s.doneOf(ctx, id, other)
	if err != nil {
		return Group{}, nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := editable(ctx, tx, id, other)
	if err != nil {
		return Group{}, nil, err
	}
	into, from := units[0], units[1]
	// A chosen unit combined into a candidate the person keeps makes it
	// chosen: its work stays in a chosen unit.
	kept := keptCandidate(into) && !from.Chosen
	before := slices.Concat(chosenWork(into), chosenWork(from))
	into.Chosen = into.Chosen || from.Chosen
	for _, m := range from.Members {
		if !slices.ContainsFunc(into.Members, func(n Member) bool { return n.Ref == m.Ref }) {
			into.Members = append(into.Members, m)
		}
	}
	if err := checkPulls(into, done); err != nil {
		return Group{}, nil, err
	}
	into.Reasons = nil
	now := time.Now().UTC().Truncate(time.Millisecond)
	// The other unit is taken over too, so its scoper does not make it again.
	for _, u := range []*Unit{&into, &from} {
		if err := takeOver(ctx, tx, u, now, done); err != nil {
			return Group{}, nil, err
		}
	}
	// Its address leads to the unit it went into (CombinedInto).
	if _, err := tx.ExecContext(ctx, `UPDATE units SET deleted=?, combined_into=? WHERE id=?`, now.UnixMilli(), into.ID, from.ID); err != nil {
		return Group{}, nil, err
	}
	var taken []Ref
	if !kept {
		taken = newWork(into.Members, before, done)
	}
	displaced, err := writeMembers(ctx, tx, into, taken, false, done)
	if err != nil {
		return Group{}, nil, err
	}
	return into.Group(), displaced, tx.Commit()
}

// Split moves members (of any type) of unit id into a new unit named name,
// with id's kind and an intent naming id ("Split from …"), and returns the
// new unit read as a group. id keeps its ID and versions, which the members
// that left outdate; the new unit has a new ID and no review yet. Both are the person's. Each
// keeps at least one open pull request or commit. A split takes no work
// from another unit, unless id was a scoper's unit not chosen: then both
// take their open work, as a change of such a unit does.
func (s *Store) Split(ctx context.Context, id, name string, members []Ref) (Group, error) {
	g, _, err := s.split(ctx, id, name, members)
	return g, err
}

// split is Split that also returns the units whose scopers run again
// (API.Rescope): those it took open work from, and id, whose work it freed.
func (s *Store) split(ctx context.Context, id, name string, members []Ref) (Group, []Unit, error) {
	name, err := cleanName(name)
	if err != nil {
		return Group{}, nil, err
	}
	done, err := s.doneOf(ctx, id)
	if err != nil {
		return Group{}, nil, err
	}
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
	var moved []Member
	for _, ref := range members {
		i := slices.IndexFunc(u.Members, func(m Member) bool { return m.Ref == ref })
		if i < 0 {
			return Group{}, nil, invalid("%s %s is not in the unit.", ref.Type, ref.ID)
		}
		moved = append(moved, u.Members[i])
		u.Members = slices.Delete(u.Members, i, i+1)
	}
	if len(openWork(moved, done)) == 0 || len(openWork(u.Members, done)) == 0 {
		return Group{}, nil, invalid("Each unit keeps at least one open pull request or commit: pick some of them, not all.")
	}
	var takenU, takenSplit []Ref
	if !u.Chosen && u.TakenFrom == "" {
		takenU, takenSplit = openWork(u.Members, done), openWork(moved, done)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	parent := cmp.Or(strings.TrimSpace(u.Title), "Review unit")
	u.Reasons = nil
	if err := takeOver(ctx, tx, &u, now, done); err != nil {
		return Group{}, nil, err
	}
	rescope, err := writeMembers(ctx, tx, u, takenU, false, done)
	if err != nil {
		return Group{}, nil, err
	}
	// The new unit is chosen as u is: a part of a candidate the person keeps
	// is one too.
	split := Unit{ID: newID(), Repository: u.Repository, Scoper: ScoperManual, TakenFrom: u.TakenFrom, Chosen: u.Chosen, Kind: u.Kind, Title: name,
		Intent: "Split from \u201c" + parent + "\u201d.", Reasons: []string{takenReason}, Members: moved, CreatedAt: now, updated: now}
	reasons, _ := json.Marshal(split.Reasons)
	if _, err := tx.ExecContext(ctx, `INSERT INTO units(id,repository,scoper,taken_from,kind,title,intent,reasons,created,updated,chosen) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		split.ID, split.Repository, split.Scoper, split.TakenFrom, string(split.Kind), split.Title, split.Intent, string(reasons), now.UnixMilli(), now.UnixMilli(), split.Chosen); err != nil {
		return Group{}, nil, err
	}
	displaced, err := writeMembers(ctx, tx, split, takenSplit, false, done)
	if err != nil {
		return Group{}, nil, err
	}
	return split.Group(), append(append(rescope, displaced...), u), tx.Commit()
}

// UseUnit makes unit id the chosen one of its work, as "Use this grouping"
// on the page of unit from does: id becomes the person's (takeOver), so no
// scoper's run or choice changes it, and every chosen unit sharing its open
// work is chosen no more. from, when it is one of those, is taken over too,
// so it keeps its members, ID and reviews as the person's candidate to
// switch back to; the others are left to their scopers, as after any
// change. It returns the units id replaced: their scopers' next run gives a
// unit to their work id does not hold. id may be a unit not chosen, but not
// a group.
func (s *Store) UseUnit(ctx context.Context, id, from string) (Group, []Unit, error) {
	done, err := s.doneOf(ctx, id)
	if err != nil {
		return Group{}, nil, err
	}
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
	taken := openWork(u.Members, done)
	now := time.Now().UTC().Truncate(time.Millisecond)
	if from != u.ID && len(taken) > 0 {
		// from is the person's before id takes the choice from it.
		held, args := holding(taken)
		kept, err := readUnits(ctx, tx, shownUnits, `id=? AND `+scoperUnits+` AND `+held, append([]any{from}, args...)...)
		if err != nil {
			return Group{}, nil, err
		}
		for i := range kept {
			if err := takeOver(ctx, tx, &kept[i], now, done); err != nil {
				return Group{}, nil, err
			}
		}
	}
	u.Chosen = true
	if err := takeOver(ctx, tx, &u, now, done); err != nil {
		return Group{}, nil, err
	}
	replaced, err := writeMembers(ctx, tx, u, taken, true, done)
	if err != nil {
		return Group{}, nil, err
	}
	// The units the person kept before, sharing the work, now name id as
	// the unit chosen over them, as Choose would.
	if len(taken) > 0 {
		held, args := holding(taken)
		if _, err := tx.ExecContext(ctx, `UPDATE units SET choice=? WHERE repository=? AND id<>? AND chosen=0 AND taken_from<>'' AND deleted=0 AND `+held,
			append([]any{chosenOver(u) + " " + personWins, u.Repository, u.ID}, args...)...); err != nil {
			return Group{}, nil, err
		}
	}
	return u.Group(), replaced, tx.Commit()
}
