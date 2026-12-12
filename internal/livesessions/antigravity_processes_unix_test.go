//go:build unix

package livesessions

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAntigravityPresenceLockFlock(t *testing.T) {
	home := t.TempDir()
	const id = "3bf0a775-a142-4edd-aff0-3406ba95cdf5"
	presenceDir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	if err := os.MkdirAll(presenceDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(presenceDir, id+".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	agy := &AntigravityProcesses{Home: home}

	// Unlocked presence file => closed.
	if agy.Alive(AgentAntigravity, id) || !agy.Closed(AgentAntigravity, id, nil) {
		t.Fatal("unlocked lock file must report not alive and closed")
	}

	// Exclusive flock held by agy => alive, not closed.
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("flock LOCK_EX: %v", err)
	}
	if !agy.Alive(AgentAntigravity, id) || agy.Closed(AgentAntigravity, id, nil) {
		t.Fatal("held LOCK_EX must report alive and not closed")
	}

	// Releasing the flock (or closing the fd) => closed immediately.
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if agy.Alive(AgentAntigravity, id) || !agy.Closed(AgentAntigravity, id, nil) {
		t.Fatal("closed lock fd must report not alive and closed")
	}
}
