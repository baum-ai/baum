import { mockStateFetch } from "./ui-state-test-helper";
import { forgetUIState } from "./ui-state";
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type {
  DecisionDetail,
  DecisionSummary,
  FeatureDetail,
  FeatureSummary,
} from "@baum/viewer/decision-log";
import {
  UrlStateProvider,
  ViewerLinkProvider,
  type ViewerLinkProps,
} from "@baum/viewer/navigation";
import { jobReasonText, type Job } from "./api";
import { decisionSections } from "@baum/viewer/decision-log";
import { pullRequestHref, TimelinePage, usePages } from "./timeline";
import { forgetLastRows } from "./shortcuts";
import { PageRefreshProvider, usePageRefresh } from "./shell";

const Link = (props: ViewerLinkProps) => <a {...props} />;
const me = { email: "me@example.com", name: null, login: null, avatar_url: null };

const decision: DecisionSummary = {
  id: "d1",
  session_id: "claude-code:s1",
  turn: 2,
  decided_at: "2026-10-20T10:00:00Z",
  who: "human",
  person: me,
  vendor: "claude_code",
  category: "architecture",
  summary: "Keep the timeline local",
  superseded: false,
  file_count: 1,
};
const feature: FeatureSummary = {
  id: "F1",
  title: "Local timeline",
  description: "Shows features on this computer.",
  status: "in_progress",
  first_activity_at: "2026-10-19T10:00:00Z",
  last_activity_at: "2026-10-20T10:00:00Z",
  summary_pending: false,
  people: [me],
  pull_request_count: 1,
  session_count: 1,
  decision_count: 1,
  key_decisions: [
    {
      id: "d1",
      session_id: "claude-code:s1",
      turn: 2,
      who: "human",
      category: "architecture",
      summary: decision.summary,
    },
  ],
};
const featureDetail: FeatureDetail = {
  feature: { ...feature, digest: "The digest." },
  pull_requests: [
    {
      number: 7,
      title: "Add the timeline page",
      state: "open",
      draft: false,
      merged: false,
      review_state: "current",
      summary: "Adds the page.",
      decisions: [decision],
    },
  ],
  sessions: [],
};
const decisionDetail: DecisionDetail = {
  session: {
    id: "claude-code:s1",
    person: me,
    vendor: "claude_code",
    branch: "timeline",
    started_at: null,
    ended_at: null,
  },
  decisions: [
    {
      id: "d1",
      turn: 2,
      turns: [2],
      decided_at: decision.decided_at,
      who: "human",
      category: "architecture",
      summary: decision.summary,
      rejected_alternative: "A hosted-only page",
      superseded: false,
      files: ["oss/app/src/timeline.tsx"],
    },
  ],
  turns: [],
  prompts_withheld: true,
  pull_requests: [],
};

/** The facets of a list whose features are all in progress. */
const facets = (count: number) => ({
  views: {
    all: count,
    in_progress: count,
    changed_week: 0,
    shipped_recent: 0,
    older: 0,
    abandoned: 0,
  },
  people: [{ ...me, name: "Ada", login: "ada", feature_count: count }],
});
/** A repository with no features yet. */
function noFeatures() {
  answers["api/timeline/features"] = { features: [], next_cursor: null };
  answers["api/timeline/facets"] = facets(0);
}
const LIST = "/s/test-ns/api/timeline/features?view=in_progress&limit=30";
const rowIds = () =>
  [...node.querySelectorAll<HTMLElement>(".features-main [data-row-id]")].map(
    (row) => row.dataset.rowId,
  );
const rowLink = (text: string) =>
  [...node.querySelectorAll<HTMLAnchorElement>("a[data-row-link]")].find((a) =>
    a.textContent?.includes(text),
  )!;
const featureTab = (text: string) =>
  [...node.querySelectorAll<HTMLElement>('.feature-page [role="tab"]')].find(
    (each) => each.textContent === text,
  )!;
const shownTab = () =>
  node.querySelector('.feature-page [role="tab"][aria-selected="true"]')?.textContent;
const decisionRow = (id: string) =>
  node.querySelector<HTMLElement>(`[data-key-decision="${id}"] [data-row-link]`)!;
const press = (key: string, target: EventTarget = document.activeElement ?? window) =>
  act(async () => {
    target.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  });
/** The directory's left column, and what it lists, without the counts. */
const column = () => node.querySelector<HTMLElement>('nav[aria-label="Views and people"]')!;
const listedIn = () =>
  [...column().querySelectorAll("[data-item] .settings-nav-label")].map((each) => each.textContent);
/** Opens "Add view" or "Add person" and returns what it offers. */
async function offered(label: string) {
  const add = [...column().querySelectorAll("summary")].find((each) => each.textContent === label)!;
  await act(async () => add.click());
  return [...column().querySelectorAll('[role="option"]')].map((each) => each.textContent);
}
async function addTo(label: string, option: string) {
  await offered(label);
  const row = [...column().querySelectorAll<HTMLElement>('[role="option"]')].find((each) =>
    each.textContent?.startsWith(option),
  )!;
  await act(async () => row.click());
  await act(async () => {});
}
async function removeFrom(label: string) {
  const more = column().querySelector<HTMLElement>(`[aria-label="Actions for ${label}"]`)!;
  await act(async () => more.click());
  await act(async () => node.querySelector<HTMLElement>('nav [role="menuitem"]')!.click());
  await act(async () => {});
}
async function pick(label: string, value: string) {
  const select = node.querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!;
  await act(async () => {
    select.value = value;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await act(async () => {});
}

let root: Root, node: HTMLDivElement;
let answers: Record<string, unknown>;
const requests: string[] = [];
const bodies: unknown[] = [];
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  // The page brings an opened row into view, which jsdom does not draw.
  Element.prototype.scrollIntoView ??= () => {};
  history.replaceState(null, "", "/s/test-ns/?page=timeline");
  localStorage.clear();
  requests.length = 0;
  clones = { "acme/demo": "clone-1" };
  answers = {
    "api/timeline/repositories": { repositories: [{ repository: "acme/demo" }] },
    "api/timeline/features": { features: [feature], next_cursor: null, order: "newest" },
    "api/timeline/facets": facets(1),
    // The user, whom the Features column lists by default.
    "api/timeline/people": { people: [{ ...me, name: "Ada", login: "ada", decision_count: 1 }] },
    "api/timeline/features/F1": featureDetail,
    "api/timeline/features/F0": featureDetail,
    "api/timeline/decisions": {
      decisions: [decision],
      next_cursor: null,
      order: "newest",
      coverage: { extracted: 3, pending: 1, skipped: 1, skipped_by_reason: { too_large: 1 } },
    },
    "api/timeline/decisions/d1": decisionDetail,
    "api/timeline/areas": {
      repository: "acme/demo",
      areas: [],
      retired: [],
      unmapped: { weight: 0, share: 0, features: [], folders: [] },
    },
  };
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
  vi.stubGlobal(
    "fetch",
    mockStateFetch(async (path: string, init?: RequestInit) => {
      requests.push(path);
      if (init?.body) bodies.push(JSON.parse(String(init.body)));
      const key = path.replace("/s/test-ns/", "").split("?")[0]!;
      const answer = answers[key];
      if (typeof answer === "function")
        return (answer as (init?: RequestInit) => Promise<Response>)(init);
      return key in answers ? Response.json(answer) : new Response("missing", { status: 404 });
    }),
  );
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
  vi.unstubAllGlobals();
});

let clones: Record<string, string> = {};
let current = new URLSearchParams();
let jobsChanged = 0;
function Harness({
  initial,
  revision = 0,
  jobs = [],
}: {
  initial: string;
  revision?: number;
  jobs?: Job[];
}) {
  const [search, setSearch] = useState(() => new URLSearchParams(initial));
  current = search;
  return (
    <ViewerLinkProvider link={Link}>
      <UrlStateProvider
        value={{ search, update: (patch) => setSearch((s) => patch(new URLSearchParams(s))) }}
      >
        <TimelinePage
          revision={revision}
          jobs={jobs}
          cloneOf={(repository) => clones[repository] ?? null}
          jobsChanged={() => jobsChanged++}
        />
      </UrlStateProvider>
    </ViewerLinkProvider>
  );
}

/** Writes the Timeline's filter into the query box in the filter menu and
 *  applies it, as Enter does. */
async function filterTo(text: string) {
  if (!node.querySelector(".filter-menu-panel")) {
    const menu = [...node.querySelectorAll<HTMLDetailsElement>("details.filter-menu")].find(
      (each) => !each.closest("nav"),
    )!;
    await act(async () => {
      menu.open = true;
      menu.dispatchEvent(new Event("toggle"));
    });
  }
  // An empty filter shows its query box once "Write a query…" asks for it.
  const write = node.querySelector<HTMLElement>(".filter-menu-write");
  if (!node.querySelector(".filter-menu-query textarea") && write)
    await act(async () => write.click());
  const box = node.querySelector<HTMLTextAreaElement>(".filter-menu-query textarea")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box, text);
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {
    box.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }),
    );
  });
  await act(async () => {});
}

async function show(initial = "page=timeline") {
  await act(async () => root.render(<Harness initial={initial} />));
  await act(async () => {});
  await act(async () => {});
}

