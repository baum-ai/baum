import { useEffect, useRef, useState } from "react";
import { Alert, Button } from "@baum/viewer/components/ui";
import {
  ChevronDownIcon,
  CircleCheckIcon,
  CircleCrossIcon,
  CommentsIcon,
  ExternalLinkIcon,
  FilesIcon,
  PlusIcon,
  PullRequestIcon,
  RiskIcon,
  SectionIcon,
  SummaryIcon,
} from "@baum/viewer/components/icons";
import { Part } from "@baum/viewer/components/review-parts";
import { Markdown } from "@baum/viewer/components/markdown";
import { formatRelative } from "@baum/viewer/components/format";
import { cn } from "@baum/viewer/components/classnames";
import { SECONDARY } from "./action-classes";
import { LocalRequestError, appURL, request, type Entry } from "./api";
import { MenuButton, useContextMenu, type MenuItem } from "./context-menu";
import { useModal } from "./modal";
import { NineDots } from "./nine-dots";
import { COMMAND } from "./shortcuts";
import { githubToast, REVIEW_SENT_TITLES } from "./github-toast";
import { useToast } from "./toast";
import { ViewerLink } from "@baum/viewer/navigation";
import { SavedStateNotice, useUIState } from "./ui-state";
import {
  afterSent,
  needsSummary,
  sentRecord,
  reviewState,
  standingVerdict,
  pendingReviewState,
  pendingSubmission,
  placeText,
  reviewEvents,
  type CommentPlace,
  type CommentTarget,
  type PendingComment,
  type PendingReview,
  type ReviewEvent,
  type SentReview,
} from "./pending-review-model";

export const EVENT_LABELS: Record<ReviewEvent, string> = {
  APPROVE: "Approve",
  COMMENT: "Comment",
  REQUEST_CHANGES: "Request changes",
};

/** The reader's own review of a pull request: its comments and summary as
 *  the daemon keeps them, and the changes to them. */
export function usePendingReview(entry: Entry) {
  const state = useUIState(pendingReviewState(entry.pull_request));
  const add = (target: CommentTarget, place: CommentPlace | null, head: string, body: string) => {
    // Made once, outside the change: a change is replayed on every render,
    // save and conflict, and each replay must add the same comment.
    const comment: PendingComment = {
      id: crypto.randomUUID(),
      target,
      body,
      place,
      head,
      created: Date.now(),
    };
    state.update((current) => ({ ...current, comments: [...current.comments, comment] }));
  };
  const edit = (id: string, body: string) =>
    state.update((current) => ({
      ...current,
      comments: current.comments.map((c) => (c.id === id ? { ...c, body } : c)),
    }));
  const remove = (id: string) =>
    state.update((current) => ({
      ...current,
      comments: current.comments.filter((c) => c.id !== id),
    }));
  return { ...state, add, edit, remove };
}

/** When a review was sent, as "5 minutes ago". */
const sentWhen = (at: number) => formatRelative(new Date(at).toISOString());

/** How the review button and dialog speak of a review the reader sent:
 *  the button's label, its icon, and the sentence that says when. */
const SENT_STATES: Record<
  ReviewEvent,
  { label: string; icon: typeof CircleCheckIcon; said: string; kind: string }
> = {
  APPROVE: {
    label: "Approved",
    icon: CircleCheckIcon,
    said: "You approved this",
    kind: "approved",
  },
  COMMENT: { label: "Commented", icon: CommentsIcon, said: "You commented", kind: "commented" },
  REQUEST_CHANGES: {
    label: "Changes requested",
    icon: CircleCrossIcon,
    said: "You requested changes",
    kind: "changes_requested",
  },
};

/** Sends the review, as Snooze picks a time: the button opens a menu of
 *  verdicts, and each opens the dialog on it. On the reader's own pull
 *  request GitHub only takes comments, so it is a Comment button straight to
 *  the dialog. Once the reader sent a review from here it says so, as
 *  `reviewState` has it (Approved, Changes requested or Commented, with the
 *  verdict's icon and colour), and still opens the menu to review again. The
 *  page's v presses it. */
