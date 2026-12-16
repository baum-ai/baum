import { act, type ReactNode, useRef, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ReviewViewer, type ReviewSteps } from "@baum/viewer/components/review-viewer";
import { type SearchUpdate, UrlStateProvider } from "@baum/viewer/navigation";
import type { IndexedHunk, ReviewDocument } from "@baum/viewer/review-document";
import { diffPlaceAt } from "../comment-at";
import { fixtureTile } from "../tiles/fixture-test-helper";
import { TileHostContext, type TileHost } from "../tiles/host";
import { RepositoryFileSourceContext } from "../repository-file-source";
import type { TileContext } from "../tiles/types";
import { parseReviewV2, type ReviewV2 } from "./document";
import { REVIEW_1303, review1303 } from "./fixture-1303";
import { resetFileFilter } from "./file-filter";
import { decisionChecks, reviewOf, type ViewTile } from "./model";
import { steppableViews, useSectionViewKeys, viewKeyStep } from "./section-views";
import { COMPARED_PANE } from "@baum/viewer/components/review-history";
import { useViewPlaces } from "./places";
import { parseReadMarks, READ_AFTER_MS, READ_MARKS_KEY, readMarksKey } from "./read-marks";
import { drawnAs, imageItems, ViewTileCard } from "./view-tile";
import { foldedLines, excerptWindows } from "../tiles/builtins/code-excerpt";
import { ColumnsDiagram, comparedText, wordDiff } from "./visuals/comparison";
import { AttachmentUrlProvider } from "@baum/viewer/host";
import { reviewDocumentFor } from "../../../viewer/test/review-document";

declare global {
  var IS_REACT_ACT_ENVIRONMENT: boolean;
}

// How it works is a page per section unless the reader chose one scrolling
// page. Most of these tests read the one page, so it is on unless a test
// sets the layout back.
const layout = vi.hoisted(() => ({ howItWorks: "one_page" as "pages" | "one_page" }));
vi.mock("../preferences", async (original) => {
  const actual = await original<typeof import("../preferences")>();
  return {
    ...actual,
    usePreferences: () => {
      const real = actual.usePreferences();
      return { ...real, preferences: { ...real.preferences, how_it_works: layout.howItWorks } };
    },
  };
});

let root: Root | null = null;

beforeAll(() => {
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
    takeRecords() {
      return [];
    }
  } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= (query: string) =>
    ({
      matches: false,
      media: query,
      addEventListener() {},
      removeEventListener() {},
    }) as unknown as MediaQueryList;
  Element.prototype.scrollIntoView ??= () => {};
  HTMLElement.prototype.hidePopover ??= () => {};
});

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  document.body.replaceChildren();
  // Forget a filter held for the page while storage was refused.
  resetFileFilter();
  localStorage.clear();
  layout.howItWorks = "one_page";
});

let search = new URLSearchParams();
/** How the address was last written: in place of the history entry or not. */
let lastWrite: { replace?: boolean } | undefined;

function Host({ initial = "", children }: { initial?: string; children: ReactNode }) {
  const [state, setState] = useState(() => new URLSearchParams(initial));
  search = state;
  const update = (change: SearchUpdate, options?: { replace?: boolean }) =>
    setState((value) => {
      lastWrite = options;
      const next = change(new URLSearchParams(value));
      search = next;
      return next;
    });
  navigate = (query) => setState(new URLSearchParams(query));
  return <UrlStateProvider value={{ search: state, update }}>{children}</UrlStateProvider>;
}
/** Takes the page to another address, as a link followed on it does. */
let navigate: (query: string) => void = () => {};

let steps: { current: ReviewSteps | null } = { current: null };

function Page({
  document,
  sidePaneKey,
}: {
  document: ReviewDocument;
  sidePaneKey?: "]" | "Control+]";
}) {
  const places = useViewPlaces();
  steps = { current: null };
  return (
    <ReviewViewer document={document} places={places} steps={steps} sidePaneKey={sidePaneKey} />
  );
}

async function render(node: ReactNode) {
  const container = window.document.createElement("div");
  window.document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(node));
  return container;
}

const page = (initial = "", document = review1303()) =>
  render(
    <Host initial={initial}>
      <Page document={document} />
    </Host>,
  );

const pane = (container: HTMLElement) => container.querySelector<HTMLElement>("#review-section")!;
const rail = (container: HTMLElement) => container.querySelector<HTMLElement>("#review-rail")!;
/** The rail's rows that open the review pane, in order. */
const railRows = (container: HTMLElement) => [
  ...rail(container).querySelectorAll<HTMLButtonElement>('button[aria-controls~="review-section"]'),
];
const rowLabel = (row: HTMLElement) =>
  row.querySelector("span[title]")?.getAttribute("title") ?? row.textContent ?? "";
const railRow = (container: HTMLElement, name: string) =>
  railRows(container).find((each) => rowLabel(each) === name)!;
/** The review pane's body: the place the address names. */
const panel = (container: HTMLElement) => pane(container);
/** On How it works, one page of every part: the part the address names,
 *  which is the one being read. */
const reading = (container: HTMLElement) =>
  pane(container).querySelector<HTMLElement>("article[data-part][data-reading]")!;
const button = (scope: HTMLElement, text: string) =>
  [...scope.querySelectorAll<HTMLButtonElement>("button")].find((each) =>
    each.textContent?.includes(text),
  )!;
const click = (element: HTMLElement) => act(async () => element.click());

describe("the review page's rail", () => {
  it("lists Overview, How it works with its sections, and Files changed, and keeps the place in the address", async () => {
    const container = await page();
    expect(railRows(container).map(rowLabel)).toEqual([
      "Overview",
      "How it works",
      "Where this fits",
      "Pairing",
      "Relay connection",
      "Encryption",
      "Requests",
      "What a phone can do",
      "Daemon lifecycle",
      "Dependencies",
      "Files changed",
    ]);
    // No tabs above the pane.
    expect(pane(container).querySelector('[role="tablist"][aria-label="Review"]')).toBeNull();
    expect(railRow(container, "Overview").getAttribute("aria-pressed")).toBe("true");
    await click(railRow(container, "How it works"));
    // The group opens its first real section, never Where this fits.
    expect(search.get("pane")).toBe("section");
    expect(search.get("section")).toBe("sec_pairing");
    expect(railRow(container, "Pairing").getAttribute("aria-pressed")).toBe("true");
    expect(railRow(container, "How it works").getAttribute("aria-pressed")).toBe("false");
    await click(railRow(container, "Files changed"));
    expect(search.get("pane")).toBe("tile");
    expect(search.get("tile")).toBe("code");
    expect(railRow(container, "Files changed").getAttribute("aria-pressed")).toBe("true");
    await click(railRow(container, "Requests"));
    expect(search.get("section")).toBe("sec_requests");
  });

  it("marks each section's level on its row and lists the routine ones under their own label", async () => {
    const container = await page();
    const level = (name: string) =>
      railRow(container, name).querySelector("[data-rail-level]")?.getAttribute("data-rail-level");
    expect(level("What a phone can do")).toBe("4");
    expect(level("Pairing")).toBe("3");
    // Where this fits is not rated, and neither is a mechanical section.
    expect(level("Where this fits")).toBeUndefined();
    expect(level("Dependencies")).toBeUndefined();
    const described = railRow(container, "What a phone can do").getAttribute("aria-describedby")!;
    expect(container.ownerDocument.getElementById(described)?.textContent).toBe(
      "Level 4 of 5: Sensitive or broad impact",
    );
    // One label, right above the first routine section.
    const labels = [...rail(container).querySelectorAll("[data-rail-group]")];
    expect(labels.map((each) => each.textContent)).toEqual(["Low risk"]);
    expect(labels[0]!.parentElement!.contains(railRow(container, "Dependencies"))).toBe(true);
  });

  it("ticks a section once the reader has stayed on it and left, and remembers it", async () => {
    const now = vi.spyOn(Date, "now");
    try {
      now.mockReturnValue(1_000_000);
      const container = await page("pane=section&section=sec_pairing");
      const ticked = (name: string) =>
        railRow(container, name).querySelector("[data-rail-read]") !== null;
      // Stepping straight past a section does not tick it.
      await click(railRow(container, "Relay connection"));
      expect(ticked("Pairing")).toBe(false);
      // Staying on one and then moving on does.
      now.mockReturnValue(1_000_000 + READ_AFTER_MS);
      await click(railRow(container, "Overview"));
      expect(ticked("Relay connection")).toBe(true);
      expect(ticked("Pairing")).toBe(false);
      const described = railRow(container, "Relay connection").getAttribute("aria-describedby")!;
      expect(container.ownerDocument.getElementById(described)?.textContent).toMatch(/\. Read$/);
      expect(parseReadMarks(localStorage.getItem(READ_MARKS_KEY))).toEqual({
        [readMarksKey(review1303())]: ["sec_relay"],
      });
      // The tick is there on the next visit to the page.
      act(() => root?.unmount());
      root = null;
      document.body.replaceChildren();
      const again = await page();
      expect(railRow(again, "Relay connection").querySelector("[data-rail-read]")).not.toBeNull();
    } finally {
      now.mockRestore();
    }
  });

  it("ticks the section the reader is on when the window closes or reloads", async () => {
    const now = vi.spyOn(Date, "now");
    try {
      now.mockReturnValue(1_000_000);
      const container = await page("pane=section&section=sec_pairing");
      // Too soon to count.
      await act(async () => void window.dispatchEvent(new Event("pagehide")));
      expect(localStorage.getItem(READ_MARKS_KEY)).toBeNull();
      now.mockReturnValue(1_000_000 + READ_AFTER_MS);
      await act(async () => void window.dispatchEvent(new Event("pagehide")));
      expect(parseReadMarks(localStorage.getItem(READ_MARKS_KEY))).toEqual({
        [readMarksKey(review1303())]: ["sec_pairing"],
      });
      expect(railRow(container, "Pairing").querySelector("[data-rail-read]")).not.toBeNull();
    } finally {
      now.mockRestore();
    }
  });

  it("counts the changed files on its row, with no disclosure on it", async () => {
    const container = await page();
    const row = railRow(container, "Files changed");
    expect(row.getAttribute("aria-expanded")).toBeNull();
    expect(row.textContent).toMatch(/\d+$/);
    expect(rail(container).querySelector("#review-files")).toBeNull();
  });

  it("opens where the address says, so a reload or a link lands there", async () => {
    const container = await page(
      "pane=tile&tile=code&tile_item=oss%2Finternal%2Fremote%2Frelay.go",
    );
    expect(railRow(container, "Files changed").getAttribute("aria-pressed")).toBe("true");
    expect(panel(container).querySelector("#review-view-file")?.getAttribute("aria-label")).toBe(
      "oss/internal/remote/relay.go",
    );
  });
});

describe("the rail's plain rows", () => {
  function WithGroups({ document }: { document: ReviewDocument }) {
    const places = useViewPlaces();
    return (
      <ReviewViewer
        document={document}
        places={places}
        sessions={{
          state: {
            status: "ready",
            items: [{ id: "ses_a", label: "Session a", indicator: "live" }],
          },
          indicator: "live",
          renderPane: (id) => <p>Session pane {id ?? "all"}</p>,
        }}
        commits={{
          state: { status: "ready", items: [{ id: "c0ffee", label: "Commit a" }] },
          renderPane: (id) => <p>Commit pane {id ?? "all"}</p>,
        }}
        decisions={{ count: 3, renderPane: () => <p>Decisions pane</p> }}
      />
    );
  }
  const grouped = (initial = "") =>
    render(
      <Host initial={initial}>
        <WithGroups document={review1303()} />
      </Host>,
    );

  it("lists Files changed, Decisions, Sessions and Commits after the sections, none folding open", async () => {
    const container = await grouped();
    expect(railRows(container).map(rowLabel).slice(-4)).toEqual([
      "Files changed",
      "Decisions",
      "Sessions",
      "Commits",
    ]);
    for (const name of ["Files changed", "Decisions", "Sessions", "Commits"])
      expect(railRow(container, name).getAttribute("aria-expanded")).toBeNull();
    expect(railRow(container, "Sessions").textContent).toBe("Sessions1");
    expect(rail(container).querySelector('[role="img"][aria-label="In progress"]')).not.toBeNull();
  });

  it("opens a pane from a row and leaves the Overview unmarked there", async () => {
    const container = await grouped();
    await click(railRow(container, "Sessions"));
    expect(search.get("pane")).toBe("sessions");
    expect(pane(container).textContent).toContain("Session pane all");
    expect(railRow(container, "Sessions").getAttribute("aria-pressed")).toBe("true");
    expect(railRow(container, "Overview").getAttribute("aria-pressed")).toBe("false");
    await click(railRow(container, "Commits"));
    expect(pane(container).textContent).toContain("Commit pane all");
    expect(railRow(container, "Commits").getAttribute("aria-pressed")).toBe("true");
  });

  it("keeps the group's row marked on one of its items", async () => {
    const container = await grouped("pane=session&session=ses_a");
    expect(railRow(container, "Sessions").getAttribute("aria-pressed")).toBe("true");
    expect(railRow(container, "Overview").getAttribute("aria-pressed")).toBe("false");
  });
});

