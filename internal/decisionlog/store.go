// Package decisionlog captures the decisions of the coding-agent sessions on
// this machine and keeps them in a private local store. See README.md.
package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/appdb"
)

// Coverage of a session.
const (
	CoverageExtracted = "extracted"
	CoverageSkipped   = "skipped"
)

// Attempt states.
const (
	AttemptPending   = "pending"
	AttemptSucceeded = "succeeded"
	AttemptFailed    = "failed"
	AttemptAbandoned = "abandoned"
)

// StageCapture is the ledger stage of a decision capture's call.
const StageCapture = "capture"

const schema = `
CREATE TABLE IF NOT EXISTS capture_session(
  agent TEXT NOT NULL, session_id TEXT NOT NULL,
  repository TEXT NOT NULL DEFAULT '', branch TEXT NOT NULL DEFAULT '', transcript_path TEXT NOT NULL DEFAULT '',
  fingerprint TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL DEFAULT '', prefix_hash TEXT NOT NULL DEFAULT '',
  prompt_version TEXT NOT NULL DEFAULT '', backend TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
  decisions_json TEXT, dropped_json TEXT,
  input_tokens INTEGER NOT NULL DEFAULT 0, cached_input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
  cost_usd REAL, failures INTEGER NOT NULL DEFAULT 0,
  coverage TEXT NOT NULL, skip_reason TEXT NOT NULL DEFAULT '',
  extracted_at INTEGER, updated_at INTEGER NOT NULL,
  PRIMARY KEY(agent, session_id));
CREATE TABLE IF NOT EXISTS decision(
  decision_id TEXT PRIMARY KEY, agent TEXT NOT NULL, session_id TEXT NOT NULL, repository TEXT NOT NULL DEFAULT '',
  ordinal INTEGER NOT NULL, title TEXT NOT NULL, summary TEXT NOT NULL, category TEXT NOT NULL, who TEXT NOT NULL,
  trigger TEXT NOT NULL, rationale TEXT NOT NULL, rejected_alternative TEXT NOT NULL, evidence TEXT NOT NULL,
  superseded INTEGER NOT NULL, turns_json TEXT NOT NULL, first_turn INTEGER NOT NULL, decided_turn INTEGER NOT NULL,
  decided_at INTEGER NOT NULL, branch TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, obsolete_at INTEGER);
CREATE INDEX IF NOT EXISTS decision_session ON decision(agent, session_id);
CREATE VIEW IF NOT EXISTS current_decision AS SELECT * FROM decision WHERE obsolete_at IS NULL;
CREATE TABLE IF NOT EXISTS decision_file(decision_id TEXT NOT NULL, path TEXT NOT NULL, PRIMARY KEY(decision_id, path));
CREATE INDEX IF NOT EXISTS decision_file_path ON decision_file(path);
CREATE TABLE IF NOT EXISTS capture_attempt(
  id INTEGER PRIMARY KEY AUTOINCREMENT, agent TEXT NOT NULL, session_id TEXT NOT NULL, repository TEXT NOT NULL DEFAULT '',
  backend TEXT NOT NULL, model TEXT NOT NULL, mode TEXT NOT NULL, started_at INTEGER NOT NULL, settled_at INTEGER,
  state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', reserved_usd REAL NOT NULL, cost_usd REAL,
  input_tokens INTEGER NOT NULL DEFAULT 0, cached_input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
  rejections INTEGER NOT NULL DEFAULT 0, stage TEXT NOT NULL DEFAULT 'capture', item TEXT);
CREATE INDEX IF NOT EXISTS capture_attempt_session ON capture_attempt(agent, session_id, started_at);
CREATE INDEX IF NOT EXISTS capture_attempt_started ON capture_attempt(started_at);`

const sourceSchema = `
CREATE TABLE IF NOT EXISTS capture_source(agent TEXT NOT NULL, session_id TEXT NOT NULL, source_json TEXT NOT NULL,
  PRIMARY KEY(agent, session_id));
CREATE TABLE IF NOT EXISTS decision_source(decision_id TEXT PRIMARY KEY, source_json TEXT NOT NULL);`

