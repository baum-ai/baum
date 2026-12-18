import { mkdir } from "node:fs/promises";
import { expect, type Locator, test, type Page, type Route } from "@playwright/test";
import { featureAction, featureActions } from "./feature-directory";
import { launchURL } from "./inbox-helpers";

// The Features page's area tree over several repositories: acme/shop with 22
// features in a nested map viewed from branches, acme/tools with 7 in a small
// one and, on request, acme/site with 4 and no areas, served by a mock of the
// directory's and the areas' reads and edits in place of the fixture daemon's.

const SHOP = "acme/shop";
const TOOLS = "acme/tools";
const SITE = "acme/site";
const DAY = 86_400_000;

type Area = {
  id: string;
  repository: string;
  name: string;
  description: string;
  paths: string[];
  state: string;
  parent_id: string;
};

/** Each repository's areas, the one each sits in and their features' titles;
 *  "" holds those in no area, "pending" those only on another branch. */
const MAP: Record<string, [name: string, parent: string, about: string, titles: string[]][]> = {
  [SHOP]: [
    [
      "Checkout",
      "",
      "From the basket to a confirmed order",
      [
        "One-page checkout",
        "Saved delivery addresses",
        "Basket kept between visits",
        "Gift wrapping",
        "Order confirmation emails",
        "Guest checkout",
      ],
    ],
    [
      "Payments",
      "Checkout",
      "Cards, wallets and refunds",
      ["Wallet payments", "Partial refunds", "Card retry after a decline"],
    ],
    [
      "Product search",
      "",
      "Finding products by words, filters and pictures",
      ["Search by picture", "Filters kept in the link", "Spelling corrections", "Popular searches"],
    ],
    ["Accounts", "", "Sign-in, profiles and order history", ["Passkey sign-in", "Order history"]],
    ["", "", "", ["Nightly database backups", "Faster test runs"]],
    ["pending", "", "", ["Loyalty points", "Points at checkout"]],
  ],
  [TOOLS]: [
    [
      "Deploys",
      "",
      "Releasing the shop and rolling it back",
      ["One-click rollback", "Canary deploys"],
    ],
    ["Alerts", "", "Who is told when something breaks", ["On-call rota", "Quiet hours for alerts"]],
    ["", "", "", ["Shared command line"]],
  ],
  [SITE]: [
    ["", "", "", ["New landing page", "Press kit", "Careers page", "Cookie banner removed"]],
  ],
};

