import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DRAW_ALL_UP_TO, RepositoryFileView } from "./repository-file";

const read = vi.hoisted(() => vi.fn());
vi.mock("./api", async () => ({
  ...(await vi.importActual<typeof import("./api")>("./api")),
  request: read,
}));

let node: HTMLDivElement;
let root: Root;
const scrolledTo: number[] = [];
/** A drawn line's height here: not the view's first guess, so the tests see
 *  it measured. */
const ROW = 20.5;

beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  read.mockReset();
  scrolledTo.length = 0;
  // jsdom lays nothing out: the code box is a 600 px view of content taller
  // than any file here, and a line is one row tall.
  vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(600);
  vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(800);
  vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(1e7);
  const rect = Element.prototype.getBoundingClientRect;
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    return this.classList.contains("local-file-line")
      ? new DOMRect(0, 0, 800, ROW)
      : rect.call(this);
  });
  // jsdom has no element scrolling; keep where the code is asked to go.
  Element.prototype.scrollTo = function (options?: ScrollToOptions | number) {
    if (typeof options === "object" && options.top !== undefined) scrolledTo.push(options.top);
  } as Element["scrollTo"];
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
});

afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  delete (Element.prototype as Partial<Element>).scrollTo;
  vi.restoreAllMocks();
});

/** A file of `count` lines, `line N` each, with `func Target()` on `at`. */
function file(count: number, at?: number) {
  return Array.from({ length: count }, (_, n) =>
    n + 1 === at ? "func Target() {}" : `\tline ${n + 1}`,
  ).join("\n");
}

async function open(content: string, symbol: string | null = null) {
  read.mockResolvedValue({ path: "big.txt", content, truncated: false });
  await act(async () =>
    root.render(
      <RepositoryFileView reference={{ path: "big.txt", symbol }} source="api/file?pr=7" fill />,
    ),
  );
  // The list measures its view after it mounts, then draws its rows.
  await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
  return node.querySelector<HTMLElement>('[role="region"]')!;
}

const numbers = (region: HTMLElement) =>
  [...region.querySelectorAll(".local-file-number")].map((cell) => Number(cell.textContent));

describe("RepositoryFileView", () => {
  it("draws every line of a file up to the limit", async () => {
    const region = await open(file(DRAW_ALL_UP_TO));
    expect(region.querySelectorAll(".local-file-line")).toHaveLength(DRAW_ALL_UP_TO);
    expect(region.querySelector(".local-file-lines")).toBeNull();
  });

  it("draws only the first lines of a longer file, in a list as tall and wide as all of them", async () => {
    const region = await open(file(5_000));
    const drawn = numbers(region);
    expect(drawn[0]).toBe(1);
    expect(drawn.length).toBeGreaterThan(0);
    expect(drawn.length).toBeLessThan(200);
    const list = region.querySelector<HTMLElement>(".local-file-lines")!;
    expect(list.style.height).toBe(`${5_000 * ROW}px`);
    // `\tline 5000`: one tab (8 columns) and nine characters.
    expect(list.style.minWidth).toBe(
      "calc(var(--local-file-gutter) + 17ch + var(--local-file-end))",
    );
  });

  it("scrolls a longer file to its symbol's line", async () => {
    await open(file(5_000, 4_000), "Target");
    // Line 4,000 is index 3,999, its top 3,999 rows down; centred in
    // the 600 px view.
    expect(scrolledTo.at(-1)).toBe(3_999 * ROW + ROW / 2 - 300);
  });
});
