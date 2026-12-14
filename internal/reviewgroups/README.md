# Review groups

A review group is a named set of open pull requests of one repository: either
chosen by a person in the inbox ("Review together"), when the members need not
be stacked or related by branch, or made by baum for a stack of pull requests
(a **stack group**, below). Generating a group a person made writes one
combined `baum.review/1` document across every member: how the changes fit
together, risks that cross members (the same file or function changed twice,
conflicting assumptions, merge order), and each member's own findings in
sections attributed to the members whose hunks they cover. A stack group has
no combined review: its page is an overview of its members' own reviews (see
Stack overview).

Every group is a review unit (see Review units, "Group scopers"): a stack
group is a unit of the stack scoper and a group a person made one of the
person's, so groups, stacks and units share one store, one approval and one
merge. This package owns the group definitions, the group review versions,
the stack summaries, the review units and the `/api/groups` routes.
Generation itself runs through the job queue (`internal/jobs`) and
`generate.Publish`, like a pull request review.

## Rules

- A group has a name (1 to 80 characters, the schema's `stack.title` bound)
  and at least two members, all pull requests of **one repository**. A group
  a person makes has at most 8 (`MaxMembers`), since its combined review reads
  every one; a stack group has no bound.
  A request naming pull requests of several repositories is refused with
  `cross_repository`; groups across repositories are a later step.
- Members are kept in ascending number order. Renaming, adding and removing
  members and deleting the group are allowed at any time; a group never has
  fewer than two members. A stack group is the exception: it may have one
  open member while the rest of its stack merged (`landed`, below).
- Deleting a group removes it from every list. It never deletes a saved
  review: the members' own reviews stay in their clone's store and the
  group's combined versions stay in `app.sqlite`, unreachable.
- Generating a combined review is for a group a person made. One of a stack
  group is refused (`ErrStackOverview`, a not-found), and a job queued for one
  by an earlier release is cancelled when it would start, as for a group that
  went away.
- Generating needs a registered, available clone of the repository and a
  saved review of every member (any version). The member reviews are input
  to the group run and the schema records, per member, the review version
  the group review read (`stack.members[].review_version`, required). A
  member without a saved review is refused before any model call with
  `members_need_reviews`, naming them; the app offers to generate those
  reviews first.
- A group's review runs under a longer time limit than a member's: the
  review time limit plus half of it for each member after the first, at
  most three times it (15 minutes for two members with the default 10). It
  is written in stages like a pull request's; its job serves drafts
  (`GET /api/jobs/{id}/draft`), which the group page shows while a first
  review runs, as a pull request's page does.
- A version published with sections whose details failed is completed as a
  pull request's is: a details job (`kind: "details"` with `group` and the
  version) writes them again against the same members and heads, and
  `CompleteCurrent` replaces the latest version's document in place, only
  while it is unchanged and keeps its identity and stack; the list's risk
  score follows the completed document. A member that moved, pull requests
  that joined or left, or a unit's commits without a pull request or approved
  members other than the version read block the retry (`head_changed`). A
  review of the group's new members or heads supersedes a retry, as a new
  head's review does a pull request's.
- A group review is **outdated** when its latest version covered a different
  set of members, or a member's head (from discovery) differs from the head
  the version reviewed. An unknown current head is not outdated.

## Stack groups

Stacked pull requests are grouped by default. After every complete discovery
poll the daemon finds the repository's stacks (`Stacks`) and keeps its stack
groups in step (`Store.SyncStacks`):

- A **stack** follows the hosted platform's rules, shared in
  [`stacks`](../../stacks/README.md) (`stacks.Plan`): pull requests by one
  author, each based on another's head branch (`base_ref` = `head_ref`), as a
  chain or a tree; forks take no part. The open pull requests are planned over
  the live stack groups, which keeps a group's identity when its stack
  changes. A stack of any size gets a group: with no combined review there
  is nothing to bound.
- A member that **merged or closed stays in its stack group**, in its place,
  in `landed` with its state (`merged`, `closed` or `unknown`): it is no
  longer in `members`, so no summary or risk reads it, and the stack page
  lists these first, marked Merged, Closed or No longer open. Discovery lists only open pull requests, so the group keeps
  each member's parent, branches and author (`groups.chain`, written by every
  sync) and plans a member discovery no longer lists from that. The state
  comes from discovery's observations and is kept once known. A member
  with no observation yet (or a stale open one) is `unknown` until the next
  poll after its merged or closed state is observed, a brief window, and a
  stack group saved before `chain` existed has no saved branches, so a
  member that merges before its first sync leaves it. The group goes on
  while one member is open, even if only one.
- A stack without a group gets one (`stack` true), named after its bottom
  pull request's title as "Review together" names a group after the first.
  A stack group that a combined review of an earlier release renamed keeps
  that name. A stack that gained or lost members (a parent merged, a pull
  request added on top) gives its group the new members; one that is gone
  (no open member left, or the stack split apart) dissolves its group,
  which leaves every list like a deleted one and keeps its versions and
  summary.
- The person's choices win. A pull request in a group the person made, or in
  a stack group the person deleted, takes no part in stacks. A pull request
  the person added to a unit they changed leaves its stack's unit; renaming,
  removing or splitting a unit takes nothing from a stack. Renaming a
  stack group or changing its members makes it the person's (`stack` false,
  its unit the `manual` scoper's), so sync no longer changes or dissolves it,
  and it becomes a group with a combined review, generated on request.
- `SyncStacks` is the **stack scoper** (`stack`): in the same transaction it
  saves the repository's live stack groups as its units
  (`ReplaceUnits`), each under its group's ID, with its open members (method
  `stacked`, the reason naming the pull request it is based on); a stack
  that dissolved has its unit removed. Its own state stays in the `groups`
  table (Storage).
- Automatic generation never queues a group's combined review: a stack's
  members get their own automatic reviews, and its summary follows them
  (below). A review unit's review is generated automatically (see Review
  units).

## Stack overview

A stack group's page shows the stack and its pull requests, each opening its
own review page, with two parts worked out from the open members' saved
reviews:

- **Risk** is the riskiest member: the open member whose latest saved review
  has the highest `summary.risk_score.score`, the lowest in the stack on a
  tie. No model call; the API reads it from the review index on each
  request.
