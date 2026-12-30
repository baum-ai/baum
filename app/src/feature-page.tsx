import { harnessName } from "@baum/viewer/agent-names";
import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import {
  CategoryTag,
  CitedPrompts,
  type DetailState,
  DecisionDetailBody,
  DetailNotReady,
  FileChips,
  KeyBadge,
  OpenSession,
  type OpenSessionSource,
  PersonName,
  UnknownPerson,
} from "@baum/viewer/components/decision-log";
import {
  type DecisionOpening,
  FeatureDrillDown,
  type FeatureState,
  FeatureTitle,
  People,
  TIMELINE_ROW,
  TimelineDate,
  TimelineRail,
} from "@baum/viewer/components/feature-log";
import {
  formatBucket,
  formatCount,
  formatDate,
  formatShare,
  formatTime,
} from "@baum/viewer/components/format";
import { ChevronDownIcon, ChevronLeftIcon, ChevronRightIcon } from "@baum/viewer/components/icons";
import { InlineMarkdown, Markdown } from "@baum/viewer/components/markdown";
import { DecisionByBadge } from "@baum/viewer/components/review-parts";
import { SectionLabel } from "@baum/viewer/components/section-label";
import { useDetails } from "@baum/viewer/components/use-details";
import { Alert, Badge, Button, Card, SegmentedControl } from "@baum/viewer/components/ui";
import { ListRow } from "@baum/viewer/components/list-row";
import { LIST_ROW } from "@baum/viewer/components/primitive-classes";
import { tabIds, tabPanelProps } from "@baum/viewer/components/tabs";
import {
  activitySpan,
  CATEGORIES,
  type DecisionCategory,
  type DecisionSummary,
  type FeatureDetail,
  type FeatureFootprint,
  type FeatureIssue,
  featureCounts,
  featureStatusLabel,
  featureStatusTone,
  localDayKey,
  personLabel,
  type RelatedFeature,
  whoPresentation,
} from "@baum/viewer/decision-log";
import { ViewerLink, useUrlState } from "@baum/viewer/navigation";
import { MenuButton, type MenuItem, useContextMenu } from "./context-menu";
import { type AreasView, type FeatureHome, hasAreas, useAreas } from "./feature-areas";
import {
  FeatureAreaDialog,
  type FeatureEdited,
  FeatureEditDialog,
  type FeatureEditField,
  setFeatureArea,
} from "./feature-edit";
import {
  FEATURE_TAB,
  featureHref,
  featureName,
  featureSearch,
  openFeature,
  whoOf,
} from "./feature-links";
import { LinearIcon } from "./linked-issues";
import { LoadingStatus } from "./nine-dots";
import { moveFocus, onBody, useShortcuts } from "./shortcuts";
import "./feature-page.css";

/** A feature's own page, opened from the Features directory (`feature=`) in
 *  its place: its header, then its tabs, the one shown kept in the address.
 *  The directory stays underneath, so going back finds it as it was. */

/** The page's tabs; the first is the default, left out of the address. */
const TABS = [
  { value: "overview", label: "Overview" },
  { value: "decisions", label: "Decisions" },
  { value: "pulls", label: "Pull requests" },
  { value: "code", label: "Code" },
  { value: "history", label: "History" },
] as const;
type Tab = (typeof TABS)[number]["value"];
const TABLIST = "feature";
/** How many key decisions the Overview shows, the latest. */
const LATEST = 5;

/** Reading a feature and its decisions. */
export type FeatureReads = {
  feature: (id: string, signal: AbortSignal) => Promise<FeatureState>;
  decision: (id: string, signal: AbortSignal) => Promise<DetailState>;
};

/** Every decision of a feature once, from its pull requests and sessions. */
function decisionsOf(detail: Pick<FeatureDetail, "pull_requests" | "sessions">) {
  const seen = new Map<string, DecisionSummary>();
  for (const group of [...detail.pull_requests, ...detail.sessions])
    for (const decision of group.decisions)
      if (!seen.has(decision.id)) seen.set(decision.id, decision);
  return [...seen.values()];
}

const oldestFirst = (a: { at: string }, b: { at: string }) => a.at.localeCompare(b.at);
const oldestDecided = (a: DecisionSummary, b: DecisionSummary) =>
  a.decided_at.localeCompare(b.decided_at);

/** Its key decisions, newest first, superseded ones left out. */
export function keyDecisions(detail: Pick<FeatureDetail, "pull_requests" | "sessions">) {
  return decisionsOf(detail)
    .filter((each) => each.key && !each.superseded)
    .sort((a, b) => oldestDecided(b, a));
}

/** The tab the address shows. An open decision shows in the tab asked for
 *  when that one lists it, else in the first that does; one in no list of its
 *  own (superseded, or not this feature's) shows under Pull requests. */
export function featureTabOf(
  search: URLSearchParams,
  detail: Pick<FeatureDetail, "pull_requests" | "sessions">,
): Tab {
  const asked = TABS.find((each) => each.value === search.get(FEATURE_TAB))?.value;
  const open = search.get("open");
  if (!open) return asked ?? "overview";
  const decision = decisionsOf(detail).find((each) => each.id === open);
  if (!decision || decision.superseded || asked === "pulls") return "pulls";
  const latest = keyDecisions(detail).slice(0, LATEST);
  return asked !== "decisions" && latest.includes(decision) ? "overview" : "decisions";
}

/** The key decisions the Overview lists: the latest, and the open one, which
 *  a refresh can push out of them while it is being read. */
export const overviewDecisions = (keys: DecisionSummary[], open: string | null) =>
  keys.filter((each, index) => index < LATEST || each.id === open);

