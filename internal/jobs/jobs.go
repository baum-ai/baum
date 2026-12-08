// Package jobs owns the persistent local generation queue. Only the authenticated
// UI instance opens it; model calls remain in process and inherit cancellation.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/features/adaptive"
	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/filelock"
	"github.com/baum-ai/baum/internal/fix"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/privatefs"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/tileview"
)

type Item struct {
	// FeatureBuildMode is "fresh" only for an explicitly requested replacement.
	// Empty preserves the existing candidate, including in old job journals.
	FeatureBuildMode string `json:"feature_build_mode,omitempty"`
	Clone            string `json:"clone"`
	PR               int    `json:"pr"`
	// Group names a review group instead of a pull request (PR is then 0):
	// the job generates the group's combined review. See
	// internal/reviewgroups.
	Group string `json:"group,omitempty"`
	// Kind is KindFix for a fix, KindChat for a question an earlier version
	// asked a review's agent, empty for a review.
	Kind string `json:"kind,omitempty"`
	// FixChat, on a fix, makes the conversation of a review's agent part of
	// what it fixes (see FixChatRef). It is `fix_chat`, not `chat`, because a
	// job's own `chat` is the turn a chat job answered.
	FixChat *FixChatRef `json:"fix_chat,omitempty"`
	// Only limits a fix to one of what it fixes: FixOnlyChecks fixes the
	// failing checks and leaves conflicts and review comments alone.
	Only string `json:"only,omitempty"`
	// Version, on a details job (KindDetails), is the saved version whose
	// failed sections it writes again.
	Version int `json:"version,omitempty"`
	// AwaitMembers, set by Generate on a group the person asked for, lets
	// preparation accept members without a saved review of their current
	// head: their reviews are queued with the group's (Prepared.Awaiting).
	AwaitMembers bool `json:"-"`
}

// KindDetails is the Item.Kind of a retry of a saved version's failed
// section details: only the details stage runs, for the sections of the
// latest version, Version, that were published without their details,
// against the same head and base, and the version is updated in place
// (store.Store.CompleteCurrent). The pull request's head having moved, or a
// newer version, makes it stand down: a new review supersedes it.
const KindDetails = "details"

// ErrSuperseded stands a details job down: the version it completes was
// refreshed again or replaced while it ran. It ends cancelled as superseded.
var ErrSuperseded = errors.New("the review changed while its details were written; nothing was saved")

// KindFix is the Item.Kind of a fix: an agent with write access to a
// temporary checkout of the pull request's branch resolves its merge
// conflicts, failing checks or unresolved review comments, and baum pushes
// the result and replies on the review threads it addressed (internal/fix). A
// fix is never automatic: it runs when a person starts it.
const KindFix = "fix"

// KindFeatureBuild is the Item.Kind of a repository's first feature build:
// its pull request history placed in features (decisionlog's Build). Clone
// names the repository's clone and PR is 0. It starts at once when a person
// asks for it, with no estimate and no spending cap; one interrupted or
// failed is resumed by starting it again.
const KindFeatureBuild = "feature_build"

// FeatureBuildPlan is the backend and model a feature build would call, or
// why it cannot run now.
type FeatureBuildPlan struct {
	Backend, Model string
	// Reason is why it cannot run now.
	Reason string
}

// ReasonUnpricedCalls is the cost reason of a feature build some of whose
// calls could not be priced: its recorded cost at API prices is a lower
// bound.
const ReasonUnpricedCalls = "unpriced_calls"

// FeatureBuilder plans and runs feature builds.
type FeatureBuilder interface {
	PlanFeatureBuild(ctx context.Context, repository, dir, mode string) (FeatureBuildPlan, error)
	// BuildFeatures runs a build and returns the run's spend; a build that
	// stops before its version is current returns a *StoppedError.
	BuildFeatures(ctx context.Context, repository, dir, mode string, progress func(Progress)) (float64, error)
}

// StoppedError is a feature build that stopped before it finished, for
// Reason (an unavailable backend, or "failed"); the job fails with that
// reason.
type StoppedError struct {
	Reason string
	// Err is the error that stopped it, if one did.
	Err error
}

func (e *StoppedError) Error() string {
	message := "the feature build stopped (" + e.Reason + ")"
	if e.Err != nil {
		message += ": " + e.Err.Error()
	}
	return message + "; start it again to resume"
}

func (e *StoppedError) Unwrap() error { return e.Err }

// FixOnlyChecks is the Item.Only of a fix of the failing checks alone.
const FixOnlyChecks = "checks"

// FixInputs are what a fix job was started for: what it fixes, the branch it
// pushes to and the base branch it merges.
type FixInputs struct {
	Conflicts bool `json:"conflicts,omitempty"`
	Checks    bool `json:"checks,omitempty"`
	// Threads, when the fix addresses review comments, identifies the
	// threads and their comments (fix.Digest): a reply or an edit on GitHub
	// after the fix was started stops it.
	Threads string `json:"threads,omitempty"`
	// Chat, ChatTurn and ChatDigest, when the fix makes the change a
	// conversation asks for, are the conversation, the last turn it uses
	// and the digest of those turns as the agent gets them
	// (fix.ChatDigest): the job keeps no text, and a changed conversation
	// stops the fix before the agent runs.
	Chat       string `json:"chat,omitempty"`
	ChatTurn   int    `json:"chat_turn,omitempty"`
	ChatDigest string `json:"chat_digest,omitempty"`
	HeadRef    string `json:"head_ref,omitempty"`
	BaseRef    string `json:"base_ref,omitempty"`
}

// FixThread is a review thread a fix addresses, as the job shows it. Author
// and Excerpt, the first line of the first comment, are the reviewer's.
type FixThread struct {
	Ref      string `json:"ref"`
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Outdated bool   `json:"outdated,omitempty"`
	Author   string `json:"author,omitempty"`
	Excerpt  string `json:"excerpt,omitempty"`
}

// BlockedError refuses a single item the daemon will not run, such as a fix
// of a fork or with nothing to fix: Reason is its BlockedReason, which the
// app shows in words.
type BlockedError struct{ Reason string }

func (e *BlockedError) Error() string { return "not started: " + e.Reason }

type Prepared struct {
	ConfigDigest string `json:"config_digest"`
	PriceVersion string `json:"price_version"`
	Item
	Repository string `json:"repository"`
	HeadSHA    string `json:"head_sha"`
	// BaseSHA is the base branch's commit when a single pull request was
	// prepared; a details job checks its version was written against it.
	BaseSHA   string `json:"base_sha,omitempty"`
	Backend   string `json:"backend"`
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	MaxCalls  int    `json:"max_calls,omitempty"`
	// RequiresIsolationConfirmation and BlockedReason say what holds the item
	// back. Nothing about its price does: there is no cost estimate, since
	// baum cannot price what a subscription bills, and an estimate_usd an
	// older baum journaled is ignored.
	RequiresIsolationConfirmation bool   `json:"requires_isolation_confirmation"`
	BlockedReason                 string `json:"blocked_reason,omitempty"`
	// Draft: GitHub reports the PR as a draft. Automatic jobs skip drafts;
	// a confirmed run does not.
	Draft bool `json:"draft,omitempty"`
	// Closed: GitHub reports the PR merged or closed. Automatic jobs skip
	// it; a person can still generate its review again (a forced
	// regeneration), from its head as it was merged or closed.
	Closed bool `json:"closed,omitempty"`
	// GroupName is a group job's group name when it was prepared, and
	// Members its members' numbers and heads ("7@<sha>,9@<sha>"), which a
	// confirmation covers like a pull request's head.
	GroupName string `json:"group_name,omitempty"`
	Members   string `json:"members,omitempty"`
	// Commits are a unit's commits without a pull request, by SHA,
	// comma-separated: one joining is a new job, as a member's head is.
	Commits string `json:"commits,omitempty"`
	// Unit: the group is a review unit, as the app names its job.
	Unit bool `json:"unit,omitempty"`
	// Done are a unit's members that are done work, read as context and not
	// reviewed again, each with why ("7:merged,9:approved"): merged, or
	// approved by the reader at the head prepared.
	Done string `json:"done,omitempty"`
	// Awaiting are the members a group job found without a saved review of
	// their current head (only with Item.AwaitMembers): their reviews were
	// queued with it.
	Awaiting []int `json:"awaiting,omitempty"`
	// RefuseDraft is set by the queue, never stored, on the inputs of an
	// automatic job it executes: the executor refuses the run with
	// NotAutomaticError{ReasonDraft} if GitHub now reports a draft, and
	// {ReasonClosed} if it reports the pull request merged or closed.
	RefuseDraft bool `json:"-"`
	// Triage is set by the queue, never stored, on the inputs of an
	// automatic review: with automatic reviews set to review
	// on change, the executor first asks whether the head would change the
	// saved review, and completes with UnchangedError when it would not.
	Triage bool `json:"-"`
	// Fix is what a fix job (KindFix) does.
	Fix FixInputs `json:"fix,omitzero"`
	// FixThreads are the review threads a fix addresses (Fix.Threads).
	// FixThreadsCapped says there were more than fix.MaxThreads, and
	// FixThreadsUntrusted counts the threads left out because an account
	// without push access to the repository, or an app, started them.
	FixThreads          []FixThread `json:"fix_threads,omitempty"`
	FixThreadsCapped    bool        `json:"fix_threads_capped,omitempty"`
	FixThreadsUntrusted int         `json:"fix_threads_untrusted,omitempty"`
	// Chat is what a chat job (KindChat) answered.
	Chat ChatInputs `json:"chat,omitzero"`
	// account identifies the GitHub credential partition the job was
	// prepared with, apart from the rest of ConfigDigest, so a changed agent,
	// model or limit does not stop a queued run but a changed account does.
	// It stays in memory: neither the journal nor the API carries it, and a
	// job read back from the journal compares ConfigDigest whole.
	account string
}

