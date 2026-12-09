/* oxlint-disable unicorn/no-thenable -- a decision tile row has a field named then */
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { UrlStateProvider } from "@baum/viewer/navigation";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SAMPLES } from "../../gallery/samples";
import { tileData } from "./document";
import { review1303 } from "./fixture-1303";
import { reviewOf, type ViewTile } from "./model";
import { DecisionDiagram, GraphDiagram, NATIVE, PathDiagram, skipLevels } from "./native-tiles";
import { ViewTileCard } from "./view-tile";
import type { TileContext } from "../tiles/types";

declare global {
  var IS_REACT_ACT_ENVIRONMENT: boolean;
}

let root: Root | null = null;

beforeAll(() => {
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  window.matchMedia ??= (query: string) =>
    ({
      matches: false,
      media: query,
      addEventListener() {},
      removeEventListener() {},
    }) as unknown as MediaQueryList;
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  document.body.replaceChildren();
  vi.restoreAllMocks();
});

async function render(node: ReactNode) {
  const container = window.document.createElement("div");
  window.document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(node));
  return container;
}

/** The width the tile is laid out in: jsdom lays nothing out. */
const widthOf = (pixels: number) =>
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(pixels);

const sample = (id: string) => SAMPLES.find((each) => each.id === id)!.data as never;
const click = (element: Element) => act(async () => (element as HTMLElement).click());

describe("a path", () => {
  it("draws its steps on a line, each exit under the step it leaves after", async () => {
    widthOf(900);
    const container = await render(<PathDiagram data={sample("dg_path_import")} />);
    const steps = [...container.querySelectorAll<HTMLElement>("[data-step]")];
    expect(steps.map((step) => step.textContent)).toEqual([
      "Check the arrival",
      "Look up the global ID",
      "Compare with the latest",
      "NewRewrite the document",
      "Save with its origin",
    ]);
    const exits = (at: number) =>
      [...container.querySelectorAll<HTMLElement>(`[data-exits="${at}"] [data-exit]`)].map(
        (each) => each.textContent,
      );
    expect(exits(1)).toEqual(["Invalid inputerror, nothing written"]);
    expect(exits(2)).toEqual([
      "Held by this pull requestreturns its existing number",
      "Held by anotherrefused with an error",
    ]);
    expect(exits(3)).toEqual(["Older or equalrefused, the local latest stays"]);
    expect(exits(4)).toEqual([]);
    // A failure is critical, a neutral exit is not.
    const labels = container.querySelectorAll<HTMLElement>("[data-exit] > span > span:first-child");
    expect(labels[0]!.className).toContain("text-status-critical");
    expect(labels[1]!.className).not.toContain("text-status-critical");
    // The band is a stretch of the line with its label under it.
    expect(container.querySelector("[data-band]")).not.toBeNull();
    expect(container.querySelector("[data-band-label]")?.textContent).toBe("one writer lock");
    // Not the narrow list.
    expect(container.querySelector("ol")).toBeNull();
  });

  it("draws a skip under the line from one step to where it rejoins", async () => {
    widthOf(900);
    const container = await render(<PathDiagram data={sample("dg_path_archive")} />);
    const skip = container.querySelector<HTMLElement>('[data-skip="4:6"]')!;
    expect(skip.textContent).toContain("Not baum's to remove");
    expect(skip.textContent).toContain("own or shared worktree: only hidden");
    const bracket = skip.querySelector<HTMLElement>("[data-skip-bracket]")!;
    expect(bracket.style.gridColumn).toBe("4 / 7");
    expect(container.querySelector('[data-exits="3"]')?.textContent).toContain("Work at stake");
  });

  it("puts a skip's label under the exits it passes, its legs clear of their text", async () => {
    widthOf(900);
    const container = await render(<PathDiagram data={sample("dg_path_skip_over_exits")} />);
    const skip = container.querySelector<HTMLElement>('[data-skip="2:4"]')!;
    const [bracket, label] = [...skip.children] as HTMLElement[];
    // The bracket runs down through the exits' row; the label is in the row
    // under it, never beside an exit.
    expect(bracket!.style.gridRow).toBe("4 / 5");
    expect(label!.style.gridRow).toBe("5");
    expect(label!.textContent).toBe("JSON outputkeeps blank and tool turns");
    for (const exits of container.querySelectorAll<HTMLElement>("[data-exits]"))
      expect(exits.style.gridRow).toBe("4");
    // The exits after the step it leaves make room for its leg.
    expect(container.querySelector<HTMLElement>('[data-exits="2"]')!.style.paddingRight).toBe(
      "24px",
    );
    expect(container.querySelector<HTMLElement>('[data-exits="3"]')!.style.paddingRight).toBe("");
  });

  it("puts skips that share a step one under the other", () => {
    expect(
      skipLevels([
        { from: 1, to: 3 },
        { from: 4, to: 6 },
      ]),
    ).toEqual([0, 0]);
    expect(
      skipLevels([
        { from: 1, to: 3 },
        { from: 3, to: 5 },
      ]),
    ).toEqual([0, 1]);
    expect(
      skipLevels([
        { from: 2, to: 5 },
        { from: 3, to: 4 },
      ]),
    ).toEqual([0, 1]);
  });

  it("opens a step's detail under the path when it is clicked", async () => {
    widthOf(900);
    const container = await render(<PathDiagram data={sample("dg_path_import")} />);
    const buttons = container.querySelectorAll("button");
    expect(buttons).toHaveLength(1);
    const detail = container.querySelector("[data-flow-more]")!;
    expect(detail.querySelector("[aria-hidden='true']:not(p)")).not.toBeNull();
    expect(buttons[0]!.getAttribute("aria-pressed")).toBe("false");
    await click(buttons[0]!);
    expect(buttons[0]!.getAttribute("aria-pressed")).toBe("true");
    const shown = [...detail.children].filter((each) => !each.hasAttribute("aria-hidden"));
    expect(shown).toHaveLength(1);
    expect(shown[0]!.textContent).toContain("rewritten with its origin");
  });

  it("is a numbered list in a narrow tile, the exits under their step", async () => {
    widthOf(320);
    const container = await render(<PathDiagram data={sample("dg_path_import")} />);
    const lists = container.querySelectorAll("ol");
    // The outer list and the band's own.
    expect(lists).toHaveLength(2);
    const rows = [...container.querySelectorAll<HTMLElement>("li[data-step]")];
    expect(rows).toHaveLength(5);
    expect(rows[0]!.textContent).toBe("1Check the arrivalInvalid inputerror, nothing written");
    expect(rows[1]!.textContent).toContain("Held by another");
    expect(rows[4]!.textContent).not.toContain("Held");
    // The band is a block round steps 2 to 5.
    const band = container.querySelector<HTMLElement>("li[data-band]")!;
    expect(band.textContent).toContain("one writer lock");
    expect(band.querySelectorAll("li[data-step]")).toHaveLength(4);
    // A skip is listed under the step it leaves after.
    const archive = await render(<PathDiagram data={sample("dg_path_archive")} />);
    expect(archive.querySelector('li[data-step="4"]')?.textContent).toContain("Skips to step 6");
  });

  it("marks a new step", async () => {
    widthOf(900);
    const container = await render(<PathDiagram data={sample("dg_path_archive")} />);
    expect(container.querySelectorAll("[data-step]")).toHaveLength(6);
    expect(container.textContent?.match(/New/g)).toHaveLength(2);
  });
});

