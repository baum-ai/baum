// @vitest-environment jsdom
import { act, type ReactNode, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import example from "../../../schema/review-example.json" with { type: "json" };
import { type SearchUpdate, UrlStateProvider } from "../navigation";
import type { Block, LoadReviewVersion, ReviewDocument } from "../review-document";
import { ReviewViewer } from "./review-viewer";
import { AttachmentUrlProvider } from "../host";

declare global {
  var IS_REACT_ACT_ENVIRONMENT: boolean;
}

let root: Root | null = null;

beforeAll(() => {
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  // jsdom lays nothing out and observes nothing; the viewer only needs the
  // observers to exist.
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
  // Nor does it match media: every query reads as false, a narrow window.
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
  localStorage.clear();
});

const current = example as unknown as ReviewDocument;

/** The same review one version earlier, before the double-ack fix was added. */
function earlier(): ReviewDocument {
  const document = structuredClone(current);
  document.review.version = 2;
  document.review.previous_version = 1;
  document.sections = document.sections.filter((section) => section.id !== "sec_ackfix");
  return document;
}

/** The URL state a host keeps in its router, held here in component state. */
function Host({
  initial = "",
  onUpdate,
  children,
}: {
  initial?: string;
  onUpdate?: () => void;
  children: ReactNode;
}) {
  const [search, setSearch] = useState(() => new URLSearchParams(initial));
  const update = (change: SearchUpdate) => {
    onUpdate?.();
    setSearch((value) => change(value));
  };
  return <UrlStateProvider value={{ search, update }}>{children}</UrlStateProvider>;
}

/** A host that shows the URL it is asked to write a frame later, as a
 *  router's navigation does. */
function LateHost({ initial = "", children }: { initial?: string; children: ReactNode }) {
  const [search, setSearch] = useState(() => new URLSearchParams(initial));
  const update = (change: SearchUpdate) => setTimeout(() => setSearch((value) => change(value)), 0);
  return <UrlStateProvider value={{ search, update }}>{children}</UrlStateProvider>;
}

async function render(node: ReactNode) {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(node));
  return container;
}

function rows(container: HTMLElement, list: string) {
  return [...container.querySelectorAll(`#${list} button[aria-pressed]`)].map(
    (row) => row.textContent,
  );
}

/** A rail row's text without the review score badge that follows its title. */
function titles(labels: (string | null)[]) {
  return labels.map((label) => label?.replace(/\d+Review score.*$/, ""));
}

/** The review pane's source chip whose text starts with text. */
function sourceChip(container: HTMLElement, text: string) {
  return [...container.querySelectorAll<HTMLAnchorElement>("#review-section a")].find((link) =>
    link.textContent?.startsWith(text),
  )!;
}

