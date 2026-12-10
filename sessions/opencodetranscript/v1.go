package opencodetranscript

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/baum-ai/baum/sessions/sqliteread"
)

// OpenCode 1 kept a message's content in part rows, and one assistant
// message spanned every model call of a turn: a step-start part opens each
// call and a step-finish part closes it with its token usage. OpenCode 2
// writes one assistant message per call. A v1 assistant message is split at
// its steps here, so each step reads as the v2 message OpenCode 2 would have
// written.

type v1Message struct {
	Role       string          `json:"role"`
	Time       v1Time          `json:"time"`
	Agent      string          `json:"agent,omitempty"`
	ModelID    string          `json:"modelID,omitempty"`
	ProviderID string          `json:"providerID,omitempty"`
	Cost       float64         `json:"cost,omitempty"`
	Tokens     json.RawMessage `json:"tokens,omitempty"`
	Finish     string          `json:"finish,omitempty"`
	Error      json.RawMessage `json:"error,omitempty"`
}

type v1Time struct {
	Created   int64 `json:"created,omitempty"`
	Completed int64 `json:"completed,omitempty"`
	Start     int64 `json:"start,omitempty"`
	End       int64 `json:"end,omitempty"`
}

type v1Part struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Synthetic bool            `json:"synthetic,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	CallID    string          `json:"callID,omitempty"`
	State     *v1ToolState    `json:"state,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Cost      float64         `json:"cost,omitempty"`
	Tokens    json.RawMessage `json:"tokens,omitempty"`
	Time      *v1Time         `json:"time,omitempty"`
	Mime      string          `json:"mime,omitempty"`
	Filename  string          `json:"filename,omitempty"`
	URL       string          `json:"url,omitempty"`
}