async function mockMaps(page: Page, { site = false, map = MAP } = {}) {
  const repositories = [...(site ? [SITE] : []), SHOP, TOOLS].sort();
  const people = [
    { email: "ada@example.com", name: "Ada Lovelace", login: "ada", avatar_url: null },
    { email: "grace@example.com", name: "Grace Hopper", login: "grace", avatar_url: null },
  ];
  const areas: Area[] = [];
  const homes = new Map<string, string>();
  const pending = new Set<string>();
  const set = new Set<string>();
  const features = repositories.flatMap((repository) =>
    map[repository]!.flatMap(([name, parent, description, titles]) => {
      const id = `${repository.slice(5)}-${name.toLowerCase().replace(/\W/g, "-")}`;
      if (name && name !== "pending")
        areas.push({
          id,
          repository,
          name,
          description,
          paths: [`src/${name.toLowerCase().replace(/\W/g, "-")}`],
          state: "active",
          parent_id: areas.find((each) => each.name === parent)?.id ?? "",
        });
      return titles.map((title) => {
        const feature = `feature-${title.toLowerCase().replace(/\W/g, "-")}`;
        if (name === "pending") pending.add(feature);
        else if (name) homes.set(feature, id);
        return { id: feature, title, repository };
      });
    }).map((each, index) => {
      const at = new Date(Date.now() - (index + 1) * 3 * DAY).toISOString();
      const decision = {
        id: `decision-${each.id}`,
        session_id: `session-${each.id}`,
        turn: 1,
        who: "human",
        category: "behavior",
        summary: `Ship ${each.title.toLowerCase()} to everyone at once`,
      };
      const person = people[index % 2]!;
      return {
        ...each,
        repository: { id: each.repository, full_name: each.repository },
        description: `${each.title}, as customers asked for it.`,
        status: index % 3 === 0 ? "in_progress" : "shipped",
        first_activity_at: at,
        last_activity_at: at,
        summary_pending: false,
        people: [person],
        pull_request_count: 2,
        session_count: 1,
        decision_count: 2,
        key_decisions: [decision],
        key_count: 1 + (index % 4),
        other_count: 1,
        top_key_decision: {
          ...decision,
          decided_at: at,
          person,
          vendor: "claude-code",
          superseded: false,
          file_count: 2,
          key: true,
        },
      };
    }),
  );
  type Feature = (typeof features)[number];
  const at = (index: number) => new Date(Date.now() - index * 3_600_000).toISOString();
  const changes = new Map(
    repositories.map((repository) => [
      repository,
      areas
        .filter((each) => each.repository === repository)
        .map((each, index) => ({
          id: `change-${each.id}`,
          at: at(index + 1),
          kind: "create",
          actor: "model",
          prompt_version: "feature-areas-v1",
          login: undefined as string | undefined,
          area_id: each.id,
          reason: `${each.name}: ${each.description.toLowerCase()}`,
          detail: {} as Record<string, unknown>,
        })),
    ]),
  );
  const record = (area: Area, kind: string, reason: string) =>
    changes.get(area.repository)!.unshift({
      id: `change-${kind}-${changes.get(area.repository)!.length}`,
      at: at(0),
      kind,
      actor: "person",
      prompt_version: "",
      login: "ada",
      area_id: area.id,
      reason,
      detail: {},
    });
  /** The repositories whose areas, or features by area, cannot be read. */
  const failing = { areas: new Set<string>(), tree: new Set<string>() };
  /** The edits sent: what, to which address. */
  const edits: { method: string; path: string; body: Record<string, unknown> }[] = [];
  const noted = (route: Route) => {
    const url = new URL(route.request().url());
    const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    edits.push({
      method: route.request().method(),
      path: decodeURIComponent(url.pathname.split("/api/timeline/")[1]! + url.search),
      body,
    });
    return body;
  };
  const active = (repository: string) =>
    areas.filter((each) => each.repository === repository && each.state === "active");
  const inside = (id: string) => areas.filter((each) => each.parent_id === id);
  const own = (id: string, rows: Feature[]) => rows.filter((row) => homes.get(row.id) === id);
  const matching = (params: URLSearchParams, skip: "view" | "person" | "" = "") => {
    const asked = params.getAll("repository");
    return features.filter((each) => {
      if (asked.length > 0 && !asked.includes(each.repository.full_name)) return false;
      const view = skip === "view" ? null : params.get("view");
      if (view && view !== each.status && !(view === "shipped_recent" && each.status === "shipped"))
        return false;
      const person = skip === "person" ? null : params.get("person");
      if (person && each.people[0]!.email !== person) return false;
      const statuses = params.getAll("status");
      if (statuses.length > 0 && !statuses.includes(each.status)) return false;
      return each.title.toLowerCase().includes(params.get("q")?.toLowerCase() ?? "");
    });
  };
  const sorted = (params: URLSearchParams) => {
    const rows = matching(params);
    if (params.get("sort") === "title") rows.sort((a, b) => a.title.localeCompare(b.title));
    return rows;
  };
  const params = (route: Route) => new URL(route.request().url()).searchParams;

  await page.route("**/api/timeline/repositories", (route) =>
    route.fulfill({
      json: {
        decisions_enabled: true,
        repositories: repositories.map((repository) => ({ repository })),
        turned_off: [],
      },
    }),
  );
  await page.route("**/api/timeline/features?**", (route) =>
    route.fulfill({ json: { features: sorted(params(route)), next_cursor: null } }),
  );
  await page.route("**/api/timeline/facets**", (route) => {
    const rows = matching(params(route), "view");
    const of = (status: string) => rows.filter((each) => each.status === status).length;
    return route.fulfill({
      json: {
        views: {
          all: rows.length,
          in_progress: of("in_progress"),
          changed_week: 0,
          shipped_recent: of("shipped"),
          older: 0,
          abandoned: 0,
        },
        people: people.map((person) => ({
          ...person,
          feature_count: matching(params(route), "person").filter(
            (each) => each.people[0] === person,
          ).length,
        })),
        repositories: Object.fromEntries(
          repositories.map((name) => [
            name,
            rows.filter((each) => each.repository.full_name === name).length,
          ]),
        ),
      },
    });
  });
  await page.route("**/api/timeline/people**", (route) =>
    route.fulfill({ json: { people: [{ ...people[0], decision_count: 9 }] } }),
  );
  await page.route("**/api/timeline/features/people**", (route) =>
    route.fulfill({ json: { people: people.map((each) => ({ ...each, feature_count: 9 })) } }),
  );
  await page.route("**/api/timeline/features/feature-*", (route) => {
    const feature = features.find((each) => route.request().url().includes(`/${each.id}`))!;
    if (route.request().method() === "PATCH") {
      homes.set(feature.id, String(noted(route).area_id));
      set.add(feature.id);
    }
    const home = { area_id: homes.get(feature.id) ?? "", area_set_by_person: set.has(feature.id) };
    return route.fulfill({
      json:
        route.request().method() === "PATCH"
          ? { id: feature.id, title: feature.title, description: feature.description, ...home }
          : { feature: { ...feature, digest: null, ...home }, pull_requests: [], sessions: [] },
    });
  });
  await page.route("**/api/timeline/areas?*", (route) => {
    const repository = params(route).get("repository")!;
    if (route.request().method() === "POST") {
      const body = noted(route);
      const made: Area = {
        id: `${repository.slice(5)}-${String(body.name).toLowerCase()}`,
        repository,
        name: String(body.name),
        description: String(body.description),
        paths: body.paths as string[],
        state: "active",
        parent_id: String(body.parent_id ?? ""),
      };
      areas.push(made);
      record(made, "create", `Created ${made.name}`);
      return route.fulfill({ json: { area: made, unknown_paths: [], taken: [] } });
    }
    if (failing.areas.has(repository)) return route.fulfill({ status: 500, body: "unreadable" });
    const shop = repository === SHOP;
    const branch = shop && params(route).get("branch") === "grace/loyalty" ? "grace/loyalty" : "";
    const order = (parent: string, depth: number): object[] =>
      active(repository)
        .filter((each) => each.parent_id === parent)
        .sort((a, b) => a.name.localeCompare(b.name))
        .flatMap(({ parent_id, ...each }) => [
          {
            ...each,
            pinned: [],
            depth,
            ...(parent_id ? { parent_id } : {}),
            features: own(each.id, features).map(({ id, title }) => ({ id, title, share: 0.9 })),
            secondary: [],
            elsewhere: [],
          },
          ...order(each.id, depth + 1),
        ]);
    const work = (path: string) => ({
      weight: 1,
      share: 0.1,
      features: [],
      folders: path ? [{ path, weight: 1 }] : [],
    });
    return route.fulfill({
      json: {
        repository,
        areas: order("", 0),
        retired: areas
          .filter((each) => each.repository === repository && each.state !== "active")
          .map((each) => ({ ...each, pinned: [] })),
        unmapped: work(branch ? "src/loyalty" : shop ? "ops/backups" : "cmd"),
        not_on_branch: work(shop && !branch ? "src/loyalty" : ""),
        default_branch: shop ? "main" : "trunk",
        branch,
        branches: shop
          ? [{ name: "grace/loyalty", pull: 418, title: "Loyalty points" }]
          : repository === TOOLS
            ? [{ name: "ada/canary" }]
            : [],
      },
    });
  });
  await page.route("**/api/timeline/areas/features?*", (route) => {
    const asked = params(route);
    const repository = asked.get("repository")!;
    if (failing.tree.has(repository)) return route.fulfill({ status: 500, body: "unreadable" });
    const rows = sorted(asked);
    const group = (key: string, members: Feature[], more: object = {}) => ({
      repository,
      depth: 0,
      count: members.length,
      total: members.length,
      features: members.slice(0, asked.getAll("open").includes(key) ? 500 : 5),
      ...more,
    });
    const below = (id: string, all = rows): number =>
      own(id, all).length + inside(id).reduce((sum, each) => sum + below(each.id, all), 0);
    const order = (parent: string, depth: number): object[] =>
      active(repository)
        .filter((each) => each.parent_id === parent)
        .sort((a, b) => below(b.id, features) - below(a.id, features))
        .flatMap((each) => [
          group(each.id, own(each.id, rows), {
            area_id: each.id,
            depth,
            total: below(each.id),
            ...(parent ? { parent_id: parent } : {}),
          }),
          ...order(each.id, depth + 1),
        ]);
    const away = (row: Feature) =>
      pending.has(row.id) && !homes.has(row.id) && asked.get("branch") !== "grace/loyalty";
    const none = rows.filter((row) => !homes.has(row.id));
    const apart = none.filter(away);
    return route.fulfill({
      json: {
        groups: [
          ...order("", 0),
          group(
            `none:${repository}`,
            none.filter((row) => !away(row)),
          ),
          ...(apart.length > 0
            ? [group(`pending:${repository}`, apart, { not_on_branch: true })]
            : []),
        ],
      },
    });
  });
  await page.route("**/api/timeline/areas/changes?*", (route) =>
    route.fulfill({ json: { changes: changes.get(params(route).get("repository")!) } }),
  );
  await page.route(/\/api\/timeline\/areas\/(shop|tools)-[\w-]+(\/\w+)?(\?.*)?$/, (route) => {
    const body = noted(route);
    const [, id, action] = new URL(route.request().url()).pathname.match(
      /areas\/([\w-]+)(?:\/(\w+))?$/,
    )!;
    const area = areas.find((each) => each.id === id)!;
    if (action) {
      area.state = action === "restore" ? "active" : "retired";
      record(area, action, `${action === "restore" ? "Restored" : "Retired"} ${area.name}`);
    } else if (body.name) {
      record(area, "rename", `Renamed ${area.name} to ${body.name}`);
      Object.assign(area, { name: body.name, description: body.description });
    }
    return route.fulfill({ json: { area: null, unknown_paths: [], taken: [] } });
  });
  return { areas, edits, failing, features };
}

