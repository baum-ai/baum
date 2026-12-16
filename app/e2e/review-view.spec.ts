import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Locator, type Page } from "@playwright/test";
import { REVIEW_1303 } from "../src/review-view/fixture-1303";
import { HUNKS } from "../src/review-view/fixture-1303-hunks";
import { reviewDocumentFor } from "../../viewer/test/review-document";
import { launchURL } from "./inbox-helpers";

// The review page's rail and places on the fixture's acme/demo#7,
// whose tile route answers with #1303's baum.review/2 document, as the daemon
// serves it. REVIEW_VIEW_SHOTS=<dir> also writes a picture of each
// place at each width, light and dark.

const PR7 = "repository=acme%2Fdemo&pr=7";
const SHOTS = process.env.REVIEW_VIEW_SHOTS ?? "";

async function open(
  page: Page,
  search: string,
  answer: Record<string, unknown> = { document: REVIEW_1303 },
) {
  await page.route(/\/api\/tiles\?/, (route) => route.fulfill({ json: answer }));
  // The page reads a version as stored first: a baum.review/2 document goes
  // on to the tile route, a baum.review/1 one is drawn as it is.
  await page.route(/\/api\/document\?/, (route) => route.fulfill({ json: answer.document }));
  await signedIn(page, search);
}

/** Opens the app's address with `search`, signed in, as the daemon serves it. */
async function signedIn(page: Page, search: string) {
  if (!page.url().includes("/s/")) {
    await page.goto(await launchURL());
    await page.waitForURL(/\/s\//);
  }
  await page.goto(`${new URL(page.url()).pathname}?${search}`);
}

const overflows = (page: Page) =>
  page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth);

function watchErrors(page: Page) {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().includes("Failed to load resource"))
      errors.push(m.text());
  });
  return errors;
}

/** A row of the rail, which on the tiles page is the way through the page. */
const railRow = (page: Page, name: string) =>
  page.locator("#review-rail").getByRole("button", { name: new RegExp(`^${name}(, \\d+)?$`) });
/** The rail's own mark of the tiles page: its How it works group. */
const tilesRail = (page: Page) => railRow(page, "How it works");

const PLACES = [
  ["overview", ""],
  ["sections", "&pane=section&section=sec_allowlist"],
  ["context", "&pane=section&section=context"],
  ["encryption", "&pane=section&section=sec_encryption"],
  ["section-code", "&pane=section&section=sec_allowlist&section_view=code"],
  ["section-tests", "&pane=section&section=sec_allowlist&section_view=tests"],
  ["section-session", "&pane=section&section=sec_relay&section_view=session"],
  ["code", "&pane=tile&tile=code&tile_item=oss%2Finternal%2Fuiserver%2Fremote.go"],
] as const;

test("the rail switches places, keeps them in the address and survives a reload", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7);
  await expect(railRow(page, "Overview")).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator('[role="tablist"][aria-label="Review"]')).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "How a phone reaches the daemon" })).toBeVisible();
  await railRow(page, "How it works").click();
  await expect(page).toHaveURL(/section=sec_pairing/);
  await railRow(page, "What a phone can do").click();
  await expect(page.getByRole("heading", { name: "What a phone can reach" })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: "What a phone can reach" })).toBeVisible();
  await expect(railRow(page, "What a phone can do")).toHaveAttribute("aria-pressed", "true");
  await railRow(page, "Files changed").click();
  await expect(page).toHaveURL(/tile=code/);
  await page.goBack();
  await expect(page).toHaveURL(/section=sec_allowlist/);
  expect(errors).toEqual([]);
});

/** #1303 with its code tile showing `lines` of `hunk`, `focus` marked. */
function withCode(hunk: string, lines: [number, number], focus: number[]) {
  const text = (HUNKS.find((each) => each.id === hunk)?.diff?.lines ?? [])
    .flatMap((line) =>
      line.kind !== "remove" && line.new_line >= lines[0] && line.new_line <= lines[1]
        ? [line.text]
        : [],
    )
    .join("\n");
  return {
    document: {
      ...REVIEW_1303,
      tiles: REVIEW_1303.tiles.map((tile) =>
        tile.id === "code_remote_routes" ? { ...tile, data: { hunk, lines, focus, text } } : tile,
      ),
    },
  };
}

test("a diagram's source link opens the cited line and Back restores the diagram", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7, {
    document: {
      ...REVIEW_1303,
      tiles: REVIEW_1303.tiles.map((tile) =>
        tile.id === "dg_shape"
          ? { ...tile, cites: [{ type: "hunk", id: "h_routes", lines: [41, 45] }] }
          : tile,
      ),
    },
  });
  const tile = page.locator('[data-tile="dg_shape"]');
  const link = tile.getByRole("button", { name: /remote\.go\s*:41–45/ });
  await link.click();
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote\.go%23L41/);
  await expect(page.locator('#review-view-file tr[data-new-line="41"]')).toBeInViewport();
  await page.goBack();
  await expect(link).toBeVisible();
  expect(errors).toEqual([]);
});

