package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/transcript"
	"github.com/baum-ai/baum/sessions/cursortranscript"
	"github.com/baum-ai/baum/sessions/session"
)

// The parts of a session's and a feature's evidence, as Evidence.Missing
// names them.
const (
	PartPrompts      = "prompts"
	PartDecisions    = "decisions"
	PartDescription  = "description"
	PartKeyDecisions = "key_decisions"
	PartPullRequests = "pull_requests"
)

// sessionParts are the parts of a session's evidence, in order.
var sessionParts = []string{PartPrompts, PartDecisions}

// Bounds on a session's and a feature's evidence, within
// reviewgroups.MaxEvidenceText.
const (
	maxEvidencePrompt    = 2 << 10
	maxEvidenceDecisions = 8 << 10
	maxEvidenceSummary   = 600
	maxEvidencePulls     = 20
	// maxUnitFeatures bounds the features one unit's evidence reads.
	maxUnitFeatures = 8
)

// SessionSource is the review unit source for sessions. For each session
// member it reads, as session scope signals do, the person's prompts to the
// root session (masked for secrets) and the session's current decisions. It
// adds no members. Images stay with the pull request review, which reads them
// from linked sessions (assemble.SessionImages).
type SessionSource struct {
	Store *Store
	// Home holds the agents' session stores; empty is the user's home.
	Home string
	// CursorStore is Cursor's database; empty is its default.
	CursorStore string

	// locate is livesessions.LocateTree unless a test replaces it.
	locate   func(home, cursorStore, agent, id, path string) (livesessions.Location, error)
	once     sync.Once
	redactor *bundle.Redactor
	initErr  error
}

// Name is the source's name.
func (*SessionSource) Name() string { return "session" }

// Gather reads every session member of the unit. A session decision capture
// never recorded has its prompts and decisions listed as missing; one whose
// transcript cannot be read, its prompts; one without captured decisions, or
// whose later capture was skipped, its decisions. Only a store error or
// cancellation fails.
func (x *SessionSource) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	x.once.Do(func() { x.redactor, x.initErr = bundle.NewRedactor() })
	if x.initErr != nil {
		return reviewgroups.Gathered{}, x.initErr
	}
	got := reviewgroups.Gathered{}
	for _, m := range unit.Members {
		if m.Type != reviewgroups.MemberSession {
			continue
		}
		evidence, err := x.session(ctx, unit.Repository, m.ID)
		if err != nil {
			return reviewgroups.Gathered{}, err
		}
		got.Evidence = append(got.Evidence, evidence)
	}
	return got, nil
}

