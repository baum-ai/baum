import { mkdir } from "node:fs/promises";
import { expect, type Locator, test, type Page, type Route } from "@playwright/test";
import {
  featureAction,
  featureActions,
  mockFeatureDirectory,
  openRecord,
} from "./feature-directory";
import { launchURL } from "./inbox-helpers";

// The Features page as the area tree: one repository whose features sit in
// product areas, served by a mock of the directory's and the areas' reads
// and edits in place of the fixture daemon's.

type Area = {
  id: string;
  name: string;
  description: string;
  paths: string[];
  state: string;
  merged_into?: string;
  pinned: string[];
  parent_id?: string;
  depth?: number;
};
type Change = {
  id: string;
  at: string;
  kind: string;
  actor: string;
  login?: string;
  prompt_version?: string;
  area_id?: string;
  reason: string;
  detail: Record<string, unknown>;
  unsure?: boolean;
  responds_to?: string;
  responses?: Change[];
};

/** The branches the map is viewed from with `branches`: daniel/sync has an
 *  open pull request with the settings code main lacks and app/share; a
 *  branch closed unmerged had app/abandoned, which Sync keeps. */
const BRANCHES = [
  { name: "daniel/sync", pull: 1582, title: "Desktop sync" },
  { name: "fix (#1590)", pull: 1590, title: "A fork's fix", fork: true },
  { name: "paul/try", title: "" },
];
const branchOnly = new Map([
  ["app/share", ["daniel/sync"]],
  ["app/abandoned", [] as string[]],
]);
/** Where each of the paths the branch viewed lacks is. */
const elsewhereOf = (paths: string[], branch: string) =>
  paths
    .filter((p) => branchOnly.has(p) && !(branch === "daniel/sync" && p === "app/share"))
    .map((path) => ({ path, branches: branchOnly.get(path)! }));

/** acme/demo with `count` features, their areas by topic (onboarding and
 *  settings under no area) and the areas' edits, which change the areas
 *  served and add a person's change record each. With `branches`, the map
 *  is viewed from branches (BRANCHES): on main the settings features are
 *  not there yet. With `featureChanges`, the log also holds the model's
 *  feature changes and a person's rename, which take responses
 *  (`responses` lists the bodies sent). With `unsure`, its newest entries
 *  are that many placements the evidence does not back: one favouring
 *  another feature, one favouring a feature merged since ("merged-feature"),
 *  and the rest, whose files are not known, favouring none. A person sets a
 *  feature's area by its page, with a record Undo answers; the last feature
 *  has nothing else in it and goes when that is given back. With `rebuilt`,
 *  the map has Invoices inside Billing and the log a record of what a
 *  rebuild carried over: "old-feature" and "old-favoured" were made again,
 *  "old-gone" was not. */
