import { mkdir } from "node:fs/promises";
import { expect, test, type Locator, type Page, type Route } from "@playwright/test";
import { mockFeatureDirectory, openRecord } from "./feature-directory";
import { launchURL } from "./inbox-helpers";

// The Features page's area tree when areas sit in other areas: one
// repository whose map is three levels deep (Workspace > Search > Export),
// served by a mock of the areas' reads and edits in place of the fixture
// daemon's.

type Area = {
  id: string;
  name: string;
  description: string;
  paths: string[];
  state: string;
  pinned: string[];
  parent_id: string;
  topics: string[];
  weight: number;
};
type Change = {
  id: string;
  at: string;
  kind: string;
  actor: string;
  login?: string;
  area_id?: string;
  reason: string;
  detail: Record<string, unknown>;
  responses?: Change[];
};

/** acme/demo with 42 features, six of each topic: Workspace (sync) holds
 *  Search (search), which holds Export (export); Reviews and Billing sit at
 *  the top; onboarding and settings are in no area. */
async function mockTree(page: Page, count = 42) {
  await page.route("**/api/timeline/repositories", (route) =>
    route.fulfill({
      json: {
        decisions_enabled: true,
        repositories: [{ repository: "acme/demo" }],
        turned_off: [],
      },
    }),
  );
  const { features, listed } = await mockFeatureDirectory(page, count, 6);
  const topicOf = (title: string) => title.split(" ")[1]!;
  let next = 0;
  const area = (
    name: string,
    parent_id: string,
    topics: string[],
    weight: number,
    paths = [`app/${name.toLowerCase()}`],
  ): Area => ({
    id: `area-${++next}`,
    name,
    description: `${name} of the product`,
    paths,
    state: "active",
    pinned: [],
    parent_id,
    topics,
    weight,
  });
  const areas: Area[] = [
    area("Workspace", "", ["sync"], 30),
    area("Search", "area-1", ["search"], 20),
    area("Export", "area-2", ["export"], 10),
    area("Reviews", "", ["review"], 15),
    area("Billing", "", ["billing"], 10),
  ];
  const changes: Change[] = [];
  const record = (kind: string, id: string, reason: string, detail = {}) =>
    changes.unshift({
      id: `change-${changes.length + 1}`,
      at: new Date().toISOString(),
      kind,
      actor: "person",
      login: "ada",
      area_id: id,
      reason,
      detail,
    });
  const active = () => areas.filter((each) => each.state === "active");
  const byID = (id: string) => active().find((each) => each.id === id);
  const parentOf = (each: Area) => (byID(each.parent_id) ? each.parent_id : "");
  const ancestors = (id: string): string[] => {
    const parent = byID(id) && parentOf(byID(id)!);
    return parent ? [...ancestors(parent), parent] : [];
  };
  const home = (feature: (typeof features)[number]) =>
    active().find((each) => each.topics.includes(topicOf(feature.title)));
  const own = (id: string) => features.filter((feature) => home(feature)?.id === id);
  const below = (id: string) => active().filter((each) => ancestors(each.id).includes(id));
  const treeCount = (id: string) =>
    [id, ...below(id).map((each) => each.id)].reduce((sum, each) => sum + own(each).length, 0);
  const treeWeight = (id: string) =>
    [byID(id)!, ...below(id)].reduce((sum, each) => sum + each.weight, 0);
  /** The areas in pre-order, siblings in `order`. */
  const preOrder = (order: (a: Area, b: Area) => number, parent = ""): Area[] =>
    active()
      .filter((each) => parentOf(each) === parent)
      .sort(order)
      .flatMap((each) => [each, ...preOrder(order, each.id)]);
  const byName = (a: Area, b: Area) => a.name.localeCompare(b.name);
  const view = () => ({
    repository: "acme/demo",
    areas: preOrder(byName).map(({ topics: _, parent_id: __, ...each }) => ({
      ...each,
      ...(parentOf(byID(each.id)!) ? { parent_id: parentOf(byID(each.id)!) } : {}),
      depth: ancestors(each.id).length,
      tree_count: treeCount(each.id),
      tree_weight: treeWeight(each.id),
      features: own(each.id).map((feature) => ({
        id: feature.id,
        title: feature.title,
        share: 0.9,
      })),
      secondary: [],
      elsewhere: [],
    })),
    retired: areas
      .filter((each) => each.state !== "active")
      .map(({ topics: _, weight: __, ...each }) => each),
    unmapped: {
      weight: 4,
      share: 0.2,
      features: [],
      folders: [
        { path: "app/onboarding", weight: 2 },
        { path: "app/settings", weight: 2 },
      ],
    },
  });
  await page.route("**/api/timeline/areas?*", (route: Route) => {
    const request = route.request();
    if (request.method() === "GET") return route.fulfill({ json: view() });
    const body = request.postDataJSON();
    const made = area(body.name, body.parent_id ?? "", [], 1, body.paths);
    made.pinned = ["name", "description", "paths", "parent"];
    made.description = body.description;
    areas.push(made);
    record("create", made.id, `Created ${made.name}`, { parent: made.parent_id });
    return route.fulfill({ json: { area: made, unknown_paths: [], taken: [] } });
  });
  // The tree's read: the areas in pre-order, siblings by the features at
  // or below them, each with its own count and features and the total at
  // or below it; then those under no area.
  await page.route("**/api/timeline/areas/features?*", (route: Route) => {
    const params = new URL(route.request().url()).searchParams;
    const per = Number(params.get("per") ?? 5);
    const opened = params.getAll("open");
    params.delete("sort");
    const rows = listed(params);
    const shown = preOrder(
      (a, b) =>
        treeCount(b.id) - treeCount(a.id) || treeWeight(b.id) - treeWeight(a.id) || byName(a, b),
    );
    const members = (id: string) => {
      const homed = new Set(own(id).map((feature) => feature.id));
      return rows.filter((row) => homed.has(row.id));
    };
    const groups = shown.map((each) => {
      const mine = members(each.id);
      return {
        repository: "acme/demo",
        area_id: each.id,
        ...(parentOf(each) ? { parent_id: parentOf(each) } : {}),
        depth: ancestors(each.id).length,
        count: mine.length,
        total: [each, ...below(each.id)].reduce((sum, a) => sum + members(a.id).length, 0),
        features: mine.slice(0, opened.includes(each.id) ? 500 : per),
      };
    });
    const homed = new Set(active().flatMap((each) => own(each.id).map((feature) => feature.id)));
    const none = rows.filter((row) => !homed.has(row.id));
    groups.push({
      repository: "acme/demo",
      depth: 0,
      count: none.length,
      total: none.length,
      features: none.slice(0, opened.includes("none:acme/demo") ? 500 : per),
    } as (typeof groups)[number]);
    return route.fulfill({ json: { groups } });
  });
  await page.route("**/api/timeline/areas/changes?*", (route: Route) =>
    route.fulfill({ json: { changes } }),
  );
  // A response to an area's creation: Undo moves the areas inside it up to
  // its parent, Move and Wrong into the area picked.
  await page.route("**/api/timeline/areas/changes/*/respond", (route: Route) => {
    const entry = changes.find((each) => route.request().url().includes(`/${each.id}/`))!;
    const { action, target } = route.request().postDataJSON();
    const made = byID(entry.area_id!)!;
    let [kind, reason] = ["kept", `Kept ${made.name}`];
    if (action !== "keep") {
      [kind, reason] =
        action === "undo"
          ? ["undone", `Undid: retired ${made.name}`]
          : ["moved", `Put ${made.paths.join(", ")} in ${byID(target)!.name}`];
      const to = action === "undo" ? parentOf(made) : target;
      for (const child of active().filter((each) => parentOf(each) === made.id))
        child.parent_id = to;
      if (action !== "undo") byID(target)!.topics.push(...made.topics);
      made.state = "retired";
    }
    entry.responses = [
      ...(entry.responses ?? []),
      {
        id: `${entry.id}-r`,
        at: new Date().toISOString(),
        kind: kind!,
        actor: "person",
        login: "ada",
        reason: reason!,
        detail: {},
      },
    ];
    return route.fulfill({ json: { change: entry } });
  });
  await page.route(/\/api\/timeline\/areas\/area-\d+(\/\w+)?(\?.*)?$/, (route: Route) => {
    const request = route.request();
    const [, id, action] = new URL(request.url()).pathname.match(/areas\/(area-\d+)(?:\/(\w+))?$/)!;
    const body = request.postDataJSON() ?? {};
    const target = byID(id!);
    if (!target) return route.fulfill({ status: 404, body: "404 page not found" });
    const refuse = (message: string) => route.fulfill({ status: 400, json: { message } });
    if (!action && typeof body.parent_id === "string" && body.parent_id !== parentOf(target)) {
      const to = body.parent_id as string;
      if (to === target.id) return refuse(`${target.name} cannot sit inside itself`);
      if (to && !byID(to)) return refuse("That area is not on the map");
      if (to && ancestors(to).includes(target.id))
        return refuse(`${byID(to)!.name} is inside ${target.name}`);
      const from = parentOf(target);
      record(
        "nest",
        target.id,
        to
          ? `Moved ${target.name} under ${byID(to)!.name}`
          : `Moved ${target.name} to the top level`,
        { from, from_name: byID(from)?.name ?? "", to, to_name: byID(to)?.name ?? "" },
      );
      target.parent_id = to;
      target.pinned = [...new Set([...target.pinned, "parent"])];
    } else if (action === "retire") {
      // The areas inside move to its parent.
      for (const child of active().filter((each) => parentOf(each) === target.id))
        child.parent_id = parentOf(target);
      target.state = "retired";
      record("retire", target.id, `Retired ${target.name}`);
    }
    return route.fulfill({ json: { area: null, unknown_paths: [], taken: [] } });
  });
  return { features, areas, changes };
}

