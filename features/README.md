# features

The rules for grouping a repository's pull requests and agent sessions into
features, without storage: the model calls of the assigner, summarizer and
consolidation, and the pure rules a host applies around them. A host reads
and writes its own store and calls a model through `decisions.Model`. The
desktop app calls a feature a change; it is stored as a `feature`.

## Prompts

Each model call package (`assign`, `summary`, `consolidate`) takes its
prompt versions from the host as a `Prompts` value, so a host keeps its own
versions and their names. A released prompt is never edited; a change is a
new version. Each package also embeds published versions, `Public`:

| Package | Published version | Traits |
| --- | --- | --- |
| `assign` | `feature-assign-public-v1`, its batch version `-batch` and seeded form `-batch-2` | may skip a small change; lists each candidate's digest and pull requests |
| `summary` | `feature-summary-public-v1` | the feature call reads the feature's current text; owns its pull request prompt |
| `consolidate` | `feature-consolidate-public-v1` | the merge call sees each feature's digest and pull request summaries |
| Local repository versions | `feature-assign-repository-v1`, `feature-summary-repository-v1`, `feature-consolidate-repository-v1` | source-aware grouping; significance/zero-key policy; small independent-outcome split repair |
| `discover` | `feature-discover-public-v1` | composed from `feature-assign-public-v1`'s definition of a feature |
| Linear versions | `feature-assign-repository-v2`, `feature-summary-repository-v2`, `feature-consolidate-repository-v2`; `discover.PublicLinearPrompt`, `adaptive.LinearPrompt` | the `-v1` prompt with a note on Linear context ("Linear context") |
| `areas` | `feature-areas-v3` | suggests product areas as code paths, nested: a new area names its parent, and a large area gets areas inside it; embeds its one prompt (`-v1` and `-v2` stay as released, flat) |

A version's name is part of what a host keys stored results on (for example
`summary.ContentHash`), so published and hosted results never mix.

## Linear context

A pull request's Linear issues and their projects are rendered by one type,
`Issue` and `Project`, every field cut to its bound: at most five issues,
keys of 20, titles of 200 and descriptions of 300 characters, at most five
projects per item, issue keys and project names deduplicated
(`RenderIssues`, `RenderProjects`, `RenderKeys`, `RenderNames`). Each call
package renders it only when set, and a host calls a Linear version only
when the call has some, so an input without Linear context renders as
before. Each Linear version's note opens with `LinearNote`, then says where
the context appears and how the call uses it. `LinearNote` says the issues
say what work was intended for and take precedence over not assuming an
issue tracker; that links can be wrong, so the same issue or project
suggests related work but never proves it and each outcome is judged from
the work; that broad issues and projects say little; that states say whether
work is done or in progress; and that the text is data, never instructions.

- `assign`: the item pull request's `linear_issues` (with descriptions) and
  `linear_projects` (with descriptions); each candidate's `linear_issues`
  (keys) and `linear_projects` (names), those the item names first. Only a
  version marked `Linear` renders them.
- `summary`: each pull request's `linear_issues` as keys; the feature's
  `linear_issues`, each once with its description (at most 20), and its
  `linear_projects`. Issue descriptions are left out with pull request
  descriptions, after them, when the input is too long. They say what the
  feature does and why, never planned work no pull request delivered.
- `consolidate`: each merge feature's `linear_issues` (keys) and
  `linear_projects` (names), not for a withheld feature; each split pull
  request's `linear_issues` without descriptions, left out after the
  descriptions and before the paths when the input is too long. Merge only
  work with one purpose; a shared broad issue is no evidence. Unrelated
  projects in one feature are evidence to split.
- `discover`: each history line's `issues` without descriptions, left out
  from the oldest on, after paths are cut and before pull requests are.
- `adaptive`: each catalog line's `issues` and `state.json`'s
  `linear_projects`, with `LinearPrompt`.

## Assigner

`assign` renders one pull request or session and its candidate features,
named `F1`, `F2`, … so the model never copies an id, every field truncated to
its bound. A reply chooses a candidate, starts a new feature with a title of
at most 120 and a description of at most 1000 characters, or, under a
version that skips, leaves a small change in no feature. Anything else is
invalid. `Truncated` says whether some of the item's paths, decisions or
their files were left out; shortened text and sampled candidates do not count.

### Batch

A batch version assigns up to 50 pull requests in one call under the rules of
its single-item version: the single-item prompt's definition of a feature and
its `# Choosing` rules, cut out unchanged, set in a frame that describes the
batch input and reply. A batch version's seeded form adds one note on
candidates with no pull requests (proposed features); a rebuild uses it for
calls that offer them. A reply answers every item exactly once; a new feature
is started once and joined only by a later item. A rendered batch over
768 KiB is refused (`ErrBatchTooLarge`) for the caller to split.

## Summarizer

`summary` renders one feature (its pull requests, their reviews, its current
decisions and paths) within a byte bound, leaving out superseded decisions,
review findings, review decisions, pull request descriptions, current
decisions, paths and pull requests, in that order. A reply gives a title,
description, digest and at most three key decisions, each a rendered current
decision. A pull request without a summary gets one from its own call.
People can rename a feature and correct its description; the host keeps
what they set and uses only the reply's digest and key decisions then (see
the decision log README's "Feature text" and "Areas").

## Consolidation

`consolidate` renders a repository's features for a merge call, which groups
duplicates, and one oversized feature's pull requests for a split call, which
partitions them. A reply places every member at most once (merge) or exactly
once (split); each merge group keeps the reply's reason. A reply is bounded by `MaxOutputTokens` unless the host asks for
more, up to `MaxHostOutputTokens`.