async function mockAreas(
  page: Page,
  {
    count = 42,
    withAreas = true,
    other = false,
    branches = false,
    featureChanges = false,
    unsure = 0,
    rebuilt = false,
  } = {},
) {
  await page.route("**/api/timeline/repositories", (route) =>
    route.fulfill({
      json: {
        decisions_enabled: true,
        repositories: [
          { repository: "acme/demo" },
          ...(other ? [{ repository: "acme/other" }] : []),
        ],
        turned_off: [],
      },
    }),
  );
  const { features, listed } = await mockFeatureDirectory(page, count, 6);
  const topicOf = (title: string) => title.split(" ")[1]!;
  let next = 0;
  const area = (
    name: string,
    description: string,
    paths: string[],
    topics: string[],
    weight = 5,
  ) => ({
    id: `area-${++next}`,
    name,
    description,
    paths,
    state: "active",
    pinned: [] as string[],
    topics,
    weight,
  });
  const areas: (Area & { topics: string[]; weight: number })[] = withAreas
    ? [
        area(
          "Search",
          "Finding features, files and decisions",
          ["app/search", "app/export"],
          ["search", "export"],
          40,
        ),
        area(
          "Sync",
          "Keeping the feature log the same on every computer",
          branches ? ["app/sync", "app/abandoned"] : ["app/sync"],
          ["sync"],
          30,
        ),
        area("Reviews", "Reviewing pull requests in the app", ["app/reviews"], ["review"], 20),
        area("Billing", "Plans, seats and invoices", ["app/billing"], ["billing"], 10),
      ]
    : [];
  if (rebuilt)
    areas.push({
      ...area("Invoices", "Invoices and their PDFs", ["app/billing/invoices"], [], 2),
      parent_id: "area-4",
      depth: 1,
    });
  /** The areas people set, by feature. */
  const set = new Map<string, string>();
  const minute = 60_000;
  const changes: Change[] = withAreas
    ? [
        {
          id: "change-2",
          at: new Date(Date.now() - 30 * minute).toISOString(),
          kind: "feature_moved",
          actor: "code",
          area_id: "area-3",
          reason: "Moved from Search to Reviews: #12 changed app/reviews",
          detail: { feature: features[3]!.id, from: "area-1", to: "area-3" },
        },
        {
          id: "change-1",
          at: new Date(Date.now() - 600 * minute).toISOString(),
          kind: "create",
          actor: "model",
          prompt_version: "feature-areas-v1",
          area_id: "area-1",
          reason: "The search and export code serve one job",
          detail: {},
        },
      ]
    : [];
  const pull = (
    id: string,
    minutes: number,
    kind: string,
    number: number,
    title: string,
    to: string,
    reason: string,
    from = "",
  ): Change => ({
    id,
    at: new Date(Date.now() - minutes * minute).toISOString(),
    kind,
    actor: "model",
    prompt_version: "feature-assign-v3",
    reason,
    detail: { feature: to, pull_request: number, pull_title: title, from, to },
  });
  if (rebuilt)
    changes.unshift({
      id: "change-c1",
      at: new Date(Date.now() - 12 * minute).toISOString(),
      kind: "carried_over",
      actor: "code",
      reason:
        "Carried over to the rebuilt changes: 9 pinned pull requests, 8 titles and descriptions, 1 set area, 3 rejections; 2 waiting for a later rebuild; 1 not carried",
      detail: {
        version: 4,
        previous_version: 3,
        features: features.slice(0, 9).map((each, index) => ({
          from: `old-${index}`,
          feature: each.id,
          title: each.title,
          ...(index === 1 ? { created: true } : {}),
          pull_requests: index === 0 ? [31, 34] : index === 1 ? [35] : [],
          fields: index === 0 ? ["title", "description"] : ["title"],
          ...(index === 0 ? { area_override: "area-5" } : {}),
        })),
        no_feature: [40, 41],
        rejections: [
          { kind: "pull", item: "36", rejected: features[2]!.id, title: features[2]!.title },
          {
            kind: "pull",
            item: "37",
            rejected: features[3]!.id,
            title: features[3]!.title,
            retry: true,
          },
          {
            kind: "feature",
            item: features[4]!.id,
            item_title: features[4]!.title,
            rejected: features[5]!.id,
            title: features[5]!.title,
          },
        ],
        not_carried: [
          {
            what: "title",
            feature: "old-gone",
            title: "Plan upgrades",
            value: "Plan upgrades",
            reason: "no rebuilt change holds enough of its pull requests",
            waiting: true,
          },
          {
            what: "area",
            feature: "old-gone",
            title: "Plan upgrades",
            value: "area-4",
            reason: "no rebuilt change holds enough of its pull requests",
            waiting: true,
          },
          {
            what: "rejection",
            feature: "old-gone",
            title: "Plan upgrades",
            item: "pull:38",
            reason: "none of its pull requests are in the rebuilt changes",
          },
        ],
      },
    });
  if (featureChanges)
    changes.unshift(
      {
        id: "change-f5",
        at: new Date(Date.now() - 2 * minute).toISOString(),
        kind: "feature_renamed",
        actor: "person",
        login: "grace",
        reason: `Renamed to ${features[6]!.title}`,
        detail: { feature: features[6]!.id, from: "Old name", to: features[6]!.title },
      },
      pull(
        "change-f4",
        4,
        "pull_placed",
        15,
        "Invoice totals",
        features[3]!.id,
        "Adds to the review flow",
      ),
      pull(
        "change-f3",
        6,
        "pull_moved",
        12,
        "Faster search paging",
        features[0]!.id,
        "Continues the search paging work",
        features[1]!.id,
      ),
      pull(
        "change-f2",
        8,
        "feature_started",
        14,
        "Offline export",
        "gone-feature",
        "A new outcome: offline export",
      ),
      {
        id: "change-f1",
        at: new Date(Date.now() - 20 * minute).toISOString(),
        kind: "feature_merged",
        actor: "model",
        prompt_version: "feature-consolidate-v2",
        reason: "Both add shared sync",
        detail: {
          survivor: features[2]!.id,
          duplicate: features[9]!.id,
          titles: { survivor: features[2]!.title, duplicate: features[9]!.title },
        },
      },
    );
  const unsurePull = (index: number): Change => {
    const [on, started, unknown] = [features[0]!, features[11]!, features[2]!];
    if (index === 0) {
      const made = pull(
        "change-u0",
        1,
        "pull_placed",
        21,
        "Retry a failed export upload",
        on.id,
        "Improves how results are fetched",
      );
      Object.assign(made.detail, {
        unsure_reason: `Placed in ${on.title}, but most of its code is in ${features[1]!.title}`,
        favoured: features[1]!.id,
        favoured_title: features[1]!.title,
      });
      return { ...made, unsure: true };
    }
    if (index === 1) {
      const made = pull(
        "change-u1",
        2,
        "feature_started",
        22,
        "Seat limits on the plan page",
        started.id,
        "A new outcome: seat limits",
      );
      Object.assign(made.detail, {
        unsure_reason: `Started ${started.title}, but half of its code is in Plan upgrades`,
        favoured: "merged-feature",
        favoured_title: "Plan upgrades",
      });
      return { ...made, unsure: true };
    }
    const made = pull(
      `change-u${index}`,
      index + 1,
      "pull_placed",
      21 + index,
      `Tidy the sync queue, part ${index - 1}`,
      unknown.id,
      `Continues the sync work, part ${index - 1}`,
    );
    made.detail.unsure_reason = `Placed in ${unknown.title}, but the files it touches are not known`;
    return { ...made, unsure: true };
  };
  changes.unshift(...Array.from({ length: unsure }, (_, index) => unsurePull(index)));
  changes.sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  // A merged feature's address answers with the one it is in.
  await page.route("**/api/timeline/features/merged-feature", (route: Route) =>
    route.fulfill({ json: { feature: features[4]!, pull_requests: [], sessions: [] } }),
  );
  // One of before a rebuild answers with the feature made of it, or as
  // archived without one.
  await page.route("**/api/timeline/features/old-*", (route: Route) => {
    const id = new URL(route.request().url()).pathname.split("/").at(-1);
    const now = features[id === "old-favoured" ? 5 : 4]!;
    return route.fulfill({
      json:
        id === "old-gone"
          ? { archived: true }
          : {
              rebuilt: true,
              feature: { ...now, digest: null, ...homeOf(now) },
              pull_requests: [],
              sessions: [],
            },
    });
  });
  const home = (feature: (typeof features)[number]) =>
    active().find((each) => each.id === set.get(feature.id)) ??
    active().find((each) => each.topics.includes(topicOf(feature.title)));
  const homeOf = (feature: (typeof features)[number]) => ({
    area_id: home(feature)?.id ?? "",
    area_set_by_person: set.has(feature.id),
  });
  const nameOf = (id: string) => areas.find((each) => each.id === id)?.name;
  /** Puts the feature in the area, "" for its code's, as a record's detail. */
  const setArea = (feature: (typeof features)[number], to: string) => {
    const [from, previous] = [home(feature)?.id ?? "", set.get(feature.id) ?? ""];
    if (to) set.set(feature.id, to);
    else set.delete(feature.id);
    return {
      feature: feature.id,
      title: feature.title,
      area_override: to,
      previous,
      from,
      to: home(feature)?.id ?? "",
    };
  };
  const last = features.at(-1)!;
  await page.route("**/api/timeline/features/mock-feature-*", (route: Route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1)!);
    const feature = features.find((each) => each.id === id);
    if (!feature) return route.fulfill({ status: 404, body: "404 page not found" });
    if (route.request().method() === "GET")
      return route.fulfill({
        json: {
          feature: { ...feature, digest: feature.description, ...homeOf(feature) },
          pull_requests: [],
          sessions: [],
        },
      });
    const to = route.request().postDataJSON().area_id as string | undefined;
    if (to === undefined) return route.fallback();
    if (to && !active().some((each) => each.id === to))
      return route.fulfill({ status: 400, json: { message: "Pick an active area" } });
    const detail = setArea(feature, to);
    record(
      "feature_area_set",
      to,
      to
        ? `Put ${feature.title} in ${nameOf(to)}`
        : `Put ${feature.title} back in the area of its code`,
      detail,
    );
    if (!to && feature === last) {
      features.pop();
      return route.fulfill({ json: { id, deleted: true } });
    }
    return route.fulfill({
      json: {
        id,
        title: feature.title,
        description: feature.description,
        pinned: [],
        ...homeOf(feature),
      },
    });
  });
  const responses: Record<string, unknown>[] = [];
  const titleOf = (target: string) =>
    target === "new"
      ? "a new change"
      : (features.find((each) => each.id === target)?.title ??
        areas.find((each) => each.id === target)?.name ??
        target);
  await page.route("**/api/timeline/areas/changes/*/respond", (route: Route) => {
    const id = new URL(route.request().url()).pathname.split("/").at(-2)!;
    const body = route.request().postDataJSON();
    responses.push(body);
    const entry = changes.find((each) => each.id === id)!;
    if (entry.kind === "feature_merged" && body.action === "undo")
      return route.fulfill({
        status: 409,
        json: { message: "What was merged is no longer as the merge left it" },
      });
    // A response that sets a feature's area, or undoes a person's setting.
    const of = features.find((each) => each.id === entry.detail.feature);
    if (of && ["feature_area_set", "feature_moved"].includes(entry.kind)) {
      const undo = body.action === "undo";
      if (undo && (set.get(of.id) ?? "") !== entry.detail.area_override)
        return route.fulfill({
          status: 409,
          json: { message: "The area set for the change is another one now" },
        });
      const keep = body.action === "keep";
      const to = String(undo ? entry.detail.previous : keep ? entry.detail.to : body.target);
      const said = undo
        ? to
          ? `Undid: set the area of ${of.title} back to ${nameOf(to)}`
          : `Undid: put ${of.title} back in the area of its code`
        : `${keep ? "Kept" : "Put"} ${of.title} in ${nameOf(to)}`;
      entry.responses = [
        ...(entry.responses ?? []),
        {
          id: `${id}-r${responses.length}`,
          at: new Date().toISOString(),
          kind: undo ? "undone" : keep ? "kept" : "moved",
          actor: "person",
          login: "ada",
          reason: said,
          detail: setArea(of, to),
          responds_to: id,
        },
      ];
      return route.fulfill({ json: { change: entry } });
    }
    const number = entry.detail.pull_request;
    const subject = number ? `#${number}` : strings(entry.detail.paths).join(", ") || "it";
    const put =
      body.target === "none"
        ? `Left ${subject} out of any change`
        : `Put ${subject} in ${titleOf(body.target)}`;
    const [kind, reason] =
      body.action === "keep"
        ? ["kept", number ? `Kept #${number} in ${titleOf(String(entry.detail.to))}` : "Kept"]
        : body.action === "undo"
          ? ["undone", "Undid it"]
          : body.action === "move"
            ? ["moved", put]
            : body.retry
              ? ["wrong", `Marked wrong: ${subject} is placed again`]
              : ["wrong", `Marked wrong: ${put[0]!.toLowerCase()}${put.slice(1)}`];
    entry.responses = [
      ...(entry.responses ?? []),
      {
        id: `${id}-r${responses.length}`,
        at: new Date().toISOString(),
        kind,
        actor: "person",
        login: "ada",
        reason,
        detail: {},
        responds_to: id,
      },
    ];
    return route.fulfill({ json: { change: entry } });
  });
  await page.route("**/api/timeline/features/gone-feature", (route: Route) =>
    route.fulfill({ status: 404, body: "404 page not found" }),
  );
  const record = (
    kind: string,
    id: string,
    reason: string,
    detail: Record<string, unknown> = {},
    actor = "person",
  ) =>
    changes.unshift({
      id: `change-${changes.length + 1}`,
      at: new Date().toISOString(),
      kind,
      actor,
      ...(actor === "person" ? { login: "ada" } : {}),
      area_id: id,
      reason,
      detail,
    });
  // A name another active area has, in any case, is refused.
  const named = (name: string, except = "") =>
    active().find((each) => each.id !== except && each.name.toLowerCase() === name.toLowerCase());
  const refuse = (route: Route, name: string) =>
    route.fulfill({
      status: 400,
      json: { message: `Another area is already named ${named(name)!.name}` },
    });
  // The paths an edit takes from the other areas holding them.
  const take = (id: string, paths: string[]) =>
    active().flatMap((other) => {
      if (other.id === id) return [];
      const taken = other.paths.filter((p) => paths.includes(p));
      other.paths = other.paths.filter((p) => !taken.includes(p));
      return taken.map((path) => ({ path, from: other.name }));
    });
  const active = () => areas.filter((each) => each.state === "active");
  const view = (branch = "") => {
    const onBranch = branches && branch === "daniel/sync";
    const shown = active().sort((a, b) => a.name.localeCompare(b.name));
    const share = (index: number) => 1 - (index % 5) / 10;
    return {
      repository: "acme/demo",
      areas: shown.map(({ topics: _, ...each }) => ({
        ...each,
        features: features
          .map((feature, index) => ({
            id: feature.id,
            title: feature.title,
            share: share(index),
            area_set_by_person: set.has(feature.id),
          }))
          .filter((_, index) => home(features[index]!)?.id === each.id)
          .sort((a, b) => b.share - a.share),
        // The first Search feature has a third of its code in Sync.
        secondary:
          each.name === "Sync"
            ? [{ id: features[0]!.id, title: features[0]!.title, share: 0.34 }]
            : [],
        elsewhere: branches ? elsewhereOf(each.paths, branch) : [],
      })),
      retired: areas
        .filter((each) => each.state !== "active")
        .map(({ topics: _, weight: __, ...each }) => each),
      unmapped: {
        weight: 4,
        share: 0.2,
        features: [],
        folders: [
          { path: "app/onboarding", weight: 2 },
          ...(branches && !onBranch ? [] : [{ path: "app/settings", weight: 2 }]),
        ],
      },
      ...(branches
        ? {
            default_branch: "main",
            branch: onBranch ? branch : "",
            branches: BRANCHES,
            not_on_branch: {
              weight: onBranch ? 0 : 2,
              share: onBranch ? 0 : 0.1,
              features: [],
              folders: onBranch ? [] : [{ path: "app/settings", weight: 2 }],
            },
          }
        : {}),
    };
  };
  await page.route("**/api/timeline/areas?*", (route: Route) => {
    const request = route.request();
    const params = new URL(request.url()).searchParams;
    if (request.method() === "GET") {
      const asked = params.get("repository");
      if (asked !== "acme/demo")
        return route.fulfill({
          json: { ...view(), repository: asked, areas: [], retired: [] },
        });
      return route.fulfill({ json: view(params.get("branch") ?? "") });
    }
    const body = request.postDataJSON();
    if (named(body.name)) return refuse(route, body.name);
    const taken = take("", body.paths);
    const made = area(
      body.name,
      body.description,
      body.paths,
      body.name === "Onboarding" ? ["onboarding"] : [],
    );
    made.pinned = ["name", "description", "paths"];
    areas.push(made);
    record("create", made.id, `Created ${made.name}`);
    return route.fulfill({
      json: {
        area: made,
        unknown_paths: body.paths.filter((p: string) => p.startsWith("nowhere")),
        taken,
      },
    });
  });
  // The tree's read: the areas by their features, most first (heaviest
  // first on a tie), each with its count and first `per` features (500 more
  // of an opened one's each time it is opened), then those under no area.
  await page.route("**/api/timeline/areas/features?*", (route: Route) => {
    const params = new URL(route.request().url()).searchParams;
    const per = Number(params.get("per") ?? 5);
    const opened = params.getAll("open");
    // On main, the settings features' code is only on daniel/sync.
    const pending = branches && params.get("branch") !== "daniel/sync";
    params.delete("branch");
    const byShare = params.get("sort") === "share";
    if (byShare) params.delete("sort");
    const rows = listed(params);
    const shown = view().areas.sort(
      (a, b) =>
        b.features.length - a.features.length ||
        areas.find((x) => x.id === b.id)!.weight - areas.find((x) => x.id === a.id)!.weight,
    );
    const group = (
      key: string,
      area_id: string | undefined,
      members: typeof rows,
      parent_id?: string,
    ) => ({
      repository: key.startsWith("none:") ? key.slice(5) : "acme/demo",
      ...(area_id ? { area_id } : {}),
      ...(parent_id ? { parent_id, depth: 1 } : {}),
      ...(key.startsWith("pending:") ? { not_on_branch: true } : {}),
      count: members.length,
      // Each time it is opened lists 500 more.
      features: members.slice(
        0,
        opened.includes(key) ? 500 * opened.filter((each) => each === key).length : per,
      ),
    });
    const homed = new Set(shown.flatMap((each) => each.features.map((f) => f.id)));
    const groups = [
      ...shown.map((each) => {
        const rank = each.features.map((f) => f.id);
        const members = rows.filter((row) => rank.includes(row.id));
        if (byShare) members.sort((a, b) => rank.indexOf(a.id) - rank.indexOf(b.id));
        return group(each.id, each.id, members, each.parent_id);
      }),
      group(
        "none:acme/demo",
        undefined,
        rows.filter((row) => !homed.has(row.id) && !(pending && topicOf(row.title) === "settings")),
      ),
      ...(pending
        ? [
            group(
              "pending:acme/demo",
              undefined,
              rows.filter((row) => !homed.has(row.id) && topicOf(row.title) === "settings"),
            ),
          ]
        : []),
      ...(other
        ? [
            group(
              "none:acme/other",
              undefined,
              rows.slice(0, 3).map((row, index) => ({
                ...row,
                id: `other-feature-${index}`,
                repository: { id: "acme/other", full_name: "acme/other" },
              })),
            ),
          ]
        : []),
    ];
    // The page reads each repository's tree on its own.
    const asked = params.getAll("repository");
    return route.fulfill({
      json: {
        groups: groups.filter((each) => asked.length === 0 || asked.includes(each.repository)),
      },
    });
  });
  await page.route("**/api/timeline/areas/changes?*", (route: Route) => {
    const params = new URL(route.request().url()).searchParams;
    const before = params.get("before");
    // New: the model's creations of the last 14 days; Unsure: the unsure
    // placements no one answered.
    const listed =
      params.get("filter") === "new"
        ? changes.filter(
            (each) =>
              each.actor === "model" &&
              ["create", "feature_started", "feature_split"].includes(each.kind) &&
              Date.now() - Date.parse(each.at) < 14 * 24 * 60 * minute,
          )
        : params.get("filter") === "unsure"
          ? changes.filter((each) => each.unsure && !each.responses?.length)
          : changes;
    // On from a record, also one the filter no longer keeps.
    const after = changes.slice(before ? changes.findIndex((each) => each.id === before) + 1 : 0);
    return route.fulfill({
      json: {
        changes: after
          .filter((each) => listed.includes(each))
          .slice(0, Number(params.get("limit") ?? 100)),
      },
    });
  });
  await page.route(/\/api\/timeline\/areas\/area-\d+(\/\w+)?(\?.*)?$/, (route: Route) => {
    const request = route.request();
    const branch = new URL(request.url()).searchParams.get("branch") ?? "";
    const [, id, action] = new URL(request.url()).pathname.match(/areas\/(area-\d+)(?:\/(\w+))?$/)!;
    const body = request.postDataJSON() ?? {};
    if (action === "restore") {
      const retired = areas.find((each) => each.id === id && each.state === "retired")!;
      if (named(retired.name)) return refuse(route, retired.name);
      retired.state = "active";
      delete retired.merged_into;
      record("restore", retired.id, `Restored ${retired.name}`, { paths: retired.paths });
      return route.fulfill({ json: { area: null, unknown_paths: [], taken: [] } });
    }
    const target = areas.find((each) => each.id === id && each.state === "active");
    if (!target) return route.fulfill({ status: 404, body: "404 page not found" });
    let taken: { path: string; from: string }[] = [];
    if (!action) {
      if (named(body.name, target.id)) return refuse(route, body.name);
      if (body.name !== target.name)
        record("rename", target.id, `Renamed ${target.name} to ${body.name}`);
      target.name = body.name;
      target.description = body.description;
      taken = take(target.id, body.add_paths);
      target.paths = [
        ...target.paths.filter((p) => !body.remove_paths.includes(p)),
        ...body.add_paths,
      ];
      if (body.add_paths.length + body.remove_paths.length > 0)
        record("paths", target.id, `Moved paths of ${target.name}`, {
          added: body.add_paths,
          removed: body.remove_paths,
        });
    } else if (action === "split") {
      if (body.paths.some((p: string) => !target.paths.some((own) => p.startsWith(own))))
        return route.fulfill({
          status: 400,
          json: { message: "A split takes the area's own paths or ones under them" },
        });
      if (named(body.name)) return refuse(route, body.name);
      const part = area(body.name, body.description, body.paths, []);
      areas.push(part);
      record("split", part.id, `Split ${part.name} out of ${target.name}`);
    } else if (action === "merge") {
      const into = areas.find((each) => each.id === body.into)!;
      target.state = "retired";
      target.merged_into = into.id;
      into.topics.push(...target.topics);
      record("merge", into.id, `Merged ${target.name} into ${into.name}`);
      // The features that followed, recorded by the code with the edit.
      record(
        "features_followed",
        "",
        "2 changes moved to another area after an edit of the map or of the code they share",
        {
          features: [features[2], features[9]].map((each) => ({
            feature: each!.id,
            title: each!.title,
            from: target.id,
            to: into.id,
          })),
        },
        "code",
      );
    } else if (action === "retire") {
      target.state = "retired";
      record("retire", target.id, `Retired ${target.name}`);
    }
    const elsewhere = branches && !action ? elsewhereOf(body.add_paths, branch) : [];
    return route.fulfill({ json: { area: null, unknown_paths: [], elsewhere, taken } });
  });
  return { features, areas, changes, responses };
}

const strings = (value: unknown): string[] =>
  Array.isArray(value) ? value.filter((each) => typeof each === "string") : [];

async function openFeatures(page: Page, route = "?page=features") {
  await page.goto(await launchURL());
  await expect(page.getByRole("link", { name: "Changes", exact: true })).toBeVisible();
  await page.goto(new URL(route, page.url()).toString());
  await expect(page.locator(".features-main [data-row-id]").first()).toBeVisible();
}

/** Opens an area's ⋯ menu. Scrolled to first: the scroll a click makes on
 *  its own arrives after the menu opens, and a scroll closes it. */
async function areaMenu(page: Page, name: string) {
  const button = page
    .locator(".features-main")
    .getByRole("button", { name: `Actions for ${name}` });
  // Centred, clear of the sticky filters, which a narrow window makes tall.
  await button.evaluate((element) => element.scrollIntoView({ block: "center" }));
  await page.waitForTimeout(100);
  await button.click();
  await expect(page.getByRole("menu")).toBeVisible();
}

