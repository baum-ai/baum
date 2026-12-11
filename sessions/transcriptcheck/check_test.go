package transcriptcheck

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/opencodetranscript/opencodetest"
	"github.com/baum-ai/baum/sessions/vendors"
)

// claudeScripted is a run of Prompt in the shape Claude Code 2.1.332 writes.
var claudeScripted = []string{
	`{"type":"user","uuid":"u1","parentUuid":null,"sessionId":"S","timestamp":"2026-11-27T23:01:04.723Z","cwd":"/work","version":"2.1.400","isSidechain":false,"message":{"role":"user","content":"Run the shell command ` + "`echo baum-transcript-check`" + ` once. Then reply with only the word done."},"promptId":"p1"}`,
	`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"S","timestamp":"2026-11-27T23:01:05.903Z","cwd":"/work","version":"2.1.400","isSidechain":false,"message":{"id":"msg_1","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"echo baum-transcript-check"}}],"usage":{"input_tokens":2,"output_tokens":84,"cache_read_input_tokens":12328,"cache_creation_input_tokens":24279},"stop_reason":"tool_use"},"requestId":"req_1"}`,
	`{"type":"user","uuid":"u2","parentUuid":"a1","sessionId":"S","timestamp":"2026-11-27T23:01:06.039Z","cwd":"/work","version":"2.1.400","isSidechain":false,"message":{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":"baum-transcript-check","is_error":false}]},"toolUseResult":{"stdout":"baum-transcript-check","stderr":"","interrupted":false},"promptId":"p1"}`,
	`{"type":"assistant","uuid":"a2","parentUuid":"u2","sessionId":"S","timestamp":"2026-11-27T23:01:06.598Z","cwd":"/work","version":"2.1.400","isSidechain":false,"message":{"id":"msg_2","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":2,"output_tokens":3,"cache_read_input_tokens":36607,"cache_creation_input_tokens":121},"stop_reason":"end_turn"},"requestId":"req_2"}`,
}

// codexScripted is a run of Prompt in the shape a Codex rollout takes.
var codexScripted = []string{
	`{"timestamp":"2026-11-27T08:00:00.000Z","type":"session_meta","payload":{"id":"019e9999-1111-7000-8000-aaaabbbbcccc","timestamp":"2026-11-27T08:00:00.000Z","cwd":"/work","originator":"codex_exec","cli_version":"0.180.0","source":"exec","model_provider":"openai"}}`,
	`{"timestamp":"2026-11-27T08:00:05.000Z","type":"event_msg","payload":{"type":"user_message","message":"Run the shell command ` + "`echo baum-transcript-check`" + ` once. Then reply with only the word done.","kind":null}}`,
	`{"timestamp":"2026-11-27T08:00:05.100Z","type":"turn_context","payload":{"turn_id":"t1","cwd":"/work","model":"gpt-6-luna","effort":"low","summary":"none"}}`,
	`{"timestamp":"2026-11-27T08:00:05.200Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1","model_context_window":258400}}`,
	`{"timestamp":"2026-11-27T08:00:06.000Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"echo baum-transcript-check\",\"workdir\":\"/work\"}","call_id":"call_1"}}`,
	`{"timestamp":"2026-11-27T08:00:06.500Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"Chunk ID: aa11\nWall time: 0.0100 seconds\nProcess exited with code 0\nOriginal token count: 5\nOutput:\nbaum-transcript-check\n"}}`,
	`{"timestamp":"2026-11-27T08:00:07.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":5000,"cached_input_tokens":4000,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":5050},"last_token_usage":{"input_tokens":5000,"cached_input_tokens":4000,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":5050},"model_context_window":258400}}}`,
	`{"timestamp":"2026-11-27T08:00:08.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}}`,
	`{"timestamp":"2026-11-27T08:00:08.500Z","type":"event_msg","payload":{"type":"agent_message","message":"done"}}`,
	`{"timestamp":"2026-11-27T08:00:09.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":10100,"cached_input_tokens":9000,"output_tokens":53,"reasoning_output_tokens":0,"total_tokens":10153},"last_token_usage":{"input_tokens":5100,"cached_input_tokens":5000,"output_tokens":3,"reasoning_output_tokens":0,"total_tokens":5103},"model_context_window":258400}}}`,
	`{"timestamp":"2026-11-27T08:00:10.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","completed_at":1795000010,"duration_ms":4800,"last_agent_message":"done"}}`,
}

// writeClaude writes lines as a session in a Claude projects directory and
// returns that directory.
func writeClaude(t *testing.T, lines []string) string {
	t.Helper()
	projects := t.TempDir()
	dir := filepath.Join(projects, "-work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "S.jsonl"), lines)
	return projects
}

func writeCodex(t *testing.T, lines []string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "rollout-2026-11-27T08-00-00-019e9999-1111-7000-8000-aaaabbbbcccc.jsonl"), lines)
	return dir
}

