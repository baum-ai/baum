package focus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/baum-ai/baum/internal/hookevents"
)

func TestParseStat(t *testing.T) {
	p, parent, ok := parseStat(42, "42 (tmux: server (x)) S 1 42 42 0 -1 4194560 1 0 0 0 1 2 0 0 20 0 1 0 21341 100 200")
	if !ok || parent != 1 || p != (hookevents.Process{PID: 42, Start: "21341", Name: "tmux: server (x)"}) {
		t.Fatalf("got %+v %d %v", p, parent, ok)
	}
	if _, _, ok := parseStat(42, "42 (short) S 1"); ok {
		t.Fatal("parsed a short line")
	}
}

func TestAncestorsReadThisProcess(t *testing.T) {
	chain := ancestors(os.Getpid())
	if len(chain) == 0 || chain[0].PID != os.Getpid() || chain[0].Start == "" || chain[0].Name == "" {
		t.Fatalf("ancestors = %+v", chain)
	}
	if now, _, ok := readProcess(os.Getpid()); !ok || now != chain[0] {
		t.Fatalf("read again: %+v", now)
	}
}

func TestProcessAliveDistinguishesLookupErrorsFromExit(t *testing.T) {
	root := t.TempDir()
	orig := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = orig })

	// Missing /proc/<pid>/stat confirms exit.
	if alive, known := ProcessAlive(hookevents.Process{PID: 42, Start: "21341"}); alive || !known {
		t.Fatalf("missing stat = (%v, %v), want (false, true)", alive, known)
	}

	// Non-ENOENT read error (e.g. unreadable /proc/<pid>/stat) is unknown, not exited.
	if err := os.MkdirAll(filepath.Join(root, "43", "stat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if alive, known := ProcessAlive(hookevents.Process{PID: 43, Start: "21341"}); alive || known {
		t.Fatalf("read error = (%v, %v), want (false, false)", alive, known)
	}

	// Malformed stat line is unknown, not exited.
	if err := os.MkdirAll(filepath.Join(root, "44"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "44", "stat"), []byte("44 (short) S 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if alive, known := ProcessAlive(hookevents.Process{PID: 44, Start: "21341"}); alive || known {
		t.Fatalf("malformed stat = (%v, %v), want (false, false)", alive, known)
	}

	// Valid stat confirms match or start-time mismatch.
	if err := os.MkdirAll(filepath.Join(root, "45"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "45", "stat"), []byte("45 (antigravity) S 1 45 45 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 21341 0 0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if alive, known := ProcessAlive(hookevents.Process{PID: 45, Start: "21341"}); !alive || !known {
		t.Fatalf("matching stat = (%v, %v), want (true, true)", alive, known)
	}
	if alive, known := ProcessAlive(hookevents.Process{PID: 45, Start: "99999"}); alive || !known {
		t.Fatalf("mismatched stat = (%v, %v), want (false, true)", alive, known)
	}
}