type v1ToolState struct {
	Status   string          `json:"status"`
	Input    json.RawMessage `json:"input,omitempty"`
	Output   *string         `json:"output,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Error    json.RawMessage `json:"error,omitempty"`
	Time     *v1Time         `json:"time,omitempty"`
}

type v1PartRow struct {
	id      string
	created int64
	data    string
}

func (s *Store) v1Messages(sessionID string) ([]Message, error) {
	type row struct {
		id      string
		created int64
		data    string
	}
	var rows []row
	err := s.db.ScanPrefix("message", "session_id", sessionID, func(r sqliteread.Row) error {
		if id, _ := r.Text("session_id"); id != sessionID {
			return nil
		}
		id, _ := r.Text("id")
		data, _ := r.Text("data")
		rows = append(rows, row{id: id, created: integer(r, "time_created"), data: data})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading message: %w", err)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].created != rows[j].created {
			return rows[i].created < rows[j].created
		}
		return rows[i].id < rows[j].id
	})

	parts := map[string][]v1PartRow{}
	err = s.db.ScanPrefix("part", "session_id", sessionID, func(r sqliteread.Row) error {
		if id, _ := r.Text("session_id"); id != sessionID {
			return nil
		}
		id, _ := r.Text("id")
		messageID, _ := r.Text("message_id")
		data, _ := r.Text("data")
		parts[messageID] = append(parts[messageID], v1PartRow{id: id, created: integer(r, "time_created"), data: data})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading part: %w", err)
	}

	var messages []Message
	for _, r := range rows {
		list := parts[r.id]
		// Part ids are ascending in creation order.
		sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
		converted, err := convertV1(r.id, r.created, r.data, list)
		if err != nil {
			return nil, fmt.Errorf("message %s: %w", r.id, err)
		}
		for _, message := range converted {
			message.Seq = int64(len(messages))
			messages = append(messages, message)
		}
	}
	return messages, nil
}

func convertV1(id string, created int64, data string, parts []v1PartRow) ([]Message, error) {
	var message v1Message
	if err := json.Unmarshal([]byte(data), &message); err != nil {
		return nil, err
	}
	if message.Time.Created == 0 {
		message.Time.Created = created
	}
	decoded := make([]v1Part, len(parts))
	for i, part := range parts {
		if err := json.Unmarshal([]byte(part.data), &decoded[i]); err != nil {
			return nil, fmt.Errorf("part %s: %w", part.id, err)
		}
	}
	switch message.Role {
	case "user":
		return []Message{convertV1User(id, message, decoded)}, nil
	case "assistant":
		return convertV1Assistant(id, message, decoded, parts), nil
	default:
		body, _ := json.Marshal(map[string]any{"time": map[string]int64{"created": message.Time.Created}})
		return []Message{{ID: id, Type: message.Role, CreatedAt: message.Time.Created, Data: body}}, nil
	}
}

func convertV1User(id string, message v1Message, parts []v1Part) Message {
	var texts []string
	files := []map[string]string{}
	for _, part := range parts {
		switch part.Type {
		case "text":
			if !part.Synthetic {
				texts = append(texts, part.Text)
			}
		case "file":
			files = append(files, map[string]string{"mime": part.Mime, "filename": part.Filename, "url": part.URL})
		}
	}
	body, _ := json.Marshal(map[string]any{
		"time": map[string]int64{"created": message.Time.Created}, "text": strings.Join(texts, "\n"), "files": files,
	})
	return Message{ID: id, Type: TypeUser, CreatedAt: message.Time.Created, Data: body}
}

type v1Step struct {
	created int64
	content []json.RawMessage
	finish  *v1Part
}

func convertV1Assistant(id string, message v1Message, parts []v1Part, rows []v1PartRow) []Message {
	var steps []*v1Step
	var current *v1Step
	open := func(at int64) {
		current = &v1Step{created: at}
		steps = append(steps, current)
	}
	for i, part := range parts {
		switch part.Type {
		case "step-start":
			open(rows[i].created)
		case "step-finish":
			if current == nil {
				open(rows[i].created)
			}
			finish := part
			current.finish = &finish
			current = nil
		case "text", "reasoning", "tool":
			if current == nil {
				open(rows[i].created)
			}
			current.content = append(current.content, convertV1Part(part))
		}
	}
	if len(steps) == 0 {
		steps = []*v1Step{{created: message.Time.Created}}
	}

	messages := make([]Message, 0, len(steps))
	for i, step := range steps {
		data := map[string]any{
			"agent": message.Agent,
			"model": map[string]string{"id": message.ModelID, "providerID": message.ProviderID},
		}
		created := step.created
		if i == 0 || created == 0 {
			created = max(created, message.Time.Created)
		}
		times := map[string]int64{"created": created}
		switch {
		case step.finish != nil:
			data["finish"] = step.finish.Reason
			data["cost"] = step.finish.Cost
			data["tokens"] = step.finish.Tokens
		case len(steps) == 1:
			// A message with no step parts reports its usage on itself.
			data["finish"] = message.Finish
			data["cost"] = message.Cost
			data["tokens"] = message.Tokens
		}
		if i == len(steps)-1 {
			if message.Time.Completed != 0 {
				times["completed"] = message.Time.Completed
			}
			if len(message.Error) > 0 {
				data["error"] = message.Error
			}
		}
		data["time"] = times
		body, _ := json.Marshal(data)
		stepID := id
		if i > 0 {
			stepID = fmt.Sprintf("%s#%d", id, i)
		}
		messages = append(messages, Message{ID: stepID, Type: TypeAssistant, CreatedAt: created, Data: body, Content: step.content})
	}
	return messages
}

func convertV1Part(part v1Part) json.RawMessage {
	var entry map[string]any
	switch part.Type {
	case "text":
		entry = map[string]any{"type": "text", "text": part.Text}
		if part.Synthetic {
			entry["synthetic"] = true
		}
	case "reasoning":
		entry = map[string]any{"type": "reasoning", "text": part.Text}
	case "tool":
		state := map[string]any{"status": "pending"}
		times := map[string]int64{}
		if part.State != nil {
			state["status"] = part.State.Status
			if len(part.State.Input) > 0 {
				state["input"] = part.State.Input
			}
			if len(part.State.Metadata) > 0 {
				state["metadata"] = part.State.Metadata
			}
			if part.State.Output != nil {
				state["content"] = []map[string]string{{"type": "text", "text": *part.State.Output}}
			}
			if len(part.State.Error) > 0 {
				state["error"] = v1Error(part.State.Error)
			}
			if part.State.Time != nil {
				if part.State.Time.Start != 0 {
					times["created"] = part.State.Time.Start
				}
				if part.State.Time.End != 0 {
					times["completed"] = part.State.Time.End
				}
			}
		}
		entry = map[string]any{"type": "tool", "id": part.CallID, "name": part.Tool, "state": state, "time": times}
	}
	body, _ := json.Marshal(entry)
	return body
}

// v1Error puts a v1 tool error, a string or an object, in the v2 shape.
func v1Error(raw json.RawMessage) any {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return map[string]string{"message": text}
	}
	return raw
}
