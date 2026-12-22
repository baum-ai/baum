import {
  type ReactNode,
  type RefObject,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import type { OpenSessionSource } from "@baum/viewer/components/decision-log";
import { formatCount, formatRelative } from "@baum/viewer/components/format";
import { KeywordSearch } from "@baum/viewer/components/decision-filters";
import { SectionLabel } from "@baum/viewer/components/section-label";
import { Empty } from "@baum/viewer/components/states";
import { Alert, Badge, Button, Card, SegmentedControl } from "@baum/viewer/components/ui";
import { fieldClassName } from "@baum/viewer/components/primitive-classes";
import { ListRow } from "@baum/viewer/components/list-row";
import {
  activitySpan,
  type DecisionPerson,
  type FeatureFacets,
  type FeatureSort,
  type FeatureSummary,
  type FeatureView as ApiView,
  featureQuery,
  featureStatusLabel,
  featureStatusTone,
  hasFeatureFilters,
  parseDecisionFilters,
  parseFeatureStatuses,
  personLabel,
  withDecisionFilters,
  withFeatureStatuses,
} from "@baum/viewer/decision-log";
import { ViewerLink, useUrlState } from "@baum/viewer/navigation";
import { appURL, backToOpener, request } from "./api";
import {
  defaultView,
  featureHref,
  featureName,
  openFeature,
  setTreeShown,
  whoOf,
  withoutFeature,
} from "./feature-links";
import {
  type Areas,
  type AreasView,
  AREA_PAGE,
  type AreaTree,
  type AreaTreeGroup,
  type AreaTreeNode,
  AreaBreadcrumb,
  ancestorsOf,
  areaAnchor,
  elsewhereLabel,
  notOnBranchTitle,
  groupKey,
  groupTotal,
  hasAreas,
  MapChanges,
  nestGroups,
  repositoryKey,
  repositoryNodes,
  treeRowIds,
  useAreaEdits,
  withBranch,
} from "./feature-areas";
import { FeaturePage, type FeatureReads } from "./feature-page";
import { MenuButton, type MenuItem, useContextMenu } from "./context-menu";
import { ListSection } from "./list";
import { LoadingStatus } from "./nine-dots";
import { ReadFailed, RetryAlert } from "./page-state";
import { AddMenu } from "./filter-menu";
import { useFeatureColumn } from "./pr-filter";
import { listKeys, useRowFocus, useShortcuts } from "./shortcuts";
import { useToast } from "./toast";
import { SavedStateNotice } from "./ui-state";
import "./features.css";

/** The Features page's directory: the features of the repositories shown,
 *  narrowed by a view and a person in its left column and by a search,
 *  status and sort above the list, drawn as a list or as cards, 30 at a
 *  time, or, once a repository shown has areas, as the area tree, every
 *  feature under its primary area and, over several repositories, each
 *  repository under its own heading. Everything it shows is kept in the
 *  address (`view`, `person`, `q`, `status`, `sort`, `layout`, `branch`,
 *  `map`, `map_repo`), so a reload or a copied link shows the same.
 *  The opened feature (`feature=`) shows as its own page over the
 *  directory, which stays as it was underneath. */

/** A view of the directory: one the API filters by, or every feature. */
export type FeatureView = ApiView | "all";

export const FEATURE_VIEWS: { value: FeatureView; label: string; empty: string }[] = [
  { value: "all", label: "All", empty: "No changes" },
  { value: "in_progress", label: "In progress", empty: "Nothing in progress" },
  { value: "changed_week", label: "Active this week", empty: "Nothing active this week" },
  {
    value: "shipped_recent",
    label: "Shipped recently",
    empty: "Nothing shipped in the last 30 days",
  },
  { value: "older", label: "Shipped earlier", empty: "Nothing shipped earlier" },
  { value: "abandoned", label: "Abandoned", empty: "Nothing abandoned" },
];

/** The tree's own order: each area's features by the share of their code
 *  it holds. */
type Sort = FeatureSort | "share";
const SORTS: { value: Sort; label: string; tree?: boolean }[] = [
  { value: "share", label: "Share of area", tree: true },
  { value: "recent", label: "Recent activity" },
  { value: "key", label: "Most key decisions" },
  { value: "title", label: "A–Z" },
];
type Layout = "areas" | "list" | "cards";

/** Rows shown at a time; "Show 30 more" adds as many. */
export const FEATURE_PAGE = 30;
/** The views the column lists after All until it is changed. */
const DEFAULT_VIEWS: readonly string[] = ["in_progress", "changed_week"];

/** The view, sort and layout the address holds; a missing or unknown value
 *  is the default, which differs once a repository has areas (`tree`):
 *  All, the tree and by share. */
export function directoryOf(
  search: URLSearchParams,
  tree = false,
): {
  view: FeatureView;
  sort: Sort;
  layout: Layout;
} {
  const view = search.get("view");
  const sort = search.get("sort");
  const asked = search.get("layout");
  const layout: Layout = asked === "cards" || asked === "list" ? asked : tree ? "areas" : "list";
  return {
    view: FEATURE_VIEWS.some((each) => each.value === view)
      ? (view as FeatureView)
      : defaultView(tree),
    sort: SORTS.some((each) => each.value === sort && (!each.tree || layout === "areas"))
      ? (sort as Sort)
      : layout === "areas"
        ? "share"
        : "recent",
    layout,
  };
}

const NO_ROWS: string[] = [];
/** A tree heading's id among the rows the keys walk. */
const headingRow = (key: string) => `heading:${key}`;
/** The address without Map history. */
function withoutMap(search: URLSearchParams): URLSearchParams {
  search.delete("map");
  search.delete("map_repo");
  return search;
}

/** The address with one of them changed, a default left out. */
function withDirectory(
  search: URLSearchParams,
  changes: Partial<ReturnType<typeof directoryOf>>,
  tree = false,
): URLSearchParams {
  const next = new URLSearchParams(search);
  const write = (key: string, value: string | undefined, fallback: string) => {
    if (value === undefined) return;
    if (value === fallback) next.delete(key);
    else next.set(key, value);
  };
  write("view", changes.view, defaultView(tree));
  write("layout", changes.layout, tree ? "areas" : "list");
  write("sort", changes.sort, directoryOf(next, tree).layout === "areas" ? "share" : "recent");
  return next;
}

/** What the facets read: the repositories and every filter, with the view
 *  but not the sort. The list adds the sort. */
function directoryFilters(scope: string, search: URLSearchParams, tree = false): string {
  const params = new URLSearchParams(scope);
  const query = featureQuery(parseDecisionFilters(search), parseFeatureStatuses(search));
  for (const [key, value] of query) params.append(key, value);
  const { view } = directoryOf(search, tree);
  if (view !== "all") params.set("view", view);
  return params.toString();
}

/** The list's or the tree's read: the facets' and the sort. */
export function directoryQuery(scope: string, search: URLSearchParams, tree = false): string {
  const params = new URLSearchParams(directoryFilters(scope, search, tree));
  const { sort } = directoryOf(search, tree);
  if (sort !== "recent") params.set("sort", sort);
  return params.toString();
}

/** The list's date headings when it is sorted by recent activity: the last
 *  7 days, the last 30 and earlier, as the views count them. */
export function dateSections<T extends Pick<FeatureSummary, "last_activity_at">>(
  rows: T[],
  now = Date.now(),
): { key: string; title: string; rows: T[] }[] {
  const day = 24 * 60 * 60 * 1000;
  const sections = [
    { key: "week", title: "This week", rows: [] as T[] },
    { key: "month", title: "This month", rows: [] as T[] },
    { key: "earlier", title: "Earlier", rows: [] as T[] },
  ];
  for (const row of rows) {
    const at = row.last_activity_at ? Date.parse(row.last_activity_at) : Number.NaN;
    const age = now - at;
    sections[age <= 7 * day ? 0 : age <= 30 * day ? 1 : 2]!.rows.push(row);
  }
  return sections.filter((section) => section.rows.length > 0);
}

/** How long what needs the counts waits for them. */
const FACETS_WAIT_MS = 3000;

/** How many features each view and each person holds under the other
 *  filters (`api/timeline/facets`), kept while a newer read is under way;
 *  `ended` once a first read answered or failed, or is not waited for any
 *  longer (`FACETS_WAIT_MS`). */
function useFacets(
  query: string,
  revision: number,
  active = true,
): { facets: FeatureFacets | null; ended: boolean } {
  const [facets, setFacets] = useState<FeatureFacets | null>(null);
  const [ended, setEnded] = useState(false);
  useEffect(() => {
    if (!active) return;
    const abort = new AbortController();
    const late = setTimeout(() => setEnded(true), FACETS_WAIT_MS);
    const path = query ? `api/timeline/facets?${query}` : "api/timeline/facets";
    request<FeatureFacets>(path, undefined, "GET", abort.signal)
      .then(setFacets, () => {})
      .finally(() => {
        if (!abort.signal.aborted) setEnded(true);
      });
    return () => {
      clearTimeout(late);
      abort.abort();
    };
  }, [query, revision, active]);
  return { facets, ended };
}

/** How many features the repositories shown have, unfiltered, for the
 *  page's bar: read on the Features tab, kept on Key decisions. `counts` is
 *  each repository's and `holding` names those with any, null until read;
 *  `counted` once that read ended, also when it failed or takes too long. */
export function useFeatureTotal(
  scope: string,
  revision: number,
  active: boolean,
): {
  total: number | null;
  counts: Record<string, number> | null;
  counted: boolean;
  holding: string[] | null;
} {
  const { facets, ended } = useFacets(scope, revision, active);
  const by = facets?.repositories;
  return {
    total: facets?.views.all ?? null,
    counts: by ?? null,
    counted: ended,
    holding: by ? Object.keys(by).filter((name) => by[name]! > 0) : null,
  };
}

/** The page's two tabs, drawn as Pull requests' Open and Closed are. */
export type FeaturesTab = "features" | "all";
export function FeaturesTabs({
  tab,
  total,
  onChange,
}: {
  tab: FeaturesTab;
  /** How many features the repositories have; null until read. */
  total: number | null;
  onChange: (tab: FeaturesTab) => void;
}) {
  const tabs = [
    { value: "features" as const, label: "Changes", count: total },
    { value: "all" as const, label: "Key decisions", count: null },
  ];
  return (
    <div className="local-filter-bar">
      <div role="group" aria-label="Show" className="local-tabs">
        {tabs.map((each) => (
          <button
            key={each.value}
            type="button"
            aria-pressed={each.value === tab}
            className="local-tab"
            onClick={() => onChange(each.value)}
          >
            {each.label}
            {each.count === null ? null : (
              <span className="local-tab-count">{formatCount(each.count)}</span>
            )}
          </button>
        ))}
      </div>
    </div>
  );
}

/** The headings of the tree folded (true) or unfolded by hand. */
type Folding = ReadonlyMap<string, boolean>;
const NO_FOLDING: Folding = new Map();

/** The features list as the page reads it, a page at a time. */
type FeaturePages = {
  rows: FeatureSummary[];
  /** Where the next page starts; null at the end. */
  cursor: string | null;
  /** The read of the first page for the current query and revision. */
  status: "loading" | "idle" | "failed";
  /** The read of the next page, by button. */
  more: "loading" | "idle" | "failed";
  /** The first page has been read for the current query. */
  loaded: boolean;
  loadMore: () => void;
};

export function FeaturesDirectory<S>({
  scope,
  repositories,
  counts,
  counted,
  arriving,
  revision,
  reads,
  openSession,
  withheldNote,
  pullRequestHref,
  repository,
  repositoryLabel,
  noFeatures,
  list,
  people,
  self,
  filter,
  retry,
  areas,
  areaTree,
}: {
  /** The repositories' part of every request, as `repository=` names them. */
  scope: string;
  /** The repositories shown. */
  repositories: string[];
  /** How many features each has, whatever the filters; null until read. */
  counts: Record<string, number> | null;
  /** That read ended, also when it failed or takes too long. */
  counted: boolean;
  /** The area to open at first: one an area link of a feature led to, whose
   *  repository was not shown. */
  arriving: RefObject<string | null>;
  revision: number;
  reads: FeatureReads;
  openSession: OpenSessionSource<S>;
  withheldNote: ReactNode;
  pullRequestHref: (repository: string, number: number) => string;
  /** The repository of a feature that does not name its own. */
  repository: string;
  /** How a row names its repository, over several; none over one. */
  repositoryLabel?: (fullName: string) => string;
  /** What the page says before there are any features. */
  noFeatures: ReactNode;
  /** The features as the address asks, 30 at a time (`directoryQuery`), or
   *  the tree's. */
  list: FeaturePages;
  /** Everyone among the people of the repositories' features. */
  people: DecisionPerson[];
  /** The user's address among them; "" while unknown. */
  self: string;
  /** The area tree's groups, read in place of the list in its layout. */
  areaTree: AreaTree;
  /** The filter menu for the repositories, status, file and dates. */
  filter: ReactNode;
  /** Reads the page again after a failed read. */
  retry: () => unknown;
  /** The areas of the repositories shown (`useAreas`). */
  areas: Areas;
}) {
  const url = useUrlState();
  const search = url.search;
  const maps = areas.views;
  const viewOf = (name: string) => maps.find((each) => each.repository === name);
  const mapped = (name: string) => hasAreas(viewOf(name));
  const tree = maps.some(hasAreas);
  const { view, sort, layout } = directoryOf(search, tree);
  // The page context says the view an address without one shows.
  useEffect(() => {
    setTreeShown(tree);
    return () => setTreeShown(false);
  }, [tree]);
  // The tree's repositories, those with most features first, each under its
  // own heading once there are several: those with areas or features, and
  // those that could not be read.
  const sizeOf = (name: string) =>
    Math.max(
      counts?.[name] ?? 0,
      areaTree.groups.reduce((sum, each) => sum + (each.repository === name ? each.count : 0), 0),
    );
  const bySize = [...repositories].sort((a, b) => sizeOf(b) - sizeOf(a));
  const unread = new Set([...areas.failed, ...(layout === "areas" ? areaTree.failed : [])]);
  const sections = bySize.filter((name) => mapped(name) || unread.has(name) || sizeOf(name) > 0);
  const headed = layout === "areas" && sections.length > 1;
  // The change log is of one repository, once it has features or areas: the
  // one picked, else the one with most features.
  const logs = bySize.filter((name) => {
    const view = viewOf(name);
    return view && (hasAreas(view) || view.retired.length > 0 || sizeOf(name) > 0);
  });
  const askedLog = search.get("map_repo");
  const log =
    repositories.find((name) => name === askedLog) ?? logs[0] ?? maps[0]?.repository ?? "";
  const changesShown = areas.read && log !== "" && search.get("map") === "changes";
  const showChanges = (of: string) =>
    write((current) => {
      current.set("map", "changes");
      if (repositories.length > 1) current.set("map_repo", of);
      return current;
    });
  const filters = parseDecisionFilters(search);
  const statuses = parseFeatureStatuses(search);
  const filtered = statuses.length > 0 || hasFeatureFilters(filters);
  const narrowed = filtered || filters.q !== "" || view !== "all";
  // Which repositories have features the tree itself says once read, unless
  // it is narrowed, when their counts do; until then it is not taken for one
  // repository's. Once known, the tree stays while it is narrowed.
  const known = useRef(false);
  known.current ||= repositories.length === 1 || (areaTree.readAt >= 0 && (counted || !narrowed));
  const settled = known.current;
  /** The one repository whose tree it is, whose controls the page has. */
  const sole = headed || !settled ? undefined : viewOf(sections[0] ?? repositories[0] ?? "");
  const write = (patch: (current: URLSearchParams) => URLSearchParams) =>
    url.update(patch, { preventScrollReset: true });
  const pickView = (next: FeatureView) =>
    write((current) => withDirectory(withoutMap(current), { view: next }, tree));

  const pickPerson = (next: string) =>
    write((current) => withDecisionFilters(withoutMap(current), { person: next }));
  const column = useFeatureColumn();
  const keptViews = column.views ?? DEFAULT_VIEWS;
  // The views in the column, All always and the one shown whether kept or not.
  const views = FEATURE_VIEWS.filter(
    ({ value }) =>
      value === "all" || keptViews.includes(value) || (value === view && !changesShown),
  );

  // The people are counted in the view picked; the views, whatever the view.
  const { facets } = useFacets(directoryFilters(scope, search, tree), revision);
  const total = facets?.views[view] ?? null;
  const menu = useContextMenu();
  const edits = useAreaEdits(maps, areas.reload, menu);
  // A form open in the tree stays in it, whatever the filters leave out.
  const { form } = edits;
  const writing = layout === "areas" && form !== null && (headed || form.area !== null);
  // While another query's first page reads, the last one's rows stay,
  // dimmed, from the first render on; a read that fails says so in their
  // place.
  const shown =
    (list.loaded || (list.status !== "failed" && (list.rows.length > 0 || writing))) &&
    (layout !== "areas" || settled);
  const stale = shown && list.status === "loading";
  const rows = shown ? list.rows : [];

  const opened = search.get("feature");
  const toast = useToast();
  // The page open now, for an answer that arrives once another is.
  const openedNow = useRef(opened);
  useEffect(() => {
    openedNow.current = opened;
    return () => {
      openedNow.current = null;
    };
  }, [opened]);
  // Back in the directory from a feature that went, whose row goes too, the
  // focus is on the directory's heading.
  const wentAway = useRef(false);
  useEffect(() => {
    if (opened || !wentAway.current) return;
    wentAway.current = false;
    focus.list.current
      ?.querySelector<HTMLElement>(".features-body:not([hidden]) .features-heading h2")
      ?.focus({ preventScroll: true });
  }, [opened]);
  // The headings folded or unfolded by hand, by key. The others start folded,
  // so the tree is an overview; a repository with areas starts open, showing
  // them. Under a filter, a view or a search all start open on what matched:
  // what is folded then holds until that changes, and once it is cleared the
  // tree is as it was folded before.
  const narrowing = narrowed ? directoryFilters(scope, search, tree) : "";
  const [folding, setFolding] = useState<{ whole: Folding; narrowed: Folding; narrowing: string }>(
    () => ({
      whole: new Map(arriving.current ? [[arriving.current, false]] : []),
      narrowed: NO_FOLDING,
      narrowing: "",
    }),
  );
  const open = new Set(repositories.filter(mapped).map(repositoryKey));
  const byHand = (of: typeof folding) =>
    !narrowed ? of.whole : of.narrowing === narrowing ? of.narrowed : NO_FOLDING;
  const foldedIn = (of: typeof folding, key: string) =>
    byHand(of).get(key) ?? (!narrowed && !open.has(key));
  const isFolded = (key: string) => !held.has(key) && foldedIn(folding, key);
  const fold = (key: string) => {
    if (held.has(key)) return;
    setFolding((current) => {
      const next = new Map(byHand(current)).set(key, !foldedIn(current, key));
      return narrowed ? { ...current, narrowed: next, narrowing } : { ...current, whole: next };
    });
  };
  /** The headings an area sits under: its repository's, then its areas'. */
  const above = (area: string) => {
    const view = maps.find((each) => each.areas.some(({ id }) => id === area));
    return view
      ? [repositoryKey(view.repository), ...ancestorsOf(view.areas, area).map(({ id }) => id)]
      : [];
  };
  // The headings above an open form, which stay open with it.
  const held = new Set(
    !form ? [] : form.area ? above(form.area) : [repositoryKey(form.repository)],
  );
  /** Opens an area and what it sits in, whatever narrows the tree. */
  const unfold = (area: string) =>
    setFolding((current) => {
      const opened = [...above(area), area].map((key) => [key, false] as const);
      return {
        whole: new Map([...current.whole, ...opened]),
        narrowed: new Map([...(narrowed ? byHand(current) : NO_FOLDING), ...opened]),
        narrowing,
      };
    });
  const byID = new Map(maps.flatMap((view) => view.areas.map((area) => [area.id, area])));
  // Each area, heaviest first, with its features. Under a filter, a view or
  // a search, a branch with none shown is left out, unless a form is open in
  // it; the areas a branch with some sits in hold them too, so they stay.
  const groups =
    layout === "areas"
      ? areaTree.groups.filter(
          (group) =>
            viewOf(group.repository) &&
            (!group.area_id || byID.has(group.area_id)) &&
            (groupTotal(group) > 0 ||
              (group.area_id &&
                (!narrowed || group.area_id === form?.area || held.has(group.area_id)))),
        )
      : [];
  const nodes = headed
    ? repositoryNodes(
        sections.filter(
          (name) =>
            unread.has(name) ||
            name === form?.repository ||
            groups.some((group) => group.repository === name),
        ),
        groups,
        mapped,
      )
    : nestGroups(groups);
  const actions = (feature: FeatureSummary): MenuItem[] => [
    { label: "Open change", hint: "↵", onSelect: () => openFeature(url, feature.id) },
    {
      label: "Copy link",
      onSelect: () =>
        void navigator.clipboard?.writeText(
          new URL(featureHref(feature.id, search), location.href).href,
        ),
    },
  ];
  const rowMenu = (event: React.MouseEvent) => {
    const id = (event.target as HTMLElement).closest("[data-row-id]")?.getAttribute("data-row-id");
    const feature = rows.find((each) => each.id === id);
    if (feature) menu.open(event, actions(feature), featureName(feature));
  };

  const ids = useMemo(
    () =>
      changesShown
        ? NO_ROWS
        : layout === "areas"
          ? // Each heading is a row of the keys too, which Enter folds.
            treeRowIds(nodes, isFolded, headingRow)
          : rows.map((row) => row.id),
    [
      rows,
      layout,
      maps,
      areas.failed,
      areaTree.failed,
      counts,
      folding,
      changesShown,
      narrowing,
      form?.repository,
      form?.area,
    ],
  );
  // Under a feature's page no row holds the focus; back from it, the focus
  // returns to its row.
  const focus = useRowFocus<HTMLDivElement>("features", opened ? NO_ROWS : ids);
  // Brings an area's heading into view under the filters, unless it is
  // already (`nearest`).
  const reveal = (key: string, nearest = false) => {
    const main = focus.list.current;
    const section = document.getElementById(areaAnchor(key));
    if (!main || !section) return false;
    const bar = main.querySelector<HTMLElement>(".features-filters")?.offsetHeight ?? 0;
    const top = section.getBoundingClientRect().top - main.getBoundingClientRect().top;
    if (!nearest || top < bar || top > main.clientHeight - 48)
      main.scrollTo({ top: main.scrollTop + top - bar });
    return true;
  };
  // After an edit, the area it left in place stays in view, once the tree
  // and the areas read again show it, and the tree is shown; an area the
  // tree leaves out is not waited for. So does the area arrived at.
  const revealing = useRef<string | null>(null);
  useEffect(() => {
    revealing.current = edits.notice?.area ?? arriving.current;
    arriving.current = null;
  }, [edits.notice]);
  const treeShown = layout === "areas" && !changesShown && !opened;
  useEffect(() => {
    const area = revealing.current;
    if (!area || !treeShown || areaTree.status !== "idle") return;
    const shown = (list: AreaTreeGroup[]) => list.some((group) => group.area_id === area);
    // An area moved into a folded one is opened to first.
    if (shown(groups) && above(area).some(isFolded)) {
      unfold(area);
      return;
    }
    // Once both reads know the area, it shows or the filters leave it out.
    if (reveal(area, true) || !shown(areaTree.groups) || (byID.has(area) && !shown(groups)))
      revealing.current = null;
  }, [areaTree.groups, areaTree.status, maps, treeShown, folding, settled]);
  // A new query's rows start at the top of the list, before they paint.
  const wasLoaded = useRef(list.loaded);
  useLayoutEffect(() => {
    if (list.loaded && !wasLoaded.current && focus.list.current) focus.list.current.scrollTop = 0;
    wasLoaded.current = list.loaded;
  });
  const searchBox = useRef<HTMLDivElement>(null);
  useShortcuts((event) => {
    // An opened feature's page has the keys.
    if (opened) return;
    if (listKeys(event, focus)) return;
    if (event.key === "/") {
      event.preventDefault();
      searchBox.current?.querySelector("input")?.focus();
    } else if (event.key === "[" || event.key === "]") {
      event.preventDefault();
      const at = views.findIndex((each) => each.value === view);
      const next = views[at + (event.key === "]" ? 1 : -1)];
      if (next) pickView(next.value);
    }
  });

  const labelOf = (feature: FeatureSummary) =>
    repositoryLabel?.(feature.repository?.full_name ?? repository);
  const linkProps = (id: string) => ({
    href: featureHref(id, search),
    "data-row-link": "",
    onClick: (event: React.MouseEvent) => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0)
        return;
      event.preventDefault();
      // Back from its page, the keys go on from its row.
      focus.setFocused(id);
      openFeature(url, id);
    },
  });

  const clear = (
    <Button
      variant="secondary"
      size="compact"
      onClick={() =>
        write((current) => {
          const next = withFeatureStatuses(
            withDecisionFilters(current, { q: "", file: "", person: "", from: "", to: "" }),
            [],
          );
          return next;
        })
      }
    >
      Clear filters
    </Button>
  );
  const viewLabel = FEATURE_VIEWS.find((each) => each.value === view)!;
  const branchPicker = (of: AreasView) =>
    of.branches?.length ? (
      <BranchPicker
        view={of}
        pick={(branch) =>
          write((current) => withBranch(current, repositories, maps, of.repository, branch))
        }
      />
    ) : null;
  /** What an edit of a repository said when at no area shown, and its New
   *  area while open. */
  const repositoryEdits = (name: string) => (
    <>
      {edits.notice?.repository === name &&
      !groups.some((group) => group.area_id && group.area_id === edits.notice?.area) ? (
        <p role="status" className="features-area-notice text-xs text-secondary">
          {edits.notice.text}
        </p>
      ) : null}
      {edits.editor(name, null)}
    </>
  );
  /** A repository's heading over several: its branch and its ⋯, then why it
   *  could not be read. */
  const repositoryHeading = (name: string) => {
    const of = viewOf(name);
    const items = (): MenuItem[] => [
      ...(mapped(name)
        ? [
            {
              label: "New area",
              disabled: edits.creating,
              note: edits.creating ? "A new area is open already" : undefined,
              onSelect: () => edits.startNew(name),
            },
          ]
        : []),
      { label: "Map history", onSelect: () => showChanges(name) },
    ];
    return {
      title: name,
      action: of ? (
        <div className="features-repository-actions">
          {mapped(name) ? branchPicker(of) : null}
          <MenuButton label={name} items={items} menu={menu} />
        </div>
      ) : undefined,
      description: (
        <>
          {unread.has(name) ? (
            <RetryAlert className="mx-6 my-2" retry={areas.reload}>
              {!of
                ? "Couldn't read this repository's areas."
                : areaTree.groups.some((group) => group.repository === name)
                  ? "Couldn't read this repository's changes again. They may be out of date."
                  : "Couldn't read this repository's changes."}
            </RetryAlert>
          ) : null}
          {repositoryEdits(name)}
        </>
      ),
    };
  };
  const body = !shown ? (
    list.status === "failed" ? (
      <ReadFailed what="changes" retry={retry} />
    ) : (
      <LoadingStatus block>Loading changes…</LoadingStatus>
    )
  ) : rows.length === 0 && !writing ? (
    facets?.views.all === 0 && !filtered ? (
      <Empty variant="page" title="No changes yet">
        {noFeatures}
      </Empty>
    ) : filtered ? (
      <Empty variant="page" title="No changes match these filters" action={clear} />
    ) : (
      <Empty
        variant="page"
        title={viewLabel.empty}
        action={
          <Button
            variant="secondary"
            size="compact"
            onClick={() => write((current) => withDirectory(current, { view: "all" }, tree))}
          >
            Show all changes
          </Button>
        }
      />
    )
  ) : layout === "areas" ? (
    nodes.map(function section({ group, children }: AreaTreeNode): ReactNode {
      // h2 at the top, a level down for each heading it sits in.
      const level = Math.min(6, (group.depth ?? 0) + (headed && !group.heading ? 3 : 2)) as
        | 2
        | 3
        | 4
        | 5
        | 6;
      const key = groupKey(group);
      const view = viewOf(group.repository);
      const area = group.area_id ? byID.get(group.area_id)! : null;
      const pending = Boolean(group.not_on_branch);
      const folders = ((pending ? view?.not_on_branch : view?.unmapped)?.folders ?? [])
        .slice(0, 4)
        .map((each) => each.path);
      const description = area
        ? area.description
        : folders.length > 0
          ? `${pending ? "Code only on other branches" : "Code under no area"}: ${folders.join(", ")}`
          : "";
      const rest = group.count - group.features.length;
      // What a Show more adds: each group it opens lists up to the next
      // multiple of AREA_PAGE.
      const next = (
        group.heading
          ? areaTree.groups.filter((each) => each.repository === group.repository)
          : [group]
      ).reduce(
        (sum, each) =>
          sum +
          Math.min(
            each.count - each.features.length,
            AREA_PAGE - (each.features.length % AREA_PAGE),
          ),
        0,
      );
      const folded = isFolded(key);
      // An area counts the features at or below it.
      const total = groupTotal(group);
      const empty = area && total === 0 && !narrowed;
      const saved = area && edits.notice?.area === area.id ? edits.notice.text : "";
      const moveError = area ? edits.moveError(area) : "";
      // The area's paths the branch viewed lacks, and where they are.
      const elsewhere = (area?.elsewhere ?? [])
        .map((each) => `${each.path}: ${elsewhereLabel(each)}`)
        .join("; ");
      return (
        <ListSection
          key={key}
          id={areaAnchor(key)}
          className={group.heading ? "features-repository" : "features-area"}
          title={area?.name ?? (pending && view ? notOnBranchTitle(view) : "Not in an area")}
          count={total}
          zero={Boolean(area)}
          rowId={headingRow(key)}
          collapsed={folded}
          level={level}
          toggle={() => fold(key)}
          action={area && view ? edits.button(view, area) : undefined}
          description={
            <>
              {description || empty || saved || elsewhere ? (
                <div className="features-area-description text-xs">
                  {description ? (
                    <p className="text-secondary" title={area ? area.paths.join("\n") : undefined}>
                      {description}
                    </p>
                  ) : null}
                  {elsewhere ? <p className="text-tertiary">{elsewhere}</p> : null}
                  {empty ? (
                    <p className="text-tertiary">
                      None of the changes has its code under these paths yet.
                    </p>
                  ) : null}
                  {saved ? (
                    <p role="status" className="features-area-saved">
                      {saved}
                    </p>
                  ) : null}
                </div>
              ) : null}
              {moveError ? <Alert className="mx-6 my-2">{moveError}</Alert> : null}
              {area ? edits.editor(group.repository, area) : null}
            </>
          }
          after={
            rest > 0 ? (
              <div className="features-area-more">
                <Button
                  variant="ghost"
                  size="compact"
                  onClick={() =>
                    areaTree.open(
                      group.repository,
                      // A repository's own features are of two groups: those
                      // on the branch viewed and those only on others.
                      ...(group.heading
                        ? [false, true].map((not_on_branch) =>
                            groupKey({ ...group, heading: false, not_on_branch }),
                          )
                        : [key]),
                    )
                  }
                >
                  Show {formatCount(next)} more
                </Button>
              </div>
            ) : null
          }
          nested={children.length > 0 ? children.map(section) : undefined}
          nestedClassName={group.heading ? undefined : "features-area-children"}
          {...(group.heading ? repositoryHeading(group.repository) : {})}
        >
          {group.features.map((feature) => (
            <FeatureRow
              key={feature.id}
              feature={feature}
              focused={focus.focused === feature.id}
              link={linkProps(feature.id)}
              actions={
                <MenuButton
                  label={featureName(feature)}
                  items={() => actions(feature)}
                  menu={menu}
                />
              }
            />
          ))}
        </ListSection>
      );
    })
  ) : layout === "cards" ? (
    <ul aria-label="Changes" className="features-cards">
      {rows.map((feature) => (
        <FeatureCard
          key={feature.id}
          feature={feature}
          repository={labelOf(feature)}
          focused={focus.focused === feature.id}
          link={linkProps(feature.id)}
        />
      ))}
    </ul>
  ) : (
    (sort === "recent"
      ? dateSections(rows)
      : [{ key: "all", title: SORTS.find((each) => each.value === sort)!.label, rows }]
    ).map((section) => (
      <ListSection key={section.key} title={section.title} count={section.rows.length}>
        {section.rows.map((feature) => (
          <FeatureRow
            key={feature.id}
            feature={feature}
            repository={labelOf(feature)}
            focused={focus.focused === feature.id}
            link={linkProps(feature.id)}
            actions={
              <MenuButton label={featureName(feature)} items={() => actions(feature)} menu={menu} />
            }
          />
        ))}
      </ListSection>
    ))
  );

  return (
    <div className={cn("features-layout", opened && "feature-open")}>
      <FeatureNav
        view={changesShown ? null : view}
        views={views}
        column={column}
        people={people}
        self={self}
        facets={facets}
        person={filters.person}
        onView={pickView}
        onPerson={pickPerson}
        mapChanges={
          logs.length > 0
            ? { shown: changesShown, open: () => showChanges(changesShown ? log : logs[0]!) }
            : null
        }
      />
      <div ref={focus.list} className="features-main" onContextMenu={rowMenu}>
        {menu.menu}
        {edits.dialog}
        {changesShown ? (
          <div className="features-body">
            <div className="features-heading">
              <h2 tabIndex={-1}>Map history</h2>
              {logs.length > 1 ? (
                <select
                  aria-label="Repository"
                  className={cn(fieldClassName({ kind: "select" }), "w-auto min-w-0 max-w-full")}
                  value={log}
                  onChange={(event) => showChanges(event.target.value)}
                >
                  {(logs.includes(log) ? logs : [log, ...logs]).map((name) => (
                    <option key={name}>{name}</option>
                  ))}
                </select>
              ) : null}
              <p>
                What happened to the areas and changes, newest first: what the model did, people's
                edits and what moved to another area. Answer an entry from its ⋯.
              </p>
            </div>
            <MapChanges
              key={log}
              repository={log}
              view={viewOf(log) ?? null}
              revision={revision}
              link={linkProps}
              pullRequestHref={(number) => pullRequestHref(log, number)}
              edits={edits}
              menu={menu}
            />
          </div>
        ) : null}
        <div hidden={changesShown} className="local-filter-bar features-filters">
          <div ref={searchBox} className="timeline-search">
            <KeywordSearch
              label="Search changes"
              value={filters.q}
              onChange={(q) => write((current) => withDecisionFilters(current, { q }))}
            />
            <kbd aria-hidden="true" className="key-hint">
              /
            </kbd>
          </div>
          {filter}
          {/* The branch and the sort keep to one row. */}
          <div className="features-view-pickers">
            {layout === "areas" && sole ? branchPicker(sole) : null}
            <select
              aria-label="Sort"
              className={cn(fieldClassName({ kind: "select" }), "w-auto")}
              value={sort}
              onChange={(event) =>
                write((current) =>
                  withDirectory(current, { sort: event.target.value as Sort }, tree),
                )
              }
            >
              {SORTS.filter((each) => !each.tree || layout === "areas").map((each) => (
                <option key={each.value} value={each.value}>
                  {each.label}
                </option>
              ))}
            </select>
          </div>
          <SegmentedControl
            label="Show as"
            className="ml-auto"
            value={layout}
            onChange={(next) => write((current) => withDirectory(current, { layout: next }, tree))}
            items={[
              ...(tree ? [{ value: "areas" as const, label: "Areas" }] : []),
              { value: "list" as const, label: "List" },
              { value: "cards" as const, label: "Cards" },
            ]}
          />
        </div>
        <div hidden={changesShown} className="features-body">
          <div className="features-heading">
            <h2 tabIndex={-1}>{viewLabel.label}</h2>
            {layout !== "areas" && list.loaded && total !== null && rows.length > 0 ? (
              <p role="status">
                Showing {formatCount(Math.min(rows.length, total))} of {formatCount(total)}
              </p>
            ) : null}
            {layout === "areas" && sole ? (
              <Button
                variant="secondary"
                size="compact"
                className="ml-auto self-center"
                disabled={edits.creating}
                onClick={() => edits.startNew(sole.repository)}
              >
                New area
              </Button>
            ) : null}
          </div>
          {layout === "areas" && sole ? repositoryEdits(sole.repository) : null}
          {/* Over several repositories, each says so under its heading. */}
          {unread.size > 0 && !(headed && (rows.length > 0 || writing)) ? (
            <RetryAlert className="mx-6 mb-2" retry={areas.reload}>
              Couldn't read the areas
              {repositories.length > 1 ? ` of ${[...unread].join(", ")}` : ""}.
            </RetryAlert>
          ) : null}
          {list.loaded && list.status === "failed" ? (
            <RetryAlert className="mx-6 mb-2" retry={retry}>
              Couldn't read the changes again. The list may be out of date.
            </RetryAlert>
          ) : null}
          <div className={cn(stale && "features-stale")}>{body}</div>
          {list.loaded && list.cursor ? (
            <div className="features-more">
              {list.more === "loading" ? (
                <LoadingStatus>Loading more changes…</LoadingStatus>
              ) : list.more === "failed" ? (
                <RetryAlert retry={list.loadMore}>Couldn't load more changes.</RetryAlert>
              ) : (
                <Button
                  variant="secondary"
                  size="compact"
                  // The rows a read of the first page brings replace these.
                  disabled={list.status === "loading"}
                  onClick={list.loadMore}
                >
                  Show {FEATURE_PAGE} more
                </Button>
              )}
            </div>
          ) : null}
        </div>
      </div>
      {opened ? (
        <FeaturePage
          key={opened}
          id={opened}
          revision={revision}
          reads={reads}
          openSession={openSession}
          withheldNote={withheldNote}
          pullRequestHref={(number, of) => pullRequestHref(of ?? repository, number)}
          repositoryLabel={repositoryLabel}
          backLabel={viewLabel.label}
          back={{
            href: appURL(`?${withoutFeature(search)}`),
            // Where it was opened from, else the directory.
            go: () => backToOpener() || write(withoutFeature),
          }}
          onFile={(file) =>
            write((current) => withDecisionFilters(withoutFeature(current), { file }))
          }
          onEdited={() => {
            void retry();
            areas.reload();
          }}
          onDeleted={(id, name) => {
            // Nothing is left to show: back in the directory, which says so.
            if (openedNow.current === id) {
              wentAway.current = true;
              focus.setFocused(null);
              write(withoutFeature);
            }
            void retry();
            areas.reload();
            toast({
              title: "Change removed",
              detail: `Nothing was left in ${name} but the area set for it.`,
            });
          }}
          areasIn={
            areas.read
              ? (of) =>
                  viewOf(
                    of ||
                      (list.rows.find((each) => each.id === opened)?.repository?.full_name ??
                        repository),
                  )
              : undefined
          }
          breadcrumb={(of, home) => (
            <AreaBreadcrumb
              view={of}
              id={opened}
              home={home}
              onArea={(area) => {
                // Back in the tree, the area unfolded and in view; of a
                // repository not shown, in that one's, where the page
                // starts anew.
                if (!repositories.includes(of.repository)) arriving.current = area;
                write((current) => {
                  const next = withoutMap(withoutFeature(current));
                  if (next.get("layout") === "list" || next.get("layout") === "cards")
                    next.delete("layout");
                  if (!repositories.includes(of.repository)) next.set("repo", of.repository);
                  return next;
                });
                unfold(area);
                requestAnimationFrame(() => reveal(area));
              }}
            />
          )}
        />
      ) : null}
    </div>
  );
}

