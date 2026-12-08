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

/** A use of a CSS custom property, `var(--name`, up to its name. */
const VARIABLE_USE = /(?<![\w-])var\(\s*(--[\w-]+)/g;

/** A custom property's definition, `--name: value;`, its value up to the
 *  `;`, `}` or end of line. */
const VARIABLE_DEFINITION = /(?<![\w-])(--[\w-]+)\s*:\s*([^;{}]+?)\s*(?=;|}|$)/g;

/** Colour custom properties by name (`--brand` → `#0a7f5a`). */
export type ColourVariables = ReadonlyMap<string, string>;

/** The custom properties `lines` define as a colour literal, or as another
 *  one that is (`--a: var(--b)`). A name defined more than once keeps its
 *  first definition, so a caller lists the lines it prefers first. */
export function colourVariables(lines: Iterable<string>): ColourVariables {
  const values = new Map<string, string>();
  for (const line of lines) {
    if (!line.includes("--")) continue;
    for (const [, name, value] of line.matchAll(VARIABLE_DEFINITION)) {
      if (name && value && !values.has(name)) values.set(name, value);
    }
  }
  const colours = new Map<string, string>();
  for (const name of values.keys()) {
    let value = values.get(name);
    // Follow var(--other) a few steps; a cycle or a longer chain is no colour.
    for (let step = 0; step < 8 && value; step++) {
      const alias = /^var\(\s*(--[\w-]+)\s*\)$/.exec(value)?.[1];
      if (!alias) break;
      value = values.get(alias);
    }
    if (value && isColourLiteral(value)) colours.set(name, value);
  }
  return colours;
}

function isColourLiteral(value: string) {
  return [HEX, FUNCTION].some((pattern) => {
    const matches = value.match(pattern);
    return matches?.length === 1 && matches[0] === value;
  });
}

/** The colour literals in a line, and its uses of `variables`. A hex literal
 *  of digits only (`#123`, `#1648`) reads as an issue or pull request number
 *  as often as a colour, so it counts only where the tokens show it is code,
 *  not a comment; and a four-digit one never does. */
export function codeColours(
  text: string,
  tokens?: readonly HighlightToken[] | null,
  variables?: ColourVariables,
): CodeColour[] {
  if (!text.includes("#") && !text.includes("(")) return [];
  const found: CodeColour[] = [];
  if (variables?.size) {
    for (const match of text.matchAll(VARIABLE_USE)) {
      const colour = match[1] && variables.get(match[1]);
      if (colour) found.push({ start: match.index, end: match.index + match[0].length, colour });
    }
  }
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