describe("the Overview", () => {
  it("reads in its fixed order", async () => {
    const container = await page();
    const view = panel(container);
    const text = view.textContent ?? "";
    const order = [
      "A paired phone can now reach the daemon",
      // What to decide: the verdict first, then what to check, then why.
      "Look first",
      "Approve into the mobile branch once you've decided on Always allow.",
      "Before merging",
      "This adds a network entry point to the daemon",
      "How a phone reaches the daemon",
      "What was asked",
    ].map((part) => text.indexOf(part));
    expect(order.every((at) => at >= 0)).toBe(true);
    expect(order).toEqual(order.toSorted((a, b) => a - b));
    expect(view.querySelector('[aria-label="Risk"]')?.textContent).toContain("4 of 5");
    // What to check is part of the same card as the verdict and the score.
    expect(view.querySelector('[aria-label="Risk"] [aria-label="Check these"]')).not.toBeNull();
    // No check callouts and no line counts.
    for (const gone of ["Verify", "Fixed later", "Follow-up", "lines"])
      expect(text).not.toContain(gone);
  });

  it("links each verdict point to its section", async () => {
    const container = await page();
    const checks = panel(container).querySelector<HTMLElement>('[aria-label="Check these"]')!;
    const points = [...checks.querySelectorAll<HTMLElement>('li[data-check="point"]')];
    expect(points).toHaveLength(2);
    await click(button(points[0]!, "What a phone can do"));
    expect(search.get("section")).toBe("sec_allowlist");
    expect(railRow(container, "What a phone can do").getAttribute("aria-pressed")).toBe("true");
  });

  it("lists the open risks above low under the verdict's points, each opening its section at the risk", async () => {
    const container = await page();
    const view = panel(container);
    const { risks, low } = decisionChecks(REVIEW_1303);
    expect(risks.length).toBeGreaterThan(0);
    const rows = [
      ...view.querySelectorAll<HTMLElement>('[aria-label="Check these"] li[data-check="risk"]'),
    ];
    expect(rows).toHaveLength(risks.length);
    // The low ones wait folded under their count.
    const fold = view.querySelector<HTMLDetailsElement>("details[data-check-low]");
    if (low.length > 0) {
      expect(fold?.open).toBe(false);
      expect(fold?.querySelector("summary")?.textContent).toContain(`${low.length} low risk`);
      expect(fold?.querySelectorAll('li[data-check="risk"]')).toHaveLength(low.length);
    } else expect(fold).toBeNull();
    await click(rows[0]!.querySelector<HTMLElement>("button")!);
    expect(search.get("pane")).toBe("risk");
    const title = REVIEW_1303.sections.find((each) => each.id === risks[0]!.section)!.title;
    expect(railRow(container, title).getAttribute("aria-pressed")).toBe("true");
  });

  it("offers Add as comment on a risk, starting the comment on the risk with its text", async () => {
    const started = vi.fn();
    const commentAt = vi.fn((_at: Element) => started);
    const container = await render(
      <Host>
        <TileHostContext.Provider value={{ draft: false, commentAt }}>
          <Page document={review1303()} />
        </TileHostContext.Provider>
      </Host>,
    );
    const { risks } = decisionChecks(REVIEW_1303);
    const row = panel(container).querySelector<HTMLElement>(
      '[aria-label="Check these"] li[data-check="risk"]',
    )!;
    expect(row.dataset.commentRisk).toBe(risks[0]!.risk.id);
    await click(row.querySelector<HTMLElement>('button[aria-label^="Actions for"]')!);
    const add = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
      (each) => each.textContent === "Add as comment",
    )!;
    await click(add);
    expect(commentAt).toHaveBeenCalledWith(row);
    expect(started).toHaveBeenCalledWith(risks[0]!.risk.text);
  });

  it("offers no row menu where the page takes no comment", async () => {
    const container = await page();
    const checks = panel(container).querySelector<HTMLElement>('[aria-label="Check these"]')!;
    expect(checks.querySelector('button[aria-label^="Actions for"]')).toBeNull();
  });

  it("shows the verdict's line when it has no points, and a safe one by its name", async () => {
    const safe: ReviewV2 = {
      ...REVIEW_1303,
      summary: {
        ...REVIEW_1303.summary,
        verdict: { decision: "approve", text: "Safe to merge as it is.", points: [] },
      },
    };
    const container = await page("", review1303(safe));
    const card = panel(container).querySelector<HTMLElement>('[aria-label="Risk"]')!;
    expect(card.textContent).toContain("Safe to merge");
    expect(card.querySelector("[data-verdict]")?.textContent).toBe("Safe to merge as it is.");
    expect(card.querySelector('li[data-check="point"]')).toBeNull();
  });

  it("lists the steps after merging first, counted beside the verdict, each with what to do and where", async () => {
    const withSteps: ReviewV2 = {
      ...REVIEW_1303,
      summary: {
        ...REVIEW_1303.summary,
        verdict: {
          decision: "approve",
          text: "Safe to merge, then two setup steps.",
          points: [
            { text: "Merge the relay first." },
            {
              text: "Add the repository secret",
              when: "after",
              detail: "`RELAY_TOKEN`; until then pairing fails.",
              link: {
                label: "Actions secrets",
                url: "https://github.com/acme/demo/settings/secrets/actions",
              },
            },
            {
              text: "Start one run by hand",
              when: "after",
              link: { label: "Elsewhere", url: "https://evil.example/acme/demo" },
            },
          ],
        },
      },
    };
    const container = await page("", review1303(withSteps));
    const card = panel(container).querySelector<HTMLElement>('[aria-label="Risk"]')!;
    expect(card.textContent).toContain("2 steps after merging");
    const rows = [...card.querySelectorAll<HTMLElement>("li[data-check]")];
    expect(rows.slice(0, 2).map((row) => row.dataset.check)).toEqual(["after", "point"]);
    // The steps are one group under one label.
    expect(rows[0]!.textContent?.match(/After merging/g)).toHaveLength(1);
    const steps = [...rows[0]!.querySelectorAll<HTMLElement>("li[data-step]")];
    expect(steps).toHaveLength(2);
    expect(steps[0]!.textContent).toContain("Add the repository secret");
    expect(steps[0]!.querySelector("code")?.textContent).toBe("RELAY_TOKEN");
    expect(steps[0]!.querySelector("input[type=checkbox]")).not.toBeNull();
    expect(steps[0]!.querySelector("a")?.getAttribute("href")).toBe(
      "https://github.com/acme/demo/settings/secrets/actions",
    );
    // A link outside the pull request's repository is not shown.
    expect(steps[1]!.querySelector("a")).toBeNull();
    expect(rows[1]!.textContent).toContain("Before merging");
  });

  it("says what was asked against what the pull request does, linking the prompt", async () => {
    const container = await page();
    const asked = panel(container).querySelector<HTMLElement>('[aria-label="What was asked"]')!;
    expect(asked.textContent).toContain("Review on the phone");
    expect(asked.textContent).toContain("The relay sees only ciphertext and token hashes.");
    const link = asked.querySelector("a")!;
    const query = new URLSearchParams(link.getAttribute("href")!.slice(1));
    expect([query.get("pane"), query.get("session"), query.get("turn")]).toEqual([
      "session",
      "ses_mobile",
      "1",
    ]);
  });

  it("falls back to the review alone without overview parts or tiles", async () => {
    const bare: ReviewV2 = {
      ...REVIEW_1303,
      summary: { ...REVIEW_1303.summary, verdict: null, risk_why: "" },
      overview: { screenshots: [], videos: [], diagram: null, intent: [] },
      tiles: [],
    };
    const container = await page("", review1303(bare));
    const view = panel(container);
    expect(view.querySelector("[data-verdict]")).toBeNull();
    expect(view.querySelector('li[data-check="point"]')).toBeNull();
    expect(view.querySelector('[aria-label="Risk"]')?.textContent).toContain(
      "Phones can approve pull requests and answer agents through a third-party relay.",
    );
    expect(view.querySelector('[role="figure"]')).toBeNull();
    expect(view.querySelector('[aria-label="What was asked"]')?.textContent).toContain(
      "allows to review on mobile",
    );
  });
});

describe("How it works", () => {
  it("lists Where this fits first and shows the section read", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    const view = panel(container);
    // The sections are the rail's, not a list inside the pane.
    expect(view.querySelector('nav[aria-label="Sections"]')).toBeNull();
    expect(railRows(container).map(rowLabel)).toContain("Where this fits");
    expect(railRow(container, "What a phone can do").getAttribute("aria-pressed")).toBe("true");
    const body = reading(container);
    expect(body.querySelector("h2")?.textContent).toBe("What a phone can do");
    expect(body.textContent).toContain("lists 37 routes by method and exact path");
    // Its tiles, each titled, then its behaviour and its risks; its code is
    // in its Code view, not under them.
    expect(
      [...body.querySelectorAll('[role="figure"] h3')].map((each) => each.textContent),
    ).toEqual([
      "What a phone can reach",
      "What Always allow changes",
      "Interface changes",
      "The writes a phone may make",
    ]);
    const parts = [...body.querySelectorAll("section[aria-label]")].map((each) =>
      each.getAttribute("aria-label"),
    );
    expect(parts).toContain("Risks");
    expect(parts).not.toContain("What it does");
    expect(parts).not.toContain("Code");
    // The only diff is the code tile's excerpt.
    expect(
      [...body.querySelectorAll("article[data-excerpt]")].map(
        (diff) => diff.closest<HTMLElement>("[data-tile]")?.dataset.tile,
      ),
    ).toEqual(["code_remote_routes"]);
    expect(body.querySelector('[data-block="points"]')?.textContent).toContain("Deny by default");
    expect(body.querySelector('[aria-label="Risks"]')?.textContent).toContain("High");
    expect(body.textContent).not.toContain("Decide");
  });

  it("draws Where this fits from the context, its files opening the Code tab", async () => {
    const container = await page("pane=section&section=context");
    const body = reading(container);
    expect(body.querySelector("h2")?.textContent).toBe("Where this fits");
    expect(body.textContent).toContain("Phones don't get a new API.");
    expect(body.querySelector('[role="figure"] h3')?.textContent).toBe(
      "Where the transport sits in the daemon",
    );
    // Each part is a stop of j and k, washed while they are on it, and the
    // stops run on into the sections below.
    const parts = [...body.querySelectorAll<HTMLElement>("[data-review-block][data-context-part]")];
    expect(parts.map((each) => each.dataset.contextPart)).toEqual(
      Object.keys(REVIEW_1303.context!).filter(
        (key) => REVIEW_1303.context![key as keyof typeof REVIEW_1303.context],
      ),
    );
    for (const part of parts) expect(part.className).toContain("data-[review-block-active]:bg-");
    // baum.review/2's context names files, not symbols.
    await click(button(body, "remote.go"));
    expect(search.get("tile")).toBe("code");
    expect(search.get("tile_item")).toBe("oss/internal/uiserver/remote.go");
  });

  it("opens a risk's section from a link to the risk", async () => {
    const container = await page("pane=risk&risk_section=sec_allowlist&risk_id=rsk_always_allow");
    const body = reading(container);
    expect(body.querySelector("h2")?.textContent).toBe("What a phone can do");
    expect(body.querySelector("#sec_allowlist-rsk_always_allow")).not.toBeNull();
  });
});

describe("How it works as one page", () => {
  /** A frame, for what waits for the next one (a jump, the spy). */
  const frame = () =>
    act(async () => {
      await new Promise((done) => requestAnimationFrame(() => done(undefined)));
    });
  const parts = (container: HTMLElement) =>
    [...pane(container).querySelectorAll<HTMLElement>("article[data-part]")].map(
      (each) => each.dataset.part,
    );
  let scrolled: ReturnType<typeof vi.fn>;
  let reduced: ReturnType<typeof vi.spyOn>;
  beforeEach(() => {
    scrolled = vi.fn();
    Element.prototype.scrollTo = scrolled as unknown as typeof Element.prototype.scrollTo;
    // At once, so a jump scrolls on its frame.
    reduced = vi.spyOn(window, "matchMedia").mockImplementation(
      (query: string) =>
        ({
          matches: query.includes("reduce"),
          media: query,
          addEventListener() {},
          removeEventListener() {},
        }) as unknown as MediaQueryList,
    );
  });
  afterEach(() => {
    delete (Element.prototype as { scrollTo?: unknown }).scrollTo;
    reduced.mockRestore();
  });

  it("keeps a page per section unless the reader chose one scrolling page", async () => {
    layout.howItWorks = "pages";
    const container = await page("pane=section&section=sec_relay");
    // No one page: the pane holds the one section the address names.
    expect(pane(container).querySelector("article[data-part]")).toBeNull();
    const section = pane(container).querySelector<HTMLElement>("#review-view-section")!;
    expect(section.querySelector("h2")?.textContent).toBe("Relay connection");
    expect(section.textContent).not.toContain("What a phone can do");
    // A rail row swaps the page for its section.
    await click(railRow(container, "What a phone can do"));
    expect(search.get("section")).toBe("sec_allowlist");
    const next = pane(container).querySelector<HTMLElement>("#review-view-section")!;
    expect(next.querySelector("h2")?.textContent).toBe("What a phone can do");
    expect(next.textContent).not.toContain("Relay connection");
  });

  it("draws Where this fits and every section in the rail's order, each with its title", async () => {
    const container = await page("pane=section&section=sec_relay");
    const rows = railRows(container)
      .map(rowLabel)
      .filter((label) => !["Overview", "How it works", "Files changed"].includes(label));
    const articles = [...pane(container).querySelectorAll<HTMLElement>("article[data-part]")];
    expect(articles.map((each) => each.getAttribute("aria-label"))).toEqual(rows);
    expect(parts(container)[0]).toBe("context");
    // Each part is drawn as its own page draws it: its title, and a section's
    // level and views.
    expect(articles.map((each) => each.querySelector("h2")?.textContent)).toEqual(rows);
    const allowlist = articles.find((each) => each.dataset.part === "sec_allowlist")!;
    expect(allowlist.querySelector('[role="tablist"][aria-label="Section views"]')).not.toBeNull();
    // The one the address names is the one being read.
    expect(reading(container).dataset.part).toBe("sec_relay");
    expect(reading(container).getAttribute("aria-current")).toBe("location");
  });

  it("scrolls to a section from its rail row and the keys, keeping the page", async () => {
    const container = await page("pane=section&section=sec_pairing");
    const document = pane(container).querySelector("[data-how-it-works]");
    scrolled.mockClear();
    await click(railRow(container, "Requests"));
    await frame();
    // The same page, not another one in its place, scrolled to the section.
    expect(pane(container).querySelector("[data-how-it-works]")).toBe(document);
    expect(search.get("section")).toBe("sec_requests");
    expect(reading(container).dataset.part).toBe("sec_requests");
    expect(railRow(container, "Requests").getAttribute("aria-pressed")).toBe("true");
    expect(scrolled).toHaveBeenCalled();
    // Shift+J and Shift+K go to the next and previous section the same way.
    scrolled.mockClear();
    await act(async () => steps.current?.rail?.next?.go());
    await frame();
    expect(search.get("section")).toBe("sec_allowlist");
    expect(pane(container).querySelector("[data-how-it-works]")).toBe(document);
    expect(scrolled).toHaveBeenCalled();
    // A row already being read scrolls back to its top too.
    scrolled.mockClear();
    await click(railRow(container, "What a phone can do"));
    await frame();
    expect(scrolled).toHaveBeenCalled();
  });

  it("keeps each section's view to itself, the address carrying the one read", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    await click(viewTab(container, "Tests"));
    expect(search.get("section_view")).toBe("tests");
    expect(lastWrite?.replace).toBe(true);
    const relay = pane(container).querySelector<HTMLElement>('article[data-part="sec_relay"]')!;
    expect(
      relay
        .querySelector('[role="tab"][aria-selected="true"]')
        ?.textContent?.startsWith("Overview"),
    ).toBe(true);
  });

  it("shows a section's Overview for a link to one of its items, whatever view it was left on", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    const allowlist = () =>
      pane(container).querySelector<HTMLElement>('article[data-part="sec_allowlist"]')!;
    const shown = () =>
      allowlist().querySelector('[role="tab"][aria-selected="true"]')?.textContent ?? "";
    await click(viewTab(container, "Tests"));
    expect(shown().startsWith("Tests")).toBe(true);
    // The reader goes on to another section and follows a link to a risk of
    // this one: the risk is in its Overview, which shows again.
    await act(async () => navigate("pane=section&section=sec_relay"));
    expect(shown().startsWith("Tests")).toBe(true);
    await act(async () =>
      navigate("pane=risk&risk_section=sec_allowlist&risk_id=rsk_always_allow"),
    );
    await frame();
    expect(shown().startsWith("Overview")).toBe(true);
    expect(window.document.getElementById("sec_allowlist-rsk_always_allow")).not.toBeNull();
  });

  it("names the section being read in the address as the page scrolls, and ticks the one left", async () => {
    const now = vi.spyOn(Date, "now");
    const box = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect");
    const page_ = window.document.documentElement;
    Object.defineProperty(page_, "scrollHeight", { configurable: true, value: 20_000 });
    Object.defineProperty(page_, "clientHeight", { configurable: true, value: 900 });
    let scrollTop = 0;
    Object.defineProperty(page_, "scrollTop", { configurable: true, get: () => scrollTop });
    let order: (string | undefined)[] = [];
    // Each part 800 high, Pairing at the top before any scrolling.
    box.mockImplementation(function (this: HTMLElement) {
      const part = this.dataset.part;
      const at = part ? (order.indexOf(part) - order.indexOf("sec_pairing")) * 800 - scrollTop : 0;
      return { top: at, bottom: at + 800, left: 0, right: 0, height: 800, width: 0 } as DOMRect;
    });
    try {
      now.mockReturnValue(1_000_000);
      const container = await page("pane=section&section=sec_pairing");
      order = parts(container);
      // Landed on Pairing.
      await frame();
      scrolled.mockClear();
      now.mockReturnValue(1_000_000 + READ_AFTER_MS);
      // The reader scrolls on (by any means: nothing but the scroll says so)
      // until the part after Pairing has just reached the top.
      scrollTop = 820;
      await act(async () => void window.dispatchEvent(new Event("scroll")));
      await frame();
      expect(search.get("section")).toBe("sec_relay");
      // In place of the history entry, and without scrolling the page back.
      expect(lastWrite?.replace).toBe(true);
      expect(scrolled).not.toHaveBeenCalled();
      expect(reading(container).dataset.part).toBe("sec_relay");
      expect(railRow(container, "Relay connection").getAttribute("aria-pressed")).toBe("true");
      // Pairing was read long enough and left: its row is ticked.
      expect(railRow(container, "Pairing").querySelector("[data-rail-read]")).not.toBeNull();
      expect(railRow(container, "Relay connection").querySelector("[data-rail-read]")).toBeNull();
    } finally {
      now.mockRestore();
      box.mockRestore();
      delete (page_ as { scrollHeight?: number }).scrollHeight;
      delete (page_ as { clientHeight?: number }).clientHeight;
      delete (page_ as { scrollTop?: number }).scrollTop;
    }
  });
});

