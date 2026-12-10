import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { formatDateTime } from "@baum/viewer/components/format";
import type { Automatic, Entry, Job, Repository, UnitScoper } from "./api";
import { DecisionsRevision } from "./decisions";
import { RepositoriesPage, RepositoryPage, ReviewUnitsSection } from "./settings";

let root: Root;
let node: HTMLDivElement;
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  localStorage.clear();
  node = document.createElement("div");
  document.body.append(node);
  root = createRoot(node);
});
afterEach(() => {
  act(() => root.unmount());
  node.remove();
});

const repository = (name: string, automatic: boolean | null = null): Repository => ({
  repository: name,
  settings: { automatic },
  clones: [
    {
      id: name,
      path: `/home/dev/work/${name}`,
      repository: name,
      available: true,
      settings: { automatic },
    },
  ],
});
const entry = (repository: string, number: number, over: Partial<Entry> = {}): Entry => ({
  pull_request: {
    repository,
    number,
    head_sha: "head",
    title: `Change ${number}`,
    url: `https://github.com/${repository}/pull/${number}`,
    state: "OPEN",
    draft: false,
    fork: false,
    authored_by_me: false,
    review_requested_from_me: false,
    author_has_write: true,
    team_membership_known: true,
    review: "",
    checks: "",
    merge: "",
    unresolved: null,
    unresolved_capped: false,
  },
  clone_id: repository,
  status: "no_review",
  version_count: 0,
  latest: null,
  risk_score: null,
  historical: false,
  stale: false,
  review: "",
  checks: "",
  merge: "",
  unresolved: null,
  unresolved_capped: false,
  review_minutes: null,
  ...over,
});
const reviewed = (at: string) => ({
  version: 1,
  generated_at: at,
  backend: "claude-code",
  model: "",
  recorded_cost_usd: null,
});

it("groups repositories by owner and shows what each has going on", async () => {
  const automatic: Automatic = {
    enabled: true,
    repositories: [
      { repository: "acme/api", enabled: true, pending: 0 },
      { repository: "acme/web", enabled: true, pending: 2 },
      { repository: "solo/tool", enabled: false, pending: 0 },
    ],
  };
  const jobs = [
    { id: "1", repository: "acme/api", pr: 1, state: "running" },
    { id: "2", repository: "acme/api", pr: 2, state: "done" },
  ] as Job[];
  await act(async () =>
    root.render(
      <RepositoriesPage
        Link={(props) => <a {...props} />}
        repositories={[
          repository("acme/api"),
          repository("solo/tool", false),
          repository("acme/web"),
        ]}
        automatic={automatic}
        entries={[
          entry("acme/api", 1, { latest: reviewed("2026-01-01T00:00:00Z") }),
          entry("acme/api", 2, { latest: reviewed("2026-02-01T00:00:00Z") }),
          entry("acme/api", 3, { historical: true }),
          entry("solo/tool", 4),
        ]}
        jobs={jobs}
        changed={async () => {}}
      />,
    ),
  );
  const sections = [...node.querySelectorAll("section[aria-label]")];
  expect(sections[0]!.querySelector(".list-heading img")!.getAttribute("src")).toBe(
    "https://github.com/acme.png?size=32",
  );
  expect(sections.map((s) => s.getAttribute("aria-label"))).toEqual(["acme", "solo"]);
  expect([...sections[0]!.querySelectorAll(".local-repo-name")].map((n) => n.textContent)).toEqual([
    "api",
    "web",
  ]);
  const row = (name: string) => node.querySelector(`[data-row-id="${name}"]`)!;
  // Two open pull requests (the third is closed), one reviewed most recently.
  expect(row("acme/api").textContent).toContain("Reviewing");
  expect(row("acme/api").textContent).toContain("2 open PRs");
  expect(row("acme/api").querySelectorAll(".local-repo-figure")[1]!.getAttribute("title")).toBe(
    formatDateTime("2026-02-01T00:00:00Z"),
  );
  expect(row("acme/web").textContent).toContain("2 waiting");
  expect(row("acme/web").textContent).toContain("No open PRs");
  expect(row("acme/web").textContent).toContain("Not reviewed yet");
  // Automatic reviews are marked only where they are off.
  expect(row("acme/api").textContent).not.toContain("Automatic reviews");
  expect(row("solo/tool").textContent).toContain("Automatic reviews off");
  expect(row("solo/tool").textContent).toContain("~/work/solo/tool");
});

