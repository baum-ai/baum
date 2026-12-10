// Package opencodetranscript reads OpenCode's local SQLite store.
//
// OpenCode keeps every session of a machine in one database,
// opencode.db (opencode-<channel>.db for some release channels) under its
// data directory: $XDG_DATA_HOME/opencode, else ~/.local/share/opencode, on
// every platform. The store is opened read-only through sqliteread, so a
// store OpenCode is writing to is read safely, write-ahead log included.
//
// Two layouts exist. OpenCode 2 writes session_v2, session_message and
// session_part; OpenCode 1 wrote session, message and part. OpenCode 2
// copies the old tables into the new ones in the background and leaves the
// old ones in place, so a session is read from session_v2 when it is there
// and from session otherwise. A v1 session is converted to the v2 shape here,
// so the mapper reads one shape.
package opencodetranscript

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/baum-ai/baum/sessions/sqliteread"
)

// DataDir is OpenCode's data directory: $XDG_DATA_HOME/opencode, else
// ~/.local/share/opencode. OpenCode uses the XDG layout on macOS and Windows
// too. It is "" when neither can be resolved.
func DataDir() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "opencode")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "opencode")
}

// DefaultStorePaths are the stores in OpenCode's data directory, and the one
// OPENCODE_DB names when it is an absolute path.
func DefaultStorePaths() []string {
	var paths []string
	if dir := DataDir(); dir != "" {
		paths = append(paths, StoresIn(dir)...)
	}
	if override := os.Getenv("OPENCODE_DB"); filepath.IsAbs(override) && !slices.Contains(paths, override) {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			paths = append(paths, override)
		}
	}
	return paths
}

// StoresIn lists the OpenCode stores directly inside dir: opencode.db and
// opencode-<channel>.db.
func StoresIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() && IsStoreName(entry.Name()) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths
}

// IsStoreName reports whether name is an OpenCode store's file name.
func IsStoreName(name string) bool {
	if name == "opencode.db" {
		return true
	}
	channel, ok := strings.CutPrefix(name, "opencode-")
	return ok && strings.HasSuffix(channel, ".db") && len(channel) > len(".db")
}

// Store is one open OpenCode database.
type Store struct {
	db *sqliteread.DB
	// sessions are the store's sessions by id, v2 rows over v1 ones.
	sessions map[string]*SessionInfo
}

// SessionInfo is one session row, without its messages.
type SessionInfo struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id,omitempty"`
	// ForkOf is the session this one was forked from; ForkThrough the last
	// message of it the fork copied.
	ForkOf      string `json:"fork_of,omitempty"`
	ForkThrough string `json:"fork_through,omitempty"`
	Directory   string `json:"directory"`
	Title       string `json:"title,omitempty"`
	Version     string `json:"version,omitempty"`
	// CreatedAt and UpdatedAt are Unix milliseconds.
	CreatedAt int64 `json:"created_at"`
	UpdatedAt int64 `json:"updated_at"`
	// Layout is "v2" or "v1": the tables the session is read from.
	Layout string `json:"layout"`
}

