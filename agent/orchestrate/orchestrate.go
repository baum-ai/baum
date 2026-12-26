// Package orchestrate writes a baum.review/2 document in three levels (see
// reviewv2):
//
//  1. The map: one agent call (persistent session) groups the hunks into
//     sections by behaviour, judges each section's level and plans at most
//     eight tiles. A map that fails, after its repair, fails the run.
//  2. The sections: one section agent per logical section, at once (at
//     most Run.Concurrency calls; one at a time on a backend that cannot
//     run calls at once). The mechanical section's summary is the host's. A
//     section whose hunks are unchanged since the previous baum.review/2
//     version keeps its text and tiles without a call. Then the context
//     agent, with the sections' text, so it says only what they do not; it
//     shares the sections' budgets and ends with the tiles' time.
//  3. The tiles: one tile agent per planned tile, each starting as soon as
//     its owner is written (the overview's main diagram once the map is in).
//     Native types share one tile prompt with each type's part; dedicated
//     (library and saved) types go through the library's fill path
//     (agent.Generator.FillTile); code tiles are {hunk, lines}, filled by
//     the host.
//
// Then the overview, by resuming the map's session (a fresh call with the
// map in its input on a backend that cannot keep sessions), which also reads
// the review units the pull request is in (Run.Unit). A section, the
// context, a tile or the overview failing never fails the run: the section
// is published with details "failed", the tile with state "failed", the
// context left out, and the overview falls back to the sections' gists.
//
// Every call reads a small input (the pull request's basics, the diff index
// and its own brief) and reads the rest itself: through baum's MCP server
// when the run has one (Run.MCP; the tools are ReviewTools), else in
// bundle.json and the checkout in its directory. Run.Worktree, when set, is
// a git worktree at the head the calls run in, with full history.
//
// The run's call and token budgets and its time limit are split between the
// levels (Shares), with the map given at least MapTime; what a level
// leaves flows to the next. Once the map says how many sections there are to
// write, the time limit grows to fit them (Run.Limit, SectionTime). Each
// landed part
// publishes a draft (Run.Draft), completed by Run.Complete
// (reviewv2.Complete) as the final document is.
package orchestrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/reviewv2"
	"github.com/baum-ai/baum/tiles/library"
)

// The levels, as outcomes and records name them.
const (
	LevelMap      = "map"
	LevelSections = "sections"
	LevelContext  = "context"
	LevelTiles    = "tiles"
	LevelOverview = "overview"
)

// Levels lists the levels in order.
var Levels = []string{LevelMap, LevelSections, LevelContext, LevelTiles, LevelOverview}

// Shares split a run's call and token budgets and its time limit between the
// map, the sections with the context, the tiles and the overview, in that
// order. What a level leaves flows to the next. The context, written after
// the sections, ends with the tiles' time (levelEnd).
var Shares = [4]float64{0.20, 0.45, 0.25, 0.10}

// MinMapTime is the least time the map gets when the run's time limit
// allows it. The map reads the pull request before it plans, and a large one
// needs longer than its share of a short limit; its repair also runs in this
// time. The map still ends by the end of the sections' share, so the later
// levels keep their deadlines.
const MinMapTime = 4 * time.Minute

// UnitWait is the longest the overview waits for the unit context
// (Run.Unit) once it is due, and never more than a quarter of the
// overview's time left; it is read from the run's start, so it is usually
// ready, and the overview goes on without it when it is not.
const UnitWait = 30 * time.Second

// MapLinesPerMinute is how many more changed lines give the map one more
// minute over MinMapTime (MapTime): a large pull request takes the map
// longer to read than a small one.
const MapLinesPerMinute = 4_000

// MapTime is the least time the map gets for a pull request that changes
// lines lines: MinMapTime, plus a minute per MapLinesPerMinute lines. It
// still ends by the end of the sections' share (levelEnd).
func MapTime(lines int) time.Duration {
	return MinMapTime + time.Duration(max(lines, 0))*time.Minute/MapLinesPerMinute
}

// SectionTime is how long the sections that run at once are given. The
// sections get it once for each time the concurrency slots fill: more
// sections than slots wait for a free one, and were stopped, or never
// started, when the level's share of the limit did not allow for the wait.
const SectionTime = 4 * time.Minute

