import { expect, test } from "@playwright/test";
import type { Entry, ReviewGroup, Snapshot } from "../src/api";
import { launchURL } from "./inbox-helpers";

test.afterEach(async ({ page }) => {
  // A background index poll may still be in flight when the page closes.
  await page.unrouteAll({ behavior: "ignoreErrors" });
});

test("a stack follows its first open PR from waiting to ready while another member needs fixing", async ({
  page,
}) => {
  let ready = false;
  const group: ReviewGroup = {
    id: "placement-stack",
    repository: "acme/demo",
    name: "Session loading stack",
    members: [1109, 1111],
    stack: true,
    created_at: "",
    updated_at: "",
    version_count: 0,
    latest: null,
    risk_score: null,
    reviewed: [],
    outdated: false,
  };
  await page.route(
    (url) => url.pathname.endsWith("/api/index"),
    async (route) => {
      const response = await route.fetch();
      const snapshot = (await response.json()) as Snapshot;
      const original = snapshot.entries[0]!;
      const member = (
        number: number,
        state: Pick<Entry, "checks" | "merge" | "unresolved">,
      ): Entry => ({
        ...original,
        ...state,
        review: "commented",
        historical: false,
        version_count: 0,
        latest: null,
        risk_score: null,
        pull_request: {
          ...original.pull_request,
          ...state,
          review: "commented",
          repository: "acme/demo",
          number,
          title: number === 1109 ? "First PR" : "Later PR",
          url: `https://github.com/acme/demo/pull/${number}`,
          head_ref: number === 1109 ? "first" : "later",
          base_ref: number === 1109 ? "main" : "first",
          authored_by_me: true,
          review_requested_from_me: false,
          review_required: false,
          draft: false,
          state: "OPEN",
          behind: false,
        },
      });
      await route.fulfill({
        response,
        json: {
          ...snapshot,
          entries: [
            member(1109, {
              checks: ready ? "passing" : "running",
              merge: ready ? "ready" : "blocked",
              unresolved: 0,
            }),
            member(1111, { checks: "passing", merge: "ready", unresolved: 1 }),
          ],
        },
      });
    },
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/groups"),
    (route) => route.fulfill({ json: { groups: [group] } }),
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/prs"),
    (route) => route.fulfill({ json: [] }),
  );
  await page.route(
    (url) => url.pathname.endsWith("/api/jobs"),
    (route) => route.fulfill({ json: { jobs: [] } }),
  );
  await page.goto(await launchURL());
  const waiting = page.getByRole("region", { name: "Waiting", exact: true });
  await expect(waiting.locator(".upnext-row-title")).toHaveText("Session loading stack");
  await expect(page.getByRole("heading", { name: /^Hand to an agent/ })).toHaveCount(0);
  await page
    .getByRole("button", { name: "Show the pull requests of Session loading stack", exact: true })
    .click();
  await expect(waiting.locator("button.upnext-row").filter({ hasText: "First PR" })).toContainText(
    "Checks running",
  );
  await expect(waiting.locator("button.upnext-row").filter({ hasText: "Later PR" })).toContainText(
    "1 unresolved thread",
  );
  ready = true;
  await page.reload();
  await expect(
    page
      .getByRole("region", { name: "Ready to merge", exact: true })
      .locator(".upnext-row-title")
      .first(),
  ).toHaveText("Session loading stack");
  await expect(page.getByRole("heading", { name: /^Hand to an agent/ })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Merge all/ })).toHaveCount(0);
});

for (const stack of [false, true]) {
  test(`a ${stack ? "stack" : "group"} whose pull requests the reader all approved asks for no review`, async ({
    page,
  }) => {
    let approved = [1201];
    const name = stack ? "Settings stack" : "Settings group";
    await page.route(
      (url) => url.pathname.endsWith("/api/index"),
      async (route) => {
        const response = await route.fetch();
        const snapshot = (await response.json()) as Snapshot;
        const original = snapshot.entries[0]!;
        const member = (number: number): Entry => ({
          ...original,
          review: "",
          historical: false,
          version_count: 0,
          latest: null,
          risk_score: null,
          pull_request: {
            ...original.pull_request,
            review: "",
            repository: "acme/demo",
            number,
            title: number === 1201 ? "Settings: save on blur" : "Settings: undo a save",
            url: `https://github.com/acme/demo/pull/${number}`,
            head_ref: number === 1201 ? "save" : "undo",
            base_ref: stack && number === 1202 ? "save" : "main",
            authored_by_me: false,
            review_requested_from_me: true,
            draft: false,
            state: "OPEN",
          },
        });
        await route.fulfill({
          response,
          json: { ...snapshot, entries: [member(1201), member(1202)] },
        });
      },
    );
    await page.route(
      (url) => url.pathname.endsWith("/api/groups"),
      (route) =>
        route.fulfill({
          json: {
            groups: [
              {
                id: "settled-group",
                repository: "acme/demo",
                name,
                members: [1201, 1202],
                stack,
                approved,
                created_at: "",
                updated_at: "",
                version_count: 0,
                latest: null,
                risk_score: null,
                reviewed: [],
                outdated: false,
              } satisfies ReviewGroup,
            ],
          },
        }),
    );
    await page.route(
      (url) => url.pathname.endsWith("/api/jobs"),
      (route) => route.fulfill({ json: { jobs: [] } }),
    );
    await page.goto(await launchURL());
    const eyes = page.getByRole("region", { name: "Needs your eyes", exact: true });
    await expect(eyes.getByText(name)).toBeVisible();
    await page.goto(new URL("?page=pulls", page.url()).toString());
    const requested = page.getByRole("region", { name: "Review requested", exact: true });
    await expect(requested.getByText(name)).toBeVisible();

    // The reader approves the other one too: nothing is left to review.
    approved = [1201, 1202];
    await page.reload();
    const other = page.getByRole("region", { name: "Other pull requests", exact: true });
    await expect(other.getByText(name)).toBeVisible();
    await expect(page.getByRole("region", { name: "Review requested", exact: true })).toHaveCount(
      0,
    );
    await page.goto(new URL("?page=inbox", page.url()).toString());
    await expect(page.locator(".upnext-row-title").first()).toBeVisible();
    await expect(page.getByRole("region", { name: "Needs your eyes", exact: true })).toHaveCount(0);
  });
}
