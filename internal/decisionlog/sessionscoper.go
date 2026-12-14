package decisionlog

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// SessionScoperName names the session scoper on the units it makes.
const SessionScoperName = "session"

// UnitPromptVersion names the published prompt that writes a unit of several
// sessions, or of one session with other work.
const UnitPromptVersion = "session-unit-public-v1"

//go:embed prompts/session-unit-public-v1.txt
var unitPrompt string

// StageSessionUnit is the ledger stage of a unit call.
const StageSessionUnit = "session_unit"

// Bounds of the session scoper.
const (
	// maxUnitSessions and reviewgroups.MaxUnitPullRequests, of open pull
	// requests, stop pull requests joining sessions into a unit past this
	// size; a pull request shared by units that stay apart is in each. A
	// unit of one session's work that would hold more open pull requests is
	// cut into parts (cutDraft).
	maxUnitSessions = 8
	// maxUnitReplyUnits is the most units one call may split work into.
	maxUnitReplyUnits   = 8
	maxUnitOutputTokens = 4096
)

// The methods a session scoper member records.
const (
	// MethodRootSession is a root session whose work the unit is.
	MethodRootSession = "root_session"
	// MethodUnitCall is a session the unit call placed in one of the units
	// it split the session's work into.
	MethodUnitCall = "unit_call"
	// MethodPullCreated is a pull request a member session opened.
	MethodPullCreated = "pr_created"
	// MethodSessionNamed is a Linear issue a member session's prompts,
	// branches or pull requests name (ScopeSignals.IssueKeys).
	MethodSessionNamed = "session_named"
)

const unitCallSchema = `
CREATE TABLE IF NOT EXISTS session_unit_call(
  repository TEXT NOT NULL, input TEXT NOT NULL, reply TEXT NOT NULL, used_at INTEGER NOT NULL,
  failures INTEGER NOT NULL DEFAULT 0, failed_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(repository, input));`

// errUnitBackoff is a unit call not made because the same input failed
// recently or too often, or because session scope is off.
var errUnitBackoff = errors.New("the unit call failed for these members; waiting")

// SessionScoper is the session scoper of review units (README.md, "Session
// scoper"): root sessions and the pull requests they opened or made commits
// in form a unit, named by the sessions' scopes or one unit call.
type SessionScoper struct {
	// Scopes supplies the store, the gate and the model calls.
	Scopes *Scopes
	Units  *reviewgroups.Store
	// Filter, when set, limits the scoper to the sessions it accepts, such
	// as one labelled case's in an evaluation.
	Filter func(agent, id string) bool

	mu sync.Mutex
}

// Name is the scoper's name on its units.
func (x *SessionScoper) Name() string { return SessionScoperName }

// Run scopes the repository's units and saves them, one run at a time. While
// the repository's session scope is off (Extract session goals, or its
// decisions), the units come from the scopes already extracted and the unit
// replies already made, without a model call, so turning its Agent sessions
// level off and on again brings them back. A repository not picked is left
// as it is.
func (x *SessionScoper) Run(ctx context.Context, repository string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	on, picked, err := x.Scopes.enabled(ctx, repository)
	if err != nil || !picked {
		return err
	}
	started := x.Scopes.Store.now().UnixMilli()
	current, err := x.Units.Units(ctx, repository, SessionScoperName)
	if err != nil {
		return err
	}
	units, err := x.scope(ctx, repository, current, on)
	if err != nil {
		return err
	}
	_, err = x.Units.ReplaceUnits(ctx, repository, SessionScoperName, units)
	if err != nil {
		return err
	}
	// Replies no unit asked for again are of member sets that moved on.
	_, err = x.Scopes.Store.db.ExecContext(ctx, `DELETE FROM session_unit_call WHERE repository=? AND used_at<?`, strings.ToLower(repository), started)
	return err
}

// EnsureUnits readies the units of a pull request's linked root sessions for
// its review: a session whose scope was never extracted gets one now
// (EnsureScopes), and when any has a scope, the repository's units are
// scoped again, so a pull request linked to a session after its scope was
// extracted (its commits re-linked) joins its unit. Stored scopes and
// unchanged units cost no model call. It never fails: what it cannot do it
// logs, and the review reads the units as they are.
func (x *SessionScoper) EnsureUnits(ctx context.Context, repository string, sessions []Target) {
	if !x.EnsureScopes(ctx, repository, sessions) {
		return
	}
	if err := x.Run(ctx, repository); err != nil {
		x.Scopes.logger().Warn("review units for a review not scoped", "repository", repository, "error", err)
	}
}

