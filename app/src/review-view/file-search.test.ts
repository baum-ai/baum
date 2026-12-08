import { describe, expect, it } from "vitest";
import { filterFiles, matchPath } from "./file-search";
import type { ViewFile } from "./model";

describe("searching the changed files", () => {
  it("needs every word, in any case, anywhere in the path", () => {
    expect(matchPath("oss/internal/jobs/run.go", "JOBS run")).not.toBeNull();
    expect(matchPath("oss/internal/jobs/run.go", "jobs relay")).toBeNull();
  });

  it("matches characters in order when a word is not a run", () => {
    expect(matchPath("oss/remote.go", "rmgo")).toEqual([4, 6, 11, 12]);
    expect(matchPath("oss/remote.go", "gor")).toBeNull();
  });

  it("marks a word in the file's name rather than one earlier on", () => {
    expect(matchPath("run/run.go", "run")).toEqual([4, 5, 6]);
  });

  it("indexes the path in UTF-16 units, as the name is drawn", () => {
    expect(matchPath("a/😀run.go", "run")).toEqual([4, 5, 6]);
  });

  it("matches everything with no words", () => {
    expect(matchPath("a.go", "  ")).toEqual([]);
  });

  it("keeps the files that match, in their order", () => {
    const files = ["a/x.go", "b/y.go", "a/z.md"].map((path) => ({ path }) as ViewFile);
    expect(filterFiles(files, "a/ .go").map((each) => each.path)).toEqual(["a/x.go"]);
    expect(filterFiles(files, "")).toHaveLength(3);
  });
});
