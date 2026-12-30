import { describe, expect, it } from "vitest";
import { featureSearch } from "./feature-links";
import {
  ancestorsOf,
  type AreaChange,
  areasOf,
  type AreasView,
  branchIn,
  type AreaTreeGroup,
  changePaths,
  editNotice,
  mapEntries,
  nestGroups,
  repositoryNodes,
  treeRowIds,
  withBranch,
  withinOf,
} from "./feature-areas";
import { dateSections, directoryOf, directoryQuery } from "./features";

describe("dateSections", () => {
  const now = Date.parse("2026-12-07T12:00:00Z");
  const at = (days: number) => ({
    last_activity_at: new Date(now - days * 86_400_000).toISOString(),
  });

  it("puts each feature under This week, This month or Earlier by its last change", () => {
    const sections = dateSections([at(0), at(7), at(8), at(30), at(31)], now);
    expect(sections.map((section) => [section.title, section.rows.length])).toEqual([
      ["This week", 2],
      ["This month", 2],
      ["Earlier", 1],
    ]);
  });

  it("leaves out empty headings and puts a feature with no activity under Earlier", () => {
    const sections = dateSections([{ last_activity_at: null }], now);
    expect(sections.map((section) => section.title)).toEqual(["Earlier"]);
  });
});

describe("featureSearch", () => {
  it("keeps the view and filters, and leaves both pages' tabs and an open decision", () => {
    const from = new URLSearchParams(
      "page=features&view=older&person=a%40b.c&tab=all&open=d1&feature=F0&feature_tab=code",
    );
    expect(featureSearch("F1", from).toString()).toBe(
      "page=features&view=older&person=a%40b.c&feature=F1",
    );
  });

  it("opens the Changes page from anywhere", () => {
    expect(featureSearch("F1").toString()).toBe("page=features&feature=F1");
  });
});

describe("the area tree", () => {
  const area = (id: string, features: string[], secondary: string[] = []) => ({
    id,
    name: id,
    description: "",
    paths: [],
    state: "active",
    pinned: [],
    features: features.map((each, rank) => ({ id: each, title: each, share: 1 - rank / 10 })),
    secondary: secondary.map((each) => ({ id: each, title: each, share: 0.3 })),
  });
  const view: AreasView = {
    repository: "acme/demo",
    areas: [area("Inbox", ["F2", "F1"]), area("Reviews", ["F3"], ["F1"])],
    retired: [],
    unmapped: { weight: 0, share: 0, features: [], folders: [] },
  };
  it("names a feature's primary and secondary areas", () => {
    const { primary, secondary } = areasOf(view, "F1");
    expect(primary?.id).toBe("Inbox");
    expect(secondary.map((each) => [each.area.id, each.share])).toEqual([["Reviews", 0.3]]);
    expect(areasOf(view, "F4").primary).toBeNull();
  });

  it("opens on All, as the tree, by share, once there are areas", () => {
    const none = new URLSearchParams("");
    expect(directoryOf(none, false)).toEqual({
      view: "in_progress",
      sort: "recent",
      layout: "list",
    });
    expect(directoryOf(none, true)).toEqual({ view: "all", sort: "share", layout: "areas" });
    // By share is the tree's alone; the list reads the default order.
    expect(directoryOf(new URLSearchParams("layout=list&sort=share"), true).sort).toBe("recent");
    // The tree reads by share itself.
    expect(directoryQuery("", none, true)).toBe("sort=share");
    expect(directoryQuery("", none, false)).toBe("view=in_progress");
  });
});

