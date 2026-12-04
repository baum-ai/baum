import { expect, test, type Page } from "@playwright/test";
import { launchURL } from "./inbox-helpers";

// The Review units setting on a repository's Reviews page. The repository's
// settings are answered here, not saved in the fixture, so turning groupings
// off removes none of the fixture's units for the specs that follow.
// UNITS_SETTING_SHOTS=<dir> also writes the section with Linear disconnected,
// connected and every grouping off, light and dark, wide and narrow.

const SHOTS = process.env.UNITS_SETTING_SHOTS ?? "";
const GROUPINGS = ["Agent sessions", "Features", "Linear issues", "Linear projects", "Sprints"];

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
  for (const name of GROUPINGS) await expect(grouping(page, name)).toBeChecked();
  await expect(page.getByText("baum shows one unit per piece of work")).toBeVisible();
  await expect(units(page)).toContainText("features baum found in the repository's history", {
    ignoreCase: true,
  });
  await expect(units(page)).not.toContainText("feature log");
  await expect(page.getByText("Connect Linear")).toHaveCount(0);
  await shoot(page, "units-connected");

  await grouping(page, "Features").click();
  await expect
    .poll(() => stored.unit_scopers)
    .toEqual(["session", "linear_issue", "linear_project", "time_window"]);
  await page.reload();
  await expect(grouping(page, "Features")).not.toBeChecked();
  await expect(grouping(page, "Agent sessions")).toBeChecked();

  // Every grouping off is allowed, with a line saying what it means.
  const none = page.locator("#repository-units-none");
  await expect(none).toHaveCount(0);
  for (const name of GROUPINGS.filter((n) => n !== "Features")) await grouping(page, name).click();
  await expect.poll(() => stored.unit_scopers).toEqual([]);
  await expect(none).toHaveText(/no units for this repository.*Stacks and groups you make/);
  await expect(page.getByLabel("Sprint length")).toHaveCount(0);
  await shoot(page, "units-all-off");
  await page.reload();
  for (const name of GROUPINGS) await expect(grouping(page, name)).not.toBeChecked();
  await expect(none).toBeVisible();

  await grouping(page, "Sprints").click();
  await expect(none).toHaveCount(0);
  await expect.poll(() => stored.unit_scopers).toEqual(["time_window"]);
});

const linearStates: {
  state: string;
  message?: string;
  text: RegExp;
  button: string | null;
}[] = [
  {
    state: "disconnected",
    text: /^Linear issues and Linear projects make no units until Linear is connected\.$/,
    button: "Connect Linear",
  },
  {
    state: "reconnect",
    text: /^Linear needs you to sign in again\. Linear issues/,
    button: "Reconnect Linear",
  },
  { state: "pending", text: /^Finish signing in to Linear in your browser\.$/, button: null },
  {
    state: "unconfigured",
    message: "Configure the Linear OAuth application to connect.",
    text: /^Configure the Linear OAuth application to connect\. Linear issues/,
    button: null,
  },
  {
    state: "unavailable",
    message: "Unlock your operating system credential store and try again.",
    text: /^Unlock your operating system credential store and try again\. Linear issues/,
    button: "Try again",
  },
];

for (const { state, message, text, button } of linearStates) {
  test(`with Linear ${state}, the Linear groupings say what they need`, async ({ page }) => {
    await serve(page, {}, { state, message });
    await open(page);
    // The notice sits with the Linear rows, inside the groupings' panel.
    const notice = units(page).getByRole("status");
    await expect(notice.locator("p")).toHaveText(text);
    await expect(notice.getByRole("button")).toHaveText(button ? [button] : []);
    const order = await units(page)
      .locator(".settings-row-label, .local-notice")
      .evaluateAll((els) =>
        els.map((el) => (el.classList.contains("local-notice") ? "notice" : el.textContent)),
      );
    expect(order.slice(3, 6)).toEqual(["Linear projects", "notice", "Sprints"]);
    if (state === "disconnected") {
      await shoot(page, "units-disconnected");
      // Gone once neither Linear grouping is on.
      await grouping(page, "Linear issues").click();
      await expect(notice).toBeVisible();
      await grouping(page, "Linear projects").click();
      await expect(notice).toHaveCount(0);
    }
  });
}
