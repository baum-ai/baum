package opencodetranscript_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/opencodetranscript/opencodetest"
)

// The sessions of testdata/v2.sql.
const (
	fixSub    = "ses_da06b743cffeZR0L5QSn3ckatL" // edit, write, shell commit
	addMul    = "ses_da06b2f25ffey3Zlb3dNtRqNZ2" // background subagent, continued turn
	subagent  = "ses_da06ac4b4ffeHPAirm02os40tc" // addMul's subagent
	forkOfFix = "ses_da068057cffewC7SItLTzhg2oi" // fork of fixSub
)

func open(t *testing.T, fixtures ...string) *opencodetranscript.Store {
	t.Helper()
	store, err := opencodetranscript.Open(opencodetest.Fixture(t, t.TempDir(), "opencode.db", fixtures...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func rootIDs(store *opencodetranscript.Store) []string {
	var ids []string
	for _, root := range store.Roots() {
		ids = append(ids, root.ID)
	}
	return ids
}

func TestRootsListTopLevelSessionsAndForks(t *testing.T) {
	store := open(t, "v2.sql")
	if got, want := rootIDs(store), []string{fixSub, addMul, forkOfFix}; !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
	for _, root := range store.Roots() {
		if root.ID == addMul && root.LastUpdatedAt < store.Session(subagent).UpdatedAt {
			t.Fatalf("LastUpdatedAt %d is before the subagent's update %d", root.LastUpdatedAt, store.Session(subagent).UpdatedAt)
		}
		if root.Directory != "/repo" || root.Layout != "v2" {
			t.Fatalf("root %+v", root.SessionInfo)
		}
	}
}

func TestTreeFoldsPartsIntoAssistantMessages(t *testing.T) {
	tree, err := open(t, "v2.sql").Tree(addMul)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Sessions) != 2 || tree.Sessions[0].ID != addMul || tree.Sessions[1].ID != subagent {
		t.Fatalf("tree sessions = %+v", tree.Sessions)
	}
	assistants := 0
	for _, message := range tree.Root().Messages {
		if message.Type != opencodetranscript.TypeAssistant {
			continue
		}
		assistants++
		// OpenCode 2 writes an empty content array and the content as parts.
		var inline struct{ Content []json.RawMessage }
		if err := json.Unmarshal(message.Data, &inline); err != nil || len(inline.Content) != 0 {
			t.Fatalf("message %s inline content = %v, %v", message.ID, inline.Content, err)
		}
		if len(message.Content) == 0 {
			t.Fatalf("message %s has no folded content", message.ID)
		}
	}
	if assistants != 16 {
		t.Fatalf("assistant messages = %d, want 16", assistants)
	}
	if !slices.IsSortedFunc(tree.Root().Messages, func(a, b opencodetranscript.Message) int { return int(a.Seq - b.Seq) }) {
		t.Fatal("messages are not in sequence order")
	}
}

func TestForkCountsTheMessagesItCopied(t *testing.T) {
	store := open(t, "v2.sql")
	tree, err := store.Tree(forkOfFix)
	if err != nil {
		t.Fatal(err)
	}
	fork := tree.Root()
	if fork.ForkOf != fixSub || fork.Copied != 8 || len(fork.Messages) != 12 {
		t.Fatalf("fork of %q copied %d of %d messages, want 8 of 12 from %s", fork.ForkOf, fork.Copied, len(fork.Messages), fixSub)
	}
	original, err := store.Tree(fixSub)
	if err != nil {
		t.Fatal(err)
	}
	if original.Root().Copied != 0 {
		t.Fatalf("the original copied %d messages", original.Root().Copied)
	}
}

func TestV1SessionsAreReadInTheV2Shape(t *testing.T) {
	store := open(t, "v1.sql")
	if got := rootIDs(store); !slices.Contains(got, "ses_v1root") || slices.Contains(got, "ses_v1child") {
		t.Fatalf("roots = %v", got)
	}
	tree, err := store.Tree("ses_v1root")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Sessions) != 2 || tree.Sessions[1].ID != "ses_v1child" || tree.Root().Layout != "v1" {
		t.Fatalf("tree = %+v", tree.Sessions)
	}
	messages := tree.Root().Messages
	// One user message, and the assistant message split at its three steps.
	if len(messages) != 4 || messages[0].Type != "user" || messages[1].ID != "msg_v1a1" || messages[3].ID != "msg_v1a1#2" {
		t.Fatalf("messages = %+v", messages)
	}
	var user struct{ Text string }
	if err := json.Unmarshal(messages[0].Data, &user); err != nil || user.Text != "Fix the parser and commit it" {
		t.Fatalf("user text = %q, %v (synthetic parts are left out)", user.Text, err)
	}
	var step struct {
		Finish string
		Tokens struct{ Input, Output, Reasoning int64 }
	}
	if err := json.Unmarshal(messages[1].Data, &step); err != nil || step.Finish != "tool-calls" || step.Tokens.Input != 100 || step.Tokens.Reasoning != 5 {
		t.Fatalf("first step = %+v, %v", step, err)
	}
	var tool struct {
		Type, ID, Name string
		State          struct {
			Status string
			Error  struct{ Message string }
		}
	}
	if err := json.Unmarshal(messages[2].Content[0], &tool); err != nil || tool.Name != "edit" || tool.State.Status != "error" || tool.State.Error.Message == "" {
		t.Fatalf("converted tool = %+v, %v", tool, err)
	}
}

func TestV2RowsWinOverTheirV1Copies(t *testing.T) {
	store := open(t, "v2.sql", "v1.sql")
	info := store.Session(fixSub)
	if info == nil || info.Layout != "v2" || info.Title != "Fix sub" {
		t.Fatalf("session = %+v", info)
	}
	if got := rootIDs(store); !slices.Contains(got, "ses_v1root") {
		t.Fatalf("an unmigrated v1 session is missing: %v", got)
	}
}

func TestPayloadRoundTrips(t *testing.T) {
	tree, err := open(t, "v2.sql").Tree(addMul)
	if err != nil {
		t.Fatal(err)
	}
	body, err := opencodetranscript.EncodeTreePayload(tree)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := opencodetranscript.DecodeTreePayload(body)
	if err != nil {
		t.Fatal(err)
	}
	again, err := opencodetranscript.EncodeTreePayload(decoded)
	if err != nil || string(again) != string(body) {
		t.Fatalf("payload changed in a round trip: %v", err)
	}
	if _, err := opencodetranscript.DecodeTreePayload([]byte(`{"schema_version":99,"tree":{"sessions":[]}}`)); err == nil {
		t.Fatal("an unknown schema version decoded")
	}
}

func TestStoresInFindsChannelDatabases(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"opencode.db", "opencode-beta.db", "opencode.db-wal", "opencode-.db", "other.db"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := opencodetranscript.StoresIn(dir)
	want := []string{filepath.Join(dir, "opencode-beta.db"), filepath.Join(dir, "opencode.db")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stores = %v, want %v", got, want)
	}
}

func TestDataDirFollowsXDG(t *testing.T) {
	xdg := filepath.Join(t.TempDir(), "data")
	t.Setenv("XDG_DATA_HOME", xdg)
	if got := opencodetranscript.DataDir(); got != filepath.Join(xdg, "opencode") {
		t.Fatalf("DataDir = %q", got)
	}
	t.Setenv("XDG_DATA_HOME", "relative")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	if got := opencodetranscript.DataDir(); got != filepath.Join(home, ".local", "share", "opencode") {
		t.Fatalf("DataDir = %q", got)
	}
}

func TestOpenRefusesANonOpenCodeDatabase(t *testing.T) {
	path := opencodetest.Fixture(t, t.TempDir(), "other.db")
	if _, err := opencodetranscript.Open(path); err == nil {
		t.Fatal("opened a database with no session table")
	}
}

// A part written after its session's last update still moves the revision:
// OpenCode 2 finishes a turn's text after it last updates the session.
func TestRevisionFollowsMessagesWrittenAfterTheSession(t *testing.T) {
	store := opencodetest.New(t, t.TempDir())
	at := time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)
	store.Session("ses_rev", "", "/work/demo", at)
	store.User("ses_rev", "hello", at.Add(time.Second))
	store.Assistant("ses_rev", at.Add(2*time.Second), "Partial")
	revision := func() string {
		t.Helper()
		s, err := opencodetranscript.Open(store.Path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		r, err := s.Revision("ses_rev")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	before := revision()
	db, err := sql.Open("sqlite", store.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`UPDATE session_part SET time_updated = time_updated + 5000 WHERE session_id = 'ses_rev'`); err != nil {
		t.Fatal(err)
	}
	after := revision()
	if after == before {
		t.Fatalf("revision %s did not move", after)
	}
	if again := revision(); again != after {
		t.Fatalf("revision %s then %s", after, again)
	}
}
