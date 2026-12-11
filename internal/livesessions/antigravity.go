package livesessions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/collector/model"
)

// antigravityTranscript locates the transcript file for Antigravity
// conversation id under home (~/.gemini/{antigravity,antigravity-cli,antigravity-ide}
// and ANTIGRAVITY_APP_DATA_DIR), validating that it is a regular JSONL file
// inside an Antigravity brain directory. When hooks reported transcript.jsonl
// and transcript_full.jsonl sits beside it, the full transcript is preferred.
func antigravityTranscript(home, id, path string) (main, appDir, found string, err error) {
	dirs := antigravitytranscript.DefaultAppDirs(home)
	if path != "" {
		path = antigravitytranscript.PreferFullTranscript(path)
	} else {
		for _, dir := range dirs {
			if match := antigravitytranscript.TranscriptPath(dir, id); match != "" {
				path, found = match, match
				break
			}
		}
		if path == "" {
			return "", "", "", unavailable("Antigravity has no transcript of this session on this computer.")
		}
	}
	err = errNoStore
	for _, dir := range dirs {
		brain := filepath.Join(dir, "brain")
		resolved, storeErr := inStore(brain, path, func(name string) bool {
			return name == "transcript_full.jsonl" || name == "transcript.jsonl"
		})
		if storeErr == nil {
			return resolved, dir, found, nil
		}
		if storeErr != errNoStore {
			err = storeErr
		}
	}
	return "", "", "", err
}

// antigravityTitles caches per-conversation titles read from
// conversation_summaries.db keyed by dbPath and conversation id, stamped by
// the database and its -wal file so unchanged stores are not reopened and
// WAL-only title updates are picked up without scanning the whole table.
var antigravityTitles = struct {
	sync.Mutex
	entries map[string]antigravityTitleEntry
}{entries: map[string]antigravityTitleEntry{}}

type antigravityTitleEntry struct{ stamp, title string }

const antigravityTitlesMax = 1024

func antigravityDBStamp(dbPath string) (string, error) {
	var b strings.Builder
	for i, path := range []string{dbPath, dbPath + "-wal"} {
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

// buildAntigravityTree decodes a live Antigravity conversation's transcript
// (and any descendant subagent transcripts recorded in conversation_summaries.db)
// into a Tree ready for sessions.Map, breadth-first so every parent precedes
// its children.
func buildAntigravityTree(mainPath, appDir, id string) (*antigravitytranscript.Tree, error) {
	steps, err := antigravitytranscript.DecodeFile(mainPath)
	if err != nil {
		return nil, err
	}
	root := &antigravitytranscript.Session{
		ID:    id,
		Steps: steps,
	}
	tree := &antigravitytranscript.Tree{Sessions: []*antigravitytranscript.Session{root}}
	if appDir == "" {
		return tree, nil
	}
	dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)
	store, openErr := antigravitytranscript.Open(dbPath)
	if openErr != nil {
		return tree, nil
	}
	defer func() { _ = store.Close() }()

	if summary := store.Summary(id); summary != nil {
		root.Title = summary.Title
		root.AgentName = summary.AgentName
		root.AppDataDir = summary.AppDataDir
		root.LastModifiedAt = summary.LastModifiedAt
		if len(summary.WorkspacePaths) > 0 {
			root.WorkingDir = summary.WorkspacePaths[0]
		}
	}

	seen := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		parentID := queue[0]
		queue = queue[1:]
		for _, child := range store.Children(parentID) {
			if seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			childPath := antigravitytranscript.TranscriptPath(appDir, child.ID)
			if childPath == "" {
				continue
			}
			childSteps, decErr := antigravitytranscript.DecodeFile(childPath)
			if decErr != nil {
				continue
			}
			childDir := root.WorkingDir
			if len(child.WorkspacePaths) > 0 {
				childDir = child.WorkspacePaths[0]
			}
			tree.Sessions = append(tree.Sessions, &antigravitytranscript.Session{
				ID:             child.ID,
				ParentID:       child.ParentID,
				Title:          child.Title,
				AgentName:      child.AgentName,
				WorkingDir:     childDir,
				AppDataDir:     child.AppDataDir,
				LastModifiedAt: child.LastModifiedAt,
				Steps:          childSteps,
			})
			queue = append(queue, child.ID)
		}
	}
	return tree, nil
}

// antigravityFiles returns the session files for Location (main transcript
// plus any descendant subagent transcripts discovered in appDir).
func antigravityFiles(mainPath, appDir, id string) model.Files {
	files := model.Files{{Path: mainPath, Name: filepath.Base(mainPath), Kind: model.KindTranscript}}
	if appDir == "" || id == "" {
		return files
	}
	dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)
	store, err := antigravitytranscript.Open(dbPath)
	if err != nil {
		return files
	}
	defer func() { _ = store.Close() }()
	seenIDs := map[string]bool{id: true}
	seenPaths := map[string]bool{mainPath: true}
	queue := []string{id}
	for len(queue) > 0 {
		parentID := queue[0]
		queue = queue[1:]
		for _, child := range store.Children(parentID) {
			if seenIDs[child.ID] {
				continue
			}
			seenIDs[child.ID] = true
			p := antigravitytranscript.TranscriptPath(appDir, child.ID)
			if p != "" && !seenPaths[p] {
				seenPaths[p] = true
				files = append(files, model.SessionFile{Path: p, Name: filepath.Base(p), Kind: model.KindSubTranscript})
			}
			queue = append(queue, child.ID)
		}
	}
	return files
}