describe("Where this fits with a host that reads repository files", () => {
  const files = {
    source: "api/file?pr=1303",
    media: "api/media?pr=1303",
    href: (path: string) => `https://github.com/baum-ai/baum/blob/head/${path}`,
  };
  const filePage = (initial: string) =>
    render(
      <Host initial={initial}>
        <RepositoryFileSourceContext.Provider value={() => files}>
          {/* The app's key for its sidebar, which leaves ] to the column. */}
          <Page document={review1303()} sidePaneKey="Control+]" />
        </RepositoryFileSourceContext.Provider>
      </Host>,
    );
  const asked = () => vi.mocked(fetch).mock.calls.map(([url]) => decodeURIComponent(String(url)));
  let width = 0;

  beforeAll(() => {
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", {
      configurable: true,
      value() {
        this.open = true;
      },
    });
    Object.defineProperty(HTMLElement.prototype, "clientWidth", {
      configurable: true,
      get: () => width,
    });
  });
  afterAll(() => {
    // jsdom's own getter is on Element.
    delete (HTMLElement.prototype as { clientWidth?: number }).clientWidth;
  });
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn((url: string) => {
        const path = new URL(url, "http://app").searchParams.get("path")!;
        return Promise.resolve(
          Response.json({ path, content: `// ${path}\npackage x\n`, truncated: false }),
        );
      }),
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    width = 0;
  });

  it("opens a file whole in a dialog when the section is narrow, a changed one too", async () => {
    const container = await filePage("pane=section&section=context");
    const body = reading(container);
    expect(body.querySelector("[data-context-split]")).toBeNull();
    await click(button(body, "remote.go"));
    // Not its diff: the Code tab stays shut.
    expect(search.get("tile")).toBeNull();
    const dialog = container.querySelector("dialog")!;
    expect(dialog.querySelector("h2")?.textContent).toBe("oss/internal/uiserver/remote.go");
    expect(dialog.textContent).toContain("// oss/internal/uiserver/remote.go");
    expect(asked().map((url) => url.replace(/^.*\/api\//, "api/"))).toContain(
      "api/file?pr=1303&path=oss/internal/uiserver/remote.go",
    );
  });

  it("shows the file in a column beside the context when the section is wide", async () => {
    width = 2000;
    const container = await filePage("pane=section&section=context");
    const body = reading(container);
    // Folded at first, like a section's views.
    expect(body.querySelector("[data-context-file]")).toBeNull();
    await click(button(body, "daemon.go"));
    const column = body.querySelector<HTMLElement>("[data-context-file]")!;
    expect(column.textContent).toContain("oss/internal/cli/daemon.go");
    expect(column.textContent).toContain("// oss/internal/cli/daemon.go");
    expect(container.querySelector("dialog")).toBeNull();
    expect(button(body, "daemon.go").getAttribute("aria-pressed")).toBe("true");
    expect(button(body, "remote.go").getAttribute("aria-pressed")).toBe("false");
    await click(button(body, "remote.go"));
    expect(column.textContent).toContain("// oss/internal/uiserver/remote.go");
    expect(search.get("tile")).toBeNull();
    // ] folds it, and opens it again on the file it showed.
    await press("]");
    expect(body.querySelector("[data-context-file]")).toBeNull();
    await press("]");
    expect(body.querySelector("[data-context-file]")?.textContent).toContain(
      "oss/internal/uiserver/remote.go",
    );
  });
});

const views = (container: HTMLElement) => [
  ...(reading(container) ?? pane(container)).querySelectorAll<HTMLButtonElement>(
    '[role="tablist"][aria-label="Section views"] [role="tab"]',
  ),
];
const viewTab = (container: HTMLElement, label: string) =>
  views(container).find((each) => each.textContent?.startsWith(label))!;
const viewPanel = (container: HTMLElement) =>
  reading(container).querySelector<HTMLElement>(
    '[role="tabpanel"][id*="-views-panel-"]:not([hidden])',
  )!;

/** A key pressed on `target`, as a real key reaches the page. */
const press = (key: string, target: EventTarget = document.body) =>
  act(async () => {
    target.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  });

describe("a section's views", () => {
  it("shows every view with its count, disabled when the section has none", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    expect(
      views(container).map((each) => [
        each.textContent,
        each.disabled,
        each.getAttribute("aria-selected"),
      ]),
    ).toEqual([
      ["Overview", false, "true"],
      ["Code 1", false, "false"],
      ["Tests 1", false, "false"],
      ["Session 0", true, "false"],
      ["Docs 1", false, "false"],
    ]);
    // Where this fits has no views.
    await click(railRow(container, "Where this fits"));
    expect(views(container)).toEqual([]);
  });

  it("keeps the view in the address, and opens another section on its Overview", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    await click(viewTab(container, "Tests"));
    expect(search.get("section_view")).toBe("tests");
    expect(viewTab(container, "Tests").getAttribute("aria-selected")).toBe("true");
    expect(
      viewPanel(container).querySelector('[aria-label$=" diff"]')?.getAttribute("aria-label"),
    ).toBe("oss/internal/uiserver/remote_test.go diff");
    await click(railRow(container, "Relay connection"));
    expect(search.get("section")).toBe("sec_relay");
    expect(search.has("section_view")).toBe(false);
    expect(viewTab(container, "Overview").getAttribute("aria-selected")).toBe("true");
  });

  it("steps through the views with h and l, over the empty ones, unless the sidebar has the keys", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    const selected = () =>
      views(container).find((each) => each.getAttribute("aria-selected") === "true")?.textContent;
    await press("l");
    expect(selected()).toBe("Code 1");
    await press("l");
    expect(selected()).toBe("Tests 1");
    // Session has nothing, so l passes over it.
    await press("l");
    expect(selected()).toBe("Docs 1");
    await press("l");
    expect(selected()).toBe("Overview");
    await press("h");
    expect(selected()).toBe("Docs 1");
    // The right-hand sidebar keeps h and l for its own tabs.
    const aside = container.querySelector<HTMLElement>("#review-aside");
    expect(aside).not.toBeNull();
    await press("h", aside!);
    expect(selected()).toBe("Docs 1");
  });

  it("gives h and l to the compared version that has the focus, else to one that can step", async () => {
    const pressed: string[] = [];
    function Pane({ name, moves }: { name: string; moves: boolean }) {
      const ref = useRef<HTMLDivElement>(null);
      useSectionViewKeys((key) => {
        if (moves) pressed.push(`${name} ${key}`);
        return moves;
      }, ref);
      return (
        <div {...{ [COMPARED_PANE]: name }}>
          <div ref={ref}>
            <button type="button">{name}</button>
          </div>
        </div>
      );
    }
    const host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () =>
      root!.render(
        <>
          <Pane name="current" moves={false} />
          <Pane name="historical" moves />
        </>,
      ),
    );
    const [current, historical] = host.querySelectorAll("button");
    await press("l", historical!);
    // From the current pane the current section takes the key, and nothing
    // in the other pane moves.
    await press("h", current!);
    // From neither, the current section has nowhere to go: the other steps.
    await press("l");
    expect(pressed).toEqual(["historical l", "historical l"]);
    host.remove();
  });

  it("steps the side column's views without the Overview, round from either end", () => {
    const counts = { code: 2, tests: 0, session: 1, docs: 3 };
    const side = steppableViews(counts, false);
    expect(side).toEqual(["code", "session", "docs"]);
    expect(viewKeyStep("l", "docs", side)).toBe("code");
    expect(viewKeyStep("h", "code", side)).toBe("docs");
    expect(viewKeyStep("l", "code", side)).toBe("session");
    expect(viewKeyStep("j", "code", side)).toBeNull();
    expect(steppableViews(counts, true)[0]).toBe("overview");
  });

  it("opens on the view the address names, and on the Overview when it has nothing", async () => {
    const container = await page("pane=section&section=sec_allowlist&section_view=docs");
    expect(viewTab(container, "Docs").getAttribute("aria-selected")).toBe("true");
    expect(
      viewPanel(container).querySelector('[aria-label$=" diff"]')?.getAttribute("aria-label"),
    ).toBe("oss/SECURITY.md diff");
    act(() => root?.unmount());
    const empty = await page("pane=section&section=sec_allowlist&section_view=session");
    expect(viewTab(empty, "Overview").getAttribute("aria-selected")).toBe("true");
  });

  it("draws the section's code with nothing under its hunks, generated files folded at the end", async () => {
    const container = await page("pane=section&section=sec_allowlist&section_view=code");
    const code = viewPanel(container);
    expect(
      [...code.querySelectorAll('[aria-label$=" diff"]')].map((each) =>
        each.getAttribute("aria-label"),
      ),
    ).toEqual(["oss/internal/uiserver/remote.go diff"]);
    // The section's steps and risks are in its Overview, not repeated under the code.
    expect(code.textContent).not.toContain("Always allow");
    act(() => root?.unmount());
    const deps = await page("pane=section&section=sec_deps&section_view=code");
    const generated = viewPanel(deps);
    // Generated files open when they are all the section's code.
    expect(button(generated, "Generated").getAttribute("aria-expanded")).toBe("true");
    expect(generated.querySelector('[aria-label="oss/go.sum diff"]')).not.toBeNull();
  });

  it("heads each test file's diff with its tests and helpers, a row opening its line", async () => {
    const document = review1303();
    const hunk = document.index.hunks.find((each) => each.id === "h_remote_test")!;
    hunk.diff!.lines = [
      ...hunk.diff!.lines,
      { kind: "add", text: "func TestRemoteRoutesCoverLocalAPI(t *testing.T) {", new_line: 21 },
      { kind: "add", text: "}", new_line: 22 },
    ];
    const path = "oss/internal/uiserver/remote_test.go";
    const container = await page("pane=section&section=sec_allowlist&section_view=tests", document);
    const panel = viewPanel(container);
    expect(panel.querySelector('[aria-label="Test changes"]')?.textContent).toBe("Tests: 1 added");
    const file = panel.querySelector<HTMLElement>(`[aria-label="${path} diff"]`)!;
    // The list sits in the file's own diff, above its code.
    const tests = file.querySelector<HTMLElement>(`[aria-label="Tests in ${path}"]`)!;
    expect(tests.textContent).toContain("TestRemoteRoutesCoverLocalAPI");
    expect(tests.compareDocumentPosition(file.querySelector("table")!)).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING,
    );
    // What the file changes beside its tests is listed under them.
    expect(file.querySelector(`[aria-label="Helpers in ${path}"]`)?.textContent).toContain(
      "imports",
    );
    const original = Element.prototype.scrollIntoView;
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    try {
      await click(button(tests, "TestRemoteRoutesCoverLocalAPI"));
      const row = scroll.mock.contexts[0] as HTMLElement;
      expect(row.closest(`[aria-label="${path} diff"]`)).not.toBeNull();
      expect(row.dataset.newLine).toBe("21");
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("folds a file's long list of tests to its first few", async () => {
    const document = review1303();
    const hunk = document.index.hunks.find((each) => each.id === "h_remote_test")!;
    hunk.diff!.lines = [
      ...hunk.diff!.lines,
      ...Array.from({ length: 10 }, (_, at) => [
        { kind: "add" as const, text: `func TestCase${at}(t *testing.T) {`, new_line: 21 + at * 2 },
        { kind: "add" as const, text: "}", new_line: 22 + at * 2 },
      ]).flat(),
    ];
    const path = "oss/internal/uiserver/remote_test.go";
    const container = await page("pane=section&section=sec_allowlist&section_view=tests", document);
    const rows = () =>
      viewPanel(container).querySelectorAll(`[aria-label="Tests in ${path}"] li`).length;
    expect(rows()).toBe(5);
    await click(button(viewPanel(container), "Show 5 more tests"));
    expect(rows()).toBe(10);
  });

  it("quotes the prompts and events the section cites, linking to their turns", async () => {
    const container = await page("pane=section&section=sec_relay");
    expect(viewTab(container, "Session").textContent).toBe("Session 2");
    await click(viewTab(container, "Session"));
    expect(search.get("section_view")).toBe("session");
    const quotes = [...viewPanel(container).querySelectorAll<HTMLElement>("[data-quote]")];
    expect(quotes.map((quote) => quote.dataset.quote)).toEqual(["prompt", "event"]);
    expect(quotes[0]?.querySelector("blockquote")?.textContent).toBe(
      "use an encrypted relay that we run",
    );
    expect(quotes[0]?.textContent).toContain("Person");
    expect(quotes[1]?.textContent).toContain("Claude");
    const links = quotes.map((quote) => new URLSearchParams(quote.querySelector("a")!.search));
    expect(links.map((link) => [link.get("session"), link.get("turn")])).toEqual([
      ["ses_mobile", "2"],
      ["ses_mobile", "2"],
    ]);
  });
});

