import { mkdir } from "node:fs/promises";
import { expect, test, type Page } from "@playwright/test";
import { BUSY, mockBusyFeature } from "./busy-feature";
import { featureAction, mockFeatureDirectory, pickFromColumn } from "./feature-directory";
import { launchURL } from "./inbox-helpers";
import { expectPanesScrollAlone } from "./pane-scroll";

// The Features page over a large repository's directory: 320 features by 24
// people, served by a mock of the directory's reads in place of the fixture's.

async function openFeatures(page: Page, route = "?page=features") {
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  await page.goto(new URL(route, page.url()).toString());
  await expect(page.locator(".features-main [data-row-id]").first()).toBeVisible();
}

/** How long `act` takes until `done` holds, in milliseconds. */
async function timed(act: () => Promise<unknown>, done: () => Promise<unknown>) {
  const start = Date.now();
  await act();
  await done();
  return Date.now() - start;
}

test("hundreds of features stay quick to page, filter, search and walk with the keys", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await mockFeatureDirectory(page);
  await openFeatures(page, "?page=features&view=all");
  const main = page.locator(".features-main");
  const rows = main.locator("[data-row-id]");
  const heading = page.locator(".features-heading");
  await expect(heading).toContainText("Showing 30 of 320");
  await expect(rows).toHaveCount(30);
  const timings: Record<string, number> = {};

  // Paging: 30 more at a time up to 300 rows.
  let paging = 0;
  for (let shown = 60; shown <= 300; shown += 30) {
    paging += await timed(
      () => page.getByRole("button", { name: "Show 30 more" }).click(),
      () => expect(rows).toHaveCount(shown),
    );
  }
  timings["show 30 more (mean of 9, to 300 rows)"] = Math.round(paging / 9);
  await expect(heading).toContainText("Showing 300 of 320");

  // Only the list scrolls.
  await expectPanesScrollAlone(page, ".features-main");
  timings["scroll 300 rows to the end"] = await timed(
    () => main.evaluate((element) => element.scrollTo(0, element.scrollHeight)),
    () => expect(rows.last()).toBeInViewport(),
  );

  // The keys, over 300 rows.
  await main.evaluate((element) => element.scrollTo(0, 0));
  // Each press until the next frame is drawn, measured in the page, so the
  // driver's round trips are left out.
  const perPress = await page.evaluate(async () => {
    const frame = () => new Promise((resolve) => requestAnimationFrame(() => setTimeout(resolve)));
    const start = performance.now();
    for (let step = 0; step < 100; step++) {
      document.dispatchEvent(new KeyboardEvent("keydown", { key: "j", bubbles: true }));
      await frame();
    }
    return (performance.now() - start) / 100;
  });
  timings["j, per press over 300 rows"] = Math.round(perPress);
  const focused = await main.locator("[data-focused]").getAttribute("data-row-id");
  expect(await rows.nth(99).getAttribute("data-row-id")).toBe(focused);
  await expect(main.locator("[data-focused]")).toBeInViewport();

  // A person, found by name among 24.
  const nav = page.getByRole("navigation", { name: "Views and people" });
  timings["filter by a person"] = await timed(
    () => pickFromColumn(page, "Add person", "Grace Hopper 2"),
    () => expect(heading).not.toContainText("of 320"),
  );
  await expect(page).toHaveURL(/person=person1%40example.com/);

  // Search.
  timings["search"] = await timed(
    () => page.getByRole("searchbox", { name: "Search changes" }).fill("billing"),
    () => expect(rows.first()).toContainText("billing"),
  );

  // Views with [ and ].
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  timings["] to the next view"] = await timed(
    () => page.keyboard.press("]"),
    () =>
      expect(nav.getByRole("button", { name: /^In progress/ })).toHaveAttribute(
        "aria-current",
        "page",
      ),
  );

  console.log(`feature directory timings (ms): ${JSON.stringify(timings)}`);
  test.info().annotations.push({ type: "timings", description: JSON.stringify(timings) });
  for (const [what, ms] of Object.entries(timings))
    expect(ms, `${what} took ${ms} ms`).toBeLessThan(2000);
});

