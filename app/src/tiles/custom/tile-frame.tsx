import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { cn } from "@baum/viewer/components/classnames";
import { useReviewFiles } from "@baum/viewer/components/review-contexts";
import { Skeleton } from "@baum/viewer/components/states";
import { Button } from "@baum/viewer/components/ui";
import {
  cachedHighlightedHunks,
  highlightHunks,
  type HighlightedLine,
} from "@baum/viewer/highlight";
import { codeDiffHunk, indexedHunkFromFilePatch } from "@baum/viewer/patch";
import type { IndexedHunk } from "@baum/viewer/review-document";
import { useTileHost } from "../host";
import { Note, Quiet } from "../parts";
import type { Tile, TileContext, TileSize } from "../types";
import { GridIcon } from "../icons";
import { framesAllowedHere, NOT_IN_THIS_SHELL, useAppTheme, useFrameSlot } from "./environment";
import {
  HeightGuard,
  HELLO_TIMEOUT,
  initMessage,
  KIT_SUPPORTED,
  MAX_ERROR,
  READY_TIMEOUT,
  readMessage,
  updateMessage,
} from "./protocol";
import { citedHunks, MAX_EXCERPTS, resolveRefs, type CitationTarget } from "./refs";
import { isBuiltinType } from "./library";
import { listenToFrame } from "./router";
import { HUNG_WORDS, usePreflight } from "./preflight";
import { useInlinedImages } from "./images";

/** A custom tile's frame, as its card's glance or its detail draws it. */

export type Face = "glance" | "detail";

/** Why a frame was taken down. Each one is about this frame alone: nothing a
 *  frame does marks its type, or any other tile, as broken. */
export type FrameFailure =
  | { why: "silent" }
  | { why: "slow" }
  | { why: "error"; message: string }
  | { why: "navigated" }
  | { why: "flood" }
  | { why: "focus" };

/** The host's own reason for each failure. The author's words, when there
 *  are any, are shown apart from it, quoted, behind Details. */
const FAILURE_WORDS: Record<FrameFailure["why"], string> = {
  silent: "It didn't start.",
  slow: "It didn't finish drawing in time.",
  error: "It failed while drawing.",
  navigated: "It tried to leave its frame.",
  focus: "It kept taking the keyboard from the page.",
  flood: "It sent the page too many messages.",
};

/** What happened to each frame instance on this page, by instance key, so a
 *  frame that failed is not mounted again and again as it scrolls in and out
 *  of view; Retry forgets it. */
const failures = new Map<string, FrameFailure>();
/** Instances whose silent frame was already remounted once after the page
 *  read its tile route again. */
const retried = new Set<string>();
/** Each detail's last height on its pull request (a preview's on its type),
 *  kept in this browser (the latest KEPT_HEIGHTS), so opening it again, on
 *  this page or a later one, reserves
 *  the room it takes before its frame draws. Storage can be missing or
 *  refuse a write; the heights then hold for the page alone. */
const HEIGHTS_KEY = "baum.tileFrame.heights";
const KEPT_HEIGHTS = 200;
/** The room a detail never drawn before reserves. */
const FIRST_HEIGHT = 240;
let heights: Map<string, number> | null = null;
function keptHeights(): Map<string, number> {
  if (heights) return heights;
  heights = new Map();
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(HEIGHTS_KEY) ?? "{}");
    for (const [instance, height] of Object.entries(saved as Record<string, unknown>))
      if (typeof height === "number" && Number.isFinite(height) && height > 0)
        heights.set(instance, height);
  } catch {
    // Nothing kept, or unreadable: every detail starts at the first height.
  }
  return heights;
}
function lastHeight(instance: string): number {
  return keptHeights().get(instance) ?? FIRST_HEIGHT;
}
function keepHeight(instance: string, height: number) {
  const kept = keptHeights();
  if (kept.get(instance) === height) return;
  // Latest last, so the oldest are dropped first.
  kept.delete(instance);
  kept.set(instance, height);
  for (const oldest of kept.keys()) {
    if (kept.size <= KEPT_HEIGHTS) break;
    kept.delete(oldest);
  }
  try {
    localStorage.setItem(HEIGHTS_KEY, JSON.stringify(Object.fromEntries(kept)));
  } catch {
    // Not kept past this page.
  }
}
/** One reading of the tile routes again, shared by every frame that was
 *  silent while it runs. */
let rereading: Promise<unknown> | null = null;
function rereadOnce(reread: (() => Promise<unknown>) | undefined): Promise<unknown> {
  if (!reread) return Promise.resolve();
  rereading ??= Promise.resolve()
    .then(reread)
    .catch(() => undefined)
    .finally(() => {
      rereading = null;
    });
  return rereading;
}

