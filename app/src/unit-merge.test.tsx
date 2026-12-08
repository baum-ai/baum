import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Entry } from "./api";
import { BASE_MOVED_PAUSE_MS, type MergeOptions } from "./merge";
import { ToastProvider } from "./toast";
import { mergeOrder, UnitMergeButton } from "./unit-merge";
import type { Unit } from "./units";

type Shape = {
  merge?: Entry["merge"];
  created?: string;
  head?: string;
  base?: string;
};
const entry = (number: number, shape: Shape = {}): Entry => {
  const merge = shape.merge ?? "ready";
  const state = { review: "approved", checks: "passing", merge, unresolved: 0 } as const;
  return {
    pull_request: {
      repository: "acme/demo",
      number,
      title: `Change ${number}`,
      url: `https://github.com/acme/demo/pull/${number}`,
      head_sha: `head-${number}`,
      head_ref: shape.head ?? `branch-${number}`,
      base_ref: shape.base ?? "main",
      created_at: shape.created ?? `2026-11-${String(number).padStart(2, "0")}T10:00:00Z`,
      state: "OPEN",
      draft: merge === "draft",
      fork: false,
      authored_by_me: true,
      review_requested_from_me: false,
      author_has_write: true,
      team_membership_known: true,
      viewer_can_push: true,
      unresolved_capped: false,
      ...state,
    },
    clone_id: "clone",
    status: "current",
    version_count: 1,
    latest: null,
    risk_score: null,
    historical: false,
    stale: false,
    unresolved_capped: false,
    review_minutes: null,
    ...state,
  };
};
const numbers = (entries: Entry[]) => entries.map((e) => e.pull_request.number);

it("merges in stack order, then the oldest first", () => {
  // #4 is stacked on #9, which is stacked on #6; #2 and #5 stand alone.
  const entries = [
    entry(4, { base: "branch-9" }),
    entry(5),
    entry(9, { base: "branch-6", created: "2026-11-01T09:00:00Z" }),
    entry(2),
    entry(6),
  ];
  expect(numbers(mergeOrder(entries))).toEqual([2, 5, 6, 9, 4]);
  // A fork's head branch is not the repository's: nothing is stacked on a
  // newer fork whose branch is called main.
  const fork = entry(9, { head: "main" });
  fork.pull_request.fork = true;
  expect(numbers(mergeOrder([fork, entry(3)]))).toEqual([3, 9]);
  // A cycle still places every pull request, the oldest first.
  expect(
    numbers(mergeOrder([entry(3, { base: "branch-1" }), entry(1, { base: "branch-3" })])),
  ).toEqual([1, 3]);
  // The base GitHub answered stands over the listed one.
  const listedOnMain = [entry(1), entry(2)];
  expect(
    numbers(mergeOrder(listedOnMain, (e) => (e.pull_request.number === 1 ? "branch-2" : "main"))),
  ).toEqual([2, 1]);
});

const unit = (members: { number: number; state?: string }[]): Unit => ({
  id: "unit",
  kind: "feature",
  title: "A unit",
  intent: "",
  reasons: [],
  pull_requests: members.map(({ number, state }) => ({
    number,
    title: `Change ${number}`,
    state: state ?? "open",
    url: "",
    review_page: true,
    method: "pr_created",
    confidence: 1,
    reason: "",
  })),
  issues: [],
  sessions: [],
});
const options = (number: number, base = "main", mergeable = "MERGEABLE"): MergeOptions => ({
  methods: ["MERGE", "SQUASH"],
  default: "SQUASH",
  state: "OPEN",
  draft: false,
  head_sha: `head-${number}`,
  base_ref: base,
  mergeable,
  merge_state_status: "CLEAN",
});

let root: Root;
let node: HTMLDivElement;
let merges: { pr: number; method: string; head_sha: string }[];
let refuse: Record<number, string | { code: string; message: string; times: number }>;
let bases: Record<number, string>;
let mergeable: Record<number, string>;
let unreadable: Set<number>;
let gate: Record<number, Promise<void>>;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  merges = [];
  refuse = {};
  bases = {};
  mergeable = {};
  unreadable = new Set();
  gate = {};
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  vi.stubGlobal("fetch", async (input: string, init?: RequestInit) => {
    const url = new URL(String(input), "http://app/");
    if (url.pathname.endsWith("api/prs/merge-options")) {
      const pr = Number(url.searchParams.get("pr"));
      if (unreadable.has(pr))
        return Response.json(
          { code: "failed", message: "GitHub is unreachable." },
          { status: 502 },
        );
      return Response.json(options(pr, bases[pr], mergeable[pr]));
    }
    const body = JSON.parse(String(init?.body));
    merges.push({ pr: body.pr, method: body.method, head_sha: body.head_sha });
    await gate[body.pr];
    const refusal = refuse[body.pr];
    if (typeof refusal === "string")
      return Response.json({ code: "blocked", message: refusal }, { status: 422 });
    if (refusal && refusal.times-- > 0)
      return Response.json({ code: refusal.code, message: refusal.message }, { status: 409 });
    return Response.json({ merged: true });
  });
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const button = (text: string) =>
  Array.from(node.querySelectorAll("button")).find((b) => b.textContent?.startsWith(text))!;
