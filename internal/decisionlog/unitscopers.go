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

// UnitScopers runs the review unit scoper each repository's settings pick
// (repos.Settings.UnitScoper; README.md, "Picking the scoper"). A
// repository's units are the picked scoper's: once it ran, the units of the
// other scopers a repository can pick are removed, so picking one again
// brings its units back under their IDs. It is the scheduler's UnitsWorker.
type UnitScopers struct {
	Registry Registry
	Store    *Store
	Units    *reviewgroups.Store
	Session  *SessionScoper
	// Others are the other scopers a repository can pick, by name; one
	// that is not here leaves the repository's units as they are.
	Others map[string]UnitRunner
	Log    *slog.Logger

	mu sync.Mutex
}

// picked is the scoper the repository's settings pick.
func (u *UnitScopers) picked(ctx context.Context, repository string) (string, UnitRunner, error) {
	settings, _, err := u.Registry.RepositorySettings(ctx, repository)
	if err != nil {
		return "", nil, err
	}
	name := settings.Scoper()
	if name == repos.UnitScoperSession {
		return name, u.Session, nil
	}
	return name, u.Others[name], nil
}

// Run scopes the repository's units with the picked scoper, then removes the
// other pickable scopers' units. A Linear scoper while Linear is not
// connected gives way to the session scoper; any other failure, such as a
// Linear request that failed, leaves every unit as it is.
func (u *UnitScopers) Run(ctx context.Context, repository string) error {
	name, runner, err := u.picked(ctx, repository)
	if err != nil || runner == nil {
		return err
	}
	return u.run(ctx, repository, name, runner)
}

// RunScoper runs the scoper name of Others as Run runs the picked one,
// whatever the repository's settings pick.
func (u *UnitScopers) RunScoper(ctx context.Context, repository, name string) error {
	runner := u.Others[name]
	if runner == nil {
		return fmt.Errorf("no review unit scoper %q", name)
	}
	return u.run(ctx, repository, name, runner)
}

func (u *UnitScopers) run(ctx context.Context, repository, name string, runner UnitRunner) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	err := runner.Run(ctx, repository)
	// Until Linear is connected the session scoper keeps the units current;
	// connecting runs the picked scoper again (the daemon's Refresh).
	if errors.Is(err, linear.ErrNotConnected) && u.Session != nil {
		name, err = repos.UnitScoperSession, u.Session.Run(ctx, repository)
	}
	if err != nil {
		return err
	}
	removed := false
	for _, other := range repos.UnitScopers {
		if other == name {
			continue
		}
		live, err := u.Units.Units(ctx, repository, other)
		if err != nil {
			return err
		}
		if len(live) == 0 {
			continue
		}
		if _, err := u.Units.ReplaceUnits(ctx, repository, other, nil); err != nil {
			return err
		}
		removed = true
	}
	if removed {
		_ = u.Store.changed(nil)
	}
	return nil
}

// EnsureUnits readies a pull request's units for its review: the session
// scoper's EnsureUnits when it is picked, else a run of the picked scoper,
// which reads Linear's recent answers from its cache. It never fails: what it
// cannot do it logs.
func (u *UnitScopers) EnsureUnits(ctx context.Context, repository string, sessions []Target) {
	name, runner, err := u.picked(ctx, repository)
	switch {
	case err != nil || runner == nil:
	case name == repos.UnitScoperSession:
		u.Session.EnsureUnits(ctx, repository, sessions)
	default:
		if err := u.Run(ctx, repository); err != nil {
			u.logger().Warn("review units for a review not scoped", "repository", repository, "scoper", name, "error", err)
		}
	}
}

// Refresh runs the picked scoper for a repository whose units are not all
// its own, or that has none of it, as after its setting changed, and the
// time-window scoper always. A repository on the session scoper with only
// its units costs one read.
func (u *UnitScopers) Refresh(ctx context.Context, repository string) {
	name, runner, err := u.picked(ctx, repository)
	if err != nil || runner == nil {
		return
	}
	units, err := u.Units.Units(ctx, repository, "")
	if err != nil {
		return
	}
	own := slices.ContainsFunc(units, func(x reviewgroups.Unit) bool { return x.Scoper == name })
	others := slices.ContainsFunc(units, func(x reviewgroups.Unit) bool {
		return x.Scoper != name && slices.Contains(repos.UnitScopers, x.Scoper)
	})
	// A time window moves on with time, and features with the feature log,
	// so their scopers always run.
	if !others && (own || name == repos.UnitScoperSession) && name != WindowScoperName && name != FeatureScoperName {
		return
	}
	if err := u.Run(ctx, repository); err != nil && ctx.Err() == nil {
		u.logger().Warn("review units not scoped", "repository", repository, "scoper", name, "error", err)
	}
}

func (u *UnitScopers) logger() *slog.Logger {
	if u.Log != nil {
		return u.Log
	}
	return slog.Default()
}
