import {
  Component,
  type ErrorInfo,
  type ReactNode,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  ReviewViewer,
  type ReviewListSlot,
  type ReviewSteps,
} from "@baum/viewer/components/review-viewer";
import { sessionsSlot, commitsSlot } from "@baum/viewer/components/list-slots";
import type { ColourDefinitions } from "@baum/viewer/code-colours";
import { RepositoryColourDefinitions } from "@baum/viewer/components/code-colour-variables";
import { formatDate } from "@baum/viewer/components/format";
import type {
  HostSessionView,
  SessionListState,
  SessionView,
} from "@baum/viewer/components/session-list";
import { useVisibleInterval } from "./visible-interval";
import { Alert, Button, LiveDot } from "@baum/viewer/components/ui";
import { RetryButton } from "./page-state";

import {
  ChevronDownIcon,
  StackIcon,
  SummaryIcon,
  WarningIcon,
} from "@baum/viewer/components/icons";
import { type MenuItem, useContextMenu } from "./context-menu";
import { useHistoryView } from "@baum/viewer/use-review-version";
import { AttachmentUrlProvider } from "@baum/viewer/host";
import { ViewerLink, useUrlState } from "@baum/viewer/navigation";
import {
  contextRefUrl,
  sectionDetails,
  type ReviewContextRef,
  type ReviewDocument,
} from "@baum/viewer/review-document";
import {
  createCommitLoaders,
  parseSessionsAnswer,
  sessionLists,
  type SessionsLoad,
} from "@baum/viewer/local-sessions";
import { parseTranscript, type LocalTranscript } from "@baum/viewer/local-transcript";
import {
  appURL,
  backTo,
  request,
  selector,
  tiledDocument,
  readableDocument,
  shellRequest,
  tilesRequest,
  addedTileRequest,
  type TilesAnswer,
  type ChatFocus,
  type Entry,
  type Automatic,
  type PR,
  type Job,
  isActiveJob,
  automaticLabel,
  jobReasonText,
  LocalRequestError,
  liveFor,
  listedFor,
  fixLabel,
  jobHref,
  navigate,
  redirect,
  type LiveSession,
  type Provenance,
  type UnitDone,
} from "./api";
import { FixNotice, FixRuns, type FixState, reviewPhase, useDismissedFixes } from "./fix";
import { useArchive } from "./up-next";
import { CloneActions } from "./repositories";
import { useModal } from "./modal";
import { Notice, RefreshButton, type RefreshRun, usePageRefreshAction } from "./shell";
import { useVersionLoader } from "./version-cache";
import { LiveSessionCard, liveSessionLabel, transcriptHref } from "./sessions";
import { parseLiveTranscript, TranscriptCard, transcriptPath } from "./session-transcript";
import { withCommitRows } from "./commit-rows";
import {
  PullRequestDecisionsPane,
  usePullRequestDecisions,
  type PullRequestDecisionsRead,
} from "./decisions";
import { useReviewLoad } from "./review-load";
import { LoadingStatus } from "./nine-dots";
import { linkedIssuesSlot, useLinkedIssues } from "./linked-issues";
import { PartOf, useUnits } from "./units";
import { DescriptionDialog } from "./description";
import { RepositoryFileDialog } from "./repository-file";
import { type RepositoryFileSources, RepositoryFileSourceContext } from "./repository-file-source";
import { canMerge, MergeDialog } from "./merge";
import {
  openActiveBlock,
  reviewKeyStep,
  SIDE_PANE_KEY,
  toggleActiveBlock,
  useGitHubKey,
  useShortcuts,
} from "./shortcuts";
import { PullRequestState, pullRequestStates } from "./inbox";
import { canRerunChecks, canUpdateBranch, RerunChecksDialog, UpdateBranchDialog } from "./unblock";
import { sessionPanel } from "./session-panel-state";
import { EarlierQuestions, useEarlierQuestions } from "./chat";
import { documentFilesSlot, factsFilesSlot, factsQuery, useFacts } from "./facts";
import { liveDetailsChecks, useChecks } from "./checks";
import { useLiveThreads } from "./threads";
import {
  CommentsPane,
  ReviewButton,
  ReviewDialog,
  usePendingReview,
  type Composer,
} from "./pending-review";
import { commentAt } from "./comment-at";
import { commentTarget, reviewable, reviewState, type ReviewEvent } from "./pending-review-model";
import { useMedia } from "./media";
import { readSelection, withSelection } from "@baum/viewer/review-selection";
import { CodeIntelContext } from "./review-view/code-intel-api";
import { useViewPlaces } from "./review-view/places";
import {
  CODE_PLACE,
  commentSelection,
  reviewOf,
  servedReview,
  withReview,
} from "./review-view/model";
import { activeTile } from "./review-view/view-tile";
import { TileHostContext, type TileHost } from "./tiles/host";
import { addedTilesKey, useAddedTilesEvents } from "./tiles/added-events";
import { useToast } from "./toast";

/** `commitsSlot`'s loaders over the daemon's commit routes under `route`
 *  (`api` for a saved version, `api/facts` for the facts), with the page's
 *  `query`, as `Transcript` reads a session. A 404 (a commit or file the
 *  daemon does not answer for) is no detail or no diff. */
function localCommitLoaders(route: string, query: string) {
  return routedCommitLoaders(route, () => query);
}

/** `localCommitLoaders` where the query follows the commit: a stack's page
 *  reads each commit through the member whose review linked it. */
export function routedCommitLoaders(route: string, queryFor: (oid: string) => string) {
  return createCommitLoaders(async (name, params) => {
    try {
      return await request<unknown>(
        `${route}/${name}?${queryFor(params.oid ?? "")}&${new URLSearchParams(params)}`,
      );
    } catch (error) {
      if (error instanceof LocalRequestError && error.status === 404) return undefined;
      throw error;
    }
  });
}

export function Transcript({
  id,
  query,
  route = "api/sessions",
  title,
  focusTurn,
}: {
  id: string;
  query: string;
  /** Where the pull request's sessions are read: a version's, or its facts'. */
  route?: string;
  /** The listed session's title, for a transcript that holds none. */
  title?: string;
  focusTurn?: number;
}) {
  const [load, setLoad] = useState<LocalTranscript | null>(null);
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    setLoad(null);
    setError(false);
    request<unknown>(`${route}/${encodeURIComponent(id)}?${query}`, undefined, "GET", abort.signal)
      .then((body) => {
        const parsed = parseTranscript(body);
        if (!parsed) throw Error("Invalid transcript");
        if (!abort.signal.aborted) setLoad(parsed);
      })
      .catch(() => {
        if (!abort.signal.aborted) setError(true);
      });
    return () => abort.abort();
  }, [id, query, route, retry]);
  if (error)
    return (
      <Alert>
        Transcript could not be read. <RetryButton onClick={() => setRetry((n) => n + 1)} />
      </Alert>
    );
  if (!load) return <LoadingStatus block>Reading redacted local transcript…</LoadingStatus>;
  // Drawn as the Sessions page draws a session, not as a chat.
  return <TranscriptCard transcript={load} title={title} focusTurn={focusTurn} embedded />;
}

/** The live sessions' agent for a linked session's vendor. */
const LIVE_AGENTS: Record<string, string> = {
  claude_code: "claude-code",
  codex: "codex",
  cursor: "cursor",
  opencode: "opencode",
  antigravity: "antigravity",
};

/** Linked sessions whose transcript the daemon has on this computer, by
 *  `agent:id`, and those it is being asked about: where the answer should go,
 *  the latest opening's page and address. */
const onComputer = new Set<string>();
const asking = new Map<string, { href: string; from: string }>();

/** Opens a linked session on its page when its transcript is on this
 *  computer, which only the daemon knows: one linked from another computer,
 *  such as a teammate's, stays in the pane. Until the daemon answers, the
 *  pane shows it, and the page replaces it if it is still the one open. A
 *  session that is not here is asked about again the next time. */
function openLinked(agent: string, id: string, focusTurn?: number): boolean {
  const key = `${agent}:${id}`;
  const href = transcriptHref({ agent, session_id: id }, focusTurn);
  if (onComputer.has(key)) {
    redirect(href);
    return true;
  }
  const pending = asking.has(key);
  asking.set(key, { href, from: location.href });
  if (pending) return false;
  void request<unknown>(transcriptPath(agent, id, null))
    .then((body) => parseLiveTranscript(body)?.available === true)
    .catch(() => false)
    .then((here) => {
      const latest = asking.get(key);
      asking.delete(key);
      if (!here) return;
      onComputer.add(key);
      if (latest && location.href === latest.from) redirect(latest.href);
    });
  return false;
}

/** The pull request's Sessions group: one list of the sessions linked to it
 *  through its commits (`linked`) and the sessions the daemon lists on it
 *  (`listed`: working, waiting, or ended and still listed). A listed session
 *  is a row of its own, first, marked on the rail while it works (amber while
 *  it waits on the reader), and counted once when it is linked too. */