// indexSchema indexes capture_session by repository, which the decisions
// page, its coverage counts, the people count and the feature assigner
// filter on: each reached every session through a scan. The decisions are
// reached through their session (decision_session), so decision needs none:
// an index on its own repository column goes unused, since every query
// filters on the session's.
const indexSchema = `CREATE INDEX IF NOT EXISTS capture_session_repository ON capture_session(repository, extracted_at);`

// Store keeps the sessions' coverage and head extraction, the
// decision log and the ledger of model calls.
type Store struct {
	db  *sql.DB
	now func() time.Time
	// Changed, when set, is called after each write that changes what the
	// app shows: a session's coverage or decisions, or an attempt beginning
	// or settling. The daemon publishes the app's decisions event with it.
	Changed func()
}

func (s *Store) changed(err error) error {
	if err == nil && s.Changed != nil {
		s.Changed()
	}
	return err
}

// OpenOptions choose how Open opens the store.
type OpenOptions struct {
	// AbandonPending settles the attempts a previous run left pending as
	// abandoned. Only the daemon, the one writer that makes calls unattended,
	// sets it.
	AbandonPending bool
	// ReadOnly opens an existing store without writing to it, and an empty
	// in-memory one when there is none, for a dry run.
	ReadOnly bool
}

// Open creates or opens the private store at path, in a 0700 directory.
func Open(path string, o OpenOptions) (*Store, error) {
	if o.ReadOnly {
		return openReadOnly(path)
	}
	db, err := appdb.Open(path, false)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, now: time.Now}
	_, err = db.Exec(schema + sourceSchema + featureSchema + adaptiveSchema + judgmentSchema + attributionSchema + indexSchema + timelineRevisionTable + relevanceSchema + footprintSchema + areaSchema + scopeSchema + unitCallSchema + windowCommitSchema)
	if err == nil {
		err = installTimelineRevision(context.Background(), db)
	}
	if err == nil {
		err = migrateSearch(context.Background(), db)
	}
	if err == nil {
		err = migrateLinear(context.Background(), db)
	}
	if err == nil {
		err = addScopeColumns(db)
	}
	if err == nil {
		err = addColumns(context.Background(), db)
	}
	if err == nil {
		err = s.dropInferredLinks(context.Background())
	}
	if err == nil && o.AbandonPending {
		_, err = db.Exec(`UPDATE capture_attempt SET state=?, settled_at=?, reason='daemon_stopped' WHERE state=?`, AttemptAbandoned, s.now().UnixMilli(), AttemptPending)
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// openReadOnly opens an existing store read-only, or an empty one in memory
// when there is none.
func openReadOnly(path string) (*Store, error) {
	db, err := appdb.Open(path, true)
	if err == nil {
		var tables int
		err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='capture_session'").Scan(&tables)
		if err == nil && tables > 0 {
			return &Store{db: db, now: time.Now}, nil
		}
		_ = db.Close()
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	db, err = sql.Open("sqlite", "file::memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(schema + sourceSchema + featureSchema + adaptiveSchema + judgmentSchema + attributionSchema + indexSchema + timelineRevisionTable + relevanceSchema + footprintSchema + areaSchema + scopeSchema + unitCallSchema + windowCommitSchema)
	if err == nil {
		err = installTimelineRevision(context.Background(), db)
	}
	if err == nil {
		err = migrateSearch(context.Background(), db)
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Session is a captured session's row: its coverage and head extraction.
type Session struct {
	Agent, ID                string
	Repository, Branch, Path string
	Fingerprint              string
	ContentHash, PrefixHash  string
	PromptVersion            string
	Backend, Model           string
	// Decisions are the head extraction's, with IDs; nil when none was made.
	Decisions  []decisions.Decision
	Coverage   string
	SkipReason string
	Failures   int
	UpdatedAt  time.Time
	Source     *SourceContext
}

// Session reads the session's row; false when it has none.
func (s *Store) Session(ctx context.Context, agent, id string) (Session, bool, error) {
	row := Session{Agent: agent, ID: id}
	var head sql.NullString
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT repository, branch, transcript_path, fingerprint, content_hash, prefix_hash, prompt_version,
backend, model, decisions_json, coverage, skip_reason, failures, updated_at FROM capture_session WHERE agent=? AND session_id=?`, agent, id).
		Scan(&row.Repository, &row.Branch, &row.Path, &row.Fingerprint, &row.ContentHash, &row.PrefixHash, &row.PromptVersion,
			&row.Backend, &row.Model, &head, &row.Coverage, &row.SkipReason, &row.Failures, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	row.UpdatedAt = time.UnixMilli(updated)
	if head.Valid {
		if err := json.Unmarshal([]byte(head.String), &row.Decisions); err != nil {
			return Session{}, false, fmt.Errorf("decoding the session's head decisions: %w", err)
		}
	}
	row.Source, err = s.sourceContext(ctx, agent, id)
	if err != nil {
		return Session{}, false, err
	}
	return row, true, nil
}

// Meta is where a session's transcript is and what it belongs to.
type Meta struct {
	Agent, ID          string
	Repository, Branch string
	Path               string
	Fingerprint        string
}

// upsertMeta makes sure the session has a row and records its meta.
func upsertMeta(ctx context.Context, tx *sql.Tx, m Meta, coverage string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO capture_session(agent, session_id, repository, branch, transcript_path, fingerprint, coverage, updated_at)
VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(agent, session_id) DO UPDATE SET repository=excluded.repository, branch=excluded.branch,
transcript_path=excluded.transcript_path, fingerprint=excluded.fingerprint, coverage=excluded.coverage, updated_at=excluded.updated_at`,
		m.Agent, m.ID, m.Repository, m.Branch, m.Path, m.Fingerprint, coverage, now.UnixMilli())
	return err
}

func (s *Store) inTx(ctx context.Context, work func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := work(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Skip records that the session, as fingerprinted, was not extracted and why.
// Its head extraction and decisions stay as they were.
func (s *Store) Skip(ctx context.Context, m Meta, reason string) error {
	return s.changed(s.inTx(ctx, func(tx *sql.Tx) error {
		if err := upsertMeta(ctx, tx, m, CoverageSkipped, s.now()); err != nil {
			return err
		}
		// A session marked failed gets its tries again once it changes.
		_, err := tx.ExecContext(ctx, `UPDATE capture_session SET skip_reason=?1, failures=CASE WHEN ?1=?4 THEN 0 ELSE failures END
WHERE agent=?2 AND session_id=?3`, reason, m.Agent, m.ID, ReasonFailed)
		return err
	}))
}

// Covered records that the head extraction still covers the session as
// fingerprinted (a cache hit): its rendered transcript did not change.
func (s *Store) Covered(ctx context.Context, m Meta) error {
	return s.changed(s.inTx(ctx, func(tx *sql.Tx) error {
		if err := upsertMeta(ctx, tx, m, CoverageExtracted, s.now()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE capture_session SET skip_reason='', failures=0 WHERE agent=? AND session_id=?`, m.Agent, m.ID)
		return err
	}))
}

// SetPath records where the session's transcript is.
func (s *Store) SetPath(ctx context.Context, agent, id, path string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE capture_session SET transcript_path=? WHERE agent=? AND session_id=?`, path, agent, id)
	return err
}

// Failed counts a failed extraction of the session and returns how many
// followed its last success.
func (s *Store) Failed(ctx context.Context, m Meta) (int, error) {
	failures := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO capture_session(agent, session_id, repository, branch, transcript_path, coverage, updated_at)
VALUES (?,?,?,?,?,?,?) ON CONFLICT(agent, session_id) DO NOTHING`, m.Agent, m.ID, m.Repository, m.Branch, m.Path, CoverageSkipped, s.now().UnixMilli())
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `UPDATE capture_session SET failures=failures+1 WHERE agent=? AND session_id=? RETURNING failures`, m.Agent, m.ID).Scan(&failures)
	})
	return failures, err
}

// Extraction is one extraction to save as the session's head.
type Extraction struct {
	Meta
	ContentHash, PrefixHash string
	PromptVersion           string
	Backend, Model          string
	// Decisions all have IDs (decisions.Identified).
	Decisions []decisions.Decision
	Dropped   []decisions.Dropped
	Usage     decisions.Usage
	// Cost is nil when unknown.
	Cost *float64
	// TurnTimes are the times of the root session's turns, by ordinal.
	TurnTimes map[int]time.Time
	Source    *SourceContext
}

// Save makes the extraction the session's head and its decisions the
// session's current ones, as the hosted decision log does: a decision is
// upserted by its ID, so it keeps the row and creation time it had; the
// session's current decisions missing from the new set become obsolete and
// are never deleted. A decision is dated by its first cited turn's time,
// else the date its ID had, else the time of the extraction.
func (s *Store) Save(ctx context.Context, e Extraction) error {
	now := s.now()
	if e.Decisions == nil {
		e.Decisions = []decisions.Decision{}
	}
	head, err := json.Marshal(e.Decisions)
	if err != nil {
		return err
	}
	dropped, err := json.Marshal(e.Dropped)
	if err != nil {
		return err
	}
	return s.changed(s.inTx(ctx, func(tx *sql.Tx) error {
		if err := upsertMeta(ctx, tx, e.Meta, CoverageExtracted, now); err != nil {
			return err
		}
		var cost any
		if e.Cost != nil {
			cost = *e.Cost
		}
		if _, err := tx.ExecContext(ctx, `UPDATE capture_session SET content_hash=?, prefix_hash=?, prompt_version=?, backend=?, model=?,
decisions_json=?, dropped_json=?, input_tokens=?, cached_input_tokens=?, output_tokens=?, cost_usd=?, failures=0, skip_reason='', extracted_at=?
WHERE agent=? AND session_id=?`, e.ContentHash, e.PrefixHash, e.PromptVersion, e.Backend, e.Model, string(head), string(dropped),
			e.Usage.InputTokens, e.Usage.CachedInputTokens, e.Usage.OutputTokens, cost, now.UnixMilli(), e.Agent, e.ID); err != nil {
			return err
		}
		previous := map[string]int64{}
		rows, err := tx.QueryContext(ctx, `SELECT decision_id, decided_at FROM decision WHERE agent=? AND session_id=?`, e.Agent, e.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var at int64
			if err := rows.Scan(&id, &at); err != nil {
				_ = rows.Close()
				return err
			}
			previous[id] = at
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		ids := make([]any, 0, len(e.Decisions)+3)
		ids = append(ids, now.UnixMilli(), e.Agent, e.ID)
		for _, d := range e.Decisions {
			ids = append(ids, d.ID)
		}
		obsolete := `UPDATE decision SET obsolete_at=? WHERE agent=? AND session_id=? AND obsolete_at IS NULL`
		if len(e.Decisions) > 0 {
			obsolete += ` AND decision_id NOT IN (?` + strings.Repeat(",?", len(e.Decisions)-1) + `)`
		}
		if _, err := tx.ExecContext(ctx, obsolete, ids...); err != nil {
			return err
		}
		for i, d := range e.Decisions {
			if d.ID == "" {
				return errors.New("a decision to save has no ID")
			}
			turns, err := json.Marshal(d.Turns)
			if err != nil {
				return err
			}
			first := 0
			if len(d.Turns) > 0 {
				first = d.Turns[0]
			}
			decided := now.UnixMilli()
			if at, ok := e.TurnTimes[first]; ok {
				decided = at.UnixMilli()
			} else if at, ok := previous[d.ID]; ok {
				decided = at
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO decision(decision_id, agent, session_id, repository, ordinal, title, summary, category, who,
trigger, rationale, rejected_alternative, evidence, superseded, turns_json, first_turn, decided_turn, decided_at, branch, created_at, obsolete_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,NULL) ON CONFLICT(decision_id) DO UPDATE SET agent=excluded.agent, session_id=excluded.session_id,
repository=excluded.repository, ordinal=excluded.ordinal, title=excluded.title, summary=excluded.summary, category=excluded.category, who=excluded.who,
trigger=excluded.trigger, rationale=excluded.rationale, rejected_alternative=excluded.rejected_alternative, evidence=excluded.evidence,
superseded=excluded.superseded, turns_json=excluded.turns_json, first_turn=excluded.first_turn, decided_turn=excluded.decided_turn,
decided_at=excluded.decided_at, branch=excluded.branch, obsolete_at=NULL`,
				d.ID, e.Agent, e.ID, e.Repository, i, d.Title, d.Summary, string(d.Category), string(d.Who), string(d.Trigger), d.Rationale,
				d.RejectedAlternative, d.Evidence, d.Superseded, string(turns), first, d.DecidedTurn, decided, e.Branch, now.UnixMilli()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM decision_file WHERE decision_id=?`, d.ID); err != nil {
				return err
			}
			for _, file := range slices.Compact(slices.Sorted(slices.Values(d.Files))) {
				if _, err := tx.ExecContext(ctx, `INSERT INTO decision_file(decision_id, path) VALUES (?,?)`, d.ID, file); err != nil {
					return err
				}
			}
		}
		if e.Source != nil {
			data, err := json.Marshal(e.Source)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO capture_source(agent,session_id,source_json) VALUES (?,?,?)
ON CONFLICT(agent,session_id) DO UPDATE SET source_json=excluded.source_json`, e.Agent, e.ID, string(data)); err != nil {
				return err
			}
			provenance, err := json.Marshal(e.Source.provenance())
			if err != nil {
				return err
			}
			for _, d := range e.Decisions {
				if _, existed := previous[d.ID]; existed {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO decision_source(decision_id,source_json) VALUES (?,?)
ON CONFLICT(decision_id) DO NOTHING`, d.ID, string(provenance)); err != nil {
					return err
				}
			}
		}
		// The session's features read its decisions.
		for _, d := range e.Decisions {
			if _, err := tx.ExecContext(ctx, `INSERT INTO decision_relevance_input(decision_id,content_hash) VALUES(?,?)
ON CONFLICT(decision_id) DO UPDATE SET content_hash=excluded.content_hash`, d.ID, decisionFingerprint(e.Repository, d)); err != nil {
				return err
			}
		}
		version, err := liveVersion(ctx, tx, e.Repository, false, now)
		if err != nil || version == 0 {
			return err
		}
		marked, err := sessionFeatures(ctx, tx, version, e.Repository, []SessionKey{{Agent: e.Agent, ID: e.ID}})
		if err != nil {
			return err
		}
		return markFeatures(ctx, tx, marked, now)
	}))
}

// Attempt is one model call in the ledger.
type Attempt struct {
	Agent, ID, Repository string
	Backend, Model        string
	// Mode is "full" or "extend".
	Mode     string
	Reserved float64
	// Stage is the call's stage, "" for capture; Item names what a feature
	// stage's call was about.
	Stage, Item string
}

// Begin records an attempt as pending before its call, with its reservation.
func (s *Store) Begin(ctx context.Context, a Attempt) (int64, error) {
	var id int64
	stage := a.Stage
	if stage == "" {
		stage = StageCapture
	}
	var item any
	if a.Item != "" {
		item = a.Item
	}
	err := s.db.QueryRowContext(ctx, `INSERT INTO capture_attempt(agent, session_id, repository, backend, model, mode, started_at, state, reserved_usd, stage, item)
VALUES (?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, a.Agent, a.ID, a.Repository, a.Backend, a.Model, a.Mode, s.now().UnixMilli(), AttemptPending, a.Reserved, stage, item).Scan(&id)
	return id, s.changed(err)
}

// Settle records how an attempt ended. A nil cost is unknown.
func (s *Store) Settle(ctx context.Context, id int64, state, reason string, cost *float64, usage decisions.Usage) error {
	return s.settle(ctx, id, state, reason, cost, usage, 0)
}

// settle is Settle recording, too, how many replies the harness rejected
// against the schema.
func (s *Store) settle(ctx context.Context, id int64, state, reason string, cost *float64, usage decisions.Usage, rejections int) error {
	var value any
	if cost != nil {
		value = *cost
	}
	_, err := s.db.ExecContext(ctx, `UPDATE capture_attempt SET state=?, reason=?, cost_usd=?, settled_at=?, input_tokens=?, cached_input_tokens=?, output_tokens=?,
rejections=? WHERE id=?`, state, reason, value, s.now().UnixMilli(), usage.InputTokens, usage.CachedInputTokens, usage.OutputTokens, rejections, id)
	return s.changed(err)
}

// Stats are what the throttle reads from the ledger.
type Stats struct {
	// Count is the session's attempts since the day's start; LastStart is its
	// latest attempt and LastFail its latest failed one, zero for none.
	Count     int
	LastStart time.Time
	LastFail  time.Time
}

// Stats reads the ledger for the session since day.
func (s *Store) Stats(ctx context.Context, agent, id string, day time.Time) (Stats, error) {
	var st Stats
	var last, failed sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM capture_attempt WHERE agent=?1 AND session_id=?2 AND started_at >= ?3`,
		agent, id, day.UnixMilli()).Scan(&st.Count)
	if err != nil {
		return st, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT MAX(started_at), MAX(started_at) FILTER (WHERE state = ?3)
FROM capture_attempt WHERE agent=?1 AND session_id=?2`, agent, id, AttemptFailed).Scan(&last, &failed)
	if last.Valid {
		st.LastStart = time.UnixMilli(last.Int64)
	}
	if failed.Valid {
		st.LastFail = time.UnixMilli(failed.Int64)
	}
	return st, err
}

// Decision is a current decision as the log keeps it.
type Decision struct {
	decisions.Decision
	Agent      string    `json:"agent"`
	SessionID  string    `json:"session_id"`
	Repository string    `json:"repository"`
	Branch     string    `json:"branch,omitempty"`
	DecidedAt  time.Time `json:"decided_at"`
}

// DecisionView is what the app is told of a current decision: no evidence
// quote, turns or branch.
type DecisionView struct {
	ID                  string             `json:"decision_id"`
	Title               string             `json:"title,omitempty"`
	Summary             string             `json:"summary"`
	Category            decisions.Category `json:"category"`
	Who                 decisions.Who      `json:"who"`
	Rationale           string             `json:"rationale,omitempty"`
	RejectedAlternative string             `json:"rejected_alternative,omitempty"`
	Superseded          bool               `json:"superseded"`
	Files               []string           `json:"files"`
	// DecidedAt is when the decision was first raised (Decision.DecidedAt).
	DecidedAt time.Time `json:"decided_at"`
	// Provisional marks, for a pull request, a decision dated after its
	// saved review was generated: the review has not seen it.
	Provisional bool `json:"provisional,omitempty"`
}

func viewOf(d Decision) DecisionView {
	return DecisionView{ID: d.ID, Title: d.Title, Summary: d.Summary, Category: d.Category, Who: d.Who, Rationale: d.Rationale,
		RejectedAlternative: d.RejectedAlternative, Superseded: d.Superseded, Files: d.Files, DecidedAt: d.DecidedAt}
}

// SessionKey names a session.
type SessionKey struct{ Agent, ID string }

// Current reads the current decisions of the sessions, in session and
// extraction order, with their files.
func (s *Store) Current(ctx context.Context, sessions ...SessionKey) ([]Decision, error) {
	bySession, err := s.currentOf(ctx, sessions)
	if err != nil {
		return nil, err
	}
	var out []Decision
	for _, key := range sessions {
		out = append(out, bySession[key]...)
	}
	return out, nil
}

// currentOf reads the current decisions of the sessions together, each
// session's in extraction order, with their files.
func (s *Store) currentOf(ctx context.Context, sessions []SessionKey) (map[SessionKey][]Decision, error) {
	return s.decisionsOf(ctx, sessions, nil)
}

// decisionsOf is currentOf, or with obsolete the decisions a later capture
// replaced at that time: one extraction's, kept for good.
func (s *Store) decisionsOf(ctx context.Context, sessions []SessionKey, obsolete *int64) (map[SessionKey][]Decision, error) {
	return s.decisionsByID(ctx, sessions, obsolete, nil)
}

func (s *Store) decisionsByID(ctx context.Context, sessions []SessionKey, obsolete *int64, ids []string) (map[SessionKey][]Decision, error) {
	out := map[SessionKey][]Decision{}
	if len(sessions) == 0 {
		return out, nil
	}
	set, err := sessionSet(sessions)
	if err != nil {
		return nil, err
	}
	// ?2 is the obsolete time, NULL for the current decisions.
	var at any
	if obsolete != nil {
		at = *obsolete
	}
	restrict := ""
	args := []any{set, at}
	if ids != nil {
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		restrict = ` AND decision_id IN (SELECT value FROM json_each(?3))`
		args = append(args, string(encoded))
	}
	list, err := collect(func(rows *sql.Rows) (Decision, error) {
		var d Decision
		var turns string
		var decided int64
		if err := rows.Scan(&d.Agent, &d.SessionID, &d.ID, &d.Repository, &d.Title, &d.Summary, &d.Category, &d.Who, &d.Trigger, &d.Rationale,
			&d.RejectedAlternative, &d.Evidence, &d.Superseded, &turns, &d.DecidedTurn, &decided, &d.Branch); err != nil {
			return d, err
		}
		d.DecidedAt, d.Files = time.UnixMilli(decided), []string{}
		return d, json.Unmarshal([]byte(turns), &d.Turns)
	})(s.db.QueryContext(ctx, `SELECT agent, session_id, decision_id, repository, title, summary, category, who, trigger, rationale,
rejected_alternative, evidence, superseded, turns_json, decided_turn, decided_at, branch FROM decision
WHERE (agent, session_id)`+inSessions+` AND obsolete_at IS ?2`+restrict+` ORDER BY agent, session_id, ordinal`, args...))
	if err != nil {
		return nil, err
	}
	files, err := collect(func(rows *sql.Rows) ([2]string, error) {
		var f [2]string
		return f, rows.Scan(&f[0], &f[1])
	})(s.db.QueryContext(ctx, `SELECT f.decision_id, f.path FROM decision_file f JOIN decision d ON d.decision_id=f.decision_id
WHERE (d.agent, d.session_id)`+inSessions+` AND d.obsolete_at IS ?2`+strings.ReplaceAll(restrict, " AND decision_id", " AND d.decision_id")+` ORDER BY f.decision_id, f.path`, args...))
	if err != nil {
		return nil, err
	}
	byID := map[string][]string{}
	for _, f := range files {
		byID[f[0]] = append(byID[f[0]], f[1])
	}
	for _, d := range list {
		if paths := byID[d.ID]; paths != nil {
			d.Files = paths
		}
		key := SessionKey{Agent: d.Agent, ID: d.SessionID}
		out[key] = append(out[key], d)
	}
	return out, nil
}

// Coverage reads each session's coverage and skip reason; a session without
// a row is left out.
func (s *Store) Coverage(ctx context.Context, sessions ...SessionKey) (map[SessionKey][2]string, error) {
	out := map[SessionKey][2]string{}
	for _, key := range sessions {
		var coverage, reason string
		err := s.db.QueryRowContext(ctx, `SELECT coverage, skip_reason FROM capture_session WHERE agent=? AND session_id=?`, key.Agent, key.ID).Scan(&coverage, &reason)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[key] = [2]string{coverage, reason}
	}
	return out, nil
}

// SessionDecisions is what the app shows of one session's capture: its
// current decisions, its coverage and why it was skipped, when its row last
// changed and whether a call for it is in flight.
type SessionDecisions struct {
	candidates []decisionHint
	Agent      string `json:"agent"`
	SessionID  string `json:"session_id"`
	// Repository is the session's, as last captured; empty for a session
	// never captured. The gate reads it; the app is not told.
	Repository string `json:"-"`
	// CaptureOff says why capture does not run for the session now
	// (API.Registry; CaptureOff* values), empty when it does or is not known.
	CaptureOff string `json:"capture_off,omitempty"`
	// Coverage is CoverageExtracted, CoverageSkipped, or empty for a session
	// never captured.
	Coverage   string     `json:"coverage"`
	SkipReason string     `json:"skip_reason,omitempty"`
	UpdatedAt  *time.Time `json:"updated_at"`
	// Capturing is a model call for the session that has not settled.
	Capturing bool           `json:"capturing"`
	Decisions []DecisionView `json:"decisions"`
	// Relevance is present only in a PR-scoped response.
	Relevance *RelevanceStatus `json:"relevance,omitempty"`
}

// Sessions reads what the app shows of each session, in the given order.
func (s *Store) Sessions(ctx context.Context, keys ...SessionKey) ([]SessionDecisions, error) {
	views, err := s.sessionStates(ctx, keys)
	if err != nil {
		return nil, err
	}
	current, err := s.currentOf(ctx, keys)
	if err != nil {
		return nil, err
	}
	for i, key := range keys {
		for _, d := range current[key] {
			views[i].Decisions = append(views[i].Decisions, viewOf(d))
		}
	}
	return views, nil
}

func (s *Store) sessionStates(ctx context.Context, keys []SessionKey) ([]SessionDecisions, error) {
	out := make([]SessionDecisions, 0, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	set, err := sessionSet(keys)
	if err != nil {
		return nil, err
	}
	// Do not read/decode capture_session.decisions_json: currentOf already
	// reads the decisions. Batch metadata and pending-state reads as well.
	metadata, err := collect(func(rows *sql.Rows) (SessionDecisions, error) {
		var v SessionDecisions
		var at sql.NullInt64
		err := rows.Scan(&v.Agent, &v.SessionID, &v.Repository, &v.Coverage, &v.SkipReason, &at, &v.Capturing)
		if at.Valid {
			updated := time.UnixMilli(at.Int64)
			v.UpdatedAt = &updated
		}
		return v, err
	})(s.db.QueryContext(ctx, `SELECT json_extract(k.value,'$[0]'), json_extract(k.value,'$[1]'),
COALESCE(cs.repository,''), COALESCE(cs.coverage,''), COALESCE(cs.skip_reason,''), cs.updated_at,
EXISTS(SELECT 1 FROM capture_attempt a WHERE a.agent=json_extract(k.value,'$[0]') AND a.session_id=json_extract(k.value,'$[1]') AND a.state='pending')
FROM json_each(?) k LEFT JOIN capture_session cs ON cs.agent=json_extract(k.value,'$[0]') AND cs.session_id=json_extract(k.value,'$[1]')`, set))
	if err != nil {
		return nil, err
	}
	byKey := map[SessionKey]SessionDecisions{}
	for _, v := range metadata {
		byKey[SessionKey{v.Agent, v.SessionID}] = v
	}
	for _, key := range keys {
		view := byKey[key]
		view.Agent, view.SessionID, view.Decisions = key.Agent, key.ID, []DecisionView{}
		out = append(out, view)
	}
	return out, nil
}

// LedgerEntry is one attempt of the ledger, as analytics counts it.
type LedgerEntry struct {
	Repository, Backend string
	State, Reason       string
	StartedAt           time.Time
	// Cost is nil when unknown or, for a pending attempt, not known yet.
	Cost *float64
}

// Ledger reads the capture attempts started at or after since, oldest first.
func (s *Store) Ledger(ctx context.Context, since time.Time) ([]LedgerEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repository, backend, state, reason, started_at, cost_usd FROM capture_attempt
WHERE stage IN (?, 'decision_relevance') AND started_at >= ? ORDER BY started_at, id`, StageCapture, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LedgerEntry
	for rows.Next() {
		var e LedgerEntry
		var started int64
		var cost sql.NullFloat64
		if err := rows.Scan(&e.Repository, &e.Backend, &e.State, &e.Reason, &started, &cost); err != nil {
			return nil, err
		}
		e.StartedAt = time.UnixMilli(started)
		if cost.Valid {
			e.Cost = &cost.Float64
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
