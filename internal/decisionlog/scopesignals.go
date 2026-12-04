package decisionlog

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/sessions/prompttext"
	"github.com/baum-ai/baum/sessions/session"
)

// The signals ScopeSignals.Missing names.
const (
	SignalPrompts      = "prompts"
	SignalBranches     = "branches"
	SignalCommits      = "commits"
	SignalPullRequests = "pull_requests"
	SignalDecisions    = "decisions"
)

// Why a signal is missing. A skipped decision capture gives its skip reason
// (ReasonTooLarge and the others) instead.
const (
	MissingTranscript  = "transcript_unavailable"
	MissingNotRecorded = "not_recorded"
	MissingNotLinked   = "not_linked"
	MissingNotCaptured = "not_captured"
)

// ScopeSignals is what one root session set out to do and what it produced,
// read without a model (README.md, "Session scope signals"). A signal that
// could not be read is nil and named in Missing; an empty one was read and
// holds nothing.
type ScopeSignals struct {
	Agent      string `json:"agent"`
	SessionID  string `json:"session_id"`
	Repository string `json:"repository"`
	// Prompts are the person's prompts to the root session in order: the
	// first prompt, then the steering ones.
	Prompts      []ScopePrompt   `json:"prompts"`
	IssueKeys    []ScopeIssueKey `json:"issue_keys"`
	Branches     []string        `json:"branches"`
	PullRequests []ScopePull     `json:"pull_requests"`
	Commits      []ScopeCommit   `json:"commits"`
	Decisions    []ScopeDecision `json:"decisions"`
	// Missing maps a signal (SignalPrompts and the others) to why it could not
	// be read.
	Missing map[string]string `json:"missing,omitempty"`
	// Fingerprint changes whenever any other field does.
	Fingerprint string `json:"fingerprint"`
}

// ScopePrompt is one prompt the person sent; a slash command reads as typed.
type ScopePrompt struct {
	Text string     `json:"text"`
	At   *time.Time `json:"at,omitempty"`
}

// ScopeIssueKey is an issue key (WID-123) and where it appeared: "prompt",
// "branch" or "pull_request".
type ScopeIssueKey struct {
	Key     string   `json:"key"`
	Sources []string `json:"sources"`
}

// ScopePull is a pull request the session created (a recorded `gh pr create`
// or create_pull_request call) or contributed linked commits to.
type ScopePull struct {
	Repository    string `json:"repository"`
	Number        int    `json:"number"`
	Title         string `json:"title,omitempty"`
	State         string `json:"state,omitempty"`
	HeadRef       string `json:"head_ref,omitempty"`
	Created       bool   `json:"created"`
	LinkedCommits int    `json:"linked_commits"`
}

// ScopeCommit is a commit linked to the session, as the feature log links it.
type ScopeCommit struct {
	SHA        string  `json:"sha"`
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
}

// ScopeDecision is one of the session's current decisions.
type ScopeDecision struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary"`
}

