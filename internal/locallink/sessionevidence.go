package locallink

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/agentsessions/codextranscript"
	"github.com/baum-ai/agentsessions/collector"
	"github.com/baum-ai/agentsessions/session"
	"github.com/baum-ai/agentsessions/vendors"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/workstats"
	"github.com/baum-ai/baum/linkage"
	"github.com/baum-ai/baum/linkage/sessioncorrelate"
	"github.com/baum-ai/baum/sessions"
)

// EvidenceRequest says which pull request commits BuildSessionEvidence links
// sessions to, where it looks for them, and how much of each it keeps.
type EvidenceRequest struct {
	// Dir is the repository root or any directory inside the clone; ""
	// means the current directory.
	Dir string
	// Commits are the pull request's commits as the clone holds them, oldest
	// first: gitlocal.Repo.Commits from the merge base to the head.
	Commits []gitlocal.Commit
	// Sessions narrows or redirects the stores read. Its PreviousPaths are
	// the directories the repository used to live at (--previous-path).
	Sessions sessions.Options
	// MaxPromptsPerSession and MaxCommandEventsPerSession are the bundle caps
	// of the same names, which the source applies: a session keeps its first
	// prompt and its latest MaxPromptsPerSession-1 (none at 0), and its
	// latest MaxCommandEventsPerSession command events (all at 0).
	MaxPromptsPerSession, MaxCommandEventsPerSession int
	// Warn receives one line for each session store file or checkpoint that
	// could not be read. It defaults to discarding them.
	Warn io.Writer
	// Frozen answers with the evidence this process last built for the same
	// request, without looking at the session stores, when there is one: the
	// commits belong to a pull request that is closed or merged. Only the
	// first frozen request in a process reads the stores.
	Frozen bool
	// Repo, when set, is the clone opened by the caller, which every read of
	// it (Entire checkpoints included) goes through instead of opening its
	// own. It must be the clone containing Dir.
	Repo *gitlocal.Repo
}