export function ReviewButton({
  entry,
  count,
  review,
  className,
}: {
  entry: Entry;
  /** The comments waiting to be sent. */
  count: number;
  review: (event: ReviewEvent) => void;
  className?: string;
}) {
  const menu = useContextMenu();
  const button = useRef<HTMLButtonElement>(null);
  const own = entry.pull_request.authored_by_me;
  const state = reviewState(entry.pull_request, usePendingReview(entry).value);
  const shown = state ? SENT_STATES[state.review.event] : null;
  const Icon = shown?.icon;
  const items: MenuItem[] = (["APPROVE", "COMMENT", "REQUEST_CHANGES"] as const).map((event) => ({
    label: EVENT_LABELS[event],
    onSelect: () => review(event),
  }));
  const open = menu.anchor !== null && menu.anchor === button.current;
  return (
    <>
      <button
        ref={button}
        type="button"
        data-review-button=""
        data-review-state={state?.kind}
        className={cn(SECONDARY, state && `review-button-${state.kind}`, className)}
        title={
          shown && state
            ? `${shown.said}${state.review.unit ? ` via ${state.review.unit.kind ?? "unit"} ${state.review.unit.title}` : ""} ${sentWhen(state.review.at)}${state.review.url ? "" : ", in baum only (not on GitHub)"}`
            : undefined
        }
        aria-keyshortcuts="v"
        aria-haspopup={own ? undefined : "menu"}
        aria-expanded={own ? undefined : open}
        aria-controls={open ? menu.id : undefined}
        onClick={(event) => {
          if (own) return review("COMMENT");
          const target = event.currentTarget;
          // Opened by v rather than by pressing the button, the menu gives the
          // keys back to where they were, so Esc leaves no ring on the button.
          const opener = window.document.activeElement;
          if (target.dataset.closing !== undefined) delete target.dataset.closing;
          else
            menu.openFrom(
              target,
              items,
              "Review verdicts",
              false,
              opener === target ? undefined : opener,
            );
        }}
        onPointerLeave={(event) => delete event.currentTarget.dataset.closing}
      >
        {Icon ? <Icon size={14} className="review-state-icon" /> : null}
        {shown ? shown.label : own ? "Comment" : "Approve"}
        {count ? <span className="review-count">{count}</span> : null}
        {own ? null : <ChevronDownIcon size={14} className="text-tertiary" />}
        <kbd aria-hidden="true" className="key-hint">
          v
        </kbd>
      </button>
      {menu.menu}
    </>
  );
}

type Sending =
  | { state: "idle" }
  | { state: "sending" }
  | { state: "failed"; message: string; code?: string };

/** Confirms the review and sends it to GitHub with the comments and summary
 *  the reader wrote, which are then cleared from the draft. */
