import { Markdown } from "@baum/viewer/components/markdown";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { MoreIcon } from "@baum/viewer/components/icons";
import { Button, CloseButton, IconButton } from "@baum/viewer/components/ui";
import { ViewerLink } from "@baum/viewer/navigation";
import pluralize from "pluralize";
import { type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { appURL } from "../api";
import { type MenuItem, useContextMenu } from "../context-menu";
import { NineDots } from "../nine-dots";
import { MAC } from "../shortcuts";
import { useTileHost } from "../tiles/host";
import { useTopLayer } from "../top-layer";
import {
  type IntelLocation,
  LANGUAGE_SUPPORT_HREF,
  intelQuery,
  isIntelSupportedPath,
  rememberDisplay,
  useCodeIntel,
} from "./code-intel-api";
import { type Target, targetAtPoint, targetOfSelection } from "./code-token";

type Action = "definition" | "references" | "typeDefinition" | "implementation";

const NOUN: Record<Action, [string, string]> = {
  definition: ["definition", "definitions"],
  references: ["reference", "references"],
  typeDefinition: ["type definition", "type definitions"],
  implementation: ["implementation", "implementations"],
};

/** The daemon sends no preview for a file outside the known dependency roots,
 *  and will not read it: it is listed by name only. */
const openable = (location: IntelLocation) =>
  !(location.where === "external" && location.preview.length === 0);

/** How long a pointer rests on a name before its hover shows. */
const HOVER_MS = 400;
/** Grace period after a hover query starts before highlighting the token and
 *  showing a loading pill, so fast answers (including `null` on comments and
 *  string literals) never flash. */
const LOADING_MS = 150;
/** The room a popover needs, for choosing above or below the line. */
const ROOM = 280;
const HIGHLIGHT = "code-intel-token";
const LINK = "code-intel-link";

function paint(name: string, range: Range | null) {
  if (typeof CSS === "undefined" || !("highlights" in CSS) || typeof Highlight === "undefined")
    return;
  if (range) CSS.highlights.set(name, new Highlight(range));
  else CSS.highlights.delete(name);
}

/** The key that makes a click a go to definition: ⌘ on a Mac (its Ctrl click
 *  is a right click), Ctrl elsewhere. */
const linking = (event: { metaKey: boolean; ctrlKey: boolean }) =>
  MAC ? event.metaKey : event.ctrlKey;

/** Where a popover hangs: the line it is about, and the stretch of it. */
type Anchor = { row: HTMLElement; dx: number; width: number; above: boolean };
type Named = { line: number; character: number; text: string };

function anchorOf(target: Target, wide: boolean): Anchor {
  const row = target.row.getBoundingClientRect();
  const at = target.range.getBoundingClientRect();
  return {
    row: target.row,
    dx: wide ? 0 : at.left - row.left,
    width: wide ? row.width : at.width,
    above: row.bottom + ROOM > window.innerHeight && row.top > ROOM,
  };
}

type Panel =
  | { kind: "hover"; at: Named; anchor: Anchor; markdown: string; range: Range }
  | {
      kind: "peek";
      action: Action;
      at: Named;
      anchor: Anchor;
      locations: IntelLocation[];
      truncated: boolean;
    }
  | {
      kind: "note";
      anchor: Anchor;
      text: string;
      busy?: boolean;
      missing?: boolean;
      /** Shown in response to hovering (dismissed when the pointer leaves). */
      fromHover?: boolean;
    };

/** The code inside `children` made navigable: a name hovered for a moment
 *  shows what it is, ⌘ or Ctrl and a click goes to its definition, a right
 *  click and F12 offer the rest. Lines are read off the page (the diff's rows
 *  with a new-side number, the file view's lines), so the code's own
 *  components know nothing of it. `open` goes to a place the daemon found. */
export function IntelSurface({
  path,
  open,
  className,
  children,
}: {
  path: string;
  open: (location: IntelLocation) => void;
  className?: string;
  children: ReactNode;
}) {
  const source = useCodeIntel();
  if (!source) return <div className={className}>{children}</div>;
  return (
    <Live source={source} path={path} open={open} className={className}>
      {children}
    </Live>
  );
}

function Live({
  source,
  path,
  open,
  className,
  children,
}: {
  source: string;
  path: string;
  open: (location: IntelLocation) => void;
  className?: string;
  children: ReactNode;
}) {
  const wrap = useRef<HTMLDivElement>(null);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [, bump] = useState(0);
  const menu = useContextMenu();
  const host = useTileHost();
  // The name under the pointer, for the hover and the ⌘ underline.
  const pointed = useRef<string | null>(null);
  const under = useRef<Target | null>(null);
  const timer = useRef<number | undefined>(undefined);
  const loadingTimer = useRef<number | undefined>(undefined);
  const leaving = useRef<number | undefined>(undefined);
  // True while an interactive hover popover (docs or a "Set up" link) is open
  // so moving the pointer from the token into the popover keeps it alive.
  const hoverSticky = useRef(false);
  // A hover's request and an action's (go) are cancelled apart: moving the
  // pointer ends the first only.
  const hoverAbort = useRef<AbortController | null>(null);
  const goAbort = useRef<AbortController | null>(null);
  const hovers = useRef(new Map<string, string | null>());

  const hide = useCallback(() => {
    window.clearTimeout(timer.current);
    window.clearTimeout(loadingTimer.current);
    hoverSticky.current = false;
    paint(HIGHLIGHT, null);
    setPanel((was) =>
      was?.kind === "hover" || (was?.kind === "note" && was.fromHover) ? null : was,
    );
  }, []);
  const cancelLeave = () => window.clearTimeout(leaving.current);
  const leave = () => {
    cancelLeave();
    if (!hoverSticky.current) {
      hoverAbort.current?.abort();
      pointed.current = null;
      hide();
      return;
    }
    leaving.current = window.setTimeout(() => {
      hoverAbort.current?.abort();
      pointed.current = null;
      hide();
    }, 250);
  };
  useEffect(
    () => () => {
      window.clearTimeout(timer.current);
      window.clearTimeout(loadingTimer.current);
      window.clearTimeout(leaving.current);
      hoverAbort.current?.abort();
      goAbort.current?.abort();
      paint(HIGHLIGHT, null);
      paint(LINK, null);
    },
    [],
  );

  const go = useCallback(
    async (action: Action, target: Target, peek = false) => {
      goAbort.current?.abort();
      hoverAbort.current?.abort();
      const control = new AbortController();
      goAbort.current = control;
      hide();
      const at = { line: target.line, character: target.character, text: target.text };
      const note = (text: string, busy = false, missing = false) =>
        setPanel({ kind: "note", anchor: anchorOf(target, false), text, busy, missing });
      note("Looking…", true);
      try {
        const answer = await intelQuery(
          source,
          { kind: action, path, line: at.line, character: at.character },
          control.signal,
        );
        if (control.signal.aborted) return;
        const locations = answer.locations ?? [];
        for (const location of locations) rememberDisplay(location);
        if (answer.unavailable) note(answer.unavailable, false, answer.missing === true);
        else if (locations.length === 0) note(`No ${NOUN[action][1]} found`);
        else if (locations.length === 1 && action !== "references" && !peek) {
          if (openable(locations[0]!)) {
            setPanel(null);
            open(locations[0]!);
          } else note(`Defined in ${locations[0]!.display}`);
        } else
          setPanel({
            kind: "peek",
            action,
            at,
            anchor: anchorOf(target, true),
            locations,
            truncated: answer.truncated === true,
          });
      } catch {
        if (!control.signal.aborted) note("Code intelligence could not answer. Try again.");
      }
    },
    [source, path, open, hide],
  );

  // A right click on a name still comments on what is under it, as one
  // anywhere else in the review does (the review pane's menu, which this one
  // takes the place of), then offers the name's own actions.
  const items = (target: Target, at: Element): MenuItem[] => {
    const comment = host.commentAt?.(at);
    return [
      ...(comment ? [{ label: "Comment", hint: "c", onSelect: comment }] : []),
      ...(["definition", "references", "typeDefinition", "implementation"] as const).map(
        (action) => ({
          label: ITEM_LABEL[action],
          onSelect: () => void go(action, target),
        }),
      ),
    ];
  };

  // The names stop being underlined with the key.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Meta" && event.key !== "Control") return;
      const on = event.type === "keydown" && linking(event);
      paint(LINK, on && under.current ? under.current.range : null);
      wrap.current?.toggleAttribute("data-linking", on && under.current !== null);
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener("keyup", onKey);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("keyup", onKey);
    };
  }, []);

  // F12 goes to the definition of the name selected in a line, ⇧F12 to its
  // references and ⌥F12 peeks at its definitions.
  const latest = useRef(go);
  latest.current = go;
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "F12" || event.defaultPrevented || event.ctrlKey || event.metaKey) return;
      const root = wrap.current;
      const target = root ? targetOfSelection(root) : null;
      if (!target) return;
      event.preventDefault();
      void latest.current(event.shiftKey ? "references" : "definition", target, event.altKey);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  // A popover follows its line as the page scrolls, and Escape closes it.
  const showing = panel !== null;
  useEffect(() => {
    if (!showing) return;
    let frame = 0;
    const follow = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => bump((n) => n + 1));
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !event.defaultPrevented) {
        goAbort.current?.abort();
        setPanel(null);
        paint(HIGHLIGHT, null);
      }
    };
    window.addEventListener("scroll", follow, true);
    window.addEventListener("resize", follow);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("scroll", follow, true);
      window.removeEventListener("resize", follow);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [showing]);
  const noted = panel?.kind === "note" && !panel.busy && !panel.fromHover ? panel : null;
  useEffect(() => {
    if (!noted) return;
    const dismiss = window.setTimeout(() => setPanel(null), 4000);
    return () => window.clearTimeout(dismiss);
  }, [noted]);

  const onMove = (event: React.PointerEvent) => {
    if (event.pointerType === "touch") return;
    if ((event.target as Element).closest("[data-intel-panel]")) {
      cancelLeave();
      return;
    }
    const target = targetAtPoint(event.clientX, event.clientY, event.target);
    under.current = target;
    const link = target !== null && linking(event);
    paint(LINK, link ? target.range : null);
    wrap.current?.toggleAttribute("data-linking", link);
    const key = target ? `${target.line}:${target.character}` : null;
    if (key === pointed.current) {
      if (key) cancelLeave();
      return;
    }
    window.clearTimeout(timer.current);
    window.clearTimeout(loadingTimer.current);
    if (!target || !key || !isIntelSupportedPath(path)) {
      leave();
      return;
    }
    cancelLeave();
    pointed.current = key;
    hide();
    hoverAbort.current?.abort();
    timer.current = window.setTimeout(async () => {
      const cacheKey = `${path}:${key}`;
      let markdown = hovers.current.get(cacheKey);
      let unavailable: string | undefined;
      let missing = false;
      if (markdown === undefined) {
        const control = new AbortController();
        hoverAbort.current = control;
        // Wait briefly before highlighting and showing the loading pill so fast
        // `null` replies on string literals, comments or keywords never flash.
        loadingTimer.current = window.setTimeout(() => {
          if (control.signal.aborted || pointed.current !== key || !target.row.isConnected) return;
          paint(HIGHLIGHT, target.range);
          setPanel((was) =>
            was && was.kind !== "hover" && !(was.kind === "note" && was.fromHover)
              ? was
              : {
                  kind: "note",
                  anchor: anchorOf(target, false),
                  text: "Loading…",
                  busy: true,
                  fromHover: true,
                },
          );
        }, LOADING_MS);
        try {
          const answer = await intelQuery(
            source,
            { kind: "hover", path, line: target.line, character: target.character },
            control.signal,
          );
          window.clearTimeout(loadingTimer.current);
          if (control.signal.aborted) return;
          unavailable = answer.unavailable;
          missing = answer.missing === true;
          markdown = answer.hover?.markdown ?? null;
          // An unavailable answer is often only the server still starting: it
          // is not kept, so hovering the name again asks again.
          if (!unavailable) hovers.current.set(cacheKey, markdown);
        } catch {
          window.clearTimeout(loadingTimer.current);
          if (!control.signal.aborted && pointed.current === key) hide();
          return;
        }
      }
      if (pointed.current !== key || !target.row.isConnected) return;
      if (unavailable) {
        hoverSticky.current = missing;
        paint(HIGHLIGHT, target.range);
        setPanel((was) =>
          was && was.kind !== "hover" && !(was.kind === "note" && was.fromHover)
            ? was
            : {
                kind: "note",
                anchor: anchorOf(target, false),
                text: unavailable,
                missing,
                fromHover: true,
              },
        );
        return;
      }
      if (!markdown) {
        hide();
        return;
      }
      hoverSticky.current = true;
      paint(HIGHLIGHT, target.range);
      setPanel({
        kind: "hover",
        at: { line: target.line, character: target.character, text: target.text },
        anchor: anchorOf(target, false),
        markdown,
        range: target.range,
      });
    }, HOVER_MS);
  };

  return (
    <div
      ref={wrap}
      className={cn("relative min-w-0 data-linking:cursor-pointer", className)}
      onPointerMove={onMove}
      onPointerLeave={() => {
        under.current = null;
        paint(LINK, null);
        wrap.current?.removeAttribute("data-linking");
        leave();
      }}
      onClick={(event) => {
        if (!linking(event)) return;
        const target = targetAtPoint(event.clientX, event.clientY, event.target);
        if (!target) return;
        event.preventDefault();
        void go("definition", target);
      }}
      onContextMenu={(event) => {
        const target = targetAtPoint(event.clientX, event.clientY, event.target);
        if (target) menu.open(event, items(target, event.target as Element), target.text);
      }}
    >
      {children}
      {panel?.kind === "hover" ? (
        <Hung anchor={panel.anchor} wrap={wrap}>
          <HoverPanel
            at={panel.at}
            markdown={panel.markdown}
            onGo={(action) =>
              void go(action, {
                ...panel.at,
                row: panel.anchor.row,
                range: panel.range,
              })
            }
            menu={menu}
          />
        </Hung>
      ) : null}
      {panel?.kind === "note" ? (
        <Hung anchor={panel.anchor} wrap={wrap}>
          <p
            role="status"
            data-intel-panel
            className="flex max-w-[min(28rem,calc(100vw-2rem))] flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-default bg-surface-popup px-3 py-1.5 text-xs text-secondary shadow-raised"
          >
            {panel.busy ? <NineDots size={14} /> : null}
            <span>{panel.text}</span>
            {panel.missing ? (
              <ViewerLink
                href={appURL(LANGUAGE_SUPPORT_HREF)}
                className={cn("font-medium text-link hover:underline", FOCUS_RING)}
              >
                Set up
              </ViewerLink>
            ) : null}
          </p>
        </Hung>
      ) : null}
      {panel?.kind === "peek" ? (
        <Hung anchor={panel.anchor} wrap={wrap} fill>
          <PeekPanel
            action={panel.action}
            name={panel.at.text}
            locations={panel.locations}
            truncated={panel.truncated}
            close={() => {
              goAbort.current?.abort();
              setPanel(null);
            }}
            open={(location) => {
              goAbort.current?.abort();
              setPanel(null);
              open(location);
            }}
          />
        </Hung>
      ) : null}
      {menu.menu}
    </div>
  );
}

