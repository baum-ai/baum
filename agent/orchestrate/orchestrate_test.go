package orchestrate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/reviewv2"
	"github.com/baum-ai/baum/tiles/library"
)

const (
	hunkA = "h_aaaaaaaaaaaa"
	hunkB = "h_bbbbbbbbbbbb"
	hunkC = "h_cccccccccccc"
	hunkD = "h_dddddddddddd"
)

func testBundle() *bundle.Bundle {
	return &bundle.Bundle{
		Repository:  "acme/jobs",
		PullRequest: bundle.PullRequest{Number: 7, Title: "Retry failed jobs", Body: "Adds retries."},
		Diff: []bundle.Hunk{
			{ID: hunkA, Path: "queue/retry.go", Role: "code", Change: "modified", StartLine: 10, LineCount: 20},
			{ID: hunkB, Path: "queue/deadletter.go", Role: "code", Change: "added", StartLine: 1, LineCount: 40},
			{ID: hunkC, Path: "api/requeue.go", Role: "code", Change: "modified", StartLine: 5, LineCount: 10,
				Patch: "@@ -5,9 +5,10 @@\n a\n b\n c\n d\n e\n+f\n g\n h\n i\n j\n"},
			{ID: hunkD, Path: "go.sum", Role: "generated", Change: "modified", StartLine: 1, LineCount: 3},
		},
	}
}

// fake is a backend whose replies are chosen by the call's label (its
// Stage), recording the order calls started and ended in and how many ran at
// once. starts and ends hold positions in one sequence, not times: Windows'
// clock can give a call's end and the next call's start the same time.
type fake struct {
	mu         sync.Mutex
	replies    map[string]func(pass int) string
	delay      time.Duration
	concurrent bool
	sessions   bool
	inFlight   atomic.Int32
	maxFlight  atomic.Int32
	events     int
	starts     map[string]int
	ends       map[string]int
	requests   map[string]agent.Request
	// holdUntil keeps a stage's reply until another stage has started (or
	// a second has passed), so a test can check two calls overlap without
	// depending on how soon the scheduler runs the second.
	holdUntil map[string]string
	started   map[string]chan struct{}
}

func newFake() *fake {
	return &fake{replies: map[string]func(int) string{}, concurrent: true, sessions: true,
		starts: map[string]int{}, ends: map[string]int{}, requests: map[string]agent.Request{},
		holdUntil: map[string]string{}, started: map[string]chan struct{}{}}
}

// startedChan is closed once stage has started; f.mu must be held.
func (f *fake) startedChan(stage string) chan struct{} {
	c, ok := f.started[stage]
	if !ok {
		c = make(chan struct{})
		f.started[stage] = c
	}
	return c
}

func (f *fake) Name() string          { return agent.BackendClaude }
func (f *fake) ConcurrentCalls() bool { return f.concurrent }
func (f *fake) KeepsSessions() bool   { return f.sessions }

func (f *fake) Run(ctx context.Context, r agent.Request) (agent.Result, error) {
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		m := f.maxFlight.Load()
		if n <= m || f.maxFlight.CompareAndSwap(m, n) {
			break
		}
	}
	f.mu.Lock()
	f.events++
	if _, ok := f.starts[r.Stage]; !ok {
		f.starts[r.Stage] = f.events
		close(f.startedChan(r.Stage))
	}
	f.requests[r.Stage] = r
	reply := f.replies[r.Stage]
	var hold chan struct{}
	if other, ok := f.holdUntil[r.Stage]; ok {
		hold = f.startedChan(other)
	}
	f.mu.Unlock()
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return agent.Result{}, ctx.Err()
	}
	if hold != nil {
		select {
		case <-hold:
		case <-time.After(time.Second):
		case <-ctx.Done():
			return agent.Result{}, ctx.Err()
		}
	}
	defer func() {
		f.mu.Lock()
		f.events++
		f.ends[r.Stage] = f.events
		f.mu.Unlock()
	}()
	if reply == nil {
		return agent.Result{Calls: 1}, errors.New("no reply for " + r.Stage)
	}
	return agent.Result{Document: []byte(reply(r.Pass)), Calls: 1, Tokens: 100, SessionID: "11111111-2222-3333-4444-555555555555"}, nil
}

func (f *fake) reply(stage, text string) { f.replies[stage] = func(int) string { return text } }

type prompts struct{}

func (prompts) ReviewV2Instructions(context.Context, string) (agent.ReviewV2Prompt, error) {
	return agent.ReviewV2Prompt{Version: "test", Shared: "SHARED", Map: "MAP", Section: "SECTION", Context: "CONTEXT", Tile: "TILE",
		Natives: map[string]string{"flow": "FLOW", "table": "TABLE", "columns": "COLUMNS", "sequence": "SEQUENCE"}, Overview: "OVERVIEW"}, nil
}

func TestTileSharesOnlyNeighbouringQuestions(t *testing.T) {
	o := &orchestration{tiles: []reviewv2.Tile{
		{ID: "tl_trip", Owner: reviewv2.OwnerOverview, Shows: "What gets delivered?"},
		{ID: "tl_wait", Owner: "sec_retries", Shows: "How long is the wait?"},
		{ID: "tl_retry", Owner: "sec_retries", Shows: "Which errors stop retries?", Title: "An earlier title"},
		{ID: "tl_store", Owner: "sec_storage", Shows: "Where does it go?"},
	}}
	b := o.nativeBrief(o.tiles[1], "sec_retries")
	if b["overview_shows"] != o.tiles[0].Shows || b["shows"] != o.tiles[1].Shows {
		t.Fatalf("wrong brief: %v", b)
	}
	if peers, ok := b["alongside"].([]string); !ok || !slices.Equal(peers, []string{o.tiles[2].Shows}) {
		t.Fatalf("expected only the second question in the section: %v", b)
	}
	if _, ok := o.nativeBrief(o.tiles[3], "sec_storage")["alongside"]; ok {
		t.Fatal("unrelated section received a neighbouring question")
	}
}

const mapReplyJSON = `{"change_kind":"feature","sections":[
 {"id":"sec_retry","title":"Retry failed jobs","kind":"logical","hunks":["` + hunkA + `","` + hunkB + `"],"gist":"Failed jobs retry with a growing wait.","scope":null,"level":3,
  "level_reasons":[{"text":"Every job goes through the retry path.","cites":[{"type":"hunk","id":"` + hunkA + `","lines":null}]}]},
 {"id":"sec_api","title":"Who may requeue","kind":"logical","hunks":["` + hunkC + `"],"gist":"A new endpoint requeues dead jobs.","scope":null,"level":4,
  "level_reasons":[{"text":"The endpoint reads the role from a header.","cites":[{"type":"hunk","id":"` + hunkC + `","lines":null}]}]},
 {"id":"sec_deps","title":"Dependency sums","kind":"mechanical","hunks":["` + hunkD + `"],"gist":"Updated sums.","scope":null,"level":null,"level_reasons":[]}],
 "tiles":[
 {"id":"tl_path","type":"flow","owner":"overview","shows":"The path of a failed job.","hunks":["` + hunkA + `"]},
 {"id":"tl_backoff","type":"table","owner":"sec_retry","shows":"How long a job waits.","hunks":["` + hunkA + `"]},
 {"id":"tl_check","type":"code","owner":"sec_api","shows":"The role check.","hunks":["` + hunkC + `"]}]}`

