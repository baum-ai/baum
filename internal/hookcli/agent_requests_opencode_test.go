//go:build !windows

package hookcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/agentrequests"
)

const (
	openCodeShellRequest = `{"session_id":"ses_1","cwd":"/r","transcript_path":"/d/opencode.db","hook_event_name":"permission.asked",` +
		`"permission":{"id":"per_1","sessionID":"ses_1","action":"shell","resources":["rm -rf build"],"save":["rm *"],"source":{"type":"tool","messageID":"msg_1","id":"call_1"}},` +
		`"tool":{"name":"shell","input":{"command":"rm -rf build","workdir":"/r/sub","timeout":5000,"background":false,"description":"Clean"}}}`
	openCodeEditRequest = `{"session_id":"ses_1","hook_event_name":"permission.asked",` +
		`"permission":{"id":"per_2","sessionID":"ses_1","action":"edit","resources":["src/a.go"],"save":["src/*"],` +
		`"metadata":{"files":[{"file":"src/a.go","patch":"--- a\n+++ b\n@@ -1 +1 @@\n-x\n+y\n","additions":1,"deletions":1,"status":"modified"}]}},` +
		`"tool":{"name":"edit","input":{"filePath":"src/a.go","oldString":"x","newString":"y"}}}`
	openCodeExternalRequest = `{"session_id":"ses_1","hook_event_name":"permission.asked",` +
		`"permission":{"id":"per_3","sessionID":"ses_1","action":"external_directory","resources":["/etc/*"]}}`
	openCodeQuestion = `{"session_id":"ses_1","agent_id":"ses_2","hook_event_name":"form.created","form":{"id":"frm_1","sessionID":"ses_2","title":"Questions",` +
		`"metadata":{"kind":"question","tool":{"messageID":"msg_1","id":"call_2"}},"fields":[` +
		`{"key":"q0","type":"string","title":"Colour","description":"Which colour?","custom":true,"options":[{"value":"Red","label":"Red","description":"warm"},{"value":"Blue","label":"Blue"}]},` +
		`{"key":"q1","type":"multiselect","title":"Parts","description":"Which parts?","custom":true,"options":[{"value":"x","label":"x"},{"value":"y","label":"y"}]}]}}`
)

// The plugin's app-request call prints OpenCode's reply to the app's
// decision, and records no event: the plugin's other calls do.
func TestOpenCodeRequestPrintsTheReply(t *testing.T) {
	for name, tt := range map[string]struct {
		payload  string
		decision agentrequests.Decision
		want     string
	}{
		"allow":          {openCodeShellRequest, agentrequests.Decision{Behavior: "allow"}, `{"decision":"once"}`},
		"always allow":   {openCodeShellRequest, agentrequests.Decision{Behavior: "allow", Suggestion: index(0)}, `{"decision":"always"}`},
		"no such rule":   {openCodeExternalRequest, agentrequests.Decision{Behavior: "allow", Suggestion: index(0)}, ``},
		"deny":           {openCodeShellRequest, agentrequests.Decision{Behavior: "deny"}, `{"decision":"reject","message":"` + deniedMessage + `"}`},
		"undecided":      {openCodeShellRequest, agentrequests.Decision{}, ``},
		"answer":         {openCodeQuestion, agentrequests.Decision{Behavior: "allow", Answers: []agentrequests.Answer{{Options: []int{1}}, {Options: []int{0, 1}}}}, `{"answer":{"q0":"Blue","q1":["x","y"]}}`},
		"own words":      {openCodeQuestion, agentrequests.Decision{Behavior: "allow", Answers: []agentrequests.Answer{{Text: "green"}, {Options: []int{1}}}}, `{"answer":{"q0":"green","q1":["y"]}}`},
		"one unanswered": {openCodeQuestion, agentrequests.Decision{Behavior: "allow", Answers: []agentrequests.Answer{{Options: []int{1}}}}, ``},
		"declined":       {openCodeQuestion, agentrequests.Decision{Behavior: "deny"}, `{"cancel":true,"message":"` + declinedMessage + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			paths := useTestHookDaemon(t)
			t.Chdir(t.TempDir())
			fake := startFakeAppDaemon(t, paths)
			fake.decision = tt.decision
			stdout, _, err := runCLIWithInput(t, tt.payload, "hooks", "agent", "--user", "opencode", "app-request")
			if err != nil {
				t.Fatal(err)
			}
			if want := tt.want + "\n"; (tt.want == "" && stdout != "") || (tt.want != "" && stdout != want) {
				t.Fatalf("stdout = %q, want %q", stdout, tt.want)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if len(fake.events) != 0 || len(fake.asks) != 1 {
				t.Fatalf("events = %+v, asks = %+v", fake.events, fake.asks)
			}
		})
	}
}

