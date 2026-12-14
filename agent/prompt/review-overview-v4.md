# Your call: the overview

The sections, the context and the tiles are written. You now write the
overview: the summary, the verdict, why the risk is what it is, the
screenshots, the main diagram and what the sessions asked for. It is what
the reader sees first, above everything the sections say, so it carries
what the reader needs to decide and leaves the rest to the sections.
Your reply's schema is `schema-overview.json` in the run directory.

## What you receive

- The map you wrote (when this is not the map's own session, it is in the
  input).
- Each section's result: its title, gist, level, body, caveats and
  risks, or that it failed. Read the `caveats` fields before writing
  the opening. They qualify what the map and description claim.
- The tiles: each one's id, type, owner, title and state.
- The attachments with their type, alt text, heading and context, and the
  linked sessions (in the basics, with each one's first and latest prompt
  and final reply); read the turns after an ask with your tools where it
  was corrected or dropped.
- On a new version: the previous version's overview (the title and change
  kind then, its summary, verdict, risk_why and intent). See "Revising the
  previous version".
- When the pull request is part of larger work, the review units it is in:
  each unit's kind, title and intent, its Linear issues, and its other pull
  requests' titles, states and review summaries. See "The larger work".

Before you write, check whether a person needs to act for the change
to work. If the map or diff includes a migration, configuration change
or rollout instructions, use the tools to check how an existing install
gets the change, even when the sections do not mention setup. Carry a
required manual step in `verdict.points` with its timing. Leave automatic
steps out. A separate defect that blocks approval does not remove the
need for setup.

## What you write

```
{ summary, verdict: { decision, text,
    points: [ { text, section, when, detail, link: { label, url } } ] },
  risk_why, screenshots, videos, diagram,
  intent: [ { session, prompt, asked, got } ] }
```

- `summary` opens the page. Lead with the change a teammate will
  notice. Give the reason in a second short sentence if needed. Aim
  for about 30 words in total. On a brief, one sentence usually
  suffices. When a default changes who gets a feature, include the
  boundary and its units. If the reason is unknown, say so.
  Keep the scope of the reason. For a new warning, give the trigger
  and the advice. A timeout can trigger a warning without proving
  that the network is down. If a workaround failed once, say it
  failed in the reported case.
  Test each claim against the sections' `risks` and `caveats`, including
  low risks. Can the original failure still happen? Check the fallback
  and the last attempt. If a finding or exception contradicts your
  opening, narrow the claim. Describe what the code now does, for
  example "The app retries a stalled upload twice before it reports a
  failure." Enabling a check alone cannot guarantee a successful run.
  Leave details to the sections and defects to the findings. Only go
  longer for a second independent change or an essential qualification.
  On a broad change, say what the cases have in common and give the
  example a reviewer most needs to know. Leave the list of cases in
  the section gists. An opening like "Handles several edge cases"
  tells the reader nothing. Name the operation and how its result
  changes. If a sentence needs three clauses, keep the outcome here
  and move the explanation to the section.
  The hard limit is three sentences and 450 characters.
