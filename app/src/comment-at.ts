import type { Anchor, IndexedHunk, ReviewDocument } from "@baum/viewer/review-document";
import {
  commentTarget,
  placeOf,
  type CommentPlace,
  type CommentTarget,
} from "./pending-review-model";
import { reviewOf } from "./review-view/model";

/** What a comment started at a place of the review page is on, and the line
 *  of the diff it lands on. */
export type CommentStart = { target: CommentTarget; place: CommentPlace | null; head: string };

// The marks the review page's elements carry for `commentAt`, read from the
// element under the pointer (or the keys) outward:
//
//   data-tile             a tile (ViewTileCard): the comment is the tile's
//   data-comment-risk     a risk, with data-comment-title and its cites
//   data-comment-section  a section's body or page
//   data-comment-cites    the hunks an item cites (a point, a risk), which
//                         place the comment when no line was picked
//   data-comment-place    a diff line {path, line, side} (JSON), which a
//                         tile's frame sets on itself for a right click in it
//   data-comment-off      a part that takes no comment: an earlier version
//   data-diff-path        a diff of a file (CodeDiff), whose rows carry
//                         data-new-line and data-old-line

/** The hunk anchors of `anchors` as `data-comment-cites` carries them; none
 *  when they cite no hunk. */
export function citesData(anchors: Anchor[]): string | undefined {
  const hunks = anchors.filter((anchor) => anchor.type === "hunk");
  return hunks.length ? JSON.stringify(hunks) : undefined;
}

const citesOf = (element: HTMLElement): Anchor[] => {
  try {
    const parsed: unknown = JSON.parse(element.dataset.commentCites ?? "[]");
    return Array.isArray(parsed) ? (parsed as Anchor[]) : [];
  } catch {
    return [];
  }
};

const elementOf = (node: Node | null): Element | null =>
  node instanceof Element ? node : (node?.parentElement ?? null);

const ROW = "tr[data-new-line], tr[data-old-line]";

/** A diff row's line as GitHub places a comment: the new side for an added
 *  or unchanged line, the old side for a removed one. */
function rowLine(row: HTMLElement): { line: number; side: "RIGHT" | "LEFT" } | null {
  const added = Number(row.dataset.newLine);
  if (added > 0) return { line: added, side: "RIGHT" };
  const removed = Number(row.dataset.oldLine);
  return removed > 0 ? { line: removed, side: "LEFT" } : null;
}

type HunkDiff = NonNullable<IndexedHunk["diff"]>;

// The code of hunks a saved review left out (`StripHunkEvidence`), as the
// file view read it from the pull request's patch (`FileDiff`), by the
// review's head, path and hunk: without it a removed line cannot be checked.
const loaded = new Map<string, HunkDiff>();
const LOADED_MAX = 2000;
const loadedKey = (head: string, hunk: Pick<IndexedHunk, "id" | "path">) =>
  `${head}\n${hunk.path}\n${hunk.id}`;

/** Keeps the code of a hunk the review left out, read from the pull
 *  request's patch, so a comment can land on its lines. */
export function rememberHunkDiff(head: string, hunk: IndexedHunk, diff: HunkDiff) {
  const key = loadedKey(head, hunk);
  loaded.delete(key);
  loaded.set(key, diff);
  if (loaded.size > LOADED_MAX) loaded.delete(loaded.keys().next().value!);
}

/** Whether `hunk` has this line on that side as GitHub places a comment. */
function holds(hunk: IndexedHunk, head: string, side: "RIGHT" | "LEFT", line: number) {
  const diff = hunk.diff ?? loaded.get(loadedKey(head, hunk));
  if (!diff)
    return (
      side === "RIGHT" && line >= hunk.new_range[0] && line < hunk.new_range[0] + hunk.new_range[1]
    );
  return diff.lines.some((each) =>
    side === "RIGHT"
      ? each.kind !== "remove" && each.new_line === line
      : each.kind === "remove" && each.old_line === line,
  );
}

/** The hunk of the pull request's diff with this line of `path`, which
 *  GitHub needs for a comment on it: a commit's own diff may show lines it
 *  lacks. */
function hunkWith(document: ReviewDocument, path: string, side: "RIGHT" | "LEFT", line: number) {
  return document.index.hunks.find(
    (hunk) =>
      (hunk.path === path || hunk.old_path === path) &&
      holds(hunk, document.review.head, side, line),
  );
}

/** The line of the pull request's diff at `at`, or the lines selected in one
 *  diff on one side, as a place; none off a diff or off the pull request's
 *  lines. */