// BuildSessionEvidence returns the bundle sessions for the pull request
// commits: every session on this machine matched to one of them, as Resolve
// matches them, baum's own generation runs left out
// (sessions.IsGenerationRun). They are ordered by linkage confidence, the
// highest any of the session's edges has, then by start, earliest first and
// unknown last, then by id.
//
// The sessions are not redacted: the bundle's input redaction (bundle.Redact)
// masks them with the rest of the bundle before it is trimmed or written, as
// for every other source. A command event carries only the paraphrase
// bundle.ParseCommandParaphrase gives, and a touched path only a path inside
// one of the clone's checkouts, made relative to it; prompt and reply text
// is bounded by bundle.PromptScanChars.
func BuildSessionEvidence(ctx context.Context, req EvidenceRequest) ([]bundle.Session, error) {
	evidence := []bundle.Session{}
	if len(req.Commits) == 0 {
		return evidence, nil
	}
	workstats.Inc("locallink.session_evidence")
	dir := req.Dir
	if dir == "" {
		dir = "."
	}
	frozenKey := frozenEvidenceKey(req, dir)
	if req.Frozen {
		if cached, ok := frozenMemo.get(frozenKey); ok {
			workstats.Inc("locallink.session_evidence_frozen")
			return cached, nil
		}
	}
	d, err := discoverSessions(ctx, dir, req.Sessions, req.Commits)
	if err != nil {
		return nil, err
	}
	key, cacheable := evidenceKey(ctx, req, dir, d)
	if cacheable {
		if cached, complete, ok := evidenceMemo.lookup(key); ok {
			workstats.Inc("locallink.session_evidence_reused")
			if req.Frozen && complete {
				frozenMemo.put(frozenKey, cached)
			}
			return cached, nil
		}
	}
	clone, err := collector.RepoRoot(dir)
	if err != nil {
		return nil, err
	}
	// Warnings are held until the build is done: a build that has to map
	// sessions it hoped to reuse loads again, and only the last load's
	// warnings are printed, followed by the checkouts' as before.
	loadWarnings, rootWarnings := heldWarnings(req.Warn), heldWarnings(req.Warn)
	defer func() {
		loadWarnings.flush()
		rootWarnings.flush()
	}()
	roots := cloneRoots(ctx, dir, clone, req.Sessions.PreviousPaths, rootWarnings.writer())
	home, _ := os.UserHomeDir()
	var changed []string
	for _, c := range req.Commits {
		changed = append(changed, c.Files...)
	}
	inPullRequest, inCheckout := bundle.KnownPaths(changed...), existsInClone(clone)
	known := func(path string) bool { return inPullRequest(path) || inCheckout(path) }
	// The clone is opened once for every load below.
	repo := req.Repo
	if repo == nil {
		opened, err := gitlocal.Open(ctx, dir, gitlocal.Options{})
		if err != nil {
			return nil, fmt.Errorf("opening the clone: %w", err)
		}
		defer func() { _ = opened.Close() }()
		repo = opened
	}

	// A session whose files did not change since the process last mapped
	// them is not mapped again: its digest supplies what linking reads, and
	// a linked one's evidence is reused while what it depends on is
	// unchanged (see digestBook). A linked session whose evidence cannot be
	// reused is mapped by loading again, refusing its digest; if linking
	// then picks yet another one, or a digest went missing, everything is
	// mapped.
	book := newBuildBook(sessionDigests)
	var complete bool
	for attempt := 0; ; attempt++ {
		loadWarnings.reset()
		// The pull request's repository is not known here, so a missing
		// checkpoint's fetch hint names a placeholder remote.
		var found []sessions.Session
		found, _, complete, err = loadDiscovered(ctx, d, dir, repo, req.Commits, "", loadWarnings.writer(), book)
		if err != nil {
			return nil, err
		}
		ids, latest, edges, err := linkSessions(ctx, found, req.Commits, book)
		if err != nil {
			return nil, err
		}
		if book.missing {
			// A session came back unmapped whose digest is gone: what was
			// linked is not to be trusted. Map everything.
			if book.refusingAll {
				return nil, errors.New("building session evidence: a session was not mapped though every one was refused")
			}
			workstats.Inc("locallink.session_evidence_remapped")
			book.missing = false
			book.refuseAll()
			continue
		}
		evidence = []bundle.Session{}
		var unmapped []string
		confidence := linkConfidence(edges)
		for _, id := range ids {
			linked, ok := confidence[id]
			if !ok {
				continue
			}
			s := latest[id].session
			sessionRoots := slices.Clone(roots)
			for _, root := range []string{s.RepoRoot, s.WorktreeRoot} {
				if root != "" && trustedRoot(root, home) {
					sessionRoots = append(sessionRoots, root)
				}
			}
			item, ok, needsGraph := book.evidence(s, linked, sessionRoots, known, req.MaxPromptsPerSession, req.MaxCommandEventsPerSession)
			switch {
			case needsGraph:
				unmapped = append(unmapped, s.Key)
			case ok:
				evidence = append(evidence, item)
			}
		}
		if len(unmapped) == 0 {
			break
		}
		workstats.Inc("locallink.session_evidence_remapped")
		if attempt == 0 {
			book.refuse(unmapped...)
		} else {
			book.refuseAll()
		}
	}
	sortSessionEvidence(evidence)
	if cacheable {
		evidenceMemo.store(key, evidence, complete)
	}
	// Evidence from a partial read is not frozen: a later refresh, once the
	// store or transcript is readable again, reads it.
	if req.Frozen && complete {
		frozenMemo.put(frozenKey, evidence)
	}
	return evidence, nil
}

// linkConfidence is each linked session's confidence: the highest of its
// matched edges, over all the commits it is linked to.
func linkConfidence(edges []linkage.Edge) map[string]float64 {
	confidence := map[string]float64{}
	for _, edge := range edges {
		if current, seen := confidence[edge.RunID]; !seen || edge.Confidence > current {
			confidence[edge.RunID] = edge.Confidence
		}
	}
	return confidence
}

// sortSessionEvidence orders sessions by confidence, highest first, then by
// start, earliest first and unknown last, then by id.
func sortSessionEvidence(evidence []bundle.Session) {
	slices.SortStableFunc(evidence, func(a, b bundle.Session) int {
		if a.Confidence != b.Confidence {
			return cmp.Compare(b.Confidence, a.Confidence)
		}
		if a.HasStartedAt != b.HasStartedAt {
			if a.HasStartedAt {
				return -1
			}
			return 1
		}
		if c := a.StartedAtValue.Compare(b.StartedAtValue); c != 0 {
			return c
		}
		return strings.Compare(a.RootSessionID, b.RootSessionID)
	})
}