- **What changed** is the stack summary: two to four plain sentences about
  the whole stack, written by one short model call (`Summarizer`) from the
  members' saved reviews, never the code. The call reads each open member's
  review title, summary and up to 12 current section titles, in stack order,
  each member cut to an equal share of 64 KiB. The prompt is published as
  `prompts/stack-summary-public-v1.txt` and asks for plain sentences: no
  lists, no line counts, no reveal colons.

The `Summarizer` is woken after every finished job (a new saved review) and
every stack sync that changed a group (new membership). It compares each
stack group's open members' latest saved review versions in the review index
with those its stored summary read, and only when they differ, with at least
two members reviewed, reads those reviews from the clone and makes the call.
A stack with fewer than two reviewed members keeps whatever summary it has
and gets no new one. One call runs at a time. A failed call, or an unusable
reply, is retried after 2 and then 4 minutes, and after three attempts not
again until the members' reviews change; a daemon restart starts over.

The call goes through the decision log (`decisionlog.Calls`): the data
extraction backend and its cheap decision model unless the preferences name
others, the cost reserved and the call recorded in the ledger with stage
`stack_summary` and item `group:<id>`. The daemon runs the `Summarizer` only
when the decision log's store is open.

## Review units

A review unit is an intent and the work that carries it out, in one
repository: the level a reviewer reads the change at (a session's goal, a
feature, a Linear issue), with pull requests as members.

- A unit has an ID, a kind (`feature`, `fix`, `refactor`, `chore` or
  `investigation`, or none while it is not known), a title, an intent, the
  scoper that made it and the scoper's reasons.
- Its members are pull requests (by number), root sessions (by ID), commits
  (by SHA) and Linear issues (by key), at least one, each once. Each member
  records why it belongs as a linkage match does: the method that found it,
  a confidence from 0 to 1 and a reason a reviewer can read, and which
  scoper or source added it.
- A pull request can be in several units, of one scoper or of several.
- A **scoper** (`Scoper`) decides units: given the units it made before for a
  repository, it returns all of them now. A unit that goes on keeps its ID,
  so its identity survives members joining or leaving; one without an ID is
  new. `Store.ReplaceUnits` saves the result in one transaction: it replaces
  the scoper's members of each unit and removes the scoper's units it no
  longer returns. A removed unit is marked deleted, not erased, so the
  scoper can bring it back by returning its ID again, with the members
  sources added to it; every lookup leaves it out until then. Another
  scoper's units are never touched. Invalid units refuse the whole
  replacement with `invalid_group`; an ID that is not one of the scoper's
  units of the repository, removed ones included, refuses it too. One
  scoper runs for a repository at a time.
