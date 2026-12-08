package inboxqueue

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/inboxes"
	"github.com/baum-ai/baum/internal/jobs"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/reviewindex"
)

var now = time.Unix(1_800_000_000, 0)

func entry(number int, mutate func(*reviewindex.Entry)) reviewindex.Entry {
	e := reviewindex.Entry{PullRequest: discovery.PullRequest{Repository: "acme/a", Number: number, State: "OPEN", HeadSHA: "head"}}
	if mutate != nil {
		mutate(&e)
	}
	return e
}

func mine(number int, mutate func(*reviewindex.Entry)) reviewindex.Entry {
	return entry(number, func(e *reviewindex.Entry) {
		e.PullRequest.AuthoredByMe = true
		if mutate != nil {
			mutate(e)
		}
	})
}

func one(t *testing.T, want int, e reviewindex.Entry) {
	t.Helper()
	if got := Count([]reviewindex.Entry{e}, nil, nil, Snoozes{}, now); got != want {
		t.Fatalf("Count(%+v) = %d, want %d", e, got, want)
	}
}

func TestCountsWhatTheInboxLists(t *testing.T) {
	yes := true
	unresolved := 2
	// Asked for a review, with or without a clone to review it in.
	one(t, 1, entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe = true }))
	one(t, 1, entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe, e.NeedsClone = true, true }))
	// Assigned to them but written by someone else: like a requested review.
	one(t, 1, entry(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe = true }))
	one(t, 1, entry(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe, e.NeedsClone = true, true }))
	kind := func(e reviewindex.Entry, want string) {
		t.Helper()
		if got := kindOf(e, nil); got != want {
			t.Fatalf("kindOf = %q, want %q", got, want)
		}
	}
	kind(entry(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe = true }), "review")
	kind(entry(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe, e.NeedsClone = true, true }), "clone")
	// Assigned and written by them: the own-pull-request path, unchanged.
	kind(mine(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe = true }), "")
	kind(mine(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe, e.Merge = true, "ready" }), "merge")
	kind(mine(1, func(e *reviewindex.Entry) { e.PullRequest.AssignedToMe, e.Checks = true, "failing" }), "fix")
	// Someone else's with nothing for them.
	one(t, 0, entry(1, func(e *reviewindex.Entry) { e.PullRequest.Assigned, e.PullRequest.ReviewRequested = true, true }))
	// Their own, to fix.
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.Review = "changes_requested" }))
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.Merge = "conflict" }))
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.Checks = "failing" }))
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.Unresolved = &unresolved }))
	// A draft with failing checks still needs fixing.
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.Checks, e.PullRequest.Draft = "failing", true }))
	// To merge, but not a draft or while checks run.
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.Merge = "ready" }))
	one(t, 0, mine(1, func(e *reviewindex.Entry) { e.Merge, e.PullRequest.Draft = "ready", true }))
	one(t, 0, mine(1, func(e *reviewindex.Entry) { e.Merge, e.Checks = "ready", "running" }))
	one(t, 0, mine(1, func(e *reviewindex.Entry) { e.Merge, e.PullRequest.ViewerCanPush = "ready", new(false) }))
	// To update: behind, pushable, not a draft or a fork.
	one(t, 1, mine(1, func(e *reviewindex.Entry) { e.PullRequest.Behind, e.PullRequest.ViewerCanPush = true, &yes }))
	one(t, 0, mine(1, func(e *reviewindex.Entry) { e.PullRequest.Behind = true }))
	one(t, 0, mine(1, func(e *reviewindex.Entry) {
		e.PullRequest.Behind, e.PullRequest.ViewerCanPush, e.PullRequest.Fork = true, &yes, true
	}))
	// Nothing to do, someone else's, closed or only saved.
	one(t, 0, mine(1, nil))
	one(t, 0, entry(1, func(e *reviewindex.Entry) { e.Checks = "failing" }))
	one(t, 0, entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe, e.PullRequest.State = true, "MERGED" }))
	one(t, 0, entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe, e.Historical = true, true }))
	// An unknown state is open, as in the app.
	one(t, 1, entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe, e.PullRequest.State = true, "" }))
}