const withTiles = (tiles?: { types?: string[] }): Repository => {
  const base = repository("acme/api");
  const settings = { ...base.settings, tiles };
  return { ...base, settings, clones: base.clones.map((c) => ({ ...c, settings })) };
};

function stubSettingsApi() {
  const puts: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === "PUT") puts.push(JSON.parse(String(init.body)));
      return Response.json({});
    }),
  );
  return puts;
}

const renderPage = (repositories: Repository[]) =>
  act(async () =>
    root.render(
      <RepositoryPage
        name="acme/api"
        repositories={repositories}
        loading={false}
        automatic={null}
        changed={async () => {}}
        section="reviews"
        setSection={() => {}}
        Link={(props) => <a {...props} />}
      />,
    ),
  );

it("saves its review settings without the tile types pinned to it, which the daemon keeps", async () => {
  const puts = stubSettingsApi();
  await renderPage([withTiles({ types: ["schema_change"] })]);
  // No layout preferences: the page arranges every review the same way.
  expect(node.querySelector("#repository-tile-text")).toBeNull();
  expect(node.querySelector("#repository-tile-pin")).toBeNull();
  const decisions = node.querySelector<HTMLInputElement>("#repository-decisions")!;
  await act(async () => decisions.click());
  expect(puts).toEqual([{ automatic: null, decisions: false }]);
});

it("turns review unit scopers on and off and offers to connect Linear while a Linear one is on", async () => {
  const puts: unknown[] = [];
  const connects: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "PUT") puts.push(JSON.parse(String(init.body)));
      if (String(url).includes("api/integrations/linear/connect")) {
        connects.push(String(url));
        return Response.json({ url: "https://linear.app/oauth/authorize" });
      }
      if (String(url).includes("api/integrations"))
        return Response.json([{ id: "linear", name: "Linear", state: "disconnected" }]);
      return Response.json({});
    }),
  );
  await renderPage([repository("acme/api")]);
  const toggle = (scoper: string) =>
    node.querySelector<HTMLInputElement>(`#repository-unit-scoper-${scoper}`)!;
  // Agent sessions and Linear are on by default; features and sprints are not.
  for (const scoper of ["session", "linear_issue", "linear_project"])
    expect(toggle(scoper).checked).toBe(true);
  for (const scoper of ["feature", "time_window"]) expect(toggle(scoper).checked).toBe(false);
  expect(node.querySelector("#repository-unit-window")).toBeNull();
  await act(async () => toggle("time_window").click());
  expect(node.querySelector("#repository-unit-window")).not.toBeNull();
  await act(async () => toggle("linear_issue").click());
  expect(puts).toEqual([
    {
      automatic: null,
      decisions: null,
      unit_scopers: ["session", "linear_issue", "linear_project", "time_window"],
    },
    {
      automatic: null,
      decisions: null,
      unit_scopers: ["session", "linear_project", "time_window"],
    },
  ]);
  const connect = [...node.querySelectorAll("button")].find(
    (b) => b.textContent === "Connect Linear",
  );
  await act(async () => connect!.click());
  expect(connects).toHaveLength(1);
  await act(async () => toggle("linear_project").click());
  expect(node.textContent).not.toContain("Connect Linear");
});

