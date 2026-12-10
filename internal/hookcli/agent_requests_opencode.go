package hookcli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/agentrequests"
	"github.com/baum-ai/baum/internal/daemon"
)

// OpenCode has no hook that waits for an answer: baum's plugin sees a
// permission request (permission.asked) or a question (form.created) as an
// event, keeps OpenCode's own dialog open, and runs `baum hooks agent --user
// opencode app-request` beside the session's other calls with the request
// as its payload. The call shows it in the app, waits, and prints the app's
// answer as OpenCode's reply, which the plugin applies through OpenCode's
// API. When the dialog is answered first, the plugin ends the call, which
// withdraws the request from the app. The call records no event.
const (
	openCodeRequestEvent = "app-request"
	// openCodeHold bounds a request nobody answers. The plugin ends the call
	// sooner when OpenCode settles the request, and when the server goes
	// away (openCodeParentGone).
	openCodeHold = time.Hour
	// openCodeParentPoll is how often the call checks that the OpenCode
	// server that started it still runs.
	openCodeParentPoll = time.Second
)

// openCodeRequest is the plugin's payload: the root session's id (baum
// tracks top-level sessions), the subagent session asking when it is not
// the root, and OpenCode's request with the tool call it belongs to.
type openCodeRequest struct {
	SessionID  string              `json:"session_id"`
	AgentID    string              `json:"agent_id"`
	Permission *openCodePermission `json:"permission"`
	Tool       *openCodeToolCall   `json:"tool"`
	Form       *openCodeForm       `json:"form"`
}

// openCodePermission is OpenCode's Permission.Request.
type openCodePermission struct {
	ID        string                     `json:"id"`
	Action    string                     `json:"action"`
	Resources []string                   `json:"resources"`
	Save      []string                   `json:"save"`
	Metadata  map[string]json.RawMessage `json:"metadata"`
	Message   string                     `json:"message"`
}

// openCodeToolCall is the tool call a permission request belongs to, as the
// plugin saw it called (session.tool.input.started and session.tool.called).
type openCodeToolCall struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// openCodeForm is OpenCode's Form.Info; its question tool asks through one,
// a field per question.
type openCodeForm struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Metadata struct {
		Kind string `json:"kind"`
	} `json:"metadata"`
	Fields []openCodeField `json:"fields"`
}

type openCodeField struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Hidden      bool   `json:"hidden"`
	Custom      bool   `json:"custom"`
	// When makes a field conditional on another's answer; the app cannot
	// show that, so such a form stays in OpenCode.
	When    json.RawMessage `json:"when"`
	Options []struct {
		Value       string `json:"value"`
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

// openCodePrompt is an OpenCode request as the plugin sent it, and what the
// app is shown of it.
type openCodePrompt struct {
	permission *openCodePermission
	form       *openCodeForm
	ask        agentrequests.Ask
}

// answerOpenCode shows the plugin's request in the app and prints OpenCode's
// reply to the app's decision, or nothing.
func answerOpenCode(ctx context.Context, input *hookInput, started time.Time, stdout io.Writer) {
	payload, ok := input.complete(fullInputWait)
	if !ok {
		return
	}
	prompt, ok := parseOpenCodeRequest(payload)
	if !ok {
		return
	}
	paths, err := hookDaemonPaths()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, openCodeHold)
	defer cancel()
	stop := openCodeParentGone(ctx, cancel)
	defer stop()
	ask := prompt.ask
	ask.StartedAt = started.UTC()
	client := &daemon.Client{Paths: paths, Version: version()}
	response, err := client.Wait(ctx, agentrequests.MethodRequest, ask)
	if err != nil || !response.OK {
		return
	}
	var decision agentrequests.Decision
	if json.Unmarshal(response.Result, &decision) != nil {
		return
	}
	if out, ok := prompt.output(decision); ok {
		_, _ = stdout.Write(append(out, '\n'))
	}
}

// openCodeParentGone ends the wait when the process that started the call,
// the OpenCode server, goes away: the plugin starts it detached, so nothing
// else would end a request whose server crashed.
func openCodeParentGone(ctx context.Context, cancel context.CancelFunc) func() {
	parent := os.Getppid()
	if parent <= 1 {
		return func() {}
	}
	ticker := time.NewTicker(openCodeParentPoll)
	done := make(chan struct{})
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				if os.Getppid() != parent {
					cancel()
					return
				}
			}
		}
	}()
	return func() { close(done) }
}

