package summary

import (
	"strings"
	"testing"

	"github.com/baum-ai/baum/features"
)

func TestRenderFeatureShowsLinearContextOnlyWhenSet(t *testing.T) {
	input := FeatureInput{PullRequests: []PullRequestInfo{{Number: 1, State: "merged", Title: "Export"}, {Number: 2, State: "merged", Title: "Export fix"}}, Paths: []string{"a"}}
	plain, err := RenderFeature(input, DefaultMaxInputBytes)
	if err != nil || strings.Contains(plain.Input, "linear") {
		t.Fatalf("Linear context without any: %s %v", plain.Input, err)
	}
	issue := features.Issue{Key: "TEAM-1", Title: "CSV export", Description: "Customers need spreadsheets"}
	input.PullRequests[0].Issues, input.PullRequests[1].Issues = []features.Issue{issue}, []features.Issue{issue}
	input.Projects = []features.Project{{Name: "Exports", Status: "Started"}}
	linked, err := RenderFeature(input, DefaultMaxInputBytes)
	if err != nil || strings.Count(linked.Input, `"linear_issues":["TEAM-1"]`) != 2 || strings.Count(linked.Input, "Customers need spreadsheets") != 1 ||
		!strings.Contains(linked.Input, `"linear_issues":[{"key":"TEAM-1","title":"CSV export","description":"Customers need spreadsheets"}]`) ||
		!strings.Contains(linked.Input, `"linear_projects":[{"name":"Exports","status":"Started"}]`) {
		t.Fatalf("%s %v", linked.Input, err)
	}
	if _, err := Public.Request(RepositoryLinearVersion, Feature, linked.Input, MaxOutputTokens); err != nil {
		t.Fatal(err)
	}
	// Issue descriptions are cut with pull request descriptions, before
	// decisions and paths.
	input.PullRequests[0].Body = "body"
	full, _ := RenderFeature(input, DefaultMaxInputBytes)
	cut, err := RenderFeature(input, len(full.Input)-len("body")-10)
	if err != nil || cut.Cut.PullRequestDescriptions != 1 || cut.Cut.IssueDescriptions != 1 || cut.Cut.Paths != 0 || strings.Contains(cut.Input, "Customers") {
		t.Fatalf("%+v %v", cut, err)
	}
}
