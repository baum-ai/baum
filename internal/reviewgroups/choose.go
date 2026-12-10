package reviewgroups

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// firmness is how firmly each scoper's units link their work, the first
// part of a candidate's score (README.md, "Choosing among scopers"). A
// scoper not named here scores 0.
var firmness = map[string]float64{
	"linear_issue":   5,
	"session":        4,
	"feature":        3,
	"linear_project": 2,
	"time_window":    1,
}

// The other parts of the score: coverage (0 to 1) is weighed by
// coverageWeight, a split or a catch-all costs its penalty (a split's is as
// much as all of coverage, so a whole unit holding the same work beats a
// part cut from one), and the unit an earlier choice chose gets
// stickyBonus, so another candidate must be clearly better to replace it.
// A new unit, stored chosen until the next choice, gets no bonus: it has no
// Choice yet. A whole unit holding all of another's open work and more
// scores at least containBonus more than it (Choose), unless it is a Linear
// project holding an issue unit's work.
const (
	coverageWeight  = 12
	splitPenalty    = 12
	catchAllPenalty = 4
	stickyBonus     = 1
	containBonus    = 0.5
)

// splitTitle is a unit a scoper cut by count or by time: "… (3 of 21)".
var splitTitle = regexp.MustCompile(`\(\d+ of \d+\)$`)

// catchAllTitle is a Linear project unit that packs several issue trees.
var catchAllTitle = regexp.MustCompile(` and \d+ more$`)

