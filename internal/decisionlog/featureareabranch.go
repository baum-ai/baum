package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/repos"
)

// The area map viewed from a branch (README.md, "Areas"). The map is one
// set of plain paths; the branch viewed only decides which of them exist.
// The default branch's files are the clone's layout, with those of pull
// requests merged since the clone last fetched it. Another branch's are its
// head commit's tree, read as how it differs from the default branch's: a
// pull request's head the clone fetched (refs/baum/pull), or a local
// branch. No checkout.

// AreaBranch is a branch the map can be viewed from: one with an open pull
// request, by its number and title (a fork's, named "<branch> (#N)", Fork),
// or a recent local branch of the clone without one that has commits the
// default branch lacks.
type AreaBranch struct {
	Name  string `json:"name"`
	Pull  int    `json:"pull,omitempty"`
	Title string `json:"title,omitempty"`
	Fork  bool   `json:"fork,omitempty"`
}

// AreaPath is a path that the branch viewed lacks, with the branches that
// hold it: the default branch, else those with an open pull request and
// the recent local ones. None holds a path only a branch closed unmerged
// had, or code gone from them all.
type AreaPath struct {
	Path     string   `json:"path"`
	Branches []string `json:"branches"`
}

// Local branches the picker offers: committed to in the last
// AreaBranchRecent, at most AreaBranchLocal of them, newest first.
const (
	AreaBranchRecent = 30 * 24 * time.Hour
	AreaBranchLocal  = 20
)

// areaMergedSince bounds the merged pull requests whose files count as on
// the default branch before the clone fetched their merge.
const areaMergedSince = 30 * 24 * time.Hour

// mainTree is the default branch's tree at a commit: how many files are at
// or under each path.
type mainTree struct {
	// ref is the commit the clone names the default branch at, commit the
	// one its layout was read at.
	ref, commit string
	count       map[string]int
}

// branchTree is a branch's files as they differ from the default branch's:
// those it adds, and how many of the default branch's files at or under
// each path it lacks. A pull request whose head the clone lacks is the
// default branch's files and those its stored file lists name, deletions
// unknown.
type branchTree struct {
	adds  func(string) bool
	lacks map[string]int
}

func (b branchTree) has(main *mainTree, p string) bool {
	return b.adds(p) || main.count[p] > b.lacks[p]
}

// openBranch is a branch the map can be viewed from and its tree.
type openBranch struct {
	AreaBranch
	tree branchTree
}

// branchTrees keeps, per repository, the default branch's tree at its last
// commit and each branch head's difference from it, which a commit's
// immutability makes safe to keep; each is read once, by its own lock.
type branchTrees struct {
	mu    sync.Mutex
	repos map[string]*repoTrees
}

type repoTrees struct {
	main  *mainTree
	diffs map[string]*treeDiff
}

type treeDiff struct {
	once sync.Once
	tree branchTree
	err  error
}

// mainTree is the repository's default branch tree at commit, read from the
// layout when the commit moved.
func (t *Timeline) mainTree(ctx context.Context, repository, dir, commit string) (*mainTree, error) {
	t.branchTrees.mu.Lock()
	if t.branchTrees.repos == nil {
		t.branchTrees.repos = map[string]*repoTrees{}
	}
	r := t.branchTrees.repos[repository]
	if r != nil && r.main.ref == commit {
		t.branchTrees.mu.Unlock()
		return r.main, nil
	}
	t.branchTrees.mu.Unlock()
	layout, err := t.Layouts.Read(ctx, dir, repository)
	if err != nil || len(layout.Files) == 0 {
		return nil, err
	}
	m := &mainTree{ref: commit, commit: layout.Commit, count: map[string]int{}}
	for _, f := range layout.Files {
		for p := f.Path; p != "." && p != ""; p = path.Dir(p) {
			m.count[p]++
		}
	}
	t.branchTrees.mu.Lock()
	t.branchTrees.repos[repository] = &repoTrees{main: m, diffs: map[string]*treeDiff{}}
	t.branchTrees.mu.Unlock()
	return m, nil
}

// headTree is how a branch head differs from the default branch's tree.
func (t *Timeline) headTree(ctx context.Context, repository string, clone *gitlocal.Repo, main *mainTree, head string) (branchTree, error) {
	t.branchTrees.mu.Lock()
	r := t.branchTrees.repos[repository]
	if r == nil || r.main != main {
		r = &repoTrees{main: main, diffs: map[string]*treeDiff{}}
		t.branchTrees.repos[repository] = r
	}
	d := r.diffs[head]
	if d == nil {
		d = &treeDiff{}
		r.diffs[head] = d
	}
	t.branchTrees.mu.Unlock()
	d.once.Do(func() {
		added, deleted, err := clone.TreeDiff(ctx, main.commit, head)
		if err != nil {
			d.err = err
			return
		}
		d.tree = branchTree{adds: areas.Tree(added), lacks: map[string]int{}}
		for _, f := range deleted {
			if main.count[f] == 0 {
				// Empty and binary files are not in the layout.
				continue
			}
			for p := f; p != "." && p != ""; p = path.Dir(p) {
				d.tree.lacks[p]++
			}
		}
	})
	if d.err != nil {
		// Not kept: the next read tries again.
		t.branchTrees.mu.Lock()
		delete(r.diffs, head)
		t.branchTrees.mu.Unlock()
	}
	return d.tree, d.err
}

