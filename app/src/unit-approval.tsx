import { useEffect, useState } from "react";
import { Alert, Button } from "@baum/viewer/components/ui";
import {
  CircleCheckIcon,
  CircleCrossIcon,
  ExternalLinkIcon,
  WarningIcon,
} from "@baum/viewer/components/icons";
import { SECONDARY } from "./action-classes";
import { request, type Entry } from "./api";
import { useModal } from "./modal";
import { NineDots } from "./nine-dots";
import { pendingReviewState } from "./pending-review-model";
import { COMMAND } from "./shortcuts";
import type { Unit } from "./units";

/** What approving a unit did, or with `dry_run` would do (`POST
 *  api/groups/<id>/approve`): each pull request approved, with its review
 *  on GitHub or why posting it failed, each one skipped, with why, and each
 *  one whose approval could not be recorded. */
export type UnitApprovalResult = {
  version: number;
  dry_run?: boolean;
  /** `note`: what went wrong after GitHub took it. */
  approved: { number: number; head_sha: string; url?: string; error?: string; note?: string }[];
  skipped: { number: number; reason: string }[];
  /** Commits without a pull request, approved in baum only; absent from an
   *  older daemon. */
  approved_commits?: string[];
  skipped_commits?: { sha: string; reason: string }[];
  /** A pull request (`number`) or commit (`sha`) not approved, and why. */
  failed?: { number?: number; sha?: string; error: string }[];
};

/** What is approved: a review unit, a person's group or a stack, which are
 *  all units and are approved alike. */
export type ApprovalNoun = "unit" | "group" | "stack";

const skippedReason = (noun: ApprovalNoun): Record<string, string> => ({
  changed: noun === "stack" ? "changed since its review" : "changed since this review",
  not_reviewed: noun === "stack" ? "not reviewed yet" : "not in this review",
  unknown: "its current state is not known",
  changes_requested: "you requested changes",
  own: "your own pull request",
  approved: "already approved at this commit",
  merged: "merged",
  closed: "closed",
  left: `no longer in the ${noun}`,
});

/** Why a commit without a pull request was skipped: it has no head to
 *  change. */
const SKIPPED_COMMIT: Record<string, string> = {
  not_reviewed: "not in this review",
  approved: "already approved",
  left: "no longer in the unit",
};

/** Why nothing of a unit can be approved before asking: every open pull
 *  request in it is the reader's own, which GitHub never lets them approve,
 *  and it has no commit without a pull request left to approve. */
export function ownOnly(unit: Unit, entries: Entry[]): boolean {
  const open = unit.pull_requests.filter((p) => p.state === "open");
  return (
    open.length > 0 &&
    !unit.commits?.some((c) => !c.approved) &&
    open.every((p) =>
      entries.some((e) => e.pull_request.number === p.number && e.pull_request.authored_by_me),
    )
  );
}

/** Approves a unit's pull requests from its page: each open one at the
 *  commit the unit's latest review covered, or a stack's at the commit its
 *  own latest review covered. The dialog first lists what would be approved
 *  and skipped. The approvals stay in baum unless the reader also posts them
 *  to GitHub. With `entries`, a unit whose open pull requests are all the
 *  reader's own offers the button disabled, saying why. */
export function UnitApproveButton({
  id,
  repository,
  version,
  unit,
  noun = "unit",
  entries,
}: {
  id: string;
  repository: string;
  /** The review version on screen, which must be the unit's latest; a
   *  stack's is 0, its members' own reviews. */
  version: number;
  unit: Unit;
  noun?: ApprovalNoun;
  /** The listed pull requests of the unit's repository. */
  entries?: Entry[];
}) {
  const [open, setOpen] = useState(false);
  if (entries && ownOnly(unit, entries))
    return (
      <span
        className="inline-flex"
        title={`Every open pull request in this ${noun} is your own, and GitHub doesn't let you approve your own pull request.`}
      >
        <button type="button" className={SECONDARY} disabled>
          Approve {noun}…
        </button>
      </span>
    );
  return (
    <>
      <button type="button" className={SECONDARY} onClick={() => setOpen(true)}>
        Approve {noun}…
      </button>
      {open ? (
        <UnitApprovalDialog
          id={id}
          repository={repository}
          version={version}
          unit={unit}
          noun={noun}
          close={() => setOpen(false)}
        />
      ) : null}
    </>
  );
}

/** One approval's lines: each pull request and commit approved (or, on a
 *  preview, to be), skipped with why, or not approved with why. */
