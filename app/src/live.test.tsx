import { mockStateFetch } from "./ui-state-test-helper";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ReviewViewerProps } from "@baum/viewer/components/review-viewer";
import { UrlStateProvider } from "@baum/viewer/navigation";
import example from "../../schema/review-example.json" with { type: "json" };
import { App } from "./app";
import { Inbox } from "./inbox";
import { LocalReview, listedSessionRows } from "./review";
import { liveFor, parseLive, type Entry, type LiveSession } from "./api";
import { forgetFoldedSections } from "./sessions";
import { forgetLastRows } from "./shortcuts";

vi.mock("@baum/viewer/components/review-viewer", () => ({
  ReviewViewer: ({ document, placeholder, notices, sessions }: ReviewViewerProps) => (
    <div>
      {notices}
      {document ? null : placeholder}
      {sessions?.renderPane(null, {} as never)}
    </div>
  ),
}));

const entry = (number: number, repository = "acme/demo"): Entry => ({
  pull_request: {
    repository,
    number,
    head_sha: "head",
    title: `Change ${number}`,
    url: `https://github.com/${repository}/pull/${number}`,
    state: "OPEN",
    draft: false,
    fork: false,
    authored_by_me: false,
    review_requested_from_me: false,
    author_has_write: true,
    team_membership_known: true,
    review: "",
    checks: "",
    merge: "",
    unresolved: null,
    unresolved_capped: false,
  },
  clone_id: "clone",
  status: "no_review",
  version_count: 0,
  latest: null,
  risk_score: null,
  historical: false,
  stale: false,
  review: "",
  checks: "",
  merge: "",
  unresolved: null,
  unresolved_capped: false,
  review_minutes: null,
});
const session = (over: Partial<LiveSession> = {}): LiveSession => ({
  agent: "claude-code",
  session_id: "s1",
  state: "running",
  started_at: new Date(Date.now() - 5 * 60_000).toISOString(),
  last_activity_at: new Date(Date.now() - 20_000).toISOString(),
  last_event: "tool",
  repository: "acme/demo",
  branch: "feature",
  pr: 7,
  ...over,
});

let root: Root, node: HTMLDivElement;
let liveBody: unknown;
let liveFails = false;
// Reads of the sessions started, and a promise they wait on when set.
let liveReads = 0;
let liveHold: Promise<void> | null = null;
let indexEntries: Entry[] = [];
const streams: EventTarget[] = [];
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  // Every open pull request; the default Inbox view has its own test.
  history.replaceState(null, "", "/s/test-ns/?page=pulls&filter=all");
  localStorage.clear();
  liveBody = { sessions: [] };
  liveFails = false;
  liveReads = 0;
  liveHold = null;
  indexEntries = [entry(7), entry(8)];
  streams.length = 0;
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  vi.stubGlobal(
    "EventSource",
    class extends EventTarget {
      constructor() {
        super();
        streams.push(this);
      }
      close() {}
    },
  );
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (path: string, init?: RequestInit) => {
      if (path === "/s/test-ns/api/live-sessions") {
        liveReads++;
        // A held read ends when its request is aborted, as fetch does.
        const signal = init?.signal;
        await Promise.race([
          liveHold,
          new Promise<void>((_, reject) =>
            signal?.addEventListener("abort", () =>
              reject(new DOMException("Aborted", "AbortError")),
            ),
          ),
        ]);
      }
      return path === "/s/test-ns/api/live-sessions"
        ? liveFails
          ? new Response("failed", { status: 500 })
          : Response.json(liveBody)
        : path === "/s/test-ns/api/health"
          ? Response.json({})
          : path.startsWith("/s/test-ns/api/document")
            ? Response.json(example)
            : path.startsWith("/s/test-ns/api/versions")
              ? Response.json([])
              : path === "/s/test-ns/api/repos" || path === "/s/test-ns/api/repositories"
                ? Response.json([
                    {
                      id: "clone",
                      repository: "acme/demo",
                      available: true,
                      path: "/fixture",
                      settings: { automatic: false },
                    },
                  ])
                : path.startsWith("/s/test-ns/api/index")
                  ? Response.json({ entries: indexEntries, problems: [] })
                  : path === "/s/test-ns/api/jobs"
                    ? Response.json({ jobs: [] })
                    : path === "/s/test-ns/api/prs?view=health"
                      ? Response.json([])
                      : path === "/s/test-ns/api/background"
                        ? Response.json([])
                        : path.startsWith("/s/test-ns/api/sessions")
                          ? Response.json({ available: true, sessions: [], commits: [] })
                          : new Response("missing", { status: 404 });
    }),
  );
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  forgetLastRows();
  forgetFoldedSections();
});

