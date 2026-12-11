package hookcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/baum-ai/baum/internal/agenthookdefs"
	"github.com/baum-ai/baum/internal/agentrequests"
	"github.com/baum-ai/baum/internal/daemon"
	"github.com/baum-ai/baum/internal/hookevents"
)

var gitHookArgumentCounts = map[string]int{
	"post-commit":  0,
	"post-rewrite": 1,
	"pre-push":     1,
}

// sessionEnv are the variables a coding agent exports to the commands it runs,
// so a Git hook such as post-commit names the session that ran Git. An agent
// not listed here is found through the hook's ancestor processes instead.
var sessionEnv = []struct {
	agent, name, pid string
	// process says whether a process name (comm) can be the agent, so a pid
	// reused after the agent exited is not taken for it.
	process func(name string) bool
}{
	{"claude-code", "CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", func(name string) bool {
		name = strings.ToLower(name)
		// A native install can be named by its version, the target of the link.
		return strings.HasPrefix(name, "claude") || name == "node" || name == "bun" || versionName.MatchString(name)
	}},
	// OpenCode exports its session to its shell commands; baum's plugin adds
	// the id of the server process that runs them (OpenCode's own binary).
	{"opencode", "OPENCODE_SESSION_ID", "BAUM_OPENCODE_PID", func(name string) bool {
		name = strings.ToLower(name)
		return name == "opencode" || name == "opencode.exe" || name == "bun"
	}},
	// Antigravity and agy export ANTIGRAVITY_CONVERSATION_ID to every shell
	// command they run, with no separate PID variable; the agent's own process
	// (agy, antigravity or its language server) is among the hook's ancestors.
	{"antigravity", "ANTIGRAVITY_CONVERSATION_ID", "", func(name string) bool {
		name = strings.ToLower(name)
		return name == "agy" || name == "agy.exe" ||
			name == "antigravity" || name == "antigravity.exe" ||
			strings.HasPrefix(name, "language_server")
	}},
}

// versionName is a process named by a version, such as 2.1.34.
var versionName = regexp.MustCompile(`^\d+\.\d+\.\d+`)

// maxSessionID bounds an environment session id, like a stored observation's.
const maxSessionID = 128

func newHooksCommand(stdout, stderr io.Writer) *cobra.Command {
	cmd := &cobra.Command{Use: "hooks", Short: "Manage baum's local coding-agent plugins", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() }}
	cmd.AddCommand(newGitHooksCommand(), newAgentHooksCommand(stdout),
		newInstallUserHooksCommand(stdout, stderr), newUninstallUserHooksCommand(stdout, stderr),
		newUpdateUserHooksCommand(stdout, stderr), newUserHooksStatusCommand(stdout))
	return cmd
}

func newGitHooksCommand() *cobra.Command {
	return &cobra.Command{Use: "git HOOK [args...]", Short: "Record a local Git event", Hidden: true,
		Args: cobra.MinimumNArgs(1), DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "--check":
				// Dispatchers of earlier versions fall back to their own hooks.
				if len(args) != 2 {
					return errors.New("usage: baum hooks git --check HOOK")
				}
				if _, ok := gitHookArgumentCounts[args[1]]; !ok {
					return fmt.Errorf("unsupported Git hook %q", args[1])
				}
				return errors.New("repository Git hook dispatchers are no longer supported")
			case "--check-dispatcher":
				// The check of the dispatchers the daemon installs.
				if len(args) != 2 {
					return errors.New("usage: baum hooks git --check-dispatcher HOOK")
				}
				if _, ok := gitHookArgumentCounts[args[1]]; !ok {
					return fmt.Errorf("unsupported Git hook %q", args[1])
				}
				if err := hooksEnabled(); err != nil {
					return err
				}
				return repositoryHooksOn(cmd.Context())
			}
			if _, ok := gitHookArgumentCounts[args[0]]; !ok {
				return fmt.Errorf("unsupported Git hook %q", args[0])
			}
			started := time.Now()
			var input *hookInput
			if args[0] == "pre-push" || args[0] == "post-rewrite" {
				input = newHookInput(cmd.InOrStdin())
				input.read()
			}
			event := newHookEvent(hookevents.KindGit, "", args[0], started)
			event.Git = gitHookEvent(args, input.payload())
			if tiesToSession(args[0]) {
				processes := captureAncestors()
				event.Agent, event.Session = environmentSession(os.Getenv, processes)
				if len(processes) > 0 {
					event.Terminal = &hookevents.Terminal{Processes: processes}
				}
			}
			if args[0] == "post-commit" {
				if head, branch := captureCommit(cmd.Context()); head != "" {
					if event.Git == nil {
						event.Git = &hookevents.Git{}
					}
					event.Git.Head, event.Git.Branch = head, branch
				}
			}
			sendHookEvent(cmd.Context(), event)
			return nil
		},
	}
}

