import { agentName, appURL, type ChatFocus } from "./api";
import { PAGES } from "./pages";
import { defaultView } from "./feature-links";
import { framesAllowedHere } from "./tiles/custom/environment";
import { CODE_PLACE } from "./review-view/model";
import { readSelection } from "@baum/viewer/review-selection";

/** The pages a page context names, as the MCP server knows them
 *  (`agentcontext` page names): the sidebar's lists, and the pages of one
 *  pull request, group, session, job or feature. */
type ContextPage =
  | "inbox"
  | "pulls"
  | "features"
  | "sessions"
  | "analytics"
  | "jobs"
  | "repositories"
  | "settings"
  | "pull_request"
  | "group"
  | "session"
  | "job"
  | "feature";

/** What the person has open in the app, as `agentcontext.PageContext`
 *  encodes it: the page, the thing it shows, its filters, the Settings or
 *  repository section, and the part of the page picked. The session panel
 *  reports it on every navigation (`PUT api/console/page`), so a
 *  conversation's agent always knows the current page. */
export type PageContext = {
  page: ContextPage;
  repository?: string;
  pull_request?: number;
  group?: string;
  session?: string;
  job?: string;
  feature?: string;
  section?: string;
  filters?: Record<string, string>;
  focus?: unknown;
};

/** The address parameters that name a page or its subject, never a filter
 *  (`agentcontext.reservedKeys`). */
const RESERVED = new Set([
  "page",
  "repository",
  "clone",
  "pr",
  "group",
  "session",
  "job",
  "feature",
  "section",
  "inbox",
  "peek",
]);
/** A filter's key as the MCP server's links take it. */
const FILTER_KEY = /^[a-z][a-z0-9_]{0,31}$/;
const MAX_FILTERS = 32;
const MAX_FILTER_VALUE = 256;
/** The longest subject the MCP server takes, in bytes (`maxPageText`). */
const MAX_PAGE_TEXT = 1024;
const encoder = new TextEncoder();
const bytes = (text: string) => encoder.encode(text).length;
/** The sections the MCP server knows (`settingsSections`,
 *  `repositorySections`); another is left out. */
const SETTINGS_SECTIONS = [
  "general",
  "appearance",
  "reviews",
  "fixes",
  "panel",
  "connections",
  "computer",
  "prompts",
  "tiles",
];
/** A saved tile type's name (`tilelibrary`), which the Tile library
 *  section's address names as `type`. */
const TILE_TYPE_NAME = /^[a-z][a-z0-9_]{0,63}$/;
const REPOSITORY_SECTIONS = ["reviews", "prompts", "registration"];
const LIST_PAGES: ContextPage[] = ["inbox", "pulls", "features", "sessions", "analytics", "jobs"];

/** The filters of a list page's address: every parameter but those naming
 *  the page or its subject, as the page's own links write them. */
function filtersOf(search: URLSearchParams): Record<string, string> | undefined {
  const filters: Record<string, string> = {};
  let count = 0;
  for (const [key, value] of search) {
    if (RESERVED.has(key) || !FILTER_KEY.test(key) || key in filters) continue;
    if (value.length > MAX_FILTER_VALUE || count >= MAX_FILTERS) continue;
    filters[key] = value;
    count++;
  }
  return count > 0 ? filters : undefined;
}

/** The page context of the app's address, the one place the app derives it:
 *  the inverse of the MCP server's `link`. `cloneRepository` names the
 *  repository of a clone id, for a pull request's address that names its
 *  clone. `tree` says the Features page shows the area tree, whose default
 *  view differs (`defaultView`). */
