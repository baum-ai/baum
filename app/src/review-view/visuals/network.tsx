import { useMemo, useState, useLayoutEffect, useRef, type CSSProperties } from "react";
import type { GraphData, GraphEdge } from "../model";
import {
  edgePath,
  graphLayouts,
  arrangeGraph,
  type BoxSize,
  type Geometry,
  type Rect,
} from "../graph-layout";
import { Mark, Text, useRoom } from "./common";
import "./network.css";

const place = (r: Rect): CSSProperties => ({ left: r.x, top: r.y, width: r.w, height: r.h });

// Let the browser typeset each string at reading size. Feed its real
// line breaks into the layout, including the space for an edge label.
function useSizes(data: GraphData) {
  const ref = useRef<HTMLDivElement>(null);
  const [sizes, set] = useState<BoxSize[]>([]);
  useLayoutEffect(() => {
    const root = ref.current;
    if (!root) return;
    const nodes = Array.from(root.querySelectorAll<HTMLElement>(":scope > div > span"));
    const measure = () => {
      // Leave a pixel for fractional metrics. Rounding down can add a line.
      const next = nodes.map((el) => ({ w: el.offsetWidth + 1, h: el.offsetHeight + 1 }));
      if (!nodes[0]?.offsetWidth) return;
      set((old) =>
        next.length === old.length &&
        next.every(({ w, h }, i) => w === old[i]?.w && h === old[i]?.h)
          ? old
          : next,
      );
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    for (const node of nodes) observer.observe(node);
    return () => observer.disconnect();
  }, [data]);
  return { ref, sizes };
}

function Link({
  edge: e,
  data,
  at,
  follow,
}: {
  edge: GraphEdge;
  data: GraphData;
  at: number;
  follow: (i: number) => void;
}) {
  const incoming = e.to === at;
  const other = incoming ? e.from : e.to;
  return (
    <button type="button" className="net-link" onClick={() => follow(other)} data-tone={e.tone}>
      <span aria-hidden="true" className="net-link-symbol">
        {incoming ? "←" : "→"}
      </span>
      <span className="net-link-label">
        <span className="sr-only">{incoming ? "From " : "To "}</span>
        <Text>{data.nodes[other]!.title}</Text>
        {e.label ? (
          <span className="net-description">
            <Text>{e.label}</Text>
          </span>
        ) : null}
      </span>
    </button>
  );
}

function Inspector({
  data,
  at,
  follow,
}: {
  data: GraphData;
  at: number;
  follow: (i: number) => void;
}) {
  const node = data.nodes[at]!;
  const incident = data.edges.filter((e) => e.from === at || e.to === at);
  return (
    <div className="net-inspector" aria-live="polite">
      <div className="net-name">
        <Text>{node.title}</Text> <Mark tone={node.tone} />
      </div>
      {node.note ? (
        <div className="net-note">
          <Text>{node.note}</Text>
        </div>
      ) : null}
      <div className="net-links">
        {incident.map((edge, i) => (
          <Link key={i} edge={edge} data={data} at={at} follow={follow} />
        ))}
      </div>
    </div>
  );
}

function MapView({
  data,
  g,
  selected,
  highlight,
  select,
  point,
}: {
  data: GraphData;
  g: Geometry;
  selected: number | null;
  highlight: number | null;
  select: (i: number) => void;
  point: (i: number | null) => void;
}) {
  const { nodes, edges } = data;
  return (
    <div
      data-graph={g.horizontal ? "across" : "down"}
      className="net-drawing"
      style={{ width: g.width, height: g.height }}
    >
      <svg width={g.width} height={g.height} aria-hidden="true">
        {g.edges.map(({ at, points, back, angle }) => {
          const e = edges[at]!;
          const tip = points.at(-1)!;
          const hot = highlight === e.from || highlight === e.to;
          return (
            <g
              key={at}
              data-edge={e.from + ":" + e.to}
              data-tone={e.tone}
              data-back={back || undefined}
              data-active={hot || undefined}
              data-quiet={(highlight !== null && !hot) || undefined}
            >
              <path d={edgePath(points)} strokeDasharray={e.dashed ? "5 4" : undefined} />
              <path
                d="M-7 -4 L0 0 L-7 4"
                transform={"translate(" + tip.x + "," + tip.y + ") rotate(" + angle + ")"}
              />
            </g>
          );
        })}
      </svg>
      {g.edges.map(({ at, label }) => {
        const e = edges[at]!;
        return label ? (
          <div
            key={at}
            style={place(label.box)}
            className="net-label"
            aria-hidden="true"
            data-tone={e.tone}
            data-active={highlight === e.from || highlight === e.to || undefined}
          >
            <Text>{e.label ?? ""}</Text>
          </div>
        ) : null;
      })}
      {nodes.map((node, i) => (
        <button
          key={i}
          type="button"
          style={place(g.nodes[i]!)}
          className="net-node"
          data-node={i}
          data-tone={node.tone}
          onMouseEnter={() => point(i)}
          onMouseLeave={() => point(null)}
          onFocus={() => point(i)}
          onBlur={() => point(null)}
          aria-pressed={i === selected}
          onClick={() => select(i)}
        >
          <Text>{node.title}</Text>
          <span className="sr-only">
            {node.tone === "new" ? " New" : ""}
            {node.note ? " · " + node.note : ""}
          </span>
        </button>
      ))}
    </div>
  );
}

function TextGraph({ data }: { data: GraphData }) {
  return (
    <div className="net-list">
      {data.nodes.map((node, at) => (
        <div className="net-list-item" key={at}>
          <div>
            <div className="net-name">
              <Text>{node.title}</Text> <Mark tone={node.tone} />
            </div>
            {node.note ? (
              <div className="net-description">
                <Text>{node.note}</Text>
              </div>
            ) : null}
          </div>
          <div>
            {data.edges.map((edge, i) =>
              edge.from === at ? (
                <div key={i} data-tone={edge.tone} className="net-row">
                  <span>
                    {edge.label ? <Text>{edge.label}</Text> : null} <Mark tone={edge.tone} />
                    {edge.dashed ? <span className="sr-only"> Side path</span> : null}
                  </span>
                  <span className="net-link-symbol" aria-hidden="true">
                    {edge.dashed ? "⇢" : "→"}
                  </span>
                  <span>
                    <span className="sr-only">To </span>
                    <Text>{data.nodes[edge.to]!.title}</Text>
                  </span>
                </div>
              ) : null,
            )}
          </div>
        </div>
      ))}
    </div>
  );
}

function junction({ nodes, edges }: GraphData) {
  const degree = nodes.map(() => 0);
  for (const e of edges) {
    degree[e.from]!++;
    degree[e.to]!++;
  }
  return degree.indexOf(Math.max(...degree));
}

const readableScale = 0.84;
const fitHeight = 540;

export function Network({ data }: { data: GraphData }) {
  const { nodes, edges } = data;
  const { ref, width } = useRoom();
  const measure = useSizes(data);
  const [showList, change] = useState<boolean | null>(null);
  const [selected, pick] = useState<number | null>(null);
  const options = useMemo(() => graphLayouts(data, measure.sizes), [data, measure.sizes]);
  const g = arrangeGraph(options, width || 600);
  // A small reduction keeps a graph readable in a split pane. At a
  // larger reduction start with the list, unless already exploring it.
  const [fit, setFit] = useState<boolean | null>(null);
  const ratio = width > 0 ? Math.min(1, width / g.width) : 1;
  const list = showList ?? (selected === null && ratio < readableScale);
  const scale =
    fit === true
      ? Math.min(ratio, fitHeight / g.height)
      : fit === false
        ? 1
        : ratio >= readableScale
          ? ratio
          : 1;
  const canFit = ratio < 1 || g.height > fitHeight;
  const side = g.height * scale >= 310 && width >= g.width * scale + 280;
  const active = selected !== null && nodes[selected] ? selected : null;
  const [hover, point] = useState<number | null>(null);
  const current = hover ?? active;
  const inspect = active ?? (side ? junction(data) : null);
  const follow = (i: number) => {
    pick(i);
    const next = ref.current?.querySelector<HTMLButtonElement>(`button[data-node="${i}"]`);
    next?.focus({ preventScroll: true });
    next?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  };
  return (
    <div ref={ref} className="viz network">
      <div aria-hidden="true" className="net-measure" ref={measure.ref}>
        {["normal", "roomy", "tight"].map((size) => (
          <div key={size} className={size}>
            {nodes.map((node, i) => (
              <span key={i} className="net-node">
                <Text>{node.title}</Text>
              </span>
            ))}
            {edges.map((edge, i) => (
              <span key={"edge" + i} className="net-label">
                <Text>{edge.label ?? ""}</Text>
              </span>
            ))}
          </div>
        ))}
      </div>
      <div className="viz-actions">
        <span className="net-keys">
          {!list && (nodes.some((n) => n.tone === "new") || edges.some((e) => e.tone === "new")) ? (
            <span>
              <span className="net-new" />
              New
            </span>
          ) : null}
          {list ? (
            <span>By source</span>
          ) : edges.some((e) => e.dashed) ? (
            <span>
              <span className="net-dashed" />
              Side path
            </span>
          ) : null}
        </span>
        <div className="flex items-center gap-4">
          {!list && canFit ? (
            <button type="button" className="viz-link" onClick={() => setFit(scale === 1)}>
              {scale < 1 ? "Actual size" : "Fit graph"}
            </button>
          ) : null}
          <button
            type="button"
            className="viz-link"
            aria-pressed={list}
            onClick={() => {
              if (list && ratio < readableScale && fit === null) setFit(true);
              change(!list);
            }}
          >
            {list ? "Show diagram" : "All details"}
          </button>
        </div>
      </div>
      {list ? (
        <TextGraph data={data} />
      ) : (
        <>
          <div
            className="net-pair"
            data-side={side || undefined}
            style={{
              gridTemplateColumns: side
                ? "minmax(" + Math.ceil(g.width * scale) + "px,1fr) minmax(254px,35%)"
                : "minmax(0,1fr)",
            }}
          >
            <div className="net-plane">
              <div
                className="net-frame"
                style={{ width: Math.ceil(g.width * scale), height: Math.ceil(g.height * scale) }}
              >
                <div
                  style={{
                    transform: `scale(${scale})`,
                    transformOrigin: "top left",
                    width: g.width,
                  }}
                >
                  <MapView
                    g={g}
                    data={data}
                    selected={inspect}
                    highlight={current}
                    select={(i) => pick(active === i ? null : i)}
                    point={point}
                  />
                </div>
              </div>
            </div>
            {inspect !== null ? (
              <Inspector data={data} at={inspect} follow={follow} />
            ) : (
              <div className="net-tip">
                {current !== null && nodes[current]?.note ? (
                  <>
                    <strong>
                      <Text>{nodes[current]!.title}</Text>{" "}
                    </strong>
                    <Text>{nodes[current]!.note!}</Text>
                  </>
                ) : (
                  "Select a node to follow its connections"
                )}
              </div>
            )}
          </div>
          <ul className="sr-only">
            {edges.map((e, i) => (
              <li key={i}>
                {nodes[e.from]!.title} to {nodes[e.to]!.title}
                {e.label ? ": " + e.label : ""}
                {e.dashed ? ", side path" : ""}
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
