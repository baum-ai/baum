import { useEffect, useRef, useState } from "react";
import { DialogActions, DialogDetail, DialogTitle } from "@baum/viewer/components/dialog-shell";
import { Field } from "@baum/viewer/components/field";
import { formatRelative } from "@baum/viewer/components/format";
import { dialogClassName, fieldClassName } from "@baum/viewer/components/primitive-classes";
import { Alert, Button } from "@baum/viewer/components/ui";
import type { FeatureSummary } from "@baum/viewer/decision-log";
import { request } from "./api";
import type { MenuItem } from "./context-menu";
import { type Area, type AreaChange, AREA_SET_STAYS, AreaField } from "./feature-areas";
import { featureName } from "./feature-links";
import { useModal } from "./modal";

/** People's responses to the change log's entries (`POST
 *  api/timeline/areas/changes/{id}/respond`, see the decision log README's
 *  "Responses"): Keep pins what a change did, Move puts its pull request or
 *  paths elsewhere, Undo reverts it, and Wrong records that it was wrong,
 *  then puts it elsewhere or lets the model place the pull request again.
 *  Responding is optional: every change applies on its own. */

export type ResponseAction = "keep" | "move" | "undo" | "wrong";

/** The placements of a pull request in a feature. */
const PULL_KINDS = new Set(["feature_started", "pull_placed", "pull_moved"]);
/** The area changes that take more than Keep. */
const AREA_KINDS = new Set(["create", "paths", "split"]);
/** A person's response, listed under the entry it answers. */
const RESPONSE_KINDS = new Set(["kept", "moved", "undone", "wrong"]);

/** Whether an entry takes more than Keep: the model made it, or it is an
 *  area made from a history build, which no person made either. */
const answerable = (change: AreaChange) =>
  change.actor === "model" || (change.actor === "code" && change.kind === "create");

/** The responses an entry takes, as the server allows them: a person's or
 *  the code's change takes Keep only, but an area the code made from a
 *  history build is answered as one the model made, the code's move of a
 *  feature to another area also takes Move, and a person's setting of a
 *  feature's area Undo; the model's placement of a pull request and its new
 *  or added area paths take all four; a merge takes no Move; a split of
 *  features only Keep and Undo; a split of an area no Wrong. Once a response
 *  undid what the change did, nothing is left to answer; once one moved it
 *  (Move, or Wrong's Put it in… or retry), only Move is, for a pull request,
 *  paths or a feature's area, to correct where they went; once it was kept,
 *  Keep is not offered again, nor Undo of an area it created, which Keep
 *  pins. */
export function allowedResponses(change: AreaChange): ResponseAction[] {
  if (change.responds_to || RESPONSE_KINDS.has(change.kind)) return [];
  const responses = change.responses ?? [];
  if (responses.some((each) => each.kind === "undone")) return [];
  if (responses.some((each) => each.kind !== "kept"))
    return change.kind === "feature_moved" ||
      (answerable(change) &&
        (PULL_KINDS.has(change.kind) || change.kind === "paths" || change.kind === "split"))
      ? ["move"]
      : [];
  let all: ResponseAction[] = ["keep"];
  if (change.kind === "feature_moved") all = ["keep", "move"];
  else if (change.kind === "feature_area_set") all = ["keep", "undo"];
  else if (answerable(change)) {
    if (PULL_KINDS.has(change.kind)) all = ["keep", "move", "undo", "wrong"];
    else if (change.kind === "feature_merged") all = ["keep", "undo", "wrong"];
    else if (change.kind === "feature_split") all = ["keep", "undo"];
    else if (change.kind === "split") all = ["keep", "move", "undo"];
    else if (AREA_KINDS.has(change.kind)) all = ["keep", "move", "undo", "wrong"];
  }
  if (responses.length === 0) return all;
  return all.filter((each) => each !== "keep" && !(each === "undo" && change.kind === "create"));
}

/** What Move and Wrong's Put it in… pick for an entry: a feature for a pull
 *  request's placement, an area for an area's change or a feature the code
 *  moved, nothing for a merge, whose Wrong only separates the features again. */
export function responseTarget(change: AreaChange): "feature" | "area" | null {
  if (PULL_KINDS.has(change.kind)) return "feature";
  if (AREA_KINDS.has(change.kind) || change.kind === "feature_moved") return "area";
  return null;
}

