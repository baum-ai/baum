package decisionlog

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/baum-ai/baum/features/consolidate"
	"github.com/baum-ai/baum/internal/generate"
)

// Consolidation (README.md, "Consolidation"): the weekly merge of duplicate
// features and split of oversized ones.

// StageConsolidate is the ledger stage of consolidation's calls.
const StageConsolidate = "feature_consolidate"

// assignedByConsolidation marks a pull request or session a merge or split
// moved.
const assignedByConsolidation = "consolidation"

// kindConsolidation is a repository's pass in feature_settle, keyed by the
// features' fingerprint.
const (
	kindConsolidation = "consolidation"
	consolidationItem = "repository"
)

// Outcomes of a consolidation pass besides those of placement.
const (
	ConsolidationDone      = "consolidated"
	ConsolidationNotDue    = "not_due"
	ConsolidationUnchanged = "unchanged"
	ConsolidationWaiting   = "waiting"
)

// ConsolidateReport says what a consolidation pass did; no feature or reply
// text.
type ConsolidateReport struct {
	Repository string `json:"repository"`
	Outcome    string `json:"outcome"`
	// Stopped is the reason a call was not made (a backend or price
	// reason); what was called is still written.
	Stopped  string `json:"stopped,omitempty"`
	Features int    `json:"features"`
	// Merged counts the features merged into another, HeldMerges those the
	// split hold kept apart and InvalidMerges the reply's groups dropped or
	// cut.
	Merged        int `json:"merged"`
	HeldMerges    int `json:"held_merges"`
	InvalidMerges int `json:"invalid_merges"`
	// Split counts the features split, NewFeatures the parts they made,
	// KeptWhole those the reply kept whole or too large to offer and
	// InvalidSplits those whose reply was invalid or whose call failed.
	Split         int `json:"split"`
	NewFeatures   int `json:"new_features"`
	KeptWhole     int `json:"kept_whole"`
	InvalidSplits int `json:"invalid_splits"`
	// DiscardedMerges counts the merge reply's groups not written because a
	// split call failed or was refused.
	DiscardedMerges int `json:"discarded_merges,omitempty"`
	// Changed counts the merges and splits not written because their
	// features changed after they were read.
	Changed int     `json:"changed"`
	Spent   float64 `json:"spent_usd"`
	Error   string  `json:"error,omitempty"`
}

// Consolidate makes a consolidation pass over the repository's features
// when one is due: at most every FeatureConsolidateEvery, and only when the
// features changed since the last pass (any time with o.Manual).
func (w *FeatureWorker) Consolidate(ctx context.Context, repository, dir string, o FeatureOptions) (ConsolidateReport, error) {
	o.DryRun = false
	r, err := w.newRun(ctx, repository, dir, o)
	if err != nil {
		return ConsolidateReport{Repository: repository}, err
	}
	return r.consolidate(ctx, !o.Manual)
}

// consolidation is a repository's last pass.
func (s *Store) consolidation(ctx context.Context, repository string) (time.Time, string, error) {
	var at sql.NullInt64
	var fingerprint string
	err := s.db.QueryRowContext(ctx, `SELECT last_pass_at, fingerprint FROM feature_consolidation WHERE repository=?`, repository).Scan(&at, &fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, "", nil
	}
	if !at.Valid {
		return time.Time{}, fingerprint, err
	}
	return time.UnixMilli(at.Int64), fingerprint, err
}

// recordConsolidation records a pass over version started at with the
// features' fingerprint then.
func recordConsolidation(ctx context.Context, q querier, version int64, repository, fingerprint string, at time.Time) error {
	// Never for a version a build's switch retired.
	_, err := q.ExecContext(ctx, `INSERT INTO feature_consolidation(repository, last_pass_at, fingerprint)
SELECT ?1, ?2, ?3 WHERE EXISTS (SELECT 1 FROM feature_version WHERE id=?4 AND state != 'retired')
ON CONFLICT(repository) DO UPDATE SET last_pass_at=excluded.last_pass_at, fingerprint=excluded.fingerprint`, repository, at.UnixMilli(), fingerprint, version)
	return err
}

