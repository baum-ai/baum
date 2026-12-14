# Local decision capture

The daemon extracts the decisions of the coding-agent sessions running on this
machine and keeps them in the shared private
[`<state>/app.sqlite`](../appdb/README.md) application database
(directory 0700, file 0600). Extraction uses the extraction prompt resolved
for the session's repository (the repository's custom prompt, else the global
one, else the published prompt, `decisions.NewPublicExtractor`,
`decisions-public-v1`) and the `decisions` package's renderer, parser and
citation validator, so a local extraction follows the same rules as a hosted
one. A custom prompt is recorded as a `+custom` prompt version. The prompt is
read for every capture, and a failed read fails the capture rather than
sending the published prompt in its place. Changing the prompt does not by
itself extract a covered session again: covered is decided by the transcript
fingerprint and repository-context version, so the new prompt applies when the
transcript next changes. The repository context is versioned separately as
`repository-decisions-v1`, appended to the stored prompt version. A head made
without repository context misses both the fingerprint and content-hash caches
once, retaining its existing decisions and stable IDs during the extension.

`baum decisions` uses the registry's prompts when a registry exists, else the
published prompt.

## Gate

A session is captured only when all of these hold, read for every capture:

- the automatic master switch is on (the desktop tray's pause turns it off);
- the decisions switch (`preferences.decisions.enabled`) is not false;
- the session's repository is picked and its `settings.decisions` is not
  false.

Capture is on by default. A session outside a picked repository, or in one
turned off, is not read and leaves no row.

## When a session is captured

The scheduler reads the live session tracker every 30 seconds; it keeps no
per-session timers. A session is queued when:

- it settled: it ended, or it is not running and its last activity is at
  least 2 minutes old (its turn ended, it waits on its user, or it went
  silent); once per last activity;
- it has been running for 20 minutes since it started running after it last
  settled, or since it was last queued for running long (a brief wait between
  prompts does not restart the count);
- it is about to compact (`pre-compact` hook event), at once;
- every 5 minutes, it is settled (the backstop, for a transcript that changed
  without new activity; an unchanged one is left alone).

One worker captures the queued sessions one at a time; a session already
queued is not queued twice. Before a call, the ledger throttles a session: at
most one attempt every 5 minutes, none within 10 minutes of a failed one, and
after 12 attempts in a day only once it ended. A capture cut short by the
daemon stopping settles its attempt as abandoned (outcome `abandoned`) and is
not a failure.

## Capture

1. The transcript is located as the live session view locates it: a regular
   file inside the agent's own session store, symbolic links resolved. When
   the hooks named no transcript, the path the last capture stored is tried
   first, Claude Code and Codex alike; if it no longer holds the session, a
   Codex session is looked up by id, which scans the store (a Claude Code one
   cannot be found without a path). The transcript must map to the hook
   event's session, otherwise the session is skipped (`session_mismatch`); a
   path is stored only once it does. A session whose own files exceed 64 MiB
   is skipped (`too_large`).
2. When the stored fingerprint (size and modification time of its files) is
   unchanged and the session is covered by the current repository-context
   version, nothing happens, except that a stored path that failed is replaced
   by the one found. An unrelated repository change does not remine a covered
   transcript. Unreadable Codex skips include a reader version so a parser fix
   can retry unchanged files.
3. baum's own generation runs are skipped (`generation_run`).
4. The transcript is rendered and redacted. When it has the head extraction's
   content hash and the current repository-context version, the head still
   covers it and no call is made. When a head exists, the call extends it: the message lists the
   existing decisions by handle and then the whole transcript, with a marker
   after the turns the head's prefix covered; existing decisions keep their
   IDs. Otherwise the call reads the whole transcript.
5. A prompt estimated over 272,000 tokens is skipped (`over_token_cap`).
6. The backend is `preferences.decisions.backend`, the data extraction backend
   the app chose, else the one reviews use (config file, app preferences), and
   `auto` resolves as for reviews in the desktop app (`generate.SelectDesktop`):
   the first of claude and codex that passes its check, never the Anthropic API
   or cursor-agent; none is `backend_unavailable`. A requested backend other than
   auto, claude or codex is refused (`backend_unsupported`). The model
   follows the resolved backend: `preferences.decisions.model` unless it names
   another provider's family, else `claude-haiku-5-5` for claude and
   `gpt-6-luna` for codex. A backend that does not pass its check is
   `backend_unavailable`.
7. A read-only source snapshot is exported from an available registered clone
   of the repository, using the session's observed commit when known, else the
   clone's head only when it is on the session's branch. No remote fetch is
   required. A missing commit, clone or matching branch is `source_unavailable`,
   retried as a backend-unavailable skip; existing decisions stay readable.
   The snapshot's `source.json` records the repository, revision, resolution,
   omissions from the configured checkout caps, and the limitation that
   uncommitted files are not included (the transcript may describe them).
   Source selection never switches or modifies the person's checkout.
8. The attempt is recorded as pending and a code-capable agent task runs through
   `generate.RunTask` on the data extraction backend. It has `head/`, the exact
   resolved extraction instructions and the cleaned transcript/extension input.
   Claude Code can Read/Glob/Grep the source; Codex has the review task's read-only
   source access. Neither uses the tool-disabled `Complete` path. The task returns
   the original extraction schema inside `extraction`, plus `source_refs`, a list
   of existing repository-relative files it used for context. Schema/reply
   checks and source references are validated, with up to two repairs. A failed
   provider attempt is retried by capture's existing failure/backoff policy.

   The task works in two steps: it finds the decisions from the transcript
   alone, at the bar the extraction instructions set, and only then opens the
   source, to name what each decision concerns as the code does and to tell
   apart choices the transcript blurs. The source never adds a decision, never
   removes one (the session may describe work that was not committed) and
   never supplies a reason. Asking the agent to judge significance from the
   source first made a small model keep a third of the decisions a session
   holds (see "Dataset checks").

   The initial reservation estimates the transcript and reply; repository reads
   and additional task turns can add usage. The ledger records the aggregate
   actual task usage, priced as reviews price it; unpriced usage stays unknown.
   There is no spending cap. Configured call/token budgets apply, and the existing
   capture call timeout (10 minutes by default) includes repairs. A cancelled
   task is abandoned without changing decisions; a timed-out one fails so it
   cannot hold the capture queue indefinitely. A ledger write failure is logged
   without discarding an otherwise usable result.
9. The reply is masked for secrets before it is parsed, validated against the
   transcript, given IDs and saved.

A failed call is not cached. After 3 failures in a row the session is marked
`extraction_failed` until its transcript changes. Skips for a missing or
unsupported backend, or missing source are tried again the next day or when
the transcript changes; other skips only when it changes.

## Stored data

- `capture_session`: per agent and session id, the repository and branch, the
  transcript path, the fingerprint, the head extraction (content and prefix
  hash, prompt version, backend, model, decisions with IDs, dropped citations,
  tokens and cost), the coverage (`extracted` or `skipped` with a reason) and
  consecutive failures. It is indexed by `(repository, extracted_at)`, which
  the decisions page, its coverage counts, the people count and the feature
  assigner filter on.
- `capture_source`: the latest successful head extraction's source context,
  including the version, revision, omissions, limitations and validated source
  references. `decision_source` keeps the same extraction-level context for each
  newly created decision, with the omissions as a count (`omitted`): a checkout
  leaves out every binary file, so their list is long and the same for every
  decision of an extraction. The copies kept with a placement, an attribution
  and a split, and the ones a model reads beside a decision, are counted the
  same way. Extending a session preserves older decisions' original
  provenance. Earlier decisions without recorded source remain explicitly
  without provenance. These additive tables are created on writable open; a
  read-only old store remains readable without them.
- `decision` and the `current_decision` view, `decision_file`: the decision
  log. A decision is upserted by ID; decisions a newer extraction no longer
  holds get `obsolete_at` and are never deleted. A decision is
  dated by its first cited turn's time, else the date its ID had, else the
  extraction's time.
- `timeline_revision`: per repository, a counter the Timeline's snapshot is
  keyed on (see Timeline API). Triggers move it, in the same transaction, on
  every insert or delete of, and every change of a column the snapshot reads
  in, `feature_version`, `feature`, `feature_pull`, `feature_session`,
  `pull_request`, `pull_commit`, `session_commit`, `capture_session`,
  `decision`, `decision_file`, source provenance, durable scopes and local
  semantic attribution; for the feature tables only rows of the
  current version count, a building version moves it when it is switched in.
  A decision moves the revision of its own repository and of its session's.
  A write to anything else in `app.sqlite`, or to a column the snapshot does
  not read, leaves it alone. A writer that deletes and inserts the same rows
  again (a relink, a path refresh, a re-extraction's files) moves it
  although nothing differs. The triggers are named after a hash of their
  definitions and replaced, in one transaction, when a build opens a store
  with others.
- `capture_attempt`: the ledger of calls (backend, model, full or extend,
  reservation, cost, tokens, state, failure reason, rejected replies), with the `stage` that made the call
  (`capture`, a feature log stage, `decision_relevance`, `session_scope`,
  `session_unit` or `stack_summary`)
  and the `item` it was about. `Calls` makes one such call for another part
  of the daemon, a stack's summary (`internal/reviewgroups`, item
  `group:<id>`): the backend and model resolved as capture's, the cost
  reserved, a reply its caller's check refuses recorded as failed, and no
  capture gate.

Nothing is pruned: the ledger and the decisions, obsolete ones included, are
kept for good, as hosted extraction keeps them.
The store holds decisions, rationale and evidence quotes derived from redacted
transcripts, never the transcripts themselves.

## In the app

`API` serves `GET /api/decisions`, mounted by `internal/uiserver`:

- `?agent=&session=`: one session's current decisions, its coverage and skip
  reason, when its row last changed (`updated_at`, null when never captured)
  and `capturing`, true while one of its calls is pending, and
  `capture_off`, why the gate keeps capture from running for its repository
  now (`paused`, `off`, `repository_off` or `not_picked`; the repository is
  the tracker's, where the session works now, else the one it was last
  captured in). A registry that cannot be read leaves it empty and is
  logged.
- `?repository=&pr=`: the same for each session of the pull request, resolved
  when read: the tracked sessions whose pull request it is (the live
  tracker's `prlink` link), ended ones it still holds included so their
  provisional decisions stay, then the sessions its latest saved review links
  on this machine (`locallink`, the computation its PR page's sessions list
  shares; a failure to link is logged and links none, and a review too large
  to serve links none but still dates the provisional marks). A session in
  both appears once; `live` is a tracked session not over. Decisions dated
  after the review's `generated_at` are `provisional`. A decision is dated
  when it was first raised (its first cited turn, as hosted decisions are), so
  provisional counts from then, not from when it was last revised; without a
  saved review none are, and only the tracked sessions are listed.

A decision carries only what the app shows (`DecisionView`): id, title,
summary, category, who, rationale, rejected alternative, superseded, files
and date; evidence, turns and branch are not served, nor a session's
repository.

### PR relevance

The daemon's `Relevance` service filters the PR answer after session linkage.
Session membership only identifies candidates; the decision must have shaped
the PR's actual changes. The complete session endpoint and Timeline are not
filtered. Provisional marks remain relative to the saved review's time and
apply only to the decisions that pass the filter.

A read uses cached PR metadata (`pull_request`, including the base and head),
the captured decisions and indexed relevance rows. It never starts a model,
reads transcripts or generates a diff for relevance. The optional `head=`
parameter is the head the page shows: if it differs from the cached metadata,
old classifications are withheld until the normal feature sync catches up.
Without cached PR metadata, relevance is unavailable, including before the
first sync; a saved review is not required. Feature sync changes publish a
`decisions` event as well as a Timeline event.

The worker sleeps until a PR read requests missing classifications. There is
one worker, no periodic repository/session scan, and at most 32 outstanding
PRs, including the one in progress. Queue entries contain repository/PR/head
and at most 128 session keys, never transcript contents or diffs. A PR with
more sessions, or a full queue, reports unavailable relevance rather than
growing the queue. A queued/running PR is deduplicated; its latest session
keys replace the pending ones. Batches of at most 24 decisions take turns
between PRs.

The worker reads a complete diff directly from the registered clone, using
the base/head merge base, with rename detection. It reuses the clone's
objects and fetches missing PR commits as other local readers do. Unlike
review assembly it does not compute per-file statistics or patch hashes,
scan agent stores or build a bundle. Diff output is capped at 192 KiB;
oversized diffs are not truncated and classified. The redacted diff is
persisted in `pr_relevance_patch`, once per base/head pair, with only the
latest pair kept for each PR. Missing decisions reuse it without another Git
read. Oversized failures are remembered for that revision; transient diff
failures back off for 15 minutes.

The structured call receives the PR title/description, complete redacted
diff and each decision's title, summary, rationale, stored evidence, files
and superseded flag. It reads no full session transcript. File overlap,
branch, date and session membership alone cannot establish relevance;
file-less human decisions remain eligible. Input is capped at 384 KiB and
output at 4,096 tokens plus 300 per decision in the batch, so a full batch's
reply is not cut off before it is submitted. A batch has three minutes including Git reads, and
the model call has two. It uses the configured extraction backend/model and
gate, with no hosted-service dependency. One validated result per supplied
decision ID is required: `relevant`, `unrelated` or `uncertain`, with a short
supporting reason. Invalid/duplicate/unknown IDs fail the batch and ledger
attempt. Only relevant decisions are returned; uncertainty stays hidden and
is counted separately.

`pr_decision_relevance` stores the latest classification per repository, PR
and stable decision ID, plus context/decision fingerprints and retry state.
The context fingerprint covers base/head/title/body and the relevance
prompt version and extraction configuration. The decision fingerprint covers
its content, files, cited turns and stored evidence, so revising a decision
without changing its ID invalidates its classification. No other revision's
positive result is used while a check is pending. A single decision can be
relevant to several PRs; stack views union their results by ID. Decisions
from another repository are excluded even if their session moved to this
one. Obsolete decisions' classifications are removed when that PR's cache
is written.

Each PR session includes `relevance` counts (`pending`, `unrelated`,
`uncertain`, `unavailable`, `failed`), separate from extraction coverage.
Queue capacity and disabled/missing context/backend have an unavailable
state. Provider/validation failures back off for 15 minutes and stop the
remaining batches of that PR; an in-memory cooldown, bounded to 32 PRs,
also prevents retries when the cache could not be written. Deterministic
oversized input remains uncertain until its inputs change. Completed batches
publish a `decisions` event. Calls are accounted for in `capture_attempt`
under `decision_relevance`, included with extraction spend in Analytics.

`Store.Sessions` batches capture metadata, pending-state and current-decision
reads across sessions. It does not also decode `decisions_json` from each
capture row. This avoids reading the same decision content twice per PR read.
The scoped reader first selects compact decision IDs and fingerprints; only
relevant decisions' full text, turns and files are then loaded. Fingerprints
in `decision_relevance_input` are updated atomically with capture. Older
captures receive them lazily in the worker's result transaction, at most one
batch at a time, with no startup backfill. A detail whose fingerprint changed
between the two reads is withheld and queued again.

`Store.Changed` is called after every write the app shows (a skip, a cover,
a save, an attempt beginning or settling; the beginning is what shows
"Capturing…", and the settling ends it when no save or skip follows); the
daemon publishes the app's `decisions` event, which carries no data, with it,
and also after the settings or a repository's are saved. The settings are
`preferences.decisions` (`enabled`, `scope`, `backend` and `model`), served only by
`GET` and `PUT /api/settings/decisions` (in `internal/uiserver`), which add
`EffectiveModel`: the backend and model a capture would use, resolved by the
same helper a capture uses, `auto` included, and whether the chosen model is
ignored. Its backend checks
get 5 seconds; no backend, or none in time (`backend_undetermined`), is
unknown (empty) and ignores nothing. `baum internal reviews show` reports the
chosen backend and model as `decisions_chosen_backend` and `decisions_model`,
and the effective ones as `decisions_backend`, `decisions_effective_model`
and `decisions_model_ignored`; `baum internal reviews set --decisions-backend`
and `--decisions-model` change them; `session_scope` and
`--session-scope` show and change the session scope switch. A repository's own setting is `settings.decisions`,
through the repository settings API. Analytics counts capture's calls in
the ledger (`Store.Ledger`) under baum's work.

## Feature log

The feature log groups a repository's pull requests and sessions into
features as the hosted feature log does, with the `features` package's rules
and published prompts. Its choices are in `featureconfig.go`, and it shares
the store with capture. `FeatureWorker` syncs a repository's pull
requests, reads their paths and commits from the clone, and links the
commits to this machine's sessions, then places them in features, writes
the features' text and consolidates them.
It runs in the daemon beside the capture scheduler, every minute and when
settings change, for each picked repository with an available clone whose
decisions are captured (the gate above); a repository turned off is not read
and makes no GitHub call. A repository whose listing fails, whose clone
cannot be read or whose remote is out of reach is tried again after 15
minutes.

### Pull requests

- The first run for a repository records when the feature log was activated
  for it (`pull_sync.activated_at`), for placement to leave earlier work
  out.
- The repository's pull requests of every state are listed through the
  GitHub REST API, most recently updated first, 64 a page (a page too large
  to read is read again at half the size, down to 8), until one updated
  before the cursor (the first time, 180 days back); one updated exactly at
  the cursor is listed again. The first page is read with the stored ETag,
  so an unchanged repository costs one conditional request. The cursor moves
  to the latest update listed, or to the start of the window when none was.
  A listing stops at about 10,000 pull requests; older ones still due are
  skipped and logged. The explicit legacy full-history build lists all history once; the
  requested adaptive build chooses its own metadata windows.
- Live sync reads Git paths only for eligible open/merged non-bot work
  opened after activation and within the live lookback, or PRs already in a
  current/adaptive candidate feature. Initial cheap metadata listing does not
  fetch six months of unselected historical refs. Explicit legacy full-history
  discovery/build retains its all-history path-read preparation. Each pass fetches what
  its due pull requests lack, as a review fetches a missing pull request
  commit: a head from `refs/pull/<N>/head` into `refs/baum/pull/<N>/head`
  and a base by its id into `refs/baum/pull/<N>/base`, both force-updated,
  100 refspecs to a `git fetch`. Each eligible live or explicitly selected
  pull request gets refs in the clone; they are
  kept, not pruned, as they may back saved reviews. Each pull request's
  commits, from its base to its head, are then read from the clone's own
  objects, never fetched. Its paths are the files its commits change; its
  commits replace those recorded. A new base has them read again. GitHub's file list is never read.
- When a fetch fails, the remote is asked for its HEAD (`git ls-remote`).
  When it does not answer, the pass stops, nothing is counted against any
  pull request and the repository waits; when it answers, the refs of the
  failed fetch are fetched one at a time, so one the remote lacks keeps out
  no other. A pull request whose commits then cannot be read (its head or
  base is missing, or it has too many) is read again after 15 minutes;
  after 3 failures at its head its paths are unknown at that head. A new
  head starts the count again, and the daily re-link has every failed pull
  request read again at once, an unknown one 3 more times. A pull request
  that fails never stops the others or the linking.
- The gate is read again before the fetch, before each pull request and
  before linking; a repository turned off during a pass stops there, and
  its commits are not linked in that pass.

### Sessions linked to pull requests

The commits are linked to the sessions on this machine with the local
linkage of the review page (`locallink.LinkCommits`: checkpoint candidate discovery followed by
a recorded creation of each commit; generation runs left out), and their links replace the ones
they had. Opening the store drops the edit-overlap (`files_overlap`) links earlier versions stored,
marking the features they placed sessions in:

- each run, the commits just recorded, made in the last 7 days (hosted looks
  back a day; a laptop may be off for days);
- every 15 minutes, the commits within the session window of now, which a
  session still running may yet link to, read from the clone without
  fetching, at the head their commits were recorded at;
- once a day, every commit of the last 7 days;
- once after the linking rules change (`LinkVersion` rises, recorded as
  `pull_sync.link_version`), every commit since the repository's activation,
  so commits past the 7 days get the links the new rules find. Older
  commits keep the links they had. When a pull request's commit range
  cannot be read from the clone, the version stays unrecorded and the next
  daily re-links read every commit since activation again, until one reads
  every range or three have not (`pull_sync.link_failures` under
  `link_failed_version`, as `FeaturePathTries`); the version is then
  recorded and the unread ranges are left out. A newer version starts the
  count again.

A 15-minute re-link without fresh commits reads no session when its commits,
the session stores it reads (`sessions.Discovery`'s fingerprint) and the
commits' observed creations are as at the repository's last links: it would
link the same. The daily re-link and a daemon start always link again.

Successful range reads are kept by clone, base, head and shallow boundary,
within 128 ranges and 16 MiB of estimated metadata. Returned slices do not
share mutable storage with the cache. Failed or oversized reads are not kept;
the daily re-link reads ranges again. A successful full or fresh link also
records its input fingerprint, so the first following unchanged window can
skip linking. `LinkCommits` reuses the same bounded compact session facts as
review evidence: unchanged transcripts need not be mapped again even after
the full graph cache evicts them. Changed files get new keys.

A commit linked to a session more than one way keeps its strongest link.

`Store.SessionLinks` reads what attributes a captured session's decisions
(`features.SessionLinks`): the feature pull requests its linked commits are
in, each with the paths it touches and those it was assigned with; a
session with no capture row has none.

### Model calls

Local placement, semantic decision attribution, feature text and consolidation
run code-capable tasks through the same `generate.RunTask` adapter as capture.
They read the full system/user/schema contract plus a pinned read-only `head/`
and `source.json`; source references are validated before redaction and again
afterwards. Incoming PR placement uses that PR's committed head, including new
paths absent from an older map. Session context prefers capture provenance, then
a linked session commit; a pre-source capture with neither uses explicitly
labeled map/current committed context, never claimed to be session-time code.
Unavailable source backs off explicitly. Map revisions remain separate.

The same backend and accounting apply (capture steps 6 to 8): model,
reservation (the request's byte bound and
the call's reply bound: 4,096 tokens for a placement, 32,768 for a batch,
merge or split, 8,192 for a text or pull request summary), 10-minute bound
and ledger, each attempt recorded with its stage (`feature_assign`,
`feature_attribution`, `feature_summary`, legacy `pr_summary` or `feature_consolidate`) and item. Rejected
replies and a ledger that cannot be written are handled as capture's. The
preferences and the repository's settings are read again before every call,
so a repository turned off makes no further call. A repository turned off or
a missing backend stops the stage until its next run, with no failure counted.

### Placement

After the sync and the linking, each run places at most 100 pending items,
oldest trigger first, one task each with `feature-assign-repository-v1`. An
item is pending when:

- a pull request is in no feature, was opened at or after the activation and
  within the last 7 days (whatever its state), was not opened by a bot, and
  its paths are known or it opened 15 minutes ago;
- a pull request the assigner placed has merged since, once;
- an open pull request's head is not the one it was placed at and its paths
  changed enough (`features.LargeUpdate` with the paths it was placed with,
  0.5 and 3); a head that changed too little is recorded as checked
  (`checked_head_sha`) and left until the next push;
- a captured session with current decisions, extracted in the last 7 days
  and not since 15 minutes ago, is in no feature and linked to no pull
  request's commit. A session linked to one is never placed on its own: it
  follows that pull request's feature.

Its candidates are at most 16 features of the live version not merged into
another, changed in the last 90 days (a change to the feature, or one of its
pull requests or their placements), or the item's current feature. A
feature's paths are those its pull requests were placed with and those cited
by the decisions of its sessions placed on their own that follow no feature
pull request. Each of the item's paths a feature holds scores one over the
number of these features holding it. The current feature comes first, then
the features holding a pull request linked to the item (stacked on it or it
on them: one's base branch is the other's head branch, other than the
default branch (none while the default branch is not known), both in the
repository rather than a fork, and opened from
by one pull request only; sharing a linked session; or mentioned as `#N`),
best path
score first, then the best path scores of the rest (10), then the most
recently changed. Each candidate shows its digest and its pull requests'
titles with available saved review summaries. Unverified generated text is
omitted from live placement and consolidation; the tasks use current metadata,
paths and source instead. The explicit legacy build may retain generated
candidate summaries. Durable
`feature_scope` purpose, exclusion boundaries, paths and validated examples
remain candidate context after first membership. Source-only scopes are also
candidates and materialize only on their first supported join. Scope aliases
follow consolidation merges to valid targets. Direct links, matching examples,
purpose-word relevance and source/path evidence affect retrieval; broad paths
and a direct link do not establish a common outcome. A chosen placement or
explicit skip records its reason, incoming source and separate map context in
`feature_judgment` under `repository-placement-v1`.

The reply joins a candidate, starts a feature with its provisional text, or
skips a small change. A session only joins: with no candidate it is settled
without a call, and a reply starting a feature or skipping settles it. A
skipped pull request in no feature is settled for its head; one already in
a feature stays in it, as if the reply chose it. Settled items wait for
their next trigger (`feature_settle`). A failed call, an invalid reply or a
failed write after a call backs the item off for 10 minutes; after 3 counted
failures for one trigger it waits for the next.

The preferences and the repository's settings are read again before each
item, so a repository turned off stops the run. A call cut short by the daemon stopping counts no
failure. A pull request placed at its head before its paths were known gets
them as the paths it was placed with once they are recorded, with no call.

A placement marks every feature it changes: the one joined, the one left
and the features of the pull request's linked sessions; an identical one
marks none. Also marked: a session's features when its decisions are saved;
a feature pull request's feature when its title, description or state
changes (in the current version and in a building one), and, with the features of the sessions linked to its old and new
commits, when its commits or paths change; and when the sessions linked to
a commit change, the features holding a pull request with it and the
features of those sessions (an unchanged re-link marks none). Marking
raises `membership_version` and sets `dirty_since` and `changed_at`.

### Semantic decision attribution

`FeatureWorker.AttributeDecisions`, also invoked by public `Summarize`, refreshes
local decisions before text is written. It uses `feature-attribution-repository-v1`
tasks with meanings, quoted extracted evidence, cited turns, linked commits/PRs,
durable scopes and source. It never rereads complete transcripts. One task
answers at most 40 pending decisions from one session; a default pass takes one pending session unit, then writes useful feature text
before the next tick resumes the remaining backlog. This distinct small quantum
prevents a long capture backlog from delaying all highlights; an explicit
`AttributionLimit` overrides it independently of the feature summary limit.
Unavailable-source attempts also consume the quantum. Inputs over 512 KiB remain unresolved with a reason. Failures use the
same per-input backoff as placement. Every supplied ID must occur exactly once;
only supplied eligible features/PRs may be chosen, and explicit no-match is valid.
A reply that leaves decisions out is sent back with their IDs.

`feature_decision` stores repository/version/decision ID, input hash, context
version, selected feature and optional supported PR, key eligibility, reason and
source manifest/references. Immutable `decision_source` provenance accompanies
the current capture context; an original decision from another repository stays
unresolved. Cache identity includes decision IDs/text/citations/source, eligible
scope definitions and linked PR heads/text/paths/commits. Display text derived by
a summary is excluded from cache identity to avoid a feedback loop. Unrelated
clone HEAD changes do not invalidate pinned evidence. Repository input revision
is compared inside the write transaction, so changes during the task cannot
persist stale relevance or highlights. Accepted answers dirty affected features,
including initially clean adaptive scopes, without blocking build promotion.
They put a feature's text behind without restarting its 15-minute membership
debounce, so a quiet feature gets text after each quantum rather than only once
its backlog has drained.

Timeline and `summarySource` share one bulk storage-only resolver. A current
semantic answer wins, including explicit none. While absent/stale, only file
evidence supporting exactly one feature is accepted; multiple positively
supported features, ties, no match and fileless/own-session guesses remain in
All decisions. No dominant or earliest-feature fallback runs locally. Until a
semantic answer establishes significance, fallback decisions cannot be keys.
The shared hosted `features.Attributor` keeps its published behavior.

### Feature text

Each run writes the text of at most 50 features behind their members, not
changed for 15 minutes, longest behind first, 4 at once, with `feature-summary-repository-v1`. A stop or an error starts no further feature; those being
written finish. A feature's input is its pull requests, earliest opened first
(title, description, state, and the summary of the latest review saved in
the clone, else a generated one), the current decisions of its sessions that
attribution gives it (what was decided and why and the cited files, never a
session's prompts or quoted evidence) and its paths. The call also reads the
repository's name and the feature's current title and description.

Live repository summaries read PR titles, descriptions, paths, available saved
review summaries, generated summaries whose current content hash still matches,
and source directly; they never fan out to a model
call per PR. The explicitly selected legacy full-history build retains its old
per-PR fallback. Only semantically eligible, significant choices may be keys:
routine agent tests, lint/build checks, PR preparation and bookkeeping are
excluded. A deliberate testing/tooling policy may qualify; merely performing
checks does not. Zero key decisions is valid. Explicit human choices and stable
citations are retained. A reply naming an ineligible key cannot store it; reads
also hide legacy/stale keys until relevance is established.

The text is kept with the hash of its input and its own text, decisions
named by session and first cited turn, so the same decisions extracted again
under new IDs keep it. Key decisions are kept by ID and address; reused
text takes the IDs of the current decisions at their addresses. When a
feature's input hash is unchanged, its text is kept and it is marked clean
without a call. The text is stored only when the feature's members did not
change during the call; otherwise it stays behind for the next run. Up to
three key decisions are kept by ID. A feature with neither pull requests nor
decisions keeps its text, loses its key decisions and is marked clean. A
failed pull request summary still writes the text, leaving the feature
behind; failures back off and count as placement's do, per membership
version.

### Consolidation

After the text, a repository's features are consolidated with the local
`feature-consolidate-repository-v1` repository task, at most once every 7 days (from the
start of the last pass) and only when their fingerprint (every feature's id,
membership and text versions and `merged_into`, merged ones included)
changed since the last pass (`feature_consolidation`). A pass's own merges
and splits are changes, so one that changed features is followed by another
a week later. A pass reads the features not merged into another and active
in the last 90 days (as placement's candidates), most recently active first.
Its calls' replies may run to 32,768 tokens rather than hosted's 8,192:
Claude Code's models think within the reply's bound, and a merge over a
first build's features needs the room.

- **Merge.** With two features or more, one call sees each feature's text,
  digest, paths, pull requests with available saved-review summaries and how many sessions are in it on their own. Each
  group's duplicates are merged into its survivor: their pull requests and
  sessions move to it as `consolidation`'s, the duplicate gets `merged_into`
  (and so do the features merged into it before), both are marked, and a
  link to the duplicate resolves to the survivor (`ResolveFeature`).
- **Split hold.** For four weeks after a split, a merge of one of its parts
  with the feature it was split from, or of two of its parts, is dropped
  from the reply; the merge call marks such a part with its origin. A part
  merged into another feature passes its origin and split time on.
- **Split.** At most 3 features, as they will be after the merges, with at least
  two pull requests,
  largest first, get one split task each (a call takes its slot whatever its
  outcome) with their pull requests' text,
  state, opening date, placed paths and summaries. A feature kept whole, or
  too large to offer (over 200 pull requests or its input over its bound,
  which takes no slot), is recorded as checked (`feature_reconcile`) and
  not offered again until its members change; a survivor of the pass's
  merges always is. Otherwise the largest part keeps the feature's id (ties
  to the part with the earliest opened pull request), and each other part
  becomes a new feature with the reply's text, recording `split_from` and
  `split_at`, its pull requests moved as `consolidation`'s at the head and
  paths they were placed with; sessions in it on their own stay. The parts
  are recorded as checked.
  Small mixed groups may split into one-PR parts when they represent independent
  substantial outcomes. Shared paths do not force a join; stages, tests and
  follow-ups of one outcome stay together. `feature_reconcile` keys checked
  memberships by prompt version, so an old policy does not suppress repair.
  The keeper immediately takes its corrected partition text. Original scope
  definitions/revisions stay immutable; `feature_scope_target` separately
  rehomes live scope context only when example/path evidence uniquely supports
  a resulting part. Conflicting, broad or absent evidence makes that scope
  inactive for live grouping/attribution while retaining its original definition,
  split source manifest and reason. Merges still resolve mapped targets through
  aliases. New parts rely on corrected text/PR/source rather than fabricated
  source-derived exclusions.
- **Writing.** Every call of a pass is made before anything is written. Each
  merge and split is written in its own transaction, only while its features
  are at the membership versions the pass read (as its own earlier writes
  left them) and a split's feature holds exactly the pull requests it
  partitioned; otherwise that one is skipped and the pass goes on. Writes
  mark every feature they change and the features of the sessions linked to
  the pull requests they move, for the text stage.
- **Failures.** A call that fails, or a merge reply that does not decode,
  defers the whole pass: nothing is written (a split call's failure or
  refusal discards the merges paid for, which are logged and counted), and
  the pass backs off as placement's failures do, counted against the
  fingerprint. A split reply that is invalid leaves only that feature whole
  and unchecked. A call that cannot be made (a backend reason)
  also writes nothing; the pass is made again on the next run.

### Adaptive requested build

Adaptive task inputs reference immutable per-PR evidence files, so later steps
can read selected descriptions and patches without embedding all accumulated
evidence in every state input. Durable evidence remains pinned in the checkpoint.
The catalog is a file of its own beside `state.json`, `catalog.jsonl`: one
compact line per pull request (number, state, dates, title, `selected`, and
`scope` once it is assigned or skipped), oldest first, so a month of a busy
repository can be read in parts and the unsettled work found by searching.

New builds requested from the desktop Timeline use `BuildOptions.Adaptive` and
`features/adaptive`'s published `feature-build-public-v1` protocol. A code-capable
Claude Code/Codex task reads a pinned, read-only `head/` checkout, `source.json`
and `state.json`. It can inspect source itself; host-mediated evidence requests
are valid task replies, separate from structured-output validation repairs.

The host initially lists metadata updated in the last month and all open PRs
regardless of age. There is no PR-count selection default. The agent chooses
whether to widen the history and which descriptions or code it needs. `catalog`
requests expand a date window, `details` supplies pinned descriptions or resolves a specific older PR reference, and
`code` reads commits/paths and optional focused file patches only for explicitly
selected PRs. `decisions` supplies captured decisions linked to pinned commits
for selected PRs, including extracted quotes, turn citations, session identities
and recorded source provenance. It reads no complete transcripts; at most 50
linked sessions and 200 decisions are snapshotted per PR, with explicit
truncation and missing-link limitations. There is no decision-tail pagination:
repeating a request cannot fetch beyond those bounds. This is available
evidence, not a claim of complete decision coverage. Subsequent steps reuse that exact
snapshot even if live extraction changes. Catalog listing and descriptions stay
in the companion checkpoint and never populate the live sync queue. Only accepted placements/skips and explicitly
requested selected code enter the shared PR cache. Catalog listing and
descriptions never require a Git ref fetch or session-link pass. Repeated windows and evidence reads are cached. Patches use
the PR's merge base and are bounded to 64 KiB per requested file; an unavailable
request stops with the exact request pending for a resume.

The prompt asks for the work to be covered rather than sampled, since the
result replaces the repository's feature history: every title of the chosen
horizon is read, a title is usually enough to select and assign, and a
checkpoint may settle up to 100 pull requests at once.

A request or checkpoint the host can serve only in part is served so far, and
the next step's `feedback` says what was left out and why. A `code` request
gives each pull request the patches of the requested paths it changes; a
`details` request skips a number that is no pull request, a bot's or one closed
without merging; a checkpoint keeps its valid assignments when others name a
scope nobody defined (a `finish` is refused instead, having no later step to
repair it in); an assignment selects its pull request; and a request that adds
nothing says so. Failing these would leave a pending request that no resume
could ever serve.

`checkpoint` replies add selected work, scopes and assignments. A scope retains
its purpose, boundaries, paths, examples and source revision after membership;
paths must exist in the source checkout or explicitly requested pinned PR code.
An empty assignment scope is an explicit small-change skip with a reason.
Source-only scopes reserve a stable identity without creating visible feature
rows; the first membership materializes that identity transactionally. Scope
text includes a concise digest, so the build does not fan out to a summary call
per PR or repeatedly summarize growing groups.

Each accepted checkpoint persists the pinned catalog (including head IDs),
source revision, requested evidence, scopes, selected work, assignments and
remaining request. Memberships and concise feature text are saved with it in one
transaction. A sequence compare-and-swap refuses competing workers or clones.
`finish` requires every selected PR to have an assignment or explicit skip and
every populated scope to have a digest. The first `finish` of a build that
leaves 40 or more catalogued pull requests unselected, and more than half of
the catalog, is saved as a checkpoint instead: the feedback says how many are
unselected and that the result replaces the whole feature history, and a
second `finish` stands. A small model otherwise settles a handful of recent
pull requests and stops. It validates and switches the candidate
to current atomically; zero substantial outcomes can finish with zero features.
The old Timeline stays current while any selected work is incomplete. Resuming
reuses accepted results and the pinned source/catalog; it does not reselect
history from mutable live metadata.

There is no outer performance deadline. After twelve successful work steps or
five minutes, the host signals `exploration_closed` as convergence guidance; necessary older-reference evidence and catalog
windows remain fetchable while selected work is finished. Each
model work unit has the configured pass timeout (ten minutes by default),
provider/context protections and stall/tool guards. Schema errors get at most
two repairs; a step whose reply is still refused after them saves nothing, is
told why in `feedback` and counts as a step without progress, rather than
failing the build. Evidence failures retry once after a one-second backoff and then preserve their
pending request. GitHub rate-limit responses record Retry-After/reset timing as
a durable wait, with no immediate retry; early resumes preserve that wait. Three steps in a row with no new evidence or changed accepted scope,
selection or assignment stop as `no_progress`; a changing narrative does not
count, and each run counts from zero, so a resume is not stopped by its first
such step. Cancellation or failure keeps the candidate resumable. Prices report
cost, including failed task attempts and unpriced usage, without a spend cap.

Adaptive candidates use `feature_version.state=building_adaptive`. The unique
`feature_version_active_building` index spans legacy `building` and adaptive
candidates, so an older binary cannot insert a legacy build beside an adaptive
one or discover its ID as legacy work. Existing stopped legacy candidates retain
their original workflow when the user chooses Resume; they are never silently
converted. `FeatureBuildWorkflow` names it as `legacy` in the build API.
`ArchiveFeatureBuild` is the explicit replacement operation: it retires only the
candidate and leaves the current Timeline intact. A subsequent requested build
starts a fresh adaptive candidate. Explicit `BuildOptions{Adaptive:false}` keeps
the legacy full-history workflow below for operator/internal callers.

`GET /api/timeline/build` exposes `building.workflow`, optional
`building.coverage`, and `current_coverage` after promotion, including an empty
result. Optional compact source coverage records the committed revision, omission
count and limitations. The same optional coverage/workflow travels through
persisted job progress and survives journal reopen. Coverage distinguishes metadata `catalogued`, unique PRs whose
`details`, `code` or `decisions` were requested (`inspected`), `selected`, `completed` and
`remaining`, the catalog update-date horizon and listing truncation. It does not
claim that catalog availability proves every title was read. Old read-only
stores without the adaptive tables expose no coverage.

### Legacy full-history build

The live placement places only work opened since the feature log was
activated. A repository's history is placed when the user asks for it, as a
hosted rebuild does, by a first build: a job of the job queue
(`jobs.KindFeatureBuild`) that starts at once when the user asks for it,
with no estimate, as every requested run does.

- **History.** The build first lists the repository's whole pull request
  history, once per repository (`pull_sync.history_listed_at`), with no
  ETag and without moving the sync's ETag or cursor, never replacing a pull
  request a sync saved with a later update; a listing that stops at
  its bound, leaving out the least recently updated pull requests, is
  reported (`history_truncated`) and not retried. The build then reads the
  paths of every pull request due, as a sync does, and, before it places
  any, links to this machine's sessions those of the commits it read that
  were made in the last 7 days (`FeatureLookback`), as a sync links its
  fresh commits; older commits are linked only by the pass over every
  commit since activation that follows a rules change (`LinkVersion`),
  repeated by up to two daily re-links while a commit range cannot be read.
- **No cap.** As for a requested review, there is no spending cap and
  nothing about the price stops a build: a model with no price runs as any
  other, and the build runs to the end. Costs are recorded at API prices
  where they are known. A repository whose decisions are not captured, or
  whose backend cannot call, does not start (the job is refused with the
  reason).
- **Dry run.** `--dry-run` counts what a build would do, with no cost: the
  pull requests left to place and its calls, a batch call per 25, the new
  features' text twice (a feature per 3 pull requests), a resumed version's
  features whose text is behind, and a summary of each pull request with a
  description; and whether it runs discovery first. It lists the history,
  saving the pull requests it lists and activating the repository's sync
  state; it writes no feature.
- **Seeding.** A new version, with no features and no seeds, is seeded with
  a feature taxonomy (`--taxonomy`, default `auto`): the newest made after
  the version, else a new discovery's (see "Discovery"); `latest` or a
  taxonomy's id a stored one; `none` nothing. Each of its features becomes a
  provisional feature with no members, whose text is the taxonomy's, and a
  seed (`feature_seed`, with its paths); the version records the taxonomy.
  A resumed version is never seeded again. A discovery that cannot run or
  fails leaves the build unseeded, with the reason in its report
  (`unseeded`), recorded on the version so a resume neither runs nor pays
  for it again. The gate is read right before discovery, as before any
  call.
- **Building.** The build makes the repository's `building` version, or
  resumes the one there is, and places in it the merged and open pull
  requests of the whole history not opened by a bot, in no feature of the
  version and not skipped or left out of it at their head, listed once when
  it starts, oldest first, in batches of 25 with the batch prompt (its seeded
  form when a candidate has no pull requests). Each item's candidates are
  ranked against the version as placement ranks them, read again for every
  call, and the call offers their union, each item's best first, at most 40.
  Seeds no pull request joined are kept out of the ranking: each is offered,
  with its text and paths and no pull requests, to an item by its path score
  (`discover.PathScores`), before the first ranked candidate not linked to
  the item with a lower score, as the hosted rebuild does. A seed a pull
  request joined is an ordinary feature from then on.
  A reply's new feature is created for the first item that starts it; a
  skipped small change is settled in the version at its head. The live
  stages keep using the current version meanwhile.
- **Failures.** A batch call that fails, for whatever reason, is made once
  more, then the batch is split in halves down to one pull request; one that
  still fails is tried once more with the others after the last batch, in
  batches of 25, and then left out (settled in the version as `left_out`). A
  failed store write stops the build.
- **Text.** Every 3 batches and after the last, the text of every feature
  of the version behind its members is written, without the debounce; a
  feature whose text fails backs off and is left for the text stage. A
  build makes no consolidation pass.
- **Switching.** The seeds no pull request joined are deleted, then the
  building version becomes current in one transaction:
  the current one is retired, the skips become placement's settlements, the
  pull requests left out lose theirs so placement takes those within its
  lookback, and the repository's last consolidation pass is forgotten, so
  the weekly pass consolidates the new version on its next run, a minute or
  so after the switch. A live stage that raced the switch never writes the
  retired version: its run stops at its next item or write
  (`version_retired`), and a consolidation pass writes, records and settles
  nothing, each write checking the version in its own transaction. Work the
  live stages placed in the old version is in no feature of the new one;
  placement takes what is within its lookback. A retired version is kept,
  and a link to one of its features resolves as archived.
- **Stopping.** A build stops before a call that cannot be made
  (`disabled` or a backend reason; `failed` for a store error), when a fetch
  cannot sign in to the remote because the credential needs a key passphrase
  or password nobody can type in the background (`git_auth_ssh`,
  `git_auth_https`; the Timeline says how to make it available), or when it
  is cancelled or the daemon stops, leaving the version `building` with
  `stopped` set to why; starting it again resumes it. Its
  job then fails with that reason. Progress (phase, calls) is reported to
  the job, and the version records its pull requests placed of the total
  and its spend over all its runs (`spent_usd`, each call's known cost, and
  `unpriced_calls`, those whose cost is unknown: the spend is then a lower
  bound, reported as such to the job). A spend the version cannot record is
  logged; the call and its ledger row stand.

### Discovery

Discovery maps a repository into its features, as hosted discovery does
(`features/discover`), and stores the reply as a taxonomy
(`feature_taxonomy`). It runs as a first build's first step or with `baum
internal features discover`, which first lists the history and reads its
paths as a build does.

- Its backend and model are the other feature calls' (see "Model calls"):
  the data extraction backend and model, whatever a build's own `--backend`
  and `--model`. cursor-agent is not supported; a model with no price runs as
  any other.
- The default branch (the latest one GitHub reported for a pull request)
  is fetched into `refs/baum/default`. The run directory holds its head's
  checkout in `head/`, bounded as a review's, and `history.jsonl`
  (read-only), the history digest of the pull requests a build places:
  titles, branches and paths, no descriptions.
- It runs as a review's agent task (`generate.RunTask`): the published
  prompt `feature-discover-public-v1`, the discovery schema and the
  taxonomy's bounds as its check, and a review run's budgets: the
  configuration's run timeout, calls and tokens (by default 45 minutes, 40
  calls and 2,000,000 tokens), 3 provider attempts and 2 repairs, whatever
  the model's price. Hosted discovery keeps its own budgets. Its output is
  masked before it is read.
- It is one ledger row (stage `feature_discovery`); in a build its cost is
  added to the version's spend.

### Stored data

- `pull_request`, `pull_commit`, `pull_sync`: the listed pull requests with
  their paths at a head and failed reads, their commits, and the listing's
  ETag, cursor, activation, last full re-link, history listing, the
  linking rules' version of the last re-link since activation and the
  re-links under newer rules that could not read every commit range.
- `session_commit`: each session linked to a commit, with the method and
  confidence.
- `feature_judgment`, `feature_decision`, `feature_reconcile`,
  `feature_scope_target`: local source/decision
  context, durable semantic answers and prompt-aware reconciliation checks.
- `feature_version`, `feature`, `feature_pull`, `feature_session`,
  `feature_settle`, `pr_summary`, `feature_consolidation`: the tables
  placement, text, consolidation and a build write.
- `feature_build_state`: adaptive protocol/version, sequence and durable pinned
  catalog, source context, evidence, scopes, selections, assignments and pending
  request. `feature_scope`: stable scope identities and definitions retained
  after membership. These companion tables are additive and tolerate older
  read-only stores that have not been upgraded.
- `feature_taxonomy`, `feature_seed`: discovery's taxonomies and the seeds
  of the versions built from them (`feature_version.taxonomy_id`). A repository has at
  most one `current` and one `building` version; `featureVersion` is the one
  place that chooses the version a stage uses (the live stages' current
  one, made when first needed, and a build's building one).

These rows are not pruned. Only placement, text, consolidation and a build
write features, except `SeedSample`, which fills a store of the tour's sample
project (`internal/sampleapp`) as a build would have left it.

## Session scope signals

`Store.ScopeSignals` reads, without a model, what one root session set out to
do and what it produced, for the session scope prompt and the session scoper
of review units. It takes the session's mapped graph and reads the rest from
the store; it stores nothing, so a call after the session changed reads the
change. The graph is vendor-neutral, so Claude Code, Codex and Cursor
sessions read alike. Subagent work is in the graph for Claude Code and
Cursor. A Codex subagent is a rollout of its own, which
`livesessions.Locate` leaves out; `livesessions.LocateTree` reads it too, at
the cost of a scan of the first record of every rollout in the store.

- **Prompts:** the person's prompts to the root session in order, the first
  one, then the steering ones, as decision capture reads them
  (`decisions.HumanText`): wrapper text stripped, slash commands as typed
  (`/review focus on the tests`), and no compaction summaries, notifications,
  bash-mode input or other agents' messages (`<agent-message>`,
  `<cross-session-message>`). Subagent prompts are the agent's and are left
  out. The text is not redacted; a caller that sends it to a model redacts it
  as capture does.
- **Branches:** every branch the root session and its subagents recorded, each
  session's own branch first, then the branch changes in time order. The
  repository's default branch (as its pull requests name it, else `main` and
  `master`) is left out.
- **Pull requests:** those a successful `gh pr create` command or
  `create_pull_request` tool call anywhere in the tree reported creating, read
  from the GitHub URL in its output, and those holding a commit linked to the
  session by more than a heuristic: a link on edited files
  (`files_overlap`) or a session's start commit (`start_commit`), and a
  co-author trailer, add none (PRODUCT.md, "Attribution"). A pull request counts for every session that created it or
  contributed a linked commit. A failed call, one whose result reports a
  non-zero exit or gh's "already exists", creates none. A Codex command that
  yielded while it ran is read through the `write_stdin` and `wait` polls of
  its process that follow it. The command is parsed as shell: gh is the
  program by any path (`$S/bin/gh` too) or a variable naming it (`$GH`), and a
  mention in a quoted argument or heredoc is no command. Codex code-mode
  programs come with their commands extracted and are parsed alike; the call's
  text is matched only when no command could be read or it does not parse.
  Title, state and branch come from the feature log's listing.
- **Commits:** the session's links in `session_commit`, with their method and
  confidence.
- **Issue keys:** issue keys (`bundle.ExtractReferences`) in the prompts, the
  branches and the pull requests' titles and branches, with where each
  appeared. A lower-case key opening a segment of a branch name
  (`paul/eng-123-fix`, as Linear writes it) counts too, but not one inside a
  segment (`setup-go-7.1.0`). Prompts and titles name many things shaped
  like keys (`UTF-8`, `SHA-256`, `GPT-6`, `DNS-01`), so a key found only in
  prompts or pull request titles is kept when its prefix is one the
  session's branches or its pull requests' branches use, or one the branches
  of the repository's 500 most recent pull requests open with (read under
  the spelling the feature log activated it with). A team that writes keys
  only in pull request titles, never in branches, gets no title keys here;
  with Linear connected, the units API still lists them as `named_by`
  (`reviewgroups` README).
- **Decisions:** the session's current decisions.

A signal that could not be read is null and named in `missing` with why:
`transcript_unavailable` (no graph: prompts and branches), `not_recorded`
(no branch recorded), `not_linked` (the feature log never finished a full
link of the repository's commits, `pull_sync.relinked_at`), and
`not_captured` or the capture's skip reason (decisions never extracted). A
signal that was read and holds nothing is an empty list. Pull requests read
from one source only (the transcript's created ones, or the linked commits'
ones) are kept and still named in `missing` with why the other is unknown;
so are the decisions of an earlier extraction when a later capture was
skipped, with its skip reason.

`Fingerprint` hashes every other field except the pull requests' states, so
a caller can tell whether the scope changed; a merge alone does not change
it.

## Session scope

`Scopes` names what each root session set out to do, for review units: an
intent of one sentence (two at most), a title of a few words, a kind
(`reviewgroups.Kind`: `feature`, `fix`, `refactor`, `chore` or
`investigation`) and `other_work`, the titles of unrelated work the session
also did, empty when there is none, which tells the session scoper to split
a unit of that session alone. It is one short call per session with the
published prompt `prompts/session-scope-public-v1.txt`
(`session-scope-public-v1`), apart from decision extraction, made from the
session's scope signals (above), never the transcript itself. The session is
read with `livesessions.LocateTree`, so a Codex session's subagent rollouts
count too; a transcript that cannot be read, is gone or is over 64 MiB
leaves the signals the store holds (pull requests, commits, decisions).

- **When.** The scheduler queues a session's scope once it ended, or once it
  has not been running for 30 minutes, once per last activity, behind its
  capture so the scope reads its decisions; a capture that saves decisions
  after that queues it again. One that failed, or found no backend, is
  queued again 10 minutes later. A review that needs a session's scope calls
  `Ensure`: the stored scope, even when the session changed since (the idle
  run updates it), else one extracted then, within 2 minutes in all. While
  another extraction runs, `Ensure` does not wait and gives none. A session
  whose scope cannot be made gives none, and the review goes on without it.
- **Cached.** The scope is kept with the signals' fingerprint and extracted
  again only when the fingerprint changes. A session with neither prompts nor
  pull requests is skipped (`no_signals`) without a call, as is one of a
  single prompt that produced no pull request, linked commit or decision
  (`no_work`: a greeting, a quick question) and baum's own generation
  runs. Failed calls are tried again after 10 minutes, at most 3
  times per fingerprint; the earlier scope stays meanwhile. One extraction
  runs at a time.
- **Gate.** It runs where decision capture runs (Gate, above) unless
  `preferences.decisions.scope` is false (Settings' "Extract session goals"
  switch). It is on by default. While it is off the session scoper makes
  the repository's session units from the scopes already extracted and the
  unit replies already stored, without a call: a component no stored reply
  covers takes its leading session's scope.
- **The call.** Backend, model, reservation and ledger are capture's (steps
  6 to 8), as a plain completion without tools, bounded to 2 minutes. The
  ledger records it with stage `session_scope`, item
  `session:<agent>:<id>` and no session, so it never throttles the session's
  capture. The message is JSON: the person's prompts (the first cut at 4,000
  characters and the others at 1,200, at most 24 kept from both ends), the
  branches, the pull requests with their titles, the number of linked
  commits, the issue keys, the latest 30 decisions and the missing signals.
  Prompts, branches and titles are redacted as a transcript is. The prompt
  treats all of it as data. A reply with another kind, an empty or overlong
  title (80 characters) or intent (300), or more than 5 pieces of other work
  fails.
- **Stored.** `session_scope` keeps, per session, the latest scope (kind,
  title, intent, other work, the numbers of the pull requests the session
  created, the signals' issue keys and branches, fingerprint, prompt version, model and
  time)
  and, for the latest fingerprint that gave none, the skip reason or the
  failures. `Store.SessionScope` reads it.

## Session scoper

`SessionScoper` is the session scoper of review units
(`reviewgroups.Scoper`, named `session`): root sessions and the pull
requests they opened or made commits in form a unit.

- **Members.** Every root session of the repository with an extracted scope
  (above) is in a unit. Sessions join through the pull requests they share:
  one they created (read from the transcript when the scope was extracted)
  or one holding a commit linked to them by more than a heuristic (Session
  scope signals, above). A session with no pull request joins the unit
  holding the open pull request opened from one of its branches (the
  signals' branches, kept with the scope), only when no other unit's pull
  requests, or sessions with pull requests, are on the branch: a branch
  several units are on is a long-lived one and joins nothing. Such a
  session's member reason says which branch and pull request it joined on
  (confidence 0.8). Units are built around open work, as
  the issue scopers' are: joins stop at 8 sessions or 8 open pull requests
  (`reviewgroups.MaxUnitPullRequests`, the most one review reads), and
  merged or closed ones count toward neither; a pull request shared by
  units kept apart is in each. A unit of one session's work with more than
  8 open pull requests is cut into the fewest even parts of consecutive
  open numbers that fit, titled "(1 of 2)" and so on, without done ones; a
  unit of up to 8 keeps as many merged ones, the latest first, as fit beside
  them, as context, and drops closed ones, which its review leaves out. A
  part of pull requests none of which is open is not made.
  A pull request no session is linked to is in no unit, and a session of no
  work (`no_work`) has no scope and so no unit. The issue keys of the unit's
  sessions' signals (Session scope signals, "Issue keys", so a prompt's
  UTF-8 is none) are its Linear issue members.
- **Why.** Each session member is `root_session` (confidence 1), or
  `unit_call` (0.8) when the unit call split its work, with what it opened
  or made commits in; each pull request is `pr_created` (1) when a member
  session opened it, else the method and confidence of its strongest commit
  link, with which sessions did what. Each Linear issue is `session_named`:
  0.9 when a session's branch or pull request names it, 0.7 when only its
  prompts do, 0.5 in a part the unit call split off, with where and which
  sessions named it. A part cut from a unit with too many pull requests, or
  split off by the unit call, leaves out keys only pull requests name; the
  units API lists those its own pull requests name. A key only branches name
  is left out when sessions of other units name it by branch too, as a
  long-lived checkout branch does. The unit's reasons name the shared pull
  requests, a session joined by its branch (or, for a part of one session's
  work with none, say so) and where its title and intent come from. Reasons
  name a session by its scope's title, as the member list does, else by the
  start of its ID.
- **Text.** A unit of one session without other work takes the session's
  scope, without a call. Any other unit (several sessions, or one session
  with `other_work`) makes one unit call with the published prompt
  `prompts/session-unit-public-v1.txt` (`session-unit-public-v1`): it
  gets the sessions' scopes and pull requests and the pull requests' redacted
  titles, and writes each unit's title, intent and kind, splitting unrelated
  work into up to 8 units. A reply with an unknown session, a pull request
  put with sessions that have none of it, or a session or pull request left
  out fails. The call is capture's (backend, model, ledger with stage
  `session_unit` and item `unit:<agent>:<id>` of the unit's first session),
  bounded to 2 minutes. Replies are kept by their input in
  `session_unit_call`, so an unchanged unit makes no new call; those a run
  did not use are dropped. A failed or impossible call leaves one unit
  named by the scope of the session that opened the most pull requests. A
  failed input is tried again on a run 10 minutes later at the earliest, at
  most 3 times until its members change.
- **Identity.** A unit keeps the ID of the current unit it shares most
  members with, each ID going to one unit; a unit no current one claims
  takes the ID of the removed unit (`reviewgroups.Store.RemovedUnits`) it
  shares most with, so units merged by a failed call come apart again under
  their IDs. `reviewgroups.Store.ReplaceUnits` saves the result; once
  `UnitScopers` chose among the units, the store's `Changed` sends the app's
  decisions event, so an open pull request page reads its units again.
- **Keys of older scopes.** A scope stored before its issue keys or
  branches were kept gets them on the next extraction pass that finds its
  session unchanged, without a call.
- **When.** The decision log's scheduler runs it, when the repository turns
  it on (Turning scopers on, below), for a session's
  repository after it extracted that session's scope or found it unchanged,
  so new sessions and new links join on the next idle session. The
  scheduler runs one thing at a time, and `Run` holds a lock, so one run
  per repository (and one overall) goes at a time. A repository not picked
  is left as it is; one whose session scope is off (Session scope, "Gate")
  gets its units from what is stored, without a call. A tile
  review calls `EnsureUnits` with its pull request's linked sessions: each
  one never scoped gets its scope through `Ensure`, and when any has a
  scope, `Run` scopes the repository again, so the pull request is in its
  unit for that review, even one linked to the session after its scope was
  extracted (re-linked commits). Unchanged units cost no model call. It logs what fails and never fails the review.
- `baum internal units <owner/name> [--scoper session]` prints a
  repository's units as JSON. Without `--scoper` it prints the chosen units
  of two or more open or merged pull requests; unlike the app it counts a
  merged one without a saved review, since which have one needs the review
  index, which reads GitHub.

## Issue scopers

`IssueScoper` makes a unit per issue of the connected issue tracker
(`issue`) or, with `Project`, per project (`project`), as a
`reviewgroups.Scoper`. It makes no model call. It reads the tracker through
`IssueTracker`, whose issues (`TrackerIssue`) carry a key, title,
description, link, project, parent and labels; a tracker not connected is
`ErrTrackerNotConnected`. Linear is the one tracker: the daemon and
`baum internal units` adapt `linear.Provider` to it (`cli`,
`linearTracker`), mapping `linear.ErrNotConnected` to
`ErrTrackerNotConnected`. The keys and links it reads in pull requests
are Linear's. The old IDs `linear_issue` and `linear_project` are accepted
and migrated to `issue` and `project` (`repos.RenamedUnitScopers`).

- **Work read.** The repository's open pull requests and those merged and
  updated in the last 30 days (`IssueWindow`), from the feature log's
  listing, and the root sessions whose scope was extracted in that time; a
  pull request closed unmerged is left out. A pull request names
  the issue keys in its branch (as Linear writes them, `paul/eng-12-cache`),
  its title, its description's keys after Linear's closing words
  (close, fix, resolve, complete in any form) or "Part of", each a list
  of keys, Linear issue links or markdown links (`[KEY](link)`, or any
  text linking a Linear issue) separated by commas, "and" or "&", and its description's Linear
  references: a line that is only issues, as Linear issue links
  (`[KEY](link)` too) or, after a label "Linear:", "Linear issue:",
  "Issue:", "Ticket:" or "Tracking:" (which a list bullet may lead), keys
  too (8 keys at most each, the first in the description). A link in prose
  ("Blocked by …") or in a list ("## Related") is none, and a key named
  only by links, after closing words or as a reference, none of them to
  the workspace of the issue Linear answers, is left out. Its description's other keys (a
  stack's dependencies, related work) count only when it names none of
  those. A session names its scope's issue keys (Session scope signals,
  "Issue keys"), its prompts' only when its branches and pull requests name
  none.
- **Tracker.** The keys, the most recently named first and 500 at most, are
  read with `IssueTracker.LookupIssues` (Linear's `linear.Provider.LookupIssues`:
  from its five-minute cache, the rest 25 to a request). A key the tracker
  does not answer (`UTF-8`) makes and joins nothing. When the tracker cannot
  be read (not connected, reconnect needed, a failed request) the run fails
  and every unit stays as it is.
- **Units.** An issue's unit holds the issue (`linear_issue`, 1) and the pull
  requests (`pr_named`) and sessions (`session_named`) that name it; a
  project's holds the issues its pull requests name (`in_project`, 1) and the
  work naming any of them; an issue in no project is in no project unit. A
  member named in a branch, title, closing words, Linear reference or pull
  request has confidence 0.9, one named only in a description or prompts
  0.7, and its reason says which keys it names where, the first 3 keys of
  each place and how many more. Work that names an issue only in
  passing makes no unit: an issue (or project) gets one once a branch,
  title, closing words, Linear reference or pull request names it.
- **Open work.** A unit is made only around an open pull request: an issue
  or project whose pull requests are all merged has none. Its
  open pull requests are all in it; merged ones of the window
  join, the latest first, as far as the unit has room (8 pull requests).
- **Sub-issues.** The issues' parents are read too, a level a round (4 at
  most), so trees can be walked to their roots past a parent no work names.
  Work that names an issue and one of its sub-issues (at any depth, by
  `TrackerIssue.Parent`) names only the sub-issue, so a parent issue gets a
  unit only from work naming it alone.
- **Packing.** A project's pull requests go to the sub-issue tree of their
  first issue. Whole trees with open work are packed into units of up to 8
  open pull requests: trees with sub-issues first, then single issues, each
  in root key order, and never a single issue in a unit with a tree. A
  project that fits makes one unit, with the merged pull requests of its
  other trees as room allows. A project of several units titles each
  "Project – root issue title" (and "and 2 more" for more trees); its
  reason names the single issues by key, and the trees by their root's key
  when the unit lists the root, else by its title. Only an issue, or tree, with more than 8
  open pull requests is cut, into the fewest even parts of consecutive
  numbers of its open pull requests alone, titled "(1 of 2)" and so on.
  Each part holds the issues its pull requests name and the sessions naming
  any of them.
- **Kind.** The kind most of the unit's sessions' scopes give (the first to
  reach it on a tie), else the one most of its issues' labels give (the
  first label naming one: Bug, Defect, Regression or Incident a `fix`;
  Feature, Improvement or Enhancement a `feature`; Refactor, Tech debt or
  Cleanup a `refactor`; Chore, Maintenance, Docs or Documentation a `chore`;
  Investigation, Spike or Research an `investigation`), else `feature`.
- **Text.** The title is the issue's title (else its key) or the project's
  name. The intent is the issue's or project's description, Markdown that
  the app renders, cut at a line within 600 bytes (" …" marks the cut),
  else the issue's title or "The work on the Linear project …". Both are text people wrote: a review quotes them.
  The reasons name the window and the issues, the first 3 and how many
  more.
- **Identity.** A unit keeps the ID of the current unit, else of the removed
  one, sharing most of its issues, then of its pull requests: an
  issue's unit is its issue's, a project's unit keeps its ID as issues join
  or leave, and parts keep theirs.
- `baum internal units <owner/name> --run issue` (or `project`; the earlier
  names `linear_issue` and `linear_project` work too) runs the scoper once through this computer's Linear connection and saves
  its units before printing them.

## Time-window scoper

`WindowScoper` (`time_window`) makes a unit per sprint, of the sprint under
way and the one before it: the pull requests and the commits without a pull
request that landed in it. It reads their work from the start of the
earlier, however far back that is. It makes no model call.

- **Sprints.** With Linear connected (`linear.Provider.Cycles`), the last
  two cycles of the first team, of the first three issue key prefixes the
  repository's recent branches name, whose cycles of the last 16 weeks (two
  of Linear's longest) reach into the last 30 days (`IssueWindow`).
  Otherwise, and when Linear is not connected, windows of the repository's
  `unit_window_days` (`repos.Settings.WindowDays`, two weeks by default, 7 to
  28 days), starting on a Monday (UTC) every so many days, so a window keeps
  its dates from run to run. A failed Linear request fails the run, and the
  units stay as they are.
- **Pull requests.** From the feature log's listing: each merged in a sprint
  (`merged_in_window`, 1), and each open one, not a draft, last updated in
  it (`open_in_window`, 0.8). Bots' pull requests are left out.
- **Commits without a pull request.** `Mainline` reads the default branch's
  first-parent history in the two sprints (`LocalMainline`: fetched from the
  first available clone's remote into `gitlocal.DefaultRef`, at most
  `gitlocal.MaxFirstParentCommits`). A commit is left out when a pull
  request holds it: a pull request's merge commit or one of its commits (the
  feature log's), the rest of a rebase merge's run (the commits before its
  merge commit with the same committer and commit second, at most the pull
  request's commit count less one), a bot's (`[bot]` author or committer),
  or a subject GitHub gives a squashed or merged pull request (`(#N)`,
  "Merge pull request #N"). Edits made in GitHub's web editor stay. The rest
  are members (`pushed_in_window`, 0.9), each with the day it landed; their
  subjects and authors are kept in `window_commit` for the unit's page
  (`UnitFacts`). A default branch that cannot be read fails the run.
- **Linked work.** Inside a sprint, pull requests that share a link make a
  unit of their own: the sub-issue tree root of a Linear issue key their
  branch, title or closing words name, a root session that opened them or
  made commits in them (the session scoper's `unitSessions`), a stack (one
  based on another's branch) or a target branch other than the default. A
  fork's head branch links nothing. Only keys Linear knows link, read with
  their ancestors through `Issues` (`linear.Provider.LookupIssues`); without
  Linear, keys of the teams the repository's branches name
  (`issuePrefixes`). A reason says what links its pull requests. Pull
  requests no link joins that name issues of one Linear project make the
  project's unit.
- **Units.** A sprint with no work makes no unit. The pull requests no link
  joins, with the commits, make the sprint's other unit. A unit of more than
  8 pull requests or 24 commits (`maxUnitCommits`: each commit's evidence
  takes a share of the unit review's 64 KiB) is cut by time into the fewest
  parts that fit, as even as the kind needing the most parts comes: merged
  pull requests by when they merged, open ones by when they were opened (so
  an update to one leaves the parts as they are; when it was last updated
  only places it in a sprint), commits by when they landed. A reason says
  how ("The sprint's other work (131 pull requests) is cut into 17 parts;
  this is part 17."). Its kind is the one most of its pull requests'
  sessions give, else `feature`.
- **Titles and intents.** Each part is named from its own pull requests,
  leading with the work, then the sprint's days, then its part: "WID-9
  Sync the timeline · Nov 30 – Dec 13 (2 of 5)". The part ends the title, as
  the chooser reads a split there (`reviewgroups.Choose`). A linked part is
  named by the key of the issue most of its pull requests name, which the
  Linear source reads, with the issue's title (without Linear, the title of
  its first pull request naming it), else the target branch, else its first
  pull request's title; a project's unit by the project; the other unit by
  the cycle's name, else "Other work" beside other units, else the sprint's
  dates alone ("Nov 16 – Nov 29, 2026"). The work is cut to 60 characters so
  the dates and part stay in sight. The intent is the issue's description,
  the project's, or for the other unit the cycle's; else what the unit
  holds, naming its first three members ("2 pull requests merged and 3
  commits that landed on main without a pull request. Among them:
  “Cache sessions”, “Fix the typo” and 3 more.").
- **Identity.** A unit keeps the ID of the current unit, else of the removed
  one, sharing most of its members.
- `baum internal units <owner/name> --run time_window` runs it once through
  this computer's clones and Linear connection.

## Feature scoper

`FeatureScoper` (`feature`) makes a unit per feature of the feature log's
current version (Feature log, above) that has open pull requests. It makes
no model call.

- **Members.** The feature's open pull requests, not drafts or bots'
  (`in_feature`, 1), as a sprint leaves them out. Its merged and closed ones are not members: the feature source reads
  the feature's other pull requests, with their summaries, as the unit
  review's context (Review unit sources). A feature merged into another
  makes none. A feature of more than 8 open pull requests is cut, as the
  issue scopers cut one, into the fewest even parts of consecutive numbers,
  titled "(1 of 2)" and so on.
- **Text.** The kind is `feature`; the title is the feature's (else
  "Unnamed feature" while its text is not written) and the intent its
  description, cut as a Linear issue's is (else "The open work of the
  feature …").
- **Identity.** A unit keeps the ID of the current unit, else of the
  removed one, it shares most pull requests with, so each part of a cut
  feature keeps its own. A unit sharing none takes the ID of one whose pull
  requests are, by most, in its feature now, so it goes on as its pull
  requests merge and new ones join.
- `baum internal units <owner/name> --run feature` runs it once and saves
  its units.

## Turning scopers on

A repository's settings turn on the scopers it runs, side by side
(`repos.Settings.Scopers`: by default `session`, `issue` and
`project`; `time_window` and `feature` only when turned on). Each keeps
its own units, so the same work can be in a unit of each; after every run
the chooser picks one unit per piece of open work, and only the chosen ones
of two or more pull requests are shown and reviewed (`reviewgroups`,
"Choosing among scopers" and "Review units"). The chooser still weighs a
scoper's unit of one pull request, so an issue's unit of one keeps its
pull request out of the project's unit, and that pull request's own review
reads the unit it was chosen in. Stacks
and a person's groups are units of their own scopers, which no setting
turns off (`reviewgroups`, "Group scopers"). So is a unit a person changed
on its page: it is the person's, and no scoper makes a unit holding any of
its members again (`reviewgroups`, "Review units"). `UnitScopers` is the
scheduler's units worker and readies a review's units:

- **Run.** It runs every scoper that is on, then removes the units of the
  ones that are off, then chooses among the units (`Store.ChooseUnits`,
  with the repository's open pull requests). The scopers save their units
  without telling the app; the run tells it once, after the choice, when a
  unit or a choice changed, so the app is not sent to read the units while
  two of them may hold the same work before the choice. `RunScoper` chooses
  among the units also when its scoper failed after saving some. Turning one on again brings
  its units back under their IDs. An issue scoper while the issue tracker is not
  connected or needs reconnecting (`ErrTrackerNotConnected`) is skipped and
  keeps its units; a scoper whose run fails otherwise, such as on a failed
  tracker request or a locked credential store, keeps its units, and the
  others still run. A person disconnecting Linear removes the issue
  scopers' units (`TrackerScopers`; `Disconnected`, which the daemon calls from
  `linear.Provider.Disconnected`); connecting runs them again, and their
  units come back under their IDs. What failed in each scoper's last run
  is kept by repository (`Failures`, cleared by a run that works or skips
  the tracker while it is not connected), and the repository's settings show it
  under the scoper's row (`GET /api/units/scopers`).
- **When.** The scheduler runs the session scoper, when it is on, after a
  session's scope. A tile review's `EnsureUnits` extracts the missing
  scopes of its pull request's sessions and runs the session scoper when
  any has one, and the other scopers that are on, whose Linear reads the
  cache mostly answers. A settings change runs the scopers turned on since
  a repository's last run that have no units, the time-window scoper
  when the sprint length changed, and the session scoper when session
  scope turned on, so its unit calls are made (each also when the change is
  the first since the daemon started; a save of the decision capture
  settings that turns session goals on or off is such a change too, and
  one that changes anything else, such as the backend, model, effort or
  configuration directories, runs none); Linear connecting runs the
  issue and time-window scopers too. When the daemon starts, a refresh
  that runs no scoper removes the units of the scopers each repository has
  off, such as sprints and features after the default turned them off. Every 15 minutes the daemon runs the
  time-window, feature and issue scopers that are on (`RefreshScopers`):
  sprints move on with time and commits land without a session, features
  change as the feature log places pull requests, and new pull requests
  name issues. Each removes the units of the scopers that are off
  and chooses among the units.
  Every run reads the settings and units under one lock (`run`), so a
  setting turned off and on again while a run waits removes nothing.
- **By hand.** `baum internal units <owner/name> --run <scoper>` runs any
  one scoper whatever the settings turn on, saves its units beside the
  other scopers' and chooses among them.

## Review unit sources

Two [review unit](../reviewgroups/README.md#review-units) sources read the
store. Neither adds members. Each evidence text is at most 32 KiB, and what
people or models wrote in it is quoted.

- **`SessionSource`** reads each session member, by the agent and transcript
  path decision capture recorded for it: its branches, its current
  decisions, and its prompts as session scope signals read them, masked for
  secrets, each cut to 2 KiB. Images are left to the pull request review,
  which reads them from its linked sessions. A session capture never
  recorded lists `prompts` and `decisions` as missing; one whose transcript
  cannot be read or is over 64 MiB, `prompts`; one without extracted
  decisions, `decisions`; one whose later capture was skipped shows the
  earlier decisions and still lists `decisions`.
- **`FeatureSource`** reads, through the Timeline, the features of the
  current version that hold the unit's pull requests or sessions, up to
  eight, the last one read noting how many more there are: which of the
  unit's members each holds, its status, description and key decisions, and
  its other pull requests, the latest 20, with their saved review's or
  generated summary. A feature whose text is not written yet lists
  `description` as missing. A repository the Timeline does not serve has no
  features.

## Timeline API

`Timeline` serves the app's Timeline page under `/api/timeline/`, mounted in
the local API behind its authentication, in the view models of the review
viewer's decision log (`oss/viewer/src/decision-log.ts`). It reads the store
and never writes it. As the review index does, the feature lists and their
people share one snapshot of each repository's features, built once and kept
until the repository's `timeline_revision` moves (a write, by any
connection or process, to a row or column the snapshot reads; writes
elsewhere in `app.sqlite` do not count), the user's identity is read again,
or it is 30 seconds old (a bound for what the revision does not cover); a
search builds its own. Each repository builds under its own lock, so one
repository's build does not wait for another's; their queries still share the
store's one connection and take turns on it.

- **`GET /repositories`**: `decisions_enabled` (the decisions switch),
  `repositories`, the picked repositories whose decisions are not turned
  off (the switch and the repository's setting; the automatic master switch
  is not read, so pausing hides nothing), by name, each with
  `has_features` (its current version has a feature not merged into
  another), and `turned_off`, those whose own setting is off.
  A list reads the repositories its `repository` parameters name (repeated,
  any case; none is every one of them), and one it does not serve is a 400;
  a detail is found in any of them, and is a 404 in another. Every row and
  detail names its repository, `{"id","full_name"}`, both the registry's
  name.
- **`GET /features?repository=&q=&person=&file=&from=&to=&status=&cursor=&limit=`**: the
  repositories' features of their current versions not merged into
  another, merged in one order: by last activity (else creation) newest
  first, then id, 50 a page (`limit`, at most 500). `cursor` is the last
  row's time and id, so a page follows on from it whatever arrived
  meanwhile.
  `status` (`in_progress`, `shipped`, `abandoned`; repeated or comma
  separated), `q`, `person` (below), `file` (a pull request touching the
  path or anything under it, or a decision of the feature citing one) and
  `from`/`to` (the features whose activity, else creation, overlaps them, as
  hosted) filter before paging. A row has its title and
  description (null while none is written; `summary_pending` while it is
  behind its members), the status (`features.DeriveStatus` over its pull
  requests), the first and last activity (its pull requests' opening and
  last update and its decisions' times), `people` (the user, when it has a
  session or a pull request they opened, then its other pull requests'
  authors not opened by a bot, by login), the counts of pull requests, sessions (the
  repository's captured sessions linked to its pull requests' commits, or in
  it on their own) and decisions, and
  its key decisions, read as the text names them (`currentKeys`). A
  session's decisions are attributed as the feature's text attributes them
  (`features.Attributor`), each to one feature and, within it, to the pull
  request `Attributor.PullRequest` chooses.
- **`GET /features/{id}`**: the row with `digest`, its pull requests newest
  first (state, draft, merged, the latest saved review's state against the
  head and its summary, else the generated one, and the decisions shown
  under each) and its sessions: those in it on their own, and any whose
  attributed decisions fall under none of its pull requests. The id is
  resolved by `Store.ResolveFeature`: a feature merged into another answers
  with the survivor's detail, one of a retired version `{"archived": true}`,
  and one of a version being built, or a chain of merges too long to follow
  (`ErrMergeChain`), is not found.
- **`GET /build?repository=`** (exactly one): `building`, the repository's first build in
  progress (its `building` version: pull requests `placed` of `total`, why
  it `stopped`, `""` while it may go on, and `spent_usd` over all its
  runs), null without one; `has_features`, whether the current version
  has a feature not merged into another; and `current_since`, when it
  became current (null without one). A building version's features are
  not listed until it is current.
- **`GET /decisions?repository=&q=&person=&file=&who=&category=&superseded=&from=&to=&cursor=&limit=`**:
  the current decisions of the repositories' captured sessions, newest first
  and then by id, paged as features are, with `coverage`, summed over the
  repositories: their sessions extracted, skipped by reason, and being read
  (a capture attempt pending). `file` is the path or anything
  under it; `who` and `category` repeat or are comma separated; superseded
  decisions show only with `superseded=1` (or `true`). On both lists `from`
  (inclusive) and `to` (exclusive) are RFC 3339 times or dates, a date
  being the local day's start; another value is a 400.
- **`GET /files?repository=&prefix=&limit=`**: `files`, the paths the
  repositories' current decisions cite that start with `prefix`, and their
  folders (ending in `/`) that do, each with its `kind` (`file` or
  `folder`) and `decision_count`, the decisions citing it or anything under
  it, each counted once (superseded ones included, as hosted counts them):
  most first, folders before files, then by path; 20
  (`limit`, at most 50).
- **`GET /decisions/{id}`**: its session (`<agent>:<id>`, as the app's
  session page names it, branch and person), the session's current
  decisions (summary, category, who, rejected alternative, files, turns)
  and the pull requests its linked commits are in. A decision a later
  capture replaced (obsolete, kept for good) still opens, as on the hosted
  Timeline: with the decisions replaced with it and `replaced: true`. `turns` are
  the human prompts the decisions cite (`ordinal`, `triggered_at`, `text`),
  read from the session's transcript on this computer (its stored
  `transcript_path`, found as capture finds it, `livesessions.Locate`) and
  rendered as capture renders them (`decisions.Render` with a
  `bundle.Redactor`): the harness's wrappers stripped, secrets and
  identities masked, and a turn that was only wrappers left out. A session's
  prompts are kept by its transcript's version (`Location.Version`), the 16
  sessions last read. When the transcript is no longer on this computer,
  cannot be read, or its files are over capture's `MaxTranscriptBytes`, `prompts_withheld` is true and `turns` empty. No
  rationale or evidence is served.
- **`GET /sessions/{agent}:{id}/transcript`**: a captured session's
  transcript, as `GET /api/live-sessions/{agent}/{id}/transcript` answers
  it, whether the tracker still lists the session or it ended long ago
  (`livesessions.Transcripts.Read`, from its stored `transcript_path`;
  `live` from the tracker). A session of a repository the Timeline does not
  serve, or one never captured, is a 404.

`q` matches keywords, each word a prefix and all of them required, with
SQLite FTS5 (the `unicode61` tokenizer, diacritics folded, no stemming, so
a prefix matches as typed): a decision's title and summary; a feature's
title, description and digest or a pull request's title, or a pull
request's number. The index (`decision_search`, `feature_search`,
`pull_search`) is kept by triggers on those tables and built from the rows
already stored when a store without it is opened.

Every captured session is this computer's user's, so the Timeline knows one
person besides the pull requests' authors: the user, named by the first
served repository's clone (git `user.email` and `user.name`; avatars are
never read, the app draws initials). Every served clone's address names
them too, and so does their GitHub login's address
(`<login>@users.noreply.github.com`) once `Login` knows the login (the
daemon's is the viewer of a picked repository's cached discovery snapshot,
else the GitHub connection's): the pull requests they opened are then theirs,
and they are the login's person. It is read at most every 30 seconds. A
pull request's author is named by their login's address.

- **`GET /people?repository=`**: `people`, the user with
  `decision_count`, the repositories' current decisions, superseded ones
  included as hosted counts them (the list hides those unless asked);
  nobody without a decision or a known user.
- **`GET /features/people?repository=`**: `people`, everyone among the
  repositories' features' people with `feature_count`, most first, then by
  address.
- `person=` (an address, any case) on `/features` keeps the features that
  person is among the people of: the user (by any of their addresses) those
  with their sessions or pull requests, anyone else those with a pull
  request they opened. On `/decisions` the user keeps every decision, anyone
  else none.

A request reads its features' sessions' current decisions and links in a
few set queries (`Store.Current` and `SessionLinks` read the same way), a
feature's detail only that feature's, and opens each repository's clone at
most once (`LocalClones`): its git identity and its review store are each
read at most once.

`Changed` is called by the capturer once a capture's call is recorded as
pending, by the capture scheduler after a capture that saved decisions,
recorded a skip or settled an attempt, and by the feature worker once a
repository's pass, consolidation included, listed pull requests, linked
sessions, placed an item, wrote a feature's text, or merged or split a
feature. The daemon publishes a `timeline` event on
the app's event stream then, at most once a second, and after a settings
change.

## Verification

Decision capture and feature stages run through the desktop daemon and its
job queue. Their package tests exercise capture, sync, linkage, placement,
summary, consolidation and first-build behavior directly. Run them in Docker
from the monorepo root:

```sh
just oss-go test ./internal/decisionlog/... ./internal/jobs/...
```

### Synthetic adaptive evaluation and recovery

`TestAdaptiveSyntheticVolumeAndInitialSync` uses public synthetic four-PR and
240-PR histories, real clone/source access and realistic metadata pagination. It
asserts exact memberships for a cross-layer outcome and follow-up, an independent
outcome sharing paths, older open work, requested-evidence/selection counts and
no eager startup/catalog Git reads. The scripted agent chooses the window and
memberships; these are host protocol/regression checks, not a measurement of
real-model semantic quality or discovery latency.

Recovery tests retain accepted selections across cancellation, a timed-out unit,
evidence/provider failure and store reopen with changed metadata/source. They
also reject invalid references, missing selected work, competing CAS writes and
failed checkpoint commits without premature promotion. The daemon's real
queue/worker integration tests cover fresh admission, execution eligibility,
failed fresh checkpoint, journal reopen, ordinary Resume preserving the candidate
and a distinct explicit replacement preserving current features. Fresh jobs are
not replayed after they fail or are interrupted. The browser fixture establishes
positive semantic relevance through a Run-only fake backend and actual committed
source, rather than fabricated attribution cache hashes.

### Session scope checks

`scope_local_test.go` runs the session scope prompt on this machine's own
sessions with the real backend and writes each answer to
`$BAUM_SCOPE_OUT/scopes.jsonl`, for reading. It is skipped unless
`BAUM_SCOPE_DB` names a copy of the app database, which it writes to (a
private 0700 directory); `BAUM_SCOPE_SESSIONS` lists `agent:id` pairs,
`BAUM_SCOPE_REPO` names the repository of sessions capture never stored,
`BAUM_SCOPE_BACKEND` and `BAUM_SCOPE_MODEL` replace claude and its default
model. Like the dataset checks it runs on the host, for the agents' sign-ins
and session stores:

```sh
BAUM_SCOPE_DB=<copy> BAUM_SCOPE_OUT=<dir> BAUM_SCOPE_SESSIONS=claude-code:<id>,codex:<id> \
  go test ./internal/decisionlog -run TestLocalSessionScopes -count=1 -v
```

### Time-window scoper checks

`windowscoper_local_test.go` runs the time-window scoper on a real
repository's history as of a time and writes its units, with their commits'
subjects, to `$BAUM_WINDOW_OUT/units.json`. It is skipped unless
`BAUM_WINDOW_DB` names a copy of an app database, which it writes to; it reads
the default branch of the clone `BAUM_WINDOW_CLONE` at the commit
`BAUM_WINDOW_HEAD` without fetching, and does not read Linear:

```sh
BAUM_WINDOW_DB=<copy> BAUM_WINDOW_REPO=<owner/name> BAUM_WINDOW_CLONE=<clone> BAUM_WINDOW_HEAD=<sha> \
  BAUM_WINDOW_NOW=2026-10-20T12:00:00Z BAUM_WINDOW_OUT=<dir> [BAUM_WINDOW_DAYS=14] \
  go test ./internal/decisionlog -run TestLocalWindowUnits -count=1 -v
```

### Dataset checks

`dataset_test.go` runs capture, a requested adaptive build and the live
attribution and text stages on a private dataset of real sessions and pull
requests, with the real backend, and writes what each produced for reading.
It is how the prompts above were checked on real work; the scripted tests
cannot tell whether what is extracted makes sense. The tests are skipped
unless `BAUM_REVIEW_DATASET` names the dataset; `BAUM_DATASET_WORK` names a
private directory that outlives the run, where one machine's app database is
copied (once, so later runs resume), a clone is made from the dataset's
mirror and the results are written under `out/`.

```sh
BAUM_REVIEW_DATASET=<dataset> BAUM_DATASET_WORK=<private directory> \
  BAUM_DATASET_SESSIONS=claude-code:<id>,codex:<id> \
  go test ./internal/decisionlog -run 'TestDatasetCapture$' -count=1 -v -timeout 2h
```

- `TestDatasetCapture` captures the named root sessions and writes, for each,
  the decisions the store held before and after, the source references and
  the cost. `BAUM_DATASET_FRESH=1` forgets the session first, for a full
  extraction rather than an extension; `BAUM_DATASET_TAG` keeps the results of
  several runs apart.
- `TestDatasetBuild` runs or resumes an adaptive build (`BAUM_DATASET_FRESH=1`
  replaces the candidate) and writes its checkpoint: catalog, selections,
  scopes and assignments. It lists pull requests through GitHub and needs
  `GITHUB_TOKEN`.
- `TestDatasetLive` runs semantic attribution and the feature text stage.
- `BAUM_DATASET_HOST` names the machine whose database and session stores are
  read and `BAUM_DATASET_REPOSITORY` the `owner/name` repository; both are
  required.
  `BAUM_DATASET_BACKEND` and `BAUM_DATASET_MODEL` replace the backend and
  model of that machine's preferences.

They run on the host, not in Docker: they call the Claude Code and Codex
command-line tools with the machine's own sign-ins and each tool's sandbox,
which is what is being checked. The dataset is private and stays out of the
repository, and so do the results. Tune prompts on its calibration pull
requests only and report on the held-out ones.

Run the scripted matrix in Docker with
`just oss-go test ./internal/decisionlog -run 'TestAdaptiveSynthetic|TestAdaptiveCancelled|TestLiveSync' -count=1 -v`.
The existing semantic-attribution tests cover mixed-session cross-scope choices,
changed evidence, unsupported decisions and routine activity excluded from keys.
