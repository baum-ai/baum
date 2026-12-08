import { useCallback, useEffect, useMemo, useId, useRef, useState } from "react";
import { ReviewViewer, type ReviewSteps } from "@baum/viewer/components/review-viewer";
import {
  ChevronLeftIcon,
  ChevronRightIcon,
  MergeIcon,
  StackIcon,
} from "@baum/viewer/components/icons";
import { documentFilesSlot } from "./facts";
import { Alert, Badge, Button, LiveDot } from "@baum/viewer/components/ui";
import { Empty } from "@baum/viewer/components/states";
import { useHistoryView } from "@baum/viewer/use-review-version";
import { ViewerLink, useUrlState } from "@baum/viewer/navigation";
import {
  contextRefUrl,
  type ReviewContextRef,
  type ReviewDocument,
} from "@baum/viewer/review-document";
import { RepositoryFileDialog } from "./repository-file";
import { type RepositoryFileSources, RepositoryFileSourceContext } from "./repository-file-source";
import {
  MAX_GROUP_MEMBERS,
  appURL,
  backTo,
  automaticLabel,
  doneSection,
  generateGroup,
  groupKind,
  groupDocumentRequest,
  groupDetailsJob,
  groupJob,
  isActiveJob,
  request,
  sameRepository,
  UNIT_SCOPERS,
  type Clone,
  type Entry,
  type Job,
  type LiveSession,
  type Provenance,
  type ReviewGroup,
} from "./api";
import { PullRequestState } from "./inbox";
import { CloneActions } from "./repositories";
import {
  CancelJob,
  DetailsGaps,
  DetailsRetryDialog,
  DetailsRetryNotices,
  GenerationOutcome,
  ReviewJob,
  useDetailsRetry,
  useJobDraft,
} from "./review";
import { ConfirmDialog, NameDialog } from "./group-dialogs";
import { Notice, PageBar, RefreshButton, type RefreshRun, usePageRefreshAction } from "./shell";
import { StackOverview, type StackMember } from "./stack-overview";
import { useVersionLoader } from "./version-cache";
import { useViewPlaces } from "./review-view/places";
import {
  openActiveBlock,
  reviewKeyStep,
  SIDE_PANE_KEY,
  toggleActiveBlock,
  useShortcuts,
} from "./shortcuts";
import { LoadingStatus, NineDots } from "./nine-dots";
import { listedForGroup, useGroupRail, type RailMember } from "./group-rail";
import { useLiveThreadsOf } from "./threads";
import { kindLabel, UnitAbout, useUnit } from "./units";
import { UnitApproveButton } from "./unit-approval";
import { UnitMergeButton } from "./unit-merge";
import { isPersons, useUnitEdit } from "./unit-edit";
import { PRIMARY } from "./action-classes";

const errorText = (error: unknown) =>
  error instanceof Error ? error.message : "Local request failed.";
const reviewStatus: Record<string, string> = {
  no_review: "No review",
  current: "Review current",
  outdated: "Review outdated",
  generating: "Generating review",
  failed: "Review failed",
};
/** "#8", "#8 and #9", "#7, #8 and #9". */
function numberList(numbers: number[]) {
  const named = numbers.map((n) => `#${n}`);
  return named.length > 1
    ? `${named.slice(0, -1).join(", ")} and ${named[named.length - 1]}`
    : (named[0] ?? "");
}

/** What changed in a group's or unit's review version since `previous`, the
 *  version before it, for its line in the version menu: pull requests that
 *  joined, left or were pushed to, commits without a pull request that
 *  joined or left, and approvals given or withdrawn. The first version says
 *  what it covered. */
export function versionNote(
  { members = [], commits = [], approved }: Provenance,
  previous?: Provenance,
  done: number[] = [],
): string {
  const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
  if (!previous) {
    return [
      `First review of ${count(members.length, "pull request", "pull requests")}`,
      commits.length ? count(commits.length, "commit", "commits") : "",
    ]
      .filter(Boolean)
      .join(" and ");
  }
  const before = new Map((previous.members ?? []).map((m) => [m.number, m.head_sha]));
  const now = new Set(members.map((m) => m.number));
  const joined = members.filter((m) => !before.has(m.number)).map((m) => m.number);
  const left = [...before.keys()].filter((n) => !now.has(n));
  const pushed = members
    .filter((m) => before.has(m.number) && before.get(m.number) !== m.head_sha)
    .map((m) => m.number);
  const earlier = previous.commits ?? [];
  const commitsJoined = commits.filter((c) => !earlier.includes(c)).length;
  const commitsLeft = earlier.filter((c) => !commits.includes(c)).length;
  // Approvals compare only when both versions recorded them.
  const was = previous.approved;
  const approvedNow = approved && was ? approved.filter((n) => !was.includes(n)) : [];
  // A member that merged or closed since is recorded approved only while
  // open, so its approval is not withdrawn: `done` are those no longer open.
  const withdrawn =
    approved && was
      ? was.filter((n) => now.has(n) && !approved.includes(n) && !done.includes(n))
      : [];
  const changes = [
    joined.length ? `${numberList(joined)} joined` : "",
    left.length ? `${numberList(left)} left` : "",
    pushed.length ? `${numberList(pushed)} pushed` : "",
    commitsJoined ? `${count(commitsJoined, "commit", "commits")} joined` : "",
    commitsLeft ? `${count(commitsLeft, "commit", "commits")} left` : "",
    approvedNow.length ? `${numberList(approvedNow)} approved` : "",
    withdrawn.length ? `${numberList(withdrawn)} no longer approved` : "",
  ].filter(Boolean);
  return changes.length ? changes.join(" · ") : "Same pull requests as the version before";
}

