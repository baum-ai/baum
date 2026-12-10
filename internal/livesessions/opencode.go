package livesessions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
// OpenCode plugin, which runs in the OpenCode server that runs the session:
// the message is written to baum-inbox/<session id>.json beside the OpenCode
// database the session's hooks named (else in OpenCode's data folder), and the
// plugin takes it (renames, reads and removes it) and prompts the session
// with it. Send waits for the plugin to take it; a message no plugin took in
// time is withdrawn, and the session's agent taken to be gone.
type OpenCodeInbox struct {
	// Tracker says which database a session's hooks named.
	Tracker *Tracker
	// Wait bounds the wait for the plugin, which looks every second; zero is
	// openCodeInboxWait.
	Wait time.Duration
}

const openCodeInboxWait = 5 * time.Second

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
	body, err := json.Marshal(map[string]string{"text": framed(text)})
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
	if _, err := os.Stat(message); err == nil {
		return errors.New("an earlier message to this OpenCode session is still waiting")
	}
	if err := os.Rename(temp.Name(), message); err != nil {
		return fmt.Errorf("writing the OpenCode message: %w", err)
	}
	wait := cmp.Or(o.Wait, openCodeInboxWait)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(message); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		select {
		case <-tick.C:
			continue
		case <-ctx.Done():
		case <-deadline.C:
		}
		// Withdraw it; one taken meanwhile went through.
		if err := os.Remove(message); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrAgentGone
	}
}
