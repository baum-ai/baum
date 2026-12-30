package consolidate

import (
	"strings"
	"testing"

	linear "github.com/baum-ai/baum/features"
)

func TestConsolidationShowsLinearContextOnlyWhenSet(t *testing.T) {
	merge := []Feature{{Title: "A", PullRequests: []PullRequestTitle{{Number: 1, Title: "a"}}}, {Title: "B"}}
	split := SplitInput{Title: "A", PullRequests: []PullRequest{{Number: 1, Title: "a"}}}
	m, err := RenderMerge(merge, DefaultMaxInputBytes)
	s, err2 := RenderSplit(split, DefaultMaxInputBytes)
	if err != nil || err2 != nil || strings.Contains(m.Input+s.Input, "linear") {
		t.Fatalf("Linear context without any: %s %s %v %v", m.Input, s.Input, err, err2)
	}
	merge[0].Issues, merge[0].Projects = []string{"TEAM-1"}, []string{"Exports"}
	split.PullRequests[0].Issues = []linear.Issue{{Key: "TEAM-1", Title: "CSV", Description: "left out", Project: "Exports"}}
	m, err = RenderMerge(merge, DefaultMaxInputBytes)
	s, err2 = RenderSplit(split, DefaultMaxInputBytes)
	if err != nil || err2 != nil ||
		!strings.Contains(m.Input, `"linear_issues":["TEAM-1"],"linear_projects":["Exports"]`) ||
		!strings.Contains(s.Input, `"linear_issues":[{"key":"TEAM-1","title":"CSV","project":"Exports"}]`) {
		t.Fatalf("%s %s %v %v", m.Input, s.Input, err, err2)
	}
	// Issues are cut after descriptions, before paths.
	split.PullRequests[0].Paths, split.PullRequests[0].Body = []string{"a"}, "body"
	full, _ := RenderSplit(split, DefaultMaxInputBytes)
	if cut, err := RenderSplit(split, len(full.Input)-len("body")-10); err != nil || cut.Cut.Issues != 1 || cut.Cut.Paths != 0 || strings.Contains(cut.Input, "TEAM-1") {
		t.Fatalf("%+v %v", cut, err)
	}
	// A withheld feature shows none.
	merge[0].Withheld = true
	if m, _ = RenderMerge(merge, DefaultMaxInputBytes); strings.Contains(m.Input, "TEAM-1") {
		t.Fatal(m.Input)
	}
}