/** Whether a tab still lists the open decision it showed. */
function stillLists(tab: Tab, detail: Parameters<typeof keyDecisions>[0], open: string) {
  if (tab === "overview") return keyDecisions(detail).some((each) => each.id === open);
  if (tab === "decisions")
    return decisionsOf(detail).some((each) => each.id === open && !each.superseded);
  return true;
}

/** Its other decisions, superseded ones left out, by category in the
 *  categories' order, newest first in each. */
export function otherDecisions(
  detail: Pick<FeatureDetail, "pull_requests" | "sessions">,
): { category: DecisionCategory; decisions: DecisionSummary[] }[] {
  const others = decisionsOf(detail).filter((each) => !each.key && !each.superseded);
  return CATEGORIES.map((category) => ({
    category,
    decisions: others
      .filter((each) => each.category === category)
      .sort((a, b) => b.decided_at.localeCompare(a.decided_at)),
  })).filter((group) => group.decisions.length > 0);
}

export type HistoryEntry =
  | { kind: "opened" | "merged"; at: string; number: number; title: string }
  | {
      kind: "session";
      at: string;
      id: string;
      person: DecisionSummary["person"];
      vendor: string;
      branch: string;
    }
  | { kind: "decision"; at: string; decision: DecisionSummary };

/** The feature's work by date, oldest first: its pull requests opening and
 *  merging, its sessions (those without a pull request and those behind its
 *  pull requests' decisions), and its key decisions; the other decisions
 *  stay folded under their count. A session is placed when it started, else
 *  at its first decision, else when it ended; what carries no date is left
 *  out. */
export function historyOf(
  detail: Pick<FeatureDetail, "pull_requests" | "sessions">,
): HistoryEntry[] {
  const entries: HistoryEntry[] = [];
  for (const pull of detail.pull_requests) {
    if (pull.opened_at)
      entries.push({ kind: "opened", at: pull.opened_at, number: pull.number, title: pull.title });
    if (pull.merged_at)
      entries.push({ kind: "merged", at: pull.merged_at, number: pull.number, title: pull.title });
  }
  for (const session of detail.sessions) {
    const at =
      session.started_at ??
      session.decisions.map((each) => each.decided_at).sort()[0] ??
      session.ended_at;
    if (at)
      entries.push({
        kind: "session",
        at,
        id: session.id,
        person: session.person,
        vendor: session.vendor,
        branch: session.branch,
      });
  }
  // The sessions behind the pull requests' decisions, at their first.
  const listed = new Set(detail.sessions.map((session) => session.id));
  const pulled = decisionsOf({ pull_requests: detail.pull_requests, sessions: [] });
  for (const decision of pulled.sort(oldestDecided)) {
    if (listed.has(decision.session_id)) continue;
    listed.add(decision.session_id);
    entries.push({
      kind: "session",
      at: decision.decided_at,
      id: decision.session_id,
      person: decision.person,
      vendor: decision.vendor,
      branch: "",
    });
  }
  for (const decision of keyDecisions(detail))
    entries.push({ kind: "decision", at: decision.decided_at, decision });
  return entries.sort(oldestFirst);
}