async function openFeatures(page: Page, route = "?page=features") {
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeAttached();
  await page.goto(new URL(route, page.url()).toString());
  await expect(page.locator(".features-main [data-row-id]").first()).toBeVisible();
}

const main = (page: Page) => page.locator(".features-main");
const region = (within: Page | Locator, name: string) =>
  within.getByRole("region", { name, exact: true });
/** The button of a section's own heading, which folds it. */
const heading = (section: Locator) =>
  section.locator(":scope > .list-heading > button.list-heading-label");
const count = (section: Locator) => section.locator(":scope > .list-heading .list-heading-count");
const repositoryNames = (page: Page) =>
  page
    .locator("section.features-repository")
    .evaluateAll((all) => all.map((each) => each.getAttribute("aria-label")));
const areaNames = (repository: Locator) =>
  repository
    .locator("section.features-area")
    .evaluateAll((all) => all.map((each) => each.getAttribute("aria-label")));

/** Picks from the ⋯ of a repository's or an area's heading. */
async function pick(page: Page, section: Locator, name: string, item: string) {
  const button = section.getByRole("button", { name: `Actions for ${name}`, exact: true });
  // Scrolled to first: the scroll a click makes closes the menu.
  await button.evaluate((element) => element.scrollIntoView({ block: "center" }));
  await page.waitForTimeout(100);
  await button.click();
  await page.getByRole("menuitem", { name: item }).click();
}

test("two mapped repositories are one tree, each one's areas under its own heading", async ({
  page,
}) => {
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  await expect(
    page.getByRole("group", { name: "Show as" }).getByRole("button", { name: "Areas" }),
  ).toHaveAttribute("aria-pressed", "true");
  // The one with most features first, both open on their folded areas.
  expect(await repositoryNames(page)).toEqual([SHOP, TOOLS]);
  await expect(count(shop)).toHaveText("19");
  await expect(count(tools)).toHaveText("5");
  expect(await areaNames(shop)).toEqual([
    "Checkout",
    "Product search",
    "Accounts",
    "Not in an area",
    "Not on main yet",
  ]);
  expect(await areaNames(tools)).toEqual(["Deploys", "Alerts", "Not in an area"]);
  await expect(main(page).locator("li[data-row-id]:visible")).toHaveCount(0);
  // Its areas are headings under the repository's.
  expect(
    await shop
      .locator("h2, h3")
      .first()
      .evaluate((each) => each.tagName),
  ).toBe("H2");
  expect(await region(shop, "Checkout").locator("h3").count()).toBe(1);
  // Nothing on the page acts on a repository it does not name.
  await expect(main(page).getByRole("button", { name: "New area" })).toHaveCount(0);
  await expect(page.locator(".features-filters").getByLabel("Branch")).toHaveCount(0);
  // A repository folds with everything in it.
  await heading(shop).click();
  await expect(region(page, "Checkout")).toHaveCount(0);
  await expect(region(tools, "Deploys")).toBeVisible();
});

