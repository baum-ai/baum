import type { HighlightedLine, Lang } from "./highlight";

/** Shiki itself: the highlighter, its grammars and one call that tokenises a
 *  text. The highlight worker runs it, and so does the page where a worker
 *  cannot start (tests, a server render). Everything shiki is reached through
 *  dynamic `import()`, so a bundler splits it, and each grammar, into chunks
 *  of their own that load on first use. */

type Highlighter = {
  loadLanguage(...langs: unknown[]): Promise<void>;
  getLoadedLanguages(): string[];
  codeToTokensBase(
    code: string,
    options: { lang: string; theme: string; tokenizeMaxLineLength?: number },
  ): { content: string; color?: string; fontStyle?: number }[][];
};

const THEME = "baum-syntax";
/** Longer lines (minified code) are left as one plain token. */
const MAX_LINE_LENGTH = 5_000;

let highlighter: Promise<Highlighter> | undefined;

function getHighlighter(): Promise<Highlighter> {
  highlighter ??= (async () => {
    const [{ createHighlighterCore, createCssVariablesTheme }, { createJavaScriptRegexEngine }] =
      await Promise.all([import("shiki/core"), import("shiki/engine/javascript")]);
    const theme = createCssVariablesTheme({ name: THEME, variablePrefix: "--syntax-" });
    return createHighlighterCore({
      themes: [theme],
      langs: [],
      engine: createJavaScriptRegexEngine(),
    });
  })().catch((error: unknown) => {
    highlighter = undefined;
    throw error;
  });
  return highlighter;
}

type GrammarRule = { match?: string; patterns?: GrammarRule[] };
type Grammar = { repository?: Record<string, GrammarRule> };

/** The Go grammar's rule for a struct's fields written on one line
 *  (`struct{ a, b int }`), as shiki ships it. Its runs repeat as `(\s*X+)+`,
 *  so on a line where a `{` is not closed before a quote, the JavaScript
 *  engine tries every way of splitting every word after it: a 2,900-line Go
 *  file took over 6 s to tokenise, and lines past shiki's time limit were
 *  left plain. */
export const GO_STRUCT_FIELDS_SLOW =
  '(?<=\\{)((?:\\s*(?:(?:\\w+,\\s*)+{0,1}\\w+\\s+)?(?:\\s*[]*\\[]+{0,1}(?:<-\\s*)?\\bchan\\b(?:\\s*<-)?\\s*)+{0,1}[^"/`\\s]+;?)+)\\s*(?=})';

/** The same rule, matching the same text: it gives up at once unless a `}`
 *  follows before any quote or slash (every character a match can hold is
 *  in `[^"/`]`), and a run ends only at a space, a quote, a `}`, a `;` or the
 *  line's end, so no word is split. The file above takes about 50 ms, with
 *  the tokens Oniguruma gives for the rule as shipped. */
export const GO_STRUCT_FIELDS_FAST =
  '(?<=\\{)(?=[^"/`]*\\})((?:\\s*(?:(?:\\w+,\\s*)+{0,1}\\w+\\s+)?(?:\\s*[]*\\[]+{0,1}(?:<-\\s*)?\\bchan\\b(?:\\s*<-)?\\s*)+{0,1}[^"/`\\s]+(?=[\\s"/`};]|$);?)+)\\s*(?=})';

/** The Go grammars with the one-line struct rule swapped for the fast one;
 *  any other grammar, or one whose rule has changed, as it is. */
export function withFastGoStructFields<T>(grammars: T[]): T[] {
  return grammars.map((grammar) => {
    const repository = (grammar as Grammar).repository;
    const rule = repository?.struct_variables_types_fields;
    if (!rule?.patterns?.some((pattern) => pattern.match === GO_STRUCT_FIELDS_SLOW)) {
      return grammar;
    }
    const patterns = rule.patterns.map((pattern) =>
      pattern.match === GO_STRUCT_FIELDS_SLOW
        ? { ...pattern, match: GO_STRUCT_FIELDS_FAST }
        : pattern,
    );
    return {
      ...grammar,
      repository: { ...repository, struct_variables_types_fields: { ...rule, patterns } },
    };
  });
}