// sectionReplyJSON is a section's reply: prose, points (one with detail), a
// note and a tile block for the first tile of tiles, then a tile block that
// names no tile of the section, which the host drops.
func sectionReplyJSON(tiles string) string {
	placed := "tl_unplanned"
	if m := regexp.MustCompile(`"id":"(tl_[a-z_]+)"`).FindStringSubmatch(tiles); m != nil {
		placed = m[1]
	}
	return `{"keep":false,"body":[
  {"type":"prose","title":null,"kind":null,"text":"Failed jobs now retry with a growing wait. After the last attempt they move to a table of dead jobs.","items":null,"tile":null},
  {"type":"points","title":"What changes","kind":null,"text":null,"items":[
   {"text":"A failed handler schedules a **retry**.","more":null,"tone":"new","cites":[{"type":"hunk","id":"` + hunkA + `","lines":null}]},
   {"text":"Each attempt waits **twice** as long as the last.","more":"The wait is capped, so it stops growing.","tone":null,"cites":[{"type":"hunk","id":"` + hunkB + `","lines":null}]}],"tile":null},
  {"type":"tile","title":null,"kind":null,"text":null,"items":null,"tile":"` + placed + `"},
  {"type":"note","title":null,"kind":"unchanged","text":"Jobs already waiting keep their old schedule.","items":null,"tile":null},
  {"type":"tile","title":null,"kind":null,"text":null,"items":null,"tile":"tl_nowhere"}],
 "risks":[{"id":"rsk_unbounded","tier":"medium","category":"correctness","text":"If the cap is zero the wait never grows, so jobs retry at once.","cites":[{"type":"hunk","id":"` + hunkA + `","lines":[12,14]}]}],
 "tiles":` + tiles + `,"propose":null}`
}

const flowReply = `{"type":"flow","title":"What happens to a failed job","caption":null,"source":["` + hunkA + `"],
 "lanes":[{"label":null,"from":null,"steps":[{"title":"Worker runs the job","note":null,"more":null,"tone":null,"join":null},{"title":"Wait and retry","note":null,"more":"The wait doubles each time, up to a cap.","tone":"new","join":"arrow"}]}]}`

const tableReply = `{"type":"table","title":"How long a job waits","caption":"The wait doubles.","source":["` + hunkA + `"],
 "columns":["Attempt","Wait"],"rows":[["1","Base"],["2",{"text":"Twice the base","was":"Base"}]]}`

const contextReplyJSON = `{"area":{"text":"The job queue runs background work.","files":["queue/retry.go"]},"reached_by":{"text":"","files":[]},"contracts":{"text":"","files":[]},"related":{"text":"","files":[]}}`

const overviewReplyJSON = `{"summary":"Failed jobs now retry and land in a dead-letter table. A new endpoint requeues them.",
 "verdict":{"decision":"look_first","text":"Check who may requeue before merging.","points":[{"text":"The endpoint trusts a header any caller sets.","section":"sec_api","when":"before","detail":null,"link":null},
  {"text":"Run the dead-letter migration once merged.","section":null,"when":"after","detail":"Run ` + "`jobs migrate`" + `; until then failed jobs are dropped.","link":{"label":"Run workflow","url":"https://github.com/acme/jobs/actions/workflows/migrate.yml"}}]},
 "risk_why":"Every job goes through the new retry path.","screenshots":["nope"],"videos":[],"diagram":"tl_path","intent":[]}`

func fullFake() *fake {
	f := newFake()
	f.reply("map", mapReplyJSON)
	f.reply("section-sec-retry", sectionReplyJSON(`[{"id":"tl_backoff","shows":"How long each attempt waits.","cites":[{"type":"hunk","id":"`+hunkA+`","lines":[12,14]}],"drop":false,"reason":null}]`))
	f.reply("section-sec-api", sectionReplyJSON(`[{"id":"tl_check","shows":"The role check","cites":[{"type":"hunk","id":"`+hunkC+`","lines":[6,9]}],"focus":[12,7],"drop":false,"reason":null}]`))
	f.reply("context", contextReplyJSON)
	f.reply("tile-tl-path", flowReply)
	f.reply("tile-tl-backoff", tableReply)
	f.reply("overview", overviewReplyJSON)
	return f
}

func testRun(t *testing.T, f *fake) Run {
	t.Helper()
	encoded, err := json.Marshal(testBundle())
	if err != nil {
		t.Fatal(err)
	}
	return Run{
		Generator: &agent.Generator{Backend: f}, Bundle: testBundle(), Directory: t.TempDir(), Prompts: prompts{},
		Budgets:       agent.Budgets{MaxProviderAttempts: 1, MaxRepairAttempts: 1},
		Registry:      NewRegistry(nil),
		CompleteInput: reviewv2.CompleteInput{Bundle: encoded, Version: 1},
	}
}

func TestDiagramSources(t *testing.T) {
	registry := NewRegistry(nil)
	kind, _ := registry.Get("table")
	facts := newFacts(testBundle(), nil)
	const cites = `[{"type":"hunk","id":"` + hunkB + `","lines":[31,35]},"` + hunkA + `",{"type":"hunk","id":"` + hunkC + `","lines":[10,15]}]`
	drawing := strings.Replace(tableReply, `["`+hunkA+`"]`, cites, 1)
	validates(t, "table with specific sources", kind.Schema, drawing)
	brief := []reviewv2.Anchor{reviewv2.HunkAnchor(hunkA, []int{12, 14}), reviewv2.HunkAnchor(hunkB, []int{4, 10})}
	tile, why := checkNative([]byte(drawing), "table", brief, facts, false)
	if why != "" {
		t.Fatal(why)
	}
	// B has a more specific address from the diagram. A keeps the
	// section's address. C ends after the hunk, so open the whole hunk.
	want := []reviewv2.Anchor{
		reviewv2.HunkAnchor(hunkB, []int{31, 35}),
		reviewv2.HunkAnchor(hunkA, []int{12, 14}),
		reviewv2.HunkAnchor(hunkC, nil),
	}
	if !slices.EqualFunc(tile.Cites, want, func(a, b reviewv2.Anchor) bool { return string(a) == string(b) }) {
		t.Errorf("diagram cites %s, want %s", tile.Cites, want)
	}
}

func TestDiagramRanges(t *testing.T) {
	got := diagramRanges([]reviewv2.Anchor{
		reviewv2.HunkAnchor(hunkA, []int{11, 12}),
		reviewv2.HunkAnchor(hunkB, []int{7, 8}),
		reviewv2.HunkAnchor(hunkA, []int{15, 19}),
		reviewv2.HunkAnchor(hunkC, nil),
	})
	if !slices.Equal(got[hunkB], []int{7, 8}) || got[hunkA] != nil || got[hunkC] != nil || got[hunkD] != nil {
		t.Errorf("diagram ranges = %v", got)
	}
}