async function openFeatures(page: Page, route = "?page=features") {
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  await page.goto(new URL(route, page.url()).toString());
  await expect(page.locator(".features-main section.features-area").first()).toBeVisible();
}

/** Opens an area's ⋯ menu, scrolled to first, clear of the sticky filters. */
async function areaMenu(page: Page, name: string) {
  const button = page
    .locator(".features-main")
    .getByRole("button", { name: `Actions for ${name}` });
  await button.evaluate((element) => element.scrollIntoView({ block: "center" }));
  await expect(button).toBeInViewport({ ratio: 1 });
  await button.click();
  await expect(page.getByRole("menu")).toBeVisible();
}

/** The names of the areas drawn, nested ones included, in the tree's order. */
const sectionNames = (page: Page) =>
  page
    .locator(".features-main section.features-area .list-heading-label > span:not([class])")
    .allTextContents();

const region = (page: Page, name: string) =>
  page.locator(".features-main").getByRole("region", { name, exact: true });
/** An area's heading button, which folds it. */
const heading = (page: Page, name: string) =>
  region(page, name)
    .locator(":scope > .list-heading")
    .getByRole("button", { name: new RegExp(`^${name}`) });
const count = (page: Page, name: string) =>
  region(page, name).locator(":scope > .list-heading .list-heading-count");
