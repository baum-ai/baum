import { expect, test, type Page } from "@playwright/test";
import { launchURL } from "./inbox-helpers";

// Settings › Reviews against the fixture daemon: the session goals switch
// saves and survives a reload, and a unit agent with no model of its own
// shows the agent's default, which is what runs. Each test puts the
// settings back, so the specs that follow see a fresh installation's.

async function open(page: Page) {
  await page.goto(await launchURL());
  await expect(page.locator("main").first()).toBeVisible();
  await page.goto(`${new URL(page.url()).pathname}?page=settings&section=reviews`);
  await expect(page.getByRole("heading", { name: "Data extraction" })).toBeVisible();
}

/** Sends a settings change through the daemon's API, from the signed-in page. */
async function put(page: Page, path: string, body: object) {
  const status = await page.evaluate(
    async ([path, body]) =>
      (
        await fetch(path, {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        })
      ).status,
    [path, body] as const,
  );
  expect(status).toBe(200);
}

/** The next successful save to path, of a body holding `fields`. */
const saved = (page: Page, path: string, fields: Record<string, unknown> = {}) =>
  page.waitForResponse((r) => {
    if (r.request().method() !== "PUT" || !r.url().endsWith(path) || !r.ok()) return false;
    const body = r.request().postDataJSON() as Record<string, unknown>;
    return Object.entries(fields).every(([key, value]) => body[key] === value);
  });

test("the session goals switch turns scope extraction off and on, and stays after a reload", async ({
  page,
}) => {
  await open(page);
  try {
    const goals = page.getByRole("switch", { name: "Extract session goals" });
    await expect(goals).toBeChecked();
    const off = saved(page, "/api/settings/decisions", { scope: false });
    await goals.click();
    expect((await off).request().postDataJSON()).toMatchObject({ enabled: true, scope: false });
    await page.reload();
    await expect(page.getByRole("switch", { name: "Extract session goals" })).not.toBeChecked();
    // Capture off stops scope extraction too, so the switch waits for it.
    await page.getByRole("switch", { name: "Extract decisions and features" }).click();
    await expect(page.getByRole("switch", { name: "Extract session goals" })).toBeDisabled();
    await page.getByRole("switch", { name: "Extract decisions and features" }).click();
    const on = saved(page, "/api/settings/decisions", { enabled: true, scope: true });
    await page.getByRole("switch", { name: "Extract session goals" }).click();
    await on;
    await page.reload();
    await expect(page.getByRole("switch", { name: "Extract session goals" })).toBeChecked();
  } finally {
    await put(page, "api/settings/decisions", { enabled: true, scope: true });
  }
});

test("a unit agent with no model of its own shows the agent's default", async ({ page }) => {
  await open(page);
  try {
    await put(page, "api/automatic", { unit_backend: "claude", unit_model: "" });
    await page.reload();
    const model = page.locator("#unit-model");
    await expect(model).toHaveValue("");
    await expect(model.locator("option:checked")).toHaveText("Agent default");
    // A chosen model is saved, and the default can be chosen again.
    const chosen = saved(page, "/api/automatic", { unit_model: "claude-opus-5-5" });
    await model.selectOption("claude-opus-5-5");
    await chosen;
    await page.reload();
    await expect(page.locator("#unit-model")).toHaveValue("claude-opus-5-5");
    const cleared = saved(page, "/api/automatic", { unit_backend: "claude", unit_model: "" });
    await page.locator("#unit-model").selectOption("");
    await cleared;
    await page.reload();
    await expect(page.locator("#unit-model")).toHaveValue("");
  } finally {
    await put(page, "api/automatic", { unit_backend: "" });
  }
});

test("Reviews shows when the repositories can't be read, and Review units says so with Try again", async ({
  page,
}) => {
  let failing = true;
  await page.route(
    (url) => url.pathname.endsWith("/api/repositories"),
    async (route) => {
      if (failing) return route.fulfill({ status: 500, body: "the store is locked" });
      await new Promise((resolve) => setTimeout(resolve, 500));
      await route.continue();
    },
  );
  await open(page);
  const units = page.locator('section[aria-labelledby="settings-review-units-heading"]');
  await expect(units.getByText("Couldn't read the repositories")).toBeVisible();
  await expect(page.getByText("Reading your review settings")).toHaveCount(0);
  const shots = process.env.UNITS_SHOTS ?? "";
  for (const scheme of ["light", "dark"] as const) {
    if (!shots) break;
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
    await units.scrollIntoViewIfNeeded();
    await page.screenshot({ path: `${shots}/settings-units-repos-error-${scheme}.png` });
  }
  await page.emulateMedia({ colorScheme: "light" });
  failing = false;
  await units.getByRole("button", { name: "Try again" }).click();
  await expect(units.getByText("Reading the repositories…")).toBeVisible();
  await expect(units.getByRole("link", { name: "acme/demo" })).toBeVisible();
  await expect(units.getByText("Couldn't read the repositories")).toHaveCount(0);
});