// readAntigravity scans an Antigravity JSONL transcript incrementally from
// from to to, populating the first prompt and live activity (tool calls,
// edited files, latest assistant reply and in-flight calls).
func readAntigravity(path string, from, to int64, scan *scanState) error {
	return eachLine(path, from, to, scan, func(line []byte, whole bool) {
		// Long GENERIC lines (large tool outputs) still consume the oldest
		// pending tool call and close it unless it is a foreground RUNNING step.
		if !whole {
			if bytes.Contains(line, []byte(`"type":"GENERIC"`)) || bytes.Contains(line, []byte(`"type": "GENERIC"`)) {
				running := bytes.Contains(line, []byte(`"status":"RUNNING"`)) || bytes.Contains(line, []byte(`"status": "RUNNING"`))
				backgrounded := bytes.Contains(line, []byte(`Tool is running as a background task`))
				consumePendingAntigravityTool(scan, !running || backgrounded)
			}
			return
		}
		var step antigravitytranscript.Step
		if json.Unmarshal(line, &step) != nil {
			return
		}
		switch step.Type {
		case antigravitytranscript.TypeUserInput:
			text := antigravitytranscript.CleanUserRequest(step.Content)
			scan.pendingTools = nil
			if text != "" {
				if scan.prompt == "" {
					scan.prompt = text
				}
				scan.act.prompted(text, true)
			} else {
				scan.act.prompted("", false)
			}
		case antigravitytranscript.TypePlannerResponse:
			if strings.TrimSpace(step.Content) != "" {
				scan.act.message = step.Content
			}
			// Any tool calls from a previous planner step have already handed
			// control back to the model; clear them so stale calls cannot keep
			// inFlight stuck true for the rest of the turn.
			clearPendingAntigravityTools(scan)
			for idx, tc := range step.ToolCalls {
				key := fmt.Sprintf("ag:%d:%d", step.StepIndex, idx)
				scan.act.called(key)
				scan.pendingTools = append(scan.pendingTools, key)
				scan.act.addStep(antigravityStep(tc, step.CreatedAt, &scan.act))
			}
		case antigravitytranscript.TypeGeneric:
			// A backgrounded tool writes a single RUNNING GENERIC step and
			// never writes a second GENERIC step (completion arrives as a
			// SYSTEM_MESSAGE), so always advance pendingTools and close
			// backgrounded handoffs.
			closeCall := step.Status != antigravitytranscript.StatusRunning ||
				strings.Contains(step.Content, "Tool is running as a background task")
			consumePendingAntigravityTool(scan, closeCall)
		}
	})
}

func consumePendingAntigravityTool(scan *scanState, closeCall bool) {
	if len(scan.pendingTools) == 0 {
		return
	}
	id := scan.pendingTools[0]
	scan.pendingTools = scan.pendingTools[1:]
	if closeCall {
		delete(scan.act.open, id)
	}
}

func clearPendingAntigravityTools(scan *scanState) {
	for _, id := range scan.pendingTools {
		delete(scan.act.open, id)
	}
	scan.pendingTools = nil
}

func antigravityStep(tc antigravitytranscript.ToolCall, at string, act *activityScan) rawStep {
	step := rawStep{tool: displayTool(tc.Name), at: at}
	var args struct {
		Path         string `json:"Path"`
		TargetFile   string `json:"TargetFile"`
		AbsolutePath string `json:"AbsolutePath"`
		CommandLine  string `json:"CommandLine"`
		Query        string `json:"Query"`
		Pattern      string `json:"Pattern"`
		Role         string `json:"Role"`
		TypeName     string `json:"TypeName"`
		URL          string `json:"Url"`
	}
	_ = json.Unmarshal(tc.Args, &args)
	filePath := args.Path
	if filePath == "" {
		filePath = args.TargetFile
	}
	if filePath == "" {
		filePath = args.AbsolutePath
	}
	switch strings.ToLower(tc.Name) {
	case "read_file", "view_file", "view_file_outline", "view_code_item":
		step.target, step.path = filePath, true
	case "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content":
		step.target, step.path = filePath, true
		act.addFile(filePath)
	case "run_command":
		step.target = firstLine(args.CommandLine)
	case "grep_search":
		if args.Query != "" {
			step.target = `"` + args.Query + `"`
		}
	case "find_by_name":
		step.target = args.Pattern
	case "search_web":
		step.target = args.Query
	case "read_url_content":
		step.target = args.URL
	case "invoke_subagent":
		if args.Role != "" {
			step.target = args.Role
		} else {
			step.target = args.TypeName
		}
	}
	return step
}

// antigravityTitle reads the conversation's title from conversation_summaries.db
// using an indexed single-row lookup cached by the database and -wal stamps.
func antigravityTitle(appDir, id string) string {
	if appDir == "" || id == "" {
		return ""
	}
	dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)
	stamp, err := antigravityDBStamp(dbPath)
	if err != nil {
		return ""
	}
	cacheKey := dbPath + "\x00" + id
	antigravityTitles.Lock()
	entry, ok := antigravityTitles.entries[cacheKey]
	antigravityTitles.Unlock()
	if ok && entry.stamp == stamp {
		return entry.title
	}
	summary, err := antigravitytranscript.ReadSummary(dbPath, id)
	if err != nil {
		return ""
	}
	title := ""
	if summary != nil {
		title = summary.Title
	}
	antigravityTitles.Lock()
	if len(antigravityTitles.entries) >= antigravityTitlesMax {
		clear(antigravityTitles.entries)
	}
	antigravityTitles.entries[cacheKey] = antigravityTitleEntry{stamp: stamp, title: title}
	antigravityTitles.Unlock()
	return title
}
