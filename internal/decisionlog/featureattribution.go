package decisionlog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/features"
)

const attributionVersion = "feature-attribution-repository-v1"
const StageAttribution = "feature_attribution"

// fallbackVersion is the context version of a feature_decision row placed by
// file evidence (resolveDecision) rather than by a semantic answer, so it is
// never read as one.
const fallbackVersion = "file-support-v1"

const attributionSchema = `CREATE TABLE IF NOT EXISTS feature_decision(
 version_id INTEGER NOT NULL,repository TEXT NOT NULL,decision_id TEXT NOT NULL,input_hash TEXT NOT NULL,
 context_version TEXT NOT NULL,feature_id TEXT NOT NULL,pull_number INTEGER NOT NULL,key_eligible INTEGER NOT NULL,
 reason TEXT NOT NULL,source_json TEXT NOT NULL,PRIMARY KEY(version_id,repository,decision_id));
 CREATE INDEX IF NOT EXISTS feature_decision_feature ON feature_decision(version_id,repository,feature_id);`

const attributionPrompt = `Classify each supplied captured decision against the eligible feature candidates using its meaning, explicit human/agent choice, quoted evidence, cited turns and linked commit/PR evidence. Read the pinned repository source where relevant. Feature scopes describe purpose and exclusions at their recorded map revision. Commit links and shared files are supporting evidence, not proof that unrelated choices share an outcome.
Return each supplied decision_id exactly once. Choose only a supplied feature_id, or empty feature_id with a reason when irrelevant, ambiguous or unsupported. In particular, a choice about one outcome does not belong to another feature merely because that feature dominates a shared session. A unique purpose may support an assignment even without a cited file; equal file overlap between independent outcomes does not decide it. Never guess the dominant, earliest or most recent feature. pull_number is 0 unless a supplied PR of the chosen feature is supported by the decision's evidence.
key_eligible is true only for a consequential choice directly relevant to that feature: product behavior, interface, architecture, data model, a substantive implementation tradeoff or deliberate repository policy. Preserve explicit human choices. Routine agent housekeeping, publishing/running tests, lint/build checks, preparing PRs, bookkeeping and completion reports are not highlights. Distinguish performing tests from deliberately choosing a new testing policy. Unresolved or superseded decisions are never key eligible. Zero eligible decisions is valid. Explain both relevance and significance in reason. Do not change decision IDs or citations.`

type decisionResolution struct {
	DecisionID  string `json:"decision_id"`
	FeatureID   string `json:"feature_id"`
	Pull        int    `json:"pull_number"`
	KeyEligible bool   `json:"key_eligible"`
	Reason      string `json:"reason"`
	Hash        string `json:"-"`
}
type attributionPull struct {
	Number            int
	Title, Body, Head string
	Commits, Paths    []string
}
type attributionCandidate struct {
	ID, Title, Description string
	Scopes                 []FeatureScope
	Pulls                  []attributionPull
}
type attributionInput struct {
	Version         string                    `json:"context_version"`
	Repository      string                    `json:"repository"`
	Source          *SourceContext            `json:"source"`
	DecisionSources map[string]*SourceContext `json:"decision_sources"`
	Candidates      []attributionCandidate    `json:"candidates"`
	Decisions       []Decision                `json:"decisions"`
}
type attributionSet struct {
	Inputs   map[SessionKey]attributionInput
	Resolved map[string]decisionResolution
}

func attributionHash(input attributionInput, d Decision) string {
	input.Decisions = []Decision{d}
	input.DecisionSources = map[string]*SourceContext{d.ID: input.DecisionSources[d.ID]}
	input.Candidates = slices.Clone(input.Candidates)
	for i := range input.Candidates {
		if len(input.Candidates[i].Scopes) == 0 {
			input.Candidates[i].Title = ""
			input.Candidates[i].Description = ""
		}
	}
	data, _ := json.Marshal(input)
	return hash(string(data))
}