export function diffPlaceAt(
  document: ReviewDocument,
  at: Element,
  selection: Selection | null = null,
): CommentPlace | null {
  const row = at.closest<HTMLElement>(ROW);
  const table = row?.closest<HTMLElement>("[data-diff-path]");
  const path = table?.dataset.diffPath;
  if (!row || !table || !path) return null;
  const end = rowLine(row);
  if (!end || !hunkWith(document, path, end.side, end.line)) return null;
  // Lines selected in the same diff, on the same side, around the row
  // clicked, make a range, when one hunk of the pull request's diff has
  // both ends: GitHub takes no range across hunks or off its diff.
  if (selection && !selection.isCollapsed && selection.containsNode(row, true)) {
    const lines = [selection.anchorNode, selection.focusNode].map((node) => {
      const each = elementOf(node)?.closest<HTMLElement>(ROW);
      return each && table.contains(each) ? rowLine(each) : null;
    });
    if (lines.every((each) => each?.side === end.side)) {
      const [first, last] = lines.map((each) => each!.line).sort((a, b) => a - b) as [
        number,
        number,
      ];
      const hunk = first < last ? hunkWith(document, path, end.side, first) : undefined;
      if (hunk && holds(hunk, document.review.head, end.side, last))
        return { path, line: last, side: end.side, start_line: first };
    }
  }
  return { path, line: end.line, side: end.side };
}

/** The diff line a tile's frame marked on itself for a right click in it
 *  (`data-comment-place`), when that line is the pull request's. */
function markedPlace(
  document: ReviewDocument,
  at: Element,
  holder: HTMLElement | null,
): CommentPlace | null {
  const marked = at.closest<HTMLElement>("[data-comment-place]");
  if (!marked || (holder && !holder.contains(marked))) return null;
  try {
    const parsed: unknown = JSON.parse(marked.dataset.commentPlace ?? "");
    if (typeof parsed !== "object" || parsed === null) return null;
    const { path, line, side } = parsed as Record<string, unknown>;
    if (typeof path !== "string" || typeof line !== "number") return null;
    if (side !== "RIGHT" && side !== "LEFT") return null;
    return hunkWith(document, path, side, line) ? { path, line, side } : null;
  } catch {
    return null;
  }
}

/** A section's comment, read from the baum.review/2 document when the
 *  baum.review/1 one has no section by that ID. */
function sectionStart(document: ReviewDocument, id: string): CommentStart | null {
  const start = commentTarget(document, { kind: "section", id });
  if (start.target.kind === "section") return start;
  const section = reviewOf(document).sections.find((each) => each.id === id);
  if (!section) return null;
  const hunks = new Map(document.index.hunks.map((hunk) => [hunk.id, hunk]));
  const place = placeOf(
    section.hunks.slice(0, 1).map((hunk) => ({ type: "hunk" as const, id: hunk })),
    hunks,
  );
  return { target: { kind: "section", id, title: section.title }, place, head: start.head };
}

/** What a comment started at `at` (the element right-clicked, or the block
 *  the keys are on) is on, and where it lands: the tile, risk or section
 *  around it, else `fallback` (what is being read); on the diff line under
 *  it (or the lines selected) when that line is the pull request's, else on
 *  the code the nearest item around it cites, else where its target lands.
 *  Null in a part that takes no comment. */
export function commentAt(
  document: ReviewDocument | null,
  at: Element | null,
  fallback: CommentStart,
  selection: Selection | null = null,
): CommentStart | null {
  if (!at) return fallback;
  if (at.closest("[data-comment-off]")) return null;
  if (!document) return fallback;
  const holder = at.closest<HTMLElement>(
    "[data-tile], [data-comment-risk], [data-comment-section]",
  );
  let start = fallback;
  if (holder?.dataset.tile !== undefined) {
    const tile = holder.dataset.tile;
    if (reviewOf(document).tiles.some((each) => each.id === tile))
      start = commentTarget(document, { kind: "tile", id: tile });
  } else if (holder?.dataset.commentRisk) {
    const hunks = new Map(document.index.hunks.map((hunk) => [hunk.id, hunk]));
    start = {
      target: {
        kind: "risk",
        id: holder.dataset.commentRisk,
        title: holder.dataset.commentTitle || fallback.target.title,
      },
      place: placeOf(citesOf(holder), hunks) ?? fallback.place,
      head: document.review.head,
    };
  } else if (holder?.dataset.commentSection) {
    start = sectionStart(document, holder.dataset.commentSection) ?? fallback;
  }
  const line = diffPlaceAt(document, at, selection) ?? markedPlace(document, at, holder);
  if (line) return { ...start, place: line };
  // An item inside the target (a point of a section) places it on its code.
  const cited = at.closest<HTMLElement>("[data-comment-cites]");
  if (cited && (!holder || holder.contains(cited))) {
    const hunks = new Map(document.index.hunks.map((hunk) => [hunk.id, hunk]));
    const place = placeOf(citesOf(cited), hunks);
    if (place) return { ...start, place };
  }
  return start;
}
