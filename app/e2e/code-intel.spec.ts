import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { REVIEW_1303 } from "../src/review-view/fixture-1303";
import { launchURL } from "./inbox-helpers";

// Code intelligence on Files changed, against a mocked api/intel: hover,
// go to definition, references and the file view, on the fixture's
// acme/demo#7. CODE_INTEL_SHOTS=<dir> also writes pictures.

const PR7 = "repository=acme%2Fdemo&pr=7";
const REMOTE = "oss/internal/uiserver/remote.go";
const REMOTE_TEST = "oss/internal/uiserver/remote_test.go";
const SERVER = "oss/internal/uiserver/server.go";
const SHOTS = process.env.CODE_INTEL_SHOTS ?? "";

type Query = { kind: string; path: string; line: number; character: number };
type Answer = Record<string, unknown>;

const location = (path: string, line: number, extra: Answer = {}) => ({
  path,
  line,
  character: 4,
  endLine: line,
  endCharacter: 10,
  where: "repo",
  display: path,
  preview: [
    { line: line - 1, text: "\t// before" },
    { line, text: "\tremoteRoutes := 1" },
    { line: line + 1, text: "\t// after" },
  ],
  ...extra,
});

const FILES_CHANGED = `&pane=tile&tile=code&tile_item=${encodeURIComponent(REMOTE)}`;

async function open(
  page: Page,
  answer: (query: Query) => Answer,
  search = "",
  place = FILES_CHANGED,
) {
  await page.route(/\/api\/tiles\?/, (route) => route.fulfill({ json: { document: REVIEW_1303 } }));
  await page.route(/\/api\/document\?/, (route) => route.fulfill({ json: REVIEW_1303 }));
  await page.route(/\/api\/intel\/status\?/, (route) =>
    route.fulfill({
      json: { head: "abc", languages: [{ id: "go", label: "Go", state: "ready" }] },
    }),
  );
  await page.route(/\/api\/intel\/query\?/, (route) =>
    route.fulfill({ json: answer(route.request().postDataJSON() as Query) }),
  );
  await page.route(/\/api\/intel\/(file|external)\?/, (route) => {
    const path = new URL(route.request().url()).searchParams.get("path")!;
    const content = Array.from(
      { length: 120 },
      (_, n) => `func line${n + 1}() string { return "x" }`,
    );
    return route.fulfill({ json: { path, content: `${content.join("\n")}\n`, truncated: false } });
  });
  await page.goto(await launchURL());
  await page.waitForURL(/\/s\//);
  await page.goto(`${new URL(page.url()).pathname}?${PR7}${place}${search}`);
}

/** The middle of the first `word` in the code of the diff's new line `line`. */
function pointOf(page: Page, line: number, word: string) {
  return page.evaluate(
    ([line, word]) => {
      const cell = document.querySelector(`tr[data-new-line="${line}"] > td:nth-child(4)`)!;
      cell.scrollIntoView({ block: "center" });
      const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        const at = node.textContent!.indexOf(word as string);
        if (at < 0) continue;
        const range = document.createRange();
        range.setStart(node, at);
        range.setEnd(node, at + (word as string).length);
        const rect = range.getBoundingClientRect();
        return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
      }
      throw new Error(`${word} is not in line ${line}`);
    },
    [line, word] as const,
  );
}

/** The point of the word once the page has stopped moving (the diff draws
 *  in steps). */
async function settledPoint(page: Page, line: number, word: string) {
  for (let attempt = 0; attempt < 30; attempt++) {
    const before = await pointOf(page, line, word).catch(() => null);
    await page.waitForTimeout(200);
    const after = await pointOf(page, line, word).catch(() => null);
    if (before && after && before.x === after.x && before.y === after.y) return after;
  }
  throw new Error("The page did not settle");
}

async function hover(page: Page, line: number, word: string) {
  const at = await settledPoint(page, line, word);
  await page.mouse.move(at.x - 20, at.y);
  await page.mouse.move(at.x, at.y);
}

const shot = async (page: Page, name: string) => {
  if (!SHOTS) return;
  mkdirSync(SHOTS, { recursive: true });
  await page.screenshot({ path: join(SHOTS, `${name}.png`) });
};

const hoverMarkdown =
  "```go\nvar remoteRoutes []remoteRoute\n```\n\nWhat a paired phone may ask of the daemon.";

test.beforeEach(async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
});