export function pageContextOf(
  search: URLSearchParams,
  cloneRepository: (clone: string) => string | undefined = () => undefined,
  hash = "",
  tree = false,
): PageContext {
  // The Timeline's addresses are the Features page's.
  const asked = search.get("page") ?? "inbox";
  const requested = asked === "timeline" ? "features" : asked;
  // A subject is named only as the MCP server takes it: a field of at most
  // MAX_PAGE_TEXT bytes, a pull request by its whole number.
  const subject = (key: string) => {
    const value = search.get(key);
    return value && bytes(value) <= MAX_PAGE_TEXT ? value : null;
  };
  const pr = search.get("pr") ?? "";
  const number = /^[1-9]\d{0,9}$/.test(pr) && Number(pr) <= 2 ** 31 - 1 ? Number(pr) : 0;
  const clone = subject("clone");
  const repository = subject("repository") ?? (clone ? cloneRepository(clone) : undefined);
  if ((requested === "inbox" || requested === "pulls") && number > 0 && repository) {
    const focus: Record<string, string> = tilesFocus(search);
    const anchor = hash.replace(/^#/, "");
    if (anchor) focus.anchor = anchor.slice(0, 512);
    // A desktop shell that mounts no tile frames cannot show a tile made in
    // chat: the agent is told so before it starts one.
    if (typeof window !== "undefined" && !framesAllowedHere()) focus.frames = "off";
    return {
      page: "pull_request",
      repository,
      pull_request: number,
      ...(Object.keys(focus).length > 0 ? { focus } : {}),
    };
  }
  const group = subject("group");
  if ((requested === "inbox" || requested === "pulls") && group) {
    return { page: "group", group };
  }
  const session = subject("session");
  if (requested === "sessions" && session) return { page: "session", session };
  const job = subject("job");
  if (requested === "jobs" && job) return { page: "job", job };
  const feature = subject("feature");
  if (requested === "features" && feature) return { page: "feature", feature };
  if (requested === "settings" || requested === "diagnostics") {
    // As the Settings page opens it: an unknown section is General.
    const asked = requested === "diagnostics" ? "computer" : (search.get("section") ?? "general");
    const section = SETTINGS_SECTIONS.includes(asked) ? asked : "general";
    // The Tile library's open type is its focus, as the agent reads it.
    const type = section === "tiles" ? search.get("type") : null;
    return {
      page: "settings",
      section,
      ...(type && TILE_TYPE_NAME.test(type) ? { focus: { type } } : {}),
    };
  }
  if (requested === "repositories") {
    const name = subject("repository");
    if (!name) return withFilters({ page: "repositories" }, search);
    // As a repository's page opens it: an unknown section is Reviews.
    const asked = search.get("section") ?? "reviews";
    return {
      page: "repositories",
      repository: name,
      section: REPOSITORY_SECTIONS.includes(asked) ? asked : "reviews",
    };
  }
  // The inbox's own pages (a new or edited inbox, the list of them) are the
  // Inbox's; an address naming no known page is the Inbox, as the app opens it.
  const page = LIST_PAGES.includes(requested as ContextPage) ? (requested as ContextPage) : "inbox";
  return withFilters({ page }, page === "features" ? withFeatureDefaults(search, tree) : search);
}

/** The review page's focus names where the
 *  person is reading, so a tile made or added from chat stands there: the
 *  tab, and on How it works the section (`context` for Where this fits), or
 *  the tile a link opened; on Code the file open. */
function tilesFocus(search: URLSearchParams) {
  const focus: Record<string, string> = {};
  const fits = (value: string | null): value is string =>
    Boolean(value) && bytes(value!) <= MAX_PAGE_TEXT;
  const selection = readSelection(search);
  switch (selection.kind) {
    case "tile":
      // The Code tab is a place of the page's own, not a tile.
      if (selection.id === CODE_PLACE) {
        focus.tab = "code";
        if (fits(selection.item ?? null)) focus.file = selection.item!;
        return focus;
      }
      focus.tab = "sections";
      if (fits(selection.id)) focus.tile = selection.id;
      return focus;
    case "section":
      focus.tab = "sections";
      if (fits(selection.id)) focus.section = selection.id;
      return focus;
    case "risk":
      focus.tab = "sections";
      if (fits(selection.section)) focus.section = selection.section;
      if (fits(selection.id)) focus.item = selection.id;
      return focus;
    case "changes":
      focus.tab = "sections";
      return focus;
    default:
      focus.tab = "overview";
      return focus;
  }
}

/** The Features page's address with the defaults it leaves out said, so the
 *  agent reads the list the page shows: the default view, and on Key
 *  decisions the key ones. */
function withFeatureDefaults(search: URLSearchParams, tree: boolean): URLSearchParams {
  const next = new URLSearchParams(search);
  if (search.get("tab") === "all") {
    if (!next.has("importance")) next.set("importance", "key");
  } else if (!next.has("view")) next.set("view", defaultView(tree));
  return next;
}

function withFilters(context: PageContext, search: URLSearchParams): PageContext {
  const filters = filtersOf(search);
  return filters ? { ...context, filters } : context;
}

const SECTION_TITLES: Record<string, string> = {
  general: "General",
  appearance: "Appearance",
  reviews: "Reviews",
  fixes: "Fixes",
  panel: "Session panel",
  connections: "Connections",
  computer: "This computer",
  prompts: "Prompts",
  tiles: "Tile library",
  registration: "Registration",
};

/** The page as the session panel's header names it: what the agent is
 *  looking at. `title` is the subject's own name, where the app knows it
 *  (a pull request's title). */
export function pageLabel(context: PageContext, title?: string): string {
  const named = (what: string) => (title ? `${title} · ${what}` : what);
  switch (context.page) {
    case "pull_request":
      return named(`${context.repository} #${context.pull_request}`);
    case "group":
      return named("Review group");
    case "session": {
      const agent = context.session?.split(":")[0] ?? "";
      return named(`${agentName(agent)} session`);
    }
    case "job":
      return named("Job");
    case "feature":
      return named("Change");
    case "settings": {
      const section = `Settings · ${SECTION_TITLES[context.section ?? "general"] ?? context.section}`;
      const type = (context.focus as { type?: unknown } | undefined)?.type;
      return context.section === "tiles" && typeof type === "string"
        ? `${section} · ${title ?? type}`
        : section;
    }
    case "repositories":
      return context.repository
        ? `${context.repository} · ${SECTION_TITLES[context.section ?? "reviews"] ?? context.section}`
        : "Repositories";
  }
  return PAGES.find((item) => item.page === context.page)?.label ?? context.page;
}

/** The app's address of a page context, as the MCP server's `link` builds it:
 *  where a proposal made on another page is saved. */
export function hrefOf(context: PageContext): string {
  const query = new URLSearchParams();
  switch (context.page) {
    case "pull_request":
      return appURL(
        `?repository=${encodeURIComponent(context.repository ?? "")}&pr=${context.pull_request ?? 0}`,
      );
    case "group":
      return appURL(`?group=${encodeURIComponent(context.group ?? "")}`);
    case "session":
      query.set("page", "sessions");
      query.set("session", context.session ?? "");
      break;
    case "job":
      query.set("page", "jobs");
      query.set("job", context.job ?? "");
      break;
    case "feature":
      query.set("page", "features");
      query.set("feature", context.feature ?? "");
      break;
    case "settings": {
      query.set("page", "settings");
      if (context.section) query.set("section", context.section);
      const type = (context.focus as { type?: unknown } | undefined)?.type;
      if (context.section === "tiles" && typeof type === "string" && TILE_TYPE_NAME.test(type))
        query.set("type", type);
      break;
    }
    case "repositories":
      query.set("page", "repositories");
      if (context.repository) query.set("repository", context.repository);
      if (context.section) query.set("section", context.section);
      break;
    default:
      query.set("page", context.page);
  }
  for (const [key, value] of Object.entries(context.filters ?? {})) query.set(key, value);
  return appURL(`?${query}`);
}

/** Whether two page contexts name the same page, its subject and section. */
export function samePage(a: PageContext, b: PageContext): boolean {
  return (
    a.page === b.page &&
    (a.repository ?? "").toLowerCase() === (b.repository ?? "").toLowerCase() &&
    (a.pull_request ?? 0) === (b.pull_request ?? 0) &&
    (a.group ?? "") === (b.group ?? "") &&
    (a.session ?? "") === (b.session ?? "") &&
    (a.job ?? "") === (b.job ?? "") &&
    (a.feature ?? "") === (b.feature ?? "") &&
    (a.section ?? "") === (b.section ?? "")
  );
}

/** Whether `context` is the page of the pull request `pull` names. */
export function onPull(
  context: PageContext,
  pull: { repository: string; pull_request: number },
): boolean {
  return (
    context.page === "pull_request" &&
    context.pull_request === pull.pull_request &&
    (context.repository ?? "").toLowerCase() === pull.repository.toLowerCase()
  );
}

/** The page context with the part of the review an Ask picked (`kind`
 *  section or overview, its `id`, `title` and `anchors`) added to its
 *  focus, beside the address's `anchor`, while that pull
 *  request's page is open: the agent reads it with the MCP server's `focus`
 *  tool. */
export function withPicked(
  context: PageContext,
  picked: { repository: string; pull_request: number; focus: ChatFocus | null } | null,
): PageContext {
  if (!picked?.focus || !onPull(context, picked)) return context;
  const base =
    context.focus && typeof context.focus === "object" && !Array.isArray(context.focus)
      ? (context.focus as Record<string, unknown>)
      : {};
  return { ...context, focus: { ...base, ...picked.focus } };
}

/** The part of the review a page context's focus names, as an Ask picked it;
 *  null when there is none. */
export function pickedFocus(context: PageContext): { kind: string; title: string } | null {
  const focus = context.focus as { kind?: unknown; title?: unknown; id?: unknown } | undefined;
  if (!focus || typeof focus !== "object" || typeof focus.kind !== "string") return null;
  const title =
    typeof focus.title === "string" && focus.title
      ? focus.title
      : focus.kind === "overview"
        ? "the overview"
        : typeof focus.id === "string"
          ? focus.id
          : focus.kind;
  return { kind: focus.kind, title };
}
