package assign

import (
	"strings"
	"testing"

	"github.com/baum-ai/baum/features"
)

// Only the Linear version shows Linear context; another renders the same
// input as without it.
func TestLinearVersionShowsLinearContext(t *testing.T) {
	plain := Item{PullRequest: &PullRequest{Title: "Export", Paths: []string{"a"}}}
	candidates := []Candidate{{ID: "x", Title: "Exports", Paths: []string{"a"}}}
	before, err := Public.Render(RepositoryVersion, plain, candidates)
	if err != nil {
		t.Fatal(err)
	}
	linked := Item{PullRequest: &PullRequest{Title: "Export", Paths: []string{"a"},
		Issues:   []features.Issue{{Key: "TEAM-1", Title: "CSV export", Description: "Why", State: "Done", Project: "Exports"}},
		Projects: []features.Project{{Name: "Exports", Description: "Goal", Status: "Started"}}}}
	candidates[0].Issues, candidates[0].Projects = []string{"TEAM-1"}, []string{"Exports"}
	if got, err := Public.Render(RepositoryVersion, linked, candidates); err != nil || got != before {
		t.Fatalf("another version shows Linear context: %s %v", got, err)
	}
	got, err := Public.Render(RepositoryLinearVersion, linked, candidates)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"linear_issues":[{"key":"TEAM-1","title":"CSV export","description":"Why","state":"Done","project":"Exports"}]`,
		`"linear_projects":[{"name":"Exports","description":"Goal","status":"Started"}]`, `"linear_issues":["TEAM-1"],"linear_projects":["Exports"]`} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %s: %s", want, got)
		}
	}
	if prompt, _ := Public.Prompt(RepositoryLinearVersion); !strings.Contains(prompt, features.LinearNote) {
		t.Fatal("the Linear version does not describe its context")
	}
}