// attributionSet reads all resolution inputs together. It is pure storage work:
// it never calls an agent or inspects a clone.
func (s *Store) attributionSet(ctx context.Context, version int64, repository string, keys []SessionKey, current map[SessionKey][]Decision, links map[SessionKey]features.SessionLinks) (attributionSet, error) {
	out := attributionSet{Inputs: map[SessionKey]attributionInput{}, Resolved: map[string]decisionResolution{}}
	if len(keys) == 0 {
		return out, nil
	}
	candidates, err := s.candidateFeatures(ctx, version, repository, time.Time{}, "")
	if err != nil {
		return out, err
	}
	byID := map[string]*candidateFeature{}
	for _, c := range candidates {
		byID[c.ID] = c
	}
	type pullMeta struct{ title, body, head string }
	pulls := map[int]pullMeta{}
	rows, err := s.db.QueryContext(ctx, `SELECT p.number,p.title,p.body,p.head_sha FROM feature_pull fp JOIN pull_request p ON p.repository=fp.repository AND p.number=fp.number WHERE fp.version_id=? AND fp.repository=?`, version, repository)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var n int
		var p pullMeta
		if err = rows.Scan(&n, &p.title, &p.body, &p.head); err != nil {
			_ = rows.Close()
			return out, err
		}
		pulls[n] = p
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return out, err
	}
	sources := map[SessionKey]*SourceContext{}
	var exists bool
	if err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='capture_source')`).Scan(&exists); err != nil {
		return out, err
	}
	if exists {
		set, err := sessionSet(keys)
		if err != nil {
			return out, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT agent,session_id,source_json FROM capture_source WHERE (agent,session_id)`+inSessions, set)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var key SessionKey
			var data string
			var source SourceContext
			if err = rows.Scan(&key.Agent, &key.ID, &data); err == nil {
				err = json.Unmarshal([]byte(data), &source)
			}
			if err != nil {
				_ = rows.Close()
				return out, err
			}
			sources[key] = source.provenance()
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return out, err
		}
	}
	decisionSources := map[string]*SourceContext{}
	if err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='decision_source')`).Scan(&exists); err != nil {
		return out, err
	}
	if exists {
		set, err := sessionSet(keys)
		if err != nil {
			return out, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT ds.decision_id,ds.source_json FROM decision_source ds JOIN current_decision d ON d.decision_id=ds.decision_id WHERE (d.agent,d.session_id)`+inSessions, set)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var id, data string
			var source SourceContext
			if err = rows.Scan(&id, &data); err == nil {
				err = json.Unmarshal([]byte(data), &source)
			}
			if err != nil {
				_ = rows.Close()
				return out, err
			}
			decisionSources[id] = source.provenance()
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return out, err
		}
	}
	for _, key := range keys {
		ownSources := map[string]*SourceContext{}
		for _, d := range current[key] {
			if source := decisionSources[d.ID]; source != nil {
				ownSources[d.ID] = source
			}
		}
		input := attributionInput{DecisionSources: ownSources, Version: attributionVersion, Repository: repository, Source: sources[key], Decisions: current[key]}
		eligible := map[string]bool{}
		for _, p := range links[key].PullRequests {
			eligible[p.FeatureID] = true
		}
		if len(eligible) == 0 && links[key].OwnFeature != "" {
			eligible[links[key].OwnFeature] = true
		}
		for _, id := range mapKeys(eligible) {
			c := byID[id]
			if c == nil {
				continue
			}
			candidate := attributionCandidate{ID: id, Scopes: c.Scopes, Title: c.Title, Description: c.Description}
			// Summarized feature text is output of attribution, not a cache input.
			// Durable scopes and PR text establish purpose without a feedback loop.
			// Legacy display text is shown for context but excluded from the hash.
			if len(c.Scopes) > 0 {
				candidate.Title = c.Scopes[0].Title
				candidate.Description = c.Scopes[0].Purpose
			}
			for _, p := range links[key].PullRequests {
				if p.FeatureID == id {
					meta := pulls[int(p.Number)]
					candidate.Pulls = append(candidate.Pulls, attributionPull{Number: int(p.Number), Title: meta.title, Body: meta.body, Head: meta.head, Commits: p.Commits, Paths: p.Paths})
				}
			}
			slices.SortFunc(candidate.Pulls, func(a, b attributionPull) int { return a.Number - b.Number })
			input.Candidates = append(input.Candidates, candidate)
		}
		out.Inputs[key] = input
		for _, d := range input.Decisions {
			source := input.DecisionSources[d.ID]
			if (d.Repository != "" && d.Repository != repository) || (source != nil && source.Repository != repository) {
				out.Resolved[d.ID] = decisionResolution{DecisionID: d.ID, Reason: "Original decision belongs to a different repository; relevance is unsupported."}
			}
		}
	}
	if err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='feature_decision')`).Scan(&exists); err != nil || !exists {
		return out, err
	}
	stored, err := placements(ctx, s.db, version, repository)
	if err != nil {
		return out, err
	}
	for _, input := range out.Inputs {
		for _, d := range input.Decisions {
			if _, blocked := out.Resolved[d.ID]; blocked {
				continue
			}
			if r := stored[d.ID]; r.version == attributionVersion && r.Hash == attributionHash(input, d) {
				out.Resolved[d.ID] = r.decisionResolution
			}
		}
	}
	return out, nil
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// resolveDecision uses a durable semantic answer when current. Before the
// worker catches up, only unique positive file support is accepted; no commit
// dominance, earliest PR or single-feature shortcut can invent relevance.
func resolveDecision(d Decision, links features.SessionLinks, resolutions map[string]decisionResolution) decisionResolution {
	if r, ok := resolutions[d.ID]; ok {
		return r
	}
	scores := map[string]int{}
	pulls := map[string]map[int]int{}
	for _, p := range links.PullRequests {
		matched := decisions.NewCitedPaths(p.Paths)
		paths := []string{}
		for _, file := range d.Files {
			if _, ok := matched.Match(file); ok {
				paths = append(paths, file)
			}
		}
		if len(paths) == 0 {
			continue
		}
		scores[p.FeatureID] = max(scores[p.FeatureID], len(paths))
		if pulls[p.FeatureID] == nil {
			pulls[p.FeatureID] = map[int]int{}
		}
		pulls[p.FeatureID][int(p.Number)] = len(paths)
	}
	best := 0
	id := ""
	tie := false
	for feature, score := range scores {
		if score > best {
			best, id, tie = score, feature, false
		} else if score == best {
			tie = true
		}
	}
	out := decisionResolution{DecisionID: d.ID, Reason: "no unambiguous semantic resolution"}
	if tie || best == 0 || len(scores) > 1 {
		return out
	}
	out.FeatureID = id
	out.Reason = "unique positive file support; significance pending"
	best = 0
	tie = false
	for n, score := range pulls[id] {
		if score > best {
			best, out.Pull, tie = score, n, false
		} else if score == best {
			tie = true
		}
	}
	if tie {
		out.Pull = 0
	}
	return out
}

// placement is a stored feature_decision row: where the Timeline shows a
// decision.
type placement struct {
	version string
	// answered is the feature of the decision's last semantic answer, which a
	// fallback keeps: that feature's text may cite the decision until the next.
	answered string
	decisionResolution
}

func placements(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, version int64, repository string) (map[string]placement, error) {
	rows, err := collect(func(rows *sql.Rows) (placement, error) {
		var p placement
		return p, rows.Scan(&p.version, &p.answered, &p.DecisionID, &p.Hash, &p.FeatureID, &p.Pull, &p.KeyEligible, &p.Reason)
	})(q.QueryContext(ctx, `SELECT context_version,CASE context_version WHEN ?3 THEN COALESCE(json_extract(source_json,'$.answered'),'') ELSE feature_id END,decision_id,input_hash,feature_id,pull_number,key_eligible,reason FROM feature_decision WHERE version_id=?1 AND repository=?2`, version, repository, fallbackVersion))
	out := make(map[string]placement, len(rows))
	for _, p := range rows {
		out[p.DecisionID] = p
	}
	return out, err
}

func storePlacement(ctx context.Context, tx *sql.Tx, version int64, repository string, p placement, source string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO feature_decision(version_id,repository,decision_id,input_hash,context_version,feature_id,pull_number,key_eligible,reason,source_json) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(version_id,repository,decision_id) DO UPDATE SET input_hash=excluded.input_hash,context_version=excluded.context_version,feature_id=excluded.feature_id,pull_number=excluded.pull_number,key_eligible=excluded.key_eligible,reason=excluded.reason,source_json=excluded.source_json`, version, repository, p.DecisionID, p.Hash, p.version, p.FeatureID, p.Pull, p.KeyEligible, p.Reason, source)
	return err
}