describe("ReviewViewer without host slots", () => {
  it("opens an image's source session at its owning turn, even without a compact prompt entry", async () => {
    const snapshot = structuredClone(current);
    const section = snapshot.sections[0]!;
    const id = "att_0123456789abcdef0123456789abcdef";
    snapshot.index.attachments = [
      {
        id,
        position: 1,
        content_type: "image/png",
        width: 1,
        height: 1,
        origins: [
          { session: "native", turn: 7, input: "image-only", kind: "human_input", position: 1 },
        ],
      },
    ];
    section.blocks = [
      {
        kind: "images",
        items: [{ attachment: id, caption: "Native screenshot" }],
        source: [{ type: "attachment", id }],
      },
    ];
    const container = await render(
      <Host initial={`pane=section&section=${section.id}`}>
        <AttachmentUrlProvider resolve={(attachmentId) => `/images/${attachmentId}`}>
          <ReviewViewer
            document={snapshot}
            sessions={{
              state: { status: "ready", items: [{ id: "native", label: "Native session" }] },
              renderPane: (selected, _actions, focusTurn) => (
                <p>
                  Session {selected}, turn {focusTurn}
                </p>
              ),
            }}
          />
        </AttachmentUrlProvider>
      </Host>,
    );
    const link = [...container.querySelectorAll<HTMLAnchorElement>("a")].find(
      (item) => item.textContent === "Prompt 7",
    )!;
    expect(link).toBeDefined();
    expect(link.getAttribute("href")).toBe("#");
    await act(async () => link.click());
    expect(container.textContent).toContain("Session native, turn 7");
  });
  it("keeps a prompt link's turn while a host writes the URL late", async () => {
    const snapshot = structuredClone(current);
    const section = snapshot.sections[0]!;
    const id = "att_0123456789abcdef0123456789abcdef";
    snapshot.index.attachments = [
      {
        id,
        position: 1,
        content_type: "image/png",
        width: 1,
        height: 1,
        origins: [
          { session: "native", turn: 7, input: "image-only", kind: "human_input", position: 1 },
        ],
      },
    ];
    section.blocks = [
      {
        kind: "images",
        items: [{ attachment: id, caption: "Native screenshot" }],
        source: [{ type: "attachment", id }],
      },
    ];
    const container = await render(
      <LateHost initial={`pane=section&section=${section.id}`}>
        <AttachmentUrlProvider resolve={(attachmentId) => `/images/${attachmentId}`}>
          <ReviewViewer
            document={snapshot}
            sessions={{
              state: { status: "ready", items: [{ id: "native", label: "Native session" }] },
              renderPane: (selected, _actions, focusTurn) => (
                <p>
                  Session {selected}, turn {focusTurn}
                </p>
              ),
            }}
          />
        </AttachmentUrlProvider>
      </LateHost>,
    );
    const link = [...container.querySelectorAll<HTMLAnchorElement>("a")].find(
      (item) => item.textContent === "Prompt 7",
    )!;
    await act(async () => link.click());
    await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
    expect(container.textContent).toContain("Session native, turn 7");
  });

  it("hands a session to the host's own page, at the prompt a link names, when the host opens it", async () => {
    const snapshot = structuredClone(current);
    const section = snapshot.sections[0]!;
    const id = "att_0123456789abcdef0123456789abcdef";
    snapshot.index.attachments = [
      {
        id,
        position: 1,
        content_type: "image/png",
        width: 1,
        height: 1,
        origins: [
          { session: "native", turn: 7, input: "image-only", kind: "human_input", position: 1 },
        ],
      },
    ];
    section.blocks = [
      {
        kind: "images",
        items: [{ attachment: id, caption: "Native screenshot" }],
        source: [{ type: "attachment", id }],
      },
    ];
    const open = vi.fn(() => true);
    const container = await render(
      <Host initial={`pane=section&section=${section.id}`}>
        <AttachmentUrlProvider resolve={(attachmentId) => `/images/${attachmentId}`}>
          <ReviewViewer
            document={snapshot}
            sessions={{
              state: { status: "ready", items: [{ id: "native", label: "Native session" }] },
              renderPane: () => null,
              open,
            }}
          />
        </AttachmentUrlProvider>
      </Host>,
    );
    const link = [...container.querySelectorAll<HTMLAnchorElement>("a")].find(
      (item) => item.textContent === "Prompt 7",
    )!;
    await act(async () => link.click());
    expect(open).toHaveBeenCalledWith("native", 7);
  });
  it("hands the host a session link's turn from the URL, as quotes and decisions write it", async () => {
    const open = vi.fn(() => true);
    await render(
      <Host initial="pane=session&session=native&turn=4">
        <ReviewViewer
          document={current}
          sessions={{
            state: { status: "ready", items: [{ id: "native", label: "Native session" }] },
            renderPane: () => null,
            open,
          }}
        />
      </Host>,
    );
    expect(open).toHaveBeenCalledWith("native", 4);
  });

  it("hands the host a session the page opened on once the host's sessions arrive", async () => {
    // As a host's: false until it knows the session.
    let known = false;
    const open = vi.fn(() => known);
    const view = (ready: boolean) => (
      <Host initial="pane=session&session=native">
        <ReviewViewer
          document={current}
          sessions={{
            state: ready
              ? { status: "ready", items: [{ id: "native", label: "Native session" }] }
              : { status: "loading" },
            renderPane: () => null,
            open,
          }}
        />
      </Host>
    );
    await render(view(false));
    expect(open).toHaveBeenCalledWith("native", undefined);
    known = true;
    await act(async () => root!.render(view(true)));
    expect(open).toHaveLastReturnedWith(true);
  });
  it("opens old risk links within their complete Changes section", async () => {
    const section = current.sections.find((item) => item.risks.length > 0)!;
    const risk = section.risks[0]!;
    const container = await render(
      <Host initial={`pane=risk&risk_section=${section.id}&risk_id=${risk.id}`}>
        <ReviewViewer document={current} />
      </Host>,
    );
    expect(container.querySelector("#review-section")?.getAttribute("aria-label")).toBe(
      section.title,
    );
    expect(container.querySelector("#review-risks")).toBeNull();
    expect(container.querySelector(`[id="${section.id}-${risk.id}"]`)).not.toBeNull();
  });

  it("hides obsolete changes until requested and keeps direct links usable", async () => {
    const snapshot = structuredClone(current);
    const obsolete = snapshot.sections[0]!;
    obsolete.derived.state = "stale";
    const container = await render(
      <Host initial={`pane=section&section=${obsolete.id}`}>
        <ReviewViewer document={snapshot} />
      </Host>,
    );
    const rail = container.querySelector("#review-changes")!;
    const oldRow = () =>
      [...rail.querySelectorAll<HTMLButtonElement>("button")].find((button) =>
        button.textContent?.includes(obsolete.title),
      );
    expect(oldRow()).toBeDefined();
    expect(oldRow()!.parentElement!.parentElement!.className).toContain("grayscale");
    const hide = [...rail.querySelectorAll<HTMLButtonElement>("button")].find(
      (button) => button.textContent === "Hide obsolete changes",
    )!;
    await act(async () => hide.click());
    expect(oldRow()).toBeUndefined();
    const reveal = [...rail.querySelectorAll<HTMLButtonElement>("button")].find((button) =>
      button.textContent?.startsWith("View obsolete changes"),
    )!;
    expect(reveal.getAttribute("aria-expanded")).toBe("false");
    await act(async () => reveal.click());
    expect(oldRow()).toBeDefined();
    expect(reveal.getAttribute("aria-expanded")).toBe("true");
  });
  it("expands and highlights a linked decision, including when it is clicked again", async () => {
    const snapshot = structuredClone(current);
    const section = snapshot.sections.find((candidate) =>
      candidate.blocks.some((block) => block.kind === "decisions"),
    )!;
    const block = section.blocks.find((candidate) => candidate.kind === "decisions") as Extract<
      Block,
      { kind: "decisions" }
    >;
    const decision = block.items[0]!;
    decision.title = "A focused decision";
    const animate = vi.fn(() => ({ cancel: vi.fn() }));
    const originalAnimate = HTMLElement.prototype.animate;
    HTMLElement.prototype.animate = animate as unknown as typeof HTMLElement.prototype.animate;
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      callback(0);
      return 1;
    });
    vi.stubGlobal("cancelAnimationFrame", vi.fn());
    try {
      const container = await render(
        <Host initial={`pane=section&section=${section.id}&decision=${decision.id}`}>
          <ReviewViewer document={snapshot} />
        </Host>,
      );
      const disclosure = container.querySelector<HTMLDetailsElement>(
        `[id="${section.id}-${decision.id}"] > details`,
      )!;
      expect(disclosure.open).toBe(true);
      expect(animate).toHaveBeenCalledTimes(1);
      const activity = [...container.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(
        (tab) => tab.textContent === "Activity",
      )!;
      await act(async () => activity.click());
      disclosure.open = false;
      const link = [
        ...container.querySelectorAll<HTMLButtonElement>('section[aria-label="Decisions"] button'),
      ].find((button) => button.textContent?.includes("A focused decision"))!;
      await act(async () => link.click());
      expect(disclosure.open).toBe(true);
      expect(animate).toHaveBeenCalledTimes(2);
      disclosure.open = false;
      await act(async () =>
        root!.render(
          <Host initial={`pane=section&section=${section.id}&decision=${decision.id}`}>
            <ReviewViewer document={structuredClone(snapshot)} />
          </Host>,
        ),
      );
      expect(disclosure.open).toBe(false);
      expect(animate).toHaveBeenCalledTimes(2);
      expect(animate.mock.results[1]!.value.cancel).not.toHaveBeenCalled();
    } finally {
      act(() => root?.unmount());
      root = null;
      if (originalAnimate) HTMLElement.prototype.animate = originalAnimate;
      else Reflect.deleteProperty(HTMLElement.prototype, "animate");
      vi.unstubAllGlobals();
    }
  });
  it("renders the example document on its own", async () => {
    const container = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );

    expect(container.querySelector("h1")?.textContent).toBe(
      "#212 Add retry budgets and a dead-letter queue",
    );
    expect(container.textContent).toContain("Review v3 · Current");
    expect(container.querySelector("header")?.textContent).not.toContain("Review v3");
    const category = container.querySelector("h1")?.nextElementSibling;
    expect(category?.textContent).toBe("Feature");
    expect(container.querySelector("#review-section")?.textContent).not.toContain("Feature");
    // The Summary opens by default and leads with the review's own summary.
    expect(container.querySelector("#review-section")?.getAttribute("aria-label")).toBe("Summary");
    expect(container.querySelector("#review-section")?.textContent).toContain(
      current.summary.text.slice(0, 60),
    );
    // Sections carry review scores, so the rail lists them from the highest
    // score down, with the section that has no score (Obsolete) last.
    expect(titles(rows(container, "review-changes"))).toEqual([
      "Operator-only dead-letter endpoints",
      "Retry policy and backoff",
      "Dead-letter store and migration",
      "Second ack is ignored",
      "Docs and dependency bump",
      "Mechanical changes",
    ]);
    expect(container.querySelector("#review-risks")).toBeNull();
    expect(
      container.querySelector('#review-changes [aria-label="High or critical risks"]'),
    ).not.toBeNull();
    // Without a resolver nothing is drawn for an attachment.
    expect(container.querySelectorAll("img")).toHaveLength(0);
    // One version only: no version menu.
    expect(container.querySelector('[aria-label="Review version"]')).toBeNull();
    // Every hosted feature is absent rather than empty or failed.
    const groups = [
      ...container.querySelectorAll(
        'nav[aria-label="Review sections"] button[aria-expanded][aria-controls]',
      ),
    ].map((row) => row.textContent);
    expect(groups).toEqual(["Changes6"]);
    const tabs = [...container.querySelectorAll('[role="tab"]')].map((tab) => tab.textContent);
    expect(tabs).toEqual(["Details", "Activity"]);
    // Without a conversation nothing is named after one.
    expect(container.querySelector('section[aria-label="Side pane"]')).not.toBeNull();
    expect(container.textContent).not.toContain("General");
    const named = [...container.querySelectorAll("[aria-label]")].map((element) =>
      element.getAttribute("aria-label"),
    );
    expect([container.textContent, ...named].join(" ")).not.toMatch(/[Cc]onversation/);
    expect(container.querySelector('[role="alert"]')).toBeNull();
  });

  it("keeps the review's own order for a document without review scores", async () => {
    const unscored = structuredClone(current);
    for (const section of unscored.sections) delete section.derived.review_score;
    const container = await render(
      <Host>
        <ReviewViewer document={unscored} />
      </Host>,
    );
    expect(rows(container, "review-changes")).toEqual([
      "Retry policy and backoff",
      "Operator-only dead-letter endpoints",
      "Dead-letter store and migration",
      "Docs and dependency bump",
      "Mechanical changes",
      "Second ack is ignored",
    ]);
  });

  it("opens a section from the rail", async () => {
    const container = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );
    const row = [...container.querySelectorAll("#review-changes button")].find((button) =>
      button.textContent?.startsWith("Operator-only dead-letter endpoints"),
    ) as HTMLButtonElement;
    await act(async () => row.click());
    expect(container.querySelector("#review-section")?.getAttribute("aria-label")).toBe(
      "Operator-only dead-letter endpoints",
    );
  });

  it("steps through the Summary and then each section in the rail's order", async () => {
    const container = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );
    // Each row's title, without the score badge beside it.
    const rail = [...container.querySelectorAll("#review-changes button[aria-pressed]")].map(
      (button) => button.querySelector("[title]")?.getAttribute("title"),
    );
    const step = (name: "Previous" | "Next") =>
      container.querySelector<HTMLButtonElement>(`button[aria-label^="${name}"]`)!;
    const paneName = () => container.querySelector("#review-section")?.getAttribute("aria-label");
    const sheet = container.querySelector("#review-rail")!;
    const opener = container.querySelector<HTMLButtonElement>('[aria-controls="review-rail"]')!;

    expect(paneName()).toBe("Summary");
    expect(step("Previous").disabled).toBe(true);
    expect(step("Next").getAttribute("aria-label")).toBe(`Next: ${rail[0]}`);
    await act(async () => step("Next").click());
    expect(paneName()).toBe(rail[0]);
    expect(opener.textContent).toContain(`1 of ${rail.length}`);
    // The pane's own foot offers the same step on.
    const foot = container.querySelector('nav[aria-label="Next in review"]')!;
    expect(foot.textContent).toContain(rail[1]);
    await act(async () => step("Next").click());
    expect(paneName()).toBe(rail[1]);
    await act(async () => step("Previous").click());
    expect(paneName()).toBe(rail[0]);

    // The sheet closes once a place is picked from it, and on Escape.
    await act(async () => opener.click());
    expect(sheet.className).toContain("block");
    expect(opener.getAttribute("aria-expanded")).toBe("true");
    const row = [...sheet.querySelectorAll("#review-changes button")].find(
      (button) => button.querySelector("[title]")?.getAttribute("title") === rail[2],
    ) as HTMLButtonElement;
    await act(async () => row.click());
    expect(paneName()).toBe(rail[2]);
    expect(opener.getAttribute("aria-expanded")).toBe("false");
    await act(async () => opener.click());
    await act(async () => document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })));
    expect(opener.getAttribute("aria-expanded")).toBe("false");

    // The side pane is a sheet of its own, opened from the same bar, and only
    // one sheet is open at a time.
    const aside = container.querySelector("#review-aside")!;
    const asideOpener = container.querySelector<HTMLButtonElement>(
      '[aria-controls="review-aside"]',
    )!;
    // The example's CI is failing and a thread is open, which the button
    // flags from the bar.
    expect(asideOpener.getAttribute("aria-label")).toBe(
      "Details: CI checks failing, review threads unresolved",
    );
    expect(aside.className).toMatch(/(^| )hidden( |$)/);
    await act(async () => asideOpener.click());
    expect(aside.className).not.toMatch(/(^| )hidden( |$)/);
    expect(asideOpener.getAttribute("aria-expanded")).toBe("true");
    await act(async () => opener.click());
    expect(asideOpener.getAttribute("aria-expanded")).toBe("false");
    await act(async () => document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })));
    // Going somewhere else closes it, as a pick from the rail does.
    await act(async () => asideOpener.click());
    await act(async () => step("Next").click());
    expect(asideOpener.getAttribute("aria-expanded")).toBe("false");
  });
});