/** The left column: the views, then the people, each with how many features
 *  it holds under the other filters. It lists a few; the others are added
 *  from its menus, and all but All are removed from their own. */
function FeatureNav({
  view,
  views,
  column,
  people: everyone,
  self,
  facets,
  person,
  onView,
  onPerson,
  mapChanges,
}: {
  /** The view shown; null while Map history is. */
  view: FeatureView | null;
  /** The views the column lists. */
  views: typeof FEATURE_VIEWS;
  column: ReturnType<typeof useFeatureColumn>;
  people: DecisionPerson[];
  self: string;
  facets: FeatureFacets | null;
  person: string;
  onView: (view: FeatureView) => void;
  onPerson: (email: string) => void;
  /** Map history, once the repository shown has features or areas. */
  mapChanges: { shown: boolean; open: () => void } | null;
}) {
  const nav = useRef<HTMLElement>(null);
  const menu = useContextMenu();
  const items = () => [
    ...(nav.current?.querySelectorAll<HTMLElement>(".settings-nav-item[data-item]") ?? []),
  ];
  // What was added takes the focus once it is listed.
  const added = useRef("");
  useEffect(() => {
    const item = items().find((each) => each.dataset.item === added.current);
    // An effect left from the render before can run first: it waits.
    if (!item) return;
    item.focus();
    added.current = "";
  });
  const keptViews = column.views ?? DEFAULT_VIEWS;
  // A user who removed themselves and was added back before it was known who
  // they are is among the people added.
  const listsSelf = !column.hide_self || column.people?.includes(self);
  const keptPeople = [
    ...(self && listsSelf ? [self] : []),
    ...(column.people ?? []).filter((email) => email !== self),
  ];
  const counts = new Map(facets?.people.map((each) => [each.email, each.feature_count]));
  const countOf = (email: string) => counts.get(email) ?? 0;
  // The repositories' people, by address: someone kept who is not among them
  // is left out. The person picked stays listed, under the name an earlier
  // read gave them.
  const known = new Map<string, DecisionPerson>();
  for (const each of [...everyone, ...(facets?.people ?? [])]) known.set(each.email, each);
  const names = useRef(new Map<string, string>());
  for (const [email, each] of known) names.current.set(email, personLabel(each));
  const nameOf = (email: string) => names.current.get(email) ?? email;
  const people = keptPeople.filter((email) => known.has(email));
  if (person && !people.includes(person)) people.push(person);
  // In a narrow window each group scrolls sideways: the view and the person
  // shown are in sight, again when names or counts arriving move them, unless
  // the focus is on something else there.
  const layout = [!!facets, ...views.map((each) => each.value), ...people.map(nameOf)].join();
  useEffect(() => {
    for (const shown of items()) {
      const focused = shown.closest(".features-nav-group")?.contains(document.activeElement);
      if (shown.ariaCurrent && (!focused || shown === document.activeElement))
        shown.scrollIntoView({ block: "nearest", inline: "nearest" });
    }
  }, [view, person, layout]);
  const addable = [...known.values()]
    .filter((each) => !keptPeople.includes(each.email))
    .sort((a, b) => countOf(b.email) - countOf(a.email));

  /** Lists a view or a person in the column, or no longer does. The user is
   *  kept apart from the people added (`FeatureColumn`). */
  const list = (key: "views" | "people", value: string, listed: boolean) =>
    column.change((current) => {
      const { hide_self: _, ...shown } = current;
      const kept = (current[key] ?? (key === "views" ? DEFAULT_VIEWS : [])).filter(
        (each) => each !== value,
      );
      if (key === "people" && value === self)
        return { ...shown, people: kept, ...(listed ? {} : { hide_self: true }) };
      return { ...current, [key]: listed ? [...kept, value] : kept };
    });
  const add = (key: "views" | "people", value: string) => {
    added.current = value;
    list(key, value, true);
    if (key === "views") onView(value as FeatureView);
    else onPerson(value);
  };
  const remove = (key: "views" | "people", value: string) => {
    // The item before it takes the focus; All is always there.
    const at = items().findIndex((each) => each.dataset.item === value);
    items()[at - 1]?.focus();
    list(key, value, false);
    if (value === view) onView("all");
    if (value === person) onPerson("");
  };
  const item = (
    key: "views" | "people",
    value: string,
    label: string,
    count: number | undefined,
    button: React.ComponentProps<"button">,
  ) => {
    const actions = (): MenuItem[] => [
      { label: "Remove from the column", onSelect: () => remove(key, value) },
    ];
    const removable = value !== "all";
    return (
      <div
        key={value}
        className={cn("features-nav-item", removable && "removable")}
        onContextMenu={removable ? (event) => menu.open(event, actions(), label) : undefined}
      >
        <button type="button" data-item={value} className="settings-nav-item" {...button}>
          <span className="settings-nav-label truncate">{label}</span>
          {count === undefined ? null : <Badge size="compact">{formatCount(count)}</Badge>}
        </button>
        {removable ? <MenuButton label={label} items={actions} menu={menu} /> : null}
      </div>
    );
  };
  return (
    <nav
      ref={nav}
      aria-label="Views and people"
      className="settings-nav features-nav"
      // What the keys reach is wholly in sight in a narrow window's rows; a
      // press of the pointer moves nothing.
      onFocus={({ target }) => {
        if (!target.closest(".filter-menu-panel") && target.matches(":focus-visible"))
          target.scrollIntoView({ block: "nearest", inline: "nearest" });
      }}
    >
      {menu.menu}
      <SectionLabel className="features-nav-label">Views</SectionLabel>
      <div className="features-nav-group">
        {views.map((each) =>
          item("views", each.value, each.label, facets?.views[each.value], {
            "aria-current": each.value === view ? "page" : undefined,
            onClick: () => onView(each.value),
          }),
        )}
        {FEATURE_VIEWS.some(({ value }) => value !== "all" && !keptViews.includes(value)) ? (
          <AddMenu
            label="Add view"
            placeholder="Add a view…"
            options={FEATURE_VIEWS.filter(
              ({ value }) => value !== "all" && !keptViews.includes(value),
            ).map(({ value, label }) => ({ value, label, count: facets?.views[value] }))}
            onPick={(value) => add("views", value)}
          />
        ) : null}
      </div>
      {people.length > 0 || addable.length > 0 ? (
        <>
          <SectionLabel className="features-nav-label">People</SectionLabel>
          <div className="features-nav-group">
            {people.map((email) =>
              item("people", email, nameOf(email), facets ? countOf(email) : undefined, {
                "aria-pressed": email === person,
                "aria-current": email === person ? "true" : undefined,
                title: email === person ? "Show everyone's changes" : undefined,
                onClick: () => onPerson(email === person ? "" : email),
              }),
            )}
            {addable.length > 0 ? (
              <AddMenu
                label="Add person"
                placeholder="Find a person…"
                options={addable.map((each) => ({
                  value: each.email,
                  label: personLabel(each),
                  words: `${each.login ?? ""} ${each.email}`,
                  count: facets ? countOf(each.email) : undefined,
                }))}
                onPick={(email) => add("people", email)}
              />
            ) : null}
          </div>
        </>
      ) : null}
      <SavedStateNotice state={column.saved} label="the column" />
      {mapChanges ? (
        <>
          <SectionLabel className="features-nav-label">Areas</SectionLabel>
          <div className="features-nav-group">
            <button
              type="button"
              className="settings-nav-item"
              aria-current={mapChanges.shown ? "page" : undefined}
              onClick={mapChanges.open}
            >
              <span className="settings-nav-label">Map history</span>
            </button>
          </div>
        </>
      ) : null}
    </nav>
  );
}

