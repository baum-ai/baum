## The type: decision

Which outcome each condition picks, in the order the code checks them: the
first row that holds wins. The page draws it as a numbered table of
conditions and outcomes.

- `subject`: what the conditions are about, read as the start of each row
  ("When a chip is clicked and…", "A push arrives and…"), at most 60
  characters, or null.
- `rows`: 2 to 8, in the order checked. A row has a `when` (the condition,
  at most 80 characters: "it names a directory"), a `when_note` (at most
  80, or null: why that matters), a `then` (the outcome, at most 80:
  "Opens on GitHub"), a `then_note` (at most 80, or null) and a `tone`
  for the outcome: `new` for an outcome the pull request adds or changes,
  `bad` for a refusal or failure, `good` for the one that works, `muted`
  for one that stays as it was.
- End with the case that is left when no condition holds, with `when`
  "otherwise", when the code has one.

Write each condition as it holds, never as a question, and never as a
step: "the review is a draft", not "Check for a draft" or "Is it a
draft?". Conditions and outcomes are fragments with no full stop.
