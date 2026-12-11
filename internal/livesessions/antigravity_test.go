package livesessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baum-ai/agentsessions/antigravitytranscript"
	"github.com/baum-ai/agentsessions/session"
	"github.com/baum-ai/baum/internal/hookevents"
	"github.com/baum-ai/baum/internal/transcript"
)

func seedAntigravityLiveSession(t *testing.T, home, surface, id, title, repoDir string, steps []antigravitytranscript.Step) string {
	t.Helper()
	appDir := filepath.Join(home, ".gemini", surface)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(appDir, antigravitytranscript.SummaryDBName))
	if err != nil {
		t.Fatal(err)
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
INSERT OR REPLACE INTO conversation_summaries VALUES (?, ?, ?, '2026-12-11 16:30:00+00:00', ?, 'CASCADE_RUN_STATUS_RUNNING', '', '', ?);
`, id, title, len(steps), `["file://`+filepath.ToSlash(repoDir)+`"]`, surface)
	if err != nil {
		t.Fatal(err)
	}
	logsDir := filepath.Join(appDir, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fullPath := filepath.Join(logsDir, "transcript_full.jsonl")
	compactPath := filepath.Join(logsDir, "transcript.jsonl")
	f, err := os.Create(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(b, '\n'))
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// Hooks report transcript.jsonl; Locate should prefer transcript_full.jsonl beside it.
	if err := os.WriteFile(compactPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return compactPath
}

func TestAntigravityLiveSessionLocateDescribeAndTranscript(t *testing.T) {
	home := t.TempDir()
	repoDir := filepath.Join(home, "repo")
	const convID = "e2889027-1c7b-4ef3-a6af-edb211eeb946"

	steps := []antigravitytranscript.Step{
		{
			StepIndex: 0, Source: "USER_EXPLICIT", Type: antigravitytranscript.TypeUserInput,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:30:00Z",
			Content: "<USER_REQUEST>\nAdd Antigravity support\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>",
		},
		{
			StepIndex: 1, Source: "MODEL", Type: antigravitytranscript.TypePlannerResponse,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:30:01Z",
			Model: "gemini-4-neon-high",
			ToolCalls: []antigravitytranscript.ToolCall{
				{Name: "edit_file", Args: json.RawMessage(`{"Path":"` + filepath.ToSlash(filepath.Join(repoDir, "main.go")) + `"}`)},
				{Name: "run_command", Args: json.RawMessage(`{"CommandLine":"go test ./..."}`)},
			},
		},
		{
			StepIndex: 2, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:30:02Z",
			Content: "Created At: 2026-12-11T16:30:02Z\nCompleted At: 2026-12-11T16:30:03Z\nEdited",
		},
		{
			StepIndex: 3, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:30:03Z",
			Content: "Created At: 2026-12-11T16:30:03Z\nCompleted At: 2026-12-11T16:30:04Z\nCommand exited with code 0.\nPASS",
		},
		{
			StepIndex: 4, Source: "MODEL", Type: antigravitytranscript.TypePlannerResponse,
			Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:30:05Z",
			Model:   "gemini-4-neon-high",
			Content: "All tests pass.",
		},
	}

	hookPath := seedAntigravityLiveSession(t, home, "antigravity-cli", convID, "Add Antigravity And Agy Support", repoDir, steps)

	now := time.Date(2026, 12, 11, 16, 30, 10, 0, time.UTC)
	tracker := &Tracker{
		Linker: staticLinker{link: Link{Repository: "acme/widgets", Branch: "antigravity-support"}},
		Now:    func() time.Time { return now },
	}
	ev := hookevents.Event{
		ID:    "ev-1",
		Kind:  hookevents.KindAgent,
		Agent: AgentAntigravity,
		Name:  "user-prompt-submit",
		Time:  now,
		Dir:   repoDir,
		Session: &hookevents.Session{
			ID:             convID,
			Cwd:            repoDir,
			TranscriptPath: hookPath,
			HookEvent:      "PreInvocation",
		},
	}
	tracker.Apply(context.Background(), ev)
	tracker.ResolvePending(context.Background())

	var rendered *session.Graph
	ts := &Transcripts{
		Tracker: tracker,
		Home:    home,
		Now:     func() time.Time { return now },
		Render: func(_ context.Context, g *session.Graph, _ transcript.Meta) ([]byte, error) {
			rendered = g
			return []byte(`{"ok":true}`), nil
		},
	}

	listed := ts.listed()
	if len(listed) != 1 {
		t.Fatalf("listed = %+v, want 1", listed)
	}
	got := listed[0]
	if got.Agent != AgentAntigravity || got.ID != convID || got.State != StateRunning {
		t.Fatalf("listed session = %+v", got)
	}
	if got.Title != "Add Antigravity And Agy Support" {
		t.Fatalf("title = %q", got.Title)
	}
	if got.Activity == nil || got.Activity.FilesTouched != 1 || got.Activity.LastMessage != "All tests pass." || got.Activity.LastPrompt != "Add Antigravity support" {
		t.Fatalf("activity = %+v", got.Activity)
	}
	if len(got.Activity.Steps) != 2 || got.Activity.Steps[0].Tool != "Edit" || got.Activity.Steps[1].Tool != "Bash" {
		t.Fatalf("steps = %+v", got.Activity.Steps)
	}

	ans, err := ts.Get(context.Background(), AgentAntigravity, convID)
	if err != nil {
		t.Fatal(err)
	}
	if string(ans.Body) != `{"ok":true}` || rendered == nil || len(rendered.ToolUses) != 2 {
		t.Fatalf("transcript answer = %q, rendered = %+v", ans.Body, rendered)
	}

	// Reject paths outside ~/.gemini/antigravity*/brain.
	if _, err := Locate(home, "", AgentAntigravity, convID, filepath.Join(home, "secret.jsonl")); err == nil {
		t.Fatal("expected refusal for transcript outside Antigravity store")
	}
}

type staticLinker struct{ link Link }

func (s staticLinker) Link(_ context.Context, _ string) (Link, bool) { return s.link, true }

func TestAntigravityBackgroundRunningDoesNotLeakInFlight(t *testing.T) {
	home := t.TempDir()
	repoDir := filepath.Join(home, "repo")
	const convID = "bg-conv-1"

	steps := []antigravitytranscript.Step{
		{StepIndex: 0, Type: antigravitytranscript.TypeUserInput, Status: antigravitytranscript.StatusDone, Content: "<USER_REQUEST>\nRun tests\n</USER_REQUEST>"},
		{
			StepIndex: 1, Type: antigravitytranscript.TypePlannerResponse, Status: antigravitytranscript.StatusDone,
			ToolCalls: []antigravitytranscript.ToolCall{
				{Name: "run_command", Args: json.RawMessage(`{"CommandLine":"go test ./..."}`)},
				{Name: "read_file", Args: json.RawMessage(`{"Path":"` + filepath.ToSlash(filepath.Join(repoDir, "a.go")) + `"}`)},
			},
		},
		{StepIndex: 2, Type: antigravitytranscript.TypeGeneric, Status: antigravitytranscript.StatusRunning, Content: "Created At: 2026-12-11T16:30:01Z\nTool is running as a background task with task id: bg-conv-1/task-1"},
		{StepIndex: 3, Type: antigravitytranscript.TypeGeneric, Status: antigravitytranscript.StatusDone, Content: "Created At: 2026-12-11T16:30:01Z\nCompleted At: 2026-12-11T16:30:02Z\npackage a"},
		{StepIndex: 4, Type: antigravitytranscript.TypePlannerResponse, Status: antigravitytranscript.StatusDone, Content: "Waiting on tests."},
	}
	hookPath := seedAntigravityLiveSession(t, home, "antigravity-cli", convID, "Background test", repoDir, steps)

	var scan scanState
	fullPath := antigravitytranscript.PreferFullTranscript(hookPath)
	info, err := os.Stat(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := readAntigravity(fullPath, 0, info.Size(), &scan); err != nil {
		t.Fatal(err)
	}
	if len(scan.act.open) != 0 {
		t.Fatalf("open tool calls leaked after backgrounded RUNNING step: %+v", scan.act.open)
	}
}

func TestAntigravityWALTitleUpdateInvalidatesVersion(t *testing.T) {
	home := t.TempDir()
	repoDir := filepath.Join(home, "repo")
	const convID = "wal-conv-1"
	steps := []antigravitytranscript.Step{
		{StepIndex: 0, Type: antigravitytranscript.TypeUserInput, Status: antigravitytranscript.StatusDone, Content: "hello"},
	}
	hookPath := seedAntigravityLiveSession(t, home, "antigravity-cli", convID, "Initial Title", repoDir, steps)
	appDir := filepath.Join(home, ".gemini", "antigravity-cli")
	dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)

	// Switch the DB to WAL mode and keep a reader open so the subsequent update
	// stays in conversation_summaries.db-wal without checkpointing the main file.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;`); err != nil {
		t.Fatal(err)
	}

	loc, err := Locate(home, "", AgentAntigravity, convID, hookPath)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := loc.Version()
	if err != nil {
		t.Fatal(err)
	}
	if got := antigravityTitle(appDir, convID); got != "Initial Title" {
		t.Fatalf("initial title = %q", got)
	}

	// Update title in WAL only.
	if _, err := db.Exec(`UPDATE conversation_summaries SET title = 'Generated Title' WHERE conversation_id = ?`, convID); err != nil {
		t.Fatal(err)
	}
	// Bump -wal mtime to avoid same-nanosecond filesystem timestamp granularity.
	walPath := dbPath + "-wal"
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(walPath, future, future)

	v2, err := loc.Version()
	if err != nil {
		t.Fatal(err)
	}
	if v2 == v1 {
		t.Fatalf("Version did not change after WAL-only title update (%s)", v1)
	}
	if got := antigravityTitle(appDir, convID); got != "Generated Title" {
		t.Fatalf("updated title = %q, want Generated Title", got)
	}
}

