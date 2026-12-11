// Package antigravity discovers Antigravity (desktop app, IDE, and agy CLI)
// sessions from their local ~/.gemini/antigravity* stores.
package antigravity

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/collector/model"
	"github.com/baum-ai/baum/sessions/vendors"
)

const payloadName = "antigravity-tree.json"

// File is one Antigravity summary store on disk.
type File struct {
	Path       string
	ModifiedAt time.Time
	SizeBytes  int64
}

// AppDirs resolves storePaths into Antigravity app data directories. Each
// entry may be a conversation_summaries.db file, an app data directory
// (holding conversation_summaries.db or brain/), or a parent directory such as
// ~/.gemini containing antigravity* subdirectories. Empty means
// antigravitytranscript.DefaultAppDirs("").
func AppDirs(storePaths []string) []string {
	if len(storePaths) == 0 {
		var existing []string
		for _, dir := range antigravitytranscript.DefaultAppDirs("") {
			if antigravitytranscript.IsAppDir(dir) {
				existing = append(existing, dir)
			}
		}
		return existing
	}
	var dirs []string
	add := func(dir string) {
		dir = filepath.Clean(dir)
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, p := range storePaths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			add(filepath.Dir(p))
			continue
		}
		if antigravitytranscript.IsAppDir(p) {
			add(p)
			continue
		}
		for _, name := range antigravitytranscript.AppDirNames {
			sub := filepath.Join(p, name)
			if antigravitytranscript.IsAppDir(sub) {
				add(sub)
			}
		}
	}
	return dirs
}

// ListFiles returns the conversation_summaries.db files across storePaths.
func ListFiles(storePaths []string) []File {
	var files []File
	seen := map[string]bool{}
	for _, dir := range AppDirs(storePaths) {
		dbPath := filepath.Join(dir, antigravitytranscript.SummaryDBName)
		info, err := os.Stat(dbPath)
		if err != nil || info.IsDir() || seen[dbPath] {
			continue
		}
		seen[dbPath] = true
		modified := info.ModTime().UTC()
		if wal, err := os.Stat(dbPath + "-wal"); err == nil && wal.ModTime().After(modified) {
			modified = wal.ModTime().UTC()
		}
		files = append(files, File{Path: dbPath, ModifiedAt: modified, SizeBytes: info.Size()})
	}
	return files
}

// FindSessionsSince returns Antigravity sessions under storePaths whose
// workspace matches one of roots, skipping sessions last modified before since
// before reading their transcripts.
func FindSessionsSince(storePaths, roots []string, since time.Time) ([]model.Session, model.ScanReport, error) {
	var report model.ScanReport
	appDirs := AppDirs(storePaths)
	if len(appDirs) == 0 {
		return nil, report, nil
	}

	summaries, children, loadReport := loadMergedSummaries(appDirs)
	report.Merge(loadReport)

	var sessions []model.Session
	for _, summary := range summaries {
		if summary.ParentID != "" {
			continue
		}
		workingDir := matchingWorkspace(summary.WorkspacePaths, roots)
		if workingDir == "" {
			continue
		}
		transcriptPath, ownerDir := antigravitytranscript.FindTranscript(appDirs, summary.ID)
		if transcriptPath == "" {
			continue
		}
		modifiedAt := treeModifiedAt(summary, transcriptPath, ownerDir, appDirs, children)
		if !since.IsZero() && !modifiedAt.IsZero() && modifiedAt.Before(since) {
			continue
		}

		tree, startedAt, latestMod, err := buildTree(summary, transcriptPath, ownerDir, workingDir, appDirs, children)
		if err != nil {
			report.Add(transcriptPath, err.Error())
			continue
		}
		if latestMod.After(modifiedAt) {
			modifiedAt = latestMod
		}
		body, err := antigravitytranscript.EncodeTreePayload(tree)
		if err != nil {
			report.Add(transcriptPath, err.Error())
			continue
		}
		sessions = append(sessions, model.Session{
			Source:     vendors.Antigravity,
			Path:       transcriptPath,
			SessionID:  summary.ID,
			WorkingDir: workingDir,
			ModifiedAt: modifiedAt,
			StartedAt:  startedAt,
			Files:      []model.SessionFile{{Data: body, Name: payloadName, Kind: model.KindTranscript}},
		})
	}
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].ModifiedAt.Equal(sessions[j].ModifiedAt) {
			return sessions[i].ModifiedAt.Before(sessions[j].ModifiedAt)
		}
		return sessions[i].Path < sessions[j].Path
	})
	return sessions, report, nil
}

