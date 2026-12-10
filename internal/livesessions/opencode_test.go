package livesessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/hookevents"
	"github.com/baum-ai/baum/sessions/opencodetranscript/opencodetest"
	"github.com/baum-ai/baum/sessions/prompttext"
)

const openCodeID = "ses_0001demo"

// openCodeFixture tracks the OpenCode session openCodeID, whose hooks name
// a store in a data folder of its own that is not the daemon's.
func openCodeFixture(t *testing.T) (*transcriptFixture, *opencodetest.Store) {
	t.Helper()
	f := newTranscriptFixture(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(f.home, "daemon-data"))
	t.Setenv("OPENCODE_DB", "")
	dir := filepath.Join(f.home, "opencode-data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store := opencodetest.New(t, dir)
	store.Session(openCodeID, "", "/work/demo", t0)
	e := hookevents.New(hookevents.KindAgent, AgentOpenCode, "user-prompt-submit", "/work/demo", "test")
	e.Time = f.clock.now
	e.Session = &hookevents.Session{ID: openCodeID, Cwd: "/work/demo", TranscriptPath: store.Path}
	if !apply(f.tracker, e) {
		t.Fatal("not tracked")
	}
	return f, store
}

func TestOpenCodeTitleAndActivityComeFromItsStore(t *testing.T) {
	f, store := openCodeFixture(t)
	at := t0.Add(time.Second)
	store.User(openCodeID, "Add the users index", at)
	store.Assistant(openCodeID, at.Add(time.Second), "Added the index.",
		opencodetest.Tool{Name: "shell", Input: map[string]string{"command": "go test ./...\necho done"}, Start: at.Add(2 * time.Second), End: at.Add(3 * time.Second)},
		opencodetest.Tool{Name: "write", Input: map[string]string{"filePath": "/work/demo/db/users.sql"}, Start: at.Add(4 * time.Second), End: at.Add(5 * time.Second)},
		opencodetest.Tool{Name: "apply_patch", Input: map[string]string{"patchText": "*** Begin Patch\n*** Update File: /work/demo/db/a.sql\n@@\n+x\n*** End Patch"}, Start: at.Add(6 * time.Second), End: at.Add(7 * time.Second)},
		opencodetest.Tool{Name: "lsp_hover", Input: map[string]string{}, Start: at.Add(8 * time.Second), End: at.Add(9 * time.Second)},
	)
	// A message the app sent: the person wrote what follows the lead.
	store.User(openCodeID, prompttext.AppMessageLead+"\n\nAlso drop the old one", at.Add(10*time.Second))

	if got := titles(t, f)["opencode/"+openCodeID]; got != "Session "+openCodeID {
		t.Fatalf("title %q", got)
	}
	a := activities(t, f)["opencode/"+openCodeID]
	if a == nil {
		t.Fatal("no activity")
	}
	want := []Step{
		{"Bash", "go test ./...", "2026-10-20T09:00:03Z"},
		{"Write", "db/users.sql", "2026-10-20T09:00:05Z"},
		{"Edit", "db/a.sql", "2026-10-20T09:00:07Z"},
	}
	if len(a.Steps) != 4 || a.Steps[3].Tool == "" || a.Steps[3].Tool == "Bash" {
		t.Fatalf("steps %+v", a.Steps)
	}
	for i := range want {
		if a.Steps[i] != want[i] {
			t.Fatalf("step %d: %+v, want %+v", i, a.Steps[i], want[i])
		}
	}
	if a.FilesTouched != 2 || a.LastMessage != "Added the index." || a.LastPrompt != "Also drop the old one" {
		t.Fatalf("activity %+v", a)
	}
}

func TestOpenCodeStoresStartBesideTheNamedOne(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "daemon"))
	t.Setenv("OPENCODE_DB", "")
	named := filepath.Join(dir, "oc", "opencode.db")
	write(t, named, "")
	daemon := filepath.Join(dir, "daemon", "opencode", "opencode.db")
	write(t, daemon, "")
	if got := openCodeStores(named); len(got) != 2 || got[0] != named || got[1] != daemon {
		t.Fatalf("stores %v", got)
	}
	// A file not named like an OpenCode store is not read.
	other := filepath.Join(dir, "oc", "secrets.db")
	write(t, other, "")
	if got := openCodeStores(other); len(got) != 1 || got[0] != daemon {
		t.Fatalf("stores %v", got)
	}
}

func TestOpenCodeInboxHandsTheMessageToThePlugin(t *testing.T) {
	f, store := openCodeFixture(t)
	inbox := OpenCodeInbox{Tracker: f.tracker, Wait: 2 * time.Second}
	message := filepath.Join(filepath.Dir(store.Path), "baum-inbox", openCodeID+".json")
	taken := make(chan string, 1)
	go func() {
		// The plugin looks every second; this one sooner.
		for range 200 {
			body, err := os.ReadFile(message)
			if err == nil && os.Remove(message) == nil {
				taken <- string(body)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		taken <- ""
	}()
	if err := inbox.Send(context.Background(), openCodeID, "Run the tests"); err != nil {
		t.Fatal(err)
	}
	var body struct{ Text string }
	if err := json.Unmarshal([]byte(<-taken), &body); err != nil {
		t.Fatal(err)
	}
	if body.Text != prompttext.AppMessageLead+"\n\nRun the tests" {
		t.Fatalf("text %q", body.Text)
	}
	if info, err := os.Stat(filepath.Dir(message)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("inbox: %v %v", info, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(message))
	if len(entries) != 0 {
		t.Fatalf("left in the inbox: %v", entries)
	}
}

func TestOpenCodeInboxWithdrawsAMessageNoPluginTook(t *testing.T) {
	f, store := openCodeFixture(t)
	inbox := OpenCodeInbox{Tracker: f.tracker, Wait: 200 * time.Millisecond}
	dir := filepath.Join(filepath.Dir(store.Path), "baum-inbox")
	if err := inbox.Send(context.Background(), openCodeID, "hello"); !errors.Is(err, ErrAgentGone) {
		t.Fatalf("err %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left in the inbox: %v", entries)
	}
	// One still waiting is not overwritten.
	waiting := filepath.Join(dir, openCodeID+".json")
	write(t, waiting, `{"text":"earlier"}`)
	if err := inbox.Send(context.Background(), openCodeID, "hello"); err == nil || !strings.Contains(err.Error(), "still waiting") {
		t.Fatalf("err %v", err)
	}
	if body, _ := os.ReadFile(waiting); string(body) != `{"text":"earlier"}` {
		t.Fatalf("earlier message changed: %s", body)
	}
	// An id that is not one is never a path.
	if err := inbox.Send(context.Background(), "../escape", "hello"); !errors.Is(err, ErrAgentGone) {
		t.Fatalf("err %v", err)
	}
}
