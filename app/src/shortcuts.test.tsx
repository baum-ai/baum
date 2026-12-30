import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Inbox } from "./inbox";
import {
  commandAction,
  forgetLastRows,
  INBOX_SHORTCUTS,
  isGitHubKey,
  KeyBar,
  shortcutMatches,
  listKeys,
  MAC,
  moveFocus,
  pageKeyShortcut,
  pageModifier,
  reviewKeyStep,
  ShortcutsSheet,
  shouldIgnore,
  useCommandKeys,
  useRowFocus,
  useShortcuts,
  useTabStops,
} from "./shortcuts";
import { rowKey, type Entry, type ReviewGroup } from "./api";
import type { ReactNode } from "react";
import {
  PageRefreshProvider,
  RefreshButton,
  type RefreshRun,
  usePageRefresh,
  usePageRefreshAction,
  useReread,
} from "./shell";

const entry = (number: number, patch: Partial<Entry> = {}, mine = true): Entry => ({
  pull_request: {
    repository: "acme/demo",
    number,
    title: `Change ${number}`,
    url: `https://github.com/acme/demo/pull/${number}`,
    head_sha: "head",
    state: "OPEN",
    draft: false,
    fork: false,
    authored_by_me: mine,
    review_requested_from_me: false,
    author_has_write: true,
    team_membership_known: true,
    viewer_can_push: true,
    review: "",
    checks: "passing",
    merge: "ready",
    unresolved: 0,
    unresolved_capped: false,
  },
  clone_id: "clone",
  status: "no_review",
  version_count: 0,
  latest: null,
  risk_score: null,
  historical: false,
  stale: false,
  review: "",
  checks: "passing",
  merge: "ready",
  unresolved: 0,
  unresolved_capped: false,
  review_minutes: null,
  ...patch,
});
const group = {
  id: "g1",
  repository: "acme/demo",
  name: "Auth rework",
  members: [5, 6],
  created_at: "2026-10-26T10:00:00Z",
  updated_at: "2026-10-26T10:00:00Z",
  version_count: 0,
  latest: null,
  risk_score: null,
  reviewed: [],
  outdated: false,
} as ReviewGroup;

// Drawn order: Needs changes (#2); Ready to merge: the group (#5 and #6
// inside it, collapsed), then #1; Other (#3).
const rows = [
  entry(1),
  entry(2, { merge: "conflict", checks: "failing" }),
  entry(3, {}, false),
  entry(5),
  entry(6),
];
let root: Root;
let node: HTMLDivElement;
const handlers = {
  generate: vi.fn(),
  refresh: vi.fn(),
  fix: vi.fn(),
  setSelection: vi.fn(),
};
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  history.replaceState(null, "", "/s/test-ns/");
  // jsdom has no modal dialogs.
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  for (const handler of Object.values(handlers)) handler.mockClear();
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise<Response>(() => {})),
  );
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
  forgetLastRows();
});

const render = (props: Partial<Parameters<typeof Inbox>[0]> = {}) =>
  act(async () =>
    root.render(
      <Inbox
        rows={rows}
        cloneFor={() => "clone"}
        selection={new Set()}
        setSelection={handlers.setSelection}
        Link={({ children, ...props }) => <a {...props}>{children}</a>}
        groups={[group]}
        fix={handlers.fix}
        generate={handlers.generate}
        refresh={handlers.refresh}
        {...props}
      />,
    ),
  );
const press = (key: string, init: KeyboardEventInit = {}, target: Element = document.body) =>
  act(async () => {
    target.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, ...init }));
  });
const focused = () => node.querySelector("[data-focused]");
const focusedTitle = () => focused()?.querySelector(".inbox-pr-title")?.textContent;

it("moves the row focus through the drawn rows, group rows included, and stops at the ends", async () => {
  await render();
  expect(focused()).toBeNull();
  await press("j");
  expect(focusedTitle()).toBe("Change 2");
  await press("ArrowDown");
  expect(focusedTitle()).toBe("Auth rework");
  expect(document.activeElement).toBe(focused()?.querySelector("a"));
  // The group's members are collapsed, so the next row is the loose one.
  await press("j");
  expect(focusedTitle()).toBe("Change 1");
  await press("j");
  expect(focusedTitle()).toBe("Change 3");
  await press("j");
  expect(focusedTitle()).toBe("Change 3");
  await press("k");
  await press("ArrowUp");
  expect(focusedTitle()).toBe("Auth rework");
});

it("opens the focused pull request on GitHub with the command key, Shift and G", async () => {
  const opened: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    if (this.target === "_blank") opened.push(this.href);
  });
  await render();
  const github = { ...(MAC ? { metaKey: true } : { ctrlKey: true }), shiftKey: true, code: "KeyG" };
  await press("G", github);
  expect(opened).toEqual([]);
  await press("j");
  await press("G", github);
  expect(opened).toEqual(["https://github.com/acme/demo/pull/2"]);
  // A group's row has no one pull request to open.
  await press("j");
  await press("G", github);
  expect(opened).toHaveLength(1);
  // Not g or Shift+G alone, which go to the first and last row, nor under a
  // dialog.
  await press("g", { code: "KeyG" });
  expect(focusedTitle()).toBe("Change 2");
  await press("G", { shiftKey: true, code: "KeyG" });
  expect(focusedTitle()).not.toBe("Change 2");
  const dialog = document.createElement("dialog");
  dialog.open = true;
  document.body.append(dialog);
  await press("G", github);
  dialog.remove();
  expect(opened).toHaveLength(1);
  // It works while typing, as the app-wide keys do.
  const input = document.createElement("input");
  document.body.append(input);
  await press("G", github, input);
  input.remove();
  expect(opened).toEqual([
    "https://github.com/acme/demo/pull/2",
    "https://github.com/acme/demo/pull/3",
  ]);
  vi.restoreAllMocks();
});