test("over several repositories, views, people, search, filters and the order apply to each", async ({
  page,
}) => {
  await mockMaps(page, { site: true });
  await openFeatures(page);
  const shop = region(page, SHOP);
  expect(await repositoryNames(page)).toEqual([SHOP, TOOLS, SITE]);
  // The unmapped one starts folded, its features directly under it.
  await expect(heading(region(page, SITE))).toHaveAttribute("aria-expanded", "false");
  expect(await areaNames(region(page, SITE))).toEqual([]);

  const search = page.getByRole("searchbox", { name: "Search changes" });
  await search.fill("page");
  await expect.poll(() => repositoryNames(page)).toEqual([SHOP, SITE]);
  // What matched is open, in both.
  await expect(
    region(shop, "Checkout").getByRole("link", { name: "One-page checkout" }),
  ).toBeVisible();
  await expect(region(page, SITE).getByRole("link", { name: "Careers page" })).toBeVisible();
  await expect(count(shop)).toHaveText("1");
  await expect(count(region(page, SITE))).toHaveText("2");
  await search.fill("");
  await expect.poll(() => repositoryNames(page)).toEqual([SHOP, TOOLS, SITE]);

  const nav = page.getByRole("navigation", { name: "Views and people" });
  await nav.getByRole("button", { name: /^In progress/ }).click();
  await expect(count(region(page, TOOLS))).toHaveText("2");
  await expect(main(page).locator("li[data-row-id]:visible")).toHaveCount(11);
  expect(await main(page).locator("li[data-row-id] .features-status").allTextContents()).toEqual(
    Array.from({ length: 11 }, () => "In progress"),
  );
  await nav.getByRole("button", { name: /^Ada Lovelace/ }).click();
  await expect(count(region(page, TOOLS))).toHaveText("1");
  await nav.getByRole("button", { name: /^Ada Lovelace/ }).click();
  await page.getByRole("combobox", { name: "Sort" }).selectOption("title");
  await expect
    .poll(() => region(shop, "Checkout").locator(":scope > ul .features-title").allTextContents())
    .toEqual(["Gift wrapping", "One-page checkout"]);

  // Narrowed to one repository, the page is that one's, as with it alone.
  await openFeatures(page, `?page=features&repo=${encodeURIComponent(TOOLS)}`);
  expect(await repositoryNames(page)).toEqual([]);
  await expect(page.getByRole("button", { name: "New area" })).toBeVisible();
  await expect(page.locator(".features-filters").getByLabel("Branch")).toBeVisible();
});

test("the keys walk from one repository's map into the next", async ({ page }) => {
  await mockMaps(page, { site: true });
  await openFeatures(page);
  await page.locator("body").click({ position: { x: 1, y: 1 } });
  const on = () =>
    main(page)
      .locator("h2, h3, h4, li")
      .filter({ has: page.locator(":focus") });
  const walked: string[] = [];
  for (let step = 0; step < 11; step++) {
    await page.keyboard.press("j");
    walked.push((await on().getAttribute("data-row-id"))!);
  }
  expect(walked).toEqual([
    `heading:repository:${SHOP}`,
    "heading:shop-checkout",
    "heading:shop-product-search",
    "heading:shop-accounts",
    `heading:none:${SHOP}`,
    `heading:pending:${SHOP}`,
    `heading:repository:${TOOLS}`,
    "heading:tools-deploys",
    "heading:tools-alerts",
    `heading:none:${TOOLS}`,
    `heading:repository:${SITE}`,
  ]);
  // Enter opens the unmapped one, whose rows follow its heading.
  await page.keyboard.press("Enter");
  await page.keyboard.press("j");
  await expect(on()).toHaveAttribute("data-row-id", "feature-new-landing-page");
  // Folded, a repository is one step.
  await page.keyboard.press("g");
  await expect(heading(region(page, SHOP))).toBeFocused();
  await page.keyboard.press("Enter");
  await page.keyboard.press("j");
  await expect(heading(region(page, TOOLS))).toBeFocused();
});

test("each edit goes to the repository it was made in, which says what it did", async ({
  page,
}) => {
  const { edits } = await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  // New area, from a repository's ⋯, opens under its heading.
  await pick(page, tools, TOOLS, "New area");
  const form = tools.getByRole("form", { name: "New area" });
  await expect(shop.getByRole("form")).toHaveCount(0);
  await form.getByLabel("Name").fill("Backups");
  await form.getByLabel(/^Paths/).fill("backups");
  await form.getByRole("button", { name: "Create area" }).click();
  await expect(region(tools, "Backups").getByRole("status")).toHaveText("Created Backups.");
  expect(edits.at(-1)).toMatchObject({ method: "POST", path: `areas?repository=${TOOLS}` });

  // An area's edits are over its own repository's map.
  await pick(page, tools, "Deploys", "Move under…");
  const move = page.getByRole("dialog", { name: "Move Deploys" });
  await expect(move.getByLabel("Move under").locator("option")).toHaveText([
    "Top level",
    "Alerts",
    "Backups",
  ]);
  await move.getByRole("button", { name: "Cancel" }).click();
  await pick(page, tools, "Alerts", "Edit area");
  await tools.getByLabel("Name").fill("Incidents");
  await tools.getByRole("button", { name: "Save" }).click();
  await expect(region(tools, "Incidents").getByRole("status")).toHaveText("Saved.");
  expect(edits.at(-1)).toMatchObject({ method: "PATCH", path: "areas/tools-alerts" });

  // A retirement leaves nothing to say it at but the repository.
  await pick(page, tools, "Deploys", "Retire area…");
  await page.getByRole("dialog").getByRole("button", { name: "Retire" }).click();
  await expect(tools.getByRole("status").first()).toHaveText(
    "Retired Deploys. Restore it from Map history.",
  );
  await expect(shop.getByRole("status")).toHaveCount(0);
  await expect(region(shop, "Checkout")).toBeVisible();
});