const box = (number: number) =>
  node.querySelector<HTMLInputElement>(`[data-unit-merge="${number}"] input`)!;
const close = () => node.querySelector<HTMLButtonElement>('button[aria-label="Close"]')!;
const row = (number: number) => node.querySelector(`[data-unit-merge="${number}"]`)!.textContent;
const changed = vi.fn(async () => {});
/** Renders the button as a page does, or nothing once `shown` is false (the
 *  page was left). */
const render = (members: Unit, entries: Entry[], shown = true) =>
  act(async () =>
    root.render(
      <ToastProvider>
        {shown ? <UnitMergeButton unit={members} entries={entries} changed={changed} /> : null}
      </ToastProvider>,
    ),
  );
const open = async (members: Unit, entries: Entry[]) => {
  // GitHub answers each with the base the list shows, unless a test says.
  for (const e of entries) bases[e.pull_request.number] ??= e.pull_request.base_ref!;
  changed.mockClear();
  await render(members, entries);
  await act(async () => button("Merge…").click());
  return changed;
};

it("picks only what GitHub reports ready, and never merges before the reader confirms", async () => {
  await open(unit([{ number: 1 }, { number: 2 }, { number: 3 }, { number: 4, state: "merged" }]), [
    entry(1),
    entry(2, { merge: "conflict" }),
    entry(3, { merge: "blocked" }),
  ]);
  expect(box(1).checked).toBe(true);
  expect(box(2).disabled).toBe(true);
  expect(row(2)).toContain("It has a merge conflict. Resolve it first.");
  expect(box(3).disabled).toBe(false);
  expect(box(3).checked).toBe(false);
  expect(box(4).disabled).toBe(true);
  expect(row(4)).toContain("Merged");
  expect(merges).toEqual([]);
  await act(async () => box(3).click());
  await act(async () => button("Merge 2 pull requests").click());
  expect(merges).toEqual([
    { pr: 1, method: "SQUASH", head_sha: "head-1" },
    { pr: 3, method: "SQUASH", head_sha: "head-3" },
  ]);
});

it("shows each pull request's approval, checks and merge state apart", async () => {
  const blocked = entry(1, { merge: "blocked" });
  const conflict = entry(2, { merge: "conflict" });
  conflict.checks = "failing";
  await open(unit([{ number: 1 }, { number: 2 }]), [blocked, conflict]);
  // Blocked on GitHub, its checks still say they pass.
  expect(row(1)).toContain("Approved");
  expect(row(1)).toContain("Checks passing");
  expect(row(1)).toContain("Blocked");
  // A conflict and failing checks are both named.
  expect(row(2)).toContain("Checks failing");
  expect(row(2)).toContain("Conflict");
});

it("stops at the first failure and says what merged and what was not tried", async () => {
  refuse[2] = "Required checks have not passed yet.";
  const changed = await open(unit([{ number: 3 }, { number: 1 }, { number: 2 }]), [
    entry(3),
    entry(1),
    entry(2),
  ]);
  await act(async () => button("Merge 3 pull requests").click());
  expect(merges.map((m) => m.pr)).toEqual([1, 2]);
  expect(row(1)).toContain("Merged");
  expect(row(2)).toContain("Required checks have not passed yet.");
  expect(row(2)).toContain("Not merged");
  expect(row(3)).toContain("Not tried");
  expect(node.textContent).toContain(
    "Merged 1 of 3. Merging stopped at #2; the pull requests after it were not tried.",
  );
  expect(changed).toHaveBeenCalledOnce();
  // The dialog says it all: no toast covers it.
  expect(node.querySelector(".local-toast")).toBeNull();
});

it("keeps merging once the page is left, and a toast says what merged, what failed and what was not tried", async () => {
  refuse[2] = "Required checks have not passed yet.";
  let release!: () => void;
  gate[1] = new Promise((resolve) => (release = resolve));
  const members = unit([{ number: 1 }, { number: 2 }, { number: 3 }, { number: 4 }]);
  const entries = [entry(1), entry(2), entry(3), entry(4)];
  await open(members, entries);
  await act(async () => button("Merge 4 pull requests").click());
  expect(merges.map((m) => m.pr)).toEqual([1]);
  // The page is left while #1 is merging.
  await render(members, entries, false);
  expect(node.querySelector("dialog")).toBeNull();
  await act(async () => release());
  expect(merges.map((m) => m.pr)).toEqual([1, 2]);
  const toast = node.querySelector(".local-toast")!;
  expect(toast.textContent).toContain("Merged 1 of 4 pull requests on GitHub");
  expect(toast.textContent).toContain(
    "#2 was not merged, so #3, #4 were not tried: Required checks have not passed yet.",
  );
  expect(changed).toHaveBeenCalledOnce();
});