// sameConfirmedInputs reports whether two confirmations authorize the same
// run: clone, head, backend, model, budgets and caps, and isolation. Only
// then is a resubmission idempotent. The price list version is provenance and
// never decides whether a queued job is kept or replaced.
func (p Prepared) sameConfirmedInputs(o Prepared) bool {
	p.PriceVersion, o.PriceVersion = "", ""
	return reflect.DeepEqual(p, o)
}

// Estimate is items prepared together, held for a few minutes until they
// are queued. It carries no cost; the name is historical.
type Estimate struct {
	ID           string     `json:"id"`
	Items        []Prepared `json:"items"`
	PriceVersion string     `json:"price_version"`
	ExpiresAt    time.Time  `json:"expires_at"`
}
type Job struct {
	BuildCoverage *adaptive.Coverage `json:"build_coverage,omitempty"`
	BuildWorkflow string             `json:"build_workflow,omitempty"`
	Accounting    *agent.Accounting  `json:"accounting,omitempty"`
	CostReason    string             `json:"cost_reason,omitempty"`
	ID            string             `json:"id"`
	Prepared
	// Automatic marks a job the daemon's scheduler queued without a person
	// confirming it; Trigger says why (TriggerNewHead or
	// TriggerReviewRequested).
	Automatic     bool     `json:"automatic,omitempty"`
	Trigger       string   `json:"trigger,omitempty"`
	State         string   `json:"state"`
	Phase         string   `json:"phase"`
	Calls         int      `json:"calls"`
	Tokens        int      `json:"tokens"`
	Repairs       int      `json:"repairs"`
	ActualCostUSD *float64 `json:"actual_cost_usd"`
	Reason        string   `json:"reason,omitempty"`
	// Detail is the failure in words, from a generation error, whose text is
	// redacted before it is built, or from a fix; other errors leave it
	// empty.
	Detail string `json:"detail,omitempty"`
	// Commit is the commit a fix pushed, CommitURL where GitHub shows it, and
	// Summary the agent's account of the fix, with secrets masked.
	Commit    string `json:"commit,omitempty"`
	CommitURL string `json:"commit_url,omitempty"`
	Summary   string `json:"summary,omitempty"`
	// ThreadOutcomes is what became of each review thread a fix addressed
	// (FixThreads), once its push succeeded.
	ThreadOutcomes []fix.ThreadOutcome `json:"thread_outcomes,omitempty"`
	// HasTranscript says the job kept a transcript of its agent's run, which
	// GET /api/jobs/{id}/transcript serves.
	HasTranscript bool `json:"has_transcript,omitempty"`
	// Requeued counts the times a group job went back to waiting because a
	// member's head moved (maxGroupRequeues).
	Requeued int `json:"requeued,omitempty"`
	// Draft counts the drafts of a review written in stages while it runs:
	// GET /api/jobs/{id}/draft serves the latest, which lives in memory only
	// and is dropped, with this count, when the job ends. Zero has none.
	Draft int `json:"draft,omitempty"`
	// FailedSections are the sections a staged review published, or a
	// details job left, without their details, and ContextFailed says the
	// review was published without its codebase context.
	FailedSections []string  `json:"failed_sections,omitempty"`
	ContextFailed  bool      `json:"context_failed,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	// StartedAt is when the job first left the queue to run; a requeue keeps
	// it. Jobs saved before it was recorded, and those that never ran, have none.
	StartedAt *time.Time `json:"started_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
	// SeenAt is when the user first looked at this failed job from a client
	// that flags failures, such as the desktop tray (POST
	// /api/jobs/{id}/seen). A failed job never runs again, so once seen it is
	// never flagged again. Other states have none.
	SeenAt *time.Time `json:"seen_at,omitempty"`
}
type Progress struct {
	BuildCoverage *adaptive.Coverage
	BuildWorkflow string
	Accounting    *agent.Accounting
	// CostUSD is what the usage so far costs at API prices, nil while it is
	// unknown; CostReason qualifies it (see Job).
	CostUSD                *float64
	CostReason             string
	Phase                  string
	Calls, Tokens, Repairs int
	// Commit, CommitURL, Summary and Threads, when set, are a fix's (see
	// Job).
	Commit, CommitURL, Summary string
	Threads                    []fix.ThreadOutcome
	// HasTranscript is set once the job's transcript file exists.
	HasTranscript bool
	// Backend and Model, when Backend is set, are the agent the run selected
	// with the current settings, which replace the job's prepared ones.
	Backend, Model string
	// Draft, when set, is a staged review's latest draft (generate.Options.
	// OnDraft), which the queue holds in memory until the job ends, and
	// DraftComposition its layout (generate.Draft.Composition), nil for
	// none.
	Draft            []byte
	DraftComposition []byte
	// FailedSections and ContextFailed, once Gaps is set, are what the
	// published review lacks (see Job).
	Gaps           bool
	FailedSections []string
	ContextFailed  bool
}
type Executor interface {
	Prepare(context.Context, Item) (Prepared, string, error)
	Execute(context.Context, Prepared, func(Progress)) (*float64, error)
}
type Queue struct {
	mu   sync.Mutex
	path string
	// transcripts is where fix jobs keep their transcripts, beside path.
	transcripts string
	executor    Executor
	jobs        []Job
	estimates   map[string]Estimate
	// superseded marks the running details retries a review of a newer head
	// replaced: their cancellation ends them as superseded.
	superseded map[string]bool
	// drafts holds the latest draft of each running staged review, by job.
	drafts map[string]heldDraft
	// draftTiles keeps the encoded tile view of each draft in drafts; an
	// entry goes with its job's draft.
	draftTiles draftTiles
	cancels    map[string]context.CancelFunc
	wake       chan struct{}
	// chat lists the stored conversations; nil lists none.
	chat ChatService
	// added returns the tiles a person added to a pull request, which a
	// draft's view shows (SetAdded).
	added   func(repository string, number int) []tileview.AddedTile
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	changed func(Job)
	// usage, when set, takes the reports changed would get that change only
	// a job's usage; see SetUsageChanged.
	usage func(Usage)
	// clock, when set, stamps automatic jobs' CreatedAt; see SetClock.
	clock func() time.Time
	// lock keeps every other process from opening this journal.
	lock        *filelock.Lock
	releaseOnce sync.Once
	// released closes once the final journal write is done and lock is
	// released; set inside releaseOnce.
	released chan struct{}
	// draining refuses new jobs while the daemon restarts.
	draining bool
	// held starts no queued job while a restart waits for the running ones
	// (DrainRunning).
	held bool
	// grouping counts the group generations queuing their members' reviews
	// and then the group's job in separate steps; DrainRunning waits for
	// them, so none is cut in half.
	grouping int
	// gate, when set, answers whether an automatic job may run now (and
	// under which daily cap); see SetAutomaticGate.
	gate func(Job) Admission
	// limit is how many jobs run at once; see
	// SetConcurrency.
	limit int
	// log records jobs starting and ending; see SetLogger.
	log *slog.Logger
	// unsaved marks in-memory jobs the journal lacks after a failed write;
	// retrying marks the goroutine that rewrites them (see retrySave).
	unsaved, retrying bool
	// dirty names the jobs changed since the last successful write, which
	// the next save writes. A job no longer in jobs, a rolled-back
	// submission, has its row deleted instead.
	dirty map[string]bool
	// heads are the archived runs of each head (headKey), as job_heads
	// keeps them.
	heads map[string]headRuns
	// journalMu orders journal writes: a write takes it before it lets go of
	// mu, so writes commit in the order their rows were read (saveOutside).
	journalMu sync.Mutex
	// flushing is set while saveOutside writes without mu; flushed, made
	// on first use, is signalled with mu when it ends.
	flushing bool
	flushed  *sync.Cond
}

