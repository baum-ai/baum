import { mockStateFetch } from "./ui-state-test-helper";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";
import type { ReviewViewerProps } from "@baum/viewer/components/review-viewer";
import { REVIEW_1303 } from "./review-view/fixture-1303";
import example from "../../schema/review-example.json" with { type: "json" };
import { App } from "./app";
import {
  automaticLabel,
  groupJob,
  reviewJob,
  type Clone,
  type Entry,
  type Job,
  type ReviewGroup,
  doneSection,
  groupRows,
  unitLabelParts,
  groupSettled,
} from "./api";
import { unitCounts } from "./units";
import { versionNote } from "./group";
import { inboxGroups } from "./inbox";
import { forgetLastRows } from "./shortcuts";

// The group page loads on demand; have its module ready so a render inside
// act() finds it resolved.
beforeAll(() => import("./group"));

const rail = vi.hoisted(() => {
  const held = {
    commit: null as string | null,
    file: null as string | null,
    // The live review threads the page last handed the viewer.
    liveThreads: undefined as ReviewViewerProps["liveThreads"],
  };
  return Object.assign(held, {
    hold: (liveThreads: ReviewViewerProps["liveThreads"]) => {
      held.liveThreads = liveThreads;
      return null;
    },
  });
});
vi.mock("@baum/viewer/components/review-viewer", () => ({
  ReviewViewer: ({
    document,
    header,
    placeholder,
    notices,
    sessions,
    commits,
    decisions,
    files,
    liveThreads,
    onRetryDetails,
  }: ReviewViewerProps) => (
    <div>
      {rail.hold(liveThreads)}
      <h1>{header?.heading}</h1>
      {header?.titleAside}
      {header?.subtitle}
      {header?.statistics}
      {header?.beside}
      {notices}
      {document ? <p>{document.summary.text}</p> : placeholder}
      {document?.sections.map((section) => (
        <span key={section.id} data-section={section.id} data-details={section.details} />
      ))}
      {/* The viewer offers the retry on a section whose details failed. */}
      {onRetryDetails && document?.sections.some((section) => section.details === "failed") ? (
        <button type="button" onClick={() => void onRetryDetails("")}>
          Retry details
        </button>
      ) : null}
      {decisions ? (
        <section aria-label="Decisions">{decisions.renderPane({} as never)}</section>
      ) : null}
      {sessions ? (
        <section aria-label="Sessions">{sessions.renderPane(null, {} as never)}</section>
      ) : null}
      {commits ? (
        <section aria-label="Commits">{commits.renderPane(rail.commit, {} as never)}</section>
      ) : null}
      {files?.files ? (
        <section aria-label="Files">
          <ul>
            {files.files.map((file) => (
              <li key={file.id}>{file.path}</li>
            ))}
          </ul>
          {rail.file
            ? files.renderFiles({ files: files.files, open: { id: rail.file, at: 0 } } as never)
            : null}
        </section>
      ) : null}
    </div>
  ),
}));

const entry = (number: number, repository = "acme/demo", historical = false): Entry => ({
  pull_request: {
    repository,
    number,
    title: `Change ${number}`,
    url: `https://github.com/${repository}/pull/${number}`,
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
  status: "no_review",
  version_count: 0,
  latest: null,
  risk_score: { score: 2, status: "assessed" },
  historical,
  stale: false,
  review: "",
  checks: "",
  merge: "",
  unresolved: null,
  unresolved_capped: false,
  review_minutes: null,
});
const group = (members: number[], extra: Partial<ReviewGroup> = {}): ReviewGroup => ({
  id: "g1",
  repository: "acme/demo",
  name: "Auth rework",
  members,
  created_at: "2026-10-26T10:00:00Z",
  updated_at: "2026-10-26T10:00:00Z",
  version_count: 0,
  latest: null,
  risk_score: null,
  reviewed: [],
  outdated: false,
  ...extra,
});
const clone: Clone = {
  id: "clone",
  path: "/work/demo",
  repository: "acme/demo",
  available: true,
  settings: { automatic: null },
};

let root: Root, node: HTMLDivElement;
let entries: Entry[], groups: ReviewGroup[], jobs: Job[];
let requests: { path: string; method: string; body: unknown }[];
let jobAnswer: () => Response;
// Answers of the daemon's per-pull-request routes, by path and query.
let answers: Record<string, unknown>;
beforeEach(() => {
  answers = {};
  rail.commit = null;
  rail.file = null;
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  // Every open pull request; the default Inbox view hides other people's.
  history.replaceState(null, "", "/s/test-ns/?page=pulls&filter=all");
  localStorage.clear();
  entries = [];
  groups = [];
  jobs = [];
  requests = [];
  jobAnswer = () => Response.json({ jobs: [] });
  Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
    configurable: true,
    value() {
      this.open = true;
    },
  });
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  vi.stubGlobal(
    "EventSource",
    class {
      addEventListener() {}
      close() {}
    },
  );
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (input: string, init?: RequestInit) => {
      const path = String(input).replace("/s/test-ns/", "");
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      requests.push({ path, method, body });
      if (path in answers) {
        const answer = answers[path];
        return typeof answer === "function" ? (answer as () => Response)() : Response.json(answer);
      }
      if (method === "POST" && path === "api/groups")
        return Response.json(group([1, 2], { name: body.name }), { status: 201 });
      if (method === "PATCH" && path === "api/groups/g1") return Response.json(groups[0]);
      if (method === "POST" && path === "api/jobs") return jobAnswer();
      if (path.startsWith("api/groups/g1/document")) return Response.json(example);
      if (path.startsWith("api/groups/g1/versions")) return Response.json([]);
      if (path === "api/groups") return Response.json({ available: true, groups });
      if (path.startsWith("api/index")) return Response.json({ entries, problems: [] });
      if (path === "api/repos") return Response.json([clone]);
      if (path === "api/jobs") return Response.json({ jobs });
      if (path === "api/github-auth")
        return Response.json({ state: "disconnected", host: "github.com", saved: false });
      if (path === "api/repositories" || path === "api/prs?view=health") return Response.json([]);
      return Response.json({});
    }),
  );
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  forgetLastRows();
});
const buttons = (scope: ParentNode = node) =>
  Array.from(scope.querySelectorAll<HTMLButtonElement>("button"));
const press = (label: string, scope: ParentNode = node) =>
  act(async () =>
    buttons(scope)
      .find((b) => b.textContent?.includes(label))!
      .click(),
  );