it("moves through the features with the list keys and opens one", async () => {
  answers["api/timeline/features/F0"] = {
    ...featureDetail,
    feature: { ...featureDetail.feature, id: "F0" },
  };
  answers["api/timeline/features"] = {
    features: [feature, { ...feature, id: "F0", title: "Earlier work" }],
    next_cursor: null,
  };
  await show();
  const key = (k: string) =>
    act(async () => {
      (document.activeElement ?? window).dispatchEvent(
        new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true }),
      );
    });
  const focusedFeature = () =>
    document.activeElement?.closest<HTMLElement>("[data-row-id]")?.dataset.rowId;
  await key("j");
  expect(focusedFeature()).toBe("F1");
  await key("j");
  expect(focusedFeature()).toBe("F0");
  await key("k");
  expect(focusedFeature()).toBe("F1");
  await key("G");
  expect(focusedFeature()).toBe("F0");
  await key("g");
  expect(focusedFeature()).toBe("F1");
  expect(node.querySelector("[data-focused]")?.getAttribute("data-row-id")).toBe("F1");
  await key("o");
  await act(async () => {});
  expect(current.get("feature")).toBe("F1");
  // Its page has the keys; Escape goes back to the list, on its row.
  await key("j");
  expect(current.get("feature")).toBe("F1");
  await key("Escape");
  await act(async () => {});
  expect(current.has("feature")).toBe(false);
  // The focus is back on its row.
  expect(focusedFeature()).toBe("F1");
  await key("j");
  expect(focusedFeature()).toBe("F0");
  forgetLastRows();
});

it("goes on from a feature the pointer opened", async () => {
  answers["api/timeline/features/F0"] = {
    ...featureDetail,
    feature: { ...featureDetail.feature, id: "F0" },
  };
  answers["api/timeline/features"] = {
    features: [feature, { ...feature, id: "F0", title: "Earlier work" }],
    next_cursor: null,
  };
  await show();
  const earlier = rowLink("Earlier work");
  await act(async () => {
    earlier.focus();
    earlier.click();
  });
  expect(current.get("feature")).toBe("F0");
  const key = (k: string) =>
    act(async () => {
      (document.activeElement ?? window).dispatchEvent(
        new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true }),
      );
    });
  await key("Escape");
  await act(async () => {});
  await key("k");
  expect(document.activeElement?.closest<HTMLElement>("[data-row-id]")?.dataset.rowId).toBe("F1");
  forgetLastRows();
});

it("lists a repository's features and opens one", async () => {
  await show();
  expect(requests).toContain(LIST);
  expect(requests).toContain("/s/test-ns/api/timeline/facets?view=in_progress");
  expect(node.textContent).toContain("Local timeline");
  expect(node.textContent).toContain("Showing 1 of 1");
  // The bar names the repository and how many features it has.
  expect(node.querySelector(".local-page-bar")?.textContent).toContain("acme/demo · 1 change");
  // Sorted by recent activity, the list is under date headings.
  expect(node.querySelector('section[aria-label="Earlier"]')).not.toBeNull();
  await act(async () => rowLink("Local timeline").click());
  await act(async () => {});
  expect(current.get("feature")).toBe("F1");
  expect(requests).toContain("/s/test-ns/api/timeline/features/F1");
  await act(async () => featureTab("Pull requests").click());
  // The pull request's title is the link; the header around it is a control
  // of its own, which shows its decisions.
  const group = node.querySelector<HTMLElement>("[data-feature-group]")!;
  const pull = group.querySelector("a")!;
  expect(pull.textContent).toBe("#7 Add the timeline page");
  expect(pull.getAttribute("href")).toBe(pullRequestHref("acme/demo", 7));
  expect(group.textContent).not.toContain("Open pull request");
  const disclosure = group.querySelector<HTMLElement>("button[aria-expanded]")!;
  expect(disclosure.contains(pull)).toBe(false);
  expect(
    document.getElementById(disclosure.getAttribute("aria-labelledby")!)?.textContent,
  ).toContain("Add the timeline page");
  await act(async () => disclosure.click());
  expect(disclosure.getAttribute("aria-expanded")).toBe("true");
  expect(group.textContent).toContain(decision.summary);
});

it("shows the features as cards, with their key decisions and counts", async () => {
  answers["api/timeline/features"] = {
    features: [
      {
        ...feature,
        key_count: 3,
        other_count: 5,
        top_key_decision: { ...decision, id: "d9", summary: "Read the log on this computer" },
      },
    ],
    next_cursor: null,
  };
  await show("page=features&layout=cards");
  const card = node.querySelector<HTMLElement>('.features-cards [data-row-id="F1"]')!;
  expect(card.textContent).toContain("Shows features on this computer.");
  expect(card.textContent).toContain("Read the log on this computer");
  expect(card.textContent).toContain(decision.summary);
  expect(card.textContent).toContain("3 key · 5 other");
  const list = [...node.querySelectorAll("button")].find((b) => b.textContent === "List")!;
  await act(async () => list.click());
  expect(current.get("layout")).toBeNull();
  expect(node.querySelector('[data-row-id="F1"]')?.textContent).toContain("3 key");
});

it("marks the key decisions in the list of every decision, not in the key ones", async () => {
  answers["api/timeline/decisions"] = {
    decisions: [
      { ...decision, key: true },
      { ...decision, id: "d2", summary: "A routine one" },
    ],
    next_cursor: null,
    order: "newest",
  };
  await show("page=timeline&tab=all&importance=all");
  const marks = [...node.querySelectorAll('[title="Key decision"]')];
  expect(marks).toHaveLength(1);
  expect(marks[0]!.closest("li")?.textContent).toContain("Keep the timeline local");
});

it("shows all decisions with what capture covered and a decision without its prompts", async () => {
  await show("page=timeline&tab=all&open=d1");
  expect(requests).toContain("/s/test-ns/api/timeline/decisions?importance=key");
  expect(node.textContent).toContain("3 sessions read · 1 skipped (Too large: 1) · 1 being read");
  expect(node.textContent).toContain("Keep the timeline local");
  expect(node.textContent).toContain("A hosted-only page");
  expect(node.textContent).toContain("The session's transcript is no longer on this computer.");
  // A file narrows the list to the decisions citing it.
  await filterTo("file=oss/app/src/timeline.tsx");
  expect(requests.at(-1)).toBe(
    "/s/test-ns/api/timeline/decisions?file=oss%2Fapp%2Fsrc%2Ftimeline.tsx&importance=key",
  );
  // All decisions offers the filters that pick decisions.
  expect(node.querySelector(".filter-menu-rows")?.textContent).toContain("Decided by");
});

it("shows the prompts a decision cites", async () => {
  answers["api/timeline/decisions/d1"] = {
    ...decisionDetail,
    prompts_withheld: false,
    turns: [
      { ordinal: 2, triggered_at: "2026-10-20T09:58:00Z", text: "Keep it on this computer." },
    ],
  };
  await show("page=timeline&tab=all&open=d1");
  expect(node.textContent).toContain("Keep it on this computer.");
  expect(node.textContent).not.toContain("no longer on this computer");
});

it("opens a decision's session from the Timeline's own route", async () => {
  answers["api/timeline/decisions/d1"] = { ...decisionDetail, prompts_withheld: false };
  answers["api/timeline/sessions/claude-code%3As1/transcript"] = {
    available: false,
    live: false,
    code: "transcript_unavailable",
    message: "The transcript file is not there any more.",
  };
  await show("page=timeline&tab=all&open=d1");
  const open = [...node.querySelectorAll("button")].find(
    (b) => b.textContent === "Open session at turn 2",
  )!;
  await act(async () => open.click());
  await act(async () => {});
  expect(requests).toContain("/s/test-ns/api/timeline/sessions/claude-code%3As1/transcript");
  expect(node.textContent).toContain("The transcript file is not there any more.");
});

it("says how features appear before there are any", async () => {
  noFeatures();
  await show();
  expect(node.textContent).toContain("No changes yet");
  expect(node.textContent).toContain("as baum groups this repository's pull requests");
  const all = [...node.querySelectorAll("button")].find(
    (b) => b.textContent === "Show key decisions",
  )!;
  await act(async () => all.click());
  expect(current.get("tab")).toBe("all");
});

it("says a view is empty and offers every feature", async () => {
  answers["api/timeline/features"] = { features: [], next_cursor: null };
  answers["api/timeline/facets"] = {
    ...facets(0),
    views: { ...facets(0).views, all: 2, older: 2 },
  };
  await show();
  expect(node.textContent).toContain("Nothing in progress");
  const all = [...node.querySelectorAll("button")].find(
    (b) => b.textContent === "Show all changes",
  )!;
  await act(async () => all.click());
  expect(current.get("view")).toBe("all");
});

it("shows every repository at once, or the one picked, each row naming its own", async () => {
  answers["api/timeline/repositories"] = {
    repositories: [{ repository: "acme/demo" }, { repository: "acme/other" }],
  };
  const other = {
    ...feature,
    id: "F2",
    title: "Other work",
    repository: { id: "acme/other", full_name: "acme/other" },
  };
  answers["api/timeline/features"] = {
    features: [{ ...feature, repository: { id: "acme/demo", full_name: "acme/demo" } }, other],
    next_cursor: null,
  };
  await show();
  expect(requests).toContain(LIST);
  expect(requests.some((path) => path.includes("api/timeline/build"))).toBe(false);
  expect(node.querySelector('[data-row-id="F2"]')?.textContent).toContain("acme/other");
  expect(node.querySelector(".local-page-bar")?.textContent).toContain("2 repositories");
  await filterTo("repo=acme/demo");
  expect(current.getAll("repo")).toEqual(["acme/demo"]);
  expect(requests).toContain(
    "/s/test-ns/api/timeline/features?repository=acme%2Fdemo&view=in_progress&limit=30",
  );
  expect(requests).toContain("/s/test-ns/api/timeline/build?repository=acme%2Fdemo");
});

it("keeps the last rows, dimmed, while another person's features read", async () => {
  await show("page=features");
  const row = rowLink("Local timeline");
  answers["api/timeline/features"] = () => new Promise<Response>(() => {});
  // Every render counts, the first after the change included: the rows are
  // never taken down and no loading line ever shows.
  const added: string[] = [];
  const watch = new MutationObserver((records) => {
    for (const record of records)
      for (const each of record.addedNodes) added.push(each.textContent ?? "");
  });
  watch.observe(node, { childList: true, subtree: true, characterData: true });
  const nav = node.querySelector<HTMLElement>('nav[aria-label="Views and people"]')!;
  const ada = [...nav.querySelectorAll("button")].find((b) => b.textContent?.startsWith("Ada"))!;
  await act(async () => ada.click());
  watch.disconnect();
  expect(current.get("person")).toBe("me@example.com");
  expect(row.isConnected).toBe(true);
  expect(added.some((text) => text.includes("Loading changes"))).toBe(false);
  expect(row.closest(".features-stale")).toBeTruthy();
});