// branchView is a repository's branches as an areas read sees them: the
// default branch's name, the branch viewed ("" for the default branch, or
// a branch it does not know) and the others to pick from, which paths
// exist on the branch viewed (has, nil while the default branch's tree is
// not known), and which branches hold a path it lacks (where).
type branchView struct {
	main     string
	viewed   string
	branches []AreaBranch
	has      func(string) bool
	where    func(string) []string
}

// branchView reads the repository's branches and the tree of the branch
// viewed. A clone that cannot be read leaves the trees unknown, not the
// read failed.
func (t *Timeline) branchView(ctx context.Context, repository, branch string) (branchView, error) {
	v := branchView{main: "main", branches: []AreaBranch{}}
	err := t.Store.db.QueryRowContext(ctx, `SELECT default_branch FROM pull_request WHERE repository=? AND default_branch != ''
ORDER BY updated_at DESC LIMIT 1`, repository).Scan(&v.main)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	pulls, err := t.Store.openPulls(ctx, repository)
	if err != nil {
		return v, err
	}
	dir := ""
	if list, err := t.Registry.Repositories(ctx); err == nil {
		if i := slices.IndexFunc(list, func(r repos.Repository) bool { return strings.EqualFold(r.Repository, repository) }); i >= 0 {
			dir = availableClone(list[i])
		}
	}
	var clone *gitlocal.Repo
	var main *mainTree
	if dir != "" {
		var remote string
		if clone, remote, err = openClone(ctx, dir, repository); err == nil {
			defer func() { _ = clone.Close() }()
			if name, err := clone.DefaultBranchName(ctx, remote); err == nil && name != "" {
				v.main = name
			}
			commit, err := clone.DefaultBranchCommit(ctx, remote)
			if err == nil && commit == "" {
				commit, err = clone.HeadCommit(ctx)
			}
			if err == nil {
				main, err = t.mainTree(ctx, repository, dir, commit)
			}
			if err != nil {
				slog.Warn("areas: the default branch's tree not read", "repository", repository, "error", err)
			}
		}
	}
	pulls = slices.DeleteFunc(pulls, func(p openPull) bool { return p.Name == v.main && !p.Fork })
	for _, p := range pulls {
		v.branches = append(v.branches, p.AreaBranch)
	}
	if main == nil {
		return v, nil
	}
	heads := make([]string, len(pulls))
	for i, p := range pulls {
		heads[i] = p.head
	}
	fetched, err := clone.HasCommits(ctx, heads)
	if err != nil {
		slog.Warn("areas: pull request heads not checked", "repository", repository, "error", err)
	}
	var open []openBranch
	for _, p := range pulls {
		open = append(open, openBranch{AreaBranch: p.AreaBranch, tree: t.pullTree(ctx, repository, clone, main, p, fetched[p.head])})
	}
	if local, err := clone.LocalBranches(ctx, main.commit); err == nil {
		recent, listed := t.Store.now().Add(-AreaBranchRecent), 0
		for _, b := range local {
			taken := b.Name == v.main || slices.ContainsFunc(v.branches, func(o AreaBranch) bool { return o.Name == b.Name })
			if taken || b.Committed.Before(recent) {
				continue
			}
			if listed == AreaBranchLocal {
				break
			}
			listed++
			tree, err := t.headTree(ctx, repository, clone, main, b.Commit)
			if err != nil {
				slog.Warn("areas: a local branch's tree not read", "repository", repository, "branch", b.Name, "error", err)
				continue
			}
			v.branches = append(v.branches, AreaBranch{Name: b.Name})
			open = append(open, openBranch{AreaBranch: AreaBranch{Name: b.Name}, tree: tree})
		}
	}
	merged, err := t.mergedSince(ctx, repository, clone)
	if err != nil {
		return v, err
	}
	onMain := func(p string) bool { return main.count[p] > 0 || merged(p) }
	v.has = onMain
	if i := slices.IndexFunc(open, func(o openBranch) bool { return o.Name == branch }); i >= 0 {
		v.viewed = branch
		tree := open[i].tree
		v.has = func(p string) bool { return tree.has(main, p) }
	}
	// A path the branch viewed lacks: on the default branch, or added by
	// other branches.
	v.where = func(p string) []string {
		if v.viewed != "" && onMain(p) {
			return []string{v.main}
		}
		held := []string{}
		for _, o := range open {
			if o.Name != v.viewed && o.tree.adds(p) {
				held = append(held, o.Name)
			}
		}
		return held
	}
	return v, nil
}