/** The digest's 64 hex digits, from a definition the daemon served; null for
 *  anything else. */
export function frameDigest(definition: unknown): string | null {
  const digest = (definition as { digest?: unknown } | null)?.digest;
  return typeof digest === "string" && /^sha256:[0-9a-f]{64}$/.test(digest)
    ? digest.slice("sha256:".length)
    : null;
}

export function definitionKit(definition: unknown): number | null {
  const kit = (definition as { kit?: unknown } | null)?.kit;
  return typeof kit === "number" && Number.isInteger(kit) && kit >= 1 ? kit : null;
}

/** The size the tile is drawn at: the review page gives a tile the width of
 *  its section, so a detail is full, as is a glance of a type that declares
 *  it; else the largest size the type declares. */
function sizeOf(tile: Tile, face: Face): TileSize {
  if (face === "detail") return "full";
  const sizes = (tile.definition as { sizes?: unknown } | null | undefined)?.sizes;
  const declared: unknown[] = Array.isArray(sizes) ? sizes : [];
  return SIZES_LARGEST_FIRST.find((size) => declared.includes(size)) ?? "full";
}

const SIZES_LARGEST_FIRST: TileSize[] = ["full", "half", "third"];

/** The glance box's reserved height by size: the frame fills the room its
 *  card's row leaves, and never less, so nothing moves as it loads. */
const GLANCE_MIN: Record<TileSize, string> = {
  full: "min-h-28",
  half: "min-h-36",
  third: "min-h-36",
};

