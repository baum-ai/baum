import { useRef, useState } from "react";
import { createPortal } from "react-dom";
import { cn } from "@baum/viewer/components/classnames";
import { InlineMarkdown } from "@baum/viewer/components/markdown";
import { ReviewImages } from "@baum/viewer/components/review-images";
import { Cites } from "./cites";
import { LiveDot } from "@baum/viewer/components/ui";
import type { Anchor, ReviewDocument } from "@baum/viewer/review-document";
import { MenuButton, useContextMenu, type MenuItem } from "../context-menu";
import { TileBoundary } from "../tiles/boundary";
import { isBuiltinType, readerLayout } from "../tiles/custom/library";
import { useTileHost } from "../tiles/host";
import { Note } from "../tiles/parts";
import { tileFace } from "../tiles/registry";
import { isRecord, type TileContext } from "../tiles/types";
import { CodeExcerpt } from "../tiles/builtins/code-excerpt";
import { nativeType } from "./native-tiles";
import { Diagram, EnlargeButton } from "./visuals/diagram";
import { addedNote, type ViewTile } from "./model";

/** The tile's place on the page, which links and the keys reach. */
const tileElementId = (prefix: string, tile: string) => `${prefix}tile-${tile}`;

/** The tile the keys (j and k) are on, if any. */
export function activeTile(): string | null {
  return (
    document.querySelector<HTMLElement>("[data-review-block-active][data-tile]")?.dataset.tile ??
    null
  );
}

const anchorsOf = (data: unknown): Anchor[] => {
  const source = (data as { source?: unknown } | null)?.source;
  return Array.isArray(source) ? (source as Anchor[]) : [];
};
/** An images tile's images (a tile the person added): each by the id the
 *  daemon stored it under, which the document's index lists. */
export const imageItems = (data: unknown): { attachment: string; caption?: string }[] | null => {
  const items = (data as { items?: unknown } | null)?.items;
  if (!Array.isArray(items) || items.length === 0) return null;
  const out: { attachment: string; caption?: string }[] = [];
  for (const item of items) {
    const { attachment, caption } = (item ?? {}) as { attachment?: unknown; caption?: unknown };
    if (typeof attachment !== "string") return null;
    out.push(typeof caption === "string" && caption ? { attachment, caption } : { attachment });
  }
  return out;
};
const captionOf = (data: unknown): string => {
  const caption = (data as { caption?: unknown } | null)?.caption;
  return typeof caption === "string" ? caption.trim() : "";
};

/** The tile as the page draws it. baum.review/2 names a library or saved
 *  type by its own name (`schema_change`) and carries its definition: any
 *  tile with a definition draws in its frame, as a custom tile. Exhibits
 *  converted from baum.review/1 (`v1_table`, `v1_code`, `v1_prose`) draw as
 *  the table, code and prose tiles do. */
export function drawnAs(tile: ViewTile): ViewTile {
  if (tile.type.startsWith("v1_")) {
    const type = tile.type.slice(3);
    if (type === "table" || type === "code" || type === "prose") return { ...tile, type };
  }
  if (tile.definition && !nativeType(tile.type) && tile.type !== "custom")
    return { ...tile, type: "custom" };
  return tile;
}

/** A code tile written while its patch was trimmed can still point to
 * exact lines in the review. Read them without changing the saved tile. */