func TestAPullRequestCountsOnceAcrossClones(t *testing.T) {
	failing := func(e *reviewindex.Entry) { e.Checks = "failing" }
	entries := []reviewindex.Entry{
		mine(1, failing),
		mine(1, func(e *reviewindex.Entry) {
			e.CloneID, e.PullRequest.Repository, e.Checks = "other", "Acme/A", "failing"
		}),
		mine(2, failing),
	}
	if got := Count(entries, nil, nil, Snoozes{}, now); got != 2 {
		t.Fatal(got)
	}
	// The clone with a saved review speaks for the pull request.
	entries = []reviewindex.Entry{
		mine(3, nil),
		mine(3, func(e *reviewindex.Entry) { e.VersionCount, e.Merge = 1, "ready" }),
	}
	if got := Count(entries, nil, nil, Snoozes{}, now); got != 1 {
		t.Fatal(got)
	}
}

func TestAnActiveFixLeavesNothingToDo(t *testing.T) {
	e := mine(1, func(e *reviewindex.Entry) { e.Checks = "failing" })
	fix := func(state, group, repository string) jobs.Job {
		j := jobs.Job{State: state}
		j.Kind, j.Group, j.Repository, j.PR = "fix", group, repository, 1
		return j
	}
	for _, tc := range []struct {
		job  jobs.Job
		want int
	}{
		{fix("running", "", "ACME/a"), 0},
		{fix("queued", "", "acme/a"), 0},
		{fix("failed", "", "acme/a"), 1},
		{fix("running", "g", "acme/a"), 1},
		{fix("running", "", "acme/b"), 1},
	} {
		if got := Count([]reviewindex.Entry{e}, []jobs.Job{tc.job}, nil, Snoozes{}, now); got != tc.want {
			t.Fatalf("%+v: %d, want %d", tc.job, got, tc.want)
		}
	}
	// A review requested from the user still counts.
	asked := entry(2, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe = true })
	j := fix("running", "", "acme/a")
	j.PR = 2
	if got := Count([]reviewindex.Entry{asked}, []jobs.Job{j}, nil, Snoozes{}, now); got != 1 {
		t.Fatal(got)
	}
}

func TestAStackedPullRequestWaitsToMerge(t *testing.T) {
	ready := func(number int, head, base string) reviewindex.Entry {
		return mine(number, func(e *reviewindex.Entry) {
			e.Merge, e.PullRequest.HeadRef, e.PullRequest.BaseRef = "ready", head, base
		})
	}
	entries := []reviewindex.Entry{ready(1, "one", "main"), ready(2, "two", "one"), ready(3, "three", "two")}
	stack := reviewgroups.Group{Repository: "acme/a", Members: []int{1, 2, 3}, Stack: true}
	// Only the bottom of the stack can merge.
	if got := Count(entries, nil, []reviewgroups.Group{stack}, Snoozes{}, now); got != 1 {
		t.Fatal(got)
	}
	// A group a person made is not a stack.
	made := stack
	made.Stack = false
	if got := Count(entries, nil, []reviewgroups.Group{made}, Snoozes{}, now); got != 3 {
		t.Fatal(got)
	}
	// Once the bottom is gone, the next one up can merge.
	closed := ready(1, "one", "main")
	closed.PullRequest.State = "MERGED"
	if got := Count([]reviewindex.Entry{closed, entries[1], entries[2]}, nil, []reviewgroups.Group{stack}, Snoozes{}, now); got != 1 {
		t.Fatal(got)
	}
	// A stacked pull request with something to fix still counts.
	failing := ready(2, "two", "one")
	failing.Checks = "failing"
	if got := Count([]reviewindex.Entry{entries[0], failing}, nil, []reviewgroups.Group{stack}, Snoozes{}, now); got != 2 {
		t.Fatal(got)
	}
}

