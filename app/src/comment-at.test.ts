import { afterEach, describe, expect, it } from "vitest";
import type { ReviewDocument } from "@baum/viewer/review-document";
import example from "../../schema/review-example.json" with { type: "json" };
import { citesData, commentAt, type CommentStart } from "./comment-at";
import { rememberHunkDiff } from "./comment-hunks";
import { fromV1 } from "./review-view/from-v1";
import { withReview, type ViewTile } from "./review-view/model";
import { fixtureReview } from "./tiles/fixture-test-helper";

const doc = example as unknown as ReviewDocument;
const general: CommentStart = {
  target: { kind: "general", id: "", title: "The pull request" },
  place: null,
  head: doc.review.head,
};

/** Puts `html` on the page and returns the element `select` finds in it. */
const mount = (html: string, select: string): Element => {
  document.body.innerHTML = html;
  const found = document.querySelector(select);
  if (!found) throw Error(`no ${select}`);
  return found;
};

/** A diff of api/handler.go as CodeDiff draws it: an unchanged line, the
 *  removed line and the added one of the pull request's hunk, and a line
 *  the pull request does not change. */
const handlerDiff = `
  <div data-diff-path="api/handler.go"><table><tbody>
    <tr id="context" data-new-line="36" data-old-line="33"><td>x</td></tr>
    <tr id="removed" data-old-line="36"><td>x</td></tr>
    <tr id="added" data-new-line="39"><td>x</td></tr>
    <tr id="outside" data-new-line="120" data-old-line="117"><td>x</td></tr>
  </tbody></table></div>`;

afterEach(() => {
  document.body.innerHTML = "";
  window.getSelection()?.removeAllRanges();
});