// ScopeSignals reads the signals of the root session agent/id in repository
// (owner/name). graph is the session's mapped tree, subagents included, or
// nil when its transcript cannot be read. Nothing is stored: called again
// after the session changed, it reads the change.
func (s *Store) ScopeSignals(ctx context.Context, agent, id, repository string, graph *session.Graph) (ScopeSignals, error) {
	out := ScopeSignals{Agent: agent, SessionID: id, Repository: repository, Missing: map[string]string{}}
	var created []ScopePull
	if graph == nil {
		out.Missing[SignalPrompts] = MissingTranscript
		out.Missing[SignalBranches] = MissingTranscript
	} else {
		out.Prompts = scopePrompts(graph)
		out.Branches = scopeBranches(graph)
		if len(out.Branches) == 0 {
			out.Branches = nil
			out.Missing[SignalBranches] = MissingNotRecorded
		} else {
			// The default branch says nothing of what the session set out to do.
			defaults, err := s.defaultBranches(ctx, repository)
			if err != nil {
				return ScopeSignals{}, err
			}
			out.Branches = slices.DeleteFunc(out.Branches, func(b string) bool { return slices.Contains(defaults, b) })
		}
		created = createdPulls(graph)
	}

	linked, err := s.linkedScope(ctx, &out)
	if err != nil {
		return ScopeSignals{}, err
	}
	// A list read from one source only is kept, and still marked missing
	// with why the other is unknown.
	switch {
	case graph == nil:
		out.Missing[SignalPullRequests] = MissingTranscript
	case !linked:
		out.Missing[SignalPullRequests] = MissingNotLinked
	}
	if graph != nil || linked {
		out.PullRequests = mergePulls(created, out.PullRequests)
		if err := s.describePulls(ctx, out.Repository, out.PullRequests); err != nil {
			return ScopeSignals{}, err
		}
	}

	if err := s.scopeDecisions(ctx, &out); err != nil {
		return ScopeSignals{}, err
	}
	prefixes, err := s.issuePrefixes(ctx, repository)
	if err != nil {
		return ScopeSignals{}, err
	}
	out.IssueKeys = scopeIssueKeys(out, prefixes)
	if len(out.Missing) == 0 {
		out.Missing = nil
	}
	// A pull request's state moving (merged, closed) is not a change of the
	// session's scope, so it does not move the fingerprint.
	hashed := out
	hashed.PullRequests = slices.Clone(out.PullRequests)
	for i := range hashed.PullRequests {
		hashed.PullRequests[i].State = ""
	}
	sum, err := json.Marshal(hashed)
	if err != nil {
		return ScopeSignals{}, err
	}
	hash := sha256.Sum256(sum)
	out.Fingerprint = hex.EncodeToString(hash[:])
	return out, nil
}

// pullLinkMethods leaves out the commit links that do not tie a session to
// the pull request holding the commit: a heuristic match on edited files or
// the commit a session started at, and a co-author trailer, which names an
// agent but no session (PRODUCT.md, "Attribution"). A recorded creation, an
// Entire checkpoint or a person's match does.
const pullLinkMethods = `method NOT IN ('files_overlap','start_commit','trailer')`

// linkedScope reads the session's linked commits and the pull requests they
// are in. It reports false, marking both missing, when the feature log never
// finished linking the repository's commits (activation alone is not enough:
// a first sync can stop before it links).
func (s *Store) linkedScope(ctx context.Context, out *ScopeSignals) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM pull_sync WHERE repository=? AND relinked_at IS NOT NULL`, out.Repository).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		out.Missing[SignalCommits] = MissingNotLinked
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out.Commits, err = collect(func(rows *sql.Rows) (c ScopeCommit, err error) {
		return c, rows.Scan(&c.SHA, &c.Method, &c.Confidence)
	})(s.db.QueryContext(ctx, `SELECT sha, method, confidence FROM session_commit
WHERE repository=? AND agent=? AND session_id=? ORDER BY sha`, out.Repository, out.Agent, out.SessionID))
	if err != nil {
		return false, err
	}
	out.PullRequests, err = collect(func(rows *sql.Rows) (p ScopePull, err error) {
		p.Repository = out.Repository
		return p, rows.Scan(&p.Number, &p.LinkedCommits)
	})(s.db.QueryContext(ctx, `SELECT pc.number, COUNT(DISTINCT pc.sha) FROM session_commit sc
JOIN pull_commit pc ON pc.repository=sc.repository AND pc.sha=sc.sha
WHERE sc.repository=? AND sc.agent=? AND sc.session_id=? AND sc.`+pullLinkMethods+` GROUP BY pc.number ORDER BY pc.number`, out.Repository, out.Agent, out.SessionID))
	if out.Commits == nil {
		out.Commits = []ScopeCommit{}
	}
	return true, err
}

// describePulls fills in the title, state and head branch of the pull
// requests of repository the feature log listed.
func (s *Store) describePulls(ctx context.Context, repository string, pulls []ScopePull) error {
	for i := range pulls {
		if !strings.EqualFold(pulls[i].Repository, repository) {
			continue
		}
		pulls[i].Repository = repository
		err := s.db.QueryRowContext(ctx, `SELECT title, state, head_ref FROM pull_request WHERE repository=? AND number=?`,
			pulls[i].Repository, pulls[i].Number).Scan(&pulls[i].Title, &pulls[i].State, &pulls[i].HeadRef)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}

// defaultBranches is the repository's default branch as its pull requests
// name it, else main and master.
func (s *Store) defaultBranches(ctx context.Context, repository string) ([]string, error) {
	var branch string
	err := s.db.QueryRowContext(ctx, `SELECT default_branch FROM pull_request WHERE repository=? AND default_branch!=''
