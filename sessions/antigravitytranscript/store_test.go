package antigravitytranscript

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func createTestDB(t *testing.T, dir string, statements ...string) string {
	t.Helper()
	dbPath := filepath.Join(dir, SummaryDBName)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := `
CREATE TABLE conversation_summaries (
	conversation_id TEXT PRIMARY KEY,
	title TEXT NOT NULL DEFAULT "",
	preview TEXT NOT NULL DEFAULT "",
	step_count INTEGER NOT NULL DEFAULT 0,
	last_modified_time DATETIME NOT NULL,
	workspace_uris TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT "",
	source TEXT NOT NULL DEFAULT "",
	project_id TEXT NOT NULL DEFAULT "",
	agent_name TEXT NOT NULL DEFAULT "",
	parent_conversation_id TEXT NOT NULL DEFAULT "",
	nesting_depth INTEGER NOT NULL DEFAULT 0,
	app_data_dir TEXT NOT NULL DEFAULT ""
);
CREATE TABLE conversation_parents (
	conversation_id TEXT PRIMARY KEY,
	parent_id TEXT NOT NULL
);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	return dbPath
}

func TestStoreOpenAndSummaries(t *testing.T) {
	dir := t.TempDir()
	dbPath := createTestDB(t, dir,
		`INSERT INTO conversation_summaries (conversation_id, title, step_count, last_modified_time, workspace_uris, status, agent_name, parent_conversation_id, app_data_dir)
		 VALUES ('conv-root', 'Add Antigravity support', 12, '2026-12-11 16:31:23.41922701+00:00', '["file:///workspace/repo","file:///workspace/other"]', 'CASCADE_RUN_STATUS_IDLE', '', '', 'antigravity-cli')`,
		`INSERT INTO conversation_summaries (conversation_id, title, step_count, last_modified_time, workspace_uris, status, agent_name, parent_conversation_id, app_data_dir)
		 VALUES ('conv-child', '', 5, '2026-12-11 16:32:00+00:00', '["file:///workspace/repo"]', 'CASCADE_RUN_STATUS_IDLE', 'research', 'conv-root', 'antigravity-cli')`,
	)

	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := store.Summary("conv-root")
	if root == nil {
		t.Fatal("missing conv-root")
	}
	if root.Title != "Add Antigravity support" {
		t.Fatalf("title = %q", root.Title)
	}
	if len(root.WorkspacePaths) != 2 || root.WorkspacePaths[0] != filepath.Clean("/workspace/repo") {
		t.Fatalf("workspace_paths = %#v", root.WorkspacePaths)
	}
	if root.LastModifiedAt.IsZero() || root.LastModifiedAt.Year() != 2026 {
		t.Fatalf("last_modified_at = %v", root.LastModifiedAt)
	}
	children := store.Children("conv-root")
	if len(children) != 1 || children[0].ID != "conv-child" || children[0].AgentName != "research" {
		t.Fatalf("children = %#v", children)
	}
}

func TestDecodeJSONLAndHelpers(t *testing.T) {
	input := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T16:31:01Z","content":"<USER_REQUEST>\nFix the bug\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T16:31:02Z","model":"gemini-4-neon-high","input_tokens":100,"cache_read_tokens":500,"output_tokens":40,"tool_calls":[{"name":"run_command","args":{"CommandLine":"git commit -m test"}}],"future_field":true}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-11T16:31:03Z","content":"Created At: 2026-12-11T16:31:03Z\nCompleted At: 2026-12-11T16:31:05Z\nCommand exited with code 0.\n\n[main abc1234] test"}`,
		`{"step_index":3,"type":"GENERIC","truncated`, // torn final line without newline
	}, "\n")

	steps, err := Decode(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 {
		t.Fatalf("got %d steps, want 3", len(steps))
	}
	if got := CleanUserRequest(steps[0].Content); got != "Fix the bug" {
		t.Fatalf("CleanUserRequest = %q, want %q", got, "Fix the bug")
	}
	if len(steps[1].ExtraKeys) != 1 || steps[1].ExtraKeys[0] != "future_field" {
		t.Fatalf("ExtraKeys = %#v", steps[1].ExtraKeys)
	}
	start, end := ParseToolResultTimes(steps[2].Content)
	if start == nil || !start.Equal(time.Date(2026, 12, 11, 16, 31, 3, 0, time.UTC)) {
		t.Fatalf("start = %v", start)
	}
	if end == nil || !end.Equal(time.Date(2026, 12, 11, 16, 31, 5, 0, time.UTC)) {
		t.Fatalf("end = %v", end)
	}
	code, ok := ParseCommandExitCode(steps[2].Content)
	if !ok || code != 0 {
		t.Fatalf("exit code = (%d, %v), want (0, true)", code, ok)
	}
	if id := ExtractSubagentID("Created the following subagent:\n{\"conversationId\": \"child-123\"}"); id != "child-123" {
		t.Fatalf("ExtractSubagentID = %q", id)
	}
}