// Choose decides which of a repository's live units are chosen, so each
// piece of open work is shown and reviewed in one unit. units are the
// repository's live units but the groups', with Chosen as stored (the
// current choice); open holds the repository's open pull request numbers.
// It returns them with Chosen and Choice set, in the same order.
//
// Two units compete when they share open work (an open pull request, or a
// commit), or when one of them holds no open work and they share a merged or
// closed pull request: work that is done stays in one unit too, without
// keeping open work out of every unit.
//
//   - A unit a person took over is always chosen, before the others, so a
//     unit competing with it never is; unless the person chose another
//     unit over it (Store.UseUnit), which stays not chosen and records the
//     unit now chosen over it.
//   - A unit holding no open work that an earlier choice decided keeps
//     that choice while it can: one chosen goes right after the person's
//     units (ranked among such units), so done work stays where it was and
//     a new unit never takes it; one not chosen goes last, and is chosen
//     again once no chosen unit holds any of its work (its winner removed).
//   - The others are taken best score first, and a unit is chosen unless it
//     competes with one chosen before it. Ties go to the firmer scoper, then
//     the older unit, then the lower ID, so the choice is the same every
//     run. A unit not chosen records which unit was chosen over it and the
//     rule that decided it (why).
//   - A unit without a pull request or commit competes with none: chosen.
func Choose(units []Unit, open map[int]bool) []Unit {
	out := slices.Clone(units)
	// all is each unit's pull requests and commits, and live those of them
	// that are open work.
	all := make([][]Ref, len(out))
	live := make([][]Ref, len(out))
	for i, u := range out {
		for _, m := range u.Members {
			if m.Type == MemberPullRequest || m.Type == MemberCommit {
				all[i] = append(all[i], m.Ref)
				if m.Type == MemberCommit || open[pullNumber(m.Ref)] {
					live[i] = append(live[i], m.Ref)
				}
			}
		}
	}
	// firmest is the firmest scoper's firmness holding each piece of work,
	// and issues the open work a Linear issue unit holds.
	firmest, issues := map[Ref]float64{}, map[Ref]bool{}
	for i, u := range out {
		for _, ref := range all[i] {
			firmest[ref] = max(firmest[ref], firmness[u.Scoper])
		}
		for _, ref := range live[i] {
			issues[ref] = issues[ref] || u.Scoper == "linear_issue"
		}
	}
	scores := make([]float64, len(out))
	covers := make([]float64, len(out))
	// settled are the units holding no open work that an earlier choice
	// decided, chosen (kept) and not (lost).
	var people, kept, rest, kept0, lost []int
	for i, u := range out {
		if u.TakenFrom != "" && u.Chosen {
			people = append(people, i)
			continue
		}
		covers[i] = coverage(u, live[i], firmest, issues)
		scores[i] = score(u, covers[i])
		switch {
		// A unit of the person's that another of theirs was chosen over
		// ("Use this grouping") stays not chosen.
		case u.TakenFrom != "":
			kept = append(kept, i)
		case settled(u, live[i], all[i]) && u.Chosen:
			kept0 = append(kept0, i)
		case settled(u, live[i], all[i]):
			lost = append(lost, i)
		default:
			rest = append(rest, i)
		}
	}
	// A whole unit (not a sprint, a split or a catch-all) with two or more
	// open pull requests that holds all of another unit's open work and
	// more outranks it, so coherent work is not shattered into the single
	// pull requests firmer scopers hold. A Linear project holding an issue
	// unit's work (no coverage) is never raised, so an issue unit always
	// wins over its project unit. Fewest open pull requests first, so a
	// containing unit's raised score carries to the units holding it.
	byOpen := slices.Clone(rest)
	slices.SortStableFunc(byOpen, func(a, b int) int { return len(live[a]) - len(live[b]) })
	for _, i := range byOpen {
		if out[i].Scoper == "linear_project" && covers[i] == 0 {
			continue
		}
		for _, j := range rest {
			if contains(out[i], live[i], live[j]) {
				scores[i] = max(scores[i], scores[j]+containBonus)
			}
		}
	}
	rank := func(a, b int) int {
		return cmp.Or(
			cmp.Compare(scores[b], scores[a]),
			cmp.Compare(firmness[out[b].Scoper], firmness[out[a].Scoper]),
			out[a].CreatedAt.Compare(out[b].CreatedAt),
			strings.Compare(out[a].ID, out[b].ID))
	}
	slices.SortStableFunc(rest, rank)
	slices.SortStableFunc(kept0, rank)
	slices.SortStableFunc(lost, rank)
	// takenLive and takenAll name the chosen unit holding each piece of
	// work, of its open work and of all of it.
	takenLive, takenAll := map[Ref]int{}, map[Ref]int{}
	winner := make([]int, len(out))
	for i := range winner {
		winner[i] = -1
	}
	// A settled unit chosen goes before the others, so a new unit holding
	// some of its done work never takes it; one not chosen goes last, so it
	// is chosen again only when no chosen unit holds any of its work.
	for _, i := range slices.Concat(people, kept0, rest, lost) {
		if out[i].TakenFrom == "" {
			against, refs := takenLive, live[i]
			if len(live[i]) == 0 {
				against, refs = takenAll, all[i]
			}
			for _, ref := range refs {
				if j, ok := against[ref]; ok {
					winner[i] = j
					break
				}
			}
		}
		out[i].Chosen = winner[i] < 0
		if !out[i].Chosen {
			out[i].Choice = chosenOver(out[winner[i]]) + " " + why(units, winner[i], i, live, covers)
			continue
		}
		for _, ref := range all[i] {
			if _, ok := takenAll[ref]; !ok {
				takenAll[ref] = i
			}
		}
		for _, ref := range live[i] {
			if _, ok := takenLive[ref]; !ok {
				takenLive[ref] = i
			}
		}
	}
	// A unit the person kept names the chosen unit now holding its open
	// work, so its choice never names one chosen no more.
	for _, i := range kept {
		for _, ref := range live[i] {
			if j, ok := takenLive[ref]; ok {
				winner[i] = j
				break
			}
		}
		out[i].Choice = keptChoice
		if winner[i] >= 0 {
			out[i].Choice = chosenOver(out[winner[i]]) + " " + why(units, winner[i], i, live, covers)
		}
	}
	for i := range out {
		if !out[i].Chosen {
			continue
		}
		var why []string
		if out[i].TakenFrom != "" {
			why = append(why, "A person changed it.")
		}
		var lost []string
		for j := range out {
			if !out[j].Chosen && winner[j] == i {
				lost = append(lost, describe(out[j]))
			}
		}
		switch {
		case len(lost) > 0:
			why = append(why, "Chosen over "+strings.Join(lost, ", ")+".")
		case len(why) == 0:
			why = append(why, "No other unit holds its work.")
		}
		out[i].Choice = strings.Join(why, " ")
	}
	return out
}

