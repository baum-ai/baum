import { createContext } from "react";

import type { ColourVariables } from "../code-colours";

/** The colour custom properties of the code around a line (its file's
 *  lines, or its code block's), so `HighlightedText` gives `var(--brand)` a
 *  swatch too. A view provides it with `colourVariables` of the lines it
 *  shows. */
export const CodeColourVariables = createContext<ColourVariables | undefined>(undefined);
