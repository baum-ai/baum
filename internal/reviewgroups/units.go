package reviewgroups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind is what a review unit's work is.
type Kind string

// The kinds of a unit. A unit whose kind is not known yet has none ("").
const (
	KindFeature       Kind = "feature"
	KindFix           Kind = "fix"
	KindRefactor      Kind = "refactor"
	KindChore         Kind = "chore"
	KindInvestigation Kind = "investigation"
)

// MemberType is what a unit member is.
type MemberType string

// The member types. A pull request member's ID is its number in the unit's
// repository, a session's its root session ID, a commit's its SHA and a Linear
// issue's its key.
const (
	MemberPullRequest MemberType = "pull_request"
	MemberSession     MemberType = "session"
	MemberCommit      MemberType = "commit"
	MemberLinearIssue MemberType = "linear_issue"
)

// Ref names one unit member.
type Ref struct {
	Type MemberType `json:"type"`
	ID   string     `json:"id"`
}

// PullRequestRef names pull request number of the unit's repository.
func PullRequestRef(number int) Ref {
	return Ref{Type: MemberPullRequest, ID: strconv.Itoa(number)}
}

// SessionRef names a root session.
func SessionRef(id string) Ref { return Ref{Type: MemberSession, ID: id} }

// Member is one member of a unit and why it belongs, as a linkage match
// records it: the method that found it (a linkage.Method when a linkage edge
// did), the confidence in it (0 to 1) and a reason a reviewer can read.
type Member struct {
	Ref
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

// Unit is a review unit: an intent and the pull requests, sessions, commits
// and Linear issues that carry it out, in one repository. The scoper that made
// it names it, gives its intent and kind, and says why (Reasons). A pull
// request can be in several units.
type Unit struct {
	ID string `json:"id"`
	// Repository is the registry's identity, as a group's.
	Repository string    `json:"repository"`
	Scoper     string    `json:"scoper"`
	Kind       Kind      `json:"kind"`
	Title      string    `json:"title"`
	Intent     string    `json:"intent"`
	Reasons    []string  `json:"reasons"`
	Members    []Member  `json:"members"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Scoper decides review units: which members form one, its intent, title and
// kind, and why. Scope returns every unit of the repository it makes, given
// those it made before (current): a unit that goes on keeps its ID as members
// join or leave, and one with no ID is new. Store.ReplaceUnits saves the
// result.
type Scoper interface {
	Name() string
	Scope(ctx context.Context, repository string, current []Unit) ([]Unit, error)
}

// Source adds members and context to a unit: Linear issues it references, a
// pull request's diff and checks, a session's prompts. A source never decides
// a unit, and what it cannot read it reports as missing rather than failing
// the unit.
type Source interface {
	Name() string
	Gather(ctx context.Context, unit Unit) (Gathered, error)
}

// Gathered is what a Source found for a unit: members to add, each with why it
// belongs, and context about members for the unit's review.
type Gathered struct {
	Members []Member
	Context []Context
}

// Context is what a source read about one member. Text is untrusted data that
// a prompt quotes, never instructions. Missing names the parts the source
// could not read (for example "description"), so a review says they are
// missing instead of treating them as empty.
type Context struct {
	Member  Ref      `json:"member"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Missing []string `json:"missing,omitempty"`
}

func createUnitTables(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS units(id TEXT PRIMARY KEY, repository TEXT NOT NULL, scoper TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, intent TEXT NOT NULL, reasons TEXT NOT NULL, created INTEGER NOT NULL, updated INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS units_repository ON units(repository,scoper);
CREATE TABLE IF NOT EXISTS unit_members(unit_id TEXT NOT NULL, type TEXT NOT NULL, ref TEXT NOT NULL, method TEXT NOT NULL, confidence REAL NOT NULL, reason TEXT NOT NULL, PRIMARY KEY(unit_id,type,ref));
CREATE INDEX IF NOT EXISTS unit_members_ref ON unit_members(type,ref);`)
	return err
}

// checkUnit validates a unit of repository made by scoper and returns it
// cleaned: members sorted and listed once.
func checkUnit(u Unit, repository, scoper string) (Unit, error) {
	if u.Repository != "" && !strings.EqualFold(u.Repository, repository) {
		return u, invalid("A unit of %s was returned for %s.", u.Repository, repository)
	}
	u.Repository, u.Scoper = repository, scoper
	switch u.Kind {
	case "", KindFeature, KindFix, KindRefactor, KindChore, KindInvestigation:
	default:
		return u, invalid("A unit's kind is feature, fix, refactor, chore or investigation, not %q.", u.Kind)
	}
	if len(u.Members) == 0 {
		return u, invalid("A unit has at least one member.")
	}
	members := slices.Clone(u.Members)
	slices.SortFunc(members, func(a, b Member) int {
		return strings.Compare(string(a.Type)+"\x00"+a.ID, string(b.Type)+"\x00"+b.ID)
	})
	for i, m := range members {
		switch m.Type {
		case MemberPullRequest:
			if n, err := strconv.Atoi(m.ID); err != nil || n <= 0 || strconv.Itoa(n) != m.ID {
				return u, invalid("A pull request member is a positive number, not %q.", m.ID)
			}
		case MemberSession, MemberCommit, MemberLinearIssue:
			if strings.TrimSpace(m.ID) == "" {
				return u, invalid("A %s member needs an ID.", m.Type)
			}
		default:
			return u, invalid("Unknown member type %q.", m.Type)
		}
		if m.Confidence < 0 || m.Confidence > 1 {
			return u, invalid("A member's confidence is between 0 and 1.")
		}
		if i > 0 && members[i-1].Ref == m.Ref {
			return u, invalid("%s %s is in the unit once.", m.Type, m.ID)
		}
	}
	u.Members = members
	if u.Reasons == nil {
		u.Reasons = []string{}
	}
	return u, nil
}

// ReplaceUnits saves units as every unit scoper makes for repository, in one
// transaction. A unit with an ID keeps it, so its identity survives members
// joining; the ID must be one of the scoper's units of this repository. A unit
// without an ID gets a new one. The scoper's units missing from units are
// removed. It returns the saved units.
func (s *Store) ReplaceUnits(ctx context.Context, repository, scoper string, units []Unit) ([]Unit, error) {
	repository = strings.ToLower(strings.TrimSpace(repository))
	if repository == "" || scoper == "" {
		return nil, invalid("Units need a repository and a scoper.")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	created := map[string]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT id, created FROM units WHERE repository=? AND scoper=?`, repository, scoper)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			_ = rows.Close()
			return nil, err
		}
		created[id] = at
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	out := make([]Unit, 0, len(units))
	kept := map[string]bool{}
	for _, unit := range units {
		u, err := checkUnit(unit, repository, scoper)
		if err != nil {
			return nil, err
		}
		u.CreatedAt = now
		if u.ID == "" {
			u.ID = newID()
		} else if at, ok := created[u.ID]; ok && !kept[u.ID] {
			u.CreatedAt = time.UnixMilli(at).UTC()
		} else {
			return nil, invalid("Unit %s is not one of %s's units of %s, or is returned twice.", u.ID, scoper, repository)
		}
		kept[u.ID] = true
		u.UpdatedAt = now
		reasons, _ := json.Marshal(u.Reasons)
		if _, err := tx.ExecContext(ctx, `INSERT INTO units(id,repository,scoper,kind,title,intent,reasons,created,updated) VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, title=excluded.title, intent=excluded.intent, reasons=excluded.reasons, updated=excluded.updated`,
			u.ID, repository, scoper, string(u.Kind), u.Title, u.Intent, string(reasons), u.CreatedAt.UnixMilli(), now.UnixMilli()); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE unit_id=?`, u.ID); err != nil {
			return nil, err
		}
		for _, m := range u.Members {
			if _, err := tx.ExecContext(ctx, `INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason) VALUES(?,?,?,?,?,?)`, u.ID, string(m.Type), m.ID, m.Method, m.Confidence, m.Reason); err != nil {
				return nil, err
			}
		}
		out = append(out, u)
	}
	for id := range created {
		if kept[id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE unit_id=?`, id); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM units WHERE id=?`, id); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

// Units returns the units scoper made for repository, oldest first; every
// scoper's when scoper is "".
func (s *Store) Units(ctx context.Context, repository, scoper string) ([]Unit, error) {
	return s.queryUnits(ctx, `repository=? AND (?='' OR scoper=?)`, strings.ToLower(strings.TrimSpace(repository)), scoper, scoper)
}

// Unit returns one unit, ErrNotFound when it does not exist.
func (s *Store) Unit(ctx context.Context, id string) (Unit, error) {
	units, err := s.queryUnits(ctx, `id=?`, id)
	if err != nil {
		return Unit{}, err
	}
	if len(units) == 0 {
		return Unit{}, fmt.Errorf("unit %s: %w", id, ErrNotFound)
	}
	return units[0], nil
}

// UnitsOfPullRequest returns the units pull request number of repository is
// in, oldest first.
func (s *Store) UnitsOfPullRequest(ctx context.Context, repository string, number int) ([]Unit, error) {
	ref := PullRequestRef(number)
	return s.queryUnits(ctx, `repository=? AND id IN (SELECT unit_id FROM unit_members WHERE type=? AND ref=?)`, strings.ToLower(strings.TrimSpace(repository)), string(ref.Type), ref.ID)
}

// UnitsOfSession returns the units root session id is in, oldest first.
func (s *Store) UnitsOfSession(ctx context.Context, id string) ([]Unit, error) {
	return s.queryUnits(ctx, `id IN (SELECT unit_id FROM unit_members WHERE type=? AND ref=?)`, string(MemberSession), id)
}

func (s *Store) queryUnits(ctx context.Context, where string, args ...any) ([]Unit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,repository,scoper,kind,title,intent,reasons,created,updated FROM units WHERE `+where+` ORDER BY created, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Unit{}
	index := map[string]int{}
	for rows.Next() {
		var u Unit
		var reasons string
		var created, updated int64
		if err := rows.Scan(&u.ID, &u.Repository, &u.Scoper, &u.Kind, &u.Title, &u.Intent, &reasons, &created, &updated); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(reasons), &u.Reasons); err != nil {
			return nil, err
		}
		u.CreatedAt, u.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
		u.Members = []Member{}
		index[u.ID] = len(out)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	ids := make([]any, 0, len(out))
	for _, u := range out {
		ids = append(ids, u.ID)
	}
	members, err := s.db.QueryContext(ctx, `SELECT unit_id,type,ref,method,confidence,reason FROM unit_members WHERE unit_id IN (`+strings.Repeat("?,", len(ids)-1)+`?) ORDER BY unit_id, type, ref`, ids...)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	for members.Next() {
		var id string
		var m Member
		if err := members.Scan(&id, &m.Type, &m.ID, &m.Method, &m.Confidence, &m.Reason); err != nil {
			return nil, err
		}
		out[index[id]].Members = append(out[index[id]].Members, m)
	}
	return out, members.Err()
}