const showAs = (page: Page, name: string) =>
  page.getByRole("group", { name: "Show as" }).getByRole("button", { name, exact: true });

const sectionNames = (page: Page) =>
  page
    .locator(".features-main section.features-area .list-heading-label > span:not([class])")
    .allTextContents();

test("the directory opens as the area tree, folded to an overview, heaviest area first", async ({
  page,
}) => {
  await mockAreas(page);
  await openFeatures(page);
  const main = page.locator(".features-main");
  // All, as the tree, by share.
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await expect(nav.getByRole("button", { name: /^All/ })).toHaveAttribute("aria-current", "page");
  await expect(showAs(page, "Areas")).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("combobox", { name: "Sort" })).toHaveValue("share");
  expect(await sectionNames(page)).toEqual([
    "Search",
    "Sync",
    "Reviews",
    "Billing",
    "Not in an area",
  ]);
  // Each area folded to its heading, description and count.
  const search = main.getByRole("region", { name: "Search" });
  await expect(search).toContainText("Finding features, files and decisions");
  await expect(search.locator(".list-heading-count")).toHaveText("12");
  await expect(main.locator("section.features-area li[data-row-id]:visible")).toHaveCount(0);
  await expect(main.getByText(/^Showing/)).toHaveCount(0);
  await expect(main.getByRole("region", { name: "Not in an area" })).toContainText(
    "Code under no area: app/onboarding, app/settings",
  );
  // Each feature once.
  const ids = await main
    .locator("li[data-row-id]")
    .evaluateAll((rows) => rows.map((row) => row.getAttribute("data-row-id")));
  expect(ids).toHaveLength(25);
  expect(new Set(ids).size).toBe(25);
  // A click opens an area; its Show more lists the rest of it.
  const searchHeading = search.getByRole("button", { name: /^Search/ });
  await searchHeading.click();
  await expect(search.locator("li[data-row-id]:visible")).toHaveCount(5);
  await search.getByRole("button", { name: "Show 7 more" }).click();
  await expect(search.locator("li[data-row-id]")).toHaveCount(12);
  await expect(search.getByRole("button", { name: /more/ })).toHaveCount(0);

  // The keys walk the headings and an open area's rows, on from the heading
  // clicked; Enter on a heading folds or opens it.
  await page.locator("body").click({ position: { x: 1, y: 1 } });
  await page.keyboard.press("j");
  const focused = () => main.locator("[data-focused]").getAttribute("data-row-id");
  expect(await focused()).toBe(ids[0]);
  await page.keyboard.press("k");
  await expect(searchHeading).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(search.locator("ul")).toBeHidden();
  await page.keyboard.press("j");
  const syncHeading = main.getByRole("region", { name: "Sync" }).getByRole("button", {
    name: /^Sync/,
  });
  await expect(syncHeading).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(syncHeading).toHaveAttribute("aria-expanded", "true");
  await page.keyboard.press("j");
  const sync = await main
    .getByRole("region", { name: "Sync" })
    .locator("li[data-row-id]")
    .first()
    .getAttribute("data-row-id");
  expect(await focused()).toBe(sync);
  await page.keyboard.press("Enter");
  const feature = page.locator(".feature-page");
  // Its area, and the other area holding a third of its code.
  const crumbs = feature.getByRole("navigation", { name: "Areas" });
  await expect(crumbs).toHaveText(/^Area Sync/);

  // The first Search feature is also in Sync; its breadcrumb leads back to
  // Sync's heading, below the filters.
  await page.goBack();
  await searchHeading.click();
  await main.getByRole("region", { name: "Search" }).locator("li[data-row-id] a").first().click();
  await expect(crumbs).toContainText("Search");
  await expect(crumbs).toContainText("Also in Sync 34%");
  await crumbs.getByRole("button", { name: "Sync" }).click();
  await expect(feature).toBeHidden();
  const syncHead = main.getByRole("region", { name: "Sync" }).locator(".list-heading");
  await expect(syncHead).toBeInViewport();
  const bar = (await page.locator(".features-filters").boundingBox())!;
  expect((await syncHead.boundingBox())!.y).toBeGreaterThanOrEqual(bar.y + bar.height - 1);

  // List and cards stay, recency their order.
  await showAs(page, "List").click();
  await expect(page).toHaveURL(/layout=list/);
  await expect(main.getByRole("region", { name: "This week" })).toBeVisible();
  await expect(page.getByRole("combobox", { name: "Sort" })).toHaveValue("recent");
});

test("views, filters and search narrow the tree, its counts following", async ({ page }) => {
  await mockAreas(page);
  await openFeatures(page);
  const main = page.locator(".features-main");
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await nav.getByRole("button", { name: /^In progress/ }).click();
  await expect(page).toHaveURL(/view=in_progress/);
  // Only in-progress features, each area counting its own; empty areas go.
  const count = (name: string) =>
    main.getByRole("region", { name }).locator(".list-heading-count").textContent();
  // Narrowed, the areas open on what matched.
  await expect(
    main.getByRole("region", { name: "Search" }).locator("li[data-row-id]:visible"),
  ).toHaveCount(5);
  expect(await count("Search")).toBe("5");
  for (const badge of await main.locator(".features-status").allTextContents())
    expect(badge).toBe("In progress");
  await page.getByRole("searchbox", { name: "Search changes" }).fill("billing");
  await expect.poll(() => sectionNames(page)).toEqual(["Billing"]);
  // Recency orders within each area.
  await page.getByRole("searchbox", { name: "Search changes" }).fill("");
  await nav.getByRole("button", { name: /^All/ }).click();
  await page.getByRole("combobox", { name: "Sort" }).selectOption("title");
  await expect(page).toHaveURL(/sort=title/);
  const titles = await main
    .getByRole("region", { name: "Search" })
    .locator(".features-title")
    .allTextContents();
  expect(titles).toEqual([...titles].sort((a, b) => a.localeCompare(b)));
});

test("people edit the areas in place, and Map history records it", async ({ page }) => {
  await mockAreas(page);
  await openFeatures(page);
  const main = page.locator(".features-main");

  // Create.
  await main.getByRole("button", { name: "New area" }).click();
  const form = main.getByRole("form", { name: "New area" });
  await form.getByLabel("Name").fill("Onboarding");
  await form.getByLabel("Description").fill("First run and setup");
  await form.getByLabel(/^Paths/).fill("app/onboarding\nnowhere/x");
  await form.getByRole("button", { name: "Create area" }).click();
  await expect(form).toBeHidden();
  // Said at the new area.
  await expect(main.getByRole("region", { name: "Onboarding" }).getByRole("status")).toHaveText(
    "Created Onboarding. Not in the repository: nowhere/x.",
  );
  await expect(
    main.getByRole("region", { name: "Onboarding" }).locator(".list-heading-count"),
  ).toHaveText("6");

  // Rename, describe and move paths.
  await areaMenu(page, "Billing");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const edit = main.getByRole("form", { name: "Edit Billing" });
  await expect(edit.getByLabel(/^Paths/)).toHaveValue("app/billing");
  await edit.getByLabel("Name").fill("Plans");
  // A path respelled is the path it was; one another area held says so.
  await edit.getByLabel(/^Paths/).fill("./app/billing/\napp/plans/\napp/reviews");
  await edit.getByLabel("Name").press("Enter");
  const plans = main.getByRole("region", { name: "Plans" });
  await expect(plans.getByRole("status")).toHaveText("Saved. Took app/reviews from Reviews.");
  await expect(plans.locator(".list-heading")).toBeInViewport();
  await expect(main.getByRole("region", { name: "Billing" })).toHaveCount(0);

  // Escape leaves an editor as it was.
  await areaMenu(page, "Plans");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  await expect(main.getByRole("form", { name: "Edit Plans" }).getByLabel(/^Paths/)).toHaveValue(
    "app/billing\napp/plans\napp/reviews",
  );
  await main.getByRole("form", { name: "Edit Plans" }).getByLabel("Name").press("Escape");
  await expect(main.getByRole("form", { name: "Edit Plans" })).toBeHidden();

  // Split: a path outside the area says why, then one under it.
  await areaMenu(page, "Search");
  await page.getByRole("menuitem", { name: "Split area…" }).click();
  const split = main.getByRole("form", { name: "Split Search" });
  await split.getByLabel("Name").fill("Export");
  await split.getByLabel(/^Paths/).fill("app/other");
  await split.getByRole("button", { name: "Split" }).click();
  await expect(split.getByRole("alert")).toHaveText(
    "A split takes the area's own paths or ones under them",
  );
  await split.getByLabel(/^Paths/).fill("app/export");
  await split.getByRole("button", { name: "Split" }).click();
  await expect(main.getByRole("region", { name: "Export" })).toBeVisible();

  // A name another area has, in any case, is refused.
  await areaMenu(page, "Export");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const rename = main.getByRole("form", { name: "Edit Export" });
  await rename.getByLabel("Name").fill("search");
  await rename.getByRole("button", { name: "Save" }).click();
  await expect(rename.getByRole("alert")).toHaveText("Another area is already named Search");
  await rename.getByLabel("Name").press("Escape");

  // Merge asks which area, then takes it off the map.
  await areaMenu(page, "Sync");
  await page.getByRole("menuitem", { name: "Merge into…" }).click();
  const merge = page.getByRole("dialog", { name: "Merge Sync" });
  await merge.getByLabel("Merge into").selectOption({ label: "Search" });
  await merge.getByRole("button", { name: "Merge" }).click();
  await expect(merge).toBeHidden();
  await expect(main.getByRole("region", { name: "Search" }).getByRole("status")).toHaveText(
    "Merged Sync into Search.",
  );
  await expect(main.getByRole("region", { name: "Sync" })).toHaveCount(0);
  await expect(
    main.getByRole("region", { name: "Search" }).locator(".list-heading-count"),
  ).toHaveText("18");

  // Retire asks, and Cancel keeps it.
  await areaMenu(page, "Reviews");
  await page.getByRole("menuitem", { name: "Retire area…" }).click();
  const retire = page.getByRole("dialog", { name: "Retire Reviews" });
  await retire.getByRole("button", { name: "Cancel" }).click();
  await expect(main.getByRole("region", { name: "Reviews" })).toBeVisible();
  await areaMenu(page, "Reviews");
  await page.getByRole("menuitem", { name: "Retire area…" }).click();
  await retire.getByRole("button", { name: "Retire" }).click();
  await expect(main.getByRole("region", { name: "Reviews" })).toHaveCount(0);
  await expect(main.getByRole("status")).toHaveText(
    "Retired Reviews. Restore it from Map history.",
  );

  // Map history: newest first, people's, the model's and the code's.
  await page
    .getByRole("navigation", { name: "Views and people" })
    .getByRole("button", { name: "Map history" })
    .click();
  await expect(page).toHaveURL(/map=changes/);
  const list = main.getByRole("list", { name: "Map history" });
  const rows = list.locator("li");
  await expect(rows.first()).toContainText("Retired Reviews");
  await openRecord(rows.first());
  await expect(rows.first()).toContainText("ada · Retired");
  // The merge and the features that followed it are one entry, naming them.
  await expect(rows.nth(1)).toContainText("Merged Sync into Search");
  await openRecord(rows.nth(1));
  await expect(rows.nth(1)).toContainText(
    "Changes moved: Shared sync 3 (Sync → Search), Shared sync 10 (Sync → Search)",
  );
  // A move of paths lists them.
  await openRecord(rows.nth(3));
  await expect(rows.nth(3)).toContainText("Added app/plans, app/reviews");
  await expect(rows).toHaveCount(8);
  await expect(rows.nth(6)).toContainText("Moved from Search to Reviews");
  await openRecord(rows.last());
  await expect(rows.last()).toContainText("Model (feature-areas-v1) · Created · Search");
  // A moved feature's record opens it, and so does one that followed.
  await rows.nth(6).getByRole("link").click();
  await expect(page.locator(".feature-page")).toBeVisible();
  await page.goBack();
  await rows.nth(1).getByRole("link", { name: "Shared sync 10" }).click();
  await expect(page.locator(".feature-page")).toBeVisible();
  await page.goBack();

  // The retired areas are listed, and one comes back from its ⋯.
  const retired = main.getByRole("region", { name: "Retired areas" });
  await expect(retired.locator("li")).toHaveText([/Sync.*Merged into Search/, /Reviews.*Retired/]);
  // In sight first: a scroll the click makes would close the menu it opens.
  await retired.evaluate((element) => element.scrollIntoView({ block: "start" }));
  await retired.getByRole("button", { name: "Actions for Reviews" }).click();
  await page.getByRole("menuitem", { name: "Restore area" }).click();
  await expect(retired.locator("li")).toHaveCount(1);
  await expect(main.getByRole("status")).toHaveText("Restored Reviews.");
  // A view leaves Map history.
  await page
    .getByRole("navigation", { name: "Views and people" })
    .getByRole("button", { name: /^All/ })
    .click();
  await expect(page).not.toHaveURL(/map=changes/);
  await expect(main.getByRole("region", { name: "Search" })).toBeVisible();
  await expect(main.getByRole("region", { name: "Reviews" }).getByRole("status")).toHaveText(
    "Restored Reviews.",
  );
  await page
    .getByRole("navigation", { name: "Views and people" })
    .getByRole("button", { name: "Map history" })
    .click();
  await expect(rows.first()).toContainText("Restored Reviews");
});

/** Opens Map history and answers its list. */
async function openChangeLog(page: Page) {
  await page
    .getByRole("navigation", { name: "Views and people" })
    .getByRole("button", { name: "Map history" })
    .click();
  return page.locator(".features-main").getByRole("list", { name: "Map history" });
}

