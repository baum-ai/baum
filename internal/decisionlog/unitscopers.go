package decisionlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// UnitRunner scopes one repository's review units and saves them;
// *SessionScoper and *IssueScoper are ones.
type UnitRunner interface {
	Run(ctx context.Context, repository string) error
}

// UnitScopers runs the review unit scopers each repository's settings turn
// on (repos.Settings.Scopers; README.md, "Turning scopers on"), side by
// side: each keeps its own units. The units of a scoper the repository
// turned off are removed, so turning it on again brings them back under
// their IDs. It is the scheduler's UnitsWorker.
type UnitScopers struct {
	Registry Registry
	Store    *Store
	Units    *reviewgroups.Store
	Session  *SessionScoper
	// Others are the other scopers a repository can turn on, by name; one
	// that is not here does not run.
	Others map[string]UnitRunner
	Log    *slog.Logger

	mu sync.Mutex
	// seen is the scopers each repository turned on, and its sprint length,
	// at its last refresh after a change, to tell what the next change
	// turned on or changed.
	seen map[string]seenSettings

	// failed is what failed in each repository's scopers' last runs, by
	// repository (lower case), then scoper (Failures). Its own lock, so
	// reading it never waits on a run.
	failedMu sync.Mutex
	failed   map[string]map[string]string
}

// Failures returns the scopers of repository whose last run failed, with
// what failed, by name; a run that succeeds, or skips an issue scoper while
// the issue tracker is not connected, clears its scoper's.
func (u *UnitScopers) Failures(repository string) map[string]string {
	u.failedMu.Lock()
	defer u.failedMu.Unlock()
	return maps.Clone(u.failed[strings.ToLower(repository)])
}

// ran records how scoper name's run of repository went (Failures).
func (u *UnitScopers) ran(repository, name string, err error) {
	u.failedMu.Lock()
	defer u.failedMu.Unlock()
	repository = strings.ToLower(repository)
	if err == nil || errors.Is(err, ErrTrackerNotConnected) {
		delete(u.failed[repository], name)
		return
	}
	if u.failed == nil {
		u.failed = map[string]map[string]string{}
	}
	if u.failed[repository] == nil {
		u.failed[repository] = map[string]string{}
	}
	u.failed[repository][name] = err.Error()
}

// seenSettings is what a refresh after a change records of a repository's
// settings: the scopers it turns on, its sprint length and whether its
// session scope is on.
type seenSettings struct {
	scopers []string
	window  int
	scope   bool
}

// unitState is what a run reads of a repository under the lock: the
// scopers its settings turn on, whether its session scope is on, its units,
// and the scopers it turned on at the last refresh after a change (known
// false before one).
type unitState struct {
	enabled []string
	window  int
	scope   bool
	units   []reviewgroups.Unit
	seen    seenSettings
	known   bool
}

func (s unitState) has(name string) bool {
	return slices.ContainsFunc(s.units, func(x reviewgroups.Unit) bool { return x.Scoper == name })
}

// on is the scopers turned on that pick keeps.
func (s unitState) on(pick func(name string) bool) []string {
	return slices.DeleteFunc(slices.Clone(s.enabled), func(name string) bool { return !pick(name) })
}

// runner is the scoper name, nil when it is not here.
func (u *UnitScopers) runner(name string) UnitRunner {
	if name == repos.UnitScoperSession {
		if u.Session == nil {
			return nil
		}
		return u.Session
	}
	return u.Others[name]
}

// Run follows a session's scope: it runs the session scoper when the
// repository turns it on, and removes the units of the scopers it turned
// off. The other scopers run on a review (EnsureUnits) and on Refresh.
func (u *UnitScopers) Run(ctx context.Context, repository string) error {
	return u.run(ctx, repository, false, func(s unitState) []string {
		return s.on(func(name string) bool { return name == repos.UnitScoperSession })
	})
}

