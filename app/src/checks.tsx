import { useEffect, useId, useRef, useState } from "react";
import { useCopy } from "./desktop/terminal-setup";
import { formatCount } from "@baum/viewer/components/format";
import {
  ChevronRightIcon,
  CircleCheckIcon,
  CircleCrossIcon,
  CircleDashedIcon,
} from "@baum/viewer/components/icons";
import { LocalRequestError, joinAnd, request } from "./api";
import { githubToast } from "./github-toast";
import { LoadingStatus } from "./nine-dots";
import { useToast } from "./toast";
import { SMALL } from "./action-classes";
import { visibleTimeout } from "./visible-interval";
import { cn } from "@baum/viewer/components/classnames";
import { Part } from "@baum/viewer/components/review-parts";
import type { ReviewDetailsChecks } from "@baum/viewer/components/review-viewer";
import { Badge } from "@baum/viewer/components/ui";
import { checkStatus, type ReviewDocument } from "@baum/viewer/review-document";

/** A check of the head commit, as `api/prs/checks` lists it. Name and title
 *  come from the check itself. */
export type Check = {
  name: string;
  status: "queued" | "in_progress" | "completed";
  /** What became of it once completed; empty while it runs. */
  conclusion: string;
  title?: string;
  url?: string;
  /** The GitHub Actions job behind a failing or cancelled check, which Retry
   *  re-runs; absent for other apps' checks and commit statuses. */
  job_id?: number;
  /** The check run's id, which `api/prs/check-log` takes; absent for a commit
   *  status and from an older daemon. */
  id?: number;
  /** GitHub keeps a log for the check: a completed GitHub Actions run. */
  has_log?: boolean;
};

/** The tail of a check's log, or why there is none, as `api/prs/check-log`
 *  answers. The log is the check's own output. */
export type CheckLogRead = {
  available: boolean;
  /** `no_log`, `running` or `expired` when not available. */
  reason?: string;
  message?: string;
  log?: string;
  /** The log is longer than the tail shown. */
  truncated?: boolean;
};

/** A failing check, as an older daemon's `api/prs/failing-checks` lists it. */
type FailingCheck = Omit<Check, "status">;

const FAILING = new Set(["failure", "timed_out", "startup_failure", "action_required", "error"]);

const CONCLUSIONS: Record<string, string> = {
  success: "Passed",
  failure: "Failed",
  timed_out: "Timed out",
  startup_failure: "Did not start",
  action_required: "Needs approval",
  error: "Error",
  cancelled: "Cancelled",
  skipped: "Skipped",
  neutral: "Neutral",
  stale: "Stale",
};

/** What became of a check, in a word or two. */
export function conclusionText(conclusion: string): string {
  return CONCLUSIONS[conclusion] ?? conclusion.replaceAll("_", " ");
}

type CheckState = "failing" | "cancelled" | "running" | "passing" | "other";

export function checkState(check: Check): CheckState {
  if (check.status !== "completed") return "running";
  if (FAILING.has(check.conclusion)) return "failing";
  if (check.conclusion === "cancelled") return "cancelled";
  return check.conclusion === "success" ? "passing" : "other";
}

const ORDER: Record<CheckState, number> = {
  failing: 0,
  cancelled: 1,
  running: 2,
  passing: 3,
  other: 4,
};

/** The checks counted in a word, out of them all, and how it reads: "2/9
 *  failing" while any fails, else "1/9 cancelled" while any was cancelled
 *  (GitHub counts a cancelled check as failing, so "passing" would hide why),
 *  else "1/9 running" while any runs, else "9/9 passing". */
export function checksCount(checks: Check[]): {
  text: string;
  tone: "critical" | "caution" | "positive";
} {
  const count = (state: CheckState) => checks.filter((check) => checkState(check) === state).length;
  const of = (n: number, word: string) => `${formatCount(n)}/${formatCount(checks.length)} ${word}`;
  if (count("failing")) return { text: of(count("failing"), "failing"), tone: "critical" };
  if (count("cancelled")) return { text: of(count("cancelled"), "cancelled"), tone: "critical" };
  if (count("running")) return { text: of(count("running"), "running"), tone: "caution" };
  return { text: of(count("passing"), "passing"), tone: "positive" };
}

/** The checks counted by state, in words: "1 failing, 1 cancelled, 2 running
 *  and 9 passed". */
export function checksSummary(checks: Check[]): string {
  const count = (state: CheckState) => checks.filter((check) => checkState(check) === state).length;
  return joinAnd(
    [
      count("failing") ? `${formatCount(count("failing"))} failing` : "",
      count("cancelled") ? `${formatCount(count("cancelled"))} cancelled` : "",
      count("running") ? `${formatCount(count("running"))} running` : "",
      count("passing") ? `${formatCount(count("passing"))} passed` : "",
      count("other") ? `${formatCount(count("other"))} skipped or neutral` : "",
    ].filter(Boolean),
  );
}

