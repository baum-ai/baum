export type Match = { line: number; start: number; end: number };

/** `text` lowercased one UTF-16 unit at a time, keeping any unit whose
 *  lowercase is longer, so the result is as long as the text and an offset in
 *  one is an offset in the other. */
export function foldCase(text: string) {
  let folded = "";
  for (let at = 0; at < text.length; at++) {
    const lower = text[at]!.toLowerCase();
    folded += lower.length === 1 ? lower : text[at];
  }
  return folded;
}

/** The matches of `query` in each of the lines, in order, none overlapping
 *  within a line. An empty query matches nothing. */
export function findMatches(lines: readonly string[], query: string, caseSensitive: boolean) {
  const matches: Match[] = [];
  if (!query) return matches;
  const needle = caseSensitive ? query : foldCase(query);
  lines.forEach((text, line) => {
    const hay = caseSensitive ? text : foldCase(text);
    for (let at = hay.indexOf(needle); at >= 0; at = hay.indexOf(needle, at + needle.length))
      matches.push({ line, start: at, end: at + needle.length });
  });
  return matches;
}

/** The match a step lands on, going round at either end. */
export function stepMatch(current: number, count: number, forward: boolean) {
  if (count === 0) return 0;
  return (current + (forward ? 1 : -1) + count) % count;
}

/** "3 of 12", "No matches", or nothing before anything is typed. */
export function matchLabel(query: string, current: number, count: number) {
  if (!query) return "";
  return count === 0 ? "No matches" : `${current + 1} of ${count}`;
}

/** The highlight names of a find bar. Two compared versions each have one, in
 *  its own slot, and `::highlight()` takes fixed names, so style.css names
 *  both slots. */
const names = (slot: number) => ({
  all: `code-find-${slot}`,
  current: `code-find-current-${slot}`,
});

/** The CSS Custom Highlight API, where the browser has it (Chromium does;
 *  jsdom does not). */
function registry(): HighlightRegistry | null {
  return typeof CSS !== "undefined" && "highlights" in CSS && typeof Highlight !== "undefined"
    ? CSS.highlights
    : null;
}

/** Marks every range, and the current one apart from the rest. */
export function paintMatches(slot: number, ranges: Range[], current: number) {
  const highlights = registry();
  if (!highlights) return;
  if (ranges.length === 0) return clearMatches(slot);
  const name = names(slot);
  highlights.set(name.all, new Highlight(...ranges));
  const at = ranges[current];
  if (at) highlights.set(name.current, new Highlight(at));
  else highlights.delete(name.current);
}

export function clearMatches(slot: number) {
  const highlights = registry();
  const name = names(slot);
  highlights?.delete(name.all);
  highlights?.delete(name.current);
}

export type CodeLine = { text: string; nodes: { node: Text; start: number }[] };

/** The text of each code line under `root`: the cell after the line numbers
 *  and the +/− mark, of the rows that are lines (not a hunk's header or the
 *  notes under it, which may hold tables of their own). The syntax highlighter splits a line into several text
 *  nodes, so they are kept to place a range. */
export function codeLines(root: Element): CodeLine[] {
  return [
    ...root.querySelectorAll(
      "tr[data-new-line] > td:nth-child(4), tr[data-old-line] > td:nth-child(4)",
    ),
  ].map(cellLine);
}

/** The text of one code cell, with its text nodes. */
export function cellLine(cell: Element): CodeLine {
  const nodes: CodeLine["nodes"] = [];
  let text = "";
  const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    nodes.push({ node: node as Text, start: text.length });
    text += node.textContent ?? "";
  }
  return { text, nodes };
}

/** A range over characters `start` to `end` of a line made of `line.nodes`. */
export function rangeOf(line: CodeLine, start: number, end: number): Range | null {
  const within = (offset: number, atEnd: boolean) =>
    line.nodes.find(
      ({ node, start: from }) =>
        offset >= from && (atEnd ? offset <= from + node.length : offset < from + node.length),
    );
  const first = within(start, false);
  const last = within(end, true);
  if (!first || !last) return null;
  const range = document.createRange();
  range.setStart(first.node, start - first.start);
  range.setEnd(last.node, end - last.start);
  return range;
}
