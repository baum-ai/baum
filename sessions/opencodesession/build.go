// Package opencodesession maps an OpenCode session tree
// (opencodetranscript) into the normalised session.Graph.
//
// A user message opens a turn; each assistant message is one model call in
// it, and its content entries are its text and tool calls. A subagent is a
// session of its own, linked to its parent by the parent's subagent (OpenCode
// 2) or task (OpenCode 1) tool call. OpenCode 2 runs subagents in the
// background: the call returns at once and the subagent's report comes back
// later as a synthetic message, which opens an agent turn of its own.
//
// Every message is accounted for: mapped, or discarded with a reason.
package opencodesession

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/session"
	"github.com/baum-ai/baum/sessions/traceprocessing"
	"github.com/baum-ai/baum/sessions/vendors"
)

const vendor = string(vendors.OpenCode)

// Report accounts for every message read and every row emitted.
type Report struct {
	Sessions int                                  `json:"sessions"`
	Rows     traceprocessing.ReportRows           `json:"rows"`
	Messages traceprocessing.ProvenanceAccounting `json:"messages"`
	Notes    []string                             `json:"notes,omitempty"`
}

func (r *Report) discard(reason string, count int) {
	traceprocessing.AddDiscard(&r.Messages.Discarded, reason, count)
}

func (r *Report) note(format string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, args...))
}

// SessionID is the graph id of the OpenCode session with this id.
func SessionID(openCodeID string) string {
	return session.MintID("session", vendor, openCodeID)
}

// Build maps a tree. The graph holds the top-level session and every
// subagent session that can be linked to the tool call that started it.
func Build(tree *opencodetranscript.Tree) (*session.Graph, *Report, error) {
	root := tree.Root()
	if root == nil {
		return nil, nil, fmt.Errorf("OpenCode tree has no root session")
	}
	b := &builder{graph: &session.Graph{}, report: &Report{}, mapped: map[string]*sessionState{}}
	for _, s := range tree.Sessions {
		b.report.Messages.Total += len(s.Messages)
	}
	for _, s := range tree.Sessions {
		if err := b.session(s, s == root); err != nil {
			return nil, nil, fmt.Errorf("session %s: %w", s.ID, err)
		}
	}
	b.report.Rows = traceprocessing.TallyRows(b.graph).ReportRows()
	b.report.Sessions = len(b.graph.Sessions)
	return b.graph, b.report, nil
}

type builder struct {
	graph  *session.Graph
	report *Report
	// mapped are the sessions in the graph so far, by OpenCode id.
	mapped map[string]*sessionState
}

type sessionState struct {
	b      *builder
	source *opencodetranscript.Session
	// id is the session's graph id; child is set for a subagent session.
	id    string
	child bool
	ids   traceprocessing.IDNamespace
	// inputID is the open turn's user input.
	inputID string
	inputs  int
	// lastInvocation is the latest model call of the open turn.
	lastInvocation string
	// spawns are this session's subagent tool calls by the child session
	// they started.
	spawns map[string]string
	times  traceprocessing.TimeBounds
}

func (b *builder) session(source *opencodetranscript.Session, top bool) error {
	row := session.Session{ID: SessionID(source.ID), Outcome: session.OutcomeUnknown}
	if !top {
		parent := b.mapped[source.ParentID]
		toolUse := ""
		if parent != nil {
			toolUse = parent.spawns[source.ID]
		}
		if toolUse == "" {
			// A child without the call that started it cannot be placed in the
			// graph; its parent is still mapped.
			b.report.note("subagent session %s has no tool call in its parent that started it and is not stored", source.ID)
			b.report.discard("subagent/unlinked", len(source.Messages))
			return nil
		}
		parentID := parent.id
		row.ParentSessionID, row.SpawnedByToolUseID = &parentID, &toolUse
	}
	if source.Title != "" {
		title := source.Title
		row.Title = &title
	}
	if source.Directory != "" {
		dir := source.Directory
		row.WorkingDir = &dir
	}
	b.graph.Sessions = append(b.graph.Sessions, row)
	state := &sessionState{
		b: b, source: source, id: row.ID, child: !top,
		ids: traceprocessing.NewIDNamespace(vendor, source.ID), spawns: map[string]string{},
	}
	b.graph.VendorIDs = traceprocessing.AppendVendorID(b.graph.VendorIDs, vendor, row.ID, row.ID, session.EntitySession, "session.id", source.ID, nil)

	copied := min(source.Copied, len(source.Messages))
	b.report.discard("fork/copied_from_source", copied)
	for _, message := range source.Messages[copied:] {
		if err := state.message(message); err != nil {
			return fmt.Errorf("message %s: %w", message.ID, err)
		}
	}
	for i := range b.graph.Sessions {
		if b.graph.Sessions[i].ID == row.ID {
			b.graph.Sessions[i].StartedAt, b.graph.Sessions[i].EndedAt = state.times.Start, state.times.End
		}
	}
	b.mapped[source.ID] = state
	return nil
}