it("goes back to the rows it had when a person's read fails and they are unpicked", async () => {
  await show("page=features");
  answers["api/timeline/features"] = () => Promise.resolve(new Response("down", { status: 500 }));
  const nav = node.querySelector<HTMLElement>('nav[aria-label="Views and people"]')!;
  const ada = () =>
    [...nav.querySelectorAll("button")].find((b) => b.textContent?.startsWith("Ada"))!;
  await act(async () => ada().click());
  await act(async () => {});
  expect(node.textContent).toContain("Couldn't load");
  await act(async () => ada().click());
  await act(async () => {});
  expect(current.get("person")).toBeNull();
  expect(node.textContent).not.toContain("Loading changes");
  expect(node.querySelector(".features-stale")).toBeNull();
  expect(rowLink("Local timeline")).toBeTruthy();
});

it("narrows by view, person, search, status and sort, all kept in the address", async () => {
  await show("page=features&person=me%40example.com&file=oss/app");
  const base = new URLSearchParams({ file: "oss/app", person: "me@example.com" });
  expect(requests).toContain(`/s/test-ns/api/timeline/facets?${base}&view=in_progress`);
  expect(requests).toContain(`/s/test-ns/api/timeline/features?${base}&view=in_progress&limit=30`);
  const nav = node.querySelector<HTMLElement>('nav[aria-label="Views and people"]')!;
  const navButton = (label: string) =>
    [...nav.querySelectorAll("button")].find((b) => b.textContent?.startsWith(label))!;
  // The person picked shows as picked; picking them again shows everyone's.
  expect(navButton("Ada").getAttribute("aria-pressed")).toBe("true");
  await act(async () => navButton("Ada").click());
  expect(current.get("person")).toBeNull();
  await addTo("Add view", "Shipped earlier");
  expect(current.get("view")).toBe("older");
  expect(requests.at(-1)).toContain("view=older");
  // The people are counted in the view picked.
  expect(requests).toContain(
    `/s/test-ns/api/timeline/facets?${new URLSearchParams({ file: "oss/app" })}&view=older`,
  );
  // [ and ] move between the views the column lists, and stop at its ends.
  const key = (k: string) =>
    act(async () => {
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true }),
      );
    });
  await key("]");
  expect(current.get("view")).toBe("older");
  await key("[");
  expect(current.get("view")).toBe("changed_week");
  await key("[");
  await key("[");
  await key("[");
  expect(current.get("view")).toBe("all");
  await pick("Sort", "key");
  expect(current.get("sort")).toBe("key");
  expect(requests.some((path) => path.includes("sort=key"))).toBe(true);
  await filterTo("status=shipped");
  expect(current.getAll("status")).toEqual(["shipped"]);
});

/** Four people: Ada, who is the user, and three others. */
const team = [
  { ...me, name: "Ada", login: "ada", feature_count: 1 },
  ...["Grace", "Alan", "Barbara"].map((name, index) => ({
    email: `${name.toLowerCase()}@example.com`,
    name,
    login: `gh-${index}`,
    avatar_url: null,
    feature_count: 5 - index,
  })),
];
function withTeam() {
  answers["api/timeline/facets"] = { ...facets(1), people: team };
  answers["api/timeline/features/people"] = { people: team };
}
/** The app closed and opened again: only what the daemon keeps is left. */
async function restart(initial: string) {
  await act(async () => root.unmount());
  forgetUIState();
  root = createRoot(node);
  await show(initial);
}

it("lists a few views and the user in its column, and adds and removes others for good", async () => {
  withTeam();
  await show("page=features");
  expect(listedIn()).toEqual(["All", "In progress", "Active this week", "Ada"]);
  // The menus offer the rest, with their counts, most features first.
  expect(await offered("Add view")).toEqual([
    "Shipped recently0",
    "Shipped earlier0",
    "Abandoned0",
  ]);
  expect(await offered("Add person")).toEqual(["Grace5", "Alan4", "Barbara3"]);
  // A login finds a person too, and Enter adds the one found.
  const find = column().querySelector<HTMLInputElement>(".filter-menu-search")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(find, "gh-1");
    find.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await press("Enter", find);
  await act(async () => {});
  expect(current.get("person")).toBe("alan@example.com");
  expect(document.activeElement?.textContent).toBe("Alan4");
  await addTo("Add view", "Abandoned");
  expect(current.get("view")).toBe("abandoned");
  expect(document.activeElement?.textContent).toBe("Abandoned0");
  const kept = ["All", "In progress", "Active this week", "Abandoned", "Ada", "Alan"];
  expect(listedIn()).toEqual(kept);
  await restart("page=features");
  expect(listedIn()).toEqual(kept);
  // Removing one leaves the rest, the item before it focused.
  await removeFrom("In progress");
  await removeFrom("Ada");
  expect(document.activeElement?.textContent).toBe("Abandoned0");
  await removeFrom("Active this week");
  // In progress is the view shown, so it stays while it is.
  expect(listedIn()).toEqual(["All", "Abandoned", "Alan"]);
  expect(current.get("view")).toBe("all");
  await restart("page=features&view=all");
  expect(listedIn()).toEqual(["All", "Abandoned", "Alan"]);
  // All has no menu of its own.
  expect(column().querySelector('[aria-label="Actions for All"]')).toBeNull();
});

it("shows a view and a person from the address without keeping them", async () => {
  withTeam();
  await show("page=features&view=older&person=grace%40example.com");
  const item = (label: string) =>
    [...column().querySelectorAll<HTMLElement>("[data-item]")].find((each) =>
      each.textContent?.startsWith(label),
    );
  expect(item("Shipped earlier")?.getAttribute("aria-current")).toBe("page");
  expect(item("Grace")?.getAttribute("aria-pressed")).toBe("true");
  // Removing what is shown goes back to everything.
  await removeFrom("Shipped earlier");
  expect(current.get("view")).toBe("all");
  await removeFrom("Grace");
  expect(current.has("person")).toBe(false);
  expect(listedIn()).toEqual(["All", "In progress", "Active this week", "Ada"]);
  // Picking another leaves one that was not kept behind.
  await restart("page=features&view=older");
  expect(listedIn()).toContain("Shipped earlier");
  await act(async () => item("All")!.click());
  expect(listedIn()).not.toContain("Shipped earlier");
});

it("lists nobody by default while the user is not known", async () => {
  withTeam();
  answers["api/timeline/people"] = { people: [] };
  await show("page=features");
  expect(listedIn()).toEqual(["All", "In progress", "Active this week"]);
  expect(await offered("Add person")).toHaveLength(4);
});

it("keeps the user listed when somebody is added before the user is known", async () => {
  withTeam();
  const known = answers["api/timeline/people"];
  let answer = (_: Response) => {};
  answers["api/timeline/people"] = () => new Promise<Response>((resolve) => (answer = resolve));
  await show("page=features");
  expect(listedIn()).not.toContain("Ada");
  await addTo("Add person", "Grace");
  await act(async () => answer(Response.json(known)));
  await act(async () => {});
  const listed = ["All", "In progress", "Active this week", "Ada", "Grace"];
  expect(listedIn()).toEqual(listed);
  answers["api/timeline/people"] = known!;
  await restart("page=features");
  expect(listedIn()).toEqual(listed);
});

it("keeps the user listed when somebody is added where the user has no decisions", async () => {
  withTeam();
  const known = answers["api/timeline/people"]!;
  answers["api/timeline/people"] = { people: [] };
  await show("page=features");
  await addTo("Add person", "Grace");
  // Another repository, where the user has some.
  answers["api/timeline/people"] = known;
  await restart("page=features");
  expect(listedIn()).toEqual(["All", "In progress", "Active this week", "Ada", "Grace"]);
  // Removed by hand the user stays out, until added again.
  await removeFrom("Ada");
  await addTo("Add person", "Alan");
  await restart("page=features");
  const without = ["All", "In progress", "Active this week", "Grace", "Alan"];
  expect(listedIn()).toEqual(without);
  await addTo("Add person", "Ada");
  await restart("page=features");
  expect(listedIn()).toEqual([...without.slice(0, 3), "Ada", "Grace", "Alan"]);
});

it("keeps a removed user who is added back while not known, until removed again", async () => {
  withTeam();
  const known = answers["api/timeline/people"]!;
  const views = ["All", "In progress", "Active this week"];
  await show("page=features");
  await removeFrom("Ada");
  expect(listedIn()).toEqual(views);
  answers["api/timeline/people"] = { people: [] };
  await restart("page=features");
  await addTo("Add person", "Ada");
  expect(listedIn()).toEqual([...views, "Ada"]);
  answers["api/timeline/people"] = known;
  await restart("page=features");
  expect(listedIn()).toEqual([...views, "Ada"]);
  await removeFrom("Ada");
  expect(listedIn()).toEqual(views);
  await restart("page=features");
  expect(listedIn()).toEqual(views);
});

it("explains a Timeline with no repositories", async () => {
  answers["api/timeline/repositories"] = { repositories: [] };
  await show();
  expect(node.textContent).toContain("No repositories with decisions");
});

it("says the Timeline could not be read, with one Retry that reads again", async () => {
  const good = answers["api/timeline/repositories"];
  answers["api/timeline/repositories"] = () =>
    Promise.resolve(Response.json({ message: "The daemon is not answering." }, { status: 500 }));
  await show();
  expect(node.textContent).toContain("Couldn't load the Changes page");
  expect(node.textContent).not.toContain("Loading the Changes page");
  expect(node.textContent).not.toContain("Changes are not available");
  const retry = [...node.querySelectorAll("button")].filter((b) => b.textContent === "Retry");
  expect(retry).toHaveLength(1);
  answers["api/timeline/repositories"] = good;
  await act(async () => retry[0]!.click());
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).not.toContain("Couldn't load the Changes page");
});