ORDER BY updated_at DESC LIMIT 1`, repository).Scan(&branch)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{"main", "master"}, nil
	}
	return []string{branch}, err
}

// issuePrefixes are the issue key prefixes (WID of WID-12) the repository's
// recent pull requests' branches open with, as Linear names them. Titles are
// left out: they name DNS-01 or ISO-8601 as readily as issues.
func (s *Store) issuePrefixes(ctx context.Context, repository string) ([]string, error) {
	// The feature log's spelling of the repository, read from its small sync
	// table, lets the query use pull_request's key.
	var stored string
	err := s.db.QueryRowContext(ctx, `SELECT repository FROM pull_sync WHERE repository=? COLLATE NOCASE LIMIT 1`, repository).Scan(&stored)
	switch {
	case err == nil:
		repository = stored
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	var prefixes []string
	rows, err := s.db.QueryContext(ctx, `SELECT head_ref FROM pull_request WHERE repository=? ORDER BY updated_at DESC LIMIT 500`, repository)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var head string
		if err := rows.Scan(&head); err != nil {
			return nil, err
		}
		for _, ref := range bundle.ExtractReferences(bundle.BranchKeyText(head), "") {
			if prefix := keyPrefix(ref.Value); ref.Kind == bundle.ReferenceIssueKey && !slices.Contains(prefixes, prefix) {
				prefixes = append(prefixes, prefix)
			}
		}
	}
	return prefixes, rows.Err()
}

func keyPrefix(key string) string {
	prefix, _, _ := strings.Cut(key, "-")
	return prefix
}

// scopeDecisions reads the session's current decisions, missing when no
// capture extracted the session.
func (s *Store) scopeDecisions(ctx context.Context, out *ScopeSignals) error {
	var reason string
	var extracted sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT skip_reason, extracted_at FROM capture_session WHERE agent=? AND session_id=?`,
		out.Agent, out.SessionID).Scan(&reason, &extracted)
	if errors.Is(err, sql.ErrNoRows) {
		out.Missing[SignalDecisions] = MissingNotCaptured
		return nil
	}
	if err != nil {
		return err
	}
	if !extracted.Valid {
		out.Missing[SignalDecisions] = cmp.Or(reason, MissingNotCaptured)
		return nil
	}
	// A capture skipped since the last extraction leaves those decisions,
	// which may miss the session's latest turns.
	if reason != "" {
		out.Missing[SignalDecisions] = reason
	}
	current, err := s.Current(ctx, SessionKey{Agent: out.Agent, ID: out.SessionID})
	if err != nil {
		return err
	}
	out.Decisions = make([]ScopeDecision, 0, len(current))
	for _, d := range current {
		out.Decisions = append(out.Decisions, ScopeDecision{ID: d.ID, Title: d.Title, Summary: d.Summary})
	}
	return nil
}

// scopePrompts are the root session's prompts from its person, in order, as
// decision capture reads them (decisions.HumanText): no compaction summaries,
// notifications or bash-mode input, and no other agents' messages either.
// Subagent prompts are the agent's.
func scopePrompts(g *session.Graph) []ScopePrompt {
	prompts := []ScopePrompt{}
	root := g.Root()
	if root == nil {
		return prompts
	}
	for _, in := range g.UserInputs {
		if in.SessionID != root.ID || (in.Kind != session.KindPrompt && in.Kind != session.KindSlashCommand) {
			continue
		}
		// Another agent's message reaches Claude Code under its user's name;
		// nobody typed it.
		if text := decisions.HumanText(in); text != "" && !prompttext.FromAgent(in.Text) {
			prompts = append(prompts, ScopePrompt{Text: text, At: in.TriggeredAt})
		}
	}
	return prompts
}