// DefaultConcurrency is how many calls run at once when Run.Concurrency is
// zero.
const DefaultConcurrency = 4

// The statuses of a reviewv2.CallRecord.
const (
	StatusRan     = "ran"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
	StatusReused  = "reused"
)

// The reasons of a section that ran from its previous version's text (its
// hunks changed): written again from it, or kept as it was.
const (
	ReasonRevised = "revised from the previous version's text"
	ReasonKept    = "kept the previous version's text"
)

// CompleteFunc completes an authored document into the stored one
// (reviewv2.Complete).
type CompleteFunc func(reviewv2.Document, reviewv2.CompleteInput) (reviewv2.Document, error)

// Worktree is where the calls run: a git worktree of the person's clone at
// the pull request's head, with full history.
type Worktree struct {
	// Dir is the worktree; empty runs the calls in Run.Directory, over the
	// head/ and merge-base/ trees unpacked there.
	Dir string
	// GitDir is the clone's shared Git directory, which the calls may read
	// (git reads its objects there).
	GitDir string
	// Head and MergeBase are the commits the prompts name.
	Head, MergeBase string
}

// Run is one generation.
type Run struct {
	// Generator runs the calls: its Backend, Redactor and Logger.
	Generator *agent.Generator
	Bundle    *bundle.Bundle
	// EncodedBundle is written as bundle.json where the calls run.
	EncodedBundle []byte
	// Directory is the run directory.
	Directory string
	Worktree  Worktree
	Budgets   agent.Budgets
	// Limit is the run's time limit, split between the levels. It grows when
	// the sections to write need longer (SectionTime), never past the
	// context's deadline. Zero is the context's deadline, which cannot grow.
	Limit    time.Duration
	Endpoint *agent.Endpoint
	Prompts  agent.ReviewV2Prompts
	// FillPrompts are the library fill texts dedicated tiles are filled
	// with (prompt.TilesPrompts); nil fails every dedicated tile.
	FillPrompts agent.TileAnalysisPrompts
	// Registry is the tile types offered; nil is the native types and
	// library.All.
	Registry *Registry
	// Always are the dedicated types filled whatever the map answers: the
	// saved types pinned to the repository and the library types the person
	// added to the pull request's review. A type the map plans no tile of
	// gets one from the host (mandatoryTiles). A name the registry does not
	// offer as a dedicated type is ignored.
	Always []string
	// MCP is baum's MCP server, with a token scoped to the pull request;
	// nil runs the calls without it.
	MCP *agent.MCPServer
	// Shell lets the calls run commands that read (agent.Request.Shell).
	Shell bool
	// Previous is the previous version's stored document, of either schema:
	// the map keeps its sections' ids and titles, its unchanged sections are
	// reused (reviewv2.ReusableSections), and a section it wrote over other
	// hunks, or a new ID over its code, is written from its text
	// (reviewv2.RevisableSections). NoReuse does neither. Nil has none.
	Previous []byte
	NoReuse  bool
	// OnlyFailed writes just the sections Previous has as failed, with their
	// tiles, over Previous's own map: no map, context or overview call, so
	// the sections keep their hunks and get the whole run. A Previous whose
	// failed sections rest on hunks the pull request no longer has is
	// written by every level instead.
	OnlyFailed bool
	// Concurrency bounds the calls at once; zero is DefaultConcurrency.
	Concurrency int
	// Complete completes drafts and the final document; nil is
	// reviewv2.Complete. CompleteInput is what it is given besides.
	Complete      CompleteFunc
	CompleteInput reviewv2.CompleteInput
	// Draft receives each draft, completed, as parts land; calls come one
	// at a time from a goroutine of the run, and a draft that lands while
	// the last is delivered replaces any still waiting. Nil publishes none.
	Draft func(reviewv2.Document)
	// Step receives the level the run is at, in words ("Mapping the pull
	// request", "Writing 3 sections", "Writing the context", "Drawing 4
	// tiles", "Writing the overview"); calls come from the run's goroutines,
	// one at a time.
	Step func(string)
	// Record receives every call's prompt, input and reply (replay).
	Record func(Call)
	// Unit, when set, returns the pull request's review unit context
	// (assemble.UnitContext), masked, waiting for it at most until ctx ends;
	// "" when it has none. The overview reads it, waiting at most UnitWait.
	Unit func(ctx context.Context) string
	// Group, when set, makes the run a review of several pull requests: a
	// review unit's or a review group's. Nil reviews one pull request.
	Group *Group
}

