import pluralize from "pluralize";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { formatDate } from "@baum/viewer/components/format";
import { ExternalLinkIcon, GitHubIcon } from "@baum/viewer/components/icons";
import { Markdown } from "@baum/viewer/components/markdown";
import { Item, ItemMeta, JumpLink } from "@baum/viewer/components/review-parts";
import type { ReviewListSlot, ReviewViewerActions } from "@baum/viewer/components/review-viewer";
import { Empty, Failed, Skeleton } from "@baum/viewer/components/states";
import { ActionLink, Badge, type BadgeTone, Button, CardHeader } from "@baum/viewer/components/ui";
import { request, type PR } from "./api";

/** An issue the pull request links to, as GET /api/prs/issues lists it: a
 *  GitHub issue it closes or its description mentions, or a Linear issue its
 *  description links to. Titles and bodies are untrusted text. */
export type LinkedIssue = {
  id: string;
  provider: "github" | "linear";
  key: string;
  title: string;
  state: string;
  state_reason?: string;
  state_type?: string;
  url: string;
  repository?: string;
  number?: number;
  closes?: boolean;
};

type IssueComment = { author: string; body: string; created_at: string; url: string };

/** One linked issue read whole, from GET /api/prs/issue. Bodies are Markdown. */
type IssueDetail = LinkedIssue & {
  author: string;
  created_at: string;
  body: string;
  labels: string[];
  comments_total: number;
  comments: IssueComment[];
};

type LinkedIssuesState =
  | { status: "loading" }
  | { status: "failed" }
  | { status: "ready"; issues: LinkedIssue[] };

// Linear's monochrome logomark from https://linear.app/brand.
export function LinearIcon({ size }: { size: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 100 100"
      fill="currentColor"
      aria-hidden="true"
      className="shrink-0"
    >
      <path d="M1.22541 61.5228c-.2225-.9485.90748-1.5459 1.59638-.857L39.3342 97.1782c.6889.6889.0915 1.8189-.857 1.5964C20.0515 94.4522 5.54779 79.9485 1.22541 61.5228ZM.00189135 46.8891c-.01764375.2833.08887215.5599.28957165.7606L52.3503 99.7085c.2007.2007.4773.3075.7606.2896 2.3692-.1476 4.6938-.46 6.9624-.9259.7645-.157 1.0301-1.0963.4782-1.6481L2.57595 39.4485c-.55186-.5519-1.49117-.2863-1.648174.4782-.465915 2.2686-.77832 4.5932-.92588465 6.9624ZM4.21093 29.7054c-.16649.3738-.08169.8106.20765 1.1l64.77602 64.776c.2894.2894.7262.3742 1.1.2077 1.7861-.7956 3.5171-1.6927 5.1855-2.684.5521-.328.6373-1.0867.1832-1.5407L8.43566 24.3367c-.45409-.4541-1.21271-.3689-1.54074.1832-.99132 1.6684-1.88843 3.3994-2.68399 5.1855ZM12.6587 18.074c-.3701-.3701-.393-.9637-.0443-1.3541C21.7795 6.45931 35.1114 0 49.9519 0 77.5927 0 100 22.4073 100 50.0481c0 14.8405-6.4593 28.1724-16.7199 37.3375-.3903.3487-.984.3258-1.3542-.0443L12.6587 18.074Z" />
    </svg>
  );
}

function ProviderIcon({
  provider,
  size = 14,
}: {
  provider: LinkedIssue["provider"];
  size?: number;
}) {
  return provider === "linear" ? (
    <LinearIcon size={size} />
  ) : (
    <GitHubIcon size={size} className="shrink-0" />
  );
}

const providerName = { github: "GitHub", linear: "Linear" } as const;

/** The issue's state as a badge: GitHub's open and closed (completed in
 *  merged purple, not planned grey), Linear's own state name toned by its
 *  kind. */
function issueState(issue: LinkedIssue): { label: string; tone: BadgeTone } {
  if (issue.provider === "github") {
    if (issue.state === "open") return { label: "Open", tone: "positive" };
    if (issue.state_reason === "not_planned")
      return { label: "Closed as not planned", tone: "neutral" };
    return { label: "Closed", tone: "merged" };
  }
  const tone: BadgeTone =
    issue.state_type === "started"
      ? "info"
      : issue.state_type === "completed"
        ? "merged"
        : "neutral";
  return { label: issue.state || "Unknown", tone };
}

function query(repository: string, number: number) {
  return `repository=${encodeURIComponent(repository)}&pr=${number}`;
}

/** The issues the pull request links to, read again when it changes on
 *  GitHub. A refresh keeps the issues shown until the new answer arrives. */