it("keeps sessions in progress of the pull request, across clones, and none that ended", () => {
  const sessions = [
    session(),
    session({ session_id: "s2", state: "idle" }),
    session({ session_id: "s3", state: "ended" }),
    session({ session_id: "s4", pr: 8 }),
    session({ session_id: "s5", pr: undefined }),
    session({ session_id: "s6", repository: "other/demo" }),
  ];
  expect(
    liveFor(sessions, { repository: "ACME/Demo", number: 7 }).map((s) => s.session_id),
  ).toEqual(["s1", "s2"]);
  expect(parseLive({ available: false, code: "live_sessions_unavailable" })).toEqual([]);
  expect(parseLive(null)).toEqual([]);
  expect(parseLive({ sessions: [session(), { nope: 1 }] })).toHaveLength(1);
});

it("marks inbox rows whose pull request has a session in progress", async () => {
  await act(async () =>
    root.render(
      <Inbox
        rows={[entry(7), entry(8), entry(9)]}
        cloneFor={() => "clone"}
        selection={new Set()}
        setSelection={() => {}}
        Link={(props) => <a {...props} />}
        live={[session(), session({ session_id: "s2", pr: 8, state: "idle" })]}
      />,
    ),
  );
  const rows = Array.from(node.querySelectorAll("li"));
  expect(rows[0]!.textContent).toContain("Agent running");
  expect(rows[1]!.textContent).toContain("Agent idle");
  expect(rows[2]!.textContent).not.toContain("Agent");
});

it("shows the inbox indicator from the live-sessions request and its live event", async () => {
  liveBody = { sessions: [session()] };
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Agent running");
  liveBody = { sessions: [session({ state: "idle" })] };
  await act(async () => streams[0]!.dispatchEvent(new Event("live")));
  expect(node.textContent).toContain("Agent idle");
  expect(node.textContent).not.toContain("Agent running");
  liveBody = { sessions: [session({ state: "ended" })] };
  await act(async () => streams[0]!.dispatchEvent(new Event("live")));
  expect(node.textContent).not.toContain("Agent");
});

it("keeps the sessions shown when rereading them fails", async () => {
  liveBody = { sessions: [session()] };
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Agent running");
  liveFails = true;
  await act(async () => streams[0]!.dispatchEvent(new Event("live")));
  expect(node.textContent).toContain("Agent running");
});

const sidebarBadge = () =>
  node.querySelector('a[href$="?page=sessions"] .local-rail-badge')?.textContent ?? null;

it("shows running and recently ended sessions on the Sessions page, updated by the live event", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=sessions");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("No agent sessions are running");
  // Ended recently starts folded, its rows and its note with it.
  expect(
    node.querySelector('[aria-label="Ended recently"] button')!.getAttribute("aria-expanded"),
  ).toBe("false");
  expect(node.textContent).not.toContain("No sessions ended in the last day");
  expect(sidebarBadge()).toBeNull();
  liveBody = {
    sessions: [
      session(),
      // Started earlier, so it follows s1 however the milliseconds fall.
      session({
        session_id: "s2",
        state: "idle",
        agent: "codex",
        pr: undefined,
        branch: "wip",
        started_at: new Date(Date.now() - 6 * 60_000).toISOString(),
      }),
      session({
        session_id: "s3",
        state: "ended",
        last_event: "end",
        started_at: new Date(Date.now() - 3 * 3600_000).toISOString(),
        last_activity_at: new Date(Date.now() - 2 * 3600_000).toISOString(),
        ended_at: new Date(Date.now() - 2 * 3600_000).toISOString(),
      }),
    ],
  };
  await act(async () => streams[0]!.dispatchEvent(new Event("live")));
  const running = node.querySelector('[aria-label="Running now"]')!;
  expect(running.querySelectorAll("li")).toHaveLength(2);
  // The agent by its mark alone.
  expect(running.textContent).not.toContain("Claude Code");
  expect(running.querySelector('[role="img"][aria-label="Claude Code"]')).not.toBeNull();
  expect(running.querySelector(".local-session-repo")!.textContent).toBe("acme/demo");
  expect(running.querySelector(".local-session-branch")!.textContent).toBe("feature");
  expect(running.textContent).toMatch(/4m 59s|5m 0\ds/);
  expect(running.textContent).toContain("Active 20 seconds ago");
  expect(running.querySelector('[role="img"][aria-label="Codex"]')).not.toBeNull();
  expect(running.textContent).toContain("Quiet for");
  expect(running.querySelector('a[href$="&pr=7"]')?.textContent).toBe("PR #7");
  expect(running.querySelector("li:nth-child(2) a.local-session-pr")).toBeNull();
  // Every row opens its transcript.
  expect(running.querySelector("li a.local-feed-open")?.getAttribute("href")).toBe(
    "/s/test-ns/?page=sessions&session=claude-code%3As1",
  );
  const ended = node.querySelector('[aria-label="Ended recently"]')!;
  await act(async () => ended.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
  expect(ended.querySelectorAll("li")).toHaveLength(1);
  expect(ended.textContent).toContain("Ended 2 hours ago");
  expect(ended.textContent).toContain("1.0 h");
  // Only sessions that are working count on the sidebar.
  expect(sidebarBadge()).toBe("1");
  liveBody = { sessions: [session({ state: "ended", ended_at: new Date().toISOString() })] };
  await act(async () => streams[0]!.dispatchEvent(new Event("live")));
  expect(sidebarBadge()).toBeNull();
  expect(node.querySelector('[aria-label="Running now"]')!.textContent).toContain(
    "No agent sessions are running",
  );
  expect(node.querySelector('[aria-label="Ended recently"]')!.querySelectorAll("li")).toHaveLength(
    1,
  );
});