// mark records that the job with this id changed; mu is held.
func (q *Queue) mark(id string) { q.dirty[id] = true }

// ErrRestarting refuses a job while the daemon restarts as a newer version.
// Start it again in a moment: the new daemon takes the job.
var ErrRestarting = errors.New("the baum daemon is restarting as a newer version; start it again in a moment")

// lockWait is how long Open waits for a predecessor process to let go of the
// journal: one whose shutdown timed out exits right after.
const lockWait = 10 * time.Second

func id() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}

// Directory is the persistent application state directory:
// $XDG_STATE_HOME/baum, or ~/.local/state/baum.
func Directory() (string, error) {
	return appdb.Directory()
}

// DefaultPath is the shared application database holding the queue journal.
func DefaultPath() (string, error) {
	return appdb.Path()
}

func Open(path string, executor Executor, concurrency int, changed func(Job)) (*Queue, error) {
	return open(path, executor, concurrency, changed, false)
}

// OpenHeld is Open with the queue held: no journaled job starts until
// Resume, so the caller can first wire what the executor and the queue's
// settings need (a queued feature build needs the feature log, a chat job
// the chat service). Jobs are accepted meanwhile.
func OpenHeld(path string, executor Executor, concurrency int, changed func(Job)) (*Queue, error) {
	return open(path, executor, concurrency, changed, true)
}