test("a row's title comes first, the columns lined up, and a new person's rows start at the top", async ({
  page,
}) => {
  await mockFeatureDirectory(page);
  await openFeatures(page, "?page=features&view=all");
  const main = page.locator(".features-main");
  const rows = main.locator("[data-row-id]");
  for (const width of [760, 900, 1000, 1280, 1440]) {
    await page.setViewportSize({ width, height: 800 });
    // Nothing spills sideways.
    expect(await main.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
    const all = await rows.evaluateAll((list) =>
      list.map((row) => {
        const box = row.getBoundingClientRect();
        const cells = [...row.children].map((cell) => cell.getBoundingClientRect().width);
        const menu = row.querySelector(".features-actions button")!.getBoundingClientRect();
        return {
          status: row.querySelector(".features-status")!.getBoundingClientRect().left,
          titleWidest: cells[0]! >= Math.max(...cells),
          menuInside: menu.left >= box.left && menu.right <= box.right,
          line: row.firstElementChild!.querySelector("p")?.textContent ?? "",
        };
      }),
    );
    // The statuses line up, the title is the widest cell and ⋯ is in the row.
    expect(new Set(all.map((row) => Math.round(row.status))).size).toBe(1);
    expect(all.every((row) => row.titleWidest && row.menuInside)).toBe(true);
    // The line under the title counts the key decisions and names the top one.
    expect(all.some((row) => /^\d+ key · Keep /.test(row.line))).toBe(true);
  }
  // Another person's rows start at the top of the list.
  await page.setViewportSize({ width: 1280, height: 800 });
  await main.evaluate((element) => element.scrollBy(0, 400));
  await pickFromColumn(page, "Add person", "Grace Hopper 2");
  await expect(page).toHaveURL(/person=/);
  await expect(main.locator(".features-stale")).toHaveCount(0);
  await expect.poll(() => main.evaluate((element) => element.scrollTop)).toBe(0);
});

test("the left column lists a few, and keeps what is added to it", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await mockFeatureDirectory(page);
  const nav = page.getByRole("navigation", { name: "Views and people" });
  const item = (name: string) => nav.getByRole("button", { name, exact: false }).first();
  const more = (name: string) => nav.getByRole("button", { name: `Actions for ${name}` });
  const person = "Barbara Liskov 5";
  const remove = async (name: string) => {
    if ((await more(name).count()) === 0) return;
    await more(name).click();
    await page.getByRole("menuitem", { name: "Remove from the column" }).click();
    await expect(more(name)).toHaveCount(0);
  };
  /** What the daemon has kept of the column, once the last save is in. */
  const kept = () =>
    page.evaluate(async () => {
      const read = await fetch("api/ui-state/filters", { cache: "no-store" });
      return JSON.stringify((await read.json()).value?.features ?? {});
    });
  await openFeatures(page, "?page=features&view=all");
  // The user is listed from the start, the other 23 people are not.
  await expect(more("Ada Lovelace 1")).toHaveCount(1);
  // Another test may have added them.
  for (const name of ["Abandoned", person]) await remove(name);

  // The keys add a person, found by name among 24, who is then shown.
  const addPerson = nav.locator("summary").filter({ hasText: "Add person" });
  await addPerson.focus();
  await page.keyboard.press("Enter");
  const find = nav.getByRole("combobox", { name: "Add person" });
  await expect(find).toBeFocused();
  // Escape closes the menu and goes no further.
  await page.keyboard.press("Escape");
  await expect(find).toHaveCount(0);
  await expect(addPerson).toBeFocused();
  await page.keyboard.press("Enter");
  await page.keyboard.type("person4");
  await expect(nav.getByRole("option")).toHaveText([/Barbara Liskov 5/]);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/person=person4%40example.com/);
  await expect(item(person)).toBeFocused();
  await pickFromColumn(page, "Add view", "Abandoned");
  await expect(page).toHaveURL(/view=abandoned/);
  await expect.poll(kept).toContain("person4@example.com");
  await expect.poll(kept).toContain("abandoned");

  // Both are there after a reload, whatever the address shows.
  await openFeatures(page, "?page=features&view=all");
  await expect(more(person)).toBeVisible();
  // A right click removes them; the one shown goes back to All.
  await item("Abandoned").click();
  await expect(page).toHaveURL(/view=abandoned/);
  await item("Abandoned").click({ button: "right" });
  await page.getByRole("menuitem", { name: "Remove from the column" }).click();
  await expect(page).toHaveURL(/view=all/);
  await remove(person);
  await expect.poll(kept).not.toMatch(/abandoned|person4/);
  await page.reload();
  await expect(item("All")).toBeVisible();
  await expect(more("In progress")).toHaveCount(1);
  await expect(more("Abandoned")).toHaveCount(0);
  await expect(more(person)).toHaveCount(0);

  // The long menu stays on the screen, in a low and in a narrow window.
  for (const size of [
    { width: 1280, height: 800 },
    { width: 1280, height: 560 },
    { width: 420, height: 800 },
  ]) {
    await page.setViewportSize(size);
    await addPerson.click();
    const panel = (await nav.locator(".filter-menu-panel").boundingBox())!;
    expect(panel.x).toBeGreaterThanOrEqual(0);
    expect(panel.x + panel.width).toBeLessThanOrEqual(size.width);
    expect(panel.height).toBeGreaterThan(200);
    expect(panel.y + panel.height).toBeLessThanOrEqual(size.height);
    await page.keyboard.press("Escape");
  }
});

