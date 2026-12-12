import { describe, expect, it } from "vitest";
import type { Tile } from "../types";
import { isBuiltinType, readerLayout } from "./library";

function custom(builtin: unknown, title = "Schema changes"): Tile {
  return {
    id: "schema_change",
    type: "custom",
    title,
    state: "ready",
    data: {},
    definition: {
      name: "schema_change",
      title,
      digest: `sha256:${"a".repeat(64)}`,
      kit: 1,
      sizes: ["half"],
      builtin,
    },
  } as unknown as Tile;
}

describe("built-in library tiles", () => {
  it("keeps the saved frame and accepts a second digest only on a ready built-in", () => {
    const tile = custom(true);
    const digest = "sha256:" + "b".repeat(64);
    const dual = { ...tile, definition: { ...(tile.definition as object), reader_digest: digest } };
    expect(readerLayout(dual)?.digest).toBe(digest);
    expect(dual.definition).toMatchObject({ digest: "sha256:" + "a".repeat(64) });
    expect(readerLayout(tile)).toBeNull();
    expect(readerLayout({ ...dual, state: "pending" })).toBeNull();
    expect(
      readerLayout({ ...dual, definition: { ...dual.definition, builtin: false } }),
    ).toBeNull();
    expect(
      readerLayout({ ...dual, definition: { ...dual.definition, reader_digest: "not a digest" } }),
    ).toBeNull();
  });

  it("are baum's own only when the daemon marks them", () => {
    expect(isBuiltinType(custom(true))).toBe(true);
    // Anything but the daemon's mark is custom, whatever it is called.
    for (const mark of [undefined, "true", 1, false])
      expect(isBuiltinType(custom(mark))).toBe(false);
    expect(isBuiltinType({ ...custom(true), type: "table" } as Tile)).toBe(false);
  });
});
