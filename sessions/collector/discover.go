package collector

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/baum-ai/baum/sessions/collector/antigravity"
	"github.com/baum-ai/baum/sessions/collector/claudecode"
	"github.com/baum-ai/baum/sessions/collector/codex"
	"github.com/baum-ai/baum/sessions/collector/cursor"
	"github.com/baum-ai/baum/sessions/collector/model"
	"github.com/baum-ai/baum/sessions/collector/opencode"
)

// Session and SessionFile are the shared discovery result shape.
type (
	Session     = model.Session
	SessionFile = model.SessionFile
	ScanReport  = model.ScanReport
	SkippedFile = model.SkippedFile
)

type FindOptions struct {
	// ClaudeProjectsDir overrides the Claude Code session stores with one
	// directory. The default is the projects folder of every Claude Code
	// configuration directory baum knows (agentdirs.Claude): ~/.claude,
	// CLAUDE_CONFIG_DIR and the recorded ones.
	ClaudeProjectsDir string
	// CodexSessionsDir overrides the Codex session stores with one
	// directory. The default is the sessions folder of every Codex home baum
	// knows (agentdirs.Codex): ~/.codex, CODEX_HOME and the recorded ones.
	// The archived_sessions folder beside each is read too.
	CodexSessionsDir string
	// CursorStorePaths overrides Cursor state store discovery. Each entry is
	// either a state.vscdb file or a directory searched for one; empty means
	// the default global Cursor store.
	CursorStorePaths []string
	// OpenCodeStorePaths overrides OpenCode store discovery. Each entry is
	// either an OpenCode database file or a directory searched for one; empty
	// means the stores in OpenCode's data directory.
	OpenCodeStorePaths []string
	// AntigravityStorePaths overrides Antigravity store discovery. Each entry
	// is a conversation_summaries.db file, an app data directory
	// (~/.gemini/antigravity, ~/.gemini/antigravity-cli, ~/.gemini/antigravity-ide),
	// or a parent directory holding them; empty means the default ~/.gemini stores.
	AntigravityStorePaths []string
	// PreviousPaths are directories the repository previously lived at.
	PreviousPaths []string
	// CheckoutParents are directories holding checkouts of the repository,
	// each in a directory of its own and each gone once its work ended, whose
	// sessions started at the top of their checkout: baum's fixes
	// (fixdir.ForClone). A session recorded in one belongs to the repository,
	// in the checkout its working directory names.
	CheckoutParents []string
	// Worktrees are the clone's working trees, the main one first, as
	// gitlocal.Worktrees lists them. A session recorded in any of them belongs
	// to the repository, whichever of them dir is in. Empty means only the
	// checkout containing dir, and the worktrees git remembers inside it.
	Worktrees []string
	// ClaudeHeads, when set, remembers each Claude Code transcript's head
	// between calls, so an unchanged transcript is not opened again.
	ClaudeHeads *claudecode.HeadCache
	// CodexCache remembers each Codex rollout's first record between calls and,
	// within one of its passes, the scan of the store. Nil uses codex.Shared,
	// the process-wide cache.
	CodexCache *codex.Cache
	// Since skips Claude Code transcripts and Cursor and OpenCode
	// conversations last modified before it without opening them. Zero keeps every session.
	Since time.Time
	// ExcludeNestedClones drops sessions that ran in an independent clone
	// nested inside one of the roots: they belong to that clone's own
	// repository. Uploads set it, so a session is sent to one repository only.
	ExcludeNestedClones bool
}

