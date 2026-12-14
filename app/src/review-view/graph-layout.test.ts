import { describe, expect, it } from "vitest";
import {
  arrangeGraph,
  backEdges,
  graphLayouts,
  edgePath,
  type Geometry,
  type GraphIn,
  layoutGraph,
  type Point,
  type Rect,
  wrapText,
} from "./graph-layout";
import graphs from "./testdata/graphs.json" with { type: "json" };

const edge = (from: number, to: number) => ({ from, to });
const same = { w: 100, h: 40 };

const overlap = (a: Rect, b: Rect) =>
  a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

/** The rectangle shrunk by `by` on every side. */
const inset = (r: Rect, by: number): Rect => ({
  x: r.x + by,
  y: r.y + by,
  w: r.w - 2 * by,
  h: r.h - 2 * by,
});

/** Whether the segment (a, b) passes through the rectangle. */
function crosses(a: Point, b: Point, r: Rect): boolean {
  let t0 = 0;
  let t1 = 1;
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const sides: [number, number][] = [
    [-dx, a.x - r.x],
    [dx, r.x + r.w - a.x],
    [-dy, a.y - r.y],
    [dy, r.y + r.h - a.y],
  ];
  for (const [p, q] of sides) {
    if (p === 0) {
      if (q < 0) return false;
    } else {
      const t = q / p;
      if (p < 0) t0 = Math.max(t0, t);
      else t1 = Math.min(t1, t);
      if (t0 > t1) return false;
    }
  }
  return t1 - t0 > 1e-6;
}

const segments = (points: Point[]) => points.slice(1).map((b, i) => [points[i]!, b] as const);

/** Everything that makes a graph hard to read: boxes on boxes, a label on a
 *  box or another label, a line through a box it doesn't join or through
 *  another edge's label, or anything outside the picture. */
function defects(data: GraphIn, geometry: Geometry): string[] {
  const found: string[] = [];
  const title = (node: number) => JSON.stringify(data.nodes[node]!.title);
  const name = (at: number) => `${data.edges[at]!.from}->${data.edges[at]!.to}`;
  const inside = (r: Rect) =>
    r.x >= 0 && r.y >= 0 && r.x + r.w <= geometry.width && r.y + r.h <= geometry.height;
  geometry.nodes.forEach((a, i) => {
    if (!inside(a)) found.push(`box ${title(i)} outside the picture`);
    geometry.nodes.forEach((b, j) => {
      if (j > i && overlap(a, b)) found.push(`boxes ${title(i)} and ${title(j)} overlap`);
    });
  });
  for (const placed of geometry.edges) {
    const { from, to } = data.edges[placed.at]!;
    for (const p of placed.points)
      if (!inside({ ...p, w: 0, h: 0 })) found.push(`edge ${name(placed.at)} outside the picture`);
    geometry.nodes.forEach((box, node) => {
      if (node === from || node === to) return;
      if (segments(placed.points).some(([a, b]) => crosses(a, b, inset(box, 1))))
        found.push(`edge ${name(placed.at)} through box ${title(node)}`);
    });
    const label = placed.label?.box;
    if (!label) continue;
    if (!inside(label)) found.push(`label of ${name(placed.at)} outside the picture`);
    geometry.nodes.forEach((box, node) => {
      if (overlap(label, box)) found.push(`label of ${name(placed.at)} on box ${title(node)}`);
    });
    for (const other of geometry.edges) {
      if (other.at === placed.at) continue;
      if (other.label && other.at > placed.at && overlap(label, other.label.box))
        found.push(`labels of ${name(placed.at)} and ${name(other.at)} overlap`);
      if (segments(other.points).some(([a, b]) => crosses(a, b, inset(label, 1))))
        found.push(`edge ${name(other.at)} through the label of ${name(placed.at)}`);
    }
  }
  return found;
}

