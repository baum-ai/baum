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

/** Each grammar is its own chunk; only the requested one is fetched. */
const GRAMMARS: Record<Lang, () => Promise<{ default: unknown }>> = {
  bash: () => import("shiki/langs/bash.mjs"),
  c: () => import("shiki/langs/c.mjs"),
  cpp: () => import("shiki/langs/cpp.mjs"),
  csharp: () => import("shiki/langs/csharp.mjs"),
  css: () => import("shiki/langs/css.mjs"),
  dockerfile: () => import("shiki/langs/dockerfile.mjs"),
  go: () => import("shiki/langs/go.mjs"),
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

/** Tokens per line of `code` in `lang`, loading shiki and the grammar on first
 *  use. Synchronous once they are loaded: it holds the thread it runs on for
 *  the whole text. */
export async function shikiTokens(code: string, lang: Lang): Promise<HighlightedLine[]> {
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
  return shiki.codeToTokensBase(code, {
    lang,
    theme: THEME,
    tokenizeMaxLineLength: MAX_LINE_LENGTH,
  });
}