/** An area's own rows, not those of the areas inside it. */
const ownRows = (section: Locator) => section.locator(":scope > ul > li[data-row-id]");

test("a nested map opens folded to its top level, each area counting the features at or below it", async ({
  page,
}) => {
  await mockTree(page);
  await openFeatures(page);
  const main = page.locator(".features-main");
  // The top level, most features at or below first; the areas inside are
  // not drawn until their parent opens.
  expect(await sectionNames(page)).toEqual(["Workspace", "Reviews", "Billing", "Not in an area"]);
  await expect(count(page, "Workspace")).toHaveText("18");
  await expect(count(page, "Reviews")).toHaveText("6");
  await expect(main.locator("section.features-area li[data-row-id]:visible")).toHaveCount(0);

  // Each level folds on its own: opening Workspace shows its own rows, its
  // Show more, then Search, folded, with the features at or below it.
  await heading(page, "Workspace").click();
  await expect(ownRows(region(page, "Workspace"))).toHaveCount(5);
  await expect(ownRows(region(page, "Workspace")).first()).toBeVisible();
  await expect(heading(page, "Search")).toHaveAttribute("aria-expanded", "false");
  await expect(count(page, "Search")).toHaveText("12");
  await expect(region(page, "Export")).toHaveCount(0);
  await heading(page, "Search").click();
  await expect(heading(page, "Export")).toHaveAttribute("aria-expanded", "false");
  await expect(count(page, "Export")).toHaveText("6");
  // The order within an open area: its rows, its Show more, the areas in it.
  const parts = await region(page, "Workspace").evaluate((section) =>
    Array.from(section.children).map((child) =>
      child.tagName === "UL" ? "rows" : child.className.split(" ")[0],
    ),
  );
  expect(parts).toEqual([
    "list-heading",
    "features-area-description",
    "rows",
    "features-area-more",
    "features-area-children",
  ]);

  // Folding Workspace hides what is inside; opening it again finds Search
  // as it was left, open.
  await heading(page, "Workspace").click();
  await expect(region(page, "Search")).toHaveCount(0);
  await heading(page, "Workspace").click();
  await expect(heading(page, "Search")).toHaveAttribute("aria-expanded", "true");

  // Each area's own Show more reads the rest of that area alone.
  await heading(page, "Export").click();
  const exportArea = region(page, "Export");
  await expect(ownRows(exportArea)).toHaveCount(5);
  await exportArea.getByRole("button", { name: "Show 1 more" }).click();
  await expect(ownRows(exportArea)).toHaveCount(6);
  await expect(ownRows(region(page, "Search"))).toHaveCount(5);
  await expect(ownRows(region(page, "Workspace"))).toHaveCount(5);

  // Each feature once.
  const ids = await main
    .locator("li[data-row-id]")
    .evaluateAll((rows) => rows.map((row) => row.getAttribute("data-row-id")));
  expect(ids).toHaveLength(31);
  expect(new Set(ids).size).toBe(31);
});

