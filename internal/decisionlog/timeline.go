package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/baum-ai/baum/features"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/store"
)

// The Timeline API (README.md, "Timeline API") serves the app's Timeline
// page from the store: a repository's features of its current version and
// its sessions' current decisions, in the view models of the review
// viewer's decision log (oss/viewer/src/decision-log.ts).

// TimelinePageSize is how many rows a list answers with unless asked for
// more; TimelineMaxPage is the most it answers with.
const (
	TimelinePageSize = 50
	TimelineMaxPage  = 500
	// TimelineFilePage and TimelineMaxFilePage bound /files, as hosted.
	TimelineFilePage    = 20
	TimelineMaxFilePage = 50
)

// TimelineRegistry is what the Timeline reads of the repository registry;
// *repos.Registry is one.
type TimelineRegistry interface {
	Preferences(context.Context) (repos.Preferences, error)
	Repositories(context.Context) ([]repos.Repository, error)
}

// Person is who a session or pull request belongs to. The avatar is never
// read: the app draws initials.
type Person struct {
	Email     string  `json:"email"`
	Name      *string `json:"name"`
	Login     *string `json:"login"`
	AvatarURL *string `json:"avatar_url"`
	// aliases are the lower-cased addresses that name the same person.
	aliases []string
}

// is reports whether email names the person.
func (p *Person) is(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	return p != nil && email != "" && (strings.EqualFold(p.Email, email) || slices.Contains(p.aliases, email))
}

// noReply is the GitHub address of a login, which names a pull request's
// author: the store knows no other.
func noReply(login string) string { return login + "@users.noreply.github.com" }

// selfTTL is how long the user's identity, read from every clone, is kept.
const selfTTL = 30 * time.Second

// TimelineClone is what one request reads of a repository's clone; it reads
// each once.
type TimelineClone interface {
	// Person is who sessions in this clone belong to, by its git
	// user.email and user.name; nil when it has no address.
	Person(ctx context.Context) *Person
	// Review is the summary of the pull request's latest saved review and
	// its state against head ("current" or "outdated"), "" and "none"
	// without one.
	Review(ctx context.Context, number int, head string) (summary, state string)
}

// Timeline serves /api/timeline/.
type Timeline struct {
	Store    *Store
	Registry TimelineRegistry
	// Clone opens the repository's clone for a request; nil, or a nil
	// answer, reads nobody and no review.
	Clone func(ctx context.Context, repository string) TimelineClone
	// Login is the user's GitHub login, "" when unknown; it folds the pull
	// requests they opened into them.
	Login func(ctx context.Context) string
	// Home holds the agents' session stores, whose transcripts a decision's
	// cited prompts are read from; empty is the user's home.
	Home string
	// CursorStore is Cursor's database; empty is its default.
	CursorStore string
	// Transcripts serves a captured session's transcript, tracked or ended;
	// nil serves none.
	Transcripts *livesessions.Transcripts
	// Layouts is the repositories' layouts, shared with the feature worker;
	// nil reads each again.
	Layouts *MapLayouts
	// Changed is called after a person's edit or response; nil calls
	// nothing.
	Changed func()
	// Wake wakes the feature log, for a pull request a person asked to be
	// placed again; nil wakes nothing.
	Wake func()

	prompts timelinePrompts
	selfMu  sync.Mutex
	selfAt  time.Time
	self    *Person
	// listMu guards lists, which maps each repository to its entry; an
	// entry's own lock serializes that repository's builds, so one
	// repository's build never holds up another's.
	listMu sync.Mutex
	lists  map[string]*listEntry
	// branchTrees is the last local branch's tree the areas were viewed
	// from (localTree).
	branchTrees branchTrees
}

// listMaxAge bounds how long a list's snapshot is served while the
// repository's revision holds still, for what the revision does not cover:
// the clone's branches and the user's identity read through the clone.
const listMaxAge = 30 * time.Second

// listEntry is a repository's shared snapshot and the revision it was built
// at; mu is held while it is read or built.
type listEntry struct {
	mu       sync.Mutex
	snap     *timelineSnapshot
	revision int64
	at       time.Time
}