export function pullRequestSessions(
  linked: SessionListState,
  listed: LiveSession[],
  renderSession: (session: SessionView, focusTurn?: number) => ReactNode,
  decisions?: PullRequestDecisionsRead | null,
): ReviewListSlot {
  return sessionsSlot(linked, {
    renderSession,
    hosted: listedSessionRows(listed, linked, decisions),
    // A session opens on its own page, where it can be continued.
    open: (id, focusTurn) => {
      const listedAgent = listed.find((s) => s.session_id === id)?.agent;
      if (listedAgent) {
        redirect(transcriptHref({ agent: listedAgent, session_id: id }, focusTurn));
        return true;
      }
      const agent =
        linked.status === "ready"
          ? LIVE_AGENTS[linked.sessions.find((s) => s.id === id)?.vendor ?? ""]
          : undefined;
      return agent ? openLinked(agent, id, focusTurn) : false;
    },
    empty:
      "Sessions on this computer show here while they work on this pull request, and once one of their commits is in it.",
  });
}

/** `listed` as the Sessions list's own rows. One that ended and is linked is
 *  left to its linked row, which reads the full session from disk. */
export function listedSessionRows(
  listed: LiveSession[],
  linked: SessionListState,
  decisions?: PullRequestDecisionsRead | null,
): HostSessionView[] {
  const linkedIds = new Set(
    linked.status === "ready" ? linked.sessions.map((session) => session.id) : [],
  );
  return listed
    .filter((s) => s.state !== "ended" || !linkedIds.has(s.session_id))
    .map((s) => ({
      id: s.session_id,
      label: liveSessionLabel(s),
      indicator:
        s.state === "ended"
          ? undefined
          : s.state !== "running" && s.waiting_reason
            ? "attention"
            : "live",
      renderCard: (open) => (
        <LiveSessionCard session={s} open={open} Link={ViewerLink} decisions={decisions} />
      ),
      // Opened, it leaves for its page on Sessions (`open` above).
      renderPane: () => null,
    }));
}
/** The hosted PR page's shared viewer, with local sources for its slots. */

type SessionsState = { query: string; version: number; load: SessionsLoad } | null;

/** `next`, unless it holds what `previous` already does: the daemon answers
 *  the 30-second poll with the same content, and a fresh object would render
 *  the whole review again. */
export function sameSessions(previous: SessionsState, next: NonNullable<SessionsState>) {
  return previous &&
    previous.query === next.query &&
    previous.version === next.version &&
    JSON.stringify(previous.load) === JSON.stringify(next.load)
    ? previous
    : next;
}

