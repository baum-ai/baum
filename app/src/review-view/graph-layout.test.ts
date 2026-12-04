import { describe, expect, it } from "vitest";
import { arrangeGraph, boxHeight, layerGraph, layoutGraph, wrapText } from "./graph-layout";

const edge = (from: number, to: number) => ({ from, to });
const same = { w: 100, h: 40 };

describe("layerGraph", () => {
  it("puts a chain in successive layers and finds no back edge", () => {
    const result = layerGraph(3, [edge(0, 1), edge(1, 2)]);
    expect(result.layer).toEqual([0, 1, 2]);
    expect(result.layers).toEqual([[0], [1], [2]]);
    expect(result.back).toEqual([false, false]);
  });

  it("layers a node by its longest path from a source", () => {
    // 0 -> 1 -> 2 and 0 -> 2: node 2 is two layers in, the short way ignored.
    const result = layerGraph(3, [edge(0, 1), edge(1, 2), edge(0, 2)]);
    expect(result.layer).toEqual([0, 1, 2]);
  });

  it("finds the edge that points back, and a cycle does not loop forever", () => {
    // The refused session: stopped, made again, then cleared, ended or stopped again.
    const result = layerGraph(4, [edge(0, 1), edge(1, 2), edge(1, 3), edge(1, 0)]);
    expect(result.back).toEqual([false, false, false, true]);
    expect(result.layer).toEqual([0, 1, 2, 2]);
    // A longer cycle and a self-loop.
    const ring = layerGraph(3, [edge(0, 1), edge(1, 2), edge(2, 0), edge(1, 1)]);
    expect(ring.back).toEqual([false, false, true, true]);
    expect(ring.layer).toEqual([0, 1, 2]);
    // Every node of a cycle with no source at all still gets a layer.
    const loop = layerGraph(2, [edge(0, 1), edge(1, 0)]);
    expect(loop.layer).toEqual([0, 1]);
    expect(loop.back).toEqual([false, true]);
  });

  it("starts from the nodes in index order", () => {
    // Entering the cycle at 1 instead would mark the other edge back.
    const result = layerGraph(2, [edge(1, 0), edge(0, 1)]);
    expect(result.back).toEqual([true, false]);
  });

  it("orders a layer by the barycentre of its predecessors, ties by index", () => {
    // 0 and 1 are sources; 4 hangs off 1, 3 off 0, 2 off both.
    const result = layerGraph(5, [edge(1, 4), edge(0, 3), edge(0, 2), edge(1, 2)]);
    expect(result.layers[0]).toEqual([0, 1]);
    expect(result.layers[1]).toEqual([3, 2, 4]);
    // Equal barycentres fall back to the index.
    const tied = layerGraph(4, [edge(0, 3), edge(0, 2), edge(0, 1)]);
    expect(tied.layers[1]).toEqual([1, 2, 3]);
  });

  it("is deterministic", () => {
    const edges = [edge(0, 1), edge(0, 2), edge(2, 3), edge(1, 3), edge(3, 0)];
    expect(layerGraph(4, edges)).toEqual(layerGraph(4, edges));
    const a = layoutGraph(4, edges, Array(4).fill(same), true);
    const b = layoutGraph(4, edges, Array(4).fill(same), true);
    expect(a).toEqual(b);
  });

  it("ignores an edge to a node that isn't there", () => {
    const result = layerGraph(2, [edge(0, 1), edge(0, 5)]);
    expect(result.back).toEqual([false, true]);
  });
});