- A **source** (`Source`) adds members and context to a unit, such as the
  Linear issues it references or a pull request's diff. Its evidence text is
  untrusted data for a prompt, and what it could not read it lists as
  missing rather than failing. `Store.AddMembers` saves the members it adds;
  they stay when the scoper runs again. A member the scoper or another
  source already added keeps their reason; the scoper's claim on a member a
  source added replaces the source's. The [Linear issue
  source](../integrations/linear/README.md#review-unit-source) reads a unit's
  Linear issues.
- A source's evidence is about one member, or about work a member belongs
  to (a feature, ref type `feature`, which is never a member): a title, a
  text of at most 32 KiB (`MaxEvidenceText`; `Clip` cuts a text and says so)
  and the parts it could not read. Each source bounds its parts so they fit.
  Text people or models wrote (descriptions, comments, prompts, decisions,
  titles) is quoted (`Quote` starts every line with `> `), so none of it can
  pass for a heading or an item the source wrote; line breaks of any kind
  count. The evidence title is untrusted too and is quoted as data.
- The **pull request source** (`assemble.PullRequestSource`) reads each pull
  request member of the unit's repository in the clone, assembled as review
  facts are (no checkout, images or sessions) and redacted: its state and
  branches, description (6 KiB), checks (40, names quoted), comments within
  8 KiB (people's before bots', marked `bot`; the latest kept, the rest
  counted; bodies and paths quoted), its saved review in brief (6 KiB, as a
  group run's `members.json` has it) and its diff: totals, the whole file
  list (paths alone when each file's change and role do not fit), then as
  many patches as fit, the rest counted. A unit repository that is not
  `owner/name` or `host/owner/name` leaves every pull request missing, with
  a warning. A pull request that cannot be assembled lists `diff`,
  `description`, `checks` and `comments` as missing; a part GitHub refused,
  that part; one without a saved review, `saved_review`; one whose file list
  does not fit, `diff`. `assemble.PullRequestEvidence` builds the same
  evidence from a bundle the caller already assembled.
- The [session and feature
  sources](../decisionlog/README.md#review-unit-sources) read a unit's
  sessions and the features its members are in.
- **A unit holds two or more pull requests.** A chosen unit of a scoper is
  shown as a unit only when its review would read at least two pull requests
  (`MinMembers`): its open ones and, as its review reads them, its merged
  ones with a saved review (`Store.Reviewed`, from the review index), not
  those closed unmerged (states from `Store.Facts`; a pull request it does
  not know counts, as does every one when the states cannot be read; when
  the saved reviews cannot be read, no merged one counts). Commits without
  a pull request do not count.
  `Unit.isUnit` decides it in one place and `Store.shown` applies it to every
  read that lists, shows, reviews, approves or merges units (`Units` with no
  scoper, `AllUnits`, `UnitsOfPullRequest`, `Unit`, `Reviewable`), and to
  `Alternatives`, so a chosen unit with fewer has no page, "Part of" line,
  row, automatic review, approval or merge, and one not chosen is offered
  as no other grouping. A person's edit may leave a unit with fewer; it is
  then no unit either. It is still a candidate: the
  chooser and a scoper's own reads see it, so an issue's unit of one
  pull request still keeps that pull request out of its project's unit, and
  `ChosenOfPullRequest` returns it with the pull request's other chosen units
  for its own review's unit context (`assemble.UnitContext`). One with saved
  versions opens read only (`Store.Saved`).
- `UnitsOfPullRequest` looks up the units a pull request is in; `Units`
  lists a repository's units of one scoper, chosen or not, or the units of
  all; `RemovedUnits` lists a
  scoper's removed units, which it can bring back.
- **Group scopers.** Two scopers run beside the ones a repository turns on,
  and no setting removes their units: the stack scoper (`stack`, Stack groups) and
  the person's (`manual`): a group made with "Review together", or a stack
  group the person changed, is a unit of the person's (method `picked`), and
  no scoper's run changes it, as `ReplaceUnits` only touches the scoper's own
  units. So is a unit of any other scoper the person changed (below),
  which stays a unit and is not a group. Groups are read as groups (`Get`,
  `List`, `Reviewable` without the unit) and keep a group's behaviour: a stack's overview, a person's
  group's combined review generated on request, neither generated
  automatically. The unit lookups (`Units` with no scoper, `AllUnits`,
  `UnitsOfPullRequest`) leave them out, so a pull request's
  "Part of" line and a review's unit context do not show a stack or group
  as a unit; `Unit` reads one by ID, as the merge dialog does.
- A unit is **reviewed as a group** of its open pull requests (the
  composer, see Generation): `Store.Reviewable` reads a group or, failing
  that, a unit by ID, the unit as a group named after its title (or "Review
  unit") with its pull request members. A job item's `group` may name a
  unit, and its versions are kept as a group's, keyed by the unit's ID. A
  unit's merged pull requests stay in its review with their latest saved
  review, at their last head, and are never waited for (one without a saved
  review is left out); those closed unmerged are left out. **Done work is
  context:** a merged member, and an open one the reader approved from the
  app at the head prepared (`ApprovedAt`, `jobs.Local.Reviews`), is read in
  full but marked done (`Prepared.Done`), and the review presents it as
  done rather than as work to review. One GitHub shows with fewer
  than two such pull requests is refused (`ErrOnePullRequest`, a 409
  `one_pull_request` from `POST /api/jobs`), commits without a pull request
  beside them or not: it is no unit. Only the unit's review covers its
  commits. One with more than 8 is refused too
  (`ErrTooManyPullRequests`, `too_many_pull_requests`); every scoper cuts its
  units to that many (`MaxUnitPullRequests`, which `generate.MaxGroupMembers`
  is). Every kind of unit,
  of any scoper, is reviewed the same way, with no setting to turn on.
- A unit's review is **generated automatically** (`internal/automatic`) once
  its open members' own automatic reviews are done, and again whenever a
  member joins or leaves, closes, merges or gets a push. A unit with commit
  members is reviewed with no open pull request too, when a commit joins
  (the job's identity, `jobs.Prepared.Commits`, holds them); one first seen
  with nothing open waits for its next change. A member that
  automatic generation does not review again (not covered, first push only,
  or its review failed) is read at its latest saved review instead of waited
  for; one GitHub shows at a newer head than discovery has seen is reviewed
  first, and a draft member holds the unit until it is ready. It is an
  automatic group job of the unit, so it follows the automatic settings: on
  when automatic generation is on for the repository and covers one of its
  open members, and with reviews following the first push only, a unit that
  has a review keeps it. Like a pull request's head, one set of members and
  heads is reviewed once; a queued unit review waits for its members'
  reviews already queued or running and queues none itself. Unlike a
  person's group, one whose member moved before it ran ends without running
  (`members_moved`), and the unit is reviewed at the new heads once that
  member's review is done. A run a daemon stop or
  restart interrupted, or one refused before it started because a member
  turned draft, is submitted again once. A member without a saved review
  that nothing reviews automatically leaves the unit without a review until
  it changes. A unit seen for the first time is reviewed
  only when a member had activity in the last 7 days (the feature log's
  lookback), so an upgrade does not review every existing unit at once;
  older units, and those made before automatic generation was enabled for
  the repository, wait for their next change.
- Each version records the members it covers, with the head and the saved
  review version it read, the commit members it read
  (`Summary.ReviewedCommits`) and the open members it read as approved
  (`Summary.ReviewedApproved`, from `Prepared.Done`). `UnitOutdated` is a
  unit review's outdated state: a member left, a reviewed member closed
  unmerged (by the members' states `Store.Facts` reads, as the unit page
  shows them), an open member joined, an open member's head moved, or the
  reader approved or withdrew the approval of a reviewed open member while
  one is still left to review. Left to review is an open member with a known
  head that the reader neither approved, asked changes on nor authored: those
  a unit approval skips. So approving the unit leaves none and does not
  outdate its review; a member whose head is unknown is left out, and a
  version made before approvals were recorded ignores them; a member that merged changes nothing until the unit is
  reviewed again. A commit member that joined or left outdates it too.

A person **changes a unit** of any scoper but the group scopers' through the
group routes (`edit.go`). Each change takes the unit over: it moves to the
`manual` scoper with `taken_from` naming the scoper it came from, every member
becomes the person's (keeping its method and reason) and its reasons gain one
saying a person changed it, which replaces the scoper's reasons, as they
were about the unit it made (its members, title and intent). Each member
keeps why it is in the unit. Its kind and intent stay. A unit's `choice` that names it as chosen over that unit
follows it, renamed or the person's. It is still a unit,
looked up, reviewed, generated automatically and approved as before, unlike a
group of the person's.

A change takes the choice (Choosing among scopers) only over the open work it
adds: its open pull requests and commits the unit did not hold as the chosen
one. Every chosen unit of a scoper holding some of that work is chosen no
more; another unit of the person's gives that work up and keeps the rest,
and a change that would leave it no open work is refused (`invalid_group`,
naming it: the person combines it instead). After answering, when the change
took work from such units or out of the unit, the route runs those units'
scopers, and the changed unit's own when it left work, and chooses again (`API.Rescope`, the daemon's `UnitScopers.Refresh`;
with no such unit it only chooses), then tells the app, so the rest of their
work, and work a removal or split freed, soon has a unit; `API.Close` stops
and waits for these runs. A rename, a removal or a split adds no work, and a
unit sharing only merged or closed pull requests with the changed one keeps
its choice. A change to a scoper's unit that was not chosen, a split too,
takes all its open work. A candidate the person keeps (one of theirs another
was chosen over with `use`) stays one when changed: it stays not chosen,
takes no work, and a unit split from it is a candidate too; combining a
chosen unit into it makes it chosen. Which pull requests are done comes from
`Store.Facts` (the decision log's `UnitFacts`, which the units' views read
too), read before the change's transaction; without it every pull request
counts as open, as does one a change adds that it does not know. A unit keeps at least one open pull request or
commit: a change leaving it only merged or closed pull requests is refused
(`invalid_group`), since such a unit is no unit (it is not chosen) and a merged
pull request cannot be added back.

- `PATCH /api/groups/{id}` (`Store.UpdateWith`) renames it (`name`, as a
  group's name), sets its pull requests (`members`; one that joins has
  method `manual`, "Added by a person.") and takes out members of any type
  (`remove`, `[{type, id}]`). A pull request that joins must be open in the
  repository by the review index (none is refused without one). It keeps at
  least one open pull request or commit and at most 8 pull requests
  (`MaxUnitPullRequests`).
- `POST /api/groups/{id}/combine` `{"unit"}` (`Store.Combine`) adds every
  member of the other unit to this one and removes the other (marked
  deleted, with `combined_into` naming this one: `Store.CombinedInto`
  follows it, through later combines, for the other's old address). This unit keeps its ID, title, kind,
  intent and versions; its review reads outdated as members joined. Both
  must be units of one repository, together within 8 pull requests.
- `POST /api/groups/{id}/split` `{"name","members":[{type,id}]}`
  (`Store.Split`) moves the members named into a new unit (201) with this
  one's kind, the intent "Split from “<this unit's title>”.", a new ID and no
  review. Each keeps at least
  one open pull request or commit; this one keeps its ID and versions,
  outdated by those that left.
- `POST /api/groups/{id}/use` `{"from"}` (`Store.UseUnit`, "Use this
  grouping" on unit `from`'s page) makes a unit, chosen or not, the chosen
  one of its work: it is taken over like any change and takes all its open
  work, so every chosen unit sharing an open pull request or a commit with
  it, the person's too, is chosen no more. `from`, when it is one of those,
  is taken over too: it keeps all its members, its ID and its versions as
  the person's candidate (`GET /api/units/{id}` lists it among the
  `alternatives`, the units not chosen sharing open work with a unit), so
  the person can switch back. The others are left to their scopers, which
  run again as after any change: a unit of the person's that is not chosen
  holds no members.

The person's choice wins over every scoper: `ReplaceUnits` leaves the open
work (open pull requests and commits, by `Store.Facts`) of the live units the
person took over, from any scoper, out of a scoper's units (`heldMembers`, of
the chosen ones; merged and closed pull requests stay as context), and does
not make a unit that so
loses members and keeps no pull request or commit. So a run neither changes
the person's unit nor puts its members in a second unit, while the rest of the scoper's work
keeps its unit: a pull request a session opens later, or a member the person
removed, which never joins the person's other members again. A group
the person made takes no member from a scoper's units (a pull request can be
in several units); only stacks leave out a group's pull requests. Switching
the repository's scoper removes the old scoper's units, never the person's.
A unit taken over keeps its pull requests in stacks.

A unit is **approved** as a whole (`POST /api/groups/{id}/approve`, JSON
`version`, `message`, `github`, `dry_run`), as the hosted platform approves a
stack. Every grouping takes this route, a person's group and a stack too:

- `dry_run` answers the same `Approval`, with `dry_run` set, and writes
  nothing: the app's dialog lists it before the reader confirms.
- Only the unit's latest review version takes it (409 `not_latest`). A stack
  has no combined review: its review is its members' own, so it takes
  `version` 0 and covers each open member with a saved review at the head
  that review covers (`store.Kept`'s newer head when the review was kept), as
  the review index lists them. An ID no live unit has answers not found.
- Each pull request the version covered, and each open one that joined since,
  is approved or skipped and named, in that order: `merged`, `closed` (the
  review index's current state, then `Facts`, as the unit's view reads them,
  then the index's saved history), `left` (no longer a member),
  `not_reviewed` (it joined after the review), `unknown` (the index does not
  list it open and it is not known to have merged or closed, so its head
  cannot be checked), `changed` (its current head, from the review index, is
  not the head the version covered),
  `own` (GitHub refuses an approval of one's own), `changes_requested` (the
  reader's standing verdict from the app requests changes, and stays) and
  `approved` (the standing verdict already approves that head, and is on
  GitHub when posting). A regenerated member review at the same head
  changes nothing: the approval is of the code.
- An approval is a sent review appended to the pull request's review record
  in [`uistate`](../uistate/store.go), the same record the app's own reviews
  are kept in, with `unit` (ID, title and `kind`: `stack`, `group` or
  `unit`, how the app names it) and the covered head. It is written before
  anything goes to GitHub, and stays in baum (`url` empty) unless `github`
  asks to post it: then it is posted to GitHub at the covered head with the
  message, one pull request after another, and its `url` set on that record
  (tried twice; when it still cannot be set, the member's `note` says so). A
  refusal is reported on its member (`error`: "GitHub refused: …", or the
  client's own wording when it already says what happened, such as
  unreachable, rate-limited or "GitHub refused the review: …"), which
  stays approved in baum; approving again posts it and links the same
  record rather than adding one. The record is read again and written over a
  window's concurrent save. One approval runs at a time in the daemon, so
  two at once never post the same pull request twice. A member whose record
  cannot be read or written is named in `failed` (`{number, error}`) and the
  rest still go; a review index that cannot be read refuses the approval
  (503).
- Each commit without a pull request the version read and the unit still
  holds is approved in baum only, whatever `github` asks, in
  `commit_approvals` (`approved_commits`); one already approved, one that
  left (`left`) and one that joined after the review (`not_reviewed`) are
  skipped and named (`skipped_commits`, each `{sha, reason}`); one whose
  approval cannot be recorded is in `failed` (`{sha, error}`). Merging a
  unit has nothing to merge for them: they are already on the default
  branch.

The default scoper is the session scoper (`decisionlog.SessionScoper`, named
`session`): root sessions and the pull requests they opened or made commits
in form a unit (see `internal/decisionlog`, "Session scoper"). Beside it, the
issue scopers (`issue`, `project`: issues and projects of the issue
tracker, Linear; `internal/decisionlog`, "Issue scopers") are on by default, and a repository's settings turn on the
time-window scoper (`time_window`, "Time-window scoper" there), whose units
hold commits without a pull request, or the feature scoper (`feature`,
"Feature scoper" there);
each keeps its own units ("Turning scopers on" there), beside the group
scopers' units.
`baum internal units <owner/name>` prints a repository's units as JSON.
A pull request's page shows the units it is in, and a unit's page its
members (`UnitsAPI`, below). Unit reviews are read through the
group routes by the unit's ID (`GET /api/groups/{id}`, its `versions`,
`document`, `patch` and `file`), with `outdated` as `UnitOutdated` has it.
`GET /api/groups` lists, after the groups and read the same way, every chosen
unit with a pull request the review index lists (open or saved), so the
app's lists and pages take units as groups and the list does not grow with
all history.

A new review of a pull request, tile or staged, reads the units it is in
(`assemble.UnitContext`), so its overview can say how the pull request fits
the larger work. A pull request in no unit gets the same prompt as without
units, and only the lookup of its units:

- **When.** A tile review reads the context from the start of the run,
  beside the map and the sections, and only the overview reads it; the
  overview waits at most 30 seconds more for it, and never more than a
  quarter of its own time, then goes on without it. With decision capture
  on, the pull request's linked root sessions whose scope was never
  extracted are scoped first (`decisionlog.SessionScoper.EnsureUnits`), so a
  new session's pull request is in its unit, and the units are scoped again
  so a pull request linked to a session later joins it; a session with a
  stored scope costs no extraction. A staged review reads it before its outline, its first
  stage, and only the outline reads it; it waits at most 10 seconds
  (`generate.StagedUnitWait`), and the read ends two seconds sooner with what
  it has. Scoping the sessions is waited for at most 3 seconds and goes on
  in the background, so a pull request whose session was never scoped may be
  in its unit only from its next review; each unit's Linear issues are read
  for at most 2 seconds, then marked not read. A part that cannot be read is
  left out or marked as not read, and nothing fails the review.
- **What.** For each unit (the three newest when there are more): its
  kind, and its title and intent unless empty; its Linear issues through the Linear source,
  looking up besides the unit's own the keys the unit's pull requests'
  titles and branches name (this pull request's first), each issue as one
  quoted block (title, state, project, link and description, quoted once),
  or marked as not read with the parts Linear did not give; and its other
  pull requests (12 at most), each with its number, state and title from
  the review index ("open, approved in the app" when the reader approved
  it at its head in the app), how its branches meet this pull request's
  and what that means for merging (this one stacked on an open one that
  merges first, on a merged one to retarget from, or on a closed one; one
  stacked on this one; one further down or up the stack through other
  open pull requests, which it names, followed for at most 10 pull
  requests and stopping at a cycle of branches; when something stacks, the
  others into the same base branch), and its latest saved review's summary, or marked not
  reviewed. Never their code.
- **Bounds.** It is masked like the bundle and kept within 32 KiB
  (`MaxEvidenceText`), shared between the units; an intent is cut at 1 KiB,
  an issue at 3 KiB (1 KiB for one only a sibling names) and a summary at
  1 KiB, six issues a unit at most.
  Everything people, Linear or models wrote is quoted.
- It is not part of the bundle or its digest, so a sibling's new review, a
  unit's change or an issue's edit never makes the pull request's review
  out of date; the next review reads them as they are then. A stored
  review does not record the unit context it was written with.

### Choosing among scopers

When several scopers give the same work a unit, one of them is **chosen**
(`Choose`, saved by `Store.ChooseUnits` after the scopers run), so a person
sees and reviews each piece of open work once. Each unit records whether it
was chosen and why (`chosen`, `choice`: "Chosen over …", or which unit was
chosen over it and the rule that decided, such as "The firmer link wins:
issue.", "An issue wins over its project.", "A unit holding
all of another's open work and more wins.", "A unit cut by count or time
loses to a whole unit." or "The unit
grouping more of the work wins."; `chosenOver` builds its first sentence,
so a change to the winning unit can find these choices by it). Units that were not chosen are kept, with their IDs, and
read only by their scoper and the chooser: every read that lists, shows,
reviews, approves or merges units (`Units` with no scoper, `AllUnits`,
`UnitsOfPullRequest`, `Unit`, `Reviewable`, `Alternatives`) reads chosen
units of two or more pull requests alone, so the others get no list row, "Part of" line, automatic review,
approval or merge. Saving a review reads any live unit, so a review
that finishes after its unit lost the choice is kept. A unit no longer
shown, not chosen, removed or left with fewer than two pull requests, that has saved versions stays readable
(`Store.Saved`): `GET /api/groups/{id}` answers it with `read_only` true,
and its `versions`, `document`, `patch` and `file` routes and
`GET /api/units/{id}` answer as for a shown unit, so its page shows its
saved reviews and changes nothing. Groups (stacks and the person's groups) are not choices:
they are always shown, as before.

- Two units compete when they share open work (an open pull request, or a
  commit), or when one of them holds no open work and they share a merged
  or closed pull request.
- A unit a person changed is always chosen, before the others, so a unit
  competing with it (sharing its open work, or holding no open work and
  sharing its done work) never is: from the change itself, which takes the
  choice from the units holding the open work it added. A unit of the person's
  that another was chosen over with `use` stays not chosen.
- The other units are taken best score first; each is chosen unless it
  competes with one chosen before it. So every open pull request is in one
  chosen unit or in none: one in none keeps its own row and review. Ties go
  to the firmer scoper, then the older unit, then the lower ID, so a run
  with no change chooses the same units.
- The **score** adds:
  - how firm the scoper's links are: issue 5, agent session 4,
    feature 3, project 2, sprint (time window) 1;
  - coverage: 12 × the unit's open pull requests and commits as a share of
    the most a unit holds (8, `MaxUnitPullRequests`), so a unit that groups
    more of the work outweighs a firmer one holding a single pull request.
    A sprint, a slice of time rather than of the work, gets no coverage
    while a firmer unit holds any of its open work, and a project
    none while an issue unit holds any of it, so an issue unit always
    wins over its project unit, even with one pull request;
  - −12 for a split, a unit a scoper cut by count or by time (a title
    ending "(3 of 21)"): as much as all of coverage, so a whole unit holding
    the same work beats a part cut from one;
  - −4 for a catch-all, a project unit packing several issue trees
    (a title ending "and 2 more");
  - +1 for the unit an earlier choice chose, so another unit must be
    clearly better to replace it and units and their reviews do not flip
    back and forth. A new unit is stored chosen, so new work is never
    hidden, but has no choice recorded yet and gets no bonus.

  A whole unit (not a sprint, a split or a catch-all) with two or more
  open pull requests that holds all of another unit's open work and more
  scores at least 0.5 more than that unit, so coherent work is not shattered
  into the single pull requests a firmer scoper holds. Units are raised
  fewest open pull requests first, so a raise carries to the units that
  hold them. A project holding an issue unit's open work is never
  raised, so it never wins over that issue unit; its choice then reads "A
  project wins nothing by size over work its issues' units hold."
  where it lost to a unit holding less (a sprint's "A sprint wins nothing
  by size over work a firmer unit holds.").
- A unit holding only merged or closed pull requests that an earlier
  choice decided keeps that choice while it can. One chosen is taken right
  after the person's units (ranked among such units, so of two sharing done
  work one stays chosen), and a new unit sharing that work never takes it
  ("The unit chosen before stays."); only a unit a person changed does. One
  not chosen is taken last, so it is chosen again once no chosen unit holds
  any of its work, as when the unit chosen over it was removed. So done
  work stays where it was chosen, even a settled project's from a
  new issue unit: the one exception to an issue unit winning over its
  project. Each piece of done work is in one chosen unit among the units
  without open work; a unit with open work competes on that work only and
  may share a merged pull request with a settled unit.
- A unit of the person's that another was chosen over with `use` records
  the unit now holding its open work ("You chose another grouping over
  it." when none does), so its choice never names a unit chosen no more;
  `use` updates those sharing the work it took at once.
- A unit without a pull request or commit competes with none and is
  chosen.

## Storage

The group tables share the private [`app.sqlite`](../appdb/README.md)
application database in the state directory, not a clone: a group outlives
any one clone.

| Table | Holds |
| --- | --- |
| `groups(id, repository, name, members, stack, chain, created, updated, deleted)` | the stack scoper's state per stack group: open `members` (JSON numbers), first name, `chain` (each member's parent, branches, author and state, merged ones included), `deleted` (0 while live); deleted with `stack` 1 is a stack the person deleted, whose pull requests form no stack; rows with `stack` 0 are not read |
| `versions(group_id, version, metadata, members, document)` | immutable combined reviews keyed by group ID and version; `metadata` is `store.Metadata`; `members` is the reviewed `stack.members` copied out of the document for listing |
| `stack_summaries(group_id, summary)` | one row per stack group, replaced when written again: `summary` is JSON with the text, the member reviews it read (`members`, each `{number, review_version}`), the model, the prompt and the time |
| `units(id, repository, scoper, kind, title, intent, reasons, created, deleted, updated, taken_from, chosen, choice, combined_into)` | review units, groups included (a group's name is its `title`); `reasons` is JSON strings; `deleted` is when the scoper or the person removed it, 0 while live; `updated` is when a group or a unit of the person's last changed, 0 for none; `taken_from` is the scoper a unit the person changed came from, empty otherwise; `chosen` is 1 for a unit shown and reviewed (Choosing among scopers; a new unit starts chosen, a group always is) and `choice` why; `combined_into` is the unit a removed unit was combined into, empty otherwise |
| `unit_members(unit_id, type, ref, method, confidence, reason, added_by)` | each unit's members, keyed by unit, type and ref; the `(type, ref)` index answers which units a pull request or session is in |
| `commit_approvals(repository, sha, unit_id, note, at)` | the approval in baum of a commit without a pull request, through a unit |

Opening the store gives each `groups` row without a unit one under its ID,
with its members (`migrateGroups`): a stack group's, dissolved ones
included, is the stack scoper's, any other the person's, and a deleted
group's is deleted. Its versions and stack summary, keyed by that ID,
resolve through it. A group that has a unit is left alone. It also migrates
the old scoper IDs `linear_issue` and `linear_project`
(`repos.RenamedUnitScopers`) to `issue` and `project` (`renameScopers`):
`scoper`, `taken_from`, the members' `added_by`, and in `choice` the scoper
after a quoted unit title and the rule it ends with. Unit IDs stay, so units
keep their saved reviews.

A stack summary is not a review version: it has no document and no
history, and keeping the member review versions it read in the row lets
the list tell whether it is current from the review index alone. Combined
review versions an earlier release wrote for a stack group stay in
`versions`, unlisted while the group is a stack group; they show again if
the person takes the group over.

The group list reads version counts and latest summaries in one query for
all live groups. The `groups(repository, deleted, created, id)` index bounds
stack synchronization reads to the repository being synchronized.

Group versions are keyed by group ID, never by `{repository, number}`, so
they never collide with a member's own versions in the clone's
`versions.sqlite`. `Store.Versions(id)` adapts a group to the
`generate.Versions` interface `generate.Publish` takes: `Put` appends only
while the expected version is still the latest. Run leases are not
recorded for groups; the job queue shows a running group job.

## Generation

Only a group a person made, or a review unit, is generated.

A job item names `{clone, group}` instead of `{clone, pr}`; its `pr` is 0, so
no pull request logic (automatic scheduling of pull requests, notices)
matches a group job. An automatic group job's head is its members' heads
(`Prepared.Members`): it is busy or a duplicate only against jobs of the same
group. Preparation reads every member's head, state and
author permission from GitHub like a pull request job: a member from a fork
or an author without known write access needs the isolation confirmation
for the whole group. Its budgets are one run's, as for a pull request. A
queued job is rechecked before running: every member head must be the one it
started from.

A review unit's job is a group job whose `group` names the unit; it is
prepared and run as below, with its kind, intent and evidence.

`generate.Run` with `Options.Group`, the composer:

1. Assembles each member with the ordinary assembler (no description
   images), each into its own checkout archive. Each member's checkout gets
   an equal share of the checkout byte and file budgets.
2. Merges them (`assemble.MergeGroup`) into one bundle: the group's name and
   a list of the members with their descriptions as the pull request header
   (number and branches of the lowest member), every member's hunks in member
   order with duplicates (the same change in two members) listed once,
   the union of checks, conversation, threads, sessions and references,
   and `FileComparisons` with one comparison per member. A unit's body opens
   with its kind and quoted intent (`Unit.About`) and ends with its evidence:
   what the job's unit sources (`jobs.Local.UnitSources`: sessions, Linear
   issues and features; the pull requests are the bundle itself) and, for its
   commit members, `assemble.CommitSource` in the job's clone (each commit's
   message quoted, its files with their line counts and as many of its
   patches as fit; the body's first line counts them) read about its
   members, each item's title quoted, within 64 KiB
   (`EvidenceText`, `MaxUnitEvidence`), each item cut to an equal share of
   what is left. A source that fails is left out. The merged bundle, unit
   text included, is fitted to the configured caps again and digested: one
   budget for all of it.
3. Unpacks each member's checkout at `members/<number>/head/` and
   `members/<number>/merge-base/` in the run directory, and writes
   `members.json`: each member's number, title, `status` (`open` to review,
   or the done work's `merged` or `approved`, which the body marks too),
   reviewed head and a compact
   projection of its saved review (summary, and sections with their ID and
   hunks, and risks). A section's ID there is `MemberSectionID`:
   `sec_pr<number>_` and the section's own ID without `sec_`. A section
   whose details are pending or failed has "Details for this section are
   unavailable." in place of its summary.
4. Writes the review in stages (`agent.Generator.StagedReview`), with the
   unit reviews' agent when the person chose one in Settings
   (`unit_backend`, `unit_model` and `unit_effort`,
   `repos.Preferences.ResolveUnit`, read when the job is prepared and run)
   and otherwise the reviews' backend and model, under one run's budget, with the
   unit prompts (`agent/prompt` `UnitPrompts`, version
   `unit-review-public-v5`): the staged review's prompts with
   `review-unit-public-v2.md` after the shared text. It leads the overview
   with what the unit achieves against its intent, then how its pull
   requests fit together; the sections, which may cover hunks of several
   members, carry what needs attention. Each done member gets one short
   section after the open work's, at level 1 without risks or attention,
   holding only its hunks the open work builds on; its other hunks stay
   unassigned, in the diff as context. Findings, `implements` and the
   recommendation are about the open members the reader has not approved,
   and done work only where it bears on them. It is about as long as one pull
   request's review: one to six logical sections for the whole unit, and
   details sized as for one pull request. A section of the outline takes a
   member section's saved details by reference (`MemberSections`, as
   `StagedRun.Reuse`, with the group's own previous version, whose sections
   win an ID both hold) when it has that section's `MemberSectionID` and
   hunks, or, under any ID, when it holds that section's hunks and
   otherwise only a later stack member's changes to the same files: hunks
   of another member whose diff also holds one of the section's hunks
   (`review.ReusableSectionDetails`). A hunk of a member beside it, or of
   the section's own member, needs details written, so a risk across
   members or across the member's own sections is not lost. Of several
   member sections that fit, the one with the most hunks is taken, the
   earliest member's on a tie. What is reused is the summary, ending
   "Details are in #N's review.", the attention and the risks, without the
   evidence and blocks. Inside a stack an earlier member's risk may already
   be fixed by a later member; the reused section keeps it as that
   member's review says. A tile review (`baum.review/2`) offers each
   section's gist as its summary, anchored on the section's hunks, and its
   risks, anchored on the hunks they cite. Hunk IDs
   hash their content, so the same hunks are the same code. Details a
   member's review wrote under older rules are still reused: evidence of
   kind `ci` is dropped, and so are evidence items, behaviour steps and the
   attention's sentences whose wording a later rule rejects
   (`review.PruneReusedSectionDetails`, reported as the run's pruned
   sections); a summary or risk that fails sends the section to the details
   stage. The run is marked `StagedRun.Unit`: an
   overview text over `agent.UnitOverviewWords` words, or an outline of more
   than `agent.UnitMaxSections` sections, is sent back for repair while
   repairs remain, and the context keeps only its `area`. With done members,
   `StagedRun.OpenHunks` names the hunks of the members to review: one in no
   section is sent back too, and only sections holding one count toward the
   bound. Their line
   anchors are first moved to where each hunk is in the merged diff, by the
   member's own hunk ranges (`review.FitPreviousHunkAnchors`). To every
   draft and to the document the host adds `stack` (title: the name on one
   line, cut at a word to 80 characters with "…" (`ShortTitle`, as a stack's
   suggested name is); `members`: number, head SHA and member review
   version) and each section's `pull_requests`, the members whose hunks the
   section lists. A previous version's sections are carried without their
   `pull_requests`, which are named again from their hunks. A previous
   section none of whose hunks is in the diff any more (a member left, or it
   was already obsolete) is not carried at all, so it does not stay in every
   later version as an obsolete section with its old risks.
5. `Store.Put` stores the version of the group or unit. A review never
   renames a group.

The run's calls, tokens and cost are the job's, as a pull request review's:
they show in the job's progress and in baum's work (the jobs ledger).

The stored document is a stack-shaped `baum.review/1`: `review.pull_request`
is the lowest member's number, as a hosted stack review holds its root
member, and `stack` names the members. No schema change.

### Unit review checks

`internal/jobs/unit_local_test.go` composes a unit's review of real pull
requests through the job path the daemon runs, with the real backend and
GitHub, and writes it to `$BAUM_UNIT_OUT/unit-review.json` for reading. It is
skipped unless `BAUM_UNIT_CLONE` names a clone whose review store holds a
saved review of every pull request `BAUM_UNIT_PRS` lists; it fetches into
that clone. `BAUM_UNIT_KIND`, `BAUM_UNIT_TITLE` and `BAUM_UNIT_INTENT` give
the unit. It runs on the host, for the agent's sign-in and the GitHub
connection:

```sh
BAUM_UNIT_CLONE=<clone> BAUM_UNIT_OUT=<dir> BAUM_UNIT_PRS=<n>,<m> BAUM_UNIT_INTENT=<text> \
  go test ./internal/jobs -run TestLocalUnitReview -count=1 -v
```

## Viewing

A stack group's page is its overview (above). For a group a person made,
the group page renders the combined review with the shared viewer (the
group name as heading, member labels on sections). Patches come from
`GET /api/groups/{id}/patch`, which picks the member whose comparison
(`index.file_comparisons`) changes the path and whose hunk header matches the
cited hunk's range. The patch is masked as a stored hunk is
(`locallink.Patcher`, `bundle.RedactFilePatch`), as for a pull request's
`GET /api/patch`. Sessions and commits are not listed for a group in v1;
the viewer shows the sessions the document recorded.

## HTTP

Behind the daemon's authenticated host. JSON is decoded strictly; errors are
`{"code","message"}`.

| Route | Result |
| --- | --- |
| `GET /api/groups` | `{"available":true,"groups":[Group]}` |
| `POST /api/groups` `{"name","members":[{"repository","number"}]}` | create (201); `cross_repository`, `invalid_group`, `not_picked` (400) |
| `GET /api/groups/{id}` | one group (404 when missing or deleted) |
| `PATCH /api/groups/{id}` `{"name"?,"members"?:[number],"remove"?:[{type,id}]}` | rename or set members; `remove` takes a review unit's members of any type out (Review units) |
| `DELETE /api/groups/{id}` | delete (204); a group only |
| `POST /api/groups/{id}/combine` `{"unit"}` | combine another unit into a unit |
| `POST /api/groups/{id}/split` `{"name","members":[{type,id}]}` | split members off into a new unit (201) |
| `POST /api/groups/{id}/use` | make a unit the chosen one of its work, the person's |
| `GET /api/groups/{id}/versions` | `store.Metadata` with `members` (`reviewed`'s shape), for a unit `commits` (the commits without a pull request it read), and `approved` (the members it read as approved; null for a version made before versions recorded them), newest first |
| `GET /api/groups/{id}/document?version=` | the latest or the named version |
| `GET /api/groups/{id}/patch?version=&path=&hunk=` | `{"patch": string or null}` |

`Group` is `{id, repository, name, members, stack, landed, created_at, updated_at,
version_count, latest, risk_score, reviewed, outdated, approved?, overview?}`: `latest` is the
latest version's metadata (or null), `reviewed` the members it covered with
their heads, and `outdated` as above. A stack group reports no versions
(`version_count` 0, `latest` null, `reviewed` empty, never `outdated`), its
`risk_score` is its riskiest member review's, and it has `overview`:
`{riskiest, reviewed, summary, current}`, the riskiest member's number (absent
when no review has a score), how many open members have a saved review, the
stack summary (or null) and whether that summary read every open member's
latest saved review. A group or a stack adds `approved`, its members the
reader approved from the app at their current head (absent when none), so
the app asks for no review of one whose open members are all approved. Its
`versions` route answers `[]` and its `document`,
`patch` and `file` routes 404. Every mutation publishes an `index` event.
A review unit's `Group` (`Reviewable`: its title as `name`, its pull request
members) adds `unit`: `{kind, intent, scoper, commits, merged, closed,
unread, approved, own}`, `commits` counting its commits without a pull request, `merged`
and `closed` its pull requests that merged or closed unmerged (as `Store.Facts`
reads them), `unread` its merged ones without a saved review (`Store.Reviewed`),
which count toward no unit, and `approved` its other ones the reader approved from the app
at their current head (their review records' standing verdict), and `own`
the reader's own open ones not approved (`Authored`, from the review index),
which a unit approval leaves and which are not left to review: the app counts
what is left to review from these. The page and a retry of the unit's
details decide this per member in one place (`MemberVerdict`), so both call
the review current or outdated alike. It adds `reviewed_commits`, those
its latest version read, and `reviewed_approved`, the open members its latest
version read as approved (absent when none); the list holds, after the groups, every live unit with a pull
request the review index lists.

`GET /api/units?repository=&pr=` (`UnitsAPI`) answers `{"units":[UnitView]}`,
the units the pull request is in, oldest first (none is `[]`): each unit's
`id`, `scoper`, `kind`, `title`, `intent` and `reasons`, then its members,
each with why it is in the unit (`method`, `confidence`, `reason`):

- `pull_requests`, by number: `title`, `state` (`open`, `closed`, `merged`
  or empty when unknown), `url` and `review_page`, whether the review index
  lists it, so the app has a page for it. The index's title and state come
  first; the decision log's pull requests (`decisionlog.Store.UnitFacts`)
  fill in one the index does not list, such as a merged one.
- `issues`: the unit's Linear issue members, completed from what Linear
  answered in the last five minutes (`key`, `title`, `state`, `url`), never
  asking Linear, so the units never wait on it. A member Linear did not find
  keeps its key with the rest empty. An issue key a member pull request's
  branch or title names is added when Linear found it, with method
  `named_by`, confidence 0.9 (as the issue scopers weigh a branch or
  title), and a reason naming the pull requests, so text like `UTF-8`
  adds nothing. A key not read lately is `pending`, with its key only.
- `sessions`, by root session ID, with the `agent` and scope `title` the
  decision log holds, empty when it holds none.
- `commits`, commits without a pull request, by SHA: the `title` (subject)
  and `author` the time-window scoper read, `url` on the repository's host,
  and `approved`, whether a unit approval approved it in baum.

A missing or invalid `repository` or `pr` is `invalid_request` (400).
Each unit has its `choice` too, naming units by title and scoper ("…
(agent session) was chosen over it.", "(sprint, yours)" for one of the
person's), and `taken_from` for one of the person's. `GET /api/units/{id}` answers
`{"unit":UnitView}`, one unit (chosen, of two or more pull requests) as its page shows it,
`{"combined_into":{"id","title"}}` for a unit combined into one that is
shown, a unit no longer shown that has saved versions (`Store.Saved`, without
`alternatives`), `unit_removed` (404) for a unit removed otherwise that has no
saved review version, so the app names it a unit, `not_a_unit` (404) for a
chosen unit not shown without one, that is one left with fewer than two pull
requests, or `not_found` (404), which a unit not chosen without one answers. It adds `alternatives` (`Store.Alternatives`), absent when none: the
live units not chosen, of two or more pull requests, that share a pull request or commit with it, oldest
first, each a `UnitView` whose `choice` says which unit was chosen over it,
with `chosen_over` when that is this one and `chosen_why` the rule that decided (none when a person's change decided).
`POST /api/units/issues` `{"keys":[...]}` reads up to 24 keys from Linear and
answers `{"issues":{KEY: {key, title, state, url}}, "unread":[KEY]}` with
those it read and, as `unread`, those whose request to Linear failed,
which the page offers to read again; a key Linear does not know, and any
key while Linear is not connected, is in neither. The
daemon mounts both beside `/api/groups`.

`PATCH` goes through `API.Update`, which a chat's proposal to rename a group
or add and remove its pull requests also saves with (see "MCP server for
agents" in `ARCHITECTURE.md`). It calls `Store.UpdateWith`, `Update` with the
name and members chosen from the group as the writing transaction reads it:
an error the choice returns (a proposal read at another state of the group)
writes nothing. `CheckUpdate` refuses what `Update` would refuse of a name
or members, without writing.