export function LocalReview({
  entry,
  clone,
  revision,
  generate,
  automatic,
  starting = false,
  job,
  detailsJob,
  changed,
  refresh,
  live = [],
  groups = [],
  unitApprovals,
  fix,
  fixState = { starting: false, error: "" },
  fixJob,
  fixRuns = [],
}: {
  entry: Entry;
  clone: string;
  revision: number;
  generate: () => void;
  /** The automatic reviews state, for saying why a large pull request was
   *  not reviewed on its own. */
  automatic?: Automatic | null;
  /** The review was asked for and the daemon has not answered yet. */
  starting?: boolean;
  job?: Job;
  /** The latest retry of this review's failed section details. */
  detailsJob?: Job;
  changed: () => Promise<void>;
  /** Reads the pull request from GitHub again, from the head's refresh. */
  refresh?: (run: RefreshRun) => Promise<unknown>;
  /** Agent sessions in progress; those of this pull request are listed. */
  live?: LiveSession[];
  /** The review groups this pull request belongs to. */
  groups?: { id: string; name: string; stack?: boolean }[];
  /** Each review unit's open pull requests the reader approved and those
   *  that are the reader's own, by unit ID. */
  unitApprovals?: Record<string, UnitDone>;
  /** Starts the fix at once; absent when the pull request has no clone. */
  fix?: () => void;
  /** The fix asked for here: starting, or why it did not start. */
  fixState?: FixState;
  /** The pull request's latest fix job. */
  fixJob?: Job;
  /** Every fix job of the pull request, newest first. */
  fixRuns?: Job[];
}) {
  const pr = entry.pull_request;
  const changedLines = (pr.additions ?? 0) + (pr.deletions ?? 0);
  const limit = automatic?.max_lines ?? 0;
  const covered =
    !!automatic?.enabled &&
    automatic.repositories?.find((r) => r.repository.toLowerCase() === pr.repository.toLowerCase())
      ?.enabled !== false;
  const tooLargeNote =
    covered && limit > 0 && changedLines > limit
      ? `Not reviewed automatically: it changes ${changedLines.toLocaleString("en-US")} lines, over the ${limit.toLocaleString("en-US")}-line limit.`
      : "";
  const linkedIssues = useLinkedIssues(pr);
  const units = useUnits(pr);
  const url = useUrlState();
  // The page reads a baum.review/2 version with its tile document, and a
  // baum.review/1 one as stored.
  const readDocument = shellRequest;
  const places = useViewPlaces();
  const back = backTo(url.search);
  // The refresh key works on every state of the page, also where the button
  // is not drawn, as while the review loads.
  usePageRefreshAction(refresh);
  // One of the head's actions.
  const refreshButton = refresh ? (
    <RefreshButton refresh={refresh} label="Refresh from GitHub" />
  ) : undefined;
  // Ask opens the session panel on this pull request, about the part of the
  // review picked, if any.
  const ask = (focus: ChatFocus | null = null) =>
    sessionPanel.ask({ repository: pr.repository, number: pr.number }, focus);
  // The earlier questions to the review's agent, read-only, dock beside the
  // review; the URL keeps them open over a reload.
  const earlier = useEarlierQuestions(clone, pr.number);
  const questionsOpen = url.search.get("questions") === "1" && !!earlier?.length;
  const setQuestions = (open: boolean) =>
    url.update((current) => {
      if (open) current.set("questions", "1");
      else current.delete("questions");
      return current;
    });
  // The pull request's description, opened from the header, with d, or from a
  // source chip that cites it.
  const [description, setDescription] = useState<{ section?: string } | null>(null);
  // A repository file a context chip opened, with the selector and GitHub
  // link of the version it was opened from.
  const [repositoryFile, setRepositoryFile] = useState<{
    reference: ReviewContextRef;
    source: string;
    href: string;
  } | null>(null);
  // Below 72rem the questions overlay the review, which is then inert behind
  // them.
  const narrow = useMedia("(width < 72rem)");
  // Docked on a window under 104rem, the review has too little width for its
  // side pane, which folds to its strip meanwhile.
  const tight = useMedia("(72rem <= width < 104rem)");
  // Closing hands the keyboard back to the button that opened them.
  const closeQuestions = () => {
    setQuestions(false);
    requestAnimationFrame(() =>
      window.document.querySelector<HTMLElement>("[data-questions-button]")?.focus(),
    );
  };
  const fixLabelText = fixLabel(entry);
  const fixing = isActiveJob(fixJob);
  const fixStarting = fixState.starting && !fixing;
  // A finished fix stays on the page while it concerns the head shown: the
  // one it started from, or the commit it pushed.
  // A finished fix's notice the person dismissed joins the fix runs below.
  const [dismissedFixes, dismissFix] = useDismissedFixes();
  const showFix =
    !!fixJob &&
    (fixing || fixJob.head_sha === pr.head_sha || fixJob.commit === pr.head_sha) &&
    (fixing || !dismissedFixes.includes(fixJob.id));
  // The runs the notice does not show stay one fold away, transcripts and all.
  const earlierRuns = fixRuns.filter((run) => !showFix || run.id !== fixJob?.id);
  const watchable = [fixJob, ...fixRuns].find((run) => run?.has_transcript);
  const running = liveFor(live, pr);
  const listed = listedFor(live, pr);
  // An archived pull request shows in no inbox; its page is the way back.
  const archive = useArchive(pr);
  const archivedNotice = archive.archived ? (
    <Notice
      action={
        <button type="button" onClick={archive.unarchive}>
          Unarchive
        </button>
      }
    >
      Archived. This pull request doesn't show in your inboxes.
    </Notice>
  ) : null;
  // A session that ends is read from disk like any other: reload the list
  // when one leaves the live section.
  const [ended, setEnded] = useState(0);
  const liveKeys = running.map((s) => `${s.agent}:${s.session_id}`).join("\n");
  const previousKeys = useRef(liveKeys);
  useEffect(() => {
    const now = new Set(liveKeys.split("\n"));
    if (previousKeys.current.split("\n").some((key) => key && !now.has(key)))
      setEnded((n) => n + 1);
    previousKeys.current = liveKeys;
  }, [liveKeys]);
  const [merging, setMerging] = useState(false);
  // The reader's own review: the verdict being confirmed, the comment being
  // written, and the Comments tab, which c opens on the item being read.
  const [reviewing, setReviewing] = useState<ReviewEvent | null>(null);
  const [composer, setComposer] = useState<Composer | null>(null);
  const [revealComments, setRevealComments] = useState(0);
  // The review just sent, which the Comments tab opens on under Sent.
  const [sentReview, setSentReview] = useState<string | null>(null);
  const pending = usePendingReview(entry);
  const pendingCount = pending.value.comments.length;
  // The unit the reader's approval on the current head came through, which
  // its "Part of" line names.
  const standing = reviewState(pr, pending.value);
  const approvedVia = standing?.kind === "approved" ? standing.review.unit : undefined;
  const canReview = reviewable(entry);
  const [rerunning, setRerunning] = useState(false);
  const [updating, setUpdating] = useState(false);
  const generating = starting || isActiveJob(job) || (!job && entry.status === "generating");
  const generationState = generating
    ? "pending"
    : job?.state === "failed" || job?.state === "interrupted"
      ? "failed"
      : entry.status === "generating"
        ? undefined
        : entry.status === "current" || entry.status === "outdated" || entry.status === "failed"
          ? entry.status
          : undefined;
  // The review was kept for the head the pull request is at: it is current,
  // and says so with the agent's reason rather than as outdated.
  const kept =
    !generating && entry.status === "current" && entry.kept && entry.kept.head === pr.head_sha
      ? entry.kept
      : null;
  const [doc, setDoc] = useState<ReviewDocument | null>(null);
  // The decisions of its sessions, in their own pane beside Sessions and
  // Commits rather than above the review.
  const decisions = usePullRequestDecisions(
    pr.repository,
    pr.number,
    `${ended}:${doc?.review.version ?? 0}`,
    pr.head_sha,
  );
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [provenance, setProvenance] = useState<Provenance[]>([]);
  const [versions, setVersions] = useState<number[]>([]);
  const [historyFailed, setHistoryFailed] = useState(false);
  const [sessions, setSessions] = useState<SessionsState>(null);
  // The page's keys: j and k step through the review as the navigator does,
  // and the header's actions have the list's keys.
  const steps = useRef<ReviewSteps>(null);
  useGitHubKey(pr.url || undefined);
  useShortcuts((event) => {
    // a asks an agent about the pull request: the session panel opens on its
    // conversation with the keys in its composer. On the review page a tile
    // under the keys is what it asks about, so "explain this" needs no
    // question.
    if (event.key === "a") {
      event.preventDefault();
      const card = viewedDocument ? activeTile() : null;
      const tile = card ? reviewOf(viewedDocument!).tiles.find((t) => t.id === card) : undefined;
      ask(tile ? { kind: "tile", id: tile.id, title: tile.title } : null);
      return;
    }
    // Space opens or closes the fold of the block j and k are on; on a
    // focused button or link it still presses that.
    if (
      event.key === " " &&
      !(event.target instanceof HTMLElement && event.target.closest("a, button, summary")) &&
      toggleActiveBlock()
    ) {
      event.preventDefault();
      return;
    }
    // Else Space opens or closes the selected group (Changes, Sessions,
    // Commits, Files) in the rail.
    if (
      event.key === " " &&
      !(event.target instanceof HTMLElement && event.target.closest("a, button, summary")) &&
      steps.current?.toggleGroup
    ) {
      event.preventDefault();
      steps.current.toggleGroup();
      return;
    }
    // Enter opens the block j and k are on, such as a commit from the list.
    if (
      event.key === "Enter" &&
      !(
        event.target instanceof HTMLElement &&
        event.target.closest("a, button, summary, input, textarea")
      ) &&
      openActiveBlock()
    ) {
      event.preventDefault();
      return;
    }
    // j and k (↓ ↑) move through the blocks of the section read; with Shift,
    // or ← and →, to the next and previous section, as the navigator does.
    const step = reviewKeyStep(event, steps.current);
    if (step) {
      event.preventDefault();
      step.go();
    } else if (event.key === "m" && canMerge(entry)) {
      event.preventDefault();
      setMerging(true);
    } else if (event.key === "f" && fix && fixLabelText && !fixing && !fixStarting) {
      event.preventDefault();
      fix();
    } else if (event.key === "t" && watchable) {
      event.preventDefault();
      navigate(jobHref(watchable));
    } else if (event.key === "c" && canReview && !showingDraft) {
      event.preventDefault();
      // The block under the keys takes the comment (a tile, a risk, a point
      // placed on the code it cites); elsewhere it is on what is being read.
      const block = window.document.querySelector("[data-review-block-active]");
      setComposer({
        kind: "new",
        ...(commentAt(viewedDocument ?? null, block, commentOn) ?? commentOn),
      });
      setRevealComments((n) => n + 1);
    } else if (event.key === "d") {
      event.preventDefault();
      setDescription({});
    } else if (event.key === "v") {
      // As a click on the review button: its menu of verdicts.
      const button = window.document.querySelector<HTMLElement>("[data-review-button]");
      if (!button) return;
      event.preventDefault();
      button.click();
    }
  });
  // A change to the tiles the person added (or to those being made) reads
  // the versions on screen again: an added tile stands on every version.
  const [tilesGeneration, setTilesGeneration] = useState(0);
  const loadVersion = useVersionLoader(
    `${clone}:${pr.number}:${tilesGeneration}`,
    (version) => readDocument(clone, pr.number, version),
    doc?.review.version,
  );
  const history = useHistoryView(doc?.review.version, loadVersion);
  const viewedVersion =
    history.selection && !history.selection.compare ? history.selection.version : undefined;
  const viewedDocument = viewedVersion
    ? history.state?.status === "ready"
      ? history.state.document
      : null
    : doc;
  const selection = readSelection(url.search);
  const query = selector(clone, pr.number, viewedVersion);
  const latestQuery = selector(clone, pr.number);
  const draft = useJobDraft(job, true, tilesGeneration);
  // A page without a review shows the draft as soon as there is one; one with
  // a saved version keeps showing that version until the new one is saved.
  const showingDraft = draft !== null && !doc && entry.version_count === 0;
  const details = useDetailsRetry(doc, detailsJob, { clone, pr: pr.number }, changed);
  const shownDocument = showingDraft ? draft : details.shown;
  // Where "Where this fits" reads the files it names, whole, at the head of
  // the version on screen. A draft is no saved version, so the daemon has no
  // document to read its files for.
  // Each pane reads its own version's files: two compared versions differ.
  const latestVersion = doc?.review.version;
  const repositoryFiles = useMemo<RepositoryFileSources | null>(() => {
    if (showingDraft) return null;
    return (document) => ({
      source: `api/file?${selector(
        clone,
        pr.number,
        document.review.version === latestVersion ? undefined : document.review.version,
      )}`,
      // Always with the version, so a newer one's image has another address.
      media: `api/media?${selector(clone, pr.number, document.review.version)}`,
      href: (path) => contextRefUrl(document, path),
    });
  }, [showingDraft, clone, pr.number, latestVersion]);
  // The CSS custom properties the repository defines at the latest version's
  // head, so a swatch shows beside `var(--name)` in code whatever file
  // defines it. Without them (a clone that cannot answer), only the
  // definitions on screen count.
  const [repositoryColours, setRepositoryColours] = useState<ColourDefinitions>();
  useEffect(() => {
    setRepositoryColours(undefined);
    if (latestVersion === undefined) return;
    const abort = new AbortController();
    request<{ variables: Record<string, string> | null }>(
      `api/css-variables?${selector(clone, pr.number)}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then((body) => {
        if (!abort.signal.aborted && body.variables)
          setRepositoryColours(new Map(Object.entries(body.variables)));
      })
      .catch(() => {});
    return () => abort.abort();
  }, [clone, pr.number, latestVersion]);
  const contextPending = showingDraft && isActiveJob(job) && !draft?.summary.context;
  // Before there is a review, Files changed lists the pull request's files
  // in the viewer's own files pane; once one lands, the same place is the
  // review's Files changed, in place of that address.
  const factsFile =
    shownDocument && (selection.kind === "files" || selection.kind === "file")
      ? selection.kind === "file"
        ? selection.id
        : ""
      : null;
  useEffect(() => {
    if (factsFile === null) return;
    url.update(
      (current) =>
        withSelection(current, {
          kind: "tile",
          id: CODE_PLACE,
          ...(factsFile ? { item: factsFile } : {}),
        }),
      { replace: true, preventScrollReset: true },
    );
  }, [factsFile, url]);
  // What c comments on: the section, risk, file or tile being read; on the
  // review page's Code tab, the file open there.
  const commentOn = commentTarget(
    viewedDocument ?? null,
    commentSelection(selection, (path) =>
      viewedDocument ? viewedDocument.index.hunks.some((hunk) => hunk.path === path) : true,
    ),
  );
  // The tiles the person added, and those being made in the session panel,
  // are read again when they change, from the session panel, the page or
  // another window.
  const toast = useToast();
  const reloadTiles = useRef(async () => {});
  reloadTiles.current = async () => {
    setTilesGeneration((n) => n + 1);
    // Added tiles stand on baum.review/2 versions only.
    if (doc && servedReview(doc)) setDoc(await tilesRequest(clone, pr.number));
  };
  useAddedTilesEvents(addedTilesKey(pr.repository, pr.number), () => {
    void reloadTiles.current().catch(() => undefined);
  });
  const historyRetry = useRef(history.retry);
  historyRetry.current = history.retry;
  // biome-ignore lint/correctness/useExhaustiveDependencies: only a change to the added tiles reads the earlier version again
  useEffect(() => {
    if (tilesGeneration > 0 && history.selection) historyRetry.current();
  }, [tilesGeneration]);
  // Rebuilt only when what the tiles read of it changes.
  const latestHost = useRef({ viewedDocument, canReview, showingDraft, commentOn });
  latestHost.current = { viewedDocument, canReview, showingDraft, commentOn };
  // A custom tile's frame that never answered: read the tile route of every
  // version on screen again, which registers their frame documents again.
  const rereadTiles = useRef<() => Promise<unknown>>(async () => undefined);
  rereadTiles.current = () =>
    Promise.all([
      showingDraft && job
        ? request(`api/jobs/${encodeURIComponent(job.id)}/draft?tiles=1`)
        : tilesRequest(clone, pr.number),
      ...(history.selection ? [tilesRequest(clone, pr.number, history.selection.version)] : []),
    ]);
  const commenting = canReview && !showingDraft;
  const tileHost = useMemo<TileHost>(
    () => ({
      draft: showingDraft,
      commentAt: commenting
        ? (at) => {
            // Read now: the selection a range of lines comes from is gone
            // once the menu takes the click.
            const { viewedDocument, commentOn } = latestHost.current;
            const start = commentAt(viewedDocument ?? null, at, commentOn, window.getSelection());
            if (!start) return null;
            return (body?: string) => {
              setComposer({ kind: "new", ...start, ...(body ? { body } : {}) });
              setRevealComments((n) => n + 1);
            };
          }
        : undefined,
      ask: (tile) => ask({ kind: "tile", id: tile.id, title: tile.title }),
      saveToLibrary: (tile) => {
        ask({ kind: "tile", id: tile.id, title: tile.title });
        sessionPanel.setDraft("Save this tile to my library");
      },
      removeDraft: (tile) => {
        void request(
          `api/tiles/drafts/${encodeURIComponent(tile)}?${new URLSearchParams({ clone, pr: String(pr.number) })}`,
          {},
          "DELETE",
        ).catch(() => undefined);
      },
      // Remove takes an added tile off every version; the toast's Undo puts
      // it back where it was.
      removeAdded: showingDraft
        ? undefined
        : (tile) => {
            const send = (action: "remove" | "restore") =>
              addedTileRequest(clone, pr.number, tile.id, action).then(() =>
                reloadTiles.current().catch(() => undefined),
              );
            send("remove").then(
              () =>
                toast({
                  title: `Removed ${tile.title}`,
                  action: {
                    label: "Undo",
                    run: () =>
                      void send("restore").catch((error: unknown) =>
                        toast({
                          title: `${tile.title} couldn't be put back`,
                          detail: error instanceof Error ? error.message : String(error),
                          error: true,
                        }),
                      ),
                  },
                }),
              (error: unknown) =>
                toast({
                  title: `${tile.title} wasn't removed`,
                  detail: error instanceof Error ? error.message : String(error),
                  error: true,
                }),
            );
          },
      reread: () => rereadTiles.current(),
    }),
    // `ask` reads the pull request, which keys the page; the rest is read
    // through `latestHost` and `reloadTiles` when called.
    [showingDraft, commenting, toast],
  );
  // What the saved review lacks: sections' details and the context. A review
  // from before contexts existed lacks one without having failed to write it,
  // so only the job that published the review says that.
  const contextMissing =
    Boolean(doc) &&
    !doc?.summary.context &&
    job?.context_failed === true &&
    job.state === "completed";
  // Retries the failed sections' details: each section's Retry and the
  // gaps notice's offer it under the same conditions.
  const retryDetails =
    doc && !showingDraft && !generating && details.failed.length > 0
      ? () => void details.retry()
      : undefined;
  const gaps =
    !doc || showingDraft || viewedVersion ? null : (
      <DetailsGaps retry={details} onRetry={retryDetails} contextMissing={contextMissing} />
    );
  const retryNotices = (
    <DetailsRetryNotices
      retry={details}
      regenerate={
        <Button variant="secondary" size="compact" disabled={generating} onClick={generate}>
          Regenerate
        </Button>
      }
    />
  );
  const sessionsVersion = viewedDocument?.review.version;
  const beginLoad = useReviewLoad(
    latestQuery,
    doc
      ? "committed"
      : entry.needs_clone || generating || !entry.version_count
        ? "left"
        : failed
          ? "failed"
          : "loading",
  );
  useEffect(() => {
    const abort = new AbortController();
    setFailed(false);
    const attempt = beginLoad(abort.signal, revision, retry);
    readDocument(clone, pr.number, undefined, abort.signal, attempt?.tiles)
      .then((document) => {
        attempt?.ready();
        setDoc(document);
      })
      .catch(() => {
        if (!abort.signal.aborted) setFailed(true);
      });
    request<Provenance[]>(`api/versions?${latestQuery}`, undefined, "GET", abort.signal)
      .then((rows) => {
        setProvenance(rows);
        setVersions(rows.map((row) => row.version));
        setHistoryFailed(false);
      })
      .catch(() => {
        if (!abort.signal.aborted) setHistoryFailed(true);
      });
    return () => abort.abort();
  }, [clone, pr.number, latestQuery, revision, retry]);
  const refreshSessions = useRef<(() => void) | null>(null);
  useVisibleInterval(() => refreshSessions.current?.(), 30_000);
  useEffect(() => {
    if (sessionsVersion == null) return;
    const abort = new AbortController();
    let pending = false;
    const refresh = async () => {
      if (pending || abort.signal.aborted) return;
      pending = true;
      try {
        const body = await request<unknown>(
          `api/sessions?${query}`,
          undefined,
          "GET",
          abort.signal,
        );
        const answer = parseSessionsAnswer(body);
        if (!abort.signal.aborted)
          setSessions((previous) => {
            const current =
              previous?.query === query && previous.version === sessionsVersion
                ? previous.load
                : null;
            // The resolver reports transient errors as HTTP 200. Keep the
            // last successful linkage until a genuine answer replaces it.
            if (
              current &&
              answer?.available === false &&
              typeof body === "object" &&
              body !== null &&
              "code" in body &&
              body.code === "error" &&
              current.state === "answered" &&
              current.answer.available
            )
              return previous;
            return sameSessions(previous, {
              query,
              version: sessionsVersion,
              load: answer ? { state: "answered", answer } : { state: "request-failed" },
            });
          });
      } catch {
        if (!abort.signal.aborted)
          setSessions((previous) =>
            previous?.query === query &&
            previous.version === sessionsVersion &&
            previous.load.state === "answered"
              ? previous
              : { query, version: sessionsVersion, load: { state: "request-failed" } },
          );
      } finally {
        pending = false;
      }
    };
    void refresh();
    refreshSessions.current = () => void refresh();
    return () => {
      refreshSessions.current = null;
      abort.abort();
    };
  }, [sessionsVersion, query, revision, retry, ended]);
  // Without a saved version the page shows the pull request's facts: no
  // model's text, only what GitHub, the clone and the sessions on this
  // machine say. They are never a version: not listed, read or asked about.
  const wantsFacts = entry.version_count === 0 && !entry.needs_clone && Boolean(clone);
  const [factsRetry, setFactsRetry] = useState(0);
  const facts = useFacts(clone, pr.number, pr.head_sha, revision + factsRetry, wantsFacts);
  const shownFacts = !doc && facts.state === "ready" ? facts.facts : null;
  // The head's checks as GitHub lists them now, for the Details tab: the
  // review's own are a snapshot from when it was generated.
  const liveChecks = useChecks(pr.repository, pr.number, pr.head_sha);
  // A review's threads are a snapshot from when it was generated; the
  // Activity tab reads them as GitHub has them now.
  const threadsNow = useLiveThreads(
    pr.repository,
    pr.number,
    pr.unresolved,
    pr.unresolved_capped,
    revision,
  );
  const factsHead = shownFacts?.review.head ?? "";
  const factsBase = shownFacts?.review.base ?? "";
  const factsMergeBase = shownFacts?.review.merge_base ?? "";
  // Each read names the head of the facts shown, so a newer build of them
  // never answers for what is on screen.
  const factsSelector = factsQuery(clone, pr.number, factsHead);
  const [factsSessions, setFactsSessions] = useState<SessionsLoad>({ state: "loading" });
  useEffect(() => {
    if (!factsHead) return;
    setFactsSessions({ state: "loading" });
    const abort = new AbortController();
    request<unknown>(`api/facts/sessions?${factsSelector}`, undefined, "GET", abort.signal)
      .then((body) => {
        const answer = parseSessionsAnswer(body);
        if (!abort.signal.aborted)
          setFactsSessions(answer ? { state: "answered", answer } : { state: "request-failed" });
      })
      .catch(() => {
        if (!abort.signal.aborted) setFactsSessions({ state: "request-failed" });
      });
    return () => abort.abort();
  }, [factsHead, factsSelector, ended]);
  // A new comparison base changes patches even when the head stays the same.
  const factsPatches = useMemo(() => {
    const cache = new Map<string, Promise<string | null>>();
    return (path: string) => {
      const key = `${factsHead}:${factsBase}:${factsMergeBase}:${path}`;
      let pending = cache.get(key);
      if (!pending) {
        pending = request<{ patch: string | null }>(
          `api/facts/patch?${factsSelector}&path=${encodeURIComponent(path)}`,
        )
          .then((body) => body.patch)
          .catch(() => {
            cache.delete(key);
            return null;
          });
        cache.set(key, pending);
      }
      return pending;
    };
  }, [factsSelector, factsHead, factsBase, factsMergeBase]);
  const factsCommits = useMemo(
    () => localCommitLoaders("api/facts", factsSelector),
    // A new comparison base is another document, whose commits are read anew.
    [factsSelector, factsBase, factsMergeBase],
  );
  const versionCommits = useMemo(() => localCommitLoaders("api", query), [query]);
  const factsMode = !doc && wantsFacts && facts.state !== "unavailable";
  const lists = viewedDocument
    ? sessionLists(
        sessions?.query === query && sessions.version === sessionsVersion
          ? sessions.load
          : { state: "loading" },
        viewedDocument,
      )
    : !factsMode
      ? null
      : shownFacts
        ? sessionLists(factsSessions, shownFacts)
        : facts.state === "failed"
          ? { sessions: { status: "failed" as const }, commits: null }
          : { sessions: { status: "loading" as const }, commits: { status: "loading" as const } };
  const patches = useMemo(() => {
    const cache = new Map<string, Promise<string | null>>();
    return (path: string, version: number) => {
      const key = `${version}:${path}`;
      let pending = cache.get(key);
      if (!pending) {
        pending = request<{ patch: string | null }>(
          `api/patch?${selector(clone, pr.number, version)}&path=${encodeURIComponent(path)}`,
        )
          .then((body) => body.patch)
          .catch(() => {
            cache.delete(key);
            return null;
          });
        cache.set(key, pending);
      }
      return pending;
    };
  }, [clone, pr.number]);
  // A file's whole diff for the Files pane, for the version on screen; kept
  // the same function while it is, so an opened file is not read again.
  const filesVersion = viewedDocument?.review.version ?? 0;
  const filePatches = useCallback(
    (path: string) => patches(path, filesVersion),
    [patches, filesVersion],
  );
  const attachments = useMemo(
    () => (id: string, document?: ReviewDocument) =>
      appURL(
        `api/attachments/${encodeURIComponent(id)}?${selector(clone, pr.number, document?.review.version)}`,
      ),
    [clone, pr.number],
  );
  return (
    <ReviewBoundary key={`${clone}:${pr.number}`}>
      <AttachmentUrlProvider resolve={attachments}>
        <div className="ask-layout">
          <div className="ask-main" inert={narrow && questionsOpen ? true : undefined}>
            <RepositoryColourDefinitions value={repositoryColours}>
              <CodeIntelContext.Provider value={showingDraft ? null : query}>
                <ReviewHosts tileHost={tileHost} files={repositoryFiles}>
                  <ReviewViewer
                    document={shownDocument}
                    openSource={(anchor) => {
                      // The description and other pull requests of this repository
                      // open here; the chip's link to GitHub is the fallback.
                      if (anchor.type === "pr_body") {
                        setDescription({ section: anchor.section ?? undefined });
                        return true;
                      }
                      if (anchor.type === "pr") {
                        navigate(
                          appURL(
                            `?${back.prefix}${clone ? `clone=${encodeURIComponent(clone)}` : `repository=${encodeURIComponent(pr.repository)}`}&pr=${anchor.number}`,
                          ),
                        );
                        return true;
                      }
                      return false;
                    }}
                    openRepositoryFile={
                      // A draft is no saved version, so the daemon has no
                      // document to read its files for; its chips keep GitHub.
                      showingDraft
                        ? undefined
                        : (reference) => {
                            const document = viewedDocument ?? shownDocument;
                            if (!document) return false;
                            setRepositoryFile({
                              reference,
                              source: `api/file?${query}`,
                              href: contextRefUrl(document, reference.path),
                            });
                            return true;
                          }
                    }
                    history={showingDraft ? undefined : history}
                    versions={showingDraft ? [] : versions.filter((v) => v !== doc?.review.version)}
                    loadVersion={showingDraft ? undefined : loadVersion}
                    versionsFailed={
                      historyFailed && !showingDraft
                        ? { retry: () => setRetry((n) => n + 1) }
                        : undefined
                    }
                    contextPending={contextPending}
                    onRetryDetails={retryDetails}
                    steps={steps}
                    places={places}
                    detailsChecks={(shown) =>
                      liveDetailsChecks(
                        shown,
                        {
                          repository: pr.repository,
                          number: pr.number,
                          head_sha: pr.head_sha,
                          url: pr.url,
                          canRetry: pr.viewer_can_push === true,
                        },
                        liveChecks,
                      )
                    }
                    liveThreads={(shown) =>
                      shown.review.repository === pr.repository &&
                      shown.review.pull_request === pr.number
                        ? threadsNow
                        : null
                    }
                    foldSidePane={questionsOpen && tight}
                    sidePaneKey={SIDE_PANE_KEY}
                    header={{
                      pullRequest: {
                        number: pr.number,
                        title: pr.title,
                        repository: pr.repository,
                        url: pr.url,
                        state: pr.state.toLowerCase(),
                        ...(pr.head_ref && pr.base_ref
                          ? { branches: { head: pr.head_ref, base: pr.base_ref } }
                          : {}),
                        ...pullRequestLines(pr, doc),
                      },
                      back: { href: back.href, label: back.label },
                      generation: { state: generationState, rewriting: generating && Boolean(doc) },
                      actions: refreshButton,
                      // The pull request's description and the stacks and groups it
                      // belongs to, under the title with its other facts rather than
                      // as a notice over the review. Its linked issues are a group
                      // of the rail, below Commits.
                      subtitle: (
                        <>
                          <Button
                            variant="secondary"
                            size="tiny"
                            aria-keyshortcuts="d"
                            title="Show the pull request description"
                            className="gap-1.5 font-normal whitespace-nowrap text-secondary"
                            onClick={() => setDescription({})}
                          >
                            <SummaryIcon size={13} className="flex-none text-tertiary" />
                            PR description
                            <kbd aria-hidden="true" className="key-hint">
                              d
                            </kbd>
                          </Button>
                          {kept ? (
                            <span
                              className="local-kept-note"
                              title={`Checked ${formatDate(kept.kept_at)}: ${kept.reason}`}
                            >
                              Still applies to the newer commits
                            </span>
                          ) : null}
                          {groups.map((group) => (
                            <ViewerLink
                              key={group.id}
                              href={appURL(`?${back.prefix}group=${encodeURIComponent(group.id)}`)}
                              className="local-group-link"
                              title={`Open the ${group.stack ? "stack" : "group"}`}
                            >
                              <StackIcon size={14} className="flex-none" />
                              <span className="local-group-link-kind">
                                {group.stack ? "Stack" : "Group"}
                              </span>
                              <span className="local-group-link-name">{group.name}</span>
                            </ViewerLink>
                          ))}
                        </>
                      ),
                      // The review units it is part of, each folded to a line
                      // under the head. The slot's name is historical: it is the
                      // head's last, ruled line, whatever it holds.
                      statistics:
                        units.length > 0 ? (
                          <PartOf
                            units={units}
                            repository={pr.repository}
                            number={pr.number}
                            linkPrefix={back.prefix}
                            approvedVia={approvedVia}
                            approvals={unitApprovals}
                          />
                        ) : undefined,
                      // Generating the review again is about the review, so it sits
                      // with its versions.
                      versionActions: doc
                        ? [
                            {
                              label: generating
                                ? starting
                                  ? "Starting review…"
                                  : job?.state === "queued"
                                    ? "Review queued"
                                    : "Generating review…"
                                : "Regenerate review",
                              onSelect: generate,
                              disabled: generating || entry.needs_clone,
                            },
                          ]
                        : undefined,
                      // Without a review, the button in the page's middle generates it.
                      // The GitHub state leads, so a reader sees why a fix, a re-run or an
                      // update is offered; a fix comes first of those, re-running checks
                      // and updating the branch are its smaller remedies.
                      beside:
                        doc ||
                        canReview ||
                        pullRequestStates(entry).length > 0 ||
                        (fix && fixLabelText) ||
                        canMerge(entry) ||
                        canRerunChecks(entry) ||
                        canUpdateBranch(entry) ? (
                          // The pull request's state stays by the version and its age,
                          // holding its remedies (a fix, re-running the checks, updating
                          // the branch) in its menu; Ask and Merge stay at the row's end.
                          <div
                            data-tour="review-actions"
                            className="flex flex-wrap items-center gap-x-4 gap-y-2"
                          >
                            <StatusMenu
                              entry={entry}
                              items={[
                                ...(fix && fixLabelText && !fixing && !fixStarting
                                  ? [{ label: fixLabelText, onSelect: () => fix() }]
                                  : []),
                                ...(canRerunChecks(entry)
                                  ? [{ label: "Re-run checks", onSelect: () => setRerunning(true) }]
                                  : []),
                                ...(canUpdateBranch(entry)
                                  ? [{ label: "Update branch…", onSelect: () => setUpdating(true) }]
                                  : []),
                              ]}
                            />
                            {fixing || fixStarting ? (
                              <span className="inline-flex items-center gap-1.5 text-xs text-secondary">
                                <LiveDot />
                                {fixing ? "Fixing" : "Starting the fix"}
                              </span>
                            ) : null}
                            <div className="ml-auto flex flex-wrap items-center gap-2">
                              {earlier?.length ? (
                                <Button
                                  variant="secondary"
                                  size="compact"
                                  aria-pressed={questionsOpen}
                                  data-questions-button=""
                                  title="Questions asked of the review's agent before the session panel, read-only"
                                  onClick={() =>
                                    questionsOpen ? closeQuestions() : setQuestions(true)
                                  }
                                >
                                  Earlier questions
                                </Button>
                              ) : null}
                              <Button
                                variant="secondary"
                                size="compact"
                                aria-keyshortcuts="a"
                                title="Ask an agent about this pull request in the session panel"
                                onClick={() => ask()}
                              >
                                Ask
                                <kbd aria-hidden="true" className="key-hint">
                                  a
                                </kbd>
                              </Button>
                              {canReview ? (
                                <ReviewButton
                                  entry={entry}
                                  count={pendingCount}
                                  review={setReviewing}
                                />
                              ) : null}
                              {canMerge(entry) ? (
                                <Button
                                  size="compact"
                                  aria-keyshortcuts="m"
                                  onClick={() => setMerging(true)}
                                >
                                  Merge…
                                  <kbd aria-hidden="true" className="key-hint">
                                    m
                                  </kbd>
                                </Button>
                              ) : null}
                            </div>
                          </div>
                        ) : null,
                    }}
                    placeholder={
                      entry.needs_clone ? (
                        <div className="local-review-empty">
                          <h2>Needs a local clone</h2>
                          <CloneActions repository={pr.repository} changed={changed} />
                        </div>
                      ) : generating ? (
                        <section aria-label="Review generation" className="local-review-empty">
                          <LiveDot />
                          <h2 role="status">
                            {starting
                              ? "Starting the review"
                              : job?.state === "queued"
                                ? "Review queued"
                                : "Generating the review"}
                          </h2>
                          <p>
                            {!starting && job && automaticLabel(job)
                              ? `${automaticLabel(job)}. `
                              : ""}
                            This page updates when it is ready.
                          </p>
                          {!starting && job ? <CancelJob job={job} changed={changed} /> : null}
                        </section>
                      ) : failed && entry.version_count > 0 ? (
                        <div className="local-review-empty">
                          <h2>The saved review couldn't be read</h2>
                          <Button size="compact" onClick={() => setRetry((n) => n + 1)}>
                            Retry review
                          </Button>
                        </div>
                      ) : entry.version_count > 0 ? (
                        <div className="local-review-empty">
                          <LoadingStatus block>Loading review…</LoadingStatus>
                        </div>
                      ) : job && job.state !== "completed" && !isActiveJob(job) ? (
                        <div className="local-review-empty">
                          <GenerationOutcome job={job} />
                          <Button size="compact" onClick={generate}>
                            {job.state === "failed" ? "Try again" : "Generate review"}
                          </Button>
                        </div>
                      ) : (
                        <div className="local-review-empty">
                          <h2>No review yet</h2>
                          <p>Generate one to see this pull request's summary, risks and changes.</p>
                          {tooLargeNote ? <p role="note">{tooLargeNote}</p> : null}
                          <Button size="compact" onClick={generate}>
                            Generate review
                          </Button>
                        </div>
                      )
                    }
                    detailsFooter={(document) => (
                      <GeneratedBy
                        saved={provenance.find((p) => p.version === document.review.version)}
                        entry={entry}
                        version={document.review.version}
                        job={job}
                      />
                    )}
                    notices={
                      <>
                        {archivedNotice}
                        {fixState.error ? (
                          <Alert>Couldn't start the fix: {fixState.error}</Alert>
                        ) : null}
                        {showFix && fixJob ? (
                          <FixNotice
                            key={fixJob.id}
                            job={fixJob}
                            changed={changed}
                            dismiss={fixing ? undefined : () => dismissFix(fixJob.id)}
                          />
                        ) : null}
                        <FixRuns runs={earlierRuns} earlier={showFix} />
                        {factsMode && facts.state === "failed" ? (
                          <Alert>
                            {facts.rateLimited
                              ? "GitHub's rate limit is reached, so this pull request's checks, sessions and files load once it resets."
                              : "This pull request's checks, sessions and files couldn't be read."}{" "}
                            <RetryButton onClick={() => setFactsRetry((n) => n + 1)} />
                          </Alert>
                        ) : null}
                        {entry.needs_clone && doc ? (
                          <Notice>
                            Needs a local clone. This saved review remains available.
                            <CloneActions repository={pr.repository} changed={changed} />
                          </Notice>
                        ) : null}
                        {showingDraft ? (
                          <Notice>
                            Draft — the review is still being written. Sections fill in as they're
                            written.
                          </Notice>
                        ) : null}
                        {job && isActiveJob(job) && (doc || showingDraft) ? (
                          <ReviewJob
                            key={job.id}
                            job={job}
                            changed={changed}
                            saved={Boolean(doc)}
                          />
                        ) : job && doc && job.state !== "completed" ? (
                          <div className="local-job-outcome">
                            <GenerationOutcome job={job} compact />
                          </div>
                        ) : null}
                        {failed && doc ? (
                          <Alert>
                            The latest review could not be read. This saved version remains
                            available.{" "}
                            <Button onClick={() => setRetry((n) => n + 1)}>Retry review</Button>
                          </Alert>
                        ) : null}
                        {/* The job's own card says so, once there is one. */}
                        {generating && doc && !showingDraft && !(job && isActiveJob(job)) ? (
                          <Notice>
                            A new review is being generated. This saved version remains available
                            while it runs.
                          </Notice>
                        ) : null}
                        {gaps}
                        {retryNotices}
                      </>
                    }
                    sessions={
                      (lists && !(showingDraft && doc)) || listed.length > 0
                        ? pullRequestSessions(
                            lists && !(showingDraft && doc)
                              ? lists.sessions
                              : { status: "ready", sessions: [] },
                            listed,
                            (session, focusTurn) =>
                              viewedDocument ? (
                                <Transcript
                                  id={session.id}
                                  query={query}
                                  title={session.title ?? undefined}
                                  focusTurn={focusTurn}
                                />
                              ) : (
                                <Transcript
                                  id={session.id}
                                  query={factsSelector}
                                  route="api/facts/sessions"
                                  title={session.title ?? undefined}
                                  focusTurn={focusTurn}
                                />
                              ),
                            decisions,
                          )
                        : undefined
                    }
                    commits={
                      lists?.commits && !(showingDraft && doc)
                        ? withCommitRows(
                            commitsSlot(
                              lists.commits,
                              viewedDocument ? versionCommits : factsCommits,
                            ),
                            lists.commits,
                          )
                        : undefined
                    }
                    issues={linkedIssuesSlot(linkedIssues, pr)}
                    decisions={
                      decisions
                        ? {
                            count: decisions.total,
                            renderPane: (_actions, open) => (
                              <PullRequestDecisionsPane
                                read={decisions}
                                live={running}
                                heading
                                open={open}
                              />
                            ),
                          }
                        : undefined
                    }
                    facts={shownFacts}
                    comments={
                      canReview
                        ? {
                            count: pendingCount,
                            reveal: revealComments,
                            render: () => (
                              <CommentsPane
                                entry={entry}
                                current={commentOn}
                                composer={composer}
                                setComposer={setComposer}
                                review={setReviewing}
                                fresh={sentReview}
                              />
                            ),
                          }
                        : undefined
                    }
                    files={
                      factsMode
                        ? factsFilesSlot(
                            facts,
                            () => setFactsRetry((n) => n + 1),
                            factsPatches,
                            pr.url,
                            `api/facts/media?${factsSelector}`,
                          )
                        : viewedDocument && !showingDraft
                          ? // Every file of the change, as GitHub's Files changed shows them,
                            // each diff read for the version on screen.
                            documentFilesSlot(
                              viewedDocument.index.hunks,
                              filePatches,
                              `${pr.url}/files`,
                              `api/media?${selector(clone, pr.number, filesVersion)}`,
                            )
                          : undefined
                    }
                    hunkPatches={
                      showingDraft
                        ? doc
                          ? undefined
                          : (path: string) => factsPatches(path)
                        : patches
                    }
                  />
                </ReviewHosts>
              </CodeIntelContext.Provider>
            </RepositoryColourDefinitions>
          </div>
          {questionsOpen && earlier ? (
            <>
              <div className="ask-backdrop" aria-hidden onClick={closeQuestions} />
              <EarlierQuestions
                key={`${clone}:${pr.number}`}
                repository={pr.repository}
                pr={pr.number}
                pullRequestUrl={pr.url}
                conversations={earlier}
                // Citations are drawn from the version on screen, which is an
                // older one while the viewer reads it.
                document={showingDraft ? null : (viewedDocument ?? doc)}
                patches={patches}
                close={closeQuestions}
              />
            </>
          ) : null}
        </div>
        {description ? (
          <DescriptionDialog
            repository={pr.repository}
            number={pr.number}
            section={description.section}
            document={showingDraft ? null : (viewedDocument ?? doc)}
            close={() => setDescription(null)}
          />
        ) : null}
        {repositoryFile ? (
          <RepositoryFileDialog
            reference={repositoryFile.reference}
            source={repositoryFile.source}
            href={repositoryFile.href}
            close={() => setRepositoryFile(null)}
          />
        ) : null}
        {merging ? (
          <MergeDialog entry={entry} close={() => setMerging(false)} merged={changed} />
        ) : null}
        {reviewing ? (
          <ReviewDialog
            entry={entry}
            event={reviewing}
            close={() => setReviewing(null)}
            sent={(url) => {
              // Where it shows: the Comments tab opens on it under Sent.
              setSentReview(url);
              setRevealComments((n) => n + 1);
              void changed();
            }}
          />
        ) : null}
        {rerunning ? (
          <RerunChecksDialog entry={entry} close={() => setRerunning(false)} rerun={changed} />
        ) : null}
        {updating ? (
          <UpdateBranchDialog entry={entry} close={() => setUpdating(false)} updated={changed} />
        ) : null}
        <DetailsRetryDialog retry={details}>
          This pull request comes from a fork or from an author without write access. Retrying its
          details runs your agent on its code. Only continue if you trust it, or if your agent runs
          in an isolated environment.
        </DetailsRetryDialog>
      </AttachmentUrlProvider>
    </ReviewBoundary>
  );
}

