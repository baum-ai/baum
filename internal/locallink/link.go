// Package locallink links the coding-agent sessions recorded on this machine
// to the commits of a pull request, using only this machine: the clone
// containing a directory supplies the commits and the home-directory and
// checkpoint stores supply the sessions. It is the local counterpart of the
// hosted service's linkage resolver and runs the same matcher over the same
// kinds of evidence.
//
// It never fetches. Commits the clone does not hold make the answer
// unavailable rather than being downloaded, and nothing here contacts a
// server. Every piece of text Resolve returns has been redacted the way
// "the local session reader" redacts its listing.
//
// A caller such as "the reference viewer host" serves the Result. BuildSessionEvidence gives
// "the bundle assembler" the same linked sessions as bundle sessions, which the
// bundle's own input redaction masks.
package locallink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/agentsessions/session"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/workstats"
	"github.com/baum-ai/baum/linkage"
	"github.com/baum-ai/baum/redact"
	"github.com/baum-ai/baum/sessions"
)

// Codes say why a Result is unavailable, for a reader to branch on. The
// Reason beside each is for people.
const (
	// CodeSample is the built-in sample document, which belongs to no clone.
	CodeSample = "sample"
	// CodeNoHead is a document that does not name a repository and full head
	// and base commit ids.
	CodeNoHead = "no_head"
	// CodeNotAClone is a directory outside a git clone with a working tree.
	CodeNotAClone = "not_a_clone"
	// CodeRemoteMismatch is a clone none of whose remotes is the document's
	// repository.
	CodeRemoteMismatch = "remote_mismatch"
	// CodeCommitsMissing is a clone that lacks the pull request's commits.
	CodeCommitsMissing = "commits_missing"
	// CodePartialClone is a partial clone that has the pull request's commits
	// but not the trees or blobs reading them needs.
	CodePartialClone = "partial_clone"
	// CodeAmbiguousCommit is an abbreviated head or base that names more than
	// one commit in the clone.
	CodeAmbiguousCommit = "ambiguous_commit"
	// CodeTooManyCommits is a pull request with more commits than are listed.
	CodeTooManyCommits = "too_many_commits"
	// CodeError is anything else that stopped the read.
	CodeError = "error"
)

// Request says which pull request to link and where to look.
type Request struct {
	// Dir is a directory inside the clone; "" means the current directory.
	Dir string
	// Repository is the pull request's "owner/name".
	Repository string
	// Head, Base and MergeBase bound the pull request, as full or abbreviated
	// (7 or more hex digits) commit ids. The pull request's commits are those
	// from the merge base to the head, so MergeBase is used when the clone
	// has it, and Base otherwise. MergeBase may be empty.
	Head, Base, MergeBase string
	// Sessions narrows or redirects the stores read; the zero value reads
	// the defaults. Its Sources do not stop the checkpoint a commit's
	// Entire-Checkpoint trailer names from being read.
	Sessions sessions.Options
	// Warn receives one line for each session store file that could not be
	// read, as "the local session reader" prints them, and for each malformed
	// Entire-Checkpoint value skipped beside a valid one. It defaults to
	// discarding them.
	Warn io.Writer
}

// Result is the outcome of Resolve. Its JSON is
//
//	{"available":true,"sessions":[...],"commits":[...]}
//
// or {"available":false,"code":"...","reason":"..."}.
type Result struct {
	Available bool
	// Code and Reason are set when the result is unavailable.
	Code, Reason string
	// Sessions are those with at least one matched commit, oldest first.
	Sessions []Session
	// Commits are every commit of the pull request, oldest first.
	Commits []Commit
	// Graphs are the linked sessions' graphs by id, as read and unredacted,
	// for a caller that shows a session's transcript; RedactGraph redacts
	// one. They are never part of the JSON.
	Graphs map[string]*session.Graph
	// LoadGraph is set by ResolveSummary. It obtains a graph only for an
	// explicit transcript read with its current linked metadata, rechecking that it is still linked
	// to this request's pinned commits. It is never part of the JSON.
	LoadGraph func(context.Context, string) (Result, error)
}