export function ApprovalLines({
  approval,
  noun,
  named,
  commit,
}: {
  approval: UnitApprovalResult;
  noun: ApprovalNoun;
  named: (number: number) => string;
  commit: (sha: string) => string;
}) {
  const SKIPPED = skippedReason(noun);
  const preview = approval.dry_run === true;
  const approve = preview ? "Will approve" : "Approved";
  const skip = preview ? "Will skip" : "Skipped";
  return (
    <>
      {approval.approved.map((a) => (
        <li key={a.number} data-approved="">
          <CircleCheckIcon size={14} className="flex-none text-status-positive" />
          <span className="min-w-0 flex-1">
            {approve} {named(a.number)}
            {a.error ? (
              <span className="block text-status-critical">Approved in baum only — {a.error}</span>
            ) : null}
            {a.note ? <span className="block text-status-caution">{a.note}</span> : null}
          </span>
          {a.url ? (
            <a href={a.url} target="_blank" rel="noreferrer" className="review-standing-link">
              Open on GitHub
              <ExternalLinkIcon size={12} />
            </a>
          ) : null}
        </li>
      ))}
      {(approval.approved_commits ?? []).map((sha) => (
        <li key={sha} data-approved="">
          <CircleCheckIcon size={14} className="flex-none text-status-positive" />
          <span className="min-w-0 flex-1">
            {approve} {commit(sha)}
            <span className="block text-secondary">No pull request: approved in baum only</span>
          </span>
        </li>
      ))}
      {(approval.failed ?? []).map((f) => (
        <li key={f.sha ?? f.number} data-failed="">
          <CircleCrossIcon size={14} className="flex-none text-status-critical" />
          <span className="min-w-0 flex-1 text-status-critical">
            Not approved {f.sha ? commit(f.sha) : named(f.number ?? 0)}: {f.error}
          </span>
        </li>
      ))}
      {approval.skipped.map((s) => (
        <li key={s.number} data-skipped={s.reason}>
          <span aria-hidden="true" className="unit-approval-spacer" />
          <span className="min-w-0 flex-1 text-secondary">
            {skip} {named(s.number)}: {SKIPPED[s.reason] ?? s.reason.replaceAll("_", " ")}
          </span>
        </li>
      ))}
      {(approval.skipped_commits ?? []).map((s) => (
        <li key={s.sha} data-skipped={s.reason}>
          <span aria-hidden="true" className="unit-approval-spacer" />
          <span className="min-w-0 flex-1 text-secondary">
            {skip} {commit(s.sha)}: {SKIPPED_COMMIT[s.reason] ?? s.reason.replaceAll("_", " ")}
          </span>
        </li>
      ))}
      {approval.approved.length +
        approval.skipped.length +
        (approval.approved_commits?.length ?? 0) +
        (approval.skipped_commits?.length ?? 0) +
        (approval.failed?.length ?? 0) ===
      0 ? (
        <li className="text-secondary">The {noun} has no pull request to approve.</li>
      ) : null}
    </>
  );
}

/** The preview's word before confirming: that nothing would be approved,
 *  that the reader's own pull requests are skipped, and that the review is
 *  out of date for some. */
export function PreviewNotes({
  preview,
  noun,
}: {
  preview: UnitApprovalResult;
  noun: ApprovalNoun;
}) {
  const reasons = preview.skipped.map((s) => s.reason);
  const own = reasons.filter((r) => r === "own").length;
  const changed = reasons.filter((r) => r === "changed").length;
  const unreviewed = reasons.filter((r) => r === "not_reviewed").length;
  const outdated = changed + unreviewed;
  const prs = (n: number, verb: string) =>
    n === 1 ? `One pull request ${verb}` : `${n} pull requests ${verb === "has" ? "have" : verb}`;
  const them = (n: number) => (n === 1 ? "it" : "them");
  const none = preview.approved.length + (preview.approved_commits?.length ?? 0) === 0;
  const notes = [
    none ? `Nothing in this ${noun} can be approved now.` : "",
    own
      ? own === 1
        ? "One pull request is your own: GitHub doesn't let you approve your own pull request, so it is skipped."
        : `${own} pull requests are your own: GitHub doesn't let you approve your own pull requests, so they are skipped.`
      : "",
    noun !== "stack" && outdated
      ? `This review is out of date for ${outdated === 1 ? "one pull request" : `${outdated} pull requests`}. Regenerate it to approve ${them(outdated)}.`
      : "",
    // A stack approves each at its own latest review.
    noun === "stack" && changed
      ? `${prs(changed, "has")} new commits since ${changed === 1 ? "its" : "their"} review. Review ${them(changed)} again to approve ${them(changed)}.`
      : "",
    noun === "stack" && unreviewed
      ? `${prs(unreviewed, "has")} no review yet. Review ${them(unreviewed)} to approve ${them(unreviewed)}.`
      : "",
  ].filter(Boolean);
  if (!notes.length) return null;
  return (
    <div className="unit-approval-note" role="status">
      <WarningIcon size={14} className="mt-0.5 flex-none" />
      <span className="min-w-0 flex-1">
        {notes.map((note) => (
          <span key={note} className="block">
            {note}
          </span>
        ))}
      </span>
    </div>
  );
}