describe("a comment started on the review page", () => {
  it("is on what is being read where nothing around it says otherwise", () => {
    expect(commentAt(doc, mount("<p id='p'>Summary</p>", "#p"), general)).toBe(general);
    expect(commentAt(doc, null, general)).toBe(general);
  });

  it("takes no comment in an earlier version", () => {
    const at = mount(`<div data-comment-off><p id="p">Old</p></div>`, "#p");
    expect(commentAt(doc, at, general)).toBeNull();
  });

  it("lands on the diff line under it, on the side GitHub reads it", () => {
    mount(handlerDiff, "#added");
    const at = (id: string) => document.getElementById(id)!.querySelector("td")!;
    expect(commentAt(doc, at("added"), general)?.place).toEqual({
      path: "api/handler.go",
      line: 39,
      side: "RIGHT",
    });
    expect(commentAt(doc, at("context"), general)?.place).toMatchObject({
      line: 36,
      side: "RIGHT",
    });
    expect(commentAt(doc, at("removed"), general)?.place).toMatchObject({ line: 36, side: "LEFT" });
  });

  it("keeps a line the pull request does not change off GitHub's diff", () => {
    const at = mount(handlerDiff, "#outside");
    expect(commentAt(doc, at, general)).toEqual(general);
  });

  it("spans the lines selected in one diff", () => {
    mount(handlerDiff, "#context");
    const range = document.createRange();
    range.setStart(document.getElementById("context")!.querySelector("td")!.firstChild!, 0);
    range.setEnd(document.getElementById("added")!.querySelector("td")!.firstChild!, 1);
    window.getSelection()!.addRange(range);
    const at = document.getElementById("added")!;
    expect(commentAt(doc, at, general, window.getSelection())?.place).toEqual({
      path: "api/handler.go",
      line: 39,
      side: "RIGHT",
      start_line: 36,
    });
  });

  it("keeps to the line clicked when the selection leaves the pull request's hunk", () => {
    // Line 30 is in the file's first hunk and 39 in its second; 120 in none.
    mount(
      handlerDiff.replace("<tbody>", `<tbody><tr id="first" data-new-line="30"><td>x</td></tr>`),
      "#first",
    );
    const select = (from: string, to: string) => {
      const range = document.createRange();
      range.setStart(document.getElementById(from)!.querySelector("td")!.firstChild!, 0);
      range.setEnd(document.getElementById(to)!.querySelector("td")!.firstChild!, 1);
      window.getSelection()!.removeAllRanges();
      window.getSelection()!.addRange(range);
    };
    const line39 = { path: "api/handler.go", line: 39, side: "RIGHT" };
    select("first", "added");
    expect(
      commentAt(doc, document.getElementById("added"), general, window.getSelection())?.place,
    ).toEqual(line39);
    select("added", "outside");
    expect(
      commentAt(doc, document.getElementById("added"), general, window.getSelection())?.place,
    ).toEqual(line39);
  });

  it("lands on a removed line of a hunk the saved review left out, once its patch is read", () => {
    // A saved review keeps no hunk's code; the file view reads it from the
    // pull request's patch and records it.
    const hunk = doc.index.hunks.find(
      (each) => each.path === "api/handler.go" && each.new_range[0] === 36,
    )!;
    const stripped: ReviewDocument = {
      ...doc,
      review: { ...doc.review, head: "stripped-head" },
      index: {
        ...doc.index,
        hunks: doc.index.hunks.map((each) => (each === hunk ? { ...each, diff: undefined } : each)),
      },
    };
    const start = { ...general, head: "stripped-head" };
    const at = mount(handlerDiff, "#removed").querySelector("td")!;
    expect(commentAt(stripped, at, start)).toEqual(start);
    rememberHunkDiff("stripped-head", { ...hunk, diff: undefined }, hunk.diff!);
    expect(commentAt(stripped, at, start)?.place).toEqual({
      path: "api/handler.go",
      line: 36,
      side: "LEFT",
    });
  });

  it("on a risk is the risk's, on the code it cites", () => {
    const cites = citesData([{ type: "hunk", id: "h_3b2315bd3e0a", lines: [16, 24] }]);
    const at = mount(
      `<li data-comment-risk="rsk_api_header" data-comment-title="Trusts a header."
          data-comment-cites='${cites}'><p id="p">Risk</p></li>`,
      "#p",
    );
    expect(commentAt(doc, at, general)).toEqual({
      target: { kind: "risk", id: "rsk_api_header", title: "Trusts a header." },
      place: { path: "api/auth.go", line: 24, side: "RIGHT", start_line: 16 },
      head: doc.review.head,
    });
  });

  it("on a point is its section's, placed on the code the point cites", () => {
    const cites = citesData([{ type: "hunk", id: "h_a0480f808203" }]);
    const at = mount(
      `<div data-comment-section="sec_retry">
         <li data-comment-cites='${cites}'><p id="p">Point</p></li>
       </div>`,
      "#p",
    );
    const start = commentAt(doc, at, general);
    expect(start?.target).toEqual({
      kind: "section",
      id: "sec_retry",
      title: "Retry policy and backoff",
    });
    expect(start?.place).toMatchObject({ path: "api/handler.go", line: 39 });
  });

  it("on a line of a tile's code is the tile's, on that line", () => {
    const tile: ViewTile = {
      id: "dg_flow",
      type: "flow",
      owner: "sec_retry",
      title: "How a retry runs",
      state: "ready",
      cites: [{ type: "hunk", id: "h_000000000001" }],
      data: {
        lanes: [{ steps: [{ title: "Fail" }] }],
        source: [{ type: "hunk", id: "h_000000000001" }],
      },
    };
    const fixture = fixtureReview();
    const reviewed = withReview(fixture, { ...fromV1(fixture), tiles: [tile] });
    const at = mount(
      `<div data-comment-section="sec_retry"><div data-tile="dg_flow">
         <p id="title">How a retry runs</p>
         <div data-diff-path="worker/deliver.go"><table><tbody>
           <tr id="line" data-new-line="15"><td>x</td></tr>
         </tbody></table></div>
       </div></div>`,
      "#line",
    );
    expect(commentAt(reviewed, at, general)).toMatchObject({
      target: { kind: "tile", id: "dg_flow", title: "How a retry runs" },
      place: { path: "worker/deliver.go", line: 15, side: "RIGHT" },
    });
    // Off its code, the tile's comment goes on what the tile cites.
    expect(commentAt(reviewed, document.getElementById("title"), general)?.place).toMatchObject({
      path: "worker/deliver.go",
    });
  });

  it("in a tile's frame is the tile's, on the line the frame marked", () => {
    const at = mount(
      `<div data-tile="t_schema"><iframe id="frame"
         data-comment-place='{"path":"api/handler.go","line":36,"side":"LEFT"}'></iframe></div>`,
      "#frame",
    );
    expect(commentAt(doc, at, general)?.place).toEqual({
      path: "api/handler.go",
      line: 36,
      side: "LEFT",
    });
    // A line off the pull request's diff, or a mark that is no place, is not taken.
    for (const mark of [
      '{"path":"api/handler.go","line":120,"side":"RIGHT"}',
      '{"path":"api/handler.go","line":"36","side":"LEFT"}',
      "not json",
    ]) {
      at.setAttribute("data-comment-place", mark);
      expect(commentAt(doc, at, general)?.place).toBeNull();
    }
  });
});
