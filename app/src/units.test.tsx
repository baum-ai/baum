import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ReviewGroup } from "./api";
import { movingText } from "./unit-edit";
import { PartOf, type Unit, unitCounts } from "./units";

// #3's branch names DEMO-41, which Linear has not read lately.
const unit: Unit = {
  id: "unit",
  kind: "feature",
  title: "A unit",
  intent: "",
  reasons: [],
  pull_requests: [
    {
      number: 3,
      title: "Change 3",
      state: "open",
      url: "",
      review_page: true,
      method: "pr_created",
      confidence: 1,
      reason: "",
    },
  ],
  issues: [
    {
      key: "DEMO-41",
      title: "",
      state: "",
      url: "",
      pending: true,
      method: "named_by",
      confidence: 0.9,
      reason: "Named by the branch or title of #3.",
    },
  ],
  sessions: [],
};

let root: Root;
let node: HTMLDivElement;
let answer: () => Response;
let reads: number;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  reads = 0;
  vi.stubGlobal("fetch", async () => {
    reads += 1;
    return answer();
  });
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
});

const toggle = () => node.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
const render = async () => {
  await act(async () =>
    root.render(<PartOf units={[unit]} repository="acme/demo" number={3} linkPrefix="" />),
  );
  // The read answers.
  await act(async () => {});
};

it("counts folded what it lists opened when Linear finds no such issue", async () => {
  answer = () => Response.json({ issues: {}, unread: [] });
  await render();
  expect(reads).toBe(1);
  expect(toggle().textContent).not.toContain("issue");
  await act(async () => toggle().click());
  expect(node.textContent).not.toContain("DEMO-41");
  expect(node.textContent).not.toContain("could not be read");
});

it("keeps the issues Linear could not be read for, and reads them again on Retry", async () => {
  answer = () => Response.json({ code: "failed", message: "down" }, { status: 502 });
  await render();
  expect(toggle().textContent).toContain("1 issue");
  await act(async () => toggle().click());
  expect(node.textContent).toContain("DEMO-41");
  expect(node.textContent).toContain("Some issues could not be read from Linear.");
  answer = () =>
    Response.json({
      issues: {
        "DEMO-41": {
          key: "DEMO-41",
          title: "Extract the header",
          state: "Done",
          url: "https://linear.app/acme/issue/DEMO-41",
        },
      },
      unread: [],
    });
  const retry = Array.from(node.querySelectorAll("button")).find((b) => b.textContent === "Retry")!;
  await act(async () => retry.click());
  await act(async () => {});
  expect(reads).toBe(2);
  expect(node.textContent).toContain("Extract the header");
  expect(node.textContent).not.toContain("could not be read");
  expect(toggle().textContent).toContain("1 issue");
});

it("lists a pull request whose state is not known apart, by its number, and counts it apart", async () => {
  answer = () => Response.json({ issues: {}, unread: [] });
  const pull = (number: number, title: string, state: string) => ({
    ...unit.pull_requests[0]!,
    number,
    title,
    state,
    review_page: false,
  });
  const mixed: Unit = {
    ...unit,
    issues: [],
    pull_requests: [
      unit.pull_requests[0]!,
      pull(40, "", ""),
      { ...pull(42, "", ""), url: "https://github.com/acme/demo/pull/42" },
      pull(41, "Name the fork's remote", "merged"),
    ],
  };
  expect(unitCounts(mixed, 0)).toBe("1 to review · 2 state unknown · 1 merged");
  await act(async () =>
    root.render(<PartOf units={[mixed]} repository="acme/demo" number={3} linkPrefix="" />),
  );
  await act(async () => toggle().click());
  const lists = [...node.querySelectorAll(".local-unit-list")].map((list) => [
    list.firstElementChild!.textContent,
    [...list.querySelectorAll("li")].map(
      (li) => li.querySelector(".local-group-member-title")!.textContent,
    ),
  ]);
  expect(lists).toEqual([
    ["To review", [expect.stringContaining("Change 3")]],
    [
      "State unknown",
      [expect.stringMatching(/^No title known/), expect.stringMatching(/^No title known/)],
    ],
    ["Done", [expect.stringContaining("Name the fork's remote")]],
  ]);
  expect(node.textContent).not.toContain("#40#40");
  // One with an address still opens it on GitHub.
  expect(node.querySelector('a[href="https://github.com/acme/demo/pull/42"]')?.textContent).toBe(
    "No title known",
  );
});

it("says what moving a pull request does to the unit it leaves", () => {
  const from = (scoper: string) =>
    ({ id: "u", name: "Approve the fork's change", unit: { scoper } }) as unknown as ReviewGroup;
  // A scoper's unit is grouped again without it: it stays a unit while two
  // pull requests to review are left.
  expect(movingText(9, from("issue"), [41, 40])).toBe(
    "#9 is in “Approve the fork's change”. Adding it here takes it out of that unit, and baum groups the rest of its work again without it.",
  );
  expect(movingText(9, from("issue"), [41])).toBe(
    "#9 is in “Approve the fork's change”. Adding it here takes it out of that unit, and baum groups the rest of its work again without it. #41 is left on its own in “Approve the fork's change”, so “Approve the fork's change” is no longer a unit.",
  );
  // The person's keeps the rest, which may be too little for a unit.
  expect(movingText(9, from("manual"), [41])).toBe(
    "#9 is in “Approve the fork's change”. Adding it here takes it out of that unit, which then no longer reviews it. #41 is left on its own in “Approve the fork's change”, so “Approve the fork's change” is no longer a unit.",
  );
  expect(movingText(9, from("manual"), [41, 7])).toBe(
    "#9 is in “Approve the fork's change”. Adding it here takes it out of that unit, which then no longer reviews it.",
  );
});
