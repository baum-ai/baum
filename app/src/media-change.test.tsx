import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it } from "vitest";
import type { ReviewPlaceContext } from "@baum/viewer/components/review-viewer";
import type { HunkChange, IndexedHunk, ReviewDocument } from "@baum/viewer/review-document";
import { reviewDocumentFor } from "../../viewer/test/review-document";
import { FilePatch, indexFiles } from "./facts";
import { mediaKind } from "./media-change";
import { RepositoryFileSourceContext } from "./repository-file-source";
import { FileDiff } from "./review-view/code-tab";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let unmount: (() => Promise<void>) | undefined;
afterEach(() => unmount?.());

async function render(element: React.ReactNode) {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  unmount = async () => {
    await act(async () => root.unmount());
    node.remove();
  };
  await act(async () => root.render(element));
  return node;
}

const SOURCE = "api/media?clone=c&pr=42&version=3";
const changed = (path: string, change: HunkChange, old_path?: string): IndexedHunk => ({
  id: "h1",
  path,
  old_path,
  new_range: [0, 0],
  additions: 0,
  deletions: 0,
  change,
  role: "code",
});

function fileDiff(hunk: IndexedHunk, patch: string | null, media: string | null = SOURCE) {
  const stored = reviewDocumentFor("acme/widgets", 42) as ReviewDocument;
  const review: ReviewDocument = { ...stored, index: { ...stored.index, hunks: [hunk] } };
  const context = {
    hunkPatches: () => Promise.resolve(patch),
  } as unknown as ReviewPlaceContext;
  return (
    <RepositoryFileSourceContext.Provider
      value={() => (media ? { source: "", media, href: () => "" } : null)}
    >
      <FileDiff
        document={review}
        file={{ path: hunk.path, group: "Code", hunks: [hunk], sections: [] }}
        context={context}
      />
    </RepositoryFileSourceContext.Provider>
  );
}

/** What each image or video on show asks the daemon for. */
const asked = (node: HTMLElement, tag: "img" | "video" = "img") =>
  [...node.querySelectorAll(tag)].map((element) => {
    const query = new URL(element.src, "http://local").searchParams;
    return [query.get("side"), query.get("path"), query.get("version")];
  });

it("knows an image or a video by its name", () => {
  expect(["a/Shot.PNG", "b.svg", "c.mov", "d.ts", "png", "a.png/readme"].map(mediaKind)).toEqual([
    "image",
    "image",
    "video",
    null,
    null,
    null,
  ]);
});

it("shows a changed image before and after, the old side by its old name", async () => {
  const node = await render(fileDiff(changed("new name.png", "renamed", "old.png"), null));
  expect(asked(node)).toEqual([
    ["before", "old.png", "3"],
    ["after", "new name.png", "3"],
  ]);
  expect(node.textContent).not.toContain("isn't in the review");
});

it("shows only the side an added or a removed file has", async () => {
  let node = await render(fileDiff(changed("clip.mp4", "added"), null));
  expect(asked(node, "video")).toEqual([["after", "clip.mp4", "3"]]);
  await unmount?.();
  node = await render(fileDiff(changed("gone.gif", "removed"), null));
  expect(asked(node)).toEqual([["before", "gone.gif", "3"]]);
});

it("says when a side can't be shown", async () => {
  const node = await render(fileDiff(changed("shot.png", "modified"), null));
  await act(async () => node.querySelector("img")!.dispatchEvent(new Event("error")));
  expect(node.textContent).toContain("This image can't be shown here.");
  expect(asked(node)).toEqual([["after", "shot.png", "3"]]);
});

it("shows an SVG above its code, and only the code when it can't be shown", async () => {
  const patch = "@@ -0,0 +1,1 @@\n+<svg/>\n";
  const hunk = { ...changed("icon.svg", "added"), new_range: [1, 1] as [number, number] };
  const node = await render(fileDiff({ ...hunk, additions: 1 }, patch));
  expect(asked(node)).toEqual([["after", "icon.svg", "3"]]);
  expect(node.querySelector("table")?.textContent).toContain("<svg/>");
  await act(async () => node.querySelector("img")!.dispatchEvent(new Event("error")));
  expect(node.querySelector("figure")).toBeNull();
  expect(node.querySelector("table")?.textContent).toContain("<svg/>");
});

it("keeps the note where there is no route for images", async () => {
  const node = await render(fileDiff(changed("shot.png", "modified"), null, null));
  expect(node.querySelector("img")).toBeNull();
  expect(node.textContent).toContain("This file's code isn't in the review.");
});

it("shows an image in the files of a pull request without a review", async () => {
  const [file] = indexFiles([changed("shot.png", "added")]);
  const patches = async () => null;
  const node = await render(
    <FilePatch
      path={file!.path}
      additions={0}
      deletions={0}
      patches={patches}
      href="https://x/files"
      media="api/facts/media?clone=c&pr=42"
      oldPath={file!.old_path}
      change={file!.change}
    />,
  );
  expect(asked(node)).toEqual([["after", "shot.png", null]]);
  expect(node.textContent).not.toContain("no text diff");
});
