import { act, useState } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { AddMenu, FilterBar, FilterButton, SaveButton } from "./filter-menu";
import { useReadlineArrows } from "./shortcuts";
import type { Entry } from "./api";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

it("picks with the keys from Add's options, also after a refresh left fewer", async () => {
  Element.prototype.scrollIntoView ??= () => {};
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  const picked = vi.fn();
  const show = (names: string[]) =>
    act(async () =>
      root.render(
        <AddMenu
          label="Add person"
          placeholder=""
          options={names.map((name) => ({ value: name, label: name }))}
          onPick={picked}
        />,
      ),
    );
  const press = (key: string) =>
    act(async () => {
      node
        .querySelector("input")!
        .dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
    });
  const active = () => node.querySelector('[aria-selected="true"]')?.textContent;
  await show(["Ada", "Grace", "Alan"]);
  await act(async () => node.querySelector("summary")!.click());
  await press("ArrowUp");
  expect(active()).toBe("Alan");
  await press("ArrowDown");
  expect(active()).toBe("Ada");
  await press("ArrowUp");
  await show(["Ada", "Grace"]);
  expect(active()).toBe("Grace");
  await show([]);
  await press("ArrowDown");
  await press("Enter");
  expect(picked).not.toHaveBeenCalled();
  await show(["Ada", "Grace"]);
  await press("ArrowDown");
  await press("Enter");
  expect(picked.mock.calls).toEqual([["Grace"]]);
  expect(node.querySelector("input")).toBeNull();
  await act(async () => root.unmount());
  node.remove();
});

it("focuses Save's choices and keeps navigation keys inside its menu", async () => {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  function Save() {
    useReadlineArrows();
    return (
      <SaveButton
        options={["Save", "Save as new inbox", "Discard changes"].map((label) => ({
          label,
          onSelect: vi.fn(),
        }))}
      />
    );
  }
  try {
    await act(async () => root.render(<Save />));
    const summary = node.querySelector("summary")!;
    summary.focus();
    await act(async () => summary.click());
    const choices = [...node.querySelectorAll<HTMLElement>('[role="menuitem"]')];
    expect(document.activeElement).toBe(choices[0]);
    for (const [key, ctrlKey, index] of [
      ["j", false, 1],
      ["n", true, 0],
      ["k", false, 1],
      ["p", true, 0],
    ] as const) {
      await act(async () => {
        document.activeElement!.dispatchEvent(
          new KeyboardEvent("keydown", { key, ctrlKey, bubbles: true, cancelable: true }),
        );
      });
      expect(document.activeElement).toBe(choices[index]);
    }
    await act(async () => {
      document.activeElement!.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }),
      );
    });
    expect(node.querySelector('[role="menu"]')).toBeNull();
    expect(document.activeElement).toBe(summary);
  } finally {
    await act(async () => root.unmount());
    node.remove();
  }
});

it("opens with slash and focuses Add filter after positioning", async () => {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  await act(async () => root.render(<FilterButton query="" onChange={vi.fn()} entries={[]} />));
  await act(async () => {
    document.body.dispatchEvent(
      new KeyboardEvent("keydown", { key: "/", bubbles: true, cancelable: true }),
    );
  });
  expect(document.activeElement?.getAttribute("aria-label")).toBe("Add filter");
  await act(async () => {
    document.activeElement?.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }),
    );
  });
  expect(node.querySelector(".filter-menu-panel")).toBeNull();
  expect(document.activeElement).not.toBe(node.querySelector("summary"));
  await act(async () => root.unmount());
  node.remove();
});

it("counts each organisation's matches rather than the combined selection", async () => {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  const entries = ["acme/a", "acme/b", "other/c"].map(
    (repository) => ({ pull_request: { repository } }) as Entry,
  );
  await act(async () =>
    root.render(<FilterButton query="org=acme" onChange={vi.fn()} entries={entries} />),
  );
  await act(async () => node.querySelector<HTMLElement>("summary")!.click());
  const org = Array.from(node.querySelectorAll<HTMLElement>("[data-filter-row]")).find((row) =>
    row.textContent?.includes("org"),
  )!;
  expect(document.activeElement?.getAttribute("aria-label")).toBe("Add filter");
  await act(async () => org.click());
  const options = Array.from(
    node.querySelectorAll(
      '[aria-label="Organisation"] [role="option"], [aria-label="Organization"] [role="option"]',
    ),
  );
  expect(options.map((row) => row.querySelector(".filter-menu-count")?.textContent)).toEqual([
    "2",
    "1",
  ]);
  await act(async () => root.unmount());
  node.remove();
});