test("a trimmed code tile reads the reviewed patch and links to the highlighted line", async ({
  page,
}) => {
  const errors = watchErrors(page);
  const hunk = HUNKS.find((each) => each.id === "h_routes")!;
  const patch = [hunk.diff!.header, ...hunk.diff!.lines.map((line) => "+" + line.text)].join("\n");
  const versions: string[] = [];
  await page.route(/\/api\/patch\?/, (route) => {
    const params = new URL(route.request().url()).searchParams;
    if (params.get("path") !== hunk.path) return route.fallback();
    versions.push(params.get("version") ?? "");
    return route.fulfill({ json: { patch } });
  });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`, {
    document: {
      ...REVIEW_1303,
      index: {
        ...REVIEW_1303.index,
        hunks: HUNKS.map((each) => (each === hunk ? { ...hunk, diff: undefined } : each)),
      },
      tiles: REVIEW_1303.tiles.map((tile) =>
        tile.id === "code_remote_routes"
          ? {
              ...tile,
              state: "unavailable",
              data: { hunk: hunk.id, lines: [61, 64], focus: [62] },
              problems: ["the hunk's text is not available"],
            }
          : tile,
      ),
    },
  });
  const tile = page.locator('[data-tile="code_remote_routes"]');
  await expect(tile.locator('tr[data-new-line="62"][data-focus]')).toContainText("resolve-thread");
  expect(versions).toEqual([String(REVIEW_1303.review.version)]);
  await tile.getByRole("button", { name: "Show diff" }).click();
  await expect(tile.locator('[data-excerpt="diff"]')).toBeVisible();
  await tile.getByRole("button", { name: hunk.path, exact: true }).click();
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote\.go%23L62/);
  await expect(page.locator('#review-view-file tr[data-new-line="62"]')).toBeInViewport();
  expect(errors).toEqual([]);
});

test("a code tile draws its hunk's diff, folds a long one and opens its file", async ({ page }) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const tile = page.locator('[data-tile="code_remote_routes"]');
  const shot = async (name: string) => {
    if (!SHOTS) return;
    mkdirSync(SHOTS, { recursive: true });
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400);
      await tile.screenshot({ path: join(SHOTS, `${name}-${scheme}.png`) });
    }
    await page.emulateMedia({ colorScheme: "light" });
  };
  await open(
    page,
    `${PR7}&pane=section&section=sec_allowlist`,
    withCode("h_shutdown", [992, 1003], [997, 998]),
  );
  const rows = tile.locator("tbody tr");
  // The hunk's header, the removed line and the twelve lines.
  await expect(rows).toHaveCount(14);
  await expect(rows.nth(4)).toContainText("Shutdown:     queue.Shutdown,");
  await expect(tile.locator("tbody tr[data-focus]")).toHaveCount(2);
  await shot("code-tile-diff");
  await tile.getByRole("button", { name: "Read result" }).click();
  await expect(rows).toHaveCount(12);
  await expect(tile.locator("tbody tr[data-focus]")).toHaveCount(2);
  await tile.getByRole("button", { name: "Show diff" }).click();
  await expect(rows.nth(4)).toContainText("Shutdown:     queue.Shutdown,");
  await open(
    page,
    `${PR7}&pane=section&section=sec_allowlist`,
    withCode("h_routes", [17, 49], [45, 46]),
  );
  // A wholly added excerpt starts as source, without a diff header.
  await expect(tile.locator('[data-excerpt="source"]')).toBeVisible();
  await expect(rows).toHaveCount(12);
  await expect(tile.locator("tbody tr[data-focus]")).toHaveCount(2);
  await shot("code-tile-folded");
  await tile.getByRole("button", { name: "Show all 33 lines" }).click();
  await expect(rows).toHaveCount(33);
  await tile.getByRole("button", { name: "Show diff" }).click();
  await expect(rows).toHaveCount(34);
  await tile.getByRole("button", { name: "Show fewer lines" }).click();
  await expect(rows).toHaveCount(13);
  await tile.getByRole("button", { name: "oss/internal/uiserver/remote.go", exact: true }).click();
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote\.go%23L45/);
  await expect(page.locator('#review-view-file tr[data-new-line="45"]')).toBeInViewport();
  expect(errors).toEqual([]);
});

test("Files changed filters its tree by kind and section, and remembers the kinds", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, `${PR7}${PLACES.find(([name]) => name === "code")![1]}`);
  const files = page.getByRole("navigation", { name: "Changed files" });
  await expect(files.getByRole("button", { name: "oss", exact: true })).toBeVisible();
  await expect(files.getByRole("button", { name: /remote_test\.go/ })).toBeVisible();
  const filter = page.locator('summary[aria-label^="Filter files"]');
  await filter.click();
  const menu = page.getByRole("menu", { name: "Show files" });
  await menu.getByRole("menuitemcheckbox", { name: /^Tests/ }).click();
  await expect(files.getByRole("button", { name: /remote_test\.go/ })).toHaveCount(0);
  await expect(filter).toHaveAttribute("aria-label", /shown$/);
  await page.keyboard.press("Escape");
  await page.reload();
  await expect(files.getByRole("button", { name: /remote_test\.go/ })).toHaveCount(0);
  await filter.click();
  // A section's title longer than the menu ends in an ellipsis; the list
  // never scrolls sideways.
  const rows = menu.locator(".filter-menu-rows");
  await rows.evaluate((list) => {
    const label = [...list.querySelectorAll(".filter-menu-label")].at(-1)!;
    label.textContent = "A section title long enough to run past the menu's edge ".repeat(3);
  });
  expect(await rows.evaluate((list) => list.scrollWidth - list.clientWidth)).toBe(0);
  await menu.getByRole("menuitemcheckbox", { name: /^Pairing/ }).hover();
  await menu.getByRole("button", { name: "Only Pairing" }).click();
  await expect(files.getByRole("button", { name: /relay\.go/ })).toHaveCount(0);
  await menu.getByRole("button", { name: "Show all" }).click();
  await expect(files.getByRole("button", { name: /remote_test\.go/ })).toBeVisible();
  await page.keyboard.press("Escape");
  await files
    .getByRole("button", { name: /relay\.go/ })
    .first()
    .click();
  await expect(page).toHaveURL(/tile_item=oss%2Finternal%2Fremote%2Frelay\.go/);
  expect(await overflows(page)).toBe(false);
  expect(errors).toEqual([]);
});

test.describe("Files changed navigation", () => {
  const CODE = `${PR7}&pane=tile&tile=code`;

  test("the list holds its place while the diff scrolls", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 560 });
    await open(page, CODE);
    const files = page.getByRole("navigation", { name: "Changed files" });
    await files
      .getByRole("button", { name: /^remote\.go/ })
      .first()
      .click();
    await expect(page.getByRole("article", { name: /remote\.go diff/ })).toBeVisible();
    // Where the list is, against the panel that scrolls it, after a frame
    // (its height follows the scroll on the next one).
    const at = (to: "top" | "bottom") =>
      files.evaluate(async (nav, to) => {
        let scroller: HTMLElement | null = nav.parentElement;
        while (scroller && !/auto|scroll/.test(getComputedStyle(scroller).overflowY))
          scroller = scroller.parentElement;
        if (!scroller) return null;
        // Partway down: at the very end, its column ending pushes the list up.
        scroller.scrollTo({ top: to === "top" ? 0 : 600 });
        await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
        const panel = scroller.getBoundingClientRect();
        const list = nav.getBoundingClientRect();
        return {
          scrolled: scroller.scrollTop,
          top: list.top - panel.top,
          bottom: list.bottom,
          panelBottom: Math.min(panel.bottom, window.innerHeight),
        };
      }, to);
    // Before the page scrolls, the list already ends on screen, so its last
    // rows are reached by scrolling it alone.
    const before = await at("top");
    expect(before).not.toBeNull();
    expect(before!.bottom).toBeLessThanOrEqual(before!.panelBottom + 1);
    // Scrolled down, the list is pinned under the review's bar, whole within
    // the panel.
    const after = await at("bottom");
    expect(after!.scrolled).toBeGreaterThan(100);
    expect(Math.abs(after!.top - 48)).toBeLessThanOrEqual(4);
    expect(after!.bottom).toBeLessThanOrEqual(after!.panelBottom + 1);
  });

  test("the sections rail ends on screen before the page scrolls", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 520 });
    await open(page, PR7);
    const rail = page.locator("#review-rail");
    await expect(rail).toBeVisible();
    await expect
      .poll(() =>
        rail.evaluate((nav) => {
          let scroller: HTMLElement | null = nav.parentElement;
          while (scroller && !/auto|scroll/.test(getComputedStyle(scroller).overflowY))
            scroller = scroller.parentElement;
          const bottom = Math.min(
            scroller?.getBoundingClientRect().bottom ?? window.innerHeight,
            window.innerHeight,
          );
          return {
            fits: nav.getBoundingClientRect().bottom <= bottom + 1,
            scrolls: nav.scrollHeight > nav.clientHeight,
          };
        }),
      )
      .toEqual({ fits: true, scrolls: true });
    // Scrolled to its last row, the way to fold it is still at its top.
    await rail.evaluate((nav) => nav.scrollTo({ top: nav.scrollHeight }));
    const collapse = rail.getByRole("button", { name: "Collapse sections" });
    const [box, railBox] = [await collapse.boundingBox(), await rail.boundingBox()];
    expect(box!.y - railBox!.y).toBeLessThan(40);
    await collapse.click();
    await expect(page.getByRole("button", { name: "Expand sections" })).toBeVisible();
  });

  test("a directory of the tree folds and unfolds, with the keys too", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await open(page, CODE);
    const files = page.getByRole("navigation", { name: "Changed files" });
    const dir = files.getByRole("button", { name: "uiserver", exact: true });
    await expect(dir).toHaveAttribute("aria-expanded", "true");
    // The open file's directories stay open; open a file elsewhere first.
    await files
      .getByRole("button", { name: /^relay\.go/ })
      .first()
      .click();
    const test = files.getByRole("button", { name: /^remote_test\.go/ });
    await expect(test).toBeVisible();
    await dir.click();
    await expect(dir).toHaveAttribute("aria-expanded", "false");
    await expect(test).toHaveCount(0);
    await dir.press("ArrowRight");
    await expect(dir).toHaveAttribute("aria-expanded", "true");
    await dir.press("ArrowDown");
    await expect(page.locator(":focus")).toContainText("remote");
    await page.keyboard.press("ArrowLeft");
    await expect(dir).toBeFocused();
    await page.keyboard.press("ArrowLeft");
    await expect(dir).toHaveAttribute("aria-expanded", "false");
    // The arrows moved the focus and nothing else: the open file is the same.
    await expect(page).toHaveURL(/tile_item=oss%2Finternal%2Fremote%2Frelay\.go/);
  });

  test("a search narrows the list and Enter opens the match", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await open(page, CODE);
    const files = page.getByRole("navigation", { name: "Changed files" });
    await expect(files).toBeVisible();
    await page.keyboard.press("/");
    const search = files.getByRole("searchbox", { name: "Search changed files" });
    await expect(search).toBeFocused();
    await search.fill("remote test");
    await expect(files.getByRole("button", { name: /^remote_test\.go/ })).toBeVisible();
    await expect(files.getByRole("button", { name: /^relay\.go/ })).toHaveCount(0);
    await search.press("Enter");
    await expect(page).toHaveURL(/tile_item=oss%2Finternal%2Fuiserver%2Fremote_test\.go/);
    await search.fill("zzzz");
    await expect(files.getByText("No files match")).toBeVisible();
    await search.press("Escape");
    await expect(search).toHaveValue("");
    await expect(search).toBeFocused();
    await search.press("Escape");
    await expect(search).not.toBeFocused();
  });

  test("Ctrl+F finds in the open file, counts the matches and steps through them", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 700 });
    await open(page, CODE);
    const files = page.getByRole("navigation", { name: "Changed files" });
    await files
      .getByRole("button", { name: /^remote\.go/ })
      .first()
      .click();
    await expect(page.getByRole("article", { name: /remote\.go diff/ })).toBeVisible();
    await page.keyboard.press("Control+f");
    const bar = page.getByRole("search", { name: "Find in file" });
    const input = bar.getByRole("searchbox");
    await expect(input).toBeFocused();
    await input.fill("e");
    const status = bar.getByRole("status");
    await expect(status).toHaveText(/^1 of \d+$/);
    const total = Number((await status.textContent())!.split(" of ")[1]);
    expect(total).toBeGreaterThan(1);
    await input.press("Enter");
    await expect(status).toHaveText(`2 of ${total}`);
    await input.press("Shift+Enter");
    await expect(status).toHaveText(`1 of ${total}`);
    await bar.getByRole("button", { name: "Next match" }).click();
    await expect(status).toHaveText(`2 of ${total}`);
    // The matches are marked with the highlight registry.
    const marked = await page.evaluate(() => ({
      all: CSS.highlights.get("code-find-0")?.size ?? 0,
      current: CSS.highlights.get("code-find-current-0")?.size ?? 0,
    }));
    expect(marked).toEqual({ all: total, current: 1 });
    await expect(bar).toBeInViewport();
    if (SHOTS) {
      mkdirSync(SHOTS, { recursive: true });
      await page.screenshot({ path: join(SHOTS, "find-in-file.png"), animations: "disabled" });
    }
    await bar.getByRole("button", { name: "Match case" }).click();
    await input.fill("Func");
    await expect(status).toHaveText("No matches");
    await input.press("Escape");
    await expect(bar).toHaveCount(0);
    expect(await page.evaluate(() => CSS.highlights.size)).toBe(0);
  });
});

test("a section's views switch, keep their place in the address and reset per section", async ({
  page,
}) => {
  const errors = watchErrors(page);
  // Narrow enough that the section's views share one column.
  await page.setViewportSize({ width: 1280, height: 900 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  const views = page.getByRole("tablist", { name: "Section views" });
  await expect(views.getByRole("tab")).toHaveText([
    "Overview",
    "Code 1",
    "Tests 1",
    "Session 0",
    "Docs 1",
  ]);
  await expect(views.getByRole("tab", { name: "Session" })).toBeDisabled();
  await views.getByRole("tab", { name: "Code" }).click();
  await expect(page).toHaveURL(/section_view=code/);
  await expect(
    page.getByRole("article", { name: "oss/internal/uiserver/remote.go diff" }),
  ).toBeVisible();
  // The arrows pass over the disabled Session.
  await page.keyboard.press("ArrowRight");
  await expect(page).toHaveURL(/section_view=tests/);
  await page.keyboard.press("ArrowRight");
  await expect(page).toHaveURL(/section_view=docs/);
  await expect(page.getByRole("article", { name: "oss/SECURITY.md diff" })).toBeVisible();
  await page.reload();
  await expect(views.getByRole("tab", { name: "Docs" })).toHaveAttribute("aria-selected", "true");
  await railRow(page, "Relay connection").click();
  await expect(page).toHaveURL(/section=sec_relay/);
  await expect(page).not.toHaveURL(/section_view/);
  await expect(views.getByRole("tab", { name: "Overview" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await views.getByRole("tab", { name: "Session" }).click();
  await expect(page.getByRole("blockquote").first()).toHaveText(
    "use an encrypted relay that we run",
  );
  await page.goBack();
  await expect(page).not.toHaveURL(/section_view/);
  expect(errors).toEqual([]);
});

test("a wide section shows its Overview beside its other views, which stay in sight", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1920, height: 900 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  // The column starts collapsed, the Overview taking the section, until opened.
  await expect(page.locator("[data-section-body]")).toBeVisible();
  await expect(page.locator("[data-section-side]")).toHaveCount(0);
  await page.getByRole("button", { name: "Expand section views" }).click();
  const views = page.getByRole("tablist", { name: "Section views" });
  // The Overview has its own column, so it leaves the row; Code is first.
  await expect(views.getByRole("tab")).toHaveText(["Code 1", "Tests 1", "Session 0", "Docs 1"]);
  await expect(views.getByRole("tab", { name: "Code" })).toHaveAttribute("aria-selected", "true");
  await expect(page.locator("[data-section-body]")).toBeVisible();
  const side = page.locator("[data-section-side]");
  const diff = side.getByRole("article", { name: "oss/internal/uiserver/remote.go diff" });
  await expect(diff).toBeVisible();
  const overview = await page.locator("[data-section-body]").boundingBox();
  const beside = await side.boundingBox();
  expect(beside!.x).toBeGreaterThan(overview!.x + overview!.width);
  await views.getByRole("tab", { name: "Tests" }).click();
  await expect(page).toHaveURL(/section_view=tests/);
  await expect(page.locator("[data-section-body]")).toBeVisible();
  // The views' column stays put while the Overview scrolls under it.
  const top = (await side.boundingBox())!.y;
  await page.mouse.wheel(0, 600);
  await expect.poll(async () => (await side.boundingBox())!.y).toBeLessThanOrEqual(top);
  await expect(views).toBeInViewport();
  expect(await overflows(page)).toBe(false);
  if (SHOTS) {
    mkdirSync(SHOTS, { recursive: true });
    await page.evaluate(() => document.querySelector(".local-main")!.scrollTo({ top: 0 }));
    await views.getByRole("tab", { name: "Code" }).click();
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400);
      await page.screenshot({ path: join(SHOTS, `section-split-1920-${scheme}.png`) });
    }
  }
  expect(errors).toEqual([]);
});

test("Where this fits opens a file whole beside the context when wide, in a dialog when narrow", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.route(/\/api\/file\?/, (route) => {
    const path = new URL(route.request().url()).searchParams.get("path")!;
    const content = Array.from(
      { length: 120 },
      (_, n) => `func line${n + 1}() string { return "${path}" } // a long line of the file, whole`,
    ).join("\n");
    return route.fulfill({
      json: { path, content: `package x\n\n${content}\n`, truncated: false },
    });
  });
  await page.setViewportSize({ width: 1920, height: 900 });
  await open(page, `${PR7}&pane=section&section=context`);
  const split = page.locator("[data-context-split]");
  await expect(split).toBeVisible();
  await expect(page.locator("[data-context-file]")).toHaveCount(0);
  await page.getByRole("button", { name: "daemon.go" }).click();
  const column = page.locator("[data-context-file]");
  await expect(
    column.getByRole("region", { name: "Contents of oss/internal/cli/daemon.go" }),
  ).toBeVisible();
  // Its diff never opens: the address stays on Where this fits.
  await expect(page).not.toHaveURL(/tile=code/);
  await expect(page.getByRole("button", { name: "daemon.go" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  const context = await split.locator("> div").first().boundingBox();
  expect((await column.boundingBox())!.x).toBeGreaterThan(context!.x + context!.width);
  // The code scrolls in the column, which stays in sight.
  const code = column.getByRole("region");
  await expect.poll(() => code.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
  await expect(column).toBeInViewport();
  await page.getByRole("button", { name: "remote.go" }).click();
  await expect(
    column.getByRole("region", { name: "Contents of oss/internal/uiserver/remote.go" }),
  ).toBeVisible();
  expect(await overflows(page)).toBe(false);
  if (SHOTS) {
    mkdirSync(SHOTS, { recursive: true });
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400);
      await page.screenshot({ path: join(SHOTS, `context-file-1920-${scheme}.png`) });
    }
  }
  await page.setViewportSize({ width: 900, height: 900 });
  await expect(split).toHaveCount(0);
  await page.getByRole("button", { name: "server.go" }).first().click();
  const dialog = page.getByRole("dialog");
  await expect(
    dialog.getByRole("heading", { name: "oss/internal/uiserver/server.go" }),
  ).toBeVisible();
  await expect(dialog.getByRole("region")).toContainText("package x");
  if (SHOTS) {
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400);
      await page.screenshot({ path: join(SHOTS, `context-file-900-${scheme}.png`) });
    }
  }
  expect(errors).toEqual([]);
});