// chosenOver is how a unit not chosen begins its Choice: which unit u was
// chosen over it. The rule that decided follows it (why), so a change to u
// can find the choices naming it by this prefix.
func chosenOver(u Unit) string { return describe(u) + " was chosen over it." }

// settled reports whether u, with its open work live and all its work all,
// holds only done work and was decided by an earlier choice.
func settled(u Unit, live, all []Ref) bool {
	return len(live) == 0 && len(all) > 0 && u.Choice != ""
}

// personWins is the rule by which a unit a person changed is chosen.
const personWins = "A unit a person changed wins."

// keptChoice is the choice of a unit the person kept whose open work no
// chosen unit holds.
const keptChoice = "You chose another grouping over it."

// why names the rule by which units[w] was chosen over units[l], from the
// part of their scores that decided it, as Choose ranks them; covers are
// the units' coverage.
func why(units []Unit, w, l int, live [][]Ref, covers []float64) string {
	won, lost := units[w], units[l]
	firmer := firmness[won.Scoper] - firmness[lost.Scoper]
	more := coverageWeight * (covers[w] - covers[l])
	switch {
	case won.TakenFrom != "":
		return personWins
	case len(live[w]) == 0 && won.Chosen && won.Choice != "" && (!lost.Chosen || lost.Choice == ""):
		// Done work stays in the unit chosen for it before.
		return "The unit chosen before stays."
	case won.Scoper == "linear_issue" && lost.Scoper == "linear_project":
		return "A Linear issue wins over its project."
	case contains(won, live[w], live[l]):
		return "A unit holding all of another's open work and more wins."
	case isSplit(lost) && whole(won):
		return "A unit cut by count or time loses to a whole unit."
	case isCatchAll(lost) && !isCatchAll(won):
		return "A Linear project packing several issues loses to a narrower unit."
	// Coverage or firmness decided only when it outweighs the other: else
	// the bonus of the unit chosen before did. A sprint or a Linear project
	// that got no coverage (coverage) may hold more work than the winner.
	case more > 0 && more+firmer > 0 && more >= firmer && covers[l] == 0 && len(live[l]) > 0 && lost.Scoper == "time_window":
		return "A sprint wins nothing by size over work a firmer unit holds."
	case more > 0 && more+firmer > 0 && more >= firmer && covers[l] == 0 && len(live[l]) > 0 && lost.Scoper == "linear_project":
		return "A Linear project wins nothing by size over work its issues' units hold."
	case more > 0 && more+firmer > 0 && more >= firmer:
		return "The unit grouping more of the work wins."
	case firmer > 0 && firmer+more > 0:
		return "The firmer link wins: " + cmp.Or(scoperNames[won.Scoper], won.Scoper) + "."
	case won.Chosen && won.Choice != "" && (!lost.Chosen || lost.Choice == ""):
		return "The unit chosen before stays."
	case won.CreatedAt.Before(lost.CreatedAt):
		return "The unit made first wins."
	}
	return "Both rank the same; the choice keeps to one."
}

// coverage is how much open work u holds (live), as a share of the most a
// unit holds (MaxUnitPullRequests). A sprint, a slice of time rather than of
// the work, gets none while a firmer unit holds any of its open work, so a
// big sprint never outweighs the goals, issues or features its work belongs
// to; a Linear project none while one of its issues' units (issues) does,
// so an issue unit always wins over its project unit.
func coverage(u Unit, live []Ref, firmest map[Ref]float64, issues map[Ref]bool) float64 {
	if u.Scoper == "time_window" && slices.ContainsFunc(live, func(ref Ref) bool { return firmest[ref] > firmness[u.Scoper] }) {
		return 0
	}
	if u.Scoper == "linear_project" && slices.ContainsFunc(live, func(ref Ref) bool { return issues[ref] }) {
		return 0
	}
	return min(1, float64(len(live))/MaxUnitPullRequests)
}

// score is a candidate's score: how firm its scoper's links are, plus its
// weighed coverage, less its penalties, plus the current choice's bonus.
func score(u Unit, coverage float64) float64 {
	s := firmness[u.Scoper] + coverageWeight*coverage
	if isSplit(u) {
		s -= splitPenalty
	}
	if isCatchAll(u) {
		s -= catchAllPenalty
	}
	if u.Chosen && u.Choice != "" {
		s += stickyBonus
	}
	return s
}

