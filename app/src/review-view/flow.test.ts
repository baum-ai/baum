import { describe, expect, it } from "vitest";
import { stationWidths } from "./visuals/path";
import { branchOffsets, flowMap, pathMap } from "./visuals/routes";

const steps = ["A", "B", "C", "D", "E", "F"].map((title) => ({ title }));

describe("mapping recorded flow lanes", () => {
  it("keeps the main order, sorts branches by their origin and does not invent parents", () => {
    const branch = (label: string, from?: number) => ({ label, from, steps: [{ title: label }] });
    const result = flowMap({
      source: [],
      lanes: [
        { steps },
        branch("last", 6),
        branch("side"),
        branch("first", 1),
        branch("also first", 1),
      ],
    });
    expect(result.tracks.map((each) => each.label)).toEqual([undefined, "side"]);
    expect(result.tracks[0]?.steps).toEqual(steps);
    expect(result.branches.map((each) => each.label)).toEqual(["first", "also first", "last"]);
  });
  it.each([-1, 0, 1.5, 7])("keeps a lane with a missing origin (%i) separate", (from) => {
    const result = flowMap({ source: [], lanes: [{ steps }, { steps, from }] });
    expect(result.tracks).toHaveLength(2);
    expect(result.branches).toHaveLength(0);
  });
});

describe("aligning branches beside their origins", () => {
  it("fits the available space and keeps independent labels at their steps", () => {
    expect(branchOffsets([-20, 24, 63, 192], 120)).toEqual([0, 24, 63, 120]);
    expect(branchOffsets([55, 75], 0)).toEqual([0, 0]);
  });

  it("keeps crowded exits together and leaves the next one alone", () => {
    expect(branchOffsets([105, 75, 30, 94], 100)).toEqual([70, 70, 70, 94]);
    expect(branchOffsets([50, 90, 0, 10], 100)).toEqual([37.5, 37.5, 37.5, 37.5]);
  });
});

describe("path layout", () => {
  it("allows more room for a long name without widening all the other stops", () => {
    const [one, two, three] = stationWidths([
      { title: "Read" },
      { title: "MaxVolumeClaimSize" },
      { title: "Write" },
    ]);
    expect(two).toBeGreaterThan(one!);
    expect(three).toBe(one);
  });
  it("keeps overlapping skips separate with both exact endpoints", () => {
    const skips = [
      { from: 1, to: 5, label: "outer" },
      { from: 2, to: 4, label: "inner" },
      { from: 4, to: 6, label: "next" },
    ];
    const data = pathMap({
      source: [],
      steps,
      skips,
      exits: [{ after: 2, label: "error", outcome: "stop" }],
    });
    expect(data.branches.map((branch) => branch.label)).toEqual([
      "outer",
      "error",
      "inner",
      "next",
    ]);
    expect(data.branches.flatMap((branch) => (branch.skip ? [branch.skip] : []))).toEqual(skips);
  });
});