// AllSessions lists every top-level Antigravity conversation under storePaths
// updated at or after since, with its full subagent tree, without filtering by
// repository root. Unreadable transcripts are returned with Warnings set so
// transcriptcheck reports them rather than silently skipping them.
func AllSessions(storePaths []string, since time.Time) ([]model.Session, error) {
	appDirs := AppDirs(storePaths)
	if len(appDirs) == 0 {
		return nil, nil
	}
	summaries, children, _ := loadMergedSummaries(appDirs)
	var sessions []model.Session
	for _, summary := range summaries {
		if summary.ParentID != "" {
			continue
		}
		transcriptPath, ownerDir := antigravitytranscript.FindTranscript(appDirs, summary.ID)
		if transcriptPath == "" {
			continue
		}
		modifiedAt := treeModifiedAt(summary, transcriptPath, ownerDir, appDirs, children)
		if !since.IsZero() && !modifiedAt.IsZero() && modifiedAt.Before(since) {
			continue
		}
		var workingDir string
		if len(summary.WorkspacePaths) > 0 {
			workingDir = cleanDir(summary.WorkspacePaths[0])
		}
		s := model.Session{
			Source:     vendors.Antigravity,
			Path:       transcriptPath,
			SessionID:  summary.ID,
			WorkingDir: workingDir,
			ModifiedAt: modifiedAt,
		}
		tree, startedAt, latestMod, err := buildTree(summary, transcriptPath, ownerDir, workingDir, appDirs, children)
		if err == nil {
			if latestMod.After(s.ModifiedAt) {
				s.ModifiedAt = latestMod
			}
			s.StartedAt = startedAt
			var body []byte
			body, err = antigravitytranscript.EncodeTreePayload(tree)
			if err == nil {
				s.Files = []model.SessionFile{{Data: body, Name: payloadName, Kind: model.KindTranscript}}
			}
		}
		if err != nil {
			s.Files = nil
			s.Warnings = []string{fmt.Sprintf("reading the session's transcript: %v", err)}
		}
		sessions = append(sessions, s)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].ModifiedAt.Equal(sessions[j].ModifiedAt) {
			return sessions[i].ModifiedAt.Before(sessions[j].ModifiedAt)
		}
		return sessions[i].Path < sessions[j].Path
	})
	return sessions, nil
}

// WorkingDir is one top-level session's workspace directory and last update.
type WorkingDir struct {
	WorkingDir string
	ModifiedAt time.Time
}

// SessionWorkingDirs lists the workspace directories of top-level conversations
// in one conversation_summaries.db store without reading any transcripts.
func SessionWorkingDirs(path string) ([]WorkingDir, error) {
	store, err := antigravitytranscript.Open(path)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	var dirs []WorkingDir
	for _, s := range store.Summaries() {
		if s.ParentID != "" {
			continue
		}
		for _, ws := range s.WorkspacePaths {
			if dir := cleanDir(ws); dir != "" {
				dirs = append(dirs, WorkingDir{WorkingDir: dir, ModifiedAt: s.LastModifiedAt})
			}
		}
	}
	return dirs, nil
}

func loadMergedSummaries(appDirs []string) (map[string]*antigravitytranscript.Summary, map[string][]*antigravitytranscript.Summary, model.ScanReport) {
	var report model.ScanReport
	merged := map[string]*antigravitytranscript.Summary{}
	for _, dir := range appDirs {
		dbPath := filepath.Join(dir, antigravitytranscript.SummaryDBName)
		if _, err := os.Stat(dbPath); err != nil {
			continue
		}
		store, err := antigravitytranscript.Open(dbPath)
		if err != nil {
			report.Add(dbPath, err.Error())
			continue
		}
		for _, s := range store.Summaries() {
			cur, ok := merged[s.ID]
			if !ok {
				cp := *s
				cp.WorkspacePaths = slices.Clone(s.WorkspacePaths)
				merged[s.ID] = &cp
				continue
			}
			for _, ws := range s.WorkspacePaths {
				if !slices.Contains(cur.WorkspacePaths, ws) {
					cur.WorkspacePaths = append(cur.WorkspacePaths, ws)
				}
			}
			if cur.Title == "" || (s.Title != "" && s.LastModifiedAt.After(cur.LastModifiedAt)) {
				cur.Title = s.Title
			}
			if cur.ParentID == "" {
				cur.ParentID = s.ParentID
			}
			if cur.AgentName == "" {
				cur.AgentName = s.AgentName
			}
			if s.LastModifiedAt.After(cur.LastModifiedAt) {
				cur.LastModifiedAt = s.LastModifiedAt
				if s.Status != "" {
					cur.Status = s.Status
				}
			}
		}
		_ = store.Close()
	}
	children := map[string][]*antigravitytranscript.Summary{}
	for _, s := range merged {
		if s.ParentID != "" {
			children[s.ParentID] = append(children[s.ParentID], s)
		}
	}
	for pid := range children {
		sort.Slice(children[pid], func(i, j int) bool { return children[pid][i].ID < children[pid][j].ID })
	}
	return merged, children, report
}

