// Package antigravitytranscript reads Google Antigravity (desktop app, IDE,
// and agy CLI) local session stores and JSONL transcripts.
//
// Antigravity stores per-surface data under ~/.gemini:
//   - ~/.gemini/antigravity (Antigravity 2.0 desktop app)
//   - ~/.gemini/antigravity-cli (agy CLI)
//   - ~/.gemini/antigravity-ide (Antigravity IDE)
//
// Each surface keeps a SQLite metadata database (conversation_summaries.db)
// holding conversation titles, workspace URIs, parent links and timestamps,
// and per-conversation JSONL transcripts under
// brain/<conversation_id>/.system_generated/logs/transcript_full.jsonl (with
// transcript.jsonl as a compact sibling).
package antigravitytranscript

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/sessions/sqliteread"
)

// SummaryDBName is the SQLite file holding conversation summaries in each
// Antigravity app data directory.
const SummaryDBName = "conversation_summaries.db"

// AppDirNames are the standard per-surface directories under ~/.gemini.
var AppDirNames = []string{"antigravity", "antigravity-cli", "antigravity-ide"}

// DefaultAppDirs returns the Antigravity app data directories under home
// (empty means the current user's home), plus ANTIGRAVITY_APP_DATA_DIR when
// set to an absolute path and home is either empty or the current user's home.
func DefaultAppDirs(home string) []string {
	realHome, _ := os.UserHomeDir()
	explicitHome := home != ""
	if !explicitHome {
		home = realHome
	}
	var dirs []string
	add := func(dir string) {
		if dir == "" || !filepath.IsAbs(dir) {
			return
		}
		dir = filepath.Clean(dir)
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if home != "" {
		for _, name := range AppDirNames {
			add(filepath.Join(home, ".gemini", name))
		}
	}
	includeEnv := !explicitHome || (realHome != "" && filepath.Clean(home) == filepath.Clean(realHome))
	if includeEnv {
		if envDir := os.Getenv("ANTIGRAVITY_APP_DATA_DIR"); filepath.IsAbs(envDir) {
			add(envDir)
		}
	}
	return dirs
}

// IsAppDir reports whether path looks like an Antigravity app data directory
// (holds conversation_summaries.db or a brain directory).
func IsAppDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, SummaryDBName)); err == nil {
		return true
	}
	if info, err := os.Stat(filepath.Join(dir, "brain")); err == nil && info.IsDir() {
		return true
	}
	return false
}