describe("Code", () => {
  const filterButton = (container: HTMLElement) =>
    panel(container).querySelector<HTMLElement>('summary[aria-label^="Filter files"]')!;
  const choice = (container: HTMLElement, name: string) =>
    [...panel(container).querySelectorAll<HTMLElement>('[role="menuitemcheckbox"]')].find(
      (each) => each.querySelector(".filter-menu-label")?.textContent === name,
    )!;
  const fileRows = (container: HTMLElement) =>
    [...filesNav(container).querySelectorAll<HTMLElement>("li[title]")].map((each) => each.title);
  const filesNav = (container: HTMLElement) =>
    panel(container).querySelector<HTMLElement>('nav[aria-label="Changed files"]')!;
  const directories = (container: HTMLElement) =>
    [...filesNav(container).querySelectorAll<HTMLElement>("button[aria-expanded]")].map(
      (each) => each.textContent,
    );

  it("lists the files as a tree, with a filter beside the search", async () => {
    const container = await page("pane=tile&tile=code");
    expect(directories(container)).toEqual(["oss", "internal", "cli", "remote", "uiserver"]);
    // Under a directory, files are listed by name alone.
    expect(filesNav(container).textContent).toContain("relay.go");
    expect(
      filesNav(container).querySelector('[title="oss/internal/remote/relay.go"]'),
    ).not.toBeNull();
    expect(panel(container).querySelector('[aria-label="Group files by"]')).toBeNull();
    expect(filterButton(container).getAttribute("aria-label")).toBe("Filter files");
    // It opens on the first file that is not generated.
    expect(panel(container).querySelector("#review-view-file")?.getAttribute("aria-label")).toBe(
      "oss/internal/uiserver/remote.go",
    );
  });

  it("leaves out a kind of file, and remembers it for the next page", async () => {
    const container = await page("pane=tile&tile=code");
    const all = fileRows(container);
    expect(all.some((path) => path.endsWith("_test.go"))).toBe(true);
    await click(filterButton(container));
    expect(choice(container, "Tests").getAttribute("aria-checked")).toBe("true");
    await click(choice(container, "Tests"));
    expect(choice(container, "Tests").getAttribute("aria-checked")).toBe("false");
    const kept = fileRows(container);
    expect(kept.some((path) => path.endsWith("_test.go"))).toBe(false);
    expect(filterButton(container).getAttribute("aria-label")).toBe(
      `Filter files, ${kept.length} of ${all.length} shown`,
    );
    expect(localStorage.getItem("baum.review.hiddenFileKinds")).toBe('["Tests"]');
    act(() => root?.unmount());
    const again = await page("pane=tile&tile=code");
    expect(fileRows(again)).toEqual(kept);
    // The next page says what the remembered filter leaves out, and shows it all.
    const hidden = [...again.querySelectorAll("nav p")].find((each) =>
      each.textContent?.includes("files hidden"),
    );
    expect(hidden?.textContent).toContain(
      `${all.length - kept.length} of ${all.length} files hidden`,
    );
    await click([...hidden!.querySelectorAll("button")].find((b) => b.textContent === "Show all")!);
    expect(fileRows(again)).toEqual(all);
    expect(document.activeElement?.getAttribute("placeholder")).toBe("Search files");
  });

  it("shows one section's files alone with Only, and every file again with Show all", async () => {
    const container = await page("pane=tile&tile=code");
    const all = fileRows(container);
    await click(filterButton(container));
    const relay = choice(container, "Relay connection");
    const count = Number(relay.querySelector(".filter-menu-count")?.textContent);
    await click(relay.querySelector<HTMLElement>("button")!);
    expect(fileRows(container)).toHaveLength(count);
    expect(choice(container, "Relay connection").getAttribute("aria-checked")).toBe("true");
    expect(choice(container, "Pairing").getAttribute("aria-checked")).toBe("false");
    await click(button(panel(container), "Show all"));
    expect(fileRows(container)).toEqual(all);
  });

  it("says when the filter leaves no file, with a way back", async () => {
    const container = await page("pane=tile&tile=code");
    await click(filterButton(container));
    for (const kind of ["Code", "Tests", "Docs", "Generated"]) {
      const row = choice(container, kind);
      if (row) await click(row);
    }
    expect(fileRows(container)).toEqual([]);
    expect(filesNav(container).textContent).toContain("No files match");
    await click(button(filesNav(container), "Show all files"));
    expect(fileRows(container).length).toBeGreaterThan(0);
  });

  it("keeps working where storage is refused", async () => {
    const getItem = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    try {
      const container = await page("pane=tile&tile=code");
      await click(filterButton(container));
      await click(choice(container, "Tests"));
      expect(fileRows(container).some((path) => path.endsWith("_test.go"))).toBe(false);
    } finally {
      getItem.mockRestore();
      setItem.mockRestore();
    }
  });

  it("names where a file is explained in its header, with nothing under its hunks", async () => {
    const container = await page(
      "pane=tile&tile=code&tile_item=oss%2Finternal%2Fuiserver%2Fremote.go",
    );
    const file = panel(container).querySelector<HTMLElement>("#review-view-file")!;
    // The diff's header names the file once, with where it is explained.
    expect(file.querySelector("h2")).toBeNull();
    expect(file.querySelector("article header")?.textContent).toContain("Explained in");
    expect(file.textContent).not.toContain("Deny by default");
    expect(file.textContent).not.toContain("Always allow");
    await click(button(file, "What a phone can do"));
    expect([search.get("pane"), search.get("section")]).toEqual(["section", "sec_allowlist"]);
  });

  it("says when a hunk's code isn't in the review", async () => {
    const container = await page(
      "pane=tile&tile=code&tile_item=oss%2Finternal%2Fremote%2Frelay.go",
    );
    expect(panel(container).textContent).toContain("1 change in this file isn't in the review.");
  });

  it("folds a generated file until asked", async () => {
    const container = await page("pane=tile&tile=code&tile_item=oss%2Fgo.sum");
    const file = panel(container).querySelector<HTMLElement>("#review-view-file")!;
    expect(file.textContent).toContain("This file is generated, so it's folded.");
    expect(file.querySelector("table")).toBeNull();
    await click(button(file, "Show the diff"));
    expect(file.querySelector("table")).not.toBeNull();
  });

  const type = (input: HTMLInputElement, value: string) =>
    act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  const press = (target: HTMLElement, key: string, init: KeyboardEventInit = {}) =>
    act(async () => {
      target.dispatchEvent(
        new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init }),
      );
    });
  const searchField = (container: HTMLElement) =>
    filesNav(container).querySelector<HTMLInputElement>(
      'input[aria-label="Search changed files"]',
    )!;

  it("folds and unfolds a directory of the tree, with the arrows on its row", async () => {
    const container = await page("pane=tile&tile=code&tile_item=oss%2FSECURITY.md");
    const nav = filesNav(container);
    const remote = button(nav, "remote");
    expect(remote.getAttribute("aria-expanded")).toBe("true");
    expect(nav.textContent).toContain("relay.go");
    await click(remote);
    expect(remote.getAttribute("aria-expanded")).toBe("false");
    expect(nav.textContent).not.toContain("relay.go");
    remote.focus();
    await press(remote, "ArrowRight");
    expect(remote.getAttribute("aria-expanded")).toBe("true");
    await press(remote, "ArrowRight");
    expect(window.document.activeElement?.textContent).toContain("devices.go");
    await press(window.document.activeElement as HTMLElement, "ArrowLeft");
    expect(window.document.activeElement).toBe(remote);
    await press(remote, "ArrowLeft");
    expect(remote.getAttribute("aria-expanded")).toBe("false");
  });

  it("narrows the tree to the files a search matches, and Enter opens one", async () => {
    const container = await page("pane=tile&tile=code");
    const nav = filesNav(container);
    await type(searchField(container), "remote relay");
    expect(nav.textContent).toContain("relay.go");
    expect(nav.textContent).not.toContain("devices.go");
    expect(directories(container)).toEqual(["oss/internal/remote"]);
    await press(searchField(container), "Enter");
    expect(search.get("tile_item")).toBe("oss/internal/remote/relay.go");
    await type(searchField(container), "zzz-nothing");
    expect(nav.textContent).toContain("No files match");
    await press(searchField(container), "Escape");
    expect(searchField(container).value).toBe("");
    expect(nav.textContent).toContain("devices.go");
  });

  it("clears the search with its button, the field keeping the focus", async () => {
    const container = await page("pane=tile&tile=code");
    const nav = filesNav(container);
    const clear = () => nav.querySelector<HTMLButtonElement>('button[aria-label="Clear search"]');
    expect(clear()).toBeNull();
    await type(searchField(container), "zzz-nothing");
    expect(nav.textContent).toContain("No files match");
    await click(clear()!);
    expect(searchField(container).value).toBe("");
    expect(window.document.activeElement).toBe(searchField(container));
    expect(nav.textContent).toContain("devices.go");
    expect(clear()).toBeNull();
  });

  it("moves through the matches with the arrows before Enter opens one", async () => {
    const container = await page("pane=tile&tile=code");
    await type(searchField(container), ".go");
    const first = filesNav(container).querySelector("[data-cursor]")?.textContent;
    await press(searchField(container), "ArrowDown");
    const second = filesNav(container).querySelector("[data-cursor]")?.textContent;
    expect(second).not.toBe(first);
    await press(searchField(container), "ArrowUp");
    expect(filesNav(container).querySelector("[data-cursor]")?.textContent).toBe(first);
  });

  it("lets the reader close the directory of the open file; the next file opened opens its own", async () => {
    const container = await page(
      "pane=tile&tile=code&tile_item=oss%2Finternal%2Fremote%2Frelay.go",
    );
    const nav = filesNav(container);
    const remote = button(nav, "remote");
    await click(remote);
    expect(remote.getAttribute("aria-expanded")).toBe("false");
    expect(nav.textContent).not.toContain("devices.go");
    // Another directory's fold is kept across a remount, and opening a file
    // in the closed one opens it.
    await click(button(nav, "uiserver"));
    act(() => root?.unmount());
    const again = await page("pane=tile&tile=code&tile_item=oss%2Finternal%2Fremote%2Frelay.go");
    expect(button(filesNav(again), "uiserver").getAttribute("aria-expanded")).toBe("false");
    // (Arriving on a file opens its directories, so its row is there.)
    await click(button(filesNav(again), "remote"));
    expect(button(filesNav(again), "remote").getAttribute("aria-expanded")).toBe("false");
    await click(button(filesNav(again), "uiserver"));
    await click(button(filesNav(again), "remote_test.go"));
    expect(button(filesNav(again), "remote").getAttribute("aria-expanded")).toBe("false");
    await act(async () =>
      navigate("pane=tile&tile=code&tile_item=oss%2Finternal%2Fremote%2Frelay.go"),
    );
    expect(button(filesNav(again), "remote").getAttribute("aria-expanded")).toBe("true");
  });

  it("does not fold a directory a search holds open", async () => {
    const container = await page("pane=tile&tile=code");
    const nav = filesNav(container);
    await type(searchField(container), "relay");
    const remote = button(nav, "remote");
    await click(remote);
    expect(remote.getAttribute("aria-expanded")).toBe("true");
    await type(searchField(container), "");
    expect(nav.textContent).toContain("devices.go");
  });

  it("leaves Enter and the arrows alone in an empty search", async () => {
    const container = await page("pane=tile&tile=code");
    const before = search.get("tile_item");
    const enter = new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true });
    await act(async () => void searchField(container).dispatchEvent(enter));
    expect(enter.defaultPrevented).toBe(false);
    expect(search.get("tile_item")).toBe(before);
    expect(filesNav(container).querySelector("[data-cursor]")).toBeNull();
  });

  it("keeps Ctrl+Shift+G in the find bar for the match, not the pull request on GitHub", async () => {
    const container = await page("pane=tile&tile=code");
    await press(window.document.body, "f", { ctrlKey: true });
    const input = container.querySelector<HTMLInputElement>('[role="search"] input')!;
    await type(input, "e");
    const status = container.querySelector('[role="search"] [role="status"]')!;
    const total = Number(/of (\d+)/.exec(status.textContent!)![1]);
    const reached: KeyboardEvent[] = [];
    const onWindow = (event: KeyboardEvent) => reached.push(event);
    window.addEventListener("keydown", onWindow);
    await press(input, "g", { ctrlKey: true, shiftKey: true });
    window.removeEventListener("keydown", onWindow);
    expect(reached).toHaveLength(0);
    expect(status.textContent).toBe(`${total} of ${total}`);
  });

  it("finds in the open file on Ctrl+F, counting and stepping through the matches", async () => {
    const container = await page("pane=tile&tile=code");
    expect(container.querySelector('[role="search"]')).toBeNull();
    await press(window.document.body, "f", { ctrlKey: true });
    const bar = container.querySelector<HTMLElement>('[role="search"]')!;
    expect(bar).not.toBeNull();
    const input = bar.querySelector<HTMLInputElement>("input")!;
    await type(input, "the");
    const status = bar.querySelector('[role="status"]')!;
    expect(status.textContent).toMatch(/^1 of \d+$/);
    const total = Number(/of (\d+)/.exec(status.textContent!)![1]);
    expect(total).toBeGreaterThan(1);
    await press(input, "Enter");
    expect(status.textContent).toBe(`2 of ${total}`);
    await press(input, "Enter", { shiftKey: true });
    await press(input, "Enter", { shiftKey: true });
    expect(status.textContent).toBe(`${total} of ${total}`);
    await type(input, "zzzzzz-nothing");
    expect(status.textContent).toBe("No matches");
    await press(input, "Escape");
    expect(container.querySelector('[role="search"]')).toBeNull();
  });
});