function CitedCode({ tile, ctx }: { tile: ViewTile; ctx: TileContext }) {
  const { data, cites } = tile;
  const fallback = (anchors: Anchor[]) => (
    <>
      <Note>{tile.problems?.[0] ?? "The cited code isn't available."}</Note>
      <Cites document={ctx.review} anchors={anchors} preview />
    </>
  );
  if (!isRecord(data) || data.text || data.content || typeof data.hunk !== "string")
    return fallback(cites);
  const hunk = ctx.review.index.hunks.find((h) => h.id === data.hunk);
  const lines = data.lines;
  if (!hunk || !Array.isArray(lines) || lines.length !== 2 || !lines.every(Number.isInteger))
    return fallback(cites);
  const [first, last] = lines;
  const [start, count] = hunk.new_range;
  if (first < start || last < first || last >= start + count) return fallback(cites);
  const focus = Array.isArray(data.focus) ? data.focus.filter(Number.isInteger) : [];
  const others = cites.filter((a) => a.type !== "hunk" || a.id !== hunk.id);
  return (
    <div className="space-y-2">
      <CodeExcerpt
        review={ctx.review}
        patches={ctx.patches}
        hunk={hunk}
        lines={[first, last]}
        focus={focus}
        fallback={fallback([{ type: "hunk", id: hunk.id, lines: [first, last] }])}
      />
      {tile.caption && tile.caption !== tile.title ? (
        <p className="text-base text-secondary">{tile.caption}</p>
      ) : null}
      <Cites document={ctx.review} anchors={others} preview />
    </div>
  );
}

/** One tile on the page, always under its title: a native diagram or table
 *  drawn here, an exhibit as the generic tiles draw it, and a library or
 *  chat-made tile in its sandboxed frame. A tile being written, one that
 *  failed and one that cannot be drawn say so in its place; the rest of the
 *  page is unaffected. `ctx` is what the generic and custom tiles read. */
