package decisionlog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/commitattribution"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/sessions"
)

// FeatureRegistry is what the feature worker reads of the repository
// registry; *repos.Registry is one.
type FeatureRegistry interface {
	Preferences(context.Context) (repos.Preferences, error)
	Repositories(context.Context) ([]repos.Repository, error)
	RepositorySettings(ctx context.Context, repository string) (repos.Settings, bool, error)
}

// FeatureWorker runs the feature log's stages for every repository whose
// decisions are captured (README.md, "Feature log"). Run it once in the
// daemon, beside the capture scheduler and on the same Store.
type FeatureWorker struct {
	Store    *Store
	Registry FeatureRegistry
	// GitHub opens a REST reader for a repository.
	GitHub func(context.Context, github.Repository) (github.Reader, error)
	// Sessions narrows the session stores linked; zero reads the defaults.
	Sessions sessions.Options
	// Config, Backends and Prices make the placement and text calls as
	// capture's (Capturer).
	Config   config.Config
	Backends generate.Backends
	Prices   func() *pricing.List
	// Linear reads the issues pull requests name; nil, or not connected,
	// stores none.
	Linear LinearIssues
	// Layouts is the repositories' layouts, which the areas read; nil reads each
	// again.
	Layouts *MapLayouts
	// AreaSources are the sources the area suggestion is given.
	AreaSources []AreaSource
	Now         func() time.Time
	// Tick is how often the stages run; zero is FeatureTick.
	Tick time.Duration
	// Window is how far back the first sync lists pull requests; zero is
	// FeatureFirstSyncWindow.
	Window time.Duration
	// Changed is called after a repository's pass that may have changed
	// its pull requests, their sessions or its features.
	Changed func()
	Log     *slog.Logger

	once     sync.Once
	wake     chan struct{}
	redactor *bundle.Redactor
	source   func(context.Context, string, string, string, string, config.Config) (repositorySource, error)
	initErr  error
	// mu guards windowLinked, each repository's last re-link of the session
	// window, and retryAt, when a failed repository is tried again: a first
	// build indexes from a job's goroutine while Run's goroutine does.
	mu                    sync.Mutex
	windowLinked, retryAt map[string]time.Time
	// placedAt is each repository's revision at which its decisions were last
	// found placed; guarded by mu.
	placedAt map[string]int64
	// sourceRetryAt is when an area source whose read failed is read again,
	// by repository and kind; guarded by mu.
	sourceRetryAt map[string]time.Time
	// linkMu guards linked, what each repository's last links were made
	// from, and is held across their write, so it describes the last writer.
	linkMu sync.Mutex
	linked map[string]string
	// linearFailing is set while Linear reads fail, so a lasting outage is
	// logged once; guarded by mu.
	linearFailing bool
	commitRanges  featureCommitCache
}

func (w *FeatureWorker) init() {
	w.once.Do(func() {
		w.wake = make(chan struct{}, 1)
		w.windowLinked, w.retryAt, w.linked = map[string]time.Time{}, map[string]time.Time{}, map[string]string{}
		w.placedAt = map[string]int64{}
		w.redactor, w.initErr = bundle.NewRedactor()
	})
}

func (w *FeatureWorker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *FeatureWorker) logger() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}

// Wake runs the stages soon, for a settings change. A nil worker ignores it.
func (w *FeatureWorker) Wake() {
	if w == nil {
		return
	}
	w.init()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run runs the stages every Tick and when woken, until ctx ends. It returns
// once the stage in progress has.
func (w *FeatureWorker) Run(ctx context.Context) {
	w.init()
	tick := w.Tick
	if tick <= 0 {
		tick = FeatureTick
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		w.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-w.wake:
		}
	}
}

