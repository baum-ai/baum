import { DEFAULT_INBOX, mockStateFetch } from "./ui-state-test-helper";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { beforeEach, afterEach, expect, it, vi } from "vitest";
import { inboxGroups } from "./inbox";
import { App } from "./app";
import { ReviewSettingsForm } from "./desktop/reviews";
import { useLocation } from "./location";
import { appBase, cost, filtered, jobModel, type Entry, type Clone, type Job } from "./api";
import { openExternal } from "./outside-links";
import { forgetLastRows } from "./shortcuts";

vi.mock("./outside-links", async (original) => ({
  ...(await original<typeof import("./outside-links")>()),
  openExternal: vi.fn(),
}));
const entry = (number: number, status = "no_review", historical = false): Entry => ({
  pull_request: {
    repository: "acme/demo",
    number,
    title: `Change ${number}`,
    url: `https://github.com/acme/demo/pull/${number}`,
    head_sha: "head",
    state: "OPEN",
    draft: false,
    fork: false,
    authored_by_me: number === 2,
    review_requested_from_me: number === 1,
    author_has_write: true,
    team_membership_known: true,
    review: "",
    checks: "",
    merge: "",
    unresolved: null,
    unresolved_capped: false,
  },
  clone_id: "clone",
  status,
  version_count: status === "no_review" ? 0 : 1,
  latest: null,
  risk_score: { score: 5, status: "assessed" },
  historical,
  stale: false,
  review: "",
  checks: "",
  merge: "",
  unresolved: null,
  unresolved_capped: false,
  review_minutes: null,
});
let root: Root;
let node: HTMLDivElement;
let fail = false;
let entries: Entry[] = [];
let jobs: Partial<Job>[] = [];
let streams: string[] = [];
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  // Every open pull request; the default Inbox view has its own test.
  history.replaceState(null, "", "/s/test-ns/?page=pulls&filter=all");
  localStorage.clear();
  fail = false;
  entries = [];
  jobs = [];
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  streams = [];
  vi.stubGlobal(
    "EventSource",
    class {
      constructor(url: string) {
        streams.push(url);
      }
      addEventListener() {}
      close() {}
    },
  );
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (path: string) => {
      // As on the server, the session authorizes nothing outside its namespace.
      if (fail || !path.startsWith("/s/test-ns/"))
        return new Response("unauthorized", { status: 401 });
      return Response.json(
        path === "/s/test-ns/api/github-auth"
          ? { state: "disconnected", host: "github.com", saved: false, override: false }
          : path.includes("/s/test-ns/api/index")
            ? { entries, problems: [] }
            : path === "/s/test-ns/api/repos" || path === "/s/test-ns/api/repositories"
              ? []
              : path === "/s/test-ns/api/prs?view=health"
                ? []
                : path === "/s/test-ns/api/jobs"
                  ? { jobs }
                  : {},
      );
    }),
  );
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  forgetLastRows();
});
it("shows a slow inbox response while coalescing refresh events into a follow-up read", async () => {
  const listeners = new Map<string, () => void>();
  vi.stubGlobal(
    "EventSource",
    class {
      addEventListener(name: string, listener: () => void) {
        listeners.set(name, listener);
      }
      close() {}
    },
  );
  const original = vi.mocked(fetch).getMockImplementation()!;
  const responses: ((value: Response) => void)[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((path: string) =>
      path.includes("api/index")
        ? new Promise<Response>((resolve) => responses.push(resolve))
        : original(path),
    ),
  );
  const missing = { ...entry(42), clone_id: undefined, needs_clone: true };
  await act(async () => root.render(<App />));
  expect(responses).toHaveLength(1);
  await act(async () => {
    for (let i = 0; i < 5; i++) listeners.get("index")!();
  });
  expect(responses).toHaveLength(1);
  await act(async () => responses[0]!(Response.json({ entries: [missing], problems: [] })));
  expect(node.textContent).toContain("Change 42");
  expect(node.textContent).toContain("Needs a local clone");
  expect(responses).toHaveLength(2);
  await act(async () => responses[1]!(Response.json({ entries: [], problems: [] })));
  expect(node.textContent).not.toContain("Change 42");
});
it("keeps API, event and navigation URLs under the session namespace", async () => {
  entries = [entry(1)];
  await act(async () => root.render(<App />));
  expect(appBase("/s/abc_-123/")).toBe("/s/abc_-123/");
  expect(appBase("/s/abc/?page=jobs")).toBe("/s/abc/");
  expect(appBase("/")).toBe("/");
  expect(vi.mocked(fetch).mock.calls.map(([url]) => url)).not.toHaveLength(0);
  for (const [url] of vi.mocked(fetch).mock.calls) expect(url).toMatch(/^\/s\/test-ns\/api\//);
  expect(streams).toEqual(["/s/test-ns/api/events"]);
  const hrefs = Array.from(node.querySelectorAll("a"))
    .map((a) => a.getAttribute("href")!)
    .filter((href) => !href.startsWith("https:"));
  expect(hrefs).toContain("/s/test-ns/?page=jobs");
  for (const href of hrefs) expect(href.startsWith("/s/test-ns/")).toBe(true);
  // A sidebar link, by its label: its key hint is part of its text.
  const rail = (label: string) =>
    Array.from(node.querySelectorAll<HTMLAnchorElement>("a.local-rail-link")).find(
      (a) => a.querySelector(".local-rail-label")?.textContent === label,
    )!;
  await act(async () => rail("Jobs").click());
  expect(location.pathname).toBe("/s/test-ns/");
  expect(location.search).toBe("?page=jobs");
  expect(node.textContent).toContain("No jobs yet");
  await act(async () => rail("Pull requests").click());
  await act(async () => {
    [...node.querySelectorAll<HTMLButtonElement>('[aria-label="Show"] button')]
      .find((button) => button.textContent?.startsWith("Closed"))!
      .click();
  });
  expect(location.pathname).toBe("/s/test-ns/");
  expect(location.search).toBe("?page=pulls&filter=history");
});
it("says it is loading, not empty, until the first read of jobs and repositories finishes", async () => {
  const original = vi.mocked(fetch).getMockImplementation()!;
  let release: () => void = () => {};
  let gate = Promise.resolve();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init?: RequestInit) => {
      if (path.endsWith("api/jobs")) await gate;
      return original(path, init);
    }),
  );
  for (const [page, loading, empty] of [
    ["jobs", "Loading jobs…", "No jobs yet"],
    ["repositories", "Loading repositories…", "No repositories yet"],
  ]) {
    gate = new Promise<void>((resolve) => (release = resolve));
    history.replaceState(null, "", `/s/test-ns/?page=${page}`);
    await act(async () => root.render(<App />));
    expect(node.textContent).toContain(loading);
    expect(node.textContent).not.toContain(empty);
    await act(async () => release());
    expect(node.textContent).toContain(empty);
    expect(node.textContent).not.toContain(loading);
    await act(async () => root.unmount());
    root = createRoot(node);
  }
});
/** Makes the daemon refuse the reads whose path ends as one of `paths`, until
 *  `heal` is called. */
function refuse(...paths: string[]) {
  const original = vi.mocked(fetch).getMockImplementation()!;
  let broken = true;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init?: RequestInit) =>
      broken && paths.some((p) => path.includes(p))
        ? Response.json({ message: "The daemon is not answering." }, { status: 500 })
        : original(path, init),
    ),
  );
  return () => {
    broken = false;
  };
}
const retryButtons = () =>
  [...node.querySelectorAll("button")].filter((b) => b.textContent === "Retry");

it.each([
  ["jobs", "Couldn't load jobs", ["No jobs yet", "Loading jobs"]],
  ["repositories", "Couldn't load repositories", ["No repositories yet", "Loading repositories"]],
  ["inbox", "Couldn't load your inbox", ["Loading your inbox", "Inbox zero", "Nothing is waiting"]],
  ["pulls", "Couldn't load pull requests", ["No pull requests here", "Loading local inbox"]],
])(
  "says the %s page could not be read, once, instead of looking empty or loading",
  async (page, title, misleading) => {
    const heal = refuse("api/jobs");
    history.replaceState(null, "", `/s/test-ns/?page=${page}`);
    await act(async () => root.render(<App />));
    expect(node.textContent).toContain(title);
    expect(node.textContent).toContain("The daemon is not answering.");
    for (const text of misleading) expect(node.textContent).not.toContain(text);
    // One way to try again: the page's, not the banner's as well.
    expect(retryButtons()).toHaveLength(1);
    heal();
    await act(async () => retryButtons()[0]!.click());
    expect(node.textContent).not.toContain(title);
    expect(node.textContent).not.toContain("The daemon is not answering.");
  },
);

it("says the repositories could not be read when only their read fails, with Retry", async () => {
  const heal = refuse("api/repositories");
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Couldn't load repositories");
  expect(node.textContent).not.toContain("No repositories yet");
  expect(retryButtons()).toHaveLength(1);
  heal();
  await act(async () => retryButtons()[0]!.click());
  expect(node.textContent).not.toContain("Couldn't load repositories");
});

it("names the page in the window title", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=jobs");
  await act(async () => root.render(<App />));
  expect(document.title).toBe("Jobs · baum");
});

it("does not call a review group missing when the groups could not be read", async () => {
  const heal = refuse("api/groups");
  history.replaceState(null, "", "/s/test-ns/?page=pulls&group=g1");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Couldn't load the review group");
  expect(node.textContent).not.toContain("no longer exists");
  expect(retryButtons()).toHaveLength(1);
  heal();
  await act(async () => retryButtons()[0]!.click());
  expect(node.textContent).toContain("no longer exists");
});

it("reads again on Retry when a read under way never answers", async () => {
  const listeners = new Map<string, () => void>();
  vi.stubGlobal(
    "EventSource",
    class {
      addEventListener(name: string, listener: () => void) {
        listeners.set(name, listener);
      }
      close() {}
    },
  );
  const heal = refuse("api/groups");
  history.replaceState(null, "", "/s/test-ns/?page=pulls&group=g1");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Couldn't load the review group");
  heal();
  // The next read of the inbox hangs, and the read it is part of with it.
  const original = vi.mocked(fetch).getMockImplementation()!;
  let hang = true;
  vi.stubGlobal(
    "fetch",
    vi.fn((path: string, init?: RequestInit) => {
      if (hang && path.endsWith("api/inbox")) {
        hang = false;
        return new Promise<Response>(() => {});
      }
      return original(path, init);
    }),
  );
  await act(async () => listeners.get("index")!());
  expect(node.textContent).toContain("Couldn't load the review group");
  await act(async () => retryButtons()[0]!.click());
  expect(node.textContent).toContain("no longer exists");
});

it("says the sessions could not be read instead of listing none", async () => {
  const heal = refuse("api/live-sessions");
  history.replaceState(null, "", "/s/test-ns/?page=sessions");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Couldn't load sessions");
  expect(retryButtons()).toHaveLength(1);
  heal();
  await act(async () => retryButtons()[0]!.click());
  expect(node.textContent).not.toContain("Couldn't load sessions");
});

it("keeps the sessions and says so when a later read of them fails", async () => {
  const listeners = new Map<string, () => void>();
  vi.stubGlobal(
    "EventSource",
    class {
      addEventListener(name: string, listener: () => void) {
        listeners.set(name, listener);
      }
      close() {}
    },
  );
  history.replaceState(null, "", "/s/test-ns/?page=sessions");
  await act(async () => root.render(<App />));
  expect(node.textContent).not.toContain("Couldn't");
  const heal = refuse("api/live-sessions");
  await act(async () => listeners.get("live")!());
  expect(node.textContent).toContain("Couldn't read the sessions again");
  expect(node.textContent).not.toContain("Couldn't load sessions");
  heal();
  await act(async () => retryButtons()[0]!.click());
  expect(node.textContent).not.toContain("Couldn't read the sessions again");
});

it("keeps what a page read when a later read fails", async () => {
  const listeners = new Map<string, () => void>();
  vi.stubGlobal(
    "EventSource",
    class {
      addEventListener(name: string, listener: () => void) {
        listeners.set(name, listener);
      }
      close() {}
    },
  );
  entries = [entry(1)];
  history.replaceState(null, "", "/s/test-ns/?page=pulls&filter=all");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Change 1");
  refuse("api/jobs");
  await act(async () => listeners.get("index")!());
  expect(node.textContent).toContain("Change 1");
  expect(node.textContent).toContain("The daemon is not answering.");
  expect(node.textContent).not.toContain("Couldn't load");
});
it("keeps saying a read failed when a read of other parts queued behind it succeeds", async () => {
  const listeners = new Map<string, () => void>();
  vi.stubGlobal(
    "EventSource",
    class {
      addEventListener(name: string, listener: () => void) {
        listeners.set(name, listener);
      }
      close() {}
    },
  );
  history.replaceState(null, "", "/s/test-ns/?page=jobs");
  await act(async () => root.render(<App />));
  expect(node.textContent).not.toContain("The daemon is not answering.");
  // The jobs read fails only once a read of other parts has queued behind it.
  const original = vi.mocked(fetch).getMockImplementation()!;
  let release: () => void = () => {};
  const gate = new Promise<void>((resolve) => (release = resolve));
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init?: RequestInit) => {
      if (!path.endsWith("api/jobs")) return original(path, init);
      await gate;
      return Response.json({ message: "The daemon is not answering." }, { status: 500 });
    }),
  );
  await act(async () => listeners.get("index")!());
  await act(async () => listeners.get("automatic")!());
  await act(async () => release());
  expect(node.textContent).toContain("The daemon is not answering.");
  expect(node.textContent).not.toContain("Couldn't load jobs");
});
it("shows actionable launch authorization failure", async () => {
  fail = true;
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Open this page from the baum desktop app");
  expect(node.textContent).not.toContain("Generate reviews");
});
it("puts a dot before each title for how its saved review stands, explained in a note", async () => {
  entries = [
    entry(1, "outdated"),
    { ...entry(2, "failed"), failure_reason: "interrupted" },
    entry(3, "current"),
    entry(4, "generating"),
    entry(5, "no_review"),
    entry(6, "no_review"),
    entry(7, "failed"),
  ];
  // A queued review, and a running one the daemon's index hasn't marked yet.
  jobs = [
    { id: "j6", repository: "acme/demo", pr: 6, state: "queued" },
    { id: "j7", repository: "acme/demo", pr: 7, state: "running" },
  ];
  await act(async () => root.render(<App />));
  const inbox = node.querySelector(".local-inbox")!;
  const dot = (n: number) =>
    inbox
      .querySelector(`input[aria-label="Select acme/demo #${n}"]`)!
      .closest("li")!
      .querySelector(".review-dot")!;
  const label = (n: number) => dot(n).querySelector(".sr-only")?.textContent;
  const note = (n: number) => dot(n).querySelector("[popover]")!.textContent;
  expect(label(1)).toBe("Review outdated");
  expect(label(2)).toBe("Review failed");
  expect(label(3)).toBe("Review ready");
  expect(label(4)).toBe("Generating review");
  expect(label(6)).toBe("Generating review");
  expect(label(7)).toBe("Generating review");
  // A list row carries no buttons: the dot is not one.
  expect(dot(3).querySelector("button")).toBeNull();
  // No saved review: an empty slot, so the titles still line up.
  expect(dot(5).childElementCount).toBe(0);
  // The note says what the dot means, and why a review failed.
  expect(note(2)).toBe("Review failed. The review could not be generated. Reason: interrupted.");
  expect(note(1)).toBe("Review outdated. There are changes since the review was written.");
  // The dot comes before the title.
  const row = dot(3).closest("li")!;
  expect(
    dot(3).compareDocumentPosition(row.querySelector(".inbox-pr-title")!) &
      Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
  expect(inbox.textContent).not.toMatch(/Generated|Cost|v1|—/);
});
it("shows GitHub states that ask for something, one merge status, and nothing for normal states", async () => {
  entries = [entry(1), entry(2), entry(3), entry(4), entry(5), entry(6)];
  const values = [
    { review: "approved", checks: "passing", merge: "ready", unresolved: 0, review_minutes: 1 },
    {
      review: "changes_requested",
      checks: "failing",
      merge: "conflict",
      unresolved: 3,
      review_minutes: 240,
    },
    {
      review: "commented",
      checks: "running",
      merge: "blocked",
      unresolved: 6,
      unresolved_capped: true,
    },
    { review: "unreviewed", checks: "none", merge: "draft" },
    { review: "unreviewed", checks: "failing", merge: "blocked" },
  ] as const;
  values.forEach((value, index) => Object.assign(entries[index]!, value));
  await act(async () => root.render(<App />));
  const rows = Array.from(node.querySelectorAll<HTMLElement>(".inbox-row"));
  expect(node.querySelector(".inbox-columns-head")!.textContent).toContain(
    "RiskPull requestReview timeReviewStatus",
  );
  const states = rows.map((row) =>
    Array.from(row.querySelectorAll<HTMLElement>(".inbox-status")).map((cell) => cell.textContent),
  );
  expect(states[0]).toEqual(["Review time: ~1 min", "Review: Approved", "Status: Ready"]);
  // A ready pull request offers Merge after Open and Peek in its row's menu,
  // each with its key hint.
  await act(async () =>
    rows[0]!.querySelector<HTMLButtonElement>("button.row-menu-button")!.click(),
  );
  const menuItems = Array.from(
    node.querySelectorAll<HTMLElement>('[role="menu"] [role^=menuitem]'),
  );
  expect(menuItems.slice(0, 3).map((item) => item.textContent)).toEqual([
    "Open↵",
    "PeekSpace",
    "Merge…m",
  ]);
  await act(async () =>
    document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })),
  );
  expect(states[1]).toEqual([
    "Review time: ~240 min",
    "Review: Changes requested3 unresolved",
    "Status: Conflict",
  ]);
  expect(states[2]).toEqual([
    "Review time: not estimated",
    "Review: Commented6+ unresolved",
    "Status: Checks running",
  ]);
  expect(states[3]).toEqual(["Review time: not estimated", "Review: Unreviewed", "Status: Draft"]);
  expect(states[4]![2]).toBe("Status: Checks failing");
  expect(states[5]).toEqual(["Review time: not estimated", "Review: unknown", "Status: unknown"]);
  const cells = rows.map((row) => Array.from(row.querySelectorAll<HTMLElement>(".inbox-status")));
  // Normal states draw nothing; their words are for screen readers only.
  expect(cells[3]![1]!.className).toContain("inbox-status-empty");
  expect(cells[1]![2]!.className).toContain("status-critical");
  expect(cells[1]![2]!.title).toBe("Checks failing, merge conflict");
  expect(cells[2]![2]!.className).toContain("status-caution");
  expect(cells[0]![2]!.className).toContain("status-positive");
  expect(rows[0]!.querySelector(".inbox-threads")).toBeNull();
  expect(rows[2]!.querySelector<HTMLElement>(".inbox-threads")!.title).toContain(
    "At least 6 unresolved threads; only the first 100",
  );
});
it.each([
  { stale: true, error: undefined, remaining: 5000, note: null },
  {
    stale: true,
    error: "offline",
    remaining: 4999,
    note: "GitHub is not connected, so baum cannot refresh pull requests.",
  },
  {
    stale: false,
    error: undefined,
    remaining: 0,
    note: "GitHub's request limit for acme/demo is used up until",
  },
])(
  "shows refresh notes only after failure or allowance exhaustion: %j",
  async ({ stale, error, remaining, note }) => {
    entries = [{ ...entry(1), stale }];
    const original = vi.mocked(fetch).getMockImplementation()!;
    vi.mocked(fetch).mockImplementation((...args) =>
      String(args[0]) === "/s/test-ns/api/prs?view=health"
        ? Promise.resolve(
            Response.json([
              {
                repository: "acme/demo",
                stale,
                error,
                rate: { remaining, reset: "2026-10-23T00:00:00Z" },
              },
            ]),
          )
        : original(...args),
    );
    await act(async () => root.render(<App />));
    expect(node.textContent).toContain("Change 1");
    expect(node.textContent).not.toContain("Stale discovery");
    expect(node.textContent).not.toContain("Cached discovery is stale");
    if (note) expect(node.textContent).toContain(note);
    else expect(node.textContent).not.toContain("showing cached data");
  },
);
it("splits the pull requests into Open and Closed", () => {
  const rows = [entry(1, "outdated"), entry(2), entry(3, "current", true)];
  expect(filtered(rows, "open").map((e) => e.pull_request.number)).toEqual([1, 2]);
  expect(filtered(rows, "history").map((e) => e.pull_request.number)).toEqual([3]);
  expect(cost(null)).toBe("—");
  expect(cost(0)).toBe("$0.0000");
});
it("selects multiple rows before generation", async () => {
  entries = [entry(1), entry(2)];
  await act(async () => root.render(<App />));
  const box = node.querySelector<HTMLInputElement>(
    'input[aria-label="Select all visible pull requests"]',
  )!;
  await act(async () => box.click());
  expect(node.textContent).toContain("Generate reviews (2)");
});

