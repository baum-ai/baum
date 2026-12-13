import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import "./mermaid.css";
import type { MermaidData } from "./model";
import { isRecord, isString } from "../tiles/types";

/** A mermaid tile: a diagram in Mermaid's language, drawn by Mermaid in the
 *  app's theme. The daemon took the diagram's own styling out (a theme,
 *  classDef, style, %%{init}%%), so its colours are the app's: the theme's
 *  tokens become Mermaid's theme variables, and the tone classes a node may
 *  carry (`new`, `good`, `bad`, `muted`, `missing`) are styled in
 *  mermaid.css. Mermaid is loaded the first time a diagram is drawn. */

type Mermaid = typeof import("mermaid")["default"];

let loaded: Promise<Mermaid> | undefined;
/** Mermaid, loaded once, on first use: it is large and most pages draw none. */
export const loadMermaid = (): Promise<Mermaid> =>
  (loaded ??= import("mermaid").then((module) => module.default));

export function validMermaid(data: unknown): data is MermaidData {
  return isRecord(data) && isString(data.mermaid) && data.mermaid.trim() !== "";
}

/** Mermaid's theme variables, each the CSS colour it takes. Mermaid works
 *  out the rest from these, so every colour it needs is one of the theme's;
 *  the scales (a mindmap's branches, a pie's slices) take the chart series,
 *  faint where text is written on them. */
const COLOURS: Record<string, string> = {
  background: "var(--surface-card)",
  mainBkg: "var(--surface-card)",
  primaryColor: "var(--surface-card)",
  primaryTextColor: "var(--text-primary)",
  primaryBorderColor: "var(--border-strong)",
  secondaryColor: "var(--surface-sunken)",
  secondaryTextColor: "var(--text-primary)",
  secondaryBorderColor: "var(--border-default)",
  tertiaryColor: "var(--surface-sunken)",
  tertiaryTextColor: "var(--text-primary)",
  tertiaryBorderColor: "var(--border-default)",
  nodeBorder: "var(--border-strong)",
  nodeTextColor: "var(--text-primary)",
  textColor: "var(--text-secondary)",
  titleColor: "var(--text-primary)",
  lineColor: "var(--text-tertiary)",
  defaultLinkColor: "var(--text-tertiary)",
  edgeLabelBackground: "var(--surface-card)",
  clusterBkg: "var(--surface-sunken)",
  clusterBorder: "var(--border-default)",
  noteBkgColor: "var(--status-caution-bg)",
  noteTextColor: "var(--text-primary)",
  noteBorderColor: "var(--status-caution)",
  actorBkg: "var(--surface-card)",
  actorBorder: "var(--border-strong)",
  actorTextColor: "var(--text-primary)",
  actorLineColor: "var(--border-default)",
  signalColor: "var(--text-secondary)",
  signalTextColor: "var(--text-primary)",
  labelBoxBkgColor: "var(--surface-sunken)",
  labelBoxBorderColor: "var(--border-default)",
  labelTextColor: "var(--text-primary)",
  loopTextColor: "var(--text-secondary)",
  activationBkgColor: "var(--surface-sunken)",
  activationBorderColor: "var(--border-strong)",
  sequenceNumberColor: "var(--text-inverse)",
  labelColor: "var(--text-primary)",
  altBackground: "var(--surface-sunken)",
  errorBkgColor: "var(--status-critical-bg)",
  errorTextColor: "var(--status-critical)",
  pieTitleTextColor: "var(--text-primary)",
  pieSectionTextColor: "var(--text-primary)",
  pieLegendTextColor: "var(--text-secondary)",
  pieStrokeColor: "var(--surface-card)",
  pieOuterStrokeColor: "var(--border-default)",
  taskTextColor: "var(--text-primary)",
  taskTextDarkColor: "var(--text-primary)",
  taskTextOutsideColor: "var(--text-primary)",
  taskBkgColor: "var(--surface-sunken)",
  taskBorderColor: "var(--border-strong)",
  doneTaskBkgColor: "var(--status-positive-bg)",
  doneTaskBorderColor: "var(--status-positive)",
  activeTaskBkgColor: "var(--status-info-bg)",
  activeTaskBorderColor: "var(--status-info)",
  critBkgColor: "var(--status-critical-bg)",
  critBorderColor: "var(--status-critical)",
  todayLineColor: "var(--status-critical)",
  gridColor: "var(--border-default)",
  commitLabelColor: "var(--text-primary)",
  commitLabelBackground: "var(--surface-card)",
  tagLabelColor: "var(--text-primary)",
  tagLabelBackground: "var(--surface-sunken)",
};
const SERIES = 8;
for (let at = 0; at < 12; at += 1) {
  const series = `var(--data-${(at % SERIES) + 1})`;
  if (at < SERIES) {
    COLOURS[`git${at}`] = series;
    COLOURS[`gitBranchLabel${at}`] = "var(--text-primary)";
    COLOURS[`actor${at}`] = series;
  }
  COLOURS[`pie${at + 1}`] = `color-mix(in srgb, ${series} 54%, var(--surface-card))`;
  COLOURS[`cScale${at}`] = `color-mix(in srgb, ${series} 16%, var(--surface-card))`;
  COLOURS[`cScaleLabel${at}`] = "var(--text-primary)";
  COLOURS[`cScalePeer${at}`] = series;
}

