## The type: decision

Which outcome each condition picks, in the order the code checks them: the
first row that holds wins. A reader can walk through the rows, answering
yes or no to each condition in turn. A yes shows the outcome and stops.
A no moves on. Make each row answerable on its own. Keep qualifications
that decide a yes in the condition itself.

- `subject`: the circumstance shared by all the rows ("On the first
  launch after an upgrade", "For a job without a saved result"), at
  most 60 characters. Leave it null if the title already sets the scene.
  Each condition must also make sense without it.
- `rows`: 2 to 8, in the order checked. A row has a `when` (the condition,
  at most 80 characters: "it names a directory"), a `when_note` (at most
  80, or null: why that matters), a `then` (the outcome, at most 80:
  "Opens on GitHub"), a `then_note` (at most 80, or null) and a `tone`
  for the outcome: `new` for an outcome the pull request adds or changes,
  `bad` for a refusal or failure, `good` for the one that works, `muted`
  for one that stays as it was.
- The reader can answer each test with Yes or No. Read the condition
  alone as a question. Use the thing's name in place of "it" or "that"
  where the meaning depends on an earlier row. Prefer one direct test
  over a double negative. Include any units that decide the answer.
- Keep the rows easy to compare. Use the same phrasing for similar
  conditions, including the exact boundary (at least, more than, before).
  The page groups consecutive identical outcomes. Give equivalent
  results the same words and keep each test separate. Keep a distinct
  note when two results share a label but differ in effect.
  Leave notes null unless they explain something the row would omit.
- Every yes must settle the question in the title. "Continue", "Try the
  next check" and "Fall back to another test" cannot be answers if the
  later rows go on to describe those checks. Omit the intermediate row.
  For example, for "Who sets the timeout", a saved choice wins. When it
  is missing, the code tries the project and then the account. The rows
  are "A saved choice exists" → "User", "The project sets a timeout" →
  "Project", "otherwise" → "Account". A row for "No saved choice" would
  hide both later outcomes. Put a warning that lets work continue in a
  note or the caption.
- State the exact condition that decides each result in `when`. An
  existing resource may still be unreadable. If a lookup has to succeed,
  say "The lookup succeeds", with the result it returned. Putting this
  qualification only in a note makes the visible choice misleading.
- Check every way to reach a fallback, including invalid input and
  inconclusive checks. A result unknown to one helper may still be
  decided by its caller. If several conditions reach the same fallback,
  let the earlier rows rule out the conclusive cases. Then state the
  fallback's own test, without narrowing it to just one way in. If a
  lookup can miss, fail or be skipped, and all lead to a second source,
  use "Second source has a value" after the successful lookup row.
  "No file and second source has a value" would lose the other routes.
- End with the case that is left when no condition holds, with `when`
  exactly "otherwise", when the code has one. Never add a fallback
  just to finish the list. Check a case where two conditions apply and
  put the one the code checks first above the other. For each row, find
  one input that reaches it after every earlier answer was no. Cut or
  repair a row that cannot be reached.

Write each condition as it holds, never as a question, and never as a
step: "the review is a draft", not "Check for a draft" or "Is it a
draft?". Conditions and outcomes are fragments with no full stop.
