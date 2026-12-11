//go:build !windows

package hookcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityAgentHookReadsCamelCasePayloadAndCwd(t *testing.T) {
	paths := useTestHookDaemon(t)
	markDaemonRan(t, paths)

	// Antigravity runs global plugin hooks with cwd = plugin directory (not a git repo).
	pluginDir := t.TempDir()
	t.Chdir(pluginDir)

	// --check succeeds once the daemon has run even outside a git repo.
	if _, _, err := runCLI(t, "hooks", "agent", "--check", "--user", "antigravity", "session-start"); err != nil {
		t.Fatalf("check failed: %v", err)
	}

	// A payload whose cwd is NOT a git repo outputs {} and spools nothing.
	nonRepo := t.TempDir()
	stdout, _, err := runCLIWithInput(t, `{"conversationId":"conv-nonrepo","cwd":"`+filepath.ToSlash(nonRepo)+`","hookEventName":"SessionStart"}`,
		"hooks", "agent", "--user", "antigravity", "session-start")
	if err != nil {
		t.Fatalf("non-repo hook failed: %v", err)
	}
	if strings.TrimSpace(stdout) != "{}" {
		t.Fatalf("stdout = %q, want {}", stdout)
	}
	if events, _ := spooledHookEvents(t, paths); len(events) != 0 {
		t.Fatalf("expected 0 events outside git repo, got %+v", events)
	}

	// A payload whose cwd IS a git repo spools the event with camelCase fields mapped.
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	payload := `{"conversationId":"e2889027-1c7b-4ef3-a6af-edb211eeb946","transcriptPath":"` + filepath.ToSlash(filepath.Join(repo, "transcript.jsonl")) + `","cwd":"` + filepath.ToSlash(repo) + `","hookEventName":"PreInvocation"}`
	stdout, _, err = runCLIWithInput(t, payload, "hooks", "agent", "--user", "antigravity", "user-prompt-submit")
	if err != nil {
		t.Fatalf("repo hook failed: %v", err)
	}
	if strings.TrimSpace(stdout) != "{}" {
		t.Fatalf("stdout = %q, want {}", stdout)
	}
	events, _ := spooledHookEvents(t, paths)
	if len(events) != 1 {
		t.Fatalf("events = %+v, want 1", events)
	}
	e := events[0]
	if e.Agent != "antigravity" || e.Name != "user-prompt-submit" || e.Dir != filepath.ToSlash(repo) {
		t.Fatalf("event = %+v", e)
	}
	if e.Session == nil || e.Session.ID != "e2889027-1c7b-4ef3-a6af-edb211eeb946" || e.Session.HookEvent != "PreInvocation" || !strings.HasSuffix(e.Session.TranscriptPath, "transcript.jsonl") {
		t.Fatalf("session = %+v", e.Session)
	}
}
