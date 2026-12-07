/** The layered layout of a graph tile: pure and deterministic, so the same
 *  nodes and edges always draw the same picture.
 *
 *  1. A depth-first search from the nodes in index order marks the edges that
 *     point back (to a node still on the search's stack); they are ignored
 *     for layering, which makes the rest a DAG.
 *  2. A node's layer is its longest path from a source.
 *  3. Within a layer, nodes sort by the barycentre of their predecessors'
 *     positions, ties by index.
 *  4. Layers run along one axis (left to right, or top to bottom when
 *     narrow); the geometry is worked out along (`u`) and across (`v`) that
 *     axis and mapped to the screen at the end.
 *  5. Forward edges are straight lines between box sides; one that skips
 *     layers goes round the boxes it would cross.
 *  6. Back edges leave a box's trailing side, run round the outside (below
 *     the boxes when the layers run across, to their right when they run
 *     down) and enter the target's leading side. */

export type EdgeIn = { from: number; to: number; label?: string };

export type Layering = {
  /** Per edge: whether it points back and is left out of the layering. */
  back: boolean[];
  /** Per node: its layer, from 0. */
  layer: number[];
  /** The nodes of each layer in the order they are drawn. */
  layers: number[][];
};

/** Which edges point back, the layer of each node and the order of the
 *  nodes in each layer. Edges naming a node that isn't there are marked
 *  back and otherwise ignored. */
export function layerGraph(count: number, edges: EdgeIn[]): Layering {
  const valid = (at: number) => Number.isInteger(at) && at >= 0 && at < count;
  const out: number[][] = Array.from({ length: count }, () => []);
  const back = edges.map(() => false);
  edges.forEach((edge, at) => {
    if (valid(edge.from) && valid(edge.to)) out[edge.from]!.push(at);
    else back[at] = true;
  });
  // Step 1: an iterative depth-first search, nodes in index order, each
  // node's edges in the order given.
  const state = new Uint8Array(count);
  for (let start = 0; start < count; start++) {
    if (state[start]) continue;
    const stack: [node: number, next: number][] = [[start, 0]];
    state[start] = 1;
    while (stack.length > 0) {
      const top = stack[stack.length - 1]!;
      const list = out[top[0]]!;
      if (top[1] >= list.length) {
        state[top[0]] = 2;
        stack.pop();
        continue;
      }
      const at = list[top[1]++]!;
      const to = edges[at]!.to;
      if (state[to] === 1) back[at] = true;
      else if (state[to] === 0) {
        state[to] = 1;
        stack.push([to, 0]);
      }
    }
  }
  // Step 2: the longest path, in the order of a topological sort (Kahn's,
  // taking the lowest index first).
  const forward = edges.flatMap((edge, at) => (back[at] ? [] : [edge]));
  const into = Array.from({ length: count }, () => 0);
  const next: number[][] = Array.from({ length: count }, () => []);
  for (const edge of forward) {
    into[edge.to]!++;
    next[edge.from]!.push(edge.to);
  }
  const layer = Array.from({ length: count }, () => 0);
  const ready = Array.from({ length: count }, (_, at) => at).filter((at) => into[at] === 0);
  while (ready.length > 0) {
    ready.sort((a, b) => a - b);
    const node = ready.shift()!;
    for (const to of next[node]!) {
      layer[to] = Math.max(layer[to]!, layer[node]! + 1);
      into[to] = into[to]! - 1;
      if (into[to] === 0) ready.push(to);
    }
  }
  // Step 3: order each layer by its predecessors' positions in the layers
  // before, as a fraction of their layer so a far layer weighs like a near one.
  const depth = Math.max(-1, ...layer) + 1;
  const layers: number[][] = Array.from({ length: depth }, () => []);
  layer.forEach((at, node) => layers[at]!.push(node));
  const place = new Map<number, number>();
  const preds: number[][] = Array.from({ length: count }, () => []);
  for (const edge of forward) preds[edge.to]!.push(edge.from);
  layers.forEach((nodes, at) => {
    if (at > 0) {
      const centre = (node: number) => {
        const before = preds[node]!;
        return before.reduce((sum, each) => sum + place.get(each)!, 0) / before.length;
      };
      const keys = new Map(nodes.map((node) => [node, centre(node)]));
      nodes.sort((a, b) => keys.get(a)! - keys.get(b)! || a - b);
    }
    nodes.forEach((node, position) => place.set(node, (position + 0.5) / nodes.length));
  });
  return { back, layer, layers };
}

// ---------- text sizes ----------

/** Text broken into lines of at most `max` characters, at spaces, a word
 *  longer than a line cut where it must. */