it("puts the sessions waiting on the person in Needs you, longest wait first, and counts them on the sidebar", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
  try {
    history.replaceState(null, "", "/s/test-ns/?page=sessions");
    await act(async () => root.render(<App />));
    expect(node.querySelector('[aria-label="Needs you"]')).toBeNull();
    const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
    liveBody = {
      sessions: [
        session(),
        session({
          session_id: "finished",
          state: "idle",
          last_event: "stop",
          waiting_reason: "turn_finished",
          waiting_since: ago(2),
        }),
        session({
          session_id: "asking",
          agent: "codex",
          state: "idle",
          last_event: "wait",
          waiting_reason: "permission",
          waiting_since: ago(4),
          branch: "wip",
          pr: undefined,
        }),
        session({
          session_id: "question",
          state: "idle",
          last_event: "wait",
          waiting_reason: "input",
          waiting_since: new Date(Date.now() - 30_000).toISOString(),
          waiting_message: "Which database should the migration use?",
          title: "Plan the orders migration",
          summary: "Move orders to the new schema without downtime.",
        }),
        // A reason the app does not know, from a newer daemon, is not listed.
        session({
          session_id: "later",
          state: "idle",
          waiting_reason: "something_new" as never,
          waiting_since: ago(9),
        }),
        session({
          session_id: "over",
          state: "ended",
          last_event: "end",
          ended_at: ago(1),
          waiting_reason: "permission",
          waiting_since: ago(3),
        }),
      ],
    };
    await act(async () => streams[0]!.dispatchEvent(new Event("live")));
    // What asks something is Needs you; a finished turn, Waiting for you.
    const needs = node.querySelector('[aria-label="Needs you"]')!;
    const waitingForYou = node.querySelector('[aria-label="Waiting for you"]')!;
    const finished = waitingForYou.querySelector("li")!;
    const asked = [...needs.querySelectorAll("li")];
    const rows = [asked[0]!, finished, asked[1]!];
    expect(asked.map((r) => r.getAttribute("data-row-id"))).toEqual([
      "codex:asking",
      "claude-code:question",
    ]);
    expect(finished.getAttribute("data-row-id")).toBe("claude-code:finished");
    expect(needs.querySelector("h2")!.textContent).toBe("Needs you 2");
    expect(waitingForYou.querySelector("h2")!.textContent).toBe("Waiting for you 1");
    expect(rows[0]!.querySelector('[role="img"]')!.getAttribute("aria-label")).toBe("Codex");
    expect(rows[0]!.textContent).toContain("waiting 4m 00s");
    expect(rows[0]!.textContent).toContain("Asks permission in its terminal");
    expect(rows[0]!.querySelector(".local-feed-mono")!.textContent).toBe("wip");
    expect(rows[0]!.querySelector(".local-needs-message")).toBeNull();
    expect(rows[1]!.textContent).not.toContain("in its terminal");
    expect(rows[2]!.textContent).toContain("Asks a question in its terminal");
    expect(rows[2]!.textContent).toContain("waiting 30s");
    expect(rows[2]!.querySelector(".local-needs-message")!.textContent).toBe(
      "Which database should the migration use?",
    );
    expect(rows[2]!.querySelector("h3")!.textContent).toBe("Plan the orders migration");
    expect(rows[2]!.querySelector(".local-feed-branch")!.textContent).toBe("feature");
    expect(rows[0]!.querySelector("a.local-feed-open")).not.toBeNull();
    expect(rows[2]!.querySelector("a.local-feed-open")?.getAttribute("href")).toBe(
      "/s/test-ns/?page=sessions&session=claude-code%3Aquestion",
    );
    // They are not listed again under Running now; the working session and
    // the one of an unknown reason are.
    const running = node.querySelector('[aria-label="Running now"]')!;
    expect([...running.querySelectorAll("li")].map((r) => r.getAttribute("data-row-id"))).toEqual([
      "claude-code:s1",
      "claude-code:later",
    ]);
    // The sidebar counts what asks the person something, in the caution tone.
    expect(sidebarBadge()).toBe("2");
    expect(
      node
        .querySelector('a[href$="?page=sessions"] .local-rail-badge')!
        .classList.contains("caution"),
    ).toBe(true);
    // The wait's length goes on without an event.
    await act(async () => vi.advanceTimersByTime(60_000));
    expect(rows[2]!.textContent).toContain("waiting 1m 30s");
    expect(needs.querySelector("li")!.textContent).toContain("waiting 5m 00s");
    // Once nothing waits, the section goes and the badge counts the running ones.
    liveBody = { sessions: [session()] };
    await act(async () => streams[0]!.dispatchEvent(new Event("live")));
    expect(node.querySelector('[aria-label="Needs you"]')).toBeNull();
    expect(sidebarBadge()).toBe("1");
    expect(
      node
        .querySelector('a[href$="?page=sessions"] .local-rail-badge')!
        .classList.contains("caution"),
    ).toBe(false);
  } finally {
    vi.useRealTimers();
  }
});

