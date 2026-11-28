package automatic

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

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

// A unit's review is generated once its members' own reviews are current,
// and again after a member joins, a member gets a push and its review is
// current again, or a member closes unmerged; a member merging changes
// nothing it reviewed.
func TestUnitReviewFollowsItsMembers(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := []pr{{number: 1, head: "a1", authored: true}, {number: 2, head: "b1", authored: true}, {number: 3, head: "c1", authored: true}}
	h.observe(open...)
	unit([]int{1, 2})
	h.pass()
	h.want()
	h.reviewed[1], h.reviewed[2], h.reviewed[3] = "a1", "b1", "c1"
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
	open[1].head = "b2"
	h.observe(open...)
	h.pass()
	member := "org/repo#2@b2:new_head"
	h.want(first, joined, member)
	h.waitIdle()
	h.pass()
	h.want(first, joined, member)
	h.reviewed[2] = "b2"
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

// With reviews following the first push only, a unit that has a review
// keeps it; one without gets its first.
func TestUnitReviewFollowsFirstPushOnly(t *testing.T) {
	h := newHarness(t)
	h.registry.set(func(p *repos.Preferences, _ *repos.Settings) { p.Updates = repos.UpdatesOnOpen })
	unit, groups := withUnits(t, h)
	open := []pr{{number: 1, head: "a1", authored: true}, {number: 2, head: "b1", authored: true}}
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
	h.reviewed[2] = "b2"
	h.pass()
	h.pass()
	h.want(first)
}

// Units made before automatic generation was enabled are not caught up, but
// follow their members' pushes; a unit of one pull request, or whose
// members automatic generation does not cover, gets no review.
func TestUnitsWithoutAutomaticReviews(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	unit([]int{1, 2}, []int{1}, []int{3, 4})
	h.now = time.Now().Add(time.Hour)
	open := []pr{{number: 1, head: "a1", authored: true}, {number: 2, head: "b1", authored: true}, {number: 3, head: "c1"}, {number: 4, head: "d1"}}
	h.observe(open...)
	h.reviewed[1], h.reviewed[2], h.reviewed[3], h.reviewed[4] = "a1", "b1", "c1", "d1"
	h.pass()
	h.want()
	open[0].head, open[2].head = "a2", "c2"
	h.observe(open...)
	h.pass()
	member := "org/repo#1@a2:new_head"
	h.want(member)
	h.waitIdle()
	h.reviewed[1], h.reviewed[3] = "a2", "c2"
	h.pass()
	h.want(member, "org/repo#group@1@a2,2@b1:unit_changed")
}

// A member's review kept for a newer head (review on change) is current at
// that head, so its unit does not wait for a review that will not come.
func TestSavedHeadCountsAKeptHead(t *testing.T) {
	ctx := context.Background()
	clone := repos.Clone{CommonDir: t.TempDir(), Repository: "org/repo"}
	versions, err := store.Open(clone.CommonDir, "", true)
	if err != nil {
		t.Fatal(err)
	}
	key := store.Key{Repository: "org/repo", Number: 1}
	if head, err := SavedHead(ctx, clone, 1); err != nil || head != "" {
		t.Fatalf("no review: %q %v", head, err)
	}
	document := []byte(`{"schema":"baum.review/1","review":{"repository":"org/repo","pull_request":1,"version":1,"head":"a1"},"summary":{"title":"t","text":"x"},"sections":[]}`)
	if err := versions.Put(ctx, key, store.Version{}, store.Version{Metadata: store.Metadata{Version: 1, Head: "a1"}, Document: document}); err != nil {
		t.Fatal(err)
	}
	if head, err := SavedHead(ctx, clone, 1); err != nil || head != "a1" {
		t.Fatalf("saved: %q %v", head, err)
	}
	if err := versions.KeepHead(ctx, key, 1, "a2", "base", "a comment", time.Now()); err != nil {
		t.Fatal(err)
	}
	if head, err := SavedHead(ctx, clone, 1); err != nil || head != "a2" {
		t.Fatalf("kept: %q %v", head, err)
	}
}

// A unit waits for a draft member to be marked ready, though its key does
// not change then.
func TestUnitReviewWaitsForADraftMember(t *testing.T) {
	h := newHarness(t)
	unit, _ := withUnits(t, h)
	open := []pr{{number: 1, head: "a1", authored: true}, {number: 2, head: "b1", authored: true, draft: true}}
	h.observe(open...)
	unit([]int{1, 2})
	h.reviewed[1], h.reviewed[2] = "a1", "b1"
	h.pass()
	h.want()
	open[1].draft = false
	h.observe(open...)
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
	open := []pr{{number: 1, head: "a1", authored: true}, {number: 2, head: "b1", authored: true}}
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