test("a narrow window scrolls the column to what is shown and what has the focus", async ({
  page,
}) => {
  await page.setViewportSize({ width: 420, height: 800 });
  await mockFeatureDirectory(page);
  await openFeatures(page, "?page=features&view=abandoned&person=person4%40example.com");
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await expect(nav.locator('[data-item="abandoned"]')).toBeInViewport({ ratio: 1 });
  await expect(nav.locator('[data-item="person4@example.com"]')).toBeInViewport({ ratio: 1 });
  /** The room left on each side of an element in the row that scrolls it. */
  const room = (element: Element) => {
    const row = element.closest(".features-nav-group")!.getBoundingClientRect();
    const box = element.getBoundingClientRect();
    return Math.min(box.left - row.left, row.right - box.right);
  };
  for (const label of ["Add view", "Add person"]) {
    const add = nav.locator("summary").filter({ hasText: label });
    await add.evaluate((element) => {
      element.closest(".features-nav-group")!.scrollLeft = 0;
    });
    for (let press = 0; press < 40; press++) {
      await page.keyboard.press("Tab");
      if (await add.evaluate((element) => element === document.activeElement)) break;
    }
    await expect(add).toBeFocused();
    // Its focus ring fits beside it too.
    expect(await add.evaluate(room)).toBeGreaterThanOrEqual(3);
  }
});

test("back from a feature's page, the directory is as it was", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await mockFeatureDirectory(page);
  await openFeatures(page, "?page=features&view=all&sort=title");
  const main = page.locator(".features-main");
  const rows = main.locator("[data-row-id]");
  await page.getByRole("button", { name: "Show 30 more" }).click();
  await expect(rows).toHaveCount(60);
  // Row 40 in sight, well down the list.
  const row = rows.nth(40);
  await row.evaluate((element) => element.scrollIntoView({ block: "center" }));
  const scrolled = await main.evaluate((element) => element.scrollTop);
  expect(scrolled).toBeGreaterThan(0);
  const name = await row.locator("[data-row-link]").innerText();
  await row.locator("[data-row-link]").click();
  await expect(page.locator(".feature-page")).toBeVisible();
  await expect(page).toHaveURL(/feature=/);
  await page.keyboard.press("Escape");
  await expect(page.locator(".feature-page")).toHaveCount(0);
  await expect(page).toHaveURL(/view=all&sort=title/);
  await expect(rows).toHaveCount(60);
  expect(await main.evaluate((element) => element.scrollTop)).toBe(scrolled);
  await expect(main.locator("[data-focused] [data-row-link]")).toHaveText(name);
  await expect(main.locator("[data-focused] [data-row-link]")).toBeFocused();
  // Back went back: the browser's Back now leaves the directory, not reopens the feature.
  await page.goBack();
  await expect(page).not.toHaveURL(/feature=/);
});

