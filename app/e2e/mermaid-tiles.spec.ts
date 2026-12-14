import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { mermaidSamples } from "../gallery/mermaid-samples";
import { REVIEW_1303 } from "../src/review-view/fixture-1303";
import { launchURL } from "./inbox-helpers";

// Mermaid tiles drawn by real Mermaid in the app as the daemon serves it,
// under its content security policy: every gallery sample, which holds each
// example of the reference the model is given (oss/tiles/view/
// mermaid-reference.md), draws, and Mermaid that doesn't parse shows why.
// MERMAID_SHOTS=<dir> also writes a picture of each, light and dark.

const PR7 = "repository=acme%2Fdemo&pr=7";
const SECTION = "sec_encryption";
const SHOTS = process.env.MERMAID_SHOTS ?? "";

const reference = readFileSync(
  new URL("../../tiles/view/mermaid-reference.md", import.meta.url),
  "utf8",
);
const samples = mermaidSamples(reference).filter((sample) => sample.expect === "valid");
const broken = "dg_mermaid_broken";

async function open(page: Page) {
  const tiles = samples.map((sample) => ({
    id: sample.id,
    type: "mermaid",
    owner: SECTION,
    title: sample.title,
    state: "ready",
    cites: [],
    data: sample.data,
  }));
  const document = {
    ...REVIEW_1303,
    tiles: [...REVIEW_1303.tiles, ...tiles],
    sections: REVIEW_1303.sections.map((section) =>
      section.id === SECTION
        ? {
            ...section,
            body: [
              ...section.body,
              ...tiles.map((tile) => ({ type: "tile" as const, tile: tile.id })),
            ],
          }
        : section,
    ),
  };
  await page.route(/\/api\/tiles\?/, (route) => route.fulfill({ json: { document } }));
  await page.route(/\/api\/document\?/, (route) => route.fulfill({ json: document }));
  await page.goto(await launchURL());
  await page.waitForURL(/\/s\//);
  await page.goto(`${new URL(page.url()).pathname}?${PR7}&pane=section&section=${SECTION}`);
}

function watchErrors(page: Page) {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().includes("Failed to load resource"))
      errors.push(m.text());
  });
  return errors;
}

const tile = (page: Page, id: string) => page.locator(`[data-tile="${id}"]`);

for (const scheme of ["light", "dark"] as const) {
  test(`every Mermaid sample draws, in the ${scheme} theme`, async ({ page }) => {
    test.setTimeout(120_000);
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 1400, height: 900 });
    const errors = watchErrors(page);
    await open(page);
    for (const sample of samples) {
      const at = tile(page, sample.id);
      await at.scrollIntoViewIfNeeded();
      if (sample.id === broken) {
        await expect(at.locator("[data-mermaid-error]")).toContainText("couldn’t be drawn");
        continue;
      }
      await expect(at.locator(".mermaid-tile svg"), sample.id).toBeVisible();
      await expect(at.locator("[data-mermaid-error]"), sample.id).toHaveCount(0);
      // At its own size, or shrunk to fit the tile down to 80% of it (then
      // scrolling in the tile), never stretched.
      const size = await at.locator(".mermaid-tile svg").evaluate((svg) => ({
        box: (svg as SVGSVGElement).viewBox.baseVal.width,
        drawn: svg.getBoundingClientRect().width,
        room: svg.parentElement!.parentElement!.clientWidth,
      }));
      expect(size.drawn, sample.id).toBeLessThanOrEqual(size.box + 1);
      expect(size.drawn, sample.id).toBeGreaterThanOrEqual(
        Math.min(size.box, Math.max(size.room, size.box * 0.8)) - 1,
      );
      if (SHOTS) {
        mkdirSync(SHOTS, { recursive: true });
        await at.screenshot({ path: join(SHOTS, `${sample.id}-${scheme}.png`) });
      }
    }
    // A content security policy refusal is a console error.
    expect(errors).toEqual([]);
  });
}