export function FeaturePage<S>({
  id,
  revision,
  reads,
  openSession,
  withheldNote,
  pullRequestHref,
  repositoryLabel,
  backLabel,
  back,
  onFile,
  onEdited,
  onDeleted,
  areasIn,
  breadcrumb,
}: {
  id: string;
  revision: number;
  reads: FeatureReads;
  openSession: OpenSessionSource<S>;
  withheldNote: ReactNode;
  pullRequestHref: (number: number, repository?: string) => string;
  /** How the header names the feature's repository, over several. */
  repositoryLabel?: (fullName: string) => string;
  /** Where Back goes: the directory's view. */
  backLabel: string;
  back: { href: string; go: () => void };
  onFile: (file: string) => void;
  /** After a rename, a new description or another area: the directory reads
   *  again. */
  onEdited?: () => void;
  /** After the feature, named so, went with the area set for it; another
   *  page may be open by then. */
  onDeleted?: (id: string, name: string) => void;
  /** The areas read of its repository, "" until its detail names it; none
   *  for one not among those shown. Left out until they are read. */
  areasIn?: (repository: string) => AreasView | undefined;
  /** The feature's areas, under the back link, once its repository has
   *  areas, given the one its detail names once read. */
  breadcrumb?: (view: AreasView, home: FeatureHome | null) => ReactNode;
}) {
  const url = useUrlState();
  const [features, loadFeature] = useDetails(reads.feature, revision);
  const [details, loadDecision] = useDetails(reads.decision, revision);
  useEffect(() => loadFeature(id), [id, loadFeature]);
  const state = features[id] as FeatureState | undefined;
  // A feature merged into another says so and names the one it went into.
  // One of before a rebuild is the rebuilt feature, whose page takes its place.
  const rebuiltAs = state?.status === "moved" && state.rebuilt ? state.id : null;
  const movedTo = state?.status === "moved" && !state.rebuilt ? state.id : null;
  useEffect(() => {
    if (movedTo) loadFeature(movedTo);
  }, [movedTo, loadFeature]);
  useEffect(() => {
    if (rebuiltAs)
      url.update(
        (current) => {
          // On the tab the address asks for.
          const tab = current.get(FEATURE_TAB);
          const next = featureSearch(rebuiltAs, current);
          if (tab) next.set(FEATURE_TAB, tab);
          return next;
        },
        { replace: true, preventScrollReset: true },
      );
  }, [rebuiltAs]);
  const detail = state?.status === "ready" ? state.detail : null;
  const keys = useMemo(() => (detail ? keyDecisions(detail) : []), [detail]);
  const others = useMemo(() => (detail ? otherDecisions(detail) : []), [detail]);
  const open = url.search.get("open");
  // While the address stays as it is, a refresh that moves the open decision
  // down the list leaves the reader on the tab they are on.
  const address = `${id} ${open ?? ""} ${url.search.get(FEATURE_TAB) ?? ""}`;
  const held = useRef<{ address: string; tab: Tab } | null>(null);
  const tab = !detail
    ? "overview"
    : open && held.current?.address === address && stillLists(held.current.tab, detail, open)
      ? held.current.tab
      : featureTabOf(url.search, detail);
  useEffect(() => {
    if (detail) held.current = { address, tab };
  }, [address, tab, detail]);
  const latest = overviewDecisions(keys, open);
  // The decisions the tab lists as rows of their own, which the keys step
  // through.
  const rows =
    tab === "overview"
      ? latest
      : tab === "decisions"
        ? [...keys, ...others.flatMap((group) => group.decisions)]
        : [];
  useEffect(() => {
    if (open) loadDecision(open);
  }, [open, loadDecision]);

  // The page takes the focus as it opens, on its title.
  const page = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const shown = !!detail || !!movedTo;
  useEffect(() => {
    if (shown) heading.current?.focus({ preventScroll: true });
  }, [shown]);

  // In a narrow window the tabs scroll sideways: the one shown is in sight.
  useEffect(() => {
    if (detail)
      document
        .getElementById(tabIds(TABLIST, tab).tab)
        ?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [tab, !!detail]);
  const rowButton = (decisionId: string) =>
    page.current?.querySelector<HTMLElement>(
      `[data-key-decision="${CSS.escape(decisionId)}"] [data-row-link]`,
    );
  // A decision the address opened comes to the middle of the page; one opened
  // here moves only when closing another took it out of sight.
  const toggled = useRef(false);
  useEffect(() => {
    if (open && detail)
      rowButton(open)?.scrollIntoView({ block: toggled.current ? "nearest" : "center" });
    toggled.current = false;
  }, [open, !!detail]);

  const write = (next: Tab, decisionId: string | null, replace: boolean) =>
    url.update(
      (current) => {
        if (next === "overview") current.delete(FEATURE_TAB);
        else current.set(FEATURE_TAB, next);
        if (decisionId) current.set("open", decisionId);
        else current.delete("open");
        return current;
      },
      { replace, preventScrollReset: true },
    );
  // The tab stays as a decision opened on it closes, whatever address opened
  // it.
  const writeOpen = (decisionId: string | null) => write(tab, decisionId, true);
  const showTab = (next: Tab) => {
    if (next !== tab) write(next, null, false);
  };

  // j and k step through the decisions the tab lists, the focus on the row's
  // button, which Enter presses; u and Escape go back, Escape from the page
  // (or nowhere in particular) and closing an open prompt or session, then
  // the open decision, first.
  const [focused, setFocused] = useState<string | null>(null);
  useShortcuts((event) => {
    if (event.key === "Escape" || event.key === "u") {
      // The open decision's own Show prompt and Open session, not the
      // disclosures inside its transcript. Escape inside one is its own;
      // elsewhere it closes the last one, then the decision, then goes back.
      // (Text fields keep their keys: useShortcuts ignores them.)
      const shown = [
        ...(page.current?.querySelectorAll<HTMLElement>(
          '[data-key-actions] > [aria-expanded="true"], [data-key-actions] > * > [aria-expanded="true"]',
        ) ?? []),
      ];
      if (event.key === "Escape") {
        const target = event.target instanceof Node ? event.target : null;
        if (!(page.current?.contains(target) || onBody(event))) return;
        const panels = shown.map((each) =>
          document.getElementById(each.getAttribute("aria-controls") ?? ""),
        );
        if (panels.some((panel) => panel?.contains(target))) return;
        event.preventDefault();
        if (shown.length) shown[shown.length - 1]!.click();
        else if (open && detail) {
          // What has the focus may go with the detail: the row takes it.
          page.current
            ?.querySelector<HTMLElement>('[data-row-link][aria-expanded="true"]')
            ?.focus({ preventScroll: true });
          writeOpen(null);
        } else back.go();
        return;
      }
      event.preventDefault();
      back.go();
      return;
    }
    const step = event.key === "j" ? 1 : event.key === "k" ? -1 : 0;
    if (!step || rows.length === 0) return;
    event.preventDefault();
    const ids = rows.map((each) => each.id);
    const button = rowButton(moveFocus(ids, focused ?? open, step)!);
    button?.focus({ preventScroll: true });
    button?.scrollIntoView({ block: "nearest" });
  });

  // Rename… and Edit description… in the title's ⋯, each a dialog. The text saved shows at
  // once, until the feature is read again with it.
  const [editing, setEditing] = useState<FeatureEditField | null>(null);
  const [edited, setEdited] = useState<FeatureEdited | null>(null);
  const read = detail?.feature;
  useEffect(() => setEdited(null), [read]);
  const feature =
    read && edited?.id === read.id
      ? { ...read, title: edited.title, description: edited.description }
      : read;
  const of = feature?.repository?.full_name;
  // Its home, once read; a log from before areas could be set names none.
  const given = edited && edited.id === read?.id && edited.area_id !== undefined ? edited : read;
  const home: FeatureHome | null =
    given?.area_id === undefined
      ? null
      : { area_id: given.area_id, area_set_by_person: !!given.area_set_by_person };
  // The areas are its own repository's, read here when that is not shown.
  const shownAreas = areasIn?.(of ?? "");
  const ownAreas = useAreas(of && areasIn && !shownAreas ? [of] : [], revision);
  const areas = shownAreas ?? ownAreas.views[0];
  const placeable = hasAreas(areas);
  const [placing, setPlacing] = useState(false);
  const [giving, setGiving] = useState(false);
  const [areaError, setAreaError] = useState("");
  const areaSaved = (answer: FeatureEdited | null) => {
    setPlacing(false);
    setAreaError("");
    if (!answer) return onDeleted?.(id, feature ? featureName(feature) : "The change");
    setEdited(answer);
    onEdited?.();
  };
  const giveBack = async () => {
    setGiving(true);
    setAreaError("");
    try {
      areaSaved(await setFeatureArea(feature!.id, ""));
    } catch (e) {
      setAreaError(e instanceof Error ? e.message : "The edit failed.");
    } finally {
      setGiving(false);
    }
  };
  const menu = useContextMenu();
  const actions = (): MenuItem[] => [
    { label: "Rename…", onSelect: () => setEditing("title") },
    { label: "Edit description…", onSelect: () => setEditing("description") },
    ...(home && placeable ? [{ label: "Set area…", onSelect: () => setPlacing(true) }] : []),
    ...(home?.area_set_by_person && placeable
      ? [
          {
            label: "Use the code’s area",
            note: "The one holding most of its code",
            disabled: giving,
            onSelect: () => void giveBack(),
          },
        ]
      : []),
  ];
  const detailOf = (decisionId: string, at?: { sessionId: string; turn: number }) => (
    <DecisionDetailBody
      state={details[decisionId] as DetailState | undefined}
      decisionId={decisionId}
      at={at}
      withSummary={!at}
      pullRequestHref={(number) => pullRequestHref(number, of)}
      openSession={openSession}
      withheldNote={withheldNote}
      onFile={onFile}
      onRetry={() => loadDecision(decisionId, true)}
    />
  );
  const opening: DecisionOpening = {
    open,
    onToggle: (decision, expanded) => writeOpen(expanded ? null : decision.id),
    renderDetail: (decision) =>
      detailOf(decision.id, { sessionId: decision.session_id, turn: decision.turn }),
    renderOpened: (decisionId) => (
      <Card size="panel" aria-label="Opened decision">
        {detailOf(decisionId)}
      </Card>
    ),
    reveals: 0,
  };
  const row = (decision: DecisionSummary, note: ReactNode) => (
    <DecisionLine
      key={decision.id}
      decision={decision}
      note={note}
      expanded={open === decision.id}
      focused={focused === decision.id}
      onFocus={() => setFocused(decision.id)}
      onToggle={() => {
        toggled.current = true;
        writeOpen(open === decision.id ? null : decision.id);
      }}
    >
      <DecisionBody
        decision={decision}
        state={details[decision.id] as DetailState | undefined}
        openSession={openSession}
        withheldNote={withheldNote}
        onFile={onFile}
        onRetry={() => loadDecision(decision.id, true)}
      />
    </DecisionLine>
  );
  const keySection = (list: DecisionSummary[], after?: ReactNode) => (
    <section aria-labelledby="feature-keys">
      <SectionLabel id="feature-keys" className="mb-2">
        {list.length < keys.length ? "Latest key decisions" : "Key decisions"}
      </SectionLabel>
      {list.length === 0 ? (
        <p className="text-base text-tertiary">
          No key decisions yet: none of this change&rsquo;s decisions was found to shape it.
        </p>
      ) : (
        <ol aria-label="Key decisions" className={DECISION_LIST}>
          {list.map((each) =>
            row(
              each,
              // As wide as the longest of them, so their dots line up.
              <span className="sm:inline-block sm:w-28">
                <CategoryTag category={each.category} />
              </span>,
            ),
          )}
        </ol>
      )}
      {after}
    </section>
  );
  /** A tab's panel, its content drawn only while the tab is shown. */
  const panel = (value: Tab, content: () => ReactNode) => (
    <div {...tabPanelProps(TABLIST, value, value === tab)}>
      {value === tab ? <div className="flex flex-col gap-8">{content()}</div> : null}
    </div>
  );

  const span = feature ? activitySpan(feature.first_activity_at, feature.last_activity_at) : null;
  const target = movedTo ? (features[movedTo] as FeatureState | undefined) : undefined;
  return (
    <article
      ref={page}
      className="feature-page"
      aria-label={feature ? featureName(feature) : "Change"}
    >
      {menu.menu}
      <header className="mx-auto w-full max-w-[60rem] px-4 sm:px-6 flex flex-col gap-2 pt-5 pb-4">
        <ViewerLink
          href={back.href}
          onClick={(event: React.MouseEvent) => {
            if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
            event.preventDefault();
            back.go();
          }}
          className={cn(
            "inline-flex w-fit items-center gap-1 rounded-xs text-xs text-secondary hover:text-primary",
            FOCUS_RING,
          )}
        >
          <ChevronLeftIcon size={12} />
          Back to {backLabel}
        </ViewerLink>
        {areas && placeable ? breadcrumb?.(areas, home) : null}
        {movedTo ? (
          <h1
            ref={heading}
            tabIndex={-1}
            className="text-2xl font-medium break-words text-primary outline-none"
          >
            Merged into another change
          </h1>
        ) : feature ? (
          <>
            {/* Its ⋯ also opens on a right click and ⌘., as a row's does. */}
            <div
              className="feature-page-title flex items-start gap-2"
              onContextMenu={(event) => menu.open(event, actions(), featureName(feature))}
            >
              <h1
                ref={heading}
                tabIndex={-1}
                className="min-w-0 text-2xl font-medium break-words text-primary outline-none"
              >
                <FeatureTitle feature={feature} noun="change" />
              </h1>
              <MenuButton label={featureName(feature)} items={actions} menu={menu} />
            </div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-tertiary">
              <Badge size="compact" tone={featureStatusTone(feature.status)}>
                {featureStatusLabel(feature.status)}
              </Badge>
              {feature.people.length > 0 ? (
                <span className="inline-flex items-center gap-1.5">
                  <People people={feature.people} />
                  <span className="text-secondary">
                    {feature.people.map(personLabel).join(", ")}
                  </span>
                </span>
              ) : null}
              {span ? <span>{span}</span> : null}
              {of ? <span>{repositoryLabel?.(of) ?? of}</span> : null}
              <span>{featureCounts(feature)}</span>
            </div>
            {giving ? <LoadingStatus>Moving it to its code’s area…</LoadingStatus> : null}
            {areaError ? <Alert>{areaError}</Alert> : null}
            {placing && home ? (
              <FeatureAreaDialog
                id={feature.id}
                home={home}
                areas={areas?.areas ?? []}
                close={() => setPlacing(false)}
                saved={areaSaved}
              />
            ) : null}
            {editing ? (
              <FeatureEditDialog
                id={feature.id}
                field={editing}
                value={(editing === "title" ? feature.title : feature.description) ?? ""}
                close={() => setEditing(null)}
                saved={(answer) => {
                  setEditing(null);
                  setEdited(answer);
                  onEdited?.();
                }}
              />
            ) : null}
          </>
        ) : null}
      </header>

      {!state || state.status === "loading" || rebuiltAs ? (
        <LoadingStatus block>Loading this change…</LoadingStatus>
      ) : state.status === "moved" ? (
        <p
          role="status"
          className="mx-auto w-full max-w-[60rem] px-4 sm:px-6 pt-2 text-base text-secondary"
        >
          This change was merged into another.{" "}
          <ViewerLink
            href={featureHref(state.id, url.search)}
            onClick={(event: React.MouseEvent) => {
              if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
              event.preventDefault();
              // It takes the merged one's place, so Back skips it.
              url.update((current) => featureSearch(state.id, current), { replace: true });
            }}
            className="text-link underline"
          >
            Open{" "}
            {target?.status === "ready"
              ? featureName(target.detail.feature)
              : "the change it went into"}
          </ViewerLink>
        </p>
      ) : !detail || !feature ? (
        // Archived, gone or unread: the panel's own words, with a retry.
        <div className="mx-auto w-full max-w-[60rem] px-4 sm:px-6 pt-2">
          <FeatureDrillDown
            noun="change"
            state={state}
            decisions={opening}
            pullRequestHref={(number) => pullRequestHref(number, of)}
            onRetry={() => loadFeature(id, true)}
          />
        </div>
      ) : (
        <div className="mx-auto w-full max-w-[60rem] px-4 sm:px-6 pb-12">
          <SegmentedControl
            variant="tabs"
            tablist={TABLIST}
            label="Change"
            value={tab}
            items={[...TABS]}
            onChange={showTab}
            className="mb-5"
          />
          {panel("overview", () => (
            <>
              <section aria-labelledby="feature-what">
                <SectionLabel id="feature-what" className="mb-2">
                  What it does
                </SectionLabel>
                {feature.summary_pending ? (
                  <p role="status" className="text-base text-tertiary italic">
                    Summary being updated. The pull requests and decisions are current.
                  </p>
                ) : (
                  <>
                    {feature.description ? (
                      <InlineMarkdown className="block text-base break-words text-primary">
                        {feature.description}
                      </InlineMarkdown>
                    ) : null}
                    {feature.digest ? (
                      <Markdown html={false} className="mt-2 text-base break-words text-secondary">
                        {feature.digest}
                      </Markdown>
                    ) : null}
                  </>
                )}
              </section>
              {feature.issues?.length ? <FeatureIssues issues={feature.issues} /> : null}
              {keySection(
                rows,
                keys.length > LATEST ? (
                  <Button
                    variant="ghost"
                    size="compact"
                    className="mt-2"
                    onClick={() => {
                      showTab("decisions");
                      // This button goes with its tab.
                      document.getElementById(tabIds(TABLIST, "decisions").tab)?.focus();
                    }}
                  >
                    Show all {formatCount(keys.length)}
                  </Button>
                ) : null,
              )}
            </>
          ))}
          {panel("decisions", () => (
            <>
              {keySection(keys)}
              <OtherDecisions groups={others} row={row} />
            </>
          ))}
          {panel("pulls", () => (
            <FeatureDrillDown
              noun="change"
              state={state}
              decisions={opening}
              pullRequestHref={(number) => pullRequestHref(number, of)}
              onRetry={() => loadFeature(id, true)}
              withDigest={false}
              markKey
              linkTitles
            />
          ))}
          {panel("code", () =>
            detail.footprint && (detail.footprint.file_count > 0 || detail.related?.length) ? (
              <FeatureCode
                footprint={detail.footprint}
                related={detail.related ?? []}
                onFile={onFile}
                relatedHref={(featureId) => featureHref(featureId, url.search)}
                onRelated={(featureId) => openFeature(url, featureId)}
              />
            ) : (
              <p className="text-base text-tertiary">
                No code yet: none of this change&rsquo;s work is known to have touched a file.
              </p>
            ),
          )}
          {panel("history", () => (
            <section aria-labelledby="feature-history">
              <SectionLabel id="feature-history" className="mb-2">
                History
              </SectionLabel>
              <History entries={historyOf(detail)} />
            </section>
          ))}
        </div>
      )}
    </article>
  );
}

/** Issues only mentioned in descriptions shown while none is named. */
const SHOWN_MENTIONS = 3;

/** The Linear issues its pull requests name, as plain links: key, title and
 *  state. Those a pull request is for (named in its branch or title) come
 *  first; those only mentioned in a description follow behind "N more",
 *  a few shown while none is named. */
function FeatureIssues({ issues }: { issues: FeatureIssue[] }) {
  const named = issues.filter((issue) => issue.named);
  const mentioned = issues.filter((issue) => !issue.named);
  const shown = named.length ? named : mentioned.slice(0, SHOWN_MENTIONS);
  const more = named.length ? mentioned : mentioned.slice(SHOWN_MENTIONS);
  return (
    <section aria-labelledby="feature-issues">
      <SectionLabel id="feature-issues" className="mb-2">
        Linear issues
      </SectionLabel>
      <ul aria-label="Linear issues" className="flex flex-col gap-1">
        {shown.map((issue) => (
          <FeatureIssueRow key={issue.key} issue={issue} />
        ))}
      </ul>
      {more.length ? (
        <details className="group mt-1">
          <summary
            className={cn(
              "flex w-fit cursor-pointer list-none items-center gap-1.5 rounded-xs text-base text-secondary [&::-webkit-details-marker]:hidden",
              FOCUS_RING,
            )}
          >
            <ChevronRightIcon
              size={12}
              className="flex-none text-tertiary transition-transform group-open:rotate-90 motion-reduce:transition-none"
            />
            {formatCount(more.length)} more mentioned
          </summary>
          <ul aria-label="Mentioned Linear issues" className="mt-1 flex flex-col gap-1">
            {more.map((issue) => (
              <FeatureIssueRow key={issue.key} issue={issue} />
            ))}
          </ul>
        </details>
      ) : null}
    </section>
  );
}

function FeatureIssueRow({ issue }: { issue: FeatureIssue }) {
  return (
    <li className="min-w-0 text-base break-words">
      <a
        href={issue.url}
        target="_blank"
        rel="noreferrer"
        className={cn(
          "inline-flex items-baseline gap-1.5 rounded-xs text-primary hover:underline",
          FOCUS_RING,
        )}
      >
        <span className="self-center text-secondary">
          <LinearIcon size={12} />
        </span>
        <span className="font-medium whitespace-nowrap">{issue.key}</span>{" "}
        <span className="min-w-0">{issue.title}</span>
      </a>
      {issue.state ? (
        <span className="ml-2 text-xs whitespace-nowrap text-tertiary">{issue.state}</span>
      ) : null}
    </li>
  );
}

const SHOWN_FOLDERS = 6;

/** A path that wraps only after its slashes. */
function PathText({ path }: { path: string }) {
  return (
    <span className="min-w-0 font-mono text-base [overflow-wrap:anywhere] text-primary">
      {path
        .split(/(?<=\/)/)
        .flatMap((part, index) => (index ? [<wbr key={index} />, part] : [part]))}
    </span>
  );
}

/** Where the feature lives in the code: the folders holding its files
 *  directly, heaviest first, with their share of its weight, its heaviest
 *  files under their count, and the features sharing its files, by the
 *  share of its weight they share. */
function FeatureCode({
  footprint,
  related,
  onFile,
  relatedHref,
  onRelated,
}: {
  footprint: FeatureFootprint;
  related: RelatedFeature[];
  onFile: (file: string) => void;
  relatedHref: (id: string) => string;
  onRelated: (id: string) => void;
}) {
  const share = (weight: number) => (footprint.weight > 0 ? weight / footprint.weight : 0);
  const shareTitle =
    "Share of this change's work: each pull request or session counts once, spread over its files";
  const files = footprint.file_count;
  return (
    <section aria-labelledby="feature-code" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <SectionLabel id="feature-code">Code</SectionLabel>
        <span className="text-xs text-tertiary">% is the share of its work</span>
      </div>
      {files > 0 ? (
        <>
          <ul aria-label="Folders" className="rounded-md border border-subtle">
            {footprint.folders.slice(0, SHOWN_FOLDERS).map((folder) => (
              <li
                key={folder.path}
                className="grid grid-cols-[minmax(0,1fr)_3rem] items-center gap-3 border-subtle px-3 py-1.5 not-first:border-t sm:grid-cols-[minmax(0,1fr)_8rem_3rem]"
              >
                <span className="flex min-w-0 flex-wrap items-baseline gap-x-3">
                  <PathText path={folder.path === "." ? "Top folder" : `${folder.path}/`} />
                  <span className="text-xs whitespace-nowrap text-tertiary">
                    {formatCount(folder.files)} {folder.files === 1 ? "file" : "files"}
                  </span>
                </span>
                <span aria-hidden className="hidden h-1.5 rounded-full bg-surface-wash sm:block">
                  <span
                    className="block h-full rounded-full bg-(--data-1)"
                    style={{ width: `${Math.max(2, share(folder.weight) * 100)}%` }}
                  />
                </span>
                <span title={shareTitle} className="text-right text-xs text-secondary tabular-nums">
                  {formatShare(share(folder.weight))}
                </span>
              </li>
            ))}
          </ul>
          <details className="group">
            <summary
              className={cn(
                "flex w-fit cursor-pointer list-none items-center gap-1.5 rounded-xs text-base text-secondary [&::-webkit-details-marker]:hidden",
                FOCUS_RING,
              )}
            >
              <ChevronRightIcon
                size={12}
                className="flex-none text-tertiary transition-transform group-open:rotate-90 motion-reduce:transition-none"
              />
              {formatCount(files)} {files === 1 ? "file" : "files"}
            </summary>
            <ul aria-label="Files" className="mt-2 rounded-md border border-subtle">
              {footprint.files.map((file) => (
                <ListRow
                  key={file.path}
                  className="grid grid-cols-[minmax(0,1fr)_3rem] items-baseline gap-3 px-3 py-1.5"
                >
                  <button
                    type="button"
                    data-row-link=""
                    title={`Show decisions about ${file.path}`}
                    onClick={() => onFile(file.path)}
                    className={cn(
                      "min-w-0 cursor-pointer rounded-xs text-left hover:underline",
                      FOCUS_RING,
                    )}
                  >
                    <PathText path={file.path} />
                  </button>
                  <span
                    title={shareTitle}
                    className="text-right text-xs text-tertiary tabular-nums"
                  >
                    {formatShare(share(file.weight))}
                  </span>
                </ListRow>
              ))}
            </ul>
            {files > footprint.files.length ? (
              <p className="mt-1 px-3 text-xs text-tertiary">
                and {formatCount(files - footprint.files.length)} more with less weight
              </p>
            ) : null}
          </details>
        </>
      ) : null}
      {related.length > 0 ? (
        <div>
          <p className="mb-1 text-base text-secondary">Shares code with</p>
          <ul aria-label="Related changes" className="rounded-md border border-subtle">
            {related.map((feature) => (
              <ListRow
                key={feature.id}
                className="grid grid-cols-[minmax(0,1fr)_auto] items-baseline gap-3 px-3 py-1.5"
              >
                <ViewerLink
                  href={relatedHref(feature.id)}
                  data-row-link=""
                  onClick={(event: React.MouseEvent) => {
                    if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0)
                      return;
                    event.preventDefault();
                    onRelated(feature.id);
                  }}
                  className={cn(
                    "min-w-0 rounded-xs text-base break-words text-primary hover:underline",
                    FOCUS_RING,
                  )}
                >
                  {featureName(feature)}
                </ViewerLink>
                <span
                  title={`${formatCount(feature.shared_files)} shared ${feature.shared_files === 1 ? "file" : "files"}`}
                  className="text-xs whitespace-nowrap text-tertiary tabular-nums"
                >
                  {formatShare(share(feature.shared_weight))} shared
                </span>
              </ListRow>
            ))}
          </ul>
        </div>
      ) : null}
    </section>
  );
}

