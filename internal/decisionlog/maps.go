package decisionlog

import (
	"context"
	"slices"
	"sync"

	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/maps"
)

// MapLayout is a repository's packages and files at a commit of its clone.
// MapLayouts shares it between readers: its slices are read-only.
type MapLayout struct {
	Commit string
	maps.Layout
}

// MapLayouts keeps each repository's last layout, counted again only when
// the commit it is read at moved. The feature worker and the Timeline share
// one; a nil MapLayouts keeps none. Each repository is read under its own
// lock, so one repository's count holds up no other.
type MapLayouts struct {
	mu    sync.Mutex
	repos map[string]*repoLayout
}

type repoLayout struct {
	mu   sync.Mutex
	last MapLayout
}

// Read is the layout of the repository's clone in dir at its default
// branch (refs/remotes/<remote>/HEAD), or at its HEAD when the clone does
// not record one, so switching branches changes no area's inputs.
func (l *MapLayouts) Read(ctx context.Context, dir, repository string) (MapLayout, error) {
	if l == nil {
		return readMapLayout(ctx, dir, repository, MapLayout{})
	}
	l.mu.Lock()
	entry := l.repos[repository]
	if entry == nil {
		if l.repos == nil {
			l.repos = map[string]*repoLayout{}
		}
		entry = &repoLayout{}
		l.repos[repository] = entry
	}
	l.mu.Unlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	layout, err := readMapLayout(ctx, dir, repository, entry.last)
	if err == nil {
		entry.last = layout
	}
	return layout, err
}

// readMapLayout reads the layout; it answers known when that was read at
// the same commit.
func readMapLayout(ctx context.Context, dir, repository string, known MapLayout) (MapLayout, error) {
	clone, remote, err := openClone(ctx, dir, repository)
	if err != nil {
		return MapLayout{}, err
	}
	defer func() { _ = clone.Close() }()
	commit, err := clone.DefaultBranchCommit(ctx, remote)
	if err == nil && commit == "" {
		commit, err = clone.HeadCommit(ctx)
	}
	if err != nil || commit == "" {
		return MapLayout{Commit: commit, Layout: maps.NewLayout(nil)}, err
	}
	if known.Commit == commit {
		return known, nil
	}
	lines, err := clone.LineCounts(ctx, commit)
	if err != nil {
		return MapLayout{}, err
	}
	return MapLayout{Commit: commit, Layout: maps.NewLayout(lines)}, nil
}

// availableClone is the path of the repository's first available clone,
// "" when it has none.
func availableClone(r repos.Repository) string {
	i := slices.IndexFunc(r.Clones, func(c repos.Clone) bool { return c.Available })
	if i < 0 {
		return ""
	}
	return r.Clones[i].Path
}

// orEmpty is list, or an empty one for nil, so the API never answers null.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