func open(path string, executor Executor, concurrency int, changed func(Job), held bool) (*Queue, error) {
	if executor == nil || !validConcurrency(concurrency) {
		return nil, errors.New("invalid runner configuration")
	}
	if path == "" {
		var e error
		if path, e = DefaultPath(); e != nil {
			return nil, e
		}
	}
	// The lock file takes its permissions from the directory: on Windows only
	// a protected directory gives it the current-user DACL filelock requires.
	if err := privatefs.MkdirAll(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("job state directory: %w", err)
	}
	// One process owns a journal: two queues on one file would run confirmed
	// jobs twice and overwrite each other's records.
	lock, err := filelock.Wait(context.Background(), filepath.Clean(path)+".jobs.lock.sqlite", lockWait)
	if errors.Is(err, filelock.ErrLocked) {
		return nil, errors.New("another baum process is running this job queue")
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	q := &Queue{path: path, transcripts: filepath.Join(filepath.Dir(path), "transcripts"), executor: executor, estimates: map[string]Estimate{}, drafts: map[string]heldDraft{}, superseded: map[string]bool{}, cancels: map[string]context.CancelFunc{}, dirty: map[string]bool{}, wake: make(chan struct{}, 1), ctx: ctx, cancel: cancel, changed: changed, lock: lock, limit: concurrency, held: held}
	opened := false
	defer func() {
		if !opened {
			_ = lock.Release()
		}
	}()
	var e error
	if q.jobs, q.heads, e = loadJournal(path); e != nil {
		cancel()
		return nil, e
	}
	for i := range q.jobs {
		// A chat job still queued has nothing left to run it: it ends as
		// interrupted, as a running one does, so its turn reads that way.
		orphaned := q.jobs[i].State == "queued" && q.jobs[i].Kind == KindChat
		if q.jobs[i].State == "running" || orphaned || q.jobs[i].Draft != 0 {
			q.mark(q.jobs[i].ID)
		}
		if q.jobs[i].State == "running" || orphaned {
			// Its last estimate stays, as a lower bound: it left out
			// whatever the call in flight used after its last report.
			if q.jobs[i].Accounting != nil {
				q.jobs[i].Accounting.Usage.Unreported = true
				q.jobs[i].CostReason = "usage_incomplete"
			}
			q.jobs[i].State = "interrupted"
			q.jobs[i].Reason = "interrupted"
			q.jobs[i].Phase = "finished"
			q.jobs[i].UpdatedAt = time.Now().UTC()
		}
		// A draft lived in the memory of the process that ran the job.
		q.jobs[i].Draft = 0
	}
	if e = q.save(); e != nil {
		cancel()
		return nil, e
	}
	// A failed archive leaves the jobs in the history until the next pass.
	_ = q.archive()
	q.wg.Add(1)
	go q.archiveLoop()
	// Every worker a limit may need runs; limit decides how many take a job.
	for range repos.MaxJobConcurrency {
		q.wg.Add(1)
		go q.worker()
	}
	q.signal()
	opened = true
	return q, nil
}

// save writes the jobs marked changed (mark) in one transaction. A failed
// write keeps them marked, so the next save or retrySave writes them again.
// A job too large for the journal never fails the write: it is journaled
// reduced, or stays marked and unwritten, and the others are written. mu is
// held.
func (q *Queue) save() error {
	rows, gone := q.pending()
	if len(rows) > 0 || len(gone) > 0 {
		// Waits for a saveOutside write under way, which holds older rows.
		q.journalMu.Lock()
		e := writeJournal(q.path, rows, gone)
		q.journalMu.Unlock()
		if e != nil {
			return e
		}
	}
	for _, row := range rows {
		delete(q.dirty, row.job.ID)
	}
	for _, id := range gone {
		delete(q.dirty, id)
	}
	q.unsaved = false
	return nil
}

// saveOutside writes the jobs marked changed, as save does, but lets go of mu
// while it writes, so List and the other workers do not wait on the disk. mu
// is held on entry and released on return. It returns once every change made
// before the call is committed, by this write or another, or with the error
// of its own write, after which the changes it held are marked again.
//
// Writes stay in order: one saveOutside writes at a time, a save waits for it
// (journalMu), and its rows are read under mu, so nothing older commits after
// something newer. The marks of the rows it holds are cleared when they are
// read, and a change while it writes marks them again.
func (q *Queue) saveOutside() error {
	q.waitFlush()
	rows, gone := q.pending()
	if len(rows) == 0 && len(gone) == 0 {
		q.mu.Unlock()
		return nil
	}
	for _, row := range rows {
		delete(q.dirty, row.job.ID)
	}
	for _, id := range gone {
		delete(q.dirty, id)
	}
	q.flushing = true
	path := q.path
	q.journalMu.Lock()
	q.mu.Unlock()
	err := writeJournal(path, rows, gone)
	q.journalMu.Unlock()
	q.mu.Lock()
	q.flushing = false
	q.flushed.Broadcast()
	if err != nil {
		for _, row := range rows {
			q.mark(row.job.ID)
		}
		for _, id := range gone {
			q.mark(id)
		}
	}
	q.mu.Unlock()
	return err
}

// waitFlush waits until no saveOutside is writing. mu is held, and let go of
// while waiting.
func (q *Queue) waitFlush() {
	if q.flushed == nil {
		q.flushed = sync.NewCond(&q.mu)
	}
	for q.flushing {
		q.flushed.Wait()
	}
}

// pending returns the rows of the jobs marked changed and the ids of those no
// longer in the history. A job too large for the journal is logged and left
// out, still marked. mu is held.
func (q *Queue) pending() (rows []journalRow, gone []string) {
	present := map[string]bool{}
	for _, j := range q.jobs {
		if !q.dirty[j.ID] {
			continue
		}
		present[j.ID] = true
		raw, reduced, err := encodeJob(j)
		if err != nil {
			if q.log != nil {
				q.log.Error("job not journaled", "job", j.ID, "error", err)
			}
			continue
		}
		if reduced && q.log != nil {
			q.log.Error("job journaled without its text and lists", "job", j.ID, "error", "record over the journal's limit")
		}
		rows = append(rows, journalRow{j, raw})
	}
	for id := range q.dirty {
		if !present[id] {
			gone = append(gone, id)
		}
	}
	return rows, gone
}

// Delays between retries of a failed journal write; variables for tests.
var saveRetryBase, saveRetryMax = time.Second, 30 * time.Second

// saveFailed records a failed journal write and makes sure it is retried.
// mu is held.
func (q *Queue) saveFailed(err error) {
	if q.log != nil {
		q.log.Error("job journal write failed", "error", err)
	}
	q.unsaved = true
	if q.retrying || q.ctx.Err() != nil {
		return
	}
	q.retrying = true
	q.wg.Add(1)
	go q.retrySave()
}

// retrySave rewrites the journal with backoff until a write succeeds, then
// wakes the workers a failed write held back. It stops when the queue does.
func (q *Queue) retrySave() {
	defer q.wg.Done()
	delay := saveRetryBase
	for {
		timer := time.NewTimer(delay)
		select {
		case <-q.ctx.Done():
			timer.Stop()
			q.mu.Lock()
			q.retrying = false
			q.mu.Unlock()
			return
		case <-timer.C:
		}
		q.mu.Lock()
		if q.unsaved {
			if err := q.save(); err != nil {
				if q.log != nil {
					q.log.Error("job journal write failed", "error", err)
				}
				q.mu.Unlock()
				delay = min(2*delay, saveRetryMax)
				continue
			}
		}
		q.retrying = false
		q.mu.Unlock()
		q.signal()
		return
	}
}
func (q *Queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}
func (q *Queue) Close() { _ = q.Shutdown(context.Background()) }

// SetConcurrency changes how many jobs run at once.
// Lowering it stops none: running jobs finish, and no new one starts until
// fewer than n run.
func (q *Queue) SetConcurrency(n int) error {
	if !validConcurrency(n) {
		return fmt.Errorf("concurrency must be between 1 and %d", repos.MaxJobConcurrency)
	}
	q.mu.Lock()
	q.limit = n
	q.mu.Unlock()
	q.signal()
	return nil
}

// Shutdown cancels running jobs, which are recorded as interrupted, and waits
// for the workers until ctx ends. A job whose backend has not returned by then
// stays running in the journal, and the next Open records it as interrupted.
func (q *Queue) Shutdown(ctx context.Context) error {
	q.cancel()
	done := make(chan struct{})
	go func() { q.wg.Wait(); close(done) }()
	select {
	case <-done:
		// Workers have saved their last records; another process may open
		// the journal now. A worker still running at the deadline keeps the
		// lock until this process exits.
		// A write that failed and was not retried yet gets one last try,
		// while the lock is still held. The write runs on its own so it
		// cannot hold Shutdown past ctx; the lock is released only after it
		// finishes.
		q.releaseOnce.Do(func() {
			q.released = make(chan struct{})
			go func() {
				defer close(q.released)
				q.mu.Lock()
				if q.unsaved {
					if err := q.save(); err != nil && q.log != nil {
						q.log.Error("job journal write failed at shutdown", "error", err)
					}
				}
				q.mu.Unlock()
				_ = q.lock.Release()
			}()
		})
		select {
		case <-q.released:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Idle reports whether no job is queued or running.
func (q *Queue) Idle() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.idle()
}

func (q *Queue) idle() bool {
	for _, j := range q.jobs {
		if j.State == "queued" || j.State == "running" {
			return false
		}
	}
	return true
}

// Drain refuses new jobs with ErrRestarting and reports true, if no job is
// queued or running; otherwise it changes nothing and reports false. Submit
// checks under the same mutex, so no job is accepted after a true answer.
func (q *Queue) Drain() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.idle() {
		return false
	}
	q.draining = true
	return true
}

// DrainRunning prepares a restart without waiting for the queued jobs: it
// holds the queue, so no queued job starts in either lane, and reports true
// once none is running, refusing new jobs with ErrRestarting in the same step
// (as Drain does). Queued jobs stay journaled, and the next Open runs them.
// While it reports false the queue stays held and still accepts jobs, which
// queue behind the hold; Resume releases it.
func (q *Queue) DrainRunning() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.held = true
	if q.grouping > 0 {
		return false
	}
	for _, j := range q.jobs {
		if j.State == "running" {
			return false
		}
	}
	q.draining = true
	return true
}

// Resume accepts jobs again after Drain, and starts queued jobs again after
// DrainRunning.
func (q *Queue) Resume() {
	q.mu.Lock()
	q.draining, q.held = false, false
	q.mu.Unlock()
	q.signal()
}
func (q *Queue) List() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, len(q.jobs))
	copy(out, q.jobs)
	for i := range out {
		out[i].Accounting = out[i].Accounting.Clone()
		out[i].BuildCoverage = out[i].BuildCoverage.Clone()
	}
	return out
}

// ActiveFixes is the queued or running fix jobs, as List shows them, without
// copying the history of the others: what a view that asks only whether a
// pull request is being fixed needs.
func (q *Queue) ActiveFixes() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []Job
	for _, job := range q.jobs {
		if job.Kind == KindFix && (job.State == "queued" || job.State == "running") {
			job.Accounting = job.Accounting.Clone()
			job.BuildCoverage = job.BuildCoverage.Clone()
			out = append(out, job)
		}
	}
	return out
}

// heldDraft is a running staged review's latest draft and its layout.
type heldDraft struct {
	document, composition []byte
}

// Draft is the latest draft of a running staged review and the count it is
// (Job.Draft), or false when the job has none now.
func (q *Queue) Draft(jobID string) ([]byte, int, bool) {
	draft, _, revision, ok := q.DraftLayout(jobID)
	return draft, revision, ok
}

// DraftLayout is Draft with the draft's layout (Progress.DraftComposition),
// nil for none.
func (q *Queue) DraftLayout(jobID string) (draft, composition []byte, revision int, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	held, ok := q.drafts[jobID]
	if !ok {
		return nil, nil, 0, false
	}
	for _, j := range q.jobs {
		if j.ID == jobID {
			return held.document, held.composition, j.Draft, true
		}
	}
	return nil, nil, 0, false
}
func (q *Queue) Estimate(ctx context.Context, items []Item, mode string) (Estimate, error) {
	return q.estimate(ctx, items, mode, false)
}

