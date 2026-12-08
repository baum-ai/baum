import { centerJump, flashJump } from "./jump-focus";
import pluralize from "pluralize";
import {
  type CSSProperties,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import { firstByPath } from "../hunk-index";
import {
  checkStatus,
  type LoadReviewVersion,
  type LiveThreads,
  type ReviewDocument,
  type ReviewEvidence,
  type ReviewFacts,
  type Anchor,
  RISK_SCORE_MEANING,
  type ResolvedAnchor,
  type ReviewContextRef,
  reviewThreadStatus,
  reviewGeneration,
  withLiveThreads,
  type Section,
  sectionBadgeState,
  sectionsInReviewOrder,
  type TriageRisk,
  triageRisks,
} from "../review-document";
import type { Selection } from "../review-selection";
import { useUrlState } from "../navigation";
import { reviewVersionChanges } from "../review-versions";
import { useConversationCollapsed } from "../use-conversation-collapsed";
import { type ConversationTab, useConversationTab } from "../use-conversation-tab";
import { RAIL_LIMITS, useConversationWidth, useRailWidth } from "../use-conversation-width";
import { useReviewSelection } from "../use-review-selection";
import { useHistoryView } from "../use-review-version";
import { useSectionHistory } from "../use-section-history";
import { cn, FOCUS_RING } from "./classnames";
import {
  ReviewFilesProvider,
  ReviewHunksProvider,
  ReviewRefsProvider,
  ReviewSourcesProvider,
  type ReviewSources,
} from "./code-file-link";
import { HunkPatchProvider, type HunkPatchSource } from "./hunk-evidence";
import { ReviewJumpContext, type ReviewJump } from "./review-contexts";
import {
  ChecksIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CommentsIcon,
  CommitIcon,
  IssueIcon,
  FilesIcon,
  type IconProps,
  LightbulbIcon,
  RiskIcon,
  SectionIcon,
  SessionsIcon,
  SummaryIcon,
  TeamChatIcon,
} from "./icons";
import { PaneDivider } from "./pane-divider";
import {
  type ActivityMembers,
  FactsActivity,
  FactsDetails,
  ReviewActivity,
  ReviewDetails,
} from "./review-details";
import { ChangesOverview } from "./review-groups";
import {
  REVIEW_BAR_PX,
  REVIEW_GUTTER,
  ReviewFreshness,
  ReviewHeader,
  type ReviewHeaderSlots,
} from "./review-header";
import { HistoryToolbar, ReviewHistory } from "./review-history";
import { ReviewNavigator, ReviewPaneFoot, type ReviewStep } from "./review-navigator";
import { ReviewScoreBadge } from "./review-parts";
import { ReviewSection } from "./review-section";
import { ReviewSummary, type SummaryDestination } from "./review-summary";
import {
  RowIndicator,
  SideNavButton,
  SideNavDisclosure,
  SideNavGroup,
  SideNavNest,
} from "./side-nav";
import { Empty, Failed, Skeleton } from "./states";
import { tabIds, tabPanelProps } from "./tabs";
import { readThrough, scrollerOf, scrollToTop } from "./scroller";
import {
  Alert,
  Badge,
  Button,
  CardHeader,
  CloseButton,
  IconButton,
  SegmentedControl,
  Spinner,
} from "./ui";

/** The history view a host drives itself, when it needs the version being
 *  read for its own requests: the return of `useHistoryView`. */
export type HistoryView = ReturnType<typeof useHistoryView>;

/** A rail row's read mark or approval, and whether the row counts as read.
 *  The viewer draws the controls only on the current version; whether a row
 *  is read tints it on every version, as the reader's progress through the
 *  review does not depend on which version they are looking at. */
export type ReviewChecks = {
  renderSection: (section: { id: string; label: string }) => ReactNode;
  renderRisk: (risk: TriageRisk) => ReactNode;
  sectionRead: (id: string) => boolean;
  riskRead: (risk: TriageRisk) => boolean;
  /** Leaves the "3 of 6" out of the Changes row's name while the host cannot
   *  vouch for it; the bar under the row stays. */
  hideSectionProgress?: boolean;
  /** Shown under the Summary row on the current version, such as a failed
   *  save. */
  notice?: ReactNode;
  /** Shown under the rail's rows on every version. */
  footer?: ReactNode;
};

/** A rail group a host fills: the pull request's linked sessions, its
 *  commits or the issues it links to. The rail lists the items; the pane is the host's. */
export type ReviewListState =
  | { status: "loading" }
  | { status: "failed" }
  | { status: "ready"; items: ReviewListItem[] };

/** One row of a rail group. `indicator` marks an item happening now, as the
 *  group's own `indicator` marks the group. */
export type ReviewListItem = { id: string; label: string; indicator?: "live" | "attention" };

export type ReviewListSlot = {
  state: ReviewListState;
  /** Something in the group is happening now, marked on its rail row:
   *  `live` for work in progress, `attention` for work waiting on the reader. */
  indicator?: "live" | "attention";
  /** The pane for the whole list (`selected` null) or for one item. */
  renderPane: (
    selected: string | null,
    actions: ReviewViewerActions,
    focusTurn?: number,
  ) => ReactNode;
  /** Opens an item somewhere of the host's own instead of in the pane, at
   *  `focusTurn` of a session; false leaves it to the pane. */
  open?: (id: string, focusTurn?: number) => boolean;
};

/** A rail row a host fills with one pane of its own, such as the decisions
 *  of the pull request's sessions; `count` is written at the row's end. */
export type ReviewPaneSlot = {
  count?: number;
  /** The pane, with the item `selected` (as `{ kind: "decisions", id }`)
   *  opened and brought into view. */
  renderPane: (actions: ReviewViewerActions, selected?: string) => ReactNode;
};

/** What a host's pane may ask the viewer to do. */
export type ReviewViewerActions = {
  select: (selection: Selection) => void;
  /** Opens a changed file in the Files pane, by its id. */
  openFile: (id: string) => void;
};

/** A changed file of the pull request, as far as the rail needs to know. */
export type ReviewFile = { id: string; path: string; old_path?: string; viewed: boolean };

/** The line a file pane should scroll to and mark. */
export type FileLineFocus = { side: "LEFT" | "RIGHT"; line: number } | null;

/** The file the Files pane should unfold and bring into view. `at` tells a
 *  repeated open of the same file (a rail click on it after it was folded)
 *  from the last; a file reached through the URL alone opens with `at` 0. */
export type FileOpenRequest = { id: string; at: number } | null;

/** The pull request's changed files, which the host loads and draws: the
 *  rail's tree and the pane listing every file's diff, all folded except the
 *  one `open` names. Null `files` until the first load answers. A host that loads files for one review version at a time should
 *  load none while two versions are compared. */
export type ReviewFilesSlot<F extends ReviewFile = ReviewFile> = {
  files: F[] | null;
  loading: boolean;
  failed: boolean;
  retry: () => void;
  /** False when the host keeps no viewed marks, so the rail counts no
   *  progress through the files. */
  tracksViewed?: boolean;
  renderTree: (props: {
    files: F[];
    selected: string | null;
    onSelect: (file: F) => void;
  }) => ReactNode;
  renderFiles: (props: {
    files: F[];
    /** The file to unfold and scroll to, or null for all folded. */
    open: FileOpenRequest;
    /** The line to scroll to in the open file. */
    focus: FileLineFocus;
  }) => ReactNode;
};

/** The Details tab's Checks part as a host draws it, and whether it shows a
 *  failure, which flags the tab as the document's own failing checks do. */
export type ReviewDetailsChecks = { content: ReactNode; failing: boolean };

/** What the side pane's first tab is told about where the reader is. */
export type ReviewConversationContext = {
  /** The document being read: the earlier version when one is read alone,
   *  else the current one. */
  document: ReviewDocument | null;
  /** The section the selection names, directly or through one of its
   *  risks, whether or not the rail lists it. */
  sectionId: string | null;
  /** The same section when the rail lists it. */
  viewedSectionId: string | null;
  riskId?: string;
  /** An earlier version is on screen, alone or compared. */
  historical: boolean;
  /** The earlier version read alone, if one is. */
  version?: number;
  /** Opens a changed file at a line. Does nothing without files. */
  revealLine: (path: string, side: "LEFT" | "RIGHT", line: number) => void;
};

/** What asks for the focus in the side pane's tab on show; a tab kept
 *  mounted while hidden may hold another. */
const SHOWN_AUTOFOCUS = '[role="tabpanel"]:not([hidden]) [data-autofocus]';

/** The side pane's Comments tab: what the reader has written for their own
 *  review of the pull request, which the host keeps and sends. */
export type ReviewCommentsSlot = {
  /** The comments waiting to be sent, counted on the tab. */
  count: number;
  /** Opens the tab, unfolding the side pane, each time the host changes it. */
  reveal?: number;
  render: (context: ReviewConversationContext) => ReactNode;
};

/** The selection kinds a host's `places` own: the ones that make up the
 *  review's own part of the rail and pane. */
const PLACE_KINDS: ReadonlySet<Selection["kind"]> = new Set([
  "summary",
  "changes",
  "risks",
  "section",
  "risk",
  "tile",
]);

/** A row of the rail a host draws, as the host's keys step through it. */
export type ReviewRailRow = ReviewStep & { key: string };

/** What a host's places are given by the viewer: where the reader is and how
 *  to move, and what a pane of the review needs from the workspace around it. */
export type ReviewPlaceContext = {
  selection: Selection;
  /** Goes to a place, writing it to the URL as the rail's own rows do. */
  select: (selection: Selection) => void;
  /** Opens a changed file in the Files pane, at a line when one is given.
   *  Does nothing without a `files` slot. */
  openFile: (id: string, line?: FileLineFocus) => void;
  /** The document being read: the earlier version when one is read alone,
   *  else the current one. */
  document: ReviewDocument | null;
  /** The earlier version on screen, alone or compared, once loaded. */
  historicalDocument: ReviewDocument | null;
  /** The viewer's `files` slot, null without one, with how many changed
   *  files it lists (null while it loads or after it failed): a host drawing
   *  its rail before there is a document (a review still being written)
   *  offers the viewer's Files changed from it. */
  files: { count: number | null } | null;
  /** An earlier version is on screen, alone or compared. */
  historical: boolean;
  /** Two versions are on screen side by side. */
  comparing: boolean;
  /** The earlier version the reader chose, when it is read alone. Absent on
   *  the current version and while two versions are compared (see
   *  `historicalDocument` for the compared one). */
  version?: number;
  /** The current review's earlier versions, newest first. */
  versions: number[];
  /** Loads one earlier version, as the host passed it. */
  loadVersion: LoadReviewVersion;
  /** Loads the patch of cited code whose excerpt the document omitted; null
   *  while two versions are compared, as the viewer's own panes read it. A
   *  host pane wraps what cites code in a `HunkPatchProvider` with it. */
  hunkPatches: HunkPatchSource | null;
  /** Asks the host to write a section's details again. A pane offers it only
   *  for the current version. */
  onRetryDetails?: (sectionId: string) => void | Promise<unknown>;
  /** The current document is a draft whose context is still being written. A
   *  pane says so only for the current version. */
  contextPending: boolean;
  /** The generation state of the document being read, as the head shows it
   *  (with the host's `header.generation` applied); null without a document. */
  generation: ReturnType<typeof reviewGeneration> | null;
  /** The viewer's own Summary page (`{ kind: "summary" }`) or section page
   *  (`{ kind: "section", id }`) for one snapshot, drawn as it draws them
   *  without `places`: a host that shows a review version its own places do
   *  not draw (a baum.review/1 one, say) puts this in its pane. Call it as a
   *  function while rendering. `files` is where the Summary's Files link
   *  goes, when the host has its own files place. */
  builtInPane: (
    snapshot: ReviewDocument,
    historical: boolean,
    shown: { kind: "summary" } | { kind: "section"; id: string },
    files?: Selection,
  ) => ReactNode;
};

/** What the navigator bar, the pane's foot and the host's keys know of the
 *  place a host owns. */
export type { IconProps, ReviewStep };

export type ReviewPlaceSteps = {
  /** The place's name, in the navigator bar and as the pane's label. */
  label: string;
  icon: (props: IconProps) => ReactNode;
  /** "2 of 6". */
  position?: string;
  previous: ReviewStep | null;
  next: ReviewStep | null;
  /** What the item keys (j and k, ↓ and ↑) do on the place, in place of
   *  marking the next block (`[data-review-block]`) of the pane: a place whose
   *  items are its own list (the host's list of files) answers with the items
   *  either side of the open one. A null side does nothing, so the keys stop
   *  at the ends. Absent, the keys mark blocks. */
  item?: { previous: ReviewStep | null; next: ReviewStep | null };
  /** The key, in `railRows`, of the rail row the place sits on. */
  railKey: string;
  /** The section the place is about, for the side pane's context and
   *  `renderSectionAside`, when the place is one section's. */
  sectionId?: string;
  /** The host's read mark or approval for the place, in the navigator bar. */
  check?: ReactNode;
  /** Opens or closes the rail group the place is on, for the host's key. */
  toggleGroup?: () => void;
};

/** What a host supplies in place of the review's own Summary, Changes and
 *  Risks, section and risk places, and adds a place of its own, the tile.
 *  Absent, the viewer draws all of them itself. */
export type ReviewPlaces = {
  /** The rail's rows for the Summary and the Changes, with the toggle of
   *  obsolete changes, which replace the viewer's own. The Files, Decisions,
   *  Sessions and Commits rows stay. A host's notice, `checks.notice`, follows
   *  these rows.
   *
   *  Each row is a button with `aria-pressed` set for the row of the current
   *  place and `aria-controls` containing `review-section`: where the panes
   *  stack the rail is a sheet, and it puts the focus on the pressed row that
   *  controls the pane. Call it as a function; it is not a component, so
   *  hooks belong in a component element it returns. */
  renderRail?: (context: ReviewPlaceContext) => ReactNode;
  /** The same rows in the order the rail shows them, for the keys that step
   *  through the rail; the viewer follows them with its own rows. */
  railRows: (context: ReviewPlaceContext) => ReviewRailRow[];
  /** The stepping model of a selection, for the summary, changes, risks,
   *  section, risk and tile selections. The host answers for every one of
   *  those it owns: returning null leaves the navigator bar, the pane's foot
   *  and the host's stepping keys without previous and next for that
   *  selection, and the pane label as the viewer's own would name it. */
  steps: (selection: Selection, context: ReviewPlaceContext) => ReviewPlaceSteps | null;
  /** The pane for those selections in one snapshot of the review. Called
   *  inside the version history, once for the current version and once for
   *  an earlier one read alone or compared, so those keep working. Return a
   *  component element (`<TilePane ... />`), not content that calls hooks
   *  itself: the viewer calls this function during its own render. */
  renderPane: (
    snapshot: ReviewDocument,
    historical: boolean,
    context: ReviewPlaceContext,
  ) => ReactNode;
  /** Where a reference chip in prose to a section, or to an item of one (a
   *  risk, evidence or a decision), takes the reader; null leaves it to the
   *  viewer, which opens the section. */
  jump?: (section: string, item?: string) => Selection | null;
  /** Which of the host's selections share one pane: moving between two with
   *  the same key keeps the pane, its scroll and its state rather than
   *  drawing a new one at its top, for a host that draws several places on
   *  one scrolling page. Null keeps the viewer's own key. */
  paneKey?: (selection: Selection, context: ReviewPlaceContext) => string | null;
  /** Whether the rail starts folded to a strip for a selection, once wide. The
   *  answer is applied whenever it changes, as the reader moves between
   *  places; the reader can unfold or fold the rail in between. */
  railFolded?: (selection: Selection) => boolean;
  /** Whether the side pane starts folded for a selection, once wide, as the
   *  rail does with `railFolded`: applied whenever the answer changes, the
   *  reader's toggle holding until then. Where it answers false the side pane
   *  is as the reader last chose it. */
  sidePaneFolded?: (selection: Selection) => boolean;
  /** An earlier version read alone opens without the viewer's "Historical ·
   *  Review vN" line (it stays for assistive technology), for a host whose
   *  version bar already says so on a page that needs the room. Two compared
   *  versions keep their labels. */
  quietHistory?: boolean;
  /** The rail's Sessions and Commits rows are plain rows: no disclosure and
   *  no items nested under them, as Decisions already is. Each opens its pane,
   *  which lists the items (`renderPane(null, …)`), and an item opened from
   *  there leaves its group's row current. Absent, they fold open as the
   *  older review's do. */
  flatRail?: boolean;
  /** The host draws the Files changed row itself, in `renderRail` and
   *  `railRows`, because its files are a place of its own, so the viewer
   *  leaves its own Files row and the nested file tree out. */
  ownFiles?: boolean;
};

export type ReviewViewerProps<F extends ReviewFile = ReviewFile> = {
  /** The current review. Null while a host has none to show; `placeholder`
   *  then fills the pane. */
  document: ReviewDocument | null;
  /** The earlier versions that can be read or compared, newest first. */
  versions?: number[];
  /** What each version covered, by version, as a line under it in the
   *  version menu. */
  versionNotes?: Record<number, string>;
  /** Loads one earlier version. Required to read any of `versions`. */
  loadVersion?: LoadReviewVersion;
  /** The host's own history view, from `useHistoryView` with the same
   *  loader, when it needs the version being read. Otherwise the viewer
   *  keeps its own. */
  history?: HistoryView;
  /** The version list could not be loaded; the pane offers a retry. */
  versionsFailed?: { retry: () => void };
  header?: ReviewHeaderSlots;
  /** The pane's content while there is no document. */
  placeholder?: ReactNode;
  /** The Details and Activity tabs' content while there is no document. */
  asidePlaceholder?: ReactNode;
  /** The pull request's facts while there is no document: the Details and
   *  Activity tabs show them in place of `asidePlaceholder`, and their
   *  failing checks and open threads flag the tabs. They are never a
   *  version: the version menu, history and sections ignore them. */
  facts?: ReviewFacts | null;
  /** Rail rows to list while there is no document. */
  fallbackSections?: { id: string; label: string }[];
  checks?: ReviewChecks;
  /** Drawn at the top of the pane while a section, or one of its risks, is
   *  read on the current version. */
  renderSectionAside?: (sectionId: string) => ReactNode;
  /** Drawn on a section's line of badges, in its pane and in the Changes
   *  overview, on whichever version is read: what the host knows of the
   *  section, such as the pull requests a stack review's section covers.
   *  Called with the document the section belongs to. */
  renderSectionLabels?: (section: Section, document: ReviewDocument) => ReactNode;
  /** Names a section of done work the host knows of, such as one covering
   *  only a review unit's merged pull requests ("Merged"): its rail row and
   *  Changes row are muted and carry the name. Null for work to review. */
  sectionDone?: (section: Section) => string | null;
  /** Drawn at the top of the pane on every selection, such as the state of
   *  the review's generation. */
  notices?: ReactNode;
  files?: ReviewFilesSlot<F>;
  sessions?: ReviewListSlot;
  commits?: ReviewListSlot;
  /** The issues the pull request links to, below Commits. A host leaves it
   *  out when there are none, so the rail has no empty row. */
  issues?: ReviewListSlot;
  /** The decisions the pull request's sessions made, above Sessions. */
  decisions?: ReviewPaneSlot;
  /** The side pane's first tab, such as a discussion. Absent, the side pane
   *  holds only the document's details and activity. */
  conversation?: (context: ReviewConversationContext) => ReactNode;
  /** The side pane's last tab, the reader's own review comments. */
  comments?: ReviewCommentsSlot;
  /** Replaces the Details tab's Checks part for the document it describes,
   *  such as checks gathered from elsewhere; null content leaves the part
   *  out. */
  detailsChecks?: (document: ReviewDocument) => ReviewDetailsChecks;
  /** Closes the Details tab, for the document it describes: a host's own
   *  note on where the review came from. */
  detailsFooter?: (document: ReviewDocument) => ReactNode;
  /** A stack's member reviews for the Activity tab to gather, for the
   *  document it describes, in place of the document's own activity. */
  activityMembers?: (document: ReviewDocument) => ActivityMembers;
  /** The review threads of the pull request a document describes, as GitHub
   *  has them now, or null while unknown. The Activity tab and its badge
   *  read them over the review's snapshot, for the current version and the
   *  pull request's facts; an earlier version keeps its own. */
  liveThreads?: (document: ReviewEvidence) => LiveThreads | null;
  /** Leaves out the side pane's Activity tab. */
  hideActivity?: boolean;
  /** Puts the cursor in the conversation's text box once the side pane has
   *  unfolded on its tab, when the reader asks to discuss the review. */
  focusConversation?: (pane: HTMLElement) => void;
  /** Loads the patch for cited code whose excerpt the document omitted. */
  hunkPatches?: HunkPatchSource | null;
  /** Called with the versions whose documents are on screen, each time that
   *  set changes. */
  onVersionsShown?: (versions: number[]) => void;
  /** Kept on each render at the previous and next place in reading order,
   *  as the navigator steps, for a host's own keys to step through the
   *  review. */
  steps?: RefObject<ReviewSteps | null>;
  /** Folds the side pane to its strip while true, whatever the reader chose,
   *  for a host that shares the width with a pane of its own. */
  foldSidePane?: boolean;
  /** The key that folds and opens the side pane: `]` unless the host keeps
   *  that key for something of its own (the desktop app's section code),
   *  which then takes Control+]. */
  sidePaneKey?: "]" | "Control+]";
  /** Asks the host to write again the details of a section of the current
   *  version whose details failed; the section then offers a Retry. */
  onRetryDetails?: (sectionId: string) => void | Promise<unknown>;
  /** The current document is a draft whose context the host is still
   *  writing: while it has none, the Summary says so in its place. */
  contextPending?: boolean;
  /** Opens a source chip's place inside the host rather than leaving for its
   *  URL. Called on a click with the anchor and what the viewer resolved it
   *  to; return true when handled and the viewer cancels the navigation. The
   *  viewer offers it the pull request's description (`pr_body`) and other
   *  pull requests (`pr`), and shows those chips as in-app links; it handles a
   *  commit of the Commits group itself, by selecting it. It never fetches
   *  the description or builds a route. */
  openSource?: (anchor: Anchor, resolved: ResolvedAnchor) => boolean;
  /** Shows a file of the repository that the pull request does not change,
   *  inside the host: the Summary's context chips call it for such a file
   *  (never for a directory, and never for a changed file, which opens the
   *  review's own file view) and drop their leaving mark when it is given.
   *  Return false when not handled and the chip opens GitHub. */
  openRepositoryFile?: (reference: ReviewContextRef) => boolean;
  /** The host's own Summary, Changes and detail places, with a rail, stepping
   *  and panes of its own. See `ReviewPlaces`. Absent, the viewer's are used. */
  places?: ReviewPlaces;
};

/** The places either side of the one being read, in reading order, and the
 *  blocks either side within it (`item`: its attention, behaviors, risks,
 *  cards), for the keys. */
export type ReviewSteps = {
  previous: ReviewStep | null;
  next: ReviewStep | null;
  item?: { previous: ReviewStep | null; next: ReviewStep | null };
  /** The rail's rows either side of the selected one, as the rail shows them:
   *  a folded group is one row, an open one each of its rows too. */
  rail?: { previous: ReviewStep | null; next: ReviewStep | null };
  /** Opens or closes the selected group (Changes, Files, Sessions, Commits)
   *  in the rail; absent when the selection is not a group. */
  toggleGroup?: () => void;
};

/** A rail list's items once ready, else none. */
function listedItems(state: ReviewListState | undefined) {
  return state?.status === "ready" ? state.items : [];
}

const NO_VERSIONS: number[] = [];
const noVersion: LoadReviewVersion = async () => ({ status: "missing" });

/** A whole review page: the head, the version menu, the rail of Summary,
 *  Changes, Risks and whatever groups the host fills, the pane, and the side
 *  pane. Given a document alone it renders that document and nothing a host
 *  would have to supply. Needs a `UrlStateProvider` above it. */
export function ReviewViewer<F extends ReviewFile = ReviewFile>(props: ReviewViewerProps<F>) {
  return (
    <div data-review-page className="@container/review flex flex-col">
      <ReviewHeader document={props.document} slots={props.header} />
      {/* No foot once wide: the rail and the side pane fill the window to its
        bottom edge, and a margin under the workspace would push them up by
        its height at the end of the page. */}
      <div className={cn(REVIEW_GUTTER, "flex flex-1 flex-col pt-3 pb-4 wide:pb-0")}>
        {props.history ? (
          <ReviewWorkspace {...props} view={props.history} />
        ) : (
          <OwnHistory {...props} />
        )}
      </div>
    </div>
  );
}

function OwnHistory<F extends ReviewFile>(props: ReviewViewerProps<F>) {
  const view = useHistoryView(props.document?.review.version, props.loadVersion ?? noVersion);
  return <ReviewWorkspace {...props} view={view} />;
}

/** The review page's width (in rem) from which the rail, the review pane and
 *  the side pane sit side by side: the `wide` variant's container query in
 *  `viewer.css`, for the code that has to know which layout is showing. */
const WIDE_REM = 64;

/** Whether the review page holding `element` is wide enough for its columns.
 *  Measured rather than read from the window, so it agrees with the `wide`
 *  variant whatever a host puts beside the page. The threshold is in rem, as
 *  the container query's is, so a reader's own font size moves both alike. */
function isWide(element: Element | null | undefined) {
  const page = element?.closest("[data-review-page]");
  if (!page) return false;
  const rem = parseFloat(getComputedStyle(page.ownerDocument.documentElement).fontSize) || 16;
  return page.clientWidth >= WIDE_REM * rem;
}

/** How wide a pane's content may run, centred in the pane. The Summary set
 *  this measure, and every pane keeps to it so that switching between them
 *  does not move the text. Content that marks itself `data-pane-full` (a
 *  section with its side column open) takes the whole pane instead. */
const PANE_WIDTH = "mx-auto w-full max-w-[1480px] has-[[data-pane-full]]:max-w-none";

/** Keeps `--review-visible` on the element at the height of what scrolls it
 *  (the window, or a host's panel that scrolls on its own) below its top, or
 *  below the bar once it has scrolled under it. A sticky column that height
 *  ends at the bottom however much of the head is still showing, so the
 *  composer is never below the fold; CSS alone can only size it for the head
 *  being gone. */
function useVisibleHeight<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  useEffect(() => {
    const element = ref.current;
    if (!element) return;
    const scroller = scrollerOf(element);
    const page = scroller === (document.scrollingElement ?? document.documentElement);
    let frame = 0;
    let written = "";
    const measure = () => {
      frame = 0;
      const area = page ? { top: 0, bottom: window.innerHeight } : scroller.getBoundingClientRect();
      // The columns start inside the workspace's border, not at its edge.
      const top = Math.max(
        element.getBoundingClientRect().top + element.clientTop,
        area.top + REVIEW_BAR_PX,
      );
      // An unchanged value is not written: a write restyles everything below.
      const value = `${area.bottom - top}px`;
      if (value === written) return;
      written = value;
      element.style.setProperty("--review-visible", value);
    };
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(measure);
    };
    measure();
    // Captured, so a panel's own scroll, which does not bubble, is heard too.
    window.addEventListener("scroll", schedule, { capture: true, passive: true });
    window.addEventListener("resize", schedule);
    // The head grows as its facts arrive, which moves the top without a scroll.
    const resized = new ResizeObserver(schedule);
    for (const content of page ? [document.body] : Array.from(scroller.children))
      resized.observe(content);
    return () => {
      resized.disconnect();
      cancelAnimationFrame(frame);
      window.removeEventListener("scroll", schedule, { capture: true });
      window.removeEventListener("resize", schedule);
    };
  }, []);
  return ref;
}