// RunOnce runs the stages (sync, index, placement, text, consolidation, footprints and areas) for every
// repository whose decisions are captured and that has a clone. A repository turned off is not read and makes no
// GitHub call.
func (w *FeatureWorker) RunOnce(ctx context.Context) {
	w.init()
	prefs, err := w.Registry.Preferences(ctx)
	if err != nil {
		w.logger().Warn("feature log: preferences not read", "error", err)
		return
	}
	repositories, err := w.Registry.Repositories(ctx)
	if err != nil {
		w.logger().Warn("feature log: repositories not read", "error", err)
		return
	}
	// Every repository the Timeline serves, before any stage's network or model
	// call: also one whose stages are paused, backing off or without a clone.
	for _, repository := range servedRepositories(prefs, repositories) {
		w.place(ctx, repository)
	}
	for _, repository := range repositories {
		if ctx.Err() != nil {
			return
		}
		w.mu.Lock()
		retryAt := w.retryAt[repository.Repository]
		w.mu.Unlock()
		if !repository.Settings.DecisionsEnabled(prefs) || w.now().Before(retryAt) {
			continue
		}
		i := slices.IndexFunc(repository.Clones, func(c repos.Clone) bool { return c.Available })
		if i < 0 {
			continue
		}
		dir := repository.Clones[i].Path
		synced, err := w.Sync(ctx, repository.Repository, dir)
		// The gate again: a repository turned off meanwhile has no
		// sessions or Linear issues read.
		var indexed IndexReport
		if err == nil && !synced.Stopped && w.enabled(ctx, repository.Repository) {
			w.linkIssues(ctx, repository.Repository)
			indexed, err = w.Index(ctx, repository.Repository, dir, synced.commits, false)
		}
		var assigned AssignReport
		var summarized SummaryReport
		if err == nil && !synced.Stopped {
			assigned, err = w.Assign(ctx, repository.Repository, dir, FeatureOptions{})
		}
		if err == nil && !synced.Stopped {
			summarized, err = w.Summarize(ctx, repository.Repository, dir, FeatureOptions{})
		}
		var consolidated ConsolidateReport
		if err == nil && !synced.Stopped {
			consolidated, err = w.Consolidate(ctx, repository.Repository, dir, FeatureOptions{})
		}
		// Footprints read only the store: they follow whatever the stages
		// placed, even when one of them failed.
		var footprints int
		if !synced.Stopped {
			var ferr error
			footprints, ferr = w.Store.RefreshFootprints(ctx, repository.Repository)
			err = errors.Join(err, ferr)
		}
		// The areas follow the footprints.
		var inAreas AreasReport
		if !synced.Stopped && ctx.Err() == nil {
			var aerr error
			inAreas, aerr = w.Areas(ctx, repository.Repository, dir)
			err = errors.Join(err, aerr)
		}
		if w.Changed != nil && (synced.Listed > 0 || indexed.Sessions > 0 || len(assigned.Items) > 0 || len(summarized.Features) > 0 ||
			consolidated.Merged > 0 || consolidated.Split > 0 || footprints > 0 || inAreas.Moved > 0 || inAreas.Created > 0 || inAreas.Changed > 0 ||
			inAreas.Renamed > 0 || inAreas.Gone > 0 || inAreas.Seeded > 0) {
			w.Changed()
		}
		if err != nil && ctx.Err() == nil {
			w.mu.Lock()
			w.retryAt[repository.Repository] = w.now().Add(FeatureQuiet)
			w.mu.Unlock()
			w.logger().Warn("feature log: repository not brought up to date", "repository", repository.Repository, "error", err)
		}
	}
}

// place brings the repository's placed decisions up to date (PlaceDecisions)
// unless its revision is the one they were last found so at.
func (w *FeatureWorker) place(ctx context.Context, repository string) {
	// Read before the placements: a write they race moves it again.
	revision, err := w.Store.revision(ctx, repository)
	w.mu.Lock()
	at, known := w.placedAt[repository]
	w.mu.Unlock()
	if err == nil && known && at == revision {
		return
	}
	n := 0
	if err == nil {
		n, err = w.Store.PlaceDecisions(ctx, repository)
	}
	switch {
	case err != nil:
		if ctx.Err() == nil {
			w.logger().Warn("feature log: decisions not placed in features", "repository", repository, "error", err)
		}
	case n == 0:
		w.mu.Lock()
		w.placedAt[repository] = revision
		w.mu.Unlock()
	case w.Changed != nil:
		w.Changed()
	}
}

// placeBuilt places the decisions of a built version about to go live, and
// again once it is, so it shows them at once; what is missed the worker's next pass places.
func (w *FeatureWorker) placeBuilt(ctx context.Context, version int64, repository string) {
	if _, err := w.Store.placeVersion(ctx, version, repository); err != nil {
		w.logger().Warn("feature build: decisions not placed in features", "repository", repository, "error", err)
	}
}

