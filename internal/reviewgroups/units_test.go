package reviewgroups

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
)

// sessionScoper is a test Scoper: each session and the pull requests it
// created form a unit, and sessions sharing a pull request join one. A unit
// keeps the ID of the current unit it shares a session with.
type sessionScoper struct {
	// created maps a session to the pull requests it created.
	created map[string][]int
}

func (sessionScoper) Name() string { return "test_session" }

func (s sessionScoper) Scope(_ context.Context, repository string, current []Unit) ([]Unit, error) {
	previous := map[string]string{}
	for _, unit := range current {
		for _, m := range unit.Members {
			if m.Type == MemberSession {
				previous[m.ID] = unit.ID
			}
		}
	}
	sessions := make([]string, 0, len(s.created))
	for id := range s.created {
		sessions = append(sessions, id)
	}
	slices.Sort(sessions)
	byPR := map[int]int{}
	var units []Unit
	for _, session := range sessions {
		at := -1
		for _, pr := range s.created[session] {
			if i, ok := byPR[pr]; ok {
				at = i
			}
		}
		if at < 0 {
			at = len(units)
			units = append(units, Unit{Repository: repository, Kind: KindFeature, Title: "Work of " + session, Reasons: []string{"sessions and the pull requests they created"}})
		}
		if units[at].ID == "" {
			units[at].ID = previous[session]
		}
		units[at].Members = append(units[at].Members, Member{Ref: SessionRef(session), Method: "root_session", Confidence: 1, Reason: "the session did the work"})
		for _, pr := range s.created[session] {
			if _, ok := byPR[pr]; ok {
				continue
			}
			byPR[pr] = at
			units[at].Members = append(units[at].Members, Member{Ref: PullRequestRef(pr), Method: "pr_created", Confidence: 0.95, Reason: session + " created it"})
		}
	}
	return units, nil
}

// issueSource is a test Source: it adds the Linear issue keys a unit's title
// names, with their text when it has it and marked missing otherwise.
type issueSource struct{ text map[string]string }

func (issueSource) Name() string { return "test_linear" }

var issueKey = regexp.MustCompile(`[A-Z]+-[0-9]+`)

func (s issueSource) Gather(_ context.Context, unit Unit) (Gathered, error) {
	var out Gathered
	for _, key := range issueKey.FindAllString(unit.Title, -1) {
		ref := Ref{Type: MemberLinearIssue, ID: key}
		out.Members = append(out.Members, Member{Ref: ref, Method: "reference", Confidence: 0.9, Reason: "the title names it"})
		context := Context{Member: ref, Title: key}
		if text, ok := s.text[key]; ok {
			context.Text = text
		} else {
			context.Missing = []string{"description"}
		}
		out.Context = append(out.Context, context)
	}
	return out, nil
}

var (
	_ Scoper = sessionScoper{}
	_ Source = issueSource{}
)

func scope(t *testing.T, s *Store, scoper Scoper, repository string) []Unit {
	t.Helper()
	ctx := context.Background()
	current, err := s.Units(ctx, repository, scoper.Name())
	if err != nil {
		t.Fatal(err)
	}
	units, err := scoper.Scope(ctx, repository, current)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.ReplaceUnits(ctx, repository, scoper.Name(), units)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func unitIDs(units []Unit) []string {
	out := []string{}
	for _, u := range units {
		out = append(out, u.ID)
	}
	return out
}

func TestUnitsSurviveRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(appdbtest.TempDir(t), "state", "app.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	saved := scope(t, s, sessionScoper{created: map[string][]int{"s1": {3, 4}}}, "Acme/Widgets")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	got, err := s.Unit(ctx, saved[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repository != "acme/widgets" || got.Scoper != "test_session" || got.Kind != KindFeature || got.Title != "Work of s1" || !slices.Equal(got.Reasons, saved[0].Reasons) || !got.CreatedAt.Equal(saved[0].CreatedAt) {
		t.Fatalf("unit after restart = %+v, saved %+v", got, saved[0])
	}
	if !slices.Equal(got.Members, saved[0].Members) || len(got.Members) != 3 {
		t.Fatalf("members after restart = %+v, saved %+v", got.Members, saved[0].Members)
	}
	byPR, err := s.UnitsOfPullRequest(ctx, "acme/widgets", 4)
	if err != nil || !slices.Equal(unitIDs(byPR), []string{got.ID}) {
		t.Fatalf("units of #4 = %v, %v", unitIDs(byPR), err)
	}
	bySession, err := s.UnitsOfSession(ctx, "s1")
	if err != nil || !slices.Equal(unitIDs(bySession), []string{got.ID}) {
		t.Fatalf("units of s1 = %v, %v", unitIDs(bySession), err)
	}
	if other, err := s.UnitsOfPullRequest(ctx, "acme/other", 4); err != nil || len(other) != 0 {
		t.Fatalf("units of another repository's #4 = %v, %v", unitIDs(other), err)
	}
	if _, err := s.Unit(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing unit: %v", err)
	}
}

