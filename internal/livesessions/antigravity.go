package livesessions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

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

// antigravitySummary reads conversation metadata from conversation_summaries.db
// inside appDir, returning nil when absent or unreadable.
func antigravitySummary(appDir, id string) *antigravitytranscript.Summary {
	if appDir == "" || id == "" {
		return nil
	}
	dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)
	store, err := antigravitytranscript.Open(dbPath)
	if err != nil {
		return nil
	}
	defer func() { _ = store.Close() }()
	return store.Summary(id)
}

// buildAntigravityTree decodes a live Antigravity conversation's transcript
// (and any child subagent transcripts recorded in conversation_summaries.db)
// into a Tree ready for sessions.Map.
func buildAntigravityTree(mainPath, appDir, id string) (*antigravitytranscript.Tree, error) {
	steps, err := antigravitytranscript.DecodeFile(mainPath)
	if err != nil {
		return nil, err
	}
	root := &antigravitytranscript.Session{
		ID:    id,
		Steps: steps,
	}
	var children []*antigravitytranscript.Summary
	if appDir != "" {
		dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)
		if store, openErr := antigravitytranscript.Open(dbPath); openErr == nil {
			if summary := store.Summary(id); summary != nil {
				root.Title = summary.Title
				root.AgentName = summary.AgentName
				root.AppDataDir = summary.AppDataDir
				root.LastModifiedAt = summary.LastModifiedAt
				if len(summary.WorkspacePaths) > 0 {
					root.WorkingDir = summary.WorkspacePaths[0]
				}
			}
			children = store.Children(id)
			_ = store.Close()
		}
	}
	tree := &antigravitytranscript.Tree{Sessions: []*antigravitytranscript.Session{root}}
	if appDir == "" || len(children) == 0 {
		return tree, nil
	}
	seen := map[string]bool{id: true}
	for _, child := range children {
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
	}
	return tree, nil
}

// antigravityFiles returns the session files for Location (main transcript
// plus any subagent transcripts discovered in appDir).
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
	seen := map[string]bool{mainPath: true}
	for _, child := range store.Children(id) {
		p := antigravitytranscript.TranscriptPath(appDir, child.ID)
		if p != "" && !seen[p] {
			seen[p] = true
			files = append(files, model.SessionFile{Path: p, Name: filepath.Base(p), Kind: model.KindSubTranscript})
		}
	}
	return files
}

// readAntigravity scans an Antigravity JSONL transcript incrementally from
// from to to, populating the first prompt and live activity (tool calls,
// edited files, latest assistant reply and in-flight calls).
func readAntigravity(path string, from, to int64, scan *scanState) error {
	return eachLine(path, from, to, scan, func(line []byte, whole bool) {
		// Long GENERIC lines (large tool outputs) still close the oldest
		// pending tool call unless their status is RUNNING.
		if !whole {
			if bytes.Contains(line, []byte(`"type":"GENERIC"`)) || bytes.Contains(line, []byte(`"type": "GENERIC"`)) {
				if !bytes.Contains(line, []byte(`"status":"RUNNING"`)) && !bytes.Contains(line, []byte(`"status": "RUNNING"`)) {
					closePendingAntigravityTool(scan)
				}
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
			scan.pendingTools = nil
			for idx, tc := range step.ToolCalls {
				key := fmt.Sprintf("ag:%d:%d", step.StepIndex, idx)
				scan.act.called(key)
				scan.pendingTools = append(scan.pendingTools, key)
				scan.act.addStep(antigravityStep(tc, step.CreatedAt, &scan.act))
			}
		case antigravitytranscript.TypeGeneric:
			if step.Status != antigravitytranscript.StatusRunning {
				closePendingAntigravityTool(scan)
			}
		}
	})
}

func closePendingAntigravityTool(scan *scanState) {
	if len(scan.pendingTools) == 0 {
		return
	}
	id := scan.pendingTools[0]
	scan.pendingTools = scan.pendingTools[1:]
	delete(scan.act.open, id)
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

// antigravityTitle reads the conversation's title from summaryDB (falling back
// to empty string when missing).
func antigravityTitle(appDir, id string) string {
	if s := antigravitySummary(appDir, id); s != nil {
		return s.Title
	}
	return ""
}

// antigravitySummaryDB returns the path to conversation_summaries.db inside
// appDir if it exists, or "".
func antigravitySummaryDB(appDir string) string {
	if appDir == "" {
		return ""
	}
	dbPath := filepath.Join(appDir, antigravitytranscript.SummaryDBName)
	if info, err := os.Stat(dbPath); err == nil && !info.IsDir() {
		return dbPath
	}
	return ""
}

var _ = errors.Is
var _ = slices.Contains[[]string, string]