// enabled reads the gate again for the repository during a long sync; a
// worker without a registry (the command line's) has none.
func (w *FeatureWorker) enabled(ctx context.Context, repository string) bool {
	_, on, err := w.gate(ctx, repository)
	return err == nil && on
}

// gate reads the preferences, and whether the repository's decisions are
// captured; with no registry, the defaults and on.
func (w *FeatureWorker) gate(ctx context.Context, repository string) (repos.Preferences, bool, error) {
	if w.Registry == nil {
		return repos.DefaultPreferences(), true, nil
	}
	prefs, err := w.Registry.Preferences(ctx)
	if err != nil {
		return prefs, false, err
	}
	settings, picked, err := w.Registry.RepositorySettings(ctx, repository)
	return prefs, err == nil && picked && settings.DecisionsEnabled(prefs), err
}

// SyncReport says what Sync did.
type SyncReport struct {
	Repository  string `json:"repository"`
	Calls       int    `json:"github_calls"`
	NotModified bool   `json:"not_modified"`
	Listed      int    `json:"pull_requests_listed"`
	// Truncated is a listing that stopped at its bound: older pull requests
	// still due were skipped.
	Truncated bool `json:"truncated,omitempty"`
	PathsRead int  `json:"paths_read"`
	// PathsFailed are pull requests whose commits failed to be read, to be
	// tried again; PathsUnknown those of them that failed FeaturePathTries
	// times at their head and now have unknown paths.
	PathsFailed  int `json:"paths_failed"`
	PathsUnknown int `json:"paths_unknown"`
	// Stopped is set when the repository was turned off during the sync.
	Stopped bool `json:"stopped,omitempty"`
	Commits int  `json:"commits_recorded"`
	// commits are those recorded within FeatureLookback, for Index.
	commits []gitlocal.Commit
}

// Sync lists the repository's pull requests updated since the last sync
// (the first lists those of Window) and reads the paths and commits of each
// whose head changed from the clone in dir, fetching missing heads.
func (w *FeatureWorker) Sync(ctx context.Context, repository, dir string) (SyncReport, error) {
	w.init()
	report := SyncReport{Repository: repository}
	repo, err := github.ParseRepository(repository)
	if err != nil {
		return report, err
	}
	state, err := w.Store.Activate(ctx, repository)
	if err != nil {
		return report, err
	}
	since := state.Cursor
	if since.IsZero() {
		window := w.Window
		if window <= 0 {
			window = FeatureFirstSyncWindow
		}
		since = w.now().Add(-window)
	}
	reader, err := w.GitHub(ctx, repo)
	if err != nil {
		return report, err
	}
	list, err := github.ListPullRequests(ctx, reader, repo, state.ETag, since)
	report.Calls, report.NotModified, report.Listed, report.Truncated = list.Calls, list.NotModified, len(list.Pulls), list.Truncated
	if err != nil {
		return report, err
	}
	if !list.NotModified {
		// The cursor moves to the latest update listed, or to since when
		// none was. A truncated listing's older tail is skipped.
		cursor := since
		for _, p := range list.Pulls {
			if p.UpdatedAt.After(cursor) {
				cursor = p.UpdatedAt
			}
		}
		if list.Truncated {
			w.logger().Warn("feature log: older pull requests skipped, too many to list", "repository", repository, "listed", len(list.Pulls))
		}
		if err := w.Store.SavePulls(ctx, repository, list.Pulls, list.ETag, cursor); err != nil {
			return report, err
		}
	}
	err = w.readPaths(ctx, repository, dir, &report, true, func() bool { return !w.enabled(ctx, repository) })
	return report, err
}