/** The feature an entry opens: the one a pull request was placed in, the
 *  feature split, renamed or described, the survivor of a merge, or the
 *  feature that moved area. An area's own change opens none, though an area
 *  made from a history build names the feature it was read from. */
export function changeFeature(change: AreaChange): string | null {
  if (AREA_KINDS.has(change.kind)) return null;
  const detail = change.detail ?? {};
  const id = change.kind === "feature_merged" ? detail.survivor : detail.feature;
  return typeof id === "string" && id ? id : null;
}

/** The features the picker leaves out: the one the pull request is in.
 *  Until a response moved it, that is where the change put it; after a
 *  correction it is where the last one put it, and the model's original
 *  feature is a choice again. */
export function pickerExclude(change: AreaChange): string[] {
  const moved = (change.responses ?? []).filter(
    (each) => each.kind === "moved" || each.kind === "wrong",
  );
  const last = moved.at(-1);
  const current = last ? [last.detail?.to] : [change.detail?.to, change.detail?.feature];
  return current.filter((each): each is string => typeof each === "string" && each !== "");
}

/** The areas a Move offers: for an area's change every other one; for a
 *  feature the code moved all of them, the one it left first picked. */
export function areaTargets(change: AreaChange, areas: Area[]): { areas: Area[]; first: string } {
  if (change.kind !== "feature_moved") {
    const others = areas.filter((each) => each.id !== change.area_id);
    return { areas: others, first: others[0]?.id ?? "" };
  }
  const from = areas.find((each) => each.id === change.detail?.from);
  return { areas, first: (from ?? areas[0])?.id ?? "" };
}

/** Why a placement is unsure, as its checks said when it was made; "" for
 *  a sure one, and once a person answered it. */
export function unsureReason(change: AreaChange): string {
  const reason = change.detail?.unsure_reason;
  return change.unsure && !change.responses?.length && typeof reason === "string" ? reason : "";
}

/** The feature the checks favoured over the one a pull request was put in,
 *  which the picker opens on while there is one by that id; "" for none, or
 *  when the pull request is in it now. */
export function favouredFeature(change: AreaChange): string {
  const id = change.detail?.favoured;
  return typeof id === "string" && !pickerExclude(change).includes(id) ? id : "";
}

/** A response under its entry: "Kept #12 in Search by paul · 2h ago". */
export function responseLine(response: AreaChange): string {
  const what =
    response.reason ||
    { kept: "Kept", moved: "Moved", undone: "Undone", wrong: "Marked wrong" }[response.kind] ||
    response.kind;
  return `${what} by ${response.login || "a person"} · ${formatRelative(response.at)}`;
}

/** The body a response sends. */
export type ResponseBody = {
  action: ResponseAction;
  target?: string;
  retry?: boolean;
  note?: string;
};

/** The entry's subject, as its dialog names it. */
function subject(change: AreaChange): string {
  const detail = change.detail ?? {};
  if (typeof detail.pull_request === "number")
    return `#${detail.pull_request}${typeof detail.pull_title === "string" && detail.pull_title ? ` ${detail.pull_title}` : ""}`;
  return change.reason;
}

/** Responses to the log's entries: each entry's menu items (`items`), the
 *  Move… or Wrong… dialog while one is open, and the server's refusal of
 *  Keep or Undo under its entry (`refusal`, until the next response or
 *  `dismiss`). `answered` takes the entry as it stands after a response,
 *  null when it has to be read again, and its id. */