func TestSnoozedPullRequestsDoNotCount(t *testing.T) {
	entries := []reviewindex.Entry{
		mine(1, func(e *reviewindex.Entry) { e.Checks = "failing" }),
		entry(2, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe = true }),
	}
	count := func(s Snoozes) int { return Count(entries, nil, nil, s, now) }
	if got := count(Snoozes{Snoozed: map[string]int64{"acme/a#1": now.Add(time.Minute).UnixMilli()}}); got != 1 {
		t.Fatal("snoozed", got)
	}
	if got := count(Snoozes{Snoozed: map[string]int64{"acme/a#1": now.UnixMilli()}}); got != 2 {
		t.Fatal("snooze ended", got)
	}
	if got := count(Snoozes{Held: map[string]string{"acme/a#2": "head"}}); got != 1 {
		t.Fatal("held", got)
	}
	if got := count(Snoozes{Held: map[string]string{"acme/a#2": "older"}}); got != 2 {
		t.Fatal("held on another head", got)
	}
	if got := count(Snoozes{Archived: map[string]int64{"acme/a#1": 1, "acme/a#2": 1}}); got != 0 {
		t.Fatal("archived", got)
	}
}

func TestArchivedPullRequestsLeaveEveryInbox(t *testing.T) {
	entries := []reviewindex.Entry{
		entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe = true }),
		// Someone else's that waits on nothing from the person.
		entry(2, func(*reviewindex.Entry) {}),
	}
	saved := []inboxes.Inbox{{ID: "all"}}
	archived := Snoozes{Archived: map[string]int64{"acme/a#1": 1, "acme/a#2": 1}}
	got := Build(entries, nil, nil, archived, saved, now)
	if got.Count != 0 || got.Inboxes[0].Count != 0 {
		t.Fatal("archived still counted", got.Count, got.Inboxes)
	}
	for _, item := range got.Items {
		if !item.Archived || item.Snoozed || len(item.Inboxes) != 1 {
			t.Fatal("archived item", item)
		}
	}
	if got := Build(entries, nil, nil, Snoozes{}, saved, now); got.Count != 1 || got.Inboxes[0].Count != 2 {
		t.Fatal("unarchived", got.Count, got.Inboxes)
	}
}

func TestAMergedPullRequestWithStepsLeftComesBack(t *testing.T) {
	merged := func(mutate func(*reviewindex.Entry)) reviewindex.Entry {
		return mine(1, func(e *reviewindex.Entry) {
			e.PullRequest.State = "merged"
			e.AfterSteps = []string{"Add the secrets", "Run the workflow"}
			if mutate != nil {
				mutate(e)
			}
		})
	}
	follow := func(done ...string) Snoozes {
		return Snoozes{Steps: map[string][]string{"acme/a#1": done}}
	}
	saved := []inboxes.Inbox{{ID: "setup", Query: "waiting=setup"}}
	got := Build([]reviewindex.Entry{merged(nil)}, nil, nil, follow("Add the secrets"), saved, now)
	if got.Count != 1 || len(got.Items) != 1 || got.Items[0].Kind != Setup || !got.Items[0].Queued() {
		t.Fatalf("setup item: %+v", got)
	}
	if got.Inboxes[0].Count != 1 {
		t.Fatalf("waiting=setup inbox: %+v", got.Inboxes)
	}
	// A historical entry, the way a merged pull request is indexed, counts too.
	hist := merged(func(e *reviewindex.Entry) { e.Historical = true })
	if got := Count([]reviewindex.Entry{hist}, nil, nil, follow(), now); got != 1 {
		t.Fatalf("historical merged counted %d", got)
	}
	for name, c := range map[string]struct {
		entry    reviewindex.Entry
		snoozes  Snoozes
		wantItem bool
	}{
		"all ticked":    {merged(nil), follow("Run the workflow", "Add the secrets", "Gone"), false},
		"not followed":  {merged(nil), Snoozes{}, false},
		"no steps":      {merged(func(e *reviewindex.Entry) { e.AfterSteps = nil }), follow(), false},
		"closed":        {merged(func(e *reviewindex.Entry) { e.PullRequest.State = "CLOSED" }), follow(), false},
		"archived":      {merged(nil), Snoozes{Steps: follow().Steps, Archived: map[string]int64{"acme/a#1": 1}}, true},
		"snoozed until": {merged(nil), Snoozes{Steps: follow().Steps, Snoozed: map[string]int64{"acme/a#1": now.UnixMilli() + 1000}}, true},
	} {
		items := Items([]reviewindex.Entry{c.entry}, nil, nil, c.snoozes, now)
		if (len(items) == 1) != c.wantItem {
			t.Fatalf("%s: items %+v", name, items)
		}
		if n := Count([]reviewindex.Entry{c.entry}, nil, nil, c.snoozes, now); n != 0 {
			t.Fatalf("%s: counted %d", name, n)
		}
	}
	// An open pull request that is followed is unaffected.
	open := mine(2, func(e *reviewindex.Entry) { e.AfterSteps = []string{"x"} })
	if items := Items([]reviewindex.Entry{open}, nil, nil, Snoozes{Steps: map[string][]string{"acme/a#2": nil}}, now); items[0].Kind != Waiting {
		t.Fatalf("open: %+v", items)
	}
}