// Addresses keep the names they had before features were called changes.
for (const name of ["features", "timeline"])
  test(`old ?page=${name} links open the Changes page, a change and Map history`, async ({
    page,
  }) => {
    await page.goto(await launchURL());
    await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
    const open = (rest: string) =>
      page.goto(new URL(`?page=${name}${rest}`, page.url()).toString());

    await open("&view=changed_week");
    await expect(page.getByRole("heading", { name: "Changes", exact: true })).toBeVisible();
    const nav = page.getByRole("navigation", { name: "Views and people" });
    await expect(nav.locator("[aria-current=page]")).toContainText("Active this week");

    await open("&feature=feature-local");
    await expect(
      page.locator(".feature-page").getByRole("heading", { name: "Local decision log" }),
    ).toBeVisible();

    await open("&map=changes");
    await expect(page.getByRole("heading", { name: "Map history", exact: true })).toBeVisible();
  });

// Pictures and a walkthrough for a pull request, taken only on request:
// FEATURES_EVIDENCE=1. They land in oss/app/screenshots, which git ignores.
const evidence = !!process.env.FEATURES_EVIDENCE;

test("pictures of the Changes page", async ({ page }) => {
  test.skip(!evidence, "pictures are taken on request");
  test.slow();
  await mkdir("screenshots", { recursive: true });
  await mockFeatureDirectory(page);
  const pages = [
    { name: "list", route: "?page=features" },
    { name: "cards", route: "?page=features&layout=cards" },
    { name: "key-decisions", route: "?page=features&tab=all" },
  ];
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1440, 760]) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await page.setViewportSize({ width, height: 900 });
      for (const { name, route } of pages) {
        await page.goto(await launchURL());
        await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeAttached();
        await page.goto(new URL(route, page.url()).toString());
        await page.waitForLoadState("networkidle");
        await page.screenshot({
          path: `screenshots/features-${name}-${scheme}-${width}.png`,
          animations: "disabled",
        });
      }
    }
});

test("a walkthrough of the Changes page", async ({ browser }) => {
  test.skip(!evidence, "the walkthrough is recorded on request");
  test.slow();
  const size = { width: 1280, height: 800 };
  const context = await browser.newContext({
    viewport: size,
    recordVideo: { dir: "screenshots/video", size },
  });
  const page = await context.newPage();
  await mockFeatureDirectory(page);
  await page.goto(await launchURL());
  await page.getByRole("link", { name: "Changes", exact: true }).click();
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await expect(page.locator(".features-main [data-row-id]").first()).toBeVisible();
  const pause = () => page.waitForTimeout(900);
  await pause();
  await nav.getByRole("button", { name: /^Active this week/ }).click();
  await pause();
  await nav.getByRole("button", { name: /^All/ }).click();
  await pause();
  await pickFromColumn(page, "Add person", "Grace Hopper 2");
  await pause();
  await page
    .getByRole("searchbox", { name: "Search changes" })
    .pressSequentially("sync", { delay: 80 });
  await pause();
  await page.getByRole("group", { name: "Show as" }).getByRole("button", { name: "Cards" }).click();
  await pause();
  await page.keyboard.press("Control+k");
  await page.keyboard.type("Offline export 2", { delay: 60 });
  await pause();
  await page.keyboard.press("Enter");
  await expect(page.locator(".feature-page")).toBeVisible();
  await page.waitForTimeout(1500);
  const video = page.video();
  await context.close();
  console.log(`wrote ${await video?.path()}`);
});

// A feature's page, from the browser fixture's features.
async function openFeaturePage(page: Page, route: string) {
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeAttached();
  await page.goto(new URL(route, page.url()).toString());
  await expect(page.locator(".feature-page")).toBeVisible();
  await page.waitForLoadState("networkidle");
}