func (s *sessionState) message(message opencodetranscript.Message) error {
	report := s.b.report
	switch message.Type {
	case opencodetranscript.TypeUser:
		var data struct {
			Text  string            `json:"text"`
			Files []json.RawMessage `json:"files"`
		}
		if err := json.Unmarshal(message.Data, &data); err != nil {
			return err
		}
		kind, origin := session.KindPrompt, session.OriginHuman
		if s.child {
			origin = session.OriginAgent
		}
		metadata, _ := json.Marshal(map[string]any{"files": len(data.Files)})
		s.openInput(message, data.Text, kind, origin, metadata)
	case opencodetranscript.TypeSynthetic:
		var data struct {
			Text     string `json:"text"`
			Metadata struct {
				Source  string `json:"source"`
				ChildID string `json:"childID"`
				State   string `json:"state"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(message.Data, &data); err != nil {
			return err
		}
		if strings.HasPrefix(message.ID, "msg_fork_notice_") || strings.HasPrefix(data.Text, "<fork-notice>") {
			report.discard("context/fork_notice", 1)
			return nil
		}
		origin := session.OriginSystem
		if data.Metadata.Source == "subagent" {
			origin = session.OriginAgent
		}
		metadata, _ := json.Marshal(map[string]any{"source": data.Metadata.Source, "child": data.Metadata.ChildID, "state": data.Metadata.State})
		s.openInput(message, data.Text, session.KindOther, origin, metadata)
	case opencodetranscript.TypeAssistant:
		if s.inputID == "" {
			report.discard("assistant/before_input", 1)
			report.note("assistant message %s in session %s comes before any user message", message.ID, s.source.ID)
			return nil
		}
		if err := s.assistant(message); err != nil {
			return err
		}
	default:
		// System notices, idle markers, compaction summaries, shell commands
		// the person ran and agent or model switches carry no model call.
		report.discard("context/"+message.Type, 1)
		return nil
	}
	report.Messages.Mapped++
	return nil
}

func (s *sessionState) openInput(message opencodetranscript.Message, text string, kind session.InputKind, origin session.InputOrigin, metadata json.RawMessage) {
	s.inputs++
	at := millis(message.CreatedAt)
	row := session.UserInput{
		ID: s.ids.Mint("user_input", message.ID), SessionID: s.id, Ordinal: s.inputs,
		Text: text, TriggeredAt: at, Kind: kind, Origin: origin, Metadata: metadata,
	}
	s.b.graph.UserInputs = append(s.b.graph.UserInputs, row)
	s.inputID = row.ID
	s.lastInvocation = ""
	s.times.Observe(at)
	s.vendorID(row.ID, session.EntityUserInput, "message.id", message.ID)
}

type assistantData struct {
	Model struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
	} `json:"model"`
	Finish string `json:"finish"`
	Tokens *struct {
		Input     int64 `json:"input"`
		Output    int64 `json:"output"`
		Reasoning int64 `json:"reasoning"`
		Cache     struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	Time struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
}

func (s *sessionState) assistant(message opencodetranscript.Message) error {
	var data assistantData
	if err := json.Unmarshal(message.Data, &data); err != nil {
		return err
	}
	created := data.Time.Created
	if created == 0 {
		created = message.CreatedAt
	}
	at := millis(created)
	invocation := session.ModelInvocation{
		ID: s.ids.Mint("model_invocation", message.ID), SessionID: s.id, UserInputID: s.inputID,
		Model: optional(data.Model.ID), StopReason: optional(data.Finish), StartedAt: at,
		TokenBasis: session.TokenBasisUnknown,
	}
	if tokens := data.Tokens; tokens != nil {
		// OpenCode reports input without cached tokens and output without
		// reasoning; both are billed as output.
		invocation.InputTokens = tokens.Input
		invocation.OutputTokens = tokens.Output + tokens.Reasoning
		invocation.CacheReadTokens = tokens.Cache.Read
		invocation.CacheWriteTokens = tokens.Cache.Write
		invocation.TotalTokens = tokens.Input + tokens.Output + tokens.Reasoning + tokens.Cache.Read + tokens.Cache.Write
		invocation.TokenBasis = session.TokenBasisReported
	}
	if s.lastInvocation != "" {
		parent := s.lastInvocation
		invocation.ParentModelInvocationID = &parent
	}
	s.b.graph.ModelInvocations = append(s.b.graph.ModelInvocations, invocation)
	s.lastInvocation = invocation.ID
	s.times.Observe(at)
	s.times.Observe(millis(data.Time.Completed))
	s.vendorID(invocation.ID, session.EntityModelInvocation, "message.id", message.ID)

	for index, raw := range message.Content {
		if err := s.content(message, index, raw, invocation.ID, at); err != nil {
			return fmt.Errorf("content %d: %w", index, err)
		}
	}
	return nil
}

type contentEntry struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	State json.RawMessage `json:"state"`
	Time  struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
}

func (s *sessionState) content(message opencodetranscript.Message, index int, raw json.RawMessage, invocationID string, at *time.Time) error {
	var entry contentEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return err
	}
	switch entry.Type {
	case "text":
		if entry.Text == "" {
			return nil
		}
		text := entry.Text
		key := fmt.Sprintf("%s:%d", message.ID, index)
		row := session.AssistantMessage{
			ID: s.ids.Mint("assistant_message", key), SessionID: s.id, UserInputID: s.inputID,
			ModelInvocationID: invocationID, Text: &text, Timestamp: at,
		}
		s.b.graph.AssistantMessages = append(s.b.graph.AssistantMessages, row)
		s.vendorID(row.ID, session.EntityAssistantMessage, "message.id.content", key)
	case "tool":
		return s.tool(message, entry, invocationID)
	}
	// Reasoning is the model's hidden working, not output.
	return nil
}

type toolState struct {
	Status   string            `json:"status"`
	Input    json.RawMessage   `json:"input"`
	Content  []json.RawMessage `json:"content"`
	Metadata json.RawMessage   `json:"metadata"`
	Error    *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (s *sessionState) tool(message opencodetranscript.Message, entry contentEntry, invocationID string) error {
	var state toolState
	if len(entry.State) > 0 {
		if err := json.Unmarshal(entry.State, &state); err != nil {
			return err
		}
	}
	callID := entry.ID
	if callID == "" {
		callID = fmt.Sprintf("%s:%s", message.ID, entry.Name)
	}
	input := state.Input
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	verb := toolVerb(entry.Name)
	status := session.StatusNoResult
	switch state.Status {
	case "completed":
		status = session.StatusOK
	case "error":
		status = session.StatusError
	}
	use := session.ToolUse{
		ID: s.ids.Mint("tool_use", message.ID, callID), SessionID: s.id, UserInputID: s.inputID,
		ModelInvocationID: invocationID, Name: entry.Name, Verb: verb, Input: input, Status: status,
		Metadata: json.RawMessage(`{}`), Timestamp: millis(entry.Time.Created),
	}
	s.b.graph.ToolUses = append(s.b.graph.ToolUses, use)
	s.times.Observe(use.Timestamp)
	s.vendorID(use.ID, session.EntityToolUse, "tool.call_id", callID)

	if status != session.StatusNoResult {
		result := session.ToolResult{
			ID: s.ids.Mint("tool_result", message.ID, callID), ToolUseID: use.ID, SessionID: s.id,
			UserInputID: s.inputID, Status: status, Timestamp: millis(entry.Time.Completed),
		}
		if text := contentText(state.Content); text != "" || status == session.StatusOK {
			result.OutputText = &text
		}
		if state.Error != nil {
			errorText := state.Error.Message
			result.ErrorText = &errorText
		}
		s.b.graph.ToolResults = append(s.b.graph.ToolResults, result)
		s.times.Observe(result.Timestamp)
		s.vendorID(result.ID, session.EntityToolResult, "tool.call_id", callID)
	}

	if verb == session.VerbSpawnSubagent {
		if child := spawnedChild(input, state.Metadata); child != "" {
			if _, taken := s.spawns[child]; !taken {
				s.spawns[child] = use.ID
			}
		}
	}
	s.touches(entry.Name, verb, input, state.Metadata, use.ID, callID)
	return nil
}

// spawnedChild is the session a subagent call started or continued:
// metadata.sessionID (OpenCode 2), metadata.sessionId (OpenCode 1), or the
// sessionID input of a call that continues one.
func spawnedChild(input, metadata json.RawMessage) string {
	var fields struct {
		SessionID   string `json:"sessionID"`
		SessionIDv1 string `json:"sessionId"`
	}
	if json.Unmarshal(metadata, &fields) == nil {
		if fields.SessionID != "" {
			return fields.SessionID
		}
		if fields.SessionIDv1 != "" {
			return fields.SessionIDv1
		}
	}
	if json.Unmarshal(input, &fields) == nil {
		return fields.SessionID
	}
	return ""
}

func toolVerb(name string) session.ToolVerb {
	switch strings.ToLower(name) {
	case "read", "list", "ls", "lsp":
		return session.VerbRead
	case "edit", "write", "patch", "apply_patch", "multiedit":
		return session.VerbEdit
	case "grep", "glob", "codesearch", "websearch", "webfetch":
		return session.VerbSearch
	case "shell", "bash":
		return session.VerbExecute
	case "subagent", "task":
		return session.VerbSpawnSubagent
	default:
		// execute runs JavaScript against OpenCode's own tools, not a shell.
		return session.VerbOther
	}
}

func (s *sessionState) touches(name string, verb session.ToolVerb, input, metadata json.RawMessage, toolUseID, callID string) {
	kind, ok := traceprocessing.GenericTouchKind(verb)
	if !ok {
		return
	}
	var paths []string
	lower := strings.ToLower(name)
	if lower != "list" && lower != "ls" && lower != "lsp" {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(input, &fields)
		for _, key := range []string{"path", "filePath", "file_path"} {
			var value string
			if json.Unmarshal(fields[key], &value) == nil && value != "" {
				paths = append(paths, value)
			}
		}
		for _, key := range []string{"patchText", "patch"} {
			var patch string
			if json.Unmarshal(fields[key], &patch) == nil && patch != "" {
				paths = append(paths, traceprocessing.PatchHeaderPaths(patch)...)
			}
		}
	}
	if verb == session.VerbEdit {
		var meta struct {
			Files []struct {
				File     string `json:"file"`
				FilePath string `json:"filePath"`
			} `json:"files"`
		}
		if json.Unmarshal(metadata, &meta) == nil {
			for _, file := range meta.Files {
				paths = append(paths, file.File, file.FilePath)
			}
		}
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) && s.source.Directory != "" {
			path = filepath.Join(s.source.Directory, path)
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		toolID := toolUseID
		row := session.FileTouch{
			ID: session.MintID("file_touch", toolUseID, path), ToolUseID: &toolID,
			UserInputID: s.inputID, SessionID: s.id, Path: path, Kind: kind,
		}
		s.b.graph.FileTouches = append(s.b.graph.FileTouches, row)
		s.vendorID(row.ID, session.EntityFileTouch, "tool.call_id.path", callID+":"+path)
	}
}

func (s *sessionState) vendorID(ourID string, kind session.EntityType, idKind, id string) {
	s.b.graph.VendorIDs = traceprocessing.AppendVendorID(s.b.graph.VendorIDs, vendor, s.id, ourID, kind, idKind, id, nil)
}

func contentText(content []json.RawMessage) string {
	var parts []string
	for _, raw := range content {
		var item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &item) == nil && item.Type == "text" {
			parts = append(parts, item.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func millis(value int64) *time.Time {
	if value <= 0 {
		return nil
	}
	at := time.UnixMilli(value).UTC()
	return &at
}
