import { describe, expect, it } from "vitest";
import {
  allowedResponses,
  areaTargets,
  changeFeature,
  favouredFeature,
  pickerExclude,
  responseLine,
  responseTarget,
  unsureReason,
} from "./change-responses";
import { carriedGroups } from "./carried-over";
import type { Area, AreaChange } from "./feature-areas";

const change = (
  kind: string,
  actor: AreaChange["actor"] = "model",
  more: Partial<AreaChange> = {},
) =>
  ({
    id: `c-${kind}`,
    at: "2026-12-15T10:00:00Z",
    kind,
    actor,
    reason: "",
    detail: {},
    ...more,
  }) as AreaChange;

describe("allowedResponses", () => {
  it("offers the model's changes what the server takes for their kind", () => {
    const of = (kind: string) => allowedResponses(change(kind));
    for (const kind of ["feature_started", "pull_placed", "pull_moved", "create", "paths"])
      expect(of(kind)).toEqual(["keep", "move", "undo", "wrong"]);
    expect(of("feature_merged")).toEqual(["keep", "undo", "wrong"]);
    expect(of("feature_split")).toEqual(["keep", "undo"]);
    expect(of("split")).toEqual(["keep", "move", "undo"]);
  });

  it("offers people's and the code's changes Keep only", () => {
    expect(allowedResponses(change("create", "person"))).toEqual(["keep"]);
    expect(allowedResponses(change("feature_renamed", "person"))).toEqual(["keep"]);
    expect(allowedResponses(change("carried_over", "code"))).toEqual(["keep"]);
    for (const kind of ["nest", "retire", "restore", "merge", "split"])
      expect(allowedResponses(change(kind, "person"))).toEqual(["keep"]);
  });

  it("offers Undo of an area set for a feature, and Move of one the code moved", () => {
    const after = (kind: string, actor: AreaChange["actor"], response: string) =>
      allowedResponses(change(kind, actor, { responses: [change(response, "person")] }));
    expect(allowedResponses(change("feature_area_set", "person"))).toEqual(["keep", "undo"]);
    expect(after("feature_area_set", "person", "kept")).toEqual(["undo"]);
    expect(after("feature_area_set", "person", "undone")).toEqual([]);
    expect(allowedResponses(change("feature_moved", "code"))).toEqual(["keep", "move"]);
    expect(after("feature_moved", "code", "kept")).toEqual(["move"]);
    expect(after("feature_moved", "code", "moved")).toEqual(["move"]);
  });

  it("offers an area made from a history build what one the model made takes", () => {
    expect(allowedResponses(change("create", "code"))).toEqual(["keep", "move", "undo", "wrong"]);
    const moved = change("create", "code", { responses: [change("wrong", "person")] });
    expect(allowedResponses(moved)).toEqual([]);
  });

  it("offers nothing on a response, nor once a response moved or undid the change", () => {
    expect(allowedResponses(change("kept", "person", { responds_to: "c1" }))).toEqual([]);
    expect(allowedResponses(change("wrong", "person"))).toEqual([]);
    const undone = change("pull_moved", "model", { responses: [change("undone", "person")] });
    expect(allowedResponses(undone)).toEqual([]);
  });

  it("keeps Move for a pull request or paths a response put elsewhere, to correct it", () => {
    const after = (kind: string, response: string) =>
      allowedResponses(change(kind, "model", { responses: [change(response, "person")] }));
    expect(after("pull_moved", "moved")).toEqual(["move"]);
    expect(after("feature_started", "wrong")).toEqual(["move"]);
    expect(after("paths", "moved")).toEqual(["move"]);
    expect(after("split", "moved")).toEqual(["move"]);
    expect(after("create", "moved")).toEqual([]);
    expect(after("feature_merged", "wrong")).toEqual([]);
  });

  it("leaves Keep out once the change was kept", () => {
    const kept = change("pull_moved", "model", { responses: [change("kept", "person")] });
    expect(allowedResponses(kept)).toEqual(["move", "undo", "wrong"]);
    const after = (kind: string, actor: AreaChange["actor"] = "model") =>
      allowedResponses(change(kind, actor, { responses: [change("kept", "person")] }));
    // Keep pins a created area, which Undo then refuses.
    expect(after("create")).toEqual(["move", "wrong"]);
    expect(after("create", "code")).toEqual(["move", "wrong"]);
    expect(after("paths")).toEqual(["move", "undo", "wrong"]);
    expect(after("split")).toEqual(["move", "undo"]);
    expect(
      allowedResponses(change("rebuild", "code", { responses: [change("kept", "person")] })),
    ).toEqual([]);
  });
});

describe("responseTarget", () => {
  it("picks a feature for a pull request, an area for an area, nothing for a merge", () => {
    expect(responseTarget(change("pull_moved"))).toBe("feature");
    expect(responseTarget(change("feature_started"))).toBe("feature");
    expect(responseTarget(change("create"))).toBe("area");
    expect(responseTarget(change("split"))).toBe("area");
    expect(responseTarget(change("feature_moved", "code"))).toBe("area");
    expect(responseTarget(change("feature_merged"))).toBeNull();
  });
});