describe("the area tree over several repositories", () => {
  const group = (repository: string, area_id: string, features: string[], parent_id = "") =>
    ({
      repository,
      ...(area_id ? { area_id } : {}),
      ...(parent_id ? { parent_id } : {}),
      count: features.length,
      total: features.length,
      features: features.map((id) => ({ id })),
    }) as AreaTreeGroup;

  it("puts each repository's areas, or its features without any, under its heading", () => {
    const nodes = repositoryNodes(
      ["acme/shop", "acme/site"],
      [
        group("acme/site", "", ["F4"]),
        group("acme/shop", "cart", ["F1"]),
        group("acme/shop", "pay", ["F2"], "cart"),
        group("acme/shop", "", ["F3"]),
      ],
      (repository) => repository === "acme/shop",
    );
    expect(nodes.map(({ group }) => [group.repository, group.total, group.count])).toEqual([
      ["acme/shop", 3, 0],
      ["acme/site", 1, 1],
    ]);
    expect(
      treeRowIds(
        nodes,
        () => false,
        (key) => `h:${key}`,
      ),
    ).toEqual([
      "h:repository:acme/shop",
      "h:cart",
      "F1",
      "h:pay",
      "F2",
      "h:none:acme/shop",
      "F3",
      "h:repository:acme/site",
      "F4",
    ]);
  });

  const viewed = (repository: string, branch = ""): AreasView => ({
    repository,
    branch,
    areas: [],
    retired: [],
    unmapped: { weight: 0, share: 0, features: [], folders: [] },
  });

  const shown = ["acme/shop", "acme/tools"];

  it("keeps each repository's branch in the address", () => {
    const views = [viewed("acme/shop"), viewed("acme/tools")];
    const one = withBranch(new URLSearchParams("q=x"), shown, views, "acme/shop", "ada/fix");
    expect(one.getAll("branch")).toEqual(["acme/shop:ada/fix"]);
    expect(branchIn(one, "acme/shop")).toBe("ada/fix");
    expect(branchIn(one, "acme/tools")).toBe("");
    const both = withBranch(one, shown, views, "acme/tools", "try");
    expect(both.getAll("branch")).toEqual(["acme/shop:ada/fix", "acme/tools:try"]);
    expect(withBranch(both, shown, views, "acme/shop", "").getAll("branch")).toEqual([
      "acme/tools:try",
    ]);
  });

  it("names a lone repository's branch alone, which stays the others' own after a pick", () => {
    const lone = withBranch(
      new URLSearchParams(),
      ["acme/shop"],
      [viewed("acme/shop")],
      "acme/shop",
      "fix",
    );
    expect(lone.toString()).toBe("branch=fix");
    expect(branchIn(lone, "acme/shop")).toBe("fix");
    const views = [viewed("acme/shop", "fix"), viewed("acme/tools")];
    expect(withBranch(lone, shown, views, "acme/tools", "try").getAll("branch")).toEqual([
      "acme/shop:fix",
      "acme/tools:try",
    ]);
  });

  it("keeps the branches of repositories that are not shown or could not be read", () => {
    const address = new URLSearchParams("branch=acme/tools:try");
    const shop = [viewed("acme/shop")];
    const both = ["acme/tools:try", "acme/shop:fix"];
    // Narrowed to one, and with the other's areas unread.
    expect(withBranch(address, ["acme/shop"], shop, "acme/shop", "fix").getAll("branch")).toEqual(
      both,
    );
    expect(withBranch(address, shown, shop, "acme/shop", "fix").getAll("branch")).toEqual(both);
    // A plain one stays the unread one's, whose branches are not known.
    const plain = new URLSearchParams("branch=try");
    expect(withBranch(plain, shown, shop, "acme/shop", "fix").getAll("branch")).toEqual(both);
  });
});