// revision is the repository's timeline_revision: it moves only with a write
// to a row its snapshot reads (timelinerevision.go), 0 before any.
func (s *Store) revision(ctx context.Context, repository string) (int64, error) {
	var revision int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT revision FROM timeline_revision WHERE repository=?), 0)`, repository).Scan(&revision)
	return revision, err
}

// timelineRepository names the repository a row is listed under, as the
// viewer's DecisionRepository: the registry's name is both its id and its
// full name.
type timelineRepository struct {
	ID       string `json:"id"`
	FullName string `json:"full_name"`
}

func repositoryRef(name string) *timelineRepository {
	return &timelineRepository{ID: name, FullName: name}
}

type timelineDecision struct {
	Repository *timelineRepository `json:"repository,omitempty"`
	ID         string              `json:"id"`
	SessionID  string              `json:"session_id"`
	Turn       int                 `json:"turn"`
	DecidedAt  time.Time           `json:"decided_at"`
	Who        string              `json:"who"`
	Person     *Person             `json:"person"`
	Vendor     string              `json:"vendor"`
	Category   string              `json:"category"`
	Summary    string              `json:"summary"`
	Superseded bool                `json:"superseded"`
	FileCount  int                 `json:"file_count"`
	Key        bool                `json:"key"`
	Rationale  *string             `json:"rationale,omitempty"`
}

type timelineKeyDecision struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Turn      int    `json:"turn"`
	Who       string `json:"who"`
	Category  string `json:"category"`
	Summary   string `json:"summary"`
}

type timelineFeature struct {
	Repository       *timelineRepository   `json:"repository"`
	ID               string                `json:"id"`
	Title            *string               `json:"title"`
	Description      *string               `json:"description"`
	Status           features.Status       `json:"status"`
	FirstActivityAt  *time.Time            `json:"first_activity_at"`
	LastActivityAt   *time.Time            `json:"last_activity_at"`
	SummaryPending   bool                  `json:"summary_pending"`
	People           []Person              `json:"people"`
	PullRequestCount int                   `json:"pull_request_count"`
	SessionCount     int                   `json:"session_count"`
	DecisionCount    int                   `json:"decision_count"`
	KeyDecisions     []timelineKeyDecision `json:"key_decisions"`
	// IssueKeys are the keys of the Linear issues its pull requests name,
	// so Go to finds the feature by one.
	IssueKeys      []string          `json:"issue_keys"`
	KeyCount       int               `json:"key_count"`
	OtherCount     int               `json:"other_count"`
	TopKeyDecision *timelineDecision `json:"top_key_decision"`
}

type timelinePull struct {
	Number      int                `json:"number"`
	Title       string             `json:"title"`
	State       string             `json:"state"`
	Draft       bool               `json:"draft"`
	Merged      bool               `json:"merged"`
	ReviewState string             `json:"review_state"`
	OpenedAt    *time.Time         `json:"opened_at,omitempty"`
	MergedAt    *time.Time         `json:"merged_at,omitempty"`
	Summary     *string            `json:"summary"`
	Decisions   []timelineDecision `json:"decisions"`
	Issues      []IssueLink        `json:"issues"`
}

type timelineSession struct {
	ID        string             `json:"id"`
	Person    *Person            `json:"person"`
	Vendor    string             `json:"vendor"`
	Branch    string             `json:"branch"`
	StartedAt *time.Time         `json:"started_at"`
	EndedAt   *time.Time         `json:"ended_at"`
	Decisions []timelineDecision `json:"decisions"`
}

// Handler serves the Timeline API. Every route names, or reads from, a
// picked repository whose decisions are not turned off; another is a 400
// for a list and a 404 for a detail.
func (t *Timeline) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/timeline/repositories", func(w http.ResponseWriter, r *http.Request) {
		answer, err := t.repositoryList(r.Context())
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, answer)
	})
	mux.HandleFunc("GET /api/timeline/features", func(w http.ResponseWriter, r *http.Request) {
		repositories, page, ok := t.listQuery(w, r)
		if !ok {
			return
		}
		answer, err := t.features(r.Context(), repositories, r.URL.Query(), page)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, answer)
	})
	mux.HandleFunc("GET /api/timeline/files", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		repositories, err := t.scope(r.Context(), q["repository"])
		if err != nil {
			timelineError(w, err)
			return
		}
		limit := TimelineFilePage
		if raw := q.Get("limit"); raw != "" {
			if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > TimelineMaxFilePage {
				http.Error(w, "invalid limit", http.StatusBadRequest)
				return
			}
		}
		files, err := t.files(r.Context(), repositories, q.Get("prefix"), limit)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, map[string]any{"files": files})
	})
	for path, read := range map[string]func(context.Context, []string) ([]personCount, error){
		"/api/timeline/people": t.people, "/api/timeline/features/people": t.featurePeople,
	} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			repositories, err := t.scope(r.Context(), r.URL.Query()["repository"])
			if err != nil {
				timelineError(w, err)
				return
			}
			people, err := read(r.Context(), repositories)
			if err != nil {
				timelineError(w, err)
				return
			}
			writeTimeline(w, map[string]any{"people": people})
		})
	}
	mux.HandleFunc("GET /api/timeline/facets", func(w http.ResponseWriter, r *http.Request) {
		repositories, err := t.scope(r.Context(), r.URL.Query()["repository"])
		if err != nil {
			timelineError(w, err)
			return
		}
		answer, err := t.facets(r.Context(), repositories, r.URL.Query())
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, answer)
	})
	mux.HandleFunc("GET /api/timeline/sessions/{session}/transcript", t.sessionTranscript)
	mux.HandleFunc("GET /api/timeline/features/{id}", func(w http.ResponseWriter, r *http.Request) {
		detail, err := t.feature(r.Context(), r.PathValue("id"))
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, detail)
	})
	mux.HandleFunc("GET /api/timeline/build", func(w http.ResponseWriter, r *http.Request) {
		repository, err := t.allowed(r.Context(), r.URL.Query().Get("repository"))
		if err != nil {
			timelineError(w, err)
			return
		}
		building, err := t.build(r.Context(), repository)
		if err != nil {
			timelineError(w, err)
			return
		}
		features, since, err := t.current(r.Context(), repository)
		if err != nil {
			timelineError(w, err)
			return
		}
		coverage, err := t.Store.FeatureCoverage(r.Context(), repository, VersionCurrent)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, map[string]any{"building": building, "has_features": features, "current_since": since, "current_coverage": coverage})
	})
	mux.HandleFunc("GET /api/timeline/decisions", func(w http.ResponseWriter, r *http.Request) {
		repositories, page, ok := t.listQuery(w, r)
		if !ok {
			return
		}
		answer, err := t.decisions(r.Context(), repositories, r.URL.Query(), page)
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, answer)
	})
	mux.HandleFunc("GET /api/timeline/decisions/{id}", func(w http.ResponseWriter, r *http.Request) {
		detail, err := t.decision(r.Context(), r.PathValue("id"))
		if err != nil {
			timelineError(w, err)
			return
		}
		writeTimeline(w, detail)
	})
	t.areaRoutes(mux)
	return mux
}

var (
	errTimelineNotFound   = errors.New("not found")
	errTimelineRepository = errors.New("repository is not one of your repositories with decisions on")
	errTimelineQuery      = errors.New("invalid query")
)

func timelineError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errTimelineNotFound):
		http.NotFound(w, nil)
	case errors.Is(err, errTimelineRepository), errors.Is(err, errTimelineQuery):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
}

func writeTimeline(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(body)
}

// repositoryList answers /repositories: whether the decisions switch is on,
// the picked repositories the Timeline serves and those whose decisions
// are turned off.
func (t *Timeline) repositoryList(ctx context.Context) (map[string]any, error) {
	prefs, err := t.Registry.Preferences(ctx)
	if err != nil {
		return nil, err
	}
	list, err := t.Registry.Repositories(ctx)
	if err != nil {
		return nil, err
	}
	enabled := prefs.Decisions.Enabled == nil || *prefs.Decisions.Enabled
	type servedRepository struct {
		Repository string `json:"repository"`
	}
	served, off := []servedRepository{}, []string{}
	for _, name := range servedRepositories(prefs, list) {
		served = append(served, servedRepository{Repository: name})
	}
	for _, r := range list {
		if r.Settings.Decisions != nil && !*r.Settings.Decisions {
			off = append(off, r.Repository)
		}
	}
	slices.Sort(off)
	return map[string]any{"decisions_enabled": enabled, "repositories": served, "turned_off": off}, nil
}

// servedRepositories are the picked repositories whose decisions are not
// turned off, by the registry's names. The automatic master switch is not
// read: pausing capture does not hide what was captured.
func servedRepositories(prefs repos.Preferences, list []repos.Repository) []string {
	names := []string{}
	if prefs.Decisions.Enabled != nil && !*prefs.Decisions.Enabled {
		return names
	}
	for _, r := range list {
		if r.Settings.Decisions == nil || *r.Settings.Decisions {
			names = append(names, r.Repository)
		}
	}
	slices.Sort(names)
	return names
}

// served is the repositories the Timeline serves, by name.
func (t *Timeline) served(ctx context.Context) ([]string, error) {
	prefs, err := t.Registry.Preferences(ctx)
	if err != nil {
		return nil, err
	}
	list, err := t.Registry.Repositories(ctx)
	if err != nil {
		return nil, err
	}
	return servedRepositories(prefs, list), nil
}

// allowed is the registry's name of repository when the Timeline serves
// it.
func (t *Timeline) allowed(ctx context.Context, repository string) (string, error) {
	names, err := t.scope(ctx, []string{repository})
	if err != nil {
		return "", err
	}
	return names[0], nil
}

// scope is the registry's names of the repositories asked for, each once,
// in the served order; none asked for is every served repository. One the
// Timeline does not serve is errTimelineRepository.
func (t *Timeline) scope(ctx context.Context, asked []string) ([]string, error) {
	served, err := t.served(ctx)
	if err != nil || len(asked) == 0 {
		return served, err
	}
	var names []string
	for _, repository := range asked {
		i := slices.IndexFunc(served, func(name string) bool { return strings.EqualFold(name, repository) })
		if i < 0 {
			return nil, errTimelineRepository
		}
		names = append(names, served[i])
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// listPage is a list's page: the row its cursor names, rows come after,
// and how many.
type listPage struct {
	after *listCursor
	limit int
}

type listCursor struct {
	at time.Time
	id string
}

// cursorOf names a row by its time and id, the lists' order.
func cursorOf(at time.Time, id string) *string {
	cursor := strconv.FormatInt(at.UnixMilli(), 10) + "|" + id
	return &cursor
}

// listQuery reads a list's repositories (repeated; none is every one the
// Timeline serves), cursor and limit.
func (t *Timeline) listQuery(w http.ResponseWriter, r *http.Request) ([]string, listPage, bool) {
	q := r.URL.Query()
	page := listPage{limit: TimelinePageSize}
	repositories, err := t.scope(r.Context(), q["repository"])
	if err != nil {
		timelineError(w, err)
		return nil, page, false
	}
	if raw := q.Get("cursor"); raw != "" {
		at, id, found := strings.Cut(raw, "|")
		ms, err := strconv.ParseInt(at, 10, 64)
		if !found || err != nil || id == "" {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return nil, page, false
		}
		page.after = &listCursor{at: time.UnixMilli(ms), id: id}
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > TimelineMaxPage {
			http.Error(w, "invalid limit", http.StatusBadRequest)
			return nil, page, false
		}
		page.limit = n
	}
	return repositories, page, true
}

// multi reads a parameter given repeatedly or comma separated.
func multi(q map[string][]string, name string) []string {
	var out []string
	for _, value := range q[name] {
		for part := range strings.SplitSeq(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// matchQuery is q as an FTS5 query: each word a quoted prefix, all of them
// required; "" when q has no word.
func matchQuery(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, word := range words {
		words[i] = `"` + word + `"*`
	}
	return strings.Join(words, " ")
}

// sessionID is a session's id in the Timeline: its agent and the agent's
// id, as the app's session page names it.
func sessionID(agent, id string) string { return agent + ":" + id }

// harness is the agent as the viewer names its harness.
func harness(agent string) string { return strings.ReplaceAll(agent, "-", "_") }

// timelineReader is what one request reads of the repositories' clones:
// each is opened at most once.
type timelineReader struct {
	t      *Timeline
	clones map[string]TimelineClone
}

func (t *Timeline) reader() *timelineReader {
	return &timelineReader{t: t, clones: map[string]TimelineClone{}}
}

// clone opens the repository's clone, once per request.
func (r *timelineReader) clone(ctx context.Context, repository string) TimelineClone {
	if c, ok := r.clones[repository]; ok {
		return c
	}
	var c TimelineClone
	if r.t.Clone != nil {
		c = r.t.Clone(ctx, repository)
	}
	r.clones[repository] = c
	return c
}

// self is who this machine's sessions belong to, nil when unknown: one
// person, named by the first served repository's clone, whose aliases are
// every clone's address and the GitHub address of their login (Login), which
// folds their pull requests into them. It is read at most every selfTTL.
func (r *timelineReader) self(ctx context.Context) *Person {
	t := r.t
	t.selfMu.Lock()
	defer t.selfMu.Unlock()
	now := time.Now()
	if !t.selfAt.IsZero() && now.Sub(t.selfAt) < selfTTL {
		return t.self
	}
	served, err := t.served(ctx)
	if err != nil {
		return t.self
	}
	var self *Person
	for _, repository := range served {
		clone := r.clone(ctx, repository)
		if clone == nil {
			continue
		}
		p := clone.Person(ctx)
		if p == nil || p.Email == "" {
			continue
		}
		if self == nil {
			self = &Person{Email: p.Email, Name: p.Name}
		}
		if email := strings.ToLower(p.Email); !slices.Contains(self.aliases, email) {
			self.aliases = append(self.aliases, email)
		}
	}
	if t.Login != nil {
		if login := t.Login(ctx); login != "" {
			if self == nil {
				self = &Person{Email: noReply(login)}
			}
			self.Login = &login
			self.aliases = append(self.aliases, strings.ToLower(noReply(login)))
		}
	}
	t.self, t.selfAt = self, now
	return self
}

func summaryRow(d Decision, repository string, person *Person) timelineDecision {
	turn := 0
	if len(d.Turns) > 0 {
		turn = slices.Min(d.Turns)
	}
	var ref *timelineRepository
	if repository != "" {
		ref = repositoryRef(repository)
	}
	return timelineDecision{Repository: ref, ID: d.ID, SessionID: sessionID(d.Agent, d.SessionID), Turn: turn, DecidedAt: d.DecidedAt, Who: string(d.Who),
		Person: person, Vendor: harness(d.Agent), Category: string(d.Category), Summary: d.Summary, Superseded: d.Superseded,
		FileCount: len(d.Files)}
}

// snapshotFeature is one feature of a snapshot, with what its detail reads.
type snapshotFeature struct {
	row          timelineFeature
	createdAt    time.Time
	digest       string
	pulls        []snapshotPull
	sessions     []SessionKey
	ownSessions  []SessionKey
	decisions    []attributedDecision
	keyDecisions []keyDecision
	// issueStarted is set while a Linear issue one of its pull requests is
	// for (named in its branch or title) is started.
	issueStarted bool
}

type snapshotPull struct {
	number                 int
	title, state, head     string
	author                 string
	draft, merged, bot     bool
	createdAt, activeUntil time.Time
	mergedAt               time.Time
}

type attributedDecision struct {
	Decision
	// pull is the number of the feature's pull request it is shown under,
	// 0 for its session.
	pull        int
	keyEligible bool
}

// timelineSnapshot is a repository's features of its current version,
// those not merged into another, with their attributed decisions.
type timelineSnapshot struct {
	repository string
	// version is the feature version it read, 0 without one.
	version  int64
	features map[string]*snapshotFeature
	branches map[SessionKey]string
	clone    TimelineClone
	self     *Person
}

// matched are its features q matches, every one with no searchable word in
// q, as on the decisions list. The search reads only the matching ids, so a
// search lists from the shared snapshot rather than building its own.
func (t *Timeline) matched(ctx context.Context, snap *timelineSnapshot, q string) ([]*snapshotFeature, error) {
	list := make([]*snapshotFeature, 0, len(snap.features))
	match := matchQuery(q)
	if match == "" || len(snap.features) == 0 {
		for _, f := range snap.features {
			list = append(list, f)
		}
		return list, nil
	}
	number, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(q), "#"))
	ids, err := collect(scanString)(t.Store.db.QueryContext(ctx, `SELECT id FROM feature WHERE version_id=?1 AND repository=?2