func TestTranscriptPathPreference(t *testing.T) {
	appDir := t.TempDir()
	logsDir := filepath.Join(appDir, "brain", "conv-1", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compact := filepath.Join(logsDir, "transcript.jsonl")
	if err := os.WriteFile(compact, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := TranscriptPath(appDir, "conv-1"); got != compact {
		t.Fatalf("got %q, want %q", got, compact)
	}
	full := filepath.Join(logsDir, "transcript_full.jsonl")
	if err := os.WriteFile(full, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := TranscriptPath(appDir, "conv-1"); got != full {
		t.Fatalf("got %q, want %q", got, full)
	}
	if got := PreferFullTranscript(compact); got != full {
		t.Fatalf("PreferFullTranscript = %q, want %q", got, full)
	}
}

func TestTreePayloadRoundTrip(t *testing.T) {
	tree := &Tree{
		Sessions: []*Session{
			{
				ID:         "conv-1",
				Title:      "Test session",
				WorkingDir: "/repo",
				Steps: []Step{
					{StepIndex: 0, Type: TypeUserInput, Content: "hello"},
				},
			},
		},
	}
	body, err := EncodeTreePayload(tree)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeTreePayload(body)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Root() == nil || decoded.Root().ID != "conv-1" || len(decoded.Root().Steps) != 1 {
		t.Fatalf("decoded = %#v", decoded)
	}
}

func TestReadSummaryIndexedAndDefaultAppDirsIsolation(t *testing.T) {
	dir := t.TempDir()
	dbPath := createTestDB(t, dir,
		`INSERT INTO conversation_summaries (conversation_id, title, step_count, last_modified_time, workspace_uris, status, agent_name, parent_conversation_id, app_data_dir)
		 VALUES ('conv-root', 'Indexed Title', 4, '2026-12-11 16:31:23+00:00', '["file:///workspace/repo"]', 'CASCADE_RUN_STATUS_IDLE', '', '', 'antigravity-cli')`,
		`INSERT INTO conversation_summaries (conversation_id, title, step_count, last_modified_time, workspace_uris, status, agent_name, parent_conversation_id, app_data_dir)
		 VALUES ('conv-child', 'Child', 2, '2026-12-11 16:32:00+00:00', '["file:///workspace/repo"]', 'CASCADE_RUN_STATUS_IDLE', 'research', '', 'antigravity-cli')`,
		`INSERT INTO conversation_parents (conversation_id, parent_id) VALUES ('conv-child', 'conv-root')`,
	)

	got, err := ReadSummary(dbPath, "conv-root")
	if err != nil || got == nil || got.Title != "Indexed Title" {
		t.Fatalf("ReadSummary(conv-root) = (%+v, %v)", got, err)
	}
	child, err := ReadSummary(dbPath, "conv-child")
	if err != nil || child == nil || child.ParentID != "conv-root" {
		t.Fatalf("ReadSummary(conv-child) = (%+v, %v)", child, err)
	}
	missing, err := ReadSummary(dbPath, "conv-missing")
	if err != nil || missing != nil {
		t.Fatalf("ReadSummary(missing) = (%+v, %v)", missing, err)
	}

	envDir := filepath.Join(t.TempDir(), "custom-agy")
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", envDir)
	// Explicit test home must not inherit ANTIGRAVITY_APP_DATA_DIR.
	otherHome := t.TempDir()
	for _, d := range DefaultAppDirs(otherHome) {
		if d == envDir {
			t.Fatalf("DefaultAppDirs(%q) leaked ANTIGRAVITY_APP_DATA_DIR %q", otherHome, envDir)
		}
	}
	// Default lookup (empty home) includes ANTIGRAVITY_APP_DATA_DIR.
	foundEnv := false
	for _, d := range DefaultAppDirs("") {
		if d == envDir {
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatalf("DefaultAppDirs(\"\") missing ANTIGRAVITY_APP_DATA_DIR %q", envDir)
	}
}