// pullTree is the tree of an open pull request's branch: its head's, when
// the clone fetched it (fetched), else the default branch's with the files
// its stored file lists name, which say nothing of deletions.
func (t *Timeline) pullTree(ctx context.Context, repository string, clone *gitlocal.Repo, main *mainTree, p openPull, fetched bool) branchTree {
	if fetched {
		if tree, err := t.headTree(ctx, repository, clone, main, p.head); err == nil {
			return tree
		}
	}
	return branchTree{adds: areas.Tree(p.paths)}
}

// openPull is an open pull request as a branch: its head and the paths
// its file lists name.
type openPull struct {
	AreaBranch
	head  string
	paths []string
}

// openPulls are the repository's open pull requests, newest first, one per
// branch; a fork's is its own, "<branch> (#N)".
func (s *Store) openPulls(ctx context.Context, repository string) ([]openPull, error) {
	type row struct {
		openPull
		raw string
	}
	rows, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		return r, rows.Scan(&r.Pull, &r.Title, &r.Name, &r.Fork, &r.head, &r.raw)
	})(s.db.QueryContext(ctx, `SELECT number, title, head_ref, cross_repository, head_sha, COALESCE(paths_json, '[]') FROM pull_request
WHERE repository=? AND state='open' AND merged_at IS NULL AND head_ref != '' ORDER BY number DESC`, repository))
	if err != nil {
		return nil, err
	}
	var open []openPull
	for _, r := range rows {
		if r.Fork {
			r.Name = fmt.Sprintf("%s (#%d)", r.Name, r.Pull)
		}
		if slices.ContainsFunc(open, func(o openPull) bool { return o.Name == r.Name }) {
			continue
		}
		_ = json.Unmarshal([]byte(r.raw), &r.paths)
		open = append(open, r.openPull)
	}
	return open, nil
}

// mergedSince is which paths pull requests merged lately name whose merge
// the clone has not fetched yet: on the default branch, though its layout
// does not hold them yet.
func (t *Timeline) mergedSince(ctx context.Context, repository string, clone *gitlocal.Repo) (func(string) bool, error) {
	type merged struct {
		sha   string
		paths string
	}
	list, err := collect(func(rows *sql.Rows) (merged, error) {
		var m merged
		return m, rows.Scan(&m.sha, &m.paths)
	})(t.Store.db.QueryContext(ctx, `SELECT merge_commit_sha, COALESCE(paths_json, '[]') FROM pull_request
WHERE repository=? AND merged_at >= ? AND merge_commit_sha != ''`, repository, t.Store.now().Add(-areaMergedSince).UnixMilli()))
	if err != nil || len(list) == 0 {
		return func(string) bool { return false }, err
	}
	shas := make([]string, len(list))
	for i, m := range list {
		shas[i] = m.sha
	}
	present, err := clone.HasCommits(ctx, shas)
	if err != nil {
		slog.Warn("areas: merged pull requests not checked", "repository", repository, "error", err)
	}
	var files []string
	for _, m := range list {
		if !present[m.sha] {
			var paths []string
			_ = json.Unmarshal([]byte(m.paths), &paths)
			files = append(files, paths...)
		}
	}
	return areas.Tree(files), nil
}

// areasView is the repository's areas viewed from the branch: the code
// the branch lacks that other branches hold apart, and each area's paths
// it lacks with the branches holding them.
func (t *Timeline) areasView(ctx context.Context, repository, branch string) (AreasView, error) {
	v, err := t.branchView(ctx, repository, branch)
	if err != nil {
		return AreasView{}, err
	}
	var elsewhere func(string) bool
	if v.has != nil {
		elsewhere = func(p string) bool { return len(v.where(p)) > 0 }
	}
	view, err := t.Store.AreasView(ctx, repository, v.has, elsewhere)
	if err != nil {
		return view, err
	}
	view.DefaultBranch, view.Branch, view.Branches = v.main, v.viewed, v.branches
	for i := range view.Areas {
		a := &view.Areas[i]
		a.Elsewhere = []AreaPath{}
		for _, p := range a.Paths {
			if v.has != nil && !v.has(p) {
				a.Elsewhere = append(a.Elsewhere, AreaPath{Path: p, Branches: v.where(p)})
			}
		}
	}
	return view, nil
}
