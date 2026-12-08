import { expect, test, type Locator, type Page, type Route } from "@playwright/test";
import type { Entry, Job, ReviewGroup, Snapshot } from "../src/api";
import type { Unit } from "../src/units";
import { launchURL } from "./inbox-helpers";

// Review units in the lists and on their own page. The lists' rows and the
// page's review states use a unit added to the fixture's answers (`unit`,
// over its #7 and #11); the way from a pull request's "Part of" strip uses
// the fixture's own units (units_fixture_test.go). UNITS_SHOTS=<dir> also
// writes the list row and the unit page, light and dark, wide and narrow.

const SHOTS = process.env.UNITS_SHOTS ?? "";

test.afterEach(async ({ page }) => {
  // A background read may still be in flight when the page closes.
  await page.unrouteAll({ behavior: "ignoreErrors" });
  // The Pull requests list's units are off again for the specs that follow.
  if (page.url().includes("/s/")) await listUnits(page, false);
});

/** Turns the Pull requests list's unit rows on or off, as Settings does. */
async function listUnits(page: Page, on: boolean) {
  await page.evaluate(
    (on) =>
      fetch("api/settings/appearance", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ pull_request_units: on }),
      }),
    on,
  );
}

const ID = "unit-e2e";
const INTENT =
  "Let reviewers read a session's pull requests together, at the level the work was done at.";

/** The unit as `api/groups` lists it, in one of the page's states. */
function unitGroup(state: { versions: number; outdated?: boolean }, members = [7, 11]) {
  return {
    id: ID,
    repository: "acme/demo",
    name: "Review the pull requests of a session together",
    members,
    stack: false,
    created_at: "2026-11-27T10:00:00Z",
    updated_at: "2026-11-27T10:00:00Z",
    version_count: state.versions,
    latest: state.versions
      ? {
          version: state.versions,
          generated_at: "2026-11-27T11:00:00Z",
          backend: "claude",
          model: "claude-sonnet-4-5",
          recorded_cost_usd: null,
        }
      : null,
    risk_score: state.versions ? { score: 3, status: "assessed" } : null,
    reviewed: [],
    outdated: state.outdated ?? false,
    unit: { kind: "feature", intent: INTENT, scoper: "session" },
  } satisfies ReviewGroup;
}

/** The unit as `api/units/<id>` describes it. */
function unitView(members: { number: number; title: string; state: string }[]): Unit {
  return {
    id: ID,
    kind: "feature",
    title: "Review the pull requests of a session together",
    intent: INTENT,
    reasons: ["Session live-e2e and the pull requests it opened or made commits in."],
    pull_requests: members.map((m) => ({
      ...m,
      url: `https://github.com/acme/demo/pull/${m.number}`,
      review_page: true,
      method: "pr_created",
      confidence: 1,
      reason: `Opened by session live-e2e.`,
    })),
    issues: [
      {
        key: "DEMO-42",
        title: "Improve review navigation",
        state: "In progress",
        url: "https://linear.app/acme/issue/DEMO-42",
        method: "session_prompt",
        confidence: 0.9,
        reason: "Named in the session's first prompt.",
      },
    ],
    sessions: [
      {
        id: "live-e2e",
        agent: "claude-code",
        title: "Reuse the hosted PR page",
        method: "root_session",
        confidence: 1,
        reason: "The root session.",
      },
    ],
    commits: [],
  };
}

/** Commits without a pull request, as a sprint unit holds them. */
const COMMITS: NonNullable<Unit["commits"]> = [
  {
    sha: "1aea84f3b51b247ce29a82c1559b12f69cc4e46d",
    title: "Tell agents to resolve fixed PR review threads",
    author: "Sam",
    url: "https://github.com/acme/demo/commit/1aea84f3b51b247ce29a82c1559b12f69cc4e46d",
    approved: true,
    method: "pushed_in_window",
    confidence: 0.9,
    reason: "Landed on main on Oct 14, in no pull request.",
  },
  {
    sha: "73f2411b793eb10edeb4fc97276eae848b6273e6",
    title: "Update justfile",
    author: "Sam",
    url: "https://github.com/acme/demo/commit/73f2411b793eb10edeb4fc97276eae848b6273e6",
    approved: false,
    method: "pushed_in_window",
    confidence: 0.9,
    reason: "Landed on main on Oct 8, in no pull request.",
  },
];

const OPEN = [
  { number: 7, title: "Reuse the existing PR page", state: "open" },
  { number: 11, title: "A branch behind its base", state: "open" },
];

/** What the mocked routes answer, changed between the states a test walks. */
type Answers = {
  groups: ReturnType<typeof unitGroup>[];
  unit: Unit;
  jobs?: Job[];
  /** The next unit reads fail. */
  unitFails?: boolean;
};

/** Adds `answers` to the fixture's: the unit joins its groups, and its own
 *  routes answer from it. A version is the fixture's saved review of #7. */