// FindSessions returns the local Claude Code, Codex, Cursor and OpenCode sessions relevant to
// the git repository containing dir, ordered by modification time: those whose
// recorded working directory is the checkout containing dir, one of
// opts.Worktrees, opts.PreviousPaths or opts.CheckoutParents, or a directory
// inside one of them. The
// report names every session file discovery had to drop.
func FindSessions(dir string, opts FindOptions) ([]Session, ScanReport, error) {
	var report ScanReport
	root, err := RepoRoot(dir)
	if err != nil {
		return nil, report, err
	}
	// The main worktree leads, so a session is placed in the same checkout
	// whichever worktree discovery runs from.
	var roots []string
	add := func(path string) {
		if !slices.ContainsFunc(roots, func(r string) bool { return model.SameText(r, path, model.FoldCase) }) {
			roots = append(roots, path)
		}
	}
	for _, worktree := range opts.Worktrees {
		if filepath.IsAbs(worktree) {
			add(filepath.Clean(worktree))
		}
	}
	add(root)
	for _, prev := range opts.PreviousPaths {
		abs, err := filepath.Abs(prev)
		if err != nil {
			return nil, report, fmt.Errorf("previous path %q: %w", prev, err)
		}
		add(abs)
	}
	var parents []string
	for _, parent := range opts.CheckoutParents {
		abs, err := filepath.Abs(parent)
		if err != nil {
			return nil, report, fmt.Errorf("checkout parent %q: %w", parent, err)
		}
		add(abs)
		parents = append(parents, abs)
	}
	claudeDirs, err := claudeProjectsDirs(opts.ClaudeProjectsDir, nil)
	if err != nil {
		return nil, report, err
	}
	codexDirs, err := codexSessionsDirs(opts.CodexSessionsDir, nil)
	if err != nil {
		return nil, report, err
	}

	var sessions []model.Session
	var claudeReport model.ScanReport
	for _, claudeDir := range claudeDirs {
		found, foundReport, err := claudecode.FindSessionsCached(claudeDir, roots, opts.Since, opts.ClaudeHeads)
		if err != nil {
			return nil, report, err
		}
		sessions = append(sessions, found...)
		claudeReport.Merge(foundReport)
	}
	codexCache := opts.CodexCache
	if codexCache == nil {
		codexCache = codex.Shared
	}
	var codexReport model.ScanReport
	for _, codexDir := range codexDirs {
		found, foundReport, err := codex.FindSessionsCached(codexDir, roots, codexCache)
		if err != nil {
			return nil, report, err
		}
		sessions = append(sessions, found...)
		codexReport.Merge(foundReport)
	}
	cursorSessions, cursorReport, err := cursor.FindSessionsSince(opts.CursorStorePaths, roots, opts.Since)
	if err != nil {
		return nil, report, err
	}
	sessions = append(sessions, cursorSessions...)
	openCodeSessions, openCodeReport, err := opencode.FindSessionsSince(opts.OpenCodeStorePaths, roots, opts.Since)
	if err != nil {
		return nil, report, err
	}
	sessions = append(sessions, openCodeSessions...)
	antigravitySessions, antigravityReport, err := antigravity.FindSessionsSince(opts.AntigravityStorePaths, roots, opts.Since)
	if err != nil {
		return nil, report, err
	}
	sessions = append(sessions, antigravitySessions...)
	report.Merge(claudeReport)
	report.Merge(codexReport)
	report.Merge(cursorReport)
	report.Merge(openCodeReport)
	report.Merge(antigravityReport)

	worktrees := slices.Clone(opts.Worktrees)
	for _, root := range roots {
		worktrees = append(worktrees, rememberedWorktrees(root)...)
	}
	kept := sessions[:0]
	for _, session := range sessions {
		repoRoot, worktreeRoot := sessionRoots(session.WorkingDir, roots, worktrees)
		if parent := deepestContaining(parents, session.WorkingDir); parent != "" && filepath.Clean(session.WorkingDir) != parent {
			repoRoot, worktreeRoot = parent, filepath.Clean(session.WorkingDir)
		}
		if opts.ExcludeNestedClones && inNestedClone(session.WorkingDir, worktreeRoot) {
			continue
		}
		session.RepoRoot, session.WorktreeRoot = repoRoot, worktreeRoot
		kept = append(kept, session)
	}
	sessions = kept
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].ModifiedAt.Equal(sessions[j].ModifiedAt) {
			return sessions[i].ModifiedAt.Before(sessions[j].ModifiedAt)
		}
		return sessions[i].Path < sessions[j].Path
	})
	return sessions, report, nil
}