// The app is shown what approving allows: the command a shell call runs
// with its switches, an edit's files and change, a directory outside the
// project, and a question form's fields as questions.
func TestOpenCodeRequestSendsTheDaemonWhatTheAppShows(t *testing.T) {
	paths := useTestHookDaemon(t)
	t.Chdir(t.TempDir())
	fake := startFakeAppDaemon(t, paths)
	run := func(payload string) agentrequests.Ask {
		t.Helper()
		if _, _, err := runCLIWithInput(t, payload, "hooks", "agent", "--user", "opencode", "app-request"); err != nil {
			t.Fatal(err)
		}
		return fake.lastAsk(t)
	}
	rows := func(ask agentrequests.Ask) string {
		data, _ := json.Marshal(ask.Input)
		return string(data)
	}

	ask := run(openCodeShellRequest)
	if ask.Agent != "opencode" || ask.SessionID != "ses_1" || ask.AgentID != "" || ask.Kind != "permission" || ask.Tool != "shell" || ask.StartedAt.IsZero() ||
		len(ask.Suggestions) != 1 || ask.Suggestions[0] != "Always allow shell rm * in this project" {
		t.Fatalf("ask = %+v", ask)
	}
	if got, want := rows(ask), `[{"label":"Command","value":"rm -rf build","code":true},{"label":"Directory","value":"/r/sub","code":true},`+
		`{"label":"Timeout (ms)","value":"5000"},{"label":"Tool input","value":"{\"description\":\"Clean\"}","code":true}]`; got != want {
		t.Fatalf("rows = %s\nwant   %s", got, want)
	}

	ask = run(openCodeEditRequest)
	if got, want := rows(ask), `[{"label":"Files","value":"src/a.go","code":true},{"label":"Change","value":"--- a\n+++ b\n@@ -1 +1 @@\n-x\n+y","code":true}]`; ask.Tool != "edit" || got != want {
		t.Fatalf("rows = %s\nwant   %s", got, want)
	}

	ask = run(openCodeExternalRequest)
	if got, want := rows(ask), `[{"label":"Outside the project","value":"/etc/*","code":true}]`; ask.Tool != "external_directory" || len(ask.Suggestions) != 0 || got != want {
		t.Fatalf("ask = %+v", ask)
	}

	ask = run(openCodeQuestion)
	if ask.Kind != "question" || ask.Tool != "question" || ask.AgentID != "ses_2" || len(ask.Input) != 0 || len(ask.Questions) != 2 ||
		ask.Questions[0].Question != "Which colour?" || ask.Questions[0].Header != "Colour" || ask.Questions[0].MultiSelect ||
		ask.Questions[0].Options[0] != (agentrequests.Option{Label: "Red", Description: "warm"}) || !ask.Questions[1].MultiSelect {
		t.Fatalf("ask = %+v", ask)
	}
}

// Forms the app cannot ask, and payloads that are not a request, stay in
// OpenCode.
func TestOpenCodeRequestsTheAppCannotShow(t *testing.T) {
	for name, payload := range map[string]string{
		"an MCP form":         strings.Replace(openCodeQuestion, `"kind":"question"`, `"kind":"mcp"`, 1),
		"a number field":      strings.Replace(openCodeQuestion, `"type":"string"`, `"type":"number"`, 1),
		"a conditional field": strings.Replace(openCodeQuestion, `"key":"q1",`, `"key":"q1","when":[{"key":"q0","op":"eq","value":"Red"}],`, 1),
		"no session":          strings.Replace(openCodeShellRequest, `"session_id":"ses_1",`, ``, 1),
		"no request":          `{"session_id":"ses_1","hook_event_name":"permission.asked"}`,
		"a value past the line": `{"session_id":"ses_1","permission":{"id":"per_1","action":"edit","resources":["a"],"metadata":{"diff":"` +
			strings.Repeat("x", maxAskBytes) + `"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			paths := useTestHookDaemon(t)
			t.Chdir(t.TempDir())
			fake := startFakeAppDaemon(t, paths)
			fake.decision = agentrequests.Decision{Behavior: "allow"}
			stdout, _, err := runCLIWithInput(t, payload, "hooks", "agent", "--user", "opencode", "app-request")
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if err != nil || stdout != "" || len(fake.asks) != 0 {
				t.Fatalf("stdout = %q, err = %v, asks = %+v", stdout, err, fake.asks)
			}
		})
	}
}