// featuresFingerprint identifies the version's features as consolidation
// reads them: every feature's id, membership and summarized versions and
// merged_into, merged ones included.
func featuresFingerprint(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, version int64, repository string) (string, error) {
	rows, err := collect(func(rows *sql.Rows) (string, error) {
		var id, merged string
		var membership, summarized int64
		err := rows.Scan(&id, &membership, &summarized, &merged)
		return fmt.Sprintf("%s:%d:%d:%s", id, membership, summarized, merged), err
	})(q.QueryContext(ctx, `SELECT id, membership_version, summarized_version, COALESCE(merged_into, '') FROM feature
WHERE version_id=? AND repository=? ORDER BY id`, version, repository))
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	sum.Write([]byte(ConsolidateVersion))
	for _, row := range rows {
		sum.Write([]byte(row + "\n"))
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// consolidationFeature is a feature a pass reads.
type consolidationFeature struct {
	*candidateFeature
	membership, checked int64
	splitFrom           string
	splitAt             time.Time
	sessions            int
	pulls               []consolidationPull
}

// consolidationPull is one of a feature's pull requests as a split reads it.
type consolidationPull struct {
	Number      int
	Title, Body string
	State       string
	Opened      time.Time
	Paths       []string
}

// consolidationFeatures reads the version's features not merged into
// another and active within FeatureCandidateWindow, most recently active
// first, with their pull requests and the sessions in them on their own
// that follow no feature pull request.
func (r *featureRun) consolidationFeatures(ctx context.Context) ([]*consolidationFeature, error) {
	s := r.w.Store
	found, err := s.candidateFeatures(ctx, r.version, r.repository, r.now.Add(-FeatureCandidateWindow), "")
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(f *candidateFeature) bool { return !f.materialized })
	if len(found) == 0 {
		return nil, nil
	}
	byID := map[string]*consolidationFeature{}
	out := make([]*consolidationFeature, 0, len(found))
	for _, f := range found {
		c := &consolidationFeature{candidateFeature: f}
		byID[f.ID] = c
		out = append(out, c)
	}
	type meta struct {
		id, splitFrom       string
		membership, checked int64
		splitAt             int64
		sessions            int
	}
	metas, err := collect(func(rows *sql.Rows) (meta, error) {
		var m meta
		return m, rows.Scan(&m.id, &m.membership, &m.checked, &m.splitFrom, &m.splitAt, &m.sessions)
	})(s.db.QueryContext(ctx, `SELECT f.id, f.membership_version, COALESCE((SELECT checked_version FROM feature_reconcile rc WHERE rc.feature_id=f.id AND rc.version_id=f.version_id AND rc.prompt_version=?3),0), COALESCE(f.split_from, ''), COALESCE(f.split_at, 0),
(SELECT COUNT(*) FROM feature_session fs WHERE fs.feature_id=f.id AND NOT EXISTS (SELECT 1 FROM session_commit sc
  JOIN pull_commit pc ON pc.repository=sc.repository AND pc.sha=sc.sha
  JOIN feature_pull fp ON fp.version_id=f.version_id AND fp.repository=pc.repository AND fp.number=pc.number
  WHERE sc.repository=fs.repository AND sc.agent=fs.agent AND sc.session_id=fs.session_id))
FROM feature f WHERE f.version_id=?1 AND f.repository=?2 AND f.merged_into IS NULL`, r.version, r.repository, ConsolidateVersion))
	if err != nil {
		return nil, err
	}
	for _, m := range metas {
		if c := byID[m.id]; c != nil {
			c.membership, c.checked, c.splitFrom, c.sessions = m.membership, m.checked, m.splitFrom, m.sessions
			if m.splitAt > 0 {
				c.splitAt = time.UnixMilli(m.splitAt)
			}
		}
	}
	type pullRow struct {
		feature string
		pull    consolidationPull
		paths   string
		opened  int64
	}
	pulls, err := collect(func(rows *sql.Rows) (pullRow, error) {
		var p pullRow
		return p, rows.Scan(&p.feature, &p.pull.Number, &p.pull.Title, &p.pull.Body, &p.pull.State, &p.opened, &p.paths)
	})(s.db.QueryContext(ctx, `SELECT fp.feature_id, p.number, p.title, p.body, CASE WHEN p.merged_at IS NOT NULL THEN 'merged' ELSE p.state END,
p.created_at, fp.assigned_paths_json FROM feature_pull fp JOIN pull_request p ON p.repository=fp.repository AND p.number=fp.number
WHERE fp.version_id=? AND fp.repository=? ORDER BY p.created_at, p.number`, r.version, r.repository))
	if err != nil {
		return nil, err
	}
	for _, p := range pulls {
		c := byID[p.feature]
		if c == nil {
			continue
		}
		if err := json.Unmarshal([]byte(p.paths), &p.pull.Paths); err != nil {
			return nil, err
		}
		p.pull.Opened = time.UnixMilli(p.opened)
		c.pulls = append(c.pulls, p.pull)
	}
	slices.SortFunc(out, func(a, b *consolidationFeature) int {
		return cmp.Or(cmp.Compare(b.last, a.last), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// heldApart reports whether a merge of a and b would undo a split of the
// last FeatureSplitHold: one is a part of the other, or both are parts of
// one split.
func heldApart(a, b *consolidationFeature, now time.Time) bool {
	recent := func(f *consolidationFeature) bool { return f.splitFrom != "" && now.Sub(f.splitAt) < FeatureSplitHold }
	return (recent(a) && a.splitFrom == b.ID) || (recent(b) && b.splitFrom == a.ID) ||
		((recent(a) || recent(b)) && a.splitFrom != "" && a.splitFrom == b.splitFrom)
}

// plannedSplit is a split call's feature and its validated reply.
type plannedSplit struct {
	feature *consolidationFeature
	pulls   []consolidationPull
	parts   *consolidate.Partition
	// checked records the feature as checked: kept whole or too large.
	checked bool
	source  *SourceContext
	// who is the split call's model, for the change record.
	who AreaChange
}

// consolidate makes one pass over the run's version (README.md,
// "Consolidation"); gated, only when one is due. Every call is made before
// anything is written.
func (r *featureRun) consolidate(ctx context.Context, gated bool) (ConsolidateReport, error) {
	s := r.w.Store
	report := ConsolidateReport{Repository: r.repository}
	fingerprint, err := featuresFingerprint(ctx, s.db, r.version, r.repository)
	if err != nil {
		return report, err
	}
	if gated {
		last, previous, err := s.consolidation(ctx, r.repository)
		switch {
		case err != nil:
			return report, err
		case !last.IsZero() && r.now.Sub(last) < FeatureConsolidateEvery:
			report.Outcome = ConsolidationNotDue
			return report, nil
		case fingerprint == previous:
			report.Outcome = ConsolidationUnchanged
			return report, nil
		}
		settled, err := s.settleRows(ctx, r.version, r.repository)
		if err != nil {
			return report, err
		}
		if settled.waiting(kindConsolidation, consolidationItem, fingerprint, r.now) {
			report.Outcome = ConsolidationWaiting
			return report, nil
		}
	}
	found, err := r.consolidationFeatures(ctx)
	if err != nil {
		return report, err
	}
	report.Features = len(found)
	addCall := func(result callResult) {
		if result.Cost != nil {
			report.Spent += *result.Cost
		}
	}

	// The merge call.
	var groups []consolidate.Group
	var merger AreaChange
	if len(found) >= 2 {
		inputs := make([]consolidate.Feature, len(found))
		index := map[string]int{}
		for i, f := range found {
			index[f.ID] = i
		}
		pulls := make([][]int, len(found))
		for i, f := range found {
			pulls[i] = pullNumbers(f.pulls, func(p consolidationPull) int { return p.Number })
		}
		linear, err := r.w.Store.linearContext(ctx, r.repository, slices.Concat(pulls...))
		if err != nil {
			return report, err
		}
		for i, f := range found {
			inputs[i] = consolidate.Feature{Title: f.Title, Description: f.Description, Digest: f.Digest, Paths: f.Paths, Sessions: f.sessions}
			inputs[i].Issues, inputs[i].Projects = linear.keys(pulls[i], nil)
			for _, p := range f.pulls {
				inputs[i].PullRequests = append(inputs[i].PullRequests, consolidate.PullRequestTitle{
					Number: int32(p.Number), Title: p.Title, Summary: r.reviewSummary(ctx, p.Number)})
			}
			if j, ok := index[f.splitFrom]; ok && r.now.Sub(f.splitAt) < FeatureSplitHold {
				inputs[i].SplitFrom = &j
			}
		}
		rendered, err := consolidate.RenderMerge(inputs, consolidate.DefaultMaxInputBytes)
		if err != nil {
			return report, err
		}
		version := ConsolidateVersion
		if linear.shown() {
			version = ConsolidateLinearVersion
		}
		request, err := consolidate.Public.Request(version, consolidate.Merge, rendered.Input, FeatureConsolidateOutputTokens)
		if err != nil {
			return report, err
		}
		ids := make([]string, len(found))
		for i, f := range found {
			ids[i] = f.ID
		}
		request.User, _, err = r.contextInput(ctx, request.User, ids)
		if err != nil {
			return report, err
		}
		result, callErr := r.semanticCall(ctx, "",
			Attempt{Repository: r.repository, Stage: StageConsolidate, Item: "merge"}, request, func(data []byte) error { _, _, err := consolidate.ParseMergeReply(data, rendered); return err })
		addCall(result)
		switch {
		case result.Skip != "":
			report.Stopped = result.Skip
			return report, callErr
		case callErr != nil && ctx.Err() != nil:
			return report, ctx.Err()
		case callErr != nil:
			return r.consolidationFailed(ctx, report, fingerprint, map[bool]int{true: 1}[result.Called], callErr)
		}
		var dropped int
		if groups, dropped, err = consolidate.ParseMergeReply(result.JSON, rendered); err != nil {
			// Paid for, and never written.
			return r.consolidationFailed(ctx, report, fingerprint, 1, err)
		}
		report.InvalidMerges = dropped
		merger = AreaChange{Actor: ActorModel, PromptVersion: version, Model: result.Model}
		// The split hold: a duplicate that would undo a recent split, of the
		// survivor or of a duplicate kept before it, is dropped, as is one a
		// person's choices hold apart from the survivor.
		kept := groups[:0]
		for _, g := range groups {
			members := []int{g.Survivor}
			var duplicates []int
			for _, d := range g.Duplicates {
				held, err := mergeHeld(ctx, s.db, r.version, found[g.Survivor].ID, found[d].ID)
				if err != nil {
					return report, err
				}
				if held || slices.ContainsFunc(members, func(m int) bool { return heldApart(found[m], found[d], r.now) }) {
					report.HeldMerges++
					continue
				}
				members, duplicates = append(members, d), append(duplicates, d)
			}
			if len(duplicates) > 0 {
				kept = append(kept, consolidate.Group{Survivor: g.Survivor, Duplicates: duplicates, Reason: g.Reason})
			}
		}
		groups = kept
	}

	// The split calls, on the features as they will be after the merges.
	after := map[int][]consolidationPull{}
	merged := map[int]bool{}
	for i, f := range found {
		after[i] = f.pulls
	}
	for _, g := range groups {
		merged[g.Survivor] = true
		for _, d := range g.Duplicates {
			after[g.Survivor] = append(after[g.Survivor], found[d].pulls...)
			delete(after, d)
		}
		slices.SortStableFunc(after[g.Survivor], func(a, b consolidationPull) int {
			return cmp.Or(a.Opened.Compare(b.Opened), cmp.Compare(a.Number, b.Number))
		})
	}
	var offered []int
	for i, pulls := range after {
		f := found[i]
		if len(pulls) == 0 || (!merged[i] && f.checked > 0 && f.checked == f.membership) {
			continue
		}
		if len(pulls) >= 2 {
			offered = append(offered, i)
		}
	}
	slices.SortFunc(offered, func(a, b int) int {
		return cmp.Or(cmp.Compare(len(after[b]), len(after[a])), cmp.Compare(found[a].ID, found[b].ID))
	})
	var splits []plannedSplit
	slots := 0
	for _, i := range offered {
		if retired, err := r.retired(ctx); err != nil {
			return report, err
		} else if retired {
			report.Stopped = ReasonVersionRetired
			return report, nil
		}
		if slots >= FeatureMaxSplits {
			break
		}
		f, pulls := found[i], after[i]
		input := consolidate.SplitInput{Title: f.Title, Description: f.Description}
		linear, err := r.w.Store.linearContext(ctx, r.repository, pullNumbers(pulls, func(p consolidationPull) int { return p.Number }))
		if err != nil {
			return report, err
		}
		for _, p := range pulls {
			input.PullRequests = append(input.PullRequests, consolidate.PullRequest{Number: int32(p.Number), Title: p.Title, Body: p.Body,
				Summary: r.reviewSummary(ctx, p.Number), State: p.State, OpenedAt: p.Opened, Paths: p.Paths, Issues: linear.issues[p.Number]})
		}
		rendered, err := consolidate.RenderSplit(input, consolidate.DefaultMaxInputBytes)
		if errors.Is(err, consolidate.ErrTooLarge) {
			// Takes no slot, and is not offered again until it changes.
			if !merged[i] {
				splits = append(splits, plannedSplit{feature: f, checked: true})
			}
			report.KeptWhole++
			continue
		}
		if err != nil {
			return report, err
		}
		version := ConsolidateVersion
		if linear.shown() {
			version = ConsolidateLinearVersion
		}
		request, err := consolidate.Public.Request(version, consolidate.Split, rendered.Input, FeatureConsolidateOutputTokens)
		if err != nil {
			return report, err
		}
		// A call takes a slot whatever its outcome.
		slots++
		request.User, _, err = r.contextInput(ctx, request.User, []string{f.ID})
		if err != nil {
			return report, err
		}
		result, callErr := r.semanticCall(ctx, f.ID,
			Attempt{Repository: r.repository, Stage: StageConsolidate, Item: kindFeature + ":" + f.ID}, request, func(data []byte) error { _, err := consolidate.ParseSplitReply(data, rendered); return err })
		addCall(result)
		switch {
		case result.Skip != "":
			// A call refused defers the pass: nothing is written, the merges
			// paid for included.
			report.Stopped, report.DiscardedMerges = result.Skip, len(groups)
			if len(groups) > 0 {
				r.w.logger().Warn("feature log: merges discarded, a split call was refused", "repository", r.repository,
					"groups", len(groups), "reason", result.Skip)
			}
			return report, callErr
		case callErr != nil && ctx.Err() != nil:
			return report, ctx.Err()
		case callErr != nil:
			var invalid *generate.Error
			if errors.As(callErr, &invalid) && invalid.Category == generate.CategoryValidation {
				report.InvalidSplits++
				continue
			}
			// A failed call defers the pass too.
			report.DiscardedMerges = len(groups)
			return r.consolidationFailed(ctx, report, fingerprint, map[bool]int{true: 1}[result.Called], callErr)
		}
		partition, err := consolidate.ParseSplitReply(result.JSON, rendered)
		if err != nil {
			// Left whole and offered again once it changes.
			report.InvalidSplits++
			r.w.logger().Warn("feature log: split not made", "repository", r.repository, "error", err)
			continue
		}
		pinned, err := pinnedPulls(ctx, s.db, r.version, r.repository)
		if err != nil {
			return report, err
		}
		partition = keepPinned(partition, pulls, pinned)
		planned := plannedSplit{feature: f, pulls: pulls, checked: len(partition.Parts) == 1, source: result.Source,
			who: AreaChange{Actor: ActorModel, PromptVersion: version, Model: result.Model}}
		if planned.checked {
			report.KeptWhole++
		} else {
			planned.parts = &partition
		}
		splits = append(splits, planned)
	}

	// The writes, each only while its features are as they were read, and
	// none when a build's switch retired the version meanwhile.
	write := context.WithoutCancel(ctx)
	if retired, err := r.retired(write); err != nil {
		return report, err
	} else if retired {
		report.Stopped = ReasonVersionRetired
		return report, nil
	}
	expected := map[string]int64{}
	for _, f := range found {
		expected[f.ID] = f.membership
	}
	for _, g := range groups {
		who := merger
		who.Reason = g.Reason
		for _, d := range g.Duplicates {
			done, err := s.mergeFeature(write, r.version, r.repository, found[g.Survivor].ID, found[d].ID, expected, who, r.now)
			if err != nil {
				return r.consolidationFailed(write, report, fingerprint, 0, err)
			}
			if done {
				report.Merged++
			} else {
				report.Changed++
			}
		}
	}
	for _, planned := range splits {
		f := planned.feature
		if planned.checked {
			if _, err := s.db.ExecContext(write, `INSERT INTO feature_reconcile(feature_id,version_id,prompt_version,checked_version)
SELECT id,version_id,?,membership_version FROM feature WHERE id=? AND membership_version=? AND version_id IN (SELECT id FROM feature_version WHERE state!='retired')
ON CONFLICT(feature_id) DO UPDATE SET prompt_version=excluded.prompt_version,checked_version=excluded.checked_version`, ConsolidateVersion, f.ID, expected[f.ID]); err != nil {
				return r.consolidationFailed(write, report, fingerprint, 0, err)
			}
			continue
		}
		created, err := s.splitFeature(write, r.version, r.repository, f.ID, planned.pulls, *planned.parts, expected, planned.who, r.now, planned.source)
		if err != nil {
			return r.consolidationFailed(write, report, fingerprint, 0, err)
		}
		if created < 0 {
			report.Changed++
			continue
		}
		report.Split++
		report.NewFeatures += created
	}
	report.Outcome = ConsolidationDone
	if err := recordConsolidation(write, s.db, r.version, r.repository, fingerprint, r.now); err != nil {
		return report, err
	}
	r.w.logger().Info("feature consolidation", "repository", r.repository, "outcome", report.Outcome, "features", report.Features,
		"merged", report.Merged, "held_merges", report.HeldMerges, "invalid_merges", report.InvalidMerges, "split", report.Split,
		"invalid_splits", report.InvalidSplits, "changed", report.Changed)
	return report, s.settleItem(write, r.version, r.repository, kindConsolidation, consolidationItem, fingerprint, "")
}

// consolidationFailed backs the pass off, counting failed calls against the
// fingerprint.
func (r *featureRun) consolidationFailed(ctx context.Context, report ConsolidateReport, fingerprint string, failed int, cause error) (ConsolidateReport, error) {
	var err error
	report.Error = cause.Error()
	report.Outcome, err = r.backOff(ctx, kindConsolidation, consolidationItem, fingerprint, failed, cause)
	return report, err
}

// markExpected marks the features (markFeatures) and moves on the
// membership version a later write of the pass expects of each one still at
// the version expected.
func markExpected(ctx context.Context, tx *sql.Tx, ids []string, expected map[string]int64, now time.Time) error {
	before := map[string]int64{}
	for _, id := range ids {
		var v int64
		if err := tx.QueryRowContext(ctx, `SELECT membership_version FROM feature WHERE id=?`, id).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		before[id] = v
	}
	if err := markFeatures(ctx, tx, ids, now); err != nil {
		return err
	}
	for id, v := range before {
		if want, ok := expected[id]; ok && want == v {
			expected[id] = v + 1
		}
	}
	return nil
}

// movedSessionFeatures are the features of the sessions linked to the pull
// requests numbers' commits.
func movedSessionFeatures(ctx context.Context, tx *sql.Tx, version int64, repository string, numbers []int) ([]string, error) {
	var sessions []SessionKey
	for _, n := range numbers {
		linked, err := collect(scanSession)(tx.QueryContext(ctx, `SELECT DISTINCT sc.agent, sc.session_id FROM pull_commit pc
JOIN session_commit sc ON sc.repository=pc.repository AND sc.sha=pc.sha WHERE pc.repository=? AND pc.number=?`, repository, n))
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, linked...)
	}
	return sessionFeatures(ctx, tx, version, repository, sessions)
}

// writable reports whether version may still be written: a build's switch
// has not retired it.
func writable(ctx context.Context, tx *sql.Tx, version int64) (bool, error) {
	var state string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM feature_version WHERE id=?`, version).Scan(&state); err != nil {
		return false, err
	}
	return state != VersionRetired, nil
}

// mergeFeature merges duplicate into survivor while both are at the
// membership versions expected and neither is merged: its pull requests and
// sessions move to the survivor as consolidation's, it points at the
// survivor (as do the features merged into it), and a more recent split
// origin passes to the survivor. A duplicate holding a pull request or text
// a person pinned or an area they set that is not also the survivor's, or a
// pair a person held apart, is not merged. It is a change record by who,
// with what an undo needs. It reports whether it merged.
func (s *Store) mergeFeature(ctx context.Context, version int64, repository, survivor, duplicate string, expected map[string]int64, who AreaChange, now time.Time) (bool, error) {
	done := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if live, err := writable(ctx, tx, version); err != nil || !live {
			return err
		}
		for _, id := range []string{survivor, duplicate} {
			var membership int64
			var into sql.NullString
			err := tx.QueryRowContext(ctx, `SELECT membership_version, merged_into FROM feature WHERE id=? AND version_id=?`, id, version).Scan(&membership, &into)
			if errors.Is(err, sql.ErrNoRows) || err == nil && (into.Valid || membership != expected[id]) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		// The pass checked this before its calls; a person may have changed
		// it since.
		if held, err := mergeHeld(ctx, tx, version, survivor, duplicate); err != nil || held {
			return err
		}
		// What an undo needs: each member's assignment and the survivor's
		// split origin as they were before.
		type movedPull struct {
			Number     int    `json:"number"`
			AssignedBy string `json:"assigned_by"`
			AssignedAt int64  `json:"assigned_at"`
		}
		type movedSession struct {
			Session    string `json:"session"`
			AssignedAt int64  `json:"assigned_at"`
		}
		pulls, err := collect(func(rows *sql.Rows) (movedPull, error) {
			var p movedPull
			return p, rows.Scan(&p.Number, &p.AssignedBy, &p.AssignedAt)
		})(tx.QueryContext(ctx, `SELECT number, assigned_by, assigned_at FROM feature_pull WHERE version_id=? AND feature_id=? ORDER BY number`, version, duplicate))
		if err != nil {
			return err
		}
		moved := make([]int, len(pulls))
		for i, p := range pulls {
			moved[i] = p.Number
		}
		linked, err := movedSessionFeatures(ctx, tx, version, repository, moved)
		if err != nil {
			return err
		}
		sessions, err := collect(func(rows *sql.Rows) (movedSession, error) {
			var m movedSession
			return m, rows.Scan(&m.Session, &m.AssignedAt)
		})(tx.QueryContext(ctx, `SELECT agent || '/' || session_id, assigned_at FROM feature_session WHERE version_id=? AND feature_id=? ORDER BY agent, session_id`, version, duplicate))
		if err != nil {
			return err
		}
		var survivorSplit struct {
			From string `json:"from"`
			At   int64  `json:"at"`
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(split_from, ''), COALESCE(split_at, 0) FROM feature WHERE id=?`, survivor).Scan(&survivorSplit.From, &survivorSplit.At); err != nil {
			return err
		}
		aliases, err := collect(scanString)(tx.QueryContext(ctx, `SELECT id FROM feature WHERE merged_into=? ORDER BY id`, duplicate))
		if err != nil {
			return err
		}
		var survivorTitle, duplicateTitle string
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT title FROM feature WHERE id=?), (SELECT title FROM feature WHERE id=?)`, survivor, duplicate).Scan(&survivorTitle, &duplicateTitle); err != nil {
			return err
		}
		for _, query := range []string{
			`UPDATE feature_pull SET feature_id=?1, assigned_by=?3, assigned_at=?4 WHERE version_id=?5 AND feature_id=?2`,
			`UPDATE feature_session SET feature_id=?1, assigned_at=?4 WHERE version_id=?5 AND feature_id=?2`,
			`UPDATE feature SET merged_into=?1 WHERE id=?2 OR merged_into=?2`,
			`UPDATE feature SET split_from=d.split_from, split_at=d.split_at FROM feature d
WHERE feature.id=?1 AND d.id=?2 AND d.split_at > COALESCE(feature.split_at, 0) AND d.split_from != ?1`,
		} {
			if _, err := tx.ExecContext(ctx, query, survivor, duplicate, assignedByConsolidation, now.UnixMilli(), version); err != nil {
				return err
			}
		}
		done = true
		who.Kind = ChangeFeatureMerged
		if err := addChange(ctx, tx, repository, who, map[string]any{"survivor": survivor, "duplicate": duplicate,
			"titles": map[string]string{"survivor": survivorTitle, "duplicate": duplicateTitle},
			"pulls":  orEmpty(pulls), "sessions": orEmpty(sessions), "aliases": orEmpty(aliases), "survivor_split": survivorSplit}, now); err != nil {
			return err
		}
		return markExpected(ctx, tx, append([]string{survivor, duplicate}, linked...), expected, now)
	})
	return done, err
}

// splitFeature splits the feature into the partition's parts while it is
// at the membership version expected and holds exactly the pull requests
// pulls the partition places: the largest part keeps its id, and every
// other part becomes a new feature with the part's text, recording the
// feature split from and when, its pull requests moved as consolidation's
// at the head and paths they were placed with. Sessions in the feature on
// their own stay with it. Pull requests a person pinned stay with the
// keeper, as does text a person pinned; an area a person set
// holds for every part. A split left with one part (by a pin since the pass
// planned it) is not made. Each part is recorded as checked, so it is not
// offered again until it changes. It is a change record by who, with the feature's text before
// and the parts, for an undo. It returns the new features, -1 when the
// feature changed or no split is left.
func (s *Store) splitFeature(ctx context.Context, version int64, repository, id string, pulls []consolidationPull, partition consolidate.Partition,
	expected map[string]int64, who AreaChange, now time.Time, sources ...*SourceContext) (int, error) {
	created := -1
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if live, err := writable(ctx, tx, version); err != nil || !live {
			return err
		}
		var membership int64
		var into sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT membership_version, merged_into FROM feature WHERE id=? AND version_id=?`, id, version).Scan(&membership, &into)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (into.Valid || membership != expected[id]) {
			return nil
		}
		if err != nil {
			return err
		}
		held, err := collect(scanInt)(tx.QueryContext(ctx, `SELECT number FROM feature_pull WHERE version_id=? AND feature_id=? ORDER BY number`, version, id))
		if err != nil {
			return err
		}
		want := make([]int, len(pulls))
		for i, p := range pulls {
			want[i] = p.Number
		}
		if slices.Sort(want); !slices.Equal(held, want) {
			return nil
		}
		pinned, err := pinnedPulls(ctx, tx, version, repository)
		if err != nil {
			return err
		}
		if partition = keepPinned(partition, pulls, pinned); len(partition.Parts) < 2 {
			return nil
		}
		var previous struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			// The area a person set, which the parts start with.
			AreaOverride string `json:"area_override,omitempty"`
		}
		if err := tx.QueryRowContext(ctx, `SELECT title, description, area_override FROM feature WHERE id=?`, id).
			Scan(&previous.Title, &previous.Description, &previous.AreaOverride); err != nil {
			return err
		}
		ids := []string{id}
		partIDs := make([]string, len(partition.Parts))
		partIDs[partition.Keeper] = id
		keeper := partition.Parts[partition.Keeper]
		if _, err := tx.ExecContext(ctx, `UPDATE feature SET title=`+unlessPinned("title", "?1")+`,description=`+unlessPinned("description", "?2")+`,
digest='',summary_input_hash='',key_decisions_json='[]' WHERE id=?3`, keeper.Title, keeper.Description, id); err != nil {
			return err
		}
		var moved []int
		for i, part := range partition.Parts {
			if i == partition.Keeper {
				continue
			}
			part := part
			newID := uuid.NewString()
			if _, err := tx.ExecContext(ctx, `INSERT INTO feature(id, version_id, repository, title, description, split_from, split_at, changed_at, created_at, updated_at, area_override)
VALUES (?1,?2,?3,?4,?5,?6,?7,?7,?7,?7,?8)`, newID, version, repository, part.Title, part.Description, id, now.UnixMilli(), previous.AreaOverride); err != nil {
				return err
			}
			ids = append(ids, newID)
			partIDs[i] = newID
			for _, index := range part.PullRequests {
				number := pulls[index].Number
				moved = append(moved, number)
				if _, err := tx.ExecContext(ctx, `UPDATE feature_pull SET feature_id=?, assigned_by=?, assigned_at=? WHERE version_id=? AND repository=? AND number=?`,
					newID, assignedByConsolidation, now.UnixMilli(), version, repository, number); err != nil {
					return err
				}
			}
		}
		linked, err := movedSessionFeatures(ctx, tx, version, repository, moved)
		if err != nil {
			return err
		}
		if err := markExpected(ctx, tx, append(slices.Clone(ids), linked...), expected, now); err != nil {
			return err
		}
		for _, part := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE feature SET split_checked_version=membership_version WHERE id=?`, part); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO feature_reconcile(feature_id,version_id,prompt_version,checked_version) SELECT id,version_id,?,membership_version FROM feature WHERE id=? ON CONFLICT(feature_id) DO UPDATE SET prompt_version=excluded.prompt_version,checked_version=excluded.checked_version`, ConsolidateVersion, part); err != nil {
				return err
			}
		}
		var source *SourceContext
		if len(sources) > 0 {
			source = sources[0]
		}
		if err := rehomeSplitScopes(ctx, tx, version, repository, id, pulls, partition, partIDs, source); err != nil {
			return err
		}
		type part struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Pulls []int  `json:"pulls"`
		}
		parts := make([]part, len(partition.Parts))
		for i, p := range partition.Parts {
			parts[i] = part{ID: partIDs[i], Title: p.Title, Pulls: []int{}}
			for _, index := range p.PullRequests {
				parts[i].Pulls = append(parts[i].Pulls, pulls[index].Number)
			}
		}
		who.Kind = ChangeFeatureSplit
		who.Reason = cmp.Or(who.Reason, fmt.Sprintf("Split into %s", featureCount(len(parts))))
		if err := addChange(ctx, tx, repository, who, map[string]any{"feature": id, "previous": previous, "parts": parts}, now); err != nil {
			return err
		}
		created = len(ids) - 1
		return nil
	})
	return created, err
}