/** The responses an entry's ⋯ offers. */
async function entryMenu(page: Page, reason: string) {
  const button = page
    .locator(".features-main")
    .getByRole("button", { name: `Actions for ${reason}` });
  // In sight first: a scroll the click makes would close the menu it opens.
  await button.evaluate((element) => element.scrollIntoView({ block: "center" }));
  await expect(button).toBeInViewport({ ratio: 1 });
  await button.click();
  const menu = page.getByRole("menu");
  await expect(menu).toBeVisible();
  return menu;
}

test("anyone answers the change log: New, Keep, Move, Wrong with a retry, and the server's refusals", async ({
  page,
}) => {
  const { features, responses } = await mockAreas(page, { featureChanges: true });
  await openFeatures(page);
  const list = await openChangeLog(page);
  const entry = (text: string) => list.locator("li[data-change-kind]").filter({ hasText: text });
  await openRecord(entry("Continues the search paging work"));
  await expect(entry("Continues the search paging work")).toContainText(
    "Model (feature-assign-v3) · Pull request moved",
  );
  await expect(entry("Both add shared sync")).toContainText("Changes merged");

  // New: the model's new features and areas only.
  const filter = page.getByRole("tablist", { name: "Show entries" });
  await filter.getByRole("tab", { name: "New", exact: true }).click();
  await expect(list.locator("li[data-change-kind]")).toHaveText([
    /A new outcome: offline export.*Change started/,
    /The search and export code serve one job.*Created/,
  ]);
  await filter.getByRole("tab", { name: "All", exact: true }).click();
  await expect(entry("Both add shared sync")).toBeVisible();

  // A person's change takes Keep only.
  const renamed = `Renamed to ${features[6]!.title}`;
  await expect((await entryMenu(page, renamed)).getByRole("menuitem")).toHaveText(["Keep"]);
  await page.keyboard.press("Escape");

  // Keep: the response shows under the entry, and Keep is not offered again.
  const moved = "Continues the search paging work";
  await (await entryMenu(page, moved)).getByRole("menuitem", { name: "Keep" }).click();
  await expect(entry(moved).getByRole("list", { name: "Responses" })).toContainText(
    `Kept #12 in ${features[0]!.title} by ada`,
  );
  await expect((await entryMenu(page, moved)).getByRole("menuitem")).toHaveText([
    "Move…",
    "Undo",
    "Wrong…",
  ]);
  await page.keyboard.press("Escape");

  // A merge takes no Move; its Undo refused by the server says why, and
  // the list, changed since, is read again.
  const merged = "Both add shared sync";
  const mergeMenu = await entryMenu(page, merged);
  await expect(mergeMenu.getByRole("menuitem")).toHaveText(["Keep", "Undo", "Wrong…"]);
  const reread = page.waitForRequest(
    (request) =>
      request.method() === "GET" && request.url().includes("/api/timeline/areas/changes?"),
  );
  await mergeMenu.getByRole("menuitem", { name: "Undo" }).click();
  await expect(entry(merged).getByRole("alert")).toHaveText(
    "What was merged is no longer as the merge left it",
  );
  await reread;

  // Move puts the pull request in a feature picked by typing.
  const started = "A new outcome: offline export";
  await (await entryMenu(page, started)).getByRole("menuitem", { name: "Move…" }).click();
  const move = page.getByRole("dialog", { name: "Move" });
  await expect(move).toContainText("#14 Offline export");
  const picker = move.getByLabel(/^Change/);
  await expect(picker.locator("option").first()).toHaveText("New change");
  await expect(picker.locator("option").nth(1)).toHaveText("None");
  // The server finds what is typed.
  const found = page.waitForRequest((request) =>
    request.url().includes(`q=${encodeURIComponent(features[4]!.title).replace(/%20/g, "+")}`),
  );
  await move.getByLabel("Find a change").fill(features[4]!.title);
  await found;
  await picker.selectOption({ label: features[4]!.title });
  // A feature picked and then found no more is not picked.
  await move.getByLabel("Find a change").fill("nothing like it");
  await expect(picker.locator("option")).toHaveCount(2);
  await expect(move.getByRole("button", { name: "Move" })).toBeDisabled();
  await move.getByLabel("Find a change").fill(features[4]!.title);
  await picker.selectOption({ label: features[4]!.title });
  await move.getByRole("button", { name: "Move" }).click();
  await expect(move).toBeHidden();
  await expect(entry(started)).toContainText(`Put #14 in ${features[4]!.title} by ada`);
  expect(responses.at(-1)).toEqual({ action: "move", target: features[4]!.id });
  // Moved, only Move is left, to correct where it went.
  await expect((await entryMenu(page, started)).getByRole("menuitem")).toHaveText(["Move…"]);
  await page.keyboard.press("Escape");

  // Wrong, then let the model retry, with a note that is never shown back.
  const placed = "Adds to the review flow";
  await (await entryMenu(page, placed)).getByRole("menuitem", { name: "Wrong…" }).click();
  const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
  await expect(wrong.getByLabel("Put it in…")).toBeChecked();
  await wrong.getByLabel("Let the model retry").check();
  await expect(wrong.getByLabel(/^Change/)).toHaveCount(0);
  const note = "Invoices belong with billing, not reviews";
  await wrong.getByLabel("Note (optional)").fill(note);
  await wrong.getByRole("button", { name: "Mark wrong" }).click();
  await expect(wrong).toBeHidden();
  await expect(entry(placed)).toContainText("Marked wrong: #15 is placed again by ada");
  expect(responses.at(-1)).toEqual({ action: "wrong", retry: true, note });
  await expect(page.getByText(note)).toHaveCount(0);

  // An area's Move picks another area.
  const created = "The search and export code serve one job";
  await (await entryMenu(page, created)).getByRole("menuitem", { name: "Move…" }).click();
  const areaMove = page.getByRole("dialog", { name: "Move" });
  await areaMove.getByLabel("Area").selectOption({ label: "Reviews" });
  await areaMove.getByRole("button", { name: "Move" }).click();
  await expect(entry(created)).toContainText("Put it in Reviews by ada");
  expect(responses.at(-1)).toEqual({ action: "move", target: "area-3" });

  // A feature the change started and that is gone since opens to say so.
  await entry(started).getByRole("link", { name: started }).click();
  await expect(page.locator(".feature-page")).toContainText("This change no longer exists.");
});

const changeFilter = (page: Page, name: string) =>
  page
    .getByRole("tablist", { name: "Show entries" })
    .getByRole("tab", { name: new RegExp(`^${name}$`) });

test("Unsure lists the placements the evidence doesn't back, each with why, until answered", async ({
  page,
}) => {
  const { features, responses } = await mockAreas(page, { featureChanges: true, unsure: 3 });
  await openFeatures(page);
  const list = await openChangeLog(page);
  const entries = list.locator("li[data-change-kind]");
  const entry = (text: string) => entries.filter({ hasText: text });
  const fetched = "Improves how results are fetched";
  const why = `Unsure: Placed in ${features[0]!.title}, but most of its code is in ${features[1]!.title}`;

  // The reason is under All and New too, only on the unsure ones; no count
  // and no alert asks for an answer.
  await expect(entry(fetched)).toContainText(why);
  await expect(list.getByText(/^Unsure:/)).toHaveCount(3);
  await changeFilter(page, "New").click();
  await expect(entries).toHaveCount(3);
  await expect(list.getByText(/^Unsure:/)).toHaveText([
    `Unsure: Started ${features[11]!.title}, but half of its code is in Plan upgrades`,
  ]);

  await changeFilter(page, "Unsure").click();
  await expect(changeFilter(page, "Unsure")).toHaveAttribute("aria-selected", "true");
  await expect(entries).toHaveText([
    new RegExp(`${fetched}.*most of its code`),
    /A new outcome: seat limits.*half of its code/,
    /Continues the sync work, part 1.*the files it touches are not known/,
  ]);
  await expect(page.locator(".features-main").getByRole("alert")).toHaveCount(0);
  // The reason is a part of the line, whose focus and fill hold it whole.
  const whole = await entry(fetched).evaluate((row) => {
    const line = row.querySelector("button[aria-expanded]")!.getBoundingClientRect();
    const reason = [...row.querySelectorAll("span")].find((each) =>
      each.textContent!.startsWith("Unsure:"),
    )!;
    const menu = row.querySelector(".row-menu-button")!.getBoundingClientRect();
    const box = reason.getBoundingClientRect();
    return box.top >= line.top && box.bottom <= line.bottom && box.right <= menu.left;
  });
  expect(whole).toBe(true);

  // Put it in… opens on the feature the evidence favours.
  await (await entryMenu(page, fetched)).getByRole("menuitem", { name: "Wrong…" }).click();
  const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
  const picker = wrong.getByLabel(/^Change/);
  await expect(wrong.getByLabel("Put it in…")).toBeChecked();
  await expect(picker).toHaveValue(features[1]!.id);
  // In sight, after New change and None.
  await expect(picker.locator("option").nth(2)).toHaveText(features[1]!.title);
  await expect(picker.locator(`option[value="${features[1]!.id}"]`)).toHaveCount(1);
  await wrong.getByRole("button", { name: "Mark wrong" }).click();
  await expect(wrong).toBeHidden();
  expect(responses.at(-1)).toEqual({ action: "wrong", target: features[1]!.id });
  // The entry leaves at once, and the keys go on from the one in its place.
  await expect(entries).toHaveCount(2);
  const menuOf = (text: string) => entry(text).getByRole("button", { name: /^Actions for/ });
  await expect(menuOf("A new outcome: seat limits")).toBeFocused();

  // By the keys: Keep, and so on to the last, then the filter.
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menuitem", { name: "Keep" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(entries).toHaveCount(1);
  await expect(menuOf("Continues the sync work, part 1")).toBeFocused();
  await page.keyboard.press("Enter");
  await page.keyboard.press("Enter");
  await expect(page.getByText("Nothing unsure")).toBeVisible();
  await expect(changeFilter(page, "Unsure")).toBeFocused();

  // Under All an answered entry stands as any other.
  await changeFilter(page, "All").click();
  await expect(entry(fetched)).toContainText(
    `Marked wrong: put #21 in ${features[1]!.title} by ada`,
  );
  await expect(list.getByText(/^Unsure:/)).toHaveCount(0);
  // A feature opens from its entry as from any.
  await entry(fetched).getByRole("link", { name: fetched }).click();
  await expect(page).toHaveURL(new RegExp(`feature=${features[0]!.id}`));
});

test("the picker opens on a favoured feature wherever it is listed, and on none when it is gone", async ({
  page,
}) => {
  const { features, changes } = await mockAreas(page, { count: 620, unsure: 3 });
  // The last by title: not among the first 500 the picker lists.
  const far = features[2]!;
  changes[0]!.detail.favoured = far.id;
  await openFeatures(page);
  await openChangeLog(page);
  await changeFilter(page, "Unsure").click();
  const open = async (reason: string, action: "Move…" | "Wrong…") => {
    await (await entryMenu(page, reason)).getByRole("menuitem", { name: action }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByLabel(/^Change/).locator("option")).not.toHaveCount(2);
    return dialog;
  };
  const move = await open("Improves how results are fetched", "Move…");
  const picker = move.getByLabel(/^Change/);
  await expect(picker).toHaveValue(far.id);
  await expect(picker.locator("option:checked")).toHaveText(far.title);
  await expect(picker.locator("option")).toHaveCount(502);
  // A search that leaves it out drops it, as any pick.
  await move.getByLabel("Find a change").fill("billing");
  await expect(move.getByRole("button", { name: "Move" })).toBeDisabled();
  await move.getByRole("button", { name: "Cancel" }).click();

  // Merged since, and none favoured: as before, nothing is picked.
  for (const reason of ["A new outcome: seat limits", "Continues the sync work, part 1"]) {
    const read = reason.startsWith("A new")
      ? page.waitForResponse("**/api/timeline/features/merged-feature")
      : null;
    const wrong = await open(reason, "Wrong…");
    await read;
    await expect(wrong.getByRole("button", { name: "Mark wrong" })).toBeDisabled();
    await wrong.getByRole("button", { name: "Cancel" }).click();
  }
});

test("Unsure reads 100 at a time, on after answers, and says when there is nothing", async ({
  page,
}) => {
  const { changes } = await mockAreas(page, { unsure: 130 });
  const reads: URLSearchParams[] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.pathname.endsWith("/areas/changes")) reads.push(url.searchParams);
  });
  await openFeatures(page);
  const list = await openChangeLog(page);
  const entries = list.locator("li[data-change-kind]");
  await changeFilter(page, "Unsure").click();
  await expect(entries).toHaveCount(100);
  expect(reads.at(-1)!.get("filter")).toBe("unsure");
  // The page's last entry, answered, is still where the next page starts.
  const last = "Continues the sync work, part 98";
  await (await entryMenu(page, last)).getByRole("menuitem", { name: "Undo" }).click();
  await expect(entries).toHaveCount(99);
  await page.getByRole("button", { name: "Show 100 more" }).click();
  await expect(entries).toHaveCount(129);
  expect(reads.at(-1)!.get("before")).toBe("change-u99");
  expect(reads.at(-1)!.get("filter")).toBe("unsure");
  await expect(page.getByRole("button", { name: "Show 100 more" })).toHaveCount(0);

  // A refused answer whose entry left the list says why above it.
  const stale = "Continues the sync work, part 97";
  await page.route("**/api/timeline/areas/changes/change-u98/respond", (route: Route) => {
    changes.find((each) => each.id === "change-u98")!.unsure = false;
    return route.fulfill({ status: 409, json: { message: "Pull request #119 has moved since" } });
  });
  await (await entryMenu(page, stale)).getByRole("menuitem", { name: "Keep" }).click();
  await expect(entries).toHaveCount(128);
  await expect(page.locator(".features-main").getByRole("alert")).toHaveText(
    "Pull request #119 has moved since",
  );

  // None left: the filter says what it is for.
  for (const each of changes) each.unsure = false;
  await changeFilter(page, "All").click();
  await expect(page.locator(".features-main").getByRole("alert")).toHaveCount(0);
  await changeFilter(page, "Unsure").click();
  await expect(page.getByText("Nothing unsure")).toBeVisible();
  await expect(page.locator(".features-main")).toContainText("each with why");
});