// PlaceDecisions stores where the repository's current decisions, or only
// those of the sessions given, are shown: a decision's semantic answer stands
// while current, else it is placed by file evidence (resolveDecision). It
// writes only the rows that change, and returns how many did.
func (s *Store) PlaceDecisions(ctx context.Context, repository string, sessions ...SessionKey) (int, error) {
	version, err := liveVersion(ctx, s.db, repository, false, s.now())
	if err != nil || version == 0 {
		return 0, err
	}
	return s.placeVersion(ctx, version, repository, sessions...)
}

// placeVersion is PlaceDecisions in the feature version version.
func (s *Store) placeVersion(ctx context.Context, version int64, repository string, sessions ...SessionKey) (int, error) {
	if len(sessions) == 0 {
		var err error
		if sessions, err = s.decidedSessions(ctx, repository); err != nil {
			return 0, err
		}
	}
	_, n, err := s.placeDecisions(ctx, version, repository, sessions)
	return n, err
}

// decidedSessions are the repository's captured sessions with a current
// decision, earliest extracted first.
func (s *Store) decidedSessions(ctx context.Context, repository string) ([]SessionKey, error) {
	return collect(scanSession)(s.db.QueryContext(ctx, `SELECT cs.agent,cs.session_id FROM capture_session cs WHERE cs.repository=? AND EXISTS(SELECT 1 FROM current_decision d WHERE d.agent=cs.agent AND d.session_id=cs.session_id) ORDER BY cs.extracted_at,cs.agent,cs.session_id`, repository))
}

