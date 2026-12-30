package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/features"
	"github.com/baum-ai/baum/internal/github"
)

// featureSchema is the feature log's part of the store (README.md, "Feature
// log").
const featureSchema = `
CREATE TABLE IF NOT EXISTS pull_request(
  repository TEXT NOT NULL, number INTEGER NOT NULL,
  title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', state TEXT NOT NULL, draft INTEGER NOT NULL DEFAULT 0,
  author TEXT NOT NULL DEFAULT '', bot INTEGER NOT NULL DEFAULT 0,
  head_ref TEXT NOT NULL DEFAULT '', head_sha TEXT NOT NULL, base_ref TEXT NOT NULL DEFAULT '', base_sha TEXT NOT NULL,
  cross_repository INTEGER NOT NULL DEFAULT 0, default_branch TEXT NOT NULL DEFAULT '',
  merge_commit_sha TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, merged_at INTEGER, closed_at INTEGER,
  paths_head_sha TEXT NOT NULL DEFAULT '', paths_json TEXT,
  paths_failures INTEGER NOT NULL DEFAULT 0, paths_retry_at INTEGER,
  PRIMARY KEY(repository, number));
CREATE TABLE IF NOT EXISTS pull_issue_read(
  repository TEXT NOT NULL, number INTEGER NOT NULL, workspace TEXT NOT NULL, pull_updated_at INTEGER NOT NULL, read_at INTEGER NOT NULL,
  PRIMARY KEY(repository, number));
CREATE TABLE IF NOT EXISTS pull_request_issue(
  repository TEXT NOT NULL, number INTEGER NOT NULL, key TEXT NOT NULL, position INTEGER NOT NULL,
  title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT '', state_type TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, read_at INTEGER NOT NULL, named_in TEXT NOT NULL DEFAULT 'text',
  PRIMARY KEY(repository, number, key));
CREATE TABLE IF NOT EXISTS linear_project(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT '',
  state_type TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, read_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS pull_commit(
  repository TEXT NOT NULL, number INTEGER NOT NULL, sha TEXT NOT NULL, committed_at INTEGER NOT NULL,
  PRIMARY KEY(repository, number, sha));
CREATE INDEX IF NOT EXISTS pull_commit_sha ON pull_commit(repository, sha);
CREATE INDEX IF NOT EXISTS pull_commit_committed ON pull_commit(repository, committed_at);
CREATE TABLE IF NOT EXISTS session_commit(
  agent TEXT NOT NULL, session_id TEXT NOT NULL, repository TEXT NOT NULL, sha TEXT NOT NULL,
  method TEXT NOT NULL, confidence REAL NOT NULL,
  PRIMARY KEY(repository, sha, agent, session_id));
CREATE INDEX IF NOT EXISTS session_commit_session ON session_commit(agent, session_id);
CREATE TABLE IF NOT EXISTS pull_sync(
  repository TEXT PRIMARY KEY, etag TEXT NOT NULL DEFAULT '', cursor_updated_at INTEGER,
  activated_at INTEGER NOT NULL, relinked_at INTEGER, history_listed_at INTEGER,
  link_version INTEGER NOT NULL DEFAULT 0, link_failures INTEGER NOT NULL DEFAULT 0,
  link_failed_version INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS feature_version(
  id INTEGER PRIMARY KEY AUTOINCREMENT, repository TEXT NOT NULL, state TEXT NOT NULL,
  created_at INTEGER NOT NULL, switched_at INTEGER, stopped TEXT NOT NULL DEFAULT '',
  spent_usd REAL NOT NULL DEFAULT 0, total INTEGER NOT NULL DEFAULT 0, placed INTEGER NOT NULL DEFAULT 0,
  taxonomy_id INTEGER, unpriced_calls INTEGER NOT NULL DEFAULT 0, unseeded TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX IF NOT EXISTS feature_version_current ON feature_version(repository) WHERE state='current';
CREATE UNIQUE INDEX IF NOT EXISTS feature_version_building ON feature_version(repository) WHERE state='building';
CREATE TABLE IF NOT EXISTS feature(
  id TEXT PRIMARY KEY, version_id INTEGER NOT NULL, repository TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '', digest TEXT NOT NULL DEFAULT '',
  key_decisions_json TEXT NOT NULL DEFAULT '[]',
  membership_version INTEGER NOT NULL DEFAULT 0, summarized_version INTEGER NOT NULL DEFAULT 0,
  dirty_since INTEGER, changed_at INTEGER NOT NULL, summary_input_hash TEXT NOT NULL DEFAULT '',
  merged_into TEXT, split_from TEXT, split_at INTEGER, split_checked_version INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, pinned_json TEXT NOT NULL DEFAULT '[]',
  area_override TEXT NOT NULL DEFAULT '', carried_from TEXT NOT NULL DEFAULT '', waiting_json TEXT NOT NULL DEFAULT '[]',
  carried_into TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS feature_version_repository ON feature(version_id, repository);
CREATE TABLE IF NOT EXISTS feature_pull(
  version_id INTEGER NOT NULL, repository TEXT NOT NULL, number INTEGER NOT NULL, feature_id TEXT NOT NULL,
  assigned_by TEXT NOT NULL, assigned_at INTEGER NOT NULL, assigned_head_sha TEXT NOT NULL DEFAULT '',
  assigned_paths_json TEXT NOT NULL DEFAULT '[]', assigned_merged INTEGER NOT NULL DEFAULT 0, checked_head_sha TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(version_id, repository, number));
CREATE INDEX IF NOT EXISTS feature_pull_feature ON feature_pull(feature_id);
CREATE TABLE IF NOT EXISTS feature_pull_pin(
  version_id INTEGER NOT NULL, repository TEXT NOT NULL, number INTEGER NOT NULL, login TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL,
  PRIMARY KEY(version_id, repository, number));
CREATE TABLE IF NOT EXISTS feature_rejection(
  id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, repository TEXT NOT NULL, kind TEXT NOT NULL, item TEXT NOT NULL,
  rejected_feature TEXT NOT NULL DEFAULT '', final_feature TEXT, note TEXT NOT NULL DEFAULT '', login TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL, retry INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS feature_rejection_item ON feature_rejection(version_id, repository, kind, item);
CREATE TABLE IF NOT EXISTS feature_session(
  version_id INTEGER NOT NULL, repository TEXT NOT NULL, agent TEXT NOT NULL, session_id TEXT NOT NULL,
  feature_id TEXT NOT NULL, assigned_at INTEGER NOT NULL,
  PRIMARY KEY(version_id, repository, agent, session_id));
CREATE INDEX IF NOT EXISTS feature_session_feature ON feature_session(feature_id);
CREATE TABLE IF NOT EXISTS feature_settle(
  version_id INTEGER NOT NULL, repository TEXT NOT NULL, kind TEXT NOT NULL, item TEXT NOT NULL,
  trigger_key TEXT NOT NULL DEFAULT '', outcome TEXT NOT NULL DEFAULT '', failures INTEGER NOT NULL DEFAULT 0, next_at INTEGER,
  PRIMARY KEY(version_id, repository, kind, item));
CREATE TABLE IF NOT EXISTS pr_summary(
  repository TEXT NOT NULL, number INTEGER NOT NULL, content_hash TEXT NOT NULL, summary TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY(repository, number));
CREATE TABLE IF NOT EXISTS feature_consolidation(
  repository TEXT PRIMARY KEY, last_pass_at INTEGER, fingerprint TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS feature_taxonomy(
  id INTEGER PRIMARY KEY AUTOINCREMENT, repository TEXT NOT NULL, revision TEXT NOT NULL, created_at INTEGER NOT NULL,
  document_json TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS feature_taxonomy_repository ON feature_taxonomy(repository, created_at);
CREATE TABLE IF NOT EXISTS feature_seed(
  version_id INTEGER NOT NULL, feature_id TEXT NOT NULL, entry INTEGER NOT NULL, paths_json TEXT NOT NULL,
  PRIMARY KEY(version_id, feature_id));`