const DECISION_LIST = "rounded-md border border-subtle";

/** One decision on a line: what was chosen, a note and its day (under it on a
 *  narrow screen). It opens in place, its summary then in full, over
 *  `children`. */
function DecisionLine({
  decision,
  note,
  expanded,
  focused,
  onFocus,
  onToggle,
  children,
}: {
  decision: DecisionSummary;
  note: ReactNode;
  expanded: boolean;
  focused: boolean;
  onFocus: () => void;
  onToggle: () => void;
  /** Rendered only while expanded. */
  children: ReactNode;
}) {
  const id = useId();
  return (
    <li data-key-decision={decision.id} className="border-b border-subtle last:border-b-0">
      {/* The list row Tab stops at once for the whole list; the detail's
          controls, outside it, are stops of their own. */}
      <div
        data-row-id={decision.id}
        data-focused={focused || undefined}
        className={cn(LIST_ROW, "border-b-0 p-0")}
      >
        <button
          type="button"
          id={`${id}-button`}
          data-row-link=""
          aria-expanded={expanded}
          aria-controls={`${id}-panel`}
          onFocus={onFocus}
          onClick={onToggle}
          className="grid w-full cursor-pointer grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2 px-3 py-2 text-left sm:grid-cols-[auto_minmax(0,1fr)_auto_5.5rem] sm:gap-x-3"
        >
          <ChevronDownIcon
            size={14}
            className={cn(
              "mt-1 self-start text-tertiary transition-transform motion-reduce:transition-none",
              !expanded && "-rotate-90",
            )}
          />
          <span
            className={cn(
              "min-w-0 text-base break-words text-primary",
              expanded ? "font-medium" : "line-clamp-2 sm:line-clamp-1",
            )}
          >
            <InlineMarkdown>{decision.summary}</InlineMarkdown>
          </span>
          <span className="col-start-2 flex items-center gap-x-3 text-xs whitespace-nowrap text-tertiary sm:contents">
            <span>{note}</span>
            <time dateTime={decision.decided_at} className="tabular-nums sm:text-right">
              {formatDate(decision.decided_at)}
            </time>
          </span>
        </button>
      </div>
      <div
        id={`${id}-panel`}
        role="region"
        aria-labelledby={`${id}-button`}
        hidden={!expanded}
        className="px-3 pt-1 pb-4 sm:pl-[2.375rem]"
      >
        {expanded ? children : null}
      </div>
    </li>
  );
}

