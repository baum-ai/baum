package decisionlog

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

func TestSessionSourceReadsPromptsDecisionsAndImages(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "-work-widgets")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "scope", "claude"))); err != nil {
		t.Fatal(err)
	}
	save := func(id, path string) {
		t.Helper()
		if err := s.Save(ctx, Extraction{Meta: Meta{Agent: "claude-code", ID: id, Repository: scopeRepo, Path: path, Fingerprint: "f"}, ContentHash: "h-" + id,
			Decisions: []decisions.Decision{{ID: "d-" + id, Title: "No model", Summary: "Signals are read without a model.", Category: decisions.CategoryImplementation,
				Who: decisions.WhoHuman, Turns: []int{1}}}}); err != nil {
			t.Fatal(err)
		}
	}
	save(claudeScope, filepath.Join(dir, claudeScope+".jsonl"))
	// gone was captured, but its transcript is not there any more.
	save("gone", filepath.Join(dir, "gone.jsonl"))

	source := &SessionSource{Store: s, Home: home}
	got, err := source.Gather(ctx, reviewgroups.Unit{Repository: scopeRepo, Members: []reviewgroups.Member{
		{Ref: reviewgroups.SessionRef(claudeScope)}, {Ref: reviewgroups.SessionRef("gone")}, {Ref: reviewgroups.SessionRef("never")},
		{Ref: reviewgroups.PullRequestRef(42)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Members) != 0 || len(got.Evidence) != 3 {
		t.Fatalf("gathered %+v", got)
	}
	read := got.Evidence[0]
	if read.Member != reviewgroups.SessionRef(claudeScope) || len(read.Missing) != 0 {
		t.Fatalf("evidence = %+v", read)
	}
	for _, want := range []string{"Agent: claude-code", "Images pasted with the prompts: 0", "- No model: Signals are read without a model.",
		"1. Implement WID-2318: collect each session's scope signals without a model.", "2. /review focus on the tests"} {
		if !strings.Contains(read.Text, want) {
			t.Errorf("evidence lacks %q:\n%s", want, read.Text)
		}
	}
	// A capture skipped after the extraction leaves its decisions, named missing.
	execScope(t, s, `UPDATE capture_session SET skip_reason=? WHERE session_id=?`, ReasonTooLarge, claudeScope)
	stale, err := source.Gather(ctx, reviewgroups.Unit{Repository: scopeRepo, Members: []reviewgroups.Member{{Ref: reviewgroups.SessionRef(claudeScope)}}})
	if err != nil || !slices.Equal(stale.Evidence[0].Missing, []string{PartDecisions}) || !strings.Contains(stale.Evidence[0].Text, "Signals are read without a model.") {
		t.Fatalf("stale decisions = %+v, %v", stale, err)
	}
	if gone := got.Evidence[1]; !slices.Equal(gone.Missing, []string{PartPrompts, PartImages}) || !strings.Contains(gone.Text, "Signals are read without a model.") {
		t.Errorf("session without its transcript = %+v", gone)
	}
	if never := got.Evidence[2]; !slices.Equal(never.Missing, []string{PartPrompts, PartDecisions, PartImages}) || never.Text != "" {
		t.Errorf("session never captured = %+v", never)
	}
}

func TestFeatureSourceReadsTheUnitsFeatures(t *testing.T) {
	f := newTimelineFixture(t)
	ctx := context.Background()
	source := FeatureSource{Timeline: f.timeline}
	// F3 was merged into F1, which holds pull request 1; F2 holds session
	// s2 and has no text yet.
	got, err := source.Gather(ctx, reviewgroups.Unit{Repository: repo, Members: []reviewgroups.Member{
		{Ref: reviewgroups.Ref{Type: reviewgroups.MemberFeature, ID: "F3"}}, {Ref: reviewgroups.Ref{Type: reviewgroups.MemberFeature, ID: "nope"}},
		{Ref: reviewgroups.PullRequestRef(1)}, {Ref: reviewgroups.SessionRef("s2")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Members) != 0 || len(got.Evidence) != 3 {
		t.Fatalf("gathered %+v", got)
	}
	all := []string{PartDescription, PartKeyDecisions, PartPullRequests}
	if nope := got.Evidence[0]; nope.Member.ID != "nope" || !slices.Equal(nope.Missing, all) {
		t.Errorf("unknown feature = %+v", nope)
	}
	export := got.Evidence[1]
	if export.Member != (reviewgroups.Ref{Type: reviewgroups.MemberFeature, ID: "F1"}) || export.Title != "Widget export" || len(export.Missing) != 0 {
		t.Fatalf("F1 = %+v", export)
	}
	for _, want := range []string{"Holds this unit's #1", "About Widget export", "- implementation: Export as CSV.", "- #2 Add the export button (merged): Adds the button."} {
		if !strings.Contains(export.Text, want) {
			t.Errorf("F1 lacks %q:\n%s", want, export.Text)
		}
	}
	if strings.Contains(export.Text, "#1 Export widgets") {
		t.Errorf("the unit's own pull request is listed as another:\n%s", export.Text)
	}
	if drafts := got.Evidence[2]; drafts.Member.ID != "F2" || !slices.Equal(drafts.Missing, []string{PartDescription}) || !strings.Contains(drafts.Text, "Holds this unit's session s2") {
		t.Errorf("F2 = %+v", drafts)
	}

	// A repository whose decisions are off has no features to read.
	off, err := source.Gather(ctx, reviewgroups.Unit{Repository: "acme/off", Members: []reviewgroups.Member{
		{Ref: reviewgroups.PullRequestRef(1)}, {Ref: reviewgroups.Ref{Type: reviewgroups.MemberFeature, ID: "F1"}},
	}})
	if err != nil || len(off.Evidence) != 1 || !slices.Equal(off.Evidence[0].Missing, all) {
		t.Fatalf("acme/off = %+v, %v", off, err)
	}
}
