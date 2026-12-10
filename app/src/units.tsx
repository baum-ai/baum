import { type ReactNode, useContext, useEffect, useId, useRef, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import {
  ChevronRightIcon,
  CircleCheckIcon,
  MergeIcon,
  SessionsIcon,
} from "@baum/viewer/components/icons";
import { Markdown } from "@baum/viewer/components/markdown";
import { SectionLabel } from "@baum/viewer/components/section-label";
import { Badge, Button } from "@baum/viewer/components/ui";
import { ViewerLink } from "@baum/viewer/navigation";
import { appURL, request, splitDone, UNIT_SCOPERS, type PR, type UnitDone } from "./api";
import { DecisionsRevision } from "./decisions";
import { LinearIcon } from "./linked-issues";
import { LoadingStatus } from "./nine-dots";
import { RetryButton } from "./page-state";

/** Why a member is in its unit, as the scoper or source that added it says. */
type Why = { method: string; confidence: number; reason: string };
type UnitPullRequest = Why & {
  number: number;
  title: string;
  state: string;
  url: string;
  review_page: boolean;
};
type LinearIssue = { key: string; title: string; state: string; url: string };
/** `pending`: not read from Linear lately; the page reads it when the unit
 *  is opened. */
type UnitIssue = Why & LinearIssue & { pending?: boolean };
type UnitSession = Why & { id: string; agent: string; title: string };
/** A commit without a pull request: `approved` once a unit approval
 *  approved it, which stays in baum. */
type UnitCommit = Why & {
  sha: string;
  title: string;
  author: string;
  url: string;
  approved: boolean;
};
/** A review unit the pull request is in (`GET api/units`). */
export type Unit = {
  id: string;
  /** The scoper that made it; `manual` once a person changed it. */
  scoper?: string;
  /** The scoper a unit of the person's came from. */
  taken_from?: string;
  kind: string;
  title: string;
  intent: string;
  reasons: string[];
  pull_requests: UnitPullRequest[];
  issues: UnitIssue[];
  sessions: UnitSession[];
  /** Commits without a pull request; absent from an older daemon. */
  commits?: UnitCommit[];
  /** Why it was chosen, or which unit was chosen over it. */
  choice?: string;
  /** On its own page (`api/units/<id>`): the units not chosen that share
   *  its work, the other ways it was grouped; `chosen_over` marks those the
   *  page's unit was chosen over, and `chosen_why` the rule that decided. */
  alternatives?: Unit[];
  chosen_over?: boolean;
  chosen_why?: string;
};

/** The review units a pull request is in, none until read or when the daemon
 *  has none to give. They are read again on the decisions event, which the
 *  daemon sends once it chose among new or changed units. */
export function useUnits({ repository, number, updated_at }: PR) {
  const [units, setUnits] = useState<Unit[]>([]);
  const events = useContext(DecisionsRevision);
  useEffect(() => {
    setUnits([]);
  }, [repository, number]);
  useEffect(() => {
    const abort = new AbortController();
    request<{ units?: Unit[] }>(
      `api/units?repository=${encodeURIComponent(repository)}&pr=${number}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then((answer) => {
        if (!abort.signal.aborted && Array.isArray(answer.units)) setUnits(answer.units);
      })
      .catch(() => {
        /* Units are optional: the page reads the same without them. */
      });
    return () => abort.abort();
  }, [repository, number, updated_at, events]);
  return units;
}

/** One member of a unit, as the group routes name it. */
export type MemberRef = {
  type: "pull_request" | "session" | "commit" | "linear_issue";
  id: string;
};

/** A person's controls over a unit's members, on its page: `remove` takes
 *  one out (`removing` is the change going, as `type:id`, or `use:id`),
 *  `use` switches to one of its alternatives, `add` and `actions` head the
 *  members, `settings` ends them and `error` says why a change failed. */
export type MemberEdit = {
  remove?: (ref: MemberRef) => void;
  /** Whether a member can be removed: the unit's last open work cannot. */
  removable?: (ref: MemberRef) => boolean;
  removing?: string | null;
  use?: (id: string) => void;
  add?: ReactNode;
  actions?: ReactNode;
  settings?: ReactNode;
  error?: ReactNode;
};

/** "#12" in a list of pull request numbers, marked merged or approved as a
 *  member row marks its done work. */
function PullNumber({ pull, approved }: { pull: UnitPullRequest; approved: number[] }) {
  if (pull.state === "merged")
    return (
      <span className="local-merged" title="Merged">
        <MergeIcon size={12} className="flex-none" />#{pull.number}
      </span>
    );
  if (approved.includes(pull.number) && pull.state !== "closed")
    return (
      <span className="local-unit-approved" title="Approved by you">
        <CircleCheckIcon size={12} className="flex-none" />#{pull.number}
      </span>
    );
  return <>#{pull.number}</>;
}

/** A member row's Remove button, when the page can change the unit; one
 *  the unit must keep (`removable`) is disabled. */
function RemoveMember({
  edit,
  member,
  label,
}: {
  edit?: MemberEdit;
  member: MemberRef;
  label: string;
}) {
  if (!edit?.remove) return null;
  const going = edit.removing === `${member.type}:${member.id}`;
  const kept = edit.removable?.(member) === false;
  return (
    <button
      type="button"
      className="local-group-remove"
      aria-label={`Remove ${label}`}
      title={
        kept ? "A unit keeps at least one open pull request or commit" : "Remove from the unit"
      }
      disabled={Boolean(edit.removing) || kept}
      onClick={() => edit.remove?.(member)}
    >
      {going ? "Removing…" : "Remove"}
    </button>
  );
}

export const kindLabel: Record<string, string> = {
  feature: "Feature",
  fix: "Fix",
  refactor: "Refactor",
  chore: "Chore",
  investigation: "Investigation",
};

/** What a "Part of" line's badge says of a unit: what grouped it, then its
 *  kind ("Linear issue · Fix"), so it does not read as a feature of the
 *  Features grouping; a feature of that grouping says it once. A unit the
 *  person changed says so ("Edited by you · Fix"), as its page does. */
export function unitPill({ scoper, kind }: Unit) {
  const grouping =
    scoper === "manual" ? "Edited by you" : UNIT_SCOPERS.find((s) => s.id === scoper)?.one;
  return [...new Set([grouping, kindLabel[kind]])].filter(Boolean).join(" · ");
}

/** The scoper that grouped a unit, in words: a unit of the person's says
 *  where it came from, kept by them. */
function scoperLabel({ scoper, taken_from }: Unit) {
  const one = (id = "") => UNIT_SCOPERS.find((s) => s.id === id)?.one ?? id;
  if (scoper !== "manual") return one(scoper);
  return taken_from ? `${one(taken_from)} · kept by you` : "Edited by you";
}

const stateLabel: Record<string, string> = { open: "Open", closed: "Closed", merged: "Merged" };

/** How a member was found, in words; an unknown method shows as written. */
const methodLabel: Record<string, string> = {
  pr_created: "opened in the session",
  root_session: "root session",
  unit_call: "split by the unit call",
  commit_ref: "commit link",
  entire_checkpoint: "Entire checkpoint",
  trailer: "co-author trailer",
  files_overlap: "same files",
  start_commit: "start commit",
  manual: "linked by hand",
  named_by: "named by a pull request",
  session_named: "named in the session",
  merged_in_window: "merged in the sprint",
  open_in_window: "open in the sprint",
  pushed_in_window: "landed in the sprint",
};

/** The unit's Linear issues as the page shows them: a pending one waits for
 *  read (null while reading), then takes what Linear answered. A pending
 *  member Linear did not answer keeps its key; a pending issue a pull request
 *  only named is dropped when Linear found no such issue, as it was none,
 *  and kept when Linear could not be read (`unread`). `reading` marks one
 *  still waiting. */
function shownIssues(
  issues: UnitIssue[],
  read: Record<string, LinearIssue> | null,
  unread: string[] = [],
) {
  // `asked` is the key the unit holds, which Linear may answer under another.
  return issues.flatMap((issue): (UnitIssue & { asked: string; reading?: boolean })[] => {
    const asked = issue.key;
    if (!issue.pending) return [{ ...issue, asked }];
    if (!read) return [{ ...issue, asked, reading: true }];
    const found = read[issue.key];
    if (found) return [{ ...issue, ...found, asked }];
    return issue.method === "named_by" && !unread.includes(issue.key) ? [] : [{ ...issue, asked }];
  });
}

/** The most keys one read asks Linear for, as the daemon bounds it. */
const MAX_ISSUE_READS = 24;

function count(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`;
}

/** The units a pull request is part of, each folded to one line under the
 *  page's head: its kind, title and how many pull requests and issues it
 *  holds, and "Approved via unit" on the unit the reader's standing approval
 *  came through. Opened, a unit shows its intent, why it was formed, and
 *  each member with why it is in the unit. */
export function PartOf({
  units,
  repository,
  number,
  linkPrefix,
  approvedVia,
  approvals = {},
}: {
  units: Unit[];
  repository: string;
  number: number;
  /** Carried into a sibling's address, so its page leads back to the same place. */
  linkPrefix: string;
  /** The unit the reader's approval on the current head came through, and
   *  what it was approved as. */
  approvedVia?: { id: string; kind?: string };
  /** Each unit's open pull requests the reader approved and those that are
   *  the reader's own, by unit ID, as `api/groups` lists them. */
  approvals?: Record<string, UnitDone>;
}) {
  return (
    <div className="grid gap-2">
      {units.map((unit) => (
        <UnitFold
          key={unit.id}
          unit={unit}
          repository={repository}
          number={number}
          linkPrefix={linkPrefix}
          approved={unit.id === approvedVia?.id ? (approvedVia.kind ?? "unit") : undefined}
          done={approvals[unit.id]}
        />
      ))}
    </div>
  );
}

/** A unit's Linear issues as its page shows them. Issues not read from
 *  Linear lately are read in the background once the unit is drawn, so the
 *  page never waits on Linear and its folded count is what opening it lists.
 *  A read that failed for some keys (`failed`) keeps them, and `retry` reads
 *  them again. */
export function useUnitIssues(unit: Unit | null) {
  const all = unit?.issues ?? [];
  const pending = all.filter((issue) => issue.pending).map((issue) => issue.key);
  // What Linear answered for these pending keys; a refetch that brings other
  // keys reads again.
  const pendingKeys = pending.join(",");
  const [answered, setAnswered] = useState<{
    keys: string;
    issues: Record<string, LinearIssue>;
    unread: string[];
  } | null>(null);
  const current = answered?.keys === pendingKeys ? answered : null;
  const wantsRead = pending.length > 0 && current === null;
  useEffect(() => {
    if (!wantsRead) return;
    const abort = new AbortController();
    const keys = pendingKeys.split(",").slice(0, MAX_ISSUE_READS);
    request<{ issues?: Record<string, LinearIssue>; unread?: string[] }>(
      "api/units/issues",
      { keys },
      "POST",
      abort.signal,
    )
      .then((answer) => {
        if (!abort.signal.aborted)
          setAnswered({
            keys: pendingKeys,
            issues: answer.issues ?? {},
            unread: answer.unread ?? [],
          });
      })
      .catch(() => {
        if (!abort.signal.aborted) setAnswered({ keys: pendingKeys, issues: {}, unread: keys });
      });
    return () => abort.abort();
  }, [wantsRead, pendingKeys]);
  const issues = shownIssues(all, current?.issues ?? null, current?.unread);
  return {
    issues,
    count: issues.length,
    failed: (current?.unread.length ?? 0) > 0,
    retry: () => setAnswered(null),
  };
}

/** One review unit, as `api/units/<id>` describes it: `unit` is null until
 *  read, and `failed` once a read failed, until `retry` reads it again. Read
 *  again with `revision` and on the decisions event. */
export function useUnit(id: string, revision: unknown) {
  const [unit, setUnit] = useState<Unit | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const events = useContext(DecisionsRevision);
  useEffect(() => {
    if (!id) return;
    const abort = new AbortController();
    request<{ unit?: Unit }>(`api/units/${encodeURIComponent(id)}`, undefined, "GET", abort.signal)
      .then((answer) => {
        if (abort.signal.aborted) return;
        setFailed(!answer.unit);
        if (answer.unit) setUnit(answer.unit);
      })
      .catch(() => {
        if (!abort.signal.aborted) setFailed(true);
      });
    return () => abort.abort();
  }, [id, revision, events, attempt]);
  return { unit, failed, retry: () => setAttempt((n) => n + 1) };
}

/** "3 pull requests · 2 commits · 2 issues": what a unit holds, or with done
 *  work or the reader's own pull requests "1 to review · 1 yours · 2 merged ·
 *  2 issues", where only what is left to review is to review. */
export function unitCounts(unit: Unit, issueCount: number, done: UnitDone = {}) {
  const commits = unit.commits?.length ?? 0;
  const split = splitDone(unit.pull_requests, done.approved ?? [], done.own ?? []);
  // With done work, the count is what is left to review, then the done work.
  const pulls =
    split.toReview.length === unit.pull_requests.length
      ? count(unit.pull_requests.length, "pull request", "pull requests")
      : [
          `${split.toReview.length} to review`,
          `${split.unknown.length} state unknown`,
          `${split.own.length} yours`,
          `${split.approved.length} approved`,
          `${split.merged.length} merged`,
          `${split.closed.length} closed`,
        ]
          .filter((part) => !part.startsWith("0 "))
          .join(" · ");
  return `${pulls}${commits > 0 ? ` · ${count(commits, "commit", "commits")}` : ""}${
    issueCount > 0 ? ` · ${count(issueCount, "issue", "issues")}` : ""
  }`;
}

/** The address of a unit's page. */
export function unitHref(id: string, linkPrefix: string) {
  return appURL(`?${linkPrefix}group=${encodeURIComponent(id)}`);
}

function UnitFold({
  unit,
  repository,
  number,
  linkPrefix,
  approved,
  done,
}: {
  unit: Unit;
  repository: string;
  number: number;
  linkPrefix: string;
  /** What the reader's approval came through it as ("unit", "group" or
   *  "stack"), when it did. */
  approved?: string;
  /** Its open pull requests the reader approved, and the reader's own. */
  done?: UnitDone;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const pill = unitPill(unit);
  const issues = useUnitIssues(unit);
  const issueCount = issues.count;
  return (
    <div className="local-group-fold local-unit">
      <div className="local-unit-line">
        <button
          type="button"
          className="local-group-toggle local-unit-toggle"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen((o) => !o)}
        >
          <ChevronRightIcon size={12} className="local-group-toggle-chevron" />
          <span className="flex-none text-tertiary">Part of</span>
          {pill ? (
            <Badge size="compact" className="flex-none">
              {pill}
            </Badge>
          ) : null}
          <span className="local-unit-title" title={unit.title}>
            {unit.title}
          </span>
          <span className="flex-none text-tertiary">{unitCounts(unit, issueCount, done)}</span>
        </button>
        {approved ? (
          <span className="local-unit-approved" title={`Approved via ${approved}`}>
            <CircleCheckIcon size={13} className="flex-none" />
            <span className="local-unit-approved-text">Approved via {approved}</span>
          </span>
        ) : null}
        <ViewerLink
          href={unitHref(unit.id, linkPrefix)}
          className="local-unit-open"
          aria-label={`Open the unit ${unit.title}`}
        >
          Open unit
        </ViewerLink>
      </div>
      {open ? (
        <section
          id={id}
          aria-label={`Unit ${unit.title}`}
          className="local-group-panel local-unit-panel"
        >
          <UnitMembers
            unit={unit}
            issues={issues}
            repository={repository}
            number={number}
            linkPrefix={linkPrefix}
            approved={done?.approved}
            own={done?.own}
          >
            {/* The line above may cut a long title short. */}
            <p className="text-base font-medium text-primary">{unit.title}</p>
            <UnitIntentText intent={unit.intent} className="text-base text-secondary" />
          </UnitMembers>
        </section>
      ) : null}
    </div>
  );
}

/** A unit's members, each with why it is in the unit: why the unit was
 *  formed (under `children`, the head), then its pull requests, commits
 *  without a pull request, Linear issues and sessions. `number` is the pull request whose page this is, marked and
 *  not linked. */
export function UnitMembers({
  unit,
  issues,
  repository,
  number,
  linkPrefix,
  edit,
  approved = [],
  own = [],
  children,
}: {
  unit: Unit;
  issues: ReturnType<typeof useUnitIssues>;
  repository: string;
  number?: number;
  linkPrefix: string;
  edit?: MemberEdit;
  /** Its open pull requests the reader approved: done work, listed apart. */
  approved?: number[];
  /** The reader's own open pull requests not approved, listed apart. */
  own?: number[];
  children?: ReactNode;
}) {
  // A member row has room for its Remove button when the unit can change.
  const row = edit?.remove ? "local-group-member" : "local-group-member local-unit-member";
  // Done work (merged, closed or approved) and the reader's own are listed
  // apart from what is left to review.
  const split = splitDone(unit.pull_requests, approved, own);
  const open = split.toReview;
  const done = unit.pull_requests.filter(
    (p) => !open.includes(p) && !split.own.includes(p) && !split.unknown.includes(p),
  );
  // A pull request with no title is named by its number, but one in
  // `split.unknown` already shows its number beside a muted "No title known".
  const name = (p: UnitPullRequest) =>
    p.title ||
    (split.unknown.includes(p) ? (
      <span className="text-tertiary">No title known</span>
    ) : (
      `#${p.number}`
    ));
  const pullRow = (p: UnitPullRequest) => (
    <li key={p.number} className={row}>
      <span className="local-group-number">#{p.number}</span>
      <div className="local-group-member-title">
        {p.number === number ? (
          <span className="local-unit-this">
            <span className="local-unit-name">{name(p)}</span>
            <Badge size="compact" tone="info">
              This pull request
            </Badge>
          </span>
        ) : p.review_page ? (
          <ViewerLink
            href={appURL(
              `?${linkPrefix}repository=${encodeURIComponent(repository)}&pr=${p.number}`,
            )}
          >
            {name(p)}
          </ViewerLink>
        ) : p.url ? (
          <a href={p.url} target="_blank" rel="noreferrer" title="Open on GitHub">
            {name(p)}
          </a>
        ) : (
          <span className="local-unit-name">{name(p)}</span>
        )}
        <MemberWhy why={p}>
          {p.state === "merged" ? (
            <span className="local-merged">
              <MergeIcon size={13} className="flex-none" />
              Merged
            </span>
          ) : approved.includes(p.number) && p.state !== "closed" ? (
            <span className="local-unit-approved" title="You approved its current head">
              <CircleCheckIcon size={13} className="flex-none" />
              <span className="local-unit-approved-text">Approved by you</span>
            </span>
          ) : stateLabel[p.state] ? (
            <span>{stateLabel[p.state]}</span>
          ) : null}
        </MemberWhy>
      </div>
      <RemoveMember
        edit={edit}
        member={{ type: "pull_request", id: String(p.number) }}
        label={`#${p.number}`}
      />
    </li>
  );
  return (
    <>
      {children || unit.reasons.length > 0 ? (
        <header className="local-unit-head">
          {children}
          {unit.reasons.map((reason) => (
            <p key={reason} className="text-xs text-tertiary">
              {reason}
            </p>
          ))}
        </header>
      ) : null}
      {edit?.add || edit?.actions ? (
        <div className="local-group-head local-unit-edit">
          {edit.add}
          {edit.actions ? <div className="local-unit-actions">{edit.actions}</div> : null}
        </div>
      ) : null}
      {/* Under the controls that made the change. */}
      {edit?.error}
      {done.length === 0 && split.own.length === 0 && split.unknown.length === 0 ? (
        <UnitList label="Pull requests">{open.map(pullRow)}</UnitList>
      ) : (
        <>
          {open.length > 0 ? <UnitList label="To review">{open.map(pullRow)}</UnitList> : null}
          {split.own.length > 0 ? (
            <UnitList label="Yours">{split.own.map(pullRow)}</UnitList>
          ) : null}
          {split.unknown.length > 0 ? (
            <UnitList label="State unknown">{split.unknown.map(pullRow)}</UnitList>
          ) : null}
          {done.length > 0 ? <UnitList label="Done">{done.map(pullRow)}</UnitList> : null}
        </>
      )}
      {unit.commits?.length ? (
        <UnitList label="Commits without a pull request">
          {unit.commits.map((c) => (
            <li key={c.sha} className={row}>
              <span className="local-group-number font-mono">{c.sha.slice(0, 7)}</span>
              <div className="local-group-member-title">
                {c.url ? (
                  <a href={c.url} target="_blank" rel="noreferrer" title="Open on GitHub">
                    {c.title || c.sha.slice(0, 7)}
                  </a>
                ) : (
                  <span className="local-unit-name">{c.title || c.sha.slice(0, 7)}</span>
                )}
                <MemberWhy why={c}>
                  <Badge size="compact">No pull request</Badge>
                  {c.approved ? (
                    <span className="local-unit-approved" title="Approved in baum">
                      <CircleCheckIcon size={13} className="flex-none" />
                      <span className="local-unit-approved-text">Approved in baum</span>
                    </span>
                  ) : null}
                  {c.author ? <span>{c.author}</span> : null}
                </MemberWhy>
              </div>
              <RemoveMember
                edit={edit}
                member={{ type: "commit", id: c.sha }}
                label={`commit ${c.sha.slice(0, 7)}`}
              />
            </li>
          ))}
        </UnitList>
      ) : null}
      {issues.issues.length > 0 ? (
        <UnitList label="Linear issues">
          {issues.failed ? (
            <li className="local-unit-read-failed">
              <span className="text-secondary">Some issues could not be read from Linear.</span>
              <RetryButton onClick={issues.retry} />
            </li>
          ) : null}
          {issues.issues.map((issue) => (
            <li key={issue.asked} className={row}>
              <span className="local-group-number inline-flex items-center gap-1.5">
                <LinearIcon size={12} />
                {issue.key}
              </span>
              <div className="local-group-member-title">
                {issue.url ? (
                  <a href={issue.url} target="_blank" rel="noreferrer" title="Open in Linear">
                    {issue.title || issue.key}
                  </a>
                ) : (
                  <span className="local-unit-name text-tertiary">
                    {issue.reading ? "Reading from Linear…" : "Not read from Linear"}
                  </span>
                )}
                <MemberWhy why={issue}>{issue.state ? <span>{issue.state}</span> : null}</MemberWhy>
              </div>
              {issue.method === "named_by" ? null : (
                <RemoveMember
                  edit={edit}
                  member={{ type: "linear_issue", id: issue.asked }}
                  label={issue.asked}
                />
              )}
            </li>
          ))}
        </UnitList>
      ) : null}
      {unit.sessions.length > 0 ? (
        <UnitList label="Sessions">
          {unit.sessions.map((session) => (
            <li key={session.id} className={row}>
              <span className="local-group-number">
                <SessionsIcon size={13} />
              </span>
              <div className="local-group-member-title">
                {session.agent ? (
                  <ViewerLink
                    href={appURL(
                      `?page=sessions&session=${encodeURIComponent(`${session.agent}:${session.id}`)}`,
                    )}
                  >
                    {session.title || session.id}
                  </ViewerLink>
                ) : (
                  <span className="local-unit-name">{session.title || session.id}</span>
                )}
                <MemberWhy why={session} />
              </div>
              <RemoveMember
                edit={edit}
                member={{ type: "session", id: session.id }}
                label={`session ${session.title || session.id}`}
              />
            </li>
          ))}
        </UnitList>
      ) : null}
      {unit.alternatives?.length ? (
        // Rarely wanted: folded shut under one line, opened to switch.
        <details className="local-unit-list local-unit-others">
          <summary>
            Grouped {unit.alternatives.length}{" "}
            {unit.alternatives.length === 1 ? "other way" : "other ways"}
          </summary>
          <ul className="local-group-members">
            {unit.alternatives.map((other) => (
              <li key={other.id} className="local-unit-alternative">
                <div className="local-group-member-title">
                  <span className="local-unit-this">
                    <Badge size="compact" className="flex-none">
                      {scoperLabel(other)}
                    </Badge>
                    <span className="local-unit-name" title={other.title}>
                      {other.title || "Review unit"}
                    </span>
                  </span>
                  <span className="local-group-member-state">
                    {other.pull_requests.map((p) => {
                      // A pull request this page's unit holds too.
                      const shared = unit.pull_requests.some((q) => q.number === p.number);
                      const mark = {
                        title: shared ? `${p.title} · also in this unit` : p.title,
                        className: shared ? "local-unit-shared" : undefined,
                      };
                      return p.review_page ? (
                        <ViewerLink
                          key={p.number}
                          {...mark}
                          href={appURL(
                            `?${linkPrefix}repository=${encodeURIComponent(repository)}&pr=${p.number}`,
                          )}
                        >
                          <PullNumber pull={p} approved={approved} />
                          {shared ? <span className="sr-only"> (also in this unit)</span> : null}
                        </ViewerLink>
                      ) : (
                        <span key={p.number} {...mark}>
                          <PullNumber pull={p} approved={approved} />
                          {shared ? <span className="sr-only"> (also in this unit)</span> : null}
                        </span>
                      );
                    })}
                    {other.chosen_over || other.choice ? (
                      <span className="text-secondary">
                        {!other.chosen_over
                          ? other.choice
                          : `${unit.scoper === "manual" ? "You" : "baum"} chose this page's unit instead.${other.chosen_why ? ` ${other.chosen_why}` : ""}`}
                      </span>
                    ) : null}
                  </span>
                </div>
                {edit?.use ? (
                  <Button
                    variant="secondary"
                    size="tiny"
                    disabled={Boolean(edit.removing)}
                    onClick={() => edit.use?.(other.id)}
                  >
                    {edit.removing === `use:${other.id}` ? "Switching…" : "Use this grouping"}
                  </Button>
                ) : null}
              </li>
            ))}
          </ul>
        </details>
      ) : null}
      {edit?.settings ? <footer className="local-group-foot">{edit.settings}</footer> : null}
    </>
  );
}

/** A unit's intent as its scoper wrote it: a Linear issue's or project's
 *  description is Markdown, rendered without raw HTML. */
export function UnitIntentText({ intent, className }: { intent: string; className?: string }) {
  return (
    <Markdown html={false} className={className}>
      {intent}
    </Markdown>
  );
}

/** A unit's page's head line: its intent, then its members folded to a line
 *  ("3 pull requests · 2 issues") that opens to each with why it is in the
 *  unit, as the pull request page's "Part of" does. Until the unit is read,
 *  the line counts `members`. */
export function UnitAbout({
  read: { unit, failed, retry },
  intent,
  members,
  repository,
  linkPrefix,
  edit,
  approved,
  own,
}: {
  read: ReturnType<typeof useUnit>;
  intent: string;
  members: number;
  repository: string;
  linkPrefix: string;
  edit?: MemberEdit;
  /** Its open pull requests the reader approved. */
  approved?: number[];
  /** The reader's own open pull requests not approved: not to review. */
  own?: number[];
}) {
  const [open, setOpen] = useState(false);
  // "Edit unit" opens the members and moves to their controls once drawn.
  const [editing, setEditing] = useState(false);
  const panel = useRef<HTMLElement>(null);
  const id = useId();
  const issues = useUnitIssues(unit);
  const issueCount = issues.count;
  useEffect(() => {
    if (!editing || !unit) return;
    const controls = panel.current?.querySelector<HTMLElement>(".local-unit-edit");
    controls?.scrollIntoView({ block: "nearest" });
    controls?.querySelector<HTMLElement>(".local-unit-actions button")?.focus();
    setEditing(false);
  }, [editing, unit]);
  return (
    <div className="local-group-fold">
      {intent ? <UnitIntent text={intent} /> : null}
      <div className="local-unit-about">
        <button
          type="button"
          className="local-group-toggle"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen((o) => !o)}
        >
          <ChevronRightIcon size={12} className="local-group-toggle-chevron" />
          <span>
            {unit
              ? `${unitCounts(unit, issueCount, { approved, own })}${
                  unit.sessions.length > 0
                    ? ` · ${count(unit.sessions.length, "session", "sessions")}`
                    : ""
                }`
              : count(members, "pull request", "pull requests")}
          </span>
        </button>
        {edit?.actions ? (
          <Button
            variant="secondary"
            size="tiny"
            title="Rename it, add or remove members, combine or split it"
            onClick={() => {
              setOpen(true);
              setEditing(true);
            }}
          >
            Edit unit
          </Button>
        ) : null}
      </div>
      {open ? (
        <section
          ref={panel}
          id={id}
          aria-label="Unit members"
          className="local-group-panel local-unit-panel"
        >
          {unit ? (
            <UnitMembers
              unit={unit}
              issues={issues}
              repository={repository}
              linkPrefix={linkPrefix}
              edit={edit}
              approved={approved}
              own={own}
            />
          ) : failed ? (
            <p className="local-unit-head text-base text-secondary">
              The unit's members couldn't be read.{" "}
              <Button variant="secondary" size="tiny" onClick={retry}>
                Retry
              </Button>
            </p>
          ) : (
            <LoadingStatus block>Loading the unit…</LoadingStatus>
          )}
        </section>
      ) : null}
    </div>
  );
}

/** A unit's intent, held to three lines with the rest a click away: a
 *  Linear unit's intent is its issue's or project's whole description, and
 *  the review is under it. */
function UnitIntent({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const [long, setLong] = useState(false);
  const body = useRef<HTMLDivElement>(null);
  const id = useId();
  // Whether the folded text runs past its three lines, measured as it is
  // drawn and when the page's width changes; an open one keeps its Less.
  useEffect(() => {
    const element = body.current;
    if (!element || open || typeof ResizeObserver === "undefined") return;
    const check = () => setLong(element.scrollHeight > element.clientHeight + 1);
    check();
    const observer = new ResizeObserver(check);
    observer.observe(element);
    return () => observer.disconnect();
  }, [text, open]);
  return (
    <div>
      <div
        ref={body}
        id={id}
        className={cn("text-base text-secondary [overflow-wrap:anywhere]", !open && "line-clamp-3")}
      >
        <UnitIntentText intent={text} />
      </div>
      {long || open ? (
        <button
          type="button"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen((o) => !o)}
          className={cn(
            "cursor-pointer rounded-xs text-base text-link hover:underline",
            FOCUS_RING,
          )}
        >
          {open ? "Less" : "More"}
        </button>
      ) : null}
    </div>
  );
}

function UnitList({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="local-unit-list">
      <SectionLabel className="px-4 pt-3">{label}</SectionLabel>
      <ul className="local-group-members">{children}</ul>
    </div>
  );
}

/** A member's state, then why it is in the unit: the reason, and the method
 *  that found it with its confidence. */
function MemberWhy({ why, children }: { why: Why; children?: ReactNode }) {
  return (
    <span className="local-group-member-state">
      {children}
      {why.reason ? <span className="text-secondary">{why.reason}</span> : null}
      {why.method ? (
        <span
          className="text-tertiary"
          title={`Found by ${why.method}, with confidence ${Math.round(why.confidence * 100)}%`}
        >
          {methodLabel[why.method] ?? why.method.replaceAll("_", " ")} ·{" "}
          {Math.round(why.confidence * 100)}%
        </span>
      ) : null}
    </span>
  );
}
