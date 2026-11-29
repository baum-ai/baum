import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Entry } from "./api";
import type { MergeOptions } from "./merge";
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
const options = (number: number, base = "main"): MergeOptions => ({
  methods: ["MERGE", "SQUASH"],
  default: "SQUASH",
  state: "OPEN",
  draft: false,
  head_sha: `head-${number}`,
  base_ref: base,
  mergeable: "MERGEABLE",
  merge_state_status: "CLEAN",
});

let root: Root;
let node: HTMLDivElement;
let merges: { pr: number; method: string; head_sha: string }[];
let refuse: Record<number, string>;
let bases: Record<number, string>;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  merges = [];
  refuse = {};
  bases = {};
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
      return Response.json(options(pr, bases[pr]));
    }
    const body = JSON.parse(String(init?.body));
    merges.push({ pr: body.pr, method: body.method, head_sha: body.head_sha });
    if (refuse[body.pr])
      return Response.json({ code: "blocked", message: refuse[body.pr] }, { status: 422 });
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
const row = (number: number) => node.querySelector(`[data-unit-merge="${number}"]`)!.textContent;
const open = async (members: Unit, entries: Entry[]) => {
  // GitHub answers each with the base the list shows, unless a test says.
  for (const e of entries) bases[e.pull_request.number] ??= e.pull_request.base_ref!;
  const changed = vi.fn(async () => {});
  await act(async () =>
    root.render(<UnitMergeButton unit={members} entries={entries} changed={changed} />),
  );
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
    "Merging stopped at #2; the pull requests after it were not tried.",
  );
  expect(changed).toHaveBeenCalledOnce();
});

it("picks a stacked pull request only with the one under it, and merges it once GitHub moved it", async () => {
  await open(unit([{ number: 2 }, { number: 1 }]), [entry(2, { base: "branch-1" }), entry(1)]);
  // Ready, but GitHub reads it again once #1 merged: it starts unpicked.
  expect(box(1).checked).toBe(true);
  expect(box(2).checked).toBe(false);
  expect(box(2).disabled).toBe(false);
  await act(async () => box(1).click());
  expect(box(2).checked).toBe(false);
  expect(box(2).disabled).toBe(true);
  expect(row(2)).toContain("Stacked on #1, which must merge first: pick it too.");
  await act(async () => box(1).click());
  await act(async () => box(2).click());
  expect(box(2).checked).toBe(true);
  // GitHub has moved #2 onto main by the time #1 merged.
  bases[2] = "main";
  await act(async () => button("Merge 2 pull requests").click());
  expect(merges.map((m) => m.pr)).toEqual([1, 2]);
});

it("stops before a stacked pull request GitHub leaves on its merged base's branch", async () => {
  vi.useFakeTimers();
  bases[2] = "branch-1";
  await open(unit([{ number: 1 }, { number: 2 }]), [entry(1), entry(2, { base: "branch-1" })]);
  await act(async () => box(2).click());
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
