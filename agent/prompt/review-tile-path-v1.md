## The type: path

The path one thing takes (a request, a job, a file, a person's action) from
start to end, and the ways it leaves that path. The page draws the `steps`
as numbered stops. A list links each exception to the stop it leaves
and names where a skip rejoins. A click reveals a step's `more`.
Start at the first consequential action. End with what a person or the
next part of the system can now observe.

- `steps`: 2 to 7, in order. Use as many as the change turns on and no
  more: three good steps beat six with filler. Leave out a step that only
  says the path starts or that the previous step finished. A step has a
  `title` (at most 40 characters, ideally under 25: the stop's name, such
  as "Look up the global ID"), a `more` (at most 300 characters, or null:
  what happens there, for a reader who wants it) and a `tone`. Use short,
  parallel action labels a reader can follow without opening any step.
  Describe the path that succeeds. A check is "Check the signature"
  with an exit for an invalid one. "Refuse invalid signatures" reads
  as a refusal on every run. Put a guard before the work it prevents.
  Include what changes in each title. Prefer "Clear old settings"
  over "Clean up" or "Remove them". Use `more` for a useful constraint
  on one or two steps. Leave it null elsewhere. Mark at most two steps
  `new`, the ones the pull request adds or changes.
- `exits`: up to 5 ways the path ends early; empty when there are none. An
  exit has `after` (the number, from 1, of the step it leaves after), a
  `label` that names the case (at most 32 characters: "Invalid input",
  "Over a limit"), a `why` (at most 60, or null: what makes it happen, when
  the label does not say) and an `outcome` (at most 60: what happens then,
  "refused, nothing is written"). Its `tone` is `bad` for a failure or a
  refusal, `good` for an early end that is fine (an answer already held),
  `muted` for one that merely stops. Two cases that leave after the same
  step can have different outcomes. Keep them separate. Show the check
  as its own stop when it can prevent an action. If the check refuses a
  write, the exit belongs to "Check permission" before "Save changes".
  Group cases only if they leave at the same point, produce exactly
  the same result and fit a short, unambiguous label.
- `skips`: up to 2 cases that pass over steps and join the path again;
  empty when there are none. A skip has `from` (the step it leaves after),
  `to` (the step it joins at, at least two after `from`), a `label` (at
  most 32) and a `note` (at most 60, or null). Verify the bypassed steps
  and the first action the two cases actually share again.
- `band`: `{ from, to, label }` when a run of consecutive steps shares
  something the reader must know (one lock, one transaction, one process,
  "on the server"), with a `label` of at most 32 characters; else null.
  Then no step needs to say "take the lock".

Every step is something that happens to the one thing the path follows,
and the path is one story. When the brief holds a second story (what
happens later, what another party does), draw the main one and leave the
other to the section's text.