describe("areaTargets", () => {
  const areas = ["a", "b", "c"].map(
    (id) => ({ id, name: id, description: "", paths: [], state: "active", pinned: [] }) as Area,
  );
  const ids = (of: AreaChange) => areaTargets(of, areas).areas.map((each) => each.id);

  it("leaves the area changed out of an area's Move", () => {
    const created = change("create", "model", { area_id: "a" });
    expect(ids(created)).toEqual(["b", "c"]);
    expect(areaTargets(created, areas).first).toBe("b");
  });

  it("offers every area for a feature the code moved, the one it left first", () => {
    const moved = (from: string) =>
      change("feature_moved", "code", { area_id: "c", detail: { feature: "f", from, to: "c" } });
    expect(ids(moved("b"))).toEqual(["a", "b", "c"]);
    expect(areaTargets(moved("b"), areas).first).toBe("b");
    expect(areaTargets(moved("gone"), areas).first).toBe("a");
    expect(areaTargets(moved(""), []).first).toBe("");
  });
});

describe("carriedGroups", () => {
  it("says nothing for a record without detail, and words what is missing", () => {
    expect(carriedGroups(change("carried_over", "code", { detail: null }), new Map())).toEqual([]);
    const detail = {
      features: [{ feature: "f", title: "", area_override: "gone" }],
      rejections: [{ kind: "area", item: "app/a\napp/b", rejected: "x" }],
      not_carried: [{ what: "rejection", feature: "g", item: "feature:h", reason: "why" }],
    };
    const groups = carriedGroups(
      change("carried_over", "code", { detail }),
      new Map([["x", "Search"]]),
    );
    const text = groups.map(({ label, lines }) => [
      label,
      ...lines.map((each) => `${each.before ?? ""}${each.title ?? ""}${each.after ?? ""}`),
    ]);
    expect(text).toEqual([
      ["Kept on changes", "Untitled change · area an area no longer on the map"],
      ["Kept out of where it does not belong", "app/a, app/b not in Search"],
      ["Not carried over", "Another change kept out of a change that is gone: why"],
    ]);
  });

  it("lists a feature several entries name once, with what each kept", () => {
    const features = [
      { from: "a", feature: "f", title: "Search", pull_requests: [34], fields: ["title"] },
      { from: "b", feature: "g", title: "Billing", pull_requests: [7], created: true },
      { from: "c", feature: "f", title: "Search", pull_requests: [12, 40] },
      { from: "old", feature: "g", title: "Billing", fields: ["description"], area_override: "x" },
    ];
    const [group] = carriedGroups(
      change("carried_over", "code", { detail: { features } }),
      new Map([["x", "Payments"]]),
    );
    expect(group?.lines).toEqual([
      { id: "f", title: "Search", after: " · title · #12, #34, #40" },
      { id: "g", title: "Billing", after: " · description · area Payments · #7 · made again" },
    ]);
  });
});

describe("changeFeature", () => {
  it("opens the feature an entry names, a merge's survivor", () => {
    expect(changeFeature(change("pull_moved", "model", { detail: { feature: "f1" } }))).toBe("f1");
    expect(
      changeFeature(
        change("feature_merged", "model", { detail: { survivor: "f2", duplicate: "f3" } }),
      ),
    ).toBe("f2");
    expect(changeFeature(change("create", "model", { detail: { paths: ["app"] } }))).toBeNull();
    expect(changeFeature(change("pull_placed", "model", { detail: null }))).toBeNull();
    // An area made from a history build's scope names the scope's feature.
    expect(changeFeature(change("create", "code", { detail: { feature: "f1" } }))).toBeNull();
  });
});

describe("responseLine", () => {
  it("says what the response did, who and when", () => {
    const at = new Date(Date.now() - 2 * 3_600_000).toISOString();
    const line = responseLine(
      change("kept", "person", { login: "paul", reason: "Kept #12 in Search", at }),
    );
    expect(line).toMatch(/^Kept #12 in Search by paul · /);
    expect(responseLine(change("wrong", "person", { at }))).toMatch(/^Marked wrong by a person · /);
  });
});

describe("pickerExclude", () => {
  it("leaves out the pull request's current feature only", () => {
    const placed = change("pull_moved", "model", {
      detail: { feature: "f2", from: "f1", to: "f2" },
    });
    expect(pickerExclude(placed)).toEqual(["f2", "f2"]);
    const corrected = change("pull_moved", "model", {
      detail: { feature: "f2", from: "f1", to: "f2" },
      responses: [change("moved", "person", { detail: { to: "f3" } })],
    });
    expect(pickerExclude(corrected)).toEqual(["f3"]);
    const retried = change("pull_moved", "model", {
      detail: { feature: "f2", to: "f2" },
      responses: [change("wrong", "person", { detail: { to: "" } })],
    });
    expect(pickerExclude(retried)).toEqual([]);
  });
});

describe("an unsure placement", () => {
  const detail = {
    to: "F1",
    feature: "F1",
    unsure_reason: "Placed in One, but most of its code is in Two",
    favoured: "F2",
  };
  const placed = (more: Partial<AreaChange> = {}) =>
    change("pull_placed", "model", { unsure: true, detail, ...more });

  it("says why until a person answers it", () => {
    expect(unsureReason(placed())).toBe(detail.unsure_reason);
    for (const kind of ["kept", "moved", "wrong", "undone"])
      expect(unsureReason(placed({ responses: [change(kind, "person")] }))).toBe("");
    expect(unsureReason(placed({ unsure: undefined }))).toBe("");
    expect(unsureReason(placed({ detail: {} }))).toBe("");
    expect(unsureReason(placed({ detail: null }))).toBe("");
  });

  it("favours the checks' feature, unless there is none or it is in it now", () => {
    expect(favouredFeature(placed())).toBe("F2");
    expect(favouredFeature(placed({ detail: { to: "F1" } }))).toBe("");
    expect(favouredFeature(placed({ detail: null }))).toBe("");
    const moved = change("moved", "person", { detail: { to: "F2" } });
    expect(favouredFeature(placed({ responses: [moved] }))).toBe("");
  });
});
