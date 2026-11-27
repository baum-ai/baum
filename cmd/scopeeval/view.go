package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// logView is a feature log as the prompt evaluation viewer loads it: each
// unit, expected or proposed, is a feature holding its pull requests and
// sessions, titled with its case and side so the two sit next to each other.
type logView struct {
	Sessions  []*viewSession `json:"sessions"`
	Decisions []struct{}     `json:"decisions"`
	Features  []viewFeature  `json:"features"`
}

type viewSession struct {
	ID        string    `json:"id"`
	Person    *struct{} `json:"person"`
	Vendor    string    `json:"vendor"`
	Branch    string    `json:"branch"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	Turns     struct{}  `json:"turns"`
}

type viewFeature struct {
	ID              string               `json:"id"`
	Title           string               `json:"title"`
	Description     string               `json:"description"`
	Digest          *string              `json:"digest"`
	Status          string               `json:"status"`
	FirstActivityAt time.Time            `json:"first_activity_at"`
	LastActivityAt  time.Time            `json:"last_activity_at"`
	People          []struct{}           `json:"people"`
	Key             []string             `json:"key"`
	Pulls           []viewPullRequest    `json:"pulls"`
	Sessions        []viewFeatureSession `json:"sessions"`
}

type viewPullRequest struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	State       string   `json:"state"`
	Draft       bool     `json:"draft"`
	Merged      bool     `json:"merged"`
	ReviewState string   `json:"review_state"`
	Summary     *string  `json:"summary"`
	Decisions   []string `json:"decisions"`
}

type viewFeatureSession struct {
	Session   string   `json:"session"`
	Decisions []string `json:"decisions"`
}

func viewPull(number int, title, state string, merged bool) viewPullRequest {
	if state != "open" {
		state = "closed"
	}
	return viewPullRequest{Number: number, Title: title, State: state, Merged: merged, ReviewState: "none", Decisions: []string{}}
}

type viewBuilder struct {
	pull     func(number int) (viewPullRequest, error)
	sessions map[string]*viewSession
	out      logView
}

func newViewBuilder(pull func(number int) (viewPullRequest, error)) *viewBuilder {
	return &viewBuilder{pull: pull, sessions: map[string]*viewSession{}, out: logView{Decisions: []struct{}{}, Features: []viewFeature{}}}
}

func (b *viewBuilder) view() *logView { return &b.out }

// addCase adds the case's expected units, then the proposed ones, all dated
// by the case's sessions so the feature log keeps them together.
func (b *viewBuilder) addCase(r caseResult) error {
	var first, last time.Time
	for i, s := range r.Sessions {
		session := b.session(s.ID, s.Agent, r.Signals[i])
		if !session.StartedAt.IsZero() && (first.IsZero() || session.StartedAt.Before(first)) {
			first = session.StartedAt
		}
		if session.EndedAt.After(last) {
			last = session.EndedAt
		}
	}
	for _, u := range r.Expected {
		text := fmt.Sprintf("%s\n\nKind %s, %s confidence: %s\n\nSessions: %s", u.Intent, u.Kind, u.Confidence, u.Reason, shortIDs(u.Sessions))
		if err := b.feature(r.ID+" · expected · "+u.Title, text, u.Sessions, u.PullRequests, first, last); err != nil {
			return err
		}
	}
	for _, n := range r.NoUnit {
		text := fmt.Sprintf("Expected in no unit, %s confidence: %s\n\nSessions: %s", n.Confidence, n.Reason, shortIDs([]string{n.Session}))
		if err := b.feature(r.ID+" · expected · no unit", text, []string{n.Session}, nil, first, last); err != nil {
			return err
		}
	}
	if r.Failure != "" {
		return b.feature(r.ID+" · proposed · failed", r.Failure, nil, nil, first, last)
	}
	for _, u := range r.Proposed {
		var sessions []string
		var pulls []int
		lines := append([]string{u.Intent, "", "Kind " + string(u.Kind) + "."}, u.Reasons...)
		for _, m := range u.Members {
			lines = append(lines, fmt.Sprintf("%s %s (%s, %.2f): %s", m.Type, m.ID, m.Method, m.Confidence, m.Reason))
			switch m.Type {
			case reviewgroups.MemberSession:
				sessions = append(sessions, m.ID)
			case reviewgroups.MemberPullRequest:
				if number, err := strconv.Atoi(m.ID); err == nil {
					pulls = append(pulls, number)
				}
			}
		}
		lines = append(lines, "", "Sessions: "+shortIDs(sessions))
		if err := b.feature(r.ID+" · proposed · "+u.Title, strings.Join(lines, "\n"), sessions, pulls, first, last); err != nil {
			return err
		}
	}
	return nil
}

// session adds a root session once, dated by its prompts.
func (b *viewBuilder) session(id, agent string, signals decisionlog.ScopeSignals) *viewSession {
	s, ok := b.sessions[id]
	if ok && (s.Vendor != "" || agent == "") {
		return s
	}
	if !ok {
		s = &viewSession{ID: id}
		b.sessions[id] = s
		b.out.Sessions = append(b.out.Sessions, s)
	}
	// A proposed unit can name a session before its own case adds it.
	s.Vendor = strings.ReplaceAll(agent, "-", "_")
	if len(signals.Branches) > 0 {
		s.Branch = signals.Branches[0]
	}
	for _, p := range signals.Prompts {
		if p.At == nil {
			continue
		}
		if s.StartedAt.IsZero() || p.At.Before(s.StartedAt) {
			s.StartedAt = p.At.UTC()
		}
		if p.At.After(s.EndedAt) {
			s.EndedAt = p.At.UTC()
		}
	}
	return s
}

func (b *viewBuilder) feature(title, description string, sessions []string, pulls []int, first, last time.Time) error {
	f := viewFeature{
		ID: fmt.Sprintf("5c09e000-0000-4000-8000-%012d", len(b.out.Features)+1), Title: title, Description: description,
		Status: "in_progress", FirstActivityAt: first, LastActivityAt: last,
		People: []struct{}{}, Key: []string{}, Pulls: []viewPullRequest{}, Sessions: []viewFeatureSession{},
	}
	for _, number := range pulls {
		pull, err := b.pull(number)
		if err != nil {
			return err
		}
		f.Pulls = append(f.Pulls, pull)
	}
	if len(f.Pulls) > 0 && !slices.ContainsFunc(f.Pulls, func(p viewPullRequest) bool { return p.State == "open" }) {
		f.Status = "abandoned"
		if slices.ContainsFunc(f.Pulls, func(p viewPullRequest) bool { return p.Merged }) {
			f.Status = "shipped"
		}
	}
	for _, id := range sessions {
		// A proposed unit may name a session outside the case.
		b.session(id, "", decisionlog.ScopeSignals{})
		f.Sessions = append(f.Sessions, viewFeatureSession{Session: id, Decisions: []string{}})
	}
	b.out.Features = append(b.out.Features, f)
	return nil
}

// shortIDs names sessions by the first eight characters of their IDs: the
// feature list counts a feature's sessions by its decisions, of which this
// view has none.
func shortIDs(ids []string) string {
	short := make([]string, len(ids))
	for i, id := range ids {
		short[i] = id[:min(8, len(id))]
	}
	return strings.Join(short, ", ")
}