// Group is what changes in a review of several pull requests. The bundle
// is the members' merged one, and there is no Worktree: each member's
// trees are members/<number>/head/ and members/<number>/merge-base/ in
// Run.Directory, beside members.json, the members' own reviews in brief.
type Group struct {
	// Members are the pull requests' numbers, in member order. The text
	// may name them by number, as no other pull request or issue.
	Members []int
	// OpenHunks are the hunks of the members to review, those the map must
	// put in a section. The others are done work's (merged, or approved by
	// the reader), read as context, and may stay out. Nil holds every hunk
	// to the rule.
	OpenHunks []string
	// MemberSections is a baum.review/2 document of the members' own
	// sections, under their IDs in this review (MemberSectionID): a section
	// of the map with one's ID, or renamed over exactly its hunks, takes its
	// text and ready tiles as from a previous version
	// (reviewv2.ReusableSections). Previous's sections come first. Nil
	// reuses none.
	MemberSections []byte
}

// Call is one pass of one call, as Run.Record receives it.
type Call struct {
	Level, ID string
	Pass      int
	// Prompt is the instructions, Input the data after them; Reply is the
	// reply, masked; Findings what the host found in it.
	Prompt, Input string
	Reply         []byte
	Findings      string
}

// LevelOutcome is what one level spent.
type LevelOutcome struct {
	agent.Outcome
	// Seconds is the level's wall time, from its first call's start to its
	// last call's end.
	Seconds float64 `json:"seconds"`
	// Ran, Failed, Reused and Skipped count its calls by status. Kept and
	// Revised count, among those that ran, the sections that kept or
	// revised their previous text (ReasonKept, ReasonRevised).
	Ran, Failed, Reused, Skipped int
	Kept, Revised                int

	started, ended time.Time
}

// Outcome is what a run did. Its Outcome sums every call's.
type Outcome struct {
	agent.Outcome
	Levels                      map[string]*LevelOutcome
	PromptVersion, PromptDigest string
	Generation                  reviewv2.Generation
	// ShellOff says why the calls had no shell although asked, empty when
	// they had it or were not asked.
	ShellOff string
}

// timeNow is time.Now; tests replace it.
var timeNow = time.Now

// ErrMapFailed is a run whose map failed: the run publishes nothing.
var ErrMapFailed = errors.New("the pull request could not be mapped")

// Generate writes the document. It fails only when the map fails
// (ErrMapFailed, wrapping why) or ctx ends before it is in; afterwards it
// always returns a completed document, whatever failed.
func Generate(ctx context.Context, run Run) (Outcome, reviewv2.Document, error) {
	o := &orchestration{run: run, out: &Outcome{Levels: map[string]*LevelOutcome{}}}
	for _, level := range Levels {
		o.out.Levels[level] = &LevelOutcome{}
	}
	o.out.Generation = reviewv2.Generation{Sections: map[string]reviewv2.CallRecord{}, Tiles: map[string]reviewv2.CallRecord{}}
	if err := o.prepare(ctx); err != nil {
		return *o.out, reviewv2.Document{}, err
	}
	defer o.stopDrafts()
	o.onlyFailed = run.OnlyFailed && o.keepMap()
	if !o.onlyFailed {
		if err := o.mapLevel(ctx); err != nil {
			o.finish()
			return *o.out, reviewv2.Document{}, err
		}
	}
	o.middleLevels(ctx)
	if !o.onlyFailed {
		o.overviewLevel(ctx)
	}
	o.finish()
	doc, err := o.complete(o.document(true))
	return *o.out, doc, err
}