// cloneRoots are the checkouts of the clone containing dir: every working
// tree git lists (deleted ones included), clone, the checkout holding dir,
// and the directories the repository used to live at. A touched path outside
// all of them is not the repository's. A previous path that is the file
// system root, the home directory or a directory above it is dropped with a
// warning, as gitlocal drops such a worktree: everything under it would pass
// for the repository's.
func cloneRoots(ctx context.Context, dir, clone string, previous []string, warn io.Writer) []string {
	var roots []string
	if worktrees, err := gitlocal.Worktrees(ctx, dir); err == nil {
		for _, worktree := range worktrees {
			roots = append(roots, worktree.Path)
		}
	} else {
		warnf(warn, "warning: listing the clone's worktrees: %v; only the current checkout bounds the paths sessions touched\n", err)
	}
	roots = append(roots, clone)
	home, _ := os.UserHomeDir()
	for _, path := range previous {
		abs, err := filepath.Abs(path)
		if err != nil || !trustedRoot(abs, home) {
			warnf(warn, "warning: previous path %s is not used to bound the paths sessions touched: it is the file system root, the home directory or above it\n", path)
			continue
		}
		roots = append(roots, abs)
	}
	return roots
}

// trustedRoot reports whether dir may bound a repository: not the file
// system root, not the home directory and not a directory holding it.
func trustedRoot(dir, home string) bool {
	dir = filepath.Clean(dir)
	if filepath.Dir(dir) == dir {
		return false
	}
	if home == "" {
		return true
	}
	rel, err := filepath.Rel(dir, filepath.Clean(home))
	return err != nil || (rel != "." && !filepath.IsLocal(rel))
}

// existsInClone returns a knownPath predicate accepting a repository path
// that exists in the checkout at root, as a file or a directory. A path that
// leaves root through a symbolic link is not accepted. A file a session
// created or deleted is known from the pull request's changed paths or the
// session's touched paths instead.
func existsInClone(root string) func(string) bool {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return func(string) bool { return false }
	}
	return func(p string) bool {
		p = path.Clean(p)
		if p == "." || !filepath.IsLocal(filepath.FromSlash(p)) {
			return false
		}
		real, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return false
		}
		rel, err := filepath.Rel(realRoot, real)
		return err == nil && rel != "." && filepath.IsLocal(rel)
	}
}

// withoutGenerationRuns drops baum's own generation runs before matching, so
// they can neither be linked nor take a link from another session, and from
// the checkpoints' candidate associations. A session any reading of which is marked is
// dropped whole. The book, when there is one, supplies the facts of sessions
// it holds.
func withoutGenerationRuns(found []sessions.Session, associations map[string][]string, book *digestBook) ([]sessions.Session, map[string][]string) {
	marked := map[string]bool{}
	for _, s := range found {
		if book.generationRun(s) {
			marked[s.ID] = true
		}
	}
	if len(marked) == 0 {
		return found, associations
	}
	kept := slices.DeleteFunc(slices.Clone(found), func(s sessions.Session) bool { return marked[s.ID] })
	pruned := make(map[string][]string, len(associations))
	for commit, ids := range associations {
		if ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return marked[id] }); len(ids) > 0 {
			pruned[commit] = ids
		}
	}
	return kept, pruned
}

// sessionEvidence projects one linked session tree into its bundle session.
// Prompts are the top-level session's human prompts; nested sessions' file
// touches count toward the root prompt that spawned them, at any depth, and
// command events are taken from the whole tree. The branch is the top-level
// session's own, as the hosted service records it: a branch seen elsewhere in
// the tree can belong to another repository. Touched paths resolve only
// inside roots, the clone's checkouts. ok is false for a graph without a
// top-level session.
func sessionEvidence(s sessions.Session, confidence float64, roots []string, knownPath func(string) bool, maxPrompts, maxCommandEvents int) (bundle.Session, bool) {
	return sessionEvidenceWith(s, confidence, roots, knownPath, maxPrompts, maxCommandEvents, evidenceHooks{})
}

