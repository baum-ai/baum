/* oxlint-disable unicorn/no-thenable -- a decision tile row has a field named then */
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { UrlStateProvider } from "@baum/viewer/navigation";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SAMPLES } from "../../gallery/samples";
import { tileData } from "./document";
import { review1303 } from "./fixture-1303";
import { reviewOf, type ViewTile } from "./model";
import { nativeType } from "./native-tiles";
import { Text } from "./visuals/common";
import { Path } from "./visuals/path";
import { Decision } from "./visuals/decision";
import { Network } from "./visuals/network";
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

const control = (node: ParentNode, text: string) =>
  [...node.querySelectorAll("button")].find((button) => button.textContent?.includes(text))!;

it("wraps long identifiers without changing their text or losing inline formatting", async () => {
  const name = "checkpoints.open_buffer_name ReadOnlySnapshot";
  const container = await render(
    <>
      <Text>{name}</Text>
      <Text>{"Keep **this_very_long_name**"}</Text>
    </>,
  );
  expect(container.querySelector("wbr")).not.toBeNull();
  expect(container.textContent).toContain(name);
  expect(container.querySelector("strong")?.textContent).toBe("this_very_long_name");
});

describe("a path", () => {
  it("links every exit to its own numbered step and names the covered range", async () => {
    widthOf(900);
    const container = await render(<Path data={sample("dg_path_import")} />);
    expect([...container.querySelectorAll(".route-title")].map((node) => node.textContent)).toEqual(
      [
        "Check the arrival",
        "Look up the global ID",
        "Compare with the latest",
        "Rewrite the document",
        "Save with its origin",
      ],
    );
    expect(
      [...container.querySelectorAll<HTMLElement>("[data-from]")].map((node) => node.dataset.from),
    ).toEqual(["1", "2", "2", "3"]);
    const exits = [...container.querySelectorAll(".route-result")];
    expect(exits[0]?.textContent).toContain("error, nothing written");
    expect(exits[0]?.getAttribute("data-tone")).toBe("bad");
    expect(exits[1]?.textContent).toContain("returns its existing number");
    expect(exits[1]?.hasAttribute("data-tone")).toBe(false);
    expect(exits[2]?.textContent).toContain("refused with an error");
    expect(exits[3]?.textContent).toContain("refused, the local latest stays");
    const zone = container.querySelector<HTMLElement>(".route-zone>span");
    expect(zone?.style.gridColumn).toBe("2 / 6");
    expect(zone?.textContent).toBe("one writer lock");
    expect(container.querySelector('[data-step="4"] .viz-mark')?.textContent).toBe("New");
  });

  it("shows the reason and the destination when a path skips a step", async () => {
    widthOf(900);
    const container = await render(<Path data={sample("dg_path_archive")} />);
    expect(container.querySelectorAll("[data-step]")).toHaveLength(6);
    expect(container.querySelectorAll('[data-step][data-tone="new"]')).toHaveLength(2);
    const skip = container.querySelector('[data-from="4"]');
    expect(skip?.textContent).toContain("Not baum's to remove");
    expect(skip?.textContent).toContain("own or shared worktree: only hidden");
    expect(skip?.textContent).toContain("Rejoin at 06 · Hide from the list");
    expect(container.querySelector('[data-from="3"]')?.textContent).toContain("Work at stake");
  });

  it("preserves the exit and skip from the same step, in a stable order", async () => {
    widthOf(900);
    const container = await render(<Path data={sample("dg_path_skip_over_exits")} />);
    const cases = container.querySelectorAll('[data-from="2"]');
    expect(cases[0]?.textContent).toContain("Role not asked for");
    expect(cases[1]?.textContent).toContain("JSON output");
    expect(cases[1]?.textContent).toContain("Rejoin at 04 · Counted as matching");
    expect(cases[1]?.textContent).toContain("keeps blank and tool turns");
  });

  it("discloses a step's note individually or all at once", async () => {
    widthOf(900);
    const container = await render(<Path data={sample("dg_path_import")} />);
    const step = control(container, "Rewrite the document");
    expect(step.getAttribute("aria-expanded")).toBe("false");
    expect(container.textContent).not.toContain("rewritten with its origin");
    await click(step);
    expect(step.getAttribute("aria-expanded")).toBe("true");
    expect(container.textContent).toContain("rewritten with its origin");
    await click(control(container, "All details"));
    expect(container.textContent?.match(/rewritten with its origin/g)).toHaveLength(1);
    await click(control(container, "Collapse details"));
    expect(container.textContent).not.toContain("rewritten with its origin");
  });

  it("retains the band, number and matching outcomes in a narrow pane", async () => {
    widthOf(320);
    const container = await render(<Path data={sample("dg_path_import")} />);
    expect(container.querySelectorAll("[data-station]")).toHaveLength(5);
    expect(container.querySelectorAll("[data-in-band]")).toHaveLength(4);
    expect(container.querySelector("[data-in-band]")?.textContent).toContain("one writer lock");
    expect(container.querySelectorAll('[data-diversion="2"]')).toHaveLength(2);
    expect(container.querySelector('[data-diversion="2"]')?.textContent).toContain(
      "Held by this pull request",
    );
    await click(control(container, "Rewrite the document"));
    expect(container.textContent).toContain("rewritten with its origin");
  });
});

