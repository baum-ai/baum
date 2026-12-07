# Code intelligence

The desktop review's Files changed tab can go to a symbol's definition, list
its references and show hover information. This package answers those
questions for a saved review's head with real language servers that the
desktop app bundles. The viewer routes that use it are in
`internal/viewserver/intel.go`; the daemon creates one `Manager` and closes it
when it stops.

## Servers

| Language | Files | Binary | Command |
| --- | --- | --- | --- |
| TypeScript and JavaScript | `.ts .tsx .mts .cts .js .jsx .mjs .cjs` | `tsgo` | `tsgo --lsp --stdio` |
| Go | `.go` | `gopls` | `gopls serve` |
| Rust | `.rs` | `rust-analyzer` | `rust-analyzer` |
| Python | `.py .pyi` | `ty` | `ty server` |

A binary is looked for in `$BAUM_LANGUAGE_SERVERS`, then in `language-servers`
beside the directory of the running executable (the packaged app's
`<Resources>/language-servers`, `.exe` on Windows), then on `PATH`. It runs by
its real path, with links resolved: `tsgo` reads its `lib*.d.ts` files from
its own directory. gopls needs the `go` command and rust-analyzer `cargo` on
`PATH`; without them the language is unavailable with that reason. A language
without its binary is unavailable too.

## Workspaces

Servers need the files on disk. For each clone and head the manager adds a
detached worktree, `<state>/code-intel/<sha256(clone)[:12]>-<head[:12]>`,
with `git worktree add --detach`, run with no hooks and without downloading
Git LFS objects (`gitlocal.Repo.AddDetachedWorktree`). The head must already
be in the clone; nothing is fetched. Its resolution, and the reasons when it
fails, are `/api/patch`'s (`locallink.OpenHead`). Preparing runs in the
background; the status reports `preparing` meanwhile.

A fresh checkout has no installed dependencies. Every `node_modules`, `.venv`
and `venv` directory of the clone's working tree, up to four levels deep and
never inside `.git`, `node_modules`, `.venv`, `venv` or `target`, is linked into
the worktree where the worktree has the same parent directory and nothing of
that name.

At most three workspaces are kept; the least recently used is removed with
its servers (links first, then `git worktree remove --force`). The worktrees
outlive a daemon that stops; the next one removes them when it starts.

## Safety: no pull request code runs

Opening a stranger's pull request must not run its code.

- The worktree is checked out with no hooks.
- `rust-analyzer.toml`, `.rust-analyzer.toml` and cargo's `.cargo/config` and
  `.cargo/config.toml` files are deleted from the worktree before any server
  starts: they can name commands (`overrideCommand`, `rustc`,
  `rustc-wrapper`). The person's own configuration outside the worktree still
  applies.
- rust-analyzer runs with build scripts and procedural macros off and no
  check on save (`cargo.buildScripts.enable=false`, `procMacro.enable=false`,
  `checkOnSave=false`), given both as initialization options and as its
  `workspace/configuration` answer.
- gopls runs with `CGO_ENABLED=0` and its code lenses (`go generate` and the
  like) off; module downloads stay on, as they run no code.
- tsgo does not load tsconfig plugins; ty only reads configuration.
- Every server runs in the worktree, in its own process group, with stdin and
  stdout as pipes and the last 64 KiB of stderr kept for logs and the failed
  state.

## Lifecycle

- One process per workspace and language, started on the first query or by
  the status route, which warms the changed files' languages up.
- `initialize` names the worktree as root and only folder, offers only the
  `utf-16` position encoding, and asks for work-done progress. While a
  `$/progress` token is begun and not ended the language is `indexing`.
- A file is opened (`didOpen`, its text from the worktree) once per process.
- Requests from the server are answered: progress creation, capability
  registration and refreshes with null, `workspace/configuration` with the
  settings above (null for other sections), `workspace/applyEdit` with not
  applied, anything else with method not found.
- A server no query used for ten minutes is shut down (`shutdown`, `exit`,
  killed with its group after five seconds). At most six run; starting another
  stops the least recently used. `Close` kills them all.
- A server that stops unasked is started again on the next request; one that
  stops again within two minutes marks the language `failed` for that
  workspace, with the end of its stderr as the detail.

## Queries

Positions are 1-based lines and 0-based UTF-16 characters, as the page counts
them. A server that answers another position encoding has positions converted
both ways with the file's lines.

- Definition, type definition, implementation and references
  (`includeDeclaration`) accept `Location`, `Location[]` and `LocationLink[]`
  answers (a link's selection range). Locations are deduplicated, sorted (the
  queried file, the repository's files, dependencies, the rest; then by path
  and position) and capped at 500, with `truncated` set past it. A location
  that is not a `file:` URI is dropped.
- Each location says where it is: `repo` (in the worktree or the clone, not in
  a dependency directory) with a repository path; `dependency` (a
  `node_modules`, `.venv` or `venv` path) or `external` (anything else) with
  an absolute path. `display` shows `$GOROOT/…`, `~/…`, and cargo's registry
  without its index directory. `preview` is two lines either side, each cut at
  400 bytes.
- Hover turns `MarkupContent`, a `MarkedString` or an array of them into
  markdown (code as fenced blocks, plain text fenced too), capped at 16 KiB,
  with the range it applies to. No contents is no hover.
- Definition and hover wait at most ten seconds, references thirty, for the
  workspace, the server's start and the answer together; running out is an
  unavailable answer, not an error.
- `External` reads only an absolute path a query returned as a dependency or
  external location within the last hour (at most 4,096 kept), capped as
  `/api/file` is.