function UnitApprovalDialog({
  id,
  repository,
  version,
  unit,
  noun,
  close,
}: {
  id: string;
  repository: string;
  version: number;
  unit: Unit;
  noun: ApprovalNoun;
  close: () => void;
}) {
  const dialog = useModal();
  const [message, setMessage] = useState("");
  const [github, setGitHub] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [preview, setPreview] = useState<UnitApprovalResult | null>(null);
  const [previewError, setPreviewError] = useState("");
  // Bumped by Retry to ask for the preview again.
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<UnitApprovalResult | null>(null);
  const titles = new Map(unit.pull_requests.map((p) => [p.number, p.title]));
  const named = (number: number) =>
    `#${number}${titles.get(number) ? ` ${titles.get(number)}` : ""}`;
  const subjects = new Map((unit.commits ?? []).map((c) => [c.sha, c.title]));
  const commit = (sha: string) =>
    `${sha.slice(0, 7)}${subjects.get(sha) ? ` ${subjects.get(sha)}` : ""}`;
  const path = `api/groups/${encodeURIComponent(id)}/approve`;
  // What approving would do, read again when posting to GitHub is turned on
  // or off: one approved in baum only is posted when it is on.
  useEffect(() => {
    const abort = new AbortController();
    setPreview(null);
    setPreviewError("");
    request<UnitApprovalResult>(
      path,
      { version, message: "", github, dry_run: true },
      "POST",
      abort.signal,
    ).then(
      (answer) => setPreview({ ...answer, dry_run: true }),
      (e: unknown) => {
        if (!abort.signal.aborted)
          setPreviewError(e instanceof Error ? e.message : `The ${noun} could not be read.`);
      },
    );
    return () => abort.abort();
  }, [path, version, github, noun, attempt]);
  const nothing =
    preview !== null && preview.approved.length + (preview.approved_commits?.length ?? 0) === 0;
  const ready = preview !== null && !nothing && !busy;
  const approve = async () => {
    if (!ready) return;
    setBusy(true);
    setError("");
    try {
      const answer = await request<UnitApprovalResult>(path, {
        version,
        message: message.trim(),
        github,
      });
      // The daemon wrote each approved pull request's review record: a
      // window that read one reads it again.
      for (const { number } of answer.approved)
        void pendingReviewState({ repository, number }).load();
      setResult({ ...answer, dry_run: false });
    } catch (e) {
      setError(e instanceof Error ? e.message : `The ${noun} could not be approved.`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <dialog
      ref={dialog}
      className="review-dialog"
      aria-labelledby="unit-approve-title"
      onCancel={(cancel) => {
        if (busy) cancel.preventDefault();
        else close();
      }}
      onKeyDown={(key) => {
        if (key.key === "Enter" && (key.metaKey || key.ctrlKey) && !result) {
          key.preventDefault();
          void approve();
        }
      }}
    >
      <h2 id="unit-approve-title" className="text-lg font-semibold">
        Approve {noun}
      </h2>
      <p className="my-3 text-secondary">{unit.title}</p>
      {result ? (
        <ul className="unit-approval-result" aria-label="Approval">
          <ApprovalLines approval={result} noun={noun} named={named} commit={commit} />
        </ul>
      ) : (
        <>
          <p className="text-base text-secondary">
            {noun === "stack"
              ? "Approves each open pull request at the commit its latest review covered."
              : "Approves each open pull request at the commit this review covered."}
          </p>
          {preview ? (
            <>
              <PreviewNotes preview={preview} noun={noun} />
              <ul
                className="unit-approval-result unit-approval-preview"
                aria-label="Approval preview"
              >
                <ApprovalLines approval={preview} noun={noun} named={named} commit={commit} />
              </ul>
            </>
          ) : previewError ? (
            <Alert className="mt-3 flex items-center justify-between gap-2">
              <span>{previewError}</span>
              <Button variant="ghost" size="compact" onClick={() => setAttempt((n) => n + 1)}>
                Retry
              </Button>
            </Alert>
          ) : (
            <p className="mt-3 flex items-center gap-2 text-secondary">
              <NineDots tone="text" />
              Checking what would be approved…
            </p>
          )}
          <label className="review-field">
            Summary (optional)
            <textarea
              className="review-textarea"
              value={message}
              disabled={busy}
              onChange={(change) => setMessage(change.target.value)}
            />
          </label>
          <label className="unit-approval-github">
            <input
              type="checkbox"
              checked={github}
              disabled={busy}
              onChange={(change) => setGitHub(change.target.checked)}
            />
            <span>
              Also approve each pull request on GitHub
              <small>Otherwise the approvals stay in baum.</small>
            </span>
          </label>
          {error ? <Alert>{error}</Alert> : null}
        </>
      )}
      <div className="mt-4 flex items-center justify-end gap-2">
        {result ? (
          <Button size="compact" onClick={close}>
            Done
          </Button>
        ) : (
          <>
            <Button variant="ghost" size="compact" disabled={busy} onClick={close}>
              Cancel
              <kbd aria-hidden="true" className="key-hint">
                Esc
              </kbd>
            </Button>
            <Button size="compact" disabled={!ready} onClick={() => void approve()}>
              {busy ? (
                <>
                  <NineDots tone="text" />
                  Approving…
                </>
              ) : (
                <>
                  Approve
                  <kbd aria-hidden="true" className="key-hint">
                    {COMMAND}↵
                  </kbd>
                </>
              )}
            </Button>
          </>
        )}
      </div>
    </dialog>
  );
}