func (x *SessionSource) session(ctx context.Context, repository, id string) (reviewgroups.Evidence, error) {
	out := reviewgroups.Evidence{Member: reviewgroups.SessionRef(id), Title: "Session " + id}
	// The session's agent and transcript are those decision capture recorded.
	var agent, path string
	err := x.Store.db.QueryRowContext(ctx, `SELECT agent, transcript_path FROM capture_session WHERE session_id=? ORDER BY updated_at DESC LIMIT 1`, id).
		Scan(&agent, &path)
	if errors.Is(err, sql.ErrNoRows) {
		out.Missing = slices.Clone(sessionParts)
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Title = agent + " session " + id
	locate := x.locate
	if locate == nil {
		locate = livesessions.LocateTree
	}
	var graph *session.Graph
	loc, err := locate(cmp.Or(x.Home, transcript.UserHome()), cmp.Or(x.CursorStore, cursortranscript.DefaultStorePath()), agent, id, path)
	if err == nil {
		if size, err := loc.Size(); err == nil && size <= MaxTranscriptBytes {
			if g, err := loc.Graph(); err == nil && g != nil && isSession(g, id) {
				graph = g
			}
		}
	}
	signals, err := x.Store.ScopeSignals(ctx, agent, id, repository, graph)
	if err != nil {
		return out, err
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Agent: %s\n", agent)
	if len(signals.Branches) > 0 {
		fmt.Fprintf(&text, "Branches: %s\n", strings.Join(signals.Branches, ", "))
	}
	_, noPrompts := signals.Missing[SignalPrompts]
	// Decisions of an earlier extraction, a later capture skipped, may miss
	// the session's latest turns: they are shown and still named missing.
	_, staleDecisions := signals.Missing[SignalDecisions]
	missing := map[string]bool{PartPrompts: noPrompts, PartDecisions: staleDecisions || signals.Decisions == nil}
	for _, part := range sessionParts {
		if missing[part] {
			out.Missing = append(out.Missing, part)
		}
	}
	if signals.Decisions != nil {
		var list strings.Builder
		for _, d := range signals.Decisions {
			if d.Title != "" {
				fmt.Fprintf(&list, "- %s: %s\n", d.Title, d.Summary)
			} else {
				fmt.Fprintf(&list, "- %s\n", d.Summary)
			}
		}
		fmt.Fprintf(&text, "\n## Decisions\n\n%s", reviewgroups.Quote(reviewgroups.Clip(list.String(), maxEvidenceDecisions)))
	}
	if !noPrompts {
		text.WriteString("\n## Prompts\n")
		for i, prompt := range signals.Prompts {
			if text.Len() > reviewgroups.MaxEvidenceText {
				break
			}
			masked, _, err := x.redactor.RedactString(ctx, prompt.Text)
			if err != nil {
				return out, err
			}
			fmt.Fprintf(&text, "\nPrompt %d:\n%s", i+1, reviewgroups.Quote(reviewgroups.Clip(strings.TrimSpace(masked), maxEvidencePrompt)))
		}
	}
	out.Text = reviewgroups.Clip(text.String(), reviewgroups.MaxEvidenceText)
	return out, nil
}

// FeatureSource is the review unit source for features: the features of the
// feature log that hold the unit's pull requests or sessions, as the Timeline
// shows them. Each gets its description, key decisions and its other pull
// requests with their summaries. It adds no members. A repository the
// Timeline does not serve has none.
type FeatureSource struct{ Timeline *Timeline }

// Name is the source's name.
func (FeatureSource) Name() string { return "feature" }

// Gather reads the unit's features, up to eight; the last one read notes how
// many more there are. A feature whose text the feature log has not written
// lists its description as missing. Only a store or registry error or
// cancellation fails.
func (x FeatureSource) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	got := reviewgroups.Gathered{}
	t := x.Timeline
	repository, err := t.allowed(ctx, unit.Repository)
	if errors.Is(err, errTimelineRepository) {
		return got, nil
	}
	if err != nil {
		return got, err
	}
	version, err := liveVersion(ctx, t.Store.db, repository, false, t.Store.now())
	if err != nil || version == 0 {
		return got, err
	}
	// in names, by feature, the unit's members it holds.
	in := map[string][]string{}
	var ids []string
	pulls := map[int]bool{}
	for _, m := range unit.Members {
		var rows *sql.Rows
		var err error
		switch number, _ := strconv.Atoi(m.ID); m.Type {
		case reviewgroups.MemberPullRequest:
			pulls[number] = true
			rows, err = t.Store.db.QueryContext(ctx, `SELECT feature_id, '#'||number FROM feature_pull WHERE version_id=? AND repository=? AND number=?`,
				version, repository, number)
		case reviewgroups.MemberSession:
			rows, err = t.Store.db.QueryContext(ctx, `SELECT feature_id, 'session '||session_id FROM feature_session WHERE version_id=? AND repository=? AND session_id=?`,
				version, repository, m.ID)
		default:
			continue
		}
		found, err := collect(func(rows *sql.Rows) (pair [2]string, err error) {
			return pair, rows.Scan(&pair[0], &pair[1])
		})(rows, err)
		if err != nil {
			return got, err
		}
		for _, pair := range found {
			if _, seen := in[pair[0]]; !seen {
				ids = append(ids, pair[0])
			}
			in[pair[0]] = append(in[pair[0]], pair[1])
		}
	}
	reader := t.reader()
	for _, id := range ids[:min(len(ids), maxUnitFeatures)] {
		snap, err := t.snapshot(ctx, reader, repository, "", id)
		if err != nil {
			return got, err
		}
		f := snap.features[id]
		if f == nil {
			continue
		}
		evidence, err := t.featureEvidence(ctx, snap, f, in[id], pulls)
		if err != nil {
			return got, err
		}
		got.Evidence = append(got.Evidence, evidence)
	}
	if more := len(ids) - maxUnitFeatures; more > 0 && len(got.Evidence) > 0 {
		last := &got.Evidence[len(got.Evidence)-1]
		last.Text = reviewgroups.Clip(last.Text+fmt.Sprintf("\nThe unit's members are in %d more features, not read here.\n", more), reviewgroups.MaxEvidenceText)
	}
	return got, nil
}

// featureEvidence is a feature's evidence: the unit's members it holds, its
// status and description, its key decisions, and its pull requests that are
// not the unit's, with their summaries.
func (t *Timeline) featureEvidence(ctx context.Context, snap *timelineSnapshot, f *snapshotFeature, members []string, unitPulls map[int]bool) (reviewgroups.Evidence, error) {
	out := reviewgroups.Evidence{Member: reviewgroups.Ref{Type: reviewgroups.RefFeature, ID: f.row.ID}, Title: "Feature " + f.row.ID}
	var text strings.Builder
	if len(members) > 0 {
		fmt.Fprintf(&text, "Holds this unit's %s\n", strings.Join(members, ", "))
	}
	fmt.Fprintf(&text, "Status: %s\n", f.row.Status)
	if f.row.Title != nil && *f.row.Title != "" {
		out.Title = *f.row.Title
		fmt.Fprintf(&text, "\n## Description\n\n%s", reviewgroups.Quote(strings.TrimSpace(*f.row.Description)))
	} else {
		out.Missing = append(out.Missing, PartDescription)
	}
	var keys strings.Builder
	for _, d := range f.row.KeyDecisions {
		fmt.Fprintf(&keys, "- %s: %s\n", d.Category, d.Summary)
	}
	text.WriteString("\n## Key decisions\n\n" + reviewgroups.Quote(keys.String()))
	var pulls []snapshotPull
	for _, p := range f.pulls {
		if !unitPulls[p.number] {
			pulls = append(pulls, p)
		}
	}
	text.WriteString("\n## Other pull requests\n\n")
	if len(pulls) > maxEvidencePulls {
		fmt.Fprintf(&text, "The latest %d of %d.\n", maxEvidencePulls, len(pulls))
		pulls = pulls[:maxEvidencePulls]
	}
	// Only the pull requests listed have their saved reviews read.
	others := make([]timelinePull, 0, len(pulls))
	for _, p := range pulls {
		others = append(others, pullOf(ctx, snap.clone, p))
	}
	if err := t.pullSummaries(ctx, snap.repository, others); err != nil {
		return out, err
	}
	for _, p := range others {
		state := p.State
		if p.Merged {
			state = "merged"
		}
		item := p.Title
		if p.Summary != nil {
			item += "\n" + reviewgroups.Clip(strings.TrimSpace(*p.Summary), maxEvidenceSummary)
		}
		fmt.Fprintf(&text, "- #%d (%s):\n%s", p.Number, state, reviewgroups.Quote(item))
	}
	out.Text = reviewgroups.Clip(text.String(), reviewgroups.MaxEvidenceText)
	return out, nil
}

var (
	_ reviewgroups.Source = (*SessionSource)(nil)
	_ reviewgroups.Source = FeatureSource{}
)

// UnitFacts reads what a review unit's page shows of its members beyond the
// unit (reviewgroups.UnitsAPI.Facts): each pull request's title, state and the
// issue keys its branch and title name, each root session's agent and scope
// title, and each commit's subject and author as the time-window scoper read
// them. A member the store does not hold is left out.
func (s *Store) UnitFacts(ctx context.Context, repository string, pulls []int, sessions, commits []string) (reviewgroups.MemberFacts, error) {
	out := reviewgroups.MemberFacts{Pulls: map[int]reviewgroups.PullFacts{}, Sessions: map[string]reviewgroups.SessionFacts{}, Commits: map[string]reviewgroups.CommitFacts{}}
	if len(pulls) > 0 {
		args := []any{repository}
		for _, n := range pulls {
			args = append(args, n)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT number, title, state, merged_at IS NOT NULL, head_ref FROM pull_request
WHERE repository=? COLLATE NOCASE AND number IN (?`+strings.Repeat(",?", len(pulls)-1)+`)`, args...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var number int
			var title, state, head string
			var merged bool
			if err := rows.Scan(&number, &title, &state, &merged, &head); err != nil {
				_ = rows.Close()
				return out, err
			}
			if merged {
				state = "merged"
			}
			var keys []string
			for _, ref := range bundle.ExtractReferences(bundle.BranchKeyText(head)+"\n"+title, "") {
				if ref.Kind == bundle.ReferenceIssueKey && !slices.Contains(keys, ref.Value) {
					keys = append(keys, ref.Value)
				}
			}
			out.Pulls[number] = reviewgroups.PullFacts{Title: title, State: strings.ToLower(state), IssueKeys: keys}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return out, err
		}
	}
	if len(sessions) > 0 {
		args := make([]any, len(sessions))
		for i, id := range sessions {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT agent, session_id, title FROM session_scope WHERE session_id IN (?`+strings.Repeat(",?", len(sessions)-1)+`)
ORDER BY extracted_at`, args...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var f reviewgroups.SessionFacts
			var id string
			if err := rows.Scan(&f.Agent, &id, &f.Title); err != nil {
				_ = rows.Close()
				return out, err
			}
			out.Sessions[id] = f
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return out, err
		}
	}
	if len(commits) > 0 {
		args := []any{repository}
		for _, sha := range commits {
			args = append(args, sha)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT sha, subject, author FROM window_commit WHERE repository=? COLLATE NOCASE AND sha IN (?`+strings.Repeat(",?", len(commits)-1)+`)`, args...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var f reviewgroups.CommitFacts
			var sha string
			if err := rows.Scan(&sha, &f.Subject, &f.Author); err != nil {
				_ = rows.Close()
				return out, err
			}
			out.Commits[sha] = f
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return out, err
		}
	}
	return out, nil
}
