import { expect, test, type Page } from "@playwright/test";
import { launchURL } from "./inbox-helpers";

// The Review units setting on a repository's Reviews page. The repository's
// settings are answered here, not saved in the fixture, so turning groupings
// off removes none of the fixture's units for the specs that follow.
// UNITS_SETTING_SHOTS=<dir> also writes the section with Linear disconnected,
// connected and every grouping off, light and dark, wide and narrow.

const SHOTS = process.env.UNITS_SETTING_SHOTS ?? "";
// UNITS_SETTING_VIDEO=1 records each test, for a pull request's walkthrough.
test.use({ video: process.env.UNITS_SETTING_VIDEO ? "on" : "off" });
const GROUPINGS = ["Agent sessions", "Features", "Linear issues", "Linear projects", "Sprints"];
const OFF_BY_DEFAULT = ["Features", "Sprints"];

test.afterEach(async ({ page }) => {
  await page.unrouteAll({ behavior: "ignoreErrors" });
});

/** Answers acme/demo's settings from `stored`, which each save replaces as
 *  the daemon does, and Linear's connection from `linear`. */
async function serve(
  page: Page,
  stored: { unit_scopers?: string[] },
  linear: { state: string; message?: string; account?: string },
) {
  await page.route("**/api/integrations", (route) =>
    route.fulfill({ json: [{ id: "linear", name: "Linear", ...linear }] }),
  );
  await page.route("**/api/repositories", async (route) => {
    const response = await route.fetch();
    const rows = (await response.json()) as {
      repository: string;
      settings: object;
      clones: { settings: object }[];
    }[];
    for (const row of rows) {
      if (row.repository !== "acme/demo") continue;
      row.settings = { ...row.settings, ...stored };
      for (const clone of row.clones) clone.settings = { ...clone.settings, ...stored };
    }
    await route.fulfill({ response, json: rows });
  });
  await page.route("**/api/repositories/acme/demo/settings", async (route) => {
    const body = route.request().postDataJSON() as { unit_scopers?: string[] };
    if (body.unit_scopers) stored.unit_scopers = body.unit_scopers;
    await route.fulfill({ json: stored });
  });
}

async function open(page: Page) {
  await page.goto(await launchURL());
  await expect(page.locator("main").first()).toBeVisible();
  await page.goto(
    `${new URL(page.url()).pathname}?page=repositories&repository=acme%2Fdemo&section=reviews`,
  );
  await expect(page.getByRole("heading", { name: "Review units" })).toBeVisible();
}

const units = (page: Page) => page.getByRole("group", { name: "Review units" });
const grouping = (page: Page, name: string) => page.getByRole("switch", { name, exact: true });

async function shoot(page: Page, name: string) {
  if (!SHOTS) return;
  const section = page.locator("section[aria-labelledby=repository-reviews-heading]");
  for (const width of [1280, 420]) {
    await page.setViewportSize({ width, height: width < 600 ? 2400 : 1400 });
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await section.screenshot({
        path: `${SHOTS}/${name}-${width < 600 ? "narrow" : "wide"}-${scheme}.png`,
        animations: "disabled",
      });
    }
  }
  await page.setViewportSize({ width: 1280, height: 900 });
}

test("the groupings are switches under a heading that persist, and all off says what that means", async ({
  page,
}) => {
  const stored: { unit_scopers?: string[] } = {};
  await serve(page, stored, { state: "connected", account: "ada@example.com" });
  await open(page);
  // Each grouping says what it groups; the heading explains how they overlap.
  // Sprints and features are off by default.
  for (const name of GROUPINGS)
    if (OFF_BY_DEFAULT.includes(name)) await expect(grouping(page, name)).not.toBeChecked();
    else await expect(grouping(page, name)).toBeChecked();
  await expect(units(page)).toHaveAccessibleDescription(/baum shows one per piece of work/);
  await expect(page.getByText("Connect Linear")).toHaveCount(0);
  await shoot(page, "units-connected");

  await grouping(page, "Features").click();
  await expect
    .poll(() => stored.unit_scopers)
    .toEqual(["session", "feature", "linear_issue", "linear_project"]);
  await page.reload();
  await expect(grouping(page, "Features")).toBeChecked();
  await expect(grouping(page, "Sprints")).not.toBeChecked();

  // Every grouping off is allowed, with a line saying what it means.
  const none = page.locator("#repository-units-none");
  await expect(none).toHaveText("");
  for (const name of GROUPINGS.filter((n) => n !== "Sprints")) await grouping(page, name).click();
  await expect.poll(() => stored.unit_scopers).toEqual([]);
  await expect(none).toHaveText(
    "With every grouping off, only stacks and groups you make are units.",
  );
  await expect(page.getByLabel("Sprint length")).toHaveCount(0);
  await shoot(page, "units-all-off");
  await page.reload();
  for (const name of GROUPINGS) await expect(grouping(page, name)).not.toBeChecked();
  await expect(none).not.toHaveText("");

  await grouping(page, "Sprints").click();
  await expect(none).toHaveText("");
  await expect.poll(() => stored.unit_scopers).toEqual(["time_window"]);
});

