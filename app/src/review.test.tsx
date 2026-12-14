import { mockStateFetch, seedUIState } from "./ui-state-test-helper";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ReviewViewerProps } from "@baum/viewer/components/review-viewer";
import { UrlStateProvider } from "@baum/viewer/navigation";
import type { ReviewDocument } from "@baum/viewer/review-document";
import example from "../../schema/review-example.json" with { type: "json" };
import { App } from "./app";
import { LocalReview } from "./review";
import { reviewPhase } from "./fix";
import { reviewJob, type Entry, type Job } from "./api";
import type { FixState } from "./fix";
import { forgetLastRows, MAC, useCommandKeys } from "./shortcuts";
import { PageRefreshProvider, usePageRefresh } from "./shell";
// The live review threads the page last handed the viewer.
const viewer = vi.hoisted(() => {
  const held = { liveThreads: undefined as ReviewViewerProps["liveThreads"] };
  return {
    held,
    hold: (liveThreads: ReviewViewerProps["liveThreads"]) => {
      held.liveThreads = liveThreads;
      return null;
    },
  };
});
vi.mock("@baum/viewer/components/review-viewer", () => ({
  ReviewViewer: ({
    document,
    header,
    placeholder,
    notices,
    sessions,
    commits,
    openSource,
    openRepositoryFile,
    liveThreads,
  }: ReviewViewerProps) => (
    <div
      data-generation={header?.generation?.state}
      data-back={header?.back?.href}
      data-sessions={sessions?.state.status}
      data-commits={commits?.state.status}
    >
      {viewer.hold(liveThreads)}
      {header?.subtitle}
      {header?.beside}
      {header?.versionActions?.map((action) => (
        <button
          key={action.label}
          type="button"
          disabled={action.disabled}
          onClick={action.onSelect}
        >
          {action.label}
        </button>
      ))}
      {notices}
      <button
        type="button"
        data-source="description"
        onClick={() =>
          openSource?.({ type: "pr_body", section: "Validation" }, { label: "", kind: "" })
        }
      />
      <button
        type="button"
        data-source="repository-file"
        onClick={() => openRepositoryFile?.({ path: "queue/retry.go", symbol: "Backoff" })}
      />
      <button
        type="button"
        data-source="pull-request"
        onClick={() => openSource?.({ type: "pr", number: 9 }, { label: "", kind: "" })}
      />
      {document ? <p>{document.summary.text}</p> : placeholder}
      {sessions?.state.status === "ready"
        ? sessions.state.items.map((item) => (
            <span key={item.id} data-session-id={item.id}>
              {item.label}
            </span>
          ))
        : null}
    </div>
  ),
}));
const entry: Entry = {
  pull_request: {
    repository: "acme/demo",
    number: 7,
    head_sha: "head",
    title: "Example",
    url: "https://github.com/acme/demo/pull/7",
    state: "OPEN",
    draft: false,
    fork: false,
    authored_by_me: false,
    review_requested_from_me: true,
    author_has_write: true,
    team_membership_known: true,
    review: "",
    checks: "",
    merge: "",
    unresolved: null,
    unresolved_capped: false,
  },
  clone_id: "selected-clone",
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
};
const job = (state: string): Job => ({
  id: "job",
  clone: "another-clone",
  repository: "ACME/DEMO",
  pr: 7,
  state,
  phase: state === "queued" ? "queued" : "generating",
  calls: 2,
  tokens: 600,
  repairs: 1,
  actual_cost_usd: null,
});
let root: Root, node: HTMLDivElement, documentValue: ReviewDocument | null, cancelFails: boolean;
const changed = vi.fn(async () => {});
const generate = vi.fn();
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  history.replaceState(null, "", "/s/test-ns/");
  documentValue = null;
  cancelFails = false;
  changed.mockClear();
  generate.mockClear();
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (path: string) =>
      path.includes("/cancel")
        ? new Response(cancelFails ? "failed" : "{}", {
            status: cancelFails ? 500 : 200,
            headers: { "Content-Type": "application/json" },
          })
        : path.startsWith("/s/test-ns/api/document")
          ? documentValue
            ? Response.json(documentValue)
            : new Response("missing", { status: 404 })
          : path.startsWith("/s/test-ns/api/versions")
            ? Response.json([])
            : Response.json({ available: true, sessions: [], commits: [] }),
    ),
  );
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  forgetLastRows();
});
async function render(current: Job, revision = 0, currentEntry = entry) {
  await act(async () =>
    root.render(
      <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
        <LocalReview
          entry={currentEntry}
          clone="selected-clone"
          revision={revision}
          job={current}
          changed={changed}
          generate={generate}
        />
      </UrlStateProvider>,
    ),
  );
}
const githubKey = () =>
  new KeyboardEvent("keydown", {
    key: "G",
    code: "KeyG",
    shiftKey: true,
    ...(MAC ? { metaKey: true } : { ctrlKey: true }),
    bubbles: true,
    cancelable: true,
  });