/** The size the head shows: GitHub's count of the pull request's lines, or,
 *  from an older daemon that has none, the size of the diff the review
 *  read. */
function pullRequestLines(
  pr: PR,
  doc: ReviewDocument | null | undefined,
): { lines?: { additions: number; deletions: number } } {
  if ((pr.additions ?? 0) > 0 || (pr.deletions ?? 0) > 0)
    return { lines: { additions: pr.additions ?? 0, deletions: pr.deletions ?? 0 } };
  if (doc && (doc.stats.additions > 0 || doc.stats.deletions > 0))
    return { lines: { additions: doc.stats.additions, deletions: doc.stats.deletions } };
  return {};
}

/** A retry of the failed section details of a saved version: a pull
 *  request's (`target.pr`) or a group's or unit's (`target.group`). */
export type DetailsRetry = ReturnType<typeof useDetailsRetry>;

/** The failed section details of `doc`, the latest saved version, and their
 *  retry, `job` being the latest retry of them: while it runs, they read as
 *  being written (`shown`). */
export function useDetailsRetry(
  doc: ReviewDocument | null,
  job: Job | undefined,
  target: { clone: string; pr?: number; group?: string },
  changed: () => Promise<void>,
) {
  const failed = useMemo(
    () =>
      doc?.sections
        .filter((s) => s.derived?.state !== "stale" && sectionDetails(s) === "failed")
        .map((s) => s.id) ?? [],
    [doc],
  );
  const retrying =
    isActiveJob(job) && (job?.version === undefined || job.version === doc?.review.version);
  const shown = useMemo(
    () => (retrying && doc && failed.length > 0 ? retried(doc, failed) : doc),
    [retrying, doc, failed],
  );
  // Why the last retry did not write the details, said until it is dismissed.
  const [headChanged, setHeadChanged] = useState(false);
  const [error, setError] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [starting, setStarting] = useState(false);
  const [watched, setWatched] = useState("");
  useEffect(() => {
    if (job && isActiveJob(job)) setWatched(job.id);
  }, [job?.id, job?.state]);
  const retry = async (confirmIsolation = false) => {
    if (!doc) return;
    setHeadChanged(false);
    setError("");
    setStarting(true);
    try {
      await request("api/jobs", {
        items: [{ ...target, kind: "details", version: doc.review.version }],
        mode: "single",
        ...(confirmIsolation ? { confirm_isolation: true } : {}),
      });
      setConfirming(false);
      await changed();
    } catch (e) {
      if (e instanceof LocalRequestError && e.code === "isolation_required") {
        setConfirming(true);
        return;
      }
      if (
        e instanceof LocalRequestError &&
        (e.code === "head_changed" || e.code === "base_changed")
      )
        setHeadChanged(true);
      else setError(e instanceof Error ? e.message : "The details could not be retried.");
    } finally {
      setStarting(false);
    }
  };
  return {
    failed,
    retrying,
    shown,
    retry,
    job,
    group: Boolean(target.group),
    headChanged,
    error,
    confirming,
    starting,
    cancelConfirm: () => setConfirming(false),
    // The outcome of the retry this page started or saw running, until
    // dismissed.
    outcome: job && job.id === watched && !isActiveJob(job) && job.state !== "completed",
    dismiss: () => setWatched(""),
  };
}

