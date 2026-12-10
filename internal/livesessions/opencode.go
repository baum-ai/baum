package livesessions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/prompttext"
)

// openCodeStores are the OpenCode databases a session may be in, those beside
// the one its hooks named first: baum's plugin names the database of
// OpenCode's own data folder, which the daemon's environment may not share.
// A named file that is not called like an OpenCode database is not read.
func openCodeStores(path string) []string {
	var paths []string
	if filepath.IsAbs(path) && opencodetranscript.IsStoreName(filepath.Base(path)) {
		paths = opencodetranscript.StoresIn(filepath.Dir(path))
	}
	for _, p := range opencodetranscript.DefaultStorePaths() {
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return paths
}

// openCodeFiles remembers, per session, the OpenCode database found to hold
// it, and the revision last read from it with the stamp of the database's
// files then: OpenCode's database holds every session of the computer, and
// opening it reads its whole session table. An unchanged database is not
// opened again, and a session's database is not looked for again while it
// exists. The maps are emptied when they grow past openCodeFilesMax.
var openCodeFiles = struct {
	sync.Mutex
	found     map[string]string
	revisions map[string]openCodeRevisionEntry
}{found: map[string]string{}, revisions: map[string]openCodeRevisionEntry{}}

type openCodeRevisionEntry struct{ stamp, revision string }

const openCodeFilesMax = 1024

// findOpenCodeStore is the OpenCode database holding the session id, looked
// for in openCodeStores(path) once and remembered.
func findOpenCodeStore(path, id string) (string, bool) {
	openCodeFiles.Lock()
	store, ok := openCodeFiles.found[id]
	openCodeFiles.Unlock()
	if ok {
		if _, err := os.Stat(store); err == nil {
			return store, true
		}
	}
	store, ok = opencodetranscript.FindStore(openCodeStores(path), id)
	openCodeFiles.Lock()
	defer openCodeFiles.Unlock()
	if !ok {
		delete(openCodeFiles.found, id)
		return "", false
	}
	if len(openCodeFiles.found) >= openCodeFilesMax {
		clear(openCodeFiles.found)
	}
	openCodeFiles.found[id] = store
	return store, true
}

// openCodeStamp identifies the state of a database's files: the database and
// its write-ahead log, which OpenCode writes first.
func openCodeStamp(store string) (string, error) {
	var b strings.Builder
	for i, path := range []string{store, store + "-wal"} {
		info, err := os.Stat(path)
		if err != nil {
			if i > 0 && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", err
		}
		fmt.Fprintf(&b, "%d:%d;", info.Size(), info.ModTime().UnixNano())
	}
	return b.String(), nil
}

// openCodeRevision fingerprints one session and its subagents in OpenCode's
// database, read again only when the database's files changed. A database
// that no longer holds the session is forgotten as its database.
func openCodeRevision(store, id string) (string, error) {
	key := store + "\x00" + id
	stamp, err := openCodeStamp(store)
	if err != nil {
		return "", err
	}
	openCodeFiles.Lock()
	entry, ok := openCodeFiles.revisions[key]
	openCodeFiles.Unlock()
	if ok && entry.stamp == stamp {
		return entry.revision, nil
	}
	db, err := opencodetranscript.Open(store)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	revision, err := db.Revision(id)
	openCodeFiles.Lock()
	defer openCodeFiles.Unlock()
	if err != nil {
		delete(openCodeFiles.revisions, key)
		if openCodeFiles.found[id] == store {
			delete(openCodeFiles.found, id)
		}
		return "", err
	}
	if len(openCodeFiles.revisions) >= openCodeFilesMax {
		clear(openCodeFiles.revisions)
	}
	openCodeFiles.revisions[key] = openCodeRevisionEntry{stamp: stamp, revision: revision}
	return revision, nil
}

// readOpenCode reads what describes an OpenCode session from its database:
// the title OpenCode generated, the first and latest prompts, and what its
// assistant messages did. The session's rows are read whole each time they
// changed (its revision), so scan starts afresh; its subagents are not read.
func readOpenCode(store, id string, scan *scanState) error {
	db, err := opencodetranscript.Open(store)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	session, err := db.Transcript(id)
	if err != nil {
		return err
	}
	*scan = scanState{generated: session.Title}
	for _, message := range session.Messages[min(session.Copied, len(session.Messages)):] {
		switch message.Type {
		case opencodetranscript.TypeUser:
			var data struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(message.Data, &data) != nil || strings.TrimSpace(data.Text) == "" {
				continue
			}
			// A message the app sent opens with the lead the agent is told;
			// the person typed what follows it.
			text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(data.Text), prompttext.AppMessageLead))
			if scan.prompt == "" {
				scan.prompt = text
			}
			scan.act.prompted(text, true)
		case opencodetranscript.TypeAssistant:
			scan.act.openCodeActivity(message)
		}
	}
	return nil
}