func TestParseSnoozes(t *testing.T) {
	for _, raw := range []string{"", "null"} {
		if s, err := ParseSnoozes(json.RawMessage(raw)); err != nil || s.Snoozed != nil || s.Held != nil {
			t.Fatal(raw, s, err)
		}
	}
	s, err := ParseSnoozes(json.RawMessage(`{"day":"2026-11-2","seen":{},"snoozed":{"a/b#1":5},"held":{"a/b#2":"h"},"archived":{"a/b#3":7}}`))
	if err != nil || s.Snoozed["a/b#1"] != 5 || s.Held["a/b#2"] != "h" || s.Archived["a/b#3"] != 7 {
		t.Fatal(s, err)
	}
	if _, err := ParseSnoozes(json.RawMessage(`[]`)); err == nil {
		t.Fatal("an array is not inbox state")
	}
}

func TestHandlerAnswersTheCountAndPassesTheRest(t *testing.T) {
	var failure error
	service := &Service{
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: []reviewindex.Entry{
				entry(1, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe = true }),
				mine(2, func(e *reviewindex.Entry) { e.Merge = "ready" }),
				mine(3, func(e *reviewindex.Entry) { e.Checks = "failing" }),
			}}, failure
		},
		Jobs:   func() []jobs.Job { return nil },
		Groups: func(context.Context) ([]reviewgroups.Group, error) { return nil, nil },
		Snoozes: func() (json.RawMessage, error) {
			return json.RawMessage(`{"day":"2026-11-2","seen":{},"snoozed":{"acme/a#3":9999999999999},"held":{}}`), nil
		},
		Now: func() time.Time { return now },
	}
	index := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("index")) })
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		service.CountHandler(index).ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		return w
	}
	if w := get("/api/index?view=waiting"); strings.TrimSpace(w.Body.String()) != `{"waiting":2}` || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Body.String())
	}
	for _, target := range []string{"/api/index", "/api/index?history=1"} {
		if got := get(target).Body.String(); got != "index" {
			t.Fatal(target, got)
		}
	}
	failure = errors.New("broken")
	if w := get("/api/index?view=waiting"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "broken") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestNothingWaitingCountsZero(t *testing.T) {
	if got := Count(nil, nil, nil, Snoozes{}, now); got != 0 {
		t.Fatal("no entries", got)
	}
	// Everything snoozed, or nothing asked of the user, leaves zero.
	entries := []reviewindex.Entry{
		mine(1, func(e *reviewindex.Entry) { e.Checks = "failing" }),
		entry(2, nil),
	}
	snoozed := Snoozes{Snoozed: map[string]int64{"acme/a#1": now.Add(time.Hour).UnixMilli()}}
	if got := Count(entries, nil, nil, snoozed, now); got != 0 {
		t.Fatal("snoozed", got)
	}
}