async function renderReview(live: LiveSession[]) {
  await act(async () =>
    root.render(
      <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
        <LocalReview
          entry={entry(7)}
          clone="clone"
          revision={0}
          changed={async () => {}}
          generate={() => {}}
          live={live}
        />
      </UrlStateProvider>,
    ),
  );
}

it("lists sessions in progress in the pull request's Sessions list, and not another's", async () => {
  await renderReview([
    session({ title: "Add a retry budget" }),
    session({ session_id: "s2", state: "idle", agent: "codex" }),
  ]);
  const working = node.querySelector("li#session-s1")!;
  expect(working.querySelector(".local-pr-session-title")?.textContent).toBe("Add a retry budget");
  expect(working.textContent).toContain("Claude Code");
  expect(working.textContent).toContain("Working");
  expect(working.textContent).toContain("feature");
  expect(working.textContent).toContain("Last activity 20 seconds ago");
  const waiting = node.querySelector("li#session-s2")!;
  expect(waiting.textContent).toContain("Codex");
  expect(waiting.textContent).toContain("Waiting for you");
  expect(node.textContent).toContain("2 sessions");
  // Each session opens its transcript, as on the Sessions page.
  expect(node.querySelectorAll('li a[aria-label^="Open transcript"]')).toHaveLength(2);
  await renderReview([session({ pr: 8 })]);
  expect(node.querySelector("li#session-s1")).toBeNull();
});

it("lists each session on the pull request once, leaving an ended linked one to its linked row", () => {
  const rows = listedSessionRows(
    [
      session(),
      session({ session_id: "s2", state: "idle", waiting_reason: "input" }),
      session({ session_id: "s3", state: "ended" }),
      session({ session_id: "s4", state: "ended" }),
    ],
    {
      status: "ready",
      sessions: [
        { id: "s1", vendor: "claude_code" },
        { id: "s3", vendor: "codex" },
      ],
    },
  );
  expect(rows.map((row) => [row.id, row.indicator])).toEqual([
    ["s1", "live"],
    ["s2", "attention"],
    ["s4", undefined],
  ]);
});

it("counts a running session with no linked commit in the Sessions list", async () => {
  // The daemon links no session through the commits (the fetch mock's answer).
  await renderReview([session({ title: "Fix the conflict" })]);
  const list = node.querySelector("li#session-s1");
  expect(list?.textContent).toContain("Fix the conflict");
  expect(list?.textContent).toContain("Working");
  expect(node.textContent).toContain("1 session");
  expect(node.textContent).not.toContain("No agent sessions");
});

it("reads the sessions from disk again once a session in progress ends", async () => {
  const sessionReads = () =>
    vi.mocked(fetch).mock.calls.filter(([url]) => String(url).startsWith("/s/test-ns/api/sessions"))
      .length;
  await renderReview([session()]);
  const first = sessionReads();
  expect(first).toBeGreaterThan(0);
  // Another session starting is not an end.
  await renderReview([session(), session({ session_id: "s2" })]);
  expect(sessionReads()).toBe(first);
  await renderReview([session({ session_id: "s2" })]);
  expect(sessionReads()).toBe(first + 1);
  expect(node.querySelector("li#session-s2")).not.toBeNull();
  await renderReview([]);
  expect(sessionReads()).toBe(first + 2);
  expect(node.querySelector("li#session-s2")).toBeNull();
});