/** What the saved review lacks, sections' details and the context, or that
 *  they are being written again. */
export function DetailsGaps({
  retry,
  onRetry,
  contextMissing = false,
}: {
  retry: DetailsRetry;
  /** Retries the failed sections, as each one's Retry does; absent when
   *  they can't be retried now. */
  onRetry?: () => void;
  contextMissing?: boolean;
}) {
  const missing = retry.failed.length;
  if (!missing && !contextMissing) return null;
  return (
    <Notice
      action={
        // Retries every section that failed, as each section's own Retry does.
        missing && onRetry && !retry.retrying ? (
          <button type="button" disabled={retry.starting} onClick={onRetry}>
            {retry.starting ? "Starting…" : "Retry details"}
          </button>
        ) : null
      }
    >
      {retry.retrying
        ? "Writing the details that couldn't be written."
        : [
            missing
              ? `${missing === 1 ? "1 section" : `${missing} sections`} couldn't be written.`
              : "",
            contextMissing ? "The codebase context couldn't be written." : "",
          ]
            .filter(Boolean)
            .join(" ")}
    </Notice>
  );
}

/** Why a retry of the details did not start or did not write them. */
export function DetailsRetryNotices({
  retry,
  regenerate,
}: {
  retry: DetailsRetry;
  regenerate: ReactNode;
}) {
  return (
    <>
      {retry.headChanged ? (
        <Alert>
          {retry.group
            ? "Pull requests changed since this review (new commits, or pull requests joined or left), so its details can't be retried. Regenerate the review instead."
            : "This pull request changed since this review (new commits on it or on its base), so its details can't be retried. Regenerate the review instead."}{" "}
          {regenerate}
        </Alert>
      ) : null}
      {retry.error ? <Alert>{retry.error}</Alert> : null}
      {retry.outcome && retry.job ? (
        <div className="local-job-outcome">
          {retry.job.reason === "prompts_changed" ? (
            // Only a new review uses the new prompts.
            <Alert>
              {jobReasonText(retry.job.reason)} {regenerate}
            </Alert>
          ) : (
            <GenerationOutcome job={retry.job} compact />
          )}
          <Button variant="secondary" size="compact" onClick={retry.dismiss}>
            Dismiss
          </Button>
        </div>
      ) : null}
    </>
  );
}