function StateIcon({ state }: { state: CheckState }) {
  switch (state) {
    case "failing":
      return <CircleCrossIcon size={14} className="upnext-check-icon upnext-check-failing" />;
    case "cancelled":
      return <CircleCrossIcon size={14} className="upnext-check-icon upnext-check-cancelled" />;
    case "running":
      return <CircleDashedIcon size={14} className="upnext-check-icon upnext-check-running" />;
    case "passing":
      return <CircleCheckIcon size={14} className="upnext-check-icon upnext-check-passing" />;
    default:
      return <CircleDashedIcon size={14} className="upnext-check-icon upnext-check-other" />;
  }
}

/** The checks as last read, or why the read failed; neither while the first
 *  read is under way. */
export type ChecksRead = {
  checks?: Check[];
  error?: string;
  /** How many checks GitHub reports for the head, when the daemon lists fewer
   *  (`capped`): the list then holds the failing and running ones first. */
  total?: number;
  capped?: boolean;
};

/** While any check runs, the list is read again this often. */
const RUNNING_REFRESH_MS = 20_000;

/** The head commit's checks, read from GitHub (the daemon keeps them for a
 *  short while) when `enabled`, and read again while any still runs. An older
 *  daemon lists only the failing checks. */
export function useChecks(
  repository: string,
  number: number,
  head: string,
  enabled = true,
): ChecksRead {
  const [stored, setRead] = useState<ChecksRead & { query?: string }>({});
  const [reads, setReads] = useState(0);
  const query = `repository=${encodeURIComponent(repository)}&pr=${number}&head_sha=${encodeURIComponent(head)}`;
  useEffect(() => {
    if (!enabled) return;
    const abort = new AbortController();
    request<{ checks: Check[]; total?: number; capped?: boolean }>(
      `api/prs/checks?${query}`,
      undefined,
      "GET",
      abort.signal,
    )
      .catch((error: unknown) => {
        if (!(error instanceof LocalRequestError) || error.status !== 404) throw error;
        return request<{ checks: FailingCheck[] }>(
          `api/prs/failing-checks?${query}`,
          undefined,
          "GET",
          abort.signal,
        ).then((answer) => ({
          checks: (answer.checks ?? []).map((check): Check => ({ ...check, status: "completed" })),
          total: undefined as number | undefined,
          capped: undefined as boolean | undefined,
        }));
      })
      .then((answer) =>
        setRead({
          query,
          checks: answer.checks ?? [],
          ...(answer.capped ? { total: answer.total, capped: true } : {}),
        }),
      )
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        // A failed read adds its error to the checks of this head only.
        setRead((previous) => ({
          ...(previous.query === query ? previous : {}),
          query,
          error: error instanceof Error ? error.message : String(error),
        }));
      });
    return () => abort.abort();
  }, [query, reads, enabled]);
  // A new head starts with no checks, not the last head's.
  const read: ChecksRead = stored.query === query ? stored : {};
  const running = read.checks?.some((check) => checkState(check) === "running") ?? false;
  // Every read, failed or not, sets `read` anew, so the next one is
  // scheduled after each while a check runs.
  useEffect(() => {
    if (!enabled || !running) return;
    return visibleTimeout(() => setReads((n) => n + 1), RUNNING_REFRESH_MS);
  }, [enabled, running, read]);
  return read;
}

/** The last lines of a failing check's log, read from GitHub when this opens
 *  (the daemon keeps a finished log): in a bounded, scrolling block that
 *  starts at the end, where the failure is, with a button that copies it. */