// readPaths reads the paths and commits of each of the repository's pull
// requests whose head changed from the clone in dir, fetching missing heads,
// into report. It stops, setting report.Stopped, once stop says so.
func (w *FeatureWorker) readPaths(ctx context.Context, repository, dir string, report *SyncReport, liveOnly bool, stop func() bool) error {
	var pulls []StoredPull
	var err error
	if liveOnly {
		pulls, err = w.Store.livePullsWithoutPaths(ctx, repository)
	} else {
		pulls, err = w.Store.PullsWithoutPaths(ctx, repository)
	}
	if err != nil || len(pulls) == 0 {
		return err
	}
	lookback := w.now().Add(-FeatureLookback)
	if stop() {
		report.Stopped = true
		return nil
	}
	clone, remote, err := openClone(ctx, dir, repository)
	if err != nil {
		return err
	}
	defer func() { _ = clone.Close() }()
	wanted := make([]gitlocal.PullRequest, 0, len(pulls))
	for _, p := range pulls {
		wanted = append(wanted, gitlocal.PullRequest{Number: p.Number, HeadSHA: p.HeadSHA, BaseSHA: p.BaseSHA, BaseRef: p.BaseRef})
	}
	// The pass's one network step: when it fails, nothing is counted and the
	// repository waits.
	if err := clone.FetchPulls(ctx, remote, wanted); err != nil {
		return fmt.Errorf("fetching pull request heads: %w", err)
	}
	for _, p := range pulls {
		if stop() {
			report.Stopped = true
			return nil
		}
		commits, err := pullCommits(ctx, clone, p)
		var paths []string
		var recorded []PullCommit
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			report.PathsFailed++
			w.logger().Debug("feature log: pull request commits not read", "repository", repository, "number", p.Number, "error", err)
			unknown, err := w.Store.PathsFailed(ctx, repository, p.Number, p.HeadSHA)
			if err != nil {
				return err
			}
			if unknown {
				report.PathsUnknown++
			}
			continue
		default:
			paths = []string{}
			for _, c := range commits {
				paths = append(paths, c.Files...)
				if at, err := time.Parse(time.RFC3339, c.CommittedAt); err == nil {
					recorded = append(recorded, PullCommit{SHA: c.OID, CommittedAt: at})
					if !at.Before(lookback) {
						report.commits = append(report.commits, c)
					}
				}
			}
			slices.Sort(paths)
			paths = slices.Compact(paths)
			report.PathsRead++
			report.Commits += len(recorded)
		}
		if err := w.Store.SetPullPaths(ctx, repository, p.Number, p.HeadSHA, paths, recorded); err != nil {
			return err
		}
	}
	return nil
}

// HistoryReport says what ListHistory did.
type HistoryReport struct {
	Repository string `json:"repository"`
	// Listed is false when the history was listed before.
	Listed       bool `json:"listed"`
	Calls        int  `json:"github_calls"`
	PullRequests int  `json:"pull_requests_listed"`
	// Truncated is a listing that stopped at its bound: the least recently
	// updated pull requests are missing. The listing is not retried.
	Truncated bool `json:"truncated,omitempty"`
}

// ListHistory lists every pull request of the repository once, for its
// first build, and saves them without moving the sync's ETag or cursor. A
// repository whose history was listed before is not listed again.
func (w *FeatureWorker) ListHistory(ctx context.Context, repository string) (HistoryReport, error) {
	report := HistoryReport{Repository: repository}
	repo, err := github.ParseRepository(repository)
	if err != nil {
		return report, err
	}
	state, err := w.Store.Activate(ctx, repository)
	if err != nil || !state.HistoryListedAt.IsZero() {
		return report, err
	}
	if w.GitHub == nil {
		return report, errors.New("no GitHub reader to list the pull request history")
	}
	reader, err := w.GitHub(ctx, repo)
	if err != nil {
		return report, err
	}
	list, err := github.ListPullRequests(ctx, reader, repo, "", time.Time{})
	report.Calls, report.PullRequests, report.Truncated = list.Calls, len(list.Pulls), list.Truncated
	if err != nil {
		return report, err
	}
	if list.Truncated {
		w.logger().Warn("feature log: the least recently updated pull requests skipped, too many to list", "repository", repository, "listed", len(list.Pulls))
	}
	report.Listed = true
	if err := w.Store.SaveHistoryPulls(ctx, repository, list.Pulls); err != nil {
		return report, err
	}
	// A first build reads the history's issues before it places it.
	w.linkIssues(ctx, repository)
	return report, nil
}

// openClone opens the clone in dir and names its remote for repository.
func openClone(ctx context.Context, dir, repository string) (*gitlocal.Repo, string, error) {
	clone, err := gitlocal.Open(ctx, dir, gitlocal.Options{})
	if err != nil {
		return nil, "", err
	}
	remotes, err := clone.RemoteURLs(ctx)
	if err != nil {
		_ = clone.Close()
		return nil, "", err
	}
	for _, remote := range remotes {
		if gitlocal.SameRepository(remote.URL, repository) {
			return clone, remote.Name, nil
		}
	}
	_ = clone.Close()
	return nil, "", fmt.Errorf("no remote of the clone names %s", repository)
}