/** Holds the answers to what `matches` until `release`. */
async function hold(page: Page, matches: (url: URL) => boolean) {
  let release = () => {};
  const released = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(matches, async (route) => {
    await released;
    await route.fallback();
  });
  return { release };
}
const changesRead = (url: URL, filter: string | null, later = false) =>
  url.pathname.endsWith("/areas/changes") &&
  url.searchParams.get("filter") === filter &&
  url.searchParams.has("before") === later;
/** Long enough for an answer that arrived to show. */
const settle = (page: Page) => page.waitForTimeout(250);

test("a later page read for another filter leaves Show 100 more as it is", async ({ page }) => {
  await mockAreas(page, { unsure: 130 });
  const late = await hold(page, (url) => changesRead(url, "unsure", true));
  await openFeatures(page);
  const entries = (await openChangeLog(page)).locator("li[data-change-kind]");
  await changeFilter(page, "Unsure").click();
  await expect(entries).toHaveCount(100);
  await page.getByRole("button", { name: "Show 100 more" }).click();
  await changeFilter(page, "All").click();
  await expect(entries).toHaveCount(100);
  // Unsure's last page, which has no more behind it, arrives under All.
  const arrived = page.waitForResponse((response) =>
    changesRead(new URL(response.url()), "unsure", true),
  );
  late.release();
  await arrived;
  await settle(page);
  await page.getByRole("button", { name: "Show 100 more" }).click({ timeout: 5000 });
  await expect(entries).toHaveCount(132);
});

test("an answer arriving while another filter's list is read does not say it is empty", async ({
  page,
}) => {
  await mockAreas(page, { unsure: 3 });
  const answer = await hold(page, (url) => url.pathname.endsWith("/respond"));
  const reading = await hold(page, (url) => changesRead(url, "unsure"));
  await openFeatures(page);
  const entries = (await openChangeLog(page)).locator("li[data-change-kind]");
  await (await entryMenu(page, "Improves how results are fetched"))
    .getByRole("menuitem", { name: "Keep" })
    .click();
  await changeFilter(page, "Unsure").click();
  await expect(page.getByText("Loading map history…")).toBeVisible();
  const arrived = page.waitForResponse("**/respond");
  answer.release();
  await arrived;
  await settle(page);
  await expect(page.getByText("Nothing unsure")).toHaveCount(0);
  await expect(page.getByText("Loading map history…")).toBeVisible();
  reading.release();
  await expect(entries).toHaveCount(2);
});

test("closing a refused answer whose entry left Unsure hands the keys to the next", async ({
  page,
}) => {
  const { changes } = await mockAreas(page, { unsure: 3 });
  await page.route("**/api/timeline/areas/changes/*/respond", (route: Route) => {
    const id = new URL(route.request().url()).pathname.split("/").at(-2)!;
    changes.find((each) => each.id === id)!.unsure = false;
    return route.fulfill({ status: 409, json: { message: "Pull request #21 has moved since" } });
  });
  await openFeatures(page);
  const entries = (await openChangeLog(page)).locator("li[data-change-kind]");
  await changeFilter(page, "Unsure").click();
  const refused = async (reason: string, action: "Move" | "Wrong", left: number) => {
    await (await entryMenu(page, reason)).getByRole("menuitem", { name: `${action}…` }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel(/^Change/).selectOption("none");
    await dialog.getByRole("button", { name: action === "Move" ? "Move" : "Mark wrong" }).click();
    await expect(dialog.getByRole("alert")).toHaveText("Pull request #21 has moved since");
    await expect(entries).toHaveCount(left);
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(dialog).toBeHidden();
  };
  await refused("Improves how results are fetched", "Wrong", 2);
  await expect(
    entries.filter({ hasText: "seat limits" }).getByRole("button", { name: /^Actions for/ }),
  ).toBeFocused();
  await refused("A new outcome: seat limits", "Move", 1);
  await expect(entries.getByRole("button", { name: /^Actions for/ })).toBeFocused();
  await refused("Continues the sync work, part 1", "Move", 0);
  await expect(changeFilter(page, "Unsure")).toBeFocused();
});

test("a refused answer closed before the list is read again hands the keys on once its entry leaves", async ({
  page,
}) => {
  const { changes } = await mockAreas(page, { unsure: 3 });
  let refused = false;
  let release = () => {};
  const released = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route("**/api/timeline/areas/changes/*/respond", (route: Route) => {
    changes.find((each) => each.id === "change-u0")!.unsure = false;
    refused = true;
    return route.fulfill({ status: 409, json: { message: "Pull request #21 has moved since" } });
  });
  await page.route(
    (url) => changesRead(url, "unsure"),
    async (route) => {
      if (refused) await released;
      await route.fallback();
    },
  );
  await openFeatures(page);
  const entries = (await openChangeLog(page)).locator("li[data-change-kind]");
  await changeFilter(page, "Unsure").click();
  await (await entryMenu(page, "Improves how results are fetched"))
    .getByRole("menuitem", { name: "Wrong…" })
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: "Mark wrong" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Pull request #21 has moved since");
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await settle(page);
  await expect(entries).toHaveCount(3);
  release();
  await expect(entries).toHaveCount(2);
  await expect(
    entries.filter({ hasText: "seat limits" }).getByRole("button", { name: /^Actions for/ }),
  ).toBeFocused();
});

/** Opens a feature's page and answers it. */
async function openFeaturePage(page: Page, feature: { id: string; title: string }) {
  await page.goto(new URL(`?page=features&feature=${feature.id}`, page.url()).toString());
  const article = page.getByRole("article", { name: feature.title });
  await expect(article.getByRole("heading", { level: 1 })).toBeVisible();
  return article;
}

const backToMap = async (page: Page) => {
  await page
    .locator(".feature-page")
    .getByRole("link", { name: /^Back to/ })
    .click();
  await expect(page.locator(".feature-page")).toHaveCount(0);
};

test("a person sets a feature's area on its page, undoes it and gives it back to its code", async ({
  page,
}) => {
  const { features } = await mockAreas(page, { rebuilt: true });
  const feature = features[0]!;
  await openFeatures(page);
  const article = await openFeaturePage(page, feature);
  const areasOf = article.getByRole("navigation", { name: "Areas" });
  const codes = "Use the code’s area";
  await expect(areasOf).toContainText("Area Search");
  await expect(areasOf).not.toContainText("Set by a person");
  expect(await featureActions(page)).toEqual(["Rename…", "Edit description…", "Set area…"]);

  // The picker lists the areas as the tree, opening on the one it is in.
  const pick = async (label: string) => {
    await featureAction(page, "Set area…");
    const dialog = page.getByRole("dialog", { name: "Set area" });
    await dialog.getByLabel("Area").selectOption({ label });
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toBeHidden();
  };
  await featureAction(page, "Set area…");
  const dialog = page.getByRole("dialog", { name: "Set area" });
  await expect(dialog.getByLabel("Area").locator("option")).toHaveText([
    "Billing",
    /^\s+Invoices$/,
    "Reviews",
    "Search",
    "Sync",
  ]);
  await expect(dialog.getByLabel("Area")).toHaveValue("area-1");
  await dialog.getByRole("button", { name: "Cancel" }).click();

  await pick("\u00a0\u00a0Invoices");
  await expect(areasOf).toContainText(/Area Billing › Invoices · Set by a person/);
  expect(await featureActions(page)).toContain(codes);
  await backToMap(page);

  // The log says what was set, where it was and is, and takes Keep and Undo.
  const list = await openChangeLog(page);
  const entry = (text: string) => list.locator("li[data-change-kind]").filter({ hasText: text });
  const reason = `Put ${feature.title} in Invoices`;
  await openRecord(entry(reason));
  await expect(entry(reason)).toContainText("Search → Invoices");
  await expect(entry(reason)).toContainText("ada · Area set · Invoices");
  const menu = await entryMenu(page, reason);
  await expect(menu.getByRole("menuitem")).toHaveText(["Keep", "Undo"]);
  await menu.getByRole("menuitem", { name: "Undo" }).click();
  await expect(entry(reason).getByRole("list", { name: "Responses" })).toContainText(
    `Undid: put ${feature.title} back in the area of its code by ada`,
  );
  // Undone, nothing is left to answer.
  await expect(entry(reason).getByRole("button", { name: /^Actions for/ })).toHaveCount(0);
  await entry(reason).getByRole("link", { name: reason }).click();
  await expect(areasOf).toContainText("Area Search");
  await expect(areasOf).not.toContainText("Set by a person");

  // Set twice, the first setting can no longer be undone, and says why.
  await pick("\u00a0\u00a0Invoices");
  await pick("Sync");
  await expect(areasOf).toContainText(/Area Sync · Set by a person/);
  await backToMap(page);
  await openRecord(entry(`Put ${feature.title} in Sync`));
  await expect(entry(`Put ${feature.title} in Sync`)).toContainText("Invoices → Sync");
  const first = entry(reason).first();
  await first.getByRole("button", { name: /^Actions for/ }).click();
  await page.getByRole("menuitem", { name: "Undo" }).click();
  await expect(first.getByRole("alert")).toHaveText(
    "The area set for the change is another one now",
  );
  await expect(first.getByRole("list", { name: "Responses" })).toHaveCount(0);

  // Back to its code's area.
  await entry(`Put ${feature.title} in Sync`).getByRole("link").first().click();
  await featureAction(page, codes);
  await expect(areasOf).toContainText("Area Search");
  await expect(
    page.locator(".feature-page-title").getByRole("button", { name: /^Actions for/ }),
  ).toBeFocused();
  expect(await featureActions(page)).not.toContain(codes);
  await backToMap(page);
  // Newest first, above the one the Undo made.
  await openRecord(entry(`Put ${feature.title} back in the area of its code`).first());
  await expect(entry(`Put ${feature.title} back in the area of its code`).first()).toContainText(
    "Sync → Search",
  );
});

test("a feature only its set area kept goes with it, and the page says so", async ({ page }) => {
  const { features } = await mockAreas(page);
  const lonely = features.at(-1)!;
  await openFeatures(page);
  await openFeaturePage(page, lonely);
  await featureAction(page, "Set area…");
  const dialog = page.getByRole("dialog", { name: "Set area" });
  // Under no area, none is picked for it.
  await expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
  await expect(dialog.getByLabel("Area").locator("option").first()).toHaveText("Pick an area");
  await dialog.getByLabel("Area").selectOption({ label: "Reviews" });
  await dialog.getByRole("button", { name: "Save" }).click();
  await featureAction(page, "Use the code’s area");
  await expect(page.locator(".feature-page")).toHaveCount(0);
  await expect(page).not.toHaveURL(/feature=/);
  await expect(page.locator(".local-toast")).toContainText(
    `Nothing was left in ${lonely.title} but the area set for it.`,
  );
  await expect(page.locator(".features-main [data-row-id]").first()).toBeVisible();
  await expect(page.locator(".features-main").getByRole("heading", { name: "All" })).toBeFocused();
});

test("a feature removed once another's page is open leaves that page open", async ({ page }) => {
  const { features } = await mockAreas(page, { count: 6 });
  const lonely = features.at(-1)!;
  const other = features[0]!;
  await openFeatures(page, "?page=features&view=all&layout=list");
  const open = async (title: string) => {
    await page.locator(".features-main").getByRole("link", { name: title, exact: true }).click();
    const article = page.getByRole("article", { name: title });
    await expect(article.getByRole("heading", { level: 1 })).toBeVisible();
    return article;
  };
  await open(lonely.title);
  await featureAction(page, "Set area…");
  const dialog = page.getByRole("dialog", { name: "Set area" });
  await dialog.getByLabel("Area").selectOption({ label: "Reviews" });
  await dialog.getByRole("button", { name: "Save" }).click();
  let release = () => {};
  const released = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(`**/api/timeline/features/${lonely.id}`, async (route: Route) => {
    if (route.request().method() === "PATCH") await released;
    await route.fallback();
  });
  await featureAction(page, "Use the code’s area");
  // Its page says so until it is answered.
  await expect(page.locator(".feature-page").getByRole("status")).toContainText(
    "Moving it to its code’s area…",
  );
  await backToMap(page);
  await open(other.title);
  const read = page.waitForResponse((response) =>
    new URL(response.url()).pathname.endsWith("/timeline/areas"),
  );
  release();
  await expect(page.locator(".local-toast")).toContainText(`Nothing was left in ${lonely.title}`);
  await read;
  await settle(page);
  await expect(page.getByRole("article", { name: other.title })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`feature=${other.id}`));
});

test("with several mapped repositories shown, a feature's area is its own repository's", async ({
  page,
}) => {
  const { features } = await mockAreas(page, { other: true });
  await page.route("**/api/timeline/areas?*", async (route: Route) => {
    if (new URL(route.request().url()).searchParams.get("repository") !== "acme/other")
      return route.fallback();
    const area = { id: "their-area", name: "Theirs", description: "", paths: ["theirs"] };
    return route.fulfill({
      json: {
        repository: "acme/other",
        areas: [{ ...area, state: "active", pinned: [], features: [] }],
        retired: [],
        unmapped: { weight: 0, share: 0, features: [], folders: [] },
      },
    });
  });
  await page.route(`**/api/timeline/features/${features[0]!.id}`, (route: Route) =>
    route.fulfill({
      json: {
        feature: { ...features[0]!, digest: null, area_id: "area-2", area_set_by_person: true },
        pull_requests: [],
        sessions: [],
      },
    }),
  );
  await openFeatures(page, "?page=features&view=all&layout=list");
  await expect(showAs(page, "Areas")).toHaveAttribute("aria-pressed", "false");
  const article = await openFeaturePage(page, features[0]!);
  await expect(article.getByRole("navigation", { name: "Areas" })).toContainText(
    "Area Sync · Set by a person",
  );
  expect(await featureActions(page)).toEqual([
    "Rename…",
    "Edit description…",
    "Set area…",
    "Use the code’s area",
  ]);
  await featureAction(page, "Set area…");
  await expect(
    page.getByRole("dialog", { name: "Set area" }).getByLabel("Area").locator("option"),
  ).toHaveText(["Billing", "Reviews", "Search", "Sync"]);
});