// EnsureScopes extracts the scope of each of sessions never scoped
// (Scopes.Ensure) and reports whether any has a scope, so its units are
// worth scoping again. What fails it logs.
func (x *SessionScoper) EnsureScopes(ctx context.Context, repository string, sessions []Target) bool {
	scoped := false
	for _, t := range sessions {
		t.Repository = repository
		_, report, err := x.Scopes.Ensure(ctx, t)
		if err != nil {
			x.Scopes.logger().Warn("session scope for a review not extracted", "agent", t.Agent, "session", t.ID, "error", err)
			continue
		}
		scoped = scoped || report.Outcome == OutcomeExtracted || report.Outcome == OutcomeHit
	}
	return scoped
}

// sameUnits reports whether a and b, as the store reads them, hold the same
// units with the same text and members.
func sameUnits(a, b []reviewgroups.Unit) bool {
	if len(a) != len(b) {
		return false
	}
	byID := make(map[string]reviewgroups.Unit, len(a))
	for _, u := range a {
		byID[u.ID] = u
	}
	for _, u := range b {
		v, ok := byID[u.ID]
		if !ok || u.Kind != v.Kind || u.Title != v.Title || u.Intent != v.Intent ||
			!slices.Equal(u.Reasons, v.Reasons) || !slices.Equal(u.Members, v.Members) {
			return false
		}
	}
	return true
}

// Scope returns the repository's units from the root sessions whose scope was
// extracted, keeping the IDs of current units they go on, else of removed
// ones they bring back.
func (x *SessionScoper) Scope(ctx context.Context, repository string, current []reviewgroups.Unit) ([]reviewgroups.Unit, error) {
	return x.scope(ctx, repository, current, true)
}

// scope is Scope; without calls, a component that needs a unit call takes
// an earlier reply to the same input, else its leading session's scope.
func (x *SessionScoper) scope(ctx context.Context, repository string, current []reviewgroups.Unit, calls bool) ([]reviewgroups.Unit, error) {
	sessions, err := x.Scopes.Store.unitSessions(ctx, repository)
	if err != nil {
		return nil, err
	}
	if x.Filter != nil {
		sessions = slices.DeleteFunc(sessions, func(s unitSession) bool { return !x.Filter(s.scope.Agent, s.scope.SessionID) })
	}
	var removed []reviewgroups.Unit
	if x.Units != nil {
		if removed, err = x.Units.RemovedUnits(ctx, repository, SessionScoperName); err != nil {
			return nil, err
		}
	}
	return x.units(ctx, repository, sessions, current, removed, calls)
}

// unitSession is a root session with an extracted scope and the pull
// requests it joins a unit through.
type unitSession struct {
	scope SessionScope
	pulls []unitPull
}

// unitPull is a pull request a session opened (Created) or made Commits of,
// linked with Method and Confidence. Done: it merged or closed (Merged: it
// merged); one the repository's pull requests do not list counts as open.
// Head is its head branch.
type unitPull struct {
	Number     int
	Title      string
	Head       string
	Done       bool
	Merged     bool
	Created    bool
	Commits    int
	Method     string
	Confidence float64
}

func (s unitSession) pull(number int) (unitPull, bool) {
	i := slices.IndexFunc(s.pulls, func(p unitPull) bool { return p.Number == number })
	if i < 0 {
		return unitPull{}, false
	}
	return s.pulls[i], true
}

// name is how reasons name the session: its scope's title, as the unit's
// member list does, else the start of its ID.
func (s unitSession) name() string {
	if s.scope.Title != "" {
		return "“" + s.scope.Title + "”"
	}
	return s.scope.SessionID[:min(8, len(s.scope.SessionID))]
}