/** What a rail group says when it holds nothing, or while it is still
 *  finding out. */
function RailNote({ children, busy = false }: { children: string; busy?: boolean }) {
  return (
    <p className="flex items-center gap-2 px-2.5 py-1.5 text-base text-tertiary">
      {busy ? <Spinner size={11} /> : null}
      {children}
    </p>
  );
}

/** The rail's rows, which a host's places can fold away to a strip once wide.
 *  Without `fold` (no places) the rows sit in the rail as they always have. */
function RailBody({ fold, children }: { fold?: boolean; children: ReactNode }) {
  if (fold === undefined) return <>{children}</>;
  return <div className={fold ? "contents wide:hidden" : "contents"}>{children}</div>;
}

/** The pane's content for one selection. Keyed by the caller on what is
 *  selected, so a change of selection replays the arrival and a re-render of
 *  the same selection does not. A flex column, because what it wraps is a
 *  header and a scroller that expect to be laid out by one. */
/** The part of the window in which the reader sees the pane's place: under
 *  the sticky bars of what scrolls it (its scroll padding, or the review's
 *  bar where the page itself scrolls), down to that scroller's bottom. */
function sightOf(pane: HTMLElement | null): { top: number; bottom: number } {
  const scroller = scrollerOf(pane);
  const page = scroller === (document.scrollingElement ?? document.documentElement);
  const box = page ? { top: 0, bottom: window.innerHeight } : scroller.getBoundingClientRect();
  const padding = Number.parseFloat(getComputedStyle(scroller).scrollPaddingTop) || 0;
  return { top: box.top + (padding || (page ? REVIEW_BAR_PX : 0)), bottom: box.bottom };
}