// mergeHeld reports whether a person's choices hold duplicate apart from
// survivor: the duplicate holds a pull request they pinned, text they set or
// an area they set that is not also set for the survivor, one of either's
// pull requests was rejected from the other, or they said the two are not
// one feature. Rejected features are followed to the features they were
// merged into.
func mergeHeld(ctx context.Context, q scopeQuerier, version int64, survivor, duplicate string) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM feature_pull fp JOIN feature_pull_pin pin
  ON pin.version_id=fp.version_id AND pin.repository=fp.repository AND pin.number=fp.number WHERE fp.version_id=?1 AND fp.feature_id=?3)
OR EXISTS (SELECT 1 FROM feature f, json_each(f.pinned_json) WHERE f.id=?3)
OR EXISTS (SELECT 1 FROM feature f, feature s WHERE f.id=?3 AND s.id=?2 AND f.area_override NOT IN ('', s.area_override))
OR EXISTS (SELECT 1 FROM feature_pull fp JOIN feature_rejection r ON r.version_id=fp.version_id AND r.repository=fp.repository
  AND r.kind=?4 AND r.item=CAST(fp.number AS TEXT) LEFT JOIN feature rf ON rf.id=r.rejected_feature
  WHERE fp.version_id=?1 AND fp.feature_id=?3 AND COALESCE(rf.merged_into, r.rejected_feature)=?2)
