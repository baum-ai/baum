package opencode

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/opencodetranscript/opencodetest"
	"github.com/baum-ai/baum/sessions/vendors"
)

// atRepo moves the store's sessions from the fixtures' /repo to an absolute
// path of this platform, and returns it: on Windows /repo has no drive, so
// the collector drops it as a relative path.
func atRepo(t *testing.T, path string) string {
	t.Helper()
	root := filepath.FromSlash("/repo")
	if runtime.GOOS == "windows" {
		root = `C:\repo`
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"session_v2", "session"} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			continue
		}
		if _, err := db.Exec("UPDATE "+table+" SET directory = ? WHERE directory = '/repo'", root); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestFindSessionsKeepsTheRepositorysTopLevelSessions(t *testing.T) {
	dir := t.TempDir()
	repo := atRepo(t, opencodetest.Fixture(t, dir, "opencode.db", "v2.sql"))

	none, _, err := FindSessionsSince([]string{dir}, []string{filepath.Join(filepath.Dir(repo), "elsewhere")}, time.Time{})
	if err != nil || len(none) != 0 {
		t.Fatalf("sessions elsewhere = %+v, %v", none, err)
	}

	found, report, err := FindSessionsSince([]string{dir}, []string{repo}, time.Time{})
	if err != nil || len(report.Skipped) != 0 {
		t.Fatalf("err = %v, report = %+v", err, report)
	}
	if len(found) != 3 {
		t.Fatalf("sessions = %d, want the two sessions and the fork, not the subagent", len(found))
	}
	for _, s := range found {
		if s.Source != vendors.OpenCode || s.WorkingDir != repo || s.StartedAt.IsZero() ||
			s.Path != filepath.Join(dir, "opencode.db")+"#"+s.SessionID || len(s.Files) != 1 {
			t.Fatalf("session = %+v", s)
		}
		tree, err := opencodetranscript.DecodeTreePayload(s.Files[0].Data)
		if err != nil || tree.Root().ID != s.SessionID {
			t.Fatalf("payload of %s: %v", s.SessionID, err)
		}
	}

	// The fork is the newest; the others are skipped before they are read.
	recent, _, err := FindSessionsSince([]string{dir}, []string{repo}, found[2].ModifiedAt)
	if err != nil || len(recent) != 1 || recent[0].SessionID != found[2].SessionID {
		t.Fatalf("recent = %+v, %v", recent, err)
	}
}

func TestUnreadableStoreIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	if err := os.WriteFile(path, []byte("not sqlite"), 0o644); err != nil {
		t.Fatal(err)
	}
	found, report, err := FindSessionsSince([]string{path}, []string{filepath.FromSlash("/repo")}, time.Time{})
	if err != nil || len(found) != 0 || len(report.Skipped) != 1 {
		t.Fatalf("found = %v, report = %+v, err = %v", found, report, err)
	}
}

func TestListFilesUsesTheLogsModificationTime(t *testing.T) {
	dir := t.TempDir()
	path := opencodetest.Fixture(t, dir, "opencode-beta.db", "v2.sql")
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+"-wal", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	files := ListFiles([]string{dir, filepath.Join(dir, "missing.db")})
	if len(files) != 1 || files[0].Path != path || !files[0].ModifiedAt.After(old) {
		t.Fatalf("files = %+v", files)
	}
}

func TestSessionWorkingDirs(t *testing.T) {
	path := opencodetest.Fixture(t, t.TempDir(), "opencode.db", "v2.sql", "v1.sql")
	repo := atRepo(t, path)
	dirs, err := SessionWorkingDirs(path)
	if err != nil {
		t.Fatal(err)
	}
	// Three v2 sessions and the unmigrated v1 one.
	if len(dirs) != 4 {
		t.Fatalf("dirs = %+v", dirs)
	}
	for _, d := range dirs {
		if d.WorkingDir != repo || d.ModifiedAt.IsZero() {
			t.Fatalf("dir = %+v", d)
		}
	}
}