// estimate prepares items. In a batch, a fork or an author without known
// write access is left out unless isolation was already confirmed for it.
func (q *Queue) estimate(ctx context.Context, items []Item, mode string, isolation bool) (Estimate, error) {
	if len(items) < 1 || len(items) > 50 || (mode != "single" && mode != "batch") || (mode == "single" && len(items) != 1) {
		return Estimate{}, errors.New("invalid generation selection")
	}
	// A fix, a feature build or a retry of a version's details starts on its
	// own.
	if items[0].Kind != "" && (mode != "single" || (items[0].Kind != KindFix && items[0].Kind != KindFeatureBuild && items[0].Kind != KindDetails)) {
		return Estimate{}, errors.New("invalid generation selection")
	}
	if items[0].Only != "" && (items[0].Kind != KindFix || items[0].Only != FixOnlyChecks) {
		return Estimate{}, errors.New("invalid generation selection")
	}
	if (items[0].Kind == KindDetails) != (items[0].Version > 0) {
		return Estimate{}, errors.New("invalid generation selection")
	}
	for _, item := range items[1:] {
		if item.Kind != "" || item.Only != "" || item.Version != 0 {
			return Estimate{}, errors.New("invalid generation selection")
		}
	}
	for _, item := range items {
		if item.FeatureBuildMode != "" && (item.Kind != KindFeatureBuild || item.FeatureBuildMode != "fresh") {
			return Estimate{}, errors.New("invalid feature build mode")
		}
	}
	estimate := Estimate{ID: id(), Items: []Prepared{}, ExpiresAt: time.Now().Add(5 * time.Minute).UTC()}
	seen := map[string]bool{}
	for _, item := range items {
		p, version, e := q.executor.Prepare(ctx, item)
		if e != nil {
			return Estimate{}, e
		}
		key := fmt.Sprintf("%s#%d", p.Repository, p.PR)
		if p.Group != "" {
			key = "group:" + p.Group
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if mode == "batch" && p.RequiresIsolationConfirmation && !isolation {
			p.BlockedReason = "isolation_confirmation_required"
		}
		estimate.Items = append(estimate.Items, p)
		// The list active when the items were prepared, kept as provenance;
		// a newer list installed meanwhile changes no item's eligibility.
		if estimate.PriceVersion == "" {
			estimate.PriceVersion = version
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for k, v := range q.estimates {
		if time.Now().After(v.ExpiresAt) {
			delete(q.estimates, k)
		}
	}
	if len(q.estimates) >= 128 {
		return Estimate{}, errors.New("too many pending estimates")
	}
	q.estimates[estimate.ID] = estimate
	return estimate, nil
}

// Confirmation is what a person confirmed for an estimate: the estimate
// itself, and running an agent on a fork or an author without known write
// access.
type Confirmation struct {
	Estimate, Isolation bool
}

// Submit is SubmitConfirmed with its two confirmations.
func (q *Queue) Submit(ctx context.Context, estimateID string, confirmed, isolation bool) ([]Job, error) {
	return q.SubmitConfirmed(ctx, estimateID, Confirmation{Estimate: confirmed, Isolation: isolation})
}

// ErrNeedsClone: the item names a clone that is not registered or not
// available. A picked repository without a clone is discovered but never
// generated; its reviews wait for a clone. Over HTTP it is the code
// ReasonNeedsClone; a queued job it stops fails with that reason.
var ErrNeedsClone = errors.New("a local clone of the repository is required")

// ReasonNeedsClone is the machine-readable code of ErrNeedsClone.
const ReasonNeedsClone = "needs_clone"

// ReasonSignedOut is a backend failure whose provider refused the agent's
// sign-in, which only signing in again in the agent fixes.
const ReasonSignedOut = "signed_out"

// ReasonPromptsChanged is a retry of a version's details that stood down
// because the review prompts changed since the version: only generating the
// review again uses them.
const ReasonPromptsChanged = "prompts_changed"

// ErrIsolationRequired is a direct generation that includes a fork or an
// author without known write access, which needs its own confirmation.
var ErrIsolationRequired = errors.New("isolation confirmation required")

// Generate prepares and queues items in one step: the user asked for the
// reviews or the fix, and only a fork or an author without known write access
// needs their confirmation (isolation) first. Nothing about the price stops a
// run. A single item the daemon will not run is a BlockedError with its
// reason.
//
// A group's review builds on each member's own: members without a saved
// review of their current head have theirs queued with the group's job,
// which waits for them (membersBusy), whatever the person does meanwhile.
func (q *Queue) Generate(ctx context.Context, items []Item, mode string, isolation bool) ([]Job, error) {
	if mode == "single" && len(items) == 1 && items[0].Group != "" && items[0].Kind == "" {
		items = []Item{items[0]}
		items[0].AwaitMembers = true
	}
	e, err := q.estimate(ctx, items, mode, isolation)
	if err != nil {
		return nil, err
	}
	for _, p := range e.Items {
		if p.RequiresIsolationConfirmation && !isolation {
			q.forget(e.ID)
			return nil, ErrIsolationRequired
		}
	}
	if mode == "single" && e.Items[0].BlockedReason != "" {
		q.forget(e.ID)
		return nil, &BlockedError{e.Items[0].BlockedReason}
	}
	if group := e.Items[0]; len(group.Awaiting) > 0 {
		// A restart that drains between the members' reviews and the
		// group's job would accept half of what the person asked for.
		q.mu.Lock()
		if q.draining {
			q.mu.Unlock()
			q.forget(e.ID)
			return nil, ErrRestarting
		}
		q.grouping++
		q.mu.Unlock()
		defer func() {
			q.mu.Lock()
			q.grouping--
			q.mu.Unlock()
		}()
		// The group's isolation covers its members: confirmed for it, it is
		// confirmed for their reviews.
		if err := q.reviewMembers(ctx, group, isolation); err != nil {
			q.forget(e.ID)
			return nil, err
		}
	}
	return q.SubmitConfirmed(ctx, e.ID, Confirmation{Estimate: true, Isolation: isolation})
}

// reviewMembers queues the reviews a person's group job awaits, except those
// of members already queued or running. A person's group does not wait
// behind queued automatic work: it makes the queued automatic review of a
// member's current head theirs (promote), and cancels one of another head as
// superseded, in the same write, before queuing its own review of that
// member. A running automatic review is not stopped; the group waits for it.
func (q *Queue) reviewMembers(ctx context.Context, group Prepared, isolation bool) error {
	members, _ := groupMembers(group.Members)
	q.mu.Lock()
	items := []Item{}
	var before, changed []Job
	for _, number := range group.Awaiting {
		if i, current := q.automaticReview(group.Clone, number, members); i >= 0 {
			if before == nil {
				before = append([]Job(nil), q.jobs...)
			}
			j := &q.jobs[i]
			if current {
				q.promote(j)
				changed = append(changed, *j)
				continue
			}
			j.State, j.Reason, j.Phase, j.UpdatedAt = "cancelled", "superseded", "finished", time.Now().UTC()
			q.mark(j.ID)
			changed = append(changed, *j)
		}
		if !q.reviewPending(group.Clone, number) {
			items = append(items, Item{Clone: group.Clone, PR: number})
		}
	}
	if len(changed) > 0 {
		if err := q.save(); err != nil {
			q.jobs = before
			q.mu.Unlock()
			return err
		}
		q.signal()
	}
	q.mu.Unlock()
	for _, j := range changed {
		q.notify(j)
	}
	if len(items) == 0 {
		return nil
	}
	e, err := q.estimate(ctx, items, "batch", isolation)
	if err != nil {
		return err
	}
	_, err = q.SubmitConfirmed(ctx, e.ID, Confirmation{Estimate: true, Isolation: isolation})
	return err
}

// membersBusy reports whether a group's review waits for one of its
// members: a review or a fix of it queued or running. A fix may push, and
// the group's review reads each member's review of its current head. mu is
// held.
func (q *Queue) membersBusy(j Job) bool {
	if j.Group == "" || j.Kind != "" {
		return false
	}
	members, _ := groupMembers(j.Members)
	for _, r := range q.jobs {
		if r.Group == "" && (r.State == "queued" || r.State == "running") && strings.EqualFold(r.Repository, j.Repository) && slices.ContainsFunc(members, func(m generate.GroupMember) bool { return m.Number == r.PR }) {
			return true
		}
	}
	return false
}

// maxGroupRequeues bounds how often a group job waits again for moved
// members before it fails like any changed input.
const maxGroupRequeues = 5

// requeueGroup puts a person's group job whose member heads moved back to
// waiting, at the new heads: the members without a review of their new head
// have one queued first. It reports whether it did; otherwise the job fails,
// with the returned error when there is one (a group removed meanwhile).
// GitHub can lag a push by seconds, so a view without the move is read
// again a few times. An automatic group job (a review unit's) is not
// requeued: it ends with ReasonMembersMoved, and the scheduler submits the
// new heads once their member reviews are done.
//
// Only the heads may differ: the same members, the same GitHub account and
// the same isolation confirmation, so the person's confirmation still covers
// the job.
func (q *Queue) requeueGroup(ctx context.Context, j Job) (bool, error) {
	if j.Automatic || j.Requeued >= maxGroupRequeues {
		return false, nil
	}
	item := j.Item
	item.AwaitMembers = true
	var p Prepared
	for attempt := 0; ; attempt++ {
		var err error
		if p, _, err = q.executor.Prepare(ctx, item); err != nil {
			return false, err
		}
		if p.Members != j.Members {
			break
		}
		if attempt == 3 {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, nil
		case <-time.After(groupRequeueWait):
		}
	}
	sameAccount := p.ConfigDigest == j.ConfigDigest || (j.account != "" && p.account == j.account)
	if !sameAccount || !sameMembers(p.Members, j.Members) {
		return false, nil
	}
	// The person's confirmation covered these pull requests.
	if p.RequiresIsolationConfirmation && !j.RequiresIsolationConfirmation {
		return false, nil
	}
	if q.reviewMembers(ctx, p, p.RequiresIsolationConfirmation) != nil {
		return false, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	// A person's cancel only cancels the run's context: it must stay final.
	if ctx.Err() != nil {
		return false, nil
	}
	for i := range q.jobs {
		if q.jobs[i].ID != j.ID || q.jobs[i].State != "running" {
			continue
		}
		old := q.jobs[i]
		current := &q.jobs[i]
		current.Prepared = p
		current.State, current.Phase = "queued", "queued"
		current.Requeued++
		current.UpdatedAt = time.Now().UTC()
		q.mark(current.ID)
		if q.save() != nil {
			q.jobs[i] = old
			return false, nil
		}
		return true, nil
	}
	return false, nil
}

// sameMembers reports whether two encodings of group member heads name the
// same pull requests, whatever their heads.
func sameMembers(a, b string) bool {
	numbers := func(encoded string) []int {
		members, _ := groupMembers(encoded)
		out := make([]int, len(members))
		for i, m := range members {
			out[i] = m.Number
		}
		return out
	}
	return slices.Equal(numbers(a), numbers(b))
}

// groupRequeueWait is how long requeueGroup waits for GitHub to show a move.
var groupRequeueWait = 10 * time.Second

// reviewPending reports whether a pull request's own review is queued or
// running in a clone. Only one in the group's clone counts: each clone has
// its own review store, which the group's review reads. mu is held.
func (q *Queue) reviewPending(clone string, number int) bool {
	for _, j := range q.jobs {
		if j.Kind == "" && j.Group == "" && j.PR == number && j.Clone == clone && (j.State == "queued" || j.State == "running") {
			return true
		}
	}
	return false
}

// promote makes a queued automatic job a person's: a person asked for this
// very run, so it waits no longer behind automatic work (next) and settles
// as a person's job does. The caller holds mu and saves.
func (q *Queue) promote(j *Job) {
	j.Automatic, j.Trigger = false, ""
	j.UpdatedAt = time.Now().UTC()
	q.mark(j.ID)
}

// automaticReview is the index of the queued automatic review of a group
// member in the group's clone, or -1, and whether it is of the member's
// head in members. mu is held.
func (q *Queue) automaticReview(clone string, number int, members []generate.GroupMember) (int, bool) {
	head := ""
	for _, m := range members {
		if m.Number == number {
			head = m.Head
		}
	}
	for i, j := range q.jobs {
		if j.Automatic && j.State == "queued" && j.Kind == "" && j.Group == "" && j.PR == number && j.Clone == clone {
			return i, head != "" && j.HeadSHA == head
		}
	}
	return -1, false
}

// forget drops an estimate nothing will submit.
func (q *Queue) forget(estimateID string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.estimates, estimateID)
}

// SubmitConfirmed queues the unblocked items of a current estimate. An item
// needing isolation confirmation needs Isolation.
func (q *Queue) SubmitConfirmed(ctx context.Context, estimateID string, c Confirmation) ([]Job, error) {
	confirmed, isolation := c.Estimate, c.Isolation
	q.mu.Lock()
	e, ok := q.estimates[estimateID]
	q.mu.Unlock()
	if !ok || time.Now().After(e.ExpiresAt) || !confirmed {
		return nil, errors.New("a current confirmed estimate is required")
	}
	prepared := []Prepared{}
	for _, p := range e.Items {
		if p.BlockedReason != "" {
			continue
		}
		if p.RequiresIsolationConfirmation && !isolation {
			return nil, errors.New("separate isolation confirmation is required")
		}
		current, _, err := q.executor.Prepare(ctx, p.Item)
		if err != nil {
			return nil, err
		}
		// A changed price list or estimate is not a changed input: nothing
		// about the price stops a run.
		if current.ConfigDigest != p.ConfigDigest || current.HeadSHA != p.HeadSHA || current.Members != p.Members || current.Backend != p.Backend || current.Model != p.Model || current.RequiresIsolationConfirmation != p.RequiresIsolationConfirmation || current.BlockedReason != "" || current.Fix != p.Fix {
			return nil, errors.New("generation inputs changed; start it again")
		}
		prepared = append(prepared, current)
	}
	if len(prepared) == 0 {
		return nil, errors.New("no eligible pull requests")
	}
	q.mu.Lock()
	var notifications []Job
	defer func() {
		q.mu.Unlock()
		for _, j := range notifications {
			q.notify(j)
		}
	}()
	if q.draining {
		return nil, ErrRestarting
	}
	if _, ok := q.estimates[estimateID]; !ok || time.Now().After(e.ExpiresAt) || q.ctx.Err() != nil {
		return nil, errors.New("estimate expired or already submitted")
	}
	before := append([]Job(nil), q.jobs...)
	out := []Job{}
	changes := []Job{}
	var stop []string
	for _, p := range prepared {
		existing := -1
		for i, j := range q.jobs {
			// A review and a fix of one pull request are separate jobs.
			if (j.Repository == p.Repository || (p.Kind == KindFeatureBuild && strings.EqualFold(j.Repository, p.Repository))) && j.PR == p.PR && j.Group == p.Group && j.Kind == p.Kind && (j.State == "queued" || j.State == "running") {
				existing = i
				break
			}
		}
		if existing >= 0 && p.Kind == KindFeatureBuild {
			if p.FeatureBuildMode == "fresh" || q.jobs[existing].State == "running" {
				q.jobs = before
				return nil, &BlockedError{Reason: "build_running"}
			}
			// A second clone/default request joins the admitted repository build;
			// it must not silently replace a queued fresh action with a resume.
			out = append(out, q.jobs[existing])
			continue
		}
		if existing >= 0 {
			j := &q.jobs[existing]
			if j.State == "running" {
				q.jobs = before
				return nil, errors.New("a job is already running for this pull request")
			}
			if j.sameConfirmedInputs(p) {
				if j.Automatic {
					q.promote(j)
					changes = append(changes, *j)
				}
				out = append(out, *j)
				continue
			}
			j.State = "cancelled"
			j.Reason = "superseded"
			j.Phase = "finished"
			j.UpdatedAt = time.Now().UTC()
			q.mark(j.ID)
			changes = append(changes, *j)
		}
		if p.Kind == "" {
			superseded, running := q.supersedeDetails(p)
			changes, stop = append(changes, superseded...), append(stop, running...)
		}
		now := time.Now().UTC()
		j := Job{ID: id(), Prepared: p, State: "queued", Phase: "queued", CreatedAt: now, UpdatedAt: now}
		q.jobs = append(q.jobs, j)
		q.mark(j.ID)
		changes = append(changes, j)
		out = append(out, j)
	}
	if err := q.save(); err != nil {
		q.jobs = before
		return nil, err
	}
	q.stopSuperseded(stop)
	notifications = changes
	delete(q.estimates, estimateID)
	q.signal()
	return out, nil
}
func (q *Queue) Cancel(jobID string) (Job, error) {
	q.mu.Lock()
	var notification *Job
	defer func() {
		q.mu.Unlock()
		if notification != nil {
			q.notify(*notification)
		}
	}()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.ID != jobID {
			continue
		}
		if j.State == "running" {
			if cancel := q.cancels[j.ID]; cancel != nil {
				cancel()
			}
			result := *j
			result.Accounting = result.Accounting.Clone()
			result.BuildCoverage = result.BuildCoverage.Clone()
			return result, nil
		}
		if j.State == "queued" {
			old := *j
			j.State = "cancelled"
			j.Phase = "finished"
			j.UpdatedAt = time.Now().UTC()
			q.mark(j.ID)
			if e := q.save(); e != nil {
				*j = old
				return Job{}, e
			}
			copy := *j
			notification = &copy
		}
		result := *j
		result.Accounting = result.Accounting.Clone()
		result.BuildCoverage = result.BuildCoverage.Clone()
		return result, nil
	}
	return Job{}, os.ErrNotExist
}

// Seen records that the user has looked at a failed job, keeping the first
// time. A job in any other state is returned unchanged: only failures are
// flagged. A missing job is os.ErrNotExist.
func (q *Queue) Seen(jobID string) (Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.ID != jobID {
			continue
		}
		if j.State == "failed" && j.SeenAt == nil {
			now := time.Now().UTC()
			j.SeenAt = &now
			q.mark(j.ID)
			if e := q.save(); e != nil {
				j.SeenAt = nil
				return Job{}, e
			}
		}
		result := *j
		result.Accounting = result.Accounting.Clone()
		result.BuildCoverage = result.BuildCoverage.Clone()
		return result, nil
	}
	return Job{}, os.ErrNotExist
}

// supersedeDetails cancels, as superseded, the queued retries of the
// section details (KindDetails) of the pull request or group review prepares,
// at another head (for a group, other members or heads), which that review
// replaces, and returns them with the running ones, which stopSuperseded
// stops once the caller has saved. The caller holds mu.
func (q *Queue) supersedeDetails(review Prepared) ([]Job, []string) {
	var cancelled []Job
	var running []string
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.Kind != KindDetails || !strings.EqualFold(j.Repository, review.Repository) || j.PR != review.PR || j.Group != review.Group || (j.HeadSHA == review.HeadSHA && j.Members == review.Members) {
			continue
		}
		switch j.State {
		case "queued":
			j.State, j.Reason, j.Phase, j.UpdatedAt = "cancelled", "superseded", "finished", time.Now().UTC()
			q.mark(j.ID)
			cancelled = append(cancelled, *j)
		case "running":
			running = append(running, j.ID)
		}
	}
	return cancelled, running
}

