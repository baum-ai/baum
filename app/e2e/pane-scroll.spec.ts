import { expect, test } from "@playwright/test";
import { launchURL } from "./inbox-helpers";
import { expectPanesScrollAlone } from "./pane-scroll";

// Pages drawn as panes that scroll on their own never scroll as a whole, so
// they never show a second scroll bar beside a pane's.

test("the Inbox scrolls in its list and panel only", async ({ page }) => {
  await page.goto(await launchURL());
  await expect(page.locator(".upnext-detail")).toBeVisible();
  await expectPanesScrollAlone(page, ".upnext-list-body, .upnext-detail");
});

test("each Settings section scrolls in its list and section only", async ({ page }) => {
  await page.goto(await launchURL());
  await page.getByRole("link", { name: "Settings" }).click();
  const nav = page.locator(".settings-nav");
  await expect(nav).toBeVisible();
  const sections = await nav.locator("[data-section]").count();
  expect(sections).toBeGreaterThan(1);
  for (let i = 0; i < sections; i++) {
    await nav.locator("[data-section]").nth(i).click();
    await expect(nav.locator("[data-section]").nth(i)).toHaveAttribute("aria-current", "page");
    await expectPanesScrollAlone(page, ".settings-nav, .settings-content");
  }
});