// scopeBranches are the branches the root session and its subagents
// recorded working on, in the order first recorded.
func scopeBranches(g *session.Graph) []string {
	var branches []string
	add := func(b string) {
		if b = strings.TrimSpace(b); b != "" && b != "HEAD" && !slices.Contains(branches, b) {
			branches = append(branches, b)
		}
	}
	for _, s := range g.Sessions {
		if s.GitBranch != nil {
			add(*s.GitBranch)
		}
	}
	attrs := slices.Clone(g.Attributes)
	slices.SortStableFunc(attrs, func(a, b session.SessionAttribute) int { return a.ValidFrom.Compare(b.ValidFrom) })
	for _, a := range attrs {
		if a.Key != "gitBranch" && a.Key != "git.branch" {
			continue
		}
		var b string
		if json.Unmarshal(a.Value, &b) == nil {
			add(b)
		}
	}
	return branches
}

var (
	pullURL = regexp.MustCompile(`https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/(\d+)`)
	// prCreate is `pr create` after a command word, for a call that is no
	// shell script.
	prCreate = regexp.MustCompile(`\S\s+pr\s+create\b`)
	// failedExit is a non-zero exit status in a shell result, as Codex and
	// Cursor report it, or gh's refusal to open a second pull request for a
	// branch.
	failedExit = regexp.MustCompile(`(?i)process exited with code -?[1-9]|exit[_ ]?code\\?"?\s*[:=]\s*-?[1-9]|pull request for branch .* already exists`)
)

// createdPulls are the pull requests a successful `gh pr create` command or
// create_pull_request tool call in the tree reported creating. Codex leaves
// a call's status unknown, so only a call recorded as failed, or whose
// result reports a non-zero exit, is left out. A Codex command that yielded
// while it ran is read through the polls of its process that follow it.
func createdPulls(g *session.Graph) []ScopePull {
	results := make(map[string]session.ToolResult, len(g.ToolResults))
	for _, r := range g.ToolResults {
		results[r.ToolUseID] = r
	}
	var pulls []ScopePull
	for i, use := range g.ToolUses {
		creates := strings.Contains(strings.ToLower(use.Name), "create_pull_request") ||
			(use.Verb == session.VerbExecute && createsPull(use.Input))
		result, ok := results[use.ID]
		if !creates || !ok || (result.Status != session.StatusOK && result.Status != session.StatusUnknown) {
			continue
		}
		output := toolOutput(result)
		if m := runningProcess.FindStringSubmatch(output); m != nil && !pullURL.MatchString(output) {
			output += polledOutput(g, results, i, m[1]+m[2])
		}
		if failedExit.MatchString(output) {
			continue
		}
		for _, m := range pullURL.FindAllStringSubmatch(output, -1) {
			number, _ := strconv.Atoi(m[2])
			pulls = mergePulls(pulls, []ScopePull{{Repository: m[1], Number: number, Created: true}})
		}
	}
	return pulls
}

// createsPull reports whether a shell call runs `gh pr create`: a command
// whose program is gh (by any path) or a variable naming it ($GH), with the
// words pr create after it. Text that only mentions it (a quoted argument, a
// heredoc) is no command. Codex code-mode programs come with their commands
// extracted (traceprocessing.NormalizeCodexExecInput), parsed alike; the text
// is matched only when no command could be read or it does not parse.
func createsPull(input json.RawMessage) bool {
	command := bundle.CommandText(input)
	if command == "" {
		return prCreate.Match(input)
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return prCreate.MatchString(command)
	}
	found := false
	syntax.Walk(file, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok && !found && len(call.Args) >= 3 {
			found = ghProgram(call.Args[0]) && call.Args[1].Lit() == "pr" && call.Args[2].Lit() == "create"
		}
		return !found
	})
	return found
}

// ghProgram reports whether word runs gh: gh by any path, a path under a
// variable ($S/bin/gh), or a parameter expansion, quoted or not.
func ghProgram(word *syntax.Word) bool {
	if lit := word.Lit(); lit != "" {
		return path.Base(lit) == "gh"
	}
	parts := word.Parts
	if len(parts) == 1 {
		if quoted, ok := parts[0].(*syntax.DblQuoted); ok {
			parts = quoted.Parts
		}
	}
	switch last := parts[len(parts)-1].(type) {
	case *syntax.Lit:
		return len(parts) > 1 && strings.HasSuffix(last.Value, "/gh")
	case *syntax.ParamExp:
		return len(parts) == 1
	}
	return false
}