test("Map history is one repository's, from its heading or picked in the log", async ({ page }) => {
  const { edits } = await mockMaps(page, { site: true });
  await openFeatures(page);
  await pick(page, region(page, TOOLS), "Alerts", "Retire area…");
  await page.getByRole("dialog").getByRole("button", { name: "Retire" }).click();
  await expect(region(page, "Alerts")).toHaveCount(0);

  await pick(page, region(page, TOOLS), TOOLS, "Map history");
  await expect(page).toHaveURL(/map=changes&map_repo=acme%2Ftools/);
  const picker = main(page).getByRole("combobox", { name: "Repository" });
  await expect(picker).toHaveValue(TOOLS);
  await expect(picker.locator("option")).toHaveText([SHOP, TOOLS, SITE]);
  const log = main(page).getByRole("list", { name: "Map history" });
  await expect(log).toContainText("Retired Alerts");
  await expect(log).not.toContainText("Checkout");
  // Restored there, into the same repository.
  await page.getByRole("button", { name: "Actions for Alerts", exact: true }).click();
  await page.getByRole("menuitem", { name: "Restore area" }).click();
  await expect(page.getByRole("region", { name: "Retired areas" })).toHaveCount(0);
  await expect(main(page).getByRole("status")).toHaveText("Restored Alerts.");
  expect(edits.at(-1)).toMatchObject({ path: "areas/tools-alerts/restore" });

  // Another's log, kept through a reload; what was said stays with its own.
  await picker.selectOption(SHOP);
  await expect(log).toContainText("Checkout: from the basket to a confirmed order");
  await expect(log).not.toContainText("Alerts");
  await expect(main(page).getByText("Restored Alerts.", { exact: true })).toBeHidden();
  await page.reload();
  await expect(picker).toHaveValue(SHOP);

  // Out of it and in again from the column, on the largest one's.
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await picker.selectOption(SITE);
  await nav.getByRole("button", { name: /^All/ }).click();
  await expect(page).not.toHaveURL(/map/);
  await nav.getByRole("button", { name: "Map history" }).click();
  await expect(picker).toHaveValue(SHOP);
});

test("each repository is viewed from its own branch", async ({ page }) => {
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  const branch = (of: Locator) => of.getByRole("combobox", { name: "Branch" });
  await expect(branch(shop).locator("option").first()).toHaveText("main");
  await expect(branch(tools).locator("option").first()).toHaveText("trunk");
  const asked: (string | null)[][] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.pathname.endsWith("/timeline/areas/features"))
      asked.push([url.searchParams.get("repository"), url.searchParams.get("branch")]);
  });
  await branch(shop).selectOption("grace/loyalty");
  await expect(region(shop, "Not on main yet")).toHaveCount(0);
  await expect(count(region(shop, "Not in an area"))).toHaveText("4");
  await expect(branch(shop)).toHaveValue("grace/loyalty");
  await expect(branch(tools)).toHaveValue("");
  // The other's tree is not read for it.
  expect(asked).toEqual([[SHOP, "grace/loyalty"]]);
  // The address keeps each one's.
  await page.reload();
  await expect(branch(shop)).toHaveValue("grace/loyalty");
  await expect(branch(tools)).toHaveValue("");
  expect(asked).toContainEqual([TOOLS, null]);
  await branch(shop).selectOption("");
  await expect(page).not.toHaveURL(/branch=/);
  await expect(region(shop, "Not on main yet")).toBeVisible();
});

test("a feature's area is its own repository's, whichever repositories are shown", async ({
  page,
}) => {
  const { edits } = await mockMaps(page);
  await openFeatures(page);
  const tools = region(page, TOOLS);
  await heading(region(tools, "Deploys")).click();
  await tools.getByRole("link", { name: "Canary deploys" }).click();
  const areasOf = page.locator(".feature-page").getByRole("navigation", { name: "Areas" });
  await expect(areasOf).toContainText("Area Deploys");
  await featureAction(page, "Set area…");
  const dialog = page.getByRole("dialog", { name: "Set area" });
  await expect(dialog.getByLabel("Area").locator("option")).toHaveText(["Alerts", "Deploys"]);
  await dialog.getByLabel("Area").selectOption({ label: "Alerts" });
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(areasOf).toContainText("Area Alerts · Set by a person");
  expect(edits).toEqual([
    {
      method: "PATCH",
      path: "features/feature-canary-deploys",
      body: { area_id: "tools-alerts" },
    },
  ]);
  // Back to its area in the tree, its repository opened to it.
  await page.keyboard.press("Escape");
  await heading(tools).click();
  await expect(region(tools, "Alerts")).toHaveCount(0);
  await page.goForward();
  await areasOf.getByRole("button", { name: "Alerts" }).click();
  await expect(region(tools, "Alerts").getByRole("link", { name: "Canary deploys" })).toBeVisible();

  // Of a repository that is not shown, its areas are read for it.
  await openFeatures(page, `?page=features&repo=${encodeURIComponent(TOOLS)}`);
  await page.goto(
    new URL(
      `?page=features&repo=${encodeURIComponent(TOOLS)}&feature=feature-partial-refunds`,
      page.url(),
    ).toString(),
  );
  await expect(areasOf).toContainText("Area Checkout › Payments");
  expect(await featureActions(page)).toContain("Set area…");
  await areasOf.getByRole("button", { name: "Payments" }).click();
  await expect(page).toHaveURL(/repo=acme%2Fshop/);
  // At the area, opened with the one it sits in.
  await expect(heading(region(page, "Payments"))).toHaveAttribute("aria-expanded", "true");
  await expect(heading(region(page, "Payments"))).toBeInViewport({ ratio: 1 });
  await expect(
    region(page, "Payments").getByRole("link", { name: "Partial refunds" }),
  ).toBeVisible();
  // The others are as folded as on any first look.
  await expect(heading(region(page, "Accounts"))).toHaveAttribute("aria-expanded", "false");
});