// orchestration is the state of one Generate.
type orchestration struct {
	run      Run
	out      *Outcome
	prompt   agent.ReviewV2Prompt
	registry *Registry
	facts    *facts
	redactor *bundle.Redactor
	dir      string
	tools    string
	started  time.Time
	deadline time.Time
	// latest is the context's deadline, past which deadline never grows;
	// zero is none. extra is how much the levels after the map were given
	// over the limit (growTime); it is set before their calls start.
	latest time.Time
	extra  time.Duration
	// mapTime is the least time the map gets (MapTime).
	mapTime time.Duration
	// onlyFailed says the run keeps the previous version's map
	// (Run.OnlyFailed).
	onlyFailed bool
	sem        chan struct{}
	budget     *budgets

	// mu guards everything below and the outcome.
	mu       sync.Mutex
	plan     plan
	sections map[string]*reviewv2.Section
	tiles    []reviewv2.Tile
	// focus are the lines a section highlights in each code tile, by tile
	// ID, until codeTile writes its data.
	focus      map[string][]int
	context    *reviewv2.Context
	overview   *overviewResult
	mapSession string
	drafts     chan struct{}
	draftsDone chan struct{}
}

func (o *orchestration) prepare(ctx context.Context) error {
	run := o.run
	if run.Generator == nil || run.Bundle == nil || run.Prompts == nil {
		return errors.New("orchestrate: a run needs its generator, bundle and prompts")
	}
	o.started = time.Now()
	o.mapTime = MapTime(run.Bundle.ChangedLines())
	if d, ok := ctx.Deadline(); ok {
		o.deadline, o.latest = d, d
	}
	if limit := o.started.Add(run.Limit); run.Limit > 0 && (o.deadline.IsZero() || limit.Before(o.deadline)) {
		o.deadline = limit
	}
	backend := run.Generator.Backend.Name()
	prompt, err := run.Prompts.ReviewV2Instructions(ctx, backend)
	if err != nil {
		return err
	}
	o.prompt = prompt
	o.out.PromptVersion, o.out.PromptDigest = prompt.Version, prompt.Digest
	o.registry = run.Registry
	if o.registry == nil {
		o.registry = NewRegistry(library.All())
	}
	if o.redactor = run.Generator.Redactor; o.redactor == nil {
		if o.redactor, err = bundle.NewRedactor(); err != nil {
			return err
		}
	}
	o.dir = run.Directory
	roots := []string{filepath.Join(run.Directory, "head"), filepath.Join(run.Directory, "merge-base")}
	switch {
	case run.Group != nil:
		roots = nil
		for _, n := range run.Group.Members {
			member := filepath.Join(run.Directory, "members", strconv.Itoa(n))
			roots = append(roots, filepath.Join(member, "head"), filepath.Join(member, "merge-base"))
		}
	case run.Worktree.Dir != "":
		o.dir = run.Worktree.Dir
		roots = []string{run.Worktree.Dir}
	}
	o.facts = newFacts(run.Bundle, roots)
	if g := run.Group; g != nil {
		o.facts.members = map[int]bool{}
		for _, n := range g.Members {
			o.facts.members[n] = true
		}
		// The hunks that are not open work's may stay out of the sections.
		if g.OpenHunks != nil {
			o.facts.refs.Context = map[string]bool{}
			for _, h := range o.facts.order {
				if !slices.Contains(g.OpenHunks, h) {
					o.facts.refs.Context[h] = true
				}
			}
		}
	}
	if len(run.EncodedBundle) > 0 {
		if err := os.WriteFile(filepath.Join(o.dir, "bundle.json"), run.EncodedBundle, 0o400); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	n := run.Concurrency
	if n <= 0 {
		n = DefaultConcurrency
	}
	if !agent.ConcurrentCalls(run.Generator.Backend) {
		n = 1
	}
	o.sem = make(chan struct{}, n)
	o.budget = newBudgets(run.Budgets)
	o.tools = workspaceSection(run.Worktree, run.Group != nil, run.Shell) + "\n" + toolsSection(run.MCP != nil)
	o.sections = map[string]*reviewv2.Section{}
	if run.Draft != nil {
		o.drafts, o.draftsDone = make(chan struct{}, 1), make(chan struct{})
		go o.deliverDrafts()
	}
	return nil
}

// levelIndex is the budget level of a level: the sections and the context
// share one.
func levelIndex(level string) int {
	switch level {
	case LevelMap:
		return 0
	case LevelSections, LevelContext:
		return 1
	case LevelTiles:
		return 2
	}
	return 3
}

// levelContext bounds a level's calls by its share of the run's time: each
// level must end by the time the shares up to it have passed, so what an
// earlier level leaves flows on. The map gets at least MapTime
// (levelEnd), and the levels after it what growTime added.
func (o *orchestration) levelContext(ctx context.Context, level string) (context.Context, context.CancelFunc) {
	if o.deadline.IsZero() {
		return context.WithCancel(ctx)
	}
	end := levelEnd(o.started, o.deadline, level, o.mapTime)
	if level != LevelMap {
		end = end.Add(o.extra)
	}
	return context.WithDeadline(ctx, end)
}

// growTime gives the levels after the map more time when the sections still
// to write need longer than is left of their share.
func (o *orchestration) growTime(sections int) {
	if o.deadline.IsZero() {
		return
	}
	o.extra = extraTime(time.Now(), levelEnd(o.started, o.deadline, LevelSections, o.mapTime), sections, cap(o.sem))
	if !o.latest.IsZero() {
		o.extra = min(o.extra, o.latest.Sub(o.deadline))
	}
}

// extraTime is how much longer than end sections started now need when slots
// of them run at once: SectionTime each time the slots fill.
func extraTime(now, end time.Time, sections, slots int) time.Duration {
	if sections == 0 {
		return 0
	}
	rounds := (sections + slots - 1) / slots
	return max(now.Add(time.Duration(rounds)*SectionTime).Sub(end), 0)
}

// levelEnd is when a level of a run from started to deadline must end: once
// the shares up to it have passed. The map ends no sooner than mapTime
// after the start, and no later than the end of the sections' share.
func levelEnd(started, deadline time.Time, level string, mapTime time.Duration) time.Time {
	total := deadline.Sub(started)
	end := func(index int) time.Duration {
		cumulative := 0.0
		for i := 0; i <= index; i++ {
			cumulative += Shares[i]
		}
		return time.Duration(float64(total) * cumulative)
	}
	index := levelIndex(level)
	if level == LevelContext {
		// The context is written after the sections, while their tiles are
		// drawn: it ends with the tiles.
		index = levelIndex(LevelTiles)
	}
	if index != 0 {
		return started.Add(end(index))
	}
	return started.Add(max(end(0), min(mapTime, end(1))))
}

func (o *orchestration) step(text string) {
	if o.run.Step != nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.run.Step(text)
	}
}