test("a name hovered for a moment shows what it is, with its actions", async ({ page }) => {
  await open(page, (query) =>
    query.kind === "hover" ? { hover: { markdown: hoverMarkdown } } : { locations: [] },
  );
  await expect(page.getByRole("list", { name: "Code intelligence" })).toContainText("Go");
  await expect(page.getByRole("list", { name: "Code intelligence" })).toContainText("ready");
  // Ready is said for a few seconds, then the line goes.
  await expect(page.getByRole("list", { name: "Code intelligence" })).toHaveCount(0, {
    timeout: 8000,
  });
  await expect(page.locator(`tr[data-new-line="26"]`)).toBeVisible();
  await hover(page, 26, "remoteRoutes");
  const popover = page.getByRole("dialog", { name: "About remoteRoutes" });
  await expect(popover).toContainText("var remoteRoutes []remoteRoute");
  await expect(popover.getByRole("button", { name: "Definition" })).toBeVisible();
  await expect(popover.getByRole("button", { name: "References" })).toBeVisible();
  await shot(page, "hover");
  // Away from the name, it goes.
  await page.mouse.move(5, 5);
  await expect(popover).toHaveCount(0);
});

test("⌘ or Ctrl and a click goes to the definition in another changed file", async ({ page }) => {
  await open(page, (query) =>
    query.kind === "definition" ? { locations: [location(REMOTE_TEST, 5)] } : { hover: null },
  );
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.move(at.x, at.y);
  await page.keyboard.down("Control");
  await page.mouse.click(at.x, at.y);
  await page.keyboard.up("Control");
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote_test\.go%23L5/);
  const row = page.locator(`tr[data-new-line="5"]`);
  await expect(row).toBeInViewport();
  await expect(row).toHaveAttribute("data-flash", "");
  await page.goBack();
  await expect(page).toHaveURL(/tile_item=oss%2Finternal%2Fuiserver%2Fremote\.go$/);
  await expect(page.locator(`tr[data-new-line="26"]`)).toBeVisible();
});

test("a section's code beside its overview is navigable too", async ({ page }) => {
  await open(
    page,
    (query) =>
      query.kind === "hover"
        ? { hover: { markdown: hoverMarkdown } }
        : query.kind === "definition"
          ? { locations: [location(REMOTE_TEST, 5)] }
          : { locations: [] },
    "",
    "&pane=section&section=sec_allowlist&section_view=code",
  );
  await hover(page, 26, "remoteRoutes");
  await expect(page.getByRole("dialog", { name: "About remoteRoutes" })).toContainText(
    "var remoteRoutes []remoteRoute",
  );
  await page.mouse.move(5, 5);
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.move(at.x, at.y);
  await page.keyboard.down("Control");
  await page.mouse.click(at.x, at.y);
  await page.keyboard.up("Control");
  // Going to a definition opens it in Files changed.
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote_test\.go%23L5/);
  await expect(page.locator(`tr[data-new-line="5"]`)).toBeInViewport();
});

test("a right click on a name offers Comment on its line, then the name's actions", async ({
  page,
}) => {
  await open(page, (query) =>
    query.kind === "definition" ? { locations: [location(REMOTE_TEST, 5)] } : { hover: null },
  );
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.click(at.x, at.y, { button: "right" });
  const items = page.getByRole("menuitem");
  await expect(items.first()).toHaveAccessibleName(/^Comment/);
  await expect(page.getByRole("menuitem", { name: /^Go to definition/ })).toBeVisible();
  await page.getByRole("menuitem", { name: /^Comment/ }).click();
  const composer = page.locator(".review-thread-compose .review-comment-box");
  await expect(composer.locator(".review-comment-where")).toHaveText("remote.go:26");
  await composer.getByRole("button", { name: /^Cancel/ }).click();

  // The composer came and went, so the line may have moved.
  const again = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.click(again.x, again.y, { button: "right" });
  await page.getByRole("menuitem", { name: /^Go to definition/ }).click();
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote_test\.go%23L5/);
});

