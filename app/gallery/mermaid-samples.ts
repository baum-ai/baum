/* The mermaid tile's samples, apart from samples.ts so that a browser test
   can read them without Vite (samples.ts imports the reference with ?raw). */
import type { Sample } from "./samples";
import { exactly } from "./text";

const LONG = "NotificationDeliveryCoordinator retries `webhook_signature_verification` after";
const WORDS = "SubscriptionReconciliationWorker";
const SECTION = "sec_sample";
const range = (count: number) => Array.from({ length: count }, (_, at) => at);

/** The examples of a Mermaid reference (the text of
 *  oss/tiles/view/mermaid-reference.md, which the model is given): its code
 *  blocks. */
export function mermaidExamples(reference: string): string[] {
  return reference
    .split("```")
    .filter((_, at) => at % 2 === 1)
    .map((block) => block.replace(/^\n/, "").replace(/\n+$/, ""));
}

/** These chart types use their own colours for labels, series or
 * shapes, so a flowchart alone doesn't exercise their palette. */
const charts = [
  [
    "gantt",
    "Release stages",
    `gantt
  dateFormat YYYY-MM-DD
  section Release
  Prepare :done, a, 2026-06-01, 3d
  Verify :active, b, after a, 3d
  Publish :c, after b, 3d`,
  ],
  [
    "gantt_short",
    "A three-day release",
    `gantt
  dateFormat YYYY-MM-DD
  section Release
  Prepare :done, a, 2026-06-01, 1d
  Verify :active, b, after a, 1d
  Publish :c, after b, 1d`,
  ],
  [
    "packet",
    "Header fields",
    `packet
  0-15: "ID"
  16-31: "Type"
  32-63: "Length"`,
  ],
  [
    "packet_flags",
    "Flags and offsets",
    `packet
  0-31: "Message ID"
  32-63: "Packet number"
  64-95: "Acknowledgement"
  96-99: "Offset"
  100-103: "Reserved"
  104: "C"
  105: "E"
  106: "U"
  107: "A"
  108: "P"
  109: "R"
  110: "S"
  111: "F"
  112-127: "Window"`,
  ],
  [
    "pie",
    "Where time goes",
    `pie
  "Read" : 35
  "Check" : 40
  "Comment" : 25`,
  ],
  [
    "git",
    "Merge the draft",
    `gitGraph
  commit id: "First"
  branch draft
  commit id: "Change"
  checkout main
  merge draft`,
  ],
  [
    "mindmap",
    "Review actions",
    `mindmap
  root((Review))
    Draft
      Save
    Ready
      Share`,
  ],
  [
    "c4",
    "Who uses the reader",
    `C4Context
  Person(user, "User", "Opens a review")
  System(reader, "Reader", "Shows drafts")
  Rel(user, reader, "Reads")`,
  ],
  [
    "sankey",
    "Where the work goes",
    `sankey-beta

Draft,Check,4
Draft,Read,5
Check,Merge,2
Read,Merge,1`,
  ],
  [
    "xy",
    "Reviews per day",
    `xychart-beta
  x-axis [Mon, Tue, Wed, Thu]
  y-axis "Submissions" 0 --> 10
  bar [1,5,8,4]
  line [1,4,6,3]`,
  ],
  [
    "radar",
    "Work per phase",
    `radar-beta
  axis a["Setup"], b["Testing"], c["Writing"]
  curve p["Alpha"]{1, 4, 2}
  curve q["Beta"]{2, 2, 1}`,
  ],
] as const;

/** The mermaid samples: the hand-written ones and each example of the
 *  reference, which the gallery and the browser test (e2e/mermaid-tiles)
 *  draw, so the reference shows only what draws. */