// Feature version states.
const (
	VersionBuilding         = "building"
	VersionAdaptiveBuilding = "building_adaptive"
	VersionCurrent          = "current"
	VersionRetired          = "retired"
)

// searchSchema is the Timeline's keyword index (timeline.go): FTS5 tables
// over the decisions', features' and pull requests' text, kept by triggers.
const searchSchema = `
CREATE VIRTUAL TABLE decision_search USING fts5(title, summary, content='decision', content_rowid='rowid', tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER decision_search_insert AFTER INSERT ON decision BEGIN
  INSERT INTO decision_search(rowid, title, summary) VALUES (new.rowid, new.title, new.summary); END;
CREATE TRIGGER decision_search_delete AFTER DELETE ON decision BEGIN
  INSERT INTO decision_search(decision_search, rowid, title, summary) VALUES ('delete', old.rowid, old.title, old.summary); END;
CREATE TRIGGER decision_search_update AFTER UPDATE OF title, summary ON decision BEGIN
  INSERT INTO decision_search(decision_search, rowid, title, summary) VALUES ('delete', old.rowid, old.title, old.summary);
  INSERT INTO decision_search(rowid, title, summary) VALUES (new.rowid, new.title, new.summary); END;
CREATE VIRTUAL TABLE feature_search USING fts5(title, description, digest, content='feature', content_rowid='rowid', tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER feature_search_insert AFTER INSERT ON feature BEGIN
  INSERT INTO feature_search(rowid, title, description, digest) VALUES (new.rowid, new.title, new.description, new.digest); END;
CREATE TRIGGER feature_search_delete AFTER DELETE ON feature BEGIN
  INSERT INTO feature_search(feature_search, rowid, title, description, digest) VALUES ('delete', old.rowid, old.title, old.description, old.digest); END;
CREATE TRIGGER feature_search_update AFTER UPDATE OF title, description, digest ON feature BEGIN
  INSERT INTO feature_search(feature_search, rowid, title, description, digest) VALUES ('delete', old.rowid, old.title, old.description, old.digest);
  INSERT INTO feature_search(rowid, title, description, digest) VALUES (new.rowid, new.title, new.description, new.digest); END;
CREATE VIRTUAL TABLE pull_search USING fts5(title, content='pull_request', content_rowid='rowid', tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER pull_search_insert AFTER INSERT ON pull_request BEGIN
  INSERT INTO pull_search(rowid, title) VALUES (new.rowid, new.title); END;
CREATE TRIGGER pull_search_delete AFTER DELETE ON pull_request BEGIN
  INSERT INTO pull_search(pull_search, rowid, title) VALUES ('delete', old.rowid, old.title); END;
CREATE TRIGGER pull_search_update AFTER UPDATE OF title ON pull_request BEGIN
  INSERT INTO pull_search(pull_search, rowid, title) VALUES ('delete', old.rowid, old.title);
  INSERT INTO pull_search(rowid, title) VALUES (new.rowid, new.title); END;
INSERT INTO decision_search(decision_search) VALUES ('rebuild');
INSERT INTO feature_search(feature_search) VALUES ('rebuild');
INSERT INTO pull_search(pull_search) VALUES ('rebuild');`