AND (rowid IN (SELECT rowid FROM feature_search WHERE feature_search MATCH ?3)
 OR id IN (SELECT fp.feature_id FROM feature_pull fp JOIN pull_request p ON p.repository=fp.repository AND p.number=fp.number
  WHERE fp.version_id=?1 AND fp.repository=?2 AND (p.number=?4 OR p.rowid IN (SELECT rowid FROM pull_search WHERE pull_search MATCH ?3)
   OR EXISTS(SELECT 1 FROM pull_request_issue i WHERE i.repository=p.repository AND i.number=p.number AND i.key=?5))))`,
		snap.version, snap.repository, match, number, linear.CanonicalKey(q)))
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if f := snap.features[id]; f != nil {
			list = append(list, f)
		}
	}
	return list, nil
}

// featureOrder is the features list's: last activity (else creation)
// newest first, then id.
func featureOrder(a, b *snapshotFeature) int {
	return cmp.Or(lastActive(b).Compare(lastActive(a)), cmp.Compare(a.row.ID, b.row.ID))
}

func lastActive(f *snapshotFeature) time.Time {
	if f.row.LastActivityAt != nil {
		return f.row.LastActivityAt.Truncate(time.Millisecond)
	}
	return f.createdAt.Truncate(time.Millisecond)
}

// placedDecisions follows a SELECT of the current decisions of version ?1 of
// repository ?2 placed in a feature: fd is the placement, f the feature it
// names, which may since be merged into another, d the decision and cs its
// session.
const placedDecisions = ` FROM feature_decision fd JOIN feature f ON f.id=fd.feature_id
JOIN current_decision d ON d.decision_id=fd.decision_id
JOIN capture_session cs ON cs.agent=d.agent AND cs.session_id=d.session_id AND cs.repository=fd.repository
WHERE fd.version_id=?1 AND fd.repository=?2 AND fd.context_version IN ('` + attributionVersion + `', '` + fallbackVersion + `')`

// snapshot reads the repository's features, or with only that one.
func (t *Timeline) snapshot(ctx context.Context, reader *timelineReader, repository, only string) (*timelineSnapshot, error) {
	db := t.Store.db
	snap := &timelineSnapshot{repository: repository, features: map[string]*snapshotFeature{}, branches: map[SessionKey]string{}}
	version, err := liveVersion(ctx, db, repository, false, t.Store.now())
	if err != nil || version == 0 {
		return snap, err
	}
	snap.version = version
	// ?3 names the one feature read, '' every one.
	type featureRow struct {
		id, title, description, digest, keys string
		pending                              bool
		created                              int64
	}
	rows, err := collect(func(rows *sql.Rows) (featureRow, error) {
		var f featureRow
		return f, rows.Scan(&f.id, &f.title, &f.description, &f.digest, &f.keys, &f.pending, &f.created)
	})(db.QueryContext(ctx, `SELECT id, title, description, digest, key_decisions_json, summarized_version < membership_version, created_at
FROM feature WHERE version_id=?1 AND repository=?2 AND merged_into IS NULL AND (?3='' OR id=?3)`, version, repository, only))
	if err != nil {
		return nil, err
	}
	for _, f := range rows {
		feature := &snapshotFeature{createdAt: time.UnixMilli(f.created), digest: f.digest}
		feature.row = timelineFeature{Repository: repositoryRef(repository), ID: f.id, People: []Person{}, KeyDecisions: []timelineKeyDecision{},
			IssueKeys: []string{}}
		// Text not written yet reads as pending while the feature is
		// behind its members, else as missing; older text stays shown.
		if f.title != "" {
			feature.row.Title, feature.row.Description = &f.title, &f.description
		} else {
			feature.row.SummaryPending = f.pending
		}
		if err := json.Unmarshal([]byte(f.keys), &feature.keyDecisions); err != nil {
			return nil, err
		}
		snap.features[f.id] = feature
	}
	if len(snap.features) == 0 {
		return snap, nil
	}
	type pullRow struct {
		feature string
		pull    snapshotPull
		created int64
		updated int64
		merged  int64
	}
	pulls, err := collect(func(rows *sql.Rows) (pullRow, error) {
		var p pullRow
		return p, rows.Scan(&p.feature, &p.pull.number, &p.pull.title, &p.pull.state, &p.pull.head, &p.pull.author, &p.pull.draft,
			&p.pull.merged, &p.pull.bot, &p.created, &p.updated, &p.merged)
	})(db.QueryContext(ctx, `SELECT fp.feature_id, p.number, p.title, p.state, p.head_sha, p.author, p.draft, p.merged_at IS NOT NULL, p.bot,
