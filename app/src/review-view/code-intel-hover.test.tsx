import { Markdown } from "@baum/viewer/components/markdown";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it } from "vitest";

// A hover's markdown is a doc comment from the pull request: it is data.
describe("a hover's markdown", () => {
  it("renders inert", async () => {
    const host = document.createElement("div");
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    const root = createRoot(host);
    await act(async () => {
      root.render(
        <Markdown html={false}>
          {
            '<img src=x onerror="alert(1)"> <script>alert(2)</script>\n\n[a](javascript:alert(3)) [b](file:///etc/passwd) [c](https://example.com)'
          }
        </Markdown>,
      );
    });
    expect(host.querySelector("img")).toBeNull();
    expect(host.querySelector("script")).toBeNull();
    expect(host.querySelector("[onerror]")).toBeNull();
    const links = [...host.querySelectorAll("a")];
    for (const link of links)
      expect(link.getAttribute("href") ?? "").not.toMatch(/^(javascript|file):/i);
    const safe = links.find((link) => link.getAttribute("href") === "https://example.com");
    expect(safe?.getAttribute("target")).toBe("_blank");
    expect(safe?.getAttribute("rel")).toContain("noreferrer");
    await act(async () => root.unmount());
  });
});
