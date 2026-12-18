import { expect, type Locator, type Page } from "@playwright/test";

/** Shows a view or a person of the left column, adding it when the column
 *  does not list it: the fixture's daemon keeps what another test added. */
export async function pickFromColumn(page: Page, add: "Add view" | "Add person", name: string) {
  const nav = page.getByRole("navigation", { name: "Views and people" });
  const listed = nav.locator("[data-item]").filter({ hasText: name });
  // The people come last, so with them the column lists all it will.
  await nav
    .locator('[data-item*="@"]')
    .or(nav.locator("summary").filter({ hasText: "Add person" }))
    .first()
    .waitFor();
  if ((await listed.count()) > 0) return listed.click();
  await nav.locator("summary").filter({ hasText: add }).click();
  await nav.getByRole("combobox", { name: add }).fill(name);
  await nav.getByRole("option").first().click();
}

/** A large repository's feature directory, served in place of the fixture
 *  daemon's: `count` features by `people` people, with the views, orders,
 *  filters, facets and cursors of `api/timeline/features` and `facets`. */
export async function mockFeatureDirectory(page: Page, count = 320, peopleCount = 24) {
  const DAY = 86_400_000;
  const now = Date.now();
  const names = ["Ada", "Grace", "Alan", "Edsger", "Barbara", "Donald", "Ken", "Dennis"];
  const surnames = ["Lovelace", "Hopper", "Turing", "Dijkstra", "Liskov", "Knuth", "Thompson"];
  const people = Array.from({ length: peopleCount }, (_, index) => {
    const name = `${names[index % names.length]} ${surnames[index % surnames.length]}`;
    const email = `person${index}@example.com`;
    return { email, name: `${name} ${index + 1}`, login: `person${index}`, avatar_url: null };
  });
  const topics = ["search", "export", "sync", "review", "billing", "onboarding", "settings"];
  const verbs = ["Faster", "Offline", "Shared", "Bulk", "Scheduled", "Audited", "Local"];
  const statuses = ["in_progress", "shipped", "shipped", "in_progress", "abandoned"] as const;
  const features = Array.from({ length: count }, (_, index) => {
    const topic = topics[index % topics.length]!;
    const last = new Date(now - ((index * 7) % 120) * DAY - (index % 24) * 3_600_000);
    const keys = index % 7;
    const decision = (n: number) => ({
      id: `mock-decision-${index}-${n}`,
      session_id: `mock-session-${index}`,
      turn: n + 1,
      who: n % 2 ? "agent" : "human",
      category: "behavior",
      summary: `Keep ${topic} ${["paged", "cached", "per tenant", "in one place"][n % 4]}`,
    });
    const author = people[index % peopleCount]!;
    return {
      id: `mock-feature-${index}`,
      repository: { id: "acme/demo", full_name: "acme/demo" },
      title: `${verbs[index % verbs.length]} ${topic} ${index + 1}`,
      description: `Lets a team ${topic} without leaving the app, one of ${count} mock features.`,
      status: statuses[index % statuses.length]!,
      first_activity_at: new Date(last.getTime() - 5 * DAY).toISOString(),
      last_activity_at: last.toISOString(),
      summary_pending: false,
      people: [author, people[(index * 5 + 3) % peopleCount]!],
      pull_request_count: 1 + (index % 4),
      session_count: 1 + (index % 3),
      decision_count: keys + 3,
      key_decisions: Array.from({ length: Math.min(keys, 3) }, (_, n) => decision(n)),
      key_count: keys,
      other_count: 3,
      top_key_decision: keys
        ? {
            ...decision(0),
            decided_at: last.toISOString(),
            person: author,
            vendor: "claude-code",
            superseded: false,
            file_count: 2,
            key: true,
          }
        : null,
    };
  });
  type Feature = (typeof features)[number];
  const age = (feature: Feature) => now - Date.parse(feature.last_activity_at);
  const inView: Record<string, (feature: Feature) => boolean> = {
    in_progress: (feature) => feature.status === "in_progress",
    changed_week: (feature) => age(feature) < 7 * DAY,
    shipped_recent: (feature) => feature.status === "shipped" && age(feature) < 30 * DAY,
    older: (feature) => feature.status === "shipped" && age(feature) >= 30 * DAY,
    abandoned: (feature) => feature.status === "abandoned",
  };
  const matching = (params: URLSearchParams, skip: "view" | "person" | "") =>
    features.filter((feature) => {
      const view = params.get("view");
      if (skip !== "view" && view && !inView[view]!(feature)) return false;
      const person = params.get("person");
      if (skip !== "person" && person && !feature.people.some((each) => each.email === person))
        return false;
      const q = params.get("q")?.toLowerCase();
      if (q && !`${feature.title} ${feature.description}`.toLowerCase().includes(q)) return false;
      const wanted = params.getAll("status");
      return wanted.length === 0 || wanted.includes(feature.status);
    });
  /** The features a list's read keeps, in its order. */
  const listed = (params: URLSearchParams) => {
    const rows = matching(params, "");
    const sort = params.get("sort");
    if (sort === "key") rows.sort((a, b) => b.key_count - a.key_count);
    else if (sort === "title") rows.sort((a, b) => a.title.localeCompare(b.title));
    else rows.sort((a, b) => age(a) - age(b));
    return rows;
  };
  await page.route("**/api/timeline/features?**", (route: Route) => {
    const params = new URL(route.request().url()).searchParams;
    const rows = listed(params);
    const from = Number(params.get("cursor") ?? 0);
    const limit = Number(params.get("limit") ?? 50);
    const next = from + limit < rows.length ? String(from + limit) : null;
    return route.fulfill({
      json: { features: rows.slice(from, from + limit), next_cursor: next },
    });
  });
  await page.route("**/api/timeline/facets**", (route: Route) => {
    const params = new URL(route.request().url()).searchParams;
    const unviewed = matching(params, "view");
    const views = { all: unviewed.length } as Record<string, number>;
    for (const [view, test] of Object.entries(inView)) views[view] = unviewed.filter(test).length;
    const unpersoned = matching(params, "person");
    const counts = people
      .map((person) => ({
        ...person,
        feature_count: unpersoned.filter((feature) =>
          feature.people.some((each) => each.email === person.email),
        ).length,
      }))
      .filter((person) => person.feature_count > 0)
      .sort((a, b) => b.feature_count - a.feature_count);
    return route.fulfill({
      json: { views, people: counts, repositories: { "acme/demo": views.all } },
    });
  });
  // The first person is the user.
  await page.route("**/api/timeline/people**", (route: Route) =>
    route.fulfill({ json: { people: [{ ...people[0], decision_count: count }] } }),
  );
  await page.route("**/api/timeline/features/people**", (route: Route) =>
    route.fulfill({
      json: { people: people.map((person) => ({ ...person, feature_count: 1 })) },
    }),
  );
  await page.route("**/api/timeline/features/mock-feature-*", (route: Route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1)!);
    const feature = features.find((each) => each.id === id);
    if (!feature) return route.fallback();
    // A person's rename or description, each field pinned.
    if (route.request().method() === "PATCH") {
      const body = route.request().postDataJSON() as { title?: string; description?: string };
      if (body.title !== undefined && body.title.trim() === "")
        return route.fulfill({ status: 400, json: { message: "A title of 1 to 120 characters" } });
      // A refusal the dialog says as the server words it.
      if (body.title === "Refused title")
        return route.fulfill({
          status: 400,
          json: { message: "The change is merged into another" },
        });
      if (body.title !== undefined) feature.title = body.title;
      if (body.description !== undefined) feature.description = body.description;
      return route.fulfill({
        json: {
          id,
          title: feature.title,
          description: feature.description,
          pinned: Object.keys(body),
        },
      });
    }
    return route.fulfill({
      json: {
        feature: { ...feature, digest: feature.description },
        pull_requests: [],
        sessions: [],
      },
    });
  });
  return { features, people, listed };
}

/** Picks an action from the ⋯ beside an open feature's title. */
export async function featureAction(page: Page, name: string) {
  await page
    .locator(".feature-page-title")
    .getByRole("button", { name: /^Actions for/ })
    .click();
  await page.getByRole("menuitem").filter({ hasText: name }).click();
}

/** What the ⋯ beside an open feature's title offers. */
export async function featureActions(page: Page): Promise<string[]> {
  await page
    .locator(".feature-page-title")
    .getByRole("button", { name: /^Actions for/ })
    .click();
  const labels = await page
    .getByRole("menu")
    .locator(".context-menu-label")
    .evaluateAll((each) => each.map((label) => label.firstChild?.textContent ?? ""));
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  return labels;
}

/** Opens a change record in place, if it is not. */
export async function openRecord(record: Locator) {
  const line = record.locator("button[aria-expanded][aria-controls]").first();
  if ((await line.getAttribute("aria-expanded")) === "false")
    await line.click({ position: { x: 12, y: 12 } });
  await expect(line).toHaveAttribute("aria-expanded", "true");
}
