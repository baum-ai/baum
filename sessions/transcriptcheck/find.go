package transcriptcheck

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/codextranscript"
	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/collector/antigravity"
	"github.com/baum-ai/baum/sessions/collector/claudecode"
	collectcodex "github.com/baum-ai/baum/sessions/collector/codex"
	"github.com/baum-ai/baum/sessions/collector/model"
	"github.com/baum-ai/baum/sessions/cursortranscript"
	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/vendors"
)

// ClaudeSessions lists the Claude Code sessions at path, last modified at or
// after since (zero for all): a main transcript (<session>.jsonl), a project
// directory, a projects directory (~/.claude/projects) or a Claude
// configuration directory that holds one (~/.claude). Each session's files
// are named as discovery names them, subagent transcripts included.
func ClaudeSessions(path string, since time.Time) ([]collector.Session, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	var mains []string
	if !info.IsDir() {
		mains = []string{path}
	} else {
		if projects := filepath.Join(path, "projects"); isDir(projects) {
			path = projects
		}
		mains = jsonlIn(path)
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() {
				mains = append(mains, jsonlIn(filepath.Join(path, entry.Name()))...)
			}
		}
	}
	slices.Sort(mains)
	var out []collector.Session
	for _, main := range mains {
		modified, ok := modifiedSince(main, since)
		if !ok {
			continue
		}
		out = append(out, model.Session{
			Source: vendors.ClaudeCode, Path: main,
			SessionID:  strings.TrimSuffix(filepath.Base(main), ".jsonl"),
			ModifiedAt: modified, Files: claudecode.SessionFiles(main),
		})
	}
	return out, nil
}

// CodexSessions lists the Codex sessions at path, last modified at or after
// since: a Codex home (~/.codex), whose store is indexed as discovery indexes
// it so each root rollout comes with its children and fork sources, or else
// a rollout file or a directory of them, each read alone.
func CodexSessions(path string, since time.Time) ([]collector.Session, error) {
	if !isDir(filepath.Join(path, "sessions")) {
		return codexRollouts(path, since)
	}
	entries, _, err := collectcodex.ScanStore(path)
	if err != nil {
		return nil, err
	}
	tree := collectcodex.NewTree(entries)
	var out []collector.Session
	for _, entry := range entries {
		if entry.Meta == nil || entry.Class != codextranscript.ThreadRoot {
			continue
		}
		modified, ok := modifiedSince(entry.Path, since)
		if !ok {
			continue
		}
		s := model.Session{Source: vendors.Codex, Path: entry.Path, SessionID: entry.Meta.ID, ModifiedAt: modified}
		files, err := tree.Find(entry)
		if err != nil {
			s.Files = collectcodex.RootFile(entry.Path)
			s.Warnings = []string{fmt.Sprintf("the session's child rollouts could not be found: %v", err)}
		} else {
			s.Files = files
		}
		out = append(out, s)
	}
	return out, nil
}

// codexRollouts lists every rollout under path as a session of its own.
func codexRollouts(path string, since time.Time) ([]collector.Session, error) {
	var out []collector.Session
	err := filepath.WalkDir(path, func(file string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !codextranscript.IsRolloutName(entry.Name()) {
			return err
		}
		if modified, ok := modifiedSince(file, since); ok {
			out = append(out, model.Session{Source: vendors.Codex, Path: file, ModifiedAt: modified, Files: collectcodex.RootFile(file)})
		}
		return nil
	})
	return out, err
}

// CursorSessions lists the conversations of the Cursor store (state.vscdb)
// at path updated at or after since, each with its whole tree, as discovery
// reads them but without keeping only one repository's.
func CursorSessions(path string, since time.Time) ([]collector.Session, error) {
	store, err := cursortranscript.Open(path)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	discovery, err := store.Discover()
	if err != nil {
		return nil, err
	}
	var out []collector.Session
	for _, root := range discovery.Roots() {
		if !root.HasData {
			continue
		}
		updated := time.UnixMilli(root.LastUpdatedAt)
		if !since.IsZero() && root.LastUpdatedAt != 0 && updated.Before(since) {
			continue
		}
		s := model.Session{Source: vendors.Cursor, Path: path + "#" + root.ComposerID, SessionID: root.ComposerID, ModifiedAt: updated}
		tree, err := store.Tree(root.ComposerID)
		if err == nil {
			var body []byte
			body, err = cursortranscript.EncodeTreePayload(tree)
			s.Files = []model.SessionFile{{Data: body, Name: "composer.json", Kind: model.KindTranscript}}
		}
		if err != nil {
			// Mapping a session with no tree fails, which reports this one.
			s.Files = nil
			s.Warnings = []string{fmt.Sprintf("reading the conversation's tree: %v", err)}
		}
		out = append(out, s)
	}
	return out, nil
}