describe("ReviewViewer with an earlier version", () => {
  it.each(["prose", "recommendation"])(
    "jumps to the comparison pane whose %s chip names a shared item",
    async (from) => {
      const latest = structuredClone(current);
      const historical = earlier();
      const sectionId = "sec_retry";
      for (const snapshot of [latest, historical]) {
        const section = snapshot.sections.find((item) => item.id === sectionId)!;
        const decisions = section.blocks.find((block) => block.kind === "decisions") as Extract<
          Block,
          { kind: "decisions" }
        >;
        decisions.items[0]!.id = "dec_snapshot";
        snapshot.summary.text =
          from === "prose" ? "Inspect dec_snapshot." : "Inspect the decision.";
        snapshot.summary.recommendation =
          from === "recommendation"
            ? { decision: "look_first", text: "Inspect the decision.", refs: ["dec_snapshot"] }
            : null;
        section.summary!.text = "Inspect dec_snapshot.";
      }
      const targets: string[] = [];
      const animate = vi.fn(function (this: HTMLElement) {
        targets.push(this.id);
        return { cancel: vi.fn() };
      });
      const originalAnimate = HTMLElement.prototype.animate;
      HTMLElement.prototype.animate = animate as unknown as typeof HTMLElement.prototype.animate;
      vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
        callback(0);
        return 1;
      });
      vi.stubGlobal("cancelAnimationFrame", vi.fn());
      try {
        const container = await render(
          <Host initial="review=2&compare=1">
            <ReviewViewer
              document={latest}
              versions={[2]}
              loadVersion={async () => ({ status: "ready", document: historical })}
            />
          </Host>,
        );
        const oldPane = container.querySelector('[aria-label="Historical comparison v2"]')!;
        const oldChip = () =>
          oldPane.querySelector<HTMLButtonElement>('[title="Decision dec_snapshot"]')!;
        await act(async () => oldChip().click());
        expect(targets).toEqual(["history-v2-sec_retry-dec_snapshot"]);
        const disclosure = (id: string) =>
          container.querySelector<HTMLDetailsElement>(`[id="${id}"] > details`)!;
        expect(disclosure("history-v2-sec_retry-dec_snapshot").open).toBe(true);
        expect(disclosure("sec_retry-dec_snapshot").open).toBe(false);

        const currentChip = container.querySelector<HTMLButtonElement>(
          '#review-section [title="Decision dec_snapshot"]',
        )!;
        await act(async () => currentChip.click());
        expect(targets.at(-1)).toBe("sec_retry-dec_snapshot");
        expect(disclosure("sec_retry-dec_snapshot").open).toBe(true);
        await act(async () => oldChip().click());
        expect(targets.at(-1)).toBe("history-v2-sec_retry-dec_snapshot");
      } finally {
        act(() => root?.unmount());
        root = null;
        if (originalAnimate) HTMLElement.prototype.animate = originalAnimate;
        else Reflect.deleteProperty(HTMLElement.prototype, "animate");
        vi.unstubAllGlobals();
      }
    },
  );

  it.each([false, true])(
    "resolves historical prose against its own snapshot (compare: %s)",
    async (compare) => {
      const latest = structuredClone(current);
      const historical = earlier();
      historical.review.head = "0123456789abcdef0123456789abcdef01234567";
      const risk = structuredClone(latest.sections[0]!.risks[0]!);
      for (const [snapshot, sectionId, label, conclusion] of [
        [latest, "sec_api", "Current finding", "success"],
        [historical, "sec_retry", "Historical finding", "failure"],
      ] as const) {
        snapshot.sections
          .find((section) => section.id === sectionId)!
          .risks.push({
            ...risk,
            id: "rsk_snapshot",
            text: label,
          });
        const check = snapshot.index.checks[0]!;
        check.id = "check_run:987";
        check.head = snapshot.review.head;
        check.conclusion = conclusion;
        check.url = `https://github.com/${snapshot.review.repository}/actions/runs/${snapshot.review.version}`;
        snapshot.summary.text = "Inspect rsk_snapshot and check_run:987; also rsk_latest.";
      }
      latest.sections[0]!.risks.push({ ...risk, id: "rsk_latest", text: "Latest only finding" });

      const container = await render(
        <Host initial={`review=2${compare ? "&compare=1" : ""}`}>
          <ReviewViewer
            document={latest}
            versions={[2]}
            loadVersion={async () => ({ status: "ready", document: historical })}
          />
        </Host>,
      );
      const oldPane = container.querySelector(
        `[aria-label="Historical ${compare ? "comparison" : "view"} v2"]`,
      )!;
      const oldRisk = oldPane.querySelector<HTMLButtonElement>('[title="Risk rsk_snapshot"]')!;
      expect(oldRisk.textContent).toBe("Historical finding");
      expect(oldPane.querySelector('[data-review-ref="check"]')?.textContent).toContain("Failure");
      expect(oldPane.querySelector('[data-review-ref="check"]')?.getAttribute("href")).toBe(
        `https://github.com/${historical.review.repository}/actions/runs/2`,
      );
      expect(oldPane.textContent).toContain("rsk_latest");
      expect(oldPane.querySelector('[title="Risk rsk_latest"]')).toBeNull();
      if (compare) {
        const newPane = container.querySelector("#review-section")!;
        expect(newPane.querySelector('[title="Risk rsk_snapshot"]')?.textContent).toBe(
          "Current finding",
        );
        expect(newPane.querySelector('[data-review-ref="check"]')?.textContent).toContain(
          "Success",
        );
        expect(newPane.querySelector('[title="Risk rsk_latest"]')?.textContent).toBe(
          "Latest only finding",
        );
      }

      await act(async () => oldRisk.click());
      expect(oldPane.querySelector("h2")?.textContent).toBe(
        historical.sections.find((section) => section.id === "sec_retry")!.title,
      );
      expect(oldPane.querySelector('[id$="sec_retry-rsk_snapshot"]')).not.toBeNull();
    },
  );

  it("compares the current version with one loaded through loadVersion", async () => {
    const loadVersion = vi.fn<LoadReviewVersion>(async () => ({
      status: "ready",
      document: earlier(),
    }));
    const shown = vi.fn<(versions: number[]) => void>();
    const container = await render(
      <Host>
        <ReviewViewer
          document={current}
          versions={[2]}
          loadVersion={loadVersion}
          onVersionsShown={shown}
        />
      </Host>,
    );
    expect(container.querySelector('[aria-label="Review version"]')?.textContent).toContain(
      "Review v3 · Current",
    );
    expect(shown).toHaveBeenLastCalledWith([3]);

    const compare = container.querySelector('[aria-label="Compare v2"]') as HTMLInputElement;
    await act(async () => compare.click());

    expect(loadVersion).toHaveBeenCalledWith(2);
    expect(container.textContent).toContain("Comparing current v3 with v2");
    expect(container.textContent).toContain("1 new section");
    expect(container.textContent).toContain("Historical · Review v2");
    // The section only the current version has is marked new in the rail.
    const added = [...container.querySelectorAll("#review-changes button")].find((button) =>
      button.textContent?.startsWith("Second ack is ignored"),
    );
    expect(added?.textContent).toContain("New");
    expect(shown).toHaveBeenLastCalledWith([3, 2]);
  });

  it("reads an earlier version alone from the URL", async () => {
    const container = await render(
      <Host initial="review=2">
        <ReviewViewer
          document={current}
          versions={[2]}
          loadVersion={async () => ({ status: "ready", document: earlier() })}
        />
      </Host>,
    );
    expect(container.textContent).toContain("Viewing historical review v2 · Read only");
    // The rail follows the version being read, which has no double-ack fix.
    expect(rows(container, "review-changes")).not.toContain("Second ack is ignored");
  });
});

