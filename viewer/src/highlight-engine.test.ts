import { createCssVariablesTheme, createHighlighterCore } from "shiki/core";
import { createJavaScriptRegexEngine } from "shiki/engine/javascript";
import { createOnigurumaEngine } from "shiki/engine/oniguruma";
import go from "shiki/langs/go.mjs";
import { describe, expect, it } from "vitest";

import {
  GO_STRUCT_FIELDS_FAST,
  GO_STRUCT_FIELDS_SLOW,
  withFastGoStructFields,
} from "./highlight-engine";

// A struct's doc comment that names `Type{Field}` and runs on: with the Go
// grammar as shipped, the JavaScript engine took over 6 s on its second line
// (ENG-2411). The rest are structs written on one line, which the rewritten
// rule colours.
const SOURCE = `package jobs

type Input struct {
	// RefuseDraft is set by the queue: the executor refuses the run with
	// NotAutomaticError{ReasonDraft} if GitHub now reports a draft, and
	// {ReasonClosed} if it reports the pull request merged or closed.
	RefuseDraft bool \`json:"refuse_draft,omitempty"\`
	Seen map[string]struct{}
	Pair struct{ a, b int }
	Tight struct{a int}
	Mixed struct{ ch chan<- string; n *int }
	Slice []struct{ name string }
}

var empty = struct{}{}
`;

const theme = createCssVariablesTheme({ name: "t", variablePrefix: "--syntax-" });

async function tokens(
  engine: Parameters<typeof createHighlighterCore>[0]["engine"],
  langs: unknown[],
) {
  const shiki = await createHighlighterCore({ themes: [theme], langs: langs as never, engine });
  const started = performance.now();
  const result = shiki.codeToTokensBase(SOURCE, { lang: "go", theme: "t" });
  const ms = performance.now() - started;
  shiki.dispose();
  return { result, ms };
}

describe("withFastGoStructFields", () => {
  // A shiki upgrade that changes the rule fails here, so the rewrite is redone
  // rather than silently dropped.
  it("swaps exactly the slow rule of the Go grammar shiki ships", () => {
    type Rule = { match?: string };
    const fields = (grammar: unknown) =>
      (grammar as { repository: { struct_variables_types_fields: { patterns: Rule[] } } })
        .repository.struct_variables_types_fields.patterns;
    const [fast] = withFastGoStructFields(go);
    expect(fields(go[0]).filter((rule) => rule.match === GO_STRUCT_FIELDS_SLOW)).toHaveLength(1);
    expect(fields(fast).filter((rule) => rule.match === GO_STRUCT_FIELDS_FAST)).toHaveLength(1);
    expect(JSON.stringify(fast)).not.toContain(JSON.stringify(GO_STRUCT_FIELDS_SLOW).slice(1, -1));
    const restored = structuredClone(fast);
    for (const rule of fields(restored)) {
      if (rule.match === GO_STRUCT_FIELDS_FAST) rule.match = GO_STRUCT_FIELDS_SLOW;
    }
    expect(restored).toEqual(go[0]);
  });

  it("leaves a grammar without the rule as it is", () => {
    const other = [
      { repository: { struct_variables_types_fields: { patterns: [{ match: "x" }] } } },
    ];
    expect(withFastGoStructFields(other)[0]).toBe(other[0]);
  });

  it("tokenises quickly, as Oniguruma does the grammar as shipped", async () => {
    const fast = await tokens(createJavaScriptRegexEngine(), withFastGoStructFields(go));
    const reference = await tokens(await createOnigurumaEngine(import("shiki/wasm")), go);
    expect(fast.result).toEqual(reference.result);
    // As shipped this took seconds; rewritten, a few milliseconds.
    expect(fast.ms).toBeLessThan(1000);
  });
});