it("reads the GitHub key by its letter, or its place without Latin letters", () => {
  const key = (patch: Partial<KeyboardEvent>) => ({
    key: "",
    code: "",
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    ...patch,
  });
  const ctrl = { ctrlKey: true, shiftKey: true, code: "KeyG" };
  const cmd = { metaKey: true, shiftKey: true, code: "KeyG" };
  expect(isGitHubKey(key({ ...ctrl, key: "G" }), false)).toBe(true);
  expect(isGitHubKey(key({ ...cmd, key: "G" }), true)).toBe(true);
  expect(isGitHubKey(key({ ...ctrl, key: "П" }), false)).toBe(true);
  // A Latin layout with another letter on G's place reads the letter.
  expect(isGitHubKey(key({ ...ctrl, key: "J" }), false)).toBe(false);
  // The other platform's modifier, or none, or without Shift.
  expect(isGitHubKey(key({ ...cmd, key: "G" }), false)).toBe(false);
  expect(isGitHubKey(key({ ...ctrl, key: "G" }), true)).toBe(false);
  expect(isGitHubKey(key({ shiftKey: true, key: "G", code: "KeyG" }), false)).toBe(false);
  expect(isGitHubKey(key({ ctrlKey: true, key: "g", code: "KeyG" }), false)).toBe(false);
  expect(isGitHubKey(key({ ...ctrl, altKey: true, key: "G" }), false)).toBe(false);
});

it("visits a group's members once it is expanded", async () => {
  await render();
  await act(async () =>
    node.querySelector<HTMLElement>('button[aria-label="Expand Auth rework"]')!.click(),
  );
  for (let i = 0; i < 2; i++) await press("j");
  expect(focusedTitle()).toBe("Auth rework");
  await press("j");
  expect(focusedTitle()).toBe("Change 5");
  await press("j");
  expect(focusedTitle()).toBe("Change 6");
  await press("j");
  expect(focusedTitle()).toBe("Change 1");
});

it("skips the rows of a collapsed bucket and drops a focus that left the list", async () => {
  await render();
  await press("j");
  expect(focusedTitle()).toBe("Change 2");
  await act(async () => node.querySelector<HTMLElement>('button[aria-expanded="true"]')!.click());
  expect(focused()).toBeNull();
  await press("j");
  expect(focusedTitle()).toBe("Auth rework");
});

it("starts from the last row on k", async () => {
  await render();
  await press("k");
  expect(focusedTitle()).toBe("Change 3");
});

it("ignores keys while typing, with a modifier, or under an open dialog", async () => {
  await render();
  const input = document.createElement("input");
  const select = document.createElement("select");
  const area = document.createElement("textarea");
  const editable = document.createElement("div");
  // jsdom does not compute isContentEditable from the attribute.
  Object.defineProperty(editable, "isContentEditable", { value: true });
  node.append(input, select, area, editable);
  for (const field of [input, select, area, editable]) await press("j", {}, field);
  expect(focused()).toBeNull();
  await press("j", { ctrlKey: true });
  await press("j", { metaKey: true });
  await press("j", { altKey: true });
  expect(focused()).toBeNull();
  const dialog = document.createElement("dialog");
  dialog.open = true;
  node.append(dialog);
  await press("j");
  expect(focused()).toBeNull();
  dialog.remove();
  await press("j");
  expect(focusedTitle()).toBe("Change 2");
});

it("still works after a checkbox was clicked", async () => {
  await render();
  const box = node.querySelector<HTMLInputElement>('input[aria-label="Select acme/demo #1"]')!;
  await press("j", {}, box);
  expect(focusedTitle()).toBe("Change 2");
});

it("opens the focused row through its link", async () => {
  await render();
  const clicked = vi.fn((event: Event) => event.preventDefault());
  node.addEventListener("click", clicked);
  await press("Enter");
  expect(clicked).not.toHaveBeenCalled();
  await press("j");
  await press("o");
  expect(clicked).toHaveBeenCalledTimes(1);
  expect((clicked.mock.calls[0]![0].target as HTMLElement).textContent).toBe("Change 2");
});

it("opens with Enter from the page, and leaves Enter on the focused link to the link", async () => {
  await render();
  await press("j");
  const clicked = vi.fn((event: Event) => event.preventDefault());
  node.addEventListener("click", clicked);
  await press("Enter", {}, document.activeElement!);
  expect(clicked).not.toHaveBeenCalled();
  (document.activeElement as HTMLElement).blur();
  await press("Enter");
  expect(clicked).toHaveBeenCalledTimes(1);
});

it("toggles the selection with x", async () => {
  await render();
  await press("x");
  expect(handlers.setSelection).not.toHaveBeenCalled();
  await press("j");
  await press("x");
  const update = handlers.setSelection.mock.calls[0]![0] as (s: Set<string>) => Set<string>;
  expect([...update(new Set())]).toEqual([rowKey(rows[1]!)]);
});

it("opens Merge on a ready row only", async () => {
  await render();
  await press("j");
  await press("m");
  expect(node.querySelector("dialog")).toBeNull();
  await press("j");
  await press("j");
  expect(focusedTitle()).toBe("Change 1");
  await press("m");
  expect(node.querySelector("dialog")?.textContent).toContain("Merge pull request #1?");
});