describe("ReviewViewer with host slots", () => {
  it("draws what the host supplies beside the document", async () => {
    const container = await render(
      <Host initial="pane=section&section=sec_api">
        <ReviewViewer
          document={current}
          header={{ approval: <span>Approved</span>, statistics: <p>12 files</p> }}
          checks={{
            renderSection: ({ id }) => <input type="checkbox" aria-label={`Read ${id}`} />,
            renderRisk: () => null,
            sectionRead: (id) => id === "sec_retry",
            riskRead: () => false,
          }}
          renderSectionAside={(id) => <p>Approvers of {id}</p>}
          files={{
            files: [{ id: "f1", path: "a.go", viewed: true }],
            loading: false,
            failed: false,
            retry: () => {},
            renderTree: ({ files }) => <p>{files.length} file</p>,
            renderFiles: ({ files }) => <p>Diffs of {files.length} file</p>,
          }}
          sessions={{ state: { status: "loading" }, renderPane: () => null }}
          conversation={(place) => <p>Discussing {place.viewedSectionId}</p>}
        />
      </Host>,
    );
    expect(container.textContent).toContain("Approved");
    expect(container.textContent).toContain("12 files");
    expect(container.textContent).toContain("Approvers of sec_api");
    expect(container.textContent).toContain("Discussing sec_api");
    expect(container.querySelector('[aria-label="Read sec_ackfix"]')).not.toBeNull();
    expect(container.querySelector('[aria-label="Changes, 1 of 6 read"]')).not.toBeNull();
    const groups = [
      ...container.querySelectorAll(
        'nav[aria-label="Review sections"] button[aria-expanded][aria-controls]',
      ),
    ].map((row) => row.textContent);
    // Files writes its total beside its read progress; Changes leaves it to
    // the progress alone.
    expect(groups).toEqual(["Changes6", "Files changed1", "Sessions"]);
    const tabs = [...container.querySelectorAll('[role="tab"]')].map((tab) => tab.textContent);
    expect(tabs).toEqual(["Chat", "Details", "Activity"]);
    expect(container.querySelector('section[aria-label="Conversation"]')).not.toBeNull();
    expect(container.textContent).toContain("Summary / General");
  });
});