// migrateSearch creates the keyword index, indexing the rows already
// stored, when the store has none.
func migrateSearch(ctx context.Context, db *sql.DB) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='decision_search'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, searchSchema); err != nil {
		_ = tx.Rollback()
		if strings.Contains(err.Error(), "already exists") {
			// Another process opening the store created it first.
			return nil
		}
		return err
	}
	return tx.Commit()
}

// querier is a *sql.DB or *sql.Tx.
type querier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// featureVersion is the one place that decides which feature version of a
// repository a stage reads and writes: the live stages its current one
// (liveVersion), a first build its building one. With create a repository
// without one gets it; otherwise it is 0.
func featureVersion(ctx context.Context, q querier, repository, state string, create bool, now time.Time) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM feature_version WHERE repository=? AND state=?`, repository, state).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) || !create {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return id, err
	}
	var switched any
	if state == VersionCurrent {
		switched = now.UnixMilli()
	}
	err = q.QueryRowContext(ctx, `INSERT INTO feature_version(repository, state, created_at, switched_at) VALUES (?,?,?,?) RETURNING id`,
		repository, state, now.UnixMilli(), switched).Scan(&id)
	return id, err
}

// liveVersion is the repository's current feature version, which the live
// stages and readers use.
func liveVersion(ctx context.Context, q querier, repository string, create bool, now time.Time) (int64, error) {
	return featureVersion(ctx, q, repository, VersionCurrent, create, now)
}

// LiveVersion is the repository's feature version in use, created when it
// has none.
func (s *Store) LiveVersion(ctx context.Context, repository string) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = liveVersion(ctx, tx, repository, true, s.now())
		return err
	})
	return id, err
}

// PullSync is a repository's pull request sync state.
type PullSync struct {
	ETag string
	// Cursor is the latest updated_at listed, zero before the first sync.
	Cursor time.Time
	// ActivatedAt is when the feature log first ran for the repository;
	// earlier work is not assigned.
	ActivatedAt time.Time
	// RelinkedAt is the last full re-link, zero for none.
	RelinkedAt time.Time
	// HistoryListedAt is when a first build listed the whole history, zero
	// before.
	HistoryListedAt time.Time
	// LinkVersion is the LinkVersion of the last re-link since activation.
	LinkVersion int
	// LinkFailures counts the re-links since activation under the current
	// LinkVersion that could not read every commit range.
	LinkFailures int
}

// Activate reads the repository's sync state, activating the repository the
// first time.
func (s *Store) Activate(ctx context.Context, repository string) (PullSync, error) {
	var st PullSync
	var cursor, relinked, history sql.NullInt64
	var activated int64
	read := func() error {
		return s.db.QueryRowContext(ctx, `SELECT etag, cursor_updated_at, activated_at, relinked_at, history_listed_at, link_version,
CASE WHEN link_failed_version=? THEN link_failures ELSE 0 END FROM pull_sync WHERE repository=?`,
			LinkVersion, repository).Scan(&st.ETag, &cursor, &activated, &relinked, &history, &st.LinkVersion, &st.LinkFailures)
	}
	err := read()
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO pull_sync(repository, activated_at) VALUES (?,?)`, repository, s.now().UnixMilli()); err == nil {
			err = read()
		}
	}
	if err != nil {
		return st, err
	}
	st.ActivatedAt = time.UnixMilli(activated)
	if cursor.Valid {
		st.Cursor = time.UnixMilli(cursor.Int64)
	}
	if relinked.Valid {
		st.RelinkedAt = time.UnixMilli(relinked.Int64)
	}
	if history.Valid {
		st.HistoryListedAt = time.UnixMilli(history.Int64)
	}
	return st, nil
}

// SetLinkVersion records that the commits since activation were linked by
// the rules of version.
func (s *Store) SetLinkVersion(ctx context.Context, repository string, version int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE pull_sync SET link_version=?, link_failures=0 WHERE repository=?`, version, repository)
	return err
}

// LinkVersionFailed counts a re-link since activation under the current
// LinkVersion that could not read every commit range; failures under an
// earlier version count no more. After FeaturePathTries of them it returns
// true: the version is recorded anyway.
func (s *Store) LinkVersionFailed(ctx context.Context, repository string) (bool, error) {
	var failures int
	err := s.db.QueryRowContext(ctx, `UPDATE pull_sync SET link_failures=CASE WHEN link_failed_version=?1 THEN link_failures+1 ELSE 1 END,
link_failed_version=?1 WHERE repository=?2 RETURNING link_failures`, LinkVersion, repository).Scan(&failures)
	return failures >= FeaturePathTries, err
}

// addColumn adds a column to a table of a store created before it existed.
func addColumn(ctx context.Context, db *sql.DB, table, column, ddl string) error {
	var found int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name=?`, table, column).Scan(&found); err != nil || found > 0 {
		return err
	}
	_, err := db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` `+ddl)
	return err
}