/** One feature of the list: its title, which opens it, its status, its
 *  top key decision, how many key decisions it has and its last change. */
function FeatureRow({
  feature,
  repository,
  focused,
  link,
  actions,
}: {
  feature: FeatureSummary;
  repository?: string;
  focused: boolean;
  link: ReturnType<FeatureLinkProps>;
  actions: ReactNode;
}) {
  const keys = feature.key_count ?? 0;
  const line = [
    keys > 0 ? `${formatCount(keys)} key` : "",
    feature.top_key_decision?.summary,
    repository,
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <ListRow data-row-id={feature.id} data-focused={focused || undefined} className="features-row">
      <div className="min-w-0">
        <ViewerLink {...link} className={cn("features-title", FOCUS_RING)}>
          {featureName(feature)}
        </ViewerLink>
        {line ? (
          <p className="truncate text-xs text-tertiary" title={line}>
            {line}
          </p>
        ) : null}
      </div>
      <Badge size="compact" tone={featureStatusTone(feature.status)} className="features-status">
        {featureStatusLabel(feature.status)}
      </Badge>
      <span
        className="features-figure text-xs text-tertiary"
        title={feature.last_activity_at ?? undefined}
      >
        {feature.last_activity_at ? formatRelative(feature.last_activity_at) : ""}
      </span>
      <div className="features-actions">{actions}</div>
    </ListRow>
  );
}