// inboxEntries: a review asked of the person, one of theirs to fix, one of
// theirs an agent is fixing, one of theirs waiting on others, someone else's
// nobody claimed, and a closed one.
func inboxEntries() ([]reviewindex.Entry, []jobs.Job) {
	entries := []reviewindex.Entry{
		entry(1, func(e *reviewindex.Entry) {
			e.PullRequest.ReviewRequestedFromMe, e.PullRequest.Title = true, "Add login"
		}),
		mine(2, func(e *reviewindex.Entry) { e.Checks = "failing" }),
		mine(3, func(e *reviewindex.Entry) { e.Checks = "failing" }),
		mine(4, nil),
		entry(5, func(e *reviewindex.Entry) { e.PullRequest.Repository = "other/b" }),
		entry(6, func(e *reviewindex.Entry) { e.PullRequest.ReviewRequestedFromMe, e.PullRequest.State = true, "CLOSED" }),
	}
	fix := jobs.Job{State: "running"}
	fix.Kind, fix.Repository, fix.PR = "fix", "acme/a", 3
	return entries, []jobs.Job{fix}
}

func TestBuildMatchesEachInbox(t *testing.T) {
	entries, queue := inboxEntries()
	saved := []inboxes.Inbox{
		{ID: "all"},
		{ID: "review", Query: "waiting=review"},
		{ID: "agent", Query: "waiting=agent"},
		{ID: "acme", Query: "org=acme"},
		{ID: "unclaimed", Query: "waiting=other assignee=none review-requested=none"},
		// Older parts fold into the query: what the person wrote.
		{ID: "mine", What: "mine"},
		// A query that does not read narrows nothing.
		{ID: "broken", Query: "repo="},
	}
	snoozes := Snoozes{Snoozed: map[string]int64{"acme/a#2": now.Add(time.Hour).UnixMilli()}}
	got := Build(entries, queue, nil, snoozes, saved, now)
	type row struct {
		kind    string
		fixing  bool
		snoozed bool
		inboxes string
	}
	want := map[string]row{
		"acme/a#1":  {Review, false, false, "all review acme broken"},
		"acme/a#2":  {Fix, false, true, "all agent acme mine broken"},
		"acme/a#3":  {Fix, true, false, "all agent acme mine broken"},
		"acme/a#4":  {Waiting, false, false, "all acme mine broken"},
		"other/b#5": {Other, false, false, "all unclaimed broken"},
	}
	if len(got.Items) != len(want) {
		t.Fatalf("items = %+v", got.Items)
	}
	for _, item := range got.Items {
		w, ok := want[item.Key]
		if !ok || item.Kind != w.kind || item.Fixing != w.fixing || item.Snoozed != w.snoozed || strings.Join(item.Inboxes, " ") != w.inboxes {
			t.Errorf("%s = %+v, want %+v", item.Key, item, w)
		}
	}
	// The total is the unsnoozed queue: the review alone. An inbox counts
	// what the queue holds and others' pull requests, unsnoozed.
	if got.Count != 1 {
		t.Errorf("count = %d", got.Count)
	}
	counts := map[string]int{}
	for _, inbox := range got.Inboxes {
		counts[inbox.ID] = inbox.Count
	}
	wantCounts := map[string]int{"all": 2, "review": 1, "agent": 0, "acme": 1, "unclaimed": 1, "mine": 0, "broken": 2}
	for id, n := range wantCounts {
		if counts[id] != n {
			t.Errorf("count of %s = %d, want %d", id, counts[id], n)
		}
	}
	if q := got.Inboxes[5].Query; q != "author=@me" {
		t.Errorf("folded query = %q", q)
	}
}

func TestMatchingADraftQuery(t *testing.T) {
	entries, queue := inboxEntries()
	items := Items(entries, queue, nil, Snoozes{}, now)
	for query, want := range map[string]string{
		"":                     "acme/a#1 acme/a#2 acme/a#3 acme/a#4 other/b#5",
		"login":                "acme/a#1",
		"waiting=merge":        "",
		"waiting=agent -#2":    "acme/a#3",
		"repo=b OR #1":         "acme/a#1 other/b#5",
		"unknown=x":            "acme/a#1 acme/a#2 acme/a#3 acme/a#4 other/b#5",
		"author!=@me org=acme": "acme/a#1",
	} {
		if got := strings.Join(Matching(items, query), " "); got != want {
			t.Errorf("Matching(%q) = %q, want %q", query, got, want)
		}
	}
}

