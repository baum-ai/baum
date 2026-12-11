package antigravity

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/vendors"
)

func seedAppDir(t *testing.T, appDir, repoDir string) {
	t.Helper()
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(appDir, antigravitytranscript.SummaryDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
CREATE TABLE conversation_summaries (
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
INSERT INTO conversation_summaries VALUES ('conv-root', 'Repo work', 3, '2026-12-11 16:00:10+00:00', '["file://` + filepath.ToSlash(repoDir) + `"]', 'CASCADE_RUN_STATUS_IDLE', '', '', 'antigravity-cli');
INSERT INTO conversation_summaries VALUES ('conv-child', '', 2, '2026-12-11 16:00:08+00:00', '["file://` + filepath.ToSlash(repoDir) + `"]', 'CASCADE_RUN_STATUS_IDLE', 'research', 'conv-root', 'antigravity-cli');
INSERT INTO conversation_summaries VALUES ('conv-other', 'Other repo', 2, '2026-12-11 16:00:10+00:00', '["file:///other/repo"]', 'CASCADE_RUN_STATUS_IDLE', '', '', 'antigravity-cli');
`)
	if err != nil {
		t.Fatal(err)
	}

	writeTranscript := func(id, content string) {
		dir := filepath.Join(appDir, "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "transcript_full.jsonl"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeTranscript("conv-root",
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T16:00:00Z","content":"<USER_REQUEST>\nFix bug\n</USER_REQUEST>"}`+"\n"+
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T16:00:01Z","model":"gemini-4-neon-high","tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"research"}}]}`+"\n"+
			`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-11T16:00:02Z","content":"Created At: 2026-12-11T16:00:02Z\nCompleted At: 2026-12-11T16:00:05Z\n{\"conversationId\":\"conv-child\"}"}`+"\n")
	writeTranscript("conv-child",
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T16:00:03Z","content":"research"}`+"\n"+
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T16:00:04Z","content":"found it"}`+"\n")
	writeTranscript("conv-other",
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T16:00:00Z","content":"other"}`+"\n")
}

func TestFindSessionsSince(t *testing.T) {
	base := t.TempDir()
	appDir := filepath.Join(base, "antigravity-cli")
	repoDir := filepath.Join(base, "my-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seedAppDir(t, appDir, repoDir)

	found, report, err := FindSessionsSince([]string{appDir}, []string{repoDir}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Skipped) != 0 {
		t.Fatalf("unexpected skipped: %+v", report.Skipped)
	}
	if len(found) != 1 {
		t.Fatalf("found %d sessions, want 1", len(found))
	}
	if found[0].Source != vendors.Antigravity || found[0].SessionID != "conv-root" {
		t.Fatalf("session = %+v", found[0])
	}
	tree, err := antigravitytranscript.DecodeTreePayload(found[0].Files[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Sessions) != 2 || tree.Sessions[1].ID != "conv-child" {
		t.Fatalf("tree sessions = %#v", tree.Sessions)
	}

	// Filtering with Since in the future skips the session.
	none, _, err := FindSessionsSince([]string{appDir}, []string{repoDir}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("expected 0 sessions after future Since, got %d", len(none))
	}
}

func TestFindSessionsSinceIncludesNewerDescendantSubagent(t *testing.T) {
	base := t.TempDir()
	appDir := filepath.Join(base, "antigravity-cli")
	repoDir := filepath.Join(base, "my-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seedAppDir(t, appDir, repoDir)

	// Make the root summary and root transcript old, while the child subagent
	// has newer activity past the Since cutoff.
	oldTime := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	newTime := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)

	db, err := sql.Open("sqlite", filepath.Join(appDir, antigravitytranscript.SummaryDBName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE conversation_summaries SET last_modified_time = '2026-12-11 15:00:00+00:00' WHERE conversation_id = 'conv-root'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE conversation_summaries SET last_modified_time = '2026-12-11 17:00:00+00:00' WHERE conversation_id = 'conv-child'`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	rootPath := filepath.Join(appDir, "brain", "conv-root", ".system_generated", "logs", "transcript_full.jsonl")
	childPath := filepath.Join(appDir, "brain", "conv-child", ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.Chtimes(rootPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(childPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}

	found, _, err := FindSessionsSince([]string{appDir}, []string{repoDir}, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].SessionID != "conv-root" {
		t.Fatalf("FindSessionsSince dropped tree with newer child: %+v", found)
	}
	if found[0].ModifiedAt.Before(newTime) {
		t.Fatalf("ModifiedAt = %v, want >= %v", found[0].ModifiedAt, newTime)
	}

	all, err := AllSessions([]string{appDir}, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	foundRoot := false
	for _, s := range all {
		if s.SessionID == "conv-root" {
			foundRoot = true
		}
	}
	if !foundRoot {
		t.Fatalf("AllSessions dropped tree with newer child: %+v", all)
	}
}
