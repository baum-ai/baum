import { useEffect, useRef, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { ArrowDownIcon, ArrowUpIcon } from "@baum/viewer/components/icons";
import { fieldClassName } from "@baum/viewer/components/primitive-classes";
import { CloseButton, IconButton } from "@baum/viewer/components/ui";
import { MAC } from "../shortcuts";
import {
  clearMatches,
  codeLines,
  findMatches,
  matchLabel,
  paintMatches,
  rangeOf,
  stepMatch,
} from "./find-in-file";

/** ⌘G, or ⇧⌘G (Ctrl elsewhere): the next and previous match. */
const isStepKey = (event: KeyboardEvent) =>
  event.key.toLowerCase() === "g" &&
  !event.altKey &&
  !event.isComposing &&
  event.metaKey === MAC &&
  event.ctrlKey !== MAC;

/** Find in the open file, pinned at the top of the diff's column: searches the
 *  text of the diff's code lines (not their numbers or marks) and marks the
 *  matches with the CSS Custom Highlight API, so the diff itself is not
 *  touched. The diff is read again when its DOM changes, as the syntax
 *  highlighter swaps the text after the first draw. */
export function FindBar({
  rootId,
  path,
  generated,
  focus,
  slot,
  isActive,
  onClose,
}: {
  /** The id of the open file's section. */
  rootId: string;
  path: string;
  /** The file is generated, so its diff may be folded. */
  generated: boolean;
  /** Counts up each time the key asks for the field. */
  focus: number;
  /** Which compared pane's highlight names the bar uses (0 when alone). */
  slot: number;
  /** Whether the keys that reach the page (⌘G) are this bar's to take. */
  isActive: () => boolean;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [current, setCurrent] = useState(0);
  const [ranges, setRanges] = useState<Range[]>([]);
  const [lineCount, setLineCount] = useState(0);
  const [version, setVersion] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const bar = useRef<HTMLDivElement>(null);
  const scrolled = useRef("");

  // biome-ignore lint/correctness/useExhaustiveDependencies: each ask for the field focuses it
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, [focus]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: another file is another section
  useEffect(() => {
    const root = document.getElementById(rootId);
    if (!root) return;
    let timer: number | undefined;
    const observer = new MutationObserver(() => {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => setVersion((value) => value + 1), 120);
    });
    observer.observe(root, { childList: true, subtree: true, characterData: true });
    return () => {
      observer.disconnect();
      window.clearTimeout(timer);
    };
  }, [rootId, path]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: `version` is the diff's DOM changing
  useEffect(() => {
    const root = document.getElementById(rootId);
    const lines = root ? codeLines(root) : [];
    const found = findMatches(
      lines.map((line) => line.text),
      query,
      caseSensitive,
    );
    setRanges(
      found.flatMap((match) => {
        const range = rangeOf(lines[match.line]!, match.start, match.end);
        return range ? [range] : [];
      }),
    );
    setLineCount(lines.length);
  }, [rootId, path, query, caseSensitive, version]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: a new search or file starts at its first match
  useEffect(() => setCurrent(0), [query, caseSensitive, path]);

  const count = ranges.length;
  const at = Math.min(current, Math.max(count - 1, 0));

  useEffect(() => {
    paintMatches(slot, ranges, at);
  }, [slot, ranges, at]);
  useEffect(() => () => clearMatches(slot), [slot]);

  // The current match comes to the middle, once per search, file and step: a
  // redraw of the same diff does not take the reader back to it.
  useEffect(() => {
    const range = ranges[at];
    const key = `${query}\0${caseSensitive}\0${path}\0${at}`;
    if (!range || scrolled.current === key) return;
    scrolled.current = key;
    range.startContainer.parentElement?.scrollIntoView?.({ block: "center" });
  }, [ranges, at, query, caseSensitive, path]);

  const step = (forward: boolean) => setCurrent(stepMatch(at, count, forward));
  const latest = useRef(step);
  const latestActive = useRef(isActive);
  useEffect(() => {
    latest.current = step;
    latestActive.current = isActive;
  });

  // ⌘G steps on from anywhere in the pane. ⇧⌘G goes back only from the bar
  // (its own handler, which comes before the page's), since elsewhere it
  // opens the pull request on GitHub.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.shiftKey || !isStepKey(event) || !latestActive.current())
        return;
      event.preventDefault();
      latest.current(true);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const folded = generated && lineCount === 0;
  const label = folded ? "Folded: show the diff to search it" : matchLabel(query, at, count);
  return (
    <div
      ref={bar}
      role="search"
      aria-label="Find in file"
      onKeyDown={(event) => {
        if (!isStepKey(event.nativeEvent)) return;
        event.preventDefault();
        event.stopPropagation();
        step(!event.shiftKey);
      }}
      className="sticky top-0 z-10 mb-3 flex items-center gap-1.5 rounded-md border border-default bg-surface-card p-1.5 shadow-raised"
    >
      <input
        ref={input}
        type="search"
        aria-label="Find in file"
        placeholder="Find in file"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter") {
            event.preventDefault();
            step(!event.shiftKey);
          } else if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            onClose();
          }
        }}
        className={cn(fieldClassName(), "min-w-0 flex-1 py-1 text-base")}
      />
      <span
        role="status"
        aria-live="polite"
        className={cn(
          "flex-none px-1 text-xs tabular-nums",
          count === 0 && query ? "text-status-critical" : "text-tertiary",
        )}
      >
        {label}
      </span>
      <IconButton label="Previous match" disabled={count === 0} onClick={() => step(false)}>
        <ArrowUpIcon />
      </IconButton>
      <IconButton label="Next match" disabled={count === 0} onClick={() => step(true)}>
        <ArrowDownIcon />
      </IconButton>
      <button
        type="button"
        aria-pressed={caseSensitive}
        title="Match case"
        aria-label="Match case"
        onClick={() => setCaseSensitive((value) => !value)}
        className={cn(
          "inline-flex h-7 w-7 flex-none cursor-pointer items-center justify-center rounded-sm font-mono text-xs font-medium",
          FOCUS_RING,
          caseSensitive
            ? "bg-surface-selected text-primary"
            : "text-tertiary hover:bg-surface-hover hover:text-primary",
        )}
      >
        Aa
      </button>
      <CloseButton label="Close find" onClick={onClose} />
    </div>
  );
}