it("rereads the PR's filtered decisions once for a burst of events", async () => {
  history.replaceState(null, "", "/s/test-ns/?pr=7&clone=clone");
  liveBody = { sessions: [session()] };
  const reads = () =>
    vi
      .mocked(fetch)
      .mock.calls.filter(([url]) => String(url).startsWith("/s/test-ns/api/decisions?repository="))
      .length;
  await act(async () => root.render(<App />));
  expect(node.querySelector("li#session-s1")).not.toBeNull();
  const before = reads();
  expect(before).toBeGreaterThan(0);
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    await act(async () => {
      for (const kind of ["decisions", "decisions", "open", "decisions"])
        streams[0]!.dispatchEvent(new Event(kind));
    });
    expect(reads()).toBe(before);
    await act(async () => {
      vi.advanceTimersByTime(250);
    });
  } finally {
    vi.useRealTimers();
  }
  await act(async () => {});
  expect(reads()).toBe(before + 1);
});

it("refreshes linked evidence while the review stays open", async () => {
  vi.useFakeTimers();
  try {
    await renderReview([]);
    const reads = () =>
      vi
        .mocked(fetch)
        .mock.calls.filter(([url]) => String(url).startsWith("/s/test-ns/api/sessions")).length;
    const initial = reads();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(reads()).toBeGreaterThan(initial);
  } finally {
    vi.useRealTimers();
  }
});

it("uses known merged PR metadata when an older daemon omits session PR state", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=sessions");
  indexEntries[0]!.pull_request.state = "MERGED";
  liveBody = { sessions: [session()] };
  await act(async () => root.render(<App />));
  expect(node.querySelector('.local-session-pr [title="PR #7 · Merged"]')).not.toBeNull();
});

it("reads the sessions once at a time, with one more for a burst of events", async () => {
  await act(async () => root.render(<App />));
  expect(liveReads).toBe(1);
  let release!: () => void;
  liveHold = new Promise<void>((resolve) => (release = resolve));
  await act(async () => {
    for (let i = 0; i < 20; i++) streams[0]!.dispatchEvent(new Event("live"));
  });
  // One read waits on the daemon; the other nineteen events queued one more.
  expect(liveReads).toBe(2);
  liveBody = { sessions: [session({ state: "idle" })] };
  await act(async () => {
    release();
    liveHold = null;
  });
  expect(liveReads).toBe(3);
  expect(node.textContent).toContain("Agent idle");
});

it("says the event stream was lost until it is back", async () => {
  await act(async () => root.render(<App />));
  expect(node.textContent).not.toContain("Lost the connection");
  await act(async () => streams[0]!.dispatchEvent(new Event("error")));
  expect(node.textContent).toContain("Lost the connection to baum");
  await act(async () => streams[0]!.dispatchEvent(new Event("open")));
  expect(node.textContent).not.toContain("Lost the connection");
});

it("gives up a read that never answers, so later events still publish", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    await act(async () => root.render(<App />));
    expect(liveReads).toBe(1);
    liveHold = new Promise<void>(() => {});
    await act(async () => streams[0]!.dispatchEvent(new Event("live")));
    expect(liveReads).toBe(2);
    // Events while it stalls join it.
    await act(async () => streams[0]!.dispatchEvent(new Event("live")));
    expect(liveReads).toBe(2);
    liveBody = { sessions: [session({ state: "idle" })] };
    liveHold = null;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_001);
    });
    // The stalled read ended, and the event queued meanwhile read again.
    expect(liveReads).toBe(3);
    expect(node.textContent).toContain("Agent idle");
  } finally {
    vi.useRealTimers();
  }
});

it("replaces a stalled read when the person refreshes, and drops its answer", async () => {
  history.replaceState(null, "", "/s/test-ns/?page=sessions");
  await act(async () => root.render(<App />));
  expect(liveReads).toBe(1);
  liveHold = new Promise<void>(() => {});
  await act(async () => streams[0]!.dispatchEvent(new Event("live")));
  expect(liveReads).toBe(2);
  liveBody = { sessions: [session({ state: "idle" })] };
  liveHold = null;
  await act(async () =>
    node.querySelector<HTMLButtonElement>('button[aria-label="Refresh"]')!.click(),
  );
  expect(liveReads).toBeGreaterThanOrEqual(3);
  expect(node.textContent).toContain("Quiet for");
});
