import { foldCase } from "./find-in-file";
import type { ViewFile } from "./model";

/** Where a query's words match a path: the indices of the matched characters.
 *  Each space-separated word must be found, as a run of the path or else as
 *  characters in order (`rmgo` finds `remote.go`), without regard to case. A
 *  run in the file's name is preferred to one earlier in the path. */
export function matchPath(path: string, query: string): number[] | null {
  const words = foldCase(query).split(/\s+/).filter(Boolean);
  if (words.length === 0) return [];
  const text = foldCase(path);
  const nameStart = text.lastIndexOf("/") + 1;
  const marked = new Set<number>();
  for (const word of words) {
    const last = text.lastIndexOf(word);
    const run = last >= nameStart ? last : text.indexOf(word);
    if (run >= 0) {
      for (let at = run; at < run + word.length; at++) marked.add(at);
      continue;
    }
    // The characters in order, from the file's name when it holds them all.
    const chars = (from: number) => {
      const found: number[] = [];
      let at = from;
      for (const char of word) {
        at = text.indexOf(char, at);
        if (at < 0) return null;
        found.push(at++);
      }
      return found;
    };
    const found = chars(nameStart) ?? chars(0);
    if (!found) return null;
    for (const at of found) marked.add(at);
  }
  return [...marked].toSorted((a, b) => a - b);
}

/** The files whose path matches the query, in their order. A blank query
 *  keeps every file. */
export function filterFiles(files: readonly ViewFile[], query: string): ViewFile[] {
  if (!query.trim()) return [...files];
  return files.filter((file) => matchPath(file.path, query) !== null);
}
