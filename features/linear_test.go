package features

import (
	"slices"
	"strings"
	"testing"
)

func TestRenderLinearBoundsIt(t *testing.T) {
	if RenderIssues(nil, MaxIssues, true) != nil || RenderProjects(nil, 5) != nil || RenderNames(nil) != nil || RenderKeys(nil) != nil {
		t.Fatal("no context renders as nothing")
	}
	var issues []Issue
	for range MaxIssues + 2 {
		issues = append(issues, Issue{Key: "TEAM-1", Title: strings.Repeat("t", 500), Description: strings.Repeat("d", 900), Project: " Exports "})
	}
	got := RenderIssues(issues, MaxIssues, true)
	if len(got) != MaxIssues || len([]rune(got[0].Title)) != maxIssueTitleRunes || len([]rune(got[0].Description)) != maxLinearDescription || got[0].Project != "Exports" {
		t.Fatalf("%+v", got[0])
	}
	if RenderIssues(issues, MaxIssues, false)[0].Description != "" {
		t.Fatal("a description without descriptions")
	}
	if names := RenderNames([]string{" Exports ", "Billing", "Exports", ""}); !slices.Equal(names, []string{"Exports", "Billing"}) {
		t.Fatal(names)
	}
	if keys := RenderKeys([]string{strings.Repeat("K", 50)}); len(keys[0]) != maxLinearKeyRunes {
		t.Fatal(keys)
	}
}