it.each([
  {
    state: "disconnected",
    text: "Linear issues and Linear projects make no units until Linear is connected.",
    button: "Connect Linear",
  },
  {
    state: "reconnect",
    text: "Linear needs you to sign in again. Linear issues and Linear projects make no units until Linear is connected.",
    button: "Reconnect Linear",
  },
  { state: "pending", text: "Finish signing in to Linear in your browser.", button: null },
  {
    state: "unconfigured",
    message: "Configure the Linear OAuth application to connect.",
    text: "Configure the Linear OAuth application to connect. Linear issues and Linear projects make no units until Linear is connected.",
    button: null,
  },
  {
    state: "unavailable",
    message: "Unlock your operating system credential store and try again.",
    text: "Unlock your operating system credential store and try again. Linear issues and Linear projects make no units until Linear is connected.",
    button: "Try again",
  },
  { state: "connected", text: null, button: null },
])(
  "with Linear $state, the Linear groupings' notice fits the state",
  async ({ state, message, text, button }) => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) =>
        String(url).includes("api/integrations")
          ? Response.json([{ id: "linear", name: "Linear", state, message }])
          : Response.json({}),
      ),
    );
    await renderPage([repository("acme/api")]);
    const notice = node.querySelector(".settings-row-notice .local-notice");
    expect(notice?.querySelector("p")?.textContent ?? null).toBe(text);
    expect([...(notice?.querySelectorAll("button") ?? [])].map((b) => b.textContent)).toEqual(
      button ? [button] : [],
    );
  },
);

it("shows an older app's picked grouping as on and keeps it on the next save", async () => {
  const puts: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === "PUT") puts.push(JSON.parse(String(init.body)));
      return Response.json({});
    }),
  );
  const base = repository("acme/api");
  const settings = { ...base.settings, unit_scoper: "feature" as const };
  const legacy = { ...base, settings, clones: base.clones.map((c) => ({ ...c, settings })) };
  await renderPage([legacy]);
  const toggle = (scoper: string) =>
    node.querySelector<HTMLInputElement>(`#repository-unit-scoper-${scoper}`)!;
  expect(toggle("feature").checked).toBe(true);
  expect(toggle("time_window").checked).toBe(false);
  await act(async () => toggle("linear_project").click());
  expect(puts).toEqual([
    { automatic: null, decisions: null, unit_scopers: ["session", "feature", "linear_issue"] },
  ]);
});

it("says what all groupings off means and which groupings need decision capture", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({})),
  );
  await renderPage([repository("acme/api")]);
  const status = node.querySelector("#repository-units-none")!;
  expect(status.getAttribute("role")).toBe("status");
  expect(status.textContent).toBe("");
  expect(node.textContent).not.toContain("Needs Capture decisions.");
  for (const scoper of ["session", "linear_issue", "linear_project"])
    await act(async () =>
      node.querySelector<HTMLInputElement>(`#repository-unit-scoper-${scoper}`)!.click(),
    );
  expect(node.querySelector("#repository-units-none")).toBe(status);
  expect(status.textContent).toBe(
    "With every grouping off, only stacks and groups you make are units.",
  );
  await act(async () => node.querySelector<HTMLInputElement>("#repository-decisions")!.click());
  const details = [...node.querySelectorAll(".settings-row")]
    .filter((row) => row.textContent?.includes("Needs Capture decisions."))
    .map((row) => row.querySelector(".settings-row-label")!.textContent);
  expect(details).toEqual(["Agent sessions", "Features"]);
});

it("says on Agent sessions when session goals are not read, and follows the setting", async () => {
  let decisions = { enabled: true, scope: false };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) =>
      Response.json(String(url).includes("api/settings/decisions") ? { decisions } : {}),
    ),
  );
  const draw = (tick: number) =>
    act(async () =>
      root.render(
        <DecisionsRevision.Provider value={tick}>
          <RepositoryPage
            name="acme/api"
            repositories={[repository("acme/api")]}
            loading={false}
            automatic={null}
            changed={async () => {}}
            section="reviews"
            setSection={() => {}}
            Link={(props) => <a {...props} />}
          />
        </DecisionsRevision.Provider>,
      ),
    );
  const row = () =>
    node.querySelector("#repository-unit-scoper-session")!.closest(".settings-row")!;
  await draw(0);
  expect(row().textContent).toContain("Extract session goals is off in Settings › Reviews");
  decisions = { enabled: false, scope: true };
  await draw(1);
  expect(row().textContent).toContain("Data extraction is off in Settings › Reviews");
  decisions = { enabled: true, scope: true };
  await draw(2);
  expect(row().textContent).not.toContain("is off in Settings");
});

