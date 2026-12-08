import { describe, expect, it } from "vitest";
import { codeLines, findMatches, foldCase, matchLabel, rangeOf, stepMatch } from "./find-in-file";

describe("finding in the code lines", () => {
  const lines = ["func Run() {", "  run := Run", "", "RUN"];

  it("finds every match, line by line, ignoring case by default", () => {
    expect(findMatches(lines, "run", false)).toEqual([
      { line: 0, start: 5, end: 8 },
      { line: 1, start: 2, end: 5 },
      { line: 1, start: 9, end: 12 },
      { line: 3, start: 0, end: 3 },
    ]);
  });

  it("matches the case when asked", () => {
    expect(findMatches(lines, "Run", true).map((match) => match.line)).toEqual([0, 1]);
  });

  it("has no matches for an empty query and none overlapping", () => {
    expect(findMatches(lines, "", false)).toEqual([]);
    expect(findMatches(["aaaa"], "aa", false)).toHaveLength(2);
  });

  it("steps round at either end", () => {
    expect(stepMatch(2, 3, true)).toBe(0);
    expect(stepMatch(0, 3, false)).toBe(2);
    expect(stepMatch(0, 0, true)).toBe(0);
  });

  it("says where the reader is", () => {
    expect(matchLabel("", 0, 0)).toBe("");
    expect(matchLabel("x", 0, 0)).toBe("No matches");
    expect(matchLabel("x", 2, 12)).toBe("3 of 12");
  });
});

describe("finding across letters whose lowercase is longer", () => {
  it("keeps offsets in the text's own UTF-16 units", () => {
    expect(foldCase("İA")).toHaveLength(2);
    expect(findMatches(["İx İa"], "a", false)).toEqual([{ line: 0, start: 4, end: 5 }]);
    expect(findMatches(["😀 Run"], "run", false)).toEqual([{ line: 0, start: 3, end: 6 }]);
  });
});

describe("finding in the drawn diff", () => {
  it("leaves a hunk's notes, with tables of their own, out", () => {
    const root = document.createElement("div");
    root.innerHTML =
      "<table><tbody><tr data-new-line='1'><td>1</td><td>1</td><td>+</td><td>code</td></tr><tr><td colspan=4><table><tbody><tr><td>a</td><td>b</td><td>c</td><td>note cell</td></tr></tbody></table></td></tr></tbody></table>";
    expect(codeLines(root).map((line) => line.text)).toEqual(["code"]);
  });

  it("reads only the code cell and places a range across the nodes of a highlighted line", () => {
    const root = document.createElement("div");
    root.innerHTML =
      "<table><tbody><tr data-new-line='1'><td>1</td><td>1</td><td>+</td><td><span>func </span><span>Run</span>()</td></tr><tr><td colspan=4>@@ header</td></tr></tbody></table>";
    const [line, ...rest] = codeLines(root);
    expect(rest).toHaveLength(0);
    expect(line?.text).toBe("func Run()");
    expect(rangeOf(line!, 3, 7)?.toString()).toBe("c Ru");
  });
});
