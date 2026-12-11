//go:build !windows

package hookcli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/hookevents"
)

func TestGitEventsNameTheSessionFromTheAgentEnvironment(t *testing.T) {
	const id = "7f3c1a2e-0b44-4c3e-9d11-5a6b7c8d9e0f"
	for name, tc := range map[string]struct {
		value, pid string
		want       bool
	}{
		"session":          {id, "7", true},
		"pid not among":    {id, "8", false},
		"no pid":           {id, "", false},
		"pid not a number": {id, "seven", false},
		"pid not positive": {id, "-7", false},
		"empty":            {"", "7", false},
		"unsafe":           {"abc/../def", "7", false},
		"space":            {"abc def", "7", false},
		"too long":         {strings.Repeat("a", maxSessionID+1), "7", false},
	} {
		t.Run(name, func(t *testing.T) {
			paths := useTestHookDaemon(t)
			old := captureAncestors
			captureAncestors = func() []hookevents.Process {
				return []hookevents.Process{{PID: 9, Start: "1", Name: "git"}, {PID: 7, Start: "9", Name: "claude"}}
			}
			t.Cleanup(func() { captureAncestors = old })
			t.Setenv("CLAUDE_CODE_SESSION_ID", tc.value)
			t.Setenv("CLAUDE_PID", tc.pid)
			t.Setenv("CLAUDECODE", "1")
			if _, _, err := runCLI(t, "hooks", "git", "post-commit"); err != nil {
				t.Fatal(err)
			}
			events, raw := spooledHookEvents(t, paths)
			if len(events) != 1 {
				t.Fatalf("events=%+v", events)
			}
			e := events[0]
			if e.Terminal == nil || len(e.Terminal.Processes) != 2 {
				t.Fatalf("the ancestors are still sent: %+v", e.Terminal)
			}
			if !tc.want {
				if e.Agent != "" || e.Session != nil {
					t.Fatalf("event names %q %+v", e.Agent, e.Session)
				}
				return
			}
			if e.Kind != "git" || e.Agent != "claude-code" || e.Session == nil || e.Session.ID != id || e.Session.AgentPID != 7 {
				t.Fatalf("event=%+v session=%+v", e, e.Session)
			}
			if bytes.Contains(raw[0], []byte("CLAUDECODE")) {
				t.Fatal("other environment was spooled")
			}
		})
	}
}

func TestEnvironmentSessionPrefersTheAgentNearestTheHook(t *testing.T) {
	env := map[string]string{
		"CLAUDE_CODE_SESSION_ID": "claude-session", "CLAUDE_PID": "30",
		"OPENCODE_SESSION_ID": "ses_abc", "BAUM_OPENCODE_PID": "20",
	}
	getenv := func(k string) string { return env[k] }
	// OpenCode was started from a Claude Code command, so its shell inherits
	// Claude's variables too; Git ran under OpenCode.
	nested := []hookevents.Process{{PID: 9, Name: "git"}, {PID: 10, Name: "opencode-pty"}, {PID: 20, Name: "opencode"}, {PID: 30, Name: "claude"}}
	agent, session := environmentSession(getenv, nested)
	if agent != "opencode" || session == nil || session.ID != "ses_abc" || session.AgentPID != 20 {
		t.Fatalf("nested: %q %+v", agent, session)
	}
	// Git runs under Claude Code alone; OpenCode's variables are stale.
	agent, session = environmentSession(getenv, []hookevents.Process{{PID: 9, Name: "git"}, {PID: 30, Name: "claude"}})
	if agent != "claude-code" || session == nil || session.ID != "claude-session" {
		t.Fatalf("claude: %q %+v", agent, session)
	}
	// A reused pid that is not OpenCode's binary is not taken for it.
	agent, session = environmentSession(getenv, []hookevents.Process{{PID: 9, Name: "git"}, {PID: 20, Name: "zsh"}})
	if agent != "" || session != nil {
		t.Fatalf("reused pid: %q %+v", agent, session)
	}
}

func TestEnvironmentSessionAntigravityAndAgy(t *testing.T) {
	const id = "e2889027-1c7b-4ef3-a6af-edb211eeb946"
	env := map[string]string{"ANTIGRAVITY_CONVERSATION_ID": id}
	getenv := func(k string) string { return env[k] }

	// Under agy CLI.
	agent, session := environmentSession(getenv, []hookevents.Process{{PID: 9, Name: "git"}, {PID: 15, Name: "bash"}, {PID: 25, Name: "agy"}})
	if agent != "antigravity" || session == nil || session.ID != id || session.AgentPID != 25 {
		t.Fatalf("agy: %q %+v", agent, session)
	}
	// Under Antigravity desktop language server.
	agent, session = environmentSession(getenv, []hookevents.Process{{PID: 9, Name: "git"}, {PID: 40, Name: "language_server_linux_x64"}})
	if agent != "antigravity" || session == nil || session.ID != id || session.AgentPID != 40 {
		t.Fatalf("language_server: %q %+v", agent, session)
	}
	// Inherited variable with no Antigravity process in ancestors is rejected.
	agent, session = environmentSession(getenv, []hookevents.Process{{PID: 9, Name: "git"}, {PID: 25, Name: "fish"}})
	if agent != "" || session != nil {
		t.Fatalf("stale env: %q %+v", agent, session)
	}
	// Nearest agent wins when nested inside Claude Code.
	nestedEnv := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID": id,
		"CLAUDE_CODE_SESSION_ID":      "claude-1",
		"CLAUDE_PID":                  "50",
	}
	agent, session = environmentSession(func(k string) string { return nestedEnv[k] },
		[]hookevents.Process{{PID: 9, Name: "git"}, {PID: 25, Name: "agy"}, {PID: 50, Name: "claude"}})
	if agent != "antigravity" || session == nil || session.ID != id || session.AgentPID != 25 {
		t.Fatalf("nested agy: %q %+v", agent, session)
	}
}

func TestPostRewriteKeepsItsRewrittenCommits(t *testing.T) {
	paths := useTestHookDaemon(t)
	input := "1111111111111111111111111111111111111111 2222222222222222222222222222222222222222\n" +
		"3333333333333333333333333333333333333333 4444444444444444444444444444444444444444 extra\n"
	if _, _, err := runCLIWithInput(t, input, "hooks", "git", "post-rewrite", "rebase"); err != nil {
		t.Fatal(err)
	}
	events, _ := spooledHookEvents(t, paths)
	if len(events) != 1 || events[0].Name != "post-rewrite" || events[0].Git == nil ||
		len(events[0].Git.Args) != 1 || events[0].Git.Args[0] != "rebase" || len(events[0].Git.Lines) != 2 {
		t.Fatalf("events=%+v", events)
	}
}

func TestDispatcherCheckFollowsDesktopAndRepository(t *testing.T) {
	paths := useTestHookDaemon(t)
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	if _, _, err := runCLI(t, "hooks", "git", "--check-dispatcher", "post-commit"); err == nil {
		t.Fatal("dispatcher admitted before the desktop app ran")
	}
	markDaemonRan(t, paths)
	for _, hook := range []string{"post-commit", "post-rewrite", "pre-push"} {
		if _, _, err := runCLI(t, "hooks", "git", "--check-dispatcher", hook); err != nil {
			t.Errorf("%s declined: %v", hook, err)
		}
	}
	if _, _, err := runCLI(t, "hooks", "git", "--check-dispatcher", "bogus"); err == nil {
		t.Error("unknown hook admitted")
	}
	if _, _, err := runCLI(t, "hooks", "git", "--check", "post-commit"); err == nil {
		t.Error("legacy check admitted")
	}
}
