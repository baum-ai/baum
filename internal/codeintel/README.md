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
`<Resources>/language-servers`, `.exe` on Windows), then in the app-managed
download directory (`Options.ServersDir`, `<state>/language-servers`), then on
`PATH`. It runs by its real path, with links resolved: `tsgo` reads its
`lib*.d.ts` files from its own directory. gopls needs the `go` command and
rust-analyzer `cargo` on `PATH`; without them the language is unavailable with
that reason. A language without its binary is unavailable too (with
`missing: true` in status responses so the UI can link to Settings › Reviews ›
Language support).

When a server is not bundled or on `PATH`, `Manager.InstallServer` downloads
the pinned version from the embedded `language-servers.json` manifest (kept in
sync with `oss/desktop/language-servers.json`) into `Options.ServersDir`—never
into a user bin directory—verifying its SHA-256 checksum (or, for `gopls`,
verifying the module content hash with `go mod download -json` and building
with `GOBIN` pointed at a temporary directory before moving the binary into
`Options.ServersDir`). `Manager.RemoveServer` stops any running processes for
that language and deletes the downloaded files from `Options.ServersDir`.

## Workspaces

Servers need the files on disk. For each clone and head the manager adds a
detached worktree, `<state>/code-intel/<sha256(clone)[:12]>-<head[:12]>`,
with `git worktree add --detach`, run with no hooks and without downloading
Git LFS objects (`gitlocal.Repo.AddDetachedWorktree`). The head must already
be in the clone; nothing is fetched. Its resolution, and the reasons when it
fails, are `/api/patch`'s (`locallink.OpenHead`). Preparing runs in the
background; the status reports `preparing` meanwhile. A status whose
languages have no server that can run here checks nothing out. A workspace
that could not be prepared keeps its reason for five seconds, so status
polls do not run git each time, and is then prepared again, so fetching the
head fixes it; it holds no place among the three below.

A fresh checkout has no installed dependencies. Every `node_modules`, `.venv`
and `venv` directory of the clone's working tree, up to four levels deep and
never inside `.git`, `node_modules`, `.venv`, `venv` or `target`, is linked into
the worktree where the worktree has the same parent directory and nothing of
that name.

At most three workspaces are kept. Another review takes the place of the
least recently used one, removed with its servers (links first, then
`git worktree remove --force`), unless that one was used in the last two
minutes: the new review is then unavailable ("Too many reviews are open for
code intelligence; close one and try again"), so open pages do not take
turns evicting each other. Each workspace has a directory of its own (the key
and a random suffix), so a review asked for again never races the removal
of its old directory. The worktrees
outlive a daemon that stops; the next one removes them when it starts.

## Safety: no pull request code runs, no file leaks

Opening a stranger's pull request must not run its code or show files from
elsewhere on the machine.

- The worktree is checked out with no hooks.
- Before any server starts, and before the dependency links are made, the
  checkout is cleaned (`makeSafe`):
  - every link whose target, resolved (or, for a link leading nowhere, as
    written), is outside the worktree is deleted: a pull request can commit a
    link to any path, such as `~/.aws/credentials`, and the servers and
    previews would follow it;
  - every `.cargo` entry that is not a real directory is deleted (a link to a
    directory holding `config.toml`, even inside the worktree);
  - `rust-analyzer.toml`, `.rust-analyzer.toml`, `rust-toolchain`,
    `rust-toolchain.toml`, `rust-project.json`, `.rust-project.json` and
    cargo's `.cargo/config` and `.cargo/config.toml` are deleted. They can
    name programs to run: `overrideCommand`, a toolchain `path` with the pull
    request's own cargo and rustc, a sysroot whose `rustc` runs, `rustc` and
    `rustc-wrapper`. Names are compared without case, for case-insensitive
    file systems. They are ASCII, so Unicode normalisation cannot spell them
    another way (no normalisation library is used).
  The person's own configuration outside the worktree still applies.
- rust-analyzer runs with build scripts and procedural macros off and no
  check on save (`cargo.buildScripts.enable=false`, `procMacro.enable=false`,
  `checkOnSave=false`), given both as initialization options and as its
  `workspace/configuration` answer. It has no setting that turns off
  `rust-project.json` discovery, hence the deletion. It runs with
  `RUSTUP_TOOLCHAIN` set to the person's own toolchain (theirs from the
  environment, else `rustup default`, read once), so no file in the worktree
  picks one; without rustup it is left unset.
- gopls runs with `CGO_ENABLED=0`, `-buildvcs=false` added to the person's
  `GOFLAGS`, and its code lenses (`go generate` and the like) off. Module
  downloads stay on, and `GOTOOLCHAIN` keeps its default: both fetch only
  checksum-verified modules and official toolchains, and run no code from
  the pull request.
- tsgo does not load tsconfig plugins; ty only reads configuration.
- Every server runs in the worktree, in its own process group, with stdin and
  stdout as pipes and the last 64 KiB of stderr kept for logs and the failed
  state.
- A location's file is read for its preview, and may later be read with
  `External`, only when it resolves inside the worktree (repository files) or
  under a trusted directory: the linked dependency directories, `GOROOT`,
  `GOMODCACHE`, cargo's `registry` and `git`, rustup's `toolchains` and
  tsgo's own directory (its `lib*.d.ts`). Any other location is `external`
  with no preview, and is not readable.
- Hover markdown comes from the server and quotes the pull request's code and
  comments: it is untrusted. The app must render it without raw HTML.

## Lifecycle

- One process per workspace and language, started on the first query or by
  the status route, which warms the changed files' languages up without
  waiting. A start (reading the person's rustup toolchain, running the
  binary) happens outside the manager's lock, so it holds up no other
  request; requests for the same server wait for it.
- `initialize` names the worktree as root and only folder, offers only the
  `utf-16` position encoding, and asks for work-done progress. While a
  `$/progress` token is begun and not ended the language is `indexing`.
- A file is opened (`didOpen`, its text from the worktree) once per process.
- Requests from the server are answered: progress creation, capability
  registration and refreshes with null, `workspace/configuration` with the
  settings above (null for other sections), `workspace/applyEdit` with not
  applied, anything else with method not found.
- No lock is held while writing to a server, and a write gives up with the
query's timeout; a server that stops reading its input is killed. A server
no query used for ten minutes is shut down (`shutdown`, `exit`,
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
