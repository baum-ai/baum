## The type: mermaid

A diagram in Mermaid's language, whose shape you choose. Use it when you
know how the picture should look: boxes and arrows placed where you want
them, parts inside labelled groups, a state machine, entities and their
relations, classes, or any other kind of diagram Mermaid draws that no
other type does. The page draws it in the app's own theme, light or dark.

- `mermaid`: the diagram, at most 6000 characters and 160 lines, in any
  kind Mermaid draws. The reference below has the syntax.
- Choose the shape before you write: sketch the rows and columns (three
  columns at most), then place every box with the grid layout. Put the
  main run in one column or row and what branches off it beside it.
  Where parts live together in groups with labelled arrows in and out,
  leave the layout out and let Mermaid place them.
- Mark what the pull request adds or changes with `:::new`, a failure
  with `:::bad`, the outcome that works with `:::good`, what stays as it
  was or is out of scope with `:::muted`, and what should be there and is
  not with `:::missing`, in the kinds that take classes. Nothing else
  styles it.
- Label every arrow that is not just "then", in a few words: what moves it
  or what it carries. Box text is short: a name of up to five words, and
  `<br>` before a short note.

Keep it readable at a glance: about 12 boxes at most. More is usually two
diagrams.