test("people rename a feature and edit its description from its page", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const { features } = await mockFeatureDirectory(page);
  const edits: unknown[] = [];
  page.on("request", (request) => {
    if (request.method() === "PATCH") edits.push(request.postDataJSON());
  });
  // A search the renamed title still matches, so its row stays listed.
  await openFeatures(page, "?page=features&view=all&q=review+4");
  const main = page.locator(".features-main");
  const row = main.locator('[data-row-id="mock-feature-3"] [data-row-link]');
  await expect(row).toHaveText(features[3]!.title);
  await row.click();
  const article = page.locator(".feature-page");
  await expect(article.getByRole("heading", { level: 1 })).toHaveText(features[3]!.title);

  await featureAction(page, "Rename…");
  const rename = page.getByRole("dialog", { name: "Rename change" });
  await expect(rename.getByLabel("Title")).toHaveValue(features[3]!.title);
  await rename.getByLabel("Title").fill("");
  await expect(rename.getByRole("button", { name: "Save" })).toBeDisabled();
  // The server's refusal is said in the dialog, which stays open.
  await rename.getByLabel("Title").fill("Refused title");
  await rename.getByRole("button", { name: "Save" }).click();
  await expect(rename.getByRole("alert")).toHaveText("The change is merged into another");
  await rename.getByLabel("Title").fill("Bulk review 4 in order");
  await rename.getByRole("button", { name: "Save" }).click();
  await expect(rename).toBeHidden();
  await expect(article.getByRole("heading", { level: 1 })).toHaveText("Bulk review 4 in order");

  await featureAction(page, "Edit description…");
  const describe = page.getByRole("dialog", { name: "Edit description" });
  await describe.getByLabel("Description").fill("Keeps a review's results in a stable order.");
  await describe.getByRole("button", { name: "Save" }).click();
  await expect(describe).toBeHidden();
  await expect(article).toContainText("Keeps a review's results in a stable order.");
  expect(edits).toEqual([
    { title: "Refused title" },
    { title: "Bulk review 4 in order" },
    { description: "Keeps a review's results in a stable order." },
  ]);

  // Back in the directory, the row has the new title.
  await page.keyboard.press("Escape");
  await expect(row).toHaveText("Bulk review 4 in order");
});

test("a feature's page shows its code and opens the features sharing it", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await openFeaturePage(page, "?page=features&view=all&feature=feature-local&feature_tab=code");
  const code = page.getByRole("region", { name: "Code" });
  const folders = code.getByRole("list", { name: "Folders" });
  await expect(folders.getByRole("listitem")).toHaveCount(2);
  await expect(folders).toContainText("internal/decisionlog/");
  await expect(folders).toContainText("3 files");
  await expect(folders).toContainText("50%");
  const related = code.getByRole("list", { name: "Related changes" });
  await expect(related).toContainText("17% shared");
  await code.getByText("4 files").click();
  await expect(code.getByRole("list", { name: "Files" }).getByRole("listitem")).toHaveCount(4);
  await related.getByRole("link", { name: "Markdown export" }).click();
  await expect(page).toHaveURL(/feature=feature-markdown/);
  await expect(page.getByRole("heading", { name: "Markdown export" })).toBeVisible();
  // The tab stayed with the feature it was opened on.
  const tab = (name: string) => page.locator(".feature-page").getByRole("tab", { name });
  await expect(tab("Overview")).toHaveAttribute("aria-selected", "true");
  await expect(page).not.toHaveURL(/feature_tab=/);
  await tab("Code").click();
  await expect(code.getByRole("link", { name: "Local decision log" })).toBeVisible();
  // Back returns to the feature it was opened from, on its tab.
  await page.goBack();
  await page.goBack();
  await expect(page.getByRole("heading", { name: "Local decision log" })).toBeVisible();
  await expect(tab("Code")).toHaveAttribute("aria-selected", "true");
});

