import { useEffect, useMemo, useRef } from "react";
import { createPortal } from "react-dom";
import { ReviewFilesProvider } from "@baum/viewer/components/code-file-link";
import type { ReviewPlaceContext } from "@baum/viewer/components/review-viewer";
import { reviewRefs, type ReviewDocument } from "@baum/viewer/review-document";
import { useContextMenu } from "../context-menu";
import { useTileHost } from "../tiles/host";
import { tileSourceOf, type TileContext } from "../tiles/types";
import { CodeIntelContext, useCodeIntel } from "./code-intel-api";
import { CodeTab } from "./code-tab";
import { usePreferences } from "../preferences";
import { HowItWorks } from "./how-it-works";
import {
  listedSections,
  placeOf,
  reviewOf,
  sectionOfTile,
  selectionOf,
  servedReview,
  shownFile,
  viewFiles,
  type ReviewV2,
} from "./model";
import { OverviewTab } from "./overview-tab";
import { READ_AFTER_MS, useReadMarks } from "./read-marks";
import { SectionsTab } from "./sections-tab";

/** The review page for one snapshot of the review (the current version, an
 *  earlier one, or either side of a comparison): the place the address names,
 *  which the viewer's rail leads to. */
export function ViewPane({
  snapshot,
  historical,
  place: context,
}: {
  snapshot: ReviewDocument;
  historical: boolean;
  place: ReviewPlaceContext;
}) {
  // The places read the baum.review/2 document the review was served with; the
  // viewer's parts they draw (chips, images, diffs) read the review itself.
  const review = reviewOf(snapshot);
  const place = placeOf(context.selection, review);
  const prefix = historical ? `history-v${snapshot.review.version}-` : "";
  const list = useMemo(() => listedSections(review), [review]);
  const files = useMemo(() => viewFiles(review), [review]);
  // A whole file read from the repository opens without the first changed
  // file taking its place; its own diff, when it has one, is its file.
  const file =
    place.tab !== "code"
      ? undefined
      : place.whole
        ? files.find((each) => each.path === place.file)
        : shownFile(files, place.file);
  const target =
    place.tab === "code" && place.file
      ? { path: place.file, line: place.line, whole: place.whole }
      : null;
  const ctx = useViewTileContext(snapshot, review, historical, context);
  // A section the reader stayed on is read once they leave it (for another
  // place, or the page), which ticks its row in the rail. An earlier version
  // shown from history marks nothing.
  const { mark } = useReadMarks(historical ? null : snapshot);
  // `mark` changes with every stored mark; only the section shown restarts
  // the clock.
  const marker = useRef(mark);
  marker.current = mark;
  const shown = place.tab === "sections" ? place.section : null;
  useEffect(() => {
    if (!shown) return;
    const since = Date.now();
    const leave = () => {
      if (Date.now() - since >= READ_AFTER_MS) marker.current(shown);
    };
    // Closing or reloading the window runs no cleanup, so the page's own
    // leaving marks the section too.
    window.addEventListener("pagehide", leave);
    return () => {
      window.removeEventListener("pagehide", leave);
      leave();
    };
  }, [shown]);
  // A code link on the page (a hunk chip, a file in "Where this fits", a
  // diff's file name) opens the file in Files changed rather than the viewer's
  // Files pane.
  const { select } = context;
  // One scrolling page is the reader's choice (Settings, General).
  const onePage = usePreferences().preferences.how_it_works === "one_page";
  const reviewFiles = useMemo(
    () => ({
      has: (path: string) => files.some((each) => each.path === path),
      open: (path: string, line?: number) => {
        if (!files.some((each) => each.path === path)) return false;
        select(selectionOf({ tab: "code", file: path, line }));
        return true;
      },
    }),
    [files, select],
  );
  // A baum.review/1 version keeps its own Summary and section pages (the
  // viewer's), in this rail; the Files changed list is the same for both.
  const builtIn = servedReview(snapshot) === null && place.tab !== "code";
  const host = useTileHost();
  const menu = useContextMenu();
  // The daemon reads code at the head being reviewed, so an earlier version's
  // diffs have no code intelligence.
  const hosted = useCodeIntel();
  return (
    <CodeIntelContext.Provider value={historical ? null : hosted}>
      <ReviewFilesProvider files={reviewFiles}>
        {/* A right click anywhere in the current version comments on what is
          under it (a menu of its own, a tile's, comes first); an earlier
          version takes none. */}
        <div
          className="@container min-w-0 flex-1"
          data-comment-off={historical ? "" : undefined}
          onContextMenu={(event) => {
            const target = event.target as Element;
            if (event.defaultPrevented || historical || !host.commentAt) return;
            // A link keeps the browser's menu (Copy link, Open).
            if (target.closest("a[href]")) return;
            const start = host.commentAt(target);
            if (!start) return;
            const text = window.getSelection()?.toString() ?? "";
            menu.open(
              event,
              [
                { label: "Comment", hint: "c", onSelect: start },
                ...(text
                  ? [{ label: "Copy", onSelect: () => void navigator.clipboard?.writeText(text) }]
                  : []),
              ],
              "Review",
              true,
            );
          }}
        >
          {builtIn ? (
            context.builtInPane(
              snapshot,
              historical,
              place.tab === "sections"
                ? { kind: "section", id: place.section }
                : { kind: "summary" },
              selectionOf({ tab: "code", file: null }),
            )
          ) : place.tab === "overview" ? (
            <OverviewTab
              document={snapshot}
              review={review}
              list={list}
              ctx={ctx}
              idPrefix={prefix}
              historical={historical}
              context={context}
            />
          ) : place.tab === "sections" && onePage && !context.comparing ? (
            // How it works is one scrolling page; two versions compared keep
            // a page per section, so the two panes stay side by side.
            <HowItWorks
              document={snapshot}
              review={review}
              list={list}
              section={place.section}
              item={place.item}
              sectionView={place.view}
              ctx={ctx}
              idPrefix={prefix}
              context={context}
              historical={historical}
            />
          ) : place.tab === "sections" ? (
            <SectionsTab
              document={snapshot}
              review={review}
              list={list}
              section={place.section}
              item={place.item}
              sectionView={place.view}
              ctx={ctx}
              idPrefix={prefix}
              context={context}
              historical={historical}
            />
          ) : (
            <CodeTab
              document={snapshot}
              files={files}
              file={file}
              target={target}
              list={list}
              idPrefix={prefix}
              context={context}
              historical={historical}
            />
          )}
        </div>
        {/* On the body: the tab panel is a size container, which would hold
          the menu's fixed box inside it. */}
        {menu.menu ? createPortal(menu.menu, document.body) : null}
      </ReviewFilesProvider>
    </CodeIntelContext.Provider>
  );
}