// pullCommits reads the pull request's commits, from its merge base to its
// head, from the clone's own objects; it never fetches.
func pullCommits(ctx context.Context, clone *gitlocal.Repo, p StoredPull) ([]gitlocal.Commit, error) {
	return clone.Commits(ctx, p.BaseSHA, p.HeadSHA)
}

// IndexReport says what Index did.
type IndexReport struct {
	Repository string `json:"repository"`
	Full       bool   `json:"full"`
	Commits    int    `json:"commits_linked"`
	Links      int    `json:"links"`
	Sessions   int    `json:"sessions"`
	// Unchanged is a re-link skipped: what it reads is as at the last one.
	Unchanged bool `json:"unchanged,omitempty"`
}

// Index links commits to the sessions on this machine and replaces their
// links: the fresh commits Sync recorded within FeatureLookback; every
// FeatureQuiet, the commits within the session window of now, which
// sessions still running may yet link to; and every FeatureRelinkEvery, or
// with full, every commit within FeatureLookback, or since activation once
// LinkVersion rose. A window re-link whose
// commits, sessions and observed commit creations are as at the repository's
// last links would link the same: it reads no session.
func (w *FeatureWorker) Index(ctx context.Context, repository, dir string, fresh []gitlocal.Commit, full bool) (IndexReport, error) {
	w.init()
	report := IndexReport{Repository: repository}
	now := w.now()
	state, err := w.Store.Activate(ctx, repository)
	if err != nil {
		return report, err
	}
	lookback := now.Add(-FeatureLookback)
	// Commits older than the lookback keep the links they got. Under newer
	// rules, those since activation are linked again: at once, and while a
	// range could not be read, by the daily re-link, FeaturePathTries times
	// at most.
	rules := state.LinkVersion < LinkVersion
	if rules && state.ActivatedAt.Before(lookback) {
		lookback = state.ActivatedAt
	}
	full = full || (rules && state.LinkFailures == 0) || now.Sub(state.RelinkedAt) >= FeatureRelinkEvery
	w.mu.Lock()
	window := full || now.Sub(w.windowLinked[repository]) >= FeatureQuiet
	w.mu.Unlock()
	report.Full = full
	unread := false
	commits := map[string]gitlocal.Commit{}
	add := func(c gitlocal.Commit, since time.Time) {
		if at, err := time.Parse(time.RFC3339, c.CommittedAt); err == nil && !at.Before(since) {
			commits[c.OID] = c
		}
	}
	// Sync keeps only the fresh commits within the lookback.
	for _, c := range fresh {
		commits[c.OID] = c
	}
	if full {
		// Pull requests whose commits could not be read get another try.
		if err := w.Store.RetryUnknownPaths(ctx, repository); err != nil {
			return report, err
		}
	}
	if window {
		since := now.Add(-locallink.SessionWindow)
		if full {
			since = lookback
		}
		pulls, err := w.Store.PullsWithCommitsSince(ctx, repository, since)
		if err != nil {
			return report, err
		}
		if len(pulls) > 0 {
			clone, _, err := openClone(ctx, dir, repository)
			if err != nil {
				return report, err
			}
			for _, p := range pulls {
				read, err := w.commitRanges.read(ctx, clone, dir, p, full)
				if err != nil {
					if ctx.Err() != nil {
						_ = clone.Close()
						return report, err
					}
					unread = true
					continue
				}
				for _, c := range read {
					add(c, since)
				}
			}
			_ = clone.Close()
		}
	}
	if len(commits) == 0 && !full {
		if window {
			w.linkedWindow(repository, now)
		}
		return report, nil
	}
	list := make([]gitlocal.Commit, 0, len(commits))
	shas := make([]string, 0, len(commits))
	for sha, c := range commits {
		list = append(list, c)
		shas = append(shas, sha)
	}
	slices.SortFunc(list, func(a, b gitlocal.Commit) int { return strings.Compare(a.OID, b.OID) })
	// The daily re-link always reads, so what the inputs miss lasts a day.
	inputs := linkInputs(ctx, dir, list, w.Sessions)
	w.linkMu.Lock()
	report.Unchanged = !full && inputs != "" && inputs == w.linked[repository]
	w.linkMu.Unlock()
	if report.Unchanged {
		w.linkedWindow(repository, now)
		return report, nil
	}
	links, err := locallink.LinkCommits(ctx, dir, list, locallink.LinkOptions{Repository: repository, Sessions: w.Sessions})
	if err != nil {
		return report, err
	}
	rows := make([]SessionCommit, 0, len(links))
	linked := map[[2]string]bool{}
	for _, l := range links {
		agent, ok := AgentOfVendor[l.Vendor]
		if !ok {
			continue
		}
		rows = append(rows, SessionCommit{Agent: agent, SessionID: l.Session, SHA: l.Commit, Method: l.Method, Confidence: l.Confidence})
		linked[[2]string{agent, l.Session}] = true
	}
	var relinked time.Time
	if full {
		relinked = now
	}
	w.linkMu.Lock()
	err = w.Store.ReplaceSessionCommits(ctx, repository, shas, rows, relinked)
	if err == nil {
		w.linked[repository] = inputs
	}
	w.linkMu.Unlock()
	if err == nil && rules && full {
		done := !unread
		if unread {
			if done, err = w.Store.LinkVersionFailed(ctx, repository); done {
				w.logger().Warn("feature log: re-link under new rules left unreadable commit ranges out", "repository", repository)
			}
		}
		if err == nil && done {
			err = w.Store.SetLinkVersion(ctx, repository, LinkVersion)
		}
	}
	if err != nil {
		return report, err
	}
	if window {
		w.linkedWindow(repository, now)
	}
	report.Commits, report.Links, report.Sessions = len(list), len(rows), len(linked)
	return report, nil
}