// writeOpenCode writes a store holding a run of Prompt in the shape OpenCode 2
// records it, plus extra, and returns its path.
func writeOpenCode(t *testing.T, extra func(*opencodetest.Store, time.Time)) string {
	t.Helper()
	at := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	store := opencodetest.New(t, t.TempDir())
	store.Session("ses_1", "", "/work", at)
	store.User("ses_1", Prompt, at.Add(time.Second))
	store.Assistant("ses_1", at.Add(2*time.Second), "", opencodetest.Tool{
		Name: "shell", Input: map[string]string{"command": "echo " + Marker}, Output: Marker + "\n",
		Start: at.Add(3 * time.Second), End: at.Add(4 * time.Second),
	})
	store.Assistant("ses_1", at.Add(5*time.Second), "done")
	if extra != nil {
		extra(store, at)
	}
	return store.Path
}

func write(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, source vendors.Slug, path string, opts Options) Result {
	t.Helper()
	find := map[vendors.Slug]func(string, time.Time) ([]collector.Session, error){
		vendors.ClaudeCode: ClaudeSessions, vendors.Codex: CodexSessions, vendors.OpenCode: OpenCodeSessions,
	}[source]
	list, err := find(path, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("found %d sessions, want 1", len(list))
	}
	return Check(source, list, opts)
}

func problems(r Result) string {
	var texts []string
	for _, p := range r.Problems {
		texts = append(texts, p.Text)
	}
	return strings.Join(texts, "\n")
}

func TestScriptedSessionsPass(t *testing.T) {
	for _, tc := range []struct {
		source  vendors.Slug
		path    string
		version string
	}{
		{vendors.ClaudeCode, writeClaude(t, claudeScripted), "2.1.400"},
		{vendors.Codex, writeCodex(t, codexScripted), "0.180.0"},
		{vendors.OpenCode, writeOpenCode(t, nil), "2.4.6"},
	} {
		r := check(t, tc.source, tc.path, Options{Scripted: true})
		if r.Failed() {
			t.Errorf("%s: unexpected problems:\n%s", tc.source, problems(r))
		}
		if r.Versions[tc.version] != 1 {
			t.Errorf("%s: versions = %v, want %s", tc.source, r.Versions, tc.version)
		}
	}
}

// A record of a type the reader does not know is left out of the session
// without failing it, so the check is what reports it.
func TestUnknownRecordTypesAreProblems(t *testing.T) {
	claude := check(t, vendors.ClaudeCode, writeClaude(t, append(append([]string{}, claudeScripted...),
		`{"type":"brand-new-record","sessionId":"S"}`)), Options{})
	if got := problems(claude); !strings.Contains(got, "unrecognised type/brand-new-record") {
		t.Errorf("Claude problems = %q", got)
	}
	codex := check(t, vendors.Codex, writeCodex(t, append(append([]string{}, codexScripted...),
		`{"timestamp":"2026-11-27T08:00:11.000Z","type":"event_msg","payload":{"type":"brand_new_event"}}`)), Options{})
	if got := problems(codex); !strings.Contains(got, "unknown/event_msg/brand_new_event") {
		t.Errorf("Codex problems = %q", got)
	}
}

// A field the reader looks for in the wrong place comes out empty, which only
// the scripted session's requirements notice.
func TestScriptedSessionMissingAFieldFails(t *testing.T) {
	renamed := make([]string, len(claudeScripted))
	for i, line := range claudeScripted {
		renamed[i] = strings.ReplaceAll(line, `"usage":`, `"usage_v2":`)
	}
	path := writeClaude(t, renamed)
	if r := check(t, vendors.ClaudeCode, path, Options{}); r.Failed() {
		t.Fatalf("reading alone should pass: %s", problems(r))
	}
	r := check(t, vendors.ClaudeCode, path, Options{Scripted: true})
	if got := problems(r); !strings.Contains(got, "the input and output tokens of a model invocation") {
		t.Errorf("problems = %q", got)
	}

	noOutput := append([]string{}, claudeScripted...)
	noOutput[2] = strings.NewReplacer(`"content":"baum-transcript-check"`, `"text":"baum-transcript-check"`,
		`"stdout":`, `"out":`).Replace(noOutput[2])
	r = check(t, vendors.ClaudeCode, writeClaude(t, noOutput), Options{Scripted: true})
	if got := problems(r); !strings.Contains(got, "the shell tool call's output") {
		t.Errorf("problems = %q", got)
	}
}

// A shell call the sandbox refused is recorded with an error result: it
// passes only where the run allows a refusal, and only with the result there.
func TestScriptedSessionRefusedToolCall(t *testing.T) {
	refused := append([]string{}, claudeScripted...)
	refused[2] = strings.NewReplacer(`"is_error":false`, `"is_error":true`,
		`"content":"baum-transcript-check"`, `"content":"sandbox refused"`).Replace(refused[2])
	path := writeClaude(t, refused)
	if got := problems(check(t, vendors.ClaudeCode, path, Options{Scripted: true})); !strings.Contains(got, "shell tool call failed") {
		t.Errorf("problems = %q", got)
	}
	if r := check(t, vendors.ClaudeCode, path, Options{Scripted: true, ToolMayBeRefused: true}); r.Failed() {
		t.Errorf("a refused call should pass: %s", problems(r))
	}
	noResult := append([]string{}, claudeScripted[:2]...)
	noResult = append(noResult, claudeScripted[3])
	r := check(t, vendors.ClaudeCode, writeClaude(t, noResult), Options{Scripted: true, ToolMayBeRefused: true})
	if got := problems(r); !strings.Contains(got, "the shell tool call's result") {
		t.Errorf("problems = %q", got)
	}
}

