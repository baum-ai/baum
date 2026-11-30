# Agent version matrix

Checks baum against several releases of Claude Code and Codex, not only the
latest, with no agent login and no model call (except the
[live transcript check](#live-transcript-check)). It installs each exact npm
release (`@anthropic-ai/claude-code`, `@openai/codex`) into a cache and runs
`TestAgentMatrix` ([`internal/agentmatrix`](../../internal/agentmatrix)) against
it.

```sh
just agent-matrix                                   # every release in matrix.txt
just agent-matrix --agent codex                     # one agent
just agent-matrix --agent claude-code --version 2.1.248
just agent-matrix --only-latest                     # latest and the declared floor
```

The recipe runs in the `agent-matrix` Docker service (Go and Node, built from
the [`Dockerfile`](Dockerfile)), with the development CPU set and the shared
cache in `BAUM_DEV_CACHE_DIR`. Without Docker, `sh scripts/agent-matrix/run.sh`
from `oss/` works anywhere with Go, Node, npm, git and jq.
It needs the network (npm, and github.com/baum-ai/baum for one check) and
takes about four minutes with a warm cache. It prints a table of
checks by release and the detail of each check, and fails when a release marked
`supported` fails a check, a release below the floor is not refused, or nothing was tested. `AGENT_MATRIX_FILE` names another matrix file.

It is not part of CI: the network installs and run time make it a manual or
scheduled check (only the live transcript check runs on a schedule). `go test ./...` skips the test without its environment.
Run it before a release, when a new Claude Code or Codex release lands and
when the matrix or a floor changes.

## The matrix

[`matrix.txt`](matrix.txt) lists, per agent: the latest release, the older
releases of the last two to three months, baum's declared floor (the
`minimumVersion` of `agent/claude` and `agent/codex`), and releases below it,
which baum must refuse with an upgrade message (`below`). Pick dated releases
with `npm view <package> time`, and update the file and the floors together.

## What it checks, per release

| Check | What it proves |
| --- | --- |
| `version` | the executable reports the requested release |
| `doctor` | `baum internal doctor` accepts a supported release and refuses one below the floor with an upgrade message |
| `sandbox` | Codex's read-only sandbox, which baum requires, starts (skipped where the container forbids user namespaces) |
| `flags` | baum's backends build the arguments of a review, a review keeping its session, a resume, a fix and a completion, and the release's own argument parser accepts each list, run with no login and no network. A release below the floor must be refused by baum instead |
| `events` | every hook event baum registers for the agent appears in the installed package, so the hook can fire |
| `plugin` | the plugin installs from this checkout through the agent's native commands, is read back installed and enabled by baum, uninstalls, and leaves the user's own configuration intact (what the agent adds is listed) |
| `trust` | Codex loads every baum hook and reports them untrusted until reviewed (`hooks/list`, offline); Claude Code has no trust step |
| `baum-install` | `baum hooks install`, `status` and `uninstall --user` against the public marketplace, as setup step 3 and Settings run them; skipped when GitHub is unreachable |
| `replay` | hook payloads in each agent's documented shape, sent through the plugin's own dispatcher commands to a daemon on an isolated home, move a live session through start, prompt, waiting, tool, stop and end, and its transcript is served |

Each check runs on a fresh home directory. Limits: the argument check proves
the parser accepts baum's arguments, not that a model run behaves the same;
`events` finds names in the package, not that the agent fires them with the
shape replayed; `replay` uses one fixture transcript and payload shape for
every release, so it does not catch a transcript schema
change (the live transcript check below does); and the doctor and sandbox
checks of Codex need a host that allows user namespaces. What else needs a
logged-in agent (session capture,
real reviews, fixes and chat, approvals, plan usage and Focus) needs a manual
test by someone logged in.

## Live transcript check

Agents change their transcript format without notice, and the desktop app
reads those transcripts directly. `--live` runs one real session per agent
instead of the matrix: it installs npm's latest release (or `--version`),
runs the scripted prompt of
[`sessions/transcriptcheck`](../../sessions/transcriptcheck) (a shell
`echo` and a one-word reply) in a fresh home on the cheapest model, and reads
the transcript with baum's own readers. The `transcript` check fails when the
transcript does not map, has a record of a type the reader does not know, or
lacks a field the desktop app shows (the prompt, the model and its tokens, the
reply, the shell call with its command and output); its detail names the
release that wrote it.

```sh
ANTHROPIC_API_KEY=... OPENAI_API_KEY=... just agent-matrix --live
just agent-matrix --live --agent codex --version 0.180.0
```

| Agent | Credential | Model (override) |
| --- | --- | --- |
| Claude Code | Workload identity federation (`ANTHROPIC_FEDERATION_RULE_ID`, below), `ANTHROPIC_API_KEY`, or `CLAUDE_CODE_OAUTH_TOKEN` from `claude setup-token` | `haiku` (`AGENT_MATRIX_CLAUDE_MODEL`) |
| Codex | Workload identity federation (`OPENAI_FEDERATION_RULE_ID` or `OPENAI_IDENTITY_PROVIDER_ID`, below), or `OPENAI_API_KEY`, logged in with `codex login --with-api-key` | `gpt-6-luna` (`AGENT_MATRIX_CODEX_MODEL`) |

An agent without its credential is skipped. When an agent's federation rule
is set, federation is used even if a key is set too.

With workload identity federation there is no stored key: the run exchanges an
identity token for a short-lived access token. For Claude Code, set
`ANTHROPIC_FEDERATION_RULE_ID` and `ANTHROPIC_ORGANIZATION_ID`, and
`ANTHROPIC_SERVICE_ACCOUNT_ID` and `ANTHROPIC_WORKSPACE_ID` when the rule needs
them. For Codex, OpenAI has two kinds: Codex's own federation (in beta,
enabled per ChatGPT workspace), with `OPENAI_FEDERATION_RULE_ID`; or the API's,
with `OPENAI_IDENTITY_PROVIDER_ID` and `OPENAI_SERVICE_ACCOUNT_ID` (a
workload identity provider and a project service account whose mapping
accepts the token). With the API's, the check exchanges the identity token
for a short-lived access token itself and logs Codex in with it as an API
key. In a GitHub Actions job with
the `id-token: write` permission, the check asks GitHub for a new identity
token just before each session and passes it to the agent in a file
(`ANTHROPIC_IDENTITY_TOKEN_FILE`, `OPENAI_IDENTITY_TOKEN_FILE`). The token's
audience is `https://api.anthropic.com` for Anthropic and
`https://api.openai.com/v1` for OpenAI; `AGENT_MATRIX_ANTHROPIC_AUDIENCE` and
`AGENT_MATRIX_OPENAI_AUDIENCE` change them to match the provider's setting.
Elsewhere, set the token file variable yourself; `just agent-matrix` passes
the federation settings into its container and mounts the token file
read-only.

Codex runs the echo in its read-only sandbox, which needs unprivileged user
namespaces. Containers and Ubuntu 24.04 machines often refuse them, so the
echo can fail there. The check accepts a failed echo from Codex as long as the
transcript records the call and its failed result. The scheduled workflow
allows the namespaces, so there the echo runs and its output is checked.

A scheduled workflow
(`agent-transcripts.yml`, in the repository this one is published from) runs
this every day and fails when a check fails; its header lists the variables
and secrets it needs. Cursor
is not covered: baum reads the Cursor editor's own database, which no
command-line run writes. Check it, and your own Claude Code and Codex history,
with `just transcript-check` ([`sessions`](../../sessions/README.md#transcript-schema-check)).

When it fails on a new record type that baum has no use for, name the type
where the reader decodes the types it knows (`controlTypes` in
`sessions/claudetranscript`; the record, item and event switches of
`sessions/codextranscript/decode.go`), so the check reports only types nobody
has looked at.