func newAgentHooksCommand(stdout io.Writer) *cobra.Command {
	return &cobra.Command{Use: "agent [--user] AGENT EVENT", Short: "Record a local coding-agent event", Hidden: true,
		Args: cobra.MinimumNArgs(2), DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			check := args[0] == "--check"
			if check {
				args = args[1:]
			}
			userWide := len(args) > 0 && args[0] == "--user"
			if userWide {
				args = args[1:]
			}
			if len(args) != 2 {
				return errors.New("usage: baum hooks agent [--check] [--user] AGENT EVENT")
			}
			agent, event := args[0], args[1]
			if err := agenthookdefs.ValidateUserWide(agent, event); err != nil {
				return err
			}
			if check {
				// Legacy repository dispatchers own their fallback to independent hooks.
				if !userWide {
					return errors.New("repository agent hooks are no longer supported; use the desktop plugins")
				}
				if agent == "antigravity" {
					// Antigravity runs plugin hooks in the plugin's folder, not the
					// project checkout; the git-repository check runs after reading
					// cwd from the hook payload.
					return daemonHasRun()
				}
				return hooksEnabled()
			}
			started := time.Now()
			if agent == agentrequests.AgentOpenCode && event == openCodeRequestEvent {
				answerOpenCode(cmd.Context(), cmd.InOrStdin(), started, stdout)
				return nil
			}
			input := newHookInput(cmd.InOrStdin())
			if input != nil && readsFullInput(agent, event) {
				input.limit = maxFullHookInput
			}
			input.read()
			fullInputReady := true
			if readsFullInput(agent, event) {
				_, fullInputReady = input.complete(fullInputWait)
			}
			hookEvent := newHookEvent(hookevents.KindAgent, agent, event, started)
			hookEvent.Session = agentSession(event, input.identifiers())
			if agent == "antigravity" {
				cwd := ""
				if hookEvent.Session != nil {
					cwd = hookEvent.Session.Cwd
				}
				if cwd == "" {
					cwd = firstWorkspacePath(input.payload())
				}
				if cwd == "" {
					cwd = hookEvent.Dir
				}
				if inGitRepo(cwd) != nil {
					_, _ = io.WriteString(stdout, "{}\n")
					return nil
				}
				hookEvent.Dir = cwd
				if hookEvent.Session != nil && hookEvent.Session.Cwd == "" {
					hookEvent.Session.Cwd = cwd
				}
			}
			if hookEvent.Session != nil && agent == "codex" && event == permissionRequestEvent && fullInputReady {
				hookEvent.Session.AutoReview = codexAutoReview(input)
			}
			if hookEvent.Session != nil && digestsToolCall(agent, event) && fullInputReady {
				hookEvent.Session.ToolDigest = toolDigest(input)
			}
			if locatesTerminal(event) {
				hookEvent.Terminal = captureTerminal()
				rememberSessionDir(agent)
			}
			delivered := sendHookEvent(cmd.Context(), hookEvent)
			switch event {
			case permissionRequestEvent:
				if delivered && fullInputReady && hookEvent.Session != nil && !hookEvent.Session.AutoReview {
					answerFromApp(cmd.Context(), agent, input, started, stdout)
				}
			case stopEvent:
				if agent != "antigravity" {
					finishStop(cmd.Context(), agent, hookEvent.Session, delivered, stdout)
				}
			}
			if agent == "antigravity" {
				_, _ = io.WriteString(stdout, "{}\n")
			}
			return nil
		},
	}
}

// environmentSession is the agent session whose command ran Git, named by the
// variables its agent exports, or nothing. Processes the agent starts inherit
// its variables (a tmux server, an editor, another agent), so the session counts
// only when the agent's own process id, which it exports too, is among the
// hook's ancestors: Git then ran under that agent's command. When the
// variables of several agents qualify (an agent started from another one's
// command inherits its variables), the agent nearest the hook ran Git.
func environmentSession(getenv func(string) string, processes []hookevents.Process) (string, *hookevents.Session) {
	agent, session, nearest := "", (*hookevents.Session)(nil), len(processes)
	for _, v := range sessionEnv {
		id := getenv(v.name)
		if id == "" || len(id) > maxSessionID || strings.ContainsFunc(id, func(r rune) bool {
			letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
			return !letter && !strings.ContainsRune("-_.:", r)
		}) {
			continue
		}
		var pid, at int
		if v.pid != "" {
			parsed, err := strconv.Atoi(getenv(v.pid))
			if err != nil || parsed <= 0 {
				continue
			}
			pid = parsed
			at = slices.IndexFunc(processes, func(p hookevents.Process) bool { return p.PID == pid && v.process(p.Name) })
		} else {
			at = slices.IndexFunc(processes, func(p hookevents.Process) bool { return p.PID > 0 && v.process(p.Name) })
			if at >= 0 {
				pid = processes[at].PID
			}
		}
		if at < 0 || at >= nearest {
			continue
		}
		agent, session, nearest = v.agent, &hookevents.Session{ID: id, AgentPID: pid}, at
	}
	return agent, session
}

// gitConfigWait bounds the one git call a dispatcher check makes.
const gitConfigWait = time.Second

// repositoryHooksOn reports an error when the repository opted out of baum's
// Git hooks with `git config baum.hooks false`. That keeps a dispatcher the
// daemon could not take out (another tool moved it aside) from running baum.
func repositoryHooksOn(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, gitConfigWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "config", "--bool", "--get", "baum.hooks").Output()
	if err == nil && strings.TrimSpace(string(out)) == "false" {
		return errors.New("baum hooks are off in this repository (baum.hooks is false)")
	}
	return nil
}

// Checks are local and never inspect credentials or third-party hook settings.
func daemonHasRun() error {
	paths, err := hookDaemonPaths()
	if err != nil {
		return err
	}
	if !daemon.HasRun(paths) {
		return errors.New("baum hooks are off: start the baum desktop app first")
	}
	return nil
}

func firstWorkspacePath(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	var body struct {
		WorkspacePaths []string `json:"workspacePaths"`
	}
	if json.Unmarshal(payload, &body) != nil {
		return ""
	}
	for _, p := range body.WorkspacePaths {
		if p = strings.TrimSpace(p); p != "" {
			return p
		}
	}
	return ""
}

func inGitRepo(dir string) error {
	if dir == "" {
		return errors.New("not in a Git repository")
	}
	dir = filepath.Clean(dir)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("not in a Git repository")
		}
		dir = parent
	}
}

func hooksEnabled() error {
	if err := daemonHasRun(); err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	return inGitRepo(dir)
}