// placeDecisions places the sessions' decisions in version, and returns the
// resolution inputs it read too.
func (s *Store) placeDecisions(ctx context.Context, version int64, repository string, keys []SessionKey) (attributionSet, int, error) {
	var set attributionSet
	before, err := placements(ctx, s.db, version, repository)
	if err != nil {
		return set, 0, err
	}
	current, err := s.currentOf(ctx, keys)
	if err != nil {
		return set, 0, err
	}
	links, err := s.sessionLinksOf(ctx, version, repository, keys)
	if err != nil {
		return set, 0, err
	}
	if set, err = s.attributionSet(ctx, version, repository, keys, current, links); err != nil {
		return set, 0, err
	}
	var changed []placement
	for _, key := range keys {
		for _, d := range current[key] {
			old, stored := before[d.ID]
			p := placement{fallbackVersion, old.answered, resolveDecision(d, links[key], set.Resolved)}
			// Only a current semantic answer has a hash, and it is stored. No
			// row reads as one without a feature.
			if p.Hash == "" && p != old && (stored || p.FeatureID != "") {
				changed = append(changed, p)
			}
		}
	}
	n, err := s.storeFallbacks(ctx, version, repository, before, changed)
	return set, n, err
}

// storeFallbacks stores the placements, except over a row written since
// before was read: a semantic answer, say, is newer. It marks no feature: the
// writers that move a decision to another (a link, a membership, a merge, a
// split or a capture) did, and a stale answer's successor does.
func (s *Store) storeFallbacks(ctx context.Context, version int64, repository string, before map[string]placement, changed []placement) (int, error) {
	if len(changed) == 0 {
		return 0, nil
	}
	written := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now, err := placements(ctx, tx, version, repository)
		if err != nil {
			return err
		}
		for _, p := range changed {
			if now[p.DecisionID] != before[p.DecisionID] {
				continue
			}
			source, err := json.Marshal(map[string]string{"answered": p.answered})
			if err != nil {
				return err
			}
			if err := storePlacement(ctx, tx, version, repository, p, string(source)); err != nil {
				return err
			}
			written++
		}
		return nil
	})
	return written, err
}

type AttributionReport struct {
	Sessions, Decisions int
	Spent               float64
	Stopped             string
}