test("code shows the colour of a CSS variable the repository defines in another file", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.route(/\/api\/css-variables\?/, (route) =>
    route.fulfill({
      json: {
        variables: {
          "--text-secondary": "var(--ink-600)",
          "--ink-600": "color-mix(in srgb, #000000 75%, #ffffff)",
        },
        truncated: false,
      },
    }),
  );
  await page.route(/\/api\/file\?/, (route) => {
    const path = new URL(route.request().url()).searchParams.get("path")!;
    const content = [
      ".a { color: var(--text-secondary); }",
      ".b { color: var(--local); }",
      ":root { --local: color-mix(in srgb, #000000 50%, #ffffff); }",
      // The app defines --text-primary; the repository does not, so no swatch.
      ".c { color: var(--text-primary); }",
    ].join("\n");
    return route.fulfill({ json: { path, content: `${content}\n`, truncated: false } });
  });
  await page.setViewportSize({ width: 1920, height: 900 });
  await open(page, `${PR7}&pane=section&section=context`);
  await page.getByRole("button", { name: "daemon.go" }).click();
  const code = page.locator("[data-context-file]").getByRole("region");
  const swatches = code.locator(".code-colour-swatch");
  const colours = () =>
    swatches.evaluateAll((spans) =>
      spans.map((span) => (span as HTMLElement).style.getPropertyValue("--swatch")),
    );
  // var(--text-secondary), var(--local), and on the definition the value
  // and its two literals; nothing for var(--text-primary).
  await expect.poll(async () => (await colours()).length).toBe(5);
  const [secondary, local] = await colours();
  // 25% white and 50% white, however the browser writes the computed colour.
  expect(secondary).toMatch(/0\.25\b|\b64\b/);
  expect(local).toMatch(/0\.5\b|\b128\b/);
  // The swatch holds no text: the line reads and copies as written.
  await expect(code).toContainText(".a { color: var(--text-secondary); }");
  expect(errors).toEqual([]);
});

test("Where this fits draws a long file's lines as they scroll into view", async ({ page }) => {
  const errors = watchErrors(page);
  // 5,000 lines, the widest in the middle, so the code's width must not
  // depend on which lines are drawn.
  const lines = Array.from({ length: 5_000 }, (_, n) =>
    n === 2_500 ? `\t// ${"wide ".repeat(60)}` : `\tline${n + 1} := ${n}`,
  );
  await page.route(/\/api\/file\?/, (route) => {
    const path = new URL(route.request().url()).searchParams.get("path")!;
    return route.fulfill({ json: { path, content: lines.join("\n"), truncated: false } });
  });
  await page.setViewportSize({ width: 1920, height: 900 });
  await open(page, `${PR7}&pane=section&section=context`);
  await page.getByRole("button", { name: "daemon.go" }).click();
  const code = page
    .locator("[data-context-file]")
    .getByRole("region", { name: "Contents of oss/internal/cli/daemon.go" });
  await expect(code).toContainText("line1 := 0");
  const drawn = () => code.locator(".local-file-line").count();
  expect(await drawn()).toBeLessThan(300);
  const width = await code.evaluate((box) => box.scrollWidth);
  await code.evaluate((box) => {
    box.scrollTop = box.scrollHeight;
  });
  await expect(code).toContainText("line5000 := 4999");
  expect(await drawn()).toBeLessThan(300);
  expect(await code.evaluate((box) => box.scrollWidth)).toBe(width);
  // The row heights the list counts are the rows the page draws.
  const last = code.locator(".local-file-line").last();
  await expect(last.locator(".local-file-number")).toHaveText("5000");
  const bottom = await code.evaluate((box) => box.getBoundingClientRect().bottom);
  expect((await last.boundingBox())!.y).toBeLessThan(bottom);
  expect(errors).toEqual([]);
});

