package livesessions

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/baum-ai/baum/sessions/codextranscript"
	"github.com/baum-ai/baum/sessions/collector/model"
	"github.com/baum-ai/baum/sessions/cursortranscript"
	"github.com/baum-ai/baum/sessions/vendors"
)

// Bounds on what is read of a session to describe it. A session is looked at
// no more than once per TitleRecheckEvery, or WorkingRecheckEvery while it
// works, so the app follows what it says within a couple of seconds
// (CursorTitleRecheckEvery for Cursor, whose database is one large file it
// writes all the time), and its files are read again only when they changed. Claude Code and Codex append
// to their transcripts, so each read starts where the last one stopped, at
// most scanPass bytes at a time; until a long transcript is caught up, its
// last titleTail bytes, where Claude Code rewrites the title as the session
// goes, name it.
const (
	TitleRecheckEvery       = 5 * time.Second
	WorkingRecheckEvery     = time.Second
	CursorTitleRecheckEvery = 30 * time.Second
	maxTitle                = 120
	maxExcerpt              = 240
	maxSummary              = 32 << 10
	titleTail               = 256 << 10
	scanPass                = 16 << 20
	// maxLine is the longest transcript line looked into: a longer one is a
	// pasted file or a tool's output. A compaction summary can be long.
	maxLine = 256 << 10
)

// Listed is a session as the list serves it: the tracker's Session, the title
// its agent gave it and, after a compaction, what the summary says it is
// about.
type Listed struct {
	Session
	// Title is the session's name as its agent shows it: Claude Code's title
	// (the one the user set, else the one it generated), Codex's thread
	// name, Cursor's conversation name; else the session's first prompt.
	// One line, masked as transcripts are. Empty only when the agent's
	// files cannot be read.
	Title string `json:"title,omitempty"`
	// Summary is the opening of the session's latest compaction summary (its
	// first section), one line, masked; absent until the agent compacted the
	// session. The transcript route serves the whole summary.
	Summary string `json:"summary,omitempty"`
	// Activity is what the transcript says the session is doing: its latest
	// tool calls, how many files it wrote and its latest message (see
	// Activity). Absent for Cursor sessions and until a transcript has a tool
	// call or assistant text.
	Activity *Activity `json:"activity,omitempty"`
	// Endable is whether the app may end the session (end.go): it waits on
	// its user or went quiet, and baum can stop its agent.
	Endable bool `json:"endable,omitempty"`
	// EndBlocked is why a session that waits is not endable, where the app
	// can say so: EndBlockedRunningCommand. Absent otherwise.
	EndBlocked string `json:"end_blocked,omitempty"`
	// Messageable is whether the app may send the session a message
	// (message.go): it waits at its prompt, and baum can reach its agent.
	Messageable bool `json:"messageable,omitempty"`
	// Focus is how precisely the focus route can bring the session forward:
	// "session" for its own tab, pane or conversation, "window" for the
	// window or application it runs in. Absent when it cannot, as for a
	// session that ended or whose hooks did not say where it runs.
	Focus string `json:"focus,omitempty"`
}

// described is what was last read of a session.
type described struct {
	// mu is held while the session's files are read.
	mu      sync.Mutex
	checked time.Time
	version string
	// title, excerpt and summary are as served: masked and cut.
	title, excerpt, summary string
	activity                *Activity
	// endedReads counts the reads that caught up with the files while the
	// session was ended. After endedSettled of them it is not read again: the
	// second one sees what the agent wrote just after the session ended.
	endedReads int
	// endedAt is the end those reads belong to; zero while not ended.
	endedAt time.Time
	// found is the file a lookup by id found, so the store is searched once.
	found string
	scan  scanState
}

// endedAt is when the session ended, zero while it has not.
func endedAt(s Session) time.Time {
	if s.State != StateEnded {
		return time.Time{}
	}
	if s.EndedAt.IsZero() {
		// Ended with no time recorded: one end that never changes.
		return time.Unix(1, 0)
	}
	return s.EndedAt
}

// endedSettled is how many reads of an ended session, each after its recheck
// interval, describe makes before it stops looking.
const endedSettled = 2