func TestGenerateWritesEveryLevel(t *testing.T) {
	f := fullFake()
	f.delay = 5 * time.Millisecond
	// The overview's tile needs only the map, so it runs beside the
	// sections: a section that waits for it to start must not wait long.
	f.holdUntil["section-sec-retry"] = "tile-tl-path"
	run := testRun(t, f)
	var steps []string
	run.Step = func(s string) { steps = append(steps, s) }
	var drafts atomic.Int32
	run.Draft = func(reviewv2.Document) { drafts.Add(1) }
	var calls []Call
	run.Record = func(c Call) { calls = append(calls, c) }
	out, doc, err := Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Schema != reviewv2.Name || doc.Summary.ChangeKind != "feature" || doc.Summary.Title != "Retry failed jobs" {
		t.Fatalf("header: %+v", doc.Summary)
	}
	if len(doc.Sections) != 3 {
		t.Fatalf("sections: %d", len(doc.Sections))
	}
	for _, s := range doc.Sections {
		if s.Details != "" || len(s.Body) == 0 {
			t.Errorf("section %s: details %q body %+v", s.ID, s.Details, s.Body)
		}
	}
	if s := doc.Sections[2]; s.Kind != "mechanical" || len(s.Body) != 1 || !strings.Contains(s.Body[0].Text, "lockfiles") {
		t.Errorf("mechanical body: %+v", s.Body)
	}
	// The retry section's body: prose, points with a detail (bold kept), its
	// tile where the agent put it, a note; the block naming no tile is gone.
	retry := doc.Sections[0].Body
	if len(retry) != 4 || retry[0].Type != "prose" || retry[1].Type != "points" || len(retry[1].Items) != 2 || retry[2].Type != "tile" || retry[2].Tile != "tl_backoff" || retry[3].Type != "note" {
		t.Fatalf("retry body: %+v", retry)
	}
	if p := retry[1].Items[1]; p.Text != "Each attempt waits **twice** as long as the last." || p.More == "" || len(p.Cites) != 1 {
		t.Errorf("point: %+v", p)
	}
	// A point's tone and a note's kind are kept.
	if retry[1].Items[0].Tone != "new" || retry[1].Items[1].Tone != "" || retry[3].Kind != "unchanged" {
		t.Errorf("tone and kind: %+v %+v", retry[1].Items, retry[3])
	}
	byID := map[string]reviewv2.Tile{}
	for _, tile := range doc.Tiles {
		byID[tile.ID] = tile
		if tile.State != reviewv2.TileReady {
			t.Errorf("tile %s: %s", tile.ID, tile.State)
		}
	}
	var code reviewv2.CodeData
	if err := json.Unmarshal(byID["tl_check"].Data, &code); err != nil || code.Hunk != hunkC || !slices.Equal(code.Lines, []int{6, 9}) || !slices.Equal(code.Focus, []int{7}) || byID["tl_check"].Title != "The role check" {
		t.Errorf("code tile: %s %q", byID["tl_check"].Data, byID["tl_check"].Title)
	}
	if req := f.requests["tile-tl-backoff"].Prompt; !strings.Contains(req, `"overview_shows":"The path of a failed job."`) || !strings.Contains(req, `"owner":"sec_retry"`) {
		t.Error("the section diagram did not receive the main diagram's brief and its own placement")
	}
	if req := f.requests["tile-tl-path"].Prompt; strings.Contains(req, "overview_shows") || !strings.Contains(req, `"owner":"overview"`) {
		t.Error("the main diagram should get the map and its own placement")
	}
	if got := byID["tl_backoff"].Cites; len(got) != 1 || string(got[0]) != string(reviewv2.HunkAnchor(hunkA, []int{12, 14})) {
		t.Errorf("the diagram lost its section's line range: %s", got)
	}
	if byID["tl_backoff"].Shows != "How long each attempt waits." {
		t.Errorf("the section did not sharpen the brief: %q", byID["tl_backoff"].Shows)
	}
	if doc.Summary.Verdict == nil || len(doc.Summary.Verdict.Points) != 2 || !doc.Summary.Verdict.Points[1].After() || doc.Summary.Verdict.Points[1].Link == nil || doc.Overview.Diagram == nil || *doc.Overview.Diagram != "tl_path" {
		t.Errorf("overview: %+v %+v", doc.Summary.Verdict, doc.Overview)
	}
	if len(doc.Overview.Screenshots) != 0 {
		t.Errorf("an unknown screenshot was kept: %v", doc.Overview.Screenshots)
	}
	if doc.Context == nil || doc.Context.Area.Text == "" {
		t.Errorf("context: %+v", doc.Context)
	}
	if out.Generation.Map.Status != StatusRan || out.Generation.Overview.Status != StatusRan || out.Generation.Sections["sec_deps"].Status != StatusSkipped {
		t.Errorf("generation: %+v", out.Generation)
	}
	if want := []string{"Mapping the pull request", "Writing 2 sections", "Writing the overview"}; !slices.Equal(steps[:2], want[:2]) || steps[len(steps)-1] != want[2] || !slices.Contains(steps, "Writing the context") {
		t.Errorf("steps: %v", steps)
	}
	if out.Levels[LevelMap].Calls != 1 || out.Levels[LevelSections].Calls != 2 || out.Levels[LevelTiles].Calls != 2 || out.Levels[LevelOverview].Calls != 1 || out.Calls != 7 {
		t.Errorf("calls by level: map %d sections %d tiles %d overview %d, total %d", out.Levels[LevelMap].Calls, out.Levels[LevelSections].Calls,
			out.Levels[LevelTiles].Calls, out.Levels[LevelOverview].Calls, out.Calls)
	}
	if drafts.Load() == 0 {
		t.Error("no draft was published")
	}
	if len(calls) != 7 {
		for _, c := range calls {
			if c.Findings != "" {
				t.Logf("%s %s pass %d: %s", c.Level, c.ID, c.Pass, c.Findings)
			}
		}
		t.Errorf("%d calls recorded", len(calls))
	}
	// The order: each tile after its owner, the overview after every tile,
	// and the overview resumes the map's session.
	if f.starts["tile-tl-backoff"] < f.ends["section-sec-retry"] {
		t.Error("the section's tile started before its section was written")
	}
	if f.starts["tile-tl-path"] == 0 || f.starts["tile-tl-path"] > f.ends["section-sec-retry"] {
		t.Error("the overview's tile waited for a section")
	}
	for _, stage := range []string{"tile-tl-path", "tile-tl-backoff", "section-sec-retry", "section-sec-api", "context"} {
		if f.ends[stage] == 0 || f.starts["overview"] < f.ends[stage] {
			t.Errorf("the overview started before %s ended", stage)
		}
	}
	if !f.requests["map"].PersistSession || f.requests["overview"].ResumeSession == "" {
		t.Error("the overview did not resume the map's session")
	}
	// The context is written once the sections are, from their text.
	for _, stage := range []string{"section-sec-retry", "section-sec-api"} {
		if f.starts["context"] < f.ends[stage] {
			t.Errorf("the context started before %s ended", stage)
		}
	}
	if in := f.requests["context"].Prompt; !strings.Contains(in, "The sections (model-written data") || !strings.Contains(in, "If the cap is zero the wait never grows") {
		t.Error("the context does not read the sections' text")
	}
	if strings.Contains(f.requests["section-sec-retry"].Prompt, "patch") && strings.Contains(f.requests["section-sec-retry"].Prompt, "@@") {
		t.Error("a section's input carries patches")
	}
}