test("a feature's tabs live in the address, through reload and Back", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await mockBusyFeature(page);
  await openFeaturePage(page, `?page=features&view=all&feature=${BUSY}`);
  const feature = page.locator(".feature-page");
  const tab = (name: string) => feature.getByRole("tab", { name, exact: true });
  const shown = (name: string) => expect(tab(name)).toHaveAttribute("aria-selected", "true");
  await shown("Overview");
  // The arrows move between the tabs; Tab leads on into the one shown.
  await tab("Overview").focus();
  await page.keyboard.press("ArrowRight");
  await shown("Decisions");
  await expect(tab("Decisions")).toBeFocused();
  await page.keyboard.press("ArrowRight");
  await shown("Pull requests");
  await expect(page).toHaveURL(/feature_tab=pulls/);
  await page.keyboard.press("Tab");
  await expect(
    feature.getByRole("tabpanel", { name: "Pull requests" }).getByRole("button").first(),
  ).toBeFocused();
  await page.reload();
  await shown("Pull requests");
  await page.goBack();
  await shown("Decisions");
  await page.goBack();
  await shown("Overview");
  await page.goForward();
  await shown("Decisions");
  // Back to the directory, past the tabs, which leaves the address.
  await page.keyboard.press("u");
  await expect(feature).toHaveCount(0);
  await expect(page).not.toHaveURL(/[?&]feature/);
  // A narrow window scrolls the tabs to the one the address names.
  await page.setViewportSize({ width: 420, height: 800 });
  await openFeaturePage(page, `?page=features&feature=${BUSY}&feature_tab=history`);
  // All of it but the pixel its rule shares with the strip's border.
  await expect(tab("History")).toBeInViewport({ ratio: 0.95 });
});

/** Goes once around the page with Tab, or with Shift+Tab, from where the
 *  focus is, and returns each stop: a number of its own and what it is. */
async function around(page: Page, key: "Tab" | "Shift+Tab") {
  const stops: { id: number; name: string; hidden: boolean }[] = [];
  for (let press = 0; press < 120; press++) {
    await page.keyboard.press(key);
    const stop = await page.evaluate(() => {
      const shared = window as unknown as { stops?: Element[] };
      const seen = (shared.stops ??= []);
      const element = document.activeElement!;
      if (!seen.includes(element)) seen.push(element);
      return {
        id: seen.indexOf(element),
        name: `${element.tagName} ${(element.getAttribute("aria-label") ?? element.textContent ?? "").slice(0, 40)}`,
        hidden: !!element.closest(".features-nav, .features-main"),
      };
    });
    if (stop.id === stops[0]?.id) return stops;
    stops.push(stop);
  }
  throw new Error(`${key} never came round: it stayed on ${stops.at(-1)?.name}`);
}