// addColumns adds the columns later builds added to a store created before
// them, and the indexes of some, which an older store can only have once it
// has the columns.
func addColumns(ctx context.Context, db *sql.DB) error {
	for _, c := range []struct{ table, column, ddl string }{
		{"pull_sync", "link_version", "INTEGER NOT NULL DEFAULT 0"},
		{"pull_sync", "link_failures", "INTEGER NOT NULL DEFAULT 0"},
		{"pull_sync", "link_failed_version", "INTEGER NOT NULL DEFAULT 0"},
		{"feature", "pinned_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"feature", "area_override", "TEXT NOT NULL DEFAULT ''"},
		{"feature", "carried_from", "TEXT NOT NULL DEFAULT ''"},
		{"feature", "waiting_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"feature", "carried_into", "TEXT NOT NULL DEFAULT ''"},
		{"feature_area_change", "responds_to", "TEXT NOT NULL DEFAULT ''"},
		{"feature_area_change", "unsure", "INTEGER NOT NULL DEFAULT 0"},
		{"feature_area", "parent_id", "TEXT NOT NULL DEFAULT ''"},
		{"feature_area", "boundaries", "TEXT NOT NULL DEFAULT ''"},
		{"feature_area", "examples_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"feature_area", "paths_pinned_by", "TEXT NOT NULL DEFAULT ''"},
		{"feature_area_state", "seeded_version", "INTEGER NOT NULL DEFAULT 0"},
		{"feature_area", "sources_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"feature_area_state", "sources_seen_json", "TEXT NOT NULL DEFAULT '{}'"},
	} {
		if err := addColumn(ctx, db, c.table, c.column, c.ddl); err != nil {
			return err
		}
	}
	_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS feature_area_change_responds_to ON feature_area_change(responds_to) WHERE responds_to != '';
CREATE INDEX IF NOT EXISTS feature_area_change_unsure ON feature_area_change(repository, at, id) WHERE unsure != 0;
CREATE INDEX IF NOT EXISTS feature_carried_from ON feature(carried_from) WHERE carried_from != ''`)
	return err
}

// SavePulls upserts the listed pull requests, marking the feature of one
// whose title, description or state changed, and, for a non-zero cursor,
// moves the sync state to etag and the cursor; the cursor never goes back. A
// new head or base starts the count of failed reads again, and a new base
// has the pull request's commits read again.
func (s *Store) SavePulls(ctx context.Context, repository string, pulls []github.ListedPull, etag string, cursor time.Time) error {
	return s.savePulls(ctx, repository, pulls, false, func(tx *sql.Tx) error {
		if cursor.IsZero() {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE pull_sync SET etag=?, cursor_updated_at=MAX(COALESCE(cursor_updated_at, 0), ?) WHERE repository=?`,
			etag, cursor.UnixMilli(), repository)
		return err
	})
}

// SaveHistoryPulls upserts a listing of the repository's whole history as
// SavePulls does, leaving the sync's ETag and cursor as they are, and
// records that the history was listed. A pull request stored with a later
// update, as a sync during the listing saves it, is kept as it is.
func (s *Store) SaveHistoryPulls(ctx context.Context, repository string, pulls []github.ListedPull) error {
	return s.savePulls(ctx, repository, pulls, true, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE pull_sync SET history_listed_at=? WHERE repository=?`, s.now().UnixMilli(), repository)
		return err
	})
}

// savePulls upserts pulls and then runs after, in one transaction; with
// keepNewer, one stored with a later update is left as it is.
func (s *Store) savePulls(ctx context.Context, repository string, pulls []github.ListedPull, keepNewer bool, after func(*sql.Tx) error) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := s.upsertPulls(ctx, tx, repository, pulls, keepNewer); err != nil {
			return err
		}
		return after(tx)
	})
}

func (s *Store) upsertPulls(ctx context.Context, tx *sql.Tx, repository string, pulls []github.ListedPull, keepNewer bool) error {
	now := s.now()
	for _, p := range pulls {
		if keepNewer {
			var newer bool
			err := tx.QueryRowContext(ctx, `SELECT updated_at > ? FROM pull_request WHERE repository=? AND number=?`,
				p.UpdatedAt.UnixMilli(), repository, p.Number).Scan(&newer)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if newer {
				continue
			}
		}
		// A feature's text reads its pull requests' title, description
		// and state: the current version's and a building one's.
		changed, err := collect(scanString)(tx.QueryContext(ctx, `SELECT fp.feature_id FROM pull_request p
JOIN feature_pull fp ON fp.repository=p.repository AND fp.number=p.number
JOIN feature_version v ON v.id=fp.version_id AND v.state IN (?1, ?2)
WHERE p.repository=?3 AND p.number=?4 AND (p.title != ?5 OR p.body != ?6 OR p.state != ?7 OR (p.merged_at IS NOT NULL) != ?8)`,
			VersionCurrent, VersionBuilding, repository, p.Number, p.Title, p.Body, p.State, p.MergedAt != nil))
		if err != nil {
			return err
		}
		if err := markFeatures(ctx, tx, changed, now); err != nil {
			return err
		}
		var merged, closed any
		if p.MergedAt != nil {
			merged = p.MergedAt.UnixMilli()
		}
		if p.ClosedAt != nil {
			closed = p.ClosedAt.UnixMilli()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pull_request(repository, number, title, body, state, draft, author, bot,
head_ref, head_sha, base_ref, base_sha, merge_commit_sha, created_at, updated_at, merged_at, closed_at, cross_repository, default_branch)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(repository, number) DO UPDATE SET
cross_repository=excluded.cross_repository, default_branch=excluded.default_branch,
paths_head_sha=CASE WHEN base_sha=excluded.base_sha OR head_sha!=excluded.head_sha THEN paths_head_sha ELSE '' END,
paths_failures=CASE WHEN head_sha=excluded.head_sha AND base_sha=excluded.base_sha THEN paths_failures ELSE 0 END,
paths_retry_at=CASE WHEN head_sha=excluded.head_sha AND base_sha=excluded.base_sha THEN paths_retry_at END, title=excluded.title, body=excluded.body,
state=excluded.state, draft=excluded.draft, author=excluded.author, bot=excluded.bot, head_ref=excluded.head_ref, head_sha=excluded.head_sha,
base_ref=excluded.base_ref, base_sha=excluded.base_sha, merge_commit_sha=excluded.merge_commit_sha, created_at=excluded.created_at,
updated_at=excluded.updated_at, merged_at=excluded.merged_at, closed_at=excluded.closed_at`,
			repository, p.Number, p.Title, p.Body, p.State, p.Draft, p.Author, p.Bot, p.HeadRef, p.HeadSHA, p.BaseRef, p.BaseSHA,
			p.MergeCommitSHA, p.CreatedAt.UnixMilli(), p.UpdatedAt.UnixMilli(), merged, closed, p.CrossRepository, p.DefaultBranch); err != nil {
			return err
		}
	}
	return nil
}