// parseOpenCodeRequest reads the plugin's payload: a permission request, or
// a question form of OpenCode's question tool. Other forms (an MCP server's,
// a sign-in's) and fields the app cannot ask stay in OpenCode.
func parseOpenCodeRequest(payload []byte) (*openCodePrompt, bool) {
	var request openCodeRequest
	if json.Unmarshal(payload, &request) != nil || request.SessionID == "" {
		return nil, false
	}
	p := &openCodePrompt{ask: agentrequests.Ask{Agent: agentrequests.AgentOpenCode, SessionID: request.SessionID, AgentID: request.AgentID}}
	switch {
	case request.Permission != nil && request.Form == nil:
		permission := request.Permission
		if permission.ID == "" || permission.Action == "" {
			return nil, false
		}
		p.permission = permission
		p.ask.Kind = agentrequests.KindPermission
		p.ask.Tool = permission.Action
		p.ask.Input = openCodeRows(permission, request.Tool)
		if len(permission.Save) > 0 {
			p.ask.Suggestions = []string{"Always allow " + permission.Action + " " + strings.Join(permission.Save, ", ") + " in this project"}
		}
		// A permission request too long for the daemon's line is never
		// sent shortened.
		if !boundAsk(&p.ask) {
			return nil, false
		}
	case request.Form != nil && request.Permission == nil:
		form := request.Form
		if form.ID == "" || form.Metadata.Kind != "question" || len(form.Fields) == 0 || len(form.Fields) > agentrequests.MaxQuestions {
			return nil, false
		}
		p.form = form
		p.ask.Kind = agentrequests.KindQuestion
		p.ask.Tool = "question"
		for _, field := range form.Fields {
			if field.Key == "" || field.Hidden || !emptyJSON(field.When) || (field.Type != "string" && field.Type != "multiselect") || len(field.Options) > agentrequests.MaxOptions {
				return nil, false
			}
			text := field.Description
			if text == "" {
				text = field.Title
			}
			shown := agentrequests.Question{Question: cutText(text, maxAskLabel), Header: cutText(field.Title, maxAskLabel), MultiSelect: field.Type == "multiselect"}
			for _, o := range field.Options {
				label := o.Label
				if label == "" {
					label = o.Value
				}
				shown.Options = append(shown.Options, agentrequests.Option{Label: cutText(label, maxAskLabel), Description: cutText(o.Description, maxAskLabel)})
			}
			p.ask.Questions = append(p.ask.Questions, shown)
		}
		boundAsk(&p.ask)
	default:
		return nil, false
	}
	return p, true
}

// openCodeRows describe what approving a permission request allows: what
// it is for (the command a shell call runs, the files an edit writes, the
// directories outside the project, the URL), the change an edit makes,
// then the rest of the tool call's input, so nothing the approval covers
// goes unshown.
func openCodeRows(permission *openCodePermission, tool *openCodeToolCall) []agentrequests.Row {
	var rows []agentrequests.Row
	row := func(label, value string, code bool) {
		if value != "" {
			rows = append(rows, agentrequests.Row{Label: label, Value: value, Code: code})
		}
	}
	var input map[string]json.RawMessage
	toolName := ""
	if tool != nil {
		toolName = tool.Name
		_ = json.Unmarshal(tool.Input, &input)
	}
	resources := strings.Join(permission.Resources, "\n")
	if len(permission.Resources) == 1 && permission.Resources[0] == "*" {
		resources = ""
	}
	// shown are the members of the tool's input a row already shows; nil
	// leaves the input out, as an edit's diff shows all of it.
	shown := map[string]bool{}
	switch permission.Action {
	case "shell":
		if command := memberText(input, "command"); command != "" && toolName == "shell" {
			row("Command", command, true)
			shown["command"] = true
		} else {
			row("Command", resources, true)
		}
	case "edit":
		row("Files", resources, true)
		row("Change", openCodeDiff(permission.Metadata), true)
		if toolName == "edit" || toolName == "write" || toolName == "patch" {
			shown = nil
		}
	case "external_directory":
		row("Outside the project", resources, true)
	case "read":
		row("File", resources, true)
	case "webfetch":
		row("URL", resources, true)
	default:
		row("Resources", resources, true)
	}
	if permission.Message != "" {
		row("Note", permission.Message, false)
	}
	if shown == nil || tool == nil {
		return rows
	}
	if toolName == "shell" {
		for _, member := range []string{"workdir", "timeout", "background"} {
			if value := memberScalar(input, member); value != "" && value != "false" {
				label := map[string]string{"workdir": "Directory", "timeout": "Timeout (ms)", "background": "Background"}[member]
				row(label, value, member == "workdir")
				shown[member] = true
			} else if value == "false" {
				shown[member] = true
			}
		}
	}
	other := map[string]json.RawMessage{}
	for name, value := range input {
		if !shown[name] && !emptyJSON(value) {
			other[name] = value
		}
	}
	label := "Tool input"
	if toolName != "" && toolName != permission.Action {
		label = "Input of " + toolName
	}
	switch {
	case input == nil && len(tool.Input) > 0 && !emptyJSON(tool.Input):
		row(label, string(tool.Input), true)
	case len(other) > 0:
		if encoded, err := encodeJSON(other); err == nil {
			row(label, string(encoded), true)
		}
	}
	return rows
}