export function ReviewDialog({
  entry,
  event: initial,
  close,
  sent,
}: {
  entry: Entry;
  event: ReviewEvent;
  close: () => void;
  /** Called with the review's URL once GitHub has it. */
  sent: (url: string) => void;
}) {
  const pr = entry.pull_request;
  const dialog = useModal();
  const toast = useToast();
  const draft = usePendingReview(entry);
  const review = draft.value;
  const events = reviewEvents(pr, review);
  // What the reader last said from here: the verdict that stands, else
  // their latest comment.
  const lastComment = (review.sent ?? []).findLast((r) => r.event === "COMMENT");
  const said =
    standingVerdict(pr, review) ??
    (lastComment
      ? { ...lastComment, current: !lastComment.head || lastComment.head === pr.head_sha }
      : null);
  const [picked, setPicked] = useState(initial);
  const [sending, setSending] = useState<Sending>({ state: "idle" });
  const event = events.find((e) => e.id === picked && e.ok)?.id ?? null;
  const busy = sending.state === "sending";
  const missing = event !== null && needsSummary(event, review);
  const ready = Boolean(event) && !missing && draft.ready && !busy;
  // A comment or a request for changes opened with nothing said yet starts
  // in the summary, which it needs.
  const summary = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (needsSummary(initial, review)) summary.current?.focus();
  }, [draft.ready]);
  const send = async (inline: boolean) => {
    if (!event) return;
    setSending({ state: "sending" });
    const snapshot: PendingReview = review;
    try {
      const answer = await request<{ url: string }>(
        "api/prs/review",
        pendingSubmission(pr, snapshot, event, inline),
      );
      const record = sentRecord(snapshot, event, answer.url, Date.now(), pr.head_sha);
      draft.update((current) => afterSent(current, snapshot, record));
      toast(githubToast(pr, REVIEW_SENT_TITLES[event], answer.url));
      sent(answer.url);
      close();
    } catch (error) {
      setSending({
        state: "failed",
        message: error instanceof Error ? error.message : "The review could not be sent.",
        code: error instanceof LocalRequestError ? error.code : undefined,
      });
    }
  };
  const inline = review.comments.filter((c) => c.place && c.head === pr.head_sha).length;
  return (
    <dialog
      ref={dialog}
      className="review-dialog"
      onCancel={(cancel) => {
        if (busy) cancel.preventDefault();
        else close();
      }}
      onKeyDown={(key) => {
        if (key.key === "Enter" && (key.metaKey || key.ctrlKey) && ready) {
          key.preventDefault();
          void send(true);
          return;
        }
        // j and k step through the verdicts GitHub takes, as in the merge
        // dialog; the summary keeps them for typing.
        const step = key.key === "j" ? 1 : key.key === "k" ? -1 : 0;
        if (
          !step ||
          busy ||
          key.metaKey ||
          key.ctrlKey ||
          key.altKey ||
          key.nativeEvent.isComposing ||
          (key.target instanceof HTMLElement && key.target.closest("textarea"))
        )
          return;
        key.preventDefault();
        const allowed = events.filter((e) => e.ok).map((e) => e.id);
        const at = allowed.indexOf(event ?? allowed[0]!);
        const next = allowed[Math.min(allowed.length - 1, Math.max(0, at + step))];
        if (!next) return;
        setPicked(next);
        dialog.current
          ?.querySelector<HTMLInputElement>(`input[name="review-event"][value="${next}"]`)
          ?.focus();
      }}
      aria-labelledby="review-title"
    >
      <h2 id="review-title" className="text-lg font-semibold">
        Review pull request #{pr.number}
      </h2>
      <p className="my-3 text-secondary">
        {pr.title} · {pr.repository}
      </p>
      {said ? <SaidBefore review={said} /> : null}
      <fieldset className="merge-methods" disabled={busy}>
        <legend className="sr-only">Verdict</legend>
        {events.map((e) => (
          <label key={e.id} aria-disabled={!e.ok} className={e.ok ? undefined : "opacity-60"}>
            <input
              type="radio"
              name="review-event"
              value={e.id}
              checked={event === e.id}
              disabled={!e.ok}
              onChange={() => setPicked(e.id)}
            />
            <span>
              {e.label}
              <small>{e.hint}</small>
            </span>
          </label>
        ))}
      </fieldset>
      <label className="review-field">
        {event !== "APPROVE" && review.comments.length === 0 ? "Summary" : "Summary (optional)"}
        <textarea
          ref={summary}
          className="review-textarea"
          value={review.note}
          disabled={busy}
          onChange={(change) => {
            const note = change.target.value;
            draft.update((current) => ({ ...current, note }));
          }}
        />
      </label>
      {review.comments.length ? (
        <div className="review-field">
          <p>
            {review.comments.length === 1
              ? "Your comment goes with it"
              : `Your ${review.comments.length} comments go with it`}
            {inline < review.comments.length
              ? inline
                ? `, ${inline} on ${inline === 1 ? "its line" : "their lines"} and the rest in the summary:`
                : ", in the summary:"
              : ", each on its line:"}
          </p>
          <ul className="review-dialog-comments">
            {review.comments.map((comment) => (
              <li key={comment.id}>
                <span>
                  {comment.target.title}
                  {placeText(comment.place) ? ` · ${placeText(comment.place)}` : ""}
                </span>
                <p>{comment.body}</p>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {/* Saves run as the reader types; only a failure is worth saying. */}
      {draft.error ? <SavedStateNotice state={draft} label="review" /> : null}
      {sending.state === "failed" ? (
        <Alert>
          {sending.message}
          {sending.code === "invalid_line" ? (
            <>
              {" "}
              <Button size="compact" variant="secondary" onClick={() => void send(false)}>
                Put the comments in the summary instead
              </Button>
            </>
          ) : null}
        </Alert>
      ) : null}
      <div className="mt-4 flex items-center justify-end gap-2">
        {missing ? (
          <span className="mr-auto text-xs text-tertiary">Write a summary to send it</span>
        ) : null}
        <Button variant="ghost" size="compact" disabled={busy} onClick={close}>
          Cancel
          <kbd aria-hidden="true" className="key-hint">
            Esc
          </kbd>
        </Button>
        <Button size="compact" disabled={!ready} onClick={() => void send(true)}>
          {busy ? (
            <>
              <NineDots tone="text" />
              Sending…
            </>
          ) : (
            <>
              {event ? EVENT_LABELS[event] : "Send"}
              <kbd aria-hidden="true" className="key-hint">
                {COMMAND}↵
              </kbd>
            </>
          )}
        </Button>
      </div>
    </dialog>
  );
}

/** "via unit <title>", or "via stack" or "via group" as it was, the title a
 *  link to its page: how an approval given through a review unit names it. */
export function ViaUnit({ unit }: { unit: NonNullable<SentReview["unit"]> }) {
  return (
    <>
      via {unit.kind ?? "unit"}{" "}
      <ViewerLink
        href={appURL(`?group=${encodeURIComponent(unit.id)}`)}
        className="review-via-unit"
      >
        {unit.title}
      </ViewerLink>
    </>
  );
}

/** The dialog's word on what the reader already said from here, so
 *  reviewing again is a choice made knowing it: the verdict, the unit it was
 *  given through, when, whether commits came after, and the link to it on
 *  GitHub when it was posted there. */
function SaidBefore({ review }: { review: SentReview & { current: boolean } }) {
  const { icon: Icon, said, kind } = SENT_STATES[review.event];
  return (
    <p className={`review-standing review-standing-${kind}`}>
      <Icon size={14} className="flex-none" />
      <span className="min-w-0 flex-1">
        {said} {review.unit ? <ViaUnit unit={review.unit} /> : null} {sentWhen(review.at)}
        {review.current ? "" : ", before its latest commits"}
        {review.url ? "." : ", in baum only (not on GitHub)."}
      </span>
      {review.url ? (
        <a href={review.url} target="_blank" rel="noreferrer" className="review-standing-link">
          Open on GitHub
          <ExternalLinkIcon size={12} />
        </a>
      ) : null}
    </p>
  );
}

/** A comment being written: a new one on `target` (starting from `body`,
 *  as Add as comment on a risk starts it), or an edit of `id`. */
export type Composer =
  | {
      kind: "new";
      target: CommentTarget;
      place: CommentPlace | null;
      head: string;
      body?: string;
    }
  | { kind: "edit"; id: string };

/** The icon beside a comment: what it is on. */
const TARGET_ICONS: Record<CommentTarget["kind"], typeof CommentsIcon> = {
  general: PullRequestIcon,
  section: SectionIcon,
  risk: RiskIcon,
  file: FilesIcon,
  tile: SummaryIcon,
};

/** What a comment is on: its icon, the item's title and the lines. */
function CommentOn({ target, where }: { target: CommentTarget; where: string }) {
  const Icon = TARGET_ICONS[target.kind];
  return (
    <span className="review-comment-on">
      <Icon size={13} className="review-comment-icon" />
      <span className="review-comment-title">
        {target.title}
        {where ? <code className="review-comment-where">{where}</code> : null}
      </span>
    </span>
  );
}

/** The side pane's Comments tab: the comments of the reader's review, in the
 *  order written, as one thread with the box for the next one at its foot,
 *  and the way to send them under it. */
export function CommentsPane({
  entry,
  current,
  composer,
  setComposer,
  review,
  fresh = null,
}: {
  entry: Entry;
  /** What a new comment is about: the item being read. */
  current: { target: CommentTarget; place: CommentPlace | null; head: string };
  composer: Composer | null;
  setComposer: (composer: Composer | null) => void;
  review: (event: ReviewEvent) => void;
  /** The URL of the review just sent from here, which the Sent list marks
   *  and gives the focus when the host reveals the tab. */
  fresh?: string | null;
}) {
  const draft = usePendingReview(entry);
  const comments = draft.value.comments;
  const menu = useContextMenu();
  const editing = composer?.kind === "edit" ? composer.id : null;
  const items = (comment: PendingComment): MenuItem[] => [
    { label: "Edit", onSelect: () => setComposer({ kind: "edit", id: comment.id }) },
    { label: "Delete", danger: true, onSelect: () => draft.remove(comment.id) },
  ];
  const adding = composer?.kind === "new" ? composer : null;
  const on =
    current.target.kind === "general"
      ? "Comment on the pull request"
      : `Comment on ${current.target.title}`;
  const waiting = comments.length;
  return (
    <div className="space-y-7">
      <Part label="Your review">
        <div className="review-thread">
          {waiting ? (
            <ol className="review-thread-list">
              {comments.map((comment) =>
                editing === comment.id ? (
                  <li key={comment.id} className="review-thread-item">
                    <CommentBox
                      label={`Edit the comment on ${comment.target.title}`}
                      target={comment.target}
                      where={placeText(comment.place)}
                      initial={comment.body}
                      save={(body) => {
                        draft.edit(comment.id, body);
                        setComposer(null);
                      }}
                      cancel={() => setComposer(null)}
                    />
                  </li>
                ) : (
                  <li
                    key={comment.id}
                    className="review-thread-item review-comment"
                    onContextMenu={(event) =>
                      menu.open(event, items(comment), comment.target.title)
                    }
                  >
                    <div className="review-comment-head">
                      <CommentOn target={comment.target} where={placeText(comment.place)} />
                      <MenuButton
                        label={`Comment on ${comment.target.title}`}
                        items={() => items(comment)}
                        menu={menu}
                      />
                    </div>
                    <Markdown html={false} className="review-comment-body">
                      {comment.body}
                    </Markdown>
                  </li>
                ),
              )}
            </ol>
          ) : adding ? null : (
            <div className="review-thread-empty">
              <CommentsIcon size={18} className="text-tertiary" />
              <p className="font-medium text-secondary">No comments yet</p>
              <p className="text-tertiary">
                What you write here waits in your review and goes to GitHub when you send it.
              </p>
            </div>
          )}
          <div className="review-thread-compose">
            {adding ? (
              <CommentBox
                // A comment started from other text starts its box afresh.
                key={adding.body ?? ""}
                label={
                  adding.target.kind === "general" ? "Comment" : `Comment on ${adding.target.title}`
                }
                target={adding.target}
                where={placeText(adding.place)}
                initial={adding.body ?? ""}
                save={(body) => {
                  draft.add(adding.target, adding.place, adding.head, body);
                  setComposer(null);
                }}
                cancel={() => setComposer(null)}
              />
            ) : (
              <button
                type="button"
                className="review-compose-prompt"
                title={on}
                aria-keyshortcuts="c"
                onClick={() => setComposer({ kind: "new", ...current })}
              >
                <PlusIcon size={14} className="flex-none" />
                <span className="min-w-0 flex-1 truncate">{on}…</span>
                <kbd aria-hidden="true" className="key-hint">
                  c
                </kbd>
              </button>
            )}
          </div>
        </div>
        {/* The page's header has the review button too; here it is the way
            to send what waits, so it shows only once something does. */}
        {waiting ? (
          <div className="review-thread-foot">
            <span title="They go to GitHub with your review">
              {waiting === 1 ? "1 comment" : `${waiting} comments`} waiting
            </span>
            <ReviewButton entry={entry} count={waiting} review={review} />
          </div>
        ) : null}
        {menu.menu}
        {draft.error ? <SavedStateNotice state={draft} label="comments" /> : null}
      </Part>
      <SentReviews sent={draft.value.sent ?? []} fresh={fresh} />
    </div>
  );
}

const SENT_LABELS: Record<ReviewEvent, string> = {
  APPROVE: "Approved",
  COMMENT: "Commented",
  REQUEST_CHANGES: "Requested changes",
};

/** The reviews sent from here, newest first, as they were sent: the verdict
 *  (with the unit it was given through), when, the summary and the
 *  comments, each a link to the review on GitHub when it is there. Other
 *  reviews of the pull request are GitHub's to show. */
function SentReviews({ sent, fresh }: { sent: SentReview[]; fresh: string | null }) {
  if (sent.length === 0) return null;
  const latest = sent[sent.length - 1]!;
  return (
    <Part label="Sent">
      <ol className="review-thread review-thread-list">
        {[...sent].reverse().map((review) => {
          const isFresh = review === latest && review.url === fresh;
          const Icon = SENT_STATES[review.event].icon;
          return (
            <li
              key={`${review.url}@${review.at}`}
              className={cn(
                "review-thread-item review-sent",
                isFresh && `fresh fresh-${review.event.toLowerCase()}`,
              )}
              data-autofocus={isFresh ? "" : undefined}
              tabIndex={isFresh ? -1 : undefined}
            >
              <div className="review-sent-head">
                <span className={`review-sent-verdict review-sent-${review.event.toLowerCase()}`}>
                  <Icon size={14} className="flex-none" />
                  {SENT_LABELS[review.event]}
                </span>
                {review.unit ? (
                  <span className="review-sent-unit">
                    <ViaUnit unit={review.unit} />
                  </span>
                ) : null}
                <time dateTime={new Date(review.at).toISOString()} className="review-sent-when">
                  {sentWhen(review.at)}
                </time>
                {review.url ? (
                  <a
                    href={review.url}
                    target="_blank"
                    rel="noreferrer"
                    className="review-sent-link"
                    aria-label="Open the review on GitHub"
                    title="Open it on GitHub"
                  >
                    <ExternalLinkIcon size={13} />
                  </a>
                ) : null}
              </div>
              {review.note ? (
                <Markdown html={false} className="review-comment-body">
                  {review.note}
                </Markdown>
              ) : null}
              {review.comments.length ? (
                <ul className="review-sent-comments">
                  {review.comments.map((comment, index) => (
                    <li key={index}>
                      <span className="review-comment-on">
                        <span className="review-comment-title">
                          {comment.title}
                          {comment.where ? (
                            <code className="review-comment-where">{comment.where}</code>
                          ) : null}
                        </span>
                      </span>
                      <Markdown html={false} className="review-comment-body">
                        {comment.body}
                      </Markdown>
                    </li>
                  ))}
                </ul>
              ) : null}
            </li>
          );
        })}
      </ol>
    </Part>
  );
}

/** The box a comment is written in, under what it is on: ⌘↵ saves it, Esc
 *  puts it away. */
function CommentBox({
  label,
  target,
  where,
  initial,
  save,
  cancel,
}: {
  /** The box's accessible name. */
  label: string;
  target: CommentTarget;
  where: string;
  initial: string;
  save: (body: string) => void;
  cancel: () => void;
}) {
  const [body, setBody] = useState(initial);
  const box = useRef<HTMLTextAreaElement>(null);
  // The caret goes after what is already written, ready to add to it.
  useEffect(() => {
    const field = box.current;
    if (!field) return;
    field.focus();
    field.setSelectionRange(field.value.length, field.value.length);
  }, []);
  const done = () => {
    if (body.trim()) save(body.trim());
  };
  return (
    <form
      className="review-comment-box"
      onSubmit={(submit) => {
        submit.preventDefault();
        done();
      }}
    >
      <CommentOn target={target} where={where} />
      <textarea
        ref={box}
        aria-label={label}
        placeholder="Write a comment…"
        data-autofocus=""
        className="review-textarea"
        value={body}
        onChange={(change) => setBody(change.target.value)}
        onKeyDown={(key) => {
          if (key.key === "Enter" && (key.metaKey || key.ctrlKey)) {
            key.preventDefault();
            done();
          } else if (key.key === "Escape") {
            key.preventDefault();
            key.stopPropagation();
            cancel();
          }
        }}
      />
      <div className="flex justify-end gap-2">
        <Button variant="ghost" size="compact" type="button" onClick={cancel}>
          Cancel
          <kbd aria-hidden="true" className="key-hint">
            Esc
          </kbd>
        </Button>
        <Button size="compact" type="submit" disabled={!body.trim()}>
          Save
          <kbd aria-hidden="true" className="key-hint">
            {COMMAND}↵
          </kbd>
        </Button>
      </div>
    </form>
  );
}
