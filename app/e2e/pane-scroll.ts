import { expect, type Page } from "@playwright/test";

/** On a page whose panes scroll on their own (the Inbox and a stack's page,
 *  Settings, the Timeline's list), each pane has the only scroll bar it
 *  needs: the page itself never scrolls, and nothing absolutely placed in a
 *  pane is placed against something outside it, where it would neither
 *  scroll nor clip with the pane and could lengthen the page instead. */
export async function expectPanesScrollAlone(page: Page, panes: string): Promise<void> {
  const found = await page.evaluate((selector) => {
    const main = document.querySelector<HTMLElement>(".local-main")!;
    const all = [...document.querySelectorAll<HTMLElement>(selector)];
    const escaping = all.flatMap((pane) =>
      [...pane.querySelectorAll<HTMLElement>("*")]
        .filter((el) => getComputedStyle(el).position === "absolute")
        // No offset parent: not drawn (in something hidden), so not placed.
        .filter((el) => el.offsetParent && !pane.contains(el.offsetParent))
        .map((el) => `${el.tagName.toLowerCase()}.${el.className} in ${pane.className}`),
    );
    return { panes: all.length, pageOverflow: getComputedStyle(main).overflowY, escaping };
  }, panes);
  expect(found.panes, `no ${panes} on the page`).toBeGreaterThan(0);
  expect(found).toEqual({ panes: found.panes, pageOverflow: "clip", escaping: [] });
}
