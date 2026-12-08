import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it } from "vitest";
import { ApprovalLines } from "./unit-approval";

let root: Root | null = null;
afterEach(() => {
  act(() => root?.unmount());
  root = null;
  document.body.innerHTML = "";
});

// A pull request GitHub took but whose link baum could not record is one
// approved line, linked, with a note: not also a failure.
it("notes an approval on GitHub whose link was not recorded on its one line", () => {
  const list = document.createElement("ul");
  document.body.append(list);
  root = createRoot(list);
  act(() =>
    root!.render(
      <ApprovalLines
        approval={{
          version: 1,
          approved: [
            {
              number: 8,
              head_sha: "b",
              url: "https://github.com/acme/demo/pull/8#pullrequestreview-1",
              note: "Approved on GitHub, but baum could not record its link.",
            },
          ],
          skipped: [],
          failed: [],
        }}
        noun="unit"
        named={(n) => `#${n} Retry deliveries`}
        commit={(sha) => sha}
      />,
    ),
  );
  const items = list.querySelectorAll("li");
  expect(items).toHaveLength(1);
  expect(items[0]!.textContent).toContain("Approved #8 Retry deliveries");
  expect(items[0]!.textContent).toContain(
    "Approved on GitHub, but baum could not record its link.",
  );
  expect(items[0]!.querySelector("a")?.getAttribute("href")).toBe(
    "https://github.com/acme/demo/pull/8#pullrequestreview-1",
  );
  expect(list.textContent).not.toContain("Not approved");
});