test("references open a peek panel that the keys walk through", async ({ page }) => {
  await open(page, (query) =>
    query.kind === "references"
      ? {
          locations: [location(REMOTE, 26), location(REMOTE_TEST, 5), location(SERVER, 50)],
        }
      : { hover: { markdown: hoverMarkdown } },
  );
  await hover(page, 26, "remoteRoutes");
  await page
    .getByRole("dialog", { name: "About remoteRoutes" })
    .getByRole("button", { name: "References" })
    .click();
  const peek = page.getByRole("listbox", { name: /3 references of remoteRoutes/ });
  await expect(peek).toBeVisible();
  await expect(peek).toContainText("3 references");
  await expect(peek.getByRole("option")).toHaveCount(3);
  await shot(page, "peek");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/tile_item=diff%3Aoss%2Finternal%2Fuiserver%2Fremote_test\.go%23L5/);
  await expect(peek).toHaveCount(0);
});

test("a definition outside the pull request opens the file, and Back returns", async ({ page }) => {
  await open(page, (query) =>
    query.kind === "definition" ? { locations: [location(SERVER, 50)] } : { hover: null },
  );
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.move(at.x, at.y);
  // F12 on a selected word.
  await page.mouse.dblclick(at.x, at.y);
  await page.keyboard.press("F12");
  const code = page.getByRole("region", { name: `Contents of ${SERVER}` });
  await expect(code).toBeVisible();
  await expect(code.locator(".local-file-line[data-marked]")).toContainText("line50");
  await expect(page).toHaveURL(/tile_item=file%3Aoss%2Finternal%2Fuiserver%2Fserver\.go%23L50/);
  await shot(page, "file-view");
  await page.goBack();
  await expect(page.locator(`tr[data-new-line="26"]`)).toBeVisible();
});

test("a definition in a dependency is read outside the repository", async ({ page }) => {
  await open(page, (query) =>
    query.kind === "definition"
      ? {
          locations: [
            location("/usr/local/go/src/fmt/print.go", 12, {
              where: "external",
              display: "$GOROOT/src/fmt/print.go",
            }),
          ],
        }
      : { hover: null },
  );
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.dblclick(at.x, at.y);
  await page.keyboard.press("F12");
  await expect(page.getByRole("heading", { name: "$GOROOT/src/fmt/print.go" })).toBeVisible();
  await expect(page.getByText("Outside this repository")).toBeVisible();
});

test("a name with no answer says so in a small note", async ({ page }) => {
  await open(page, (query) =>
    query.kind === "definition"
      ? { unavailable: "Go code intelligence needs the go command" }
      : { hover: null },
  );
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.dblclick(at.x, at.y);
  await page.keyboard.press("F12");
  await expect(page.getByRole("status").filter({ hasText: "needs the go command" })).toBeVisible();
});

test("a hover the server was not ready for is asked again", async ({ page }) => {
  let ready = false;
  await open(page, (query) =>
    query.kind !== "hover"
      ? { locations: [] }
      : ready
        ? { hover: { markdown: hoverMarkdown } }
        : { unavailable: "Go code intelligence is starting" },
  );
  await hover(page, 26, "remoteRoutes");
  await expect(
    page.getByRole("status").filter({ hasText: "Go code intelligence is starting" }),
  ).toBeVisible();
  const popover = page.getByRole("dialog", { name: "About remoteRoutes" });
  await expect(popover).toHaveCount(0);
  ready = true;
  await page.mouse.move(5, 5);
  await expect(
    page.getByRole("status").filter({ hasText: "Go code intelligence is starting" }),
  ).toHaveCount(0);
  await hover(page, 26, "remoteRoutes");
  await expect(popover).toContainText("var remoteRoutes []remoteRoute");
});

test("a slow hover shows a loading note until the language server answers", async ({ page }) => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(/\/api\/tiles\?/, (route) => route.fulfill({ json: { document: REVIEW_1303 } }));
  await page.route(/\/api\/document\?/, (route) => route.fulfill({ json: REVIEW_1303 }));
  await page.route(/\/api\/intel\/status\?/, (route) =>
    route.fulfill({
      json: { head: "abc", languages: [{ id: "go", label: "Go", state: "ready" }] },
    }),
  );
  await page.route(/\/api\/intel\/query\?/, async (route) => {
    const query = route.request().postDataJSON() as Query;
    if (query.kind === "hover") {
      await gate;
      await route.fulfill({ json: { hover: { markdown: hoverMarkdown } } });
      return;
    }
    await route.fulfill({ json: { locations: [] } });
  });
  await page.goto(await launchURL());
  await page.waitForURL(/\/s\//);
  await page.goto(
    `${new URL(page.url()).pathname}?${PR7}&pane=tile&tile=code&tile_item=${encodeURIComponent(REMOTE)}`,
  );
  await expect(page.locator(`tr[data-new-line="26"]`)).toBeVisible();
  await hover(page, 26, "remoteRoutes");
  const loading = page.getByRole("status").filter({ hasText: "Loading…" });
  await expect(loading).toBeVisible();
  release();
  const popover = page.getByRole("dialog", { name: "About remoteRoutes" });
  await expect(popover).toContainText("var remoteRoutes []remoteRoute");
  await expect(loading).toHaveCount(0);
});