// safeConversationID restricts conversation IDs used in file paths.
var safeConversationID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// TranscriptPath returns the transcript file for conversation id under appDir,
// preferring transcript_full.jsonl over transcript.jsonl. Empty when neither
// exists or id is unsafe.
func TranscriptPath(appDir, id string) string {
	if appDir == "" || !safeConversationID.MatchString(id) {
		return ""
	}
	logsDir := filepath.Join(appDir, "brain", id, ".system_generated", "logs")
	for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
		candidate := filepath.Join(logsDir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

// PreferFullTranscript returns transcript_full.jsonl beside path when path
// names transcript.jsonl and the full file exists as a regular file; otherwise
// it returns path unchanged.
func PreferFullTranscript(path string) string {
	if filepath.Base(path) != "transcript.jsonl" {
		return path
	}
	full := filepath.Join(filepath.Dir(path), "transcript_full.jsonl")
	if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() {
		return full
	}
	return path
}

// FindTranscript looks up conversation id's transcript across appDirs.
func FindTranscript(appDirs []string, id string) (transcriptPath, appDir string) {
	for _, dir := range appDirs {
		if p := TranscriptPath(dir, id); p != "" {
			return p, dir
		}
	}
	return "", ""
}

// Summary is one row from conversation_summaries.db.
type Summary struct {
	ID             string    `json:"id"`
	ParentID       string    `json:"parent_id,omitempty"`
	Title          string    `json:"title,omitempty"`
	WorkspacePaths []string  `json:"workspace_paths,omitempty"`
	AgentName      string    `json:"agent_name,omitempty"`
	AppDataDir     string    `json:"app_data_dir,omitempty"`
	Status         string    `json:"status,omitempty"`
	StepCount      int       `json:"step_count,omitempty"`
	LastModifiedAt time.Time `json:"last_modified_at,omitzero"`
}

// Store is one open conversation_summaries.db database.
type Store struct {
	db        *sqliteread.DB
	summaries map[string]*Summary
}

// Open opens a conversation_summaries.db read-only and loads its summary rows.
func Open(path string) (*Store, error) {
	db, err := sqliteread.Open(path)
	if err != nil {
		return nil, err
	}
	store := &Store{db: db, summaries: map[string]*Summary{}}
	if err := store.readSummaries(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Summary returns the metadata for conversation id, or nil.
func (s *Store) Summary(id string) *Summary {
	if s == nil {
		return nil
	}
	return s.summaries[id]
}

// Summaries returns all conversation summaries sorted by ID.
func (s *Store) Summaries() []*Summary {
	if s == nil {
		return nil
	}
	out := make([]*Summary, 0, len(s.summaries))
	for _, item := range s.summaries {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Children returns the summaries whose ParentID is parentID, sorted by ID.
func (s *Store) Children(parentID string) []*Summary {
	if s == nil || parentID == "" {
		return nil
	}
	var out []*Summary
	for _, item := range s.summaries {
		if item.ParentID == parentID {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ReadSummary reads a single conversation's summary row from dbPath using an
// indexed prefix lookup on conversation_id, avoiding a full table scan. It
// returns (nil, nil) when the conversation is not in the database.
func ReadSummary(dbPath, id string) (*Summary, error) {
	if dbPath == "" || id == "" {
		return nil, nil
	}
	db, err := sqliteread.Open(dbPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	if _, ok := db.Table("conversation_summaries"); !ok {
		return nil, errors.New("conversation_summaries table not found")
	}
	var found *Summary
	err = db.ScanPrefix("conversation_summaries", "conversation_id", id, func(row sqliteread.Row) error {
		rowID, _ := row.Text("conversation_id")
		rowID = strings.TrimSpace(rowID)
		if rowID != id {
			return nil
		}
		found = summaryFromRow(rowID, row)
		return sqliteread.ErrStopScan
	})
	if err != nil {
		return nil, fmt.Errorf("reading conversation_summaries: %w", err)
	}
	if found != nil && found.ParentID == "" {
		if _, ok := db.Table("conversation_parents"); ok {
			_ = db.ScanPrefix("conversation_parents", "conversation_id", id, func(row sqliteread.Row) error {
				cid, _ := row.Text("conversation_id")
				pid, _ := row.Text("parent_id")
				if strings.TrimSpace(cid) == id && strings.TrimSpace(pid) != "" {
					found.ParentID = strings.TrimSpace(pid)
					return sqliteread.ErrStopScan
				}
				return nil
			})
		}
	}
	return found, nil
}

func summaryFromRow(id string, row sqliteread.Row) *Summary {
	title, _ := row.Text("title")
	workspaceURIs, _ := row.Text("workspace_uris")
	status, _ := row.Text("status")
	agentName, _ := row.Text("agent_name")
	parentID, _ := row.Text("parent_conversation_id")
	appDataDir, _ := row.Text("app_data_dir")
	lastMod, _ := row.Value("last_modified_time")
	var stepCount int
	if v, ok := row.Value("step_count"); ok {
		if n, ok := v.(int64); ok {
			stepCount = int(n)
		}
	}
	return &Summary{
		ID:             id,
		ParentID:       strings.TrimSpace(parentID),
		Title:          strings.TrimSpace(title),
		WorkspacePaths: ParseWorkspaceURIs(workspaceURIs),
		AgentName:      strings.TrimSpace(agentName),
		AppDataDir:     strings.TrimSpace(appDataDir),
		Status:         strings.TrimSpace(status),
		StepCount:      stepCount,
		LastModifiedAt: parseDBTime(lastMod),
	}
}

func (s *Store) readSummaries() error {
	if _, ok := s.db.Table("conversation_summaries"); !ok {
		return errors.New("conversation_summaries table not found")
	}
	err := s.db.Scan("conversation_summaries", func(row sqliteread.Row) error {
		id, _ := row.Text("conversation_id")
		id = strings.TrimSpace(id)
		if id == "" {
			return nil
		}
		s.summaries[id] = summaryFromRow(id, row)
		return nil
	})
	if err != nil {
		return fmt.Errorf("reading conversation_summaries: %w", err)
	}
	// Supplement parent links from conversation_parents when present.
	if _, ok := s.db.Table("conversation_parents"); ok {
		_ = s.db.Scan("conversation_parents", func(row sqliteread.Row) error {
			cid, _ := row.Text("conversation_id")
			pid, _ := row.Text("parent_id")
			cid, pid = strings.TrimSpace(cid), strings.TrimSpace(pid)
			if cid != "" && pid != "" {
				if item := s.summaries[cid]; item != nil && item.ParentID == "" {
					item.ParentID = pid
				}
			}
			return nil
		})
	}
	return nil
}

// ParseWorkspaceURIs decodes Antigravity's JSON array of file:// workspace URIs
// into cleaned local directory paths.
func ParseWorkspaceURIs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var uris []string
	if err := json.Unmarshal([]byte(raw), &uris); err != nil {
		return nil
	}
	var paths []string
	for _, entry := range uris {
		if p := fileURIToPath(entry); p != "" && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return paths
}

func fileURIToPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		if filepath.IsAbs(raw) {
			return filepath.Clean(raw)
		}
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "file") {
		return ""
	}
	p := parsed.Path
	if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
		if runtime.GOOS == "windows" {
			return filepath.Clean(`\\` + parsed.Host + filepath.FromSlash(p))
		}
		return ""
	}
	// Strip leading slash on Windows drive paths like file:///C:/work/...
	if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
		p = p[1:]
	}
	if p == "" {
		return ""
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

var dbTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
}

func parseDBTime(v any) time.Time {
	switch value := v.(type) {
	case time.Time:
		return value.UTC()
	case string:
		return parseTimeString(value)
	case []byte:
		return parseTimeString(string(value))
	case int64:
		return unixTime(value)
	case float64:
		return unixTime(int64(value))
	}
	return time.Time{}
}

func parseTimeString(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range dbTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return unixTime(n)
	}
	return time.Time{}
}

func unixTime(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	if n > 1_000_000_000_000 {
		return time.UnixMilli(n).UTC()
	}
	return time.Unix(n, 0).UTC()
}
