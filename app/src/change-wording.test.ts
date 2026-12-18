import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import ts from "typescript";
import { expect, it } from "vitest";

/** What the code, its addresses and the API call a feature is a "change" to
 *  people. Text that means something else by the word is listed here. */
const MEANT = new Set([
  // A review unit's kind: a feature, as opposed to a fix.
  "units.tsx: Feature",
  // Codex's own command.
  "codex-hooks.tsx: Codex lifecycle hooks are turned off. Run codex features enable hooks, then start a new conversation.",
]);

/** The texts of a source that say feature. A lower-case string without a
 *  space is a key or an address, and so is such a piece of a template when
 *  it holds an address's punctuation; what stands between tags never is. */
function saysFeature(name: string, source: string): string[] {
  const found: string[] = [];
  const visit = (node: ts.Node): void => {
    const literal = ts.isStringLiteral(node);
    if (literal || ts.isJsxText(node) || ts.isTemplateLiteralToken(node)) {
      const { text } = node;
      const key =
        !ts.isJsxText(node) && /^[^A-Z\s]+$/.test(text) && (literal || /[/:?&=]/.test(text));
      if (!key && /(?<![\w-])features?(?![\w-])/i.test(text))
        found.push(`${name}: ${text.replace(/\s+/g, " ").trim()}`);
    }
    ts.forEachChild(node, visit);
  };
  visit(ts.createSourceFile(name, source, ts.ScriptTarget.Latest, true));
  return found;
}

it("calls no change a feature in the app's text", () => {
  const src = join(process.cwd(), "src");
  const found = readdirSync(src, { recursive: true, encoding: "utf8" })
    .filter((name) => /\.tsx?$/.test(name) && !/\.test\.tsx?$/.test(name))
    .flatMap((name) => saysFeature(name, readFileSync(join(src, name), "utf8")));
  expect(found.filter((each) => !MEANT.has(each))).toEqual([]);
});

it("finds the word beside a value and alone between tags, and leaves keys", () => {
  const found = (source: string) => saysFeature("x.tsx", source).length;
  for (const text of [
    "<p>{n} features</p>",
    "<b>feature</b>",
    "`${n} features`",
    "`${n} feature${s}`",
    "`feature ${name}`",
    "`features`",
    '"No features yet"',
    '<a title="Features" />',
  ])
    expect(found(text), text).toBe(1);
  for (const key of ['"features"', "`api/features/${id}`", "`?page=features&feature=${id}`"])
    expect(found(key), key).toBe(0);
});