export function ViewTileCard({
  tile: given,
  review,
  ctx,
  idPrefix = "",
  heading = "h3",
  variant = "card",
}: {
  tile: ViewTile;
  review: ReviewDocument;
  ctx: TileContext;
  idPrefix?: string;
  heading?: "h2" | "h3";
  /** `card`: in its own bordered card. `bare`: in the body of a section, no
   *  border, background or padding. Both keep a readable title. */
  variant?: "card" | "bare";
}) {
  const bare = variant === "bare";
  const Heading = heading;
  const tile = drawnAs(given);
  const native = nativeType(tile.type);
  const [expanded, enlarge] = useState(false);
  const canEnlarge = native && tile.state === "ready" && native.valid(tile.data);
  const layout = readerLayout(tile);
  const [saved, setSaved] = useState(false);
  const displayed = layout && !saved ? { ...tile, definition: layout } : tile;
  const title = tile.title.trim() || "Untitled diagram";
  const host = useTileHost();
  const menu = useContextMenu();
  // An earlier version's tiles (their IDs prefixed) are read, never changed.
  const current = idPrefix === "" && !host.draft;
  const figure = useRef<HTMLDivElement>(null);
  // Read where the menu opens: a right click on a line of the tile's code
  // comments on that line, the ⋯ on the tile.
  const menuItems = (at: Element | null = figure.current): MenuItem[] => {
    const start = current && at ? host.commentAt?.(at) : null;
    return [
      ...(start ? [{ label: "Comment", hint: "c", onSelect: start }] : []),
      ...(host.ask ? [{ label: "Ask about this tile", onSelect: () => host.ask?.(tile) }] : []),
      ...(host.saveToLibrary && tile.type === "custom" && !isBuiltinType(tile) && current
        ? [{ label: "Save to library…", onSelect: () => host.saveToLibrary?.(tile) }]
        : []),
      ...(host.removeAdded && tile.added && current
        ? [{ label: "Remove", danger: true, onSelect: () => host.removeAdded?.(tile) }]
        : []),
    ];
  };
  const note = tile.added ? addedNote(tile) : null;
  const body = () => {
    if (tile.state === "pending")
      return (
        <p role="status" className="flex items-center gap-2 text-base text-secondary">
          <LiveDot />
          {tile.filling ? "Filling this tile…" : "Being written"}
        </p>
      );
    if (tile.state === "failed") return <Note>This tile couldn't be written.</Note>;
    // A frame's or exhibit's type may say why in its own words (a tile made
    // with a newer kit); a native tile says the daemon's.
    if (tile.state === "unavailable") {
      if (tile.type === "code") return <CitedCode tile={tile} ctx={ctx} />;
      const face = native ? null : tileFace(tile);
      return (
        <Note>
          {face?.kind === "unavailable"
            ? face.why
            : (tile.problems?.[0] ?? "This tile isn't available.")}
        </Note>
      );
    }
    if (tile.type === "images") {
      const items = imageItems(tile.data);
      if (!items) return <Note>This tile's content couldn't be read.</Note>;
      return (
        <ReviewImages
          document={review}
          heading={null}
          block={{ kind: "images", items, source: [] }}
        />
      );
    }
    if (native) {
      if (!canEnlarge) return <Note>This tile's content couldn't be read.</Note>;
      const caption = captionOf(tile.data);
      const anchors = anchorsOf(tile.data);
      return (
        <>
          {caption && caption !== title ? (
            <InlineMarkdown className="block max-w-[85ch] text-base leading-normal text-secondary">
              {caption}
            </InlineMarkdown>
          ) : null}
          <Diagram title={title} caption={caption} expanded={expanded} close={() => enlarge(false)}>
            {native.draw(tile.data)}
          </Diagram>
          <Cites document={review} anchors={anchors} preview />
        </>
      );
    }
    // Exhibits (code, prose) and library or chat-made tiles: as the tiles
    // page drew their details.
    const face = tileFace(displayed);
    if (face.kind === "pending")
      return (
        <p role="status" className="flex items-center gap-2 text-base text-secondary">
          <LiveDot />
          Being written
        </p>
      );
    if (face.kind === "unavailable") return <Note>{face.why}</Note>;
    return <face.type.Detail key={saved ? "saved" : "reader"} tile={displayed} ctx={ctx} />;
  };
  // Whether the tile has a menu, without reading where a comment would go.
  const hasMenu = (current && Boolean(host.commentAt)) || menuItems(null).length > 0;
  return (
    // A figure by its role: the element's own margins would fight the
    // spacing of the list it stands in.
    <div
      ref={figure}
      role="figure"
      id={tileElementId(idPrefix, tile.id)}
      data-tile={tile.id}
      data-tile-type={tile.type}
      data-review-block=""
      data-tile-added={tile.added ? "" : undefined}
      aria-label={title}
      onContextMenu={
        hasMenu ? (event) => menu.open(event, menuItems(event.target as Element), title) : undefined
      }
      className={cn(
        "view-tile min-w-0 scroll-mt-4 outline-none",
        bare
          ? "space-y-2 rounded-md data-[review-block-active]:bg-surface-wash data-[review-block-active]:shadow-[0_0_0_0.5rem_var(--surface-wash)]"
          : "space-y-3 rounded-lg border border-default bg-surface-card p-4 data-[review-block-active]:border-strong",
      )}
    >
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1 space-y-0.5">
          <Heading className="text-lg font-semibold leading-tight text-primary">
            <InlineMarkdown>{title}</InlineMarkdown>
          </Heading>
          {note ? (
            <p data-added-note="" className="text-xs text-tertiary">
              {note}
            </p>
          ) : null}
        </div>
        {canEnlarge ? <EnlargeButton title={title} open={() => enlarge(true)} /> : null}
        {layout ? (
          <button
            type="button"
            className="flex-none text-xs font-medium text-secondary hover:text-primary hover:underline"
            onClick={() => setSaved(!saved)}
            title="Switch between the saved and current layout for the same data"
          >
            {saved ? "Current layout" : "Saved layout"}
          </button>
        ) : null}
        {hasMenu ? (
          <span className="flex-none">
            <MenuButton label={title} items={() => menuItems()} menu={menu} />
          </span>
        ) : null}
      </div>
      <TileBoundary fallback={<Note>This tile couldn't be shown.</Note>}>{body()}</TileBoundary>
      {/* On the body: the tab panel is a size container, which would hold
          the menu's fixed box inside it and scroll it away. */}
      {menu.menu ? createPortal(menu.menu, document.body) : null}
    </div>
  );
}
