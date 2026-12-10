// Package opencode finds OpenCode sessions in OpenCode's local SQLite
// stores. One store holds every session of a machine, so a session is the
// store's path plus the top-level session's id, and its one file is a
// payload holding the session and its subagents (opencodetranscript).
package opencode

import (
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/baum-ai/baum/sessions/collector/model"
	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/vendors"
)

const payloadName = "opencode-tree.json"

// File is one OpenCode store on disk.
type File struct {
	Path       string
	ModifiedAt time.Time
	SizeBytes  int64
}

// ListFiles expands storePaths into OpenCode store files. A file path is used
// as is; a directory is searched for opencode.db and opencode-<channel>.db.
// Empty storePaths means the stores in OpenCode's data directory.
//
// A store's modification time is the later of the database's and its
// write-ahead log's: OpenCode writes to the log, and the database file
// changes only when the log is checkpointed.
func ListFiles(storePaths []string) []File {
	paths := storePaths
	if len(paths) == 0 {
		paths = opencodetranscript.DefaultStorePaths()
	}
	var files []File
	seen := map[string]bool{}
	add := func(path string) {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || seen[path] {
			return
		}
		seen[path] = true
		modified := info.ModTime().UTC()
		if wal, err := os.Stat(path + "-wal"); err == nil && wal.ModTime().After(modified) {
			modified = wal.ModTime().UTC()
		}
		files = append(files, File{Path: path, ModifiedAt: modified, SizeBytes: info.Size()})
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			add(path)
			continue
		}
		for _, found := range opencodetranscript.StoresIn(path) {
			add(found)
		}
	}
	return files
}

// FindSessionsSince returns the OpenCode sessions under storePaths whose
// working directory is inside one of roots, without the sessions last
// updated before since, which are skipped before their messages are read.
// A zero since keeps every session.
func FindSessionsSince(storePaths, roots []string, since time.Time) ([]model.Session, model.ScanReport, error) {
	var report model.ScanReport
	byID := map[string]model.Session{}
	files := ListFiles(storePaths)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	for _, file := range files {
		found, storeReport := findStoreSessions(file.Path, roots, since)
		report.Merge(storeReport)
		for _, candidate := range found {
			current, exists := byID[candidate.SessionID]
			if !exists || current.ModifiedAt.Before(candidate.ModifiedAt) {
				byID[candidate.SessionID] = candidate
			}
		}
	}
	sessions := make([]model.Session, 0, len(byID))
	for _, session := range byID {
		sessions = append(sessions, session)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].ModifiedAt.Equal(sessions[j].ModifiedAt) {
			return sessions[i].ModifiedAt.Before(sessions[j].ModifiedAt)
		}
		return sessions[i].Path < sessions[j].Path
	})
	return sessions, report, nil
}

func findStoreSessions(path string, roots []string, since time.Time) ([]model.Session, model.ScanReport) {
	var report model.ScanReport
	store, err := opencodetranscript.Open(path)
	if err != nil {
		report.Add(path, err.Error())
		return nil, report
	}
	defer store.Close()

	var sessions []model.Session
	for _, root := range store.Roots() {
		workingDir := cleanDir(root.Directory)
		if workingDir == "" || !model.PathWithinAny(roots, workingDir) || model.IsAgentRun(workingDir) {
			continue
		}
		modifiedAt := millis(root.LastUpdatedAt)
		if !since.IsZero() && modifiedAt.Before(since) {
			continue
		}
		tree, err := store.Tree(root.ID)
		if err != nil {
			report.Add(path+"#"+root.ID, err.Error())
			continue
		}
		body, err := opencodetranscript.EncodeTreePayload(tree)
		if err != nil {
			report.Add(path+"#"+root.ID, err.Error())
			continue
		}
		sessions = append(sessions, model.Session{
			Source: vendors.OpenCode, Path: path + "#" + root.ID,
			SessionID: root.ID, WorkingDir: workingDir, ModifiedAt: modifiedAt, StartedAt: millis(root.CreatedAt),
			Files: []model.SessionFile{{Data: body, Name: payloadName, Kind: model.KindTranscript}},
		})
	}
	return sessions, report
}

// WorkingDir is one top-level session's working directory and last update.
type WorkingDir struct {
	WorkingDir string
	ModifiedAt time.Time
}

// SessionWorkingDirs lists the working directories of the top-level sessions
// in an OpenCode store without reading any messages.
func SessionWorkingDirs(path string) ([]WorkingDir, error) {
	store, err := opencodetranscript.Open(path)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	var dirs []WorkingDir
	for _, root := range store.Roots() {
		if dir := cleanDir(root.Directory); dir != "" {
			dirs = append(dirs, WorkingDir{WorkingDir: dir, ModifiedAt: millis(root.LastUpdatedAt)})
		}
	}
	return dirs, nil
}

func cleanDir(dir string) string {
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}

func millis(value int64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(value).UTC()
}
