package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/uistate"
	"github.com/baum-ai/baum/reviewv2"
)

// A group job is keyed by its group, never by a pull request: it runs beside
// the members' own jobs, and a second job of the same group waits on it as a
// pull request's does.
func TestGroupJobsAreKeyedByTheirGroup(t *testing.T) {
	q, f := newQueue(t)
	ctx := context.Background()
	group := estimate(t, q, "single", Item{Clone: "clone", Group: "g1"})
	jobs, err := q.Submit(ctx, group.ID, true, false)
	if err != nil {
		t.Fatal(err)
	}
	started := <-f.started
	if started.Group != "g1" || started.PR != 0 || jobs[0].Group != "g1" {
		t.Fatalf("group job %+v started as %+v", jobs[0], started)
	}
	member := estimate(t, q, "single", Item{Clone: "clone", PR: 1})
	if _, err := q.Submit(ctx, member.ID, true, false); err != nil {
		t.Fatalf("a member's own job waited on the group's: %v", err)
	}
	again := estimate(t, q, "single", Item{Clone: "clone", Group: "g1"})
	if _, err := q.Submit(ctx, again.ID, true, false); err == nil {
		t.Fatal("a second job of a running group was accepted")
	}
	other := estimate(t, q, "single", Item{Clone: "clone", Group: "g2"})
	if _, err := q.Submit(ctx, other.ID, true, false); err != nil {
		t.Fatalf("another group's job was refused: %v", err)
	}
	f.release <- struct{}{}
	waitState(t, q, jobs[0].ID, "completed")
}