it("names a review job's steps in words, a unit's checking its pull requests", () => {
  const job = (phase: string, group?: string) => ({ phase, group }) as Job;
  expect(reviewPhase(job("assembling"))).toBe("Gathering the evidence");
  expect(reviewPhase(job("validating"))).toBe("Checking what the agent wrote");
  expect(reviewPhase(job("preparing"))).toBe("Checking the pull request");
  expect(reviewPhase(job("preparing", "unit-1"))).toBe("Checking the pull requests");
  expect(reviewPhase(job("Writing the sections", "unit-1"))).toBe("Writing the sections");
});
it("opens the pull request on GitHub with the command key, Shift and G", async () => {
  const opened: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    if (this.target === "_blank") opened.push(this.href);
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise(() => {})),
  );
  await act(async () =>
    root.render(
      <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
        <LocalReview
          entry={entry}
          clone="selected-clone"
          revision={0}
          changed={changed}
          generate={generate}
        />
      </UrlStateProvider>,
    ),
  );
  const event = githubKey();
  await act(async () => document.body.dispatchEvent(event));
  expect(event.defaultPrevented).toBe(true);
  expect(opened).toEqual(["https://github.com/acme/demo/pull/7"]);
  vi.restoreAllMocks();
});

it("takes the refresh key while its button is not drawn, as while the review loads", async () => {
  const refresh = vi.fn(() => Promise.resolve());
  function Page() {
    const page = usePageRefresh("pr", () => Promise.reject(Error("not this page's")));
    useCommandKeys((action) => (action.kind === "refresh" ? page.press() : undefined));
    return (
      <PageRefreshProvider value={page}>
        <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
          <LocalReview
            entry={{ ...entry, version_count: 1 }}
            clone="selected-clone"
            revision={0}
            changed={changed}
            generate={generate}
            refresh={refresh}
          />
        </UrlStateProvider>
      </PageRefreshProvider>
    );
  }
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise(() => {})),
  );
  await act(async () => root.render(<Page />));
  expect(node.textContent).toContain("Loading review");
  const key = new KeyboardEvent("keydown", { key: "r", ctrlKey: true, cancelable: true });
  act(() => {
    window.dispatchEvent(key);
  });
  await act(async () => {});
  expect(key.defaultPrevented).toBe(true);
  expect(refresh).toHaveBeenCalledTimes(1);
});
it("matches active PR jobs across clones while isolating GitHub hosts and PRs", () => {
  const earlier = job("running");
  const terminal = job("completed");
  expect(reviewJob(entry, [earlier, terminal])).toBe(earlier);
  expect(
    reviewJob(entry, [
      { ...earlier, repository: "enterprise.test/acme/demo" },
      { ...earlier, pr: 8 },
    ]),
  ).toBeUndefined();
  expect(reviewJob(entry, [job("failed"), terminal])).toBe(terminal);
});
it("says an archived pull request is archived, and unarchives it", async () => {
  const archived = () =>
    Array.from(node.querySelectorAll(".local-notice")).find((notice) =>
      notice.textContent?.startsWith("Archived."),
    );
  seedUIState("api/ui-state/inbox", {
    day: "2026-11-10",
    seen: {},
    snoozed: {},
    held: {},
    archived: { "acme/demo#7": 1 },
  });
  await render(job("queued"));
  expect(archived()!.textContent).toContain("doesn't show in your inboxes");
  await act(async () => archived()!.querySelector("button")!.click());
  expect(archived()).toBeUndefined();
});
it("shows queued initial generation and progress instead of an empty review", async () => {
  await render(job("queued"));
  expect(node.textContent).toContain("Review queued");
  expect(node.textContent).not.toContain("No generated review yet");
  expect(node.querySelector('[data-generation="pending"]')).not.toBeNull();
  expect(node.querySelector("[data-back]")!.getAttribute("data-back")).toBe("/s/test-ns/");
  expect(node.textContent).not.toContain("Started automatically");
});
it("shows a review as starting from the click, before the daemon answers", async () => {
  await act(async () =>
    root.render(
      <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
        <LocalReview
          entry={entry}
          clone="selected-clone"
          revision={0}
          job={job("failed")}
          starting
          changed={changed}
          generate={generate}
        />
      </UrlStateProvider>,
    ),
  );
  expect(node.textContent).toContain("Starting the review");
  expect(node.querySelector('[data-generation="pending"]')).not.toBeNull();
  // The failed job before it is not the one starting: nothing to cancel.
  expect(node.textContent).not.toContain("Cancel job");
});
it("says when the PR's job was started automatically", async () => {
  await render({ ...job("running"), automatic: true, trigger: "review_requested" });
  expect(node.textContent).toContain("Started automatically because your review was requested");
});
it("keeps the saved document readable while regenerating and updates after completion", async () => {
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  documentValue.summary.text = "Saved version";
  await render(job("running"), 0, { ...entry, version_count: 1 });
  expect(node.textContent).toContain("Saved version");
  expect(node.textContent).toContain("Generating review");
  documentValue.summary.text = "Completed version";
  await render(job("completed"), 1, { ...entry, version_count: 2, status: "current" });
  expect(node.textContent).toContain("Completed version");
  expect(node.textContent).not.toContain("Generating review");
  for (const [url] of vi.mocked(fetch).mock.calls) expect(url).toMatch(/^\/s\/test-ns\/api\//);
  expect(
    Array.from(node.querySelectorAll("button")).find(
      (button) => button.textContent === "Regenerate review",
    )!.disabled,
  ).toBe(false);
});
it("hands the viewer the review threads as GitHub has them now", async () => {
  const stored = structuredClone(example) as unknown as ReviewDocument;
  documentValue = stored;
  const threadReads: string[] = [];
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (path: string) => {
      if (path.includes("api/prs/review-threads")) {
        threadReads.push(path);
        return Response.json({ threads: [{ id: "T2" }], capped: false });
      }
      if (path.startsWith("/s/test-ns/api/document")) return Response.json(stored);
      if (path.startsWith("/s/test-ns/api/versions")) return Response.json([]);
      return Response.json({ available: true, sessions: [], commits: [] });
    }),
  );
  const pr = {
    ...entry.pull_request,
    repository: "example-org/taskline",
    number: 212,
    unresolved: 1,
  };
  const current: Entry = { ...entry, pull_request: pr, version_count: 1, status: "current" };
  await render(job("completed"), 0, current);
  expect(viewer.held.liveThreads?.(stored)).toEqual({
    unresolved: new Set(["T2"]),
    complete: true,
  });
  expect(threadReads).toEqual([
    expect.stringContaining("repository=example-org%2Ftaskline&pr=212&unresolved=1"),
  ]);
  // Another pull request's review keeps its own threads.
  expect(
    viewer.held.liveThreads?.({ ...stored, review: { ...stored.review, pull_request: 9 } }),
  ).toBeNull();
  // With none unresolved, every thread is resolved and nothing is asked.
  await render(job("completed"), 1, { ...current, pull_request: { ...pr, unresolved: 0 } });
  expect(viewer.held.liveThreads?.(stored)).toEqual({ unresolved: new Set(), complete: true });
  expect(threadReads).toHaveLength(1);
});
it("keeps saved content and offers retry when the completed review cannot be read", async () => {
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  documentValue.summary.text = "Saved version";
  await render(job("running"), 0, { ...entry, version_count: 1 });
  documentValue = null;
  await render(job("completed"), 1, { ...entry, version_count: 2, status: "current" });
  expect(node.textContent).toContain("Saved version");
  expect(node.textContent).toContain("The latest review could not be read");
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  documentValue.summary.text = "Retried version";
  await act(async () => {
    Array.from(node.querySelectorAll("button"))
      .find((button) => button.textContent === "Retry review")!
      .click();
  });
  expect(node.textContent).toContain("Retried version");
  expect(node.textContent).not.toContain("The latest review could not be read");
});
it("keeps linked sessions visible during refresh and isolates a different pull request", async () => {
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  const pending: ((response: Response) => void)[] = [];
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).startsWith("/s/test-ns/api/sessions?")
      ? new Promise<Response>((resolve) => pending.push(resolve))
      : original(...args),
  );
  const answer = (id: string, title: string) =>
    Response.json({
      available: true,
      sessions: [{ id, title, vendor: "claude_code" }],
      commits: [],
    });
  await render(job("completed"), 0, { ...entry, version_count: 1 });
  expect(node.querySelector('[data-sessions="loading"]')).not.toBeNull();
  await act(async () => pending.shift()!(answer("s1", "Original session")));
  const session = node.querySelector('[data-session-id="s1"]');
  expect(session).not.toBeNull();
  await render(job("completed"), 1, { ...entry, version_count: 1 });
  expect(node.querySelector('[data-sessions="ready"]')).not.toBeNull();
  expect(node.querySelector('[data-commits="ready"]')).not.toBeNull();
  expect(node.querySelector('[data-session-id="s1"]')).toBe(session);
  await act(async () => pending.shift()!(answer("s1", "Updated session")));
  expect(session!.textContent).toBe("Updated session");
  await render(job("completed"), 2, { ...entry, version_count: 1 });
  await render(job("completed"), 3, {
    ...entry,
    version_count: 1,
    pull_request: { ...entry.pull_request, number: 8 },
  });
  expect(node.querySelector('[data-sessions="loading"]')).not.toBeNull();
  expect(node.querySelector('[data-session-id="s1"]')).toBeNull();
  await act(async () => pending.shift()!(answer("s1", "Stale response")));
  expect(node.querySelector('[data-sessions="loading"]')).not.toBeNull();
  await act(async () => pending.shift()!(answer("s2", "Other pull request")));
  expect(node.querySelector('[data-session-id="s2"]')!.textContent).toBe("Other pull request");
  expect(node.textContent).not.toContain("Stale response");
});
it.each(["cancelled", "failed", "interrupted"])(
  "terminal %s ends pending UI even while the index still says generating",
  async (state) => {
    await render(job("running"));
    await render(
      { ...job(state), reason: state === "failed" ? "provider_unavailable" : undefined },
      1,
      { ...entry, status: "generating" },
    );
    expect(node.textContent).toContain(
      state === "failed" ? "The review couldn't be generated" : `Review generation was ${state}`,
    );
    expect(node.querySelector('[data-generation="pending"]')).toBeNull();
    expect(
      Array.from(node.querySelectorAll("button")).some(
        (button) =>
          button.textContent === (state === "failed" ? "Try again" : "Generate review") &&
          !button.disabled,
      ),
    ).toBe(true);
    if (state === "failed") expect(node.textContent).toContain("provider unavailable");
  },
);
it("shows cancellation errors and keeps the active job available for retry", async () => {
  cancelFails = true;
  await render(job("running"));
  const cancel = Array.from(node.querySelectorAll("button")).find(
    (button) => button.textContent === "Cancel job",
  )!;
  await act(async () => cancel.click());
  expect(node.textContent).toContain("The job could not be cancelled. Try again.");
  expect(cancel.disabled).toBe(false);
  expect(changed).not.toHaveBeenCalled();
  cancelFails = false;
  await act(async () => cancel.click());
  expect(changed).toHaveBeenCalledOnce();
});