// noteEndedRead counts a read that caught up with the files of an ended session.
func (e *described) noteEndedRead(ended bool) {
	if ended {
		e.endedReads++
	} else {
		e.endedReads = 0
	}
}

// scanState is how far a transcript has been read, and what was found.
type scanState struct {
	path   string
	offset int64
	// custom and generated are Claude Code's titles; prompt is the first one
	// typed; summary is the latest compaction summary, raw.
	custom, generated, prompt, summary string
	// act is what the transcript's assistant lines did, kept across passes.
	act activityScan
	// pendingTools tracks Antigravity's positional tool calls across lines.
	pendingTools []string
}

// claudeTranscriptByID is the transcript of Claude Code session id in the
// project folders under root, for a session whose hooks' path is not known.
// The caller checks it is inside the store, as for any path.
func claudeTranscriptByID(root, id string) (string, bool) {
	if !safeID.MatchString(id) {
		return "", false
	}
	matches, _ := filepath.Glob(filepath.Join(root, "*", id+".jsonl"))
	if len(matches) == 0 {
		return "", false
	}
	return matches[0], true
}

// safeID is a session id that can name a file: Claude Code and Codex ids are
// UUIDs.
var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Watch calls notify, until ctx ends, when what the list serves changed with
// no hook event to say so: agents report few events during a turn, so a
// running session's steps, files and message, and a silent session settling
// (settle), are only in its transcript. The list is built every
// WorkingRecheckEvery, which reads a working session's files when they grew
// (only what they appended) and the others' no more often than describe
// allows.
//
// It looks every WorkingRecheckEvery only while a session is running, and
// every QuietRecheckEvery otherwise. Tracker changes wake it to shorten the
// wait when a session resumes, without postponing an already scheduled read.
func (t *Transcripts) Watch(ctx context.Context, notify func()) {
	t.Tracker.init()
	var last []byte
	t.moved(&last)
	every := t.recheckEvery()
	next := time.Now().Add(every)
	timer := time.NewTimer(every)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.Tracker.watch:
			if every := t.recheckEvery(); every < time.Until(next) {
				next = time.Now().Add(every)
				timer.Reset(every)
			}
		case <-timer.C:
			if t.moved(&last) {
				notify()
			}
			every := t.recheckEvery()
			next = time.Now().Add(every)
			timer.Reset(every)
		}
	}
}

// QuietRecheckEvery is how often Watch looks while no session is running;
// hook events wake it when a session starts or resumes.
const QuietRecheckEvery = 15 * time.Second

// recheckEvery is how long Watch waits before its next look.
func (t *Transcripts) recheckEvery() time.Duration {
	for _, s := range t.Tracker.Sessions() {
		if s.State == StateRunning {
			return WorkingRecheckEvery
		}
	}
	return QuietRecheckEvery
}

// moved reports whether the list differs from last, which it then holds. The
// first look only records it.
func (t *Transcripts) moved(last *[]byte) bool {
	now, err := json.Marshal(t.listed())
	if err != nil {
		return false
	}
	changed := *last != nil && !bytes.Equal(now, *last)
	*last = now
	return changed
}

// empty reports whether a Claude Code, Codex or OpenCode session never had a
// conversation: no title (which falls back to the first prompt) and no
// activity. It is one opened and left, or used only to resume another, and
// is not listed. A Cursor session's title comes from elsewhere and it has no
// activity, so it is always listed.
func empty(agent, title string, activity *Activity) bool {
	return (agent == AgentClaudeCode || agent == AgentCodex || agent == AgentOpenCode || agent == AgentAntigravity) && title == "" && activity == nil
}