p.created_at, p.updated_at, COALESCE(p.merged_at, 0) FROM feature_pull fp JOIN pull_request p ON p.repository=fp.repository AND p.number=fp.number
WHERE fp.version_id=?1 AND fp.repository=?2 AND (?3='' OR fp.feature_id=?3) ORDER BY p.created_at DESC, p.number DESC`, version, repository, only))
	if err != nil {
		return nil, err
	}
	for _, p := range pulls {
		if f := snap.features[p.feature]; f != nil {
			p.pull.createdAt, p.pull.activeUntil = time.UnixMilli(p.created), time.UnixMilli(p.updated)
			if p.merged > 0 {
				p.pull.mergedAt = time.UnixMilli(p.merged)
			}
			f.pulls = append(f.pulls, p.pull)
		}
	}
	// The Linear issues its pull requests name (README.md, "Linear issues"):
	// their keys, and whether one a pull request is for, named in its branch
	// or title, is started, which holds its status.
	type issueRow struct {
		feature, key string
		holds        bool
	}
	issues, err := collect(func(rows *sql.Rows) (issueRow, error) {
		var i issueRow
		return i, rows.Scan(&i.feature, &i.key, &i.holds)
	})(db.QueryContext(ctx, `SELECT fp.feature_id, i.key, i.state_type='started' AND i.named_in IN ('branch','title') FROM feature_pull fp
JOIN pull_request_issue i ON i.repository=fp.repository AND i.number=fp.number
WHERE fp.version_id=?1 AND fp.repository=?2 AND (?3='' OR fp.feature_id=?3) ORDER BY i.number DESC, i.position`, version, repository, only))
	if err != nil {
		return nil, err
	}
	for _, i := range issues {
		if f := snap.features[i.feature]; f != nil {
			if !slices.Contains(f.row.IssueKeys, i.key) {
				f.row.IssueKeys = append(f.row.IssueKeys, i.key)
			}
			f.issueStarted = f.issueStarted || i.holds
		}
	}
	// The repository's captured sessions only: a session captured under
	// another repository is not this Timeline's. The join's order and index are
	// named: without statistics the planner pairs every linked commit with
	// every pull request.
	type sessionRow struct {
		feature string
		key     SessionKey
		branch  string
		own     bool
	}
	sessions, err := collect(func(rows *sql.Rows) (sessionRow, error) {
		var s sessionRow
		return s, rows.Scan(&s.feature, &s.key.Agent, &s.key.ID, &s.branch, &s.own)
	})(db.QueryContext(ctx, `SELECT DISTINCT fp.feature_id, sc.agent, sc.session_id, cs.branch, 0 FROM session_commit sc
CROSS JOIN pull_commit pc INDEXED BY pull_commit_sha ON pc.repository=sc.repository AND pc.sha=sc.sha
JOIN feature_pull fp ON fp.version_id=?1 AND fp.repository=pc.repository AND fp.number=pc.number
JOIN capture_session cs ON cs.agent=sc.agent AND cs.session_id=sc.session_id AND cs.repository=?2
WHERE sc.repository=?2 AND (?3='' OR fp.feature_id=?3)
UNION SELECT fs.feature_id, fs.agent, fs.session_id, cs.branch, 1 FROM feature_session fs
JOIN capture_session cs ON cs.agent=fs.agent AND cs.session_id=fs.session_id AND cs.repository=?2
WHERE fs.version_id=?1 AND fs.repository=?2 AND (?3='' OR fs.feature_id=?3) ORDER BY 2, 3, 1`, version, repository, only))
	if err != nil {
		return nil, err
	}
	var keys []SessionKey
	hold := func(f *snapshotFeature, key SessionKey, branch string) {
		if !slices.Contains(f.sessions, key) {
			f.sessions = append(f.sessions, key)
		}
		if _, seen := snap.branches[key]; !seen {
			keys = append(keys, key)
		}
		snap.branches[key] = branch
	}
	for _, s := range sessions {
		f := snap.features[s.feature]
		if f == nil {
			continue
		}
		hold(f, s.key, s.branch)
		if s.own {
			f.ownSessions = append(f.ownSessions, s.key)
		}
	}
	// Each decision goes where it was placed (PlaceDecisions), with its
	// session: a placement can outlive the link it was made from until the
	// worker places it again.
	type placedRow struct {
		feature, id, branch string
		key                 SessionKey
		pull                int
		keyEligible         bool
	}
	rowsPlaced, err := collect(func(rows *sql.Rows) (placedRow, error) {
		var p placedRow
		return p, rows.Scan(&p.feature, &p.id, &p.key.Agent, &p.key.ID, &p.branch, &p.keyEligible, &p.pull)
	})(db.QueryContext(ctx, `SELECT COALESCE(f.merged_into, f.id), fd.decision_id, d.agent, d.session_id, cs.branch, fd.key_eligible,