/** Whether a box has been laid out (a block's box in a test has no size). */
const laidOut = (box: DOMRect) => box.width > 0 || box.height > 0;

/** When the keys marked each block, and how long a marked block out of
 *  sight is still taken as scrolling into it rather than left behind. */
const markedAt = new WeakMap<Element, number>();
const MARK_SETTLES_MS = 1500;

function PaneIn({ children }: { children: ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col animate-pane-in motion-reduce:animate-none">
      {children}
    </div>
  );
}

function ReviewWorkspace<F extends ReviewFile>({
  document,
  versions = NO_VERSIONS,
  versionNotes,
  loadVersion = noVersion,
  view: historyView,
  versionsFailed,
  header,
  placeholder,
  asidePlaceholder,
  facts = null,
  fallbackSections,
  checks,
  renderSectionAside,
  renderSectionLabels,
  sectionDone,
  notices,
  files: filesSlot,
  sessions,
  commits,
  issues,
  decisions,
  conversation,
  comments,
  detailsChecks,
  detailsFooter,
  activityMembers,
  liveThreads,
  hideActivity = false,
  focusConversation,
  hunkPatches = null,
  onVersionsShown,
  steps: stepsRef,
  foldSidePane = false,
  sidePaneKey = "]",
  onRetryDetails,
  contextPending = false,
  openSource,
  openRepositoryFile,
  places,
}: ReviewViewerProps<F> & { view: HistoryView }) {
  const [requested, setSelection] = useReviewSelection();
  // A place whose group the host has not supplied reads as the Summary. The
  // URL keeps what it asked for, so a host that mounts the slot later (or a
  // link shared from a host that has it) still lands there, and nothing is
  // written to the history on the reader's behalf.
  const hasSessions = Boolean(sessions);
  const hasCommits = Boolean(commits);
  const hasIssues = Boolean(issues);
  const hasDecisions = Boolean(decisions);
  const hasFiles = Boolean(filesSlot);
  const hasPlaces = Boolean(places);
  const flat = Boolean(places?.flatRail);
  const selection = useMemo<Selection>(
    () =>
      (requested.kind === "tile" && !hasPlaces) ||
      ((requested.kind === "sessions" || requested.kind === "session") && !hasSessions) ||
      ((requested.kind === "commits" || requested.kind === "commit") && !hasCommits) ||
      ((requested.kind === "issues" || requested.kind === "issue") && !hasIssues) ||
      (requested.kind === "decisions" && !hasDecisions) ||
      ((requested.kind === "files" || requested.kind === "file") && !hasFiles)
        ? { kind: "summary" }
        : requested,
    [requested, hasPlaces, hasSessions, hasCommits, hasIssues, hasDecisions, hasFiles],
  );
  // A section or risk being read has to stay visible in the rail, however
  // the selection arrived (a click, Back, a shared link). File diffs are
  // different: the tree may fold while the selected diff stays in the pane,
  // then reopen on the same file. Files, Sessions and Commits start folded: a
  // tree of paths and a list of sessions under the sections is a wall, and a
  // reader reaches for either once the review has said where to look. Changes
  // and Risks stay open.
  const [sessionFocus, setSessionFocus] = useState<{ session: string; turn: number } | null>(null);
  // A session the host opens on a page of its own leaves the review there,
  // however it was selected (a row, a quote of its prompt, a link), at the
  // prompt a link named, whether through the URL or a prompt anchor.
  const openSession = useRef(sessions?.open);
  openSession.current = sessions?.open;
  const openedSession = selection.kind === "session" ? selection.id : null;
  const turnParam = useUrlState().search.get("turn");
  const openedTurn =
    sessionFocus?.session === openedSession
      ? sessionFocus?.turn
      : turnParam && /^\d+$/.test(turnParam)
        ? Number(turnParam)
        : undefined;
  // Asked again as the host's sessions arrive, for a page that opened on a
  // session before it knew it.
  const sessionsKnown =
    sessions?.state.status === "ready"
      ? sessions.state.items.map((item) => item.id).join("\n")
      : (sessions?.state.status ?? "");
  useLayoutEffect(() => {
    if (openedSession) openSession.current?.(openedSession, openedTurn);
  }, [openedSession, openedTurn, sessionsKnown]);
  // A prompt anchor's turn is for that opening only.
  useEffect(() => {
    if (!openedSession) setSessionFocus(null);
  }, [openedSession]);
  const [folded, setFolded] = useState({
    changes: false,
    risks: false,
    files: true,
    sessions: true,
    commits: true,
    issues: false,
  });
  const open = {
    changes: !folded.changes || selection.kind === "section",
    risks: !folded.risks || selection.kind === "risk",
    files: !folded.files,
    sessions: !folded.sessions || selection.kind === "session",
    commits: !folded.commits || selection.kind === "commit",
    issues: !folded.issues || selection.kind === "issue",
  };
  const reviewPane = useRef<HTMLElement>(null);
  const conversationPane = useRef<HTMLElement>(null);
  const railPane = useRef<HTMLElement>(null);
  const navigator = useRef<HTMLDivElement>(null);
  const scrim = useRef<HTMLButtonElement>(null);
  // Where the panes stack (below `wide`) the rail and the side pane are sheets
  // over the page, opened from the navigator bar: the rail rather than a
  // screen of rows above the pane, the side pane rather than a second page
  // under it, whose start a reader scrolling the review cannot see coming.
  const [sheet, setSheet] = useState<"rail" | "aside" | null>(null);
  const sheetOpen = sheet === "rail";
  const asideOpen = sheet === "aside";
  const workspace = useVisibleHeight<HTMLDivElement>();
  const split = useConversationWidth();
  const rail = useRailWidth();
  // A divider drag sets its width on the grid until the pointer is released:
  // choosing it on every move re-renders the whole review.
  const previewWidth = (variable: string) => (width: number) =>
    workspace.current?.style.setProperty(variable, `${width}px`);
  // The side pane can fold to a strip at the window's edge, so the review
  // pane has the width when the talk is not the point.
  const [chosenCollapsed, setChatCollapsed] = useConversationCollapsed();
  // Opening the side pane with ] gives it the keys, so h and l move between
  // its tabs at once: the pane itself takes them, with no ring, once drawn.
  const [asideKeys, setAsideKeys] = useState(0);
  useEffect(() => {
    if (asideKeys === 0) return;
    const pane = conversationPane.current;
    if (pane && !pane.contains(window.document.activeElement)) pane.focus({ preventScroll: true });
  }, [asideKeys]);
  // A host's places can start the side pane folded for a selection, as on a
  // landing page that wants the width, the way they start the rail folded:
  // the reader's fold or unfold holds until the host's answer changes, and
  // where the host does not fold it, the reader's own choice stands. Without
  // places nothing changes.
  const hostFoldsAside = places?.sidePaneFolded?.(selection) ?? false;
  const [asideChoice, setAsideChoice] = useState<{ answer: boolean; folded: boolean } | null>(null);
  if (asideChoice && asideChoice.answer !== hostFoldsAside) setAsideChoice(null);
  const asideCollapsed = hostFoldsAside
    ? asideChoice && asideChoice.answer === hostFoldsAside
      ? asideChoice.folded
      : true
    : chosenCollapsed;
  const asideFolds = useRef(hostFoldsAside);
  asideFolds.current = hostFoldsAside;
  const chooseAside = useCallback(
    (fold: boolean) => {
      if (asideFolds.current) setAsideChoice({ answer: true, folded: fold });
      else setChatCollapsed(fold);
    },
    [setChatCollapsed],
  );
  const chatCollapsed = asideCollapsed || foldSidePane;
  // A host's places can start the rail folded to a strip, as on a landing page
  // whose own grid is the way in. The host's answer is applied when it
  // changes, as the reader moves between places; the reader's fold or unfold
  // holds until then, and is dropped in the render that sees the answer
  // change, so no frame shows the old choice. Without places the rail never
  // folds.
  const [railChoice, setRailChoice] = useState<{ answer: boolean; folded: boolean } | null>(null);
  // Which fold button the reader used, so focus can move to its counterpart
  // once that has been drawn.
  const railFocus = useRef<"expand" | "collapse" | null>(null);
  const expandRail = useRef<HTMLButtonElement>(null);
  const collapseRail = useRef<HTMLButtonElement>(null);
  const paneChoice = useRef({ chosenCollapsed: asideCollapsed, foldSidePane, sheet });
  paneChoice.current = { chosenCollapsed: asideCollapsed, foldSidePane, sheet };
  const sidePaneLabel = sidePaneKey === "Control+]" ? "Ctrl+]" : "]";
  useEffect(() => {
    const control = sidePaneKey === "Control+]";
    const toggle = (event: KeyboardEvent) => {
      if (
        // With Control held some layouts report no "]": its place says it.
        (event.key !== "]" && !(control && event.code === "BracketRight")) ||
        event.defaultPrevented ||
        event.ctrlKey !== control ||
        event.metaKey ||
        event.altKey ||
        event.shiftKey ||
        event.isComposing ||
        window.document.querySelector("dialog[open]")
      )
        return;
      if (
        event.target instanceof HTMLElement &&
        event.target.closest('input, textarea, select, [contenteditable], [role="textbox"]')
      )
        return;
      event.preventDefault();
      if (isWide(workspace.current)) {
        if (paneChoice.current.foldSidePane) return;
        if (paneChoice.current.chosenCollapsed) setAsideKeys((n) => n + 1);
        chooseAside(!paneChoice.current.chosenCollapsed);
      } else {
        if (paneChoice.current.sheet !== "aside") setAsideKeys((n) => n + 1);
        setSheet((currentSheet) => (currentSheet === "aside" ? null : "aside"));
      }
    };
    window.document.addEventListener("keydown", toggle);
    return () => window.document.removeEventListener("keydown", toggle);
  }, [chooseAside, workspace, sidePaneKey]);
  // Which of its tabs the side pane shows: the host's conversation, the pull
  // request's details, or how it came about. Without a conversation the
  // details stand in for it.
  const [storedTab, setBarTab] = useConversationTab();
  const barTab: ConversationTab =
    (!conversation && storedTab === "chat") ||
    (hideActivity && storedTab === "activity") ||
    (!comments && storedTab === "comments")
      ? "details"
      : storedTab;
  /** Opens a tab of the side pane, or the one it shows, unfolding it if it
   *  was folded. */
  const openBarTab = (tab?: ConversationTab) => {
    if (tab) setBarTab(tab);
    chooseAside(false);
    setSheet("aside");
  };
  const revealComments = comments?.reveal ?? 0;
  const [commentsShown, setCommentsShown] = useState(0);
  useEffect(() => {
    if (!revealComments) return;
    setBarTab("comments");
    chooseAside(false);
    setSheet("aside");
    setCommentsShown((n) => n + 1);
  }, [revealComments, setBarTab, chooseAside]);
  // "Discuss this PR" asks for the composer; the focus waits for the render
  // that unfolds the side pane, since a folded pane hides the text box.
  const [composerFocus, setComposerFocus] = useState(0);
  const focusComposer = useRef(focusConversation);
  focusComposer.current = focusConversation;
  useEffect(() => {
    const pane = conversationPane.current;
    if (composerFocus === 0 || !pane) return;
    focusComposer.current?.(pane);
  }, [composerFocus]);
  const historicalDocument =
    historyView.state?.status === "ready" ? historyView.state.document : null;
  const sectionHistory = useSectionHistory(document, versions, loadVersion, historicalDocument);
  const historicalOnly = Boolean(historyView.selection && !historyView.selection.compare);
  const historyActive = Boolean(historyView.selection);
  const navigationDocument = historicalOnly ? historicalDocument : document;
  const comparing = Boolean(historyView.selection?.compare);
  const fileVersion = historicalOnly ? historyView.selection?.version : undefined;
  const fileList = filesSlot?.files ?? null;
  const filesSelected = selection.kind === "files" || selection.kind === "file";
  const selectedFile =
    selection.kind === "file" ? fileList?.find((file) => file.id === selection.id) : undefined;
  const [diffFocus, setDiffFocus] = useState<FileLineFocus>(null);
  // A click on a file already selected (folded since, say) has to open it
  // again, so a click is stamped with when it was made. A file reached through
  // the URL alone, a shared link or Back, opens with `at` 0.
  const [fileClick, setFileClick] = useState<FileOpenRequest>(null);
  const selectedFileID = selection.kind === "file" ? selection.id : null;
  const fileOpen = useMemo<FileOpenRequest>(
    () =>
      selectedFileID === null
        ? null
        : fileClick?.id === selectedFileID
          ? fileClick
          : { id: selectedFileID, at: 0 },
    [selectedFileID, fileClick],
  );
  const sessionState = sessions?.state;
  const commitState = commits?.state;
  // A session id the pull request no longer lists — a stale link, a session
  // unlinked since — opens the list rather than a pane of closed cards.
  useEffect(() => {
    if (selection.kind !== "session" || sessionState?.status !== "ready") return;
    if (!sessionState.items.some((item) => item.id === selection.id))
      setSelection({ kind: "sessions" });
  }, [selection, sessionState, setSelection]);
  // The same for a commit sha the pull request no longer lists — a force
  // push since the link was made.
  const selectedCommit =
    selection.kind === "commit" && commitState?.status === "ready"
      ? commitState.items.find((item) => item.id === selection.id)
      : undefined;
  useEffect(() => {
    if (selection.kind !== "commit" || commitState?.status !== "ready") return;
    if (!selectedCommit) setSelection({ kind: "commits" });
  }, [selection, commitState, selectedCommit, setSelection]);
  // And for an issue the pull request no longer links to.
  const issueState = issues?.state;
  const selectedIssue =
    selection.kind === "issue" && issueState?.status === "ready"
      ? issueState.items.find((item) => item.id === selection.id)
      : undefined;
  useEffect(() => {
    if (selection.kind !== "issue" || issueState?.status !== "ready") return;
    if (!selectedIssue) setSelection({ kind: "issues" });
  }, [selection, issueState, selectedIssue, setSelection]);
  useEffect(() => {
    if (selection.kind !== "file" || !fileList || selectedFile) return;
    setSelection({ kind: "files" });
  }, [selection, selectedFile, fileList, setSelection]);
  const changes =
    comparing && document && historicalDocument
      ? reviewVersionChanges(document, historicalDocument)
      : null;
  // In the order the Changes pane lists them, so the rail and the pane agree.
  const navigationSections = [...sectionsInReviewOrder(navigationDocument?.sections ?? [])];
  if (comparing && historicalDocument) {
    for (const section of historicalDocument.sections) {
      if (!navigationSections.some((item) => item.id === section.id))
        navigationSections.push(section);
    }
  }
  // The rail lists the review's own sections. Without a document it falls back
  // to the sections the host knows, so whatever hangs off them stays
  // reachable.
  const sections = document
    ? navigationSections.map((section) => ({
        id: section.id,
        label: section.title,
        tier: section.derived.risk_tier,
        stale: section.derived.state === "stale",
        done: sectionDone?.(section) ?? null,
        // A section only the compared version has sits after the sorted ones,
        // so its old score would read as out of order; it shows none.
        score: navigationDocument?.sections.some((item) => item.id === section.id)
          ? section.derived.review_score
          : undefined,
      }))
    : (fallbackSections ?? []).map((section) => ({
        ...section,
        tier: null,
        stale: false,
        done: null,
        score: undefined,
      }));
  // An obsolete section counts as absent from the current version, so it
  // takes no part in the rail's progress and offers no box to tick.
  const currentSections = sections.filter((section) => !section.stale);
  const obsoleteCount = sections.length - currentSections.length;
  const [showObsolete, setShowObsolete] = useState(false);
  const selectedObsolete = sections.some(
    (section) =>
      section.stale &&
      ((selection.kind === "section" && selection.id === section.id) ||
        (selection.kind === "risk" && selection.section === section.id)),
  );
  useEffect(() => {
    if (selectedObsolete) setShowObsolete(true);
  }, [selectedObsolete]);
  const visibleSections = sections.filter((section) => !section.stale || showObsolete);
  const toggleObsolete = () => {
    if (showObsolete && selectedObsolete) setSelection({ kind: "changes" });
    setShowObsolete((shown) => !shown);
  };
  // Critical and high risk: the same set, in the same order, the summary page
  // leads with. The lower tiers stay there rather than being restated here.
  const triage = navigationDocument ? triageRisks(navigationDocument) : null;
  const historicalTriage = comparing && historicalDocument ? triageRisks(historicalDocument) : null;
  const risks = [...(triage?.lead ?? [])];
  if (historicalTriage) {
    for (const risk of historicalTriage.lead) {
      if (!risks.some((item) => item.section === risk.section && item.id === risk.id))
        risks.push(risk);
    }
  }
  // Every version whose document is on screen counts as shown: the current
  // one unless an earlier version replaces it, and the earlier one once loaded.
  const shownVersions = [
    historicalOnly ? undefined : document?.review.version,
    historicalDocument?.review.version,
  ].filter((version) => version !== undefined);
  const shownKey = shownVersions.join(",");
  const versionsShown = useRef(onVersionsShown);
  versionsShown.current = onVersionsShown;
  useEffect(() => {
    versionsShown.current?.(shownKey ? shownKey.split(",").map(Number) : []);
  }, [shownKey]);
  const [decisionFocus, setDecisionFocus] = useState<{
    section: string;
    id: string;
    version?: number;
  } | null>(null);
  const highlightedDecision = useRef<{ key: string; click: typeof decisionFocus } | null>(null);
  const selectSection = (id: string, decision?: string, version?: number) => {
    setDecisionFocus(decision ? { section: id, id: decision, version } : null);
    setSelection({ kind: "section", id, ...(decision ? { decision } : {}) });
  };
  const selectedDecision = selection.kind === "section" ? selection.decision : undefined;
  const selectedDecisionSection = selection.kind === "section" ? selection.id : undefined;
  useEffect(() => {
    if (!selectedDecision || !selectedDecisionSection) {
      highlightedDecision.current = null;
      return;
    }
    if (!navigationDocument) return;
    const focusedVersion = decisionFocus?.version;
    const version =
      focusedVersion !== undefined && shownKey.split(",").map(Number).includes(focusedVersion)
        ? focusedVersion
        : navigationDocument.review.version;
    const prefix =
      historicalOnly || version !== document?.review.version ? `history-v${version}-` : "";
    const targetId = `${prefix}${selectedDecisionSection}-${selectedDecision}`;
    const key = `${version}:${selectedDecisionSection}:${selectedDecision}`;
    if (
      highlightedDecision.current?.key === key &&
      highlightedDecision.current.click === decisionFocus
    )
      return;
    let cancelScroll: (() => void) | undefined;
    const frame = requestAnimationFrame(() => {
      const target = [...(reviewPane.current?.querySelectorAll<HTMLElement>("[id]") ?? [])].find(
        (element) => element.id === targetId,
      );
      if (!target) return;
      highlightedDecision.current = { key, click: decisionFocus };
      // An item can sit in a disclosure, such as a section's mitigated risks.
      for (
        let own = target.closest("details");
        own;
        own = own.parentElement?.closest("details") ?? null
      )
        own.open = true;
      const disclosure = target.querySelector("details");
      if (disclosure) disclosure.open = true;
      const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      cancelScroll = centerJump(target, reduced);
      flashJump(target, reduced);
    });
    return () => {
      cancelAnimationFrame(frame);
      cancelScroll?.();
    };
  }, [
    decisionFocus,
    selectedDecision,
    selectedDecisionSection,
    navigationDocument,
    document?.review.version,
    historicalOnly,
    shownKey,
  ]);
  /** Opens one file in the Files pane, which otherwise lists every file
   *  folded, at a line when one is given. */
  const openFile = (id: string, line: FileLineFocus = null) => {
    setDiffFocus(line);
    setSelection({ kind: "file", id });
    setFileClick({ id, at: Date.now() });
  };
  const selectFile = (file: F) => openFile(file.id);
  const actions: ReviewViewerActions = {
    select: setSelection,
    openFile: (id) => openFile(id),
  };
  // The context a host's places are given keeps its identity across renders
  // that change nothing it carries, so a host can use it in dependency arrays
  // and hand it to memoised components: its functions read the latest state
  // through a ref.
  const placeApi = useRef({
    select: setSelection,
    openFile,
    setHistory: historyView.setSelection,
    openBarTab,
    hasComments: Boolean(comments),
    bumpComments: () => setCommentsShown((count) => count + 1),
  });
  placeApi.current = {
    select: setSelection,
    openFile,
    setHistory: historyView.setSelection,
    openBarTab,
    hasComments: Boolean(comments),
    bumpComments: () => setCommentsShown((count) => count + 1),
  };
  const placeActions = useMemo(
    () => ({
      select: (next: Selection) => placeApi.current.select(next),
      openFile: (id: string, line?: FileLineFocus) => placeApi.current.openFile(id, line ?? null),
    }),
    [],
  );
  const builtInRef = useRef<ReviewPlaceContext["builtInPane"]>(() => null);
  const builtInPane = useCallback<ReviewPlaceContext["builtInPane"]>(
    (snapshot, historical, shown, files) => builtInRef.current(snapshot, historical, shown, files),
    [],
  );
  const placeGeneration = useMemo(
    () => (document ? reviewGeneration(document, header?.generation) : null),
    [document, header?.generation],
  );
  const hostContext = useMemo<ReviewPlaceContext>(
    () => ({
      selection,
      ...placeActions,
      document: navigationDocument,
      historicalDocument,
      files: filesSlot ? { count: fileList ? fileList.length : null } : null,
      historical: historyActive,
      comparing,
      version: fileVersion,
      versions,
      loadVersion,
      hunkPatches: comparing ? null : hunkPatches,
      onRetryDetails,
      contextPending,
      generation: placeGeneration,
      builtInPane,
    }),
    [
      selection,
      placeActions,
      navigationDocument,
      historicalDocument,
      filesSlot,
      fileList,
      historyActive,
      comparing,
      fileVersion,
      versions,
      loadVersion,
      hunkPatches,
      onRetryDetails,
      contextPending,
      placeGeneration,
      builtInPane,
    ],
  );
  builtInRef.current = (snapshot, historical, shown, files) =>
    renderSummaryOrSection(
      snapshot,
      historical,
      shown.kind === "section" ? shown.id : null,
      (destination) => {
        if (destination === "files" && files) setSelection(files);
        else navigateFromSummary(destination);
      },
    );
  // A selection the host owns steps only as the host says, even with no steps.
  const hostOwned = Boolean(places) && PLACE_KINDS.has(selection.kind);
  const hostSteps = places && hostOwned ? places.steps(selection, hostContext) : null;
  const hostFolds = places?.railFolded?.(selection) ?? false;
  if (railChoice && railChoice.answer !== hostFolds) setRailChoice(null);
  const railFolded =
    Boolean(places) &&
    (railChoice && railChoice.answer === hostFolds ? railChoice.folded : hostFolds);
  const chooseRail = (fold: boolean) => {
    railFocus.current = fold ? "expand" : "collapse";
    setRailChoice({ answer: hostFolds, folded: fold });
  };
  useEffect(() => {
    const target = railFocus.current;
    if (!target) return;
    railFocus.current = null;
    (target === "expand" ? expandRail : collapseRail).current?.focus();
  }, [railFolded]);
  // [ folds or unfolds the rail once wide, as ] does the side pane, leaving
  // the keys where they are; where the panes stack it opens or closes the
  // rail's sheet.
  const railFoldKey = useRef<() => boolean>(() => false);
  railFoldKey.current = () => {
    if (!isWide(workspace.current)) setSheet((current) => (current === "rail" ? null : "rail"));
    else if (places) setRailChoice({ answer: hostFolds, folded: !railFolded });
    // Without places the rail never folds, so the key is left alone.
    else return false;
    return true;
  };
  useEffect(() => {
    const toggle = (event: KeyboardEvent) => {
      if (
        event.key !== "[" ||
        event.defaultPrevented ||
        event.ctrlKey ||
        event.metaKey ||
        event.altKey ||
        event.isComposing ||
        window.document.querySelector("dialog[open]")
      )
        return;
      if (
        event.target instanceof HTMLElement &&
        event.target.closest('input, textarea, select, [contenteditable], [role="textbox"]')
      )
        return;
      if (railFoldKey.current()) event.preventDefault();
    };
    window.document.addEventListener("keydown", toggle);
    return () => window.document.removeEventListener("keydown", toggle);
  }, []);
  /** The Summary's "view all" links: each opens the pane the rail row of the
   *  same name would; Team unfolds the side pane and puts the cursor in its
   *  text box. */
  const navigateFromSummary = (destination: SummaryDestination) => {
    if (destination === "team") {
      if (!conversation) return;
      openBarTab("chat");
      setComposerFocus((value) => value + 1);
      return;
    }
    if (destination === "files") {
      setFolded((current) => ({ ...current, files: false }));
      setSelection({ kind: "files" });
      return;
    }
    if (destination === "sessions" && !sessions) return;
    setFolded((current) => ({ ...current, [destination]: false }));
    setSelection({ kind: destination });
  };
  const selectGroup = (kind: "changes" | "risks", expanded: boolean) => {
    setFolded((current) => ({ ...current, [kind]: !expanded }));
    setSelection({ kind });
  };
  // A risk is read inside its own section, so both the side pane and the
  // section's aside follow that section while the risk is open.
  const sectionId =
    hostSteps?.sectionId ??
    (selection.kind === "section"
      ? selection.id
      : selection.kind === "risk"
        ? selection.section
        : null);
  const viewedId = sections.some((section) => section.id === sectionId) ? sectionId : null;
  const selected = sections.find((section) => section.id === viewedId);
  // Named straight from the sections of either compared document, whatever
  // its tier or state: the rail and the triage lists filter, but a link can
  // name any risk the pane will render, and its label and the side pane's
  // context have to say so too.
  const riskNamed = (from: ReviewDocument | null): TriageRisk | undefined => {
    if (selection.kind !== "risk" || !from) return undefined;
    const section = from.sections.find((item) => item.id === selection.section);
    const risk = section?.risks.find((item) => item.id === selection.id);
    return section && risk
      ? {
          ...risk,
          section: section.id,
          sectionTitle: section.title,
          sectionState: sectionBadgeState(section.derived.state, from.review),
        }
      : undefined;
  };
  const selectedRisk = riskNamed(navigationDocument) ?? riskNamed(historicalDocument);
  const riskFocusKey = selectedRisk ? `${selectedRisk.section}-${selectedRisk.id}` : null;
  useEffect(() => {
    if (!riskFocusKey) return;
    let cancelScroll: (() => void) | undefined;
    const frame = requestAnimationFrame(() => {
      const target = [...(reviewPane.current?.querySelectorAll<HTMLElement>("[id]") ?? [])].find(
        (element) => element.id.endsWith(riskFocusKey),
      );
      if (!target) return;
      const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      cancelScroll = centerJump(target, reduced);
      flashJump(target, reduced);
    });
    return () => {
      cancelAnimationFrame(frame);
      cancelScroll?.();
    };
  }, [riskFocusKey]);

  const sectionAside =
    !historyView.selection && viewedId && renderSectionAside ? renderSectionAside(viewedId) : null;
  const sectionRead = (id: string) => checks?.sectionRead(id) ?? false;
  const sectionCheck = (id: string, label: string) =>
    historyView.selection || !checks ? null : checks.renderSection({ id, label });
  const changesRead = currentSections.filter((section) => sectionRead(section.id)).length;
  const tracked = Boolean(checks) && !historyView.selection;
  const paneLabel = hostSteps
    ? hostSteps.label
    : selection.kind === "changes" || selection.kind === "risks"
      ? "Changes"
      : selection.kind === "sessions" || selection.kind === "session"
        ? "Sessions"
        : selectedCommit
          ? `Commit: ${selectedCommit.label}`
          : selection.kind === "commits" || selection.kind === "commit"
            ? "Commits"
            : selectedIssue
              ? `Issue: ${selectedIssue.label}`
              : selection.kind === "issues" || selection.kind === "issue"
                ? "Linked issues"
                : selection.kind === "decisions"
                  ? "Decisions"
                  : filesSelected
                    ? "Files changed"
                    : (selected?.label ?? "Summary");
  // What the pane's arrival is keyed on: the place, not the data behind it.
  const selectionKey = JSON.stringify(selection);
  // Every file shares one pane, which scrolls its own cards into view.
  // An item of a tile is an anchor inside its pane, and a host's view of a
  // section is a tab inside it, so moving between items or views keeps the
  // pane, its scroll, its state and the keys.
  const hostPaneKey = hostOwned ? (places?.paneKey?.(selection, hostContext) ?? null) : null;
  const paneKey = filesSelected
    ? "files"
    : hostPaneKey !== null
      ? hostPaneKey
      : selection.kind === "tile"
        ? JSON.stringify({ kind: "tile", id: selection.id })
        : selection.kind === "section"
          ? JSON.stringify({ ...selection, view: undefined })
          : selectionKey;
  // A new place starts at its top. The pane shares the page's scroll, so
  // one read far down would otherwise open the next part way through; the
  // page only moves when the pane's top has gone under the bar. Where the
  // panes stack, that bar is the navigator's, and the pane lands under it.
  useEffect(() => {
    const pane = reviewPane.current;
    if (!paneKey || !pane) return;
    const bar = navigator.current;
    const top = pane.getBoundingClientRect().top;
    // No offset parent: the bar is not displayed, as once wide.
    if (bar?.offsetParent) {
      const below = bar.getBoundingClientRect().bottom;
      if (top < below) scrollerOf(pane).scrollBy({ top: top - below });
    } else if (top < REVIEW_BAR_PX) pane.scrollIntoView({ block: "start" });
  }, [paneKey]);
  // A sheet has done its job once the reader has gone somewhere, including
  // a file already selected and picked again, or a link out of the side pane.
  useEffect(() => setSheet(null), [selectionKey, fileClick]);
  const closeSheet = () => setSheet(null);
  // A sheet only exists while the panes stack; one left open as the page
  // widens past it, by the window or by a host's sidebar folding, would leave
  // the page behind it inert beside the column it has become. The page says
  // which layout it has as `data-review-wide`, for a host's own CSS (its
  // scroll padding, which counts the navigator bar only while it shows).
  useEffect(() => {
    const page = workspace.current?.closest("[data-review-page]");
    if (!page) return;
    const resized = new ResizeObserver(() => {
      const wide = isWide(page);
      page.toggleAttribute("data-review-wide", wide);
      if (wide) setSheet(null);
    });
    resized.observe(page);
    return () => resized.disconnect();
  }, [workspace]);
  useEffect(() => {
    if (!sheet) return;
    const pane = sheet === "rail" ? railPane.current : conversationPane.current;
    if (!pane) return;
    // A modal in all but name: everything but the sheet and its scrim is
    // inert while it is open, so neither a keyboard nor a screen reader can
    // reach the page it covers. The sheet stays where it is in the document
    // (once wide the same element is a column), so rather than a dialog, each
    // of its ancestors' other children is made inert, and only those this
    // sheet made inert are released.
    const keep = new Set<Element | null>([pane, scrim.current]);
    const made: Element[] = [];
    // Only while it covers the page: an element styled as the column has
    // nothing over which to be modal.
    if (getComputedStyle(pane).position === "fixed") {
      for (let node: Element | null = pane; node?.parentElement; node = node.parentElement) {
        for (const sibling of node.parentElement.children) {
          if (sibling === node || keep.has(sibling) || sibling.hasAttribute("inert")) continue;
          sibling.setAttribute("inert", "");
          made.push(sibling);
        }
        if (node.parentElement === window.document.body) break;
      }
    }
    // Start on the row being read, or the tab on show, unless something in
    // the sheet already asked for the focus (the composer, for "Discuss"),
    // or the host's content asks for it once shown (`data-autofocus`).
    if (!pane.contains(window.document.activeElement)) {
      const start = pane.querySelector<HTMLElement>(
        sheet === "rail"
          ? '[aria-pressed="true"][aria-controls~="review-section"]'
          : '[role="tab"][aria-selected="true"]',
      );
      const first = pane.querySelector<HTMLElement>(SHOWN_AUTOFOCUS) ?? start;
      first?.focus({ preventScroll: true });
      first?.scrollIntoView({ block: "nearest" });
    }
    // The navigator bar's button, or without the bar, the host's in the pane.
    const opener = (navigator.current ?? reviewPane.current)?.querySelector<HTMLElement>(
      `[aria-controls="review-${sheet}"]`,
    );
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setSheet(null);
    };
    window.document.addEventListener("keydown", onKeyDown);
    return () => {
      window.document.removeEventListener("keydown", onKeyDown);
      for (const element of made) element.removeAttribute("inert");
      // However it closed (Escape, the scrim, a place picked in it), focus
      // left in the hidden sheet goes back to the bar button that opened it.
      const active = window.document.activeElement;
      if (!active || active === window.document.body || pane.contains(active)) opener?.focus();
    };
  }, [sheet]);
  // The Comments tab a host revealed gives the keys to what it asks for,
  // such as a comment box, once the side pane is drawn: a box mounted while
  // the pane was folded or its sheet closed could not take them itself.
  useEffect(() => {
    if (!commentsShown) return;
    conversationPane.current
      ?.querySelector<HTMLElement>(SHOWN_AUTOFOCUS)
      ?.focus({ preventScroll: true });
  }, [commentsShown]);
  // Reading order, for the navigator's previous and next: the Summary, then
  // each section as the rail lists it. A risk is read inside its section, and
  // the Changes overview sits between the Summary and the
  // first section; the other groups are places to look things up, not steps.
  const steps: (ReviewStep & { key: string })[] = [
    {
      key: "summary",
      label: conversation ? "Summary / General" : "Summary",
      go: () => setSelection({ kind: "summary" }),
    },
    ...visibleSections.map((section) => ({
      key: section.id,
      label: section.label,
      go: () => selectSection(section.id),
    })),
  ];
  const stepAt =
    selection.kind === "summary"
      ? 0
      : selection.kind === "changes" || selection.kind === "risks"
        ? 0.5
        : viewedId
          ? steps.findIndex((step) => step.key === viewedId)
          : -1;
  const previousStep = hostOwned
    ? (hostSteps?.previous ?? null)
    : stepAt < 0
      ? null
      : (steps[Math.ceil(stepAt) - 1] ?? null);
  const nextStep = hostOwned
    ? (hostSteps?.next ?? null)
    : stepAt < 0
      ? null
      : (steps[Math.floor(stepAt) + 1] ?? null);
  // The blocks of the place being read (its attention, each behavior, risk
  // or finding, a commit's or a session's card), which the keys move through:
  // the next one is brought into view, marked and given the focus. A new place
  // is drawn afresh, so it starts again from its first block.
  const blockStep = (direction: 1 | -1): ReviewStep => ({
    label: direction > 0 ? "Next item" : "Previous item",
    go: () => {
      const blocks = [
        // In a session's transcript, its prompts and the agent's replies, as
        // the transcript's own keys move through them.
        ...(reviewPane.current?.querySelectorAll<HTMLElement>(
          '[data-review-block], [data-message="human"], [data-agent-text]:not([data-agent-text="progress"])',
        ) ?? []),
        // A block holding blocks of its own (a session's card of decisions)
        // is not a stop: the keys go through what it holds.
      ].filter(
        (block) =>
          block.getClientRects().length > 0 &&
          !block.querySelector('[data-review-block], [data-message="human"], [data-agent-text]'),
      );
      const marked = blocks.findIndex((block) => block.hasAttribute("data-review-block-active"));
      // A part of a long place the host just took the reader to (a section,
      // by its rail row or the section keys) is where the keys go on from,
      // whatever they marked before: j to its first block, k to the one
      // above it. The host marks it with `data-review-keys-from`, which the
      // first key uses up.
      const from =
        reviewPane.current?.querySelector<HTMLElement>("[data-review-keys-from]") ?? null;
      const start = from ? blocks.findIndex((block) => from.contains(block)) : -1;
      from?.removeAttribute("data-review-keys-from");
      if (blocks.length === 0 || (marked < 0 && direction < 0 && start < 0)) return;
      // On a long place the reader may have scrolled away from the block the
      // keys are on, or never marked one: the keys then go on from what is in
      // sight, j to the first block that starts in it, k to the one above. A
      // block marked a moment ago may still be on its way into sight.
      const sight = sightOf(reviewPane.current);
      const markedBox = marked < 0 ? null : blocks[marked]!.getBoundingClientRect();
      const settled =
        marked >= 0 && performance.now() - (markedAt.get(blocks[marked]!) ?? 0) > MARK_SETTLES_MS;
      let at = marked;
      if (start >= 0) at = direction > 0 ? start - 1 : start;
      else if (
        !markedBox ||
        (settled &&
          laidOut(markedBox) &&
          (markedBox.bottom <= sight.top || markedBox.top >= sight.bottom))
      ) {
        const below = blocks.findIndex((block) => {
          const box = block.getBoundingClientRect();
          return laidOut(box) && box.top >= sight.top - 1;
        });
        if (markedBox || below > 0) {
          const first = below < 0 ? blocks.length : below;
          at = direction > 0 ? first - 1 : first;
        }
      }
      const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? true;
      // A block taller than the pane (a long file's diff) is read through
      // before the keys leave it.
      if (
        start < 0 &&
        at >= 0 &&
        at === marked &&
        readThrough(blocks[at]!, direction > 0, !reduced)
      )
        return;
      const target = blocks[Math.max(0, Math.min(blocks.length - 1, at + direction))]!;
      for (const block of blocks) block.removeAttribute("data-review-block-active");
      target.setAttribute("data-review-block-active", "");
      markedAt.set(target, performance.now());
      if (!target.hasAttribute("tabindex")) target.tabIndex = -1;
      target.focus({ preventScroll: true });
      // The first block goes back to the top, so the review's header shows.
      if (target === blocks[0]) return scrollToTop(target);
      target.scrollIntoView?.({ block: "nearest", behavior: reduced ? "auto" : "smooth" });
    },
  });
  // The rail's rows in the order it shows them, for the host's section keys
  // (Shift+J and Shift+K in the app): a folded group is one row, an open one
  // is followed by each of its rows. Without a rail, the host's places alone.
  const railRows: (ReviewStep & { key: string })[] = [
    ...(places
      ? places.railRows(hostContext)
      : [
          { key: "summary", label: "Summary", go: () => setSelection({ kind: "summary" }) },
          { key: "changes", label: "Changes", go: () => setSelection({ kind: "changes" }) },
          ...(open.changes
            ? visibleSections.map((section) => ({
                key: `section:${section.id}`,
                label: section.label,
                go: () => selectSection(section.id),
              }))
            : []),
        ]),
    ...(filesSlot && !comparing && !places?.ownFiles
      ? [
          { key: "files", label: "Files changed", go: () => setSelection({ kind: "files" }) },
          ...(open.files
            ? (fileList ?? []).map((file) => ({
                key: `file:${file.id}`,
                label: file.path,
                go: () => openFile(file.id),
              }))
            : []),
        ]
      : []),
    ...(decisions
      ? [{ key: "decisions", label: "Decisions", go: () => setSelection({ kind: "decisions" }) }]
      : []),
    ...(sessionState
      ? [
          { key: "sessions", label: "Sessions", go: () => setSelection({ kind: "sessions" }) },
          ...(open.sessions && !flat
            ? listedItems(sessionState).map((item) => ({
                key: `session:${item.id}`,
                label: item.label,
                go: () => setSelection({ kind: "session", id: item.id }),
              }))
            : []),
        ]
      : []),
    ...(commitState
      ? [
          { key: "commits", label: "Commits", go: () => setSelection({ kind: "commits" }) },
          ...(open.commits && !flat
            ? listedItems(commitState).map((item) => ({
                key: `commit:${item.id}`,
                label: item.label,
                go: () => setSelection({ kind: "commit", id: item.id }),
              }))
            : []),
        ]
      : []),
    ...(issueState
      ? [
          { key: "issues", label: "Linked issues", go: () => setSelection({ kind: "issues" }) },
          // Few, and the reason to look, so listed even in a flat rail.
          ...(open.issues || flat
            ? listedItems(issueState).map((item) => ({
                key: `issue:${item.id}`,
                label: item.label,
                go: () => setSelection({ kind: "issue", id: item.id }),
              }))
            : []),
        ]
      : []),
  ];
  const railKey = hostSteps
    ? hostSteps.railKey
    : selection.kind === "summary"
      ? "summary"
      : selection.kind === "changes" || selection.kind === "risks"
        ? "changes"
        : (selection.kind === "section" || selection.kind === "risk") && viewedId
          ? `section:${viewedId}`
          : selection.kind === "file"
            ? `file:${selection.id}`
            : selection.kind === "session"
              ? flat
                ? "sessions"
                : `session:${selection.id}`
              : selection.kind === "commit"
                ? flat
                  ? "commits"
                  : `commit:${selectedCommit?.id ?? selection.id}`
                : selection.kind === "issue"
                  ? `issue:${selection.id}`
                  : selection.kind;
  const railAt = railRows.findIndex((row) => row.key === railKey);
  // Space on a selected group opens or closes it in the rail.
  const foldable =
    hostSteps || flat
      ? null
      : selection.kind === "changes" ||
          selection.kind === "files" ||
          selection.kind === "sessions" ||
          selection.kind === "commits" ||
          selection.kind === "issues"
        ? selection.kind
        : null;
  // The rail's step back to its first row starts that place from the page's
  // top, with the review's header, rather than just under the bar; on the
  // first row already, the step back goes to the top too.
  const fromTop = (step: ReviewStep): ReviewStep => ({
    ...step,
    go: () => {
      scrollToTop(reviewPane.current);
      step.go();
    },
  });
  if (stepsRef)
    stepsRef.current = {
      previous: previousStep,
      next: nextStep,
      item: hostSteps?.item ?? { previous: blockStep(-1), next: blockStep(1) },
      rail: {
        previous:
          railAt === 0 || railAt === 1
            ? fromTop(railRows[0]!)
            : railAt > 0
              ? railRows[railAt - 1]!
              : null,
        next: railAt >= 0 ? (railRows[railAt + 1] ?? null) : null,
      },
      toggleGroup: hostSteps
        ? hostSteps.toggleGroup
        : foldable
          ? () => setFolded((current) => ({ ...current, [foldable]: !current[foldable] }))
          : undefined,
    };
  const navigatorIcon = hostSteps
    ? hostSteps.icon
    : selection.kind === "risk" || selection.kind === "risks"
      ? RiskIcon
      : selection.kind === "section" || selection.kind === "changes"
        ? SectionIcon
        : filesSelected
          ? FilesIcon
          : selection.kind === "sessions" || selection.kind === "session"
            ? SessionsIcon
            : selection.kind === "commits" || selection.kind === "commit"
              ? CommitIcon
              : selection.kind === "issues" || selection.kind === "issue"
                ? IssueIcon
                : selection.kind === "decisions"
                  ? LightbulbIcon
                  : SummaryIcon;
  const sectionIndex =
    viewedId && !hostSteps ? visibleSections.findIndex((section) => section.id === viewedId) : -1;
  const findFile = useMemo(() => (fileList ? firstByPath(fileList) : () => undefined), [fileList]);
  const revealLine = (path: string, side: "LEFT" | "RIGHT", line: number) => {
    const file = findFile(path);
    if (!file) return;
    openFile(file.id, { side, line });
  };
  // Every code link in the panes opens the file here, at its line, rather
  // than leaving for GitHub. A path this pull request does not change has no
  // file view, and its link keeps going to GitHub.
  const reviewFiles = fileList
    ? {
        has: (path: string) => Boolean(findFile(path)),
        open: (path: string, line?: number) => {
          const file = findFile(path);
          if (!file) return false;
          // Unfold the rail's files so the one opened shows where it sits.
          setFolded((current) => ({ ...current, files: false }));
          openFile(file.id, line ? { side: "RIGHT", line } : null);
          return true;
        },
      }
    : null;
  // A commit the Commits group lists is selected there; the host opens the
  // description and other pull requests; anything else keeps its link.
  const listedCommit = (sha: string) =>
    commitState?.status === "ready"
      ? commitState.items.find((item) => item.id.startsWith(sha) || sha.startsWith(item.id))
      : undefined;
  const reviewSources: ReviewSources = {
    opens: (anchor) =>
      anchor.type === "prompt"
        ? Boolean(sessions)
        : anchor.type === "commit"
          ? Boolean(listedCommit(anchor.sha))
          : Boolean(openSource) && (anchor.type === "pr_body" || anchor.type === "pr"),
    open: (anchor, resolved) => {
      if (anchor.type === "prompt" && sessions) {
        setSessionFocus({ session: anchor.session, turn: anchor.index });
        setFolded((current) => ({ ...current, sessions: false }));
        setSelection({ kind: "session", id: anchor.session });
        return true;
      }
      if (anchor.type === "commit") {
        const item = listedCommit(anchor.sha);
        if (!item) return false;
        setSelection({ kind: "commit", id: item.id });
        return true;
      }
      return openSource?.(anchor, resolved) ?? false;
    },
    openRepositoryFile,
  };
  // What a chip for an item or a session in the review's prose opens.
  // A host's places can send such a chip to a place of their own.
  const hostJump = (id: string, item: string | undefined, version?: number) => {
    const target = places?.jump?.(id, item);
    if (!target) return selectSection(id, item, version);
    setDecisionFocus(null);
    setSelection(target);
  };
  const reviewJump: ReviewJump = {
    item: places?.jump ? hostJump : selectSection,
    session: sessions
      ? (id) => {
          setFolded((current) => ({ ...current, sessions: false }));
          setSelection({ kind: "session", id });
        }
      : undefined,
  };
  // The document the Details and Activity tabs describe: the version being
  // read, or the current one while two are compared.
  const barHistorical = historicalOnly;
  const live = <D extends ReviewEvidence>(shown: D): D =>
    liveThreads ? withLiveThreads(shown, liveThreads(shown)) : shown;
  const barDocument =
    navigationDocument && !barHistorical ? live(navigationDocument) : navigationDocument;
  const barChecks = barDocument && detailsChecks ? detailsChecks(barDocument) : null;
  // CI leads the Activity tab, with the review threads: what still needs the
  // author. Without that tab it stays at the head of Details.
  // Facts stand in for a document only while there is none.
  const barFacts = barDocument || !facts ? null : live(facts);
  const checksFailing = barChecks
    ? barChecks.failing
    : Boolean(
        (barDocument && checkStatus(barDocument).state === "failing") ||
          (barFacts && checkStatus(barFacts).state === "failing"),
      );
  const listedMembers = barDocument && activityMembers ? activityMembers(barDocument) : undefined;
  const barMembers =
    listedMembers && liveThreads && !barHistorical
      ? {
          ...listedMembers,
          members: listedMembers.members.map((member) => ({
            ...member,
            document: live(member.document),
          })),
        }
      : listedMembers;
  const threadsOpen = (
    barMembers
      ? barMembers.members.map((member) => member.document)
      : barDocument
        ? [barDocument]
        : barFacts
          ? [barFacts]
          : []
  ).some((shown) => (reviewThreadStatus(shown)?.open.length ?? 0) > 0);
  const barTabs: {
    value: ConversationTab;
    label: string;
    icon: ReactNode;
    tone?: "critical" | "caution";
  }[] = [
    ...(conversation ? [{ value: "chat" as const, label: "Chat", icon: <TeamChatIcon /> }] : []),
    {
      value: "details",
      label: "Details",
      icon: <ChecksIcon />,
      tone: hideActivity && checksFailing ? "critical" : undefined,
    },
    ...(hideActivity
      ? []
      : [
          {
            value: "activity" as const,
            label: "Activity",
            icon: <SessionsIcon />,
            // Failing CI or a thread nobody resolved is worth flagging from
            // another tab.
            tone: checksFailing || threadsOpen ? ("critical" as const) : undefined,
          },
        ]),
    ...(comments
      ? [
          {
            value: "comments" as const,
            label: "Comments",
            icon: <CommentsIcon />,
            // Comments not yet sent are worth flagging from another tab.
            tone: comments.count ? ("caution" as const) : undefined,
          },
        ]
      : []),
  ];
  // What the tabs' dots flag, in words for the bar's button while the panes stack.
  const barAlert =
    [
      checksFailing ? "CI checks failing" : null,
      !hideActivity && threadsOpen ? "review threads unresolved" : null,
    ]
      .filter(Boolean)
      .join(", ") || null;
  // While the side pane has the keys, h and l move between its tabs, and Esc
  // gives the keys back to the review.
  // Listened for on the pane itself, before the host's own keys on window.
  const asideKey = useRef<(event: KeyboardEvent) => void>(() => {});
  asideKey.current = (event) => {
    if (
      event.defaultPrevented ||
      event.ctrlKey ||
      event.metaKey ||
      event.altKey ||
      event.isComposing ||
      !(event.target instanceof HTMLElement) ||
      event.target.closest(
        'input, textarea, select, [contenteditable], [role="textbox"], [role="menu"]',
      )
    )
      return;
    if (event.key === "Escape") {
      event.target.blur();
      return;
    }
    if (event.key !== "h" && event.key !== "l") return;
    const index = barTabs.findIndex((tab) => tab.value === barTab);
    const next = barTabs[(index + (event.key === "l" ? 1 : barTabs.length - 1)) % barTabs.length];
    if (!next) return;
    event.preventDefault();
    setBarTab(next.value);
    // A tab with the keys hands them to the next, as the arrows do.
    if (event.target.getAttribute("role") === "tab")
      window.document.getElementById(tabIds("conversation", next.value).tab)?.focus();
  };
  useEffect(() => {
    const pane = conversationPane.current;
    if (!pane) return;
    const onKeyDown = (event: KeyboardEvent) => asideKey.current(event);
    pane.addEventListener("keydown", onKeyDown);
    return () => pane.removeEventListener("keydown", onKeyDown);
  }, []);
  const asideLabel = conversation ? "Conversation" : "Details";
  // The tabs and the fold share the pane's first line, the fold leading (at
  // the end it read as a step to the next tab); folding only exists once wide, where the panes sit side by side. While they stack the pane is a sheet, and
  // the line ends with the way to close it.
  const barHeader = (
    <div className="mb-4 flex flex-none items-end">
      <span className="box-content hidden h-9 flex-none items-center border-b border-subtle pr-1 wide:flex">
        <IconButton
          label={conversation ? "Collapse conversation" : "Collapse side pane"}
          title={`Collapse side pane (${sidePaneLabel})`}
          aria-keyshortcuts={sidePaneKey}
          onClick={() => chooseAside(true)}
        >
          <ChevronRightIcon />
        </IconButton>
      </span>
      <SegmentedControl
        label={conversation ? "Conversation pane" : "Side pane"}
        variant="tabs"
        tablist="conversation"
        value={barTab}
        onChange={setBarTab}
        items={barTabs}
        className="min-w-0 flex-1"
      />
      <span className="box-content flex h-9 flex-none items-center border-b border-subtle wide:hidden">
        <CloseButton
          label={`Close ${asideLabel.toLowerCase()}`}
          className="h-9 w-9"
          onClick={closeSheet}
        />
      </span>
    </div>
  );
  const barPlaceholder = asidePlaceholder ?? (
    <Empty title="Nothing here yet">This pane fills in once the pull request has a review.</Empty>
  );
  const historicalNote =
    barHistorical && barDocument ? (
      <p className="mb-4 text-xs text-tertiary">As of review v{barDocument.review.version}</p>
    ) : null;
  const conversationContext: ReviewConversationContext = {
    document: navigationDocument,
    sectionId,
    viewedSectionId: viewedId,
    riskId: selectedRisk?.id,
    historical: Boolean(historyView.selection),
    version: fileVersion,
    revealLine,
  };

  // The panes' columns: the rail, the review pane, and the side pane or the
  // strip it folds to.
  // Whole class names, so the stylesheet's scan finds each of them.
  const columns = railFolded
    ? chatCollapsed
      ? "wide:grid-cols-[3rem_minmax(0,1fr)_3rem]"
      : "wide:grid-cols-[3rem_minmax(0,1fr)_10px_var(--conversation-width)]"
    : chatCollapsed
      ? "wide:grid-cols-[var(--rail-width)_minmax(0,1fr)_3rem]"
      : "wide:grid-cols-[var(--rail-width)_minmax(0,1fr)_10px_var(--conversation-width)]";
  const columnStyle = {
    "--rail-width": `${rail.width}px`,
    "--conversation-width": `${split.width}px`,
  } as CSSProperties;
  const fileProgress =
    !comparing && fileList && filesSlot?.tracksViewed !== false
      ? { done: fileList.filter((file) => file.viewed).length, total: fileList.length }
      : undefined;
  // The side pane, for the button in the navigator bar that opens its sheet.
  const asideButton = {
    label: asideLabel,
    alert: barAlert,
    expanded: asideOpen,
    onOpen: () => setSheet("aside"),
  };

  return (
    <ReviewFilesProvider files={reviewFiles}>
      <ReviewSourcesProvider sources={reviewSources}>
        <ReviewHunksProvider document={navigationDocument} historical={historicalDocument}>
          <ReviewJumpContext.Provider value={reviewJump}>
            <div className="flex min-h-0 flex-1 flex-col gap-3">
              {/* Version selection, generation status and evidence age share one row.
          A review without history shows its version without a menu. */}
              {document && (versions.length > 0 || historyView.selection || header?.beside) ? (
                <HistoryToolbar
                  currentVersion={document.review.version}
                  currentLabel={`Review v${document.review.version} · ${reviewGeneration(document, header?.generation).state === "current" ? "Current" : "Latest"}`}
                  versions={versions}
                  notes={versionNotes}
                  view={historyView}
                  actions={header?.versionActions}
                  status={
                    <ReviewFreshness
                      document={document}
                      generation={header?.generation}
                      facts={header?.heading ? undefined : header?.pullRequest}
                    />
                  }
                >
                  {changes && (
                    <span className="text-base text-secondary">
                      {pluralize("new section", changes.sections.size, true)} ·{" "}
                      {pluralize("new risk", changes.risks.size, true)} since v
                      {historyView.selection?.version}
                    </span>
                  )}
                  {header?.beside ? (
                    // It takes the rest of the row, so a host can set its actions
                    // at the row's end, apart from the version and its status.
                    <div className="min-w-0 basis-full sm:flex-1 sm:basis-auto">
                      {header.beside}
                    </div>
                  ) : null}
                </HistoryToolbar>
              ) : document ? (
                <div className="flex items-center gap-3 text-base text-tertiary">
                  <span>
                    Review v{document.review.version}
                    {reviewGeneration(document, header?.generation).state === "current"
                      ? " · Current"
                      : ""}
                  </span>
                  <ReviewFreshness
                    document={document}
                    generation={header?.generation}
                    facts={header?.heading ? undefined : header?.pullRequest}
                  />
                </div>
              ) : header?.beside ? (
                <div className="min-w-0">{header.beside}</div>
              ) : null}
              {/* One ruled rectangle divided by hairlines rather than three floating
          cards: the rail, the pane and the side pane are one workspace, and
          the lines between them are where the reader's eye already draws them. */}
              {/* The pane scrolls with the page; the rail and the side pane stick
          under the head's bar and keep their own scroll. The rail is as tall
          as the window under the bar whether or not the head still shows:
          sized to what is left below the head, it would overflow only until
          the head scrolled away, take the wheel for itself, and change its
          range under the gesture as the page moved. The side pane follows
          the visible height instead, so its composer stays on screen. */}
              <div
                ref={workspace}
                style={columnStyle}
                className={cn(
                  // Edge to edge on a phone: the gutter, this frame and each pane's
                  // own padding would otherwise stack up to a tenth of the width.
                  // Stacked, the one column is the window's width: an `auto` track
                  // would grow to the bar's untruncated title and widen the page.
                  "-mx-4 grid flex-1 grid-cols-[minmax(0,1fr)] items-start border-y border-default bg-surface-card sm:mx-0 sm:border-x wide:items-stretch",
                  columns,
                )}
              >
                <ReviewNavigator
                  ref={navigator}
                  label={paneLabel}
                  icon={navigatorIcon}
                  position={
                    hostSteps
                      ? hostSteps.position
                      : sectionIndex >= 0
                        ? `${sectionIndex + 1} of ${visibleSections.length}`
                        : undefined
                  }
                  check={
                    hostSteps
                      ? (hostSteps.check ?? null)
                      : selected && !selected.stale
                        ? sectionCheck(selected.id, selected.label)
                        : null
                  }
                  previous={previousStep}
                  next={nextStep}
                  expanded={sheetOpen}
                  onOpen={() => setSheet("rail")}
                  aside={asideButton}
                />
                {/* A button rather than a div: dismissing a sheet by tapping beside
            it is a real control, as the application drawer's is. */}
                {sheet ? (
                  <button
                    ref={scrim}
                    type="button"
                    aria-label={sheetOpen ? "Close sections" : `Close ${asideLabel.toLowerCase()}`}
                    onClick={closeSheet}
                    className="fixed inset-0 z-(--z-sheet) bg-surface-scrim wide:hidden"
                  />
                ) : null}
                <nav
                  ref={railPane}
                  id="review-rail"
                  aria-label="Review sections"
                  // While the panes stack, a sheet from the bottom of the window, `hidden` while
                  // closed so its rows leave the tab order with it; once wide the
                  // column beside the pane, under the head's bar.
                  className={cn(
                    "fixed inset-x-0 bottom-0 z-(--z-sheet) max-h-[80dvh] min-w-0 overflow-x-hidden overflow-y-auto border-t border-default bg-surface-card px-4 pt-4 pb-[max(1rem,env(safe-area-inset-bottom))] shadow-overlay",
                    "wide:sticky wide:inset-x-auto wide:top-12 wide:bottom-auto wide:z-auto wide:h-(--review-visible) wide:max-h-none wide:self-start wide:border-t-0 wide:bg-transparent wide:shadow-none",
                    railFolded
                      ? "wide:flex wide:flex-col wide:items-center wide:px-0 wide:py-2"
                      : "wide:block wide:p-4",
                    sheetOpen ? "block" : "hidden",
                  )}
                >
                  {/* Folded to a strip, once wide: a way back. Where the panes
                stack the rail is a sheet, and keeps its rows. */}
                  {railFolded ? (
                    <IconButton
                      ref={expandRail}
                      label="Expand sections"
                      title="Expand sections ([)"
                      aria-keyshortcuts="["
                      aria-expanded={false}
                      aria-controls="review-rail"
                      className="hidden h-9 w-9 text-secondary wide:flex"
                      onClick={() => chooseRail(false)}
                    >
                      <ChevronRightIcon />
                    </IconButton>
                  ) : null}
                  <RailBody fold={places ? railFolded : undefined}>
                    <div className="absolute top-1 right-2 wide:hidden">
                      <CloseButton
                        label="Close sections"
                        className="h-10 w-10"
                        onClick={closeSheet}
                      />
                    </div>
                    {places ? (
                      // Held at the rail's top as its rows scroll, on the
                      // workspace's colour, so the way to fold it never scrolls away.
                      <div className="hidden justify-end wide:sticky wide:-top-4 wide:z-1 wide:-mx-4 wide:-mt-4 wide:flex wide:bg-surface-card wide:px-4 wide:pt-4 wide:pb-1">
                        <IconButton
                          ref={collapseRail}
                          label="Collapse sections"
                          title="Collapse sections ([)"
                          aria-keyshortcuts="["
                          aria-expanded
                          aria-controls="review-rail"
                          className="h-8 w-8 text-secondary"
                          onClick={() => chooseRail(true)}
                        >
                          <ChevronLeftIcon />
                        </IconButton>
                      </div>
                    ) : null}
                    <SideNavGroup label="Review">
                      {places ? (
                        <>
                          {places.renderRail?.(hostContext)}
                          {checks?.notice && !historyView.selection ? checks.notice : null}
                        </>
                      ) : (
                        <>
                          <SideNavButton
                            label={conversation ? "Summary / General" : "Summary"}
                            icon={SummaryIcon}
                            tint="accent"
                            active={selection.kind === "summary"}
                            controls="review-section"
                            onSelect={() => setSelection({ kind: "summary" })}
                          />

                          {checks?.notice && !historyView.selection ? checks.notice : null}
                          <SideNavDisclosure
                            label="Changes"
                            icon={SectionIcon}
                            tint="accent"
                            expanded={open.changes}
                            active={selection.kind === "changes"}
                            count={currentSections.length}
                            // The count is about the rows in front of the reader, whatever
                            // supplied them: without a document those are the sections the
                            // host knows, and reading one of those is progress through the
                            // rail as it stands.
                            progress={
                              tracked && currentSections.length > 0 && !checks?.hideSectionProgress
                                ? `${changesRead} of ${currentSections.length}`
                                : undefined
                            }
                            read={
                              tracked
                                ? { done: changesRead, total: currentSections.length }
                                : undefined
                            }
                            list="review-changes"
                            controls="review-section"
                            onSelect={(expanded) => selectGroup("changes", expanded)}
                          />
                          {open.changes && (
                            <SideNavNest id="review-changes">
                              {visibleSections.length === 0 ? (
                                <RailNote>
                                  {obsoleteCount > 0 ? "No current changes." : "No sections yet."}
                                </RailNote>
                              ) : (
                                visibleSections.map((section) => (
                                  <div
                                    key={section.id}
                                    className={cn(
                                      "flex min-w-0 items-center gap-1 rounded-sm transition-colors duration-300",
                                      section.stale && "opacity-60 grayscale",
                                      section.done && !section.stale && "opacity-60",
                                      !section.stale &&
                                        sectionRead(section.id) &&
                                        "bg-status-positive-bg/60",
                                    )}
                                  >
                                    <div className="min-w-0 flex-1">
                                      {/* Section titles are sentences: the row drops the
                              glyph its Changes parent already shows and takes
                              a second line, so the title reads rather than
                              stopping after two words. */}
                                      <SideNavButton
                                        label={section.label}
                                        wrap
                                        depth={1}
                                        active={
                                          (selection.kind === "section" ||
                                            selection.kind === "risk") &&
                                          viewedId === section.id
                                        }
                                        controls="review-section"
                                        description={
                                          section.score === undefined
                                            ? undefined
                                            : `Review score ${section.score} of 5: ${RISK_SCORE_MEANING[section.score]}`
                                        }
                                        aside={
                                          <>
                                            {risks.some((risk) => risk.section === section.id) && (
                                              <span
                                                role="img"
                                                aria-label="High or critical risks"
                                                title="High or critical risks"
                                                className="mr-2 flex-none text-status-critical"
                                              >
                                                <RiskIcon size={14} />
                                              </span>
                                            )}
                                            {section.score !== undefined && (
                                              <ReviewScoreBadge
                                                score={section.score}
                                                size="compact"
                                              />
                                            )}
                                            {section.done && (
                                              <Badge size="compact">{section.done}</Badge>
                                            )}
                                            {changes?.sections.has(section.id) && (
                                              <Badge size="compact" tone="info">
                                                New
                                              </Badge>
                                            )}
                                            {comparing &&
                                              !document?.sections.some(
                                                (item) => item.id === section.id,
                                              ) && (
                                                <Badge size="compact">
                                                  Only v{historyView.selection?.version}
                                                </Badge>
                                              )}
                                          </>
                                        }
                                        onSelect={() => selectSection(section.id)}
                                      />
                                    </div>
                                    {!section.stale && sectionCheck(section.id, section.label)}
                                  </div>
                                ))
                              )}
                              {obsoleteCount > 0 && (
                                <button
                                  type="button"
                                  aria-expanded={showObsolete}
                                  onClick={toggleObsolete}
                                  className={cn(
                                    "mx-2.5 mt-2 cursor-pointer rounded-sm py-1 text-left text-xs text-tertiary hover:text-primary",
                                    FOCUS_RING,
                                  )}
                                >
                                  {showObsolete
                                    ? "Hide obsolete changes"
                                    : `View obsolete changes (${obsoleteCount})`}
                                </button>
                              )}
                            </SideNavNest>
                          )}
                        </>
                      )}

                      {filesSlot && !places?.ownFiles ? (
                        <>
                          <SideNavDisclosure
                            label="Files changed"
                            icon={SectionIcon}
                            busy={!comparing && filesSlot.loading && Boolean(fileList)}
                            expanded={open.files}
                            active={filesSelected}
                            progress={
                              fileProgress && fileProgress.total > 0
                                ? `${fileProgress.done} of ${fileProgress.total}`
                                : undefined
                            }
                            read={fileProgress}
                            // Counted even when the host keeps no viewed marks.
                            count={!comparing && fileList ? fileList.length : undefined}
                            list="review-files"
                            controls="review-section"
                            onSelect={(expanded) => {
                              setFolded((current) => ({ ...current, files: !expanded }));
                              if (!comparing && expanded && !filesSelected)
                                setSelection({ kind: "files" });
                            }}
                          />
                          {open.files && (
                            <SideNavNest id="review-files">
                              {comparing ? (
                                <RailNote>Files are unavailable while comparing versions.</RailNote>
                              ) : filesSlot.loading && !fileList ? (
                                <RailNote busy>Loading changed files…</RailNote>
                              ) : filesSlot.failed && !fileList ? (
                                <RailNote>Changed files could not be loaded.</RailNote>
                              ) : fileList?.length ? (
                                filesSlot.renderTree({
                                  files: fileList,
                                  selected: selection.kind === "file" ? selection.id : null,
                                  onSelect: selectFile,
                                })
                              ) : (
                                <RailNote>No changed files.</RailNote>
                              )}
                            </SideNavNest>
                          )}
                        </>
                      ) : null}

                      {decisions ? (
                        <SideNavButton
                          label="Decisions"
                          icon={LightbulbIcon}
                          active={selection.kind === "decisions"}
                          controls="review-section"
                          aside={
                            decisions.count === undefined ? undefined : (
                              <span className="text-xs tabular-nums text-tertiary">
                                {decisions.count}
                              </span>
                            )
                          }
                          description={
                            decisions.count === undefined
                              ? undefined
                              : `${decisions.count} decisions`
                          }
                          onSelect={() => setSelection({ kind: "decisions" })}
                        />
                      ) : null}

                      {sessionState && flat ? (
                        <SideNavButton
                          label="Sessions"
                          icon={SessionsIcon}
                          tint="teal"
                          busy={sessionState.status === "loading"}
                          indicator={sessions?.indicator}
                          active={selection.kind === "sessions" || selection.kind === "session"}
                          count={
                            sessionState.status === "ready" ? sessionState.items.length : undefined
                          }
                          controls="review-section"
                          onSelect={() => setSelection({ kind: "sessions" })}
                        />
                      ) : sessionState ? (
                        <>
                          <SideNavDisclosure
                            label="Sessions"
                            icon={SessionsIcon}
                            tint="teal"
                            busy={sessionState.status === "loading"}
                            indicator={sessions?.indicator}
                            expanded={open.sessions}
                            active={selection.kind === "sessions"}
                            count={
                              sessionState.status === "ready"
                                ? sessionState.items.length
                                : undefined
                            }
                            list="review-sessions"
                            controls="review-section"
                            onSelect={(expanded) => {
                              setFolded((current) => ({ ...current, sessions: !expanded }));
                              setSelection({ kind: "sessions" });
                            }}
                          />
                          {open.sessions && (
                            <SideNavNest id="review-sessions">
                              {sessionState.status === "loading" ? (
                                <RailNote busy>Loading linked sessions…</RailNote>
                              ) : sessionState.status === "failed" ? (
                                <RailNote>Linked sessions could not be loaded.</RailNote>
                              ) : sessionState.items.length === 0 ? (
                                <RailNote>No sessions.</RailNote>
                              ) : (
                                sessionState.items.map((item) => (
                                  <SideNavButton
                                    key={item.id}
                                    label={item.label}
                                    icon={SessionsIcon}
                                    tint="teal"
                                    depth={1}
                                    active={
                                      selection.kind === "session" && selection.id === item.id
                                    }
                                    aside={
                                      item.indicator ? (
                                        <RowIndicator indicator={item.indicator} />
                                      ) : undefined
                                    }
                                    controls="review-section"
                                    onSelect={() => setSelection({ kind: "session", id: item.id })}
                                  />
                                ))
                              )}
                            </SideNavNest>
                          )}
                        </>
                      ) : null}

                      {commitState && flat ? (
                        <SideNavButton
                          label="Commits"
                          icon={CommitIcon}
                          busy={commitState.status === "loading"}
                          active={selection.kind === "commits" || selection.kind === "commit"}
                          count={
                            commitState.status === "ready" ? commitState.items.length : undefined
                          }
                          controls="review-section"
                          onSelect={() => setSelection({ kind: "commits" })}
                        />
                      ) : commitState ? (
                        <>
                          <SideNavDisclosure
                            label="Commits"
                            icon={CommitIcon}
                            busy={commitState.status === "loading"}
                            expanded={open.commits}
                            active={selection.kind === "commits"}
                            count={
                              commitState.status === "ready" ? commitState.items.length : undefined
                            }
                            list="review-commits"
                            controls="review-section"
                            onSelect={(expanded) => {
                              setFolded((current) => ({ ...current, commits: !expanded }));
                              setSelection({ kind: "commits" });
                            }}
                          />
                          {open.commits && (
                            <SideNavNest id="review-commits">
                              {commitState.status === "loading" ? (
                                <RailNote busy>Loading commits…</RailNote>
                              ) : commitState.status === "failed" ? (
                                <RailNote>Commits could not be loaded.</RailNote>
                              ) : commitState.items.length === 0 ? (
                                <RailNote>No commits synced.</RailNote>
                              ) : (
                                commitState.items.map((item) => (
                                  <SideNavButton
                                    key={item.id}
                                    label={item.label}
                                    icon={CommitIcon}
                                    depth={1}
                                    active={selection.kind === "commit" && selection.id === item.id}
                                    controls="review-section"
                                    onSelect={() => setSelection({ kind: "commit", id: item.id })}
                                  />
                                ))
                              )}
                            </SideNavNest>
                          )}
                        </>
                      ) : null}

                      {issueState && flat ? (
                        <>
                          <SideNavButton
                            label="Linked issues"
                            icon={IssueIcon}
                            busy={issueState.status === "loading"}
                            active={selection.kind === "issues"}
                            count={
                              issueState.status === "ready" ? issueState.items.length : undefined
                            }
                            controls="review-section"
                            onSelect={() => setSelection({ kind: "issues" })}
                          />
                          {/* Few, and what the reader looks for, so listed in
                              a flat rail too rather than only in the pane. */}
                          {issueState.status === "ready" && issueState.items.length > 0 && (
                            <SideNavNest id="review-issues">
                              {issueState.items.map((item) => (
                                <SideNavButton
                                  key={item.id}
                                  label={item.label}
                                  icon={IssueIcon}
                                  depth={1}
                                  active={selection.kind === "issue" && selection.id === item.id}
                                  controls="review-section"
                                  onSelect={() => setSelection({ kind: "issue", id: item.id })}
                                />
                              ))}
                            </SideNavNest>
                          )}
                        </>
                      ) : issueState ? (
                        <>
                          <SideNavDisclosure
                            label="Linked issues"
                            icon={IssueIcon}
                            busy={issueState.status === "loading"}
                            expanded={open.issues}
                            active={selection.kind === "issues"}
                            count={
                              issueState.status === "ready" ? issueState.items.length : undefined
                            }
                            list="review-issues"
                            controls="review-section"
                            onSelect={(expanded) => {
                              setFolded((current) => ({ ...current, issues: !expanded }));
                              setSelection({ kind: "issues" });
                            }}
                          />
                          {open.issues && (
                            <SideNavNest id="review-issues">
                              {issueState.status === "loading" ? (
                                <RailNote busy>Loading linked issues…</RailNote>
                              ) : issueState.status === "failed" ? (
                                <RailNote>Linked issues could not be loaded.</RailNote>
                              ) : issueState.items.length === 0 ? (
                                <RailNote>No linked issues.</RailNote>
                              ) : (
                                issueState.items.map((item) => (
                                  <SideNavButton
                                    key={item.id}
                                    label={item.label}
                                    icon={IssueIcon}
                                    depth={1}
                                    active={selection.kind === "issue" && selection.id === item.id}
                                    controls="review-section"
                                    onSelect={() => setSelection({ kind: "issue", id: item.id })}
                                  />
                                ))
                              )}
                            </SideNavNest>
                          )}
                        </>
                      ) : null}
                    </SideNavGroup>
                    {checks?.footer ?? null}
                  </RailBody>
                </nav>

                <section
                  ref={reviewPane}
                  id="review-section"
                  aria-label={paneLabel}
                  className={cn(
                    "relative flex min-h-[22rem] min-w-0 flex-col border-b border-subtle p-4 sm:p-5 wide:min-h-0 wide:border-b-0 wide:border-l",
                  )}
                >
                  {/* Laid over the pane's left border rather than given a column, so
              the rail and the pane keep their places and only gain a grip. */}
                  {railFolded ? null : (
                    <PaneDivider
                      width={rail.width}
                      onWidth={rail.choose}
                      onPreview={previewWidth("--rail-width")}
                      reviewRef={reviewPane}
                      paneRef={railPane}
                      limits={RAIL_LIMITS}
                      side="before"
                      label="Resize the section rail"
                      className="absolute inset-y-0 -left-[5px] z-10 w-[10px]"
                    />
                  )}
                  <div className={cn("flex min-h-0 flex-1 flex-col", PANE_WIDTH)}>
                    {sectionAside}
                    {document && versionsFailed && (
                      <Alert className="mb-3">
                        <span className="mr-2">Review history could not be loaded.</span>
                        <Button size="compact" variant="secondary" onClick={versionsFailed.retry}>
                          Retry history
                        </Button>
                      </Alert>
                    )}
                    {notices}
                    {(selection.kind === "sessions" || selection.kind === "session") && sessions ? (
                      <PaneIn key={selectionKey}>
                        {sessions.renderPane(
                          selection.kind === "session" ? selection.id : null,
                          actions,
                          selection.kind === "session" && sessionFocus?.session === selection.id
                            ? sessionFocus.turn
                            : undefined,
                        )}
                      </PaneIn>
                    ) : (selection.kind === "commits" || selection.kind === "commit") && commits ? (
                      <PaneIn key={selectionKey}>
                        {commits.renderPane(selectedCommit ? selectedCommit.id : null, actions)}
                      </PaneIn>
                    ) : (selection.kind === "issues" || selection.kind === "issue") && issues ? (
                      <PaneIn key={selectionKey}>
                        {issues.renderPane(selectedIssue ? selectedIssue.id : null, actions)}
                      </PaneIn>
                    ) : selection.kind === "decisions" && decisions ? (
                      <PaneIn key={selectionKey}>
                        {decisions.renderPane(actions, selection.id)}
                      </PaneIn>
                    ) : filesSelected && filesSlot ? (
                      comparing ? (
                        <Empty title="Files unavailable during comparison">
                          Close Compare to inspect one review version's file diff.
                        </Empty>
                      ) : filesSlot.loading && !fileList ? (
                        <Skeleton height={280} />
                      ) : filesSlot.failed && !fileList ? (
                        <div className="space-y-3">
                          <Failed>The changed files could not be loaded.</Failed>
                          <Button variant="secondary" onClick={filesSlot.retry}>
                            Retry files
                          </Button>
                        </div>
                      ) : fileList?.length === 0 ? (
                        <Empty title="No changed files">
                          This pull request revision changes no files.
                        </Empty>
                      ) : fileList && (selection.kind === "files" || selectedFile) ? (
                        <PaneIn key="files">
                          {filesSlot.renderFiles({
                            files: fileList,
                            open: fileOpen,
                            focus: diffFocus,
                          })}
                        </PaneIn>
                      ) : (
                        <Skeleton height={280} />
                      )
                    ) : document ? (
                      <ReviewHistory
                        key={document.review.version}
                        document={document}
                        view={historyView}
                        labelled={!places?.quietHistory}
                      >
                        {(snapshot, historical) => (
                          <ReviewRefsProvider document={snapshot}>
                            <ReviewJumpContext.Provider
                              value={{
                                ...reviewJump,
                                item: (id, item) => hostJump(id, item, snapshot.review.version),
                              }}
                            >
                              <PaneIn key={paneKey}>{renderPane(snapshot, historical)}</PaneIn>
                            </ReviewJumpContext.Provider>
                          </ReviewRefsProvider>
                        )}
                      </ReviewHistory>
                    ) : (
                      <>
                        <CardHeader size="pane" title={paneLabel} />
                        <div className="min-h-0 flex-1 wide:overflow-y-auto">
                          {placeholder ?? (
                            <Empty title="No review document">
                              There is no review to show yet.
                            </Empty>
                          )}
                        </div>
                      </>
                    )}
                    {document ? <ReviewPaneFoot previous={previousStep} next={nextStep} /> : null}
                  </div>
                </section>

                {!chatCollapsed && (
                  <PaneDivider
                    width={split.width}
                    onWidth={split.choose}
                    onPreview={previewWidth("--conversation-width")}
                    onFit={split.fit}
                    reviewRef={reviewPane}
                    paneRef={conversationPane}
                    label={conversation ? "Resize the conversation pane" : "Resize the side pane"}
                  />
                )}

                <section
                  ref={conversationPane}
                  id="review-aside"
                  tabIndex={-1}
                  aria-label={conversation ? "Conversation" : "Side pane"}
                  // While the panes stack, a sheet from the bottom of the window, nearly its full
                  // height so the chat's feed and composer both have room; once wide
                  // the column beside the pane, under the head's bar.
                  className={cn(
                    "fixed inset-x-0 top-[max(3rem,8dvh)] bottom-0 z-(--z-sheet) min-w-0 flex-col overflow-hidden outline-none border-t border-default bg-surface-aside p-4 pb-[max(1rem,env(safe-area-inset-bottom))] shadow-overlay sm:p-5",
                    "wide:sticky wide:inset-x-auto wide:top-12 wide:bottom-auto wide:z-auto wide:flex wide:h-(--review-visible) wide:self-start wide:border-t-0 wide:shadow-none",
                    asideOpen ? "flex" : "hidden",
                    chatCollapsed && "wide:items-center wide:px-0 wide:py-2",
                  )}
                >
                  {/* The folded strip: a way back, then one glyph per tab, each still
              carrying the state its tab reports. Only once wide — while stacked
              the panes stack, and there is nothing to fold away from. */}
                  <div
                    className={cn(
                      "hidden",
                      chatCollapsed &&
                        "wide:flex wide:flex-none wide:flex-col wide:items-center wide:gap-1",
                    )}
                  >
                    <IconButton
                      label={conversation ? "Expand conversation" : "Expand side pane"}
                      title={`Expand side pane (${sidePaneLabel})`}
                      aria-keyshortcuts={sidePaneKey}
                      className="h-9 w-9 text-secondary"
                      onClick={() => chooseAside(false)}
                    >
                      <ChevronLeftIcon />
                    </IconButton>
                    <span aria-hidden className="my-1 h-px w-5 bg-(--border-subtle)" />
                    {barTabs.map((tab) => (
                      <IconButton
                        key={tab.value}
                        label={tab.label}
                        className={cn(
                          "relative h-9 w-9",
                          tab.value === barTab ? "text-primary" : "text-secondary",
                        )}
                        onClick={() => openBarTab(tab.value)}
                      >
                        {tab.icon}
                        {tab.tone ? (
                          <span
                            aria-hidden
                            className={cn(
                              "absolute top-1.5 right-1.5 h-1.5 w-1.5 rounded-full",
                              tab.tone === "caution" ? "bg-status-caution" : "bg-status-critical",
                            )}
                          />
                        ) : null}
                      </IconButton>
                    ))}
                  </div>
                  <div
                    className={cn(
                      chatCollapsed ? "flex min-h-0 flex-1 flex-col wide:hidden" : "contents",
                    )}
                  >
                    {barHeader}
                    {conversation ? (
                      <div
                        {...tabPanelProps("conversation", "chat", barTab === "chat")}
                        className="flex min-h-0 flex-1 flex-col"
                      >
                        {conversation(conversationContext)}
                      </div>
                    ) : null}
                    {/* The other tabs scroll on their own under the strip, as the
                chat's feed does; their parts query the pane's width. */}
                    <div
                      {...tabPanelProps("conversation", "details", barTab === "details")}
                      className="@container min-h-0 flex-1 overflow-y-auto wide:-mr-2 wide:pr-2"
                    >
                      {barTab === "details" ? (
                        barDocument ? (
                          <>
                            {historicalNote}
                            <ReviewDetails
                              document={barDocument}
                              checks={
                                hideActivity ? (barChecks ? barChecks.content : undefined) : null
                              }
                              footer={detailsFooter?.(barDocument)}
                            />
                          </>
                        ) : barFacts ? (
                          <FactsDetails facts={barFacts} checks={hideActivity ? undefined : null} />
                        ) : (
                          barPlaceholder
                        )
                      ) : null}
                    </div>
                    {hideActivity ? null : (
                      <div
                        {...tabPanelProps("conversation", "activity", barTab === "activity")}
                        className="@container min-h-0 flex-1 overflow-y-auto wide:-mr-2 wide:pr-2"
                      >
                        {barTab === "activity" ? (
                          barDocument ? (
                            <>
                              {historicalNote}
                              <ReviewActivity
                                document={barDocument}
                                checks={barChecks ? barChecks.content : undefined}
                                members={barMembers}
                                onSelectSection={selectSection}
                                onSelectSession={
                                  barHistorical || !sessions
                                    ? undefined
                                    : (id) => {
                                        setFolded((current) => ({ ...current, sessions: false }));
                                        setSelection({ kind: "session", id });
                                      }
                                }
                                onViewSessions={
                                  barHistorical || !sessions
                                    ? undefined
                                    : () => navigateFromSummary("sessions")
                                }
                              />
                            </>
                          ) : barFacts ? (
                            <FactsActivity
                              facts={barFacts}
                              onSelectSession={
                                sessions
                                  ? (id) => {
                                      setFolded((current) => ({ ...current, sessions: false }));
                                      setSelection({ kind: "session", id });
                                    }
                                  : undefined
                              }
                              onViewSessions={
                                sessions ? () => navigateFromSummary("sessions") : undefined
                              }
                            />
                          ) : (
                            barPlaceholder
                          )
                        ) : null}
                      </div>
                    )}
                    {comments ? (
                      <div
                        {...tabPanelProps("conversation", "comments", barTab === "comments")}
                        className="@container min-h-0 flex-1 overflow-y-auto wide:-mr-2 wide:pr-2"
                      >
                        {/* Kept mounted while another tab shows, so a comment
                    being written survives a look at Details or Activity. */}
                        {comments.render(conversationContext)}
                      </div>
                    ) : null}
                  </div>
                </section>
              </div>
            </div>
          </ReviewJumpContext.Provider>
        </ReviewHunksProvider>
      </ReviewSourcesProvider>
    </ReviewFilesProvider>
  );

  /** What the pane shows for the current selection in one snapshot of the
   *  review, current or historical. */
  function renderPane(snapshot: ReviewDocument, historical: boolean) {
    if (places) return places.renderPane(snapshot, historical, hostContext);
    const selectSnapshotSection = (id: string, item?: string) =>
      selectSection(id, item, snapshot.review.version);
    if (selection.kind === "changes" || selection.kind === "risks")
      return (
        <ChangesOverview
          document={snapshot}
          showObsolete={showObsolete}
          onToggleObsolete={toggleObsolete}
          onSelectSection={selectSnapshotSection}
          renderLabels={
            renderSectionLabels ? (section) => renderSectionLabels(section, snapshot) : undefined
          }
          sectionDone={sectionDone}
          renderCheck={(section) =>
            historical || section.derived.state === "stale"
              ? null
              : sectionCheck(section.id, section.title)
          }
        />
      );
    return renderSummaryOrSection(
      snapshot,
      historical,
      selection.kind === "section" || selection.kind === "risk" ? sectionId : null,
      navigateFromSummary,
    );
  }

  /** The viewer's own Summary (no section) or section page for a snapshot. */
  function renderSummaryOrSection(
    snapshot: ReviewDocument,
    historical: boolean,
    shownSection: string | null,
    navigate: (destination: SummaryDestination) => void,
  ) {
    const selectSnapshotSection = (id: string, item?: string) =>
      selectSection(id, item, snapshot.review.version);
    if (shownSection === null) {
      return (
        <ReviewSummary
          document={snapshot}
          onSelectSection={selectSnapshotSection}
          onNavigate={historical ? undefined : navigate}
          contextPending={!historical && contextPending}
        />
      );
    }
    const section = snapshot.sections.find((item) => item.id === shownSection);
    if (!section) {
      return (
        <p className="text-base text-secondary">
          This section did not exist in review v{snapshot.review.version}.
        </p>
      );
    }
    return (
      <HunkPatchProvider source={comparing ? null : hunkPatches}>
        <ReviewSection
          document={snapshot}
          section={section}
          onSelectSection={selectSnapshotSection}
          loadVersion={loadVersion}
          activeVersions={sectionHistory?.active.get(section.id)}
          idPrefix={historical ? `history-v${snapshot.review.version}-` : ""}
          labels={renderSectionLabels?.(section, snapshot)}
          onRetryDetails={historical ? undefined : onRetryDetails}
        />
      </HunkPatchProvider>
    );
  }
}