/** What an opened decision shows under its line: who made it and when,
 *  instead of what and why, and its files; its prompt opens in place, and its
 *  session at the turn it cites. Until its detail is read, or when it cannot
 *  be, the detail's own words stand in for the prompt and session. */
function DecisionBody<S>({
  decision,
  state,
  openSession,
  withheldNote,
  onFile,
  onRetry,
}: {
  decision: DecisionSummary;
  state: DetailState | undefined;
  openSession: OpenSessionSource<S>;
  withheldNote: ReactNode;
  onFile: (file: string) => void;
  onRetry: () => void;
}) {
  const [prompt, setPrompt] = useState(false);
  const read = state?.status === "ready" ? state.detail : null;
  const full = read?.decisions.find((each) => each.id === decision.id);
  const who = whoPresentation(decision.who, decision.person);
  const turns = full
    ? full.turns
        .map((turn) => read!.turns.find((each) => each.ordinal === turn))
        .filter((turn) => turn !== undefined)
    : [];
  const promptId = `prompt-${decision.id}`;
  const fact = "text-tertiary";
  const value = "min-w-0 text-secondary";
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-secondary">
        {decision.key ? <KeyBadge /> : <CategoryTag category={decision.category} />}
        <DecisionByBadge decision={who.marker} />
        {decision.person ? <PersonName person={decision.person} /> : <UnknownPerson />}
        <span className="text-tertiary">{formatTime(decision.decided_at)}</span>
      </div>
      {read?.replaced ? (
        <p className="text-base text-tertiary italic">
          A later reading of this session replaced this decision.
        </p>
      ) : null}
      {full?.rejected_alternative || decision.rationale || (full && full.files.length > 0) ? (
        <dl className="grid grid-cols-1 gap-x-3 gap-y-1.5 text-base sm:grid-cols-[6rem_minmax(0,1fr)]">
          {full?.rejected_alternative ? (
            <>
              <dt className={fact}>Instead of</dt>
              <dd className={value}>
                <InlineMarkdown>{full.rejected_alternative}</InlineMarkdown>
              </dd>
            </>
          ) : null}
          {decision.rationale ? (
            <>
              <dt className={fact}>Why</dt>
              <dd className={value}>
                <InlineMarkdown>{decision.rationale}</InlineMarkdown>
              </dd>
            </>
          ) : null}
          {full && full.files.length > 0 ? (
            <>
              <dt className={fact}>Files</dt>
              <dd className={value}>
                <FileChips files={full.files} onFile={onFile} />
              </dd>
            </>
          ) : null}
        </dl>
      ) : null}
      {state?.status !== "ready" ? (
        <DetailNotReady state={state} onRetry={onRetry} />
      ) : !read || read.prompts_withheld ? (
        <p className="text-base text-tertiary italic">{withheldNote}</p>
      ) : (
        <>
          {prompt ? (
            <div id={promptId}>
              <CitedPrompts turns={turns} person={read.session.person} />
            </div>
          ) : null}
          <div
            data-key-actions=""
            // Open session's button joins the row; its transcript takes
            // a line of its own below.
            className="flex flex-wrap items-start gap-2 [&>div]:contents [&>div>div]:basis-full"
          >
            {turns.length > 0 ? (
              <Button
                variant="secondary"
                size="tiny"
                aria-expanded={prompt}
                aria-controls={promptId}
                onClick={() => setPrompt((open) => !open)}
              >
                {prompt ? "Hide prompt" : "Show prompt"}
              </Button>
            ) : null}
            <OpenSession
              at={{ sessionId: decision.session_id, turn: decision.turn }}
              source={openSession}
            />
          </div>
        </>
      )}
    </div>
  );
}