// openCodeActivity reads an assistant message of an OpenCode session: its
// tool calls as steps and the files they write, a call without a result yet
// as one still running, and its text as the latest message.
func (a *activityScan) openCodeActivity(message opencodetranscript.Message) {
	var texts []string
	for _, raw := range message.Content {
		var entry struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			ID    string `json:"id"`
			Name  string `json:"name"`
			State struct {
				Status string          `json:"status"`
				Input  json.RawMessage `json:"input"`
			} `json:"state"`
			Time struct {
				Created int64 `json:"created"`
			} `json:"time"`
		}
		if json.Unmarshal(raw, &entry) != nil {
			continue
		}
		switch entry.Type {
		case "text":
			if strings.TrimSpace(entry.Text) != "" {
				texts = append(texts, entry.Text)
			}
		case "tool":
			switch entry.State.Status {
			case "completed", "error":
				delete(a.open, entry.ID)
			default:
				a.called(entry.ID)
			}
			at := ""
			if entry.Time.Created > 0 {
				at = time.UnixMilli(entry.Time.Created).UTC().Format(time.RFC3339Nano)
			}
			a.addStep(a.openCodeStep(entry.Name, entry.State.Input, at))
		}
	}
	if len(texts) > 0 {
		a.message = strings.Join(texts, "\n")
	}
}

// openCodeStep is an OpenCode tool call as a step, named as Claude Code's
// tools are where they do the same, and the files it writes.
func (a *activityScan) openCodeStep(name string, raw json.RawMessage, at string) rawStep {
	var in struct {
		FilePath    string `json:"filePath"`
		FilePathAlt string `json:"file_path"`
		Path        string `json:"path"`
		Command     string `json:"command"`
		Pattern     string `json:"pattern"`
		URL         string `json:"url"`
		Query       string `json:"query"`
		Description string `json:"description"`
		PatchText   string `json:"patchText"`
	}
	_ = json.Unmarshal(raw, &in)
	file := cmp.Or(in.FilePath, in.FilePathAlt, in.Path)
	step := rawStep{tool: name, at: at}
	switch strings.ToLower(name) {
	case "shell", "bash":
		step.tool, step.target = "Bash", firstLine(in.Command)
	case "read", "list", "ls":
		step.tool, step.target, step.path = "Read", file, true
	case "edit", "multiedit":
		step.tool, step.target, step.path = "Edit", file, true
		a.addFile(file)
	case "write":
		step.tool, step.target, step.path = "Write", file, true
		a.addFile(file)
	case "patch", "apply_patch":
		step.tool = "Edit"
		files := patchFiles(in.PatchText)
		for _, f := range files {
			a.addFile(f)
		}
		if len(files) > 0 {
			step.target, step.path = files[0], true
		}
	case "grep":
		step.tool, step.target = "Grep", `"`+in.Pattern+`"`
		if in.Path != "" {
			step.target += " in " + in.Path
		}
	case "glob":
		step.tool, step.target = "Glob", in.Pattern
	case "webfetch":
		step.tool, step.target = "WebFetch", in.URL
	case "websearch":
		step.tool, step.target = "WebSearch", in.Query
	case "subagent", "task":
		step.tool, step.target = "Agent", in.Description
	default:
		step.tool = displayTool(name)
	}
	return step
}

