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
  pieSectionTextColor: "var(--text-inverse)",
  pieLegendTextColor: "var(--text-secondary)",
  pieStrokeColor: "var(--surface-card)",
  pieOuterStrokeColor: "var(--border-default)",
};
const SERIES = 8;
for (let at = 0; at < 12; at += 1) {
  const series = `var(--series-${(at % SERIES) + 1})`;
  COLOURS[`pie${at + 1}`] = series;
  COLOURS[`cScale${at}`] = `color-mix(in srgb, ${series} 16%, var(--surface-card))`;
  COLOURS[`cScaleLabel${at}`] = "var(--text-primary)";
  COLOURS[`cScalePeer${at}`] = series;
}

/** Mermaid's theme variables for the theme where `at` is drawn, each colour
 *  as Mermaid can read it (hex): resolved where the diagram is
 *  drawn, so a custom theme's tokens and a preview's scope apply. */
function themeVariables(at: HTMLElement, dark: boolean): Record<string, string | boolean> {
  const probe = document.createElement("span");
  probe.hidden = true;
  at.append(probe);
  const canvas = document.createElement("canvas");
  canvas.width = 1;
  canvas.height = 1;
  const paint = canvas.getContext("2d", { willReadFrequently: true });
  const out: Record<string, string | boolean> = { darkMode: dark };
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
  out.fontFamily = getComputedStyle(at).fontFamily;
  out.fontSize = "13px";
  return out;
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

const resolved = new Map<string, Record<string, string | boolean>>();
/** The theme variables where `at` is, resolved once per theme (each resolve
 *  reads every colour back): the page's, or a theme preview's scope, whose
 *  colours are its base and the tokens set on it (theme.ts themeScope). */
function pageVariables(at: HTMLElement, dark: boolean): Record<string, string | boolean> {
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
      fontFamily: String(variables.fontFamily),
      themeVariables: variables,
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

/** The least a diagram is scaled to fit its tile: 13px text stays above
 *  10px. A diagram wider still scrolls in the tile. */
export const LEAST_SCALE = 0.8;

/** A drawn SVG at its own size, centred, shrinking to fit the tile down to
 *  LEAST_SCALE. Mermaid would scale it to any width, its text with it. */
function fitted(svg: SVGSVGElement) {
  const box = svg.viewBox.baseVal;
  if (!box || box.width === 0) return;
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
    if (drawing) fitted(drawing);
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