describe("layoutGraph", () => {
  const overlap = (a: { x: number; y: number; w: number; h: number }, b: typeof a) =>
    a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

  it("runs layers left to right with no two boxes overlapping, all inside the picture", () => {
    const edges = [edge(0, 1), edge(1, 2), edge(1, 3), edge(1, 0), edge(0, 3)];
    const geometry = layoutGraph(4, edges, Array(4).fill(same), true);
    expect(geometry.nodes[0]!.x).toBeLessThan(geometry.nodes[1]!.x);
    expect(geometry.nodes[1]!.x).toBeLessThan(geometry.nodes[2]!.x);
    expect(geometry.nodes[2]!.x).toBe(geometry.nodes[3]!.x);
    for (const [i, a] of geometry.nodes.entries()) {
      expect(a.x).toBeGreaterThanOrEqual(0);
      expect(a.y).toBeGreaterThanOrEqual(0);
      expect(a.x + a.w).toBeLessThanOrEqual(geometry.width);
      expect(a.y + a.h).toBeLessThanOrEqual(geometry.height);
      for (const b of geometry.nodes.slice(i + 1)) expect(overlap(a, b)).toBe(false);
    }
    for (const placed of geometry.edges)
      for (const p of placed.points) {
        expect(p.x).toBeGreaterThanOrEqual(0);
        expect(p.y).toBeGreaterThanOrEqual(0);
        expect(p.x).toBeLessThanOrEqual(geometry.width);
        expect(p.y).toBeLessThanOrEqual(geometry.height);
      }
  });

  it("runs layers top to bottom when asked", () => {
    const geometry = layoutGraph(3, [edge(0, 1), edge(0, 2)], Array(3).fill(same), false);
    expect(geometry.nodes[0]!.y).toBeLessThan(geometry.nodes[1]!.y);
    expect(geometry.nodes[1]!.y).toBe(geometry.nodes[2]!.y);
    expect(geometry.nodes[1]!.x).not.toBe(geometry.nodes[2]!.x);
  });

  it("draws a back edge round the outside, below every box, with its label", () => {
    const geometry = layoutGraph(
      2,
      [edge(0, 1), { from: 1, to: 0, label: "again" }],
      Array(2).fill(same),
      true,
    );
    const placed = geometry.edges[1]!;
    expect(placed.back).toBe(true);
    const bottom = Math.max(...geometry.nodes.map((node) => node.y + node.h));
    expect(Math.max(...placed.points.map((p) => p.y))).toBeGreaterThan(bottom);
    expect(placed.label?.lines).toEqual(["again"]);
    // It leaves the later box and arrives at the earlier one.
    expect(placed.points[0]!.x).toBeGreaterThan(geometry.nodes[1]!.x);
    expect(placed.points.at(-1)!.x).toBeLessThan(geometry.nodes[0]!.x + geometry.nodes[0]!.w + 1);
  });

  it("turns a back edge past a taller box beside the one it leaves", () => {
    // Top to bottom: 1 and 2 share a layer, 2 is taller, and 1 points back.
    const sizes = [same, same, { w: 100, h: 120 }];
    const geometry = layoutGraph(3, [edge(0, 1), edge(0, 2), edge(1, 0)], sizes, false);
    const placed = geometry.edges[2]!;
    expect(placed.back).toBe(true);
    const tall = geometry.nodes[2]!;
    for (const [i, a] of placed.points.slice(0, -1).entries()) {
      const b = placed.points[i + 1]!;
      const hits =
        Math.max(a.x, b.x) > tall.x &&
        Math.min(a.x, b.x) < tall.x + tall.w &&
        Math.max(a.y, b.y) > tall.y &&
        Math.min(a.y, b.y) < tall.y + tall.h;
      expect(hits).toBe(false);
    }
  });

  it("goes round a box an edge skipping a layer would cross", () => {
    // 0 -> 1 -> 2, and 0 -> 2 straight through the box of 1.
    const geometry = layoutGraph(
      3,
      [edge(0, 1), edge(1, 2), edge(0, 2)],
      Array(3).fill(same),
      true,
    );
    const skip = geometry.edges[2]!;
    expect(skip.points.length).toBeGreaterThan(2);
    const middle = geometry.nodes[1]!;
    for (const [i, a] of skip.points.slice(0, -1).entries()) {
      const b = skip.points[i + 1]!;
      const hits =
        Math.max(a.x, b.x) > middle.x &&
        Math.min(a.x, b.x) < middle.x + middle.w &&
        Math.max(a.y, b.y) > middle.y &&
        Math.min(a.y, b.y) < middle.y + middle.h;
      expect(hits).toBe(false);
    }
    // One that clears the boxes stays straight.
    const clear = layoutGraph(
      4,
      [edge(0, 1), edge(1, 2), edge(0, 3), edge(3, 2)],
      Array(4).fill(same),
      true,
    );
    expect(clear.edges.every((placed) => placed.points.length === 2)).toBe(true);
  });

  it("puts a forward edge's label at its middle, above it", () => {
    const geometry = layoutGraph(2, [{ from: 0, to: 1, label: "go" }], Array(2).fill(same), true);
    const placed = geometry.edges[0]!;
    const [a, b] = placed.points as [{ x: number; y: number }, { x: number; y: number }];
    expect(placed.label!.x).toBeCloseTo((a.x + b.x) / 2);
    expect(placed.label!.y).toBeLessThan((a.y + b.y) / 2);
    expect(placed.angle).toBeCloseTo(0);
  });

  it("spreads the arrows leaving one box along its side", () => {
    const geometry = layoutGraph(3, [edge(0, 1), edge(0, 2)], Array(3).fill(same), true);
    const [a, b] = geometry.edges.map((placed) => placed.points[0]!.y);
    expect(a).not.toBe(b);
  });
});

describe("text sizes", () => {
  it("wraps at spaces and cuts a word longer than a line", () => {
    expect(wrapText("one two three", 7)).toEqual(["one two", "three"]);
    expect(wrapText("abcdefghij", 4)).toEqual(["abcd", "efgh", "ij"]);
    expect(wrapText("", 5)).toEqual([""]);
  });

  it("gives a box room for its title, its note and a mark", () => {
    const plain = boxHeight({ title: "Short" }, 164);
    expect(boxHeight({ title: "Short", note: "A note" }, 164)).toBeGreaterThan(plain);
    expect(boxHeight({ title: "Short", mark: true }, 164)).toBeGreaterThan(plain);
    expect(
      boxHeight({ title: "A very long title that has to wrap onto lines" }, 164),
    ).toBeGreaterThan(plain);
  });
});

describe("arrangeGraph", () => {
  const jobs = {
    nodes: ["A", "B", "C", "D", "E", "F"].map((title) => ({
      title,
      note: "a note of some length",
    })),
    edges: [edge(0, 1), edge(1, 2), edge(2, 3), edge(2, 4), edge(2, 5)],
  };

  it("lays layers across when they fit, else down, fitting the room it is given", () => {
    const wide = arrangeGraph(jobs, 1200);
    expect(wide.horizontal).toBe(true);
    const narrow = arrangeGraph(jobs, 358);
    expect(narrow.horizontal).toBe(false);
    // Four boxes in a row can't share 358 pixels at a readable width: the
    // picture is as wide as they need, and scrolls.
    expect(narrow.nodes[0]!.w).toBe(120);
    const small = arrangeGraph(
      { nodes: jobs.nodes.slice(0, 3), edges: [edge(0, 1), edge(0, 2)] },
      358,
    );
    expect(small.horizontal).toBe(false);
    expect(small.width).toBeLessThanOrEqual(358);
    // Not measured yet: the layout that needs no room.
    expect(arrangeGraph(jobs, 0).horizontal).toBe(false);
  });
});
