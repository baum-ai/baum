package decisionlog

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/sessions"
	"github.com/baum-ai/baum/sessions/session"
)

// ScopePromptVersion names the published prompt that writes a session's scope.
const ScopePromptVersion = "session-scope-public-v1"

//go:embed prompts/session-scope-public-v1.txt
var scopePrompt string

// StageSessionScope is the ledger stage of a session scope call.
const StageSessionScope = "session_scope"

// scopeKinds are the kinds a session scope names, a review unit's.
var scopeKinds = []reviewgroups.Kind{reviewgroups.KindFeature, reviewgroups.KindFix, reviewgroups.KindRefactor,
	reviewgroups.KindChore, reviewgroups.KindInvestigation}

// Bounds of one session scope call.
const (
	// ScopeIdleAfter is how long a session must have been quiet before its
	// scope is extracted.
	ScopeIdleAfter = 30 * time.Minute
	// ScopeCallTimeout bounds the call: a review that waits on it is held
	// no longer.
	ScopeCallTimeout = 2 * time.Minute
	// maxScopeOutputTokens caps the reply, reasoning included.
	maxScopeOutputTokens = 4096
	// maxScopePromptRunes cuts each prompt, the first one more generously:
	// it usually states the task.
	maxScopeFirstPromptRunes = 4000
	maxScopePromptRunes      = 1200
	// maxScopePrompts is the most prompts sent: the first ones and the last
	// ones, the middle left out.
	maxScopePrompts = 24
	// maxScopeDecisions is the most decisions sent, the latest ones.
	maxScopeDecisions = 30
	// maxScopeTitleRunes and maxScopeIntentRunes bound a usable reply; a
	// title of other work is bounded as a title.
	maxScopeTitleRunes  = 80
	maxScopeIntentRunes = 300
	maxScopeOtherWork   = 5
)

// ReasonNoSignals is a session with neither prompts nor pull requests: there
// is nothing to name its goal from.
const ReasonNoSignals = "no_signals"

// ReasonNoWork is a session of one prompt that produced no pull request,
// linked commit or decision, such as a greeting or a quick question: it is
// no review unit's work.
const ReasonNoWork = "no_work"

const scopeSchema = `
CREATE TABLE IF NOT EXISTS session_scope(
  agent TEXT NOT NULL, session_id TEXT NOT NULL, repository TEXT NOT NULL DEFAULT '',
  fingerprint TEXT NOT NULL DEFAULT '', prompt TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', intent TEXT NOT NULL DEFAULT '', other_work TEXT NOT NULL DEFAULT '[]',
  created_pulls TEXT NOT NULL DEFAULT '[]', issue_keys TEXT, branches TEXT, active_at INTEGER, extracted_at INTEGER,
  tried_fingerprint TEXT NOT NULL DEFAULT '', skip_reason TEXT NOT NULL DEFAULT '', failures INTEGER NOT NULL DEFAULT 0, failed_at INTEGER,
  PRIMARY KEY(agent, session_id));`

// SessionScope is what one root session set out to do, as the session scope
// prompt read it from the session's signals (ScopeSignals).
type SessionScope struct {
	Agent      string            `json:"agent"`
	SessionID  string            `json:"session_id"`
	Repository string            `json:"repository"`
	Kind       reviewgroups.Kind `json:"kind"`
	Title      string            `json:"title"`
	Intent     string            `json:"intent"`
	// OtherWork names, in a few words each, work of the session unrelated to
	// its intent; empty when there is none. A unit of this session alone
	// is split when there is (the session scoper).
	OtherWork []string `json:"other_work"`
	// CreatedPullRequests are the numbers of the repository's pull requests
	// the session reported creating, read from its transcript when the scope
	// was extracted, for the session scoper.
	CreatedPullRequests []int `json:"created_pull_requests"`
	// IssueKeys are the signals' issue keys (ScopeSignals.IssueKeys) the
	// scope was extracted from, for the session scoper; nil for a scope
	// stored before they were kept, until the next extraction pass.
	IssueKeys []ScopeIssueKey `json:"issue_keys"`
	// Branches are the signals' branches (ScopeSignals.Branches), for the
	// session scoper to join a session to the unit of the pull request
	// opened from its branch; nil for a scope stored before they were kept,
	// until the next extraction pass.
	Branches []string `json:"branches"`
	// ActiveAt is when the session last prompted (the signals' latest
	// prompt time), zero when no prompt has a time.
	ActiveAt time.Time `json:"active_at"`
	// Fingerprint is the signals' fingerprint it was extracted from: a
	// session whose signals moved on keeps it until it is extracted again.
	Fingerprint string    `json:"fingerprint"`
	Prompt      string    `json:"prompt"`
	Model       string    `json:"model"`
	ExtractedAt time.Time `json:"extracted_at"`
}