// Open opens the store at path read-only and reads its session rows.
func Open(path string) (*Store, error) {
	db, err := sqliteread.Open(path)
	if err != nil {
		return nil, err
	}
	store := &Store{db: db, sessions: map[string]*SessionInfo{}}
	if err := store.readSessions(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close releases the store.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) has(table string) bool {
	_, ok := s.db.Table(table)
	return ok
}

func (s *Store) readSessions() error {
	if !s.has("session_v2") && !s.has("session") {
		return errors.New("not an OpenCode store: no session table")
	}
	if s.has("session_v2") {
		if err := s.db.Scan("session_v2", func(row sqliteread.Row) error {
			info := sessionRow(row, "v2")
			if raw, ok := row.Text("fork_boundary"); ok {
				var boundary struct {
					MessageID string `json:"messageID"`
				}
				if json.Unmarshal([]byte(raw), &boundary) == nil {
					info.ForkThrough = boundary.MessageID
				}
			}
			s.sessions[info.ID] = info
			return nil
		}); err != nil {
			return fmt.Errorf("reading session_v2: %w", err)
		}
	}
	if s.has("session") && s.has("message") && s.has("part") {
		if err := s.db.Scan("session", func(row sqliteread.Row) error {
			info := sessionRow(row, "v1")
			if _, migrated := s.sessions[info.ID]; !migrated {
				s.sessions[info.ID] = info
			}
			return nil
		}); err != nil {
			return fmt.Errorf("reading session: %w", err)
		}
	}
	return nil
}

func sessionRow(row sqliteread.Row, layout string) *SessionInfo {
	text := func(column string) string {
		value, _ := row.Text(column)
		return value
	}
	return &SessionInfo{
		ID: text("id"), ParentID: text("parent_id"), ForkOf: text("fork_session_id"),
		Directory: text("directory"), Title: text("title"), Version: text("version"),
		CreatedAt: integer(row, "time_created"), UpdatedAt: integer(row, "time_updated"),
		Layout: layout,
	}
}

func integer(row sqliteread.Row, column string) int64 {
	value, _ := row.Value(column)
	switch v := value.(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}

// Session is the session row with this id, or nil.
func (s *Store) Session(id string) *SessionInfo { return s.sessions[id] }

// Revision fingerprints a top-level session and its subagents: it changes
// when any of them is updated.
func (s *Store) Revision(rootID string) (string, error) {
	root := s.sessions[rootID]
	if root == nil {
		return "", fmt.Errorf("no OpenCode session %s", rootID)
	}
	latest, count := root.UpdatedAt, 1
	for _, child := range s.descendants(rootID, s.childrenByParent()) {
		latest, count = max(latest, child.UpdatedAt), count+1
	}
	// OpenCode 2 writes a message's last update after its session's: the
	// session row alone would miss the turn's final text.
	var rows []int64
	if root.Layout == "v2" {
		for _, table := range []string{"session_message", "session_part"} {
			if !s.has(table) {
				continue
			}
			updated, n, err := s.db.MaxCount(table, "session_id", rootID, "time_updated")
			if err != nil {
				return "", fmt.Errorf("reading %s: %w", table, err)
			}
			latest, rows = max(latest, updated), append(rows, n)
		}
	}
	return fmt.Sprintf("opencode:%s:%d:%d:%v", rootID, latest, count, rows), nil
}

// FindStore is the first of paths whose store holds the session id.
func FindStore(paths []string, id string) (string, bool) {
	for _, path := range paths {
		store, err := Open(path)
		if err != nil {
			continue
		}
		found := store.Session(id) != nil
		_ = store.Close()
		if found {
			return path, true
		}
	}
	return "", false
}

// Root is one top-level session and what discovery needs to know of it
// without reading its messages.
type Root struct {
	*SessionInfo
	// LastUpdatedAt is the latest update time across the session and its
	// subagents, in Unix milliseconds.
	LastUpdatedAt int64
}

// Roots lists the store's top-level sessions, oldest first. A fork is a
// top-level session of its own.
func (s *Store) Roots() []Root {
	children := s.childrenByParent()
	var roots []Root
	for _, info := range s.sessions {
		if info.ParentID != "" && s.sessions[info.ParentID] != nil {
			continue
		}
		root := Root{SessionInfo: info, LastUpdatedAt: info.UpdatedAt}
		for _, child := range s.descendants(info.ID, children) {
			root.LastUpdatedAt = max(root.LastUpdatedAt, child.UpdatedAt)
		}
		roots = append(roots, root)
	}
	sort.Slice(roots, func(i, j int) bool {
		if roots[i].CreatedAt != roots[j].CreatedAt {
			return roots[i].CreatedAt < roots[j].CreatedAt
		}
		return roots[i].ID < roots[j].ID
	})
	return roots
}

func (s *Store) childrenByParent() map[string][]*SessionInfo {
	children := map[string][]*SessionInfo{}
	for _, info := range s.sessions {
		if info.ParentID != "" {
			children[info.ParentID] = append(children[info.ParentID], info)
		}
	}
	for _, list := range children {
		sort.Slice(list, func(i, j int) bool {
			if list[i].CreatedAt != list[j].CreatedAt {
				return list[i].CreatedAt < list[j].CreatedAt
			}
			return list[i].ID < list[j].ID
		})
	}
	return children
}

// descendants are id's subagent sessions, depth first, each before its own.
func (s *Store) descendants(id string, children map[string][]*SessionInfo) []*SessionInfo {
	var out []*SessionInfo
	seen := map[string]bool{id: true}
	var walk func(string)
	walk = func(parent string) {
		for _, child := range children[parent] {
			if seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			out = append(out, child)
			walk(child.ID)
		}
	}
	walk(id)
	return out
}

// Tree reads a top-level session and its subagent sessions with their
// messages.
func (s *Store) Tree(rootID string) (*Tree, error) {
	root := s.sessions[rootID]
	if root == nil {
		return nil, fmt.Errorf("no OpenCode session %s", rootID)
	}
	tree := &Tree{}
	for _, info := range append([]*SessionInfo{root}, s.descendants(rootID, s.childrenByParent())...) {
		transcript, err := s.transcript(info)
		if err != nil {
			return nil, fmt.Errorf("session %s: %w", info.ID, err)
		}
		tree.Sessions = append(tree.Sessions, transcript)
	}
	return tree, nil
}

// Transcript reads one session with its messages, without its subagent
// sessions.
func (s *Store) Transcript(id string) (*Session, error) {
	info := s.sessions[id]
	if info == nil {
		return nil, fmt.Errorf("no OpenCode session %s", id)
	}
	return s.transcript(info)
}

func (s *Store) transcript(info *SessionInfo) (*Session, error) {
	var messages []Message
	var err error
	if info.Layout == "v1" {
		messages, err = s.v1Messages(info.ID)
	} else {
		messages, err = s.v2Messages(info.ID)
	}
	if err != nil {
		return nil, err
	}
	session := &Session{SessionInfo: *info, Messages: messages}
	session.Copied = s.copiedCount(info, messages)
	return session, nil
}

// copiedCount is how many of a fork's leading messages are copies of the
// session it was forked from. They keep the source's sequence numbers, so
// the copies are the messages up to the boundary message's sequence number
// in the source. When the source is gone, the copies are the messages
// created before the fork was: a copy keeps its original creation time.
func (s *Store) copiedCount(info *SessionInfo, messages []Message) int {
	if info.ForkOf == "" {
		return 0
	}
	through := int64(-1)
	if source := s.sessions[info.ForkOf]; source != nil && info.ForkThrough != "" && source.Layout == "v2" {
		_ = s.db.ScanPrefix("session_message", "session_id", source.ID, func(row sqliteread.Row) error {
			if id, _ := row.Text("id"); id == info.ForkThrough {
				through = integer(row, "seq")
				return sqliteread.ErrStopScan
			}
			return nil
		})
	}
	copied := 0
	for _, message := range messages {
		if through >= 0 && message.Seq <= through || through < 0 && message.CreatedAt < info.CreatedAt {
			copied++
			continue
		}
		break
	}
	return copied
}

func (s *Store) v2Messages(sessionID string) ([]Message, error) {
	var messages []Message
	err := s.db.ScanPrefix("session_message", "session_id", sessionID, func(row sqliteread.Row) error {
		if id, _ := row.Text("session_id"); id != sessionID {
			return nil
		}
		id, _ := row.Text("id")
		kind, _ := row.Text("type")
		data, _ := row.Text("data")
		messages = append(messages, Message{
			ID: id, Seq: integer(row, "seq"), Type: kind,
			CreatedAt: integer(row, "time_created"), Data: json.RawMessage(data),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading session_message: %w", err)
	}
	sort.Slice(messages, func(i, j int) bool { return messages[i].Seq < messages[j].Seq })

	// Parts hold the content of assistant messages written with
	// session_part on; the message's own content array is empty then.
	type part struct {
		ordinal int64
		data    json.RawMessage
	}
	parts := map[string][]part{}
	if s.has("session_part") {
		err = s.db.ScanPrefix("session_part", "session_id", sessionID, func(row sqliteread.Row) error {
			if id, _ := row.Text("session_id"); id != sessionID {
				return nil
			}
			messageID, _ := row.Text("message_id")
			data, _ := row.Text("data")
			parts[messageID] = append(parts[messageID], part{ordinal: integer(row, "ordinal"), data: json.RawMessage(data)})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("reading session_part: %w", err)
		}
	}
	for i := range messages {
		message := &messages[i]
		list := parts[message.ID]
		sort.Slice(list, func(a, b int) bool { return list[a].ordinal < list[b].ordinal })
		for _, p := range list {
			message.Content = append(message.Content, p.data)
		}
		var inline struct {
			Content []json.RawMessage `json:"content"`
		}
		if json.Unmarshal(message.Data, &inline) == nil {
			message.Content = append(message.Content, inline.Content...)
		}
	}
	return messages, nil
}