export function wrapText(text: string, max: number): string[] {
  const lines: string[] = [];
  let line = "";
  for (const word of text.trim().split(/\s+/).filter(Boolean)) {
    let rest = word;
    while (rest.length > max) {
      if (line) {
        lines.push(line);
        line = "";
      }
      lines.push(rest.slice(0, max));
      rest = rest.slice(max);
    }
    if (!line) line = rest;
    else if (line.length + 1 + rest.length <= max) line += ` ${rest}`;
    else {
      lines.push(line);
      line = rest;
    }
  }
  if (line) lines.push(line);
  return lines.length > 0 ? lines : [""];
}

/** The height of a node's box at a width: its title and note wrapped on the
 *  generous side (a wide letter costs more than an average one), so the text
 *  never outgrows it. */
export function boxHeight(
  node: { title: string; note?: string; mark?: boolean },
  width: number,
): number {
  const room = Math.max(40, width - 26);
  const title = wrapText(node.title, Math.max(6, Math.floor(room / 8.4))).length;
  const note = node.note ? wrapText(node.note, Math.max(8, Math.floor(room / 6.6))).length : 0;
  return 20 + title * 22 + note * 17 + (node.mark ? 26 : 0);
}

// ---------- geometry ----------

export type Point = { x: number; y: number };
export type Rect = { x: number; y: number; w: number; h: number };
export type PlacedLabel = { lines: string[]; x: number; y: number; anchor: "middle" | "start" };
export type PlacedEdge = {
  /** The line, its last point where the arrowhead's tip is. */
  points: Point[];
  /** The arrowhead's direction at the tip, in degrees. */
  angle: number;
  label?: PlacedLabel;
  back: boolean;
};
export type Geometry = {
  width: number;
  height: number;
  nodes: Rect[];
  edges: PlacedEdge[];
  horizontal: boolean;
};

const LABEL_CHARS = 18;
const BESIDE_CHARS = 11;
const LABEL_LINE = 14;
const LABEL_CHAR_WIDTH = 6.6;
const PAD = 10;

/** Whether the segment (a, b) passes through the rectangle. */
function crosses(a: Point, b: Point, r: Rect): boolean {
  // Liang–Barsky clipping of the segment to the rectangle.
  let t0 = 0;
  let t1 = 1;
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const edges: [number, number][] = [
    [-dx, a.x - r.x],
    [dx, r.x + r.w - a.x],
    [-dy, a.y - r.y],
    [dy, r.y + r.h - a.y],
  ];
  for (const [p, q] of edges) {
    if (p === 0) {
      if (q < 0) return false;
    } else {
      const t = q / p;
      if (p < 0) t0 = Math.max(t0, t);
      else t1 = Math.min(t1, t);
      if (t0 > t1) return false;
    }
  }
  return true;
}

/** Where a label goes against the segment it names: above its middle when
 *  the segment runs mostly along the screen, beside it otherwise. */