func TestInboxHandler(t *testing.T) {
	entries, queue := inboxEntries()
	var inboxFailure error
	service := &Service{
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: entries}, nil
		},
		Jobs:    func() []jobs.Job { return queue },
		Groups:  func(context.Context) ([]reviewgroups.Group, error) { return nil, nil },
		Snoozes: func() (json.RawMessage, error) { return nil, nil },
		Inboxes: func() ([]inboxes.Inbox, error) {
			return []inboxes.Inbox{{ID: "review", Query: "waiting=review"}}, inboxFailure
		},
		Now: func() time.Time { return now },
	}
	get := func(method, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		service.Handler().ServeHTTP(w, httptest.NewRequest(method, target, nil))
		return w
	}
	var queueBody Queue
	w := get("GET", "/api/inbox")
	if err := json.Unmarshal(w.Body.Bytes(), &queueBody); err != nil || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Body.String(), err)
	}
	if queueBody.Count != 2 || len(queueBody.Items) != 5 || len(queueBody.Inboxes) != 1 || queueBody.Inboxes[0].Count != 1 ||
		strings.Join(queueBody.Items[0].Inboxes, ",") != "review" {
		t.Fatal(w.Body.String())
	}
	// Unreadable inboxes leave the queue, with no inbox holding anything.
	inboxFailure = errors.New("unreadable")
	if body := get("GET", "/api/inbox").Body.String(); !strings.Contains(body, `"inboxes":null`) || !strings.Contains(body, `"count":2`) {
		t.Fatal(body)
	}
	var draft Draft
	if err := json.Unmarshal(get("GET", "/api/inbox?query=waiting%3Dreview").Body.Bytes(), &draft); err != nil ||
		draft.Problem != "" || strings.Join(draft.Matches, ",") != "acme/a#1" {
		t.Fatal(draft, err)
	}
	if err := json.Unmarshal(get("GET", "/api/inbox?query=repo%3D").Body.Bytes(), &draft); err != nil ||
		draft.Problem == "" || len(draft.Matches) != 5 {
		t.Fatal(draft, err)
	}
	if w := get("GET", "/api/inbox?query="+strings.Repeat("a", maxDraft+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(w.Code)
	}
	if w := get("POST", "/api/inbox"); w.Code != http.StatusMethodNotAllowed {
		t.Fatal(w.Code)
	}
}

// autoReviewService builds a Service whose index holds entries (or fails with
// indexErr) and whose saved inboxes are saved.
func autoReviewService(entries []reviewindex.Entry, indexErr error, saved []inboxes.Inbox) *Service {
	return &Service{
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: entries}, indexErr
		},
		Jobs:    func() []jobs.Job { return nil },
		Groups:  func(context.Context) ([]reviewgroups.Group, error) { return nil, nil },
		Snoozes: func() (json.RawMessage, error) { return nil, nil },
		Inboxes: func() ([]inboxes.Inbox, error) { return saved, nil },
		Now:     func() time.Time { return now },
	}
}

func discovered(number int, mutate func(*discovery.PullRequest)) discovery.PullRequest {
	pr := entry(number, nil).PullRequest
	if mutate != nil {
		mutate(&pr)
	}
	return pr
}

func TestAutoReviewHoldsNothingWithoutAnAutoReviewInbox(t *testing.T) {
	requested := discovered(1, func(pr *discovery.PullRequest) { pr.ReviewRequestedFromMe = true })
	// Every inbox is off: nothing matches, even an inbox with no filter.
	off := autoReviewService(nil, nil, []inboxes.Inbox{{ID: "a", Query: "review-requested=@me"}, {ID: "b"}})
	test, err := off.AutoReview(context.Background())
	if err != nil || test(requested) {
		t.Fatalf("all off: %v %v", test(requested), err)
	}
	// Inboxes unset: nothing matches and it is not an error.
	unset := autoReviewService(nil, nil, nil)
	unset.Inboxes = nil
	if test, err = unset.AutoReview(context.Background()); err != nil || test(requested) {
		t.Fatalf("unset: %v", err)
	}
	// Inboxes failing is an error.
	failing := autoReviewService(nil, nil, nil)
	failing.Inboxes = func() ([]inboxes.Inbox, error) { return nil, errors.New("unreadable") }
	if _, err = failing.AutoReview(context.Background()); err == nil {
		t.Fatal("unreadable inboxes accepted")
	}
}

