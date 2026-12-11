// Package antigravitysession maps an Antigravity session tree
// (antigravitytranscript) into the normalized session.Graph.
//
// A USER_INPUT step opens a turn; each PLANNER_RESPONSE step is one model
// invocation with optional assistant text and tool calls; the following
// GENERIC steps pair positionally with those tool calls as their results.
// Subagent conversations are linked to the invoke_subagent tool call whose
// result named their conversationId.
//
// Every step is accounted for: mapped, or discarded with a reason.
package antigravitysession

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/session"
	"github.com/baum-ai/baum/sessions/traceprocessing"
	"github.com/baum-ai/baum/sessions/vendors"
)

const vendor = string(vendors.Antigravity)

// Report accounts for every step read and every row emitted.
type Report struct {
	Sessions   int                                  `json:"sessions"`
	Rows       traceprocessing.ReportRows           `json:"rows"`
	Steps      traceprocessing.ProvenanceAccounting `json:"steps"`
	UnreadKeys map[string]int                       `json:"unread_keys,omitempty"`
	Notes      []string                             `json:"notes,omitempty"`
}

func (r *Report) unreadKey(key string) {
	if r.UnreadKeys == nil {
		r.UnreadKeys = map[string]int{}
	}
	r.UnreadKeys[key]++
}

func (r *Report) discard(reason string, count int) {
	traceprocessing.AddDiscard(&r.Steps.Discarded, reason, count)
}

func (r *Report) note(format string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, args...))
}

// SessionID is the graph id of the Antigravity conversation with this id.
func SessionID(conversationID string) string {
	return session.MintID("session", vendor, conversationID)
}

