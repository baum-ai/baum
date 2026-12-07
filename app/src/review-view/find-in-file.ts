export type Match = { line: number; start: number; end: number };

/** The matches of `query` in each of the lines, in order, none overlapping
 *  within a line. An empty query matches nothing. */
export function findMatches(lines: readonly string[], query: string, caseSensitive: boolean) {
  const matches: Match[] = [];
  if (!query) return matches;
  const needle = caseSensitive ? query : query.toLowerCase();
  lines.forEach((text, line) => {
    const lowered = caseSensitive ? text : text.toLowerCase();
    // Lowercasing changes the length of a few letters; such a line is
    // searched as it is, so the offsets stay the text's own.
    const hay = lowered.length === text.length ? lowered : text;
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

const ALL = "code-find";
const CURRENT = "code-find-current";

/** The CSS Custom Highlight API, where the browser has it (Chromium does;
 *  jsdom does not). */
function registry(): HighlightRegistry | null {
  return typeof CSS !== "undefined" && "highlights" in CSS && typeof Highlight !== "undefined"
    ? CSS.highlights
    : null;
}

/** Marks every range, and the current one apart from the rest. */
export function paintMatches(ranges: Range[], current: number) {
  const highlights = registry();
  if (!highlights) return;
  if (ranges.length === 0) return clearMatches();
  highlights.set(ALL, new Highlight(...ranges));
  const at = ranges[current];
  if (at) highlights.set(CURRENT, new Highlight(at));
  else highlights.delete(CURRENT);
}

export function clearMatches() {
  const highlights = registry();
  highlights?.delete(ALL);
  highlights?.delete(CURRENT);
}

export type CodeLine = { text: string; nodes: { node: Text; start: number }[] };

/** The text of each code line under `root`: the cell after the line numbers
 *  and the +/− mark. The syntax highlighter splits a line into several text
 *  nodes, so they are kept to place a range. */
export function codeLines(root: Element): CodeLine[] {
  return [...root.querySelectorAll("tbody tr > td:nth-child(4)")].map((cell) => {
    const nodes: CodeLine["nodes"] = [];
    let text = "";
    const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      nodes.push({ node: node as Text, start: text.length });
      text += node.textContent ?? "";
    }
    return { text, nodes };
  });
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