test("the keys skip the rows inside a folded area", async ({ page }) => {
  await mockTree(page);
  await openFeatures(page);
  const main = page.locator(".features-main");
  await heading(page, "Workspace").click();
  await page.locator("body").click({ position: { x: 1, y: 1 } });
  const focused = () => main.locator("[data-focused]").getAttribute("data-row-id");
  const first = await ownRows(region(page, "Workspace")).first().getAttribute("data-row-id");
  await page.keyboard.press("j");
  expect(await focused()).toBe(first);
  for (let step = 0; step < 4; step++) await page.keyboard.press("j");
  await page.keyboard.press("j");
  // Past Workspace's own rows, Search's heading; Search is folded, so on
  // to Reviews.
  await expect(heading(page, "Search")).toBeFocused();
  await page.keyboard.press("j");
  await expect(heading(page, "Reviews")).toBeFocused();
  // Opened by Enter, Search's rows join the walk.
  await page.keyboard.press("k");
  await page.keyboard.press("Enter");
  await page.keyboard.press("j");
  expect(await focused()).toBe(
    await ownRows(region(page, "Search")).first().getAttribute("data-row-id"),
  );
});

test("a search keeps the branches holding a match, opened to it", async ({ page }) => {
  await mockTree(page);
  await openFeatures(page);
  await page.getByRole("searchbox", { name: "Search changes" }).fill("export");
  await expect.poll(() => sectionNames(page)).toEqual(["Workspace", "Search", "Export"]);
  await expect(ownRows(region(page, "Export")).locator("a:visible")).toHaveCount(5);
  await expect(count(page, "Workspace")).toHaveText("6");
  await expect(count(page, "Search")).toHaveText("6");
  await expect(ownRows(region(page, "Workspace"))).toHaveCount(0);
});