// A transcript the reader rejects is reported with the version that wrote it,
// and the report names no path.
func TestUnreadableTranscriptIsReportedWithoutItsPath(t *testing.T) {
	broken := append([]string{}, claudeScripted...)
	broken[1] = strings.Replace(broken[1], `"uuid":"a1",`, ``, 1)
	path := writeClaude(t, broken)
	r := check(t, vendors.ClaudeCode, path, Options{})
	if got := problems(r); !strings.Contains(got, "does not map") || !strings.Contains(got, "no uuid") {
		t.Fatalf("problems = %q", got)
	}
	if r.Problems[0].Versions[0] != "2.1.400" {
		t.Errorf("versions = %v, want the transcript's", r.Problems[0].Versions)
	}
	var out bytes.Buffer
	if err := Write(&out, []Result{r}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), path) || strings.Contains(out.String(), "echo") {
		t.Errorf("the report names a path or transcript content:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "claude_code: FAIL: 1 sessions") {
		t.Errorf("report:\n%s", out.String())
	}
}

// A message type the OpenCode mapper leaves out as context is reported unless
// it is one baum knows to carry no model call.
func TestOpenCodeUnknownMessageTypesAreProblems(t *testing.T) {
	path := writeOpenCode(t, func(store *opencodetest.Store, at time.Time) {
		store.Message("ses_1", "idle", at.Add(6*time.Second), map[string]any{})
		store.Message("ses_1", "brand-new-message", at.Add(7*time.Second), map[string]any{})
	})
	r := check(t, vendors.OpenCode, path, Options{})
	got := problems(r)
	if !strings.Contains(got, "context/brand-new-message") || strings.Contains(got, "context/idle") {
		t.Errorf("problems = %q", got)
	}
	if r.Problems[0].Versions[0] != "2.4.6" {
		t.Errorf("versions = %v, want the session row's", r.Problems[0].Versions)
	}
}

// A shell call without the marker's output fails the scripted check.
func TestOpenCodeScriptedSessionMissingOutputFails(t *testing.T) {
	at := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	store := opencodetest.New(t, t.TempDir())
	store.Session("ses_1", "", "/work", at)
	store.User("ses_1", Prompt, at.Add(time.Second))
	store.Assistant("ses_1", at.Add(2*time.Second), "done", opencodetest.Tool{
		Name: "shell", Input: map[string]string{"command": "echo " + Marker}, Output: "nothing",
		Start: at.Add(3 * time.Second), End: at.Add(4 * time.Second),
	})
	r := check(t, vendors.OpenCode, store.Path, Options{Scripted: true})
	if got := problems(r); !strings.Contains(got, "the shell tool call's output") {
		t.Errorf("problems = %q", got)
	}
}

func TestAntigravityReportsUnreadFieldsAndSubagentProblems(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "antigravity-cli")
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
INSERT INTO conversation_summaries VALUES ('conv-root', 'Root', 3, '2026-12-11 16:00:00+00:00', '["file:///work"]', 'CASCADE_RUN_STATUS_IDLE', '', '', 'antigravity-cli');
INSERT INTO conversation_summaries VALUES ('conv-child', 'Child', 2, '2026-12-11 16:00:01+00:00', '["file:///work"]', 'CASCADE_RUN_STATUS_IDLE', 'research', 'conv-root', 'antigravity-cli');
`)
	if err != nil {
		t.Fatal(err)
	}
	write := func(id, content string) {
		logs := filepath.Join(appDir, "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(logs, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("conv-root",
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T16:00:00Z","content":"hi","brand_new_key":1}`+"\n"+
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T16:00:01Z","tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"research"}}]}`+"\n"+
			`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-11T16:00:02Z","content":"{\"conversationId\":\"conv-child\"}"}`+"\n")
	write("conv-child",
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T16:00:02Z","content":"sub"}`+"\n"+
			`{"step_index":1,"source":"MODEL","type":"BRAND_NEW_STEP","status":"DONE","created_at":"2026-12-11T16:00:03Z","sub_new_key":true}`+"\n")

	list, err := AntigravitySessions(appDir, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("sessions = %d, want 1", len(list))
	}
	r := Check(vendors.Antigravity, list, Options{})
	if r.UnreadFields["brand_new_key"] != 1 || r.UnreadFields["sub_new_key"] != 1 {
		t.Fatalf("UnreadFields = %+v, want brand_new_key=1 and sub_new_key=1", r.UnreadFields)
	}
	if got := problems(r); !strings.Contains(got, "unknown/brand_new_step") {
		t.Fatalf("problems = %q, want subagent unknown/brand_new_step", got)
	}
}
