# Changelog

One `## vX.Y.Z` section per release, newest first, written for users and
without internal tracking identifiers. A release candidate's notes are its
version's section: `v0.2.0-rc.1` and `v0.2.0` both use `## v0.2.0`.

## v0.4.0

baum 0.4.0 adds review units that review related pull requests together, OpenCode sessions, code intelligence and a file tree in Files changed, and shorter, better-targeted reviews with new diagram types.

### Highlights

- **Review units.** Pull requests that carry out one intent are grouped into a unit, found from the agent sessions that made them and from the Linear issues and projects they name. A unit has its own page with an Overview, How it works and Files changed, a review that reads like a pull request's review, and **Approve unit** and **Merge…** to act on all of its pull requests at once. A pull request's page shows the units it is part of, and its own review reads the unit's intent. Sprints and features can be turned on as further groupings per repository; they are off by default.
- **OpenCode.** baum reads OpenCode sessions, links their commits, shows them live, and lets you answer OpenCode's permission requests and questions from the app.
- **Code intelligence in Files changed.** Hover, go to definition, find references, type definition and implementations for TypeScript and JavaScript, Go, Rust and Python, from language servers bundled with the desktop app. A file tree, file search and find in file make the tab easier to move around.
- **Reviews fit the change.** A small, low-risk change is now a short brief that reads whole on the Overview, and larger reviews say less that repeats. The Overview opens with the verdict and what to check, including steps to do after merging.
- **Tile reviews by default.** Reviews are written as tiles for every pull request; the experimental switch is gone.

### Reviews

- A small, low-risk pull request is a brief: no How it works group, its section text above its diff, and the verdict on the Overview.
- The Overview's risk card shows the verdict on every review, with the risks and points to check beside it. Each risk or point has **Add as comment** in its menu.
- A review can list steps to do after merging, such as adding a secret. They show as a checklist under "After merging". Your own pull request with open steps returns to the Inbox under **After merging** once merged, until you tick them all.
- The section list shows each section's level, groups quiet sections as **Low risk** and ticks the ones you have read.
- Review text is sized to the change, so small changes get far fewer words. "Where this fits" is written after the sections and no longer repeats them.
- Reviews read the issues a pull request links to in connected services, starting with Linear, as the intent and decisions behind the change. The review rail lists linked GitHub and Linear issues under Linked issues.
- Review agents read the linked coding-agent sessions as the record of what was intended.
- Large pull requests get more time to review, up to three times the limit. Automatic reviews skip a pull request over 10,000 changed lines; change or turn off the limit in Settings, Reviews. "No review yet" says how large the pull request is, and Generate review still works.
- Settings, Reviews, Review page can show How it works as one scrolling page instead of a page per section.
- Open the pull request's description from the review header, or with `d`.
- The Comments pane reads as one thread, in the order written, and a right click anywhere in the review offers to comment on what is under it.
- A review's screenshots update when a session takes them again, even if the code did not change.
- New diagram types: a path with the places it stops early, a decision diagram, and Mermaid diagrams for any other shape. Graph diagrams are laid out so labels and lines no longer overlap, and table tiles use short cells with one colour per value.
- A binary, mode-only or renamed file that changes between two versions of a review now counts as changed, so its section is revised.
- When GitHub reports conflicts that git does not find, which happens when a pull request and its base share more than one merge base, the pull request page says so instead of telling you to wait.

### Files changed

- A file tree (the new default grouping), with folders that fold, file search (`/` or ⌘P) and find in file (⌘F).
- The file list and the diff scroll separately.
- Code intelligence also works in a section's Code, Tests and Docs views and in the Overview's diffs.
- The filter says how many files it hides.
- Code shows a colour swatch before each colour literal and CSS variable that resolves to a colour.
- Large files open without freezing the app: highlighting runs in the background and long files draw only the visible lines.

### Inbox and pull requests

- Units appear as one row in the Inbox, marked "Unit"; Pull requests shows them as "Unit of N" when **Group review units** (Settings, General) is on, which is off by default.
- Ready to merge means the same on Up next and Pull requests, including pull requests waiting on a stack below them.
- A pull request whose only blocker is requested changes can be handed to an agent with **Fix review comments**.
- Pull requests an agent is fixing count in the sidebar's inbox counts.
- Settings, Fixes has a **Review bots** row to choose which bots' review comments fixes act on.
- The save notice no longer moves the page, which stops the jump after a merge.
- Long lists stay short: Analytics, the pull request clone problems and the tray menu fold past a few entries.

### Sessions and agents