it("keeps the PR page through queued, running and completed SSE states across clone stores", async () => {
  let currentJob = job("queued");
  let indexed = { ...entry };
  const events: EventTarget[] = [];
  vi.stubGlobal(
    "EventSource",
    class extends EventTarget {
      constructor() {
        super();
        events.push(this);
      }
      close() {}
    },
  );
  const original = globalThis.fetch;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, ...args: unknown[]) =>
      path === "/s/test-ns/api/repos"
        ? Response.json(
            ["selected-clone", "another-clone"].map((id) => ({
              id,
              repository: "acme/demo",
              available: true,
              path: "/fixture",
              settings: { automatic: false },
            })),
          )
        : path.startsWith("/s/test-ns/api/index")
          ? Response.json({ entries: [indexed], problems: [] })
          : path === "/s/test-ns/api/jobs"
            ? Response.json({ jobs: [currentJob] })
            : path === "/s/test-ns/api/prs?view=health"
              ? Response.json([])
              : path === "/s/test-ns/api/health"
                ? Response.json({})
                : original(path, ...(args as [])),
    ),
  );
  history.replaceState(null, "", "/s/test-ns/?clone=selected-clone&pr=7");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Review queued");
  currentJob = job("running");
  indexed = { ...entry, clone_id: "another-clone", status: "generating" };
  await act(async () => events[0]!.dispatchEvent(new Event("progress")));
  expect(node.textContent).toContain("Generating the review");
  expect(node.textContent).not.toContain("No generated review yet.");
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  documentValue.summary.text = "Published review from the job clone";
  currentJob = job("completed");
  indexed = { ...indexed, status: "current", version_count: 1 };
  await act(async () => events[0]!.dispatchEvent(new Event("index")));
  expect(node.textContent).toContain("Published review from the job clone");
  expect(node.textContent).not.toContain("Generating review");
  expect(
    Array.from(node.querySelectorAll("button")).find(
      (button) => button.textContent === "Regenerate review",
    )!.disabled,
  ).toBe(false);
});
it("reads the open pull request's document again for an index event, not for a job's progress", async () => {
  const events: EventTarget[] = [];
  vi.stubGlobal(
    "EventSource",
    class extends EventTarget {
      constructor() {
        super();
        events.push(this);
      }
      close() {}
    },
  );
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  const original = globalThis.fetch;
  const documents = () =>
    vi.mocked(fetch).mock.calls.filter(([path]) => String(path).includes("api/document")).length;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, ...args: unknown[]) =>
      path === "/s/test-ns/api/repos"
        ? Response.json([
            {
              id: "selected-clone",
              repository: "acme/demo",
              available: true,
              path: "/fixture",
              settings: { automatic: false },
            },
          ])
        : path.startsWith("/s/test-ns/api/index")
          ? Response.json({
              entries: [{ ...entry, status: "current", version_count: 1 }],
              problems: [],
            })
          : path === "/s/test-ns/api/jobs"
            ? Response.json({ jobs: [job("running")] })
            : path === "/s/test-ns/api/prs?view=health"
              ? Response.json([])
              : original(path, ...(args as [])),
    ),
  );
  history.replaceState(null, "", "/s/test-ns/?clone=selected-clone&pr=7");
  await act(async () => root.render(<App />));
  const loaded = documents();
  expect(loaded).toBeGreaterThan(0);
  for (let i = 0; i < 3; i++)
    await act(async () => events[0]!.dispatchEvent(new Event("progress")));
  expect(documents()).toBe(loaded);
  await act(async () => events[0]!.dispatchEvent(new Event("index")));
  expect(documents()).toBeGreaterThan(loaded);
});
it("opens the description a source chip cites in a panel, and another pull request in the app", async () => {
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  Object.defineProperty(HTMLDialogElement.prototype, "close", {
    configurable: true,
    value() {
      this.open = false;
    },
  });
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).includes("api/prs/description")
      ? Promise.resolve(
          Response.json({
            body: "## Intro\n\nHello\n\n## Validation\n\nRan the **suite**.",
            url: "https://github.com/acme/demo/pull/7",
          }),
        )
      : original(...args),
  );
  await render(job("completed"));
  await act(async () =>
    node.querySelector<HTMLButtonElement>('[data-source="description"]')!.click(),
  );
  const dialog = node.querySelector("dialog")!;
  expect(dialog.textContent).toContain("Description of #7");
  expect(dialog.querySelector("strong")?.textContent).toBe("suite");
  expect(dialog.querySelector(".local-description-cited")?.textContent).toBe("Validation");
  expect(
    vi
      .mocked(fetch)
      .mock.calls.some(([url]) =>
        String(url).endsWith("api/prs/description?repository=acme%2Fdemo&pr=7"),
      ),
  ).toBe(true);
  expect(dialog.querySelector<HTMLAnchorElement>("a[href*='github.com']")?.textContent).toContain(
    "View on GitHub",
  );
  await act(async () => {
    dialog.querySelector<HTMLButtonElement>('button[aria-label="Close"]')!.click();
  });
  expect(node.querySelector("dialog")).toBeNull();

  await act(async () =>
    node.querySelector<HTMLButtonElement>('[data-source="pull-request"]')!.click(),
  );
  expect(location.search).toBe("?clone=selected-clone&pr=9");
  // Opened from an inbox, the linked pull request keeps it for Back.
  await act(async () =>
    root.render(
      <UrlStateProvider value={{ search: new URLSearchParams("inbox=work"), update: () => {} }}>
        <LocalReview
          entry={entry}
          clone="selected-clone"
          revision={0}
          job={job("completed")}
          changed={changed}
          generate={generate}
        />
      </UrlStateProvider>,
    ),
  );
  await act(async () =>
    node.querySelector<HTMLButtonElement>('[data-source="pull-request"]')!.click(),
  );
  expect(location.search).toBe("?inbox=work&clone=selected-clone&pr=9");
});