// unitSessions reads the root sessions of repository whose scope was
// extracted, oldest extraction first, with the pull requests they opened
// (from the scope) or hold commits linked to them by more than a heuristic.
func (s *Store) unitSessions(ctx context.Context, repository string) ([]unitSession, error) {
	keys, err := collect(func(rows *sql.Rows) (k SessionKey, err error) {
		return k, rows.Scan(&k.Agent, &k.ID)
	})(s.db.QueryContext(ctx, `SELECT agent, session_id FROM session_scope WHERE repository=? COLLATE NOCASE AND extracted_at IS NOT NULL
ORDER BY extracted_at, agent, session_id`, repository))
	if err != nil {
		return nil, err
	}
	type linked struct {
		key SessionKey
		unitPull
	}
	links, err := collect(func(rows *sql.Rows) (l linked, err error) {
		return l, rows.Scan(&l.key.Agent, &l.key.ID, &l.Number, &l.Commits, &l.Confidence, &l.Method)
	})(s.db.QueryContext(ctx, `SELECT sc.agent, sc.session_id, pc.number, COUNT(DISTINCT pc.sha), MAX(sc.confidence), sc.method
FROM session_commit sc JOIN pull_commit pc INDEXED BY pull_commit_sha ON pc.repository=sc.repository AND pc.sha=sc.sha
WHERE sc.repository=? COLLATE NOCASE AND sc.`+pullLinkMethods+` GROUP BY sc.agent, sc.session_id, pc.number`, repository))
	if err != nil {
		return nil, err
	}
	// One read of the titles, head branches and states: the spelling of the
	// repository may differ, so no key finds them.
	titles, heads := map[int]string{}, map[int]string{}
	done, merged := map[int]bool{}, map[int]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT number, title, head_ref, state<>'open', merged_at IS NOT NULL FROM pull_request WHERE repository=? COLLATE NOCASE`, repository)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var number int
		var title, head string
		var closed, wasMerged bool
		if err := rows.Scan(&number, &title, &head, &closed, &wasMerged); err != nil {
			_ = rows.Close()
			return nil, err
		}
		titles[number], heads[number], done[number], merged[number] = title, head, closed, wasMerged
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := make([]unitSession, 0, len(keys))
	for _, k := range keys {
		row, err := s.scopeRow(ctx, k.Agent, k.ID)
		if err != nil {
			return nil, err
		}
		if row.scope == nil {
			continue
		}
		u := unitSession{scope: *row.scope}
		for _, n := range row.scope.CreatedPullRequests {
			u.pulls = append(u.pulls, unitPull{Number: n, Created: true, Method: MethodPullCreated, Confidence: 1})
		}
		for _, l := range links {
			if l.key != k {
				continue
			}
			if i := slices.IndexFunc(u.pulls, func(p unitPull) bool { return p.Number == l.Number }); i >= 0 {
				u.pulls[i].Commits = l.Commits
				continue
			}
			u.pulls = append(u.pulls, l.unitPull)
		}
		slices.SortFunc(u.pulls, func(a, b unitPull) int { return a.Number - b.Number })
		for i := range u.pulls {
			n := u.pulls[i].Number
			u.pulls[i].Title, u.pulls[i].Head, u.pulls[i].Done, u.pulls[i].Merged = titles[n], heads[n], done[n], merged[n]
		}
		out = append(out, u)
	}
	return out, nil
}

// components groups sessions joined through the pull requests they share,
// in the order of their first session. A session with no pull request joins
// the group whose open pull request is opened from its branch, unless other
// groups' pull requests, or sessions with pull requests, are on that branch
// too, as on a
// long-lived one (the default branch is none of a session's). A join that
// would pass maxUnitSessions, or reviewgroups.MaxUnitPullRequests open pull
// requests, is not made: done ones are context and count toward neither.
func components(sessions []unitSession) [][]int {
	root := make([]int, len(sessions))
	members := make([][]int, len(sessions))
	// pulls are each root's open pull requests.
	pulls := make([]map[int]bool, len(sessions))
	byPull := map[int][]int{}
	for i, s := range sessions {
		root[i], members[i], pulls[i] = i, []int{i}, map[int]bool{}
		for _, p := range s.pulls {
			if !p.Done {
				pulls[i][p.Number] = true
			}
			byPull[p.Number] = append(byPull[p.Number], i)
		}
	}
	find := func(i int) int {
		for root[i] != i {
			i = root[i]
		}
		return i
	}
	join := func(a, b int) {
		a, b = find(a), find(b)
		if a == b {
			return
		}
		joined := len(pulls[a])
		for p := range pulls[b] {
			if !pulls[a][p] {
				joined++
			}
		}
		if len(members[a])+len(members[b]) > maxUnitSessions || joined > reviewgroups.MaxUnitPullRequests {
			return
		}
		a, b = min(a, b), max(a, b)
		root[b] = a
		members[a] = append(members[a], members[b]...)
		for p := range pulls[b] {
			pulls[a][p] = true
		}
	}
	for _, n := range slices.Sorted(maps.Keys(byPull)) {
		for _, other := range byPull[n][1:] {
			join(byPull[n][0], other)
		}
	}
	// Each branch's pull requests by head, with whether one is open, and the
	// sessions with pull requests that worked on it, before branch joins.
	heads, open, on := map[string][]int{}, map[string]int{}, map[string][]int{}
	for j, s := range sessions {
		if len(s.pulls) == 0 {
			continue
		}
		for _, p := range s.pulls {
			if p.Head != "" {
				heads[p.Head] = append(heads[p.Head], j)
				if !p.Done {
					open[p.Head] = j + 1
				}
			}
		}
		for _, b := range s.scope.Branches {
			on[b] = append(on[b], j)
		}
	}
	for i, s := range sessions {
		if len(s.pulls) > 0 {
			continue
		}
		to, groups := -1, map[int]bool{}
		for _, b := range s.scope.Branches {
			if len(heads[b]) == 0 {
				continue
			}
			for _, j := range heads[b] {
				groups[find(j)] = true
			}
			for _, j := range on[b] {
				groups[find(j)] = true
			}
			if open[b] > 0 {
				to = open[b] - 1
			}
		}
		if to >= 0 && len(groups) == 1 {
			join(to, i)
		}
	}
	var out [][]int
	for i := range sessions {
		if root[i] == i {
			slices.Sort(members[i])
			out = append(out, members[i])
		}
	}
	return out
}

// unitDraft is a unit before it has members: its text and which of the
// component's sessions and pull requests it holds.
type unitDraft struct {
	kind          reviewgroups.Kind
	title, intent string
	sessions      []int
	pulls         []int
	reasons       []string
	// split is a draft the unit call split a session's work into.
	split bool
	// cut is a part of a draft with too many pull requests (cutDraft).
	cut bool
}

// units makes the units of sessions and carries the IDs of current, then of
// removed, over.
func (x *SessionScoper) units(ctx context.Context, repository string, sessions []unitSession, current, removed []reviewgroups.Unit, calls bool) ([]reviewgroups.Unit, error) {
	var parts []unitDraft
	// byBranch counts, per issue key, the components whose sessions' branches
	// name it.
	byBranch := map[string]int{}
	pulls := map[int]unitPull{}
	for _, s := range sessions {
		for _, p := range s.pulls {
			pulls[p.Number] = p
		}
	}
	for _, component := range components(sessions) {
		drafts, err := x.drafts(ctx, repository, sessions, component, calls)
		if err != nil {
			return nil, err
		}
		for _, d := range drafts {
			parts = append(parts, cutDraft(d, pulls)...)
		}
		seen := map[string]bool{}
		for _, i := range component {
			for _, k := range sessions[i].scope.IssueKeys {
				if slices.Contains(k.Sources, "branch") && !seen[k.Key] {
					seen[k.Key] = true
					byBranch[k.Key]++
				}
			}
		}
	}
	units := make([]reviewgroups.Unit, 0, len(parts))
	for _, d := range parts {
		units = append(units, d.unit(repository, sessions, byBranch))
	}
	// A removed unit's ID comes back only to a unit no current one claims,
	// so units split apart again keep their IDs after a merge.
	own := func(m reviewgroups.Member) int {
		if m.AddedBy == "" || m.AddedBy == SessionScoperName {
			return 1
		}
		return 0
	}
	carryIDs(units, current, own)
	carryIDs(units, removed, own)
	return units, nil
}

// drafts names the units of one component: a session alone with no other
// work from its scope, any other from the unit call, or, when the call
// cannot be made (or calls is false and no earlier reply has it), from its
// leading session's scope.
func (x *SessionScoper) drafts(ctx context.Context, repository string, sessions []unitSession, component []int, calls bool) ([]unitDraft, error) {
	var pulls []int
	for _, i := range component {
		for _, p := range sessions[i].pulls {
			if !slices.Contains(pulls, p.Number) {
				pulls = append(pulls, p.Number)
			}
		}
	}
	slices.Sort(pulls)
	lead := component[0]
	for _, i := range component {
		if leads(sessions[i], sessions[lead]) {
			lead = i
		}
	}
	whole := unitDraft{kind: sessions[lead].scope.Kind, title: sessions[lead].scope.Title, intent: sessions[lead].scope.Intent,
		sessions: component, pulls: pulls, reasons: []string{joinReason(sessions, component)}}
	if len(component) == 1 && len(sessions[lead].scope.OtherWork) == 0 {
		whole.reasons = append(whole.reasons, "Title and intent are the session's scope.")
		return []unitDraft{whole}, nil
	}
	drafts, err := x.call(ctx, repository, sessions, component, pulls, calls)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !errors.Is(err, errUnitBackoff) {
			x.Scopes.logger().Warn("session unit call failed", "repository", repository, "error", err)
		}
		whole.reasons = append(whole.reasons, fmt.Sprintf("The unit call could not be made; title and intent are the scope of session %s.", sessions[lead].name()))
		return []unitDraft{whole}, nil
	}
	for i := range drafts {
		join := whole.reasons[0]
		if len(component) == 1 && len(drafts[i].pulls) == 0 && len(pulls) > 0 {
			join = fmt.Sprintf("Session %s; this part of its work has no pull request.", sessions[lead].name())
		}
		drafts[i].reasons = append([]string{join}, drafts[i].reasons...)
	}
	return drafts, nil
}

// cutDraft makes the parts of a draft by its open pull requests, as the
// Linear scoper does; merged ones are context, and closed ones, which a
// review leaves out, are dropped. A draft of pull requests none of which is
// open makes none. One of at most reviewgroups.MaxUnitPullRequests open ones
// is one part, with as many merged ones, the latest first, as fit beside
// them. More, which only one session's work can make (joins stop below it),
// are cut into the fewest parts of consecutive open numbers that fit, as
// even as they come, without merged ones. pulls are the pull requests'
// states by number.
func cutDraft(d unitDraft, pulls map[int]unitPull) []unitDraft {
	var open, merged []int
	for _, n := range d.pulls {
		switch p := pulls[n]; {
		case !p.Done:
			open = append(open, n)
		case p.Merged:
			merged = append(merged, n)
		}
	}
	if len(d.pulls) > 0 && len(open) == 0 {
		return nil
	}
	slices.Sort(open)
	slices.Sort(merged)
	n := (len(open) + reviewgroups.MaxUnitPullRequests - 1) / reviewgroups.MaxUnitPullRequests
	if n <= 1 {
		d.pulls = append(open, merged[max(0, len(merged)-(reviewgroups.MaxUnitPullRequests-len(open))):]...)
		slices.Sort(d.pulls)
		return []unitDraft{d}
	}
	parts := make([]unitDraft, n)
	for i := range parts {
		part := d
		part.pulls, part.cut = open[i*len(open)/n:(i+1)*len(open)/n], true
		part.title = fmt.Sprintf("%s (%d of %d)", d.title, i+1, n)
		part.reasons = append(slices.Clone(d.reasons), fmt.Sprintf("Its %d open pull requests are more than a unit holds (%d); this is part %d of %d, by number.",
			len(open), reviewgroups.MaxUnitPullRequests, i+1, n))
		parts[i] = part
	}
	return parts
}

// leads reports whether a leads b in a unit: it opened more pull requests,
// then holds more, then its scope is older.
func leads(a, b unitSession) bool {
	opened := func(s unitSession) int {
		return len(slices.DeleteFunc(slices.Clone(s.pulls), func(p unitPull) bool { return !p.Created }))
	}
	if c := cmp.Compare(opened(a), opened(b)); c != 0 {
		return c > 0
	}
	if c := cmp.Compare(len(a.pulls), len(b.pulls)); c != 0 {
		return c > 0
	}
	return a.scope.ExtractedAt.Before(b.scope.ExtractedAt)
}

// joinReason says why the component's sessions are together.
func joinReason(sessions []unitSession, component []int) string {
	if len(component) == 1 {
		s := sessions[component[0]]
		if len(s.pulls) == 0 {
			return fmt.Sprintf("Session %s, which opened no pull request.", s.name())
		}
		return fmt.Sprintf("Session %s and the pull requests it opened or made commits in.", s.name())
	}
	shared := map[int][]string{}
	for _, i := range component {
		for _, p := range sessions[i].pulls {
			shared[p.Number] = append(shared[p.Number], sessions[i].name())
		}
	}
	var parts []string
	for _, n := range slices.Sorted(maps.Keys(shared)) {
		if len(shared[n]) > 1 {
			parts = append(parts, fmt.Sprintf("#%d (%s)", n, strings.Join(shared[n], ", ")))
		}
	}
	var out []string
	if len(parts) > 0 {
		out = append(out, "Sessions joined through the pull requests they share: "+strings.Join(parts, "; ")+".")
	}
	for _, i := range component {
		if b, n := joinedBranch(sessions, component, i); n > 0 {
			out = append(out, fmt.Sprintf("Session %s worked on %s, the branch of #%d.", sessions[i].name(), b, n))
		}
	}
	return strings.Join(out, " ")
}

// joinedBranch is the branch session i, which has no pull request, joined
// members on (components) and the number of the open pull request opened
// from it, 0 when it joined on none.
func joinedBranch(sessions []unitSession, members []int, i int) (string, int) {
	if len(sessions[i].pulls) > 0 {
		return "", 0
	}
	for _, b := range sessions[i].scope.Branches {
		for _, j := range members {
			for _, p := range sessions[j].pulls {
				if p.Head == b && !p.Done {
					return b, p.Number
				}
			}
		}
	}
	return "", 0
}

// unit makes the draft a unit, each member with why it belongs.
func (d unitDraft) unit(repository string, sessions []unitSession, byBranch map[string]int) reviewgroups.Unit {
	u := reviewgroups.Unit{Repository: repository, Kind: d.kind, Title: d.title, Intent: d.intent, Reasons: d.reasons}
	for _, i := range d.sessions {
		s := sessions[i]
		m := reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberSession, ID: s.scope.SessionID},
			Method: MethodRootSession, Confidence: 1, Reason: sessionReason(s, d.pulls)}
		if b, n := joinedBranch(sessions, d.sessions, i); n > 0 && slices.Contains(d.pulls, n) {
			m.Confidence, m.Reason = 0.8, fmt.Sprintf("Worked on %s, the branch of #%d.", b, n)
		}
		if d.split {
			m.Method, m.Confidence = MethodUnitCall, 0.8
			m.Reason += " The unit call put this part of its work here."
		}
		u.Members = append(u.Members, m)
	}
	for _, n := range d.pulls {
		m := reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n)}
		var opened, committed []string
		for _, i := range d.sessions {
			p, ok := sessions[i].pull(n)
			switch {
			case !ok:
			case p.Created:
				opened = append(opened, sessions[i].name())
			default:
				committed = append(committed, fmt.Sprintf("%s (%d)", sessions[i].name(), p.Commits))
				if p.Confidence > m.Confidence {
					m.Method, m.Confidence = p.Method, p.Confidence
				}
			}
		}
		if len(opened) > 0 {
			m.Method, m.Confidence = MethodPullCreated, 1
			m.Reason = "Opened by session " + strings.Join(opened, ", ") + "."
		}
		if len(committed) > 0 {
			m.Reason = strings.TrimSpace(m.Reason + " Holds commits made by session " + strings.Join(committed, ", ") + ".")
		}
		u.Members = append(u.Members, m)
	}
	return d.issues(u, sessions, byBranch)
}

// issueSources name where a session named an issue key, in reason order.
var issueSources = []struct{ source, words string }{{"prompt", "prompts"}, {"branch", "branch"}, {"pull_request", "pull requests"}}

// issues adds the Linear issues the draft's sessions name: 0.9 when a branch
// or pull request names it, 0.7 when only prompts do (their keys were kept
// for a prefix the repository uses), 0.5 in a part the unit call split off,
// which may not be the part the issue is about. A cut or split part leaves
// out keys only pull requests name: the units API lists those its own pull
// requests name, and the others are another part's. A key only a branch
// names is left out when the branches of other units' sessions name it too
// (byBranch): a long-lived checkout branch names work that is not its issue.
func (d unitDraft) issues(u reviewgroups.Unit, sessions []unitSession, byBranch map[string]int) reviewgroups.Unit {
	var keys []string
	named := map[string][]string{}
	from := map[string]map[string]bool{}
	for _, i := range d.sessions {
		for _, k := range sessions[i].scope.IssueKeys {
			if from[k.Key] == nil {
				keys, from[k.Key] = append(keys, k.Key), map[string]bool{}
			}
			named[k.Key] = append(named[k.Key], sessions[i].name())
			for _, source := range k.Sources {
				from[k.Key][source] = true
			}
		}
	}
	for _, key := range keys {
		only := func(source string) bool { return len(from[key]) == 1 && from[key][source] }
		if (d.cut || d.split) && only("pull_request") || only("branch") && byBranch[key] > 1 {
			continue
		}
		var words []string
		for _, s := range issueSources {
			if from[key][s.source] {
				words = append(words, s.words)
			}
		}
		confidence := 0.7
		if from[key]["branch"] || from[key]["pull_request"] {
			confidence = 0.9
		}
		of := " of session "
		if len(named[key]) > 1 {
			of = " of sessions "
		}
		reason := "Named in the " + strings.Join(words, " and ") + of + strings.Join(named[key], ", ") + "."
		if d.split {
			confidence = 0.5
			reason += " The unit call split that work, so the issue may be another part's."
		}
		u.Members = append(u.Members, reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: key},
			Method: MethodSessionNamed, Confidence: confidence, Reason: reason})
	}
	return u
}

// sessionReason says what session s did of the unit's pull requests.
func sessionReason(s unitSession, pulls []int) string {
	var opened, committed []string
	for _, n := range pulls {
		if p, ok := s.pull(n); ok && p.Created {
			opened = append(opened, "#"+strconv.Itoa(n))
		} else if ok {
			committed = append(committed, "#"+strconv.Itoa(n))
		}
	}
	var parts []string
	if len(opened) > 0 {
		parts = append(parts, "opened "+strings.Join(opened, ", "))
	}
	if len(committed) > 0 {
		parts = append(parts, "made commits in "+strings.Join(committed, ", "))
	}
	if len(parts) == 0 {
		return "The root session whose work this is; it opened no pull request of the unit."
	}
	return "The root session that " + strings.Join(parts, " and ") + "."
}

// carryIDs gives each unit the ID of the current unit it shares most members
// with, each of the current unit's members counting its weight (0 for none),
// each current unit's ID going to one unit at most. Ties go to the older
// current unit.
func carryIDs(units, current []reviewgroups.Unit, weight func(reviewgroups.Member) int) {
	type pair struct{ unit, current, shared int }
	var pairs []pair
	for i, u := range units {
		refs := map[reviewgroups.Ref]bool{}
		for _, m := range u.Members {
			refs[m.Ref] = true
		}
		for j, c := range current {
			shared := 0
			for _, m := range c.Members {
				if refs[m.Ref] {
					shared += weight(m)
				}
			}
			if shared > 0 {
				pairs = append(pairs, pair{i, j, shared})
			}
		}
	}
	slices.SortStableFunc(pairs, func(a, b pair) int {
		return cmp.Or(b.shared-a.shared, a.current-b.current, a.unit-b.unit)
	})
	taken := map[int]bool{}
	for _, p := range pairs {
		if units[p.unit].ID == "" && !taken[p.current] {
			units[p.unit].ID, taken[p.current] = current[p.current].ID, true
		}
	}
}

// unitInput is the user message of a unit call.
type unitInput struct {
	Sessions     []unitInputSession `json:"sessions"`
	PullRequests []unitInputPull    `json:"pull_requests"`
}

type unitInputSession struct {
	Ref          string            `json:"ref"`
	Title        string            `json:"title"`
	Intent       string            `json:"intent"`
	Kind         reviewgroups.Kind `json:"kind"`
	OtherWork    []string          `json:"other_work"`
	PullRequests []int             `json:"pull_requests"`
}

type unitInputPull struct {
	Number   int      `json:"number"`
	Title    string   `json:"title"`
	OpenedBy []string `json:"opened_by"`
}

type unitReply struct {
	Units []struct {
		Title        string            `json:"title"`
		Intent       string            `json:"intent"`
		Kind         reviewgroups.Kind `json:"kind"`
		Sessions     []string          `json:"sessions"`
		PullRequests []int             `json:"pull_requests"`
	} `json:"units"`
}

// call makes, or reads from the cache of earlier replies to the same
// input, the unit call of a component; with fresh false, it only reads
// the cache.
func (x *SessionScoper) call(ctx context.Context, repository string, sessions []unitSession, component, pulls []int, fresh bool) ([]unitDraft, error) {
	if err := x.Scopes.ready(); err != nil {
		return nil, err
	}
	input := unitInput{Sessions: []unitInputSession{}, PullRequests: []unitInputPull{}}
	for k, i := range component {
		s := sessions[i]
		in := unitInputSession{Ref: "s" + strconv.Itoa(k+1), Title: s.scope.Title, Intent: s.scope.Intent, Kind: s.scope.Kind,
			OtherWork: s.scope.OtherWork, PullRequests: []int{}}
		if in.OtherWork == nil {
			in.OtherWork = []string{}
		}
		for _, p := range s.pulls {
			in.PullRequests = append(in.PullRequests, p.Number)
		}
		input.Sessions = append(input.Sessions, in)
	}
	for _, n := range pulls {
		p := unitInputPull{Number: n, OpenedBy: []string{}}
		for k, i := range component {
			if q, ok := sessions[i].pull(n); ok {
				p.Title = cmp.Or(p.Title, q.Title)
				if q.Created {
					p.OpenedBy = append(p.OpenedBy, input.Sessions[k].Ref)
				}
			}
		}
		// The scopes were written from redacted text; titles are not yet.
		masked, _, err := x.Scopes.redactor.RedactString(ctx, p.Title)
		if err != nil {
			return nil, err
		}
		p.Title = masked
		input.PullRequests = append(input.PullRequests, p)
	}
	user, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(UnitPromptVersion + "\x00" + string(user)))
	key, repo := hex.EncodeToString(sum[:]), strings.ToLower(repository)
	parse := func(data []byte) ([]unitDraft, error) { return parseUnits(data, input, component) }

	db := x.Scopes.Store.db
	now := x.Scopes.Store.now()
	var cached string
	var failures int
	var failedAt int64
	switch err := db.QueryRowContext(ctx, `SELECT reply, failures, failed_at FROM session_unit_call WHERE repository=? AND input=?`, repo, key).
		Scan(&cached, &failures, &failedAt); {
	case err == nil:
		if _, err := db.ExecContext(ctx, `UPDATE session_unit_call SET used_at=? WHERE repository=? AND input=?`, now.UnixMilli(), repo, key); err != nil {
			return nil, err
		}
		if drafts, err := parse([]byte(cached)); cached != "" && err == nil {
			return drafts, nil
		}
		// A failed input waits, as a failed scope does, and gives up after
		// MaxFailures until its members change.
		if failures >= MaxFailures || now.Sub(time.UnixMilli(failedAt)) < FailureDelay {
			return nil, errUnitBackoff
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	if !fresh {
		return nil, errUnitBackoff
	}

	prefs, err := x.Scopes.Registry.Preferences(ctx)
	if err != nil {
		return nil, err
	}
	prices := pricing.Active()
	if x.Scopes.Prices != nil {
		prices = x.Scopes.Prices()
	}
	var drafts []unitDraft
	calls := caller{store: x.Scopes.Store, config: x.Scopes.Config, backends: x.Scopes.Backends, prices: prices, redactor: x.Scopes.redactor,
		log: x.Scopes.logger(), prefs: prefs, timeout: ScopeCallTimeout, check: func(data []byte) error {
			var err error
			drafts, err = parse(data)
			return err
		}}
	result, err := calls.complete(ctx, "", "", Attempt{Repository: repository, Stage: StageSessionUnit,
		Item: "unit:" + sessions[component[0]].scope.Agent + ":" + sessions[component[0]].scope.SessionID, Mode: "scope"}, unitRequest(string(user)))
	if result.Skip != "" {
		return nil, errors.Join(fmt.Errorf("%w: %s", ErrNoCall, result.Skip), err)
	}
	if err != nil {
		if ctx.Err() == nil {
			_, dbErr := db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO session_unit_call(repository, input, reply, used_at, failures, failed_at)
VALUES (?,?,'',?,1,?) ON CONFLICT(repository, input) DO UPDATE SET failures=failures+1, failed_at=excluded.failed_at, used_at=excluded.used_at`,
				repo, key, now.UnixMilli(), now.UnixMilli())
			err = errors.Join(err, dbErr)
		}
		return nil, err
	}
	_, err = db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO session_unit_call(repository, input, reply, used_at) VALUES (?,?,?,?)