function labelFor(
  text: string | undefined,
  a: Point,
  b: Point,
  chars = LABEL_CHARS,
): PlacedLabel | undefined {
  if (!text?.trim()) return undefined;
  const lines = wrapText(text, chars);
  const mid = { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
  if (Math.abs(b.x - a.x) >= Math.abs(b.y - a.y) * 0.8)
    return { lines, x: mid.x, y: mid.y - 6 - (lines.length - 1) * LABEL_LINE, anchor: "middle" };
  return {
    lines,
    x: mid.x + 8,
    y: mid.y - ((lines.length - 1) * LABEL_LINE) / 2 + 4,
    anchor: "start",
  };
}

/** The graph's boxes and lines. `sizes`: each node's box. `horizontal`:
 *  layers run left to right, else top to bottom. */
export function layoutGraph(
  count: number,
  edges: EdgeIn[],
  sizes: { w: number; h: number }[],
  horizontal: boolean,
): Geometry {
  const { back, layer, layers } = layerGraph(count, edges);
  // Along the layers' axis (u) and across it (v).
  const along = (node: number) => (horizontal ? sizes[node]!.w : sizes[node]!.h);
  const across = (node: number) => (horizontal ? sizes[node]!.h : sizes[node]!.w);
  const gapV = 24;
  // The room after a layer: across, a label needs a wide gap and an
  // unlabelled arrow a short one; down, a label sits beside its line.
  const gapAfter = (at: number) =>
    !horizontal
      ? 56
      : edges.some(
            (edge, each) =>
              !back[each] && edge.label?.trim() && layer[edge.from] === at && layer[edge.to]! > at,
          )
        ? 120
        : 64;
  const u0: number[] = [];
  let cursor = 0;
  layers.forEach((nodes, at) => {
    u0.push(cursor);
    cursor += Math.max(0, ...nodes.map(along)) + gapAfter(at);
  });
  const totals = layers.map(
    (nodes) => nodes.reduce((sum, node) => sum + across(node), 0) + gapV * (nodes.length - 1),
  );
  const widest = Math.max(0, ...totals);
  const box: { u: number; v: number; a: number; c: number }[] = Array.from(
    { length: count },
    () => ({ u: 0, v: 0, a: 0, c: 0 }),
  );
  layers.forEach((nodes, at) => {
    let v = (widest - totals[at]!) / 2;
    for (const node of nodes) {
      box[node] = { u: u0[at]!, v, a: along(node), c: across(node) };
      v += across(node) + gapV;
    }
  });
  const maxV = Math.max(0, ...box.map((each) => each.v + each.c));
  const centreV = (node: number) => box[node]!.v + box[node]!.c / 2;

  // Where each edge meets its boxes: out of a node's trailing side and into
  // a node's leading side, spread down the side in the order of the other
  // end's position.
  const outs: number[][] = Array.from({ length: count }, () => []);
  const ins: number[][] = Array.from({ length: count }, () => []);
  edges.forEach((edge, at) => {
    if (edge.from < 0 || edge.from >= count || edge.to < 0 || edge.to >= count) return;
    outs[edge.from]!.push(at);
    ins[edge.to]!.push(at);
  });
  const portOut = new Map<number, number>();
  const portIn = new Map<number, number>();
  for (let node = 0; node < count; node++) {
    const o = [...outs[node]!].sort(
      (a, b) => centreV(edges[a]!.to) - centreV(edges[b]!.to) || a - b,
    );
    o.forEach((at, k) => portOut.set(at, box[node]!.v + (box[node]!.c * (k + 1)) / (o.length + 1)));
    const i = [...ins[node]!].sort(
      (a, b) => centreV(edges[a]!.from) - centreV(edges[b]!.from) || a - b,
    );
    i.forEach((at, k) => portIn.set(at, box[node]!.v + (box[node]!.c * (k + 1)) / (i.length + 1)));
  }

  // Back edges are stacked by how far they reach, the shortest innermost.
  const backs = edges
    .map((_, at) => at)
    .filter((at) => back[at] && portOut.has(at))
    .sort(
      (a, b) =>
        Math.abs(layer[edges[a]!.from]! - layer[edges[a]!.to]!) -
          Math.abs(layer[edges[b]!.from]! - layer[edges[b]!.to]!) || a - b,
    );

  // Where a node's layer ends: a line that turns to run round the outside
  // turns past it, so it clears a longer box beside the one it leaves.
  const layerEnd = (node: number) =>
    Math.max(...layers[layer[node]!]!.map((each) => box[each]!.u + box[each]!.a));

  type Line = { uv: [number, number][]; label: [number, number] };
  const lines = new Map<number, Line>();
  edges.forEach((edge, at) => {
    if (!portOut.has(at)) return;
    const a = box[edge.from]!;
    const b = box[edge.to]!;
    const start: [number, number] = [a.u + a.a, portOut.get(at)!];
    const end: [number, number] = [b.u, portIn.get(at)!];
    if (back[at]) {
      const rank = backs.indexOf(at);
      const channel = maxV + 24 + 22 * rank;
      const leave = layerEnd(edge.from) + 14 + 8 * rank;
      const enter = end[0] - 14 - 8 * rank;
      lines.set(at, {
        uv: [start, [leave, start[1]], [leave, channel], [enter, channel], [enter, end[1]], end],
        label: [2, 3],
      });
      return;
    }
    const skipped = layers.slice(layer[edge.from]! + 1, layer[edge.to]!).flat();
    if (skipped.length > 0) {
      const toScreen = (p: [number, number]): Point =>
        horizontal ? { x: p[0], y: p[1] } : { x: p[1], y: p[0] };
      const hit = skipped.some((node) =>
        crosses(
          toScreen(start),
          toScreen(end),
          horizontal
            ? {
                x: box[node]!.u - 6,
                y: box[node]!.v - 6,
                w: box[node]!.a + 12,
                h: box[node]!.c + 12,
              }
            : {
                x: box[node]!.v - 6,
                y: box[node]!.u - 6,
                w: box[node]!.c + 12,
                h: box[node]!.a + 12,
              },
        ),
      );
      if (hit) {
        const top = Math.min(...skipped.map((node) => box[node]!.v)) - 18;
        const bottom = Math.max(...skipped.map((node) => box[node]!.v + box[node]!.c)) + 18;
        const channel =
          Math.abs((start[1] + end[1]) / 2 - top) <= Math.abs(bottom - (start[1] + end[1]) / 2)
            ? top
            : bottom;
        const leave = layerEnd(edge.from) + 16;
        const enter = end[0] - 16;
        lines.set(at, {
          uv: [start, [leave, start[1]], [leave, channel], [enter, channel], [enter, end[1]], end],
          label: [2, 3],
        });
        return;
      }
    }
    lines.set(at, { uv: [start, end], label: [0, 1] });
  });

  // To the screen, and the box round all of it.
  const screen = (p: [number, number]): Point =>
    horizontal ? { x: p[0], y: p[1] } : { x: p[1], y: p[0] };
  const rects: Rect[] = box.map((each) =>
    horizontal
      ? { x: each.u, y: each.v, w: each.a, h: each.c }
      : { x: each.v, y: each.u, w: each.c, h: each.a },
  );
  const placed: PlacedEdge[] = [];
  const extent = { minX: 0, minY: 0, maxX: 0, maxY: 0 };
  const grow = (x: number, y: number) => {
    extent.minX = Math.min(extent.minX, x);
    extent.minY = Math.min(extent.minY, y);
    extent.maxX = Math.max(extent.maxX, x);
    extent.maxY = Math.max(extent.maxY, y);
  };
  for (const r of rects) {
    grow(r.x, r.y);
    grow(r.x + r.w, r.y + r.h);
  }
  edges.forEach((edge, at) => {
    const line = lines.get(at);
    if (!line) return;
    const points = line.uv.map(screen);
    const [i, j] = line.label;
    // A label beside the channel a back edge runs down is kept narrow.
    const label = labelFor(
      edge.label,
      points[i!]!,
      points[j!]!,
      !horizontal && back[at] ? BESIDE_CHARS : LABEL_CHARS,
    );
    const last = points[points.length - 1]!;
    const before = points[points.length - 2]!;
    for (const p of points) grow(p.x, p.y);
    if (label) {
      const wide = Math.max(...label.lines.map((each) => each.length)) * LABEL_CHAR_WIDTH;
      const left = label.anchor === "middle" ? label.x - wide / 2 : label.x;
      grow(left, label.y - LABEL_LINE);
      grow(left + wide, label.y + (label.lines.length - 1) * LABEL_LINE + 4);
    }
    placed.push({
      points,
      angle: (Math.atan2(last.y - before.y, last.x - before.x) * 180) / Math.PI,
      ...(label ? { label } : {}),
      back: back[at] === true,
    });
  });
  const dx = PAD - extent.minX;
  const dy = PAD - extent.minY;
  const shift = (p: Point): Point => ({ x: p.x + dx, y: p.y + dy });
  return {
    width: Math.ceil(extent.maxX - extent.minX + 2 * PAD),
    height: Math.ceil(extent.maxY - extent.minY + 2 * PAD),
    horizontal,
    nodes: rects.map((r) => ({ ...r, x: r.x + dx, y: r.y + dy })),
    edges: placed.map((edge) => ({
      ...edge,
      points: edge.points.map(shift),
      ...(edge.label
        ? { label: { ...edge.label, x: edge.label.x + dx, y: edge.label.y + dy } }
        : {}),
    })),
  };
}

/** A graph's data as the layout reads it. */
export type GraphIn = {
  nodes: { title: string; note?: string; tone?: string }[];
  edges: EdgeIn[];
};

const BOX_WIDTH = 164;

/** The picture of a graph in `room` pixels: layers left to right when that
 *  fits, else top to bottom with boxes as wide as the room allows (never
 *  under 120, where it scrolls). Room 0 is a width not measured yet. */
export function arrangeGraph(data: GraphIn, room: number): Geometry {
  const sized = (width: number) =>
    data.nodes.map((node) => ({
      w: width,
      h: boxHeight({ ...node, mark: node.tone === "new" }, width),
    }));
  const across = layoutGraph(data.nodes.length, data.edges, sized(BOX_WIDTH), true);
  if (room > 0 && across.width <= room) return across;
  const { layers, back } = layerGraph(data.nodes.length, data.edges);
  const widest = Math.max(1, ...layers.map((nodes) => nodes.length));
  const channels = back.filter(Boolean).length;
  // The channels back edges run down, and the room for their labels.
  const labelled = data.edges.some((edge, at) => back[at] && edge.label?.trim());
  const outside = channels > 0 ? 40 + 22 * channels + (labelled ? 80 : 0) : 0;
  const free = room - 20 - (widest - 1) * 24 - outside;
  const width = room > 0 ? Math.min(200, Math.max(120, Math.floor(free / widest))) : 172;
  return layoutGraph(data.nodes.length, data.edges, sized(width), false);
}