// ---------- the native tiles ----------

const CHROME = review1303();
const ctx = { review: CHROME } as unknown as TileContext;
const tileOf = (id: string) => reviewOf(CHROME).tiles.find((each) => each.id === id)!;
const card = (tile: ViewTile) =>
  render(
    <Host>
      <ViewTileCard tile={tile} review={CHROME} ctx={ctx} />
    </Host>,
  );

describe("the native tiles", () => {
  it("draws a flow's lanes, their labels and the joins between steps", async () => {
    const container = await card(tileOf("dg_shape"));
    expect(container.querySelector("h3")?.textContent).toBe("How a phone reaches the daemon");
    const lanes = [...container.querySelectorAll<HTMLElement>("[data-lane]")];
    expect(lanes).toHaveLength(2);
    expect(lanes[0]?.textContent).toContain("Phone");
    expect(lanes[0]?.querySelectorAll("li")).toHaveLength(5);
    expect(
      [...lanes[0]!.querySelectorAll<HTMLElement>("[data-join]")].map((each) => each.dataset.join),
    ).toEqual(["both", "both", "arrow", "arrow"]);
    // "none" lists the step beside the one before it, with no arrow.
    expect(lanes[1]?.querySelectorAll('[data-join]:not([data-join="none"])')).toHaveLength(2);
    expect(lanes[1]?.querySelector('[data-join="none"]')).not.toBeNull();
    expect(container.textContent).toContain(
      "The daemon dials out to the relay. Nothing on the computer listens for the phone.",
    );
  });

  it("draws a single unlabelled lane as a plain flow", async () => {
    const container = await card(tileOf("dg_pairing"));
    expect(container.querySelectorAll('[aria-label="Main path"]')).toHaveLength(1);
    expect(container.querySelector(".route-track-name")).toBeNull();
  });

  it("numbers the origin of each branch and keeps a lane with an invalid origin independent", async () => {
    const steps = ["Read", "Choose", "Export", "Run", "Save"].map((title) => ({ title }));
    const container = await card({
      ...tileOf("dg_pairing"),
      data: {
        source: [],
        lanes: [
          { label: "Capture", steps },
          { label: "No source", from: 2, steps: [{ title: "No clone" }, { title: "Skipped" }] },
          { label: "Late", from: 5, steps: [{ title: "Too late" }, { title: "Dropped" }] },
          { label: "Lost", from: 9, steps: [{ title: "Nowhere" }] },
        ],
      },
    });
    const lanes = container.querySelectorAll("[data-lane]");
    expect(lanes).toHaveLength(2);
    expect(lanes[0]?.querySelectorAll("[data-station]")).toHaveLength(5);
    expect(lanes[1]?.textContent).toContain("Nowhere");
    const branches = container.querySelectorAll("[data-diversion]");
    expect([...branches].map((node) => node.getAttribute("data-diversion"))).toEqual(["2", "5"]);
    expect(branches[0]?.textContent).toContain("No source");
    expect(branches[1]?.textContent).toContain("Late");
    expect(branches[1]?.parentElement?.textContent).toContain("Dropped");
  });

  it("retains a branch longer than its main path", async () => {
    const container = await card({
      ...tileOf("dg_pairing"),
      data: {
        source: [],
        lanes: [
          { label: "Newer", steps: [{ title: "Ask" }, { title: "Split" }, { title: "Keep" }] },
          {
            label: "Older",
            from: 1,
            steps: [
              { title: "Refused" },
              { title: "Ask again" },
              { title: "Split" },
              { title: "Keep" },
            ],
          },
        ],
      },
    });
    expect(container.querySelectorAll(".route-main li")).toHaveLength(3);
    expect(container.querySelectorAll(".route-tail li")).toHaveLength(4);
    expect(container.querySelector("[data-diversion]")?.textContent).toContain(
      "After step 01Older",
    );
    expect(container.querySelector(".route-tail")?.textContent).toContain("Ask again");
  });

  it("draws columns under their labels", async () => {
    const container = await card(tileOf("dg_allowlist"));
    const columns = [...container.querySelectorAll<HTMLElement>("section[aria-label]")];
    expect(columns.map((each) => each.getAttribute("aria-label"))).toEqual([
      "A phone can",
      "A phone can't",
    ]);
    expect(columns[1]?.querySelectorAll("li")).toHaveLength(3);
    expect(columns[1]?.querySelector("h4")?.textContent).toContain("A phone can't3 items");
  });

  it("marks the items columns share and points from how it was to how it is", async () => {
    const container = await render(
      <ColumnsDiagram
        data={{
          source: [],
          columns: [
            {
              label: "Before",
              tone: "muted",
              items: [{ title: "Retry" }, { title: "Opens a dialog" }],
            },
            {
              label: "After",
              tone: "good",
              items: [{ title: " retry" }, { title: "Plays in place" }],
            },
          ],
        }}
      />,
    );
    const same = [...container.querySelectorAll("li[data-same]")].map((li) => li.textContent);
    expect(same).toEqual(["Retry", " retry"]);
    expect(container.textContent).toContain("also in another column");
    expect(container.textContent).toContain("→");
  });

  it("lines compared rows up, marks the words that differ and folds the rest on request", async () => {
    const container = await render(
      <ColumnsDiagram
        data={{
          source: [],
          columns: [
            { label: "Still image", tone: "muted" },
            { label: "Clip", tone: "new" },
          ],
          rows: [
            [
              { title: "Failure says Image unavailable" },
              { title: "Failure says Video unavailable" },
            ],
            [{ title: "Retry takes focus" }, { title: "Retry takes focus" }],
            [null, { title: "Plays in place" }],
            [{ title: "Opens full size" }, null],
          ],
        }}
      />,
    );
    const rows = () => [...container.querySelectorAll<HTMLElement>("ol > li")];
    expect(rows()).toHaveLength(4);
    expect(rows().map((row) => row.dataset.same === "true")).toEqual([false, true, false, false]);
    const marks = [...rows()[0]!.querySelectorAll<HTMLElement>("[data-mark]")].map((mark) => [
      mark.dataset.mark,
      mark.textContent,
    ]);
    expect(marks).toEqual([
      ["removed", "Image"],
      ["added", "Video"],
    ]);
    expect(
      [...container.querySelectorAll("[data-change]")].map((cell) => cell.textContent),
    ).toEqual(["Only herePlays in place", "Only hereOpens full size"]);
    const toggle = container.querySelector<HTMLElement>('[role="switch"], input[type="checkbox"]')!;
    await act(async () => toggle.click());
    expect(rows()).toHaveLength(3);
    expect(container.textContent).not.toContain("Retry takes focus");
  });

  it("marks words only between texts mostly alike", () => {
    const marked = (was: string, now: string) =>
      wordDiff(was, now)
        .now.filter((piece) => piece.mark)
        .map((piece) => piece.tokens.join(""));
    expect(marked("Long table folded", "Long table unfolded")).toEqual(["unfolded"]);
    expect(marked("Retry reloads the image", "Retry reloads the clip now")).toEqual(["clip now"]);
    expect(marked("A dialog shows the image larger", "The clip plays in its own box")).toEqual([]);
  });

  it("draws compared text plain, with code, keeping identifiers and operators", async () => {
    const container = await render(
      <ColumnsDiagram
        data={{
          source: [],
          columns: [{ label: "Off" }, { label: "On" }],
          rows: [
            [{ title: "Reads *cached rows* fast" }, { title: "Reads *cached data* `fast`" }],
            [{ title: "limit 5 > max" }, { title: "limit 10 > max" }],
          ],
        }}
      />,
    );
    const cells = (row: number) =>
      [...container.querySelectorAll("ol > li")[row]!.querySelectorAll(".compare-title")].map(
        (cell) => cell.textContent,
      );
    expect(cells(0)).toEqual(["Reads cached rows fast", "Reads cached data fast"]);
    expect(container.querySelector("mark code")?.textContent).toBe("fast");
    expect(container.querySelector("ins, del")).toBeNull();
    expect(cells(1)).toEqual(["limit 5 > max", "limit 10 > max"]);
    expect(container.querySelector("em")).toBeNull();
  });

  it("takes italics out of compared text but not identifiers or globs", () => {
    expect(comparedText("a *cached* _hot_ row")).toBe("a cached hot row");
    expect(comparedText("__init__ snake_case *.go `*x*`")).toBe("__init__ snake_case *.go `*x*`");
    expect(comparedText("*a*, *b*. (_c_)")).toBe("a, b. (c)");
    for (const kept of [
      "src/*/foo/*.ts",
      "*.go,*.ts",
      "(*.go|*.ts)",
      "https://x.com/_next_/static",
      "a*b*c",
      "_x_y",
      "2 * 3 * 4",
    ])
      expect(comparedText(kept)).toBe(kept);
  });

  it("leaves unrelated options neutral even when one lacks an item", async () => {
    const container = await render(
      <ColumnsDiagram
        data={{
          source: [],
          columns: [{ label: "Off" }, { label: "On", tone: "new" }],
          rows: [
            [{ title: "Long table folded" }, { title: "Long table unfolded" }],
            [null, { title: "Rows fade" }],
          ],
        }}
      />,
    );
    expect(container.querySelector("[data-change]")).toBeNull();
    expect(container.textContent).toContain("Rows fade");
    expect(container.querySelector(".compare-empty")).not.toBeNull();
    expect(container.querySelector('[role="switch"]')).toBeNull();
  });

  it("draws no arrow or shared mark between unrelated lists", async () => {
    const container = await render(
      <ColumnsDiagram
        data={{
          source: [],
          columns: [
            { label: "Accepted", tone: "good", items: [{ title: "MP4" }] },
            { label: "Refused", tone: "bad", items: [{ title: "GIF" }] },
          ],
        }}
      />,
    );
    expect(container.querySelector("li[data-same]")).toBeNull();
    expect(container.textContent).not.toContain("→");
  });

  it("draws one copy of each message with endpoints, including a loop on its lifeline", async () => {
    const container = await card(tileOf("dg_encryption"));
    const list = container.querySelector(".signals ol")!;
    const rows = list.querySelectorAll("li");
    expect(rows).toHaveLength(5);
    expect(rows[0]?.textContent).toContain("Phone → Daemon");
    expect(rows[0]?.textContent).toContain("01");
    expect(list.querySelector(".signal-loop")?.closest("li")?.textContent).toContain("No keys");
    expect(list.querySelector('[data-tone="good"]')?.textContent).toContain("Encrypted answers");
    expect(list.querySelector('[data-tone="bad"]')?.textContent).toContain("Refused or failed");
    expect(container.textContent).toContain("Within one actor");
    const actor = button(container, "Phone");
    await click(actor);
    expect(actor.getAttribute("aria-pressed")).toBe("true");
    expect(rows[0]?.hasAttribute("data-picked")).toBe(true);
    await click(button(container, "Clear highlight"));
    expect(list.querySelector("[data-picked]")).toBeNull();
  });

  it("marks what a sequence's pull request added or changed, and can show only that", async () => {
    const tile = tileOf("dg_encryption");
    const data = tile.data as { steps: Record<string, unknown>[] };
    const steps = data.steps.map((step, at) =>
      at === 1
        ? { ...step, tone: undefined, change: "changed", was: "Plaintext and a token" }
        : at === 0
          ? step // tone "new": read as added
          : { ...step, tone: undefined },
    );
    const container = await card({ ...tile, data: { ...data, steps } });
    const changed = container.querySelector('[data-change="changed"]');
    expect(container.querySelectorAll('[data-change="added"]')).toHaveLength(1);
    expect(changed?.closest("li")?.textContent).toContain("Before · Plaintext and a token");
    expect(changed?.textContent).toContain("02");
    const only = container.querySelector<HTMLInputElement>('input[role="switch"]');
    expect(only?.checked).toBe(false);
    await click(only as HTMLElement);
    expect(only?.checked).toBe(true);
    expect(container.querySelectorAll(".signals li")).toHaveLength(2);
    await click(only!);
    expect(container.querySelectorAll(".signals li")).toHaveLength(5);
  });

  it("draws a sequence's reply dashed", async () => {
    const tile = tileOf("dg_encryption");
    const data = tile.data as { steps: { reply?: boolean }[] };
    const steps = data.steps.map((step, at) => (at === 4 ? { ...step, reply: true } : step));
    const container = await card({ ...tile, data: { ...data, steps } });
    const replies = container.querySelectorAll("[data-reply]");
    expect(replies).toHaveLength(1);
    expect(replies[0]?.closest("li")?.textContent).toContain("Encrypted answers");
    expect(replies[0]?.closest("li")?.textContent).toContain("replies to");
  });

  it("draws a table", async () => {
    const container = await card(tileOf("dg_relay_runs"));
    expect([...container.querySelectorAll("th")].map((each) => each.textContent)).toEqual([
      "Run",
      "Relay",
      "Result",
    ]);
    expect(container.querySelectorAll("tbody tr")).toHaveLength(3);
  });

  it("folds a long table to its first rows until it is opened", async () => {
    const table = tileOf("dg_relay_runs");
    const data = table.data as { columns: string[]; rows: string[][] };
    const rows = Array.from({ length: 12 }, (_, at) => [`run ${at}`, `relay ${at}`, "ok"]);
    const container = await card({ ...table, data: { ...data, rows } });
    expect(container.querySelectorAll("tbody tr")).toHaveLength(8);
    await click(button(container, "Show 4 more rows"));
    expect(container.querySelectorAll("tbody tr")).toHaveLength(12);
  });

  it("compares any two distinct rows, showing shared facts once and preserving different histories", async () => {
    const table = tileOf("dg_relay_runs");
    const data = {
      source: [],
      columns: ["Run", "Relay", "Timeout"],
      rows: [
        ["One", "On", { text: "5 min", was: "3 min" }],
        ["Two", "On", { text: "5 min", was: "2 min" }],
        ["Three", "Off", { text: "5 min", was: "2 min" }],
      ],
    };
    const container = await card({ ...table, data });
    expect(container.querySelectorAll("tbody tr")).toHaveLength(3);
    await click(button(container, "Compare rows"));
    expect(container.querySelectorAll(".pair-same")).toHaveLength(1);
    expect(container.querySelector(".pair-same")?.textContent).toContain("On");
    const right = container.querySelector<HTMLSelectElement>('select[aria-label="Second row"]')!;
    expect(right.options[0]?.disabled).toBe(true);
    await act(async () => {
      right.value = "2";
      right.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(container.querySelector(".pair-same")).toBeNull();
    expect(container.textContent).toContain("Off");
    await click(button(container, "Back to table"));
    expect(container.querySelectorAll("tbody tr")).toHaveLength(3);
  });

  it("shows the earlier value once per column and restores it on every affected cell", async () => {
    const table = tileOf("dg_relay_runs");
    const data = {
      source: [],
      columns: ["Size", "Start", "Limit"],
      rows: [
        ["Small", "Immediate", { text: "4 min", was: "3 min" }],
        ["Medium", { text: "2 s", was: "1 s" }, { text: "5 min", was: "3 min" }],
        ["Large", { text: "3 s", was: "1 s" }, { text: "6 min", was: "3 min" }],
        ["Custom", { text: "5 s", was: "1 s" }, "10 min"],
      ],
    };
    const container = await card({ ...table, data });
    const headings = () =>
      [...container.querySelectorAll(".matrix-baseline")].map((h) => h.textContent);
    expect(headings()).toEqual(["Changes from 1 s", "Changes from 3 min"]);
    expect(container.querySelectorAll("tbody [data-changed]")).toHaveLength(6);
    expect(container.querySelectorAll(".matrix-was")).toHaveLength(0);
    await click(button(container, "Full table"));
    expect(headings()).toEqual([]);
    expect(container.querySelectorAll(".matrix-was")).toHaveLength(6);
    await click(button(container, "Group repeats"));
    await click(button(container, "Compare rows"));
    expect(container.querySelector(".pair")?.textContent).toContain("Before 3 min");
  });

  it("links to the first two cited locations and keeps every source available", async () => {
    const tile = tileOf("dg_shape");
    const source = [
      { type: "hunk", id: "h_routes", lines: [18, 24] },
      { type: "hunk", id: "h_routes", lines: [37, 37] },
      { type: "file", path: "other/worker.go" },
    ];
    const container = await card({ ...tile, data: { ...(tile.data as object), source } });
    expect(container.textContent).toContain("remote.go:18–24");
    expect(container.textContent).toContain("remote.go:37");
    expect(container.textContent).not.toContain("worker.go");
    await click(button(container, "2 files"));
    expect(container.textContent).toContain("other/worker.go");
    expect(container.textContent).toContain("lines 18–24");
    await click(button(container, "2 files"));
    expect(container.textContent).toContain("remote.go:37");
  });

  it("folds a tile's citations into one line that opens them", async () => {
    const container = await card(tileOf("dg_shape"));
    const cites = button(container, "1 file");
    expect(cites.getAttribute("aria-expanded")).toBe("false");
    expect(container.textContent).not.toContain("oss/internal/uiserver/remote.go");
    await click(cites);
    expect(container.textContent).toContain("remote.go");
  });

  it("draws a library tile named by its own type in its frame, and old exhibits as their kind", () => {
    const library = {
      ...tileOf("lib_api_change"),
      type: "api_change" as ViewTile["type"],
      definition: { name: "api_change" },
    };
    expect(drawnAs(library).type).toBe("custom");
    const exhibit = { ...tileOf("dg_relay_runs"), type: "v1_table" as ViewTile["type"] };
    expect(drawnAs(exhibit).type).toBe("table");
    expect(drawnAs(tileOf("dg_shape")).type).toBe("flow");
  });

  it("handles saved or unknown type names that overlap with Object properties", async () => {
    const tile = { ...tileOf("dg_shape"), type: "constructor" as ViewTile["type"] };
    expect(drawnAs({ ...tile, definition: { name: "constructor" } }).type).toBe("custom");
    const container = await card(tile);
    expect(container.textContent).toContain("This version can't show this kind of tile.");
  });

  it("says when a tile is being written, failed or can't be read, under its title", async () => {
    const pending = await card(tileOf("lib_api_change"));
    expect(pending.querySelector("h3")?.textContent).toBe("Interface changes");
    expect(pending.textContent).toContain("Being written");
    act(() => root?.unmount());
    const failed = await card(tileOf("dg_stop"));
    expect(failed.querySelector("h3")?.textContent).toBe("How the daemon stops");
    expect(failed.textContent).toContain("This tile couldn't be written.");
    act(() => root?.unmount());
    const broken = await card({ ...tileOf("dg_shape"), title: "", data: { lanes: "no" } });
    expect(broken.querySelector("h3")?.textContent).toBe("Untitled diagram");
    expect(broken.textContent).toContain("This tile's content couldn't be read.");
  });

  it("says a custom tile made with a newer kit is, in the page's words", async () => {
    const container = await card(fixtureTile("routes_newer_kit") as ViewTile);
    expect(container.textContent).toContain(
      "This tile was made with a newer version of baum. Update baum to see it.",
    );
    expect(container.querySelector("iframe")).toBeNull();
  });

  it("draws an exhibit as the generic tiles do", async () => {
    const container = await card({
      id: "ex_note",
      type: "prose",
      owner: "sec_relay",
      cites: [],
      title: "Why a relay",
      state: "ready",
      data: { text: "Phones can't reach a laptop behind NAT.", anchors: [] },
    });
    expect(container.querySelector("h3")?.textContent).toBe("Why a relay");
    // Set apart from the section's own text, on its wash behind a rule.
    expect(container.querySelector("[data-prose-callout]")?.textContent).toBe(
      "Phones can't reach a laptop behind NAT.",
    );
  });

  it("draws an added images tile from the images the index lists", async () => {
    const id = "att_0123456789abcdef0123456789abcdef";
    const review = {
      ...CHROME,
      index: {
        ...CHROME.index,
        attachments: [
          ...(CHROME.index.attachments ?? []),
          {
            id,
            position: 99,
            content_type: "image/png",
            width: 40,
            height: 20,
            alt: "The switch, on",
          },
        ],
      },
    } as ReviewDocument;
    const tile: ViewTile = {
      ...tileOf("dg_shape"),
      id: "added_images_0a1b2c3d4e",
      type: "images",
      title: "Review automatically",
      state: "ready",
      added: true,
      data: { items: [{ attachment: id, caption: "The switch, on" }] },
    };
    const container = await render(
      <Host>
        <AttachmentUrlProvider resolve={(each) => `api/attachments/${each}`}>
          <ViewTileCard tile={tile} review={review} ctx={ctx} />
        </AttachmentUrlProvider>
      </Host>,
    );
    expect(container.querySelector("h3")?.textContent).toBe("Review automatically");
    const image = container.querySelector("img");
    expect(image?.getAttribute("src")).toBe(`api/attachments/${id}`);
    expect(container.querySelector("figcaption")?.textContent).toBe("The switch, on");
    // The tile's own title heads it: the images add no heading of their own.
    expect(container.querySelectorAll("h3")).toHaveLength(1);
    expect(imageItems({ items: [{ attachment: 3 }] })).toBeNull();
  });
});

// ---------- tiles the person added, and those being made ----------

describe("the code tile", () => {
  const code = (data: Record<string, unknown>): ViewTile =>
    parseReviewV2({
      ...REVIEW_1303,
      tiles: [
        { id: "code_x", type: "code", owner: "sec_allowlist", title: "X", state: "ready", data },
      ],
    })!.tiles[0]!;
  const newSide = (first: number, last: number) =>
    CHROME.index.hunks
      .find((hunk) => hunk.id === "h_routes")!
      .diff!.lines.flatMap((line) =>
        line.kind !== "remove" && line.new_line >= first && line.new_line <= last
          ? [line.text]
          : [],
      )
      .join("\n");
  const rows = (container: HTMLElement) => [
    ...container.querySelectorAll("tbody tr[data-old-line],tbody tr[data-new-line]"),
  ];

  const stripped: IndexedHunk = {
    ...CHROME.index.hunks[0]!,
    id: "h_saved",
    path: "demo.go",
    change: "modified",
    new_range: [10, 3],
    additions: 1,
    deletions: 1,
    diff: undefined,
  };
  const patch = "@@ -20,3 +10,3 @@\n keep\n-old\n+new\n end\n";
  const target = { hunk: stripped.id, lines: [10, 12], focus: [11] };
  const missing: ViewTile = {
    id: "code_saved",
    owner: "sec_allowlist",
    type: "code",
    title: "The new value",
    state: "unavailable",
    data: target,
    cites: [{ type: "hunk", id: stripped.id, lines: [10, 12] }],
    problems: ["the hunk's text is not available"],
  };
  const saved: ViewTile = {
    ...missing,
    state: "ready",
    data: { ...target, content: "keep\nnew\nend", language: "go", source: [] },
  };
  const show = (tile: ViewTile, patches: TileContext["patches"], version = 5, hunk = stripped) => {
    const doc = {
      ...CHROME,
      review: { ...CHROME.review, version },
      index: { ...CHROME.index, hunks: [hunk] },
    };
    return (
      <Host>
        <ViewTileCard tile={tile} ctx={{ ...ctx, review: doc, patches }} review={doc} />
      </Host>
    );
  };

  it("fetches a saved excerpt's diff only when asked and keeps the switch focused", async () => {
    const patches = vi.fn(async () => patch);
    const container = await render(show(saved, patches));
    expect(rows(container)).toHaveLength(3);
    expect(patches).not.toHaveBeenCalled();
    const toggle = button(container, "Show diff");
    toggle.focus();
    await click(toggle);
    expect(patches).toHaveBeenCalledWith("demo.go", 5, "h_saved");
    expect(rows(container)).toHaveLength(4);
    const removed = container.querySelector("tr[data-old-line='21']")!;
    expect(removed.textContent).toContain("old");
    const doc = { ...CHROME, index: { ...CHROME.index, hunks: [stripped] } };
    expect(diffPlaceAt(doc, removed)).toEqual({ path: "demo.go", line: 21, side: "LEFT" });
    expect(document.activeElement).toBe(button(container, "Read result"));
    await click(toggle);
    expect(rows(container)).toHaveLength(3);
    await click(toggle);
    expect(patches).toHaveBeenCalledTimes(1);
  });

  it("keeps the saved text if the diff disagrees, and can retry", async () => {
    const patches = vi
      .fn(async () => patch)
      .mockResolvedValueOnce(patch.replace("+new", "+different"));
    const container = await render(show(saved, patches));
    await click(button(container, "Show diff"));
    expect(container.textContent).toContain("Diff unavailable");
    expect(container.textContent).not.toContain("different");
    expect(rows(container)).toHaveLength(3);
    await click(button(container, "Retry"));
    expect(rows(container)).toHaveLength(4);
    expect(container.textContent).not.toContain("Diff unavailable");
  });

  it("uses matching embedded lines without asking for the patch, even if the tile has no text", async () => {
    const patches = vi.fn(async () => patch);
    const hunk = CHROME.index.hunks.find((each) => each.id === "h_routes")!;
    const tile = { ...missing, data: { hunk: hunk.id, lines: [61, 64] }, cites: [] };
    const container = await render(show(tile, patches, 5, hunk));
    expect(rows(container)).toHaveLength(4);
    expect(container.textContent).toContain("resolve-thread");
    expect(patches).not.toHaveBeenCalled();
  });

  it("recovers missing lines from the exact review without changing the saved tile", async () => {
    const patches = vi.fn(async () => patch);
    const container = await render(show(missing, patches));
    expect(patches).toHaveBeenCalledWith("demo.go", 5, "h_saved");
    expect(rows(container)).toHaveLength(4);
    expect(container.querySelector("tr[data-focus]")?.getAttribute("data-new-line")).toBe("11");
    expect(missing.state).toBe("unavailable");
    expect(stripped.diff).toBeUndefined();
  });

  it.each([
    [
      "offline",
      async () => {
        throw Error("offline");
      },
    ],
    ["a different hunk", async () => patch.replace("+10", "+11")],
    ["an incomplete patch", async () => patch.replace(" end\n", "")],
    ["no patch source", null],
  ] as const)("keeps the warning and file link for %s", async (_, patches) => {
    const container = await render(show({ ...missing, cites: [] }, patches));
    expect(container.textContent).toContain(missing.problems![0]);
    expect(container.textContent).toContain("demo.go:10–12");
    expect(rows(container)).toHaveLength(0);
  });

  it("does not read an invalid range or a failed generation", async () => {
    const patches = vi.fn(async () => patch);
    const container = await render(
      show({ ...missing, data: { ...target, lines: [10, 13] } }, patches),
    );
    expect(container.textContent).toContain(missing.problems![0]);
    await act(async () => root!.render(show({ ...missing, state: "failed" }, patches)));
    expect(patches).not.toHaveBeenCalled();
  });

  it("ignores a late patch when a newer version reuses a tile and hunk id", async () => {
    let reply!: (value: string) => void;
    const old = new Promise<string>((resolve) => {
      reply = resolve;
    });
    const patches = (_: string, version: number) =>
      version === 5 ? old : Promise.resolve(patch.replace("+new", "+current"));
    const container = await render(show(missing, patches));
    expect(container.textContent).toContain("Reading cited lines");
    await act(async () => root!.render(show(missing, patches, 6)));
    await act(async () => reply(patch.replace("+new", "+stale")));
    expect(container.textContent).toContain("current");
    expect(container.textContent).not.toContain("stale");
  });

  it("draws its excerpt as the hunk's diff, with the old side, numbers and the lines that matter", async () => {
    const container = await card(
      code({
        hunk: "h_shutdown",
        lines: [995, 998],
        focus: [997],
        text: "\t\t\t// The phone…\n\t\t\t// providers…\n\t\t\tShutdown: func…\n\t\t\t\tphones.Close()",
      }),
    );
    expect(container.querySelector("header")?.textContent).toContain("oss/internal/cli/daemon.go");
    const drawn = rows(container);
    // The removed line the new ones replace, then the four lines.
    expect(drawn.map((row) => row.querySelectorAll("td")[2]?.textContent)).toEqual([
      "−",
      "+",
      "+",
      "+Highlighted line",
      "+",
    ]);
    // The header's ranges are the excerpt's.
    expect(container.querySelector("tbody tr")?.textContent).toBe("@@ -993,1 +995,4 @@");
    expect(drawn[0]?.textContent).toContain("Shutdown:     queue.Shutdown,");
    expect(drawn[3]?.querySelectorAll("td")[1]?.textContent).toBe("997");
    expect(drawn.filter((row) => row.hasAttribute("data-focus"))).toEqual([drawn[3]]);
    expect(drawn.filter((row) => row.classList.contains("opacity-35"))).toHaveLength(0);
    await click(button(container, "Read result"));
    expect(rows(container)).toHaveLength(4);
    expect(container.textContent).not.toContain("Shutdown:     queue.Shutdown,");
    expect(container.querySelector("tr[data-focus]")?.getAttribute("data-new-line")).toBe("997");
    await click(button(container, "Show diff"));
    expect(rows(container)).toHaveLength(5);
  });

  it("folds to show every focus line that fits", () => {
    const lines = Array.from({ length: 33 }, (_, at) => ({
      kind: "add" as const,
      newLine: at + 1,
      text: "",
      focus: at === 19 || at === 30,
    }));
    const shown = foldedLines(lines)!;
    expect(shown.map((line) => line.newLine)).toEqual(
      Array.from({ length: 12 }, (_, at) => at + 20),
    );
    // Focus lines too far apart: the window keeps its lead-in to the first.
    const apart = lines.map((line, at) => ({ ...line, focus: at === 19 || at === 32 }));
    expect(foldedLines(apart)![0]?.newLine).toBe(18);
    expect(foldedLines(lines.slice(0, 14))).toBeNull();
  });

  it("keeps both lines in view when their distance exceeds the fold", () => {
    const lines = Array.from({ length: 80 }, (_, i) => ({
      kind: "add" as const,
      newLine: i + 1,
      text: "i",
      focus: i === 2 || i === 71,
    }));
    const portions = excerptWindows(lines);
    expect(portions).toHaveLength(2);
    expect(
      portions
        .flat()
        .filter((l) => l.focus)
        .map((l) => l.newLine),
    ).toEqual([3, 72]);
    expect(portions[1]?.[0]?.newLine).toBe(70);
  });

  it("opens additions as numbered source and offers the original diff", async () => {
    const container = await card(
      code({ hunk: "h_routes", lines: [61, 64], text: newSide(61, 64) }),
    );
    expect(container.querySelector("[data-excerpt]")?.getAttribute("data-excerpt")).toBe("source");
    expect(rows(container)).toHaveLength(4);
    expect(rows(container)[0]?.querySelector("td")?.textContent).toBe("61");
    expect(container.textContent).not.toContain("@@");
    await click(button(container, "Show diff"));
    // Only additions have no old range.
    expect(container.querySelector("tbody tr")?.textContent).toBe("@@ +61,4 @@");
    expect(rows(container)).toHaveLength(4);
    expect(container.querySelector("tbody tr.opacity-35")).toBeNull();
  });

  it("folds a long excerpt at the lines that matter, and opens it", async () => {
    const container = await card(
      code({ hunk: "h_routes", lines: [17, 49], focus: [45], text: newSide(17, 49) }),
    );
    expect(rows(container)).toHaveLength(12);
    expect(rows(container)[0]?.getAttribute("data-new-line")).toBe("38");
    const more = button(container, "21 lines hidden");
    await click(more);
    expect(rows(container)).toHaveLength(33);
    await click(button(container, "Show fewer lines"));
    expect(rows(container)).toHaveLength(12);
  });

  it("opens its file in Files changed from the path", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    const tile = container.querySelector<HTMLElement>('[data-tile="code_remote_routes"]')!;
    await click(button(tile, "oss/internal/uiserver/remote.go"));
    expect(search.get("tile")).toBe("code");
    expect(search.get("tile_item")).toBe("diff:oss/internal/uiserver/remote.go#L61");
  });
});

describe("a tile the person added", () => {
  const added: ViewTile = {
    id: "ex_added",
    type: "prose",
    owner: "sec_relay",
    cites: [],
    title: "Retry notes",
    state: "ready",
    data: { text: "Retries double their delay.", anchors: [] },
    added: true,
    from: 3,
    filling: true,
  };
  const hosted = (tile: ViewTile, host: TileHost) =>
    render(
      <Host>
        <TileHostContext.Provider value={host}>
          <ViewTileCard tile={tile} review={CHROME} ctx={ctx} />
        </TileHostContext.Provider>
      </Host>,
    );
  const menuItems = () =>
    [...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitem"]')].map(
      (each) => each.textContent,
    );

  it("says where its data is from, and offers Remove in its menu", async () => {
    const removeAdded = vi.fn();
    const container = await hosted(added, { draft: false, removeAdded });
    expect(container.querySelector("[data-added-note]")?.textContent).toBe(
      "From version 3; filling for this version",
    );
    await click(
      container.querySelector<HTMLButtonElement>('[aria-label="Actions for Retry notes"]')!,
    );
    expect(menuItems()).toContain("Remove");
    const remove = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(
      (each) => each.textContent === "Remove",
    )!;
    await click(remove);
    expect(removeAdded).toHaveBeenCalledWith(expect.objectContaining({ id: "ex_added" }));
  });

  it("is the only kind of tile that can be removed", async () => {
    const removeAdded = vi.fn();
    const container = await hosted(
      { ...added, added: undefined, from: undefined, filling: undefined },
      { draft: false, removeAdded, ask: vi.fn() },
    );
    expect(container.querySelector("[data-added-note]")).toBeNull();
    await click(
      container.querySelector<HTMLButtonElement>('[aria-label="Actions for Retry notes"]')!,
    );
    expect(menuItems()).toEqual(["Ask about this tile"]);
  });

  it("has no menu where there is nothing to do with it", async () => {
    const container = await hosted(added, { draft: false });
    expect(container.querySelector('[aria-label="Actions for Retry notes"]')).toBeNull();
  });
});

describe("pending cards", () => {
  const drafts = [
    { tile: "draft_1", title: "Route table", phase: "writing" as const, section: "sec_allowlist" },
    { tile: "draft_2", title: "Where it runs", phase: "checking" as const, section: "context" },
    { tile: "draft_3", title: "Somewhere", phase: "writing" as const, section: "sec_gone" },
  ];
  const withDrafts = () => review1303({ ...REVIEW_1303, drafts });
  const cards = (container: HTMLElement) =>
    [...reading(container).querySelectorAll<HTMLElement>("[data-tile-draft]")].map(
      (each) => each.dataset.tileDraft,
    );

  it("stand on their section, and one for a section not listed on the first listed", async () => {
    const section = await page("pane=section&section=sec_allowlist", withDrafts());
    expect(cards(section)).toEqual(["draft_1"]);
    act(() => root?.unmount());
    const context = await page("pane=section&section=context", withDrafts());
    expect(cards(context)).toEqual(["draft_2", "draft_3"]);
  });
});

// ---------- a baum.review/1 version ----------

const v1 = () => structuredClone(reviewDocumentFor("acme/widgets", 42)) as ReviewDocument;

describe("a baum.review/1 version in the review shell", () => {
  it("keeps the rail, drawing the Summary and each section with the viewer's own pages", async () => {
    const document = v1();
    const container = await page("", document);
    const labels = railRows(container).map(rowLabel);
    expect(labels[0]).toBe("Overview");
    expect(labels).toContain("How it works");
    expect(labels).toContain("Files changed");
    // No "Where this fits" place: a v1 context is part of its Summary.
    expect(labels).not.toContain("Where this fits");
    // The v1 Summary.
    const summary = pane(container).textContent ?? "";
    expect(summary).toContain(document.summary.text.slice(0, 20));
    // A section's evidence, in the viewer's own section page.
    const section = document.sections[0]!;
    await click(
      railRows(container).find(
        (row) => rowLabel(row) === section.title && row !== railRows(container)[0],
      )!,
    );
    expect(search.get("section")).toBe(section.id);
    expect(pane(container).textContent).toContain(section.evidence[0]!.claim);
    // A section the agent review has a finding on shows it.
    const behavior = document.sections.find((each) => each.id === "behavior")!;
    await click(railRows(container).find((row) => rowLabel(row) === behavior.title)!);
    expect(search.get("section")).toBe("behavior");
    expect(pane(container).textContent).toContain("Guard the repository read");
    // Files changed is the app's own list and diffs.
    await click(railRows(container).find((row) => rowLabel(row) === "Files changed")!);
    expect(pane(container).querySelector('nav[aria-label="Changed files"]')).not.toBeNull();
    expect(pane(container).querySelector("#review-view-file")).not.toBeNull();
  });

  it("shows a baum.review/2 version's section body, not the viewer's section page", async () => {
    const container = await page("pane=section&section=sec_pairing", review1303());
    expect(pane(container).querySelector('[role="tablist"]')).not.toBeNull();
    expect(railRows(container).map(rowLabel)).toContain("Where this fits");
  });
});

// ---------- a section's body ----------

const withBody = (): ReviewDocument => {
  const review: ReviewV2 = {
    ...REVIEW_1303,
    sections: REVIEW_1303.sections.map((section) =>
      section.id === "sec_pairing"
        ? {
            ...section,
            gist: "A one-time code pairs up to 16 phones.",
            body: [
              { type: "prose", text: "Pairing is **short-lived**, a `NewOffer` per phone." },
              {
                type: "points",
                title: "Choices to agree with",
                items: [
                  {
                    text: "A code lasts **5 minutes**.",
                    more: "The secret expires, and at most 4 are live.",
                    cites: [{ type: "hunk", id: "h_pairing" }],
                  },
                  { text: "A plain line with nothing behind it.", cites: [] },
                ],
              },
              { type: "tile", tile: "dg_pairing" },
              { type: "note", text: "Aside about *nothing* else." },
              { type: "points", items: [{ text: "Untitled point.", cites: [] }] },
            ],
          }
        : section,
    ),
  };
  return review1303(review);
};

describe("a section's body", () => {
  const bodyOf = async () => {
    const container = await page("pane=section&section=sec_pairing", withBody());
    return reading(container).querySelector<HTMLElement>("[data-section-body]")!;
  };

  it("draws the blocks in order between the gist and the risks", async () => {
    const container = await page("pane=section&section=sec_pairing", withBody());
    const article = reading(container);
    const body = article.querySelector<HTMLElement>("[data-section-body]")!;
    const blocks = [...body.children].map(
      (each) => (each as HTMLElement).dataset.block ?? (each as HTMLElement).dataset.tile,
    );
    expect(blocks).toEqual(["prose", "points", "dg_pairing", "note", "points"]);
    const text = article.textContent ?? "";
    const order = [
      "A one-time code pairs up to 16 phones.",
      "Pairing is short-lived",
      "Choices to agree with",
      "Aside about",
      "Risks",
    ].map((part) => text.indexOf(part));
    expect(order.every((at) => at >= 0)).toBe(true);
    expect(order).toEqual(order.toSorted((a, b) => a - b));
    // The keys stop at each block holding no block of its own: a points
    // block's rows rather than the list.
    const stops = [...body.querySelectorAll<HTMLElement>("[data-review-block]")].filter(
      (block) => !block.querySelector("[data-review-block]"),
    );
    const points = [...body.querySelectorAll('[data-block="points"] [data-point]')];
    expect(points.length).toBeGreaterThan(0);
    expect(stops).toHaveLength(3 + points.length);
    expect(points.every((point) => stops.includes(point as HTMLElement))).toBe(true);
  });

  it("draws prose and a note as inline markdown", async () => {
    const body = await bodyOf();
    expect(body.querySelector('[data-block="prose"] strong')?.textContent).toBe("short-lived");
    expect(body.querySelector('[data-block="prose"] code')?.textContent).toBe("NewOffer");
    expect(body.querySelector('[data-block="note"]')?.textContent).toBe(
      "Aside about nothing else.",
    );
  });

  it("labels a titled block and a tile bare, and leaves an untitled one without a label", async () => {
    const body = await bodyOf();
    const [titled, untitled] = [...body.querySelectorAll<HTMLElement>('[data-block="points"]')];
    expect(titled?.querySelector("h3")?.textContent).toBe("Choices to agree with");
    expect(untitled?.querySelector("h3")).toBeNull();
    const tile = body.querySelector<HTMLElement>('[role="figure"]')!;
    expect(tile.querySelector("h3")?.textContent).toBe("How a phone is paired");
    // No card: no border, background or padding of its own.
    expect(tile.className).not.toMatch(/\bborder\b|\bbg-surface-card\b|\bp-4\b/);
  });

  it("opens a point to its detail and the files it cites", async () => {
    const body = await bodyOf();
    const rows = [...body.querySelectorAll<HTMLElement>("[data-point]")];
    expect(rows).toHaveLength(3);
    const toggle = rows[0]!.querySelector("button")!;
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(rows[0]!.textContent).not.toContain("The secret expires");
    await click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(rows[0]!.textContent).toContain("The secret expires, and at most 4 are live.");
    expect(rows[0]!.textContent).toContain("pairing");
    await click(toggle);
    expect(rows[0]!.textContent).not.toContain("The secret expires");
    // A point with nothing behind it is not a button.
    expect(rows[1]!.querySelector("button")).toBeNull();
  });

  it("leaves the points of a block without tones unmarked, and a note without a kind plain", async () => {
    const body = await bodyOf();
    expect(body.querySelectorAll("[data-point] [data-mark]")).toHaveLength(0);
    expect(body.querySelector("[data-point][data-tone]")).toBeNull();
    expect(body.querySelector("[data-kind]")).toBeNull();
  });

  it("marks each point of a block with tones, and draws a note's kind with its icon", async () => {
    const container = await page("pane=section&section=sec_encryption");
    const body = reading(container).querySelector<HTMLElement>("[data-section-body]")!;
    const rows = [...body.querySelectorAll<HTMLElement>("[data-point]")];
    expect(rows.map((row) => row.dataset.tone ?? "plain")).toEqual(["good", "bad", "muted"]);
    // Every line leads with a marker, and a toned one says what it means.
    for (const row of rows) expect(row.querySelectorAll("[data-mark]")).toHaveLength(1);
    expect(rows[1]!.querySelector(".sr-only")?.textContent).toBe("fails or is refused: ");
    const notes = [...body.querySelectorAll<HTMLElement>('[data-block="note"] [data-kind]')];
    expect(notes.map((note) => note.dataset.kind)).toEqual(["decision", "caveat", "follow_up"]);
    expect(notes[0]!.querySelector("svg")).not.toBeNull();
    expect(notes[0]!.textContent).toBe(
      "Decision. Noise IK rather than TLS to the relay, so the relay never holds a key.",
    );
  });

  it("draws a section's prose and points blocks", async () => {
    const container = await page("pane=section&section=sec_allowlist");
    const body = reading(container).querySelector<HTMLElement>("[data-section-body]")!;
    expect(
      [...body.querySelectorAll<HTMLElement>("[data-block]")].map((each) => each.dataset.block),
    ).toEqual(["prose", "points"]);
    expect(body.querySelector('[data-block="points"] strong')?.textContent).toBe(
      "Deny by default.",
    );
  });

  it("leads with the current value and keeps the old one beside it", async () => {
    const table = tileOf("dg_relay_runs");
    const data = table.data as { columns: string[]; rows: unknown[][] };
    const container = await card({
      ...table,
      data: {
        ...data,
        rows: [["run 1", { text: "5 minutes", was: "10 minutes" }, { text: "plain" }]],
      },
    });
    const cell = container.querySelector("tbody td [data-changed]")!;
    expect(cell.querySelector(".matrix-was")?.textContent).toContain("Before 10 minutes");
    expect(cell.querySelector("strong")?.textContent).toContain("5 minutes");
    expect(container.querySelectorAll("tbody td")[2]?.querySelector("[data-changed]")).toBeNull();
  });

  it("marks changed values and filters down to their rows", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: {
        ...(table.data as object),
        rows: [
          ["run 1", { text: "5 minutes", was: "10 minutes" }, "ok"],
          ["run 2", "1 minute", "ok"],
          ["run 3", "2 minutes", "ok"],
        ],
      },
    });
    const rows = [...container.querySelectorAll<HTMLElement>("tbody tr")];
    expect(rows[0]?.querySelector("[data-changed]")).not.toBeNull();
    expect(rows[1]?.querySelector("[data-changed]")).toBeNull();
    expect(container.textContent).toContain("1 changed row");
    const only = container.querySelector<HTMLInputElement>('input[role="switch"]');
    expect(only?.checked).toBe(false);
    await click(only as HTMLElement);
    expect(only?.checked).toBe(true);
    expect(container.querySelectorAll("tbody tr")).toHaveLength(1);
    expect(container.querySelector("tbody")?.textContent).toContain("run 1");
  });

  it("unfolds a long table when it shows only changes, so a changed row below the fold shows", async () => {
    const table = tileOf("dg_relay_runs");
    const rows: unknown[][] = Array.from({ length: 12 }, (_, at) => [
      `run ${at}`,
      `relay ${at}`,
      "ok",
    ]);
    rows[10] = ["run 10", { text: "moved", was: "relay" }, "ok"];
    const container = await card({ ...table, data: { ...(table.data as object), rows } });
    expect(container.querySelectorAll("tbody tr")).toHaveLength(8);
    expect(container.textContent).toContain("4 more rows · 1 changed");
    await click(container.querySelector<HTMLElement>('input[role="switch"]')!);
    expect(container.querySelectorAll("tbody tr")).toHaveLength(1);
    expect(container.querySelector("tbody")?.textContent).toContain("run 10");
  });

  it("marks a changed row in a one-column table", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: { columns: ["Step"], rows: [[{ text: "Pair", was: "Scan" }], ["Offer"]], source: [] },
    });
    expect(container.querySelector("[data-changed]")?.textContent).toContain("Now PairBefore Scan");
    const numbers = await card({
      ...table,
      data: { columns: ["Limit"], rows: [[{ text: "10", was: "5" }], ["20"]], source: [] },
    });
    expect(numbers.querySelector("[data-changed]")?.textContent).toContain("Now 10Before 5");
  });

  it("keeps a number column right-aligned when a cell holds a dash", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: {
        ...(table.data as object),
        rows: [
          ["a", "250 milliseconds", "x"],
          ["b", "—", "y"],
          ["c", "1,000 req/s", "z"],
        ],
      },
    });
    const cells = [...container.querySelectorAll<HTMLElement>("tbody tr")[0]!.children];
    expect(cells[1]?.className).toContain("text-right");
  });

  it("right-aligns a table's number columns and tints its repeated values", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: {
        ...(table.data as object),
        rows: [
          ["phone", "65,535 bytes", "Closed"],
          ["daemon", "4 KiB", "Closed"],
          ["hello", "10 seconds", "Rejected"],
          ["budget", "$2.00", "Closed"],
        ],
      },
    });
    const cells = [...container.querySelectorAll<HTMLElement>("tbody tr")[0]!.children];
    expect(cells[1]?.className).toContain("text-right");
    expect(cells[1]?.className).toContain("tabular-nums");
    const tints = [...container.querySelectorAll<HTMLElement>(".table-tint")];
    expect(tints.map((each) => each.dataset.tint)).toEqual(["0", "0", "1", "0"]);
  });

  it("gives a table's columns their own tints, so no two values share a colour", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: {
        ...(table.data as object),
        rows: [
          ["phone", "Open", "Closed"],
          ["daemon", "Open", "Closed"],
          ["hello", "Shut", "Rejected"],
          ["budget", "Open", "Closed"],
        ],
      },
    });
    expect(container.querySelectorAll("tbody tr")).toHaveLength(3);
    expect(container.querySelectorAll(".matrix-labels li")).toHaveLength(2);
    await click(button(container, "Full table"));
    const tints = [...container.querySelectorAll<HTMLElement>(".table-tint")];
    expect(tints.map((each) => `${each.textContent} ${each.dataset.tint}`)).toEqual([
      "Open 0",
      "Closed 2",
      "Open 0",
      "Closed 2",
      "Shut 1",
      "Rejected 3",
      "Open 0",
      "Closed 2",
    ]);
  });

  it("doesn't tint a table whose columns share a value", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: {
        ...(table.data as object),
        rows: [
          ["Unset", "No limit", "The file's limit"],
          ["0", "No limit", "No limit"],
          ["1 to 240 minutes", "Its minutes", "Its minutes"],
          ["Out of range", "No limit", "The file's limit"],
        ],
      },
    });
    expect(container.querySelectorAll(".table-tint")).toHaveLength(0);
  });

  it("leaves a column untinted when the table has no tints left for it", async () => {
    const table = tileOf("dg_relay_runs");
    const container = await card({
      ...table,
      data: {
        ...(table.data as object),
        rows: [
          ["a", "One", "Four"],
          ["b", "Two", "Five"],
          ["c", "Three", "Four"],
          ["d", "One", "Five"],
        ],
      },
    });
    const tints = [...container.querySelectorAll<HTMLElement>(".table-tint")];
    expect(tints.map((each) => each.textContent)).toEqual(["One", "Two", "Three", "One"]);
  });

  it("makes a flow's steps with a detail clickable and shows the clicked step's detail", async () => {
    const flow = tileOf("dg_pairing");
    const container = await card({
      ...flow,
      data: {
        lanes: [
          {
            steps: [
              { title: "Offer", more: "A secret is made." },
              { title: "Scan" },
              { title: "Pair", more: "The phone is stored by its key." },
            ],
          },
        ],
        source: [],
      },
    });
    const boxes = [...container.querySelectorAll<HTMLButtonElement>("button.route-step")];
    expect(boxes.map((each) => each.textContent)).toEqual(["01Offer", "03Pair"]);
    expect(container.querySelectorAll(".route-main li")[1]?.querySelector("button")).toBeNull();
    expect(boxes.map((each) => each.getAttribute("aria-expanded"))).toEqual(["false", "false"]);
    expect(container.querySelector(".route-more")).toBeNull();
    await click(boxes[1]!);
    expect(boxes[1]?.getAttribute("aria-expanded")).toBe("true");
    expect(boxes[1]?.closest("li")?.textContent).toContain("The phone is stored by its key.");
    await click(boxes[0]!);
    expect(boxes[0]?.closest("li")?.textContent).toContain("A secret is made.");
    expect(container.querySelectorAll(".route-more")).toHaveLength(2);
    await click(boxes[0]!);
    expect(container.textContent).not.toContain("A secret is made.");
    await click(button(container, "All details"));
    expect(container.querySelectorAll(".route-more")).toHaveLength(2);
    await click(button(container, "Collapse details"));
    expect(container.querySelector(".route-more")).toBeNull();
  });
  it("highlights a flow's new steps without losing the rest of the path", async () => {
    const flow = tileOf("dg_pairing");
    const container = await card({
      ...flow,
      data: {
        lanes: [
          {
            steps: [
              { title: "Offer", tone: "new" },
              { title: "Scan", tone: "good" },
              { title: "Pair" },
            ],
          },
        ],
        source: [],
      },
    });
    const steps = [...container.querySelectorAll<HTMLElement>(".route-main li")];
    expect(steps[0]?.textContent).toContain("New");
    expect(steps[1]?.textContent).not.toContain("New");
    expect(steps[1]?.textContent).toContain("Allowed or successful");
    const toggle = button(container, "Highlight new");
    await click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    expect(container.querySelectorAll(".routes[data-changes] [data-station]")).toHaveLength(3);
    await click(toggle);
    expect(container.querySelector(".routes[data-changes]")).toBeNull();
  });
});