const ITEM_LABEL: Record<Action, string> = {
  definition: "Go to definition",
  references: "Find references",
  typeDefinition: "Go to type definition",
  implementation: "Go to implementations",
};

/** A box over the line a popover is about, which the popover hangs from in
 *  the top layer (below it, or above when the page has no room). */
function Hung({
  anchor,
  wrap,
  fill = false,
  children,
}: {
  anchor: Anchor;
  wrap: React.RefObject<HTMLDivElement | null>;
  fill?: boolean;
  children: ReactNode;
}) {
  const box = wrap.current?.getBoundingClientRect();
  const row = anchor.row.getBoundingClientRect();
  const popover = useRef<HTMLDivElement>(null);
  useTopLayer(popover, anchor);
  if (!box) return null;
  const rawLeft = row.left - box.left + anchor.dx;
  // Keep narrow hover popovers and status notes inside the right edge of the
  // viewport when anchored to a symbol near the end of a long code line.
  const maxWidth = Math.min(448, window.innerWidth - 32);
  const left = fill
    ? rawLeft
    : Math.min(rawLeft, Math.max(0, window.innerWidth - box.left - maxWidth - 16));
  return (
    <div
      className="pointer-events-none absolute"
      style={{
        top: row.top - box.top,
        left,
        width: anchor.width,
        height: row.height,
      }}
    >
      <div
        ref={popover}
        data-intel-panel
        className={cn(
          "pointer-events-auto absolute left-0 z-30",
          anchor.above ? "bottom-full mb-1" : "top-full mt-1",
          fill ? "w-full" : "w-max",
        )}
      >
        {children}
      </div>
    </div>
  );
}