test("a view or a person keeps the branches holding what matched, opened to it", async ({
  page,
}) => {
  await mockTree(page);
  await openFeatures(page);
  const main = page.locator(".features-main");
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await nav.getByRole("button", { name: /^In progress/ }).click();
  await expect(page).toHaveURL(/view=in_progress/);
  await expect(heading(page, "Export")).toHaveAttribute("aria-expanded", "true");
  await expect(heading(page, "Search")).toHaveAttribute("aria-expanded", "true");
  await expect(ownRows(region(page, "Export")).locator("a:visible")).toHaveCount(2);
  await expect(count(page, "Workspace")).toHaveText(
    String(
      await main
        .getByRole("region", { name: "Workspace", exact: true })
        .locator("li[data-row-id]")
        .count(),
    ),
  );
  // A person, under All: every branch drawn is one holding their features,
  // and each is open.
  await nav.getByRole("button", { name: /^All/ }).click();
  await nav.getByRole("button", { name: /^Ada Lovelace/ }).click();
  await expect(page).toHaveURL(/person=/);
  await expect(heading(page, "Workspace")).toHaveAttribute("aria-expanded", "true");
  const expanded = await main
    .locator(".list-heading-label[aria-expanded]")
    .evaluateAll((buttons) => buttons.map((each) => each.getAttribute("aria-expanded")));
  expect(expanded.length).toBeGreaterThan(1);
  expect(new Set(expanded)).toEqual(new Set(["true"]));
});

test("an area added inside a folded one shows, its parent opened", async ({ page }) => {
  await mockTree(page);
  await openFeatures(page);
  await expect(heading(page, "Billing")).toHaveAttribute("aria-expanded", "false");
  await areaMenu(page, "Billing");
  await page.getByRole("menuitem", { name: "Add child area…" }).click();
  const form = page.locator(".features-main").getByRole("form", { name: "New area in Billing" });
  await form.getByLabel("Name").fill("Invoices");
  await form.getByLabel(/^Paths/).fill("app/billing/invoices");
  await form.getByRole("button", { name: "Create area" }).click();
  await expect(form).toBeHidden();
  await expect(heading(page, "Billing")).toHaveAttribute("aria-expanded", "true");
  await expect(region(page, "Invoices").getByRole("status")).toHaveText(
    "Created Invoices in Billing.",
  );
  await expect(region(page, "Invoices").locator(":scope > .list-heading")).toBeInViewport();
});

test("nested headings go a level down and their heading controls the areas inside", async ({
  page,
}) => {
  await mockTree(page);
  await openFeatures(page);
  await heading(page, "Workspace").click();
  await heading(page, "Search").click();
  const tag = (name: string) =>
    region(page, name)
      .locator(":scope > .list-heading")
      .evaluate((element) => element.tagName);
  expect([await tag("Workspace"), await tag("Search"), await tag("Export")]).toEqual([
    "H2",
    "H3",
    "H4",
  ]);
  const controls = (await heading(page, "Workspace").getAttribute("aria-controls"))!.split(" ");
  expect(controls).toHaveLength(2);
  const inside = await page.evaluate(
    (id) => document.getElementById(id)?.querySelector("section")?.getAttribute("aria-label"),
    controls[1]!,
  );
  expect(inside).toBe("Search");
});

