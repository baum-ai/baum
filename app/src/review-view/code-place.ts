/** Where Files changed is: a changed file's diff, or a whole file at the
 *  review's head. The selection's `tile_item` carries it as one string, so a
 *  place is a link, and Back is the browser's:
 *
 *  - a bare `path`: a changed file's diff (what older links hold; no line is
 *    ever read off it);
 *  - `diff:path#L42`: the diff, at a line when given;
 *  - `file:path#L42`: the whole file of the repository at the head;
 *  - `external:/abs/path#L42`: a file outside the repository (a dependency or
 *    the language's library), read-only.
 *
 *  A prefix is always written when there is a line or a view other than the
 *  diff, or when a bare path would itself start with a prefix. */
export type CodeTarget = {
  path: string;
  line?: number;
  whole?: "repo" | "external";
};

const PREFIXES = ["diff:", "file:", "external:"] as const;
const LINE = /#L(\d+)$/;

export function formatCodeItem({ path, line, whole }: CodeTarget): string {
  const prefix = whole === "repo" ? "file:" : whole === "external" ? "external:" : "diff:";
  const bare = !whole && !line && !PREFIXES.some((known) => path.startsWith(known));
  // `#L0` ends a prefixed path that itself ends like a line mark.
  const mark = line ? `#L${line}` : !bare && LINE.test(path) ? "#L0" : "";
  return `${bare ? "" : prefix}${path}${mark}`;
}

export function parseCodeItem(item: string): CodeTarget {
  const prefix = PREFIXES.find((known) => item.startsWith(known));
  if (!prefix) return { path: item };
  const rest = item.slice(prefix.length);
  const found = LINE.exec(rest);
  const line = found ? Number(found[1]) : undefined;
  const path = found ? rest.slice(0, found.index) : rest;
  const whole = prefix === "file:" ? "repo" : prefix === "external:" ? "external" : undefined;
  return {
    path,
    ...(line && line > 0 ? { line } : {}),
    ...(whole ? { whole } : {}),
  };
}

/** Whether a changed file's diff shows the head's line: it is inside one of
 *  the hunks' new-side ranges. */
export function lineInHunks(hunks: readonly { new_range: [number, number] }[], line: number) {
  return hunks.some(({ new_range: [start, count] }) => line >= start && line < start + count);
}
