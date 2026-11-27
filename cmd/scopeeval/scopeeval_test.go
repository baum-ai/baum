package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

const (
	rootA = "aaaaaaaa-0000-4000-8000-000000000001"
	rootB = "bbbbbbbb-0000-4000-8000-000000000002"
	rootC = "cccccccc-0000-4000-8000-000000000003"
)

// A session that set out to do two things is in two units; one that did
// nothing in the repository is in none.
func sampleCase() labelledCase {
	return labelledCase{
		ID:     "side-task",
		Covers: []string{"several_prs", "side_task"},
		Sessions: []caseSession{
			{Agent: "claude-code", ID: rootA}, {Agent: "codex", ID: rootB}, {Agent: "claude-code", ID: rootC},
		},
		Expected: []expectedUnit{
			{Title: "Faster widgets", Kind: reviewgroups.KindFix, Intent: "Make widgets load faster.", Sessions: []string{rootA, rootB}, PullRequests: []int{7, 8}, Confidence: "high", Reason: "Both PRs answer one request."},
			{Title: "Alias check", Kind: reviewgroups.KindFix, Intent: "Recheck aliases.", Sessions: []string{rootA}, PullRequests: []int{3}, Confidence: "low", Reason: "Only the prompts say so."},
		},
		NoUnit: []noUnit{{Session: rootC, Confidence: "medium", Reason: "Only says hello."}},
	}
}

func TestCheckRefusesIncomparableLabels(t *testing.T) {
	if err := (labelledSet{Repository: "acme/widgets", Cases: []labelledCase{sampleCase()}}).check(); err != nil {
		t.Fatalf("a valid set was refused: %v", err)
	}
	for name, change := range map[string]func(*labelledCase){
		"unplaced session":      func(c *labelledCase) { c.NoUnit = nil },
		"unit and no unit":      func(c *labelledCase) { c.NoUnit[0].Session = rootB },
		"session of no case":    func(c *labelledCase) { c.Expected[1].Sessions = []string{"dddddddd-0000-4000-8000-000000000004"} },
		"no confidence":         func(c *labelledCase) { c.Expected[0].Confidence = "" },
		"no reason":             func(c *labelledCase) { c.NoUnit[0].Reason = "" },
		"unknown kind":          func(c *labelledCase) { c.Expected[0].Kind = "" },
		"unknown cover":         func(c *labelledCase) { c.Covers = []string{"several"} },
		"session listed twice":  func(c *labelledCase) { c.Sessions = append(c.Sessions, c.Sessions[0]) },
		"unknown session agent": func(c *labelledCase) { c.Sessions[0].Agent = "vim" },
	} {
		c := sampleCase()
		change(&c)
		if err := c.check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Expected and proposed units become features of one case, side by side,
// with their pull requests and sessions, which the feature log needs listed.
func TestViewPutsProposedBesideExpected(t *testing.T) {
	at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	c := sampleCase()
	r := caseResult{
		labelledCase: c,
		Signals: []decisionlog.ScopeSignals{
			{Branches: []string{"paul/faster-widgets"}, Prompts: []decisionlog.ScopePrompt{{Text: "make it fast", At: &at}}},
			{}, {},
		},
		Proposed: []reviewgroups.Unit{{
			Title: "Widget speed", Kind: reviewgroups.KindFix, Intent: "Speed up widgets.", Reasons: []string{"One session."},
			Members: []reviewgroups.Member{
				{Ref: reviewgroups.SessionRef(rootA), Method: "session", Confidence: 1, Reason: "the root session"},
				{Ref: reviewgroups.PullRequestRef(7), Method: "created", Confidence: 1, Reason: "the session created it"},
			},
		}},
	}
	v := newViewBuilder(func(number int) (viewPullRequest, error) {
		return viewPull(number, "PR", "closed", number == 7), nil
	})
	if err := v.addCase(r); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, f := range v.view().Features {
		titles = append(titles, f.Title)
	}
	want := "side-task · expected · Faster widgets|side-task · expected · Alias check|side-task · expected · no unit|side-task · proposed · Widget speed"
	if got := strings.Join(titles, "|"); got != want {
		t.Fatalf("features %s, want %s", got, want)
	}
	proposed := v.view().Features[3]
	if proposed.Status != "shipped" || len(proposed.Pulls) != 1 || proposed.Sessions[0].Session != rootA ||
		!strings.Contains(proposed.Description, "the session created it") || !proposed.LastActivityAt.Equal(at) {
		t.Fatalf("proposed feature %+v", proposed)
	}
	if s := v.view().Sessions; len(s) != 3 || s[0].Branch != "paul/faster-widgets" || s[1].Vendor != "codex" {
		t.Fatalf("sessions %+v", s)
	}
	if _, err := json.Marshal(v.view()); err != nil {
		t.Fatal(err)
	}
}

// The labelled set kept beside this module, when there is one, passes the
// checks a run makes before reading anything.
func TestKeptSetIsValid(t *testing.T) {
	path := cmp.Or(os.Getenv("SCOPEEVAL_CASES"), "../../../tools/prompt-eval/scoper/cases.json")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no labelled set at " + path)
	}
	if _, err := loadSet(path); err != nil {
		t.Fatal(err)
	}
}
