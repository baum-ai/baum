## The type: graph

Boxes joined by labelled arrows. Use it for what a line of steps cannot
show: the states something moves between and what moves it, several
sources that feed one result, one job that starts several, a loop.

Begin with the branch, join or loop that matters. Keep each source and
outcome distinct. Combine consecutive steps that have the same effect
on the decision. Aim for three to five boxes on the overview. A box
that just passes a value along can often become an arrow label.
The initial drawing shows the titles and arrow labels. A reader selects
a node for its note, incoming and outgoing connections. Use distinct
titles. Include the deciding conditions on the arrows themselves.
Read the labels in order along each route. Never lead into a branch
with a condition that excludes one of its outcomes, such as an arrow
marked "signed in" leading to a check with a "signed out" branch.
Check that a split into alternatives cannot be read as parallel work.

For a retry, walk the loop twice and then through the final attempt.
Put the return arrow back where work actually resumes. Give the
retry condition, total attempts (including the first), and final
outcome. If the input or delay changes, show how and in what order.
Check any cap or floor before naming the new value. Keep the initial
setup outside the loop if it runs once. Check what the caller does
on exhaustion. Does it keep a partial result, drop it or surface an
error?

- `nodes`: 2 to 10 boxes. A box has a `title` (at most 40 characters,
  ideally under 25), a `note` (at most 60, or null: one short clause) and a
  `tone`. All the boxes are one kind of thing: states ("Stopped", "Made
  again"), or parts ("Build once", "Checks job"), or sources and what they
  become. Mark with `new` the boxes the pull request adds or changes.
  Leave the note empty when the title and arrows explain the box.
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