type FeatureLinkProps = (feature: FeatureSummary) => {
  href: string;
  "data-row-link": string;
  onClick: (event: React.MouseEvent) => void;
};

/** One feature as a card: status, dates and people, its title and the
 *  first line of its description, up to two key decisions and its counts. */
function FeatureCard({
  feature,
  repository,
  focused,
  link,
}: {
  feature: FeatureSummary;
  repository?: string;
  focused: boolean;
  link: ReturnType<FeatureLinkProps>;
}) {
  const top = feature.top_key_decision;
  const keys = [
    ...(top ? [{ id: top.id, summary: top.summary, who: whoOf(top.who, top.person) }] : []),
    ...feature.key_decisions
      .filter((each) => each.id !== top?.id)
      // A key decision the feature's text names carries no person: the
      // feature's own, when it has one.
      .map((each) => ({
        id: each.id,
        summary: each.summary,
        who: whoOf(each.who, feature.people.length === 1 ? feature.people[0]! : null),
      })),
  ].slice(0, 2);
  const span = activitySpan(feature.first_activity_at, feature.last_activity_at);
  return (
    <li data-row-id={feature.id} data-focused={focused || undefined} className="features-card">
      <Card size="panel" className="h-full gap-2.5">
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-tertiary">
          <Badge size="compact" tone={featureStatusTone(feature.status)}>
            {featureStatusLabel(feature.status)}
          </Badge>
          {span ? <span>{span}</span> : null}
          {feature.people.length > 0 ? (
            <span className="ml-auto truncate">
              {feature.people.slice(0, 3).map(personLabel).join(", ")}
              {feature.people.length > 3 ? ` +${formatCount(feature.people.length - 3)}` : ""}
            </span>
          ) : null}
        </div>
        <div className="min-w-0">
          <ViewerLink {...link} className={cn("features-title", FOCUS_RING)}>
            {featureName(feature)}
          </ViewerLink>
          {repository ? <p className="truncate text-xs text-tertiary">{repository}</p> : null}
          {feature.description ? (
            <p className="truncate text-secondary" title={feature.description}>
              {feature.description}
            </p>
          ) : null}
        </div>
        {keys.length > 0 ? (
          <ul aria-label="Key decisions" className="features-keys">
            {keys.map((each) => (
              <li key={each.id}>
                <span className="min-w-0 flex-1">{each.summary}</span>
                <span className="flex-none text-xs text-tertiary">{each.who}</span>
              </li>
            ))}
          </ul>
        ) : null}
        <p className="mt-auto text-xs text-tertiary">
          {formatCount(feature.key_count ?? 0)} key · {formatCount(feature.other_count ?? 0)} other
        </p>
      </Card>
    </li>
  );
}

/** The branch the area map is viewed from: the default branch, those with
 *  an open pull request and the clone's local ones not merged into it, the
 *  last committed to first. */
function BranchPicker({ view, pick }: { view: AreasView; pick: (branch: string) => void }) {
  return (
    <label className="features-branch" title="View the areas from a branch">
      <span>Branch</span>
      <select
        className={cn(fieldClassName({ kind: "select" }), "w-auto min-w-0 max-w-56")}
        value={view.branch ?? ""}
        onChange={(event) => pick(event.target.value)}
      >
        <option value="">{view.default_branch || "main"}</option>
        {[
          { label: "Open pull requests", pulls: true },
          { label: "Local branches", pulls: false },
        ].map((group) => {
          const branches = (view.branches ?? []).filter(
            (each) => Boolean(each.pull) === group.pulls,
          );
          return branches.length > 0 ? (
            <optgroup key={group.label} label={group.label}>
              {branches.map((each) => (
                <option key={each.name} value={each.name} title={each.title || undefined}>
                  {each.pull && !each.fork ? `${each.name} · #${each.pull}` : each.name}
                </option>
              ))}
            </optgroup>
          ) : null;
        })}
      </select>
    </label>
  );
}