// AttributeDecisions is a bounded worker stage and is also called by the public
// Summarize entry point. Successful answers are cached, including explicit none.
func (w *FeatureWorker) AttributeDecisions(ctx context.Context, repository, dir string, o FeatureOptions) (AttributionReport, error) {
	report := AttributionReport{}
	r, err := w.newRun(ctx, repository, dir, o)
	if err != nil {
		return report, err
	}
	keys, err := w.Store.decidedSessions(ctx, repository)
	if err != nil {
		return report, err
	}
	// Every decision has its file evidence's placement before any call, and
	// keeps it when the calls back off.
	initial, placed, err := w.Store.placeDecisions(ctx, r.version, repository, keys)
	if err != nil {
		return report, err
	}
	if placed > 0 && w.Changed != nil {
		w.Changed()
	}
	limit := FeatureAttributionRunLimit
	if o.AttributionLimit > 0 {
		limit = o.AttributionLimit
	}
	settled, err := w.Store.settleRows(ctx, r.version, repository)
	if err != nil {
		return report, err
	}
	for _, key := range keys {
		if report.Sessions >= limit {
			break
		}
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if !slices.ContainsFunc(initial.Inputs[key].Decisions, func(d Decision) bool { _, resolved := initial.Resolved[d.ID]; return !d.Superseded && !resolved }) {
			continue
		}
		guardRevision, err := w.Store.revision(ctx, repository)
		if err != nil {
			return report, err
		}
		freshCurrent, err := w.Store.currentOf(ctx, []SessionKey{key})
		if err != nil {
			return report, err
		}
		freshLinks, err := w.Store.sessionLinksOf(ctx, r.version, repository, []SessionKey{key})
		if err != nil {
			return report, err
		}
		freshSet, err := w.Store.attributionSet(ctx, r.version, repository, []SessionKey{key}, freshCurrent, freshLinks)
		if err != nil {
			return report, err
		}
		input := freshSet.Inputs[key]
		pending := []Decision{}
		for _, d := range input.Decisions {
			if !d.Superseded {
				if _, ok := freshSet.Resolved[d.ID]; !ok {
					pending = append(pending, d)
				}
			}
		}
		if len(pending) == 0 || len(input.Candidates) == 0 {
			continue
		}
		pending = pending[:min(len(pending), 40)]
		input.Decisions = pending
		data, err := json.Marshal(input)
		if err != nil {
			return report, err
		}
		trigger := hash(string(data))
		item := key.Agent + "/" + key.ID
		if settled.waiting(StageAttribution, item, trigger, r.now) {
			continue
		}
		report.Sessions++
		if len(data) > 512<<10 {
			if _, err = r.backOff(ctx, StageAttribution, item, trigger, 0, errors.New("semantic attribution input exceeds 512 KiB; decisions remain unresolved")); err != nil {
				return report, err
			}
			continue
		}
		source, err := r.itemSource(ctx, assignItem{Kind: kindSession, Session: key}, placedPull{})
		if err != nil {
			_, err = r.backOff(ctx, StageAttribution, item, trigger, 0, err)
			if err != nil {
				return report, err
			}
			continue
		}
		check := func(data []byte) error { _, err := parseAttribution(data, input); return err }
		request := decisions.ModelRequest{System: attributionPrompt, User: string(data), SchemaName: attributionVersion, Schema: attributionReplySchema(), MaxOutputTokens: 8192}
		result, callErr := r.calls.completeRepository(ctx, o.Backend, o.Model, Attempt{Repository: repository, Stage: StageAttribution, Item: item}, request, source, check)
		source.close()
		if result.Cost != nil {
			report.Spent += *result.Cost
		}
		if result.Skip != "" {
			report.Stopped = result.Skip
			return report, callErr
		}
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if callErr != nil {
			if _, err = r.backOff(ctx, StageAttribution, item, trigger, 1, callErr); err != nil {
				return report, err
			}
			continue
		}
		resolutions, err := parseAttribution(result.JSON, input)
		if err != nil {
			return report, err
		}
		for i := range resolutions {
			resolutions[i].Hash = attributionHash(input, pending[i])
		}
		if err = w.Store.saveAttribution(ctx, r.version, repository, resolutions, input, result.Source, r.now, guardRevision); err != nil {
			return report, err
		}
		report.Decisions += len(resolutions)
	}
	return report, nil
}