/** Answers POST api/jobs as the daemon would, recording each request. */
function stubGenerate(needsIsolation: boolean) {
  const original = vi.mocked(fetch).getMockImplementation()!;
  const posts: unknown[] = [];
  vi.mocked(fetch).mockImplementation((...args) => {
    const init = args[1] as RequestInit | undefined;
    if (String(args[0]) === "/s/test-ns/api/jobs" && init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      posts.push(body);
      return Promise.resolve(
        needsIsolation && !body.confirm_isolation
          ? Response.json({ isolation_required: true }, { status: 409 })
          : Response.json({ jobs: [] }),
      );
    }
    return original(...args);
  });
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  return posts;
}
const generateSelected = async () => {
  await act(async () =>
    node
      .querySelector<HTMLInputElement>('input[aria-label="Select all visible pull requests"]')!
      .click(),
  );
  await act(async () =>
    Array.from(node.querySelectorAll("button"))
      .find((b) => b.textContent?.includes("Generate reviews"))!
      .click(),
  );
};
it("generates the selected reviews at once, without a confirmation", async () => {
  entries = [entry(1), entry(2)];
  const posts = stubGenerate(false);
  await act(async () => root.render(<App />));
  await generateSelected();
  expect(posts).toEqual([
    {
      items: [
        { clone: "clone", pr: 1 },
        { clone: "clone", pr: 2 },
      ],
      mode: "batch",
      confirm_isolation: false,
    },
  ]);
  expect(node.querySelector("dialog")).toBeNull();
});
it("asks before running an agent on a fork, and generates once confirmed", async () => {
  entries = [entry(1)];
  const posts = stubGenerate(true);
  await act(async () => root.render(<App />));
  await generateSelected();
  expect(node.querySelector("dialog")?.textContent).toContain(
    "Review code from outside your team?",
  );
  await act(async () =>
    Array.from(node.querySelectorAll<HTMLButtonElement>("dialog button"))
      .find((b) => b.textContent === "Generate anyway")!
      .click(),
  );
  expect(posts.map((p) => (p as { confirm_isolation: boolean }).confirm_isolation)).toEqual([
    false,
    true,
  ]);
  expect(node.querySelector("dialog")).toBeNull();
});
it("groups requested PRs first, splits the person's own by what they need, and keeps saved history separate", () => {
  const requested = entry(1);
  requested.pull_request.authored_by_me = true;
  requested.merge = "ready";
  const mine = entry(2);
  mine.merge = "blocked";
  const other = entry(3);
  const history = entry(4, "current", true);
  const older = entry(5, "current", true);
  const ready = entry(6);
  ready.merge = "ready";
  const failing = entry(7);
  failing.checks = "failing";
  const conflict = entry(8);
  conflict.merge = "conflict";
  const changes = entry(9);
  changes.review = "changes_requested";
  changes.merge = "ready";
  for (const row of [mine, ready, failing, conflict, changes])
    row.pull_request.authored_by_me = true;
  const at = (time: string) => ({
    version: 1,
    generated_at: time,
    backend: "claude",
    model: "m",
    recorded_cost_usd: null,
  });
  history.latest = at("2026-10-22T10:00:00+01:00");
  older.latest = at("2026-10-22T09:30:00Z");
  const groups = inboxGroups([
    older,
    history,
    other,
    mine,
    requested,
    ready,
    failing,
    conflict,
    changes,
  ]);
  expect(
    groups.map((group) => [group.id, group.rows.map((row) => row.pull_request.number)]),
  ).toEqual([
    ["requested", [1]],
    ["changes", [7, 8, 9]],
    ["ready", [6]],
    ["mine", [2]],
    ["other", [3]],
    // Most recently reviewed first, whatever the offset.
    ["history", [5, 4]],
  ]);
});
it("opens Pull requests on Open, with Closed last, and comes back to the tab last shown", async () => {
  localStorage.clear();
  history.replaceState(null, "", "/s/test-ns/?page=pulls");
  entries = [entry(1), entry(2), entry(3)];
  await act(async () => root.render(<App />));
  const titles = () =>
    Array.from(node.querySelectorAll(".inbox-pr-title"))
      .map((link) => link.textContent)
      .sort();
  expect(titles()).toEqual(["Change 1", "Change 2", "Change 3"]);
  const tabs = () =>
    Array.from(node.querySelectorAll<HTMLButtonElement>('[aria-label="Show"] button'));
  expect(tabs().map((one) => one.textContent)).toEqual(["Open3", "Closed0"]);
  expect(tabs()[0]!.getAttribute("aria-pressed")).toBe("true");
  await act(async () => tabs()[1]!.click());
  expect(location.search).toBe("?page=pulls&filter=history");
  // Back from another page without a tab named, Closed shows again.
  history.replaceState(null, "", "/s/test-ns/?page=pulls");
  await act(async () => root.unmount());
  root = createRoot(node);
  await act(async () => root.render(<App />));
  expect(tabs()[1]!.getAttribute("aria-pressed")).toBe("true");
  localStorage.clear();
});
it("pages Pull requests after filtering and resets to the first page when the tab changes", async () => {
  entries = Array.from({ length: 65 }, (_, i) => entry(i + 1));
  await act(async () => root.render(<App />));
  const rows = () => node.querySelectorAll(".inbox-pr-title");
  const pager = () => node.querySelector('[aria-label="Pull requests pagination"]')!;
  const move = async (label: string) =>
    act(async () =>
      [...pager().querySelectorAll("button")]
        .find((button) => button.textContent === label)!
        .click(),
    );
  expect(rows()).toHaveLength(30);
  expect(pager().textContent).toContain("1–30 of 65");
  await move("Next");
  expect(rows()).toHaveLength(30);
  expect(rows()[0]!.textContent).toBe("Change 31");
  await move("Next");
  expect(rows()).toHaveLength(5);
  expect(pager().textContent).toContain("61–65 of 65");
  await move("Previous");
  expect(rows()[0]!.textContent).toBe("Change 31");
  const tabs = node.querySelectorAll<HTMLButtonElement>('[aria-label="Show"] button');
  await act(async () => tabs[1]!.click());
  expect(rows()).toHaveLength(0);
  await act(async () => tabs[0]!.click());
  expect(rows()[0]!.textContent).toBe("Change 1");
});

it("keeps collapsed selections and selects only expanded visible rows", async () => {
  entries = [entry(1), entry(2), entry(3)];
  await act(async () => root.render(<App />));
  const box = node.querySelector<HTMLInputElement>(
    'input[aria-label="Select all visible pull requests"]',
  )!;
  await act(async () => box.click());
  expect(node.textContent).toContain("Generate reviews (3)");
  const requested = Array.from(node.querySelectorAll("button")).find((button) =>
    button.textContent?.includes("Review requested"),
  )!;
  await act(async () => requested.click());
  expect(requested.getAttribute("aria-expanded")).toBe("false");
  await act(async () => box.click());
  expect(node.textContent).toContain("Generate reviews (1)");
  await act(async () => requested.click());
  expect(
    node.querySelector<HTMLInputElement>('input[aria-label="Select acme/demo #1"]')!.checked,
  ).toBe(true);
  expect(
    node.querySelector<HTMLInputElement>('input[aria-label="Select acme/demo #2"]')!.checked,
  ).toBe(false);
});

it("distinguishes lower-bound risk from exact and unscored reviews", async () => {
  const bound = entry(1);
  bound.risk_score = { score: 1, status: "lower_bound" };
  const exact = entry(2);
  exact.risk_score = { score: 1, status: "assessed" };
  const unknown = entry(3);
  unknown.risk_score = null;
  entries = [bound, exact, unknown];
  await act(async () => root.render(<App />));
  const risks = Array.from(node.querySelectorAll<HTMLElement>(".inbox-risk"));
  expect(risks[0]!.textContent).toContain("≥1/5");
  expect(risks[0]!.getAttribute("aria-label")).toContain("at least 1 of 5");
  expect(risks[0]!.title).toContain("incomplete coverage");
  expect(risks[0]!.innerHTML).not.toContain("status-positive");
  expect(risks[1]!.textContent).toContain("1/5");
  expect(risks[1]!.textContent).not.toContain("≥");
  expect(risks[1]!.innerHTML).toContain("status-positive");
  expect(risks[1]!.getAttribute("aria-label")).toBe("Risk 1 of 5");
  expect(risks[2]!.textContent).toBe("");
  expect(risks[2]!.getAttribute("aria-label")).toBe("Risk not scored");
});

it("shows failed background refresh without hiding cached reviews", async () => {
  entries = [entry(1)];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]) === "/s/test-ns/api/background"
      ? Promise.resolve(
          Response.json([
            {
              repository: "acme/demo",
              error: "discovery_unavailable",
              next_refresh: "2026-10-15T12:01:00Z",
            },
          ]),
        )
      : original(...args),
  );
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("GitHub is not connected");
  expect(node.textContent).toContain("Saved reviews are still available");
  expect(node.querySelector('[aria-label="Select acme/demo #1"]')).not.toBeNull();
});

it("folds every repository GitHub could not refresh into one notice with one action", async () => {
  entries = [entry(1)];
  const original = vi.mocked(fetch).getMockImplementation()!;
  const failed = (repository: string) => ({
    repository,
    error: "discovery_unavailable",
    next_refresh: "2026-10-15T12:01:00Z",
  });
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]) === "/s/test-ns/api/background"
      ? Promise.resolve(Response.json([failed("acme/demo"), failed("acme/other")]))
      : String(args[0]) === "/s/test-ns/api/github-auth"
        ? Promise.resolve(
            Response.json({
              state: "connected",
              host: "github.com",
              saved: true,
              login: "octocat",
              override: false,
            }),
          )
        : original(...args),
  );
  await act(async () => root.render(<App />));
  const notices = [...node.querySelectorAll(".local-notice")];
  expect(notices).toHaveLength(1);
  expect(notices[0]!.textContent).toContain(
    "could not refresh acme/demo and acme/other from GitHub",
  );
  expect(notices[0]!.querySelector("a")!.textContent).toBe("Open settings");
  expect(notices[0]!.querySelector("a")!.getAttribute("href")).toContain("page=settings");
});

it("leaves one pull request's failed read out of the refresh notice", async () => {
  entries = [entry(1)];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]) === "/s/test-ns/api/background"
      ? Promise.resolve(
          Response.json([
            {
              repository: "acme/demo",
              error: "metadata_unavailable",
              next_refresh: "2026-10-15T12:01:00Z",
            },
          ]),
        )
      : String(args[0]) === "/s/test-ns/api/github-auth"
        ? Promise.resolve(
            Response.json({
              state: "connected",
              host: "github.com",
              saved: true,
              login: "octocat",
              override: false,
            }),
          )
        : original(...args),
  );
  await act(async () => root.render(<App />));
  expect(node.textContent).not.toContain("could not refresh");
});