// evidenceHooks let a caller see what sessionEvidence reads besides the
// graph.
type evidenceHooks struct {
	// resolver are options for the path resolver.
	resolver []sessioncorrelate.Option
	// threadName replaces codextranscript.ThreadName.
	threadName func(index, id string) (string, error)
}

// sessionEvidenceWith is sessionEvidence with hooks.
func sessionEvidenceWith(s sessions.Session, confidence float64, roots []string, knownPath func(string) bool, maxPrompts, maxCommandEvents int, hooks evidenceHooks) (bundle.Session, bool) {
	root := s.Root()
	if root == nil {
		if len(s.CreatedCommits) > 0 {
			return bundle.Session{RootSessionID: s.ID, Vendor: s.Vendor, Confidence: confidence}, true
		}
		return bundle.Session{}, false
	}
	graph := s.Graph
	item := bundle.Session{
		RootSessionID: s.ID, Vendor: s.Vendor, Outcome: string(root.Outcome),
		Models: models(graph), Confidence: confidence,
	}
	if root.Title != nil {
		item.Title = *root.Title
	}
	if root.GitBranch != nil {
		item.Branch = *root.GitBranch
	}
	if root.StartedAt != nil {
		started := *root.StartedAt
		item.StartedAt, item.HasStartedAt, item.StartedAtValue = &started, true, started
	}
	if root.EndedAt != nil {
		ended := *root.EndedAt
		item.EndedAt = &ended
	}
	item.Prompts = prompts(graph, root.ID, maxPrompts)
	if item.Title == "" {
		threadName := hooks.threadName
		if threadName == nil {
			threadName = codextranscript.ThreadName
		}
		item.Title = untitled(s, root.ID, item.Prompts, threadName)
	}
	resolver := sessioncorrelate.NewPathResolver(graph, s.Vendor, append([]sessioncorrelate.Option{sessioncorrelate.WithCloneRoots(roots...)}, hooks.resolver...)...)
	attachTouchedPaths(graph, resolver, item.Prompts)
	touched := bundle.KnownPaths(touchedPaths(graph, resolver)...)
	item.CommandEvents = commandEvents(graph, maxCommandEvents, func(path string) bool {
		return touched(path) || (knownPath != nil && knownPath(path))
	})
	return item, true
}

// maxUntitled bounds a title taken from a session's first prompt.
const maxUntitled = 120

// untitled names a session its agent gave no title, as the app's live
// sessions name it: Codex's thread name, from the index beside its rollouts,
// else the first line of its first prompt. threadName reads the index
// (codextranscript.ThreadName).
func untitled(s sessions.Session, rootID string, prompts []bundle.Prompt, threadName func(index, id string) (string, error)) string {
	if s.Vendor == string(vendors.Codex) && s.Graph != nil {
		if index := codextranscript.IndexPath(s.Path); index != "" {
			for _, id := range s.Graph.VendorIDs {
				if id.OurID != rootID || id.VendorIDKind != "thread_id" {
					continue
				}
				if name, err := threadName(index, id.VendorID); err == nil && strings.TrimSpace(name) != "" {
					return strings.TrimSpace(name)
				}
			}
		}
	}
	if len(prompts) == 0 {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(prompts[0].Text), "\n")
	return leadingChars(strings.TrimSpace(line), maxUntitled)
}

// models are the distinct models the tree's invocations name, sorted.
func models(graph *session.Graph) []string {
	var names []string
	for _, invocation := range graph.ModelInvocations {
		if invocation.Model != nil && *invocation.Model != "" && !slices.Contains(names, *invocation.Model) {
			names = append(names, *invocation.Model)
		}
	}
	slices.Sort(names)
	return names
}

