import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { SavedStateNotice } from "./ui-state";

let root: Root;
let node: HTMLDivElement;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
});

it("draws nothing while the state is read or saved, so the page never moves", async () => {
  const retry = vi.fn(async () => undefined);
  for (const state of [
    { ready: false, saving: false, error: "", retry },
    { ready: true, saving: true, error: "", retry },
    { ready: true, saving: false, error: "", retry },
  ]) {
    await act(async () => root.render(<SavedStateNotice state={state} label="inbox state" />));
    expect(node.innerHTML).toBe("");
  }
});

it("says a failed save, with a retry", async () => {
  const retry = vi.fn(async () => undefined);
  await act(async () =>
    root.render(
      <SavedStateNotice
        state={{ error: "Could not save your changes.", retry }}
        label="inbox state"
      />,
    ),
  );
  expect(node.querySelector('[role="alert"]')?.textContent).toContain(
    "Could not save your changes.",
  );
  await act(async () => node.querySelector("button")?.click());
  expect(retry).toHaveBeenCalledOnce();
});