- OpenCode sessions are found in OpenCode's local store, shown with its logo, linked to commits, and included in analytics, decisions and Entire checkpoints.
- Live OpenCode sessions are tracked through a plugin baum installs with `baum hooks install --agent opencode`. You can reply to a session, and answer its permission requests and questions, from the app.
- The session panel opens from the right by default; a position you chose is kept.
- The session panel has its own time limit, with none by default, so a long answer is no longer cut off by the fix time limit.
- A reply typed in a session is kept when the session changes state.
- Live session reads no longer fall behind a steady stream of events, and the Sessions page says when it lost the connection to baum.
- A daemon that crashes no longer leaves review and fix agents running: they stop with it, and are stopped on the next start before any job retries.
- A job's duration counts the time the computer slept.
- A fix agent's summary is shown as formatted text.
- Codex's command status is read from its output, which Codex 0.172 needs. Codex commits on Windows are linked using Windows paths.
- baum checks daily that it still reads the transcripts the latest Claude Code and Codex write.

### Timeline

- The Timeline builds its features with agents that read the repository, request code or decision evidence only when needed, and keep resumable progress. It shows how much was covered and what remains.
- Decisions are extracted with read access to the repository at a pinned revision, and keep their source.
- Decisions are attributed to their features with evidence, and unsupported ones stay in All decisions.

### Desktop app

- Settings can keep an agent chosen as Auto, and effort levels now follow what the agent supports.
- One toast style and one Retry button across pages.
- Pages laid out as panes show one scroll bar per pane.

### Fixes

- GitHub reads continue past pull requests with more than 100 review requests, pages that answer with errors are retried at half the size, and commits cut from a long list are reported instead of dropped silently. A rate limit longer than the time left no longer holds a read.
- Merge and review thread counts no longer wait behind a repository poll.
- One invalid saved review draft no longer makes every saved review unreadable.
- Checks from a previous head no longer show on a new head, and a generation error clears when the page changes.
- Many small logic fixes on app pages.

## v0.3.1

baum 0.3.1 fixes the first launch of the Linux AppImage after it updates from 0.2.

### Fixes

- After the Linux AppImage updated from 0.2 to 0.3.0, its first run kept the old app's environment until the app was reopened: Settings, Command line reported baum 0.2.0 from the old app on PATH, and terminals and commands the app started inherited the old app's paths. The app now drops the old app's paths and working directory when it starts.

## v0.3.0

baum 0.3.0 moves the desktop app to Electron, adds a session panel on every page that works with your own Claude Code or Codex session, and lays the review page out as an Overview, How it works and Files changed.

### Highlights

- **Electron.** The desktop app now runs on Electron instead of Tauri, with Chromium's engine and codecs on every platform. The Linux packages no longer need WebKitGTK or GStreamer.
- **Session panel.** A panel that drops down over any page runs a conversation with your own Claude Code or Codex session, with the page you are on as its context. It replaces Ask on pull requests. It can read what the app shows, including a failing check's log, and propose changes to settings, prompts, inboxes and review comments that only happen when you save or confirm them. Messages sent while it works are queued, and an ended session can be continued in it.
- **Review page.** A rail with Overview, How it works, Files changed, Decisions, Sessions and Commits, in every state of a review. The Overview gives the summary, a verdict only when something must happen before merging, the risk with its reason, screenshots, the description's video clips and a main diagram. Each section of How it works has views for its code, tests, docs and session.
- **Automatic reviews per inbox.** Review modes Never, On open, On change and Always, a customisable On change prompt, and a switch per inbox to review its pull requests automatically.

### Reviews

- A new version of a review revises the sections that changed instead of rewriting the whole review.
- Reviews write plainer prose and add code recommendations.
- Stacks get an overview page instead of one combined review.
- The review of a merged or closed pull request can be generated again.
- Local reviews capture the videos in a pull request's description. Images open in a larger, resizable viewer, and videos can go full screen.
- Files changed puts each file's tests in its diff header. "Where this fits" opens its files whole, beside the context or in a dialog.
- Keys: `[` for the section list, `h` and `l` for a section's views, and `j` and `k` across the whole Overview and a section's files.
- Review groups get a time limit that grows with their members.
- Experimental: **Generate reviews as tiles** (Settings, Reviews; off by default) writes reviews in levels with diagrams: flows, sequence diagrams with lifelines, tables and columns that mark what changed, word-by-word before and after in schema and interface tiles, and code as its hunk's diff. Custom tile types can show images by file path.

### Inbox and pull requests

- Sort inboxes and Pull requests by several keys, saved with the inbox.
- Each inbox row shows an unread count, and each pull request a dot for its review state.
- Inbox and Pull requests load page by page.
- Snooze a whole stack at once.
- Merge is offered whenever GitHub can merge, and Enter retries a merge GitHub refused. Merges in read-only repositories are left out of the actionable Inbox.
- A failing check's log tail opens on the pull request page. Cancelled checks are counted and can be re-run.
- Agent sessions waiting for you appear under an Up next review.
- Activity is counted only once a pull request has been opened.

