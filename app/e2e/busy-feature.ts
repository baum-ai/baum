import type { Page, Route } from "@playwright/test";

/** The feature `mockBusyFeature` serves. */
export const BUSY = "busy-feature";

const KEYS: [category: string, summary: string][] = [
  [
    "architecture",
    "Keep the sync queue in the local store and let one worker drain it, so a crash never loses a queued change",
  ],
  ["data_model", "Give every synced row a version and compare versions instead of timestamps"],
  ["behavior", "Retry a failed upload with backoff for a day, then leave it out and say so"],
  [
    "interface",
    "Show sync as one line in the sidebar rather than a page of its own, with the count of changes still waiting",
  ],
  ["scope", "Leave attachments out of the first version"],
  [
    "data_model",
    "Store deletions as tombstones for 30 days so a computer that was offline learns about them",
  ],
  ["dependency", "Use the standard library's HTTP client instead of adding a sync framework"],
  [
    "architecture",
    "Encrypt each batch on the computer with the workspace key, so the server only ever stores what it cannot read",
  ],
  ["behavior", "Let the newest edit win and keep the older one in the history"],
  ["testing", "Test the merge rules with generated histories from three computers"],
  ["implementation", "Read changes from SQLite's `update_hook` rather than polling the tables"],
  ["interface", "Name the computer a change came from beside its time"],
  [
    "behavior",
    "Pause sync on a metered connection unless the person turned it on for that network by hand",
  ],
];
const PULLS = [
  "Queue local changes for sync and drain them with one worker",
  "Version every synced row and merge by version instead of by the time it was written",
  "Encrypt batches with the workspace key",
  "Say how many changes wait in the sidebar, and open the list of them from there",
  "Keep tombstones for 30 days",
  "Retry failed uploads with backoff, then leave them out and report them in Diagnostics",
  "Pause sync on metered connections",
  "Name the computer each change came from",
  "Generate histories from three computers to test the merge rules against each other",
  "Pair a new computer with a short code",
  "Read changes from the update hook",
  "Turn sync on for one workspace",
];
const OTHERS: [category: string, summary: string][] = [
  ["implementation", "Cap a batch at 500 rows"],
  ["testing", "Run the merge tests with a fixed seed in CI"],
  ["process", "Ship the server part a week before the app"],
];

/** One feature as a busy repository has them, served in place of the fixture
 *  daemon's: 25 key decisions, 15 others, 12 pull requests and two sessions
 *  without one. `reads` collects the ids of the decisions whose detail the
 *  page asked for. */
export async function mockBusyFeature(page: Page) {
  const at = (hour: number) => new Date(Date.UTC(2026, 10, 2, 8 + hour)).toISOString();
  const people = [
    ["ada@example.com", "Ada Lovelace"],
    ["grace@example.com", "Grace Hopper"],
    ["alan@example.com", "Alan Turing"],
  ].map(([email, name]) => ({ email, name, login: null, avatar_url: null }));
  const decision = (index: number, key: boolean) => {
    const from = key ? KEYS : OTHERS;
    const [category, summary] = from[index % from.length]!;
    const again = Math.floor(index / from.length);
    return {
      id: `busy-${key ? "key" : "other"}-${index + 1}`,
      session_id: `claude-code:busy-${index % 6}`,
      turn: (index % 4) + 1,
      decided_at: at(index * 9 + (key ? 0 : 4)),
      who: index % 3 ? "human" : "agent_proposed_human_approved",
      person: people[index % people.length]!,
      vendor: "claude-code",
      category,
      summary: again ? `${summary} (part ${again + 1})` : summary,
      rationale: key ? "It keeps working offline, and the server has nothing to leak." : null,
      superseded: false,
      file_count: 2,
      key,
    };
  };
  const decisions = [
    ...Array.from({ length: 25 }, (_, index) => decision(index, true)),
    ...Array.from({ length: 15 }, (_, index) => decision(index, false)),
  ];
  const groups = PULLS.length + 2;
  const inGroup = (group: number) => decisions.filter((_, index) => index % groups === group);
  const summary = {
    id: BUSY,
    repository: { id: "acme/demo", full_name: "acme/demo" },
    title: "Sync a workspace across computers",
    description:
      "Keeps a person's workspace the same on every computer they use, encrypted before it leaves each one.",
    status: "in_progress",
    first_activity_at: at(0),
    last_activity_at: at(240),
    summary_pending: false,
    people,
    pull_request_count: PULLS.length,
    session_count: 8,
    decision_count: decisions.length,
    key_decisions: [],
  };
  const folders = [
    "internal/sync",
    "internal/store",
    "app/src/sync",
    "internal/crypto",
    "cmd/sync",
  ];
  const detail = {
    feature: {
      ...summary,
      digest:
        "Changes are queued in the local store, encrypted in batches and merged by version on the other computers. The sidebar says how many are waiting.",
      issues: [
        ["DEMO-41", "Sync a workspace between two computers", "In Progress"],
        ["DEMO-44", "Show what is still waiting to sync", "Todo"],
      ].map(([key, title, state]) => ({
        key,
        title,
        state,
        named: true,
        url: `https://linear.app/acme/issue/${key}`,
      })),
    },
    pull_requests: PULLS.map((title, index) => ({
      number: 240 - index * 7,
      title,
      state: index < 2 ? "open" : "closed",
      draft: index === 0,
      merged: index >= 2,
      review_state: index % 3 === 2 ? "none" : "current",
      opened_at: at(230 - index * 18),
      merged_at: index >= 2 ? at(240 - index * 18) : null,
      summary: `${title}.`,
      decisions: inGroup(index),
    })),
    sessions: [0, 1].map((index) => ({
      id: `claude-code:busy-session-${index}`,
      person: people[index]!,
      vendor: "claude-code",
      branch: ["sync-spike", "pairing-notes"][index]!,
      started_at: at(index * 40),
      ended_at: null,
      decisions: inGroup(PULLS.length + index),
    })),
    footprint: {
      weight: 15,
      file_count: 15,
      folders: folders.map((path, index) => ({ path, files: 3, weight: 5 - index })),
      files: folders.flatMap((path, index) =>
        ["queue.go", "merge.go", "merge_test.go"].map((file) => ({
          path: `${path}/${file}`,
          weight: (5 - index) / 3,
          pull_requests: [240],
        })),
      ),
    },
    related: [
      { id: "feature-local", title: "Local decision log", shared_weight: 3, shared_files: 4 },
    ],
  };
  const reads: string[] = [];
  await page.route(`**/api/timeline/features/${BUSY}`, (route: Route) =>
    route.fulfill({ json: detail }),
  );
  await page.route("**/api/timeline/decisions/busy-*", (route: Route) => {
    const id = new URL(route.request().url()).pathname.split("/").at(-1)!;
    const found = decisions.find((each) => each.id === id);
    if (!found) return route.fulfill({ status: 404, json: { message: "no such decision" } });
    reads.push(id);
    return route.fulfill({
      json: {
        session: {
          id: found.session_id,
          person: found.person,
          vendor: found.vendor,
          branch: "sync",
          started_at: at(0),
          ended_at: null,
        },
        decisions: [
          {
            ...found,
            turns: [found.turn],
            rejected_alternative: "Ask the server for everything again each time the app opens",
            files: ["internal/sync/queue.go", "internal/store/changes.go"],
          },
        ],
        turns: [
          {
            ordinal: found.turn,
            triggered_at: found.decided_at,
            text: "Make sure nothing is lost when the laptop goes to sleep halfway through.",
          },
        ],
        prompts_withheld: false,
        pull_requests: [],
      },
    });
  });
  return { reads, summary };
}
