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
// coverageWeight, a split or a catch-all costs its penalty (a split's is
// more than the firmness between any two scopers, so a whole unit holding
// the same work beats a part cut from one), and the unit
// an earlier choice chose gets stickyBonus, so another candidate must be
// clearly better to replace it. A new unit, stored chosen until the next
// choice, gets no bonus: it has no Choice yet.
const (
	coverageWeight  = 6
	splitPenalty    = 5
	catchAllPenalty = 1
	stickyBonus     = 1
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
//   - A unit a person took over is always chosen, and a unit sharing any of
//     its work, done work too, never is; unless the person chose another
//     unit over it (Store.UseUnit), which leaves it as it is.
//   - The others are taken best score first, and a unit is chosen unless it
//     competes with one chosen before it. Ties go to the firmer scoper, then
//     the older unit, then the lower ID, so the choice is the same every
//     run.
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
	// firmest is the firmest scoper's firmness holding each piece of work.
	firmest := map[Ref]float64{}
	for i, u := range out {
		for _, ref := range all[i] {
			firmest[ref] = max(firmest[ref], firmness[u.Scoper])
		}
	}
	scores := make([]float64, len(out))
	var people, rest []int
	for i, u := range out {
		// A unit of the person's that another of theirs was chosen over
		// ("Use this grouping") stays as it is.
		if u.TakenFrom != "" && !u.Chosen {
			continue
		}
		if u.TakenFrom != "" {
			people = append(people, i)
			continue
		}
		scores[i] = score(u, coverage(u, live[i], firmest))
		rest = append(rest, i)
	}
	slices.SortStableFunc(rest, func(a, b int) int {
		return cmp.Or(
			cmp.Compare(scores[b], scores[a]),
			cmp.Compare(firmness[out[b].Scoper], firmness[out[a].Scoper]),
			out[a].CreatedAt.Compare(out[b].CreatedAt),
			strings.Compare(out[a].ID, out[b].ID))
	})
	// takenLive and takenAll name the chosen unit holding each piece of
	// work, of its open work and of all of it.
	takenLive, takenAll := map[Ref]int{}, map[Ref]int{}
	held := map[Ref]int{}
	winner := make([]int, len(out))
	for i := range winner {
		winner[i] = -1
	}
	for _, i := range append(people, rest...) {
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
			for _, ref := range all[i] {
				if j, ok := held[ref]; ok && winner[i] < 0 {
					winner[i] = j
				}
			}
		}
		out[i].Chosen = winner[i] < 0
		if !out[i].Chosen {
			out[i].Choice = describe(out[winner[i]]) + " was chosen over it."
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
		// A person's unit keeps all its work, done work too, from the rest.
		if out[i].TakenFrom != "" {
			for _, ref := range all[i] {
				held[ref] = i
			}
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

// coverage is how much open work u holds (live), as a share of the most a
// unit holds (MaxUnitPullRequests). A sprint, a slice of time rather than of
// the work, gets none while a firmer unit holds any of its open work, so a
// big sprint never outweighs the goals, issues or features its work belongs
// to.
func coverage(u Unit, live []Ref, firmest map[Ref]float64) float64 {
	if u.Scoper == "time_window" && slices.ContainsFunc(live, func(ref Ref) bool { return firmest[ref] > firmness[u.Scoper] }) {
		return 0
	}
	return min(1, float64(len(live))/MaxUnitPullRequests)
}

// score is a candidate's score: how firm its scoper's links are, plus its
// weighed coverage, less its penalties, plus the current choice's bonus.
func score(u Unit, coverage float64) float64 {
	s := firmness[u.Scoper] + coverageWeight*coverage
	if splitTitle.MatchString(u.Title) {
		s -= splitPenalty
	}
	if u.Scoper == "linear_project" && catchAllTitle.MatchString(u.Title) {
		s -= catchAllPenalty
	}
	if u.Chosen && u.Choice != "" {
		s += stickyBonus
	}
	return s
}

func pullNumber(ref Ref) int {
	var n int
	_, _ = fmt.Sscan(ref.ID, &n)
	return n
}

// describe names a unit in a choice: its title and scoper.
func describe(u Unit) string {
	return fmt.Sprintf("%q (%s)", cmp.Or(strings.TrimSpace(u.Title), "Review unit"), u.Scoper)
}

// Alternatives returns the live units not chosen that share a pull request
// or a commit with unit u, oldest first: the other ways its work was
// grouped, each with its Choice. A group has none.
func (s *Store) Alternatives(ctx context.Context, u Unit) ([]Unit, error) {
	if u.isGroup() {
		return []Unit{}, nil
	}
	return s.queryUnitsIn(ctx, liveUnits, `repository=? AND chosen=0 AND id<>? AND `+scoperUnits+`
AND id IN (SELECT unit_id FROM unit_members WHERE (type,ref) IN (SELECT type,ref FROM unit_members WHERE unit_id=? AND type IN (?,?)))`,
		u.Repository, u.ID, u.ID, string(MemberPullRequest), string(MemberCommit))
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