describe("backEdges", () => {
  it("finds no back edge in a chain", () => {
    expect(backEdges(3, [edge(0, 1), edge(1, 2)])).toEqual([false, false]);
  });

  it("finds the edge that points back, and a cycle does not loop forever", () => {
    // The refused session: stopped, made again, then cleared, ended or stopped again.
    expect(backEdges(4, [edge(0, 1), edge(1, 2), edge(1, 3), edge(1, 0)])).toEqual([
      false,
      false,
      false,
      true,
    ]);
    // A longer cycle and a self-loop.
    expect(backEdges(3, [edge(0, 1), edge(1, 2), edge(2, 0), edge(1, 1)])).toEqual([
      false,
      false,
      true,
      true,
    ]);
    expect(backEdges(2, [edge(0, 1), edge(1, 0)])).toEqual([false, true]);
  });

  it("starts from the nodes in index order", () => {
    // Entering the cycle at 1 instead would mark the other edge back.
    expect(backEdges(2, [edge(1, 0), edge(0, 1)])).toEqual([true, false]);
  });

  it("marks an edge to a node that isn't there", () => {
    expect(backEdges(2, [edge(0, 1), edge(0, 5)])).toEqual([false, true]);
  });
});

describe("layoutGraph", () => {
  it("runs layers left to right, the boxes apart and inside the picture", () => {
    const edges = [edge(0, 1), edge(1, 2), edge(1, 3), edge(1, 0), edge(0, 3)];
    const geometry = layoutGraph(4, edges, Array(4).fill(same), true);
    expect(geometry.nodes[0]!.x).toBeLessThan(geometry.nodes[1]!.x);
    expect(geometry.nodes[1]!.x).toBeLessThan(geometry.nodes[2]!.x);
    expect(geometry.nodes[2]!.x).toBe(geometry.nodes[3]!.x);
    const data = { nodes: ["A", "B", "C", "D"].map((title) => ({ title })), edges };
    expect(defects(data, geometry)).toEqual([]);
  });

  it("runs layers top to bottom when asked", () => {
    const geometry = layoutGraph(3, [edge(0, 1), edge(0, 2)], Array(3).fill(same), false);
    expect(geometry.nodes[0]!.y).toBeLessThan(geometry.nodes[1]!.y);
    expect(geometry.nodes[1]!.y).toBe(geometry.nodes[2]!.y);
    expect(geometry.nodes[1]!.x).not.toBe(geometry.nodes[2]!.x);
  });

  it("lines a box up under the one box it comes from", () => {
    // 2 hangs off 1 alone: it sits straight under 1, not in the middle.
    const geometry = layoutGraph(
      4,
      [edge(0, 3), edge(1, 2), edge(2, 3)],
      Array(4).fill(same),
      false,
    );
    const centre = (r: Rect) => r.x + r.w / 2;
    expect(centre(geometry.nodes[2]!)).toBeCloseTo(centre(geometry.nodes[1]!));
    expect(geometry.edges[1]!.points.every((p) => p.x === geometry.edges[1]!.points[0]!.x)).toBe(
      true,
    );
  });

  it("draws a back edge from its source to its target, with its label", () => {
    const geometry = layoutGraph(
      2,
      [edge(0, 1), { from: 1, to: 0, label: "again" }],
      Array(2).fill(same),
      true,
    );
    const placed = geometry.edges[1]!;
    expect(placed.back).toBe(true);
    expect(placed.label?.lines).toEqual(["again"]);
    const [a, b] = geometry.nodes as [Rect, Rect];
    // It leaves the later box and arrives at the earlier one.
    expect(placed.points[0]!.x).toBeCloseTo(b.x);
    expect(placed.points.at(-1)!.x).toBeCloseTo(a.x + a.w);
    // The two arrows between the same boxes don't lie on each other.
    const there = geometry.edges[0]!.points.map((p) => p.y);
    const back = placed.points.map((p) => p.y);
    expect(there).not.toEqual(back.toReversed());
  });

  it("goes round a box an edge skipping a layer would cross", () => {
    // 0 -> 1 -> 2, and 0 -> 2 past the box of 1.
    const edges = [edge(0, 1), edge(1, 2), edge(0, 2)];
    for (const horizontal of [true, false]) {
      const geometry = layoutGraph(3, edges, Array(3).fill(same), horizontal);
      const data = { nodes: ["A", "B", "C"].map((title) => ({ title })), edges };
      expect(defects(data, geometry)).toEqual([]);
    }
  });

  it("makes room for a label on its edge, its line behind it", () => {
    const geometry = layoutGraph(2, [{ from: 0, to: 1, label: "go" }], Array(2).fill(same), true);
    const placed = geometry.edges[0]!;
    const label = placed.label!;
    const [a, b] = geometry.nodes as [Rect, Rect];
    expect(label.box.x).toBeGreaterThan(a.x + a.w);
    expect(label.box.x + label.box.w).toBeLessThan(b.x);
    expect(segments(placed.points).some(([p, q]) => crosses(p, q, label.box))).toBe(true);
    expect(placed.angle).toBeCloseTo(0);
  });

  it("spreads the arrows leaving one box", () => {
    const geometry = layoutGraph(3, [edge(0, 1), edge(0, 2)], Array(3).fill(same), true);
    const [a, b] = geometry.edges.map((placed) => placed.points.at(-1)!.y);
    expect(a).not.toBe(b);
  });

  it("is deterministic", () => {
    const edges = [edge(0, 1), edge(0, 2), edge(2, 3), edge(1, 3), edge(3, 0)];
    const a = layoutGraph(4, edges, Array(4).fill(same), true);
    const b = layoutGraph(4, edges, Array(4).fill(same), true);
    expect(a).toEqual(b);
  });

  it("leaves out an edge to a node that isn't there", () => {
    const geometry = layoutGraph(2, [edge(0, 5), edge(0, 1)], Array(2).fill(same), true);
    expect(geometry.edges.map((placed) => placed.at)).toEqual([1]);
  });
});