// The notice's text and button per Linear state are pinned in
// settings-repositories.test.tsx; here, where it sits and that Try again
// reads the connection again.
test("the Linear notice sits under the Linear rows and goes once neither is on", async ({
  page,
}) => {
  await serve(page, {}, { state: "disconnected" });
  await open(page);
  const notice = units(page).getByRole("status");
  await expect(notice.getByRole("button", { name: "Connect Linear" })).toBeVisible();
  const order = await units(page)
    .locator(".settings-row-label, .local-notice")
    .evaluateAll((els) =>
      els.map((el) => (el.classList.contains("local-notice") ? "notice" : el.textContent)),
    );
  expect(order.slice(3, 6)).toEqual(["Linear projects", "notice", "Sprints"]);
  await shoot(page, "units-disconnected");
  await grouping(page, "Linear issues").click();
  await expect(notice).toBeVisible();
  await grouping(page, "Linear projects").click();
  await expect(notice).toHaveCount(0);
});

test("Try again reads Linear's connection again once the credential store is unlocked", async ({
  page,
}) => {
  const linear: { state: string; message?: string } = {
    state: "unavailable",
    message: "Unlock your operating system credential store and try again.",
  };
  await serve(page, {}, linear);
  await open(page);
  const notice = units(page).getByRole("status");
  await expect(notice).toContainText("Unlock your operating system credential store");
  await expect(notice.getByRole("button", { name: "Connect Linear" })).toHaveCount(0);
  linear.state = "connected";
  delete linear.message;
  await notice.getByRole("button", { name: "Try again" }).click();
  await expect(notice).toHaveCount(0);
});

// Settings › Reviews lists every repository's groupings and changes them
// with the repository page's switches: a change in either shows in the other
// without a reload.
test("Settings and the repository page change the same groupings and stay in step", async ({
  page,
}) => {
  const stored: { unit_scopers?: string[] } = {};
  await serve(page, stored, { state: "connected", account: "ada@example.com" });
  await page.goto(await launchURL());
  await expect(page.locator("main").first()).toBeVisible();
  await page.goto(`${new URL(page.url()).pathname}?page=settings&section=reviews`);
  const section = page.locator("section[aria-labelledby=settings-review-units-heading]");
  await expect(section.getByRole("heading", { name: "Review units" })).toBeVisible();
  const row = section.locator(".settings-units-repository").filter({
    has: page.getByRole("link", { name: "acme/demo", exact: true }),
  });
  await expect(row).toContainText("Agent sessions, Linear issues, Linear projects");
  const change = row.getByRole("button", { name: /review units of acme\/demo/ });
  await change.click();
  await expect(change).toHaveAttribute("aria-expanded", "true");
  const switches = row.getByRole("group", { name: "Review units of acme/demo" });
  await switches.getByRole("switch", { name: "Features", exact: true }).click();
  await expect
    .poll(() => stored.unit_scopers)
    .toEqual(["session", "feature", "linear_issue", "linear_project"]);
  await expect(row).toContainText("Agent sessions, Features, Linear issues, Linear projects");

  // Its page shows the change, reached by the row's link without a reload.
  const loads: string[] = [];
  page.on("load", () => loads.push(page.url()));
  await row.getByRole("link", { name: "acme/demo", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Review units" })).toBeVisible();
  await expect(grouping(page, "Features")).toBeChecked();
  // And the reverse: a change on the page shows back in Settings.
  await grouping(page, "Agent sessions").click();
  await expect
    .poll(() => stored.unit_scopers)
    .toEqual(["feature", "linear_issue", "linear_project"]);
  await page.goBack();
  await expect(row).toContainText("Features, Linear issues, Linear projects");
  await expect(row).not.toContainText("Agent sessions");
  expect(loads).toEqual([]);
});
