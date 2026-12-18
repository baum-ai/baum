// Package reviewgroups keeps review groups: named sets of open pull requests
// of one repository that a person reviews together, and the versions of
// their combined review; and review units, an intent and the work that
// carries it out. See README.md.
package reviewgroups

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/store"
)

// MaxMembers bounds the pull requests of a group a person makes, whose
// combined review reads every member; a stack group has no combined review
// and no bound. MinMembers is the fewest a group keeps, since one pull
// request is reviewed on its own.
const (
	MinMembers = 2
	MaxMembers = 8
	// MaxUnitPullRequests is the most pull requests one review reads, and
	// so the most a review unit of any scoper holds: a scoper cuts bigger
	// work into parts.
	MaxUnitPullRequests = 8
	// MaxNameLength is the schema's bound on a stack title, which the
	// group's name becomes.
	MaxNameLength = 80
)

// ErrNotFound is a group that does not exist or was deleted.
var ErrNotFound = errors.New("review group not found")

// ErrStackOverview refuses a combined review of a stack group: a stack has an
// overview of its members' own reviews instead. It is an ErrNotFound, so a
// job queued for one before is cancelled like one whose group went away.
var ErrStackOverview = fmt.Errorf("%w: a stack has an overview instead of a combined review", ErrNotFound)

// ErrConflict is a version that another generation published first.
var ErrConflict = errors.New("the group review changed during the operation; generate again")

// InvalidError is a group definition the rules refuse; Code is the
// machine-readable reason the API answers with.
type InvalidError struct {
	Code    string
	Message string
}

func (e *InvalidError) Error() string { return e.Message }

// The codes of InvalidError.
const (
	CodeInvalid         = "invalid_group"
	CodeCrossRepository = "cross_repository"
	CodeNotPicked       = "not_picked"
)

func invalid(format string, args ...any) error {
	return &InvalidError{Code: CodeInvalid, Message: fmt.Sprintf(format, args...)}
}