// scopeRow is a session's session_scope row: its extraction, if any, and
// the latest fingerprint that gave none, with why.
type scopeRow struct {
	scope            *SessionScope
	triedFingerprint string
	skipReason       string
	failures         int
	failedAt         time.Time
}

// SessionScope returns the session's latest scope, nil when it was never
// extracted.
func (s *Store) SessionScope(ctx context.Context, agent, id string) (*SessionScope, error) {
	row, err := s.scopeRow(ctx, agent, id)
	return row.scope, err
}

func (s *Store) scopeRow(ctx context.Context, agent, id string) (scopeRow, error) {
	var row scopeRow
	scope := SessionScope{Agent: agent, SessionID: id}
	var extracted, failed sql.NullInt64
	var other, created string
	var keys, branches sql.NullString
	var active sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT repository, fingerprint, prompt, model, kind, title, intent, other_work, created_pulls, issue_keys, branches, active_at, extracted_at,
tried_fingerprint, skip_reason, failures, failed_at FROM session_scope WHERE agent=? AND session_id=?`, agent, id).
		Scan(&scope.Repository, &scope.Fingerprint, &scope.Prompt, &scope.Model, &scope.Kind, &scope.Title, &scope.Intent, &other, &created, &keys, &branches, &active, &extracted,
			&row.triedFingerprint, &row.skipReason, &row.failures, &failed)
	if errors.Is(err, sql.ErrNoRows) {
		return row, nil
	}
	if err != nil {
		return row, err
	}
	if err := errors.Join(json.Unmarshal([]byte(other), &scope.OtherWork), json.Unmarshal([]byte(created), &scope.CreatedPullRequests)); err != nil {
		return row, err
	}
	if keys.Valid {
		if err := json.Unmarshal([]byte(keys.String), &scope.IssueKeys); err != nil {
			return row, err
		}
	}
	if branches.Valid {
		if err := json.Unmarshal([]byte(branches.String), &scope.Branches); err != nil {
			return row, err
		}
	}
	if active.Valid && active.Int64 > 0 {
		scope.ActiveAt = time.UnixMilli(active.Int64).UTC()
	}
	if extracted.Valid {
		scope.ExtractedAt = time.UnixMilli(extracted.Int64).UTC()
		row.scope = &scope
	}
	if failed.Valid {
		row.failedAt = time.UnixMilli(failed.Int64)
	}
	return row, nil
}

// putScope stores the session's scope in place of the one before and
// forgets earlier skips and failures.
func (s *Store) putScope(ctx context.Context, scope SessionScope) error {
	if scope.OtherWork == nil {
		scope.OtherWork = []string{}
	}
	if scope.CreatedPullRequests == nil {
		scope.CreatedPullRequests = []int{}
	}
	other, err := json.Marshal(scope.OtherWork)
	if err != nil {
		return err
	}
	created, err := json.Marshal(scope.CreatedPullRequests)
	if err != nil {
		return err
	}
	keys, err := issueKeysJSON(scope.IssueKeys)
	if err != nil {
		return err
	}
	branches, err := branchesJSON(scope.Branches)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO session_scope(agent, session_id, repository, fingerprint, prompt, model, kind, title, intent, other_work, created_pulls, issue_keys, branches, active_at, extracted_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(agent, session_id) DO UPDATE SET repository=excluded.repository, fingerprint=excluded.fingerprint,
prompt=excluded.prompt, model=excluded.model, kind=excluded.kind, title=excluded.title, intent=excluded.intent, other_work=excluded.other_work,
created_pulls=excluded.created_pulls, issue_keys=excluded.issue_keys, branches=excluded.branches, active_at=excluded.active_at, extracted_at=excluded.extracted_at, tried_fingerprint='', skip_reason='', failures=0, failed_at=NULL`,
		scope.Agent, scope.SessionID, scope.Repository, scope.Fingerprint, scope.Prompt, scope.Model, scope.Kind, scope.Title, scope.Intent,
		string(other), string(created), keys, branches, unixMilli(scope.ActiveAt), scope.ExtractedAt.UnixMilli())
	return err
}