it("keeps the Timeline and says so when a later read of it fails", async () => {
  await show();
  expect(node.textContent).not.toContain("Couldn't");
  const good = answers["api/timeline/repositories"];
  answers["api/timeline/repositories"] = () =>
    Promise.resolve(Response.json({ message: "The daemon is not answering." }, { status: 500 }));
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain("Couldn't read the Changes page again");
  expect(node.textContent).not.toContain("Couldn't load the Changes page");
  answers["api/timeline/repositories"] = good;
});

it("says a merged feature went into another and links to it", async () => {
  await show("page=timeline&feature=F0");
  await act(async () => {});
  const page = node.querySelector(".feature-page")!;
  expect(page.textContent).toContain("This change was merged into another.");
  const link = [...page.querySelectorAll("a")].find((a) =>
    a.textContent?.includes("Open Local timeline"),
  );
  expect(link?.getAttribute("href")).toContain("feature=F1");
  // Its heading has the focus, and its link takes its place.
  expect(document.activeElement?.textContent).toBe("Merged into another change");
  await act(async () => link!.click());
  expect(current.get("feature")).toBe("F1");
});

it("splits a feature's page into what it does, its decisions and its history", async () => {
  const key = { ...decision, key: true, rationale: "It stays on this computer." };
  const other = {
    ...decision,
    id: "d2",
    summary: "Name it Timeline",
    category: "interface" as const,
    decided_at: "2026-10-20T08:00:00Z",
  };
  const gone = { ...decision, id: "d3", summary: "Draw it on a canvas", superseded: true };
  answers["api/timeline/features/F1"] = {
    ...featureDetail,
    pull_requests: [
      {
        ...featureDetail.pull_requests[0]!,
        opened_at: "2026-10-19T09:00:00Z",
        merged_at: "2026-10-21T09:00:00Z",
        decisions: [key, gone],
      },
    ],
    // A session without a pull request, dated by its first decision.
    sessions: [
      {
        id: "claude-code:s2",
        person: me,
        vendor: "claude-code",
        branch: "naming",
        started_at: null,
        ended_at: null,
        decisions: [other],
      },
    ],
  };
  answers["api/timeline/decisions/d1"] = {
    ...decisionDetail,
    prompts_withheld: false,
    turns: [{ ordinal: 2, triggered_at: null, text: "Keep it on this computer, please." }],
  };
  await show("page=timeline&view=all&q=time&feature=F1");
  const page = node.querySelector<HTMLElement>(".feature-page")!;
  // The back link keeps the directory's view and filters.
  const back = [...page.querySelectorAll("a")].find((a) => a.textContent?.includes("Back to All"))!;
  expect(back.getAttribute("href")).toContain("view=all&q=time");
  expect(back.getAttribute("href")).not.toContain("feature=");
  const sections = () => [...page.querySelectorAll("h3")].map((h) => h.textContent);
  expect(sections()).toEqual(["What it does", "Key decisions"]);
  // The page takes the focus on its title.
  expect(document.activeElement?.tagName).toBe("H1");
  await act(async () => featureTab("Decisions").click());
  expect(sections()).toEqual(["Key decisions", "1 other decision"]);
  // One line per key decision, its detail read only once it opens: what it
  // was chosen over and why.
  const cards = page.querySelectorAll('ol[aria-label="Key decisions"] > li');
  expect(cards).toHaveLength(1);
  expect(cards[0]!.textContent).not.toContain("It stays on this computer.");
  expect(requests.some((path) => path.includes("api/timeline/decisions/"))).toBe(false);
  await act(async () => decisionRow("d1").click());
  await act(async () => {});
  expect(requests.filter((path) => path.includes("api/timeline/decisions/"))).toEqual([
    "/s/test-ns/api/timeline/decisions/d1",
  ]);
  expect(cards[0]!.textContent).toContain("Instead of");
  expect(cards[0]!.textContent).toContain("A hosted-only page");
  expect(cards[0]!.textContent).toContain("It stays on this computer.");
  expect(cards[0]!.textContent).toContain("oss/app/src/timeline.tsx");
  const showPrompt = [...cards[0]!.querySelectorAll("button")].find(
    (b) => b.textContent === "Show prompt",
  )!;
  await act(async () => showPrompt.click());
  expect(cards[0]!.textContent).toContain("Keep it on this computer, please.");
  // The others follow under their count, the superseded one left out.
  const others = page.querySelector<HTMLElement>('[aria-labelledby="feature-others"]')!;
  expect(others.textContent).toContain("Name it Timeline");
  expect(others.textContent).not.toContain("Draw it on a canvas");
  const escape = (target: EventTarget) => press("Escape", target);
  // Escape inside the open prompt is the prompt's; elsewhere, from any
  // control, it closes the prompt first, then the decision.
  await escape(cards[0]!.querySelector('[id^="prompt-"]')!.firstElementChild!);
  expect(cards[0]!.textContent).toContain("Keep it on this computer, please.");
  await escape(showPrompt);
  expect(cards[0]!.textContent).not.toContain("Keep it on this computer, please.");
  expect(current.get("open")).toBe("d1");
  await escape(showPrompt);
  expect(current.has("open")).toBe(false);
  // Its row keeps the focus, and the page its tab.
  expect(document.activeElement).toBe(decisionRow("d1"));
  expect(shownTab()).toBe("Decisions");
  // The history dates the pull request, the sessions (without a pull
  // request, and behind its decisions) and the key decision, not the other
  // decisions.
  await act(async () => featureTab("History").click());
  const history = [...page.querySelectorAll<HTMLElement>('ol[aria-label="History"] > li')];
  expect(history.map((li) => li.dataset.history)).toEqual([
    "opened",
    "session",
    "session",
    "decision",
    "merged",
  ]);
  expect(history[1]!.textContent).toContain("naming");
  expect(history[3]!.textContent).toContain("Key");
  // With nothing open Escape goes back to the directory as it was, the tab
  // gone from the address.
  await escape(featureTab("History"));
  expect(current.toString()).toBe("page=timeline&view=all&q=time");
});

/** F1 with `count` key decisions (k1 the oldest), an other one (o1) and a
 *  superseded one (s1), all under its pull request. */
function manyDecisions(count: number) {
  const at = (hour: number) => new Date(Date.UTC(2026, 9, 1, hour)).toISOString();
  answers["api/timeline/features/F1"] = {
    ...featureDetail,
    pull_requests: [
      {
        ...featureDetail.pull_requests[0]!,
        decisions: [
          ...Array.from({ length: count }, (_, index) => ({
            ...decision,
            id: `k${index + 1}`,
            summary: `Choice ${index + 1}`,
            key: true,
            decided_at: at(index),
          })),
          { ...decision, id: "o1", summary: "A routine choice" },
          { ...decision, id: "s1", summary: "A replaced choice", superseded: true },
        ],
      },
    ],
  };
}
const listedKeys = () =>
  [...node.querySelectorAll<HTMLElement>("[data-key-decision]")].map(
    (each) => each.dataset.keyDecision,
  );

it("shows a feature's latest five key decisions, then all of them on Decisions", async () => {
  manyDecisions(7);
  await show("page=features&feature=F1");
  expect(listedKeys()).toEqual(["k7", "k6", "k5", "k4", "k3"]);
  expect(requests.some((path) => path.includes("api/timeline/decisions/"))).toBe(false);
  const all = [...node.querySelectorAll("button")].find((b) => b.textContent === "Show all 7")!;
  await act(async () => all.click());
  expect(current.get("feature_tab")).toBe("decisions");
  expect(listedKeys()).toEqual(["k7", "k6", "k5", "k4", "k3", "k2", "k1", "o1"]);
  // The button went with its tab; the tab it led to has the focus.
  expect(document.activeElement).toBe(featureTab("Decisions"));
  // Overview is the default, left out of the address.
  await act(async () => featureTab("Overview").click());
  expect(current.has("feature_tab")).toBe(false);
});

it("offers no Show all for five key decisions or fewer", async () => {
  manyDecisions(5);
  await show("page=features&feature=F1");
  expect(listedKeys()).toHaveLength(5);
  expect(node.textContent).not.toContain("Show all");
});

it("opens a decision the address names in the tab that shows it", async () => {
  manyDecisions(7);
  const at = async (search: string) => {
    await act(async () => root.unmount());
    root = createRoot(node);
    await show(`page=features&feature=F1${search}`);
    return [shownTab(), node.querySelector('[data-row-link][aria-expanded="true"]')?.textContent];
  };
  expect(await at("&open=k7")).toEqual(["Overview", expect.stringContaining("Choice 7")]);
  // Past the latest five, and the routine ones, on Decisions.
  expect(await at("&open=k1")).toEqual(["Decisions", expect.stringContaining("Choice 1")]);
  expect(await at("&open=o1")).toEqual(["Decisions", expect.stringContaining("A routine choice")]);
  // A tab that lists it is kept; one that does not gives way.
  expect((await at("&open=k7&feature_tab=decisions"))[0]).toBe("Decisions");
  expect((await at("&open=k7&feature_tab=history"))[0]).toBe("Overview");
  expect(await at("&open=k7&feature_tab=pulls")).toEqual([
    "Pull requests",
    expect.stringContaining("Choice 7"),
  ]);
  // A superseded one is listed under its pull request alone.
  expect(await at("&open=s1")).toEqual([
    "Pull requests",
    expect.stringContaining("A replaced choice"),
  ]);
  // One the feature does not list shows above its pull requests.
  expect((await at("&open=d1"))[0]).toBe("Pull requests");
  expect(node.querySelector('[aria-label="Opened decision"]')?.textContent).toContain(
    decision.summary,
  );
  // Closing a decision stays on the tab its link chose.
  await at("&open=k1");
  await act(async () => decisionRow("k1").click());
  expect(current.has("open")).toBe(false);
  expect(shownTab()).toBe("Decisions");
  // An unknown tab is the default.
  expect((await at("&feature_tab=nope"))[0]).toBe("Overview");
});