// listed is the tracker's sessions with their titles and summaries.
func (t *Transcripts) listed() []Listed {
	sessions := t.Tracker.Sessions()
	out := make([]Listed, 0, len(sessions))
	keep := make(map[key]bool, len(sessions))
	checks := t.endChecks()
	for _, s := range sessions {
		_, path, _ := t.Tracker.Lookup(s.Agent, s.ID)
		k := key{s.Agent, s.ID}
		keep[k] = true
		// A session neither ended nor waiting on its user is working, or went
		// silent and may be (settle).
		working := s.State != StateEnded && s.WaitingReason == ""
		title, excerpt, _, activity := t.describe(k, path, working, endedAt(s))
		if empty(s.Agent, title, activity) {
			continue
		}
		if at, ok := interruptedWait(s, activity); ok && t.Tracker.Interrupted(s.Agent, s.ID, at) {
			s.LastActivityAt, s.LastEvent = at, EventStop
			s.WaitingReason, s.WaitingSince, s.WaitingMessage = WaitTurnFinished, at, ""
		}
		l := Listed{Session: settle(s, activity), Title: title, Summary: excerpt, Activity: activity}
		refusal := t.endRefusal(l.Session, checks)
		l.Endable, l.Messageable = refusal == nil, t.messageable(l.Session)
		if errors.Is(refusal, ErrRunningCommand) {
			l.EndBlocked = EndBlockedRunningCommand
		}
		if t.Focus != nil {
			if terminal, _ := t.Tracker.Terminal(s.Agent, s.ID); terminal != nil {
				l.Focus = t.Focus.Predict(s.Agent, terminal)
			}
		}
		// The panel runs its sessions: the app opens them there, and offers
		// none of the actions it has for the person's own. A finished turn
		// waits on the panel, not on the person, so nothing counts it as
		// waiting for them (Sessions, the sidebar, the tray, a PR's dot).
		if l.Origin == OriginPanel {
			l.Endable, l.EndBlocked, l.Messageable, l.Focus = false, "", false, ""
			l.WaitingReason, l.WaitingSince, l.WaitingMessage = "", time.Time{}, ""
		}
		out = append(out, l)
	}
	t.mu.Lock()
	for k := range t.described {
		if !keep[k] {
			delete(t.described, k)
		}
	}
	t.mu.Unlock()
	return out
}

// describe is the session's title, the opening of its compaction summary, the
// whole summary and its activity, read again when its files changed and it was last looked
// at long enough ago. A failed read keeps what was read before and is tried
// again by the next request, since a transcript can be named before it is
// written.
func (t *Transcripts) describe(k key, path string, working bool, endedAt time.Time) (title, excerpt, summary string, activity *Activity) {
	t.mu.Lock()
	if t.described == nil {
		t.described = map[key]*described{}
	}
	e := t.described[k]
	if e == nil {
		e = &described{}
		t.described[k] = e
	}
	t.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	// A session that came back and ended again has a new end: it is settled
	// afresh, whether or not describe saw it running meanwhile.
	if !endedAt.Equal(e.endedAt) {
		e.endedAt, e.endedReads = endedAt, 0
	}
	ended := !endedAt.IsZero()
	if ended && e.endedReads >= endedSettled {
		// The session ended and was read to its end twice afterwards: nothing
		// writes to it any more, so it is not looked at again for as long as
		// it stays listed. A session that comes back is not ended, and is
		// described as before.
		return e.title, e.excerpt, e.summary, e.activity
	}
	every := TitleRecheckEvery
	switch {
	case k.agent == AgentCursor:
		every = CursorTitleRecheckEvery
	case working:
		every = WorkingRecheckEvery
	}
	now := t.now()
	if !e.checked.IsZero() && now.Sub(e.checked) < every {
		return e.title, e.excerpt, e.summary, e.activity
	}
	src, err := t.describeFiles(k, cmp.Or(path, e.found))
	if err != nil {
		return e.title, e.excerpt, e.summary, e.activity
	}
	loc := Location{ID: k.id, files: src.files(), store: src.store, appDir: src.appDir, recordOnly: true}
	switch k.agent {
	case AgentOpenCode:
		loc.Vendor = vendors.OpenCode
	case AgentAntigravity:
		loc.Vendor = vendors.Antigravity
	}
	version, err := loc.Version()
	if err != nil {
		return e.title, e.excerpt, e.summary, e.activity
	}
	if version == e.version {
		// e.version is only held once a read caught up with the files.
		e.noteEndedRead(ended)
		e.checked = now
		return e.title, e.excerpt, e.summary, e.activity
	}
	if err := src.read(k.id, &e.scan); err != nil {
		t.logger().Debug("live session title not read", "agent", k.agent, "error", err)
		return e.title, e.excerpt, e.summary, e.activity
	}
	// A compressed rollout is read whole in one pass and never grows, so a
	// read of it is caught up even when its size was an estimate or its last
	// line ended without a newline.
	caught := e.scan.offset >= src.size || codextranscript.Compressed(src.transcript)
	if !caught && k.agent == AgentClaudeCode {
		// Not caught up: the tail names the session meanwhile.
		var tail scanState
		_ = readClaude(src.transcript, max(0, src.size-titleTail), src.size, &tail)
		title = cmp.Or(tail.custom, tail.generated)
	}
	title = cmp.Or(title, e.scan.custom, e.scan.generated, src.name, e.scan.prompt)
	body := summaryBody(e.scan.summary)
	e.title = t.Tracker.oneLine(title, maxTitle)
	e.excerpt = t.Tracker.oneLine(summaryOpening(body), maxExcerpt)
	e.summary = t.block(body, maxSummary)
	e.activity = t.activity(&e.scan.act, t.Tracker.workdir(k.agent, k.id))
	e.found = src.found
	if caught {
		e.version = version
	}
	e.noteEndedRead(caught && ended)
	e.checked = now
	return e.title, e.excerpt, e.summary, e.activity
}

