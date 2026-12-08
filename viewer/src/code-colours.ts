import type { HighlightToken } from "./highlight";

/** A colour literal in a line of code: where it is and the CSS colour it
 *  names (the literal itself). */
export type CodeColour = { start: number; end: number; colour: string };

const COMMENT = "var(--syntax-token-comment)";

/** `#rgb`, `#rgba`, `#rrggbb` and `#rrggbbaa`, not inside a word, an HTML
 *  entity (`&#123;`) or a URL fragment. */
const HEX = /(?<![\w&#/-])#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3,4})(?![\w-])/gi;

/** A CSS colour function with literal arguments only: `rgb(0 0 0 / 50%)`,
 *  `hsla(120, 50%, 50%, .3)`, `oklch(0.7 0.1 200deg)`. One with a variable or
 *  a template placeholder in it is not a colour the page can draw. */
const FUNCTION =
  /(?<![\w-])(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch)\((?=[^()]*\d)(?:[\d.%\s,/+-]|deg|g?rad|turn|none)*\)/gi;

/** What follows a CSS id selector (`#fade {`, `#bead:hover`), so an id spelt
 *  in hex digits is not taken for a colour. */
const SELECTOR_AFTER = /^\s*[{.:[>~+]/;

/** The colour literals in a line. A hex literal of digits only (`#123`,
 *  `#1648`) reads as an issue or pull request number as often as a colour,
 *  so it counts only where the tokens show it is code, not a comment; and a
 *  four-digit one never does. */
export function codeColours(text: string, tokens?: readonly HighlightToken[] | null): CodeColour[] {
  if (!text.includes("#") && !text.includes("(")) return [];
  const found: CodeColour[] = [];
  for (const match of text.matchAll(HEX)) {
    const start = match.index;
    const end = start + match[0].length;
    if (SELECTOR_AFTER.test(text.slice(end))) continue;
    if (/^#\d+$/.test(match[0])) {
      if (match[0].length === 5) continue;
      const color = tokenAt(tokens, start)?.color;
      if (!color || color === COMMENT) continue;
    }
    found.push({ start, end, colour: match[0] });
  }
  for (const match of text.matchAll(FUNCTION)) {
    found.push({ start: match.index, end: match.index + match[0].length, colour: match[0] });
  }
  return found.toSorted((a, b) => a.start - b.start);
}

function tokenAt(tokens: readonly HighlightToken[] | null | undefined, index: number) {
  if (!tokens) return undefined;
  let offset = 0;
  for (const token of tokens) {
    offset += token.content.length;
    if (index < offset) return token;
  }
  return undefined;
}