// StoredPull is a pull request whose paths are to be read.
type StoredPull struct {
	Number                    int
	HeadSHA, BaseSHA, BaseRef string
}

// PullsWithoutPaths lists the repository's pull requests that may be placed
// in a feature, open or merged and not opened by a bot, whose paths were not
// read at their head and are due to be, newest first.
func (s *Store) PullsWithoutPaths(ctx context.Context, repository string) ([]StoredPull, error) {
	return s.pulls(ctx, `SELECT number, head_sha, base_sha, base_ref FROM pull_request WHERE repository=? AND paths_head_sha != head_sha
AND bot=0 AND (state='open' OR merged_at IS NOT NULL) AND (paths_retry_at IS NULL OR paths_retry_at <= ?) ORDER BY updated_at DESC`,
		repository, s.now().UnixMilli())
}

// Live sync reads only work eligible for ongoing placement or already selected
// by an active version. A metadata listing must not schedule historic Git work.
// Explicit legacy discovery/build callers retain PullsWithoutPaths instead.
func (s *Store) livePullsWithoutPaths(ctx context.Context, repository string) ([]StoredPull, error) {
	state, err := s.Activate(ctx, repository)
	if err != nil {
		return nil, err
	}
	opened := later(state.ActivatedAt, s.now().Add(-FeatureLookback))
	return s.pulls(ctx, `SELECT p.number,p.head_sha,p.base_sha,p.base_ref FROM pull_request p
 WHERE p.repository=?1 AND p.paths_head_sha!=p.head_sha AND p.bot=0 AND (p.state='open' OR p.merged_at IS NOT NULL)
 AND (p.paths_retry_at IS NULL OR p.paths_retry_at<=?2)
 AND (p.created_at>=?3 OR EXISTS(SELECT 1 FROM feature_pull fp JOIN feature_version v ON v.id=fp.version_id
 WHERE fp.repository=p.repository AND fp.number=p.number AND v.state IN (?4,?5))) ORDER BY p.updated_at DESC`, repository, s.now().UnixMilli(), opened.UnixMilli(), VersionCurrent, VersionAdaptiveBuilding)
}

// PathsFailed counts a failed read of the pull request's commits at head
// (a new head or base starts the count again, SavePulls). It is tried again after
// FeatureQuiet; after FeaturePathTries failures its paths are unknown at
// that head, and true is returned.
func (s *Store) PathsFailed(ctx context.Context, repository string, number int, head string) (bool, error) {
	unknown := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var failures int
		if err := tx.QueryRowContext(ctx, `UPDATE pull_request SET paths_failures=paths_failures+1, paths_retry_at=?
WHERE repository=? AND number=? RETURNING paths_failures`, s.now().Add(FeatureQuiet).UnixMilli(), repository, number).Scan(&failures); err != nil {
			return err
		}
		if unknown = failures >= FeaturePathTries; unknown {
			return s.setPaths(ctx, tx, repository, number, head, nil, nil)
		}
		return nil
	})
	return unknown, err
}

// RetryUnknownPaths has every pull request whose commits failed to be read
// read again now, those with unknown paths FeaturePathTries more times.
func (s *Store) RetryUnknownPaths(ctx context.Context, repository string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE pull_request SET paths_head_sha='', paths_failures=0
WHERE repository=? AND paths_json IS NULL AND paths_head_sha != ''`, repository); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE pull_request SET paths_retry_at=NULL WHERE repository=? AND paths_retry_at IS NOT NULL`, repository)
		return err
	})
}

// PullsWithCommitsSince lists the pull requests holding a recorded commit
// made at or after since, at the head their commits were recorded at, so
// they are linked again while a newer head cannot be read.
// The base is the current one. A new base with the same head has the pull
// request read again (SavePulls); with a new head too, the recorded head is
// kept until the new one is read.
func (s *Store) PullsWithCommitsSince(ctx context.Context, repository string, since time.Time) ([]StoredPull, error) {
	return s.pulls(ctx, `SELECT number, CASE WHEN paths_head_sha != '' THEN paths_head_sha ELSE head_sha END, base_sha, base_ref
FROM pull_request p WHERE repository=?1 AND EXISTS
(SELECT 1 FROM pull_commit c WHERE c.repository=p.repository AND c.number=p.number AND c.committed_at >= ?2) ORDER BY number`,
		repository, since.UnixMilli())
}

// FlowPull is one pull request for Analytics' pull request flow: who opened
// it, when, and when it merged.
type FlowPull struct {
	Author    string
	Draft     bool
	CreatedAt time.Time
	MergedAt  *time.Time
}