test("a section keeps the reading measure until its side column opens, then takes the whole pane", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 2560, height: 900 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  const pane = page.locator("#review-section");
  const section = page.locator("[data-section-split]");
  await expect(page.locator("[data-section-body]")).toBeVisible();
  const paneWidth = (await pane.boundingBox())!.width;
  expect(paneWidth).toBeGreaterThan(1600);
  expect((await section.boundingBox())!.width).toBeLessThanOrEqual(1480);
  await page.getByRole("button", { name: "Expand section views" }).click();
  await expect(page.locator("[data-section-side]")).toBeVisible();
  await expect.poll(async () => (await section.boundingBox())!.width).toBeGreaterThan(1480);
  if (SHOTS) {
    mkdirSync(SHOTS, { recursive: true });
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400);
      await page.screenshot({ path: join(SHOTS, `section-split-2560-${scheme}.png`) });
    }
  }
  await page.getByRole("button", { name: "Collapse section views" }).click();
  await expect.poll(async () => (await section.boundingBox())!.width).toBeLessThanOrEqual(1480);
  expect(errors).toEqual([]);
});

test("a wide section's excerpts open in its side column, which collapses and resizes", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1920, height: 900 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist&section_view=tests`);
  await page.getByRole("button", { name: "Expand section views" }).click();
  const views = page.getByRole("tablist", { name: "Section views" });
  await expect(views.getByRole("tab", { name: "Tests" })).toHaveAttribute("aria-selected", "true");
  const side = page.locator("[data-section-side]");
  const overview = page.locator("[data-section-body]");
  const pageTop = () => page.evaluate(() => document.querySelector(".local-main")!.scrollTop);
  const diff = side.getByRole("article", { name: "oss/internal/uiserver/remote.go diff" });
  // Opening a row shows its first excerpt beside the Overview, which stays
  // where it was. (In sight first: Playwright scrolls to what it clicks.)
  await overview.getByRole("button", { name: /Deny by default/ }).scrollIntoViewIfNeeded();
  const before = await pageTop();
  await overview.getByRole("button", { name: /Deny by default/ }).click();
  await expect(page).toHaveURL(/section_view=code/);
  await expect(views.getByRole("tab", { name: "Code" })).toHaveAttribute("aria-selected", "true");
  await expect(diff).toBeInViewport();
  await expect(overview).toBeVisible();
  expect(await pageTop()).toBe(before);
  // Closing it leaves the column as it is.
  await views.getByRole("tab", { name: "Tests" }).click();
  await overview.getByRole("button", { name: /Deny by default/ }).click();
  await expect(views.getByRole("tab", { name: "Tests" })).toHaveAttribute("aria-selected", "true");
  // An excerpt pressed opens Code there too.
  await overview.getByRole("button", { name: /Deny by default/ }).click();
  await views.getByRole("tab", { name: "Tests" }).click();
  await overview
    .getByRole("button", { name: "oss/internal/uiserver/remote.go", exact: true })
    .and(page.getByTitle(/^Diff hunk/))
    .click();
  await expect(page).toHaveURL(/section_view=code/);
  await expect(diff).toBeInViewport();
  expect(await pageTop()).toBe(before);
  // The views' row stays at the top of the column, above what scrolls.
  const scroller = page.locator("[data-section-side-body]");
  await scroller.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
  });
  await expect.poll(() => scroller.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
  const row = (await page.locator("[data-section-side-tabs]").boundingBox())!;
  expect(Math.abs(row.y - (await side.boundingBox())!.y)).toBeLessThan(2);
  await expect(views).toBeInViewport();
  // The column collapses to a strip, which the Overview widens into, and
  // stays collapsed; an excerpt opens it again.
  const narrow = (await overview.boundingBox())!.width;
  await side.getByRole("button", { name: "Collapse section views" }).click();
  await expect(side).toHaveCount(0);
  await expect.poll(async () => (await overview.boundingBox())!.width).toBeGreaterThan(narrow);
  await page.reload();
  const expand = page.getByRole("button", { name: "Expand section views" });
  await expect(expand).toBeVisible();
  await overview.getByRole("button", { name: /Deny by default/ }).click();
  await overview
    .getByRole("button", { name: "oss/internal/uiserver/remote.go", exact: true })
    .and(page.getByTitle(/^Diff hunk/))
    .click();
  await expect(
    side.getByRole("article", { name: "oss/internal/uiserver/remote.go diff" }),
  ).toBeInViewport();
  await side.getByRole("button", { name: "Collapse section views" }).click();
  await expand.click();
  await expect(views).toBeVisible();
  // `]` folds it and opens it again; Control+] is the right-hand sidebar's.
  await page.keyboard.press("]");
  await expect(side).toHaveCount(0);
  await page.keyboard.press("]");
  await expect(views).toBeVisible();
  const sidebarFolded = page.getByRole("button", { name: /^Expand (conversation|side pane)$/ });
  const folded = await sidebarFolded.count();
  await page.keyboard.press("Control+]");
  await expect(sidebarFolded).toHaveCount(1 - folded);
  await expect(views).toBeVisible();
  await page.keyboard.press("Control+]");
  await expect(sidebarFolded).toHaveCount(folded);
  // Its divider resizes it from the keyboard too, and the width is kept.
  const divider = page.getByRole("separator", { name: "Resize section views" });
  const width = Number(await divider.getAttribute("aria-valuenow"));
  await divider.focus();
  await page.keyboard.press("Shift+ArrowLeft");
  await expect(divider).toHaveAttribute("aria-valuenow", String(width + 64));
  await page.reload();
  await expect(divider).toHaveAttribute("aria-valuenow", String(width + 64));
  expect(await overflows(page)).toBe(false);
  expect(errors).toEqual([]);
});

test("enlarging a path keeps the selected step, focus and reading position", async ({ page }) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1360, height: 860 });
  // At this width seven long station names fit only in the dialog.
  const steps = [
    "Configuration",
    "Authentication",
    "Authorization",
    "Initialization",
    "Reconciliation",
    "Serialization",
    "Acknowledgment",
  ].map((title, i) => ({
    title,
    more: "Detail for step " + (i + 1),
  }));
  await open(page, PR7, {
    document: {
      ...REVIEW_1303,
      tiles: REVIEW_1303.tiles.map((t) =>
        t.id === "dg_shape" ? { ...t, type: "path", data: { steps, source: [] } } : t,
      ),
    },
  });
  const card = page.locator('[data-tile="dg_shape"]');
  const opener = card.getByRole("button", { name: /^Enlarge / });
  const dialog = page.getByRole("dialog");
  const station = (parent: Locator, name: string) =>
    parent.getByRole("button", { name: new RegExp(name) });
  await expect(card.locator('[data-path="down"]')).toBeVisible();
  await station(card, "Authentication").click();
  await expect(card.getByText("Detail for step 2")).toBeVisible();
  await opener.focus();
  const top = () => opener.evaluate((el) => Math.round(el.getBoundingClientRect().top));
  const start = await top();
  await page.keyboard.press("Enter");
  await expect(dialog.locator('[data-path="across"]')).toBeVisible();
  await expect(dialog.getByText("Detail for step 2")).toBeVisible();
  await station(dialog, "Reconciliation").click();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
  await expect(card.getByText("Detail for step 5")).toBeVisible();
  await expect(station(card, "Authentication")).toHaveAttribute("aria-expanded", "false");
  await expect.poll(top).toBe(start);
  await opener.click();
  await dialog.getByRole("button", { name: "Close enlarged diagram" }).click();
  await expect(opener).toBeFocused();
  await expect(card.getByText("Detail for step 5")).toBeVisible();
  expect(errors).toEqual([]);
});

test("a flow keeps a detour next to its origin in the tab order at either size", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1340, height: 940 });
  const step = (title: string) => ({ title, more: "About " + title });
  const lanes = [
    {
      label: "Prepare",
      steps: [step("Reserve"), step("Publish"), step("Confirm"), step("Send"), step("Finish")],
    },
    { label: "Lease lost", from: 2, steps: [step("Withdraw")] },
    { label: "Read", steps: [step("Validate")] },
    { label: "Store", steps: [step("Keep")] },
  ];
  await open(page, PR7, {
    document: {
      ...REVIEW_1303,
      tiles: REVIEW_1303.tiles.map((t) =>
        t.id === "dg_shape" ? { ...t, data: { lanes, source: [] } } : t,
      ),
    },
  });
  const card = page.locator('[data-tile="dg_shape"]');
  const opener = card.getByRole("button", { name: /^Enlarge / });
  const move = async (root: Locator) => {
    await root.getByRole("button", { name: /Publish/ }).focus();
    await page.keyboard.press("Tab");
    const branch = root.getByRole("button", { name: /Withdraw/ });
    await expect(branch).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(root.getByRole("button", { name: /Confirm/ })).toBeFocused();
    return branch;
  };
  await expect(card.locator(".route-wires")).toBeHidden();
  const branch = await move(card);
  await branch.click();
  await opener.click();
  const large = page.locator("dialog.diagram-room");
  await expect(large.locator(".route-wires path")).toBeVisible();
  // All details replaces the step buttons with labels. Both ends of the
  // connector stay on the current rows as the rest of the path reflows.
  const wireError = () =>
    large.locator(".route-lane[data-split]").evaluate((lane) => {
      const wire = lane.querySelector<SVGPathElement>(".route-wires path")!;
      const centre = (selector: string) => {
        const box = lane.querySelector(selector)!.getBoundingClientRect();
        return box.top + box.height / 2;
      };
      const point = (distance: number) =>
        wire.getPointAtLength(distance).matrixTransform(wire.getScreenCTM()!);
      // The two 4 by 4 diagonals after the curve form the arrowhead.
      const tip = point(wire.getTotalLength() - Math.hypot(4, 4));
      const from = centre('[data-station="2"]');
      const to = centre('[data-diversion="2"]');
      return Math.max(Math.abs(from - to), Math.abs(point(0).y - from), Math.abs(tip.y - to));
    });
  await expect.poll(wireError).toBeLessThan(2);
  await large.getByRole("button", { name: /Reserve/ }).click();
  await expect(large.getByText("About Reserve")).toBeVisible();
  await expect.poll(wireError).toBeLessThan(2);
  await expect(large.getByText("About Withdraw")).toBeVisible();
  const track = large.locator(".route-track-name").first();
  const accent = await track.evaluate((el) => getComputedStyle(el).color);
  await page.evaluate(() =>
    document.documentElement.style.setProperty("--action-primary", "#673d91"),
  );
  await expect(track).not.toHaveCSS("color", accent);
  await expect(large.getByText("About Withdraw")).toBeVisible();
  await move(large);
  await page.keyboard.press("Escape");
  await expect(branch).toHaveAttribute("aria-expanded", "true");
  await expect(card.locator(".route-alternatives > li")).toHaveCSS("translate", "none");
  await opener.click();
  await large.getByRole("button", { name: "All details" }).click();
  await expect(large.getByText("About Confirm")).toBeVisible();
  await expect.poll(wireError).toBeLessThan(2);
  await large.getByRole("button", { name: "Collapse details" }).click();
  await expect.poll(wireError).toBeLessThan(2);
});

test("a flow keeps the labels and steps together as its tracks move side by side", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1800, height: 900 });
  await open(page, PR7);
  const flow = page.locator('[data-tile="dg_shape"] .route-tracks');
  await expect(flow).toBeVisible();
  const states = new Set<boolean>();
  for (const width of [390, 900, 1100, 1300, 1500, 1800]) {
    await page.setViewportSize({ width, height: 900 });
    const now = await flow.evaluate((el) => {
      const [first, second] = [...el.querySelectorAll("[data-lane]")].map((lane) =>
        lane.getBoundingClientRect(),
      );
      return {
        width: el.clientWidth,
        overflow: el.scrollWidth - el.clientWidth,
        side: first!.right <= second!.left,
      };
    });
    expect(now.overflow).toBeLessThanOrEqual(1);
    expect(now.side).toBe(now.width >= 480);
    states.add(now.side);
    await expect(flow.locator("[data-lane]").first().locator("[data-station]")).toHaveCount(5);
    await expect(flow.locator("h4").first()).toHaveText("Phone");
  }
  expect(states.size).toBe(2);
});

test("every review place fits the page at phone, tablet and desktop widths", async ({ page }) => {
  // A picture shows more of the page than the check needs.
  if (SHOTS) test.setTimeout(120_000);
  for (const [name, place] of PLACES) {
    const search = `${PR7}${place}`;
    if (place === "") await open(page, search);
    else await signedIn(page, search);
    for (const width of [390, 900, 1440]) {
      await page.setViewportSize({ width, height: SHOTS ? 1800 : 900 });
      await expect(page.locator("#review-section")).toBeVisible();
      await expect(page.locator('[role="tablist"][aria-label="Review"]')).toHaveCount(0);
      expect(await overflows(page), `${name} at ${width}px`).toBe(false);
      if (!SHOTS) continue;
      mkdirSync(SHOTS, { recursive: true });
      for (const scheme of ["light", "dark"] as const) {
        await page.emulateMedia({ colorScheme: scheme });
        // The pane fades in as it arrives.
        await page.waitForTimeout(400);
        await page.screenshot({
          path: join(SHOTS, `${name}-${width}-${scheme}.png`),
          fullPage: true,
        });
      }
      await page.emulateMedia({ colorScheme: "light" });
    }
  }
});

test("a tile the person added is removed from its menu, and Undo puts it back", async ({
  page,
}) => {
  const added = {
    id: "lib_retry_notes",
    type: "prose",
    owner: "sec_allowlist",
    title: "Retry notes",
    state: "ready" as const,
    cites: [],
    data: { text: "Retries double their delay.", anchors: [] },
    added: true,
    from: 1,
  };
  const document = { ...REVIEW_1303, tiles: [...REVIEW_1303.tiles, added] };
  const sent: { tile?: string; action?: string; pr?: number }[] = [];
  await page.route(/\/api\/tiles\/added$/, async (route) => {
    const body = route.request().postDataJSON();
    sent.push(body);
    await route.fulfill({ json: { tile: body.tile, action: body.action } });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`, { document });
  const tile = page.locator('[role="figure"][data-tile="lib_retry_notes"]');
  await expect(tile.getByRole("heading", { name: "Retry notes" })).toBeVisible();
  await expect(tile.locator("[data-added-note]")).toHaveText("From version 1");
  // A tile the model placed has no Remove. A menu closes as the page
  // scrolls, so its button is scrolled to (and the scroll's event has
  // passed) before it is clicked.
  const openMenu = (title: string) =>
    expect(async () => {
      const button = page.getByRole("button", { name: `Actions for ${title}` });
      await button.scrollIntoViewIfNeeded();
      await page.evaluate(
        () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
      );
      await button.click();
      await expect(page.getByRole("menuitem", { name: "Ask about this tile" }).first()).toBeVisible(
        {
          timeout: 1000,
        },
      );
    }).toPass({ timeout: 10000 });
  await openMenu("What a phone can reach");
  await expect(page.getByRole("menuitem", { name: "Remove" })).toHaveCount(0);
  // Opening another tile's menu closes this one.
  await openMenu("Retry notes");
  await page.getByRole("menuitem", { name: "Remove" }).click();
  await expect.poll(() => sent.map((each) => each.action)).toEqual(["remove"]);
  expect(sent[0]).toMatchObject({ tile: "lib_retry_notes", pr: 7 });
  const toast = page.locator(".local-toast");
  await expect(toast).toContainText("Removed Retry notes");
  await toast.getByRole("button", { name: "Undo" }).click();
  await expect.poll(() => sent.map((each) => each.action)).toEqual(["remove", "restore"]);
  expect(sent[1]).toMatchObject({ tile: "lib_retry_notes", pr: 7 });
});

