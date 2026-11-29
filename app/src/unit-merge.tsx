import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { formatCount } from "@baum/viewer/components/format";
import { MergeIcon } from "@baum/viewer/components/icons";
import { Alert, Button, CloseButton } from "@baum/viewer/components/ui";
import { SECONDARY } from "./action-classes";
import { request, sameRepository, type Entry } from "./api";
import { PullRequestState } from "./inbox";
import {
  canMerge,
  defaultMergeMethod,
  mergeMethodLabel,
  mergeRefusal,
  readyToMerge,
  type MergeOptions,
} from "./merge";
import { useModal } from "./modal";
import { NineDots } from "./nine-dots";
import { useToast } from "./toast";
import type { ApprovalNoun } from "./unit-approval";
import type { Unit } from "./units";

type Member = Unit["pull_requests"][number];

/** The open pull request whose head branch is `entry`'s base: the one it is
 *  stacked on, which must merge first. A fork's branches are not the
 *  repository's, so a fork is never part of a stack. */
function stackedOn(entry: Entry, open: Entry[], base = entry.pull_request.base_ref) {
  return base && !entry.pull_request.fork
    ? open.find(
        (other) =>
          other !== entry &&
          !other.pull_request.fork &&
          other.pull_request.head_ref === base &&
          sameRepository(other.pull_request.repository, entry.pull_request.repository),
      )
    : undefined;
}

/** The order a unit's pull requests merge in: stack order (a pull request
 *  after the one it is stacked on), then the oldest first. */
export function mergeOrder(entries: Entry[]): Entry[] {
  const byAge = [...entries].sort(
    (a, b) =>
      (a.pull_request.created_at ?? "").localeCompare(b.pull_request.created_at ?? "") ||
      a.pull_request.number - b.pull_request.number,
  );
  const out: Entry[] = [];
  const left = [...byAge];
  while (left.length > 0) {
    // The oldest not stacked on one still to place; a cycle takes the oldest.
    const next = left.find((entry) => !stackedOn(entry, left)) ?? left[0]!;
    out.push(next);
    left.splice(left.indexOf(next), 1);
  }
  return out;
}

type Row = {
  member: Member;
  entry?: Entry;
  options?: MergeOptions;
  /** Why it cannot be picked, whatever else is picked. */
  why?: string;
  checking?: boolean;
  state?: "merging" | "merged" | "failed" | "stopped";
  error?: string;
};

/** Why a member cannot merge before GitHub is asked, or "". */
function staticRefusal(member: Member, entry: Entry | undefined) {
  if (member.state === "merged") return "Already merged.";
  if (member.state === "closed") return "Closed.";
  if (!entry || entry.historical) return "baum doesn't list this pull request. Merge it on GitHub.";
  if (entry.merge === "conflict") return "It has a merge conflict. Resolve it first.";
  if (entry.pull_request.draft || entry.merge === "draft") return "It is a draft.";
  if (entry.pull_request.viewer_can_push === false)
    return "You can't merge in this repository: its maintainers do.";
  if (!canMerge(entry)) return "GitHub hasn't said whether it can merge. Refresh and try again.";
  return "";
}

/** How long to wait for GitHub to move a stacked pull request onto its
 *  merged base's own base: tries, each after the pause. */
const RETARGET_TRIES = 5;
const RETARGET_PAUSE_MS = 1500;

/** A unit's Merge… button and its dialog. The dialog stays open while the
 *  unit's pull requests merge, even once none is left open. */
export function UnitMergeButton({
  unit,
  entries,
  changed,
  noun = "unit",
}: {
  unit: Unit;
  /** The listed pull requests of the unit's repository. */
  entries: Entry[];
  changed: () => Promise<void>;
  noun?: ApprovalNoun;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      {unit.pull_requests.some((p) => p.state === "open") ? (
        <button type="button" className={SECONDARY} onClick={() => setOpen(true)}>
          Merge…
        </button>
      ) : null}
      {open ? (
        <UnitMergeDialog
          unit={unit}
          entries={entries}
          changed={changed}
          noun={noun}
          close={() => setOpen(false)}
        />
      ) : null}
    </>
  );
}

