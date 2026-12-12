import { useLayoutEffect, useRef, useState, type CSSProperties } from "react";
import { ChevronDownIcon } from "@baum/viewer/components/icons";
import type { FlowStep, PathBand } from "../model";
import { Mark, ordinal, Text } from "./common";
import { branchOffsets, type Branch, type MapData } from "./routes";
import "./routes.css";

function Connectors({ branches, active }: { branches: Branch[]; active: number | null }) {
  const canvas = useRef<SVGSVGElement>(null);
  const [lines, draw] = useState<string[]>([]);
  useLayoutEffect(() => {
    const svg = canvas.current;
    const node = svg?.parentElement;
    if (!node || !svg) return;
    const heads = Array.from(node.querySelectorAll<HTMLElement>("[data-station]"));
    const ends = Array.from(node.querySelectorAll<HTMLElement>("[data-diversion]"));
    const cards = ends.map((end) => end.parentElement!);
    const last = cards.at(-1);
    const list = last?.parentElement;
    if (!last || !list) return;
    const measure = () => {
      // On a stacked path the outcomes flow under the main steps.
      if (!svg.getBoundingClientRect().width) {
        for (const card of cards) card.style.translate = "";
        return;
      }
      const box = node.getBoundingClientRect();
      const column = list.getBoundingClientRect();
      const top = column.top - box.top;
      // Translations don't affect offsetTop, so remeasuring never
      // includes the previous shift. Read all the boxes before writing.
      const points = branches.map(({ from }, i) => {
        const a = heads[from - 1]!.getBoundingClientRect();
        const card = cards[i]!;
        const end = ends[i]!;
        return {
          x1: a.right - box.left + 4,
          x2: card.getBoundingClientRect().left - box.left - 5,
          y1: a.top - box.top + a.height / 2,
          y2: top + card.offsetTop + end.offsetTop + end.offsetHeight / 2,
        };
      });
      const shifts = branchOffsets(
        points.map(({ y1, y2 }) => y1 - y2),
        Math.floor(column.height - last.offsetTop - last.getBoundingClientRect().height),
      );
      const routes = points.map(({ x1, x2, y1, y2 }, i) => {
        const shift = shifts[i]!;
        cards[i]!.style.translate = shift ? `0 ${shift}px` : "";
        const y = y2 + shift;
        const dx = (x2 - x1) * 0.52;
        return `M${x1} ${y1}C${x1 + dx} ${y1} ${x2 - dx} ${y} ${x2} ${y}m-4 -4 4 4-4 4`;
      });
      draw((old) =>
        old.length === routes.length && old.every((v, i) => v === routes[i]) ? old : routes,
      );
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    // Watch the rows too: two wrapping labels can trade a line while
    // the space the diagram occupies stays exactly the same.
    for (const el of [node, svg, ...heads, ...ends, ...node.querySelectorAll<HTMLElement>("li")])
      observer.observe(el);
    return () => observer.disconnect();
  }, [branches]);
  return (
    <svg ref={canvas} className="route-wires" aria-hidden="true">
      {lines.map(
        (line, i) =>
          line && (
            <path key={i} d={line} data-current={active === branches[i]?.from || undefined} />
          ),
      )}
    </svg>
  );
}

// The horizontal path and its vertical layout share one open station.
type Selection = { at: number | null; select: (at: number | null) => void };

function Step({
  step,
  position,
  all,
  branch = false,
  selection,
}: {
  step: FlowStep;
  position?: number;
  all: boolean;
  branch?: boolean;
  selection?: Selection;
}) {
  const [expanded, show] = useState(false);
  const more = step.more?.trim();
  const open = all || (selection ? selection.at === position : expanded);
  const toggle = () => {
    if (selection && position !== undefined) selection.select(open ? null : position);
    else show(!expanded);
  };
  const title = (
    <>
      {position !== undefined && (
        <span className="route-number" aria-hidden="true">
          {ordinal(position)}
        </span>
      )}
      <span className="route-label">
        <span className="route-name">
          <Text>{step.title}</Text>
          <Mark tone={step.tone} />
        </span>
        {step.note && (
          <span className="route-note">
            <Text>{step.note}</Text>
          </span>
        )}
      </span>
      {more && !all && <ChevronDownIcon aria-hidden="true" className="route-expand" />}
    </>
  );
  const attrs = {
    "data-tone": step.tone,
    "data-station": branch ? undefined : position,
    className: "route-step",
  };
  return (
    <>
      {more && !all ? (
        <button type="button" {...attrs} aria-expanded={open} onClick={toggle}>
          {title}
        </button>
      ) : (
        <div {...attrs}>{title}</div>
      )}
      {more && open && (
        <div className="route-more">
          <Text>{more}</Text>
        </div>
      )}
    </>
  );
}

function BranchEnd({ branch, all, target }: { branch: Branch; all: boolean; target?: string }) {
  const { from, steps, exit, skip, label } = branch;
  return (
    <>
      <div className="route-case" data-diversion={from}>
        <span className="route-from">
          <span className="sr-only">After step </span>
          {ordinal(from)}
        </span>
        {label && <Text>{label}</Text>}
        <Mark tone={exit?.tone} />
      </div>
      {exit && (
        <>
          {exit.why && (
            <p className="route-note">
              <Text>{exit.why}</Text>
            </p>
          )}
          <p className="route-result" data-tone={exit.tone}>
            <Text>{exit.outcome}</Text>
          </p>
        </>
      )}
      {skip && (
        <>
          {skip.note && (
            <p className="route-note">
              <Text>{skip.note}</Text>
            </p>
          )}
          <p className="route-resume">
            Rejoin at {ordinal(skip.to)}
            {target && (
              <>
                {" "}
                · <Text>{target}</Text>
              </>
            )}
          </p>
        </>
      )}
      {steps.length > 0 && (
        <ol className="route-tail">
          {steps.map((step, i) => (
            <li key={i} data-join={i ? (step.join ?? "arrow") : undefined}>
              <Step key={String(all)} step={step} branch all={all} />
            </li>
          ))}
        </ol>
      )}
    </>
  );
}

export function Lane({
  lane,
  branches,
  nested = false,
  band,
  all,
  selection,
}: {
  lane: MapData["tracks"][number];
  branches: Branch[];
  nested?: boolean;
  band?: PathBand;
  selection?: Selection;
  all: boolean;
}) {
  const [hover, point] = useState<number | null>(null);
  const [focus, select] = useState<number | null>(null);
  const active = hover ?? focus;
  const preview = (n: number) => ({
    onMouseEnter: () => point(n),
    onMouseLeave: () => point(null),
    onFocus: () => select(n),
    onBlur: () => select(null),
    "data-current": active === n || undefined,
  });
  const outcomes = (items: Branch[]) => (
    <ol
      className="route-alternatives"
      aria-label="Other outcomes"
      data-parent={lane.label || "Main path"}
    >
      {items.map((branch, i) => (
        <li key={i} {...(nested ? {} : preview(branch.from))}>
          <BranchEnd
            branch={branch}
            all={all}
            target={branch.skip ? lane.steps[branch.skip.to - 1]?.title : undefined}
          />
        </li>
      ))}
    </ol>
  );
  return (
    <div
      className="route-lane"
      data-split={!!branches.length || undefined}
      data-nested={nested || undefined}
    >
      <ol
        className="route-main"
        aria-label={lane.label || "Main path"}
        style={nested ? ({ "--step-count": lane.steps.length } as CSSProperties) : undefined}
      >
        {lane.steps.map((step, i) => {
          const n = i + 1;
          const local = nested ? branches.filter((branch) => branch.from === n) : [];
          const inBand = band && band.from <= n && band.to >= n;
          return (
            <li
              key={i}
              data-in-band={inBand || undefined}
              data-join={i ? (step.join ?? "arrow") : undefined}
              {...preview(n)}
            >
              <div className="route-head">
                {band?.from === n && (
                  <span className="route-band">
                    <Text>{band.label}</Text>
                  </span>
                )}
                <Step key={String(all)} step={step} position={n} all={all} selection={selection} />
              </div>
              {local.length > 0 && outcomes(local)}
            </li>
          );
        })}
      </ol>
      {branches.length > 0 && (
        <>
          {/* All details replaces step buttons with labels. Reconnect the
              size observer to those new elements with the steps. */}
          <Connectors key={String(all)} branches={branches} active={active} />
          {!nested && outcomes(branches)}
        </>
      )}
    </div>
  );
}

function Parallel({ tracks, branches, all }: MapData & { all: boolean }) {
  return (
    <div
      className="route-tracks"
      data-count={tracks.length}
      data-forked={!!branches.length || undefined}
    >
      {tracks.map((lane, track) => (
        <section key={track} data-lane={track}>
          <h4 className="route-track-name">
            <Text>{lane.label || (track ? "Path " + (track + 1) : "Main path")}</Text>
          </h4>
          <Lane
            lane={lane}
            branches={track ? [] : branches}
            nested={track === 0 && tracks.length === 3 && !!branches.length}
            all={all}
          />
        </section>
      ))}
    </div>
  );
}

export function RouteActions({
  label,
  steps,
  legend,
  all,
  show,
  changes,
  mark,
}: {
  label: string;
  steps: FlowStep[];
  legend?: boolean;
  all: boolean;
  show: (value: boolean) => void;
  changes?: boolean;
  mark?: (value: boolean) => void;
}) {
  const hasMore = steps.some((s) => s.more?.trim());
  const added = steps.filter((s) => s.tone === "new").length;
  const mixed = added > 0 && added < steps.length;
  return (
    <div className="viz-actions">
      <span className="viz-kicker">
        <Text>{label}</Text>
        {legend && added > 0 ? (
          <span className="viz-legend route-added">{mixed ? added + " new" : "All new"}</span>
        ) : null}
      </span>
      <span className="route-actions">
        {mixed && mark && (
          <button
            className="viz-link"
            type="button"
            aria-pressed={changes}
            onClick={() => mark(!changes)}
          >
            Highlight new
          </button>
        )}
        {hasMore && (
          <button className="viz-link" type="button" aria-expanded={all} onClick={() => show(!all)}>
            {all ? "Collapse details" : "All details"}
            <ChevronDownIcon className="size-4" aria-hidden="true" />
          </button>
        )}
      </span>
    </div>
  );
}
export function Routes({ map }: { map: MapData }) {
  const [all, show] = useState(false);
  const [changes, mark] = useState(false);
  const steps = [...map.tracks, ...map.branches].flatMap((lane) => lane.steps);
  const multiple = map.tracks.length > 1;
  const first = map.tracks[0];
  if (!first) return null;
  const label = multiple
    ? map.tracks.length + " paths"
    : first.label?.trim() || (map.branches.length ? "Main path" : "Steps");
  return (
    <div className="viz">
      <div className="routes" data-changes={changes || undefined}>
        <RouteActions
          label={label}
          steps={steps}
          all={all}
          show={show}
          changes={changes}
          mark={mark}
        />
        {multiple ? (
          <Parallel {...map} all={all} />
        ) : (
          <Lane lane={first} branches={map.branches} all={all} />
        )}
      </div>
    </div>
  );
}
