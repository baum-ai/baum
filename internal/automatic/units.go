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
	// so it is retried at most once.
	Retried string `json:"retried,omitempty"`
}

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

// membersCurrent reports whether each open member is ready for review and
// its own review is of its current head. A draft waits: marking it ready
// does not change the unit's key.
func membersCurrent(ctx context.Context, open []int, prs map[int]prState, clone repos.Clone, reviewed func(context.Context, repos.Clone, int) (string, error)) bool {
	for _, n := range open {
		if prs[n].Draft {
			return false
		}
		if head, err := reviewed(ctx, clone, n); err != nil || head != prs[n].Head {
			return false
		}
	}
	return true
}

// reviewUnits queues the automatic reviews of review units that changed, at
// most room of them. A unit's review is generated once its members' own
// reviews are current, again after a member joins or leaves, closes, merges
// or gets a push, and follows the review updates choice: with "first push
// only" a unit that has a review keeps it. A unit with fewer than two pull
// requests, or no open one, gets none, and units made before automatic
// generation was enabled for their repository are not caught up. The job is
// a group job of the unit (jobs.Local's prepareGroup decides its members),
// so it runs once for the same members and heads and waits for, and follows,
// its members as any group job does.
func (s *Scheduler) reviewUnits(ctx context.Context, v view, now time.Time, room int) {
	if s.Groups == nil {
		return
	}
	reviewed := s.Reviewed
	if reviewed == nil {
		reviewed = SavedHead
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
			if len(members) < reviewgroups.MinMembers {
				continue
			}
			key, open, covered := unitKey(members, view.prs)
			if len(open) == 0 || !covered {
				continue
			}
			s.mu.Lock()
			var st unitState
			known := false
			if rs := s.load().Repositories[name]; rs != nil && rs.Units[u.ID] != nil {
				st, known = *rs.Units[u.ID], true
			}
			s.mu.Unlock()
			switch {
			case !known && u.CreatedAt.Before(view.since):
				s.settleUnit(name, u.ID, key)
				continue
			case st.Done == key || now.Before(st.RetryAt):
				continue
			}
			if v.prefs.ReviewUpdates() == repos.UpdatesOnOpen {
				summary, err := s.Groups.Summary(ctx, u.ID)
				if err == nil && summary.VersionCount > 0 {
					s.settleUnit(name, u.ID, key)
					continue
				}
			}
			if room <= 0 || !membersCurrent(ctx, open, view.prs, clone, reviewed) {
				continue
			}
			job, err := s.Queue.SubmitAutomatic(ctx, jobs.AutomaticRequest{Item: jobs.Item{Clone: clone.ID, Group: u.ID}, Repository: clone.Repository, Trigger: jobs.TriggerUnitChanged})
			var notAutomatic *jobs.NotAutomaticError
			var notAllowed *jobs.NotAllowedError
			switch {
			case err == nil:
				s.log().Info("queued an automatic unit review", "repository", name, "unit", u.ID, "job", job.ID)
				room--
				s.settleUnit(name, u.ID, key)
			case errors.Is(err, jobs.ErrDuplicate), errors.Is(err, reviewgroups.ErrOnePullRequest), errors.Is(err, reviewgroups.ErrTooManyPullRequests), errors.As(err, &notAutomatic):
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
				s.retryUnit(name, u.ID, key, now)
			}
		}
		s.forgetUnits(name, live)
	}
}

// settleUnit records that unit id needs no review until its key changes.
func (s *Scheduler) settleUnit(name, id, key string) {
	s.editUnit(name, id, func(st *unitState) { *st = unitState{Done: key, Retried: st.Retried} })
}

// retryUnit counts a failed submission of the unit's key: it is tried again
// later, and given up until the key changes after maxAttempts.
func (s *Scheduler) retryUnit(name, id, key string, now time.Time) {
	s.editUnit(name, id, func(st *unitState) {
		st.Attempts++
		if st.Attempts >= maxAttempts {
			*st = unitState{Done: key, Retried: st.Retried}
			return
		}
		st.RetryAt = now.Add(time.Duration(1<<st.Attempts) * time.Minute)
	})
}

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