it("calls fix only on a row that offers it, and refresh; g does not generate", async () => {
  await render();
  await press("j");
  expect(focusedTitle()).toBe("Change 2");
  await press("f");
  expect(handlers.fix).toHaveBeenCalledWith(rows[1]);
  await press("g");
  expect(handlers.generate).not.toHaveBeenCalled();
  await press("j");
  await press("f");
  expect(handlers.fix).toHaveBeenCalledTimes(1);
  await press("r");
  expect(handlers.refresh).toHaveBeenCalledTimes(1);
});

it("does not generate a review already starting, nor act on a group row", async () => {
  await render({ rows: [entry(5, { status: "generating" }), entry(6)] });
  await press("j");
  expect(focusedTitle()).toBe("Auth rework");
  await press("g");
  await press("x");
  await press("m");
  await press("f");
  expect(handlers.generate).not.toHaveBeenCalled();
  expect(handlers.setSelection).not.toHaveBeenCalled();
  expect(handlers.fix).not.toHaveBeenCalled();
  await render({ rows: [entry(1, { status: "generating" })] });
  await press("j");
  await press("g");
  expect(handlers.generate).not.toHaveBeenCalled();
});

it("clears the focus with Escape", async () => {
  await render();
  await press("j");
  await press("Escape", {}, document.activeElement!);
  expect(focused()).toBeNull();
  expect(document.activeElement).toBe(document.body);
});

function TabStops() {
  useTabStops();
  return null;
}

const renderWithTabStops = () =>
  act(async () =>
    root.render(
      <>
        <TabStops />
        <Inbox
          rows={rows}
          cloneFor={() => "clone"}
          selection={new Set()}
          setSelection={handlers.setSelection}
          Link={({ children, ...props }) => <a {...props}>{children}</a>}
        />
      </>,
    ),
  );

it("makes the row Tab lands on the focused one, but not a row the pointer focused", async () => {
  await renderWithTabStops();
  const links = () => Array.from(node.querySelectorAll<HTMLElement>(".inbox-pr-title"));
  // The pointer focusing a row's link selects nothing, as before.
  await act(async () => {
    window.dispatchEvent(new Event("pointerdown"));
    links()[0]!.focus();
  });
  expect(focused()).toBeNull();
  (document.activeElement as HTMLElement).blur();
  await press("Tab");
  await act(async () => links()[0]!.focus());
  expect(focusedTitle()).toBe(links()[0]!.textContent);
  // The row's keys act on it, and j goes on to the next.
  await press("x", {}, document.activeElement!);
  expect(handlers.setSelection).toHaveBeenCalled();
  const first = focusedTitle();
  await press("j", {}, document.activeElement!);
  expect(focusedTitle()).not.toBe(first);
});

it("moves Tab past controls that are laid out but hidden", async () => {
  await act(async () =>
    root.render(
      <>
        <TabStops />
        <button type="button" id="before">
          Before
        </button>
        <div style={{ visibility: "hidden" }}>
          <button type="button" id="hidden">
            Hidden
          </button>
        </div>
        <button type="button" id="after">
          After
        </button>
      </>,
    ),
  );
  const before = document.getElementById("before")!;
  const after = document.getElementById("after")!;
  // jsdom lays nothing out, so give every element a box.
  const rects = vi
    .spyOn(HTMLElement.prototype, "getClientRects")
    .mockReturnValue([{}] as unknown as DOMRectList);
  before.focus();
  await press("Tab", {}, before);
  rects.mockRestore();
  expect(document.activeElement).toBe(after);
});

it("takes Escape from a button Tab reached back to the focused row, keeping it", async () => {
  await renderWithTabStops();
  await press("j");
  const button = document.createElement("button");
  node.append(button);
  button.focus();
  // Before any Tab, a focused button's Escape gives the row up as before.
  await press("Escape", {}, button);
  expect(focused()).toBeNull();
  await press("j");
  button.focus();
  await press("Tab", {}, button);
  button.focus();
  await press("Escape", {}, button);
  expect(focusedTitle()).toBe("Change 2");
  expect(document.activeElement?.textContent).toBe("Change 2");
  // On the row itself, Escape still gives the row up.
  await press("Escape", {}, document.activeElement!);
  expect(focused()).toBeNull();
});

it("passes Enter and Space on a focused button to the page until Tab is pressed", async () => {
  await act(async () => root.render(<TabStops />));
  const button = document.createElement("button");
  const rowButton = document.createElement("button");
  const row = document.createElement("div");
  row.dataset.rowId = "1";
  row.append(rowButton);
  node.append(button, row);
  const key = (k: string, target: Element) => {
    const event = new KeyboardEvent("keydown", { key: k, bubbles: true });
    Object.defineProperty(event, "target", { value: target });
    return shouldIgnore(event);
  };
  expect(key("Enter", button)).toBe(false);
  await press("Tab", {}, button);
  expect(key("Enter", button)).toBe(true);
  expect(key(" ", button)).toBe(true);
  expect(key("j", button)).toBe(false);
  // A row keeps its Enter and Space.
  expect(key("Enter", rowButton)).toBe(false);
  // The pointer puts them back.
  await act(async () => {
    window.dispatchEvent(new Event("pointerdown"));
  });
  expect(key("Enter", button)).toBe(false);
});

it("leaves Enter and Space on a button Tab reached to the button", async () => {
  await renderWithTabStops();
  await press("j");
  const button = document.createElement("button");
  node.append(button);
  button.focus();
  await press("Tab", {}, button);
  button.focus();
  const clicked = vi.fn((event: Event) => event.preventDefault());
  node.addEventListener("click", clicked);
  await press("Enter", {}, button);
  await press(" ", {}, button);
  expect(clicked).not.toHaveBeenCalled();
  expect(handlers.setSelection).not.toHaveBeenCalled();
  // The page's other keys still act on the row.
  await press("j", {}, button);
  expect(focusedTitle()).not.toBe("Change 2");
});