// count is "n thing" or "n things".
func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// call is one call of a level: a task with its instructions, its input and
// its check, which the reply passes or is sent back once with the findings.
type call struct {
	level, id, label string
	instructions     string
	input            string
	schema           []byte
	// check returns the findings of a reply; lenient is its last pass.
	check   func(reply []byte, lenient bool) string
	resume  string
	persist bool
}

// runCall runs a call through the generator, in a concurrency slot, with a
// share of its level's budgets, and returns the accepted reply (nil when it
// failed) and its outcome.
func (o *orchestration) runCall(ctx context.Context, c call) ([]byte, agent.Outcome, error) {
	select {
	case o.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, agent.Outcome{}, ctx.Err()
	}
	defer func() { <-o.sem }()
	level := levelIndex(c.level)
	budgets := o.budget.take(level)
	started := time.Now()
	prompt := o.prompt.Shared + "\n\n" + c.instructions + "\n\n" + o.tools
	if c.resume != "" {
		// A resumed session already holds the shared text and the tools.
		prompt = c.instructions
	}
	input := "\n# Input\n\n" + c.input
	var accepted []byte
	budgets.MaxRepairAttempts = max(budgets.MaxRepairAttempts, 1)
	task := agent.Task{
		Label: c.label, Directory: o.dir, Schema: c.schema, Budgets: budgets, Endpoint: o.run.Endpoint,
		Framing: agent.BackendFraming, PersistSession: c.persist, ResumeSession: c.resume, MCP: o.run.MCP,
		Shell: o.run.Shell, ReadDirs: readDirs(o.run.Worktree),
	}
	task.PassPrompt = func(pass agent.TaskPass) (string, error) {
		text := prompt + input
		if pass.Number > 1 {
			text += agent.RepairReply(o.run.Generator.Backend.Name(), "reply", "host", pass)
		}
		return text, nil
	}
	task.Accept = func(ctx context.Context, pass agent.TaskPass, reply []byte, outcome *agent.Outcome) (agent.Verdict, error) {
		masked, err := agent.RedactTaskOutput(ctx, o.redactor, reply, outcome)
		if err != nil {
			return agent.Verdict{}, err
		}
		findings := c.check(masked, pass.Number > pass.Repairs)
		if o.run.Record != nil {
			o.mu.Lock()
			o.run.Record(Call{Level: c.level, ID: c.id, Pass: pass.Number, Prompt: prompt, Input: input, Reply: masked, Findings: findings})
			o.mu.Unlock()
		}
		if findings == "" {
			accepted = masked
		}
		return agent.Verdict{Document: masked, Findings: findings}, nil
	}
	outcome, _, err := o.run.Generator.RunTask(ctx, task)
	o.budget.give(level, budgets, outcome)
	o.account(c.level, outcome, started)
	if err == nil && outcome.Reason != "" {
		err = fmt.Errorf("%s: %s", outcome.Reason, firstLine(outcome.Findings))
	}
	if err != nil {
		accepted = nil
	}
	return accepted, outcome, err
}

