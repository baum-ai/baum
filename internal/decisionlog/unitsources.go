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
	PartImages       = "images"
	PartDescription  = "description"
	PartKeyDecisions = "key_decisions"
	PartPullRequests = "pull_requests"
)

// sessionParts are the parts of a session's evidence, in order.
var sessionParts = []string{PartPrompts, PartDecisions, PartImages}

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
// root session (masked for secrets), the session's current decisions and how
// many images were pasted with its prompts. It adds no members.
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
// never recorded has its prompts, decisions and images listed as missing;
// one whose transcript cannot be read, its prompts and images; one without
// captured decisions, its decisions. Only a store error or cancellation
// fails.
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
	images, readable := 0, false
	if graph != nil {
		var err error
		if images, readable, err = loc.PromptImages(graph); err != nil {
			readable = false
		}
	}
	if readable {
		fmt.Fprintf(&text, "Images pasted with the prompts: %d\n", images)
	}
	_, noPrompts := signals.Missing[SignalPrompts]
	// Decisions of an earlier extraction, a later capture skipped, may miss
	// the session's latest turns: they are shown and still named missing.
	_, staleDecisions := signals.Missing[SignalDecisions]
	missing := map[string]bool{PartPrompts: noPrompts, PartDecisions: staleDecisions || signals.Decisions == nil, PartImages: !readable}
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
		fmt.Fprintf(&text, "\n## Decisions\n\n%s", reviewgroups.Clip(list.String(), maxEvidenceDecisions))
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
			fmt.Fprintf(&text, "\n%d. %s\n", i+1, reviewgroups.Clip(strings.TrimSpace(masked), maxEvidencePrompt))
		}
	}
	out.Text = reviewgroups.Clip(text.String(), reviewgroups.MaxEvidenceText)
	return out, nil
}

// FeatureSource is the review unit source for features: the features of the
// feature log that hold the unit's pull requests or sessions, and its feature
// members, as the Timeline shows them. Each gets its description, key
// decisions and its other pull requests with their summaries. It adds no
// members. A repository the Timeline does not serve has none.
type FeatureSource struct{ Timeline *Timeline }

// Name is the source's name.
func (FeatureSource) Name() string { return "feature" }

// Gather reads the unit's features, up to eight. A feature member that is
// unknown, archived or of another repository has its description, key
// decisions and pull requests listed as missing; a feature whose text the
// feature log has not written, its description. Only a store or registry
// error or cancellation fails.
func (x FeatureSource) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	got := reviewgroups.Gathered{}
	t := x.Timeline
	missing := func(id string) {
		got.Evidence = append(got.Evidence, reviewgroups.Evidence{Member: reviewgroups.Ref{Type: reviewgroups.MemberFeature, ID: id},
			Missing: []string{PartDescription, PartKeyDecisions, PartPullRequests}})
	}
	repository, err := t.allowed(ctx, unit.Repository)
	if errors.Is(err, errTimelineRepository) {
		for _, m := range unit.Members {
			if m.Type == reviewgroups.MemberFeature {
				missing(m.ID)
			}
		}
		return got, nil
	}
	if err != nil {
		return got, err
	}
	// in names, by feature, the unit's members it holds.
	in := map[string][]string{}
	var ids []string
	add := func(id, member string) {
		if _, seen := in[id]; !seen {
			ids = append(ids, id)
		}
		if member != "" {
			in[id] = append(in[id], member)
		} else if in[id] == nil {
			in[id] = []string{}
		}
	}
	pulls := map[int]bool{}
	for _, m := range unit.Members {
		switch m.Type {
		case reviewgroups.MemberFeature:
			resolved, err := t.Store.ResolveFeature(ctx, m.ID)
			switch {
			case errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrMergeChain) || err == nil && (resolved.Archived || !strings.EqualFold(resolved.Repository, repository)):
				missing(m.ID)
			case err != nil:
				return got, err
			default:
				add(resolved.ID, "")
			}
		case reviewgroups.MemberPullRequest:
			if number, err := strconv.Atoi(m.ID); err == nil {
				pulls[number] = true
			}
		}
	}
	version, err := liveVersion(ctx, t.Store.db, repository, false, t.Store.now())
	if err != nil || version == 0 {
		return got, err
	}
	for _, m := range unit.Members {
		var rows *sql.Rows
		var err error
		switch number, _ := strconv.Atoi(m.ID); m.Type {
		case reviewgroups.MemberPullRequest:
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
			add(pair[0], pair[1])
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
			missing(id)
			continue
		}
		evidence, err := t.featureEvidence(ctx, snap, f, in[id], pulls)
		if err != nil {
			return got, err
		}
		got.Evidence = append(got.Evidence, evidence)
	}
	return got, nil
}

// featureEvidence is a feature's evidence: the unit's members it holds, its
// status and description, its key decisions, and its pull requests that are
// not the unit's, with their summaries.
func (t *Timeline) featureEvidence(ctx context.Context, snap *timelineSnapshot, f *snapshotFeature, members []string, unitPulls map[int]bool) (reviewgroups.Evidence, error) {
	out := reviewgroups.Evidence{Member: reviewgroups.Ref{Type: reviewgroups.MemberFeature, ID: f.row.ID}, Title: "Feature " + f.row.ID}
	var text strings.Builder
	if len(members) > 0 {
		fmt.Fprintf(&text, "Holds this unit's %s\n", strings.Join(members, ", "))
	}
	fmt.Fprintf(&text, "Status: %s\n", f.row.Status)
	if f.row.Title != nil && *f.row.Title != "" {
		out.Title = *f.row.Title
		fmt.Fprintf(&text, "\n## Description\n\n%s\n", strings.TrimSpace(*f.row.Description))
	} else {
		out.Missing = append(out.Missing, PartDescription)
	}
	text.WriteString("\n## Key decisions\n\n")
	for _, d := range f.row.KeyDecisions {
		fmt.Fprintf(&text, "- %s: %s\n", d.Category, d.Summary)
	}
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
		fmt.Fprintf(&text, "- #%d %s (%s)", p.Number, p.Title, state)
		if p.Summary != nil {
			fmt.Fprintf(&text, ": %s", reviewgroups.Clip(strings.TrimSpace(*p.Summary), maxEvidenceSummary))
		}
		text.WriteString("\n")
	}
	out.Text = reviewgroups.Clip(text.String(), reviewgroups.MaxEvidenceText)
	return out, nil
}

var (
	_ reviewgroups.Source = (*SessionSource)(nil)
	_ reviewgroups.Source = FeatureSource{}
)
