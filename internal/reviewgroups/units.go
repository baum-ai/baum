package reviewgroups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/repos"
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

// RefFeature names a feature of the feature log, by its ID, in evidence about
// the feature a member is in. A feature is not a member.
const RefFeature MemberType = "feature"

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
// AddedBy is the scoper or source that added it.
type Member struct {
	Ref
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
	AddedBy    string  `json:"added_by"`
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
	// TakenFrom is the scoper a person took the unit over from by changing
	// it (it is the manual scoper's since), empty for any other unit.
	TakenFrom string `json:"taken_from,omitempty"`
	// Chosen is whether the unit is shown and reviewed: of the units
	// holding the same work, Choose chose it (README.md, "Choosing among
	// scopers"). Choice says why it won or which unit won over it.
	Chosen bool   `json:"chosen"`
	Choice string `json:"choice,omitempty"`
	// updated is when a unit last changed by a person, or a stack's members
	// or placements; zero for none.
	updated time.Time
}

// The scopers of review groups, which run beside the scoper a repository
// picks: baum's stacks of pull requests (SyncStacks) and the person's
// (manual). A person's unit is theirs: no scoper changes it. It is a group
// ("Review together", or a stack group the person changed), or a unit of
// another scoper the person changed (TakenFrom), which stays a unit. Groups
// are read as groups (Get, List, Reviewable) and are left out of the unit
// lookups (Units with no scoper, AllUnits, UnitsOfPullRequest).
const (
	ScoperStack  = "stack"
	ScoperManual = "manual"
)

// isGroup reports whether the unit is a review group: a stack's or a group
// of the person's.
func (u Unit) isGroup() bool {
	return u.Scoper == ScoperStack || u.Scoper == ScoperManual && u.TakenFrom == ""
}

// groupWhere is the condition that reads the groups' units, and scoperUnits
// the one that leaves them out.
const (
	groupWhere  = `(scoper='` + ScoperStack + `' OR scoper='` + ScoperManual + `' AND taken_from='')`
	scoperUnits = `NOT ` + groupWhere
)

// The states a read takes units in: liveUnits are those not removed, and
// shownUnits the chosen ones. Every read that lists, shows, reviews,
// approves or merges units takes shownUnits and keeps only those that are
// units (Unit.isUnit); only a scoper reading its own units and the chooser
// take liveUnits. A group is always chosen.
const (
	liveUnits  = `deleted=0`
	shownUnits = `deleted=0 AND chosen=1`
)

// ErrUnitNotFound is a review unit that does not exist.
var ErrUnitNotFound = errors.New("review unit not found")

// ErrUnitRemoved is ErrUnitNotFound for a unit that was removed, not
// combined into another: its id was a unit's, not a group's.
var ErrUnitRemoved = fmt.Errorf("%w: removed", ErrUnitNotFound)

// Scoper decides review units: which members form one, its intent, title and
// kind, and why. Scope returns every unit of the repository it makes, given
// those it made before (current): a unit that goes on keeps its ID as members
// join or leave, and one with no ID is new. current holds only live units, so
// a scoper brings a removed unit back only by keeping or deriving its ID.
// Store.ReplaceUnits saves the result. The caller runs one scoper for a
// repository at a time.
type Scoper interface {
	Name() string
	Scope(ctx context.Context, repository string, current []Unit) ([]Unit, error)
}

// Source adds members and context to a unit: Linear issues it references, a
// pull request's diff and checks, a session's prompts. A source never decides
// a unit, and what it cannot read it reports as missing rather than failing
// the unit. Store.AddMembers saves the members it adds.
type Source interface {
	Name() string
	Gather(ctx context.Context, unit Unit) (Gathered, error)
}

// Gathered is what a Source found for a unit: members to add, each with why it
// belongs, and evidence about members for the unit's review.
type Gathered struct {
	Members  []Member
	Evidence []Evidence
}