it("opens the pull request description from the header button and with d, without loading it by default", async () => {
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  Object.defineProperty(HTMLDialogElement.prototype, "close", {
    configurable: true,
    value() {
      this.open = false;
    },
  });
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).includes("api/prs/description")
      ? Promise.resolve(
          Response.json({
            body: "## Summary\n\nAdds the **description** trigger.",
            url: "https://github.com/acme/demo/pull/7",
          }),
        )
      : original(...args),
  );
  await render(job("completed"));
  // Not fetched or shown until the reader asks for it.
  expect(node.querySelector("dialog")).toBeNull();
  expect(
    vi.mocked(fetch).mock.calls.some(([url]) => String(url).includes("api/prs/description")),
  ).toBe(false);

  const trigger = [...node.querySelectorAll("button")].find((button) =>
    button.textContent?.includes("PR description"),
  )!;
  expect(trigger).toBeTruthy();
  await act(async () => trigger.click());
  const dialog = node.querySelector("dialog")!;
  expect(dialog.textContent).toContain("Description of #7");
  expect(dialog.textContent).toContain("Adds the description trigger.");
  // The scrolling body takes focus on open, not the Close button, and j/k scroll it.
  const scroller = dialog.querySelector<HTMLDivElement>('[role="document"]')!;
  expect(document.activeElement).toBe(scroller);
  expect(document.activeElement).not.toBe(
    dialog.querySelector<HTMLButtonElement>('button[aria-label="Close"]'),
  );
  Object.defineProperty(scroller, "clientHeight", { configurable: true, value: 300 });
  const scrolled: ScrollToOptions[] = [];
  scroller.scrollBy = ((options: ScrollToOptions) => {
    scrolled.push(options);
  }) as typeof scroller.scrollBy;
  await act(async () => {
    scroller.dispatchEvent(new KeyboardEvent("keydown", { key: "j", bubbles: true }));
    scroller.dispatchEvent(new KeyboardEvent("keydown", { key: "k", bubbles: true }));
  });
  expect(scrolled.map((call) => Math.round(call.top ?? 0))).toEqual([99, -99]);
  // Clicking the backdrop closes the dialog; clicking inside does not.
  await act(async () => dialog.querySelector("h2")!.click());
  expect(node.querySelector("dialog")).not.toBeNull();
  await act(async () => dialog.click());
  expect(node.querySelector("dialog")).toBeNull();

  // The d shortcut opens the same dialog from anywhere on the page.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "d", bubbles: true }));
  });
  expect(node.querySelector("dialog")?.textContent).toContain("Adds the description trigger.");
});

