import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ReviewsSection, type ReviewDefaults } from "./settings";

let root: Root;
let node: HTMLDivElement;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  history.replaceState(null, "", "/s/test-ns/?page=settings&section=reviews");
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
});
afterEach(() => {
  act(() => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

/** Draws the section and returns the bodies of the PUTs to api/automatic. */
async function draw(defaults: ReviewDefaults, automatic: Record<string, unknown> = {}) {
  const puts: Record<string, unknown>[] = [];
  vi.stubGlobal("fetch", async (_input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === "PUT") puts.push(JSON.parse(String(init.body)));
    if (init?.method === "PUT") return new Response(null, { status: 204 });
    return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
  });
  await act(async () => {
    root.render(
      <ReviewsSection
        automatic={{ enabled: true, updates: "always", ...automatic } as never}
        defaults={defaults}
        changed={async () => {}}
      />,
    );
  });
  return puts;
}

async function pick(id: string, value: string) {
  const select = node.querySelector<HTMLSelectElement>(`#${id}`)!;
  await act(async () => {
    const set = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!;
    set.call(select, value);
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await act(async () => {});
}

it("keeps the auto backend when another setting changes", async () => {
  const puts = await draw({ backend: "auto", model: "" });
  expect(node.querySelector<HTMLSelectElement>("#review-agent")?.value).toBe("claude");
  await pick("review-automatic", "never");
  expect(puts.at(-1)).toMatchObject({ backend: "auto", model: "" });
});

it("drops a reasoning effort the saved model does not support", async () => {
  const puts = await draw({ backend: "claude", model: "claude-sonnet-5-5", effort: "ultra" });
  await pick("review-automatic", "never");
  expect(puts.at(-1)).toMatchObject({ backend: "claude", effort: "" });
});

it("keeps a supported effort", async () => {
  const puts = await draw({ backend: "claude", model: "claude-sonnet-5-5", effort: "high" });
  await pick("review-automatic", "never");
  expect(puts.at(-1)).toMatchObject({ effort: "high" });
});

it("offers the model's effort levels, as onboarding does", async () => {
  await draw({ backend: "codex", model: "gpt-6.1-sol", effort: "" });
  const levels = () =>
    [...node.querySelector<HTMLSelectElement>("#review-effort")!.options].map((o) => o.value);
  expect(levels()).toEqual(["", "low", "medium", "high", "xhigh", "max", "ultra"]);
  expect(node.querySelector("#review-effort")!.textContent).toContain("Extra high effort");
  await draw({ backend: "claude", model: "claude-sonnet-5-5", effort: "" });
  expect(levels()).toEqual(["", "low", "medium", "high", "xhigh", "max"]);
});

it("sets the largest pull request reviewed automatically, and no limit", async () => {
  const puts = await draw({ backend: "claude", model: "claude-sonnet-5-5" }, { max_lines: 10000 });
  const select = () => node.querySelector<HTMLSelectElement>("#review-max-lines")!;
  expect(select().value).toBe("10000");
  await pick("review-max-lines", "25000");
  expect(puts.at(-1)).toMatchObject({ max_lines: 25000 });
  await pick("review-max-lines", "0");
  expect(puts.at(-1)).toMatchObject({ max_lines: 0 });
  expect(select().selectedOptions[0]?.textContent).toBe("No limit");
});

it("lists a limit set elsewhere and leaves it out of other saves", async () => {
  const puts = await draw({ backend: "claude", model: "claude-sonnet-5-5" }, { max_lines: 7500 });
  expect(node.querySelector<HTMLSelectElement>("#review-max-lines")?.value).toBe("7500");
  await pick("review-automatic", "on_open");
  expect(puts.at(-1)).not.toHaveProperty("max_lines");
});

it("hides the size limit while automatic reviews are off", async () => {
  await draw({ backend: "claude", model: "claude-sonnet-5-5" }, { enabled: false });
  expect(node.querySelector("#review-max-lines")).toBeNull();
});