// OpenCodeInbox sends the app's messages to OpenCode sessions through baum's
// OpenCode plugin, which runs in the OpenCode server that runs the session.
// The message is written to baum-inbox/<session id>.json beside the OpenCode
// database the session's hooks named (else in OpenCode's data folder), with
// the time it expires. The plugin claims it by renaming it to
// <session id>.json.<pid>.taken, prompts the session, and renames the claim
// to <session id>.json.<pid>.sent once the prompt was accepted; a prompt that
// failed puts it back, and an expired message is removed unsent. Send waits
// for that acknowledgement. A message still waiting at the deadline is withdrawn and
// the session's agent taken to be gone; one still being prompted then went
// through.
type OpenCodeInbox struct {
	// Tracker says which database a session's hooks named.
	Tracker *Tracker
	// Wait bounds the wait for the plugin, which looks every second; zero is
	// openCodeInboxWait.
	Wait time.Duration
}

const openCodeInboxWait = 5 * time.Second

// errOpenCodeWaiting is a message sent while an earlier one to the same
// session still waits.
var errOpenCodeWaiting = errors.New("an earlier message to this OpenCode session is still waiting")

// Send is a Sender.
func (o OpenCodeInbox) Send(ctx context.Context, id, text string) error {
	if !safeID.MatchString(id) {
		return ErrAgentGone
	}
	dir := ""
	if o.Tracker != nil {
		if _, path, ok := o.Tracker.Lookup(AgentOpenCode, id); ok && filepath.IsAbs(path) && opencodetranscript.IsStoreName(filepath.Base(path)) {
			dir = filepath.Dir(path)
		}
	}
	if dir == "" {
		dir = opencodetranscript.DataDir()
	}
	if dir == "" {
		return errors.New("OpenCode's data folder is unknown")
	}
	inbox := filepath.Join(dir, "baum-inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		return fmt.Errorf("creating the OpenCode inbox: %w", err)
	}
	wait := cmp.Or(o.Wait, openCodeInboxWait)
	sweepOpenCodeInbox(inbox, time.Now().Add(-2*wait))
	body, err := json.Marshal(map[string]any{"text": framed(text), "expires": time.Now().Add(wait).UnixMilli()})
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(inbox, ".message-*.tmp")
	if err != nil {
		return fmt.Errorf("writing the OpenCode message: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.Write(body)
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("writing the OpenCode message: %w", err)
	}
	message := filepath.Join(inbox, id+".json")
	if claims, _ := filepath.Glob(filepath.Join(inbox, id+".json.*.taken")); len(claims) > 0 {
		// An earlier message is still being prompted, and would come back
		// where this one is if that failed.
		return errOpenCodeWaiting
	}
	// An acknowledgement left is an earlier message's, prompted after its
	// Send stopped waiting.
	acknowledged(inbox, id)
	// A link, unlike a rename, never replaces a message already there.
	if err := os.Link(temp.Name(), message); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errOpenCodeWaiting
		}
		return fmt.Errorf("writing the OpenCode message: %w", err)
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if acknowledged(inbox, id) {
			return nil
		}
		select {
		case <-tick.C:
			continue
		case <-ctx.Done():
		case <-deadline.C:
		}
		// Withdraw it; one taken meanwhile went through, or is going through.
		if err := os.Remove(message); errors.Is(err, os.ErrNotExist) {
			if acknowledged(inbox, id) {
				return nil
			}
			if claims, _ := filepath.Glob(filepath.Join(inbox, id+".json.*.taken")); len(claims) > 0 {
				return nil
			}
			// Neither sent nor being prompted: it expired unsent, or a failed
			// prompt has just put it back.
			_ = os.Remove(message)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrAgentGone
	}
}

// acknowledged reports, and removes, the plugin's acknowledgement that the
// session's message was prompted.
func acknowledged(inbox, id string) bool {
	acks, _ := filepath.Glob(filepath.Join(inbox, id+".json.*.sent"))
	for _, ack := range acks {
		_ = os.Remove(ack)
	}
	return len(acks) > 0
}

// sweepOpenCodeInbox removes the messages, claims and temporary files of the
// inbox last changed before stale: left behind by a daemon or a plugin that
// stopped, they would block new messages to their session.
func sweepOpenCodeInbox(inbox string, stale time.Time) {
	entries, err := os.ReadDir(inbox)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".taken") && !strings.HasSuffix(name, ".sent") && !strings.HasSuffix(name, ".tmp") {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(stale) {
			_ = os.Remove(filepath.Join(inbox, name))
		}
	}
}