// linkInputs describes what LinkCommits reads for the commits: the commits,
// the session stores from the session window before the earliest of them
// (sessions.Discovery's fingerprint) and the commits' observed creations
// under each repository the clone's remotes name, and the reflog entries
// that created them. It is empty when something cannot be described.
func linkInputs(ctx context.Context, dir string, commits []gitlocal.Commit, opts sessions.Options) string {
	var earliest time.Time
	for _, c := range commits {
		at, err := time.Parse(time.RFC3339, c.CommittedAt)
		if err != nil {
			return ""
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	if from := earliest.Add(-locallink.SessionWindow); opts.Since.Before(from) {
		opts.Since = from
	}
	d, err := sessions.Discover(ctx, dir, locallink.WithFixes(ctx, dir, opts))
	if err != nil {
		return ""
	}
	discovered, ok := d.Fingerprint()
	if !ok {
		return ""
	}
	clone, err := gitlocal.Open(ctx, dir, gitlocal.Options{})
	if err != nil {
		return ""
	}
	remotes, err := clone.RemoteURLs(ctx)
	_ = clone.Close()
	if err != nil {
		return ""
	}
	var repositories, shas []string
	for _, remote := range remotes {
		repository, err := github.RepositoryFromRemote(remote.URL)
		if err != nil {
			continue
		}
		if name := strings.ToLower(repository.String()); !slices.Contains(repositories, name) {
			repositories = append(repositories, name)
		}
	}
	for _, c := range commits {
		shas = append(shas, c.OID)
	}
	observed, err := (&commitattribution.Store{}).Lookup(ctx, repositories, shas)
	if err != nil {
		return ""
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%q\x00%+v\x00%s", discovered, shas, observed, locallink.ReflogFingerprint(ctx, nil, dir, shas))
	return hex.EncodeToString(h.Sum(nil))
}

// linkedWindow records the repository's re-link of the session window.
func (w *FeatureWorker) linkedWindow(repository string, at time.Time) {
	w.mu.Lock()
	w.windowLinked[repository] = at
	w.mu.Unlock()
}

// FeatureOptions change one run of placement or the text stage, for testing
// by hand.
type FeatureOptions struct {
	// DryRun renders placement's calls without making them, and writes
	// nothing.
	DryRun bool
	// Limit bounds the items or features taken; zero is the stage's limit.
	Limit int
	// AttributionLimit overrides the small semantic backfill quantum independently
	// of how many feature summaries the pass may write.
	AttributionLimit int
	// Manual ignores the activation and the text stage's debounce.
	Manual bool
	// Backend and Model, when set, replace the configured ones.
	Backend, Model string
	// building runs the stage on the repository's building version, for a
	// first build.
	building bool
	adaptive bool
}

// featureRun is one repository's run of placement or the text stage.
type featureRun struct {
	// mu guards prefs, reviewsMu the review summaries read so
	// far: the text stage writes features concurrently.
	mu, reviewsMu   sync.Mutex
	w               *FeatureWorker
	repository, dir string
	prefs           repos.Preferences
	opts            FeatureOptions
	calls           caller
	version         int64
	now             time.Time
	reviews         map[int]string
	versions        *store.Store
	versionsRead    bool
	// exclude are features left out of the candidates' ranking.
	exclude map[string]bool
}

// newRun reads the preferences and the repository's gate and its
// feature version, made unless the run is dry.
func (w *FeatureWorker) newRun(ctx context.Context, repository, dir string, o FeatureOptions) (*featureRun, error) {
	w.init()
	if w.initErr != nil {
		return nil, w.initErr
	}
	// A dry run is a manual one: it records no activation.
	o.Manual = o.Manual || o.DryRun
	r := &featureRun{w: w, repository: repository, dir: dir, opts: o, now: w.now(), reviews: map[int]string{}}
	if _, err := r.refresh(ctx); err != nil {
		return nil, err
	}
	prices := pricing.Active()
	if w.Prices != nil {
		prices = w.Prices()
	}
	r.calls = caller{store: w.Store, config: w.Config, backends: w.Backends, prices: prices, redactor: w.redactor, log: w.logger(), now: r.now,
		gate: r.reread}
	state := VersionCurrent
	if o.building {
		state = VersionBuilding
		if o.adaptive {
			state = VersionAdaptiveBuilding
		}
	}
	var err error
	r.version, err = featureVersion(ctx, w.Store.db, repository, state, !o.DryRun, r.now)
	return r, err
}

// refresh reads the preferences and the repository's gate again, so a
// gate changed during a run applies to its next item. It reports
// whether the repository's decisions are still captured; a manual run
// ignores the gate.
func (r *featureRun) refresh(ctx context.Context) (bool, error) {
	_, on, err := r.reread(ctx)
	return on, err
}

// reread is refresh returning the preferences it read, which a concurrent
// call's gate uses rather than another call's.
func (r *featureRun) reread(ctx context.Context) (repos.Preferences, bool, error) {
	prefs, on, err := r.w.gate(ctx, r.repository)
	if err != nil {
		return prefs, false, err
	}
	r.mu.Lock()
	r.prefs = prefs
	r.mu.Unlock()
	return prefs, r.opts.Manual || on, nil
}

// activation is when placement was turned on for the repository, recorded
// the first time; zero for a manual run, which records nothing.
func (r *featureRun) activation(ctx context.Context) (time.Time, error) {
	if r.opts.Manual {
		return time.Time{}, nil
	}
	state, err := r.w.Store.Activate(ctx, r.repository)
	return state.ActivatedAt, err
}

// reviewSummary is the summary of the pull request's latest review saved
// in the clone, "" for none.
func (r *featureRun) reviewSummary(ctx context.Context, number int) string {
	r.reviewsMu.Lock()
	defer r.reviewsMu.Unlock()
	if summary, ok := r.reviews[number]; ok {
		return summary
	}
	r.reviews[number] = ""
	if !r.versionsRead {
		r.versionsRead = true
		clone, err := gitlocal.Open(ctx, r.dir, gitlocal.Options{})
		if err != nil {
			return ""
		}
		common := clone.CommonDir()
		_ = clone.Close()
		if r.versions, err = store.Open(common, "", false); err != nil {
			r.versions = nil
		}
	}
	if r.versions == nil {
		return ""
	}
	latest, err := r.versions.Latest(ctx, store.Key{Repository: r.repository, Number: number})
	if err != nil {
		return ""
	}
	var doc struct {
		Summary struct {
			Text string `json:"text"`
		} `json:"summary"`
	}
	if json.Unmarshal(latest.Document, &doc) == nil {
		r.reviews[number] = strings.TrimSpace(doc.Summary.Text)
	}
	return r.reviews[number]
}