/** Mermaid's theme variables for the theme where `at` is drawn, each colour
 *  as Mermaid can read it (hex): resolved where the diagram is
 *  drawn, so a custom theme's tokens and a preview's scope apply. */
function themeVariables(at: HTMLElement, dark: boolean) {
  const probe = document.createElement("span");
  probe.hidden = true;
  at.append(probe);
  const canvas = document.createElement("canvas");
  canvas.width = 1;
  canvas.height = 1;
  const paint = canvas.getContext("2d", { willReadFrequently: true });
  const out: Record<string, string> = {};
  for (const [name, colour] of Object.entries(COLOURS)) {
    probe.style.color = colour;
    const computed = getComputedStyle(probe).color;
    if (!paint) {
      out[name] = computed;
      continue;
    }
    // The computed colour may be color(srgb …), which Mermaid cannot read:
    // painted, it is plain RGBA, written as hex with its alpha only when it
    // has one.
    paint.clearRect(0, 0, 1, 1);
    paint.fillStyle = computed;
    paint.fillRect(0, 0, 1, 1);
    const bytes = [...paint.getImageData(0, 0, 1, 1).data];
    if (bytes[3] === 255) bytes.pop();
    out[name] = `#${bytes.map((byte) => byte.toString(16).padStart(2, "0")).join("")}`;
  }
  probe.remove();
  // These renderers read their own nested variables and otherwise
  // fall back to fixed colours, even with a dark base.
  return {
    ...out,
    darkMode: dark,
    fontFamily: getComputedStyle(at).fontFamily,
    fontSize: "13px",
    packet: {
      byteFontSize: "12px",
      labelFontSize: "13px",
      startByteColor: out.textColor,
      endByteColor: out.textColor,
      labelColor: out.primaryTextColor,
      titleColor: out.primaryTextColor,
      blockStrokeColor: out.primaryBorderColor,
      blockFillColor: out.secondaryColor,
    },
    xyChart: {
      plotColorPalette: Array.from({ length: SERIES }, (_, i) => out[`cScalePeer${i}`]).join(","),
    },
    radar: { graticuleColor: out.primaryBorderColor, graticuleOpacity: 0.06, curveOpacity: 0.28 },
  };
}

/** What the theme depends on: the root's base and its inline tokens (a
 *  custom theme's colours, applied by theme.ts). */
const themeKey = () =>
  `${document.documentElement.dataset.theme ?? ""}|${document.documentElement.style.cssText}`;
function watchRoot(changed: () => void) {
  const observer = new MutationObserver(changed);
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ["data-theme", "style"],
  });
  return () => observer.disconnect();
}

const resolved = new Map<string, ReturnType<typeof themeVariables>>();
/** The theme variables where `at` is, resolved once per theme (each resolve
 *  reads every colour back): the page's, or a theme preview's scope, whose
 *  colours are its base and the tokens set on it (theme.ts themeScope). */
function pageVariables(at: HTMLElement, dark: boolean) {
  const scope = at.closest("[data-theme-scope]");
  const key = [
    themeKey(),
    dark,
    scope ? `${scope.getAttribute("data-theme")}|${scope.getAttribute("style")}` : "",
  ].join("|");
  let variables = resolved.get(key);
  if (!variables) {
    // A few themes at a time: the page's, and those a settings page previews.
    if (resolved.size >= 16) resolved.clear();
    variables = themeVariables(at, dark);
    resolved.set(key, variables);
  }
  return variables;
}

let drawn = 0;
/** Mermaid's settings are global: draws run one at a time, each with its own. */
let queue: Promise<unknown> = Promise.resolve();

/** Mermaid measures its scratch drawing under the page body. Flexible
 * charts should start at the width of their reading column. Keep room
 * for labels before applying the tile's usual shrink-to-fit rule. */