test("what is folded by hand opens on what matched, and is folded again after", async ({
  page,
}) => {
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  const expanded = (of: Locator, is: boolean) =>
    expect(heading(of)).toHaveAttribute("aria-expanded", String(is));
  // An area opened and folded again, then its repository.
  await heading(region(shop, "Checkout")).click();
  await heading(region(shop, "Checkout")).click();
  await heading(region(tools, "Deploys")).click();
  await heading(shop).click();
  await expanded(shop, false);

  const search = page.getByRole("searchbox", { name: "Search changes" });
  await search.fill("ca");
  await expect(count(shop)).toHaveText("1");
  const match = shop.getByRole("link", { name: "Card retry after a decline" });
  await expect(match).toBeVisible();
  await expect(tools.getByRole("link", { name: "Canary deploys" })).toBeVisible();
  // Folded under the search, it holds while that stands, over another order too.
  await heading(shop).click();
  await expanded(shop, false);
  await page.getByRole("combobox", { name: "Sort" }).selectOption("title");
  await expect(page).toHaveURL(/sort=title/);
  await expanded(shop, false);
  // Another search opens on what it matched.
  await search.fill("card");
  await expect(match).toBeVisible();
  // Without one, the tree is as it was left before.
  await search.fill("");
  await expect(count(shop)).toHaveText("19");
  await expanded(shop, false);
  await expanded(region(tools, "Deploys"), true);
  await expanded(region(tools, "Alerts"), false);

  // A view and a person do as a search does.
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await nav.getByRole("button", { name: /^In progress/ }).click();
  await expect(shop.getByRole("link", { name: "One-page checkout" })).toBeVisible();
  await nav.getByRole("button", { name: /^All/ }).click();
  await expanded(shop, false);
  await nav.getByRole("button", { name: /^Ada Lovelace/ }).click();
  await expect(shop.getByRole("link", { name: "One-page checkout" })).toBeVisible();
});

test("the page is not one repository's until it is known which have changes", async ({ page }) => {
  await mockMaps(page, { site: true });
  // One has areas, the other features only, which the tree says. The counts
  // never answer.
  let tree = Promise.withResolvers<void>();
  await page.route("**/api/timeline/facets**", () => {});
  await page.route("**/api/timeline/areas/features?*", async (route) => {
    await tree.promise;
    await route.fallback();
  });
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeAttached();
  const unclaimed = async () => {
    await expect(main(page).getByText("Loading changes…")).toBeVisible();
    await expect(page.getByRole("button", { name: "New area" })).toHaveCount(0);
    await expect(page.locator(".features-filters").getByLabel("Branch")).toHaveCount(0);
  };
  const open = async (more = "") => {
    // The areas are read, as the tree is asked for after them.
    const asked = page.waitForRequest(/areas\/features\?/);
    await page.goto(
      new URL(`?page=features&repo=${SHOP}&repo=${SITE}${more}`, page.url()).toString(),
    );
    await asked;
  };
  await open();
  await unclaimed();
  tree.resolve();
  // Not narrowed, the tree is enough.
  await expect.poll(() => repositoryNames(page), { timeout: 2000 }).toEqual([SHOP, SITE]);
  await expect(page.getByRole("button", { name: "New area" })).toHaveCount(0);

  // Narrowed, it leaves out what did not match: the counts are waited for,
  // but not forever.
  tree = Promise.withResolvers<void>();
  await open("&q=card");
  const read = page.waitForResponse(/areas\/features\?/);
  tree.resolve();
  await read;
  await unclaimed();
  await expect(region(page, "Payments")).toBeVisible();
});

test("a form being filled in stays, whatever is folded or searched for", async ({ page }) => {
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  const search = page.getByRole("searchbox", { name: "Search changes" });
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await heading(shop).click();
  await search.fill("card");
  await pick(page, shop, "Payments", "Edit area");
  const name = shop.getByRole("form", { name: "Edit Payments" }).getByLabel("Name");
  await name.fill("Paying");
  const kept = async () => {
    await expect(name).toBeVisible();
    await expect(name).toHaveValue("Paying");
  };
  // Cleared, the repository folded before stays open to the form.
  await search.fill("");
  await expect(count(shop)).toHaveText("19");
  await kept();
  // Its headings do not fold over it.
  await heading(region(shop, "Checkout")).click();
  await kept();
  // Of another's match, of nothing, and back again.
  await search.fill("canary");
  await expect(count(tools)).toHaveText("1");
  await kept();
  await expect(shop).not.toContainText("None of the changes has its code under these paths yet.");
  await search.fill("nothing at all");
  await expect(tools).toHaveCount(0);
  await expect(count(region(shop, "Payments"))).toHaveText("0");
  await kept();
  await search.fill("");
  await expect(count(shop)).toHaveText("19");
  await kept();
  await nav.getByRole("button", { name: /^In progress/ }).click();
  await expect(count(tools)).toHaveText("2");
  await kept();
  await nav.getByRole("button", { name: /^All/ }).click();
  await nav.getByRole("button", { name: /^Ada Lovelace/ }).click();
  await expect(page).toHaveURL(/person=/);
  await kept();
  await nav.getByRole("button", { name: /^Ada Lovelace/ }).click();
  await expect(page).not.toHaveURL(/person=/);
  // Closed, the tree is as it was folded.
  await shop.getByRole("button", { name: "Cancel" }).click();
  await expect(heading(shop)).toHaveAttribute("aria-expanded", "false");

  // A new area's, in a repository where nothing matches.
  await pick(page, tools, TOOLS, "New area");
  const made = tools.getByRole("form", { name: "New area" }).getByLabel("Name");
  await made.fill("Backups");
  await search.fill("card");
  await expect(count(shop)).toHaveText("1");
  await expect(made).toBeVisible();
  await expect(made).toHaveValue("Backups");
  await tools.getByRole("button", { name: "Cancel" }).click();
  await expect(tools).toHaveCount(0);
});

test("typing a search again keeps the focus in its box", async ({ page }) => {
  await mockMaps(page);
  await openFeatures(page);
  const search = page.getByRole("searchbox", { name: "Search changes" });
  await search.fill("card");
  const payments = region(page, "Payments");
  await expect(payments.getByRole("link", { name: "Card retry after a decline" })).toBeVisible();
  // Its heading becomes the keys' row, gone from the list once folded away.
  await heading(payments).click();
  await search.fill("");
  await expect(count(region(page, SHOP))).toHaveText("19");
  await search.pressSequentially("card", { delay: 150 });
  await expect(search).toBeFocused();
  await expect(search).toHaveValue("card");
});