test("areas move under another and back to the top level from their menu", async ({ page }) => {
  await mockTree(page);
  await openFeatures(page);
  const main = page.locator(".features-main");

  // Move under…: the areas it could sit in, not itself or one inside it.
  await areaMenu(page, "Workspace");
  await page.getByRole("menuitem", { name: "Move under…" }).click();
  let dialog = page.getByRole("dialog", { name: "Move Workspace" });
  const options = await dialog
    .getByRole("combobox", { name: "Move under" })
    .locator("option")
    .allTextContents();
  expect(options).toEqual(["Top level", "Billing", "Reviews"]);
  // A refusal says the server's sentence, as other edits do.
  await page.route(
    /\/api\/timeline\/areas\/area-1(\?.*)?$/,
    (route) => route.fulfill({ status: 400, json: { message: "Billing is not active" } }),
    { times: 1 },
  );
  await dialog.getByRole("button", { name: "Move" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Billing is not active");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toBeHidden();

  // Reviews under Billing: Billing now counts its features too, and opens to
  // show where Reviews went.
  await areaMenu(page, "Reviews");
  await page.getByRole("menuitem", { name: "Move under…" }).click();
  dialog = page.getByRole("dialog", { name: "Move Reviews" });
  await dialog.getByRole("combobox", { name: "Move under" }).selectOption({ label: "Billing" });
  await dialog.getByRole("button", { name: "Move" }).click();
  await expect(dialog).toBeHidden();
  await expect(region(page, "Reviews").getByRole("status")).toHaveText(
    "Moved Reviews under Billing.",
  );
  await expect(count(page, "Billing")).toHaveText("12");
  await expect(heading(page, "Billing")).toHaveAttribute("aria-expanded", "true");
  expect(await sectionNames(page)).toEqual(["Workspace", "Billing", "Reviews", "Not in an area"]);

  // Move to top level, offered once it is nested.
  await areaMenu(page, "Reviews");
  await page.getByRole("menuitem", { name: "Move to top level" }).click();
  await expect(region(page, "Reviews").getByRole("status")).toHaveText(
    "Moved Reviews to the top level.",
  );
  await expect(count(page, "Billing")).toHaveText("6");
  await areaMenu(page, "Reviews");
  await expect(page.getByRole("menuitem", { name: "Move to top level" })).toHaveCount(0);
  await page.keyboard.press("Escape");

  // Add child area… makes one inside.
  await areaMenu(page, "Billing");
  await page.getByRole("menuitem", { name: "Add child area…" }).click();
  const form = main.getByRole("form", { name: "New area in Billing" });
  await form.getByLabel("Name").fill("Invoices");
  await form.getByLabel(/^Paths/).fill("app/billing/invoices");
  await form.getByRole("button", { name: "Create area" }).click();
  await expect(form).toBeHidden();
  await expect(
    region(page, "Billing").getByRole("region", { name: "Invoices" }).getByRole("status"),
  ).toHaveText("Created Invoices in Billing.");

  // Map history: each move, by its kind.
  await page.getByRole("button", { name: "Map history" }).click();
  const moves = page.locator('[data-change-kind="nest"]');
  await expect(moves).toHaveCount(2);
  await expect(moves.nth(0)).toContainText("Moved Reviews to the top level");
  await expect(moves.nth(1)).toContainText("Moved Reviews under Billing");
  await openRecord(moves.nth(1));
  await expect(moves.nth(1)).toContainText("ada · Moved · Reviews");
});

test("the change log answers a nested map's changes, and the tree follows", async ({ page }) => {
  const { changes, features } = await mockTree(page);
  const made = (id: string, actor: string, area_id: string, reason: string, detail = {}) =>
    changes.push({
      id,
      at: new Date().toISOString(),
      kind: "create",
      actor,
      area_id,
      reason,
      detail,
    });
  // Search is a capability seeded from a history build; the model made
  // Workspace, which holds it.
  const seeded = "From the history build's scope Search, inside Workspace";
  made("change-seed", "code", "area-2", seeded, {
    source: "scope",
    feature: features[0]!.id,
    paths: ["app/search"],
    parent: "area-1",
  });
  made("change-made", "model", "area-1", "The shell of the app", { paths: ["app/workspace"] });
  await openFeatures(page);
  await areaMenu(page, "Reviews");
  await page.getByRole("menuitem", { name: "Move under…" }).click();
  const nest = page.getByRole("dialog", { name: "Move Reviews" });
  await nest.getByRole("combobox", { name: "Move under" }).selectOption({ label: "Billing" });
  await nest.getByRole("button", { name: "Move" }).click();
  await expect(nest).toBeHidden();

  const views = page.getByRole("navigation", { name: "Views and people" });
  await views.getByRole("button", { name: "Map history" }).click();
  const list = page.locator(".features-main").getByRole("list", { name: "Map history" });
  const entry = (text: string) => list.locator("li[data-change-kind]").filter({ hasText: text });
  const menuOf = async (reason: string) => {
    await areaMenu(page, reason);
    return page.getByRole("menu").getByRole("menuitem");
  };

  // A person's move takes Keep only, listed under it.
  const moved = "Moved Reviews under Billing";
  await expect(await menuOf(moved)).toHaveText(["Keep"]);
  await page.getByRole("menuitem", { name: "Keep" }).click();
  await expect(entry(moved).getByRole("list", { name: "Responses" })).toContainText(
    "Kept Reviews by ada",
  );

  // The seeded area is answered as one the model made, and opens no feature.
  await openRecord(entry(seeded));
  await expect(entry(seeded)).toContainText("Code · Created · Search");
  await expect(entry(seeded).getByRole("link")).toHaveCount(0);
  await expect(await menuOf(seeded)).toHaveText(["Keep", "Move…", "Undo", "Wrong…"]);
  await page.getByRole("menuitem", { name: "Wrong…" }).click();
  const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
  const picked = wrong.getByRole("combobox", { name: "Area" }).locator("option");
  expect(await picked.allTextContents()).toEqual([
    "Billing",
    "\u00a0\u00a0Reviews",
    "Workspace",
    "\u00a0\u00a0\u00a0\u00a0Export",
  ]);
  await wrong.getByRole("button", { name: "Cancel" }).click();

  // Move puts it, with the area inside it, in the area picked, a nested one.
  await menuOf(seeded);
  await page.getByRole("menuitem", { name: "Move…" }).click();
  const move = page.getByRole("dialog", { name: "Move" });
  await expect(move).toContainText("its paths and the areas inside it move there");
  await move.getByRole("combobox", { name: "Area" }).selectOption({ label: "\u00a0\u00a0Reviews" });
  await move.getByRole("button", { name: "Move" }).click();
  await expect(move).toBeHidden();
  await expect(entry(seeded)).toContainText("Put app/search in Reviews by ada");

  // The pickers read the tree as it is now: Export under Reviews, no Search.
  const shell = "The shell of the app";
  await menuOf(shell);
  await page.getByRole("menuitem", { name: "Wrong…" }).click();
  await expect(picked).toHaveText([/^\s*Billing$/, /^\s*Reviews$/, /^\s*Export$/]);
  await wrong.getByRole("button", { name: "Cancel" }).click();
  await menuOf(shell);
  await page.getByRole("menuitem", { name: "Undo" }).click();
  await expect(entry(shell)).toContainText("Undid: retired Workspace by ada");
  await expect(
    page.locator(".features-main").getByRole("button", { name: "Actions for Workspace" }),
  ).toBeVisible();

  // Back in the tree, nothing is lost: Reviews holds Search's features and
  // Export.
  await views.getByRole("button", { name: /^All/ }).first().click();
  await expect(count(page, "Billing")).toHaveText("24");
  // Moving Reviews opened it and Billing above it.
  await expect(count(page, "Reviews")).toHaveText("18");
  await expect(count(page, "Export")).toHaveText("6");
  await expect(region(page, "Workspace")).toHaveCount(0);
});

test("a feature's page shows its area under the areas holding it", async ({ page }) => {
  const { features } = await mockTree(page);
  // The first export feature, opened by its address with the tree folded.
  const exported = features.find((feature) => feature.title.split(" ")[1] === "export")!;
  await openFeatures(page);
  await page.goto(new URL(`?page=features&feature=${exported.id}`, page.url()).toString());
  const crumbs = page.locator(".feature-page").getByRole("navigation", { name: "Areas" });
  await expect(crumbs).toHaveText(/^Area Workspace › Search › Export/);
  // An area of it leads back to that area, opened, with those above it.
  await crumbs.getByRole("button", { name: "Export" }).click();
  await expect(page.locator(".feature-page")).toBeHidden();
  await expect(heading(page, "Workspace")).toHaveAttribute("aria-expanded", "true");
  await expect(heading(page, "Search")).toHaveAttribute("aria-expanded", "true");
  await expect(heading(page, "Export")).toHaveAttribute("aria-expanded", "true");
  await expect(region(page, "Export").locator(":scope > .list-heading")).toBeInViewport();
});

// Pictures and a walkthrough of nesting for a pull request, on request
// (AREA_EVIDENCE names the directory, relative to oss/app).
const evidence = process.env.AREA_EVIDENCE ?? "";
test("evidence: the nested tree, light and dark, and a walkthrough of nesting", async ({
  browser,
}) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  for (const scheme of ["light", "dark"] as const) {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 900 },
      colorScheme: scheme,
    });
    const page = await context.newPage();
    const { features } = await mockTree(page, 60);
    await openFeatures(page);
    const shot = (what: string) =>
      page.screenshot({ path: `${evidence}/tree-${what}-${scheme}.png`, animations: "disabled" });
    await shot("folded");
    await heading(page, "Workspace").click();
    await heading(page, "Search").click();
    await shot("open");
    await areaMenu(page, "Reviews");
    await page.getByRole("menuitem", { name: "Move under…" }).click();
    await shot("move-dialog");
    const dialog = page.getByRole("dialog", { name: "Move Reviews" });
    await dialog.getByRole("combobox", { name: "Move under" }).selectOption({ label: "Billing" });
    await dialog.getByRole("button", { name: "Move" }).click();
    await expect(region(page, "Reviews").getByRole("status")).toBeVisible();
    await shot("nested");
    await page.getByRole("button", { name: "Map history" }).click();
    await expect(page.locator('[data-change-kind="nest"]')).toHaveCount(1);
    await shot("map-changes");
    const exported = features.find((feature) => feature.title.split(" ")[1] === "export")!;
    await page.goto(new URL(`?page=features&feature=${exported.id}`, page.url()).toString());
    await expect(
      page.locator(".feature-page").getByRole("navigation", { name: "Areas" }),
    ).toBeVisible();
    await shot("breadcrumb");
    await context.close();
  }
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: `${evidence}/video`, size: { width: 1280, height: 800 } },
  });
  const page = await context.newPage();
  const pause = () => page.waitForTimeout(900);
  await mockTree(page, 60);
  await openFeatures(page);
  await pause();
  // Each level opens on its own.
  await heading(page, "Workspace").click();
  await pause();
  await heading(page, "Search").click();
  await pause();
  await heading(page, "Export").click();
  await pause();
  // Reviews moves under Billing, then back to the top level.
  await areaMenu(page, "Reviews");
  await pause();
  await page.getByRole("menuitem", { name: "Move under…" }).click();
  await pause();
  const dialog = page.getByRole("dialog", { name: "Move Reviews" });
  await dialog.getByRole("combobox", { name: "Move under" }).selectOption({ label: "Billing" });
  await pause();
  await dialog.getByRole("button", { name: "Move" }).click();
  await pause();
  await pause();
  await areaMenu(page, "Reviews");
  await pause();
  await page.getByRole("menuitem", { name: "Move to top level" }).click();
  await pause();
  await pause();
  await page.getByRole("button", { name: "Map history" }).click();
  await pause();
  await pause();
  await context.close();
});