describe("j and k on Files changed", () => {
  const nav = (container: HTMLElement) =>
    pane(container).querySelector<HTMLElement>('nav[aria-label="Changed files"]')!;
  /** The files in the order the tree shows them. */
  const listed = (container: HTMLElement) =>
    [...nav(container).querySelectorAll<HTMLElement>("li[title]")].map(
      (row) => row.getAttribute("title")!,
    );
  const openFile = (container: HTMLElement) =>
    pane(container).querySelector("#review-view-file")?.getAttribute("aria-label");
  const key = (direction: "next" | "previous") =>
    act(async () => {
      steps.current?.item?.[direction]?.go();
    });
  const hideTests = async (container: HTMLElement) => {
    await click(pane(container).querySelector<HTMLElement>('summary[aria-label^="Filter files"]')!);
    const tests = [
      ...pane(container).querySelectorAll<HTMLElement>('[role="menuitemcheckbox"]'),
    ].find((each) => each.querySelector(".filter-menu-label")?.textContent === "Tests")!;
    await click(tests);
  };

  it("steps through the files in the tree's order and stops at the ends", async () => {
    const container = await page("pane=tile&tile=code");
    const order = listed(container);
    expect(order.length).toBeGreaterThan(3);
    // Open the first file as a click on its row does.
    await click(nav(container).querySelector<HTMLElement>(`li[title="${order[0]}"] button`)!);
    expect(openFile(container)).toBe(order[0]);
    await key("previous");
    expect(openFile(container)).toBe(order[0]);
    for (const path of order.slice(1)) {
      await key("next");
      expect(openFile(container)).toBe(path);
      // Its row is marked.
      expect(
        nav(container).querySelector(`li[title="${path}"] button`)?.getAttribute("aria-pressed"),
      ).toBe("true");
    }
    await key("next");
    expect(openFile(container)).toBe(order.at(-1));
    await key("previous");
    expect(openFile(container)).toBe(order.at(-2));
  });

  it("steps over the files a filter changed on the page leaves out", async () => {
    const container = await page("pane=tile&tile=code");
    const all = listed(container);
    await hideTests(container);
    const kept = listed(container);
    expect(kept.length).toBeLessThan(all.length);
    await click(nav(container).querySelector<HTMLElement>(`li[title="${kept[0]}"] button`)!);
    for (const path of kept.slice(1)) {
      await key("next");
      expect(openFile(container)).toBe(path);
    }
  });

  it("goes from a file the filter leaves out to the first file shown", async () => {
    const container = await page(
      "pane=tile&tile=code&tile_item=oss%2Finternal%2Fuiserver%2Fremote_test.go",
    );
    await hideTests(container);
    expect(openFile(container)).toBe("oss/internal/uiserver/remote_test.go");
    await key("next");
    expect(openFile(container)).toBe(listed(container)[0]);
  });

  it("keeps marking blocks on a section", async () => {
    await page("pane=section&section=sec_pairing");
    expect(steps.current?.item?.next?.label).toBe("Next item");
    expect(steps.current?.item?.previous?.label).toBe("Previous item");
  });
});