export function useLinkedIssues({ repository, number, updated_at }: PR) {
  const [state, setState] = useState<LinkedIssuesState>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);
  const shown = useRef("");
  useEffect(() => {
    const pull = `${repository}#${number}`;
    if (shown.current !== pull) {
      shown.current = pull;
      setState({ status: "loading" });
    }
    const abort = new AbortController();
    request<LinkedIssue[]>(
      `api/prs/issues?${query(repository, number)}`,
      undefined,
      "GET",
      abort.signal,
    ).then(
      (issues) => {
        if (!abort.signal.aborted)
          setState({ status: "ready", issues: Array.isArray(issues) ? issues : [] });
      },
      () => {
        if (!abort.signal.aborted)
          setState((current) => (current.status === "ready" ? current : { status: "failed" }));
      },
    );
    return () => abort.abort();
  }, [repository, number, updated_at, attempt]);
  return { state, retry: () => setAttempt((n) => n + 1) };
}

/** The review viewer's Linked issues group, below Commits: each issue a rail
 *  row, the pane the list or the issue opened. Left out while the issues are
 *  read and when there are none, so most pull requests show no empty row. */
export function linkedIssuesSlot(
  linked: ReturnType<typeof useLinkedIssues>,
  pr: { repository: string; number: number },
): ReviewListSlot | undefined {
  const { state, retry } = linked;
  if (state.status === "loading") return undefined;
  if (state.status === "ready" && state.issues.length === 0) return undefined;
  return {
    state:
      state.status === "ready"
        ? {
            status: "ready",
            items: state.issues.map((issue) => ({
              id: issue.id,
              label: `${issue.key} ${issue.title}`,
            })),
          }
        : { status: "failed" },
    renderPane: (selected, actions) => (
      <LinkedIssuesPane
        state={state}
        selected={selected}
        actions={actions}
        retry={retry}
        repository={pr.repository}
        number={pr.number}
      />
    ),
  };
}

function LinkedIssuesPane({
  state,
  selected,
  actions,
  retry,
  repository,
  number,
}: {
  state: LinkedIssuesState;
  selected: string | null;
  actions: ReviewViewerActions;
  retry: () => void;
  repository: string;
  number: number;
}) {
  if (state.status !== "ready")
    return (
      <>
        <CardHeader size="pane" title="Linked issues" />
        {state.status === "loading" ? (
          <div role="status" aria-label="Loading linked issues" className="space-y-3">
            <Skeleton height={64} />
          </div>
        ) : (
          <Failed>
            The linked issues could not be read.{" "}
            <Button variant="secondary" size="tiny" onClick={retry}>
              Retry
            </Button>
          </Failed>
        )}
      </>
    );
  const issue = selected ? state.issues.find((each) => each.id === selected) : undefined;
  if (issue)
    return (
      <div className="min-h-0 flex-1 wide:overflow-y-auto">
        <IssueDetailPane key={issue.id} issue={issue} repository={repository} number={number} />
      </div>
    );
  return (
    <>
      <CardHeader
        size="pane"
        title="Linked issues"
        detail={`${pluralize("issue", state.issues.length, true)} this pull request closes or its description mentions.`}
      />
      <div className="min-h-0 flex-1 wide:overflow-y-auto">
        {state.issues.length === 0 ? (
          <Empty title="No linked issues">This pull request links to no issues.</Empty>
        ) : (
          <ol className="flex flex-col gap-3">
            {state.issues.map((each) => (
              <Item key={each.id} id={`issue-${each.id}`} className="space-y-1.5">
                <JumpLink
                  tone="primary"
                  className="block font-medium [overflow-wrap:anywhere]"
                  onClick={() => actions.select({ kind: "issue", id: each.id })}
                >
                  {each.title || each.key}
                </JumpLink>
                <IssueFacts issue={each} />
              </Item>
            ))}
          </ol>
        )}
      </div>
    </>
  );
}

/** The issue's key with its tracker's mark, its state and, for an issue the
 *  pull request closes, that merging it does. */
function IssueFacts({ issue, children }: { issue: LinkedIssue; children?: ReactNode }) {
  const state = issueState(issue);
  return (
    <ItemMeta>
      <span className="inline-flex items-center gap-1 font-mono text-secondary">
        <ProviderIcon provider={issue.provider} size={12} />
        {issue.key}
      </span>
      <Badge tone={state.tone}>{state.label}</Badge>
      {issue.closes ? <span>Closes on merge</span> : null}
      {children}
    </ItemMeta>
  );
}

type Loaded<T> =
  | { status: "loading" }
  | { status: "failed"; message: string }
  | { status: "ready"; value: T };

/** One issue read whole: its description and comments in Markdown, with a
 *  link to it on its tracker. */