/** Labels naming the version and section they were drawn for. */
const labels = (section: { id: string }, document: ReviewDocument) => (
  <a href={`/labels/${section.id}`}>
    v{document.review.version} {section.id}
  </a>
);

const head = (container: HTMLElement) => container.querySelector("header")?.textContent ?? "";

describe("ReviewViewer's review time estimate", () => {
  const withMinutes = (review_minutes: number | null | undefined) =>
    ({ ...current, summary: { ...current.summary, review_minutes } }) as ReviewDocument;

  it("states the estimate in the head when the document has one", async () => {
    const container = await render(
      <Host>
        <ReviewViewer document={withMinutes(7)} header={{ pullRequest: { repository: "a/b" } }} />
      </Host>,
    );
    expect(head(container)).toContain("~7 min to review");
    expect(
      container.querySelector(
        'header [title="Estimated time to read this review: about 7 minutes"]',
      ),
    ).not.toBeNull();
  });

  it("speaks of one minute in the singular", async () => {
    const container = await render(
      <Host>
        <ReviewViewer document={withMinutes(1)} />
      </Host>,
    );
    expect(head(container)).toContain("~1 min to review");
    expect(
      container.querySelector(
        'header [title="Estimated time to read this review: about 1 minute"]',
      ),
    ).not.toBeNull();
  });

  it("says nothing when the estimate is null, absent or not a whole number from 1 to 240", async () => {
    for (const minutes of [
      null,
      undefined,
      0,
      0.4,
      1.4,
      240.4,
      -3,
      241,
      5000,
      Number.NaN,
      Infinity,
    ]) {
      const container = await render(
        <Host>
          <ReviewViewer document={withMinutes(minutes)} />
        </Host>,
      );
      expect(head(container)).not.toContain("min to review");
    }
  });

  it("leaves it out of a review headed for something other than one pull request", async () => {
    const container = await render(
      <Host>
        <ReviewViewer document={withMinutes(7)} header={{ heading: "Split the importer" }} />
      </Host>,
    );
    expect(head(container)).not.toContain("min to review");
  });
});

