import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { pickFromColumn } from "./feature-directory";

// The fixture daemon publishes its launch URL in its credential file.
async function launchURL(): Promise<string> {
  for (let attempt = 0; attempt < 100; attempt++) {
    try {
      const path = join(process.env.BAUM_APP_STATE_DIR ?? "", "credential.json");
      const { url } = JSON.parse(await readFile(path, "utf8"));
      if (typeof url === "string") return url;
    } catch {
      // Not written yet.
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error("the daemon did not publish its credential");
}

test("a local feature opens on its own page, leading with its key decisions", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 1000 });
  await page.goto(await launchURL());
  await page.getByRole("link", { name: "Changes", exact: true }).click();
  // In progress is the default view.
  const views = page.getByRole("navigation", { name: "Views and people" });
  await expect(views.getByRole("button", { name: /^In progress/ })).toHaveAttribute(
    "aria-current",
    "page",
  );
  const list = page.locator(".features-main");
  await list.getByRole("link", { name: "Local decision log" }).click();
  await expect(page).toHaveURL(
    /page=features.*feature=feature-local|feature=feature-local.*page=features/,
  );
  const feature = page.locator(".feature-page");
  const keys = feature.getByRole("list", { name: "Key decisions" });
  const card = keys.locator('[data-key-decision="dec-local"]');
  await expect(card).not.toContainText("Sync the hosted log down");
  await card.getByRole("button", { name: /Serve the Timeline from the daemon/ }).click();
  await expect(card).toContainText("Sync the hosted log down");
  await expect(card).toContainText("Captured decisions stay on this computer");
  await expect(card).toContainText("internal/decisionlog/timeline.go");
  // The prompt it cites, from the transcript on this computer, masked.
  await card.getByRole("button", { name: "Show prompt" }).click();
  await expect(card).toContainText("Serve the Timeline from the daemon's own store; ask");
  await expect(card).not.toContainText("ada.lovelace@example.com");
  // The session opens at the cited turn, though no tracker lists it.
  await card.getByRole("button", { name: "Open session at turn 1" }).click();
  const transcript = card.getByRole("region", { name: "Transcript" });
  await expect(transcript).toContainText(
    "Draw it with the review viewer's decision log components.",
  );
  await expect(transcript).not.toContainText("ada.lovelace@example.com");
  // The card's actions stay on one row, the transcript below them.
  const tops = await card
    .locator("[data-key-actions] > button, [data-key-actions] > div > button")
    .evaluateAll((buttons) => buttons.map((button) => button.getBoundingClientRect().top));
  expect(tops).toHaveLength(2);
  expect(Math.abs(tops[0]! - tops[1]!)).toBeLessThan(2);
  // On the page itself, Escape closes the open session, not the transcript's
  // own disclosures, and stays on the page.
  await feature.getByRole("heading", { level: 1 }).focus();
  await page.keyboard.press("Escape");
  await expect(card.getByRole("button", { name: "Open session at turn 1" })).toBeVisible();
  await expect(page).toHaveURL(/feature=feature-local/);
  // j and k step through the key decisions, newest first, from the open one.
  const focused = keys.locator("[data-focused]");
  await page.keyboard.press("k");
  await expect(focused).toContainText("Draw it with the review viewer");
  await page.keyboard.press("j");
  await expect(focused).toContainText("Serve the Timeline from the daemon");
  // Escape from a control on the page closes the open prompt, then the
  // decision, its row keeping the focus.
  await feature.getByRole("tab", { name: "Overview" }).focus();
  await page.keyboard.press("Escape");
  await expect(card.getByRole("button", { name: "Show prompt" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page).not.toHaveURL(/open=/);
  await expect(focused.locator("[data-row-link]")).toBeFocused();
  // Its pull requests, with their decisions, and its history have tabs.
  await feature.getByRole("tab", { name: "Pull requests" }).click();
  await feature.getByRole("button", { name: /#12 Serve the decision log locally/ }).click();
  await expect(feature).toContainText("Adds the local Timeline API and page.");
  await feature.getByRole("tab", { name: "History" }).click();
  const history = feature.getByRole("list", { name: "History" });
  await expect(history).toContainText("Serve the decision log locally");
  // The session behind its pull requests' decisions is in its history too.
  await expect(history).toContainText("Session");
  await page.keyboard.press("Escape");
  await expect(feature).toHaveCount(0);
});

test("a feature's page goes back to its view, and a merged one names its successor", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  const base = page.url().split("?")[0]!;
  await page.goto(`${base}?page=features&view=all&sort=title`);
  const list = page.locator(".features-main");
  await list.getByRole("link", { name: "Keyword search over decisions" }).click();
  await expect(page.locator(".feature-page")).toContainText("Match keywords with SQLite FTS5");
  // Its session without a pull request sits in its history, on its day.
  await page.locator(".feature-page").getByRole("tab", { name: "History" }).click();
  await expect(page.locator(".feature-page").getByRole("list", { name: "History" })).toContainText(
    "Session",
  );
  await page.getByRole("link", { name: "Back to All" }).click();
  await expect(page.locator(".feature-page")).toHaveCount(0);
  await expect(page).toHaveURL(/view=all&sort=title/);
  await expect(list.getByRole("link", { name: "Keyword search over decisions" })).toBeVisible();
  // A feature merged into another says so and links to it.
  await page.goto(`${base}?page=features&feature=feature-search-early`);
  const merged = page.locator(".feature-page");
  await expect(merged).toContainText("This change was merged into another.");
  await merged.getByRole("link", { name: "Open Keyword search over decisions" }).click();
  await expect(page).toHaveURL(/feature=feature-search(&|$)/);
});

test("the views, search and an old Timeline address", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  const base = page.url().split("?")[0]!;
  // An old address still opens the page, with its filters.
  await page.goto(`${base}?page=timeline&repo=acme%2Fdemo&view=all`);
  await expect(page).toHaveURL(/page=features/);
  await expect(page).toHaveURL(/view=all/);
  const list = page.locator(".features-main");
  await expect(list.getByRole("link", { name: "Codex session capture" })).toBeVisible();
  const views = page.getByRole("navigation", { name: "Views and people" });
  await pickFromColumn(page, "Add view", "Shipped recently");
  await expect(page).toHaveURL(/view=shipped_recent/);
  await expect(list.getByRole("link", { name: "Markdown export" })).toBeVisible();
  await expect(list.getByRole("link", { name: "Codex session capture" })).toHaveCount(0);
  await pickFromColumn(page, "Add view", "Shipped earlier");
  await expect(list.getByRole("link", { name: "Codex session capture" })).toBeVisible();
  await views.getByRole("button", { name: /^All/ }).click();
  await page.getByRole("searchbox", { name: "Search changes" }).fill("keyword");
  await expect(page).toHaveURL(/q=keyword/);
  await expect(list.getByRole("link", { name: "Local decision log" })).toHaveCount(0);
  await expect(list.getByRole("link", { name: "Keyword search over decisions" })).toBeVisible();
});

test("the Key decisions tab shows key decisions until All", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto(await launchURL());
  await page.getByRole("link", { name: "Changes", exact: true }).click();
  await page.getByRole("button", { name: "Key decisions", exact: true }).click();
  await expect(page).toHaveURL(/tab=all/);
  const shown = page.getByRole("group", { name: "Decisions shown" });
  await expect(shown.getByRole("button", { name: "Key" })).toHaveAttribute("aria-pressed", "true");
  const key = page.waitForRequest((request) =>
    /api\/timeline\/decisions\?.*importance=key/.test(request.url()),
  );
  await page.reload();
  await key;
  const every = page.waitForRequest(
    (request) =>
      /\/api\/timeline\/decisions(\?|$)/.test(request.url()) &&
      !request.url().includes("importance"),
  );
  await shown.getByRole("button", { name: "All", exact: true }).click();
  await expect(page).toHaveURL(/importance=all/);
  await every;
});

