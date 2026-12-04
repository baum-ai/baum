## The type: graph

Boxes joined by labelled arrows. Use it for what a line of steps cannot
show: the states something moves between and what moves it, several
sources that feed one result, one job that starts several, a loop.

- `nodes`: 2 to 10 boxes. A box has a `title` (at most 40 characters,
  ideally under 25), a `note` (at most 60, or null: one short clause) and a
  `tone`. All the boxes are one kind of thing: states ("Stopped", "Made
  again"), or parts ("Build once", "Checks job"), or sources and what they
  become. Mark with `new` the boxes the pull request adds or changes.
- `edges`: 1 to 14 arrows. An arrow goes `from` one box `to` another (both
  index `nodes`, from 0) and has a `label` (at most 32 characters, or
  null), a `tone` and `dashed`. Every box has at least one arrow.
  - Label an arrow with what makes it happen or what it carries: the
    trigger between two states ("after 22 to 26 h", "refused again"), what
    passes between two parts ("one tar"), or the order of several arrows
    into one box ("1st", "2nd"). An arrow that only means "then" needs no
    label.
  - An arrow may point back to an earlier box: that is how a retry or a
    loop is drawn. Never write "repeat" or "back to step one" in a box.
  - `dashed`: true for an arrow beside the main run (runs in parallel,
    nothing waits on it, happens only on failure); else null.
  - `tone`: `new` for an arrow the pull request adds, `bad` for a failure,
    `good` for the outcome that works; null otherwise.

The page lays the boxes out in layers from the arrows, so write the boxes
in the order a reader would meet them. Keep it small: a graph of more than
seven boxes is usually two diagrams.