/** acme/api and solo/tool as the daemon stores them: each save of a
 *  repository's settings replaces its scopers, as the daemon does. */
function unitsDaemon(linear = "connected") {
  const stored: Record<string, { unit_scopers?: UnitScoper[] }> = {
    "acme/api": {},
    "solo/tool": {},
  };
  const puts: { url: string; body: Record<string, unknown> }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "PUT") {
        const body = JSON.parse(String(init.body));
        puts.push({ url: String(url), body });
        const name = String(url).match(/api\/repositories\/(.+)\/settings/)?.[1] ?? "";
        if (body.unit_scopers) stored[name] = { unit_scopers: body.unit_scopers };
      }
      if (String(url).includes("api/integrations"))
        return Response.json([{ id: "linear", name: "Linear", state: linear }]);
      return Response.json({});
    }),
  );
  const read = (): Repository[] =>
    Object.entries(stored).map(([name, settings]) => {
      const base = repository(name);
      const merged = { ...base.settings, ...settings };
      return {
        ...base,
        settings: merged,
        clones: base.clones.map((c) => ({ ...c, settings: merged })),
      };
    });
  return { stored, puts, read };
}

const Link = (props: { href: string }) => <a {...props} />;

const drawUnits = (props: Partial<Parameters<typeof ReviewUnitsSection>[0]> = {}) =>
  act(async () =>
    root.render(
      <ReviewUnitsSection
        repositories={[]}
        loading={false}
        error=""
        automatic={null}
        changed={async () => {}}
        Link={Link}
        {...props}
      />,
    ),
  );

const summary = (name: string) =>
  node.querySelector(`#settings-units-${name.replace("/", "-")}-summary`)?.textContent;
const changeButton = (name: string) =>
  [...node.querySelectorAll("button")].find((b) =>
    b.getAttribute("aria-label")?.endsWith(`review units of ${name}`),
  )!;

