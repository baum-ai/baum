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
};

const SKIPPED: Record<string, string> = {
  changed: "changed since this review",
  not_reviewed: "not in this review",
  changes_requested: "you requested changes",
  own: "your own pull request",
  approved: "already approved at this commit",
  merged: "merged",
  closed: "closed",
  left: "no longer in the unit",
};

/** Approves a unit's pull requests from its page, as a stack is approved:
 *  each open one at the commit the unit's latest review covered. The
 *  approvals stay in baum unless the reader also posts them to GitHub. */
export function UnitApproveButton({
  id,
  repository,
  version,
  unit,
}: {
  id: string;
  repository: string;
  /** The review version on screen, which must be the unit's latest. */
  version: number;
  unit: Unit;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className={SECONDARY} onClick={() => setOpen(true)}>
        Approve unit…
      </button>
      {open ? (
        <UnitApprovalDialog
          id={id}
          repository={repository}
          version={version}
          unit={unit}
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
  close,
}: {
  id: string;
  repository: string;
  version: number;
  unit: Unit;
  close: () => void;
}) {
  const dialog = useModal();
  const [message, setMessage] = useState("");
  const [github, setGitHub] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<UnitApprovalResult | null>(null);
  const titles = new Map(unit.pull_requests.map((p) => [p.number, p.title]));
  const named = (number: number) =>
    `#${number}${titles.get(number) ? ` ${titles.get(number)}` : ""}`;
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
      setError(e instanceof Error ? e.message : "The unit could not be approved.");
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
        Approve unit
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
          {result.approved.length + result.skipped.length === 0 ? (
            <li className="text-secondary">The unit has no pull request to approve.</li>
          ) : null}
        </ul>
      ) : (
        <>
          <p className="text-base text-secondary">
            Approves each open pull request at the commit this review covered. Pull requests that
            changed since, or where you requested changes, are skipped and named.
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
