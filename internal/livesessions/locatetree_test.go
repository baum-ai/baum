package livesessions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/baum-ai/agentsessions/sessiontest"
)

// A Codex session's subagents are rollouts of their own: LocateTree reads
// them with the root, Locate the root alone.
func TestLocateTreeReadsCodexSubagents(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, ".codex", "sessions", "2026", "10", "15")
	if err := os.CopyFS(day, os.DirFS(sessiontest.Testdata("codexsession", "collaboration_items", "sessions", "2026", "10", "15"))); err != nil {
		t.Fatal(err)
	}
	const root = "44444444-4444-7444-8444-444444444444"
	path := filepath.Join(day, "rollout-2026-10-15T12-00-00-"+root+".jsonl")
	count := func(locate func(home, cursorStore, agent, id, path string) (Location, error)) int {
		loc, err := locate(home, "", AgentCodex, root, path)
		if err != nil {
			t.Fatal(err)
		}
		g, err := loc.Graph()
		if err != nil {
			t.Fatal(err)
		}
		return len(g.Sessions)
	}
	if alone, tree := count(Locate), count(LocateTree); alone != 1 || tree != 3 {
		t.Fatalf("Locate read %d sessions, LocateTree %d", alone, tree)
	}
}
