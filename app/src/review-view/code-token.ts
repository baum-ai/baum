import { cellLine, type CodeLine, rangeOf } from "./find-in-file";

export type Token = { start: number; end: number; text: string };

/** The code unit at `at` starts or continues an identifier: a letter, a
 *  digit, `_` or `$` of any script. */
const IDENTIFIER = /[\p{L}\p{N}_$]/u;

function identifierUnit(text: string, at: number): boolean {
  const unit = text.charCodeAt(at);
  if (Number.isNaN(unit)) return false;
  // The low half of a pair is read with its high half.
  const from = unit >= 0xdc00 && unit <= 0xdfff && at > 0 ? at - 1 : at;
  const point = text.codePointAt(from);
  return point !== undefined && IDENTIFIER.test(String.fromCodePoint(point));
}

/** The identifier at a caret `offset` (UTF-16 units) of `text`: the one the
 *  caret is in or touches, preferring the one it is before. Null off one, and
 *  for a number. */
export function identifierAt(text: string, offset: number): Token | null {
  let at = offset;
  if (!identifierUnit(text, at)) {
    if (at > 0 && identifierUnit(text, at - 1)) at -= 1;
    else return null;
  }
  let start = at;
  while (start > 0 && identifierUnit(text, start - 1)) start--;
  let end = at + 1;
  while (end < text.length && identifierUnit(text, end)) end++;
  if (/^\p{N}/u.test(text.slice(start, end))) return null;
  return { start, end, text: text.slice(start, end) };
}

/** A line of code in a page: the diff's rows (new side only) and the file
 *  view's. `line` is the 1-based line of the file at the head. */
export type CodeRow = { line: number; row: HTMLElement; cell: HTMLElement };

export function rowOf(from: EventTarget | Node | null): CodeRow | null {
  const element = from instanceof Element ? from : from instanceof Node ? from.parentElement : null;
  const diff = element?.closest<HTMLElement>("tr[data-new-line]");
  if (diff) {
    const cell = diff.children[3] as HTMLElement | undefined;
    return cell ? { line: Number(diff.dataset.newLine), row: diff, cell } : null;
  }
  const file = element?.closest<HTMLElement>(".local-file-line[data-line]");
  const cell = file?.querySelector<HTMLElement>(".local-file-text");
  return file && cell ? { line: Number(file.dataset.line), row: file, cell } : null;
}

/** The caret offset in `cell`'s text for a node and offset of the DOM. */
export function offsetInCell(cell: HTMLElement, node: Node, offset: number): number | null {
  if (!cell.contains(node)) return null;
  const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
  let total = 0;
  for (let each = walker.nextNode(); each; each = walker.nextNode()) {
    if (each === node) return total + offset;
    total += each.textContent?.length ?? 0;
  }
  // An element: the offset counts its children.
  if (node instanceof Element) {
    const before = document.createRange();
    before.setStart(cell, 0);
    before.setEnd(node, Math.min(offset, node.childNodes.length));
    return before.toString().length;
  }
  return null;
}

function caretAt(x: number, y: number): { node: Node; offset: number } | null {
  const doc = document as Document & {
    caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null;
    caretRangeFromPoint?: (x: number, y: number) => Range | null;
  };
  const position = doc.caretPositionFromPoint?.(x, y);
  if (position) return { node: position.offsetNode, offset: position.offset };
  const range = doc.caretRangeFromPoint?.(x, y);
  return range ? { node: range.startContainer, offset: range.startOffset } : null;
}

export type Target = {
  line: number;
  /** 0-based UTF-16 index of the identifier's start in the line. */
  character: number;
  text: string;
  row: HTMLElement;
  range: Range;
};

/** The target a caret offset of a row names, with the range over it. */
export function targetIn(found: CodeRow, offset: number): Target | null {
  const line: CodeLine = cellLine(found.cell);
  const token = identifierAt(line.text, offset);
  if (!token) return null;
  const range = rangeOf(line, token.start, token.end);
  if (!range) return null;
  return {
    line: found.line,
    character: token.start,
    text: token.text,
    row: found.row,
    range,
  };
}

/** The identifier under the pointer, only when the pointer is on its glyphs
 *  (not the blank to the right of the line). */
export function targetAtPoint(x: number, y: number, from: EventTarget | null): Target | null {
  const found = rowOf(from);
  if (!found) return null;
  const caret = caretAt(x, y);
  if (!caret) return null;
  const offset = offsetInCell(found.cell, caret.node, caret.offset);
  if (offset === null) return null;
  const target = targetIn(found, offset);
  if (!target) return null;
  const slack = 1;
  const over = [...target.range.getClientRects()].some(
    (rect) =>
      x >= rect.left - slack && x <= rect.right + slack && y >= rect.top && y <= rect.bottom,
  );
  return over ? target : null;
}

/** The identifier at the start of the page's selection (a word selected in
 *  a code line), within `root`. */
export function targetOfSelection(root: Element): Target | null {
  const selection = window.getSelection();
  if (!selection?.anchorNode || !root.contains(selection.anchorNode)) return null;
  const range = selection.rangeCount > 0 ? selection.getRangeAt(0) : null;
  const node = range?.startContainer ?? selection.anchorNode;
  const found = rowOf(node);
  if (!found) return null;
  const offset = offsetInCell(found.cell, node, range?.startOffset ?? selection.anchorOffset);
  return offset === null ? null : targetIn(found, offset);
}
