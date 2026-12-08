import { describe, expect, it } from "vitest";
import { buildFileTree, dirHolds, treeFiles, visibleRows, type TreeNode } from "./file-tree";
import type { ViewFile } from "./model";

const file = (path: string) => ({ path, group: "Code", hunks: [], sections: [] }) as ViewFile;

const shape = (nodes: TreeNode[]): unknown[] =>
  nodes.map((node) => (node.kind === "file" ? node.name : { [node.name]: shape(node.children) }));

describe("the file tree", () => {
  const files = [
    file("go.mod"),
    file("oss/internal/jobs/run.go"),
    file("oss/internal/jobs/queue.go"),
    file("oss/internal/remote/relay.go"),
    file("oss/README.md"),
    file("docs/guide/a.md"),
  ];

  it("puts directories first, then files by name, and joins a chain of single directories", () => {
    expect(shape(buildFileTree(files))).toEqual([
      { "docs/guide": ["a.md"] },
      {
        oss: [
          { internal: [{ jobs: ["queue.go", "run.go"] }, { remote: ["relay.go"] }] },
          "README.md",
        ],
      },
      "go.mod",
    ]);
  });

  it("keeps the full path of a joined directory", () => {
    const [docs] = buildFileTree(files);
    expect(docs).toMatchObject({ kind: "dir", path: "docs/guide", name: "docs/guide" });
  });

  it("lists the files in the order they are drawn", () => {
    expect(treeFiles(buildFileTree(files)).map((each) => each.path)).toEqual([
      "docs/guide/a.md",
      "oss/internal/jobs/queue.go",
      "oss/internal/jobs/run.go",
      "oss/internal/remote/relay.go",
      "oss/README.md",
      "go.mod",
    ]);
  });

  it("draws the rows of the open directories with their depth and parent", () => {
    const rows = visibleRows(buildFileTree(files), (dir) => dir.path !== "oss/internal");
    expect(rows.map((row) => [row.key, row.depth, row.parent, row.open])).toEqual([
      ["docs/guide", 0, null, true],
      ["docs/guide/a.md", 1, "docs/guide", false],
      ["oss", 0, null, true],
      ["oss/internal", 1, "oss", false],
      ["oss/README.md", 1, "oss", false],
      ["go.mod", 0, null, false],
    ]);
  });

  it("knows which directories hold a path", () => {
    const [docs, oss] = buildFileTree(files);
    if (docs?.kind !== "dir" || oss?.kind !== "dir") throw new Error("expected directories");
    expect(dirHolds(oss, "oss/README.md")).toBe(true);
    expect(dirHolds(docs, "oss/README.md")).toBe(false);
    expect(dirHolds(oss, "ossify/x.go")).toBe(false);
  });
});