ON CONFLICT(repository, input) DO UPDATE SET reply=excluded.reply, used_at=excluded.used_at, failures=0, failed_at=0`, repo, key, string(result.JSON), now.UnixMilli())
	return drafts, err
}

func unitRequest(user string) decisions.ModelRequest {
	str := map[string]any{"type": "string"}
	return decisions.ModelRequest{
		System:     unitPrompt,
		User:       user,
		SchemaName: "session_units",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"units": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"title":         str,
							"intent":        str,
							"kind":          map[string]any{"type": "string", "enum": scopeKinds},
							"sessions":      map[string]any{"type": "array", "items": str},
							"pull_requests": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
						},
						"required":             []string{"title", "intent", "kind", "sessions", "pull_requests"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"units"},
			"additionalProperties": false,
		},
		MaxOutputTokens: maxUnitOutputTokens,
	}
}

// parseUnits reads a unit call's reply for input, whose sessions are the
// component's in order: one to maxUnitReplyUnits units, each a known kind,
// a title and intent within the scope's bounds, at least one session and
// only pull requests of its sessions, and every session and pull request in
// a unit.
func parseUnits(data []byte, input unitInput, component []int) ([]unitDraft, error) {
	var reply unitReply
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reply); err != nil {
		return nil, fmt.Errorf("session unit reply: %w", err)
	}
	if len(reply.Units) == 0 || len(reply.Units) > maxUnitReplyUnits {
		return nil, fmt.Errorf("session unit reply: %d units", len(reply.Units))
	}
	refs := map[string]int{}
	for k, s := range input.Sessions {
		refs[s.Ref] = k
	}
	seenSessions, seenPulls := map[int]bool{}, map[int]bool{}
	drafts := make([]unitDraft, 0, len(reply.Units))
	for _, u := range reply.Units {
		title := strings.TrimRight(strings.Join(strings.Fields(u.Title), " "), ".")
		intent := strings.Join(strings.Fields(u.Intent), " ")
		switch {
		case !slices.Contains(scopeKinds, u.Kind):
			return nil, fmt.Errorf("session unit reply: unknown kind %q", u.Kind)
		case title == "" || utf8.RuneCountInString(title) > maxScopeTitleRunes:
			return nil, errors.New("session unit reply: title empty or too long")
		case intent == "" || utf8.RuneCountInString(intent) > maxScopeIntentRunes:
			return nil, errors.New("session unit reply: intent empty or too long")
		case len(u.Sessions) == 0:
			return nil, errors.New("session unit reply: a unit without a session")
		}
		d := unitDraft{kind: u.Kind, title: title, intent: intent, split: len(reply.Units) > 1,
			reasons: []string{"Title and intent are the unit call's."}}
		var held []int
		for _, ref := range u.Sessions {
			k, ok := refs[ref]
			if !ok || slices.Contains(d.sessions, component[k]) {
				return nil, fmt.Errorf("session unit reply: unknown or repeated session %q", ref)
			}
			d.sessions = append(d.sessions, component[k])
			seenSessions[k] = true
			held = append(held, input.Sessions[k].PullRequests...)
		}
		for _, n := range u.PullRequests {
			if !slices.Contains(held, n) || slices.Contains(d.pulls, n) {
				return nil, fmt.Errorf("session unit reply: pull request %d is not its sessions' or is repeated", n)
			}
			d.pulls = append(d.pulls, n)
			seenPulls[n] = true
		}
		slices.Sort(d.sessions)
		slices.Sort(d.pulls)
		drafts = append(drafts, d)
	}
	if len(seenSessions) != len(input.Sessions) || len(seenPulls) != len(input.PullRequests) {
		return nil, errors.New("session unit reply: a session or pull request is in no unit")
	}
	if len(drafts) > 1 {
		for i := range drafts {
			drafts[i].reasons = append(drafts[i].reasons, "The unit call split unrelated work apart.")
		}
	}
	return drafts, nil
}

// enabled reports whether session scope runs for repository, and whether
// the repository is picked.
func (x *Scopes) enabled(ctx context.Context, repository string) (on, picked bool, err error) {
	prefs, err := x.Registry.Preferences(ctx)
	if err != nil {
		return false, false, err
	}
	settings, picked, err := x.Registry.RepositorySettings(ctx, repository)
	if err != nil {
		return false, false, err
	}
	return picked && settings.ScopeEnabled(prefs), picked, nil
}

// ready makes the redactor the calls share.
func (x *Scopes) ready() error {
	x.once.Do(func() { x.redactor, x.initErr = bundle.NewRedactor() })
	return x.initErr
}