func issueKeysJSON(keys []ScopeIssueKey) (string, error) {
	if keys == nil {
		keys = []ScopeIssueKey{}
	}
	data, err := json.Marshal(keys)
	return string(data), err
}

func branchesJSON(branches []string) (string, error) {
	if branches == nil {
		branches = []string{}
	}
	data, err := json.Marshal(branches)
	return string(data), err
}

// unixMilli is t in milliseconds, 0 for the zero time.
func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// activeAt is the time of the signals' latest prompt, zero when none has one.
func activeAt(signals ScopeSignals) time.Time {
	var at time.Time
	for _, p := range signals.Prompts {
		if p.At != nil && p.At.After(at) {
			at = p.At.UTC()
		}
	}
	return at
}

// addScopeColumns adds session_scope.issue_keys, branches and active_at to
// a store created before they existed; its scopes get them on the next
// extraction pass.
func addScopeColumns(db *sql.DB) error {
	for column, kind := range map[string]string{"issue_keys": "TEXT", "branches": "TEXT", "active_at": "INTEGER"} {
		var found int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('session_scope') WHERE name=?`, column).Scan(&found); err != nil {
			return err
		}
		if found > 0 {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE session_scope ADD COLUMN ` + column + ` ` + kind); err != nil {
			return err
		}
	}
	return nil
}