const diagnosticsReport = {
  status: "problem",
  checks: [
    { id: "git", label: "git", status: "ok", detail: "git is available.", path: "/usr/bin/git" },
    {
      id: "gh",
      label: "GitHub CLI",
      status: "warning",
      detail: "gh is old.",
      version: "2.40.0",
      fix: "Upgrade gh.",
    },
    {
      id: "token",
      label: "GitHub token",
      status: "problem",
      detail: "No token found.",
      source: "none",
      fix: "Connect GitHub in baum Settings.",
    },
  ],
};
function stubDiagnostics(respond: () => Promise<Response>) {
  const original = vi.mocked(fetch).getMockImplementation()!;
  const calls = { count: 0 };
  vi.mocked(fetch).mockImplementation((...args) => {
    if (!String(args[0]).startsWith("/s/test-ns/api/diagnostics")) return original(...args);
    calls.count++;
    return respond();
  });
  return calls;
}
it("lists diagnostics problems first with status text and fixes", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  await act(async () => root.render(<App />));
  const text = node.textContent ?? "";
  expect(text).toContain("Diagnostics");
  expect(text).toContain("Overall: Problem. 1 problem found");
  for (const word of ["OK", "Warning", "Problem"]) expect(text).toContain(word);
  expect(text).toContain("Fix: Connect GitHub in baum Settings.");
  expect(text).toContain("Fix: Upgrade gh.");
  expect(text).toContain("/usr/bin/git");
  expect(text).toContain("2.40.0");
  const checks = [...node.querySelectorAll("li h4")].map((h) => h.textContent);
  expect(checks).toEqual(["GitHub token", "GitHub CLI", "git"]);
});
it("opens diagnostics on its title and copies the report as Markdown", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  stubDiagnostics(async () =>
    Response.json({ local: true, home: "/usr", report: diagnosticsReport }),
  );
  const writeText = vi.fn(async (_: string) => {});
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  // The first-run tour takes the focus afterwards here, so watch the calls.
  const focus = vi.spyOn(HTMLElement.prototype, "focus");
  await act(async () => root.render(<App />));
  const title = node.querySelector("#diagnostics-dialog-title");
  expect(focus.mock.contexts).toContain(title);
  focus.mockRestore();
  const copy = [...node.querySelectorAll("button")].find((b) => b.textContent === "Copy")!;
  await act(async () => copy.click());
  expect(writeText).toHaveBeenCalledWith(
    [
      "### baum diagnostics",
      "",
      "**Overall:** Problem. 1 problem found",
      "",
      "- **GitHub token** (Problem): No token found.",
      "  - Fix: Connect GitHub in baum Settings.",
      "  - Source: none",
      "- **GitHub CLI** (Warning): gh is old.",
      "  - Fix: Upgrade gh.",
      "  - Version: 2.40.0",
      "- **git** (OK): git is available.",
      "  - Path: `~/bin/git`",
      "",
    ].join("\n"),
  );
  expect(copy.textContent).toBe("Copied");
});
it("shows the home directory in diagnostics paths as ~", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  stubDiagnostics(async () =>
    Response.json({
      local: true,
      home: "/home/alice",
      report: {
        status: "ok",
        checks: [
          {
            id: "baum",
            label: "baum command",
            status: "ok",
            detail: "hooks run this baum (/home/alice/bin/baum)",
            path: "/home/alice/.local/bin/baum",
          },
        ],
      },
    }),
  );
  await act(async () => root.render(<App />));
  const text = node.textContent ?? "";
  expect(text).toContain("hooks run this baum (~/bin/baum)");
  expect(text).toContain("~/.local/bin/baum");
  expect(text).not.toContain("/home/alice");
});
it("reports a problem from Diagnostics with the parts it already has", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value(this: HTMLDialogElement) {
      this.open = true;
    },
  });
  const reportButton = () =>
    [
      ...node.querySelectorAll<HTMLButtonElement>("[aria-labelledby=diagnostics-heading] button"),
    ].find((b) => b.textContent === "Report a problem");
  const parts = {
    version: "1.2.3",
    os: "darwin/arm64",
    versions: "- gh: 2.60.0",
    diagnostics: "Overall: problem",
    max_url: 6500,
    truncation_note: "(truncated)",
  };
  stubDiagnostics(async () =>
    Response.json({ local: true, report: diagnosticsReport, report_issue: parts }),
  );
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("nothing is sent until you submit it");
  await act(async () => reportButton()!.click());
  const dialog = node.querySelector("dialog.report-problem")!;
  expect(dialog.querySelector("[aria-label='What is attached']")!.textContent).toContain(
    "- gh: 2.60.0",
  );
});
it("shows diagnostics loading, then re-runs on Check again and disables it meanwhile", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  let resolve: (r: Response) => void = () => {};
  const calls = stubDiagnostics(() => new Promise<Response>((r) => (resolve = r)));
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Checking this computer…");
  const button = () =>
    [
      ...node.querySelectorAll<HTMLButtonElement>("[aria-labelledby=diagnostics-heading] button"),
    ].find((b) => /Check/.test(b.textContent ?? ""))!;
  expect(button().disabled).toBe(true);
  await act(async () => resolve(Response.json({ local: true, report: diagnosticsReport })));
  expect(button().textContent).toBe("Check again");
  expect(button().disabled).toBe(false);
  expect(calls.count).toBe(1);
  await act(async () => button().click());
  expect(calls.count).toBe(2);
  expect(button().disabled).toBe(true);
  await act(async () => resolve(Response.json({ local: true, report: diagnosticsReport })));
  expect(button().disabled).toBe(false);
});
it("points every page at the diagnostics when they find a problem", async () => {
  const calls = stubDiagnostics(async () =>
    Response.json({ local: true, report: diagnosticsReport }),
  );
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain(
    "baum cannot fully work on this computer: diagnostics found 1 problem. Show the fixes",
  );
  expect(calls.count).toBe(1);
  const link = [...node.querySelectorAll("a")].find((a) => a.textContent === "Show the fixes")!;
  expect(link.getAttribute("href")).toBe("/s/test-ns/?page=diagnostics");
  await act(async () => link.click());
  expect(location.search).toBe("?page=diagnostics");
  const text = node.textContent ?? "";
  expect(text).toContain("Check this computer");
  expect(text).toContain("Fix: Connect GitHub in baum Settings.");
  expect(text).not.toContain("Show the fixes");
  // The page ran the checks again; the inbox does not rerun them.
  expect(calls.count).toBe(2);
});
it("shows no diagnostics notice when nothing is a problem", async () => {
  const calls = stubDiagnostics(async () =>
    Response.json({
      local: true,
      report: {
        status: "warning",
        checks: diagnosticsReport.checks.filter((c) => c.status !== "problem"),
      },
    }),
  );
  await act(async () => root.render(<App />));
  expect(calls.count).toBe(1);
  expect(node.textContent).not.toContain("diagnostics found");
});
it("opens the diagnostics page from its address", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  const calls = stubDiagnostics(async () =>
    Response.json({ local: true, report: diagnosticsReport }),
  );
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Check this computer");
  expect(node.textContent).toContain("Overall: Problem. 1 problem found");
  expect(node.textContent).not.toContain("Show the fixes");
  expect(calls.count).toBe(1);
});
const demoClone = {
  id: "clone",
  path: "/work/demo",
  repository: "acme/demo",
  available: true,
  settings: { automatic: null },
};
// An older daemon still reports the daily cap pause baum no longer has; the
// app ignores it.
const automaticOverview = {
  enabled: true,
  repositories: [
    {
      repository: "acme/demo",
      enabled: true,
      daily_cap: 5,
      spent_today: 5,
      spent_known: true,
      paused_until: "2026-10-20T00:00:00+02:00",
      notice: "daily_cap",
      pending: 1,
    },
  ],
};
/** Serves api/repos, api/automatic and api/settings, and records PUT bodies. */
function stubAutomatic(
  clone: Omit<Clone, "settings"> & { settings: Partial<Clone["settings"]> } = demoClone,
  overview: object = automaticOverview,
  settings: object = { backend: "auto", model: "" },
) {
  const original = vi.mocked(fetch).getMockImplementation()!;
  const puts: { path: string; body: unknown }[] = [];
  vi.mocked(fetch).mockImplementation((...args) => {
    const path = String(args[0]);
    const init = args[1] as RequestInit | undefined;
    // The session panel reports the open page 250ms after each navigation on
    // real timers, so recording it would race the settings saves tests check.
    if (init?.method === "PUT" && path.endsWith("api/console/page"))
      return Promise.resolve(Response.json({}));
    if (init?.method === "PUT") {
      puts.push({ path, body: JSON.parse(String(init.body)) });
      if (
        path.endsWith("api/settings/agent-env") ||
        path.endsWith("api/settings/job-concurrency") ||
        path.endsWith("api/settings/time-limits")
      )
        return Promise.resolve(Response.json(puts.at(-1)!.body));
      if (path.endsWith("api/settings/decisions")) {
        (settings as { decisions?: unknown }).decisions = puts.at(-1)!.body;
        return Promise.resolve(Response.json({ decisions: puts.at(-1)!.body }));
      }
      return Promise.resolve(Response.json(path.endsWith("api/automatic") ? overview : {}));
    }
    if (path === "/s/test-ns/api/repos") return Promise.resolve(Response.json([clone]));
    if (path === "/s/test-ns/api/repositories")
      return Promise.resolve(
        Response.json([
          { repository: clone.repository, settings: clone.settings, clones: [clone] },
        ]),
      );
    if (path === "/s/test-ns/api/automatic") return Promise.resolve(Response.json(overview));
    if (path === "/s/test-ns/api/settings") return Promise.resolve(Response.json(settings));
    if (path === "/s/test-ns/api/settings/decisions")
      return Promise.resolve(
        Response.json({ decisions: (settings as { decisions?: unknown }).decisions }),
      );
    return original(...args);
  });
  return puts;
}
/** Picks `value` in a select as a person would. */
async function choose(select: HTMLSelectElement, value: string) {
  await act(async () => {
    select.value = value;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
}
it("shows Reviews when the repositories can't be read, with Review units' own error and retry", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const served = vi.mocked(fetch).getMockImplementation()!;
  let failing = true;
  let answer = () => {};
  vi.mocked(fetch).mockImplementation((...args) => {
    if (String(args[0]) !== "/s/test-ns/api/repositories") return served(...args);
    if (failing) return Promise.resolve(new Response("broken", { status: 500 }));
    return new Promise<Response>((resolve) => {
      answer = () => resolve(served(...args));
    });
  });
  await act(async () => root.render(<App />));
  const units = () => node.querySelector('[aria-labelledby="settings-review-units-heading"]')!;
  // The rest of Reviews shows; Review units says why it has no repositories.
  expect(node.querySelector("#review-agent")).not.toBeNull();
  expect(units().textContent).toContain("Couldn't read the repositories");
  expect(node.textContent).not.toContain("Reading your review settings");
  failing = false;
  const retry = [...units().querySelectorAll("button")].find((b) => b.textContent === "Try again")!;
  await act(async () => retry.click());
  expect(units().textContent).toContain("Reading the repositories…");
  await act(async () => answer());
  await vi.waitFor(() => expect(units().textContent).toContain("acme/demo"));
  expect(units().textContent).not.toContain("Couldn't read the repositories");
});

it("saves each review setting as it changes", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic();
  await act(async () => root.render(<App />));
  const section = () => node.querySelector('[aria-labelledby="settings-reviews-heading"]')!;
  // "auto" shows as the harness it runs first, at that agent's own default model.
  expect(node.querySelector<HTMLSelectElement>("#review-agent")!.value).toBe("claude");
  const reviewModel = node.querySelector<HTMLSelectElement>("#review-model")!;
  expect(reviewModel.value).toBe("");
  expect(reviewModel.selectedOptions[0]!.textContent).toBe("Agent default");
  const global = node.querySelector<HTMLSelectElement>("#review-automatic")!;
  // A daemon that sends no `updates` reviews every push.
  expect([...global.options].map((o) => o.textContent)).toEqual([
    "Never",
    "On open",
    "On change",
    "Always",
  ]);
  expect(global.value).toBe("always");
  expect(node.querySelector("#review-all-note")).toBeNull();
  await choose(node.querySelector<HTMLSelectElement>("#review-pull-requests")!, "all");
  expect(node.querySelector("#review-all-note")).not.toBeNull();
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/automatic",
    body: {
      enabled: true,
      updates: "always",
      backend: "auto",
      model: "",
      effort: "",
      pull_requests: "all",
    },
  });
  expect(section().textContent).toContain("Saved");
  // Reviews can follow the inboxes, each with its own switch.
  await choose(node.querySelector<HTMLSelectElement>("#review-pull-requests")!, "inboxes");
  expect(puts.at(-1)!.body).toMatchObject({ pull_requests: "inboxes" });
  expect(node.querySelector("#review-all-note")).toBeNull();
  expect(node.querySelector("#review-inboxes-note")!.textContent).toContain(
    "Pull requests in any inbox with Review automatically on get reviewed.",
  );
  await choose(node.querySelector<HTMLSelectElement>("#review-pull-requests")!, "all");
  await choose(global, "on_change");
  expect(puts.at(-1)!.body).toMatchObject({ enabled: true, updates: "on_change" });
  expect(section().textContent).toContain("only when the change would alter it");
  expect(node.querySelector("#review-pull-requests")).not.toBeNull();
  // Never is what the switch off was: enabled false, nothing about pushes.
  await choose(global, "never");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/automatic",
    body: {
      enabled: false,
      backend: "auto",
      model: "",
      effort: "",
      pull_requests: "all",
    },
  });
  // A new agent starts at its default model, saved as none.
  await choose(node.querySelector<HTMLSelectElement>("#review-agent")!, "codex");
  expect(puts.at(-1)!.body).toMatchObject({ backend: "codex", model: "" });
  // A custom model saves once the field is left, not on every key.
  await choose(node.querySelector<HTMLSelectElement>("#review-model")!, "\u0000custom");
  const count = puts.length;
  const custom = node.querySelector<HTMLInputElement>('input[aria-label="Custom model"]')!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(
      custom,
      "gpt-6-terra",
    );
    custom.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(puts.length).toBe(count);
  await act(async () => custom.dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
  expect(puts.at(-1)!.body).toMatchObject({ backend: "codex", model: "gpt-6-terra" });
});
it("shows a review agent with no saved model at the agent's default", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, { backend: "codex", model: "" });
  await act(async () => root.render(<App />));
  expect(node.querySelector<HTMLSelectElement>("#review-agent")!.value).toBe("codex");
  const model = node.querySelector<HTMLSelectElement>("#review-model")!;
  expect(model.value).toBe("");
  expect(model.selectedOptions[0]!.textContent).toBe("Agent default");
  expect(node.querySelector('[aria-label="Custom model"]')).toBeNull();
  // The default keeps an effort: the agent's default model takes the standard levels.
  await choose(
    node.querySelector<HTMLSelectElement>('select[aria-label="Review reasoning effort"]')!,
    "high",
  );
  expect(puts.at(-1)!.body).toMatchObject({ backend: "codex", model: "", effort: "high" });
});
it("chooses a separate agent and model for fixes", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "cursor-agent",
    model: "composer-2.5",
    fix_backend: "",
    fix_model: "",
  });
  await act(async () => root.render(<App />));
  const section = () => node.querySelector('[aria-labelledby="settings-fixes-heading"]')!;
  const agent = node.querySelector<HTMLSelectElement>("#fix-agent")!;
  expect([...agent.options].map((o) => o.textContent)).toEqual([
    "Same as reviews (Cursor Agent · composer-2.5)",
    "Claude Code",
    "Codex",
  ]);
  expect(section().textContent).toContain("Reviews use Cursor Agent, which can't fix");
  expect(node.querySelector("#fix-model")).toBeNull();
  await choose(agent, "claude");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/automatic",
    body: { fix_backend: "claude", fix_model: "", fix_effort: "" },
  });
  // No model of its own is the agent's default, which is what runs.
  expect(node.querySelector<HTMLSelectElement>("#fix-model")!.selectedOptions[0]!.textContent).toBe(
    "Agent default",
  );
  await choose(node.querySelector<HTMLSelectElement>("#fix-model")!, "claude-opus-5-5");
  expect(puts.at(-1)!.body).toEqual({
    fix_backend: "claude",
    fix_model: "claude-opus-5-5",
    fix_effort: "",
  });
  await choose(agent, "");
  expect(puts.at(-1)!.body).toEqual({ fix_backend: "", fix_model: "", fix_effort: "" });
});
it("turns network access for fixes off and on, with or without a fix agent", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "claude",
    model: "claude-haiku-5-5",
    fix_backend: "",
    fix_model: "",
    fix_network: true,
  });
  await act(async () => root.render(<App />));
  const network = node.querySelector<HTMLInputElement>("#fix-network")!;
  expect(network.checked).toBe(true);
  await act(async () => network.click());
  expect(puts.at(-1)).toEqual({ path: "/s/test-ns/api/automatic", body: { fix_network: false } });
  expect(network.checked).toBe(false);
  await act(async () => network.click());
  expect(puts.at(-1)!.body).toEqual({ fix_network: true });
});
it("chooses which bots' comments fixes act on", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "claude",
    model: "claude-haiku-5-5",
    fix_bots: { mode: "except", logins: [] },
  });
  await act(async () => root.render(<App />));
  const mode = node.querySelector<HTMLSelectElement>("#fix-bots-mode")!;
  const logins = node.querySelector<HTMLInputElement>("#fix-bots-logins")!;
  expect(mode.value).toBe("except");
  expect(logins.value).toBe("");
  await choose(mode, "only");
  expect(puts.at(-1)!.body).toEqual({ fix_bots: { mode: "only", logins: [] } });
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(
      logins,
      "CodeRabbitAI, copilot-pull-request-reviewer",
    );
    logins.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => logins.dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
  expect(puts.at(-1)!.body).toEqual({
    fix_bots: { mode: "only", logins: ["CodeRabbitAI", "copilot-pull-request-reviewer"] },
  });
});
it("chooses the Claude Code configuration directory of reviews under Advanced", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "claude",
    model: "claude-haiku-5-5",
    default_claude_config_dir: "/home/dev/.claude",
    claude_config_dirs: ["/home/dev/.claude", "/home/dev/.claude.personal"],
    home: "/home/dev",
  });
  await act(async () => root.render(<App />));
  // Closed until asked for, and it names what the default is.
  const advanced = node.querySelector<HTMLDetailsElement>(
    '[aria-labelledby="settings-reviews-heading"] details.settings-advanced',
  )!;
  expect(advanced.open).toBe(false);
  expect(advanced.querySelector("summary")!.textContent).toBe("Advanced");
  const select = () => node.querySelector<HTMLSelectElement>("#review-claude-config-dir")!;
  expect(select().value).toBe("");
  // Paths are written with ~, and the default is listed once, by name.
  expect([...select().options].map((o) => o.textContent)).toEqual([
    "Default",
    "~/.claude.personal",
    "Another directory…",
  ]);
  expect(advanced.textContent).toContain("instead of ~/.claude.");
  // Another setting's save does not send the directory.
  await choose(node.querySelector<HTMLSelectElement>("#review-model")!, "claude-opus-5-5");
  expect(puts.at(-1)!.body).not.toHaveProperty("claude_config_dir");
  await choose(select(), "/home/dev/.claude.personal");
  expect(puts.at(-1)).toMatchObject({
    path: "/s/test-ns/api/automatic",
    body: { backend: "claude", claude_config_dir: "/home/dev/.claude.personal" },
  });
  // A typed path saves once the field is left, not on every key.
  await choose(select(), "\u0000custom");
  const count = puts.length;
  const path = node.querySelector<HTMLInputElement>(
    'input[aria-label="Claude Code account folder"]',
  )!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(
      path,
      "~/.claude-work",
    );
    path.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(puts.length).toBe(count);
  await act(async () => path.dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
  expect(puts.at(-1)!.body).toMatchObject({ claude_config_dir: "~/.claude-work" });
  // Codex has its own, listed apart.
  await choose(node.querySelector<HTMLSelectElement>("#review-agent")!, "codex");
  expect(node.querySelector("#review-claude-config-dir")).toBeNull();
  expect(node.querySelector("#review-codex-home")).not.toBeNull();
});
it("chooses a Codex account for reviews", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    fix_backend: "codex",
    fix_model: "gpt-6-luna",
    default_codex_home: "/home/dev/.codex",
    codex_homes: ["/home/dev/.codex", "/home/dev/.codex-work"],
    default_claude_config_dir: "/home/dev/.claude",
    claude_config_dirs: ["/home/dev/.claude", "/home/dev/.claude.personal"],
    home: "/home/dev",
  });
  await act(async () => root.render(<App />));
  const reviews = node.querySelector('[aria-labelledby="settings-reviews-heading"]')!;
  // Codex lists its own homes, not Claude Code's folders.
  expect(reviews.querySelector("#review-claude-config-dir")).toBeNull();
  const home = reviews.querySelector<HTMLSelectElement>("#review-codex-home")!;
  expect(reviews.querySelector("details.settings-advanced")!.textContent).toContain(
    "Codex account",
  );
  expect([...home.options].map((o) => o.textContent)).toEqual([
    "Default",
    "~/.codex-work",
    "Another directory…",
  ]);
  await choose(home, "/home/dev/.codex-work");
  expect(puts.at(-1)!.body).toMatchObject({
    backend: "codex",
    codex_home: "/home/dev/.codex-work",
  });
  expect(puts.at(-1)!.body).not.toHaveProperty("claude_config_dir");
});
it("chooses a Codex account for fixes and drops it with the agent", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    fix_backend: "codex",
    fix_model: "gpt-6-luna",
    default_codex_home: "/home/dev/.codex",
    codex_homes: ["/home/dev/.codex", "/home/dev/.codex-work"],
    home: "/home/dev",
  });
  await act(async () => root.render(<App />));
  const fixes = node.querySelector('[aria-labelledby="settings-fixes-heading"]')!;
  await choose(fixes.querySelector<HTMLSelectElement>("#fix-codex-home")!, "/home/dev/.codex-work");
  expect(puts.at(-1)!.body).toEqual({
    fix_backend: "codex",
    fix_model: "gpt-6-luna",
    fix_effort: "",
    fix_codex_home: "/home/dev/.codex-work",
  });
  // Another agent drops the Codex home with the agent.
  await choose(fixes.querySelector<HTMLSelectElement>("#fix-agent")!, "claude");
  const body = puts.at(-1)!.body as Record<string, unknown>;
  expect(body.fix_backend).toBe("claude");
  expect(body.fix_codex_home ?? "").toBe("");
  expect(fixes.querySelector("#fix-codex-home")).toBeNull();
  expect(fixes.querySelector("#fix-claude-config-dir")).not.toBeNull();
});
it("shows a chosen Claude Code configuration directory and goes back to the default", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6-luna",
    fix_backend: "claude",
    fix_model: "claude-opus-5-5",
    // One baum no longer lists is still shown as chosen.
    // No `home`, as from an older daemon: the default directory gives it.
    fix_claude_config_dir: "/home/dev/.claude-old",
    default_claude_config_dir: "/home/dev/.claude",
    claude_config_dirs: ["/home/dev/.claude"],
  });
  await act(async () => root.render(<App />));
  const advanced = node.querySelector<HTMLDetailsElement>(
    '[aria-labelledby="settings-fixes-heading"] details.settings-advanced',
  )!;
  expect(advanced.open).toBe(true);
  const select = node.querySelector<HTMLSelectElement>("#fix-claude-config-dir")!;
  expect(select.value).toBe("/home/dev/.claude-old");
  expect(select.selectedOptions[0]!.textContent).toBe("~/.claude-old");
  expect(advanced.textContent).toContain("instead of ~/.claude.");
  await choose(node.querySelector<HTMLSelectElement>("#fix-model")!, "claude-haiku-5-5");
  expect(puts.at(-1)!.body).not.toHaveProperty("fix_claude_config_dir");
  await choose(select, "");
  expect(puts.at(-1)!.body).toEqual({
    fix_backend: "claude",
    fix_model: "claude-haiku-5-5",
    fix_effort: "",
    fix_claude_config_dir: "",
  });
  // Fixes that follow reviews have no directory of their own to choose.
  await choose(node.querySelector<HTMLSelectElement>("#fix-agent")!, "");
  expect(puts.at(-1)!.body).toEqual({ fix_backend: "", fix_model: "", fix_effort: "" });
  expect(node.querySelector("#fix-claude-config-dir")).toBeNull();
});
it("saves one change at a time and only the newest of those made meanwhile", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "claude",
    model: "claude-sonnet-4-5",
    fix_backend: "",
    fix_model: "",
  });
  const stubbed = vi.mocked(fetch).getMockImplementation()!;
  const held: (() => void)[] = [];
  vi.mocked(fetch).mockImplementation((...args) => {
    const response = stubbed(...args);
    if ((args[1] as RequestInit | undefined)?.method !== "PUT") return response;
    if (String(args[0]).endsWith("api/console/page")) return response;
    return new Promise((resolve) => held.push(() => resolve(response)));
  });
  await act(async () => root.render(<App />));
  const agent = node.querySelector<HTMLSelectElement>("#fix-agent")!;
  await choose(agent, "claude");
  await choose(node.querySelector<HTMLSelectElement>("#fix-model")!, "claude-opus-5-5");
  await choose(agent, "codex");
  // The first save is still running, so nothing else is sent yet.
  expect(puts.map((p) => p.body)).toEqual([
    { fix_backend: "claude", fix_model: "", fix_effort: "" },
  ]);
  await act(async () => held.shift()!());
  expect(puts.map((p) => p.body).at(-1)).toEqual({
    fix_backend: "codex",
    fix_model: "",
    fix_effort: "",
  });
  expect(puts).toHaveLength(2);
  expect(agent.value).toBe("codex");
  await act(async () => held.shift()!());
  expect(node.querySelector('[aria-labelledby="settings-fixes-heading"]')!.textContent).toContain(
    "Saved",
  );
});
it("puts a control back when its save fails", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const stubbed = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    (args[1] as RequestInit | undefined)?.method === "PUT"
      ? Promise.resolve(new Response("registry is busy", { status: 500 }))
      : stubbed(...args),
  );
  await act(async () => root.render(<App />));
  const global = node.querySelector<HTMLSelectElement>("#review-automatic")!;
  await choose(global, "never");
  expect(global.value).toBe("always");
  expect(node.querySelector('[aria-labelledby="settings-reviews-heading"]')!.textContent).toContain(
    "registry is busy",
  );
});
it("opens on General and marks sections needing attention", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic(demoClone, automaticOverview, { backend: "anthropic", model: "claude-opus-5-5" });
  await act(async () => root.render(<App />));
  expect(node.querySelector("#page-modifier")).not.toBeNull();
  const nav = node.querySelector('nav[aria-label="Settings sections"]')!;
  expect(nav.querySelector('[aria-current="page"]')!.textContent).toContain("General");
  const fixes = nav.querySelector<HTMLButtonElement>('[data-section="fixes"]')!;
  expect(fixes.querySelector('[aria-label="Needs attention"]')).not.toBeNull();
  await act(async () => fixes.click());
  expect(location.search).toBe("?page=settings&section=fixes");
  expect(node.querySelector("#fix-agent")).not.toBeNull();
  expect(nav.querySelector('[aria-current="page"]')!.textContent).toContain("Fixes");
});
const appearanceThemes = [
  { id: "default-light", name: "Default light", base: "light", builtin: true, tokens: {} },
  { id: "default-dark", name: "Default dark", base: "dark", builtin: true, tokens: {} },
  { id: "c-1", name: "Dusk", base: "dark", tokens: { "--color-paper": "#e8eef4" } },
];
const appearanceHarness = (over: Record<string, unknown> = {}) => {
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const stubbed = vi.mocked(fetch).getMockImplementation()!;
  let appearance = {
    theme: "light",
    key_hints: true,
    sidebar: "pinned",
    light_theme: "default-light",
    dark_theme: "default-dark",
    themes: appearanceThemes,
    ...over,
  };
  const sent: { method: string; path: string; body: unknown }[] = [];
  vi.mocked(fetch).mockImplementation((...args) => {
    const init = args[1] as RequestInit | undefined;
    const path = String(args[0]);
    if (path.includes("api/settings/appearance")) {
      const method = init?.method ?? "GET";
      if (method !== "GET") {
        const body = init?.body ? JSON.parse(String(init.body)) : undefined;
        sent.push({ method, path: path.slice(path.indexOf("api/")), body });
        if (method === "PUT") appearance = { ...appearance, ...body };
        if (method === "PATCH")
          appearance = {
            ...appearance,
            themes: appearance.themes.map((t) => (t.id === "c-1" ? { ...t, name: body.name } : t)),
          };
        if (method === "DELETE")
          appearance = {
            ...appearance,
            dark_theme: "default-dark",
            themes: appearance.themes.filter((t) => t.id !== "c-1"),
          };
      }
      return Promise.resolve(Response.json(appearance));
    }
    return stubbed(...args);
  });
  return sent;
};
const radios = (group: string) => [
  ...node.querySelectorAll<HTMLInputElement>(
    `[role="radiogroup"][aria-label="${group}"] input[type="radio"]`,
  ),
];
const radio = (group: string, name: string) =>
  radios(group).find((input) => input.getAttribute("aria-label") === name)!;
