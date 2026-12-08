## Mermaid reference

The page draws Mermaid 12.4. Every example below draws there as written.

### Placing boxes: the grid layout

Frontmatter turns it on. In a flowchart, place a node with `@{ }` after
its label, shape and class: `id["Label"]:::new@{ row: 1, column: 2 }`.

```
---
config:
  layout: grid
---
flowchart TB
  pr["Pull request opened"]@{ row: 1, column: 1 }
  checks["Checks run"]@{ row: 2, column: 1 }
  fix["Fix agent"]:::new@{ row: 2, column: 2 }
  commit["Commit pushed"]:::new@{ row: 1, column: 2 }
  merge(["Merged"]):::good@{ row: 3, column: 1 }
  pr --> checks
  checks -->|fail| fix
  fix --> commit
  commit --> checks
  checks -->|pass| merge
```

- Rows run down and columns across. Numbers name tracks, not distances:
  rows 1, 2 and 5 sit next to each other. The direction (`TB`, `LR`)
  does not turn the grid.
- A row alone (`@{ row: 2 }`) takes that row's first free column; a node
  with neither takes the first free cell, row by row.
- Every column is as wide as its widest box, and the tile is about 700
  pixels wide: keep to three columns. A wider diagram is shrunk a little,
  then scrolls.
- Arrows are routed round boxes and groups with square corners. Two
  arrows each way between the same two boxes crowd their labels: close
  the loop through a third box, as above.
- A group (`subgraph`) is a cell too, and so is every node of a kind that
  has no `@{ }`: place them by id under `grid.placements`. A group's own
  nodes are placed inside it, from row 1 and column 1 again. Point an
  arrow from the group itself: one from a node inside it is routed round
  the group, its label far off.

```
---
config:
  layout: grid
  grid:
    placements:
      app: { row: 1, column: 1 }
      page: { row: 1, column: 1 }
      panel: { row: 1, column: 2 }
      daemon: { row: 2, column: 1 }
---
flowchart TB
  subgraph app["Desktop app"]
    page["Review page"]
    panel["Session panel"]:::new
  end
  daemon[("Daemon")]
  app -->|"reads and asks"| daemon
```

- `grid` also takes `rowGap` and `columnGap` (pixels, 50 by default).
- Grid placement works for flowcharts, state, class and entity
  relationship diagrams. Without `layout`, Mermaid places everything
  itself (the ELK layout), which suits groups with labelled arrows in and
  out:

```
flowchart LR
  subgraph app["Desktop app"]
    page["Review page"]
    panel["Session panel"]:::new
  end
  daemon[("Daemon")]
  page -->|reads| daemon
  panel -->|asks| daemon
```

### Flowcharts

- Header: `flowchart TB` (also `TD`, `BT`, `LR`, `RL`).
- Node ids are single words. Labels go in the shape's brackets; quote any
  label with punctuation or a keyword: `a["Retry (once)"]`. `<br>` breaks a
  line. `#quot;` is a double quote.
- Shapes: `a["box"]`, `a("rounded")`, `a(["pill"])`, `a[("database")]`,
  `a(("circle"))`, `a{"decision"}`, `a{{"hexagon"}}`, `a[["subroutine"]]`,
  `a[/"input"/]`. Or by name: `a@{ shape: doc, label: "Report" }`, which
  takes `row` and `column` too.
- Arrows: `a --> b`, labelled `a -->|text| b` or `a -- text --> b`; dotted
  `a -.-> b`; thick `a ==> b`; no head `a --- b`; both ways `a <--> b`;
  ends `a --x b`, `a --o b`.
- Chain and fan: `a --> b --> c`, `a --> b & c`, `a & b --> c`.
- Groups: `subgraph id["Title"]` … `end`. An arrow may point at a group.
- Classes: `a:::new`, or `class a,b new` on its own line.

### State diagrams

```
---
config:
  layout: grid
  grid:
    placements:
      Queued: { row: 1, column: 1 }
      Running: { row: 1, column: 2 }
      Done: { row: 1, column: 3 }
      Hung: { row: 2, column: 2 }
---
stateDiagram-v2
  Queued --> Running: claimed
  Running --> Done: reported
  Running --> Hung: silent 10 s
  Hung --> Queued: retried
  class Done good
  class Hung bad
```

- `[*]` starts and ends; `state "Long name" as s1` names a state.
- Groups: `state Running { … }`, with `--` alone on a line splitting it
  into parallel parts. A choice: `state pick <<choice>>`, before any
  arrow uses it; also `<<fork>>` and `<<join>>`.
- Classes: `class s1, s2 bad` or `s1:::bad`, never on `[*]`.

### Class and entity relationship diagrams

```
classDiagram
  class Checker {
    +Submit(job) Result
    -queue []Job
  }
  class Job:::new
  Checker "1" --> "*" Job : runs
  Job <|-- MermaidJob
```

Relations: `<|--` inherits, `*--` composition, `o--` aggregation, `-->`
association, `..>` depends, `..|>` realises. Classes: `class Job:::new`
or `cssClass "A,B" new`.

```
erDiagram
  REVIEW ||--o{ TILE : has
  TILE }o--|| HUNK : cites
  TILE:::new {
    string id PK
    string type
  }
```

Cardinality: `||` one, `o|` zero or one, `o{` zero or more, `|{` one or
more; `--` identifying, `..` not. Classes: `TILE:::new` or
`class TILE,HUNK new`.

### Other kinds

Every kind starts with its keyword: `sequenceDiagram`, `journey`,
`gantt`, `pie`, `quadrantChart`, `requirementDiagram`, `gitGraph`,
`C4Context`, `mindmap`, `timeline`, `sankey-beta`, `xychart-beta`,
`block-beta`, `packet`, `kanban`, `architecture-beta`, `radar-beta`,
`treemap-beta`. They take no classes: `:::` in them does not parse.

### What breaks a diagram

- A lowercase `end` as a label or id in a flowchart or sequence: write
  `End` or quote it.
- An id starting with `o` or `x` straight after an arrow: `a---ops` reads
  as a circle end. Put a space before it.
- Unquoted punctuation in a label: `(`, `)`, `[`, `{`, `:`, `;`, `#`,
  `|`. Quote the label.
- A `%%` comment holding `{` or `}`, and a comment after a statement on
  the same line: keep comments on lines of their own.
- `@{ }` keys need a colon and numbers unquoted: `@{ row: 1, column: 2 }`.
- A class on a kind that takes none (any but flowcharts, state, class and
  entity relationship diagrams).

### The app's rules

- Mark nodes only with the classes `new` (what the pull request adds or
  changes), `good`, `bad`, `muted` (context, less important) and
  `missing` (should be there and is not). The app gives every diagram its
  colours and font, in light and dark.
- The host takes out a theme, `%%{init}%%`, `classDef`, `style`,
  `linkStyle`, `click` and frontmatter other than a `title` and
  `config.layout` and `config.grid`.
- At most 6000 characters and 160 lines.