function IssueDetailPane({
  issue,
  repository,
  number,
}: {
  issue: LinkedIssue;
  repository: string;
  number: number;
}) {
  const [detail, setDetail] = useState<Loaded<IssueDetail>>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    setDetail({ status: "loading" });
    request<IssueDetail>(
      `api/prs/issue?${query(repository, number)}&id=${encodeURIComponent(issue.id)}`,
      undefined,
      "GET",
      abort.signal,
    ).then(
      (value) => {
        if (!abort.signal.aborted) setDetail({ status: "ready", value });
      },
      (e: unknown) => {
        if (!abort.signal.aborted)
          setDetail({
            status: "failed",
            message: e instanceof Error && e.message ? e.message : "The issue could not be read.",
          });
      },
    );
    return () => abort.abort();
  }, [issue.id, repository, number, attempt]);
  const shown = detail.status === "ready" ? detail.value : issue;
  const open = (
    <ActionLink
      variant="secondary"
      size="compact"
      href={issue.url}
      target="_blank"
      rel="noreferrer"
    >
      Open in {providerName[issue.provider]}
      <ExternalLinkIcon size={12} />
    </ActionLink>
  );
  return (
    <article aria-label={`${issue.key} ${issue.title}`} className="flex flex-col gap-4">
      <header className="flex flex-col gap-2">
        <div className="flex items-start justify-between gap-3">
          <h2 className="text-lg font-semibold text-primary [overflow-wrap:anywhere]">
            {shown.title || shown.key}
          </h2>
          <div className="flex-none">{open}</div>
        </div>
        <IssueFacts issue={shown}>
          {detail.status === "ready" && detail.value.author ? (
            <span>
              Opened by {detail.value.author}
              {detail.value.created_at ? ` on ${formatDate(detail.value.created_at)}` : ""}
            </span>
          ) : null}
        </IssueFacts>
        {detail.status === "ready" && detail.value.labels.length > 0 ? (
          <ul aria-label="Labels" className="flex flex-wrap gap-1">
            {detail.value.labels.map((label) => (
              <li key={label}>
                <Badge tone="neutral">{label}</Badge>
              </li>
            ))}
          </ul>
        ) : null}
      </header>
      {detail.status === "loading" ? (
        <div role="status" aria-label="Loading the issue" className="space-y-2">
          <Skeleton height={80} />
          <Skeleton height={40} />
        </div>
      ) : detail.status === "failed" ? (
        <Failed>
          {detail.message}{" "}
          <Button variant="secondary" size="tiny" onClick={() => setAttempt((n) => n + 1)}>
            Retry
          </Button>
        </Failed>
      ) : (
        <>
          {detail.value.body ? (
            <Markdown reading>{detail.value.body}</Markdown>
          ) : (
            <p className="text-tertiary">This issue has no description.</p>
          )}
          <IssueComments detail={detail.value} />
        </>
      )}
    </article>
  );
}

function IssueComments({ detail }: { detail: IssueDetail }) {
  if (detail.comments.length === 0) return null;
  const more = detail.comments_total - detail.comments.length;
  return (
    <section aria-label="Comments" className="flex flex-col gap-3 border-t border-subtle pt-4">
      <h3 className="text-base font-semibold text-primary">
        {pluralize("comment", detail.comments_total, true)}
      </h3>
      <ol className="flex flex-col gap-3">
        {detail.comments.map((comment, index) => (
          <Item key={comment.url || index} className="space-y-2">
            <ItemMeta>
              <span className="font-medium text-secondary">{comment.author || "Someone"}</span>
              {comment.created_at ? <span>{formatDate(comment.created_at)}</span> : null}
            </ItemMeta>
            <Markdown reading>{comment.body}</Markdown>
          </Item>
        ))}
      </ol>
      {more > 0 ? (
        <p className="text-xs text-tertiary">
          {pluralize("more comment", more, true)} on {providerName[detail.provider]}.
        </p>
      ) : null}
    </section>
  );
}

/** The linked issues as plain links, for a page without the review's rail,
 *  such as a pull request that still needs a local clone. */
export function LinkedIssueLinks({ pr }: { pr: PR }) {
  const { state } = useLinkedIssues(pr);
  if (state.status !== "ready" || state.issues.length === 0) return null;
  return (
    <ul aria-label="Linked issues" className="flex flex-wrap gap-2">
      {state.issues.map((issue) => (
        <li key={issue.id}>
          <a href={issue.url} target="_blank" rel="noreferrer" className="local-group-link">
            <ProviderIcon provider={issue.provider} />
            <strong>{issue.key}</strong> {issue.title} · {issueState(issue).label}
          </a>
        </li>
      ))}
    </ul>
  );
}