// Evidence is what a source read about one member, or about work a member
// belongs to (a pull request's feature). Title and Text are untrusted data
// that a prompt quotes, never instructions; Text is at most MaxEvidenceText
// bytes. Missing names the parts the source could not read (for example
// "description"), so a review says they are missing instead of treating them
// as empty.
type Evidence struct {
	Member  Ref      `json:"member"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Missing []string `json:"missing,omitempty"`
}

// MaxEvidenceText bounds one Evidence's text, so a unit's evidence stays
// within what its composer can budget.
const MaxEvidenceText = 32 << 10

// Quote marks untrusted text as a quoted block: every line starts with "> ",
// so no line of it can pass for a heading or an item the source wrote.
func Quote(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimRight(strings.ReplaceAll(text, "\r", "\n"), "\n")
	if text == "" {
		return ""
	}
	return "> " + strings.ReplaceAll(text, "\n", "\n> ") + "\n"
}

// Clip cuts text to at most limit bytes, at a character boundary, ending a
// cut text with a line that says so.
func Clip(text string, limit int) string {
	const mark = "\n[cut]"
	if len(text) <= limit {
		return text
	}
	if limit <= len(mark) {
		return ""
	}
	return strings.ToValidUTF8(text[:limit-len(mark)], "") + mark
}

func createUnitTables(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS units(id TEXT PRIMARY KEY, repository TEXT NOT NULL, scoper TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, intent TEXT NOT NULL, reasons TEXT NOT NULL, created INTEGER NOT NULL, deleted INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS units_repository ON units(repository,scoper);
CREATE TABLE IF NOT EXISTS unit_members(unit_id TEXT NOT NULL, type TEXT NOT NULL, ref TEXT NOT NULL, method TEXT NOT NULL, confidence REAL NOT NULL, reason TEXT NOT NULL, added_by TEXT NOT NULL, PRIMARY KEY(unit_id,type,ref));
CREATE INDEX IF NOT EXISTS unit_members_ref ON unit_members(type,ref);
CREATE TABLE IF NOT EXISTS commit_approvals(repository TEXT NOT NULL, sha TEXT NOT NULL, unit_id TEXT NOT NULL, note TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(repository, sha));`)
	if err != nil {
		return err
	}
	for column, definition := range map[string]string{"updated": "INTEGER NOT NULL DEFAULT 0", "taken_from": "TEXT NOT NULL DEFAULT ''",
		"chosen": "INTEGER NOT NULL DEFAULT 1", "choice": "TEXT NOT NULL DEFAULT ''", "combined_into": "TEXT NOT NULL DEFAULT ''"} {
		var found int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('units') WHERE name=?`, column).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			if _, err := db.Exec(`ALTER TABLE units ADD COLUMN ` + column + ` ` + definition); err != nil {
				return err
			}
		}
	}
	return nil
}

// renamedChoices are the words of recorded choices (Unit.Choice) that named
// the scopers repos.RenamedUnitScopers renamed, and their current words:
// the scoper after a unit's quoted title (describe), and the rule a choice
// ends with (why).
var renamedChoices = [][2]string{
	{`" (Linear issue)`, `" (issue)`}, {`" (Linear issue, yours)`, `" (issue, yours)`},
	{`" (Linear project)`, `" (project)`}, {`" (Linear project, yours)`, `" (project, yours)`},
}

// renamedRules are the rules a recorded choice ends with that named the
// renamed scopers, and their current words.
var renamedRules = [][2]string{
	{"A Linear issue wins over its project.", "An issue wins over its project."},
	{"A Linear project packing several issues loses to a narrower unit.", "A project packing several issues loses to a narrower unit."},
	{"A Linear project wins nothing by size over work its issues' units hold.", "A project wins nothing by size over work its issues' units hold."},
	{"The firmer link wins: Linear issue.", "The firmer link wins: issue."},
	{"The firmer link wins: Linear project.", "The firmer link wins: project."},
}

// renameScopers moves the units of the scopers renamed since they were
// stored (repos.RenamedUnitScopers) to their current names: each unit's
// scoper and the scoper a person's unit was taken from, the scoper its
// members were added by, and the scoper names its recorded choice uses.
// Unit IDs stay, so a unit keeps its saved reviews. Units already renamed
// are left alone, so it changes each unit once.
func renameScopers(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for earlier, current := range repos.RenamedUnitScopers {
		for _, statement := range []string{`UPDATE units SET scoper=? WHERE scoper=?`, `UPDATE units SET taken_from=? WHERE taken_from=?`,
			`UPDATE unit_members SET added_by=? WHERE added_by=?`} {
			if _, err := tx.Exec(statement, current, earlier); err != nil {
				return err
			}
		}
	}
	for _, words := range renamedChoices {
		if _, err := tx.Exec(`UPDATE units SET choice=replace(choice,?,?) WHERE instr(choice,?)>0`, words[0], words[1], words[0]); err != nil {
			return err
		}
	}
	for _, words := range renamedRules {
		if _, err := tx.Exec(`UPDATE units SET choice=substr(choice,1,length(choice)-length(?1))||?2 WHERE substr(choice,-length(?1))=?1`, words[0], words[1]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// checkUnitMembers validates members added by addedBy and returns them sorted,
// each marked as addedBy's.
func checkUnitMembers(members []Member, addedBy string) ([]Member, error) {
	members = slices.Clone(members)
	slices.SortFunc(members, func(a, b Member) int {
		return strings.Compare(string(a.Type)+"\x00"+a.ID, string(b.Type)+"\x00"+b.ID)
	})
	for i, m := range members {
		switch m.Type {
		case MemberPullRequest:
			if n, err := strconv.Atoi(m.ID); err != nil || n <= 0 || strconv.Itoa(n) != m.ID {
				return nil, invalid("A pull request member is a positive number, not %q.", m.ID)
			}
		case MemberSession, MemberCommit, MemberLinearIssue:
			if strings.TrimSpace(m.ID) == "" {
				return nil, invalid("A %s member needs an ID.", m.Type)
			}
		default:
			return nil, invalid("Unknown member type %q.", m.Type)
		}
		if !(m.Confidence >= 0 && m.Confidence <= 1) {
			return nil, invalid("A member's confidence is between 0 and 1.")
		}
		if i > 0 && members[i-1].Ref == m.Ref {
			return nil, invalid("%s %s is in the unit once.", m.Type, m.ID)
		}
		members[i].AddedBy = addedBy
	}
	return members, nil
}

// checkUnit validates a unit of repository made by scoper and returns it with
// only the scoper's members: those without AddedBy or with the scoper's.
// Members a source added are kept as stored.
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
	own := []Member{}
	for _, m := range u.Members {
		if m.AddedBy == "" || m.AddedBy == scoper {
			own = append(own, m)
		}
	}
	if len(own) == 0 {
		return u, invalid("A unit has at least one member.")
	}
	members, err := checkUnitMembers(own, scoper)
	if err != nil {
		return u, err
	}
	u.Members = members
	if u.Reasons == nil {
		u.Reasons = []string{}
	}
	return u, nil
}

// ReplaceUnits saves units as every unit scoper makes for repository, in one
// transaction, and returns them as stored. A unit with an ID keeps it, so its
// identity survives members joining; the ID must be one of the scoper's units
// of this repository, a removed one included, which comes back. A unit
// without an ID gets a new one. The scoper's units missing from units are
// removed: marked deleted and left out of every lookup, so the scoper can
// bring one back, with the members sources added, by returning its ID again.
// The scoper's members of a unit are replaced; those a source added stay.
// An open pull request or commit of a unit a person took over, from any
// scoper, is left out of the scoper's units: the person's choice wins. A
// merged or closed one stays, as context. A unit that loses members so
// and keeps no pull request or commit is not made.
func (s *Store) ReplaceUnits(ctx context.Context, repository, scoper string, units []Unit) ([]Unit, error) {
	repository = strings.ToLower(strings.TrimSpace(repository))
	if repository == "" || scoper == "" {
		return nil, invalid("Units need a repository and a scoper.")
	}
	done, err := s.heldDone(ctx, repository)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	ids, err := replaceUnits(ctx, tx, repository, scoper, units, done)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	saved, err := s.Units(ctx, repository, scoper)
	if err != nil {
		return nil, err
	}
	order := make(map[string]int, len(ids))
	for i, id := range ids {
		order[id] = i
	}
	slices.SortFunc(saved, func(a, b Unit) int { return order[a.ID] - order[b.ID] })
	return saved, nil
}

// replaceUnits is ReplaceUnits in tx, for a repository already normalised. It
// returns the units' IDs in order. The person's members in done (merged or
// closed pull requests) stay in the scoper's units as context.
func replaceUnits(ctx context.Context, tx *sql.Tx, repository, scoper string, units []Unit, done map[Ref]bool) ([]string, error) {
	// existing holds the scoper's units of the repository, removed ones
	// too, and whether each is live.
	existing := map[string]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT id, deleted=0 FROM units WHERE repository=? AND scoper=?`, repository, scoper)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var live bool
		if err := rows.Scan(&id, &live); err != nil {
			_ = rows.Close()
			return nil, err
		}
		existing[id] = live
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	held, err := heldMembers(ctx, tx, repository, scoper == ScoperStack)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(held, func(ref Ref, _ bool) bool { return done[ref] })
	now := time.Now().UTC().Truncate(time.Millisecond).UnixMilli()
	ids := make([]string, 0, len(units))
	kept := map[string]bool{}
	for _, unit := range units {
		u, err := checkUnit(unit, repository, scoper)
		if err != nil {
			return nil, err
		}
		// A person's unit keeps its members: the scoper's unit keeps the
		// rest, unless they were all its work.
		if n := len(u.Members); slices.ContainsFunc(u.Members, func(m Member) bool { return held[m.Ref] }) {
			u.Members = slices.DeleteFunc(u.Members, func(m Member) bool { return held[m.Ref] })
			if len(u.Members) < n && !holdsWork(u.Members) {
				continue
			}
		}
		if u.ID == "" {
			u.ID = newID()
		} else if _, ok := existing[u.ID]; !ok || kept[u.ID] {
			// A scoper's bug or two runs at once, not a person's input.
			return nil, fmt.Errorf("unit %s is not one of %s's units of %s, or is returned twice", u.ID, scoper, repository)
		}
		kept[u.ID] = true
		ids = append(ids, u.ID)
		reasons, _ := json.Marshal(u.Reasons)
		if _, err := tx.ExecContext(ctx, `INSERT INTO units(id,repository,scoper,kind,title,intent,reasons,created) VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, title=excluded.title, intent=excluded.intent, reasons=excluded.reasons, deleted=0`,
			u.ID, repository, scoper, string(u.Kind), u.Title, u.Intent, string(reasons), now); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM unit_members WHERE unit_id=? AND added_by=?`, u.ID, scoper); err != nil {
			return nil, err
		}
		// The scoper's claim on a member replaces a source's.
		for _, m := range u.Members {
			if _, err := tx.ExecContext(ctx, `INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason,added_by) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(unit_id,type,ref) DO UPDATE SET method=excluded.method, confidence=excluded.confidence, reason=excluded.reason, added_by=excluded.added_by`,
				u.ID, string(m.Type), m.ID, m.Method, m.Confidence, m.Reason, scoper); err != nil {
				return nil, err
			}
		}
	}
	// A removed unit is kept, marked deleted, so the scoper can bring it back.
	for id, live := range existing {
		if !live || kept[id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE units SET deleted=? WHERE id=?`, now, id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// heldMembers are the members of the units in repository a person took