it("renders extracted pull request description images from the review's attachments", async () => {
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  Object.defineProperty(HTMLDialogElement.prototype, "close", {
    configurable: true,
    value() {
      this.open = false;
    },
  });
  const base = example as unknown as ReviewDocument;
  const assetUrl =
    "https://github.com/user-attachments/assets/0f3b8c1e-5a4d-4e6f-9a7b-1c2d3e4f5a6b";
  documentValue = {
    ...base,
    review: { ...base.review, repository: "acme/demo", pull_request: 7, version: 2 },
    index: {
      ...base.index,
      attachments: [
        {
          id: "att_0123456789abcdef0123456789abcdef",
          position: 1,
          source_url: assetUrl,
          content_type: "image/png",
          width: 400,
          height: 800,
          alt: "pairing-light",
        },
      ],
    },
  };
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).includes("api/prs/description")
      ? Promise.resolve(
          Response.json({
            body: `![pairing-light](${assetUrl})\n\n![external](https://example.com/other.png)`,
            url: "https://github.com/acme/demo/pull/7",
          }),
        )
      : original(...args),
  );
  await render(job("completed"), 0, { ...entry, status: "current", version_count: 2 });
  const trigger = [...node.querySelectorAll("button")].find((button) =>
    button.textContent?.includes("PR description"),
  )!;
  await act(async () => trigger.click());
  const dialog = node.querySelector("dialog")!;
  const img = dialog.querySelector<HTMLImageElement>("img")!;
  expect(img).not.toBeNull();
  expect(img.getAttribute("src")).toBe(
    "/s/test-ns/api/attachments/att_0123456789abcdef0123456789abcdef?clone=selected-clone&pr=7&version=2",
  );
  expect(img.getAttribute("alt")).toBe("pairing-light");
  // External images not extracted by baum stay inert text.
  expect(dialog.querySelectorAll("img")).toHaveLength(1);
  expect(dialog.textContent).toContain("external");
  // Clicking the image opens ImageViewer as a separate modal dialog.
  await act(async () => img.closest("button")!.click());
  expect(node.querySelectorAll("dialog")).toHaveLength(2);
});
it("opens a file a context chip cites in a panel, marking its symbol's definition", async () => {
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  documentValue = structuredClone(example) as unknown as ReviewDocument;
  const content = [
    "package queue",
    "",
    "// Backoff is used by Retry.",
    "func Retry() { Backoff(1) }",
    "",
    "func Backoff(attempt int) int {",
    "\treturn attempt * 2",
    "}",
  ].join("\n");
  const original = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockImplementation((...args) =>
    String(args[0]).includes("api/file?")
      ? Promise.resolve(Response.json({ path: "queue/retry.go", content, truncated: false }))
      : original(...args),
  );
  await render(job("completed"), 0, { ...entry, version_count: 1, status: "current" });
  await act(async () =>
    node.querySelector<HTMLButtonElement>('[data-source="repository-file"]')!.click(),
  );
  const dialog = node.querySelector("dialog")!;
  expect(dialog.querySelector("h2")?.textContent).toBe("queue/retry.go");
  expect(dialog.textContent).toContain("Backoff");
  expect(
    vi
      .mocked(fetch)
      .mock.calls.some(([url]) =>
        String(url).includes("api/file?clone=selected-clone&pr=7&path=queue%2Fretry.go"),
      ),
  ).toBe(true);
  const lines = [...dialog.querySelectorAll(".local-file-line")];
  expect(lines).toHaveLength(8);
  // The definition is marked, not the earlier lines that only mention it.
  const marked = dialog.querySelector(".local-file-line[data-marked]");
  expect(marked?.querySelector(".local-file-number")?.textContent).toBe("6");
  expect(marked?.querySelector(".local-file-text")?.textContent).toBe(
    "func Backoff(attempt int) int {",
  );
  expect(dialog.querySelector<HTMLAnchorElement>("a[href*='github.com']")?.textContent).toContain(
    "View on GitHub",
  );
  await act(async () => {
    dialog.querySelector<HTMLButtonElement>('button[aria-label="Close"]')!.click();
  });
  expect(node.querySelector("dialog")).toBeNull();
});
it("offers Merge in the PR page header only for an open, ready pull request", async () => {
  await render(job("completed"));
  expect(node.textContent).not.toContain("Merge…");
  await render(job("completed"), 0, { ...entry, merge: "ready" });
  expect(node.textContent).toContain("Merge…");
  await render(job("completed"), 0, {
    ...entry,
    merge: "ready",
    pull_request: { ...entry.pull_request, draft: true },
  });
  expect(node.textContent).not.toContain("Merge…");
});
it("offers Re-run checks and Update branch in the PR page header when they apply", async () => {
  const withPush = { ...entry.pull_request, viewer_can_push: true };
  await render(job("completed"));
  expect(node.textContent).not.toContain("Re-run checks");
  expect(node.textContent).not.toContain("Update branch");
  await render(job("completed"), 0, { ...entry, checks: "failing", pull_request: withPush });
  await act(async () => node.querySelector<HTMLButtonElement>(".local-status-menu")!.click());
  expect(node.textContent).toContain("Re-run checks");
  expect(node.textContent).not.toContain("Update branch");
  await render(job("completed"), 0, {
    ...entry,
    merge: "blocked",
    pull_request: { ...withPush, behind: true },
  });
  await act(async () => node.querySelector<HTMLButtonElement>(".local-status-menu")!.click());
  expect(node.textContent).toContain("Update branch");
  expect(node.textContent).not.toContain("Re-run checks");
  // Without push access neither is offered.
  await render(job("completed"), 0, {
    ...entry,
    checks: "failing",
    pull_request: { ...withPush, behind: true, viewer_can_push: false },
  });
  expect(node.textContent).not.toContain("Re-run checks");
  expect(node.textContent).not.toContain("Update branch");
});
it("leads with the fix of a broken pull request and follows its job", async () => {
  const fix = vi.fn();
  const broken: Entry = {
    ...entry,
    merge: "conflict",
    pull_request: { ...entry.pull_request, viewer_can_push: true },
  };
  const fixJob = (state: string, patch: Partial<Job> = {}): Job => ({
    ...job(state),
    kind: "fix",
    fix: { conflicts: true, head_ref: "feature" },
    head_sha: "head",
    phase: "merging",
    ...patch,
  });
  const show = (current?: Job, fixState?: FixState) =>
    act(async () =>
      root.render(
        <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
          <LocalReview
            entry={broken}
            clone="selected-clone"
            revision={0}
            changed={changed}
            generate={generate}
            fix={fix}
            fixState={fixState}
            fixJob={current}
          />
        </UrlStateProvider>,
      ),
    );
  await show();
  await act(async () => node.querySelector<HTMLButtonElement>(".local-status-menu")!.click());
  const button = Array.from(node.querySelectorAll("button")).find(
    (b) => b.textContent === "Fix conflicts",
  )!;
  await act(async () => button.click());
  expect(fix).toHaveBeenCalled();
  // The fix starts at once and the page answers the click.
  expect(node.querySelector("dialog")).toBeNull();
  await show(undefined, { starting: true, error: "" });
  expect(node.textContent).toContain("Starting the fix");
  expect(node.querySelector(".local-status-menu")).toBeNull();
  // A fix the daemon refused says why on the page.
  await show(undefined, {
    starting: false,
    error: "Your GitHub account can't push to this repository.",
  });
  expect(node.textContent).toContain(
    "Couldn't start the fix: Your GitHub account can't push to this repository.",
  );
  await show(fixJob("running"));
  expect(node.textContent).toContain("Fix conflicts: Merging the base branch");
  expect(node.textContent).toContain("Fixing");
  expect(node.querySelector(".local-status-menu")).toBeNull();
  await show(
    fixJob("completed", {
      commit: "abcdef1234567890",
      commit_url: "https://github.com/acme/demo/commit/abcdef1234567890",
    }),
  );
  expect(node.textContent).toContain("Fix conflicts: pushed abcdef1 to feature");
  await show(fixJob("failed", { reason: "push_rejected" }));
  expect(node.textContent).toContain("GitHub refused the push");
});
it("keeps a pull request's fix runs one fold away and opens the latest transcript with t", async () => {
  const fixRun = (id: string, state: string, patch: Partial<Job> = {}): Job => ({
    ...job(state),
    id,
    kind: "fix",
    fix: { checks: true },
    has_transcript: true,
    created_at: new Date(Date.now() - 2 * 3600_000).toISOString(),
    ...patch,
  });
  const pushed = fixRun("fix-2", "completed", { head_sha: "old", commit: "abcdef1234567890" });
  const failed = fixRun("fix-1", "failed", { head_sha: "older", reason: "push_rejected" });
  const show = (fixJob: Job | undefined, fixRuns: Job[]) =>
    act(async () =>
      root.render(
        <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
          <LocalReview
            entry={entry}
            clone="selected-clone"
            revision={0}
            changed={changed}
            generate={generate}
            fixJob={fixJob}
            fixRuns={fixRuns}
          />
        </UrlStateProvider>,
      ),
    );
  const press = (key: string) =>
    act(async () => {
      document.body.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
    });
  // No fix yet: nothing to show and t does nothing.
  await show(undefined, []);
  expect(node.querySelector(".local-fix-runs")).toBeNull();
  await press("t");
  expect(location.search).toBe("");
  // The head moved on since: the notice is gone but the runs stay, folded.
  await show(pushed, [pushed, failed]);
  expect(node.querySelector('[aria-label="Fix"]')).toBeNull();
  const runs = node.querySelector<HTMLDetailsElement>(".local-fix-runs")!;
  expect(runs.open).toBe(false);
  expect(runs.querySelector("summary")!.textContent).toBe("2 fix runs, the last 2 hours agot");
  const lines = Array.from(runs.querySelectorAll("li")).map((li) => li.textContent);
  expect(lines).toEqual([
    "2 hours agoFix CI: pushed abcdef1Transcript",
    "2 hours agoFix CI: failed: GitHub refused the push, usually because the branch moved on. Nothing was force-pushed.Transcript",
  ]);
  await press("t");
  expect(location.search).toBe("?page=jobs&job=fix-2");
  // A running fix shows in its notice, Watch with its key; the rest are earlier runs.
  history.replaceState(null, "", "/s/test-ns/");
  const running = fixRun("fix-3", "running", { head_sha: "head", phase: "fixing" });
  await show(running, [running, pushed, failed]);
  const watch = Array.from(node.querySelectorAll('[aria-label="Fix"] a')).find((a) =>
    a.textContent?.startsWith("Watch"),
  )!;
  expect(watch.querySelector(".key-hint")!.textContent).toBe("t");
  expect(node.querySelector(".local-fix-runs summary")!.textContent).toBe("2 earlier fix runs");
  await press("t");
  expect(location.search).toBe("?page=jobs&job=fix-3");
});