func TestScoperKeepsUnitIDAsMembersJoin(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	scoper := sessionScoper{created: map[string][]int{"s1": {3}, "s2": {7}}}
	first := scope(t, s, scoper, "acme/widgets")
	if len(first) != 2 {
		t.Fatalf("first run = %+v", first)
	}
	// A later session on #3 joins s1's unit; s2 is gone, so its unit is too.
	scoper.created = map[string][]int{"s1": {3}, "s3": {3, 9}}
	second := scope(t, s, scoper, "acme/widgets")
	if len(second) != 1 || second[0].ID != first[0].ID || !second[0].CreatedAt.Equal(first[0].CreatedAt) {
		t.Fatalf("second run = %+v, first %+v", second, first)
	}
	got, err := s.Unit(ctx, first[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, m := range got.Members {
		refs = append(refs, string(m.Type)+":"+m.ID)
	}
	if want := []string{"pull_request:3", "pull_request:9", "session:s1", "session:s3"}; !slices.Equal(refs, want) {
		t.Fatalf("members = %v, want %v", refs, want)
	}
	if units, err := s.UnitsOfSession(ctx, "s2"); err != nil || len(units) != 0 {
		t.Fatalf("units of the gone session = %v, %v", unitIDs(units), err)
	}
	if units, err := s.Units(ctx, "acme/widgets", ""); err != nil || len(units) != 1 {
		t.Fatalf("units = %v, %v", unitIDs(units), err)
	}
}

func TestPullRequestInSeveralUnits(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	session := scope(t, s, sessionScoper{created: map[string][]int{"s1": {3}}}, "acme/widgets")
	other, err := s.ReplaceUnits(ctx, "acme/widgets", "test_issue", []Unit{{
		Kind: KindFix, Title: "ABC-1", Members: []Member{
			{Ref: PullRequestRef(3), Method: "reference", Confidence: 0.9, Reason: "names ABC-1"},
			{Ref: PullRequestRef(5), Method: "reference", Confidence: 0.9, Reason: "names ABC-1"},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	units, err := s.UnitsOfPullRequest(ctx, "acme/widgets", 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{session[0].ID, other[0].ID}; !slices.Equal(unitIDs(units), want) {
		t.Fatalf("units of #3 = %v, want %v", unitIDs(units), want)
	}
	// One scoper's run leaves another's units alone.
	scope(t, s, sessionScoper{}, "acme/widgets")
	if units, err := s.UnitsOfPullRequest(ctx, "acme/widgets", 3); err != nil || !slices.Equal(unitIDs(units), []string{other[0].ID}) {
		t.Fatalf("units of #3 after the session scoper emptied = %v, %v", unitIDs(units), err)
	}
}

func TestSourceAddsMembers(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	unit, err := s.ReplaceUnits(ctx, "acme/widgets", "test", []Unit{{
		Title:   "ABC-12 and ABC-13",
		Members: []Member{{Ref: PullRequestRef(3), Method: "manual", Confidence: 1, Reason: "picked"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	gathered, err := issueSource{text: map[string]string{"ABC-12": "Fix the widget"}}.Gather(ctx, unit[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(gathered.Context) != 2 || gathered.Context[0].Text != "Fix the widget" || !slices.Equal(gathered.Context[1].Missing, []string{"description"}) {
		t.Fatalf("context = %+v", gathered.Context)
	}
	unit[0].Members = append(unit[0].Members, gathered.Members...)
	if _, err := s.ReplaceUnits(ctx, "acme/widgets", "test", unit); err != nil {
		t.Fatal(err)
	}
	got, err := s.Unit(ctx, unit[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Members) != 3 || got.Members[0].Ref != (Ref{Type: MemberLinearIssue, ID: "ABC-12"}) || got.Members[0].Reason != "the title names it" {
		t.Fatalf("members = %+v", got.Members)
	}
}

func TestReplaceUnitsRefuses(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	saved, err := s.ReplaceUnits(ctx, "acme/widgets", "a", []Unit{{Members: []Member{{Ref: SessionRef("s1")}}}})
	if err != nil {
		t.Fatal(err)
	}
	pr := Member{Ref: PullRequestRef(1)}
	for name, unit := range map[string]Unit{
		"kind":                {Kind: "epic", Members: []Member{pr}},
		"no members":          {},
		"member twice":        {Members: []Member{pr, pr}},
		"pull request number": {Members: []Member{{Ref: Ref{Type: MemberPullRequest, ID: "01"}}}},
		"member type":         {Members: []Member{{Ref: Ref{Type: "branch", ID: "main"}}}},
		"confidence":          {Members: []Member{{Ref: SessionRef("s2"), Confidence: 1.5}}},
		"repository":          {Repository: "acme/other", Members: []Member{pr}},
		"another scoper's ID": {ID: saved[0].ID, Members: []Member{pr}},
		"unknown ID":          {ID: "nope", Members: []Member{pr}},
	} {
		scoper := "b"
		if name == "unknown ID" {
			scoper = "a"
		}
		var invalidErr *InvalidError
		if _, err := s.ReplaceUnits(ctx, "acme/widgets", scoper, []Unit{unit}); !errors.As(err, &invalidErr) {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	// A refused replacement writes nothing.
	if units, err := s.Units(ctx, "acme/widgets", ""); err != nil || !slices.Equal(unitIDs(units), unitIDs(saved)) {
		t.Fatalf("units after refusals = %v, %v", unitIDs(units), err)
	}
}