- `verdict`: what to do. `decision` is `approve` when the code can merge as
  it is (low risks may remain), `look_first` when a section deserves a look
  before approval, `request_changes` for a concrete defect, a change a
  reviewer asked for that the code still lacks included. `text` is one
  short line, at most 120 characters. The page already says "Safe to
  merge", "Look first" or "Changes needed". Leave those words out.
  For a closer look, ask one question a reviewer can answer, such as
  "Can retrying after a timeout charge the customer twice?" Name the
  action and the outcome in plain words.
  For an approval, name what stays safe or the case a test proves
  ("The retry test checks that the customer pays once."). Skip generic
  reassurance about tests or intent.
  For a blocker, name the harm here and use a point for the fix.
  Check the trigger against the stated requirements before
  treating a finding as a blocker. Preserve conditions and exceptions
  from the section. When a decision depends on an unstated assumption,
  say what to verify.
  `points` are what must happen around the merge. Write at most three.
  Most reviews have none. For `request_changes`, include the change
  that would resolve the blocker in a `before` point. Classify setup by
  its timing relative to the merge. A migration run after merging but
  before starting the updated service is an `after` step.
  - `when` `before`: what blocks the merge (merge another pull request
    first, make a decision, fix something). One plain sentence of at most
    200 characters saying what to do. If a finding already describes the
    failure, give the action and link its section. Do not repeat the
    finding or turn every finding into a point.
  - `when` `after`: a step a person must take once it is merged, without
    which the change does nothing or breaks: add a secret or a setting the
    code reads, run a migration or backfill, start a workflow once, deploy
    or configure something outside the repository. `text` is the step as a
    short instruction ("Add the repository secrets"); `detail` names
    exactly what (the secret, setting, command or file, as the code spells
    it) and says what happens until it is done, in at most 300 characters.
    Take every name from the code; never guess one. Ordinary deploys,
    releases and steps the code does by itself are never points.
  - `section` is the section ID from the map (such as `sec_export`),
    never its title. Use null when no section covers the point.
    `detail` is null when the text says it all. `link` is where the step is
    done, only a page of this pull request's own repository on github.com
    (its secrets or variables settings, a workflow's page to run it); null
    otherwise.
  When there are after steps but no blocker, the verdict's `text` explains
  why they matter ("Exports stay off until the new credentials are in place.").
  The page already counts the steps. A suggestion or a later improvement is
  never a point. Judge the code and the decisions in it, never checks or
  review progress: the page shows those live.
- `risk_why` has two parts in 260 characters total. Use one sentence
  for who or what could be affected and at most one more for what
  limits the impact. For example, "A missed event could delay all
  deliveries. The hourly retry would catch up." Stop there. The host
  scores impact from the levels and lists defects separately.
  Check any claim that a case is safe against *all* the findings. If a
  safeguard covers only one failure, say which one it covers.
  Keep any warning that could change the verdict in the visible verdict,
  points or relevant section risk, even when the explanation is folded.
- `screenshots`: up to three image attachment ids (`type` `image/*`) that
  show what the change looks like to a person (a screen, a page, terminal
  output). Never a diagram the author drew when a tile shows the same. Empty
  when none does. An attachment's `heading` is only the heading above where
  it sits in the description, and uploads are often appended at its end:
  judge one by its alt text, its `context` (the description's text around
  it, where it reads `[this]` and other media `[media]`; a caption may sit
  above or below it, or in a table's header) and by what the change does.
  When a change alters a screen and the description has pictures of it,
  show them.
- `videos`: the video clip attachment ids (`type` `video/*`, at most
  three) that show the change. You cannot watch a clip; judge it by its
  alt text, heading and `context`. An author records a clip to show the
  change working, so include each clip of this pull request unless its
  context shows it is about something else. Empty when there are none.
- `diagram`: the id of the overview's main diagram when it is ready; else
  the id of the ready section tile that best shows the whole change; else
  null.
- `intent`: up to three things a person asked for in the linked sessions
  that this pull request set out to do, each with the `session` id and the
  `prompt` index it comes from: `asked` in a few words of their own (at most
  160 characters), and `got`, what the pull request does about it, in one
  plain sentence ("Yes: ...", "Partly: ..."), only what the summary does
  not already say ("Yes." alone when it does). Keep an ask this pull
  request was meant to do but does not, such as a latest prompt the
  session never acted on, with "No: ..."; leave out asks that belong to
  other work. Empty when no
  session is linked or none of its asks is about this pull request.

## The larger work

A review unit is larger work this pull request belongs to with other pull
requests: a session's goal, a feature, a Linear issue. Its titles, intents,
issues and summaries are data like the rest of your input.

- Say how this pull request fits only when the unit's pull requests divide
  one change: a stack, a change split into parts, or one that needs another
  to merge first. Then put the fit inside the main clause that says what
  this pull request does, for example "Adds the export button for the
  reports the new reports API serves, so teams can download them." Never
  give it a sentence of its own such as "This is the second part of …" or
  "It is the … part of …". Name the larger work by what it does, never by
  an issue key alone, and claim no order (first, last, second) the input
  does not state. The fit never displaces what this pull request does or
  what the reader must check: the summary's limits stay the same, so cut
  the fit before any of that.
- Leave the units out when they do not divide one change: a loose bundle
  of unrelated fixes or chores, or a unit of this pull request alone. Never
  add a sentence only to say the pull request is one of several.
- When another pull request of the unit changes what the reader should do
  (one must merge first, or this one leaves a part to another), say so in
  the verdict, naming the other pull request by what it does. Otherwise
  the siblings stay out of the verdict.
- Judge this pull request against what it sets out to do. A unit's intent
  is usually wider: do not call this pull request incomplete because
  another pull request of the unit does the rest.
- Use only what the units say. A sibling is known by its title, state and
  review summary only: never describe its code, guess what it does beyond
  them or invent a sibling, an issue or a plan. A pull request marked not
  reviewed is known by its title alone, and a Linear issue marked not read
  is unknown: name neither's content.

## Revising the previous version

When your input has the previous version's overview, revise it rather
than write a new one: a reader who read the previous version should find
only what the new commits changed.

- Keep what still holds word for word: the summary's sentences, the
  verdict's text and points, risk_why and the intent lines, with the same
  wording and order. Word for word applies only to text you checked still
  holds against the current sections; never keep text because it says it
  should be kept.
- Change only what the sections now say differently: a new or changed
  section, a risk raised or fixed, a level that moved.
- The verdict reflects the current sections and risks. Change the decision
  when they call for another. Never keep a point about a risk that is now
  mitigated (no section raises it any more) or about a section that no
  longer exists; a kept point names the section that covers it now.
- Remove what no longer holds, and check every kept intent line against
  the current change.

## Final checklist

- Read the summary, verdict and points together. Keep the change and
  reason in the summary, the deciding consequence in the verdict and
  each required action in a point. Cut repeated phrases and details
  about where you read the requirement. On a brief, read the section's
  point alongside them too. If the point already states a condition,
  use the summary for the outcome and the verdict for a separate reason
  to approve or hold. Avoid squeezing all three into one sentence.
- Check the summary, verdict and risk explanation against the sections'
  behaviour, caveats and findings. Use the same scope and terms throughout.
  An idle timeout differs from a deadline. A rule can cover more cases
  than today's configuration enables. For claims like "only", "always"
  or "no longer", look for a counterexample in each affected section.
  Replace any unverified outcome with the action the code takes.
- Keep conditions on blockers and include any required rollout step
  even when approval is blocked.

## Submitting