/** Asks before a retry runs the agent on code from outside the team;
 *  `children` say whose. */
export function DetailsRetryDialog({
  retry,
  children,
}: {
  retry: DetailsRetry;
  children: ReactNode;
}) {
  const dialog = useModal(retry.confirming);
  if (!retry.confirming) return null;
  return (
    <dialog ref={dialog} onCancel={retry.cancelConfirm} aria-labelledby="retry-isolation-title">
      <h2 id="retry-isolation-title" className="text-lg font-semibold">
        Review code from outside your team?
      </h2>
      <p className="my-3">{children}</p>
      <div className="flex justify-end gap-2">
        <Button variant="ghost" size="compact" onClick={retry.cancelConfirm}>
          Cancel
        </Button>
        <Button size="compact" disabled={retry.starting} onClick={() => void retry.retry(true)}>
          {retry.starting ? "Starting…" : "Retry anyway"}
        </Button>
      </div>
    </dialog>
  );
}

/** The document with its failed sections marked as being written while a
 *  retry of their details runs. */
function retried(doc: ReviewDocument, ids: string[]): ReviewDocument {
  const copy: ReviewDocument = {
    ...doc,
    sections: doc.sections.map((s) =>
      ids.includes(s.id) ? { ...s, details: "pending" as const } : s,
    ),
  };
  // The baum.review/2 document the tabs read reads as being written too.
  const review = servedReview(doc);
  return review
    ? withReview(copy, {
        ...review,
        sections: review.sections.map((s) =>
          ids.includes(s.id) ? { ...s, details: "pending" as const } : s,
        ),
      })
    : copy;
}