test("a tone class colours its node from the theme", async ({ page }) => {
  await page.setViewportSize({ width: 1400, height: 900 });
  await open(page);
  const at = tile(page, "dg_mermaid_checks");
  await at.scrollIntoViewIfNeeded();
  const colours = await at.locator(".mermaid-tile svg").evaluate((svg) => {
    const shape = (tone: string) =>
      svg.querySelector(`g.${tone} :is(rect, polygon, path)`) as SVGElement | null;
    const probe = document.createElement("span");
    document.body.append(probe);
    const token = (name: string) => {
      probe.style.color = `var(${name})`;
      return getComputedStyle(probe).color;
    };
    const out = {
      good: shape("good") && getComputedStyle(shape("good")!).fill,
      goodToken: token("--status-positive-bg"),
      newStroke: shape("new") && getComputedStyle(shape("new")!).stroke,
      newToken: token("--status-info"),
    };
    probe.remove();
    return out;
  });
  expect(colours.good).toBe(colours.goodToken);
  expect(colours.newStroke).toBe(colours.newToken);

  // Also check a colour baked into the generated SVG. A palette preview
  // within the same base must trigger a redraw of the diagram itself.
  await page.evaluate(() =>
    document.documentElement.style.setProperty("--surface-card", "#f2e8e3"),
  );
  await expect(at.locator(".mermaid-tile svg style").first()).toContainText(/#f2e8e3/i);
});

test("specialised charts follow the active palette and a same-base preview", async ({ page }) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.setViewportSize({ width: 1440, height: 900 });
  const errors = watchErrors(page);
  await open(page);
  const unmatched = () =>
    page.evaluate(() => {
      // The app uses CSS colour mixes. Mermaid resolves some to hex
      // before drawing. Compare the colours Chromium actually paints.
      const canvas = document.createElement("canvas");
      const ctx = canvas.getContext("2d", { willReadFrequently: true })!;
      const probe = document.createElement("span");
      document.body.append(probe);
      const pixel = (color: string) => {
        ctx.clearRect(0, 0, 1, 1);
        ctx.fillStyle = color;
        ctx.fillRect(0, 0, 1, 1);
        return ctx.getImageData(0, 0, 1, 1).data.join();
      };
      const wrong: string[] = [];
      const check = (chart: string, selector: string, token: string, property = "fill") => {
        const element = document.querySelector(`[data-tile="dg_mermaid_${chart}"] svg ${selector}`);
        probe.style.color = `var(--${token})`;
        if (
          !element ||
          pixel(getComputedStyle(element).getPropertyValue(property)) !==
            pixel(getComputedStyle(probe).color)
        )
          wrong.push(chart + " " + selector);
      };
      check("packet", ".packetByte.start", "text-secondary");
      check("packet", ".packetLabel", "text-primary");
      check("gantt", "rect.done0", "status-positive-bg");
      check("pie", "text.slice", "text-primary");
      check("git", ".branchLabel tspan", "text-primary");
      check("mindmap", ".section-root circle", "status-info-bg");
      check("c4", ".c4-person circle", "status-positive-bg");
      check("c4", "line + text", "text-primary");
      check("sankey", ".node rect", "data-1");
      check("sankey", ".links stop", "data-1", "stop-color");
      check("xy", ".bar-plot-0 rect", "data-1");
      check("radar", ".radarGraticule", "border-strong");
      check("radar", ".radarCurve-0", "data-1", "stroke");
      check("radar", ".radarLegendBox-0", "data-1");
      probe.remove();
      return wrong;
    });
  await expect.poll(unmatched).toEqual([]);
  await page.evaluate(() => {
    // Redraw in the space left inside a 540px card.
    for (const frame of document.querySelectorAll<HTMLElement>(".mermaid-tile"))
      frame.style.maxWidth = "506px";
    const style = document.documentElement.style;
    style.setProperty("--text-primary", "#f2e8e3");
    style.setProperty("--text-secondary", "#cbccda");
    style.setProperty("--series-1", "#439687");
  });
  await expect.poll(unmatched).toEqual([]);
  for (const chart of ["gantt", "packet", "c4", "xy", "radar"]) {
    const frame = tile(page, `dg_mermaid_${chart}`).locator(".mermaid-tile");
    expect(
      await frame.evaluate((el) => el.scrollWidth - el.clientWidth),
      chart,
    ).toBeLessThanOrEqual(1);
  }
  for (const [chart, selector] of [
    ["gantt", ".grid .tick text"],
    ["gantt_short", ".grid .tick text"],
    ["packet_flags", ".packetByte"],
  ] as const) {
    const marks = await tile(page, `dg_mermaid_${chart}`)
      .locator(selector)
      .evaluateAll((labels) =>
        labels.map((label) => {
          const { left, right, top, bottom } = label.getBoundingClientRect();
          return { text: label.textContent, left, right, top, bottom };
        }),
      );
    expect(marks.length, chart).toBeGreaterThan(1);
    if (chart === "packet_flags") {
      expect(marks.map((mark) => mark.text)).toContain("110");
    } else {
      expect(new Set(marks.map((mark) => mark.text)).size, chart).toBe(marks.length);
    }
    for (const [i, mark] of marks.entries()) {
      const overlaps = marks
        .slice(0, i)
        .filter(
          (prev) =>
            prev.right > mark.left &&
            mark.right > prev.left &&
            prev.bottom > mark.top &&
            mark.bottom > prev.top,
        );
      expect(overlaps, chart + " " + mark.text).toEqual([]);
    }
  }
  expect(errors).toEqual([]);
});