it("lists exactly the keys that work in the sheet", async () => {
  await act(async () => root.render(<ShortcutsSheet close={() => {}} />));
  const sheet = node.querySelector("dialog")!;
  expect(sheet.open).toBe(true);
  const listed = (group: string) =>
    Array.from(sheet.querySelectorAll(`[aria-label="${group}"] dt kbd`)).map(
      (kbd) => kbd.textContent,
    );
  const headings = () => Array.from(sheet.querySelectorAll("h3")).map((h) => h.textContent);
  expect(headings()).toEqual([
    "Anywhere",
    "Inbox",
    "Pull requests",
    "A pull request or group",
    "Sessions",
    "Jobs",
    "Repositories",
    "Changes",
    "A change",
    "Settings",
    "Session panel",
    "A session or job transcript",
  ]);
  // jsdom is not a Mac: Ctrl, and Alt with the arrows for back and forward.
  expect(listed("Anywhere")).toEqual([
    "Ctrl+K",
    "Ctrl+`",
    "Ctrl+Shift+`",
    "Ctrl+.",
    "Ctrl+R",
    "Ctrl+N",
    "Ctrl+P",
    "Ctrl+1",
    "Ctrl+2",
    "Ctrl+3",
    "Ctrl+4",
    "Ctrl+5",
    "Ctrl+6",
    "Ctrl+7",
    "Ctrl+8",
    "Alt+←",
    "Alt+→",
    "?",
    "Alt",
    "Esc",
  ]);
  expect(listed("Inbox")).toEqual([
    "j",
    "↓",
    "k",
    "↑",
    "g",
    "Home",
    "G",
    "End",
    "Enter",
    "Space",
    "m",
    "f",
    "t",
    "v",
    "s",
    "e",
    "u",
    "Ctrl+Shift+G",
    "/",
    "S",
    "1–8",
    "Backspace",
    "Shift+J",
    "Shift+K",
    "Ctrl+↓",
    "Ctrl+↑",
  ]);
  expect(listed("Pull requests")).toEqual([
    "j",
    "↓",
    "k",
    "↑",
    "g",
    "Home",
    "G",
    "End",
    "Enter",
    "o",
    "x",
    "Space",
    "m",
    "f",
    "t",
    "r",
    "Ctrl+Shift+G",
    "/",
    "S",
    "1–8",
    "Backspace",
    "Esc",
    "h",
    "←",
    "l",
    "→",
  ]);
  expect(listed("A pull request or group")).toEqual([
    "j",
    "↓",
    "k",
    "↑",
    "Shift+J",
    "Shift+↓",
    "→",
    "Shift+K",
    "Shift+↑",
    "←",
    "Space",
    "Enter",
    "Esc",
    "u",
    "m",
    "f",
    "t",
    "Ctrl+Shift+G",
    "/",
    "Ctrl+F",
    "c",
    "v",
    "d",
    "a",
    "[",
    "]",
    "h",
    "l",
    "Ctrl+]",
    "u",
    "Esc",
  ]);
  const list = ["j", "↓", "k", "↑", "g", "Home", "G", "End", "Enter", "o", "Esc"];
  expect(listed("Sessions")).toEqual([...list, "p", "r", "f", "Space", "1–9"]);
  expect(listed("Jobs")).toEqual([...list, "t"]);
  expect(listed("Repositories")).toEqual([...list, "a", "/"]);
  expect(listed("Changes")).toEqual([...list, "/", "[", "]"]);
  expect(listed("A session or job transcript")).toEqual([
    "u",
    "Esc",
    "j",
    "k",
    "Space",
    "Enter",
    "f",
    "r",
  ]);
  expect(INBOX_SHORTCUTS.flatMap((s) => s.keys)).toEqual([
    "j",
    "ArrowDown",
    "k",
    "ArrowUp",
    "g",
    "Home",
    "G",
    "End",
    "Enter",
    "o",
    "x",
    " ",
    "m",
    "f",
    "t",
    "r",
  ]);
});

it("finds keys in the sheet by what they do or by the key", async () => {
  expect(shortcutMatches({ keys: ["m"], label: "Merge, where offered" }, "MERGE")).toBe(true);
  expect(shortcutMatches({ keys: ["m"], label: "Merge, where offered" }, "merge fix")).toBe(false);
  expect(shortcutMatches({ keys: ["ArrowDown"], label: "Next row" }, "↓")).toBe(true);
  expect(shortcutMatches({ keys: ["Escape"], label: "Clear the row focus" }, "esc")).toBe(true);
  await act(async () => root.render(<ShortcutsSheet close={() => {}} />));
  const sheet = node.querySelector("dialog")!;
  // It opens on the list, for reading; a typed key moves to the search field.
  expect(document.activeElement?.id).toBe("shortcuts-list");
  const input = sheet.querySelector("input")!;
  const list = document.activeElement as HTMLElement;
  const keydown = (key: string) => {
    const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
    act(() => {
      document.activeElement!.dispatchEvent(event);
    });
    return event;
  };
  // `?` (which closes the sheet) and Space (which scrolls it) stay on the list.
  keydown("?");
  keydown(" ");
  expect(document.activeElement).toBe(list);
  // `/` only moves to the field.
  expect(keydown("/").defaultPrevented).toBe(true);
  expect(document.activeElement).toBe(input);
  list.focus();
  // Another character goes to the field, not to the page's keys behind it.
  const seen = vi.fn();
  window.addEventListener("keydown", seen);
  keydown("u");
  expect(seen).not.toHaveBeenCalled();
  // A key with a modifier still reaches the app's keys.
  act(() => {
    list.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true, bubbles: true }));
  });
  window.removeEventListener("keydown", seen);
  expect(seen).toHaveBeenCalledTimes(1);
  expect(document.activeElement).toBe(input);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "merge");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(Array.from(sheet.querySelectorAll("h3")).map((h) => h.textContent)).toEqual([
    "Inbox",
    "Pull requests",
    "A pull request or group",
  ]);
  expect(
    Array.from(sheet.querySelectorAll("dd")).every((dd) => /merge/i.test(dd.textContent!)),
  ).toBe(true);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "zzz");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  expect(sheet.textContent).toContain("Nothing matches “zzz”.");
  // ↓ from the field returns to the list.
  input.focus();
  expect(keydown("ArrowDown").defaultPrevented).toBe(true);
  expect(document.activeElement).toBe(list);
});

