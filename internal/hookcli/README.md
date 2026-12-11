# Local desktop hooks

`hookcli` provides the `baum hooks` commands used by the desktop app and its
Claude Code and Codex marketplace plugins and OpenCode plugin. Native plugin installation, update,
removal and status remain `hooks install/update/uninstall/status --user`.
The JSON status shape is the desktop onboarding contract. Agent definitions
live in [agenthookdefs](../agenthookdefs); native operations and trust checks
live in [agentplugins](../agentplugins/README.md).

Claude Code keeps its plugins per configuration directory. The four `--user`
commands take `--claude-config-dir DIR` (`~` expanded, absolute), which they
set as `CLAUDE_CONFIG_DIR` for the `claude` they run and the settings they
read; without it they follow the inherited `CLAUDE_CONFIG_DIR`, else
`~/.claude`. For a directory other than `~/.claude`, messages and the text
status name it, the JSON status carries it as `config_dir`, and a successful
install records it ([agentdirs](../agentdirs/README.md)) so baum reads its
sessions. Uninstall keeps the record: the sessions are still there.

Codex keeps its plugins in its home, so the same commands take `--codex-home
DIR`, set as `CODEX_HOME` for the `codex` they run, for the app-server the
trust check starts and for the terminal-title setup (`codexconfig`), else
`CODEX_HOME`, else `~/.codex`. A home other than `~/.codex` is named, reported
as the codex entry's `config_dir` and recorded on install the same way. Hook
trust is per home: approve baum's hooks with `/hooks` in a Codex run with it.

Plugin callbacks keep their existing command strings:
`hooks agent --check --user AGENT EVENT`, then `hooks agent --user AGENT EVENT`.
The check succeeds only in a Git worktree after the local daemon has run.
It reads no credentials or third-party hook settings. Independent hooks may
run alongside baum. baum delegates to no other hook system; the Git hooks its
daemon installs chain the hook a clone already had.
Legacy repository agent checks without `--user` and the legacy Git
`--check` always decline, leaving the repository dispatcher free to run its own
independent hook fallback.

A Claude Code callback that locates the terminal (session start and prompts)
also records its session's `CLAUDE_CONFIG_DIR`, when that is not `~/.claude`,
in the same record: a directory the plugin was installed into by hand is then
read too. A Codex callback does the same with the `CODEX_HOME` it inherits from
its session, when that is not `~/.codex`. It never fails the hook.

