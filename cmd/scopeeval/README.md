# scopeeval

`scopeeval` runs the session scoper of review units over a labelled set of
real sessions and writes the units it proposes beside the units a person
expects, so a scoper or prompt change can be judged by reading both.
Its `review` subcommand writes the reviews of the set's units beside their
members' reviews ([Unit reviews](#unit-reviews)).

It is developer tooling, not part of the `baum` binary. It reads this
computer's agent sessions and the desktop app's database read-only, writes
the scopes and the calls' ledger to a private copy of that database, which it
removes, and writes one file (`review` writes a directory). It makes the
model calls through the Claude Code or Codex CLI signed in on this computer,
so it runs on the host.

```sh
go run ./cmd/scopeeval -cases <set.json> -out <attempt.json> [-db <app.sqlite>] [-home <dir>] [-backend claude|codex] [-model <model>]
```

- `-cases`: the labelled set (below). Labelled sets hold session IDs and pull
  request numbers of a real repository, so they are not kept in this module.
- `-db`: the app database (default: this computer's), opened read-only.
- `-home`: the home directory holding the Claude Code, Codex and Cursor
  session stores (default: yours).
- `-backend` and `-model`: the agent that makes the calls (default
  `claude`) and the data extraction model (default: the backend's).

## The labelled set

A JSON object with the `repository` (owner/name) and its `cases`. A case is
the root sessions a scoper is given together, and what it should make of
them:

- `id`, `note`, and `covers`: what the case exercises, any of
  `several_prs` (one session with several pull requests), `several_sessions`
  (several sessions on one pull request), `side_task` (unrelated work inside
  a session), `no_pr` (a session with no pull request), `shared_branch`
  (sessions that share a branch but not their work), `single` and
  `time_window` (a unit with commits without a pull request).
- `sessions`: each root session's `agent` (`claude-code`, `codex` or
  `cursor`) and `id`.
- `expected`: the units, each with a `title`, a `kind` (as review units
  have), a one-sentence `intent`, its `sessions` (IDs), `pull_requests`
  (numbers) and `commits` without a pull request (SHAs; a unit with commits
  needs no sessions, nor does a case of such units), and the labeller's
  `confidence` (`high`, `medium` or `low`) with a short `reason`.
- `no_unit`: sessions that should be in no unit, such as one that did no
  work in the repository, each with a `confidence` and a `reason`.

Every session of a case is in at least one expected unit (a session with a
side task is in two) or in `no_unit`, never both; a set that breaks this is
refused before anything is read. A test checks a set kept at
`../../../tools/prompt-eval/scoper/cases.json` (or `SCOPEEVAL_CASES`) when
there is one.

## What it writes

For each case it reads every session's scope signals
(`decisionlog.ScopeSignals`, with subagents through `livesessions.LocateTree`)
and gives them to `scopeSessions` in `main.go`: it extracts each session's
scope as the app does (`decisionlog.Scopes`), then has the session scoper
propose the case's units: `decisionlog.SessionScoper.Scope` on the private
copy, as the app runs it, limited to the case's sessions (`Filter`). The
copy starts without the app's scopes, unit replies and ledger, so it prints
the number of this run's model calls and what they cost.

The output is a prompt evaluation job attempt (`job: session_scope`):
`output` holds each case with its labels, the signals the scoper read and
the units it proposed (or why it failed), and `view` is a feature log in
which every unit is a feature titled `<case> · expected · <title>` or
`<case> · proposed · <title>`, with its pull requests and sessions, and
the intent, the confidence and reasons and the sessions' short IDs in its
description (the feature list counts sessions by their decisions, which
this view has none of). Searching the
log for a case's ID lists its expected and proposed units together. The
file holds the sessions' prompts: keep it out of version control.

## Unit reviews

```sh
scopeeval review -cases <set.json> -clone <clone> -out <dir> -units <case>,<case> [-prompt <file>] [-model <name>] [-max-cost-usd 15] [-db <app.sqlite>]
```

`review` writes the review of every unit of the named cases with two or more
pull requests, or one beside commits, as the desktop app's composer writes a unit's review
(`generate.Run` with a group, the unit prompts, staged), beside each
member's saved review. Everything it reads is local, so it needs no GitHub
token:

- each member's latest saved review from the clone's review store, and its
  code from the clone at the head and base that review read;
- each member's title, description, author, branches and whether it merged
  from the app's database, opened read-only (a merged member is done work,
  read as context, as the app marks it; approvals are not read); checks,
  comments and review threads are left out;
- the unit's kind and intent from the set, its sessions' prompts and
  decisions through the session unit source, and its commits' messages and
  patches from the clone (`assemble.CommitSource`).

A unit with a member whose saved review is of an older head than the pull
request's current one (stale: its description may describe code the review
did not read) is not run, and `summary.json` says why; `-allow-stale` runs
it anyway, with the member marked `stale`.

It runs Claude Code with your sign-in, as the desktop app does, so run it on
the host. `-prompt` replaces the unit text (`review-group`) with a
candidate. The output directory holds prompt evaluation pull request review
attempts (`attempts/`, with `captures/`): the unit's under the root member's
number and each member's own, and `summary.json` with each review's
sections and words of prose, each member review's model and prompt
version, the unit's sections reused from members (and those of them pruned of
items a later rule rejects) and written, its calls
and cost. It holds
repository code and session evidence: keep it out of version control.