### Sessions and agents

- Use several Claude Code and Codex accounts, chosen per agent in Settings.
- The Sessions page opens a pull request's sessions and reads sessions that have ended. Sessions running in Herdr can be focused.
- A session running in a terminal is never continued or written to from the app.
- Close or archive any session from the session panel's picker.
- Agents baum runs get baum's own tools for reading the app's pages and proposing changes you confirm.
- Fix agents run in a sandboxed shell with their own Git repository. A fix push that adds credentials, nested repositories or untrusted workflow changes is refused. The fix agent's session is linked to the commit baum pushes.
- Local commits are linked to sessions only by their recorded creation. Commits still count when the configured Git email changes case.
- Expired plan sign-ins are shown, and a permission wait ends once the transcript shows it was turned down.
- Git hook dispatchers are installed whether or not a repository uses Entire. Worktrees are listed on Git older than 2.36.

### Desktop app

- Installed copies move to Electron with their next update, as with any release: the macOS app and the Linux AppImage replace themselves and keep their settings, setup, command line, menu entry and start at login. Saved view preferences in the app's pages, such as a folded inbox or the review's file grouping, go back to their defaults once. A deb install updates by installing the new deb.
- Every update is still checked against baum's release signing key before it is installed.
- Custom colour themes, with built-in themes, in a new Appearance tab.
- The sidebar folds and opens under the pointer, and folds when the pointer leaves the window.
- The shortcuts sheet is searchable and opens from Go to. `g`, `G`, Home and End jump to a list's first or last row; Shift+J and Shift+K move between Settings sections; ⌘1 returns to the last inbox you saw.
- The Walkthrough is gone; the tour ends at the session panel.
- A left click on the Linux tray icon opens the app, and the macOS tray icon fits the menu bar.
- A failed GitHub refresh is retried within seconds.

### Fixes

- Many small layout, wording, keyboard and accessibility fixes from a full audit of the app, including controls that stayed hidden in narrow or short windows.
- Retry starts a new read instead of joining one that may never answer.
- A long job transcript scrolls inside its panel, and long transcripts render progressively.
- Codex recovery turns keep their activity.

## v0.2.0

baum 0.2.0 makes the desktop app and daemon much lighter on an idle machine, reads the Codex sessions Codex has compressed, and adds custom prompts, inbox archiving and tighter links between reviews and code.

### Highlights

- **Compressed Codex sessions.** Codex compresses sessions to `.jsonl.zst` a few weeks after they end. baum now finds, links and shows them; before, most of a long-time Codex user's history was missing.
- **Quieter when idle.** The daemon and the app wake far less often, re-read and re-render only what changed, and pause polling while the window is hidden. Session, review and transcript work is cached and decoded incrementally.
- **Custom prompts** for reviews, fixes and data extraction.
- **Inbox:** archive pull requests, and saved inboxes are matched by the daemon.

### Reviews

- Hunk IDs in review prose link to their file and line, and show as chips in Up next.
- Review threads are read live in the review pane.
- Local reviews use screenshots from linked sessions.
- Huge pull requests are reviewed with a reduced diff index instead of failing.
- Up next says when there is no review and offers to generate one.
- Reading-time estimates are shorter and closer to reality.

### Desktop app

- ⇧⌘G opens the pull request in hand on GitHub.
- App updates download through downloads.usebaum.com.
- Linux packages are built on Ubuntu 24.04.
- A run's cost is shown during the run as well as after it.

### Agents and jobs

- Claude Code's output is no longer capped at 32,000 tokens, and Claude plan usage survives rate limits.
- Manual jobs run first, and busy pull requests keep their place in the queue.
- After an upgrade the daemon restarts once running jobs finish; queued jobs run on the new version.
- A fix that changed nothing is shown as an outcome, not a failure. The fix agent gets the failed CI step rather than the runner's cleanup.
- baum installs its hook dispatchers and names sessions from the agent's environment.

### GitHub

- Discovery finishes on repositories with hundreds of open pull requests, polls incrementally, and polls repositories concurrently.
- The GitHub access token is cached instead of launching the credential helper per request.
- Failing checks are kept past GitHub's 100-check page, and pull requests whose checks never started say "No checks reported".
- Setup explains organizations that restrict OAuth app access, and how to use an existing GitHub token.

### Removed

- The CLI's hosted commands (`login`, `logout`, `whoami`), uploads and repository setup. The CLI now holds what the desktop app needs.
- Installing, configuring and delegating hooks to Entire. Checkpoints Entire records on its own are still read.

### Fixes

- Merge authorization and the Inbox's placement of stacked pull requests.
- Job workers keep running after a failed journal write.
- SQLite databases use the write-ahead log, with one handle per database.

## v0.1.0

First public release.