func TestAutoReviewMatchesAnyInboxWithItOn(t *testing.T) {
	requested := discovered(1, func(pr *discovery.PullRequest) { pr.ReviewRequestedFromMe = true })
	authored := discovered(2, func(pr *discovery.PullRequest) { pr.AuthoredByMe = true })
	other := discovered(3, nil)
	check := func(saved []inboxes.Inbox, want [3]bool) {
		t.Helper()
		test, err := autoReviewService(nil, nil, saved).AutoReview(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := [3]bool{test(requested), test(authored), test(other)}; got != want {
			t.Fatalf("%+v: requested, authored, other = %v, want %v", saved, got, want)
		}
	}
	check([]inboxes.Inbox{{ID: "a", Query: "review-requested=@me", AutoReview: true}}, [3]bool{true, false, false})
	// The same inbox off holds nothing, while another on still matches.
	check([]inboxes.Inbox{{ID: "a", Query: "review-requested=@me"}}, [3]bool{})
	check([]inboxes.Inbox{
		{ID: "a", Query: "review-requested=@me"},
		{ID: "b", Query: "author=@me", AutoReview: true},
	}, [3]bool{false, true, false})
	// Any of the inboxes that are on.
	check([]inboxes.Inbox{
		{ID: "a", Query: "review-requested=@me", AutoReview: true},
		{ID: "b", Query: "author=@me", AutoReview: true},
	}, [3]bool{true, true, false})
}

func TestAutoReviewReadsTheIndexEntryForWhatDiscoveryLacks(t *testing.T) {
	saved := []inboxes.Inbox{{ID: "merge", Query: "waiting=merge", AutoReview: true}}
	authored := func(pr *discovery.PullRequest) { pr.AuthoredByMe = true }
	pr := discovered(1, authored)
	// Absent from the index, the kind comes from discovery alone: nothing
	// to merge is known.
	test, err := autoReviewService(nil, nil, saved).AutoReview(context.Background())
	if err != nil || test(pr) {
		t.Fatalf("not indexed: %v %v", test(pr), err)
	}
	// Indexed at the same head and ready to merge.
	ready := []reviewindex.Entry{mine(1, func(e *reviewindex.Entry) { e.Merge = "ready" })}
	test, err = autoReviewService(ready, nil, saved).AutoReview(context.Background())
	if err != nil || !test(pr) {
		t.Fatalf("indexed: %v %v", test(pr), err)
	}
	// Another pull request is not the indexed one.
	if test(discovered(2, authored)) {
		t.Fatal("matched a pull request the index holds nothing for")
	}
}

func TestAutoReviewReadsDiscoveryMetadataOfAPullRequestNotIndexed(t *testing.T) {
	saved := []inboxes.Inbox{
		{ID: "failing", Query: "checks=failing", AutoReview: true},
		{ID: "merge", Query: "waiting=merge", AutoReview: true},
	}
	test, err := autoReviewService(nil, nil, saved).AutoReview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !test(discovered(1, func(pr *discovery.PullRequest) { pr.Checks = "failing" })) {
		t.Fatal("checks=failing missed discovery's failing checks")
	}
	ready := discovered(2, func(pr *discovery.PullRequest) {
		pr.AuthoredByMe, pr.Merge, pr.Checks = true, "ready", "passing"
	})
	if !test(ready) {
		t.Fatal("waiting=merge missed discovery's ready pull request")
	}
	if test(discovered(3, func(pr *discovery.PullRequest) { pr.Checks = "passing" })) {
		t.Fatal("matched passing checks of someone else's pull request")
	}
}

func TestAutoReviewMatchesFromDiscoveryWhenTheIndexFails(t *testing.T) {
	saved := []inboxes.Inbox{{ID: "mine", Query: "author=@me", AutoReview: true}}
	test, err := autoReviewService(nil, errors.New("index unreadable"), saved).AutoReview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !test(discovered(1, func(pr *discovery.PullRequest) { pr.AuthoredByMe = true })) || test(discovered(2, nil)) {
		t.Fatal("discovery fields did not decide")
	}
}
