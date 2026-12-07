/** Where Files changed is: a changed file's diff, or a whole file at the
 *  review's head. The selection's `tile_item` carries it as one string, so a
 *  place is a link, and Back is the browser's:
 *
 *  - `path` and `path#L42`: a changed file's diff, at a line when given;
 *  - `file:path#L42`: the whole file of the repository at the head;
 *  - `external:/abs/path#L42`: a file outside the repository (a dependency or
 *    the language's library), read-only. */
export type CodeTarget = {
  path: string;
  line?: number;
  whole?: "repo" | "external";
};

const LINE = /#L(\d+)$/;

export function formatCodeItem({ path, line, whole }: CodeTarget): string {
  const prefix = whole === "repo" ? "file:" : whole === "external" ? "external:" : "";
  return `${prefix}${path}${line ? `#L${line}` : ""}`;
}

export function parseCodeItem(item: string): CodeTarget {
  const found = LINE.exec(item);
  const line = found ? Number(found[1]) : undefined;
  const rest = found ? item.slice(0, found.index) : item;
  const whole = rest.startsWith("file:")
    ? "repo"
    : rest.startsWith("external:")
      ? "external"
      : undefined;
  const path = whole === "repo" ? rest.slice(5) : whole === "external" ? rest.slice(9) : rest;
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