// prompts are the top-level session's human prompts and slash commands with
// text, in order: the first, and the latest limit-1, each with the latest
// non-blank reply the model gave it. A limit of 0 or less keeps none.
func prompts(graph *session.Graph, rootID string, limit int) []bundle.Prompt {
	if limit <= 0 {
		return nil
	}
	var human []session.UserInput
	for _, input := range graph.UserInputs {
		if input.SessionID == rootID && input.Origin == session.OriginHuman &&
			(input.Kind == session.KindPrompt || input.Kind == session.KindSlashCommand) && strings.TrimSpace(input.Text) != "" {
			human = append(human, input)
		}
	}
	slices.SortStableFunc(human, func(a, b session.UserInput) int { return cmp.Compare(a.Ordinal, b.Ordinal) })
	var selected []bundle.Prompt
	for i, input := range human {
		if i != 0 && len(human)-i >= limit {
			continue
		}
		prompt := bundle.Prompt{
			Index: input.Ordinal, ID: input.ID,
			Text: leadingChars(input.Text, bundle.PromptScanChars), Reply: leadingChars(reply(graph, input.ID), bundle.PromptScanChars),
		}
		if input.TriggeredAt != nil {
			at := *input.TriggeredAt
			prompt.At = &at
		}
		selected = append(selected, prompt)
	}
	return selected
}

// reply is the latest non-blank assistant text attributed to the input.
func reply(graph *session.Graph, inputID string) string {
	var latest *session.AssistantMessage
	for i := range graph.AssistantMessages {
		message := &graph.AssistantMessages[i]
		if message.UserInputID != inputID || message.Text == nil || strings.TrimSpace(*message.Text) == "" {
			continue
		}
		if latest == nil || newerMessage(message, latest) {
			latest = message
		}
	}
	if latest == nil {
		return ""
	}
	return *latest.Text
}

// newerMessage orders messages by timestamp, an unknown one oldest, then id.
func newerMessage(a, b *session.AssistantMessage) bool {
	if c := compareTimes(a.Timestamp, b.Timestamp); c != 0 {
		return c > 0
	}
	return a.ID > b.ID
}

// attachTouchedPaths gives each prompt the distinct repository-relative paths
// read or edited under it, including by the sessions it spawned at any depth,
// sorted. An absolute path outside every root, and a relative one the
// resolver cannot place, is left out.
func attachTouchedPaths(graph *session.Graph, resolver *sessioncorrelate.PathResolver, prompts []bundle.Prompt) {
	if len(prompts) == 0 {
		return
	}
	byID := make(map[string]*bundle.Prompt, len(prompts))
	for i := range prompts {
		byID[prompts[i].ID] = &prompts[i]
	}
	owners := newPromptOwners(graph)
	touched := map[string]map[string]bool{}
	for _, touch := range graph.FileTouches {
		if touch.Kind != session.TouchRead && touch.Kind != session.TouchEdit {
			continue
		}
		owner, ok := owners.of(touch.UserInputID)
		if !ok || byID[owner] == nil {
			continue
		}
		path, ok := resolver.Touch(touch)
		if !ok {
			continue
		}
		if touched[owner] == nil {
			touched[owner] = map[string]bool{}
		}
		touched[owner][path] = true
	}
	for owner, paths := range touched {
		prompt := byID[owner]
		for path := range paths {
			prompt.TouchedPaths = append(prompt.TouchedPaths, path)
		}
		slices.Sort(prompt.TouchedPaths)
	}
}

// touchedPaths are the repository-relative paths read or edited anywhere in
// the tree.
func touchedPaths(graph *session.Graph, resolver *sessioncorrelate.PathResolver) []string {
	var paths []string
	for _, touch := range graph.FileTouches {
		if path, ok := resolver.Touch(touch); ok {
			paths = append(paths, path)
		}
	}
	return paths
}

// promptOwners finds the top-level input a user input works for: a top-level
// session's input owns itself, and a nested session's inputs belong to the
// input that owns the tool use which spawned it.
type promptOwners struct {
	inputs   map[string]session.UserInput
	sessions map[string]session.Session
	toolUses map[string]session.ToolUse
	owner    map[string]string
	resolved map[string]bool
}

func newPromptOwners(graph *session.Graph) *promptOwners {
	owners := &promptOwners{
		inputs: map[string]session.UserInput{}, sessions: map[string]session.Session{}, toolUses: map[string]session.ToolUse{},
		owner: map[string]string{}, resolved: map[string]bool{},
	}
	for _, input := range graph.UserInputs {
		owners.inputs[input.ID] = input
	}
	for _, s := range graph.Sessions {
		owners.sessions[s.ID] = s
	}
	for _, use := range graph.ToolUses {
		owners.toolUses[use.ID] = use
	}
	return owners
}

