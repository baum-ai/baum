package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/baum-ai/baum/internal/github"
)

// checkSuite is one app's checks of a commit: for GitHub Actions, one run of
// a workflow.
type checkSuite struct {
	Conclusion  string
	WorkflowRun *struct {
		RunNumber int
		Event     string
		Workflow  struct{ DatabaseID int64 }
	}
}

// suitesReplaced is whether a later run of the same workflow, for the same
// event, replaced every cancelled run. A workflow that cancels its older runs
// leaves their jobs on the commit, and GitHub counts them as failing for good.
// A suite that failed since the checks were read keeps them failing.
func suitesReplaced(suites []checkSuite) bool {
	found := false
	for _, s := range suites {
		if failedRuns[s.Conclusion] {
			return false
		}
		if s.Conclusion != "CANCELLED" {
			continue
		}
		run := s.WorkflowRun
		if run == nil || !slices.ContainsFunc(suites, func(other checkSuite) bool {
			later := other.WorkflowRun
			return later != nil && later.Workflow == run.Workflow && later.Event == run.Event && later.RunNumber > run.RunNumber
		}) {
			return false
		}
		found = true
	}
	return found
}

func suitesQuery(repository github.Repository, numbers []int) (string, map[string]any) {
	var parameters, fields strings.Builder
	variables := map[string]any{"owner": repository.Owner, "name": repository.Name}
	for i, number := range numbers {
		fmt.Fprintf(&parameters, ", $n%d: Int!", i)
		fmt.Fprintf(&fields, "  p%d: pullRequest(number: $n%d) { headRefOid commits(last: 1) { nodes { commit { checkSuites(first: 100) { pageInfo { hasNextPage } nodes { conclusion workflowRun { runNumber event workflow { databaseId } } } } } } } }\n", i, i)
		variables[fmt.Sprintf("n%d", i)] = number
	}
	return "query LocalInboxSuites($owner: String!, $name: String!" + parameters.String() + ") {\n rateLimit { cost remaining resetAt }\n repository(owner: $owner, name: $name) {\n" + fields.String() + " }\n}\n", variables
}

// replaced reads the workflow runs of the pull requests that only cancelled
// checks fail, once for each time their checks are read. A failed read leaves
// them failing, as GitHub says, and the next poll asks again.
func (p *poll) replaced(ctx context.Context, repository github.Repository) {
	rollups := map[int]*rollup{}
	var numbers []int
	for number, row := range p.rows {
		if row.Commits == nil || len(row.Commits.Nodes) == 0 {
			continue
		}
		if r := row.Commits.Nodes[0].Commit.StatusCheckRollup; r != nil && r.Replaced == nil && r.onlyCancelled() {
			rollups[number] = r
			numbers = append(numbers, number)
		}
	}
	// The newest first: a poll reads at most watchLimit.
	slices.SortFunc(numbers, func(a, b int) int { return b - a })
	for chunk := range slices.Chunk(numbers[:min(len(numbers), watchLimit)], inboxPageSize) {
		query, variables := suitesQuery(repository, chunk)
		data, _, err := p.graphQL(ctx, query, variables)
		if err != nil {
			return
		}
		var response struct {
			Repository map[string]*struct {
				HeadRefOid string
				Commits    struct {
					Nodes []struct {
						Commit struct {
							CheckSuites *struct {
								PageInfo pageInfo
								Nodes    []checkSuite
							}
						}
					}
				}
			}
		}
		if json.Unmarshal(data, &response) != nil {
			return
		}
		for i, number := range chunk {
			pr := response.Repository[fmt.Sprintf("p%d", i)]
			if pr == nil || pr.HeadRefOid != p.rows[number].HeadRefOid || len(pr.Commits.Nodes) == 0 || pr.Commits.Nodes[0].Commit.CheckSuites == nil {
				continue
			}
			suites := pr.Commits.Nodes[0].Commit.CheckSuites
			rollups[number].Replaced = new(!suites.PageInfo.HasNextPage && suitesReplaced(suites.Nodes))
		}
	}
}
