package automatic

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/jobs"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// unitState is what the scheduler remembers of a review unit: the members
// and open heads (unitKey) it last queued a review for, or found needed none.
type unitState struct {
	Done     string    `json:"done,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	RetryAt  time.Time `json:"retry_at,omitzero"`
	// Retried is the interrupted automatic job of the unit already put back,
	// so it is retried at most once; Refused is the job refused before it
	// started (a member turned draft) already put back.
	Retried string `json:"retried,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// unitCatchUp is how recent a member's activity must be for a unit seen for
// the first time to be reviewed, as decisionlog.FeatureLookback bounds the
// work sessions link to: after an upgrade, older units wait for their next
// change instead of all being reviewed at once.
const unitCatchUp = 7 * 24 * time.Hour

// unitKey is a unit's pull request members, each open one with its current
// head: a member joining or leaving, closing, merging or getting a push
// changes it. open are the open members; covered reports that automatic
// generation covers one of them.
func unitKey(members []int, prs map[int]prState) (key string, open []int, covered bool) {
	parts := make([]string, len(members))
	for i, n := range members {
		parts[i] = strconv.Itoa(n)
		if pr, ok := prs[n]; ok {
			open = append(open, n)
			parts[i] += "@" + pr.Head
			covered = covered || pr.Eligible
		}
	}
	return strings.Join(parts, ","), open, covered
}

// membersReady reports whether a unit's review can read its open members:
// none is a draft, and none has an automatic review pending (covered and
// waiting for a pass) or a review queued or running (busy). A member that
// automatic generation does not review again is read at its latest saved
// review.
func membersReady(open []int, prs map[int]prState, busy map[int]bool) bool {
	for _, n := range open {
		if pr := prs[n]; pr.Draft || (pr.Eligible && pr.Pending != "") || busy[n] {
			return false
		}
	}
	return true
}

// recentlyActive reports whether an open member had activity within
// unitCatchUp of now; known is false while no snapshot has dated them.
func recentlyActive(open []int, prs map[int]prState, now time.Time) (active, known bool) {
	for _, n := range open {
		if updated := prs[n].Updated; !updated.IsZero() {
			known = true
			active = active || now.Sub(updated) < unitCatchUp
		}
	}
	return active, known
}

// reviewUnits queues the automatic reviews of review units that changed, at
// most room of them. A unit's review is generated once its members' own
// automatic reviews are done, again after a member joins or leaves, closes,
// merges or gets a push, and follows the review updates choice: with "first
// push only" a unit that has a review keeps it. A member automatic generation
// does not review again (not covered, first push only, or its review failed)
// is read at its latest saved review. A unit with fewer than two pull
// requests, or no open one, gets none. A unit seen for the first time is
// reviewed only if a member had activity within unitCatchUp, and units made
// before automatic generation was enabled for their repository are not
// caught up. The job is a group job of the unit (jobs.Local's prepareGroup
// decides its members), so it runs once for the same members and heads and
// waits for, and follows, its members as any group job does.
func (s *Scheduler) reviewUnits(ctx context.Context, v view, now time.Time, room int) {
	if s.Groups == nil {
		return
	}
	busy := map[string]map[int]bool{}
	for _, j := range s.Queue.Current() {
		if j.Group == "" && j.Kind == "" && (j.State == "queued" || j.State == "running") {
			name := strings.ToLower(j.Repository)
			if busy[name] == nil {
				busy[name] = map[int]bool{}
			}
			busy[name][j.PR] = true
		}
	}
	type repoView struct {
		since time.Time
		prs   map[int]prState
	}
	views := map[string]repoView{}
	s.mu.Lock()
	for name, rs := range s.load().Repositories {
		if rs.AwaitingBaseline || !v.repos[name].clone.Available {
			continue
		}
		prs := make(map[int]prState, len(rs.PRs))
		for n, pr := range rs.PRs {
			prs[n] = *pr
		}
		views[name] = repoView{rs.Since, prs}
	}
	s.mu.Unlock()
	names := make([]string, 0, len(views))
	for name := range views {
		names = append(names, name)
	}
	slices.Sort(names)
repositories:
	for _, name := range names {
		units, err := s.Groups.Units(ctx, name, "")
		if err != nil {
			s.log().Warn("review units not read", "repository", name, "error", err)
			continue
		}
		clone := v.repos[name].clone
		view := views[name]
		live := map[string]bool{}
		for _, u := range units {
			if ctx.Err() != nil || (s.Hold != nil && s.Hold()) {
				return
			}
			live[u.ID] = true
			members := u.PullRequests()
			if len(members) < u.MinPullRequests() {
				continue
			}
			key, open, covered := unitKey(members, view.prs)
			// Commits without a pull request never move, but one that joins
			// is reviewed with the unit (jobs.Prepared.Commits).
			commits := u.Commits()
			if len(commits) > 0 {
				key += ";" + strings.Join(commits, ",")
			}
			// Only the unit's review covers its commits, so a unit with
			// commits is reviewed once its pull requests merged too, as a
			// finished sprint; one with open pull requests automatic
			// generation does not cover is not.
			if (len(open) > 0 && !covered) || (len(open) == 0 && len(commits) == 0) {
				continue
			}
			s.mu.Lock()
			var st unitState
			known := false
			if rs := s.load().Repositories[name]; rs != nil && rs.Units[u.ID] != nil {
				st, known = *rs.Units[u.ID], true
			}
			s.mu.Unlock()
			if !known && len(open) == 0 {
				// First seen with nothing open: it waits for its next change.
				s.settleUnit(name, u.ID, key)
				continue
			}
			if !known {
				active, dated := recentlyActive(open, view.prs, now)
				if !dated {
					continue
				}
				if !active || u.CreatedAt.Before(view.since) {
					s.settleUnit(name, u.ID, key)
					continue
				}
			}
			if st.Done == key || now.Before(st.RetryAt) {
				continue
			}
			if v.prefs.ReviewUpdates() == repos.UpdatesOnOpen {
				summary, err := s.Groups.Summary(ctx, u.ID)
				if err == nil && summary.VersionCount > 0 {
					s.settleUnit(name, u.ID, key)
					continue
				}
			}
			if room <= 0 || !membersReady(open, view.prs, busy[name]) {
				continue
			}
			heads := map[int]string{}
			for _, n := range open {
				heads[n] = view.prs[n].Head
			}
			job, err := s.Queue.SubmitAutomatic(ctx, jobs.AutomaticRequest{Item: jobs.Item{Clone: clone.ID, Group: u.ID}, Repository: clone.Repository, MemberHeads: heads, Trigger: jobs.TriggerUnitChanged})
			var notAutomatic *jobs.NotAutomaticError
			var notAllowed *jobs.NotAllowedError
			var needsReviews *jobs.MembersNeedReviewsError
			switch {
			case err == nil:
				s.log().Info("queued an automatic unit review", "repository", name, "unit", u.ID, "job", job.ID)
				room--
				s.settleUnit(name, u.ID, key)
			case errors.Is(err, jobs.ErrHeadChanged), errors.As(err, &notAutomatic) && notAutomatic.Reason == jobs.ReasonDraft:
				// GitHub shows a member at a newer head, or a draft, before
				// discovery does: its review comes first. Tried again later,
				// by when discovery has usually seen it, never given up.
				s.retryUnit(name, u.ID, key, now, false)
			case errors.Is(err, jobs.ErrDuplicate), errors.Is(err, reviewgroups.ErrOnePullRequest), errors.Is(err, reviewgroups.ErrTooManyPullRequests), errors.As(err, &notAutomatic), errors.As(err, &needsReviews):
				// A member without a saved review that nothing reviews
				// automatically (needsReviews) will not get one meanwhile.
				s.settleUnit(name, u.ID, key)
			case errors.Is(err, jobs.ErrBusy):
				// Its queued or running review follows its members; the
				// next pass after it finishes settles this key.
			case errors.Is(err, jobs.ErrRestarting):
				return
			case errors.Is(err, jobs.ErrNeedsClone), errors.As(err, &notAllowed):
				continue repositories
			default:
				s.log().Warn("automatic unit review not queued", "repository", name, "unit", u.ID, "error", err)
				s.retryUnit(name, u.ID, key, now, true)
			}
		}
		s.forgetUnits(name, live)
	}
}

// settleUnit records that unit id needs no review until its key changes.
func (s *Scheduler) settleUnit(name, id, key string) {
	s.editUnit(name, id, func(st *unitState) { *st = unitState{Done: key, Retried: st.Retried, Refused: st.Refused} })
}

// retryUnit counts a refused submission of the unit's key: it is tried
// again later, backing off up to maxRetryWait, and with giveUp the key is
// given up after maxAttempts until it changes.
func (s *Scheduler) retryUnit(name, id, key string, now time.Time, giveUp bool) {
	s.editUnit(name, id, func(st *unitState) {
		st.Attempts++
		if giveUp && st.Attempts >= maxAttempts {
			*st = unitState{Done: key, Retried: st.Retried, Refused: st.Refused}
			return
		}
		st.RetryAt = now.Add(min(time.Duration(1<<min(st.Attempts, maxAttempts))*time.Minute, maxRetryWait))
	})
}

// maxRetryWait bounds how long a unit waits to be tried again.
const maxRetryWait = 30 * time.Minute

func (s *Scheduler) editUnit(name, id string, edit func(*unitState)) {
	s.lockState()
	defer s.unlockState()
	rs := s.load().Repositories[name]
	if rs == nil {
		return
	}
	if rs.Units == nil {
		rs.Units = map[string]*unitState{}
	}
	if rs.Units[id] == nil {
		rs.Units[id] = &unitState{}
	}
	edit(rs.Units[id])
	s.save()
}

// forgetUnits drops the state of a repository's units that are gone.
func (s *Scheduler) forgetUnits(name string, live map[string]bool) {
	s.lockState()
	defer s.unlockState()
	rs := s.load().Repositories[name]
	if rs == nil {
		return
	}
	changed := false
	for id := range rs.Units {
		if !live[id] {
			delete(rs.Units, id)
			changed = true
		}
	}
	if changed {
		s.save()
	}
}
