package reviewgroups

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/uistate"
)

type fakeReviewer struct {
	posted []github.ReviewSubmission
	fail   map[int]bool
}

func (f *fakeReviewer) SubmitReview(_ context.Context, repo github.Repository, number int, review github.ReviewSubmission) (github.ReviewResult, error) {
	if f.fail[number] {
		return github.ReviewResult{}, &github.ReviewError{Code: github.ReviewForbidden, Message: "GitHub refused it."}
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
	if got := sent(7); len(got) != 1 || got[0].URL != "" || got[0].Event != "APPROVE" || got[0].Head != "aaaaaaa" || got[0].Note != "Looks right" || got[0].Unit == nil || got[0].Unit.ID != id || got[0].Unit.Title != "Ship notes" {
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

	// Posted to GitHub: the approval not yet there is posted at the covered
	// head, and a refusal is reported on its member.
	entries[1].PullRequest.HeadSHA = "bbbbbbb"
	reviewer.fail[8] = true
	status, out = approve(`{"version":1,"message":"Ship it","github":true}`)
	want := []Approved{{Number: 7, Head: "aaaaaaa", URL: "https://github.com/acme/demo/pull/7#pullrequestreview-1"}, {Number: 8, Head: "bbbbbbb", Error: "GitHub refused it."}}
	if status != http.StatusOK || !reflect.DeepEqual(out.Approved, want) {
		t.Fatalf("posted %d %+v", status, out)
	}
	if !reflect.DeepEqual(reviewer.posted, []github.ReviewSubmission{{CommitID: "aaaaaaa", Event: "APPROVE", Body: "Ship it"}}) {
		t.Fatalf("GitHub got %+v", reviewer.posted)
	}
	if got := sent(7); len(got) != 2 || got[1].URL != want[0].URL {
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
			return reviewindex.Snapshot{Entries: []reviewindex.Entry{{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 7, HeadSHA: "aaaaaaa", State: "OPEN"}}}}, nil
		}}
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)
	f := &apiFixture{server: server}
	commit := func(sha string) Member {
		return Member{Ref: Ref{Type: MemberCommit, ID: sha}, Method: "pushed_in_window", Confidence: 0.9, Reason: "Landed on main."}
	}
	sprint := Unit{Title: "Sprint", Members: []Member{{Ref: PullRequestRef(7), Method: "merged_in_window", Confidence: 1, Reason: "r"}, commit("c1"), commit("c2")}}
	units, err := groups.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{sprint})
	if err != nil {
		t.Fatal(err)
	}
	id := units[0].ID
	// One pull request beside commits has a review of its own.
	if units[0].MinPullRequests() != 1 {
		t.Fatal("a unit with commits needs two pull requests")
	}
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
}
