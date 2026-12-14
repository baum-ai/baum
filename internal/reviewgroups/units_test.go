package reviewgroups

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/store"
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
		evidence := Evidence{Member: ref, Title: key}
		if text, ok := s.text[key]; ok {
			evidence.Text = text
		} else {
			evidence.Missing = []string{"description"}
		}
		out.Evidence = append(out.Evidence, evidence)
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

// chosenByID, chosenOfSession and chosenIn read chosen units as Unit and
// Units with no scoper do, or by session, but of any number of pull
// requests: these tests follow scopers, sources, edits and the chooser,
// whose units of one pull request the lookups leave out (Unit.isUnit).
func chosenByID(ctx context.Context, s *Store, id string) (Unit, error) {
	units, err := s.queryUnitsIn(ctx, shownUnits, `id=?`, id)
	if err != nil || len(units) == 0 {
		return Unit{}, cmp.Or(err, ErrUnitNotFound)
	}
	return units[0], nil
}

func chosenOfSession(ctx context.Context, s *Store, id string) ([]Unit, error) {
	return s.queryUnitsIn(ctx, shownUnits, scoperUnits+` AND id IN (SELECT unit_id FROM unit_members WHERE type=? AND ref=?)`, string(MemberSession), id)
}

func chosenIn(ctx context.Context, s *Store, repository string) ([]Unit, error) {
	return s.queryUnitsIn(ctx, shownUnits, `repository=? AND `+scoperUnits, repository)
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
	got, err := chosenByID(ctx, s, saved[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repository != "acme/widgets" || got.Scoper != "test_session" || got.Kind != KindFeature || got.Title != "Work of s1" || !slices.Equal(got.Reasons, saved[0].Reasons) || !got.CreatedAt.Equal(saved[0].CreatedAt) {
		t.Fatalf("unit after restart = %+v, saved %+v", got, saved[0])
	}
	if !slices.Equal(got.Members, saved[0].Members) || len(got.Members) != 3 {
		t.Fatalf("members after restart = %+v, saved %+v", got.Members, saved[0].Members)
	}
	byPR, err := s.ChosenOfPullRequest(ctx, "acme/widgets", 4)
	if err != nil || !slices.Equal(unitIDs(byPR), []string{got.ID}) {
		t.Fatalf("units of #4 = %v, %v", unitIDs(byPR), err)
	}
	bySession, err := chosenOfSession(ctx, s, "s1")
	if err != nil || !slices.Equal(unitIDs(bySession), []string{got.ID}) {
		t.Fatalf("units of s1 = %v, %v", unitIDs(bySession), err)
	}
	if other, err := s.ChosenOfPullRequest(ctx, "acme/other", 4); err != nil || len(other) != 0 {
		t.Fatalf("units of another repository's #4 = %v, %v", unitIDs(other), err)
	}
	if _, err := chosenByID(ctx, s, "missing"); !errors.Is(err, ErrUnitNotFound) {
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
	got, err := chosenByID(ctx, s, first[0].ID)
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
	if units, err := chosenOfSession(ctx, s, "s2"); err != nil || len(units) != 0 {
		t.Fatalf("units of the gone session = %v, %v", unitIDs(units), err)
	}
	if units, err := chosenIn(ctx, s, "acme/widgets"); err != nil || len(units) != 1 {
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
	units, err := s.ChosenOfPullRequest(ctx, "acme/widgets", 3)
	if err != nil {
		t.Fatal(err)
	}
	got, want := unitIDs(units), []string{session[0].ID, other[0].ID}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("units of #3 = %v, want %v", got, want)
	}
	// One scoper's run leaves another's units alone.
	scope(t, s, sessionScoper{}, "acme/widgets")
	if units, err := s.ChosenOfPullRequest(ctx, "acme/widgets", 3); err != nil || !slices.Equal(unitIDs(units), []string{other[0].ID}) {
		t.Fatalf("units of #3 after the session scoper emptied = %v, %v", unitIDs(units), err)
	}
}

func TestSourceMembersSurviveScoperRuns(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	scoper := sessionScoper{created: map[string][]int{"s1": {3}}}
	unit := scope(t, s, scoper, "acme/widgets")[0]
	unit.Title = "ABC-12 and ABC-13"
	source := issueSource{text: map[string]string{"ABC-12": "Fix the widget"}}
	gathered, err := source.Gather(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	if len(gathered.Evidence) != 2 || gathered.Evidence[0].Text != "Fix the widget" || !slices.Equal(gathered.Evidence[1].Missing, []string{"description"}) {
		t.Fatalf("evidence = %+v", gathered.Evidence)
	}
	if err := s.AddMembers(ctx, unit.ID, source.Name(), gathered.Members); err != nil {
		t.Fatal(err)
	}
	// A source's claim on a member the scoper added leaves the scoper's.
	if err := s.AddMembers(ctx, unit.ID, source.Name(), []Member{{Ref: SessionRef("s1"), Reason: "source"}}); err != nil {
		t.Fatal(err)
	}
	// The scoper runs again with a new session; the source's members stay.
	scoper.created["s2"] = []int{3}
	scope(t, s, scoper, "acme/widgets")
	got, err := chosenByID(ctx, s, unit.ID)
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, m := range got.Members {
		refs = append(refs, m.ID+"/"+m.AddedBy+"/"+m.Reason)
	}
	want := []string{"ABC-12/test_linear/the title names it", "ABC-13/test_linear/the title names it", "3/test_session/s1 created it", "s1/test_session/the session did the work", "s2/test_session/the session did the work"}
	if !slices.Equal(refs, want) {
		t.Fatalf("members = %v, want %v", refs, want)
	}
	if err := s.AddMembers(ctx, "missing", source.Name(), gathered.Members); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("members of a missing unit: %v", err)
	}
}

func TestScoperMergesUnits(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	scoper := sessionScoper{created: map[string][]int{"s1": {3}, "s2": {7}}}
	first := scope(t, s, scoper, "acme/widgets")
	scope(t, s, scoper, "acme/other")
	// s3 bridges both units: the scoper keeps s1's unit and drops s2's.
	scoper.created["s3"] = []int{3, 7}
	scoper.created["s2"] = []int{3, 7}
	merged := scope(t, s, scoper, "acme/widgets")
	if len(merged) != 1 || merged[0].ID != first[0].ID {
		t.Fatalf("merged = %v, first %v", unitIDs(merged), unitIDs(first))
	}
	if _, err := chosenByID(ctx, s, first[1].ID); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("the merged-away unit: %v", err)
	}
	// acme/other's unit of s2 is listed too; the merged-away one is not.
	if units, err := chosenOfSession(ctx, s, "s2"); err != nil || len(units) != 2 || !slices.Contains(unitIDs(units), first[0].ID) || slices.Contains(unitIDs(units), first[1].ID) {
		t.Fatalf("units of s2 = %v, %v", unitIDs(units), err)
	}
	if err := s.AddMembers(ctx, first[1].ID, "test_linear", []Member{{Ref: SessionRef("s9")}}); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("members of a removed unit: %v", err)
	}
	// Another repository's units of the same scoper are untouched.
	if units, err := s.Units(ctx, "acme/other", "test_session"); err != nil || len(units) != 2 {
		t.Fatalf("other repository's units = %v, %v", unitIDs(units), err)
	}
	if units, err := s.ChosenOfPullRequest(ctx, "acme/widgets", 7); err != nil || !slices.Equal(unitIDs(units), []string{first[0].ID}) {
		t.Fatalf("units of #7 = %v, %v", unitIDs(units), err)
	}
}

func TestRemovedUnitComesBack(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	unit := Unit{Kind: KindFix, Members: []Member{{Ref: PullRequestRef(3)}}}
	saved, err := s.ReplaceUnits(ctx, "acme/widgets", "a", []Unit{unit})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddMembers(ctx, saved[0].ID, "test_linear", []Member{{Ref: Ref{Type: MemberLinearIssue, ID: "ABC-7"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceUnits(ctx, "acme/widgets", "a", nil); err != nil {
		t.Fatal(err)
	}
	if units, err := s.ChosenOfPullRequest(ctx, "acme/widgets", 3); err != nil || len(units) != 0 {
		t.Fatalf("units of #3 after removal = %v, %v", unitIDs(units), err)
	}
	if units, err := chosenIn(ctx, s, "acme/widgets"); err != nil || len(units) != 0 {
		t.Fatalf("units after removal = %v, %v", unitIDs(units), err)
	}
	// The removed row is kept, and the scoper can bring the unit back by ID.
	unit.ID = saved[0].ID
	back, err := s.ReplaceUnits(ctx, "acme/widgets", "a", []Unit{unit})
	if err != nil || len(back) != 1 || back[0].ID != saved[0].ID || !back[0].CreatedAt.Equal(saved[0].CreatedAt) {
		t.Fatalf("revived = %+v, %v", back, err)
	}
	if len(back[0].Members) != 2 || back[0].Members[0].ID != "ABC-7" || back[0].Members[0].AddedBy != "test_linear" {
		t.Fatalf("revived members = %+v, want the source's issue back", back[0].Members)
	}
	if units, err := s.ChosenOfPullRequest(ctx, "acme/widgets", 3); err != nil || !slices.Equal(unitIDs(units), []string{saved[0].ID}) {
		t.Fatalf("units of #3 after revival = %v, %v", unitIDs(units), err)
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
	for _, c := range []struct {
		name, scoper string
		unit         Unit
		invalid      bool
	}{
		{"kind", "b", Unit{Kind: "epic", Members: []Member{pr}}, true},
		{"no members", "b", Unit{}, true},
		{"only a source's members", "b", Unit{Members: []Member{{Ref: SessionRef("s1"), AddedBy: "linear"}}}, true},
		{"member twice", "b", Unit{Members: []Member{pr, pr}}, true},
		{"pull request number", "b", Unit{Members: []Member{{Ref: Ref{Type: MemberPullRequest, ID: "01"}}}}, true},
		{"member type", "b", Unit{Members: []Member{{Ref: Ref{Type: "branch", ID: "main"}}}}, true},
		{"confidence", "b", Unit{Members: []Member{{Ref: SessionRef("s2"), Confidence: 1.5}}}, true},
		{"NaN confidence", "b", Unit{Members: []Member{{Ref: SessionRef("s2"), Confidence: math.NaN()}}}, true},
		{"repository", "b", Unit{Repository: "acme/other", Members: []Member{pr}}, true},
		{"another scoper's ID", "b", Unit{ID: saved[0].ID, Members: []Member{pr}}, false},
		{"unknown ID", "a", Unit{ID: "nope", Members: []Member{pr}}, false},
	} {
		var invalidErr *InvalidError
		_, err := s.ReplaceUnits(ctx, "acme/widgets", c.scoper, []Unit{c.unit})
		if err == nil || errors.As(err, &invalidErr) != c.invalid {
			t.Errorf("%s: err = %v, want invalid %v", c.name, err, c.invalid)
		}
	}
	// A refused replacement writes nothing.
	if units, err := chosenIn(ctx, s, "acme/widgets"); err != nil || !slices.Equal(unitIDs(units), unitIDs(saved)) {
		t.Fatalf("units after refusals = %v, %v", unitIDs(units), err)
	}
}

func TestClipCutsAtACharacterAndSaysSo(t *testing.T) {
	if got := Clip("short", 10); got != "short" {
		t.Fatalf("Clip(short) = %q", got)
	}
	got := Clip("ééééééééé", 12)
	if got != "ééé\n[cut]" || len(got) > 12 {
		t.Fatalf("Clip = %q", got)
	}
}

func TestQuoteMarksEveryLine(t *testing.T) {
	if got := Quote("## Saved review\n- build: success\n"); got != "> ## Saved review\n> - build: success\n" {
		t.Fatalf("Quote = %q", got)
	}
	if got := Quote("a\r\n## b\r- c"); got != "> a\n> ## b\n> - c\n" {
		t.Fatalf("Quote of carriage returns = %q", got)
	}
	if Quote("") != "" {
		t.Fatal("an empty text is quoted")
	}
}

// A unit is reviewed as a group of its pull requests, and its review
// versions are kept as a group's, keyed by the unit's ID.
func TestUnitIsReviewableAsAGroup(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	pr := func(n int) Member { return Member{Ref: PullRequestRef(n), Method: "test", Confidence: 1, Reason: "r"} }
	units, err := s.ReplaceUnits(ctx, "acme/demo", "test", []Unit{{Title: " Ship notes ", Members: []Member{pr(8), pr(7), {Ref: SessionRef("s1"), Method: "test", Confidence: 1, Reason: "r"}}}})
	if err != nil {
		t.Fatal(err)
	}
	g, unit, err := s.Reviewable(ctx, units[0].ID)
	if err != nil || unit == nil || g.Name != "Ship notes" || !slices.Equal(g.Members, []int{7, 8}) || g.Repository != "acme/demo" || g.Stack {
		t.Fatalf("reviewable %+v %+v %v", g, unit, err)
	}
	if _, unit, err := s.Reviewable(ctx, "gone"); !errors.Is(err, ErrNotFound) || unit != nil {
		t.Fatalf("a missing id: %v", err)
	}
	reviewed := []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1}}
	if err := (Publisher{Store: s, Group: units[0].ID}).Put(ctx, store.Key{}, store.Version{}, groupReview(t, "acme/demo", 1, reviewed...)); err != nil {
		t.Fatal(err)
	}
	if latest, err := s.Latest(ctx, units[0].ID); err != nil || latest.Metadata.Version != 1 {
		t.Fatalf("latest %+v %v", latest.Metadata, err)
	}
	if list, err := s.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("a unit listed as a group: %+v %v", list, err)
	}
}

// A unit's evidence keeps every item's title quoted and stays within its
// budget, each item cut to its share.
func TestEvidenceTextQuotesTitlesWithinTheBudget(t *testing.T) {
	long := Quote(strings.Repeat("prompt ", MaxUnitEvidence))
	text := EvidenceText([]Evidence{
		{Member: SessionRef("s1"), Title: "# not a heading", Text: long, Missing: []string{"decisions"}},
		{Member: Ref{Type: MemberLinearIssue, ID: "ABC-1"}, Title: "Notes", Text: Quote("Keep notes.")},
	})
	if len(text) > MaxUnitEvidence || !strings.Contains(text, "### session s1\n\n> # not a heading\n") || !strings.Contains(text, "Not read: decisions.") || !strings.Contains(text, "[cut]") {
		t.Fatalf("evidence %q", text[:200])
	}
	if !strings.Contains(text, "### linear_issue ABC-1\n\n> Notes\n\n> Keep notes.\n") {
		t.Fatal("the second item lost its share")
	}
	if EvidenceText(nil) != "" {
		t.Fatal("no evidence is no text")
	}
}

// A tile review's sections read in brief from their gist, and are offered
// for reuse by reference: the gist as the summary, anchored on the section's
// hunks, and the risks, anchored on the hunks they cite. A section whose
// details failed is not offered, though its gist was written.
func TestMemberSectionsOfATileReview(t *testing.T) {
	tile := []byte(`{"schema":"baum.review/2","review":{"head":"abc"},"summary":{"title":"Notes","text":"Keeps notes."},"sections":[
		{"id":"sec_notes","title":"Notes","kind":"logical","hunks":["h_0123456789ab"],"gist":"Adds notes.","level":2,"body":[],
		 "risks":[{"id":"rsk_a","tier":"low","category":"correctness","text":"Breaks.","cites":[{"type":"hunk","id":"h_0123456789ab","lines":[1,1]},{"type":"tile","id":"tl_a"}],"state":"active","introduced_version":1}]},
		{"id":"sec_rest","title":"Rest","kind":"logical","hunks":["h_ba9876543210"],"gist":"Adds the rest.","details":"failed"}],
		"index":{"hunks":[{"id":"h_0123456789ab","path":"notes.go","new_range":[1,1]}]}}`)
	members := []MemberReview{{Number: 7, Head: "abc", Version: 2, Document: tile}}
	file, err := MembersFile(members)
	if err != nil || !strings.Contains(string(file), `"summary": "Adds notes."`) || !strings.Contains(string(file), `"id": "sec_pr7_notes"`) {
		t.Fatalf("members.json %s %v", file, err)
	}
	reuse, err := MemberSections(members)
	if err != nil || len(reuse) != 1 || len(reuse[0].Sections) != 2 || reuse[0].HunkRanges["h_0123456789ab"] != [2]int{1, 1} {
		t.Fatalf("reuse %+v %v", reuse, err)
	}
	notes := reuse[0].Sections[0]
	var section struct {
		Summary struct {
			Text    string
			Anchors []map[string]any
		}
		Risks []struct {
			ID, Source string
			Anchors    []map[string]any
		}
	}
	if err := json.Unmarshal(notes.Content, &section); err != nil {
		t.Fatal(err)
	}
	if notes.ID != "sec_pr7_notes" || notes.Member != 7 || section.Summary.Text != "Adds notes. Details are in #7's review." || len(section.Summary.Anchors) != 1 ||
		len(section.Risks) != 1 || section.Risks[0].Source != "model" || len(section.Risks[0].Anchors) != 1 {
		t.Fatalf("section %s", notes.Content)
	}
	if !strings.Contains(string(reuse[0].Sections[1].Content), `"details":"pending"`) {
		t.Fatalf("a section without its gist offered: %s", reuse[0].Sections[1].Content)
	}
}

// A member's section is reused by reference: its summary, pointing to the
// member's review, its attention and its risks, without its evidence and
// blocks or references to that evidence.
func TestMemberSectionsByReference(t *testing.T) {
	doc := []byte(`{"schema":"baum.review/1","review":{"head":"abc"},"summary":{"title":"Notes","text":"Keeps notes."},"sections":[{"id":"sec_notes","title":"Notes","kind":"logical","hunks":["h_0123456789ab"],
		"summary":{"text":"Adds notes.","anchors":[]},"attention":{"refs":["rsk_a","ev_a","dec_a"],"text":"Look."},"risks":[{"id":"rsk_a","text":"Breaks.","state":"active"}],
		"evidence":[{"id":"ev_a","kind":"test","claim":"Tested."}],"blocks":[{"kind":"behavior","steps":[]},{"kind":"decisions","items":[{"id":"dec_a"}]}]}],
		"index":{"hunks":[{"id":"h_0123456789ab","path":"notes.go","start_line":1,"line_count":1}]}}`)
	reuse, err := MemberSections([]MemberReview{{Number: 7, Head: "abc", Version: 1, Document: doc}})
	if err != nil || len(reuse) != 1 || len(reuse[0].Sections) != 1 {
		t.Fatalf("reuse %+v %v", reuse, err)
	}
	var section struct {
		Summary   struct{ Text string }
		Attention struct{ Refs []string }
		Risks     []any
		Evidence  []any
		Blocks    []any
	}
	if err := json.Unmarshal(reuse[0].Sections[0].Content, &section); err != nil {
		t.Fatal(err)
	}
	if section.Summary.Text != "Adds notes. Details are in #7's review." || !slices.Equal(section.Attention.Refs, []string{"rsk_a"}) || len(section.Risks) != 1 || len(section.Evidence) != 0 || len(section.Blocks) != 0 {
		t.Fatalf("section %+v", section)
	}
}

// A reused section whose attention pointed only at what stays in the
// member's review has no attention.
func TestMemberSectionByReferenceWithDecisionOnlyAttention(t *testing.T) {
	content := json.RawMessage(`{"summary":{"text":"Adds notes."},"attention":{"refs":["dec_a"],"text":"Look."},"risks":[],"evidence":[],"blocks":[{"kind":"decisions","items":[{"id":"dec_a"}]}]}`)
	var section map[string]any
	if err := json.Unmarshal(byReference(content, 7), &section); err != nil {
		t.Fatal(err)
	}
	if section["attention"] != nil {
		t.Fatalf("attention %v", section["attention"])
	}
}

// Only work of two or more pull requests, open or merged, is a unit: the
// lookups leave out a chosen unit of one, with commits beside it or not,
// and one whose second pull request closed unmerged. It is still chosen,
// and its pull request's review reads it (ChosenOfPullRequest).
func TestOnlyWorkOfTwoPullRequestsIsAUnit(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	pulls := func(numbers ...int) []Member {
		out := []Member{}
		for _, n := range numbers {
			out = append(out, Member{Ref: PullRequestRef(n)})
		}
		return out
	}
	saved, err := s.ReplaceUnits(ctx, "acme/widgets", "issue", []Unit{
		{Title: "One", Members: append(pulls(1), Member{Ref: SessionRef("s1")})},
		{Title: "One beside commits", Members: append(pulls(2), Member{Ref: Ref{Type: MemberCommit, ID: "c1"}})},
		{Title: "One left open", Members: pulls(3, 4)},
		{Title: "One open, one merged", Members: pulls(5, 6)},
		{Title: "Two open", Members: append(pulls(7, 8), Member{Ref: SessionRef("s2")})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2, 3, 5, 7, 8)); err != nil {
		t.Fatal(err)
	}
	one, commits, closed, merged, open := saved[0], saved[1], saved[2], saved[3], saved[4]
	s.Facts = func(_ context.Context, _ string, numbers []int, _, _ []string) (MemberFacts, error) {
		states := map[int]string{4: StateClosed, 6: StateMerged}
		out := MemberFacts{Pulls: map[int]PullFacts{}}
		for _, n := range numbers {
			out.Pulls[n] = PullFacts{State: cmp.Or(states[n], "open")}
		}
		return out, nil
	}
	want := []string{merged.ID, open.ID}
	listed, _ := s.Units(ctx, "acme/widgets", "")
	all, _ := s.AllUnits(ctx)
	slices.Sort(want)
	for name, got := range map[string][]Unit{"Units": listed, "AllUnits": all} {
		if ids := unitIDs(got); !slices.Equal(slices.Sorted(slices.Values(ids)), want) {
			t.Fatalf("%s = %v, want %v", name, ids, want)
		}
	}
	for _, u := range []Unit{one, commits, closed} {
		if _, err := s.Unit(ctx, u.ID); !errors.Is(err, ErrUnitNotFound) {
			t.Errorf("%s: %v", u.Title, err)
		}
		if _, _, err := s.Reviewable(ctx, u.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s reviewable: %v", u.Title, err)
		}
	}
	if _, unit, err := s.Reviewable(ctx, merged.ID); err != nil || unit == nil {
		t.Fatalf("a unit of an open and a merged pull request: %v", err)
	}
	if got, _ := s.UnitsOfPullRequest(ctx, "acme/widgets", 1); len(got) != 0 {
		t.Fatalf("units of #1 %v", unitIDs(got))
	}
	// The pull request's own review still reads the unit it was chosen in.
	if got, _ := s.ChosenOfPullRequest(ctx, "acme/widgets", 1); !slices.Equal(unitIDs(got), []string{one.ID}) {
		t.Fatalf("chosen units of #1 %v", unitIDs(got))
	}
	// Saved reviews that cannot be read leave the states standing: a closed
	// pull request still does not count, and a merged one is not known to
	// have a saved review.
	s.Reviewed = func(context.Context, string) (map[int]bool, error) {
		return nil, errors.New("no versions")
	}
	if listed, err := s.Units(ctx, "acme/widgets", ""); err != nil || !slices.Equal(unitIDs(listed), []string{open.ID}) {
		t.Fatalf("without saved reviews: %v %v, want %v", unitIDs(listed), err, open.ID)
	}
	s.Reviewed = nil
	// States that cannot be read count every pull request.
	s.Facts = func(context.Context, string, []int, []string, []string) (MemberFacts, error) {
		return MemberFacts{}, errors.New("no decision log")
	}
	if _, err := s.Unit(ctx, closed.ID); err != nil {
		t.Fatalf("without states: %v", err)
	}
}

// A Linear issue's unit of one pull request still wins it over its
// project's unit, which holds the rest of the work, though neither the
// issue's work nor the pull request shows a unit.
func TestAnIssueOfOnePullRequestStillKeepsItFromItsProject(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	issue, err := s.ReplaceUnits(ctx, "acme/widgets", "issue", []Unit{{Title: "Issue", Members: []Member{{Ref: PullRequestRef(1)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceUnits(ctx, "acme/widgets", "project", []Unit{{Title: "Project", Members: []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}, {Ref: PullRequestRef(3)}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/widgets", openPulls(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ChosenOfPullRequest(ctx, "acme/widgets", 1); !slices.Equal(unitIDs(got), []string{issue[0].ID}) {
		t.Fatalf("chosen units of #1 %v", unitIDs(got))
	}
	if got, _ := s.UnitsOfPullRequest(ctx, "acme/widgets", 1); len(got) != 0 {
		t.Fatalf("units of #1 %v", unitIDs(got))
	}
}