func toolOutput(r session.ToolResult) string {
	if r.OutputText != nil {
		return *r.OutputText
	}
	return string(r.Output)
}

// runningProcess is the id of a process a Codex command left running when
// it yielded, which later write_stdin and wait calls poll.
var runningProcess = regexp.MustCompile(`"session_id"\s*:\s*(\d+)|session ID (\d+)`)

// polledOutput is the output of the polls of process id in the same session
// after the call at index i, up to the one that found it exited.
func polledOutput(g *session.Graph, results map[string]session.ToolResult, i int, id string) string {
	var out strings.Builder
	for _, use := range g.ToolUses[i+1:] {
		name := strings.ToLower(use.Name)
		if use.SessionID != g.ToolUses[i].SessionID || (name != "write_stdin" && name != "wait") {
			continue
		}
		var shape struct {
			SessionID json.Number `json:"session_id"`
		}
		if json.Unmarshal(use.Input, &shape) != nil || shape.SessionID.String() != id {
			continue
		}
		text := toolOutput(results[use.ID])
		out.WriteString("\n" + text)
		if strings.Contains(text, "Process exited with code") {
			break
		}
	}
	return out.String()
}

// mergePulls joins two lists of pull requests, one entry per pull request.
func mergePulls(a, b []ScopePull) []ScopePull {
	out := slices.Clone(a)
	for _, p := range b {
		i := slices.IndexFunc(out, func(q ScopePull) bool {
			return q.Number == p.Number && strings.EqualFold(q.Repository, p.Repository)
		})
		if i < 0 {
			out = append(out, p)
			continue
		}
		out[i].Created = out[i].Created || p.Created
		out[i].LinkedCommits += p.LinkedCommits
	}
	slices.SortFunc(out, func(x, y ScopePull) int {
		if c := strings.Compare(strings.ToLower(x.Repository), strings.ToLower(y.Repository)); c != 0 {
			return c
		}
		return x.Number - y.Number
	})
	if out == nil {
		out = []ScopePull{}
	}
	return out
}

// scopeIssueKeys are the issue keys in the prompts, the branches and the
// pull requests' titles and branches, in the order first seen. Prompts and
// titles name many things shaped like keys (UTF-8, SHA-256, GPT-6, DNS-01),
// so a key read only from them is kept when the session's branches or its
// pull requests' branches, or prefixes, the repository's, use its prefix.
func scopeIssueKeys(sig ScopeSignals, prefixes []string) []ScopeIssueKey {
	keys := []ScopeIssueKey{}
	// branched are the keys a branch names.
	branched := map[string]bool{}
	add := func(text, source string, branch bool) {
		for _, ref := range bundle.ExtractReferences(text, source) {
			if ref.Kind != bundle.ReferenceIssueKey {
				continue
			}
			i := slices.IndexFunc(keys, func(k ScopeIssueKey) bool { return k.Key == ref.Value })
			if i < 0 {
				keys = append(keys, ScopeIssueKey{Key: ref.Value})
				i = len(keys) - 1
			}
			if !slices.Contains(keys[i].Sources, source) {
				keys[i].Sources = append(keys[i].Sources, source)
			}
			branched[ref.Value] = branched[ref.Value] || branch
		}
	}
	for _, p := range sig.Prompts {
		add(p.Text, "prompt", false)
	}
	for _, b := range sig.Branches {
		add(bundle.BranchKeyText(b), "branch", true)
	}
	for _, p := range sig.PullRequests {
		add(p.Title, "pull_request", false)
		add(bundle.BranchKeyText(p.HeadRef), "pull_request", true)
	}
	known := slices.Clone(prefixes)
	for key := range branched {
		if branched[key] {
			known = append(known, keyPrefix(key))
		}
	}
	return slices.DeleteFunc(keys, func(k ScopeIssueKey) bool {
		return !slices.Contains(known, keyPrefix(k.Key))
	})
}