export function TileFrame({ tile, ctx, face }: { tile: Tile; ctx: TileContext; face: Face }) {
  const digest = frameDigest(tile.definition);
  const instance = `${ctx.idPrefix}${tile.id}:${digest}:${face}`;
  // Tile IDs repeat across pull requests: a height is kept for this one's.
  const subject = ctx.review?.review;
  const heightKey = subject
    ? `${subject.repository}#${subject.pull_request}:${instance}`
    : instance;
  const [attempt, setAttempt] = useState(0);
  const [failure, setFailure] = useState<FrameFailure | null>(() => failures.get(instance) ?? null);
  const [ready, setReady] = useState(false);
  const [height, setHeight] = useState(() => lastHeight(heightKey));
  const box = useRef<HTMLDivElement>(null);
  const allowed = useMemo(() => framesAllowedHere(), []);
  const kit = definitionKit(tile.definition);
  const newer = kit !== null && kit > KIT_SUPPORTED;
  const slot = useFrameSlot(box, face === "detail");
  // A frame mounted again (scrolled back to, or remounted after silence)
  // is hidden until it draws again.
  useEffect(() => setReady(false), [slot, attempt]);
  const host = useTileHost();
  const files = useReviewFiles();
  const palette = useAppTheme();
  const size = sizeOf(tile, face);
  const patches = useCitedPatches(tile, ctx, face);
  const highlighted = useCitedTokens(tile, patches.source, face);
  const resolved = useMemo(
    () => resolveRefs(tile.data, patches.source, face, ctx.labels, highlighted.tokens),
    [tile.data, patches.source, face, ctx.labels, highlighted.tokens],
  );
  // The glance's size: what the preflight draws it at.
  const preflight = usePreflight(tile, ctx, sizeOf(tile, "glance"), digest);
  // The images the host stored for the tile, as the frame can show them.
  const images = useInlinedImages(tile.data);

  const go = (target: CitationTarget) => {
    switch (target.kind) {
      case "hunk":
      case "file":
        if (!files?.open(target.path, target.kind === "hunk" ? target.line : undefined))
          ctx.openPane("files");
        return;
      case "tile":
        ctx.open(target.id);
        return;
      case "change":
        ctx.openChange(target.id);
        return;
      case "item":
        ctx.openChange(target.change, target.id);
    }
  };

  const fail = (next: FrameFailure) => {
    if (next.why === "silent" && !retried.has(instance)) {
      // Its document may have left the daemon's registry: reading the tile
      // route again registers it, then the frame is mounted afresh, once.
      retried.add(instance);
      void rereadOnce(host.reread).then(() => setAttempt((count) => count + 1));
      return;
    }
    failures.set(instance, next);
    setFailure(next);
    setReady(false);
  };

  const retry = () => {
    failures.delete(instance);
    retried.delete(instance);
    setFailure(null);
    setReady(false);
    setAttempt((count) => count + 1);
  };

  const label = tile.title;
  const quiet = (words: string) =>
    face === "glance" ? <Quiet>{words}</Quiet> : <Note>{words}</Note>;

  if (!digest) return quiet("This tile couldn't be read.");
  if (newer) return quiet(NEWER_KIT);
  if (!allowed) return quiet(NOT_IN_THIS_SHELL);
  if (preflight === "hung") return quiet(HUNG_WORDS);
  if (failure)
    return face === "glance" ? (
      <div data-frame-failure={failure.why}>
        <Quiet>This tile couldn't load.</Quiet>
      </div>
    ) : (
      <div data-frame-failure={failure.why}>
        <Note alert className="space-y-1">
          <p>This tile couldn't load.</p>
          <p className="text-xs text-tertiary">{FAILURE_WORDS[failure.why]}</p>
          {failure.why === "error" && failure.message ? (
            <details className="text-xs text-tertiary">
              <summary className="cursor-pointer">Details</summary>
              <p className="mt-1">The tile reported:</p>
              <blockquote className="mt-1 max-h-32 overflow-auto rounded-sm bg-surface-wash px-2 py-1 font-mono break-all whitespace-pre-wrap">
                {failure.message.slice(0, MAX_ERROR)}
              </blockquote>
            </details>
          ) : null}
          <Button variant="secondary" size="compact" className="mt-1" onClick={retry}>
            Retry
          </Button>
        </Note>
      </div>
    );

  const frameBox = (
    <div
      ref={box}
      data-custom-tile={tile.id}
      data-frame-state={
        ready ? "ready" : preflight === "checking" ? "checking" : slot ? "loading" : "waiting"
      }
      className={cn(
        "relative min-w-0",
        face === "glance"
          ? cn("flex-none grow basis-0", GLANCE_MIN[size])
          : // Set 4px out on every side: the frame keeps that inset for its
            // focus rings, so its text lines up with the pane's heading.
            "-m-1 w-[calc(100%+8px)]",
      )}
      style={face === "detail" ? { height } : undefined}
    >
      {ready ? null : <Placeholder />}
      {slot && preflight === "show" && !images.pending ? (
        <FrameView
          key={attempt}
          src={`/tile-frames/${digest}`}
          title={label}
          face={face}
          ready={ready}
          waitFor={() => patches.pending() ?? highlighted.pending()}
          init={() =>
            initMessage({
              face,
              size,
              theme: palette.theme,
              tokens: palette.tokens,
              lang: document.documentElement.lang || "en",
              data: images.data,
              refs: resolved.refs,
            })
          }
          theme={palette}
          update={resolved.refs}
          data={images.data}
          onReady={() => setReady(true)}
          onHeight={(next) => {
            keepHeight(heightKey, next);
            setHeight(next);
          }}
          onFail={fail}
          onJump={(key) => {
            const target = resolved.targets.get(key);
            if (target) go(target);
            return Boolean(target);
          }}
          onAsk={() => host.ask?.(tile)}
          menuMarks={(spot) => menuMarks(spot, resolved.refs, ctx.review?.index.hunks ?? [])}
        />
      ) : null}
    </div>
  );
  // A built-in library type is baum's own: its detail reads as the page's.
  if (face === "glance" || isBuiltinType(tile)) return frameBox;
  // A detail's body is the tile's own: the host says so, and draws a faint
  // edge of its own around it, so nothing the tile draws reads as the page.
  return (
    <div className="space-y-1.5">
      <p className="flex items-center gap-1.5 text-xs text-tertiary">
        <GridIcon size={12} className="flex-none" />
        Custom tile
      </p>
      <div className="rounded-md border border-subtle px-3 py-2">{frameBox}</div>
    </div>
  );
}

export const NEWER_KIT = "This tile was made with a newer version of baum. Update baum to see it.";

/** A tile type drawn without a review, as the Tile library page previews
 *  it: one face of one sample, its data and the payloads of its citations
 *  as the daemon's preview route resolved them (`library.Sample.Refs`), in
 *  the same sandboxed frame and under the same checks as on the tiles page.
 *  Nothing in a preview jumps or asks: a sample's citations name its own
 *  made-up hunks. `reread` reads the preview route again, which registers
 *  the type's frame document again, before a frame that did not start is
 *  mounted once more. A glance fills its box; a detail takes its height.
 *  The caller keys it by type version and sample: another is a new frame. */
