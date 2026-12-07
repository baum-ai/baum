import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import type { ReviewPlaceContext } from "@baum/viewer/components/review-viewer";
import type { IndexedHunk, ReviewDocument } from "@baum/viewer/review-document";
import { reviewDocumentFor } from "../../../viewer/test/review-document";
import { FileDiff } from "./code-tab";

const hunk = (id: string, start: number): IndexedHunk => ({
  id,
  path: "app.go",
  new_range: [start, 1],
  additions: 1,
  deletions: 0,
  change: "modified",
  role: "code",
});
const patchAt = (start: number, text: string) =>
  `diff --git a/app.go b/app.go\n--- a/app.go\n+++ b/app.go\n@@ -${start},0 +${start},1 @@\n+${text}\n`;

// A group's hunks of one file may come from different members' comparisons:
// each missing hunk is read from its own patch.
it("reads each missing hunk of a file from its own patch", async () => {
  const one = hunk("h1", 3);
  const two = hunk("h2", 40);
  const byHunk: Record<string, string> = {
    h1: patchAt(3, "first member's line"),
    h2: patchAt(40, "second member's line"),
  };
  const asked: string[] = [];
  const context = {
    hunkPatches: (_path: string, _version: number, id: string) => {
      asked.push(id);
      return Promise.resolve(byHunk[id] ?? null);
    },
  } as unknown as ReviewPlaceContext;
  const stored = reviewDocumentFor("acme/widgets", 42) as ReviewDocument;
  const document: ReviewDocument = { ...stored, index: { ...stored.index, hunks: [one, two] } };
  const node = window.document.createElement("div");
  window.document.body.append(node);
  const root = createRoot(node);
  await act(async () =>
    root.render(
      <FileDiff
        document={document}
        file={{ path: "app.go", group: "Code", hunks: [one, two], sections: [] }}
        context={context}
      />,
    ),
  );
  expect(asked).toEqual(["h1", "h2"]);
  expect(node.textContent).toContain("first member's line");
  expect(node.textContent).toContain("second member's line");
  expect(node.textContent).not.toContain("isn't in the review");
  await act(async () => root.unmount());
  node.remove();
});