it("caps a long list of values, keeping those the query requires", async () => {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  const entries = Array.from(
    { length: 130 },
    (_, i) => ({ pull_request: { repository: `acme/r${String(i).padStart(3, "0")}` } }) as Entry,
  );
  await act(async () =>
    root.render(<FilterButton query="repo=acme/r129" onChange={vi.fn()} entries={entries} />),
  );
  await act(async () => node.querySelector<HTMLElement>("summary")!.click());
  const repo = Array.from(node.querySelectorAll<HTMLElement>("[data-filter-row]")).find((row) =>
    row.textContent?.includes("Repository"),
  )!;
  await act(async () => repo.click());
  const options = Array.from(node.querySelectorAll('[aria-label="Repository"] [role="option"]'));
  expect(options).toHaveLength(101);
  expect(options.at(-1)?.textContent).toContain("acme/r129");
  expect(options.at(-1)?.querySelector(".filter-menu-count")?.textContent).toBe("1");
  expect(options[0]?.querySelector(".filter-menu-count")?.textContent).toBe("1");
  expect(node.textContent).toContain("29 more");
  await act(async () => root.unmount());
  node.remove();
});

it("excludes a value past the cap through the list's own box", async () => {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  const onChange = vi.fn();
  const entries = Array.from(
    { length: 130 },
    (_, i) => ({ pull_request: { repository: `acme/r${String(i).padStart(3, "0")}` } }) as Entry,
  );
  await act(async () =>
    root.render(<FilterButton query="" onChange={onChange} entries={entries} />),
  );
  await act(async () => node.querySelector<HTMLElement>("summary")!.click());
  const repo = Array.from(node.querySelectorAll<HTMLElement>("[data-filter-row]")).find((row) =>
    row.textContent?.includes("Repository"),
  )!;
  await act(async () => repo.click());
  const box = node.querySelector<HTMLInputElement>(".filter-menu-sub-search")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(box, "r125");
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const not = Array.from(node.querySelectorAll<HTMLElement>('[role="radio"]')).find((one) =>
    one.textContent?.includes("is not"),
  )!;
  await act(async () => not.click());
  const options = Array.from(
    node.querySelectorAll<HTMLElement>('[aria-label="Repository"] [role="option"]'),
  );
  expect(options).toHaveLength(1);
  await act(async () => options[0]!.click());
  expect(onChange).toHaveBeenCalledWith("repo!=acme/r125");
  await act(async () => root.unmount());
  node.remove();
});

it("offers Write a query… only while no query shows its box", async () => {
  const node = document.createElement("div");
  document.body.append(node);
  const root = createRoot(node);
  const write = () =>
    Array.from(node.querySelectorAll("[data-filter-row]")).filter((row) =>
      row.textContent?.includes("Write a query"),
    );
  const menu = (query: string) => (
    <FilterButton
      query={query}
      onChange={vi.fn()}
      entries={[]}
      footer={<FilterBar query={query} onChange={vi.fn()} entries={[]} />}
    />
  );
  try {
    await act(async () => root.render(menu("")));
    await act(async () => node.querySelector<HTMLElement>("summary")!.click());
    expect(write()).toHaveLength(1);
    expect(node.querySelector(".filter-menu-query textarea")).toBeNull();
    await act(async () => root.render(menu("org=acme")));
    expect(write()).toHaveLength(0);
    expect(node.querySelector(".filter-menu-query textarea")).not.toBeNull();
  } finally {
    await act(async () => root.unmount());
    node.remove();
  }
});

it("hides the empty query box", async () => {
  const node = document.createElement("div");
  const root = createRoot(node);
  await act(async () => root.render(<FilterBar query="" onChange={vi.fn()} entries={[]} />));
  expect(node.querySelector("textarea")).toBeNull();
  await act(async () => root.unmount());
});

for (const modifier of ["metaKey", "ctrlKey"]) {
  it(`clears an open filter with ${modifier}+C and keeps Add filter focused`, async () => {
    const node = document.createElement("div");
    document.body.append(node);
    const root = createRoot(node);
    function Filters() {
      const [query, setQuery] = useState("org=acme");
      return (
        <FilterButton
          query={query}
          onChange={setQuery}
          entries={[]}
          footer={<FilterBar query={query} onChange={setQuery} entries={[]} />}
        />
      );
    }
    await act(async () => root.render(<Filters />));
    await act(async () => node.querySelector<HTMLElement>("summary")!.click());
    await act(async () => {
      const box = node.querySelector("textarea")!;
      box.focus();
      box.dispatchEvent(
        new KeyboardEvent("keydown", {
          key: "c",
          [modifier]: true,
          bubbles: true,
          cancelable: true,
        }),
      );
    });
    expect(node.querySelector("textarea")).toBeNull();
    expect(node.querySelector("details")?.open).toBe(true);
    expect(document.activeElement?.getAttribute("aria-label")).toBe("Add filter");
    await act(async () => root.unmount());
    node.remove();
  });
}