// sessionRoots names the checkout a session's working directory sits in and,
// when the session ran in a git worktree inside that checkout, the worktree
// too. A worktree directory holds a .git file, so one walk finds both.
//
// The walk needs the directory to still be there, and an agent worktree is
// usually deleted as soon as its branch is pushed, so for a directory that is
// gone git's memory of it is read instead. The walk's answer is discarded then:
// it climbs to the nearest ancestor that still exists, which can sit above where
// the session ran. A directory that is present is read as what it is now, never
// overruled by a stale registration.
//
// A gone directory git does not remember leaves only the checkout, which may be
// one directory too shallow. It is recorded anyway, because nothing consumes
// these roots yet and a session that cannot be placed now cannot be placed later
// either: the directory that would have settled it is what is missing.
func sessionRoots(workingDir string, roots, worktrees []string) (repoRoot, worktreeRoot string) {
	_, statErr := os.Stat(workingDir)
	missing := errors.Is(statErr, fs.ErrNotExist)
	for _, root := range roots {
		if !model.PathWithin(root, workingDir) {
			continue
		}
		nearest, err := repoRootFromRecordedPath(workingDir)
		if err != nil || missing {
			nearest = deepestContaining(worktrees, workingDir)
		}
		if model.PathWithin(root, nearest) && nearest != root {
			return root, nearest
		}
		return root, ""
	}
	return "", ""
}

// inNestedClone reports whether a session ran inside an independent clone that
// sits within a root: a live directory whose nearest checkout is below the root
// and is its own repository. It has a .git directory, or a .git file pointing
// outside any worktrees/ administrative directory, as a submodule's does
// (gitdir: ../.git/modules/x); a linked worktree's .git file points into
// <common>/worktrees/<name>. A directory that is gone cannot be told apart from
// a worktree git forgot, so it stays with the outer checkout.
func inNestedClone(workingDir, nearest string) bool {
	if nearest == "" {
		return false
	}
	if _, err := os.Stat(workingDir); err != nil {
		return false
	}
	gitPath := filepath.Join(nearest, ".git")
	info, err := os.Lstat(gitPath)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return true
	}
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return false
	}
	return filepath.Base(filepath.Dir(filepath.Clean(strings.TrimSpace(gitdir)))) != "worktrees"
}

// rememberedWorktrees is where root's git worktrees lived, deleted ones
// included: git keeps one bookkeeping entry per worktree naming its directory,
// and prunes them on its own. Reading the entries rather than running git
// worktree list keeps this a directory read like every other root resolution
// here.
func rememberedWorktrees(root string) []string {
	admin := filepath.Join(root, ".git", "worktrees")
	entries, err := os.ReadDir(admin)
	if err != nil {
		return nil
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		gitdir, err := os.ReadFile(filepath.Join(admin, entry.Name(), "gitdir"))
		if err != nil {
			continue
		}
		// The entry names the worktree's .git file, so its parent is the root.
		// Git writes the path relative to the entry's own directory when
		// worktree.useRelativePaths is set (available since git 2.48).
		named := strings.TrimSpace(string(gitdir))
		if !filepath.IsAbs(named) {
			named = filepath.Join(admin, entry.Name(), named)
		}
		dirs = append(dirs, filepath.Dir(named))
	}
	return dirs
}

// deepestContaining is the longest of dirs that path lies within, or "".
func deepestContaining(dirs []string, path string) string {
	deepest := ""
	for _, dir := range dirs {
		if len(dir) > len(deepest) && model.PathWithin(dir, path) {
			deepest = dir
		}
	}
	return deepest
}

// RepoRoot returns the root of the git repository containing dir: the
// nearest ancestor (including dir itself) with a .git entry.
func RepoRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(abs); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	for d := abs; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no git repository found at or above %s", abs)
		}
		d = parent
	}
}

// repoRootFromRecordedPath finds the repository containing a session's
// recorded working directory even when that directory has since been deleted.
func repoRootFromRecordedPath(path string) (string, error) {
	candidate, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for {
		info, statErr := os.Stat(candidate)
		switch {
		case statErr == nil:
			if !info.IsDir() {
				candidate = filepath.Dir(candidate)
			}
			return RepoRoot(candidate)
		case !errors.Is(statErr, os.ErrNotExist):
			return "", statErr
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return "", fmt.Errorf("no existing ancestor for recorded working directory %s", path)
		}
		candidate = parent
	}
}
