package decisionlog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

func TestSessionSourceReadsPromptsAndDecisions(t *testing.T) {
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
	// Prompts and decisions are quoted.
	for _, want := range []string{"Agent: claude-code", "> - No model: Signals are read without a model.",
		"Prompt 1:\n> Implement WID-2318: collect each session's scope signals without a model.", "Prompt 2:\n> /review focus on the tests"} {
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
	if gone := got.Evidence[1]; !slices.Equal(gone.Missing, []string{PartPrompts}) || !strings.Contains(gone.Text, "Signals are read without a model.") {
		t.Errorf("session without its transcript = %+v", gone)
	}
	if never := got.Evidence[2]; !slices.Equal(never.Missing, []string{PartPrompts, PartDecisions}) || never.Text != "" {
		t.Errorf("session never captured = %+v", never)
	}
}

func TestFeatureSourceReadsTheUnitsFeatures(t *testing.T) {
	f := newTimelineFixture(t)
	ctx := context.Background()
	source := FeatureSource{Timeline: f.timeline}
	// F1 holds pull request 1; F2 holds session s2 and has no text yet.
	got, err := source.Gather(ctx, reviewgroups.Unit{Repository: repo, Members: []reviewgroups.Member{
		{Ref: reviewgroups.PullRequestRef(1)}, {Ref: reviewgroups.SessionRef("s2")}, {Ref: reviewgroups.SessionRef("unplaced")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Members) != 0 || len(got.Evidence) != 2 {
		t.Fatalf("gathered %+v", got)
	}
	export := got.Evidence[0]
	if export.Member != (reviewgroups.Ref{Type: reviewgroups.RefFeature, ID: "F1"}) || export.Title != "Widget export" || len(export.Missing) != 0 {
		t.Fatalf("F1 = %+v", export)
	}
	// What the feature log wrote, and pull request titles, are quoted.
	for _, want := range []string{"Holds this unit's #1", "> About Widget export", "> - implementation: Export as CSV.", "- #2 (merged):\n> Add the export button\n> Adds the button."} {
		if !strings.Contains(export.Text, want) {
			t.Errorf("F1 lacks %q:\n%s", want, export.Text)
		}
	}
	if strings.Contains(export.Text, "Export widgets as CSV") {
		t.Errorf("the unit's own pull request is listed as another:\n%s", export.Text)
	}
	if drafts := got.Evidence[1]; drafts.Member.ID != "F2" || !slices.Equal(drafts.Missing, []string{PartDescription}) || !strings.Contains(drafts.Text, "Holds this unit's session s2") {
		t.Errorf("F2 = %+v", drafts)
	}

	// A repository whose decisions are off has no features to read.
	off, err := source.Gather(ctx, reviewgroups.Unit{Repository: "acme/off", Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(1)}}})
	if err != nil || len(off.Evidence) != 0 {
		t.Fatalf("acme/off = %+v, %v", off, err)
	}
}

func TestFeatureSourceNotesFeaturesBeyondItsBound(t *testing.T) {
	f := newTimelineFixture(t)
	ctx := context.Background()
	version, err := f.store.LiveVersion(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	unit := reviewgroups.Unit{Repository: repo}
	for i := range maxUnitFeatures + 2 {
		id, number := fmt.Sprintf("X%d", i), 100+i
		f.exec(`INSERT INTO feature(id, version_id, repository, title, description, digest, key_decisions_json, membership_version, summarized_version,
changed_at, created_at, updated_at) VALUES (?,?,?,?,'d','g','[]',1,1,0,0,0)`, id, version, repo, "Feature "+id)
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,?,?,'assigner',0)`, version, repo, number, id)
		unit.Members = append(unit.Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(number)})
	}
	got, err := FeatureSource{Timeline: f.timeline}.Gather(ctx, unit)
	if err != nil || len(got.Evidence) != maxUnitFeatures {
		t.Fatalf("gathered %d evidence, %v", len(got.Evidence), err)
	}
	if last := got.Evidence[maxUnitFeatures-1].Text; !strings.Contains(last, "in 2 more features, not read here") {
		t.Fatalf("last feature:\n%s", last)
	}
}

func TestUnitFactsReadsPullRequestsAndSessions(t *testing.T) {
	ctx := context.Background()
	c := &clock{now: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	s := openStore(t, c)
	merged := c.now.Add(-time.Hour)
	if err := s.SavePulls(ctx, "o/r", []github.ListedPull{
		{Number: 3, Title: "Fix UTF-8 names", State: "closed", HeadRef: "sam/wid-41-names", HeadSHA: "a", BaseSHA: "b", CreatedAt: merged, UpdatedAt: merged, MergedAt: &merged, ClosedAt: &merged},
		{Number: 4, Title: "WID-7: Open work", State: "open", HeadRef: "feature", HeadSHA: "c", BaseSHA: "b", CreatedAt: merged, UpdatedAt: merged},
		{Number: 5, Title: "Not a member", State: "open", HeadSHA: "d", BaseSHA: "b", CreatedAt: merged, UpdatedAt: merged},
	}, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := s.putScope(ctx, SessionScope{Agent: "codex", SessionID: "s1", Repository: "o/r", Kind: reviewgroups.KindFix, Title: "Names", Intent: "Fix names.", ExtractedAt: c.now}); err != nil {
		t.Fatal(err)
	}
	facts, err := s.UnitFacts(ctx, "O/R", []int{3, 4, 9}, []string{"s1", "s2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := reviewgroups.MemberFacts{
		Pulls: map[int]reviewgroups.PullFacts{
			3: {Title: "Fix UTF-8 names", State: "merged", IssueKeys: []string{"WID-41", "UTF-8"}},
			4: {Title: "WID-7: Open work", State: "open", IssueKeys: []string{"WID-7"}},
		},
		Sessions: map[string]reviewgroups.SessionFacts{"s1": {Agent: "codex", Title: "Names"}},
		Commits:  map[string]reviewgroups.CommitFacts{},
	}
	if !reflect.DeepEqual(facts, want) {
		t.Errorf("facts = %+v, want %+v", facts, want)
	}
}