/** #1303 cut down to a change small enough to read whole: one section, its
 *  one 49-line hunk, a risk of 1 and a verdict with no points. */
function smallReview(over: Partial<ReviewV2> = {}): ReviewV2 {
  const section = REVIEW_1303.sections.find((each) => each.hunks.includes("h_routes"))!;
  return {
    ...REVIEW_1303,
    summary: {
      ...REVIEW_1303.summary,
      verdict: { decision: "approve", text: "Safe to merge as it is.", points: [] },
      risk_score: { ...REVIEW_1303.summary.risk_score!, score: 1, reasons: [] },
    },
    overview: { ...REVIEW_1303.overview, screenshots: [], videos: [], diagram: null },
    sections: [{ ...section, hunks: ["h_routes"], risks: [] }],
    tiles: [],
    index: {
      ...REVIEW_1303.index,
      hunks: REVIEW_1303.index.hunks.filter((hunk) => hunk.id === "h_routes"),
    },
    ...over,
  };
}

describe("a brief, for a small change", () => {
  it("drops How it works from the rail and reads whole on the Overview", async () => {
    const small = smallReview();
    const container = await page("", review1303(small));
    expect(railRows(container).map(rowLabel)).toEqual(["Overview", "Files changed"]);
    const view = panel(container);
    const text = view.textContent ?? "";
    const order = [
      "A paired phone can now reach the daemon",
      "Safe to merge as it is.",
      "Deny by default.",
      "The change",
      "remoteRoutes is what a paired phone may ask of the daemon",
      "What was asked",
      "Where this fits",
    ].map((part) => text.indexOf(part));
    expect(order.every((at) => at >= 0)).toBe(true);
    expect(order).toEqual(order.toSorted((a, b) => a - b));
    // The verdict's line stands in the card; the section's risks are on the
    // page itself, so the card lists none.
    expect(view.querySelector('[aria-label="Risk"] [data-verdict]')?.textContent).toBe(
      "Safe to merge as it is.",
    );
    expect(view.querySelector('[aria-label="Risk"] li[data-check="risk"]')).toBeNull();
    // What the section says comes before the diff, without the gist that
    // would restate the summary above it.
    const section = view.querySelector<HTMLElement>("[data-brief-section]")!;
    expect(section.querySelector("[data-section-body]")).not.toBeNull();
    expect(section.querySelector("[data-section-gist]")).toBeNull();
    // The context waits folded at the end.
    const context = view.querySelector<HTMLDetailsElement>("details[data-brief-context]")!;
    expect(context.open).toBe(false);
    expect(context.textContent).toContain("Area");
  });

  it("shows the Overview for an address that names its section", async () => {
    const small = smallReview();
    const container = await page(
      `pane=section&section=${small.sections[0]!.id}`,
      review1303(small),
    );
    expect(railRow(container, "Overview").getAttribute("aria-pressed")).toBe("true");
    expect(panel(container).querySelector("[data-brief-section]")).not.toBeNull();
  });

  it("keeps the full layout for a change with more to read", async () => {
    const section = smallReview().sections[0]!;
    for (const review of [
      // A second section.
      smallReview({ sections: [section, { ...section, id: "sec_other", title: "Other" }] }),
      // A risk worth a closer look.
      smallReview({
        summary: {
          ...smallReview().summary,
          risk_score: { ...REVIEW_1303.summary.risk_score!, score: 3 },
        },
      }),
      // More lines than read at a glance.
      smallReview({ index: REVIEW_1303.index }),
    ]) {
      const container = await page("", review1303(review));
      expect(railRows(container).map(rowLabel)).toContain("How it works");
      expect(panel(container).querySelector("[data-brief-section]")).toBeNull();
      act(() => root?.unmount());
      root = null;
      document.body.replaceChildren();
    }
  });
});