COALESCE((SELECT fp.number FROM feature_pull fp WHERE fp.version_id=fd.version_id AND fp.repository=fd.repository AND fp.number=fd.pull_number
  AND fp.feature_id=COALESCE(f.merged_into, f.id)), 0)`+placedDecisions+` AND (?3='' OR COALESCE(f.merged_into, f.id)=?3)`, version, repository, only))
	if err != nil {
		return nil, err
	}
	placed, ids := make(map[string]placedRow, len(rowsPlaced)), make([]string, 0, len(rowsPlaced))
	for _, p := range rowsPlaced {
		if f := snap.features[p.feature]; f != nil {
			hold(f, p.key, p.branch)
			placed[p.id], ids = p, append(ids, p.id)
		}
	}
	current, err := t.Store.decisionsByID(ctx, keys, nil, ids)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		for _, d := range current[key] {
			p := placed[d.ID]
			f := snap.features[p.feature]
			f.decisions = append(f.decisions, attributedDecision{Decision: d, pull: p.pull, keyEligible: p.keyEligible})
		}
	}
	snap.clone = reader.clone(ctx, repository)
	snap.self = reader.self(ctx)
	for _, f := range snap.features {
		f.summarize(snap.self)
		f.countKeys(repository, snap.self)
	}
	return snap, nil
}

// features is a page of the repositories' features, merged in featureOrder,
// or in the view and sort asked for (directory).
func (t *Timeline) features(ctx context.Context, repositories []string, q url.Values, page listPage) (map[string]any, error) {
	statuses := multi(q, "status")
	listed, err := t.listed(ctx, repositories, q)
	if err != nil {
		return nil, err
	}
	order, err := t.directory(&listed, q)
	if err != nil {
		return nil, err
	}
	var after *snapshotFeature
	if page.after != nil {
		if after, err = order.after(page.after); err != nil {
			return nil, err
		}
	}
	rows := []timelineFeature{}
	var last *snapshotFeature
	var next *string
	for _, f := range listed {
		if after != nil && order.compare(f, after) <= 0 {
			continue
		}
		if len(statuses) > 0 && !slices.Contains(statuses, string(f.row.Status)) {
			continue
		}
		if len(rows) == page.limit {
			next = order.cursor(last)
			break
		}
		rows = append(rows, f.row)
		last = f
	}
	return map[string]any{"features": rows, "next_cursor": next, "order": order.order()}, nil
}

// listed is the repositories' features a list's filters keep, in
// featureOrder. A person keeps the features they are among the people of:
// the user's (self, by any alias) those with their sessions or pull
// requests, anyone else's those with a pull request they opened.
func (t *Timeline) listed(ctx context.Context, repositories []string, q url.Values) ([]*snapshotFeature, error) {
	reader := t.reader()
	var listed []*snapshotFeature
	file := strings.TrimSuffix(strings.TrimSpace(q.Get("file")), "/")
	for _, repository := range repositories {
		snap, err := t.listSnapshot(ctx, reader, repository)
		if err != nil {
			return nil, err
		}
		matched, err := t.matched(ctx, snap, q.Get("q"))
		if err != nil {
			return nil, err
		}
		if file != "" {
			if matched, err = t.touching(ctx, snap, matched, file); err != nil {
				return nil, err
			}
		}
		listed = append(listed, matched...)
	}
	from, to, err := timeBounds(q)
	if err != nil {
		return nil, err
	}
	if from != nil || to != nil {
		// The features whose activity, else creation, overlaps [from, to).
		listed = slices.DeleteFunc(listed, func(f *snapshotFeature) bool {
			first, last := f.createdAt, f.createdAt
			if f.row.FirstActivityAt != nil {
				first, last = *f.row.FirstActivityAt, *f.row.LastActivityAt
			}
			return (from != nil && last.Before(*from)) || (to != nil && !first.Before(*to))
		})
	}
	if person := strings.ToLower(strings.TrimSpace(q.Get("person"))); person != "" {
		self := reader.self(ctx)
		if self.is(person) {
			person = strings.ToLower(self.Email)
		}
		listed = slices.DeleteFunc(listed, func(f *snapshotFeature) bool {
			return !slices.ContainsFunc(f.row.People, func(p Person) bool { return strings.EqualFold(p.Email, person) })
		})
	}
	slices.SortFunc(listed, featureOrder)
	return listed, nil
}

// listSnapshot is the repository's snapshot for a list. As the review index
// is, it is built once and shared by every list, searches too, until the
// repository's revision moves, the user's identity is read again (selfTTL)
// or it is listMaxAge old; readers never change it, and wait for a build
// under way.
func (t *Timeline) listSnapshot(ctx context.Context, reader *timelineReader, repository string) (*timelineSnapshot, error) {
	t.listMu.Lock()
	if t.lists == nil {
		t.lists = map[string]*listEntry{}
	}
	entry := t.lists[repository]
	if entry == nil {
		entry = &listEntry{}
		t.lists[repository] = entry
	}
	t.listMu.Unlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	// Read before the build: a write it races leaves the snapshot older
	// than its revision, so the next list builds again.
	revision, err := t.Store.revision(ctx, repository)
	if err != nil {
		// No revision to key on (a store opened read-only before the table
		// existed): build without keeping.
		return t.snapshot(ctx, reader, repository, "")
	}
	now := t.Store.now()
	if entry.snap != nil && entry.revision == revision && entry.snap.self == reader.self(ctx) && now.Sub(entry.at) < listMaxAge {
		return entry.snap, nil
	}
	snap, err := t.snapshot(ctx, reader, repository, "")
	if err != nil {
		return nil, err
	}
	entry.snap, entry.revision, entry.at = snap, revision, now
	return snap, nil
}

// under reports whether path is file, or inside it as a folder.
func under(path, file string) bool {
	return path == file || strings.HasPrefix(path, file+"/")
}

// touching keeps the snapshot's features with a pull request that touches
// file, or a decision that cites it, or anything under it. The pull requests'
// paths are read here, for this filter alone.
func (t *Timeline) touching(ctx context.Context, snap *timelineSnapshot, listed []*snapshotFeature, file string) ([]*snapshotFeature, error) {
	ids, err := collect(scanString)(t.Store.db.QueryContext(ctx, `SELECT fp.feature_id FROM feature_pull fp
JOIN pull_request p ON p.repository=fp.repository AND p.number=fp.number
WHERE fp.version_id=?1 AND fp.repository=?2 AND EXISTS (SELECT 1 FROM json_each(p.paths_json) WHERE value=?3 OR substr(value, 1, length(?3)+1)=?3||'/')`,
		snap.version, snap.repository, file))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(listed, func(f *snapshotFeature) bool {
		return !slices.Contains(ids, f.row.ID) && !slices.ContainsFunc(f.decisions, func(d attributedDecision) bool {
			return slices.ContainsFunc(d.Files, func(path string) bool { return under(path, file) })
		})
	}), nil
}

// timeBounds reads from (inclusive) and to (exclusive): RFC 3339 times, or
// dates, read as the local day's start.
func timeBounds(q url.Values) (from, to *time.Time, err error) {
	read := func(name string) (*time.Time, error) {
		raw := strings.TrimSpace(q.Get(name))
		if raw == "" {
			return nil, nil
		}
		if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return &at, nil
		}
		day, err := time.ParseInLocation(time.DateOnly, raw, time.Local)
		if err != nil {
			return nil, errTimelineQuery
		}
		return &day, nil
	}
	if from, err = read("from"); err == nil {
		to, err = read("to")
	}
	return from, to, err
}

// personCount is a person with how many decisions or features they have.
type personCount struct {
	Person
	DecisionCount *int `json:"decision_count,omitempty"`
	FeatureCount  *int `json:"feature_count,omitempty"`
}

// people answers /people: the user, when known, with the repositories'
// current decisions, all of them their sessions'; nobody without any.
func (t *Timeline) people(ctx context.Context, repositories []string) ([]personCount, error) {
	people := []personCount{}
	self := t.reader().self(ctx)
	if self == nil || len(repositories) == 0 {
		return people, nil
	}
	var n int
	if err := t.Store.db.QueryRowContext(ctx, `SELECT count(*) FROM decision d