/** What a stack group says of a member that is no longer open. */
const landedLabel: Record<string, string> = {
  merged: "Merged",
  closed: "Closed",
  unknown: "No longer open",
};

/** What a group's or unit's review (`word`) waits for while its members'
 *  reviews run. */
function waitingText(numbers: number[], word: string) {
  return `A ${word} review builds on each pull request's own review. ${numberList(numbers)} ${
    numbers.length === 1 ? "is" : "are"
  } being reviewed first; the ${word} review starts when ${
    numbers.length === 1 ? "it finishes" : "they finish"
  }.`;
}

type GroupPageProps = {
  group: ReviewGroup;
  /** The inbox's entries, with generating ones marked. */
  entries: Entry[];
  jobs: Job[];
  clones: Clone[];
  cloneFor: (entry: Entry) => string;
  /** Sessions in progress, for the Sessions row. */
  live?: LiveSession[];
  revision: number;
  changed: () => Promise<void>;
  /** Reads the group's repository from GitHub again, from the head's refresh. */
  refresh?: (run: RefreshRun) => Promise<unknown>;
  /** Every group and unit, for the units a unit can be combined with. */
  others?: ReviewGroup[];
  /** Whether automatic reviews are on for the group's repository, which
   *  reviews a unit once its members' reviews are done; undefined until the
   *  setting has loaded. */
  automatic?: boolean;
};

/** A review group's page: a stack's overview, or the combined review of a
 *  group a person made. */
export function GroupPage(props: GroupPageProps) {
  return props.group.stack ? <StackPage {...props} /> : <GroupReviewPage {...props} />;
}

/** Where a stack's pull request stands on its page: its review, and the
 *  review's risk. */
function stackMemberState(entry: Entry): { text: string; tone: string } {
  const status = reviewStatus[entry.status] ?? entry.status;
  const score = entry.risk_score?.score;
  const text = score != null ? `${status} · Risk ${score} of 5` : status;
  switch (entry.status) {
    case "generating":
      return { text, tone: "working" };
    case "failed":
      return { text, tone: "fix" };
    case "no_review":
      return { text, tone: "waiting" };
    default:
      return { text, tone: "review" };
  }
}

/** A stack's page: its overview, with each pull request opening its own
 *  review page. A stack has no combined review: it is approved at its
 *  members' own reviews, and merged, as any unit is. */
function StackPage({ group, entries, cloneFor, refresh, revision, changed }: GroupPageProps) {
  usePageRefreshAction(refresh);
  const { unit } = useUnit(group.id, `${group.updated_at}:${revision}`);
  const url = useUrlState();
  const back = backTo(url.search);
  const memberHref = (entry: Entry) => {
    const cloneId = cloneFor(entry);
    return appURL(
      `?${back.prefix}${cloneId ? `clone=${encodeURIComponent(cloneId)}` : `repository=${encodeURIComponent(entry.pull_request.repository)}`}&pr=${entry.pull_request.number}`,
    );
  };
  const read = (number: number) => {
    const same = entries.filter(
      (e) =>
        sameRepository(e.pull_request.repository, group.repository) &&
        e.pull_request.number === number,
    );
    return same.find((e) => !e.historical) ?? same[0];
  };
  const members: StackMember[] = [
    ...(group.landed ?? []).map(({ number, state }) => {
      const entry = read(number);
      return {
        number,
        entry,
        state: {
          text: landedLabel[state] ?? "No longer open",
          tone: state === "merged" ? "merged" : "waiting",
        },
        href: entry ? memberHref(entry) : undefined,
      };
    }),
    ...group.members.flatMap((number) => {
      const entry = read(number);
      return entry
        ? [{ number, entry, state: stackMemberState(entry), href: memberHref(entry) }]
        : [];
    }),
  ];
  return (
    <section className="local-stack-page">
      <PageBar
        title={group.name}
        back={
          <ViewerLink
            href={back.href}
            className="local-page-back"
            aria-label={`Back to ${back.label}`}
            title={`Back to ${back.label} (Esc)`}
          >
            <ChevronLeftIcon size={18} />
            <kbd aria-hidden="true" className="key-hint">
              Esc
            </kbd>
          </ViewerLink>
        }
        actions={
          <div className="flex items-center gap-2">
            {unit?.pull_requests.some((p) => p.state === "open") ? (
              <UnitApproveButton
                id={group.id}
                repository={group.repository}
                version={0}
                unit={unit}
                noun="stack"
                entries={entries.filter((e) =>
                  sameRepository(e.pull_request.repository, group.repository),
                )}
              />
            ) : null}
            {/* Mounted whatever the stack's state, so its dialog outlives the
                last merge; the button shows while one is open. */}
            {unit ? (
              <UnitMergeButton
                unit={unit}
                entries={entries.filter((e) =>
                  sameRepository(e.pull_request.repository, group.repository),
                )}
                changed={changed}
                noun="stack"
              />
            ) : null}
            {refresh ? <RefreshButton refresh={refresh} label="Refresh from GitHub" /> : null}
          </div>
        }
      />
      {/* The Inbox's panel styles, the page scrolling under its bar. */}
      <div className="upnext-page">
        <div className="upnext-detail">
          <StackOverview
            group={group}
            members={members}
            entries={entries}
            memberHref={memberHref}
            Link={ViewerLink}
            titled={false}
          />
        </div>
      </div>
    </section>
  );
}

/** A review group a person made, or a review unit: one combined review of
 *  its member pull requests. A group's members and the controls that change
 *  them are above it; a unit's intent and members, each with why it is in
 *  the unit, and the person's controls to change it (`useUnitEdit`). */