export function PreviewFrame({
  digest,
  kit,
  title,
  face,
  size,
  data,
  refs,
  reread,
}: {
  digest: string;
  kit: number;
  title: string;
  face: Face;
  size: TileSize;
  data: unknown;
  refs: Record<string, unknown>;
  reread?: () => Promise<unknown>;
}) {
  const instance = `preview:${digest}:${face}:${size}`;
  const [attempt, setAttempt] = useState(0);
  const [failure, setFailure] = useState<FrameFailure | null>(null);
  const [ready, setReady] = useState(false);
  const [height, setHeight] = useState(() => lastHeight(instance));
  const box = useRef<HTMLDivElement>(null);
  const allowed = useMemo(() => framesAllowedHere(), []);
  const palette = useAppTheme();
  const slot = useFrameSlot(box, face === "detail");
  useEffect(() => setReady(false), [slot, attempt]);
  const retried = useRef(false);
  const valid = /^[0-9a-f]{64}$/.test(digest);
  const quiet = (words: string) =>
    face === "glance" ? <Quiet>{words}</Quiet> : <Note>{words}</Note>;
  if (!valid) return quiet("This tile couldn't be read.");
  if (kit > KIT_SUPPORTED) return quiet(NEWER_KIT);
  if (!allowed) return quiet(NOT_IN_THIS_SHELL);
  const fail = (next: FrameFailure) => {
    if (next.why === "silent" && !retried.current && reread) {
      retried.current = true;
      void reread()
        .catch(() => undefined)
        .then(() => setAttempt((count) => count + 1));
      return;
    }
    setFailure(next);
    setReady(false);
  };
  if (failure)
    return (
      <div data-frame-failure={failure.why}>
        <Note alert className="space-y-1">
          <p>This tile couldn't load.</p>
          <p className="text-xs text-tertiary">{FAILURE_WORDS[failure.why]}</p>
          <Button
            variant="secondary"
            size="compact"
            className="mt-1"
            onClick={() => {
              retried.current = false;
              setFailure(null);
              setAttempt((count) => count + 1);
            }}
          >
            Retry
          </Button>
        </Note>
      </div>
    );
  return (
    <div
      ref={box}
      data-preview-frame={face}
      data-frame-state={ready ? "ready" : slot ? "loading" : "waiting"}
      className={cn(
        "relative min-w-0",
        face === "glance" ? "h-full w-full" : "-m-1 w-[calc(100%+8px)]",
      )}
      style={face === "detail" ? { height } : undefined}
    >
      {ready ? null : <Placeholder />}
      {slot ? (
        <FrameView
          key={attempt}
          src={`/tile-frames/${digest}`}
          title={title}
          face={face}
          ready={ready}
          waitFor={() => null}
          init={() =>
            initMessage({
              face,
              size,
              theme: palette.theme,
              tokens: palette.tokens,
              lang: document.documentElement.lang || "en",
              data,
              refs,
            })
          }
          theme={palette}
          update={refs}
          data={data}
          onReady={() => setReady(true)}
          onHeight={(next) => {
            keepHeight(instance, next);
            setHeight(next);
          }}
          onFail={fail}
          onJump={() => false}
          onAsk={() => {}}
          menuMarks={() => ({})}
        />
      ) : null}
    </div>
  );
}

/** The `data-comment-*` marks (comment-at.ts) for a right click a frame
 *  reported: on a line of a cited hunk, that line; near a cited hunk, the
 *  hunk (and its lines). Only a citation the page resolved for the frame
 *  counts; anything else leaves the comment on the tile. */
export function menuMarks(
  spot: { key?: string; line?: number; side?: "RIGHT" | "LEFT" },
  refs: Record<string, unknown>,
  hunks: readonly IndexedHunk[],
): Record<string, string> {
  if (!spot.key || !Object.hasOwn(refs, spot.key)) return {};
  let cited: unknown;
  try {
    cited = JSON.parse(spot.key);
  } catch {
    return {};
  }
  if (!Array.isArray(cited) || cited[0] !== "hunk" || typeof cited[1] !== "string") return {};
  const id = cited[1];
  const hunk = hunks.find((each) => each.id === id);
  if (!hunk) return {};
  if (spot.line && spot.side)
    return {
      "data-comment-place": JSON.stringify({ path: hunk.path, line: spot.line, side: spot.side }),
    };
  const lines = cited[2];
  const anchor =
    Array.isArray(lines) && lines.length === 2 && lines.every(Number.isInteger)
      ? { type: "hunk", id, lines: [lines[0], lines[1]] }
      : { type: "hunk", id };
  return { "data-comment-cites": JSON.stringify([anchor]) };
}

/** What a frame's box shows until its frame draws: a few faint lines where
 *  its text will be, so the room reads as loading, not as a gap. Its light
 *  band stops under reduced motion. */
function Placeholder() {
  return (
    <div
      aria-hidden
      data-frame-placeholder=""
      className="pointer-events-none absolute inset-0 space-y-2.5 overflow-hidden p-1"
    >
      <Skeleton height={12} className="w-2/5" />
      <Skeleton height={12} className="w-11/12" />
      <Skeleton height={12} className="w-3/4" />
    </div>
  );
}

/** How long a detail's init waits for the patches of the code it cites. */
const PATCH_WAIT = 1500;

/** The document a detail's citations resolve against: the shown one, with
 *  the excerpts it omitted read from the patches of the version compared
 *  (as the viewer's own cited code reads them), once loaded. A glance gets
 *  no code, and nothing is read while two versions are compared. */
