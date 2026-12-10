package automatic

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/jobs"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
)

// withUnits gives the harness a review unit store; unit saves the session
// scoper's units of org/repo, each a list of pull requests, and returns
// their IDs. A unit keeps its ID across calls by position.
func withUnits(t *testing.T, h *harness) (unit func(members ...[]int) []string, groups *reviewgroups.Store) {
	t.Helper()
	groups, err := reviewgroups.Open(filepath.Join(h.dir, "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	h.exec.groups = groups
	h.exec.saved = h.reviewed
	h.scheduler.Groups = groups
	var ids []string
	return func(members ...[]int) []string {
		t.Helper()
		units := make([]reviewgroups.Unit, len(members))
		for i, numbers := range members {
			if i < len(ids) {
				units[i].ID = ids[i]
			}
			units[i].Title = "Ship notes"
			for _, n := range numbers {
				units[i].Members = append(units[i].Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"})
			}
		}
		saved, err := groups.ReplaceUnits(context.Background(), "org/repo", "session", units)
		if err != nil {
			t.Fatal(err)
		}
		ids = ids[:0]
		for _, u := range saved {
			ids = append(ids, u.ID)
		}
		return ids
	}, groups
}

// hold makes the fake jobs wait until release, so a member's review stays
// in flight.
func (h *harness) hold() (release func()) {
	h.exec.block = make(chan struct{})
	return func() {
		close(h.exec.block)
		h.waitIdle()
		h.exec.block = nil
	}
}

// authored are open pull requests the viewer wrote, active now.
func (h *harness) authored(heads ...string) []pr {
	out := make([]pr, len(heads))
	for i, head := range heads {
		out[i] = pr{number: i + 1, head: head, authored: true, updated: h.now}
	}
	return out
}

// A unit's review is generated once its members' automatic reviews are done,
// and again after a member joins, gets a push (its review first) or closes
// unmerged; a member merging changes nothing it reviewed.
func TestUnitReviewFollowsItsMembers(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1", "c1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2], h.reviewed[3] = "a1", "b1", "c1"
	unit([]int{1, 2})
	h.pass()
	first := "org/repo#group@1@a1,2@b1:unit_changed"
	h.want(first)
	h.waitIdle()
	h.pass()
	h.want(first)

	// A member joins.
	unit([]int{1, 2, 3})
	h.pass()
	joined := "org/repo#group@1@a1,2@b1,3@c1:unit_changed"
	h.want(first, joined)
	h.waitIdle()

	// A push: the member's review first, then the unit's.
	release := h.hold()
	open[1].head = "b2"
	h.observe(open...)
	h.pass()
	member := "org/repo#2@b2:new_head"
	h.want(first, joined, member)
	h.pass()
	h.want(first, joined, member)
	h.reviewed[2] = "b2"
	release()
	h.pass()
	pushed := "org/repo#group@1@a1,2@b2,3@c1:unit_changed"
	h.want(first, joined, member, pushed)
	h.waitIdle()

	// #3 closes unmerged and leaves the review.
	h.exec.closed = map[int]bool{3: true}
	h.observe(open[0], open[1])
	h.pass()
	left := "org/repo#group@1@a1,2@b2:unit_changed"
	h.want(first, joined, member, pushed, left)
	h.waitIdle()

	// #2 merges: it stays, at the head reviewed.
	h.observe(open[0])
	h.pass()
	h.pass()
	h.want(first, joined, member, pushed, left)
}

// Only chosen units are reviewed: a feature unit holding the same pull
// requests as the session's loses to it and queues nothing.
func TestOnlyChosenUnitsAreReviewed(t *testing.T) {
	h := newHarness(t)
	unit, groups := withUnits(t, h)
	open := h.authored("a1", "b1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	ids := unit([]int{1, 2})
	ctx := context.Background()
	if _, err := groups.ReplaceUnits(ctx, "org/repo", "feature", []reviewgroups.Unit{{Title: "Notes", Members: []reviewgroups.Member{
		{Ref: reviewgroups.PullRequestRef(1)}, {Ref: reviewgroups.PullRequestRef(2)}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := groups.ChooseUnits(ctx, "org/repo", map[int]bool{1: true, 2: true}); err != nil {
		t.Fatal(err)
	}
	h.pass()
	h.waitIdle()
	h.pass()
	h.want("org/repo#group@1@a1,2@b1:unit_changed")
	for _, j := range h.queue.List() {
		if j.Group != "" && j.Group != ids[0] {
			t.Fatalf("a unit not chosen was reviewed: %+v", j)
		}
	}
}

// A member GitHub shows at a newer head than discovery did is reviewed
// before the unit, which never reads its older review at the new head.
func TestUnitReviewWaitsForAPushDiscoveryHasNotSeen(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	unit([]int{1, 2})
	h.exec.setHead(2, "b2", false)
	h.pass()
	h.want()
	release := h.hold()
	open[1].head = "b2"
	h.observe(open...)
	h.now = h.now.Add(2 * time.Minute)
	h.pass()
	member := "org/repo#2@b2:new_head"
	h.want(member)
	h.reviewed[2] = "b2"
	release()
	h.pass()
	h.want(member, "org/repo#group@1@a1,2@b2:unit_changed")
}

// A member automatic generation does not review (not covered, or first push
// only) is read at its latest saved review rather than waited for.
func TestUnitReviewReadsMembersAutomaticGenerationDoesNotReview(t *testing.T) {
	for _, onOpen := range []bool{false, true} {
		h := newHarness(t)
		if onOpen {
			h.registry.set(func(p *repos.Preferences, _ *repos.Settings) { p.Updates = repos.UpdatesOnOpen })
		}
		unit, _ := withUnits(t, h)
		open := h.authored("a1", "b1")
		if !onOpen {
			open[1].authored = false
		}
		h.observe(open...)
		h.reviewed[1], h.reviewed[2] = "a1", "b1"
		open[1].head = "b2"
		h.observe(open...)
		unit([]int{1, 2})
		h.pass()
		h.want("org/repo#group@1@a1,2@b2:unit_changed")
	}
}

// With reviews following the first push only, a unit that has a review
// keeps it.
func TestUnitReviewFollowsFirstPushOnly(t *testing.T) {
	h := newHarness(t)
	h.registry.set(func(p *repos.Preferences, _ *repos.Settings) { p.Updates = repos.UpdatesOnOpen })
	unit, groups := withUnits(t, h)
	open := h.authored("a1", "b1")
	h.observe(open...)
	id := unit([]int{1, 2})[0]
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	h.pass()
	first := "org/repo#group@1@a1,2@b1:unit_changed"
	h.want(first)
	h.waitIdle()
	// The fake run writes no version; the unit's first review is stored.
	document, err := json.Marshal(map[string]any{
		"review": map[string]any{"repository": "org/repo", "pull_request": 1, "version": 1},
		"stack":  map[string]any{"title": "Ship notes", "members": []reviewgroups.ReviewedMember{{Number: 1, HeadSHA: "a1", ReviewVersion: 1}, {Number: 2, HeadSHA: "b1", ReviewVersion: 1}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := groups.Put(context.Background(), id, 0, store.Version{Metadata: store.Metadata{Version: 1}, Document: document}); err != nil {
		t.Fatal(err)
	}
	open[1].head = "b2"
	h.observe(open...)
	h.pass()
	h.pass()
	h.want(first)
}

// A unit seen for the first time is reviewed only if a member had activity
// within the catch-up window, and units made before automatic generation
// was enabled are not caught up; both follow their members' later pushes. A
// unit of one pull request, or whose members automatic generation does not
// cover, gets no review.
func TestUnitsWithoutAutomaticReviews(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := []pr{{number: 1, head: "a1", authored: true, updated: h.now.Add(-8 * 24 * time.Hour)}, {number: 2, head: "b1", authored: true, updated: h.now.Add(-8 * 24 * time.Hour)}, {number: 3, head: "c1", updated: h.now}, {number: 4, head: "d1", updated: h.now}}
	h.observe(open...)
	h.reviewed[1], h.reviewed[2], h.reviewed[3], h.reviewed[4] = "a1", "b1", "c1", "d1"
	unit([]int{1, 2}, []int{1}, []int{3, 4})
	h.pass()
	h.want()
	release := h.hold()
	open[0].head, open[0].updated, open[2].head = "a2", h.now, "c2"
	h.observe(open...)
	h.pass()
	member := "org/repo#1@a2:new_head"
	h.want(member)
	h.reviewed[1], h.reviewed[3] = "a2", "c2"
	release()
	h.pass()
	h.want(member, "org/repo#group@1@a2,2@b1:unit_changed")
}

// A unit waits for a draft member to be marked ready, though its key does
// not change then, also when GitHub shows the draft before discovery does.
func TestUnitReviewWaitsForADraftMember(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1")
	open[1].draft = true
	h.observe(open...)
	unit([]int{1, 2})
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	h.pass()
	h.want()
	open[1].draft = false
	h.observe(open...)
	h.exec.setHead(2, "b1", true)
	h.pass()
	h.want()
	h.exec.setHead(2, "b1", false)
	h.now = h.now.Add(2 * time.Minute)
	h.pass()
	h.want("org/repo#group@1@a1,2@b1:unit_changed")
}

// A unit review a daemon stop or restart interrupted is submitted again,
// once.
func TestInterruptedUnitReviewIsRetriedOnce(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	h.exec.block = make(chan struct{})
	h.exec.started = make(chan struct{}, 10)
	open := h.authored("a1", "b1")
	h.observe(open...)
	unit([]int{1, 2})
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	h.pass()
	<-h.exec.started
	restart := func() {
		groups := h.scheduler.Groups
		h.stop()
		h.scheduler.Groups = groups
		h.observe(open...)
		h.pass()
		h.pass()
	}
	restart()
	unitJob := "org/repo#group@1@a1,2@b1:unit_changed"
	h.want(unitJob, unitJob)
	<-h.exec.started
	restart()
	h.want(unitJob, unitJob)
	close(h.exec.block)
}

// A unit review refused before it started because a member turned draft is
// submitted again once the member is ready, once for that job.
func TestRefusedUnitReviewIsPutBackOnce(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1", "c1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2], h.reviewed[3] = "a1", "b1", "c1"
	unit([]int{1, 2})
	// #3's review takes the one slot, so the unit's waits in line.
	release := h.hold()
	open[2].head = "c2"
	h.observe(open...)
	h.pass()
	member, unitJob := "org/repo#3@c2:new_head", "org/repo#group@1@a1,2@b1:unit_changed"
	h.want(member, unitJob)
	h.exec.setHead(2, "b1", true)
	release()
	refused := 0
	for _, j := range h.queue.List() {
		if j.Group != "" && j.State == "cancelled" && j.Reason == jobs.ReasonDraft {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("jobs %+v, want the unit's refused as a draft", h.queue.List())
	}
	h.exec.setHead(2, "b1", false)
	h.pass()
	h.want(member, unitJob, unitJob)
	h.waitIdle()
	h.pass()
	h.want(member, unitJob, unitJob)
}

// A member without a saved review that automatic generation does not review
// settles the unit until it changes, without retries.
func TestUnitWithAMemberNobodyReviewsSettles(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1")
	open[1].authored = false
	h.observe(open...)
	h.reviewed[1] = "a1"
	unit([]int{1, 2})
	h.pass()
	h.want()
	h.reviewed[2] = "b1"
	h.now = h.now.Add(time.Hour)
	h.pass()
	h.want()
	release := h.hold()
	open[0].head = "a2"
	h.observe(open...)
	h.pass()
	member := "org/repo#1@a2:new_head"
	h.want(member)
	h.reviewed[1] = "a2"
	release()
	h.pass()
	h.want(member, "org/repo#group@1@a2,2@b1:unit_changed")
}

// A queued unit review whose member moved before it ran ends without running
// (members_moved) rather than reading the member's older review at the new
// head; the unit is reviewed at the new heads once that member's review is
// done.
func TestUnitReviewWhoseMemberMovedWaitsForItsReview(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1", "c1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2], h.reviewed[3] = "a1", "b1", "c1"
	unit([]int{1, 2})
	// #3's review takes the one slot, so the unit's waits in line.
	release := h.hold()
	open[2].head = "c2"
	h.observe(open...)
	h.pass()
	third, stale := "org/repo#3@c2:new_head", "org/repo#group@1@a1,2@b1:unit_changed"
	h.want(third, stale)
	// #2 is pushed before discovery sees it.
	h.exec.setHead(2, "b2", false)
	release()
	moved := 0
	for _, j := range h.queue.List() {
		if j.Group != "" && j.State == "cancelled" && j.Reason == jobs.ReasonMembersMoved {
			moved++
		}
	}
	if moved != 1 {
		t.Fatalf("jobs %+v, want the unit's ended as members moved", h.queue.List())
	}
	// Until discovery sees the push, the unit is not reviewed at it.
	h.pass()
	h.want(third, stale)
	release = h.hold()
	open[1].head = "b2"
	h.observe(open...)
	h.now = h.now.Add(time.Hour)
	h.pass()
	member := "org/repo#2@b2:new_head"
	h.want(third, stale, member)
	h.reviewed[2] = "b2"
	release()
	h.pass()
	h.want(third, stale, member, "org/repo#group@1@a1,2@b2:unit_changed")
}

// until waits for cond on the queue's jobs.
func (h *harness) until(cond func([]jobs.Job) bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond(h.queue.List()) {
		if time.Now().After(deadline) {
			h.t.Fatalf("jobs %+v", h.queue.List())
		}
		time.Sleep(time.Millisecond)
	}
}

// count is how many of jobs are in state with reason ("" for any).
func count(jobs []jobs.Job, state, reason string) int {
	n := 0
	for _, j := range jobs {
		if j.State == state && (reason == "" || j.Reason == reason) {
			n++
		}
	}
	return n
}

// A unit whose review ended twice because a member moved is put back once,
// for its latest such job: idle passes then read nothing from GitHub.
func TestUnitReviewMovedTwiceIsPutBackOnce(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1", "c1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2], h.reviewed[3] = "a1", "b1", "c1"
	unit([]int{1, 2})
	h.exec.block = make(chan struct{})
	step := func() { h.exec.block <- struct{}{} }
	moved := func(n int) func([]jobs.Job) bool {
		return func(list []jobs.Job) bool { return count(list, "cancelled", jobs.ReasonMembersMoved) == n }
	}
	for i, head := range []string{"b2", "b3"} {
		// #3's review takes the one slot and the unit's waits behind it;
		// #2 is pushed before the unit's runs.
		open[2].head = "c" + strconv.Itoa(i+2)
		h.observe(open...)
		h.now = h.now.Add(time.Hour)
		h.pass()
		h.until(func(list []jobs.Job) bool { return count(list, "running", "") == 1 && count(list, "queued", "") == 1 })
		h.exec.setHead(2, head, false)
		step()
		h.until(moved(i + 1))
		// Discovery sees the push and the member's review runs.
		open[1].head = head
		h.observe(open...)
		h.now = h.now.Add(time.Hour)
		h.pass()
		h.reviewed[2] = head
		step()
		h.until(func(list []jobs.Job) bool { return count(list, "running", "")+count(list, "queued", "") == 0 })
	}
	// The unit is reviewed at the last heads.
	close(h.exec.block)
	h.pass()
	h.waitIdle()
	h.exec.block = nil
	done := 0
	for _, j := range h.queue.List() {
		if j.Group != "" && j.State == "completed" {
			done++
			if j.Members != "1@a1,2@b3" {
				t.Fatalf("unit reviewed at %s", j.Members)
			}
		}
	}
	if done != 1 {
		t.Fatalf("jobs %+v, want one unit review", h.queue.List())
	}
	h.exec.mu.Lock()
	before := h.exec.prepares
	h.exec.mu.Unlock()
	h.pass()
	h.pass()
	h.pass()
	h.exec.mu.Lock()
	after := h.exec.prepares
	h.exec.mu.Unlock()
	if after != before {
		t.Fatalf("idle passes prepared %d jobs", after-before)
	}
}

// A unit with commits without a pull request is reviewed with one pull
// request, and again when a commit joins after its pull request merged: only
// its review covers the commits. One first seen with nothing open waits for
// its next change.
func TestUnitWithCommitsIsReviewedAfterItsPullRequestsMerge(t *testing.T) {
	h := newHarness(t)
	_, groups := withUnits(t, h)
	h.observe(h.authored("a1", "b1")...)
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	member := func(sha string) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: sha}, Method: "test", Confidence: 1, Reason: "landed"}
	}
	pull := func(n int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "merged"}
	}
	sprint := reviewgroups.Unit{Title: "Sprint", Members: []reviewgroups.Member{pull(1), pull(2), member("c1")}}
	// One pull request beside commits is no unit: it gets no review.
	small := reviewgroups.Unit{Title: "Small sprint", Members: []reviewgroups.Member{pull(1), member("c9")}}
	saved, err := groups.ReplaceUnits(context.Background(), "org/repo", "time_window", []reviewgroups.Unit{sprint, small})
	if err != nil {
		t.Fatal(err)
	}
	h.pass()
	first := "org/repo#group@1@a1,2@b1;c1:unit_changed"
	h.want(first)
	h.waitIdle()

	// #1 and #2 merge; then a commit lands.
	h.observe()
	h.pass()
	h.want(first)
	sprint.ID, small.ID = saved[0].ID, saved[1].ID
	sprint.Members = append(sprint.Members, member("c2"))
	if _, err := groups.ReplaceUnits(context.Background(), "org/repo", "time_window", []reviewgroups.Unit{sprint, small}); err != nil {
		t.Fatal(err)
	}
	h.pass()
	h.want(first, "org/repo#group@1@a1,2@b1;c1,c2:unit_changed")
	h.waitIdle()

	// A unit first seen with nothing open waits.
	late := reviewgroups.Unit{Title: "Earlier sprint", Members: []reviewgroups.Member{pull(1), pull(2), member("c0")}}
	if _, err := groups.ReplaceUnits(context.Background(), "org/repo", "time_window", []reviewgroups.Unit{sprint, small, late}); err != nil {
		t.Fatal(err)
	}
	h.pass()
	h.want(first, "org/repo#group@1@a1,2@b1;c1,c2:unit_changed")
}

// A unit with commits whose open pull requests automatic generation does not
// cover is not reviewed automatically.
func TestUnitWithCommitsFollowsAutomaticCoverage(t *testing.T) {
	h := newHarness(t)
	_, groups := withUnits(t, h)
	h.observe(pr{number: 3, head: "c1", updated: h.now}, pr{number: 4, head: "d1", updated: h.now})
	h.reviewed[3], h.reviewed[4] = "c1", "d1"
	sprint := reviewgroups.Unit{Title: "Sprint", Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(3), Method: "test", Confidence: 1, Reason: "open"},
		{Ref: reviewgroups.PullRequestRef(4), Method: "test", Confidence: 1, Reason: "open"},
		{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: "c1"}, Method: "test", Confidence: 1, Reason: "landed"}}}
	if _, err := groups.ReplaceUnits(context.Background(), "org/repo", "time_window", []reviewgroups.Unit{sprint}); err != nil {
		t.Fatal(err)
	}
	h.pass()
	h.want()
}

// A unit of one pull request is no unit and gets no review; once a second
// joins, it is reviewed.
func TestUnitIsReviewedOnceASecondPullRequestJoins(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := h.authored("a1", "b1")
	h.observe(open...)
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	unit([]int{1})
	h.pass()
	h.want()
	unit([]int{1, 2})
	h.pass()
	h.want("org/repo#group@1@a1,2@b1:unit_changed")
}