const row = (slot: string) => node.querySelector<HTMLElement>(`.theme-row[data-slot="${slot}"]`)!;
const modeButton = (name: string) =>
  [...node.querySelectorAll<HTMLButtonElement>('[aria-label="Theme mode"] button')].find(
    (button) => button.textContent === name,
  )!;

it("has an Appearance section after General, and General holds no theme controls", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings");
  appearanceHarness();
  await act(async () => root.render(<App />));
  const sections = [
    ...node.querySelectorAll<HTMLElement>('nav[aria-label="Settings sections"] [data-section]'),
  ].map((item) => item.dataset.section);
  expect(sections.slice(0, 2)).toEqual(["general", "appearance"]);
  expect(node.querySelector("#preferred-theme, #light-theme, #dark-theme")).toBeNull();
  expect(node.querySelector(".theme-row, [aria-label='Theme mode']")).toBeNull();
  const nav = node.querySelector('nav[aria-label="Settings sections"]')!;
  await act(async () =>
    nav.querySelector<HTMLButtonElement>('[data-section="appearance"]')!.click(),
  );
  expect(location.search).toBe("?page=settings&section=appearance");
  expect(node.querySelector("[aria-label='Theme mode']")).not.toBeNull();
  expect(node.querySelector("#page-modifier")).toBeNull();
  expect(row("light")).not.toBeNull();
});

it("chooses a theme for each slot with swatches, any base in either, and renames and deletes custom ones", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=appearance");
  const sent = appearanceHarness();
  await act(async () => root.render(<App />));
  expect(radios("Light theme").map((r) => r.getAttribute("aria-label"))).toEqual([
    "Default light",
    "Default dark",
    "Dusk",
  ]);
  expect(radio("Light theme", "Default light").checked).toBe(true);
  // A dark theme in the light slot gives a dark page while the light slot is in use.
  await act(async () => radio("Light theme", "Dusk").click());
  expect(sent).toContainEqual({
    method: "PUT",
    path: "api/settings/appearance",
    body: { light_theme: "c-1" },
  });
  expect(radio("Light theme", "Dusk").checked).toBe(true);
  expect(document.documentElement.dataset.theme).toBe("dark");
  expect(document.documentElement.style.getPropertyValue("--color-paper")).toBe("#e8eef4");
  await act(async () => radio("Light theme", "Default light").click());
  expect(document.documentElement.dataset.theme).toBe("light");
  expect(document.documentElement.style.getPropertyValue("--color-paper")).toBe("");
  await act(async () => radio("Dark theme", "Dusk").click());
  expect(sent).toContainEqual({
    method: "PUT",
    path: "api/settings/appearance",
    body: { dark_theme: "c-1" },
  });
  await act(async () => modeButton("Dark").click());
  expect(sent).toContainEqual({
    method: "PUT",
    path: "api/settings/appearance",
    body: { theme: "dark" },
  });
  // The custom theme's thumbnail has a menu to rename and delete it, outside its radio's label.
  const menuButton = node.querySelector<HTMLButtonElement>(
    '[aria-label="Actions for Dusk in light theme"]',
  )!;
  expect(menuButton.closest("label")).toBeNull();
  expect(row("light").querySelectorAll('[aria-label^="Actions for"]')).toHaveLength(1);
  expect(row("dark").querySelectorAll('[aria-label^="Actions for"]')).toHaveLength(1);
  expect(
    row("light").querySelector('[aria-label="Actions for Default light in light theme"]'),
  ).toBeNull();
  await act(async () => menuButton.click());
  const item = (name: string) =>
    [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((i) =>
      i.textContent?.startsWith(name),
    )!;
  await act(async () => item("Rename").click());
  const field = node.querySelector<HTMLInputElement>('input[aria-label="Name of Dusk"]')!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(
      field,
      "Midnight",
    );
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => field.form!.requestSubmit());
  expect(sent).toContainEqual({
    method: "PATCH",
    path: "api/settings/appearance/themes/c-1",
    body: { name: "Midnight" },
  });
  expect(radios("Light theme").map((r) => r.getAttribute("aria-label"))).toContain("Midnight");
  await act(async () =>
    node
      .querySelector<HTMLButtonElement>('[aria-label="Actions for Midnight in light theme"]')!
      .click(),
  );
  await act(async () => item("Delete").click());
  await act(async () =>
    [...document.querySelectorAll<HTMLButtonElement>("dialog button")]
      .find((b) => b.textContent === "Delete")!
      .click(),
  );
  expect(sent).toContainEqual({
    method: "DELETE",
    path: "api/settings/appearance/themes/c-1",
    body: {},
  });
  expect(radios("Light theme").map((r) => r.getAttribute("aria-label"))).toEqual([
    "Default light",
    "Default dark",
  ]);
});

it("disables the theme mode and the thumbnails until the preferences are ready", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=appearance");
  appearanceHarness();
  const answer = vi.mocked(fetch).getMockImplementation()!;
  let release: () => void = () => {};
  const gate = new Promise<void>((resolve) => (release = resolve));
  vi.mocked(fetch).mockImplementation(async (...args) => {
    if (String(args[0]).includes("api/settings/appearance")) await gate;
    return answer(...args);
  });
  await act(async () => root.render(<App />));
  expect(modeButton("Light").disabled).toBe(true);
  expect(modeButton("Dark").disabled).toBe(true);
  expect(radios("Light theme").every((r) => r.disabled)).toBe(true);
  await act(async () => release());
  expect(modeButton("Light").disabled).toBe(false);
  expect(radios("Light theme").every((r) => !r.disabled)).toBe(true);
});

it("opens a custom theme's menu with a right click and with Ctrl+. on its radio, and a built-in's with neither", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=appearance");
  const sent = appearanceHarness();
  await act(async () => root.render(<App />));
  const option = (group: string, name: string) =>
    radio(group, name).closest<HTMLElement>(".theme-option")!;
  const menuItems = () =>
    [...document.querySelectorAll('[role="menu"] [role="menuitem"]')].map((i) => i.textContent);
  const closeMenu = () =>
    act(async () => {
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    });

  // A right click on a built-in keeps the browser's menu.
  const builtin = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  await act(async () => {
    option("Light theme", "Default dark").querySelector(".theme-mini")!.dispatchEvent(builtin);
  });
  expect(builtin.defaultPrevented).toBe(false);
  expect(document.querySelector('[role="menu"]')).toBeNull();

  // On a custom one it opens the ⋯ menu's choices.
  const custom = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  await act(async () => {
    option("Light theme", "Dusk").querySelector(".theme-mini")!.dispatchEvent(custom);
  });
  expect(custom.defaultPrevented).toBe(true);
  expect(menuItems()).toEqual(["Rename", "Delete"]);
  expect(document.querySelector('[role="menu"]')!.getAttribute("aria-label")).toBe(
    "Actions for Dusk in light theme",
  );
  await closeMenu();
  expect(document.querySelector('[role="menu"]')).toBeNull();

  // Ctrl+. with the focus on the radio inside the label.
  const ctrlDot = () =>
    act(async () => {
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: ".", ctrlKey: true, bubbles: true, cancelable: true }),
      );
    });
  radio("Dark theme", "Default light").focus();
  await ctrlDot();
  expect(document.querySelector('[role="menu"]')).toBeNull();
  radio("Dark theme", "Dusk").focus();
  await ctrlDot();
  expect(menuItems()).toEqual(["Rename", "Delete"]);
  // Choosing Delete from it asks first.
  const choose = (name: string) =>
    act(async () =>
      [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')]
        .find((i) => i.textContent === name)!
        .click(),
    );
  await choose("Delete");
  expect(document.querySelector("dialog")?.textContent).toContain("Delete Dusk?");
  expect(sent.some((request) => request.method === "DELETE")).toBe(false);
});