function chartSizes(room: number) {
  const width = Math.max(600, Math.min(960, room || 700));
  // Radar adds a 50 px margin on each side.
  const radarSize = Math.min(600, width - 100);
  return {
    gantt: { useWidth: width, fontSize: 13, sectionFontSize: 13, barHeight: 26, barGap: 6 },
    // Packets use 32 bits per row, with a 1 px stroke on either side.
    packet: { bitWidth: Math.round((width - 2) / 32), paddingX: 4, paddingY: 8 },
    journey: { leftMargin: 110, taskMargin: 20, diagramMarginX: 20 },
    timeline: { padding: 12 },
    xyChart: { width, height: Math.round(width * 0.62) },
    radar: { width: radarSize, height: radarSize },
    // Mermaid expresses tree map dimensions in tens of pixels.
    treemap: { nodeWidth: Math.floor(width / 10), nodeHeight: 40 },
  };
}

/** Draws a diagram to SVG markup, in the theme where `at` is. */
export function drawMermaid(source: string, at: HTMLElement): Promise<string> {
  const dark = at.closest("[data-theme]")?.getAttribute("data-theme") === "dark";
  const variables = pageVariables(at, dark);
  const id = `mermaid-tile-${(drawn += 1)}`;
  const run = queue.then(async () => {
    const mermaid = await loadMermaid();
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      theme: "base",
      look: "classic",
      darkMode: dark,
      fontFamily: variables.fontFamily,
      themeVariables: variables,
      ...chartSizes(at.clientWidth),
    });
    try {
      const { svg } = await mermaid.render(id, source);
      return svg;
    } finally {
      // A failed draw can leave its scratch element on the page.
      document.getElementById(`d${id}`)?.remove();
    }
  });
  queue = run.catch(() => undefined);
  return run;
}

/** A few charts write their own colours into the SVG. Keep the shapes
 * and links, and theme their paint. */
function themeDrawing(svg: SVGSVGElement) {
  const kind = svg.getAttribute("aria-roledescription");
  if (kind === "radar") {
    // Radar reuses the pale node backgrounds as its series colours.
    // Match each line to its legend using the full chart palette.
    for (const mark of svg.querySelectorAll<SVGElement>(
      '[class^="radarCurve-"], [class^="radarLegendBox-"]',
    )) {
      const series = Number(mark.getAttribute("class")!.split("-")[1]);
      const paint = `var(--data-${(series % SERIES) + 1})`;
      mark.style.fill = paint;
      mark.style.stroke = paint;
      if (mark.localName === "rect") mark.style.fillOpacity = "1";
    }
  }
  if (kind === "c4") {
    // C4 writes !important inline, even on the text. Let mermaid.css
    // style these elements without losing their other inline properties.
    for (const el of svg.querySelectorAll<SVGElement>(".c4-shape [style]")) {
      for (const prop of ["fill", "stroke", "color"]) {
        if (el.style.getPropertyPriority(prop) && el.style.getPropertyValue(prop) !== "none")
          el.style.removeProperty(prop);
      }
    }
  }
  if (kind === "sankey") {
    // A link uses its two nodes' colours as gradient stops. Preserve the
    // correspondence and paint the labels last, above crossing links.
    const series = new Map<string, string>();
    for (const el of svg.querySelectorAll(".node rect[fill], .links stop[stop-color]")) {
      const key = el.localName === "stop" ? "stop-color" : "fill";
      const old = el.getAttribute(key)!;
      if (!series.has(old)) series.set(old, `var(--data-${(series.size % SERIES) + 1})`);
      el.setAttribute(key, series.get(old)!);
    }
    const labels = svg.querySelector(".node-labels");
    if (labels) svg.append(labels);
  }
}

/** The least a diagram is scaled to fit its tile: 13px text stays above
 *  10px. A diagram wider still scrolls in the tile. */
export const LEAST_SCALE = 0.8;

/** Packet fields are proportional to the number of bits. Widen them
 * together when a field name or its bit positions would no longer fit.
 * Keep the font size and row height unchanged. */
function fitPacket(svg: SVGSVGElement) {
  let scale = 1;
  const fields = svg.querySelectorAll<SVGRectElement>(".packetBlock");
  for (const field of fields) {
    const label = field.nextElementSibling;
    if (!(label instanceof SVGTextElement) || field.width.baseVal.value <= 0) continue;
    const start = label.nextElementSibling;
    const end = start?.nextElementSibling;
    let positions = start instanceof SVGTextElement ? start.getComputedTextLength() : 0;
    if (end instanceof SVGTextElement && end.classList.contains("end"))
      positions += end.getComputedTextLength() + 4;
    const needed = Math.max(label.getComputedTextLength() + 3, positions);
    scale = Math.max(scale, needed / field.width.baseVal.value);
  }
  if (scale === 1) return;
  svg.viewBox.baseVal.width *= scale;
  for (const field of fields) {
    field.x.baseVal.value *= scale;
    field.width.baseVal.value *= scale;
  }
  for (const label of svg.querySelectorAll<SVGTextElement>("text[x]"))
    label.x.baseVal.getItem(0).value *= scale;
}