describe("ReviewViewer for a review of more than one pull request", () => {
  it("titles the head with the host's heading and none of the document's pull request", async () => {
    const container = await render(
      <Host>
        <ReviewViewer
          document={current}
          header={{ heading: "Split the importer", pullRequest: { repository: "acme/widgets" } }}
        />
      </Host>,
    );
    expect(container.querySelector("h1")?.textContent).toBe("Split the importer");
    // The head only: a quoted prompt's "#2" and a "12:40 PM" read as "#212".
    expect(container.querySelector("header")?.textContent).not.toContain("#212");
    expect(container.querySelector('a[aria-label="View on GitHub"]')).toBeNull();
    expect(container.textContent).toContain("Review v3 · Current");
  });

  it("draws the host's section labels in the section and the Changes overview, on any version", async () => {
    const section = await render(
      <Host initial="pane=section&section=sec_api">
        <ReviewViewer document={current} renderSectionLabels={labels} />
      </Host>,
    );
    expect(section.querySelector("#review-section a[href='/labels/sec_api']")?.textContent).toBe(
      "v3 sec_api",
    );
    act(() => root?.unmount());
    root = null;

    const changes = await render(
      <Host initial="pane=changes&review=2">
        <ReviewViewer
          document={current}
          versions={[2]}
          loadVersion={async () => ({ status: "ready", document: earlier() })}
          renderSectionLabels={labels}
        />
      </Host>,
    );
    const links = [...changes.querySelectorAll("#review-section a[href^='/labels/']")];
    expect(links.length).toBe(
      earlier().sections.filter((candidate) => candidate.derived.state !== "stale").length,
    );
    expect(links.every((link) => link.textContent?.startsWith("v2 "))).toBe(true);
  });

  it("mutes and names a section of done work in the Changes overview", async () => {
    const container = await render(
      <Host initial="pane=changes">
        <ReviewViewer
          document={current}
          sectionDone={(section) => (section.id === "sec_api" ? "Merged" : null)}
        />
      </Host>,
    );
    const items = [...container.querySelectorAll("#review-section li")];
    const done = items.filter((item) => item.className.includes("opacity-60"));
    expect(done.length).toBe(1);
    expect(done[0]?.textContent).toContain("Merged");
  });
});

const hostChecks = (document: ReviewDocument) => ({
  content: <p>Host checks for v{document.review.version}</p>,
  failing: false,
});

describe("ReviewViewer's side pane for a host", () => {
  it("leaves out the Activity tab, and a stored Activity choice opens Details", async () => {
    localStorage.setItem("baum.review.conversation-tab", "activity");
    const container = await render(
      <Host>
        <ReviewViewer document={current} hideActivity />
      </Host>,
    );
    expect(container.querySelector("#conversation-tab-activity")).toBeNull();
    expect(container.querySelector("#conversation-panel-activity")).toBeNull();
    expect(
      container.querySelector("#conversation-tab-details")?.getAttribute("aria-selected"),
    ).toBe("true");
    act(() => root?.unmount());
    root = null;

    const single = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );
    expect(single.querySelector("#conversation-tab-activity")).not.toBeNull();
  });

  it("draws the host's checks at the head of Activity, or none, in place of the document's", async () => {
    localStorage.setItem("baum.review.conversation-tab", "activity");
    const container = await render(
      <Host>
        <ReviewViewer document={current} detailsChecks={hostChecks} />
      </Host>,
    );
    const activity = container.querySelector("#conversation-panel-activity");
    expect(activity?.textContent).toContain("Host checks for v3");
    expect(activity?.textContent).not.toContain("on this head");
    act(() => root?.unmount());
    root = null;

    // Without the Activity tab they lead Details instead.
    localStorage.setItem("baum.review.conversation-tab", "details");
    const stacked = await render(
      <Host>
        <ReviewViewer document={current} detailsChecks={hostChecks} hideActivity />
      </Host>,
    );
    expect(stacked.querySelector("#conversation-panel-details")?.textContent).toContain(
      "Host checks for v3",
    );
    act(() => root?.unmount());
    root = null;

    const hidden = await render(
      <Host>
        <ReviewViewer
          document={current}
          detailsChecks={() => ({ content: null, failing: false })}
          hideActivity
        />
      </Host>,
    );
    const part = [...hidden.querySelectorAll("#conversation-panel-details *")].some(
      (element) => element.children.length === 0 && element.textContent === "Checks",
    );
    expect(part).toBe(false);
    expect(hidden.querySelector("#conversation-panel-details")?.textContent).toContain("Author");
  });
});

describe("ReviewViewer and its host's renders", () => {
  it("reads nothing again when the host passes a new loader and version list", async () => {
    const calls: number[] = [];
    const view = () => (
      <Host>
        <ReviewViewer
          document={current}
          versions={[2]}
          loadVersion={async (version) => {
            calls.push(version);
            return { status: "ready", document: earlier() };
          }}
        />
      </Host>
    );
    const container = await render(view());
    const compare = container.querySelector('[aria-label="Compare v2"]') as HTMLInputElement;
    await act(async () => compare.click());
    expect(container.textContent).toContain("Historical · Review v2 · Generated against");
    const before = calls.length;

    await act(async () => root!.render(view()));

    expect(calls).toHaveLength(before);
    expect(container.textContent).not.toContain("Loading review v2");
    expect(container.textContent).toContain("Historical · Review v2 · Generated against");
  });

  it("shows the Summary for a group the host has not supplied, without writing the URL", async () => {
    const update = vi.fn();
    const container = await render(
      <Host initial="pane=sessions" onUpdate={update}>
        <ReviewViewer document={current} />
      </Host>,
    );
    expect(container.querySelector("#review-section")?.getAttribute("aria-label")).toBe("Summary");
    expect(container.querySelector("#review-section")?.textContent).toContain(
      current.summary.text.slice(0, 60),
    );
    expect(update).not.toHaveBeenCalled();
  });
});