// stopSuperseded cancels the running details retries supersedeDetails
// named; the worker ends each as superseded. The caller holds mu.
func (q *Queue) stopSuperseded(ids []string) {
	for _, id := range ids {
		if cancel := q.cancels[id]; cancel != nil {
			q.superseded[id] = true
			cancel()
		}
	}
}

// worker runs queued jobs.
func (q *Queue) worker() {
	defer q.wg.Done()
	for {
		select {
		case <-q.ctx.Done():
			return
		case <-q.wake:
		}
		for {
			q.mu.Lock()
			if q.ctx.Err() != nil {
				q.mu.Unlock()
				return
			}
			i := -1
			// A worker takes a job only below limit; none starts while the
			// queue is held or a restart waits (DrainRunning).
			if !q.held && !q.draining && q.running() < q.limit {
				i = q.next()
			}
			if i < 0 {
				q.mu.Unlock()
				break
			}
			// An automatic job turned off while it waited never starts.
			if refused, ok := q.refuseAutomatic(i); ok {
				q.mu.Unlock()
				q.notify(refused)
				continue
			}
			old := q.jobs[i]
			q.jobs[i].State = "running"
			q.jobs[i].Phase = "preparing"
			q.jobs[i].UpdatedAt = time.Now().UTC()
			if q.jobs[i].StartedAt == nil {
				started := q.jobs[i].UpdatedAt
				q.jobs[i].StartedAt = &started
			}
			q.mark(q.jobs[i].ID)
			if e := q.save(); e != nil {
				q.jobs[i] = old
				// The retry's signal restarts this job; signalling now would spin.
				q.saveFailed(e)
				q.mu.Unlock()
				break
			}
			j := q.jobs[i]
			ctx, cancel := context.WithCancel(context.WithValue(q.ctx, transcriptTargetKey{}, transcriptTarget{q.transcripts, j.ID}))
			q.cancels[j.ID] = cancel
			// The log times the job by its record's wall-clock times: the
			// monotonic clock stops while the computer sleeps.
			log, started := q.log, j.UpdatedAt
			q.mu.Unlock()
			logStarted(log, j)
			q.signal()
			q.notify(j)
			inputs := j.Prepared
			inputs.RefuseDraft = j.Automatic
			inputs.Triage = j.Automatic
			cost, err := q.executor.Execute(ctx, inputs, func(p Progress) {
				q.mu.Lock()
				// Archiving may move the job in the history: find it again.
				k := q.find(j.ID)
				if k < 0 {
					q.mu.Unlock()
					return
				}
				job := &q.jobs[k]
				before := *job
				job.Phase = p.Phase
				if p.BuildCoverage != nil || p.BuildWorkflow != "" {
					job.BuildCoverage = p.BuildCoverage.Clone()
				}
				if p.BuildWorkflow != "" {
					job.BuildWorkflow = p.BuildWorkflow
				}
				job.Calls = p.Calls
				job.Tokens = p.Tokens
				job.Repairs = p.Repairs
				job.Accounting = p.Accounting.Clone()
				job.ActualCostUSD, job.CostReason = p.CostUSD, p.CostReason
				if p.Commit != "" {
					job.Commit, job.CommitURL = p.Commit, p.CommitURL
				}
				if p.Summary != "" {
					job.Summary = truncate(p.Summary, maxSummary)
				}
				if p.Threads != nil {
					job.ThreadOutcomes = p.Threads
				}
				if p.HasTranscript {
					job.HasTranscript = true
				}
				if p.Backend != "" {
					job.Backend, job.Model = p.Backend, p.Model
				}
				if p.Draft != nil {
					q.drafts[j.ID] = heldDraft{p.Draft, p.DraftComposition}
					job.Draft++
				}
				if p.Gaps {
					job.FailedSections, job.ContextFailed = p.FailedSections, p.ContextFailed
				}
				job.UpdatedAt = time.Now().UTC()
				q.mark(job.ID)
				current := *job
				current.Accounting = current.Accounting.Clone()
				current.BuildCoverage = current.BuildCoverage.Clone()
				usage := q.usage
				if !usageOnly(before, current) {
					usage = nil
				}
				// Save every reported usage update before publishing it. A crash
				// may lose in-flight provider usage, never the reports we received.
				// The write lets go of mu (saveOutside).
				if e := q.saveOutside(); e != nil {
					cancel()
					return
				}
				// A state change made while it was written (a cancellation, the
				// end) published itself, saved; this older report would undo it.
				q.mu.Lock()
				k = q.find(current.ID)
				superseded := k < 0 || q.jobs[k].State != current.State
				q.mu.Unlock()
				if superseded {
					return
				}
				if usage != nil {
					usage(usageOf(current))
				} else {
					q.notify(current)
				}
			})
			// A member's head moved: the group waits for it instead of failing.
			if err != nil && errors.Is(err, ErrHeadChanged) && j.Group != "" && j.Kind == "" && ctx.Err() == nil {
				requeued, cause := q.requeueGroup(ctx, j)
				if requeued {
					q.mu.Lock()
					cancel()
					delete(q.cancels, j.ID)
					k := q.find(j.ID)
					var result Job
					if k >= 0 {
						result = q.jobs[k]
					} else if q.log != nil {
						q.log.Error("requeued job missing from the history", "job", j.ID)
					}
					q.mu.Unlock()
					if k >= 0 {
						q.notify(result)
					}
					q.signal()
					continue
				}
				if cause != nil {
					err = cause
				}
			}
			q.mu.Lock()
			// A running job is never archived, but archiving may move it.
			k := q.find(j.ID)
			if k < 0 {
				cancel()
				delete(q.cancels, j.ID)
				delete(q.drafts, j.ID)
				q.draftTiles.drop(j.ID)
				delete(q.superseded, j.ID)
				if q.log != nil {
					q.log.Error("ended job missing from the history", "job", j.ID)
				}
				q.mu.Unlock()
				continue
			}
			current := &q.jobs[k]
			current.ActualCostUSD = cost
			if cost == nil && current.CostReason == "" {
				current.CostReason = "usage_not_reported"
			}
			current.Phase = "finished"
			current.UpdatedAt = time.Now().UTC()
			current.State = "completed"
			// The draft is never a version: it goes with the job.
			delete(q.drafts, j.ID)
			q.draftTiles.drop(j.ID)
			current.Draft = 0
			var refused *NotAutomaticError
			var fixErr *fix.Error
			var stopped *StoppedError
			var blocked *BlockedError
			var members *MembersNeedReviewsError
			var unchanged *UnchangedError
			switch {
			case err != nil && errors.As(err, &members):
				// A member's own review failed or was cancelled while the
				// group waited for it.
				current.State = "failed"
				current.Reason = ReasonMembersNeedReviews
				current.Detail = members.Error()
			case err != nil && errors.Is(err, ErrSuperseded):
				current.State = "cancelled"
				current.Reason = "superseded"
			case err != nil && current.Kind == KindDetails && errors.As(err, &blocked):
				// The pull request moved, or its latest version changed, since
				// the retry was asked for: nothing ran.
				current.State = "cancelled"
				current.Reason = blocked.Reason
			case err != nil && errors.As(err, &stopped):
				current.State = "failed"
				current.Reason = stopped.Reason
				current.Detail = stopped.Error()
			case err != nil && errors.As(err, &unchanged):
				// The saved review still holds for the new head: an outcome
				// the person reads in its summary, not a failure.
				current.Reason = ReasonNoSignificantChange
				current.Summary = unchanged.Reason
			case err != nil && errors.As(err, &fixErr) && fixErr.Reason == fix.ReasonNoChanges:
				// The agent found nothing it should, or could, change: an
				// outcome the person reads in its summary, not a failure to
				// notify about. It completes without a commit.
				current.Reason = fixErr.Reason
			case err != nil && errors.As(err, &fixErr):
				current.State = "failed"
				current.Reason = fixErr.Reason
				current.Detail = fixErr.Error()
				if len(current.Detail) > 500 {
					current.Detail = strings.ToValidUTF8(current.Detail[:500], "") + "…"
				}
			case err != nil && current.Group != "" && errors.Is(err, reviewgroups.ErrNotFound):
				// The group was deleted, or its stack dissolved, while it
				// waited: there is nothing left to review.
				current.State = "cancelled"
				current.Reason = ReasonGroupRemoved
			case err != nil && current.Automatic && current.Group != "" && errors.Is(err, ErrHeadChanged):
				// A member moved before it ran: nothing ran, and the
				// scheduler submits the new heads once their reviews are done.
				current.State = "cancelled"
				current.Reason = ReasonMembersMoved
			case err != nil && current.Group != "" && errors.Is(err, ErrHeadChanged):
				// Its members kept moving, or changed, while it waited.
				current.State = "failed"
				current.Reason = ReasonMembersChanged
			case err != nil && current.Automatic && current.Group == "" && errors.Is(err, ErrHeadChanged):
				// A push (often a fix) moved the head while it waited: the
				// new head has its own automatic run, so this is not news.
				current.State = "cancelled"
				current.Reason = "superseded"
			case err != nil && current.Automatic && errors.As(err, &refused):
				// The recheck found what automatic generation skips (a PR
				// turned draft) before any model call.
				current.State = "cancelled"
				current.Reason = refused.Reason
			case err != nil && errors.Is(err, ErrNeedsClone):
				// The clone was removed while the job waited: nothing ran. An
				// automatic job is cancelled like a refused one, so its head is
				// not used up and runs once a clone is back; a manual one fails.
				current.State = "failed"
				if current.Automatic {
					current.State = "cancelled"
				}
				current.Reason = ReasonNeedsClone
			case err != nil:
				current.State = "failed"
				current.Reason = string(generate.CategoryOf(err))
				switch {
				case current.Reason == "":
					current.Reason = "internal"
				case current.Reason == string(generate.CategoryBackend) && agent.SignInRejected(err):
					current.Reason = ReasonSignedOut
				case errors.Is(err, generate.ErrPromptsChanged):
					current.Reason = ReasonPromptsChanged
				}
				var failure *generate.Error
				if errors.As(err, &failure) {
					current.Detail = failure.Error()
					if len(current.Detail) > 500 {
						current.Detail = current.Detail[:500] + "…"
					}
				}
			}
			if err != nil && ctx.Err() != nil {
				current.State = "cancelled"
				current.Reason = "interrupted"
				if q.ctx.Err() != nil {
					current.State = "interrupted"
				}
			}
			current.Detail = truncate(current.Detail, maxDetail)
			if q.superseded[j.ID] {
				delete(q.superseded, j.ID)
				if current.State != "completed" {
					current.State, current.Reason = "cancelled", "superseded"
				}
			}
			cancel()
			delete(q.cancels, j.ID)
			q.mark(current.ID)
			saveErr := q.save()
			if saveErr != nil {
				q.saveFailed(saveErr)
			}
			result := *current
			q.mu.Unlock()
			logFinished(log, result, started, err)
			q.notify(result)
			if saveErr != nil {
				// Another worker takes what this one's job held back.
				q.signal()
			}
		}
	}
}

