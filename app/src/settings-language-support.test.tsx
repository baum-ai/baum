import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { type LanguageServersResponse, LanguageSupportSection } from "./settings-language-support";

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
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const baseResponse: LanguageServersResponse = {
  available: true,
  dir: "/home/dev/.local/state/baum/language-servers",
  home: "/home/dev",
  servers: [
    {
      id: "typescript",
      label: "TypeScript",
      binary: "tsgo",
      version: "7.0.2",
      state: "not_installed",
      can_install: true,
      can_remove: false,
      needs_met: true,
    },
    {
      id: "go",
      label: "Go",
      binary: "gopls",
      version: "v0.24.0",
      state: "not_installed",
      can_install: false,
      can_remove: false,
      needs: "go",
      needs_met: false,
      needs_detail: "Go code intelligence needs the go command",
    },
    {
      id: "rust",
      label: "Rust",
      binary: "rust-analyzer",
      version: "2026-11-30",
      state: "installed",
      source: "downloaded",
      can_install: true,
      can_remove: true,
      needs: "cargo",
      needs_met: true,
    },
    {
      id: "python",
      label: "Python",
      binary: "ty",
      version: "1.2.0",
      state: "installed",
      source: "bundled",
      can_install: true,
      can_remove: false,
      needs_met: true,
    },
  ],
};

it("lists language servers, downloads into the app folder and removes downloaded servers", async () => {
  vi.useFakeTimers();
  let state: LanguageServersResponse = structuredClone(baseResponse);
  let polls = 0;
  const calls: string[] = [];

  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    calls.push(`${method} ${url}`);
    if (method === "POST" && url.includes("api/settings/language-servers/typescript/install")) {
      state = {
        ...state,
        servers: state.servers.map((s) =>
          s.id === "typescript" ? { ...s, state: "installing" } : s,
        ),
      };
      return Response.json(state, { status: 202 });
    }
    if (method === "DELETE" && url.includes("api/settings/language-servers/rust")) {
      state = {
        ...state,
        servers: state.servers.map((s) =>
          s.id === "rust"
            ? { ...s, state: "not_installed", source: undefined, can_remove: false }
            : s,
        ),
      };
      return Response.json(state);
    }
    if (method === "GET" && url.includes("api/settings/language-servers")) {
      if (state.servers.some((s) => s.state === "installing")) {
        polls += 1;
        if (polls >= 1) {
          state = {
            ...state,
            servers: state.servers.map((s) =>
              s.id === "typescript"
                ? { ...s, state: "installed", source: "downloaded", can_remove: true }
                : s,
            ),
          };
        }
      }
      return Response.json(state);
    }
    return new Response("not found", { status: 404 });
  });

  await act(async () => {
    root.render(<LanguageSupportSection />);
  });

  expect(node.textContent).toContain("Language support");
  expect(node.textContent).toContain("~/.local/state/baum/language-servers");
  expect(node.textContent).toContain("Go code intelligence needs the go command");
  expect(node.textContent).toContain("Bundled");

  const buttons = Array.from(node.querySelectorAll("button"));
  const downloadTs = buttons.find((b) => b.textContent === "Download" && !b.disabled)!;
  const disabledGo = buttons.find((b) => b.textContent === "Download" && b.disabled)!;
  expect(downloadTs).toBeTruthy();
  expect(disabledGo).toBeTruthy();

  await act(async () => {
    downloadTs.click();
  });
  expect(node.textContent).toContain("Downloading…");

  await act(async () => {
    await vi.advanceTimersByTimeAsync(1100);
  });
  expect(node.textContent).not.toContain("Downloading…");
  expect(calls.some((c) => c.startsWith("POST "))).toBe(true);

  const removeButtons = Array.from(node.querySelectorAll("button")).filter(
    (b) => b.textContent === "Remove",
  );
  // Both TypeScript (newly downloaded) and Rust (downloaded) have Remove buttons; Python (bundled) does not.
  expect(removeButtons).toHaveLength(2);

  await act(async () => {
    removeButtons[1]!.click();
  });
  expect(calls.some((c) => c.includes("DELETE") && c.includes("rust"))).toBe(true);
});

it("shows failed download error and retry button", async () => {
  vi.stubGlobal("fetch", async () =>
    Response.json({
      available: true,
      dir: "/state/language-servers",
      servers: [
        {
          id: "typescript",
          label: "TypeScript",
          binary: "tsgo",
          version: "7.0.2",
          state: "failed",
          can_install: true,
          can_remove: false,
          needs_met: true,
          error: "checksum mismatch",
        },
      ],
    }),
  );

  await act(async () => {
    root.render(<LanguageSupportSection />);
  });

  expect(node.textContent).toContain("Failed");
  expect(node.textContent).toContain("checksum mismatch");
  expect(node.querySelector("button")?.textContent).toBe("Try again");
});