export function mermaidSamples(reference: string): Sample[] {
  const examples = mermaidExamples(reference).map(
    (mermaid, at): Sample => ({
      id: `dg_mermaid_reference_${at + 1}`,
      type: "mermaid",
      title: `Reference example ${at + 1}`,
      placement: SECTION,
      data: { source: [], mermaid },
      expect: "valid",
    }),
  );
  return [
    mermaidMinimal,
    mermaidChecks,
    mermaidState,
    mermaidMaximal,
    mermaidBroken,
    mermaidInvalid,
    ...charts.map(
      ([name, title, mermaid]): Sample => ({
        id: `dg_mermaid_${name}`,
        type: "mermaid",
        title,
        placement: SECTION,
        data: { source: [], mermaid },
        expect: "valid",
      }),
    ),
    ...examples,
  ];
}

const mermaidMinimal: Sample = {
  id: "dg_mermaid_min",
  type: "mermaid",
  title: "A",
  placement: SECTION,
  data: { source: [], mermaid: "flowchart LR\n  a --> b" },
  expect: "valid",
};

const mermaidChecks: Sample = {
  id: "dg_mermaid_checks",
  type: "mermaid",
  title: "How a tile is checked",
  placement: SECTION,
  data: {
    caption: "The daemon checks the data; the app draws the diagram before the tile is kept.",
    source: [],
    mermaid: [
      "---",
      "config:",
      "  layout: grid",
      "---",
      "flowchart TB",
      '  agent["Tile agent"]@{ row: 1, column: 1 } -->|"writes the data"| daemon["Daemon check"]@{ row: 1, column: 2 }',
      '  daemon -->|"Mermaid source"| app["App check window"]:::new@{ row: 1, column: 3 }',
      '  app -->|"drew"| kept(["Tile kept"]):::good@{ row: 2, column: 3 }',
      '  app -->|"failed"| back["Problem sent back"]:::bad@{ row: 2, column: 2 }',
      "  back --> agent",
      '  closed["App closed"]:::muted@{ row: 2, column: 1 }',
      '  closed -.->|"check skipped"| daemon',
    ].join("\n"),
  },
  expect: "valid",
};

const mermaidState: Sample = {
  id: "dg_mermaid_state",
  type: "mermaid",
  title: "A review job's states",
  placement: SECTION,
  data: {
    source: [],
    mermaid: [
      "stateDiagram-v2",
      "  [*] --> Queued",
      "  Queued --> Running: a worker claims it",
      "  Running --> Stored: the review is written",
      "  Running --> Failed: the agent gives up",
      "  Failed --> Queued: retried after a wait",
      "  Stored --> [*]",
      "  class Failed bad",
      "  class Stored good",
    ].join("\n"),
  },
  expect: "valid",
};

const mermaidBroken: Sample = {
  id: "dg_mermaid_broken",
  type: "mermaid",
  title: "Mermaid that doesn't parse",
  placement: SECTION,
  // The page's own check passes it (it reads no Mermaid); drawing fails, and
  // the tile shows the error and the source.
  data: { source: [], mermaid: "flowchart TB\n  a --> \n  b -->> c[" },
  expect: "valid",
};

const mermaidInvalid: Sample = {
  id: "dg_mermaid_invalid",
  type: "mermaid",
  title: "No diagram",
  placement: SECTION,
  data: { source: [], mermaid: "  " },
  expect: "invalid",
};

const mermaidMaximal: Sample = {
  id: "dg_mermaid_max",
  type: "mermaid",
  title: exactly(80, WORDS),
  placement: SECTION,
  data: {
    caption: exactly(300, LONG),
    source: [],
    // 160 lines, the most the host takes, within its 6000 characters: a
    // grid of 10 by 10 boxes, each row's first six chained, and the first
    // column's first six.
    mermaid: [
      "---",
      "config:",
      "  layout: grid",
      "---",
      "flowchart TB",
      ...range(10).flatMap((row) =>
        range(10).map(
          (column) =>
            `  r${row}c${column}["Step ${row}.${column}"]@{ row: ${row + 1}, column: ${column + 1} }`,
        ),
      ),
      ...range(10).flatMap((row) => range(5).map((at) => `  r${row}c${at} --> r${row}c${at + 1}`)),
      ...range(5).map((row) => `  r${row}c0 --> r${row + 1}c0`),
    ].join("\n"),
  },
  expect: "valid",
};