/** Lists each of the unit's pull requests with its GitHub review and merge
 *  state; those that can merge can be picked, those GitHub reports ready are
 *  picked to start with. Nothing merges until the reviewer confirms. Picked
 *  ones merge from the top down, in `mergeOrder`, each with GitHub's default
 *  method for the reader and at the commit shown; the first refusal stops the
 *  rest. */
function UnitMergeDialog({
  unit,
  entries,
  changed,
  noun,
  close,
}: {
  unit: Unit;
  entries: Entry[];
  changed: () => Promise<void>;
  noun: ApprovalNoun;
  close: () => void;
}) {
  const dialog = useModal();
  const toast = useToast();
  // The rows are fixed for the dialog's life: merging changes the lists.
  const [rows, setRows] = useState<Row[]>(() => {
    const entryOf = (number: number) => {
      const same = entries.filter((e) => e.pull_request.number === number);
      return same.find((e) => !e.historical) ?? same[0];
    };
    const ordered = mergeOrder(
      unit.pull_requests.flatMap((m) => {
        const entry = entryOf(m.number);
        return entry && m.state === "open" ? [entry] : [];
      }),
    ).map((e) => e.pull_request.number);
    const rows: Row[] = unit.pull_requests.map((member) => {
      const entry = entryOf(member.number);
      const why = staticRefusal(member, entry);
      return { member, entry, why, checking: !why };
    });
    // In merge order, those that cannot merge after the rest.
    const rank = (row: Row) => {
      const at = ordered.indexOf(row.member.number);
      return (row.why ? ordered.length : 0) + (at < 0 ? ordered.length : at);
    };
    return rows.sort((a, b) => rank(a) - rank(b));
  });
  const [picked, setPicked] = useState<Set<number> | null>(null);
  const [running, setRunning] = useState(false);
  const [finished, setFinished] = useState(false);
  // Leaving the page or the dialog stops the merges not yet started; one
  // already sent to GitHub finishes there.
  const gone = useRef(false);
  useLayoutEffect(() => {
    gone.current = false;
    return () => {
      gone.current = true;
    };
  }, []);
  const closeButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (finished) closeButton.current?.focus();
  }, [finished]);
  const set = (number: number, patch: Partial<Row>) =>
    setRows((all) => all.map((row) => (row.member.number === number ? { ...row, ...patch } : row)));

  // The repository's open pull requests as the dialog opened, for the one
  // each is stacked on, in the unit or not.
  const [open] = useState(() =>
    entries.filter(
      (e) => !e.historical && (e.pull_request.state || "OPEN").toUpperCase() === "OPEN",
    ),
  );
  // The head branches of merged pull requests (the unit's, or any listed),
  // by branch: a pull request still based on one would merge into it, not
  // into the base, as when GitHub does not delete merged branches.
  const [landed] = useState(() => {
    const merged = new Set(
      unit.pull_requests.filter((p) => p.state === "merged").map((p) => p.number),
    );
    const heads = new Map<string, number>();
    for (const e of entries) {
      const pr = e.pull_request;
      if (
        pr.head_ref &&
        !pr.fork &&
        (merged.has(pr.number) || pr.state.toUpperCase() === "MERGED") &&
        !open.some((o) => o.pull_request.head_ref === pr.head_ref)
      )
        heads.set(pr.head_ref, pr.number);
    }
    return heads;
  });
  const refusal = (options: MergeOptions, entry: Entry) => {
    const under = options.base_ref ? landed.get(options.base_ref) : undefined;
    return (
      mergeRefusal(options, entry) ||
      (under != null
        ? `Its base is #${under}'s branch, which merged. Change its base on GitHub first.`
        : "")
    );
  };

  useEffect(() => {
    const abort = new AbortController();
    for (const row of rows) {
      if (!row.checking || !row.entry) continue;
      const entry = row.entry;
      const pr = entry.pull_request;
      request<MergeOptions>(
        `api/prs/merge-options?repository=${encodeURIComponent(pr.repository)}&pr=${pr.number}`,
        undefined,
        "GET",
        abort.signal,
      ).then(
        (options) => set(pr.number, { options, why: refusal(options, entry), checking: false }),
        (e) => {
          if (!abort.signal.aborted)
            set(pr.number, {
              checking: false,
              why: e instanceof Error ? e.message : "Local request failed.",
            });
        },
      );
    }
    return () => abort.abort();
    // The rows' pull requests are fixed for the dialog's life.
  }, []);

  const checking = rows.some((row) => row.checking);
  // Where each now merges into, as GitHub answered when the dialog opened.
  const under = (row: Row) => stackedOn(row.entry!, open, row.options?.base_ref || undefined);
  // Those GitHub reports ready start picked, once every answer is in; not a
  // stacked one, whose state GitHub reads again once the one under it merged.
  useEffect(() => {
    if (checking || picked) return;
    setPicked(
      new Set(
        rows
          .filter((row) => row.entry && !row.why && readyToMerge(row.entry) && !under(row))
          .map((row) => row.member.number),
      ),
    );
  }, [checking]);
  // A pull request stacked on another can be picked only with the one under
  // it: the rows run from the bottom of each stack up, so one pass settles it.
  const blocked = new Map<number, string>();
  const chosen = new Set<number>();
  for (const row of rows) {
    if (!row.entry || row.why || row.checking) continue;
    const n = under(row)?.pull_request.number;
    if (n != null && !chosen.has(n)) {
      blocked.set(
        row.member.number,
        rows.some((r) => r.member.number === n && !r.why)
          ? `Stacked on #${n}, which must merge first: pick it too.`
          : `Stacked on #${n}, which must merge first.`,
      );
      continue;
    }
    if (picked?.has(row.member.number)) chosen.add(row.member.number);
  }
  const queue = rows.filter((row) => chosen.has(row.member.number));

  /** Waits for GitHub to move `entry` off the branch of `lower`, which just
   *  merged: merging it before would land it in that branch, not the base. */
  const retargeted = async (entry: Entry, lower: Entry) => {
    const pr = entry.pull_request;
    for (let attempt = 0; attempt < RETARGET_TRIES; attempt++) {
      if (attempt > 0) await new Promise((resolve) => setTimeout(resolve, RETARGET_PAUSE_MS));
      const options = await request<MergeOptions>(
        `api/prs/merge-options?repository=${encodeURIComponent(pr.repository)}&pr=${pr.number}`,
        undefined,
        "GET",
      );
      if (options.base_ref && options.base_ref !== lower.pull_request.head_ref) return;
    }
    throw new Error(
      `It still merges into ${lower.pull_request.head_ref}, #${lower.pull_request.number}'s branch. Change its base on GitHub, then merge it.`,
    );
  };

  const mergePicked = async () => {
    setRunning(true);
    const merged: Entry[] = [];
    let failed: Row | undefined;
    for (const [index, row] of queue.entries()) {
      if (gone.current) break;
      const entry = row.entry!;
      const pr = entry.pull_request;
      set(pr.number, { state: "merging" });
      try {
        // The base GitHub answered when the dialog read its options, as the
        // picking rules use, else the listed one.
        const base = row.options?.base_ref || pr.base_ref;
        const lower = base ? merged.find((m) => m.pull_request.head_ref === base) : undefined;
        if (lower) {
          await retargeted(entry, lower);
          if (gone.current) break;
        }
        await request("api/prs/merge", {
          repository: pr.repository,
          pr: pr.number,
          method: defaultMergeMethod(row.options!),
          head_sha: pr.head_sha,
        });
        merged.push(entry);
        set(pr.number, { state: "merged" });
      } catch (e) {
        failed = row;
        set(pr.number, {
          state: "failed",
          error: e instanceof Error ? e.message : "Local request failed.",
        });
        for (const rest of queue.slice(index + 1)) set(rest.member.number, { state: "stopped" });
        break;
      }
    }
    setRunning(false);
    setFinished(true);
    // The dialog lists each; a toast only for a dialog left while merging,
    // where it would otherwise cover the dialog on a narrow window.
    if (gone.current)
      toast({
        title: merged.length
          ? `Merged ${formatCount(merged.length)} pull request${merged.length === 1 ? "" : "s"} on GitHub`
          : "Nothing was merged",
        detail: failed
          ? `Merging stopped at #${failed.member.number}; the dialog says why.`
          : undefined,
        error: merged.length === 0 && Boolean(failed),
      });
    await changed();
  };

  const stopped = rows.find((row) => row.state === "failed");
  return (
    <dialog
      ref={dialog}
      onCancel={(event) => {
        if (running) event.preventDefault();
        else close();
      }}
      onClose={close}
      aria-labelledby="unit-merge-title"
    >
      <div className="flex items-start justify-between gap-3">
        <h2 id="unit-merge-title" className="text-lg font-semibold">
          Merge {noun}
        </h2>
        {finished ? <CloseButton ref={closeButton} onClick={close} /> : null}
      </div>
      <p className="my-3 text-secondary">{unit.title}</p>
      <p className="mb-3 text-base text-secondary">
        Pick the pull requests to merge. They merge from the top down, each with GitHub's default
        method for you and only at the commit shown here. Merging stops at the first that fails.
      </p>
      <ul className="upnext-merges" aria-label="Pull requests" aria-live="polite">
        {rows.map((row) => {
          const { member, entry } = row;
          const reason = row.why || blocked.get(member.number);
          const pickable = !reason && !row.checking;
          return (
            <li key={member.number} data-unit-merge={member.number}>
              <label className="unit-merge-pick">
                <input
                  type="checkbox"
                  checked={chosen.has(member.number)}
                  disabled={!pickable || running || finished}
                  onChange={(change) =>
                    setPicked((all) => {
                      const next = new Set(all);
                      if (change.target.checked) next.add(member.number);
                      else next.delete(member.number);
                      return next;
                    })
                  }
                />
                <span className="min-w-0">
                  <span className="block truncate font-medium">
                    #{member.number} {member.title}
                  </span>
                  {entry && member.state === "open" ? (
                    <span className="flex flex-wrap items-center gap-x-3 text-xs text-tertiary">
                      <PullRequestState entry={entry} separate />
                      {row.options && !row.why ? (
                        <span>{mergeMethodLabel(defaultMergeMethod(row.options))}</span>
                      ) : null}
                    </span>
                  ) : null}
                  {reason && !row.state ? (
                    <span className="block text-xs text-secondary">{reason}</span>
                  ) : null}
                  {row.error ? (
                    <span className="block text-xs text-status-critical">{row.error}</span>
                  ) : null}
                </span>
              </label>
              <span className="upnext-merge-state">
                {row.checking || row.state === "merging" ? (
                  <NineDots size={14} />
                ) : row.state === "merged" || member.state === "merged" ? (
                  <span className="local-merged">
                    <MergeIcon size={13} className="flex-none" />
                    Merged
                  </span>
                ) : row.state === "failed" ? (
                  <span className="text-status-critical">Not merged</span>
                ) : row.state === "stopped" ? (
                  <span className="text-tertiary">Not tried</span>
                ) : null}
              </span>
            </li>
          );
        })}
      </ul>
      {stopped ? (
        <Alert>
          Merging stopped at #{stopped.member.number}
          {rows.some((row) => row.state === "stopped")
            ? "; the pull requests after it were not tried."
            : "."}
        </Alert>
      ) : null}
      {finished ? null : (
        <div className="mt-4 flex justify-end gap-2">
          <Button variant="ghost" size="compact" disabled={running} onClick={close}>
            Cancel
          </Button>
          <Button
            size="compact"
            disabled={checking || running || queue.length === 0}
            onClick={() => void mergePicked()}
          >
            {running ? (
              <>
                <NineDots tone="text" />
                Merging…
              </>
            ) : (
              `Merge ${formatCount(queue.length)} ${queue.length === 1 ? "pull request" : "pull requests"}`
            )}
          </Button>
        </div>
      )}
    </dialog>
  );
}
