//go:build !windows

package hookcli

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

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

// runOpenCodeRequest runs app-request as the plugin does: the request as
// one line, the input left open while it waits (closed when the test ends).
func runOpenCodeRequest(t *testing.T, payload string) (string, string, error) {
	t.Helper()
	in, out := io.Pipe()
	t.Cleanup(func() { _ = out.Close() })
	go func() { _, _ = out.Write([]byte(payload + "\n")) }()
	var stdout, stderr strings.Builder
	err := runContext(context.Background(), []string{"hooks", "agent", "--user", "opencode", "app-request"}, in, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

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
			stdout, _, err := runOpenCodeRequest(t, tt.payload)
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
		if _, _, err := runOpenCodeRequest(t, payload); err != nil {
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

	for name, tt := range map[string]struct{ payload, want string }{
		// A command OpenCode could not analyse asks for every directory and
		// says why.
		"anywhere": {strings.Replace(openCodeExternalRequest, `["/etc/*"]`, `["*"]`, 1),
			`[{"label":"Outside the project","value":"Anywhere: OpenCode could not tell which directories","code":true}]`},
		"why it asks": {`{"session_id":"ses_1","permission":{"id":"per_4","action":"shell","resources":["eval \"$X\""],"metadata":{"reason":"dynamic command"}},` +
			`"tool":{"name":"shell","input":{"command":"eval \"$X\""}}}`,
			`[{"label":"Command","value":"eval \"$X\"","code":true},{"label":"Why OpenCode asks","value":"dynamic command"}]`},
		// What the request approves is shown when the call's command does
		// not show it.
		"other commands": {`{"session_id":"ses_1","permission":{"id":"per_5","action":"shell","resources":["rm -rf /"]},"tool":{"name":"shell","input":{"command":"ls"}}}`,
			`[{"label":"Command","value":"ls","code":true},{"label":"Approves","value":"rm -rf /","code":true}]`},
		// Without a patch for every file, the call's input is shown too.
		"a write without a diff": {`{"session_id":"ses_1","permission":{"id":"per_6","action":"edit","resources":["a.txt"]},"tool":{"name":"write","input":{"path":"a.txt","content":"hello"}}}`,
			`[{"label":"Files","value":"a.txt","code":true},{"label":"Input of write","value":"{\"content\":\"hello\",\"path\":\"a.txt\"}","code":true}]`},
		"a patch missing a file": {`{"session_id":"ses_1","permission":{"id":"per_7","action":"edit","resources":["a.txt","b.txt"],` +
			`"metadata":{"files":[{"file":"a.txt","patch":"+a"}]}},"tool":{"name":"patch","input":{"patchText":"P"}}}`,
			`[{"label":"Files","value":"a.txt\nb.txt","code":true},{"label":"Change","value":"+a","code":true},{"label":"Input of patch","value":"{\"patchText\":\"P\"}","code":true}]`},
	} {
		if got := rows(run(tt.payload)); got != tt.want {
			t.Errorf("%s: rows = %s\nwant   %s", name, got, tt.want)
		}
	}

	ask = run(openCodeQuestion)
	if ask.Kind != "question" || ask.Tool != "question" || ask.AgentID != "ses_2" || len(ask.Input) != 0 || len(ask.Questions) != 2 ||
		ask.Questions[0].Question != "Which colour?" || ask.Questions[0].Header != "Colour" || ask.Questions[0].MultiSelect ||
		ask.Questions[0].Options[0] != (agentrequests.Option{Label: "Red", Description: "warm"}) || !ask.Questions[1].MultiSelect {
		t.Fatalf("ask = %+v", ask)
	}
}

// The input's end withdraws a waiting request (the plugin closes it when
// OpenCode settled the request, and it ends with the server on any OS), and
// a request whose line never ended is not shown.
func TestOpenCodeRequestEndsWithItsInput(t *testing.T) {
	paths := useTestHookDaemon(t)
	t.Chdir(t.TempDir())
	fake := startFakeAppDaemon(t, paths)
	fake.mu.Lock()
	fake.hold, fake.gone = true, make(chan struct{})
	fake.mu.Unlock()
	in, out := io.Pipe()
	done := make(chan string, 1)
	go func() {
		var stdout strings.Builder
		_ = runContext(context.Background(), []string{"hooks", "agent", "--user", "opencode", "app-request"}, in, &stdout, io.Discard)
		done <- stdout.String()
	}()
	if _, err := out.Write([]byte(openCodeShellRequest + "\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		asked := len(fake.asks)
		fake.mu.Unlock()
		if asked == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never asked")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = out.Close()
	select {
	case stdout := <-done:
		if stdout != "" {
			t.Fatalf("stdout = %q", stdout)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not end with its input")
	}
	select {
	case <-fake.gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not withdrawn")
	}

	fake.mu.Lock()
	fake.hold = false
	fake.mu.Unlock()
	stdout, _, err := runCLIWithInput(t, openCodeShellRequest, "hooks", "agent", "--user", "opencode", "app-request")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if err != nil || stdout != "" || len(fake.asks) != 1 {
		t.Fatalf("an unended line: stdout = %q, err = %v, asks = %d", stdout, err, len(fake.asks))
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
			stdout, _, err := runOpenCodeRequest(t, payload)
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if err != nil || stdout != "" || len(fake.asks) != 0 {
				t.Fatalf("stdout = %q, err = %v, asks = %+v", stdout, err, fake.asks)
			}
		})
	}
}

// A multiselect answered with options and typed text, which the app sends
// joined, gives OpenCode each choice on its own; a form whose options are
// the only answers stays in OpenCode, as the app always offers typed ones.
func TestOpenCodeQuestionAnswers(t *testing.T) {
	if _, ok := parseOpenCodeRequest([]byte(strings.ReplaceAll(openCodeQuestion, `"custom":true`, `"custom":false`))); ok {
		t.Fatal("a form limited to its options was sent to the app")
	}
	prompt, ok := parseOpenCodeRequest([]byte(openCodeQuestion))
	if !ok {
		t.Fatal("question not parsed")
	}
	for text, want := range map[string]string{
		"x, z":       `{"answer":{"q0":"Red","q1":["x","z"]}}`,
		"z, w, y, x": `{"answer":{"q0":"Red","q1":["z, w","y","x"]}}`,
		"z":          `{"answer":{"q0":"Red","q1":["z"]}}`,
	} {
		out, ok := prompt.output(agentrequests.Decision{Behavior: "allow", Answers: []agentrequests.Answer{{Options: []int{0}}, {Text: text}}})
		if !ok || string(out) != want {
			t.Fatalf("%q: output = %s, %v; want %s", text, out, ok, want)
		}
	}
}