// over from any scoper, which no scoper's unit holds. With added, only the
// members the person added to them (methodAdded): a stack keeps a pull
// request a person's change of another unit did not take, so renaming,
// removing or splitting takes nothing from it.
func heldMembers(ctx context.Context, tx querier, repository string, added bool) (map[Ref]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.type, m.ref FROM unit_members m JOIN units u ON u.id=m.unit_id
WHERE u.repository=? AND u.scoper=? AND u.taken_from!='' AND u.deleted=0 AND u.chosen=1 AND (? OR m.method=?)`, repository, ScoperManual, !added, methodAdded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Ref]bool{}
	for rows.Next() {
		var ref Ref
		if err := rows.Scan(&ref.Type, &ref.ID); err != nil {
			return nil, err
		}
		out[ref] = true
	}
	return out, rows.Err()
}

// heldDone reads which members of the person's units are merged or closed
// pull requests (doneWork), before ReplaceUnits' transaction.
func (s *Store) heldDone(ctx context.Context, repository string) (map[Ref]bool, error) {
	if s.Facts == nil {
		return map[Ref]bool{}, nil
	}
	held, err := heldMembers(ctx, s.db, repository, false)
	if err != nil {
		return nil, err
	}
	members := make([]Member, 0, len(held))
	for ref := range held {
		members = append(members, Member{Ref: ref})
	}
	return s.doneWork(ctx, repository, members)
}

// AddMembers adds the members source found for a unit. A member already in
// the unit keeps what the scoper or another source recorded; the source's own
// members are updated. They stay when the scoper runs again.
func (s *Store) AddMembers(ctx context.Context, unitID, source string, members []Member) error {
	if source == "" {
		return invalid("Members need the source that adds them.")
	}
	members, err := checkUnitMembers(members, source)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var found int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM units WHERE id=? AND deleted=0`, unitID).Scan(&found); err != nil {
		return err
	}
	if found == 0 {
		return fmt.Errorf("unit %s: %w", unitID, ErrUnitNotFound)
	}
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO unit_members(unit_id,type,ref,method,confidence,reason,added_by) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(unit_id,type,ref) DO UPDATE SET method=excluded.method, confidence=excluded.confidence, reason=excluded.reason WHERE added_by=excluded.added_by`,
			unitID, string(m.Type), m.ID, m.Method, m.Confidence, m.Reason, source); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Units returns the units scoper made for repository, oldest first, chosen
// or not and with any number of pull requests; the units (Unit.isUnit) of
// every scoper but the group scopers' when scoper is "".
func (s *Store) Units(ctx context.Context, repository, scoper string) ([]Unit, error) {
	repository = strings.ToLower(strings.TrimSpace(repository))
	if scoper == "" {
		return s.queryUnits(ctx, `repository=? AND `+scoperUnits, repository)
	}
	return s.queryUnitsIn(ctx, liveUnits, `repository=? AND scoper=?`, repository, scoper)
}

// AllUnits returns every unit (Unit.isUnit) of every repository, oldest
// first, but the group scopers'.
func (s *Store) AllUnits(ctx context.Context) ([]Unit, error) {
	return s.queryUnits(ctx, scoperUnits)
}

// Unit returns one unit (Unit.isUnit) of any scoper, a group's included,
// ErrUnitNotFound when it does not exist, was not chosen or holds fewer than
// two pull requests.
func (s *Store) Unit(ctx context.Context, id string) (Unit, error) {
	units, err := s.queryUnits(ctx, `id=?`, id)
	if err != nil {
		return Unit{}, err
	}
	if len(units) == 0 {
		return Unit{}, fmt.Errorf("unit %s: %w", id, ErrUnitNotFound)
	}
	return units[0], nil
}

// CombinedInto returns the shown unit that unit id, removed, was combined
// into (Combine), following later combines; ErrUnitRemoved when id, or what
// it went into, was removed otherwise, and ErrUnitNotFound when id is live,
// no unit's, or what it went into is not shown.
func (s *Store) CombinedInto(ctx context.Context, id string) (Unit, error) {
	seen := map[string]bool{}
	for !seen[id] {
		seen[id] = true
		var into string
		err := s.db.QueryRowContext(ctx, `SELECT combined_into FROM units WHERE id=? AND deleted<>0`, id).Scan(&into)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err == nil && into == "" {
			return Unit{}, fmt.Errorf("unit %s: %w", id, ErrUnitRemoved)
		}
		if err != nil {
			return Unit{}, err
		}
		if u, err := s.Unit(ctx, into); !errors.Is(err, ErrUnitNotFound) {
			return u, err
		}
		id = into
	}
	return Unit{}, fmt.Errorf("unit %s: %w", id, ErrUnitNotFound)
}

// UnitsOfPullRequest returns the units (Unit.isUnit) pull request number of
// repository is in, oldest first, but the group scopers'.
func (s *Store) UnitsOfPullRequest(ctx context.Context, repository string, number int) ([]Unit, error) {
	units, err := s.ChosenOfPullRequest(ctx, repository, number)
	if err != nil {
		return nil, err
	}
	return s.shown(ctx, units)
}

// ChosenOfPullRequest returns the chosen units pull request number of
// repository is in, oldest first, but the group scopers', those with one
// pull request included: no unit, but the pull request's own review reads
// their intent, issues and sessions (assemble.UnitContext).
func (s *Store) ChosenOfPullRequest(ctx context.Context, repository string, number int) ([]Unit, error) {
	ref := PullRequestRef(number)
	return s.queryUnitsIn(ctx, shownUnits, `repository=? AND `+scoperUnits+` AND id IN (SELECT unit_id FROM unit_members WHERE type=? AND ref=?)`, strings.ToLower(strings.TrimSpace(repository)), string(ref.Type), ref.ID)
}

// RemovedUnits returns the units scoper made for repository that it no
// longer returns, so it can bring one back by its ID (ReplaceUnits).
func (s *Store) RemovedUnits(ctx context.Context, repository, scoper string) ([]Unit, error) {
	return s.queryUnitsIn(ctx, "deleted!=0", `repository=? AND scoper=?`, strings.ToLower(strings.TrimSpace(repository)), scoper)
}

// queryUnits reads the units (Unit.isUnit) matching where, and their
// members in one transaction, so a unit never pairs one ReplaceUnits'
// metadata with another's members.
func (s *Store) queryUnits(ctx context.Context, where string, args ...any) ([]Unit, error) {
	units, err := s.queryUnitsIn(ctx, shownUnits, where, args...)
	if err != nil {
		return nil, err
	}
	return s.shown(ctx, units)
}

// shown keeps those of units that are units (Unit.isUnit), reading their
// pull requests' states (Facts) and, with a merged one, which have a saved
// review (Reviewed), once per repository. States that cannot be read count
// every pull request, as without Facts; without Reviewed every merged one
// counts. When Reviewed fails, no merged one counts, as none is known to
// have a saved review, and closed ones still do not.
func (s *Store) shown(ctx context.Context, units []Unit) ([]Unit, error) {
	pulls := map[string][]int{}
	for _, u := range units {
		if numbers := u.PullRequests(); s.Facts != nil && !u.isGroup() && len(numbers) >= MinMembers {
			pulls[u.Repository] = append(pulls[u.Repository], numbers...)
		}
	}
	counts := map[string]map[int]bool{}
	for repository, numbers := range pulls {
		slices.Sort(numbers)
		facts, err := s.Facts(ctx, repository, slices.Compact(numbers), nil, nil)
		if err == nil && s.Reviewed != nil && slices.ContainsFunc(numbers, func(n int) bool { return facts.Pulls[n].State == StateMerged }) {
			reviewed, rerr := s.Reviewed(ctx, repository)
			if rerr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				slog.Debug("review units: read saved reviews", "repository", repository, "error", rerr)
			}
			for n, f := range facts.Pulls {
				if f.State == StateMerged && !reviewed[n] {
					f.State = StateClosed
					facts.Pulls[n] = f
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slog.Debug("review units: read members' states", "repository", repository, "error", err)
			continue
		}
		counts[repository] = map[int]bool{}
		for n, f := range facts.Pulls {
			counts[repository][n] = f.State != StateClosed
		}
	}
	return slices.DeleteFunc(units, func(u Unit) bool { return !u.isUnit(counts[u.Repository]) }), nil
}

// isUnit reports whether u is a unit: a group, or a scoper's unit whose
// review reads two or more pull requests, its open ones and as context its
// merged ones with a saved review. counts says whether each pull request
// read counts (a closed unmerged one, or a merged one without a saved
// review, does not); one not in it counts. A unit with fewer, commits
// without a pull request beside them or not, is no unit: nothing lists,
// shows, reviews, approves or merges it, while the chooser still weighs it
// and its pull request's own review reads it (ChosenOfPullRequest).
func (u Unit) isUnit(counts map[int]bool) bool {
	if u.isGroup() {
		return true
	}
	n := 0
	for _, number := range u.PullRequests() {
		if counted, known := counts[number]; counted || !known {
			n++
		}
	}
	return n >= MinMembers
}

// queryUnitsIn reads the units in state (liveUnits, shownUnits or
// deleted!=0) matching where.
func (s *Store) queryUnitsIn(ctx context.Context, state, where string, args ...any) ([]Unit, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return readUnits(ctx, tx, state, where, args...)
}

// querier reads in a transaction or, before one, from the database.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// readUnits reads the units in state matching where, in tx.
func readUnits(ctx context.Context, tx querier, state, where string, args ...any) ([]Unit, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,repository,scoper,kind,title,intent,reasons,created,updated,taken_from,chosen,choice FROM units WHERE `+state+` AND `+where+` ORDER BY created, id`, args...)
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
		if err := rows.Scan(&u.ID, &u.Repository, &u.Scoper, &u.Kind, &u.Title, &u.Intent, &reasons, &created, &updated, &u.TakenFrom, &u.Chosen, &u.Choice); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(reasons), &u.Reasons); err != nil {
			return nil, err
		}
		u.CreatedAt = time.UnixMilli(created).UTC()
		if updated > 0 {
			u.updated = time.UnixMilli(updated).UTC()
		}
		u.Members = []Member{}
		index[u.ID] = len(out)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	members, err := tx.QueryContext(ctx, `SELECT unit_id,type,ref,method,confidence,reason,added_by FROM unit_members WHERE unit_id IN (SELECT id FROM units WHERE `+state+` AND `+where+`) ORDER BY unit_id, type, ref`, args...)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	for members.Next() {
		var id string
		var m Member
		if err := members.Scan(&id, &m.Type, &m.ID, &m.Method, &m.Confidence, &m.Reason, &m.AddedBy); err != nil {
			return nil, err
		}
		out[index[id]].Members = append(out[index[id]].Members, m)
	}
	return out, members.Err()
}

