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
async function draw(defaults: ReviewDefaults) {
  const puts: Record<string, unknown>[] = [];
  vi.stubGlobal("fetch", async (_input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === "PUT") puts.push(JSON.parse(String(init.body)));
    if (init?.method === "PUT") return new Response(null, { status: 204 });
    return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
  });
  await act(async () => {
    root.render(
      <ReviewsSection
        automatic={{ enabled: true, updates: "always" } as never}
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