function GroupReviewPage({
  group,
  entries,
  jobs,
  clones,
  cloneFor,
  live = [],
  revision,
  changed,
  refresh,
  others = [],
  automatic,
}: GroupPageProps) {
  // The refresh key works before the head and its button are drawn.
  usePageRefreshAction(refresh);
  const url = useUrlState();
  const back = backTo(url.search);
  const word = groupKind(group).toLowerCase();
  // Every group is a unit, approved and merged as one.
  const noun = group.unit ? "unit" : "group";
  const unitRead = useUnit(group.id, `${group.updated_at}:${revision}`);
  const unit = unitRead.unit;
  // A unit no longer shown keeps its saved reviews readable here, and
  // nothing on its page changes, approves, merges or reviews it again.
  const readOnly = Boolean(group.read_only);
  // A person changes a unit here: it becomes theirs.
  const editing = useUnitEdit({
    group,
    unit: group.unit && !readOnly ? unit : null,
    entries,
    others,
    changed,
  });
  // A unit with fewer than two open or merged pull requests has no review of
  // its own: its one pull request's review stands in for it, and with none
  // there is nothing to review. Beside commits without a pull request, one
  // pull request has a unit review.
  const reviewable = unit?.pull_requests.filter((p) => p.state === "open" || p.state === "merged");
  const unreviewable = Boolean(
    group.unit && reviewable && reviewable.length < ((unit?.commits?.length ?? 0) > 0 ? 1 : 2),
  );
  const single = unreviewable ? reviewable?.[0] : undefined;
  // Why a unit has no review of its own, for its page in place of one.
  const noReview = !unreviewable
    ? null
    : single
      ? single.state === "merged"
        ? {
            title: "One merged pull request",
            text: `This unit's only open or merged pull request is #${single.number}, which is merged, so the unit has no review of its own: #${single.number}'s review stands in for it.`,
          }
        : {
            title: "One pull request",
            text: `This unit has one pull request to review, so it has no review of its own: #${single.number}'s review stands in for it.`,
          }
      : unit?.pull_requests.length
        ? {
            title: "Nothing left to review",
            text: "Every pull request in this unit was closed without merging, and a review needs at least one open or merged pull request.",
          }
        : {
            title: "No unit review yet",
            text: "A review needs at least one pull request. This unit holds only commits without one, so it gets a review once a pull request joins it.",
          };
  const job = groupJob(group, jobs);
  const generating = isActiveJob(job);
  // A first review shows its draft as each stage is written, as a pull
  // request's page does; a saved version stays on screen until the new one
  // is saved.
  const draft = useJobDraft(job, false);
  const clone = clones.find((c) => sameRepository(c.repository, group.repository) && c.available);
  const members = group.members.map((number) => {
    const same = entries.filter((e) => sameRepository(e.pull_request.repository, group.repository));
    return {
      number,
      entry:
        same.find((e) => e.pull_request.number === number && !e.historical) ??
        same.find((e) => e.pull_request.number === number),
    };
  });
  const landed = (group.landed ?? []).map(({ number, state }) => ({
    number,
    state,
    entry: entries.find(
      (e) =>
        sameRepository(e.pull_request.repository, group.repository) &&
        e.pull_request.number === number,
    ),
  }));
  const memberHref = (entry: Entry) => {
    const cloneId = cloneFor(entry);
    return appURL(
      `?${back.prefix}${cloneId ? `clone=${encodeURIComponent(cloneId)}` : `repository=${encodeURIComponent(entry.pull_request.repository)}`}&pr=${entry.pull_request.number}`,
    );
  };
  const singleEntry = single && members.find((m) => m.number === single.number)?.entry;
  // Member reviews still running: a group review cannot start before them.
  const reviewing = members.filter((m) => m.entry?.status === "generating").map((m) => m.number);
  const addable = [
    ...new Map(
      entries
        .filter(
          (e) =>
            sameRepository(e.pull_request.repository, group.repository) &&
            !e.historical &&
            e.pull_request.state.toUpperCase() === "OPEN" &&
            !group.members.includes(e.pull_request.number),
        )
        .map((e) => [e.pull_request.number, e]),
    ).values(),
  ];

  const [doc, setDoc] = useState<ReviewDocument | null>(null);
  const showingDraft = draft !== null && !doc && group.version_count === 0;
  // A unit's badge names its kind: the review's change kind beside it says
  // nothing more when it is the same, so a version read leaves it out then.
  const unitKind = group.unit?.kind;
  const readKind = (read: ReviewDocument) =>
    unitKind && read.summary.change_kind === unitKind
      ? { ...read, summary: { ...read.summary, change_kind: "" } }
      : read;
  // Kept the same while the draft is, as the viewer reads its document by
  // identity.
  const shownDraft = useMemo(() => draft && readKind(draft), [draft, unitKind]);
  // The latest version's failed section details, retried as a pull
  // request's are; they read as being written while the retry runs.
  const details = useDetailsRetry(
    doc,
    groupDetailsJob(group, jobs),
    { clone: clone?.id ?? "", group: group.id },
    changed,
  );
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [provenance, setProvenance] = useState<Provenance[]>([]);
  const [historyFailed, setHistoryFailed] = useState(false);
  // Groups and stacks show the full review, whichever review page the
  // reader chose for a pull request.
  const loadVersion = useVersionLoader(
    group.id,
    (version) => groupDocumentRequest(group.id, version).then(readKind),
    doc?.review.version,
  );
  const history = useHistoryView(doc?.review.version, loadVersion);
  // The document on screen: an earlier version read alone, else the latest.
  // Its files, their patches and the files its chips open belong to it.
  const viewedVersion =
    history.selection && !history.selection.compare ? history.selection.version : undefined;
  const viewedDocument = viewedVersion
    ? history.state?.status === "ready"
      ? history.state.document
      : null
    : doc;
  // Where "Where this fits" reads the files it names, whole, at the stack's
  // head, from the group's own file route.
  // Each pane reads its own version's files: two compared versions differ.
  const repositoryFiles = useMemo<RepositoryFileSources>(
    () => (document) => ({
      source: `api/groups/${encodeURIComponent(group.id)}/file?version=${document.review.version}`,
      href: (path) => contextRefUrl(document, path),
    }),
    [group.id],
  );
  // The group review's threads are its members' (removed and landed included), as a
  // snapshot from when it was generated; the Activity tab reads them as
  // GitHub has them now.
  const threadsNow = useLiveThreadsOf(
    group.repository,
    [
      ...new Set([
        ...landed.map(({ number }) => number),
        ...group.members,
        ...(doc?.stack?.members.map(({ number }) => number) ?? []),
        ...(viewedDocument?.stack?.members.map(({ number }) => number) ?? []),
      ]),
    ].map((number) => {
      const same = entries.filter(
        (e) =>
          sameRepository(e.pull_request.repository, group.repository) &&
          e.pull_request.number === number,
      );
      const entry = same.find((e) => !e.historical) ?? same[0];
      return {
        number,
        unresolved: entry?.pull_request.unresolved ?? null,
        capped: entry?.pull_request.unresolved_capped ?? false,
      };
    }),
    revision,
  );
  // Decisions, Sessions and Commits come from the members' own saved reviews:
  // the daemon has no group routes for them.
  const railMembers: RailMember[] = [...landed, ...members].flatMap(({ number, entry }) => {
    const cloneId = entry && entry.version_count > 0 ? cloneFor(entry) : "";
    return cloneId ? [{ number, clone: cloneId }] : [];
  });
  const rail = useGroupRail({
    repository: group.repository,
    members: railMembers,
    numbers: group.members,
    heads: Object.fromEntries(
      [...landed, ...members].map(({ number, entry }) => [
        number,
        entry?.pull_request.head_sha ?? "",
      ]),
    ),
    listed: listedForGroup(live, group.repository, group.members),
    document: doc,
    revision: `${group.version_count}:${group.updated_at}:${revision}`,
  });
  useEffect(() => {
    if (group.version_count === 0) {
      setDoc(null);
      setProvenance([]);
      return;
    }
    const abort = new AbortController();
    setFailed(false);
    groupDocumentRequest(group.id, undefined, abort.signal)
      .then((read) => setDoc(readKind(read)))
      .catch(() => {
        if (!abort.signal.aborted) setFailed(true);
      });
    request<Provenance[]>(
      `api/groups/${encodeURIComponent(group.id)}/versions`,
      undefined,
      "GET",
      abort.signal,
    )
      .then((rows) => {
        setProvenance(rows);
        setHistoryFailed(false);
      })
      .catch(() => {
        if (!abort.signal.aborted) setHistoryFailed(true);
      });
    return () => abort.abort();
  }, [group.id, group.version_count, group.updated_at, revision, retry]);
  const patches = useMemo(() => {
    const cache = new Map<string, Promise<string | null>>();
    return (path: string, version: number, hunk: string) => {
      const key = `${version}:${path}:${hunk}`;
      let pending = cache.get(key);
      if (!pending) {
        pending = request<{ patch: string | null }>(
          `api/groups/${encodeURIComponent(group.id)}/patch?version=${version}&path=${encodeURIComponent(path)}&hunk=${encodeURIComponent(hunk)}`,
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
  }, [group.id]);

  // A file's whole diff for the Files pane, for the version on screen. Each
  // hunk names the member whose comparison changes the file, and the daemon
  // answers that member's whole file patch, so hunks of one member share a
  // patch: each distinct patch is shown once. Kept the same function while
  // the document is, so an opened file is not read again.
  const filePatches = useCallback(
    async (path: string) => {
      if (!viewedDocument) return null;
      const parts = await Promise.all(
        viewedDocument.index.hunks
          .filter((hunk) => hunk.path === path)
          .map((hunk) => patches(path, viewedDocument.review.version, hunk.id)),
      );
      const text = [...new Set(parts.filter((part): part is string => Boolean(part)))];
      return text.length > 0 ? text.join("\n") : null;
    },
    [viewedDocument, patches],
  );

  // Generation. A group review builds on each member's own review: the
  // daemon queues the reviews of members without one ahead of the group's,
  // which starts after them wherever the person goes.
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [confirming, setConfirming] = useState(false);
  // The group's job is queued behind its members' own reviews.
  const waiting = generating && job?.state === "queued" && reviewing.length > 0;
  const needsClone =
    "Needs a local clone. Choose a folder or clone the repository in Repositories.";
  const generate = async (confirm = false) => {
    if (!clone) return;
    setBusy(true);
    setError("");
    try {
      const answer = await generateGroup(clone.id, group.id, confirm);
      setConfirming(answer === "isolation");
      if (answer === "needs_clone") setError(needsClone);
      else if (typeof answer === "object")
        setError(
          `${numberList(answer.missing)} ${answer.missing.length === 1 ? "has" : "have"} no review yet.`,
        );
      else if (answer === "queued") await changed();
    } catch (e) {
      setConfirming(false);
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  // Managing the group.
  const [renaming, setRenaming] = useState(false);
  // A repository file a context chip opened, with its GitHub link.
  const [repositoryFile, setRepositoryFile] = useState<{
    reference: ReviewContextRef;
    version: number;
    href: string;
  } | null>(null);
  // The pull requests start folded under the title.
  const [membersOpen, setMembersOpen] = useState(false);
  const membersId = useId();
  const mergedCount = landed.filter((member) => member.state === "merged").length;
  const [deleting, setDeleting] = useState(false);
  const [manageError, setManageError] = useState("");
  const [managing, setManaging] = useState(false);
  const [removing, setRemoving] = useState<number | null>(null);
  const patch = async (body: { name?: string; members?: number[] }) => {
    await request<ReviewGroup>(`api/groups/${encodeURIComponent(group.id)}`, body, "PATCH");
    await changed();
  };
  const change = async (body: { name?: string; members?: number[] }) => {
    setManaging(true);
    setManageError("");
    try {
      await patch(body);
    } catch (e) {
      setManageError(errorText(e));
    } finally {
      setManaging(false);
    }
  };
  const remove = async () => {
    setManaging(true);
    setManageError("");
    try {
      await request<void>(`api/groups/${encodeURIComponent(group.id)}`, {}, "DELETE");
      setDeleting(false);
      url.update(() => new URLSearchParams());
      await changed();
    } catch (e) {
      setDeleting(false);
      setManageError(errorText(e));
      setManaging(false);
    }
  };

  const generationState = generating
    ? "pending"
    : job?.state === "failed" || job?.state === "interrupted"
      ? "failed"
      : group.version_count === 0
        ? undefined
        : group.outdated
          ? "outdated"
          : "current";
  const regenerate = (
    <Button
      variant="secondary"
      size="compact"
      disabled={generating || busy || !clone}
      onClick={() => void generate()}
    >
      {waiting
        ? "Reviewing pull requests…"
        : generating
          ? job?.state === "queued"
            ? "Review queued"
            : "Generating review…"
          : busy
            ? "Starting…"
            : "Regenerate"}
    </Button>
  );
  const saved = provenance.find((p) => p.version === doc?.review.version);
  // Retries the failed sections' details: each section's Retry and the gaps
  // notice's offer it under the same conditions.
  const retryDetails =
    !readOnly && doc && clone && !showingDraft && !generating && details.failed.length > 0
      ? () => void details.retry()
      : undefined;
  const versionNotes = useMemo(
    () =>
      Object.fromEntries(
        provenance.map((p) => [
          p.version,
          versionNote(
            p,
            // The version before it: the newest older one.
            provenance
              .filter((q) => q.version < p.version)
              .reduce<Provenance | undefined>(
                (a, q) => (!a || q.version > a.version ? q : a),
                undefined,
              ),
            [...(group.unit?.merged ?? []), ...(group.unit?.closed ?? [])],
          ),
        ]),
      ),
    [provenance, group.unit?.merged, group.unit?.closed],
  );
  // As on a pull request's page: j and k step through the review, g
  // generates it again.
  const steps = useRef<ReviewSteps>(null);
  useShortcuts((event) => {
    // Space opens or closes the fold of the block j and k are on.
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
    // As on a pull request's page: j and k (↓ ↑) through the blocks of the
    // section read, Shift+J and Shift+K (Shift+↓ ↑) or ← → between sections.
    const step = reviewKeyStep(event, steps.current);
    if (step) {
      event.preventDefault();
      step.go();
    }
  });
  // The review reads as a pull request's does: Overview, How it works with
  // its sections, then Files changed. A unit review's section of only merged
  // or approved work is done work, read as context.
  const sectionDone = (section: { pull_requests?: number[] }) =>
    doneSection(group, section.pull_requests);
  const places = useViewPlaces({ sectionDone });
  // A section's page names the pull requests it covers, and a section of
  // done work says so, as its row in the rail does.
  const sectionLabels = (section: { pull_requests?: number[] }) =>
    section.pull_requests?.length ? (
      <>
        {sectionDone(section) ? (
          <Badge size="compact" className="opacity-60">
            {sectionDone(section)}
          </Badge>
        ) : null}
        {section.pull_requests.map((number) => {
          const entry = members.find((m) => m.number === number)?.entry;
          return (
            <Badge key={number} size="compact">
              {entry ? <ViewerLink href={memberHref(entry)}>#{number}</ViewerLink> : `#${number}`}
            </Badge>
          );
        })}
      </>
    ) : null;

  return (
    <RepositoryFileSourceContext.Provider value={repositoryFiles}>
      <ReviewViewer
        sidePaneKey={SIDE_PANE_KEY}
        // A file a context chip names opens here, in a dialog over the page,
        // read at the stack's head from the group's own file route.
        openRepositoryFile={(reference) => {
          if (!viewedDocument) return false;
          setRepositoryFile({
            reference,
            version: viewedDocument.review.version,
            href: contextRefUrl(viewedDocument, reference.path),
          });
          return true;
        }}
        document={showingDraft ? shownDraft : details.shown}
        liveThreads={(shown) =>
          sameRepository(shown.review.repository, group.repository) ? threadsNow : null
        }
        history={showingDraft ? undefined : history}
        versions={
          showingDraft
            ? []
            : provenance.map((p) => p.version).filter((v) => v !== doc?.review.version)
        }
        versionNotes={versionNotes}
        loadVersion={showingDraft ? undefined : loadVersion}
        versionsFailed={
          historyFailed && !showingDraft ? { retry: () => setRetry((n) => n + 1) } : undefined
        }
        onRetryDetails={retryDetails}
        steps={steps}
        // Every file of the stack's change, as GitHub's Files changed shows
        // them: a file's diff is its hunks' patches, read when it is opened.
        files={
          viewedDocument
            ? documentFilesSlot(viewedDocument.index.hunks, filePatches, "")
            : undefined
        }
        header={{
          heading: group.name,
          // A unit's kind with it, in one badge: the review's own change kind
          // may stand beside it.
          titleAside: group.unit ? (
            <span className="inline-flex flex-wrap items-center gap-1.5">
              <Badge
                size="compact"
                title={
                  isPersons(group.unit.scoper)
                    ? "You changed this unit"
                    : `Grouped by ${UNIT_SCOPERS.find((s) => s.id === group.unit?.scoper)?.one ?? "baum"}`
                }
              >
                {kindLabel[group.unit.kind] ? `${kindLabel[group.unit.kind]} unit` : "Review unit"}
              </Badge>
              {isPersons(group.unit.scoper) ? (
                <Badge
                  size="compact"
                  tone="info"
                  title="You changed this unit, so baum's scopers leave it as it is."
                >
                  Edited by you
                </Badge>
              ) : null}
            </span>
          ) : group.stack ? (
            <Badge
              size="compact"
              className="gap-1"
              title="baum grouped these stacked pull requests"
            >
              <StackIcon size={12} />
              Stack
            </Badge>
          ) : (
            <Badge size="compact">Review group</Badge>
          ),
          // Its pull requests, folded to a line under the title until asked
          // for, rather than a panel over the review. A unit says why each
          // member is there.
          statistics: group.unit ? (
            <UnitAbout
              read={unitRead}
              intent={group.unit.intent}
              members={group.members.length}
              repository={group.repository}
              linkPrefix={back.prefix}
              edit={editing}
              approved={group.unit.approved}
              own={group.unit.own}
            />
          ) : (
            <div className="local-group-fold">
              <button
                type="button"
                className="local-group-toggle"
                aria-expanded={membersOpen}
                aria-controls={membersId}
                onClick={() => setMembersOpen((open) => !open)}
              >
                <ChevronRightIcon size={12} className="local-group-toggle-chevron" />
                <span>
                  {group.members.length + landed.length} pull requests
                  {mergedCount > 0 ? ` · ${mergedCount} merged` : ""}
                </span>
              </button>
              {membersOpen ? (
                <div id={membersId} className="local-group-fold-body">
                  <section aria-label="Group members" className="local-group-panel">
                    <header className="local-group-head">
                      {addable.length > 0 && group.members.length < MAX_GROUP_MEMBERS ? (
                        <select
                          aria-label="Add pull request"
                          className="local-field local-group-add"
                          value=""
                          disabled={managing}
                          onChange={(event) => {
                            const number = Number(event.target.value);
                            if (number) void change({ members: [...group.members, number] });
                          }}
                        >
                          <option value="">
                            {managing && removing === null ? "Adding…" : "Add…"}
                          </option>
                          {addable.map((e) => (
                            <option key={e.pull_request.number} value={e.pull_request.number}>
                              #{e.pull_request.number} {e.pull_request.title}
                            </option>
                          ))}
                        </select>
                      ) : null}
                    </header>
                    <ul className="local-group-members">
                      {landed.map(({ number, state, entry }) => (
                        <li
                          key={`landed-${number}`}
                          className="local-group-member"
                          data-landed={state}
                        >
                          <span className="local-group-number">#{number}</span>
                          <div className="local-group-member-title">
                            {entry ? (
                              <ViewerLink href={memberHref(entry)}>
                                {entry.pull_request.title}
                              </ViewerLink>
                            ) : (
                              <span className="text-tertiary">Not in the inbox</span>
                            )}
                            <span className="local-group-member-state">
                              {state === "merged" ? (
                                <span className="local-merged">
                                  <MergeIcon size={13} className="flex-none" />
                                  Merged
                                </span>
                              ) : (
                                <span>{landedLabel[state] ?? "No longer open"}</span>
                              )}
                            </span>
                          </div>
                        </li>
                      ))}
                      {members.map(({ number, entry }) => (
                        <li key={number} className="local-group-member">
                          <span className="local-group-number">#{number}</span>
                          <div className="local-group-member-title">
                            {entry ? (
                              <ViewerLink href={memberHref(entry)}>
                                {entry.pull_request.title}
                              </ViewerLink>
                            ) : (
                              <span className="text-tertiary">Not in the inbox</span>
                            )}
                            {entry ? (
                              <span className="local-group-member-state">
                                <PullRequestState entry={entry} />
                                {entry.status === "generating" ? (
                                  <span className="inline-flex items-center gap-1.5 text-secondary">
                                    <NineDots size={14} />
                                    {reviewStatus.generating}
                                  </span>
                                ) : (
                                  <span>{reviewStatus[entry.status] ?? entry.status}</span>
                                )}
                              </span>
                            ) : null}
                          </div>
                          {group.members.length > 2 ? (
                            <button
                              type="button"
                              className="local-group-remove"
                              aria-label={`Remove #${number}`}
                              title="Remove from the group"
                              disabled={managing}
                              onClick={() => {
                                setRemoving(number);
                                void change({
                                  members: group.members.filter((n) => n !== number),
                                }).finally(() => setRemoving(null));
                              }}
                            >
                              {removing === number ? "Removing…" : "Remove"}
                            </button>
                          ) : null}
                        </li>
                      ))}
                    </ul>
                    <footer className="local-group-foot">
                      <Button
                        variant="secondary"
                        size="tiny"
                        disabled={managing}
                        onClick={() => setRenaming(true)}
                      >
                        Rename
                      </Button>
                      <Button
                        variant="danger-outline"
                        size="tiny"
                        disabled={managing}
                        onClick={() => setDeleting(true)}
                      >
                        Delete group
                      </Button>
                    </footer>
                    {manageError ? <Alert>{manageError}</Alert> : null}
                  </section>
                </div>
              ) : null}
            </div>
          ),
          back: { href: back.href, label: back.label },
          generation: { state: generationState, rewriting: generating && Boolean(doc) },
          // A unit's Regenerate waits for its read, which says whether it
          // has a review of its own.
          // A unit with open pull requests is approved as a whole beside it,
          // and its pull requests merged, with or without a review.
          // Merge… stays mounted once nothing is open, so its dialog outlives
          // the last merge. A unit with no review of its own (one pull
          // request) is merged here too.
          beside:
            !readOnly && (doc || unit) && !(group.unit && !unit) ? (
              <div className="flex flex-wrap items-center gap-2">
                {doc && !unreviewable ? regenerate : null}
                {/* Only the latest review, on screen, is approved. */}
                {unit &&
                doc &&
                !unreviewable &&
                !history.selection &&
                doc.review.version === group.latest?.version &&
                (unit.pull_requests.some((p) => p.state === "open") ||
                  unit.commits?.some((c) => !c.approved)) ? (
                  <UnitApproveButton
                    id={group.id}
                    repository={group.repository}
                    version={doc.review.version}
                    unit={unit}
                    noun={noun}
                    entries={entries.filter((e) =>
                      sameRepository(e.pull_request.repository, group.repository),
                    )}
                  />
                ) : null}
                {unit ? (
                  <UnitMergeButton
                    unit={unit}
                    entries={entries.filter((e) =>
                      sameRepository(e.pull_request.repository, group.repository),
                    )}
                    changed={changed}
                    noun={noun}
                  />
                ) : null}
              </div>
            ) : null,
          actions: refresh ? (
            <RefreshButton refresh={refresh} label="Refresh from GitHub" />
          ) : undefined,
        }}
        placeholder={
          noReview ? (
            <section aria-label={noReview.title} className="local-review-empty">
              <h2>{noReview.title}</h2>
              <p>{noReview.text}</p>
              {!single ? null : singleEntry ? (
                <ViewerLink href={memberHref(singleEntry)} className={PRIMARY}>
                  Open #{single.number}'s review
                </ViewerLink>
              ) : single.url ? (
                <a href={single.url} target="_blank" rel="noreferrer" className={PRIMARY}>
                  Open #{single.number} on GitHub
                </a>
              ) : null}
            </section>
          ) : group.unit && !unit && !generating ? (
            // Whether the unit has a review of its own waits for its read.
            <div className="local-review-empty">
              {unitRead.failed ? (
                <>
                  <h2>The unit couldn't be read</h2>
                  <Button size="compact" onClick={unitRead.retry}>
                    Retry
                  </Button>
                </>
              ) : (
                <LoadingStatus block>Loading the unit…</LoadingStatus>
              )}
            </div>
          ) : !clone ? (
            <div className="local-review-empty">
              <h2>Needs a local clone</h2>
              <CloneActions repository={group.repository} changed={changed} />
            </div>
          ) : waiting ? (
            <section aria-label="Review generation" className="local-review-empty">
              <LiveDot />
              <h2 role="status">Reviewing the pull requests first</h2>
              <p>{waitingText(reviewing, word)}</p>
              {job ? <CancelJob job={job} changed={changed} /> : null}
            </section>
          ) : generating ? (
            <section aria-label="Review generation" className="local-review-empty">
              <LiveDot />
              <h2 role="status">
                {job?.state === "queued"
                  ? `${groupKind(group)} review queued`
                  : `Generating the ${word} review`}
              </h2>
              <p>
                {job && automaticLabel(job) ? `${automaticLabel(job)}. ` : ""}This page updates when
                it is ready.
              </p>
              {job ? <CancelJob job={job} changed={changed} /> : null}
            </section>
          ) : group.version_count === 0 && reviewing.length > 0 ? (
            <section aria-label="Member review generation" className="local-review-empty">
              <LiveDot />
              <h2 role="status">Reviewing the pull requests</h2>
              <p>
                A {word} review builds on each pull request's own review. {numberList(reviewing)}{" "}
                {reviewing.length === 1 ? "is" : "are"} being reviewed. Generate now and the {word}{" "}
                review starts when {reviewing.length === 1 ? "it finishes" : "they finish"}.
              </p>
              <Button size="compact" disabled={busy} onClick={() => void generate()}>
                {busy ? "Starting…" : "Generate review"}
              </Button>
            </section>
          ) : failed && group.version_count > 0 ? (
            <div className="local-review-empty">
              <h2>The saved review couldn't be read</h2>
              <Button size="compact" onClick={() => setRetry((n) => n + 1)}>
                Retry review
              </Button>
            </div>
          ) : group.version_count > 0 ? (
            <div className="local-review-empty">
              <LoadingStatus block>Loading review…</LoadingStatus>
            </div>
          ) : job && job.state !== "completed" ? (
            <div className="local-review-empty">
              <GenerationOutcome job={job} />
              <Button size="compact" disabled={busy} onClick={() => void generate()}>
                {busy ? "Starting…" : job.state === "failed" ? "Try again" : "Generate review"}
              </Button>
            </div>
          ) : group.unit ? (
            <div className="local-review-empty">
              <h2>No unit review yet</h2>
              <p>
                A unit's review says what its pull requests achieve against its intent, how they fit
                together and what needs attention.{" "}
                {automatic === undefined
                  ? "Generate it to start it."
                  : automatic
                    ? "It is generated once its pull requests' own reviews are done; generate it now to start it."
                    : "Automatic reviews are off for this repository, so generate it to start it."}
              </p>
              <Button size="compact" disabled={busy} onClick={() => void generate()}>
                {busy ? "Starting…" : "Generate review"}
              </Button>
            </div>
          ) : (
            <div className="local-review-empty">
              <h2>No group review yet</h2>
              <p>
                Generate one to see how these pull requests fit together: shared files, conflicting
                assumptions and merge order. It builds on each pull request's own review.
              </p>
              <Button size="compact" disabled={busy} onClick={() => void generate()}>
                {busy ? "Starting…" : "Generate review"}
              </Button>
            </div>
          )
        }
        asidePlaceholder={
          noReview && !single && !unit?.pull_requests.length ? (
            <Empty title="No unit review yet">
              This pane fills in once a pull request joins the unit and it has a review.
            </Empty>
          ) : noReview ? (
            <Empty title="Nothing here">
              This unit has no review of its own
              {single ? `: #${single.number}'s review stands in for it` : ""}.
            </Empty>
          ) : (
            <Empty title="Nothing here yet">This pane fills in once the {noun} has a review.</Empty>
          )
        }
        detailsFooter={() =>
          saved ? <p className="local-generated-by">Generated with {saved.model}</p> : null
        }
        notices={
          <>
            {readOnly ? (
              <Notice>
                This unit is no longer shown: another unit holds its work, or baum no longer groups
                it this way. Its saved reviews stay here to read.
              </Notice>
            ) : null}
            {!readOnly &&
            group.outdated &&
            !generating &&
            group.version_count > 0 &&
            !unreviewable &&
            !(group.unit && !unit) ? (
              <Notice
                action={
                  <button
                    type="button"
                    disabled={generating || busy || !clone}
                    onClick={() => void generate()}
                  >
                    {busy ? "Starting…" : "Regenerate"}
                  </button>
                }
              >
                {group.unit
                  ? "Pull requests joined or left the unit, or got new commits, since this review was generated."
                  : "Members changed since this group review was generated."}
              </Notice>
            ) : null}
            {noReview && doc ? (
              <Notice
                action={
                  single && singleEntry ? (
                    <ViewerLink href={memberHref(singleEntry)}>
                      Open #{single.number}'s review
                    </ViewerLink>
                  ) : undefined
                }
              >
                {single
                  ? `This unit now has one ${single.state === "merged" ? "merged pull request" : "pull request to review"}, so #${single.number}'s review stands in for it.`
                  : unit?.pull_requests.length
                    ? "Every pull request in this unit was closed without merging, so it has nothing left to review."
                    : "This unit no longer has a pull request, so it has no review of its own."}{" "}
                This saved unit review remains available.
              </Notice>
            ) : null}
            {!clone && doc ? (
              <Notice>
                Needs a local clone. This saved review remains available.
                <CloneActions repository={group.repository} changed={changed} />
              </Notice>
            ) : null}
            {waiting && doc ? <Notice>{waitingText(reviewing, word)}</Notice> : null}
            {error ? <Alert className="mb-3">{error}</Alert> : null}
            {showingDraft ? (
              <Notice>
                Draft — the review is still being written. Sections fill in as they're written.
              </Notice>
            ) : null}
            {job && generating && (doc || showingDraft) ? (
              <ReviewJob key={job.id} job={job} changed={changed} saved={Boolean(doc)} />
            ) : job && doc && job.state !== "completed" && !generating ? (
              <div className="local-job-outcome">
                <GenerationOutcome job={job} compact />
              </div>
            ) : null}
            {failed && doc ? (
              <Alert>
                The latest review could not be read. This saved version remains available.{" "}
                <Button onClick={() => setRetry((n) => n + 1)}>Retry review</Button>
              </Alert>
            ) : null}
            {doc && !viewedVersion ? <DetailsGaps retry={details} onRetry={retryDetails} /> : null}
            <DetailsRetryNotices retry={details} regenerate={regenerate} />
          </>
        }
        places={places}
        renderSectionLabels={sectionLabels}
        // A unit review's section of only merged or approved work is done
        // work, read as context.
        sectionDone={sectionDone}
        // A draft is no saved version: the daemon has no patches of it.
        hunkPatches={showingDraft ? undefined : patches}
        {...rail}
      />
      {repositoryFile ? (
        <RepositoryFileDialog
          reference={repositoryFile.reference}
          source={`api/groups/${encodeURIComponent(group.id)}/file?version=${repositoryFile.version}`}
          href={repositoryFile.href}
          close={() => setRepositoryFile(null)}
        />
      ) : null}
      {editing.dialogs}
      {renaming ? (
        <NameDialog
          title="Rename review group"
          initial={group.name}
          action="Rename"
          close={() => setRenaming(false)}
          submit={async (name) => {
            await patch({ name });
            setRenaming(false);
          }}
        />
      ) : null}
      {deleting ? (
        <ConfirmDialog
          title="Delete review group?"
          action={managing ? "Deleting…" : "Delete group"}
          pending={managing}
          close={() => setDeleting(false)}
          confirm={() => void remove()}
        >
          Delete this review group? The pull requests and their saved reviews are kept.
        </ConfirmDialog>
      ) : null}
      <DetailsRetryDialog retry={details}>
        One of these pull requests comes from a fork or from an author without write access.
        Retrying the review's details runs your agent on its code. Only continue if you trust it, or
        if your agent runs in an isolated environment.
      </DetailsRetryDialog>
      {confirming ? (
        <ConfirmDialog
          title="Review code from outside your team?"
          action={busy ? "Starting…" : "Generate anyway"}
          pending={busy}
          close={() => setConfirming(false)}
          confirm={() => void generate(true)}
        >
          One of these pull requests comes from a fork or from an author without write access.
          Generating the review runs your agent on its code. Only continue if you trust it, or if
          your agent runs in an isolated environment.
        </ConfirmDialog>
      ) : null}
    </RepositoryFileSourceContext.Provider>
  );
}