it("lists each repository's groupings in Settings and changes them in place with its page's switches", async () => {
  const daemon = unitsDaemon();
  await drawUnits({ repositories: daemon.read() });
  expect(node.querySelector("#settings-review-units-heading")?.textContent).toBe("Review units");
  // Each repository links to its page and says which groupings are on.
  const links = [...node.querySelectorAll(".settings-units-repository a")];
  expect(links.map((a) => a.textContent)).toEqual(["acme/api", "solo/tool"]);
  expect(links[0]!.getAttribute("href")).toContain("page=repositories&repository=acme%2Fapi");
  expect(summary("acme/api")).toBe("Agent sessions, Linear issues, Linear projects");
  // Closed, no switches show; opened, the repository page's do.
  expect(node.querySelector('input[role="switch"]')).toBeNull();
  const button = changeButton("acme/api");
  expect(button.getAttribute("aria-expanded")).toBe("false");
  await act(async () => button.click());
  expect(button.getAttribute("aria-expanded")).toBe("true");
  expect(button.textContent).toBe("Done");
  const group = node.querySelector('[role="group"][aria-label="Review units of acme/api"]')!;
  expect(
    [...group.querySelectorAll(".settings-row-label")].map((label) => label.textContent),
  ).toEqual(["Agent sessions", "Features", "Linear issues", "Linear projects", "Sprints"]);
  const toggle = (scoper: string) =>
    node.querySelector<HTMLInputElement>(`#settings-units-acme-api-unit-scoper-${scoper}`)!;
  await act(async () => toggle("feature").click());
  await act(async () => toggle("time_window").click());
  // The same saves as the repository page's, to the repository's settings.
  expect(daemon.puts.map((p) => p.url.replace(/^.*?api\//, "api/"))).toEqual([
    "api/repositories/acme/api/settings",
    "api/repositories/acme/api/settings",
  ]);
  expect(daemon.puts.map((p) => p.body)).toEqual([
    {
      automatic: null,
      decisions: null,
      unit_scopers: ["session", "feature", "linear_issue", "linear_project"],
    },
    {
      automatic: null,
      decisions: null,
      unit_scopers: ["session", "feature", "linear_issue", "linear_project", "time_window"],
    },
  ]);
  expect(summary("acme/api")).toBe(
    "Agent sessions, Features, Linear issues, Linear projects, Sprints (2 wk)",
  );
  expect(node.querySelector("#settings-units-acme-api-unit-window")).not.toBeNull();
  // The other repository is untouched and stays closed.
  expect(summary("solo/tool")).toBe("Agent sessions, Linear issues, Linear projects");
  expect(node.querySelector("#settings-units-solo-tool-unit-scoper-session")).toBeNull();
  await act(async () => button.click());
  expect(node.querySelector('input[role="switch"]')).toBeNull();
});

it("keeps Settings and the repository page in step without a reload", async () => {
  const daemon = unitsDaemon();
  function Both() {
    const [repositories, setRepositories] = useState(daemon.read);
    const changed = async () => setRepositories(daemon.read());
    return (
      <>
        <ReviewUnitsSection
          repositories={repositories}
          loading={false}
          error=""
          automatic={null}
          changed={changed}
          Link={Link}
        />
        <RepositoryPage
          name="acme/api"
          repositories={repositories}
          loading={false}
          automatic={null}
          changed={changed}
          section="reviews"
          setSection={() => {}}
          Link={Link}
        />
      </>
    );
  }
  await act(async () => root.render(<Both />));
  const page = (scoper: string) =>
    node.querySelector<HTMLInputElement>(`#repository-unit-scoper-${scoper}`)!;
  const settings = (scoper: string) =>
    node.querySelector<HTMLInputElement>(`#settings-units-acme-api-unit-scoper-${scoper}`)!;
  await act(async () => changeButton("acme/api").click());
  // From Settings to the repository page.
  await act(async () => settings("feature").click());
  await act(async () => {});
  expect(daemon.stored["acme/api"]!.unit_scopers).toContain("feature");
  expect(page("feature").checked).toBe(true);
  // And back.
  await act(async () => page("session").click());
  await act(async () => {});
  expect(daemon.stored["acme/api"]!.unit_scopers).toEqual([
    "feature",
    "linear_issue",
    "linear_project",
  ]);
  expect(settings("session").checked).toBe(false);
  expect(summary("acme/api")).toBe("Features, Linear issues, Linear projects");
});

it("says while the repositories are read, when they can't be, and when there are none", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({})),
  );
  await drawUnits({ loading: true });
  expect(node.textContent).toContain("Reading the repositories…");
  const changed = vi.fn(async () => {});
  await drawUnits({ error: "connection refused", changed });
  expect(node.textContent).toContain("Couldn't read the repositories: connection refused");
  const retry = [...node.querySelectorAll("button")].find((b) => b.textContent === "Try again")!;
  await act(async () => retry.click());
  expect(changed).toHaveBeenCalledTimes(1);
  await drawUnits();
  expect(node.textContent).toContain("No repositories yet");
  expect(node.querySelector("a")!.getAttribute("href")).toContain("page=repositories");
  expect(node.querySelector(".settings-units-repository")).toBeNull();
});

it("offers to connect Linear once while a repository's Linear groupings are on", async () => {
  const daemon = unitsDaemon("disconnected");
  await drawUnits({ repositories: daemon.read() });
  const notices = () => [...node.querySelectorAll(".local-notice")];
  expect(notices()).toHaveLength(1);
  expect(notices()[0]!.textContent).toContain(
    "Linear issues and Linear projects make no units until Linear is connected.",
  );
  expect(notices()[0]!.querySelector("button")?.textContent).toBe("Connect Linear");
  // An opened repository does not repeat it under its Linear rows.
  await act(async () => changeButton("acme/api").click());
  expect(notices()).toHaveLength(1);
  // With no repository making Linear units, it goes.
  for (const name of ["acme/api", "solo/tool"]) daemon.stored[name] = { unit_scopers: ["session"] };
  await drawUnits({ repositories: daemon.read() });
  expect(notices()).toHaveLength(0);
});