it("keeps the tab when newer decisions push the open one out of the latest", async () => {
  manyDecisions(7);
  const initial = "page=features&feature=F1&open=k3";
  await show(initial);
  expect(shownTab()).toBe("Overview");
  manyDecisions(9);
  await act(async () => root.render(<Harness initial={initial} revision={1} />));
  await act(async () => {});
  expect(shownTab()).toBe("Overview");
  // The open one stays listed under the latest, until it is closed.
  expect(listedKeys()).toEqual(["k9", "k8", "k7", "k6", "k5", "k3"]);
  expect(decisionRow("k3").getAttribute("aria-expanded")).toBe("true");
  await act(async () => decisionRow("k3").click());
  expect(shownTab()).toBe("Overview");
  expect(listedKeys()).toEqual(["k9", "k8", "k7", "k6", "k5"]);
});

it("leaves a feature that cannot be shown with one Escape, whatever was open", async () => {
  answers["api/timeline/features/F8"] = { archived: true };
  for (const id of ["F404", "F8"]) {
    await act(async () => root.unmount());
    root = createRoot(node);
    await show(`page=features&feature=${id}&open=k7`);
    await press("Escape", document.body);
    expect(current.toString()).toBe("page=features");
  }
});

it("steps through a feature's decisions and between its tabs with the keys", async () => {
  manyDecisions(7);
  await show("page=features&feature=F1");
  await press("j");
  await press("j");
  expect(document.activeElement).toBe(decisionRow("k6"));
  expect(node.querySelector(".feature-page [data-focused]")?.getAttribute("data-row-id")).toBe(
    "k6",
  );
  await press("k");
  expect(document.activeElement).toBe(decisionRow("k7"));
  // The arrows move between the tabs, the one shown the only Tab stop.
  featureTab("Overview").focus();
  await press("ArrowRight");
  expect(shownTab()).toBe("Decisions");
  expect(document.activeElement).toBe(featureTab("Decisions"));
  expect(featureTab("Overview").tabIndex).toBe(-1);
  const panel = document.getElementById(featureTab("Decisions").getAttribute("aria-controls")!);
  expect(panel?.getAttribute("role")).toBe("tabpanel");
  // Where no decisions are listed j does nothing; u goes back.
  await press("End");
  expect(shownTab()).toBe("History");
  await press("j");
  expect(document.activeElement).toBe(featureTab("History"));
  await press("u");
  expect(current.toString()).toBe("page=features");
});

it("leaves a feature's tab behind when another tab of the page or feature opens", async () => {
  answers["api/timeline/features/F1"] = {
    ...featureDetail,
    footprint: { weight: 1, file_count: 0, folders: [], files: [] },
    related: [{ id: "F2", title: "Another", shared_weight: 1, shared_files: 1 }],
  };
  await show("page=features&feature=F1&feature_tab=code");
  const related = [...node.querySelectorAll("a")].find((a) => a.textContent === "Another")!;
  expect(related.getAttribute("href")).not.toContain("feature_tab");
  const keys = [...node.querySelectorAll<HTMLElement>(".local-tab")].find(
    (each) => each.textContent === "Key decisions",
  )!;
  await act(async () => keys.click());
  expect(current.toString()).toBe("page=features&tab=all");
});

it("says so on each tab of a feature with nothing in it", async () => {
  answers["api/timeline/features/F1"] = { ...featureDetail, pull_requests: [] };
  await show("page=features&feature=F1");
  expect(node.querySelectorAll('.feature-page [role="tab"]')).toHaveLength(5);
  const said: Record<string, string> = {
    Decisions: "No key decisions yet",
    "Pull requests": "Nothing this repository can show is in this change yet.",
    Code: "No code yet",
    History: "Nothing in this change is dated yet.",
  };
  for (const [tab, text] of Object.entries(said)) {
    await act(async () => featureTab(tab).click());
    expect(node.querySelector('[role="tabpanel"]:not([hidden])')?.textContent).toContain(text);
  }
});

it("says when a key decision's detail is gone, with no prompt or session to open", async () => {
  answers["api/timeline/features/F1"] = {
    ...featureDetail,
    pull_requests: [
      {
        ...featureDetail.pull_requests[0]!,
        decisions: [{ ...decision, id: "gone-1", key: true }],
      },
    ],
  };
  await show("page=timeline&feature=F1");
  await act(async () => {});
  await act(async () => decisionRow("gone-1").click());
  await act(async () => {});
  const card = node.querySelector<HTMLElement>('[data-key-decision="gone-1"]')!;
  expect(card.textContent).toContain("This decision is no longer available.");
  expect(card.textContent).not.toContain("Loading");
  expect(card.querySelectorAll("button:not([data-row-link])")).toHaveLength(0);
});

it("groups decisions by the day they were made", () => {
  const later = { ...decision, id: "d2", decided_at: "2026-10-21T10:00:00Z" };
  expect(
    decisionSections([later, decision], "newest").map((s) => s.decisions.map((d) => d.id)),
  ).toEqual([["d2"], ["d1"]]);
});

it("reads only the tab shown, and again with the rows it had when the log changes", async () => {
  await show();
  expect(requests.some((path) => path.includes("api/timeline/decisions"))).toBe(false);
  requests.length = 0;
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  expect(requests).toContain(LIST);
  expect(requests.some((path) => path.includes("api/timeline/decisions"))).toBe(false);
});

it("finishes a load of more features once across a tab round trip", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  answers["api/timeline/facets"] = facets(60);
  await show();
  let arrive = (_: Response) => {};
  answers["api/timeline/features"] = () =>
    new Promise<Response>((resolve) => {
      arrive = resolve;
    });
  const button = (text: string) =>
    [...node.querySelectorAll<HTMLElement>("button")].find((b) => b.textContent === text)!;
  await act(async () => button("Show 30 more").click());
  // A load of more rows leaves those shown as they are, not dimmed.
  expect(node.querySelector(".features-stale")).toBeNull();
  expect(node.textContent).toContain("Loading more changes…");
  const tab = (text: string) =>
    [...node.querySelectorAll<HTMLElement>(".local-tab")].find((each) =>
      each.textContent?.startsWith(text),
    )!;
  await act(async () => tab("Key decisions").click());
  await act(async () => {});
  await act(async () => tab("Changes").click());
  await act(async () => {});
  // Still on its way: no second request for the same page.
  expect(button("Show 30 more")).toBeUndefined();
  await act(async () => arrive(Response.json({ features: many(30, 30), next_cursor: null })));
  await act(async () => {});
  const ids = rowIds();
  expect(ids).toHaveLength(60);
  expect(new Set(ids).size).toBe(60);
  expect(requests.filter((path) => path.includes("cursor=")).length).toBe(1);
});

it("switches to Key decisions, the key ones unless Show all is on", async () => {
  await show();
  const tab = [...node.querySelectorAll<HTMLElement>(".local-tab")].find(
    (each) => each.textContent === "Key decisions",
  )!;
  await act(async () => tab.click());
  await act(async () => {});
  expect(current.get("tab")).toBe("all");
  expect(requests).toContain("/s/test-ns/api/timeline/decisions?importance=key");
  const all = [...node.querySelectorAll("button")].find((b) => b.textContent === "All")!;
  await act(async () => all.click());
  await act(async () => {});
  expect(current.get("importance")).toBe("all");
  expect(requests).toContain("/s/test-ns/api/timeline/decisions");
});

it("reads no facets on Key decisions, and keeps the tabs in place", async () => {
  await show("page=features&tab=all");
  await act(async () => {});
  expect(requests.some((path) => path.includes("api/timeline/facets"))).toBe(false);
  // The tabs come before the build's and capture's lines.
  const tabs = node.querySelector(".local-tabs")!;
  for (const line of node.querySelectorAll(".timeline-build"))
    expect(tabs.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
});

it("says when more features fail to load, keeping those shown", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  answers["api/timeline/facets"] = facets(45);
  await show();
  answers["api/timeline/features"] = () => Promise.resolve(new Response("down", { status: 500 }));
  const more = [...node.querySelectorAll("button")].find((b) => b.textContent === "Show 30 more")!;
  await act(async () => more.click());
  await act(async () => {});
  expect(node.textContent).toContain("Couldn't load more changes");
  expect(node.textContent).not.toContain("Couldn't read the changes again");
  expect(rowIds()).toHaveLength(30);
  // Another query's rows read with that failure behind them: the rows stay,
  // with no failure shown, from the first render on.
  answers["api/timeline/features"] = () => new Promise<Response>(() => {});
  const added: string[] = [];
  const watch = new MutationObserver((records) => {
    for (const record of records)
      for (const each of record.addedNodes) added.push(each.textContent ?? "");
  });
  watch.observe(node, { childList: true, subtree: true });
  const nav = node.querySelector<HTMLElement>('nav[aria-label="Views and people"]')!;
  const ada = [...nav.querySelectorAll("button")].find((b) => b.textContent?.startsWith("Ada"))!;
  await act(async () => ada.click());
  watch.disconnect();
  expect(added.some((text) => text.includes("Couldn't"))).toBe(false);
  expect(rowIds()).toHaveLength(30);
});

it("tries a failed load of more features again from where it stopped", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  answers["api/timeline/facets"] = facets(45);
  await show();
  const button = (text: string) =>
    [...node.querySelectorAll<HTMLElement>("button")].find((b) => b.textContent === text)!;
  answers["api/timeline/features"] = () => Promise.resolve(new Response("down", { status: 500 }));
  await act(async () => button("Show 30 more").click());
  await act(async () => {});
  answers["api/timeline/features"] = { features: many(30, 15), next_cursor: null };
  requests.length = 0;
  await act(async () => button("Retry").click());
  await act(async () => {});
  expect(requests.filter((path) => path.includes("api/timeline/features"))).toEqual([
    expect.stringContaining("cursor=1%7CF29"),
  ]);
  expect(rowIds()).toHaveLength(45);
  expect(node.textContent).not.toContain("Couldn't");
});

