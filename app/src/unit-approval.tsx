import { useState } from "react";
import { Alert, Button } from "@baum/viewer/components/ui";
import { CircleCheckIcon, ExternalLinkIcon } from "@baum/viewer/components/icons";
import { SECONDARY } from "./action-classes";
import { request } from "./api";
import { useModal } from "./modal";
import { NineDots } from "./nine-dots";
import { pendingReviewState } from "./pending-review-model";
import { COMMAND } from "./shortcuts";
import type { Unit } from "./units";

/** What approving a unit did (`POST api/groups/<id>/approve`): each pull
 *  request approved, with its review on GitHub or why posting it failed,
 *  and each one skipped, with why. */
export type UnitApprovalResult = {
  version: number;
  approved: { number: number; head_sha: string; url?: string; error?: string }[];
  skipped: { number: number; reason: string }[];
  /** Commits without a pull request, approved in baum only; absent from an
   *  older daemon. */
  approved_commits?: string[];
  skipped_commits?: { sha: string; reason: string }[];
};

/** What is approved: a review unit, a person's group or a stack, which are
 *  all units and are approved alike. */
export type ApprovalNoun = "unit" | "group" | "stack";

const skippedReason = (noun: ApprovalNoun): Record<string, string> => ({
  changed: noun === "stack" ? "changed since its review" : "changed since this review",
  not_reviewed: noun === "stack" ? "not reviewed yet" : "not in this review",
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

/** Approves a unit's pull requests from its page: each open one at the
 *  commit the unit's latest review covered, or a stack's at the commit its
 *  own latest review covered. The approvals stay in baum unless the reader
 *  also posts them to GitHub. */
export function UnitApproveButton({
  id,
  repository,
  version,
  unit,
  noun = "unit",
}: {
  id: string;
  repository: string;
  /** The review version on screen, which must be the unit's latest; a
   *  stack's is 0, its members' own reviews. */
  version: number;
  unit: Unit;
  noun?: ApprovalNoun;
}) {
  const [open, setOpen] = useState(false);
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
  const SKIPPED = skippedReason(noun);
  const dialog = useModal();
  const [message, setMessage] = useState("");
  const [github, setGitHub] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<UnitApprovalResult | null>(null);
  const titles = new Map(unit.pull_requests.map((p) => [p.number, p.title]));
  const named = (number: number) =>
    `#${number}${titles.get(number) ? ` ${titles.get(number)}` : ""}`;
  const subjects = new Map((unit.commits ?? []).map((c) => [c.sha, c.title]));
  const commit = (sha: string) =>
    `${sha.slice(0, 7)}${subjects.get(sha) ? ` ${subjects.get(sha)}` : ""}`;
  const commits = unit.commits?.length ?? 0;
  const approve = async () => {
    setBusy(true);
    setError("");
    try {
      const answer = await request<UnitApprovalResult>(
        `api/groups/${encodeURIComponent(id)}/approve`,
        {
          version,
          message: message.trim(),
          github,
        },
      );
      // The daemon wrote each approved pull request's review record: a
      // window that read one reads it again.
      for (const { number } of answer.approved)
        void pendingReviewState({ repository, number }).load();
      setResult(answer);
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
        if (key.key === "Enter" && (key.metaKey || key.ctrlKey) && !busy && !result) {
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
          {result.approved.map((a) => (
            <li key={a.number} data-approved="">
              <CircleCheckIcon size={14} className="flex-none text-status-positive" />
              <span className="min-w-0 flex-1">
                Approved {named(a.number)}
                {a.error ? (
                  <span className="block text-status-critical">Not on GitHub: {a.error}</span>
                ) : null}
              </span>
              {a.url ? (
                <a href={a.url} target="_blank" rel="noreferrer" className="review-standing-link">
                  Open on GitHub
                  <ExternalLinkIcon size={12} />
                </a>
              ) : null}
            </li>
          ))}
          {result.skipped.map((s) => (
            <li key={s.number} data-skipped={s.reason}>
              <span aria-hidden="true" className="unit-approval-spacer" />
              <span className="min-w-0 flex-1 text-secondary">
                Skipped {named(s.number)}: {SKIPPED[s.reason] ?? s.reason.replaceAll("_", " ")}
              </span>
            </li>
          ))}
          {(result.approved_commits ?? []).map((sha) => (
            <li key={sha} data-approved="">
              <CircleCheckIcon size={14} className="flex-none text-status-positive" />
              <span className="min-w-0 flex-1">
                Approved {commit(sha)}
                <span className="block text-secondary">No pull request: approved in baum only</span>
              </span>
            </li>
          ))}
          {(result.skipped_commits ?? []).map((s) => (
            <li key={s.sha} data-skipped={s.reason}>
              <span aria-hidden="true" className="unit-approval-spacer" />
              <span className="min-w-0 flex-1 text-secondary">
                Skipped {commit(s.sha)}: {SKIPPED_COMMIT[s.reason] ?? s.reason.replaceAll("_", " ")}
              </span>
            </li>
          ))}
          {result.approved.length +
            result.skipped.length +
            (result.approved_commits?.length ?? 0) +
            (result.skipped_commits?.length ?? 0) ===
          0 ? (
            <li className="text-secondary">The {noun} has no pull request to approve.</li>
          ) : null}
        </ul>
      ) : (
        <>
          <p className="text-base text-secondary">
            {noun === "stack"
              ? "Approves each open pull request at the commit its latest review covered."
              : "Approves each open pull request at the commit this review covered."}{" "}
            Pull requests that changed since, or where you requested changes, are skipped and named.
            {commits > 0
              ? ` Its ${commits === 1 ? "commit" : `${commits} commits`} without a pull request ${
                  commits === 1 ? "is" : "are"
                } approved in baum only.`
              : ""}
          </p>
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
            <Button size="compact" disabled={busy} onClick={() => void approve()}>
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