it("lists the keys of where the sheet was opened first", async () => {
  await act(async () => root.render(<ShortcutsSheet current="pulls" close={() => {}} />));
  expect(Array.from(node.querySelectorAll("dialog h3")).map((h) => h.textContent)).toEqual([
    "Pull requests",
    "Anywhere",
    "Inbox",
    "A pull request or group",
    "Sessions",
    "Jobs",
    "Repositories",
    "Changes",
    "A change",
    "Settings",
    "Session panel",
    "A session or job transcript",
  ]);
});

it("reads the app-wide keys with the platform's command key", () => {
  const key = (patch: Partial<KeyboardEvent>) => ({
    key: "",
    code: "",
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    ...patch,
  });
  // The sidebar's pages in order, by the digit's place on the keyboard.
  expect(commandAction(key({ ctrlKey: true, key: "2", code: "Digit2" }), false)).toEqual({
    kind: "page",
    page: "sessions",
  });
  expect(commandAction(key({ ctrlKey: true, key: "&", code: "Digit1" }), false)).toEqual({
    kind: "page",
    page: "inbox",
  });
  expect(commandAction(key({ metaKey: true, key: "8", code: "Digit8" }), true)).toEqual({
    kind: "page",
    page: "settings",
  });
  expect(commandAction(key({ ctrlKey: true, key: "9", code: "Digit9" }), false)).toBeNull();
  expect(commandAction(key({ metaKey: true, key: "," }), true)).toEqual({
    kind: "page",
    page: "settings",
  });
  expect(commandAction(key({ ctrlKey: true, key: "k" }), false)).toEqual({ kind: "go-to" });
  expect(commandAction(key({ ctrlKey: true, key: "л", code: "KeyK" }), false)).toEqual({
    kind: "go-to",
  });
  expect(commandAction(key({ metaKey: true, key: "K" }), true)).toEqual({ kind: "go-to" });
  // Back and forward: ⌘[ and ⌘] on a Mac, Alt with the arrows elsewhere.
  expect(commandAction(key({ metaKey: true, key: "[" }), true)).toEqual({ kind: "back" });
  expect(commandAction(key({ metaKey: true, key: "]" }), true)).toEqual({ kind: "forward" });
  expect(commandAction(key({ altKey: true, key: "ArrowLeft" }), false)).toEqual({
    kind: "back",
  });
  expect(commandAction(key({ altKey: true, key: "ArrowRight" }), false)).toEqual({
    kind: "forward",
  });
  // The other platform's modifier, extra modifiers and bare keys are not the app's.
  expect(commandAction(key({ metaKey: true, key: "1", code: "Digit1" }), false)).toBeNull();
  expect(commandAction(key({ ctrlKey: true, key: "1", code: "Digit1" }), true)).toBeNull();
  expect(
    commandAction(key({ ctrlKey: true, shiftKey: true, key: "!", code: "Digit1" }), false),
  ).toBeNull();
  expect(commandAction(key({ metaKey: true, key: "[" }), false)).toBeNull();
  expect(commandAction(key({ key: "k" }), false)).toBeNull();
});

it("opens the sidebar's pages with the modifier chosen in Settings", () => {
  const key = (patch: Partial<KeyboardEvent>) => ({
    key: "",
    code: "",
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    ...patch,
  });
  const inbox = { kind: "page", page: "inbox" };
  // Option on a Mac types "¡", but the digit is read by its place.
  expect(commandAction(key({ altKey: true, key: "¡", code: "Digit1" }), true, "alt")).toEqual(
    inbox,
  );
  expect(commandAction(key({ metaKey: true, key: "1", code: "Digit1" }), true, "alt")).toBeNull();
  expect(commandAction(key({ ctrlKey: true, key: "1", code: "Digit1" }), true, "ctrl")).toEqual(
    inbox,
  );
  expect(commandAction(key({ altKey: true, key: "1", code: "Digit1" }), false, "alt")).toEqual(
    inbox,
  );
  // The other app-wide keys keep the command key, and Alt's arrows stay back and forward.
  expect(commandAction(key({ metaKey: true, key: "k" }), true, "alt")).toEqual({ kind: "go-to" });
  expect(commandAction(key({ altKey: true, key: "ArrowLeft" }), false, "alt")).toEqual({
    kind: "back",
  });
  expect(
    commandAction(key({ altKey: true, metaKey: true, key: "1", code: "Digit1" }), true, "alt"),
  ).toBeNull();
  // Meta is Command, offered only on a Mac; elsewhere a saved one is Ctrl.
  expect(pageModifier("", true)).toBe("meta");
  expect(pageModifier("", false)).toBe("ctrl");
  expect(pageModifier("meta", false)).toBe("ctrl");
  expect(commandAction(key({ ctrlKey: true, key: "1", code: "Digit1" }), false, "meta")).toEqual(
    inbox,
  );
  expect(pageKeyShortcut("pulls", "alt")).toBe("Alt+4");
});