describe("ReviewViewer's pane dividers", () => {
  it("previews a drag on the grid and chooses the width once, when the pointer is released", async () => {
    Element.prototype.setPointerCapture ??= () => {};
    Element.prototype.releasePointerCapture ??= () => {};
    const container = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );
    const divider = container.querySelector<HTMLElement>(
      '[role="separator"][aria-label="Resize the side pane"]',
    )!;
    const grid = container.querySelector<HTMLElement>("[style*='--conversation-width']")!;
    const stored = vi.spyOn(Storage.prototype, "setItem");
    const pointer = (type: string, clientX = 0) =>
      act(async () => {
        divider.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX }));
      });
    await pointer("pointerdown");
    // jsdom lays nothing out, so the pane's right edge is 0 and a width is
    // the pointer's distance to the left of it.
    await pointer("pointermove", -420);
    await pointer("pointermove", -450);
    await pointer("pointermove", -500);
    expect(grid.style.getPropertyValue("--conversation-width")).toBe("500px");
    expect(stored).not.toHaveBeenCalled();
    await pointer("pointerup");
    expect(stored.mock.calls.filter(([key]) => key === "baum.review.conversation-width")).toEqual([
      ["baum.review.conversation-width", "500"],
    ]);
    expect(grid.style.getPropertyValue("--conversation-width")).toBe("500px");
    stored.mockRestore();
  });

  it("keeps the grid and the divider's value in step when a drag ends without a pointerup or at the starting width", async () => {
    Element.prototype.setPointerCapture ??= () => {};
    Element.prototype.releasePointerCapture ??= () => {};
    const container = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );
    const divider = container.querySelector<HTMLElement>(
      '[role="separator"][aria-label="Resize the side pane"]',
    )!;
    const grid = container.querySelector<HTMLElement>("[style*='--conversation-width']")!;
    const pointer = (type: string, clientX = 0) =>
      act(async () => {
        divider.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX }));
      });
    const inStep = () =>
      expect(grid.style.getPropertyValue("--conversation-width")).toBe(
        `${divider.getAttribute("aria-valuenow")}px`,
      );
    const start = Number(divider.getAttribute("aria-valuenow"));

    // Lost capture commits what the drag showed.
    await pointer("pointerdown");
    await pointer("pointermove", -500);
    await pointer("lostpointercapture");
    expect(divider.getAttribute("aria-valuenow")).toBe("500");
    inStep();

    // A drag back to the width it started from settles on that width.
    await pointer("pointerdown");
    await pointer("pointermove", -300);
    await pointer("pointermove", -start);
    await pointer("pointerup");
    expect(divider.getAttribute("aria-valuenow")).toBe(String(start));
    inStep();

    // A cancelled drag shows the chosen width again.
    await pointer("pointerdown");
    await pointer("pointermove", -600);
    await pointer("pointercancel");
    expect(divider.getAttribute("aria-valuenow")).toBe(String(start));
    inStep();
  });
});

/** The example with one section stripped to its outline, as a live draft
 *  holds a section whose details are being written, or a published version
 *  one whose details failed. */
function withoutDetails(details: "pending" | "failed"): ReviewDocument {
  const document = structuredClone(current);
  const section = document.sections.find((item) => item.id === "sec_api")!;
  section.details = details;
  section.summary = null;
  section.attention = null;
  section.risks = [];
  section.evidence = [];
  section.blocks = [];
  return document;
}

const detailsStatus = (container: HTMLElement) =>
  container.querySelector("#review-section p[role='status']")?.textContent;

const retryButton = (container: HTMLElement) =>
  [...container.querySelectorAll<HTMLButtonElement>("#review-section button")].find((button) =>
    button.textContent?.startsWith("Retr"),
  );

describe("ReviewViewer with sections that lack their details", () => {
  it("keeps read marks, approvals and the discussion for a section being written", async () => {
    const container = await render(
      <Host initial="pane=section&section=sec_api">
        <ReviewViewer
          document={withoutDetails("pending")}
          checks={{
            renderSection: ({ id }) => <input type="checkbox" aria-label={`Read ${id}`} />,
            renderRisk: () => null,
            sectionRead: () => false,
            riskRead: () => false,
          }}
          renderSectionAside={(id) => <p>Approvers of {id}</p>}
          conversation={(place) => <p>Discussing {place.viewedSectionId}</p>}
          onRetryDetails={() => {}}
        />
      </Host>,
    );
    expect(detailsStatus(container)).toBe("Writing details…");
    const pane = container.querySelector("#review-section")!;
    expect(pane.getAttribute("aria-label")).toBe("Operator-only dead-letter endpoints");
    expect(pane.querySelector('section[aria-label="Assessment"]')).not.toBeNull();
    expect(pane.querySelector('section[aria-label="Changed code"]')).not.toBeNull();
    // Nothing to retry while the details are being written.
    expect(retryButton(container)).toBeUndefined();
    expect(container.querySelector('[aria-label="Read sec_api"]')).not.toBeNull();
    expect(container.textContent).toContain("Approvers of sec_api");
    expect(container.textContent).toContain("Discussing sec_api");
  });

  it("offers a retry of failed details only when the host can retry them", async () => {
    const without = await render(
      <Host initial="pane=section&section=sec_api">
        <ReviewViewer document={withoutDetails("failed")} />
      </Host>,
    );
    expect(detailsStatus(without)).toBe("Details unavailable");
    expect(retryButton(without)).toBeUndefined();
    act(() => root?.unmount());
    root = null;

    let finish: (() => void) | undefined;
    const retry = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          finish = resolve;
        }),
    );
    const container = await render(
      <Host initial="pane=section&section=sec_api">
        <ReviewViewer document={withoutDetails("failed")} onRetryDetails={retry} />
      </Host>,
    );
    act(() => retryButton(container)!.click());
    expect(retry).toHaveBeenCalledWith("sec_api");
    // The click is answered at once, before the host's request returns.
    expect(retryButton(container)?.textContent).toBe("Retrying…");
    expect(retryButton(container)?.disabled).toBe(true);
    await act(async () => finish?.());
    expect(retryButton(container)?.textContent).toBe("Retry");
  });

  it("offers no retry on an earlier version read alone", async () => {
    const container = await render(
      <Host initial="pane=section&section=sec_api&review=2">
        <ReviewViewer
          document={current}
          versions={[2]}
          loadVersion={async () => ({ status: "ready", document: withoutDetails("failed") })}
          onRetryDetails={() => {}}
        />
      </Host>,
    );
    expect(container.textContent).toContain("Details unavailable");
    expect(retryButton(container)).toBeUndefined();
  });

  it("reads an obsolete section without details as unavailable, with no retry", async () => {
    for (const details of ["pending", "failed"] as const) {
      const document = withoutDetails(details);
      const section = document.sections.find((item) => item.id === "sec_api")!;
      section.hunks = [];
      section.derived.state = "stale";
      delete section.derived.review_score;
      const container = await render(
        <Host initial="pane=section&section=sec_api">
          <ReviewViewer document={document} onRetryDetails={() => {}} />
        </Host>,
      );
      expect(detailsStatus(container)).toBe("Details unavailable");
      expect(container.querySelector("#review-section")?.textContent).toContain("Obsolete");
      expect(retryButton(container)).toBeUndefined();
      act(() => root?.unmount());
      root = null;
    }
  });

  it("says the context is being written while a draft has none", async () => {
    const draft = withoutDetails("pending");
    delete draft.summary.context;
    const container = await render(
      <Host>
        <ReviewViewer document={draft} contextPending />
      </Host>,
    );
    const context = container.querySelector('section[aria-label="Context"]');
    expect(context?.querySelector('[role="status"]')?.textContent).toBe("Writing context…");
    act(() => root?.unmount());
    root = null;

    // A written context shows in its place; without the prop nothing is said.
    const written = await render(
      <Host>
        <ReviewViewer document={current} contextPending />
      </Host>,
    );
    expect(written.textContent).not.toContain("Writing context…");
    expect(written.querySelector('section[aria-label="Context"]')).not.toBeNull();
    act(() => root?.unmount());
    root = null;
    const quiet = await render(
      <Host>
        <ReviewViewer document={draft} />
      </Host>,
    );
    expect(quiet.querySelector('section[aria-label="Context"]')).toBeNull();
  });
});