it("shows the ⋯ chip's own rules, and rings the thumbnail outside its theme scope", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=appearance");
  appearanceHarness();
  await act(async () => root.render(<App />));
  const option = radio("Light theme", "Dusk").closest<HTMLElement>(".theme-option")!;
  // The option is a row the shared ⋯ rule keys on, and the ⋯ is not in the label.
  expect(option.hasAttribute("data-list-row")).toBe(true);
  expect(option.querySelector(".row-menu-button")).not.toBeNull();
  // The ring's frame is outside the thumbnail's data-theme-scope.
  const frame = option.querySelector(".theme-mini-frame")!;
  expect(frame.closest("[data-theme-scope]")).toBeNull();
  expect(frame.querySelector("[data-theme-scope]")).not.toBeNull();
});

it("marks the slot in use by the theme mode and the system's mode", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=appearance");
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query.includes("dark"),
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
  const inUse = () => ["light", "dark"].filter((slot) => row(slot).textContent?.includes("in use"));
  appearanceHarness({ theme: "system" });
  await act(async () => root.render(<App />));
  expect(inUse()).toEqual(["dark"]);
  expect(row("dark").hasAttribute("data-in-use")).toBe(true);
  await act(async () => modeButton("Light").click());
  expect(inUse()).toEqual(["light"]);
  expect(row("light").querySelector("h3")!.textContent).toBe("Light theme · in use");
  expect(row("dark").querySelector("h3")!.textContent).toBe("Dark theme");
});

