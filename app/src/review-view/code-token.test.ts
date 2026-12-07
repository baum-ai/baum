import { describe, expect, it } from "vitest";
import { formatCodeItem, lineInHunks, parseCodeItem } from "./code-place";
import { identifierAt } from "./code-token";

describe("identifierAt", () => {
  it("takes the identifier the caret is in or touches", () => {
    const text = "return fooBar(baz_1, $el);";
    expect(identifierAt(text, 9)).toEqual({ start: 7, end: 13, text: "fooBar" });
    expect(identifierAt(text, 7)?.text).toBe("fooBar");
    expect(identifierAt(text, 13)?.text).toBe("fooBar");
    expect(identifierAt(text, 22)?.text).toBe("$el");
    expect(identifierAt(text, 15)?.text).toBe("baz_1");
  });
  it("is null off an identifier and on numbers", () => {
    expect(identifierAt("a  b", 2)).toBeNull();
    expect(identifierAt("x = 123;", 5)).toBeNull();
    expect(identifierAt("", 0)).toBeNull();
    expect(identifierAt("x1 = 2", 1)?.text).toBe("x1");
  });
  it("counts UTF-16 units and reads letters of any script", () => {
    const text = "const 名前 = 𝒳y;";
    expect(identifierAt(text, 7)).toEqual({ start: 6, end: 8, text: "名前" });
    const found = identifierAt(text, 12);
    expect(found?.text).toBe("𝒳y");
    expect(found?.start).toBe(11);
    expect(found?.end).toBe(14);
  });
});

describe("code items", () => {
  it("round-trips a place, however odd its path", () => {
    const paths = [
      "a/b.go",
      "file:a.go",
      "diff:a.go",
      "external:/x/y.go",
      "a#L12",
      "a#L12#L3",
      "dir/#L5",
      "/usr/lib/go/fmt/print.go",
    ];
    for (const path of paths)
      for (const line of [undefined, 1, 42])
        for (const whole of [undefined, "repo" as const, "external" as const]) {
          const place = { path, ...(line ? { line } : {}), ...(whole ? { whole } : {}) };
          expect(parseCodeItem(formatCodeItem(place))).toEqual(place);
        }
  });
  it("writes a bare path only for a plain diff", () => {
    expect(formatCodeItem({ path: "a/b.go" })).toBe("a/b.go");
    expect(formatCodeItem({ path: "a/b.go", line: 3 })).toBe("diff:a/b.go#L3");
    expect(formatCodeItem({ path: "file:a.go" })).toBe("diff:file:a.go");
  });
  it("reads an older bare link as a diff, and never parses a line off it", () => {
    expect(parseCodeItem("a/b.go")).toEqual({ path: "a/b.go" });
    expect(parseCodeItem("a/b.go#L12")).toEqual({ path: "a/b.go#L12" });
    expect(parseCodeItem("diff:a/b.go#L0")).toEqual({ path: "a/b.go" });
  });
  it("finds a line in the hunks' new side", () => {
    const hunks = [{ new_range: [10, 3] as [number, number] }];
    expect(lineInHunks(hunks, 10)).toBe(true);
    expect(lineInHunks(hunks, 12)).toBe(true);
    expect(lineInHunks(hunks, 13)).toBe(false);
  });
});
