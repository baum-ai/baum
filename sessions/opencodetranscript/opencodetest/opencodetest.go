// Package opencodetest builds OpenCode stores for tests: from the SQL
// fixtures in opencodetranscript/testdata, or one session at a time in the
// shape OpenCode 2 writes.
package opencodetest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// testdata is opencodetranscript/testdata.
func testdata() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "testdata")
}

// Fixture writes a store at dir/name from the named SQL fixtures, in order:
// "v2.sql" (OpenCode 2.4.6 sessions recorded against /repo) and "v1.sql"
// (the OpenCode 1 layout). It returns the store's path.
func Fixture(t testing.TB, dir, name string, fixtures ...string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	db := open(t, path)
	defer db.Close()
	for _, fixture := range fixtures {
		body, err := os.ReadFile(filepath.Join(testdata(), fixture))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("loading %s: %v", fixture, err)
		}
	}
	return path
}

func open(t testing.TB, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Store is an OpenCode 2 store being written by a test.
type Store struct {
	t    testing.TB
	Path string
	seq  map[string]int64
	n    int
}

// New creates an empty OpenCode 2 store, opencode.db in dir, with the
// session tables of the v2 fixture.
func New(t testing.TB, dir string) *Store {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(testdata(), "v2.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var schema []string
	for _, statement := range strings.SplitAfter(string(body), ";\n") {
		var lines []string
		for _, line := range strings.Split(statement, "\n") {
			if !strings.HasPrefix(line, "--") {
				lines = append(lines, line)
			}
		}
		if statement := strings.TrimSpace(strings.Join(lines, "\n")); strings.HasPrefix(statement, "CREATE TABLE") {
			schema = append(schema, statement)
		}
	}
	s := &Store{t: t, Path: filepath.Join(dir, "opencode.db"), seq: map[string]int64{}}
	db := open(t, s.Path)
	defer db.Close()
	if _, err := db.Exec(strings.Join(schema, "\n")); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *Store) exec(query string, args ...any) {
	s.t.Helper()
	db := open(s.t, s.Path)
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s *Store) id(prefix string) string {
	s.n++
	return fmt.Sprintf("%s_%04d", prefix, s.n)
}

func (s *Store) message(sessionID, kind string, at time.Time, data any) string {
	s.t.Helper()
	body, err := json.Marshal(data)
	if err != nil {
		s.t.Fatal(err)
	}
	id := s.id("msg")
	s.seq[sessionID]++
	s.exec("INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)",
		id, sessionID, kind, s.seq[sessionID], at.UnixMilli(), at.UnixMilli(), string(body))
	s.exec("UPDATE session_v2 SET time_updated = max(time_updated, ?) WHERE id = ?", at.UnixMilli(), sessionID)
	return id
}

// Session adds a session that worked in dir; parent is "" for a top-level
// one.
func (s *Store) Session(id, parent, dir string, at time.Time) {
	s.t.Helper()
	var parentID any
	if parent != "" {
		parentID = parent
	}
	s.exec("INSERT INTO session_v2 (id, project_id, parent_id, slug, directory, title, version, time_created, time_updated) VALUES (?, 'proj', ?, 'slug', ?, ?, '2.4.6', ?, ?)",
		id, parentID, dir, "Session "+id, at.UnixMilli(), at.UnixMilli())
}

// User adds a prompt the person typed.
func (s *Store) User(sessionID, text string, at time.Time) {
	s.t.Helper()
	s.message(sessionID, "user", at, map[string]any{"time": map[string]int64{"created": at.UnixMilli()}, "text": text, "files": []any{}})
}

// Message adds a message of any type with data as its stored body, for a
// shape a test wants the readers to meet.
func (s *Store) Message(sessionID, kind string, at time.Time, data any) {
	s.t.Helper()
	s.message(sessionID, kind, at, data)
}

// Tool is one tool call of an assistant message.
type Tool struct {
	Name string
	// Input is the call's arguments, marshalled to JSON.
	Input any
	// Output is the text it returned; Error, when set, fails the call.
	Output, Error string
	// Start and End bound the call.
	Start, End time.Time
	// Metadata is the call's metadata, marshalled to JSON.
	Metadata any
}

// Assistant adds one model call made at at with these tool calls, as
// session_part rows the way OpenCode 2 writes them.
func (s *Store) Assistant(sessionID string, at time.Time, text string, tools ...Tool) {
	s.t.Helper()
	end := at
	for _, tool := range tools {
		if tool.End.After(end) {
			end = tool.End
		}
	}
	id := s.message(sessionID, "assistant", at, map[string]any{
		"time":    map[string]int64{"created": at.UnixMilli(), "completed": end.UnixMilli()},
		"agent":   "build",
		"model":   map[string]string{"id": "deepseek-v4-pro", "providerID": "deepseek"},
		"content": []any{}, "finish": "tool-calls", "cost": 0.001,
		"tokens": map[string]any{"input": 100, "output": 10, "reasoning": 2, "cache": map[string]int{"read": 1000, "write": 0}},
	})
	ordinal := 0
	part := func(kind, callID string, data any) {
		body, err := json.Marshal(data)
		if err != nil {
			s.t.Fatal(err)
		}
		var call any
		if callID != "" {
			call = callID
		}
		s.exec("INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			id, sessionID, ordinal, kind, call, at.UnixMilli(), end.UnixMilli(), string(body))
		ordinal++
	}
	if text != "" {
		part("text", "", map[string]string{"type": "text", "text": text})
	}
	for _, tool := range tools {
		callID := s.id("call")
		state := map[string]any{"status": "completed", "input": tool.Input, "content": []map[string]string{{"type": "text", "text": tool.Output}}}
		if tool.Metadata != nil {
			state["metadata"] = tool.Metadata
		}
		if tool.Error != "" {
			state = map[string]any{"status": "error", "input": tool.Input, "error": map[string]string{"type": "tool.execution", "message": tool.Error}}
		}
		part("tool", callID, map[string]any{
			"type": "tool", "id": callID, "name": tool.Name, "executed": false, "state": state,
			"time": map[string]int64{"created": tool.Start.UnixMilli(), "ran": tool.Start.UnixMilli(), "completed": tool.End.UnixMilli()},
		})
	}
}