describe("a graph", () => {
  it("draws its boxes and labels its arrows", async () => {
    widthOf(900);
    const container = await render(<GraphDiagram data={sample("dg_graph_lifecycle")} />);
    expect(container.querySelector("[data-graph]")?.getAttribute("data-graph")).toBe("across");
    expect([...container.querySelectorAll("[data-node]")].map((each) => each.textContent)).toEqual([
      "Stoppedproblem on the session",
      "Made againone new record sent",
      "Clearedproblem and failed row cleared",
      "Stop endsusual retry wait applies",
    ]);
    const text = container.querySelector("svg")!.textContent;
    for (const label of [
      "after 22 to 26 h",
      "accepted",
      "other refusal",
      "refused as not_owner again",
    ])
      expect(text).toContain(label.split(" ").slice(0, 2).join(" "));
    // The edge that points back is drawn round the outside.
    expect(container.querySelectorAll("[data-back]")).toHaveLength(1);
    expect(container.querySelector('[data-edge="1:0"]')?.getAttribute("data-back")).toBe("true");
  });

  it("goes top to bottom in a narrow tile", async () => {
    widthOf(300);
    const container = await render(<GraphDiagram data={sample("dg_graph_jobs")} />);
    expect(container.querySelector("[data-graph]")?.getAttribute("data-graph")).toBe("down");
    const picture = container.querySelector<HTMLElement>("[data-graph]")!;
    // Every box is in the picture.
    for (const node of container.querySelectorAll<HTMLElement>("[data-node]")) {
      expect(
        Number.parseFloat(node.style.left) + Number.parseFloat(node.style.width),
      ).toBeLessThanOrEqual(Number.parseFloat(picture.style.width));
      expect(
        Number.parseFloat(node.style.top) + Number.parseFloat(node.style.height),
      ).toBeLessThanOrEqual(Number.parseFloat(picture.style.height));
    }
  });

  it("draws a dashed edge dashed and says the arrows in words", async () => {
    widthOf(900);
    const container = await render(<GraphDiagram data={sample("dg_graph_jobs")} />);
    const dashed = container.querySelector('[data-edge="0:7"] path');
    expect(dashed?.getAttribute("stroke-dasharray")).toBeTruthy();
    expect(
      container.querySelector('[data-edge="0:1"] path')?.getAttribute("stroke-dasharray"),
    ).toBeNull();
    expect(container.querySelector("ul.sr-only")?.textContent).toContain(
      "Change detection to Checks job: in parallel",
    );
    expect(container.querySelectorAll("[data-node]")).toHaveLength(8);
  });
});