function useCitedPatches(tile: Tile, ctx: TileContext, face: Face) {
  const [loaded, setLoaded] = useState<{
    data: unknown;
    diffs: ReadonlyMap<string, NonNullable<IndexedHunk["diff"]>>;
  } | null>(null);
  const pending = useRef<Promise<unknown> | null>(null);
  const wanted = useMemo(() => {
    if (face !== "detail" || !ctx.patches) return [];
    const ids = new Set(citedHunks(tile.data).map((anchor) => (anchor as { id: string }).id));
    return ctx.source.index.hunks
      .filter((hunk) => ids.has(hunk.id) && !hunk.diff)
      .slice(0, MAX_EXCERPTS);
  }, [face, ctx.patches, ctx.source, tile.data]);
  // Started as the frame mounts, well before its hello.
  useEffect(() => {
    if (wanted.length === 0) return;
    const source = ctx.patches!;
    const version = ctx.source.version;
    const data = tile.data;
    let live = true;
    const loading = Promise.all(
      wanted.map((hunk) =>
        source(hunk.path, version, hunk.id).then(
          (patch) => {
            const diff = patch ? indexedHunkFromFilePatch(patch, hunk) : null;
            return diff ? ([hunk.id, diff] as const) : null;
          },
          () => null,
        ),
      ),
    ).then(async (entries) => {
      const diffs = new Map(entries.filter((entry) => entry !== null));
      // Highlighted before they are shown, so the first draw is coloured.
      await highlightDiffs(
        wanted.flatMap((hunk) => {
          const diff = diffs.get(hunk.id);
          return diff ? [{ ...hunk, diff }] : [];
        }),
      );
      if (pending.current === loading) pending.current = null;
      if (live) setLoaded({ data, diffs });
    });
    pending.current = loading;
    return () => {
      live = false;
    };
  }, [wanted, tile.data, ctx.patches, ctx.source.version]);
  const source = useMemo(() => {
    if (!loaded || loaded.diffs.size === 0) return ctx.source;
    return {
      ...ctx.source,
      index: {
        ...ctx.source.index,
        hunks: ctx.source.index.hunks.map((hunk) => {
          const diff = loaded.diffs.get(hunk.id);
          return diff && !hunk.diff ? { ...hunk, diff } : hunk;
        }),
      },
    };
  }, [ctx.source, loaded]);
  return { source, pending: () => pending.current };
}

/** Tokens per line of each hunk's diff, with the highlighter the review's
 *  diffs use (its cache shared with theirs); an unknown language, an
 *  oversized hunk or a failure leaves a hunk out. */
async function highlightDiffs(hunks: readonly IndexedHunk[], signal?: AbortSignal) {
  await Promise.all(
    hunks.map((hunk) =>
      highlightHunks(hunk.path, [codeDiffHunk(hunk.diff!)], undefined, { signal }).catch(
        () => null,
      ),
    ),
  );
}

/** The colour tokens of a detail's cited hunks that the document holds the
 *  diff of: those already highlighted at once, the rest once highlighted. */