// block is text an agent wrote, kept as lines: format characters dropped,
// other control characters but newlines and tabs made spaces, masked, then
// cut to limit bytes.
func (t *Transcripts) block(text string, limit int) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.Is(unicode.Cf, r):
			return -1
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, "�"))
	text = strings.TrimSpace(text)
	if text != "" && t.Tracker.Mask != nil {
		text = t.Tracker.Mask(text)
	}
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// summaryBody is a compaction summary without what Claude Code wraps it in:
// from the line after "Summary:" up to its closing instructions.
func summaryBody(text string) string {
	if _, after, ok := strings.Cut(text, "\nSummary:\n"); ok {
		text = after
	}
	if before, _, ok := strings.Cut(text, "\nIf you need specific details from before compaction"); ok {
		text = before
	}
	return strings.TrimSpace(text)
}

// numbered is a top-level section heading of a summary, such as
// "2. Key Technical Concepts:" or "1. **Primary Request and Intent** - …".
var numbered = regexp.MustCompile(`^\d+\.\s`)

// Markdown left out of a one-line excerpt: emphasis, code marks and heading
// marks; a link keeps its text.
var (
	emphasis = regexp.MustCompile("\\*\\*|__|`")
	heading  = regexp.MustCompile(`^#{1,6}\s+`)
	link     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
)

// summaryOpening is what a summary opens with, as plain text: its first
// numbered section (the request Claude Code's summaries open with) without
// the section's name; without numbered sections, the whole summary, less
// headings of a word or three such as "Goal".
func summaryOpening(body string) string {
	lines := strings.Split(body, "\n")
	first := slices.IndexFunc(lines, func(line string) bool { return numbered.MatchString(line) })
	var out []string
	if first >= 0 {
		// The section's name ends at its colon or dash; anything after it on
		// the same line is the section's first words.
		label := plain(numbered.ReplaceAllString(lines[first], ""))
		end, width := -1, 0
		for _, sep := range []string{":", " - ", " — "} {
			if i := strings.Index(label, sep); i >= 0 && (end < 0 || i < end) {
				end, width = i, len(sep)
			}
		}
		switch {
		case end >= 0 && end <= 60:
			label = label[end+width:]
		case end < 0 && len(label) <= 60:
			// The line is the section's name alone.
			label = ""
		}
		out = append(out, label)
		for _, line := range lines[first+1:] {
			if numbered.MatchString(line) {
				break
			}
			out = append(out, plain(line))
		}
	} else {
		for _, line := range lines {
			if heading.MatchString(line) && len(strings.Fields(line)) <= 4 {
				continue
			}
			out = append(out, plain(line))
		}
	}
	return strings.Join(out, " ")
}

