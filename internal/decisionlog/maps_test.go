package decisionlog

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/baum-ai/baum/internal/locallink/linktest"
)

const mapsRepository = "acme/widgets"

// newMapsClone is a clone of acme/widgets with package pkg (a README and a
// three-line file) and a file at the top.
func newMapsClone(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	for name, content := range map[string]string{"pkg/README.md": "# pkg\n", "pkg/a.go": "package pkg\n\nvar A = 1\n", "main.go": "package main\n"} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linktest.Git(t, dir, "init", "-q", "-b", "main")
	linktest.Git(t, dir, "remote", "add", "origin", "https://github.com/"+mapsRepository+".git")
	linktest.Git(t, dir, "add", "-A")
	linktest.Git(t, dir, "-c", "user.name=Ada", "-c", "user.email=ada@example.com", "commit", "-q", "-m", "start")
	return dir
}

// The layout is read at the default branch the clone records, not at a
// branch checked out, and counted again only when that moves.
func TestMapLayoutsDefaultBranch(t *testing.T) {
	dir := newMapsClone(t)
	ctx := context.Background()
	main := linktest.Git(t, dir, "rev-parse", "HEAD")
	linktest.Git(t, dir, "update-ref", "refs/remotes/origin/main", main)
	linktest.Git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	linktest.Git(t, dir, "checkout", "-q", "-b", "work")
	if err := os.WriteFile(filepath.Join(dir, "extra.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linktest.Git(t, dir, "add", "-A")
	linktest.Git(t, dir, "-c", "user.name=Ada", "-c", "user.email=ada@example.com", "commit", "-q", "-m", "work")
	layouts := &MapLayouts{}
	layout, err := layouts.Read(ctx, dir, mapsRepository)
	if err != nil {
		t.Fatal(err)
	}
	if layout.Commit != main || len(layout.Files) != 3 {
		t.Fatalf("layout at %s with %d files", layout.Commit, len(layout.Files))
	}
	again, err := layouts.Read(ctx, dir, mapsRepository)
	if err != nil || &again.Files[0] != &layout.Files[0] {
		t.Fatal("the layout was counted again", err)
	}
}
