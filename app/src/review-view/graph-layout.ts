/** The layered layout of a graph tile: pure and deterministic, so the same
 *  nodes and edges always draw the same picture.
 *
 *  1. A depth-first search from the nodes in index order marks the edges that
 *     point back (to a node still on the search's stack). They are laid out
 *     turned round, which makes the graph a DAG, and drawn the right way.
 *  2. dagre (Sugiyama's method) does the rest: layers by network simplex,
 *     crossings cut by ordering each layer, boxes lined up with the boxes
 *     they join (Brandes–Köpf), and a point in every layer an edge passes, so
 *     a line that skips layers has a lane of its own.
 *  3. A label is a box in the middle of its edge that dagre makes room for,
 *     so no box, other label or other lane runs over it; its own line passes
 *     behind it.
 *  4. Choose the most compact layout that keeps labels at reading size. */

import dagre from "@dagrejs/dagre";

export type EdgeIn = { from: number; to: number; label?: string; size?: { w: number; h: number } };

/** Whether an edge joins two different nodes that are there. */
function drawable(count: number, edge: EdgeIn): boolean {
  const valid = (at: number) => Number.isInteger(at) && at >= 0 && at < count;
  return valid(edge.from) && valid(edge.to) && edge.from !== edge.to;
}

/** Per edge, whether it points back: to a node still on the stack of a
 *  depth-first search from the nodes in index order, each node's edges in
 *  the order given. An edge naming a node that isn't there, or joining a
 *  node to itself, counts as back too; it is left out of the picture. */
export function backEdges(count: number, edges: EdgeIn[]): boolean[] {
  const out: number[][] = Array.from({ length: count }, () => []);
  const back = edges.map(() => false);
  edges.forEach((edge, at) => {
    if (drawable(count, edge)) out[edge.from]!.push(at);
    else back[at] = true;
  });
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
  return back;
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

/** An estimate just for the first layout, before the browser measures text. */
function boxHeight(title: string, width: number) {
  const room = Math.max(40, width - 26);
  return 20 + 22 * wrapText(title, Math.max(6, Math.floor(room / 9.2))).length;
}

// ---------- geometry ----------

export type Point = { x: number; y: number };
export type Rect = { x: number; y: number; w: number; h: number };
/** An edge's label: its lines centred on `x`, the first line's baseline at
 *  `y`, over a backing `box` that hides the line passing behind it. */
export type PlacedLabel = { lines: string[]; x: number; y: number; box: Rect };
export type PlacedEdge = {
  /** The edge's index in the graph's data. */
  at: number;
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
const LABEL_LINE = 14;
/** Generous for 12 px text, so a label's box always covers its text. */
const LABEL_CHAR_WIDTH = 6.8;
/** Room round a label's text inside its backing box. */
const LABEL_PAD_X = 4;
const LABEL_PAD_Y = 3;
/** From the top of a label line to its baseline, for 12 px text. */
const LABEL_ASCENT = 11;
const PAD = 10;

/** How far a line runs straight out of a layer, and straight into the box
 *  it points at, so the arrowhead lines up with its box. */
const LEAD_OUT = 4;
const LEAD_IN = 10;

const round = (n: number) => Math.round(n * 10) / 10;

const centreOf = (r: Rect): Point => ({ x: r.x + r.w / 2, y: r.y + r.h / 2 });

/** The points without one that repeats the point before it. */
function dedupe(points: Point[]): Point[] {
  return points.filter(
    (p, i) => i === 0 || Math.abs(p.x - points[i - 1]!.x) + Math.abs(p.y - points[i - 1]!.y) > 0.01,
  );
}

/** Between two bands, join the endpoints with a tangent parallel to
 * the layers' axis. Straight segments stay straight through the full width
 * of a label, even when the next segment has a long way to turn. */
export function edgePath(points: Point[]): string {
  const at = (p: Point) => `${round(p.x)} ${round(p.y)}`;
  if (!points.length) return "";
  const horizontal = points[0]?.y === points[1]?.y;
  let path = "M" + at(points[0]!);
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1]!,
      b = points[i]!;
    if (points.length === 2 || a.x === b.x || a.y === b.y) path += " L" + at(b);
    else {
      const x = (a.x + b.x) / 2,
        y = (a.y + b.y) / 2;
      const c = horizontal ? { x, y: a.y } : { x: a.x, y };
      const d = horizontal ? { x, y: b.y } : { x: b.x, y };
      path += " C" + at(c) + " " + at(d) + " " + at(b);
    }
  }
  return path;
}