// triedScope records that fingerprint gave no scope: skipped for reason, or,
// with no reason, a failed call, counted with the failures before it on the
// same fingerprint. The earlier scope stays.
func (s *Store) triedScope(ctx context.Context, agent, id, repository, fingerprint, reason string) error {
	var failedAt any
	if reason == "" {
		failedAt = s.now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO session_scope(agent, session_id, repository, tried_fingerprint, skip_reason, failures, failed_at)
VALUES (?1,?2,?3,?4,?5,?6,?7) ON CONFLICT(agent, session_id) DO UPDATE SET tried_fingerprint=?4, skip_reason=?5,
failures=CASE WHEN ?6=0 THEN 0 WHEN tried_fingerprint=?4 THEN failures+1 ELSE 1 END, failed_at=?7`,
		agent, id, repository, fingerprint, reason, boolInt(reason == ""), failedAt)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// scopeInput is the user message of a session scope call.
type scopeInput struct {
	Prompts        []string         `json:"prompts"`
	PromptsLeftOut int              `json:"prompts_left_out,omitempty"`
	Branches       []string         `json:"branches"`
	PullRequests   []scopeInputPull `json:"pull_requests"`
	// LinkedCommits is nil when the commits could not be read.
	LinkedCommits *int              `json:"linked_commits"`
	IssueKeys     []string          `json:"issue_keys"`
	Decisions     []scopeInputDec   `json:"decisions"`
	Missing       map[string]string `json:"missing,omitempty"`
}

type scopeInputPull struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Created bool   `json:"created"`
}

type scopeInputDec struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// scopeRequest is the model call that names the session's scope from its
// signals. The prompts, branches and pull request titles are redacted as
// capture redacts a transcript; the decisions were redacted before they were
// extracted.
func scopeRequest(ctx context.Context, redactor *bundle.Redactor, signals ScopeSignals) (decisions.ModelRequest, error) {
	input := scopeInput{Prompts: []string{}, Branches: []string{}, PullRequests: []scopeInputPull{}, IssueKeys: []string{},
		Decisions: []scopeInputDec{}, Missing: signals.Missing}
	var err error
	mask := func(s string) string {
		if err != nil {
			return ""
		}
		var masked string
		masked, _, err = redactor.RedactString(ctx, s)
		return masked
	}
	for _, b := range signals.Branches {
		input.Branches = append(input.Branches, mask(b))
	}
	prompts := signals.Prompts
	if len(prompts) > maxScopePrompts {
		// The first prompts state the task, the last ones where it ended.
		head := maxScopePrompts / 2
		input.PromptsLeftOut = len(prompts) - maxScopePrompts
		prompts = append(slices.Clone(prompts[:head]), prompts[len(prompts)-(maxScopePrompts-head):]...)
	}
	for i, p := range prompts {
		limit := maxScopePromptRunes
		if i == 0 {
			limit = maxScopeFirstPromptRunes
		}
		input.Prompts = append(input.Prompts, cut(mask(p.Text), limit))
	}
	for _, p := range signals.PullRequests {
		input.PullRequests = append(input.PullRequests, scopeInputPull{Number: p.Number, Title: mask(p.Title), Created: p.Created})
	}
	if err != nil {
		return decisions.ModelRequest{}, err
	}
	if signals.Commits != nil {
		input.LinkedCommits = new(len(signals.Commits))
	}
	for _, k := range signals.IssueKeys {
		input.IssueKeys = append(input.IssueKeys, k.Key)
	}
	decided := signals.Decisions
	if len(decided) > maxScopeDecisions {
		decided = decided[len(decided)-maxScopeDecisions:]
	}
	for _, d := range decided {
		input.Decisions = append(input.Decisions, scopeInputDec{Title: d.Title, Summary: cut(d.Summary, 400)})
	}
	user, err := json.Marshal(input)
	if err != nil {
		return decisions.ModelRequest{}, err
	}
	str := map[string]any{"type": "string"}
	return decisions.ModelRequest{
		System:     scopePrompt,
		User:       string(user),
		SchemaName: "session_scope",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"intent":     str,
				"title":      str,
				"kind":       map[string]any{"type": "string", "enum": scopeKinds},
				"other_work": map[string]any{"type": "array", "items": str},
			},
			"required":             []string{"intent", "title", "kind", "other_work"},
			"additionalProperties": false,
		},
		MaxOutputTokens: maxScopeOutputTokens,
	}, nil
}

// scopeReply is a usable reply, whitespace tidied and titles' trailing
// periods dropped.
type scopeReply struct {
	Intent    string            `json:"intent"`
	Title     string            `json:"title"`
	Kind      reviewgroups.Kind `json:"kind"`
	OtherWork []string          `json:"other_work"`
}

// parseScope reads the reply: a known kind, a nonempty title and intent
// within their bounds and at most maxScopeOtherWork titles of other work.
func parseScope(data []byte) (scopeReply, error) {
	var reply scopeReply
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reply); err != nil {
		return scopeReply{}, fmt.Errorf("session scope reply: %w", err)
	}
	title := func(s string) string { return strings.TrimRight(strings.Join(strings.Fields(s), " "), ".") }
	reply.Title = title(reply.Title)
	reply.Intent = strings.Join(strings.Fields(reply.Intent), " ")
	switch {
	case !slices.Contains(scopeKinds, reply.Kind):
		return scopeReply{}, fmt.Errorf("session scope reply: unknown kind %q", reply.Kind)
	case reply.Title == "" || utf8.RuneCountInString(reply.Title) > maxScopeTitleRunes:
		return scopeReply{}, errors.New("session scope reply: title empty or too long")
	case reply.Intent == "" || utf8.RuneCountInString(reply.Intent) > maxScopeIntentRunes:
		return scopeReply{}, errors.New("session scope reply: intent empty or too long")
	case len(reply.OtherWork) > maxScopeOtherWork:
		return scopeReply{}, errors.New("session scope reply: too much other work")
	}
	other := []string{}
	for _, work := range reply.OtherWork {
		if work = title(work); work == "" || utf8.RuneCountInString(work) > maxScopeTitleRunes {
			return scopeReply{}, errors.New("session scope reply: other work empty or too long")
		}
		other = append(other, work)
	}
	reply.OtherWork = other
	return reply, nil
}

// cut shortens s to at most n runes, marking a cut with an ellipsis.
func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

// Scopes extracts the scope of root sessions (README.md, "Session scope"):
// one short call per session with the data extraction backend and model,
// made again only once the session's signals changed. One extraction runs at
// a time.
type Scopes struct {
	Store    *Store
	Registry Registry
	// Config is the config file's; the preferences are layered on it.
	Config config.Config
	// Backends builds the backends; zero is generate.DefaultBackendsFor.
	Backends generate.Backends
	// Home holds the agents' session stores; empty is the user's home.
	Home string
	// CursorStore is Cursor's database; empty is its default.
	CursorStore string
	Log         *slog.Logger
	// Prices is nil for pricing.Active.
	Prices func() *pricing.List

	// locate is livesessions.LocateTree unless a test replaces it.
	locate func(home, cursorStore, agent, id, path string) (livesessions.Location, error)

	mu       sync.Mutex
	once     sync.Once
	redactor *bundle.Redactor
	initErr  error
}

// Extract extracts the session's scope when its signals changed since the
// last extraction. The report's outcome says what happened: OutcomeExtracted,
// OutcomeUnchanged (the stored scope, or the skip or failures recorded for
// these signals, stand), OutcomeDisabled, OutcomeSkipped with a reason,
// OutcomeThrottled (a recent failure), OutcomeFailed or OutcomeAbandoned. An error is a failed call or one the store or registry
// returned.
func (x *Scopes) Extract(ctx context.Context, t Target) (Report, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.extract(ctx, t)
}

// Ensure returns the session's scope for a review: the stored one, even when
// the session changed since (the idle run updates it), else one extracted
// now, within ScopeCallTimeout in all. While another extraction runs it does
// not wait: it returns none. It returns nil, with the reason in the report,
// when none can be made; the review goes on without it.
func (x *Scopes) Ensure(ctx context.Context, t Target) (*SessionScope, Report, error) {
	if scope, err := x.Store.SessionScope(ctx, t.Agent, t.ID); err != nil || scope != nil {
		return scope, Report{Outcome: OutcomeHit}, err
	}
	if !x.mu.TryLock() {
		return nil, Report{Outcome: OutcomeThrottled, Reason: "busy"}, nil
	}
	defer x.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, ScopeCallTimeout)
	defer cancel()
	report, err := x.extract(ctx, t)
	if err != nil {
		return nil, report, err
	}
	scope, err := x.Store.SessionScope(ctx, t.Agent, t.ID)
	return scope, report, err
}

func (x *Scopes) logger() *slog.Logger {
	return cmp.Or(x.Log, slog.Default())
}

// graph maps the session's transcript, subagents included; nil when it
// cannot be read or is too large.
func (x *Scopes) graph(t Target, path string) *session.Graph {
	locate := x.locate
	if locate == nil {
		locate = livesessions.LocateTree
	}
	loc, err := locate(sessionHome(x.Home), sessionCursorStore(x.CursorStore), t.Agent, t.ID, path)
	if err != nil {
		return nil
	}
	if size, err := loc.Size(); err != nil || size > MaxTranscriptBytes {
		return nil
	}
	graph, err := loc.Graph()
	if err != nil || graph == nil || !isSession(graph, t.ID) {
		return nil
	}
	return graph
}

func (x *Scopes) extract(ctx context.Context, t Target) (Report, error) {
	if err := x.ready(); err != nil {
		return Report{}, err
	}
	prefs, err := x.Registry.Preferences(ctx)
	if err != nil {
		return Report{}, err
	}
	head, found, err := x.Store.Session(ctx, t.Agent, t.ID)
	if err != nil {
		return Report{}, err
	}
	if t.Repository == "" && found {
		t.Repository = head.Repository
	}
	if t.Repository == "" {
		return Report{Outcome: OutcomeDisabled}, nil
	}
	settings, picked, err := x.Registry.RepositorySettings(ctx, t.Repository)
	if err != nil {
		return Report{}, err
	}
	if !picked || !settings.ScopeEnabled(prefs) {
		return Report{Outcome: OutcomeDisabled}, nil
	}

	// The hooks' path, else the one capture confirmed.
	path := t.Path
	if path == "" && found {
		path = head.Path
	}
	// A transcript that cannot be read, pruned or too large, leaves the
	// signals the store holds: its pull requests, commits and decisions.
	graph := x.graph(t, path)
	if graph != nil && sessions.IsGenerationRun(graph) {
		return Report{Outcome: OutcomeSkipped, Reason: ReasonGenerationRun}, nil
	}
	signals, err := x.Store.ScopeSignals(ctx, t.Agent, t.ID, t.Repository, graph)
	if err != nil {
		return Report{}, err
	}

	row, err := x.Store.scopeRow(ctx, t.Agent, t.ID)
	if err != nil {
		return Report{}, err
	}
	switch {
	case row.scope != nil && row.scope.Fingerprint == signals.Fingerprint:
		// A scope stored before its issue keys, branches and activity were
		// kept gets them now, without a call: the same fingerprint read the
		// same ones.
		if row.scope.IssueKeys == nil || row.scope.Branches == nil {
			keys, err := issueKeysJSON(signals.IssueKeys)
			branches, berr := branchesJSON(signals.Branches)
			if err = errors.Join(err, berr); err == nil {
				_, err = x.Store.db.ExecContext(ctx, `UPDATE session_scope SET issue_keys=?, branches=?, active_at=? WHERE agent=? AND session_id=?`, keys, branches, unixMilli(activeAt(signals)), t.Agent, t.ID)
			}
			return Report{Outcome: OutcomeUnchanged}, err
		}
		return Report{Outcome: OutcomeUnchanged}, nil
	case row.triedFingerprint == signals.Fingerprint && (row.skipReason != "" || row.failures >= MaxFailures):
		return Report{Outcome: OutcomeUnchanged, Reason: cmp.Or(row.skipReason, ReasonFailed)}, nil
	case row.triedFingerprint == signals.Fingerprint && x.Store.now().Sub(row.failedAt) < FailureDelay:
		return Report{Outcome: OutcomeThrottled, Reason: "failed_recently"}, nil
	}
	if reason := noScope(signals); reason != "" {
		return Report{Outcome: OutcomeSkipped, Reason: reason},
			x.Store.triedScope(ctx, t.Agent, t.ID, t.Repository, signals.Fingerprint, reason)
	}

	request, err := scopeRequest(ctx, x.redactor, signals)
	if err != nil {
		return Report{}, err
	}
	prices := pricing.Active()
	if x.Prices != nil {
		prices = x.Prices()
	}
	var reply scopeReply
	calls := caller{store: x.Store, config: x.Config, backends: x.Backends, prices: prices, redactor: x.redactor, log: x.logger(),
		prefs: prefs, timeout: ScopeCallTimeout, check: func(data []byte) error {
			var err error
			reply, err = parseScope(data)
			return err
		}}
	result, callErr := calls.complete(ctx, "", "", Attempt{Repository: t.Repository, Stage: StageSessionScope,
		Item: "session:" + t.Agent + ":" + t.ID, Mode: "scope"}, request)
	report := Report{Cost: result.Cost, Model: result.Model}
	switch {
	case result.Skip != "":
		// A missing backend is tried again on the next run.
		report.Outcome, report.Reason = OutcomeSkipped, result.Skip
		return report, callErr
	case callErr != nil && ctx.Err() != nil:
		report.Outcome, report.Reason = OutcomeAbandoned, "cancelled"
		return report, ctx.Err()
	case callErr != nil:
		report.Outcome, report.Reason = OutcomeFailed, failureReason(callErr)
		return report, errors.Join(fmt.Errorf("extracting the scope of %s session %s: %w", t.Agent, t.ID, callErr),
			x.Store.triedScope(context.WithoutCancel(ctx), t.Agent, t.ID, t.Repository, signals.Fingerprint, ""))
	}
	report.Outcome = OutcomeExtracted
	return report, x.Store.putScope(context.WithoutCancel(ctx), SessionScope{Agent: t.Agent, SessionID: t.ID, Repository: t.Repository,
		Kind: reply.Kind, Title: reply.Title, Intent: reply.Intent, OtherWork: reply.OtherWork, CreatedPullRequests: createdNumbers(signals),
		IssueKeys: signals.IssueKeys, Branches: signals.Branches, ActiveAt: activeAt(signals),
		Fingerprint: signals.Fingerprint, Prompt: ScopePromptVersion, Model: result.Model, ExtractedAt: x.Store.now().UTC().Truncate(time.Millisecond)})
}

// noScope is why a session gets no scope without a call: ReasonNoSignals or
// ReasonNoWork, else "". Decisions that were never read count as unknown,
// not as none.
func noScope(signals ScopeSignals) string {
	switch {
	case len(signals.Prompts) == 0 && len(signals.PullRequests) == 0:
		return ReasonNoSignals
	case len(signals.Prompts) <= 1 && len(signals.PullRequests) == 0 && len(signals.Commits) == 0 &&
		signals.Decisions != nil && len(signals.Decisions) == 0:
		return ReasonNoWork
	}
	return ""
}

// createdNumbers are the numbers of the pull requests of the session's
// repository that it created.
func createdNumbers(signals ScopeSignals) []int {
	numbers := []int{}
	for _, p := range signals.PullRequests {
		if p.Created && strings.EqualFold(p.Repository, signals.Repository) {
			numbers = append(numbers, p.Number)
		}
	}
	return numbers
}
