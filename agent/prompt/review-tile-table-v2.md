## The type: table

2 to 5 `columns` (headings of at most 40 characters) and up to 12 `rows`
of the same length. A cell is a string of at most 120 characters, or, when
the table compares before and after, `{ text, was }`: `text` is what it is
now and `was` what it was before this change (each at most 120
characters); the page shows `was` struck through beside it.

Use a table for values a reader compares (limits, codes, states, who may do
what, what happens in each case), never for prose. A reader takes it in at
a glance:

- Cells are fragments, not sentences: aim for one to five words, a value or
  a short phrase, with no full stop. The 120 characters are a limit, not a
  target. A cell that needs a "because" or an "unless" belongs in the
  section's text.
- The first column names the case in a word or two; the other columns hold
  only what differs between rows.
- Say a word that repeats down a column once, in its heading or the
  caption. Drop a column that is the same in every row.
- Prefer 2 or 3 columns and the fewest rows that show the contrast; most
  tables need 3 to 6. The page folds a table after 8 rows, so put the rows
  that matter most first.
- Use `{ text, was }` only on the cells this change altered; leave the
  others plain strings.

For example, not this:

| Setting | What happens |
| --- | --- |
| No bots listed | Every bot's review comments are trusted, as they were before this change. |
| "Only these bots" with a list | Only the listed bots' comments are trusted; other bots' comments are skipped. |

but this:

| Bots listed | Mode | Fixes act on |
| --- | --- | --- |
| None | Either | Every bot |
| Some | Every bot except | Bots not listed |
| Some | Only these bots | Listed bots |
