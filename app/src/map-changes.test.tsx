import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useContextMenu } from "./context-menu";
import { type AreaChange, type AreaEdits, MapChanges } from "./feature-areas";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
const read = vi.hoisted(() => vi.fn());
vi.mock("./api", async () => ({
  ...(await vi.importActual<typeof import("./api")>("./api")),
  request: read,
}));
let node: HTMLDivElement;
let root: Root;
beforeEach(() => {
  read.mockReset();
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
});

const edits = {
  reload: () => {},
  restore: () => {},
  restoreError: () => "",
  pending: false,
  notice: null,
} as unknown as AreaEdits;
function Harness({ revision }: { revision: number }) {
  const menu = useContextMenu();
  return (
    <MapChanges
      repository="acme/demo"
      view={null}
      revision={revision}
      link={() => ({ href: "#", onClick: () => {} })}
      pullRequestHref={(number) => `#${number}`}
      edits={edits}
      menu={menu}
    />
  );
}
const page = (prefix: string, from: number, count: number): { changes: AreaChange[] } => ({
  changes: Array.from({ length: count }, (_, index) => ({
    id: `${prefix}${from + index}`,
    at: "2026-12-01T00:00:00Z",
    kind: "create",
    actor: "model",
    reason: `Record ${prefix}${from + index}`,
    detail: null,
  })),
});
const entries = () => [...node.querySelectorAll("li[data-change-kind]")];
const button = (name: string) =>
  [...node.querySelectorAll("button")].find((each) => each.textContent === name);

it("drops a later page read for the list a log change read again", async () => {
  let late: (value: unknown) => void = () => {};
  read.mockImplementation((path: string) => {
    const before = new URLSearchParams(path.split("?")[1]).get("before");
    if (before === "old100")
      return new Promise((resolve) => {
        late = resolve;
      });
    return Promise.resolve(
      read.mock.calls.length === 1 ? page("old", 1, 100) : page("new", 1, 100),
    );
  });
  await act(async () => root.render(<Harness revision={0} />));
  expect(entries()).toHaveLength(100);
  await act(async () => button("Show 100 more")!.click());
  expect(button("Loading…")).toBeDefined();
  // The log changed: the first page is read again before the later one comes.
  await act(async () => root.render(<Harness revision={1} />));
  await act(async () => late(page("old", 101, 100)));
  expect(entries()).toHaveLength(100);
  expect(node.textContent).not.toContain("Record old");
  expect(button("Show 100 more")).toBeDefined();
});

it("drops a later page asked for while the list is read again", async () => {
  let first: (value: unknown) => void = () => {};
  let late: (value: unknown) => void = () => {};
  read.mockImplementation((path: string) => {
    const before = new URLSearchParams(path.split("?")[1]).get("before");
    if (before === "old100")
      return new Promise((resolve) => {
        late = resolve;
      });
    if (read.mock.calls.length === 1) return Promise.resolve(page("old", 1, 100));
    return new Promise((resolve) => {
      first = resolve;
    });
  });
  await act(async () => root.render(<Harness revision={0} />));
  // The log changed: while the first page is read again, Show more is asked.
  await act(async () => root.render(<Harness revision={1} />));
  await act(async () => button("Show 100 more")!.click());
  await act(async () =>
    first({ changes: [...page("new", 1, 3).changes, ...page("old", 1, 97).changes] }),
  );
  await act(async () => late(page("old", 101, 100)));
  expect(entries()).toHaveLength(100);
  expect(node.textContent).not.toContain("Record old101");
  expect(button("Show 100 more")).toBeDefined();
});
