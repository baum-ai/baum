package antigravitytranscript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// Tree is a top-level Antigravity conversation followed by its subagent
// conversations, each before its own subagents.
type Tree struct {
	Sessions []*Session `json:"sessions"`
}

// Root returns the tree's top-level session, or nil.
func (t *Tree) Root() *Session {
	if t == nil || len(t.Sessions) == 0 {
		return nil
	}
	return t.Sessions[0]
}

// Session is one Antigravity conversation with its metadata and JSONL steps.
type Session struct {
	ID             string    `json:"id"`
	ParentID       string    `json:"parent_id,omitempty"`
	Title          string    `json:"title,omitempty"`
	AgentName      string    `json:"agent_name,omitempty"`
	WorkingDir     string    `json:"working_dir,omitempty"`
	AppDataDir     string    `json:"app_data_dir,omitempty"`
	LastModifiedAt time.Time `json:"last_modified_at,omitzero"`
	Steps          []Step    `json:"steps"`
}

// TreePayloadVersion is the schema version EncodeTreePayload writes.
const TreePayloadVersion = 1

type treePayload struct {
	SchemaVersion int   `json:"schema_version"`
	Tree          *Tree `json:"tree"`
}

// EncodeTreePayload serializes a tree as the payload of an Antigravity session.
func EncodeTreePayload(tree *Tree) ([]byte, error) {
	if tree.Root() == nil {
		return nil, fmt.Errorf("encoding Antigravity tree payload: no root session")
	}
	body, err := json.Marshal(treePayload{SchemaVersion: TreePayloadVersion, Tree: tree})
	if err != nil {
		return nil, fmt.Errorf("encoding Antigravity tree payload: %w", err)
	}
	return append(body, '\n'), nil
}

// DecodeTreePayload reads a payload EncodeTreePayload wrote.
func DecodeTreePayload(body []byte) (*Tree, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var payload treePayload
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("decoding Antigravity tree payload: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("decoding Antigravity tree payload: trailing data")
	}
	if payload.SchemaVersion != TreePayloadVersion {
		return nil, fmt.Errorf("decoding Antigravity tree payload: schema version %d, want %d", payload.SchemaVersion, TreePayloadVersion)
	}
	if payload.Tree.Root() == nil {
		return nil, fmt.Errorf("decoding Antigravity tree payload: no root session")
	}
	return payload.Tree, nil
}