// PullFlow lists the repository's pull requests not opened by a bot that
// were opened or merged at or after since, and whether the feature log has
// listed the repository yet: one it never listed has none to give. The
// repository is named as the feature log stores it, so the primary key finds
// its rows.
func (s *Store) PullFlow(ctx context.Context, repository string, since time.Time) ([]FlowPull, bool, error) {
	var listed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pull_sync WHERE repository=? AND cursor_updated_at IS NOT NULL)`,
		repository).Scan(&listed)
	if err != nil || !listed {
		return nil, listed, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT author, draft, created_at, merged_at FROM pull_request
WHERE repository=?1 AND bot=0 AND (created_at >= ?2 OR merged_at >= ?2) ORDER BY created_at`,
		repository, since.UnixMilli())
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = rows.Close() }()
	var out []FlowPull
	for rows.Next() {
		var p FlowPull
		var created int64
		var merged sql.NullInt64
		if err := rows.Scan(&p.Author, &p.Draft, &created, &merged); err != nil {
			return nil, true, err
		}
		p.CreatedAt = time.UnixMilli(created)
		if merged.Valid {
			at := time.UnixMilli(merged.Int64)
			p.MergedAt = &at
		}
		out = append(out, p)
	}
	return out, true, rows.Err()
}

func (s *Store) pulls(ctx context.Context, query string, args ...any) ([]StoredPull, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StoredPull
	for rows.Next() {
		var p StoredPull
		if err := rows.Scan(&p.Number, &p.HeadSHA, &p.BaseSHA, &p.BaseRef); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PullCommit is one commit of a pull request.
type PullCommit struct {
	SHA         string
	CommittedAt time.Time
}

// SetPullPaths records what the pull request touches at head: its paths, nil
// when they cannot be read, and its commits, which replace those it had.
func (s *Store) SetPullPaths(ctx context.Context, repository string, number int, head string, paths []string, commits []PullCommit) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return s.setPaths(ctx, tx, repository, number, head, paths, commits) })
}

// setPaths records the pull request's paths and commits at head. For a
// feature pull request, a changed commit list or paths mark its feature and
// the features of the sessions linked to its old and new commits; placed at
// this head without paths, it gets them as the ones it was placed with.
func (s *Store) setPaths(ctx context.Context, tx *sql.Tx, repository string, number int, head string, paths []string, commits []PullCommit) error {
	var encoded any
	if paths != nil {
		raw, err := json.Marshal(paths)
		if err != nil {
			return err
		}
		encoded = string(raw)
	}
	var before sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT paths_json FROM pull_request WHERE repository=? AND number=?`, repository, number).Scan(&before); err != nil {
		return err
	}
	shas, err := collect(scanString)(tx.QueryContext(ctx, `SELECT sha FROM pull_commit WHERE repository=? AND number=?`, repository, number))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_request SET paths_head_sha=?, paths_json=?, paths_failures=0, paths_retry_at=NULL
WHERE repository=? AND number=?`, head, encoded, repository, number); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pull_commit WHERE repository=? AND number=?`, repository, number); err != nil {
		return err
	}
	text, _ := encoded.(string)
	changed := before.Valid != (paths != nil) || before.String != text || len(shas) != len(commits)
	for _, c := range commits {
		changed = changed || !slices.Contains(shas, c.SHA)
		shas = append(shas, c.SHA)
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO pull_commit(repository, number, sha, committed_at) VALUES (?,?,?,?)`,
			repository, number, c.SHA, c.CommittedAt.UnixMilli()); err != nil {
			return err
		}
	}
	now := s.now()
	version, err := liveVersion(ctx, tx, repository, false, now)
	if err != nil || version == 0 {
		return err
	}
	var feature, placedHead, placedPaths string
	err = tx.QueryRowContext(ctx, `SELECT feature_id, assigned_head_sha, assigned_paths_json FROM feature_pull
WHERE version_id=? AND repository=? AND number=?`, version, repository, number).Scan(&feature, &placedHead, &placedPaths)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var marked []string
	if placedHead == head && placedPaths == "[]" && len(paths) > 0 {
		// Paths recorded late: no call, the placement keeps them.
		if _, err := tx.ExecContext(ctx, `UPDATE feature_pull SET assigned_paths_json=? WHERE version_id=? AND repository=? AND number=?`,
			encoded, version, repository, number); err != nil {
			return err
		}
		marked = append(marked, feature)
	}
	if changed {
		sessions, err := commitSessions(ctx, tx, repository, shas)
		if err != nil {
			return err
		}
		linked, err := sessionFeatures(ctx, tx, version, repository, sessions)
		if err != nil {
			return err
		}
		marked = append(append(marked, feature), linked...)
	}
	return markFeatures(ctx, tx, marked, now)
}

// SessionCommit is one session linked to a commit.
type SessionCommit struct {
	Agent, SessionID, SHA string
	Method                string
	Confidence            float64
}

// inferredMethod is the edit-overlap guess earlier versions stored beside
// commit_ref links. Links now need a recorded creation of the commit.
const inferredMethod = "files_overlap"