// plain is a line of markdown as plain text.
func plain(line string) string {
	line = heading.ReplaceAllString(strings.TrimSpace(line), "")
	line = link.ReplaceAllString(line, "$1")
	line = emphasis.ReplaceAllString(line, "")
	return strings.TrimLeft(line, "-*•> ")
}

// describeSource is where a session is described from.
type describeSource struct {
	agent string
	// transcript is the session's transcript file and size its size; index
	// is Codex's thread names; store is Cursor's database.
	transcript, index, store string
	size                     int64
	// found is a transcript found by the session's id; name is a title
	// read outside the transcript (Codex's thread name, Cursor's name, Antigravity's summary title).
	found, name string
	// appDir is Antigravity's surface directory holding conversation_summaries.db.
	appDir string
}

// files are the source's files, whose sizes and times say when it changed;
// Cursor's database is the location's store.
func (s describeSource) files() model.Files {
	var out model.Files
	for _, path := range []string{s.transcript, s.index} {
		if path != "" {
			out = append(out, model.SessionFile{Path: path})
		}
	}
	return out
}

// describeFiles finds the files the session is described from, inside the
// agent's own store as its transcript is (see Transcripts.locate). A session
// the hooks named no transcript for, such as an ended one read back after a
// restart, is looked up by its id.
func (t *Transcripts) describeFiles(k key, path string) (describeSource, error) {
	home := t.home()
	src := describeSource{agent: k.agent}
	switch k.agent {
	case AgentClaudeCode:
		main, _, found, err := claudeTranscript(home, k.id, path)
		if err != nil {
			return src, err
		}
		src.transcript, src.found = main, found
	case AgentCodex:
		main, codexHome, found, err := codexRollout(home, k.id, path)
		if err != nil {
			return src, err
		}
		src.transcript, src.found = main, found
		// The thread names of the home the rollout is in.
		if index, err := inStore(codexHome, filepath.Join(codexHome, "session_index.jsonl"), func(name string) bool {
			return name == "session_index.jsonl"
		}); err == nil {
			src.index = index
		}
	case AgentCursor:
		store := cmp.Or(t.CursorStore, cursortranscript.DefaultStorePath())
		resolved, err := filepath.EvalSymlinks(store)
		if err != nil {
			return src, err
		}
		src.store = resolved
	case AgentOpenCode:
		store, found := findOpenCodeStore(path, k.id)
		if !found {
			return src, errors.New("no OpenCode session")
		}
		src.store, src.found = store, store
	case AgentAntigravity:
		main, appDir, found, err := antigravityTranscript(home, k.id, path)
		if err != nil {
			return src, err
		}
		src.transcript, src.appDir, src.found = main, appDir, found
	default:
		return src, fmt.Errorf("sessions of %s are not described", k.agent)
	}
	if src.transcript != "" {
		info, err := os.Stat(src.transcript)
		if err != nil {
			return src, err
		}
		src.size = codextranscript.DecodedSize(src.transcript, info)
	}
	return src, nil
}

// read reads what is new of the session into scan: the transcript from where
// the last read stopped (from the start when it is another file or shrank),
// and the names kept outside it.
func (s *describeSource) read(id string, scan *scanState) error {
	compressed := codextranscript.Compressed(s.transcript)
	if s.transcript != "" && (compressed || scan.path != s.transcript || s.size < scan.offset) {
		*scan = scanState{path: s.transcript}
	}
	switch s.agent {
	case AgentClaudeCode:
		return readClaude(s.transcript, scan.offset, min(s.size, scan.offset+scanPass), scan)
	case AgentCodex:
		if s.index != "" {
			if name, err := codextranscript.ThreadName(s.index, id); err == nil {
				s.name = name
			}
		}
		if compressed {
			// A compressed rollout never grows and is decompressed from its
			// start wherever a read begins, so it is read whole, to its end:
			// its size may be an estimate.
			return readCodex(s.transcript, 0, math.MaxInt64, scan)
		}
		return readCodex(s.transcript, scan.offset, min(s.size, scan.offset+scanPass), scan)
	case AgentCursor:
		store, err := cursortranscript.Open(s.store)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		// Only the conversation's own record is read: building its tree
		// would load every bubble of it and index the whole database.
		name, err := store.Name(id)
		if err != nil {
			return errors.New("no conversation")
		}
		s.name = name
		return nil
	case AgentOpenCode:
		return readOpenCode(s.store, id, scan)
	case AgentAntigravity:
		if s.appDir != "" {
			if name := antigravityTitle(s.appDir, id); name != "" {
				s.name = name
			}
		}
		return readAntigravity(s.transcript, scan.offset, min(s.size, scan.offset+scanPass), scan)
	}
	return fmt.Errorf("sessions of %s are not described", s.agent)
}