/** A drawn SVG at its own size, centred, shrinking to fit the tile down to
 *  LEAST_SCALE. Mermaid would scale it to any width, its text with it. */
function fitted(svg: SVGSVGElement) {
  const box = svg.viewBox.baseVal;
  if (!box || box.width === 0) return;
  const kind = svg.getAttribute("aria-roledescription");
  if (kind === "c4" || kind === "radar" || kind === "journey") {
    // C4 and journeys leave wide margins. Radar puts the title at
    // the edge of the viewBox, clipping its first pixels.
    const bounds = svg.getBBox();
    if (bounds.width && bounds.height)
      svg.setAttribute(
        "viewBox",
        [bounds.x - 10, bounds.y - 10, bounds.width + 20, bounds.height + 20].join(" "),
      );
  }
  if (kind === "packet") fitPacket(svg);
  if (kind === "gantt") {
    // Dates can be wider than their interval. Keep each date next
    // to its grid line and stagger the labels that would touch.
    const ticks = Array.from(svg.querySelectorAll<SVGTextElement>(".grid .tick text"));
    const edges = ticks.map((tick) => tick.getBoundingClientRect());
    const rowHeight = 17;
    const ends: number[] = [];
    for (const [i, rect] of edges.entries()) {
      if (!rect.width) continue;
      // Sub-day ticks can repeat the same date. Keep all grid lines.
      const tick = ticks[i]!;
      const date = tick.textContent ?? "";
      if (date === ticks[i - 1]?.textContent && /^\d{4}-\d\d-\d\d$/.test(date)) {
        tick.remove();
        continue;
      }
      let row = 0;
      while (row < ends.length && ends[row]! + 6 > rect.left) row++;
      ends[row] = rect.right;
      if (row) tick.setAttribute("transform", `translate(0 ${rowHeight * row})`);
    }
    if (ends.length > 1) box.height += rowHeight * (ends.length - 1);
  }
  svg.removeAttribute("width");
  svg.removeAttribute("height");
  Object.assign(svg.style, {
    display: "block",
    margin: "0 auto",
    width: `${box.width}px`,
    maxWidth: "100%",
    minWidth: `${Math.ceil(box.width * LEAST_SCALE)}px`,
    height: "auto",
  });
}

type Drawn = { source: string; key: string } & ({ svg: string } | { error: string });

export function MermaidDiagram({ data }: { data: MermaidData }) {
  const root = useRef<HTMLDivElement>(null);
  const picture = useRef<HTMLDivElement>(null);
  const key = useSyncExternalStore(watchRoot, themeKey, () => "");
  const [drawnNow, setDrawn] = useState<Drawn | null>(null);
  useEffect(() => {
    const at = root.current;
    if (!at) return;
    let live = true;
    drawMermaid(data.mermaid, at).then(
      (svg) => live && setDrawn({ source: data.mermaid, key, svg }),
      (error: unknown) =>
        live &&
        setDrawn({
          source: data.mermaid,
          key,
          error: error instanceof Error ? error.message : String(error),
        }),
    );
    return () => {
      live = false;
    };
  }, [data.mermaid, key]);
  const current = drawnNow?.source === data.mermaid ? drawnNow : null;
  const svg = current && "svg" in current ? current.svg : null;
  useEffect(() => {
    const element = picture.current;
    if (!element || svg === null) return;
    element.innerHTML = svg;
    const drawing = element.querySelector("svg");
    if (drawing) {
      themeDrawing(drawing);
      fitted(drawing);
    }
  }, [svg]);
  if (current && "error" in current)
    return (
      <div ref={root} className="grid min-w-0 gap-2" data-mermaid-error="">
        <p className="m-0 text-xs text-secondary">This diagram couldn’t be drawn.</p>
        <pre className="m-0 overflow-x-auto font-mono text-xs text-status-critical">
          {current.error.trim()}
        </pre>
        <pre className="m-0 overflow-x-auto rounded-md bg-surface-sunken p-3 font-mono text-xs text-primary">
          {data.mermaid}
        </pre>
      </div>
    );
  return (
    <div ref={root} className="mermaid-tile min-w-0 overflow-x-auto">
      <div
        ref={picture}
        aria-busy={svg === null || undefined}
        style={svg === null ? { minHeight: 64 } : undefined}
      />
    </div>
  );
}
