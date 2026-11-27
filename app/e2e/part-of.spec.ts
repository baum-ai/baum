import { expect, test, type Page } from "@playwright/test";
import { launchURL } from "./inbox-helpers";

// The "Part of" strip under a pull request's head, on the fixture's review
// units (units_fixture_test.go): acme/demo#7 is in one unit, #11 in two and
// #10 in none. PART_OF_SHOTS=<dir> also writes the opened strip, light and
// dark.

const SHOTS = process.env.PART_OF_SHOTS ?? "";

async function openPR(page: Page, number: number) {
  if (!page.url().includes("/s/")) {
    await page.goto(await launchURL());
    await page.waitForURL(/\/s\//);
  }
  await page.goto(`${new URL(page.url()).pathname}?repository=acme%2Fdemo&pr=${number}`);
  await expect(page.locator("header h1").first()).toBeVisible();
}

const unitToggles = (page: Page) => page.getByRole("button", { name: /^Part of/ });

test("a pull request in a unit shows it, with each member and why it is there", async ({
  page,
}) => {
  await openPR(page, 7);
  const toggle = unitToggles(page);
  await expect(toggle).toHaveCount(1);
  await expect(toggle).toHaveText(
    // DEMO-42 was read from Linear lately and DEMO-99 is a member; DEMO-41,
    // which #3's branch names, counts once Linear has read it.
    /Feature\s*Reuse the hosted review viewer\s*4 pull requests · 2 issues/,
  );
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await toggle.click();
  const unit = page.getByRole("region", { name: "Unit Reuse the hosted review viewer" });
  await expect(unit.getByText("Serve saved reviews with the hosted review viewer")).toBeVisible();
  await expect(
    unit.getByText("Sessions joined through the pull requests they share"),
  ).toBeVisible();

  // This pull request is named, not linked; a listed sibling links to its
  // review page, one the app does not list to GitHub.
  await expect(unit.getByText("This pull request")).toBeVisible();
  await expect(unit.getByRole("link", { name: "Reuse the existing PR page" })).toHaveCount(0);
  await expect(unit.getByRole("link", { name: "A branch behind its base" })).toHaveAttribute(
    "href",
    /repository=acme%2Fdemo&pr=11$/,
  );
  await expect(
    unit.getByRole("link", { name: "Extract the review header" }).first(),
  ).toHaveAttribute("href", "https://github.com/acme/demo/pull/3");
  await expect(unit.getByText("Merged")).toBeVisible();
  await expect(unit.getByText("Holds commits made by session live-e2e (2).")).toBeVisible();
  await expect(unit.getByText("commit link · 95%")).toBeVisible();

  // Linear issues link to Linear; one Linear cannot read keeps its key.
  await expect(unit.getByRole("link", { name: "Improve review navigation" })).toHaveAttribute(
    "href",
    "https://linear.app/acme/issue/DEMO-42",
  );
  // Opening the unit reads the issues not read lately: DEMO-41 joins and
  // Linear does not find DEMO-99, which keeps its key.
  await expect(toggle).toHaveText(/4 pull requests · 3 issues/);
  await expect(unit.getByRole("link", { name: "Extract the review header" })).toHaveCount(2);
  await expect(unit.getByText("DEMO-99")).toBeVisible();
  await expect(unit.getByText("Not read from Linear")).toBeVisible();
  await expect(unit.getByText("Named by the branch or title of #3.")).toBeVisible();

  await expect(unit.getByRole("link", { name: "Reuse the hosted PR page" })).toHaveAttribute(
    "href",
    /page=sessions&session=claude-code%3Alive-e2e$/,
  );

  if (SHOTS) {
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await page.screenshot({
        path: `${SHOTS}/part-of-open-${scheme}.png`,
        animations: "disabled",
      });
    }
  }

  await unit.getByRole("link", { name: "A branch behind its base" }).click();
  await expect(page).toHaveURL(/pr=11$/);
  await expect(unitToggles(page)).toHaveCount(2);
});

test("a pull request in several units lists each, and one in none shows no strip", async ({
  page,
}) => {
  await openPR(page, 11);
  await expect(unitToggles(page)).toHaveCount(2);
  // Units made together have no order between them.
  const fix = unitToggles(page).filter({ hasText: "Keep the review head readable when narrow" });
  await expect(fix).toHaveText(/Fix\s*Keep the review head readable when narrow\s*2 pull requests/);
  await fix.click();
  const unit = page.getByRole("region", { name: "Unit Keep the review head readable when narrow" });
  await expect(unit.getByRole("link", { name: "A fork requiring confirmation" })).toBeVisible();
  await expect(
    page.getByRole("region", { name: "Unit Reuse the hosted review viewer" }),
  ).toHaveCount(0);

  // The units are read after the head is drawn: wait for the answer.
  const answered = page.waitForResponse(/\/api\/units\?repository=acme%2Fdemo&pr=10$/);
  await openPR(page, 10);
  await answered;
  await expect(unitToggles(page)).toHaveCount(0);
});
