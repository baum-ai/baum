import type { ViewFile } from "./model";

/** A directory of the file tree. A chain of directories with one directory
 *  each and no file is one node (`oss/internal/jobs`), so the tree never has a
 *  row with a single row under it. */
export type TreeDir = {
  kind: "dir";
  /** The full path of the node's deepest directory; the node's identity. */
  path: string;
  /** The node's name, which is several path parts when a chain was joined. */
  name: string;
  children: TreeNode[];
};

export type TreeLeaf = { kind: "file"; file: ViewFile; name: string };
export type TreeNode = TreeDir | TreeLeaf;

type Draft = { name: string; dirs: Map<string, Draft>; files: ViewFile[] };

const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

/** The changed files as a tree: directories first by name, then the files of
 *  each directory by name. */
export function buildFileTree(files: readonly ViewFile[]): TreeNode[] {
  const root: Draft = { name: "", dirs: new Map(), files: [] };
  for (const file of files) {
    let at = root;
    for (const part of file.path.split("/").slice(0, -1)) {
      let next = at.dirs.get(part);
      if (!next) {
        next = { name: part, dirs: new Map(), files: [] };
        at.dirs.set(part, next);
      }
      at = next;
    }
    at.files.push(file);
  }
  const finish = (draft: Draft, prefix: string): TreeNode[] => {
    const dirs = [...draft.dirs.values()]
      .toSorted((a, b) => a.name.localeCompare(b.name))
      .map((child): TreeDir => {
        let inner = child;
        let name = child.name;
        while (inner.files.length === 0 && inner.dirs.size === 1) {
          inner = [...inner.dirs.values()][0]!;
          name = `${name}/${inner.name}`;
        }
        const path = prefix ? `${prefix}/${name}` : name;
        return { kind: "dir", path, name, children: finish(inner, path) };
      });
    const leaves = draft.files
      .toSorted((a, b) => baseName(a.path).localeCompare(baseName(b.path)))
      .map((file): TreeLeaf => ({ kind: "file", file, name: baseName(file.path) }));
    return [...dirs, ...leaves];
  };
  return finish(root, "");
}

/** One drawn row of the tree. */
export type TreeRow = {
  node: TreeNode;
  /** The row's id: a directory's path, a file's path. */
  key: string;
  depth: number;
  /** The directory's row that holds this one, if any. */
  parent: string | null;
  open: boolean;
};

/** The rows on show, depth first, skipping what is inside a closed directory. */
export function visibleRows(nodes: TreeNode[], isOpen: (dir: TreeDir) => boolean): TreeRow[] {
  const rows: TreeRow[] = [];
  const walk = (list: TreeNode[], depth: number, parent: string | null) => {
    for (const node of list) {
      if (node.kind === "file") {
        rows.push({ node, key: node.file.path, depth, parent, open: false });
        continue;
      }
      const open = isOpen(node);
      rows.push({ node, key: node.path, depth, parent, open });
      if (open) walk(node.children, depth + 1, node.path);
    }
  };
  walk(nodes, 0, null);
  return rows;
}

/** Every file of the tree in the order it is drawn. */
export function treeFiles(nodes: TreeNode[]): ViewFile[] {
  return nodes.flatMap((node) => (node.kind === "file" ? [node.file] : treeFiles(node.children)));
}

/** Whether `dir` holds `path`. */
export function dirHolds(dir: TreeDir, path: string) {
  return path.startsWith(`${dir.path}/`);
}
