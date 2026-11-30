package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/github"
)

func TestGraphQLPaginationEndpointsStatesAndIndependentBudgets(t *testing.T) {
	for _, host := range []string{"github.com", "tenant.ghe.com", "git.enterprise.example"} {
		t.Run(host, func(t *testing.T) {
			t.Setenv("GH_HOST", host)
			calls := 0
			failPage := false
			remaining := 4998
			now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
			reset := now.Add(time.Hour)
			client := github.New(func(context.Context, string) (string, error) { return "synthetic", nil }, github.Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				wantHost, wantPath := "api."+host, "/graphql"
				if host == "git.enterprise.example" {
					wantHost, wantPath = host, "/api/graphql"
				}
				if r.URL.Host != wantHost || r.Header.Get("Authorization") != "token synthetic" {
					t.Fatalf("endpoint/auth %s", r.URL)
				}
				headers := http.Header{"X-Ratelimit-Remaining": []string{"77"}}
				body := `[]`
				if r.Method == http.MethodPost {
					calls++
					if r.URL.Path != wantPath || r.Header.Get("If-None-Match") != "" {
						t.Fatalf("GraphQL endpoint/ETag %s", r.URL)
					}
					var request struct {
						Query     string
						Variables struct {
							Owner, Name string
							Cursor      *string
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Fatal(err)
					}
					if !strings.Contains(request.Query, "pullRequests(states: OPEN, orderBy: {field: UPDATED_AT, direction: DESC}, first: $first, after: $cursor)") || request.Variables.Owner != "acme" || request.Variables.Name != "app" {
						t.Fatalf("query %#v", request)
					}
					node := `{"number":1,"title":"First","headRefOid":"head1","headRefName":"branch","author":{"login":"viewer"},"headRepository":{"databaseId":1,"nameWithOwner":"acme/app"},"baseRepository":{"databaseId":1,"nameWithOwner":"acme/app"},"reviewDecision":"APPROVED","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]},"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","reviewThreads":{"nodes":[{"isResolved":false},{"isResolved":true},{"isResolved":false}],"pageInfo":{"hasNextPage":true}}}`
					hasNext, cursor := "true", "next"
					if request.Variables.Cursor != nil {
						if *request.Variables.Cursor != "next" {
							t.Fatalf("cursor %s", *request.Variables.Cursor)
						}
						if failPage {
							body = `{"errors":[{"type":"FORBIDDEN","message":"private secret"}]}`
						} else {
							node = `{"number":2,"title":"Second","headRefOid":"head2","author":{"login":"viewer"},"isDraft":true,"reviewDecision":"REVIEW_REQUIRED","latestOpinionatedReviews":{"nodes":[]},"latestReviews":{"nodes":[{"state":"COMMENTED"}]},"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]},"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`
						}
						hasNext, cursor = "false", ""
					}
					if !failPage || request.Variables.Cursor == nil {
						body = fmt.Sprintf(`{"data":{"viewer":{"login":"viewer"},"rateLimit":{"cost":2,"remaining":%d,"resetAt":%q},"repository":{"pullRequests":{"nodes":[%s],"pageInfo":{"hasNextPage":%s,"endCursor":%q}}}}}`, remaining, reset.Format(time.RFC3339), node, hasNext, cursor)
					}
				} else if strings.Contains(r.URL.Path, "/permission") {
					body = `{"permission":"write"}`
				} else if !strings.HasSuffix(r.URL.Path, "/user/teams") {
					t.Fatalf("unexpected REST request %s", r.URL)
				}
				return &http.Response{StatusCode: 200, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			s := New(client, appdbtest.TempDir(t))
			s.now = func() time.Time { return now }
			repo := github.Repository{Host: host, Owner: "acme", Name: "app"}
			got, err := s.Poll(context.Background(), repo)
			if err != nil || calls != 2 || len(got.PullRequests) != 2 {
				t.Fatalf("snapshot=%+v calls=%d err=%v", got, calls, err)
			}
			first, second := got.PullRequests[0], got.PullRequests[1]
			if first.Review != "approved" || first.ReviewRequired == nil || *first.ReviewRequired || first.Checks != "passing" || first.Merge != "ready" || first.Unresolved == nil || *first.Unresolved != 2 || !first.UnresolvedCapped {
				t.Fatalf("first=%+v", first)
			}
			if second.Review != "commented" || second.ReviewRequired == nil || !*second.ReviewRequired || second.Checks != "none" || second.Merge != "draft" || second.Unresolved == nil || *second.Unresolved != 0 || second.UnresolvedCapped {
				t.Fatalf("second=%+v", second)
			}
			// An approval no longer holds the first up; the second still needs one.
			if first.ReviewRequired == nil || *first.ReviewRequired || second.ReviewRequired == nil || !*second.ReviewRequired {
				t.Fatalf("review required: first=%v second=%v", first.ReviewRequired, second.ReviewRequired)
			}
			if got.Rate.Cost == nil || *got.Rate.Cost != 2 || got.Rate.Remaining == nil || *got.Rate.Remaining != 4998 || !got.Rate.Reset.Equal(reset) {
				t.Fatalf("rate=%+v", got.Rate)
			}
			// Another reader of the token sees the points left without a request.
			polled := calls
			if budget, err := s.GraphQLBudget(context.Background(), repo); err != nil || budget.Remaining == nil || *budget.Remaining != 4998 || !budget.Reset.Equal(reset) || calls != polled {
				t.Fatalf("budget=%+v err=%v calls=%d", budget, err, calls-polled)
			}
			now = got.NextPoll
			failPage = true
			cached, err := s.Poll(context.Background(), repo)
			if err == nil || !cached.Stale || len(cached.PullRequests) != 2 || cached.PullRequests[0].Review != "approved" || strings.Contains(cached.Error, "private secret") {
				t.Fatalf("failed refresh=%+v %v", cached, err)
			}
			failPage = false
			remaining = 0
			now = cached.NextPoll
			// The first page exhausts GraphQL points: it cannot fetch page two and
			// REST's positive remaining header must not restore those points.
			limited, err := s.Poll(context.Background(), repo)
			if err != errRateLimit || limited.Rate.Remaining == nil || *limited.Rate.Remaining != 0 || !limited.NextPoll.Equal(reset) || len(limited.PullRequests) != 2 {
				t.Fatalf("limited=%+v %v", limited, err)
			}
			before := calls
			restarted := New(client, s.directory)
			restarted.now = s.now
			if _, err := restarted.PollNow(context.Background(), repo); err != errRateLimit || calls != before {
				t.Fatalf("shared GraphQL budget not honored: %v calls=%d", err, calls)
			}
		})
	}
}

func TestGraphQLStateMappingsAndUnknown(t *testing.T) {
	for _, tc := range []struct {
		raw, review, checks, merge string
		count                      int
		capped                     bool
	}{
		{`{}`, "", "", "", -1, false},
		{`{"mergeable":"MERGEABLE","mergeStateStatus":"UNSTABLE","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}`, "", "failing", "blocked", -1, false},
		{`{"reviewDecision":"CHANGES_REQUESTED","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]},"mergeable":"CONFLICTING"}`, "changes_requested", "failing", "conflict", -1, false},
		{`{"latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"}]},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"PENDING"}}}]},"mergeStateStatus":"BLOCKED"}`, "approved", "running", "blocked", -1, false},
		// A check that already failed fails the checks while the others run.
		{`{"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"PENDING","contexts":{"checkRunCountsByState":[{"state":"IN_PROGRESS","count":3},{"state":"FAILURE","count":1}]}}}}]}}`, "", "failing", "", -1, false},
		{`{"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"PENDING","contexts":{"checkRunCountsByState":[{"state":"SUCCESS","count":2}],"statusContextCountsByState":[{"state":"ERROR","count":1}]}}}}]}}`, "", "failing", "", -1, false},
		{`{"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"PENDING","contexts":{"checkRunCountsByState":[{"state":"SUCCESS","count":2},{"state":"IN_PROGRESS","count":1},{"state":"FAILURE","count":0}]}}}}]}}`, "", "running", "", -1, false},
		{`{"latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"},{"state":"CHANGES_REQUESTED"}]},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"ERROR"}}}]},"mergeStateStatus":"BEHIND"}`, "changes_requested", "failing", "blocked", -1, false},
		{`{"latestOpinionatedReviews":{"nodes":[]},"reviewThreads":{"nodes":[]}}`, "unreviewed", "", "", 0, false},
		{`{"latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"}],"pageInfo":{"hasNextPage":true}},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FUTURE"}}}]},"mergeable":"UNKNOWN","mergeStateStatus":"UNKNOWN"}`, "", "", "", -1, false},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			var pr gqlPR
			if err := json.Unmarshal([]byte(tc.raw), &pr); err != nil {
				t.Fatal(err)
			}
			review, checks, merge, count, capped := pr.states()
			if review != tc.review || checks != tc.checks || merge != tc.merge || capped != tc.capped || tc.count < 0 && count != nil || tc.count >= 0 && (count == nil || *count != tc.count) {
				t.Fatalf("states=%s,%s,%s,%v,%t", review, checks, merge, count, capped)
			}
		})
	}
}

func TestReviewRequiredIsIndependentOfRecordedReviews(t *testing.T) {
	for _, decision := range []string{`null`, `"REVIEW_REQUIRED"`, `"APPROVED"`} {
		t.Run(decision, func(t *testing.T) {
			client := github.New(func(context.Context, string) (string, error) { return "synthetic", nil }, github.Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				body := `[]`
				if r.Method == http.MethodPost {
					body = fmt.Sprintf(`{"data":{"viewer":{"login":"viewer"},"repository":{"pullRequests":{"nodes":[{"number":1130,"headRefOid":"head","reviewDecision":%s,"latestOpinionatedReviews":{"nodes":[{"state":"COMMENTED"}]},"mergeStateStatus":"BLOCKED"}]}}}}`, decision)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			service := New(client, appdbtest.TempDir(t))
			repo := github.Repository{Host: "github.com", Owner: "acme", Name: "app"}
			snapshot, err := service.PollNow(context.Background(), repo)
			if err != nil || len(snapshot.PullRequests) != 1 {
				t.Fatalf("snapshot=%+v err=%v", snapshot, err)
			}
			pr := snapshot.PullRequests[0]
			if pr.ReviewRequired == nil || *pr.ReviewRequired != (decision == `"REVIEW_REQUIRED"`) || pr.Merge != "blocked" {
				t.Fatalf("PR=%+v", pr)
			}
			cached, err := service.Cached(context.Background(), repo)
			if err != nil || len(cached.PullRequests) != 1 || cached.PullRequests[0].ReviewRequired == nil || *cached.PullRequests[0].ReviewRequired != *pr.ReviewRequired {
				t.Fatalf("cached=%+v err=%v", cached, err)
			}
		})
	}
}

func TestOlderSnapshotDoesNotInventReviewRequirement(t *testing.T) {
	var pr PullRequest
	if err := json.Unmarshal([]byte(`{"review":"commented","merge":"blocked"}`), &pr); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(pr)
	if err != nil {
		t.Fatal(err)
	}
	if pr.ReviewRequired != nil || strings.Contains(string(data), `"review_required"`) {
		t.Fatalf("older snapshot invented a review requirement: %s", data)
	}
}

func TestGraphQLRequestCapAndRateErrorPreserveCache(t *testing.T) {
	for _, response := range []string{
		`{"errors":[{"type":"RATE_LIMITED"}]}`,
	} {
		t.Run(response, func(t *testing.T) {
			f := recordedFixture()
			s, now := service(t, f)
			if _, err := s.Poll(context.Background(), testRepo); err != nil {
				t.Fatal(err)
			}
			client := github.New(func(context.Context, string) (string, error) { return "synthetic", nil }, github.Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/graphql" {
					t.Fatalf("unexpected request %s", r.URL)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}, nil
			})})
			s.client = client
			*now = now.Add(time.Hour)
			got, err := s.Poll(context.Background(), testRepo)
			if err == nil || !got.Stale || len(got.PullRequests) != 4 || !got.PullRequests[1].ReviewRequestedFromMe {
				t.Fatalf("snapshot=%+v %v", got, err)
			}
			if strings.Contains(response, "RATE_LIMITED") && (err != errRateLimit || !got.Rate.RetryAt.Equal(now.Add(time.Minute))) {
				t.Fatalf("rate=%+v %v", got.Rate, err)
			}
		})
	}
}

