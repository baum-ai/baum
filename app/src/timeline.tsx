import { type RefObject, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import type { DetailState, OpenSessionSource } from "@baum/viewer/components/decision-log";
import type { FeatureState } from "@baum/viewer/components/feature-log";
import { formatCount } from "@baum/viewer/components/format";
import { Empty } from "@baum/viewer/components/states";
import { PageRead, RetryAlert, readState } from "./page-state";
import {
  type TimelineList,
  TimelinePage as SharedTimelinePage,
} from "@baum/viewer/components/timeline-page";
import { Alert, Button, SegmentedControl } from "@baum/viewer/components/ui";
import { useDisclosure } from "@baum/viewer/components/use-disclosure";
import {
  type AuthorCount,
  type DecisionDetail,
  type DecisionFile,
  type DecisionSummary,
  decisionQuery,
  type FeatureDetail,
  type FeatureSummary,
  type LogTab,
  parseDecisionFilters,
  withLogTab,
  withDecisionFilters,
} from "@baum/viewer/decision-log";
import { useUrlState } from "@baum/viewer/navigation";
import { humanize } from "@baum/viewer/review-document";
import { appURL, isActiveJob, request, type Job } from "./api";
import {
  BuildStatus,
  buildJobOf,
  NO_CLONE,
  useBuildState,
  useFeatureBuildStart,
} from "./feature-build";
import { LoadingStatus } from "./nine-dots";
import {
  type LiveTranscriptAnswer,
  parseLiveTranscript,
  TranscriptCard,
} from "./session-transcript";
import { PageBar, RefreshButton, useReread } from "./shell";
import { listKeys, listStep, useRowFocus, useShortcuts } from "./shortcuts";
import { FilterBar, FilterButton } from "./filter-menu";
import { useTopLayer } from "./top-layer";
import { KeywordSearch } from "@baum/viewer/components/decision-filters";
import {
  timelineFields,
  timelineFilter,
  timelineQuery,
  withTimelineQuery,
} from "./timeline-filter";
import {
  directoryOf,
  directoryQuery,
  FEATURE_PAGE,
  FeaturesDirectory,
  FeaturesTabs,
  useFeatureTotal,
} from "./features";
import { branchIn, hasAreas, useAreas, useAreaTree } from "./feature-areas";
import { withoutFeature } from "./feature-links";
import "./timeline.css";

/** The Timeline: the picked repositories' features and decisions from the
 *  local decision log (`api/timeline`), drawn by the review viewer's
 *  `TimelinePage` as the hosted Timeline is. Its address holds the
 *  repositories (`repo=`, repeated; none is all of them), tab, filters and
 *  what is open, so a reload shows the same. */

export type Coverage = {
  extracted: number;
  pending: number;
  skipped: number;
  skipped_by_reason: Record<string, number>;
};

const PAGE_DETAIL = "What was decided and built, from your agent sessions";
/** Rows a list reads at a time, and the most one request reads. */
const PAGE = 50;
const MAX_PAGE = 500;

/** The app page of a pull request, by its repository. */
export function pullRequestHref(repository: string, number: number): string {
  return appURL(`?repository=${encodeURIComponent(repository)}&pr=${number}`);
}

/** A decision's prompts are read from its session's transcript on this
 *  computer; once that is gone they are withheld. */
export const WITHHELD_NOTE = "The session's transcript is no longer on this computer.";

/** A decision's session opens in its detail at the turn it cites, read
 *  from its transcript on this computer whether it still runs or ended long
 *  ago (`api/timeline/sessions/<agent>:<id>/transcript`). */
const OPEN_SESSION: OpenSessionSource<LiveTranscriptAnswer> = {
  load: async (sessionId, signal) => {
    const answer = parseLiveTranscript(
      await request<unknown>(
        `api/timeline/sessions/${encodeURIComponent(sessionId)}/transcript`,
        undefined,
        "GET",
        signal,
      ),
    );
    if (!answer || (answer.available && !answer.transcript))
      throw Error("The daemon's answer was not a transcript.");
    return answer;
  },
  render: (answer, at) => {
    if (!answer.available || !answer.transcript)
      return (
        <p className="text-base text-tertiary italic">
          {answer.available ? WITHHELD_NOTE : answer.message}
        </p>
      );
    const { prompts } = answer.transcript.session;
    return (
      <>
        {/* The transcript lists the prompts it kept; a decision can cite a
            turn that is not one of them. */}
        {prompts.length === 0 || prompts.some((prompt) => prompt.ordinal === at.turn) ? null : (
          <p className="mb-2 text-base text-tertiary italic">
            Turn {formatCount(at.turn)} is not among the prompts shown for this session.
          </p>
        )}
        <TranscriptCard
          transcript={answer.transcript}
          version={answer.version}
          summary={answer.summary}
          live={answer.live}
          focusTurn={at.turn}
        />
      </>
    );
  },
};

type ServedRepository = { repository: string };

type RepositoryList = {
  available?: false;
  decisions_enabled?: boolean;
  repositories?: ServedRepository[];
  turned_off?: string[];
};

/** Whether the repository list leads to the log rather than a page saying
 *  why there is none. */
function showsLog(list: RepositoryList) {
  return (
    (list.repositories?.length ?? 0) > 0 &&
    list.available !== false &&
    list.decisions_enabled !== false
  );
}

/** The Timeline page. `revision` changes when the daemon says the decision
 *  log changed (its `timeline` event) or the event stream reconnected, and
 *  the page reads everything it shows again. */
export function TimelinePage({
  revision: logRevision,
  jobs = [],
  cloneOf = () => null,
  jobsChanged = () => {},
}: {
  revision: number;
  /** The job queue's jobs, for the repository's feature build. */
  jobs?: Job[];
  /** The available clone a repository's feature build runs in. */
  cloneOf?: (repository: string) => string | null;
  /** Reads the jobs again, once a build was started. */
  jobsChanged?: () => void;
}) {
  const url = useUrlState();
  const [list, setList] = useState<RepositoryList | null>(null);
  const [failed, setFailed] = useState(false);
  // The page's refresh reads everything again, as a change in the log does.
  // It settles once the repositories are read and, where they lead to the
  // log, the log's list too: by the refresh count each was read at.
  const reread = useReread();
  const revision = logRevision + reread.count;
  const reads = useRef({ list: -1, log: -1, withLog: false });
  const settle = () => {
    const { list, log, withLog } = reads.current;
    if (list >= 0 && (!withLog || log >= list)) reread.settled(list);
  };
  useEffect(() => {
    const abort = new AbortController();
    const count = reread.count;
    request<RepositoryList>("api/timeline/repositories", undefined, "GET", abort.signal)
      .then((body) => {
        setList(body);
        setFailed(false);
        reads.current = { ...reads.current, list: count, withLog: showsLog(body) };
        settle();
      })
      .catch(() => {
        if (abort.signal.aborted) return;
        setFailed(true);
        reads.current = { ...reads.current, list: count, withLog: false };
        settle();
      });
    return () => abort.abort();
  }, [revision]);
  const arriving = useRef<string | null>(null);
  const served = list?.repositories ?? [];
  const asked = url.search.getAll("repo").map((name) => name.toLowerCase());
  // The repositories the address names that are served; none is all.
  const selected = served
    .map((each) => each.repository)
    .filter((name) => asked.includes(name.toLowerCase()));
  const scope = selected.length > 0 ? selected : served.map((each) => each.repository);
  // A later read that failed leaves the page as it was and says so.
  const stale =
    list && failed ? (
      <div className="local-list-note">
        <RetryAlert retry={reread.again}>
          Couldn't read the Changes page again. It may be out of date.
        </RetryAlert>
      </div>
    ) : null;
  if (list && showsLog(list))
    return (
      <div className="timeline-page">
        {stale}
        <TimelineLog
          key={scope.join("\n")}
          scope={scope}
          all={selected.length === 0}
          served={served}
          revision={revision}
          jobs={jobs}
          cloneOf={cloneOf}
          jobsChanged={jobsChanged}
          refresh={reread.again}
          arriving={arriving}
          settled={() => {
            reads.current.log = Math.max(reads.current.log, reread.count);
            settle();
          }}
        />
      </div>
    );
  return (
    <div className="timeline-page">
      <PageBar
        title="Changes"
        detail={PAGE_DETAIL}
        actions={<RefreshButton refresh={reread.again} />}
      />
      {stale}
      {!list ? (
        <div className="local-page-body">
          <PageRead
            state={readState({ loaded: false, failed })}
            what="the Changes page"
            retry={reread.again}
          />
        </div>
      ) : list.available === false ? (
        <div className="local-page-body">
          <Empty title="Changes are not available">
            baum could not open its decision store on this computer, so there is nothing to show.
            Diagnostics in Settings may say why.
          </Empty>
        </div>
      ) : list.decisions_enabled === false ? (
        <div className="local-page-body">
          <Empty title="Decision capture is off">
            baum's decisions switch is off, so it reads no agent sessions and shows no changes.
          </Empty>
        </div>
      ) : (
        <div className="local-page-body">
          <Empty title="No repositories with decisions">
            {list.turned_off && list.turned_off.length > 0
              ? `Decisions are turned off for ${list.turned_off.join(", ")}. `
              : null}
            This page shows the decisions baum reads from agent sessions in your picked repositories
            with decisions on. Pick one in Repositories to start.
          </Empty>
        </div>
      )}
    </div>
  );
}

type Pages<T> = {
  /** The revision of the latest read from the first page that ended. */
  readAt: number;
  rows: T[];
  cursor: string | null;
  /** The read of the first page for the current query and revision. */
  status: "loading" | "idle" | "failed";
  /** The read of the next page, by button. */
  more: "loading" | "idle" | "failed";
  /** The first page has been read for the current query. */
  loaded: boolean;
  coverage: Coverage | null;
  loadMore: () => void;
};

/** A paged list of `path` under `query`, read again when either or the
 *  revision changes; older rows load by button. */
export function usePages<T>(
  path: string,
  query: string,
  key: "features" | "decisions",
  revision: number,
  active: boolean,
  page = PAGE,
): Pages<T> {
  type State = {
    query: string;
    revision: number;
    readAt: number;
    rows: T[];
    cursor: string | null;
    more: "loading" | "idle" | "failed";
    /** The query and revision, as `query@revision`, a failed read was for. */
    failedFor: string;
    loaded: boolean;
    coverage: Coverage | null;
  };
  const [state, setState] = useState<State>({
    query,
    revision,
    readAt: -1,
    rows: [],
    cursor: null,
    more: "idle",
    failedFor: "",
    loaded: false,
    coverage: null,
  });
  const latest = useRef(state);
  latest.current = state;
  // The load of more rows on its way: a read from the first page drops it.
  const more = useRef<AbortController | null>(null);
  useEffect(() => {
    // Only the tab shown reads its list.
    if (!active) return;
    const base = latest.current;
    // Read again for a change in the log, the list keeps as many rows as
    // it had loaded. Back to a query already read at this revision, its
    // rows stand, and a load of more rows still on its way goes on.
    const again = base.query === query && base.loaded;
    if (again && base.revision === revision) return;
    const abort = new AbortController();
    more.current?.abort();
    const want = again ? Math.max(page, base.rows.length) : page;
    setState((current) => ({ ...current, more: "idle", failedFor: "" }));
    const read = async () => {
      // As many pages as it takes, each at most MAX_PAGE rows.
      let rows: T[] = [];
      let cursor: string | null = null;
      let coverage: Coverage | null = null;
      do {
        const limit = Math.min(MAX_PAGE, want - rows.length);
        const params = new URLSearchParams(query);
        if (limit !== PAGE) params.set("limit", String(limit));
        if (cursor) params.set("cursor", cursor);
        const body = await request<Record<string, unknown>>(
          withQuery(path, params),
          undefined,
          "GET",
          abort.signal,
        );
        rows = [...rows, ...((body[key] as T[]) ?? [])];
        cursor = (body.next_cursor as string | null) ?? null;
        coverage = (body.coverage as Coverage | undefined) ?? null;
      } while (cursor && rows.length < want);
      if (abort.signal.aborted) return;
      more.current?.abort();
      setState({
        query,
        revision,
        readAt: revision,
        rows,
        cursor,
        more: "idle",
        failedFor: "",
        loaded: true,
        coverage,
      });
    };
    read().catch(() => {
      if (abort.signal.aborted) return;
      setState((current) => ({ ...current, readAt: revision, failedFor: `${query}@${revision}` }));
    });
    return () => abort.abort();
  }, [path, query, key, revision, active, page]);
  const loadMore = useCallback(() => {
    const base = latest.current;
    // Not while the first page reads: its rows replace these. After a
    // failed read, from the rows the list still has.
    if (!base.cursor || base.more === "loading" || reading(base, query, revision)) return;
    const abort = new AbortController();
    more.current = abort;
    setState({ ...base, more: "loading" });
    const params = new URLSearchParams(query);
    if (page !== PAGE) params.set("limit", String(page));
    params.set("cursor", base.cursor);
    request<Record<string, unknown>>(withQuery(path, params), undefined, "GET", abort.signal)
      .then((body) =>
        setState((current) => ({
          ...current,
          rows: [...current.rows, ...((body[key] as T[]) ?? [])],
          cursor: (body.next_cursor as string | null) ?? null,
          more: "idle",
        })),
      )
      .catch(() => {
        if (!abort.signal.aborted) setState((current) => ({ ...current, more: "failed" }));
      });
  }, [path, query, key, revision, page]);
  const loaded = state.loaded && state.query === query;
  const status = reading(state, query, revision)
    ? "loading"
    : state.failedFor === `${query}@${revision}`
      ? "failed"
      : "idle";
  return { ...state, status, loaded, loadMore };
}

/** The first page for `query` at `revision` is still to be read: not read
 *  at it, and no read at it failed. */
function reading(
  state: { query: string; revision: number; loaded: boolean; failedFor: string },
  query: string,
  revision: number,
): boolean {
  if (state.failedFor === `${query}@${revision}`) return false;
  return !(state.loaded && state.query === query && state.revision === revision);
}

function withQuery(path: string, params: URLSearchParams): string {
  const query = params.toString();
  return query ? `${path}?${query}` : path;
}

const readDecision = async (id: string, signal: AbortSignal): Promise<DetailState> => {
  try {
    const detail = await request<DecisionDetail>(
      `api/timeline/decisions/${encodeURIComponent(id)}`,
      undefined,
      "GET",
      signal,
    );
    return { status: "ready", detail };
  } catch (e) {
    if ((e as { status?: number }).status === 404) return { status: "missing" };
    throw e;
  }
};

const readFeature = async (id: string, signal: AbortSignal): Promise<FeatureState> => {
  try {
    const body = await request<(FeatureDetail & { rebuilt?: boolean }) | { archived: true }>(
      `api/timeline/features/${encodeURIComponent(id)}`,
      undefined,
      "GET",
      signal,
    );
    if ("archived" in body) return { status: "archived" };
    // A feature merged into another answers with the one it was merged into,
    // and one of before a rebuild with the rebuilt one.
    if (body.feature.id !== id)
      return { status: "moved", id: body.feature.id, ...(body.rebuilt ? { rebuilt: true } : {}) };
    return { status: "ready", detail: body };
  } catch (e) {
    if ((e as { status?: number }).status === 404) return { status: "missing" };
    throw e;
  }
};

function TimelineLog({
  scope,
  all,
  served,
  revision: logRevision,
  jobs,
  cloneOf,
  jobsChanged,
  refresh,
  arriving,
  settled,
}: {
  /** The repositories shown. */
  scope: string[];
  /** The address names none: every served repository is shown. */
  all: boolean;
  served: ServedRepository[];
  revision: number;
  jobs: Job[];
  cloneOf: (repository: string) => string | null;
  jobsChanged: () => void;
  /** Reads the Timeline again, from the bar's refresh, until `settled`. */
  refresh: () => Promise<void>;
  /** The area the directory opens at, kept here as other repositories shown
   *  make the log anew. */
  arriving: RefObject<string | null>;
  settled: () => void;
}) {
  // A view of one repository has its feature build: its job and its
  // building version. Every repository shown with a clone can be built, and
  // a build that finishes changes the features, so the lists are read again.
  const single = scope.length === 1 ? (scope[0] ?? null) : null;
  const several = single === null;
  const clone = single ? cloneOf(single) : null;
  const buildJob = single ? buildJobOf(jobs, single) : undefined;
  const targets = scope.flatMap((repository) => {
    const each = cloneOf(repository);
    return each ? [{ repository, clone: each }] : [];
  });
  const running = scope.filter((repository) => isActiveJob(buildJobOf(jobs, repository)));
  const buildActive = running.length > 0;
  const [buildFinished, setBuildFinished] = useState(0);
  const wasRunning = useRef(running);
  useEffect(() => {
    if (wasRunning.current.some((repository) => !running.includes(repository)))
      setBuildFinished((n) => n + 1);
    wasRunning.current = running;
  }, [running.join("\n")]);
  const revision = logRevision + buildFinished;
  const buildState = useBuildState(
    single,
    `${revision}:${buildJob?.id ?? ""}:${buildJob?.state ?? ""}:${buildJob?.calls ?? 0}`,
  );
  const { building, hasFeatures } = buildState;
  const build = useFeatureBuildStart(targets, jobsChanged);
  const url = useUrlState();
  const search = url.search;
  const tab: LogTab = search.get("tab") === "all" ? "all" : "features";
  // The filters live in the address in the shared decision log's form.
  const filters = parseDecisionFilters(search);

  const scopeKey = scopeQuery(scope, all);
  const scoped = (query: URLSearchParams) => {
    const params = new URLSearchParams(scopeKey);
    for (const [key, value] of query) params.append(key, value);
    return params.toString();
  };
  // Key decisions only, unless the address asks for all of them.
  const everyDecision = search.get("importance") === "all";
  const decisionParams = decisionQuery(filters);
  if (!everyDecision) decisionParams.set("importance", "key");
  const decisions = usePages<DecisionSummary>(
    "api/timeline/decisions",
    scoped(decisionParams),
    "decisions",
    revision,
    tab === "all",
  );
  // Areas of any repository shown make the directory a tree, read by area in place
  // of the list; both wait for them, as they decide the default view.
  const branchOf = (repository: string) => branchIn(search, repository);
  const areas = useAreas(scope, revision, branchOf);
  const tree = areas.views.some(hasAreas);
  const treeShown = tree && directoryOf(search, tree).layout === "areas";
  const directory = directoryQuery(scopeKey, search, tree);
  const list = usePages<FeatureSummary>(
    "api/timeline/features",
    directory,
    "features",
    revision,
    tab === "features" && areas.read && !treeShown,
    FEATURE_PAGE,
  );
  const areaTree = useAreaTree(
    scope,
    directory,
    revision,
    tab === "features" && treeShown,
    areas.edits,
    branchOf,
  );
  const features = treeShown ? areaTree : list;
  // The open tab's list has been read at the revision shown: a refresh,
  // which changes the revision, has its answer. Read from what the list
  // holds, so a read the list skips does not leave the refresh waiting.
  const open = tab === "all" ? decisions : features;
  const read = open.status !== "loading" && open.readAt === revision;
  useEffect(() => {
    if (read) settled();
  }, [read, revision]);
  // The keys move through the open tab's features or decisions and open
  // them, as through any list.
  const rows = useRowFocus<HTMLDivElement>(
    `timeline:${tab}`,
    (tab === "features" ? [] : decisions.rows).map((row) => row.id),
  );
  // Whether the keys moved the focus, which an open feature's panel follows;
  // a row the list comes back on leaves the panel as the address has it.
  const moved = useRef(false);
  useShortcuts((event) => {
    // The Features tab's directory has its own keys.
    if (tab !== "all") return;
    moved.current = listStep(event.key) !== null;
    if (listKeys(event, rows)) return;
    if (event.key === "/") {
      event.preventDefault();
      rows.list.current?.querySelector<HTMLInputElement>(".timeline-search input")?.focus();
    }
  });
  // A feature open in the panel beside the list follows the keys: the row
  // they move to opens there in its place. A row that opens in place waits
  // for Enter.
  useEffect(() => {
    if (!moved.current) return;
    moved.current = false;
    const link = rows.focused ? rows.rowLink(rows.focused) : null;
    const panel = document.getElementById(link?.getAttribute("aria-controls") ?? "");
    const beside = !!panel && !link?.closest("[data-row-id]")?.contains(panel);
    if (beside && link?.getAttribute("aria-expanded") !== "true") link?.click();
  }, [rows.focused]);
  // The people the person filter offers: those with decisions on All
  // decisions, those among the features' people on Features.
  const readPeople = useCallback(
    async (on: LogTab, signal: AbortSignal) => {
      const path = on === "features" ? "api/timeline/features/people" : "api/timeline/people";
      const body = await request<{ people?: AuthorCount[] }>(
        withQuery(path, new URLSearchParams(scopeKey)),
        undefined,
        "GET",
        signal,
      );
      return body.people ?? [];
    },
    [scopeKey],
  );
  // Stable while the repositories are, so a suggestion under way is not
  // restarted by every render.
  const files = useCallback(
    async (prefix: string, signal?: AbortSignal) => {
      const params = new URLSearchParams(scopeKey);
      if (prefix) params.set("prefix", prefix);
      const body = await request<{ files?: DecisionFile[] }>(
        withQuery("api/timeline/files", params),
        undefined,
        "GET",
        signal,
      );
      return body.files ?? [];
    },
    [scopeKey],
  );
  // The filter is written as the Inbox's is (`timeline-filter.ts`), over the
  // filters the address holds. The people and files it offers are the open
  // tab's and repositories'.
  const onFeatures = tab === "features";
  const [people, setPeople] = useState<AuthorCount[]>([]);
  useEffect(() => {
    const abort = new AbortController();
    readPeople(tab, abort.signal).then(setPeople, () => {});
    return () => abort.abort();
  }, [tab, readPeople, revision]);
  // The user, whom the features' left column lists by default: the decisions
  // on this computer are all theirs, so they alone are among their people.
  const [self, setSelf] = useState("");
  useEffect(() => {
    if (!onFeatures) return;
    const abort = new AbortController();
    readPeople("all", abort.signal).then(
      (read) => setSelf((known) => read[0]?.email ?? known),
      () => {},
    );
    return () => abort.abort();
  }, [onFeatures, readPeople]);
  // The files and folders under what is typed, as `file=oss/app/` lists the
  // folder's; a search in the menu reads paths only once it looks like one.
  const [filePrefix, setFilePrefix] = useState("");
  const [topFiles, setTopFiles] = useState<DecisionFile[]>([]);
  useEffect(() => {
    const abort = new AbortController();
    files(filePrefix, abort.signal).then(setTopFiles, () => {});
    return () => abort.abort();
  }, [filePrefix, files, revision]);
  const typed = useCallback((key: string | null, partial: string) => {
    if (key === "file" || (key === null && (partial === "" || /[/.]/.test(partial))))
      setFilePrefix(partial);
  }, []);
  const repositoryNames = served.map((each) => each.repository).join("\n");
  const servedNames = useMemo(
    () => (repositoryNames ? repositoryNames.split("\n") : []),
    [repositoryNames],
  );
  const filterFields = useMemo(
    () =>
      timelineFields({
        features: onFeatures,
        repositories: servedNames,
        people,
        files: topFiles,
      }),
    [onFeatures, servedNames, people, topFiles],
  );
  const pageFilter = useMemo(
    () => ({ ...timelineFilter(filterFields), typed }),
    [filterFields, typed],
  );
  const query = timelineQuery(search, onFeatures, servedNames);
  // What was typed stays as typed while it asks for what the address holds;
  // a change from elsewhere (Clear, Back) shows the address's own.
  const [sent, setSent] = useState("");
  const shown =
    sent &&
    !pageFilter.problem(sent) &&
    timelineQuery(
      withTimelineQuery(search, sent, filterFields, onFeatures),
      onFeatures,
      servedNames,
    ) === query
      ? sent
      : query;
  const setQuery = (next: string) => {
    setSent(next);
    url.update((current) => withTimelineQuery(current, next, filterFields, onFeatures));
  };
  const coverage = decisions.coverage;
  // Over several repositories the menu is always there; one repository needs
  // features at all, not whether the filters leave any, since its empty
  // state offers the first build.
  const showMore = several || hasFeatures;
  const rebuildBlocked = buildActive
    ? several
      ? `A build of changes is running for ${running.join(", ")}. Rebuild when it finishes.`
      : "A build of changes is running. Rebuild when it finishes."
    : targets.length === 0
      ? several
        ? "None of these repositories has a local clone"
        : NO_CLONE
      : "";
  const rebuildNote =
    several && targets.length > 0 && targets.length < scope.length
      ? `For ${targets.length} of ${scope.length} repositories; the others need a local clone`
      : "";
  const { total, counts, counted, holding } = useFeatureTotal(
    scopeKey,
    revision,
    tab === "features",
  );
  // Over several repositories, those without features are not counted, and
  // the features' rows name their repository only while several hold some.
  const holder = several && holding?.length === 1 ? holding[0]! : null;
  const labelled = several && holding?.length !== 1;
  // The Inbox's filter menu, over the open tab's fields.
  const filter = (
    <FilterButton
      query={shown}
      onChange={setQuery}
      entries={[]}
      page={pageFilter}
      slashOpens={false}
      footer={
        <FilterBar key={tab} query={shown} onChange={setQuery} entries={[]} page={pageFilter} />
      }
    />
  );
  const noFeatures = several
    ? "Changes appear here as baum groups these repositories' pull requests and agent sessions into them, from now on. Build them from history in the menu beside Refresh, or open one repository. The decisions read so far are under Key decisions."
    : "Changes appear here as baum groups this repository's pull requests and agent sessions into them, from now on. Build them from its history to explore recent pull requests and choose how far back to go. The decisions read so far are under Key decisions.";
  return (
    <div className="timeline-log">
      {/* The page's name, the repositories and how many features they have,
          the build's state and the tabs stay at the top. */}
      <PageBar
        title="Changes"
        detail={[
          single ??
            holder ??
            `${formatCount(holding && holding.length > 0 ? holding.length : scope.length)} repositories`,
          total === null ? "" : `${formatCount(total)} ${total === 1 ? "change" : "changes"}`,
        ]
          .filter(Boolean)
          .join(" · ")}
        actions={
          <>
            {showMore ? (
              <MoreMenu
                starting={build.starting}
                blocked={rebuildBlocked}
                note={rebuildNote}
                onRebuild={() => void build.start()}
              />
            ) : null}
            <RefreshButton refresh={refresh} />
          </>
        }
      />
      {build.error ? (
        <Alert className="mx-5 mt-3">Couldn't start the build of changes: {build.error}</Alert>
      ) : null}
      <FeaturesTabs
        tab={tab}
        total={total}
        onChange={(next) => url.update((current) => withLogTab(withoutFeature(current), next))}
      />
      {/* Below the tabs, so they stay put between the two. */}
      {tab === "features" && single ? (
        <div className="timeline-build">
          <BuildStatus
            job={buildJob}
            state={buildState}
            clone={clone}
            onBuild={() => void build.start()}
            onNewBuild={() => void build.startNew()}
            starting={build.starting}
          />
        </div>
      ) : null}
      {tab === "all" && coverage && coverage.extracted + coverage.skipped + coverage.pending > 0 ? (
        <div className="timeline-build">
          <CoverageLine coverage={coverage} />
        </div>
      ) : null}
      {tab === "all" && decisions.loaded && decisions.status === "failed" ? (
        <div className="timeline-build">
          <RetryAlert retry={refresh}>
            Couldn't read the decisions again. The list may be out of date.
          </RetryAlert>
        </div>
      ) : null}
      {tab === "features" ? (
        <div className="timeline-panel">
          <FeaturesDirectory
            scope={scopeKey}
            repositories={scope}
            counts={counts}
            counted={counted}
            arriving={arriving}
            revision={revision}
            reads={{ feature: readFeature, decision: readDecision }}
            openSession={OPEN_SESSION}
            withheldNote={WITHHELD_NOTE}
            pullRequestHref={pullRequestHref}
            repository={single ?? holder ?? ""}
            repositoryLabel={labelled ? (name) => name : undefined}
            list={features}
            people={people}
            self={self}
            filter={filter}
            retry={refresh}
            areas={areas}
            areaTree={areaTree}
            noFeatures={
              <>
                {noFeatures}
                <span className="mt-3 flex flex-wrap justify-center gap-2">
                  {single && !buildActive && !building ? (
                    <Button
                      size="tiny"
                      disabled={!clone || build.starting}
                      title={clone ? undefined : NO_CLONE}
                      onClick={() => void build.start()}
                    >
                      {build.starting ? "Starting…" : "Build changes from history"}
                    </Button>
                  ) : null}
                  <Button
                    variant="secondary"
                    size="tiny"
                    onClick={() => url.update((current) => withLogTab(current, "all"))}
                  >
                    Show key decisions
                  </Button>
                </span>
              </>
            }
          />
        </div>
      ) : (
        <div ref={rows.list} className="timeline-panel">
          <SharedTimelinePage
            withFeatures={false}
            focusedRow={rows.focused}
            markKey={everyDecision}
            features={NO_FEATURES}
            decisions={timelineList(decisions)}
            readDecision={readDecision}
            readFeature={readFeature}
            revision={revision}
            files={files}
            openSession={OPEN_SESSION}
            pullRequestHref={pullRequestHref}
            repository={single ?? ""}
            repositoryLabel={several ? (name) => name : undefined}
            withheldNote={WITHHELD_NOTE}
            // The Inbox's filter in place of the hosted Timeline's controls.
            filterBar={() => (
              <div className="local-filter-bar timeline-filters">
                <div className="timeline-search">
                  <KeywordSearch
                    label="Search decisions"
                    value={filters.q}
                    onChange={(q) => url.update((current) => withDecisionFilters(current, { q }))}
                  />
                  <kbd aria-hidden="true" className="key-hint">
                    /
                  </kbd>
                </div>
                {filter}
                <SegmentedControl
                  label="Decisions shown"
                  className="ml-auto"
                  value={everyDecision ? "all" : "key"}
                  onChange={(next) =>
                    url.update((current) => {
                      if (next === "all") current.set("importance", "all");
                      else current.delete("importance");
                      return current;
                    })
                  }
                  items={[
                    { value: "key", label: "Key" },
                    { value: "all", label: "All" },
                  ]}
                />
              </div>
            )}
            tabsClassName="timeline-tabs"
            bodyClassName="local-page-body timeline-body"
            loading={(label) => <LoadingStatus block>{label}</LoadingStatus>}
            noFeatures={() => null}
            noDecisions={
              <>
                {everyDecision ? "Decisions" : "Key decisions"} appear here as baum reads the agent
                sessions in {several ? "these repositories" : "this repository"}.
                {everyDecision ? "" : " All lists the others too."}
              </>
            }
          />
        </div>
      )}
    </div>
  );
}

/** The decision log's features list, which the Features tab's directory
 *  reads for itself. */
const NO_FEATURES: TimelineList<FeatureSummary> = {
  rows: [],
  first: "ready",
  cursor: null,
  status: "idle",
  loadMore: () => {},
};

/** A list as the shared page draws it: loading until its first read for
 *  the query, then stale while it is read again. */
function timelineList<T>(pages: Pages<T>): TimelineList<T> {
  return {
    rows: pages.rows,
    first: pages.loaded ? "ready" : pages.status === "failed" ? "failed" : "loading",
    cursor: pages.cursor,
    // The next page waits for a read of the first.
    status: pages.status === "loading" && pages.loaded ? "loading" : pages.more,
    loadMore: pages.loadMore,
    pending: pages.status === "loading" && pages.loaded,
  };
}

/** The filter bar's kebab menu, at its end: the quieter actions, such as
 *  rebuilding the changes from history. `blocked` says why it cannot start;
 *  `note` qualifies what it starts. */
function MoreMenu({
  starting,
  blocked,
  note,
  onRebuild,
}: {
  starting: boolean;
  blocked: string;
  note: string;
  onRebuild: () => void;
}) {
  const { detailsProps, close, open } = useDisclosure();
  const menu = useRef<HTMLDivElement>(null);
  useTopLayer(menu, open);
  return (
    <details {...detailsProps} className="group relative ml-auto">
      <summary
        aria-label="More"
        className={cn(
          "flex cursor-pointer list-none items-center rounded-sm p-1.5 text-secondary group-open:bg-surface-hover hover:bg-surface-hover [&::-webkit-details-marker]:hidden",
          FOCUS_RING,
        )}
      >
        <svg aria-hidden width="16" height="16" viewBox="0 0 16 16" fill="currentColor">
          <circle cx="8" cy="3" r="1.5" />
          <circle cx="8" cy="8" r="1.5" />
          <circle cx="8" cy="13" r="1.5" />
        </svg>
      </summary>
      <div
        ref={menu}
        className="absolute right-0 mt-1 flex w-60 flex-col rounded-md border border-default bg-surface-card p-1 shadow-overlay"
      >
        <button
          type="button"
          disabled={starting || blocked !== ""}
          title={blocked || undefined}
          className="flex flex-col rounded-sm px-2 py-1.5 text-left text-base text-primary hover:bg-surface-hover disabled:opacity-50"
          onClick={() => {
            close();
            onRebuild();
          }}
        >
          {starting ? "Starting…" : "Rebuild changes from history"}
          {blocked || note ? (
            <span className="text-xs text-tertiary">{blocked || note}</span>
          ) : null}
        </button>
      </div>
    </details>
  );
}

/** The repositories a list reads: none named when it is all of them. */
function scopeQuery(scope: string[], all: boolean): string {
  const params = new URLSearchParams();
  if (!all) for (const name of scope) params.append("repository", name);
  return params.toString();
}

/** What capture made of the repository's sessions, above its decisions. */
function CoverageLine({ coverage }: { coverage: Coverage }) {
  const parts = [`${formatCount(coverage.extracted)} sessions read`];
  if (coverage.skipped > 0) {
    const reasons = Object.entries(coverage.skipped_by_reason)
      .map(([reason, n]) => `${humanize(reason)}: ${formatCount(n)}`)
      .join(", ");
    parts.push(`${formatCount(coverage.skipped)} skipped (${reasons})`);
  }
  if (coverage.pending > 0) parts.push(`${formatCount(coverage.pending)} being read`);
  return <p className="text-xs text-tertiary">{parts.join(" · ")}</p>;
}