const opened = vi.fn();
function List({ ids }: { ids: string[] }) {
  const rows = useRowFocus<HTMLUListElement>("list", ids);
  useShortcuts((event) => void listKeys(event, rows));
  return (
    <ul ref={rows.list}>
      {ids.map((id) => (
        <li key={id} data-row-id={id} data-focused={rows.focused === id || undefined}>
          <a href={`#${id}`} data-row-link="" onClick={() => opened(id)}>
            {id}
          </a>
        </li>
      ))}
    </ul>
  );
}

it("moves through a list's rows and opens the focused one", async () => {
  await act(async () => root.render(<List ids={["a", "b", "c"]} />));
  const focusedRow = () => node.querySelector<HTMLElement>("[data-focused]")?.dataset.rowId;
  await press("j");
  expect(focusedRow()).toBe("a");
  expect(document.activeElement?.textContent).toBe("a");
  await press("ArrowDown", {}, document.activeElement!);
  await press("j", {}, document.activeElement!);
  await press("j", {}, document.activeElement!);
  expect(focusedRow()).toBe("c");
  await press("k", {}, document.activeElement!);
  expect(focusedRow()).toBe("b");
  await press("g", {}, document.activeElement!);
  expect(focusedRow()).toBe("a");
  await press("G", { shiftKey: true }, document.activeElement!);
  expect(focusedRow()).toBe("c");
  await press("Home", {}, document.activeElement!);
  expect(focusedRow()).toBe("a");
  await press("End", {}, document.activeElement!);
  expect(focusedRow()).toBe("c");
  await press("k", {}, document.activeElement!);
  expect(focusedRow()).toBe("b");
  await press("o", {}, document.activeElement!);
  expect(opened).toHaveBeenCalledWith("b");
  // A row that leaves the list takes the focus with it.
  await act(async () => root.render(<List ids={["a", "c"]} />));
  expect(focusedRow()).toBeUndefined();
  await press("k");
  expect(focusedRow()).toBe("c");
  await press("Escape", {}, document.activeElement!);
  expect(focusedRow()).toBeUndefined();
  expect(document.activeElement).toBe(document.body);
});

it("leaves the focus in a field being typed in when the selected row is listed again", async () => {
  const draw = (ids: string[]) =>
    act(async () =>
      root.render(
        <>
          <input type="search" />
          <List ids={ids} />
        </>,
      ),
    );
  await draw(["a", "b"]);
  await press("j");
  expect(document.activeElement?.textContent).toBe("a");
  const field = node.querySelector("input")!;
  await act(async () => field.focus());
  await draw(["b"]);
  await draw(["a", "b"]);
  expect(document.activeElement).toBe(field);
  // The row is the selected one still, and the keys go on from it.
  expect(node.querySelector<HTMLElement>("[data-focused]")?.dataset.rowId).toBe("a");
  await act(async () => field.blur());
  await press("j");
  expect(document.activeElement?.textContent).toBe("b");
});

it("comes back to a list on the row it left from", async () => {
  const focusedRow = () => node.querySelector<HTMLElement>("[data-focused]")?.dataset.rowId;
  await act(async () => root.render(<List ids={["a", "b", "c"]} />));
  await press("j");
  await press("j", {}, document.activeElement!);
  expect(focusedRow()).toBe("b");
  // Opening the row draws its page in the list's place; back, the row is kept.
  await act(async () => root.render(<p>Page</p>));
  await act(async () => root.render(<List ids={["a", "b", "c"]} />));
  expect(focusedRow()).toBe("b");
  expect(document.activeElement?.textContent).toBe("b");
  // A row opened by the pointer is kept as well.
  await act(async () => node.querySelector<HTMLElement>('[data-row-id="c"] a')!.click());
  await act(async () => root.render(<p>Page</p>));
  await act(async () => root.render(<List ids={["a", "b", "c"]} />));
  expect(focusedRow()).toBe("c");
  // Escape gives the row up for good.
  await press("Escape", {}, document.activeElement!);
  await act(async () => root.render(<p>Page</p>));
  await act(async () => root.render(<List ids={["a", "b", "c"]} />));
  expect(focusedRow()).toBeUndefined();
});

it("moves within a list", () => {
  expect(moveFocus([], null, 1)).toBeNull();
  expect(moveFocus(["a", "b"], "gone", 1)).toBe("a");
  expect(moveFocus(["a", "b"], "b", 1)).toBe("b");
  expect(moveFocus(["a", "b"], "b", -1)).toBe("a");
  expect(moveFocus(["a", "b", "c"], "b", "first")).toBe("a");
  expect(moveFocus(["a", "b", "c"], null, "last")).toBe("c");
  expect(moveFocus([], null, "last")).toBeNull();
});

it("reads the refresh key with the platform's command key, leaving Shift to the browser", () => {
  const key = (patch: Partial<KeyboardEvent>) => ({
    key: "r",
    code: "KeyR",
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    ...patch,
  });
  const refresh = { kind: "refresh" };
  expect(commandAction(key({ ctrlKey: true }), false)).toEqual(refresh);
  expect(commandAction(key({ metaKey: true, key: "R" }), true)).toEqual(refresh);
  expect(commandAction(key({ metaKey: true }), false)).toBeNull();
  expect(commandAction(key({ ctrlKey: true }), true)).toBeNull();
  expect(commandAction(key({ ctrlKey: true, shiftKey: true }), false)).toBeNull();
  expect(commandAction(key({}), false)).toBeNull();
  // By its place on a layout without Latin letters, but Dvorak's P, where
  // QWERTY's R is, stays P.
  expect(commandAction(key({ ctrlKey: true, key: "к" }), false)).toEqual(refresh);
  expect(commandAction(key({ ctrlKey: true, key: "p" }), false)).toBeNull();
});

