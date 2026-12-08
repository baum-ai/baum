import { expect, it } from "vitest";
import { groupRows, type ReviewGroup } from "./api";

const group = (id: string, members: number[], kind: "group" | "stack" | "unit"): ReviewGroup => ({
  id,
  repository: "acme/demo",
  name: id,
  members,
  stack: kind === "stack",
  unit: kind === "unit" ? { kind: "feature", intent: "", scoper: "session" } : undefined,
  created_at: "",
  updated_at: "",
  version_count: 0,
  latest: null,
  risk_score: null,
  reviewed: [],
  outdated: false,
});
const rows = (...numbers: number[]) =>
  numbers.map((number) => ({ repository: "Acme/Demo", number }));
const held = (
  groups: ReviewGroup[],
  shown: { repository: string; number: number }[],
  units = true,
) =>
  groupRows(groups, shown, (row) => row, { units }).map(({ group, members }) => [
    group.id,
    members.map((m) => m.number),
  ]);

it("holds each pull request in one row: a person's group, then a unit, then a stack", () => {
  expect(
    held(
      [
        group("stack", [1, 2, 3], "stack"),
        group("unit", [2, 3, 6], "unit"),
        group("mine", [4, 5], "group"),
      ],
      rows(1, 2, 3, 4, 5, 6),
    ),
  ).toEqual([
    ["mine", [4, 5]],
    ["unit", [2, 3, 6]],
    ["stack", [1]],
  ]);
});

it("keeps a stack's row when a unit's pull requests are all in it", () => {
  expect(
    held([group("stack", [1, 2, 3], "stack"), group("unit", [2, 3, 9], "unit")], rows(1, 2, 3)),
  ).toEqual([["stack", [1, 2, 3]]]);
});

it("gives a unit a row only for two or more pull requests no other row holds", () => {
  // #11 is in both units: the older takes it, and the other unit's lone
  // pull request stays a row of its own.
  expect(
    held([group("older", [7, 11], "unit"), group("newer", [9, 11], "unit")], rows(7, 9, 11)),
  ).toEqual([["older", [7, 11]]]);
  expect(held([group("unit", [7, 12], "unit")], rows(7))).toEqual([]);
});

it("leaves units out without `units`, groups and stacks as they are", () => {
  const groups = [
    group("stack", [1, 2, 3], "stack"),
    group("unit", [2, 3, 6, 7], "unit"),
    group("mine", [4, 5], "group"),
  ];
  expect(held(groups, rows(1, 2, 3, 4, 5, 6, 7), false)).toEqual([
    ["mine", [4, 5]],
    ["stack", [1, 2, 3]],
  ]);
  // On, which the Inbox always is, the unit takes its row.
  expect(held(groups, rows(1, 2, 3, 4, 5, 6, 7))).toEqual([
    ["mine", [4, 5]],
    ["unit", [2, 3, 6, 7]],
    ["stack", [1]],
  ]);
});