Agent callbacks record bounded session identifiers, terminal location and
notification metadata locally. The daemon event sender retains its bounded
spool, protocol negotiation, CI/BAUM_NO_DAEMON suppression and explicit stop
behavior. Permission requests and queued messages use the existing local daemon
protocol. Hook stdout is otherwise empty (OpenCode's `app-request` prints the
app's reply), so baum does not alter agent decisions.

`hooks git HOOK [args...]` records local Git events (`post-commit`,
`post-rewrite`, `pre-push`) for desktop commit attribution and refresh on push.
It installs no hooks and runs no delegated executable; the daemon installs the
dispatchers that call it ([githooks](../githooks)). It omits remote URLs that
could carry credentials. A post-commit, post-rewrite or pre-push event names its
session when the agent exports one: `CLAUDE_CODE_SESSION_ID` (a safe id of at
most 128 characters) sets the event's `agent` to `claude-code` and
`session.id`, but only when `CLAUDE_PID`, the agent's own process id, is a
positive integer among the hook's ancestor processes. Processes an agent starts
(a tmux server, an editor, another agent) inherit its variables, and their Git
commands are not the agent's. The process must also be named like the agent
(`claude`, a version such as `2.1.34`, which a native install can show, or
`node` or `bun` running it), so a pid reused after the agent
exited is not taken for it. The id is sent as `session.agent_pid`; nothing
else of the environment is kept. The ancestors are always sent: the daemon
prefers a tracked agent nearer the hook than `agent_pid`, and falls back to them
for agents that name no session. `post-rewrite` keeps its `amend` or `rebase`
argument and the `old new` lines Git writes. OpenCode exports
`OPENCODE_SESSION_ID` to its shell commands and baum's OpenCode plugin adds
`BAUM_OPENCODE_PID`, its server's process (named `opencode` or `bun`); they
name an `opencode` session the same way. Antigravity and `agy` export
`ANTIGRAVITY_CONVERSATION_ID` to every shell command they run; it names an
`antigravity` session when an ancestor process is `agy`, `antigravity` or
`language_server*`. When several agents' variables
qualify (OpenCode started from a Claude Code command inherits Claude's), the
agent whose process is nearest the hook ran Git. Adding an agent's variables is
one entry of `sessionEnv`.

Antigravity and `agy` load global plugins from `~/.gemini/config/plugins/baum`
(`plugin.json` and `hooks.json`): `hooks install/update/uninstall --user
--agent antigravity` manage those files and `status` reads them (respecting
disablement in `~/.gemini/config/config.json`). Antigravity runs plugin hooks
with the plugin folder as working directory and passes camelCase fields
(`conversationId`, `transcriptPath`, `cwd`, `hookEventName`) on stdin, so
`--check --user antigravity` checks only that the daemon has run and the hook
checks that `cwd` lies in a Git repository before delivering the event, always
printing `{}` on stdout.

OpenCode has no plugin CLI: `hooks install/update/uninstall --user --agent
opencode` write and remove baum's plugin file in OpenCode's plugins folder
(see [OpenCode](../../plugins/README.md#opencode)), and `status` reads it. It
is detected by an `opencode` on PATH like the other agents, and install and
update refuse an OpenCode older than 2.5.0 (an unreadable version installs
with a warning on stderr); after installing
or updating, the command says to run `opencode service restart`, since
OpenCode loads plugins when its server starts.

OpenCode has no hook that waits for an answer, so its plugin calls `hooks
agent --user opencode app-request` for a permission request or a question of
OpenCode's question tool, with the request as the first line of stdin, which
the plugin keeps open while the request waits. The call records no event; it shows the request in the app over the daemon's request protocol
(as a Claude Code PermissionRequest hook does), waits, and prints OpenCode's
reply for the plugin to apply: `once`, `always` (the request's own "allow
always", offered as its one suggestion) or `reject` with a message, or the
question form's answer (option values, a list for several, or the person's
own text) or its cancellation with a message. The app is shown the
permission (`shell`, `edit`, `external_directory`, ...) as the tool, with
rows for what approving allows: a shell call's command and switches (and
the commands the request approves when the call's command does not show
them, and why OpenCode asks when it could not analyse the command), an
edit's files and diff, the directories outside the project ("Anywhere" when
OpenCode could not tell which), and the rest of the tool call's input. An
edit's input (the text or content it writes) is left out only when the diff
covers every file. A request too long for the protocol's line, a form
that is not a question, and fields the app cannot ask (numbers, conditional
ones) stay in OpenCode. The call waits at most an hour; the end of its
stdin ends it and withdraws the request from the app, which the plugin
does when the request is settled in OpenCode first and which happens on any
OS when the OpenCode server goes away.

`hooks git --check-dispatcher HOOK` is the check of the dispatchers the daemon
installs: like the user-wide agent check, it succeeds only in a Git worktree
after the daemon has run, and declines when `git config --bool baum.hooks` is
false there (one `git config` call, bounded to a second), which silences a
dispatcher the daemon could not take out. The older `hooks git --check HOOK` always declines, so
dispatchers of earlier versions keep running their own fallback, until the
daemon repairs those it recognises as baum's (the repaired dispatcher no longer
falls back to `entire`). Whether a repository uses Entire does not change what
is installed: an existing hook, Entire's included, is chained like any other.
A legacy dispatcher that ran Entire's hook itself is replaced, and that call is
kept as the `<hook>.pre-baum` backup the new dispatcher runs; restored by an
opt-out, that backup also runs the hook the earlier dispatcher replaced. The legacy
`commit-msg` and `prepare-commit-msg` dispatchers, which baum no longer
installs, are retired (the hook they replaced comes back, or they go) unless
they run Entire's hook; those are left, as are legacy dispatchers that run
Entire's hook in a clone that opted out. Dispatchers it does not recognise can
be removed by their owner; preserve independent hooks and checkpoint refs.

The dispatchers guard against loops: one that finds its own hook already running
(`BAUM_GIT_HOOK_ACTIVE`) does nothing, and none runs a backup that is itself a
dispatcher of baum's. A commit made inside a hook of the same repository
runs neither baum nor the chained hooks for that nested commit, which is what
ends the loop. They run baum from `PATH`, or else from the binary path
recorded when the daemon installed them. The daemon does not pass the agent's
session variables or that guard to a daemon it starts from a hook.