it("shows Merging… while a left run goes on, and no toast for a dialog the reader closed", async () => {
  let release!: () => void;
  gate[1] = new Promise((resolve) => (release = resolve));
  const members = unit([{ number: 1 }, { number: 2 }]);
  const entries = [entry(1), entry(2)];
  await open(members, entries);
  await act(async () => button("Merge 2 pull requests").click());
  // Left and opened again while #1 merges: no second run can start.
  await render(members, entries, false);
  await render(members, entries);
  expect(button("Merging…").disabled).toBe(true);
  expect(button("Merge…")).toBeUndefined();
  await act(async () => release());
  expect(merges.map((m) => m.pr)).toEqual([1, 2]);
  expect(button("Merge…")).toBeDefined();
  // A run whose dialog the reader closed before the page read the unit
  // again tells nothing more.
  await act(async () =>
    node
      .querySelector(".local-toast-close")
      ?.dispatchEvent(new MouseEvent("click", { bubbles: true })),
  );
  let reread!: () => void;
  changed.mockImplementationOnce(() => new Promise<void>((resolve) => (reread = resolve)));
  await act(async () => button("Merge…").click());
  await act(async () => button("Merge 2 pull requests").click());
  await act(async () => close().click());
  await render(members, entries, false);
  await act(async () => reread());
  expect(node.querySelector(".local-toast")).toBeNull();
});

it("keeps the dialog and its outcome once the last open pull request merged", async () => {
  const entries = [entry(1), entry(2)];
  await open(unit([{ number: 1 }, { number: 2 }]), entries);
  await act(async () => button("Merge 2 pull requests").click());
  // The page reads the unit again: nothing is open, so no Merge… button.
  await render(
    unit([
      { number: 1, state: "merged" },
      { number: 2, state: "merged" },
    ]),
    entries,
  );
  expect(button("Merge…")).toBeUndefined();
  expect(node.querySelector("dialog")).not.toBeNull();
  expect(row(1)).toContain("Merged");
  expect(row(2)).toContain("Merged");
  await act(async () => close().click());
  expect(node.querySelector("dialog")).toBeNull();
});

it("tries a merge once more when GitHub says the base branch moved under it", async () => {
  vi.useFakeTimers();
  refuse[2] = {
    code: "base_moved",
    message: "Its base branch changed while it was merging.",
    times: 1,
  };
  await open(unit([{ number: 1 }, { number: 2 }]), [entry(1), entry(2)]);
  await act(async () => button("Merge 2 pull requests").click());
  await act(async () => vi.advanceTimersByTimeAsync(BASE_MOVED_PAUSE_MS));
  expect(merges.map((m) => m.pr)).toEqual([1, 2, 2]);
  expect(row(2)).toContain("Merged");
  // Twice is GitHub's answer.
  refuse[1] = {
    code: "base_moved",
    message: "Its base branch changed while it was merging.",
    times: 2,
  };
  merges = [];
  await act(async () => close().click());
  await open(unit([{ number: 1 }]), [entry(1)]);
  await act(async () => button("Merge 1 pull request").click());
  await act(async () => vi.advanceTimersByTimeAsync(BASE_MOVED_PAUSE_MS));
  expect(merges.map((m) => m.pr)).toEqual([1, 1]);
  expect(row(1)).toContain("Its base branch changed while it was merging.");
});

it("offers Retry where GitHub's answer could not be read or is not in yet", async () => {
  unreadable.add(1);
  mergeable[2] = "UNKNOWN";
  await open(unit([{ number: 1 }, { number: 2 }]), [entry(1), entry(2, { merge: "" })]);
  expect(row(1)).toContain("GitHub is unreachable.");
  expect(row(2)).toContain("GitHub is still working out whether it can merge.");
  expect(row(2)).not.toContain("Refresh");
  // Neither names the method it cannot merge with.
  expect(row(1)).not.toContain("Squash and merge");
  expect(row(2)).not.toContain("Squash and merge");
  expect(box(1).disabled).toBe(true);
  unreadable.clear();
  mergeable[2] = "MERGEABLE";
  for (const n of [1, 2])
    await act(async () =>
      node.querySelector<HTMLButtonElement>(`[data-unit-merge="${n}"] button`)!.click(),
    );
  expect(box(1).disabled).toBe(false);
  expect(row(1)).toContain("Squash and merge");
  // #1, listed ready, starts picked once Retry read it.
  expect(box(1).checked).toBe(true);
  expect(button("Merge 1 pull request")).toBeDefined();
  // GitHub has no merge state listed for #2 but says it can merge.
  expect(box(2).disabled).toBe(false);
  expect(row(2)).not.toContain("still working out");
});