function HoverPanel({
  at,
  markdown,
  onGo,
  menu,
}: {
  at: Named;
  markdown: string;
  onGo: (action: Action) => void;
  menu: ReturnType<typeof useContextMenu>;
}) {
  return (
    <div
      role="dialog"
      aria-label={`About ${at.text}`}
      className="max-w-[min(34rem,calc(100vw-2rem))] min-w-48 overflow-hidden rounded-md border border-default bg-surface-popup text-xs shadow-overlay"
    >
      <div className="max-h-64 overflow-auto px-3 py-2 text-primary">
        <Markdown html={false} className="text-xs">
          {markdown}
        </Markdown>
      </div>
      <div className="flex items-center gap-1.5 border-t border-subtle px-2 py-1.5">
        <Button variant="secondary" size="compact" onClick={() => onGo("definition")}>
          Definition
        </Button>
        <Button variant="secondary" size="compact" onClick={() => onGo("references")}>
          References
        </Button>
        <IconButton
          label="More"
          onClick={(event) =>
            menu.openFrom(
              event.currentTarget,
              [
                { label: "Type definition", onSelect: () => onGo("typeDefinition") },
                { label: "Implementations", onSelect: () => onGo("implementation") },
              ],
              "More",
            )
          }
        >
          <MoreIcon />
        </IconButton>
      </div>
    </div>
  );
}