it("times a saved review across canceled reads until React commits the document", async () => {
  vi.useFakeTimers({
    toFake: ["performance", "setTimeout", "clearTimeout", "setInterval", "clearInterval"],
  });
  try {
    const reports: Record<string, unknown>[] = [];
    let finish: ((response: Response) => void) | undefined;
    const disconnect = vi.fn();
    vi.stubGlobal(
      "PerformanceObserver",
      class {
        static supportedEntryTypes = ["resource"];
        observe() {}
        disconnect = disconnect;
        takeRecords() {
          return [
            {
              name: new URL("/s/test-ns/api/document?clone=selected-clone&pr=7", location.href)
                .href,
              startTime: 1,
              requestStart: 80,
              responseEnd: 1200,
            },
            {
              name: new URL("/s/test-ns/api/document?clone=selected-clone&pr=7", location.href)
                .href,
              startTime: 1200,
              requestStart: 1250,
              responseStart: 1300,
              responseEnd: 1400,
            },
          ];
        }
      },
    );
    vi.stubGlobal(
      "fetch",
      mockStateFetch(async (path, init) => {
        if (path.includes("api/document?"))
          return new Promise<Response>((resolve) => {
            finish = resolve;
          });
        if (path.includes("api/debug/review-load")) reports.push(JSON.parse(String(init?.body)));
        return Response.json([]);
      }),
    );
    const saved = { ...entry, version_count: 1 };
    await render(job("completed"), 0, saved);
    await act(async () => vi.advanceTimersByTimeAsync(1200));
    await render(job("completed"), 1, saved);
    expect(reports).toEqual([]);
    await act(async () => vi.advanceTimersByTimeAsync(900));
    expect(reports).toHaveLength(1);
    expect(reports[0]).toMatchObject({ outcome: "pending", attempts: 2, aborts: 1, elapsed: 2000 });
    await act(async () => finish?.(Response.json(example)));
    expect(reports).toHaveLength(2);
    expect(reports[1]).toMatchObject({
      load: reports[0]?.load,
      outcome: "committed",
      elapsed: 2100,
      ready: 2100,
      maxDelay: 0,
      previous: [
        { number: 1, canceled: 1200, reason: "index", document: { fetch: 0, send: 80, end: 1200 } },
      ],
      document: { fetch: 1200, send: 1250, first: 1300, end: 1400 },
    });
    expect(reports[0]?.pending).toBeGreaterThanOrEqual(1);
    expect(reports[0]?.peakPending).toBeGreaterThanOrEqual(1);
    expect(JSON.stringify(reports)).not.toMatch(/selected-clone|test-ns/);
    expect(disconnect).toHaveBeenCalledOnce();
  } finally {
    vi.useRealTimers();
  }
});