JOIN capture_session cs ON cs.agent=d.agent AND cs.session_id=d.session_id
WHERE d.obsolete_at IS NULL AND cs.repository `+inList(len(repositories)), anyOf(repositories)...).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		people = append(people, personCount{Person: *self, DecisionCount: &n})
	}
	return people, nil
}

// featurePeople answers /features/people: everyone among the people of the
// repositories' features, with how many, most first, then by address.
func (t *Timeline) featurePeople(ctx context.Context, repositories []string) ([]personCount, error) {
	listed, err := t.listed(ctx, repositories, url.Values{})
	if err != nil {
		return nil, err
	}
	return countPeople(listed), nil
}

// summarize fills the feature's row from its members.
func (f *snapshotFeature) summarize(self *Person) {
	// Key decisions resolve over the decisions as the feature's text reads
	// them: in session and extraction order, then earliest first.
	earliest := make([]Decision, len(f.decisions))
	for i, d := range f.decisions {
		earliest[i] = d.Decision
	}
	slices.SortStableFunc(earliest, func(a, b Decision) int { return a.DecidedAt.Compare(b.DecidedAt) })
	slices.SortStableFunc(f.decisions, func(a, b attributedDecision) int { return b.DecidedAt.Compare(a.DecidedAt) })
	var first, last time.Time
	active := func(at time.Time) {
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	open, merged := 0, 0
	logins := map[string]bool{}
	mine := self != nil && len(f.sessions) > 0
	if self != nil && self.Login != nil {
		logins[strings.ToLower(*self.Login)] = true
	}
	for _, p := range f.pulls {
		if self != nil && self.Login != nil && !p.bot && strings.EqualFold(p.author, *self.Login) {
			mine = true
		}
		active(p.createdAt)
		active(p.activeUntil)
		switch {
		case p.merged:
			merged++
		case p.state == "open":
			open++
		}
		if p.author != "" && !p.bot && !logins[strings.ToLower(p.author)] {
			logins[strings.ToLower(p.author)] = true
			login := p.author
			// A pull request author has no address the store knows; the
			// login's GitHub address keeps people apart.
			f.row.People = append(f.row.People, Person{Email: noReply(login), Login: &login})
		}
	}
	for _, d := range f.decisions {
		active(d.DecidedAt)
	}
	if mine {
		f.row.People = append([]Person{*self}, f.row.People...)
	}
	if !first.IsZero() {
		f.row.FirstActivityAt, f.row.LastActivityAt = &first, &last
	}
	f.row.Status = features.DeriveStatus(len(f.pulls), open, merged, f.issueStarted)
	f.row.PullRequestCount, f.row.SessionCount, f.row.DecisionCount = len(f.pulls), len(f.sessions), len(f.decisions)
	for _, key := range f.keyDecisions {
		current, ok := currentKeys([]keyDecision{key}, earliest)
		if !ok {
			continue
		}
		i := slices.IndexFunc(earliest, func(d Decision) bool { return d.ID == current[0].ID })
		if !slices.ContainsFunc(f.decisions, func(d attributedDecision) bool { return d.ID == earliest[i].ID && d.keyEligible }) {
			continue
		}
		row := summaryRow(earliest[i], "", nil)
		f.row.KeyDecisions = append(f.row.KeyDecisions, timelineKeyDecision{ID: row.ID, SessionID: row.SessionID, Turn: row.Turn,
			Who: row.Who, Category: row.Category, Summary: row.Summary})
	}
}

// feature is a feature's detail, resolved by Store.ResolveFeature: one
// merged into another answers with the survivor's, one of a retired
// version as archived, one of a version being built is not found.
func (t *Timeline) feature(ctx context.Context, id string) (any, error) {
	resolved, err := t.Store.ResolveFeature(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrMergeChain) {
		return nil, errTimelineNotFound
	}
	if err != nil {
		return nil, err
	}
	repository := resolved.Repository
	if _, err := t.allowed(ctx, repository); err != nil {
		if errors.Is(err, errTimelineRepository) {
			return nil, errTimelineNotFound
		}
		return nil, err
	}
	if resolved.Archived {
		return map[string]bool{"archived": true}, nil
	}
	id = resolved.ID
	snap, err := t.snapshot(ctx, t.reader(), repository, id)
	if err != nil {
		return nil, err
	}
	f := snap.features[id]
	if f == nil {
		return nil, errTimelineNotFound
	}
	type featureRow struct {
		timelineFeature
		featureHome
		Digest *string     `json:"digest"`
		Issues []IssueLink `json:"issues"`
	}
	row := featureRow{timelineFeature: f.row}
	if row.featureHome, err = t.Store.featureHome(ctx, id); err != nil {
		return nil, err
	}
	if f.digest != "" {
		row.Digest = &f.digest
	}
	pulls := []timelinePull{}
	for _, p := range f.pulls {
		pull := pullOf(ctx, snap.clone, p)
		for _, d := range f.decisions {
			if d.pull == p.number {
				pull.Decisions = append(pull.Decisions, d.row(repository, snap.self))
			}
		}
		pulls = append(pulls, pull)
	}
	sessions := []timelineSession{}
	for _, key := range f.sessions {
		var held []timelineDecision
		for _, d := range f.decisions {
			if d.pull == 0 && d.Agent == key.Agent && d.SessionID == key.ID {
				held = append(held, d.row(repository, snap.self))
			}
		}
		if len(held) == 0 && !slices.Contains(f.ownSessions, key) {
			continue
		}
		session := sessionOf(key, snap.branches[key], snap.self)
		session.Decisions = append(session.Decisions, held...)
		sessions = append(sessions, session)
	}
	if err := t.pullSummaries(ctx, repository, pulls); err != nil {
		return nil, err
	}
	if row.Issues, err = t.pullIssues(ctx, repository, pulls); err != nil {
		return nil, err
	}
	footprint, related, err := t.Store.FeatureFootprint(ctx, id)
	if err != nil {
		return nil, err
	}
	detail := map[string]any{"repository": repositoryRef(repository), "feature": row, "pull_requests": pulls, "sessions": sessions,
		"footprint": footprint, "related": related}
	if resolved.Rebuilt {
		detail["rebuilt"] = true
	}
	return detail, nil
}

func sessionOf(key SessionKey, branch string, person *Person) timelineSession {
	return timelineSession{ID: sessionID(key.Agent, key.ID), Person: person, Vendor: harness(key.Agent), Branch: branch,
		Decisions: []timelineDecision{}}
}

// pullOf is a pull request as a detail lists it, with its saved review's
// summary when there is one.
func pullOf(ctx context.Context, clone TimelineClone, p snapshotPull) timelinePull {
	state := "closed"
	if p.state == "open" && !p.merged {
		state = "open"
	}
	pull := timelinePull{Number: p.number, Title: p.title, State: state, Draft: p.draft, Merged: p.merged, ReviewState: "none",
		Issues: []IssueLink{}, Decisions: []timelineDecision{}}
	if !p.createdAt.IsZero() {
		pull.OpenedAt = &p.createdAt
	}
	if p.merged && !p.mergedAt.IsZero() {
		pull.MergedAt = &p.mergedAt
	}
	if clone != nil {
		summary, review := clone.Review(ctx, p.number, p.head)
		pull.ReviewState = cmp.Or(review, "none")
		if summary != "" {
			pull.Summary = &summary
		}
	}
	return pull
}

// pullSummaries gives the pull requests without a saved review's summary
// their generated one.
func (t *Timeline) pullSummaries(ctx context.Context, repository string, pulls []timelinePull) error {
	var numbers []int
	for _, p := range pulls {
		if p.Summary == nil {
			numbers = append(numbers, p.Number)
		}
	}
	if len(numbers) == 0 {
		return nil
	}
	generated, err := t.Store.pullSummaries(ctx, repository, numbers)
	if err != nil {
		return err
	}
	for i := range pulls {
		if g, ok := generated[pulls[i].Number]; ok && pulls[i].Summary == nil && g.Summary != "" {
			text := g.Summary
			pulls[i].Summary = &text
		}
	}
	return nil
}

// pullIssues gives the pull requests their stored Linear issues, and says
// all of them, each once: those a pull request is for (named in its branch
// or title) first, then those only mentioned, each in the order the pull
// requests name them.
func (t *Timeline) pullIssues(ctx context.Context, repository string, pulls []timelinePull) ([]IssueLink, error) {
	numbers := make([]int, len(pulls))
	for i, p := range pulls {
		numbers[i] = p.Number
	}
	stored, err := t.Store.pullIssues(ctx, repository, numbers)
	if err != nil {
		return nil, err
	}
	all := []IssueLink{}
	for i := range pulls {
		for _, l := range stored[pulls[i].Number] {
			pulls[i].Issues = append(pulls[i].Issues, l)
			// By key: two pull requests' copies of one issue can differ in
			// title when read at different times. One named by any of them
			// is named.
			if at := slices.IndexFunc(all, func(seen IssueLink) bool { return seen.Key == l.Key }); at >= 0 {
				all[at].Named = all[at].Named || l.Named
			} else {
				all = append(all, l)
			}
		}
	}
	// The issues its pull requests are for first, then those they only
	// mention.
	slices.SortStableFunc(all, func(a, b IssueLink) int {
		switch {
		case a.Named && !b.Named:
			return -1
		case b.Named && !a.Named:
			return 1
		}
		return 0
	})
	return all, nil
}

type timelineFile struct {
	Path          string `json:"path"`
	Kind          string `json:"kind"`
	DecisionCount int    `json:"decision_count"`
}

// files are the paths the repositories' current decisions cite that start
// with prefix, and their folders (ending in "/") that do, with how many
// decisions cite each or anything under it, a decision counted once: most
// first, folders before files, then by path; at most limit.
func (t *Timeline) files(ctx context.Context, repositories []string, prefix string, limit int) ([]timelineFile, error) {
	out := []timelineFile{}
	if len(repositories) == 0 {
		return out, nil
	}
	cited, err := t.Store.citedFiles(ctx, repositories, prefix)
	if err != nil {
		return nil, err
	}
	type entry struct{ path, kind string }
	decisions := map[entry]map[string]bool{}
	add := func(e entry, decision string) {
		if !strings.HasPrefix(e.path, prefix) {
			return
		}
		if decisions[e] == nil {
			decisions[e] = map[string]bool{}
		}
		decisions[e][decision] = true
	}
	for _, f := range cited {
		add(entry{f[1], "file"}, f[0])
		parts := strings.Split(f[1], "/")
		for depth := 1; depth < len(parts); depth++ {
			add(entry{strings.Join(parts[:depth], "/") + "/", "folder"}, f[0])
		}
	}
	for e, ids := range decisions {
		out = append(out, timelineFile{Path: e.path, Kind: e.kind, DecisionCount: len(ids)})
	}
	slices.SortFunc(out, func(a, b timelineFile) int {
		return cmp.Or(cmp.Compare(b.DecisionCount, a.DecisionCount), cmp.Compare(b.Kind, a.Kind), cmp.Compare(a.Path, b.Path))
	})
	return out[:min(len(out), limit)], nil
}

// citedFiles are the (decision, path) pairs of the repositories' current
// decisions citing paths that start with prefix.
func (s *Store) citedFiles(ctx context.Context, repositories []string, prefix string) ([][2]string, error) {
	return collect(func(rows *sql.Rows) ([2]string, error) {
		var f [2]string
		return f, rows.Scan(&f[0], &f[1])
	})(s.db.QueryContext(ctx, `SELECT f.decision_id, f.path FROM decision_file f JOIN decision d ON d.decision_id=f.decision_id