it("draws each theme's miniature on a scoped element with its own base and tokens", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=appearance");
  appearanceHarness({ theme: "light", light_theme: "c-1" });
  await act(async () => root.render(<App />));
  const mini = (group: string, name: string) =>
    radio(group, name).closest("label")!.querySelector<HTMLElement>(".theme-mini")!;
  // Every thumbnail is aria-hidden and scoped to its theme, the chosen one too.
  const dusk = mini("Light theme", "Dusk");
  expect(dusk.hasAttribute("data-theme-scope")).toBe(true);
  expect(dusk.dataset.theme).toBe("dark");
  expect(dusk.style.getPropertyValue("--color-paper")).toBe("#e8eef4");
  expect(dusk.getAttribute("aria-hidden")).toBe("true");
  expect(radio("Light theme", "Dusk").checked).toBe(true);
  const builtin = mini("Light theme", "Default light");
  expect(builtin.dataset.theme).toBe("light");
  expect(builtin.style.getPropertyValue("--color-paper")).toBe("");
  expect(mini("Dark theme", "Default dark").dataset.theme).toBe("dark");
  expect(radio("Dark theme", "Dusk").closest("label")!.title).toBe("Dusk");
});
it("summarises the prompts in the section list and marks outdated ones", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=prompts");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const stubbed = vi.mocked(fetch).getMockImplementation()!;
  const prompt = (id: string, over: object = {}) => ({
    id,
    title: `Prompt ${id}`,
    group: "reviews",
    used_by: "Reviews",
    default_text: "default",
    default_version: "v2",
    custom_text: null,
    based_on: null,
    outdated: false,
    safety_rules: [],
    missing_safety_rules: [],
    ...over,
  });
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).endsWith("api/settings/prompts")
      ? Promise.resolve(
          Response.json({
            prompts: [
              prompt("a", { custom_text: "mine", based_on: "v1", outdated: true }),
              prompt("b"),
            ],
          }),
        )
      : stubbed(...args),
  );
  await act(async () => root.render(<App />));
  const item = node.querySelector('nav[aria-label="Settings sections"] [data-section="prompts"]')!;
  expect(item.textContent).toContain("1 custom");
  expect(item.querySelector('[aria-label="Needs attention"]')).not.toBeNull();
  expect(node.querySelector('[aria-labelledby="settings-prompts-heading"]')!.textContent).toContain(
    "Written for v1; the default is now v2.",
  );
});
it("moves through Settings' sections and their controls from the keyboard", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  await act(async () => root.render(<App />));
  const current = () =>
    node.querySelector<HTMLElement>('nav[aria-label="Settings sections"] [aria-current="page"]')!;
  // Keys pressed where the focus is, as a person's would be.
  const key = (name: string, shiftKey = false) =>
    act(async () => {
      (document.activeElement ?? document.body).dispatchEvent(
        new KeyboardEvent("keydown", { key: name, shiftKey, bubbles: true, cancelable: true }),
      );
    });
  // Shift+J and Shift+K move through the sections.
  await key("J", true);
  expect(location.search).toBe("?page=settings&section=appearance");
  await key("J", true);
  expect(location.search).toBe("?page=settings&section=reviews");
  expect(document.activeElement).toBe(current());
  await key("5");
  expect(location.search).toBe("?page=settings&section=panel");
  await key("K", true);
  await key("ArrowUp", true);
  expect(location.search).toBe("?page=settings&section=reviews");
  // j goes into the section, where j and k step through its controls.
  await key("j");
  const automatic = node.querySelector<HTMLSelectElement>("#review-automatic")!;
  expect(document.activeElement).toBe(automatic);
  // In a select, letters pick an option rather than move.
  // With automatic reviews never, there is no choice of pull requests.
  await choose(automatic, "never");
  expect(node.querySelector("#review-pull-requests")).toBeNull();
  // A select keeps letters for picking, so Shift+J moves the section from
  // outside it.
  automatic.blur();
  // Shift+J moves the section.
  await key("J", true);
  expect(location.search).toBe("?page=settings&section=fixes");
  expect(document.activeElement).toBe(current());
  await key("K", true);
  // Escape goes back to the list; Enter goes in again.
  const again = node.querySelector<HTMLSelectElement>("#review-automatic")!;
  again.focus();
  // A select keeps Escape to close its list, so leave it first.
  again.blur();
  await key("Escape");
  expect(document.activeElement).toBe(current());
  expect(current().textContent).toContain("Reviews");
  expect(location.search).toBe("?page=settings&section=reviews");
  await key("Enter");
  expect(document.activeElement).toBe(again);
});
it("names the model a job ran, the one its calls reported for the agent's default", () => {
  const attempts = [{ model: "" }, { model: "claude-opus-5-5" }] as NonNullable<
    Job["accounting"]
  >["attempts"];
  const job = (model: string, accounting?: Job["accounting"]) => ({ model, accounting }) as Job;
  expect(jobModel(job("gpt-6-luna"))).toBe("gpt-6-luna");
  expect(jobModel(job("", { usage: {} as never, charged_tokens: 0, attempts }))).toBe(
    "claude-opus-5-5",
  );
  expect(jobModel(job(""))).toBe("");
});
it("edits the environment agents run with and shows server errors inline", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "auto",
    model: "",
    agent_env: { GIT_CONFIG_GLOBAL: "~/.gitconfig-agent" },
    agent_env_source: "file",
  });
  await act(async () => root.render(<App />));
  const section = () => node.querySelector('[aria-labelledby="agent-env-heading"]')!;
  const save = () =>
    [...section().querySelectorAll("button")].find((b) => b.textContent === "Save environment")!;
  const add = () =>
    [...section().querySelectorAll("button")].find((b) => b.textContent === "Add variable")!;
  const type = async (input: HTMLInputElement, value: string) =>
    act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  const names = () =>
    section().querySelectorAll<HTMLInputElement>('input[aria-label="Variable name"]');
  const inputs = () => section().querySelectorAll<HTMLInputElement>("input");
  expect(section().textContent).toContain("[agent_env]");
  expect(names()[0]!.value).toBe("GIT_CONFIG_GLOBAL");
  expect(save().disabled).toBe(true);
  await act(async () => add().click());
  await type(names()[1]!, "1BAD");
  expect(section().textContent).toContain("not starting with a digit");
  expect(save().disabled).toBe(true);
  await type(names()[1]!, "GIT_CONFIG_GLOBAL");
  expect(section().textContent).toContain("Another row has this name");
  await type(names()[1]!, "EDITOR");
  await type(inputs()[3]!, "$HOME/bin/edit");
  expect(save().disabled).toBe(false);
  await act(async () => save().click());
  expect(puts).toContainEqual({
    path: "/s/test-ns/api/settings/agent-env",
    body: { agent_env: { GIT_CONFIG_GLOBAL: "~/.gitconfig-agent", EDITOR: "$HOME/bin/edit" } },
  });
  expect(section().textContent).toContain("Saved.");
  expect(save().disabled).toBe(true);
  // A refusal from the server stays by the form.
  const accepted = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).endsWith("api/settings/agent-env")
      ? Promise.resolve(Response.json({ message: "GIT_DIR cannot be set" }, { status: 400 }))
      : accepted(...args),
  );
  await act(async () => add().click());
  await type(names()[2]!, "GIT_DIR");
  await act(async () => save().click());
  expect(section().textContent).toContain("GIT_DIR cannot be set");
});
it("sets how many jobs run at once and puts it back when refused", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "auto",
    model: "",
    job_concurrency: 4,
  });
  await act(async () => root.render(<App />));
  const select = () => node.querySelector<HTMLSelectElement>("#job-concurrency")!;
  expect(select().value).toBe("4");
  expect([...select().options].map((o) => o.value)).toEqual(["1", "2", "3", "4"]);
  await choose(select(), "2");
  expect(puts).toContainEqual({
    path: "/s/test-ns/api/settings/job-concurrency",
    body: { job_concurrency: 2 },
  });
  expect(select().value).toBe("2");
  const accepted = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).endsWith("api/settings/job-concurrency")
      ? Promise.resolve(Response.json({ message: "settings unavailable" }, { status: 500 }))
      : accepted(...args),
  );
  await choose(select(), "1");
  expect(select().value).toBe("2");
  expect(node.textContent).toContain("settings unavailable");
});
it("sets the time limits of reviews, fixes and sessions and puts one back when refused", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "auto",
    model: "",
    review_time_limit_minutes: 10,
    run_time_limit_minutes: 25,
  });
  await act(async () => root.render(<App />));
  const review = () => node.querySelector<HTMLSelectElement>("#review-time-limit")!;
  const run = () => node.querySelector<HTMLSelectElement>("#run-time-limit")!;
  const session = () => node.querySelector<HTMLSelectElement>("#session-time-limit")!;
  expect(review().value).toBe("10");
  // The session panel has no limit by default, which only its row offers.
  expect(session().value).toBe("0");
  expect(session().selectedOptions[0]?.textContent).toBe("No limit");
  expect([...run().options].map((o) => o.value)).not.toContain("0");
  // A limit the list does not offer, such as one from the config file, is kept.
  expect(run().value).toBe("25");
  expect([...run().options].map((o) => o.value)).toContain("25");
  await choose(review(), "20");
  expect(puts).toContainEqual({
    path: "/s/test-ns/api/settings/time-limits",
    body: {
      review_time_limit_minutes: 20,
      run_time_limit_minutes: 25,
      session_time_limit_minutes: 0,
    },
  });
  expect(review().value).toBe("20");
  await choose(session(), "60");
  expect(puts).toContainEqual({
    path: "/s/test-ns/api/settings/time-limits",
    body: {
      review_time_limit_minutes: 20,
      run_time_limit_minutes: 25,
      session_time_limit_minutes: 60,
    },
  });
  expect(session().value).toBe("60");
  const accepted = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).endsWith("api/settings/time-limits")
      ? Promise.resolve(Response.json({ message: "settings unavailable" }, { status: 500 }))
      : accepted(...args),
  );
  await choose(run(), "60");
  expect(run().value).toBe("25");
  expect(node.textContent).toContain("settings unavailable");
});
it("sets automatic reviews per repository, with no daily cap", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic();
  await act(async () => root.render(<App />));
  expect(node.textContent).not.toContain("Automatic generation is paused");
  expect(node.textContent).not.toMatch(/daily cap/i);
  const region = await openRepository();
  const mode = region.querySelector<HTMLSelectElement>("select")!;
  expect(mode.value).toBe("default");
  expect(mode.options[0]!.textContent).toBe("Global setting (on)");
  // It saves as it changes, as Settings does.
  await act(async () => {
    mode.value = "off";
    mode.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(puts).toContainEqual({
    path: "/s/test-ns/api/repositories/acme/demo/settings",
    body: { automatic: false, decisions: null },
  });
  // The page stays, and says so.
  expect(location.search).toBe("?page=repositories&repository=acme%2Fdemo");
  expect(
    node.querySelector('[aria-label="Repository acme/demo"] .settings-saved')!.textContent,
  ).toBe("Saved");
});
it("turns decision capture off for one repository", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic();
  await act(async () => root.render(<App />));
  const region = await openRepository();
  const toggle = region.querySelector<HTMLInputElement>('input[role="switch"]')!;
  // On by default.
  expect(toggle.checked).toBe(true);
  await act(async () => toggle.click());
  expect(puts.at(-1)!.body).toMatchObject({ decisions: false });
});
it("shows a repository's decision capture turned off", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic({ ...demoClone, settings: { ...demoClone.settings, decisions: false } });
  await act(async () => root.render(<App />));
  const region = await openRepository();
  expect(region.querySelector<HTMLInputElement>('input[role="switch"]')!.checked).toBe(false);
});
it("keeps a repository's pinned tile types when another control saves", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic({
    ...demoClone,
    settings: { ...demoClone.settings, tiles: { types: ["schema_change"] } },
  });
  await act(async () => root.render(<App />));
  const region = await openRepository();
  expect(region.querySelector("#repository-tile-text")).toBeNull();
  await act(async () => region.querySelector<HTMLInputElement>('input[role="switch"]')!.click());
  // The daemon keeps the stored tile settings a save leaves out.
  expect(puts.at(-1)!.body).toEqual({ automatic: null, decisions: false });
});
it("shows a saved extraction model the agent ignores, and lets it be replaced", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: {
      enabled: true,
      backend: "",
      model: "claude-sonnet-5-5",
      effective_backend: "codex",
      effective_model: "gpt-6-luna",
      model_ignored: true,
    },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  expect(section.querySelector<HTMLInputElement>('input[aria-label="Custom model"]')!.value).toBe(
    "claude-sonnet-5-5",
  );
  expect(section.textContent).toContain("Codex doesn't use claude-sonnet-5-5");
  // Choosing the default saves none, so extraction follows the agent.
  await choose(section.querySelector<HTMLSelectElement>("#decisions-model")!, "gpt-6-luna");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: true, backend: "", model: "", effort: "" },
  });
});
it("says when the harness extraction uses could not be determined in time", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic(demoClone, automaticOverview, {
    backend: "auto",
    model: "",
    decisions: {
      enabled: true,
      backend: "",
      model: "",
      effective_backend: "",
      backend_undetermined: true,
      effective_model: "",
      model_ignored: false,
    },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  expect(section.textContent).toContain("could not be determined");
  expect(section.textContent).not.toContain("No agent that can extract");
});
it("saves the data extraction switch and model as they change", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: { enabled: true, backend: "", model: "", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const section = () => node.querySelector('[aria-labelledby="decisions-heading"]')!;
  const model = () => section().querySelector<HTMLSelectElement>("#decisions-model")!;
  expect(model().value).toBe("gpt-6-luna");
  expect(section().textContent).toContain("never tool output or file contents");
  await choose(model(), "gpt-6.1-sol");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: true, backend: "", model: "gpt-6.1-sol", effort: "" },
  });
  await act(async () => section().querySelector<HTMLInputElement>("#decisions-enabled")!.click());
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: false, scope: true, backend: "", model: "gpt-6.1-sol", effort: "" },
  });
  expect(model().disabled).toBe(true);
});
it("chooses the data extraction agent apart from the reviews'", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: { enabled: true, backend: "", model: "gpt-6.1-sol", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  const agent = section.querySelector<HTMLSelectElement>("#decisions-agent")!;
  expect(agent.selectedOptions[0]!.textContent).toBe("Same as reviews (Codex)");
  expect([...agent.options].map((o) => o.value)).toEqual(["", "claude", "codex"]);
  // A new agent starts over at its default model, which is saved as none.
  await choose(agent, "claude");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: true, backend: "claude", model: "", effort: "" },
  });
  expect(section.querySelector<HTMLSelectElement>("#decisions-model")!.value).toBe(
    "claude-haiku-5-5",
  );
});
it("chooses a Claude Code configuration directory for extraction with its own agent", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    default_claude_config_dir: "/home/dev/.claude",
    claude_config_dirs: ["/home/dev/.claude", "/home/dev/.claude.personal"],
    home: "/home/dev",
    decisions: { enabled: true, backend: "", model: "", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  // While extraction follows the reviews' agent, it follows their directory.
  expect(section.querySelector("#decisions-claude-config-dir")).toBeNull();
  await choose(section.querySelector<HTMLSelectElement>("#decisions-agent")!, "claude");
  expect(puts.at(-1)!.body).not.toHaveProperty("claude_config_dir");
  const advanced = section.querySelector<HTMLDetailsElement>("details.settings-advanced")!;
  expect(advanced.open).toBe(false);
  const select = section.querySelector<HTMLSelectElement>("#decisions-claude-config-dir")!;
  expect([...select.options].map((o) => o.textContent)).toEqual([
    "Default",
    "~/.claude.personal",
    "Another directory…",
  ]);
  await choose(select, "/home/dev/.claude.personal");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: {
      enabled: true,
      scope: true,
      backend: "claude",
      model: "",
      effort: "",
      claude_config_dir: "/home/dev/.claude.personal",
    },
  });
  // Codex has no such directory.
  await choose(section.querySelector<HTMLSelectElement>("#decisions-agent")!, "codex");
  expect(section.querySelector("#decisions-claude-config-dir")).toBeNull();
});
it("goes back to the reviews' agent from a chosen one", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: { enabled: true, backend: "claude", model: "", effective_backend: "claude" },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  const agent = section.querySelector<HTMLSelectElement>("#decisions-agent")!;
  expect(agent.value).toBe("claude");
  await choose(agent, "");
  // The empty backend is sent, not left out, so the daemon clears the saved one.
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: true, backend: "", model: "", effort: "" },
  });
  expect(agent.value).toBe("");
});
it("saves a reasoning effort per use case", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    effort: "max",
    decisions: { enabled: true, backend: "", model: "", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const effort = (label: string) =>
    node.querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!;
  // A saved level the list doesn't offer still shows as chosen.
  expect(effort("Review reasoning effort").selectedOptions[0]!.textContent).toBe("Max effort");
  const pick = (label: string, value: string) => choose(effort(label), value);
  await pick("Review reasoning effort", "high");
  expect(puts.at(-1)!.body).toMatchObject({ backend: "codex", effort: "high" });
  await pick("Extraction reasoning effort", "low");
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: true, backend: "", model: "", effort: "low" },
  });
  await pick("Review reasoning effort", "");
  expect(puts.at(-1)!.body).toMatchObject({ effort: "" });
  // Only Claude Code and Codex can be chosen for reviews.
  expect(
    [...node.querySelector<HTMLSelectElement>("#review-agent")!.options].map((o) => o.value),
  ).toEqual(["claude", "codex"]);
});
it("offers a fix effort only with a fix agent of its own", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=fixes");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, { backend: "claude", model: "" });
  await act(async () => root.render(<App />));
  expect(node.querySelector('[aria-label="Fix reasoning effort"]')).toBeNull();
  await choose(node.querySelector<HTMLSelectElement>("#fix-agent")!, "codex");
  await choose(
    node.querySelector<HTMLSelectElement>('select[aria-label="Fix reasoning effort"]')!,
    "medium",
  );
  expect(puts.at(-1)!.body).toEqual({
    fix_backend: "codex",
    fix_model: "",
    fix_effort: "medium",
  });
  // Following the reviews again drops the fix effort with the agent.
  await choose(node.querySelector<HTMLSelectElement>("#fix-agent")!, "");
  expect(puts.at(-1)!.body).toEqual({ fix_backend: "", fix_model: "", fix_effort: "" });
});
it("chooses the unit reviews' agent and model, following the reviews' until chosen", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "claude",
    model: "claude-sonnet-5-5",
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="settings-units-heading"]')!;
  const agent = section.querySelector<HTMLSelectElement>("#unit-agent")!;
  // The default follows the reviews' agent and model, with no model of its own.
  expect(agent.value).toBe("");
  expect(agent.selectedOptions[0]!.textContent).toBe("Same as reviews (Claude Sonnet 5.5)");
  expect(section.querySelector("#unit-model")).toBeNull();
  await choose(agent, "claude");
  await choose(section.querySelector<HTMLSelectElement>("#unit-model")!, "claude-opus-5-5");
  await choose(
    section.querySelector<HTMLSelectElement>('select[aria-label="Unit review reasoning effort"]')!,
    "high",
  );
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/automatic",
    body: { unit_backend: "claude", unit_model: "claude-opus-5-5", unit_effort: "high" },
  });
  // Following the reviews again drops the model and effort with the agent.
  await choose(agent, "");
  expect(puts.at(-1)!.body).toEqual({ unit_backend: "", unit_model: "", unit_effort: "" });
});
it("shows a unit agent with no model of its own at the agent's default", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "claude",
    model: "claude-sonnet-5-5",
    unit_backend: "codex",
    unit_model: "",
  });
  await act(async () => root.render(<App />));
  const model = node.querySelector<HTMLSelectElement>("#unit-model")!;
  expect(model.value).toBe("");
  expect(model.selectedOptions[0]!.textContent).toBe("Agent default");
  expect(node.querySelector('[aria-label="Custom model"]')).toBeNull();
  await choose(model, "gpt-6.1-sol");
  await choose(model, "");
  expect(puts.at(-1)!.body).toEqual({ unit_backend: "codex", unit_model: "", unit_effort: "" });
});
it("turns session goal extraction off and on, only while capture is on", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: { enabled: true, backend: "", model: "", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const goals = () => node.querySelector<HTMLInputElement>("#decisions-scope")!;
  // Absent, as from an older daemon, is on.
  expect(goals().checked).toBe(true);
  expect(goals().closest(".settings-row")!.textContent).toContain(
    "Turned off, session units come only from the goals already read, and new sessions get none.",
  );
  await act(async () => goals().click());
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: false, backend: "", model: "", effort: "" },
  });
  expect(goals().checked).toBe(false);
  await act(async () => node.querySelector<HTMLInputElement>("#decisions-enabled")!.click());
  expect(goals().disabled).toBe(true);
  expect(puts.at(-1)!.body).toMatchObject({ enabled: false, scope: false });
});
it("says when the reviews' agent cannot extract", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic(demoClone, automaticOverview, {
    backend: "cursor-agent",
    model: "composer-2.5",
    decisions: { enabled: true, backend: "", model: "", effective_backend: "cursor-agent" },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  expect(section.textContent).toContain("Cursor Agent, which can't extract");
  expect(section.querySelector("#decisions-model")).toBeNull();
});
it("types a custom data extraction model", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: { enabled: true, backend: "", model: "", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  await choose(section.querySelector<HTMLSelectElement>("#decisions-model")!, "\u0000custom");
  const count = puts.length;
  const custom = section.querySelector<HTMLInputElement>('input[aria-label="Custom model"]')!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(
      custom,
      "gpt-6-custom",
    );
    custom.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(puts.length).toBe(count);
  await act(async () => custom.dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
  expect(puts.at(-1)).toEqual({
    path: "/s/test-ns/api/settings/decisions",
    body: { enabled: true, scope: true, backend: "", model: "gpt-6-custom", effort: "" },
  });
});
it("puts the saved data extraction model back when the custom field is left empty", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic(demoClone, automaticOverview, {
    backend: "codex",
    model: "gpt-6.1-sol",
    decisions: { enabled: true, backend: "", model: "gpt-6-custom", effective_backend: "codex" },
  });
  await act(async () => root.render(<App />));
  const section = node.querySelector('[aria-labelledby="decisions-heading"]')!;
  const custom = section.querySelector<HTMLInputElement>('input[aria-label="Custom model"]')!;
  expect(custom.value).toBe("gpt-6-custom");
  const count = puts.length;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(custom, " ");
    custom.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => custom.dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
  expect(puts.length).toBe(count);
  expect(custom.value).toBe("gpt-6-custom");
});
/** Opens a repository's page from its row and returns it. */
async function openRepository(name = "acme/demo") {
  await act(async () =>
    node.querySelector<HTMLAnchorElement>(`a[aria-label="Settings for ${name}"]`)!.click(),
  );
  return node.querySelector(`[aria-label="Repository ${name}"]`)!;
}
it("offers GitHub repositories only, with no local folder fallback", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).startsWith("/s/test-ns/api/github/repositories")
      ? Promise.resolve(Response.json({ repositories: [] }))
      : original(...args),
  );
  await act(async () => root.render(<App />));
  await act(async () =>
    [...node.querySelectorAll("button")]
      .find((b) => b.textContent?.startsWith("Add repositories"))!
      .click(),
  );
  expect(node.querySelector(".repository-picker")).not.toBeNull();
  expect(node.textContent).not.toContain("local folder");
  expect(node.querySelector('input[placeholder="/path/to/a/local/clone"]')).toBeNull();
});
it("saves a repository's automatic choice as explicit null when automatic settings are unavailable", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  const puts = stubAutomatic({
    ...demoClone,
    settings: { automatic: null },
  });
  const stubbed = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]) === "/s/test-ns/api/automatic"
      ? Promise.resolve(new Response("{}", { status: 500 }))
      : stubbed(...args),
  );
  await act(async () => root.render(<App />));
  const region = await openRepository();
  expect(region.querySelector("#repository-automatic")).toBeNull();
  await act(async () => region.querySelector<HTMLInputElement>('input[role="switch"]')!.click());
  expect(puts).toContainEqual({
    path: "/s/test-ns/api/repositories/acme/demo/settings",
    body: { automatic: null, decisions: false },
  });
});
it("shows a repository set to On as paused while the global switch is off", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic(
    { ...demoClone, settings: { ...demoClone.settings, automatic: true } },
    {
      enabled: false,
      repositories: [
        {
          repository: "acme/demo",
          enabled: false,
          pending: 0,
        },
      ],
    },
  );
  await act(async () => root.render(<App />));
  const region = await openRepository();
  const mode = region.querySelector<HTMLSelectElement>("select")!;
  expect(mode.value).toBe("on");
  expect(mode.selectedOptions[0]!.textContent).toBe("On (paused by the global switch)");
  expect(region.textContent).toContain(
    "Paused by the global switch, although this repository is set to On.",
  );
});
it("shows a job's pull request title, when it started and how long it took", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=jobs");
  entries = [entry(1)];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).startsWith("/s/test-ns/api/jobs")
      ? Promise.resolve(
          Response.json({
            jobs: [
              {
                id: "done",
                clone: "clone",
                repository: "acme/demo",
                pr: 1,
                state: "completed",
                phase: "finished",
                calls: 3,
                tokens: 10,
                repairs: 1,
                actual_cost_usd: null,
                created_at: "2026-10-20T10:00:00Z",
                started_at: "2026-10-20T10:01:00Z",
                updated_at: "2026-10-20T10:05:30Z",
              },
              {
                id: "gone",
                clone: "clone",
                repository: "acme/demo",
                pr: 9,
                state: "cancelled",
                phase: "finished",
                calls: 0,
                tokens: 0,
                repairs: 0,
                actual_cost_usd: null,
                created_at: "2026-10-20T10:00:00Z",
                updated_at: "2026-10-20T10:02:00Z",
              },
            ],
          }),
        )
      : original(...args),
  );
  await act(async () => root.render(<App />));
  const done = node.querySelector("#job-done")!;
  expect(done.querySelector(".local-job-type")!.textContent).toBe("Review");
  expect(done.querySelector(".local-job-repository")!.textContent).toBe("acme/demo");
  expect(done.querySelector(".local-job-title")!.textContent).toBe("#1 Change 1");
  expect(done.querySelector(".local-job-timing")!.textContent).toMatch(/^Started .+Took 4m 30s$/);
  expect(done.textContent).not.toContain("calls");
  // A job of a pull request baum no longer lists shows its number; one
  // cancelled in the queue never ran.
  const gone = node.querySelector("#job-gone")!;
  expect(gone.querySelector(".local-job-title")!.textContent).toBe("#9");
  expect(gone.querySelector(".local-job-timing")!.textContent).toMatch(/^Queued /);
  expect(gone.querySelector(".local-job-timing")!.textContent).not.toContain("Took");
});
it("marks automatically started jobs in the jobs list", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=jobs");
  const original = vi.mocked(fetch).getMockImplementation()!;
  const job = (id: string, automatic: boolean, trigger?: string) => ({
    id,
    clone: "clone",
    repository: "acme/demo",
    pr: 1,
    state: "queued",
    phase: "queued",
    calls: 0,
    tokens: 0,
    repairs: 0,
    actual_cost_usd: null,
    automatic,
    trigger,
  });
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).startsWith("/s/test-ns/api/jobs")
      ? Promise.resolve(
          Response.json({
            jobs: [
              job("a", true, "new_head"),
              job("b", true, "review_requested"),
              job("d", true, "ready_for_review"),
              job("e", true, "retry"),
              job("c", false),
            ],
          }),
        )
      : original(...args),
  );
  await act(async () => root.render(<App />));
  const text = node.textContent ?? "";
  expect(text).toContain("Started automatically because new commits were pushed");
  expect(text).toContain("Started automatically because your review was requested");
  expect(text).toContain(
    "Started automatically because the pull request was marked ready for review",
  );
  expect(text).toContain(
    "Started automatically again: the daemon stopped during the previous automatic run",
  );
  expect(text.match(/Started automatically/g)).toHaveLength(4);
  expect([...node.querySelectorAll(".local-job-row")].map((row) => row.id)).toEqual([
    "job-c",
    "job-e",
    "job-d",
    "job-b",
    "job-a",
  ]);
});
it("shows a review that kept the saved review as a neutral outcome in the jobs list", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=jobs");
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).startsWith("/s/test-ns/api/jobs")
      ? Promise.resolve(
          Response.json({
            jobs: [
              {
                id: "k",
                clone: "clone",
                repository: "acme/demo",
                pr: 1,
                state: "completed",
                phase: "finished",
                reason: "no_significant_change",
                summary: "Only a typo in a comment changed.\n\nMore detail.",
                calls: 1,
                tokens: 10,
                repairs: 0,
                actual_cost_usd: null,
              },
            ],
          }),
        )
      : original(...args),
  );
  await act(async () => root.render(<App />));
  const row = node.querySelector("#job-k")!;
  expect(row.querySelector(".local-job-state")!.textContent).toBe("Review still applies");
  expect(row.textContent).toContain("The new commits don't change what the review says");
  expect(row.textContent).toContain("Only a typo in a comment changed.");
  expect(row.textContent).not.toContain("More detail.");
  expect(row.querySelector(".local-job-state.failed")).toBeNull();
});
it("names a feature build by its repository in the jobs list", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=jobs");
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).startsWith("/s/test-ns/api/jobs")
      ? Promise.resolve(
          Response.json({
            jobs: [
              {
                id: "build",
                clone: "clone",
                repository: "acme/demo",
                pr: 0,
                kind: "feature_build",
                state: "running",
                phase: "placing",
                calls: 3,
                tokens: 0,
                repairs: 0,
                actual_cost_usd: null,
              },
            ],
          }),
        )
      : original(...args),
  );
  await act(async () => root.render(<App />));
  const row = node.querySelector("#job-build")!;
  expect(row.querySelector(".local-job-type")!.textContent).toBe("Feature build");
  expect(row.querySelector(".local-job-title")!.textContent).toBe("acme/demo");
  expect(row.querySelector(".local-job-title")!.getAttribute("href")).toBe(
    "/s/test-ns/?page=jobs&job=build",
  );
  expect(row.textContent).not.toContain("#0");
});
it("shows a diagnostics error with a retry that recovers", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=diagnostics");
  let ok = false;
  const calls = stubDiagnostics(async () =>
    ok
      ? Response.json({ local: true, report: diagnosticsReport })
      : new Response("boom", { status: 504 }),
  );
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Local request failed (504): boom");
  ok = true;
  const retry = [...node.querySelectorAll("button")].find((b) => b.textContent === "Retry")!;
  await act(async () => retry.click());
  expect(calls.count).toBe(2);
  expect(node.textContent).not.toContain("boom");
  expect(node.textContent).toContain("Fix: Connect GitHub in baum Settings.");
});

