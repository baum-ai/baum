import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { Sidebar } from "./shell";

let root: Root;
let node: HTMLDivElement;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
});
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
});

const settingsBadge = async (warnings: string[]) => {
  await act(async () =>
    root.render(
      <Sidebar
        page="inbox"
        inbox={0}
        activeJobs={0}
        runningSessions={0}
        needsYou={0}
        problems={0}
        settingsWarnings={warnings}
        Link={({ href, children, ...rest }) => (
          <a href={href} {...rest}>
            {children}
          </a>
        )}
      />,
    ),
  );
  return node.querySelector('a[href*="page=settings"] .local-rail-badge')?.textContent ?? null;
};

it("counts each of Settings' warnings in its badge", async () => {
  expect(await settingsBadge([])).toBeNull();
  expect(await settingsBadge(["Codex is not trusted."])).toBe("!");
  expect(await settingsBadge(["Codex is not trusted.", "baum is not on your PATH."])).toBe("2");
});