// dropInferredLinks removes the edit-overlap links earlier versions stored,
// through ReplaceSessionCommits so the features they put sessions in are
// marked. Once none is left it changes nothing.
func (s *Store) dropInferredLinks(ctx context.Context) error {
	type commit struct{ repository, sha string }
	inferred, err := collect(func(rows *sql.Rows) (commit, error) {
		var c commit
		return c, rows.Scan(&c.repository, &c.sha)
	})(s.db.QueryContext(ctx, `SELECT DISTINCT repository, sha FROM session_commit WHERE method=?`, inferredMethod))
	if err != nil || len(inferred) == 0 {
		return err
	}
	byRepository := map[string][]string{}
	for _, c := range inferred {
		byRepository[c.repository] = append(byRepository[c.repository], c.sha)
	}
	for repository, shas := range byRepository {
		var kept []SessionCommit
		for chunk := range slices.Chunk(shas, maxParameters) {
			args := []any{repository, inferredMethod}
			for _, sha := range chunk {
				args = append(args, sha)
			}
			links, err := collect(func(rows *sql.Rows) (SessionCommit, error) {
				var l SessionCommit
				return l, rows.Scan(&l.Agent, &l.SessionID, &l.SHA, &l.Method, &l.Confidence)
			})(s.db.QueryContext(ctx, `SELECT agent, session_id, sha, method, confidence FROM session_commit
WHERE repository=?1 AND method<>?2 AND sha IN (`+placeholders(3, len(chunk))+`)`, args...))
			if err != nil {
				return err
			}
			kept = append(kept, links...)
		}
		if err := s.ReplaceSessionCommits(ctx, repository, shas, kept, time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceSessionCommits makes links the sessions linked to the commits shas:
// every earlier link of those commits goes. relinked, when not zero, records
// a full re-link.
// A commit whose sessions changed marks the features holding a pull request
// with it and the features of its old and new sessions.
func (s *Store) ReplaceSessionCommits(ctx context.Context, repository string, shas []string, links []SessionCommit, relinked time.Time) error {
	now := s.now()
	shas = slices.Compact(slices.Sorted(slices.Values(shas)))
	return s.inTx(ctx, func(tx *sql.Tx) error {
		before := map[string][]SessionKey{}
		for chunk := range slices.Chunk(shas, maxParameters) {
			args := []any{repository}
			for _, sha := range chunk {
				args = append(args, sha)
			}
			type link struct {
				sha string
				key SessionKey
			}
			links, err := collect(func(rows *sql.Rows) (link, error) {
				var l link
				return l, rows.Scan(&l.sha, &l.key.Agent, &l.key.ID)
			})(tx.QueryContext(ctx, `SELECT sha, agent, session_id FROM session_commit WHERE repository=?1 AND sha IN (`+
				placeholders(2, len(chunk))+`)`, args...))
			if err != nil {
				return err
			}
			for _, l := range links {
				before[l.sha] = append(before[l.sha], l.key)
			}
		}
		after := map[string][]SessionKey{}
		for _, l := range links {
			if key := (SessionKey{Agent: l.Agent, ID: l.SessionID}); !slices.Contains(after[l.SHA], key) {
				after[l.SHA] = append(after[l.SHA], key)
			}
		}
		var changed []string
		var sessions []SessionKey
		for _, sha := range shas {
			if len(before[sha]) != len(after[sha]) || slices.ContainsFunc(after[sha], func(k SessionKey) bool { return !slices.Contains(before[sha], k) }) {
				changed = append(changed, sha)
				sessions = append(append(sessions, before[sha]...), after[sha]...)
			}
		}
		for _, sha := range shas {
			if _, err := tx.ExecContext(ctx, `DELETE FROM session_commit WHERE repository=? AND sha=?`, repository, sha); err != nil {
				return err
			}
		}
		for _, l := range links {
			if _, err := tx.ExecContext(ctx, `INSERT INTO session_commit(agent, session_id, repository, sha, method, confidence) VALUES (?,?,?,?,?,?)
ON CONFLICT(repository, sha, agent, session_id) DO UPDATE SET method=excluded.method, confidence=excluded.confidence
WHERE excluded.confidence > session_commit.confidence`,
				l.Agent, l.SessionID, repository, l.SHA, l.Method, l.Confidence); err != nil {
				return err
			}
		}
		if err := markLinkChanges(ctx, tx, repository, changed, sessions, now); err != nil {
			return err
		}
		if relinked.IsZero() {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE pull_sync SET relinked_at=? WHERE repository=?`, relinked.UnixMilli(), repository)
		return err
	})
}

// markLinkChanges marks, for commits whose sessions changed, the features
// holding a pull request with one of them and the features of sessions;
// nothing when no feature holds such a pull request.
func markLinkChanges(ctx context.Context, tx *sql.Tx, repository string, shas []string, sessions []SessionKey, now time.Time) error {
	if len(shas) == 0 {
		return nil
	}
	version, err := liveVersion(ctx, tx, repository, false, now)
	if err != nil || version == 0 {
		return err
	}
	var held []string
	for chunk := range slices.Chunk(shas, maxParameters) {
		args := []any{version, repository}
		for _, sha := range chunk {
			args = append(args, sha)
		}
		features, err := collect(scanString)(tx.QueryContext(ctx, `SELECT DISTINCT fp.feature_id FROM pull_commit pc
JOIN feature_pull fp ON fp.version_id=?1 AND fp.repository=pc.repository AND fp.number=pc.number
WHERE pc.repository=?2 AND pc.sha IN (`+placeholders(3, len(chunk))+`)`, args...))
		if err != nil {
			return err
		}
		held = append(held, features...)
	}
	if len(held) == 0 {
		return nil
	}
	linked, err := sessionFeatures(ctx, tx, version, repository, sessions)
	if err != nil {
		return err
	}
	return markFeatures(ctx, tx, append(held, linked...), now)
}

// SessionLinks reads what attributes a captured session's decisions in the
// repository's live version: the feature pull requests its linked commits
// are in, and the feature it is in on its own. A session without a capture
// row has none.
func (s *Store) SessionLinks(ctx context.Context, repository, agent, sessionID string) (features.SessionLinks, error) {
	version, err := liveVersion(ctx, s.db, repository, false, s.now())
	if err != nil || version == 0 {
		return features.SessionLinks{}, err
	}
	return s.sessionLinks(ctx, version, repository, agent, sessionID)
}

// sessionLinks is SessionLinks in the feature version version.
func (s *Store) sessionLinks(ctx context.Context, version int64, repository, agent, sessionID string) (features.SessionLinks, error) {
	key := SessionKey{Agent: agent, ID: sessionID}
	links, err := s.sessionLinksOf(ctx, version, repository, []SessionKey{key})
	return links[key], err
}

// sessionLinksOf is sessionLinks of each of the sessions, read together.
func (s *Store) sessionLinksOf(ctx context.Context, version int64, repository string, keys []SessionKey) (map[SessionKey]features.SessionLinks, error) {
	out := map[SessionKey]features.SessionLinks{}
	if version == 0 || len(keys) == 0 {
		return out, nil
	}
	set, err := sessionSet(keys)
	if err != nil {
		return nil, err
	}
	type linkRow struct {
		key    SessionKey
		pull   features.LinkedPullRequest
		opened int64
		sha    string
	}
	rows, err := collect(func(rows *sql.Rows) (linkRow, error) {
		var r linkRow
		return r, rows.Scan(&r.key.Agent, &r.key.ID, &r.pull.FeatureID, &r.pull.Number, &r.opened, &r.sha)
	})(s.db.QueryContext(ctx, `SELECT sc.agent, sc.session_id, fp.feature_id, pr.number, pr.created_at, sc.sha
FROM session_commit sc
JOIN capture_session cs ON cs.agent=sc.agent AND cs.session_id=sc.session_id
CROSS JOIN pull_commit pc INDEXED BY pull_commit_sha ON pc.repository=sc.repository AND pc.sha=sc.sha
JOIN feature_pull fp ON fp.version_id=?1 AND fp.repository=pc.repository AND fp.number=pc.number
JOIN pull_request pr ON pr.repository=pc.repository AND pr.number=pc.number
WHERE sc.repository=?2 AND (sc.agent, sc.session_id)`+inSessions+`
ORDER BY sc.agent, sc.session_id, pr.number, sc.sha`, version, repository, set))
	if err != nil {
		return nil, err
	}
	// The paths each touches now and those it was assigned with, read once
	// per pull request: the rows above repeat it for every linked commit.
	numbers := []int32{}
	for _, r := range rows {
		numbers = append(numbers, r.pull.Number)
	}
	slices.Sort(numbers)
	encoded, err := json.Marshal(slices.Compact(numbers))
	if err != nil {
		return nil, err
	}
	type pathRow struct {
		number    int32
		now, then string
	}
	pathRows, err := collect(func(rows *sql.Rows) (r pathRow, err error) {
		return r, rows.Scan(&r.number, &r.now, &r.then)
	})(s.db.QueryContext(ctx, `SELECT pr.number, COALESCE(pr.paths_json, '[]'), fp.assigned_paths_json FROM feature_pull fp
JOIN pull_request pr ON pr.repository=fp.repository AND pr.number=fp.number
WHERE fp.version_id=? AND fp.repository=? AND fp.number IN (SELECT value FROM json_each(?))`, version, repository, string(encoded)))
	if err != nil {
		return nil, err
	}
	paths := map[int32][]string{}
	for _, r := range pathRows {
		var now, then []string
		if err := errors.Join(json.Unmarshal([]byte(r.now), &now), json.Unmarshal([]byte(r.then), &then)); err != nil {
			return nil, err
		}
		paths[r.number] = slices.Compact(slices.Sorted(slices.Values(append(now, then...))))
	}
	byNumber := map[SessionKey]map[int32]int{}
	for _, r := range rows {
		links := out[r.key]
		if byNumber[r.key] == nil {
			byNumber[r.key] = map[int32]int{}
		}
		i, seen := byNumber[r.key][r.pull.Number]
		if !seen {
			pull := r.pull
			pull.Paths = paths[pull.Number]
			pull.PullRequestID, pull.OpenedAt = strconv.Itoa(int(pull.Number)), time.UnixMilli(r.opened)
			i = len(links.PullRequests)
			byNumber[r.key][pull.Number] = i
			links.PullRequests = append(links.PullRequests, pull)
		}
		links.PullRequests[i].Commits = append(links.PullRequests[i].Commits, r.sha)
		out[r.key] = links
	}
	type ownRow struct {
		key     SessionKey
		feature string
	}
	owns, err := collect(func(rows *sql.Rows) (ownRow, error) {
		var r ownRow
		return r, rows.Scan(&r.key.Agent, &r.key.ID, &r.feature)
	})(s.db.QueryContext(ctx, `SELECT fs.agent, fs.session_id, fs.feature_id FROM feature_session fs
JOIN capture_session cs ON cs.agent=fs.agent AND cs.session_id=fs.session_id
WHERE fs.version_id=? AND fs.repository=? AND (fs.agent, fs.session_id)`+inSessions, version, repository, set))
	if err != nil {
		return nil, err
	}
	for _, r := range owns {
		links := out[r.key]
		links.OwnFeature = r.feature
		out[r.key] = links
	}
	return out, nil
}

// inSessions follows an (agent, session_id) row value: it is in the
// sessions sessionSet encodes, bound to the next parameter, so the query
// uses the (agent, session_id) indexes.
const inSessions = ` IN (SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]') FROM json_each(?))`

// sessionSet is the sessions as a JSON array of [agent, id] pairs, which a
// query reads as a row-value set with json_each, so it uses the
// (agent, session_id) indexes.
func sessionSet(keys []SessionKey) (string, error) {
	values := make([][2]string, len(keys))
	for i, key := range keys {
		values[i] = [2]string{key.Agent, key.ID}
	}
	encoded, err := json.Marshal(values)
	return string(encoded), err
}