// RunScoper runs the scoper name of Others alone, whatever the repository's
// settings turn on, removes no units and chooses among them, also when the
// run failed.
func (u *UnitScopers) RunScoper(ctx context.Context, repository, name string) error {
	runner := u.Others[name]
	if runner == nil {
		return fmt.Errorf("no review unit scoper %q", name)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	before, err := u.Units.Candidates(ctx, repository)
	if err != nil {
		return err
	}
	// A run that failed after saving its units still has them chosen among.
	err = runner.Run(ctx, repository)
	if !errors.Is(ctx.Err(), context.Canceled) {
		u.ran(repository, name, err)
	}
	return errors.Join(err, u.choose(ctx, repository, before))
}

// run reads, under the lock, the scopers the repository turns on, runs
// those due picks of them, and removes the units of the scopers it turned
// off; record keeps the scopers turned on as seen, which only a refresh
// after a change does, so another run in between hides no newly turned-on
// scoper from it. Every run goes through it, so a settings change between reading
// and removing cannot remove a scoper's units it turned on again. Then it
// chooses among the units (reviewgroups.Choose). An issue
// scoper while the issue tracker is not connected is skipped; a scoper that
// fails otherwise, such as on a failed tracker request, keeps its units as they
// are, and the others still run.
func (u *UnitScopers) run(ctx context.Context, repository string, record bool, due func(unitState) []string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	prefs, err := u.Registry.Preferences(ctx)
	if err != nil {
		return err
	}
	settings, _, err := u.Registry.RepositorySettings(ctx, repository)
	if err != nil {
		return err
	}
	// Every scoper's units, chosen or not, so one whose units all lost
	// the choice still has units.
	units, err := u.Units.Candidates(ctx, repository)
	if err != nil {
		return err
	}
	state := unitState{enabled: settings.Scopers(), window: settings.UnitWindowDays, scope: settings.ScopeEnabled(prefs), units: units}
	state.seen, state.known = u.seen[repository]
	if record {
		if u.seen == nil {
			u.seen = map[string]seenSettings{}
		}
		u.seen[repository] = seenSettings{scopers: state.enabled, window: state.window, scope: state.scope}
	}
	var errs []error
	for _, name := range due(state) {
		runner := u.runner(name)
		if runner == nil {
			continue
		}
		// Connecting the issue tracker runs its scopers (the daemon's Refresh).
		err := runner.Run(ctx, repository)
		if !errors.Is(ctx.Err(), context.Canceled) {
			u.ran(repository, name, err)
		}
		if err != nil && !errors.Is(err, ErrTrackerNotConnected) {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	// A run changes only its own scoper's units, so those of the scopers
	// turned off are as read.
	for _, other := range repos.UnitScopers {
		if slices.Contains(state.enabled, other) || !state.has(other) {
			continue
		}
		if _, err := u.Units.ReplaceUnits(ctx, repository, other, nil); err != nil {
			errs = append(errs, fmt.Errorf("removing %s: %w", other, err))
		}
	}
	return errors.Join(append(errs, u.choose(ctx, repository, units))...)
}

// TrackerScopers are the scopers of the issue tracker's levels, whose units
// a tracker disconnect removes (Disconnected).
var TrackerScopers = []string{IssueScoperName, ProjectScoperName}

// Disconnected removes the units of the issue scopers of a repository
// after a person disconnected the issue tracker, as they make no units
// until it is connected again; connecting runs them, and their units come
// back under their IDs. The tracker only needing reconnecting removes
// nothing.
func (u *UnitScopers) Disconnected(ctx context.Context, repository string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	before, err := u.Units.Candidates(ctx, repository)
	if err != nil {
		return err
	}
	removed := false
	for _, name := range TrackerScopers {
		current, err := u.Units.Units(ctx, repository, name)
		if err != nil {
			return err
		}
		if len(current) == 0 {
			continue
		}
		if _, err := u.Units.ReplaceUnits(ctx, repository, name, nil); err != nil {
			return err
		}
		removed = true
	}
	if !removed {
		return nil
	}
	return u.choose(ctx, repository, before)
}

// choose chooses among the repository's units (reviewgroups.Choose), with
// its open pull requests, and tells the app when they changed from before,
// as read before the scopers ran. The scopers save their units without
// telling the app, so it is not sent to read the units between a scoper's
// run and the choice, while two of them may hold the same work.
func (u *UnitScopers) choose(ctx context.Context, repository string, before []reviewgroups.Unit) error {
	open, err := u.Store.openPullNumbers(ctx, repository)
	if err == nil {
		_, err = u.Units.ChooseUnits(ctx, repository, open)
	}
	if err != nil {
		// Without a choice the units may overlap: the app reads them after
		// the next one.
		return err
	}
	after, err := u.Units.Candidates(ctx, repository)
	if err == nil && (!sameUnits(before, after) || !sameChoices(before, after)) {
		_ = u.Store.changed(nil)
	}
	return err
}

// sameChoices reports whether the units of a and b by ID have the same
// choice.
func sameChoices(a, b []reviewgroups.Unit) bool {
	choices := make(map[string]string, len(a))
	for _, u := range a {
		choices[u.ID] = fmt.Sprint(u.Chosen, u.Choice)
	}
	for _, u := range b {
		if choices[u.ID] != fmt.Sprint(u.Chosen, u.Choice) {
			return false
		}
	}
	return len(a) == len(b)
}

// openPullNumbers are the numbers of the repository's open pull requests.
func (s *Store) openPullNumbers(ctx context.Context, repository string) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT number FROM pull_request WHERE repository=? COLLATE NOCASE AND state='open'`, repository)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var number int
		if err := rows.Scan(&number); err != nil {
			return nil, err
		}
		out[number] = true
	}
	return out, rows.Err()
}

// EnsureUnits readies a pull request's units for its review: the session
// scoper's scopes of its linked sessions (SessionScoper.EnsureScopes) and,
// when any has one, its units, and a run of the other scopers that are on,
// whose Linear reads mostly come from its cache. It never fails: what it
// cannot do it logs.
func (u *UnitScopers) EnsureUnits(ctx context.Context, repository string, sessions []Target) {
	settings, _, err := u.Registry.RepositorySettings(ctx, repository)
	if err != nil {
		return
	}
	scoped := false
	if u.Session != nil && slices.Contains(settings.Scopers(), repos.UnitScoperSession) {
		scoped = u.Session.EnsureScopes(ctx, repository, sessions)
	}
	err = u.run(ctx, repository, false, func(s unitState) []string {
		return s.on(func(name string) bool { return name != repos.UnitScoperSession || scoped })
	})
	if err != nil {
		u.logger().Warn("review units for a review not scoped", "repository", repository, "error", err)
	}
}

// RefreshScopers are the scopers the daemon runs every 15 minutes when they
// are on: sprints move on with time, features with the feature log, and
// issue units with the pull requests naming their issues.
var RefreshScopers = []string{WindowScoperName, FeatureScoperName, IssueScoperName, ProjectScoperName}

// Refresh runs the scopers of always that the repository turns on and, when
// changed (its settings changed, or the issue tracker connected), those turned on
// since the last such refresh, or before one, that have no units, the
// sprint scoper when the sprint length may have changed, and the session
// scoper when session scope may have turned on, so its unit calls are made;
// it removes the units of the scopers turned off. A repository with nothing
// to run costs three reads.
func (u *UnitScopers) Refresh(ctx context.Context, repository string, changed bool, always ...string) {
	err := u.run(ctx, repository, changed, func(s unitState) []string {
		return s.on(func(name string) bool {
			fresh := !s.has(name) && (!s.known || !slices.Contains(s.seen.scopers, name))
			resized := name == WindowScoperName && (!s.known || s.window != s.seen.window)
			scoping := name == SessionScoperName && s.scope && (!s.known || !s.seen.scope)
			return slices.Contains(always, name) || changed && (fresh || resized || scoping)
		})
	})
	if err != nil && ctx.Err() == nil {
		u.logger().Warn("review units not scoped", "repository", repository, "error", err)
	}
}

func (u *UnitScopers) logger() *slog.Logger {
	if u.Log != nil {
		return u.Log
	}
	return slog.Default()
}
