import { useSyncExternalStore } from "react";
import { EVERY_FILE, FILE_GROUPS, type FileFilter, type FileGroup } from "./model";

const HIDDEN_KEY = "baum.review.hiddenFileKinds";

/** The kinds left out are kept in this browser, so they are the same on the
 *  next pull request; storage can be missing or refuse a write, and the
 *  choice then holds for the page alone. The sections left out are a pull
 *  request's own, kept for the life of the page by review. */
let held: ReadonlySet<FileGroup> | null = null;
const sectionsOf = new Map<string, ReadonlySet<string>>();
const listeners = new Set<() => void>();
// The snapshot handed to React, made again only when the choice changes.
const snapshots = new Map<string, FileFilter>();

function readHidden(): ReadonlySet<FileGroup> {
  if (held) return held;
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(HIDDEN_KEY) ?? "[]");
    if (Array.isArray(saved)) return new Set(FILE_GROUPS.filter((group) => saved.includes(group)));
  } catch {
    // Storage is missing or holds something else: every kind is shown.
  }
  return EVERY_FILE.hidden;
}

/** The filter of the review `key` (`repository#pull request`). */
export function readFileFilter(key: string): FileFilter {
  const hidden = readHidden();
  const hiddenSections = sectionsOf.get(key) ?? EVERY_FILE.hiddenSections;
  const last = snapshots.get(key);
  if (last && sameSet(last.hidden, hidden) && last.hiddenSections === hiddenSections) return last;
  const next = { hidden, hiddenSections };
  snapshots.set(key, next);
  return next;
}

export function setFileFilter(key: string, next: FileFilter) {
  try {
    localStorage.setItem(HIDDEN_KEY, JSON.stringify([...next.hidden]));
    held = null;
  } catch {
    // Not remembered; the choice stands for this page.
    held = next.hidden;
  }
  if (next.hiddenSections.size > 0) sectionsOf.set(key, next.hiddenSections);
  else sectionsOf.delete(key);
  for (const listener of listeners) listener();
}

/** Forgets every choice, for tests. */
export function resetFileFilter() {
  held = null;
  sectionsOf.clear();
  snapshots.clear();
  for (const listener of listeners) listener();
}

function sameSet<T>(a: ReadonlySet<T>, b: ReadonlySet<T>) {
  return a.size === b.size && [...a].every((each) => b.has(each));
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/** The file list's filter for the review `key` and how to change it. Every
 *  reader of it (the list, the keys that step through its files) shares one
 *  choice. */
export function useFileFilter(key: string): [FileFilter, (next: FileFilter) => void] {
  return [
    useSyncExternalStore(subscribe, () => readFileFilter(key)),
    (next) => setFileFilter(key, next),
  ];
}