export function useChangeResponses({
  repository,
  areas,
  answered,
}: {
  repository: string;
  /** The active areas, to put an area change's paths in. */
  areas: Area[];
  answered: (change: AreaChange | null, id: string) => void;
}) {
  const [open, setOpen] = useState<{ change: AreaChange; action: "move" | "wrong" } | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [refusal, setRefusal] = useState<{ id: string; message: string } | null>(null);

  const send = async (change: AreaChange, body: ResponseBody) => {
    setPending(true);
    setError("");
    setRefusal(null);
    try {
      const answer = await request<{ change: AreaChange | null }>(
        `api/timeline/areas/changes/${encodeURIComponent(change.id)}/respond`,
        body,
        "POST",
      );
      setOpen(null);
      answered(answer?.change ?? null, change.id);
    } catch (e) {
      const message = e instanceof Error ? e.message : "The response failed.";
      if (body.action === "move" || body.action === "wrong") setError(message);
      else setRefusal({ id: change.id, message });
      // The record's result changed since: the list is read again.
      if ((e as { status?: number }).status === 409) answered(null, change.id);
    } finally {
      setPending(false);
    }
  };

  const items = (change: AreaChange): MenuItem[] =>
    allowedResponses(change).map((action) => {
      if (action === "keep")
        return { label: "Keep", disabled: pending, onSelect: () => void send(change, { action }) };
      if (action === "undo")
        return { label: "Undo", disabled: pending, onSelect: () => void send(change, { action }) };
      return {
        label: action === "move" ? "Move…" : "Wrong…",
        disabled:
          pending ||
          (responseTarget(change) === "area" && areaTargets(change, areas).areas.length === 0),
        onSelect: () => {
          setError("");
          setRefusal(null);
          setOpen({ change, action });
        },
      };
    });

  const dialog = open ? (
    <ResponseDialog
      key={`${open.change.id}:${open.action}`}
      change={open.change}
      action={open.action}
      repository={repository}
      areas={areas}
      pending={pending}
      error={error}
      close={() => setOpen(null)}
      send={(body) => void send(open.change, body)}
    />
  ) : null;

  return { items, dialog, refusal, dismiss: () => setRefusal(null) };
}

/** Move… and Wrong…: where to put the pull request (a feature, a new one
 *  or none) or the paths (another area); Wrong also lets the model place a
 *  pull request again, and takes an optional note, which is kept with the
 *  rejection and never shown back. A merge's Wrong only separates the two
 *  features again. */
function ResponseDialog({
  change,
  action,
  repository,
  areas,
  pending,
  error,
  close,
  send,
}: {
  change: AreaChange;
  action: "move" | "wrong";
  repository: string;
  areas: Area[];
  pending: boolean;
  error: string;
  close: () => void;
  send: (body: ResponseBody) => void;
}) {
  const dialog = useModal();
  const target = responseTarget(change);
  const [retry, setRetry] = useState(false);
  const choices = areaTargets(change, areas);
  const [into, setInto] = useState(target === "area" ? choices.first : "");
  const [note, setNote] = useState("");
  const wrong = action === "wrong";
  const title = wrong ? "Mark as wrong" : "Move";
  const putting = target !== null && !retry;
  return (
    <dialog ref={dialog} onCancel={close} aria-label={title} className={dialogClassName()}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          send({
            action,
            ...(putting ? { target: into } : {}),
            ...(wrong && retry ? { retry: true } : {}),
            ...(wrong && note.trim() ? { note: note.trim() } : {}),
          });
        }}
      >
        <div>
          <DialogTitle>{title}</DialogTitle>
          <DialogDetail>
            {target === null
              ? "The two changes are separated again, as they were before the merge, and kept apart."
              : subject(change)}
          </DialogDetail>
        </div>
        {wrong && target === "feature" ? (
          <fieldset className="merge-methods" disabled={pending}>
            <legend className="sr-only">What happens next</legend>
            <label>
              <input
                type="radio"
                name="change-response-next"
                checked={!retry}
                onChange={() => setRetry(false)}
              />
              Put it in…
            </label>
            <label>
              <input
                type="radio"
                name="change-response-next"
                checked={retry}
                onChange={() => setRetry(true)}
              />
              Let the model retry
            </label>
          </fieldset>
        ) : null}
        {putting && target === "feature" ? (
          <FeaturePicker
            repository={repository}
            exclude={pickerExclude(change)}
            favoured={favouredFeature(change)}
            value={into}
            onChange={setInto}
          />
        ) : null}
        {putting && target === "area" ? (
          <AreaField areas={choices.areas} value={into} onChange={setInto} />
        ) : null}
        {change.kind === "feature_moved" ? (
          <p className="text-xs text-tertiary">{AREA_SET_STAYS}</p>
        ) : null}
        {target === "area" && change.kind === "create" ? (
          <p className="text-xs text-tertiary">
            The area leaves the map; its paths and the areas inside it move there.
          </p>
        ) : null}
        {wrong ? (
          <Field label="Note (optional)">
            <textarea
              className={fieldClassName()}
              rows={3}
              maxLength={2000}
              value={note}
              onChange={(event) => setNote(event.target.value)}
            />
          </Field>
        ) : null}
        {error ? <Alert>{error}</Alert> : null}
        <DialogActions>
          <Button variant="ghost" size="compact" disabled={pending} onClick={close}>
            Cancel
          </Button>
          <Button type="submit" size="compact" disabled={pending || (putting && !into)}>
            {wrong ? "Mark wrong" : "Move"}
          </Button>
        </DialogActions>
      </form>
    </dialog>
  );
}

