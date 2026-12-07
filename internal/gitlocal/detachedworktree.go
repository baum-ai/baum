package gitlocal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/baum-ai/baum/internal/privatefs"
)

// AddDetachedWorktree adds a linked worktree of the clone at dir with a
// detached HEAD at commit, a full object id the clone holds, for reading the
// files at that commit. dir must be an absolute path outside the clone that
// does not exist yet; its parent is created, private. No branch or ref is
// written.
//
// The command runs with the user's configuration, so filters work, but with
// no hooks (core.hooksPath names nothing, so no post-checkout hook from the
// clone or from the commit's own files runs) and without downloading Git LFS
// objects: their pointer files are checked out instead.
func (r *Repo) AddDetachedWorktree(ctx context.Context, dir, commit string) error {
	if !filepath.IsAbs(dir) || !validOID(commit) {
		return ErrInvalidInput
	}
	if inside(r.dir, dir) || inside(r.common, dir) {
		return fmt.Errorf("%w: the worktree directory is inside the repository", ErrInvalidInput)
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%w: the worktree directory exists already", ErrInvalidInput)
	}
	done, err := r.begin()
	if err != nil {
		return err
	}
	defer done()
	if err := privatefs.MkdirAll(filepath.Dir(dir)); err != nil {
		return err
	}
	_, err = run(ctx, runSpec{dir: r.dir, env: append(userEnv(), "GIT_LFS_SKIP_SMUDGE=1"), timeout: r.opts.CommandTimeout,
		config: []string{"core.hooksPath=" + os.DevNull, "protocol.ext.allow=never"}},
		"worktree", "add", "--detach", "--", dir, commit)
	return err
}