JOIN capture_session cs ON cs.agent=d.agent AND cs.session_id=d.session_id
WHERE d.obsolete_at IS NULL AND cs.repository `+inList(len(repositories))+` AND f.path LIKE ? ESCAPE '\'`,
		append(anyOf(repositories), likeEscape(prefix)+"%")...))
}

// inList is "IN (?,?…)" for n values.
func inList(n int) string { return "IN (?" + strings.Repeat(",?", n-1) + ")" }

func anyOf[T any](values []T) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// decisions is a page of the repositories' sessions' current decisions,
// newest first, with the coverage of their sessions.
func (t *Timeline) decisions(ctx context.Context, repositories []string, q url.Values, page listPage) (map[string]any, error) {
	list := []timelineDecision{}
	coverage := timelineCoverage{SkippedByReason: map[string]int{}}
	answer := map[string]any{"decisions": list, "next_cursor": nil, "order": "newest", "coverage": coverage, "features_enabled": true}
	if len(repositories) == 0 {
		return answer, nil
	}
	get := func(name string) string { return strings.TrimSpace(q.Get(name)) }
	where := []string{"d.obsolete_at IS NULL", "cs.repository " + inList(len(repositories))}
	args := anyOf(repositories)
	if match := matchQuery(get("q")); match != "" {
		where = append(where, "d.rowid IN (SELECT rowid FROM decision_search WHERE decision_search MATCH ?)")
		args = append(args, match)
	}
	self := t.reader().self(ctx)
	// Every captured session is this machine's user's: their decisions are
	// all of them, anyone else's none.
	if person := get("person"); person != "" && !self.is(person) {
		where = append(where, "0")
	}
	if file := strings.TrimSuffix(get("file"), "/"); file != "" {
		where = append(where, `EXISTS (SELECT 1 FROM decision_file f WHERE f.decision_id=d.decision_id AND (f.path=? OR f.path LIKE ? ESCAPE '\'))`)
		args = append(args, file, likeEscape(file)+"/%")
	}
	for _, column := range []string{"who", "category"} {
		if values := multi(q, column); len(values) > 0 {
			where = append(where, "d."+column+" "+inList(len(values)))
			args = append(args, anyOf(values)...)
		}
	}
	if superseded := get("superseded"); superseded != "1" && superseded != "true" {
		where = append(where, "d.superseded=0")
	}
	keys, err := t.keyDecisions(ctx, repositories)
	if err != nil {
		return nil, err
	}
	switch get("importance") {
	case "", "all":
	case "key":
		ids, _ := json.Marshal(slices.Collect(maps.Keys(keys)))
		where, args = append(where, "d.decision_id IN (SELECT value FROM json_each(?))"), append(args, string(ids))
	default:
		return nil, errTimelineQuery
	}
	from, to, err := timeBounds(q)
	if err != nil {
		return nil, err
	}
	if from != nil {
		where, args = append(where, "d.decided_at >= ?"), append(args, from.UnixMilli())
	}
	if to != nil {
		where, args = append(where, "d.decided_at < ?"), append(args, to.UnixMilli())
	}
	if page.after != nil {
		where = append(where, "(d.decided_at < ? OR (d.decided_at = ? AND d.decision_id > ?))")
		args = append(args, page.after.at.UnixMilli(), page.after.at.UnixMilli(), page.after.id)
	}
	type row struct {
		agent, session, id, repository string
		decision                       timelineDecision
		decided                        int64
	}
	rows, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		err := rows.Scan(&r.id, &r.agent, &r.session, &r.repository, &r.decision.Turn, &r.decided, &r.decision.Who, &r.decision.Category,
			&r.decision.Summary, &r.decision.Superseded, &r.decision.FileCount)
		return r, err
	})(t.Store.db.QueryContext(ctx, `SELECT d.decision_id, d.agent, d.session_id, cs.repository, d.first_turn, d.decided_at, d.who, d.category,
d.summary, d.superseded, (SELECT count(*) FROM decision_file f WHERE f.decision_id=d.decision_id)
FROM decision d JOIN capture_session cs ON cs.agent=d.agent AND cs.session_id=d.session_id
WHERE `+strings.Join(where, " AND ")+` ORDER BY d.decided_at DESC, d.decision_id LIMIT ?`,
		append(args, page.limit+1)...))
	if err != nil {
		return nil, err
	}
	for _, r := range rows[:min(len(rows), page.limit)] {
		d := r.decision
		d.Repository, d.ID, d.SessionID, d.Vendor = repositoryRef(r.repository), r.id, sessionID(r.agent, r.session), harness(r.agent)
		d.DecidedAt, d.Person, d.Key = time.UnixMilli(r.decided), self, keys[r.id]
		list = append(list, d)
	}
	if len(rows) > page.limit {
		last := list[len(list)-1]
		answer["next_cursor"] = cursorOf(last.DecidedAt, last.ID)
	}
	if coverage, err = t.coverage(ctx, repositories); err != nil {
		return nil, err
	}
	answer["decisions"], answer["coverage"] = list, coverage
	return answer, nil
}

// likeEscape escapes s for LIKE … ESCAPE '\', so it matches only itself.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

type timelineCoverage struct {
	Extracted       int            `json:"extracted"`
	Pending         int            `json:"pending"`
	Skipped         int            `json:"skipped"`
	SkippedByReason map[string]int `json:"skipped_by_reason"`
}

