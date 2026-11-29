package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// labelledSet is the labelled set: real root sessions of one repository,
// grouped into cases, with the units a person expects from them.
type labelledSet struct {
	Repository string         `json:"repository"`
	Cases      []labelledCase `json:"cases"`
}

// labelledCase is the sessions a scoper is given together and the units
// expected from them. Covers names what the case exercises (coverKinds).
type labelledCase struct {
	ID       string         `json:"id"`
	Covers   []string       `json:"covers"`
	Note     string         `json:"note,omitempty"`
	Sessions []caseSession  `json:"sessions"`
	Expected []expectedUnit `json:"expected"`
	NoUnit   []noUnit       `json:"no_unit,omitempty"`
}

type caseSession struct {
	Agent string `json:"agent"`
	ID    string `json:"id"`
}

// expectedUnit is one labelled unit: its root sessions (by ID) and pull
// requests (by number), and how sure the labeller is of it and why.
type expectedUnit struct {
	Title        string            `json:"title"`
	Kind         reviewgroups.Kind `json:"kind"`
	Intent       string            `json:"intent"`
	Sessions     []string          `json:"sessions"`
	PullRequests []int             `json:"pull_requests"`
	// Commits are commits without a pull request, by SHA, as a time-window
	// unit holds them; the review subcommand reads them from the clone.
	Commits    []string `json:"commits,omitempty"`
	Confidence string   `json:"confidence"`
	Reason     string   `json:"reason"`
}

// noUnit is a session of a case that should be in no unit, such as one that
// did nothing in the repository.
type noUnit struct {
	Session    string `json:"session"`
	Confidence string `json:"confidence"`
	Reason     string `json:"reason"`
}

var (
	coverKinds  = []string{"several_prs", "several_sessions", "side_task", "no_pr", "shared_branch", "single", "time_window"}
	confidences = []string{"high", "medium", "low"}
	unitKinds   = []reviewgroups.Kind{reviewgroups.KindFeature, reviewgroups.KindFix, reviewgroups.KindRefactor, reviewgroups.KindChore, reviewgroups.KindInvestigation}
	agents      = []string{livesessions.AgentClaudeCode, livesessions.AgentCodex, livesessions.AgentCursor}
)

func loadSet(path string) (labelledSet, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return labelledSet{}, err
	}
	var set labelledSet
	if err := json.Unmarshal(data, &set); err != nil {
		return labelledSet{}, fmt.Errorf("%s: %w", path, err)
	}
	return set, set.check()
}

// check refuses a set whose labels cannot be compared: every session of a
// case is in at least one expected unit (a session with a side task is in
// two) or in no_unit, never both.
func (s labelledSet) check() error {
	if s.Repository == "" || len(s.Cases) == 0 {
		return fmt.Errorf("the set needs a repository and cases")
	}
	seen := map[string]bool{}
	for _, c := range s.Cases {
		if c.ID == "" || seen[c.ID] {
			return fmt.Errorf("case %q: missing or repeated id", c.ID)
		}
		seen[c.ID] = true
		if err := c.check(); err != nil {
			return fmt.Errorf("case %s: %w", c.ID, err)
		}
	}
	return nil
}

func (c labelledCase) check() error {
	// A time window's units need no sessions: their commits carry them.
	windows := len(c.Expected) > 0 && !slices.ContainsFunc(c.Expected, func(u expectedUnit) bool { return len(u.Commits) == 0 })
	if len(c.Covers) == 0 || (len(c.Sessions) == 0 && !windows) || len(c.Expected)+len(c.NoUnit) == 0 {
		return fmt.Errorf("needs covers, sessions and expected units")
	}
	for _, cover := range c.Covers {
		if !slices.Contains(coverKinds, cover) {
			return fmt.Errorf("unknown cover %q", cover)
		}
	}
	placed := map[string]string{}
	for _, s := range c.Sessions {
		if !slices.Contains(agents, s.Agent) || s.ID == "" {
			return fmt.Errorf("session %q of agent %q", s.ID, s.Agent)
		}
		if _, ok := placed[s.ID]; ok {
			return fmt.Errorf("session %s listed twice", s.ID)
		}
		placed[s.ID] = ""
	}
	place := func(id, where string) error {
		was, ok := placed[id]
		switch {
		case !ok:
			return fmt.Errorf("session %s is not one of the case's", id)
		case was != "" && (was == "no_unit" || where == "no_unit"):
			return fmt.Errorf("session %s is both in a unit and in no unit", id)
		}
		placed[id] = where
		return nil
	}
	for _, u := range c.Expected {
		if u.Title == "" || u.Intent == "" || len(u.Sessions)+len(u.Commits) == 0 || !slices.Contains(unitKinds, u.Kind) {
			return fmt.Errorf("unit %q needs a title, an intent, a kind and sessions or commits", u.Title)
		}
		if err := checkConfidence(u.Confidence, u.Reason); err != nil {
			return fmt.Errorf("unit %q: %w", u.Title, err)
		}
		for _, id := range u.Sessions {
			if err := place(id, "unit"); err != nil {
				return err
			}
		}
	}
	for _, n := range c.NoUnit {
		if err := checkConfidence(n.Confidence, n.Reason); err != nil {
			return fmt.Errorf("no_unit %s: %w", n.Session, err)
		}
		if err := place(n.Session, "no_unit"); err != nil {
			return err
		}
	}
	for id, where := range placed {
		if where == "" {
			return fmt.Errorf("session %s is in no expected unit and not in no_unit", id)
		}
	}
	return nil
}

func checkConfidence(confidence, reason string) error {
	if !slices.Contains(confidences, confidence) || reason == "" {
		return fmt.Errorf("needs a confidence (high, medium or low) and a reason")
	}
	return nil
}