const selectAll = () =>
  act(async () =>
    node
      .querySelector<HTMLInputElement>('input[aria-label="Select all visible pull requests"]')!
      .click(),
  );
async function type(input: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
// The session panel reports the open page (`PUT api/console/page`) on every
// navigation, at a time that depends on render timing; it is not what these
// tests check.
const posted = () => requests.filter((r) => r.method !== "GET" && r.path !== "api/console/page");

it("creates a group from the selected rows and opens its page", async () => {
  entries = [entry(1), entry(2)];
  await act(async () => root.render(<App />));
  await selectAll();
  await press("Review together (2)");
  const input = node.querySelector<HTMLInputElement>("dialog input")!;
  expect(input.value).toBe("Change 1");
  await press("Create group", node.querySelector("dialog")!);
  expect(posted()).toEqual([
    {
      path: "api/groups",
      method: "POST",
      body: {
        name: "Change 1",
        members: [
          { repository: "acme/demo", number: 1 },
          { repository: "acme/demo", number: 2 },
        ],
      },
    },
  ]);
  expect(location.search).toBe("?page=pulls&group=g1");
  expect(node.textContent).not.toContain("Review together");
});

it("does not group pull requests of several repositories or more than eight", async () => {
  entries = [entry(1), entry(2, "acme/other")];
  await act(async () => root.render(<App />));
  await selectAll();
  await press("Review together (2)");
  expect(node.textContent).toContain(
    "Review together works with pull requests of one repository. Groups across repositories are not supported yet.",
  );
  expect(node.querySelector("dialog")).toBeNull();
  expect(posted()).toEqual([]);
  await act(async () => root.unmount());
  root = createRoot(node);
  entries = Array.from({ length: 9 }, (_, i) => entry(i + 1));
  await act(async () => root.render(<App />));
  await selectAll();
  await press("Review together (9)");
  expect(node.textContent).toContain("A review group holds at most 8 pull requests.");
  expect(posted()).toEqual([]);
});

it("places a group in its highest-priority bucket and nests its shown members", () => {
  const rows = [entry(1), entry(2), entry(3), entry(4, "acme/demo", true)];
  const buckets = inboxGroups(rows, [
    group([2, 3, 9], { id: "mixed" }),
    group([4, 5], { id: "old" }),
    group([8, 9], { id: "absent" }),
  ]);
  expect(
    buckets.map((b) => [
      b.id,
      b.rows.map((r) => r.pull_request.number),
      b.groups.map((g) => [g.group.id, g.members.map((m) => m.pull_request.number)]),
    ]),
  ).toEqual([
    ["requested", [1], []],
    ["mine", [], [["mixed", [2, 3]]]],
    ["history", [], [["old", [4]]]],
  ]);
});

it("asks for no review of a group or stack whose pull requests the reader all approved", () => {
  const placed = (extra: Partial<ReviewGroup>) =>
    inboxGroups([entry(1), entry(3)], [group([1, 3], extra)]).map((b) => [b.id, b.groups.length]);
  expect(placed({ approved: [1] })).toEqual([["requested", 1]]);
  expect(placed({ approved: [1, 3] })).toEqual([["other", 1]]);
  expect(placed({ stack: true, approved: [1] })).toEqual([["requested", 1]]);
  expect(placed({ stack: true, approved: [1, 3] })).toEqual([["other", 1]]);
  // A person's group keeps a member that merged: only the open ones count.
  const merged = { ...entry(5), pull_request: { ...entry(5).pull_request, state: "MERGED" } };
  const withMerged = (approved: number[]) =>
    inboxGroups([entry(1), entry(3)], [group([1, 3, 5], { approved })], [], true, [
      entry(1),
      entry(3),
      merged,
    ]).map((b) => [b.id, b.groups.length]);
  expect(withMerged([1])).toEqual([["requested", 1]]);
  expect(withMerged([1, 3])).toEqual([["other", 1]]);
});

it("asks for no review of a unit whose open pull requests the reader all approved", () => {
  const unit = (approved: number[]) =>
    group([1, 3, 7], {
      unit: { kind: "feature", intent: "", scoper: "session", merged: [7], closed: [], approved },
    });
  const placed = (approved: number[]) =>
    inboxGroups([entry(1), entry(3)], [unit(approved)]).map((b) => [b.id, b.groups.length]);
  expect(placed([1])).toEqual([["requested", 1]]);
  expect(placed([1, 3])).toEqual([["other", 1]]);
  // With the list's units off, its pull requests are rows of their own, and
  // still ask for no review once the reader approved them all.
  const loose = (approved: number[]) =>
    inboxGroups([entry(1), entry(3)], [unit(approved)], [], false).map((b) => [
      b.id,
      b.rows.map((r) => r.pull_request.number),
    ]);
  expect(loose([1])).toEqual([
    ["requested", [1]],
    ["other", [3]],
  ]);
  expect(loose([1, 3])).toEqual([["other", [1, 3]]]);
  expect(unitLabelParts(unit([1])).join(" · ")).toBe("Unit of 1 · 1 approved · 1 merged");
  expect(unitLabelParts(unit([1, 3])).join(" · ")).toBe("Unit · 2 approved · 1 merged");
  expect(
    unitLabelParts(
      group([1, 3], { unit: { kind: "feature", intent: "", scoper: "session" } }),
    ).join(" · "),
  ).toBe("Unit of 2");
  // A review section is done work when every pull request it covers is.
  expect(doneSection(unit([1]), [7])).toBe("Merged");
  expect(doneSection(unit([1]), [1, 7])).toBe("Approved by you");
  expect(doneSection(unit([1]), [3, 7])).toBeNull();
  expect(doneSection(group([1, 3]), [1])).toBeNull();
  // A pull request no longer in the unit is not done work, and one closed
  // unmerged is "Closed", not "Merged".
  expect(doneSection(unit([1]), [9])).toBeNull();
  expect(
    doneSection(
      group([1, 8], { unit: { kind: "feature", intent: "", scoper: "session", closed: [8] } }),
      [8],
    ),
  ).toBe("Closed");
});

it("gives a pull request in two units to the older one, whatever order they are listed in", () => {
  const unit = (id: string, members: number[], created_at: string) =>
    group(members, {
      id,
      created_at,
      unit: { kind: "feature", intent: "", scoper: "session" },
    });
  const older = unit("older", [7, 11], "2026-11-27T10:00:00Z");
  const newer = unit("newer", [9, 11, 12], "2026-11-28T10:00:00Z");
  const held = (groups: ReviewGroup[]) =>
    groupRows(groups, [entry(7), entry(9), entry(11), entry(12)], (row) => row.pull_request).map(
      ({ group, members }) => [group.id, members.map((m) => m.pull_request.number)],
    );
  const expected = [
    ["older", [7, 11]],
    ["newer", [9, 12]],
  ];
  expect(held([newer, older])).toEqual(expected);
  expect(held([older, newer])).toEqual(expected);
});

it("counts a unit's row by the pull requests it holds", () => {
  const unit = group([7, 9, 10, 3], {
    unit: {
      kind: "feature",
      intent: "",
      scoper: "session",
      merged: [3],
      closed: [],
      approved: [10],
    },
  });
  // #7 is held by another row: the row holds #9 and the approved #10.
  expect(unitLabelParts(unit, [9, 10], [7])).toEqual([
    "Unit of 1",
    "#7 in another row",
    "1 approved",
    "1 merged",
  ]);
  // A pull request the list leaves out is not named.
  expect(unitLabelParts(unit, [9, 10])).toEqual(["Unit of 1", "1 approved", "1 merged"]);
  expect(unitLabelParts(unit, [7, 9, 10])).toEqual(["Unit of 2", "1 approved", "1 merged"]);
  // An approved pull request another row holds is not this row's.
  expect(unitLabelParts(unit, [7, 9])).toEqual(["Unit of 2", "1 merged"]);
  expect(unitLabelParts(unit)).toEqual(["Unit of 2", "1 approved", "1 merged"]);
});

it("counts the reader's own pull requests apart from those left to review, everywhere", () => {
  const unit = group([7, 9, 10], {
    unit: {
      kind: "feature",
      intent: "",
      scoper: "session",
      merged: [],
      closed: [],
      approved: [10],
      own: [9],
    },
  });
  expect(unitLabelParts(unit)).toEqual(["Unit of 1", "1 yours", "1 approved"]);
  expect(groupSettled(unit)).toBe(false);
  // Only the reader's own is left besides approved work: nothing asks for review.
  const settled = { ...unit, unit: { ...unit.unit!, approved: [7, 10] } };
  expect(unitLabelParts(settled)).toEqual(["Unit", "1 yours", "2 approved"]);
  expect(groupSettled(settled)).toBe(true);
  // The "Part of" line and the unit page count the same way.
  const pulls = [7, 9, 10].map((number) => ({
    number,
    title: "",
    state: "open",
    url: "",
    review_page: true,
    method: "",
    confidence: 1,
    reason: "",
  }));
  const read = {
    id: "u",
    repository: "acme/demo",
    scoper: "session",
    kind: "feature",
    title: "",
    intent: "",
    reasons: [],
    pull_requests: pulls,
    issues: [],
    sessions: [],
  };
  expect(unitCounts(read as never, 0, unit.unit)).toBe("1 to review · 1 yours · 1 approved");
});

it("shows a unit's row with the pull requests it holds, their worst state and highest risk", async () => {
  entries = [
    { ...entry(7), risk_score: { score: 4, status: "assessed" } },
    { ...entry(8), review: "changes_requested", merge: "conflict" },
    { ...entry(9), review: "approved", checks: "passing", merge: "ready", review_minutes: 5 },
    { ...entry(10), review: "approved", merge: "ready", review_minutes: 3 },
  ];
  groups = [
    group([7, 8], { id: "mine", name: "Mine" }),
    group([7, 8, 9, 10], {
      id: "u1",
      name: "Session work",
      unit: { kind: "feature", intent: "", scoper: "session" },
    }),
  ];
  // The Pull requests list folds units once the person turns that on.
  answers["api/settings/appearance"] = { pull_request_units: true };
  await act(async () => root.render(<App />));
  const row = node.querySelector<HTMLElement>('[data-row-id="group:u1"]')!;
  expect(row.textContent).toContain("Unit of 2");
  expect(row.textContent).toContain("acme/demo · #7, #8 in other rows · #9, #10");
  expect(row.textContent).toContain("~8 min");
  expect(row.textContent).toContain("Approved");
  expect(row.querySelector('[title^="Ready"]')?.getAttribute("title")).toBe("Ready: #9, #10");
  expect(row.querySelector('[aria-label^="Risk"]')?.getAttribute("aria-label")).toBe("Risk 2 of 5");
  // The person's group holds #7 and #8: its row shows their conflict, the
  // requested changes and the higher risk.
  const mine = node.querySelector<HTMLElement>('[data-row-id="group:mine"]')!;
  expect(mine.textContent).toContain("Changes requested");
  expect(mine.textContent).toContain("Conflict");
  expect(mine.querySelector('[aria-label^="Risk"]')?.getAttribute("aria-label")).toBe(
    "Risk 4 of 5",
  );
});

it("lists a unit's pull requests one by one on the Pull requests list by default", async () => {
  entries = [entry(7), entry(8), entry(9), entry(10)];
  groups = [
    group([7, 8], { id: "mine", name: "Mine" }),
    group([8, 9, 10], {
      id: "u1",
      name: "Session work",
      unit: { kind: "feature", intent: "", scoper: "session" },
    }),
  ];
  await act(async () => root.render(<App />));
  expect(node.querySelector('[data-row-id="group:mine"]')).not.toBeNull();
  expect(node.querySelector('[data-row-id="group:u1"]')).toBeNull();
  expect(node.textContent).not.toContain("Unit of");
  expect(node.querySelector('[data-row-id="pr:clone:acme/demo:9"]')).not.toBeNull();
  expect(node.querySelector('[data-row-id="pr:clone:acme/demo:10"]')).not.toBeNull();
});

it("folds units into rows on the Pull requests list only with the setting on", () => {
  const rows = [entry(1), entry(2), entry(3), entry(4)];
  const unit = group([2, 3, 4], {
    id: "u1",
    unit: { kind: "feature", intent: "", scoper: "session" },
  });
  const stack = group([3, 4], { id: "s1", stack: true });
  const mine = group([1], { id: "mine" });
  const lines = (units: boolean) =>
    inboxGroups(rows, [unit, stack, mine], [], units).flatMap((b) =>
      b.lines.map((line) =>
        line.group
          ? [line.group.group.id, line.group.members.map((m) => m.pull_request.number)]
          : line.entry!.pull_request.number,
      ),
    );
  // On, the unit holds what the person's group leaves it, before the stack.
  expect(lines(true)).toEqual([
    ["mine", [1]],
    ["u1", [2, 3, 4]],
  ]);
  // Off, the person's group and the stack are as they would be without it.
  expect(lines(false)).toEqual([["mine", [1]], 2, ["s1", [3, 4]]]);
});

it("shows on a stack's row what most stands in the way of its pull requests", async () => {
  entries = [
    { ...entry(11), merge: "blocked", pull_request: { ...entry(11).pull_request, behind: true } },
    { ...entry(12), checks: "running", merge: "ready", review_minutes: 4 },
    {
      ...entry(13),
      merge: "blocked",
      review: "commented",
      risk_score: { score: 3, status: "assessed" },
    },
  ];
  // Behind base stands before Checks running and Blocked, whatever the order.
  groups = [group([12, 11, 13], { id: "st", name: "Stacked", stack: true })];
  await act(async () => root.render(<App />));
  const row = node.querySelector<HTMLElement>('[data-row-id="group:st"]')!;
  expect(row.querySelector('[title^="Behind base"]')?.getAttribute("title")).toBe(
    "Behind base: #11",
  );
  expect(row.textContent).toContain("Commented");
  expect(row.textContent).toContain("~4 min");
  expect(row.querySelector('[aria-label^="Risk"]')?.getAttribute("aria-label")).toBe("Risk 3 of 5");
});

it("names stacks, units and the person's groups apart in Go to", async () => {
  entries = [entry(11), entry(12), entry(13)];
  groups = [
    group([11, 12], { id: "st", name: "Stacked", stack: true }),
    group([12, 13], {
      id: "u1",
      name: "A unit",
      unit: { kind: "feature", intent: "", scoper: "session" },
    }),
    group([11, 13], { id: "mine", name: "Mine" }),
  ];
  await act(async () => root.render(<App />));
  await act(async () => {
    document.body.dispatchEvent(
      new KeyboardEvent("keydown", { key: "k", ctrlKey: true, bubbles: true }),
    );
  });
  const kind = (name: string) =>
    [...node.querySelectorAll<HTMLElement>('[data-go-to] [role="option"]')]
      .find((option) => option.textContent?.startsWith(name))
      ?.querySelector(".go-to-kind")?.textContent;
  expect(kind("Stacked")).toBe("Stack");
  expect(kind("A unit")).toBe("Review unit");
  expect(kind("Mine")).toBe("Review group");
});

it("sorts a group's row by the review time it shows", () => {
  const rows = [
    { ...entry(5), review_minutes: 6 },
    { ...entry(6), review_minutes: 4 },
    { ...entry(7), review_minutes: 4 },
  ];
  const other = inboxGroups(rows, [group([6, 7])], [{ field: "time", reversed: false }]).find(
    (bucket) => bucket.id === "other",
  )!;
  // The group shows 8 minutes, so it follows #5's 6.
  expect(
    other.lines.map((line) => line.entry?.pull_request.number ?? line.group!.group.id),
  ).toEqual([5, "g1"]);
});

it("puts a pull request in Ready to merge only when Up next would", () => {
  const mine = (number: number, extra: Partial<Entry> = {}): Entry => {
    const base = entry(number);
    return {
      ...base,
      merge: "ready",
      ...extra,
      pull_request: { ...base.pull_request, authored_by_me: true, review_requested_from_me: false },
    };
  };
  const rows = [
    mine(10),
    mine(11, { unresolved: 2 }),
    mine(12, { checks: "running" }),
    mine(13, { review: "changes_requested" }),
    mine(14),
  ];
  // 14 is stacked on 10, which must merge first.
  rows[0]!.pull_request.head_ref = "base";
  rows[4]!.pull_request.base_ref = "base";
  const buckets = inboxGroups(rows, [group([10, 14], { stack: true })]);
  const ids = (id: string) =>
    buckets
      .find((b) => b.id === id)
      ?.rows.map((r) => r.pull_request.number)
      .sort();
  // The stack's lowest pull request (10) is ready; 14 is not loose in Ready to merge.
  expect(ids("ready")).toEqual([]);
  expect(buckets.find((b) => b.id === "ready")?.groups[0]?.group.id).toBe("g1");
  expect(ids("changes")).toEqual([11, 13]);
  expect(ids("mine")).toEqual([12]);
  const loose = inboxGroups(rows.slice(0, 4));
  expect(loose.find((b) => b.id === "ready")?.rows.map((r) => r.pull_request.number)).toEqual([10]);
});

it("renders a group as one row with its members nested when expanded", async () => {
  entries = [entry(1), entry(2), entry(3)];
  groups = [group([2, 3], { outdated: true, version_count: 1 })];
  await act(async () => root.render(<App />));
  const bucket = (name: string) =>
    node.querySelector<HTMLElement>(`section[aria-label="${name}"]`)!;
  expect(bucket("Your pull requests").textContent).toContain("Auth rework");
  expect(bucket("Your pull requests").textContent).toContain("Group of 2");
  expect(bucket("Your pull requests").textContent).toContain("acme/demo · #2, #3");
  expect(
    bucket("Your pull requests").querySelector('[data-row-id^="group:"] .review-dot .sr-only')
      ?.textContent,
  ).toBe("Review outdated");
  // One group row, counted as one row; nothing is repeated loose.
  expect(bucket("Your pull requests").textContent).toContain("Your pull requests 1");
  expect(bucket("Other pull requests")).toBeNull();
  expect(node.querySelectorAll('input[aria-label="Select acme/demo #3"]')).toHaveLength(1);
  const toggle = node.querySelector<HTMLButtonElement>('button[aria-label="Expand Auth rework"]')!;
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  expect(
    toggle.getAttribute("aria-controls") &&
      document.getElementById(toggle.getAttribute("aria-controls")!)!.hidden,
  ).toBe(true);
  await act(async () => toggle.click());
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(document.getElementById(toggle.getAttribute("aria-controls")!)!.hidden).toBe(false);
  expect(
    node.querySelector<HTMLAnchorElement>('a[href="/s/test-ns/?page=pulls&group=g1"]')!.textContent,
  ).toBe("Auth rework");
  // Select all covers the loose row and the expanded members.
  await selectAll();
  expect(node.textContent).toContain("Generate reviews (3)");
});

it("shows and hides a focused group's pull requests with Space", async () => {
  entries = [entry(1), entry(2), entry(3)];
  groups = [group([2, 3])];
  await act(async () => root.render(<App />));
  const key = (key: string) =>
    act(async () => {
      document.body.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
    });
  const toggle = node.querySelector<HTMLButtonElement>('button[aria-label="Expand Auth rework"]')!;
  // j moves down to the group's row, wherever its bucket puts it.
  const groupRow = () => node.querySelector('[data-row-id="group:g1"]')!;
  for (let i = 0; i < 3 && !groupRow().hasAttribute("data-focused"); i++) await key("j");
  expect(groupRow().hasAttribute("data-focused")).toBe(true);
  await key(" ");
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  await key(" ");
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  // A group's row has no peek.
  expect(node.querySelector(".inbox-peek-panel")).toBeNull();
});

it("marks a stack baum grouped as the hosted list does, and a person's group as a group", async () => {
  entries = [entry(1), entry(2), entry(3), entry(4)];
  groups = [
    group([1, 2], { id: "g1", name: "Mine" }),
    group([3, 4], { id: "g2", name: "Stacked", stack: true }),
  ];
  await act(async () => root.render(<App />));
  const row = (name: string) =>
    node.querySelector<HTMLAnchorElement>(`a[title="${name}"]`)!.closest("li")!;
  expect(row("Stacked").querySelector('[title="Stack of 2 pull requests"]')).not.toBeNull();
  expect(row("Stacked").textContent).not.toContain("Group of 2");
  expect(row("Mine").textContent).toContain("Group of 2");
  expect(row("Mine").querySelector('[title^="Stack of"]')).toBeNull();
});

it("shows a stack's page as its overview, with no combined review", async () => {
  entries = [
    { ...entry(3), status: "current", version_count: 1 },
    {
      ...entry(4),
      status: "current",
      version_count: 1,
      risk_score: { score: 4, status: "assessed" },
    },
  ];
  groups = [
    group([3, 4], {
      id: "g2",
      name: "Stacked",
      stack: true,
      risk_score: {
        score: 4,
        status: "assessed",
        reasons: [{ section: "s1", text: "It changes the lock order." }],
      },
      overview: {
        riskiest: 4,
        reviewed: 2,
        summary: {
          text: "The stack moves the queue onto the new store.",
          model: "claude-haiku-5-5",
          created_at: "2026-11-17T09:00:00Z",
          members: [
            { number: 3, review_version: 1 },
            { number: 4, review_version: 1 },
          ],
        },
        current: true,
      },
    }),
  ];
  history.replaceState(null, "", "/s/test-ns/?group=g2");
  await act(async () => root.render(<App />));
  const page = node.querySelector<HTMLElement>('article[aria-label="Stacked"]')!;
  expect(page.querySelector(".upnext-chip")!.textContent).toBe("Stack");
  // Risk is the riskiest pull request's, linked to its own page.
  const risk = page.querySelector(".upnext-risk")!;
  expect(risk.textContent).toContain("4 of 5");
  expect(risk.textContent).toContain("It changes the lock order.");
  expect(risk.querySelector("a")!.getAttribute("href")).toContain("pr=4");
  expect(page.querySelector('[aria-label="What changed"]')!.textContent).toContain(
    "The stack moves the queue onto the new store.",
  );
  // Each pull request opens its own review page.
  const links = [...page.querySelectorAll(".upnext-members a")].map((a) => a.getAttribute("href"));
  expect(links).toHaveLength(2);
  expect(links[0]).toContain("pr=3");
  expect(links[1]).toContain("pr=4");
  expect(node.textContent).not.toContain("Review group");
  expect(node.textContent).not.toContain("Generate review");
  expect(requests.some((r) => r.path.startsWith("api/groups/g2/"))).toBe(false);
});

it("says when a stack's summary will appear", async () => {
  entries = [{ ...entry(3), status: "current", version_count: 1 }, entry(4)];
  groups = [
    group([3, 4], {
      id: "g2",
      stack: true,
      overview: { reviewed: 1, summary: null, current: false },
    }),
  ];
  history.replaceState(null, "", "/s/test-ns/?group=g2");
  await act(async () => root.render(<App />));
  expect(node.querySelector('[aria-label="What changed"]')!.textContent).toContain(
    "Summary appears once two pull requests are reviewed.",
  );
  expect(node.querySelector(".upnext-risk")).toBeNull();
});

it("counts a stack's merged and closed members in the stack on its row", async () => {
  entries = [entry(3), entry(4)];
  groups = [
    group([3, 4], {
      id: "g2",
      name: "Stacked",
      stack: true,
      landed: [
        { number: 1, state: "merged" },
        { number: 2, state: "closed" },
      ],
    }),
  ];
  await act(async () => root.render(<App />));
  expect(node.querySelector('[title="Stack of 4 pull requests"]')).not.toBeNull();
});

it("shows a stack's merged and closed members first on its page, each marked as it is", async () => {
  entries = [entry(3), entry(4)];
  groups = [
    group([3, 4], {
      id: "g2",
      name: "Stacked",
      stack: true,
      landed: [
        { number: 1, state: "merged" },
        { number: 2, state: "closed" },
        { number: 5, state: "unknown" },
      ],
    }),
  ];
  history.replaceState(null, "", "/s/test-ns/?group=g2");
  await act(async () => root.render(<App />));
  const list = node.querySelector('[aria-label="Pull requests"]')!;
  expect(list.querySelector(".upnext-members-toggle")!.textContent).toBe("5 pull requests");
  const rows = [...list.querySelectorAll("ul.upnext-members > li")].map((li) => li.textContent);
  expect(rows).toHaveLength(5);
  expect(rows[0]).toContain("#1");
  expect(rows[0]).toContain("Merged");
  expect(rows[1]).toContain("#2");
  expect(rows[1]).toContain("Closed");
  expect(rows[1]).not.toContain("Merged");
  expect(rows[2]).toContain("#5");
  expect(rows[2]).toContain("No longer open");
  expect(rows[3]).toContain("#3");
  expect(rows[3]).not.toContain("Merged");
});

it("keeps group jobs apart from pull request jobs", () => {
  const base = {
    clone: "clone",
    repository: "acme/demo",
    state: "running",
    phase: "",
    calls: 0,
    tokens: 0,
    repairs: 0,
    actual_cost_usd: null,
  };
  const forGroup: Job = { ...base, id: "j1", pr: 0, group: "g1" };
  const forPR: Job = { ...base, id: "j2", pr: 7 };
  expect(reviewJob(entry(7), [forGroup, forPR])).toBe(forPR);
  expect(reviewJob(entry(0), [forGroup])).toBeUndefined();
  expect(groupJob(group([1, 2]), [forPR, forGroup])).toBe(forGroup);
});

it("retries a group review's failed section details as a pull request's are", async () => {
  // Only a baum.review/2 version's details are retried.
  const gapped = structuredClone(REVIEW_1303);
  const first = gapped.sections[0] as { id: string; details?: string };
  first.details = "failed";
  const failed = first.id;
  answers["api/groups/g1/document"] = gapped;
  entries = [entry(7), entry(8)];
  groups = [group([7, 8], { version_count: 1 })];
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("1 section couldn't be written.");
  await press("Retry details");
  expect(posted().at(-1)).toMatchObject({
    path: "api/jobs",
    method: "POST",
    body: {
      items: [{ clone: "clone", group: "g1", kind: "details", version: gapped.review.version }],
      mode: "single",
    },
  });
  // While the retry runs its sections read as being written, and the
  // group's review is not taken for being generated again.
  const base = {
    clone: "clone",
    repository: "acme/demo",
    phase: "",
    calls: 0,
    tokens: 0,
    repairs: 0,
    actual_cost_usd: null,
  };
  const retry: Job = {
    ...base,
    id: "d1",
    pr: 0,
    group: "g1",
    kind: "details",
    state: "running",
    version: gapped.review.version,
  };
  const review: Job = { ...base, id: "r1", pr: 0, group: "g1", state: "completed" };
  jobs = [review, retry];
  expect(groupJob(group([7, 8]), jobs)).toBe(review);
  await act(async () => root.render(<App key="again" />));
  expect(node.textContent).toContain("Writing the details that couldn't be written.");
  expect(node.querySelector(`[data-section="${failed}"]`)!.getAttribute("data-details")).toBe(
    "pending",
  );
  expect(buttons().some((b) => b.textContent === "Retry details")).toBe(false);
  expect(buttons().some((b) => b.textContent === "Regenerate")).toBe(true);
});

it("labels a stack's automatic group review like one generated by hand", () => {
  const base = {
    clone: "clone",
    repository: "acme/demo",
    state: "running",
    phase: "",
    calls: 0,
    tokens: 0,
    repairs: 0,
    actual_cost_usd: null,
  };
  expect(
    automaticLabel({
      ...base,
      id: "j1",
      pr: 0,
      group: "g1",
      automatic: true,
      trigger: "stack_reviewed",
    }),
  ).toBeNull();
  expect(automaticLabel({ ...base, id: "j2", pr: 7, automatic: true, trigger: "new_head" })).toBe(
    "Started automatically because new commits were pushed",
  );
  expect(automaticLabel({ ...base, id: "j3", pr: 7, automatic: true, trigger: "setup" })).toBe(
    "Started automatically when baum was set up",
  );
});

it("shows a group's members and manages them", async () => {
  entries = [entry(7), { ...entry(8), status: "outdated", version_count: 1 }];
  groups = [group([7, 8, 9], { version_count: 1, outdated: true })];
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(node.querySelector("h1")!.textContent).toBe("Auth rework");
  expect(node.querySelector(".local-group-toggle")!.textContent).toBe("3 pull requests");
  await act(async () => node.querySelector<HTMLButtonElement>(".local-group-toggle")!.click());
  expect(node.textContent).toContain("Change 7");
  expect(node.textContent).toContain("Review outdated");
  expect(node.textContent).toContain("#9");
  expect(node.textContent).toContain("Not in the inbox");
  expect(node.textContent).toContain("Members changed since this group review was generated.");
  expect(node.querySelector('a[href="/s/test-ns/?clone=clone&pr=7"]')).not.toBeNull();

  await press("Remove");
  expect(posted().at(-1)).toMatchObject({
    path: "api/groups/g1",
    method: "PATCH",
    body: { members: [8, 9] },
  });

  await press("Rename");
  await type(node.querySelector<HTMLInputElement>("dialog input")!, "Login work");
  await press("Rename", node.querySelector("dialog")!);
  expect(posted().at(-1)).toMatchObject({ method: "PATCH", body: { name: "Login work" } });
});

it("opens a unit no longer shown read only, with its saved review", async () => {
  // Not in the list: the page reads the unit alone.
  answers["api/groups/g1"] = group([7, 8], {
    version_count: 1,
    read_only: true,
    unit: { kind: "feature", intent: "Ship notes", scoper: "session", merged: [7, 8] },
  });
  answers["api/units/g1"] = {
    unit: {
      id: "g1",
      scoper: "session",
      kind: "feature",
      title: "Auth rework",
      intent: "Ship notes",
      reasons: [],
      choice: "",
      pull_requests: [7, 8].map((number) => ({
        number,
        title: `Change ${number}`,
        state: "merged",
        url: "",
        review_page: false,
        method: "pr_created",
        confidence: 1,
        reason: "",
      })),
      issues: [],
      sessions: [],
      commits: [],
    },
  };
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(node.querySelector("h1")!.textContent).toBe("Auth rework");
  expect(node.textContent).toContain("This unit is no longer shown");
  expect(node.textContent).not.toContain("Review group not found");
  expect(node.textContent).not.toContain("Regenerate");
  expect(requests.some((r) => r.path === "api/groups/g1/versions")).toBe(true);
});

it("keeps a unit no longer shown when the groups cannot be read, saying so", async () => {
  answers["api/groups"] = () => Response.json({ message: "The daemon is busy." }, { status: 500 });
  answers["api/groups/g1"] = group([7, 8], {
    version_count: 1,
    read_only: true,
    unit: { kind: "feature", intent: "Ship notes", scoper: "session", merged: [7, 8] },
  });
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(node.querySelector("h1")!.textContent).toBe("Auth rework");
  expect(node.textContent).toContain("Couldn't read the review groups again: The daemon is busy.");
  expect(node.textContent).not.toContain("Couldn't load the review group");
});

it("calls a group gone only on a 404, and offers Retry on another failure", async () => {
  let fail = true;
  answers["api/groups/g1"] = () =>
    fail
      ? Response.json({ message: "The daemon is busy." }, { status: 500 })
      : Response.json(group([7, 8], { read_only: true }));
  answers["api/groups/g2"] = () =>
    Response.json({ code: "not_found", message: "Not found." }, { status: 404 });
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Couldn't load the review group");
  expect(node.textContent).toContain("The daemon is busy.");
  expect(node.textContent).not.toContain("Review group not found");
  fail = false;
  await press("Retry");
  expect(node.querySelector("h1")!.textContent).toBe("Auth rework");

  await act(async () => root.unmount());
  root = createRoot(node);
  history.replaceState(null, "", "/s/test-ns/?group=g2");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Review group not found");
});

it("says a unit review waits for automatic reviews only while they are on globally", async () => {
  const unitGroup = group([7, 8], {
    unit: { kind: "feature", intent: "Ship notes", scoper: "session" },
  });
  groups = [unitGroup];
  entries = [entry(7), entry(8)];
  const automatic = (enabled: boolean) => ({
    enabled,
    repositories: [{ repository: "acme/demo", enabled: true, pending: 0 }],
  });
  answers["api/units/g1"] = {
    unit: {
      id: "g1",
      scoper: "session",
      kind: "feature",
      title: "Auth rework",
      intent: "Ship notes",
      reasons: [],
      choice: "",
      pull_requests: [7, 8].map((number) => ({
        number,
        title: `Change ${number}`,
        state: "open",
        url: "",
        review_page: false,
        method: "pr_created",
        confidence: 1,
        reason: "",
      })),
      issues: [],
      sessions: [],
      commits: [],
    },
  };
  answers["api/automatic"] = automatic(false);
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("No unit review yet");
  expect(node.textContent).toContain("Automatic reviews are off, so generate it");
  expect(node.textContent).not.toContain("It is generated once");

  await act(async () => root.unmount());
  root = createRoot(node);
  answers["api/automatic"] = automatic(true);
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain(
    "It is generated once its pull requests' own reviews are done",
  );
});

it("says so when the group does not exist, and links groups on a pull request page", async () => {
  history.replaceState(null, "", "/s/test-ns/?group=gone");
  await act(async () => root.render(<App />));
  expect(node.textContent).toContain("Review group not found");
  expect(node.querySelector('a[href="/s/test-ns/"]')).not.toBeNull();
});

it("names the review groups a pull request belongs to", async () => {
  entries = [entry(7), entry(8)];
  groups = [group([7, 8])];
  history.replaceState(null, "", "/s/test-ns/?clone=clone&pr=7");
  await act(async () => root.render(<App />));
  // The group is a link on the line under the title, named by its kind.
  const link = node.querySelector<HTMLAnchorElement>(
    'a.local-group-link[href="/s/test-ns/?group=g1"]',
  )!;
  expect(link.textContent).toBe("GroupAuth rework");
});

const kept = { reason: "Only comments changed.", kept_at: "2026-11-18T12:00:00Z" };

it("says a review kept for the newer commits still applies, with the agent's reason", async () => {
  const seven = entry(7);
  entries = [
    {
      ...seven,
      status: "current",
      version_count: 1,
      kept: { ...kept, head: seven.pull_request.head_sha },
    },
  ];
  history.replaceState(null, "", "/s/test-ns/?clone=clone&pr=7");
  await act(async () => root.render(<App />));
  const note = node.querySelector<HTMLElement>(".local-kept-note")!;
  expect(note.textContent).toBe("Still applies to the newer commits");
  expect(note.title).toContain("Only comments changed.");
});

it("says nothing of a head a review was kept for earlier", async () => {
  entries = [
    { ...entry(7), status: "current", version_count: 1, kept: { ...kept, head: "older" } },
  ];
  history.replaceState(null, "", "/s/test-ns/?clone=clone&pr=7");
  await act(async () => root.render(<App />));
  // The review is current at its own head; an older kept head says nothing.
  expect(node.querySelector(".local-kept-note")).toBeNull();
});

const local = (sessions: object[], commits: object[]) => ({ available: true, sessions, commits });
const commitOf = (oid: string, session: string, committedAt: string) => ({
  oid,
  subject: `Commit ${oid}`,
  committed_at: committedAt,
  links: [{ session, method: "commit_ref", confidence: 1 }],
});

it("shows Decisions, Sessions and Commits in a group's rail, read through each member", async () => {
  entries = [
    { ...entry(7), status: "current", version_count: 1 },
    { ...entry(8), status: "current", version_count: 1 },
  ];
  groups = [group([7, 8], { version_count: 1 })];
  const shared = { id: "s-shared", vendor: "claude", title: "Shared session" };
  answers = {
    "api/sessions?clone=clone&pr=7": local(
      [shared, { id: "s-seven", vendor: "claude", title: "Seven session" }],
      [commitOf("b".repeat(40), "s-shared", "2026-10-26T12:00:00Z")],
    ),
    "api/sessions?clone=clone&pr=8": local(
      [shared],
      [
        commitOf("a".repeat(40), "s-shared", "2026-10-26T11:00:00Z"),
        commitOf("b".repeat(40), "s-shared", "2026-10-26T12:00:00Z"),
      ],
    ),
    "api/decisions?repository=acme%2Fdemo&pr=7&head=head": {
      review_generated_at: null,
      sessions: [
        {
          agent: "claude",
          session_id: "s-shared",
          title: "Shared session",
          live: false,
          coverage: "extracted",
          updated_at: null,
          capturing: false,
          decisions: [
            {
              decision_id: "d1",
              title: "Use a queue",
              summary: "Queue it",
              category: "design",
              who: "human",
              decided_at: "2026-10-26T10:00:00Z",
              files: [],
            },
          ],
        },
      ],
    },
    [`api/commit?clone=clone&pr=8&oid=${"a".repeat(40)}`]: {
      body: "Body of a",
      files: [{ path: "src/a.ts", status: "M", additions: 1, deletions: 0 }],
    },
  };
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  const sessions = node.querySelector('section[aria-label="Sessions"]')!;
  expect(sessions.textContent).toContain("Seven session");
  expect(sessions.textContent?.match(/Shared session/g)).toHaveLength(1);
  const commits = node.querySelector('section[aria-label="Commits"]')!;
  expect(commits.textContent).toContain("2 commits");
  expect(commits.textContent!.indexOf(`Commit ${"a".repeat(40)}`)).toBeLessThan(
    commits.textContent!.indexOf(`Commit ${"b".repeat(40)}`),
  );
  expect(node.querySelector('section[aria-label="Decisions"]')!.textContent).toContain(
    "Use a queue",
  );

  // A commit opened alone reads its detail through the member that linked it.
  rail.commit = "a".repeat(40);
  await act(async () => root.render(<App />));
  expect(requests.map((r) => r.path)).toContain(
    `api/commit?clone=clone&pr=8&oid=${"a".repeat(40)}`,
  );
});

it("hands the viewer every member's review threads as GitHub has them now", async () => {
  entries = [
    { ...entry(7), status: "current", version_count: 1 },
    { ...entry(8), status: "current", version_count: 1 },
  ];
  entries[0]!.pull_request.unresolved = 1;
  entries[1]!.pull_request.unresolved = 0;
  // A landed member discovery no longer lists: its count is unknown.
  groups = [group([7, 8], { version_count: 1, landed: [{ number: 9, state: "merged" }] })];
  answers = {
    "api/prs/review-threads?repository=acme%2Fdemo&pr=7&unresolved=1": {
      threads: [{ id: "T7" }],
      capped: false,
    },
    "api/prs/review-threads?repository=acme%2Fdemo&pr=9&unresolved=-1": {
      threads: [{ id: "T9" }],
      capped: true,
    },
  };
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  const ours = { ...example, review: { ...example.review, repository: "acme/demo" } };
  // One list for the whole group, cut short as one member's is.
  expect(rail.liveThreads?.(ours as never)).toEqual({
    unresolved: new Set(["T7", "T9"]),
    complete: false,
  });
  // With none unresolved, a member's threads are not asked for.
  expect(requests.map((r) => r.path).filter((path) => path.includes("review-threads"))).toEqual([
    "api/prs/review-threads?repository=acme%2Fdemo&pr=9&unresolved=-1",
    "api/prs/review-threads?repository=acme%2Fdemo&pr=7&unresolved=1",
  ]);
  // Another repository's review keeps its own threads.
  expect(rail.liveThreads?.(example as never)).toBeNull();
});

it("keeps reading a removed member's threads while its saved review is displayed", async () => {
  entries = [entry(7)];
  entries[0]!.pull_request.unresolved = 0;
  groups = [group([7], { version_count: 1, outdated: true })];
  const saved = {
    ...example,
    review: { ...example.review, repository: "acme/demo" },
    stack: {
      title: "Saved group",
      members: [7, 8].map((number) => ({ number, head_sha: "head", review_version: 1 })),
    },
  };
  const path = "api/prs/review-threads?repository=acme%2Fdemo&pr=8&unresolved=-1";
  answers = {
    "api/groups/g1/document": saved,
    [path]: { threads: [{ id: "T8" }], capped: false },
  };
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  expect(requests.map((r) => r.path)).toContain(path);
  expect(rail.liveThreads?.(saved as never)).toEqual({
    unresolved: new Set(["T8"]),
    complete: true,
  });
});

it("shows a group member's file patch once however many of its hunks the review cites", async () => {
  entries = [{ ...entry(7), status: "current", version_count: 1 }];
  groups = [group([7], { version_count: 1 })];
  const patch = "@@ -1,1 +1,1 @@\n-old line\n+only once\n";
  // The daemon answers the member's whole file patch for each cited hunk.
  for (const hunk of example.index.hunks.filter((h) => h.path === "queue/store.go"))
    answers[`api/groups/g1/patch?version=3&path=queue%2Fstore.go&hunk=${hunk.id}`] = { patch };
  rail.file = "queue/store.go";
  history.replaceState(null, "", "/s/test-ns/?group=g1");
  await act(async () => root.render(<App />));
  const files = node.querySelector('section[aria-label="Files"]')!;
  expect(files.textContent?.match(/only once/g)).toHaveLength(1);
});

it("lists and reads a group's files for the earlier version on screen", async () => {
  entries = [{ ...entry(7), status: "current", version_count: 2 }];
  groups = [group([7], { version_count: 2 })];
  const earlier = {
    ...example,
    review: { ...example.review, version: 2 },
    index: {
      ...example.index,
      hunks: example.index.hunks
        .filter((h) => h.path === "queue/store.go")
        .map((h) => ({ ...h, path: "queue/earlier.go" })),
    },
  };
  answers["api/groups/g1/document?version=2"] = earlier;
  answers["api/groups/g1/versions"] = [{ version: 2 }, { version: 3 }];
  rail.file = "queue/earlier.go";
  history.replaceState(null, "", "/s/test-ns/?group=g1&review=2");
  await act(async () => root.render(<App />));
  const files = node.querySelector('section[aria-label="Files"]')!;
  expect(Array.from(files.querySelectorAll("li"), (li) => li.textContent)).toEqual([
    "queue/earlier.go",
  ]);
  expect(
    requests.filter((r) => r.path.startsWith("api/groups/g1/patch")).map((r) => r.path),
  ).toSatisfy(
    (paths: string[]) =>
      paths.length > 0 && paths.every((path) => path.includes("version=2&path=queue%2Fearlier.go")),
  );
});

it("says what changed in a unit's review version since the one before", () => {
  const v = (members: [number, string][], approved?: number[] | null, commits: string[] = []) => ({
    version: 1,
    model: "m",
    recorded_cost_usd: null,
    members: members.map(([number, head_sha]) => ({ number, head_sha, review_version: 1 })),
    commits,
    approved,
  });
  const first = v(
    [
      [7, "a"],
      [8, "b"],
    ],
    [],
    ["c1"],
  );
  expect(versionNote(first)).toBe("First review of 2 pull requests and 1 commit");
  expect(
    versionNote(
      v(
        [
          [7, "a2"],
          [9, "c"],
        ],
        [9],
        [],
      ),
      first,
    ),
  ).toBe("#9 joined · #8 left · #7 pushed · 1 commit left · #9 approved");
  expect(
    versionNote(
      v(
        [
          [7, "a"],
          [8, "b"],
        ],
        [],
        ["c1"],
      ),
      v(
        [
          [7, "a"],
          [8, "b"],
        ],
        [8],
        ["c1"],
      ),
    ),
  ).toBe("#8 no longer approved");
  // #8 joined; #7, approved before, merged since: not "no longer approved".
  expect(
    versionNote(
      v(
        [
          [7, "a"],
          [8, "b"],
        ],
        [],
        [],
      ),
      v([[7, "a"]], [7], []),
      [7],
    ),
  ).toBe("#8 joined");
  // A version that did not record approvals compares none.
  expect(
    versionNote(
      v(
        [
          [7, "a"],
          [8, "b"],
        ],
        [7],
        ["c1"],
      ),
      v(
        [
          [7, "a"],
          [8, "b"],
        ],
        null,
        ["c1"],
      ),
    ),
  ).toBe("Same pull requests as the version before");
});
