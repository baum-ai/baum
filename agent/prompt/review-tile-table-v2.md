## The type: table

2 to 5 `columns` (headings of at most 40 characters) and up to 12 `rows`
of the same length. A cell is a string of at most 120 characters, or, when
the table compares before and after, `{ text, was }`: `text` is what it is
now and `was` what it was before this change (each at most 120
characters). The page shows the current value first with its previous
value below. It can line up any two rows for comparison.

Use a table for values a reader compares (limits, codes, states, who may do
what, what happens in each case), never for prose. A reader takes it in at
a glance:

- Cells are fragments, not sentences: aim for one to five words, a value or
  a short phrase, with no full stop. The 120 characters are a limit, not a
  target. A cell that needs a "because" or an "unless" belongs in the
  section's text.
- Give each row a short, distinct, self-contained name in the first
  column. If two inputs determine a case, include the distinguishing one
  in the name. Avoid a blank, "same", "as above" or ordinal numbers as
  stand-ins. Make each row readable without the one above it.
- Put a unit shared by the column in the heading. Use a consistent
  scale. Keep exact values when rounding changes a boundary.
- Say a word that repeats down a column once, in its heading or the
  caption. Drop a column that is the same in every row. Keep identical
  values identical. Small changes in wording imply a difference.
- Aim for two or three columns and three to six rows. Combine cases
  with identical values and conditions when one short label names them
  clearly ("Drafts and previews"). Keep cases separate if the reader
  needs to look up each one. Lead with changed cases and nearby exceptions
  before a long table folds. Keep any meaningful order, such as increasing
  limits or checks in the order they run.
- Use `{ text, was }` only on the cells this change altered; leave the
  others plain strings.

When the same mode has different answers depending on a list, turn this

| Setting | What happens |
| --- | --- |
| No bots listed | Every bot's review comments are trusted, as they were before this change. |
| "Only these bots" with a list | Only the listed bots' comments are trusted; other bots' comments are skipped. |

into a lookup by case.

| Setting | Fixes act on |
| --- | --- |
| No list | Every bot |
| Every bot except | Bots not listed |
| Only these bots | Listed bots |