func isSplit(u Unit) bool { return splitTitle.MatchString(u.Title) }
func isCatchAll(u Unit) bool {
	return u.Scoper == "linear_project" && catchAllTitle.MatchString(u.Title)
}

// whole reports whether u is a unit of whole work: not a sprint, a split
// or a catch-all.
func whole(u Unit) bool { return u.Scoper != "time_window" && !isSplit(u) && !isCatchAll(u) }

// contains reports whether outer, a whole unit with two or more open pull
// requests, holds all of inner's open work and more, which raises it over
// inner (Choose).
func contains(outer Unit, outerLive, innerLive []Ref) bool {
	return len(outerLive) >= 2 && whole(outer) && len(innerLive) > 0 && len(innerLive) < len(outerLive) && holdsAll(outerLive, innerLive)
}

// holdsAll reports whether outer holds every ref of inner.
func holdsAll(outer, inner []Ref) bool {
	return !slices.ContainsFunc(inner, func(r Ref) bool { return !slices.Contains(outer, r) })
}

func pullNumber(ref Ref) int {
	var n int
	_, _ = fmt.Sscan(ref.ID, &n)
	return n
}

// scoperNames name the scopers in a choice; a scoper not named here is
// named as it is.
var scoperNames = map[string]string{
	"session":        "agent session",
	"feature":        "feature",
	"linear_issue":   "Linear issue",
	"linear_project": "Linear project",
	"time_window":    "sprint",
}

// describe names a unit in a choice: its title and scoper, or that the
// person kept or changed it.
func describe(u Unit) string {
	by := cmp.Or(scoperNames[u.Scoper], u.Scoper)
	if u.TakenFrom != "" {
		by = cmp.Or(scoperNames[u.TakenFrom], u.TakenFrom) + ", yours"
	}
	return fmt.Sprintf("%q (%s)", cmp.Or(strings.TrimSpace(u.Title), "Review unit"), by)
}

// Alternatives returns the live units not chosen that share open work (an
// open pull request or a commit) with unit u, oldest first: the other ways
// its work was grouped, each with its Choice. One sharing only merged or
// closed pull requests is about other work. A group has none.
func (s *Store) Alternatives(ctx context.Context, u Unit) ([]Unit, error) {
	if u.isGroup() {
		return []Unit{}, nil
	}
	done, err := s.doneWork(ctx, u.Repository, u.Members)
	if err != nil {
		return nil, err
	}
	open := openWork(u.Members, done)
	if len(open) == 0 {
		return []Unit{}, nil
	}
	held, args := holding(open)
	alternatives, err := s.queryUnitsIn(ctx, liveUnits, `repository=? AND chosen=0 AND id<>? AND `+scoperUnits+` AND `+held,
		append([]any{u.Repository, u.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	// One of fewer than two pull requests would be no unit to switch to.
	return s.shown(ctx, alternatives)
}

// Candidates returns the repository's live units but the groups', chosen or
// not: those Choose chooses among.
func (s *Store) Candidates(ctx context.Context, repository string) ([]Unit, error) {
	return s.queryUnitsIn(ctx, liveUnits, `repository=? AND `+scoperUnits, strings.ToLower(strings.TrimSpace(repository)))
}

// ChooseUnits runs Choose over the repository's candidates and saves each
// unit's choice. It reports whether a choice changed.
func (s *Store) ChooseUnits(ctx context.Context, repository string, open map[int]bool) (bool, error) {
	repository = strings.ToLower(strings.TrimSpace(repository))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := readUnits(ctx, tx, liveUnits, `repository=? AND `+scoperUnits, repository)
	if err != nil {
		return false, err
	}
	changed := false
	for i, u := range Choose(units, open) {
		if u.Chosen == units[i].Chosen && u.Choice == units[i].Choice {
			continue
		}
		changed = changed || u.Chosen != units[i].Chosen
		if _, err := tx.ExecContext(ctx, `UPDATE units SET chosen=?, choice=? WHERE id=?`, u.Chosen, u.Choice, u.ID); err != nil {
			return false, err
		}
	}
	return changed, tx.Commit()
}