test("tiles being made stand on their sections as pending cards", async ({ page }) => {
  const drafts = [
    {
      tile: "draft_1",
      title: "Route table",
      phase: "checking",
      round: 2,
      section: "sec_allowlist",
    },
    { tile: "draft_2", title: "Where it runs", phase: "writing", section: "context" },
  ];
  const removed: string[] = [];
  await page.route(/\/api\/tiles\/drafts\//, async (route) => {
    removed.push(new URL(route.request().url()).pathname.split("/").at(-1)!);
    await route.fulfill({ json: {} });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  const answer = { document: REVIEW_1303, drafts };
  await open(page, `${PR7}&pane=section&section=sec_allowlist`, answer);
  const first = page.locator('[data-tile-draft="draft_1"]');
  await expect(first).toContainText("Route table");
  await expect(first).toContainText("Checking (round 2)");
  await expect(page.locator('[data-tile-draft="draft_2"]')).toHaveCount(0);
  await first.getByRole("button", { name: "Remove Route table" }).click();
  await expect.poll(() => removed).toEqual(["draft_1"]);
  await open(page, `${PR7}&pane=section&section=context`, answer);
  await expect(page.locator('[data-tile-draft="draft_2"]')).toContainText("Where it runs");
  await expect(page.locator('[data-tile-draft="draft_1"]')).toHaveCount(0);
});

test("the Overview shows the tiles added to it and the cards of those being made", async ({
  page,
}) => {
  const added = {
    id: "added_images_0a1b2c3d4e",
    type: "prose",
    owner: "overview",
    title: "Screens after the change",
    state: "ready" as const,
    cites: [],
    data: { text: "The Tests view lists each test by name.", anchors: [] },
    added: true,
    from: 1,
  };
  const document = { ...REVIEW_1303, tiles: [...REVIEW_1303.tiles, added] };
  const drafts = [{ tile: "draft_1", title: "Retry timeline", phase: "writing" }];
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7, { document, drafts });
  const tile = page.locator(`[role="figure"][data-tile="${added.id}"]`);
  await expect(tile.getByRole("heading", { name: "Screens after the change" })).toBeVisible();
  await expect(page.locator('[data-tile-draft="draft_1"]')).toContainText("Retry timeline");
  // Neither stands on a section of How it works.
  await open(page, `${PR7}&pane=section&section=context`, { document, drafts });
  await expect(page.locator('[data-tile-draft="draft_1"]')).toHaveCount(0);
  await expect(page.locator(`[data-tile="${added.id}"]`)).toHaveCount(0);
});

