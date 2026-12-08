package codeintel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/locallink"
)

// prepareTimeout bounds adding one workspace: resolving the head, checking
// it out, and linking its dependencies.
const prepareTimeout = 10 * time.Minute

// dependencyDepth is how deep under the clone's working tree a dependency
// directory is looked for.
const dependencyDepth = 4

// dependencyNames are the directories of installed dependencies that a fresh
// checkout lacks, linked from the clone.
var dependencyNames = map[string]bool{"node_modules": true, ".venv": true, "venv": true}

// skippedDirs are never descended into when looking for dependencies.
var skippedDirs = map[string]bool{".git": true, "node_modules": true, ".venv": true, "venv": true, "target": true}

var headPattern = regexp.MustCompile(`^[0-9a-f]{4,64}$`)

// workspace is one review head checked out for the language servers: a
// detached worktree of the clone.
type workspace struct {
	key   string
	dir   string
	clone string
	head  string
	// ready is closed once preparation ends; reason then says why the
	// workspace cannot be used, when it cannot.
	ready  chan struct{}
	reason string
	// failedAt is when preparing failed; after retryFailed the next
	// request prepares the workspace again.
	failedAt time.Time
	// cloneTop is the clone's working tree, set once prepared.
	cloneTop string
	// deps are the repository paths of the dependency directories linked
	// from the clone, slash-separated.
	deps []string

	lastUsed time.Time
	evicted  bool
	langs    map[string]*language
}

// language is one server's state in a workspace.
type language struct {
	proc *process
	// crashed is when its server last stopped unasked; failed is set, with
	// the end of its stderr, once it has stopped twice within crashWindow.
	crashed time.Time
	failed  string
	// starting is set while the server is being started, outside the
	// manager's lock; it is closed once it is.
	starting chan struct{}
}

// failed reports a workspace whose preparation failed. The caller holds
// m.mu.
func (w *workspace) failed() bool { return w.prepared() && w.reason != "" }

func (w *workspace) prepared() bool {
	select {
	case <-w.ready:
		return true
	default:
		return false
	}
}

// workspaceKey names the workspace of a clone and head:
// <sha256(clone)[:12]>-<head[:12]>. Its directory adds a random suffix.
func workspaceKey(clone, head string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(clone)))
	return hex.EncodeToString(sum[:])[:12] + "-" + head[:min(len(head), 12)]
}

// prepare adds the worktree and makes it safe and complete for the servers.
func (m *Manager) prepare(w *workspace, repository string) {
	defer m.wg.Done()
	ctx, cancel := context.WithTimeout(m.life, prepareTimeout)
	defer cancel()
	reason := "code intelligence has stopped"
	select {
	case <-m.cleaned:
		reason = m.checkout(ctx, w, repository)
	case <-ctx.Done():
	}
	m.mu.Lock()
	w.reason = reason
	if reason != "" {
		w.failedAt = m.now()
	}
	evicted := w.evicted
	close(w.ready)
	m.mu.Unlock()
	if reason != "" {
		m.log.Info("code intelligence workspace unavailable", "dir", w.dir, "reason", reason)
	}
	if evicted {
		m.removeWorkspace(w)
	}
}

func (m *Manager) checkout(ctx context.Context, w *workspace, repository string) string {
	head, err := locallink.OpenHead(ctx, locallink.HeadRequest{Dir: w.clone, Repository: repository, Head: w.head})
	if err != nil {
		m.log.Warn("code intelligence cannot open the clone", "clone", w.clone, "err", err)
		return "the review's clone cannot be read"
	}
	if head.Code != "" {
		return head.Reason
	}
	defer func() { _ = head.Repo.Close() }()
	if _, err := os.Lstat(w.dir); err == nil {
		removeLeftover(w.dir)
	}
	if err := head.Repo.AddDetachedWorktree(ctx, w.dir, head.OID); err != nil {
		m.log.Warn("code intelligence cannot check out the head", "dir", w.dir, "err", err)
		removeLeftover(w.dir)
		return "the review's files cannot be checked out"
	}
	if err := makeSafe(w.dir); err != nil {
		m.log.Warn("code intelligence cannot remove configuration", "dir", w.dir, "err", err)
		removeLeftover(w.dir)
		return "the review's files cannot be prepared"
	}
	top := head.Repo.Dir()
	deps, err := linkDependencies(top, w.dir)
	if err != nil {
		m.log.Info("code intelligence linked some dependencies only", "dir", w.dir, "err", err)
	}
	m.mu.Lock()
	w.cloneTop, w.deps = top, deps
	m.mu.Unlock()
	return ""
}

// unsafeNames are files a server, or the tools it runs, reads configuration
// from that can name a program to run: rust-analyzer.toml (overrideCommand
// and the like), rustup's rust-toolchain files (a toolchain path), and
// rust-project.json (a sysroot whose rustc runs). Names are compared without
// case, for case-insensitive file systems; they are ASCII, so Unicode
// normalisation cannot spell them otherwise.
var unsafeNames = []string{
	"rust-analyzer.toml", ".rust-analyzer.toml",
	"rust-toolchain", "rust-toolchain.toml",
	"rust-project.json", ".rust-project.json",
}