/** A page as the app holds one: its refresh, and ⌘R pressing it. */
function RefreshPage({
  scope = "page",
  fallback = () => Promise.resolve(),
  children,
}: {
  scope?: string;
  fallback?: (run: RefreshRun) => Promise<unknown>;
  children: ReactNode;
}) {
  const page = usePageRefresh(scope, fallback);
  useCommandKeys((action) => (action.kind === "refresh" ? page.press() : undefined));
  return <PageRefreshProvider value={page}>{children}</PageRefreshProvider>;
}

const pressRefreshKey = () => {
  const event = new KeyboardEvent("keydown", { key: "r", ctrlKey: true, cancelable: true });
  act(() => {
    window.dispatchEvent(event);
  });
  return event;
};

/** A refresh that settles only when told, with the presses it was given. */
function heldRefresh() {
  const runs: RefreshRun[] = [];
  const settles: (() => void)[] = [];
  const refresh = vi.fn(
    (run: RefreshRun) =>
      new Promise<void>((resolve) => {
        runs.push(run);
        settles.push(resolve);
      }),
  );
  return { refresh, runs, settle: (index = settles.length - 1) => settles[index]!() };
}

it("refreshes from its button and the refresh key, with the loader until it settles", async () => {
  const { refresh, runs, settle } = heldRefresh();
  await act(async () =>
    root.render(
      <RefreshPage>
        <RefreshButton refresh={refresh} />
      </RefreshPage>,
    ),
  );
  const button = node.querySelector<HTMLButtonElement>("button")!;
  expect(button.getAttribute("aria-keyshortcuts")).toBe("Control+R");
  expect(button.querySelector(".nine-dots")).toBeNull();
  // The key never reloads the app.
  expect(pressRefreshKey().defaultPrevented).toBe(true);
  await act(async () => {});
  expect(refresh).toHaveBeenCalledTimes(1);
  expect(runs[0]!.restart).toBe(false);
  expect(runs[0]!.current()).toBe(true);
  expect(button.getAttribute("aria-busy")).toBe("true");
  expect(button.querySelector(".nine-dots")).not.toBeNull();
  await act(async () => settle());
  expect(button.getAttribute("aria-busy")).toBeNull();
  expect(button.querySelector(".nine-dots")).toBeNull();
  expect(runs[0]!.current()).toBe(false);
  act(() => button.click());
  await act(async () => {});
  expect(refresh).toHaveBeenCalledTimes(2);
  await act(async () => settle());
  // A dialog keeps the key from refreshing under it, or reloading the app.
  const dialog = document.createElement("dialog");
  dialog.setAttribute("open", "");
  document.body.append(dialog);
  expect(pressRefreshKey().defaultPrevented).toBe(true);
  await act(async () => {});
  expect(refresh).toHaveBeenCalledTimes(2);
  dialog.remove();
});

it("starts a refresh under way again, dropping the one that may never answer", async () => {
  const { refresh, runs, settle } = heldRefresh();
  await act(async () =>
    root.render(
      <RefreshPage>
        <RefreshButton refresh={refresh} />
      </RefreshPage>,
    ),
  );
  const button = node.querySelector<HTMLButtonElement>("button")!;
  pressRefreshKey();
  await act(async () => {});
  pressRefreshKey();
  await act(async () => {});
  expect(refresh).toHaveBeenCalledTimes(2);
  expect(runs[0]!.signal.aborted).toBe(true);
  expect(runs[0]!.current()).toBe(false);
  expect(runs[1]!.restart).toBe(true);
  expect(runs[1]!.current()).toBe(true);
  // The dropped one settling late does not end the new one.
  await act(async () => settle(0));
  expect(button.getAttribute("aria-busy")).toBe("true");
  // The button starts it again as the key does.
  act(() => button.click());
  await act(async () => {});
  expect(refresh).toHaveBeenCalledTimes(3);
  expect(runs[1]!.signal.aborted).toBe(true);
  await act(async () => settle(2));
  expect(button.getAttribute("aria-busy")).toBeNull();
});

it("keeps a refresh under way when the page draws its button again", async () => {
  const { refresh, settle } = heldRefresh();
  const draw = (key: string) =>
    act(async () =>
      root.render(
        <RefreshPage>
          <RefreshButton key={key} refresh={refresh} />
        </RefreshPage>,
      ),
    );
  await draw("first");
  pressRefreshKey();
  await act(async () => {});
  await draw("second");
  const button = node.querySelector<HTMLButtonElement>("button")!;
  expect(button.getAttribute("aria-busy")).toBe("true");
  await act(async () => settle());
  expect(button.getAttribute("aria-busy")).toBeNull();
  expect(refresh).toHaveBeenCalledTimes(1);
});

it("shows the loader while the page reads by itself, and a press starts the read again", async () => {
  const { refresh, runs, settle } = heldRefresh();
  await act(async () =>
    root.render(
      <RefreshPage>
        <RefreshButton refresh={refresh} busy />
      </RefreshPage>,
    ),
  );
  const button = node.querySelector<HTMLButtonElement>("button")!;
  expect(button.querySelector(".nine-dots")).not.toBeNull();
  act(() => button.click());
  await act(async () => {});
  expect(refresh).toHaveBeenCalledTimes(1);
  expect(runs[0]!.restart).toBe(true);
  await act(async () => settle());
});