it("loads no more features while a refresh reads the first page", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  answers["api/timeline/facets"] = facets(90);
  await show();
  let arrive = (_: Response) => {};
  answers["api/timeline/features"] = () =>
    new Promise<Response>((resolve) => {
      arrive = resolve;
    });
  requests.length = 0;
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  const more = [...node.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === "Show 30 more",
  )!;
  expect(more.disabled).toBe(true);
  await act(async () => more.click());
  expect(requests.filter((path) => path.includes("cursor="))).toEqual([]);
  await act(async () => arrive(Response.json({ features: many(0, 30), next_cursor: "1|F29" })));
  await act(async () => {});
  expect(rowIds()).toHaveLength(30);
  expect(more.disabled).toBe(false);
});

it("loads no more rows by call while a refresh reads the first page", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  let loadMore = () => {};
  function Probe({ revision }: { revision: number }) {
    loadMore = usePages("api/timeline/features", "", "features", revision, true, 30).loadMore;
    return null;
  }
  await act(async () => root.render(<Probe revision={0} />));
  await act(async () => {});
  answers["api/timeline/features"] = () => new Promise<Response>(() => {});
  await act(async () => root.render(<Probe revision={1} />));
  await act(async () => loadMore());
  expect(requests.filter((path) => path.includes("cursor="))).toEqual([]);
});

it("loads more features from where the list stands after a failed refresh", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  answers["api/timeline/facets"] = facets(60);
  await show();
  answers["api/timeline/features"] = () => Promise.resolve(new Response("down", { status: 500 }));
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  expect(node.textContent).toContain("Couldn't read the changes again");
  answers["api/timeline/features"] = { features: many(30, 30), next_cursor: null };
  requests.length = 0;
  const more = [...node.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === "Show 30 more",
  )!;
  expect(more.disabled).toBe(false);
  await act(async () => more.click());
  await act(async () => {});
  expect(requests.filter((path) => path.includes("api/timeline/features"))).toEqual([
    expect.stringContaining("cursor=1%7CF29"),
  ]);
  expect(rowIds()).toHaveLength(60);
});

it("shows Key decisions' next page as loading while the first is read again", async () => {
  // A full page, so the first read stops at it.
  const decisions = Array.from({ length: 100 }, (_, i) => ({ ...decision, id: `d${i}` }));
  answers["api/timeline/decisions"] = { decisions, next_cursor: "c1", order: "newest" };
  await show("page=timeline&tab=all");
  await act(async () => {});
  expect(node.textContent).toContain("Load older decisions");
  answers["api/timeline/decisions"] = () => new Promise<Response>(() => {});
  await act(async () => root.render(<Harness initial="page=timeline&tab=all" revision={1} />));
  await act(async () => {});
  expect(node.textContent).toContain("Loading older decisions…");
  expect(node.textContent).not.toContain("Load older decisions");
});

it("says when Key decisions fail to read again, keeping those shown", async () => {
  await show("page=timeline&tab=all");
  await act(async () => {});
  const shown = node.querySelectorAll("[data-row-id]").length;
  expect(shown).toBeGreaterThan(0);
  answers["api/timeline/decisions"] = () => Promise.resolve(new Response("down", { status: 500 }));
  await act(async () => root.render(<Harness initial="page=timeline&tab=all" revision={1} />));
  await act(async () => {});
  expect(node.textContent).toContain("Couldn't read the decisions again");
  expect(node.querySelectorAll("[data-row-id]").length).toBe(shown);
});

it("keeps the name of a person picked who has no features in the view", async () => {
  await show("page=features&person=me%40example.com");
  answers["api/timeline/facets"] = { ...facets(0), people: [] };
  await addTo("Add view", "Shipped earlier");
  const picked = column().querySelector('[aria-pressed="true"]')!;
  expect(picked.textContent).toContain("Ada");
  expect(picked.textContent).toContain("0");
});

it("ends the refresh's loader once the open tab's list is read again, or fails to be", async () => {
  function Page() {
    const page = usePageRefresh("timeline", () => Promise.resolve());
    return (
      <PageRefreshProvider value={page}>
        <Harness initial="page=timeline" />
      </PageRefreshProvider>
    );
  }
  await act(async () => root.render(<Page />));
  await act(async () => {});
  const button = () => node.querySelector<HTMLButtonElement>('button[aria-label="Refresh"]')!;
  const refreshed = async () => {
    act(() => button().click());
    expect(button().getAttribute("aria-busy")).toBe("true");
    for (let i = 0; i < 4; i++) await act(async () => {});
    return button().getAttribute("aria-busy");
  };
  expect(await refreshed()).toBeNull();
  answers["api/timeline/features"] = () => Promise.resolve(new Response("down", { status: 500 }));
  expect(await refreshed()).toBeNull();
});

it("says when the list of a new view fails, rather than showing the last view's rows", async () => {
  answers["api/timeline/features"] = { features: [feature], next_cursor: null };
  await show();
  expect(node.textContent).toContain("Local timeline");
  answers["api/timeline/features"] = () => Promise.resolve(new Response("down", { status: 500 }));
  const nav = node.querySelector<HTMLElement>('nav[aria-label="Views and people"]')!;
  const all = [...nav.querySelectorAll("button")].find((b) => b.textContent?.startsWith("All"))!;
  await act(async () => all.click());
  for (let i = 0; i < 3; i++) await act(async () => {});
  expect(node.textContent).toContain("Couldn't load changes");
  expect(node.textContent).not.toContain("Local timeline");
});

it("says when the decision store or the decisions switch is off", async () => {
  answers["api/timeline/repositories"] = { available: false, code: "timeline_unavailable" };
  await show();
  expect(node.textContent).toContain("Changes are not available");
  await act(async () => root.unmount());
  root = createRoot(node);
  answers["api/timeline/repositories"] = {
    decisions_enabled: false,
    repositories: [],
    turned_off: [],
  };
  await show();
  expect(node.textContent).toContain("Decision capture is off");
  await act(async () => root.unmount());
  root = createRoot(node);
  answers["api/timeline/repositories"] = {
    decisions_enabled: true,
    repositories: [],
    turned_off: ["acme/demo"],
  };
  await show();
  expect(node.textContent).toContain("Decisions are turned off for acme/demo.");
});

it("shows 30 at a time, and reads again as many as were shown when the log changes", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/features"] = { features: many(0, 30), next_cursor: "1|F29" };
  answers["api/timeline/facets"] = facets(45);
  await show();
  expect(rowIds()).toHaveLength(30);
  expect(node.textContent).toContain("Showing 30 of 45");
  const more = [...node.querySelectorAll("button")].find((b) => b.textContent === "Show 30 more")!;
  answers["api/timeline/features"] = { features: many(30, 15), next_cursor: null };
  await act(async () => more.click());
  await act(async () => {});
  // The next page follows the cursor.
  expect(requests.at(-1)).toBe(
    "/s/test-ns/api/timeline/features?view=in_progress&limit=30&cursor=1%7CF29",
  );
  expect(rowIds()).toHaveLength(45);
  expect(node.textContent).toContain("Showing 45 of 45");
  requests.length = 0;
  answers["api/timeline/features"] = { features: many(0, 45), next_cursor: null };
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  expect(requests.filter((path) => path.includes("features?"))).toEqual([
    "/s/test-ns/api/timeline/features?view=in_progress&limit=45",
  ]);
  expect(rowIds()).toHaveLength(45);
});

/** A response the test sends when it chooses. */
function deferred() {
  let send: (body: unknown) => void = () => {};
  const promise = new Promise<Response>((resolve) => {
    send = (body) => resolve(Response.json(body));
  });
  return { promise, send };
}

it("keeps the newest detail when an older one answers last", async () => {
  const old = deferred();
  answers["api/timeline/decisions/d1"] = () => old.promise;
  await show("page=timeline&tab=all&open=d1");
  // The log changes while the first read is under way; the second answers
  // first, with the newer detail.
  answers["api/timeline/decisions/d1"] = {
    ...decisionDetail,
    decisions: [{ ...decisionDetail.decisions[0]!, rejected_alternative: "The newer alternative" }],
  };
  await act(async () =>
    root.render(<Harness initial="page=timeline&tab=all&open=d1" revision={1} />),
  );
  await act(async () => {});
  expect(node.textContent).toContain("The newer alternative");
  await act(async () => old.send(decisionDetail));
  await act(async () => {});
  expect(node.textContent).toContain("The newer alternative");
  expect(node.textContent).not.toContain("A hosted-only page");
  expect(node.textContent).not.toContain("Loading this decision");
});

it("shows an opened feature the list does not hold, and one that is gone", async () => {
  answers["api/timeline/features/F9"] = {
    ...featureDetail,
    feature: { ...featureDetail.feature, id: "F9", title: "An older feature" },
  };
  await show("page=timeline&feature=F9");
  const opened = node.querySelector(".feature-page");
  expect(opened?.textContent).toContain("An older feature");
  expect(opened?.textContent).toContain("The digest.");
  await act(async () => root.unmount());
  root = createRoot(node);
  await show("page=timeline&feature=F404");
  expect(node.querySelector(".feature-page")?.textContent).toContain(
    "This change no longer exists.",
  );
  await act(async () => root.unmount());
  root = createRoot(node);
  answers["api/timeline/features/F8"] = { archived: true };
  await show("page=timeline&feature=F8");
  expect(node.querySelector(".feature-page")?.textContent).toContain("This change is archived");
});