const buildCoverage = {
  protocol: "feature-build-public-v1",
  since: "2026-10-01",
  catalogued: 1200,
  inspected: 12,
  selected: 8,
  completed: 5,
  remaining: 3,
  truncated: true,
  source: {
    revision: "1234567890abcdef",
    omissions: 2,
    limitations: ["Uncommitted files are not included."],
  },
};

test("adaptive build coverage preserves the current Features page and new-build requests stay namespaced", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route("**/api/timeline/build?**", (route) =>
    route.fulfill({
      json: {
        building: {
          placed: 5,
          total: 8,
          stopped: "no_progress",
          spent_usd: 1,
          workflow: buildCoverage.protocol,
          coverage: buildCoverage,
        },
        has_features: true,
      },
    }),
  );
  await page.goto(await launchURL());
  // Bootstrap first exchanges the launch capability and enters the namespace.
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  const base = page.url().split("?")[0]!;
  await page.goto(`${base}?page=features&repo=acme%2Fdemo`);
  const status = page.getByRole("region", { name: "Changes build", exact: true });
  await expect(status).toContainText("1,200 pull request titles available");
  await expect(status).toContainText("Evidence requested for 12 pull requests");
  await expect(status).toContainText("8 selected");
  await expect(status).toContainText("3 remaining");
  await expect(status).toContainText("older open work included");
  await expect(page.locator(".features-main")).toContainText("Local decision log");
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(
    true,
  );
  // Capture review evidence only when explicitly requested, never on normal passes.
  if (process.env.TIMELINE_SCREENSHOTS)
    await status.screenshot({
      path: "test-results/timeline-coverage-panel-390.png",
      animations: "disabled",
    });
  const posted = page.waitForRequest(
    (request) => request.method() === "POST" && request.url().endsWith("/api/jobs"),
  );
  await page.route("**/api/jobs", async (route) => {
    if (route.request().method() !== "POST") return route.continue();
    await route.fulfill({ status: 409, json: { blocked_reason: "build_running" } });
  });
  await status.getByRole("button", { name: "Start new build", exact: true }).click();
  const request = await posted;
  expect(new URL(request.url()).pathname).toMatch(/^\/s\/[^/]+\/api\/jobs$/);
  expect(request.postDataJSON().items[0]).toMatchObject({
    kind: "feature_build",
    feature_build_mode: "fresh",
  });
  await expect(page.locator(".features-main")).toContainText("Local decision log");
  await expect(
    page.getByText("Couldn't start the build of changes:", { exact: false }),
  ).toContainText("already queued or running");
});

test("a completed empty window keeps its coverage after reopening", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.route("**/api/timeline/build?**", (route) =>
    route.fulfill({
      json: {
        building: null,
        has_features: false,
        current_since: "2026-10-31T00:00:00Z",
        current_coverage: { ...buildCoverage, selected: 0, completed: 0, remaining: 0 },
      },
    }),
  );
  await page.route("**/api/timeline/features?**", (route) =>
    route.fulfill({ json: { features: [], next_cursor: null } }),
  );
  await page.goto(await launchURL());
  // Bootstrap first exchanges the launch capability and enters the namespace.
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  const base = page.url().split("?")[0]!;
  await page.goto(`${base}?page=features&repo=acme%2Fdemo`);
  await expect(page.getByRole("region", { name: "Changes build coverage" })).toContainText(
    "No substantial changes found in this window",
  );
  await page.reload();
  await expect(page.getByRole("region", { name: "Changes build coverage" })).toContainText(
    "1,200 pull request titles available",
  );
  await expect(page.getByRole("region", { name: "Changes build coverage" })).not.toContainText(
    "full history",
  );
});