// Session is a linked session. All text is redacted.
type Session struct {
	// ID is the vendor's own session id, stable across runs.
	ID string `json:"id"`
	// Source is the store the session was read from and Vendor the agent
	// that ran; they differ for sessions an Entire checkpoint recorded.
	Source      string          `json:"source"`
	Vendor      string          `json:"vendor"`
	Title       string          `json:"title,omitempty"`
	Branch      string          `json:"branch,omitempty"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	EndedAt     *time.Time      `json:"ended_at,omitempty"`
	Outcome     session.Outcome `json:"outcome"`
	EditedFiles int             `json:"edited_files"`
}

// Commit is one commit of the pull request. All text is redacted.
type Commit struct {
	OID     string `json:"oid"`
	Subject string `json:"subject"`
	// Author is the author's name; an e-mail address is never included.
	Author      string `json:"author,omitempty"`
	CommittedAt string `json:"committed_at,omitempty"`
	// Links are the sessions matched to the commit, strongest first.
	Links []Link `json:"links"`
	// CheckpointSessions are candidate IDs recorded by the commit's checkpoints,
	// including sessions whose transcripts could not be read. Membership alone
	// never adds a session to Links, Sessions or Graphs.
	CheckpointSessions []string `json:"checkpoint_sessions,omitempty"`
}

// Link is one session matched to a commit.
type Link struct {
	Session string `json:"session"`
	// Method is the evidence that matched: commit_ref, a recorded creation of
	// the commit.
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
}

// Unavailable builds the Result for a pull request that cannot be linked.
func Unavailable(code, reason string) Result {
	return Result{Code: code, Reason: reason}
}

// MarshalJSON writes the shape documented on Result; an available result
// always carries both lists, empty or not.
func (r Result) MarshalJSON() ([]byte, error) {
	if !r.Available {
		return json.Marshal(struct {
			Available bool   `json:"available"`
			Code      string `json:"code"`
			Reason    string `json:"reason"`
		}{false, r.Code, r.Reason})
	}
	linked, commits := r.Sessions, r.Commits
	if linked == nil {
		linked = []Session{}
	}
	if commits == nil {
		commits = []Commit{}
	}
	return json.Marshal(struct {
		Available bool      `json:"available"`
		Sessions  []Session `json:"sessions"`
		Commits   []Commit  `json:"commits"`
	}{true, linked, commits})
}

// maxSubject bounds the subject a commit carries, in characters.
const maxSubject = 200

// Resolve reads the pull request's commits from the clone containing
// req.Dir and the sessions recorded for that clone, and matches them. A
// pull request that cannot be linked from this machine is an unavailable
// Result, not an error; an error is a failure to read something that should
// have been readable.
func Resolve(ctx context.Context, req Request) (Result, error) {
	workstats.Inc("locallink.resolve.full")
	return resolveRequest(ctx, req, true)
}

// ResolveSummary returns exactly Resolve's JSON without retaining full graphs.
// Compact row facts outlive graph-cache eviction; transcript readers may call
// LoadGraph to revalidate linkage and obtain the graph on demand.
func ResolveSummary(ctx context.Context, req Request) (Result, error) {
	workstats.Inc("locallink.resolve.summary")
	result, err := resolveRequest(ctx, req, false)
	if err == nil && result.Available {
		result.LoadGraph = func(ctx context.Context, id string) (Result, error) {
			full, err := Resolve(ctx, req)
			if err != nil {
				return Result{}, err
			}
			for _, linked := range full.Sessions {
				if linked.ID == id {
					return full, nil
				}
			}
			return Result{Available: true}, nil
		}
	}
	return result, err
}

func resolveRequest(ctx context.Context, req Request, graphs bool) (Result, error) {
	if req.Repository == "" || req.Head == "" || (req.Base == "" && req.MergeBase == "") {
		return Unavailable(CodeNoHead, "the document does not name its repository and head and base commits"), nil
	}
	dir := req.Dir
	if dir == "" {
		dir = "."
	}
	repo, err := gitlocal.Open(ctx, dir, gitlocal.Options{})
	if err != nil {
		var gitErr *gitlocal.Error
		if errors.As(err, &gitErr) && gitErr.Command == "rev-parse" {
			return Unavailable(CodeNotAClone, "the current directory is not inside a git clone"), nil
		}
		return Result{}, fmt.Errorf("opening the clone: %w", err)
	}
	defer func() { _ = repo.Close() }()

	remotes, err := repo.RemoteURLs(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("reading the clone's remotes: %w", err)
	}
	if !anyRemoteIs(remotes, req.Repository) {
		return Unavailable(CodeRemoteMismatch, remoteReason(remotes, req.Repository)), nil
	}
	head, start, unavailable, err := resolveBounds(ctx, repo, req)
	if err != nil {
		return Result{}, err
	}
	if unavailable != nil {
		return *unavailable, nil
	}
	commits, err := repo.Commits(ctx, start, head)
	switch {
	case errors.Is(err, gitlocal.ErrInvalidInput):
		return Unavailable(CodeNoHead, "the document's head and base are not commit ids"), nil
	case errors.Is(err, gitlocal.ErrPartialClone):
		return Unavailable(CodePartialClone, "this is a partial clone that lacks objects needed to read the pull request; fetch them with git to see linked sessions"), nil
	case errors.Is(err, gitlocal.ErrObjectNotFound):
		return Unavailable(CodeCommitsMissing, "this clone does not have the pull request's commits; fetch them with git to see linked sessions"), nil
	case errors.Is(err, bundle.ErrOutputTooLarge):
		return Unavailable(CodeTooManyCommits, "the pull request has too many commits to link here"), nil
	case err != nil:
		return Result{}, fmt.Errorf("reading the pull request's commits: %w", err)
	}
	engine, err := redact.Shared()
	if err != nil {
		return Result{}, err
	}
	if len(commits) == 0 {
		return Result{Available: true, Sessions: []Session{}, Commits: []Commit{}}, nil
	}

	d, err := discoverSessions(ctx, dir, req.Sessions, commits)
	if err != nil {
		return Result{}, err
	}
	book := newBuildBook(sessionDigests)
	warnings := heldWarnings(req.Warn)
	defer warnings.flush()
	for attempt := 0; ; attempt++ {
		warnings.reset()
		found, associations, _, err := loadDiscovered(ctx, d, dir, repo, commits, remoteFor(remotes, req.Repository), warnings.writer(), book)
		if err != nil {
			return Result{}, err
		}
		ids, latest, edges, err := linkSessions(ctx, found, commits, book)
		if err != nil {
			return Result{}, err
		}
		if book.missing {
			if book.refusingAll {
				return Result{}, errors.New("resolving sessions: a session was not mapped though every one was refused")
			}
			workstats.Inc("locallink.resolve.fallback.missing")
			book.missing = false
			book.refuseAll()
			continue
		}
		// Only linked sessions need their full graph for result rows and
		// transcript access. Other candidates compete through compact facts.
		var unmapped []string
		for _, edge := range edges {
			if s := latest[edge.RunID].session; graphs && s.Unmapped {
				unmapped = append(unmapped, s.Key)
			}
		}
		if len(unmapped) == 0 {
			return matchedResult(engine, ids, latest, edges, commits, associations, graphs)
		}
		if book.refusingAll {
			return Result{}, errors.New("resolving sessions: linked sessions still unmapped after a full read")
		}
		workstats.Inc("locallink.resolve.graph_remaps")
		if attempt == 0 {
			book.refuse(unmapped...)
		} else {
			workstats.Inc("locallink.resolve.fallback.selection")
			book.refuseAll()
		}
	}
}

// discoverSessions finds the sessions linkage reads for the commits,
// without reading any, the clone's fixes included (WithFixes).
func discoverSessions(ctx context.Context, dir string, opts sessions.Options, commits []gitlocal.Commit) (*sessions.Discovery, error) {
	if since, ok := sessionsSince(commits); ok && opts.Since.Before(since) {
		opts.Since = since
	}
	if until, ok := sessionsUntil(commits); ok && (opts.StartedBefore.IsZero() || until.Before(opts.StartedBefore)) {
		opts.StartedBefore = until
	}
	d, err := sessions.Discover(ctx, dir, WithFixes(ctx, dir, opts))
	if err != nil {
		return nil, fmt.Errorf("reading sessions: %w", err)
	}
	return d, nil
}

// loadDiscovered reads the sessions already discovered. complete
// is false when a session store file was skipped or a session did not map.
// Every read of the clone, Entire checkpoints included, goes through repo, or
// through one clone opened here when repo is nil. With a book, a session
// whose digest it holds is not mapped (see digestBook); nil maps every
// session.
func loadDiscovered(ctx context.Context, d *sessions.Discovery, dir string, repo *gitlocal.Repo, commits []gitlocal.Commit, remote string, warn io.Writer, book *digestBook) ([]sessions.Session, map[string][]string, bool, error) {
	workstats.Inc("locallink.load_sessions")
	if repo == nil {
		opened, err := gitlocal.Open(ctx, dir, gitlocal.Options{})
		if err != nil {
			return nil, nil, false, fmt.Errorf("opening the clone: %w", err)
		}
		defer func() { _ = opened.Close() }()
		repo = opened
	}
	d.ShareRepo(repo)
	var reuse sessions.Reuse
	if book != nil {
		reuse = book.reuse
	}
	found, report, err := d.LoadReusing(ctx, reuse)
	if err != nil {
		return nil, nil, false, fmt.Errorf("reading sessions: %w", err)
	}
	complete := len(report.Skipped) == 0 && len(report.Failures) == 0
	if warn != nil {
		for _, skipped := range report.Skipped {
			_, _ = fmt.Fprintf(warn, "warning: skipped %s: %s\n", skipped.Path, skipped.Reason)
		}
		for _, failure := range report.Failures {
			_, _ = fmt.Fprintf(warn, "warning: %s session %s: %v\n", failure.Source, failure.Path, failure.Err)
		}
	}
	associations, extra := checkpointLinks(ctx, d, commits, found, remote, warn)
	found = append(found, extra...)
	found, err = addObservedCommits(ctx, repo, found, commits)
	if err != nil {
		return nil, nil, false, fmt.Errorf("reading observed commit creation: %w", err)
	}
	found = addReflogCommits(ctx, repo, dir, found, commits, book)
	found, associations = withoutGenerationRuns(found, associations, book)
	return found, associations, complete, nil
}

// match builds the redacted result, keeping checkpoint candidates separate
// from independently supported commit links.
func match(ctx context.Context, engine *redact.Engine, found []sessions.Session, commits []gitlocal.Commit, associations map[string][]string) (Result, error) {
	ids, latest, edges, err := linkSessions(ctx, found, commits, nil)
	if err != nil {
		return Result{}, err
	}
	return matchedResult(engine, ids, latest, edges, commits, associations, true)
}

// matchedResult formats linked rows from compact facts and optionally includes graphs.
func matchedResult(engine *redact.Engine, ids []string, latest map[string]snapshot, edges []linkage.Edge, commits []gitlocal.Commit, associations map[string][]string, graphs bool) (Result, error) {
	links := map[string][]Link{}
	linked := map[string]bool{}
	for _, edge := range edges {
		links[edge.CommitSHA] = append(links[edge.CommitSHA], Link{
			Session: edge.RunID, Method: string(edge.Method), Confidence: edge.Confidence,
		})
		linked[edge.RunID] = true
	}

	result := Result{
		Available: true, Sessions: []Session{}, Commits: make([]Commit, 0, len(commits)),
		Graphs: map[string]*session.Graph{},
	}
	for _, id := range ids {
		if !linked[id] {
			continue
		}
		snap := latest[id]
		row, err := rowOfFacts(engine, snap.session, snap.facts)
		if err != nil {
			return Result{}, err
		}
		if graph := latest[id].session.Graph; graphs && graph != nil {
			result.Graphs[id] = graph
		}
		result.Sessions = append(result.Sessions, Session{
			ID: row.ID, Source: row.Source, Vendor: row.Vendor, Title: row.Title, Branch: row.Branch,
			StartedAt: row.StartedAt, EndedAt: row.EndedAt, Outcome: row.Outcome, EditedFiles: row.EditedFiles,
		})
	}
	for _, c := range commits {
		subject, _, err := engine.Redact(c.Subject)
		if err != nil {
			return Result{}, err
		}
		author, _, err := engine.Redact(c.AuthorName)
		if err != nil {
			return Result{}, err
		}
		commitLinks := links[c.OID]
		if commitLinks == nil {
			commitLinks = []Link{}
		}
		sortLinks(commitLinks)
		result.Commits = append(result.Commits, Commit{
			OID: c.OID, Subject: truncate(subject, maxSubject), Author: truncate(author, maxSubject),
			CommittedAt: c.CommittedAt, Links: commitLinks, CheckpointSessions: slices.Clone(associations[c.OID]),
		})
	}
	return result, nil
}

// linkSessions matches found to commits. ids are the distinct session ids in
// the order found lists them, latest the best reading of each, and edges the
// matched edges that name a session. The book, when there is one, supplies
// the facts of sessions it holds; nil reads every session's graph.
func linkSessions(ctx context.Context, found []sessions.Session, commits []gitlocal.Commit, book *digestBook) ([]string, map[string]snapshot, []linkage.Edge, error) {
	// A session can arrive more than once under one id, and the matcher
	// identifies a run by its id, so only the best reading of each id is
	// matched: one with a transcript, then the newest.
	latest := make(map[string]snapshot, len(found))
	var ids []string
	for _, s := range found {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		next := snapshot{session: s, facts: book.facts(s)}
		current, seen := latest[s.ID]
		if !seen {
			ids = append(ids, s.ID)
		}
		if !seen || next.newerThan(current) {
			latest[s.ID] = next
		}
	}
	candidates := make([]linkage.RunCandidate, 0, len(latest))
	for _, id := range ids {
		snap := latest[id]
		candidates = append(candidates, candidateOf(snap.session, snap.facts))
	}

	var edges []linkage.Edge
	cfg := linkage.DefaultConfig()
	for _, c := range commits {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		commitEdges, err := commitEdges(enrichedOf(c), preferObservedCreation(c.OID, candidates, latest), cfg)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("matching commit %s: %w", c.OID, err)
		}
		for _, edge := range commitEdges {
			if edge.Status == linkage.StatusMatched && edge.RunID != "" {
				edges = append(edges, edge)
			}
		}
	}
	return ids, latest, edges, nil
}

func sortLinks(links []Link) {
	slices.SortStableFunc(links, func(a, b Link) int {
		if a.Confidence != b.Confidence {
			if a.Confidence > b.Confidence {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Session, b.Session)
	})
}

func truncate(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit-1]) + "…"
}

// snapshot is one reading of a session, with its matcher evidence.
type snapshot struct {
	session sessions.Session
	facts   sessionFacts
}

// newerThan reports whether s is the better reading of the same session: one
// with a transcript over one without (a snapshot need not be fuller than the
// one before it), then the one written last, and when they were written
// together the one that knows of more commits.
func (s snapshot) newerThan(other snapshot) bool {
	if sessions.Fuller(s.session, other.session) {
		return true
	}
	if sessions.Fuller(other.session, s.session) {
		return false
	}
	return len(s.facts.correlated.CommitRefs) > len(other.facts.correlated.CommitRefs)
}