it("shows each page's refresh on its own page", async () => {
  const a = heldRefresh();
  const b = heldRefresh();
  const draw = (scope: "a" | "b") =>
    act(async () =>
      root.render(
        <RefreshPage scope={scope}>
          <RefreshButton key={scope} refresh={scope === "a" ? a.refresh : b.refresh} />
        </RefreshPage>,
      ),
    );
  const busy = () => node.querySelector("button")!.getAttribute("aria-busy");
  await draw("a");
  pressRefreshKey();
  await act(async () => {});
  await draw("b");
  expect(busy()).toBeNull();
  // A's refresh is not current while B shows, and B's does not end it.
  expect(a.runs[0]!.current()).toBe(false);
  pressRefreshKey();
  await act(async () => {});
  expect(a.runs[0]!.signal.aborted).toBe(false);
  expect(b.runs[0]!.restart).toBe(false);
  await act(async () => b.settle());
  await draw("a");
  expect(busy()).toBe("true");
  expect(a.runs[0]!.current()).toBe(true);
  await act(async () => a.settle());
  expect(busy()).toBeNull();
});

it("refreshes a page without a button with what the page registered, else the fallback", async () => {
  const fallback = heldRefresh();
  await act(async () => root.render(<RefreshPage fallback={fallback.refresh}>{null}</RefreshPage>));
  expect(pressRefreshKey().defaultPrevented).toBe(true);
  await act(async () => {});
  expect(fallback.refresh).toHaveBeenCalledTimes(1);
  await act(async () => fallback.settle());
  const own = heldRefresh();
  function Loading() {
    usePageRefreshAction(own.refresh);
    return <p>Loading…</p>;
  }
  await act(async () =>
    root.render(
      <RefreshPage fallback={fallback.refresh}>
        <Loading />
      </RefreshPage>,
    ),
  );
  pressRefreshKey();
  await act(async () => {});
  expect(own.refresh).toHaveBeenCalledTimes(1);
  expect(fallback.refresh).toHaveBeenCalledTimes(1);
  await act(async () => own.settle());
});

it("settles a reread with its own read, or when the page goes", async () => {
  let reread: ReturnType<typeof useReread> | undefined;
  function Page() {
    reread = useReread();
    return null;
  }
  await act(async () => root.render(<Page />));
  const done = vi.fn();
  let pending!: Promise<void>;
  act(() => {
    pending = reread!.again().then(done);
  });
  // A read made before the refresh does not end it.
  await act(async () => reread!.settled(0));
  expect(done).not.toHaveBeenCalled();
  await act(async () => reread!.settled(reread!.count));
  expect(done).toHaveBeenCalledTimes(1);
  act(() => {
    pending = reread!.again().then(done);
  });
  await act(async () => root.render(null));
  await pending;
  expect(done).toHaveBeenCalledTimes(2);
});

it("draws a place's key bar from the sheet's table, keys sharing a name together", async () => {
  const bar = async (place: Parameters<typeof KeyBar>[0]["place"]) => {
    await act(async () => root.render(<KeyBar place={place} />));
    return [...node.querySelectorAll(".key-bar > span")].map((item) => item.textContent);
  };
  const command = MAC ? "⌘" : "Ctrl+";
  expect(await bar("jobs")).toEqual(["jk move", "↵ open", "t transcript", `${command}. actions`]);
  // The Inbox's bar is what its foot always said; Settings has no row menu.
  expect(await bar("inbox")).toEqual([
    "jk move",
    "↵ act",
    "m merge",
    "f fix",
    "v review",
    "s snooze",
    "e archive",
    "u undo",
    "S sort",
  ]);
  expect(await bar("settings")).not.toContain(`${command}. actions`);
  // It shows only while Alt is held, and is for the eye alone.
  expect(node.querySelector(".key-bar")!.classList.contains("key-hint")).toBe(true);
  expect(node.querySelector(".key-bar")!.getAttribute("aria-hidden")).toBe("true");
});

it("moves a review page by block with j and k, by section with Shift or the side arrows", () => {
  const step = (label: string) => ({ label, go: () => {} });
  const steps = {
    previous: step("previous section"),
    next: step("next section"),
    item: { previous: step("previous item"), next: step("next item") },
  };
  const press = (key: string, shiftKey = false) =>
    reviewKeyStep(new KeyboardEvent("keydown", { key, shiftKey }), steps)?.label ?? null;
  expect(press("j")).toBe("next item");
  expect(press("ArrowDown")).toBe("next item");
  expect(press("k")).toBe("previous item");
  expect(press("ArrowUp")).toBe("previous item");
  expect(press("J", true)).toBe("next section");
  expect(press("ArrowDown", true)).toBe("next section");
  expect(press("K", true)).toBe("previous section");
  expect(press("ArrowUp", true)).toBe("previous section");
  expect(press("ArrowRight")).toBe("next section");
  expect(press("ArrowLeft")).toBe("previous section");
  // h and l no longer move between sections.
  expect(press("l")).toBeNull();
  expect(press("h")).toBeNull();
  // The rail's own order wins where the viewer gives one.
  const rail = { ...steps, rail: { previous: step("previous row"), next: step("next row") } };
  expect(
    reviewKeyStep(new KeyboardEvent("keydown", { key: "J", shiftKey: true }), rail)?.label,
  ).toBe("next row");
  expect(reviewKeyStep(new KeyboardEvent("keydown", { key: "j" }), null)).toBeNull();
});
