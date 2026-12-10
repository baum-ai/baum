package opencodetranscript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Tree is a top-level session followed by its subagent sessions, each before
// its own subagents.
type Tree struct {
	Sessions []*Session `json:"sessions"`
}

// Root is the tree's top-level session, or nil.
func (t *Tree) Root() *Session {
	if t == nil || len(t.Sessions) == 0 {
		return nil
	}
	return t.Sessions[0]
}

// Session is one session with its messages in order.
type Session struct {
	SessionInfo
	Messages []Message `json:"messages"`
	// Copied is how many leading messages a fork copied from the session it
	// was forked from. They are that session's, not this one's.
	Copied int `json:"copied,omitempty"`
}

// Message is one session_message row, in the v2 shape: Data as stored, and
// Content the message's content entries with its session_part rows folded
// in. A v1 message is converted to this shape when it is read.
type Message struct {
	ID        string            `json:"id"`
	Seq       int64             `json:"seq"`
	Type      string            `json:"type"`
	CreatedAt int64             `json:"created_at"`
	Data      json.RawMessage   `json:"data"`
	Content   []json.RawMessage `json:"content,omitempty"`
}

// Message types the mapper reads.
const (
	TypeUser      = "user"
	TypeAssistant = "assistant"
	TypeSynthetic = "synthetic"
	TypeSystem    = "system"
)

// TreePayloadVersion is the version of the payload EncodeTreePayload writes.
const TreePayloadVersion = 1

type treePayload struct {
	SchemaVersion int   `json:"schema_version"`
	Tree          *Tree `json:"tree"`
}

// EncodeTreePayload serialises a tree as the one file of an OpenCode session.
func EncodeTreePayload(tree *Tree) ([]byte, error) {
	if tree.Root() == nil {
		return nil, fmt.Errorf("encoding OpenCode tree payload: no root session")
	}
	body, err := json.Marshal(treePayload{SchemaVersion: TreePayloadVersion, Tree: tree})
	if err != nil {
		return nil, fmt.Errorf("encoding OpenCode tree payload: %w", err)
	}
	return append(body, '\n'), nil
}

// DecodeTreePayload reads a payload EncodeTreePayload wrote.
func DecodeTreePayload(body []byte) (*Tree, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var payload treePayload
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("decoding OpenCode tree payload: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("decoding OpenCode tree payload: trailing data")
	}
	if payload.SchemaVersion != TreePayloadVersion {
		return nil, fmt.Errorf("decoding OpenCode tree payload: schema version %d, want %d", payload.SchemaVersion, TreePayloadVersion)
	}
	if payload.Tree.Root() == nil {
		return nil, fmt.Errorf("decoding OpenCode tree payload: no root session")
	}
	return payload.Tree, nil
}