// OpenCodeSessions lists the top-level sessions of the OpenCode store at
// path (opencode.db, or a directory holding one such as OpenCode's data
// directory) updated at or after since, each with its whole tree, as
// discovery reads them but without keeping only one repository's.
func OpenCodeSessions(path string, since time.Time) ([]collector.Session, error) {
	stores := []string{path}
	if isDir(path) {
		stores = opencodetranscript.StoresIn(path)
	}
	var out []collector.Session
	for _, file := range stores {
		store, err := opencodetranscript.Open(file)
		if err != nil {
			return nil, err
		}
		for _, root := range store.Roots() {
			updated := time.UnixMilli(root.LastUpdatedAt)
			if !since.IsZero() && root.LastUpdatedAt != 0 && updated.Before(since) {
				continue
			}
			s := model.Session{Source: vendors.OpenCode, Path: file + "#" + root.ID, SessionID: root.ID, ModifiedAt: updated}
			tree, err := store.Tree(root.ID)
			if err == nil {
				var body []byte
				body, err = opencodetranscript.EncodeTreePayload(tree)
				s.Files = []model.SessionFile{{Data: body, Name: "opencode-tree.json", Kind: model.KindTranscript}}
			}
			if err != nil {
				s.Files = nil
				s.Warnings = []string{fmt.Sprintf("reading the session's tree: %v", err)}
			}
			out = append(out, s)
		}
		_ = store.Close()
	}
	return out, nil
}

// AntigravitySessions lists the top-level Antigravity conversations under
// path (a conversation_summaries.db, an app data directory such as
// ~/.gemini/antigravity-cli, or ~/.gemini) updated at or after since.
func AntigravitySessions(path string, since time.Time) ([]collector.Session, error) {
	appDirs := antigravity.AppDirs([]string{path})
	if len(appDirs) == 0 {
		return nil, nil
	}
	var out []collector.Session
	seen := map[string]bool{}
	for _, dir := range appDirs {
		dbPath := filepath.Join(dir, antigravitytranscript.SummaryDBName)
		store, err := antigravitytranscript.Open(dbPath)
		if err != nil {
			continue
		}
		for _, summary := range store.Summaries() {
			if summary.ParentID != "" || seen[summary.ID] {
				continue
			}
			tPath, _ := antigravitytranscript.FindTranscript(appDirs, summary.ID)
			if tPath == "" {
				continue
			}
			updated := summary.LastModifiedAt
			if info, err := os.Stat(tPath); err == nil && info.ModTime().UTC().After(updated) {
				updated = info.ModTime().UTC()
			}
			if !since.IsZero() && !updated.IsZero() && updated.Before(since) {
				continue
			}
			seen[summary.ID] = true
			s := model.Session{Source: vendors.Antigravity, Path: tPath, SessionID: summary.ID, ModifiedAt: updated}
			steps, err := antigravitytranscript.DecodeFile(tPath)
			if err == nil {
				var workingDir string
				if len(summary.WorkspacePaths) > 0 {
					workingDir = summary.WorkspacePaths[0]
				}
				tree := &antigravitytranscript.Tree{
					Sessions: []*antigravitytranscript.Session{{
						ID:             summary.ID,
						Title:          summary.Title,
						AgentName:      summary.AgentName,
						WorkingDir:     workingDir,
						AppDataDir:     summary.AppDataDir,
						LastModifiedAt: summary.LastModifiedAt,
						Steps:          steps,
					}},
				}
				var body []byte
				body, err = antigravitytranscript.EncodeTreePayload(tree)
				if err == nil {
					s.Files = []model.SessionFile{{Data: body, Name: "antigravity-tree.json", Kind: model.KindTranscript}}
				}
			}
			if err != nil {
				s.Files = nil
				s.Warnings = []string{fmt.Sprintf("reading the session's transcript: %v", err)}
			}
			out = append(out, s)
		}
		_ = store.Close()
	}
	return out, nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// jsonlIn lists the .jsonl files directly in dir.
func jsonlIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jsonl") {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	return out
}

func modifiedSince(path string, since time.Time) (time.Time, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), since.IsZero() || !info.ModTime().Before(since)
}