test("a branch picked keeps that of a repository that could not be read or is not shown", async ({
  page,
}) => {
  const { failing } = await mockMaps(page);
  const branches = () => new URL(page.url()).searchParams.getAll("branch");
  failing.areas.add(TOOLS);
  await openFeatures(page, `?page=features&branch=${TOOLS}:ada/canary`);
  await region(page, SHOP).getByRole("combobox", { name: "Branch" }).selectOption("grace/loyalty");
  await expect.poll(branches).toEqual([`${TOOLS}:ada/canary`, `${SHOP}:grace/loyalty`]);

  failing.areas.clear();
  await openFeatures(page, `?page=features&repo=${SHOP}&branch=${TOOLS}:ada/canary`);
  const branch = page.locator(".features-filters").getByLabel("Branch");
  await branch.selectOption("grace/loyalty");
  await expect.poll(branches).toEqual([`${TOOLS}:ada/canary`, `${SHOP}:grace/loyalty`]);
  await expect(branch).toHaveValue("grace/loyalty");
});

test("a new area being written is not dropped for another repository's", async ({ page }) => {
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  await pick(page, shop, SHOP, "New area");
  const name = shop.getByRole("form", { name: "New area" }).getByLabel("Name");
  await name.fill("Returns");
  const more = tools.getByRole("button", { name: `Actions for ${TOOLS}`, exact: true });
  await more.evaluate((element) => element.scrollIntoView({ block: "center" }));
  await page.waitForTimeout(100);
  await more.click();
  await expect(page.getByRole("menuitem", { name: "New area" })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(name).toHaveValue("Returns");
  await shop.getByRole("button", { name: "Cancel" }).click();
  await pick(page, tools, TOOLS, "New area");
  await expect(tools.getByRole("form", { name: "New area" })).toBeVisible();
});

test("Show more of a repository without areas lists its changes of every branch", async ({
  page,
}) => {
  const titles = (name: string, many: number) =>
    Array.from({ length: many }, (_, index) => `${name} ${index + 1}`);
  await mockMaps(page, {
    site: true,
    map: {
      ...MAP,
      [SITE]: [
        ["", "", "", titles("Page", 7)],
        ["pending", "", "", titles("Draft", 8)],
      ],
    },
  });
  await openFeatures(page);
  const site = region(page, SITE);
  await expect(count(site)).toHaveText("15");
  await heading(site).click();
  await expect(site.locator("li[data-row-id]")).toHaveCount(10);
  await site.getByRole("button", { name: "Show 5 more" }).click();
  await expect(site.locator("li[data-row-id]")).toHaveCount(15);
  await expect(site.getByRole("link", { name: "Draft 8" })).toBeVisible();
  await expect(site.getByRole("button", { name: /more$/ })).toHaveCount(0);
});

test("Show more reads the rest of one area of one repository", async ({ page }) => {
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  const asked: [string | null, string[]][] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.pathname.endsWith("/timeline/areas/features"))
      asked.push([url.searchParams.get("repository"), url.searchParams.getAll("open")]);
  });
  const checkout = region(shop, "Checkout");
  await heading(checkout).click();
  await checkout.getByRole("button", { name: "Show 1 more" }).click();
  await expect(checkout.getByRole("link", { name: "Guest checkout" })).toBeVisible();
  expect(asked).toEqual([[SHOP, ["shop-checkout"]]]);
  // Read again after an edit, each is asked for its own.
  await pick(page, tools, "Alerts", "Retire area…");
  await page.getByRole("dialog").getByRole("button", { name: "Retire" }).click();
  await expect(region(tools, "Alerts")).toHaveCount(0);
  expect(asked.slice(1)).toEqual([
    [SHOP, ["shop-checkout"]],
    [TOOLS, []],
  ]);
});

for (const beside of [false, true])
  test(`the filter menu opens under its button${beside ? " beside the session panel" : ""}`, async ({
    page,
  }) => {
    await mockMaps(page);
    await page.setViewportSize({ width: beside ? 1024 : 1280, height: 800 });
    await openFeatures(page);
    if (beside) {
      await page.keyboard.press("Control+`");
      await expect(page.locator("section.session-panel")).toBeVisible();
      await page.waitForTimeout(400);
    }
    const button = page.locator(".features-filters .filter-menu > summary");
    await button.click();
    const menu = page.locator(".features-filters .filter-menu-panel");
    await expect(menu).toBeInViewport({ ratio: 1 });
    const [at, box] = [(await button.boundingBox())!, (await menu.boundingBox())!];
    expect(Math.abs(box.y - (at.y + at.height))).toBeLessThan(12);
    // An edge of it is on the button's, or it is moved to stay on screen.
    const edges = [box.x - at.x, box.x + box.width - (at.x + at.width), box.x - 8];
    expect(Math.min(...edges.map(Math.abs))).toBeLessThan(4);
  });

test("a repository that cannot be read leaves the others' map", async ({ page }) => {
  const { failing } = await mockMaps(page);
  failing.areas.add(TOOLS);
  failing.tree.add(TOOLS);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  await expect(region(shop, "Checkout")).toBeVisible();
  await expect(main(page).getByRole("alert")).toHaveCount(1);
  await expect(tools.getByRole("alert")).toContainText("Couldn't read this repository's areas.");
  failing.areas.clear();
  failing.tree.clear();
  await tools.getByRole("button", { name: "Retry" }).click();
  await expect(region(tools, "Deploys")).toBeVisible();
  await expect(main(page).getByRole("alert")).toHaveCount(0);

  // Only its features unread at first, nothing is said to be old.
  failing.tree.add(TOOLS);
  await openFeatures(page);
  await expect(tools.getByRole("alert")).toContainText("Couldn't read this repository's changes.");
  await expect(tools.getByRole("alert")).not.toContainText("out of date");
  failing.tree.clear();
  await tools.getByRole("button", { name: "Retry" }).click();
  await expect(region(tools, "Deploys")).toBeVisible();

  // Failing later, the features it had stay, said to be old.
  failing.tree.add(SHOP);
  await pick(page, tools, "Alerts", "Retire area…");
  await page.getByRole("dialog").getByRole("button", { name: "Retire" }).click();
  await expect(shop.getByRole("alert")).toContainText("They may be out of date.");
  await expect(region(shop, "Checkout")).toBeVisible();
  await expect(region(tools, "Alerts")).toHaveCount(0);

  // As a list, which one it was is said at the top.
  failing.areas.add(TOOLS);
  await openFeatures(page, "?page=features&view=all&layout=list");
  await expect(main(page).getByRole("alert")).toContainText(
    "Couldn't read the areas of acme/tools.",
  );
});