/** The graph's boxes and lines. `sizes`: each node's box. `horizontal`:
 *  layers run left to right, else top to bottom. */
export function layoutGraph(
  count: number,
  edges: EdgeIn[],
  sizes: { w: number; h: number }[],
  horizontal: boolean,
  rankGap = 60,
  nodeGap = 28,
): Geometry {
  const back = backEdges(count, edges);
  const g = new dagre.graphlib.Graph({ multigraph: true });
  g.setGraph({
    rankdir: horizontal ? "LR" : "TB",
    // dagre halves the layer gap and gives every edge a point in a layer of
    // its own between, where its label goes: an unlabelled arrow is as long
    // as ranksep, a labelled one that plus its label.
    ranksep: rankGap,
    nodesep: nodeGap,
    edgesep: 20,
    marginx: 0,
    marginy: 0,
  });
  g.setDefaultEdgeLabel(() => ({}));
  for (let node = 0; node < count; node++)
    g.setNode(String(node), { width: sizes[node]!.w, height: sizes[node]!.h });
  const labels = edges.map((edge) =>
    edge.label?.trim() ? wrapText(edge.label, LABEL_CHARS) : undefined,
  );
  // A back edge is laid out turned round, so the graph has no cycle.
  const ends = (at: number) => {
    const edge = edges[at]!;
    return back[at] ? [String(edge.to), String(edge.from)] : [String(edge.from), String(edge.to)];
  };
  const drawn = edges.flatMap((edge, at) => (drawable(count, edge) ? [at] : []));
  for (const at of drawn) {
    const lines = labels[at];
    const [v, w] = ends(at);
    g.setEdge(
      v!,
      w!,
      {
        width: lines
          ? (edges[at]!.size?.w ??
            Math.max(...lines.map((line) => line.length)) * LABEL_CHAR_WIDTH + 2 * LABEL_PAD_X)
          : 0,
        height: lines ? (edges[at]!.size?.h ?? lines.length * LABEL_LINE + 2 * LABEL_PAD_Y) : 0,
        labelpos: "c",
        minlen: 1,
        // Keeping the forward lines straight matters more than a back one.
        weight: back[at] ? 1 : 2,
      },
      String(at),
    );
  }
  dagre.layout(g);

  const rects: Rect[] = Array.from({ length: count }, (_, node) => {
    const box = g.node(String(node));
    return { x: box.x! - box.width / 2, y: box.y! - box.height / 2, w: box.width, h: box.height };
  });

  // Along the layers' axis (u) and across it (v).
  const u = (p: Point) => (horizontal ? p.x : p.y);
  const v = (p: Point) => (horizontal ? p.y : p.x);
  const uv = (along: number, across: number): Point =>
    horizontal ? { x: along, y: across } : { x: across, y: along };
  const span = (r: Rect) =>
    horizontal
      ? { u0: r.x, u1: r.x + r.w, v0: r.y, v1: r.y + r.h }
      : { u0: r.y, u1: r.y + r.h, v0: r.x, v1: r.x + r.w };

  // Each layer's band along the axis: from the start of its longest box or
  // label to the end. dagre puts every point of a line on the centre of a
  // layer; a line crosses a band straight, so it bends only in the empty
  // gaps between bands and never clips a box or label beside it.
  const key = (along: number) => Math.round(along * 2) / 2;
  const bands = new Map<number, [number, number]>();
  const band = (centre: number, from: number, to: number) => {
    const known = bands.get(key(centre));
    bands.set(key(centre), known ? [Math.min(known[0], from), Math.max(known[1], to)] : [from, to]);
  };
  for (const r of rects) {
    const s = span(r);
    band((s.u0 + s.u1) / 2, s.u0, s.u1);
  }
  const laidOut = new Map(
    drawn.map((at) => [at, g.edge(...(ends(at) as [string, string]), String(at))]),
  );
  for (const laid of laidOut.values())
    if (laid.x !== undefined && laid.y !== undefined && laid.width && laid.height) {
      const along = horizontal ? laid.x : laid.y;
      const size = horizontal ? laid.width : laid.height;
      band(along, along - size / 2, along + size / 2);
    }
  const bandAt = (along: number) => bands.get(key(along)) ?? [along, along];

  // Where lines meet a box: out of its trailing side and into its leading
  // side, in the order of where they go next, spread along the side; a lone
  // line meets the side straight across from where it goes, if it can.
  const inner = new Map(
    drawn.map((at) => [at, (laidOut.get(at)!.points ?? []).slice(1, -1) as Point[]]),
  );
  const ports = new Map<string, number>();
  const sides = new Map<string, { at: number; toward: number }[]>();
  for (const at of drawn) {
    const [from, to] = ends(at).map(Number) as [number, number];
    const points = inner.get(at)!;
    const first = points[0] ? v(points[0]) : v(centreOf(rects[to]!));
    const last = points.at(-1) ? v(points.at(-1)!) : v(centreOf(rects[from]!));
    for (const [side, toward] of [
      [`out:${from}`, first],
      [`in:${to}`, last],
    ] as const) {
      const list = sides.get(side) ?? [];
      list.push({ at, toward });
      sides.set(side, list);
    }
  }
  for (const [side, list] of sides) {
    const s = span(rects[Number(side.split(":")[1])]!);
    const margin = Math.min(12, (s.v1 - s.v0) / 4);
    list.sort((a, b) => a.toward - b.toward || a.at - b.at);
    list.forEach(({ at, toward }, k) => {
      const across =
        list.length === 1
          ? Math.min(s.v1 - margin, Math.max(s.v0 + margin, toward))
          : s.v0 + ((s.v1 - s.v0) * (k + 1)) / (list.length + 1);
      ports.set(`${side}:${at}`, across);
    });
  }

  const placed: PlacedEdge[] = drawn.map((at) => {
    const laid = laidOut.get(at)!;
    const [from, to] = ends(at).map(Number) as [number, number];
    const out = span(rects[from]!);
    const into = span(rects[to]!);
    const start = ports.get(`out:${from}:${at}`)!;
    const end = ports.get(`in:${to}:${at}`)!;
    const startBand = bandAt((out.u0 + out.u1) / 2);
    const endBand = bandAt((into.u0 + into.u1) / 2);
    // A back edge is drawn from the far end, where its arrowhead goes.
    const [leadOut, leadIn] = back[at] ? [LEAD_IN, LEAD_OUT] : [LEAD_OUT, LEAD_IN];
    const route: Point[] = [uv(out.u1, start), uv(Math.max(out.u1, startBand[1]) + leadOut, start)];
    for (const p of inner.get(at)!) {
      const [from, to] = bandAt(u(p));
      route.push(uv(from, v(p)));
      if (to > from) route.push(uv(to, v(p)));
    }
    route.push(uv(Math.min(into.u0, endBand[0]) - leadIn, end), uv(into.u0, end));
    const points = dedupe(route);
    if (back[at]) points.reverse();
    const last = points[points.length - 1]!;
    const before = points[points.length - 2] ?? last;
    const lines = labels[at];
    const label: PlacedLabel | undefined =
      lines && laid.x !== undefined && laid.y !== undefined
        ? {
            lines,
            x: laid.x,
            y: laid.y - laid.height! / 2 + LABEL_PAD_Y + LABEL_ASCENT,
            box: {
              x: laid.x - laid.width! / 2,
              y: laid.y - laid.height! / 2,
              w: laid.width!,
              h: laid.height!,
            },
          }
        : undefined;
    return {
      at,
      points,
      angle: (Math.atan2(last.y - before.y, last.x - before.x) * 180) / Math.PI,
      ...(label ? { label } : {}),
      back: back[at] === true,
    };
  });

  // The box round all of it, and everything moved inside the padding.
  const extent = { minX: 0, minY: 0, maxX: 0, maxY: 0 };
  const grow = (r: Rect) => {
    extent.minX = Math.min(extent.minX, r.x);
    extent.minY = Math.min(extent.minY, r.y);
    extent.maxX = Math.max(extent.maxX, r.x + r.w);
    extent.maxY = Math.max(extent.maxY, r.y + r.h);
  };
  rects.forEach(grow);
  for (const edge of placed) {
    for (const p of edge.points) grow({ ...p, w: 0, h: 0 });
    if (edge.label) grow(edge.label.box);
  }
  const dx = PAD - extent.minX;
  const dy = PAD - extent.minY;
  const move = <T extends Point>(p: T): T => ({ ...p, x: p.x + dx, y: p.y + dy });
  return {
    width: Math.ceil(extent.maxX - extent.minX + 2 * PAD),
    height: Math.ceil(extent.maxY - extent.minY + 2 * PAD),
    horizontal,
    nodes: rects.map(move),
    edges: placed.map((edge) => ({
      ...edge,
      points: edge.points.map(move),
      ...(edge.label ? { label: { ...move(edge.label), box: move(edge.label.box) } } : {}),
    })),
  };
}

