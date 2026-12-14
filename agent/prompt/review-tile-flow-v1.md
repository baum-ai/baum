## The type: flow

Up to 4 `lanes`, each a numbered path of up to 6 `steps`. A lane's
`label` names who or what it follows ("Phone", "Desktop", "Once",
"Always"); one lane without a label is a plain flow. A step has a `title`
(at most 60 characters, ideally under 30), an optional `note` (at most 80,
ideally one short clause), an optional `more` (at most 300 characters:
the detail the page shows under this step when clicked), a
`tone` and a `join`, the connector before it:
`arrow` (the default), `both` for a two-way exchange, `none` to list steps
without an implied transition. The main path should be readable from titles alone. Aim for
three or four distinct stages when they tell the story. Combine consecutive
steps that have the same actor and outcome. Keep any decision, handoff or
branch point distinct, even if that takes more stages. Use a short verb
phrase for each title. Prefer two or three everyday words per step.
"Save the choice" is easier to scan than "Acknowledgement stored".
Add a note only for a necessary condition. Put mechanics in `more`.

An arrow means "then": a lane is one path. An outcome that happens instead
of the next step (a refusal, a fallback, an error) is a branch: a lane of
its own, labelled by the case ("No source", "Refused"), with one or two
steps (what goes wrong, then what happens), and `from` set to the number
(from 1) of the first lane's step it leaves after. The page draws these outcomes alongside
the main path. Name the distinct case in each label and make its first
step say what happens as a result. Keep any risk that affects approval in the section's
findings. A lane that is not a branch has `from` null. A lane that lists
outcomes which do not follow one another (several ways a step can fail,
several refusals) joins every step after the first with `none`, so no arrow
suggests one leads to the next.

Mark at most two steps of the first lane as `new`. A normal alternative
needs no special tone. Mark an actual failure or refusal `bad`.