// treeModifiedAt returns the latest modification time across root, its
// transcript file, and every descendant subagent's summary and transcript file,
// without decoding any JSONL files.
func treeModifiedAt(
	root *antigravitytranscript.Summary,
	rootPath, ownerDir string,
	appDirs []string,
	children map[string][]*antigravitytranscript.Summary,
) time.Time {
	latest := root.LastModifiedAt
	if info, err := os.Stat(rootPath); err == nil && info.ModTime().UTC().After(latest) {
		latest = info.ModTime().UTC()
	}
	seen := map[string]bool{root.ID: true}
	queue := []string{root.ID}
	searchDirs := append([]string{ownerDir}, appDirs...)
	for len(queue) > 0 {
		parentID := queue[0]
		queue = queue[1:]
		for _, child := range children[parentID] {
			if seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			if child.LastModifiedAt.After(latest) {
				latest = child.LastModifiedAt
			}
			if childPath, _ := antigravitytranscript.FindTranscript(searchDirs, child.ID); childPath != "" {
				if info, err := os.Stat(childPath); err == nil && info.ModTime().UTC().After(latest) {
					latest = info.ModTime().UTC()
				}
			}
			queue = append(queue, child.ID)
		}
	}
	return latest
}

func buildTree(
	root *antigravitytranscript.Summary,
	rootPath, ownerDir, workingDir string,
	appDirs []string,
	children map[string][]*antigravitytranscript.Summary,
) (*antigravitytranscript.Tree, time.Time, time.Time, error) {
	rootSteps, err := antigravitytranscript.DecodeFile(rootPath)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	var startedAt time.Time
	for _, st := range rootSteps {
		if ts := st.ParseTimestamp(); ts != nil {
			startedAt = *ts
			break
		}
	}
	latestMod := root.LastModifiedAt
	if info, err := os.Stat(rootPath); err == nil && info.ModTime().UTC().After(latestMod) {
		latestMod = info.ModTime().UTC()
	}

	tree := &antigravitytranscript.Tree{
		Sessions: []*antigravitytranscript.Session{
			{
				ID:             root.ID,
				Title:          root.Title,
				AgentName:      root.AgentName,
				WorkingDir:     workingDir,
				AppDataDir:     root.AppDataDir,
				LastModifiedAt: root.LastModifiedAt,
				Steps:          rootSteps,
			},
		},
	}

	// Collect subagent conversations breadth-first so every parent precedes its children.
	seen := map[string]bool{root.ID: true}
	queue := []string{root.ID}
	searchDirs := append([]string{ownerDir}, appDirs...)
	for len(queue) > 0 {
		parentID := queue[0]
		queue = queue[1:]
		for _, child := range children[parentID] {
			if seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			childPath, _ := antigravitytranscript.FindTranscript(searchDirs, child.ID)
			if childPath == "" {
				continue
			}
			steps, err := antigravitytranscript.DecodeFile(childPath)
			if err != nil {
				continue
			}
			if child.LastModifiedAt.After(latestMod) {
				latestMod = child.LastModifiedAt
			}
			if info, err := os.Stat(childPath); err == nil && info.ModTime().UTC().After(latestMod) {
				latestMod = info.ModTime().UTC()
			}
			childDir := workingDir
			if len(child.WorkspacePaths) > 0 {
				if d := cleanDir(child.WorkspacePaths[0]); d != "" {
					childDir = d
				}
			}
			tree.Sessions = append(tree.Sessions, &antigravitytranscript.Session{
				ID:             child.ID,
				ParentID:       child.ParentID,
				Title:          child.Title,
				AgentName:      child.AgentName,
				WorkingDir:     childDir,
				AppDataDir:     child.AppDataDir,
				LastModifiedAt: child.LastModifiedAt,
				Steps:          steps,
			})
			queue = append(queue, child.ID)
		}
	}
	return tree, startedAt, latestMod, nil
}

func matchingWorkspace(workspaces, roots []string) string {
	for _, ws := range workspaces {
		dir := cleanDir(ws)
		if dir != "" && model.PathWithinAny(roots, dir) && !model.IsAgentRun(dir) {
			return dir
		}
	}
	return ""
}

func cleanDir(dir string) string {
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}
