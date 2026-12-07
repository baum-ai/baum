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
  it("round-trips a place", () => {
    for (const place of [
      { path: "a/b.go" },
      { path: "a/b.go", line: 12 },
      { path: "a/b.go", line: 3, whole: "repo" as const },
      { path: "/usr/lib/go/fmt/print.go", line: 9, whole: "external" as const },
    ])
      expect(parseCodeItem(formatCodeItem(place))).toEqual(place);
  });
  it("reads a path with no marks as a diff", () => {
    expect(parseCodeItem("a/b.go")).toEqual({ path: "a/b.go" });
    expect(parseCodeItem("a/b.go#L0")).toEqual({ path: "a/b.go" });
  });
  it("finds a line in the hunks' new side", () => {
    const hunks = [{ new_range: [10, 3] as [number, number] }];
    expect(lineInHunks(hunks, 10)).toBe(true);
    expect(lineInHunks(hunks, 12)).toBe(true);
    expect(lineInHunks(hunks, 13)).toBe(false);
  });
});