// unsafeConfig reports a file in unsafeNames, or cargo's .cargo/config(.toml)
// (rustc, rustc-wrapper and the like). The person's own configuration
// outside the worktree still applies.
func unsafeConfig(rel string) bool {
	rel = filepath.ToSlash(rel)
	base := path.Base(rel)
	for _, name := range unsafeNames {
		if strings.EqualFold(base, name) {
			return true
		}
	}
	if strings.EqualFold(base, "config") || strings.EqualFold(base, "config.toml") {
		return strings.EqualFold(path.Base(path.Dir(rel)), ".cargo")
	}
	return false
}

// makeSafe readies a fresh checkout for the servers. It deletes every link
// that leads outside the worktree (a pull request can commit a link to any
// path on this machine), every .cargo entry that is not a real directory,
// and every unsafeConfig file. It runs before any server starts and before
// the dependency links are made.
func makeSafe(dir string) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	var removeErr error
	remove := func(p string) {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			removeErr = errors.Join(removeErr, err)
		}
	}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 && escapes(dir, root, p) {
			remove(p)
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		// A real .cargo directory is walked into; anything else of that
		// name (a link, even to a directory inside, or a file) goes.
		if strings.EqualFold(d.Name(), ".cargo") || unsafeConfig(rel) {
			remove(p)
		}
		return nil
	})
	return errors.Join(err, removeErr)
}

// escapes reports whether the link at p leads outside the worktree dir
// (root with links resolved): where it resolves to, or, for a link that
// leads nowhere, where its text points.
func escapes(dir, root, p string) bool {
	if target, err := filepath.EvalSymlinks(p); err == nil {
		_, inside := within(root, target)
		return !inside
	}
	link, err := os.Readlink(p)
	if err != nil {
		return true
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(filepath.Dir(p), link)
	}
	link = filepath.Clean(link)
	_, inDir := within(dir, link)
	_, inRoot := within(root, link)
	return !inDir && !inRoot
}

// linkDependencies links each dependency directory of the clone's working
// tree, up to dependencyDepth deep, into the worktree where the worktree has
// its parent directory and no entry of that name. It returns the linked
// repository paths.
func linkDependencies(clone, worktree string) ([]string, error) {
	var linked []string
	var errs error
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		entries, err := os.ReadDir(filepath.Join(clone, filepath.FromSlash(rel)))
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			child := path.Join(rel, name)
			if dependencyNames[name] {
				source := filepath.Join(clone, filepath.FromSlash(child))
				if info, err := os.Stat(source); err != nil || !info.IsDir() {
					continue
				}
				target := filepath.Join(worktree, filepath.FromSlash(child))
				if _, err := os.Lstat(target); err == nil {
					continue
				}
				if err := os.Symlink(source, target); err != nil {
					errs = errors.Join(errs, err)
					continue
				}
				linked = append(linked, child)
				continue
			}
			if !entry.IsDir() || skippedDirs[name] || depth >= dependencyDepth {
				continue
			}
			// Only a directory the worktree has too can hold a link.
			if info, err := os.Lstat(filepath.Join(worktree, filepath.FromSlash(child))); err != nil || !info.IsDir() {
				continue
			}
			walk(child, depth+1)
		}
	}
	walk("", 1)
	return linked, errs
}

// removeWorkspace takes an evicted workspace's worktree away, once its
// servers are stopped: its dependency links first, so nothing follows them,
// then the worktree with git, or by hand when git cannot.
func (m *Manager) removeWorkspace(w *workspace) {
	m.mu.Lock()
	top, deps := w.cloneTop, w.deps
	m.mu.Unlock()
	for _, dep := range deps {
		target := filepath.Join(w.dir, filepath.FromSlash(dep))
		if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(target)
		}
	}
	if top != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if repo, err := gitlocal.Open(ctx, top, gitlocal.Options{}); err == nil {
			err = repo.RemoveWorktree(ctx, w.dir)
			_ = repo.Close()
			if err == nil {
				return
			}
			m.log.Info("code intelligence cannot remove a worktree with git", "dir", w.dir, "err", err)
		}
	}
	removeLeftover(w.dir)
}

// removeLeftover removes a worktree directory and the clone's record of it,
// without git: the record is only removed when it names this directory back.
func removeLeftover(dir string) {
	if data, err := os.ReadFile(filepath.Join(dir, ".git")); err == nil {
		if gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: "); ok {
			gitdir = filepath.Clean(gitdir)
			back, err := os.ReadFile(filepath.Join(gitdir, "gitdir"))
			if err == nil && filepath.Base(filepath.Dir(gitdir)) == "worktrees" && sameFile(strings.TrimSpace(string(back)), filepath.Join(dir, ".git")) {
				_ = os.RemoveAll(gitdir)
			}
		}
	}
	_ = os.RemoveAll(dir)
}

// cleanLeftovers removes the workspaces an earlier daemon left behind.
func cleanLeftovers(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			removeLeftover(filepath.Join(root, entry.Name()))
		}
	}
}

// sameFile reports whether two paths name the same existing file, whatever
// links lead to them.
func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}
