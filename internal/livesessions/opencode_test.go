package livesessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/agentsessions/opencodetranscript/opencodetest"
	"github.com/baum-ai/agentsessions/prompttext"
	"github.com/baum-ai/baum/internal/hookevents"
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

// plugin stands in for baum's OpenCode plugin: it claims the session's
// message as the plugin does, holds the claim for hold (the prompt), then
// acknowledges it, or puts the message back when fail is set. It sends what it
// claimed.
func plugin(t *testing.T, inbox string, hold time.Duration, fail bool) <-chan string {
	t.Helper()
	message := filepath.Join(inbox, openCodeID+".json")
	claim := message + ".4242.taken"
	taken := make(chan string, 1)
	go func() {
		defer close(taken)
		for range 300 {
			if os.Rename(message, claim) == nil {
				body, _ := os.ReadFile(claim)
				time.Sleep(hold)
				if fail {
					_ = os.Rename(claim, message)
				} else {
					_ = os.Rename(claim, message+".4242.sent")
				}
				taken <- string(body)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return taken
}

func inboxEntries(t *testing.T, inbox string) []string {
	t.Helper()
	entries, _ := os.ReadDir(inbox)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestOpenCodeInboxHandsTheMessageToThePlugin(t *testing.T) {
	f, store := openCodeFixture(t)
	sender := OpenCodeInbox{Tracker: f.tracker, Wait: 2 * time.Second}
	inbox := filepath.Join(filepath.Dir(store.Path), "baum-inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	taken := plugin(t, inbox, 300*time.Millisecond, false)
	start := time.Now()
	if err := sender.Send(context.Background(), openCodeID, "Run the tests"); err != nil {
		t.Fatal(err)
	}
	// Send waited for the prompt, not only the claim.
	if time.Since(start) < 300*time.Millisecond {
		t.Fatalf("returned after %s", time.Since(start))
	}
	var body struct {
		Text    string
		Expires int64
	}
	if err := json.Unmarshal([]byte(<-taken), &body); err != nil {
		t.Fatal(err)
	}
	if body.Text != prompttext.AppMessageLead+"\n\nRun the tests" {
		t.Fatalf("text %q", body.Text)
	}
	if expires := time.UnixMilli(body.Expires); expires.Before(start) || expires.After(start.Add(3*time.Second)) {
		t.Fatalf("expires %s", expires)
	}
	// Windows has no permission bits for a folder.
	if info, err := os.Stat(inbox); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Fatalf("inbox: %v %v", info, err)
	}
	if names := inboxEntries(t, inbox); len(names) != 0 {
		t.Fatalf("left in the inbox: %v", names)
	}
}

func TestOpenCodeInboxPromptStillRunningAtTheDeadlineWentThrough(t *testing.T) {
	f, store := openCodeFixture(t)
	sender := OpenCodeInbox{Tracker: f.tracker, Wait: 300 * time.Millisecond}
	inbox := filepath.Join(filepath.Dir(store.Path), "baum-inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	taken := plugin(t, inbox, time.Second, false)
	if err := sender.Send(context.Background(), openCodeID, "hello"); err != nil {
		t.Fatal(err)
	}
	// Until the prompt is done, another message waits its turn.
	if err := sender.Send(context.Background(), openCodeID, "again"); !errors.Is(err, errOpenCodeWaiting) {
		t.Fatalf("second send: %v", err)
	}
	<-taken
}

func TestOpenCodeInboxWithdrawsAMessageNoPluginTook(t *testing.T) {
	f, store := openCodeFixture(t)
	sender := OpenCodeInbox{Tracker: f.tracker, Wait: 300 * time.Millisecond}
	inbox := filepath.Join(filepath.Dir(store.Path), "baum-inbox")
	if err := sender.Send(context.Background(), openCodeID, "hello"); !errors.Is(err, ErrAgentGone) {
		t.Fatalf("err %v", err)
	}
	if names := inboxEntries(t, inbox); len(names) != 0 {
		t.Fatalf("left in the inbox: %v", names)
	}
	// A prompt that failed puts the message back: it is withdrawn too.
	taken := plugin(t, inbox, 50*time.Millisecond, true)
	if err := sender.Send(context.Background(), openCodeID, "hello"); !errors.Is(err, ErrAgentGone) {
		t.Fatalf("failed prompt: %v", err)
	}
	if <-taken == "" {
		t.Fatal("the plugin did not claim it")
	}
	if names := inboxEntries(t, inbox); len(names) != 0 {
		t.Fatalf("left in the inbox: %v", names)
	}
	// An id that is not one is never a path.
	if err := sender.Send(context.Background(), "../escape", "hello"); !errors.Is(err, ErrAgentGone) {
		t.Fatalf("err %v", err)
	}
}

func TestOpenCodeInboxConcurrentSendsNeverLoseAMessage(t *testing.T) {
	f, store := openCodeFixture(t)
	sender := OpenCodeInbox{Tracker: f.tracker, Wait: 300 * time.Millisecond}
	inbox := filepath.Join(filepath.Dir(store.Path), "baum-inbox")
	for range 5 {
		errs := make(chan error, 2)
		for _, text := range []string{"one", "two"} {
			go func() { errs <- sender.Send(context.Background(), openCodeID, text) }()
		}
		first, second := <-errs, <-errs
		// No plugin: each message is either refused or withdrawn, never
		// replaced by the other while both are reported sent.
		for _, err := range []error{first, second} {
			if !errors.Is(err, ErrAgentGone) && !errors.Is(err, errOpenCodeWaiting) {
				t.Fatalf("errors %v, %v", first, second)
			}
		}
		if names := inboxEntries(t, inbox); len(names) != 0 {
			t.Fatalf("left in the inbox: %v", names)
		}
	}
}

func TestOpenCodeInboxStaleFilesDoNotBlockNewMessages(t *testing.T) {
	f, store := openCodeFixture(t)
	sender := OpenCodeInbox{Tracker: f.tracker, Wait: 300 * time.Millisecond}
	inbox := filepath.Join(filepath.Dir(store.Path), "baum-inbox")
	message := filepath.Join(inbox, openCodeID+".json")
	claim := message + ".99.taken"
	other := filepath.Join(inbox, "ses_other.json")
	for _, path := range []string{message, claim, other} {
		write(t, path, `{"text":"earlier"}`)
	}
	// Fresh ones block: they may still be taken.
	if err := sender.Send(context.Background(), openCodeID, "hello"); !errors.Is(err, errOpenCodeWaiting) {
		t.Fatalf("err %v", err)
	}
	old := time.Now().Add(-time.Minute)
	for _, path := range []string{message, claim, other} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// Stale, they are swept: the new message is sent, and withdrawn since no
	// plugin takes it, rather than refused.
	if err := sender.Send(context.Background(), openCodeID, "hello"); !errors.Is(err, ErrAgentGone) {
		t.Fatalf("err %v", err)
	}
	if names := inboxEntries(t, inbox); len(names) != 0 {
		t.Fatalf("left in the inbox: %v", names)
	}
	// A stale claim left by a plugin that stopped does not hold the next
	// message back from the plugin that runs now.
	write(t, claim, `{"text":"earlier"}`)
	if err := os.Chtimes(claim, old, old); err != nil {
		t.Fatal(err)
	}
	taken := plugin(t, inbox, 0, false)
	if err := sender.Send(context.Background(), openCodeID, "hello"); err != nil {
		t.Fatal(err)
	}
	if body := <-taken; !strings.Contains(body, "hello") {
		t.Fatalf("took %q", body)
	}
	if names := inboxEntries(t, inbox); len(names) != 0 {
		t.Fatalf("left in the inbox: %v", names)
	}
}

func TestOpenCodeRevisionIsReadAgainOnlyWhenTheDatabaseChanged(t *testing.T) {
	_, store := openCodeFixture(t)
	first, err := openCodeRevision(store.Path, openCodeID)
	if err != nil {
		t.Fatal(err)
	}
	// Unchanged files: the remembered revision, without opening the database.
	key := store.Path + "\x00" + openCodeID
	openCodeFiles.Lock()
	entry := openCodeFiles.revisions[key]
	entry.revision = "remembered"
	openCodeFiles.revisions[key] = entry
	openCodeFiles.Unlock()
	if got, _ := openCodeRevision(store.Path, openCodeID); got != "remembered" {
		t.Fatalf("read again: %s", got)
	}
	store.User(openCodeID, "more", t0.Add(time.Minute))
	got, err := openCodeRevision(store.Path, openCodeID)
	if err != nil || got == "remembered" || got == first {
		t.Fatalf("after a write: %q %v (first %q)", got, err, first)
	}
	if found, ok := findOpenCodeStore(store.Path, openCodeID); !ok || found != store.Path {
		t.Fatalf("found %q %v", found, ok)
	}
	if _, err := openCodeRevision(store.Path, "ses_missing"); err == nil {
		t.Fatal("revision of a missing session")
	}
}