func attributionReplySchema() map[string]any {
	str := map[string]any{"type": "string"}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"decisions"}, "properties": map[string]any{"decisions": map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"decision_id", "feature_id", "pull_number", "key_eligible", "reason"}, "properties": map[string]any{"decision_id": str, "feature_id": str, "reason": str, "pull_number": map[string]any{"type": "integer"}, "key_eligible": map[string]any{"type": "boolean"}}}}}}
}
func parseAttribution(data []byte, input attributionInput) ([]decisionResolution, error) {
	var reply struct {
		Decisions []decisionResolution `json:"decisions"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	byID := map[string]decisionResolution{}
	for _, r := range reply.Decisions {
		if _, ok := byID[r.DecisionID]; ok {
			return nil, fmt.Errorf("duplicate decision %s", r.DecisionID)
		}
		if !slices.ContainsFunc(input.Decisions, func(d Decision) bool { return d.ID == r.DecisionID }) {
			return nil, fmt.Errorf("unknown decision %s", r.DecisionID)
		}
		if strings.TrimSpace(r.Reason) == "" {
			return nil, errors.New("attribution requires an evidence reason")
		}
		if r.FeatureID == "" {
			if r.Pull != 0 || r.KeyEligible {
				return nil, errors.New("unresolved decisions cannot have a PR or key eligibility")
			}
		} else {
			index := slices.IndexFunc(input.Candidates, func(c attributionCandidate) bool { return c.ID == r.FeatureID })
			if index < 0 {
				return nil, errors.New("attribution chose an ineligible feature")
			}
			if r.Pull != 0 && !slices.ContainsFunc(input.Candidates[index].Pulls, func(p attributionPull) bool { return p.Number == r.Pull }) {
				return nil, errors.New("attribution chose an unrelated PR")
			}
		}
		byID[r.DecisionID] = r
	}
	if len(byID) != len(input.Decisions) {
		// The repair is told which ones, so it does not have to find them.
		missing := []string{}
		for _, d := range input.Decisions {
			if _, ok := byID[d.ID]; !ok && len(missing) < 10 {
				missing = append(missing, d.ID)
			}
		}
		return nil, fmt.Errorf("attribution must resolve every supplied decision exactly once: %d of %d are missing, among them %s",
			len(input.Decisions)-len(byID), len(input.Decisions), strings.Join(missing, ", "))
	}
	out := make([]decisionResolution, len(input.Decisions))
	for i, d := range input.Decisions {
		out[i] = byID[d.ID]
		if d.Superseded && out[i].KeyEligible {
			return nil, errors.New("superseded decision cannot be a highlight")
		}
	}
	return out, nil
}

func (s *Store) saveAttribution(ctx context.Context, version int64, repository string, resolutions []decisionResolution, fresh attributionInput, source *SourceContext, now time.Time, revision int64) error {
	data, err := json.Marshal(source.provenance())
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var currentRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT revision FROM timeline_revision WHERE repository=?),0)`, repository).Scan(&currentRevision); err != nil {
			return err
		}
		if currentRevision != revision {
			return nil
		}
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM feature_version WHERE id=? AND repository=?`, version, repository).Scan(&state); err != nil {
			return err
		}
		if state == VersionRetired {
			return errVersionRetired
		}
		stored, err := placements(ctx, tx, version, repository)
		if err != nil {
			return err
		}
		dirty := []string{}
		for _, r := range resolutions {
			i := slices.IndexFunc(fresh.Decisions, func(d Decision) bool { return d.ID == r.DecisionID })
			if i < 0 || r.Hash != attributionHash(fresh, fresh.Decisions[i]) {
				continue
			}
			old := stored[r.DecisionID]
			dirty = append(dirty, old.FeatureID, old.answered, r.FeatureID)
			if err = storePlacement(ctx, tx, version, repository, placement{attributionVersion, r.FeatureID, r}, string(data)); err != nil {
				return err
			}
		}
		dirty = slices.DeleteFunc(dirty, func(id string) bool { return id == "" })
		return markAttributed(ctx, tx, dirty, now)
	})
}

// markAttributed puts the features' text behind their newly attributed
// decisions without restarting the FeatureQuiet debounce (changed_at), which
// waits on membership. Otherwise each batch of an attribution backlog would
// hold the feature's summary back until the whole backlog drained.
func markAttributed(ctx context.Context, tx *sql.Tx, ids []string, now time.Time) error {
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if _, err := tx.ExecContext(ctx, `UPDATE feature SET membership_version=membership_version+1, dirty_since=COALESCE(dirty_since, ?1),
updated_at=?1 WHERE id=?2`, now.UnixMilli(), id); err != nil {
			return err
		}
	}
	return nil
}

func hash(text string) string { sum := sha256.Sum256([]byte(text)); return hex.EncodeToString(sum[:]) }