/** Locations grouped by file, in the order the daemon sent them: each shows
 *  its lines, the target's marked. ↑ and ↓ move, Enter opens, Escape closes. */
function PeekPanel({
  action,
  name,
  locations,
  truncated,
  close,
  open,
}: {
  action: Action;
  name: string;
  locations: IntelLocation[];
  truncated: boolean;
  close: () => void;
  open: (location: IntelLocation) => void;
}) {
  const [at, setAt] = useState(0);
  const panel = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    panel.current?.focus({ preventScroll: true });
  }, []);
  useEffect(() => {
    panel.current
      ?.querySelector<HTMLElement>(`[data-index="${at}"]`)
      ?.scrollIntoView?.({ block: "nearest" });
  }, [at]);
  const files: { display: string; items: { location: IntelLocation; index: number }[] }[] = [];
  locations.forEach((location, index) => {
    const last = files.at(-1);
    if (last && last.display === location.display) last.items.push({ location, index });
    else files.push({ display: location.display, items: [{ location, index }] });
  });
  const [one, many] = NOUN[action];
  return (
    // biome-ignore lint/a11y/noNoninteractiveElementInteractions: the list's own keys
    <div
      ref={panel}
      tabIndex={-1}
      role="listbox"
      aria-label={`${pluralize(one, locations.length, true)} of ${name}`}
      aria-activedescendant={`intel-peek-${at}`}
      onKeyDown={(event) => {
        if (event.key === "ArrowDown") setAt((value) => Math.min(value + 1, locations.length - 1));
        else if (event.key === "ArrowUp") setAt((value) => Math.max(value - 1, 0));
        else if (event.key === "Enter") {
          if (openable(locations[at]!)) open(locations[at]!);
        } else if (event.key === "Escape") close();
        else return;
        event.preventDefault();
        event.stopPropagation();
      }}
      className="flex max-h-80 flex-col overflow-hidden rounded-md border border-default bg-surface-popup text-xs shadow-overlay outline-none"
    >
      <div className="flex items-center gap-2 border-b border-subtle px-3 py-1.5">
        <p className="min-w-0 flex-1 truncate font-medium text-primary">
          {locations.length} {locations.length === 1 ? one : many}
          <span className="font-normal text-secondary"> · {name}</span>
          {truncated ? (
            <span className="font-normal text-tertiary"> · Showing the first 500</span>
          ) : null}
        </p>
        <CloseButton label="Close" onClick={close} />
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {files.map((file) => (
          <div key={file.display}>
            <p className="bg-surface-sunken px-3 py-1 font-mono text-tertiary [overflow-wrap:anywhere]">
              {file.display}
            </p>
            {file.items.map(({ location, index }) => (
              // biome-ignore lint/a11y/useKeyWithClickEvents: the list takes the keys
              <div
                key={`${location.path}:${location.line}:${location.character}`}
                id={`intel-peek-${index}`}
                data-index={index}
                role="option"
                aria-selected={index === at}
                tabIndex={-1}
                aria-disabled={openable(location) ? undefined : true}
                onClick={() => (openable(location) ? open(location) : undefined)}
                onMouseMove={() => setAt(index)}
                className={cn(
                  "border-l-2 px-3 py-1 font-mono",
                  openable(location) ? "cursor-pointer" : "cursor-default text-tertiary",
                  index === at
                    ? "border-accent-600 bg-surface-hover"
                    : "border-transparent hover:bg-surface-hover",
                )}
              >
                {location.preview.length === 0 ? (
                  <PreviewLine number={location.line} text="" target />
                ) : (
                  location.preview.map((line) => (
                    <PreviewLine
                      key={line.line}
                      number={line.line}
                      text={line.text}
                      target={line.line === location.line}
                      from={location.character}
                      to={location.endLine === location.line ? location.endCharacter : undefined}
                    />
                  ))
                )}
              </div>
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}

function PreviewLine({
  number,
  text,
  target,
  from,
  to,
}: {
  number: number;
  text: string;
  target: boolean;
  from?: number;
  to?: number;
}) {
  const marked = target && from !== undefined && to !== undefined && to > from && to <= text.length;
  return (
    <div className={cn("flex gap-3 whitespace-pre", target ? "text-primary" : "text-tertiary")}>
      <span className="w-8 flex-none text-right tabular-nums">{number}</span>
      <span className={cn("min-w-0", target && "font-medium")}>
        {marked ? (
          <>
            {text.slice(0, from)}
            <mark className="rounded-sm bg-surface-selected px-0.5 text-primary">
              {text.slice(from, to)}
            </mark>
            {text.slice(to)}
          </>
        ) : (
          text
        )}
      </span>
    </div>
  );
}