it("reports a slow tile fetch that fails, but stays silent for a fast read", async () => {
  vi.useFakeTimers({ toFake: ["performance", "setTimeout", "clearTimeout"] });
  try {
    const reports: Record<string, unknown>[] = [];
    let fail: (() => void) | undefined;
    vi.stubGlobal(
      "fetch",
      mockStateFetch(async (path, init) => {
        if (path.includes("api/document?")) return Response.json({ schema: "baum.review/2" });
        if (path.includes("api/tiles?"))
          return new Promise<Response>((resolve) => {
            fail = () => resolve(new Response("failed", { status: 500 }));
          });
        if (path.includes("api/debug/review-load")) reports.push(JSON.parse(String(init?.body)));
        return Response.json([]);
      }),
    );
    const saved = { ...entry, version_count: 1 };
    await render(job("completed"), 0, saved);
    await act(async () => fail?.());
    expect(reports).toEqual([]);
    await render(job("completed"), 1, saved);
    await act(async () => vi.advanceTimersByTimeAsync(2200));
    await act(async () => fail?.());
    expect(reports).toHaveLength(2);
    expect(reports[1]).toMatchObject({ outcome: "failed", attempts: 1, tiles: { fetch: 0 } });
  } finally {
    vi.useRealTimers();
  }
});