test("hovering when a language server is missing offers a Set up link", async ({ page }) => {
  await open(page, () => ({
    unavailable: "Go code intelligence needs gopls, which this installation does not have",
    missing: true,
  }));
  await hover(page, 26, "remoteRoutes");
  const note = page.getByRole("status").filter({ hasText: "needs gopls" });
  await expect(note).toBeVisible();
  const link = note.getByRole("link", { name: "Set up" });
  await expect(link).toBeVisible();
  await link.click();
  await expect(page).toHaveURL(/page=settings&section=reviews#language-support/);
  await expect(page.getByRole("heading", { name: "Language support" })).toBeVisible();
});

test("the whole file of a changed file opens from its header", async ({ page }) => {
  await open(page, () => ({ hover: null }));
  await page.getByRole("button", { name: "View whole file" }).click();
  await expect(page.getByRole("region", { name: `Contents of ${REMOTE}` })).toBeVisible();
  await expect(page.getByRole("button", { name: "View the diff" })).toBeVisible();
  // It has no find bar, so Mod+F is left to the page.
  await page.evaluate(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== "f") return;
      window.removeEventListener("keydown", onKey);
      setTimeout(() => {
        document.documentElement.dataset.modFPrevented = String(event.defaultPrevented);
      });
    };
    window.addEventListener("keydown", onKey);
  });
  await page.keyboard.press("ControlOrMeta+f");
  await expect(page.locator("html")).toHaveAttribute("data-mod-f-prevented", "false");
  await expect(page.getByRole("search", { name: "Find in file" })).toHaveCount(0);
});

test("the peek panel fits a narrow window", async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 900 });
  await open(page, (query) =>
    query.kind === "references"
      ? { locations: [location(REMOTE, 26), location(REMOTE_TEST, 5)] }
      : { hover: null },
  );
  const at = await settledPoint(page, 26, "remoteRoutes");
  await page.mouse.dblclick(at.x, at.y);
  await page.keyboard.press("Shift+F12");
  const peek = page.getByRole("listbox", { name: /2 references/ });
  await expect(peek).toBeVisible();
  const box = (await peek.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(820);
  await shot(page, "peek-narrow");
  await page.keyboard.press("Escape");
  await expect(peek).toHaveCount(0);
});

test("a missing language server links to Settings › Reviews › Language support", async ({
  page,
}) => {
  await page.route(/\/api\/tiles\?/, (route) => route.fulfill({ json: { document: REVIEW_1303 } }));
  await page.route(/\/api\/document\?/, (route) => route.fulfill({ json: REVIEW_1303 }));
  await page.route(/\/api\/intel\/status\?/, (route) =>
    route.fulfill({
      json: {
        head: "abc",
        languages: [
          {
            id: "typescript",
            label: "TypeScript",
            state: "unavailable",
            detail:
              "TypeScript code intelligence needs tsgo, which this installation does not have",
            missing: true,
          },
        ],
      },
    }),
  );
  await page.goto(await launchURL());
  await page.waitForURL(/\/s\//);
  await page.goto(
    `${new URL(page.url()).pathname}?${PR7}&pane=tile&tile=code&tile_item=${encodeURIComponent(REMOTE)}`,
  );
  const statusList = page.getByRole("list", { name: "Code intelligence" });
  await expect(statusList).toContainText("TypeScript");
  const setupLink = statusList.getByRole("link", { name: "Set up" });
  await expect(setupLink).toBeVisible();
  await setupLink.click();
  await expect(page).toHaveURL(/page=settings&section=reviews#language-support/);
  await expect(page.getByRole("heading", { name: "Language support" })).toBeVisible();
  await expect(page.locator("#language-support")).toContainText("TypeScript");
  await expect(page.locator("#language-support")).toContainText("Go");
  await expect(page.locator("#language-support")).toContainText("Rust");
  await expect(page.locator("#language-support")).toContainText("Python");
});