// Group is one review group's definition.
type Group struct {
	ID string `json:"id"`
	// Repository is the registry's identity of the members' repository:
	// lowercase owner/name, or host/owner/name off github.com.
	Repository string `json:"repository"`
	Name       string `json:"name"`
	// Members are the pull request numbers, ascending.
	Members []int `json:"members"`
	// Stack marks a group baum made for a stack of pull requests and keeps
	// in step with it (SyncStacks); a person's rename or member change makes
	// it theirs.
	Stack bool `json:"stack"`
	// Landed are the members of a stack group that are no longer open,
	// ascending, with what became of them. They stay in the stack, in
	// place, but are not Members: a review never reads them. Empty for a
	// group a person made.
	Landed    []LandedMember `json:"landed"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	// chain is a stack group's saved placements (see SyncStacks).
	chain []chainEntry
}

// LandedMember is a stack group member that is no longer open. State is
// StateMerged, StateClosed or StateUnknown (not open any more, but discovery
// has not yet seen whether it merged).
type LandedMember struct {
	Number int    `json:"number"`
	State  string `json:"state"`
}

// ReviewedMember is a member as a group review version covered it: the
// document's stack member.
type ReviewedMember struct {
	Number        int    `json:"number"`
	HeadSHA       string `json:"head_sha"`
	ReviewVersion int    `json:"review_version"`
}

// Summary is what the group list shows of a group's versions.
type Summary struct {
	VersionCount int             `json:"version_count"`
	Latest       *store.Metadata `json:"latest"`
	// RiskScore is the latest version's summary.risk_score, or null.
	RiskScore json.RawMessage  `json:"risk_score"`
	Reviewed  []ReviewedMember `json:"reviewed"`
	// ReviewedCommits are the commits without a pull request a unit's
	// latest version read, by SHA.
	ReviewedCommits []string `json:"reviewed_commits,omitempty"`
	// ReviewedApproved are the open members a unit's latest version read as
	// approved by the reader (done work); nil for a version made before
	// versions recorded them.
	ReviewedApproved []int `json:"reviewed_approved,omitempty"`
}

// Store keeps group definitions and versions in the application database.
type Store struct {
	db *sql.DB
	// root holds the versions' clip files (store.WriteClip), beside the
	// database.
	root string
	// Facts reads the titles, states and issue keys of a repository's pull
	// requests and what is known of its sessions and commits: the units'
	// views (UnitsAPI, API) show them, and a unit's changes and alternatives
	// count only open work (doneWork); a reviewed member that closed
	// unmerged outdates a unit's review. Nil reads none: every pull request
	// counts as open.
	Facts func(ctx context.Context, repository string, pulls []int, sessions, commits []string) (MemberFacts, error)
	// Reviewed reads which of a repository's pull requests have a saved
	// review: a merged member counts toward a unit only with one, as its
	// review reads it (Unit.isUnit). Nil counts every merged one.
	Reviewed func(ctx context.Context, repository string) (map[int]bool, error)
}

// Open creates or opens a private store at path.
func Open(path string) (*Store, error) {
	db, err := appdb.Open(path, false)
	if err != nil {
		return nil, err
	}
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS groups(id TEXT PRIMARY KEY, repository TEXT NOT NULL, name TEXT NOT NULL, members TEXT NOT NULL, created INTEGER NOT NULL, updated INTEGER NOT NULL, deleted INTEGER NOT NULL DEFAULT 0, stack INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS groups_repository ON groups(repository,deleted,created,id);
CREATE TABLE IF NOT EXISTS versions(group_id TEXT NOT NULL, version INTEGER NOT NULL, metadata BLOB NOT NULL, summary BLOB NOT NULL, document BLOB NOT NULL, PRIMARY KEY(group_id, version));`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = addChainColumn(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = createSummaryTable(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = createAttachmentTable(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = createUnitTables(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = migrateGroups(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = renameScopers(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	root, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, root: root}, nil
}

// addChainColumn adds groups.chain, a stack group's placements (SyncStacks),
// to a database created before it existed.
func addChainColumn(db *sql.DB) error {
	var found int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('groups') WHERE name='chain'`).Scan(&found); err != nil || found > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE groups ADD COLUMN chain TEXT NOT NULL DEFAULT '[]'`)
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// cleanName validates a group name: trimmed, 1 to MaxNameLength characters,
// no control characters.
func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxNameLength {
		return "", invalid("A group name has 1 to %d characters.", MaxNameLength)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid("A group name is one line of text.")
	}
	return name, nil
}

// cleanMembers validates a person's group's members and returns them
// ascending.
func cleanMembers(members []int) ([]int, error) {
	return checkMembers(members, MaxMembers)
}

// checkMembers validates members, at most limit of them, and returns them
// ascending.
func checkMembers(members []int, limit int) ([]int, error) {
	sorted := slices.Clone(members)
	slices.Sort(sorted)
	if len(slices.Compact(slices.Clone(sorted))) != len(sorted) {
		return nil, invalid("A pull request is in the group once.")
	}
	if len(sorted) < MinMembers || len(sorted) > limit {
		return nil, invalid("A review group has %d to %d pull requests.", MinMembers, MaxMembers)
	}
	if sorted[0] <= 0 {
		return nil, invalid("Pull request numbers are positive.")
	}
	return sorted, nil
}

// CheckUpdate refuses what Update would refuse of a new name or members (nil
// leaves either as it is), with the same InvalidError, and writes nothing.
func CheckUpdate(name *string, members []int) error {
	if name != nil {
		if _, err := cleanName(*name); err != nil {
			return err
		}
	}
	if members != nil {
		if _, err := cleanMembers(members); err != nil {
			return err
		}
	}
	return nil
}

// The reasons and member methods of the group scopers' units.
const (
	stackReason  = "Stacked pull requests: by one author, each based on another's branch."
	manualReason = "A person picked these pull requests to review together."
	// MethodStacked is a stack's pull request; MethodPicked one a person
	// picked for their group.
	MethodStacked = "stacked"
	MethodPicked  = "picked"
)

// savePicked writes a person's group as their unit, id: its name and its
// members, each picked. A stack group's unit becomes the person's.
func savePicked(ctx context.Context, tx *sql.Tx, id, repository, name string, members []int, now time.Time) error {
	reasons, _ := json.Marshal([]string{manualReason})
	if _, err := tx.ExecContext(ctx, `INSERT INTO units(id,repository,scoper,kind,title,intent,reasons,created,updated) VALUES(?,?,?,'',?,'',?,?,?)
ON CONFLICT(id) DO UPDATE SET scoper=excluded.scoper, title=excluded.title, reasons=excluded.reasons, updated=excluded.updated`,
		id, repository, ScoperManual, name, string(reasons), now.UnixMilli(), now.UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE unit_id=? AND type=?`, id, string(MemberPullRequest)); err != nil {
		return err
	}
	for _, n := range members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason,added_by) VALUES(?,?,?,?,1,?,?)`,
			id, string(MemberPullRequest), strconv.Itoa(n), MethodPicked, "Picked to review together.", ScoperManual); err != nil {
			return err
		}
	}
	return nil
}

// migrateGroups gives each groups row without a unit one under its ID, so
// its versions (keyed by group ID) and stack summary resolve: a stack
// group's unit, dissolved ones included, is the stack scoper's, any other
// the person's, deleted ones deleted. A group that has a unit is left alone,
// so it runs once per group. The groups table keeps the stack
// scoper's own state (SyncStacks): a stack group's members and placements.
func migrateGroups(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	moving := `NOT EXISTS (SELECT 1 FROM units u WHERE u.id=g.id)`
	// A stack group is flagged, or dissolved: deleted with its placements,
	// which a person's group never has.
	stack := `(g.stack=1 OR (g.deleted>0 AND g.chain<>'[]'))`
	scoper := `CASE WHEN ` + stack + ` THEN '` + ScoperStack + `' ELSE '` + ScoperManual + `' END`
	if _, err := tx.Exec(`INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason,added_by)
SELECT g.id, ?, CAST(j.value AS TEXT), CASE WHEN `+stack+` THEN ? ELSE ? END, 1, CASE WHEN `+stack+` THEN 'In the stack.' ELSE 'Picked to review together.' END, `+scoper+`
FROM groups g, json_each(g.members) j WHERE `+moving+` ON CONFLICT DO NOTHING`, string(MemberPullRequest), MethodStacked, MethodPicked); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO units(id,repository,scoper,kind,title,intent,reasons,created,updated,deleted)
SELECT g.id, g.repository, `+scoper+`, '', g.name, '', json_array(CASE WHEN `+stack+` THEN ? ELSE ? END), g.created, g.updated, g.deleted FROM groups g WHERE `+moving, stackReason, manualReason); err != nil {
		return err
	}
	return tx.Commit()
}

// groupsOf reads units of the group scopers as groups: a stack's with its
// placements and the members no longer open from the stack scoper's state.
func groupsOf(ctx context.Context, tx *sql.Tx, units []Unit) ([]Group, error) {
	var stacks []any
	for _, u := range units {
		if u.Scoper == ScoperStack {
			stacks = append(stacks, u.ID)
		}
	}
	chains := map[string]string{}
	if len(stacks) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT id, chain FROM groups WHERE id IN (?`+strings.Repeat(",?", len(stacks)-1)+`)`, stacks...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, chain string
			if err := rows.Scan(&id, &chain); err != nil {
				_ = rows.Close()
				return nil, err
			}
			chains[id] = chain
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	out := make([]Group, 0, len(units))
	for _, u := range units {
		g := u.Group()
		g.Name = u.Title
		g.Landed = []LandedMember{}
		if u.Scoper == ScoperStack {
			g.Stack = true
			if chain := chains[u.ID]; chain != "" {
				if err := json.Unmarshal([]byte(chain), &g.chain); err != nil {
					return nil, err
				}
			}
			for _, entry := range g.chain {
				if entry.State != "" {
					g.Landed = append(g.Landed, LandedMember{Number: entry.Number, State: entry.State})
				}
			}
			slices.SortFunc(g.Landed, func(a, b LandedMember) int { return a.Number - b.Number })
		}
		out = append(out, g)
	}
	return out, nil
}

// Create stores a new group of members of repository: a unit of the person's.
func (s *Store) Create(ctx context.Context, repository, name string, members []int) (Group, error) {
	repository = strings.ToLower(strings.TrimSpace(repository))
	if repository == "" {
		return Group{}, invalid("A review group needs a repository.")
	}
	name, err := cleanName(name)
	if err != nil {
		return Group{}, err
	}
	if members, err = cleanMembers(members); err != nil {
		return Group{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, err
	}
	defer func() { _ = tx.Rollback() }()
	id := newID()
	if err := savePicked(ctx, tx, id, repository, name, members, time.Now().UTC().Truncate(time.Millisecond)); err != nil {
		return Group{}, err
	}
	if err := tx.Commit(); err != nil {
		return Group{}, err
	}
	return s.Get(ctx, id)
}

// List returns the groups that are not deleted, newest first.
func (s *Store) List(ctx context.Context) ([]Group, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := readUnits(ctx, tx, liveUnits, groupWhere)
	if err != nil {
		return nil, err
	}
	slices.Reverse(units)
	return groupsOf(ctx, tx, units)
}

// Get returns one group, ErrNotFound when it does not exist or was deleted.
// A unit of another scoper is not a group.
func (s *Store) Get(ctx context.Context, id string) (Group, error) {
	g, unit, err := s.Reviewable(ctx, id)
	if err == nil && unit != nil {
		err = ErrNotFound
	}
	return g, err
}

// Update renames the group when name is not nil and replaces its members
// when members is not nil. Either makes a stack group the person's own.
func (s *Store) Update(ctx context.Context, id string, name *string, members []int) (Group, error) {
	return s.UpdateWith(ctx, id, func(Group) (*string, []int, error) { return name, members, nil })
}

// UpdateWith is Update with the name and members edit chooses from the
// group as the writing transaction reads it. The transaction holds the write
// lock from its start, so a check edit makes (the revision a proposal was
// read at) and the write are one step; an error edit returns writes nothing
// and is returned as it is. A stack group the person changes becomes a unit
// of theirs, which no scoper changes, and leaves the stack scoper's state.
// A review unit of any other scoper is changed the same way, read as a
// group, and becomes the person's (editUnit); remove names members of any
// type to take out of it.
func (s *Store) UpdateWith(ctx context.Context, id string, edit func(Group) (name *string, members []int, err error), remove ...Ref) (Group, error) {
	g, _, _, err := s.update(ctx, id, edit, remove...)
	return g, err
}

// update is UpdateWith that also says whether the change of a unit, not a
// group, calls for choosing again (rescope: it took work out of the unit or
// from other units) and returns the units it took open work from
// (writeMembers), whose scopers run again (API.Rescope).
func (s *Store) update(ctx context.Context, id string, edit func(Group) (name *string, members []int, err error), remove ...Ref) (Group, bool, []Unit, error) {
	done, err := s.doneOf(ctx, id)
	if err != nil {
		return Group{}, false, nil, err
	}
	// One transaction, so a concurrent SyncStacks cannot be written over.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, false, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := readUnits(ctx, tx, liveUnits, `id=?`, id)
	if err != nil {
		return Group{}, false, nil, err
	}
	if len(units) == 0 {
		return Group{}, false, nil, ErrNotFound
	}
	if !units[0].isGroup() {
		g, displaced, freed, err := editUnit(ctx, tx, units[0], edit, remove, done)
		return g, freed || len(displaced) > 0, displaced, err
	}
	if len(remove) > 0 {
		return Group{}, false, nil, invalid("A review group's members are its pull requests.")
	}
	groups, err := groupsOf(ctx, tx, units)
	if err != nil {
		return Group{}, false, nil, err
	}
	g := groups[0]
	name, members, err := edit(g)
	if err != nil {
		return Group{}, false, nil, err
	}
	if name != nil {
		if g.Name, err = cleanName(*name); err != nil {
			return Group{}, false, nil, err
		}
	}
	if members != nil {
		if g.Members, err = cleanMembers(members); err != nil {
			return Group{}, false, nil, err
		}
	} else if name != nil && g.Stack {
		// Taking over a stack group keeps its members, which must fit a
		// person's group, whose combined review reads at most MaxMembers.
		if g.Members, err = cleanMembers(g.Members); err != nil {
			return Group{}, false, nil, err
		}
	}
	if name == nil && members == nil {
		return g, false, nil, nil
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if g.Stack {
		// The stack scoper lets go of it, as when a stack dissolves.
		if _, err := tx.ExecContext(ctx, `UPDATE groups SET stack=0, deleted=? WHERE id=?`, now.UnixMilli(), id); err != nil {
			return Group{}, false, nil, err
		}
	}
	if err := savePicked(ctx, tx, id, g.Repository, g.Name, g.Members, now); err != nil {
		return Group{}, false, nil, err
	}
	g.Stack, g.Landed, g.chain, g.UpdatedAt = false, []LandedMember{}, nil, now
	return g, false, nil, tx.Commit()
}

// Delete removes the group from every list. Its versions stay in the store,
// and the members' own reviews are never touched. A deleted stack group
// keeps its flag in the stack scoper's state, so SyncStacks makes no new
// group for its pull requests.
func (s *Store) Delete(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UnixMilli()
	result, err := tx.ExecContext(ctx, `UPDATE units SET deleted=? WHERE id=? AND deleted=0 AND `+groupWhere, now, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE groups SET deleted=? WHERE id=? AND deleted=0`, now, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Latest returns the group's latest version, store.ErrNotFound when it has
// none.
func (s *Store) Latest(ctx context.Context, id string) (store.Version, error) {
	return s.load(ctx, id, 0)
}

// Version returns one version, store.ErrNotFound when it does not exist.
func (s *Store) Version(ctx context.Context, id string, version int) (store.Version, error) {
	if version <= 0 {
		return store.Version{}, errors.New("version must be positive")
	}
	return s.load(ctx, id, version)
}

func (s *Store) load(ctx context.Context, id string, version int) (store.Version, error) {
	query, args := `SELECT metadata,document FROM versions WHERE group_id=?`, []any{id}
	if version > 0 {
		query += ` AND version=?`
		args = append(args, version)
	}
	var metadata, document []byte
	err := s.db.QueryRowContext(ctx, query+` ORDER BY version DESC LIMIT 1`, args...).Scan(&metadata, &document)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Version{}, store.ErrNotFound
	}
	if err != nil {
		return store.Version{}, err
	}
	v := store.Version{Document: document}
	return v, json.Unmarshal(metadata, &v.Metadata)
}

// Versions returns every version's metadata and members, newest first.
func (s *Store) Versions(ctx context.Context, id string) ([]VersionInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT metadata, summary FROM versions WHERE group_id=? ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionInfo{}
	for rows.Next() {
		var metadata, summary []byte
		if err := rows.Scan(&metadata, &summary); err != nil {
			return nil, err
		}
		decoded, err := decodeSummary(0, metadata, summary)
		if err != nil {
			return nil, err
		}
		out = append(out, VersionInfo{Metadata: *decoded.Latest, Members: decoded.Reviewed, Commits: decoded.ReviewedCommits, Approved: decoded.ReviewedApproved})
	}
	return out, rows.Err()
}

// VersionInfo is a version as Versions lists it: its metadata and the
// members it covers, each at the head and with the review version it read,
// a unit's commits without a pull request it read, and the members it read
// as approved (null for a version made before versions recorded them).
type VersionInfo struct {
	store.Metadata
	Members  []ReviewedMember `json:"members"`
	Commits  []string         `json:"commits,omitempty"`
	Approved []int            `json:"approved"`
}

// Summary returns what the list shows of the group's versions.
func (s *Store) Summary(ctx context.Context, id string) (Summary, error) {
	out := Summary{Reviewed: []ReviewedMember{}}
	var metadata, summary []byte
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM versions WHERE group_id=?), metadata, summary FROM versions WHERE group_id=? ORDER BY version DESC LIMIT 1`, id, id).Scan(&out.VersionCount, &metadata, &summary)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return decodeSummary(out.VersionCount, metadata, summary)
}

// Summaries reads the latest summary and version count of every live group
// and review unit (every group is a unit) in one query. Those without versions have no entry.
func (s *Store) Summaries(ctx context.Context) (map[string]Summary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.group_id, c.n, v.metadata, v.summary
FROM (SELECT group_id, COUNT(*) AS n, MAX(version) AS latest FROM versions
      WHERE group_id IN (SELECT id FROM units WHERE deleted=0)
      GROUP BY group_id) c
JOIN versions v ON v.group_id=c.group_id AND v.version=c.latest`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Summary{}
	for rows.Next() {
		var id string
		var count int
		var metadata, summary []byte
		if err := rows.Scan(&id, &count, &metadata, &summary); err != nil {
			return nil, err
		}
		value, err := decodeSummary(count, metadata, summary)
		if err != nil {
			return nil, err
		}
		out[id] = value
	}
	return out, rows.Err()
}

func decodeSummary(count int, metadata, summary []byte) (Summary, error) {
	out := Summary{VersionCount: count, Latest: &store.Metadata{}, Reviewed: []ReviewedMember{}}
	if err := json.Unmarshal(metadata, out.Latest); err != nil {
		return out, err
	}
	var stored versionSummary
	if err := json.Unmarshal(summary, &stored); err != nil {
		return out, err
	}
	out.RiskScore = stored.RiskScore
	if stored.Members != nil {
		out.Reviewed = stored.Members
	}
	out.ReviewedCommits = stored.Commits
	out.ReviewedApproved = stored.Approved
	return out, nil
}

// versionSummary is copied out of a version's document when it is put, so
// the list reads no document.
type versionSummary struct {
	Members   []ReviewedMember `json:"members"`
	RiskScore json.RawMessage  `json:"risk_score,omitempty"`
	Commits   []string         `json:"commits,omitempty"`
	// Approved is never omitted, so a version without it is one made before
	// versions recorded it (Summary.ReviewedApproved).
	Approved []int `json:"approved"`
}

// Put appends v only while previous is still the latest version of the
// group, or of the review unit (Reviewable), id names (0 for none). The
// document must be the group's: a review of its repository with a stack, at
// version previous+1.
func (s *Store) Put(ctx context.Context, id string, previous int, v store.Version) error {
	return s.put(ctx, id, previous, v, nil, nil)
}

// put is Put recording the commits without a pull request the version read,
// and the open members it read as approved.
// It reads live units, chosen or not, so a review that finishes after its
// unit lost the choice is still kept.
func (s *Store) put(ctx context.Context, id string, previous int, v store.Version, commits []string, approved []int) error {
	g, _, err := s.reviewable(ctx, liveUnits, id)
	if err != nil {
		return err
	}
	var doc struct {
		Review struct {
			Repository string `json:"repository"`
			Version    int    `json:"version"`
		} `json:"review"`
		Summary struct {
			RiskScore json.RawMessage `json:"risk_score"`
		} `json:"summary"`
		Stack *struct {
			Members []ReviewedMember `json:"members"`
		} `json:"stack"`
	}
	if previous < 0 || v.Metadata.Version != previous+1 || !json.Valid(v.Document) {
		return errors.New("invalid group review version")
	}
	if err := json.Unmarshal(v.Document, &doc); err != nil {
		return err
	}
	if err := validAttachments(v.Document, v.Attachments); err != nil {
		return err
	}
	if doc.Stack == nil || len(doc.Stack.Members) == 0 || doc.Review.Version != v.Metadata.Version || !strings.EqualFold(doc.Review.Repository, documentRepository(g.Repository)) {
		return errors.New("document identity does not match the group")
	}
	metadata, err := json.Marshal(v.Metadata)
	if err != nil {
		return err
	}
	if approved == nil {
		approved = []int{}
	}
	summary, err := json.Marshal(versionSummary{Members: doc.Stack.Members, RiskScore: doc.Summary.RiskScore, Commits: commits, Approved: approved})
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `INSERT INTO versions(group_id,version,metadata,summary,document) SELECT ?,?,?,?,? WHERE COALESCE((SELECT MAX(version) FROM versions WHERE group_id=?),0)=?`, id, v.Metadata.Version, metadata, summary, []byte(v.Document), id, previous)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrConflict
	}
	if err := s.putAttachments(ctx, tx, id, v.Metadata.Version, v.Attachments); err != nil {
		return err
	}
	return tx.Commit()
}

// CompleteCurrent replaces the document of the group's latest version,
// previous, with document, the same version with failed section details
// written (a details retry), only while previous is still the latest and
// unchanged; otherwise it fails with store.ErrConflict. The document must keep
// the version's identity: its repository, version, generation time and stack.
func (s *Store) CompleteCurrent(ctx context.Context, id string, previous store.Version, document []byte) error {
	type identity struct {
		Review struct {
			Repository  string `json:"repository"`
			Version     int    `json:"version"`
			GeneratedAt string `json:"generated_at"`
		} `json:"review"`
		Stack   any `json:"stack"`
		Summary struct {
			RiskScore json.RawMessage `json:"risk_score"`
		} `json:"summary"`
	}
	var before, after identity
	if previous.Metadata.Version <= 0 || !json.Valid(document) || json.Unmarshal(previous.Document, &before) != nil || json.Unmarshal(document, &after) != nil {
		return errors.New("invalid completion of the group review")
	}
	if before.Review != after.Review || before.Review.Version != previous.Metadata.Version || !reflect.DeepEqual(before.Stack, after.Stack) {
		return errors.New("completion changed the group review's identity")
	}
	conflict := fmt.Errorf("%w; complete it again using the latest document", store.ErrConflict)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// The list's summary keeps the version's members, commits and approvals;
	// its risk score follows the completed document's.
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT summary FROM versions WHERE group_id=? AND version=? AND document=? AND version=(SELECT MAX(version) FROM versions WHERE group_id=?)`, id, previous.Metadata.Version, []byte(previous.Document), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return conflict
	}
	if err != nil {
		return err
	}
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(raw, &summary); err != nil {
		return err
	}
	if len(after.Summary.RiskScore) > 0 {
		summary["risk_score"] = after.Summary.RiskScore
	} else {
		delete(summary, "risk_score")
	}
	if raw, err = json.Marshal(summary); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE versions SET document=?, summary=? WHERE group_id=? AND version=? AND document=?`, document, raw, id, previous.Metadata.Version, []byte(previous.Document))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return conflict
	}
	return tx.Commit()
}

// documentRepository is how a document names the repository: owner/name,
// without the host the registry's identity carries off github.com.
func documentRepository(identity string) string {
	if parts := strings.Split(identity, "/"); len(parts) == 3 {
		return parts[1] + "/" + parts[2]
	}
	return identity
}

// Publisher is the group as generate.Publish's version store: it ignores the
// pull request key and records no run leases (the job queue shows a running
// group job).
type Publisher struct {
	Store *Store
	Group string
	// Commits are the unit's commits without a pull request the review
	// read, recorded with the version.
	Commits []string
	// Approved are the open members the review read as approved by the
	// reader, recorded with the version.
	Approved []int
}

// Latest implements generate.Versions.
func (p Publisher) Latest(ctx context.Context, _ store.Key) (store.Version, error) {
	return p.Store.Latest(ctx, p.Group)
}

// BeginRun implements generate.Versions.
func (Publisher) BeginRun(context.Context, store.Key, time.Time) (int64, error) { return 0, nil }

// HeartbeatRun implements generate.Versions.
func (Publisher) HeartbeatRun(context.Context, int64, time.Time) error { return nil }

// FinishRun implements generate.Versions.
func (Publisher) FinishRun(context.Context, int64, string) error { return nil }

// Put implements generate.Versions.
func (p Publisher) Put(ctx context.Context, _ store.Key, previous, next store.Version) error {
	return p.Store.put(ctx, p.Group, previous.Metadata.Version, next, p.Commits, p.Approved)
}

// UnitOutdated is Outdated for a review unit, whose review leaves out the
// pull requests that closed unmerged and keeps those that merged: a member
// left (reviewed but no longer in members), a reviewed member closed
// unmerged (in closed), an open member joined (its head known but not
// reviewed), a member's current head differs from the head reviewed, or
// the reader's approvals of reviewed open members changed while one is left
// to review, so the review's done and open work is no longer the reader's.
// verdicts holds each open member with a known head: SkipApproved when the
// reader approved it at that head, SkipChangesRequested or SkipOwn when a
// unit approval would leave it (asked changes on, or the reader's own), and
// "" when it is left to review; wasApproved are those the review read as
// approved (nil when the version did not record them). Once the reader
// approved every member they can, as approving the unit does, nothing is
// left to review again. A member that merged, or whose head is unknown,
// changes nothing until the unit is reviewed again.
func UnitOutdated(members []int, reviewed []ReviewedMember, heads map[int]string, closed map[int]bool, verdicts map[int]string, wasApproved []int) bool {
	if len(reviewed) == 0 {
		return false
	}
	covered := map[int]bool{}
	approvals, left := false, false
	for _, member := range reviewed {
		covered[member.Number] = true
		if !slices.Contains(members, member.Number) || closed[member.Number] {
			return true
		}
		if head := heads[member.Number]; head != "" && !strings.EqualFold(head, member.HeadSHA) {
			return true
		}
		if verdict, open := verdicts[member.Number]; open {
			left = left || verdict == ""
			approvals = approvals || (verdict == SkipApproved) != slices.Contains(wasApproved, member.Number)
		}
	}
	for _, number := range members {
		if heads[number] != "" && !covered[number] {
			return true
		}
	}
	return wasApproved != nil && approvals && left
}

// Outdated reports whether a group review that covered reviewed no longer
// matches the group: its members changed, or a member's current head (from
// discovery; an unknown head is not counted) differs from the head reviewed.
// A group without a review is not outdated.
func Outdated(members []int, reviewed []ReviewedMember, heads map[int]string) bool {
	if len(reviewed) == 0 {
		return false
	}
	covered := make([]int, 0, len(reviewed))
	for _, member := range reviewed {
		covered = append(covered, member.Number)
		if head := heads[member.Number]; head != "" && !strings.EqualFold(head, member.HeadSHA) {
			return true
		}
	}
	slices.Sort(covered)
	current := slices.Clone(members)
	slices.Sort(current)
	return !slices.Equal(covered, current)
}