func TestAntigravityNestedSubagentTree(t *testing.T) {
	home := t.TempDir()
	repoDir := filepath.Join(home, "repo")
	rootSteps := []antigravitytranscript.Step{
		{StepIndex: 0, Type: antigravitytranscript.TypeUserInput, Status: antigravitytranscript.StatusDone, Content: "root"},
		{StepIndex: 1, Type: antigravitytranscript.TypePlannerResponse, Status: antigravitytranscript.StatusDone, ToolCalls: []antigravitytranscript.ToolCall{{Name: "invoke_subagent", Args: json.RawMessage(`{"TypeName":"self"}`)}}},
		{StepIndex: 2, Type: antigravitytranscript.TypeGeneric, Status: antigravitytranscript.StatusDone, Content: `{"conversationId":"child-1"}`},
	}
	hookPath := seedAntigravityLiveSession(t, home, "antigravity-cli", "root-1", "Root", repoDir, rootSteps)
	appDir := filepath.Join(home, ".gemini", "antigravity-cli")

	writeChild := func(id, parentID string, steps []antigravitytranscript.Step) {
		db, err := sql.Open("sqlite", filepath.Join(appDir, antigravitytranscript.SummaryDBName))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, '', ?, '2026-12-11 16:30:01+00:00', ?, 'CASCADE_RUN_STATUS_IDLE', 'self', ?, 'antigravity-cli')`,
			id, len(steps), `["file://`+filepath.ToSlash(repoDir)+`"]`, parentID); err != nil {
			t.Fatal(err)
		}
		logs := filepath.Join(appDir, "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(logs, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(logs, "transcript_full.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range steps {
			b, _ := json.Marshal(s)
			_, _ = f.Write(append(b, '\n'))
		}
		_ = f.Close()
	}
	writeChild("child-1", "root-1", []antigravitytranscript.Step{
		{StepIndex: 0, Type: antigravitytranscript.TypeUserInput, Status: antigravitytranscript.StatusDone, Content: "child"},
		{StepIndex: 1, Type: antigravitytranscript.TypePlannerResponse, Status: antigravitytranscript.StatusDone, ToolCalls: []antigravitytranscript.ToolCall{{Name: "invoke_subagent", Args: json.RawMessage(`{"TypeName":"research"}`)}}},
		{StepIndex: 2, Type: antigravitytranscript.TypeGeneric, Status: antigravitytranscript.StatusDone, Content: `{"conversationId":"grandchild-1"}`},
	})
	writeChild("grandchild-1", "child-1", []antigravitytranscript.Step{
		{StepIndex: 0, Type: antigravitytranscript.TypeUserInput, Status: antigravitytranscript.StatusDone, Content: "grandchild"},
		{StepIndex: 1, Type: antigravitytranscript.TypePlannerResponse, Status: antigravitytranscript.StatusDone, Content: "done"},
	})

	loc, err := Locate(home, "", AgentAntigravity, "root-1", hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loc.files) != 3 {
		t.Fatalf("files = %d, want 3 (root + child + grandchild)", len(loc.files))
	}
	graph, err := loc.Graph()
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Sessions) != 3 {
		t.Fatalf("graph sessions = %d, want 3", len(graph.Sessions))
	}
}

func TestAntigravityMidTurnPreInvocationKeepsLastPromptAt(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 30, 0, 0, time.UTC)
	now := t0
	tracker := &Tracker{
		Linker: staticLinker{link: Link{Repository: "acme/widgets", Branch: "main"}},
		Now:    func() time.Time { return now },
	}
	send := func(id, name, hookEvent string, at time.Time) bool {
		now = at
		return tracker.Apply(context.Background(), hookevents.Event{
			ID: id, Kind: hookevents.KindAgent, Agent: AgentAntigravity, Name: name, Time: at, Dir: "/repo",
			Session: &hookevents.Session{ID: "conv-1", Cwd: "/repo", HookEvent: hookEvent},
		})
	}
	send("e1", "session-start", "SessionStart", t0)
	tracker.ResolvePending(context.Background())

	// First PreInvocation starts the turn and sets LastPromptAt.
	if !send("e2", "user-prompt-submit", "PreInvocation", t0.Add(time.Second)) {
		t.Fatal("first PreInvocation should be significant")
	}
	s, _, ok := tracker.Lookup(AgentAntigravity, "conv-1")
	if !ok || !s.LastPromptAt.Equal(t0.Add(time.Second)) {
		t.Fatalf("after first PreInvocation: LastPromptAt = %v", s.LastPromptAt)
	}

	// Second PreInvocation mid-turn (5s later, within ActivityNotifyEvery) should
	// act as tool-loop activity: keep LastPromptAt and avoid an immediate SSE push.
	if send("e3", "user-prompt-submit", "PreInvocation", t0.Add(6*time.Second)) {
		t.Fatal("mid-turn PreInvocation within ActivityNotifyEvery should not be significant")
	}
	s, _, _ = tracker.Lookup(AgentAntigravity, "conv-1")
	if !s.LastPromptAt.Equal(t0.Add(time.Second)) {
		t.Fatalf("mid-turn PreInvocation bumped LastPromptAt to %v", s.LastPromptAt)
	}

	// After Stop, the next PreInvocation begins a new user turn and bumps LastPromptAt.
	send("e4", "stop", "Stop", t0.Add(10*time.Second))
	if !send("e5", "user-prompt-submit", "PreInvocation", t0.Add(15*time.Second)) {
		t.Fatal("post-Stop PreInvocation should be significant")
	}
	s, _, _ = tracker.Lookup(AgentAntigravity, "conv-1")
	if !s.LastPromptAt.Equal(t0.Add(15 * time.Second)) {
		t.Fatalf("post-Stop PreInvocation LastPromptAt = %v, want %v", s.LastPromptAt, t0.Add(15*time.Second))
	}
}