func readDirs(w Worktree) []string {
	if w.GitDir == "" {
		return nil
	}
	return []string{w.GitDir}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return cut(line, 300)
}

// account adds a call's spending to its level's and the run's outcome.
func (o *orchestration) account(level string, outcome agent.Outcome, started time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	l := o.out.Levels[level]
	l.Add(outcome)
	o.out.Add(outcome)
	if l.started.IsZero() || started.Before(l.started) {
		l.started = started
	}
	if now := time.Now(); now.After(l.ended) {
		l.ended = now
	}
}

// record sets a call record and counts it on its level.
func (o *orchestration) record(level, id, status, reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r := reviewv2.CallRecord{Status: status, Reason: cut(reason, 300)}
	switch level {
	case LevelMap:
		o.out.Generation.Map = r
	case LevelContext:
		o.out.Generation.Context = r
	case LevelOverview:
		o.out.Generation.Overview = r
	case LevelSections:
		o.out.Generation.Sections[id] = r
	case LevelTiles:
		o.out.Generation.Tiles[id] = r
	}
	l := o.out.Levels[level]
	switch status {
	case StatusRan:
		l.Ran++
		switch reason {
		case ReasonKept:
			l.Kept++
		case ReasonRevised:
			l.Revised++
		}
	case StatusFailed:
		l.Failed++
	case StatusReused:
		l.Reused++
	case StatusSkipped:
		l.Skipped++
	}
}

// reason is why a call failed, in the host's words.
func reason(err error, outcome agent.Outcome) string {
	switch {
	case err == nil && outcome.Reason != "":
		return outcome.Reason
	case err == nil:
		return "no reply was accepted"
	case errors.Is(err, context.DeadlineExceeded):
		return "the level's time ran out"
	case errors.Is(err, context.Canceled):
		return "the run was stopped"
	}
	return firstLine(err.Error())
}

// finish sets each level's seconds.
func (o *orchestration) finish() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, l := range o.out.Levels {
		if !l.started.IsZero() {
			l.Seconds = l.ended.Sub(l.started).Seconds()
		}
	}
	o.out.Generation.Sections = nonEmpty(o.out.Generation.Sections)
	o.out.Generation.Tiles = nonEmpty(o.out.Generation.Tiles)
}

func nonEmpty(m map[string]reviewv2.CallRecord) map[string]reviewv2.CallRecord {
	if len(m) == 0 {
		return nil
	}
	return m
}

// label is a call's file label in its directory: lowercase letters, digits
// and dashes.
func label(prefix, id string) string {
	id = strings.ToLower(strings.ReplaceAll(id, "_", "-"))
	id = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return -1
	}, id)
	id = strings.Trim(id, "-")
	for strings.Contains(id, "--") {
		id = strings.ReplaceAll(id, "--", "-")
	}
	if id == "" {
		return prefix
	}
	return prefix + "-" + id
}