/** Answers each PUT when the test says, `ok` or with a failure. */
function heldSaves() {
  const held: ((ok: boolean) => void)[] = [];
  const puts: Record<string, unknown>[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method !== "PUT") return Response.json({});
      puts.push(JSON.parse(String(init.body)));
      const ok = await new Promise<boolean>((answer) => held.push(answer));
      return ok ? Response.json({}) : new Response("disk full", { status: 500 });
    }),
  );
  const answer = (ok: boolean) =>
    act(async () => {
      held.shift()!(ok);
    });
  return { puts, answer };
}

it("says Saving… then Saved on a Settings row, and puts a failed save back with its error", async () => {
  const saves = heldSaves();
  await drawUnits({ repositories: [repository("acme/api")] });
  await act(async () => changeButton("acme/api").click());
  const row = node.querySelector(".settings-units-repository")!;
  const status = () => row.querySelector(".settings-saved")!.textContent;
  const features = () =>
    node.querySelector<HTMLInputElement>("#settings-units-acme-api-unit-scoper-feature")!;
  await act(async () => features().click());
  expect(status()).toBe("Saving…");
  await saves.answer(true);
  expect(status()).toBe("Saved");
  expect(features().checked).toBe(true);
  // drawUnits' repositories never change, as if the save was lost: the next
  // failure puts the switches back to what is stored, and says why.
  await act(async () =>
    node.querySelector<HTMLInputElement>("#settings-units-acme-api-unit-scoper-session")!.click(),
  );
  await saves.answer(false);
  expect(features().checked).toBe(false);
  expect(summary("acme/api")).toBe("Agent sessions, Linear issues, Linear projects");
  expect(row.querySelector(".settings-row-notice")?.textContent).toContain("disk full");
  expect(status()).toBe("");
});

it("opens a repository's page only once its Settings row's save is done", async () => {
  const saves = heldSaves();
  history.replaceState(null, "", "/?page=settings&section=reviews");
  await drawUnits({ repositories: [repository("acme/api")] });
  await act(async () => changeButton("acme/api").click());
  await act(async () =>
    node.querySelector<HTMLInputElement>("#settings-units-acme-api-unit-scoper-feature")!.click(),
  );
  const link = node.querySelector<HTMLAnchorElement>(".settings-units-repository a")!;
  await act(async () => link.click());
  expect(location.search).toBe("?page=settings&section=reviews");
  expect(link.getAttribute("aria-busy")).toBe("true");
  await saves.answer(true);
  expect(location.search).toContain("page=repositories&repository=acme%2Fapi");
  // A failed save keeps the page here, with its error.
  history.replaceState(null, "", "/?page=settings&section=reviews");
  await act(async () =>
    node.querySelector<HTMLInputElement>("#settings-units-acme-api-unit-scoper-feature")!.click(),
  );
  await act(async () => link.click());
  await saves.answer(false);
  expect(location.search).toBe("?page=settings&section=reviews");
  expect(node.textContent).toContain("disk full");
});

it("offers to connect Linear from what the switches hold, before the save lands", async () => {
  const daemon = unitsDaemon("disconnected");
  for (const name of ["acme/api", "solo/tool"]) daemon.stored[name] = { unit_scopers: ["session"] };
  await drawUnits({ repositories: daemon.read() });
  expect(node.querySelectorAll(".local-notice")).toHaveLength(0);
  await act(async () => changeButton("acme/api").click());
  await act(async () =>
    node
      .querySelector<HTMLInputElement>("#settings-units-acme-api-unit-scoper-linear_issue")!
      .click(),
  );
  expect(node.querySelectorAll(".local-notice")).toHaveLength(1);
});

it("gives repositories whose names differ only in punctuation their own controls", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({})),
  );
  await drawUnits({ repositories: [repository("acme/foo.bar"), repository("acme/foo-bar")] });
  for (const name of ["acme/foo.bar", "acme/foo-bar"])
    await act(async () => changeButton(name).click());
  const ids = [...node.querySelectorAll('input[role="switch"]')].map((input) => input.id);
  expect(new Set(ids).size).toBe(ids.length);
  expect(node.querySelector("#settings-units-acme-foo-bar-1-unit-scoper-session")).not.toBeNull();
});