test("a refusal to set a feature's area is said where it was asked", async ({ page }) => {
  const { features } = await mockAreas(page);
  await openFeatures(page);
  await openFeaturePage(page, features[0]!);
  await page.route(`**/api/timeline/features/${features[0]!.id}`, (route: Route) =>
    route.request().method() === "PATCH"
      ? route.fulfill({ status: 400, json: { message: "Pick an active area" } })
      : route.fallback(),
  );
  await featureAction(page, "Set area…");
  const dialog = page.getByRole("dialog", { name: "Set area" });
  await dialog.getByLabel("Area").selectOption({ label: "Sync" });
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Pick an active area");
});

test("a feature of another repository shown is not given the areas read", async ({ page }) => {
  const { features } = await mockAreas(page, { other: true });
  await page.route("**/api/timeline/features/other-feature-0", (route: Route) =>
    route.fulfill({
      json: {
        feature: {
          ...features[0]!,
          id: "other-feature-0",
          digest: null,
          repository: { id: "acme/other", full_name: "acme/other" },
          area_id: "their-area",
          area_set_by_person: false,
        },
        pull_requests: [],
        sessions: [],
      },
    }),
  );
  await openFeatures(page);
  const article = await openFeaturePage(page, { ...features[0]!, id: "other-feature-0" });
  await expect(article.getByRole("heading", { level: 1 })).toBeVisible();
  expect(await featureActions(page)).toEqual(["Rename…", "Edit description…"]);
  await expect(article.getByRole("navigation", { name: "Areas" })).toHaveCount(0);
});

test("a feature the code moved is kept there, or moved to another area", async ({ page }) => {
  const { features, responses } = await mockAreas(page);
  await openFeatures(page);
  const list = await openChangeLog(page);
  const moved = "Moved from Search to Reviews: #12 changed app/reviews";
  const entry = list.locator("li[data-change-kind]").filter({ hasText: moved });
  await expect((await entryMenu(page, moved)).getByRole("menuitem")).toHaveText(["Keep", "Move…"]);
  await page.getByRole("menuitem", { name: "Keep" }).click();
  await expect(entry).toContainText(`Kept ${features[3]!.title} in Reviews by ada`);
  // Kept, it can still go elsewhere; the picker opens on the area it left.
  const menu = await entryMenu(page, moved);
  await expect(menu.getByRole("menuitem")).toHaveText(["Move…"]);
  await menu.getByRole("menuitem", { name: "Move…" }).click();
  const dialog = page.getByRole("dialog", { name: "Move" });
  await expect(dialog.getByLabel("Area")).toHaveValue("area-1");
  await dialog.getByLabel("Area").selectOption({ label: "Billing" });
  await dialog.getByRole("button", { name: "Move" }).click();
  await expect(dialog).toBeHidden();
  await expect(entry).toContainText(`Put ${features[3]!.title} in Billing by ada`);
  expect(responses.at(-1)).toEqual({ action: "move", target: "area-4" });
  await entry.getByRole("link", { name: moved }).click();
  await expect(
    page.locator(".feature-page").getByRole("navigation", { name: "Areas" }),
  ).toContainText("Area Billing · Set by a person");
});