/** The routine decisions under their count, by category. */
function OtherDecisions({
  groups,
  row,
}: {
  groups: ReturnType<typeof otherDecisions>;
  row: (decision: DecisionSummary, note: ReactNode) => ReactNode;
}) {
  const count = groups.reduce((sum, group) => sum + group.decisions.length, 0);
  if (count === 0) return null;
  return (
    <section aria-labelledby="feature-others">
      <SectionLabel id="feature-others" className="mb-2">
        {formatCount(count)} other {count === 1 ? "decision" : "decisions"}
      </SectionLabel>
      <div className="flex flex-col gap-3">
        {groups.map((group) => (
          <div key={group.category}>
            <div className="mb-1 flex items-center gap-2 px-1">
              <CategoryTag category={group.category} />
              <Badge size="compact">{formatCount(group.decisions.length)}</Badge>
            </div>
            <ul className={DECISION_LIST}>
              {group.decisions.map((each) => row(each, whoOf(each.who, each.person)))}
            </ul>
          </div>
        ))}
      </div>
    </section>
  );
}

/** The history as a vertical timeline, the day beside the first entry of
 *  each (above it on a narrow screen); key decisions wear the inverse mark
 *  and the Key pill. */
function History({ entries }: { entries: HistoryEntry[] }) {
  if (entries.length === 0)
    return <p className="text-base text-tertiary">Nothing in this change is dated yet.</p>;
  let lastDay = "";
  return (
    <ol aria-label="History">
      {entries.map((entry, index) => {
        const day = localDayKey(entry.at);
        const firstOfDay = day !== lastDay;
        lastDay = day;
        const key = entry.kind === "decision";
        return (
          <li key={index} data-history={entry.kind} className={TIMELINE_ROW}>
            <TimelineDate day={firstOfDay ? entry.at : null} />
            <TimelineRail>
              <span
                aria-hidden
                className={cn(
                  "relative mt-4 h-2.5 w-2.5 rounded-full ring-4 ring-surface-card",
                  key ? "bg-surface-inverse" : "border-2 border-strong bg-surface-card",
                )}
              />
            </TimelineRail>
            <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 pt-3 pb-1 text-base">
              {firstOfDay ? (
                <time dateTime={entry.at} className="text-xs text-tertiary md:hidden">
                  {formatBucket(entry.at, "day")}
                </time>
              ) : null}
              <HistoryText entry={entry} />
            </div>
          </li>
        );
      })}
    </ol>
  );
}

function HistoryText({ entry }: { entry: HistoryEntry }) {
  switch (entry.kind) {
    case "opened":
    case "merged":
      return (
        <span className="min-w-0 break-words text-secondary">
          <span className="text-tertiary tabular-nums">#{entry.number}</span> {entry.title}{" "}
          <span className="text-tertiary">{entry.kind}</span>
        </span>
      );
    case "session":
      return (
        <span className="inline-flex min-w-0 flex-wrap items-center gap-x-2 text-secondary">
          <span className="text-tertiary">Session</span>
          {entry.person ? <PersonName person={entry.person} size={16} /> : <UnknownPerson />}
          <span className="text-xs">{harnessName(entry.vendor)}</span>
          {entry.branch ? (
            <span className="font-mono text-xs break-all">{entry.branch}</span>
          ) : null}
        </span>
      );
    case "decision":
      return (
        <>
          <KeyBadge />
          <span className="min-w-0 font-medium break-words text-primary">
            <InlineMarkdown>{entry.decision.summary}</InlineMarkdown>
          </span>
        </>
      );
  }
}
