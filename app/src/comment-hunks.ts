import type { IndexedHunk } from "@baum/viewer/review-document";

type HunkDiff = NonNullable<IndexedHunk["diff"]>;

// The code of hunks a saved review left out (`StripHunkEvidence`), as the
// file view or code tile read it from the pull request's patch, by the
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
export function holds(hunk: IndexedHunk, head: string, side: "RIGHT" | "LEFT", line: number) {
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
