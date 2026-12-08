import { describe, expect, it } from "vitest";

import { codeColours, colourVariables } from "./code-colours";
import type { HighlightToken } from "./highlight";

const literals = (text: string, tokens?: HighlightToken[]) =>
  codeColours(text, tokens).map(({ colour }) => colour);

describe("codeColours", () => {
  it("finds hex literals of every length, with their positions", () => {
    expect(codeColours("color: #0a7;", null)).toEqual([{ start: 7, end: 11, colour: "#0a7" }]);
    expect(literals('["#0A7F", "#00aa77", "#00aa7780"]')).toEqual([
      "#0A7F",
      "#00aa77",
      "#00aa7780",
    ]);
  });

  it("finds colour functions with literal arguments", () => {
    expect(
      literals(
        "a: rgb(0 0 0 / 50%); b: rgba(1, 2, 3, .5); c: hsl(120deg 50% 50%); d: oklch(0.7 0.1 200)",
      ),
    ).toEqual([
      "rgb(0 0 0 / 50%)",
      "rgba(1, 2, 3, .5)",
      "hsl(120deg 50% 50%)",
      "oklch(0.7 0.1 200)",
    ]);
  });

  it("skips functions whose arguments are not literals", () => {
    expect(literals("rgb(var(--r), 0, 0)")).toEqual([]);
    expect(literals("`rgb(${r}, ${g}, ${b})`")).toEqual([]);
    expect(literals("rgb()")).toEqual([]);
    expect(literals("toRgb(1, 2, 3)")).toEqual([]);
  });

  it("skips hex that is not a colour", () => {
    expect(literals("#abcde")).toEqual([]);
    expect(literals("#fffffff")).toEqual([]);
    expect(literals("&#123; and &#x1f600;")).toEqual([]);
    expect(literals("see page#add or /#fab")).toEqual([]);
    expect(literals("#fade { color: red }")).toEqual([]);
    expect(literals("#bead:hover, #cab.open {")).toEqual([]);
  });

  it("takes a digits-only hex as a colour only in code, never in a comment", () => {
    const code: HighlightToken[] = [
      { content: "c = ", color: "var(--syntax-foreground)" },
      { content: '"#333"', color: "var(--syntax-token-string)" },
    ];
    expect(literals('c = "#333"', code)).toEqual(["#333"]);
    expect(literals('c = "#333"')).toEqual([]);
    expect(
      literals("// fixes #123", [
        { content: "// fixes #123", color: "var(--syntax-token-comment)" },
      ]),
    ).toEqual([]);
    expect(
      literals("x = #1648", [{ content: "x = #1648", color: "var(--syntax-foreground)" }]),
    ).toEqual([]);
    expect(
      literals("// #fff stays", [
        { content: "// #fff stays", color: "var(--syntax-token-comment)" },
      ]),
    ).toEqual(["#fff"]);
  });
});

describe("colourVariables", () => {
  it("reads colour definitions, following var() chains", () => {
    const variables = colourVariables([
      ":root {",
      "  --brand: #0a7f5a;",
      "  --wash: rgb(0 0 0 / 8%); --gap: 4px;",
      "  --accent: var(--brand);",
      "  --loop: var(--loop);",
      "  --font: 'Inter', sans-serif;",
      "}",
      ".card { --edge: hsl(220deg 70% 50%) }",
    ]);
    expect(Object.fromEntries(variables)).toEqual({
      "--brand": "#0a7f5a",
      "--wash": "rgb(0 0 0 / 8%)",
      "--accent": "#0a7f5a",
      "--edge": "hsl(220deg 70% 50%)",
    });
  });

  it("keeps a name's first definition", () => {
    expect(colourVariables(["--ink: #111;", "--ink: #eee;"]).get("--ink")).toBe("#111");
  });

  it("gives var() uses of known colours a swatch, before var(", () => {
    const variables = colourVariables(["--brand: #0a7f5a;"]);
    expect(codeColours("color: var(--brand);", null, variables)).toEqual([
      { start: 7, end: 18, colour: "#0a7f5a" },
    ]);
    expect(codeColours("color: var(--other, #fff);", null, variables)).toEqual([
      { start: 20, end: 24, colour: "#fff" },
    ]);
    expect(codeColours("color: var(--brand);")).toEqual([]);
  });
});
