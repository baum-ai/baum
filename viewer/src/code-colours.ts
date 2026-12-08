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

/** Custom property definitions by name, as written (`--brand` →
 *  `var(--green-700)`). */
export type ColourDefinitions = ReadonlyMap<string, string>;

/** Colour custom properties by name, resolved to a colour the page can draw
 *  (`--brand` → `#0a7f5a`, or `rgb(10, 127, 90)` as the browser computes
 *  it). */
export type ColourVariables = ReadonlyMap<string, string>;

/** The custom properties `lines` define. A name defined more than once
 *  keeps its first definition, so a caller lists the lines it prefers
 *  first. */
export function colourDefinitions(lines: Iterable<string>): Map<string, string> {
  const values = new Map<string, string>();
  for (const line of lines) {
    if (!line.includes("--")) continue;
    for (const [, name, value] of line.matchAll(VARIABLE_DEFINITION)) {
      if (name && value && !values.has(name)) values.set(name, value);
    }
  }
  return values;
}

/** The custom properties `lines` use (`var(--name)`) or define: the ones a
 *  view of those lines needs resolved. */
export function variableNames(lines: Iterable<string>): Set<string> {
  const names = new Set<string>();
  for (const line of lines) {
    if (!line.includes("--")) continue;
    for (const [, name] of line.matchAll(VARIABLE_USE)) if (name) names.add(name);
    for (const [, name] of line.matchAll(VARIABLE_DEFINITION)) if (name) names.add(name);
  }
  return names;
}

/** The definitions that are a colour literal, or another such property
 *  (`--a: var(--b)`), without a browser: what a server render and the first
 *  client render show, before `resolveInPage`. */
export function resolveStatically(definitions: ColourDefinitions): ColourVariables {
  const colours = new Map<string, string>();
  for (const name of definitions.keys()) {
    let value = definitions.get(name);
    // Follow var(--other) a few steps; a cycle or a longer chain is no colour.
    for (let step = 0; step < 8 && value; step++) {
      const alias = /^var\(\s*(--[\w-]+)\s*\)$/.exec(value)?.[1];
      if (!alias) break;
      value = definitions.get(alias);
    }
    if (value && isColourLiteral(value)) colours.set(name, value);
  }
  return colours;
}

/** `resolveStatically` of the definitions `lines` hold. */
export function colourVariables(lines: Iterable<string>): ColourVariables {
  return resolveStatically(colourDefinitions(lines));
}

/** A value never handed to the page's style engine, though only
 *  `background-color`, which loads nothing, ever reads it: anything that can
 *  name a resource, and escapes, which can spell one. */
const UNSAFE_VALUE = /(?:url|src|image|image-set|cross-fade|element|expression)\(|@import|\\/i;

/** `names` resolved as the browser computes them from `definitions`, so any
 *  colour CSS can write resolves: `color-mix()`, named colours, chains of
 *  `var()`, relative colours. The definitions go on a hidden element, each
 *  name is read as its child's computed `background-color`, and the element
 *  is removed. That property is not inherited and starts transparent, so a
 *  name that is no colour, or is transparent, reads as an empty child does,
 *  and has no swatch. A name the definitions use but do not define is set to
 *  `initial`, so the page's own custom properties of that name never fill it
 *  in. Without a document (a server render) it is `resolveStatically`. */
export function resolveInPage(
  definitions: ColourDefinitions,
  names: Iterable<string>,
): ColourVariables {
  if (typeof document === "undefined" || !document.body) return resolveStatically(definitions);
  const host = document.createElement("div");
  host.hidden = true;
  const empty = document.createElement("span");
  host.append(empty);
  const referenced = new Set<string>(names);
  for (const [name, value] of definitions) {
    if (UNSAFE_VALUE.test(value)) continue;
    host.style.setProperty(name, value);
    for (const [, used] of value.matchAll(VARIABLE_USE)) if (used) referenced.add(used);
  }
  for (const name of referenced) {
    if (!host.style.getPropertyValue(name)) host.style.setProperty(name, "initial");
  }
  const probes: [string, HTMLElement][] = [];
  for (const name of new Set(names)) {
    const probe = document.createElement("span");
    probe.style.backgroundColor = `var(${name})`;
    host.append(probe);
    probes.push([name, probe]);
  }
  document.body.append(host);
  try {
    const unresolved = getComputedStyle(empty).backgroundColor;
    const colours = new Map<string, string>();
    for (const [name, probe] of probes) {
      const colour = getComputedStyle(probe).backgroundColor;
      if (colour && colour !== unresolved) colours.set(name, colour);
    }
    return colours;
  } finally {
    host.remove();
  }
}

function isColourLiteral(value: string) {
  return [HEX, FUNCTION].some((pattern) => {
    const matches = value.match(pattern);
    return matches?.length === 1 && matches[0] === value;
  });
}

/** The colour literals in a line, its uses of `variables`, and its
 *  definitions of them whose value is neither (`--ink: color-mix(…)`), with
 *  the swatch before the value. A hex literal of digits only (`#123`,
 *  `#1648`) reads as an issue or pull request number as often as a colour,
 *  so it counts only where the tokens show it is code, not a comment; and a
 *  four-digit one never does. */
export function codeColours(
  text: string,
  tokens?: readonly HighlightToken[] | null,
  variables?: ColourVariables,
): CodeColour[] {
  if (!text.includes("#") && !text.includes("(") && !text.includes("--")) return [];
  const found: CodeColour[] = [];
  if (variables?.size) {
    for (const match of text.matchAll(VARIABLE_USE)) {
      const colour = match[1] && variables.get(match[1]);
      if (colour) found.push({ start: match.index, end: match.index + match[0].length, colour });
    }
    for (const match of text.matchAll(VARIABLE_DEFINITION)) {
      const [whole, name, value] = match;
      const colour = name && value && variables.get(name);
      if (!colour || !value || value.startsWith("var(") || isColourLiteral(value)) continue;
      const start = match.index + whole.lastIndexOf(value);
      found.push({ start, end: start + value.length, colour });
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