/** A session at work on #7 and two decisions it made, as the daemon lists
 *  them, so the side pane has Sessions, Commits and Decisions. */
async function withSessionWork(page: Page) {
  const now = new Date().toISOString();
  await page.route("**/api/live-sessions", (route) =>
    route.fulfill({
      json: {
        sessions: [
          {
            agent: "claude-code",
            session_id: "running-on-7",
            state: "idle",
            waiting_reason: "turn_finished",
            started_at: now,
            last_activity_at: now,
            last_event: "stop",
            repository: "acme/demo",
            branch: "feature",
            pr: 7,
            title: "Resolve the conflict with the base",
          },
        ],
      },
    }),
  );
  const decision = (id: string, title: string, who: string) => ({
    decision_id: id,
    title,
    summary: `${title}, in short.`,
    category: "architecture",
    who,
    superseded: false,
    files: [],
    decided_at: now,
  });
  await page.route(/\/api\/decisions\?/, (route) =>
    route.fulfill({
      json: {
        review_generated_at: now,
        sessions: [
          {
            agent: "claude-code",
            session_id: "running-on-7",
            title: "Resolve the conflict with the base",
            live: true,
            coverage: "extracted",
            updated_at: now,
            capturing: false,
            decisions: [
              decision("dec_1", "Keep the relay opt-in", "user"),
              decision("dec_2", "Deny by default in the allowlist", "agent"),
            ],
          },
        ],
      },
    }),
  );
}

test("the rail's Sessions, Commits and Decisions are plain rows that open their panes", async ({
  page,
}) => {
  const errors = watchErrors(page);
  await withSessionWork(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7);
  const rail = page.locator("#review-rail");
  // Plain rows: nothing folds open under them, Files changed included.
  for (const name of ["Files changed", "Decisions", "Sessions", "Commits"])
    await expect(rail.getByRole("button", { name: new RegExp(`^${name}`) })).not.toHaveAttribute(
      "aria-expanded",
      /.*/,
    );
  const sessions = rail.getByRole("button", { name: /^Sessions/ });
  await sessions.click();
  await expect(page).toHaveURL(/pane=sessions/);
  const pane = page.locator("#review-section");
  await pane
    .getByRole("button", { name: /Resolve the conflict with the base/ })
    .first()
    .click();
  // A session opens on its own page, and Back returns to the list.
  await expect(page).toHaveURL(/page=sessions&session=claude-code%3Arunning-on-7/);
  await page.goBack();
  await expect(page).toHaveURL(/pane=sessions/);
  await expect(sessions).toHaveAttribute("aria-pressed", "true");
  await rail.getByRole("button", { name: /^Decisions/ }).click();
  await expect(page).toHaveURL(/pane=decisions/);
  await expect(
    pane.getByRole("button", { name: /Deny by default in the allowlist/ }).first(),
  ).toBeVisible();
  await railRow(page, "Overview").click();
  await expect(railRow(page, "Overview")).toHaveAttribute("aria-pressed", "true");
  expect(errors).toEqual([]);
});

test("below the side by side width the rail is a sheet, and the commits open from it", async ({
  page,
}) => {
  await page.setViewportSize({ width: 900, height: 900 });
  await open(page, PR7);
  await expect(page.locator("#review-rail")).toBeHidden();
  await page.locator('button[aria-controls="review-rail"]').first().click();
  await expect(page.locator("#review-rail")).toBeVisible();
  await page
    .locator("#review-rail")
    .getByRole("button", { name: /^Commits/ })
    .click();
  await expect(page).toHaveURL(/pane=commits/);
  expect(await overflows(page)).toBe(false);
});

test("Files changed names the open file once, in its diff's header", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, `${PR7}${PLACES.find(([name]) => name === "code")![1]}`);
  const file = page.locator("#review-view-file");
  await expect(
    file.getByRole("article", { name: "oss/internal/uiserver/remote.go diff" }),
  ).toContainText("Explained in");
  await expect(file.getByText("oss/internal/uiserver/remote.go", { exact: true })).toHaveCount(1);
});

