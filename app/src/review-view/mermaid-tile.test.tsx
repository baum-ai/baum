import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { MERMAID_REFERENCE_EXAMPLES, SAMPLES } from "../../gallery/samples";
import { MermaidDiagram, validMermaid } from "./mermaid-tile";
import { nativeType } from "./native-tiles";

// Mermaid itself draws only in a browser (the gallery's browser test draws
// every sample); here it is a stand-in that records what it is asked.
const mermaid = vi.hoisted(() => ({
  initialize: vi.fn(),
  render: vi.fn(async (id: string, source: string) => {
    if (source.includes("broken")) throw new Error("Parse error on line 2:\n...\nExpecting 'NODE'");
    return {
      svg: `<svg id="${id}" viewBox="0 0 320 120" width="100%"><g class="node new"></g></svg>`,
    };
  }),
}));
vi.mock("mermaid", () => ({ default: mermaid }));

declare global {
  var IS_REACT_ACT_ENVIRONMENT: boolean;
}

let root: Root | null = null;

beforeAll(() => {
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  document.body.replaceChildren();
  document.documentElement.removeAttribute("data-theme");
  mermaid.initialize.mockClear();
  mermaid.render.mockClear();
});

async function draw(source: string) {
  const host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root!.render(<MermaidDiagram data={{ source: [], mermaid: source }} />));
  // The lazy import and the draw settle over a few turns.
  for (let turn = 0; turn < 5; turn += 1) await act(async () => {});
  return host;
}

describe("the mermaid tile", () => {
  it("takes any Mermaid that isn't blank", () => {
    expect(validMermaid({ source: [], mermaid: 'pie\n  "a" : 1' })).toBe(true);
    expect(validMermaid({ source: [], mermaid: " \n" })).toBe(false);
    expect(validMermaid({ source: [] })).toBe(false);
    expect(nativeType("mermaid")?.valid({ source: [], mermaid: "flowchart LR\n  a --> b" })).toBe(
      true,
    );
  });

  it("draws in the app's theme, strict, at the diagram's own size", async () => {
    const host = await draw("flowchart LR\n  a:::new --> b");
    expect(mermaid.initialize).toHaveBeenCalledWith(
      expect.objectContaining({
        startOnLoad: false,
        securityLevel: "strict",
        suppressErrorRendering: true,
        theme: "base",
        darkMode: false,
      }),
    );
    const variables = mermaid.initialize.mock.calls[0]?.[0].themeVariables;
    expect(Object.keys(variables)).toEqual(
      expect.arrayContaining(["primaryColor", "lineColor", "clusterBkg", "pie1", "cScale11"]),
    );
    const svg = host.querySelector<SVGSVGElement>(".mermaid-tile svg")!;
    expect(svg).not.toBeNull();
    expect(svg.getAttribute("width")).toBeNull();
    expect(svg.style.width).toBe("320px");
    expect(svg.style.maxWidth).toBe("100%");
    expect(svg.style.minWidth).toBe("256px");
    expect(svg.querySelector("g.new")).not.toBeNull();
  });

  it("draws again in the dark theme", async () => {
    await draw("flowchart LR\n  a --> b");
    expect(mermaid.render).toHaveBeenCalledTimes(1);
    await act(async () => {
      document.documentElement.dataset.theme = "dark";
    });
    for (let turn = 0; turn < 5; turn += 1) await act(async () => {});
    expect(mermaid.render).toHaveBeenCalledTimes(2);
    expect(mermaid.initialize).toHaveBeenLastCalledWith(
      expect.objectContaining({ darkMode: true }),
    );
  });

  it("shows why a diagram couldn't be drawn, and its source", async () => {
    const host = await draw("flowchart TB\n  broken -->");
    const error = host.querySelector("[data-mermaid-error]")!;
    expect(error.textContent).toContain("This diagram couldn’t be drawn.");
    expect(error.textContent).toContain("Parse error on line 2");
    expect(error.querySelectorAll("pre")[1]?.textContent).toBe("flowchart TB\n  broken -->");
  });

  it("has a gallery sample for every example in the reference", () => {
    expect(MERMAID_REFERENCE_EXAMPLES.length).toBeGreaterThanOrEqual(5);
    for (const example of MERMAID_REFERENCE_EXAMPLES)
      expect(
        SAMPLES.some((sample) => (sample.data as { mermaid?: string }).mermaid === example),
      ).toBe(true);
  });
});
