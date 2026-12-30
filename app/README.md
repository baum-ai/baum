# Local application

For desktop UI development, run `just desktop::dev` from the repository root
on Linux in a Wayland or X11 session. The native app and shared daemon run on the
host; Vite and frontend dependencies stay in Docker. Changes to the daemon-served
app and `../viewer` hot reload without rebuilding Go or the shell. See
[desktop development](../desktop/README.md#development).

A hidden window or closed tray panel makes no requests and repaints nothing,
daemon events included: they only mark what is stale until the window shows
(`createEventGate` in `src/reload-events.ts`).
Every timer that refreshes data or relative times (`useNow`, the plan usage,
review, repository, updater, transcript and GitHub connection polls and
the tray panel's refresh) runs through `useVisibleInterval` in
`src/visible-interval.ts`: it pauses while `document.hidden` and runs once when
the page becomes visible again. The polls that schedule each read after the last
(analytics, job transcript, checks) use `visibleTimeout`, and the tour's layout
measure uses `visibleInterval`, from the same file. The entry points call `trackHidden`, which sets
`data-hidden` on `<html>` while hidden; the viewer stylesheet pauses every
animation then.

`api/index`, `api/prs` and `api/document` carry an ETag. The app keeps the
last answer of each path, up to 16 in all (`request` in `src/api.ts`), and asks
again with `If-None-Match`; a 304 returns the kept object itself, so an
unchanged snapshot sets no new state. Every daemon answer the app polls is
`no-store`, so none goes through the webview's HTTP cache: WebKitGTK 2.50's
cache path leaks memory in its network process.

`pnpm build:profile` builds the same pages for profiling: with
source maps, React's profiling build, and a collector, `window.__baumPerf`
(`src/perf.ts`, `src/perf-collector.ts`). `__baumPerf.snapshot()` returns, as
JSON, what it recorded since the page opened or since `__baumPerf.reset()`:

- each navigation, with `content` (the first frame after React committed with
  no `LoadingStatus` on screen) and `settled` (as content, with no request in
  flight). Only the latest navigation completes: one left before it settled
  is marked `superseded`, and a redirect (a replaced history entry) continues
  the navigation on its way;
- each key press and click, with `duration` from the input to the frame drawn
  after it, `delay` before the first listener ran and `processing` until the
  window's own listeners ran after React's;
- the gaps between animation frames, bucketed, and those over 50 ms;
- commits per `<Profiled>` region (`app`, `sidebar`, `main`, `session-panel`),
  each tagged with the page shown;
- requests made with `fetch`, to their headers, without the secret namespace;
- the scenario's own `__baumPerf.mark(name)` markers, the DOM's element count
  and, where the engine has it, the JS heap size.

`__baumPerf.progress()` returns just the latest navigation and how many
interactions were recorded, without copying the rest, for a scenario to
wait on (`just desktop::profile`, [desktop](../desktop/README.md#profiling)).

It measures by hand rather than with the Event Timing or Long Tasks APIs.
Every other build leaves it out, and fails if `__baumPerf` reaches a
chunk.

The desktop app's own screens are React too: `setup.html` mounts
`src/desktop/setup.tsx` and `connecting.html` mounts `src/desktop/connecting.tsx`,
with typed native IPC and the same Vite, TypeScript, lint and test pipeline. Setup,
connecting and tray screens use the viewer palette that the local app uses and
follow the active colour theme (`src/desktop/follow-theme.ts`, below).
Setup has a decorative leaf banner just above its step label, using the
transparent Discord artwork in both themes. Its width is capped so leaves stay
visible on large screens, and it follows the form on tall windows. It is static,
fades into the page and leaves the step controls in place. On short windows the
setup form scrolls above the Back and Continue controls, which stay visible.

Desktop UI colors are defined in `../viewer/src/palette.css`. The inbox,
sessions, settings and charts reuse its semantic tokens, in
markup through the palette utilities in `../viewer/src/palette-utilities.css`
(`text-secondary`, `bg-surface-card`, `border-subtle`). Stumpy's
fixed illustration colors live with the component in
`../viewer/src/components/stumpy-artwork.ts`; the log mark and native icon
generator reuse them. Fixed vendor logo colors live in
`../viewer/src/components/brand-artwork.ts`. `pnpm lint` rejects color literals
and Tailwind color utilities outside the UI palette,
`../viewer/src/themes/*.css` and those two artwork modules.
The default UI palette has nineteen explicit base colors shared by light and dark mode;
its neutral ramps, status backgrounds and interaction shades are derived mixes.
A custom colour theme is a base (`light` or `dark`) and overrides of the
palette tokens in the allowlist in `src/theme.ts` (the same list as
`themes.Tokens` in `internal/themes`; seeds such as `--color-paper` recalculate
the shades built on them, roles such as `--surface-page` replace one result).
The light and dark slots each name a theme (the built-in default when none is
chosen) and the `theme` setting picks the slot in use, System following the
operating system. `src/theme.ts` applies the active theme to the document root:
`data-theme` and `color-scheme` follow the theme's base (so a dark theme in the
light slot gives `data-theme="dark"`), and its tokens are set inline, which beats
the palette layers and `style.css`; tokens the previous theme set are removed.
A theme the agent proposes is previewed the same way, and `tileThemeMessage`
builds the tile protocol's `theme` message for a theme. `../viewer/src/themes/custom.css`
stays empty for a build that wants fixed overrides; see
[custom color themes](../viewer/README.md#custom-color-themes).
The desktop app's native screens (setup, connecting, tray panel) cannot ask the
daemon, so in the desktop app `PreferencesProvider` reports the saved theme (the
mode and the theme in each slot, with its base and allowlisted tokens) to the
app with `save_theme` whenever it changes, never for a preview. The screens call
`followTheme()`, which reads it with `theme_state`, applies it through
`applyTheme`, follows the system's appearance in system mode, and reads again
when the window gets the focus or becomes visible (the tray panel is one window
that stays open). Without the state it follows the system's light or dark.

`pnpm lint:palette` runs the color rule by itself; `pnpm lint` and `pnpm check`
include it, so the normal CI app check enforces it. It scans app sources, shared
viewer components, bundled HTML, native sources/configuration and SVG icon
templates. Hex colors, RGB/HSL and other literal color functions, named CSS
colors, and Tailwind's fixed color utilities are rejected with file and line
numbers. Palette variables, `currentColor`, `transparent` and derived mixes of
palette variables are allowed. An arbitrary value for a token that has a
palette utility, such as `text-(--text-secondary)`, is rejected with the
utility to write instead (`text-secondary`); so is a corner written as
`rounded-(--radius-sm)` rather than `rounded-sm`. Only palette/theme definition files and the two
specific artwork modules may define literal colors; tests and generated files
are excluded. Inbox filter color names are persisted palette keys, not CSS colors.

The multi-page production build emits every entry and assembles `../desktop/dist`
for the desktop app, where the connecting screen becomes `index.html`, the page the
window opens on; it is taken out of the daemon's copy. Every loading state uses
one component, `NineDots` or `LoadingStatus` in `src/nine-dots.tsx`, whose look
lives only in `src/nine-dots.css`. A page that reads something says which of four things it is
(`src/page-state.tsx`): waiting for its first read, that read failed (`Couldn't load jobs`,
with the daemon's message and one Retry, never an empty page or an endless wait), empty, or its
content. Retry starts a new read rather than waiting on one still under way, which
may never answer. A failed later read keeps the content shown and says so in a banner. Native dialogs
open through `useModal` (`src/modal.ts`), which gives the focus back to what opened them.
Dialog and panel dismissals use the viewer's `CloseButton`; confirmation actions
keep their Cancel buttons until finished. The keyboard shortcuts dialog keeps
its title, search field and close control visible while the list scrolls.
Every screen uses baum's bundled type from the
viewer (`../viewer/src/fonts/fonts.css`), Instrument Sans for text and Manrope for
headings, through its `--font-text` and `--font-heading` tokens. Both fonts are
under the SIL Open Font License, listed in the third-party notices. Fonts and
icons are bundled as local assets rather than requiring a network. The setup
screen keeps its bundled origin (`app://bundle`) and the commands that origin
may call; serving it from the daemon does not grant native access. Setup changes currently require restarting
`just desktop::dev` to rebuild the embedded assets.

`just local_app::e2e` checks the built app, development proxy and compiled native
setup bundle. `pnpm test:desktop` exercises setup with mocked IPC; it needs a
completed `pnpm build`. The proxy suite covers login, CSRF, event streaming and
React/CSS hot reload for the daemon-served application.

When the daemon reports organizations the sign-in cannot reach
(`organization_access`, from organizations that restrict OAuth app access), the
picker in setup step 1 and in Add repositories, and the Repositories page, show
one collapsed line with how many. Opened, it lists each organization with a
Request access link to baum's page in GitHub's settings (GitHub has no page per
organization), where a member requests approval; Check again asks the daemon to
look again. An SSO failure links to
the same page. See [GitHub access](../docs/github-access.md).

Generated reviews can show retained inline images from linked native Claude
Code and Codex sessions, including linked subagent work, alongside images
uploaded in the PR description. Human-pasted images show “Human-supplied image”
with their session prompt; tool images show “Agent tool result” and the tool
name. A reference or before-state image is not evidence that the finished
change passed a test. Images are copied into the saved review version, so
history keeps them after a native transcript is removed. Entire checkpoint
images and image paths or URLs merely mentioned in a transcript are excluded.
The review's Images part opens each copy at full size and retains its
provenance.

Setup and the app's Add repositories use the same repository picker and daemon
search. They first fetch eight top repositories, matching the visible rows, then
fetch up to one hundred more from `topRepositories` in the background using the
returned cursor. Archived repositories and duplicates are omitted. Cached top
matches appear immediately as the person types, before the 250 ms debounce.
The daemon makes a separate GitHub repository-search request, fetching up to
one hundred results and caching each normalized query for five minutes. It never
scans all accessible repositories. An empty search preserves GitHub's top
repository order. Search results merge with cached top matches and sort
by exact repository name or owner/name match, then top status, then latest push.
While a request is pending, the picker refreshes every 300 ms; matching rows can
be picked and onboarding continued immediately. Failed searches preserve cached
matches and offer Try again. Older responses cannot replace newer results.
The footer says how many more rows the list has ("12 more matches") and offers
Show more, which adds twenty rows of the same list or search. When the loaded
rows run out it asks the daemon for GitHub's next page (`more-list`), and while
GitHub has more pages the count includes rows not loaded yet: the full
accessible, non-archived total without a search, or every match of a search.
Once more rows show, the results keep their eight-row height and scroll, so
the page never moves. Nothing is picked
automatically: once the person picks a repository, the daemon looks for its local
clone and the row says where it was found or
offers to choose or clone one. A picked repository can have
no clone: its pull requests remain in Pull requests and link by repository and PR
number. Its page says **Needs a local clone**, with **Choose folder** and
**Clone it**; generating waits for a clone. Clone it shows an editable default
folder and polls the daemon's background clone, including after reopening.
Repositories come from GitHub only: without sign-in there is nothing to pick.

Repository settings apply once per repository, including one with no clone.
A repository's name in the list opens its page
(`?page=repositories&repository=<owner/name>&section=`, `RepositoryPage` in
`src/settings.tsx`), drawn as Settings is: its sections in a sand list down the
left, each with a line under its name, and the chosen one on the warm panel, with
the same keys (`useSettingsKeys`: Shift+J/K between sections, 1 to 3, j/k
through the section's controls, Esc back to the list). Esc on the list, `u`, or the back link return to Repositories. The
sections are **Reviews** (automatic reviews for this repository, decision
capture and **Review units**, setting rows saved as they change with "Saved" by
the heading, as Settings' sections are; **Review units**, under its own
subheading that says how baum picks one unit per piece of work where groupings
overlap, is a switch per unit scoper the repository runs side by side,
`unit_scopers` (when absent, agent sessions and issues and projects
on, sprints and changes off), each saying what it groups: agent
sessions, changes, **Issues** and **Projects** (of the connected issue
tracker, which their rows name: Linear, the one supported) and sprints (agent sessions
and changes say "Needs Capture decisions." while decision capture is off for
the repository, as both are made from it, or, while it is on, that they
are paused while automatic reviews are set to Never in Settings; agent
sessions also say when Extract session goals is off in Settings, as only
sessions whose goal was already read then make units; a scoper
that is on and whose last run failed says so under its row with what failed,
`GET api/units/scopers`, read with the settings and every 10 seconds), with **Sprint
length** (`unit_window_days`, one to four weeks) while sprints are on. While
issues or projects are on and Linear is not connected, a notice under their
rows says they make no units until it is, with **Connect Linear** (which starts the
same sign-in as Settings › Integrations) or **Reconnect Linear**; where
connecting cannot help it shows the daemon's message instead, with **Try
again** while the credential store is locked. With every switch off, a line
says the repository gets no units beyond stacks and the person's groups), **Prompts** (below; its line counts the custom ones and
shows an attention dot as Settings › Prompts does) and **Registration** (the local
clone, and **Remove registration**, which returns to the list). A repository not
registered, or no longer, shows "This repository is not registered" with a link
to the list.
**Change local clone** lists registrations and lets the person remove one or
choose another folder; files and saved review stores are left on disk. Keep the
clone baum should use registered. An explicitly chosen fork clone may be filed
under its matching upstream remote. A repository can be skipped without a clone.
The picker explains local discovery and, on macOS, offers **Also look in
Documents** after an explicit click. Later automatic attachments show a notice.
Setup uses the native `repositories` relay; app pages use namespaced local HTTP.
The relay permits only named repository actions and never exposes credentials.
Desktop setup requires a GitHub connection and at least one picked repository
before continuing or opening a later step from the rail. The GitHub step has no
skip action; until GitHub is connected, a note under it links to the docs for
using an existing token instead of signing in. Adding the baum CLI to the terminal and connecting agent hooks
remain optional; the app runs its own CLI to start the daemon.
The onboarding agent picker offers Claude Code and Codex. A line under
Reviews and extraction and under Fixes says what each agent does, and a single
note below the card explains that the agent and model can be customised per
task in Settings, and automatic reviews per repository.
Missing agent CLIs are marked Not installed and cannot be selected; one that
reports no sign-in (`signed_in` false from `baum hooks status`) is marked Not
signed in, stays selectable and says how to sign in. A saved
choice is kept only if detected; otherwise setup chooses an installed agent,
preferring Claude Code. When neither is detected, setup shows official install
guides and Check again, and waits for an agent before advancing to the final
step. Rechecking selects a newly installed agent without reloading setup. A
failed detection offers a retry rather than claiming nothing is installed.
Onboarding sets two models: one for reviews and data extraction, and one for
fixes, which defaults to Same as reviews. A model starts at Agent default, no
saved model, which the agent runs as its own default. Each compact model row includes an
effort selector, using the model-specific CLI levels documented in
[desktop setup](../desktop/README.md#model-effort-choices). Default effort
leaves the level to the agent; other and custom models, and Agent default,
offer Low to Max. Changing a model
clears an effort it does not support. A fix agent that is no longer installed
falls back to Same as reviews. The native setup bridge saves the review and fix
choices, and saves extraction as the review choice only when onboarding
changes it, so an extraction setup made in Settings survives an untouched
onboarding.

The baum daemon serves this React single-page app from its embedded assets;
the desktop app opens it from the launch URL in the daemon's
`credential.json` (see "Local daemon" in ARCHITECTURE.md). It uses only the
authenticated local server: no hosted baum API, account or login.
The server's own bootstrap page at `/` removes the launch capability from the
address, exchanges it for an HttpOnly cookie scoped to a secret
`/s/<namespace>/` path, and replaces itself with that path. The app is served
only there, so it never sees the capability and only confirms the session with
`api/health`.

Every URL the app builds resolves under that namespace: `appBase()` in
`src/api.ts` takes the first two segments of `location.pathname`, and API
requests, the `api/events` stream, attachment images and in-app links are
built from it. The server rejects the cookie on unprefixed `/api/...` paths,
so an absolute `/api/...` URL fails with 401. Vite builds with `base: "./"`,
so the bundle's own assets load relative to the page. Navigation keeps the
path at the namespace root and changes only the query string (`?page=jobs`,
`?clone=…&pr=…`), so a reload or a copied link opens the same view and the
server needs no fallback route.

The tour's sample project is served under `sample/` within the namespace
(`internal/sampleapp`), and `appBase()` keeps that segment, so the whole app
runs on it unchanged. The tour moves there, with a reload, for its first run
and later when the person's own index has no pull requests, and back when it
closes. There `SampleGuard`
(`src/sample.tsx`) turns the daemon's refusal of a change (its
`X-Baum-Sample: refused` header) into a toast and holds back links out of the
app; elsewhere it does nothing. Its pull request pages link the sample's own
sessions, from its home folder (`LocalAPI.Sessions`), never this computer's,
with the decisions captured from them. In the sample the tour's Inbox stop
picks the person's own pull request, written with their agent, so Next opens
that one.

Buttons the tour's copy names, such as **Ask** or **Focus session**, are drawn
as those buttons but are not controls: the pointer neither hovers nor presses
them. The welcome fits the viewport and makes room for its controls in short
windows by shrinking the illustration. The review step keeps the action bar
clear by using the space below or above it. If a card's copy needs more
space, it scrolls between the heading and the navigation buttons and can take
keyboard focus.

The PR page reuses the same `@baum/viewer` `ReviewViewer`, header, section/risk
navigation, version menu/comparison, Markdown/code renderers, session cards,
commit panes, tokens and system theme as the current hosted PR page. Its host
adapter supplies local document, history, attachment, patch and redacted session
sources through the same slots as the hosted PR route. A commit opened alone
in the rail's Commits (`?pane=commit&commit=<sha>`) leads with its own subject,
under no list header (the rail leads back to the list), and shows its message body,
its totals ("+N −M across K files") and the files it changed, each file's
diff read when it is opened and drawn as the Files pane draws one: the page
passes `commitsSlot` loaders (`localCommitLoaders` in `src/review.tsx`, over
`createCommitLoaders`) that read `api/commit` and `api/commit-patch` with the
version's selector, or `api/facts/commit` and `api/facts/commit-patch` with
the facts' selector. The daemon answers only for a commit the sessions answer
links and a file that commit changed (404 otherwise); see "Local commits" in
`oss/ARCHITECTURE.md`. The whole list of commits is drawn as the app's list
rows (`withCommitRows` in `src/commit-rows.tsx`): each commit's subject, which
opens it, its short id, author and time, and the session linked to it (which
opens in Sessions), how it was matched and how confident; `j`/`k` move a row
mark through them. A commit opened alone lists its changed files as blocks
`j`/`k` move through, `Space` opening a file's diff. Hosted discussion and approvals are absent. Merging, updating a branch, re-running checks,
submitting a review, a fix the person starts (with its
replies on the review threads it addressed), and resolving a review thread the
person chose are the app's only GitHub writes (see below).

A reviewed pull request's rail and a stack's have **Files changed** too, as
GitHub's Files changed shows a change: every file the saved review's index
holds (which is every hunk of the change), each with its lines added and
removed, folded in the pane until it is opened from there or the rail
(`documentFilesSlot` in `src/facts.tsx`). A pull request's file diff is read
with `GET api/patch` for the version on screen; a stack's is its hunks'
patches from `api/groups/<id>/patch`, joined. An image or a video is shown
itself, as on a reviewed page (`src/media-change.tsx`, below).

A pull request with no saved review still shows its facts (`useFacts` and
`factsFilesSlot` in `src/facts.tsx`): what GitHub, the clone and the sessions
on this machine say about it, with nothing a model wrote. Beside the page's
own state (**Generate review**, queued, generating, failed or **Needs a local
clone**, which gets no facts), the Details tab shows its author, agents and
change size, the Activity tab its CI checks, review tools' findings and
linked sessions, and the rail its Sessions, Commits and Files changed, each
file's patch read when it is opened. The page asks `GET api/facts` with the
head discovery shows, again at each index change; the daemon reads GitHub at
most once per refresh interval for the same head and at once for a new one
(see "Pull request facts" in ARCHITECTURE.md). Sessions, transcripts, commits
and patches come from `api/facts/sessions`, `api/facts/commits`,
`api/facts/commit`, `api/facts/commit-patch`, `api/facts/patch` and
`api/facts/media`, read
against the facts the page was shown (each names their head, and a newer build
answers 404). Facts are no
version: they are never in the version menu (**Ask** is about the pull
request, so it stays). A rate limit or a failed read says so above the page,
with **Retry**; a daemon that serves no facts shows the page as before. Once a
review is saved the page shows it instead, as before.

A pull request opens on the review page described under [Review page](#review-page).

Up next's list shows a review group or stack (`api/groups`) with a shown member
as one row (`withGroups` in `src/up-next.tsx`). A stack takes the section and
position of its first shown open member in base-to-tip order, so a later
member needing a fix does not move a stack whose first member is waiting.
Other review groups take the section and position of their first member in
the action list. The members leave their own rows and nest
under it when it is opened (its chevron, or `Space`, which opens or closes it
from the group and closes it from a member, back on the group). Each member says what it waits on, since it may belong to another
section: what needs fixing ("Checks failing · Conflicts", "2 unresolved
threads", "Changes requested"), "Ready to merge", or else its kind. A stack's
member whose base branch is another open member's head (`stackBases`) is not
ready to merge, whatever GitHub's merge state, while an open member lies under
it: it waits, as "Waiting on #N", on the lowest of them, which merges first,
and stays out of Ready to merge and Merge all. A stack's members stay out of **Merge all**, as a stack merges from its
base up. The group's panel is laid out as a pull request's: the branch it
merges into ("Stacked on main"), its members' lines, files and review times
summed, a line when a group's review is missing or outdated, **Open the stack** (or group) as the default, the
same risk card with the group review's main reason, What changed from the group
review (`api/groups/<id>/document`: its summary and sections), and its members.
A stack has no group review: its panel is its overview (`StackOverview`, the
stack's page shows the same), whose risk card names the riskiest pull request
(`overview.riskiest`, with its review's score and main reason, its title
linking to its page) and whose What changed is the stack summary
(`overview.summary`), or "Summary appears once two pull requests are
reviewed." until two are, with no sections.
Their list opens and closes from its head, which counts them, landed ones
included ("7 pull requests"), and those merged (`landed`); it starts open. A
stack's members run from its base up, its landed ones first, joined by a line,
each with a dot and what it waits on ("#963 · Ready to merge", "Merged");
picking one the queue lists previews it, and the others (landed, or needing
nothing now) are shown as read.

Under its title the panel shows the pull request's facts: its head branch and
the base it merges into (`head_ref`, `base_ref`), its lines and files changed
(`additions`, `deletions`, `changed_files` from discovery), baum's time to
review (`review_minutes`) and a link to it on GitHub.
The branches and a GitHub icon linking to the pull request sit on their own
line above a compact row of counts and the review estimate, with field labels
kept for screen readers.
The panel's review summary and risk explanation render Markdown, including
code, emphasis, links and lists; section titles use inline Markdown.

The panel's rows that open to a detail (`BlockRow`) read it only once opened.
A fix lists what blocks it under What needs fixing, opened: its unresolved
review threads, its conflicting files and its failing checks. Any other pull
request lists them under On GitHub, closed: its checks, its conflict and its
unresolved threads.

The unresolved review threads (`ReviewThreads` in `src/threads.tsx`) are asked
for with `GET api/prs/review-threads` and discovery's `unresolved` count, and
again when that count changes. The daemon answers from its cache while the
count matches (see `prupdate.Cache`), so moving through the Inbox does not read
GitHub each time. Each shows its first comment's headline (at most two lines),
its author, its file and line linked to the thread on GitHub, whether it is
outdated and how many comments it has. The headline opens the thread's
conversation (`messages`, up to 20 comments), with a link to the rest on
GitHub. Each comment is rendered from its Markdown as GitHub renders it (code
blocks, `<details>` disclosures, raw HTML sanitised by the viewer's `Markdown`);
a comment over 16,000 characters, or one from an older daemon, which sends no
`markdown`, shows its plain text (`body`) instead. A thread the signed-in account may resolve
(`can_resolve`) has a **Resolve** button that posts `api/prs/resolve-thread` at
once, without a dialog, reads **Resolving…** meanwhile, and removes the thread
from the list once GitHub confirms; a refusal is shown under the thread.

A review's own thread index is a snapshot from when it was generated, so a
thread resolved after that would still read as unresolved. The review page
reads the same list (`useLiveThreads` in `src/threads.tsx`) and hands it to the
viewer as `liveThreads`, which the Activity tab, its badge and the findings
those threads carry read over the snapshot (`withLiveThreads`). A thread in the
list is open, one missing from a complete list is resolved, and one missing
from a list cut short keeps its stored state. With discovery counting none
unresolved, nothing is asked. An earlier version, a read not back yet and a
read that failed keep the snapshot. A group's review holds its members'
threads, landed members included, so the group page reads each member's list
(`useLiveThreadsOf`) and hands the viewer them as one: complete only when
every member's is, and the snapshot until every member's has answered.

The checks (`useChecks` and `PullRequestChecks` in `src/checks.tsx`) are asked
for by their row as soon as the panel shows it, open or not, with `GET
api/prs/checks` and the head commit the panel shows (`head_sha`), again when
that head changes and every 20 seconds while any still runs; an older daemon's
`api/prs/failing-checks` lists only the failing ones. They are listed failing
first, then running, then passed, then skipped or neutral, each with its state
icon, its name (a GitHub Actions job's after its workflow, as GitHub lists it:
"Web CI / check"; the daemon reads the commit's workflow runs for it), its state in words (`conclusionText`), its title when it has one
and a **Details** link (`url`). While any check fails, only the failing ones
(and any retried from the list) show, the rest behind **Show N other checks**,
which **Hide other checks** folds again; with none failing every check shows.
The daemon lists at most 100, failing first, then running (`capped`, `total`
in its answer); when GitHub reports more, the panel adds "Showing 100 of 130
checks, failing and running first" with a **See all on GitHub** link.
The same bordered rows align the icon, name and status, and actions in the
review's Activity pane, independently of the Up next panel.
The row's title carries a pill counting them out of them all (`checksCount`):
red "1/9 failing" while any fails, else red "1/9 cancelled" while any was
cancelled (GitHub counts it as failing), else amber "2/9 running" while any
runs, else green "9/9 passing", with the count by state (`checksSummary`) as its
tooltip. Cancelled checks list right after the failing ones and stay unfolded
with them. A failing or cancelled check with a
`job_id` has **Retry** when discovery says the account can push
(`viewer_can_push`): it posts `api/prs/rerun-job` at once, reads **Retrying…**,
then shows "Re-running on GitHub"; a refusal is shown under the check. The
Checks failing row has no fix of its own: the panel's fix covers the checks.

A failing check that GitHub keeps a log for (`has_log`: a completed GitHub
Actions run, with its check run `id`) has **Show log** under its status line, a
chevron toggle (`aria-expanded`) that is folded by default. Nothing reads a log
until it is opened: opening reads `GET api/prs/check-log` (`CheckLog` in
`src/checks.tsx`), showing "Reading the log from GitHub…" meanwhile. The log is
the check's last lines, at most 200 lines and 64 KiB with GitHub's timestamps
and terminal colours removed, in a monospace block at most 20 rem tall that
scrolls inside itself, opens scrolled to its end and can be reached with the
keyboard (`tabIndex` 0, labelled "Log of <check>"), with a **Copy** button and a
line saying "The end of the log" when it is longer. A check with no log, one
still running, one GitHub has no log for (it may not have run, or its log is older than the repository keeps) or one too long to show the end of shows that sentence
instead; a failed read shows its reason with an **Open on GitHub** link. A
commit status or another app's check has no **Show log** (its **Details** link
goes to the app's own page). The MCP server's `check_log` tool, which the
session panel's agent reads, returns the same tail.

The conflicting files (`ConflictingFiles` in `src/conflicts.tsx`) are asked for
with `GET api/prs/conflicts`. The daemon fetches the base branch's tip (and the
head when missing) into the clone's `refs/baum/pull/<N>/` and merges them in
memory with `git merge-tree --write-tree` (git 2.38 or newer), touching no
working tree or branch. Without an available clone it answers `no_clone`, which
the panel shows with a link to GitHub. When that merge is clean the panel says
GitHub has not caught up yet, unless the answer has `several_merge_bases`: then
GitHub will not catch up, and the panel says to merge the base into the branch
and push.
Source chips of a pull request's review stay in the app where the app has a
place for them (`openSource` of the viewer, `src/review.tsx`). The **PR description**
button in the review header (shortcut `d`) and the chip for the PR description
("From the PR description § <section>") open `DescriptionDialog`
(`src/description.tsx`), a native dialog that reads `GET api/prs/description?repository=<owner/name>&pr=<n>`
(`{"body": "<markdown>", "url": "<pr url>"}`, the body bounded to 64 KiB and
possibly empty; any state of the pull request; picked repositories only) on demand
rather than showing the description inline by default. It pins its header and
"View on GitHub" footer while the body scrolls, draws the body with the viewer's
`Markdown` (raw HTML sanitized as for GitHub comments), renders extracted
description images and video clips from the review's stored attachments
(opening an image full size in `ImageViewer` on click while keeping unmatched
external URLs inert), focuses the scrolling body rather than the Close button
so `j`/`k` and arrow/page keys scroll it right away, scrolls to and marks the
cited heading when one matches, closes on Escape, Close or a backdrop click
(restoring focus), and shows a failure with Retry. A chip for another pull
request navigates to its page (`?clone=<clone>&pr=<n>`, else `repository=`).
A Summary context chip for a file, whether or not the pull request changes it
(context is about the code, not the diff, and the reader stays on the page;
`openRepositoryFile` of the viewer), opens `RepositoryFileDialog`
(`src/repository-file.tsx`), a native dialog titled with the path and symbol
that reads `GET api/file?<selector>&path=<path>` for the version on screen
(`{"path", "content": "<text>" | null, "truncated": bool}`, read from the
clone at the document's head, 404 for a path the document does not cite).
It shows the file with line numbers in a monospace scroll area, coloured with
the viewer's `highlightCode` when the language is known, and scrolls to and
marks the symbol's definition (best effort, `symbolLine`: the first line that
reads as `func Name`, `func (r T) Name`, `type`, `class`, `function`, `const`
and the like, preferring one naming a qualified symbol's qualifier, else the
first line holding the name as a whole word). A file of up to 1,000 lines
draws every line, so a selection can copy all of it; a longer one draws only
the lines in and near the scroll area's view (`@tanstack/react-virtual`),
each one row of the height the first drawn row measures, in a list as tall as
every line and as wide as the widest, so the scroll bars do not move as it
scrolls. A selection there copies only the lines drawn. It shows "This file has no text
to show" for a null content, a "Truncated" note past 512 KiB, a failure with
Retry, and a "View on GitHub" link. The group page opens its context chips'
files the same way, from `GET api/groups/<id>/file?version=<n>&path=<path>`,
read at the review's head (its top member's), with the same guard: a path the
group's document does not cite is 404 (`locallink.CitedFiles`, which reads a
baum.review/1 `summary.context` and a baum.review/2 `context.<part>.files`).
A draft shown
before the first version keeps the chips' former behaviour: a changed file
opens the Files pane, others GitHub. A
commit chip selects the commit in the Commits group when the pull request lists
it. Comment chips and the group page's chips still go to GitHub. The route is
registered in `LocalAPI` next to the other `api/prs/` reads, and
`TestLocalAPIRoutesPullRequestDetailsToUpdate` covers it.

A pull request with a merge conflict (`merge` is `conflict`), failing checks
(`checks` is `failing`) or, on the person's own pull request
(`authored_by_me`), unresolved review threads (`unresolved` above 0) or a
review that requests changes (`review` is `changes_requested`, even with no
unresolved thread: its summary is the agent's task) offers a fix, labelled by what it fixes: **Fix conflicts**, **Fix CI**, **Fix review
comments** or a combination such as **Fix conflicts, CI and review comments**
(`fixLabel` and `fixName` in `src/api.ts`). It is offered only when the pull
request is open, is not a fork,
discovery says the signed-in account can push to the repository
(`viewer_can_push`) and the repository has a local clone. The PR page puts the
button first beside the version menu, Pull requests offers it in the row's
menu, and the Inbox's card offers it as its action; `f` presses it on each. Any of them starts the fix at once, with no dialog and no cost
estimate: `fix` in `src/app.tsx` posts `POST api/jobs` with
`{"items":[{"clone","pr","kind":"fix"}],"mode":"single"}` (`startFix`), and
the button reads **Starting…** (in a Pull requests row, **Fixing…** beside
its review) from the click (the app's `fixStarting` set) until the job arrives. The daemon checks GitHub again and runs it with the
fix agent Settings chooses, else the review's harness and model. A fix it refuses answers `409` with
`blocked_reason` (fork, no push access, unsupported harness, nothing to fix),
which `request` turns into the reason in words (`jobReasonText`); the app
shows "Couldn't start the fix: …" where it was asked for: under the PR page's
header, in the Inbox panel, or below Pull requests.
The fix is a job like a review: the Jobs list tags it with the fix's name
and, once done, links the pushed commit and keeps the thread replies and the
agent's summary behind one fold (**What the agent did** when no thread was
answered); the PR page shows its phase with **Cancel fix**, then
the pushed commit or the failure in words, and the button reads **Fixing…**
meanwhile. Both summarise the replies on review threads ("Replied and
resolved 3 of 4 threads", from `thread_outcomes`) and list each thread's
outcome with the agent's summary (`FixDetails`). `reviewJob` ignores fix jobs and `fixJob` finds them, so a fix
never shows as a review being generated. The daemon polls discovery after a
push, so the new head appears without a manual refresh.

A fix used to be made from an answer of the earlier Ask (**Fix this**). Neither
the app nor the daemon starts chat-based fixes anymore: the session panel's
agent changes the pull request's checkout itself. A historical job made so keeps
its name, “Fix from this answer” (its `fix.chat` is the conversation's id), and
its refusals (`chat_unavailable`, `chat_changed`, `chat_outdated`) still read in
words.

The Jobs page lists a repository's first build of changes (`kind:
"feature_build"`, `pr` 0) tagged "Changes build" beside its repository, with no link; it
starts at once when asked for, like any other run.

Every job has a page, `?page=jobs&job=<id>` (`JobPage` and `JobTranscript` in
`src/job-transcript.tsx`), which a Jobs row opens (its menu still opens the
pull request or group). Under the job's state it lists what the daemon keeps:
kind, repository, pull request or group, branch, head commit, review version,
who or what started it, when it was queued, started and finished, its run
time, agent and model, model calls and repairs, sections published without
details and the job id; then a fix's thread replies, open, and its usage.
Fix, question, review and details jobs keep the agent's transcript (a build of
changes does not). A review's has every model call it made, each marked by a
`call` entry named for its stage and repair ("Outline", "Details · repair 1",
"Codebase context"; "Review" for a one-pass review), and each step names its
`call`; where stages run at once their steps interleave, so a step whose call
differs from the one before it shows its call's name, and a run of tool calls
never spans two calls. The Anthropic API backend reports no steps, so its
review's transcript holds only the call marks. Jobs from before reviews kept
transcripts say none was kept. A fix can be watched live. A fix job with `has_transcript` shows
its transcript on that page, its panels in the inbox's light sand on its darker
sand: the job's phase while it runs, then its summary or failure, above the
agent's messages, collapsed reasoning, tool calls (a status mark, expandable to
their output) and errors.
The summary, messages and reasoning are Markdown, without raw HTML. Complete
JSON objects and arrays are folded under "Structured output" ("Review output"
for `baum.review/1`), with indented JSON in a bounded, scrollable area when
expanded, including in older transcripts. Long tool commands stay within the
transcript width and truncate with an ellipsis.
Consecutive
tool calls form one run (`groupEntries`; reasoning does not break it) that shows
only its latest call, with the earlier ones folded behind "N earlier tool
calls" above it. A call shows its tool once (Claude's titles start with the
tool's name) and Codex's tools as Run, Edit, MCP and Search. `JobTranscript` reads
`GET api/jobs/{id}/transcript?after=N` from 0, again at once while `more`,
otherwise every second until `done`, and follows the end while the reader is
there (`useFollowScroll`). Entries are append-only; a later entry with a tool's
`id` replaces the earlier one in place. The Jobs list, the PR page's fix
notice and Up next link to it: **Watch** while the fix runs, **Transcript**
after. A failure's `detail` (git's own words for the `signing` reason, which the
daemon checks before the agent runs) shows under **What happened**.

Earlier questions to the review's agent. Before the session panel, **Ask**
asked the agent that wrote a saved review questions in a conversation of its
own (`internal/chat`). No new question is asked; the daemon keeps serving what
was asked, by registered clone ID and pull request as for `api/versions`:

- `GET api/prs/chat?clone=<id>&pr=<n>` returns `{conversations: [{id, version,
  backend, model, seeded, created, updated, turns: [{seq, question, focus,
  answer?, job_id, state, reason?, note?, cost_usd?, cost_reason?, created,
  finished?}]}]}`, newest first. `answer` is `{answer_markdown, citations:
  [{path, start_line, end_line}], suggests_fix: {summary} | null}`, masked for
  secrets. `state` is `completed`, `failed`, `cancelled` or `interrupted` (a
  turn left `queued` or `running` reads as its job ended, interrupted when
  nothing ran it). `seeded` with a turn's `note` means the conversation started
  without the review's own context. Without the capability it answers 503
  `{code: "chat_unavailable"}`. There is no `POST api/prs/chat` any more.

Their jobs (`kind: "chat"`) stay in the Jobs list and history, called
"Question on #<pr>" with their transcripts; `reviewJob` and `fixJob` ignore
them.

`LocalReview` reads the conversations once per pull request
(`useEarlierQuestions` in `src/chat.tsx`) and, only when there are some, shows a
boxed **Earlier questions** button in the PR page's header. It opens
`EarlierQuestions`, kept in the URL as `questions=1` (an old `ask=1` is
ignored), beside the review (`.ask-layout`): a 22rem right-hand column from
72rem, where the review takes the rest and nothing is covered (under 104rem
the viewer folds its side pane to its strip meanwhile, `foldSidePane`), and
below that a modal overlay from the right edge with a backdrop (a click on it
closes it) and the review inert behind it. Escape inside it, its **Close**
button or the header button again closes it and returns the keyboard to the
button. It lists the conversations by the review version they were about
("About this review v<N>" for the version on screen, else "About review
v<M>"), the newest first, named by their first question, and shows one
read-only: no box, no actions. An answered turn draws `answer_markdown` with
the viewer's `Markdown` component (raw HTML stays text), its suggested change,
and the citations as `path:start–end` buttons. A citation inside one of the
hunks of the review on screen opens that hunk's cited lines with
`HunkEvidence`; any other shows its path and lines with a link to the file at
the review's head on GitHub. A turn that was not answered says why in words
(`turnReasonText`). **Ask in the session panel** at its foot asks about the
pull request there.

**Ask** is the session panel's (see [Session panel](#session-panel)): the
boxed **Ask** button in the PR page's header and the key `a` (ignored while
typing in a text field) call `sessionPanel.ask` with the pull request. The key `a` is in the shortcuts
sheet for the pull request page.
`t` opens a pull request's fix transcript wherever the pull request is in hand:
the PR page, the focused row in Pull requests, the selected one in Up next and
the focused job in Jobs. It opens the running fix's transcript (Watch), else
the latest run that kept one, so the key keeps working after the agent stops
and after the fix notice leaves the page. The PR page also keeps the pull
request's fix runs (`fixJobs`, newest first) one fold away under the notice
(`FixRuns`): a single line, "2 fix runs, the last 3 hours ago" ("2 earlier fix
runs" while the notice shows the latest), that opens to a line per run with
when it started, how it ended (its phase, the pushed commit, the failure's
reason) and its transcript. It lists the five newest and links the rest to
Jobs. The daemon keeps the 50 newest transcripts; an older run's link finds
"No transcript to show". A finished fix's notice has a dismiss button (×,
beside its Transcript): the notice goes and the run joins the fix runs below,
remembered in this browser (`useDismissedFixes`, the 50 latest). A running
fix's notice cannot be dismissed.

Merging: when GitHub reports read-only access to the base repository, baum leaves merging to its maintainers. Otherwise an open pull request, not a draft, that GitHub can merge (Merge state
Ready or Blocked, that is without a conflict) shows a
Merge button in the PR page header, **Merge…** in its Pull requests row's
menu, and the Inbox card's action. It opens a confirmation dialog
that reads `GET /api/prs/merge-options` for the repository's allowed methods
(merge commit, squash, rebase), preselects GitHub's default for the user and
offers only the allowed ones. "Merge pull request" posts `POST /api/prs/merge`
with the head commit the page showed, so GitHub refuses the merge if the branch
has moved. The daemon accepts only picked repositories and never retries. A
refusal (head moved, conflicts, required checks or branch protection, no
permission, method not allowed) comes back as `{code, message}` with a 409, 422
or 403 status and shows inline in the dialog, in words; on success the daemon
records the merge, so the lists drop it at once, and the dialog closes without
waiting for the reload. The daemon then re-reads the repository's pull requests
in the background and the lists reload again when that read lands.

Refreshing a page: the Inbox, Pull requests, Changes, Sessions, Analytics,
Repositories, Jobs, and a pull request's or review group's page end their bar
(the Inbox its list's head; a pull request the review's title row through the
viewer's `actions` header slot) with a
circular-arrow button (`RefreshButton` in `src/shell.tsx`). It reads what the
page shows again: the pages of pull requests (the Inbox, Pull requests, a pull
request or group) ask GitHub at once for their repositories' pull requests
(`api/prs/refresh`, by the local clone where there is one) and then read the
daemon again, one repository at a time and each such refresh after the one
before it, unless pressed again (below). A page's latest refresh names the
repositories that failed in an alert, if the page is still shown. The other
pages read their own data again, and a page whose reads an effect makes
(Changes, Analytics) settles the refresh when the read made for it ends
(`useReread`); the Changes page's lists count as read once the open tab's list
holds a read at the refresh's revision. With the Repositories picker open, the
refresh also reads the picker's list from GitHub again. Until the refresh
settles, and on the Inbox and Pull requests while any refresh from GitHub runs
and during the first read, the arrow becomes the nine-dots loader. Pressing it
again meanwhile starts it again: the refresh under way is aborted, a refresh
from GitHub drops every other one under way (on any page, as one that never
answers holds the queue and the lists' loader) and goes first, and the daemon
read starts afresh, so a read that never answers can always be retried. The
app keeps the page's refresh above the page (`usePageRefresh`, keyed by the
page shown), so a refresh under way survives the page redrawing its button, and each page's refresh runs and shows on its
own: leaving a page and coming back while its refresh runs shows it running. A
page registers its refresh also where it draws no button
(`usePageRefreshAction`), as a pull request or group while its review loads;
the key and the button press
the latest registered, so the open Repositories picker's refresh takes the
page's. `⌘R` (Ctrl+R elsewhere) is one of the app-wide keys and presses it, in
text fields too; under a dialog it does nothing. It never reloads the app: a
page with no refresh of its own, such as one still loading, reads all of the
daemon's data again, restarting a read under way. `⇧⌘R` stays the browser's
reload.

Keyboard shortcuts (`src/shortcuts.tsx`, one key table that both the handling and
the sheet read). Every page is reached from the keyboard. With the command key
(⌘ on a Mac, Ctrl elsewhere): `1` to `8` open the sidebar's pages in its order
(their modifier can be changed in Settings › General: Command, Control or
Option on a Mac, Ctrl or Alt elsewhere; the sidebar, its tooltips and the sheet
show the chosen one, and the other app-wide keys keep the command key)
(Inbox, which opens the saved inbox last shown in this browser while it
exists, else the first one, Sessions, Changes, Pull requests,
Analytics, Repositories, Jobs, Settings; digits
are read by their place on the keyboard, so layouts that shift them work),
`,` opens Settings, `K` opens **Go to** (`src/go-to.tsx`) and `R` refreshes
the page (above); letters are read by their place on a layout without Latin
ones. Back and forward
are `⌘[` and `⌘]` on a Mac and `Alt+←` and `Alt+→` elsewhere. These work in
text fields too, but not under a dialog other than the sheet or Go to, which
they close. `Shift+G` (`useGitHubKey`, GitHub Desktop's View on GitHub key)
opens the pull request in hand on GitHub: the one a pull request's page shows,
Up next's selected one or the focused row on Pull requests; a group's row has
none. The rows' **Open on GitHub** menu items show it. Go to searches the pages, the pull requests (by title, repository,
number, author or branch; what waits in an inbox first), the review groups
(kind "Review group", "Review unit" or "Stack") and the agent sessions, and, with a daemon that has inboxes, each saved inbox by its
name (opening its queue) with **New inbox** and **Manage inboxes**. There is no
Inbox page to go to, as no page shows the whole queue: every word typed must match, a label that starts with the
query ranks first, `↑` and `↓` move, `Enter` opens and `Esc` closes; it also
offers **Open the session panel** and **Keyboard shortcuts**. The sidebar
draws each page's key while Alt is held and names it in the link's tooltip and
`aria-keyshortcuts`. Ctrl with the backtick (`` Ctrl+` ``) shows the session
panel, or hides it from its composer, anywhere, and with Shift
(`` Ctrl+Shift+` ``) shows it on a new session (see "Session panel").

Tab (`useTabStops`) reaches every control without leaving the keys' model
behind. On a page it moves by place: the sidebar is one stop, on the current
page, where `↑` and `↓` move through its links, and so is each Analytics
chart, whose bars they move through; all of a page's list rows that show (not
those of the directory under a change's page) are one stop,
landing on the focused or selected row (else the first, which becomes the
focused row), so `j`, `k`, `Enter` and the row's keys go on from there, and a row's other controls stay with its keys (`x`,
⌘. for its ⋯) except a form opened in it, such as a repository's clone form in
Settings, whose controls are stops; every other control (a page bar's, a
detail pane's, a section heading's) is a stop of its own. Shift+Tab goes back,
and both wrap. In a dialog Tab goes through each of its controls, a radio
group as one, and stays inside it. A row's menu and the sidebar's inbox menu
close on Tab, with the focus back on their ⋯. With focus on a link or button
that Tab reached, `Enter` and `Space` press it; every other key still
acts on the selection, and `Esc` brings the focus back to the selected row
(or lets it go where there is none) instead of clearing the row. Rows keep
their own `Enter` and `Space`, and Settings its own keys. Nothing changes for
whoever never presses Tab: the sidebar's arrows, `Esc` back to the row and
`Enter` and `Space` pressing a focused button apply only once Tab was
pressed, until the pointer is next pressed, and a
link or button clicked with the pointer gives up its focus
(`usePointerBlurs`), so the next `j` or `k` paints no ring on it;
rows, tabs, menus, dialogs and Settings keep a click's focus, being where the
keys act. Rings show only for the keyboard (`:focus-visible`). `Esc` in a text
field gives it up, as before. On a pull request, a group, a job's
transcript, a session or a change, `Esc` and `u` go back to the page it was opened from
(an inbox, Pull requests, a group), past moves within it (the earlier
questions): each history entry the app adds records its
place and the entry it was opened from (`writeHistory`, `backToOpener`). A window
opened on the page itself goes to its list.

On Pull requests, `j`/`↓` and `k`/`↑` move a row focus through the
rows as drawn (group rows count; rows of collapsed buckets and collapsed groups
are skipped), `g`/`Home` and `G`/`End` move it to the first and last row, `Enter` or `o` opens the focused pull request or group, `x` toggles
its selection, `Space` opens or closes its peek (on a group's row, shows or hides its pull requests), `m` opens Merge and `f` starts the fix where the row offers them, `t` opens its fix transcript, `r` refreshes from GitHub at once rather than after the polling backoff,
`h`/`←` and `l`/`→` move to the previous and next tab (Open, the saved tabs, Closed),
and `Esc` clears the focus. On a pull request's or group's page, `Shift+K`
(`Shift+↑`, `←`) and `Shift+J` (`Shift+↓`, `→`) move to the previous and next
place in the review rail, as it shows
them: Summary, Changes and, while it is open, each change, Files changed,
Decisions, and Sessions and Commits with theirs while open (the viewer's
`ReviewSteps` `rail`); a folded group is one place. `Space` on a selected group
(Changes, Files changed, Sessions, Commits) opens or closes it in the rail
(`toggleGroup`). On Files changed `j`/`↓` and `k`/`↑` open the next and
previous file of the list in its order and stop at the ends. Elsewhere they
move through
the blocks of the one read (its attention, each behavior, risk or finding, a
commit's or session's card, each file of a commit opened alone, a decision,
on the Overview its summary, risk, clips, screenshots, diagram, added tiles
and each ask, in a section's Code, Tests and Docs each file and the folded
generated files,
or, in a session's transcript, each prompt and agent reply as the transcript
page moves through them: the viewer's `data-review-block`; a
block holding blocks, such as a session's card of decisions, is passed over for
what it holds), bringing it into
view, marking it and giving it the focus; a new section starts from its first.
A marked block taller than the pane, such as a long file's diff, is read
through first: the keys scroll it on by part of the pane until its end is in
view, then move on (`readThrough` in the viewer).
The first block, like a step back to the first place, scrolls the page to its
top, so the review's header shows again (`scrollToTop` in the viewer).
`Space` opens or closes the marked block's first fold (a behavior's excerpts, a
risk's details, a decision; `toggleActiveBlock`), and still presses a focused
button or link. `Enter` opens the marked block where it opens somewhere (its
`data-block-open` control, as a commit row's subject; `openActiveBlock`). The
arrows then no longer scroll the review. Sessions, Jobs, Repositories and Changes share the list keys
(`useRowFocus` and `listKeys`): `j`/`↓` and `k`/`↑` move, `g`/`Home` and
`G`/`End` go to the first and last row, `Enter` or `o` opens
the row (a session's transcript, a job's page, a repository's
settings) and `Esc` clears the focus. On Sessions the three sections are one
list and `p` opens the focused session's pull request; on Jobs `t` opens the
transcript (Watch while a fix runs); on Repositories `a` opens or closes the
picker and `/` searches it (the search takes the focus when the picker opens,
and `Esc` in an empty search leaves it); on Changes `Enter` or `o` opens the
change or opens or closes the decision, `/` focuses the search box (its
hint shows inside the box) and `[` and `]` change the view; on a change's
page `j` and `k` step through its key decisions and `Esc` or `u` goes back. In Settings, as on a
review page, `Shift+J`/`Shift+↓` and `Shift+K`/`Shift+↑` move to the next or
previous section from anywhere, and `1` to `6` jump to one. `j`/`↓` and `k`/`↑`
step through the shown section's controls; from the section list `j` goes to
the first control and `k` to the last, as `Enter`, `l` or `→` go to the first.
`Space` or `Enter` changes the focused control and `Esc`, `h` or `←` go back to
the list (`Esc` in a text field or select gives it up first, and `j` and `k` go
on from it). On a pull request or group page `j`
and `k` step to the next and previous place in reading order, as the
navigator's arrows do (`ReviewViewer`'s `steps` ref), `m` and `f`
merge and fix where the header offers them, and `t`
opens the fix transcript (its hint is on the notice's Watch or Transcript, else
on the runs' fold). On any
page, `?` (or the `?` button in Pull
requests' page bar) shows the sheet of every key, grouped by where it works
(anywhere, the Inbox, Pull requests, a pull request or group, Sessions, Jobs,
Repositories, a session or job transcript), with the current page's group
first; `?` or `Esc` closes it. It opens on the list, which the arrow and page
keys scroll; typing searches it by what a key does or by the key (`/` only
moves to the search field), and `↓` from the field returns to the list. A key
typed there never reaches the page behind the sheet. Key hints drawn
on buttons (class `key-hint`) show only while Alt, Option on a Mac, is held:
`useKeyHints` marks the document root then and clears it on release or when
the window loses focus. Every page also shows its own keys then, in one line
along the foot of its panel (`KeyBar` in `src/shortcuts.tsx`): the keys of its
group in the sheet that carry a short name, those sharing one together ("j k
move"), then ⌘. for the row menu on a list. Footer mnemonics are specific to
the current page; app-wide keys such as Go to and `?` stay in the shortcuts
sheet. The bar reads the sheet's table, so it names only keys that work. The
Inbox draws it at the foot of its list instead. The focused row has an
accent bar and a faint fill, distinct from hover and selection, and keeps it
when the focus goes elsewhere (`data-focused`); focus moves to the row's own
link, so screen readers follow, and the row scrolls into view only when any
of it is out of sight; the list's first row takes it back to the top, with
its heading. Each list (Pull requests, Inbox, Sessions, Jobs, Repositories,
Changes) keeps its focused or selected row for as long as the app runs
(`useLastRow`), and a link clicked in a row, or a row button that opens it in
place, keeps that row too, so coming back from what a row opened
(`Esc`, `u`, Back or the sidebar) lands on the same row, scrolled to the middle.
`Esc` on the list gives the row up.
Keys are ignored with Ctrl, Meta or Alt held, in text fields, selects, text areas
and editable content (checkboxes and radios still pass them) and while any dialog
is open. On a pull request or group page, `u`, or `Esc` with nothing focused,
returns to the page it was opened from (the inbox it was opened in, whose
address the pull request or group keeps as `inbox=<id>`, or Pull requests with
the filter kept; a link with no inbox goes to the first one); on a session's or job's transcript the same keys return to
Sessions or Jobs. Use Tab to reach the Analytics controls and chart bars, which
show tooltips on focus. Its window, chart and breakdown toggles are groups of
native buttons with pressed states. The Breakdown table takes focus when it overflows,
and the left and right arrow keys scroll it horizontally.

The PR page header keeps buttons at its end: **Earlier questions** when the
pull request has some, **Ask**, **Approve** for an open
pull request (see [Your review](#your-review)) and, when it can merge,
**Merge…**. The pull request's GitHub state beside the version is a
menu (`StatusMenu` in `src/review.tsx`) holding what can be done about it: the
fix (as `fixLabel` names it), **Re-run checks** and **Update branch**; with
none to offer it is the state alone, and while a fix starts or runs a live dot
says so beside it. **Regenerate review** is at the end of the version menu
(the viewer's `header.versionActions`), read "Generating review…" or "Review
queued" while one runs. It works on a merged or closed pull request too: the
daemon reviews it from its last head, though it never does so on its own. Earlier versions are read once per pull request or group
(`useVersionLoader` in `src/version-cache.ts`): the viewer's version menu,
section panes and hunk evidence share one cache, a failed read is retried on
the next call, and the latest version is never kept because the daemon
refreshes it in place. Update branch and Re-run checks (`src/unblock.tsx`)
are on the PR page, not in Pull requests: a row's menu
holds the one action its state asks for (Merge on a ready row, else Fix), and
the page is where the rest of a pull request's state is read. `canUpdateBranch` offers the first
when discovery's `behind` is true (GitHub's `BEHIND`, never for a draft or a
conflict), the pull request is open, not a fork, and `viewer_can_push` is true;
`canRerunChecks` offers the second when `checks` is `failing`, the pull request
is open and `viewer_can_push` is true. Each opens a small confirmation
(`UpdateBranchDialog`, `RerunChecksDialog`) that reads
`GET /api/prs/update-branch-options` or `GET /api/prs/rerun-checks-options`:
the first names the two branches, the second lists the failed GitHub Actions
workflow runs it will re-run and, under "Not re-runnable from baum", the
failing checks of other apps; with no failed run it has nothing to confirm.
Both dialogs put the focus on the confirm button once GitHub allows the write,
so `Enter` confirms and `Esc` cancels with no Tab needed. Confirming posts
`POST /api/prs/update-branch` or `POST /api/prs/rerun-checks`
with the head commit the page showed (labels turn to "Updating…" and
"Re-running…" in the same frame), so a moved branch is refused in words
(`{code, message}`, shown inline). A successful update stays open until Closed
because GitHub merges asynchronously; a re-run where GitHub refused only some
runs stays open and names them. Either success makes the daemon re-read the
repository's pull requests.

An inbox's queue (`?inbox=<id>` on the app root, `src/up-next.tsx`) is a split view: a list of
what waits on the person, grouped by what they do about it, beside the panel
of the selected pull request. The page uses the shared palette in both themes; its list and
panel scroll on their own. The queue takes less width below 760px so the
selected pull request remains beside it at the smallest desktop window.
Selecting a different pull request starts its panel at the top. Below
560px of available space the list stacks above the panel.
`upNext` places each open pull request in at most one kind, from discovery's
flags only: **Review** (their review is requested, or someone else's pull
request is assigned to them), **Clone** (such a pull request whose repository
has no local clone), **Merge** (theirs, `canMerge`
and no checks running: GitHub can call a head just pushed clean before its
checks are queued), **Fix** (theirs, with changes requested, unresolved threads, a
conflict or failing checks), **Update** (theirs, and `canUpdateBranch`) and
**Set up** (a merged pull request whose after-merge steps the person follows,
with some not ticked yet; see below).
The queue runs in that order, which is the order of the list's groups:
**Needs your eyes** (Review, Clone), **Ready to merge** (Merge), **Hand to
an agent** (Fix, Update, then the person's pull requests a fix agent is working
on, each with the loader and the fix's phase) and **After merging** (Set up). Within Review a saved review
ready to read comes before one being written, then the riskier first;
otherwise the lower number first. Each pull request appears once, whatever
clones hold it. Every row, a review group's too (a stack's has none), has
the dot for how baum's review stands, as Pull requests draws it
(`src/review-dot.tsx`) but smaller, at the start of the line under the title;
a row without a review has no dot and no empty slot. Its label is read after
the title. Here, unlike Pull
requests, a current review over pull request data too old to trust
(`metadataStale`) reads outdated, as a review row's panel says. After the groups, their own pull requests with nothing to do
(drafts, and those waiting on reviewers, checks or another GitHub blocker) are
listed under **Waiting**, and every other open pull request (`others`: someone
else's that neither asks for their review nor is assigned to them), oldest
first, under **Not waiting on you**. Rows of both say where the pull request
stands instead of a kind: the person's own what it waits on, others' "Draft",
"Unclaimed" (no assignee and no review requested from anyone), "Approved",
"Changes requested", "Review requested" or "Assigned" (`othersState`). Both are
waiting rows: the selection does not open on them, they have no kind's action,
and the Inbox total leaves them out.
The chip says **Waiting on review** only when GitHub explicitly requires one;
the absence of an approval is not a review requirement. A blocked merge with no
check reported and no review required says **No checks reported**. With no
known checks, review or stack to wait on, a blocked merge says **Blocked on
GitHub** without guessing the cause. Older snapshots without the review
requirement keep that neutral explanation. An otherwise unexplained GitHub
merge blocker adds **Merge blocked by GitHub** under **On GitHub**, saying when
GitHub has not supplied the reason. Known blockers keep their existing rows and
chips. **Merge** is offered beside Open, and `m` opens it, for any pull request
GitHub can merge, failing checks or missing reviews
included; only a Ready one joins Ready to merge.

A review's verdict can list steps to do after merging. The inbox record
(`steps`, by pull request key) holds the pull requests whose steps the person
follows, each with the steps ticked done by their text. A key present means
followed (an empty list, nothing ticked yet). Up next follows each of the
person's own open pull requests whose latest review lists such steps
(`after_steps` on the index entry), follows one when the person ticks a step
or merges it in the app (`followAfterMerge`), and drops the key of one that
closed unmerged. A followed pull request that is merged, with a step not
ticked, is a **Set up** item: it comes back to the Inbox and counts in its
badge, `internal/inboxqueue` deciding it the same way (state merged, key in
`steps`, a step of `after_steps` not ticked), until every step is ticked.
Archive and snooze hide it as for any item, and an archive of it is kept while
steps are left. `upNext` takes the `steps` map as its last argument; `waiting=setup`
filters on it.

The list's header counts what is the person's, sums baum's reading estimates
into minutes (only reviews have one), counts the fixes with agents and what was
done today, and draws a bar of cleared against cleared plus remaining. A row
shows the title, then the kind, repository and reading estimate (or the
agent's phase, "last fix failed" or "last fix changed nothing"), and a red dot at risk 5.
A row's top right corner counts what happened on its pull request since its
page was last open, as a messaging app counts unread messages
(`src/pr-activity.ts`), and its tooltip says what: pushes, new review versions,
more unresolved threads, a reviewer's approval, change request or comment on
GitHub, finished turns of a session panel conversation about it, and any other
update GitHub reports (`updated_at`) that none of those explains. The app counts
each change between two reads of the index while its window is shown, so pushes
made while it is hidden count once. Only a pull request whose page has been open
counts, so the list does not light up for every pull request it holds: opening
its page in either list, or its group's page, clears it and reads what happens
while it stays open; opened before the panel's conversations and GitHub's
details are read, it is taken as it is once they are. A group's row adds up its
members'. The record, the latest 500 opened pull requests changed or opened, is
the `activity` ui-state; records saved before this rule are let go. With two or
more Merge items, Ready to merge offers **Merge all N**: one confirmation that reads
each pull request's merge options, merges each with GitHub's default method for
the person at the head commit shown, one after another, and names any GitHub
refused with the reason; leaving the page stops the merges not yet sent. Below
the groups, **Snoozed** and **Done today** start folded.

The panel names the kind, the repository and number, who asked (or "Yours"),
baum's reading estimate and the title (linking to the PR page), then why it
waits on the person in a sentence built from its state (none for a Merge, whose
group says it). Its default action is always **Open** (the PR page); beside it
is what the kind asks for: Merge (`MergeDialog`), Update the branch
(`UpdateBranchDialog`), the fix's own label (which starts the fix at once, with
`f` as its key), Watch the agent for
a running fix, else nothing (the GitHub icon among its facts opens the pull
request on GitHub); then **Approve** for an open pull request (see [Your
review](#your-review)) and **Snooze**. A scored pull request has
a risk card: the score as five blocks, its meaning and, from the saved review,
its first reason. Below it the panel lists, by kind: for a Review or Merge,
"What changed" (the review's summary and its first six sections in review
order, with their scores and lines added and removed); for a Fix, what needs
fixing; for an Update, where it stands; for a Clone, what baum will do. The
saved review is read when its pull request is selected, and again only for a
new version. While the first review is being generated, What changed shows
the available draft summary and section titles, updating as the draft advances.
Until a summary exists, a live line under the actions says the review is
being generated. A saved review stays visible while a replacement is being generated.
Without a review, or when the last one failed, a card in the same place says
"No review yet." (or "baum's review failed: <reason>") with **Generate** (or
**Try again**), which queues it as the PR page's Generate does; a refusal shows
in the card. A pull request without a clone has no button; a Clone item lists
what baum will do instead.
A pull request back in the queue as a Fix whose latest fix job
failed says "The last fix failed: <reason>", with **See what the agent did**
(the transcript, else the job in the list). One whose latest fix changed
nothing (`no_changes`, which is the agent's judgement, not a failure) says so
in a neutral notice with the first paragraph of what the agent said, which
says why, and **Read what the agent said**; its row says "last fix changed
nothing". The PR page's fix notice and the job page say it the same way,
without the failure icon. A review job that completed with
`no_significant_change` (On change found nothing in the new commits that would
alter the saved review) is neutral too: the Jobs list says "Review still
applies" with the first paragraph of the agent's one-line reason, and the job
page says "Review still applies" without a check or a cross; no new review is
shown. The index lists such a review as `current` at the new head with its
`kept` head and reason, so the PR page does not mark it outdated and says
"Still applies to the newer commits" under the title, the agent's reason in
its tooltip. Agent sessions working on its
branch are counted at the foot of the panel, as a link to Sessions
(`?page=sessions&peek=<agent:id>`) that opens that session's card there, its
peek and its reply where it takes one, as a click on it does (with several,
each by its agent's name).

The panel's Snooze menu stays within the window, opening above its button
when there is too little room below. Snooze offers 1 hour, this afternoon
(3 PM, while that is more than an hour away), tomorrow morning (9 AM) and
**Until it changes**, which hides the pull request until its head moves. A snooze selects the next pull request and shows
a toast with **Undo**; **Bring back**, in a snoozed row's menu under Snoozed,
ends one early. Waiting pull requests, including those waiting on another
member of their stack, offer Snooze too. A stack's or group's row offers
Snooze in its panel, on `s` and in its menu: it snoozes every member the row
shows, together, with one **Undo**; each is then listed under Snoozed and
brought back on its own (one snoozed until it changes comes back when it is
pushed to). Snoozed waiting PRs keep their
waiting classification, so the same inbox filters apply before and after
snoozing. Snoozes still apply when a pull
request moves between needing an action and waiting; a stack disappears
from the active queue when all its pull requests are snoozed. A snoozed pull
request stays under Snoozed when its Fix clears, rather than Done today.

**Archive**, beside Snooze in the panel and in a row's menu (a snoozed row's
too), hides the pull request from every inbox for good (`useUpNext`'s
`archive`): it is in no group, has no Archived fold, leaves the Inbox total
and every inbox's count, and its record of today goes, so it is never Done
today. Like a snooze, it selects the next pull request and shows a toast with
**Undo**. A snooze it had waits underneath and applies again once it is
unarchived. Pull requests and Go to still list it, and its PR page says
"Archived. This pull request doesn't show in your inboxes." with **Unarchive**
(`useArchive`). An archive is forgotten once its pull request closed or merged: a read lists
it merged or closed, or lists its repository without it. A reopened one comes
back, and the record does not grow. Keys:
`j`/`↓` and `k`/`↑` move the selection, `Enter` opens, `m` merges a Merge, `f`
starts a Fix item's fix (where its panel offers the button), `t` opens its fix
transcript (Watch the agent, See what the agent did, or the last run's), `v` opens
Approve's menu, `s` opens Snooze
and `1`–`4` choose from it, `e` archives, `u` undoes a snooze or an archive. A
review sent from Up next shows a toast with **Open it** (the review on GitHub).

"Done today" lists the pull requests that left the queue since first seen
today because the person's part is done: it merged or closed, the review
request went ("Reviewed", or "Handled" for one that needed a clone), their fix
pushed (a fix counts only once its job completed with a commit: never while it
runs, nor after it failed or was cancelled) and left it waiting on checks or
reviewers, or their branch update did. Their own pull request that only stopped
being mergeable (a push, checks running) waits uncleared, and nothing is
cleared for a repository the latest read lists no open pull request of, since
GitHub may only be unreachable; one that comes back is no longer cleared.
Snoozes, archives and today's record are kept in the daemon's `app.sqlite`,
independently of the browser origin, and start again each local day, snoozes
and archives excepted. Initial bookkeeping waits until saved state has loaded. Failed reads
or saves show a retry action and preserve unsaved changes in the window. The
sidebar's Inbox heading shows the total of the queue without snoozed or
archived pull requests: each pull request once, whether it is in several saved inboxes or in
none, and whatever the inboxes' badge switches say. The daemon counts the same
total for the desktop tray and dock badge (`internal/inboxqueue`), so a change
to these rules belongs there too.

**Inboxes** are saved filters over this same queue, defined in the daemon (see
its [inboxes README](../internal/inboxes/README.md)) and matched by it:
`GET api/inbox` ([`internal/inboxqueue`](../internal/inboxqueue/README.md)),
read with the index, says which saved inboxes hold each open pull request, so
the page does not run every inbox's query over every pull request. The
inbox's page, its sidebar count, the panel's tags, the edit page's preview and
the new-inbox page's counts all take it from there (`Held` and `holds` in
`src/inboxes.ts`). A filter typed over an inbox, an inbox changed on its edit
page and the templates are asked of the daemon too, as
`api/inbox?query=…`, 150 ms after the query last changed and again after each
read of the index. Until the daemon has answered for a query, when it matched a
pull request as another kind than the page did (a read in between), and with
an older daemon, the page matches itself with the same language
(`src/pr-filter.ts`, whose Go twin is `internal/prfilter`; both run the
shared cases in `internal/prfilter/testdata/cases.json`). A pull request done
today, and the filter menu's counts of each value, are still matched here. An inbox holds the
open pull requests of this page (the queue's items, the person's own that
wait, and others' as `waiting=other`) that match its query (see the filter
below; one that does not read narrows nothing). An inbox with no query filters
nothing: it lists every open pull request. The daemon's older parts of an inbox read as part of it
(`foldedQuery`): what it holds as `waiting=review` (Review and Clone items),
`waiting=merge` (Merge items), `waiting=agent` (Fix and Update items and the
pull requests a fix agent is working on now) or, for the person's own,
`author=@me`; owners as `org=`; risk as `risk>=3` or `risk>=4`; repositories as
`repo=`; and leaving out bots as `is!=bot`, each before the query, which is
parenthesised when it has an `OR`. The next save writes the inbox with only the
query. A pull request can
be in several inboxes. There is no separate page of everything. The daemon
always keeps at least one inbox (a fresh installation gets **Default**, whose
query `author=@me OR assignee=@me OR review-requested=@me` (`FOR_ME`) keeps
what the person wrote, is assigned or was asked to review, and which is an
ordinary inbox that can be renamed, edited or deleted while another remains;
an upgrade with saved inboxes adds none and instead puts that query in front
of each inbox's own, since inboxes used to filter only the queue), and the app
root, a legacy link to it, an `inbox` the
daemon does not have (as one just deleted) and the start-up and the end of
setup all open the first inbox in the sidebar's order. The address is replaced
by `?inbox=<first id>` in the same history entry, so Back does not return to
the root, and its other parameters stay. An address naming no page counts as the root. A pull request or group
link with no `inbox` (from Changes, Go to or a session) keeps its address,
and while its pull request is not in the index the page behind it is the first
inbox's queue, never empty. Until the first read of the inboxes has
answered the page says "Loading inboxes…", and after a first read that failed it
shows the read error with Retry; with an older daemon it says "Inboxes need a
newer baum". None of them shows a queue. An inbox's queue has the same groups, order, panel, keys, snoozes and **Merge all N** (which counts only
that inbox's Merge items). Its header shows the inbox's colour dot and name:
the dot opens its six colours, and a click on the name renames it in place
(Enter or leaving saves, Esc keeps the old name, a blank or taken name is
refused there); a right click on the head offers **Edit…**. An empty one says
"Nothing here right now." under a dozing Stumpy (an awake one while no repository
is picked). Snoozed, **Done today**, the header's done count and
progress bar, and the group of the person's own pull requests that wait on
checks or reviews list only the inbox's pull requests. A pull request done today matches as it was when last
in the queue, from its row kept with today's record, even once the app no
longer lists it. A row carries no inbox tag; the panel tags the other inboxes
the pull request is also in. A pull request or group opened from an inbox keeps
`inbox=<id>` in its address, so its back link and `u` or `Esc` return to that
inbox. Colours are six palette names (`--inbox-*` in `src/style.css`, with
dark variants).

The sidebar is pinned open beside the page by default. The button at the
right of its baum title, after Help, folds it to a rail of glyphs (56px) so
the page gets the width, and pins it open again (`Sidebar` in
`src/shell.tsx`). Folded, resting the mouse on the rail for a moment opens it
over the page, which does not move, and it folds again shortly after the
pointer leaves or when a link in it is chosen. It folds at once when the
pointer leaves the window or the window loses focus, since a pointer that
leaves straight off the rail at the window's edge may never send the rail
its own leave event. Keyboard focus in the rail
opens it too. The choice is the `sidebar` appearance preference (`pinned` or
`folded`), saved by the daemon like the theme, so it survives restarts and
port changes; `localStorage` keeps a copy so a reload draws the sidebar as it
was before the preferences arrive. A window narrower than 64rem always folds
the sidebar, opens it the same way, and hides the pin button.

A Help button at the right of the sidebar's baum title opens a help menu
(`HelpButton` in `src/shell.tsx`):
**Show shortcuts** opens the shortcuts sheet, **Report a problem** opens the
Report a problem dialog (`src/report-problem.tsx`, also Diagnostics' button:
what happened, what to attach with a preview, then **Open issue**, which opens
a new issue in baum-ai/baum on GitHub; see the
[desktop README](../desktop/README.md#report-a-problem)). The report form scrolls
above its actions in short windows. Opening it from Diagnostics temporarily
replaces that dialog and returns focus to its **Report a problem** button when
the form closes. **Open the docs** opens https://docs.usebaum.com/ in a new
window (the desktop app hands it to the browser). The `?` key opens the same
menu with the keys on Show shortcuts, so `?` then Enter shows the sheet; with
the sheet open `?` hides it. Opened by the key, the menu gives the keys back to
where they were rather than to the button. The folded sidebar hides Help
until it opens over the page; while it is hidden `?` shows the shortcuts sheet
directly.

In the sidebar Inbox is a heading, not a link: it has no address, is never the
current page and shows the total of what waits (and, for screen readers, ", N
waiting" after its name; nothing at zero). That total counts the distinct
unsnoozed queue items, ignoring the selected inbox, filters and badge switches;
with an older daemon, which has no inboxes, it is the same count. Its chevron folds the saved inboxes
nested under it
(remembered in `localStorage`; hidden with the glyph-only rail). The pages and
inboxes scroll within the sidebar, so with many inboxes plan usage, Jobs and
Settings stay in view; a row's menu is placed against the window, under its row
or above it near the bottom, and closes when the sidebar scrolls. Each row links
to `?inbox=<id>`, is the current page when selected, and
shows a dot, the name and how many unsnoozed items match (`queueItems`: the
queue's items and others' open pull requests, not the person's own that
wait), none when 0 or when
the inbox's badge switch is off (that switch hides only this row's count, never
the Inbox total). The
`⋯` button, or a right click on the row, opens a short list of buttons,
focused on the first: **Edit inbox**, which opens the inbox's edit page, and
**Delete inbox**, which is disabled with "Keep at least one inbox" when only one
is left. Esc, a click elsewhere or choosing closes it and returns
focus to the `⋯` button (after a delete, to the neighbouring inbox; after a
cancelled one, to the `⋯`); focus never drops to the page. Delete first
asks (only the view goes), then toasts "Deleted <name>." with **Undo**, which puts back only that inbox,
with its id so links to it still work, into the list as it is then, at its old
place (or the end), so a change made while the toast was up is kept; an inbox
with that id already there is left alone. Deleting the open inbox opens the first
one left, in its entry. The chevron is labelled "Inboxes",
with `aria-expanded` and `aria-controls` for the nested list. Changes show at once and are sent to the
daemon one at a time, each carrying the newest revision, so an older change
cannot overwrite a newer one; a conflict adopts the daemon's list and any other
failure restores the last saved list with an error. The daemon refuses to save an empty list (400 `last_inbox`), and the app does
not offer it; if it answers so, its message is shown as any failed save. An older
daemon (the read answers 404, or `available: false`) has none of this: no
chevron, rows, tags or changed badge, and the inbox page says it needs a newer
baum. Any other failed read (a 500 `inboxes_unreadable`, a dropped
connection) is not an older daemon: it keeps the list shown (on the very first
read, no queue, only the error with Retry) and says "Couldn't read your inboxes"
in an alert until a read succeeds, and later saves still go out. Entries the daemon sends
are read defensively (missing lists are empty, unknown values the plain ones,
entries without an id and name dropped).

**The filter** narrows each inbox's queue and Pull requests. It is a
query written like a GitHub search, parsed and matched in `src/pr-filter.ts`.
A term is a field, an operator and a value:

| Write | Keeps pull requests |
| --- | --- |
| `repo=acme/app`, `repo=app` | in the repository (whole name, or the part after the owner) |
| `org=acme` | whose repository's owner is acme (an Enterprise one's too) |
| `author=@me`, `author=sam` | by the person, or by that login |
| `assignee=@me`, `review-requested=@me` | assigned to the person (first 20 assignees), asking for their review |
| `assignee=none`, `review-requested=none` | assigned to nobody, asking nobody (no person or team) for a review |
| `review=approved`, `changes_requested`, `none` | with GitHub's review decision (none: neither) |
| `checks=passing`, `failing`, `running`, `none` | with that state of checks |
| `is=draft`, `mergeable`, `conflict`, `blocked`, `behind`, `bot` | drafts, GitHub's merge state, behind their base, by a bot |
| `risk=4`, `risk>=3`, `risk<3`, `risk=none` | by the baum review's score (1 to 5); without a score only `risk=none` |
| `base=main` | merging into the branch |
| `waiting=review`, `merge`, `agent`, `other` | in an inbox's queue only: waiting for the person's review, to merge, for an agent's fix, or someone else's waiting on nothing from the person |
| any other word, or a "quoted phrase" | with it in the title or repository, or that `#number` |

The operators are `=` and `!=` (not any of the values), and for risk also
`>=`, `<=`, `>` and `<`; `:` reads as `=` (`risk:>=3` as `risk>=3`), and a
comparison takes scores only. Keys and values ignore case. `key=a,b` takes
either value, `-` before a term or a group leaves it out, terms side by side must
all hold (`AND` may be written), `OR` takes either side and binds looser than
`AND`, and parentheses group. A query that does not read leaves the last one
in force, and the bar says why ("Not applied: …").

The filter icon (`FilterButton`, `src/filter-menu.tsx`) sits left of the
refresh in the Inbox's and an inbox's head, and at the end of Pull requests'
tabs; it is lit, with a dot, while a query is in force, and no query line
shows on the page. Its menu, as Linear's, sits on the window under the icon,
kept on screen: an "Add filter…" box over the fields (Repository,
Organization, Author, Assignee, Review requested, Review, Checks, State, and in
an inbox's queue Waiting for, then Risk, Base branch); pointing at one, or
Enter or → on it, opens its values beside the menu (or in its place when
neither side has room, where pointing alone does not open it), under the
operator they are picked with: **is** or **is not**, and for Risk also **≥**
and **≤** (Tab moves it along). On every page (the Inbox, an inbox's queue,
an inbox's edit page and Pull requests), Repository, Organization, Author and
Base branch offer every value known, not only those of the pull requests the
page holds now: the repositories picked, registered as clones or with any pull
request read, their owners, and the authors and base branches of every pull
request read (`Known`, `valuesOf` in `src/pr-filter.ts`); one with nothing on
the page counts 0. Each value is ticked while the query requires
it with that operator and counted by how many of the page's pull requests
picking it would leave (`countValues`: the query and each toggled query are
parsed once and the counts of a list found in one go, again only when the pull
requests, the query, the operator or the list change, not as the pointer moves).
A list of more than 100 values shows the first 100 and any the query requires,
then "N more: type in the box above to narrow the list". Such a list has a
"Find…" box of its own that narrows its values and keeps the field and
operator, so a value past the cap can be picked or excluded too. Picking a value adds it to the term of that field and
operator as one more choice, or takes it out (with an `AND` beside it and
parentheses left empty), and adds a term when there is none (around a query
with `OR`, in parentheses); the menu stays open. Typed text also lists
matching values of every field, then adds the text itself (a phrase to look
for, quoted when it would read as syntax, or a query that reads); **Write a
query…**, offered only while there is no query (one shows its box already)
and only in a menu with the box at its foot, puts the focus in the query. Esc or ← steps out of the values, then closes
the menu.

The menu's foot holds the query as text (`FilterBar`), wrapping onto more
lines as it grows, with **Clear** (not on an inbox's queue or edit page,
where the tokens' × and Command+C empty it) and the page's save. As it is typed it
suggests, one part at a time, the fields that start with the word at the caret
(`-` for not), then the field's operators, then its values, and `AND` and
`OR` only after a term or a closing parenthesis (first, while nothing
is typed), above the box; nothing is suggested inside a word or at its start.
With the caret right after a whole term (as on focus, which puts it at the
end), the list opens with what may follow, taken with a space before it. The
arrows move through them, Enter or a click takes one, Tab takes the
highlighted or first while a word is being typed (otherwise, and after a whole
term, it moves on), and Esc closes them, then the menu. Each edit that reads applies a moment
after the last key, and at Enter or leaving the box; one longer than 500
characters is not applied and says so. Without the focus, a box holding the
query in force draws each term as a token (`queryTerms`), its text as written
with a × whose label says it in words ("Remove Assignee is Me"); parentheses,
`AND`, `OR` and `-(` stay plain text between them. The × applies the query
without that term (`withoutTerm`): the `AND` or `OR` beside it goes too, a
group left with one choice loses its parentheses, an emptied group (with any `-` before it)
goes, and what the removal does not touch keeps its text. The box lies
under the tokens: a click anywhere but a × focuses it with the caret at the
end, and the text shows until the focus leaves.

**The sort** (`SortButton`, `src/sort-menu.tsx`; `src/pr-sort.ts`) sits
right of the filter icon in an inbox's head and on Pull requests' tab bar,
lit with a dot while a sort is in force. ⇧S opens or closes its menu from
anywhere on the page. The menu lists the fields with a digit each: 1 Opened,
2 Last activity, 3 Risk, 4 Review time, 5 Size (lines added and deleted),
6 Repository, 7 Author and 8 Reviewed (when the latest review was written).
A digit or a click adds the field as the next key, or turns it round if the
sort has it already. Backspace drops the last key, Delete or the row's ×
drops that field, j/k or the arrows with Enter
or Space pick a field, and Esc or ⇧S closes the menu. A field is added in the
direction most often wanted: Opened oldest first, Last activity and Reviewed
newest first, Risk highest first, Review time and Size smallest first, and
Repository and Author A to Z. A pull request without a value for a key (no
score, no estimate, or an older daemon that sends no `created_at`) goes last
whichever way the key runs. The sort orders rows **within** each section,
and the sections stay: an inbox's Needs your eyes, Ready to merge, Hand to
an agent, After merging, Waiting and Not waiting on you, and Pull requests' buckets.
With no key each section keeps its own order, which also settles every tie. A
review group or stack follows its first-ranked member. Snoozed and Done today
keep their own order. The sort is written `opened,-risk` (`-` turns a key
round; unknown keys are skipped). An inbox's sort is saved with the inbox
(`sort`, see the [inboxes README](../internal/inboxes/README.md)) as it
changes, with no draft. Pull requests' Open and Closed share one sort, and a
saved tab has its own (`sort`), both in `ui/filters`. A tab saved from the
page takes the page's sort.

There is no whole-queue filter: the filter is always an inbox's own. **Create
inbox** (below, and Command+Enter) is not offered at 20 inboxes or with an
older daemon. In a saved inbox the menu starts from the
inbox's own query, its values ticked; a change is a draft that narrows the
queue (kept per inbox) until the save, as GitHub's merge button: **Update
inbox** gives the inbox the query, and the arrow beside it offers **Create
inbox**, a copy of the inbox with it, and **Discard changes** (all only while
the draft differs; the draft goes once the inbox holds it, so a failed save
keeps it). Command+C there empties the draft, which then shows every open pull request.
`waiting=` is refused outside an inbox's queue. With nothing matching while
the filter hides something, the queue's panel says "Nothing matches the
filter", how many it hides, and **Discard the changes**. Tabbing out of the menu closes it. Each page keeps its own filter or draft (`inbox`,
`inbox:<id>`, `pulls` or a saved tab's `tab:<id>`) in the daemon's
`ui/filters` document (see the [uistate README](../internal/uistate/README.md)),
across windows and restarts; a failed save says so with **Retry**.

Inboxes are made and changed on three pages that sit under Inbox in the sidebar
but are not sidebar pages of their own, so they have no number key, and ⌘1 opens
the inbox last shown, or the first saved inbox (`src/inbox-pages.tsx`; routed in `src/app.tsx` by `?page=`). A
right click on the Inbox heading in the sidebar offers **New inbox…** and **Manage
inboxes…**; a right click on an inbox's row, like its ⋯, offers **Edit inbox**
and **Delete inbox**, and on its queue head **Edit…**. A right click on a pull request in
an inbox's queue (or ⌘. on it) offers what its panel and keys do: **Open**, the
agent's transcript, **Merge…**, **Update the branch…** or the fix, the review
verdicts, **Snooze…** (which picks the row and opens its snooze choices), **Archive** and
**Open on GitHub**; on a group's row, **Open**, Show or Hide its pull requests and **Snooze…**; on a
row under Done today, **Open** and **Open on GitHub**. Deleting an inbox, from
there or its edit page, first asks, saying only the view goes and its pull
requests, reviews and snoozes stay; then it is deleted with Undo. With an
older daemon none of these links, pages or Go to entries exist, and a direct
address to them says "Inboxes need a newer baum", only for an older daemon (the
read answers 404 or `available: false`): before the first read has answered the
page shows "Loading inboxes…", and after a first read that failed it
shows the read error with Retry. On New inbox and Manage inboxes the Inbox
heading is only the section (it is never the current page); the
edit page keeps the inbox's own row current.
Every control is a real button, link or input with
a label, with no key of its own, reached with Tab.

- **New inbox** (`?page=inbox-new`): "What should this inbox catch?" and seven
  templates, each a button with a colour dot, name, sentence and how many
  unsnoozed pull requests it would show now. Custom (blue) has no filter and
  says "Every open pull request, until you add filters.";
  Urgent (red) is what is the person's (`FOR_ME`) at risk 4 or 5; Work (blue)
  is what is the person's in every owner of their repositories except their
  login (any repository when there is none);
  Personal (green) is the login's own repositories with the badge off; Quick
  merges (amber) and For an agent (grey) pick that kind; Unclaimed (purple) is
  `waiting=other assignee=none review-requested=none is!=draft is!=bot`,
  others' pull requests nobody has picked up. A name another inbox
  has becomes "Urgent 2", "Urgent 3"… Picking one saves nothing: it opens the
  edit page, titled New inbox, on an inbox not saved yet ("Not saved yet.
  Adjust anything below, then Save.", its Name input focused, "← New inbox"
  back), whose changes stay in the page; **Save**, in Delete inbox's place,
  checks the name as typed, appends the inbox to the list with an id the app
  makes in the daemon's shape and, once the daemon has it, opens its queue (a
  refused save leaves the unsaved inbox on the page). Leaving the inbox pages
  drops it. At 20 inboxes the templates are
  disabled, with a line saying so.
- **Edit** (`?page=inbox-edit&inbox=<id>`): "← <name>" back to its queue, a
  "Saved" mark after each save the daemon accepted, and "Changes save as you
  make them". The name is an input saved on blur or Enter; a blank or
  too-long name, or one another inbox has (ignoring case), is refused in place
  and not sent. Six colour swatches have radio semantics. "What it catches" is
the inbox's whole query in one box, a quiet **+ Add filter** at its end
(opening the same menu, Waiting for among the fields); the
query, its terms tokens whose × saves the query without them (see the filter
above), each change saved a moment after it reads. The box stays with no
query, its placeholder "No filter: every open pull request". Under it, **Quick
filters** (`QUICK_FILTERS` in `inboxes.ts`: For me, Risky, Unclaimed,
No drafts, No bots) each put their
query into the box as one more thing that must hold, an OR in parentheses
(`togglePart`); a pressed one (ticked, `aria-pressed`) takes it out again.
They are pressed while every part of their query must already hold as written
(`hasPart`), and disabled while the query does not read. A small **Filter
syntax** link beside the "What it catches" heading opens the docs' Inbox page
at "Filter what you see" (`DOCS_URL` + `inbox/#filter-what-you-see`). A
switch shows or hides the inbox's count in the sidebar; its pull requests still
count in the Inbox total. **Review automatically** (`auto_review`, on by
default and for inboxes saved before it) has baum review the inbox's pull
requests on its own while Settings › Reviews follows the inboxes; while it
does not, the switch's sentence says so and links there. **Delete inbox** asks, then
deletes with Undo and goes to the first inbox left with focus on its row in the
sidebar; with only one inbox it is disabled and the page says "Keep at least one
inbox".
The right-hand preview is "Would show right now" with the same unsnoozed
items (`queueItems`) and `matches` as the sidebar's count, grouped like the
queue with Not waiting on you last, each row with its
repository and tags of the other inboxes it is in. A change that alters the
matches says "N added", "N removed" or "N added · N removed" (a zero half is
left out) for four seconds, in a live region that is always on
the page and empty otherwise, the removed rows struck through and fading out
  over the last moments (no fade with reduced motion). An unknown id says "This inbox no longer
  exists" and links to Inbox, which opens the first inbox.
- **Manage** (`?page=inboxes`): the inboxes in the sidebar's order, each with
  its colour dot, name (a link to edit it) and how many are in it now ("count
  hidden" when its badge switch is off). Its menu holds
  Edit…, Move up and Move down (each only where the inbox can move) and
  **Show count in the sidebar**, an on-or-off choice; a save sends the whole
  list in its new order. It has no delete: an inbox is deleted from its row in the
  sidebar or its edit page, neither of which deletes the last one.

Inbox and Pull requests list 30 items per page. A review group or stack counts
as one item and keeps its members with it. Filters apply before pagination,
and changing the filter or tab returns to the first page.

Pull requests (`?page=pulls`, `src/inbox.tsx`) lists every open pull request
of the picked repositories, with or without a local clone, with Risk,
Pull request, Review time, Review and Status columns. The pull requests of a
repository without a local clone are listed from discovery (its entries have
`needs_clone` and no clone); a review needs a local clone. Risk is the latest
saved review's score as a coloured pill (a lower bound reads `≥`). Review time
is that review's reading estimate in whole minutes. It counts prose at 400 words a minute, rounded up within 1–240 minutes;
code excerpts add no time. Review is GitHub's review
decision with a count of unresolved threads beside it. Status combines checks
and merge state into the one that stands first between the pull request and
merging: a conflict, failing checks, a draft, running checks, ready, blocked,
then passing checks; its tooltip names both. GitHub state and unresolved
thread counts also appear for pull requests without saved reviews. Normal or
unknown states (no score, no estimate, no GitHub review, no unresolved
threads, nothing reported) leave the cell empty and are read only by screen
readers. A dot before the title says how baum's review stands
(`src/review-dot.tsx`, as in Inbox): the live dot while its review job is
queued or running, a green dot when it is ready (it covers the
head), an amber ring when it is outdated and a red warning sign when it
failed, so ready, outdated and failed differ by shape as well as colour. A pull request
without a saved review, or one whose state is unknown, keeps an empty slot so
titles line up. The dot is not a button, since a list row carries none: its
label is read with the row, and its meaning (and why a review failed) opens
in a note while the mouse is over it.
Discovery fetches
open pull requests with paginated GraphQL queries per repository, including
review decisions, head checks, merge state and the first 100 review threads;
when more threads exist the unresolved count shows a lower bound (`N+`). Most
polls read only the pull requests updated since the last one and merge them
into the cache; every open one is read again at least every ten minutes (see
`internal/discovery`). The
columns follow the hosted Focus view's labels, icons and tones and fold under
the title below 72rem. The list is drawn as the Up next design's live table,
with the shared palette on the app's type scale. The page bar says
when the list last read the daemon ("Updated just now", then how long ago,
with the exact time as a tooltip), with a turning mark while a refresh runs.
While GitHub could not refresh a repository it says instead when GitHub was
last read for the oldest of them ("GitHub read 20 min ago", or "Not read
from GitHub yet"), its mark a caution, and names each with its time as a
tooltip.
A row's menu (its ⋯, a right click or ⌘.) holds Peek, Merge… on a ready row
or the fix it offers, the fix's transcript, Generate or Regenerate review,
Select and Open on GitHub, each with its key. Peek (or `Space` on the focused row) opens
the saved review under the row, read when first opened and again only for a
new version: the summary (the row already shows the risk score), the first four sections in review order with their lines added
and removed, and **Open the review**. Without a saved review it says why (no
clone, being written, failed, none yet) and offers **Generate the review**
where it can run. A row whose state (review, checks, merge state, threads,
score, estimate or version) changed in the latest read flashes once. The keys that work on the list are
in the shortcuts sheet (`?`). How baum's review stands is a
dot before the title (see above), with agent sessions in progress under it. Incomplete risk assessments show a lower bound (`≥N/5`) with an explicit
“at least” description and caution styling rather than a reassuring low-risk
colour. Collapsible groups say who acts next, with each row in one group:
Review requested; the person's own pull requests as Needs changes (changes
requested, unresolved threads, failing checks or a conflict), Ready to merge
(the same definition as Up next's: GitHub's merge state is ready, the person can
act on it, nothing waits on the author, no checks are running and no open pull
request of its stack lies under it) and Your pull requests (the rest); Other pull requests; and Saved
history. Its tabs are **Open**, every open pull request, then the saved tabs,
then **Closed** (`filter=history`), the saved reviews of pull requests closed,
merged or no longer listed, always last; a tab with nothing in it is dimmed,
and h and l walk them in that order. Without `filter=` the page opens on the
tab last shown in this browser, else Open. The filter (see above) narrows Open
and Closed and their counts. Saving it there is **Create tab**, which asks for
a name and saves a tab of that view and query (`filter=tab:<id>`, at most 20,
in `ui/filters`); the query moves into the tab, so the view's own filter is
cleared. On a saved tab the menu starts from its query, its values ticked,
and a change is a draft until **Update tab** saves it into the tab (the arrow
offers **Create tab** from it too). A right click on a saved tab offers
**Edit…**, which opens the menu with the tab's name and **Done** at its foot,
and **Delete…**, which asks (only the tab goes; its pull requests stay under
Open or Closed), then returns to Open or Closed; an unknown tab opens Open. A
link to Pull requests with `repo=` (Analytics and Changes keep their own
`repo=`), once the saved filters are read, replaces the page's filter with
`repo=<that repository>`, and the address drops `repo=`.
Collapsing keeps selections, and Select all selects only currently expanded
visible rows. The views, the filter and saved tabs do not discard cached
reviews. Unknown team membership
remains explicit. Refresh events share the active read and queue one follow-up,
so a completed inbox snapshot is shown even while more updates arrive.
Cached discovery keeps the inbox readable when refresh fails;
one notice covers every repository GitHub could not refresh (named, up to
three, else counted), says whether
GitHub is disconnected or needs attention, and links to Settings' Connections; another
covers an exhausted GitHub allowance. Neither appears merely because the cache
is old, and one pull request's details failing to read
(`metadata_unavailable`) does not count as its repository failing to refresh. Refresh asks
GitHub through the local server, which gives up on a repository once GitHub
has not answered for 45 s and answers it as not refreshed (stale, with
the error, and with whatever it read before), which the app names in the
refresh's alert; the app gives up on an answer after 10 minutes and names
the repository as one baum did not answer for in time, so a
connection that drops mid-refresh cannot leave the loader running. While anything is selected a dark bar over
the list counts it and offers **Merge N** for the selected pull requests that
can merge, each once however many clones hold it and not one stacked on an open
pull request (one opens its Merge confirmation; more open the Inbox's Merge all
confirmation), **Generate reviews (N)**, **Review together (N)** for two or
more, and **Clear**. Generate, for one pull request or a checkbox
selection, starts at once (`POST api/jobs` with the items): no dialog, no
price, whatever the model, `cursor-agent` and models baum has no price for
included. The one confirmation left is for a fork or an author without write
access (`isolation_required`, then `confirm_isolation`); a batch with such an
entry asks the same. Refusals are shown in words, never as reason codes.
Progress and completion arrive over the authenticated SSE stream; reconnection
rebuilds the inbox and jobs. Each kind of event reads only what it can change
(`src/reload-events.ts`): a `progress` event (a job queued, started, ended, or
changed in anything but its usage) reads the jobs and the groups, and, when the
jobs read shows a job that ended, the index, the pull requests and the groups
too; an `index` event reads the index, jobs, pull requests, clones, groups and
inboxes; an `automatic` event reads the automatic state, settings, clones and
pull requests; `reset` and a reconnect read everything. The first connection
reads nothing: the page's first read covers it (an event published between that
read and the stream opening is not replayed). A read that fails is repeated
with the next one. The pull request and group
pages refetch their documents when the index was read (a group page also when
its group's version or update time changes), not for a job's progress alone; the jobs of the pull request and the Jobs page follow
every read of the jobs. While the window is hidden, an event only marks what
is stale (and `live`, `decisions` and `timeline` events mark theirs); one read
of what was marked runs when the window shows again. A `job` event, a
running job's usage every few seconds, changes only that job in the current jobs,
and through them the PR page's own jobs, without a read. A `job` event for a job
the current jobs lack, or whose state or phase differs from their copy, reads
the jobs and groups again; one older than their copy is ignored. Jobs appear newest first and can be cancelled. The app's
global jobs are `GET api/jobs` without parameters, the current jobs (every running, queued and
unseen failed job, and the latest of each kind for each pull request, group or repository), which
is all `reviewJob`, `detailsJob`, `fixJob`, `groupJob`, `buildJobOf`, Up next and the tray need. The PR
page reads its own pull request's jobs (`GET api/jobs?repository=&pr=`, again whenever the app
reads its jobs) for `fixJobs`; Inbox and Up next find `t`'s fix transcript among the
current jobs, so there it is the latest fix's. The Jobs page lists the running jobs from the current
jobs and finished ones a page of 50 at a time (`GET api/jobs?limit=&before=`, **Load older jobs**),
starting again from the newest page when the jobs change more than a page since; a transcript page
for a job the current jobs lack reads it with `GET api/jobs/{id}`. Each row shows the job's
tokens, its cost when known, and the model it ran: the one chosen, else, for the agent's default,
the one its calls reported (`jobModel` in `src/api.ts`). Existing reviews stay readable
while regeneration runs. A PR page uses the queue’s active job for that
repository and PR across registered clones, showing queued/running progress
and cancellation even before its first document exists. Duplicate generation
controls stay disabled until that job finishes, and completion/cancellation
updates the page through SSE.

A review, of one pull request or of a group or unit, is written in levels
(the map, each section, the context, the tiles, then the overview), and the
daemon holds a draft while the job runs (`Job.draft`, read from `GET api/jobs/{id}/draft`). A page with no
saved version shows the draft in the viewer as soon as there is one, with
sections still being written reading "Writing details…" and a notice that it
is a draft; before that it keeps the facts view. A page with a saved version
keeps showing it until the new one is saved; it offers no view of the draft.
The job's line above it names its step in words: gathering the evidence,
mapping the changes, writing the sections or the context, and checking
what the agent wrote (`reviewPhase` in `src/fix.tsx`).
A draft is never a version: no version menu or
retry, and nothing is read or written under its number. A version published
without some sections' details or without its context says so in a notice
("2 sections couldn't be written.", "The codebase context couldn't be
written."; the context notice only when the job that wrote it recorded the
failure, since older reviews have none). The latest saved version's failed
sections have **Retry**, which queues a details job (`POST api/jobs` with
`kind: "details"` and the version) that writes all its failed sections again
and updates the same version in place; meanwhile they read "Writing details…".
The notice has **Retry details** too, which does the same from wherever the
review is open. If the pull request has new commits (`head_changed`) the page
says the details can't be retried and offers **Regenerate**; a details job that
ends cancelled or failed shows why until dismissed, and a version in an
earlier format is not retried: the job says to regenerate it. A review group's or unit's page does the
same through the same code (`group` in place of `pr` in the job item), its
retry blocked when a member has new commits or pull requests joined or left. Repository settings, including automatic reviews, decision capture, backend and model overrides, are shared across registered clones.
GitHub discovery and the latest saved review's free evidence refresh periodically
while the local server runs, including PR heads/states, checks, conversation,
bot reports and local session links. Cached data loads immediately; offline,
rate-limited and failed refreshes are visible and retried with backoff.

Review groups (`internal/reviewgroups` owns the daemon side). Selecting two or
more rows shows "Review together (N)" in the selection bar: it asks for a name (prefilled with the
first pull request's title) and creates a group of 2 to 8 pull requests of one
repository, then opens `?group=<id>`; a selection across repositories or of
more than eight is refused in the app without a request. In Pull requests a group
with at least one shown member is one row, placed in the bucket of its
highest-priority shown member (Review requested, then Needs changes, Ready to merge and Your pull
requests, then Other pull requests; Saved history only when every shown member is
historical). Its shown members leave the loose rows and nest under the group
row, which is collapsed by default; members the current filter hides are not
shown, bucket counts count the group once, and Select all covers loose rows and
the members of expanded groups. The group row shows the group's risk (its
riskiest shown member's while it has no review of its own), its name
with a "Group of N" badge, "repository · #n, …", the group review's dot before
its name (as a pull request row's: generating, ready or outdated) and "No
group review yet" when there is none. Its Review time, Review and Status
columns cover its shown members: their review times added up, and the review
decision and status that most stand in the way ("Changes requested",
"Conflict"), with their unresolved threads. A stack group, which baum made for
stacked pull requests, shows the hosted list's stack icon and member count
before its name instead of the badge, its riskiest pull request's risk, and
neither the dot nor that line. A [review
unit](../internal/reviewgroups/README.md#review-units) is listed the same way,
with a "Unit of N" badge and "No unit review yet", only while **Group review
units** (Settings › General, the device's `pull_request_units` preference, off
by default) is on: off, `groupRows` leaves units out (`units: false`) and the
list shows their pull requests one by one, groups and stacks as they are. It
is always so in the Inbox (a "Unit" badge under its name, then what its pull
requests wait on, which counts them, its repository, any of its pull requests
to review that another row holds ("#7 in another row") and its done work; its
panel adds the unit's intent, says how many are not yet approved and lists its
pull requests that way round, the done ones marked "Approved by you", "Merged"
or "Closed"). A unit's N is what its row holds left to review: its open pull
requests the reader has not approved (`unitProgress`, from `unit.merged`,
`closed` and `approved`), among those the row holds; those another row of the
list holds follow by number, and its approved ones count only those the row
holds ("#7 in another row"), then its done work ("Unit of 3 · #7 in another
row · 4 merged", on the Pull requests list at the start of the line under the
name, before the pull requests the row holds). A unit, group or stack whose
open pull requests the reader all approved (a group's and a stack's from the
daemon's `approved`, counting the members the list holds open) does not ask
for their review: the Inbox leaves them
out of Review and the Pull requests list out of Review requested
(`groupSettled`, `settledGroups`), its own rows too while the list shows no unit rows. A pull
request is held by one row only (`groupRows`, `src/api.ts`): a group the
person made first, then a unit, the oldest first, then a stack. A unit takes a
row only for two or more shown pull requests no other row holds, so a pull
request in several units shows under the first of them, and a unit's lone
shown pull request keeps its own row; its other units are on its page's "Part
of" line. A stack keeps its row, for its merge order and overview, when all of
a unit's shown pull requests are in it; that unit is reached from "Part of".
A stack's page (`?group=<id>` of a stack group) is its overview, under a bar
with its name, the way back and Refresh: the Stack chip, repository and count,
"Stacked on", the size and review time summed, Risk, What changed and the
pull requests, landed ones first, each with its review status and risk and
linking to its own review page. It has no combined review, Generate, Rename
or Delete; a stack of any size has one.
The page of a group a person made (`?group=<id>`) is the shared viewer with the group's name as
heading, member labels on sections, and, folded to a line under the title ("7
pull requests · 4 merged", landed members counted), the members (state and
their own review status, each linking to its page) with Rename, Add pull
request, Remove (never below two members, nor above eight) and Delete group;
the line opens and closes them and starts closed. A `baum.review/2` version
reads as a pull request's (Overview with its screenshots, clips and diagram,
How it works, tiles), its document from `api/groups/<id>/document` served as
the tile route serves one, its images from
`api/groups/<id>/attachments/<id>?version=`; an earlier `baum.review/1`
version keeps the built-in view.
Its rail has the Decisions, Sessions and Commits rows of a pull request's page, aggregated from the members' own saved reviews (the daemon has no group routes for them): a session linked to several members is listed once, commits are listed once, oldest first, and a commit's detail or a session's transcript is read through a member whose review linked it; sessions in progress on any open member are marked.
Deleting never deletes saved reviews. Generating needs an available clone of
the repository, and the group review builds on a saved review of every member:
Generate queues the reviews of members without a review of their current head
with the group's (members already being reviewed are not queued again), and
the group review starts after them even if the person leaves the page. It also
waits while a member is being fixed, and when a member's head moves while it
waits, it reviews that member again and then the group, at the new heads. Meanwhile the page says "Reviewing the pull requests first",
the members' rows show a loader, and Cancel stops the group's job. If a
member's review fails, the group's job fails with that reason and Try again
starts over. Retry details on a version whose members lack a saved review
names them and asks to generate them first. A fork or an author without
write access asks for the same confirmation as a pull request. An outdated
group offers Regenerate. A pull request's page links the stacks and groups it
belongs to on the line under its title, after the repository and the time to
review (the viewer's `header.subtitle`), each as its kind and name ("Stack ·
Treat local Entire checkpoint sessions as candidates"),
and the Jobs page tags a group job "Review group" above its name. Groups across
repositories are not supported yet.

A review unit's page (`?group=<unit id>`; `api/groups` lists units after the
groups, with `unit`: kind, intent and scoper) is a group's page with the
unit's title as heading and its kind as a badge ("Feature unit"); the review's
change kind is left out when it is the unit's kind; a long title wraps
anywhere. Under the title are its intent (Markdown, as a Linear description
is, rendered without raw HTML here, in "Part of" and in the Inbox panel), held
to three lines with **More** and **Less** when it runs longer (a Linear unit's
intent is its issue's or project's description), and, folded to a line ("3 pull requests · 2 issues · 1 session"), its
members as the "Part of" line shows them (`api/units/<id>`): why the unit was
formed, then each pull request (with done work, merged, closed or "Approved by
you", listed under Done apart from those To review, the reader's own open
ones, not approved, under Yours (`unit.own` of `api/groups`), one baum
knows nothing of (`state` "" and no review page) under State unknown, by its number with
"No title known" when it has no title, and the line counting them: "1 to
review · 1 state unknown · 1 yours · 2 merged · …"; the inbox rows, whose
`api/groups` carries no states, count it to review), commit without a pull request, Linear issue
and session with why it is in the unit; a failed read says so with Retry. A
commit without a pull request (a sprint unit's) shows its short SHA, subject
linking to GitHub, a "No pull request" badge, "Approved in baum" once a unit
approval approved it, and its author, and the folded line counts them
("2 pull requests · 3 commits"). Approving the unit says those commits are
approved in baum only, and its result lists each one approved or skipped.
A section of the unit's review whose pull requests are all done work
(`doneSection`) is muted and marked "Merged" or "Approved by you" in the
How it works rail (`sectionDone`, passed to `useViewPlaces`), and in the Inbox panel's What
changed, where it comes after the work to review. A pull request's "Part
of" line counts approvals as the unit's page does.
The person changes a unit in that panel (`src/unit-edit.tsx`); **Edit unit**
beside the folded line opens it with the focus on its controls, which head
the members: **Add pull request** (an open pull request of the repository, up
to 8; one in another unit is marked "(in <unit>)" and moves here once the
person confirms in a dialog naming that unit, and one
that is the last open work of a unit of the person's is marked and cannot
be picked: they combine that unit instead), **Rename**, **Combine…** (pick
another unit of the repository with open work, listed by title with its
open pull requests and narrowed by a filter on title or number; its members
join this one, which keeps its name and review history, and it goes away)
and **Split…**
(name a new unit and pick the members that move to it, merged and closed
pull requests marked, then go on to its page). A change that leaves this
unit, a new one or the unit a pull request moves from with fewer than two
pull requests to review (neither closed ones nor the view's `unread`
merged ones count; `leftAlone`: "#12 is left on its own, so this is
no longer a unit") says so first: Remove of such a pull request asks in a
dialog, Split notes it under the name, and the move dialog adds it. Moving
one out of a scoper's unit has baum group the rest of its work again
without it, which the move dialog says too (`movingText`). After
it the page goes on to the pull request left (or Pull requests), or after a
split to the new unit only when it holds two. Remove on each member (an
issue key a pull request only names is no member) shows on hover or when its row has the focus. A name longer than
80 characters is kept as typed and refused with how much it is over. The
head's kind badge names the scoper that grouped the unit ("Grouped by Agent
session"). The address of a unit combined into another says "This unit was
combined into …" and links to it (`api/units/{id}` answers `combined_into`),
also from an approval's "via unit" link. Each unit keeps at least
one open pull request or commit: Remove on the last one is disabled, its
title saying so, and the daemon refuses such a change; a refused change says
why under the panel until a change goes through. They go through
`PATCH api/groups/{id}` (`members`, `name`, `remove`) and
`POST api/groups/{id}/combine` and `/split`. A changed unit is the person's
(scoper `manual`): its head adds an "Edited by you" badge and the scoper no
longer changes it. **Change how units are made** links to the repository's
Review units setting. Under the members, a fold shut by default ("Grouped
2 other ways") lists the unit's `alternatives` from `api/units/{id}`, the other scopers' units of the
same open work that were not chosen, each with its scoper (one the person
keeps as "Agent session · kept by you"), title, pull requests (a merged one
with the merge icon, one the reader approved with the check, as the member
rows mark them; one this unit holds too drawn in bold with a dotted underline,
titled and read out "also in this unit") and why it was not chosen: "baum chose this page's
unit instead." with the rule that decided (`chosen_why`), "You chose this
page's unit instead." once this unit is the person's, or the choice naming
another unit; with none, the list is not drawn. **Use this grouping** on one
asks first when it breaks up other units, naming them (the units listed that
hold any of its open pull requests, by number), then
(`POST api/groups/{id}/use` with this unit as `from`) makes it the person's
chosen unit, goes on to its page, where the unit left is one of its
alternatives, and reads the lists again so their rows and "Part of" lines
hold it. A unit page the list does not hold reads its group alone
(`api/groups/<id>`): a unit no longer shown, not chosen, removed or of fewer
than two pull requests, that has
saved reviews opens read only (`read_only`), saying so, with its saved
reviews and members and no controls that change, approve, merge or review it.
It is read so even while the list cannot be read, and keeps its page then
with the notice a listed group's page shows; only a 404 calls the group
gone, and another failed read says so with Retry. It has no Delete, and the chat's `propose_group` and
`delete_group` refuse a unit, and a group they cannot read to tell. Its review, versions, Generate and Regenerate,
rail and Activity are a group's, in the unit's words ("No unit review yet",
which says it is generated once its pull requests' reviews are done only
while automatic reviews are on, globally and for the repository, says they are off only
once the setting has loaded, and "Generating the unit
review"). A first review shows its draft as each stage
is written (`useJobDraft`, `api/jobs/{id}/draft`), as a pull request's page
does; a saved version stays on screen while a new one is written. An
outdated unit says pull requests joined or
left it or got new commits, until a new version is being generated. Its version menu says under each version what
changed since the version before: pull requests that joined, left or were
pushed to, commits without a pull request that joined or left, and approvals
given or withdrawn ("#11 joined · #7 pushed"); the first says what it covered
("First review of 3 pull requests") (`versionNote`, from
`api/groups/{id}/versions`), on a line of its own under the version's row.
The daemon shows only units of two or more open or merged pull requests: one
left with fewer is no unit, and its page opens read only while it has saved
reviews, saying it is no longer shown. Until the unit
is read the page offers neither Generate nor Regenerate; a failed read says
so with Retry in their place. The
units, in the lists and on their page, are read again on the decisions event,
which the daemon sends once it chose among new or changed units. A pull request's page
leaves its units out of the stacks and groups it links on its subtitle line;
they are on its "Part of" line instead. Go to lists them as "Review unit", and
Jobs tags a unit's job "Review unit".

**Approve unit…** (`src/unit-approval.tsx`) opens a dialog that first asks
the daemon what approving would do (`dry_run`), again when "Also approve
each pull request on GitHub" is turned on or off, and lists it before the
Approve button: "Will approve" each pull request and commit, "Will skip" each
other one with why (changed since this review, not in this review, merged,
closed, its current state not known, the reader's own, changes requested,
already approved). It says when nothing can be approved, which turns Approve
off, when some of the pull requests are the reader's own, which GitHub never
lets them approve, and when the review is out of date for some. Approving
replaces the list with what was done: "Approved", "Skipped", "Not approved"
with why for one baum could not record, and, under a pull request GitHub
refused or could not be reached for, "Approved in baum only — GitHub refused:
…". On a unit whose open pull requests are all the reader's own, with no
commit left to approve, the button is off and its tooltip says why. A pull
request's page names an approval given this way "via unit", "via group" or
"via stack", as it was given.

A unit with an open pull request offers **Merge…** beside Regenerate and
Approve unit, and on its own while the unit has no review yet: merging does
not depend on the unit review
(`src/unit-merge.tsx`). A person's group and a
stack are units too (read by their ID from `api/units/<id>`) and take the same
dialogs, named for them: a group's page offers **Approve group…** at its
latest combined review and **Merge…**; a stack's page bar offers **Approve
stack…**, sent with version 0 (each open member at the head its own latest
review covered), and **Merge…**. The page keeps Merge… mounted once nothing
is open, so its dialog stays through the last merge. Its dialog lists the unit's pull
requests in merge order (`mergeOrder`: after the one it is stacked on, its
base branch being that one's head, then the oldest first; once GitHub's
answers are in, by the base branch each names), those that cannot
merge last, each with its GitHub approval, its checks and its merge state
(conflict, draft, ready, behind or blocked) as separate parts
(`PullRequestState` with `separate`) and, on one that can be picked, the
method it merges with; a long title is whole on hover. It reads `GET /api/prs/merge-options` for each open
one, and its stack follows the base branch GitHub answers (`base_ref`); a
merged, closed or unlisted pull request, a conflict, a draft, one
`mergeRefusal` rules out, one still based on the branch of a pull request that
already merged, and one stacked on an open pull request that is not picked
cannot be picked and say why. One the list has no merge state for takes
GitHub's `mergeable` from that read: a conflict, or, while GitHub is still
working it out, a reason with **Retry**, as a failed read has. Those
`readyToMerge` start picked when they are stacked on no open pull request or
on one that starts picked; a picked one stacked on another says it merges
after it, once GitHub moves it off that one's branch. Nothing is sent until
**Merge N pull requests**. The picked ones go one at a
time through `POST /api/prs/merge` with `defaultMergeMethod` and the head the
page showed (`sendMerge`, as the Inbox's Merge all and the PR page's Merge
do, which tries once more two seconds after GitHub answers that the base
branch moved, `base_moved`), and the first refusal stops the
rest ("Not tried"). Before a pull request stacked on one that just merged, it
reads the merge options again, up to five times a second and a half apart,
until `base_ref` has left that one's branch; otherwise it stops there rather
than merge into a merged branch. The dialog stays open while it runs, then
names what merged, out of how many, and where it stopped. Leaving the page
does not stop the merges: a toast then says what merged, which failed and
why, and which were not tried, and Merge… reads Merging… (disabled) until
they end. A dialog the reader closed gets no toast.

A pull request's page shows the [review units](../internal/reviewgroups/README.md#review-units)
it is part of (`GET api/units`, `src/units.tsx`) under its head, one line
each: "Part of", a pill naming what grouped the unit and its kind
("Issue · Fix", a feature of the Features grouping "Feature", a unit
the person changed "Edited by you · Fix"), its title and how many pull
requests and Linear issues it holds. A pull request in no unit has no such
line. "Open unit", at the line's end, opens the unit's page (above). The
line itself opens (and closes) the unit, a long title cut and whole on
hover: its full title, intent and why it was formed, then its pull requests,
Linear issues and sessions, each with its state and why it is in the unit
(the reason, then how it was found, such as "commit link", and the
confidence). This pull request is marked and not linked; a sibling the app lists
opens its review page, keeping the way back, and another opens GitHub. A
Linear issue opens in Linear; one Linear could not read shows its key and
"Not read from Linear". Issues Linear has not answered lately are read in
the background once the line is drawn (`POST api/units/issues`, "Reading
from Linear…" meanwhile), so the line never waits on Linear and its count is
what opening it lists: an issue a pull request's branch or title only names
counts while it is read, and drops out when Linear finds no such issue. When
a request to Linear failed for some (`unread`), they stay listed under "Some issues could not be read from
Linear." with Retry, which reads them again. A
session opens its transcript. Each line starts
closed. The units are read again when the pull request changes and on the
decisions event, which the daemon sends once it chose among new or changed units.

The sidebar keeps plan usage in view above Jobs and Settings: per provider,
each window (for example 5-hour and weekly) with the share left, when it
resets and a thin bar coloured by what remains, and how old the oldest figure
is; hovering "resets in" shows the exact date and time. A narrow window folds
it to the lowest share left. Only
plans the daemon could read show, and those whose sign-in needs refreshing
(`needs_sign_in`), which show their reason ("Open Claude Code to refresh its
sign-in.") with no bar and leave the age to the plans read. A provider that is
not installed, signed out or has not run yet is left out, and with none to
show (or a failed request) the box is not drawn. The tray's panel does the
same. Which plans show is a choice in Settings
(below): by default only those of the backends baum uses. The desktop setup
shows no plan usage. The sidebar asks
`GET api/plan-usage?refresh=1` on mount and every five minutes while the
window is visible (the daemon reads again at most once a minute), and works
out "resets in" again every 30 seconds between readings. Codex figures are live when Codex is signed in with
ChatGPT; otherwise they come from its last session and, once older than 15
minutes, say how old they are.
See the daemon's [plan usage README](../internal/planusage/README.md).

The app's sidebar leads to the saved inboxes under an Inbox heading, Sessions, Changes, Pull requests, Analytics, Repositories, Jobs
and Settings; the Inbox heading shows how many things wait on the person there (a heading, not a link; its inboxes are nested beneath it), and Sessions shows the number of agent sessions waiting on the person (in the caution tone), or
else the number working now. The sidebar and the page's panel stay in place:
the panel's notices and each page's bar (`PageBar`) stay at its top, and only
what is under them scrolls (`.local-main`, which pages scroll through
`pageScroll` rather than the window); pages with panes of their own (the Inbox,
Settings, Changes) scroll each pane instead.

The Changes page (`?page=features`, `src/timeline.tsx` wiring
`src/features.tsx`) draws the local decision log. What it calls a change, a piece of work
made from pull requests, is a `feature` in the code, the API and the
addresses. It reads the daemon's
`api/timeline` routes (see the
[decision log README](../internal/decisionlog/README.md#timeline-api)). An
old `?page=timeline` address opens it with the rest of its address. Its bar
names the repository, or how many of those shown hold changes (the one, by
name, when only one does; `repositories` of `api/timeline/facets`), and how
many changes they hold;
it shows every picked repository whose decisions are on, or those named by
`repo=` (repeated). The bar, the line of the build of changes and the two tabs,
Changes and Key decisions (drawn as Pull requests' Open and Closed are), stay
at the top; only the list under them scrolls.

The Changes tab is a directory. Down the left are its views with their
counts (`view=`: All, In progress, Active this week, Shipped
recently (the last 30 days), Shipped earlier and Abandoned; In progress is
the default until a repository shown has areas, then All, decided in
one place, `defaultView` in `src/feature-links.ts`, which the page context
reads too) and people
with theirs (`person=`); both counts come from `api/timeline/facets` with the
view, so a view's count
follows the person picked and a person's the view. The column lists All, In
progress, Active this week and the user (the one person of
`api/timeline/people`; nobody while not known). **Add view** and **Add
person** (`AddMenu` in `src/filter-menu.tsx`) search the others, each with its
count; picking one lists it and shows it. Each but All is removed from its ⋯,
a right click or `⌘.`; removing the view or the person shown goes back to All
or everyone. What was added and removed is kept for every repository at once
(`features` of `ui/filters`, `useFeatureColumn`): the views listed, the people
added and whether the user was removed, so adding someone while the user is
not known does not take the user out. Someone who is not among the
people of the repositories shown is left out. A view or a person the address
names is listed while shown, without being kept. On a page too narrow for both, in
a narrow window or beside the session panel, they stack over the list: the views
and the people are a row each, scrolled to the one shown and to what the keys
focus. Above the list are a search box (`q`), the Inbox's filter
menu with the Changes fields of `src/timeline-filter.ts` (`repo=`,
`status=`, `person=`, `file=`, `date>=`, `date<=`), the order (`sort=`: recent
activity, most key decisions, A–Z) and List or Cards (`layout=cards`);
everything lives in the address, defaults left out.

Once a repository shown has areas (`api/timeline/areas`, read for each, see the
[decision log README](../internal/decisionlog/README.md#areas);
`src/feature-areas.tsx`), the directory opens as the area tree: Areas is
the default of List and Cards (`layout=list` names the list) and Share of
area the default order. The tree reads by area (`api/timeline/areas/features`)
in place of the list, waiting for the areas, which decide the default view:
each area, those with most changes first, is a folding `ListSection` with its name, its
count (0 too, with a line saying no change has code under its paths), its
description (its paths in the description's title) and its first five
changes, each once, under its primary area, as the list's rows; **Show N
more** reads the next N of that area, at most 500 at a time, until it has no more. The areas open folded, so the tree is an
overview; under a view other than All, a person, a search or a filter they
open on what matched, whatever was folded before. Folding or opening one by
hand holds until that view, person, search or filter changes; cleared, the
tree is as it was folded without them. While an area's form is open, the
area and the headings above it stay, open, whatever is searched or folded. "Not in an area" comes after the areas and names
the folders of code under no area; "Not on main yet" (named after the
default branch) last holds the changes under no area whose code is only on
other branches, with those folders. A **Branch** picker, on one row with
the sort (`branch=`, shown once the repository has open pull requests or
recent local branches; `useAreas` and `useAreaTree` send it) views the map
from the default branch, a branch with an open pull request (`name · #N`; a
fork's name carries its number) or a recent local branch, each kind under
its own heading: that branch's code is real there, its changes
under no area are "Not in an area", and edits send it, so its paths are
known. An area's paths the branch viewed lacks are said under its
description ("app/sync: only on daniel/sync", or "not in any open
branch" for one no branch holds); the editor lists them under the
paths, each of the latter with **Remove**, which takes it out of the paths
to Save. The tree does not say "Showing X of Y"; a failed read of the areas
says so with a Retry. Views, people, search, the filters and the other orders
apply over it, each area's count following; under any of them an area with
none shown is left out. The keys
walk the headings and the open areas' rows in the tree's order; `Enter` on
a heading folds or opens it. An area's ⋯ (Edit
area, Split area…, Merge into…, Retire area…), faint at rest and full while
its heading is pointed at or focused, and **New area** edit the map
in place: editing, splitting and creating open a form under the heading
(name, description and paths, one per line; Escape closes it) and apply on
Save; merging asks which area in a dialog and retiring asks first, as both
take an area off the map. Paths are sent as the server keeps them (no
leading `./` or trailing `/`). A name another area has, in any case, is
refused with the server's sentence. Each edit is an entry of Map history, a person's;
a line at the area it leaves in place (the one edited, made or merged into;
at the top for a retirement, pointing to Map history) says what it did, the paths it took from other
areas ("Took app/sync from Search."), those only on other branches
("app/sync is only on daniel/sync.") and those on none, and
that area is scrolled into view under the filters once the tree is read
again, as an area a change page's breadcrumb leads to is. The daemon's
`timeline` event reads the page again. **Map history**
(`map=changes`, under Areas in the left column, shown once a repository has
changes or areas) is the log of one repository's areas and changes. It
lists the retired areas first, each restored from its ⋯ (Restore area, also
on a right click), then its entries, newest first, 100 at a time
(read again with as many as were shown; a failed **Show 100 more** says so
with a Retry), under the tabs **All**, **New** (`filter=new`: the new changes
and areas of the last 14 days people did not make) and **Unsure**
(`filter=unsure`: the model's placements a check fails and no other check
supports, until answered; the decision log README's "Placement evidence");
switching reads the list again in place, and a later page read for another
filter, or before the list was read again, is dropped. An entry is one line (`src/change-line.tsx`): what changed
and why, its kind (pull request placed or moved, change started, merged,
split, renamed or described, besides the areas' kinds) with the last answer to
it, the number of the pull request it is about, which opens it, and when. The
title of one naming a change (a move, a placement, a merge's survivor, a
split, a rename, an area set for it; not an area's own entry) opens it: after a
rebuild, the change that took its place; one deleted since says so on its
page. The rest of the line opens the entry in place: who (the login, the model
with its prompt version, or the code), its kind and area, the paths it added,
removed or made the area with, where a change whose area was set was and is
("Search → Invoices"), and the responses answering it ("Kept #12 in Search by
paul · 2h ago"), as answering it does too. What a rebuild of the history carried
over is one entry, whose lists it opens to (`src/carried-over.tsx`): what is
kept on changes, out of any change and out of where it does not belong, what waits
for a later rebuild and what is not carried over, with why, each naming its
changes and showing 6 lines before a **Show N more**. What was opened stays so
when the log is left and opened again. An unsure placement
says why under its line, open or not ("Unsure: Placed in Review units, but most
of its code is in Session capture", `detail.unsure_reason`), under every
filter, until it is answered. Answered under Unsure it leaves the list at once,
the focus going to the next entry's ⋯ (the filter after the last), and a page
with every entry answered reads the next; nothing counts the unsure ones. Its ⋯ (also a right
click) offers the responses the entry takes (`src/change-responses.tsx`,
`allowedResponses`): what a person or the code did, a move of an area
included, only Keep, but an area made from a history build's scope (a `create`
by `code`) what the model's takes, an area a person set for a change Keep and
Undo, and a change the code moved to another area Keep and Move…; the model's
placement of a pull request and its new or added area paths Keep, Move…, Undo
and Wrong…; a merge no Move; a split of changes Keep and Undo; a split of an
area no Wrong; nothing once a response undid it; only Move… once one moved it
(Move or Wrong), for a pull request, a change's area or an area's added or
split paths, to correct where they went; and no second Keep, nor Undo of a
created area once kept, as Keep pins it. Keep and Undo apply at once, and the
server's refusal (a 400, or a
409 when the result changed since, which also reads the list again) is said
under the entry. Move… and Wrong… open a dialog: for a pull request, a
**Change to put it in** list (**New change**, **None**, then the changes the server finds
for what is typed, `q`, not the one it is in; a pick the search leaves out is
dropped; it opens on the change an unsure placement's checks favoured,
`detail.favoured`, listed first, or the change a rebuild made of it, unless
that was merged or removed since, else on none), for a change the code moved
an **Area**, opening on the one it left, for what was done to an area an **Area**,
listed as the tree, each a step in below the one holding it (an area created
leaves the map, its paths and the areas inside it moving there), the areas read
again after an answer; Wrong offers **Put it in…** or, for a pull request,
**Let the model retry**, and takes an optional note, which is sent with the
rejection and never shown back. A merge's Wrong only separates the changes
again. Responding is optional:
everything in the log applies without one. The changes that followed a person's edit
(the code's `features_followed` record written with it, `mapEntries`) are part
of that edit's entry ("Changes moved:"), each named, with its areas, and
opening it; after the model's pass, which may write several records, they stay
an entry of their own. The list reads 30 changes at a time (`usePages`),
**Show 30 more** reading the next 30 from `next_cursor`, and saying "Couldn't
load more changes" with a Retry that reads that page again when it fails; an
update of the log reads as many again, in requests of at most 500; while a
first page reads, the last rows stay, dimmed (not while more load), and another
query's rows start at the top of the list. It says "Showing X of Y", Y being
the view's count. In recent order it sits under This week, This month and
Earlier. A row shows the title, which opens the change, over a muted line with
how many key decisions it has, its top key decision and, over several
repositories holding changes, its repository, then in fixed columns its status
and when it was last active (stacked in one column once the list is narrower than
40rem, beside the views or the session panel; when it was last active left out on a
phone or as narrow a page); its ⋯ menu, which a right click and `⌘.` also open, offers Open change
and Copy link. A card shows the status, the activity span, the people, the
title, one line of description, up to two key decisions and "N key · M other".
The keys move through the rows (`j`/`k` and the arrows), `Enter` opens, `/`
focuses the search (so the Filter button names no `/`; `slashOpens={false}`)
and `[` and `]` go to the previous or next view the column lists. Every way of opening a change
goes through `src/feature-links.ts`. Go to (Ctrl+K) lists the changes as well,
read when it opens, each found by its Linear issue keys too.

When areas sit inside others (`parent_id`, `depth`, `tree_count` of
`api/timeline/areas`; the tree's groups in pre-order with `parent_id` and
`total`), the tree nests them (`nestGroups` in `src/feature-areas.tsx`): an
area's section holds its own changes, its **Show N more**, which reads the
rest of that area alone, then the sections of the areas inside it, a step
in. Each area folds on its own, those inside folded by default as the top
level is, and its count is `total`, the changes the filters keep at or
below it, so a folded area says how many it holds. Each change is listed
once, under its home. Under a view, a person, a search or a filter, a branch
with none shown is left out and the areas above what matched open. "Not in
an area" and "Not on main yet" stay at the top level. The keys walk the
headings and the rows of the open areas only (`treeRowIds`), skipping
everything inside a folded one. An area's ⋯ adds **Add child area…** (the
form under its heading, creating with `parent_id`), **Move under…** (a
dialog picking the top level or an active area other than itself and those
inside it; `PATCH` with `parent_id`) and, once nested, **Move to top level**;
a move is said at the area moved, its new parent opened to show it, and a
refusal shows the server's sentence. Map history names a move's `nest`
entry "Moved". A change's page names its area with the areas above it
("Area Billing › Invoices › PDF export"), each leading back to that area in
the tree, opened with those above it. A map without nesting reads as before.

When several repositories shown have changes or areas, and one of them has
areas, the tree has a heading for each (`repositoryNodes`), a band with its
name and the count of all its changes, the one with most changes first
whatever the filters. Under it are its areas, "Not in an area" and "Not on
main yet", or, for a repository without areas, its first five changes and
**Show N more**. One with areas starts open, its areas folded; one without
starts folded; under a view, a person, a search or a filter, all open on what
matched and one with none shown is left out. The keys walk the repositories'
headings too. What the page has for one repository is on each heading instead:
its **Branch** picker (`branch=owner/name:branch`, repeated; a plain `branch=`
views every repository that has it, `branchIn`) and a ⋯ with **New area**, once
it has areas, and **Map history**. The form and what an edit said are under that
repository. Map history opens from the left column on the one with most
changes, and a picker beside its title changes the repository
(`map_repo=`). Each repository's areas and tree are read on their own: one that
fails says so under its heading with a Retry, the others as they were, and
**Show N more** or a branch picked reads that repository's tree alone; in the
list and cards it is named at the top.

A change opens as its own page (`src/feature-page.tsx`, `feature=<id>`, a
new history entry, a place of its own; links name the change by its ID
only). It lies over the directory, under the page's bar and tabs; the
directory stays laid out and hidden underneath (`feature-open`), so **Back
to** the view, `Esc` or `u` return where it was opened from (`backToOpener`;
the directory when the window opened on the change) with its view, filters,
rows shown and scroll as they were, the focus back on the row. The page
takes the focus on its title. `Esc` closes the open decision's prompt or
session, then the decision, before going back, and is left to them when the
focus is inside one; text fields keep it. Above its tabs is a
header with the back link, its areas once the repository has them (its
primary area, or Not in an area, then "Also in" the areas holding over 20%
of its code, with their share; an area leads back to it in the tree; "Set by a
person" after one a person set),
title, status, people, activity span, repository
and counts. The title's ⋯ (also a right click on it, and `⌘.`) holds
**Rename…** and **Edit description…**, each a dialog that
sends `PATCH api/timeline/features/{id}` (`src/feature-edit.tsx`; the
server's sentence when it refuses) and shows the text saved at once, then
reads the page again so the directory has it too; what a person sets the
model keeps. Once the repository has areas the menu also holds **Set
area…**, which picks its area from the tree in a dialog and which new pull
requests then do not change, and, while a person's is set, **Use the code's
area**, which gives it back, the page saying so until it is done (`area_id`, "" for
the code's; a change only its
set area kept is removed with it, which leads back to the directory with a
toast saying so, unless another page is open by then). These and the area line
are of the change's own repository (`areasIn`), whose areas the page reads
itself when that repository is not shown; an area then leads to its tree
(`repo=`). The tabs (`feature_tab=`, a new history entry each, left behind
with the change: `withoutFeature`) are always all five, an empty one saying
so:

- **Overview**, the default, left out of the address: what the change does
  (description and digest); its **Linear issues**, when its pull requests
  name any, each a plain link (key and title) opening the issue in the
  browser; and its latest five key decisions, **Show all N** leading to
  Decisions when there are more.
- **Decisions** (`decisions`): every key decision, newest first, then the
  others under "N other decisions", by category. Superseded decisions are
  left out of both.
- **Pull requests** (`pulls`): its pull requests and sessions, as the
  viewer's `FeatureDrillDown` draws them with `linkTitles`: a pull request's
  title opens it, the rest of its row shows its decisions, key ones marked.
- **Code** (`code`): the folders its files are directly in, up
  to 6, heaviest first, each with its file count and its share of the
  change's work (the caption and each share's title say so), then its files
  under "N files", the 100 heaviest (each filtering the directory by it), and
  the changes it shares code with ("Shares code with", by the share of its
  work they share, each opening its page), from the detail's `footprint` and
  `related`; paths wrap only after a `/`.
- **History** (`history`): a vertical timeline by date of its pull requests
  opening and merging (`opened_at`, `merged_at`), its sessions, those without
  a pull request and those behind its pull requests' decisions (when they
  started, else at their first decision), and its key decisions.

On Overview and Decisions a decision is one line: the choice, its category
(who made it, for the others) and its date. It opens in place (`open=`, one at
a time), which is when its detail is read
(`api/timeline/decisions/<id>`), to who decided and when, Instead of (the
detail's rejected alternative), Why (its rationale) and its files (each
filtering the directory by it); **Show prompt** draws the cited prompts in
place (left out when none is cited), and **Open session at turn N** opens the
session's `TranscriptCard` there. Until the detail is read, or when the read
fails or the decision is gone, the viewer's `DetailNotReady` says so, and with
the transcript gone the withheld note stands in their place. An address with
`open=` shows the decision in the tab it names when that tab lists it, else in
the first that does, scrolled into view (`featureTabOf`); a superseded one, or
one the change does not list, shows under Pull requests. A refresh that
brings newer decisions leaves the reader on their tab, Overview listing the
open decision after the latest five until it is closed. `j` and `k` move
between the decisions the tab lists and `Enter` opens or closes one. A change
merged into another says so and links to it; one of before a rebuild opens the
rebuilt change in its place, on the same tab; an archived or missing one says
so.

The Key decisions tab (`tab=all`) is the viewer's `TimelinePage` (see the
[viewer README](../viewer/README.md#decision-log)) over
`api/timeline/decisions?importance=key`; **All** (`importance=all`) lists
every decision, the key ones marked (`markKey`). Its bar holds a search box for the text (`q`) and the
Inbox's filter menu and query (`FilterButton` and `FilterBar` from
`src/filter-menu.tsx`, with the fields from `src/timeline-filter.ts`):
`repo=`, `person=`, `file=` (whose values follow the path typed, from
`api/timeline/files`), `date>=`, `date<=`, `who=` (`who!=agent` hides the
agents' own decisions), `category=` and `is=superseded`; any other word is
the text. The server applies the filter to each page it reads, so every term
must hold and each field is named once (`who=a,b` for either): OR, `-` and
parentheses are refused with a reason, and the last filter stays. Its authors
come from `api/timeline/people` (the user is one person, whichever address or
login names them). Decisions are listed by day, with a line of what capture
made of the repository's sessions (read, skipped by reason, being read); a
decision opened by address but not listed shows above the list. A decision a
later capture replaced opens with a line saying so. A decision's detail shows
the prompts it cites, read from the session's transcript in its agent's store on this computer,
or says "The session's transcript is no longer on this computer." once it is
gone. **Open session at turn N** opens the session in the detail, at that
turn, ended or not (`api/timeline/sessions/<agent>:<id>/transcript`): the same card the Sessions page draws (`TranscriptCard` in
`src/session-transcript.tsx`), with the cited turn marked and scrolled to, and
"Turn N is not among the prompts shown for this session." when the transcript
does not list it. A pull request links to its PR page (`?repository=&pr=`).
A change merged into another opens the survivor. Only the tab shown reads
its list. The app's event stream counts `timeline` events and every
connection after the first; on each the page reads its repositories, lists
(as many rows as they show) and open details again, keeping what it shows
until the answer comes, so an older answer never replaces a newer one. With no changes yet, the page
explains that changes appear as pull requests and sessions are placed and
offers **Build changes from history** (in a view of one repository) and the key
decisions. The build of changes below belongs to a view of one repository. The
kebab menu at the end of the filter bar offers a quieter **Rebuild changes
from history**: over several repositories always, over one when it has changes at
all (whatever the filters). Over several it starts one build for each
repository with a local clone, and says for how many of them when some have
none; a start the daemon refuses names its repository and the others still
start. While a build of any repository shown runs, the item is disabled and
says so on hover, as it does when no repository shown has a clone. Either
starts a `feature_build` job for each clone at once, as every run the person
asks for starts (`src/feature-build.tsx`, `POST api/jobs` with `kind:
"feature_build"`, one request per repository): there is no dialog, no estimate
and nothing about the price stops it. A rebuild of a repository whose build
stopped resumes it, as **Resume build** does. New builds explore a committed
repository snapshot and recent pull request metadata, including older open work.
The agent chooses the history window and requests descriptions, selected code
and captured decision evidence as needed. It saves accepted progress between
steps and completes its selected work before replacing the current changes.
There is no fixed PR-count default or whole-run performance deadline.

The existing build panel and Jobs show metadata available, evidence requested,
selected/completed/remaining work, the updated-since horizon, listing truncation
and committed source revision/omissions when provided. Available titles do not
prove every title was read. A completed recent window is not called full history;
Last build coverage remains visible after completion, including when no substantial changes
were found. A GitHub wait shows its retry time and disables an early Resume.
Older daemon responses without these optional fields retain the prior display.

A stopped legacy build explicitly says it covers full history and Resume keeps
its original workflow. **Start new build** replaces the stopped build's saved
progress and starts recent discovery again; current changes stay until the new
selected work completes. It uses the same `POST api/jobs` with
`feature_build_mode: "fresh"` on its feature-build item, through the normal
namespace and CSRF checks. Admission never archives a candidate. A queued/running
repository build, including one using another clone, refuses a fresh action;
execution checks eligibility again before replacing the saved candidate.

Jobs execute an admitted fresh action once. Failed or interrupted jobs remain
terminal when the daemon reopens; no feature-job retry endpoint replays them.
Resume starts a new ordinary item without fresh mode and preserves the accepted
candidate, assignments and source. A distinct Start new build deliberately
replaces it. Old journals without the mode retain ordinary Resume behavior.

The button reads "Starting…" while the request is under way; a refused start
says why above the page. The panel links to Jobs and keeps current changes
usable throughout. A latest job stopped before creating a version offers
Try again until a newer version is current or the person dismisses it. A failed
build-state read keeps the last display for that repository; switching repositories
never reuses another repository's candidate or coverage. Without a local clone build buttons
are disabled. Decision-store and decision-capture availability retain their
existing explanations.

The Analytics page (`?page=analytics&days=7|30|90&repo=&agent=`, `src/analytics.tsx`)
reads `GET api/analytics` (see the daemon's [analytics README](../internal/analytics/README.md)).
Its bar holds the window (7, 30 or 90 days, as a segmented control) and the
repository and agent selects, bordered like the Changes page's filters; all three
live in the address. The page uses the shared palette as the Inbox does, and
its charts the hosted dashboard's warm series (forest, then `--data-caramel`,
`--data-sage` and `--data-espresso` from `../viewer/src/palette.css`). A new
choice shows at once and the last report stays, faded, until the new one
answers. Cards: summary tiles (sessions, active agent time, human prompts,
the cost at API prices, marked "Incomplete" when part is unpriced, and the
agent-written share of commits); agent activity per day, sessions or active time
stacked by harness or by model (each session under its main model; the top
four named, the rest as Other), with a legend that shows each harness's or
model maker's logo and a table behind "Show as a table"; a breakdown
by agent, model or repository (sessions, prompts, tool calls, failed share, active
time, tokens, cost at API prices), with a visible scrollbar when its columns
overflow. Tab to the overflowing table and use the arrow keys to reach its
hidden columns. Other cards cover pull requests, yours or the team's (one
switch), created and shipped as bars side by side, then the merge rate and the
median time to merge as lines on their own axes (left and right) beneath, by day over 7 days and by week otherwise, read
from the pull requests the decision log keeps (a repository it does
not read, with decisions off or no clone, is named as not counted); delivery
from GitHub ("Loading from GitHub…" for that card only while the daemon
searches) beside the busiest hours; plan usage over time per provider, with
how often each window hit its limit, beside the ten longest sessions, in a list that scrolls
within its card; and baum's work, only what it
did for the person (reviews that completed, fixes pushed, threads resolved, merges,
branch updates and check re-runs from the app, decision capture runs that succeeded), its
failures left to Jobs. A figure that is unknown is "—" with its reason as a tooltip and to
screen readers, never 0; a floor reads "≥". Charts are HTML and inline SVG in the
viewer's `--data-*` slots, agents in a fixed order (Claude Code, Codex, then any other recorded, such as earlier Cursor sessions, in a muted colour; the agent filter offers Claude Code and Codex only),
with tooltips on hover and focus. The page reads again every two seconds while
the daemon is still indexing or searching GitHub, then every five minutes. An
older daemon without the capability gets a note to update baum.
Settings › Connections lists the daemon's integration providers. Connect
opens the provider in the system browser. See the [Linear daemon
provider](../internal/integrations/linear/README.md) for registration and
credential storage.

The PR page's rail has a **Linked issues** group below Commits (the viewer's
`issues` slot, `linkedIssuesSlot` in `src/linked-issues.tsx`), read from the
daemon's `GET /api/prs/issues`: the GitHub issues the pull request closes
(GitHub's closing references, from closing keywords or the sidebar), then
GitHub issues its description mentions (issue links, `owner/repo#N` and
`#N`, outside code), then the Linear issues its description links to when a
Linear workspace is connected. Each issue is a row of its own, listed under
the group even in the flat rail, since there are few and they are what a
reader looks for; the group row (`?pane=issues`) lists them in the pane with
their state and, for a closing reference, "Closes on merge". An issue
(`?pane=issue&issue=<id>`, `github:owner/repo#N` or `linear:KEY-N`) opens in
the pane from `GET /api/prs/issue`: its title, state, author, labels,
description and first comments as Markdown, and **Open in GitHub** or **Open
in Linear**. The group is left out while the issues are read and when there
are none; a failed read shows the group with a Retry. The page loads
independently of these lookups. A pull request that still needs a local clone
shows the same issues as plain links (`LinkedIssueLinks`).

Settings › Reviews has the same setting for every repository under **Review
units** (`ReviewUnitsSection`), after Unit reviews: a row per repository of
the app's list (`api/repositories`), its name linking to its page and a line
naming the groupings on (Sprints with their length), and **Change** opens
the page's switches under it (`UnitScoperRows`, saved through the same
`useRepositoryReviewDraft`). Both read the repositories the app shell holds
and read them again after a save, so a change in one shows in the other.
While any repository has a Linear grouping on and Linear is not connected,
the offer to connect it shows once under the list rather than under each
opened repository. It says while the repositories are first read or read
again by Try again, and when they could not be (with Try again): a failed
read of `api/repositories` leaves the rest of Reviews in place, and when there are none (linking to
Repositories).

Settings (`?page=settings&section=…`, `SettingsPage` in `src/settings.tsx`)
shows one section at a time, listed on the left with a line on where each
stands and a dot when it needs attention. At narrow widths the list wraps
above the section so every section stays visible. The address includes the
section, so a reload or Back keeps it, and the GitHub notice's **Open settings**
goes straight to Connections. **General**, the default, offers the modifier
held with `1` to `8` for the sidebar's pages, and whether holding Option (Alt
elsewhere) shows keyboard shortcut hints; each names only the platform's key.
Under **Pull requests**, **Group review units** (off by default) makes the Pull
requests list fold a review unit's pull requests into one row, as the Inbox
always does. **Appearance**
(next, `src/settings-appearance.tsx`) has the **Theme mode** segmented control
(System, Light or Dark, with a hint: System follows the operating system,
otherwise the mode names which slot is used), then a row for each slot, **Light
theme** and **Dark theme**. The row of the slot in use, by the mode and the
operating system's mode and ignoring any proposal preview, says "· in use" after
its heading. A row is a wrapping strip of thumbnails, one per theme (the
six built-ins, then the person's own), each a small sketch of baum's own layout
(the sidebar on the canvas, the page's panel with its header line and primary
action, text bars and a diff with an added and a removed line) with the theme's
name under it. The thumbnail is the choice: the row is a radio group labelled
with the slot's title, each thumbnail a visually hidden native radio, so the
arrow keys move within a row (Settings' own keys leave the arrows alone there),
and the chosen one has a check mark and an outline in the page's text colour. The outline and the focus ring are drawn on a frame outside the thumbnail's theme scope, so they take the page's colours, not the theme's. A choice applies
at once and saves like any preference, through the same update path. Each
thumbnail is a `data-theme-scope` element with `data-theme` set to the theme's
base and its allowlisted tokens inline (`themeScope` in `src/theme.ts`), so it
shows its own theme whatever the page's mode is (see
[custom color themes](../viewer/README.md#custom-color-themes)); it is drawn
with palette roles only and hidden from assistive technology. A custom theme's
thumbnail has a ⋯ menu in its corner, outside the radio's label, to rename it
(typed in a row below the strips) or delete it (a delete asks first and resets a
slot that used it). It follows the row-menu pattern: the option is a
`data-list-row`, so the ⋯ shows on hover, focus within or an open menu and
always on touch, as a chip in the page's colours; a right click on the thumbnail
and ⌘. (Ctrl+.) with the radio focused open the same menu
(`data-actions-target` makes `useActionsKey` count the radio's focus). Built-ins
have no menu. The six built-ins fit one row at the usual desktop width.
Preferences
are read and saved through `GET`/`PUT api/settings/appearance` (`theme`,
`key_hints`, `page_modifier`, the sidebar's `sidebar`, `review_page`, which is
`full` (the default) or `tiles`, and `how_it_works`, which is `pages` (the
default) or `one_page`), in the daemon’s SQLite registry, so they survive daemon restarts
and loopback port changes. The same document carries the custom colour themes:
`light_theme` and `dark_theme` are the ids of the themes the Light and Dark
slots use (`theme` still picks which slot is active; any theme may sit in
either, and an empty or vanished id is `default-light` or `default-dark`), and
`themes` lists the built-ins first (`builtin: true`, with their tokens) and then the
person's own (`{id, name, base, tokens}`, at most 32; a token is one of the
palette tokens `internal/themes` allows, set to a plain colour). `PUT` takes
`light_theme` and `dark_theme` (set by the thumbnails) and refuses an unknown id.
`POST api/settings/appearance/themes` (`{name, base, tokens, slot}`; `slot` is
`light`, `dark` or empty) creates a theme under a new `c-` id and may put it in
a slot, `PATCH api/settings/appearance/themes/{id}` (`{name}`, or `{base, tokens}` with or
without a `name`, which replaces them in place and keeps the id and slots) changes it, and
`DELETE` removes it and resets a slot that used it; all answer with the
appearance document, and the built-ins can be neither changed nor deleted.
The built-ins are, in order, **Default light** and **Default dark** (`default-light`
and `default-dark`: the palette as it ships, no tokens), **Birch** (`birch`,
light: cool blue-grey with teal), **Parchment** (`parchment`, light: warm cream
with terracotta), **Pine** (`pine`, dark: green-black with a mint accent) and
**Ember** (`ember`, dark: neutral charcoal with an orange accent). They are
defined once, in `themes.Builtins` (`internal/themes`), with tokens that pass
`themes.Validate` and raise no contrast warning (a test checks each); the daemon
sends them with the list and the app keeps no copy of their tokens, only the two
token-less defaults it shows before the daemon answers. Either slot takes any of
them, and the desktop app's cached screens get a built-in's tokens from the app
like any other theme's.
The app sends a rename or delete in turn with its settings saves (after any
`PUT` in flight), so an older answer never brings a deleted theme back.
The agent's `propose_theme_choice` proposal (page `app` too: valid from any page,
not only Appearance) switches to an existing theme and/or the theme mode. Its
`after` is `{theme_id, slot, theme}` with `slot` `in_use` when the agent named
none. The app resolves `in_use` with `activeSlot` (`choiceSlot` in `src/theme.ts`,
using the proposal's mode when it has one, else the saved mode, and the desktop's
dark mode for System), for the preview and on save, and always sends an explicit
`{theme: {slot}}` (nothing for a mode alone). The preview (`choicePreview`) shows
the chosen theme only when its slot is the one in use, or the saved theme of the slot
a mode change brings; for the other slot nothing changes on screen, and the card says
which slot it is for. The card reads "Use <theme> for the light/dark theme (in use)",
shows the theme's thumbnail (`ThemeMiniature`, shared with Appearance) and has Save and
Dismiss; a mode shows as "Switch the theme mode to ...". A newer theme or choice proposal
replaces it (the daemon drops the older). The agent's `propose_theme` proposal (page `app`, so it is never "elsewhere")
is previewed on the whole app while it is open in the session panel (the
daemon drops the conversation's earlier theme proposals when a new one is
recorded, so there is one); the console proposals listing adds
`contrast_warnings` to the proposal's `after` (the stored proposal is
unchanged), and the card shows swatches of its colours, those warnings, a name
field and a Light or Dark select (always sent on save, defaulting to the
theme's base). A proposal that names a custom theme the person has (`theme_id`:
the agent is tweaking it) shows **Update <name>** as its primary action and
**Save as new theme** as the secondary one, with the name prefilled and the slot
select, which is for Save as new (the note names the slots the theme is in;
Update keeps them, and the copy goes in the slot picked, by default the slot the
edited theme holds that is in use, else one it holds, else the base's). Update
sets the theme's name to the name field, and reads **Update and rename to <new>**
when the field differs from the stored name. They send `{theme: {name, mode: "update"}}`
and `{theme: {name, slot, mode: "new"}}`; if the theme was deleted meanwhile
the update's error shows and Save as new theme stays. The preview ends on dismiss, when the conversation closes
or the panel goes away, and on save once the preferences hold the saved theme
(a refresh asked during a settings save waits for the save, then fetches). A
slot naming a theme the list lacks shows the slot's built-in. **Plan usage** below them has a switch per plan
(Claude Code, Codex) for whether it shows in the sidebar and the desktop tray.
With no choice a plan shows when one of the backends baum uses is its own: the
reviews', the fixes' and decision capture's (Auto counts the first plan it can
read, Claude Code before Codex; the Anthropic API and Cursor have no plan). The
row says which. Flipping a switch is the person's choice and stays as chosen
when the backends change; "Use baum's default" gives it back. A change of backend reaches the
sidebar at its next reading (within five minutes) and the tray at its next poll. It is read and
saved through `GET`/`PUT api/settings/plan-usage` (`{provider, shown}`, `shown`
null to clear), and the sidebar reads again at once. Saves report failures
and keep the previous choice;
returning to a window rereads the saved preferences. Orange or red markers
beside section names identify issues needing attention. Fixes needs attention when it follows reviews whose
harness cannot fix. **Reviews** holds
the global review settings in three groups, so the agent and its model are
not read as part of what gets reviewed: **Automatic reviews** (whether, and
for which pull requests), **Agent and model** (the agent, its model and
effort, and its account) and **Review page** (tile reviews, and **How it
works**: a page per section, the default, or one scrolling page; see the
review page below). Its rows: whether reviews run automatically,
for which pull requests (a select of authored, requested, both, all open
pull requests in the repository, or "In my inboxes": those held by an inbox
whose own **Review automatically** switch is on), the **Agent** (Claude Code or Codex) and the
**Model**, a select of "Agent default" (no model: the agent runs its own
default, which is what an empty saved model and `auto` show, and where a newly
chosen agent starts), the agent's models and a custom name (saved when its
field is left or Enter is pressed) beside the reasoning effort ("Default
effort", which leaves it to the agent, then the levels onboarding offers for
the model, `modelEfforts`: Low to Max, and Ultra for Codex's delegating models;
a saved level the list lacks stays visible). The daemon's CLI reads the same
levels from `internal/config/efforts.json`, which the app's test checks. The rows of choices (`SettingRow`'s
`pick`) put the name and control on one line, every control at the same width
on the right, with the row's sentence under both; when the panel is narrower
than 40rem (a container query) the control drops below and fills it. The
harness is Claude Code or Codex
only: the daemon refuses `cursor-agent` and `anthropic` (400 when saving, a
failed job for one already in `config.toml`), and when neither is installed
the section says so. Each change is saved
at once, with "Saved" beside the title, through `PUT api/automatic`
(`enabled`, `backend`, `model`, `effort`, `pull_requests`), which the daemon
keeps as app preferences over the config file; `GET api/settings` reports the
effective harness, model and effort. Each section sends all its choices and runs one
save at a time; changes made while one runs are sent together afterwards, so
an older choice never lands after a newer one. A failed save shows the error
and puts the control back. **Fixes** chooses the agent that fixes: "Same as
reviews (agent · model)" (the default) or Claude Code or Codex, then a model
and a reasoning effort, sent as `fix_backend`, `fix_model` and `fix_effort`
(`""` returns to the reviews', effort included) and reported by `GET
api/settings`. Its Model list starts with "Agent default", an empty
`fix_model`, as the reviews' Model has. A chosen fix agent applies in every repository. A
**Network access** switch (on by default) is sent alone as `fix_network` and
reported as a plain boolean; it applies with or without a chosen fix agent and
is kept when the agent returns to the reviews'. On, the fix agent's commands
can install dependencies and fetch what builds and tests need; off, its
sandbox allows no connection, so it can't install dependencies. **Unit
reviews**, under Reviews, chooses the agent of the reviews of several pull
requests (a review unit's or a group's) the same way: "Same as reviews (model)"
by default (the model's display name, or the agent with a model it doesn't
know), or Claude Code or Codex with a model and a reasoning
effort, sent as `unit_backend`, `unit_model` and `unit_effort` (`""` returns
to the reviews') and reported by `GET api/settings`; it keeps the reviews'
account. Another agent, from `PUT api/automatic`, a proposal or `baum internal
reviews set`, drops the model and effort chosen for the last one unless the
change names them, as a fix agent's does. Its footnote says data extraction finds the units. **Review
bots** chooses whose bot comments fixes act on: a mode ("Act on every bot
except…" or "Only act on these bots…") and a list of logins, saved together as
`fix_bots` (`{"mode": "except" | "only", "logins": [...]}`, kept on blur or
Enter) and reported by `GET api/settings`; no logins means every bot, as before.
It is global; people's comments are not affected. **Data
extraction** has the same Agent and Model rows, its agent "Same as reviews
(agent)" by default. Under its switch, **Extract session goals** (on by
default, disabled but kept as it is while extraction is off) is sent as `scope` with the rest of the
section to `PUT api/settings/decisions`: it turns off reading what each agent
session set out to do in every repository: session units then come only
from the goals already read, and a new session makes none. A repository's
**Agent sessions** grouping is separate: off hides that repository's session
units, and on again brings them back, also while goals are off; while
Extract session goals is off, its row says so. While the
automatic reviews are set to Never, which pauses extraction too, both
switches say so.

While the agent of Reviews, Fixes or (its own) Data extraction is Claude Code
or Codex, a closed **Advanced** disclosure at the end of the section
(`AccountAdvanced`, open when a folder is chosen) holds **Claude Code
account** or **Codex account**: Default (the environment's, named in the
row's sentence), the other folders baum knows, written with `~`, or another
path typed and saved when its field is left or Enter is pressed. For Claude
Code it is sent as `claude_config_dir` or `fix_claude_config_dir` (`PUT
api/automatic`), or `claude_config_dir` (`PUT api/settings/decisions`); for
Codex as `codex_home`, `fix_codex_home` or `codex_home`. Each is sent only
when it changes (`""` returns to the default; fixes and extraction that follow
the reviews' agent have none of their own), and changing the agent clears the
other agent's. The daemon refuses a path that is not an existing directory or
that the agent is signed out with, saying how to sign in; the section shows
the refusal and puts the control back. `GET api/settings` reports
`claude_config_dir`, `fix_claude_config_dir`, `default_claude_config_dir`,
`claude_config_dirs`, `codex_home`, `fix_codex_home`, `default_codex_home`,
`codex_homes` and `home`. The sidebar's plan usage and the tray then show the
chosen account's plan too: the sidebar puts an agent's plans under one
heading, each on a line naming its folder ("Default" for the daemon's own) and
plan; the tray names it after the agent with the folder (`config_dir`,
`planName`). The capture note under Data extraction (`DecisionsDisclosure`)
says in two sentences what is sent, what never is, and that it needs the
hooks. In the desktop app, the agent selects of Reviews, Fixes
and Data extraction (and of Unit reviews and the session panel) label a CLI
that reports no sign-in "(not signed in)" and, when the app could look, one
it didn't find "(not installed)" (`agentStates`); while the agent a section
uses is one, its row says that section's jobs will fail and how to sign in or
that it needs installing. A job the daemon refuses because its agent can't
run answers `409` with `code: "agent_unavailable"`, the agent, and a message
naming it ("Codex isn't installed on this computer…"), which the app shows
where the job was asked for. An agent whose key the environment for agents
sets to a value that is not empty once expanded (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` or `CLAUDE_CODE_OAUTH_TOKEN`
for Claude Code, `OPENAI_API_KEY` or `CODEX_API_KEY` for Codex) counts as
signed in (`baum hooks status`). **Connections** holds the GitHub connection and, in the
desktop app, the Agent hooks card with installation, enablement, update
(to the latest plugin, without removing it first; shown with the installed
plugin version) and removal for each agent. **This computer** holds the diagnostics, the background
daemon note, **Jobs at once** (how many reviews, fixes and builds of changes run
in parallel, 1–4 and 4 by default, saved with `PUT
api/settings/job-concurrency` and reported as `job_concurrency` by `GET
api/settings`; the daemon applies it at once, and lowering it lets running jobs
finish), **Review time limit** (10 minutes by default; a review group gets half
as much again per member after the first, and a single pull request half as
much again per 5,000 changed lines over 5,000, each up to three times it) and **Fix time limit**
(how long a fix or a question to a review's agent may run, 30
minutes by default), each chosen from 5 to 240 minutes, and **Session time
limit** (how long one answer in the session panel may run; no limit by
default, or 5 to 240 minutes), saved together with
`PUT api/settings/time-limits` as `review_time_limit_minutes`,
`run_time_limit_minutes` and `session_time_limit_minutes` (0 is no limit; left
out, the saved one is kept), reported by `GET api/settings` and applied to runs
that start after the change (runs have no call or token limit unless the
config file sets one), in the desktop app the Command line card (inline CLI install,
update and removal) and Zoom, and the environment for agents. Home paths are
displayed with `~`. **Environment for agents** (`AgentEnvSection`) edits
variables set for every agent baum runs and for the git commands that commit
and push a fix: NAME/value rows (names `^[A-Za-z_][A-Za-z0-9_]*$`, no duplicates, at most
32) saved with `PUT api/settings/agent-env` (`{"agent_env": {...}}`; an empty
object clears the app's value). `GET api/settings` returns `agent_env` and
`agent_env_source` (`app`, or `file` while the config file's `[agent_env]`
applies, which the section notes). `~` and `$VARS` are expanded; the values
are stored on this computer, so no secrets belong there.
Automatic reviews are on by default. "Review pull requests automatically" is a
choice of four: Never, On open, On change and Always (default). Never is the
master switch (the desktop tray's pause sets it): it stops automatic generation
everywhere, and a paused state reads as Never. The others set `enabled` and
`updates` through `PUT api/automatic`: On open reviews a pull request once on
its own and gives later pushes no new automatic review; On change reviews once,
then on each push has the agent read what changed since the saved review and
write a new one only if the change would make a difference; Always writes a new
review on every push. The row's detail says what the selected choice does, and
"Which pull requests" shows whenever the choice is not Never. A daemon that
sends no `updates` reads as Always. "Largest pull request to review
automatically", shown with it, chooses the automatic size limit in changed
lines (1,000 to 100,000, 10,000 by default, or No limit), saved as `max_lines`
through `PUT api/automatic` (0 for no limit) only when it changes; a daemon
that sends no `max_lines` reads as 10,000. A larger pull request gets no
automatic review: the repository's notice is `too_large`, and its page's "No
review yet" says how many lines it changes over the limit, beside Generate
review. The desktop setup step offers the same four
as a segmented choice. Each
repository chooses "Global setting", "On" or "Off" (`automatic`: `null`,
`true`, `false`); only "Off" differs while the global choice is not Never, and
while it is Never a repository set to "On" is shown as paused by the global
switch.
Repositories lists picked GitHub repositories and their clones. Add repositories
opens the searchable account picker, the only way to add one: baum works with
GitHub repositories only. Explicit per-repository folder attachment uses any
matching remote, including an upstream remote in a fork clone, or one using
an earlier name GitHub forwards to the repository, which the picker and
Repositories rows then show (`earlier_names`) only while a clone's remote still uses the earlier name; a folder of another repository
shows the daemon's error naming that repository. Settings apply
to the repository through `PUT api/repositories/{owner}/{name}/settings`, with
automatic generation and decision capture only: the harnesses and models are
global; there is no spending cap.
Removing a repository unpicks it but leaves its files and saved
reviews on disk. Change local clone offers the existing clone registrations and
lets the person remove one or register another folder. Explicit unpicks are
remembered locally across picker reopens and app reloads; picking it again is
always available.

Each Jobs row tags its kind (Review, Review group, the fix's name, Question,
Details, Changes build) beside the repository, then names the pull request by
number and, when baum still lists it, its title, cut to one line. In place of
calls it shows when the job started (`started_at`, set when it first leaves
the queue and kept across a requeue) and how long it took or has taken so far;
a job still queued, or cancelled before it ran, shows when it was queued.
Jobs saved before `started_at` count from when they were queued.

The jobs list and the PR page mark an automatic job "Started
automatically because new commits were pushed" (or "because your review was
requested", "because the pull request was marked ready for review", or
"Started automatically again" for the one retry of a run a daemon stop or
restart interrupted); it is cancelled like any other. A stack gets no
automatic group review: its page's summary follows its members' reviews. A
review unit's review is generated automatically as its members change
([`reviewgroups`](../internal/reviewgroups/README.md)); its job, like any
group job's, carries no such mark.
Drafts get no automatic
review, but Generate works on them as usual. `automatic` SSE events (a notice,
and every repository's status after a settings change in any window) reread
the automatic state, settings, clones and pull requests.
Agent sessions in progress (`GET api/live-sessions`, tracked by the daemon from
hook events, see "Live sessions" in ARCHITECTURE.md) show as a compact "Agent
running" or "Agent idle" marker on the Pull requests rows of their pull request and on
its PR page's review rail. A session is a session whether it runs or not: the
Sessions row counts and lists every session the daemon lists on the pull
request (working, waiting, or ended and still listed) together with the
sessions linked through its commits, once each, and carries a pulsing dot
while one runs (amber while one waits on the person; the list slot's
`indicator`, and the same dot on that session's own row). The Sessions pane is
one list: the listed sessions first, each as a card (agent, working, waiting
or ended, title, branch, last activity or end, Open transcript and its
decisions), then the linked ones (`pullRequestSessions` in `src/review.tsx`).
Opening a session there, from its row, a quote of its prompt or any other link
to it, opens its transcript on the Sessions page (below) instead, at the prompt
a link named (`&turn=<n>`), in the review's place in the history so Back and
Escape return to the review. A linked session the daemon does not list goes
there once the daemon answers that its transcript is on this computer (read
from its agent's own store by its id), shown in the pane while it is asked;
one from another computer, or of an agent the Sessions page does not know,
stays in the pane. A listed
session that is also linked shows as the listed one until it ends, and then
as its linked row. "No agent sessions" shows only when there are none of
either kind. The Summary keeps a "Sessions in progress" panel of the running
ones above the review. The list is updated by the `live` event, which carries no
data: the app rereads the list. Only the agent, session id, state, times, last
event kind, why and since when it waits on the person with the one masked line
its agent showed, repository, branch, PR number, the session's title and its
activity (latest tool calls with masked targets, files written, latest assistant
message; see "Live sessions" in ARCHITECTURE.md) reach the app in the list,
never a path; a session's transcript comes only when the Sessions page opens it
(below). When a session ends the page
reads its sessions from disk again, where the full session is. A daemon without the record serves
none.
The PR page keeps its linked sessions and commits visible during background
refreshes, so their rows and an open transcript do not blink back to a loader.
Switching pull requests or review versions loads the corresponding list.

Decision capture (`GET api/decisions`, see the daemon's
[decision capture README](../internal/decisionlog/README.md)) adds
"Decisions (n)" to each row of that panel: the session's decision titles
behind a disclosure, and "Updated N minutes ago", "Capturing…" or why it was
not captured, in words (Cursor Agent as the review harness cannot capture),
followed by why capture will not run again (paused, off, off for the
repository, or not a picked repository; `capture_off`).
The PR page's review rail has a **Decisions** row above Sessions and
Commits, with the count (the viewer's `decisions` slot, `?pane=decisions`):
its pane lists, session by session as cards, only decisions assessed as relevant
to the PR's changes from its sessions, in progress or linked by the saved review, marking those
made after that review was generated "Provisional", ended sessions the
tracker still holds included (`usePullRequestDecisions`,
`PullRequestDecisionsPane`). A session's decisions are split into **Decided by
you** (the person's own, and those the agent proposed and they approved) and
**Decided by the agent**, each with its count; an empty group is left out.
The daemon checks relevance asynchronously and caches it per PR revision and
decision content. Pending checks, failures, unavailable context and uncertain
relevance have their own status text, distinct from no relevant decisions.
The page sends its current head with the read, so cached decisions from an
older head are withheld. Live session disclosures on a PR reuse this filtered
answer, with no additional full-session decision requests. Session-only views
and Timeline retain the full history. Stack panes union the member PRs' relevant decisions by ID and keep their
filtering status counts.
Each decision is one row to scan: its title, its
category as a pill and the time it was made, with its summary cut to a line
under it; the row opens to the whole summary, **Why** (its rationale) and its
files as code chips, code spans rendered as code. Who decided is the group it
is under; the alternative it rejected is not shown. The row is not drawn while no session has
decisions, a capture state or a capture in flight. It reads again on the `decisions`
event, which carries no data (events within 250 ms make one read), and when
the event stream opens or resets or the automatic switch changes. Settings' **Data extraction** section, in
Reviews, holds the switch for decision capture and for grouping pull requests into changes, the agent
("Same as reviews", the default, or Claude Code, Codex or the Anthropic API)
and the model (the harness's cheap default, or another of its models; a new
agent starts over at its default; unlike the other Model rows it has no
"Agent default", as extraction runs the cheap model rather than the agent's
own) and the reasoning effort, one per row like
the review settings and saved as they change, read with `GET
api/settings/decisions` and saved with `PUT api/settings/decisions`
(`enabled`, `backend`, `model`, `effort`; the whole object, `""` for the reviews' agent and the default model, which is saved as
none so it follows the agent). Only these
two answer with what the daemon makes of them: the harness extraction
resolves to (`effective_backend`), its model and whether the saved model is
ignored (unknown, with a note that extraction does not run, when no harness
resolves); the section reads them again when the review harness changes. A saved model it ignores is shown with a note naming the harness, so
choosing the default clears it. When the harness cannot be resolved the section says so, apart
from a check that did not answer in time. A repository's dialog turns capture off for it (`decisions: false`; on sends
`null`). The desktop setup's review step (which shows `auto` as the harness the daemon resolved, else
its own guess) offers the decision log model beside the harness, reset to that
harness's cheap model when the harness changes, and says what capture sends;
the default is saved as none, so it follows the harness, and a saved model
the daemon reports ignored (`baum internal reviews show`, with the harness it
resolved) is shown the same way while that harness is chosen, and kept unless
changed.

Custom prompts (the review, fix and extraction prompts) are read with `GET
api/settings/prompts` and, for a picked repository, `GET
api/repositories/{owner}/{name}/prompts`: `{"prompts": [...]}`, one entry per
catalogue prompt in catalogue order (`id`, `title`, `group`, `used_by`,
`default_text`, `default_version`, `custom_text` and `based_on` (null unless
this scope has its own text), `outdated`, `invalid` and `invalid_reason` (a stored text that no longer validates is shown but runs skip it), `safety_rules`, `missing_safety_rules`
for the text in force in that scope). A repository entry adds `source`
(`repository`, `global` or `default`) and `inherited_text`. `PUT
api/settings/prompts/{id}` and `PUT api/repositories/{owner}/{name}/prompts/{id}`
take `{"text": string|null}` (null or `""` resets, to the built-in or the global
text) and answer the updated entry. Errors are `{"message"}`: 400 for a text
that fails validation or a malformed body, 404 for an unknown id or a
repository that is not picked, 413 for a body over about twice the 64 KiB text
limit. An entry may also carry `invalid` and `invalid_reason`: a stored text that
no longer passes validation after an upgrade, which jobs skip.

**Settings › Prompts** (`PromptsSection`, `src/prompt-editor.tsx`) lists every
prompt under Reviews, Fixes and Data extraction.
Each row is one button, with no buttons of its own: a chevron, its title and what
uses it, and on the right only what sets it apart from the default, a **Custom**
pill and "Unsaved changes". A problem is spelled out on the row in the caution
colour: "Written for <based_on>; the default is now <default_version>", a custom
text that no longer contains a safety rule, or one not in use (`invalid`: "This
custom prompt is not in use: <reason>. Edit and save it, or reset it."; such a
prompt counts as not custom). The section list reads "N custom" and shows an
attention dot when any prompt is outdated, invalid or a custom one lacks a safety
rule. Pressing a row opens its editor beneath it (and closes any other), seeded
with the effective text (the built-in one globally); pressing it again closes it.
A segmented **Edit**, **Changes** and **Default** switch above the field shows
the text, a line diff (longest common subsequence) of it against the effective
text, or the built-in text read only; the field stays mounted while hidden, so it
keeps its undo history. Nothing is saved until **Save** (`PUT
api/settings/prompts/{id}`), which is offered only while the text differs from
the stored one, or from the starting text when none is stored, and one save or
reset runs at a time; **Discard
changes**, shown while there is a draft, goes back to the stored text, and **Reset
to default**, on the right, sends `null`. The editor is a monospace textarea over a
transparent mirror of its text, so the text of each safety rule is marked where it
stands (the switch's row has a key); the mirror is hidden from assistive
technology. Below the field the safety rules are a list, each with a tick or a
warning sign (and "present" or "missing" for screen readers), computed as the text
is typed, CRLF read as LF, with a warning, "This prompt no longer contains: …".
Saving stays possible and nothing is added back; the editor says baum adds the
output format and the delimiting of pull request data itself. A failed save shows
its message and keeps the text. `Esc` in the field gives it up first, without
closing a dialog around it. Undo is the app's (below); the textarea has neither
`value` nor `defaultValue`, as React writes either into its text node after every
keystroke, so the text is written only when it changes from outside.
A repository's page has a **Prompts** section listing the same entries with
their source: a **Custom** pill for the repository's own, a **Global** pill for
one inherited from Settings, and none for the default. Its editor is seeded with
`inherited_text`, its **Changes** compares with that text, **Save for this
repository** saves it, and **Use inherited** sends `null`. These save at once
through their own `PUT`s, which the section says. Typed text not yet saved is kept per prompt while the page is
open (a row shows "Unsaved changes"), so opening another prompt does not drop it;
leaving the page or the Settings section discards it, which the repository page says. On a review, the "Generated
with" line adds "Custom prompt (global)" or "Custom prompt (this repository)"
when the saved version's `prompt_source` (from `api/versions`) says so.
Analytics counts the decisions captured under baum's work.

**Settings › Tile library** (`TileLibrarySection`, `src/settings-tiles.tsx`;
`?page=settings&section=tiles`, with `&type=<name>` while a type is open) lists
the person's saved tile types (`GET api/tile-types`) as list rows: the title
(which opens the type), a **Custom** pill, the use-when line, where it came
from (Made in chat or Imported), where it is pinned, and when a review last
used it and in how many repositories (`used_at`, `used_in`, recorded when a
generated version is stored with a ready tile of the type; "Not used in a
review yet" until then). A row's menu has Open, Edit in chat, Export… and Delete. An empty library
says how to make a type: ask the session panel on a review for a tile, then to
save it. The section list's line counts the saved types. A type's pane (`GET
api/tile-types/{name}`, which never carries the HTML) shows its title with
**Rename** in place (`PUT api/tile-types/{name}/title`; Enter saves, Escape
puts it back; a rename is a new version), **Edit in chat**, **Delete**, the
use-when, glance and paths, the fill instructions and review checks behind a
disclosure, a preview of each sample (a segmented switch between samples): a
glance in a card at each declared size (third 344px, half 522px and full
width) and the detail, each in its sandboxed frame
(`PreviewFrame`, `src/tiles/custom/tile-frame.tsx`, fed by `GET
api/tile-types/{name}/preview?sample=`, which registers the frame document;
nothing in a preview jumps or asks), switches to pin the type to each picked
repository (`PUT api/tile-types/{name}/pins {repositories}`, written into each
repository's `settings.tiles.types`, at most 8 a repository; a repository
settings `PUT` without a `tiles` member keeps them), and its versions, newest
first, each earlier one with **Restore** (`POST
api/tile-types/{name}/restore {digest}`). Delete (`DELETE api/tile-types/{name}`)
goes back to the list with a toast whose **Undo** brings the type back pinned
where it was (`POST api/tile-types/{name}/undelete`). Edit in chat opens the
type's pane and the session panel: the page context is `{page: "settings",
section: "tiles", focus: {type}}`, its bar reads "Settings · Tile library ·
<name>", and the agent reads the type with `tile_type` and proposes a change
with `propose_tile_type`. A desktop shell that mounts no tile frames (Windows)
shows "Custom tiles aren't available in this version of the desktop app yet"
in place of the previews; everything else works.

**Export…** (the row's menu and the pane) reads `GET
api/tile-types/{name}/export`, the type's current version as a
`<name>.baumtile.json` file (`schema/tile-type-1.json`: the definition without
its digest, glance, review checks, `applies_with`, paths, the synthetic samples
and `exported {at, baum}`), and saves it through the desktop app's save dialog
(the `save_tile_type` command, `desktop/src/tile_files.rs`, which writes only
where the person chose, a file of at most 3 MiB under a tile type's name), or
as a download in a browser. **Import…** (the section's heading, and the empty
library) opens a file picker; the file's text goes to `POST
api/tile-type-files/check {file}`, which runs every import check without
saving, and a dialog shows the name it would get (saying so when its own is
taken and it gets a numeric suffix), the title, use-when line, glance, paths,
the fill instructions ("Given to the review agent when this type is filled"),
the review checks ("Instructions given to the review agent") and its
first sample as a glance and a detail in their frames. **Import** sends `POST
api/tile-type-files {file}`, opens the new type and says so in a toast. A
refused file names the reason under the heading. An imported version shows a
**Not checked yet** pill when no render check ran on it (`checked: false` in
the list and the pane): an import runs the render check on its samples when
the app can draw them and refuses a type that fails, and with no runner
available saves it unchecked until its first preview with one.

Every list page draws its list one way: Pull requests, the Inbox's queue, Sessions,
Jobs, Repositories and Manage inboxes. The page lies on the panel's warm paper
(`--surface-card`), its sections are `ListSection`s (`src/list.tsx`: a heading with a dot
in the section's tone, its name and count, folding where the list is long), and its
rows are `list-row`s spanning the panel between hairlines, with no boxed panels. The
row the keyboard is on, and the Inbox's selected pull request, take the same bar and
fill. Jobs groups its jobs under Running now and Finished, newest first in each. The
Changes and Analytics keep their own layouts.

A row carries no buttons. Its title opens it (a pull request, a job's pull
request, a repository's settings, an inbox's editor), and everything else it
offers is in its menu (`MenuButton` and `useContextMenu` in
`src/context-menu.tsx`), opened three ways: the row's ⋯ at its end, a right
click on the row, and ⌘. (Ctrl+. elsewhere) on the focused row. The ⋯ shows
while the row is under the pointer, holds the keys or has its menu open, and
always on a touch screen; it keeps its place while hidden, so nothing moves.
It is a WAI-ARIA menu button: named "Actions for <row>", `aria-haspopup="menu"`,
`aria-expanded` while open, and Enter, Space or ↓ open the menu on its first
choice, ↑ on its last. In choice menus (including Snooze and Save), ↑/↓,
`j`/`k` and Ctrl+N/P focus choices and wrap, keeping the page's selection in
place. Inline menus focus their first choice when opened. Home and End go to
either end. In a row's menu, another letter goes to the next choice starting
with it, Enter chooses, and Escape or Tab close it with the keys back on the
⋯. An on-or-off choice is
a `menuitemcheckbox` with its tick; what stops or removes something is in the
critical tone, set apart below a separator. A row offers only what applies to
it now, each choice with its key where it has one. Choices that open more
(a path form for a clone, a job's usage, a pull request's peek) open it under
the row. Pull requests: Peek, Merge… or the fix, the fix's transcript,
Generate review, Select, Open on GitHub. Jobs: Open pull request, Watch or
Transcript, Show usage, Cancel job. Repositories: Settings, Change local
clone… or, without a clone, Choose folder… and Clone it…. Manage inboxes:
Edit…, Move up, Move down, Show count in the sidebar. Snoozed: Bring back, Archive.
Sessions: the session menu below.

The Sessions page (`?page=sessions`) is a live feed of the same sessions, in three
sections drawn as every list (headings with a dot and a count, then rows between
hairlines, no panels). Each heading folds its section, as an inbox
bucket's does; Ended recently starts folded, and the fold holds while the app runs.
The keys move only through rows on show. The `live` event updates it and the sidebar count, and times
tick every second. The daemon keeps ended sessions for 24 hours, across restarts, and
leaves out a session that never had a conversation (no title and no activity).
Space on a focused row, in any section, peeks at the session under it (`SessionPeek`):
the row grows open, in its sand and behind its bar, the full width under the title:
"Original request", what its compaction summary (`summary`) says it was started for
without Claude Code's "Initial:" label and quotes, cut at two lines, and "Latest
response", the agent's last message rendered, each beside its label (above it in a
narrow window), scrolled past 22rem; what the user last wrote is on the row already. Space
again or Escape closes it, before Escape clears the row.

What the person does on the page (answering, replying, queueing, ending) is
confirmed in a toast: the app's own (`src/toast.tsx`; any page raises one with
`useToast()`), dark over the window's foot, saying what happened, what it was about
(the question, the command, the message) and the session with its agent's logo. It
goes after six seconds or when dismissed, is read out from one live region, and can
carry an action such as Undo; a failure shows in the critical tone.

A session card's ⋯, or a right click on the card, opens the app's own menu
(`src/context-menu.tsx`) in place of the browser's: Reply when the daemon offers it (`messageable`, with its
key r), Focus session or Show window when the daemon can bring the session forward
(see below, key f), Open transcript, Peek (Space), Open pull request when it has one, and End session when the
daemon offers it (`endable`). ⌘. (Ctrl+. elsewhere), anywhere in the app, opens
the focused element's menu (`useActionsKey`), as the Menu key or Shift+F10 do; here
it opens under the focused card. Ctrl+N and Ctrl+P (`useReadlineArrows`) move as ↓
and ↑ in every list and menu of the app, and in Go to, but not in a plain text field. In the menu the arrows move, Enter chooses, and a click
elsewhere or a scroll closes it; Escape closes it wherever the keys are and gives them
back to the row that opened it. In a field, or over selected text, the browser's menu
stays; everywhere else that offers no menu of its own, a right click does nothing
(`blockBrowserMenu` in `src/native-menu.ts`, installed by every window: the app, setup,
the tray and the connecting screen).

Undo and redo in text fields are the app's own (`installTextHistory` in
`src/text-history.ts`, installed by the app and setup windows), so a field
behaves the same wherever the app runs: every text `input` and `textarea`
keeps a history the app answers ⌘Z / Ctrl+Z, ⇧⌘Z / Ctrl+Shift+Z and Ctrl+Y
(not on a Mac) from, in the desktop app and in a browser. Typing is one step until a
pause of a second, a caret move or a switch between typing and deleting; a
paste, a cut or a line break is a step of its own. A step restores the text and
selection and sends an `input` event, so a React field's `onChange` follows; a
field whose text the page changed (a reset, a sent message) starts its history
again.

- "Needs you" (`SessionsPage` in `src/sessions.tsx`) shows only while something asks
  the person for a permission or an answer (`asks`), and "Waiting for you", after it,
  only while a session finished its turn or went quiet: the same rows, split by
  whether the session is blocked on a decision or only waits for the next word. Each
  lists the requests the app can answer first, then the longest wait. A session with a pending `permission`
  request (from `api/agent-requests`) gets an amber card titled by its tool ("wants to
  run a command", "wants to edit a file", "wants to use X"; OpenCode names its
  permission, so `shell`, `edit` and `external_directory`, "wants to work outside its
  folder", read the same way), the session's title and
  branch, the agent's last message, what the request would do (`code` rows in a dark
  mono block) and the buttons Allow once, one Always allow per suggestion, and Deny. A
  `question` request shows its options as numbered rows, each with its description
  under its label and "(Recommended)" as a tag (toggles and Submit for
  multi-select or several questions). Several questions show one at a time under a
  tab each, ticked once answered; a single choice moves on to the next unanswered
  question, and Back, Next and Submit sit under it. On a focused request card the
  number keys press its choices and Enter presses Next or Submit; where the card
  has neither (a permission, a single choice) Enter does nothing rather than open
  the transcript. A button disables the card and shows "Sending…"
  at once; the card says "Sent" until the next `live` refresh drops the request, and a
  409 `request_gone` shows "Already answered in the terminal". A green notice says
  what was done, and when nobody waits it reads "Nobody is waiting on you." with the
  last action. A session waiting with no request (it finished its turn, asks for
  something only its terminal can answer, or went quiet) gets a quieter card headed by the agent's
  mark, the session's title, its branch and the wait, then the opening paragraph of
  the agent's last message (at most two lines, its Markdown emphasis and code
  rendered) and the line it showed, plus "Asks permission in its
  terminal" or "Asks a question in its terminal" when only the terminal can answer.
  A session that went quiet (`quiet`: the daemon heard nothing for 10 minutes and no
  tool call of it is still running, as after an interrupted turn or an agent that
  died) has "quiet", in a muted tone, before the time since its last activity (a
  waiting one has "waiting" in amber), and no note. Rows carry the agent's logo, no
  status dot. Every card in Needs you and Running now shows the latest message the user
  typed (`activity.last_prompt`) on one line under its head, after "You". A session
  the daemon marks `messageable` (waiting at its prompt) can be replied to: r on its
  focused card, a click on it, or Reply in its right-click menu, opens a "Reply" box under it, Enter
  posts to `api/live-sessions/{agent}/{id}/message` and Escape closes it. The reply
  starts its next turn in its own terminal and the card moves to Running now; a
  notice says what was sent. One marked `endable` (waiting or quiet, Claude Code
  only) can be ended from its right-click menu, which posts `.../end`; the card leaves
  when the session's end arrives. Neither shows on a card until asked. A daemon without `api/agent-requests`
  shows no requests.
- "Running now" has one card per running session, ordered by the user's latest
  prompt (`last_prompt_at`, else its start), newest first, so the agents' steps
  do not reorder it, including one silent for a while
  whose tool call (a subagent, a long command) has not returned, or, from a daemon
  older than `quiet`, one quiet for a while ("Quiet for 12 min"): the agent, title, branch, pull request link, and the time
  since it started. From the session's `activity` it shows the opening of the agent's
  latest message on one line (its Markdown emphasis and code rendered), else, until
  the agent has said anything, the current step (the tool in its colour and its
  target); and "N files touched" before the time;
  without `activity` it reads "Active 2 min ago". r on its focused row, a click on it, or "Reply when
  it finishes" in its right-click menu, opens "Send when it finishes" while no message is queued (Enter posts a
  message to `api/agent-messages`, Escape closes it); the daemon delivers it when the session's turn
  ends, one per session, and the card then shows "Queued for when it finishes" with
  Cancel.
- "Ended recently" has one compact row per session that ended in the last 24 hours,
  newest first: the agent, title, how long it ran and the files it touched, when it
  ended.

The Codex model picker offers `gpt-6-luna` (the default), `gpt-6.1-sol`,
`gpt-6.1-terra` and `gpt-6-astra`, following the
[OpenAI model recommendations](https://developers.openai.com/codex/models).
Terra requires Codex CLI 0.159.0 or later. Other model IDs can still be entered
as custom models.

The Settings page has "Answer Codex approvals from the app" (`codex_approvals`, saved
through `PUT api/agent-requests/settings`, hidden when the daemon lacks the route):
while on, Codex hides its own approval prompt for up to 25 seconds while it waits for an
answer from the app.

A session the daemon can bring forward (its `focus`, absent once it ended) offers it
in its right-click menu, with the key f on its focused card, and as a button on
its transcript page, with the key f there too: "Focus session" when the daemon can select
its own tmux pane, terminal tab or Claude desktop conversation, "Show window" when
only the window it runs in. It posts `api/live-sessions/{agent}/{id}/focus` (see
"Live sessions" in ARCHITECTURE.md). What could not be done (a kitty without remote
control, a refused Automation permission) or why nothing could (the session's process
exited, no terminal attached to its tmux server) is a notice on the Sessions page; on
the transcript page the button reads "Focusing…" until the daemon answers, and the
note shows on its own line after the actions, a failure as an alert.

Inherited tmux variables without a recorded terminal do not identify a session's
pane. Codex's shared app server runs hooks separately from its terminal clients;
baum locates those clients by the thread ID in their terminal titles.
Connecting or updating Codex through baum automatically puts `thread-id` last
in `tui.terminal_title`, preserving the user's other title items. If an older
connection lacks it, Focus repairs the setting and asks the user to restart
the Codex terminal session and resume their conversation. No manual config
edit is needed. A unique matching tmux pane,
kitty tab (with remote control), iTerm2 session, Terminal tab, Hyprland window or
X11 window can then be selected. Shortened thread IDs need at least 24 characters;
missing or ambiguous titles produce a notice without selecting another session.
Sessions whose hooks still record their own terminal keep the existing focus path.

A session in Needs you or Waiting for you is not listed again under Running now; a session idle only
because it went silent, or with a reason this app does not know, stays there. Times
are relative where they are not clocks, with the exact time on hover. While anything
asks the person something (Needs you, `asksYou`) the sidebar's Sessions badge counts
those sessions in the caution tone; otherwise it counts the running ones, so a
finished or quiet session waiting for its next word does not raise it. The desktop app notifies when a session
starts asking for a permission or an answer (see the desktop README).

A click on a session's card (anywhere but its buttons, links, fields and reply
or answer box, and not while selecting text) focuses it and opens its peek and,
where the session takes one, its reply (a waiting session's Reply, a running
one's message for when it finishes, unless one is queued); a click on another
card moves both there. A click on a card showing both, or its peek where it
takes no reply, closes them; one showing only its peek (after Space or Escape
in the box) gains its reply. Its link (the waiting card's title, else the agent's
name), which j/k focus and Enter or o follow, opens its transcript; a click on it
peeks, as a click anywhere on the card does. For a pointer, Open transcript sits
at the right of the reply's field, or beside the latest response in a peek
without one, shown while the pointer is over the card or its peek.

The transcript opens at `?page=sessions&session=<agent>:<id>`
(`src/session-transcript.tsx`), on the Sessions page's paper. Its bar, titled
with the session's title (else "Claude Code session") after a back chevron
(Escape's hint while Alt is held), and two lines of small print under it stay
at the top of the page while the transcript scrolls: the agent, its state,
repository, branch, pull request and times, then its models, tokens, files read
and edited, lines and tool calls. The agent's compaction summary, when it has
one, is closed above the transcript. The transcript is read in one column held
to a reading measure, drawn by the viewer's `SessionTranscript` in its `log`
layout: each prompt under a rule in the app's accent, with the images pasted
with it as thumbnails that open full size; the agent named once per turn; its
messages on the way to its reply folded under "N progress updates"; its reply
in full, set as long text (headings, quieter code, spaced lists and tables). j
and k move a message at a time (prompts and replies, passing over the progress
updates; pressed again before the page has scrolled to the marked one, they
go on from it, as Space and Enter act on it), Space shows all of the marked one or less again, and Enter opens it
on its own, nearly the window's size, where j and k scroll it and Escape closes
it. It reads
`GET api/live-sessions/{agent}/{id}/transcript` (see "Live sessions" in
ARCHITECTURE.md) when it opens, 500 ms after the last of a burst of `live`
events, and every 3 seconds while the session works (15 while it waits for
you, never once it ended), since an agent writes its replies between hook
events. Each read names the version shown, so an unchanged transcript costs a
few bytes and draws nothing again; a new version keeps the turns the reader
opened (the card's source carries the version as its `revision`, so an opened
turn's activity is read again) and, when the reader is at the end of the page,
keeps them there, and so does what grows on its own after it is shown (a reply
measured and folded) until the reader clicks or
types; every session opens at its end, on its latest turn. A transcript the daemon
does not serve says why (the agent named no transcript, it is outside the
agent's session folder, the file is gone), and a failed read keeps what is
shown. The back chevron, `u` or Esc returns to the list. A reply bar stays at
the foot of the panel, at the foot of the window while the transcript is short,
while the session is not over: a reply to a session
waiting at its prompt, as the Sessions page's Reply sends it, or a message for
when a running session's turn ends, the queued message in its place once
there is one. `r` focuses it.

GitHub connection is available in Settings' Connections section and the
desktop setup's first step. Device sign-in requests repository and organization
read access. Workflow access is opt-in and offered only in Settings: Reconnect
is a split button whose menu adds **Reconnect with workflow access** (or
**Reconnect without workflow access** once granted), and Reconnect itself keeps
the access the connection has. A saved connection without workflow access says so
in small print, not a warning, since that is the default: pull requests
changing GitHub Actions workflows merge on GitHub. The panel's footer is a
short list (Access, Credential, Data); Access is left out for an explicit
credential, whose scopes are not known. Disconnect is the last choice in the
Reconnect button's menu. `POST api/github-auth/start` takes `{"workflow": true}` for that
choice; an empty object is a plain sign-in.
The desktop setup's GitHub step and Settings share
`src/github-auth.ts`. Sign in with GitHub starts device authorization through
the daemon and, in the same click, opens the fixed
`https://github.com/login/device` page in the browser and copies the code once
the daemon returns it (a clipboard write given a promise, since by then the
click no longer counts and the window has lost focus). Desktop setup instead
waits five seconds after the code is available before asking the native shell
to open the browser, leaving time to read the code and clipboard confirmation.
The launch does not wait for clipboard access; a failed copy offers manual
copying. Cancelling or leaving the step cancels that pending launch.
The panel observes only safe local connection status, every 300 ms while
sign-in is pending (1.5 s until the first answer) and not on a timer once
settled, with an immediate check when the window regains focus, and never while
the window is hidden. Go polls GitHub at GitHub's required interval,
even after the window closes. Denial, expiry, network failures,
missing scopes, revoked authorization and locked credential stores have retry
or reconnect controls. An explicit environment/config credential is shown
separately from the saved desktop account and continues to take precedence.
Disconnect removes only baum's saved credential, not the explicit override or
GitHub's authorization. Cached inbox entries and saved reviews remain readable
without signing in. Credentials never reach the UI.

Diagnostics (`GET api/diagnostics`, the `baum internal doctor` report) open
in a dialog from Settings' "Check this computer" button, which shows how many
problems they found. `?page=diagnostics` opens Settings with the dialog open;
the bootstrap page can carry `page=diagnostics` from the launch URL's
fragment. Desktop setup opens the inbox instead. The dialog groups the
checks into needs attention, working and details, and shows this user's home
directory, which the response's `home` names, as `~`. Each warning and
problem shows its fix. Copy puts the report on the clipboard as Markdown for a
GitHub issue, with the same `~` paths. The dialog asks for a fresh run
(`api/diagnostics?refresh=1`) every time it opens or re-runs; the daemon
otherwise serves a report up to 30 minutes old. The app reads the diagnostics once when it opens and,
while they find a problem, shows a notice on every page linking to them; the dialog
updates it when it runs the checks again. GitHub discovery shows a note only
when a refresh failed or the request allowance is used up; a cache that is
merely older than the poll interval is normal and says nothing.
The daemon keeps generating after the app closes, until "Quit and stop
background reviews" or `baum daemon stop`. Every other model call runs only
after an explicit generation or fix request.

Run workloads in the repository's `ui-test` Docker service (see root AGENTS.md):
`pnpm check`, `pnpm build`, `pnpm test:e2e`. `pnpm build` writes the assets the
daemon embeds to `../internal/localapp/dist`, which only a release commit (the
commit a `v*` tag points at) carries, so `go install` of a tagged version needs
no Node.js. The common `viewer-build` recipe also builds this bundle; a binary
built without it answers the application's page with a note saying so.

Browser tests run the actual daemon (`daemon.Run`, with its lock, credential
file and control socket in a temporary directory) serving a `uiserver.Server`,
registry, version stores, queue, `jobs.Local` and generation publisher. The
suite reads the launch URL from the daemon's `credential.json`, as the desktop
app does, and opens it a second time in a fresh browser context to check that
the credential survives relaunches. A temporary fixture git clone and fake
GitHub/model boundaries make the run offline and avoid personal session stores.
Before the browser suite build its Linux test helper in `oss-test`:
`CGO_ENABLED=0 go test -c ./internal/uiserver -o app/e2e/fixture`.
The suite keeps browser/daemon integration for credential bootstrap in a fresh
window, namespaced requests, saved review versions, automatic generation after
a head push and its persisted settings, a live redacted transcript without a
reload, merging a ready pull request, a review comment surviving reload and
submission, agent questions with citations and saved answers, inbox edits and
Undo through the real store, and a local feature's source transcript. Shared
viewer behavior is covered by the standalone viewer and hosted UI suites;
formatting, controls, filtering and state matrices belong in unit/component or
Go handler tests. Keep browser stories focused on one risky workflow and avoid
repeating them for themes or collecting screenshots on passing runs. The inbox
fixture uses the `state/inboxes` document in its shared `app.sqlite`.
`e2e/inbox-screens.spec.ts` takes pictures of the inbox pages, light and dark,
only with `INBOX_SCREENSHOTS=1`.

Screenshots for a pull request: `just local_app::shot '<route>' ['<selector>']
['<name>']` builds the app, rebuilds the fixture (it embeds the build) and runs
`e2e/shot.spec.ts` against the browser fixture, which writes
`oss/app/screenshots/<name>-light.png` and `-dark.png` (default name `shot`).
The route is the part after the launch URL, such as
`'?page=settings&section=reviews'`; a selector narrows the picture to that
element. `SHOT_WAIT` (a selector to wait for), `SHOT_WIDTH` and `SHOT_HEIGHT`
pass through, and `SHOT_FULFILL` (`'<glob> <json>'`) answers the daemon
requests matching the glob with that JSON, to show a state the fixture does
not hold, such as Linear disconnected. `screenshots/` is ignored by git and, unlike `test-results/`,
not emptied by the next Playwright run. The spec skips without `SHOT_ROUTE`, so
the e2e suites never take these pictures. The fixture holds demo data, not the
person's own.

Custom tile kit: `src/tile-kit/*.test.ts` load the kit's sources from
`../tiles/kit/v1/` and run them in jsdom frames the way a tile's frame does;
`pnpm test:unit` runs them again against the compacted script the daemon inlines
(`KIT_SCRIPT=inlined`, `../tiles/kit/testdata/v1.inlined.js`).
The overview page: `e2e/review-view.spec.ts` serves acme/demo#7's tile route
with the `baum.review/2` document of `src/review-view/fixture-1303.ts` and
checks the rail, the address, the file grouping and that no place scrolls
sideways at 390, 900 and
1440px; `REVIEW_VIEW_SHOTS=<dir>` also writes a picture of each place, light and
dark. It also removes an added tile and undoes it, shows pending cards on
their sections (both against routes it answers itself), checks that every
pull request, arranged or not, opens on the rail with no setting to choose a
page, and that a `baum.review/1` version draws the viewer's own Summary and
sections.
Custom tiles on the review page: `pnpm test:custom-tiles`
(`playwright.custom-tiles.config.ts`, part of `just local_app::e2e`) starts
the fixture with `BAUM_APP_CUSTOM_TILES=1` and runs `custom-tile-tests/`,
each opening a tile's place (`pane=tile&tile=<id>`, the rail's row of the
How it works section the tile stands on). With that variable the fixture
stores acme/demo#7's versions and #13 as `baum.review/2` documents with
their tiles (`browserV2`): #7's with the synthetic custom tiles on the
section of its first hunk, #13's with its composition's library and
authored tiles. The layout checks exercise the well-behaved tile and the library and
authored tiles at 1440px and 900px in light mode and 390px in dark mode.
A separate test changes the theme on an open frame. With `CUSTOM_TILE_SHOTS=1`
both suites capture all three widths in both themes in `test-results/custom-tiles`.
The escape probes on the real frame route (`tile-frames.spec.ts`) use a server
on port 4170 that must hear nothing.
The synthetic tiles share a section, so each test serves the document with
only the ones it drives (`showOnly`, which drops the others' tiles and tile
blocks).
The main suite starts the fixture without custom tiles.
`e2e/tile-check.spec.ts` (main suite) submits candidates through a route
only the fixture has (`POST api/tile-checks/submit`) and lets the page's own
runner draw them: one tile per problem in `e2e/tile-check/`, the built-in
library types and the starter, which pass, and a busy tile that a runner
claims and never answers, which hangs.
`just local_app::tile-kit-screens` composes the demo tiles in `e2e/tile-kit/`
(synthetic data) with the Go kit and takes pictures of them in sandboxed
frames under the frame route's headers, glance at each card size and detail at
720 and 360px, light and dark, into `test-results/tile-kit`
(`e2e/tile-kit-screens.spec.ts`, only with `TILE_KIT_SCREENSHOTS=1`); it also
checks that a throwing, network-using, failing and height-looping tile is
reported from a real frame. `pnpm tile-kit` regenerates the kit's tokens.
`just local_app::tile-type-screens [dirs]` checks tile type directories (the
tile library's by default; see `../tiles/kit/GUIDE.md`) with the Go library
check, then draws every sample and the schema's minimal and maximal samples:
glances at each declared size and on a phone, details at 720 and 360px, light
and dark, into `test-results/tile-types` with a glance contact sheet per type
(`e2e/tile-type-screens.spec.ts`, only with `TILE_TYPE_SCREENSHOTS=1`). It
fails on a script error, sideways overflow, an unresolved citation or a glance
that overflows its box (the maximal sample only warns).

Real reviews: a review page is designed against real data with pictures of
saved reviews from a dataset the person supplies, which is a directory of
review stores (`reviews/<machine>/<repo>.versions.sqlite`), bare mirrors of the
repositories (`repos/<repo>.git`), the app's database per machine
(`state/<machine>/app.sqlite`) and an index (`index/pulls.jsonl`,
`index/cases.jsonl`). Nothing from it is committed, and its path appears in no
file. From the repository root:

```sh
just real-review-screens /path/to/dataset [full|tiles] [owner/repo#12,owner/repo#40@2]
```

The recipe builds the app and the fixture, then mounts the dataset read-only
into the `ui-test` service, which runs the fixture and the script
(`playwright.real-reviews.config.ts`). It does not cut the container off from
the network (`docker compose run` has no option for it); the fixture itself
reaches nothing, since GitHub and model calls are refused.

`TestLocalAppRealReviews`
(`../internal/uiserver/real_reviews_fixture_test.go`, skipped without
`BAUM_APP_REAL_REVIEWS`) runs the real daemon on a temporary state directory,
with no model and no GitHub: it clones each repository from its mirror with
shared objects, so a hunk's excerpt is read from Git at the version's own
commits, puts every saved version of each picked pull request and its images
through the store's own `Put`, and answers discovery with pull request facts
read from the dataset's app database (the saved review's header where it has
no row). The reviewed head is reported as the pull request's head, so the page
shows the review as current; checks, merge state and conversations are not live.
Sessions, decisions and the Timeline are not served.

The pick is a list of `repo#number[@version]`, which opens that version (the
latest by default); the history lists every saved version. Without a list the
fixture chooses from the calibration split of the repository with the most
saved reviews (`BAUM_APP_REAL_REPOS` names others). `BAUM_APP_REAL_COUNT`, 14
by default, is the most it chooses. In priority order it takes the review with
the most sections, the highest risk, the most unassigned hunks, the most images
and the most threads, one with sessions of each agent, one of each size bucket
(xl, xs, m, s, l), one without images and one without threads, then spreads the
rest over the numbers, stopping at the count. A pull request named twice is
read once. It logs the chosen identifiers with
their tags and writes `picks.json` for the script.

`e2e/real-review-screens.spec.ts`, taken only with `REAL_REVIEW_SCREENSHOTS=1`,
opens each review with `?view=<view>` at 1440×900, 900×900 and 390×844, in the
light and dark schemes (the app follows the system's), waits for fonts, images
and spinners to settle, and writes
`test-results/real-reviews/<repo>-<number>-v<version>/<view>-<state>-<width>-<theme>.png`,
with a `-full.png` beside it that is as tall as the page's scrolling content,
and an `index.html` contact sheet in the directory. The sheet is built from the
run's own manifest (`run.json`), so it lists only this run's reviews; the
folders of earlier runs stay in place and are not listed. It lists what a
picture does not show clearly: a notice, an unavailable excerpt, an image that
failed, sideways scrolling, a full-page picture that is truncated, a detail
that was skipped for want of a document, and a review left unfinished after
`REAL_REVIEW_MINUTES` (8 by default). Expected 404, 502 and 503 console errors
from the refusing backends stay in `console-errors.txt` and out of the sheet's
error count. States are the `STATES` list at the top of the
spec: the page as it opens (`landing`, the Overview), a
detail (the first section) and its first hunk excerpt opened, and
"Where this fits" (`context`), the section's Code and Tests views,
Files changed grouped by type, tree and feature (`code`, `code-folder`,
`code-feature`), and the rail's Sessions and Commits pages and the first
session (`sessions`, `session`, `commits`).
`BAUM_APP_REAL_COMPOSITIONS` names a directory of presentations to serve in
place of the saved ones, each `<number>@<version>.json` (a replay run's
`composition.json`), with `<number>@<version>.document.json` replacing that
version's review too, so a replay run can be seen on the page.
A new page adds a state by adding an entry with the steps that open it.
`REAL_REVIEW_ONLY` limits the run to reviews whose `repo#number` contains the
text, and `REAL_REVIEW_FULL=0` skips the full-page pictures. The pictures hold
private content: keep them out of commits and shared services. The waiting and
capturing steps are in `e2e/review-screens.ts`.

Generation usage is retained as provider-reported input, output, cache-read and
cache-creation buckets, with available TTL, speed, prompt range and model-call
reports. Jobs save each update before publishing progress, including failed and
cancelled attempts. Provider-controlled model and speed strings appear only
after secret masking; progress retains numeric buckets while masking runs.
Budget tokens (the charged-token budget counter) exclude cache reads;
processed tokens include them. TTL, speed and prompt range appear only when
the provider reported them. Missing older accounting remains unknown,
and interrupted providers show reported subtotals rather than exact totals.
Saved review usage follows the version selected in history. Its cost reads
"At API prices": what the usage would cost at API prices, not what a
subscription charges. A cost is shown whenever any of the usage can be priced:
usage that is incomplete (a call still running or cut off), or that lacks a
speed, cache TTL or prompt tier, is priced at the lowest rates it could have
been billed at and shown as a lower bound ("≥") with a note naming what was
missing. Only usage with no tokens, or with no model the price list covers,
leaves the cost unknown, with a reason. Configured model identity is
distinguished from a provider report: when only the configured model is known,
its rates are used and the cost is labelled "estimated" with an explanation.
A running review is priced as its calls report usage, not only between calls
(at most every two seconds, as each update is saved): while the provider's
model and speed strings are masked, each attempt is priced at the configured
model's rates, or at the model it reported when none is configured, without
showing that string, and the exact cost replaces the estimate once masking
finishes. A run interrupted by a restart keeps its last estimate as a lower
bound. Each attempt is priced independently. A cost with `unpriced_calls` (a
feature build some of whose calls could not be priced) is also a lower bound. Pricing only reports: no budget, cap, confirmation or decision
about a run reads it.

GitHub browser coverage uses the real auth manager/controller with mocked
GitHub HTTP and credential-store boundaries. It checks device-page navigation,
clipboard access, reload/background completion, saved-account replacement and
use by generation, disconnect, and access to saved reviews. Denial, expiry,
network/scope/persistence failures and the endpoint namespace/CSRF matrix stay
in component and Go handler tests.

Linked session evidence on an open review refreshes every 30 seconds while the
window is visible, without reloading the review document. Polling allows late transcript/checkpoint arrivals
to appear; a transient poll failure retains the last successful evidence.

Live-session linkage reports `link_status` and `link_method`, with recorded
branch/upstream/HEAD evidence. Ambiguous matches have no selected PR. A
`stale` status shows no note on the session: the next lookup settles it. Recently
ended sessions can acquire a PR after ending, using their saved Git observation
rather than the current checkout. Active observations are also saved without
notification message text or local paths for restart recovery.

A session shows the PR of its agent's latest commit or push that has one,
wherever the agent ran Git (another worktree, or a branch it left), with
`link_method` `commit` or `push`, even when its directory has since checked
out another PR's branch (see "Commits and pushes" under "Live sessions" in
ARCHITECTURE.md). Its branch chip names that branch. Only a session with no
such commit or push shows its directory's PR.

A session retains up to 32 timestamped Git work observations across branch
changes; these are context associations, not asserted code contributions.
The daemon separately retains session-owned post-commit and pre-push hook
observations in the application database, beyond live-session expiry. Reviews,
bundles and feature attribution use post-commit observations as creation
links, even when transcript parsing misses the commit. Pushes alone remain
context. Existing saved hook records are backfilled on startup; failed writes
are retried without discarding the observations.

## Session panel

The session panel (`src/session-panel.tsx`) is a real Claude Code or Codex
session the person opens from any page, drawn as a drop-down terminal over the
page's panel: by default it slides in from the right of the window (or its
left, in Settings), as tall as the window, and sits beside the page's panel,
which narrows to make room; its grip is its edge towards the page, dragged or
moved with `←` and `→`, and it never leaves the page less than 320 px; a
window too narrow for both at their narrowest (320 px each) opens it from the
foot until it is wide enough again. Opened from the foot or the top of the
window instead (also in Settings), it is as wide as the page and is resized
by dragging its grip or with `↑` and `↓` on it. Its width is kept apart from its
height. It stays open across
navigation; whether it is open, its height, its width and the conversation it
shows are kept in this window's storage
(`baum.session-panel.v1`, `src/session-panel-state.ts`, which any page can
open it through), as the sidebar's fold is. The sidebar's **Session** button
and **Open the session panel** in Go to (⌘K) show or hide it. Its key
(`PANEL_KEY` in `src/shortcuts.tsx`: `` Ctrl+` ``, Ctrl on a Mac too, or Ctrl
with the key in the backtick's place on a layout where it is a dead key) works
anywhere, a text field included, but not under a dialog: with the panel
hidden it shows it, with the panel open and the keys elsewhere it puts them
in the composer, and from the composer it hides the panel. With Shift
(`` Ctrl+Shift+` ``, `isNewSessionKey`) it shows the panel on a new session from
anywhere, the composer included, as **New session** in the Sessions menu does:
what is typed stays, and the session starts with its first message. Escape in a field
of the panel, the composer included, empty or not, gives the keys to the
panel, and Escape anywhere else in the panel gives them back to the page (to
what had them before the panel took them), the panel staying open; the page
under it never gets either (a pull request's page would go back to its list). While
the panel has the keys and none of its fields does, which its edge shows in
the focus colour, the keys read its session and the page under it gets no
key that types a character, but for `?`: `j` and `k` go a message at a time,
marking it as the transcript page marks its own, `g` and `G` go to the
session's start and end, `↑`, `↓`, Page Up and Page Down scroll it, `Space`
shows all of the marked message or less again, `a` opens or closes its
turn's agent activity, `i` or `Enter` go back to the composer, and `q` hides
the panel. Page Up
and Page Down scroll the session from the composer too. A click in the page
gives the page its keys back. Going back to the app from another window
leaves the keys where they were: the panel takes them only if it had them
when the window lost them, until a click or key in the window says
otherwise, so a webview that restores its focus elsewhere cannot hand them
to it. The sheet lists them under "Session panel",
and while Alt is held (with the app's other hints) a line at the panel's foot
names the ones that work where the keys are: the reading keys, or in a field
`Esc`, Page Up and Down and the panel's key; the page's own key bar gives way
while the keys are the panel's. The composer reads as the session's last
line: taking the keys, the panel marks the latest message in view; `↑` with
the caret at the composer's very start leaves it for the session as `Esc`
does, and `j` past the last message, or `↓` at the session's end, goes back
to it.
The composer grows with its text, re-measured as the panel's width changes,
up to a quarter of the window (12rem at most), then scrolls. Opened, its
composer takes the keys; hidden, they go back to what had them before. The daemon's
routes are under `/api/console/` (see "Session panel conversations" in
`oss/ARCHITECTURE.md`; `src/console-api.ts`).

The page under it stays reachable: while it is open, the page's frame carries
`--session-panel-inset`, how much of it the panel covers. From the foot the
panel stays over the page, and the page (`.local-main`) and the review's own
scrolling panes end that much further down, so all of them scroll clear of it;
from the top, where the page's bars stick to its top, the page starts below
the panel instead.

Its bar names the conversation (its first message, else "New session"),
**Working** with the live dot while a turn runs, and **Sessions**, a menu of
the conversations, newest first, with **New session**, **Close this session**
and **Archive this session** (each asked first while a turn runs, since it
stops it); a closed one can be reopened and read, not written to. A right
click on any conversation in the menu (or the Menu key, Shift+F10 or ⌘. while
it has the keys: a `MenuItem`'s `actions` in `src/context-menu.tsx`) replaces
the menu with **Close session**, while it is open, and **Archive session**.
Archiving takes it out of the menu and removes the empty folder or the
worktree baum made for it, and the branch baum created (see "Session panel
conversations" in `oss/ARCHITECTURE.md`); the agent's own session stays. When
that would lose work (`409 unclean_directory`: changes, files or commits no
remote has), a dialog says what, naming a few paths, and **Discard and
archive** archives it anyway. Archiving the conversation shown goes to New
session. The menu stays open while the transcript under it scrolls. Under it, on one line in small print:
**Looking at**, the page the agent sees (the page context below, named by
`pageLabel`, with a pull request's or group's own name); **Directory**, where
the agent works (before it starts, a checkout of the pull request on a pull
request's page, else a new empty folder), with `directory_note` in the
caution tone when a pull request's conversation fell back to an empty folder;
**Agent**, its agent and model (the model the transcript names, once it does,
when none was chosen); **Mode**, Auto, Full access or Workspace, chosen before the
first message (the setting's default) and shown afterwards; and its cost once
a turn was priced (`≥` while part of it could not be). The page and the
directory give way first, cut with an ellipsis and whole in their tooltips.

The body is the session's transcript, read with `useLiveTranscript` through
the conversation (`GET api/console/conversations/{id}/transcript`), which
serves its session's transcript whether or not the Sessions page still lists
it, so an older conversation reopens with its transcript, and drawn by
`TranscriptReader` (the viewer's `SessionTranscript` in its `log` layout, as
the Sessions page draws a transcript), following the end while the reader is
there. What the transcript does not have yet shows under it in the same
style: the prompt just sent (at once, in the frame the message is sent), and
while the agent works its answer from the conversation's `progress` (read on
the `console` events) and the tool it runs, so feedback comes before the
transcript catches up. Until the transcript holds the prompt the whole answer
so far shows; after, only the turn's latest message (`progress.message`),
until the transcript holds that too, so each message of a turn of several
shows once. A transcript that cannot be read says so and why (its file gone,
or no session started yet), with the last answer when there is one. Before
the first message the body is an empty state saying what the agent will do
and where. The composer sends with Enter (Shift+Enter for a line break) with
the page context the person has open, starting the conversation first when
there is none; while a turn runs, **Stop** cancels it, and Enter (or
**Queue**) queues what is typed for when the turn ends. The queued messages
list above the composer, oldest first, each with **Remove**; once the turn
answers they go together, a blank line between them, as the next turn. A turn
that was stopped or failed leaves them there, saying they were not sent yet,
with **Send now**; the next message sent goes after them in the same turn. Closing
the session drops them. Undo in it is the app's, as in every field
(`src/text-history.ts`). A refused message comes back into the composer with
why (`closed`, `shutting_down`, or the queue's limits).

The agent's proposals (`GET .../proposals`, read again on the conversation's
`proposals` events) are cards under the transcript. A change (`diff`) shows
what it saves against what is saved now (`Diff`, as a prompt's) as text: a
prompt's `{text}` as its own lines, against the text that runs now (the
scope's own text, else the before's `inherited_text`: a repository's global
prompt, else baum's default), saying when it gives a repository its own
prompt, replaces baum's default or resets to the inherited text; other plain
fields as one line each; with **Save** and
**Dismiss**, and a field for the value the person types when the change needs
one (an agent environment variable's), which never goes to the agent. An
operation shows baum's summary: its action, its details, its model and effort,
and **Costs money** and **Can't be undone** where they apply, with **Confirm**
and **Dismiss**. A detail marked `quoted` is set apart as quoted data, never
as baum's words; one marked `by_agent` or `multiline` is shown whole,
scrolling in its box (which the keys reach) rather than cut. Confirm sends the summary's revision on
screen; a `409 operation_changed` replaces it with the new summary, says
nothing ran and asks again. A proposal made on another page says so and links
to it, and a `not_current_page` refusal says which page to open; a proposal
under the `app` page (a colour theme, a theme choice or a prompt,
`proposedPrompt`) is saved wherever the person is. A prompt's card is headed
with its scope and id ("acme/web's prompt · review", "Global prompt · review")
rather than the page it was proposed on. A comment
for the pending review (`propose_review_comment`, a `…:review_comment` change,
which replaces the earlier Ask's Add as comment) reads the pull request's
pending review again once saved, so it shows in the review at once.

**Ask** on a pull request's page is the panel's: the PR page's
**Ask** button and the key `a` call `sessionPanel.ask` with the pull request,
and an Ask about part of the review adds it as the focus (`{kind, id, title}`). The panel's host then opens the panel on that pull request's conversation
(`conversationFor`, once the conversations are read): the one it shows when it
is that pull request's and not closed, else the pull request's most recent
open one, else a new session, which the first message starts on the pull
request's page in its checkout. A conversation of another page or pull request
is never reused for it. Reusing the pull request's own keeps one session per
pull request working in its checkout, with what its agent already read, as the
earlier Ask opened the review's latest conversation. Nothing is typed into the
composer, which takes the keys. The Ask stays in the panel's state (not kept
across reloads) while the pull request's page is open, and `withPicked` adds
its focus to the page context's (beside the address's `anchor`), so
the page reported and each message carry it; the agent reads it with the MCP
server's `focus` tool. Above the composer, "About <title>" names it with
**Remove** (`sessionPanel.clearFocus`); leaving the page forgets the Ask.

The app reports the page the person has open (`PUT api/console/page`,
`usePageReport`) a moment after each navigation settles and again once the
event stream reconnects, whether or not the panel is open, so a conversation's
agent always knows the current page. The page context (`src/page-context.ts`,
`pageContextOf`) is derived from the address in one place, mirroring
`agentcontext.PageContext`: the sidebar's lists with their filters (the
address's other parameters, as the MCP server's links take them), a pull
request (repository and whole number, from its clone when the address names
one, with its anchor as the focus), a group, a session, a
job, a change, Settings with its section and a repository's page with its
section (an unknown one is General, or Reviews, as the pages open it). A
subject longer than the MCP server takes (1 KiB) is left out. `hrefOf` is its
inverse, the MCP server's `link`.
`oss/internal/agentcontext/testdata/page-contexts.json` holds the addresses
and their contexts, which both
`page-context.test.ts` and the MCP server's own test (`PageContext.Validate`
and `link`) check.

When the daemon runs no session panel (`GET api/console/conversations`
answers `available: false`), the button carries a `!` and says so, the panel
explains that baum could not open its sessions, and no page is reported.

Settings › Session panel (`section=panel`) holds the panel's setting
(`api/settings/panel`): its agent (**Same as fixes** follows the fix agent and
its model), the model of an agent chosen there (its list starts with **Agent
default**, and choosing an agent saves an empty model, which the agent runs as
its own default), the access of a new session
and the edge it opens from (**Opens from**). On the Sessions page a panel's session carries a
**Panel** tag, a session in its own empty folder is named "Session panel" and
placed in "Own folder", and its menu offers **Open in panel** instead of
reply, focus and end (a running one says so under its card). A finished turn
waits on the panel, not on the person: the daemon lists no waiting reason for
a panel session, so it is never under Waiting for you or counted in the
sidebar's badge, and `needsYou` leaves panel sessions out too. Its transcript
page offers **Open in panel** instead of Focus and has no reply bar, and a
pull request's sessions tag it **Panel** with **Open in panel** beside Open
transcript. The transcript page of a Claude Code or Codex session that ended,
or that the daemon no longer lists (such as a pull request's session opened
from its review), offers **Continue in panel**: it opens a panel conversation
that resumes that session in the directory it worked in
(`POST api/console/conversations` with `agent` and `resume`), or the one
already continuing it, and opens the panel on it, with the panel's model and
access. Why it cannot (it is still running, its transcript or its directory
is gone) shows as a toast. A session counts as running while the daemon
lists it as not ended, or, for Claude Code, while a process registered under
`~/.claude/sessions` runs it (including one that switched to it with
`/resume`), whether or not its hooks reached the daemon. Codex ends a
terminal's session within a minute of the terminal exiting, when its app
server lets it go.
Closing that conversation gives the session back: it is no longer marked as
the panel's. A message to a panel conversation whose session a terminal runs
again (`claude --resume`, `codex resume`) is not sent, and the panel says the
session is running in a terminal, until that terminal exits it.

## Review page

When **Loading review…** stays visible for two seconds, the page sends a
best-effort timing report to the local daemon, and another when the saved
review commits, fails or the reader leaves. In `daemon.log`, match **slow
review load** entries by `load`. The clock starts when React commits the
placeholder. Index refreshes share that clock. `attempts` counts document
reads and `aborts` counts those canceled while pending.

The latest attempt has unprefixed fields. Earlier attempts use `attempt_N.`
with their original number. The report keeps the first attempt and the 15 most recent ones.
`canceled_ms` records when the read stopped. The replacement's changed inputs
distinguish an index refresh (`index`) from a retry (`retry`). Other replacements
use `replaced`, and leaving the loading view uses `left`.

Times below are millisecond offsets from the start of loading.
`document_fetch_ms` and (for version 2) `tiles_fetch_ms` mark the calls to
fetch. The browser's resource timing supplies `send`, `first` and `end`
(request sent, first response byte, response complete). Zero can mean the
browser has no measurement yet. `ready_ms` marks the decoded review reaching
React. Compare it with `elapsed_ms` on the `committed` record to see time
spent waiting for the React commit. This does not measure the next screen
paint. Canceled reads may have no browser resource entry.

`document_pending` and `tiles_pending` count other unsettled calls through
this window's shared `request` helper just before each fetch. `pending` is
the count at report time and `peak_pending` the highest sampled count.
These include decoding and exclude event streams and other windows.
A timer samples every 250 ms while visible. `max_delay_ms` is the largest
delay beyond that interval, and `delayed_at_ms` marks when it ended.
Reports contain only numbers and fixed labels. They omit URLs, pull request
identifiers and content.

Every single pull request's review opens on the viewer's rail
(`src/review-view/`, drawn through the viewer's places seam by `useViewPlaces`,
with the viewer's `flatRail` and `ownFiles`) in every state; there is no other
layout, and no setting for it (the stored `review_page` appearance value is
ignored). The page always passes its places, with or without a document:

- **No review yet** (none asked for, queued, being written with no draft
  yet, failed, needing a clone, or still loading): the rail has Overview, How
  it works greyed with "No sections yet." under it, and Files changed with the
  pull request's file count when its facts are read (left out when the facts
  are unavailable), then Decisions, Sessions and Commits from the facts. The
  Overview is current and its pane is the page's placeholder: "Review
  queued", "Generating the review" (with Cancel), the failed job's outcome
  with Try again, "No review yet" with Generate review, "Needs a local
  clone", or "Loading review…". Files changed opens the viewer's own files
  pane on the facts (`pane=files`, `pane=file`); once a review lands, that
  address becomes the review's Files changed (`pane=tile&tile=code`, with the
  open file), replacing the history entry. The side pane starts folded.
- **A draft** and **every saved version** are drawn in the same rail, side
  pane and keys. Only the content of the Overview and of a section depends
  on the version shown: a `baum.review/2` version (and a draft) draws the
  Overview and section bodies below, and a `baum.review/1` version draws the
  viewer's own Summary and section pages (every block they show: behaviour
  steps, evidence, images, intent, entities, risks, agent findings,
  attention, and so on) in the pane, through the viewer's
  `ReviewPlaceContext.builtInPane`. The rail's How it works rows come from
  the version's own sections ("Where this fits" only for a version that has
  one: a `baum.review/1` context is part of its Summary), and Files changed,
  Decisions, Sessions and Commits are the same for both. `shellRequest`
  reads a version from `GET api/document` and, when it is `baum.review/2`,
  again from `api/tiles`; a `baum.review/1` version is kept as stored.
- **An earlier version** read alone or compared is drawn the same way, each
  by its own version's pages.

A group's or a unit's page (`src/group.tsx`) passes the same places, so its
review (always `baum.review/1`) reads as a pull request's does: Overview, How
it works and Files changed, its Summary and sections drawn through
`builtInPane`, each section with the pull requests it covers. A stack's page
is its overview and has no review of its own. On both pages the head, the
version menu, history, Compare, the side pane, the Decisions, Sessions and
Commits panes and the review dialog are the viewer's own. The rail lists, in
order:

- **Overview**, then **How it works** with "Where this fits" and each section
  nested under it (the group's own row opens the first real section; an
  obsolete section is muted), then **Files changed** with the number of changed
  files. These are the page's places; the rail's other rows are the viewer's.
  A brief (below) has no How it works.
- A section's row ends with how closely to read it: its level as five steps
  (the section's `level`, else its derived review score; 4 and 5 in the
  caution and critical colours, the rest quiet), named for assistive
  technology in the row's description. The sections that want a look come
  first, then the routine ones (mechanical, or rated 1 of 5) under a quiet
  **Low risk** label (words a reader knows without the rubric), each group in the review's own order, since sections
  often build on each other (`listedSections`; the keys step through the same
  order). A review whose sections are all routine has no label.
- A row gains a tick once the reader has been through its section: they
  stayed on it for a moment (`READ_AFTER_MS`, so stepping past with the keys
  does not count) and then left it, for another place or by closing or
  reloading the window. The ticks are kept on this computer
  (`localStorage`, `baum.review.read`, in `review-view/read-marks.ts`) for
  each review version, the 200 touched last; a new version starts unread, and
  an earlier version shown from history marks nothing. There is no way to
  untick a section yet.
- **Decisions**, **Sessions** and **Commits** are plain rows, with no
  disclosure and nothing nested under them (`flatRail`). Each has its count and a live or waiting dot, and opens a
  page listing the pull request's items; a session, a commit or a decision
  opened from there shows in the review pane and leaves its group's row marked.
  Files changed is the app's own place (`ownFiles`), so the viewer's Files row
  and its file tree are not drawn.
- The side pane has its usual tabs (Details, Activity, Comments, and the
  conversation) and starts folded on the page's own places, then stays as the
  reader leaves it. Where the panes stack, the rail is a sheet opened from the
  navigator bar, which also steps through the places.

The page reads each `baum.review/2` version from `GET api/tiles` (a draft's
from `api/jobs/{id}/draft?tiles=1`), which answers `{document}` with a
`baum.review/2` document (`oss/reviewv2/document.go`; `review-view/document.ts`
has its types): the summary with its `verdict` and `risk_why`, the
`overview` (`screenshots`, `diagram`, `intent`), the `context`, the sections
with their `gist`, `body` (blocks: `prose`, `points`, `note`, or a `tile` naming a tile the section owns), `risks` and `details`, and every tile
placed by its `owner` (`overview`, `context` or a section). `parseReviewV2`
reads it, dropping a malformed item (a section, step, risk, tile or intent row)
rather than the page. Tiles a section's body does not place (a person's own
among them) follow it, and a tile block naming a missing or another section's
tile is ignored. The daemon completes every served document (the stats, each
section's `derived`, a code tile's `text`), so the page reads them as served;
a `baum.review/1` version's summary and steps become a prose and a points
block in `review-view/from-v1.ts`. The page reads only this document. The review viewer
around them (the head, history, side pane, comments, selection and keys) and
the viewer's parts they draw (citation chips, images, diffs) read a
`baum.review/1` review, which `chromeOf` makes from the document: what
`baum.review/2` has no field for (the author, agent reviews, evidence) is
empty there. A `baum.review/1` version is read as stored. It has no tiles:
it shows the viewer's Summary and sections, and `review-view/from-v1.ts` only
builds the rail's model (the sections and the file list) from it.

- **Where the reader is** stays in the address, so a reload, Back and a link
  land there: the Overview is the Summary (no `pane`), How it works is
  `pane=section&section=<id>` (`context` is "Where this fits"; a risk's
  `pane=risk` opens its section at the risk, and the Changes its first
  section), and Files changed is `pane=tile&tile=code&tile_item=<path>` (the
  address keeps `code`). A link to a tile opens the section it is placed on.
  The Files changed row opens the first file that is not generated.
- **Overview**, always in this order: the summary (`summary.text`), what to
  decide (`DecisionPart`, one card), the description's clips of the change (`overview.videos`, under
  Video), what it looks like (`overview.screenshots`), the main diagram
  (`overview.diagram`) under its title, the tiles the person added to the
  Overview (owner `overview`, with their pending cards), and what was asked (`overview.intent`,
  else each linked session's first prompt), each linking to the prompt in its
  session.
- **What to decide** opens with the verdict: its decision as a pill (Safe to
  merge, Look first or Changes needed for `approve`, `look_first` and
  `request_changes`) and its sentence, on every review that has a verdict,
  points or not, beside the risk score, its meter and its level. A verdict
  with steps to take after merging (points with `when: "after"`) adds a
  second pill counting them ("2 steps after merging"). Under them is
  the list of what to check (`decisionChecks` in `review-view/model.ts`):
  first the steps after merging, one tinted group under one label, each with a
  checkbox, its `detail`
  (exactly what to do and what happens until it is done) and its `link` to
  where it is done, shown only when it points into the pull request's own
  repository on github.com (`repositoryLink`); then the verdict's points that
  block the merge (each linking to its section), then the open risks of the
  sections still in the code that are above low, the most severe first, each
  opening its section at the risk. The low risks are folded under their count
  ("7 low risks in 5 sections"), since most risks are low and the list is for
  what needs a look. A point's or a risk's menu (its ⋯, or a right click)
  offers **Add as comment**, which opens the Comments tab on it (the risk, or
  the point's section, placed on the code it cites) with its text already
  written, to edit before saving; an earlier version offers none. Last comes
  why the score is what it is (`risk_why`, or else the score's first reason). The risks still stand on their sections; a
  brief lists none here, since its section is on the same page. A ticked step
  is saved in the inbox's record (`steps`, by pull request, each step by its
  text, so a new version that keeps a step word for word keeps its tick) by
  `useAfterSteps` in `up-next.tsx`, and ticking follows the pull request.
- **A brief** is the review of a small change, read whole on the Overview, so
  a five-line change is not spread over four places with its diff on none of
  them. A review is a brief (`isBrief` in `review-view/model.ts`) when it has
  one section and none left from earlier commits, changes at most 60 lines
  (`BRIEF_LINES`, added and removed), has an assessed risk of 1 or 2, and has
  nothing placed on "Where this fits". The rail then has no How it works:
  Overview, Files changed and the viewer's rows. Under what to decide the Overview
  shows what the one section says (its body and risks, without its gist, which
  would restate the summary) and then **The change** (every changed file's
  diff, as a section's Code view draws it), then the Overview's usual parts, and
  last "Where this fits" in a fold that starts closed, its files opening in
  the dialog. An address that names the section, a risk or a tile of it shows
  the Overview. There is no setting: a review that stops qualifying (a second
  section, a higher risk, more lines) reads in the full layout again.
- **How it works as one scrolling page** is the reader's choice (Settings,
  Reviews, Review page; `how_it_works: one_page`). The default stays a page
  per section, which suits reading with the keys; the one page suits a mouse.
  When chosen, the pane holds one document (`review-view/how-it-works.tsx`):
  "Where this fits", then every section in the rail's order, each drawn as
  its own page draws it, with a rule between them.
  - The rail is its outline. A row scrolls to its section, and the row of the
    section being read is marked and follows the scroll (`scroll-spy.ts`: of
    the sections whose top is in the upper third of the pane, the one nearest
    the top; the first before any reaches it and the last at the page's end).
    A section the reader was taken to stays marked until they scroll.
  - The address names the section being read. A jump adds a history entry;
    scrolling replaces the current one.
  - j and k run on across sections. After a jump to a section (its row, or
    Shift+J and Shift+K) the next j marks that section's first block and k
    the block above it, whatever was marked before: the page names the part
    with `data-review-keys-from`, which the viewer's item keys use up. h, l
    and `]` act on the section being read.
  - Each section keeps its own side column, which stays within its section.
    Its fold and width are shared, so opening one opens all. A column draws
    its code only near what is on screen, once the page rests.
  - A section is read (its row ticked) once it was the one being read for the
    usual time and the reader moved on.
  - Two versions compared, a brief and a `baum.review/1` version keep their
    pages.
- Each part of "Where this fits" is a stop of j and k and is washed while they
  are on it, as a section's blocks are, in both layouts.
- **How it works** lists "Where this fits" first in the rail (the review's
  context, its files as chips, and the tiles `context` owns) and opens on the
  first real section. A file chip there opens the whole file at the review's
  head, never its diff, even for a changed file: the page and the group page
  give the route through `RepositoryFileSourceContext`, for the version each
  pane shows (two compared versions read their own), and `RepositoryFileView`
  reads it. When the section is wide enough for two columns (as a section's
  views), the file shows in a column beside the context, sharing the section
  column's width and fold (`]`, folded at first; a chip unfolds it and marks
  itself pressed); otherwise it opens in `RepositoryFileDialog`. A directory
  still opens GitHub, and a draft keeps the chips' former behaviour. The sections are the rail's rows, not a list in the page. A section shows its
  title, then a row of views, each with its count and disabled (never hidden)
  when the section has nothing for it: **Overview** (its gist, then its body block by
  block, then its risks: prose at reading width, points as hairline lines that
  open to a detail and the files they cite (in a block where some point has a
  `tone`, every line leads with a mark in its tone's colour: a dot for `new`,
  `good` and `muted`, a filled square for `bad`, a hollow one for `missing`
  and a grey ring for plain), a note with a left
  rule (a note's `kind` puts its icon and word before the text: a caveat in
  the caution colour, a decision, unchanged or a follow-up), and tile
  blocks under their own titles (`ViewTileCard` with `variant="bare"`,
  described under Tiles below). "Writing details…" or "Details unavailable"
  with Retry comes from its `details`), **Code** (its code, config and
  migration hunks, file by file, drawn as Files changed draws them, and its
  generated or vendored files folded at the end), **Tests** (its test hunks,
  under a line counting the tests by change, each file's diff headed, above
  its code and still shown when the code is folded, once the hunks the review
  left out are loaded, by New file or Deleted file and the tests it adds,
  renames, changes or removes by name, read from the lines (Go's
  `func TestX(` and its benchmarks, fuzz tests and examples, JavaScript's
  `it("…"` and `test("…"`), then under Helpers and setup the functions,
  types, variables and imports it changes by name and its Other lines. A test
  removed with another added in its place, or beside one with a like name, is
  renamed; like-named tests in different `describe` groups stay separate
  rows, and a group's lines between its tests count as its Other lines. A file whose tests can't be read with confidence (another
  language, a name built at run time, a change inside a block that opens
  above its hunk) says so. A row marks its change unless the file's New or
  Deleted already says it, gives line counts only for a changed or renamed
  test, and sets a sentence name as prose and an identifier as code; a list
  longer than eight shows its first five until asked for the rest. A row
  brings the line its test or helper starts at into view, unfolding the code
  if needed, and flashes it), **Session** (the prompts and session events its
  summary, steps, risks and tiles cite, quoted with when and who, each linking
  to its turn of the transcript) and **Docs** (its docs hunks). Code, Tests and
  Docs count files, Session quotes. The view is `section_view=<view>` beside
  `section=`, and opening another section opens its Overview. From 64rem of
  section width the Overview stands in a left column and the other views sit
  beside it in a right column with their own row (no Overview tab), showing
  the view asked for, else the first that has something; that column sticks
  under the bar and scrolls on its own while the Overview scrolls. Its divider
  resizes it (dragged, or with the arrow keys; the width is remembered, and
  the Overview keeps at least 360px), and its chevron or `]` collapses it
  to a strip so the Overview takes the section, until expanded again. `h`
  and `l` step through the section's views that have something (with the
  Overview too while it is a tab), wrapping as the row's arrows do; in the
  wide layout they unfold the column first if it was collapsed. While the
  right-hand sidebar has the keys it keeps `h` and `l` for its own tabs.
  With two versions compared, the version that has the focus takes them,
  and a section with no other view leaves them to the other. It
  starts collapsed until the reader first opens it, then stays as they left
  it (`section-split.tsx`). Its code is drawn a frame after the section, as
  work React can drop, so a big diff never holds the Overview back. An excerpt of code in the Overview (a
  step's or a risk's file chip) opens in that column, expanding it if
  collapsed, in the view that draws the file, scrolled to the first line
  from the one it names, and the Overview stays where it was; a file the
  section doesn't draw opens in Files changed as before. Opening a point's
  row does the same for the first file it cites that the section draws,
  while the column is open (`side-reveal.ts`); a collapsed column stays
  collapsed. The keys (`j` and `k`) go through a points block row by row,
  and `Enter` or `Space` opens the row they are on. A section with nothing but its
  Overview keeps one column. The full review's check
  callouts and line counts are not shown.
- **Changed images and videos** (`src/media-change.tsx`) are shown themselves
  wherever a file's diff is: Before and After side by side (one above the other
  in a narrow pane), or the one side an added or removed file has, each with
  its size in pixels. A renamed file's Before has its old name. An image opens
  in the image viewer and a video plays in place. An SVG, whose change is also
  code, is drawn above its diff. The bytes come from `api/media` (a group's
  from `api/groups/<id>/media`), read from the clone at the version's base and
  head; a side that cannot be read there, such as a Git LFS file or one over
  100 MiB, says so, with the link to GitHub in the file's header. A file is
  taken for an image or a video by its extension (`mediaKind`).
- **Files changed** (`code-tab.tsx`) lists every changed file beside the open
  file, or above it when the review pane is narrow. Beside the diff the list
  holds its place (`sticky`, as tall as the panel that scrolls it, with its own
  scrollbar) while the diff scrolls, and scrolling the diff never moves it; the
  open file's row is kept in view by scrolling the list alone. Opening a file,
  from the list or with the keys, takes the diff back to its top. Above the
  list a **search field** narrows it to the files whose path
  holds every space-separated word, each as a run of the path or as characters
  in order (`rmgo` finds `remote.go`), without regard to case
  (`file-search.ts`); the matched characters of a name are marked. A search
  opens every directory of the tree that holds a match, hides the rest, and
  says "No files match" when there is none. A **Clear search** button at the
  field's end, while it holds text, empties it and leaves the focus there. `/` (and `⌘P` on a Mac, where
  Ctrl+P is the app's ↑) focuses the field; `↓` and `↑` move through the
  matches, `Enter` opens the one marked (the first), and `Escape` clears the
  field, then leaves it. Beside the search, a **filter** button opens a menu
  (`file-filter-menu.tsx`) of the kinds of file the pull request has (code,
  tests, docs, config, generated) and the sections that explain its files,
  then "Not in a section", each with its count and ticked while its files
  show. A click turns one on or off; **Only** on the row under the pointer
  (`o` from the keys) shows it alone, and **Show all** turns every one back
  on. A file shows while its kind does and any of its sections does
  (`keptFiles` in `model.ts`). The kinds left out are kept in the browser
  (`localStorage` `baum.review.hiddenFileKinds`; when storage is refused they
  hold for the page), so they are the same on the next pull request; the
  sections left out are the pull request's own, kept while the page is open
  (`file-filter.ts`). The icon is lit, and its label says how many files show,
  while any are left out. A line over the list then says how many of the
  pull request's files the filter hides ("10 of 17 files hidden") with
  **Show all**, so kinds carried over from another pull request are never
  hidden silently; a filter that leaves none says "No files match" with
  **Show all files**. Either Show all moves the focus to the search field.
  The list is a tree that folds and unfolds
  (`file-tree.ts`): directories first by name, then the files by name, a
  directory with no file of its own and one directory joined to it
  (`oss/internal/jobs`), each level indented from the one above. Opening a
  file opens the directories that hold it, and the reader may close them
  after; the folds are kept per pull request while the page is open, also
  across other tabs, and a search holds every directory with a match open
  without recording a fold. Its rows are buttons: a directory has
  `aria-expanded`, `↑` and `↓` move between the rows on show, `→` opens a
  directory or goes into it, `←` closes it or goes out to the one holding it
  (the page's own `j`/`k` and arrow keys stay out of the way while a row has
  the focus). A row shows the file's name and its added and removed lines. `j` and
  `k` step through the files in the order the list shows them. The open file
  shows its hunks under a header that names the sections explaining it, each a
  link; nothing is pinned under a hunk, since a section's steps and risks are
  read in its Overview. A code chip anywhere on the page opens its file here.
  `/`, `⌘P`, `⌘F` and `⌘G` go to the pane the reader is in when two versions
  are compared (the one last clicked or focused, else the current one's).
  `⌘F` (Ctrl+F elsewhere), when a file is open, opens a **find bar** pinned at the top of the diff's
  column (`find-bar.tsx`): it searches the text of the open file's code lines,
  not their numbers or +/− marks, counts the matches ("3 of 12"), and has
  previous and next buttons, a match-case toggle and a close button. `Enter` and
  `Shift+Enter` (or `⌘G`, and `⇧⌘G` from the bar, which elsewhere opens the pull
  request on GitHub) go to the next and previous match, going round at the
  ends, and `Escape` closes it. The matches are marked with the CSS Custom
  Highlight API (`::highlight(code-find-0)` and `code-find-current-0`, with a `-1` pair for the second of two compared versions, in
  `style.css`, in palette tokens), so the diff is not touched; the current one
  comes to the middle of the panel. The diff is read again when its DOM changes
  (the syntax highlighter swaps the text after the first draw, debounced), when
  the open file changes and when the query changes. A generated file that is
  still folded says so in the bar. The highlights are cleared when the bar
  closes. The pure parts (finding matches in lines, stepping, ranges over a
  highlighted line's text nodes) are in `find-in-file.ts`.
  **Code intelligence** (`code-intel-*.ts(x)`, `code-token.ts`, `code-place.ts`):
  the daemon's `api/intel/*` routes (see the daemon's README) answer for the
  head being reviewed, so the diff's lines with a new-side number (context and
  added) and the whole-file view are interactive, in Files changed and in a
  section's Code, Tests and Docs views (and the Overview's diffs), whose
  places open in Files changed; removed lines are not, and
  an earlier version, a draft and the sample review have none. The page reads
  the line and the name under the pointer from the DOM (the caret position in
  the row's code cell, then the identifier around it: letters, digits, `_` and
  `$` of any script, as a UTF-16 index), so the diff's own components know
  nothing of it. On supported languages, a name hovered for 400 ms highlights
  the token and shows a compact **Loading…** status pill with `NineDots` if the
  language server takes more than 150 ms to answer (avoiding flashes on words
  without hover info such as string literals or comments), and then shows the
  language server's hover (markdown, rendered without raw HTML) with
  **Definition** and **References** and, under ⋯, **Type definition** and
  **Implementations**. If the language server reports unavailable (starting,
  missing server or missing toolchain), a compact status note says why—with a
  **Set up** link to Settings › Reviews › Language support when a server or
  toolchain is missing—and dismisses when the pointer leaves. Holding `⌘` (Ctrl
  elsewhere) underlines the name under the pointer, and `⌘`-click goes to its
  definition; a right click offers Comment (on that line, as anywhere in the
  review) and then the same actions; with a word selected in a
  line, `F12` goes to the definition, `⇧F12` finds references and `⌥F12` peeks
  at the definitions. One definition in a changed file opens it in Files
  changed at the line, which scrolls to the middle and flashes; a line outside
  the diff, or a file this pull request does not change, opens the **file
  view**; several definitions, and any references, open a **peek panel** under
  the line, grouped by file with the target line marked (`↑`, `↓`, `Enter`,
  `Escape`; "Showing the first 500" when the daemon cut the list). A file
  outside the repository (a dependency, or the language's library) opens read-only in
  the file view, labelled "Outside this repository" with the daemon's display
  path, without navigation of its own; one with no preview is listed by name
  only. When the daemon cannot answer (no server, no `go` or `cargo`) a small
  note says why. The file view is the whole file at the head (`repository-file.tsx`,
  virtualised and highlighted) scrolled to and flashing the line, with the
  lines this pull request added tinted; a changed file's header has **View
  whole file**, and the file view's, **View the diff**. A diagram source link opens
  the first cited line. A code excerpt opens its first highlighted line or
  the start of the excerpt. Files changed records the place in `tile_item`
  as `path` (the diff), `diff:path#L42` (the
  diff at a line), `file:path#L42` (the whole file) and `external:/abs/path#L42`
  (outside the repository), so Back returns to the place left, at the scroll it
  was left at. A status line above the file search says, per language of the pull
  request, installing, starting, indexing, ready or unavailable (the reason in
  its tooltip), read again every 2 s while one is not ready. A language says
  ready for 4 s after it becomes ready, then goes from the line (and the line
  with it once every language has), once per review while the page is open, so
  coming back to the tab does not say it again; the other states stay. When a language
  server or its toolchain is missing (`missing: true`), it shows a **Set up**
  link to Settings › Reviews (`#language-support`). Settings › Reviews includes
  a **Language support** section (`settings-language-support.tsx`, backed by
  `api/settings/language-servers`) showing each supported server and letting the
  person download (or remove) pinned servers into baum's own state folder
  (`<state>/language-servers`), separate from `PATH`. The languages are
  TypeScript and JavaScript, Go, Rust and Python; Go needs the `go` command and
  Rust `cargo` on the machine.
  Names are marked with `::highlight(code-intel-token)` and `code-intel-link`.
- **Tiles** have a title and may carry a caption and citations. Native
  diagrams (`native-tiles.tsx` and `visuals/`) open in a larger window
  within the page. The diagram moves there and back, so the reader can
  keep a selection, open details or a comparison when switching sizes.
  Escape returns to the same place. Links under the diagram open its
  first two source locations in Files changed. Expand the source count
  to see full paths and the remaining references.
  - A path follows one thing. Short paths can run across the page. A long
    path, a flow with branches or a path with too little room runs down the
    page, with numbered steps. Follow an exit, shortcut or branch from the
    step it leaves. Open a step to read its `more`, or open all the details
    together. Separate lanes show parallel routes. A band marks steps
    that belong together.
  - A graph shows states, retries or connections with labelled arrows.
    `graph-layout.ts` lays out the measured boxes with dagre. The page
    tries both directions and several line lengths, keeps small labels
    legible and offers a fitted view of large graphs. Pick a node to
    trace what goes in and out, or read the connections as text.
  - A decision lists the conditions in order, grouping consecutive identical
    answers. The first match wins. Step through the checks with Yes and No,
    revisit an earlier answer in the list below or start over.
  - A sequence puts the numbered messages beside the parties' lifelines.
    A loop goes back to the sender, a dashed line is a reply and a cross
    marks failure. Pick a party to highlight its messages. Changes show
    which steps are new or changed and can include the old wording.
  - A table lines values up under their headers. The first column names
    the rows. A cell with `was` preserves the previous value. The compact
    view can show a recurring previous value once, group identical answers
    or put a fact shared by every row below the table. Switch to the full
    rows to see the original order and values. Compare two named rows to
    see their differences side by side. A long table counts the rows still
    folded, including how many changed.
  - Columns hold independent lists or, with `rows`, compare items the
    writer paired. Similar texts highlight just the differing words.
    A gap preserves the place of an item present on one side only.
  - A `mermaid` tile is a diagram in Mermaid's
    language, any kind, drawn by Mermaid (`mermaid-tile.tsx`, loaded the first
    time one is drawn) with `securityLevel: strict`. The daemon has taken out
    the diagram's own styling, so its colours are the app's: the theme's
    tokens, resolved where the tile is (a custom theme's and a preview's
    included), become Mermaid's theme variables, and the tone classes a node
    may carry (`new`, `good`, `bad`, `muted`, `missing`) are styled in
    `mermaid.css`. The reader also applies the chart palette to the fixed
    colours that C4, Sankey and radar charts write into their drawings.
    Labels on branches, slices and tasks use the theme's text and tinted
    backgrounds. The diagram draws again when the theme changes. Charts
    use the available column width, Gantt dates stagger when needed and
    C4 diagrams keep a small inset around the drawing. A diagram sits
    centred at its own size, shrinks to fit down to 80% and scrolls
    beyond that. Mermaid that does not draw shows its error and source.
  - A code tile links to the file in Files changed. It shows the
    resulting lines or the diff, including removals in or immediately
    before the range. Switch between the two where both apply. In long
    excerpts each group of highlighted lines stays in view. Open a gap
    to read the whole excerpt. If the saved review left out the patch,
    the reader can still see the saved text. Show diff reads the patch
    for that review version on demand. If the tile has a line range but
    no text, the reader checks the patch immediately. Only a complete,
    matching range can fill the gap. Otherwise the notice and source
    links remain. The saved review stays as written.
  - Other exhibits use their generic views. Library and chat-made tiles
    draw in sandboxed frames. Interface and schema changes start with a
    summary per endpoint or table. Open one record or expand all to see
    details and citations. Where the daemon offers a compatible newer
    layout, the reader can switch between it and the saved layout.
  - A tile being written, one that failed and one that cannot be read say
    so in its place.
- **Comments and keys.** `c` comments on the section read (in any of its
  views), the file open in Code, or the pull request on the Overview; on a block the keys are on
  (`j`/`k`), on that block. A right click anywhere in the current version
  offers Comment (and Copy over selected text) on what is under it
  (`commentAt` in `comment-at.ts`): the nearest tile, risk or section around
  it, else what is being read, placed on the most precise code there is: the
  diff line under the pointer, or the lines selected in one diff, when the
  pull request's diff has them (a commit's own diff may show lines it lacks);
  else the code the nearest point or risk cites; else where its target
  lands. Elements carry `data-comment-*` marks for it, and every `CodeDiff`
  its `data-diff-path`. A right click in a tile drawn in a frame opens the
  tile's menu too: the kit tells the page the cited code under the pointer
  (a diff line, else the nearest citation), and the comment goes there (see
  the frame protocol's `menu` in ARCHITECTURE.md). An earlier version takes no comment. `a` asks the session
  panel about the tile the keys are on, else the pull request. `←`/`→`
  (and `Shift+J`/`Shift+K`) step through the rail's rows: the
  Overview, each section, then Files changed, where `→` goes on from file to
  file, then the viewer's Decisions, Sessions and Commits. On Files changed `j`/`k` (`↓`/`↑`)
  open the next and previous file of the tree, among the files the filter
  leaves (following a change made on the page), and do nothing at the first
  and last file; from a file the filter leaves out, `j` opens the first
  (`ReviewPlaceSteps.item`, `fileItemSteps` in `places.tsx`); the filter is one
  shared choice (`useFileFilter`, `readFileFilter` in `file-filter.ts`).
  Elsewhere they mark blocks as above. Ctrl+]
  opens the side pane and gives it the keys (`h`/`l` move between its tabs). Escape and `u` leave the pull request. The session
  panel's focus names the tab: on the
  Overview `tab: overview`; on How it works `tab: sections` and the `section`
  read (`context` for Where this fits; a risk adds its `item`; a link to a
  tile names the `tile`), so a tile made or added from chat stands there; on
  Code `tab: code` and the `file`.

## Tiles on the review page

Tiles are what the model and the person customise on the overview tabs
(`src/tiles/`, drawn by `ViewTileCard` in `src/review-view/view-tile.tsx`):
the document's native diagrams and tables, exhibits (code, prose, table and
diagram source, `src/tiles/builtins/generic.tsx`), library tiles and tiles
made in chat. Each stands on a section of How it works (or on Where this
fits), or on the Overview (its main diagram, and the tiles the person added
there, which is where an added tile citing no section's code goes), and is
as wide as its section.
A prose exhibit's text stands on a faint wash behind a left rule, in a card
or bare in a section's body, so it reads as an exhibit set apart from the
section's own text (a note block has the rule but no wash); its lists keep
their bullets and numbers.

- **Custom tiles** (`src/tiles/custom/`) draw in sandboxed frames from the
  daemon's frame route: the title is the page's, the body is the tile's. A
  tile is as tall as it draws, inside a faint edge under a "Custom tile"
  caption, and Tab reaches it. A tile of a built-in library type, whose
  served definition the daemon marks `builtin: true`, is baum's own: it has
  no caption or edge, though it draws in the same frame. Its frame is told
  the size `full`, or the largest its type declares. A citation the tile's
  reader clicks opens the cited code in Files changed, a risk or section in
  How it works, or the tile cited where it stands. Citations resolve against
  the shown version's review (its index, its sections, their risks and
  evidence) and the document's tiles (`tileSourceOf`, `src/tiles/types.ts`),
  never by fetching. On startup a frame receives the app's current light or
  dark base and the colour overrides it applies. Changing or previewing a
  theme sends the replacement colours to the open frame, including when
  both themes share a base. The frame clears dropped overrides and keeps
  the reader's open details. Until its frame draws,
  a tile's box shows three faint lines with a passing light band (still
  under reduced motion) at the height the tile last drew at on that pull
  request in this browser, else 240px (a tile's first show still moves to
  its own height once it draws). The last heights of the latest 200 tiles
  are kept (`baum.tileFrame.heights` in local storage), so a review opened
  again starts at the right height. A frame that doesn't
  start, draw or behave says "This tile couldn't load" with Retry; a tile
  made with a newer kit says so; a desktop shell that has not declared
  `window.__BAUM_DESKTOP__ = { tileFrames: true }` shows custom tiles as not
  available yet. These notes have the dashed box a native tile's
  notes have (`Note`, `src/tiles/parts.tsx`). The protocol, its checks and the states are in
  `ARCHITECTURE.md` ("The app's host"); what a frame cannot reach is in
  `SECURITY.md` ("Custom tiles").
- **Render check** (`src/tiles/custom/check-runner.tsx`). The daemon's render
  check has the app draw a candidate tile type: the runner claims a job from
  `api/tile-checks/next`, draws it in invisible sandboxed frames (each
  sample as a glance at each declared size and a detail at 720 and 360px,
  the pull request's data in dark too, 8 at a time) and reports what it saw
  to `api/tile-checks/{id}/result`. The pull request's data has its
  citations resolved against that version's review and view (`GET
  api/tiles`). It reads sizes from the layout and from the frame's messages
  only, never animation frames, ResizeObserver or tight timers, so it works
  in a hidden window, and tells the daemon it is alive every 2 seconds while
  it draws (reporting the job abandoned if its page goes away). A frame
  with no `hello` after 5 seconds is sent a `ping`: one that neither answers
  within 2 seconds nor finished loading is stuck in its script and is
  reported as `hang` (Chromium runs the frame apart from the page, so the
  page's heartbeat would not stop), after which the job draws no more
  frames; one that answers is `no_hello`. Where the
  desktop shell declares `window.__BAUM_DESKTOP__.checkWindow`, the main
  page opens the shell's check window (`open_check_window`, which loads
  `?page=tile-check`, the runner alone) on a `tile_check` event and closes it
  (`close_check_window`) when a check hangs or after 2 minutes without one.
  In a browser the runner draws inside the page; a desktop shell without
  frames draws nothing.
- **First-show preflight** (`src/tiles/custom/preflight.ts`). Where the check
  window exists, a custom tile that is not of a built-in type waits (its
  box's `data-frame-state` reads `checking`) while the daemon draws its data
  once in that window, unless it already has. A tile that hung there says
  "This tile stopped responding when it was checked." instead of mounting;
  every other answer mounts it.
- **Stored images** (`src/tiles/custom/images.ts`). A tile made in chat
  holds each image the host stored for it as `baum-image:att_<id>` in its
  data. Before the frame's `init`, the page reads each from `api/attachments/{id}`
  (the review page's attachment address) and gives the frame the data with
  the image as a `data:` URL in its place, the only image a frame's policy
  admits; the box reads `loading` meanwhile, and an image that cannot be read
  becomes an empty string. The render check's runner gets its job's data
  with the images already inlined by the daemon.
- **A tile's menu** (⋯, or a right click) offers Comment, Ask about this tile,
  **Save to library…** on a custom tile that is not baum's own (it opens the
  panel on the pull request about that tile with "Save this tile to my
  library" typed; the agent proposes the type with `propose_tile_type`), and
  **Remove** on a tile the person added. An earlier version's tiles and a
  draft's offer only Ask.
- **Added tiles.** The panel can add a library tile the review does not show
  ("add the API changes tile") or make one no library type gives. A view tile
  the person added carries `added: true`; one whose data is from an earlier
  version says "From version N" under its title (`from`), with "; filling for
  this version" while it is filled (`filling`), and one without data yet says
  "Filling this tile…". Remove sends `POST api/tiles/added {clone, pr, tile,
  action: "remove"}`, which takes it off every version of the pull request,
  and shows a toast "Removed <title>" whose **Undo** sends `action:
  "restore"`, putting it back on the section it stood on. A refusal is a
  toast saying why.
- **Tiles made in chat.** The panel's agent starts a pending card
  (`start_tile`), checks the type it wrote with this pull request's data in
  the render check (`check_tile`, drawn by this page's runner or the check
  window) and adds the check that passed (`add_custom_tile`), on the section
  the person is reading. The tile route's `drafts` (`[{tile, title, section,
  phase, round?, reason?}]`, the latest version only, read with the document
  by `parseReviewV2`) are the pending cards, which `src/tiles/pending-card.tsx`
  draws after the tiles of their section (`context` is Where this fits, which
  is then listed; a card naming no section, or `overview`, stands on the
  Overview; a card naming a section the page does not list stands on the
  first listed): the title, the live dot and a line saying how far it got
  ("Being made in the session panel · Writing the component", "… · Checking
  (round 2)", the host's reason after a check that could not run, "Not
  finished" once the turn ended without the tile), with Remove (`DELETE
  api/tiles/drafts/{tile}?clone=&pr=`). A desktop shell that mounts no
  frames adds `frames: "off"` to the pull request page's focus, and the tile
  making tools refuse there.
- **Events.** The daemon publishes `added_tiles` (`{pr}`, the pull request's
  key, `owner/repo#123` lowercased) when the tiles the person added or the
  pending cards change; the app passes it to the open review page
  (`src/tiles/added-events.ts`), which reads the versions on screen (and a
  draft) again, as it does after the event stream reconnects.

### Native diagram gallery

A dev page (`gallery/`, served by `vite.gallery.config.ts`, never part of the
app's build) draws the review page's native diagrams (flow, columns, sequence,
table, path, graph, mermaid, decision) and code tiles with its own `ViewTileCard`, without opening the app: in a card on the
overview and in "Where this fits", bare in a section, and a failed, pending or
unreadable tile as the page shows it. Editing the components or styles in
`src/review-view/visuals/`, the palette or a sample redraws it in place.
The Mermaid samples
(`gallery/mermaid-samples.ts`) include every example of the Mermaid reference
the model is given (`oss/tiles/view/mermaid-reference.md`), and
`e2e/mermaid-tiles.spec.ts` draws them all in the app under its content
security policy, so the reference shows only what draws. From the
repository root:

```sh
just local_app::diagram-gallery [stores-dir]
```

It serves `http://127.0.0.1:5181` from the `ui-test` service.
`DIAGRAM_GALLERY_PORT` changes the port and `DIAGRAM_GALLERY_POLLING=1` watches files by polling,
for a mount that misses file events. The recipe publishes the port on
127.0.0.1 only; `pnpm gallery` run elsewhere listens on `DIAGRAM_GALLERY_HOST`
(127.0.0.1 by default). Each diagram shows its title, type,
origin, placement and the page's verdict (`nativeType(type)?.valid`, or the code face's check), with a
one-line reason when the page cannot draw it. The address keeps the type,
source, width and theme. For example, open
`http://127.0.0.1:5181/?source=sample&type=decision&width=narrow` to try
decisions in light and dark side by side. The narrow (540 px) and wide
(1024 px) presets complement the section widths for 1440, 900 and 390 px
windows. Each width measures the space inside the panel padding.

The gallery reads the following sources.

- the fixture `src/review-view/fixture-1303.ts` (acme/demo#7) and
  `gallery/samples.ts`: per type the smallest and the largest the schemas
  allow, realistic ones and one the page cannot read
  (`gallery/gallery.test.tsx` checks each against the page's check,
  composition-2.json and review-2.json), and code tiles on the fixture's
  hunks (with and without focus lines, a folded one, one the host didn't
  fill);
- replay runs under `$BAUM_REPLAY_OUT` or `~/.cache/baum/replay-runs`: each
  case's `document.json` and `composition.json`;
- the desktop app's review stores (`<clone>/.git/baum/reviews/versions.sqlite`,
  or any `versions.sqlite` such as the app's fallback under
  `~/.local/share/baum/reviews/`) found under the optional `stores-dir`: each
  pull request's latest version only, its baum.review/2 document or, for an
  older review, its composition;
- loose JSON in `oss/app/gallery-data/` (a review, a composition, one diagram
  or an array of them), which git ignores.

A baum.review/2 document is read with the page's own `parseReviewV2` and cited
against itself; a composition's or a sample's diagram is drawn without its
citations, which name another review's hunks. The page asks the server
(`GET /api/diagrams`) again every two seconds, so a new run or review version
appears without a reload; a document it cannot parse is listed as a problem,
and when the server does not answer, it says so and still draws the built-in
diagrams.

## Your review

A reader reviews from the PR page and Up next
(`src/pending-review.tsx`, `src/pending-review-model.ts`). **Approve** is one
button with an arrow, as Snooze is (`ReviewButton`; `v` presses it): it opens
a menu of Approve, Comment and Request changes, and each opens `ReviewDialog`
on that verdict, with the others still to pick, an optional summary and the
comments that go with it; ⌘↵ (Ctrl+↵) sends. On the reader's own pull request
GitHub takes neither Approve nor Request changes, so the button is **Comment**,
straight to the dialog. Comment and Request changes can always be picked;
without comments, Send waits for a summary (GitHub requires a body for both),
and a dialog opened on one of them starts in the summary. When GitHub cannot place an
inline comment (`invalid_line`), the dialog offers to put the comments in the
summary instead. Once GitHub has the review, what was sent is cleared from the
draft and the page reloads.

On the PR page, `c` comments on the item being read (`commentTarget`): the
selected section or risk, placed on the first line its anchors cite (else the
section's first hunk), a changed file, on its first hunk, or else the pull
request as a whole. On the overview tabs a comment on a tile (the keys on it,
or its menu's Comment) is a `tile` target, placed on the first line it cites
(a custom tile's hunk citations, else its data's `source`) or, citing no
code, put in the review's body under its title. It opens the side pane's **Comments** tab (the viewer's
`comments` slot) with a box for the comment, saved with ⌘↵ and put away with
Esc. The tab lists the comments in the order written, each with its item and
place; its ⋯ (or a right click) edits or deletes one, and the tab ends with
the same Approve button. Below it, **Sent from baum** lists the reviews sent
from the app, newest first and as they were sent (verdict, when, summary and
comments, with a link to each on GitHub); the pull request's other reviews are
not listed. The latest 20 are kept, fewer when they would not fit the record.
The comments and summary are stored per pull request
in the daemon (`api/ui-state/review?key=<repository>#<PR>`), so they survive
reloads and new review versions. `pendingSubmission` posts the review on the
pull request's current head: a comment goes on its line only when it was
placed on that head; the others, and general comments, go in the body under
the summary with their item's title and place.

Sending posts `POST api/prs/review` with `{repository, pr, head_sha, event,
body, comments}`: `head_sha` is the head the review is sent on and each comment
`{path, line, side, start_line?, body}` sits on its line. The daemon sends it
once and maps refusals to `{code, message}` (`forbidden` 403, `not_found` 404,
`own_pull_request` and `invalid_line` 422, `failed` 502); on `invalid_line` the
dialog offers to resend with every comment in the body. A sent review clears
the draft and links to it on GitHub.

## Durable reading state

`GET` and `PUT api/ui-state/inbox` store the Inbox's local-day seen/cleared
record, time snoozes and head-based snoozes. `GET` and
`PUT api/ui-state/review?key=<repository>#<PR>` store the comments and summary
of the reader's review until it is sent. The key is URL encoded;
`src/api.ts` keeps these routes under the authenticated session namespace.
The backend contract is in [`internal/uistate`](../internal/uistate/README.md).

Each record has its own revision. The window shares a hydrated record across
its views, queues changes while a read or save is in flight, and
rebases semantic changes on a conflict. A stable client/sequence mutation ID
makes a retry safe even when a save committed but its response was lost. A
comment the session panel's agent proposes for the pending review is added by
the daemon when the person saves the proposal, and the panel reads the record
again. Neither sends anything to GitHub.

Sidebar folding and viewer panel/tab layout remain presentation preferences
in browser storage. Durable inbox records and review drafts do not use or
import legacy localStorage values.


Codex hook readiness is separate from plugin installation. Onboarding and
Settings show Connected only after Codex reports all baum hook definitions
enabled and trusted. Untrusted or changed hooks show Needs approval in Codex
with `/hooks` instructions; disabled, missing and unverified hooks have
distinct states. Setup may still be finished with an unfinished connection.

The bottom Settings link has a caution badge and an accessible description
while Codex session reporting needs attention. Opening Settings shows the
reason and Check again. The app reads `GET api/agent-hooks/codex` on load and
on window focus (at most once a minute while healthy; every focus while a
warning shows), and every minute while visible only
while the last answer is a warning. Check again and the reads after native
Settings actions pass `?refresh=1`, because the daemon caches a healthy answer
for five minutes (warnings are always read fresh). A
re-read that returns the same answer leaves the state, and so the page,
untouched. The warning clears after a successful ready result; a failed
request retains the previous warning. Older daemons without this endpoint show
no new global badge. Onboarding rechecks on focus or Check again. Checking never trusts a
hook, restarts Codex or starts a conversation.

In the desktop app the same badge and description also cover a missing baum
CLI: one the app could install but hasn't (a CLI the app can't install on this
system raises nothing). The app reads `setup_state` on load, on window focus
(at most once every five minutes, since the native check runs each agent's CLI)
and after native Settings actions, which are never throttled. Window focus
also rereads preferences and saved UI state, which notify the app only when
the stored data changed. While the CLI is missing, every Settings
section opens with a banner whose Install the CLI button goes to This computer
and scrolls to the Command line card; the section list marks This computer
with a caution dot and "baum CLI not installed", and the card itself is
outlined in the caution colour with its install button promoted to primary.
No agent with baum's hooks installed (an unreadable hook state, overall or for
any one agent, does not count)
gets the same treatment: the badge, a banner whose Connect an agent button
opens Connections at the Agent hooks card, a caution dot and "No coding agent
connected" on Connections, and the card outlined with its Connect buttons
promoted to primary.
While the app checks the agents (on opening and on Check again), the Agent
hooks card keeps its Claude Code and Codex rows and shows Checking… beside each
name in place of its state.

The Sessions page shows a notice while the baum CLI is missing or no agent has
baum's hooks installed (an unreadable hook state, overall or for any one agent,
counts as neither), since the
hooks run `baum` from the PATH and report nothing without it. It links to
whichever fixes apply: Connect an agent (Settings, Connections) and Install
baum CLI (Settings, This computer).

On an inbox and Pull requests, `/` opens the filter with Add filter focused.
Escape closes the filter without leaving a focus ring on its button.
The query box appears only with an actual filter and has no placeholder.
Organisation option counts show each organisation’s matching pull requests.
On an inbox, Command+Enter or Control+Enter creates an inbox from the current filter.
When creating an inbox, Command+Enter (Control+Enter on other keyboards) saves it.

While the filter menu is open, Command+C or Control+C clears its filters and
returns focus to Add filter. Holding Option/Alt reveals the filter, Clear (where shown) and
Create inbox button shortcuts.

New inboxes choose a colour not used by another inbox, preserving their template’s
preferred colour when available; once all colours are used, that preference repeats.
Shift+J/K or Ctrl+Down/Up moves between the saved inboxes in
sidebar order, stopping at the first and the last. Typing fields and dialogs keep their keys.
Ctrl+K always opens Go to.
Enter is drawn as ↵ in button shortcut hints.

On PR and group review pages, Ctrl+] (`sidePaneKey`) toggles the right-hand
Details/Activity sidebar, or its sheet on narrow windows; `]` by itself folds
and opens the code beside a wide section's Overview, and `[` folds and opens
the rail of sections on the left (its sheet on narrow windows). All are
listed in the review shortcut hints. Opening the sidebar with Ctrl+] gives it the keys: `h` and `l` then step through Details,
Activity and Comments, until Esc (or a click in the review) gives them back.

The page shortcut bar labels Shift+J/K as sections and lists only page actions;
Go to (Command/Control+K) and help (?) remain available globally.

J/K moves through the Summary’s text, context, intent, risk score and change/risk
items as well as other review sections. Generate has no keyboard shortcut; use
the visible Generate/Regenerate action or its menu item.

Enter on a Summary item with a section jump link opens that section, just as
clicking its link does.

Session PR links also match cached merged or closed PRs by their exact head
commit in the same repository, so merging does not by itself hide the PR.
Branch names alone never recover a closed PR, and ambiguous heads stay unlinked.

Session PR links are compact numbered pills: green for Open, purple for Merged
and red for Closed, with status in the tooltip and accessible link label. If the daemon omits session PR state, the UI uses
its matching indexed PR’s known state. Only missing metadata uses a neutral pill with a Status unknown tooltip.

Transcript continuation summaries and standalone system reminders are folded
to a short label by default. Expand them to inspect the original text and activity.