OR EXISTS (SELECT 1 FROM feature_pull fp JOIN feature_rejection r ON r.version_id=fp.version_id AND r.repository=fp.repository
  AND r.kind=?4 AND r.item=CAST(fp.number AS TEXT) LEFT JOIN feature rf ON rf.id=r.rejected_feature
  WHERE fp.version_id=?1 AND fp.feature_id=?2 AND COALESCE(rf.merged_into, r.rejected_feature)=?3)
OR EXISTS (SELECT 1 FROM feature_rejection r LEFT JOIN feature a ON a.id=r.item LEFT JOIN feature b ON b.id=r.rejected_feature
  WHERE r.version_id=?1 AND r.kind=?5 AND (COALESCE(a.merged_into, r.item)=?2 AND COALESCE(b.merged_into, r.rejected_feature)=?3
    OR COALESCE(a.merged_into, r.item)=?3 AND COALESCE(b.merged_into, r.rejected_feature)=?2))`,
		version, survivor, duplicate, kindPull, kindFeature).Scan(&held)
	return held, err
}

// pinnedPulls are the pull requests a person pinned in the version.
func pinnedPulls(ctx context.Context, q scopeQuerier, version int64, repository string) ([]int, error) {
	return collect(scanInt)(q.QueryContext(ctx, `SELECT number FROM feature_pull_pin WHERE version_id=? AND repository=?`, version, repository))
}

// keepPinned moves the pinned pull requests of the partition's other parts
// to its keeper and drops the parts left without any.
func keepPinned(partition consolidate.Partition, pulls []consolidationPull, pinned []int) consolidate.Partition {
	if len(pinned) == 0 {
		return partition
	}
	keeper := slices.Clone(partition.Parts[partition.Keeper].PullRequests)
	out := consolidate.Partition{}
	for i, part := range partition.Parts {
		if i != partition.Keeper {
			part.PullRequests = slices.DeleteFunc(slices.Clone(part.PullRequests), func(index int) bool {
				if slices.Contains(pinned, pulls[index].Number) {
					keeper = append(keeper, index)
					return true
				}
				return false
			})
			if len(part.PullRequests) == 0 {
				continue
			}
		} else {
			out.Keeper = len(out.Parts)
		}
		out.Parts = append(out.Parts, part)
	}
	slices.Sort(keeper)
	out.Parts[out.Keeper].PullRequests = keeper
	return out
}

// ResolvedFeature is what a link to a feature shows.
type ResolvedFeature struct {
	// ID is the feature, followed to the one it was merged into and, over a
	// rebuild, the one it was carried over to.
	ID         string `json:"id"`
	Repository string `json:"repository"`
	// Archived is a feature of a retired version carried over to none.
	Archived bool `json:"archived,omitempty"`
	// Rebuilt is a feature carried over and not merged into another since
	// or before: ID is the same feature, as a rebuild made it.
	Rebuilt bool `json:"rebuilt,omitempty"`
}

// ErrMergeChain is a feature merged into others too many times over to
// follow: a broken chain.
var ErrMergeChain = errors.New("merged too many times over")

// ResolveFeature is the feature a link to id shows: followed to the feature
// it was merged into and, when its version was retired, the one a rebuild
// carried it over to; archived without one.
// sql.ErrNoRows for an unknown feature or one of a version being built.
func (s *Store) ResolveFeature(ctx context.Context, id string) (ResolvedFeature, error) {
	var out ResolvedFeature
	carried := false
	for merges := 0; merges < 16; {
		var into sql.NullString
		var state string
		if err := s.db.QueryRowContext(ctx, `SELECT f.repository, f.merged_into, v.state FROM feature f JOIN feature_version v ON v.id=f.version_id
WHERE f.id=?`, id).Scan(&out.Repository, &into, &state); err != nil {
			return out, err
		}
		if state == VersionBuilding {
			return out, sql.ErrNoRows
		}
		out.ID, out.Archived, out.Rebuilt = id, state == VersionRetired, carried && merges == 0
		if into.Valid {
			id, merges = into.String, merges+1
			continue
		}
		next, merged, err := carriedTo(ctx, s.db, id)
		if err != nil || next == id {
			return out, err
		}
		if merged {
			merges++
		}
		id, carried = next, true
	}
	return out, fmt.Errorf("feature %s: %w", strconv.Quote(id), ErrMergeChain)
}