it("marks signed-out agents in desktop Settings and says how to sign in", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const agent = { detected: true, installed: true, enabled: true, plugin: "baum@baum" };
  const view = {
    first_run: false,
    command: {
      installed: true,
      target: "/app/baum",
      plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
    },
    hooks: {
      agents: [
        { ...agent, agent: "codex", name: "Codex", signed_in: false },
        { ...agent, agent: "claude-code", name: "Claude Code", signed_in: true },
      ],
    },
  };
  const invoke = vi.fn(async (command: string) =>
    command === "setup_state" ? view : { ok: true, lines: [] },
  );
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const reviews = () => node.querySelector('[aria-labelledby="settings-reviews-heading"]')!;
    const select = node.querySelector<HTMLSelectElement>("#review-agent")!;
    expect([...select.options].map((o) => o.textContent)).toEqual([
      "Claude Code",
      "Codex (not signed in)",
    ]);
    expect(reviews().querySelector(".settings-caution")).toBeNull();
    await choose(select, "codex");
    expect(reviews().textContent).toContain(
      "Codex isn't signed in, so reviews will fail. Run codex login in a terminal.",
    );
    // A fix agent of its own gets the same warning.
    await act(async () =>
      node.querySelector<HTMLButtonElement>('button[data-section="fixes"]')!.click(),
    );
    const fixes = () => node.querySelector('[aria-labelledby="settings-fixes-heading"]')!;
    expect(fixes().querySelector(".settings-caution")).toBeNull();
    await choose(node.querySelector<HTMLSelectElement>("#fix-agent")!, "codex");
    expect(fixes().textContent).toContain("Codex isn't signed in, so fixes will fail.");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("marks agents that aren't installed in desktop Settings' pickers", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic();
  const agent = { detected: true, installed: true, enabled: true, plugin: "baum@baum" };
  const view = {
    first_run: false,
    command: {
      installed: true,
      target: "/app/baum",
      plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
    },
    hooks: {
      agents: [
        { ...agent, agent: "codex", name: "Codex", detected: false, installed: false },
        { ...agent, agent: "claude-code", name: "Claude Code", signed_in: true },
      ],
    },
  };
  const invoke = vi.fn(async (command: string) =>
    command === "setup_state" ? view : { ok: true, lines: [] },
  );
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const units = () => node.querySelector('[aria-labelledby="settings-units-heading"]')!;
    const select = units().querySelector<HTMLSelectElement>("#unit-agent")!;
    expect([...select.options].map((o) => o.textContent).slice(1)).toEqual([
      "Claude Code",
      "Codex (not installed)",
    ]);
    expect(units().querySelector(".settings-caution")).toBeNull();
    await choose(select, "codex");
    expect(units().textContent).toContain(
      "Codex isn't installed on this computer, so unit reviews will fail. Install it, or choose another agent.",
    );
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("manages CLI and hooks inline in desktop Settings", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings");
  const view = {
    first_run: false,
    command: {
      installed: false,
      target: "/app/baum",
      plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
    },
    hooks: {
      agents: [
        {
          agent: "codex",
          name: "Codex",
          detected: true,
          installed: false,
          enabled: false,
          plugin: "baum@baum",
        },
        {
          agent: "claude-code",
          name: "Claude Code",
          detected: true,
          installed: true,
          enabled: true,
          plugin: "baum@baum",
          version: "1.0.0",
          latest: "1.2.1",
          update_available: true,
        },
      ],
    },
  };
  const invoke = vi.fn(async (command: string) =>
    command === "setup_state" ? view : { ok: true, lines: ["Installed"] },
  );
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const click = async (label: string) => {
      const button = [...node.querySelectorAll("button")].find((b) => b.textContent === label);
      expect(button).toBeTruthy();
      await act(async () => button!.click());
    };
    // Connections marks the agent hooks needing attention.
    expect(
      node.querySelector('[data-section="connections"] [aria-label="Needs attention"]'),
    ).not.toBeNull();
    await act(async () =>
      node.querySelector<HTMLButtonElement>('button[data-section="connections"]')!.click(),
    );
    expect(location.search).toBe("?page=settings&section=connections");
    await click("Connect Codex");
    expect(invoke).toHaveBeenCalledWith("install_hooks", { agent: "codex" });
    // A connected agent updates in place; one not yet connected has nothing to update.
    expect(node.textContent).toContain("Plugin 1.0.0");
    expect(node.querySelector('button[aria-label="Update Codex hooks"]')).toBeNull();
    await act(async () =>
      node
        .querySelector<HTMLButtonElement>('button[aria-label="Update Claude Code hooks"]')!
        .click(),
    );
    expect(invoke).toHaveBeenCalledWith("update_hooks", { agent: "claude-code" });
    // While the refreshed status still offers a newer plugin, it stays, labelled as before.
    expect(node.querySelector('button[aria-label="Update Claude Code hooks"]')!.textContent).toBe(
      "Update",
    );
    const computer = [...node.querySelectorAll("nav button")].find((b) =>
      b.textContent!.startsWith("This computer"),
    )!;
    await act(async () => (computer as HTMLButtonElement).click());
    await click("Install baum CLI");
    expect(invoke).toHaveBeenCalledWith("install_command", {});
    expect(location.search).toBe("?page=settings&section=computer");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("opens agent hooks from the Codex warning in desktop Settings", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.stubGlobal(
    "fetch",
    vi.fn((path: string) =>
      path.endsWith("/api/agent-hooks/codex")
        ? Promise.resolve(Response.json({ state: "missing" }))
        : original(path),
    ),
  );
  const agent = { detected: true, installed: true, enabled: true, plugin: "baum@baum" };
  const view = {
    first_run: false,
    command: { installed: true },
    hooks: {
      agents: [
        { ...agent, agent: "claude-code", name: "Claude Code", version: "1.2.1", latest: "1.2.1" },
        // The plugin is current, but Codex reports hooks missing.
        {
          ...agent,
          agent: "codex",
          name: "Codex",
          version: "1.2.1",
          latest: "1.2.1",
          trust: { state: "missing" },
        },
      ],
    },
  };
  const invoke = vi.fn(async () => view);
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const open = [...node.querySelectorAll(".local-notice button")].find(
      (b) => b.textContent === "Open agent hooks",
    ) as HTMLButtonElement;
    expect(open).toBeTruthy();
    await act(async () => open.click());
    expect(location.search).toBe("?page=settings&section=connections");
    expect(node.querySelector("#hooks-heading")).not.toBeNull();
    // Update shows only where it would change something.
    expect(node.querySelector('button[aria-label="Update Claude Code hooks"]')).toBeNull();
    expect(node.querySelector('button[aria-label="Update Codex hooks"]')).not.toBeNull();
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("offers the desktop-setup command in desktop Settings for an agent that is too old", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=connections");
  const writeText = vi.fn(async (_: string) => {});
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  const command = "'/home/user/.local/share/ai.baum/bin/baum' desktop-setup";
  const view = {
    first_run: false,
    home: "/home/user",
    command: { installed: true },
    hooks: {
      agents: [
        {
          agent: "codex",
          name: "Codex",
          detected: true,
          installed: false,
          enabled: false,
          plugin: "baum@baum",
          cli_path: "/usr/local/bin/codex",
          cli_version: "0.128.0",
          minimum_version: "0.156.1",
          supported: false,
        },
        {
          agent: "claude-code",
          name: "Claude Code",
          detected: false,
          installed: false,
          enabled: false,
          plugin: "baum@baum",
        },
      ],
    },
    terminal_setup: command,
  };
  const invoke = vi.fn(async () => view);
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const panel = node.querySelector('[aria-labelledby="hooks-heading"]')!;
    expect(panel.textContent).toContain("Needs a newer version");
    expect(panel.textContent).toContain(
      "Codex 0.128.0 (/usr/local/bin/codex) is older than 0.156.1, which baum needs.",
    );
    // A missing agent's badge is short; its sentence shows once, below it.
    expect(panel.textContent).toContain("Not found");
    expect(panel.textContent!.split("Claude Code isn't on your PATH").length).toBe(2);
    // Connecting would run the old Codex's plugin commands.
    expect(
      [...panel.querySelectorAll("button")].some((b) => b.textContent === "Connect Codex"),
    ).toBe(false);
    // The command is shown as is: `~` would not expand inside its quotes.
    expect(panel.querySelector("#terminal-setup-command")!.textContent).toBe(command);
    const copy = panel.querySelector<HTMLButtonElement>(
      '#terminal-setup button[aria-label="Copy the command"]',
    )!;
    await act(async () => copy.click());
    expect(writeText).toHaveBeenCalledWith(command);
    expect(copy.textContent).toBe("Copied");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("says in desktop Settings when neither Claude Code nor Codex is installed", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  stubDiagnostics(async () => Response.json({ local: true, report: diagnosticsReport }));
  stubAutomatic(demoClone, automaticOverview, { backend: "auto", model: "" });
  const invoke = vi.fn(async () => ({
    first_run: false,
    command: {
      installed: false,
      target: "/app/baum",
      plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
    },
    hooks: { agents: [] },
  }));
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const section = node.querySelector('[aria-labelledby="settings-reviews-heading"]')!;
    expect(section.parentElement!.textContent).toContain(
      "Neither Claude Code nor Codex is installed on this computer",
    );
    expect(
      [...section.querySelector<HTMLSelectElement>("#review-agent")!.options].map((o) => o.value),
    ).toEqual(["claude", "codex"]);
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("offers the desktop-setup command in setup when no agent is found", async () => {
  const writeText = vi.fn(async (_: string) => {});
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  const command = "'/home/user/.local/share/ai.baum/bin/baum' desktop-setup";
  const settings = {
    backend: "",
    model: "",
    automatic: true,
    pull_requests: "both" as const,
  };
  const form = (detectionError: string | null) => (
    <ReviewSettingsForm
      settings={settings}
      disabled={false}
      onChange={() => {}}
      available={[]}
      detectionError={detectionError}
      terminal={{
        text: "Already installed? Run this in your terminal, then check again:",
        command,
      }}
    />
  );
  await act(async () => root.render(form(null)));
  const box = node.querySelector("#agent-installation")!;
  expect(box.textContent).toContain("Install an agent to continue");
  expect(box.querySelector("#terminal-setup")!.textContent).toContain(
    "Already installed? Run this in your terminal, then check again:",
  );
  await act(async () =>
    box.querySelector<HTMLButtonElement>('button[aria-label="Copy the command"]')!.click(),
  );
  expect(writeText).toHaveBeenCalledWith(command);
  // When baum could not check, retrying comes first.
  await act(async () => root.render(form("status failed")));
  expect(node.querySelector("#terminal-setup")).toBeNull();
});

it("sets the desktop window's zoom in Settings and follows the shortcuts", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  const invoke = vi.fn(async (command: string, args?: { level: number }) => {
    if (command === "zoom_state") return { level: 1, levels: [0.9, 1, 1.25] };
    if (command === "set_zoom") return args!.level;
    return {
      first_run: false,
      command: {
        installed: false,
        target: "/app/baum",
        plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
      },
      hooks: { agents: [] },
    };
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const select = node.querySelector<HTMLSelectElement>('select[aria-label="Zoom"]')!;
    expect([...select.options].map((o) => o.textContent)).toEqual(["90%", "100%", "125%"]);
    expect(select.value).toBe("1");
    await act(async () => {
      select.value = "1.25";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(invoke).toHaveBeenCalledWith("set_zoom", { level: 1.25 });
    expect(select.value).toBe("1.25");
    await act(async () => {
      window.dispatchEvent(new CustomEvent("baum:zoom", { detail: 0.9 }));
    });
    expect(select.value).toBe("0.9");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("hides the zoom card when the desktop app does not offer zoom", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  const invoke = vi.fn(async (command: string) => {
    if (command === "zoom_state") throw new Error("zoom_state not allowed");
    return {
      first_run: false,
      command: {
        installed: false,
        target: "/app/baum",
        plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
      },
      hooks: { agents: [] },
    };
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    expect(invoke).toHaveBeenCalledWith("zoom_state", undefined);
    expect(node.querySelector('select[aria-label="Zoom"]')).toBeNull();
    expect(node.textContent).not.toContain("zoom_state not allowed");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

const appUpdate = {
  version: "0.1.0",
  enabled: true,
  installs: true,
  phase: "idle",
  available: null as string | null,
  page: null as string | null,
  checked_at: Math.floor(Date.now() / 1000) - 120,
  jobs: 0,
  error: null,
};

// A computer with nothing left to set up, so only the update counts on Settings.
const setupView = {
  first_run: false,
  command: {
    installed: true,
    target: "/app/baum",
    record: {},
    found: { path: "/home/user/bin/baum", resolved: "/app/baum", version: "0.1.0" },
    plan: { link: "/home/user/bin/baum", on_path: true, admin: false },
  },
  hooks: {
    agents: [
      {
        agent: "claude-code",
        name: "Claude Code",
        detected: true,
        installed: true,
        enabled: true,
        plugin: "baum@baum",
      },
    ],
  },
};

it("tells about an app update once in a toast that opens This computer", async () => {
  let state = {
    ...appUpdate,
    phase: "ready",
    available: "0.2.0",
    page: "https://github.com/baum-ai/baum/releases/tag/v0.2.0",
    noticed: null as string | null,
  };
  const invoke = vi.fn(async (command: string, args?: { version: string }) => {
    if (command === "update_state") return state;
    if (command === "dismiss_update_notice") {
      state = { ...state, noticed: args!.version };
      return state;
    }
    if (command === "zoom_state") return { level: 1, levels: [1] };
    return setupView;
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const toast = () => node.querySelector(".local-toast");
    expect(toast()?.textContent).toContain("baum 0.2.0 is ready to install");
    const open = [...toast()!.querySelectorAll("button")].find(
      (b) => b.textContent === "Open This computer",
    )!;
    await act(async () => open.click());
    expect(invoke).toHaveBeenCalledWith("dismiss_update_notice", { version: "0.2.0" });
    expect(new URLSearchParams(location.search).get("section")).toBe("computer");
    expect(toast()).toBeNull();
    // Reloading the page in the same app launch does not tell it again.
    await act(async () => root.unmount());
    root = createRoot(node);
    history.replaceState(null, "", "/s/test-ns/");
    await act(async () => root.render(<App />));
    expect(toast()).toBeNull();
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("records a closed app update toast and skips it on This computer", async () => {
  let state = {
    ...appUpdate,
    installs: false,
    available: "0.2.0",
    page: "https://github.com/baum-ai/baum/releases/tag/v0.2.0",
    noticed: null as string | null,
  };
  const invoke = vi.fn(async (command: string, args?: { version: string }) => {
    if (command === "update_state") return state;
    if (command === "dismiss_update_notice") {
      state = { ...state, noticed: args!.version };
      return state;
    }
    if (command === "zoom_state") return { level: 1, levels: [1] };
    return setupView;
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const toast = () => node.querySelector(".local-toast");
    expect(toast()?.textContent).toContain("baum 0.2.0 is available");
    await act(async () =>
      toast()!.querySelector<HTMLButtonElement>('button[aria-label="Dismiss"]')!.click(),
    );
    expect(invoke).toHaveBeenCalledWith("dismiss_update_notice", { version: "0.2.0" });
    expect(toast()).toBeNull();

    // Looking at This computer counts as seeing it.
    state = { ...state, noticed: null };
    invoke.mockClear();
    await act(async () => root.unmount());
    root = createRoot(node);
    history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
    await act(async () => root.render(<App />));
    expect(toast()).toBeNull();
    expect(invoke).toHaveBeenCalledWith("dismiss_update_notice", { version: "0.2.0" });
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("counts a ready app update on Settings and installs it from This computer", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  let state = {
    ...appUpdate,
    phase: "ready",
    available: "0.2.0",
    page: "https://github.com/baum-ai/baum/releases/tag/v0.2.0",
  };
  const invoke = vi.fn(async (command: string) => {
    if (command === "update_state") return state;
    if (command === "install_update") {
      state = { ...state, phase: "waiting", jobs: 2 };
      return state;
    }
    if (command === "cancel_update") {
      state = { ...state, phase: "ready", jobs: 0 };
      return state;
    }
    if (command === "zoom_state") return { level: 1, levels: [1] };
    return setupView;
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const settings = node.querySelector<HTMLAnchorElement>('.local-rail a[href*="page=settings"]')!;
    expect(settings.querySelector(".local-rail-badge")?.textContent).toBe("1");
    expect(settings.getAttribute("title")).toContain("baum 0.2.0 is available");
    const card = () => node.querySelector('section[aria-labelledby="updates-heading"]')!;
    expect(card().textContent).toContain("Version 0.1.0");
    expect(card().textContent).toContain("baum 0.2.0 is ready");
    expect(
      node.querySelector('.settings-nav-item[data-section="computer"] .settings-nav-count')
        ?.textContent,
    ).toBe("1");
    const notes = card().querySelector<HTMLAnchorElement>('a[target="_blank"]')!;
    expect(notes.href).toBe("https://github.com/baum-ai/baum/releases/tag/v0.2.0");
    const button = (label: string) =>
      [...card().querySelectorAll("button")].find((b) => b.textContent === label)!;
    await act(async () => button("Update and restart").click());
    expect(invoke).toHaveBeenCalledWith("install_update", undefined);
    expect(card().textContent).toContain("installs when 2 running jobs finish");
    await act(async () => button("Cancel").click());
    expect(invoke).toHaveBeenCalledWith("cancel_update", undefined);
    expect(card().textContent).toContain("baum 0.2.0 is ready");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("checks for app updates on request and links a copy that cannot update itself", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  let state: typeof appUpdate = { ...appUpdate };
  const invoke = vi.fn(async (command: string) => {
    if (command === "update_state") return state;
    if (command === "check_for_updates") {
      state = { ...state, phase: "checking" };
      return state;
    }
    if (command === "zoom_state") return { level: 1, levels: [1] };
    return setupView;
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const settings = node.querySelector('.local-rail a[href*="page=settings"]')!;
    expect(settings.querySelector(".local-rail-badge")).toBeNull();
    expect(node.querySelector(".settings-nav-count")).toBeNull();
    const card = () => node.querySelector('section[aria-labelledby="updates-heading"]')!;
    expect(card().textContent).toContain("Up to date.");
    expect(card().textContent).toContain("Checked 2 minutes ago");
    const check = [...card().querySelectorAll("button")].find(
      (b) => b.textContent === "Check now",
    )!;
    await act(async () => check.click());
    expect(invoke).toHaveBeenCalledWith("check_for_updates", undefined);
    expect(card().textContent).toContain("Checking for updates…");
    expect(check.disabled).toBe(true);
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("counts and links an app update that this copy cannot install", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  const state = {
    ...appUpdate,
    installs: false,
    available: "0.2.0",
    page: "https://github.com/baum-ai/baum/releases/tag/v0.2.0",
  };
  const invoke = vi.fn(async (command: string) => {
    if (command === "update_state") return state;
    if (command === "zoom_state") return { level: 1, levels: [1] };
    return setupView;
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    const settings = node.querySelector('.local-rail a[href*="page=settings"]')!;
    expect(settings.querySelector(".local-rail-badge")?.textContent).toBe("1");
    const card = node.querySelector('section[aria-labelledby="updates-heading"]')!;
    expect(card.textContent).toContain("baum 0.2.0 is available.");
    expect(card.textContent).not.toContain("Update and restart");
    const download = card.querySelector<HTMLAnchorElement>('a[target="_blank"]')!;
    expect(download.textContent).toBe("Download 0.2.0");
    expect(download.href).toBe("https://github.com/baum-ai/baum/releases/tag/v0.2.0");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("hides the app update card when the desktop app offers no updater", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=computer");
  const invoke = vi.fn(async (command: string) => {
    if (command === "update_state") throw new Error("update_state not allowed");
    if (command === "zoom_state") return { level: 1, levels: [1] };
    return setupView;
  });
  Object.defineProperty(window, "baumDesktop", { configurable: true, value: { invoke } });
  try {
    await act(async () => root.render(<App />));
    expect(invoke).toHaveBeenCalledWith("update_state", undefined);
    expect(node.querySelector('section[aria-labelledby="updates-heading"]')).toBeNull();
    expect(node.textContent).not.toContain("update_state not allowed");
  } finally {
    Reflect.deleteProperty(window, "baumDesktop");
  }
});

it("opens clone-less PR deep links by repository and refreshes picked repositories", async () => {
  const row = { ...entry(7), clone_id: undefined, needs_clone: true };
  entries = [row];
  const original = vi.mocked(fetch).getMockImplementation()!;
  const posts: unknown[] = [];
  vi.mocked(fetch).mockImplementation((...args) => {
    const path = String(args[0]);
    const init = args[1] as RequestInit | undefined;
    if (path === "/s/test-ns/api/repositories")
      return Promise.resolve(
        Response.json([
          {
            repository: "acme/demo",
            settings: { automatic: null },
            clones: [],
          },
        ]),
      );
    if (path === "/s/test-ns/api/prs/refresh") {
      posts.push(JSON.parse(String(init?.body)));
      return Promise.resolve(Response.json({}));
    }
    return original(...args);
  });
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Needs a local clone");
  expect(
    node.querySelector<HTMLInputElement>('input[aria-label="Select acme/demo #7"]')!.disabled,
  ).toBe(true);
  await act(async () =>
    node.querySelector<HTMLButtonElement>('button[aria-label="Refresh from GitHub"]')!.click(),
  );
  expect(posts).toEqual([{ repository: "acme/demo" }]);
  const link = [...node.querySelectorAll("a")].find((a) => a.textContent === "Change 7")!;
  expect(link.search).toContain("repository=acme%2Fdemo");
  await act(async () => link.click());
  expect(node.querySelector("h2")!.textContent).toBe("Needs a local clone");
  expect(node.textContent).toContain("Choose folder");
  expect(node.textContent).toContain("Clone it");
  expect(vi.mocked(fetch).mock.calls.some(([path]) => String(path).includes("api/document"))).toBe(
    false,
  );
});
it("gives up on a refresh that never answers and names the repository", async () => {
  entries = [entry(7)];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) => {
    const path = String(args[0]);
    const init = args[1] as RequestInit | undefined;
    if (path === "/s/test-ns/api/repositories")
      return Promise.resolve(
        Response.json([{ repository: "acme/demo", settings: { automatic: null }, clones: [] }]),
      );
    // A connection that dropped: no answer, only the abort.
    if (path === "/s/test-ns/api/prs/refresh")
      return new Promise((_, reject) =>
        init?.signal?.addEventListener("abort", () =>
          reject(new DOMException("aborted", "AbortError")),
        ),
      );
    return original(...args);
  });
  await act(async () => root.render(<App />));
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    await act(async () =>
      node.querySelector<HTMLButtonElement>('button[aria-label="Refresh from GitHub"]')!.click(),
    );
    expect(node.textContent).not.toContain("did not answer in time");
    await act(async () => {
      vi.advanceTimersByTime(600_000);
    });
  } finally {
    vi.useRealTimers();
  }
  await act(async () => {});
  expect(node.textContent).toContain("acme/demo: baum did not answer in time.");
});
it("names a repository the daemon answers as not refreshed", async () => {
  entries = [entry(7)];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) => {
    const path = String(args[0]);
    if (path === "/s/test-ns/api/repositories")
      return Promise.resolve(
        Response.json([{ repository: "acme/demo", settings: { automatic: null }, clones: [] }]),
      );
    // The daemon gave up on GitHub and answered with the cached snapshot.
    if (path === "/s/test-ns/api/prs/refresh")
      return Promise.resolve(
        Response.json({ repository: "acme/demo", stale: true, error: "discovery_unavailable" }),
      );
    return original(...args);
  });
  await act(async () => root.render(<App />));
  await act(async () =>
    node.querySelector<HTMLButtonElement>('button[aria-label="Refresh from GitHub"]')!.click(),
  );
  expect(node.textContent).toContain(
    "acme/demo: not refreshed from GitHub; baum will keep retrying.",
  );
});
const press = (key: string, init: KeyboardEventInit = {}) =>
  act(async () => {
    document.body.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, ...init }));
  });
it("opens the help menu with ?, the sheet with Enter on it, and hides the sheet with ?", async () => {
  entries = [entry(1)];
  // jsdom has no modal dialogs.
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value(this: HTMLDialogElement) {
      this.open = true;
    },
  });
  await act(async () => root.render(<App />));
  await press("?");
  expect(node.querySelector('button[aria-label="Help"]')!.getAttribute("aria-expanded")).toBe(
    "true",
  );
  // The keys are on Show shortcuts; Enter presses it, as a click does here.
  const focused = document.activeElement as HTMLElement;
  expect(focused.getAttribute("role")).toBe("menuitem");
  expect(focused.textContent).toBe("Show shortcuts");
  await act(async () => focused.click());
  expect(node.querySelector('[role="menu"]')).toBeNull();
  expect(node.querySelector("dialog")?.textContent).toContain("Keyboard shortcuts");
  await press("?");
  expect(node.querySelector("dialog")).toBeNull();
  expect(node.querySelector('[role="menu"]')).toBeNull();
  // The keys go back to where they were, not to `?`, which would draw its ring.
  expect(document.activeElement?.getAttribute("aria-label")).not.toBe("Help");
  await act(async () =>
    node.querySelector<HTMLElement>('button[aria-label="Keyboard shortcuts"]')!.click(),
  );
  expect(node.querySelector("dialog")?.textContent).toContain("Refresh from GitHub");
});
it("shows the shortcuts sheet with ? while the folded sidebar hides Help", async () => {
  entries = [entry(1)];
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value(this: HTMLDialogElement) {
      this.open = true;
    },
  });
  // A narrow window always folds the sidebar.
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === "(width < 64rem)",
    addEventListener() {},
    removeEventListener() {},
  }));
  await act(async () => root.render(<App />));
  expect(node.querySelector(".local-rail-lane")!.getAttribute("data-rail")).toBe("folded");
  await press("?");
  expect(node.querySelector('[role="menu"]')).toBeNull();
  expect(node.querySelector("dialog")?.textContent).toContain("Keyboard shortcuts");
  await press("?");
  expect(node.querySelector("dialog")).toBeNull();
});
it("opens the shortcuts sheet from Go to", async () => {
  entries = [entry(1)];
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value(this: HTMLDialogElement) {
      this.open = true;
    },
  });
  await act(async () => root.render(<App />));
  await press("k", { ctrlKey: true });
  const option = Array.from(
    node.querySelectorAll<HTMLElement>('[data-go-to] [role="option"]'),
  ).find((one) => one.textContent?.startsWith("Keyboard shortcuts"))!;
  expect(option.textContent).toBe("Keyboard shortcuts?Action");
  await act(async () => option.click());
  expect(node.querySelector("[data-go-to]")).toBeNull();
  expect(node.querySelector("[data-shortcuts-sheet]")?.textContent).toContain(
    "Refresh from GitHub",
  );
});
it("folds the sidebar opened under the mouse when the pointer or focus leaves the window", async () => {
  entries = [entry(1)];
  // A narrow window always folds the sidebar.
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === "(width < 64rem)",
    addEventListener() {},
    removeEventListener() {},
  }));
  await act(async () => root.render(<App />));
  const lane = node.querySelector<HTMLElement>(".local-rail-lane")!;
  const rail = () => lane.getAttribute("data-rail");
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const hover = async () => {
      const event = new MouseEvent("pointermove", { bubbles: true });
      Object.defineProperty(event, "pointerType", { value: "mouse" });
      await act(async () => {
        lane.dispatchEvent(event);
        vi.advanceTimersByTime(200);
      });
    };
    await hover();
    expect(rail()).toBe("open");
    // Off the left edge of the window: no leave reaches the sidebar itself.
    await act(async () =>
      document.dispatchEvent(new MouseEvent("mouseout", { relatedTarget: null })),
    );
    expect(rail()).toBe("folded");
    await hover();
    expect(rail()).toBe("open");
    await act(async () => window.dispatchEvent(new FocusEvent("blur")));
    expect(rail()).toBe("folded");
  } finally {
    vi.useRealTimers();
  }
});
it("offers the shortcuts, a problem report and the docs from Help beside the baum title", async () => {
  entries = [entry(1)];
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value(this: HTMLDialogElement) {
      this.open = true;
    },
  });
  const open = vi.mocked(openExternal);
  open.mockClear();
  await act(async () => root.render(<App />));
  const help = () => node.querySelector<HTMLButtonElement>('button[aria-label="Help"]')!;
  const choose = async (label: string) => {
    await act(async () => help().click());
    expect(help().getAttribute("aria-expanded")).toBe("true");
    const items = [...node.querySelectorAll<HTMLElement>('[role="menu"] [role^=menuitem]')];
    expect(items.map((item) => item.textContent)).toEqual([
      "Show shortcuts",
      "Report a problem",
      "Take the tour",
      "Open the docs",
    ]);
    await act(async () => items.find((item) => item.textContent?.startsWith(label))!.click());
  };
  await choose("Show shortcuts");
  expect(node.querySelector("dialog")?.textContent).toContain("Keyboard shortcuts");
  await press("?");
  await choose("Open the docs");
  expect(open).toHaveBeenCalledWith("https://docs.usebaum.com/");
  await choose("Report a problem");
  expect(node.querySelector("dialog.report-problem h2")!.textContent).toBe("Report a problem");
});
it("keeps the page's keys off the page behind the shortcuts sheet", async () => {
  entries = [{ ...entry(42), clone_id: undefined, needs_clone: true }];
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value(this: HTMLDialogElement) {
      this.open = true;
    },
  });
  history.replaceState(null, "", "/s/test-ns/?repository=acme%2Fdemo&pr=42");
  await act(async () => root.render(<App />));
  await press("?");
  await act(async () => (document.activeElement as HTMLElement).click());
  expect(node.querySelector("[data-shortcuts-sheet]")).not.toBeNull();
  // With the focus outside the sheet, as after a click on its padding.
  (document.activeElement as HTMLElement | null)?.blur();
  await press("u");
  expect(location.search).toContain("pr=42");
  expect(node.querySelector("[data-shortcuts-sheet]")).not.toBeNull();
});
it("goes back to the inbox from a pull request page with u or Escape, keeping the filter", async () => {
  entries = [{ ...entry(42), clone_id: undefined, needs_clone: true }];
  const page = "/s/test-ns/?filter=requested&repository=acme%2Fdemo&pr=42";
  history.replaceState(null, "", page);
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Needs a local clone");
  await press("u", { ctrlKey: true });
  expect(location.search).toContain("pr=42");
  await press("u");
  // The list the legacy link opens is the first inbox, in the same entry.
  expect(location.search).toBe(`?filter=requested&inbox=${DEFAULT_INBOX.id}`);
  expect(node.textContent).not.toContain("Needs a local clone");
  history.pushState(null, "", page);
  await act(async () => dispatchEvent(new PopStateEvent("popstate")));
  expect(node.textContent).toContain("Needs a local clone");
  await press("Escape");
  expect(location.search).toBe(`?filter=requested&inbox=${DEFAULT_INBOX.id}`);
});

it("adds a history entry for an address write, and replaces it when asked", () => {
  history.replaceState(null, "", "/s/test-ns/?page=timeline");
  let url: ReturnType<typeof useLocation> | null = null;
  function Probe() {
    url = useLocation();
    return null;
  }
  const node = document.createElement("div");
  const probe = createRoot(node);
  act(() => probe.render(<Probe />));
  const start = history.length;
  act(() => url!.update((search) => (search.set("feature", "F1"), search)));
  expect(history.length).toBe(start + 1);
  act(() => url!.update((search) => (search.set("feature", "F2"), search), { replace: true }));
  expect(history.length).toBe(start + 1);
  expect(location.search).toBe("?page=timeline&feature=F2");
  expect(url!.search.get("feature")).toBe("F2");
  act(() => probe.unmount());
});

it("warns beside Settings until Codex hooks are trusted and rechecks on focus", async () => {
  const original = vi.mocked(fetch).getMockImplementation()!;
  let state = "untrusted";
  let unavailable = false;
  vi.stubGlobal(
    "fetch",
    vi.fn((path: string) =>
      path.endsWith("/api/agent-hooks/codex")
        ? Promise.resolve(
            unavailable ? new Response("offline", { status: 503 }) : Response.json({ state }),
          )
        : original(path),
    ),
  );
  await act(async () => root.render(<App />));
  // Focus reads are throttled to once a minute.
  const realNow = Date.now.bind(Date);
  let offset = 0;
  const clock = vi.spyOn(Date, "now").mockImplementation(() => realNow() + offset);
  const focus = async () => {
    offset += 61_000;
    await act(async () => window.dispatchEvent(new Event("focus")));
  };
  const settings = () =>
    node.querySelector<HTMLAnchorElement>('.local-rail a[href*="page=settings"]')!;
  expect(settings().querySelector(".local-rail-badge")?.textContent).toBe("!");
  expect(settings().getAttribute("title")).toContain("Codex hooks need approval");
  await act(async () => settings().click());
  expect(node.querySelector(".settings-content")?.textContent).toContain("Open /hooks in Codex");
  // Outside the desktop app there is no agent hooks panel to open.
  expect(node.querySelector(".settings-content")?.textContent).not.toContain("Open agent hooks");
  unavailable = true;
  await focus();
  expect(settings().querySelector(".local-rail-badge")).not.toBeNull();
  unavailable = false;
  state = "trusted";
  await focus();
  expect(settings().querySelector(".local-rail-badge")).toBeNull();
  expect(node.querySelector(".settings-content")?.textContent).not.toContain(
    "Codex hooks need approval",
  );
  state = "unknown";
  await focus();
  expect(settings().querySelector(".local-rail-badge")).not.toBeNull();
  expect(node.querySelector(".settings-content")?.textContent).toContain(
    "Could not verify Codex hook approval",
  );
  state = "hooks_disabled";
  await focus();
  expect(node.querySelector(".settings-content")?.textContent).toContain(
    "codex features enable hooks",
  );
  clock.mockRestore();
});
it("explains organizations that restrict OAuth app access on Repositories and rechecks after approval", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=repositories");
  let hidden = true;
  const posts: string[] = [];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) => {
    const path = String(args[0]);
    if (path === "/s/test-ns/api/github-auth/retry") {
      posts.push(path);
      hidden = false;
    }
    return path === "/s/test-ns/api/github-auth" || path === "/s/test-ns/api/github-auth/retry"
      ? Promise.resolve(
          Response.json({
            state: "connected",
            host: "github.com",
            saved: true,
            login: "octocat",
            override: false,
            ...(hidden
              ? {
                  organization_access: {
                    hidden: ["locked-co"],
                    approval_url: "https://github.com/settings/connections/applications/abc",
                  },
                }
              : {}),
          }),
        )
      : original(...args);
  });
  await act(async () => root.render(<App />));
  const note = () => node.querySelector(".organization-access");
  expect(note()!.textContent).toBe("baum cannot see repositories in 1 of your organizations.");
  await act(async () =>
    note()!.querySelector<HTMLButtonElement>(".organization-access-toggle")!.click(),
  );
  expect(note()!.querySelector(".organization-access-list a")!.getAttribute("href")).toBe(
    "https://github.com/settings/connections/applications/abc",
  );
  await act(async () =>
    [...note()!.querySelectorAll("button")].find((b) => b.textContent === "Check again")!.click(),
  );
  expect(posts).toHaveLength(1);
  expect(note()).toBeNull();
});