// readClaude reads a Claude Code transcript's whole lines from from to to:
// the titles it sets (custom-title, the user's; ai-title, its own), the first
// prompt typed, the latest compaction summary and what its assistant lines
// did (tool calls, files written, latest text). scan.offset moves past the
// last whole line read.
func readClaude(path string, from, to int64, scan *scanState) error {
	return eachLine(path, from, to, scan, func(line []byte, whole bool) {
		// A tool's result can be past maxLine; its id opens the line.
		if bytes.Contains(line, []byte(`"type":"user"`)) {
			if bytes.Contains(line, []byte(`"tool_result"`)) {
				scan.act.answered(line)
				if whole && bytes.Contains(line, []byte(`"answers"`)) {
					// The user's answers to the agent's question.
					scan.act.said(claudeAnswers(line))
				}
			} else if whole && bytes.Contains(line, []byte(`"from":"baum"`)) {
				// A message the app sent through the session's inbox: a
				// meta line from a peer, which the user wrote all the same.
				if text, ok := fromApp(line); ok {
					scan.act.prompted(text, true)
				}
			} else if whole {
				if text, ok := claudeText(line, false); ok {
					// Commands and their output come wrapped in tags, and an
					// interruption is noted as a user line; neither was typed.
					interrupted := strings.HasPrefix(text, "[Request interrupted")
					typed := !strings.HasPrefix(text, "<") && !interrupted
					scan.act.prompted(text, typed)
					if at, ok := claudeTime(line); interrupted && ok {
						scan.act.interrupted = at
					}
				}
			}
		}
		if bytes.Contains(line, []byte(`"queued_command"`)) {
			// A message the user sent while the agent worked; one with an
			// image is past maxLine, its text first.
			scan.act.said(claudeQueued(line, whole))
		}
		if !whole {
			return
		}
		switch {
		case mayHaveActivity(line):
			scan.act.claudeActivity(line)
		case bytes.Contains(line, []byte(`"type":"custom-title"`)):
			var v struct {
				CustomTitle string `json:"customTitle"`
			}
			if json.Unmarshal(line, &v) == nil && strings.TrimSpace(v.CustomTitle) != "" {
				scan.custom = v.CustomTitle
			}
		case bytes.Contains(line, []byte(`"type":"ai-title"`)):
			var v struct {
				AITitle string `json:"aiTitle"`
			}
			if json.Unmarshal(line, &v) == nil && strings.TrimSpace(v.AITitle) != "" {
				scan.generated = v.AITitle
			}
		case bytes.Contains(line, []byte(`"isCompactSummary":true`)):
			if text, ok := claudeText(line, true); ok {
				scan.summary = text
			}
		case scan.prompt == "" && bytes.Contains(line, []byte(`"type":"user"`)):
			if text, ok := claudeText(line, false); ok && !strings.HasPrefix(text, "<") {
				// Commands and their output come wrapped in tags, such as
				// <command-name>.
				scan.prompt = text
			}
		}
	})
}