// Build maps a tree. The graph holds the top-level conversation and every
// subagent conversation that can be linked to the tool call that started it.
func Build(tree *antigravitytranscript.Tree) (*session.Graph, *Report, error) {
	root := tree.Root()
	if root == nil {
		return nil, nil, fmt.Errorf("Antigravity tree has no root session")
	}
	b := &builder{graph: &session.Graph{}, report: &Report{}, mapped: map[string]*sessionState{}}
	for _, s := range tree.Sessions {
		b.report.Steps.Total += len(s.Steps)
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
	mapped map[string]*sessionState
}

type pendingTool struct {
	useIdx int
	useID  string
	name   string
	verb   session.ToolVerb
	callID string
}

type sessionState struct {
	b              *builder
	source         *antigravitytranscript.Session
	id             string
	child          bool
	ids            traceprocessing.IDNamespace
	inputID        string
	inputs         int
	lastInvocation string
	pending        []pendingTool
	spawns         map[string]string
	times          traceprocessing.TimeBounds
}

func (b *builder) session(source *antigravitytranscript.Session, top bool) error {
	row := session.Session{ID: SessionID(source.ID), Outcome: session.OutcomeUnknown}
	if !top {
		parent := b.mapped[source.ParentID]
		toolUse := ""
		if parent != nil {
			toolUse = parent.spawns[source.ID]
		}
		if toolUse == "" {
			b.report.note("subagent session %s has no tool call in its parent that started it and is not stored", source.ID)
			b.report.discard("subagent/unlinked", len(source.Steps))
			return nil
		}
		parentID := parent.id
		row.ParentSessionID, row.SpawnedByToolUseID = &parentID, &toolUse
	}
	if source.Title != "" {
		title := source.Title
		row.Title = &title
	}
	if source.WorkingDir != "" {
		dir := source.WorkingDir
		row.WorkingDir = &dir
	}
	b.graph.Sessions = append(b.graph.Sessions, row)
	state := &sessionState{
		b:      b,
		source: source,
		id:     row.ID,
		child:  !top,
		ids:    traceprocessing.NewIDNamespace(vendor, source.ID),
		spawns: map[string]string{},
	}
	b.graph.VendorIDs = traceprocessing.AppendVendorID(b.graph.VendorIDs, vendor, row.ID, row.ID, session.EntitySession, "conversation.id", source.ID, nil)

	for i, step := range source.Steps {
		if err := state.step(i, step); err != nil {
			return fmt.Errorf("step %d: %w", step.StepIndex, err)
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

func (s *sessionState) step(ord int, step antigravitytranscript.Step) error {
	report := s.b.report
	for _, key := range step.ExtraKeys {
		report.unreadKey(key)
	}
	switch step.Type {
	case antigravitytranscript.TypeUserInput:
		text := antigravitytranscript.CleanUserRequest(step.Content)
		origin := session.OriginHuman
		if s.child {
			origin = session.OriginAgent
		}
		s.openInput(ord, step, text, session.KindPrompt, origin)
		report.Steps.Mapped++
		return nil

	case antigravitytranscript.TypePlannerResponse:
		if s.inputID == "" {
			report.discard("planner/before_input", 1)
			report.note("planner response step %d in session %s comes before any user input", step.StepIndex, s.source.ID)
			return nil
		}
		s.planner(ord, step)
		report.Steps.Mapped++
		return nil

	case antigravitytranscript.TypeGeneric:
		if len(s.pending) == 0 {
			report.discard("generic/unpaired", 1)
			return nil
		}
		pt := s.pending[0]
		s.pending = s.pending[1:]
		s.genericResult(ord, step, pt)
		report.Steps.Mapped++
		return nil

	case antigravitytranscript.TypeSystemMessage:
		report.discard("context/system_message", 1)
		return nil

	case antigravitytranscript.TypeErrorMessage:
		report.discard("context/error_message", 1)
		return nil

	default:
		name := strings.ToLower(strings.TrimSpace(step.Type))
		if name == "" {
			name = "empty"
		}
		report.discard("unknown/"+name, 1)
		return nil
	}
}

func (s *sessionState) openInput(ord int, step antigravitytranscript.Step, text string, kind session.InputKind, origin session.InputOrigin) {
	s.inputs++
	at := step.ParseTimestamp()
	stepKey := fmt.Sprintf("step:%d:%d", step.StepIndex, ord)
	metadata := json.RawMessage(`{}`)
	if len(step.Media) > 0 {
		metadata, _ = json.Marshal(map[string]any{"media": len(step.Media)})
	}
	row := session.UserInput{
		ID:          s.ids.Mint("user_input", stepKey),
		SessionID:   s.id,
		Ordinal:     s.inputs,
		Text:        text,
		TriggeredAt: at,
		Kind:        kind,
		Origin:      origin,
		Metadata:    metadata,
	}
	s.b.graph.UserInputs = append(s.b.graph.UserInputs, row)
	s.inputID = row.ID
	s.lastInvocation = ""
	s.pending = nil
	s.times.Observe(at)
	s.vendorID(row.ID, session.EntityUserInput, "step.index", stepKey)
}

func (s *sessionState) planner(ord int, step antigravitytranscript.Step) {
	at := step.ParseTimestamp()
	stepKey := fmt.Sprintf("step:%d:%d", step.StepIndex, ord)
	invocation := session.ModelInvocation{
		ID:          s.ids.Mint("model_invocation", stepKey),
		SessionID:   s.id,
		UserInputID: s.inputID,
		Model:       optional(step.Model),
		StartedAt:   at,
		TokenBasis:  session.TokenBasisUnknown,
	}
	if step.InputTokens != nil || step.OutputTokens != nil || step.CacheReadTokens != nil {
		// Antigravity reports input_tokens excluding cache_read_tokens.
		in := deref64(step.InputTokens)
		out := deref64(step.OutputTokens)
		cacheRead := deref64(step.CacheReadTokens)
		invocation.InputTokens = in
		invocation.OutputTokens = out
		invocation.CacheReadTokens = cacheRead
		invocation.TotalTokens = in + out + cacheRead
		invocation.TokenBasis = session.TokenBasisReported
	}
	if s.lastInvocation != "" {
		parent := s.lastInvocation
		invocation.ParentModelInvocationID = &parent
	}
	s.b.graph.ModelInvocations = append(s.b.graph.ModelInvocations, invocation)
	s.lastInvocation = invocation.ID
	s.times.Observe(at)
	s.vendorID(invocation.ID, session.EntityModelInvocation, "step.index", stepKey)

	if strings.TrimSpace(step.Content) != "" {
		text := step.Content
		msgKey := stepKey + ":text"
		row := session.AssistantMessage{
			ID:                s.ids.Mint("assistant_message", msgKey),
			SessionID:         s.id,
			UserInputID:       s.inputID,
			ModelInvocationID: invocation.ID,
			Text:              &text,
			Timestamp:         at,
		}
		s.b.graph.AssistantMessages = append(s.b.graph.AssistantMessages, row)
		s.vendorID(row.ID, session.EntityAssistantMessage, "step.text", msgKey)
	}

	// A new planner step starts a fresh batch of pending tool calls.
	s.pending = s.pending[:0]
	for idx, tc := range step.ToolCalls {
		callID := fmt.Sprintf("%s:tc:%d", stepKey, idx)
		input := tc.Args
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		verb := toolVerb(tc.Name)
		use := session.ToolUse{
			ID:                s.ids.Mint("tool_use", callID),
			SessionID:         s.id,
			UserInputID:       s.inputID,
			ModelInvocationID: invocation.ID,
			Name:              tc.Name,
			Verb:              verb,
			Input:             input,
			Status:            session.StatusNoResult,
			Metadata:          json.RawMessage(`{}`),
			Timestamp:         at,
		}
		useIdx := len(s.b.graph.ToolUses)
		s.b.graph.ToolUses = append(s.b.graph.ToolUses, use)
		s.vendorID(use.ID, session.EntityToolUse, "step.tool_call", callID)
		s.touches(tc.Name, verb, input, use.ID, callID)
		s.pending = append(s.pending, pendingTool{
			useIdx: useIdx,
			useID:  use.ID,
			name:   tc.Name,
			verb:   verb,
			callID: callID,
		})
	}
}

func (s *sessionState) genericResult(ord int, step antigravitytranscript.Step, pt pendingTool) {
	createdAt, completedAt := antigravitytranscript.ParseToolResultTimes(step.Content)
	stepAt := step.ParseTimestamp()
	if createdAt != nil {
		s.b.graph.ToolUses[pt.useIdx].Timestamp = createdAt
		s.times.Observe(createdAt)
	}
	resAt := completedAt
	if resAt == nil {
		resAt = stepAt
	}
	s.times.Observe(resAt)

	if step.Status == antigravitytranscript.StatusRunning {
		// Still in flight; leave StatusNoResult without emitting a ToolResult.
		return
	}

	status := session.StatusOK
	if step.Status == antigravitytranscript.StatusError || step.Error != "" {
		status = session.StatusError
	} else if pt.verb == session.VerbExecute {
		if code, ok := antigravitytranscript.ParseCommandExitCode(step.Content); ok && code != 0 {
			status = session.StatusError
		}
	}
	s.b.graph.ToolUses[pt.useIdx].Status = status

	resKey := fmt.Sprintf("step:%d:%d:%s", step.StepIndex, ord, pt.callID)
	result := session.ToolResult{
		ID:          s.ids.Mint("tool_result", resKey),
		ToolUseID:   pt.useID,
		SessionID:   s.id,
		UserInputID: s.inputID,
		Status:      status,
		Timestamp:   resAt,
	}
	if step.Content != "" || status == session.StatusOK {
		out := step.Content
		result.OutputText = &out
	}
	if step.Error != "" {
		errText := step.Error
		result.ErrorText = &errText
	}
	s.b.graph.ToolResults = append(s.b.graph.ToolResults, result)
	s.vendorID(result.ID, session.EntityToolResult, "step.tool_result", pt.callID)

	if pt.verb == session.VerbSpawnSubagent {
		if childID := antigravitytranscript.ExtractSubagentID(step.Content); childID != "" {
			if _, taken := s.spawns[childID]; !taken {
				s.spawns[childID] = pt.useID
			}
		}
	}
}

func toolVerb(name string) session.ToolVerb {
	switch strings.ToLower(name) {
	case "read_file", "view_file", "view_file_outline", "view_code_item", "list_dir":
		return session.VerbRead
	case "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content":
		return session.VerbEdit
	case "grep_search", "find_by_name", "search_web", "read_url_content":
		return session.VerbSearch
	case "run_command":
		return session.VerbExecute
	case "invoke_subagent":
		return session.VerbSpawnSubagent
	default:
		return session.VerbOther
	}
}

func (s *sessionState) touches(name string, verb session.ToolVerb, input json.RawMessage, toolUseID, callID string) {
	kind, ok := traceprocessing.GenericTouchKind(verb)
	if !ok {
		return
	}
	if strings.EqualFold(name, "list_dir") {
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return
	}
	var paths []string
	for _, key := range []string{"Path", "path", "TargetFile", "AbsolutePath", "FilePath", "file_path"} {
		var value string
		if json.Unmarshal(fields[key], &value) == nil && value != "" {
			paths = append(paths, value)
		}
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if !filepath.IsAbs(p) && s.source.WorkingDir != "" {
			p = filepath.Join(s.source.WorkingDir, p)
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		toolID := toolUseID
		row := session.FileTouch{
			ID:          session.MintID("file_touch", toolUseID, p),
			ToolUseID:   &toolID,
			UserInputID: s.inputID,
			SessionID:   s.id,
			Path:        p,
			Kind:        kind,
		}
		s.b.graph.FileTouches = append(s.b.graph.FileTouches, row)
		s.vendorID(row.ID, session.EntityFileTouch, "step.tool_call.path", callID+":"+p)
	}
}

func (s *sessionState) vendorID(ourID string, kind session.EntityType, idKind, id string) {
	s.b.graph.VendorIDs = traceprocessing.AppendVendorID(s.b.graph.VendorIDs, vendor, s.id, ourID, kind, idKind, id, nil)
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
