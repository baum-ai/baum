import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { formatCount } from "@baum/viewer/components/format";
import { MergeIcon } from "@baum/viewer/components/icons";
import { Alert, Button, CloseButton } from "@baum/viewer/components/ui";
import { SECONDARY } from "./action-classes";
import { request, sameRepository, type Entry } from "./api";
import { PullRequestState } from "./inbox";
import {
  defaultMergeMethod,
  mergeMethodLabel,
  mergeRefusal,
  readyToMerge,
  sendMerge,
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
 *  after the one it is stacked on), then the oldest first. `baseOf` names
 *  the branch each merges into: GitHub's answer once it is in, else the
 *  listed one. */
export function mergeOrder(
  entries: Entry[],
  baseOf: (entry: Entry) => string | undefined = (entry) => entry.pull_request.base_ref,
): Entry[] {
  const byAge = [...entries].sort(
    (a, b) =>
      (a.pull_request.created_at ?? "").localeCompare(b.pull_request.created_at ?? "") ||
      a.pull_request.number - b.pull_request.number,
  );
  const out: Entry[] = [];
  const left = [...byAge];
  while (left.length > 0) {
    // The oldest not stacked on one still to place; a cycle takes the oldest.
    const next = left.find((entry) => !stackedOn(entry, left, baseOf(entry))) ?? left[0]!;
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
  /** Reading GitHub's answer failed or left it unsure: it can be read again. */
  retry?: boolean;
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
  if (entry.pull_request.state.toUpperCase() !== "OPEN") return "It is no longer open.";
  // Whether one the list has no merge state for can merge is GitHub's
  // answer to the dialog's read.
  return "";
}

/** The rows in merge order, by the base GitHub answered for each once it is
 *  in, those that cannot merge after the rest. */
function arrange(rows: Row[]): Row[] {
  const baseOf = (entry: Entry) =>
    rows.find((row) => row.entry === entry)?.options?.base_ref || entry.pull_request.base_ref;
  const ordered = mergeOrder(
    rows.flatMap((row) => (row.entry && row.member.state === "open" ? [row.entry] : [])),
    baseOf,
  ).map((e) => e.pull_request.number);
  const rank = (row: Row) => {
    const at = ordered.indexOf(row.member.number);
    return (row.why ? ordered.length : 0) + (at < 0 ? ordered.length : at);
  };
  return [...rows].sort((a, b) => rank(a) - rank(b));
}

/** The pull requests, as "#3, #4". */
const numbered = (rows: Row[]) => rows.map((row) => `#${row.member.number}`).join(", ");

/** How long to wait for GitHub to move a stacked pull request onto its
 *  merged base's own base: tries, each after the pause. */
const RETARGET_TRIES = 5;
const RETARGET_PAUSE_MS = 1500;

/** The units whose merges are running, by ID, whether or not their dialog
 *  is still open: a page left and opened again shows Merging… until they end. */
const merging = new Set<string>();
const watchers = new Set<() => void>();
function setMerging(id: string, on: boolean) {
  if (on) merging.add(id);
  else merging.delete(id);
  for (const watcher of watchers) watcher();
}
function watchMerging(watcher: () => void) {
  watchers.add(watcher);
  return () => {
    watchers.delete(watcher);
  };
}

/** A unit's Merge… button, while it has an open pull request, and its
 *  dialog. The dialog stays open while the unit's pull requests merge, even
 *  once none is left open, so its host keeps this mounted whatever the unit's
 *  state. */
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
  const busy = useSyncExternalStore(watchMerging, () => merging.has(unit.id));
  return (
    <>
      {busy && !open ? (
        <button type="button" className={SECONDARY} disabled>
          Merging…
        </button>
      ) : unit.pull_requests.some((p) => p.state === "open") ? (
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
 *  picked to start with, a stacked one when the one under it is. Nothing
 *  merges until the reviewer confirms. Picked ones merge from the top down,
 *  in `mergeOrder`, each with GitHub's default method for the reader and at
 *  the head baum listed; the first refusal stops the rest. Leaving the dialog
 *  does not stop them: a toast then says how it went. */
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
    return arrange(
      unit.pull_requests.map((member) => {
        const entry = entryOf(member.number);
        const why = staticRefusal(member, entry);
        return { member, entry, why, checking: !why };
      }),
    );
  });
  const [picked, setPicked] = useState<Set<number> | null>(null);
  const [running, setRunning] = useState(false);
  const [finished, setFinished] = useState(false);
  // Whether the dialog was left, as by leaving the page: the merges go on,
  // and a toast says how they went.
  const gone = useRef(false);
  // Whether the reader closed it: the outcome was then seen, with no toast.
  const seen = useRef(false);
  const dismiss = () => {
    seen.current = true;
    close();
  };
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
  const refusal = (options: MergeOptions, entry: Entry): Pick<Row, "why" | "retry"> => {
    const under = options.base_ref ? landed.get(options.base_ref) : undefined;
    const why =
      mergeRefusal(options, entry) ||
      (under != null
        ? `Its base is #${under}'s branch, which merged. Change its base on GitHub first.`
        : "");
    if (why || entry.merge !== "") return { why };
    // The list had no merge state for it: GitHub's answer says.
    if (options.mergeable === "CONFLICTING")
      return { why: "It has a merge conflict. Resolve it first." };
    if (options.mergeable !== "MERGEABLE")
      return { why: "GitHub is still working out whether it can merge.", retry: true };
    return { why: "" };
  };

  // Reads GitHub's answer for one pull request; Retry reads it again.
  const reads = useRef<AbortController | null>(null);
  const read = (entry: Entry) => {
    const pr = entry.pull_request;
    const signal = reads.current?.signal;
    set(pr.number, { checking: true, why: "", retry: false });
    request<MergeOptions>(
      `api/prs/merge-options?repository=${encodeURIComponent(pr.repository)}&pr=${pr.number}`,
      undefined,
      "GET",
      signal,
    ).then(
      (options) => set(pr.number, { options, checking: false, ...refusal(options, entry) }),
      (e) => {
        if (!signal?.aborted)
          set(pr.number, {
            checking: false,
            retry: true,
            why: e instanceof Error ? e.message : "Local request failed.",
          });
      },
    );
  };
  useEffect(() => {
    const abort = new AbortController();
    reads.current = abort;
    for (const row of rows) if (row.checking && row.entry) read(row.entry);
    return () => abort.abort();
    // The rows' pull requests are fixed for the dialog's life.
  }, []);

  const checking = rows.some((row) => row.checking);
  // Where each now merges into, as GitHub answered when the dialog opened.
  const under = (row: Row) => stackedOn(row.entry!, open, row.options?.base_ref || undefined);
  // The rows whose first pick is made: the reader's picks stand over it.
  const considered = useRef(new Set<number>());
  // Once every answer is in, the rows follow the bases GitHub answered, and
  // those GitHub reports ready start picked, the first time each can be
  // picked (one a Retry answered too): a stacked one when the one under it
  // is, to merge once GitHub has moved it off that one's branch.
  useEffect(() => {
    if (checking || running || finished) return;
    const sorted = arrange(rows);
    setRows(sorted);
    const start = new Set(picked ?? []);
    for (const row of sorted) {
      if (!row.entry || row.why || considered.current.has(row.member.number)) continue;
      considered.current.add(row.member.number);
      if (!readyToMerge(row.entry)) continue;
      const n = under(row)?.pull_request.number;
      if (n == null || start.has(n)) start.add(row.member.number);
    }
    setPicked(start);
  }, [checking]);
  // A pull request stacked on another can be picked only with the one under
  // it: the rows run from the bottom of each stack up, so one pass settles it.
  const blocked = new Map<number, string>();
  const after = new Map<number, Row>();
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
    if (picked?.has(row.member.number)) {
      chosen.add(row.member.number);
      const lower = n != null ? rows.find((r) => r.member.number === n) : undefined;
      if (lower) after.set(row.member.number, lower);
    }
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

  // The merges go on when the dialog is left (it has no way to stop them
  // but leaving): its rows then update nothing, and the outcome is kept here.
  const mergePicked = async () => {
    setRunning(true);
    setMerging(unit.id, true);
    const merged: Entry[] = [];
    let failed: { row: Row; error: string } | undefined;
    let untried: Row[] = [];
    for (const [index, row] of queue.entries()) {
      const entry = row.entry!;
      const pr = entry.pull_request;
      set(pr.number, { state: "merging" });
      try {
        // The base GitHub answered when the dialog read its options, as the
        // picking rules use, else the listed one.
        const base = row.options?.base_ref || pr.base_ref;
        const lower = base ? merged.find((m) => m.pull_request.head_ref === base) : undefined;
        if (lower) await retargeted(entry, lower);
        await sendMerge(entry, defaultMergeMethod(row.options!));
        merged.push(entry);
        set(pr.number, { state: "merged" });
      } catch (e) {
        const error = e instanceof Error ? e.message : "Local request failed.";
        failed = { row, error };
        set(pr.number, { state: "failed", error });
        untried = queue.slice(index + 1);
        for (const rest of untried) set(rest.member.number, { state: "stopped" });
        break;
      }
    }
    setRunning(false);
    setFinished(true);
    setMerging(unit.id, false);
    // The dialog lists each; a toast only for a dialog that is gone, where it
    // would otherwise cover the dialog on a narrow window. Re-reading the
    // unit can take the dialog with it, so that is asked again after.
    const report = () =>
      toast({
        title: !merged.length
          ? "Nothing was merged"
          : failed
            ? `Merged ${formatCount(merged.length)} of ${formatCount(queue.length)} pull requests on GitHub`
            : `Merged ${formatCount(merged.length)} pull request${merged.length === 1 ? "" : "s"} on GitHub`,
        detail: failed
          ? // The numbers first: a long reason is cut short.
            `#${failed.row.member.number} was not merged${
              untried.length
                ? `, so ${numbered(untried)} ${untried.length === 1 ? "was" : "were"} not tried`
                : ""
            }: ${failed.error}`
          : undefined,
        error: Boolean(failed),
        sticky: Boolean(failed),
      });
    // Only for a dialog that went on its own, not one the reader closed.
    const unseen = () => gone.current && !seen.current;
    const left = unseen();
    if (left) report();
    await changed();
    if (!left && unseen()) report();
  };

  const stopped = rows.find((row) => row.state === "failed");
  const mergedNow = rows.filter((row) => row.state === "merged").length;
  const tried = rows.filter((row) => row.state).length;
  return (
    <dialog
      ref={dialog}
      onCancel={(event) => {
        if (running) event.preventDefault();
        else dismiss();
      }}
      onClose={close}
      aria-labelledby="unit-merge-title"
    >
      <div className="flex items-start justify-between gap-3">
        <h2 id="unit-merge-title" className="text-lg font-semibold">
          Merge {noun}
        </h2>
        {finished ? <CloseButton ref={closeButton} onClick={dismiss} /> : null}
      </div>
      <p className="my-3 text-secondary">{unit.title}</p>
      <p className="mb-3 text-base text-secondary">
        Pick the pull requests to merge. They merge from the top down, each with GitHub's default
        method for you, and only if nothing was pushed to it since baum last refreshed. Merging
        stops at the first that fails.
      </p>
      <ul className="upnext-merges" aria-label="Pull requests" aria-live="polite">
        {rows.map((row) => {
          const { member, entry } = row;
          const reason = row.why || blocked.get(member.number);
          const pickable = !reason && !row.checking;
          const lower = after.get(member.number);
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
                  <span className="block truncate font-medium" title={member.title}>
                    #{member.number} {member.title}
                  </span>
                  {entry && member.state === "open" ? (
                    <span className="flex flex-wrap items-center gap-x-3 text-xs text-tertiary">
                      <PullRequestState entry={entry} separate />
                      {row.options && pickable ? (
                        <span>{mergeMethodLabel(defaultMergeMethod(row.options))}</span>
                      ) : null}
                    </span>
                  ) : null}
                  {reason && !row.state ? (
                    <span className="block text-xs text-secondary">{reason}</span>
                  ) : lower && !row.state ? (
                    <span className="block text-xs text-secondary">
                      Merges after #{lower.member.number}, once GitHub moves it off #
                      {lower.member.number}'s branch.
                    </span>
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
                ) : row.retry && row.entry && !running && !finished ? (
                  <Button variant="ghost" size="compact" onClick={() => read(row.entry!)}>
                    Retry
                  </Button>
                ) : null}
              </span>
            </li>
          );
        })}
      </ul>
      {stopped ? (
        <Alert>
          {mergedNow
            ? `Merged ${formatCount(mergedNow)} of ${formatCount(tried)}.`
            : "Nothing merged."}{" "}
          Merging stopped at #{stopped.member.number}
          {rows.some((row) => row.state === "stopped")
            ? "; the pull requests after it were not tried."
            : "."}
        </Alert>
      ) : null}
      {finished ? null : (
        <div className="mt-4 flex justify-end gap-2">
          <Button variant="ghost" size="compact" disabled={running} onClick={dismiss}>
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