test("Tab goes around every tab of a feature opened over the directory", async ({ page }) => {
  test.slow();
  await page.setViewportSize({ width: 1280, height: 800 });
  await mockFeatureDirectory(page);
  await mockBusyFeature(page);
  const feature = page.locator(".feature-page");
  const tour = async (tab: string) => {
    await expect(feature.getByRole("tab", { name: tab, exact: true })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await expect(page.locator(".features-main [data-row-id]").first()).toBeAttached();
    const forwards = await around(page, "Tab");
    expect(forwards.filter((each) => each.hidden)).toEqual([]);
    const names = forwards.map((each) => each.name);
    expect(names).toContain(`BUTTON ${tab}`);
    expect(new Set(forwards.map((each) => each.id)).size).toBe(forwards.length);
    // Backwards from the first stop, where the last press landed.
    const backwards = await around(page, "Shift+Tab");
    expect(backwards.map((each) => each.id)).toEqual(forwards.map((each) => each.id).reverse());
    return names.join("\n");
  };
  // Each tab with something past its list, or past its closed files.
  for (const [value, tab, reached] of [
    ["overview", "Overview", "Show all 25"],
    ["decisions", "Decisions", "Name the computer"],
    ["pulls", "Pull requests", "#163"],
    ["code", "Code", "Local decision log"],
    ["history", "History", "Back to"],
  ] as const) {
    await openFeaturePage(page, `?page=features&view=all&feature=${BUSY}&feature_tab=${value}`);
    expect(await tour(tab)).toContain(reached);
  }

  // Opened from a row with the keys: the directory has no selected row while
  // the feature is open.
  await openFeatures(page, "?page=features&view=all");
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  await tour("Overview");
});

test("a feature's decisions are lines that read their detail when opened", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const { reads } = await mockBusyFeature(page);
  await openFeaturePage(page, `?page=features&view=all&feature=${BUSY}`);
  const feature = page.locator(".feature-page");
  const lines = feature.locator("[data-key-decision]");
  await expect(lines).toHaveCount(5);
  // One line each at this width.
  for (const height of await lines.evaluateAll((all) => all.map((each) => each.clientHeight)))
    expect(height).toBeLessThan(44);
  expect(reads).toEqual([]);
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  const first = feature.locator('[data-key-decision="busy-key-25"]');
  await expect(first).toContainText("Instead of");
  expect(reads).toEqual(["busy-key-25"]);
  await expect(page).toHaveURL(/open=busy-key-25/);
  // Escape closes the decision, then leaves the page.
  await page.keyboard.press("Escape");
  await expect(first).not.toContainText("Instead of");
  await expect(first.locator("[data-row-link]")).toBeFocused();
  await feature.getByRole("button", { name: "Show all 25" }).click();
  await expect(page).toHaveURL(/feature_tab=decisions/);
  await expect(lines).toHaveCount(40);
  await expect(feature.getByRole("heading", { name: "15 other decisions" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(feature).toHaveCount(0);
});

test("a link to a decision opens the tab that lists it, with it in sight", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await mockBusyFeature(page);
  for (const [id, tab] of [
    ["busy-key-24", "Overview"],
    ["busy-key-2", "Decisions"],
    ["busy-other-9", "Decisions"],
  ] as const) {
    await openFeaturePage(page, `?page=features&feature=${BUSY}&open=${id}`);
    await expect(page.getByRole("tab", { name: tab, exact: true })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    const row = page.locator(`[data-key-decision="${id}"]`);
    await expect(row.locator("[data-row-link]")).toHaveAttribute("aria-expanded", "true");
    await expect(row.locator("[data-row-link]")).toBeInViewport();
    await expect(row).toContainText("Instead of");
  }
});

test("a pull request's title opens it, and the rest of its row its decisions", async ({ page }) => {
  await mockBusyFeature(page);
  for (const width of [1280, 420]) {
    await page.setViewportSize({ width, height: 800 });
    await openFeaturePage(page, `?page=features&feature=${BUSY}&feature_tab=pulls`);
    const group = page.locator("[data-feature-group]").first();
    const title = group.getByRole("link", { name: /^#240/ });
    const disclosure = group.getByRole("button", { name: /#240/ });
    await expect(title).toHaveAttribute("href", /240/);
    await expect(page.getByText("Open pull request #")).toHaveCount(0);
    // A click beside the title, and Enter on the row's own control.
    const box = (await disclosure.boundingBox())!;
    await page.mouse.click(box.x + box.width - 6, box.y + box.height / 2);
    await expect(disclosure).toHaveAttribute("aria-expanded", "true");
    await disclosure.press("Enter");
    await expect(disclosure).toHaveAttribute("aria-expanded", "false");
    await page.keyboard.press("Tab");
    await expect(title).toBeFocused();
    await title.click();
    await expect(page).not.toHaveURL(/page=features/);
    await page.goBack();
    await expect(page).toHaveURL(/feature_tab=pulls/);
  }
});

test("a merged feature with a started Linear issue stays in progress, links its issues and is found by their keys", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await openFeaturePage(page, "?page=features&view=in_progress&feature=feature-linear");
  // The issues its pull requests are for, with their state; those only
  // mentioned in a description behind "N more".
  const issues = page.getByRole("list", { name: "Linear issues" });
  await expect(issues.getByRole("link")).toHaveCount(2);
  await expect(
    issues.getByRole("link", { name: "DEMO-52 Feature status from Linear" }),
  ).toHaveAttribute("href", "https://linear.app/acme/issue/DEMO-52");
  await expect(issues.getByRole("listitem").first()).toContainText("In Progress");
  const mentioned = page.getByRole("list", { name: "Mentioned Linear issues" });
  await expect(mentioned).toBeHidden();
  await page.getByText("3 more mentioned").click();
  await expect(mentioned.getByRole("link")).toHaveCount(3);
  await expect(page.locator(".feature-page header")).toContainText("In progress");
  // In progress, not shipped recently, though its pull request merged.
  await page.getByRole("link", { name: /^Back to/ }).click();
  const main = page.locator(".features-main");
  await expect(main.getByRole("link", { name: "Linear issue links" })).toBeVisible();
  await pickFromColumn(page, "Add view", "Shipped recently");
  await expect(main.getByRole("link", { name: "Markdown export" })).toBeVisible();
  await expect(main.getByRole("link", { name: "Linear issue links" })).toHaveCount(0);
  // Go to finds it by an issue key, a planned one too.
  await page.keyboard.press("Control+k");
  await page.getByRole("combobox", { name: "Go to" }).fill("demo-53");
  const places = page.getByRole("listbox", { name: "Places" }).getByRole("option");
  await expect(places).toHaveCount(1);
  await expect(places).toContainText("Linear issue links");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "Linear issue links" })).toBeVisible();
});

test("pictures of a feature's page", async ({ page }) => {
  test.skip(!evidence, "pictures are taken on request");
  test.slow();
  await mkdir("screenshots", { recursive: true });
  for (const scheme of ["light", "dark"] as const)
    for (const width of [1440, 760]) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await page.setViewportSize({ width, height: 1300 });
      const shot = (name: string) =>
        page.screenshot({
          path: `screenshots/feature-page-${name}-${scheme}-${width}.png`,
          animations: "disabled",
        });
      // Each tab.
      for (const tab of ["overview", "decisions", "pulls", "code", "history"]) {
        await openFeaturePage(
          page,
          `?page=features&view=all&feature=feature-local&feature_tab=${tab}`,
        );
        await shot(tab);
      }
      // A key decision's prompt shown in place.
      await openFeaturePage(page, "?page=features&feature=feature-local&open=dec-local");
      await page.getByRole("button", { name: "Show prompt" }).first().click();
      await expect(page.locator(".feature-page")).toContainText("Serve the Timeline from");
      await shot("prompt");
      // A feature with Linear issues.
      await openFeaturePage(page, "?page=features&feature=feature-linear");
      await expect(page.getByRole("list", { name: "Linear issues" })).toBeVisible();
      await shot("linear-issues");
      // A feature merged into another.
      await openFeaturePage(page, "?page=features&feature=feature-search-early");
      await expect(page.locator(".feature-page")).toContainText("merged into another");
      await shot("merged");
    }
});

test("a walkthrough of a feature's page", async ({ browser }) => {
  test.skip(!evidence, "the walkthrough is recorded on request");
  test.slow();
  const size = { width: 1280, height: 800 };
  const context = await browser.newContext({
    viewport: size,
    recordVideo: { dir: "screenshots/video", size },
  });
  const page = await context.newPage();
  await page.goto(await launchURL());
  await page.getByRole("link", { name: "Changes", exact: true }).click();
  const main = page.locator(".features-main");
  await page
    .getByRole("navigation", { name: "Views and people" })
    .getByRole("button", { name: /^All/ })
    .click();
  await expect(main.locator("[data-row-id]").first()).toBeVisible();
  const pause = (ms = 900) => page.waitForTimeout(ms);
  await pause();
  await main.getByRole("link", { name: "Local decision log" }).click();
  const feature = page.locator(".feature-page");
  await expect(feature).toBeVisible();
  await pause(1500);
  const card = feature.locator('[data-key-decision="dec-local"]');
  await card.locator("[data-row-link]").click();
  await pause();
  await card.getByRole("button", { name: "Show prompt" }).click();
  await pause(1500);
  await card.getByRole("button", { name: /Open session at turn/ }).click();
  await expect(card.getByRole("region", { name: "Transcript" })).toBeVisible();
  await pause(2000);
  await feature.getByRole("tab", { name: "Code" }).click();
  const code = feature.getByRole("region", { name: "Code" });
  await pause(1500);
  await code.getByText("4 files").click();
  await pause(1500);
  await code.getByRole("link", { name: "Markdown export" }).click();
  await expect(page.getByRole("heading", { name: "Markdown export" })).toBeVisible();
  await pause(2000);
  await page.goBack();
  await expect(page.getByRole("heading", { name: "Local decision log" })).toBeVisible();
  await pause(1000);
  await feature.getByRole("link", { name: "Back to All" }).click();
  await expect(feature).toHaveCount(0);
  await expect(main.getByRole("link", { name: "Local decision log" })).toBeVisible();
  await pause(1500);
  const video = page.video();
  await context.close();
  console.log(`wrote ${await video?.path()}`);
});
