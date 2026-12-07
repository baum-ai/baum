package codexsession

import (
	"testing"

	"github.com/baum-ai/baum/sessions/session"
)

func TestCommandOutputStatus(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       session.ToolStatus
	}{
		{"exec_command success", "Chunk ID: a1\nWall time: 0.0012 seconds\nProcess exited with code 0\nOriginal token count: 5\nOutput:\nbaum-transcript-check\n", session.StatusOK},
		{"exec_command failure", "Chunk ID: a1\nWall time: 0.0500 seconds\nProcess exited with code 1\nOutput:\nbwrap: loopback: Failed RTM_NEWADDR: Operation not permitted\n", session.StatusError},
		{"shell success", "Exit code: 0\nWall time: 0.1 seconds\nOutput:\nok\n", session.StatusOK},
		{"shell refused", "Exit code: -1\nWall time: 0 seconds\nOutput:\n", session.StatusError},
		{"execution error", "execution error: Io(Os { code: 1 })", session.StatusError},
		{"still running", "Chunk ID: a1\nWall time: 10.0000 seconds\nProcess running with session ID 3\nOutput:\n", session.StatusUnknown},
		{"header only after the output", "Output:\nProcess exited with code 0\n", session.StatusUnknown},
		{"plain text", "done", session.StatusUnknown},
		{"malformed code", "Exit code: x\nOutput:\n", session.StatusUnknown},
	} {
		if got := commandOutputStatus(tc.text); got != tc.want {
			t.Errorf("%s: commandOutputStatus = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Codex 0.172 and later keep no exec_command_end in a legacy-history rollout,
// so a command's status comes from the output text it returned to the model.
func TestCommandStatusWithoutCompletionEvent(t *testing.T) {
	lines := basicStart()
	lines = append(lines,
		envelope("2026-08-01T12:00:04Z", "response_item", `{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"echo ok\"}","call_id":"ok"}`),
		envelope("2026-08-01T12:00:05Z", "response_item", `{"type":"function_call_output","call_id":"ok","output":"Chunk ID: a\nWall time: 0.0010 seconds\nProcess exited with code 0\nOutput:\nok\n"}`),
		envelope("2026-08-01T12:00:06Z", "response_item", `{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"echo refused\"}","call_id":"refused"}`),
		envelope("2026-08-01T12:00:07Z", "response_item", `{"type":"function_call_output","call_id":"refused","output":"Chunk ID: b\nWall time: 0.0100 seconds\nProcess exited with code 1\nOutput:\nbwrap: loopback: Failed RTM_NEWADDR: Operation not permitted\n"}`),
		envelope("2026-08-01T12:00:08Z", "event_msg", `{"type":"task_complete","turn_id":"turn"}`),
	)
	graph, report := buildLines(t, lines...)
	if !report.Records.Balanced() {
		t.Fatalf("report = %+v", report.Records)
	}
	if got := toolForCall(t, graph, "ok").Status; got != session.StatusOK {
		t.Errorf("ok status = %q, want ok", got)
	}
	if got := toolForCall(t, graph, "refused").Status; got != session.StatusError {
		t.Errorf("refused status = %q, want error", got)
	}
	if err := session.Validate(graph); err != nil {
		t.Fatalf("graph is invalid: %v", err)
	}
}