// inboxService answers the inbox query with answer and records each attempt's
// page size and cursor.
func inboxService(t *testing.T, answer func(r *http.Request, call int) (int, string)) (*Service, *[][2]any) {
	t.Helper()
	before := inboxRetryDelay
	inboxRetryDelay = 0
	t.Cleanup(func() { inboxRetryDelay = before })
	var mu sync.Mutex
	calls := &[][2]any{}
	client := github.New(func(context.Context, string) (string, error) { return "synthetic", nil }, github.Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, `[]`
		switch {
		case r.Method == http.MethodPost:
			var request struct {
				Variables struct {
					First  int
					Cursor *string
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			cursor := ""
			if request.Variables.Cursor != nil {
				cursor = *request.Variables.Cursor
			}
			mu.Lock()
			*calls = append(*calls, [2]any{request.Variables.First, cursor})
			call := len(*calls)
			mu.Unlock()
			status, body = answer(r, call)
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
		case strings.Contains(r.URL.Path, "/permission"):
			body = `{"permission":"write"}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	s := New(client, appdbtest.TempDir(t))
	s.now = func() time.Time { return time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC) }
	return s, calls
}

// inboxPage is page number of last, with one pull request numbered number.
func inboxPage(number, last int) string {
	return fmt.Sprintf(`{"data":{"viewer":{"login":"viewer"},"repository":{"pullRequests":{"nodes":[{"number":%d,"headRefOid":"head","author":{"login":"viewer"},"baseRepository":{"databaseId":1,"nameWithOwner":"acme/app"}}],"pageInfo":{"hasNextPage":%t,"endCursor":"page%d"}}}}}`, number, number < last, number+1)
}

func TestInboxPageGatewayErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  func(call int) (int, string)
		pulls   int
		failed  string
		attempt [][2]any
	}{{
		// The failed page repeats its cursor at half the size, which stays
		// for the rest of the walk.
		name: "a gateway error is asked again smaller",
		answer: func(call int) (int, string) {
			return map[int]int{1: 200, 2: 502, 3: 200, 4: 200}[call], map[int]string{1: inboxPage(1, 3), 3: inboxPage(2, 3), 4: inboxPage(3, 3)}[call]
		},
		pulls:   3,
		attempt: [][2]any{{25, ""}, {25, "page2"}, {12, "page2"}, {12, "page3"}},
	}, {
		name:    "every gateway status is asked again",
		answer:  func(call int) (int, string) { return map[int]int{1: 503, 2: 504, 3: 200}[call], inboxPage(1, 1) },
		pulls:   1,
		attempt: [][2]any{{25, ""}, {12, ""}, {6, ""}},
	}, {
		name:    "a page gives up after its attempts",
		answer:  func(int) (int, string) { return http.StatusBadGateway, `` },
		failed:  "GitHub discovery HTTP 502",
		attempt: [][2]any{{25, ""}, {12, ""}, {6, ""}, {5, ""}},
	}, {
		name:    "another failure is not asked again",
		answer:  func(int) (int, string) { return http.StatusInternalServerError, `` },
		failed:  "GitHub discovery HTTP 500",
		attempt: [][2]any{{25, ""}},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			s, calls := inboxService(t, func(_ *http.Request, call int) (int, string) { return tc.answer(call) })
			got, err := s.Poll(context.Background(), testRepo)
			if (err != nil) != (tc.failed != "") || got.Error != tc.failed || got.Stale != (tc.failed != "") || len(got.PullRequests) != tc.pulls {
				t.Fatalf("snapshot=%+v err=%v", got, err)
			}
			// A failed poll may run again within seconds; the caller backs off
			// one that keeps failing.
			if wait := got.NextPoll.Sub(s.now()); tc.failed != "" && wait != failedRetry {
				t.Fatalf("failed poll next in %v, want within %v", wait, failedRetry)
			}
			if !reflect.DeepEqual(*calls, tc.attempt) {
				t.Fatalf("calls=%v want=%v", *calls, tc.attempt)
			}
		})
	}
}

func TestOnePullRequestWithManyReviewRequestsDoesNotFailTheRepository(t *testing.T) {
	s, _ := inboxService(t, func(*http.Request, int) (int, string) {
		return http.StatusOK, `{"data":{"viewer":{"login":"viewer"},"repository":{"pullRequests":{"nodes":[` +
			`{"number":1,"headRefOid":"head","author":{"login":"viewer"},"baseRepository":{"databaseId":1,"nameWithOwner":"acme/app"},"reviewRequests":{"nodes":[{"requestedReviewer":{"__typename":"User","login":"other"}}],"pageInfo":{"hasNextPage":true}}},` +
			`{"number":2,"headRefOid":"head","author":{"login":"viewer"},"baseRepository":{"databaseId":1,"nameWithOwner":"acme/app"}}` +
			`],"pageInfo":{"hasNextPage":false}}}}}`
	})
	got, err := s.Poll(context.Background(), testRepo)
	if err != nil || got.Stale || len(got.PullRequests) != 2 {
		t.Fatalf("snapshot=%+v err=%v", got, err)
	}
	if first, second := got.PullRequests[0], got.PullRequests[1]; !first.ReviewRequestsUnknown || !first.ReviewRequested || second.ReviewRequestsUnknown {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
}

func TestGraphQLErrorsAskAgainSmallerAndKeepGoodPages(t *testing.T) {
	partial := `{"data":{"viewer":{"login":"viewer"},"repository":{"pullRequests":{"nodes":[{"number":9}],"pageInfo":{"hasNextPage":false}}}},"errors":[{"type":"INTERNAL","path":["repository","pullRequests","nodes",0,"mergeable"]}]}`
	for _, tc := range []struct {
		name    string
		answer  func(call int) string
		pulls   int
		failed  bool
		attempt [][2]any
	}{{
		name: "a partial answer is asked again smaller",
		answer: func(call int) string {
			return map[int]string{1: inboxPage(1, 3), 2: inboxPage(2, 3), 3: partial, 4: inboxPage(3, 3)}[call]
		},
		pulls:   3,
		attempt: [][2]any{{25, ""}, {25, "page2"}, {25, "page3"}, {12, "page3"}},
	}, {
		name: "a page that keeps failing keeps the pages before it",
		answer: func(call int) string {
			if call == 1 {
				return inboxPage(1, 2)
			}
			return partial
		},
		pulls: 1, failed: true,
		attempt: [][2]any{{25, ""}, {25, "page2"}, {12, "page2"}, {6, "page2"}, {5, "page2"}},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			s, calls := inboxService(t, func(_ *http.Request, call int) (int, string) { return http.StatusOK, tc.answer(call) })
			got, err := s.Poll(context.Background(), testRepo)
			if (err != nil) != tc.failed || len(got.PullRequests) != tc.pulls {
				t.Fatalf("snapshot=%+v err=%v", got, err)
			}
			if !reflect.DeepEqual(*calls, tc.attempt) {
				t.Fatalf("calls=%v want=%v", *calls, tc.attempt)
			}
		})
	}
}

func TestIdleTimeoutStopsOnlyAPollGitHubStoppedAnswering(t *testing.T) {
	const idle = 200 * time.Millisecond
	for _, tc := range []struct {
		name   string
		stall  int
		queued bool
		failed bool
	}{
		// Twelve pages take longer than idle, but each is answered within it.
		{name: "a long poll that keeps being answered completes"},
		{name: "a poll whose request is not answered stops", stall: 3, failed: true},
		// Waiting behind another poll is not waiting on GitHub.
		{name: "a poll queued behind another for longer than idle completes", queued: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// How long the unanswered request waited before the poll gave
			// it up. Saving the failed poll afterwards is not timed: it is
			// disk work, slow on some machines, not waiting on GitHub.
			var stalled time.Duration
			s, _ := inboxService(t, func(r *http.Request, call int) (int, string) {
				if call == tc.stall {
					at := time.Now()
					<-r.Context().Done()
					stalled = time.Since(at)
				} else {
					time.Sleep(idle / 8)
				}
				return http.StatusOK, inboxPage(call, 12)
			})
			ctx, cancel := WithIdleTimeout(context.Background(), idle)
			defer cancel()
			started := time.Now()
			if tc.queued {
				l := s.repo(testRepo)
				l.poll.Lock()
				time.AfterFunc(2*idle, l.poll.Unlock)
			}
			got, err := s.Poll(ctx, testRepo)
			if tc.failed != (err != nil) || !tc.failed && len(got.PullRequests) != 12 {
				t.Fatalf("snapshot=%+v err=%v", got, err)
			}
			if tc.failed && (stalled == 0 || stalled > 10*idle) {
				t.Fatalf("the unanswered request waited %s", stalled)
			}
			if took := time.Since(started); !tc.failed && took < idle {
				t.Fatalf("took %s", took)
			}
		})
	}
}

func TestBehindOffersOnlyACleanOutOfDateBranch(t *testing.T) {
	for name, c := range map[string]struct {
		pr   gqlPR
		want bool
	}{
		"behind":      {gqlPR{MergeStateStatus: "BEHIND", Mergeable: "MERGEABLE"}, true},
		"conflicting": {gqlPR{MergeStateStatus: "BEHIND", Mergeable: "CONFLICTING"}, false},
		"draft":       {gqlPR{MergeStateStatus: "BEHIND", IsDraft: true}, false},
		"clean":       {gqlPR{MergeStateStatus: "CLEAN", Mergeable: "MERGEABLE"}, false},
		"blocked":     {gqlPR{MergeStateStatus: "BLOCKED"}, false},
	} {
		if got := c.pr.behind(); got != c.want {
			t.Errorf("%s: behind = %v, want %v", name, got, c.want)
		}
	}
}