describe("the nested area tree", () => {
  const group = (
    area_id: string | undefined,
    parent_id?: string,
    features: string[] = [],
  ): AreaTreeGroup =>
    ({
      repository: "acme/demo",
      ...(area_id ? { area_id } : {}),
      ...(parent_id ? { parent_id } : {}),
      count: features.length,
      features: features.map((id) => ({ id })),
    }) as AreaTreeGroup;
  // Read in pre-order: Billing > Invoices > PDF, then Search, then none.
  const groups = [
    group("billing", undefined, ["F1"]),
    group("invoices", "billing", ["F2", "F3"]),
    group("pdf", "invoices", ["F4"]),
    group("search", undefined, ["F5"]),
    group(undefined, undefined, ["F6"]),
  ];
  const shape = (nodes: ReturnType<typeof nestGroups>): unknown[] =>
    nodes.map((node) => [node.group.area_id ?? "none", ...shape(node.children)]);

  it("nests each group under its parent's, in the order read", () => {
    expect(shape(nestGroups(groups))).toEqual([
      ["billing", ["invoices", ["pdf"]]],
      ["search"],
      ["none"],
    ]);
  });

  it("puts a group whose parent is not shown, and a flat map's, at the top", () => {
    expect(shape(nestGroups([group("pdf", "invoices"), group("search")]))).toEqual([
      ["pdf"],
      ["search"],
    ]);
  });

  it("walks the headings and the open groups' rows, skipping those inside folded ones", () => {
    const heading = (key: string) => `h:${key}`;
    const tree = nestGroups(groups);
    const folded = new Set(["invoices", "search", "none:acme/demo"]);
    expect(treeRowIds(tree, (key) => folded.has(key), heading)).toEqual([
      "h:billing",
      "F1",
      "h:invoices",
      "h:search",
      "h:none:acme/demo",
    ]);
    expect(treeRowIds(tree, () => false, heading)).toEqual([
      "h:billing",
      "F1",
      "h:invoices",
      "F2",
      "F3",
      "h:pdf",
      "F4",
      "h:search",
      "F5",
      "h:none:acme/demo",
      "F6",
    ]);
    expect(treeRowIds(tree, () => true, heading)).toEqual([
      "h:billing",
      "h:search",
      "h:none:acme/demo",
    ]);
  });

  const area = (id: string, parent_id?: string) => ({
    id,
    name: id,
    description: "",
    paths: [],
    state: "active",
    pinned: [],
    ...(parent_id ? { parent_id } : {}),
  });
  const areas = [
    area("billing"),
    area("invoices", "billing"),
    area("pdf", "invoices"),
    area("search"),
  ];

  it("names an area's ancestors from the top down", () => {
    expect(ancestorsOf(areas, "pdf").map((each) => each.id)).toEqual(["billing", "invoices"]);
    expect(ancestorsOf(areas, "search")).toEqual([]);
    // A loop of parents ends.
    expect(ancestorsOf([area("a", "b"), area("b", "a")], "a").map((each) => each.id)).toEqual([
      "b",
    ]);
  });

  it("knows the areas inside one, which it cannot move into", () => {
    expect([...withinOf(areas, "billing")].sort()).toEqual(["billing", "invoices", "pdf"]);
    expect([...withinOf(areas, "pdf")]).toEqual(["pdf"]);
  });
});

describe("Map history", () => {
  const change = (id: string, at: string, kind: string, actor: AreaChange["actor"], detail = {}) =>
    ({ id, at, kind, actor, reason: id, detail }) as AreaChange;

  it("joins the features that followed an edit to its entry", () => {
    const followed = change("c3", "2026-12-07T12:00:01Z", "features_followed", "code", {
      features: [{ feature: "F1", title: "One", from: "a", to: "b" }],
    });
    const edit = change("c2", "2026-12-07T12:00:00Z", "paths", "person");
    const later = change("c4", "2026-12-07T13:00:00Z", "features_followed", "code", {
      features: [{ feature: "F2" }],
    });
    const rebuild = change("c1", "2026-12-07T11:00:00Z", "rebuild", "code");
    const entries = mapEntries([later, followed, edit, rebuild]);
    expect(entries.map((each) => [each.change.id, each.followed.map((f) => f.feature)])).toEqual([
      ["c4", ["F2"]],
      ["c2", ["F1"]],
      ["c1", []],
    ]);
    // A model pass's records stay apart from what followed it.
    const model = change("c2", "2026-12-07T12:00:00Z", "create", "model");
    expect(mapEntries([followed, model]).map((each) => each.change.id)).toEqual(["c3", "c2"]);
  });

  it("lists the paths a record moved", () => {
    const at = "2026-12-07T12:00:00Z";
    expect(
      changePaths(change("c", at, "paths", "person", { added: ["app/a"], removed: ["app/b"] })),
    ).toBe("Added app/a · Removed app/b");
    expect(changePaths(change("c", at, "create", "person", { paths: ["app/a", "app/c"] }))).toBe(
      "Paths app/a, app/c",
    );
    expect(changePaths(change("c", at, "retire", "person", { paths: ["app/a"] }))).toBe("");
  });

  it("says what an edit took from other areas", () => {
    expect(
      editNotice("Saved.", {
        taken: [
          { path: "app/a", from: "Search" },
          { path: "app/b", from: "Search" },
          { path: "app/c", from: "Sync" },
        ],
        unknown_paths: ["nowhere"],
      }),
    ).toBe(
      "Saved. Took app/a, app/b from Search. Took app/c from Sync. Not in the repository: nowhere.",
    );
    expect(editNotice("Saved.", null)).toBe("Saved.");
  });
});