async function routeUnit(page: Page, answers: Answers) {
  await page.route(
    (url) => url.pathname.endsWith("/api/groups"),
    async (route) => {
      const response = await route.fetch();
      const body = (await response.json()) as { groups?: ReviewGroup[] };
      await route.fulfill({
        response,
        json: { ...body, groups: [...(body.groups ?? []), ...answers.groups] },
      });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith(`/api/units/${ID}`),
    (route) =>
      answers.unitFails
        ? route.fulfill({ status: 500, json: { code: "internal", message: "down" } })
        : route.fulfill({ json: { unit: answers.unit } }),
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/jobs"),
    async (route) => {
      if (!answers.jobs) return route.fallback();
      await route.fulfill({ json: { jobs: answers.jobs } });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/versions`),
    (route) =>
      route.fulfill({
        json: [{ version: 1, model: "claude-sonnet-4-5", recorded_cost_usd: null }],
      }),
  );
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/document`),
    async (route) => route.fulfill({ json: await savedReview(route) }),
  );
}

/** The fixture's saved review of #7, which the unit's routes answer with. */
async function savedReview(route: Route) {
  const base = route
    .request()
    .url()
    .replace(/api\/.*$/, "");
  const index = (await (await route.fetch({ url: `${base}api/index` })).json()) as {
    entries: { clone_id?: string; historical: boolean; pull_request: { number: number } }[];
  };
  const seven = index.entries.find((e) => e.pull_request.number === 7 && !e.historical);
  const doc = await route.fetch({
    url: `${base}api/document?clone=${encodeURIComponent(seven?.clone_id ?? "")}&pr=7`,
  });
  return doc.json();
}

async function signIn(page: Page) {
  await page.goto(await launchURL());
  await page.waitForURL(/\/s\//);
}

async function go(page: Page, search: string) {
  await page.goto(`${new URL(page.url()).pathname}?${search}`);
}

/** `focus`, when given, is scrolled into view at each width. */
async function shoot(page: Page, name: string, focus?: Locator) {
  if (!SHOTS) return;
  for (const width of [1280, 420]) {
    await page.setViewportSize({ width, height: 900 });
    await focus?.scrollIntoViewIfNeeded();
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
      await page.screenshot({
        path: `${SHOTS}/${name}-${width < 600 ? "narrow" : "wide"}-${scheme}.png`,
        animations: "disabled",
      });
    }
  }
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.emulateMedia({ colorScheme: "light" });
}

test("the lists show a unit as one row holding its pull requests", async ({ page }) => {
  // A second, newer unit shares #11 with the first: the first holds it, and
  // the second's lone #9 keeps its own row.
  const other = {
    ...unitGroup({ versions: 0 }, [9, 11]),
    id: "unit-e2e-newer",
    name: "Keep the review head readable",
  };
  const answers: Answers = { groups: [unitGroup({ versions: 1 }), other], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  await signIn(page);
  await go(page, "page=pulls");
  const row = page.locator(`[data-row-id="group:${ID}"]`);
  // By default the Pull requests list shows a unit's pull requests one by one.
  await expect(page.getByRole("link", { name: "Reuse the existing PR page" })).toBeVisible();
  await expect(page.getByRole("link", { name: "A branch behind its base" })).toBeVisible();
  await expect(page.locator('[data-row-id^="group:unit-e2e"]')).toHaveCount(0);
  await shoot(page, "unit-row-off");
  // Settings › General turns its unit rows on.
  await go(page, "page=settings&section=general");
  const setting = page.getByRole("switch", { name: "Group review units" });
  await expect(setting).not.toBeChecked();
  const saved = page.waitForResponse(
    (response) =>
      response.url().includes("api/settings/appearance") &&
      response.request().method() === "PUT" &&
      response.ok(),
  );
  await setting.click();
  await saved;
  await expect(setting).toBeChecked();
  await shoot(page, "unit-setting");
  await go(page, "page=pulls");
  await expect(row.getByRole("link", { name: unitGroup({ versions: 1 }).name })).toBeVisible();
  await expect(row.getByText("Unit of 2")).toBeVisible();
  await expect(page.locator('[data-row-id="group:unit-e2e-newer"]')).toHaveCount(0);
  await expect(page.getByRole("link", { name: "A fork requiring confirmation" })).toBeVisible();
  // The unit's pull requests wait under its row until it is opened.
  await expect(page.getByRole("link", { name: "Reuse the existing PR page" })).toBeHidden();
  await row.getByRole("button", { name: /^Expand/ }).click();
  await expect(page.getByRole("link", { name: "Reuse the existing PR page" })).toBeVisible();
  await expect(page.getByRole("link", { name: "A branch behind its base" })).toBeVisible();
  await shoot(page, "unit-row");

  // The inbox holds it the same way, named as a unit. Earlier tests may have
  // snoozed or cleared #7, so the unit there holds the pull requests the
  // inbox keeps for you.
  answers.groups = [unitGroup({ versions: 1 }, [8, 10, 11])];
  await go(page, "page=inbox");
  const line = page.locator(".upnext-row", {
    hasText: "Review the pull requests of a session together",
  });
  // Its badge names the kind; what its pull requests wait on counts them.
  await expect(line.locator(".upnext-row-line")).toContainText(/Unit, \d/);
  await shoot(page, "unit-inbox-on");
  // The inbox holds it whatever the Pull requests list's setting says.
  await listUnits(page, false);
  await page.reload();
  await expect(line.locator(".upnext-row-line")).toContainText(/Unit, \d/);
  await shoot(page, "unit-inbox-off");
  await line.click();
  await expect(page.getByRole("link", { name: "Open the unit" })).toBeVisible();
  await expect(page.getByText(INTENT)).toBeVisible();
});

test("a unit counts what is left to review and lists its done work apart", async ({ page }) => {
  const group = {
    ...unitGroup({ versions: 1 }, [7, 11, 20, 21]),
    unit: {
      kind: "feature",
      intent: INTENT,
      scoper: "session",
      merged: [20, 21],
      closed: [],
      approved: [11],
    },
  };
  const unit = unitView([
    ...OPEN,
    { number: 20, title: "Store review units", state: "merged" },
    { number: 21, title: "Scope a session's work into units", state: "merged" },
  ]);
  const answers: Answers = { groups: [group], unit };
  await routeUnit(page, answers);
  await signIn(page);
  await listUnits(page, true);
  await go(page, "page=pulls");
  const row = page.locator(`[data-row-id="group:${ID}"]`);
  await expect(row.getByText("Unit of 1", { exact: true })).toBeVisible();
  // It lists the pull requests it holds; the merged ones are counted.
  await expect(row.getByText("acme/demo · 1 approved · 2 merged · #7, #11")).toBeVisible();
  await shoot(page, "unit-done-row");

  // The inbox's row says what its pull requests wait on, then the done work.
  // A person's group holds #10, which the unit's row names.
  const mine = {
    ...unitGroup({ versions: 0 }, [10]),
    id: "mine-e2e",
    name: "My group",
    unit: undefined,
  };
  answers.groups = [
    { ...group, members: [8, 10, 11, 20, 21], unit: { ...group.unit, approved: [11] } },
    mine,
  ];
  await go(page, "page=inbox");
  const line = page.locator(".upnext-row", { hasText: group.name });
  await expect(line.locator(".upnext-row-line")).toContainText(/Unit, \d/);
  // #11, approved, counts as approved only, not also as what it waits on.
  await expect(line.locator(".upnext-row-sub")).toHaveText(
    /^1 [^·]+ · acme\/demo · #10 in another row · 1 approved · 2 merged$/,
  );
  await shoot(page, "unit-done-inbox");
  // Its panel leads with what is left to review and marks the done work.
  await line.click();
  await expect(page.locator(".upnext-panel-where")).toHaveText(
    "acme/demo · 2 not yet approved · 1 approved · 2 merged",
  );
  const listed = page.locator(".upnext-members > li");
  await expect(listed).toHaveCount(5);
  await expect(listed.nth(3)).toContainText("#20 · Merged");
  await expect(listed.nth(4)).toContainText("#21 · Merged");
  await expect(listed.nth(2)).toContainText("#11 · Approved by you");
  await expect(page.getByText(/baum has not read/)).toHaveCount(0);
  await shoot(page, "unit-done-panel");

  answers.groups = [group];

  await go(page, `page=pulls&group=${ID}`);
  await page
    .getByRole("button", { name: "1 to review · 1 approved · 2 merged · 1 issue · 1 session" })
    .click();
  const members = page.getByRole("region", { name: "Unit members" });
  const list = (label: string) => members.locator(".local-unit-list", { hasText: label });
  await expect(
    list("To review").getByRole("link", { name: "Reuse the existing PR page" }),
  ).toBeVisible();
  await expect(list("Done").getByRole("link", { name: "A branch behind its base" })).toBeVisible();
  await expect(list("Done").getByText("Approved by you")).toBeVisible();
  await expect(list("Done").getByText("Merged")).toHaveCount(2);
  await shoot(page, "unit-done-page");

  // A section of the review covering only merged work is muted and says so.
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/document`),
    async (route) => {
      const base = route
        .request()
        .url()
        .replace(/api\/.*$/, "");
      const index = (await (await route.fetch({ url: `${base}api/index` })).json()) as {
        entries: { clone_id?: string; historical: boolean; pull_request: { number: number } }[];
      };
      const seven = index.entries.find((e) => e.pull_request.number === 7 && !e.historical);
      const doc = (await (
        await route.fetch({
          url: `${base}api/document?clone=${encodeURIComponent(seven?.clone_id ?? "")}&pr=7`,
        })
      ).json()) as { sections: { pull_requests?: number[] }[] };
      doc.sections.forEach((section, i) => {
        section.pull_requests = i === 0 ? [20, 21] : [7];
      });
      await route.fulfill({ json: doc });
    },
  );
  // The review reads as a pull request's: Overview, How it works with its
  // sections (the done one muted and marked), then Files changed.
  await go(page, `page=pulls&group=${ID}`);
  const rail = page.locator("#review-rail");
  await expect(rail.getByRole("button", { name: "Overview" })).toBeVisible();
  await expect(rail.getByRole("button", { name: "How it works" })).toBeVisible();
  await expect(rail.getByRole("button", { name: /^Files changed/ })).toBeVisible();
  await expect(rail.getByRole("button", { name: "Changes", exact: true })).toHaveCount(0);
  const merged = page.locator("#review-sections > div", { hasText: "Merged" });
  await expect(merged).toHaveCount(1);
  await expect(merged).toHaveClass(/opacity-60/);
  await shoot(page, "unit-done-overview");
  await merged.getByRole("button").click();
  await expect(page).toHaveURL(/pane=section/);
  // Its page says it is done work, muted, beside the pull requests it covers.
  const mark = page.locator("#review-section").getByText("Merged", { exact: true });
  await expect(mark).toBeVisible();
  await expect(mark).toHaveClass(/opacity-60/);
  await shoot(page, "unit-done-section");

  // The reader's own pull request is not left to review: counted and listed
  // apart.
  answers.groups = [{ ...group, unit: { ...group.unit, own: [7] } }];
  await go(page, `page=pulls&group=${ID}`);
  await page
    .getByRole("button", { name: "1 yours · 1 approved · 2 merged · 1 issue · 1 session" })
    .click();
  await expect(
    list("Yours").getByRole("link", { name: "Reuse the existing PR page" }),
  ).toBeVisible();
  await expect(page.locator(".local-unit-list", { hasText: "To review" })).toHaveCount(0);
});

test("a unit's page shows its intent, members and review in each state", async ({ page }) => {
  test.slow();
  const answers: Answers = { groups: [unitGroup({ versions: 0 })], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);

  await expect(page.getByRole("heading", { level: 1, name: answers.unit.title })).toBeVisible();
  await expect(page.getByText("Feature unit", { exact: true })).toBeVisible();
  await expect(page.getByText(INTENT)).toBeVisible();

  // No review yet.
  await expect(page.getByRole("heading", { name: "No unit review yet" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Generate review" })).toBeVisible();

  // Its members fold open to each with why it is in the unit.
  const fold = page.getByRole("button", { name: "2 pull requests · 1 issue · 1 session" });
  await fold.click();
  const members = page.getByRole("region", { name: "Unit members" });
  await expect(members.getByText(answers.unit.reasons[0]!)).toBeVisible();
  await expect(members.getByRole("link", { name: "A branch behind its base" })).toHaveAttribute(
    "href",
    /repository=acme%2Fdemo&pr=11$/,
  );
  await expect(members.getByText("Opened by session live-e2e.").first()).toBeVisible();
  await expect(members.getByRole("link", { name: "Improve review navigation" })).toBeVisible();
  await expect(members.getByRole("link", { name: "Reuse the hosted PR page" })).toBeVisible();
  // No other unit holds its work: no list of other groupings.
  await expect(members.getByText(/^Grouped \d+ other ways?$/)).toHaveCount(0);
  await shoot(page, "unit-members");
  await fold.click();

  // Generating.
  answers.jobs = [
    {
      id: "unit-job",
      clone: "",
      repository: "acme/demo",
      pr: 0,
      state: "running",
      phase: "review",
      calls: 0,
      tokens: 0,
      repairs: 0,
      actual_cost_usd: null,
      group: ID,
    },
  ];
  await page.reload();
  await expect(
    page.getByRole("status").filter({ hasText: "Generating the unit review" }),
  ).toBeVisible();

  // Outdated: the saved review shows with a notice to generate it again.
  answers.jobs = [];
  answers.groups = [unitGroup({ versions: 1, outdated: true })];
  await page.reload();
  const notice = page.getByText(/Pull requests joined or left the unit, or got new commits/);
  await expect(notice).toBeVisible();
  await expect(page.getByRole("button", { name: "Regenerate" }).first()).toBeVisible();

  // Current: the review alone. Its change kind, the unit's own, is not
  // repeated beside the unit's badge.
  answers.groups = [unitGroup({ versions: 1 })];
  await page.reload();
  await expect(page.getByRole("button", { name: "Regenerate" })).toBeVisible();
  await expect(page.getByText("Feature unit", { exact: true })).toBeVisible();
  await expect(page.getByText("Feature", { exact: true })).toHaveCount(0);
  await expect(notice).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "No unit review yet" })).toHaveCount(0);
  await shoot(page, "unit-page");

  // A unit that cannot be read says so, offers Retry in place of
  // Regenerate, and Retry reads it again.
  answers.unitFails = true;
  await page.reload();
  await expect(page.getByRole("button", { name: "Regenerate" })).toHaveCount(0);
  await page.getByRole("button", { name: "2 pull requests" }).click();
  await expect(members.getByText("The unit's members couldn't be read.")).toBeVisible();
  const reread = page.waitForRequest((request) =>
    new URL(request.url()).pathname.endsWith(`/api/units/${ID}`),
  );
  await members.getByRole("button", { name: "Retry", exact: true }).click();
  await reread;
  await expect(members.getByText("The unit's members couldn't be read.")).toBeVisible();
  answers.unitFails = false;
  // A read the page makes on its own (an index event) may answer before the
  // click, and the members replace Retry.
  await members
    .getByRole("button", { name: "Retry", exact: true })
    .click({ timeout: 5000 })
    .catch(() => undefined);
  await expect(members.getByText(answers.unit.reasons[0]!)).toBeVisible();
  await expect(page.getByRole("button", { name: "Regenerate" })).toBeVisible();

  // A unit with one pull request to review has its review stand in: over a
  // saved unit review it says so, and without one it says so in its place.
  answers.unit = unitView([
    OPEN[0]!,
    { number: 11, title: "A branch behind its base", state: "closed" },
  ]);
  await page.reload();
  await expect(page.getByText(/This unit now has one pull request to review/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Regenerate" })).toHaveCount(0);
  answers.groups = [unitGroup({ versions: 0 })];
  await page.reload();
  await expect(page.getByRole("heading", { name: "One pull request" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Generate review" })).toHaveCount(0);
  // Its open pull request is still merged from here.
  await expect(page.getByRole("button", { name: "Merge…" })).toBeVisible();
  await page.getByRole("link", { name: "Open #7's review" }).click();
  await expect(page).toHaveURL(/pr=7$/);
});

test("a unit's first review shows its draft as each stage is written", async ({ page }) => {
  const answers: Answers = {
    groups: [unitGroup({ versions: 0 })],
    unit: unitView(OPEN),
    jobs: [
      {
        id: "unit-job",
        clone: "",
        repository: "acme/demo",
        pr: 0,
        state: "running",
        phase: "review",
        calls: 2,
        tokens: 1000,
        repairs: 0,
        actual_cost_usd: null,
        group: ID,
        draft: 1,
      },
    ],
  };
  await routeUnit(page, answers);
  // The draft is the fixture's saved review, as the daemon serves a staged
  // draft: never a version.
  let drafts = 0;
  await page.route(
    (url) => url.pathname.endsWith("/api/jobs/unit-job/draft"),
    async (route) => {
      drafts++;
      await route.fulfill({ json: { draft: 1, document: await savedReview(route) } });
    },
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await expect(page.getByText("Draft — the review is still being written.")).toBeVisible();
  await expect(
    page.getByRole("status").filter({ hasText: "Generating a new version" }),
  ).toBeVisible();
  await expect(page.getByRole("heading", { name: "Generating the unit review" })).toHaveCount(0);
  // A draft is no version: there is nothing to generate again yet.
  await expect(page.getByRole("button", { name: "Regenerate" })).toHaveCount(0);
  expect(drafts).toBeGreaterThan(0);
  await shoot(page, "unit-draft");
});

test("a unit's failed section details are retried, and read as being written meanwhile", async ({
  page,
}) => {
  const answers: Answers = { groups: [unitGroup({ versions: 1 })], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  // The saved unit review's sec_retry failed its details. (The fixture's
  // review of #7 stands in for it, with that review's version.)
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/document`),
    async (route) => {
      const review = (await savedReview(route)) as { sections: { id: string; details?: string }[] };
      for (const section of review.sections)
        if (section.id === "sec_retry") section.details = "failed";
      await route.fulfill({ json: review });
    },
  );
  const posts: unknown[] = [];
  await page.route(
    (url) => url.pathname.endsWith("/api/jobs"),
    async (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      const body = route.request().postDataJSON() as { items: { version: number }[] };
      posts.push(body);
      answers.jobs = [
        {
          id: "details-job",
          clone: "",
          repository: "acme/demo",
          pr: 0,
          state: "running",
          phase: "review",
          calls: 0,
          tokens: 0,
          repairs: 0,
          actual_cost_usd: null,
          group: ID,
          unit: true,
          kind: "details",
          version: body.items[0]!.version,
        },
      ];
      await route.fulfill({ json: { jobs: answers.jobs } });
    },
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}&pane=section&section=sec_retry`);
  await expect(page.getByText("1 section couldn't be written.")).toBeVisible();
  await expect(page.getByText("Details unavailable")).toBeVisible();
  await shoot(page, "unit-details-failed");

  await page.getByRole("button", { name: "Retry", exact: true }).click();
  await expect(page.getByText("Writing the details that couldn't be written.")).toBeVisible();
  await expect(page.getByText("Writing details…")).toBeVisible();
  await expect(page.getByRole("button", { name: "Retry", exact: true })).toHaveCount(0);
  // The unit's review is not being generated again: Regenerate stays.
  await expect(page.getByRole("button", { name: "Regenerate" })).toBeEnabled();
  expect(posts).toEqual([
    {
      items: [expect.objectContaining({ group: ID, kind: "details", version: expect.any(Number) })],
      mode: "single",
    },
  ]);
  await shoot(page, "unit-details-retrying");
});

test("a unit with nothing to review of its own says why, without Generate", async ({ page }) => {
  const answers: Answers = {
    groups: [unitGroup({ versions: 0 })],
    unit: unitView([
      { number: 7, title: "Reuse the existing PR page", state: "merged" },
      { number: 11, title: "A branch behind its base", state: "closed" },
    ]),
  };
  await routeUnit(page, answers);
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  const generate = page.getByRole("button", { name: "Generate review" });

  // Its one pull request left is merged: that review stands in.
  await expect(page.getByRole("heading", { name: "One merged pull request" })).toBeVisible();
  await expect(
    page.getByText(/only open or merged pull request is #7, which is merged/),
  ).toBeVisible();
  await expect(generate).toHaveCount(0);
  // The side pane starts folded on the Overview, as on a pull request's page.
  await page.getByRole("button", { name: "Expand side pane" }).click();
  await expect(
    page.getByText("This unit has no review of its own: #7's review stands in for it."),
  ).toBeVisible();

  // Every pull request closed unmerged: nothing is left to review.
  answers.unit = unitView(OPEN.map((p) => ({ ...p, state: "closed" })));
  await page.reload();
  await expect(page.getByRole("heading", { name: "Nothing left to review" })).toBeVisible();
  await expect(page.getByText(/review stands in/)).toHaveCount(0);
  await expect(generate).toHaveCount(0);
  await shoot(page, "unit-all-closed");

  // Over a saved review it says so, and the review stays.
  answers.groups = [unitGroup({ versions: 1 })];
  await page.reload();
  await expect(page.getByText(/so it has nothing left to review/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Regenerate" })).toHaveCount(0);

  // Commits without a pull request have no review yet.
  answers.groups = [unitGroup({ versions: 0 }, [])];
  answers.unit = { ...unitView([]), commits: COMMITS };
  await page.reload();
  await expect(page.getByText(/A review needs at least one pull request/)).toBeVisible();
  await page.getByRole("button", { name: "Expand side pane" }).click();
  await expect(
    page.getByText("This pane fills in once a pull request joins the unit and it has a review."),
  ).toBeVisible();
  await expect(generate).toHaveCount(0);
  await shoot(page, "unit-commits-only");
});

test("a unit's long intent folds to three lines and a long title wraps", async ({ page }) => {
  const intent = "Write the feature text of several features at once. ".repeat(30);
  const group = {
    ...unitGroup({ versions: 1 }),
    name: `Keep the head readable ${"x".repeat(80)}`,
    unit: { kind: "feature", intent, scoper: "session" },
  };
  await routeUnit(page, { groups: [group], unit: unitView(OPEN) });
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  const text = page.getByText(intent.trim());
  const more = page.getByRole("button", { name: "More", exact: true });
  await expect(more).toBeVisible();
  const folded = (await text.boundingBox())!.height;
  await more.click();
  await expect(page.getByRole("button", { name: "Less", exact: true })).toBeVisible();
  expect((await text.boundingBox())!.height).toBeGreaterThan(folded * 2);
  await page.getByRole("button", { name: "Less", exact: true }).click();
  await expect(more).toBeVisible();

  // At a narrow width the title wraps inside the page.
  await page.setViewportSize({ width: 420, height: 900 });
  const title = page.getByRole("heading", { level: 1 });
  await expect(title).toBeVisible();
  expect(await title.evaluate((h) => h.scrollWidth <= h.clientWidth)).toBe(true);
  await shoot(page, "unit-long");
});

test("a sprint unit marks its commits without a pull request", async ({ page }) => {
  const unit = { ...unitView(OPEN), commits: COMMITS };
  const answers: Answers = { groups: [unitGroup({ versions: 2 })], unit };
  await routeUnit(page, answers);
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await page
    .getByRole("button", { name: "2 pull requests · 2 commits · 1 issue · 1 session" })
    .click();
  const members = page.getByRole("region", { name: "Unit members" });
  const rows = members.getByRole("listitem").filter({ hasText: "No pull request" });
  await expect(rows).toHaveCount(2);
  await expect(rows.first().getByText("1aea84f")).toBeVisible();
  await expect(
    rows.first().getByRole("link", { name: "Tell agents to resolve fixed PR review threads" }),
  ).toHaveAttribute("href", COMMITS[0]!.url);
  await expect(rows.first().getByText("Approved in baum")).toBeVisible();
  await expect(rows.last().getByText("Approved in baum")).toHaveCount(0);
  await expect(rows.last().getByText("landed in the sprint · 90%")).toBeVisible();
  await shoot(page, "unit-commits");

  // Approving says the commits are approved in baum only.
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/approve`),
    (route) =>
      route.fulfill({
        json: {
          version: 2,
          approved: [{ number: 7, head_sha: "abc1234" }],
          skipped: [{ number: 11, reason: "changed" }],
          approved_commits: [COMMITS[1]!.sha],
          skipped_commits: [{ sha: COMMITS[0]!.sha, reason: "approved" }],
        },
      }),
  );
  await page.getByRole("button", { name: "Approve unit…" }).click();
  const dialog = page.getByRole("dialog", { name: "Approve unit" });
  const preview = dialog.getByRole("list", { name: "Approval preview" });
  await expect(preview.getByText("Will approve 73f2411 Update justfile")).toBeVisible();
  await expect(preview.getByText("No pull request: approved in baum only")).toBeVisible();
  await dialog.getByRole("button", { name: "Approve" }).click();
  const result = dialog.getByRole("list", { name: "Approval" });
  await expect(result.getByText("Approved 73f2411 Update justfile")).toBeVisible();
  await expect(result.getByText("No pull request: approved in baum only")).toBeVisible();
  await expect(
    result.getByText(
      "Skipped 1aea84f Tell agents to resolve fixed PR review threads: already approved",
      { exact: true },
    ),
  ).toBeVisible();
  await shoot(page, "unit-commits-approved");
  await dialog.getByRole("button", { name: "Done" }).click();

  // A finished sprint, its pull requests merged, is still approved for its
  // commits.
  answers.unit = {
    ...unitView(OPEN.map((p) => ({ ...p, state: "merged" }))),
    commits: [COMMITS[1]!],
  };
  await page.reload();
  await expect(page.getByRole("button", { name: "Approve unit…" })).toBeVisible();
});

