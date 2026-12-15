package discovery

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/github"
)

// GitHub started CI twice for one push and cancelled the first run. It calls
// the checks failed though the second run passed.
func TestReplacedCancelledRunsDoNotFailTheChecks(t *testing.T) {
	suite := func(conclusion, event string, workflow, number int) string {
		return fmt.Sprintf(`{"conclusion":%q,"workflowRun":{"runNumber":%d,"event":%q,"workflow":{"databaseId":%d}}}`, conclusion, number, event, workflow)
	}
	cancelled := suite("CANCELLED", "pull_request", 1, 6478)
	passed := suite("SUCCESS", "pull_request", 1, 6486)
	for name, tc := range map[string]struct {
		suites []string
		failed int
		more   bool
		head   string
		status int
		checks string
		merge  string
	}{
		"replaced":               {suites: []string{cancelled, passed}, checks: "passing", merge: "ready"},
		"not run again":          {suites: []string{cancelled}, checks: "failing", merge: "blocked"},
		"the latest cancelled":   {suites: []string{passed, suite("CANCELLED", "pull_request", 1, 6490)}, checks: "failing", merge: "blocked"},
		"another workflow":       {suites: []string{cancelled, suite("SUCCESS", "pull_request", 2, 9000)}, checks: "failing", merge: "blocked"},
		"another event":          {suites: []string{cancelled, suite("SUCCESS", "push", 1, 6486)}, checks: "failing", merge: "blocked"},
		"another app":            {suites: []string{cancelled, passed, `{"conclusion":"CANCELLED","workflowRun":null}`}, checks: "failing", merge: "blocked"},
		"the later run failed":   {suites: []string{cancelled, suite("FAILURE", "pull_request", 1, 6486)}, checks: "failing", merge: "blocked"},
		"a check failed too":     {suites: []string{cancelled, passed}, failed: 1, checks: "failing", merge: "blocked"},
		"more suites than read":  {suites: []string{cancelled, passed}, more: true, checks: "failing", merge: "blocked"},
		"head moved":             {suites: []string{cancelled, passed}, head: "newer", checks: "failing", merge: "blocked"},
		"the runs were not read": {status: 403, checks: "failing", merge: "blocked"},
	} {
		t.Run(name, func(t *testing.T) {
			client := github.New(func(context.Context, string) (string, error) { return "synthetic", nil }, github.Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				status, body := 200, `[]`
				if r.Method == http.MethodPost {
					raw, _ := io.ReadAll(r.Body)
					if strings.Contains(string(raw), "LocalInboxSuites") {
						if tc.status != 0 {
							status = tc.status
						}
						head := tc.head
						if head == "" {
							head = "head"
						}
						body = fmt.Sprintf(`{"data":{"repository":{"p0":{"headRefOid":%q,"commits":{"nodes":[{"commit":{"checkSuites":{"pageInfo":{"hasNextPage":%t},"nodes":[%s]}}}]}}}}}`, head, tc.more, strings.Join(tc.suites, ","))
					} else {
						body = fmt.Sprintf(`{"data":{"viewer":{"login":"viewer"},"repository":{"pullRequests":{"nodes":[{"number":1742,"headRefOid":"head","mergeable":"MERGEABLE","mergeStateStatus":"UNSTABLE","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{"checkRunCountsByState":[{"state":"CANCELLED","count":12},{"state":"SUCCESS","count":13},{"state":"FAILURE","count":%d}]}}}}]}}]}}}}`, tc.failed)
					}
				}
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			service := New(client, appdbtest.TempDir(t))
			repo := github.Repository{Host: "github.com", Owner: "acme", Name: "app"}
			snapshot, err := service.PollNow(context.Background(), repo)
			if err != nil || len(snapshot.PullRequests) != 1 {
				t.Fatalf("snapshot=%+v err=%v", snapshot, err)
			}
			if pr := snapshot.PullRequests[0]; pr.Checks != tc.checks || pr.Merge != tc.merge {
				t.Fatalf("checks=%s merge=%s", pr.Checks, pr.Merge)
			}
		})
	}
}