/** Each grammar is its own chunk; only the requested one is fetched. */
const GRAMMARS: Record<Lang, () => Promise<{ default: unknown }>> = {
  bash: () => import("shiki/langs/bash.mjs"),
  c: () => import("shiki/langs/c.mjs"),
  cpp: () => import("shiki/langs/cpp.mjs"),
  csharp: () => import("shiki/langs/csharp.mjs"),
  css: () => import("shiki/langs/css.mjs"),
  dockerfile: () => import("shiki/langs/dockerfile.mjs"),
  go: async () => ({
    default: withFastGoStructFields((await import("shiki/langs/go.mjs")).default),
  }),
  graphql: () => import("shiki/langs/graphql.mjs"),
  html: () => import("shiki/langs/html.mjs"),
  java: () => import("shiki/langs/java.mjs"),
  javascript: () => import("shiki/langs/javascript.mjs"),
  json: () => import("shiki/langs/json.mjs"),
  jsx: () => import("shiki/langs/jsx.mjs"),
  kotlin: () => import("shiki/langs/kotlin.mjs"),
  makefile: () => import("shiki/langs/makefile.mjs"),
  markdown: () => import("shiki/langs/markdown.mjs"),
  php: () => import("shiki/langs/php.mjs"),
  proto: () => import("shiki/langs/proto.mjs"),
  python: () => import("shiki/langs/python.mjs"),
  ruby: () => import("shiki/langs/ruby.mjs"),
  rust: () => import("shiki/langs/rust.mjs"),
  scss: () => import("shiki/langs/scss.mjs"),
  sql: () => import("shiki/langs/sql.mjs"),
  svelte: () => import("shiki/langs/svelte.mjs"),
  swift: () => import("shiki/langs/swift.mjs"),
  toml: () => import("shiki/langs/toml.mjs"),
  tsx: () => import("shiki/langs/tsx.mjs"),
  typescript: () => import("shiki/langs/typescript.mjs"),
  vue: () => import("shiki/langs/vue.mjs"),
  yaml: () => import("shiki/langs/yaml.mjs"),
};

/** One load per language, shared by concurrent calls; a failure is dropped so
 *  the next call retries. */
const grammarLoads = new Map<Lang, Promise<void>>();

/** Thrown by `shikiTokens` for a text no longer wanted once shiki and the
 *  grammar have loaded. */
export class TokenizeCancelled extends Error {
  constructor() {
    super("highlighting cancelled");
    this.name = "TokenizeCancelled";
  }
}

/** Tokens per line of `code` in `lang`, loading shiki and the grammar on first
 *  use. Synchronous once they are loaded: it holds the thread it runs on for
 *  the whole text, so `wanted` is asked after the loads, and a text no longer
 *  wanted is not tokenised (it throws `TokenizeCancelled`). */
export async function shikiTokens(
  code: string,
  lang: Lang,
  wanted: () => boolean = () => true,
): Promise<HighlightedLine[]> {
  const shiki = await getHighlighter();
  let loading = grammarLoads.get(lang);
  if (!loading) {
    loading = (async () => {
      if (!shiki.getLoadedLanguages().includes(lang)) {
        await shiki.loadLanguage((await GRAMMARS[lang]()).default);
      }
    })();
    grammarLoads.set(lang, loading);
    loading.catch(() => grammarLoads.delete(lang));
  }
  await loading;
  if (!wanted()) throw new TokenizeCancelled();
  return shiki.codeToTokensBase(code, {
    lang,
    theme: THEME,
    tokenizeMaxLineLength: MAX_LINE_LENGTH,
  });
}