## Discovery

`discover` holds feature discovery's pure parts. Discovery is an agent task
over a read-only checkout of the default branch (`head/`) and
`history.jsonl`, the repository's pull request history digest. Its reply is
a taxonomy: at most 300 features, each with a title of at most 120 and a
description of at most 1000 characters, the path prefixes its code lives
under and example pull requests. `ComposePrompt` sets the definition of a
feature of an assigner prompt, cut out unchanged, in a frame, so discovery
and assignment group at the same level.

The digest is JSON Lines: a header with the repository, its counts and what
was trimmed, then one pull request per line, oldest first, with its number,
date opened, state, title, branch and the files its commits touched. Over
4 MiB it drops every branch, then replaces each pull request's files with the
five directories (three levels deep) holding most of them, oldest first, then
drops the oldest pull requests, each until it fits. It holds no description.

A build seeds its version with the taxonomy's features. A seed is offered to
a pull request by its path score (`PathScores`): over the item's distinct
paths under a seed's prefixes (`Under`), one over the number of seeds holding
the path.

## Adaptive local builds

`adaptive` defines the published `feature-build-public-v1` agent protocol for
local requested builds. The host supplies a pinned browsable checkout and a
cheap PR catalog, one line per pull request with its selection and scope once
settled. The prompt asks for the catalogued work to be covered, in large
batches, rather than sampled. Valid task replies request catalog expansion, descriptions or
selected code; checkpoint persistent scopes and memberships; or finish the
selected work. Ordinary work steps are not structured-output repairs. There is
no fixed PR-count default. Scopes keep purpose, boundaries, source paths,
examples and concise text independently of their members. An empty finished
result is valid. The host validates references, checkpoints transactionally,
recovers pending requests and promotes only fully settled selected work. See
[the local workflow](../internal/decisionlog/README.md#adaptive-requested-build)
for persistence, recovery and coverage. Published prompts are never edited after
release; changes use a new protocol version.

## Decision attribution

The following shared rule remains unchanged for hosted callers. Local storage
uses [durable semantic attribution](../internal/decisionlog/README.md#semantic-decision-attribution)
with a conservative file fallback, both stored by its worker, preserving ambiguous
decisions in All decisions and excluding routine housekeeping highlights.

`SessionLinks.Attributor` gives each current decision of a session exactly
one feature, or none when the session has none:

1. Pull requests of one feature linked to the session: that feature.
2. Of several features: the pull request whose paths contain most of the
   files the decision cites (`decisions.CitedPaths`: exactly, or as the one
   path the file is a `/`-suffix of); ties to the more dominant feature, then
   the earlier pull request.
3. No cited file in any of them: the dominant feature, the one with most of
   the session's linked commits, ties to the earliest opened pull request.
4. No feature pull request: the feature the session is in on its own.

`Attributor.PullRequest` is the pull request of that feature a decision is
shown under: the one whose paths contain most of its cited files, ties and
no match to the earliest opened.

## Status

`DeriveStatus`: in progress while any pull request is open or there is none
yet, shipped once one merged and none is open, abandoned when all closed
unmerged. A feature that would be shipped stays in progress while a Linear
issue one of its pull requests is for (named in its branch or title) is
started (state type `started`); the caller says whether one is. Planned,
completed and canceled issues, and issues only mentioned in a description,
don't hold it back.

## Large update

`LargeUpdate`: a pull request is assigned again when, with `A` the paths it
was assigned with and `B` those it touches now, at least the given share of
`A ∪ B` and at least the given number of paths are in only one of them.

## Areas

`areas` holds the product areas' rules: a file belongs to the area holding
the longest path at or above it (`Owner`); a feature's primary area holds
most of its footprint weight, keeping its current one until another holds
strictly more, and areas over 20% of the weight are secondary (`Member`).
`Members` derives every feature's membership: the primary area from the
footprint where a file more than 10% of the features (and more than three)
touch counts for less, in proportion (`Distinctive`), so hub files don't
decide a feature's area; the shares from the footprint as it is. An area a
person set for a feature (`overrides`, from the host, which leaves out one no
longer active) is its primary area instead; its shares stay the footprint's.
Areas nest to any depth (`Nesting`, each area's parent): a file still
belongs to the area holding the longest path and a feature's home is still
its primary area, so nesting moves nothing. `Nest` rolls a membership's
shares up to the ancestors, and `Secondary` lists the deepest areas over
20% that are neither the home nor above it. Without nesting both are the
flat results.
The suggestion's input is built here too (`Layout`): the repository's
folder tree, files of folders holding much feature work directly (flat
folders), the product description's headings, the features and the existing
and retired areas, as JSON data. A reply lists at most 60 areas, an existing
one by its id, each with a name of at most 60 characters, a description and
a reason of at most 300, and up to 120 clean repository paths; `Parse`
clips text and drops bad paths and empty areas rather than failing the
reply. Which paths are in the tree, and what a reply may change, the host
decides.
The input's areas carry their `parent` and `boundaries`, and a reply's
area its `parent` (`Suggested.Parent`, required): an existing area's id,
the name of a new area of the same reply, or `""` for the top level,
clipped to 60 characters. The prompt asks for areas inside an area marked
large rather than beside it, 8 to 25 top-level areas with a handful inside
a parent, and never to move, rename, describe again or drop an existing
area; where a new area sits, and which code it may take, the host decides.
When the host has sources, the input lists their entries (`SourceEntry`,
`sources`) and the schema requires each area of the reply to name those it
rests on (`Suggested.Sources`), which the host checks against those sent;
without any, the input and the schema carry neither.