// fromApp is the text of a Claude Code user line that is a message the app
// sent (ClaudeInbox): a meta line from the peer "baum", whose text follows
// the framing the app added, up to the note on peer messages Claude Code adds
// after it.
func fromApp(line []byte) (string, bool) {
	var v struct {
		Type   string `json:"type"`
		Origin struct {
			Kind string `json:"kind"`
			From string `json:"from"`
		} `json:"origin"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &v) != nil || v.Type != "user" || v.Origin.Kind != "peer" || v.Origin.From != "baum" {
		return "", false
	}
	var text string
	if json.Unmarshal(v.Message.Content, &text) != nil {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(v.Message.Content, &blocks) != nil {
			return "", false
		}
		for _, b := range blocks {
			if b.Type == "text" {
				text += b.Text
			}
		}
	}
	_, text, ok := strings.Cut(text, fromBaum)
	if !ok {
		return "", false
	}
	if i := strings.LastIndex(text, claudePeerNote); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}

// claudeAnswers is what the user answered the agent's question
// (AskUserQuestion) in a tool result line, each question's answer, joined.
func claudeAnswers(line []byte) string {
	var v struct {
		ToolUseResult struct {
			Answers map[string]string `json:"answers"`
		} `json:"toolUseResult"`
	}
	if json.Unmarshal(line, &v) != nil || len(v.ToolUseResult.Answers) == 0 {
		return ""
	}
	answers := slices.Sorted(maps.Values(v.ToolUseResult.Answers))
	return strings.Join(answers, " · ")
}

// claudeQueued is the text of a message the user sent while the agent
// worked, a queued_command attachment: a string or text blocks. Of a line
// cut at maxLine, it is the first text, which comes before any image.
func claudeQueued(line []byte, whole bool) string {
	if !whole {
		src := string(line)
		if text := jsStringAfter(src, `"queued_command","prompt":`); text != "" {
			return text
		}
		return jsStringAfter(src, `"type":"text","text":`)
	}
	var v struct {
		Type       string `json:"type"`
		Attachment struct {
			Type   string          `json:"type"`
			Prompt json.RawMessage `json:"prompt"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &v) != nil || v.Type != "attachment" || v.Attachment.Type != "queued_command" {
		return ""
	}
	var text string
	if json.Unmarshal(v.Attachment.Prompt, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(v.Attachment.Prompt, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// claudePeerNote opens what Claude Code adds after a peer's message, telling
// its model where it came from.
const claudePeerNote = "\n\nThis came from another Claude session"

// claudeTime is when a Claude Code transcript line was written.
func claudeTime(line []byte) (time.Time, bool) {
	var v struct {
		Timestamp string `json:"timestamp"`
	}
	if json.Unmarshal(line, &v) != nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, v.Timestamp)
	return at.UTC(), err == nil
}

// claudeText is the text of a Claude Code user line: a compaction summary
// with summary, else one the user typed, not a meta line or a tool result.
func claudeText(line []byte, summary bool) (string, bool) {
	var v struct {
		Type             string `json:"type"`
		IsMeta           bool   `json:"isMeta"`
		IsCompactSummary bool   `json:"isCompactSummary"`
		Message          struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &v) != nil || v.Type != "user" || v.IsMeta || v.IsCompactSummary != summary {
		return "", false
	}
	var text string
	if json.Unmarshal(v.Message.Content, &text) != nil {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(v.Message.Content, &blocks) != nil {
			return "", false
		}
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		}
		text = strings.Join(parts, "\n")
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}

// readCodex reads a Codex rollout's whole lines from from to to: the first
// message the user typed, what its response items did and the latest compaction that kept its summary as
// text (a compaction done by the server keeps it encrypted).
func readCodex(path string, from, to int64, scan *scanState) error {
	return eachLine(path, from, to, scan, func(line []byte, whole bool) {
		switch {
		case bytes.Contains(line, []byte(`"type":"compacted"`)):
			// The history it replaced follows the message, often past maxLine.
			if message := codexCompaction(line); strings.TrimSpace(message) != "" {
				scan.summary = message
			}
		case bytes.Contains(line, []byte(`"type":"response_item"`)) && bytes.Contains(line, []byte(`_output"`)):
			// A tool's output can be past maxLine; its call_id opens the line.
			scan.act.answered(line)
		case whole && bytes.Contains(line, []byte(`"type":"response_item"`)):
			scan.act.codexActivity(line)
		case whole && bytes.Contains(line, []byte(`"user_message"`)):
			var v struct {
				Type    string `json:"type"`
				Payload struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &v) == nil && v.Type == "event_msg" && v.Payload.Type == "user_message" {
				codexTyped(scan, v.Payload.Message)
			}
		case whole && bytes.Contains(line, []byte(`"UserMessage"`)):
			// Codex 0.165 records what the user typed as a completed
			// UserMessage item instead.
			var v struct {
				Type    string `json:"type"`
				Payload struct {
					Type string `json:"type"`
					Item struct {
						Type    string `json:"type"`
						Content []struct {
							Type string `json:"type"`
							Text string `json:"text"`
						} `json:"content"`
					} `json:"item"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &v) != nil || v.Type != "event_msg" || v.Payload.Type != "item_completed" || v.Payload.Item.Type != "UserMessage" {
				return
			}
			var parts []string
			for _, c := range v.Payload.Item.Content {
				if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
					parts = append(parts, c.Text)
				}
			}
			codexTyped(scan, strings.Join(parts, "\n"))
		}
	})
}

// codexTyped records a message the user typed in a Codex session: its first
// is the prompt a title falls back to, its latest the activity's.
func codexTyped(scan *scanState, text string) {
	// The app framed its messages to Codex as to Claude Code once.
	text = strings.TrimSpace(strings.TrimPrefix(text, fromBaum))
	if text == "" {
		return
	}
	if scan.prompt == "" {
		scan.prompt = text
	}
	scan.act.prompted(text, true)
}

// codexCompaction is the message of a Codex compacted line, read from the
// start of the line, which may be cut: payload.message, when it comes before
// the cut.
func codexCompaction(line []byte) string {
	d := json.NewDecoder(bytes.NewReader(line))
	depth := 0
	inPayload := false
	for {
		token, err := d.Token()
		if err != nil {
			return ""
		}
		switch v := token.(type) {
		case json.Delim:
			if v == '{' || v == '[' {
				depth++
			} else {
				depth--
				if inPayload && depth < 2 {
					return ""
				}
			}
		case string:
			switch {
			case depth == 1 && v == "payload":
				inPayload = true
			case depth == 2 && inPayload && v == "message":
				var message string
				if d.Decode(&message) != nil {
					return ""
				}
				return message
			case depth == 2 && inPayload:
				// Another field's value: skip it whole.
				var skip json.RawMessage
				if d.Decode(&skip) != nil {
					return ""
				}
			}
		}
	}
}

// eachLine calls fn with each whole line of the file between from and to,
// without its newline, and moves scan.offset past the last whole line. A line
// longer than maxLine is passed as its first maxLine bytes, with whole false.
// A line cut by to, or still being written, is read again next time.
func eachLine(path string, from, to int64, scan *scanState, fn func(line []byte, whole bool)) error {
	var src io.Reader
	if codextranscript.Compressed(path) {
		if from >= to {
			scan.offset = from
			return nil
		}
		rc, err := openTranscript(path)
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		if n, err := io.CopyN(io.Discard, rc, from); n < from || err != nil {
			scan.offset = from
			return nil
		}
		src = io.LimitReader(rc, to-from)
	} else {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		src = io.NewSectionReader(f, from, to-from)
	}
	r := bufio.NewReaderSize(src, maxLine)
	offset := from
	for {
		line, err := r.ReadSlice('\n')
		var first []byte
		n := int64(len(line))
		if errors.Is(err, bufio.ErrBufferFull) {
			first = append([]byte(nil), line...)
		}
		for errors.Is(err, bufio.ErrBufferFull) {
			line, err = r.ReadSlice('\n')
			n += int64(len(line))
		}
		if err != nil {
			// The rest has no newline yet.
			break
		}
		offset += n
		if first != nil {
			fn(first, false)
		} else {
			fn(bytes.TrimRight(line, "\r\n"), true)
		}
	}
	scan.offset = offset
	return nil
}