describe("a decision", () => {
  it("lists its rows in order under the subject, with what they pick", async () => {
    const container = await render(<DecisionDiagram data={sample("dg_decision_chip")} />);
    expect([...container.querySelectorAll("th")].map((each) => each.textContent)).toEqual([
      "Checked",
      "When a chip is clicked and…",
      "then",
    ]);
    const rows = [...container.querySelectorAll("tbody tr")];
    expect(rows).toHaveLength(4);
    expect(rows[0]!.textContent).toBe(
      "1it names a directorydirectories never open in the appOpens on GitHubas before",
    );
    expect(rows[3]!.textContent).toContain("otherwise");
    // New outcomes carry the New mark, the unchanged ones don't.
    expect(rows[2]!.textContent).toContain("New");
    expect(rows[0]!.textContent).not.toContain("New");
    expect(rows[3]!.textContent).toContain("New");
  });

  it("heads the condition column When without a subject, and colours the outcome", async () => {
    const container = await render(
      <DecisionDiagram
        data={{
          source: [],
          rows: [
            { when: "A", then: "Refused", tone: "bad" },
            { when: "otherwise", then: "Allowed", tone: "good" },
          ],
        }}
      />,
    );
    expect(container.querySelectorAll("th")[1]!.textContent).toBe("When");
    const cells = container.querySelectorAll("tbody tr td:last-child span span");
    expect(cells[0]!.className).toContain("text-status-critical");
    expect(cells[1]!.className).toContain("text-status-positive");
  });
});

describe("the new types' data", () => {
  it("is checked by the page", () => {
    const check = (type: string, data: unknown) => NATIVE[type]!.valid(data);
    for (const each of SAMPLES.filter((one) => ["path", "graph", "decision"].includes(one.type)))
      expect(check(each.type, each.data), each.id).toBe(each.expect === "valid");
    const steps = [{ title: "A" }, { title: "B" }, { title: "C" }];
    expect(check("path", { steps })).toBe(true);
    expect(check("path", { steps: [{ title: "A" }] })).toBe(false);
    expect(check("path", { steps, exits: [{ after: 0, label: "x", outcome: "y" }] })).toBe(false);
    expect(check("path", { steps, exits: [{ after: 4, label: "x", outcome: "y" }] })).toBe(false);
    expect(check("path", { steps, skips: [{ from: 1, to: 4, label: "x" }] })).toBe(false);
    expect(check("path", { steps, skips: [{ from: 2, to: 1, label: "x" }] })).toBe(false);
    expect(check("path", { steps, skips: [{ from: 1, to: 3, label: "x" }] })).toBe(true);
    expect(check("path", { steps, band: { from: 2, to: 4, label: "x" } })).toBe(false);
    expect(check("path", { steps, band: { from: 3, to: 2, label: "x" } })).toBe(false);
    expect(check("path", { steps, band: { from: 1, to: 3, label: "x" } })).toBe(true);
    const nodes = [{ title: "A" }, { title: "B" }];
    expect(check("graph", { nodes, edges: [{ from: 0, to: 1 }] })).toBe(true);
    expect(check("graph", { nodes, edges: [] })).toBe(false);
    expect(check("graph", { nodes, edges: [{ from: 0, to: 2 }] })).toBe(false);
    expect(check("graph", { nodes, edges: [{ from: -1, to: 1 }] })).toBe(false);
    expect(check("graph", { nodes, edges: [{ from: 1, to: 1 }] })).toBe(false);
    expect(check("graph", { nodes, edges: [{ from: 0, to: 1, dashed: "yes" }] })).toBe(false);
    expect(
      check("decision", {
        rows: [
          { when: "a", then: "b" },
          { when: "c", then: "d" },
        ],
      }),
    ).toBe(true);
    expect(check("decision", { rows: [{ when: "a", then: "b" }] })).toBe(false);
    expect(check("decision", { rows: [{ when: "a" }, { when: "c", then: "d" }] })).toBe(false);
  });

  it("are native: caption and citations come from the tile, and a bad one degrades like a flow", async () => {
    const data = tileData("path", { steps: [{ title: "A" }, { title: "B" }] }, "A caption", [], []);
    expect(data).toMatchObject({ caption: "A caption", source: [] });
    const chrome = review1303();
    const base = reviewOf(chrome).tiles[0]!;
    const ctx = { review: chrome } as unknown as TileContext;
    const card = (tile: ViewTile) =>
      render(
        <UrlStateProvider value={{ search: new URLSearchParams(), update: () => {} }}>
          <ViewTileCard tile={tile} review={chrome} ctx={ctx} />
        </UrlStateProvider>,
      );
    const bad = await card({
      ...base,
      type: "graph",
      state: "ready",
      data: { source: [], nodes: [{ title: "A" }], edges: [] },
    });
    expect(bad.textContent).toContain("This tile's content couldn't be read.");
    act(() => root?.unmount());
    root = null;
    const good = await card({
      ...base,
      type: "decision",
      state: "ready",
      data: sample("dg_decision_chip"),
    });
    expect(good.textContent).toContain("it names a directory");
    expect(good.textContent).not.toContain("can't show this kind of tile");
  });
});
