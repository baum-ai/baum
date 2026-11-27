package transcriptcheck

import (
	"strings"

	"github.com/baum-ai/baum/sessions/session"
)

// scriptedProblems checks the graph of a run of Prompt: one human prompt, a
// model reply that calls a shell tool, its output, and a final message. Each
// requirement is a field the desktop app shows or counts with; one that comes
// out empty means the reader no longer finds it where the harness now writes
// it.
func scriptedProblems(g *session.Graph, opts Options) []string {
	var problems []string
	missing := func(what string) { problems = append(problems, "missing from the scripted session: "+what) }

	root := g.Root()
	if root == nil {
		return []string{"missing from the scripted session: the session itself"}
	}
	if root.StartedAt == nil {
		missing("the session's start time")
	}
	if root.WorkingDir == nil || *root.WorkingDir == "" {
		missing("the session's working directory")
	}

	prompt := false
	for _, input := range g.UserInputs {
		if input.Origin == session.OriginHuman && input.Kind == session.KindPrompt && strings.Contains(input.Text, Marker) {
			prompt = true
			if input.TriggeredAt == nil {
				missing("the prompt's time")
			}
		}
	}
	if !prompt {
		missing("the prompt, as a human prompt with its text")
	}

	if len(g.ModelInvocations) == 0 {
		missing("a model invocation")
	}
	model, tokens := false, false
	for _, inv := range g.ModelInvocations {
		model = model || (inv.Model != nil && *inv.Model != "")
		tokens = tokens || (inv.InputTokens+inv.CacheReadTokens+inv.CacheWriteTokens > 0 && inv.OutputTokens > 0)
	}
	if len(g.ModelInvocations) > 0 && !model {
		missing("the model of a model invocation")
	}
	if len(g.ModelInvocations) > 0 && !tokens {
		missing("the input and output tokens of a model invocation")
	}

	reply := false
	for _, message := range g.AssistantMessages {
		reply = reply || (message.Text != nil && strings.TrimSpace(*message.Text) != "")
	}
	if !reply {
		missing("an assistant message with text")
	}

	var shell *session.ToolUse
	for i, use := range g.ToolUses {
		if use.Verb == session.VerbExecute && strings.Contains(string(use.Input), Marker) {
			shell = &g.ToolUses[i]
			break
		}
	}
	if shell == nil {
		missing("the shell tool call, as an execute tool use with its command")
		return problems
	}
	var result *session.ToolResult
	for i := range g.ToolResults {
		if g.ToolResults[i].ToolUseID == shell.ID {
			result = &g.ToolResults[i]
		}
	}
	switch {
	case result == nil:
		missing("the shell tool call's result")
	case result.Status == session.StatusError && opts.ToolMayBeRefused:
	case result.Status == session.StatusError:
		problems = append(problems, "the scripted session's shell tool call failed")
	case !strings.Contains(output(result), Marker):
		missing("the shell tool call's output")
	}
	return problems
}

// output is the tool result's text as the desktop app shows it.
func output(r *session.ToolResult) string {
	if r.OutputText != nil {
		return *r.OutputText
	}
	return ""
}
