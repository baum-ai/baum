import { expect, test, type Page } from "@playwright/test";
import type { ReviewGroup } from "../src/api";
import { REVIEW_1303 } from "../src/review-view/fixture-1303";
import { launchURL } from "./inbox-helpers";

// A review unit's baum.review/2 review reads as a pull request's: its
// Overview shows the members' screenshots, from the group's own attachment
// route, and its main diagram, and its sections name their pull requests.
// The unit is added to the fixture's answers over its #7 and #11.
// UNIT_V2_EVIDENCE=<dir> also writes the Overview, light and dark, and a
// video of the walk through it.

const EVIDENCE = process.env.UNIT_V2_EVIDENCE ?? "";
test.use({
  video: EVIDENCE ? { mode: "on", size: { width: 1280, height: 800 } } : "off",
  viewport: { width: 1280, height: 800 },
});

const ID = "unit-v2-e2e";
const IMAGE = "att_0123456789abcdef0123456789abcdef";
// A 1x1 PNG; for the evidence, a picture of the app's inbox.
let PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
  "base64",
);

const unit = {
  id: ID,
  repository: "acme/demo",
  name: "Review on the phone",
  members: [7, 11],
  stack: false,
  created_at: "2026-12-18T10:00:00Z",
  updated_at: "2026-12-18T10:00:00Z",
  version_count: 1,
  latest: {
    version: 1,
    generated_at: "2026-12-18T11:00:00Z",
    backend: "claude",
    model: "claude-opus-5-5",
    recorded_cost_usd: null,
  },
  risk_score: { score: 3, status: "assessed" },
  reviewed: [],
  outdated: false,
  unit: { kind: "feature", intent: "Review pull requests from the phone.", scoper: "session" },
} satisfies ReviewGroup;

/** The unit's stored review: #1303's, as a review of #7 and #11 with a
 *  screenshot one of them carried. */
const document = {
  ...REVIEW_1303,
  review: { ...REVIEW_1303.review, pull_request: 7, version: 1, previous_version: null },
  stack: {
    title: unit.name,
    members: [
      { number: 7, head_sha: "a".repeat(40), review_version: 1 },
      { number: 11, head_sha: "b".repeat(40), review_version: 1 },
    ],
  },
  overview: { ...REVIEW_1303.overview, screenshots: [IMAGE] },
  sections: REVIEW_1303.sections.map((section, at) => ({
    ...section,
    pull_requests: at === 0 ? [7, 11] : [11],
  })),
  index: {
    ...REVIEW_1303.index,
    attachments: [
      {
        id: IMAGE,
        position: 1,
        source_url: "https://github.com/user-attachments/assets/phone",
        content_type: "image/png",
        width: 320,
        height: 240,
        alt: "The inbox on a phone",
      },
    ],
  },
};

async function routeUnit(page: Page, served: string[]) {
  await page.route(
    (url) => url.pathname.endsWith("/api/groups"),
    async (route) => {
      const response = await route.fetch();
      const body = (await response.json()) as { groups?: ReviewGroup[] };
      await route.fulfill({ response, json: { ...body, groups: [...(body.groups ?? []), unit] } });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/versions`),
    (route) => route.fulfill({ json: [{ version: 1, model: "claude-opus-5-5" }] }),
  );
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/document`),
    (route) => route.fulfill({ json: document }),
  );
  await page.route(
    (url) => url.pathname.includes(`/api/groups/${ID}/attachments/`),
    (route) => {
      served.push(new URL(route.request().url()).pathname + new URL(route.request().url()).search);
      return route.fulfill({ contentType: "image/png", body: PNG });
    },
  );
}

test("a unit's v2 review shows its screenshots and diagram, and its sections' pull requests", async ({
  page,
}) => {
  test.slow();
  const served: string[] = [];
  await routeUnit(page, served);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto(await launchURL());
  await page.waitForURL(/\/s\//);
  if (EVIDENCE) {
    await page.getByRole("main").first().waitFor();
    await page.waitForTimeout(800);
    PNG = await page.screenshot();
  }
  await page.goto(`${new URL(page.url()).pathname}?page=pulls&group=${ID}`);

  await expect(page.getByRole("heading", { level: 1, name: unit.name })).toBeVisible();
  // The Overview, as a pull request's: the screenshot from the group's own
  // route for this version, and the main diagram.
  const image = page.getByRole("img", { name: "The inbox on a phone" });
  await expect(image).toBeVisible();
  // It loads lazily, once on screen.
  await image.scrollIntoViewIfNeeded();
  await expect
    .poll(() => image.evaluate((el) => (el as HTMLImageElement).naturalWidth))
    .toBeGreaterThan(0);
  expect(served.some((path) => path.endsWith(`/attachments/${IMAGE}?version=1`))).toBe(true);
  await expect(page.getByText("How a phone reaches the daemon").first()).toBeVisible();
  if (EVIDENCE) {
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await page.screenshot({ path: `${EVIDENCE}/unit-review-overview-${scheme}.png` });
    }
    await page.emulateMedia({ colorScheme: "light" });
    await image.scrollIntoViewIfNeeded();
    await page.waitForTimeout(1200);
    await page.getByText("How a phone reaches the daemon").first().scrollIntoViewIfNeeded();
    await page.waitForTimeout(1200);
  }

  // A section names the pull requests whose hunks it lists.
  const first = REVIEW_1303.sections[0]!;
  await page
    .locator("#review-rail")
    .getByRole("button", { name: new RegExp(`^${first.title}`) })
    .first()
    .click();
  await expect(page.getByRole("heading", { name: first.title }).first()).toBeVisible();
  if (EVIDENCE) {
    await page.waitForTimeout(1500);
    await page.screenshot({ path: `${EVIDENCE}/unit-review-section-light.png` });
  }
});