/** The features of the repository by title, found by typing, after New
 *  feature and None. It opens on the one `favoured`, listed first so the pick
 *  is in sight, unless it was merged or removed since or another was picked
 *  first. */
function FeaturePicker({
  repository,
  exclude,
  favoured,
  value,
  onChange,
}: {
  repository: string;
  exclude: string[];
  favoured: string;
  value: string;
  onChange: (value: string) => void;
}) {
  const [features, setFeatures] = useState<FeatureSummary[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [query, setQuery] = useState("");
  // The server finds what is typed (`q`), a moment after the typing stops,
  // so a repository of more than 500 features is found whole.
  const wanted = query.trim();
  useEffect(() => {
    const abort = new AbortController();
    const params = new URLSearchParams({ repository, sort: "title", limit: "500" });
    if (wanted) params.set("q", wanted);
    const timer = setTimeout(
      () =>
        request<{ features?: FeatureSummary[] }>(
          `api/timeline/features?${params}`,
          undefined,
          "GET",
          abort.signal,
        ).then(
          (body) => {
            setFeatures(body.features ?? []);
            setFailed(false);
          },
          () => {
            if (!abort.signal.aborted) setFailed(true);
          },
        ),
      wanted ? 250 : 0,
    );
    return () => {
      clearTimeout(timer);
      abort.abort();
    };
  }, [repository, wanted]);
  // Read by its id, as the first 500 may not hold it: one a rebuild carried
  // over answers with the rebuilt feature, which is offered; one merged since
  // with the feature it is in, and one no rebuilt feature continues with none.
  const [offered, setOffered] = useState<FeatureSummary | null>(null);
  const picked = useRef(value);
  picked.current = value;
  useEffect(() => {
    if (!favoured) return;
    const abort = new AbortController();
    request<{ feature?: FeatureSummary; rebuilt?: boolean }>(
      `api/timeline/features/${encodeURIComponent(favoured)}`,
      undefined,
      "GET",
      abort.signal,
    ).then(
      ({ feature, rebuilt }) => {
        if (!feature || (feature.id !== favoured && !rebuilt)) return;
        setOffered(feature);
        if (!picked.current) onChange(feature.id);
      },
      () => {},
    );
    return () => abort.abort();
  }, [favoured, onChange]);
  const found = (features ?? []).filter((each) => !exclude.includes(each.id));
  const shown =
    offered && !wanted ? [offered, ...found.filter((each) => each.id !== offered.id)] : found;
  // A feature picked and then found no more is not picked.
  const gone =
    value !== "" && value !== "new" && value !== "none" && features !== null
      ? !shown.some((each) => each.id === value)
      : false;
  useEffect(() => {
    if (gone) onChange("");
  }, [gone, onChange]);
  return (
    <div className="flex flex-col gap-2">
      <Field label="Find a change">
        <input
          type="search"
          className={fieldClassName()}
          value={query}
          onChange={(event) => setQuery(event.target.value)}
        />
      </Field>
      <Field label="Change to put it in">
        <select
          className={fieldClassName()}
          size={8}
          value={value}
          onChange={(event) => onChange(event.target.value)}
        >
          <option value="new">New change</option>
          <option value="none">None</option>
          {shown.map((each) => (
            <option key={each.id} value={each.id}>
              {featureName(each)}
            </option>
          ))}
        </select>
      </Field>
      {failed ? (
        <p className="text-xs text-secondary">
          Couldn't read the changes: pick New change or None.
        </p>
      ) : null}
    </div>
  );
}
