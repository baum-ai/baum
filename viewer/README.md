# viewer

`@baum/viewer` is the React package that renders a `baum.review/1` document
and its earlier versions: the summary, the sections and their blocks, risks,
hunk evidence, description images, checks, the details and activity
panes, and the version menu with comparison. It also holds the pure
derivations behind them (review order, risk triage, anchor resolution, version
changes) and the design tokens and primitives the components are built from.

The package is private for now. Hosts consume it as TypeScript source through
a `link:` dependency and compile it with their own bundler; there is no build
step. It has no dependency on any server: it reads only the document and the
versions a host hands it. `ReviewViewer` composes the components into a whole
review page, and a host fills its optional slots with features of its own.

The document contract includes optional `index.validation`, `stats.validation`,
and per-session gaps, set-aside failures and extraction-unavailable reasons.
Older documents omit them. Rendering the dedicated Validation part is separate
work; these additive fields do not change existing review rendering.

## Using it

React, React DOM, the Markdown, sanitising, syntax highlighting (`shiki`),
validation and pluralisation libraries, and `tailwind-merge` (for `cn`) are
peer dependencies (see
`package.json`), so the host and the viewer share one copy of each. A host that links the package should resolve
those imports from its own `node_modules` (in Vite, `resolve.dedupe`).

Modules are imported by path, for example
`@baum/viewer/components/review-section` or `@baum/viewer/review-document`;
`package.json` lists every entry point.

Styling uses Tailwind CSS v4. Import the viewer's tokens after Tailwind and
add its sources so the utilities its components use are generated:

```css
@import "tailwindcss";
@import "@baum/viewer/viewer.css";
@source "<path to this package>/src";
```

`viewer.css` defines the type scale and animations. It imports the palette
utilities (`src/palette-utilities.css`): each semantic colour and shadow token
is a utility named after it, without repeating the utility's own word
(`text-secondary` for `--text-secondary`, `border-subtle`, `bg-surface-card`,
`text-status-critical`, `shadow-overlay`). They resolve to the palette's
variables, so themes and dark mode apply to them. `cn`
(`components/classnames.ts`) merges classes with tailwind-merge, so a later
conflicting utility, such as a caller's `className`, replaces an earlier one.
`viewer.css` also imports
`src/theme.css`, which loads the default palette from `src/palette.css` and
custom theme overrides. Dark variants apply under `:root[data-theme="dark"]`.
Nineteen explicit base colors are shared by the two default modes:
eight core UI colors, eight chart hues and three warm dashboard hues. Neutral ramps,
status tints, interaction states, syntax colors and dark variants derive from
those bases with `color-mix()`. Semantic token names describe their role;
they are not additional independently chosen colors.
Desktop screens import `theme.css` directly, without
Tailwind's `@theme` rules. Stumpy is self-contained: its fixed artwork colors
live in `src/components/stumpy-artwork.ts`, shared with the log mark and native
icon generator. They do not depend on the UI palette or change with the theme.
Fixed vendor logo colors live in `src/components/brand-artwork.ts` and do not
participate in custom themes. Monochrome logos inherit the surrounding text
color. The local app's palette check permits color definitions only in the
default palette, `src/themes/*.css` and those two artwork modules. Other
components use theme tokens.
The sans-serif
family comes from `--viewer-font-sans`; set it on `:root` to restyle the
viewer. Without it the viewer uses baum's bundled type, declared once in
`src/fonts/fonts.css`: Instrument Sans for text (`--font-text`, with a real
italic) and Manrope for headings (`--font-heading`, at weight 800), variable
weight, Latin and Latin Extended, as woff2 with their SIL Open Font Licenses
(`src/fonts/*-OFL.txt`). The local application, the reference viewer host and the desktop's
own screens all use it. The host's bundler resolves the files from
`viewer.css`, and a browser downloads them only when a page renders in them,
so a host that sets the variable never fetches them.

### Custom color themes

A custom theme is a base, `light` or `dark`, and overrides of palette tokens.
The desktop app keeps the person's themes and puts the active one on the
document root: `data-theme` and `color-scheme` follow the theme's base, and its
tokens are set as inline custom properties, which win over both cascade layers
and the app's stylesheet. The app has a light slot and a dark slot, each holding
any theme, and the `theme` setting (system, light or dark) picks the slot in
use; a dark-base theme in the light slot gives `data-theme="dark"`. Outside the
app, import `@baum/viewer/theme.css` for the same palette without Tailwind and
set the same properties on the root yourself. Host CSS scoped by
`:root[data-color-theme="…"]` in `custom.css` still works: the app never
touches that attribute.

Each theme has one base, so it overrides one mode: a theme meant for both modes
is two themes, one in each slot. Set a seed to recalculate its dependent shades,
or set a role token to replace just that result. The tokens a theme may set are
the seeds below and the roles listed after them; the app refuses any other name
and any value that is not a plain colour (`#rrggbb`, `rgb()`, `hsl()` or
`oklch()`):

```css
/* What the app sets for a light theme, as inline declarations on :root. */
:root {
  --brand-green-600: #2574a9;
  --brand-sand-100: #dbe8f4;
  --border-focus: #2574a9;
}
```

`theme.css` orders the layers as `baum-palette`, then `baum-theme`, and inline
declarations beat both. Unlayered host styles beat the layers but not inline
declarations. Keep component CSS from redeclaring palette tokens locally;
consume the appropriate role, such as `--nav-hover`, instead.

The recipes also apply to any element marked `data-theme-scope`: the light
recipes to `:root, [data-theme-scope]` and the dark ones to
`:root[data-theme="dark"], [data-theme-scope][data-theme="dark"]`, in the same
layer. Such an element recomputes the whole palette from the seeds and tokens
set on it, so a preview can show a theme whatever the page's mode is: set
`data-theme="light"` or `"dark"` on it and the theme's tokens inline (the
local app's Settings › Appearance does, for its theme thumbnails). A light
scope inside a dark page gets the light recipes because it matches only the
first block. The hosted UI and the viewer have no such elements.

Put overrides on the document root. CSS variables resolve where they are
defined: changing only a base on a child element does not recalculate recipes
inherited from the root. Seed overrides affect every recipe using that seed;
direct role overrides affect that role and aliases depending on it. For example,
`--surface-page` and `--surface-card` are independent roles, so set both when
they should share a custom fill. Changing `--paper-0` changes both defaults.

Roles a theme may set are `--surface-page`, `--surface-card`, `--surface-canvas`,
`--surface-popup`, `--text-primary`, `--text-secondary`, `--text-inverse`,
`--border-default`, `--border-focus`, `--action-primary`, `--action-primary-hover`,
`--nav-hover`, `--nav-selected`, `--status-positive`, `--status-caution` and
`--status-critical`. The full default file is the reference for derived roles
and base dependencies.

| Base tokens | What they control |
| --- | --- |
| `--color-ink`, `--color-paper`, `--color-shadow` | Neutral ramps, surfaces and shadows |
| `--brand-forest`, `--brand-sand-100` | Canvas, navigation, links and selection tints |
| `--brand-green-600`, `--color-critical` | Action green and status hues |
| `--color-blue`, `--series-1` … `--series-8` | Syntax, chart and categorical hues |
| `--series-caramel`, `--series-sage`, `--series-espresso` | The local Analytics charts' warm series |

Dark mode uses different mixing recipes, so a seed can affect the two modes
differently: on a dark base the text comes from `--color-paper` and the surfaces
from `--color-shadow`. Use role overrides when the default recipe is not
suitable for a theme.

`src/themes/custom.css` is a build-time hook, empty by default, for overrides a
build wants to ship in the `baum-theme` layer; the person's themes override it.
Stumpy, native artwork and vendor identities retain their fixed colors
independently of the UI theme.

## Host seams

The viewer never fetches anything and never decides who may see a document.
A host connects it through props and context:

| Seam | Required | How |
| --- | --- | --- |
| document source | yes | the `document` prop, and `loadVersion` (`LoadReviewVersion`), which answers a `ReviewVersionState` for an earlier version |
| navigation | yes, for `ReviewViewer` and the selection and version hooks | `UrlStateProvider` with the URL's search params and a writer; `ViewerLinkProvider` with an in-app link component, which `ViewerLink` renders (a plain anchor without one), such as the head's back link |
| attachment URL | no | `AttachmentUrlProvider` resolves an attachment id to an address; without it `images` blocks draw nothing |
| hunk patch source | no | `HunkPatchProvider` loads a file's patch for cited code whose stored excerpt was omitted, given its path, the review version and the cited hunk's id |
| file opener | no | `ReviewFilesProvider` opens a cited file in the host's own diff view instead of following the link |
| repository file opener | no | `openRepositoryFile({ path, symbol })` on `ReviewViewer`, carried with the source opener in `ReviewSourcesProvider` (`useReviewSources().openRepositoryFile`): called when a Summary context chip for a file is clicked, whether or not the pull request changes it; return true when handled, false to open GitHub instead. Given, those chips are buttons without the leaving mark. Without it, a changed file opens the review's file view; a directory keeps its GitHub link. The viewer never reads the file; the host does |
| source opener | no | `openSource(anchor, resolved)` on `ReviewViewer`: called when a source chip for the pull request's description (`pr_body`) or another pull request (`pr`) is clicked; return true when handled and the viewer cancels the link to GitHub. Those chips then read as in-app links without the leaving mark. The viewer never fetches the description or builds a route; the host does. A commit chip needs no hook: when the commit is in the Commits group (matched by full sha or prefix) it selects it there, otherwise it links to GitHub. Comment, thread and check chips keep going to GitHub |
| row actions | no | `checks` on `ReviewViewer`, or `renderCheck` on `ChangesOverview`, puts a host's read mark or approval beside each row |
| host places | no | `places` on `ReviewViewer` (`ReviewPlaces`): the host's own rail rows, stepping, panes and reference-chip targets for the Summary, Changes, risk and section places, and a `tile` place of its own. Absent, the viewer draws all of them itself (see [Host places](#host-places)) |
| side pane, header slots and other features | no | the `ReviewViewer` slots below |
| decision log links and sessions | for the decision log components | `pullRequestHref` and `openSession` props (see [Decision log](#decision-log)) |
| decision log page | for `TimelinePage` | its lists, the reads of details and authors, and the host's filter bar and wording (see [Decision log](#decision-log)), under the `UrlStateProvider` |
| decision log filters | for `DecisionFilterControls` | the `filters` it shows and their change callbacks, `files` for file and folder suggestions and `people` for the authors (see [Decision log](#decision-log)) |

## The review page

`ReviewViewer` (`@baum/viewer/components/review-viewer`) renders a whole
review: the head, a single version row combining the menu, generation status and evidence age, with comparison, the rail (Summary,
Changes, with warning icons on sections containing high or critical risks), the pane for the
selection, and a side pane with the document's Details and Activity. It keeps
the selection and the version being read in the URL through
`UrlStateProvider`, and remembers the side pane's tab, fold and width, and
the rail's width, in `localStorage`. Both the rail and the side pane resize
from the border they share with the pane, by pointer or keyboard; the rail
starts at 264px.

Changes hides obsolete sections by default, in both the rail and the overview.
A small “View obsolete changes” control reveals them with muted gray styling;
they do not count toward read progress. Opening an obsolete section by a direct
link reveals the obsolete rows so the selected section stays visible in the rail.

The rail, the review pane and the side pane sit side by side once the review
page itself is at least 64rem (1024px) wide. The page is a width container
named `review`, and components use the `wide:` variant from `viewer.css`
rather than a window breakpoint, so a host's sidebar opening or folding moves
the page across the threshold without the window changing. While the page is
wide it carries `data-review-wide`, for a host's own CSS. Below that width the
panes stack, and the rail becomes a sheet from the
bottom of the window. A bar sticks over the pane in its place: it names
where the reader is ("Behavior changes, 1 of 5"), opens the sheet, carries
the host's read mark for the section on screen, and steps to the previous
and next place in reading order: the Summary, then each section as the rail
lists them. The foot of the pane offers the same steps, so a reader who
reaches the end of a section goes straight on to the next. A step lands the
new place at its top, under the bar. The side pane is a sheet too, nearly the
window's height, opened from the bar's last button (named after the pane,
and flagged while CI is failing or a review thread is unresolved) rather than stacked under the review, so
the page ends where the review does. Going anywhere, from either sheet,
closes it.

```tsx
<UrlStateProvider value={{ search, update }}>
  <ReviewViewer document={document} versions={[2, 1]} loadVersion={load} />
</UrlStateProvider>
```

With the document alone it draws nothing a host would have to supply: no
version menu without `versions`, no read progress, files, sessions, commits
or chat. Every other prop is optional, and a feature whose slot is absent is
left out rather than shown empty or failed:

| Prop | What it adds |
| --- | --- |
| `versions`, `loadVersion` | the version menu: read an earlier version alone, or compare it with the current one. The loader should cache, as section panes reuse it for their "Since v1" links |
| `versionNotes` | a line under each version in the version menu, by version, such as what a group's version covered |
| `header.versionActions` | the host's actions on the review itself, such as generating it again, listed under a rule at the end of the version menu; each may be `disabled` |
| `header.subtitle` | drawn at the end of the line under the title, after the repository and the time to review, such as links to the stack the pull request is in |
| `history` | the host's own `useHistoryView` result, for a host whose requests follow the version being read; otherwise the viewer keeps its own |
| `versionsFailed` | a retry for a version list that could not be loaded |
| `header` | the head's live pull request facts (title, state, repository, branches, size, link), a back link, an approval state, a statistics line and the generation state; each falls back to what the document recorded. The head also states the document's `summary.review_minutes` as "~N min to review" beside the repository, and nothing when it is absent or null or the head has a `heading`. The change-kind tag sits beside the full page title, before its state and approval badges. `titleAside` adds a status beside the full page title, and `actions` the host's page actions, such as a refresh, at the end of the title row. `heading` titles a review of something other than one pull request, such as a stack's: the document's own pull request number, link and state are then not shown |
| `placeholder`, `asidePlaceholder`, `fallbackSections` | what the pane, the Details and Activity tabs and the rail show while a host has no document |
| `facts` | a pull request's facts (`ReviewFacts`, schema `baum.facts/1`, checked with `parseReviewFacts`) while there is no document: Details shows their author, agents and change size (`FactsDetails`), Activity their checks, review exchange and linked sessions (`FactsActivity`), as a document's parts draw them, and their failing checks and open threads flag the tabs. They are never a version, and a document replaces them. The local app shows them for a pull request with no saved review |
| `checks` | read marks or approvals beside each section and risk on the current version, whether each row counts as read (the rail's progress), and notices above and below the rail's rows |
| `renderSectionAside` | a strip at the top of a section's pane on the current version, such as who approved it |
| `renderSectionLabels` | labels at the end of a section's badges, in its pane and in the Changes overview, on whichever version is read, such as the pull requests a stack review's section covers |
| `sectionDone` | names a section of done work ("Merged"), whose rail row and Changes row are muted and carry the name; null for work to review |
| `notices` | alerts at the top of the pane, such as a generation in progress |
| `files` | a Files group: the host's tree in the rail, under a row that writes how many files changed, over a bar of how many are viewed, and its list of file diffs in the pane, with code links in the review opening the cited file there. `?pane=files` lists every file folded; `?pane=file&file=<id>` hands `renderFiles` that file to unfold and scroll to, whether the reader clicked it, followed a link or went Back. With `tracksViewed: false` the rail counts no progress through the files |
| `sessions`, `commits` | rail groups listing the host's linked sessions and commits, each with the host's pane; `sessionsSlot` and `commitsSlot` build them from plain data (see below). |
| `issues` | a rail group below Commits listing the issues the pull request links to (`?pane=issues`, one opened at `?pane=issue&issue=<id>`), with the host's pane. Its items are listed under the group even in a flat rail. A host leaves it out when there are none. |
| `decisions` | one rail row above Sessions, **Decisions** with an optional `count`, opening the host's pane (`ReviewPaneSlot`, `?pane=decisions`, with `&decision=<id>` handing `renderPane` the decision to open); absent, the row is not drawn and a link to it reads as the Summary. |
| `comments` | the side pane's last tab, **Comments**, dotted (caution) while `count` is above 0: the reader's own review comments, which the host draws (given the same context as `conversation`) and keeps. It stays mounted while another tab shows, so a comment being written survives switching tabs. Each change of `reveal` opens the tab, unfolding the side pane, and focuses what in it carries `data-autofocus` |
| `conversation` | the side pane's first tab, given where the reader is (section, risk, version) and a way to open a file at a line. Without it the side pane holds only Details and Activity, and nothing is labelled as a conversation |
| `detailsChecks` | the Checks part for the document the side pane describes, in place of the document's own checks, and whether it shows a failure (which flags the tab that holds it); null content leaves the part out. The part leads the Activity tab, or the Details tab when `hideActivity` is set. For checks gathered from elsewhere, such as a stack review's members |
| `activityMembers` | a stack's member reviews for the Activity tab, for the document it describes: each with its number and a tag (such as a link to its page), whether some are still loading, and a note (such as which could not be read). Under the checks the tab then gathers the members' open review threads, each tagged with its member, their exchange figures summed with no full exchange, their sessions once each, and their decisions tagged with their member (optional `decisions` carries snapshot `items` and their `version` to keep text and links pinned to the stack snapshot when member evidence is live); an open thread in any member flags the tab |
| `hideActivity` | leaves out the side pane's Activity tab, and the Checks part moves to the head of Details; a reader whose last tab was Activity sees Details |
| `focusConversation` | puts the cursor in the conversation's text box when the reader asks to discuss the review |
| `hunkPatches` | the hunk patch source for the section and risk panes |
| `onVersionsShown` | called with the versions whose documents are on screen whenever that set changes, for example to record that a version was read |
| `onRetryDetails` | a Retry beside "Details unavailable" on a section of the current version whose `details` is `failed` (below), called with the section's ID; the button reads "Retrying…" and is disabled from the click until a returned promise settles |
| `places` | the host's own Summary, Changes and detail places and a `tile` selection (`?pane=tile&tile=<id>&tile_item=<id>`): rail rows, stepping, panes, chip targets and how the rail starts (see [Host places](#host-places)). Absent, a `tile` selection reads as the Summary |
| `contextPending` | the current document is a draft whose context the host is still writing: while it has no `summary.context`, the Summary's Context part says "Writing context…" in its place |

### Host places

`places` (`ReviewPlaces`) lets a host replace the review's own places, the
Summary, the Changes overview, the Risks overview, one section and one risk,
and add a `tile` place of its own (`{ kind: "tile", id, item? }`, kept in the
URL as `?pane=tile&tile=<id>&tile_item=<id>`). Everything else stays the viewer's:
the head, the version menu and compare, the side pane and the Files,
Decisions, Sessions and Commits groups. Without `places` nothing changes, and
a `tile` selection in the URL reads as the Summary. The host supplies:

| Member | What it does |
| --- | --- |
| `renderRail(context)` | the rail's rows that stand in for the Summary row, the Changes group and its obsolete toggle; `checks.notice` follows them. Each row is a button with `aria-pressed` on the row of the current place and `aria-controls` containing `review-section`: where the panes stack the rail is a sheet, and its focus lands on the pressed row that controls the pane. The viewer calls it as a function, so put hooks in a component element it returns |
| `railRows(context)` | the same rows as keyed steps (`ReviewRailRow`), in the order the rail shows them, so the host's keys step through the rail with the viewer's own rows after them. |
| `steps(selection, context)` | for the summary, changes, risks, section, risk and tile selections: the label and icon the navigator bar and the pane use, the position ("2 of 6"), the previous and next place, the key of the rail row it sits on, optionally the section it is about and its read mark, a group toggle, and `item`: the previous and next step of the item keys (j and k, ↓ and ↑), which replace marking the next block of the pane (`[data-review-block]`) for a place whose items are the host's own list; a null side does nothing, so the keys stop at the ends. The host answers for every kind it owns: null leaves the navigator bar, the pane's foot and the stepping keys without a previous or next for that selection |
| `renderPane(snapshot, historical, context)` | the pane for those selections. The viewer calls it inside the version history, once for the current version and again for an earlier version read alone or compared, so both keep working for the host's panes. Return a component element, not content that calls hooks: the viewer calls this function during its own render. `context.builtInPane(snapshot, historical, { kind: "summary" } or { kind: "section", id }, files?)` returns the viewer's own Summary or section page for a snapshot, for a version the host's places do not draw (`files` is the selection the Summary's Files link opens) |
| `jump(section, item)` | where a reference chip in prose to a section, or to a risk, evidence or decision of one, goes; a selection redirects it, null leaves it to the viewer |
| `railFolded(selection)` | whether the rail starts folded to a strip beside the pane for that selection, once the page is wide. The answer applies whenever it changes, as the reader moves between places. The reader can unfold the rail, or fold it again, with the button on it (focus moves to the other button), and that choice holds until the answer changes. Where the panes stack the rail is a sheet and does not fold. Without `places` the rail has no fold |
| `sidePaneFolded(selection)` | whether the side pane starts folded to its strip for that selection, once the page is wide, as `railFolded` does for the rail: the answer applies whenever it changes, and the reader's unfold or fold (the strip's button, `]`, a tab opened from elsewhere) holds until then. Where it answers false, or is absent, the side pane is as the reader last chose it. Without `places` nothing changes |
| `quietHistory` | when true, an earlier version read alone opens without the viewer's "Historical · Review vN" line, which stays for assistive technology, for a host whose version bar already says which version is read. Two compared versions keep their labels |
| `flatRail` | when true, the rail's **Sessions** and **Commits** rows are plain rows, as Decisions is: no disclosure (no `aria-expanded`) and no items nested under them, each with its count, a busy spinner and its live or waiting dot, opening its pane, which lists the items (`renderPane(null, …)`). A session or commit opened from there leaves its group's row current, the keys step over the group's row alone, and Space toggles no group. Absent, they fold open as the full review's do |
| `ownFiles` | when true, the host draws the **Files changed** row itself, in `renderRail` and `railRows` (its files are a place of its own, as the app's Code place), so the viewer leaves out its own Files row, its file tree and the file rows in the keys |

`ReviewPlaceContext` is passed to each of them, and keeps its identity across
renders that change nothing it carries: the `selection` and a `select`
function that writes the URL; `openFile(id, line?)`, which opens a changed
file in the Files pane; the `document` being read, the `historicalDocument` and
whether the reader is `historical` or `comparing`; `version`, the earlier
version read alone (absent on the current version and while comparing, when
`historicalDocument` is the other one); `versions` and
`loadVersion`; `hunkPatches` (null while comparing, for a
`HunkPatchProvider` around cited code); `onRetryDetails`; `contextPending`;
`generation`, the document's generation state as the head shows it; and
`files`, the viewer's `files` slot with how many files it lists (`count`,
null while it loads), or null without one. The places are drawn while
`document` is null too (a review not yet written): the rail, the steps and
the navigator bar are the host's, and the pane shows `placeholder`, or the
viewer's Files pane on a `files` selection. A pane
offers a retry and says a context is being written only for the current
version. The seam's types, including `ReviewStep` and `IconProps`, are all
exported from `components/review-viewer`. Moving between items of one tile
(`tile_item`), or between a host's views of a section (`{ kind: "section", id,
view }`, kept as `section_view`), keeps the pane, its scroll and its state. `RecommendationPart` and `RiskScorePart`, exported from
`components/review-summary`, draw the recommendation and the risk score for a
host that composes its own strip from them.

CI uses the optional `review.checks_head`, falling back to `review.head` for
older documents. Refreshing the current document can show latest-head checks
while generation runs; earlier-head runs remain indexed for source anchors but
do not count toward the displayed CI state. Historical versions stay frozen.

The Summary header omits the duplicate update time, review version and generation
time line. Its Key changes are links with line counts, without expandable
behavior details. Its Risks section appears only for active high or critical
risks. Risk links open the complete Changes section and highlight the risk in
context; the rail has no separate Critical risks group. Older risk-overview
links open Changes. Changes are ordered by review score, with attention items
first when scores tie. The Changes count excludes obsolete sections, which are
hidden by default and can be revealed with “View obsolete changes.”

The document's `summary.recommendation` follows the Summary's overview as a
normal section labelled with the decision (Approve, Look first or Request changes),
its one sentence, and a chip for each ref
that names a section, risk, evidence or decision the document has (a staged
review's refs are section IDs). A chip opens the section and scrolls to the
item, opening a disclosure that holds it; a ref the document does not have is
left out. It speaks of the code and the decisions in it, never of CI, which the
Details tab's live checks report. A document without the key, or with null,
shows nothing in its place, and the summary `attention` is not drawn on the
Summary: a section's own attention is. The Review exchange shows a null
`review_exchange.summary` as its figures alone, without the model's sentence,
and says no review tool assessed the pull request when nothing was exchanged.

The document's `summary.context` sits under the Summary's overview, after the
breaking change and release note and before Intent and instructions, as a
Context part that starts collapsed; the reviewer expands it. Each part it
holds is a row: its label (Area, How it's reached, Contracts, Related code, in
that order) in a small uppercase tertiary column beside its Markdown
paragraph, and under the paragraph its references as compact one-line chips
that wrap as a group. A chip shows the symbol first, as code, then `·` and
the file's name in quiet text (the name alone when no symbol is named); a
directory shows its last segment with a trailing `/`. The full path is the
chip's title. A reference is a directory when it ends in `/`, another path the
document cites (a hunk, another reference) lies under it, or its last segment
has no extension and no hunk is that exact file (`isContextDirectory`; an
extensionless file cited only by the context reads as a directory and keeps
its GitHub link). A file's chip opens in the host when the host passes
`openRepositoryFile` (a button, without the leaving mark), whether or not the
pull request changes it; without it, a changed file opens the review's file
view, and anything else, always a directory, opens GitHub at the reviewed head, or
at the merge base for a file or directory the pull request deletes or renames
away: every hunk on or under the path removes a file or moves it elsewhere.
The host records rename sources in `index.hunks[].old_path`; older documents
without that field retain the head fallback for rename sources. A surviving
new path, including one removed and added back by a stack, still links at head.
New stack documents also carry `index.file_comparisons`: each member's base
revision and complete file changes, in member order, independently of the
hunk index's repeated-ID deduplication. Context links follow each path's final
state. A path renamed away or removed opens the member base that contained it;
a path still present opens the stack head. Within one comparison all removals
apply before surviving destinations, so simultaneous renames remain present.
Directory references use the final states of their indexed descendants.
Older stacks without comparison history retain the original fallback.
A document without a context,
generated before it existed, shows no Context part. Stack reviews show theirs
the same way.

A section whose `details` is `pending` (a live draft whose details are still
being written) or `failed` (they could not be written) keeps its outline.
Its pane shows the title, badges and hunk counts as for any section, then a
live status, "Writing details…" or "Details unavailable", its assessment's
reasons and its hunks, then whatever it does hold, such as risks an earlier
version recorded; a summary it holds shows above the status. The Changes
overview gives its row the same status. `sectionDetails` reads the state: a
section with no summary, or a state the viewer does not know, reads as
failed. Read marks, approvals and discussion treat it as any section.

Attention uses a flat callout with evidence directly below its risks. For a
single referenced risk, its explanation replaces the overlapping attention
summary. Category labels are omitted and lifecycle labels use quiet text
(“Since v1”). Attention includes referenced high and critical risks only.
Medium and low risks appear in Risks after Key decisions even when attention
references them; a callout referencing only lower-tier risks is omitted.
A section's Risks part lists its open risks and holds the mitigated ones
behind a disclosure ("1 mitigated risk"), whose rows keep their "Mitigated in
vN" label. Evidence the attention references is listed only when it adds something to
open or act on (failed, pending, skipped, observed or reported); missing,
asserted and unavailable claims, which restate the attention, are left out.
Under the attention, **Where to look** shows the changed lines and files its
risks, decisions and evidence cite, each once, as source chips that open them.
Every evidence item has one destination with its full claim, detail and
expected coverage when present: in Attention when listed there, otherwise in
the section's Evidence part, including claims no behavior step cites and those
left out of Attention. Repeated behavior citations keep their status badges
without repeating the claim or its destination.

The Author pane groups models under their harness, in small text without a
second icon. Only the first model is shown, followed by the number of additional
models; hovering reveals all model names.

Key decisions omit source chips (filenames and prompt numbers).
Multiple decisions are collapsed to their short titles by default, with full
text as a fallback for older reviews. A single decision is expanded without
a toggle. Opening one reveals regular-weight decision
text and a quieter rationale below. Session quotes appear directly below the explanation;
rejected alternatives are omitted.
The Activity panel places decisions above linked sessions, whose cards use compact
spacing and a single muted title/branch line. It uses each decision's short `title` when available. Choosing
one opens its Changes section, expands the decision and briefly highlights it.
The URL's `decision` parameter preserves that destination when arriving from
another page or reloading. Older documents
fall back to `text`. Stack decisions use the same compact rows, with a quiet
member number and a link to that member's exact review version, section and
decision, where the decision expands and highlights on arrival.
Repeated decisions with identical text, source sessions and attribution appear
once in a stack, linking to the first member where they are referenced.
A decision item's optional `decision_id`, the host's stable ID of the
extracted decision it reports, is accepted and not shown.
Quotes with a readable session source have a quiet “View in session” link below
the quote, in the link color, leading to the cited turn. Decision and session jumps center their target in 400 ms. The visible target
highlights for 2 seconds, fading without a persistent border; background
refreshes do not cancel the highlight. A section with no risks omits its Risks group.
Key decisions and the Activity panel share two groups, without attribution
pills: decisions made or approved by a person first, then the agent's own calls.
Empty groups are omitted. An approved agent decision belongs with the person's
choices. The rationale and quoted session words are plain text, never Markdown.

The document's own sessions are listed in the Activity tab; the Sessions
group and its pane need the host's `sessions` slot.

### Sessions and Commits

A host need not draw these panes itself. `SessionList`
(`@baum/viewer/components/session-list`) and `CommitList`
(`@baum/viewer/components/commit-list`) render the pane for a whole list, or
for the one item `selected`, from plain view models (`SessionView`,
`CommitView`): they never fetch and know nothing of where the data came from.
Their state is `loading`, `failed` or `ready`, and a ready list may carry a
plain-text `note` shown under the heading. A session shows its agent (name
and mark), title, branch, times, outcome and the commits it is linked to; a
commit shows its short id, author, time and the sessions matched to it, with
the method and confidence of each. Both open each other through
`actions.select`. `sessionsSlot` and `commitsSlot`
(`@baum/viewer/components/list-slots`) turn a state into the
`ReviewListSlot` the `sessions` and `commits` props take, with the rail's
labels. `SessionList`'s `renderSession` (also an option of `sessionsSlot`)
puts the host's own content under a session opened alone, such as its
transcript. Its `open` option (the slot's `open`) takes a session the host
opens somewhere of its own instead, with the prompt a link named, whenever one
is selected; returning false leaves it to the pane. The pane is then headed by the session's title, with its agent,
branch, start, duration and files edited on one line (the rail leads back to
the list) and its linked commits as links under it, and draws no
card for it. `SessionCard`'s `headless` draws a session open with no header of
its own, for such a pane. A session whose outcome is unknown shows no outcome
badge. A host that knows of sessions the list does not, such as ones running
now, passes them as `hosted` (`HostSessionView`, also an option of
`sessionsSlot`): each brings its rail label, an optional `indicator`, its card
and its pane when opened alone. They come first, replace a listed session with
the same id, are counted with the rest, and mark their own rail row and the
group's. With none of either, the pane shows one empty state, whose sentence
`empty` sets.

`commitsSlot(state, { loadCommit, loadPatch })` (and `CommitList`'s
`loaders`) gives a commit opened alone more than its list entry, read through
the host and never fetched by the viewer. `loadCommit(oid)` resolves to the
commit's `CommitDetailView` (its message body after the subject line, plain
text, and its changed files: path, old path for a rename, status and line
counts, null for a binary file), or null when the host cannot read it; a
rejection is a failure. The pane then shows the totals ("+N −M across K
files"), the body (pre-wrapped text, never markup), the linked sessions and a
"Files changed" list, each file folded until it is opened. `loadPatch(oid,
path)` reads an opened file's patch (from its first `@@` line, or null for no
text diff), drawn with `CodeDiff` as the Files pane draws a file. Each read
has a loading state, a failure with Retry and, for a null patch, "No diff to
show"; without `loadPatch` the files are listed without diffs, and without
`loadCommit` the pane looks as before. The list shows a commit's totals
("+N −M · K files") once its detail has been read, never asking for it. Keep
the loaders stable across renders: they key what is read.
`createCommitLoaders(read)` (`@baum/viewer/local-sessions`) builds them over a
host's reader of the daemon's `commit` and `commit-patch` routes, asking once
per commit and per file and forgetting a failed read, and
`parseCommitDetail` checks a `GET /api/commit` body.

### Session transcripts

`SessionCard` (`@baum/viewer/components/session-card`) draws one session, the
same borderless session container in the hosted app and in the reference viewer host:
a header with the agent,
title, date, duration, prompt count and outcome (or linked commits), the
session's main figures in four responsive groups: tokens with cost when the
host has prices, files read with edited, colored additions and deletions, and
tool calls with failures. The title leads the header, with the
harness, model names, branch pill, date and duration below. Commits appear only
in the header pill; working directory and unattributed activity notes are omitted.
Then the session appears as a conversation
(`SessionTranscript`, `@baum/viewer/components/transcript`, built from the
`components/chat.tsx` pieces below): each prompt as a bubble on the right, the
agent's text replies on the left, and a quiet line of what the turn caused
with an **Agent activity** toggle. Opened, the activity appears below the toggle in a marked region, keeping
existing replies and their height unchanged so the toggle stays in place; a prompt with no
visible activity says so explicitly. The region shows: model usage, then the agent's messages in time order with each run
of tool calls between them expanded by default and collapsible as one group.
Activity summaries align left; each call shows its input
(and output, when the host has it). A reply that is a preview is swapped for
its whole message once the activity has arrived.

An activity that carries `subagents` draws each as a card where its spawn call
happened, closed by default: the task, harness and duration in its header, a
badge when the spawn call's status says something, then the subagent's
response and its totals (models, tokens, cost when the host has prices, tool
calls, failed calls). Opening it loads the subagent's own conversation, each
instruction its parent gave it on the right and its activity below, nested
subagents included; when that conversation ends in the whole response, the
response above gives way to it. A subagent with no transcript, or a host that
cannot load one, opens onto the spawn's input. An activity that carries
`followups` draws them after the prompt's own entries: each input that came
after the prompt (a task notification, a subagent's report handed back, a
slash command, an interruption) as a dashed pill naming what it was with its
text folded behind it, as written, then what the agent did about it. A
subagent's report, message or notification is named by the input's
`subagent_task` when the host sends one, never by the agent id. A card
without a response says so; for Codex, as how Codex kept its record rather
than as a failure, and a spawn input whose message Codex recorded redacted
says so when opened. An input
that carries nothing anybody typed is not reported as missing output.

Its props are plain view models (`TranscriptSession` and the types beside it
in `@baum/viewer/transcript`, in the hosted API's field names, with the pure
helpers the card uses) and what the host adds:

- `source`, an optional `TranscriptSource` of loaders for what the session
  did not arrive with: the whole session when a card without replies opens
  (`loadSession`), a prompt's full text when a preview is expanded
  (`loadPromptText`), a prompt's agent activity (`loadTurnActivity`), and a
  subagent's own conversation (`loadSubagentActivity`, given the root
  session's run id; a rejection with `status` 404 reads as nothing captured);
- `formatCost`, which writes a cost and whether it is a lower bound;
- `renderAvatar`, the picture beside a person's prompt;
- `modelLabel`, which names models (the id by default), and
  `restrictedNote`, the host's reason a restricted session shows only that
  it is restricted (a neutral one by default);
- `layout`, `chat` (the default, as above) or `log`: a compact log read from
  the left in one column. Each prompt sits under a rule in the host's
  `--action-primary`, its number and time above it; the agent is named once
  a turn, its messages before its last reply fold under "N progress updates",
  and the reply is set as long text (`Markdown`'s `reading`). Notes are small
  print, and runs of tool calls start folded. The desktop app's transcript
  page uses it.

A long session renders its last 30 turns first, and its earlier turns only
as the reader comes within 3,000 px of the first one rendered, 100 at a time,
as a React transition, so turns nobody scrolls up to cost nothing. A "Show
earlier turns" button above the list does the same for keyboards and screen
readers. The browser's find does not reach turns still to come. The turns the
reader is among stay where they are as earlier ones come in above (the
transcript moves its scroller by their height when the list is in view or
above it, since WebKit does not anchor the scroll). A transcript given a
`focusTurn`, a server render, and a browser without `IntersectionObserver`
have every turn at once.

A prompt can carry `images`, each a `src` the host serves and an `alt`: they
show under its text as thumbnails that open in the image viewer. Agent
messages are marked `data-agent-text` (`progress` for the folded ones), for a
host's keys that move a message at a time.

Leaving one out turns its feature off: no "Agent activity" without
`loadTurnActivity`, no subagent conversation without `loadSubagentActivity`,
no cost anywhere without `formatCost`, no avatar column without
`renderAvatar`. Keep `source` stable, or it loads again. `focusTurn`
marks a prompt and scrolls to it; `expand` opens the card from outside.
Character counts are code points, as the hosts count a text's full length.

The `baum` binary's app (`app/`) fills both from `GET /api/sessions`: the
linked sessions and commits when the machine has them; otherwise the sessions
the document recorded (under a note giving the server's reason) and no Commits
group; and the loading state while the request is out, so a `?pane=sessions`
or `?pane=commits` link survives. A linked session opened alone
(`?pane=session&session=<id>`) asks `GET /api/sessions/{id}` for its
redacted transcript and shows it with `SessionCard` under the session: while
loading, on failure (with Retry), and with a note when the server cut it
short. The answer carries every prompt's replies and every prompt's activity,
so the card is given only a `loadTurnActivity` that reads from it, and no
cost format or avatar. `&turn=<n>` opens it at that prompt. See the "Local session linkage"
and "Session transcripts" sections of `oss/ARCHITECTURE.md` for the contract.
A commit opened alone (`?pane=commit&commit=<sha>`) reads its detail from
`GET /api/commit` and each opened file's diff from `GET /api/commit-patch`
(see "Local commits" there).

Wherever a session's prompts are quoted (a linked session's prompts in the
Activity tab, the prompts behind the Summary's intent), they are drawn with
`components/chat.tsx`, the pieces a host's own transcript is built from too:
each prompt is a bubble on the right with its number and, where the document
records it, its time in the corner, shown as typed with only its pasted code
fences rendered as code, and folded to a few lines with "Show all" when it is
taller. A pill marks each new day. Prompts drawn from several sessions are
introduced by a pill naming each session's agent, numbered when one agent has
several ("Codex session 2"), and each session counts its own days. Days and
times are the reader's, so they appear once the page is in the browser. A
host passes the author's name and avatar when it has them. Each prompt is
numbered `#N` in its corner, as the transcript numbers it. A prompt bubble can
instead carry an instruction one agent wrote another (`kind="instruction"`),
with the writing agent's mark (`AgentAvatar`) as its avatar. An agent reply
(`AgentText`) renders as Markdown with any HTML tags shown as written, named
by its harness or by an `author` the host gives. A
decision's evidence stays a short quote rather than a bubble: it is an
excerpt from somewhere in the session, and the document does not record who
said it.

A link to a group whose slot is absent (`?pane=sessions` without
`sessions`, say) shows the Summary, and the URL keeps what it asked for. So a
host that is still loading a group should pass its slot in a loading state
rather than leave it out: the link then opens the group once it arrives.

The loader and the version list are read by value: a host may pass a new
`loadVersion` function or `versions` array on each render without anything
being loaded again. A host whose loader starts answering for a different
pull request should remount the viewer, for example with a `key`.
Section history reads the earlier versions again only when the review, its
version or the set of versions it needs changes, not when the host passes a
new document object of the same version. A read that failed is tried again
on the next refetch of the document, and only for the versions that failed.

The head's compact bar is `REVIEW_BAR_PX` (48px) tall and sticks to the top
of the window from `lg` (1024px). While the panes stack the navigator bar, 48px too,
sticks under it; below `lg`, where there is no compact bar, it sticks under
the host's own sticky bar, whose height the host gives as
`--review-host-bar` (0 without one). A host should pad the page's scroll by
the bars, so that a jump does not land a heading under them:

```css
html:has([data-review-page]) {
  --review-host-bar: 53px; /* the host's phone bar, if any */
  scroll-padding-top: calc(53px + 48px + 0.5rem);
}
@media (width >= 64rem) {
  html:has([data-review-page]) { scroll-padding-top: calc(48px + 48px + 0.5rem); }
}
html:has([data-review-page][data-review-wide]) {
  scroll-padding-top: calc(48px + 0.5rem);
}
```

The section sheet and its scrim sit at `--z-sheet` (40), over the sticky
bars (`--z-sticky`, 30).

Section attention callouts show high and critical risks with evidence and lifecycle
badges, without repeating their explanation in a nested card. Medium and low risks
appear under **Risks** below **Key decisions**. Empty risk sections are omitted.

## Decision log

The decision log's timeline and feature log are drawn by
`@baum/viewer/components/decision-log` and
`@baum/viewer/components/feature-log` from the view models in
`@baum/viewer/decision-log` (`DecisionSummary`, `DecisionDetail`,
`FeatureSummary`, `FeatureDetail` and the types beside them, in the hosted
API's field names), with the pure helpers that say how a person, who decided,
a category, a feature's status, span and counts and a pull request's review
read. Like the review page, they never fetch and never decide who may read
what: the host hands them rows, details and their loading state. Used alone,
the host owns the filters, the address and which decision or feature is open;
`TimelinePage` below composes them into the page and keeps those in the
address.

- `DecisionRow` is one decision as a disclosure: time (and day with
  `withDate`), who decided, the author with their `Avatar`, the category's
  dot, an optional repository name and the summary; with `markKey`, a key
  decision wears `KeyBadge`, the inverse Key pill. Its panel holds whatever
  the host passes, usually `DecisionDetailBody`.
- `DecisionDetailBody` draws a decision's detail from a `DetailState`
  (loading, failed with a retry, missing, ready): the rejected alternative,
  its files (each calling `onFile`), pull requests, session facts and cited
  prompts. `pullRequestHref` says where a pull request opens; the link is a
  `ViewerLink`, so it navigates through the host's `ViewerLinkProvider`. A
  detail whose prompts are withheld offers no session and says
  `withheldNote` in their place (by default, the hosted reason). A detail
  marked `replaced` (a later reading of its session replaced the decision)
  first says so.
- `openSession` (`OpenSessionSource`) opens the decision's session in place,
  in two parts: `load` fetches a session by id as data only the host reads,
  and `render` draws it at the cited turn, called on every render with the
  current turn. The panel loads once per session, the first time the reader
  opens it, and keeps it while closed; another turn of the same session
  redraws without loading, and another session loads afresh. Closing the
  panel or moving to another session during a load aborts it, and a
  rejection says the session could not be loaded.
- `FeatureItem`, `TimelineHeading`, `TimelineRail` and `TIMELINE_ROW` lay out
  the feature timeline: month and day headings, a dot per feature by status,
  and each feature's card with its people, counts and up to three key
  decisions. With `panelElsewhere` the card only marks itself selected and
  `FeatureSidePanel` shows the drill-down beside the timeline.
- `FeatureDrillDown` draws a feature's `FeatureState` (loading, moved,
  archived, missing, failed or ready): its digest, then its pull requests and
  sessions without one, each a group of `DecisionRow`s. A
  `DecisionOpening` from the host says which decision is open, toggles it and
  renders its detail, and the group holding the open decision opens and
  scrolls it into view. `pullRequestHref` opens a pull request as above.
  `withDigest={false}` leaves the digest to a page that shows it elsewhere,
  `markKey` marks the key decisions, and `linkTitles` makes a pull request's
  title the link that opens it, the rest of its header still showing its
  decisions, in place of the "Open pull request" line.
- `DetailNotReady` (a detail read loading, failed with a retry, or gone),
  `FileChips`, `CitedPrompts`, `OpenSession`, `People`, `FeatureTitle` and
  `TimelineDate` are the detail's and the timeline's parts, for a host that
  lays a feature out on its own page (the desktop app's feature page).

- `DecisionFilterControls` (`@baum/viewer/components/decision-filters`) is
  the log's filter bar after the host's own scope picker, as a fragment the
  host places in its bar: the keyword search, applied 300 ms after typing
  stops; a Filters popover, its button counting the filters in force, with
  the file or folder combobox, the author, category, decided-by, feature
  status, date range and superseded and hide agent-only filters; a pill per
  filter in force that removes it; and "Clear filters". The filters are the
  `DecisionFilters` of `@baum/viewer/decision-log`, which also holds their
  address form (`parseDecisionFilters`, `withDecisionFilters`,
  `clearDecisionFilters`, the feature statuses) and API query
  (`decisionQuery`, `featureQuery`). The host keeps them and passes
  `filters`, with `onChange` (the fields that changed), `onClear` and
  `resets` (a count of clears, which also drops text not yet applied); the
  controls show a change at once, before the host hands it back. Its seams
  are `files(prefix, signal)`, asked for file and folder suggestions 150 ms
  after typing stops in the file box and aborted when the text changes, and
  `people`, the authors the host loaded (`AuthorCount`, by decisions or by
  features). `statuses` and `onStatuses` mark the Features tab: there the
  status filter is offered and the filters that pick decisions alone
  (category, decided by, superseded, hide agent-only) are neither offered nor
  counted. Hiding agent-only decisions drops and disables the Agent filter.
  `Combobox` (`@baum/viewer/components/combobox`) and `useDisclosure`
  (`@baum/viewer/components/use-disclosure`, a `<details>` that closes on an
  outside pointer and on Escape) are its building blocks, open to hosts too.

- `TimelinePage` (`@baum/viewer/components/timeline-page`) is the whole log
  page below the host's header, shared by the hosted Timeline and the local
  app's: the host's filter bar (`filterBar` is given the shared controls,
  which the hosted Timeline wraps and the local app replaces with its own
  over the same address), the
  Features and All decisions tabs when `withFeatures` (the timeline alone
  otherwise), and each tab's list. The address it reads and writes through
  `useUrlState` holds the tab (`parseLogTab`, `withLogTab`), the filters,
  the open decision (`open`, read through the host's `parseOpen`) and the
  open feature (`feature`); opening and closing replace the history entry.
  A host whose keys move through the rows names the row they are on
  (`focusedRow`), which the feature or decision marks `data-focused` for
  the host to style; `markKey` marks the key decisions among the rows; `KeywordSearch` is the shared search box.
  A shared link's row or feature scrolls into view once, a feature merged
  into another opens the one it went into, and an opened decision or feature
  the list does not hold shows above it. The host reads the lists and hands
  each as a `TimelineList`: its rows, whether the first page is loading,
  failed or ready, the cursor, the next page's status and `loadMore`, an
  optional `sentinel` the page places at the list's end for a host that
  loads on scroll, the order (a ranked search reads as one list, best match
  first) and `reordered` (said at the end with `reorderedNote`), and
  `pending` to show it stale. The page asks `readDecision` and
  `readFeature` for details, each once until `revision` changes (an open
  detail stays shown until the newer read answers), and
  `readPeople` for a tab's authors, keeping each tab's list (a host whose
  `filterBar` draws its own filter leaves it out). Decisions group
  by local day (`decisionSections`) and features by month and day of their
  last activity (`featureHeadings`, which skips a feature with none); on a
  screen at least 96rem
  wide the opened feature sits in `FeatureSidePanel` beside them. The host
  says what an empty, unfiltered list says (`noFeatures`, which gets the
  switch to All decisions, and `noDecisions`), may put its own lines above
  each list (`featuresIntro`, `decisionsIntro`) and draw the first page's
  loading (`loading`), and sets the padding of the tabs and body
  (`tabsClassName`, `bodyClassName`). `repository` names the repository of
  rows that name none, and `repositoryLabel`, for a log of several, how a
  row names its own.

`Avatar` (`@baum/viewer/components/avatar`) draws a person's picture, falling
back to their initials when there is none or it fails to load.

## Syntax highlighting

`CodeDiff` colours the code in a file's hunks by the language of its path
(`src/highlight.ts`), and so does the Files pane in `ui/` (its `PRFileDiffBody`
calls `useHighlightedHunks` on its parsed hunks). Neither tokenises what it
does not draw: a `CodeDiff` file folded from its header, a closed Files card or
a large diff still collapsed behind its placeholder. Both render a line through
`HighlightedText` (`@baum/viewer/components/highlighted-text`), which wraps
each token in an inline span inside the existing code cell. It highlights in
the browser only: the server render and the first client render are the plain
text, exactly as before, and the colours replace it once they are ready, with
no change of layout. Each hunk's old side (context and removed lines) and new
side (context and added lines) are tokenised separately, so a comment or string
that starts on an unchanged line is coloured on both the removed and the added
lines that follow it. The text is never altered; a line whose tokens do not add
up to it renders plain.

- **Languages** are a fixed allow-list, picked by extension or file name
  (`languageForPath`): TypeScript, JavaScript (JSX, TSX), JSON, Go, Python,
  Rust, Java, Kotlin, Ruby, PHP, C, C++, C#, Swift, SQL, shell, YAML, TOML,
  Markdown, HTML, CSS, SCSS, Dockerfile, Makefile, Protocol Buffers, GraphQL,
  Vue and Svelte. `languageForFence` maps a Markdown fence's info string
  (`ts`, `golang`, `shell`, `yml`, case-insensitive, first word) to the same
  set. Any other file renders plain.
- **Loading.** `shiki` and each grammar are reached only through dynamic
  `import()`, so a host's bundler splits them out of its initial bundle, and
  only the grammars a page shows are fetched. The engine is shiki's JavaScript
  regex engine (no WebAssembly). The synchronous exports of `highlight.ts` do
  not load it.
- **Off the main thread.** Shiki runs in a module Web Worker
  (`src/highlight.worker.ts`), one text at a time, so a large file never holds
  the page; the host's bundler emits it as its own chunk, and it loads under a
  `default-src 'self'` policy. An aborted text the worker has not started is
  dropped. Where no worker can run (tests, a server render) or it fails to
  load, the page tokenises itself, yielding between texts.
- **Grammar fixes** (`src/highlight-engine.ts`). Go's rule for a struct's
  fields on one line backtracks exponentially in the JavaScript engine on a
  line where a `{` is followed by words and no closing `}` before a quote,
  as in a doc comment naming `Type{Field}`: one such line took over 6 s. It is
  swapped for a rewrite that matches the same text and gives the tokens
  Oniguruma gives for the original (checked on 300 Go files). A test fails if
  a shiki upgrade changes the rule, so the rewrite is redone, not dropped.
- **Colours** are CSS variables, `--syntax-*` in `src/palette.css`, derived from
  the shared hue families for each theme. A host restyles the code by overriding
  them. Changes to the bases or mixing recipes require contrast review on the
  card and on added and removed row tints.
- **Fallbacks.** Diffs over 3,000 lines or 200,000 characters
  (`MAX_HIGHLIGHT_LINES`, `MAX_HIGHLIGHT_CHARS`), unknown languages and any
  failure to load or run the highlighter render plain.
- **Colour swatches.** A colour literal in a line gets a small square of its
  colour before it, over a checkerboard so a translucent one shows as such
  (`src/code-colours.ts`, drawn by `HighlightedText`). The literals are hex
  (`#rgb`, `#rgba`, `#rrggbb`, `#rrggbbaa`) and the CSS colour functions
  (`rgb`, `rgba`, `hsl`, `hsla`, `hwb`, `lab`, `lch`, `oklab`, `oklch`) with
  only literal arguments; named colours are not, as `red` is as often a word.
  Hex inside a word, an HTML entity or a URL, and a CSS id selector spelt in
  hex digits (`#fade {`), is not a colour. A hex of digits only is an issue
  number as often as a colour, so it counts only where the tokens show code
  that is not a comment, and a four-digit one (`#1648`) never does. The
  swatch holds no text, so selecting and copying the line give the code as
  written, and it shows in plain lines too.
- **CSS custom properties.** A use, `var(--brand)`, gets the swatch of the
  colour `--brand` resolves to, and a definition whose value is neither a
  literal nor a `var()` (`--ink: color-mix(…)`) gets one before its value.
  A view resolves the names its lines use or define with
  `useColourVariables(lines)` and provides them through the
  `CodeColourVariables` context; `CodeDiff`, `Markdown`'s code blocks and the
  desktop app's whole-file view do. The definitions are the view's own lines
  first (`CodeDiff` lists added and unchanged lines before removed ones, so a
  changed property shows its new colour), then the repository's, which a host
  provides through `RepositoryColourDefinitions`: the desktop app reads them
  from its daemon (`GET /api/css-variables`, every style file at the head),
  so a name defined in a file the page does not show resolves too. A name
  defined twice keeps its first definition; with several themes, that is
  usually the light one. The first render resolves literals and chains of
  `var()` only (`resolveStatically`), the same on the server and the client.
  After it, before the page is painted, the browser computes the rest
  (`resolveInPage`), again only when the lines' text changes, not when a
  view builds the same lines anew, so the swatches never flicker: the definitions
  go on a hidden element, each name is read as a child's computed
  `background-color`, so `color-mix()`, named colours and anything else CSS
  can write resolve, and the element is removed. A name a definition uses
  but nothing defines is set to `initial` there, so the page's own custom
  properties never fill it in. A value that can name a resource (`url(`,
  `image(`, `@import`, escapes) is left out.
- **API.** `useHighlightedHunks(path, hunks)` returns the tokens per hunk and
  line, or null; `highlightCode(code, lang, signal?)` returns the tokens per
  line of one block, or null (also when `signal` aborts).

`Markdown` highlights fenced code blocks the same way. A fence whose info
string `languageForFence` knows (the `language-*` class that survives
`rehype-sanitize`) renders through a small client component: the plain text on
the server and the first client render, then the coloured spans once
`highlightCode` resolves. Results for earlier content of the block, or for an
unmounted tree, are dropped, and tokens that do not add up to the source leave
the block plain. The `<pre>` and `<code>` markup and the block's text are
unchanged. Inline code, fences with no or an unknown language, blocks over the
limits and blocks holding raw HTML elements render as before. Text reaches the
page only as React text children, and colours only as `var(--syntax-*)` or,
for a swatch, a custom property holding either a colour literal whose
characters the swatch's pattern limits to hex digits, numbers, units and
separators (no `url(`, quote or `;`), or a colour the browser computed, so the
highlighter adds no path for contributor markup.

`Markdown` parses raw HTML into sanitized elements, as GitHub renders a
comment. With `html={false}` it skips that step and raw HTML prints as the
text it is, for prose that names tags rather than containing them. With
`reading` it sets long text read on its own: headings in the heading font with
more room above than below (a top-level one ruled off), body-size code spans
that break after their slashes, grey list markers, lists spaced by depth, and
tables with their cells at the top and a header on a fill. Code everywhere
sits on `--code-fill`, a faint tint of the text that reads the same on any
surface and in the dark theme.

Inside the review workspace, `Markdown` reads the shown review's hunks
(`ReviewHunksProvider`, pooling the current and any historical version). A
known hunk ID in the prose, bare or as a whole code span, becomes a chip
naming its file and first line (`ui-state.tsx:42`, the full path in its
tooltip) that opens the file view there, or the diff on GitHub when the file
view cannot. The same pass (`reviewRefs`, `ReviewRefsContext`) links the other
IDs from the snapshot whose prose is displayed, separately in each comparison
pane: a risk, evidence, decision or section ID
(`(rsk|ev|dec|sec)_…`) as a chip with the risk text, claim or section title,
truncated, that opens the section and scrolls to the item through
`ReviewJumpContext` (the workspace provides it; elsewhere the chip is plain); a
check (`check_run:N`, `status:N`, or its indexed ID) as its name and conclusion,
toned as the Checks list tones them, linking to its run; a review thread
(`PRRT_…`) as `file:line` and open or resolved, linking to it; `comment N` or a
code span of a comment's number as "Comment by author", linking when the index
has a URL; and a session UUID as its title, opening the session when the host
lists sessions. Links into another repository are dropped as everywhere else. The app's Up next panel sets the same provider for the review
it previews, where every chip opens the diff on GitHub. Unknown IDs, link
text and code blocks stay as written, and without the provider nothing
changes. The pass runs after sanitising, so a
comment's own markup cannot create these links.

A host can put a row under a hunk of a `CodeDiff` file with `afterHunk`.
The row spans the table in the page's own font, only for a hunk the host
returns something for. The app's overview tabs pin notes there. A line
marked `focus` carries a bar, bold line numbers and the screen reader label
"Highlighted line". In a full diff the hunk's other lines are dimmed.
`foldable={false}` drops a file's fold chevron for a host that folds the
lines itself. `codeDiffHunk` (`patch.ts`) turns an indexed hunk's diff
into a `CodeDiff` hunk.

For an excerpt, pass `excerpt="diff"` or `excerpt="source"` to
`CodeDiffTable`. Both keep surrounding lines legible and indent wrapped
lines. For source, pass just the resulting lines. The table then shows
only their new line numbers.

## Schema

The document types in `src/review-document.ts` mirror
[`../schema/review-1.json`](../schema/review-1.json) by hand; the schema is
canonical.

## Standalone app

`app/` is a single-page app that renders one review document with
`ReviewViewer`. It is a reference integration for `internal/viewserver` and
viewer tests; the desktop uses the shared components in its local app. The
standalone CLI launcher is no longer available. It talks only to the
page's own origin:

- `GET /api/document` returns the `baum.review/1` document.
- `GET /api/events` is a Server-Sent Events stream. A `document` event means
  the document changed, so the app fetches it again and keeps the URL, and with
  it the selection. Other events are ignored.
- `GET /api/sessions` lists the sessions and commits linked on this machine,
  and `GET /api/sessions/{id}` one linked session's transcript, asked for
  only when that session is opened.
- `GET /api/commit?oid=<sha>` returns a linked commit's message body and
  changed files, and `GET /api/commit-patch?oid=<sha>&path=<path>` one of
  those files' patch, as `/api/patch` answers; both are 404 for a commit
  `/api/sessions` does not list or a file that commit did not change. The app
  passes them to `commitsSlot` through `createCommitLoaders`.
- `GET /api/patch?path=<path>` returns `{"patch": "<unified diff>"}` or
  `{"patch": null}` for a file the document cites, from the clone on this
  machine, masked as the document's stored hunks are; `&version=<n>` asks for
  that saved version of the pull request instead, between its own commits.
  The app passes `hunkPatches` to `ReviewViewer` (see `createPatchSource`
  in `app/local-patches.ts`) so cited code whose excerpt the document left out
  shows the diff when its evidence is opened. A locally saved review leaves
  out every excerpt, and its hunks' `github_url` too, which the server derives
  before serving it; the viewer needs neither. It asks once per version and
  path, without `version` for the document's own, turns a null patch, an
  unknown path or version or a body that
  is not an answer into no patch (the excerpt keeps its link to GitHub), and
  forgets a request that failed or got a server error, so opening the excerpt
  again retries. The summary shows excerpt and file counts immediately; line
  additions/deletions appear only when every cited excerpt is available, so
  missing patch data never appears as zero changes.
  The excerpts' diff is drawn from the first time the evidence is opened and
  stays mounted after it is closed, so a section citing many hunks holds no
  hidden code rows until a reader opens one; browser find does not match code
  in evidence that was never opened.

The app follows the system colour scheme, keeps the reader's place in the
URL's search parameters, and has no file picker, no upload and no requests to
any other host.

`pnpm build:app` builds it with Vite into `../internal/viewer/dist`, the Go
package that embeds it. That output is not committed: only a release commit,
the commit a `v*` tag points at, carries it, so `go install` of a tagged
version needs nothing but Go (see `scripts/release-commit.sh`). Elsewhere, run
`just viewer-build` from the module root before building a binary whose
viewer works; one built without it answers each page with a note saying so.
`just viewer-build` runs `pnpm build:app`, and `just viewer-fresh` fails when,
on a release commit, the built app differs from a fresh build, as CI does. The build writes
no sourcemaps, and two builds of the same source are byte-identical.

## Development

Repository checks run in Docker with `just viewer::check`, and the browser
tests with `just viewer::e2e`, from the repository root. The recipes install
dependencies in the shared `ui-test` service, which also holds Chromium, and
preserve `BAUM_DEV_CPUSET`. `just viewer::pnpm exec playwright test e2e/<file>`
runs one spec. The pnpm commands below describe in-container
commands; standalone consumers require Node.js 24 and pnpm.

```sh
pnpm install
pnpm check            # lint, format check, typecheck and unit tests
just check            # the same, through this directory's justfile
pnpm format           # format with Biome
pnpm build:app        # build the standalone app into ../internal/viewer/dist
pnpm test:unit:watch  # watch the unit tests while editing
pnpm test:e2e         # browser tests of the standalone app (Playwright)
just e2e              # the same, through this directory's justfile
```

Unit tests use Vitest and sit beside the code they cover; fixtures live in
`test/`. The tests run with the locale forced to en-US, since the formatters
follow the runtime locale. `src/components/review-viewer.test.tsx` renders
`ReviewViewer` with the schema's example document
(`../schema/review-example.json`) alone and with an earlier version to
compare. `app/app.test.tsx` renders the standalone app against a mocked `fetch` and
`EventSource`. `src/typography.test.ts` fails on a font size outside the type scale
in `viewer.css`, and `src/dependencies.test.ts` on a shipped module importing
a package that is not a peer dependency.

### Browser tests

`e2e/` holds Playwright specs that drive the standalone app in Chromium.
`pnpm test:e2e` builds the app from source into `e2e-dist/` (not the committed
bundle, so a stale one cannot hide a failure) and starts `e2e/server.ts`, a
small stand-in for the reference viewer host. It serves the built files with the same
security headers as `internal/viewserver` (the content security policy is kept
equal to its `contentSecurityPolicy`), `GET /api/document` with the schema's
synthetic example (`../schema/review-example.json`), a quiet `/api/events`, `/api/sessions` answering that no sessions are
available, and `/api/patch` answering no patch for a path the document cites (404 for any other, as `viewserver` does). Opening the page as `/?csp=off` serves it without the policy, which `untrusted.spec.ts` uses so that sanitization is tested on its own rather than masked by the policy. The suite needs no Go binary
and no hosted API. A spec changes what one page sees with `page.route`
(`serveDocument` and `serveSessions` in `e2e/fixtures.ts`), so specs stay
parallel.

The browser suite keeps the standalone host's integration seams: loading the
built sample under its security policy, load/retry recovery, URL navigation with
Back/Forward, the mobile rail, lazily fetched clone patches and transcripts, and
hostile Markdown/HTML and diff text rendered safely. Component and unit tests
cover block rendering, checks, context links, fallback states, themes and the
selection/version decision matrices. Add a browser test only when the failure
needs browser behavior or crosses a host seam; avoid rendering and copy checks
already covered below that boundary.

Fixtures are synthetic: the schema's example, `e2e/local-sessions.ts` for the
local session answers, and documents the specs edit from the example. The
hosted app's integration with the viewer stays covered by `ui/e2e`.

Attachment resolvers may receive the rendered document as a second argument,
so a host whose captures are version-scoped can serve each comparison pane’s
images from that snapshot. Existing one-argument resolvers remain supported.

An indexed image may also carry native-session `origins`, with its owning
session and prompt/turn, tool call, optional child session and timestamp.
The image UI labels human-supplied images separately from agent tool results
and offers the owning prompt through the host's source opener, including in
the full-size dialog. Session-only images have no `source_url`; their image
blocks cite an attachment ID. Old description-image records remain valid.
Identical image bytes can retain both PR-description URLs and several session
origins while sharing one stored image.

Description images and prompt images open in one viewer
(`components/image-viewer`). It opens as large as the screen allows, enlarging
an image past its own pixels, and keeps the image's proportions. Any edge or
corner of the image drags to scale it, up to that fit; the corners carry a
visible bracket so people find it. The dialog stays centred as it resizes.
Until a drag, and again after "Fit to screen", it refits when the window
changes size. The size dragged
to is remembered in `localStorage` as a share of that fit, and later images,
of any shape, open at the same share. Its "Fit to screen" control returns to
the full fit and forgets the share. A click on the backdrop, the close control
or Escape closes it.

An indexed attachment whose `content_type` is `video/…` (local desktop reviews
only) draws as a muted `<video>` with native controls that loads only its
metadata and plays when clicked, sized by its `width` and `height`, with no
full-size dialog. A clip with neither a caption nor alt text is labelled by
the description heading above it. A clip that fails to load is marked
unavailable and can be retried like an image.

The local multi-repository app in [`../app/`](../app/README.md) consumes the
same public viewer components and uses the exported `local-sessions` and
`local-transcript` parsers for the local server’s redacted answers.

Review part headers wrap their controls below the label when space is tight;
wide surface-filter strips scroll within their own bounded container so the
Summary never widens a narrow page.

## Source chips

A judgment's sources read as chips that say what they are: "From the PR
description" (with "§ <section>" when a heading is cited), "From commit
<short sha>", "From #<number>" for another pull request, and "From <author>'s
review" or "From <author>'s comment". A chip the host or the viewer opens
stays in the app (see the source opener above); one that still leaves for
GitHub carries the leaving mark.

On review pages, `]` toggles the right-hand Details/Activity pane: its saved
fold on wide screens, or its sheet on narrow screens. Text fields and open
dialogs keep the key. A host that keeps `]` for itself passes `sidePaneKey="Control+]"`, and the pane then takes Ctrl+] instead (the desktop app does). A host’s forced fold remains in force. Opening the pane
with `]` focuses the pane itself, drawn without a ring, so it has the keys
(as a click in it gives them): while it does, `h` and `l` step through its tabs
(wrapping, as the arrows do on the strip), and from a focused tab move the focus with them, and Esc blurs the focus, giving the keys
back to the review. Text fields and menus in the pane keep them.

`[` folds or unfolds the rail of sections on the left on wide screens (only
where a host's `places` let the rail fold), or opens and closes its sheet on
narrow screens, leaving the focus where it is. Text fields and open dialogs
keep the key.

Continuation summaries and standalone system-reminder turns are collapsed by
default to a labelled disclosure with their turn number and time. Expanding
retains the full prompt and agent activity. Real agent replies and work remain
visible outside the disclosure; normal user prompts remain visible.