// next is the index of the queued job a worker starts next, or
// -1: the oldest job a person started, else the oldest automatic one, so an
// automatic backlog never holds up a person's job. A job waiting for another
// of its pull requests (pullRunning, membersBusy) is passed over. mu is held.
func (q *Queue) next() int {
	automatic := -1
	for n, j := range q.jobs {
		// Without a gate an automatic job waits: the daemon installs it
		// right after Open, and a journaled job must not start first.
		if j.State != "queued" || (j.Automatic && (q.gate == nil || automatic >= 0)) {
			continue
		}
		if q.pullRunning(j) || q.membersBusy(j) {
			continue
		}
		if !j.Automatic {
			return n
		}
		automatic = n
	}
	return automatic
}

// maxSummary and maxDetail bound a job's Summary, a fix agent's own account
// of what it did, and Detail, so a job stays far below maxJobJSON.
const maxSummary, maxDetail = 16 << 10, 4 << 10

// truncate cuts s to at most n bytes, on a character boundary, and marks
// the cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "… (truncated)"
}

// find returns the index of the job with this id in the history, or -1; mu
// is held.
func (q *Queue) find(id string) int {
	return slices.IndexFunc(q.jobs, func(j Job) bool { return j.ID == id })
}

func validConcurrency(n int) bool { return n >= 1 && n <= repos.MaxJobConcurrency }