// openCodeDiff is the change an edit request shows: its unified diff, or
// the patches of the files it changes.
func openCodeDiff(metadata map[string]json.RawMessage) string {
	var diff string
	if json.Unmarshal(metadata["diff"], &diff) == nil && strings.TrimSpace(diff) != "" {
		return diff
	}
	var files []struct {
		Patch string `json:"patch"`
	}
	if json.Unmarshal(metadata["files"], &files) != nil {
		return ""
	}
	patches := make([]string, 0, len(files))
	for _, file := range files {
		if file.Patch != "" {
			patches = append(patches, strings.TrimRight(file.Patch, "\n"))
		}
	}
	return strings.Join(patches, "\n")
}

// output is OpenCode's reply to the app's decision, which the plugin
// applies: {"decision","message"} for a permission request (once, always
// or reject) and {"answer"} or {"cancel","message"} for a question; false
// when it decides nothing.
func (p *openCodePrompt) output(d agentrequests.Decision) ([]byte, bool) {
	var reply map[string]any
	switch {
	case d.Behavior == agentrequests.BehaviorDeny && p.permission != nil:
		// With a message the model reads why and goes on, as Claude Code's
		// does; without one OpenCode would end the step.
		reply = map[string]any{"decision": "reject", "message": deniedMessage}
	case d.Behavior == agentrequests.BehaviorDeny:
		reply = map[string]any{"cancel": true, "message": declinedMessage}
	case d.Behavior != agentrequests.BehaviorAllow:
		return nil, false
	case p.permission != nil:
		reply = map[string]any{"decision": "once"}
		if d.Suggestion != nil {
			if *d.Suggestion != 0 || len(p.permission.Save) == 0 {
				return nil, false
			}
			reply["decision"] = "always"
		}
	default:
		answer, ok := p.answer(d.Answers)
		if !ok {
			return nil, false
		}
		reply = map[string]any{"answer": answer}
	}
	out, err := encodeJSON(reply)
	return out, err == nil
}

// answer is the form's answer to the app's: each field's chosen option's
// value (a list of them for a multiselect), or the person's own text where
// the field takes one.
func (p *openCodePrompt) answer(given []agentrequests.Answer) (map[string]any, bool) {
	if p.form == nil || len(given) != len(p.form.Fields) {
		return nil, false
	}
	answer := make(map[string]any, len(given))
	for i, a := range given {
		field := p.form.Fields[i]
		values := make([]string, 0, len(a.Options))
		for _, option := range a.Options {
			if option < 0 || option >= len(field.Options) {
				return nil, false
			}
			values = append(values, field.Options[option].Value)
		}
		if len(values) == 0 {
			if a.Text == "" || (!field.Custom && len(field.Options) > 0) {
				return nil, false
			}
			values = append(values, a.Text)
		}
		switch {
		case field.Type == "multiselect":
			answer[field.Key] = values
		case len(values) == 1:
			answer[field.Key] = values[0]
		default:
			return nil, false
		}
	}
	return answer, true
}
