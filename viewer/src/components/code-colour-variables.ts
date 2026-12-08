import { createContext, useContext, useLayoutEffect, useMemo, useState } from "react";

import {
  colourDefinitions,
  resolveInPage,
  resolveStatically,
  variableNames,
  type ColourDefinitions,
  type ColourVariables,
} from "../code-colours";

/** The colour custom properties of the code around a line (its file's
 *  lines, or its code block's), resolved, so `HighlightedText` gives
 *  `var(--brand)` a swatch too. A view provides it with `useColourVariables`
 *  of the lines it shows. */
export const CodeColourVariables = createContext<ColourVariables | undefined>(undefined);

/** The custom properties the repository's style files define, as written:
 *  a host that can read them (the desktop app, from GET /api/css-variables)
 *  provides them, so a `var(--name)` defined in a file the page does not show
 *  resolves too. */
export const RepositoryColourDefinitions = createContext<ColourDefinitions | undefined>(undefined);

/** The colours of the custom properties `lines` use or define, from the
 *  definitions in `lines` first, then the repository's. The first render
 *  resolves literals only (`resolveStatically`), the same on the server and
 *  the client; after it, the browser computes every colour CSS can write
 *  (`resolveInPage`), before the page is painted. */
export function useColourVariables(lines: readonly string[]): ColourVariables {
  const repository = useContext(RepositoryColourDefinitions);
  // By the lines' text, not the array: a view may build its lines anew on
  // every render (a file view its hunks), and each new set of definitions
  // would draw the literal colours again until the browser's come back, so
  // the swatches would flicker.
  const text = lines.join("\n");
  // oxlint-disable-next-line react-hooks/exhaustive-deps
  const same = useMemo(() => lines, [text]);
  const definitions = useMemo(() => {
    const own = colourDefinitions(same);
    for (const [name, value] of repository ?? []) if (!own.has(name)) own.set(name, value);
    return own;
  }, [same, repository]);
  const names = useMemo(() => variableNames(same), [same]);
  const literal = useMemo(() => resolveStatically(definitions), [definitions]);
  const [computed, setComputed] = useState<{
    definitions: ColourDefinitions;
    colours: ColourVariables;
  } | null>(null);
  useLayoutEffect(() => {
    if (names.size === 0) return;
    setComputed({ definitions, colours: resolveInPage(definitions, names) });
  }, [definitions, names]);
  return computed?.definitions === definitions ? computed.colours : literal;
}