/** What the exhibits and the library and chat-made tiles read, as the tiles
 *  page gave them: a tile they cite opens where the page places it. */
function useViewTileContext(
  snapshot: ReviewDocument,
  review: ReviewV2,
  historical: boolean,
  place: ReviewPlaceContext,
): TileContext {
  const labels = useMemo(() => {
    const words = new Map<string, string>();
    for (const [key, ref] of reviewRefs(snapshot)) {
      if (ref.kind === "item") words.set(key, ref.label);
      else if (ref.kind === "check") words.set(key, ref.name);
      else if (ref.kind === "session" && ref.title) words.set(key, ref.title);
    }
    for (const hunk of snapshot.index.hunks)
      words.set(hunk.id, hunk.path.slice(hunk.path.lastIndexOf("/") + 1));
    return words;
  }, [snapshot]);
  const { select, hunkPatches } = place;
  return useMemo(
    () =>
      ({
        source: tileSourceOf(snapshot, review.tiles),
        review: snapshot,
        open: (tile) =>
          select(sectionOfTile(review, tile) ? { kind: "tile", id: tile } : { kind: "summary" }),
        openChange: (change, item) =>
          select(
            item && review.sections.some((s) => s.risks.some((risk) => risk.id === item))
              ? { kind: "risk", section: change, id: item }
              : { kind: "section", id: change },
          ),
        openPane: (pane) => select({ kind: pane }),
        patches: hunkPatches,
        idPrefix: historical ? `history-v${snapshot.review.version}-` : "",
        labels,
      }) satisfies TileContext,
    // Made anew whenever the place's context changes, as it always was: a
    // custom tile's frame takes its new height (after the window is resized,
    // say) from the update this sends it.
    [snapshot, review, historical, select, hunkPatches, labels, place],
  );
}
