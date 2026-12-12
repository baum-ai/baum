package locallink

import (
	"path/filepath"
	"testing"

	"github.com/baum-ai/agentsessions/opencodetranscript/opencodetest"

	"github.com/baum-ai/baum/internal/locallink/linktest"
	"github.com/baum-ai/baum/sessions"
)

// openCodeRepo is a clone whose OpenCode sessions are in an OpenCode store,
// read the way production reads it.
type openCodeRepo struct {
	*reflogRepo
	store *opencodetest.Store
	opts  sessions.Options
}

func newOpenCodeRepo(t *testing.T) *openCodeRepo {
	t.Helper()
	r := newReflogRepo(t)
	r.git(r.main, "10:00:30", "remote", "add", "origin", linktest.UnreachableOrigin)
	dir := t.TempDir()
	return &openCodeRepo{reflogRepo: r, store: opencodetest.New(t, dir), opts: sessions.Options{
		ClaudeProjectsDir:     filepath.Join(dir, "claude"),
		CodexSessionsDir:      filepath.Join(dir, "codex", "sessions"),
		CursorStorePaths:      []string{filepath.Join(dir, "absent.vscdb")},
		OpenCodeStorePaths:    []string{dir},
		AntigravityStorePaths: []string{filepath.Join(dir, "absent-antigravity")},
	}}
}

func (o *openCodeRepo) resolve(head string) Result {
	return resolve(o.t, Request{Dir: o.main, Repository: linktest.Repository, Head: head, Base: o.base, Sessions: o.opts})
}

const openCodeSession = "ses_0000opencode0000000001"

func TestOpenCodeShellCommitLinksTheSession(t *testing.T) {
	o := newOpenCodeRepo(t)
	sha := o.commit(o.main, "b.txt", "Fix the parser", "10:30:00")
	o.store.Session(openCodeSession, "", o.main, at("10:29:00"))
	o.store.User(openCodeSession, "Fix the parser and commit it", at("10:29:00"))
	o.store.Assistant(openCodeSession, at("10:29:50"), "", opencodetest.Tool{
		// A quiet commit prints no hash: only the reflog can place it.
		Name: "shell", Input: map[string]string{"command": "git commit -q -am 'Fix the parser'"},
		Output: "(no output, exit code 0)", Start: at("10:29:58"), End: at("10:30:02"),
		Metadata: map[string]any{"exit": 0},
	})
	result := o.resolve(sha)
	links := result.Commits[len(result.Commits)-1].Links
	if len(links) != 1 || links[0].Session != openCodeSession || links[0].Method != "commit_ref" {
		t.Fatalf("links = %+v, want %s by commit_ref", links, openCodeSession)
	}
}

func TestOpenCodeFailedShellCallGivesNoEvidence(t *testing.T) {
	o := newOpenCodeRepo(t)
	sha := o.commit(o.main, "b.txt", "By hand", "10:30:00")
	o.store.Session(openCodeSession, "", o.main, at("10:29:00"))
	o.store.User(openCodeSession, "Commit it", at("10:29:00"))
	o.store.Assistant(openCodeSession, at("10:29:50"), "", opencodetest.Tool{
		Name: "shell", Input: map[string]string{"command": "git commit -am 'x'"},
		Error: "permission denied", Start: at("10:29:58"), End: at("10:30:02"),
	})
	for _, c := range o.resolve(sha).Commits {
		if len(c.Links) != 0 {
			t.Fatalf("links = %+v, want none", c.Links)
		}
	}
}