/** What the review's tiles and its context's files read from the page: the
 *  tile host, and the route repository files are read from. */
function ReviewHosts({
  tileHost,
  files,
  children,
}: {
  tileHost: TileHost;
  files: RepositoryFileSources | null;
  children: ReactNode;
}) {
  return (
    <TileHostContext.Provider value={tileHost}>
      <RepositoryFileSourceContext.Provider value={files}>
        {children}
      </RepositoryFileSourceContext.Provider>
    </TileHostContext.Provider>
  );
}

class ReviewBoundary extends Component<{ children: ReactNode }, { failed: boolean; why: string }> {
  override state = { failed: false, why: "" };
  static getDerivedStateFromError(error: unknown) {
    // The first line of what threw, so the notice says more than that
    // something did; the whole error, with its stack, goes to the console.
    const why = error instanceof Error ? error.message : String(error);
    return { failed: true, why: why.split("\n")[0]?.slice(0, 200) ?? "" };
  }
  override componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error("The review page could not be drawn:", error, info.componentStack);
  }
  override render() {
    return this.state.failed ? (
      <Alert>
        The stored document could not be rendered.{" "}
        {this.state.why ? <span className="text-secondary">({this.state.why})</span> : null}{" "}
        <Button onClick={() => this.setState({ failed: false, why: "" })}>Retry rendering</Button>
      </Alert>
    ) : (
      this.props.children
    );
  }
}