it("picks a stacked pull request only with the one under it, and merges it once GitHub moved it", async () => {
  await open(unit([{ number: 3 }, { number: 2 }, { number: 1 }]), [
    entry(3, { base: "branch-2" }),
    entry(2, { base: "branch-1" }),
    entry(1),
  ]);
  // Ready on a ready one that starts picked, each starts picked and says
  // when it merges.
  expect(box(1).checked).toBe(true);
  expect(box(2).checked).toBe(true);
  expect(box(3).checked).toBe(true);
  expect(row(2)).toContain("Merges after #1, once GitHub moves it off #1's branch.");
  expect(row(3)).toContain("Merges after #2, once GitHub moves it off #2's branch.");
  await act(async () => box(1).click());
  expect(box(2).checked).toBe(false);
  expect(box(2).disabled).toBe(true);
  expect(row(2)).toContain("Stacked on #1, which must merge first: pick it too.");
  expect(row(2)).not.toContain("Squash and merge");
  expect(row(3)).toContain("Stacked on #2, which must merge first: pick it too.");
  await act(async () => box(1).click());
  await act(async () => box(3).click());
  expect(box(2).checked).toBe(true);
  expect(box(3).checked).toBe(false);
  // GitHub has moved #2 onto main by the time #1 merged.
  bases[2] = "main";
  await act(async () => button("Merge 2 pull requests").click());
  expect(merges.map((m) => m.pr)).toEqual([1, 2]);
});

it("does not start a stacked pull request picked when the one under it is not ready", async () => {
  await open(unit([{ number: 1 }, { number: 2 }]), [
    entry(1, { merge: "blocked" }),
    entry(2, { base: "branch-1" }),
  ]);
  expect(box(1).checked).toBe(false);
  expect(box(2).checked).toBe(false);
  expect(row(2)).toContain("Stacked on #1, which must merge first: pick it too.");
});

it("orders the rows by the base GitHub answers once it is in", async () => {
  // Listed on main, GitHub says #1 is stacked on #2's branch.
  bases[1] = "branch-2";
  await open(unit([{ number: 1 }, { number: 2 }]), [entry(1), entry(2)]);
  const order = Array.from(node.querySelectorAll("[data-unit-merge]")).map((r) =>
    Number(r.getAttribute("data-unit-merge")),
  );
  expect(order).toEqual([2, 1]);
  expect(box(1).checked).toBe(true);
  expect(box(1).disabled).toBe(false);
  expect(row(1)).toContain("Merges after #2, once GitHub moves it off #2's branch.");
  // GitHub moves #1 onto main once #2 merged.
  bases[1] = "main";
  await act(async () => button("Merge 2 pull requests").click());
  expect(merges.map((m) => m.pr)).toEqual([2, 1]);
});

it("names the whole title on hover", async () => {
  await open(unit([{ number: 1 }]), [entry(1)]);
  expect(node.querySelector(`[data-unit-merge="1"] .truncate`)!.getAttribute("title")).toBe(
    "Change 1",
  );
});

it("stops before a stacked pull request GitHub leaves on its merged base's branch", async () => {
  vi.useFakeTimers();
  bases[2] = "branch-1";
  await open(unit([{ number: 1 }, { number: 2 }]), [entry(1), entry(2, { base: "branch-1" })]);
  await act(async () => button("Merge 2 pull requests").click());
  await act(async () => vi.runAllTimersAsync());
  expect(merges.map((m) => m.pr)).toEqual([1]);
  expect(row(2)).toContain(
    "It still merges into branch-1, #1's branch. Change its base on GitHub, then merge it.",
  );
});

it("leaves a pull request stacked on one outside the unit unpicked", async () => {
  await open(unit([{ number: 2 }]), [entry(2, { base: "branch-1" }), entry(1)]);
  expect(box(2).disabled).toBe(true);
  expect(row(2)).toContain("Stacked on #1, which must merge first.");
});

it("refuses a pull request still based on the branch of one that merged before", async () => {
  // #1 merged before the dialog opened and GitHub kept its branch, so #2
  // would merge into it.
  const lower = entry(1);
  lower.historical = true;
  lower.pull_request.state = "MERGED";
  bases[2] = "branch-1";
  await open(unit([{ number: 1, state: "merged" }, { number: 2 }]), [
    lower,
    entry(2, { base: "branch-1" }),
  ]);
  expect(box(2).disabled).toBe(true);
  expect(box(2).checked).toBe(false);
  expect(row(2)).toContain(
    "Its base is #1's branch, which merged. Change its base on GitHub first.",
  );
});