it("reads more than 500 rows again in requests that follow the cursor", async () => {
  const many = (from: number, n: number) =>
    Array.from({ length: n }, (_, i) => ({ ...feature, id: `F${from + i}`, key_decisions: [] }));
  answers["api/timeline/facets"] = facets(600);
  answers["api/timeline/features"] = async () => {
    const asked = new URL(requests.at(-1)!, "http://app");
    const limit = Number(asked.searchParams.get("limit"));
    const from = Number(asked.searchParams.get("cursor") ?? 0);
    const to = Math.min(600, from + limit);
    return Response.json({
      features: many(from, to - from),
      next_cursor: to < 600 ? String(to) : null,
    });
  };
  await show();
  for (let i = 0; i < 17; i++) {
    const more = [...node.querySelectorAll("button")].find(
      (b) => b.textContent === "Show 30 more",
    )!;
    await act(async () => more.click());
    await act(async () => {});
  }
  expect(rowIds()).toHaveLength(540);
  // A change in the log reads as many again, at most 500 at a time.
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  await act(async () => {});
  expect(requests.filter((path) => path.includes("features?")).slice(-2)).toEqual([
    "/s/test-ns/api/timeline/features?view=in_progress&limit=500",
    "/s/test-ns/api/timeline/features?view=in_progress&limit=40&cursor=500",
  ]);
  expect(rowIds()).toHaveLength(540);
});

const buildJob = (state: string, calls = 3): Job => ({
  id: "job-1",
  clone: "clone-1",
  repository: "acme/demo",
  pr: 0,
  kind: "feature_build",
  state,
  phase: "placing",
  calls,
  tokens: 0,
  repairs: 0,
  actual_cost_usd: null,
});

it("starts a repository's feature history build at once from the empty state", async () => {
  noFeatures();
  answers["api/jobs"] = { jobs: [buildJob("queued", 0)] };
  bodies.length = 0;
  jobsChanged = 0;
  await show();
  const build = [...node.querySelectorAll("button")].find(
    (b) => b.textContent === "Build changes from history",
  )!;
  await act(async () => build.click());
  await act(async () => {});
  // No estimate and no dialog: the job starts as every requested run does.
  expect(bodies).toEqual([
    { items: [{ clone: "clone-1", pr: 0, kind: "feature_build" }], mode: "single" },
  ]);
  expect(node.querySelector("dialog")).toBeNull();
  expect(jobsChanged).toBe(1);
});

it("shows a build in progress above the features it keeps, and offers to resume one that stopped", async () => {
  answers["api/timeline/build"] = {
    building: { placed: 12, total: 40, stopped: "", spent_usd: 0.4 },
  };
  await act(async () =>
    root.render(<Harness initial="page=timeline" jobs={[buildJob("running")]} />),
  );
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain(
    "Building changes from history… 12 of 40 pull requests placed",
  );
  expect(node.textContent).toContain("Local timeline");
  expect(node.textContent).not.toContain("Rebuild changes from history");
  answers["api/timeline/build"] = {
    building: { placed: 30, total: 40, stopped: "backend_unavailable", spent_usd: 1.5 },
  };
  await act(async () =>
    root.render(
      <Harness
        initial="page=timeline"
        jobs={[{ ...buildJob("failed"), reason: "backend_unavailable" }]}
      />,
    ),
  );
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain(
    "The build of changes stopped. The model backend is not available on this computer.",
  );
  expect(node.textContent).toContain("30 of 40 pull requests placed, $1.50 at API prices so far");
  expect([...node.querySelectorAll("button")].some((b) => b.textContent === "Resume build")).toBe(
    true,
  );
  expect(node.textContent).toContain("Local timeline");
});

it("offers a quieter rebuild when the repository has features, whatever the filters", async () => {
  answers["api/timeline/build"] = { building: null, has_features: true };
  answers["api/timeline/features"] = { features: [], next_cursor: null };
  await show("page=timeline&status=abandoned");
  // In the filter bar's kebab menu, not the page bar.
  expect(
    node.querySelector('summary[aria-label="More"]')?.parentElement?.querySelector("button")
      ?.textContent,
  ).toBe("Rebuild changes from history");
});

const rebuildItem = () =>
  node.querySelector('summary[aria-label="More"]')?.parentElement?.querySelector("button");
const twoRepositories = () => {
  answers["api/timeline/repositories"] = {
    repositories: [{ repository: "acme/demo" }, { repository: "acme/other" }],
  };
};

it("rebuilds every repository shown that has a clone, from the menu over several", async () => {
  twoRepositories();
  answers["api/jobs"] = { jobs: [buildJob("queued", 0)] };
  bodies.length = 0;
  jobsChanged = 0;
  await show();
  const item = rebuildItem()!;
  expect(item.disabled).toBe(false);
  expect(item.textContent).toContain("For 1 of 2 repositories; the others need a local clone");
  await act(async () => item.click());
  await act(async () => {});
  expect(bodies).toEqual([
    { items: [{ clone: "clone-1", pr: 0, kind: "feature_build" }], mode: "single" },
  ]);
  expect(jobsChanged).toBe(1);
});

it("starts the others when the daemon refuses one, naming the refused repository", async () => {
  twoRepositories();
  clones["acme/other"] = "clone-2";
  answers["api/jobs"] = async (init?: RequestInit) =>
    String(init?.body).includes("clone-2")
      ? Response.json({ blocked_reason: "backend_unavailable" }, { status: 409 })
      : Response.json({ jobs: [buildJob("queued", 0)] });
  bodies.length = 0;
  jobsChanged = 0;
  await show();
  expect(rebuildItem()!.textContent).toBe("Rebuild changes from history");
  await act(async () => rebuildItem()!.click());
  await act(async () => {});
  expect(bodies).toHaveLength(2);
  expect(jobsChanged).toBe(1);
  expect(node.textContent).toContain(
    "Couldn't start the build of changes: acme/other: The model backend is not available on this computer.",
  );
});

it("keeps the menu while a build runs, with the rebuild disabled and saying why", async () => {
  twoRepositories();
  await act(async () =>
    root.render(<Harness initial="page=timeline" jobs={[buildJob("running")]} />),
  );
  await act(async () => {});
  await act(async () => {});
  const item = rebuildItem()!;
  expect(item.disabled).toBe(true);
  expect(item.title).toBe("A build of changes is running for acme/demo. Rebuild when it finishes.");
  expect(item.textContent).toContain("A build of changes is running for acme/demo.");
});

it("keeps one repository's menu while its rebuild runs, disabled", async () => {
  answers["api/timeline/build"] = { building: null, has_features: true };
  await act(async () =>
    root.render(<Harness initial="page=timeline" jobs={[buildJob("running")]} />),
  );
  await act(async () => {});
  await act(async () => {});
  const item = rebuildItem()!;
  expect(item.disabled).toBe(true);
  expect(item.title).toBe("A build of changes is running. Rebuild when it finishes.");
});

it("reads the lists again when any repository's build finishes over several", async () => {
  twoRepositories();
  clones["acme/other"] = "clone-2";
  const other = { ...buildJob("running"), id: "job-2", clone: "clone-2", repository: "acme/other" };
  await act(async () =>
    root.render(<Harness initial="page=timeline" jobs={[buildJob("running")]} />),
  );
  await act(async () => {});
  await act(async () => {});
  requests.length = 0;
  // acme/demo finishes as acme/other's starts: still one running.
  await act(async () =>
    root.render(
      <Harness
        initial="page=timeline"
        jobs={[buildJob("completed"), { ...other, state: "queued" }]}
      />,
    ),
  );
  await act(async () => {});
  expect(requests).toContain(LIST);
});

it("disables the rebuild over several repositories when none has a clone", async () => {
  twoRepositories();
  clones = {};
  await show();
  const item = rebuildItem()!;
  expect(item.disabled).toBe(true);
  expect(item.title).toBe("None of these repositories has a local clone");
});

const button = (label: string, within: ParentNode = node) =>
  [...within.querySelectorAll("button")].find((b) => b.textContent === label);

it("says why a build cannot start, in the build's words", async () => {
  noFeatures();
  answers["api/jobs"] = async () =>
    Response.json({ blocked_reason: "backend_unavailable" }, { status: 409 });
  await show();
  await act(async () => button("Build changes from history")!.click());
  await act(async () => {});
  expect(node.textContent).toContain(
    "Couldn't start the build of changes: The model backend is not available on this computer.",
  );
  // It can be asked for again.
  expect(button("Build changes from history")).toBeDefined();
});