func TestConcurrencyIsBounded(t *testing.T) {
	f := fullFake()
	// Keep the first section in flight until the other enters the backend.
	f.holdUntil["section-sec-retry"] = "section-sec-api"
	f.holdUntil["section-sec-api"] = "section-sec-retry"
	run := testRun(t, f)
	run.Concurrency = 2
	if _, _, err := Generate(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if got := f.maxFlight.Load(); got != 2 {
		t.Errorf("at most %d calls ran at once, want 2", got)
	}
	f = fullFake()
	f.concurrent = false
	f.delay = 5 * time.Millisecond
	run = testRun(t, f)
	if _, _, err := Generate(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if got := f.maxFlight.Load(); got != 1 {
		t.Errorf("a backend that runs one call at a time ran %d", got)
	}
}

func TestMapFailureFailsTheRun(t *testing.T) {
	f := fullFake()
	f.reply("map", `{"change_kind":"feature","sections":[{"id":"sec_x","title":"Only one","kind":"logical","hunks":["`+hunkA+`"],"gist":"x","scope":null,"level":2,"level_reasons":[{"text":"x","cites":[]}]}],"tiles":[]}`)
	_, _, err := Generate(context.Background(), testRun(t, f))
	if !errors.Is(err, ErrMapFailed) || !strings.Contains(err.Error(), "validation") {
		t.Fatalf("err = %v", err)
	}
	if f.requests["map"].Pass != 2 {
		t.Error("the map was not repaired once")
	}
	if _, ok := f.requests["context"]; ok {
		t.Error("a later level ran after the map failed")
	}
}

func TestSectionAndOverviewFailuresDoNotFailTheRun(t *testing.T) {
	f := fullFake()
	delete(f.replies, "section-sec-retry")
	delete(f.replies, "overview")
	delete(f.replies, "context")
	out, doc, err := Generate(context.Background(), testRun(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Sections[0].Details != "failed" || out.Generation.Sections["sec_retry"].Status != StatusFailed {
		t.Errorf("failed section: %q %+v", doc.Sections[0].Details, out.Generation.Sections["sec_retry"])
	}
	// Its tile is still drawn, from the map's brief.
	for _, tile := range doc.Tiles {
		if tile.ID == "tl_backoff" && (tile.State != reviewv2.TileReady || tile.Shows != "How long a job waits.") {
			t.Errorf("the failed section's tile: %+v", tile)
		}
	}
	if doc.Context != nil {
		t.Error("a failed context is published")
	}
	if doc.Summary.Text != "Failed jobs retry with a growing wait. A new endpoint requeues dead jobs." {
		t.Errorf("fallback lede: %q", doc.Summary.Text)
	}
	if v := doc.Summary.Verdict; v == nil || v.Decision != "look_first" || len(v.Points) != 0 {
		t.Errorf("fallback verdict: %+v", v)
	}
	if doc.Summary.RiskWhy != "The endpoint reads the role from a header." {
		t.Errorf("fallback risk why: %q", doc.Summary.RiskWhy)
	}
	if doc.Overview.Diagram == nil || *doc.Overview.Diagram != "tl_path" {
		t.Errorf("fallback diagram: %v", doc.Overview.Diagram)
	}
}

func TestOverviewWithoutSessionsIsAFreshCall(t *testing.T) {
	f := fullFake()
	f.sessions = false
	if _, _, err := Generate(context.Background(), testRun(t, f)); err != nil {
		t.Fatal(err)
	}
	if f.requests["map"].PersistSession || f.requests["overview"].ResumeSession != "" {
		t.Error("a backend without sessions was asked to keep one")
	}
	if !strings.Contains(f.requests["overview"].Prompt, "The map (model-written data") {
		t.Error("the fresh overview does not read the map")
	}
}

func TestUnchangedSectionsAreReused(t *testing.T) {
	f := fullFake()
	delete(f.replies, "section-sec-retry")
	delete(f.replies, "tile-tl-backoff")
	run := testRun(t, f)
	level := 3
	previous, _ := json.Marshal(reviewv2.Document{Schema: reviewv2.Name,
		Sections: []reviewv2.Section{{ID: "sec_retry", Kind: "logical", Hunks: []string{hunkB, hunkA}, Level: &level,
			Body:  []reviewv2.Block{{Type: reviewv2.BlockProse, Text: "Before."}, {Type: reviewv2.BlockTile, Tile: "tl_old"}, {Type: reviewv2.BlockTile, Tile: "tl_gone"}},
			Risks: []reviewv2.Risk{{ID: "rsk_old", Tier: "low", Text: "Old.", State: "active"}, {ID: "rsk_fixed", Tier: "low", Text: "Fixed.", State: "mitigated"}}}},
		Tiles: []reviewv2.Tile{{ID: "tl_old", Type: "flow", Owner: "sec_retry", State: reviewv2.TileReady, Title: "Old tile"}},
	})
	run.Previous = previous
	out, doc, err := Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if _, called := f.requests["section-sec-retry"]; called {
		t.Error("an unchanged section was written again")
	}
	s := doc.Sections[0]
	if len(s.Body) != 2 || s.Body[0].Text != "Before." || s.Body[1].Tile != "tl_old" || len(s.Risks) < 1 || s.Risks[0].ID != "rsk_old" || s.Details != "" {
		t.Errorf("reused section: %+v", s)
	}
	ids := []string{}
	for _, tile := range doc.Tiles {
		ids = append(ids, tile.ID)
	}
	if !slices.Contains(ids, "tl_old") || slices.Contains(ids, "tl_backoff") {
		t.Errorf("tiles: %v", ids)
	}
	if out.Generation.Sections["sec_retry"].Status != StatusReused || out.Generation.Tiles["tl_old"].Status != StatusReused {
		t.Errorf("generation: %+v", out.Generation)
	}
}

func TestDroppedAndProposedTiles(t *testing.T) {
	f := fullFake()
	f.reply("section-sec-retry", strings.Replace(sectionReplyJSON(`[{"id":"tl_backoff","shows":"x","cites":[],"drop":true,"reason":"It restates the steps."}]`),
		`"propose":null`, `"propose":{"id":"tl_retry_more","type":"columns","shows":"Before and after the retry.","cites":[{"type":"hunk","id":"`+hunkB+`","lines":null}]}`, 1))
	f.reply("tile-tl-retry-more", `{"type":"columns","title":"Before and after","caption":null,"source":["`+hunkB+`"],"columns":[{"label":"Before","tone":null,"items":[{"title":"Dropped","note":null}]},{"label":"After","tone":"new","items":[{"title":"Retried","note":null}]}]}`)
	out, doc, err := Generate(context.Background(), testRun(t, f))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, tile := range doc.Tiles {
		ids = append(ids, tile.ID+":"+tile.State)
	}
	if slices.Contains(ids, "tl_backoff:ready") || !slices.Contains(ids, "tl_retry_more:ready") {
		t.Errorf("tiles: %v", ids)
	}
	if r := out.Generation.Tiles["tl_backoff"]; r.Status != StatusSkipped || !strings.Contains(r.Reason, "restates") {
		t.Errorf("dropped tile record: %+v", r)
	}
	// The block naming the dropped tile is gone; the proposed tile, which the
	// body does not place, goes after the section's blocks.
	var placed []string
	for _, b := range doc.Sections[0].Body {
		if b.Type == reviewv2.BlockTile {
			placed = append(placed, b.Tile)
		}
	}
	if !slices.Equal(placed, []string{"tl_retry_more"}) {
		t.Errorf("tile blocks: %v", placed)
	}
}

// A pinned or added dedicated type the map leaves out is filled anyway, on
// the logical section with the most hunks, where its section cannot drop
// it; one the map planned is not added again, and a name that is not an
// offered dedicated type is ignored.
type testFillPrompts struct{}

func (testFillPrompts) TileAnalysisInstructions(context.Context, string) (agent.TileAnalysisPrompt, error) {
	return agent.TileAnalysisPrompt{Version: "test", Fill: "FILL", FillSubmit: "SUBMIT"}, nil
}

func TestAlwaysTypesAreFilledWhateverTheMapAnswers(t *testing.T) {
	f := fullFake()
	f.reply("section-sec-retry", sectionReplyJSON(`[{"id":"tl_backoff","shows":"x","cites":[],"drop":true,"reason":"It restates the steps."}]`))
	run := testRun(t, f)
	run.Registry, run.FillPrompts = NewRegistry(library.All()), testFillPrompts{}
	run.Always = []string{"schema_change", "schema_change", "table", "not_a_type"}
	out, doc, err := Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.requests["tile-tl-schema-change"]; !ok {
		t.Fatalf("the pinned type was not filled; calls: %v", slices.Collect(maps.Keys(f.requests)))
	}
	r, ok := out.Generation.Tiles["tl_schema_change"]
	if !ok || r.Status != StatusFailed {
		t.Errorf("the pinned type's record: %+v %v", r, ok)
	}
	added := 0
	for _, tile := range doc.Tiles {
		if tile.Type == "schema_change" {
			added++
			if tile.Owner != "sec_retry" || !slices.Equal(hunkCites(tile.Cites), []string{hunkA, hunkB}) {
				t.Errorf("the pinned tile: %+v", tile)
			}
		}
		if tile.Type == "table" {
			t.Errorf("a native type was added: %+v", tile)
		}
	}
	if added > 1 {
		t.Errorf("%d tiles of the pinned type", added)
	}

	// The map planned the type itself: no second tile.
	f = fullFake()
	f.reply("map", strings.Replace(mapReplyJSON, `"id":"tl_backoff","type":"table"`, `"id":"tl_backoff","type":"schema_change"`, 1))
	run = testRun(t, f)
	run.Registry, run.FillPrompts = NewRegistry(library.All()), testFillPrompts{}
	run.Always = []string{"schema_change"}
	if _, _, err := Generate(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.requests["tile-tl-schema-change"]; ok {
		t.Error("a type the map planned was filled twice")
	}
	if _, ok := f.requests["tile-tl-backoff"]; !ok {
		t.Error("the map's own tile of the type was not filled")
	}
}

func TestMandatoryTileID(t *testing.T) {
	taken := map[string]bool{"tl_schema_change": true}
	if got := mandatoryTileID("schema_change", taken); got != "tl_schema_change_2" {
		t.Errorf("taken: %s", got)
	}
	if got := mandatoryTileID("Team-Owners", nil); got != "tl_team_owners" || !tileID.MatchString(got) {
		t.Errorf("slug: %s", got)
	}
}

func TestLevelTimeShares(t *testing.T) {
	f := fullFake()
	f.replies["section-sec-retry"] = nil
	run := testRun(t, f)
	// A section that never answers is stopped at its level's share of the
	// time, and the overview still runs.
	f.delay = 0
	slow := &slowFake{fake: f, slow: "section-sec-retry"}
	run.Generator = &agent.Generator{Backend: slow}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	out, doc, err := Generate(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 1600*time.Millisecond {
		t.Errorf("the run took %s; the sections' share ends at 65%%", took)
	}
	if doc.Sections[0].Details != "failed" || out.Generation.Overview.Status != StatusRan {
		t.Errorf("section %q, overview %+v", doc.Sections[0].Details, out.Generation.Overview)
	}
}

// lateFake answers the sections after a delay longer than their share of the
// limit.
type lateFake struct {
	*fake
	delay time.Duration
}

func (l *lateFake) Run(ctx context.Context, r agent.Request) (agent.Result, error) {
	if strings.HasPrefix(r.Stage, "section-") {
		select {
		case <-time.After(l.delay):
		case <-ctx.Done():
			return agent.Result{}, ctx.Err()
		}
	}
	return l.fake.Run(ctx, r)
}

// The limit grows to fit the sections, as far as the context's deadline, and
// the levels after them keep their time.
func TestLimitGrowsToFitTheSections(t *testing.T) {
	for _, c := range []struct {
		name   string
		most   time.Duration
		failed string
	}{
		{"room to grow", 30 * time.Second, ""},
		{"no room", time.Second, "failed"},
	} {
		run := testRun(t, nil)
		run.Generator = &agent.Generator{Backend: &lateFake{fake: fullFake(), delay: 1200 * time.Millisecond}}
		run.Limit = time.Second
		ctx, cancel := context.WithTimeout(context.Background(), c.most)
		out, doc, err := Generate(ctx, run)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if doc.Sections[0].Details != c.failed || doc.Sections[1].Details != c.failed {
			t.Errorf("%s: sections %q %q, want %q", c.name, doc.Sections[0].Details, doc.Sections[1].Details, c.failed)
		}
		if out.Generation.Overview.Status != StatusRan {
			t.Errorf("%s: overview %+v", c.name, out.Generation.Overview)
		}
	}
}

func TestExtraTime(t *testing.T) {
	start := time.Date(2026, 12, 17, 11, 43, 0, 0, time.UTC)
	end := start.Add(6*time.Minute + 30*time.Second)
	for _, c := range []struct {
		name            string
		now             time.Duration
		sections, slots int
		want            time.Duration
	}{
		{"nothing to write", 7 * time.Minute, 0, 4, 0},
		{"fits", 2 * time.Minute, 4, 4, 0},
		{"a second round", 2 * time.Minute, 5, 4, 3*time.Minute + 30*time.Second},
		{"a slow map", 285 * time.Second, 8, 4, 6*time.Minute + 15*time.Second},
		{"one at a time", 2 * time.Minute, 3, 1, 7*time.Minute + 30*time.Second},
	} {
		if got := extraTime(start.Add(c.now), end, c.sections, c.slots); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// A retry writes only the failed sections and their tiles, over the
// version's own map.
func TestOnlyFailedKeepsTheMap(t *testing.T) {
	first := fullFake()
	delete(first.replies, "section-sec-retry")
	_, doc, err := Generate(context.Background(), testRun(t, first))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Sections[0].Details != "failed" || doc.Context == nil {
		t.Fatalf("the first version: %+v", doc.Sections[0])
	}

	f := fullFake()
	run := testRun(t, f)
	run.Previous, run.OnlyFailed = encodeDoc(t, doc), true
	_, again, err := Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if called := slices.Sorted(maps.Keys(f.requests)); !slices.Equal(called, []string{"section-sec-retry", "tile-tl-backoff"}) {
		t.Errorf("calls: %v", called)
	}
	if s := again.Sections[0]; s.Details != "" || len(s.Body) == 0 || !slices.Equal(s.Hunks, doc.Sections[0].Hunks) {
		t.Errorf("the retried section: %+v", s)
	}
	if again.Context == nil || len(again.Sections) != len(doc.Sections) || again.Sections[1].Body[0].Text != doc.Sections[1].Body[0].Text {
		t.Error("the rest of the version changed")
	}

	// A failed section over a hunk the pull request no longer has is mapped
	// again.
	gone := doc
	gone.Sections = slices.Clone(doc.Sections)
	gone.Sections[0].Hunks = []string{"h_eeeeeeeeeeee"}
	f = fullFake()
	run = testRun(t, f)
	run.Previous, run.OnlyFailed = encodeDoc(t, gone), true
	if _, _, err := Generate(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if _, mapped := f.requests["map"]; !mapped {
		t.Error("a version over other hunks kept its map")
	}
}

func TestMapTimeFloor(t *testing.T) {
	start := time.Date(2026, 11, 18, 14, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		limit   time.Duration
		level   string
		mapTime time.Duration
		want    time.Duration
	}{
		// 20% of ten minutes is two; the map gets MinMapTime.
		{"map floor", 10 * time.Minute, LevelMap, 0, MinMapTime},
		// The later levels keep their shares' ends.
		{"sections unchanged", 10 * time.Minute, LevelSections, 0, 6*time.Minute + 30*time.Second},
		{"overview unchanged", 10 * time.Minute, LevelOverview, 0, 10 * time.Minute},
		// The context, written after the sections, ends with the tiles.
		{"context with the tiles", 10 * time.Minute, LevelContext, 0, 9 * time.Minute},
		// A long limit's share is above the floor.
		{"map share", 30 * time.Minute, LevelMap, 0, 6 * time.Minute},
		// A short limit caps the map at the end of the sections' share.
		{"map capped", 5 * time.Minute, LevelMap, 0, 3*time.Minute + 15*time.Second},
		// A large pull request's map gets longer than the floor, up to the
		// end of the sections' share.
		{"large map", 30 * time.Minute, LevelMap, MapTime(24_000), 10 * time.Minute},
		{"large map capped", 10 * time.Minute, LevelMap, MapTime(24_000), 6*time.Minute + 30*time.Second},
	} {
		got := levelEnd(start, start.Add(c.limit), c.level, cmp.Or(c.mapTime, MinMapTime)).Sub(start)
		if got.Round(time.Millisecond) != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

type slowFake struct {
	*fake
	slow string
}

func (s *slowFake) Run(ctx context.Context, r agent.Request) (agent.Result, error) {
	if r.Stage == s.slow {
		<-ctx.Done()
		return agent.Result{}, ctx.Err()
	}
	return s.fake.Run(ctx, r)
}

func TestBudgetsSplitAndFlow(t *testing.T) {
	b := newBudgets(agent.Budgets{MaxCalls: 100, MaxTokens: 1000})
	if calls, tokens := b.left(0); calls != 20 || tokens != 200 {
		t.Fatalf("map share: %d %d", calls, tokens)
	}
	took := b.take(0)
	if took.MaxCalls != 20 {
		t.Fatalf("map took %d", took.MaxCalls)
	}
	b.give(0, took, agent.Outcome{Calls: 5, Tokens: 50})
	b.close(0)
	if calls, _ := b.left(1); calls != 45+15 {
		t.Fatalf("the map's leftover did not flow: %d", calls)
	}
	b.expect(1, 3)
	first := b.take(1)
	if first.MaxCalls != 20 {
		t.Fatalf("first of three took %d", first.MaxCalls)
	}
	unlimited := newBudgets(agent.Budgets{})
	if got := unlimited.take(2); got.MaxCalls != 0 || got.MaxTokens != 0 {
		t.Fatalf("an unlimited budget became %+v", got)
	}
	spent := newBudgets(agent.Budgets{MaxCalls: 1})
	if got := spent.take(2); got.MaxCalls != -1 {
		t.Fatalf("a level with nothing left allows %d calls", got.MaxCalls)
	}
}

func TestLabels(t *testing.T) {
	for in, want := range map[string]string{"sec_retry": "section-sec-retry", "sec__x_": "section-sec-x", "": "section"} {
		if got := label("section", in); got != want {
			t.Errorf("label(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSectionInputSeparatesCaveats(t *testing.T) {
	caveat := reviewv2.Block{Type: reviewv2.BlockNote, Kind: "caveat", Title: "Receipt", Text: "The carrier can ignore the request."}
	sections := []reviewv2.Section{{ID: "sec_deliveries", Body: []reviewv2.Block{
		{Type: reviewv2.BlockProse, Text: "The app requests a receipt."},
		caveat,
		{Type: reviewv2.BlockNote, Kind: "unchanged", Text: "The app still saves the tracking number."},
	}}}
	_, line, _ := strings.Cut(sectionsText(sections), "\n")
	var got struct {
		Body    []string
		Caveats []reviewv2.Block
	}
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Caveats) != 1 || got.Caveats[0].Text != caveat.Text || got.Caveats[0].Title != caveat.Title {
		t.Fatalf("caveats = %+v", got.Caveats)
	}
	if !slices.Equal(got.Body, []string{"prose: The app requests a receipt.", "note (unchanged): The app still saves the tracking number."}) {
		t.Errorf("body = %v", got.Body)
	}
}

func TestRepairAnUnfinishedRisk(t *testing.T) {
	facts := newFacts(testBundle(), nil)
	section := reviewv2.Section{ID: "sec_retry", Kind: reviewv2.KindLogical, Hunks: []string{hunkA, hunkB}}
	var reply sectionReply
	if err := json.Unmarshal([]byte(sectionReplyJSON("[]")), &reply); err != nil {
		t.Fatal(err)
	}
	check := func(text string, last bool) (sectionResult, string) {
		t.Helper()
		reply.Risks[0].Text = text
		raw, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		return checkSection(raw, section, nil, nil, nil, map[string]bool{}, facts, NewRegistry(nil), last, false)
	}
	// A small overrun would otherwise be cut at a word and accepted.
	long := "Jobs retry at once. " + strings.Repeat("When the cap is zero ", 13) + "the wait never grows."
	if _, found := check(long, false); !strings.Contains(found, "/risks/0/text: would end mid-sentence") {
		t.Errorf("first pass got %q", found)
	}
	if got, found := check(long, true); found != "" || len(got.Risks) != 1 || !strings.HasSuffix(got.Risks[0].Text, "…") || len(got.Risks[0].Cites) != 1 {
		t.Errorf("last pass got %q and risks %+v", found, got.Risks)
	}
	for _, text := range []string{"A cap of zero causes immediate retries.", "A job name can already end in …"} {
		if got, found := check(text, false); found != "" || len(got.Risks) != 1 || got.Risks[0].Text != text {
			t.Errorf("want unchanged %q, got %q and risks %+v", text, found, got.Risks)
		}
	}
}

func TestRepairAnUnfinishedPoint(t *testing.T) {
	facts := newFacts(testBundle(), nil)
	section := reviewv2.Section{ID: "sec_retry", Kind: reviewv2.KindLogical, Hunks: []string{hunkA, hunkB}}
	check := func(text string, last bool) (sectionResult, string) {
		raw := strings.Replace(sectionReplyJSON("[]"), "A failed handler schedules a **retry**.", text, 1)
		return checkSection([]byte(raw), section, nil, nil, nil, map[string]bool{}, facts, NewRegistry(nil), last, false)
	}
	// A short first sentence followed by a condition too long to fit.
	long := "Retries stop. " + strings.Repeat("At the **configured** limit ", 6) + "the worker gives up."
	if _, found := check(long, false); !strings.Contains(found, "/body/1/items/0/text: would end mid-sentence") {
		t.Errorf("first pass got %q", found)
	}
	got, found := check(long, true)
	if found != "" || len(got.Body) < 2 || len(got.Body[1].Items) == 0 {
		t.Fatalf("last pass got %q and body %+v", found, got.Body)
	}
	point := got.Body[1].Items[0]
	if !strings.Contains(point.Text, "…") || len(point.Cites) != 1 || strings.Count(point.Text, "**")%2 != 0 {
		t.Errorf("lost truncation mark, cite or inline formatting: %+v", point)
	}
	if _, found := check("The log already ends in an ellipsis…", false); found != "" {
		t.Errorf("a literal ellipsis asked for repair: %q", found)
	}
}

func TestRepairAnUnfinishedContext(t *testing.T) {
	facts := newFacts(testBundle(), nil)
	long := "The queue retries " + strings.Repeat("failed deliveries ", 17) + "when there is room."
	reply := []byte(strings.Replace(contextReplyJSON, "The job queue runs background work.", long, 1))
	if _, found := checkContext(reply, facts, false); !strings.Contains(found, "/area/text: would end mid-sentence") {
		t.Errorf("first pass got %q", found)
	}
	for _, tc := range []struct {
		reply []byte
		cut   bool
	}{{[]byte(contextReplyJSON), false}, {reply, true}} {
		got, found := checkContext(tc.reply, facts, true)
		if found != "" || got == nil || strings.HasSuffix(got.Area.Text, "…") != tc.cut || !slices.Equal(got.Area.Files, []string{"queue/retry.go"}) {
			t.Errorf("last pass got %q and context %+v", found, got)
		}
	}
}

func TestRepairAnUnfinishedVerdict(t *testing.T) {
	sections := []reviewv2.Section{{ID: "sec_api"}}
	long := "A retry after a timeout can process the same request twice because the new claim always creates a different identifier per attempt."
	reply := []byte(strings.Replace(overviewReplyJSON, "Check who may requeue before merging.", long, 1))
	facts := newFacts(testBundle(), nil)
	if _, found := checkOverview(reply, facts, sections, nil, false); !strings.Contains(found, "/verdict/text: would end mid-sentence") {
		t.Errorf("first pass got %q", found)
	}
	if got, found := checkOverview(reply, facts, sections, nil, true); found != "" || got.Verdict == nil || !strings.HasSuffix(got.Verdict.Text, "…") || len(got.Verdict.Points) != 2 {
		t.Errorf("last pass got %q and verdict %+v", found, got.Verdict)
	}
}

func TestDiffStatsAndBehaviouralLimits(t *testing.T) {
	for _, text := range []string{
		"Adds 4 new files.",
		"The patch changes 2,400 lines.",
		"13 files modified",
	} {
		c := &checker{}
		c.copyRules("/summary", text)
		if !strings.Contains(c.String(), "size of the patch") {
			t.Errorf("missed diff statistics in %q", text)
		}
	}
	for _, text := range []string{
		"Reviews stop above 10,000 changed lines.",
		"The map gets another minute per 4,000 lines.",
		"The picker accepts at most 50 files.",
		"10,000 lines",
	} {
		c := &checker{}
		c.copyRules("/summary", text)
		if len(c.findings) != 0 {
			t.Errorf("rejected a limit in %q: %s", text, c.String())
		}
	}
}

func TestCleanPreservesLiteralMarkers(t *testing.T) {
	for input, want := range map[string]string{
		"Raw ** and backticks are gone.":                "Raw ** and backticks are gone.",
		"No stray **.":                                  "No stray **.",
		"a ** b and c ** d":                             "a ** b and c ** d",
		"Use **x** and __two words__.":                  "Use x and two words.",
		"Keep `__init__` and `**/*.go` in **code**.":    "Keep `__init__` and `**/*.go` in code.",
		"\t[**Open**](https://example.org)\nnow.\u200b": "Open now.",
	} {
		if got := clean(input); got != want {
			t.Errorf("clean(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCopyRules(t *testing.T) {
	c := &checker{}
	c.text("/b", "As #123 did before.", 100, true)
	c.text("/c", "It changes 40 lines.", 100, true)
	c.text("/e", "", 100, true)
	if got := c.text("/f", strings.Repeat("x ", 100), 100, true); len(got) < 199 {
		t.Errorf("a text far over its limit was cut: %d", len(got))
	}
	if len(c.findings) != 3 {
		t.Fatalf("findings: %v", c.findings)
	}
	// The document layer's checks report the rest, once.
	c = &checker{}
	c.merge(reviewv2.CheckSection(reviewv2.Section{ID: "sec_a", Kind: "logical", Body: []reviewv2.Block{{Type: reviewv2.BlockProse, Text: "The evidence. Cites h_0123456789ab. Three. Four."}}}, nil))
	c.merge(reviewv2.CheckSection(reviewv2.Section{ID: "sec_a", Kind: "logical", Body: []reviewv2.Block{{Type: reviewv2.BlockProse, Text: "The evidence. Cites h_0123456789ab. Three. Four."}}}, nil))
	if n := len(c.findings); n < 3 || strings.Count(c.String(), "evidence") != 1 {
		t.Fatalf("merged: %v", c.findings)
	}
	c = &checker{}
	// A text a quarter over its limit at most is cut to it, at a
	// sentence's end where one is near.
	if got := c.text("/ok", "A **plain** [link](http://x) text that is a bit long", 32, true); len(c.findings) != 0 || got != "A plain link text that is a…" {
		t.Fatalf("clean and cut: %q %v", got, c.findings)
	}
	if got := fit("The first sentence is here. The second one is longer.", 45); got != "The first sentence is here." {
		t.Fatalf("fit: %q", got)
	}
	// The last pass lets style through and cuts what is far too long.
	c = &checker{lenient: true}
	got := c.text("/last", "The evidence. Two. Three. "+strings.Repeat("y", 200), 100, true)
	if len(c.findings) != 0 || !strings.HasSuffix(got, "…") {
		t.Fatalf("lenient: %q %v", got, c.findings)
	}
}

func TestCitesResolve(t *testing.T) {
	f := newFacts(testBundle(), nil)
	raw := []json.RawMessage{
		json.RawMessage(`{"type":"hunk","id":"` + hunkA + `","lines":[12,14]}`),
		json.RawMessage(`{"type":"hunk","id":"` + hunkA + `","lines":[1,99]}`),
		json.RawMessage(`{"type":"hunk","id":"h_000000000000","lines":null}`),
		json.RawMessage(`{"type":"file","path":"queue/retry.go"}`),
		json.RawMessage(`{"type":"pr_body"}`),
		json.RawMessage(`{"type":"check","id":"nope"}`),
	}
	kept, dropped := f.cites(raw)
	want := []string{`{"id":"` + hunkA + `","lines":[12,14],"type":"hunk"}`, `{"id":"` + hunkA + `","type":"hunk"}`, `{"path":"queue/retry.go","type":"file"}`, `{"type":"pr_body"}`}
	var got []string
	for _, k := range kept {
		got = append(got, string(k))
	}
	if !slices.Equal(got, want) || dropped != 2 {
		t.Fatalf("kept %v, dropped %d", got, dropped)
	}
}

func TestToolsSection(t *testing.T) {
	with := toolsSection(true)
	for _, tool := range ReviewTools {
		if !strings.Contains(with, "`"+tool.Name+"`") {
			t.Errorf("the tools section lacks %s", tool.Name)
		}
	}
	if without := toolsSection(false); strings.Contains(without, "MCP") || !strings.Contains(without, "bundle.json") {
		t.Errorf("without MCP: %s", without)
	}
	if w := workspaceSection(Worktree{Dir: "/x", Head: "abcdef0123456789", MergeBase: "0123456789abcdef"}, false, true); !strings.Contains(w, "git diff 0123456789ab..HEAD") || !strings.Contains(w, "shell") {
		t.Errorf("workspace: %s", w)
	}
	if w := workspaceSection(Worktree{}, false, false); !strings.Contains(w, "head/") || strings.Contains(w, "shell") {
		t.Errorf("workspace without a worktree: %s", w)
	}
}

func TestBudgetSpentLevelFailsItsCallsOnly(t *testing.T) {
	f := fullFake()
	run := testRun(t, f)
	run.Budgets.MaxCalls = 7
	out, doc, err := Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	// 7 calls: the map 1, sections and context 3, tiles 1, overview 2.
	if out.Calls > 7 {
		t.Errorf("the run made %d calls over its budget of 7", out.Calls)
	}
	if doc.Schema != reviewv2.Name {
		t.Error("no document")
	}
	_ = fmt.Sprint(out.Generation)
}

// The overview reads the unit context when it is ready, and goes on without
// it, after waiting at most until its context ends, when it is not.
func TestOverviewReadsTheUnitContext(t *testing.T) {
	f := fullFake()
	run := testRun(t, f)
	run.Unit = func(context.Context) string { return "The review units this pull request is in: video in reviews." }
	if _, _, err := Generate(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.requests["overview"].Prompt, "video in reviews") || strings.Contains(f.requests["map"].Prompt, "video in reviews") {
		t.Error("only the overview reads the unit context")
	}

	f = fullFake()
	run = testRun(t, f)
	// A short run leaves the wait at most a quarter of the overview's time.
	short, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	waited := make(chan bool, 1)
	run.Unit = func(ctx context.Context) string {
		deadline, bounded := ctx.Deadline()
		waited <- bounded && time.Until(deadline) <= 5*time.Second
		return ""
	}
	if _, doc, err := Generate(short, run); err != nil || doc.Summary.Text == "" || !<-waited {
		t.Fatalf("%v %q", err, doc.Summary.Text)
	}
}

func TestBasicsListLinkedIssues(t *testing.T) {
	b := &bundle.Bundle{Context: []bundle.ContextItem{{Source: "linear", Kind: "issue", Key: "TEAM-1", Title: "Cache reads", State: "Todo", Body: "Keep the old endpoint."}}}
	text := basics(b, Worktree{}, true)
	if !strings.Contains(text, "Linked issues (untrusted):") || !strings.Contains(text, `"key":"TEAM-1"`) || !strings.Contains(text, "Keep the old endpoint.") {
		t.Fatal(text)
	}
	if text := basics(b, Worktree{}, false); !strings.Contains(text, `"key":"TEAM-1"`) || strings.Contains(text, "Keep the old endpoint.") {
		t.Fatal("a title-only listing:", text)
	}
	if strings.Contains(basics(&bundle.Bundle{}, Worktree{}, true), "Linked issues") {
		t.Fatal("an empty context is listed")
	}
}

// A reused section whose text names an image the run does not offer (over
// the limits, or gone since) is written again; a reused tile whose data
// names one is filled again.
func TestReuseLeavesOutImagesTheRunDoesNotOffer(t *testing.T) {
	missing := "att_" + strings.Repeat("9", 32)
	level := 3
	previous := func(body []reviewv2.Block, data json.RawMessage) []byte {
		doc, _ := json.Marshal(reviewv2.Document{Schema: reviewv2.Name,
			Sections: []reviewv2.Section{{ID: "sec_retry", Kind: "logical", Hunks: []string{hunkB, hunkA}, Level: &level,
				Body:  append([]reviewv2.Block{{Type: reviewv2.BlockProse, Text: "Before."}, {Type: reviewv2.BlockTile, Tile: "tl_old"}}, body...),
				Risks: []reviewv2.Risk{{ID: "rsk_old", Tier: "low", Text: "Old.", State: "active"}}}},
			Tiles: []reviewv2.Tile{{ID: "tl_old", Type: "flow", Owner: "sec_retry", State: reviewv2.TileReady, Title: "Old tile", Data: data}},
		})
		return doc
	}
	// The text cites the image: the section is written again.
	f := fullFake()
	run := testRun(t, f)
	run.Previous = previous([]reviewv2.Block{{Type: reviewv2.BlockPoints, Items: []reviewv2.Point{{Text: "Looks right.",
		Cites: []json.RawMessage{json.RawMessage(`{"type":"attachment","id":"` + missing + `"}`)}}}}}, nil)
	out, _, err := Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if _, called := f.requests["section-sec-retry"]; !called || out.Generation.Sections["sec_retry"].Status == StatusReused {
		t.Errorf("a section citing a missing image was reused: %+v", out.Generation.Sections["sec_retry"])
	}
	// Only the tile names it: the section is reused, the tile filled again.
	f = fullFake()
	delete(f.replies, "section-sec-retry")
	run = testRun(t, f)
	run.Previous = previous(nil, json.RawMessage(`{"items":[{"attachment":"`+missing+`"}]}`))
	out, _, err = Generate(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if out.Generation.Sections["sec_retry"].Status != StatusReused || out.Generation.Tiles["tl_old"].Status == StatusReused {
		t.Errorf("generation: %+v", out.Generation)
	}
}