it("bounds refresh history and records a blocked event loop when leaving a review", async () => {
  const reports: Record<string, unknown>[] = [];
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (path, init) => {
      if (path.includes("api/document?"))
        return new Promise<Response>((_, reject) => {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("Aborted", "AbortError")),
          );
        });
      if (path.includes("api/debug/review-load")) reports.push(JSON.parse(String(init?.body)));
      return Response.json([]);
    }),
  );
  const clock = vi.spyOn(performance, "now").mockReturnValue(0);
  try {
    for (let revision = 0; revision < 18; revision++) {
      await render(job("completed"), revision, { ...entry, version_count: 1 });
    }
    // Advance the clock without letting the sample timer run.
    clock.mockReturnValue(3000);
    await act(async () => root.render(null));
    expect(reports).toHaveLength(1);
    expect(reports[0]).toMatchObject({
      outcome: "left",
      attempts: 18,
      aborts: 18,
      number: 18,
      reason: "left",
      canceled: 3000,
      maxDelay: 2750,
      delayedAt: 3000,
    });
    const previous = reports[0]?.previous as { number: number }[];
    expect(previous).toHaveLength(15);
    expect(previous.map((read) => read.number)).toEqual([
      1, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17,
    ]);
  } finally {
    clock.mockRestore();
  }
});