for (const [width, height] of [
  [1280, 860],
  [720, 480],
] as const) {
  test(`Files changed reveals the selected diff at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await page.emulateMedia({ colorScheme: width === 720 ? "dark" : "light" });
    await open(page, `${PR7}&pane=tile&tile=code`);
    const files = page.getByRole("navigation", { name: "Changed files" });
    const path = "oss/internal/uiserver/remote.go";
    await files
      .getByRole("button", { name: /^remote\.go/ })
      .first()
      .click();
    const diff = page.getByRole("article", { name: `${path} diff` });
    const header = diff.getByText(path, { exact: true });
    await expect(header).toBeVisible();
    if (SHOTS) {
      mkdirSync(SHOTS, { recursive: true });
      await page.screenshot({
        path: join(SHOTS, `file-selected-${width}.png`),
        animations: "disabled",
      });
    }
    await expect(header).toBeInViewport();
    await page.keyboard.press("j");
    await expect(diff).toHaveCount(0);
    await page.keyboard.press("k");
    await expect(header).toBeInViewport();
    await expect(page).toHaveURL(/tile_item=oss%2Finternal%2Fuiserver%2Fremote\.go/);

    // A row lower in the scrollable list still opens a diff in view.
    await files
      .getByRole("button", { name: /^remote_test\.go/ })
      .first()
      .click();
    const laterPath = "oss/internal/uiserver/remote_test.go";
    const laterDiff = page.getByRole("article", { name: `${laterPath} diff` });
    await expect(laterDiff.getByText(laterPath, { exact: true })).toBeInViewport();
  });
}

test("every pull request opens on the rail, with no setting to choose a page", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, "repository=acme%2Fdemo&pr=7");
  await expect(tilesRail(page)).toBeVisible();
  // An address a risk's link wrote lands on its section in How it works.
  await signedIn(
    page,
    "repository=acme%2Fdemo&pr=7&pane=risk&risk_section=sec_allowlist&risk_id=rsk_always_allow",
  );
  await expect(railRow(page, "What a phone can do")).toHaveAttribute("aria-pressed", "true");
  await signedIn(page, "page=settings");
  await expect(page.locator("#review-page")).toHaveCount(0);
});

test("a version that was not arranged opens on the rail too", async ({ page }) => {
  // The fixture's acme/demo#12 was generated with a composition; #7 was not.
  await signedIn(page, "repository=acme%2Fdemo&pr=12");
  await expect(tilesRail(page)).toBeVisible();
  await signedIn(page, "repository=acme%2Fdemo&pr=7");
  await expect(tilesRail(page)).toBeVisible();
});

test("a baum.review/1 version draws its own Summary and sections in the rail", async ({ page }) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  // Any stored baum.review/1 document will do: the routes below answer with it.
  const stored = reviewDocumentFor("acme/widgets", 42)!;
  const section = stored.sections[0]!;
  await open(page, PR7, { document: stored });
  await expect(tilesRail(page)).toBeVisible();
  await expect(page.getByRole("heading", { name: "Summary", level: 2 })).toBeVisible();
  await open(page, `${PR7}&pane=section&section=${section.id}`, { document: stored });
  await expect(page.getByRole("heading", { name: section.title })).toBeVisible();
  expect(errors).toEqual([]);
});

test("a section's tile, washed while j is on it, keeps a gutter round its content", async ({
  page,
}) => {
  test.skip(!SHOTS, "a picture for REVIEW_VIEW_SHOTS");
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  const tile = page.locator('[data-tile="dg_allowlist"]');
  await expect(tile).toBeVisible();
  for (let i = 0; i < 20 && (await tile.getAttribute("data-review-block-active")) === null; i++)
    await page.keyboard.press("j");
  await expect(tile).toHaveAttribute("data-review-block-active", "");
  // The wash reaches past the tile's edge, so the picture takes a margin.
  mkdirSync(SHOTS, { recursive: true });
  const box = (await tile.boundingBox())!;
  const clip = { x: box.x - 24, y: box.y - 24, width: box.width + 48, height: box.height + 48 };
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.screenshot({ path: join(SHOTS, `section-active-tile-${scheme}.png`), clip });
  }
});

test("j and k go through a points block row by row, and Enter opens the row", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  const points = page.locator('[data-block="points"] [data-point]');
  await expect(points.first()).toBeVisible();
  const active = page.locator("[data-review-block-active]");
  // To the first row: the list itself is not a stop.
  for (let i = 0; i < 20; i++) {
    await page.keyboard.press("j");
    if ((await active.getAttribute("data-point")) !== null) break;
  }
  await expect(points.nth(0)).toHaveAttribute("data-review-block-active", "");
  await page.keyboard.press("j");
  await expect(points.nth(1)).toHaveAttribute("data-review-block-active", "");
  await expect(page.locator('[data-block="points"][data-review-block-active]')).toHaveCount(0);
  await page.keyboard.press("Enter");
  await expect(points.nth(1).getByRole("button").first()).toHaveAttribute("aria-expanded", "true");
  await page.keyboard.press("k");
  await expect(points.nth(0)).toHaveAttribute("data-review-block-active", "");
});

test("k back to the first block, and to the first place, shows the review's header again", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1400, height: 480 });
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  const blocks = page.locator("[data-review-block]");
  await expect(blocks.first()).toBeVisible();
  const top = () => page.evaluate(() => document.querySelector(".local-main")!.scrollTop);
  const count = await blocks.count();
  for (let i = 0; i < count; i++) await page.keyboard.press("j");
  await expect.poll(top).toBeGreaterThan(0);
  for (let i = 0; i < count; i++) await page.keyboard.press("k");
  await expect.poll(top).toBe(0);
  // Back through the places to the first, the page starts at its top too.
  for (let i = 0; i < count; i++) await page.keyboard.press("j");
  await expect.poll(top).toBeGreaterThan(0);
  for (let i = 0; i < 6; i++) await page.keyboard.press("Shift+K");
  await expect.poll(top).toBe(0);
  // On the first place already, Shift+K still takes a scrolled page back up.
  await page.evaluate(() => document.querySelector(".local-main")!.scrollTo({ top: 200 }));
  await expect.poll(top).toBeGreaterThan(0);
  await page.keyboard.press("Shift+K");
  await expect.poll(top).toBe(0);
});

test("lists linked GitHub and Linear issues in the rail and opens one in the app", async ({
  page,
}) => {
  const issues = [
    {
      id: "github:acme/demo#12",
      provider: "github",
      key: "#12",
      title: "Reviews lose their place on reload",
      state: "open",
      url: "https://github.com/acme/demo/issues/12",
      repository: "acme/demo",
      number: 12,
      closes: true,
    },
    {
      id: "linear:DEMO-42",
      provider: "linear",
      key: "DEMO-42",
      title: "Improve review navigation",
      state: "In progress",
      state_type: "started",
      url: "https://linear.app/acme/issue/DEMO-42",
    },
  ];
  await page.route("**/api/prs/issues?*", (route) => route.fulfill({ json: issues }));
  await page.route("**/api/prs/issue?*", (route) => {
    const id = new URL(route.request().url()).searchParams.get("id");
    const issue = issues.find((each) => each.id === id)!;
    return route.fulfill({
      json: {
        ...issue,
        author: "sam",
        created_at: "2026-11-30T10:00:00Z",
        body: "Reloading the page **forgets** the section being read.",
        labels: ["bug"],
        comments_total: 1,
        comments: [
          {
            author: "alex",
            body: "Seen on the Files tab too.",
            created_at: "2026-12-01T09:00:00Z",
            url: "https://github.com/acme/demo/issues/12#issuecomment-1",
          },
        ],
      },
    });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7);
  const rail = page.locator("#review-rail");
  const group = rail.getByRole("button", { name: /^Linked issues/ });
  await expect(group).toBeVisible();
  // Each issue is a row of the group, below Commits.
  const github = rail.getByRole("button", { name: /#12 Reviews lose their place on reload/ });
  await expect(github).toBeVisible();
  await expect(
    rail.getByRole("button", { name: /DEMO-42 Improve review navigation/ }),
  ).toBeVisible();
  // The group lists them all in the pane.
  await group.click();
  const pane = page.locator("#review-section");
  await expect(pane.getByRole("heading", { name: "Linked issues" })).toBeVisible();
  await expect(pane.getByText("Closes on merge")).toBeVisible();
  await expect(pane.getByText("In progress")).toBeVisible();
  // An issue opens in the app, with its description and comments, and a way
  // out to its tracker.
  await github.click();
  await expect(page).toHaveURL(/pane=issue&issue=github%3Aacme%2Fdemo%2312/);
  await expect(
    pane.getByRole("heading", { name: "Reviews lose their place on reload" }),
  ).toBeVisible();
  await expect(pane.getByText("forgets")).toBeVisible();
  await expect(pane.getByText("Seen on the Files tab too.")).toBeVisible();
  await expect(pane.getByRole("link", { name: "Open in GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/acme/demo/issues/12",
  );
  // The header no longer carries the issues.
  await expect(page.locator(".local-group-link", { hasText: "DEMO-42" })).toHaveCount(0);
  if (SHOTS) {
    mkdirSync(SHOTS, { recursive: true });
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForTimeout(400);
      await page.screenshot({ path: join(SHOTS, `linked-issue-${scheme}.png`) });
    }
    await group.click();
    await page.emulateMedia({ colorScheme: "light" });
    await page.waitForTimeout(400);
    await page.screenshot({ path: join(SHOTS, "linked-issues-light.png") });
  }
});

test("leaves the rail without a Linked issues row when the pull request links none", async ({
  page,
}) => {
  await page.route("**/api/prs/issues?*", (route) => route.fulfill({ json: [] }));
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7);
  const rail = page.locator("#review-rail");
  await expect(rail.getByRole("button", { name: /^Commits/ })).toBeVisible();
  await expect(rail.getByRole("button", { name: /^Linked issues/ })).toHaveCount(0);
});

test("a failed disconnect keeps the connection and can be tried again", async ({ page }) => {
  let attempts = 0;
  await page.route("**/api/integrations/linear/disconnect", (route) => {
    attempts++;
    return attempts === 1 ? route.fulfill({ status: 503 }) : route.fulfill({ status: 204 });
  });
  await page.route("**/api/integrations", (route) =>
    route.fulfill({
      json: [
        {
          id: "linear",
          name: "Linear",
          state: attempts < 2 ? "connected" : "disconnected",
          account: attempts < 2 ? "Sam" : undefined,
        },
      ],
    }),
  );
  await signedIn(page, "page=settings&section=connections");
  const panel = page.getByRole("region", { name: "Linear", exact: true });
  await panel.getByRole("button", { name: "Disconnect" }).click();
  await expect(page.getByText("Could not change the connection.", { exact: false })).toBeVisible();
  await panel.getByRole("button", { name: "Disconnect" }).click();
  await expect(panel.getByText("Disconnected", { exact: true })).toBeVisible();
});

test("j and k go through the Overview: its summary, the risk, the diagram and each ask", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, PR7);
  const active = page.locator("[data-review-block-active]");
  await expect(page.getByRole("region", { name: "Risk" })).toBeVisible();
  await page.keyboard.press("j");
  await expect(active).toContainText("A paired phone can now reach the daemon");
  await page.keyboard.press("j");
  await expect(active).toHaveAttribute("aria-label", "Risk");
  await page.keyboard.press("j");
  await expect(active).toHaveAttribute("data-tile", "dg_shape");
  await page.keyboard.press("j");
  await expect(active).toContainText("Review on the phone");
  await page.keyboard.press("j");
  await expect(active).toContainText("An encrypted relay run by baum");
  await page.keyboard.press("k");
  await page.keyboard.press("k");
  await expect(active).toHaveAttribute("data-tile", "dg_shape");
  // The keys stay on the Overview: Shift+J is what leaves it.
  await expect(page).not.toHaveURL(/pane=/);
});

test("j and k step through a section's files, and read through one taller than the pane", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 700 });
  // Without smooth scrolling, each key's scroll is done when it is read.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await open(page, `${PR7}&pane=section&section=sec_allowlist&section_view=code`);
  const file = page.locator('[data-review-block]:has(article[aria-label$="remote.go diff"])');
  await expect(file).toBeVisible();
  const top = () => page.evaluate(() => document.querySelector(".local-main")!.scrollTop);
  await page.keyboard.press("j");
  await expect(file).toHaveAttribute("data-review-block-active", "");
  // The file runs past the pane: j reads on down it, and k back up.
  const before = await top();
  await page.keyboard.press("j");
  await expect.poll(top).toBeGreaterThan(before);
  await expect(file).toHaveAttribute("data-review-block-active", "");
  const further = await top();
  await page.keyboard.press("k");
  await expect.poll(top).toBeLessThan(further);
  // On to its end, where j, on the section's last file, stops.
  // (Pressed while polled: the diff can still grow as its code is drawn.)
  await expect
    .poll(async () => {
      await page.keyboard.press("j");
      return file.evaluate((el) => el.getBoundingClientRect().bottom <= window.innerHeight + 1);
    })
    .toBe(true);
  await expect(file).toHaveAttribute("data-review-block-active", "");
});

test("shows the pull request description on demand from the header button or d", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 600 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  const assetUrl =
    "https://github.com/user-attachments/assets/0f3b8c1e-5a4d-4e6f-9a7b-1c2d3e4f5a6b";
  const attachmentId = "att_0123456789abcdef0123456789abcdef";
  // 1x1 PNG served for the extracted PR description attachment.
  const png = Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
    "base64",
  );
  await page.route(`**/api/attachments/${attachmentId}*`, (route) =>
    route.fulfill({ contentType: "image/png", body: png }),
  );
  const longBody = [
    "## Why",
    "",
    "Reviewers sometimes want the **author's original description**.",
    "",
    `![pairing-light](${assetUrl})`,
    "",
    ...Array.from(
      { length: 24 },
      (_, i) => `- Detail item ${i + 1}: enough content to make the description scroll smoothly.`,
    ),
  ].join("\n");
  let reads = 0;
  await page.route("**/api/prs/description?*", (route) => {
    reads++;
    return route.fulfill({
      json: {
        body: longBody,
        url: "https://github.com/acme/demo/pull/7",
      },
    });
  });
  await open(page, PR7, {
    document: {
      ...REVIEW_1303,
      index: {
        ...REVIEW_1303.index,
        attachments: [
          {
            id: attachmentId,
            position: 1,
            source_url: assetUrl,
            content_type: "image/png",
            width: 320,
            height: 240,
            alt: "pairing-light",
          },
        ],
      },
    },
  });
  const trigger = page.getByRole("button", { name: "PR description" });
  await expect(trigger).toBeVisible();
  // The description is not shown inline by default.
  await expect(page.getByText("author's original description")).toHaveCount(0);
  const beforeOpen = reads;

  await trigger.click();
  const dialog = page.getByRole("dialog", { name: "Description of #7" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("heading", { name: "Why" })).toBeVisible();
  await expect(dialog.getByText("author's original description")).toBeVisible();
  const img = dialog.getByRole("img", { name: "pairing-light" });
  await expect(img).toBeVisible();
  await expect
    .poll(() => img.evaluate((el) => (el as HTMLImageElement).naturalWidth))
    .toBeGreaterThan(0);
  await expect(dialog.getByRole("link", { name: /View on GitHub/ })).toHaveAttribute(
    "href",
    "https://github.com/acme/demo/pull/7",
  );
  expect(reads).toBeGreaterThan(beforeOpen);

  // Close is not focused on open; the scrollable body takes focus so j/k scroll it.
  const closeButton = dialog.getByRole("button", { name: "Close" });
  const scroller = dialog.getByRole("document");
  await expect(closeButton).not.toBeFocused();
  await expect(scroller).toBeFocused();
  const scrollTop = () => scroller.evaluate((el) => el.scrollTop);
  expect(await scrollTop()).toBe(0);
  await page.keyboard.press("j");
  await expect.poll(scrollTop).toBeGreaterThan(0);
  const afterDown = await scrollTop();
  await page.keyboard.press("k");
  await expect.poll(scrollTop).toBeLessThan(afterDown);

  // Escape closes it and returns focus to the button.
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(trigger).toBeFocused();

  // Pressing d opens it from anywhere on the review page, and clicking the backdrop closes it.
  await page.keyboard.press("d");
  await expect(dialog).toBeVisible();
  await expect(closeButton).not.toBeFocused();
  await page.mouse.click(10, 10);
  await expect(dialog).toHaveCount(0);

  // Narrow viewport keeps no horizontal overflow.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(trigger).toBeVisible();
  expect(await overflows(page)).toBe(false);
});

test("a right click comments on what is under it, on the most precise code", async ({ page }) => {
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const composer = page.locator(".review-thread-compose .review-comment-box");
  const commentFromMenu = async () => {
    await page.getByRole("menuitem", { name: /^Comment/ }).click();
    await expect(composer).toBeVisible();
  };
  const cancel = () => composer.getByRole("button", { name: /^Cancel/ }).click();
  // As a person does: on what is in sight. A menu closes on a scroll, and
  // the one Playwright makes to reach the element lands after the click.
  const rightClick = async (target: Locator) => {
    await target.scrollIntoViewIfNeeded();
    await page.evaluate(
      () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
    );
    await target.click({ button: "right" });
  };

  // A risk: the risk's, on the lines it cites.
  await open(page, `${PR7}&pane=section&section=sec_allowlist`);
  await rightClick(page.locator("[data-comment-risk='rsk_always_allow']").first());
  await commentFromMenu();
  await expect(composer.locator(".review-comment-title")).toContainText("A phone can answer");
  await expect(composer.locator(".review-comment-where")).toHaveText("remote.go:64");
  await cancel();

  // Add as comment on a risk the Overview lists: the risk's, written with
  // its text, ready to edit.
  await open(page, PR7);
  const check = page.locator("[aria-label='Check these'] li[data-check='risk']").first();
  const title = (await check.getAttribute("data-comment-title")) ?? "";
  const card = page.locator("[aria-label='Risk']").first();
  if (SHOTS) {
    mkdirSync(SHOTS, { recursive: true });
    await check.scrollIntoViewIfNeeded();
    await check.hover();
    await card.screenshot({ path: join(SHOTS, "add-as-comment-row.png"), animations: "disabled" });
    await check.getByRole("button", { name: /^Actions for/ }).click();
    await expect(page.getByRole("menuitem", { name: "Add as comment" })).toBeVisible();
    await page.screenshot({ path: join(SHOTS, "add-as-comment-menu.png"), animations: "disabled" });
    await page.keyboard.press("Escape");
  }
  await rightClick(check);
  await page.getByRole("menuitem", { name: "Add as comment" }).click();
  await expect(composer).toBeVisible();
  if (SHOTS)
    await page.screenshot({ path: join(SHOTS, "add-as-comment-box.png"), animations: "disabled" });
  await expect(composer.locator(".review-comment-title")).toContainText(title);
  const box = composer.locator("textarea");
  await expect(box).toBeFocused();
  expect((await box.inputValue()).startsWith(title)).toBe(true);
  await cancel();

  // A line of a diff: that line, on what is being read.
  await open(page, `${PR7}&pane=tile&tile=code&tile_item=oss%2Finternal%2Fuiserver%2Fremote.go`);
  const row = page.locator("#review-view-file tr.bg-status-positive-bg[data-new-line]").first();
  const line = await row.getAttribute("data-new-line");
  await rightClick(row.locator("td").last());
  await commentFromMenu();
  await expect(composer.locator(".review-comment-title")).toContainText(
    "oss/internal/uiserver/remote.go",
  );
  await expect(composer.locator(".review-comment-where")).toHaveText(`remote.go:${line}`);
  await cancel();

  // The summary: the pull request as a whole, with no line.
  await open(page, PR7);
  await rightClick(page.locator("main [data-review-block] p").first());
  await commentFromMenu();
  await expect(composer.locator(".review-comment-title")).toHaveText("The pull request");
  await expect(composer.locator(".review-comment-where")).toHaveCount(0);
  expect(errors).toEqual([]);
});

// bundle/testdata/video/clip.webm, which the browser container does not hold.
const CLIP =
  "GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQJChYECGFOAZwEAAAAAAAH9EU2bdLpNu4tTq4QVSalmU6yBoU27i1OrhBZUrmtTrIHYTbuMU6uEElTDZ1OsggEeTbuMU6uEHFO7a1OsggHn7AEAAAAAAABZAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmsirXsYMPQkBNgI1MYXZmNjAuMTYuMTAwV0GNTGF2ZjYwLjE2LjEwMESJiEBEAAAAAAAAFlSua8GuAQAAAAAAADjXgQFzxYg6n6RS+d5hBJyBACK1nIN1bmSIgQCGhVZfVlA4g4EBI+ODhAJiWgDgibCBKLqBGJqBAhJUw2f8c3OgY8CAZ8iaRaOHRU5DT0RFUkSHjUxhdmY2MC4xNi4xMDBzc9ZjwItjxYg6n6RS+d5hBGfIoUWjh0VOQ09ERVJEh5RMYXZjNjAuMzEuMTAyIGxpYnZweGfIoUWjiERVUkFUSU9ORIeTMDA6MDA6MDAuMDQwMDAwMDAwAB9DtnXD54EAo76BAACA8AIAnQEqKAAYAABHCIWFiIWEiAICAnWqA/gCB5GrnQoA/v9NEv/8WFfxYV/FhX/xYV/8/M7txfzmABxTu2uRu4+zgQC3iveBAfGCAZ/wgQM=";

test("Files changed shows a changed image before and after and plays an added video", async ({
  page,
}) => {
  const errors = watchErrors(page);
  const file = (path: string) => readFileSync(new URL(`../../${path}`, import.meta.url));
  const bodies: Record<string, { contentType: string; body: Buffer }> = {
    "before:docs/logo.png": { contentType: "image/png", body: file("desktop/icons/tray/idle.png") },
    "after:docs/logo.png": { contentType: "image/png", body: file("desktop/icons/icon.png") },
    "after:docs/demo.webm": { contentType: "video/webm", body: Buffer.from(CLIP, "base64") },
  };
  await page.route(/\/api\/media\?/, (route) => {
    const query = new URL(route.request().url()).searchParams;
    const found = bodies[`${query.get("side")}:${query.get("path")}`];
    return route.fulfill(found ?? { status: 404 });
  });
  await page.route(/\/api\/patch\?/, (route) => route.fulfill({ json: { patch: null } }));
  const binary = (id: string, path: string, change: "added" | "modified") => ({
    id,
    path,
    new_range: [0, 0] as [number, number],
    additions: 0,
    deletions: 0,
    change,
    role: "docs" as const,
  });
  const document = {
    ...REVIEW_1303,
    index: {
      ...REVIEW_1303.index,
      hunks: [
        ...REVIEW_1303.index.hunks,
        binary("h_00000000a001", "docs/logo.png", "modified"),
        binary("h_00000000a002", "docs/demo.webm", "added"),
      ],
    },
  };
  const at = (path: string) => `${PR7}&pane=tile&tile=code&tile_item=${encodeURIComponent(path)}`;
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, at("docs/logo.png"), { document });
  const opened = page.locator("#review-view-file");
  await expect(opened.getByText("Before · 64 × 64")).toBeVisible();
  await expect(opened.getByText("After · 512 × 512")).toBeVisible();
  await expect(opened.getByRole("button", { name: "View whole file" })).toHaveCount(0);
  if (SHOTS) await page.screenshot({ path: join(SHOTS, "media-image.png") });
  await opened.getByRole("button", { name: "View full size: After: docs/logo.png" }).click();
  await expect(page.getByRole("dialog", { name: "After: docs/logo.png" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);

  await page.getByRole("button", { name: /^demo\.webm/ }).click();
  const video = opened.locator("video");
  await expect(video).toHaveCount(1);
  await expect(opened.getByText(/^Added · \d+ × \d+$/)).toBeVisible();
  if (SHOTS) await page.screenshot({ path: join(SHOTS, "media-video.png") });
  expect(errors).toEqual([]);
});