test("Generate on a unit's page says why it failed, and queues on the next click", async ({
  page,
}) => {
  const answers: Answers = { groups: [unitGroup({ versions: 0 })], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  // The first queueing fails; the second takes a moment, as reading a
  // unit's members from GitHub does, then queues the unit's job.
  let posts = 0;
  await page.route(
    (url) => url.pathname.endsWith("/api/jobs"),
    async (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      posts++;
      if (posts === 1) {
        return route.fulfill({ status: 503, body: "the daemon is restarting" });
      }
      await new Promise((resolve) => setTimeout(resolve, 1500));
      answers.jobs = [
        {
          id: "unit-job",
          clone: "",
          repository: "acme/demo",
          pr: 0,
          state: "queued",
          phase: "queued",
          calls: 0,
          tokens: 0,
          repairs: 0,
          actual_cost_usd: null,
          group: ID,
        },
      ];
      await route.fulfill({ json: { jobs: answers.jobs } });
    },
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);

  const generate = page.getByRole("button", { name: "Generate review" });
  await generate.click();
  await expect(
    page.getByText(/Local request failed \(503\): the daemon is restarting/),
  ).toBeVisible();
  await expect(generate).toBeEnabled();

  await generate.click();
  await expect(page.getByRole("button", { name: "Starting…" })).toBeDisabled();
  await expect(page.getByText(/Local request failed/)).toHaveCount(0);
  await expect(page.getByRole("status").filter({ hasText: /unit review/i })).toBeVisible();
  await expect(page.getByRole("button", { name: "Starting…" })).toHaveCount(0);
  expect(posts).toBe(2);
});

test("a pull request's Part of strip opens the unit's page", async ({ page }) => {
  await signIn(page);
  await go(page, "repository=acme%2Fdemo&pr=7");
  await page.getByRole("link", { name: "Open the unit Reuse the hosted review viewer" }).click();
  await expect(page).toHaveURL(/group=/);
  await expect(
    page.getByRole("heading", { level: 1, name: "Reuse the hosted review viewer" }),
  ).toBeVisible();
  await expect(page.getByText("Feature unit", { exact: true })).toBeVisible();
  await expect(
    page.getByText("Serve saved reviews with the hosted review viewer, so the local"),
  ).toBeVisible();
  // DEMO-41, which #3's branch names, counts before Linear reads it.
  await page.getByRole("button", { name: "2 to review · 1 merged · 3 issues · 1 session" }).click();
  const members = page.getByRole("region", { name: "Unit members" });
  await expect(members.getByText("Opened by session live-e2e.")).toHaveCount(2);
  // The fixture's sprint unit holds #3 and #7 too, and lost the choice.
  const sprint = members.locator(".local-unit-alternative");
  // Folded shut until opened.
  await expect(sprint).toBeHidden();
  await members.getByText("Grouped 1 other way").click();
  await expect(sprint).toHaveCount(1);
  await expect(sprint.getByText("Sprint", { exact: true })).toBeVisible();
  await expect(sprint.getByText("Sprint 48")).toBeVisible();
  await expect(sprint.getByRole("link", { name: "#7" })).toHaveAttribute(
    "href",
    /repository=acme%2Fdemo&pr=7$/,
  );
  // #3 merged: marked as the member rows mark done work.
  await expect(sprint.locator(".local-merged", { hasText: "#3" })).toBeVisible();
  await expect(sprint.getByText("baum chose this page's unit instead.")).toBeVisible();
  await expect(sprint.getByRole("button", { name: "Use this grouping" })).toBeEnabled();
});

test("a unit's page lists the other groupings of its work and switches to one", async ({
  page,
}) => {
  test.slow();
  const SPRINT = "unit-e2e-sprint";
  // The sprint holds #9 too, which another unit holds: switching breaks it up.
  const sprintView = (scoper: string, choice: string, more: Partial<Unit> = {}): Unit => ({
    ...unitView([...OPEN, { number: 9, title: "Tidy the review header", state: "open" }]),
    id: SPRINT,
    scoper,
    kind: "chore",
    title: "Sprint 48",
    intent: "The work of sprint 48.",
    reasons: ["Pull requests open or merged in sprint 48."],
    issues: [],
    sessions: [],
    choice,
    ...more,
  });
  const project: Unit = {
    ...unitView(OPEN.slice(0, 1)),
    id: "unit-e2e-project",
    scoper: "linear_project",
    title: "Review navigation: Header and 2 more",
    // It lost to another unit than this page's.
    choice: '"Improve review navigation" (Linear issue) was chosen over it.',
  };
  const answers: Answers = {
    groups: [unitGroup({ versions: 1 })],
    unit: {
      ...unitView(OPEN),
      scoper: "session",
      alternatives: [
        sprintView(
          "time_window",
          '"Review the pull requests of a session together" (agent session) was chosen over it. The firmer link wins: agent session.',
          { chosen_over: true, chosen_why: "The firmer link wins: agent session." },
        ),
        project,
      ],
    },
  };
  answers.groups.push({
    ...unitGroup({ versions: 0 }, [9]),
    id: "unit-e2e-head",
    name: "Tidy the review header",
  });
  await routeUnit(page, answers);
  // Using the sprint makes it the person's chosen unit: the lists hold it in
  // place of the session's, which is now one of its alternatives.
  const used = {
    ...unitGroup({ versions: 0 }, [7, 9, 11]),
    id: SPRINT,
    name: "Sprint 48",
    updated_at: "2026-11-28T10:00:00Z",
    unit: { kind: "chore", intent: "The work of sprint 48.", scoper: "manual" },
  } satisfies ReviewGroup;
  const usedView: Unit = {
    ...sprintView(
      "manual",
      'A person changed it. Chosen over "Review the pull requests of a session together" (agent session).',
      { taken_from: "time_window" },
    ),
    alternatives: [
      // The unit left is kept by the person, so no scoper changes it.
      {
        ...unitView(OPEN),
        scoper: "manual",
        taken_from: "session",
        choice: '"Sprint 48" (sprint, yours) was chosen over it.',
        chosen_over: true,
      },
    ],
  };
  const sent: unknown[] = [];
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${SPRINT}/use`),
    async (route) => {
      sent.push(route.request().postDataJSON());
      answers.groups = [used];
      await route.fulfill({ json: used });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith(`/api/units/${SPRINT}`),
    (route) => route.fulfill({ json: { unit: usedView } }),
  );
  await signIn(page);
  await listUnits(page, true);
  await go(page, "page=pulls");
  await expect(page.locator(`[data-row-id="group:${ID}"]`)).toBeVisible();

  await go(page, `page=pulls&group=${ID}`);
  await page.getByRole("button", { name: "2 pull requests · 1 issue · 1 session" }).click();
  const members = page.getByRole("region", { name: "Unit members" });
  const others = members.locator(".local-unit-alternative");
  const fold = members.getByText("Grouped 2 other ways");
  await expect(others.first()).toBeHidden();
  await shoot(page, "unit-alternatives-folded", fold);
  await fold.click();
  await expect(others).toHaveCount(2);
  await expect(others.first()).toContainText("Sprint");
  await expect(others.first()).toContainText("Sprint 48");
  await expect(others.first()).toContainText(
    "baum chose this page's unit instead. The firmer link wins: agent session.",
  );
  // The pull requests this page's unit holds too are marked in each row.
  const shared = (row: Locator) => row.locator(".local-unit-shared");
  await expect(shared(others.first())).toHaveText([
    "#7 (also in this unit)",
    "#11 (also in this unit)",
  ]);
  await expect(shared(others.first()).first()).toHaveAttribute("title", /also in this unit$/);
  await expect(others.first().getByRole("link", { name: "#9" })).not.toHaveClass(
    /local-unit-shared/,
  );
  await expect(shared(others.nth(1))).toHaveText(["#7 (also in this unit)"]);
  await expect(others.nth(1)).toContainText("Linear project");
  await expect(others.nth(1)).toContainText(
    '"Improve review navigation" (Linear issue) was chosen over it.',
  );
  await expect(others.first().getByRole("link", { name: "#11" })).toHaveAttribute(
    "href",
    /repository=acme%2Fdemo&pr=11$/,
  );
  await shoot(page, "unit-alternatives", others.last());

  await others.first().getByRole("button", { name: "Use this grouping" }).click();
  // The person confirms, told which units switching breaks up.
  const confirm = page.getByRole("dialog", { name: "Use this grouping?" });
  await expect(confirm).toContainText(
    "\u201cSprint 48\u201d becomes your unit for its work, and \u201cReview the pull requests of a session together\u201d stays yours to switch back to.",
  );
  await expect(confirm).toContainText(
    // The fixture's units hold #7 and #9 too.
    "It breaks up \u201cReuse the hosted review viewer\u201d, \u201cApprove the fork's change\u201d and \u201cTidy the review header\u201d, which share its pull requests",
  );
  await shoot(page, "unit-use-confirm", confirm);
  expect(sent).toEqual([]);
  await confirm.getByRole("button", { name: "Use this grouping" }).click();
  // The person goes on to the unit they chose, now theirs.
  await expect(page).toHaveURL(new RegExp(`[?&]group=${SPRINT}(&|$)`));
  expect(sent).toEqual([{ from: ID }]);
  await expect(page.getByRole("heading", { level: 1, name: "Sprint 48" })).toBeVisible();
  await expect(page.getByText("Edited by you")).toBeVisible();
  await page.getByRole("button", { name: "3 pull requests" }).click();
  await page.getByText("Grouped 1 other way").click();
  const left = page
    .getByRole("region", { name: "Unit members" })
    .locator(".local-unit-alternative");
  await expect(left).toContainText("Agent session · kept by you");
  await expect(left).toContainText("You chose this page's unit instead.");
  await shoot(
    page,
    "unit-alternatives-used",
    page.getByRole("region", { name: "Unit members" }).locator(".local-unit-alternative"),
  );

  // The list's row is the chosen unit's.
  await go(page, "page=pulls");
  await expect(page.locator(`[data-row-id="group:${SPRINT}"]`)).toBeVisible();
  await expect(page.locator(`[data-row-id="group:${ID}"]`)).toHaveCount(0);
});

test("approving a unit approves its pull requests, skipping and naming the rest", async ({
  page,
}) => {
  const members = [...OPEN, { number: 12, title: "Keep the review head readable", state: "open" }];
  // The mocked document is the fixture's version 2 of #7: the unit's latest.
  const answers: Answers = { groups: [unitGroup({ versions: 2 })], unit: unitView(members) };
  await routeUnit(page, answers);
  // What GitHub would answer, mocked: nothing reaches GitHub.
  const asked: { version: number; message: string; github: boolean }[] = [];
  let answer: unknown;
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/approve`),
    async (route) => {
      asked.push(route.request().postDataJSON());
      await route.fulfill({ json: answer });
    },
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  const dialog = page.getByRole("dialog", { name: "Approve unit" });
  const result = dialog.getByRole("list", { name: "Approval" });
  const approve = async () => {
    await page.getByRole("button", { name: "Approve unit…" }).click();
    await expect(dialog).toBeVisible();
  };

  // Every open pull request approved, in baum only.
  answer = {
    version: 2,
    approved: [7, 11, 12].map((number) => ({ number, head_sha: "abc1234" })),
    skipped: [],
  };
  await approve();
  await expect(
    dialog.getByRole("checkbox", { name: /Also approve each pull request on GitHub/ }),
  ).not.toBeChecked();
  await dialog.getByRole("button", { name: "Approve" }).click();
  await expect(result.getByText("Approved #7 Reuse the existing PR page")).toBeVisible();
  await expect(result.getByText("Approved #11 A branch behind its base")).toBeVisible();
  await expect(result.getByText("Approved #12 Keep the review head readable")).toBeVisible();
  await expect(result.getByRole("link", { name: "Open on GitHub" })).toHaveCount(0);
  expect(asked.at(-1)).toEqual({ version: 2, message: "", github: false });
  await dialog.getByRole("button", { name: "Done" }).click();
  await expect(dialog).toBeHidden();

  // A pull request that changed since, and one where the reader requested
  // changes, are skipped and named.
  answer = {
    version: 2,
    approved: [{ number: 7, head_sha: "abc1234" }],
    skipped: [
      { number: 11, reason: "changed" },
      { number: 12, reason: "changes_requested" },
    ],
  };
  await approve();
  // The dialog first lists what approving would do, and says the review is
  // out of date for the one that changed.
  const preview = dialog.getByRole("list", { name: "Approval preview" });
  await expect(preview.getByText("Will approve #7 Reuse the existing PR page")).toBeVisible();
  await expect(
    preview.getByText("Will skip #11 A branch behind its base: changed since this review"),
  ).toBeVisible();
  await expect(
    dialog.getByText(
      "This review is out of date for one pull request. Regenerate it to approve it.",
    ),
  ).toBeVisible();
  expect(asked.at(-1)).toEqual({ version: 2, message: "", github: false, dry_run: true });
  await dialog.getByLabel("Summary (optional)").fill("The unit reads well.");
  await dialog.getByRole("button", { name: "Approve" }).click();
  await expect(result.getByText("Approved #7 Reuse the existing PR page")).toBeVisible();
  await expect(
    result.getByText("Skipped #11 A branch behind its base: changed since this review"),
  ).toBeVisible();
  await expect(
    result.getByText("Skipped #12 Keep the review head readable: you requested changes"),
  ).toBeVisible();
  expect(asked.at(-1)).toEqual({ version: 2, message: "The unit reads well.", github: false });
  await shoot(page, "unit-approved");
  await dialog.getByRole("button", { name: "Done" }).click();

  // Posted to GitHub when asked: each approval links to its review, and a
  // refusal is said on its pull request.
  answer = {
    version: 2,
    approved: [
      {
        number: 7,
        head_sha: "abc1234",
        url: "https://github.com/acme/demo/pull/7#pullrequestreview-1",
      },
      {
        number: 11,
        head_sha: "abc1234",
        error: "GitHub refused: Resource not accessible by integration",
      },
    ],
    skipped: [{ number: 12, reason: "not_reviewed" }],
  };
  await approve();
  await shoot(page, "unit-approve-dialog");
  await dialog.getByRole("checkbox", { name: /Also approve each pull request on GitHub/ }).check();
  await dialog.getByRole("button", { name: "Approve" }).click();
  await expect(result.getByRole("link", { name: "Open on GitHub" })).toHaveAttribute(
    "href",
    "https://github.com/acme/demo/pull/7#pullrequestreview-1",
  );
  await expect(
    result.getByText(
      "Approved in baum only — GitHub refused: Resource not accessible by integration",
    ),
  ).toBeVisible();
  // One that joined the unit after its review is not in it.
  await expect(
    result.getByText("Skipped #12 Keep the review head readable: not in this review"),
  ).toBeVisible();
  expect(asked.at(-1)).toEqual({ version: 2, message: "", github: true });
  await dialog.getByRole("button", { name: "Done" }).click();

  // A review on screen that is not the unit's latest takes no approval.
  answers.groups = [unitGroup({ versions: 3 })];
  await page.reload();
  await expect(page.getByRole("button", { name: "Regenerate" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Approve unit…" })).toHaveCount(0);
});

test("a pull request approved through a unit says so and links to the unit", async ({ page }) => {
  const answers: Answers = { groups: [unitGroup({ versions: 1 })], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  // #7 is in the unit, and its review record holds the unit's approval on
  // its current head, as approving the unit writes it.
  await page.route(
    (url) => url.pathname.endsWith("/api/units") && url.searchParams.get("pr") === "7",
    (route) => route.fulfill({ json: { units: [answers.unit] } }),
  );
  await page.route(
    (url) =>
      url.pathname.endsWith("/api/ui-state/review") &&
      url.searchParams.get("key") === "acme/demo#7",
    async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const base = route
        .request()
        .url()
        .replace(/api\/.*$/, "");
      const index = (await (await route.fetch({ url: `${base}api/index` })).json()) as {
        entries: { historical: boolean; pull_request: { number: number; head_sha: string } }[];
      };
      const head = index.entries.find((e) => e.pull_request.number === 7 && !e.historical)!
        .pull_request.head_sha;
      await route.fulfill({
        json: {
          revision: 1,
          value: {
            comments: [],
            note: "",
            sent: [
              {
                url: "",
                event: "APPROVE",
                at: Date.now() - 60_000,
                head,
                note: "",
                comments: [],
                unit: { id: ID, title: answers.unit.title },
              },
            ],
          },
        },
      });
    },
  );
  await signIn(page);
  await go(page, "repository=acme%2Fdemo&pr=7");
  const line = page.locator(".local-unit-line", { hasText: answers.unit.title });
  await expect(line.getByText("Approved via unit")).toBeVisible();
  const button = page.locator("[data-review-button]").first();
  await expect(button).toHaveAttribute("data-review-state", "approved");
  await expect(button).toHaveAttribute(
    "title",
    new RegExp(`via unit ${answers.unit.title}.*in baum only`),
  );
  await shoot(page, "unit-approved-pr");
  // The review dialog names the unit, linked to its page, and has no
  // GitHub review to open.
  await button.click();
  await page.getByRole("menuitem", { name: "Approve", exact: true }).click();
  const standing = page.locator(".review-standing");
  await expect(standing).toContainText("You approved this via unit");
  await expect(standing).toContainText("in baum only (not on GitHub).");
  await expect(standing.getByRole("link", { name: "Open on GitHub" })).toHaveCount(0);
  await standing.getByRole("link", { name: answers.unit.title }).click();
  await expect(page).toHaveURL(new RegExp(`group=${ID}`));
  await expect(page.getByRole("heading", { level: 1, name: answers.unit.title })).toBeVisible();
});

test("merging a unit merges the picked pull requests in order and stops at a failure", async ({
  page,
}) => {
  // #11 is stacked on #7 though opened before it; #8 has a conflict and #10
  // is a draft, so neither can be picked.
  const members = [
    { number: 11, title: "A branch behind its base", state: "open" },
    { number: 7, title: "Reuse the existing PR page", state: "open" },
    { number: 8, title: "A pull request without a review", state: "open" },
    { number: 10, title: "An automatically reviewed change", state: "open" },
  ];
  await routeUnit(page, { groups: [unitGroup({ versions: 1 })], unit: unitView(members) });
  // #7 and #11 are pinned to these states whatever earlier specs left in the
  // fixture (a merge, a push).
  const pinned: Record<number, Partial<Entry> & { pull_request: Partial<Entry["pull_request"]> }> =
    {
      7: {
        review: "approved",
        checks: "passing",
        merge: "ready",
        pull_request: {
          head_ref: "reuse-pr-page",
          base_ref: "main",
          created_at: "2026-11-20T10:00:00Z",
          review: "approved",
          checks: "passing",
          merge: "ready",
        },
      },
      11: {
        review: "approved",
        checks: "passing",
        merge: "blocked",
        pull_request: {
          head_ref: "behind-base",
          base_ref: "reuse-pr-page",
          created_at: "2026-11-19T10:00:00Z",
          review: "approved",
          checks: "passing",
          merge: "blocked",
        },
      },
    };
  await page.route(
    (url) => url.pathname.endsWith("/api/index"),
    async (route) => {
      const response = await route.fetch();
      const snapshot = (await response.json()) as Snapshot;
      const entries = snapshot.entries.flatMap((e) => {
        const pin = pinned[e.pull_request.number];
        if (!pin) return [e];
        if (
          e.historical &&
          snapshot.entries.some((o) => o !== e && o.pull_request.number === e.pull_request.number)
        )
          return [];
        return [
          {
            ...e,
            ...pin,
            historical: false,
            pull_request: {
              ...e.pull_request,
              ...pin.pull_request,
              head_sha: `e2e-head-${e.pull_request.number}`,
              state: "OPEN",
              draft: false,
              viewer_can_push: true,
            },
          },
        ];
      });
      await route.fulfill({ response, json: { ...snapshot, entries } });
    },
  );
  // GitHub is mocked: each pull request is open at the head shown, and #11
  // moves onto main once #7 merged; a merge is answered here and reaches
  // nothing.
  let sevenMerged = false;
  await page.route(
    (url) => url.pathname.endsWith("/api/prs/merge-options"),
    (route) =>
      route.fulfill({
        json: {
          methods: ["MERGE", "SQUASH"],
          default: "SQUASH",
          state: "OPEN",
          draft: false,
          head_sha: `e2e-head-${new URL(route.request().url()).searchParams.get("pr")}`,
          base_ref:
            new URL(route.request().url()).searchParams.get("pr") === "11" && !sevenMerged
              ? "reuse-pr-page"
              : "main",
          mergeable: "MERGEABLE",
          merge_state_status: "CLEAN",
        },
      }),
  );
  const merged: number[] = [];
  let refuse = 0;
  await page.route(
    (url) => url.pathname.endsWith("/api/prs/merge"),
    async (route) => {
      const { pr } = route.request().postDataJSON() as { pr: number };
      merged.push(pr);
      if (pr === 7 && refuse !== 7) sevenMerged = true;
      await route.fulfill(
        pr === refuse
          ? { status: 422, json: { code: "blocked", message: "Required checks have not passed." } }
          : { json: { merged: true } },
      );
    },
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  const dialog = page.getByRole("dialog", { name: "Merge unit" });
  const row = (n: number) => dialog.locator(`[data-unit-merge="${n}"]`);
  const pick = (n: number) => row(n).getByRole("checkbox");
  await page.getByRole("button", { name: "Merge…" }).click();

  // Ready #7 starts picked; blocked #11 can be picked; the others say why not.
  await expect(pick(7)).toBeChecked();
  await expect(pick(11)).not.toBeChecked();
  await expect(pick(11)).toBeEnabled();
  await expect(pick(8)).toBeDisabled();
  await expect(row(8)).toContainText("It has a merge conflict. Resolve it first.");
  await expect(row(8)).toContainText("Conflict");
  await expect(pick(10)).toBeDisabled();
  await expect(row(10)).toContainText("It is a draft.");
  await expect(row(7)).toContainText("Approved");
  await expect(row(7)).toContainText("Squash and merge");
  // Approval, checks and merge state each show: #11, behind its base, still
  // says its checks pass.
  await expect(row(11)).toContainText("Approved");
  await expect(row(11)).toContainText("Checks passing");
  await expect(row(11)).toContainText("Behind base");
  // In merge order, stack order before age (#7 above the older #11), and
  // those that cannot merge last.
  const order = await dialog
    .locator("[data-unit-merge]")
    .evaluateAll((rows) => rows.map((r) => Number(r.getAttribute("data-unit-merge"))));
  expect(order.slice(0, 2)).toEqual([7, 11]);
  // #11 can only merge with #7 under it.
  await pick(7).uncheck();
  await expect(pick(11)).toBeDisabled();
  await expect(row(11)).toContainText("Stacked on #7, which must merge first: pick it too.");
  await pick(7).check();
  await pick(11).check();
  await shoot(page, "unit-merge-dialog");

  // The first refusal stops the rest.
  refuse = 7;
  await dialog.getByRole("button", { name: "Merge 2 pull requests" }).click();
  await expect(row(7)).toContainText("Required checks have not passed.");
  await expect(row(7)).toContainText("Not merged");
  await expect(row(11)).toContainText("Not tried");
  await expect(dialog.getByText("Nothing merged. Merging stopped at #7")).toBeVisible();
  expect(merged).toEqual([7]);
  await shoot(page, "unit-merge-stopped");
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toBeHidden();

  // Both merge, bottom of the stack first.
  refuse = 0;
  merged.length = 0;
  await page.getByRole("button", { name: "Merge…" }).click();
  await pick(11).check();
  await dialog.getByRole("button", { name: "Merge 2 pull requests" }).click();
  await expect(row(11)).toContainText("Merged");
  await expect(row(7)).toContainText("Merged");
  expect(merged).toEqual([7, 11]);
  await shoot(page, "unit-merged");
});

test("a unit without a review of its own still offers Merge…", async ({ page }) => {
  await routeUnit(page, { groups: [unitGroup({ versions: 0 })], unit: unitView(OPEN) });
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await expect(page.getByRole("heading", { name: "No unit review yet" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Approve unit…" })).toHaveCount(0);
  await shoot(page, "unit-merge-no-review");
  await page.getByRole("button", { name: "Merge…" }).click();
  await expect(page.getByRole("dialog", { name: "Merge unit" })).toBeVisible();
});

/** Pull requests of their own for the merge dialog's tests, each `head` on
 *  `base`, all open, approved and ready unless a test says. */
type MergePR = { number: number; head: string; base: string; created: string };
type MergeWorld = {
  prs: (MergePR & { merged?: boolean })[];
  /** Where GitHub says each merges into before any merge, when not `base`. */
  answered?: Record<number, string>;
  /** Refusals by pull request, in GitHub's words. */
  refuse?: Record<number, string>;
  /** How long each merge takes, in milliseconds. */
  delay?: number;
  merged: number[];
};

/** Routes a unit (or, with `stack`, a stack) of `w.prs` with no review: the
 *  list and the unit read show each merge, and GitHub moves a stacked one
 *  onto main once the one under it merged. Nothing reaches GitHub. */
async function routeMerges(page: Page, w: MergeWorld, stack = false) {
  const view = () =>
    unitView(
      w.prs.map((p) => ({
        number: p.number,
        title: `Merge test ${p.number}`,
        state: p.merged ? "merged" : "open",
      })),
    );
  await routeUnit(page, {
    groups: [
      {
        ...unitGroup(
          { versions: 0 },
          w.prs.map((p) => p.number),
        ),
        stack,
        ...(stack ? { unit: undefined } : {}),
      } as ReturnType<typeof unitGroup>,
    ],
    unit: view(),
  });
  await page.route(
    (url) => url.pathname.endsWith(`/api/units/${ID}`),
    (route) => route.fulfill({ json: { unit: view() } }),
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/index"),
    async (route) => {
      const response = await route.fetch();
      const snapshot = (await response.json()) as Snapshot;
      const template = snapshot.entries.find((e) => !e.historical)!;
      const ours = new Set(w.prs.map((p) => p.number));
      const entries: Entry[] = w.prs.map((p) => ({
        ...template,
        review: "approved",
        checks: "passing",
        merge: "ready",
        historical: false,
        pull_request: {
          ...template.pull_request,
          number: p.number,
          title: `Merge test ${p.number}`,
          url: `https://github.com/acme/demo/pull/${p.number}`,
          repository: "acme/demo",
          head_ref: p.head,
          base_ref: p.base,
          created_at: p.created,
          head_sha: `merge-head-${p.number}`,
          state: p.merged ? "MERGED" : "OPEN",
          draft: false,
          fork: false,
          viewer_can_push: true,
          review: "approved",
          checks: "passing",
          merge: "ready",
        },
      }));
      await route.fulfill({
        response,
        json: {
          ...snapshot,
          entries: [
            ...snapshot.entries.filter((e) => !ours.has(e.pull_request.number)),
            ...entries,
          ],
        },
      });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/prs/merge-options"),
    (route) => {
      const n = Number(new URL(route.request().url()).searchParams.get("pr"));
      const pr = w.prs.find((p) => p.number === n)!;
      const base = w.answered?.[n] ?? pr.base;
      const lower = w.prs.find((p) => p.head === base);
      return route.fulfill({
        json: {
          methods: ["MERGE", "SQUASH"],
          default: "SQUASH",
          state: pr.merged ? "MERGED" : "OPEN",
          draft: false,
          head_sha: `merge-head-${n}`,
          base_ref: lower?.merged ? "main" : base,
          mergeable: "MERGEABLE",
          merge_state_status: "CLEAN",
        },
      });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/prs/merge"),
    async (route) => {
      const { pr } = route.request().postDataJSON() as { pr: number };
      if (w.delay) await new Promise((resolve) => setTimeout(resolve, w.delay));
      const refusal = w.refuse?.[pr];
      if (refusal)
        return route.fulfill({ status: 422, json: { code: "blocked", message: refusal } });
      w.merged.push(pr);
      w.prs.find((p) => p.number === pr)!.merged = true;
      return route.fulfill({ json: { merged: true } });
    },
  );
}

/** Three pull requests stacked on each other, #303 at the bottom. */
const STACK: MergePR[] = [
  { number: 301, head: "stack-top", base: "stack-middle", created: "2026-11-01T10:00:00Z" },
  { number: 302, head: "stack-middle", base: "stack-bottom", created: "2026-11-02T10:00:00Z" },
  { number: 303, head: "stack-bottom", base: "main", created: "2026-11-03T10:00:00Z" },
];
const mergeRows = (dialog: Locator) =>
  dialog
    .locator("[data-unit-merge]")
    .evaluateAll((rows) => rows.map((r) => Number(r.getAttribute("data-unit-merge"))));

for (const stack of [true, false])
  test(`merging a whole ${stack ? "stack" : "unit without a review"} keeps the dialog through the last merge`, async ({
    page,
  }) => {
    const w: MergeWorld = { prs: STACK.map((p) => ({ ...p })), merged: [], delay: 200 };
    await routeMerges(page, w, stack);
    await signIn(page);
    await go(page, `page=pulls&group=${ID}`);
    await page.getByRole("button", { name: "Merge…" }).click();
    const dialog = page.getByRole("dialog", { name: stack ? "Merge stack" : "Merge unit" });
    const row = (n: number) => dialog.locator(`[data-unit-merge="${n}"]`);
    // Bottom up, each stacked one picked with the one under it, saying so.
    await expect(row(301)).toContainText(
      "Merges after #302, once GitHub moves it off #302's branch.",
    );
    await expect(row(302)).toContainText(
      "Merges after #303, once GitHub moves it off #303's branch.",
    );
    expect(await mergeRows(dialog)).toEqual([303, 302, 301]);
    for (const n of [301, 302, 303]) await expect(row(n).getByRole("checkbox")).toBeChecked();
    await shoot(page, `${stack ? "stack" : "unit"}-merge-picked`);
    await dialog.getByRole("button", { name: "Merge 3 pull requests" }).click();
    for (const n of [303, 302, 301]) await expect(row(n)).toContainText("Merged");
    expect(w.merged).toEqual([303, 302, 301]);
    // The page has read the unit again, with nothing open: Merge… is gone,
    // its dialog stays with the outcome.
    await expect(page.getByRole("button", { name: "Merge…" })).toHaveCount(0);
    await expect(dialog).toBeVisible();
    await shoot(page, `${stack ? "stack" : "unit"}-merged-all`);
    await dialog.getByRole("button", { name: "Close" }).click();
    await expect(dialog).toBeHidden();
  });

test("leaving the page while a unit merges keeps merging, and a toast says how it went", async ({
  page,
}) => {
  const w: MergeWorld = {
    prs: [
      { number: 311, head: "leave-a", base: "main", created: "2026-11-01T10:00:00Z" },
      { number: 312, head: "leave-b", base: "main", created: "2026-11-02T10:00:00Z" },
      { number: 313, head: "leave-c", base: "main", created: "2026-11-03T10:00:00Z" },
      { number: 314, head: "leave-d", base: "main", created: "2026-11-04T10:00:00Z" },
    ],
    refuse: { 313: "Required checks have not passed yet. Wait for them, then try again." },
    delay: 700,
    merged: [],
  };
  await routeMerges(page, w);
  await signIn(page);
  // Leaves for the list with its unit row, which is off by default.
  await listUnits(page, true);
  await go(page, "page=pulls");
  await page.locator(`[data-row-id="group:${ID}"]`).getByRole("link").first().click();
  await page.getByRole("button", { name: "Merge…" }).click();
  const dialog = page.getByRole("dialog", { name: "Merge unit" });
  const merging = page.waitForRequest((request) => request.url().endsWith("/api/prs/merge"));
  await dialog.getByRole("button", { name: "Merge 4 pull requests" }).click();
  await merging;
  // Back to the list in the app while #311 merges.
  await page.evaluate(() => history.back());
  await expect(dialog).toBeHidden();
  const toast = page.locator(".local-toast");
  await expect(toast).toContainText("Merged 2 of 4 pull requests on GitHub", { timeout: 10_000 });
  await expect(toast).toContainText(
    "#313 was not merged, so #314 was not tried: Required checks have not passed yet.",
  );
  expect(w.merged).toEqual([311, 312]);
  await shoot(page, "unit-merge-left");
});

test("the merge dialog orders a unit by the bases GitHub answers", async ({ page }) => {
  // Listed on main, GitHub says #321 is stacked on #322's branch.
  const w: MergeWorld = {
    prs: [
      { number: 321, head: "answered-top", base: "main", created: "2026-11-01T10:00:00Z" },
      { number: 322, head: "answered-bottom", base: "main", created: "2026-11-02T10:00:00Z" },
    ],
    answered: { 321: "answered-bottom" },
    merged: [],
  };
  await routeMerges(page, w);
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await page.getByRole("button", { name: "Merge…" }).click();
  const dialog = page.getByRole("dialog", { name: "Merge unit" });
  const row = (n: number) => dialog.locator(`[data-unit-merge="${n}"]`);
  await expect(row(321)).toContainText(
    "Merges after #322, once GitHub moves it off #322's branch.",
  );
  expect(await mergeRows(dialog)).toEqual([322, 321]);
  await expect(row(321).getByRole("checkbox")).toBeChecked();
  await dialog.getByRole("button", { name: "Merge 2 pull requests" }).click();
  await expect(row(321)).toContainText("Merged");
  expect(w.merged).toEqual([322, 321]);
});

test("a unit's version menu says what changed in each version", async ({ page }) => {
  const answers: Answers = { groups: [unitGroup({ versions: 2 })], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/versions`),
    (route) =>
      route.fulfill({
        json: [
          {
            version: 2,
            model: "claude-sonnet-4-5",
            recorded_cost_usd: null,
            members: [
              { number: 7, head_sha: "c0ffee1234567890", review_version: 3 },
              { number: 11, head_sha: "beadfeed98765432", review_version: 1 },
            ],
            commits: [COMMITS[0]!.sha, COMMITS[1]!.sha],
          },
          {
            version: 1,
            model: "claude-sonnet-4-5",
            recorded_cost_usd: null,
            members: [{ number: 7, head_sha: "abcdef0123456789", review_version: 2 }],
          },
        ],
      }),
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await page.getByRole("button", { name: "Review version" }).click();
  const menu = page.getByRole("group", { name: "Review version options" });
  // Each note says what changed since the version before.
  await expect(menu).toContainText("#11 joined · #7 pushed · 2 commits joined");
  // Each note has the row's width under it, and describes its version.
  await expect(menu.getByRole("button", { name: "View v1" })).toHaveAccessibleDescription(
    "First review of 1 pull request",
  );
  await shoot(page, "unit-versions");
});

test("a person's group is approved and merged as a unit is", async ({ page }) => {
  // A group made with "Review together": no unit field, its latest review on
  // screen (the fixture's version 2 of #7).
  const { unit: _, ...group } = unitGroup({ versions: 2 });
  await routeUnit(page, { groups: [group], unit: unitView(OPEN) });
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await page.getByRole("button", { name: "Approve group…" }).click();
  await expect(page.getByRole("dialog", { name: "Approve group" })).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Merge…" }).click();
  await expect(page.getByRole("dialog", { name: "Merge group" })).toBeVisible();
});

test("a unit's last open pull request cannot be removed", async ({ page }) => {
  const answers: Answers = {
    groups: [unitGroup({ versions: 1 }, [7, 3])],
    unit: unitView([
      { number: 7, title: "Reuse the existing PR page", state: "open" },
      { number: 3, title: "Extract the review header", state: "merged" },
    ]),
  };
  await routeUnit(page, answers);
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await page.getByRole("button", { name: "1 to review · 1 merged · 1 issue · 1 session" }).click();
  const members = page.getByRole("region", { name: "Unit members" });
  // Merged work alone would be no unit, and #3 cannot be added back.
  const last = members.getByRole("button", { name: "Remove #7" });
  await expect(last).toBeDisabled();
  await expect(last).toHaveAttribute(
    "title",
    "A unit keeps at least one open pull request or commit",
  );
  await expect(members.getByRole("button", { name: "Remove #3" })).toBeEnabled();
  await expect(
    members.getByRole("button", { name: "Remove session Reuse the hosted PR page" }),
  ).toBeEnabled();
});

test("a person renames a unit, changes its members, combines it and splits it", async ({
  page,
}) => {
  test.slow();
  const other = {
    ...unitGroup({ versions: 0 }, [9]),
    id: "unit-e2e-other",
    name: "Keep the review head readable",
  };
  // DEMO-41 is only named by a pull request: no member to move or remove.
  const unit = unitView(OPEN);
  unit.issues.push({
    key: "DEMO-41",
    title: "Extract the review header",
    state: "Done",
    url: "https://linear.app/acme/issue/DEMO-41",
    method: "named_by",
    confidence: 0.8,
    reason: "Named by #7.",
  });
  const answers: Answers = { groups: [unitGroup({ versions: 1 }), other], unit };
  await routeUnit(page, answers);
  // What each change sent; the answers become the person's unit, as the
  // daemon answers after any change.
  const sent: { path: string; body: unknown }[] = [];
  let edits = 0;
  let refuse = "";
  const split = { ...unitGroup({ versions: 0 }, [7]), id: "unit-e2e-split", name: "Navigation" };
  await page.route(
    (url) => /\/api\/groups\/unit-e2e(\/combine|\/split)?$/.test(url.pathname),
    async (route) => {
      const request = route.request();
      if (request.method() === "GET") return route.fallback();
      if (refuse) {
        const message = refuse;
        refuse = "";
        return route.fulfill({ status: 400, json: { code: "invalid", message } });
      }
      sent.push({
        path: new URL(request.url()).pathname.replace(/^.*\/api\//, ""),
        body: request.postDataJSON(),
      });
      edits += 1;
      const [unit, ...rest] = answers.groups;
      answers.groups = [
        {
          ...unit!,
          updated_at: `2026-11-28T10:00:0${edits}Z`,
          unit: { ...unit!.unit, scoper: "manual" },
        },
        ...rest,
      ];
      answers.unit = { ...answers.unit, scoper: "manual" };
      if (request.url().endsWith("/split")) {
        answers.groups.push(split);
        return route.fulfill({ status: 201, json: split });
      }
      await route.fulfill({ json: answers.groups[0] });
    },
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await expect(page.getByText("Edited by you")).toHaveCount(0);
  await page.getByRole("button", { name: "2 pull requests · 2 issues · 1 session" }).click();
  const members = page.getByRole("region", { name: "Unit members" });
  await expect(members.getByRole("button", { name: "Remove DEMO-41" })).toHaveCount(0);
  // Narrow, a member's title takes the row's width: Remove shows over its
  // end on hover rather than keeping a column.
  await page.setViewportSize({ width: 420, height: 900 });
  // Both measured in one frame, once the resize has settled: two separate
  // reads can straddle the narrowing layout.
  const row = members.locator(".local-group-member").first();
  await expect
    .poll(() =>
      row.evaluate((el) => {
        const title = el.querySelector(".local-group-member-title")!;
        return el.getBoundingClientRect().right - title.getBoundingClientRect().right;
      }),
    )
    .toBeLessThan(24);
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(members.getByRole("link", { name: "Change how units are made" })).toHaveAttribute(
    "href",
    /page=repositories&repository=acme%2Fdemo&section=reviews$/,
  );

  // A refused change says why under the members, until a change goes through.
  refuse = "A review unit keeps at least one open pull request or commit.";
  await members.getByRole("button", { name: "Remove session Reuse the hosted PR page" }).click();
  await expect(members.getByRole("alert")).toContainText(
    "at least one open pull request or commit",
  );
  await shoot(page, "unit-edit-error");

  // Rename: the unit is marked as the person's. A name over the limit is
  // kept as typed and refused with how much it is over, not cut.
  await members.getByRole("button", { name: "Rename" }).click();
  const rename = page.getByRole("dialog", { name: "Rename unit" });
  await rename.getByLabel("Unit name").fill("n".repeat(85));
  await expect(rename.getByLabel("Unit name")).toHaveValue("n".repeat(85));
  await expect(rename.getByRole("status")).toHaveText(
    "A name has at most 80 characters: this one has 5 too many.",
  );
  await expect(rename.getByLabel("Unit name")).toHaveAccessibleDescription(
    "A name has at most 80 characters: this one has 5 too many.",
  );
  await expect(rename.getByRole("button", { name: "Rename" })).toBeDisabled();
  await rename.getByLabel("Unit name").fill("Notes for reviewers");
  await rename.getByRole("button", { name: "Rename" }).click();
  await expect(rename).toBeHidden();
  expect(sent.at(-1)).toEqual({ path: `groups/${ID}`, body: { name: "Notes for reviewers" } });
  await expect(page.getByText("Edited by you")).toBeVisible();
  await expect(members.getByRole("alert")).toHaveCount(0);

  // Remove a session, add a pull request, remove one.
  await members.getByRole("button", { name: "Remove session Reuse the hosted PR page" }).click();
  await expect.poll(() => sent.length).toBe(2);
  expect(sent.at(-1)!.body).toEqual({ remove: [{ type: "session", id: "live-e2e" }] });
  const add = members.getByLabel("Add pull request");
  const number = Number(await add.locator("option").nth(1).getAttribute("value"));
  await add.selectOption(String(number));
  await expect.poll(() => sent.length).toBe(3);
  expect(sent.at(-1)!.body).toEqual({ members: [7, 11, number] });
  await members.getByRole("button", { name: "Remove #11" }).click();
  await expect.poll(() => sent.length).toBe(4);
  expect(sent.at(-1)!.body).toEqual({ members: [7] });
  await shoot(page, "unit-edit-members");

  // Combine with another unit of the repository.
  await members.getByRole("button", { name: "Combine…" }).click();
  const combine = page.getByRole("dialog", { name: "Combine units" });
  await combine.getByLabel("Unit to add").selectOption(other.id);
  await shoot(page, "unit-edit-combine");
  await combine.getByRole("button", { name: "Combine" }).click();
  await expect(combine).toBeHidden();
  expect(sent.at(-1)).toEqual({ path: `groups/${ID}/combine`, body: { unit: other.id } });
  await shoot(page, "unit-edited");

  // Split some members off into a new unit.
  await members.getByRole("button", { name: "Split…" }).click();
  const dialog = page.getByRole("dialog", { name: "Split unit" });
  await dialog.getByLabel("New unit's name").fill("Navigation");
  await expect(dialog.getByRole("checkbox", { name: /DEMO-41/ })).toHaveCount(0);
  await dialog.getByRole("checkbox", { name: "#7 Reuse the existing PR page" }).check();
  await dialog.getByRole("checkbox", { name: "DEMO-42 Improve review navigation" }).check();
  await shoot(page, "unit-edit-split");
  await dialog.getByRole("button", { name: "Split" }).click();
  await expect(dialog).toBeHidden();
  expect(sent.at(-1)).toEqual({
    path: `groups/${ID}/split`,
    body: {
      name: "Navigation",
      members: [
        { type: "pull_request", id: "7" },
        { type: "linear_issue", id: "DEMO-42" },
      ],
    },
  });
  // The person goes on to the new unit.
  await expect(page).toHaveURL(/[?&]group=unit-e2e-split(&|$)/);
  await expect(page.getByRole("heading", { name: "Navigation" })).toBeVisible();
});

test("Edit unit opens the members at their controls, and Add says which unit a pull request is in", async ({
  page,
}) => {
  // #9 is in the fixture's approval unit, which it would leave; #10 is the
  // only open work of a unit of the person's, which cannot give it up.
  const persons = {
    ...unitGroup({ versions: 0 }, [10, 3]),
    id: "unit-e2e-persons",
    name: "Automatic reviews",
    unit: { kind: "feature", intent: "", scoper: "manual", merged: [3] },
  };
  const answers: Answers = {
    groups: [unitGroup({ versions: 1 }, [7, 11, 3]), persons],
    unit: unitView([...OPEN, { number: 3, title: "Extract the review header", state: "merged" }]),
  };
  await routeUnit(page, answers);
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  // The head names the scoper in words.
  await expect(page.getByText("Feature unit", { exact: true })).toHaveAttribute(
    "title",
    "Grouped by Agent session",
  );
  await page.getByRole("button", { name: "Edit unit" }).click();
  const members = page.getByRole("region", { name: "Unit members" });
  await expect(members.getByRole("button", { name: "Rename" })).toBeFocused();

  const add = members.getByLabel("Add pull request");
  await expect(add).toHaveAccessibleDescription(
    "Adding one that is in another unit moves it here.",
  );
  await expect(add.locator("option", { hasText: "#9 " })).toHaveText(
    /\(in Approve the fork's change\)$/,
  );
  const kept = add.locator("option", { hasText: "#10 " });
  await expect(kept).toHaveText(/\(the last open work of Automatic reviews: combine it instead\)$/);
  await expect(kept).toHaveAttribute("disabled", "");
  await expect(add.locator("option", { hasText: "#8 " })).not.toHaveText(/\(in /);
  await expect(
    members.getByText("Adding one that is in another unit moves it here."),
  ).toBeVisible();
  // Picking one from another unit names that unit and asks first.
  await add.selectOption("9");
  const move = page.getByRole("dialog", { name: "Move #9 to this unit?" });
  await expect(move).toContainText(
    "#9 is in \u201cApprove the fork's change\u201d. Adding it here takes it out of that unit",
  );
  await move.getByRole("button", { name: "Cancel" }).click();
  await expect(move).toBeHidden();

  // Remove shows once its row holds the keyboard's focus.
  const remove = members.getByRole("button", { name: "Remove #11" });
  await remove.focus();
  await expect(remove).toHaveCSS("opacity", "1");
  await shoot(page, "unit-edit-head", members);

  // The split dialog marks the merged pull request.
  await members.getByRole("button", { name: "Split…" }).click();
  const split = page.getByRole("dialog", { name: "Split unit" });
  await expect(
    split.getByRole("checkbox", { name: /#3 Extract the review header/ }),
  ).toHaveAccessibleName(/Merged$/);
  await expect(split.getByRole("checkbox", { name: /#7 Reuse/ })).not.toHaveAccessibleName(
    /Merged/,
  );
});

test("a unit combined into another says so and leads to it", async ({ page }) => {
  const answers: Answers = { groups: [unitGroup({ versions: 1 })], unit: unitView(OPEN) };
  await routeUnit(page, answers);
  await page.route(
    (url) => url.pathname.endsWith("/api/units/unit-e2e-gone"),
    (route) =>
      route.fulfill({
        json: {
          combined_into: { id: ID, title: "Review the pull requests of a session together" },
        },
      }),
  );
  await signIn(page);
  // As a "via unit" link of an approval leads there, with no page named.
  await go(page, "group=unit-e2e-gone");
  await expect(
    page.getByText(
      "This unit was combined into \u201cReview the pull requests of a session together\u201d",
    ),
  ).toBeVisible();
  await expect(page.getByText("Review group not found")).toHaveCount(0);
  await shoot(page, "unit-combined-away");
  await page
    .getByRole("link", { name: "Open Review the pull requests of a session together" })
    .click();
  await expect(page).toHaveURL(/[?&]group=unit-e2e(&|$)/);
  await expect(
    page.getByRole("heading", { name: "Review the pull requests of a session together" }),
  ).toBeVisible();

  // A group that is gone otherwise says so.
  await go(page, "page=pulls&group=unit-e2e-missing");
  await expect(page.getByText("This review group no longer exists")).toBeVisible();

  // A unit its scoper dropped is named a unit.
  await page.route(
    (url) => url.pathname.endsWith("/api/units/unit-e2e-removed"),
    (route) =>
      route.fulfill({
        status: 404,
        json: { code: "unit_removed", message: "The review unit was removed." },
      }),
  );
  await go(page, "page=pulls&group=unit-e2e-removed");
  await expect(page.getByText("Review unit not found")).toBeVisible();
  await expect(page.getByText("This review unit no longer exists")).toBeVisible();
});

test("Settings chooses the agent and model of unit reviews, saved by the daemon", async ({
  page,
}) => {
  await signIn(page);
  await go(page, "page=settings&section=reviews");
  const section = page.getByRole("region", { name: "Unit reviews" });
  const agent = section.getByLabel("Agent", { exact: true });
  // Until chosen, unit reviews follow the reviews' agent and model.
  await expect(agent).toHaveValue("");
  await expect(agent.locator("option:checked")).toHaveText(/^Same as reviews/);
  await expect(section.getByLabel("Model", { exact: true })).toHaveCount(0);
  // The save that carries a body, once the daemon answered it.
  const saved = (body: string) =>
    page.waitForResponse(
      (response) =>
        response.url().endsWith("/api/automatic") &&
        response.request().method() === "PUT" &&
        (response.request().postData() ?? "").includes(body),
    );
  await agent.selectOption("claude");
  const chosen = saved('"unit_model":"claude-opus-5-5"');
  await section.getByLabel("Model", { exact: true }).selectOption("claude-opus-5-5");
  expect((await chosen).ok()).toBe(true);
  await page.reload();
  await expect(agent).toHaveValue("claude");
  await expect(section.getByLabel("Model", { exact: true })).toHaveValue("claude-opus-5-5");
  await shoot(page, "unit-settings", section);
  // Following the reviews again keeps no model of its own.
  const reset = saved('"unit_backend":""');
  await agent.selectOption("");
  expect((await reset).ok()).toBe(true);
  await page.reload();
  await expect(agent).toHaveValue("");
  await expect(section.getByLabel("Model", { exact: true })).toHaveCount(0);
});

test("a unit of only the reader's own open pull requests cannot be approved", async ({ page }) => {
  // #10 and #11 are the reader's own in the fixture.
  const own = [
    { number: 10, title: "An automatically reviewed change", state: "open" },
    { number: 11, title: "A branch behind its base", state: "open" },
  ];
  await routeUnit(page, { groups: [unitGroup({ versions: 2 }, [10, 11])], unit: unitView(own) });
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  const button = page.getByRole("button", { name: "Approve unit…" });
  await expect(button).toBeDisabled();
  await expect(page.locator("span", { has: button })).toHaveAttribute(
    "title",
    "Every open pull request in this unit is your own, and GitHub doesn't let you approve your own pull request.",
  );
});

test("approving a unit through the daemon previews, approves and links the unit", async ({
  page,
}) => {
  await signIn(page);
  const groups = (await (
    await page.request.get(new URL("api/groups", page.url()).href)
  ).json()) as {
    groups: ReviewGroup[];
  };
  const unit = groups.groups.find((g) => g.name === "Approve the fork's change")!;
  const reset = async () => {
    // Leave #9's review record as the fixture had it for the other tests,
    // after leaving the page, whose window would save it again.
    const url = new URL("api/ui-state/review?key=acme%2Fdemo%239", page.url()).href;
    const origin = new URL(url).origin;
    await page.goto("about:blank");
    const record = (await (await page.request.get(url)).json()) as { revision: number };
    const written = await page.request.put(url, {
      headers: { Origin: origin },
      data: {
        revision: record.revision,
        mutation_id: `e2e-unit-approval:${Date.now()}`,
        value: { comments: [], note: "", sent: [] },
      },
    });
    expect(written.status()).toBe(200);
  };
  try {
    await go(page, `page=pulls&group=${unit.id}`);
    await page.getByRole("button", { name: "Approve unit…" }).click();
    const dialog = page.getByRole("dialog", { name: "Approve unit" });
    const preview = dialog.getByRole("list", { name: "Approval preview" });
    await expect(preview.getByText("Will approve #9 A fork requiring confirmation")).toBeVisible();
    // Merged as the decision log knows it, and one known nowhere.
    await expect(preview.getByText("Will skip #41 Name the fork's remote: merged")).toBeVisible();
    await expect(
      preview.getByText(/Will skip #40.*: its current state is not known/),
    ).toBeVisible();
    await shoot(page, "unit-approve-preview");
    // Posting to GitHub asks again. The approval here stays in baum: the
    // fixture's GitHub connection depends on the specs before (posting is
    // covered by approve_test.go).
    const github = dialog.getByRole("checkbox", {
      name: /Also approve each pull request on GitHub/,
    });
    await github.check();
    await expect(preview.getByText("Will approve #9 A fork requiring confirmation")).toBeVisible();
    await github.uncheck();
    await expect(preview.getByText("Will approve #9 A fork requiring confirmation")).toBeVisible();
    await dialog.getByRole("button", { name: "Approve" }).click();
    const result = dialog.getByRole("list", { name: "Approval", exact: true });
    await expect(result.getByText("Approved #9 A fork requiring confirmation")).toBeVisible();
    await expect(result.getByText("Skipped #41 Name the fork's remote: merged")).toBeVisible();
    await shoot(page, "unit-approve-result");
    await dialog.getByRole("button", { name: "Done" }).click();

    // Nothing is left to approve: the preview says so and Approve is off.
    await page.getByRole("button", { name: "Approve unit…" }).click();
    await expect(
      preview.getByText(
        "Will skip #9 A fork requiring confirmation: already approved at this commit",
      ),
    ).toBeVisible();
    await expect(dialog.getByText("Nothing in this unit can be approved now.")).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Approve" })).toBeDisabled();
    await shoot(page, "unit-approve-nothing");
    await dialog.getByRole("button", { name: "Cancel" }).click();

    // The pull request's page says it was approved via the unit.
    await go(page, "repository=acme%2Fdemo&pr=9");
    await expect(page.locator("[data-review-button]").first()).toHaveAttribute(
      "title",
      /^You approved this via unit Approve the fork's change/,
    );
  } finally {
    await reset();
  }
});

test("a preview that could not be read is tried again", async ({ page }) => {
  await routeUnit(page, { groups: [unitGroup({ versions: 2 })], unit: unitView(OPEN) });
  let fail = true;
  await page.route(
    (url) => url.pathname.endsWith(`/api/groups/${ID}/approve`),
    (route) =>
      fail
        ? route.fulfill({
            status: 503,
            json: {
              code: "unavailable",
              message: "The pull requests' current state could not be read. Try again.",
            },
          })
        : route.fulfill({
            json: { version: 2, approved: [{ number: 7, head_sha: "abc1234" }], skipped: [] },
          }),
  );
  await signIn(page);
  await go(page, `page=pulls&group=${ID}`);
  await page.getByRole("button", { name: "Approve unit…" }).click();
  const dialog = page.getByRole("dialog", { name: "Approve unit" });
  await expect(
    dialog.getByText("The pull requests' current state could not be read.", { exact: false }),
  ).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Approve" })).toBeDisabled();
  fail = false;
  await dialog.getByRole("button", { name: "Retry" }).click();
  await expect(dialog.getByText("Will approve #7 Reuse the existing PR page")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Approve" })).toBeEnabled();
});