// of returns the top-level input that owns inputID, and false when the chain
// of spawns does not reach a top-level session.
func (o *promptOwners) of(inputID string) (string, bool) {
	input, ok := o.inputs[inputID]
	if !ok {
		return "", false
	}
	sessionOwner, ok := o.sessionOwner(input.SessionID, 0)
	if !ok {
		return "", false
	}
	if sessionOwner == "" {
		return input.ID, true
	}
	return sessionOwner, true
}

// sessionOwner is "" for a top-level session and the owning top-level input
// for a nested one. depth guards against a malformed cycle of spawns.
func (o *promptOwners) sessionOwner(sessionID string, depth int) (string, bool) {
	if o.resolved[sessionID] {
		owner, ok := o.owner[sessionID]
		return owner, ok
	}
	s, ok := o.sessions[sessionID]
	if !ok || depth > len(o.sessions) {
		return "", false
	}
	owner, found := "", true
	if !s.TopLevel() {
		spawn, known := o.toolUses[derefString(s.SpawnedByToolUseID)]
		if !known || spawn.SessionID != *s.ParentSessionID {
			found = false
		} else if parentOwner, ok := o.sessionOwner(*s.ParentSessionID, depth+1); !ok {
			found = false
		} else if parentOwner != "" {
			owner = parentOwner
		} else {
			owner = spawn.UserInputID
		}
	}
	o.resolved[sessionID] = true
	if found {
		o.owner[sessionID] = owner
	}
	return owner, found
}

// commandEvents are the tree's execute tool uses that carry a command line,
// paraphrased: the latest limit of them (all when limit is 0 or less), in
// time order, each with the outcome its tool result records ("unknown"
// without one).
func commandEvents(graph *session.Graph, limit int, knownPath func(string) bool) []bundle.CommandEvent {
	type call struct {
		use  session.ToolUse
		text string
	}
	var calls []call
	for _, use := range graph.ToolUses {
		if use.Verb != session.VerbExecute {
			continue
		}
		if text := bundle.CommandText(use.Input); text != "" {
			calls = append(calls, call{use: use, text: text})
		}
	}
	if limit > 0 && len(calls) > limit {
		// Newest first, an unknown time oldest, to pick the latest.
		slices.SortStableFunc(calls, func(a, b call) int {
			if c := compareTimes(b.use.Timestamp, a.use.Timestamp); c != 0 {
				return c
			}
			return strings.Compare(b.use.ID, a.use.ID)
		})
		calls = calls[:limit]
	}
	// Time order, an unknown time last.
	slices.SortStableFunc(calls, func(a, b call) int {
		if (a.use.Timestamp == nil) != (b.use.Timestamp == nil) {
			if a.use.Timestamp == nil {
				return 1
			}
			return -1
		}
		if a.use.Timestamp != nil {
			if c := a.use.Timestamp.Compare(*b.use.Timestamp); c != 0 {
				return c
			}
		}
		return strings.Compare(a.use.ID, b.use.ID)
	})
	statuses := map[string]session.ToolStatus{}
	for _, result := range graph.ToolResults {
		if _, seen := statuses[result.ToolUseID]; !seen {
			statuses[result.ToolUseID] = result.Status
		}
	}
	events := make([]bundle.CommandEvent, 0, len(calls))
	for _, c := range calls {
		event := bundle.CommandEvent{
			ID: c.use.ID, Outcome: bundle.CommandOutcome(string(statuses[c.use.ID])),
			Commands: bundle.ParseCommandParaphrase(c.text, knownPath),
		}
		if c.use.Timestamp != nil {
			at := *c.use.Timestamp
			event.Time = &at
		}
		events = append(events, event)
	}
	return events
}

// compareTimes orders two optional times, an unknown one before any known one.
func compareTimes(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Compare(*b)
}

// leadingChars is s cut to its first limit characters, as the hosted
// service's left(text, limit) cuts stored prompt and reply text.
func leadingChars(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
