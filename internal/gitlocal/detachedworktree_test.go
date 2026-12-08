package gitlocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A detached worktree is at the commit, writes no branch and runs no hook,
// and RemoveWorktree takes it away again.
func TestAddDetachedWorktree(t *testing.T) {
	f := newFixFixture(t)
	git(t, f.clone, "fetch", "-q", "origin", "feature")
	hooks := filepath.Join(f.clone, ".git", "hooks")
	marker := filepath.Join(t.TempDir(), "ran")
	write(t, hooks, "post-checkout", "#!/bin/sh\ntouch "+marker+"\n", 0o755)
	branches := git(t, f.clone, "for-each-ref", "refs/heads")

	repo := open(t, f.clone, Options{})
	dir := filepath.Join(t.TempDir(), "intel", "w1")
	if err := repo.AddDetachedWorktree(context.Background(), dir, f.head); err != nil {
		t.Fatal(err)
	}
	if got := git(t, dir, "rev-parse", "HEAD"); got != f.head {
		t.Fatalf("HEAD = %s, want %s", got, f.head)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(got) != "feature\n" {
		t.Fatalf("a.txt = %q, %v", got, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the post-checkout hook ran")
	}
	if got := git(t, f.clone, "for-each-ref", "refs/heads"); got != branches {
		t.Errorf("branches changed: %s", got)
	}
	if err := repo.AddDetachedWorktree(context.Background(), dir, f.head); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("an existing directory: %v", err)
	}
	if err := repo.AddDetachedWorktree(context.Background(), filepath.Join(f.clone, "inside"), f.head); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("a directory inside the clone: %v", err)
	}
	if err := repo.AddDetachedWorktree(context.Background(), filepath.Join(t.TempDir(), "x"), "feature"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("a ref name: %v", err)
	}
	if err := repo.RemoveWorktree(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
}