describe("source chips", () => {
  const sha = "0123456789abcdef0123456789abcdef01234567";
  function withSources() {
    const document = structuredClone(current);
    const section = document.sections.find((item) => item.id === "sec_retry")!;
    section.summary!.anchors = [
      { type: "pr_body", section: "Validation" },
      { type: "pr", number: 9 },
      { type: "commit", sha: sha.slice(0, 7) },
      { type: "commit", sha: "ffffffffffffffffffffffffffffffffffffffff" },
    ];
    return { document, section };
  }
  const commits = {
    state: {
      status: "ready" as const,
      items: [{ id: sha, label: "Add retries" }],
    },
    renderPane: (selected: string | null) => <div id="commits-probe">{selected ?? "all"}</div>,
  };

  it("hands the description and other pull requests to the host and cancels the link", async () => {
    const { document, section } = withSources();
    const openSource = vi.fn(() => true);
    const container = await render(
      <Host initial={`pane=section&section=${section.id}`}>
        <ReviewViewer document={document} openSource={openSource} />
      </Host>,
    );
    const body = sourceChip(container, "From the PR description § Validation");
    expect(body.target).toBe("");
    expect(body.querySelector("svg")).toBeNull();
    const click = new MouseEvent("click", { bubbles: true, cancelable: true });
    await act(async () => body.dispatchEvent(click));
    expect(click.defaultPrevented).toBe(true);
    expect(openSource).toHaveBeenCalledWith(
      { type: "pr_body", section: "Validation" },
      expect.objectContaining({ label: "From the PR description § Validation" }),
    );
    await act(async () => sourceChip(container, "From #9").click());
    expect(openSource).toHaveBeenLastCalledWith(
      { type: "pr", number: 9 },
      expect.objectContaining({ label: "From #9" }),
    );
  });

  it("keeps the description external without a host hook", async () => {
    const { document, section } = withSources();
    const container = await render(
      <Host initial={`pane=section&section=${section.id}`}>
        <ReviewViewer document={document} />
      </Host>,
    );
    expect(sourceChip(container, "From the PR description").target).toBe("_blank");
  });

  it("selects a listed commit and leaves an unlisted one external", async () => {
    const { document, section } = withSources();
    const container = await render(
      <Host initial={`pane=section&section=${section.id}`}>
        <ReviewViewer document={document} commits={commits} />
      </Host>,
    );
    const unlisted = sourceChip(container, "From commit fffffff");
    expect(unlisted.target).toBe("_blank");
    const listed = sourceChip(container, "From commit 0123456");
    expect(listed.target).toBe("");
    await act(async () => listed.click());
    expect(container.querySelector("#commits-probe")?.textContent).toBe(sha);
  });
});

it("toggles the side pane with ] once the page is wide, and leaves typing alone", async () => {
  // The review page is wide enough for its columns: the layout is the page's
  // width, not the window's.
  const pageWidth = vi
    .spyOn(HTMLElement.prototype, "clientWidth", "get")
    .mockImplementation(function (this: HTMLElement) {
      return this.hasAttribute("data-review-page") ? 1200 : 0;
    });
  try {
    const container = await render(
      <Host>
        <ReviewViewer document={current} />
      </Host>,
    );
    const input = document.createElement("textarea");
    container.append(input);
    await act(async () => {
      input.dispatchEvent(
        new KeyboardEvent("keydown", { key: "]", bubbles: true, cancelable: true }),
      );
    });
    expect(localStorage.getItem("baum.review.conversation-collapsed")).not.toBe("true");
    await act(async () => {
      document.body.dispatchEvent(
        new KeyboardEvent("keydown", { key: "]", bubbles: true, cancelable: true }),
      );
    });
    expect(localStorage.getItem("baum.review.conversation-collapsed")).toBe("true");
    await act(async () => {
      document.body.dispatchEvent(
        new KeyboardEvent("keydown", { key: "]", bubbles: true, cancelable: true }),
      );
    });
    expect(localStorage.getItem("baum.review.conversation-collapsed")).toBe("false");
  } finally {
    pageWidth.mockRestore();
  }
});
