package reviewgroups

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/uistate"
)

type fakeReviewer struct {
	mu     sync.Mutex
	posted []github.ReviewSubmission
	fail   map[int]bool
	// down are the pull requests GitHub cannot be reached for.
	down map[int]bool
	// before runs before each post.
	before func(number int)
}

func (f *fakeReviewer) SubmitReview(_ context.Context, repo github.Repository, number int, review github.ReviewSubmission) (github.ReviewResult, error) {
	if f.before != nil {
		f.before(number)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail[number] {
		return github.ReviewResult{}, &github.ReviewError{Code: github.ReviewForbidden, Message: "GitHub refused it."}
	}
	if f.down[number] {
		return github.ReviewResult{}, errors.New("connection reset")
	}
	f.posted = append(f.posted, review)
	return github.ReviewResult{URL: "https://github.com/" + repo.Owner + "/" + repo.Name + "/pull/" + strconv.Itoa(number) + "#pullrequestreview-1"}, nil
}

// Approving a unit approves each open pull request its latest review covered
// at the covered head, in the pull request's review record, and posts it to
// GitHub only when asked. Pull requests that changed since, where the reader
// requested changes, their own, merged or already approved are skipped and
// named.
func TestApproveUnit(t *testing.T) {
	ctx := context.Background()
	groups := openStore(t)
	reviews := &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	reviewer := &fakeReviewer{fail: map[int]bool{}}
	entries := []reviewindex.Entry{}
	pull := func(number int, head, state string, mine bool) {
		entries = append(entries, reviewindex.Entry{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: number, HeadSHA: head, State: state, AuthoredByMe: mine}})
	}
	pull(7, "aaaaaaa", "OPEN", false)
	pull(8, "bbbbbb2", "OPEN", false) // pushed since the review
	pull(9, "ccccccc", "OPEN", false) // changes requested
	pull(10, "ddddddd", "MERGED", false)
	pull(11, "eeeeeee", "OPEN", true)
	pull(12, "fffffff", "OPEN", false) // joined since the review
	api := &API{Store: groups, Registry: fakeRegistry{}, Reviews: reviews, Reviewer: reviewer,
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: entries}, nil
		}}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	f := &apiFixture{server: server}

	var members []Member
	for _, n := range []int{7, 8, 9, 10, 11, 12} {
		members = append(members, Member{Ref: PullRequestRef(n), Method: "test", Confidence: 1, Reason: "r"})
	}
	units, err := groups.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Ship notes", Members: members}})
	if err != nil {
		t.Fatal(err)
	}
	id := units[0].ID
	reviewed := []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1},
		{Number: 9, HeadSHA: "ccccccc", ReviewVersion: 1}, {Number: 10, HeadSHA: "ddddddd", ReviewVersion: 1}, {Number: 11, HeadSHA: "eeeeeee", ReviewVersion: 1}}
	if err := groups.Put(ctx, id, 0, groupReview(t, "acme/demo", 1, reviewed...)); err != nil {
		t.Fatal(err)
	}
	// #7 has a draft that stays; #9 has the reader's request for changes.
	if _, err := reviews.Replace("review", "acme/demo#7", 0, "window-client-1:1", json.RawMessage(`{"comments":[],"note":"Draft summary"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := reviews.Replace("review", "acme/demo#9", 0, "window-client-1:1", json.RawMessage(`{"comments":[],"note":"","sent":[{"url":"https://github.com/acme/demo/pull/9#r","event":"REQUEST_CHANGES","at":1,"head":"ccccccc","note":"Fix it","comments":[]}]}`)); err != nil {
		t.Fatal(err)
	}
	approve := func(body string) (int, Approval) {
		t.Helper()
		status, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", body)
		var out Approval
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("%s: %v", raw, err)
			}
		}
		return status, out
	}
	sent := func(number int) []sentReview {
		t.Helper()
		record, err := reviews.Read("review", "acme/demo#"+strconv.Itoa(number))
		if err != nil {
			t.Fatal(err)
		}
		var value struct {
			Note string       `json:"note"`
			Sent []sentReview `json:"sent"`
		}
		if err := json.Unmarshal(record.Value, &value); err != nil {
			t.Fatal(err)
		}
		if number == 7 && value.Note != "Draft summary" {
			t.Fatalf("the draft was lost: %s", record.Value)
		}
		return value.Sent
	}
	skipped := []Skipped{{8, SkipChanged}, {9, SkipChangesRequested}, {10, SkipMerged}, {11, SkipOwn}, {12, SkipNotReviewed}}

	// Not posted to GitHub: recorded in baum only.
	status, out := approve(`{"version":1,"message":"Looks right"}`)
	if status != http.StatusOK || !reflect.DeepEqual(out.Approved, []Approved{{Number: 7, Head: "aaaaaaa"}}) || !reflect.DeepEqual(out.Skipped, skipped) {
		t.Fatalf("approve %d %+v", status, out)
	}
	if got := sent(7); len(got) != 1 || got[0].URL != "" || got[0].Event != "APPROVE" || got[0].Head != "aaaaaaa" || got[0].Note != "Looks right" || got[0].Unit == nil || got[0].Unit.ID != id || got[0].Unit.Title != "Ship notes" || got[0].Unit.Kind != "unit" {
		t.Fatalf("recorded %+v", got)
	}
	if len(sent(9)) != 1 || len(reviewer.posted) != 0 {
		t.Fatalf("a skipped pull request was approved, or GitHub was asked: %+v", reviewer.posted)
	}
	// Approving again records nothing more.
	if status, out := approve(`{"version":1,"message":""}`); status != http.StatusOK || len(out.Approved) != 0 || out.Skipped[0] != (Skipped{7, SkipApproved}) || len(sent(7)) != 1 {
		t.Fatalf("again %d %+v", status, out)
	}
	// The unit's view names the open member the reader approved at its head,
	// with the merged and closed ones Facts reads.
	api.Store.Facts = func(context.Context, string, []int, []string, []string) (MemberFacts, error) {
		return MemberFacts{Pulls: map[int]PullFacts{10: {State: StateMerged}, 12: {State: StateClosed}}}, nil
	}
	var view View
	if status, raw := f.do(t, http.MethodGet, "/api/groups/"+id, ""); status != http.StatusOK || json.Unmarshal(raw, &view) != nil || view.Unit == nil ||
		!reflect.DeepEqual(view.Unit.Approved, []int{7}) || !reflect.DeepEqual(view.Unit.Merged, []int{10}) || !reflect.DeepEqual(view.Unit.Closed, []int{12}) {
		t.Fatalf("view %d %s", status, raw)
	}
	api.Store.Facts = nil
	// A group the person made names its members the reader approved too.
	mine, err := groups.Create(ctx, "acme/demo", "Mine", []int{7, 9})
	if err != nil {
		t.Fatal(err)
	}
	if status, raw := f.do(t, http.MethodGet, "/api/groups/"+mine.ID, ""); status != http.StatusOK || json.Unmarshal(raw, &view) != nil || !reflect.DeepEqual(view.Approved, []int{7}) {
		t.Fatalf("group %d %s", status, raw)
	}

	// Posted to GitHub: the approval not yet there is posted at the covered
	// head, and a refusal is reported on its member.
	entries[1].PullRequest.HeadSHA = "bbbbbbb"
	reviewer.fail[8] = true
	status, out = approve(`{"version":1,"message":"Ship it","github":true}`)
	want := []Approved{{Number: 7, Head: "aaaaaaa", URL: "https://github.com/acme/demo/pull/7#pullrequestreview-1"}, {Number: 8, Head: "bbbbbbb", Error: "GitHub refused: GitHub refused it."}}
	if status != http.StatusOK || !reflect.DeepEqual(out.Approved, want) {
		t.Fatalf("posted %d %+v", status, out)
	}
	if !reflect.DeepEqual(reviewer.posted, []github.ReviewSubmission{{CommitID: "aaaaaaa", Event: "APPROVE", Body: "Ship it"}}) {
		t.Fatalf("GitHub got %+v", reviewer.posted)
	}
	// #7 was approved in baum at that head: posting it links that record
	// rather than adding another.
	if got := sent(7); len(got) != 1 || got[0].URL != want[0].URL || got[0].Note != "Looks right" {
		t.Fatalf("recorded %+v", got)
	}
	if got := sent(8); len(got) != 1 || got[0].URL != "" {
		t.Fatalf("a failed post is still approved in baum: %+v", got)
	}

	// Only the unit's latest review takes an approval.
	if status, _ := approve(`{"version":2}`); status != http.StatusConflict {
		t.Fatalf("a version that is not the latest: %d", status)
	}
	// A group the person made is approved by its combined review, which it
	// has none of yet.
	g, err := groups.Create(ctx, "acme/demo", "Mine", []int{7, 8})
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := f.do(t, http.MethodPost, "/api/groups/"+g.ID+"/approve", `{"version":0}`); status != http.StatusConflict {
		t.Fatalf("a group without a review: %d", status)
	}
	if status, _ := f.do(t, http.MethodPost, "/api/groups/nope/approve", `{"version":1}`); status != http.StatusNotFound {
		t.Fatalf("no unit: %d", status)
	}
	// An index that cannot be read refuses the approval.
	index := api.Index
	api.Index = func(context.Context) (reviewindex.Snapshot, error) {
		return reviewindex.Snapshot{}, context.DeadlineExceeded
	}
	if status, _ := approve(`{"version":1}`); status != http.StatusServiceUnavailable {
		t.Fatalf("an unreadable index: %d", status)
	}
	api.Index = index
	// Without a GitHub reviewer, posting is refused.
	api.Reviewer = nil
	if status, _ := approve(`{"version":1,"github":true}`); status != http.StatusServiceUnavailable {
		t.Fatalf("no reviewer: %d", status)
	}
}

// Approving a unit approves the commits without a pull request its review
// read, in baum only, even when posting to GitHub; one that joined since is
// skipped, and the unit page marks those approved. A commit that joins
// outdates the review.
func TestApproveUnitCommits(t *testing.T) {
	ctx := context.Background()
	groups := openStore(t)
	reviewer := &fakeReviewer{}
	api := &API{Store: groups, Registry: fakeRegistry{}, Reviews: &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}, Reviewer: reviewer,
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: []reviewindex.Entry{{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 7, HeadSHA: "aaaaaaa", State: "OPEN"}},
				{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 8, HeadSHA: "bbbbbbb", State: "MERGED"}}}}, nil
		}}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	f := &apiFixture{server: server}
	commit := func(sha string) Member {
		return Member{Ref: Ref{Type: MemberCommit, ID: sha}, Method: "pushed_in_window", Confidence: 0.9, Reason: "Landed on main."}
	}
	sprint := Unit{Title: "Sprint", Members: []Member{{Ref: PullRequestRef(7), Method: "merged_in_window", Confidence: 1, Reason: "r"}, {Ref: PullRequestRef(8), Method: "merged_in_window", Confidence: 1, Reason: "r"}, commit("c1"), commit("c2")}}
	units, err := groups.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{sprint})
	if err != nil {
		t.Fatal(err)
	}
	id := units[0].ID
	if err := (Publisher{Store: groups, Group: id, Commits: []string{"c1", "c2"}}).Put(ctx, store.Key{}, store.Version{},
		groupReview(t, "acme/demo", 1, ReviewedMember{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	// The version lists the commits it read, as the version menu shows them.
	if versions, err := groups.Versions(ctx, id); err != nil || len(versions) != 1 || !reflect.DeepEqual(versions[0].Commits, []string{"c1", "c2"}) {
		t.Fatalf("versions %+v %v", versions, err)
	}
	sprint.ID = id
	sprint.Members = append(sprint.Members, commit("c3"))
	if _, err := groups.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{sprint}); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", `{"version":1,"message":"Fine","github":true}`)
	var out Approval
	if status != http.StatusOK || json.Unmarshal(raw, &out) != nil || !reflect.DeepEqual(out.ApprovedCommits, []string{"c1", "c2"}) ||
		!reflect.DeepEqual(out.SkippedCommits, []SkippedCommit{{"c3", SkipNotReviewed}}) || len(out.Approved) != 1 || len(reviewer.posted) != 1 {
		t.Fatalf("%d %s", status, raw)
	}
	// Again: already approved.
	if _, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", `{"version":1}`); !json.Valid(raw) ||
		json.Unmarshal(raw, &out) != nil || len(out.ApprovedCommits) != 0 || out.SkippedCommits[0] != (SkippedCommit{"c1", SkipApproved}) {
		t.Fatalf("%s", raw)
	}
	// The unit page lists the commits, marking those approved.
	views, err := (&UnitsAPI{Store: groups}).views(ctx, "acme/demo", []Unit{mustUnit(t, groups, id)})
	if err != nil || len(views[0].Commits) != 3 || !views[0].Commits[0].Approved || views[0].Commits[2].Approved ||
		views[0].Commits[0].URL != "https://github.com/acme/demo/commit/c1" || views[0].Commits[0].Reason != "Landed on main." {
		t.Fatalf("%v %+v", err, views)
	}
	// c3 joined after the review: it is outdated.
	status, raw = f.do(t, http.MethodGet, "/api/groups/"+id, "")
	var view View
	if status != http.StatusOK || json.Unmarshal(raw, &view) != nil || !view.Outdated || view.Unit.Commits != 3 {
		t.Fatalf("%d %s", status, raw)
	}
}

func mustUnit(t *testing.T, s *Store, id string) Unit {
	t.Helper()
	u, err := s.Unit(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// A stack's review is its members' own reviews: approving it approves each
// open member at the head its latest saved review covers (version 0), and a
// person's group is approved by its latest combined review, as a unit is.
func TestApproveStackAndGroup(t *testing.T) {
	ctx := context.Background()
	groups := openStore(t)
	reviews := &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	reviewed := func(number int, head, latest string) reviewindex.Entry {
		e := reviewindex.Entry{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: number, HeadSHA: head, State: "OPEN"}}
		if latest != "" {
			e.Latest = &store.Metadata{Version: 2, Head: latest}
		}
		return e
	}
	// #1 is reviewed at its head, #2 was pushed since, #3 has no review.
	entries := []reviewindex.Entry{reviewed(1, "h1", "h1"), reviewed(2, "h2", "old"), reviewed(3, "h3", "")}
	api := &API{Store: groups, Registry: fakeRegistry{}, Reviews: reviews,
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: entries}, nil
		}}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	f := &apiFixture{server: server}
	if _, err := groups.SyncStacks(ctx, "acme/demo", []discovery.PullRequest{open(1, "a", "main"), open(2, "b", "a"), open(3, "c", "b")}, nil); err != nil {
		t.Fatal(err)
	}
	list, err := groups.List(ctx)
	if err != nil || len(list) != 1 || !list[0].Stack {
		t.Fatalf("stacks %+v %v", list, err)
	}
	stack := list[0]
	approve := func(id, body string) (int, Approval) {
		t.Helper()
		status, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", body)
		var out Approval
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("%s: %v", raw, err)
			}
		}
		return status, out
	}
	if status, _ := approve(stack.ID, `{"version":1}`); status != http.StatusConflict {
		t.Fatalf("a stack has no combined version: %d", status)
	}
	status, out := approve(stack.ID, `{"version":0}`)
	if status != http.StatusOK || !reflect.DeepEqual(out.Approved, []Approved{{Number: 1, Head: "h1"}}) ||
		!reflect.DeepEqual(out.Skipped, []Skipped{{2, SkipChanged}, {3, SkipNotReviewed}}) {
		t.Fatalf("stack %d %+v", status, out)
	}
	if got := sentOf(t, reviews, 1); len(got) != 1 || got[0].Unit == nil || got[0].Unit.Kind != "stack" {
		t.Fatalf("stack approval recorded %+v", got)
	}

	mine, err := groups.Create(ctx, "acme/demo", "Mine", []int{4, 5})
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, reviewed(4, "h4", "h4"), reviewed(5, "h5", "h5"))
	if err := groups.Put(ctx, mine.ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 4, HeadSHA: "h4", ReviewVersion: 2}, ReviewedMember{Number: 5, HeadSHA: "h5", ReviewVersion: 2})); err != nil {
		t.Fatal(err)
	}
	status, out = approve(mine.ID, `{"version":1}`)
	if status != http.StatusOK || !reflect.DeepEqual(out.Approved, []Approved{{Number: 4, Head: "h4"}, {Number: 5, Head: "h5"}}) {
		t.Fatalf("group %d %+v", status, out)
	}
	if got := sentOf(t, reviews, 4); len(got) != 1 || got[0].Unit == nil || got[0].Unit.Kind != "group" {
		t.Fatalf("group approval recorded %+v", got)
	}
}

// approvalFixture is a unit of #7 and #8, open and reviewed at their heads,
// served by an API with reviews and reviewer.
func approvalFixture(t *testing.T, reviewer *fakeReviewer) (*API, *apiFixture, *uistate.Store, string) {
	t.Helper()
	ctx := context.Background()
	groups := openStore(t)
	reviews := &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	api := &API{Store: groups, Registry: fakeRegistry{}, Reviews: reviews, Reviewer: reviewer,
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: []reviewindex.Entry{
				{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 7, HeadSHA: "a", State: "OPEN"}},
				{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 8, HeadSHA: "b", State: "OPEN"}}}}, nil
		}}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	units, err := groups.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Pair", Members: []Member{
		{Ref: PullRequestRef(7), Method: "test", Confidence: 1, Reason: "r"}, {Ref: PullRequestRef(8), Method: "test", Confidence: 1, Reason: "r"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := groups.Put(ctx, units[0].ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 7, HeadSHA: "a", ReviewVersion: 1}, ReviewedMember{Number: 8, HeadSHA: "b", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	return api, &apiFixture{server: server}, reviews, units[0].ID
}

func sentOf(t *testing.T, reviews *uistate.Store, number int) []sentReview {
	t.Helper()
	record, err := reviews.Read("review", "acme/demo#"+strconv.Itoa(number))
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Sent []sentReview `json:"sent"`
	}
	if len(record.Value) > 0 {
		if err := json.Unmarshal(record.Value, &value); err != nil {
			t.Fatal(err)
		}
	}
	return value.Sent
}

func approveBody(t *testing.T, f *apiFixture, id, body string) Approval {
	t.Helper()
	status, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", body)
	var out Approval
	if status != http.StatusOK || json.Unmarshal(raw, &out) != nil {
		t.Fatalf("approve %d %s", status, raw)
	}
	return out
}

// A dry run answers what approving would do and writes nothing: no record,
// no post to GitHub, no commit approval.
func TestApproveDryRun(t *testing.T) {
	reviewer := &fakeReviewer{}
	_, f, reviews, id := approvalFixture(t, reviewer)
	out := approveBody(t, f, id, `{"version":1,"github":true,"dry_run":true}`)
	if !out.DryRun || !reflect.DeepEqual(out.Approved, []Approved{{Number: 7, Head: "a"}, {Number: 8, Head: "b"}}) || len(out.Skipped) != 0 {
		t.Fatalf("dry run %+v", out)
	}
	if len(sentOf(t, reviews, 7)) != 0 || len(sentOf(t, reviews, 8)) != 0 || len(reviewer.posted) != 0 {
		t.Fatalf("a dry run wrote: %+v", reviewer.posted)
	}
	// Once approved in baum only, a dry run that posts would post them, and
	// one that does not would skip them.
	approveBody(t, f, id, `{"version":1}`)
	if out := approveBody(t, f, id, `{"version":1,"github":true,"dry_run":true}`); len(out.Approved) != 2 {
		t.Fatalf("posting dry run %+v", out)
	}
	if out := approveBody(t, f, id, `{"version":1,"dry_run":true}`); len(out.Approved) != 0 || !reflect.DeepEqual(out.Skipped, []Skipped{{7, SkipApproved}, {8, SkipApproved}}) {
		t.Fatalf("baum dry run %+v", out)
	}
}

// A member the index does not list currently is merged or closed as Facts
// reads it, then as the index's history has it; a covered one whose state
// is known nowhere is unknown, not "not in this review".
func TestApprovalPlanStates(t *testing.T) {
	history := reviewindex.Entry{Historical: true, PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 12, HeadSHA: "h", State: "OPEN"}}
	snapshot := reviewindex.Snapshot{Entries: []reviewindex.Entry{
		{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 7, HeadSHA: "a", State: "OPEN"}},
		history,
		{Historical: true, PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 13, HeadSHA: "m", State: "MERGED"}},
	}}
	g := Group{Repository: "acme/demo", Members: []int{3, 4, 7, 12, 13, 14}}
	reviewed := []ReviewedMember{{Number: 3, HeadSHA: "m"}, {Number: 4, HeadSHA: "c"}, {Number: 7, HeadSHA: "a"}, {Number: 12, HeadSHA: "h"}, {Number: 13, HeadSHA: "m"}, {Number: 14, HeadSHA: "x"}}
	plan := approvalPlan(g, reviewed, snapshot, map[int]string{3: StateMerged, 4: StateClosed, 7: StateClosed})
	got := map[int]string{}
	for _, p := range plan {
		got[p.number] = p.skip
	}
	want := map[int]string{3: SkipMerged, 4: SkipClosed, 7: "", 12: SkipUnknown, 13: SkipMerged, 14: SkipUnknown}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plan %+v, want %+v", got, want)
	}
}

// Approving reads the members' states from Facts, as the unit's view does:
// a merged member the index no longer lists is merged.
func TestApproveReadsFacts(t *testing.T) {
	api, f, _, id := approvalFixture(t, &fakeReviewer{})
	api.Store.Facts = func(context.Context, string, []int, []string, []string) (MemberFacts, error) {
		return MemberFacts{Pulls: map[int]PullFacts{8: {State: StateMerged}}}, nil
	}
	index := api.Index
	api.Index = func(ctx context.Context) (reviewindex.Snapshot, error) {
		s, err := index(ctx)
		s.Entries = s.Entries[:1]
		return s, err
	}
	out := approveBody(t, f, id, `{"version":1,"dry_run":true}`)
	if !reflect.DeepEqual(out.Skipped, []Skipped{{8, SkipMerged}}) {
		t.Fatalf("approval %+v", out)
	}
}

// Two approvals at once post each pull request to GitHub once and record
// it once; approving again after a refusal posts it without adding a second
// record.
func TestApproveConcurrently(t *testing.T) {
	reviewer := &fakeReviewer{fail: map[int]bool{}, before: func(int) { time.Sleep(50 * time.Millisecond) }}
	_, f, reviews, id := approvalFixture(t, reviewer)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			status, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", `{"version":1,"github":true}`)
			if status != http.StatusOK {
				t.Errorf("approve %d %s", status, raw)
			}
		})
	}
	wg.Wait()
	if len(reviewer.posted) != 2 {
		t.Fatalf("GitHub got %d posts for two pull requests", len(reviewer.posted))
	}
	for _, n := range []int{7, 8} {
		if got := sentOf(t, reviews, n); len(got) != 1 || got[0].URL == "" {
			t.Fatalf("#%d recorded %+v", n, got)
		}
	}

	// A refusal stays approved in baum; the retry posts it and links that
	// record.
	_, f, reviews, id = approvalFixture(t, reviewer)
	reviewer.posted = nil
	reviewer.fail[8] = true
	out := approveBody(t, f, id, `{"version":1,"github":true}`)
	if out.Approved[1].Error != "GitHub refused: GitHub refused it." {
		t.Fatalf("refusal %+v", out)
	}
	reviewer.fail[8] = false
	out = approveBody(t, f, id, `{"version":1,"github":true}`)
	if !reflect.DeepEqual(out.Skipped, []Skipped{{7, SkipApproved}}) || len(out.Approved) != 1 || out.Approved[0].URL == "" {
		t.Fatalf("retry %+v", out)
	}
	if got := sentOf(t, reviews, 8); len(got) != 1 || got[0].URL == "" {
		t.Fatalf("#8 recorded %+v", got)
	}
}

// A failure partway leaves the rest approved: baum's record is written
// before posting, a member GitHub cannot be reached for says so, and review
// records that cannot be read fail only the pull requests, each named.
func TestApprovePartly(t *testing.T) {
	reviewer := &fakeReviewer{down: map[int]bool{7: true}}
	_, f, reviews, id := approvalFixture(t, reviewer)
	reviewer.before = func(number int) {
		if len(sentOf(t, reviews, number)) != 1 {
			t.Errorf("#%d was posted before baum recorded it", number)
		}
	}
	out := approveBody(t, f, id, `{"version":1,"github":true}`)
	if !reflect.DeepEqual(out.Approved, []Approved{{Number: 7, Head: "a", Error: "baum could not reach GitHub."}, {Number: 8, Head: "b", URL: "https://github.com/acme/demo/pull/8#pullrequestreview-1"}}) {
		t.Fatalf("approval %+v", out)
	}
	if got := sentOf(t, reviews, 7); len(got) != 1 || got[0].URL != "" {
		t.Fatalf("#7 recorded %+v", got)
	}

	// A post GitHub takes whose link baum cannot record says so on its
	// approval, not as a failure.
	linkless := &fakeReviewer{}
	_, f, reviews, id = approvalFixture(t, linkless)
	linkless.before = func(number int) {
		if number == 8 {
			if err := os.WriteFile(reviews.Path, []byte("not a database"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	out = approveBody(t, f, id, `{"version":1,"github":true}`)
	if len(out.Approved) != 2 || out.Approved[1].URL == "" || out.Approved[1].Note != "Approved on GitHub, but baum could not record its link." || len(out.Failed) != 0 {
		t.Fatalf("unlinked %+v", out)
	}

	_, f, reviews, id = approvalFixture(t, &fakeReviewer{})
	if err := os.WriteFile(reviews.Path, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = approveBody(t, f, id, `{"version":1}`)
	if len(out.Approved) != 0 || len(out.Failed) != 2 || out.Failed[0].Number != 7 || out.Failed[1].Number != 8 || out.Failed[0].Error == "" {
		t.Fatalf("unreadable records %+v", out)
	}
}

// Approving a unit leaves its review current, though it skips the reader's
// own pull request and one they asked changes on; approving a member alone
// while one is left to review outdates it.
func TestApprovalsOutdateAUnitReview(t *testing.T) {
	ctx := context.Background()
	groups := openStore(t)
	reviews := &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	entries := []reviewindex.Entry{}
	pull := func(number int, head string, mine bool) {
		entries = append(entries, reviewindex.Entry{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: number, HeadSHA: head, State: "OPEN", AuthoredByMe: mine}})
	}
	pull(7, "aaaaaaa", false)
	pull(8, "bbbbbbb", false)
	pull(9, "ccccccc", false) // changes requested
	pull(11, "eeeeeee", true)
	api := &API{Store: groups, Registry: fakeRegistry{}, Reviews: reviews, Reviewer: &fakeReviewer{},
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: entries}, nil
		}}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	f := &apiFixture{server: server}
	var members []Member
	for _, n := range []int{7, 8, 9, 11} {
		members = append(members, Member{Ref: PullRequestRef(n), Method: "test", Confidence: 1, Reason: "r"})
	}
	units, err := groups.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Ship notes", Members: members}})
	if err != nil {
		t.Fatal(err)
	}
	id := units[0].ID
	if _, err := reviews.Replace("review", "acme/demo#9", 0, "window-client-1:1", json.RawMessage(`{"comments":[],"note":"","sent":[{"url":"https://github.com/acme/demo/pull/9#r","event":"REQUEST_CHANGES","at":1,"head":"ccccccc","note":"Fix it","comments":[]}]}`)); err != nil {
		t.Fatal(err)
	}
	reviewed := []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1},
		{Number: 9, HeadSHA: "ccccccc", ReviewVersion: 1}, {Number: 11, HeadSHA: "eeeeeee", ReviewVersion: 1}}
	if err := groups.Put(ctx, id, 0, groupReview(t, "acme/demo", 1, reviewed...)); err != nil {
		t.Fatal(err)
	}
	outdated := func() bool {
		t.Helper()
		var view View
		if status, raw := f.do(t, http.MethodGet, "/api/groups/"+id, ""); status != http.StatusOK || json.Unmarshal(raw, &view) != nil {
			t.Fatalf("view %d %s", status, raw)
		}
		return view.Outdated
	}
	if outdated() {
		t.Fatal("a current unit reads outdated")
	}
	// #11 is the reader's own: not left to review, nor approved.
	var view View
	if status, raw := f.do(t, http.MethodGet, "/api/groups/"+id, ""); status != http.StatusOK || json.Unmarshal(raw, &view) != nil || !slices.Equal(view.Unit.Own, []int{11}) || len(view.Unit.Approved) != 0 {
		t.Fatalf("view %d %s", status, raw)
	}
	// #7 approved alone: #8 is left to review in a review that reads #7 as
	// open work.
	if _, err := reviews.Replace("review", "acme/demo#7", 0, "window-client-1:1", json.RawMessage(`{"comments":[],"note":"","sent":[{"url":"https://github.com/acme/demo/pull/7#pullrequestreview-1","event":"APPROVE","at":1,"head":"aaaaaaa","note":"","comments":[]}]}`)); err != nil {
		t.Fatal(err)
	}
	if !outdated() {
		t.Fatal("an approval with work left kept the unit current")
	}
	// #8's head is briefly unknown: it is left out, not counted as left to
	// review.
	listed := entries
	entries = slices.DeleteFunc(slices.Clone(entries), func(e reviewindex.Entry) bool { return e.PullRequest.Number == 8 })
	if outdated() {
		t.Fatal("a member with an unknown head outdated the unit")
	}
	entries = listed
	// Approving the unit approves #8 too and skips #9 and #11: nothing is
	// left that a new review would read differently.
	if status, raw := f.do(t, http.MethodPost, "/api/groups/"+id+"/approve", `{"version":1,"message":""}`); status != http.StatusOK {
		t.Fatalf("approve %d %s", status, raw)
	}
	if outdated() {
		t.Fatal("approving the unit outdated its review")
	}
}
