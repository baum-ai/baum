// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it } from "vitest";

import type { ColourVariables } from "../code-colours";
import { useColourVariables } from "./code-colour-variables";

let root: Root | null = null;

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
});

const code = () => [":root { --brand: #0a7; }", ".a { color: var(--brand); }"];

describe("useColourVariables", () => {
  it("keeps the browser's colours when a view builds the same lines anew", () => {
    const seen: ColourVariables[] = [];
    function Probe({ lines }: { lines: readonly string[] }) {
      seen.push(useColourVariables(lines));
      return null;
    }
    root = createRoot(document.createElement("div"));
    act(() => root!.render(<Probe lines={code()} />));
    const resolved = seen.at(-1)!;
    expect(resolved.get("--brand")).toBeTruthy();
    const before = seen.length;
    // A file view's parent renders again: new arrays, the same text.
    act(() => root!.render(<Probe lines={code()} />));
    act(() => root!.render(<Probe lines={code()} />));
    expect(seen.length).toBeGreaterThan(before);
    for (const each of seen.slice(before)) expect(each).toBe(resolved);
  });
});