test("what a rebuild carried over is folded under its entry, its links opening the features of now", async ({
  page,
}) => {
  const { features, changes } = await mockAreas(page, { rebuilt: true, unsure: 1 });
  await openFeatures(page);
  const list = await openChangeLog(page);
  const entry = list.locator('li[data-change-kind="carried_over"]');
  const kept = entry.getByRole("list", { name: "Kept on changes" });
  await expect(entry).toContainText("Carried over a rebuild");
  await expect(kept).toBeHidden();
  await openRecord(entry);
  await expect(entry).toContainText("Code · Carried over a rebuild");
  await expect(kept.getByRole("listitem")).toHaveCount(6);
  await expect(kept.getByRole("listitem").first()).toHaveText(
    `${features[0]!.title} · title and description · area Invoices · #31, #34`,
  );
  await expect(kept.getByRole("listitem").nth(1)).toContainText("#35 · made again");
  await entry.getByRole("button", { name: "Show 3 more" }).click();
  await expect(kept.getByRole("listitem")).toHaveCount(9);
  // The keys go on at the first one it brought.
  await expect(kept.getByRole("listitem").nth(6).getByRole("link")).toBeFocused();
  await expect(entry.getByRole("list", { name: "Kept out of any change" })).toHaveText("#40, #41");
  await expect(
    entry.getByRole("list", { name: "Kept out of where it does not belong" }).getByRole("listitem"),
  ).toHaveText([
    `#36 not in ${features[2]!.title}`,
    `#37 not in ${features[3]!.title} · to be placed again`,
    `${features[4]!.title} not in ${features[5]!.title}`,
  ]);
  const waiting = entry.getByRole("list", { name: "Waiting for a later rebuild" });
  await expect(waiting.getByRole("listitem")).toHaveText([
    "Title of Plan upgrades: no rebuilt change holds enough of its pull requests",
    "Area Billing of Plan upgrades: no rebuilt change holds enough of its pull requests",
  ]);
  await expect(entry.getByRole("list", { name: "Not carried over" })).toHaveText(
    "#38 kept out of Plan upgrades: none of its pull requests are in the rebuilt changes",
  );

  // A feature no rebuilt one continues says so.
  await waiting.getByRole("link").first().click();
  await expect(page.locator(".feature-page")).toContainText("This change is archived");
  // Back from it, the lists are open as they were.
  await backToMap(page);
  await settle(page);
  await expect(kept.getByRole("listitem")).toHaveCount(9);
  await expect(kept.getByRole("listitem").first()).toBeVisible();
  // One made again opens as the feature of now, whose address takes its place.
  changes.find((each) => each.id === "change-u0")!.detail.feature = "old-feature";
  changes.find((each) => each.id === "change-u0")!.detail.favoured = "old-favoured";
  await page.reload();
  const fetched = "Improves how results are fetched";
  await list.getByRole("link", { name: fetched }).click();
  await expect(page.getByRole("article", { name: features[4]!.title })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`feature=${features[4]!.id}`));
  await expect(page.getByText("Merged into another change")).toHaveCount(0);
  await backToMap(page);
  // An address asking for a tab of it opens that tab.
  await page.goto(
    new URL("?page=features&feature=old-feature&feature_tab=history", page.url()).toString(),
  );
  await expect(page).toHaveURL(new RegExp(`feature=${features[4]!.id}.*feature_tab=history`));
  await expect(page.locator(".feature-page").getByRole("tab", { name: "History" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await backToMap(page);
  await openChangeLog(page);
  // And is what the picker opens on when the checks favoured it.
  await (await entryMenu(page, fetched)).getByRole("menuitem", { name: "Wrong…" }).click();
  await expect(page.getByRole("dialog").getByLabel(/^Change/)).toHaveValue(features[5]!.id);
});

test("what a rebuild carried over stays open while a feature from it, and another page, is read", async ({
  page,
}) => {
  const { features } = await mockAreas(page, { rebuilt: true });
  await openFeatures(page);
  const entry = (await openChangeLog(page)).locator('li[data-change-kind="carried_over"]');
  const kept = entry.getByRole("list", { name: "Kept on changes" });
  await openRecord(entry);
  await entry.getByRole("button", { name: "Show 3 more" }).click();
  await kept.getByRole("link", { name: features[0]!.title }).click();
  await expect(page.getByRole("article", { name: features[0]!.title })).toBeVisible();
  await page.getByRole("link", { name: "Sessions", exact: true }).click();
  await expect(page.locator(".feature-page")).toHaveCount(0);
  await page.goBack();
  await expect(page.getByRole("article", { name: features[0]!.title })).toBeVisible();
  await page.goBack();
  await expect(page.locator(".feature-page")).toHaveCount(0);
  await expect(kept.getByRole("listitem")).toHaveCount(9);
  await expect(kept.getByRole("listitem").first()).toBeVisible();
});

test("on a narrow window what a rebuild carried over has the row's whole width", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockAreas(page, { rebuilt: true });
  await openFeatures(page);
  const entry = (await openChangeLog(page)).locator('li[data-change-kind="carried_over"]');
  await openRecord(entry);
  const box = async (of: Locator) => (await of.boundingBox())!;
  const lists = await box(entry.getByRole("region"));
  const menu = await box(entry.getByRole("button", { name: /^Actions for/ }));
  expect(lists.x + lists.width).toBeGreaterThanOrEqual(menu.x + menu.width - 1);
  expect(lists.y).toBeGreaterThan(menu.y + menu.height);
});

test("an entry about a pull request names it, under every filter, and opens it", async ({
  page,
}) => {
  await mockAreas(page, { featureChanges: true, unsure: 3 });
  await openFeatures(page);
  const entries = (await openChangeLog(page)).locator("li[data-change-kind]");
  const entry = (text: string) => entries.filter({ hasText: text });
  const started = entry("A new outcome: seat limits");
  for (const name of ["All", "New", "Unsure"]) {
    await changeFilter(page, name).click();
    await expect(started).toContainText("Change started · #22");
    await openRecord(started);
    await expect(started).toContainText("Model (feature-assign-v3) · Change started");
  }
  const link = started.getByRole("link", { name: "#22", exact: true });
  await expect(link).toHaveAttribute("href", /\?repository=acme%2Fdemo&pr=22$/);
  await expect(link).toHaveAttribute("title", "Seat limits on the plan page");
  // One that is about no single pull request names none.
  await changeFilter(page, "All").click();
  await expect(entry("Both add shared sync")).toContainText("Changes merged");
  await expect(entry("Both add shared sync").getByRole("link", { name: /^#/ })).toHaveCount(0);
});

test("a feature picked before the favoured one is read stays picked", async ({ page }) => {
  const { features } = await mockAreas(page, { unsure: 1 });
  const favoured = features[1]!;
  const reading = await hold(page, (url) => url.pathname.endsWith(`/features/${favoured.id}`));
  await openFeatures(page);
  await openChangeLog(page);
  await (await entryMenu(page, "Improves how results are fetched"))
    .getByRole("menuitem", { name: "Wrong…" })
    .click();
  const picker = page.getByRole("dialog").getByLabel(/^Change/);
  await picker.selectOption("none");
  reading.release();
  // Read, it is listed first, and not picked.
  await expect(picker.locator("option").nth(2)).toHaveText(favoured.title);
  await expect(picker).toHaveValue("none");
  await expect(page.getByRole("button", { name: "Mark wrong" })).toBeEnabled();
});

test("with every unsure entry of a page answered by the keys, the next ones are read", async ({
  page,
}) => {
  test.slow();
  await mockAreas(page, { unsure: 102 });
  await openFeatures(page);
  const list = await openChangeLog(page);
  const entries = list.locator("li[data-change-kind]");
  await changeFilter(page, "Unsure").click();
  await expect(entries).toHaveCount(100);
  await entries
    .first()
    .getByRole("button", { name: /^Actions for/ })
    .focus();
  for (let left = 99; left > 0; left--) {
    await page.keyboard.press("Enter");
    await page.keyboard.press("Enter");
    await expect(entries).toHaveCount(left);
  }
  await page.keyboard.press("Enter");
  await page.keyboard.press("Enter");
  await expect(entries).toHaveText([/part 99/, /part 100/]);
  await expect(page.getByText("Nothing unsure")).toHaveCount(0);
});

test("an answered record keeps a readable title, clear of its ⋯, at every width", async ({
  page,
}) => {
  const { changes } = await mockAreas(page, { featureChanges: true });
  const reason =
    "Continues the search paging work: the same cursor, page size and result ordering as the first pull request";
  changes.find((each) => each.id === "change-f3")!.reason = reason;
  await openFeatures(page);
  const list = await openChangeLog(page);
  const record = list.locator("li[data-change-kind]").filter({ hasText: reason });
  // The longest answer, after which the record still has its ⋯.
  await (await entryMenu(page, reason)).getByRole("menuitem", { name: "Wrong…" }).click();
  const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
  await wrong.getByLabel("Let the model retry").check();
  await wrong.getByRole("button", { name: "Mark wrong" }).click();
  await expect(record).toContainText("Pull request moved · Marked wrong");
  const line = record.locator("button[aria-expanded]").first();
  for (const width of [1280, 1024, 780, 390]) {
    await page.setViewportSize({ width, height: 844 });
    for (const open of [true, false]) {
      if ((await line.getAttribute("aria-expanded")) !== String(open))
        await line.click({ position: { x: 8, y: 20 } });
      await expect(line).toHaveAttribute("aria-expanded", String(open));
      const at = `${width}px, ${open ? "open" : "closed"}`;
      const boxes = await record.evaluate((row) => {
        const time = row.querySelector("time")!;
        const [title, note, when, menu] = [
          row.querySelector("a")!,
          time.previousElementSibling!,
          time,
          row.querySelector(".row-menu-button")!,
        ].map((element) => element.getBoundingClientRect());
        return {
          width: title!.width,
          // The ⋯ is right of all the rest, beside the title's first line.
          clear: menu!.left - Math.max(title!.right, note!.right, when!.right),
          offLine: Math.abs((menu!.top + menu!.bottom) / 2 - title!.top - 12),
          past: menu!.right - row.getBoundingClientRect().right,
          overflows: [row, row.closest(".features-main")!].some(
            (element) => element.scrollWidth > element.clientWidth,
          ),
        };
      });
      expect(boxes.width, at).toBeGreaterThan(200);
      expect(boxes.clear, at).toBeGreaterThanOrEqual(0);
      expect(boxes.offLine, at).toBeLessThan(4);
      expect(boxes.past, at).toBeLessThanOrEqual(0);
      expect(boxes.overflows, at).toBe(false);
    }
  }
});

test("an area without features shows 0 and why, and its ⋯ is found by the keys", async ({
  page,
}) => {
  await mockAreas(page);
  await openFeatures(page);
  const main = page.locator(".features-main");
  await main.getByRole("button", { name: "New area" }).click();
  const form = main.getByRole("form", { name: "New area" });
  await form.getByLabel("Name").fill("Docs");
  await form.getByLabel(/^Paths/).fill("docs");
  await form.getByRole("button", { name: "Create area" }).click();
  const docs = main.getByRole("region", { name: "Docs" });
  await expect(docs.locator(".list-heading-count")).toHaveText("0");
  await expect(docs).toContainText("None of the changes has its code under these paths yet.");
  // The ⋯ shows faintly at rest and fully with the keys on its heading.
  const more = main.getByRole("button", { name: "Actions for Search" });
  expect(
    Number(await more.evaluate((element) => getComputedStyle(element).opacity)),
  ).toBeGreaterThan(0);
  await main
    .getByRole("region", { name: "Search" })
    .getByRole("button", { name: /^Search/ })
    .focus();
  await expect(more).toHaveCSS("opacity", "1");
});

test("over two repositories, one mapped, each has its own heading, the features of the other under its", async ({
  page,
}) => {
  await mockAreas(page, { other: true });
  await openFeatures(page);
  await expect(showAs(page, "Areas")).toHaveAttribute("aria-pressed", "true");
  // The areas under the heading of the repository they are of.
  const demo = page.getByRole("region", { name: "acme/demo" });
  expect(await demo.locator("section.features-area").count()).toBe(5);
  expect(await sectionNames(page)).toEqual([
    "Search",
    "Sync",
    "Reviews",
    "Billing",
    "Not in an area",
  ]);
  // The other's features are folded under its own, after the larger one.
  expect(
    await page
      .locator("section.features-repository")
      .evaluateAll((all) => all.map((each) => each.getAttribute("aria-label"))),
  ).toEqual(["acme/demo", "acme/other"]);
  const other = page.getByRole("region", { name: "acme/other" });
  await expect(other.locator(".list-heading-count")).toHaveText("3");
  await expect(other.locator("li[data-row-id]").first()).toBeHidden();
  await other.getByRole("button", { name: /^acme\/other/ }).click();
  await expect(other.locator("li[data-row-id]:visible")).toHaveCount(3);
});

test("the tree reads each area's first features, however many there are", async ({ page }) => {
  await mockAreas(page, { count: 620 });
  const reads: string[] = [];
  page.on("request", (request) => {
    if (request.url().includes("/api/timeline/features?")) reads.push(request.url());
  });
  await openFeatures(page);
  await expect(page.locator(".features-main li[data-row-id]")).toHaveCount(25);
  const search = page.getByRole("region", { name: "Search" });
  await search.getByRole("button", { name: /^Search/ }).click();
  await expect(search.getByRole("button", { name: "Show 173 more" })).toBeVisible();
  expect(reads).toEqual([]);
});

test("an area of more than 500 changes reads up to 500 at each Show more", async ({ page }) => {
  await mockAreas(page, { count: 1800 });
  await openFeatures(page);
  const search = page.getByRole("region", { name: "Search" });
  await expect(search.locator(".list-heading-count")).toHaveText("515");
  await search.getByRole("button", { name: /^Search/ }).click();
  await search.getByRole("button", { name: "Show 495 more" }).click();
  await expect(search.locator("li[data-row-id]")).toHaveCount(500);
  await search.getByRole("button", { name: "Show 15 more" }).click();
  await expect(search.locator("li[data-row-id]")).toHaveCount(515);
  await expect(search.getByRole("button", { name: /more/ })).toHaveCount(0);
});

test("before any area the directory is the list it was, with its change log", async ({ page }) => {
  const { features } = await mockAreas(page, { withAreas: false, featureChanges: true });
  await openFeatures(page);
  const nav = page.getByRole("navigation", { name: "Views and people" });
  await expect(nav.getByRole("button", { name: /^In progress/ })).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(showAs(page, "Areas")).toHaveCount(0);
  await expect(page.locator(".features-main section.features-area")).toHaveCount(0);
  // The features' change log is there without areas.
  const list = await openChangeLog(page);
  await expect(list.locator("li[data-change-kind]").first()).toContainText(
    `Renamed to ${features[6]!.title}`,
  );
  await expect(list.locator("li[data-change-kind]")).toHaveCount(5);
});

test("the tree fits a narrow window", async ({ page }) => {
  await mockAreas(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await openFeatures(page);
  const main = page.locator(".features-main");
  expect(await main.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  // A row keeps its title.
  await main
    .getByRole("region", { name: "Search" })
    .getByRole("button", { name: /^Search/ })
    .click();
  const title = main.locator(".features-title").first();
  expect((await title.boundingBox())!.width).toBeGreaterThan(120);
  await areaMenu(page, "Search");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const edit = main.getByRole("form", { name: "Edit Search" });
  await expect(edit.getByLabel("Name")).toBeInViewport();
  expect(await main.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
});

test("beside the views, a narrow window gives the titles the room", async ({ page }) => {
  await mockAreas(page);
  await page.setViewportSize({ width: 820, height: 900 });
  await openFeatures(page);
  const search = page.getByRole("region", { name: "Search" });
  await search.getByRole("button", { name: /^Search/ }).click();
  const row = search.locator("li[data-row-id]").first();
  const title = (await row.locator(".features-title").boundingBox())!;
  const status = (await row.locator(".features-status").boundingBox())!;
  const figure = (await row.locator(".features-figure").boundingBox())!;
  // The status and the last change stack in one column.
  expect(Math.abs(status.x - figure.x)).toBeLessThan(2);
  expect(figure.y).toBeGreaterThan(status.y);
  expect(title.width).toBeGreaterThan(260);
});

test("the map is viewed from a branch: code not on main yet, branch paths, closed ones", async ({
  page,
}) => {
  await mockAreas(page, { branches: true });
  await openFeatures(page);
  const main = page.locator(".features-main");
  // On main, the code only on an open pull request is apart, not a gap.
  expect(await sectionNames(page)).toEqual([
    "Search",
    "Sync",
    "Reviews",
    "Billing",
    "Not in an area",
    "Not on main yet",
  ]);
  const pending = main.getByRole("region", { name: "Not on main yet" });
  await expect(pending).toContainText("Code only on other branches: app/settings");
  await expect(pending.locator(".list-heading-count")).toHaveText("6");
  await expect(main.getByRole("region", { name: "Not in an area" })).toContainText(
    "Code under no area: app/onboarding",
  );
  // Sync keeps the path a branch closed unmerged had.
  await expect(main.getByRole("region", { name: "Sync" })).toContainText(
    "app/abandoned: not in any open branch",
  );
  // The picker: main, the open pull requests' branches, the local ones.
  const picker = page.getByRole("combobox", { name: "Branch" });
  await expect(picker).toHaveValue("");
  expect(await picker.locator("option").allTextContents()).toEqual([
    "main",
    "daniel/sync · #1582",
    "fix (#1590)",
    "paul/try",
  ]);

  // On the branch its code is real: under no area there.
  await picker.selectOption("daniel/sync");
  await expect(page).toHaveURL(/branch=daniel%2Fsync/);
  await expect
    .poll(() => sectionNames(page))
    .toEqual(["Search", "Sync", "Reviews", "Billing", "Not in an area"]);
  await expect(main.getByRole("region", { name: "Not in an area" })).toContainText(
    "app/onboarding, app/settings",
  );
  // A path only the branch holds is added there as any other.
  await areaMenu(page, "Reviews");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const edit = main.getByRole("form", { name: "Edit Reviews" });
  await edit.getByLabel(/^Paths/).fill("app/reviews\napp/share");
  await edit.getByRole("button", { name: "Save" }).click();
  await expect(main.getByRole("region", { name: "Reviews" }).getByRole("status")).toHaveText(
    "Saved.",
  );

  // Back on main, it is only on that branch.
  await picker.selectOption("");
  await expect(page).not.toHaveURL(/branch=/);
  await expect(main.getByRole("region", { name: "Reviews" })).toContainText(
    "app/share: only on daniel/sync",
  );
  // Added on main, the edit says where it is.
  await areaMenu(page, "Billing");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const billing = main.getByRole("form", { name: "Edit Billing" });
  await billing.getByLabel(/^Paths/).fill("app/billing\napp/share");
  await billing.getByRole("button", { name: "Save" }).click();
  await expect(main.getByRole("region", { name: "Billing" }).getByRole("status")).toHaveText(
    "Saved. Took app/share from Reviews. app/share is only on daniel/sync.",
  );

  // The closed branch's path: one click removes it in the editor.
  await areaMenu(page, "Sync");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const sync = main.getByRole("form", { name: "Edit Sync" });
  const away = sync.getByRole("list", { name: "Paths not on this branch" });
  await expect(away).toHaveText(/app\/abandoned\s*not in any open branch/);
  await away.getByRole("button", { name: "Remove app/abandoned" }).click();
  await expect(sync.getByLabel(/^Paths/)).toHaveValue("app/sync");
  await expect(away).toHaveCount(0);
  await sync.getByRole("button", { name: "Save" }).click();
  await expect(main.getByRole("region", { name: "Sync" }).getByRole("status")).toHaveText("Saved.");
  await expect(main.getByRole("region", { name: "Sync" })).not.toContainText("app/abandoned");
});

// Pictures and a walkthrough for a pull request, on request (AREA_EVIDENCE
// names the directory, relative to oss/app).
const evidence = process.env.AREA_EVIDENCE ?? "";
test("evidence: the tree, light and dark, wide and narrow, and a walkthrough", async ({
  browser,
}) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  const heading = (page: Page, name: string) =>
    page
      .locator(".features-main")
      .getByRole("region", { name })
      .getByRole("button", { name: new RegExp(`^${name}`) });
  for (const scheme of ["light", "dark"] as const)
    for (const [name, width, height] of [
      ["wide", 1440, 900],
      ["820", 820, 900],
      ["narrow", 390, 844],
    ] as const) {
      const context = await browser.newContext({
        viewport: { width, height },
        colorScheme: scheme,
      });
      const page = await context.newPage();
      await mockAreas(page, { count: 60 });
      await openFeatures(page);
      const shot = (what: string) =>
        page.screenshot({
          path: `${evidence}/${what}-${name}-${scheme}.png`,
          animations: "disabled",
        });
      await shot("tree-folded");
      await heading(page, "Search").click();
      await shot("tree-open");
      if (name === "wide") {
        await areaMenu(page, "Billing");
        await page.getByRole("menuitem", { name: "Edit area" }).click();
        const edit = page.getByRole("form", { name: "Edit Billing" });
        await edit.getByLabel("Name").fill("search");
        await edit.getByRole("button", { name: "Save" }).click();
        await expect(edit.getByRole("alert")).toBeVisible();
        await shot("duplicate-name");
        await edit.getByLabel("Name").fill("Plans");
        await edit.getByLabel(/^Paths/).fill("app/billing\napp/sync");
        await edit.getByRole("button", { name: "Save" }).click();
        await expect(page.getByRole("region", { name: "Plans" }).getByRole("status")).toBeVisible();
        await shot("saved-at-area");
        await areaMenu(page, "Reviews");
        await page.getByRole("menuitem", { name: "Merge into…" }).click();
        await page
          .getByRole("dialog", { name: "Merge Reviews" })
          .getByRole("button", { name: "Merge" })
          .click();
        await areaMenu(page, "Plans");
        await page.getByRole("menuitem", { name: "Retire area…" }).click();
        await page
          .getByRole("dialog", { name: "Retire Plans" })
          .getByRole("button", { name: "Retire" })
          .click();
        await page.getByRole("button", { name: "Map history" }).click();
        await expect(page.getByRole("region", { name: "Retired areas" })).toBeVisible();
        await shot("map-changes");
      }
      await context.close();
    }
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: `${evidence}/video`, size: { width: 1280, height: 800 } },
  });
  const page = await context.newPage();
  const pause = () => page.waitForTimeout(900);
  await mockAreas(page, { count: 60 });
  await openFeatures(page);
  await pause();
  // The overview, then one area opened by a click and one by the keys.
  await heading(page, "Search").click();
  await pause();
  await page.keyboard.press("k");
  await pause();
  await page.keyboard.press("Enter");
  await pause();
  await page.keyboard.press("j");
  await pause();
  await page.keyboard.press("Enter");
  await pause();
  await page.keyboard.press("j");
  await pause();
  // An edit that takes a path from another area, said at the area.
  await areaMenu(page, "Billing");
  await page.getByRole("menuitem", { name: "Edit area" }).click();
  const edit = page.getByRole("form", { name: "Edit Billing" });
  await edit.getByLabel("Name").fill("sync");
  await edit.getByRole("button", { name: "Save" }).click();
  await pause();
  await edit.getByLabel("Name").fill("Plans");
  await edit.getByLabel(/^Paths/).fill("app/billing\napp/reviews");
  await pause();
  await edit.getByRole("button", { name: "Save" }).click();
  await pause();
  await pause();
  await areaMenu(page, "Sync");
  await page.getByRole("menuitem", { name: "Merge into…" }).click();
  await pause();
  await page
    .getByRole("dialog", { name: "Merge Sync" })
    .getByRole("button", { name: "Merge" })
    .click();
  await pause();
  // Map history: the merge with the features that followed, then a restore.
  await page.getByRole("button", { name: "Map history" }).click();
  await pause();
  await pause();
  const retired = page.getByRole("region", { name: "Retired areas" });
  await retired.getByRole("button", { name: "Actions for Sync" }).click();
  await pause();
  await page.getByRole("menuitem", { name: "Restore area" }).click();
  await pause();
  await page
    .getByRole("navigation", { name: "Views and people" })
    .getByRole("button", { name: /^All/ })
    .click();
  await pause();
  await pause();
  await context.close();
});

test("evidence: the map viewed from branches, light and dark, wide and narrow, and a walkthrough", async ({
  browser,
}) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  const editArea = async (page: Page, name: string) => {
    await areaMenu(page, name);
    await page.getByRole("menuitem", { name: "Edit area" }).click();
    return page.locator(".features-main").getByRole("form", { name: `Edit ${name}` });
  };
  for (const scheme of ["light", "dark"] as const)
    for (const [name, width, height] of [
      ["wide", 1440, 900],
      ["narrow", 390, 844],
    ] as const) {
      const context = await browser.newContext({
        viewport: { width, height },
        colorScheme: scheme,
      });
      const page = await context.newPage();
      await mockAreas(page, { count: 60, branches: true });
      await openFeatures(page);
      const shot = (what: string) =>
        page.screenshot({
          path: `${evidence}/${what}-${name}-${scheme}.png`,
          animations: "disabled",
        });
      await page
        .getByRole("region", { name: "Not on main yet" })
        .getByRole("button", { name: /^Not on main yet/ })
        .click();
      await shot("branch-main");
      await page.getByRole("combobox", { name: "Branch" }).selectOption("daniel/sync");
      await expect.poll(() => sectionNames(page)).not.toContain("Not on main yet");
      await shot("branch-daniel-sync");
      await page.getByRole("combobox", { name: "Branch" }).selectOption("");
      await expect.poll(() => sectionNames(page)).toContain("Not on main yet");
      await editArea(page, "Sync");
      await shot("branch-closed-path");
      await context.close();
    }
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: `${evidence}/video-branches`, size: { width: 1280, height: 800 } },
  });
  const page = await context.newPage();
  const pause = () => page.waitForTimeout(900);
  await mockAreas(page, { count: 60, branches: true });
  await openFeatures(page);
  await pause();
  // Not on main yet, apart from the gaps.
  await page
    .getByRole("region", { name: "Not on main yet" })
    .getByRole("button", { name: /^Not on main yet/ })
    .click();
  await pause();
  await pause();
  // On the pull request's branch its code is real; a path of it is added.
  const picker = page.getByRole("combobox", { name: "Branch" });
  await picker.selectOption("daniel/sync");
  await pause();
  await pause();
  const reviews = await editArea(page, "Reviews");
  await pause();
  await reviews.getByLabel(/^Paths/).fill("app/reviews\napp/share");
  await pause();
  await reviews.getByRole("button", { name: "Save" }).click();
  await pause();
  // Back on main the path is only on the branch.
  await picker.selectOption("");
  await pause();
  await page.getByRole("region", { name: "Reviews" }).scrollIntoViewIfNeeded();
  await pause();
  await pause();
  // A closed branch's path, removed at one click.
  const sync = await editArea(page, "Sync");
  await pause();
  await pause();
  await sync.getByRole("button", { name: "Remove app/abandoned" }).click();
  await pause();
  await sync.getByRole("button", { name: "Save" }).click();
  await pause();
  await pause();
  await context.close();
});