// Generating a group whose members lack reviews queues theirs, and the
// group's job runs after them.
func TestGroupGenerationReviewsMembersFirst(t *testing.T) {
	f := &fakeExecutor{head: "first", started: make(chan Prepared, 10), release: make(chan struct{}), awaiting: []int{1, 2}}
	q, err := Open(filepath.Join(privateDir(t), "jobs.json"), f, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	jobs, err := q.Generate(context.Background(), []Item{{Clone: "clone", Group: "g1"}}, "single", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Group != "g1" || !slices.Equal(jobs[0].Awaiting, []int{1, 2}) {
		t.Fatalf("group jobs = %+v", jobs)
	}
	started := []int{(<-f.started).PR, (<-f.started).PR}
	slices.Sort(started)
	if !slices.Equal(started, []int{1, 2}) {
		t.Fatalf("started %v, want the members' reviews side by side", started)
	}
	f.release <- struct{}{}
	select {
	case p := <-f.started:
		t.Fatalf("%+v started while a member's review ran", p.Item)
	case <-time.After(50 * time.Millisecond):
	}
	f.release <- struct{}{}
	if p := <-f.started; p.Group != "g1" {
		t.Fatalf("started %+v, want the group", p.Item)
	}
	f.release <- struct{}{}
	waitState(t, q, jobs[0].ID, "completed")
}

// A person's group review makes the waiting automatic reviews of its
// members' current heads theirs, so neither the members nor the group wait
// behind automatic work queued earlier.
func TestPersonsGroupPromotesItsMembersWaitingAutomaticReviews(t *testing.T) {
	f := &fakeExecutor{head: "first", started: make(chan Prepared, 10), release: make(chan struct{}), awaiting: []int{1, 2}}
	q, err := Open(filepath.Join(privateDir(t), "jobs.json"), f, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	q.SetAutomaticGate(func(Job) Admission { return Admission{} })
	ctx := context.Background()
	automatic := func(pr int) Job {
		t.Helper()
		j, err := q.SubmitAutomatic(ctx, AutomaticRequest{Item: Item{Clone: "clone", PR: pr}, Repository: "org/repo", Head: "first", Trigger: TriggerNewHead})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	automatic(3)
	if p := <-f.started; p.PR != 3 {
		t.Fatalf("started %+v", p.Item)
	}
	earlier := automatic(5)
	members := []Job{automatic(1), automatic(2)}
	jobs, err := q.Generate(ctx, []Item{{Clone: "clone", Group: "g1"}}, "single", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if j := loaded(t, q, m.ID); j.Automatic || j.State != "queued" {
			t.Fatalf("member review %+v, want it the person's", j)
		}
	}
	for _, want := range []string{"pr 1", "pr 2", "group", "pr 5"} {
		f.release <- struct{}{}
		p := <-f.started
		got := "group"
		if p.Group == "" {
			got = "pr " + string(rune('0'+p.PR))
		}
		if got != want {
			t.Fatalf("started %s, want %s", got, want)
		}
	}
	f.release <- struct{}{}
	waitState(t, q, earlier.ID, "completed")
	waitState(t, q, jobs[0].ID, "completed")
}

// A member whose waiting automatic review is of an older head gets the
// person's own review of its current head instead, which supersedes the
// automatic one: the person's group never waits behind automatic work.
func TestPersonsGroupSupersedesAMembersStaleAutomaticReview(t *testing.T) {
	f := &fakeExecutor{head: "old", started: make(chan Prepared, 10), release: make(chan struct{}), awaiting: []int{1}}
	q, err := Open(filepath.Join(privateDir(t), "jobs.json"), f, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	q.SetAutomaticGate(func(Job) Admission { return Admission{} })
	ctx := context.Background()
	submit := func(pr int) Job {
		t.Helper()
		j, err := q.SubmitAutomatic(ctx, AutomaticRequest{Item: Item{Clone: "clone", PR: pr}, Repository: "org/repo", Head: "old", Trigger: TriggerNewHead})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	submit(3)
	<-f.started
	earlier := submit(5)
	stale := submit(1)
	f.mu.Lock()
	f.head = "first"
	f.mu.Unlock()
	jobs, err := q.Generate(ctx, []Item{{Clone: "clone", Group: "g1"}}, "single", false)
	if err != nil {
		t.Fatal(err)
	}
	if j := loaded(t, q, stale.ID); j.State != "cancelled" || j.Reason != "superseded" {
		t.Fatalf("stale automatic review %+v", j)
	}
	for _, want := range []string{"pr 1 at first", "group", "pr 5"} {
		f.release <- struct{}{}
		p := <-f.started
		got := "group"
		if p.Group == "" {
			got = "pr " + string(rune('0'+p.PR)) + " at " + p.HeadSHA
			if p.PR == 5 {
				got = "pr 5"
			}
		}
		if got != want {
			t.Fatalf("started %s, want %s", got, want)
		}
	}
	f.release <- struct{}{}
	waitState(t, q, earlier.ID, "completed")
	waitState(t, q, jobs[0].ID, "completed")
}

// A group job that finds a member's head moved, as after a fix's push,
// waits again at the new heads for that member's review instead of failing.
func TestGroupJobWaitsForAMovedMember(t *testing.T) {
	wait := groupRequeueWait
	groupRequeueWait = time.Millisecond
	t.Cleanup(func() { groupRequeueWait = wait })
	f := &fakeExecutor{head: "first", started: make(chan Prepared, 10), release: make(chan struct{})}
	q, err := Open(filepath.Join(privateDir(t), "jobs.json"), f, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	jobs, err := q.Generate(context.Background(), []Item{{Clone: "clone", Group: "g1"}}, "single", false)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.members, f.awaiting = "1@second,2@first", []int{1}
	f.groupFail = &generate.Error{Category: generate.CategoryInput, Err: generate.ErrHeadChanged}
	f.mu.Unlock()
	if p := <-f.started; p.Group != "g1" {
		t.Fatalf("started %+v, want the group", p.Item)
	}
	if p := <-f.started; p.PR != 1 {
		t.Fatalf("started %+v, want the moved member's review", p.Item)
	}
	select {
	case p := <-f.started:
		t.Fatalf("%+v started while the member's review ran", p.Item)
	case <-time.After(50 * time.Millisecond):
	}
	f.release <- struct{}{}
	if p := <-f.started; p.Group != "g1" || p.Members != "1@second,2@first" {
		t.Fatalf("started %+v, want the group at the new heads", p)
	}
	f.release <- struct{}{}
	if j := waitState(t, q, jobs[0].ID, "completed"); j.Requeued != 1 {
		t.Fatalf("requeued %d times", j.Requeued)
	}
}

// A group job waits again only under the account it was confirmed with: a
// switch of GitHub account while it ran fails it instead.
func TestGroupJobDoesNotWaitAgainUnderAnotherAccount(t *testing.T) {
	wait := groupRequeueWait
	groupRequeueWait = time.Millisecond
	t.Cleanup(func() { groupRequeueWait = wait })
	f := &fakeExecutor{head: "first", digest: "a", account: "alice", started: make(chan Prepared, 10), release: make(chan struct{})}
	q, err := Open(filepath.Join(privateDir(t), "jobs.json"), f, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	jobs, err := q.Generate(context.Background(), []Item{{Clone: "clone", Group: "g1"}}, "single", false)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.members, f.digest, f.account = "1@second,2@first", "b", "bob"
	f.groupFail = &generate.Error{Category: generate.CategoryInput, Err: generate.ErrHeadChanged}
	f.mu.Unlock()
	<-f.started
	if j := waitState(t, q, jobs[0].ID, "failed"); j.Reason != ReasonMembersChanged || j.Members != "1@first,2@first" {
		t.Fatalf("job %+v", j)
	}
}

func TestGroupJobRefusalsOverHTTP(t *testing.T) {
	q, f := newQueue(t)
	f.prepareErr = &MembersNeedReviewsError{Numbers: []int{2, 3}}
	server := httptest.NewServer(q.Handler())
	defer server.Close()
	response, err := http.Post(server.URL+"/api/jobs", "application/json", strings.NewReader(`{"items":[{"clone":"clone","pr":0,"group":"g1"}],"mode":"single"}`))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Missing []int `json:"members_need_reviews"`
	}
	_ = json.NewDecoder(response.Body).Decode(&body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || !slices.Equal(body.Missing, []int{2, 3}) {
		t.Fatalf("%d %+v", response.StatusCode, body)
	}
	f.prepareErr = reviewgroups.ErrNotFound
	response, err = http.Post(server.URL+"/api/jobs", "application/json", strings.NewReader(`{"items":[{"clone":"clone","pr":0,"group":"gone"}],"mode":"single"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("a deleted group answered %d", response.StatusCode)
	}
	f.prepareErr = reviewgroups.ErrOnePullRequest
	response, err = http.Post(server.URL+"/api/jobs", "application/json", strings.NewReader(`{"items":[{"clone":"clone","pr":0,"group":"unit"}],"mode":"single"}`))
	if err != nil {
		t.Fatal(err)
	}
	var refusal struct{ Code string }
	_ = json.NewDecoder(response.Body).Decode(&refusal)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || refusal.Code != "one_pull_request" {
		t.Fatalf("a unit of one pull request answered %d %+v", response.StatusCode, refusal)
	}
	f.prepareErr = fmt.Errorf("%w: at most 8, not 9", reviewgroups.ErrTooManyPullRequests)
	response, err = http.Post(server.URL+"/api/jobs", "application/json", strings.NewReader(`{"items":[{"clone":"clone","pr":0,"group":"unit"}],"mode":"single"}`))
	if err != nil {
		t.Fatal(err)
	}
	refusal.Code = ""
	_ = json.NewDecoder(response.Body).Decode(&refusal)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || refusal.Code != "too_many_pull_requests" {
		t.Fatalf("a unit of nine pull requests answered %d %+v", response.StatusCode, refusal)
	}
	// An agent that cannot run is named, in words.
	f.prepareErr = &generate.Error{Category: generate.CategoryBackend, Err: &generate.UnavailableError{Backend: config.BackendCodex, Err: &exec.Error{Name: "codex", Err: exec.ErrNotFound}}}
	response, err = http.Post(server.URL+"/api/jobs", "application/json", strings.NewReader(`{"items":[{"clone":"clone","pr":0,"group":"unit"}],"mode":"single"}`))
	if err != nil {
		t.Fatal(err)
	}
	var unavailable struct{ Code, Agent, Message string }
	_ = json.NewDecoder(response.Body).Decode(&unavailable)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict || unavailable.Code != "agent_unavailable" || unavailable.Agent != "codex" || !strings.HasPrefix(unavailable.Message, "Codex isn't installed") {
		t.Fatalf("an agent not installed answered %d %+v", response.StatusCode, unavailable)
	}
}

// saveReview stores a minimal saved review of pull request number in the
// clone's version store.
func saveReview(t *testing.T, commonDir string, number int) {
	t.Helper()
	versions, err := store.Open(commonDir, "", true)
	if err != nil {
		t.Fatal(err)
	}
	document, _ := json.Marshal(map[string]any{"schema": "baum.review/1", "review": map[string]any{"repository": "owner/repo", "pull_request": number, "version": 1, "head": "first"}, "summary": map[string]any{"title": "A member", "text": "What it changes."}, "sections": []any{}})
	if err := versions.Put(context.Background(), store.Key{Repository: "owner/repo", Number: number}, store.Version{}, store.Version{Metadata: store.Metadata{Version: 1, Head: "first"}, Document: document}); err != nil {
		t.Fatal(err)
	}
}

// Preparing a group reads every member from GitHub and needs each member's
// saved review; the confirmation covers every member's head and, for the
// whole group, a member that needs isolation.
func TestPrepareGroupReadsEveryMemberAndNeedsTheirReviews(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	group, err := groups.Create(ctx, "owner/repo", "Release train", []int{2, 1})
	if err != nil {
		t.Fatal(err)
	}
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Groups = groups
	_, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID})
	var missing *MembersNeedReviewsError
	if !errors.As(err, &missing) || !slices.Equal(missing.Numbers, []int{1, 2}) {
		t.Fatalf("members without reviews: %v", err)
	}
	saveReview(t, clone.CommonDir, 1)
	if _, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID}); !errors.As(err, &missing) || !slices.Equal(missing.Numbers, []int{2}) {
		t.Fatalf("one member without a review: %v", err)
	}
	saveReview(t, clone.CommonDir, 2)
	p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID})
	if err != nil {
		t.Fatal(err)
	}
	if p.PR != 0 || p.Group != group.ID || p.GroupName != "Release train" || p.Members != "1@first,2@first" || p.HeadSHA != "first" || p.RequiresIsolationConfirmation {
		t.Fatalf("prepared %+v", p)
	}
	fork := localRunner(registry, "other/repo", "write", 200)
	fork.Groups = groups
	if p, _, err = fork.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID}); err != nil || !p.RequiresIsolationConfirmation {
		t.Fatalf("a fork member must need isolation for the group: %+v %v", p, err)
	}
	if _, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID, PR: 1}); err == nil {
		t.Fatal("an item naming a group and a pull request was accepted")
	}
	elsewhere, err := groups.Create(ctx, "owner/other", "Elsewhere", []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: elsewhere.ID}); err == nil {
		t.Fatal("a clone of another repository prepared the group")
	}
	if err := groups.Delete(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID}); !errors.Is(err, reviewgroups.ErrNotFound) {
		t.Fatalf("a deleted group: %v", err)
	}
	local.Groups = nil
	if _, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: elsewhere.ID}); !errors.Is(err, ErrGroupsUnavailable) {
		t.Fatalf("no group store: %v", err)
	}
}

// A retry of a group's failed section details is prepared like one of a pull
// request's, with what wrote the version, and blocked when a member's head
// or the members moved, the version is not the latest, or nothing failed.
func TestPrepareDetailsChecksAGroupVersion(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	group, err := groups.Create(ctx, "owner/repo", "Release train", []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	saveReview(t, clone.CommonDir, 1)
	saveReview(t, clone.CommonDir, 2)
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Groups = groups
	version := 0
	put := func(heads [2]string, details string) {
		t.Helper()
		version++
		document := fmt.Sprintf(`{"review":{"repository":"owner/repo","version":%d},"stack":{"members":[{"number":1,"head_sha":%q},{"number":2,"head_sha":%q}]},"sections":[{"id":"sec_a","details":%q}]}`, version, heads[0], heads[1], details)
		v := store.Version{Metadata: store.Metadata{Version: version, Head: heads[0], Backend: "claude", Model: "claude-opus-5-5", Schema: reviewv2.Name}, Document: []byte(document)}
		if err := groups.Put(ctx, group.ID, version-1, v); err != nil {
			t.Fatal(err)
		}
	}
	item := Item{Clone: clone.ID, Group: group.ID, Kind: KindDetails, Version: 1}
	put([2]string{"first", "old"}, "failed")
	if p, _, err := local.Prepare(ctx, item); err != nil || p.BlockedReason != ReasonHeadChanged {
		t.Fatalf("a moved member: %+v %v", p, err)
	}
	put([2]string{"first", "first"}, "failed")
	if p, _, err := local.Prepare(ctx, item); err != nil || p.BlockedReason != ReasonVersionChanged {
		t.Fatalf("an older version: %+v %v", p, err)
	}
	item.Version = 2
	p, _, err := local.Prepare(ctx, item)
	if err != nil || p.BlockedReason != "" || p.Group != group.ID || p.Backend != "claude" || p.Model != "claude-opus-5-5" || p.Version != 2 {
		t.Fatalf("retry: %+v %v", p, err)
	}
	if err := local.confirmed(ctx, p); err != nil {
		t.Fatalf("confirmed: %v", err)
	}
	put([2]string{"first", "first"}, "complete")
	item.Version = 3
	if p, _, err := local.Prepare(ctx, item); err != nil || p.BlockedReason != ReasonNothingToRetry {
		t.Fatalf("nothing failed: %+v %v", p, err)
	}
	if _, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: group.ID, PR: 1, Kind: KindDetails, Version: 3}); err == nil {
		t.Fatal("a retry naming a group and a pull request was accepted")
	}
	// A version of one member: #2 joined since.
	version++
	joined := store.Version{Metadata: store.Metadata{Version: version, Head: "first", Schema: reviewv2.Name}, Document: []byte(fmt.Sprintf(`{"review":{"repository":"owner/repo","version":%d},"stack":{"members":[{"number":1,"head_sha":"first"}]},"sections":[{"id":"sec_a","details":"failed"}]}`, version))}
	if err := groups.Put(ctx, group.ID, version-1, joined); err != nil {
		t.Fatal(err)
	}
	item.Version = version
	if p, _, err := local.Prepare(ctx, item); err != nil || p.BlockedReason != ReasonHeadChanged {
		t.Fatalf("a member joined: %+v %v", p, err)
	}

	// A unit's version that read a commit the unit no longer holds.
	commit := reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: "c0ffee"}, Method: "test", Confidence: 0.9, Reason: "landed on main"}
	pr := func(n int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"}
	}
	units, err := groups.ReplaceUnits(ctx, "owner/repo", "test", []reviewgroups.Unit{{Title: "Sprint", Intent: "The sprint's work.", Members: []reviewgroups.Member{pr(1), pr(2), commit}}})
	if err != nil {
		t.Fatal(err)
	}
	unit := units[0].ID
	read := func(previous int, commits ...string) {
		t.Helper()
		document := fmt.Sprintf(`{"review":{"repository":"owner/repo","version":%d},"stack":{"members":[{"number":1,"head_sha":"first"},{"number":2,"head_sha":"first"}]},"sections":[{"id":"sec_a","details":"failed"}]}`, previous+1)
		v := store.Version{Metadata: store.Metadata{Version: previous + 1, Head: "first", Backend: "claude", Model: "claude-opus-5-5", Schema: reviewv2.Name}, Document: []byte(document)}
		if err := (reviewgroups.Publisher{Store: groups, Group: unit, Commits: commits}).Put(ctx, store.Key{}, store.Version{Metadata: store.Metadata{Version: previous}}, v); err != nil {
			t.Fatal(err)
		}
	}
	read(0, "deadbeef")
	if p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: unit, Kind: KindDetails, Version: 1}); err != nil || p.BlockedReason != ReasonHeadChanged {
		t.Fatalf("a commit changed: %+v %v", p, err)
	}
	read(1, "c0ffee")
	if p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: unit, Kind: KindDetails, Version: 2}); err != nil || p.BlockedReason != "" {
		t.Fatalf("the same commits: %+v %v", p, err)
	}
}

// Once a unit's retry has read its evidence, it stands down unless the
// commits without a pull request are those the version read; before, only a
// commit the version read and the unit no longer holds counts, as the
// version may have read only some.
func TestCommitsChanged(t *testing.T) {
	version := reviewgroups.Summary{ReviewedCommits: []string{"a", "b"}}
	for _, test := range []struct {
		name    string
		commits []string
		all     bool
		changed bool
	}{
		{"same", []string{"b", "a"}, true, false},
		{"a commit left", []string{"a"}, false, true},
		{"a commit joined, before the read", []string{"a", "b", "c"}, false, false},
		{"a commit joined, once read", []string{"a", "b", "c"}, true, true},
	} {
		if got := commitsChanged(version, test.commits, test.all); got != test.changed {
			t.Errorf("%s: changed %v", test.name, got)
		}
	}
}

// A unit's retry stands down on the reader's approvals exactly when its page
// calls the review outdated by them: they changed among its open members
// while one is left to review. A member approved and since merged, or the
// last open member approved, does not block it.
func TestPrepareDetailsFollowsTheUnitsApprovals(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	pr := func(n int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"}
	}
	units, err := groups.ReplaceUnits(ctx, "owner/repo", "test", []reviewgroups.Unit{{Title: "Notes", Intent: "Keep notes.", Members: []reviewgroups.Member{pr(1), pr(2)}}})
	if err != nil {
		t.Fatal(err)
	}
	unit := units[0].ID
	saveReview(t, clone.CommonDir, 1)
	saveReview(t, clone.CommonDir, 2)
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Groups = groups
	local.Reviews = &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	// #1 answers merged once merged is set.
	merged := false
	local.Client = github.New(func(context.Context, string) (string, error) { return "fixture-token", nil }, github.Options{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"state":"open","head":{"sha":"first","repo":{"full_name":"owner/repo"}},"base":{"sha":"base"},"user":{"login":"author"}}`
		if merged && strings.HasSuffix(r.URL.Path, "/pulls/1") {
			body = `{"state":"closed","merged":true,"head":{"sha":"first","repo":{"full_name":"owner/repo"}},"base":{"sha":"base"},"user":{"login":"author"}}`
		}
		if strings.HasSuffix(r.URL.Path, "/permission") {
			body = `{"permission":"write"}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	approve := func(number int) {
		t.Helper()
		value := fmt.Sprintf(`{"comments":[],"note":"","sent":[{"url":"https://github.com/owner/repo/pull/%d#r","event":"APPROVE","at":1,"head":"first","note":"","comments":[]}]}`, number)
		if _, err := local.Reviews.Replace("review", fmt.Sprintf("owner/repo#%d", number), 0, "window-client-1:1", json.RawMessage(value)); err != nil {
			t.Fatal(err)
		}
	}
	version := 0
	// publish saves a version of both members that read approved as approved.
	publish := func(approved ...int) Item {
		t.Helper()
		version++
		document := fmt.Sprintf(`{"review":{"repository":"owner/repo","version":%d},"stack":{"members":[{"number":1,"head_sha":"first","review_version":1},{"number":2,"head_sha":"first","review_version":1}]},"sections":[{"id":"sec_a","details":"failed"}]}`, version)
		v := store.Version{Metadata: store.Metadata{Version: version, Head: "first", Backend: "claude", Model: "claude-opus-5-5", Schema: reviewv2.Name}, Document: []byte(document)}
		if err := (reviewgroups.Publisher{Store: groups, Group: unit, Approved: approved}).Put(ctx, store.Key{}, store.Version{Metadata: store.Metadata{Version: version - 1}}, v); err != nil {
			t.Fatal(err)
		}
		return Item{Clone: clone.ID, Group: unit, Kind: KindDetails, Version: version}
	}
	blocked := func(item Item) string {
		t.Helper()
		p, _, err := local.Prepare(ctx, item)
		if err != nil {
			t.Fatal(err)
		}
		return p.BlockedReason
	}
	// The version read no approval; the reader approved #1 since, and #2 is
	// still to review.
	item := publish()
	if reason := blocked(item); reason != "" {
		t.Fatalf("nothing changed: %q", reason)
	}
	approve(1)
	if reason := blocked(item); reason != ReasonHeadChanged {
		t.Fatalf("an approval changed: %q", reason)
	}
	// The version read #1 approved; the reader approved #2, the last open
	// member, since: nothing is left to review.
	item = publish(1)
	if reason := blocked(item); reason != "" {
		t.Fatalf("the same approvals: %q", reason)
	}
	approve(2)
	if reason := blocked(item); reason != "" {
		t.Fatalf("the last open member approved: %q", reason)
	}
	// The version read #1 approved, which merged since; #2 is still to
	// review as it was.
	if _, err := local.Reviews.Replace("review", "owner/repo#2", 1, "window-client-1:2", json.RawMessage(`{"comments":[],"note":"","sent":[]}`)); err != nil {
		t.Fatal(err)
	}
	item = publish(1)
	merged = true
	if reason := blocked(item); reason != "" {
		t.Fatalf("an approved member merged: %q", reason)
	}
}

// Once the reader approves a whole unit that holds their own pull request,
// which the approval leaves, nothing is left to review: the unit's page
// calls its review current and a retry of its details runs, rather than
// standing down as though the head changed.
func TestPrepareDetailsAfterApprovingAUnitWithAnOwnPullRequest(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	pr := func(n int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"}
	}
	units, err := groups.ReplaceUnits(ctx, "owner/repo", "test", []reviewgroups.Unit{{Title: "Notes", Intent: "Keep notes.", Members: []reviewgroups.Member{pr(1), pr(2)}}})
	if err != nil {
		t.Fatal(err)
	}
	unit := units[0].ID
	saveReview(t, clone.CommonDir, 1)
	saveReview(t, clone.CommonDir, 2)
	// #2 is the reader's own.
	index := func(context.Context) (reviewindex.Snapshot, error) {
		return reviewindex.Snapshot{Entries: []reviewindex.Entry{
			{PullRequest: discovery.PullRequest{Repository: "owner/repo", Number: 1, HeadSHA: "first", State: "OPEN"}},
			{PullRequest: discovery.PullRequest{Repository: "owner/repo", Number: 2, HeadSHA: "first", State: "OPEN", AuthoredByMe: true}},
		}}, nil
	}
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Groups = groups
	local.Reviews = &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	local.Index = index
	document := `{"review":{"repository":"owner/repo","version":1},"stack":{"members":[{"number":1,"head_sha":"first","review_version":1},{"number":2,"head_sha":"first","review_version":1}]},"sections":[{"id":"sec_a","details":"failed"}]}`
	v := store.Version{Metadata: store.Metadata{Version: 1, Head: "first", Backend: "claude", Model: "claude-opus-5-5", Schema: reviewv2.Name}, Document: []byte(document)}
	if err := (reviewgroups.Publisher{Store: groups, Group: unit}).Put(ctx, store.Key{}, store.Version{}, v); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer((&reviewgroups.API{Store: groups, Registry: registry, Index: index, Reviews: local.Reviews}).Handler())
	t.Cleanup(server.Close)
	call := func(method, path, body string) []byte {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
		}
		return raw
	}
	var approval reviewgroups.Approval
	if err := json.Unmarshal(call(http.MethodPost, "/api/groups/"+unit+"/approve", `{"version":1}`), &approval); err != nil {
		t.Fatal(err)
	}
	if len(approval.Approved) != 1 || approval.Approved[0].Number != 1 || len(approval.Skipped) != 1 || approval.Skipped[0] != (reviewgroups.Skipped{Number: 2, Reason: reviewgroups.SkipOwn}) {
		t.Fatalf("approval %+v", approval)
	}
	var view struct {
		Outdated bool `json:"outdated"`
	}
	if err := json.Unmarshal(call(http.MethodGet, "/api/groups/"+unit, ""), &view); err != nil {
		t.Fatal(err)
	}
	p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: unit, Kind: KindDetails, Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if view.Outdated || p.BlockedReason != "" {
		t.Fatalf("the page calls the review outdated %v; the retry stands down with %q", view.Outdated, p.BlockedReason)
	}
}

func TestGroupReviewTimeoutGrowsWithMembers(t *testing.T) {
	for _, c := range []struct {
		members int
		want    time.Duration
	}{{1, 10 * time.Minute}, {2, 15 * time.Minute}, {3, 20 * time.Minute}, {5, 30 * time.Minute}, {8, 30 * time.Minute}} {
		if got := groupReviewTimeout(10*time.Minute, c.members); got != c.want {
			t.Errorf("groupReviewTimeout(10m, %d) = %v, want %v", c.members, got, c.want)
		}
	}
}

// unitSource is a review unit source with fixed evidence.
type unitSource []reviewgroups.Evidence

func (unitSource) Name() string { return "fixed" }

func (s unitSource) Gather(context.Context, reviewgroups.Unit) (reviewgroups.Gathered, error) {
	return reviewgroups.Gathered{Evidence: s}, nil
}

// A review unit is prepared and generated as a group of its pull requests,
// with its kind, intent and its sources' evidence about its other members;
// one with a single pull request, commits beside it or not, is no unit.
func TestUnitJobReviewsItsPullRequests(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	pr := func(n int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"}
	}
	session := reviewgroups.Member{Ref: reviewgroups.SessionRef("s1"), Method: "test", Confidence: 1, Reason: "the session"}
	units, err := groups.ReplaceUnits(ctx, "owner/repo", "test", []reviewgroups.Unit{
		{Kind: reviewgroups.KindFeature, Title: "Ship notes", Intent: "Let people keep notes.", Members: []reviewgroups.Member{pr(2), pr(1), session}},
		{Title: "One change", Intent: "Fix a typo.", Members: []reviewgroups.Member{pr(1)}},
		{Title: "Sprint", Intent: "The sprint's work.", Members: []reviewgroups.Member{pr(1), pr(2),
			{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: "c0ffee"}, Method: "test", Confidence: 0.9, Reason: "landed on main"}}},
		{Title: "Small sprint", Members: []reviewgroups.Member{pr(1),
			{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: "c0ffee"}, Method: "test", Confidence: 0.9, Reason: "landed on main"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Groups = groups
	local.UnitSources = []reviewgroups.Source{unitSource{
		{Member: reviewgroups.SessionRef("s1"), Title: "Session s1", Text: reviewgroups.Quote("Add notes")},
		{Member: reviewgroups.PullRequestRef(1), Title: "#1", Text: "left out: the review assembles it"},
	}}
	saveReview(t, clone.CommonDir, 1)
	saveReview(t, clone.CommonDir, 2)
	p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: units[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if p.Group != units[0].ID || p.GroupName != "Ship notes" || p.Members != "1@first,2@first" {
		t.Fatalf("prepared %+v", p)
	}
	versions, err := store.Open(clone.CommonDir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	group, _, err := local.groupRequest(ctx, p, versions, nil)
	if err != nil {
		t.Fatal(err)
	}
	if group.Name != "Ship notes" || !strings.Contains(group.About, "Kind of work: feature.") || !strings.Contains(group.About, "> Let people keep notes.") {
		t.Errorf("about %q", group.About)
	}
	if !strings.Contains(group.Evidence, "> Add notes") || strings.Contains(group.Evidence, "left out") {
		t.Errorf("evidence %q", group.Evidence)
	}
	if len(group.Members) != 2 || group.Members[0].ReviewVersion != 1 {
		t.Errorf("group %+v", group)
	}
	for _, single := range []reviewgroups.Unit{units[1], units[3]} {
		if _, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: single.ID}); !errors.Is(err, reviewgroups.ErrNotFound) {
			t.Fatalf("%s, of one pull request: %v", single.Title, err)
		}
	}
	// A unit's review reads its commits without a pull request as evidence
	// and records them.
	p, _, err = local.Prepare(ctx, Item{Clone: clone.ID, Group: units[2].ID})
	if err != nil || p.Members != "1@first,2@first" || p.head() != "1@first,2@first;c0ffee" {
		t.Fatalf("a unit of pull requests and a commit: %v %+v", err, p)
	}
	group, commits, err := local.groupRequest(ctx, p, versions, oneCommit{})
	if err != nil || !slices.Equal(commits, []string{"c0ffee"}) || group.Commits != 1 ||
		!strings.Contains(group.Evidence, "### commit c0ffee") || !strings.Contains(group.Evidence, "> Tune the cache") {
		t.Fatalf("%v %v %+v", err, commits, group)
	}
	// When the other sources fill the evidence, the commit is not read, so
	// it is not recorded as reviewed either.
	local.UnitSources = []reviewgroups.Source{unitSource{
		{Member: reviewgroups.SessionRef("s1"), Title: "Session s1", Text: reviewgroups.Quote(strings.Repeat("a", reviewgroups.MaxUnitEvidence))},
	}}
	group, commits, err = local.groupRequest(ctx, p, versions, oneCommit{})
	if err != nil || len(commits) != 0 || group.Commits != 0 || strings.Contains(group.Evidence, "### commit c0ffee") {
		t.Fatalf("a full budget: %v %v %d", err, commits, group.Commits)
	}
}

// A unit's review runs with the unit agent the person chose, and with the
// reviews' agent until they choose one; a pull request's review keeps the
// reviews' agent either way.
func TestUnitReviewUsesTheUnitAgent(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	pr := func(n int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"}
	}
	units, err := groups.ReplaceUnits(ctx, "owner/repo", "test", []reviewgroups.Unit{{Title: "Ship notes", Members: []reviewgroups.Member{pr(1), pr(2)}}})
	if err != nil {
		t.Fatal(err)
	}
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Groups = groups
	saveReview(t, clone.CommonDir, 1)
	saveReview(t, clone.CommonDir, 2)
	prepared := func(item Item) Prepared {
		t.Helper()
		p, _, err := local.Prepare(ctx, item)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	unit, single := Item{Clone: clone.ID, Group: units[0].ID}, Item{Clone: clone.ID, PR: 1}
	if p := prepared(unit); p.Backend != "claude" || p.Model != "claude-sonnet-4-5" {
		t.Fatalf("default unit agent %s %s", p.Backend, p.Model)
	}
	if _, err := registry.UpdatePreferences(ctx, func(p repos.Preferences) repos.Preferences {
		backend, model, effort := config.BackendClaude, "claude-opus-5-5", "high"
		p.UnitBackend, p.UnitModel, p.UnitEffort = &backend, &model, &effort
		return p
	}); err != nil {
		t.Fatal(err)
	}
	if p := prepared(unit); p.Backend != "claude" || p.Model != "claude-opus-5-5" {
		t.Fatalf("chosen unit agent %s %s", p.Backend, p.Model)
	}
	if p := prepared(single); p.Model != "claude-sonnet-4-5" {
		t.Fatalf("a pull request's review took the unit agent: %s", p.Model)
	}
	// Execute resolves the same agent for the run itself.
	if cfg, err := local.resolveReview(ctx, true); err != nil || cfg.Model != "claude-opus-5-5" || cfg.Effort != "high" {
		t.Fatalf("unit run config %+v %v", cfg, err)
	}
	if cfg, err := local.resolveReview(ctx, false); err != nil || cfg.Model != "claude-sonnet-4-5" || cfg.Effort != "" {
		t.Fatalf("review run config %+v %v", cfg, err)
	}
}

// oneCommit is a clone holding one commit, c0ffee, which changes no file.
type oneCommit struct{}

func (oneCommit) CommitChanges(_ context.Context, oid string) (gitlocal.CommitChanges, error) {
	return gitlocal.CommitChanges{OID: oid, Parent: "p", Message: "Tune the cache"}, nil
}

func (oneCommit) CommitFilePatch(context.Context, string, string, int64, ...string) ([]byte, error) {
	return nil, nil
}

// A unit's review keeps its merged pull requests, with their latest saved
// review and never waiting for another, and leaves out those that closed
// unmerged and merged ones without a saved review.
func TestUnitReviewKeepsMergedAndLeavesOutClosedPullRequests(t *testing.T) {
	ctx := context.Background()
	registry, clone := registeredClone(t)
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.Close() })
	var members []reviewgroups.Member
	for n := 1; n <= 5; n++ {
		members = append(members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"})
	}
	units, err := groups.ReplaceUnits(ctx, "owner/repo", "test", []reviewgroups.Unit{{Title: "Ship notes", Members: members}})
	if err != nil {
		t.Fatal(err)
	}
	// #3 merged at a head after its saved review; #4 closed unmerged; #5
	// merged without a saved review.
	state := map[string]string{"3": `"state":"closed","merged":true,"head":{"sha":"second"`, "4": `"state":"closed","merged":false,"head":{"sha":"first"`, "5": `"state":"closed","merged":true,"head":{"sha":"first"`}
	local := localRunner(registry, "owner/repo", "write", 200)
	local.Client = github.New(func(context.Context, string) (string, error) { return "fixture-token", nil }, github.Options{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		pr := `"state":"open","head":{"sha":"first"`
		if s, ok := state[path.Base(r.URL.Path)]; ok {
			pr = s
		}
		body := `{` + pr + `,"repo":{"full_name":"owner/repo"}},"base":{"sha":"base"},"user":{"login":"author"}}`
		if strings.HasSuffix(r.URL.Path, "/permission") {
			body = `{"permission":"write"}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	local.Groups = groups
	for _, n := range []int{1, 2, 3, 4} {
		saveReview(t, clone.CommonDir, n)
	}
	p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: units[0].ID, AwaitMembers: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Members != "1@first,2@first,3@second" || len(p.Awaiting) != 0 || p.Closed {
		t.Fatalf("prepared members %q awaiting %v closed %v", p.Members, p.Awaiting, p.Closed)
	}
	// A unit of one open and one merged pull request is reviewed; one whose
	// only other member closed unmerged is not.
	pair := func(other int) string {
		saved, err := groups.ReplaceUnits(ctx, "owner/repo", "pair", []reviewgroups.Unit{{Members: []reviewgroups.Member{members[0], members[other-1]}}})
		if err != nil {
			t.Fatal(err)
		}
		return saved[0].ID
	}
	if p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: pair(3)}); err != nil || p.Members != "1@first,3@second" {
		t.Fatalf("open and merged: %+v %v", p.Members, err)
	}
	if _, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: pair(4)}); !errors.Is(err, reviewgroups.ErrOnePullRequest) {
		t.Fatalf("open and closed: %v", err)
	}
}

// A job that failed says why in its own words: the agent signed out while
// mapping, or a details retry whose prompts changed since the version.
func TestJobFailureReasons(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"signed out", &generate.Error{Category: generate.CategoryBackend, Err: errors.New("the pull request could not be mapped: " + agent.ProviderRejectedReason("authentication_error") + ": Invalid API key")}, ReasonSignedOut},
		{"prompts changed", &generate.Error{Category: generate.CategoryInput, Err: generate.ErrPromptsChanged}, ReasonPromptsChanged},
		{"other input", &generate.Error{Category: generate.CategoryInput, Err: errors.New("unpacking the checkout")}, "input"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, f := newQueue(t)
			f.groupFail = c.err
			jobs, err := q.Generate(context.Background(), []Item{{Clone: "clone", Group: "g1"}}, "single", false)
			if err != nil {
				t.Fatal(err)
			}
			<-f.started
			if j := waitState(t, q, jobs[0].ID, "failed"); j.Reason != c.want {
				t.Fatalf("reason %q, want %q", j.Reason, c.want)
			}
		})
	}
}