function useCitedTokens(tile: Tile, source: TileContext["source"], face: Face) {
  const [round, setRound] = useState(0);
  const pending = useRef<Promise<unknown> | null>(null);
  const cited = useMemo(() => {
    if (face !== "detail") return [];
    const ids = new Set(citedHunks(tile.data).map((anchor) => (anchor as { id: string }).id));
    return source.index.hunks
      .filter((hunk) => ids.has(hunk.id) && hunk.diff)
      .slice(0, MAX_EXCERPTS);
  }, [face, source, tile.data]);
  const tokens = useMemo(() => {
    const out = new Map<string, readonly HighlightedLine[]>();
    for (const hunk of cited) {
      const lines = cachedHighlightedHunks(hunk.path, [codeDiffHunk(hunk.diff!)])?.[0];
      if (lines) out.set(hunk.id, lines);
    }
    return out;
    // `round` reads the cache again once highlighting is done.
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [cited, round]);
  // Started as the frame mounts, well before its hello.
  useEffect(() => {
    const missing = cited.filter((hunk) => !tokens.has(hunk.id));
    if (missing.length === 0) return;
    const controller = new AbortController();
    const highlighting = highlightDiffs(missing, controller.signal).then(() => {
      if (pending.current === highlighting) pending.current = null;
      if (!controller.signal.aborted) setRound((count) => count + 1);
    });
    pending.current = highlighting;
    return () => controller.abort();
    // `tokens` follows `cited`; a new round must not start another run.
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [cited]);
  return { tokens, pending: () => pending.current };
}

type FrameViewProps = {
  /** What init waits for, at most PATCH_WAIT, when anything. */
  waitFor: () => Promise<unknown> | null;
  src: string;
  title: string;
  face: Face;
  ready: boolean;
  init: () => ReturnType<typeof initMessage>;
  theme: ReturnType<typeof useAppTheme>;
  data: unknown;
  update: Record<string, unknown>;
  onReady: () => void;
  onHeight: (height: number) => void;
  onFail: (failure: FrameFailure) => void;
  /** True when the key named a place the page went to. */
  onJump: (key: string) => boolean;
  onAsk: () => void;
  /** The `data-comment-*` marks a right click in the frame stands for (see
   *  comment-at.ts), read from the citation and line it named. */
  menuMarks: (spot: {
    key?: string;
    line?: number;
    side?: "RIGHT" | "LEFT";
  }) => Record<string, string>;
};

/** What the page saw the reader do with the keyboard, outside the frames
 *  (a key a frame forwards is dispatched on its iframe and not counted):
 *  their last key press, and their last Tab, and the page's own element
 *  that last had the keyboard. */
let lastPageKey = Number.NEGATIVE_INFINITY;
let lastTab = Number.NEGATIVE_INFINITY;
let lastFocused: WeakRef<HTMLElement> | null = null;
if (typeof window !== "undefined") {
  window.addEventListener(
    "keydown",
    (event) => {
      if (event.target instanceof HTMLIFrameElement) return;
      lastPageKey = performance.now();
      if (event.key === "Tab") lastTab = lastPageKey;
    },
    true,
  );
  document.addEventListener(
    "focusin",
    (event) => {
      if (event.target instanceof HTMLElement && !(event.target instanceof HTMLIFrameElement))
        lastFocused = new WeakRef(event.target);
    },
    true,
  );
}

/** A Tab that lands on a frame's element counts as giving it the keyboard
 *  this soon after the key; a click inside it only when the page saw no key
 *  press of its own this soon before (typing elsewhere is not a click). */
const TAB_LANDS = 300;
const TYPING = 500;
/** At most one jump or question per this many ms, each during a user
 *  activation. */
const ASK_INTERVAL = 1000;

/** Forgets the reader's last keys, for tests whose clocks start again. */
export function forgetInput() {
  lastPageKey = Number.NEGATIVE_INFINITY;
  lastTab = Number.NEGATIVE_INFINITY;
  lastFocused = null;
}

/** Gives the page back the keyboard a frame holds: to the page's element
 *  that last had it (the reader goes on typing where they were), else by
 *  `blur()`. */
function release(iframe: HTMLIFrameElement) {
  const previous = lastFocused?.deref();
  if (previous?.isConnected) previous.focus({ preventScroll: true });
  if (document.activeElement !== iframe) return;
  iframe.blur();
}

/** Whether the browser reports a user activation now: a click or key press,
 *  in the page or a frame. A browser that cannot say is taken as no. */
function userActive(): boolean {
  const activation = (navigator as Navigator & { userActivation?: { isActive: boolean } })
    .userActivation;
  return activation?.isActive === true;
}

/** One mount of a frame: its iframe, its messages and its timers. A remount
 *  is a new FrameView (a new `key`), so nothing carries over. */
function FrameView(props: FrameViewProps) {
  const frame = useRef<HTMLIFrameElement>(null);
  const latest = useRef(props);
  latest.current = props;
  const started = useRef<((message: { kind: string }) => void) | null>(null);

  useLayoutEffect(() => {
    const iframe = frame.current;
    const target = iframe?.contentWindow;
    if (!iframe || !target) return;
    const { face } = latest.current;
    let done = false;
    let hello = false;
    let inited = false;
    let ready = false;
    /** Sent init or update and not yet answered with ready. */
    let awaiting = false;
    let takeBack = () => {};
    const sizes = new HeightGuard();
    let helloTimer = 0;
    let readyTimer = 0;
    let heightFrame = 0;
    let pendingHeight = 0;
    let lastAsk = Number.NEGATIVE_INFINITY;
    const stop = () => {
      done = true;
      window.clearTimeout(helloTimer);
      window.clearTimeout(readyTimer);
      cancelAnimationFrame(heightFrame);
      unlisten();
      iframe.removeEventListener("load", loaded);
      iframe.removeEventListener("focus", tabbedIn);
      window.removeEventListener("blur", left);
      window.removeEventListener("focus", back);
      document.removeEventListener("focusin", elsewhere, true);
      iframe.removeEventListener("pointerenter", over);
      iframe.removeEventListener("pointerleave", out);
      window.clearTimeout(focusCheck);
      started.current = null;
    };
    const fail = (failure: FrameFailure) => {
      if (done) return;
      stop();
      // Until the page draws the failure in its place, the frame stays
      // mounted with nothing left to take the keyboard back from it: its
      // document is unloaded at once, so it runs no more, and the reader
      // goes on typing where they were.
      // Making the frame inert can itself clear document.activeElement.
      const wasFocused = document.activeElement === iframe;
      iframe.inert = true;
      iframe.src = "about:blank";
      if (wasFocused) {
        // A queued focus event can still reach an inert iframe. Remove
        // the failed tile before giving the keys back, or that last event
        // leaves the next keystroke on the page instead of in the editor.
        flushSync(() => latest.current.onFail(failure));
        release(iframe);
      } else {
        latest.current.onFail(failure);
      }
    };
    const send = (message: { kind: string }) => {
      try {
        target.postMessage(message, "*");
      } catch {
        // A message that cannot be cloned is not sent.
        return;
      }
      // Init and update are answered with ready; a theme is not.
      if (message.kind === "init" || message.kind === "update") {
        awaiting = true;
        awaitReady();
      }
    };
    const awaitReady = () => {
      window.clearTimeout(readyTimer);
      readyTimer = window.setTimeout(() => fail({ why: "slow" }), READY_TIMEOUT);
    };
    /** A detail's height: through the guard, at most one a frame. */
    const height = (requested: number, now: boolean) => {
      if (face !== "detail") return;
      const next = sizes.next(requested, performance.now());
      if (next === null) return;
      pendingHeight = next;
      if (now) {
        cancelAnimationFrame(heightFrame);
        heightFrame = 0;
        latest.current.onHeight(next);
        return;
      }
      if (heightFrame) return;
      heightFrame = requestAnimationFrame(() => {
        heightFrame = 0;
        if (!done) latest.current.onHeight(pendingHeight);
      });
    };
    /** The reader gave this detail the keyboard: with a Tab that landed on
     *  it, or a click in it. */
    let consented = false;
    const keyboardGiven = () =>
      face === "detail" && document.activeElement === iframe && document.hasFocus() && consented;
    /** A jump or a question: from a detail the reader is in, during a user
     *  activation, one a second at most. */
    const mayAsk = () =>
      keyboardGiven() && userActive() && !(performance.now() - lastAsk < ASK_INTERVAL);
    const heard = (data: unknown) => {
      if (done) return;
      takeBack();
      if (done) return;
      const message = readMessage(data);
      if (!message) return;
      switch (message.kind) {
        case "hello":
          // A second hello is the frame's document loading again.
          if (hello) return fail({ why: "navigated" });
          hello = true;
          window.clearTimeout(helloTimer);
          inited = true;
          awaitReady();
          {
            const start = () => {
              if (done) return;
              send(latest.current.init());
              started.current = send;
            };
            const waiting = latest.current.waitFor();
            if (!waiting) start();
            // Then a turn for the page to draw what arrived.
            else
              void Promise.race([
                waiting,
                new Promise((resolve) => setTimeout(resolve, PATCH_WAIT)),
              ]).then(() => setTimeout(start, 0));
          }
          return;
        case "ready":
          if (!inited) return;
          if (!awaiting) {
            // Unasked, a ready is no more than a resize.
            if (ready) height(message.metrics.height, false);
            return;
          }
          awaiting = false;
          window.clearTimeout(readyTimer);
          height(message.metrics.height, !ready);
          ready = true;
          latest.current.onReady();
          return;
        case "resize":
          if (ready) height(message.height, false);
          return;
        case "error":
          // A render that threw or ran out of time never draws: the frame
          // fails now rather than at the timeout. Anything else (a logged
          // error, a blocked request, an error after it drew) leaves the
          // tile drawing; it is the author's to read in a render check.
          if (!ready && (message.code === "script_error" || message.code === "timeout"))
            fail({ why: "error", message: message.message });
          return;
        case "jump":
          if (mayAsk() && latest.current.onJump(message.key)) lastAsk = performance.now();
          return;
        case "ask":
          if (!mayAsk()) return;
          lastAsk = performance.now();
          latest.current.onAsk();
          return;
        case "open":
          // Only a glance would open its own detail, and a glance is inert.
          return;
        case "menu": {
          // A right click the reader made in a detail under the pointer (the
          // press gave both the activation): the page's menu opens as if
          // the iframe were right-clicked there, marked with the code under
          // it for the comment, and the marks go once the menu has read them.
          if (face !== "detail" || !pointed || !userActive()) return;
          const box = iframe.getBoundingClientRect();
          if (message.x > box.width || message.y > box.height) return;
          const marks = latest.current.menuMarks(message);
          for (const [name, value] of Object.entries(marks)) iframe.setAttribute(name, value);
          try {
            iframe.dispatchEvent(
              new MouseEvent("contextmenu", {
                clientX: box.left + message.x,
                clientY: box.top + message.y,
                bubbles: true,
                cancelable: true,
              }),
            );
          } finally {
            for (const name of Object.keys(marks)) iframe.removeAttribute(name);
          }
          return;
        }
        case "key":
          if (!keyboardGiven()) return;
          // The page's own keys act on it as if pressed on the frame: the
          // event carries the whitelisted key's name and Shift, nothing else.
          iframe.dispatchEvent(
            new KeyboardEvent("keydown", {
              key: message.key,
              shiftKey: message.shift,
              bubbles: true,
              cancelable: true,
            }),
          );
      }
    };
    const loaded = () => {
      // The tile's document has loaded by the time it is ready: a load after
      // that is the frame navigating. One before it never sends ready.
      if (ready) fail({ why: "navigated" });
    };
    // A frame may take the keyboard only when the reader gives it: a glance
    // never (it lies under its card's link), a detail when a Tab lands on
    // its element or the reader clicks in it. The page sees neither the
    // click nor what happens inside; it sees the pointer over the frame's
    // element, its own window losing focus, and the browser's user
    // activation, and it takes a click to be one only when the page saw no
    // key press of its own just before (the reader typing elsewhere, the
    // pointer resting on the frame, is not a click). Focus a frame takes by
    // itself goes back to where it was; a frame that keeps taking it is
    // taken down.
    let stolen = 0;
    let focusCheck = 0;
    let pointed = false;
    let tabbed = false;
    const over = () => {
      pointed = true;
    };
    const out = () => {
      pointed = false;
    };
    const since = (at: number) => performance.now() - at;
    /** The page's own Tab just now: what moved its focus onto the frame
     *  (a frame cannot press a key in the page). Chromium fires no focus
     *  event on the element; the window's blur follows the key at once. */
    const justTabbed = () => {
      const tab = since(lastTab);
      return tab >= 0 && tab < TAB_LANDS;
    };
    const tabbedIn = () => {
      tabbed = face === "detail" && justTabbed();
    };
    iframe.addEventListener("pointerenter", over);
    iframe.addEventListener("pointerleave", out);
    iframe.addEventListener("focus", tabbedIn);
    // Each time it takes the keyboard counts once, however often the page
    // looks before it is given back.
    let holding = false;
    takeBack = () => {
      if (done) return;
      if (document.activeElement !== iframe) {
        consented = false;
        tabbed = false;
        holding = false;
        return;
      }
      if (consented) return;
      // On the last strike, disable the frame before returning focus so
      // teardown cannot undo that handoff.
      if (!holding && ++stolen > 3) {
        fail({ why: "focus" });
        return;
      }
      release(iframe);
      holding = document.activeElement === iframe;
    };
    const left = () => {
      const clicked = pointed && userActive() && since(lastPageKey) > TYPING;
      const given = face === "detail" && (tabbed || justTabbed() || clicked);
      window.clearTimeout(focusCheck);
      focusCheck = window.setTimeout(() => {
        if (given && document.activeElement === iframe) consented = true;
        takeBack();
      }, 0);
    };
    // A window without focus loses none as the frame takes it: the page also
    // looks when it gets focus back and whenever the frame speaks.
    const back = () => {
      window.clearTimeout(focusCheck);
      focusCheck = window.setTimeout(takeBack, 0);
    };
    // The keyboard back in the page ends what the reader gave the frame.
    const elsewhere = (event: FocusEvent) => {
      if (event.target === iframe) return;
      consented = false;
      tabbed = false;
    };
    window.addEventListener("blur", left);
    window.addEventListener("focus", back);
    document.addEventListener("focusin", elsewhere, true);
    const unlisten = listenToFrame(target, { heard, flooded: () => fail({ why: "flood" }) });
    iframe.addEventListener("load", loaded);
    // Its window is heard before it has an address, so its hello is not missed.
    iframe.src = latest.current.src;
    helloTimer = window.setTimeout(() => fail({ why: "silent" }), HELLO_TIMEOUT);
    return stop;
  }, []);

  const { theme, data, update } = props;
  const first = useRef(true);
  useEffect(() => {
    if (first.current) return;
    started.current?.(theme);
  }, [theme]);
  useEffect(() => {
    if (first.current) return;
    started.current?.(updateMessage(data, update));
  }, [data, update]);
  useEffect(() => {
    first.current = false;
  }, []);

  return (
    <iframe
      ref={frame}
      title={props.title}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      allow=""
      // A glance lies under its card's link and takes neither focus nor
      // clicks; a detail is reached with Tab.
      tabIndex={props.face === "glance" ? -1 : 0}
      className={cn(
        "block border-0 bg-transparent",
        props.face === "glance"
          ? "pointer-events-none absolute inset-0 h-full w-full"
          : "h-full w-full",
        props.ready ? "visible" : "invisible",
      )}
    />
  );
}