test("evidence: the change log, light and dark, and a walkthrough of New, Keep, Move and Wrong", async ({
  browser,
}) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  for (const scheme of ["light", "dark"] as const) {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 860 },
      colorScheme: scheme,
    });
    const page = await context.newPage();
    const { features } = await mockAreas(page, { featureChanges: true });
    await openFeatures(page);
    await openChangeLog(page);
    const main = page.locator(".features-main");
    const shot = (what: string, target = main) =>
      target.screenshot({ path: `${evidence}/${what}-${scheme}.png`, animations: "disabled" });
    await (await entryMenu(page, "Continues the search paging work"))
      .getByRole("menuitem", { name: "Keep" })
      .click();
    await expect(main.getByText(/Kept #12/)).toBeVisible();
    await shot("change-log");
    await entryMenu(page, "Adds to the review flow");
    await page.screenshot({
      path: `${evidence}/change-menu-${scheme}.png`,
      animations: "disabled",
    });
    await page.getByRole("menuitem", { name: "Move…" }).click();
    const move = page.getByRole("dialog", { name: "Move" });
    const found = page.waitForResponse((response) => response.url().includes("q=search"));
    await move.getByLabel("Find a change").fill("search");
    await found;
    await move.getByLabel(/^Change/).selectOption({ label: features[0]!.title });
    await shot("change-move", move);
    await move.getByRole("button", { name: "Cancel" }).click();
    await (await entryMenu(page, "Adds to the review flow"))
      .getByRole("menuitem", { name: "Wrong…" })
      .click();
    const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
    await wrong.getByLabel("Let the model retry").check();
    await wrong.getByLabel("Note (optional)").fill("Invoices belong with billing");
    await shot("change-wrong", wrong);
    await wrong.getByRole("button", { name: "Cancel" }).click();
    await page
      .getByRole("tablist", { name: "Show entries" })
      .getByRole("tab", { name: "New", exact: true })
      .click();
    await expect(main.locator("li[data-change-kind]")).toHaveCount(2);
    await shot("change-log-new");
    await context.close();
  }
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: `${evidence}/video`, size: { width: 1280, height: 800 } },
  });
  const page = await context.newPage();
  const pause = () => page.waitForTimeout(900);
  const { features } = await mockAreas(page, { featureChanges: true });
  await openFeatures(page);
  await pause();
  await openChangeLog(page);
  await pause();
  // New, then All again.
  const filter = page.getByRole("tablist", { name: "Show entries" });
  await filter.getByRole("tab", { name: "New", exact: true }).click();
  await pause();
  await pause();
  await filter.getByRole("tab", { name: "All", exact: true }).click();
  await pause();
  // Keep.
  await entryMenu(page, "Continues the search paging work");
  await pause();
  await page.getByRole("menuitem", { name: "Keep" }).click();
  await pause();
  // Move, picking a feature by typing.
  await entryMenu(page, "A new outcome: offline export");
  await pause();
  await page.getByRole("menuitem", { name: "Move…" }).click();
  const move = page.getByRole("dialog", { name: "Move" });
  await pause();
  await move.getByLabel("Find a change").pressSequentially("bulk", { delay: 80 });
  await pause();
  await move.getByLabel(/^Change/).selectOption({ label: features[3]!.title });
  await pause();
  await move.getByRole("button", { name: "Move" }).click();
  await pause();
  // Wrong, letting the model retry, with a note.
  await entryMenu(page, "Adds to the review flow");
  await pause();
  await page.getByRole("menuitem", { name: "Wrong…" }).click();
  const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
  await pause();
  await wrong.getByLabel("Let the model retry").check();
  await pause();
  await wrong
    .getByLabel("Note (optional)")
    .pressSequentially("Invoices belong with billing", { delay: 40 });
  await pause();
  await wrong.getByRole("button", { name: "Mark wrong" }).click();
  await pause();
  await pause();
  await context.close();
});

test("evidence: the Unsure filter, light and dark, and a walkthrough", async ({ browser }) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  const fetched = "Improves how results are fetched";
  for (const scheme of ["light", "dark"] as const)
    for (const [name, width, height] of [
      ["wide", 1280, 860],
      ["narrow", 390, 844],
    ] as const) {
      const context = await browser.newContext({
        viewport: { width, height },
        colorScheme: scheme,
      });
      const page = await context.newPage();
      const { features, changes } = await mockAreas(page, { featureChanges: true, unsure: 3 });
      await openFeatures(page);
      await openChangeLog(page);
      const shot = (what: string) =>
        page.screenshot({
          path: `${evidence}/${what}-${name}-${scheme}.png`,
          animations: "disabled",
        });
      await expect(page.getByText(/^Unsure:/)).toHaveCount(3);
      await shot("unsure-under-all");
      await changeFilter(page, "Unsure").click();
      await expect(page.locator("li[data-change-kind]")).toHaveCount(3);
      await shot("unsure-filter");
      await (await entryMenu(page, fetched)).getByRole("menuitem", { name: "Wrong…" }).click();
      const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
      await expect(wrong.getByLabel(/^Change/)).toHaveValue(features[1]!.id);
      await shot("unsure-picker-favoured");
      await wrong.getByRole("button", { name: "Cancel" }).click();
      for (const each of changes) each.unsure = false;
      await changeFilter(page, "All").click();
      await changeFilter(page, "Unsure").click();
      await expect(page.getByText("Nothing unsure")).toBeVisible();
      await shot("unsure-empty");
      await context.close();
    }
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: `${evidence}/video`, size: { width: 1280, height: 800 } },
  });
  const page = await context.newPage();
  const pause = () => page.waitForTimeout(1100);
  await mockAreas(page, { featureChanges: true, unsure: 3 });
  await openFeatures(page);
  await openChangeLog(page);
  await pause();
  await changeFilter(page, "Unsure").click();
  await pause();
  // The reason, then the feature it names picked already.
  await page.locator("li[data-change-kind]").first().hover();
  await pause();
  await pause();
  await entryMenu(page, fetched);
  await pause();
  await page.getByRole("menuitem", { name: "Wrong…" }).click();
  const wrong = page.getByRole("dialog", { name: "Mark as wrong" });
  await pause();
  await pause();
  await wrong.getByRole("button", { name: "Mark wrong" }).click();
  await expect(page.locator("li[data-change-kind]")).toHaveCount(2);
  await pause();
  await pause();
  // Under All it stands answered.
  await changeFilter(page, "All").click();
  await pause();
  await pause();
  await context.close();
});

test("evidence: a feature's area and what a rebuild carried over, light and dark, and a walkthrough", async ({
  browser,
}) => {
  test.skip(!evidence, "taken on request");
  test.slow();
  await mkdir(evidence, { recursive: true });
  const invoices = "\u00a0\u00a0Invoices";
  for (const scheme of ["light", "dark"] as const)
    for (const [name, width, height] of [
      ["wide", 1280, 860],
      ["narrow", 390, 844],
    ] as const) {
      const context = await browser.newContext({
        viewport: { width, height },
        colorScheme: scheme,
      });
      const page = await context.newPage();
      const { features } = await mockAreas(page, { rebuilt: true });
      await openFeatures(page);
      const article = await openFeaturePage(page, features[0]!);
      const shot = (what: string) =>
        page.screenshot({
          path: `${evidence}/${what}-${name}-${scheme}.png`,
          animations: "disabled",
        });
      await featureAction(page, "Set area…");
      const dialog = page.getByRole("dialog", { name: "Set area" });
      await dialog.getByLabel("Area").selectOption({ label: invoices });
      await shot("area-picker");
      await dialog.getByRole("button", { name: "Save" }).click();
      await expect(article.getByText("Set by a person")).toBeVisible();
      await shot("area-set");
      await backToMap(page);
      const list = await openChangeLog(page);
      await openRecord(list.locator('li[data-change-kind="carried_over"]'));
      await shot("change-log");
      await list.locator('li[data-change-kind="carried_over"]').scrollIntoViewIfNeeded();
      await list.getByText("Not carried over").scrollIntoViewIfNeeded();
      await shot("carried-over");
      await context.close();
    }
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    recordVideo: { dir: `${evidence}/video`, size: { width: 1280, height: 800 } },
  });
  const page = await context.newPage();
  const pause = () => page.waitForTimeout(1100);
  const { features } = await mockAreas(page, { rebuilt: true });
  await openFeatures(page);
  const article = await openFeaturePage(page, features[0]!);
  await pause();
  await featureAction(page, "Set area…");
  const dialog = page.getByRole("dialog", { name: "Set area" });
  await pause();
  await dialog.getByLabel("Area").selectOption({ label: invoices });
  await pause();
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(article.getByText("Set by a person")).toBeVisible();
  await pause();
  await pause();
  await backToMap(page);
  await openChangeLog(page);
  await pause();
  const reason = `Put ${features[0]!.title} in Invoices`;
  await entryMenu(page, reason);
  await pause();
  await page.getByRole("menuitem", { name: "Undo" }).click();
  await expect(page.getByText(/^Undid: put/)).toBeVisible();
  await pause();
  await pause();
  // What a rebuild carried over, opened.
  await openRecord(page.locator('li[data-change-kind="carried_over"]'));
  await pause();
  await page.getByRole("button", { name: "Show 3 more" }).click();
  await pause();
  await page.getByText("Not carried over").scrollIntoViewIfNeeded();
  await pause();
  await pause();
  // Undone, the page has its code's area; set again, it is given back there.
  await page.getByRole("link", { name: reason }).click();
  await expect(article.getByRole("navigation", { name: "Areas" })).toContainText("Area Search");
  await pause();
  await featureAction(page, "Set area…");
  await dialog.getByLabel("Area").selectOption({ label: "Sync" });
  await pause();
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(article.getByText("Set by a person")).toBeVisible();
  await pause();
  await article.getByRole("button", { name: /^Actions for/ }).click();
  await page.getByRole("menuitem", { name: /^Use the code’s area/ }).hover();
  await pause();
  await page.getByRole("menuitem", { name: /^Use the code’s area/ }).click();
  await expect(article.getByRole("navigation", { name: "Areas" })).toContainText("Area Search");
  await pause();
  await pause();
  await context.close();
});
