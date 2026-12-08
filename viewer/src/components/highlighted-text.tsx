import { useContext, type CSSProperties, type ReactNode } from "react";

import { codeColours, type CodeColour } from "../code-colours";
import type { HighlightToken } from "../highlight";
import { CodeColourVariables } from "./code-colour-variables";

const FONT_ITALIC = 1;
const FONT_BOLD = 2;
const FONT_UNDERLINE = 4;
const FONT_STRIKETHROUGH = 8;

function tokenStyle({ color, fontStyle = 0 }: HighlightToken): CSSProperties {
  const decoration = [
    fontStyle & FONT_UNDERLINE ? "underline" : "",
    fontStyle & FONT_STRIKETHROUGH ? "line-through" : "",
  ]
    .filter(Boolean)
    .join(" ");
  return {
    color,
    fontStyle: fontStyle & FONT_ITALIC ? "italic" : undefined,
    fontWeight: fontStyle & FONT_BOLD ? 700 : undefined,
    textDecoration: decoration || undefined,
  };
}

/** A small square of the colour, drawn before its literal. It holds no text,
 *  so selecting and copying the line give the code as written. */
function Swatch({ colour }: { colour: string }) {
  return (
    <span
      aria-hidden="true"
      className="code-colour-swatch"
      style={{ "--swatch": colour } as CSSProperties}
    />
  );
}

/** The pieces of `content`, which starts at `offset` in the line, with a
 *  swatch before each colour literal that starts inside it. */
function withSwatches(content: string, offset: number, colours: readonly CodeColour[]) {
  const pieces: ReactNode[] = [];
  let from = 0;
  for (const { start, colour } of colours) {
    const at = start - offset;
    if (at < 0 || at >= content.length) continue;
    if (at > from) pieces.push(content.slice(from, at));
    pieces.push(<Swatch key={start} colour={colour} />);
    from = at;
  }
  pieces.push(content.slice(from));
  return pieces;
}

/** A line of code, coloured when tokens are available. Without tokens it is
 *  the bare text; with them, one inline span per token and the same text, so a
 *  cell that holds it keeps its layout, selection and copied text. A colour
 *  literal (`#0a7`, `rgb(…)`), and a use of a colour custom property the
 *  surrounding `CodeColourVariables` names, gets a swatch before it. */
export function HighlightedText({
  text,
  tokens,
}: {
  text: string;
  tokens?: readonly HighlightToken[] | null;
}) {
  const colours = codeColours(text, tokens, useContext(CodeColourVariables));
  if (!tokens) return colours.length ? withSwatches(text, 0, colours) : text;
  let offset = 0;
  return tokens.map((token, index) => {
    const start = offset;
    offset += token.content.length;
    return (
      <span key={index} style={tokenStyle(token)}>
        {colours.length ? withSwatches(token.content, start, colours) : token.content}
      </span>
    );
  });
}