/** A graph's data as the layout reads it. */
export type GraphIn = {
  nodes: { title: string; note?: string; tone?: string }[];
  edges: EdgeIn[];
};

export type BoxSize = { w: number; h: number };

/** Lay out a set of measured labels along both axes. Extra separation
 * at a junction keeps the arrow tips distinct. For the first paint the
 * page has no measurements yet, so reserve space for the title. */
function candidates({ nodes, edges }: GraphIn, sizes: BoxSize[], tight = false) {
  const degree = nodes.map((_, n) =>
    Math.max(edges.filter((e) => e.from === n).length, edges.filter((e) => e.to === n).length),
  );
  const busy = degree.some((n) => n >= 4);
  const boxes = nodes.map((node, i) => sizes[i] ?? { w: 132, h: boxHeight(node.title, 132) });
  const links = edges.map((e, i) => ({ ...e, size: sizes[nodes.length + i] }));
  return [false, true].map((horizontal) =>
    layoutGraph(
      nodes.length,
      links,
      boxes.map(({ w, h }, i) => ({
        w,
        h: horizontal ? Math.max(h, 12 * (1 + degree[i]!)) : h,
      })),
      horizontal,
      horizontal ? (tight ? 38 : 50) : 36 + (busy ? 22 : 0),
      tight ? 18 : 28,
    ),
  );
}

/** Measurements come from several sample widths in the same order as
 * the drawing, nodes first and then arrow captions. Resizing the pane
 * can reuse the layouts without calling dagre on every frame. */
export function graphLayouts(data: GraphIn, sizes: BoxSize[] = []) {
  const n = data.nodes.length + data.edges.length;
  const options = candidates(data, sizes);
  if (sizes.length >= 2 * n) options.push(...candidates(data, sizes.slice(n)));
  if (sizes.length >= 3 * n) options.push(...candidates(data, sizes.slice(2 * n), true));
  return options;
}

/** Choose the shortest drawing that fits. When none fits, return the
 * narrowest drawing so the page can offer it at a readable size. */
export function arrangeGraph(options: Geometry[], width: number) {
  return options.reduce((a, b) => {
    const extraA = Math.max(0, a.width - width);
    const extraB = Math.max(0, b.width - width);
    if (extraA !== extraB) return extraA < extraB ? a : b;
    return a.height <= b.height ? a : b;
  });
}
