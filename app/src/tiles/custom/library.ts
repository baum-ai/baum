import { isRecord, type Tile } from "../types";

/** Whether a custom tile is of a built-in library type: the daemon marks
 *  its served definition `builtin: true` only when the stored definition's
 *  content has a built-in type's digest, current or past. The page names
 *  such a tile as baum's own and still mounts it in its sandboxed frame; it
 *  never decides this from anything else the tile carries. */
export function isBuiltinType(tile: Tile): boolean {
  return (
    tile.type === "custom" &&
    (tile.definition as { builtin?: unknown } | null | undefined)?.builtin === true
  );
}

/** The server may offer a second, data-compatible built-in frame.
 * Never change the tile given to comments, saves or the tile library. */
export function readerLayout(tile: Tile) {
  const definition = tile.definition;
  if (!isBuiltinType(tile) || tile.state !== "ready" || !isRecord(definition)) return null;
  const digest = definition.reader_digest;
  if (
    typeof digest !== "string" ||
    !/^sha256:[0-9a-f]{64}$/.test(digest) ||
    digest === definition.digest
  )
    return null;
  return { ...definition, digest };
}
