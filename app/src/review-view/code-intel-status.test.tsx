import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { CodeIntelContext } from "./code-intel-api";
import { IntelStatusLine } from "./code-intel-status";

let root: Root;
let node: HTMLDivElement;

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  history.replaceState(null, "", "/s/test-ns/?repository=acme%2Fdemo&pr=7");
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

it("links missing language servers to Settings › Reviews › Language support", async () => {
  vi.stubGlobal("fetch", async () =>
    Response.json({
      head: "abc",
      languages: [
        {
          id: "typescript",
          label: "TypeScript",
          state: "unavailable",
          detail: "TypeScript code intelligence needs tsgo, which this installation does not have",
          missing: true,
        },
        {
          id: "go",
          label: "Go",
          state: "unavailable",
          detail: "Too many reviews are open for code intelligence; close one and try again",
        },
        {
          id: "python",
          label: "Python",
          state: "ready",
        },
      ],
    }),
  );

  await act(async () => {
    root.render(
      <CodeIntelContext.Provider value="clone=c1&pr=7">
        <IntelStatusLine />
      </CodeIntelContext.Provider>,
    );
  });

  const items = Array.from(node.querySelectorAll("li"));
  expect(items).toHaveLength(3);

  // Missing server shows a Set up link pointing to Settings › Reviews (#language-support).
  const tsLink = items[0]!.querySelector("a");
  expect(tsLink?.textContent).toBe("Set up");
  expect(tsLink?.getAttribute("href")).toBe(
    "/s/test-ns/?page=settings&section=reviews#language-support",
  );
  expect(items[0]!.textContent).not.toContain("unavailable");

  // Non-missing unavailable (workspace error) still shows plain "unavailable" with no link.
  expect(items[1]!.querySelector("a")).toBeNull();
  expect(items[1]!.textContent).toContain("unavailable");

  // Ready language shows "ready".
  expect(items[2]!.textContent).toContain("ready");
});

it("shows installing state while a language server is downloading", async () => {
  vi.stubGlobal("fetch", async () =>
    Response.json({
      head: "abc",
      languages: [{ id: "typescript", label: "TypeScript", state: "installing" }],
    }),
  );

  await act(async () => {
    root.render(
      <CodeIntelContext.Provider value="clone=c1&pr=7">
        <IntelStatusLine />
      </CodeIntelContext.Provider>,
    );
  });

  expect(node.textContent).toContain("TypeScript");
  expect(node.textContent).toContain("installing");
});