function CheckLog({
  repository,
  number,
  check,
  id,
  url,
}: {
  repository: string;
  number: number;
  check: string;
  id: number;
  url?: string;
}) {
  const [read, setRead] = useState<{ log?: CheckLogRead; error?: string }>({});
  const { copied, copy } = useCopy();
  const text = useRef<HTMLPreElement>(null);
  useEffect(() => {
    const abort = new AbortController();
    request<CheckLogRead>(
      `api/prs/check-log?repository=${encodeURIComponent(repository)}&pr=${number}&check=${id}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then((log) => setRead({ log }))
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        setRead({ error: error instanceof Error ? error.message : String(error) });
      });
    return () => abort.abort();
  }, [repository, number, id]);
  // The end of the log is what matters, so it opens scrolled to it.
  useEffect(() => {
    if (text.current) text.current.scrollTop = text.current.scrollHeight;
  }, [read.log]);
  const { log, error } = read;
  if (error) {
    return (
      <p className="upnext-thread-error" role="alert">
        {error}
        {url ? (
          <>
            {" "}
            <a href={url} target="_blank" rel="noreferrer">
              Open on GitHub
            </a>
          </>
        ) : null}
      </p>
    );
  }
  if (!log) return <LoadingStatus>Reading the log from GitHub…</LoadingStatus>;
  if (!log.available) {
    return <p className="upnext-block-sub">{log.message || "GitHub has no log for this check."}</p>;
  }
  return (
    <div className="upnext-check-log">
      <pre ref={text} className="upnext-check-log-text" tabIndex={0} aria-label={`Log of ${check}`}>
        {log.log || "The log is empty."}
      </pre>
      <div className="upnext-check-log-foot">
        <span className="upnext-block-sub">
          {log.truncated ? "The end of the log" : "The whole log"}
        </span>
        <button
          type="button"
          className={cn("upnext-secondary", SMALL)}
          aria-label={`Copy the log of ${check}`}
          onClick={() => void copy(log.log ?? "")}
        >
          {copied || "Copy"}
        </button>
        <span className="sr-only" role="status">
          {copied}
        </span>
      </div>
    </div>
  );
}

/** Every check of the head commit the panel shows, failing first, then
 *  cancelled, each linking to its details: `checks` when the caller reads them
 *  (`useChecks`), else read here. When the signed-in account may push
 *  (`canRetry`), a failing or cancelled GitHub Actions job has Retry, which
 *  re-runs that job at once. While any check fails or was cancelled only those
 *  show, the others behind Show other checks. `failingOnly` lists only the
 *  failing ones. */
export function PullRequestChecks({
  repository,
  number,
  head,
  url,
  canRetry,
  failingOnly = false,
  checks,
}: {
  repository: string;
  number: number;
  head: string;
  url: string;
  canRetry: boolean;
  failingOnly?: boolean;
  checks?: ChecksRead;
}) {
  const own = useChecks(repository, number, head, checks === undefined);
  const read = checks ?? own;
  const toast = useToast();
  const [retrying, setRetrying] = useState<Set<number>>(new Set());
  const [retried, setRetried] = useState<Set<number>>(new Set());
  const [failed, setFailed] = useState<Record<number, string>>({});
  // The checks that are not failing stay folded away until asked for.
  const [showOthers, setShowOthers] = useState(false);
  // The checks whose log tail is open, by check run id; each reads its log
  // only once opened.
  const [logs, setLogs] = useState<Set<number>>(new Set());
  const logPanel = useId();
  const toggleLog = (id: number) =>
    setLogs((open) => {
      const next = new Set(open);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  const retry = async (job: number) => {
    setRetrying((ids) => new Set(ids).add(job));
    setFailed((all) =>
      Object.fromEntries(Object.entries(all).filter(([id]) => Number(id) !== job)),
    );
    try {
      await request("api/prs/rerun-job", { repository, pr: number, head_sha: head, job_id: job });
      setRetried((ids) => new Set(ids).add(job));
      const check = read.checks?.find((c) => c.job_id === job);
      toast(
        githubToast(
          { repository, number, title: check?.name ?? "", url: check?.url ?? `${url}/checks` },
          "Check re-running on GitHub",
        ),
      );
    } catch (error) {
      setFailed((all) => ({
        ...all,
        [job]: error instanceof Error ? error.message : String(error),
      }));
    } finally {
      setRetrying((ids) => {
        const next = new Set(ids);
        next.delete(job);
        return next;
      });
    }
  };

  if (!read.checks) {
    return read.error ? (
      <p className="upnext-threads upnext-block-sub" role="alert">
        {read.error}{" "}
        <a href={`${url}/checks`} target="_blank" rel="noreferrer">
          Open on GitHub
        </a>
      </p>
    ) : (
      <div className="upnext-threads">
        <LoadingStatus>Reading the checks from GitHub…</LoadingStatus>
      </div>
    );
  }
  // A failing or cancelled check, or one retried here, which stays in sight as
  // it reruns.
  const needsRetry = (check: Check) =>
    checkState(check) === "failing" || checkState(check) === "cancelled";
  const failingNow = (check: Check) =>
    needsRetry(check) || (check.job_id != null && retried.has(check.job_id));
  const sorted = read.checks
    .filter((check) => !failingOnly || checkState(check) === "failing")
    .sort((a, b) => ORDER[checkState(a)] - ORDER[checkState(b)] || a.name.localeCompare(b.name));
  // With nothing failing every check shows; otherwise the failing ones, and
  // the others behind Show other checks.
  const folds = !failingOnly && sorted.some(failingNow);
  const others = folds ? sorted.filter((check) => !failingNow(check)).length : 0;
  const shown = folds && !showOthers ? sorted.filter(failingNow) : sorted;
  if (shown.length === 0) {
    return (
      <p className="upnext-threads upnext-block-sub">
        {failingOnly
          ? "GitHub lists no failing check for this commit now."
          : "GitHub lists no checks for this commit."}
      </p>
    );
  }
  return (
    <div className="upnext-threads upnext-checks">
      <ul aria-label={failingOnly ? "Failing checks" : "Checks"}>
        {shown.map((check, index) => {
          const state = checkState(check);
          const job = check.job_id;
          const busy = job != null && retrying.has(job);
          const done = job != null && retried.has(job);
          // A failing or cancelled GitHub Actions run has a log to show the
          // end of.
          const logId = needsRetry(check) && check.has_log ? check.id : undefined;
          const logOpen = logId != null && logs.has(logId);
          return (
            <li key={`${check.name}-${index}`} className="upnext-check-row">
              <StateIcon state={done ? "running" : state} />
              <span className="upnext-block-text">
                <span className="upnext-thread-excerpt">{check.name}</span>
                <span className="upnext-block-sub">
                  {done
                    ? "Re-running on GitHub"
                    : state === "running"
                      ? check.status === "queued"
                        ? "Queued"
                        : "Running"
                      : conclusionText(check.conclusion)}
                  {!done && check.title ? ` · ${check.title}` : ""}
                </span>
                {logId != null ? (
                  <button
                    type="button"
                    className="upnext-log-toggle"
                    aria-expanded={logOpen}
                    aria-controls={logOpen ? `${logPanel}-${logId}` : undefined}
                    onClick={() => toggleLog(logId)}
                  >
                    <ChevronRightIcon size={12} className="upnext-chevron" />
                    {logOpen ? "Hide log" : "Show log"}
                  </button>
                ) : null}
                {job != null && failed[job] ? (
                  <span className="upnext-thread-error" role="alert">
                    {failed[job]}
                  </span>
                ) : null}
              </span>
              <span className="upnext-check-actions">
                {canRetry && job != null && needsRetry(check) && !done ? (
                  <button
                    type="button"
                    className={cn("upnext-secondary upnext-thread-resolve", SMALL)}
                    disabled={busy}
                    aria-busy={busy}
                    onClick={() => void retry(job)}
                  >
                    {busy ? "Retrying…" : "Retry"}
                  </button>
                ) : null}
                {check.url ? (
                  <a
                    href={check.url}
                    target="_blank"
                    rel="noreferrer"
                    className={cn("upnext-secondary upnext-thread-resolve", SMALL)}
                  >
                    Details
                  </a>
                ) : null}
              </span>
              {logOpen && logId != null ? (
                <div id={`${logPanel}-${logId}`} className="upnext-check-log-panel">
                  <CheckLog
                    repository={repository}
                    number={number}
                    check={check.name}
                    id={logId}
                    url={check.url}
                  />
                </div>
              ) : null}
            </li>
          );
        })}
      </ul>
      {read.capped && read.total ? (
        <p className="upnext-block-sub">
          {`Showing ${formatCount(read.checks.length)} of ${formatCount(read.total)} checks, failing and running first. `}
          <a href={`${url}/checks`} target="_blank" rel="noreferrer">
            See all on GitHub
          </a>
        </p>
      ) : null}
      {others > 0 ? (
        <button
          type="button"
          className="upnext-checks-more"
          aria-expanded={showOthers}
          onClick={() => setShowOthers((show) => !show)}
        >
          {showOthers
            ? "Hide other checks"
            : `Show ${others === 1 ? "1 other check" : `${formatCount(others)} other checks`}`}
        </button>
      ) : null}
    </div>
  );
}

/** The review page's Details checks, as GitHub lists them now.
 *
 *  A review's own check index is a snapshot taken when it was generated, and
 *  an automatic review starts as soon as a new head is pushed, so that
 *  snapshot usually shows CI still running. For a version of the head the
 *  pull request is on, this reads the checks live (`useChecks`) instead.
 *  An earlier head's version, a read not back yet and a read that failed keep
 *  the snapshot, which dates itself once it is old. */
export function liveDetailsChecks(
  document: ReviewDocument,
  pr: { repository: string; number: number; head_sha: string; url: string; canRetry: boolean },
  read: ChecksRead,
): ReviewDetailsChecks {
  if (document.review.head !== pr.head_sha || !read.checks) {
    return { content: undefined, failing: checkStatus(document).state === "failing" };
  }
  const count = read.checks.length ? checksCount(read.checks) : null;
  return {
    content: (
      <Part label="Checks">
        <div className="space-y-2">
          {count ? (
            <Badge tone={count.tone} role="status">
              {count.text}
            </Badge>
          ) : null}
          <PullRequestChecks
            repository={pr.repository}
            number={pr.number}
            head={pr.head_sha}
            url={pr.url}
            canRetry={pr.canRetry}
            checks={read}
          />
        </div>
      </Part>
    ),
    failing: count?.tone === "critical",
  };
}