describe("edgePath", () => {
  it("keeps straight leads and enters both bands with parallel tangents", () => {
    expect(
      edgePath([
        { x: 0, y: 0 },
        { x: 10, y: 0 },
      ]),
    ).toBe("M0 0 L10 0");
    expect(
      edgePath([
        { x: 0, y: 0 },
        { x: 10, y: 0 },
        { x: 20, y: 10 },
        { x: 32, y: 10 },
      ]),
    ).toBe("M0 0 L10 0 C15 0 15 10 20 10 L32 10");
    expect(
      edgePath([
        { x: 0, y: 0 },
        { x: 0, y: 6 },
        { x: 24, y: 18 },
      ]),
    ).toBe("M0 0 L0 6 C0 12 24 12 24 18");
  });
});

describe("text sizes", () => {
  it("wraps at spaces and cuts a word longer than a line", () => {
    expect(wrapText("one two three", 7)).toEqual(["one two", "three"]);
    expect(wrapText("abcdefghij", 4)).toEqual(["abcd", "efgh", "ij"]);
    expect(wrapText("", 5)).toEqual([""]);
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

  it("prefers a short layout within the pane, then minimum overflow", () => {
    const layouts = graphLayouts(jobs);
    const wide = arrangeGraph(layouts, 1200);
    expect(wide.horizontal).toBe(true);
    const narrow = arrangeGraph(layouts, 320);
    expect(narrow.horizontal).toBe(false);
    expect(narrow.width).toBe(Math.min(...layouts.map((l) => l.width)));
    const small = arrangeGraph(
      graphLayouts({
        nodes: jobs.nodes.slice(0, 3),
        edges: [edge(0, 1), edge(0, 2)],
      }),
      320,
    );
    expect(small.width).toBeLessThanOrEqual(320);
    expect(small.horizontal).toBe(false);
  });

  it("honours measured dimensions for nodes and the complete label at either width", () => {
    const layouts = graphLayouts(
      {
        nodes: [{ title: "A" }, { title: "B" }],
        edges: [{ from: 0, to: 1, label: "A very long caption over several lines" }],
      },
      [
        { w: 110, h: 81 },
        { w: 102, h: 63 },
        { w: 90, h: 86 },
        { w: 164, h: 60 },
        { w: 150, h: 50 },
        { w: 146, h: 63 },
      ],
    );
    expect(layouts).toHaveLength(4);
    for (const [i, layout] of layouts.entries()) {
      expect(layout.nodes[0]).toMatchObject(i < 2 ? { w: 110, h: 81 } : { w: 164, h: 60 });
      expect(layout.edges[0]?.label?.box).toMatchObject(
        i < 2 ? { w: 90, h: 86 } : { w: 146, h: 63 },
      );
    }
  });

  // Graphs from real reviews, which the earlier layout drew with labels
  // under boxes and over each other and lines through labels.
  const reviews: { title: string; data: GraphIn }[] = graphs;

  it.each(reviews.map((review) => [review.title, review.data] as const))(
    "draws %s with nothing over anything else",
    (_, data) => {
      const options = graphLayouts(data);
      for (const room of [0, 360, 720, 1000, 1400]) {
        const geometry = arrangeGraph(options, room);
        expect(defects(data, geometry), `at ${room} pixels`).toEqual([]);
        expect(geometry.edges).toHaveLength(data.edges.length);
      }
    },
  );
});
