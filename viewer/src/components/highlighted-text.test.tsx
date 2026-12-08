import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

import { colourVariables } from "../code-colours";
import { CodeColourVariables } from "./code-colour-variables";
import { HighlightedText } from "./highlighted-text";

const swatch = (colour: string) =>
  `<span aria-hidden="true" class="code-colour-swatch" style="--swatch:${colour}"></span>`;

describe("HighlightedText", () => {
  it("renders the bare text without tokens", () => {
    expect(renderToStaticMarkup(<HighlightedText text="a < b" />)).toBe("a &lt; b");
    expect(renderToStaticMarkup(<HighlightedText text="a" tokens={null} />)).toBe("a");
  });

  it("renders one span per token with its colour", () => {
    const html = renderToStaticMarkup(
      <HighlightedText
        text="ab"
        tokens={[{ content: "a", color: "var(--syntax-keyword)" }, { content: "b" }]}
      />,
    );
    expect(html).toBe('<span style="color:var(--syntax-keyword)">a</span><span>b</span>');
  });

  it("draws a swatch before a colour literal, in plain text and across tokens", () => {
    expect(renderToStaticMarkup(<HighlightedText text="a: #fff;" />)).toBe(
      `a: ${swatch("#fff")}#fff;`,
    );
    const html = renderToStaticMarkup(
      <HighlightedText
        text="c: rgb(1, 2, 3)"
        tokens={[
          { content: "c: " },
          { content: "rgb", color: "var(--syntax-token-function)" },
          { content: "(1, 2, 3)" },
        ]}
      />,
    );
    expect(html).toBe(
      `<span>c: </span><span style="color:var(--syntax-token-function)">${swatch("rgb(1, 2, 3)")}rgb</span><span>(1, 2, 3)</span>`,
    );
  });

  it("draws a swatch before a use of a colour variable the context names", () => {
    const html = renderToStaticMarkup(
      <CodeColourVariables value={colourVariables(["--brand: #0a7f5a;"])}>
        <HighlightedText text="color: var(--brand);" />
      </CodeColourVariables>,
    );
    expect(html).toBe(`color: ${swatch("#0a7f5a")}var(--brand);`);
  });

  it("maps font style flags to italic, bold, underline and strikethrough", () => {
    const html = renderToStaticMarkup(
      <HighlightedText
        text="abcd"
        tokens={[
          { content: "a", fontStyle: 1 },
          { content: "b", fontStyle: 2 },
          { content: "c", fontStyle: 4 },
          { content: "d", fontStyle: 12 },
        ]}
      />,
    );
    expect(html).toContain('<span style="font-style:italic">a</span>');
    expect(html).toContain('<span style="font-weight:700">b</span>');
    expect(html).toContain('<span style="text-decoration:underline">c</span>');
    expect(html).toContain('<span style="text-decoration:underline line-through">d</span>');
  });
});
