package locallink

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/baum-ai/agentsessions/antigravitytranscript"
	_ "modernc.org/sqlite"

	"github.com/baum-ai/baum/internal/locallink/linktest"
	"github.com/baum-ai/baum/sessions"
)

type antigravityRepo struct {
	*reflogRepo
	appDir string
	opts   sessions.Options
}

func newAntigravityRepo(t *testing.T) *antigravityRepo {
	t.Helper()
	r := newReflogRepo(t)
	r.git(r.main, "10:00:30", "remote", "add", "origin", linktest.UnreachableOrigin)
	dir := t.TempDir()
	appDir := filepath.Join(dir, "antigravity-cli")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &antigravityRepo{
		reflogRepo: r,
		appDir:     appDir,
		opts: sessions.Options{
			ClaudeProjectsDir:     filepath.Join(dir, "claude"),
			CodexSessionsDir:      filepath.Join(dir, "codex", "sessions"),
			CursorStorePaths:      []string{filepath.Join(dir, "absent.vscdb")},
			OpenCodeStorePaths:    []string{filepath.Join(dir, "absent-opencode")},
			AntigravityStorePaths: []string{appDir},
		},
	}
}

func (a *antigravityRepo) writeSession(id, cmd, status, output string) {
	a.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.appDir, antigravitytranscript.SummaryDBName))
	if err != nil {
		a.t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS conversation_summaries (
	conversation_id TEXT PRIMARY KEY,
	title TEXT NOT NULL DEFAULT "",
	step_count INTEGER NOT NULL DEFAULT 0,
	last_modified_time DATETIME NOT NULL,
	workspace_uris TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT "",
	agent_name TEXT NOT NULL DEFAULT "",
	parent_conversation_id TEXT NOT NULL DEFAULT "",
	app_data_dir TEXT NOT NULL DEFAULT ""
);
INSERT OR REPLACE INTO conversation_summaries VALUES (?, 'Fix parser', 3, '2026-07-01 10:30:05+00:00', ?, 'CASCADE_RUN_STATUS_IDLE', '', '', 'antigravity-cli');
`, id, `["file://`+filepath.ToSlash(a.main)+`"]`)
	if err != nil {
		a.t.Fatal(err)
	}
	logsDir := filepath.Join(a.appDir, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		a.t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"CommandLine": cmd})
	lines := []antigravitytranscript.Step{
		{
			StepIndex: 0, Source: "USER_EXPLICIT", Type: antigravitytranscript.TypeUserInput,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-07-01T10:29:00Z",
			Content: "<USER_REQUEST>\nFix the parser and commit it\n</USER_REQUEST>",
		},
		{
			StepIndex: 1, Source: "MODEL", Type: antigravitytranscript.TypePlannerResponse,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-07-01T10:29:50Z",
			Model:     "gemini-4-neon-high",
			ToolCalls: []antigravitytranscript.ToolCall{{Name: "run_command", Args: args}},
		},
		{
			StepIndex: 2, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
			Status: status, CreatedAt: "2026-07-01T10:29:58Z",
			Content: output,
		},
	}
	f, err := os.Create(filepath.Join(logsDir, "transcript_full.jsonl"))
	if err != nil {
		a.t.Fatal(err)
	}
	for _, step := range lines {
		b, err := json.Marshal(step)
		if err != nil {
			a.t.Fatal(err)
		}
		_, _ = f.Write(append(b, '\n'))
	}
	if err := f.Close(); err != nil {
		a.t.Fatal(err)
	}
}

func (a *antigravityRepo) resolve(head string) Result {
	return resolve(a.t, Request{Dir: a.main, Repository: linktest.Repository, Head: head, Base: a.base, Sessions: a.opts})
}

const antigravitySessionID = "e2889027-1c7b-4ef3-a6af-edb211eeb946"

func TestAntigravityRunCommandCommitLinksTheSession(t *testing.T) {
	a := newAntigravityRepo(t)
	sha := a.commit(a.main, "b.txt", "Fix the parser", "10:30:00")
	a.writeSession(
		antigravitySessionID,
		"git commit -q -am 'Fix the parser'",
		antigravitytranscript.StatusDone,
		"Created At: 2026-07-01T10:29:58Z\nCompleted At: 2026-07-01T10:30:02Z\nCommand exited with code 0.\n",
	)
	result := a.resolve(sha)
	links := result.Commits[len(result.Commits)-1].Links
	if len(links) != 1 || links[0].Session != antigravitySessionID || links[0].Method != "commit_ref" {
		t.Fatalf("links = %+v, want %s by commit_ref", links, antigravitySessionID)
	}
}

func TestAntigravityFailedRunCommandGivesNoEvidence(t *testing.T) {
	a := newAntigravityRepo(t)
	sha := a.commit(a.main, "b.txt", "By hand", "10:30:00")
	a.writeSession(
		antigravitySessionID,
		"git commit -am 'x'",
		antigravitytranscript.StatusDone,
		"Created At: 2026-07-01T10:29:58Z\nCompleted At: 2026-07-01T10:30:02Z\nCommand exited with code 1.\nnothing to commit\n",
	)
	for _, c := range a.resolve(sha).Commits {
		if len(c.Links) != 0 {
			t.Fatalf("links = %+v, want none", c.Links)
		}
	}
}