/** Where the review being read came from, at the foot of its Details: the
 *  harness and model, and the job that generated it while the jobs list
 *  still has it. */
/** The pull request's GitHub state beside the version, as a menu of what can
 *  be done about it (`items`): a fix, re-running its checks, updating its
 *  branch. Without any it is the state alone, as text. */
function StatusMenu({ entry, items }: { entry: Entry; items: MenuItem[] }) {
  const menu = useContextMenu();
  const ref = useRef<HTMLButtonElement>(null);
  if (pullRequestStates(entry).length === 0) return null;
  if (items.length === 0) return <PullRequestState entry={entry} />;
  const open = menu.anchor !== null && menu.anchor === ref.current;
  return (
    <>
      <button
        ref={ref}
        type="button"
        className="local-status-menu"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menu.id : undefined}
        onClick={(event) => {
          // A click on the open menu's own button closes it, as the row menus do.
          const button = event.currentTarget;
          if (button.dataset.closing !== undefined) delete button.dataset.closing;
          else menu.openFrom(button, items, "Pull request actions");
        }}
        onPointerLeave={(event) => delete event.currentTarget.dataset.closing}
      >
        <PullRequestState entry={entry} />
        <ChevronDownIcon size={12} className="flex-none text-tertiary" />
      </button>
      {menu.menu}
    </>
  );
}

export function GeneratedBy({
  saved,
  entry,
  version,
  job,
}: {
  saved: Provenance | undefined;
  entry: Entry;
  version: number;
  job: Job | undefined;
}) {
  if (!saved) return null;
  const latest = version === entry.latest?.version;
  const made = latest && job?.state === "completed" ? job : null;
  return (
    <p className="local-generated-by">
      Generated with {latest && entry.latest ? `${entry.latest.backend} · ` : ""}
      {saved.model}
      {saved.prompt_source ? (
        <>
          {" · "}
          Custom prompt ({saved.prompt_source === "repository" ? "this repository" : "global"})
        </>
      ) : null}
      {made ? (
        <>
          {" · "}
          <a
            href={jobHref(made)}
            onClick={(event) => {
              event.preventDefault();
              navigate(event.currentTarget.href);
            }}
          >
            View job
          </a>
        </>
      ) : null}
    </p>
  );
}
/** What became of the PR's last generation that did not complete: what
 *  happened in a sentence, and the generator's own words behind a toggle. */
export function GenerationOutcome({ job, compact = false }: { job: Job; compact?: boolean }) {
  const failed = job.state === "failed";
  const details = job.kind === "details";
  const title = details
    ? failed
      ? "The details couldn't be written"
      : "Writing the details was stopped"
    : failed
      ? compact
        ? "The latest regeneration failed"
        : "The review couldn't be generated"
      : job.state === "interrupted"
        ? "Review generation was interrupted"
        : "Review generation was cancelled";
  const started = automaticLabel(job);
  return (
    <section aria-label="Review generation" className="local-outcome">
      <span className={failed ? "local-outcome-icon failed" : "local-outcome-icon"}>
        <WarningIcon size={16} />
      </span>
      <div className="min-w-0">
        <h2 role="status">{title}</h2>
        {job.reason ? <p>{jobReasonText(job.reason, job.kind, job.unit)}</p> : null}
        {started ? <p className="local-outcome-meta">{started}</p> : null}
        {job.detail ? (
          <details>
            <summary>What happened</summary>
            <pre>{job.detail}</pre>
          </details>
        ) : null}
      </div>
    </section>
  );
}
/** Stops the PR's queued or running job. */
export function CancelJob({ job, changed }: { job: Job; changed: () => Promise<void> }) {
  const [cancelling, setCancelling] = useState(false);
  const [error, setError] = useState("");
  return (
    <>
      <Button
        variant="secondary"
        size="compact"
        disabled={cancelling}
        onClick={() => {
          setCancelling(true);
          setError("");
          void request(`api/jobs/${encodeURIComponent(job.id)}/cancel`, {})
            .then(changed)
            .catch(() => setError("The job could not be cancelled. Try again."))
            .finally(() => setCancelling(false));
        }}
      >
        {cancelling ? "Cancelling…" : "Cancel job"}
      </Button>
      {error ? <Alert>{error}</Alert> : null}
    </>
  );
}
/** While the daemon writes a review in stages it holds a draft of it, the
 *  latest read here each time the job counts a new one. It is never a
 *  version: nothing is saved, listed or asked about until published. With
 *  `tiles` it is read as a pull request's page reads its review (in tiles),
 *  else as served, as a group's or a unit's page reads its own; `key` reads
 *  it again when it changes. */
export function useJobDraft(
  job: Job | undefined,
  tiles: boolean,
  key?: unknown,
): ReviewDocument | null {
  const count = isActiveJob(job) ? (job?.draft ?? 0) : 0;
  const [draft, setDraft] = useState<ReviewDocument | null>(null);
  useEffect(() => {
    if (!job || count === 0) {
      setDraft(null);
      return;
    }
    const abort = new AbortController();
    request<Partial<TilesAnswer>>(
      `api/jobs/${encodeURIComponent(job.id)}/draft${tiles ? "?tiles=1" : ""}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then((body) => {
        if (abort.signal.aborted || !Array.isArray(body.document?.sections)) return;
        setDraft(tiles ? tiledDocument(body as TilesAnswer) : readableDocument(body.document!));
      })
      .catch(() => {
        /* The draft is gone, or the next one is on its way. */
      });
    return () => abort.abort();
  }, [job?.id, count, tiles, key]);
  return draft;
}
/** A new version being generated above the review the reader is on. */
export function ReviewJob({
  job,
  changed,
  saved = true,
}: {
  job: Job;
  changed: () => Promise<void>;
  /** A saved version stays readable while this one is written. */
  saved?: boolean;
}) {
  const started = automaticLabel(job);
  return (
    <section aria-label="Review generation" className="local-job-outcome">
      <LiveDot />
      <div className="min-w-0 flex-1">
        <p role="status" className="font-medium">
          {job.state === "queued" ? "New version queued" : "Generating a new version"}
          {/* The title already says it generates; another phase is news. */}
          {job.state === "running" && job.phase && job.phase !== "generating" ? (
            <span className="font-normal text-tertiary"> · {reviewPhase(job)}</span>
          ) : null}
        </p>
        {started || saved ? (
          <p className="text-tertiary">
            {[started, saved ? "The saved version stays available while it runs." : ""]
              .filter(Boolean)
              .join(". ")}
          </p>
        ) : null}
      </div>
      <CancelJob job={job} changed={changed} />
    </section>
  );
}