describe("a graph", () => {
  it("labels the arrows including a cycle, then follows a link in the inspector", async () => {
    widthOf(900);
    const container = await render(<Network data={sample("dg_graph_lifecycle")} />);
    expect(container.querySelectorAll("[data-node]")).toHaveLength(4);
    const labels = [...container.querySelectorAll("[data-graph] .net-label")].map(
      (each) => each.textContent,
    );
    expect(labels).toEqual(
      expect.arrayContaining([
        "after 22 to 26 h",
        "accepted",
        "other refusal",
        "refused as not_owner again",
      ]),
    );
    expect(container.querySelectorAll("[data-back]")).toHaveLength(1);
    expect(container.querySelector('[data-edge="1:0"]')?.getAttribute("data-back")).toBe("true");
    await click(container.querySelector('[data-node="0"]')!);
    expect(container.querySelector(".net-inspector")?.textContent).toContain(
      "problem on the session",
    );
    await click(control(container.querySelector(".net-inspector")!, "Made again"));
    expect(container.querySelector(".net-inspector")?.textContent).toContain("one new record sent");
    expect(container.querySelector('[data-node="1"]')?.getAttribute("aria-pressed")).toBe("true");
    expect(document.activeElement).toBe(container.querySelector('[data-node="1"]'));
  });

  it("offers every node, note and outgoing edge when the picture would not fit", async () => {
    widthOf(300);
    const container = await render(<Network data={sample("dg_graph_jobs")} />);
    expect(container.querySelectorAll(".net-list-item")).toHaveLength(8);
    expect(container.querySelector(".net-list")?.textContent).toContain("in parallel");
    await click(control(container, "Show diagram"));
    const picture = container.querySelector<HTMLElement>("[data-graph]")!;
    expect(picture.dataset.graph).toBe("down");
    for (const node of container.querySelectorAll<HTMLElement>("[data-node]")) {
      expect(
        Number.parseFloat(node.style.left) + Number.parseFloat(node.style.width),
      ).toBeLessThanOrEqual(Number.parseFloat(picture.style.width));
      expect(
        Number.parseFloat(node.style.top) + Number.parseFloat(node.style.height),
      ).toBeLessThanOrEqual(Number.parseFloat(picture.style.height));
    }
    await click(control(container, "All details"));
    expect(container.querySelectorAll(".net-list-item")).toHaveLength(8);
  });

  it("draws a dashed edge dashed and says the arrows in words", async () => {
    widthOf(1400);
    const container = await render(<Network data={sample("dg_graph_jobs")} />);
    expect(
      container.querySelector('[data-edge="0:7"] path')?.getAttribute("stroke-dasharray"),
    ).toBeTruthy();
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
  it("shows the full order, subject, annotations and outcomes by default", async () => {
    const container = await render(<Decision data={sample("dg_decision_chip")} />);
    expect(container.textContent).toContain("When a chip is clicked and…");
    const rows = container.querySelectorAll("ol>li");
    expect(rows).toHaveLength(4);
    expect(rows[0]?.textContent).toContain("directories never open in the app");
    expect(rows[0]?.textContent).toContain("Opens on GitHub");
    expect(rows[0]?.textContent).toContain("as before");
    expect(rows[0]?.textContent).not.toContain("New");
    expect(rows[2]?.textContent).toContain("New");
    expect(rows[3]?.textContent).toContain("otherwise");
  });

  it("accepts the first yes, backs up and reaches the explicit fallback", async () => {
    const container = await render(<Decision data={sample("dg_decision_chip")} />);
    const press = (name: string) => click(control(container, name));
    await press("Step through");
    expect(container.textContent).not.toContain("Opens on GitHub");
    await press("No, continue");
    await press("Yes, matches");
    expect(container.textContent).toContain("Code tab or dialog");
    expect(container.textContent).not.toContain("File dialog opens");
    await press("Back");
    await press("No, continue");
    await press("No, continue");
    expect(container.textContent).toContain("Column shows the file");
    await press("Start over");
    expect(container.textContent).toContain("it names a directory");
    await press("All conditions");
    expect(container.querySelectorAll("ol>li")).toHaveLength(4);
  });

  it("lets the reader revisit an earlier answer without repeating the whole decision", async () => {
    const container = await render(<Decision data={sample("dg_decision_chip")} />);
    const press = (name: string) => click(control(container, name));
    await press("Step through");
    await press("No, continue");
    await press("No, continue");
    await press("Yes, matches");
    const trail = () => container.querySelectorAll<HTMLButtonElement>(".walk-trail button");
    expect(trail()).toHaveLength(2);
    expect(trail()[0]?.textContent).toContain("it names a directory");
    await click(trail()[0]!);
    expect(trail()).toHaveLength(0);
    expect(container.querySelector(".rule-answer")).toBeNull();
    expect(document.activeElement).toBe(control(container, "Yes, matches"));
    await press("Yes, matches");
    expect(container.querySelector(".rule-answer")?.textContent).toContain("Opens on GitHub");
    expect(container.textContent).not.toContain("File dialog opens");
  });

  it("shares only identical adjacent outcomes and still tests each condition", async () => {
    const container = await render(
      <Decision
        data={{
          source: [],
          rows: [
            { when: "A", then: "Refused", tone: "bad" },
            { when: "B", then: "Refused", tone: "bad" },
            { when: "C", then: "Refused", tone: "new" },
            { when: "D", then: "Refused", tone: "new", then_note: "A different reason" },
            { when: "otherwise", then: "Refused", tone: "new", then_note: "A different reason" },
          ],
        }}
      />,
    );
    expect(container.querySelectorAll(".rule-order")).toHaveLength(5);
    expect(container.querySelectorAll(".rule-answer")).toHaveLength(4);
    expect(container.querySelectorAll(".rule-link[data-joined]")).toHaveLength(1);
    await click(control(container, "Step through"));
    await click(control(container, "No, continue"));
    expect(container.querySelector(".rule-test")?.textContent).toBe("B");
    await click(control(container, "Yes, matches"));
    expect(container.querySelector(".rule-answer")?.textContent).toContain("Refused");
    expect(document.activeElement).toBe(control(container, "Start over"));
  });

  it("never infers a fallback when the last row is conditional", async () => {
    const container = await render(
      <Decision
        data={{
          source: [],
          rows: [
            { when: "A", then: "Refused", tone: "bad" },
            { when: "B", then: "Allowed", tone: "good" },
          ],
        }}
      />,
    );
    expect(container.querySelector('[data-tone="bad"]')?.textContent).toContain("Refused");
    expect(container.querySelector('[data-tone="good"]')?.textContent).toContain("Allowed");
    await click(control(container, "Step through"));
    await click(control(container, "No, continue"));
    expect(container.textContent).not.toContain("Allowed");
    await click(control(container, "No, continue"));
    expect(container.textContent).toContain("None of these conditions matched");
    await click(control(container, "Back"));
    expect(container.querySelector('[aria-current="step"]')?.textContent).toBe("02");
  });
});

describe("the new types' data", () => {
  it("is checked by the page", () => {
    const check = (type: string, data: unknown) => nativeType(type)!.valid(data);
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