// mapLevel writes the map. Its failure is the run's.
func (o *orchestration) mapLevel(ctx context.Context) error {
	o.step("Mapping the pull request")
	b := o.run.Bundle
	input := basics(b, o.run.Worktree, true) + "\n" + diffIndex(b) + "\nThe tile types you may plan:\n" + o.registry.Offer()
	var previous *reviewv2.Document
	if len(o.run.Previous) > 0 {
		if doc, err := reviewv2.Read(o.run.Previous); err == nil {
			previous = &doc
		}
	}
	if prev := previousMap(previous, b); prev != "" {
		input += "\n" + prev
	}
	var accepted plan
	c := call{level: LevelMap, id: "map", label: "map", instructions: o.prompt.Map, input: input,
		schema: MapSchema(o.registry.names()), persist: agent.KeepsSessions(o.run.Generator.Backend)}
	c.check = func(reply []byte, lenient bool) string {
		p, findings := checkMap(reply, o.facts, o.registry, lenient)
		if findings == "" {
			accepted = p
		}
		return findings
	}
	levelCtx, cancel := o.levelContext(ctx, LevelMap)
	defer cancel()
	reply, outcome, err := o.runCall(levelCtx, c)
	o.budget.close(0)
	if reply == nil {
		o.record(LevelMap, "map", StatusFailed, reason(err, outcome))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %s", ErrMapFailed, reason(err, outcome))
	}
	o.record(LevelMap, "map", StatusRan, "")
	o.mu.Lock()
	o.plan, o.mapSession = accepted, outcome.SessionID
	for i := range accepted.Sections {
		s := accepted.Sections[i]
		s.Details = "pending"
		o.sections[s.ID] = &s
	}
	o.tiles = slices.Clone(accepted.Tiles)
	o.mu.Unlock()
	o.publish()
	return nil
}

// keepMap takes the previous version's map as the run's plan, with the tiles
// of its failed sections to draw again, and reports whether it could: every
// failed section must rest on hunks the pull request still has. The other
// tiles and the context stay as they are.
func (o *orchestration) keepMap() bool {
	if !reviewv2.IsV2(o.run.Previous) {
		return false
	}
	doc, err := reviewv2.Read(o.run.Previous)
	if err != nil {
		return false
	}
	p := plan{ChangeKind: doc.Summary.ChangeKind, Hunks: map[string][]string{}}
	failed := map[string]bool{}
	for _, s := range doc.Sections {
		var derived struct {
			State string `json:"state"`
		}
		if len(s.Derived) > 0 && json.Unmarshal(s.Derived, &derived) == nil && derived.State == "stale" {
			continue
		}
		if s.Details != "" {
			if len(s.Hunks) == 0 || slices.ContainsFunc(s.Hunks, func(h string) bool { return !o.facts.refs.HasHunk(h) }) {
				return false
			}
			failed[s.ID] = true
		}
		s.Body, s.Risks, s.Details, s.Derived = []reviewv2.Block{}, []reviewv2.Risk{}, "pending", nil
		p.Sections = append(p.Sections, s)
	}
	if len(failed) == 0 {
		return false
	}
	var tiles []reviewv2.Tile
	for _, t := range doc.Tiles {
		if failed[t.Owner] {
			if _, offered := o.registry.Get(t.Type); !offered {
				continue
			}
			t.Title, t.Caption, t.Data, t.Definition, t.Problems, t.State = "", "", nil, nil, nil, reviewv2.TilePending
			p.Tiles = append(p.Tiles, t)
			p.Hunks[t.ID] = hunkCites(t.Cites)
		}
		tiles = append(tiles, t)
	}
	o.mu.Lock()
	o.plan, o.tiles, o.context = p, tiles, doc.Context
	for i := range p.Sections {
		s := p.Sections[i]
		o.sections[s.ID] = &s
	}
	o.mu.Unlock()
	o.budget.close(0)
	for _, level := range []string{LevelMap, LevelContext, LevelOverview} {
		o.record(level, level, StatusReused, "")
	}
	return true
}
