package decisionlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// UnitRunner scopes one repository's review units and saves them;
// *SessionScoper and *LinearScoper are ones.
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
}

// enabled is the scopers the repository's settings turn on.
func (u *UnitScopers) enabled(ctx context.Context, repository string) ([]string, error) {
	settings, _, err := u.Registry.RepositorySettings(ctx, repository)
	if err != nil {
		return nil, err
	}
	return settings.Scopers(), nil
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

// Run runs every scoper the repository turns on, then removes the units of
// the ones it turned off. A Linear scoper while Linear is not connected is
// skipped; a scoper that fails otherwise, such as on a failed Linear
// request, keeps its units as they are, and the others still run.
func (u *UnitScopers) Run(ctx context.Context, repository string) error {
	names, err := u.enabled(ctx, repository)
	if err != nil {
		return err
	}
	return u.run(ctx, repository, names, names)
}

// RunScoper runs the scoper name of Others alone, whatever the repository's
// settings turn on, and removes no units.
func (u *UnitScopers) RunScoper(ctx context.Context, repository, name string) error {
	runner := u.Others[name]
	if runner == nil {
		return fmt.Errorf("no review unit scoper %q", name)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return runner.Run(ctx, repository)
}

// run runs the scopers names, then removes the units of the scopers a
// repository can turn on that are not in enabled.
func (u *UnitScopers) run(ctx context.Context, repository string, names, enabled []string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	var errs []error
	for _, name := range names {
		runner := u.runner(name)
		if runner == nil {
			continue
		}
		// Connecting Linear runs its scopers (the daemon's Refresh).
		if err := runner.Run(ctx, repository); err != nil && !errors.Is(err, linear.ErrNotConnected) {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	removed := false
	for _, other := range repos.UnitScopers {
		if slices.Contains(enabled, other) {
			continue
		}
		live, err := u.Units.Units(ctx, repository, other)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		if len(live) == 0 {
			continue
		}
		if _, err := u.Units.ReplaceUnits(ctx, repository, other, nil); err != nil {
			return errors.Join(append(errs, err)...)
		}
		removed = true
	}
	if removed {
		_ = u.Store.changed(nil)
	}
	return errors.Join(errs...)
}

// EnsureUnits readies a pull request's units for its review: the session
// scoper's EnsureUnits when it is on, and a run of the other scopers that
// are, whose Linear reads mostly come from its cache. It never fails: what
// it cannot do it logs.
func (u *UnitScopers) EnsureUnits(ctx context.Context, repository string, sessions []Target) {
	names, err := u.enabled(ctx, repository)
	if err != nil {
		return
	}
	others := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == repos.UnitScoperSession })
	if len(others) < len(names) && u.Session != nil {
		u.Session.EnsureUnits(ctx, repository, sessions)
	}
	if len(others) == 0 {
		return
	}
	if err := u.run(ctx, repository, others, names); err != nil {
		u.logger().Warn("review units for a review not scoped", "repository", repository, "error", err)
	}
}

// Refresh runs, of the scopers a repository turns on, the time-window and
// feature scopers always and any other that has no units yet, as after it
// was turned on or Linear connected, and removes the units of the ones it
// turned off. A repository whose other scopers all have units, and that
// has no turned-off scoper's units, costs one read.
func (u *UnitScopers) Refresh(ctx context.Context, repository string) {
	names, err := u.enabled(ctx, repository)
	if err != nil {
		return
	}
	units, err := u.Units.Units(ctx, repository, "")
	if err != nil {
		return
	}
	has := func(name string) bool {
		return slices.ContainsFunc(units, func(x reviewgroups.Unit) bool { return x.Scoper == name })
	}
	off := slices.ContainsFunc(units, func(x reviewgroups.Unit) bool {
		return !slices.Contains(names, x.Scoper) && slices.Contains(repos.UnitScopers, x.Scoper)
	})
	// A time window moves on with time, and features with the feature log,
	// so their scopers always run.
	due := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return name != WindowScoperName && name != FeatureScoperName && has(name)
	})
	if len(due) == 0 && !off {
		return
	}
	if err := u.run(ctx, repository, due, names); err != nil && ctx.Err() == nil {
		u.logger().Warn("review units not scoped", "repository", repository, "error", err)
	}
}

func (u *UnitScopers) logger() *slog.Logger {
	if u.Log != nil {
		return u.Log
	}
	return slog.Default()
}