test("beside the session panel the views stack over the list, which keeps a readable width", async ({
  page,
}) => {
  await mockMaps(page);
  await page.setViewportSize({ width: 1024, height: 800 });
  await openFeatures(page);
  const nav = page.getByRole("navigation", { name: "Views and people" });
  const boxes = async () => ({
    nav: (await nav.boundingBox())!,
    list: (await main(page).boundingBox())!,
  });
  // On its own, side by side.
  const wide = await boxes();
  expect(wide.list.x).toBeGreaterThanOrEqual(wide.nav.x + wide.nav.width - 1);
  await page.keyboard.press("Control+`");
  const panel = page.locator("section.session-panel");
  await expect(panel).toBeVisible();
  await expect
    .poll(async () => {
      const { nav: views, list } = await boxes();
      return list.y >= views.y + views.height - 1 && list.width;
    })
    .toBeGreaterThan(300);
  // The views, the people and Map history, a row each.
  expect((await boxes()).nav.height).toBeLessThan(160);
  await heading(region(page, "Checkout")).click();
  const title = main(page).getByRole("link", { name: "Saved delivery addresses" });
  expect((await title.boundingBox())!.width).toBeGreaterThan(120);
  expect(await main(page).evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(
    true,
  );
});

test("the headings of several repositories fit a phone", async ({ page }) => {
  await mockMaps(page, { site: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await openFeatures(page);
  expect(await main(page).evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(
    true,
  );
  for (const name of [SHOP, TOOLS]) {
    const more = region(page, name).getByRole("button", { name: `Actions for ${name}` });
    await more.scrollIntoViewIfNeeded();
    await expect(more).toBeInViewport({ ratio: 1 });
    // Its name stays on one line, beside its ⋯.
    expect((await heading(region(page, name)).boundingBox())!.height).toBeLessThan(60);
  }
});

// Pictures and a walkthrough for a pull request, on request (AREA_EVIDENCE
// names the directory, relative to oss/app).
const evidence = process.env.AREA_EVIDENCE ?? "";
test("evidence: the maps of several repositories, and a walkthrough", async ({ browser }) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  for (const [name, width, height, scheme] of [
    ["1280-light", 1280, 900, "light"],
    ["1280-dark", 1280, 900, "dark"],
    ["1024-light", 1024, 800, "light"],
    ["390-light", 390, 844, "light"],
  ] as const) {
    const context = await browser.newContext({ viewport: { width, height }, colorScheme: scheme });
    const page = await context.newPage();
    await mockMaps(page, { site: true });
    await openFeatures(page);
    const shot = (what: string) =>
      page.screenshot({ path: `${evidence}/${what}-${name}.png`, animations: "disabled" });
    await shot("maps-folded");
    await heading(region(page, "Deploys")).click();
    await heading(region(page, SITE)).click();
    // The second map from its heading on, clear of the filters.
    await main(page).evaluate((list) => {
      const bar = list.querySelector<HTMLElement>(".features-filters")!.offsetHeight;
      const second = list.querySelectorAll("section.features-repository")[1]!;
      list.scrollTop += second.getBoundingClientRect().top - list.getBoundingClientRect().top - bar;
    });
    await page.mouse.move(2, 2);
    await shot("maps-open");
    if (name === "1024-light") {
      await openFeatures(page);
      await page.keyboard.press("Control+`");
      await expect(page.locator("section.session-panel")).toBeVisible();
      await heading(region(page, "Checkout")).click();
      await main(page).evaluate((list) => list.scrollTo(0, 60));
      await page.mouse.move(2, 2);
      await page.waitForTimeout(400);
      await shot("session-panel");
    }
    if (width === 1280) {
      await pick(page, region(page, TOOLS), TOOLS, "Map history");
      await expect(main(page).getByRole("list", { name: "Map history" })).toBeVisible();
      await page.mouse.move(2, 2);
      await shot("map-changes");
    }
    await context.close();
  }
  const size = { width: 1280, height: 800 };
  const context = await browser.newContext({
    viewport: size,
    recordVideo: { dir: `${evidence}/video`, size },
  });
  const page = await context.newPage();
  const pause = (ms = 1000) => page.waitForTimeout(ms);
  await mockMaps(page);
  await openFeatures(page);
  const [shop, tools] = [region(page, SHOP), region(page, TOOLS)];
  await pause(1500);
  // The first map, then the keys into the second.
  await heading(region(shop, "Checkout")).click();
  await pause();
  await heading(region(shop, "Payments")).click();
  await pause(1500);
  for (const key of ["g", "Enter", "j", "j", "Enter"]) {
    await page.keyboard.press(key);
    await pause(700);
  }
  await pause();
  // An area of the second map, edited.
  await pick(page, tools, "Alerts", "Edit area");
  await pause();
  await tools.getByLabel("Name").fill("");
  await tools.getByLabel("Name").pressSequentially("Incidents", { delay: 70 });
  await pause();
  await tools.getByRole("button", { name: "Save" }).click();
  await expect(region(tools, "Incidents").getByRole("status")).toBeVisible();
  await pause(1500);
  // A search over both, the first still folded, opens on what matched.
  const search = page.getByRole("searchbox", { name: "Search changes" });
  await search.pressSequentially("ca", { delay: 250 });
  await pause(1800);
  await search.fill("");
  await pause();
  // The change log of each.
  await pick(page, tools, TOOLS, "Map history");
  await pause(1800);
  await main(page).getByRole("combobox", { name: "Repository" }).selectOption(SHOP);
  await pause(1800);
  await context.close();
});