// Reviewable returns what a review of several pull requests reads by ID: a
// unit read as a group. A group's unit (a stack's or a person's) comes
// without the unit, as Get reads it; any other scoper's with it, as a group
// named after its title (falling back to "Review unit") with its pull request
// members. Every review's versions are kept as a group's, keyed by the
// unit's ID. ErrNotFound when no unit (Unit.isUnit) has id.
func (s *Store) Reviewable(ctx context.Context, id string) (Group, *Unit, error) {
	g, unit, err := s.reviewable(ctx, shownUnits, id)
	if err != nil || unit == nil {
		return g, unit, err
	}
	if shown, err := s.shown(ctx, []Unit{*unit}); err != nil {
		return Group{}, nil, err
	} else if len(shown) == 0 {
		return Group{}, nil, ErrNotFound
	}
	return g, unit, nil
}

// Saved reads a unit that is not shown, as Reviewable reads a shown one: a
// scoper's unit not chosen, removed or holding fewer than two pull requests
// (Unit.isUnit) that has saved versions, but one
// combined into a unit that is shown, so its page
// still shows them, read only. ErrNotFound for any other.
func (s *Store) Saved(ctx context.Context, id string) (Group, *Unit, error) {
	var saved bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM versions WHERE group_id=?)`, id).Scan(&saved); err != nil {
		return Group{}, nil, err
	}
	if !saved {
		return Group{}, nil, ErrNotFound
	}
	// A unit combined into one that is shown leads there (CombinedInto).
	if _, err := s.CombinedInto(ctx, id); err == nil {
		return Group{}, nil, ErrNotFound
	} else if !errors.Is(err, ErrUnitNotFound) {
		return Group{}, nil, err
	}
	// Any state: chosen or not, live or removed; a group is never read.
	return s.reviewable(ctx, scoperUnits, id)
}

// reviewable is Reviewable reading units in state.
func (s *Store) reviewable(ctx context.Context, state, id string) (Group, *Unit, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	units, err := readUnits(ctx, tx, state, `id=?`, id)
	if err != nil {
		return Group{}, nil, err
	}
	if len(units) == 0 {
		return Group{}, nil, ErrNotFound
	}
	u := units[0]
	if u.isGroup() {
		groups, err := groupsOf(ctx, tx, units)
		if err != nil {
			return Group{}, nil, err
		}
		return groups[0], nil, nil
	}
	return u.Group(), &u, nil
}

// Group is the unit read as a group: its title as the name, falling back to
// "Review unit", and its pull request members.
func (u Unit) Group() Group {
	g := Group{ID: u.ID, Repository: u.Repository, Name: strings.TrimSpace(u.Title), Members: u.PullRequests(), CreatedAt: u.CreatedAt, UpdatedAt: u.CreatedAt}
	if !u.updated.IsZero() {
		g.UpdatedAt = u.updated
	}
	if g.Name == "" {
		g.Name = "Review unit"
	}
	return g
}

// PullRequests are the numbers of the unit's pull request members, in order.
func (u Unit) PullRequests() []int {
	out := []int{}
	for _, m := range u.Members {
		if n, err := strconv.Atoi(m.ID); m.Type == MemberPullRequest && err == nil {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// Commits are the SHAs of the unit's commit members, commits without a pull
// request, in order.
func (u Unit) Commits() []string {
	out := []string{}
	for _, m := range u.Members {
		if m.Type == MemberCommit {
			out = append(out, m.ID)
		}
	}
	return out
}

// sameSet reports whether a and b hold the same strings.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// MaxUnitEvidence bounds the evidence a unit's review reads from its sources
// (EvidenceText), so it takes its share of the review's one bundle budget
// beside the members' code.
const MaxUnitEvidence = 64 << 10

// EvidenceText is the evidence about a unit's members for its review, within
// MaxUnitEvidence: for each item its quoted title, what it is about, the parts
// its source could not read, and its text, which the sources quoted. Each
// item gets an equal share of what the items before it left.
func EvidenceText(evidence []Evidence) string {
	var out strings.Builder
	for i, e := range evidence {
		var item strings.Builder
		fmt.Fprintf(&item, "### %s %s\n\n%s", e.Member.Type, e.Member.ID, Quote(e.Title))
		if len(e.Missing) > 0 {
			fmt.Fprintf(&item, "\nNot read: %s.\n", strings.Join(e.Missing, ", "))
		}
		if text := strings.TrimSpace(e.Text); text != "" {
			item.WriteString("\n" + text + "\n")
		}
		item.WriteString("\n")
		share := (MaxUnitEvidence - out.Len()) / (len(evidence) - i)
		out.WriteString(Clip(item.String(), share))
	}
	return out.String()
}

// ErrTooManyPullRequests refuses a review of more open pull requests than one
// review reads (generate.MaxGroupMembers).
var ErrTooManyPullRequests = errors.New("more open pull requests than one review reads")

// ErrOnePullRequest refuses the review of a unit whose review would read
// fewer than MinMembers pull requests: it is no unit (Unit.isUnit), which
// GitHub can say before the unit's lookups do.
var ErrOnePullRequest = errors.New("a review unit needs two or more open or merged pull requests")

// About is the unit's kind and intent as its review's bundle opens with
// them, the intent quoted: a scoper's model may have written it.
func (u Unit) About() string {
	kind := string(u.Kind)
	if kind == "" {
		kind = "not known"
	}
	intent := Quote(u.Intent)
	if intent == "" {
		intent = "No intent was recorded.\n"
	}
	return "Kind of work: " + kind + ".\n\nIntent:\n\n" + intent
}