// coverage counts the repositories' sessions by capture outcome; pending
// are those being read now.
func (t *Timeline) coverage(ctx context.Context, repositories []string) (timelineCoverage, error) {
	c := timelineCoverage{SkippedByReason: map[string]int{}}
	type count struct {
		coverage, reason string
		n                int
	}
	counts, err := collect(func(rows *sql.Rows) (count, error) {
		var c count
		return c, rows.Scan(&c.coverage, &c.reason, &c.n)
	})(t.Store.db.QueryContext(ctx, `SELECT coverage, skip_reason, count(*) FROM capture_session WHERE repository `+inList(len(repositories))+
		` GROUP BY 1, 2`, anyOf(repositories)...))
	if err != nil {
		return c, err
	}
	for _, each := range counts {
		switch each.coverage {
		case CoverageExtracted:
			c.Extracted += each.n
		case CoverageSkipped:
			c.Skipped += each.n
			c.SkippedByReason[cmp.Or(each.reason, "unknown")] += each.n
		}
	}
	err = t.Store.db.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT DISTINCT agent, session_id FROM capture_attempt
WHERE repository `+inList(len(repositories))+` AND state=? AND stage=?)`, append(anyOf(repositories), AttemptPending, StageCapture)...).Scan(&c.Pending)
	return c, err
}

// decision is a decision's detail: its session's current decisions, or for
// a decision a later capture replaced (obsolete), the decisions replaced
// with it, marked `replaced`; the prompts they cite; and the pull requests
// its session's commits are in.
func (t *Timeline) decision(ctx context.Context, id string) (any, error) {
	db := t.Store.db
	var key SessionKey
	var repository, branch, path string
	var obsolete sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT d.agent, d.session_id, d.obsolete_at, cs.repository, cs.branch, cs.transcript_path FROM decision d
JOIN capture_session cs ON cs.agent=d.agent AND cs.session_id=d.session_id WHERE d.decision_id=?`, id).
		Scan(&key.Agent, &key.ID, &obsolete, &repository, &branch, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errTimelineNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := t.allowed(ctx, repository); err != nil {
		if errors.Is(err, errTimelineRepository) {
			return nil, errTimelineNotFound
		}
		return nil, err
	}
	var at *int64
	if obsolete.Valid {
		at = &obsolete.Int64
	}
	stored, err := t.Store.decisionsOf(ctx, []SessionKey{key}, at)
	if err != nil {
		return nil, err
	}
	current := stored[key]
	type detailDecision struct {
		ID                  string    `json:"id"`
		Turn                int       `json:"turn"`
		Turns               []int     `json:"turns"`
		DecidedAt           time.Time `json:"decided_at"`
		Who                 string    `json:"who"`
		Category            string    `json:"category"`
		Summary             string    `json:"summary"`
		RejectedAlternative *string   `json:"rejected_alternative"`
		Superseded          bool      `json:"superseded"`
		Files               []string  `json:"files"`
		Key                 bool      `json:"key"`
		Rationale           *string   `json:"rationale"`
	}
	keys, err := t.keyDecisions(ctx, []string{repository})
	if err != nil {
		return nil, err
	}
	list := make([]detailDecision, 0, len(current))
	var cited []int
	for _, d := range current {
		cited = append(cited, d.Turns...)
		row := summaryRow(d, "", nil)
		each := detailDecision{ID: d.ID, Turn: row.Turn, Turns: d.Turns, DecidedAt: d.DecidedAt, Who: row.Who, Category: row.Category,
			Summary: d.Summary, Superseded: d.Superseded, Files: d.Files, Key: keys[d.ID]}
		if d.RejectedAlternative != "" {
			each.RejectedAlternative = &d.RejectedAlternative
		}
		if d.Rationale != "" {
			each.Rationale = &d.Rationale
		}
		list = append(list, each)
	}
	pulls, err := collect(func(rows *sql.Rows) (snapshotPull, error) {
		var p snapshotPull
		return p, rows.Scan(&p.number, &p.title, &p.state, &p.head, &p.draft, &p.merged)
	})(db.QueryContext(ctx, `SELECT DISTINCT p.number, p.title, p.state, p.head_sha, p.draft, p.merged_at IS NOT NULL FROM session_commit sc
JOIN pull_commit pc ON pc.repository=sc.repository AND pc.sha=sc.sha
JOIN pull_request p ON p.repository=pc.repository AND p.number=pc.number
WHERE sc.agent=? AND sc.session_id=? AND sc.repository=? ORDER BY p.number DESC`, key.Agent, key.ID, repository))
	if err != nil {
		return nil, err
	}
	reader := t.reader()
	clone := reader.clone(ctx, repository)
	listed := make([]timelinePull, len(pulls))
	for i, p := range pulls {
		listed[i] = pullOf(ctx, clone, p)
		listed[i].Summary = nil
	}
	if _, err := t.pullIssues(ctx, repository, listed); err != nil {
		return nil, err
	}
	// The cited prompts, read from the session's transcript while it is on
	// this computer; withheld once it is not.
	turns := []timelineTurn{}
	prompts, readable := t.prompts.read(ctx, t.home(), t.cursorStore(), key, path)
	slices.Sort(cited)
	for _, ordinal := range slices.Compact(cited) {
		if turn, ok := prompts[ordinal]; ok {
			turns = append(turns, turn)
		}
	}
	return map[string]any{
		"repository":       repositoryRef(repository),
		"session":          sessionOf(key, branch, reader.self(ctx)),
		"decisions":        list,
		"replaced":         obsolete.Valid,
		"turns":            turns,
		"prompts_withheld": !readable,
		"pull_requests":    listed,
	}, nil
}

// sessionTranscript serves the transcript of a captured session of a served
// repository, named as the Timeline names it (<agent>:<id>), as the live
// sessions' route answers it, whether the tracker still lists it or not:
// from the path capture found it at.
func (t *Timeline) sessionTranscript(w http.ResponseWriter, r *http.Request) {
	agent, id, ok := strings.Cut(r.PathValue("session"), ":")
	if !ok || t.Transcripts == nil {
		http.NotFound(w, r)
		return
	}
	var repository, branch, path string
	err := t.Store.db.QueryRowContext(r.Context(), `SELECT repository, branch, transcript_path FROM capture_session WHERE agent=? AND session_id=?`,
		agent, id).Scan(&repository, &branch, &path)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		timelineError(w, err)
		return
	}
	if _, err := t.allowed(r.Context(), repository); err != nil {
		if errors.Is(err, errTimelineRepository) {
			err = errTimelineNotFound
		}
		timelineError(w, err)
		return
	}
	answer, err := t.Transcripts.Read(r.Context(), agent, id, path, branch)
	t.Transcripts.WriteAnswer(w, r, answer, err)
}

// LocalClones is a Timeline's Clone: the first available clone of the
// picked repository, whose git user.email names this machine's sessions
// and whose review store holds its saved reviews.
func LocalClones(registry TimelineRegistry) func(context.Context, string) TimelineClone {
	return func(ctx context.Context, repository string) TimelineClone {
		list, err := registry.Repositories(ctx)
		if err != nil {
			return nil
		}
		for _, r := range list {
			if !strings.EqualFold(r.Repository, repository) {
				continue
			}
			for _, c := range r.Clones {
				if c.Available {
					return &localClone{clone: c}
				}
			}
		}
		return nil
	}
}

// localClone reads its clone's email and review store at most once.
type localClone struct {
	clone        repos.Clone
	personOnce   sync.Once
	person       *Person
	versionsOnce sync.Once
	versions     *store.Store
}

func (c *localClone) Person(ctx context.Context) *Person {
	c.personOnce.Do(func() {
		repo, err := gitlocal.Open(ctx, c.clone.Path, gitlocal.Options{})
		if err != nil {
			return
		}
		defer func() { _ = repo.Close() }()
		if email, err := repo.UserEmail(ctx); err == nil && email != "" {
			c.person = &Person{Email: email}
			if name, err := repo.UserName(ctx); err == nil && name != "" {
				c.person.Name = &name
			}
		}
	})
	return c.person
}

func (c *localClone) Review(ctx context.Context, number int, head string) (string, string) {
	c.versionsOnce.Do(func() {
		if versions, err := store.Open(c.clone.CommonDir, "", false); err == nil {
			c.versions = versions
		}
	})
	if c.versions == nil {
		return "", "none"
	}
	latest, err := c.versions.Latest(ctx, store.Key{Repository: c.clone.Repository, Number: number})
	if err != nil {
		return "", "none"
	}
	var doc struct {
		Summary struct {
			Text string `json:"text"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(latest.Document, &doc)
	state := "outdated"
	if latest.Metadata.Head == head {
		state = "current"
	}
	return strings.TrimSpace(doc.Summary.Text), state
}

// timelineBuild is a first build's version in progress: its pull requests
// placed of the total, why it stopped ("" while it may go on) and what it
// spent over all its runs.
type timelineBuild struct {
	Workflow string `json:"workflow"`

	Coverage *BuildCoverage `json:"coverage,omitempty"`

	Placed   int     `json:"placed"`
	Total    int     `json:"total"`
	Stopped  string  `json:"stopped"`
	SpentUSD float64 `json:"spent_usd"`
}

// build is the repository's building version, nil without one.
func (t *Timeline) build(ctx context.Context, repository string) (*timelineBuild, error) {
	var b timelineBuild
	err := t.Store.db.QueryRowContext(ctx, `SELECT placed, total, stopped, spent_usd FROM feature_version WHERE repository=? AND state IN (?,?)`,
		repository, VersionBuilding, VersionAdaptiveBuilding).Scan(&b.Placed, &b.Total, &b.Stopped, &b.SpentUSD)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		b.Coverage, err = t.Store.FeatureCoverage(ctx, repository, VersionBuilding)
		if err == nil {
			b.Workflow, err = t.Store.FeatureBuildWorkflow(ctx, repository)
		}
	}
	return &b, err
}

// current reports whether the repository's current version has a feature
// not merged into another, whatever a list's filters, and when it became
// current (nil without one).
func (t *Timeline) current(ctx context.Context, repository string) (bool, *time.Time, error) {
	var found bool
	var switched sql.NullInt64
	err := t.Store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM feature f WHERE f.version_id=v.id AND f.merged_into IS NULL),
COALESCE(v.switched_at, v.created_at) FROM feature_version v WHERE v.repository=? AND v.state=?`, repository, VersionCurrent).Scan(&found, &switched)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil || !switched.Valid {
		return found, nil, err
	}
	since := time.UnixMilli(switched.Int64)
	return found, &since, nil
}
