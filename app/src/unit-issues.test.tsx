import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { type Unit, useUnitIssues } from "./units";

const unit = {
  id: "u1",
  kind: "feature",
  title: "Unit",
  intent: "",
  reasons: [],
  pull_requests: [],
  issues: [{ key: "DEMO-41", title: "", state: "", url: "", pending: true }],
  sessions: [],
} as unknown as Unit;

let reads = 0;
let fail = true;

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  reads = 0;
  fail = true;
  vi.stubGlobal("fetch", async (input: string) => {
    if (!String(input).includes("api/units/issues")) return new Response("", { status: 404 });
    reads++;
    if (fail) return new Response("Linear unavailable", { status: 502 });
    return Response.json({
      issues: { "DEMO-41": { key: "DEMO-41", title: "Read", state: "Todo", url: "u" } },
    });
  });
});
afterEach(() => vi.unstubAllGlobals());

// A failed Linear read is not retried while the unit stays open, so it
// cannot loop, and is tried again when the unit is opened next.
test("a failed issue read is tried again when the unit opens again, once", async () => {
  const node = document.createElement("div");
  const root = createRoot(node);
  const result = { current: undefined as ReturnType<typeof useUnitIssues> | undefined };
  const Probe = ({ active }: { active: boolean }) => {
    result.current = useUnitIssues(unit, active);
    return null;
  };
  const render = async (active: boolean) => {
    await act(async () => root.render(<Probe active={active} />));
    for (let i = 0; i < 5; i++) await act(async () => await new Promise((r) => setTimeout(r, 0)));
  };
  await render(false);
  expect(reads).toBe(0);
  await render(true);
  expect(reads).toBe(1);
  await render(true);
  expect(reads).toBe(1);
  fail = false;
  await render(false);
  await render(true);
  expect(reads).toBe(2);
  expect(result.current?.issues.map((issue) => issue.title)).toEqual(["Read"]);
  await act(async () => root.unmount());
});