// pullRunning reports whether another job runs for one of j's pull
// requests, such as its fix beside its review or a group's review beside a
// member's fix: j waits for it, so no two jobs fetch, read or push one pull
// request's head at once. mu is held.
func (q *Queue) pullRunning(j Job) bool {
	pulls := j.pulls()
	if len(pulls) == 0 {
		return false
	}
	for _, r := range q.jobs {
		if r.State == "running" && r.Repository == j.Repository && slices.ContainsFunc(r.pulls(), func(n int) bool { return slices.Contains(pulls, n) }) {
			return true
		}
	}
	return false
}

// pulls are the pull requests a job reads or changes: its own, or a group's
// members. A feature build has none.
func (j Job) pulls() []int {
	if j.PR != 0 {
		return []int{j.PR}
	}
	members, _ := groupMembers(j.Members)
	pulls := make([]int, len(members))
	for i, m := range members {
		pulls[i] = m.Number
	}
	return pulls
}

// running counts the jobs that run; mu is held.
func (q *Queue) running() int {
	n := 0
	for _, j := range q.jobs {
		if j.State == "running" {
			n++
		}
	}
	return n
}

func (q *Queue) notify(j Job) {
	if q.changed != nil {
		j.Accounting = j.Accounting.Clone()
		j.BuildCoverage = j.BuildCoverage.Clone()
		q.changed(j)
	}
}