it("resumes a build that stopped, and says a failed or unexplained one in its own words", async () => {
  answers["api/timeline/build"] = {
    building: { placed: 30, total: 40, stopped: "backend_unavailable", spent_usd: 1.5 },
    has_features: true,
  };
  answers["api/jobs"] = { jobs: [buildJob("queued", 0)] };
  bodies.length = 0;
  await show();
  await act(async () => button("Resume build")!.click());
  await act(async () => {});
  // Resuming starts the same build again at once.
  expect(bodies).toEqual([
    { items: [{ clone: "clone-1", pr: 0, kind: "feature_build" }], mode: "single" },
  ]);
  expect(node.querySelector("dialog")).toBeNull();
  await act(async () => root.unmount());
  root = createRoot(node);
  // Its version records no reason: the failed job's is read.
  answers["api/timeline/build"] = {
    building: { placed: 30, total: 40, stopped: "", spent_usd: 1.5 },
    has_features: true,
  };
  await act(async () =>
    root.render(
      <Harness
        initial="page=timeline"
        jobs={[{ ...buildJob("failed"), reason: "backend_unsupported" }]}
      />,
    ),
  );
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain(
    "The configured backend cannot group pull requests into changes.",
  );
  expect(button("Resume build")).toBeDefined();
  // A building version with no job claims neither.
  await act(async () => root.render(<Harness initial="page=timeline" />));
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain("A build of changes is in progress or stopped");
  // Never a dead end: starting it again resumes it.
  expect(button("Resume build")).toBeDefined();
  // A cancelled build whose version records no reason reads as stopped.
  await act(async () =>
    root.render(<Harness initial="page=timeline" revision={1} jobs={[buildJob("cancelled")]} />),
  );
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain(
    "The build of changes stopped. It was cancelled before it finished.",
  );
  expect(button("Resume build")).toBeDefined();
  // A build that ended with no version is shown until a newer version is
  // current, features or not.
  const lead = "The last build of changes stopped before it made a version.";
  const render = async (job: Job, build: Record<string, unknown>, revision: number) => {
    answers["api/timeline/build"] = { building: null, ...build };
    await act(async () =>
      root.render(<Harness initial="page=timeline" revision={revision} jobs={[job]} />),
    );
    await act(async () => {});
    await act(async () => {});
  };
  const failed = { ...buildJob("failed"), reason: "disabled", updated_at: "2026-10-28T10:00:00Z" };
  await render(failed, { has_features: false, current_since: null }, 2);
  expect(node.textContent).toContain(
    `${lead} Decisions are turned off for this repository, so it cannot be built.`,
  );
  expect(button("Try again")).toBeDefined();
  // A Rebuild that stopped shows beside the features it kept.
  await render(failed, { has_features: true, current_since: "2026-10-01T00:00:00Z" }, 3);
  expect(node.textContent).toContain(lead);
  // At the very time the version became current, it is not older.
  await render(failed, { has_features: true, current_since: "2026-10-28T10:00:00Z" }, 4);
  expect(node.textContent).toContain(lead);
  await render(failed, { has_features: true, current_since: "2026-10-28T11:00:00Z" }, 5);
  expect(node.textContent).not.toContain(lead);
  // An interrupted one, in its words.
  const interrupted = {
    ...buildJob("interrupted"),
    reason: "interrupted",
    updated_at: failed.updated_at,
  };
  await render(interrupted, { has_features: false, current_since: null }, 6);
  expect(node.textContent).toContain(`${lead} baum stopped before the build finished.`);
  // One whose fetch could not sign in says how to make the key available.
  const signIn = { ...failed, reason: "git_auth_ssh" };
  await render(signIn, { has_features: false, current_since: null }, 60);
  expect(node.textContent).toContain(
    `${lead} baum couldn't sign in over SSH to fetch pull requests.`,
  );
  expect(node.textContent).toContain("add your key to your SSH agent (ssh-add)");
  // A job with no time is shown without a current version, and not with one.
  const untimed = { ...buildJob("failed"), reason: "failed" };
  await render(untimed, { has_features: false, current_since: null }, 7);
  expect(node.textContent).toContain(`${lead} It failed before it finished.`);
  await render(untimed, { has_features: true, current_since: "2026-10-01T00:00:00Z" }, 8);
  expect(node.textContent).not.toContain(lead);
});

it("says nothing of a cancelled build, and lets a stopped one be closed until the next", async () => {
  const lead = "The last build of changes stopped before it made a version.";
  answers["api/timeline/build"] = { building: null, has_features: false, current_since: null };
  const render = async (job: Job, revision: number) => {
    await act(async () =>
      root.render(<Harness initial="page=timeline" revision={revision} jobs={[job]} />),
    );
    await act(async () => {});
    await act(async () => {});
  };
  // A running build the person cancels ends cancelled with the reason
  // interrupted; a daemon stop leaves it interrupted, which shows.
  await render({ ...buildJob("cancelled"), reason: "interrupted" }, 1);
  expect(node.textContent).not.toContain(lead);
  const failed = { ...buildJob("failed"), reason: "failed" };
  await render(failed, 2);
  expect(node.textContent).toContain(lead);
  await act(async () =>
    node.querySelector<HTMLButtonElement>('button[aria-label="Dismiss"]')!.click(),
  );
  expect(node.textContent).not.toContain(lead);
  await render(failed, 3);
  expect(node.textContent).not.toContain(lead);
  await render({ ...failed, id: "later" }, 4);
  expect(node.textContent).toContain(lead);
});

it("names a feature build's reasons in its own words, and others' as before", () => {
  expect(jobReasonText("failed", "feature_build")).toBe("It failed before it finished.");
  expect(jobReasonText("interrupted", "feature_build")).toBe(
    "baum stopped before the build finished.",
  );
  expect(jobReasonText("interrupted")).toBe("The run stopped before it finished.");
  expect(jobReasonText("daily_cap")).toBe("It stopped before it started.");
});

it("tells how to allow workflow changes, and what a refused workflow push needs", () => {
  expect(jobReasonText("workflow_changed")).toContain("Reconnect with workflow access in Settings");
  expect(jobReasonText("workflow_scope")).toContain("gh auth refresh -s workflow");
});

it("keeps the build state shown when a read of it fails", async () => {
  answers["api/timeline/build"] = {
    building: { placed: 30, total: 40, stopped: "backend_unavailable", spent_usd: 1.5 },
    has_features: true,
  };
  await show();
  expect(node.textContent).toContain("The model backend is not available on this computer.");
  answers["api/timeline/build"] = async () => new Response("busy", { status: 500 });
  await act(async () => root.render(<Harness initial="page=timeline" revision={1} />));
  await act(async () => {});
  expect(node.textContent).toContain("The model backend is not available on this computer.");
});

it("focuses the search box with /, which the shortcuts sheet lists", async () => {
  await show();
  await act(async () => {
    window.dispatchEvent(
      new KeyboardEvent("keydown", { key: "/", bubbles: true, cancelable: true }),
    );
  });
  expect(document.activeElement?.getAttribute("placeholder")).toBe("Search changes");
  expect(node.querySelector(".timeline-search kbd.key-hint")?.textContent).toBe("/");
});

it("keeps Key decisions' filter to its own tab", async () => {
  await show("page=timeline&tab=all");
  await filterTo("who=human");
  expect(current.getAll("who")).toEqual(["human"]);
  const features = [...node.querySelectorAll<HTMLElement>(".local-tab")].find((tab) =>
    tab.textContent?.startsWith("Changes"),
  )!;
  await act(async () => features.click());
  await act(async () => {});
  // The Features tab's filter leaves who= to Key decisions.
  expect(node.querySelector('nav[aria-label="Views and people"]')).not.toBeNull();
  expect(requests.at(-1)).not.toContain("who=");
  forgetLastRows();
});

const adaptiveCoverage = {
  protocol: "feature-build-public-v1",
  since: "2026-10-01",
  catalogued: 1200,
  inspected: 12,
  selected: 8,
  completed: 5,
  remaining: 3,
  truncated: true,
  source: {
    revision: "1234567890abcdef",
    omissions: 2,
    limitations: ["Uncommitted files are not included."],
  },
};
it("distinguishes available metadata, requested evidence and completed selected work", async () => {
  answers["api/timeline/build"] = {
    building: {
      placed: 5,
      total: 8,
      stopped: "",
      spent_usd: 1,
      workflow: adaptiveCoverage.protocol,
      coverage: adaptiveCoverage,
    },
  };
  await act(async () =>
    root.render(<Harness initial="page=timeline" jobs={[buildJob("running")]} />),
  );
  await act(async () => {});
  await act(async () => {});
  expect(node.textContent).toContain("1,200 pull request titles available");
  expect(node.textContent).toContain("Evidence requested for 12 pull requests");
  expect(node.textContent).toContain(
    "8 selected · 5 completed (including skipped work) · 3 remaining",
  );
  expect(node.textContent).toContain("older open work included");
  expect(node.textContent).toContain("More pull request history was available");
  expect(node.textContent).toContain("Committed repository snapshot 12345678");
  expect(node.textContent).toContain("Local timeline");
  expect(node.textContent).not.toContain("full history");
});
it("keeps completed coverage when no substantial features were found", async () => {
  answers["api/timeline/features"] = { features: [], next_cursor: null };
  answers["api/timeline/build"] = {
    building: null,
    has_features: false,
    current_since: "2026-10-31T00:00:00Z",
    current_coverage: { ...adaptiveCoverage, selected: 0, completed: 0, remaining: 0 },
  };
  await show();
  expect(node.textContent).toContain("No substantial changes found in this window");
  expect(node.textContent).toContain("1,200 pull request titles available");
  expect(node.textContent).not.toContain("build stopped");
});
it("resumes a saved legacy build without silently replacing it", async () => {
  answers["api/timeline/build"] = {
    building: { placed: 3, total: 20, stopped: "interrupted", spent_usd: 1, workflow: "legacy" },
  };
  answers["api/jobs"] = { jobs: [buildJob("queued")] };
  await show();
  bodies.length = 0;
  expect(node.textContent).toContain("This saved build covers full history");
  await act(async () =>
    [...node.querySelectorAll("button")].find((b) => b.textContent === "Resume build")!.click(),
  );
  expect(bodies).toEqual([
    { items: [{ clone: "clone-1", pr: 0, kind: "feature_build" }], mode: "single" },
  ]);
});
it("explicitly starts a new build while keeping current features visible", async () => {
  answers["api/timeline/build"] = {
    building: { placed: 3, total: 20, stopped: "no_progress", spent_usd: 1, workflow: "legacy" },
  };
  answers["api/jobs"] = { jobs: [buildJob("queued")] };
  await show();
  bodies.length = 0;
  expect(node.textContent).toContain("replaces this build's saved progress");
  await act(async () =>
    [...node.querySelectorAll("button")].find((b) => b.textContent === "Start new build")!.click(),
  );
  expect(bodies).toEqual([
    {
      items: [{ clone: "clone-1", pr: 0, kind: "feature_build", feature_build_mode: "fresh" }],
      mode: "single",
    },
  ]);
  expect(node.textContent).toContain("Local timeline");
});
it("shows a durable GitHub wait and prevents an early resume", async () => {
  answers["api/timeline/build"] = {
    building: {
      placed: 5,
      total: 8,
      stopped: "rate_limited",
      spent_usd: 1,
      coverage: { ...adaptiveCoverage, retry_at: new Date(Date.now() + 3600000).toISOString() },
    },
  };
  await show();
  expect(node.textContent).toContain("Waiting for GitHub until");
  expect(
    [...node.querySelectorAll("button")].find((b) => b.textContent === "Resume build")!.disabled,
  ).toBe(true);
  expect(node.textContent).toContain("Local timeline");
});
