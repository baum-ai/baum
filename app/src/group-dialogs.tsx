import { useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { ViewerLink, useUrlState } from "@baum/viewer/navigation";
import { Alert, Button } from "@baum/viewer/components/ui";
import { Empty } from "@baum/viewer/components/states";
import { ChevronLeftIcon } from "@baum/viewer/components/icons";
import { SMALL } from "./action-classes";
import { appURL, backTo, LocalRequestError, request, type ReviewGroup } from "./api";
import { useModal } from "./modal";
import { PageBar } from "./shell";

// Kept apart from group.tsx so the always-loaded app can show these dialogs
// without pulling in the lazily loaded group page and the review viewer.
const errorText = (error: unknown) =>
  error instanceof Error ? error.message : "Local request failed.";

/** A dialog's form: its title and detail, its fields, an error and its
 *  Cancel and submit buttons. `send` runs on submit; its error shows here. */
export function FormDialog({
  id,
  title,
  detail,
  action,
  ready,
  send,
  close,
  children,
}: {
  id: string;
  title: string;
  detail?: string;
  action: string;
  ready: boolean;
  send: () => Promise<void>;
  close: () => void;
  children: ReactNode;
}) {
  const dialog = useModal();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setPending(true);
    setError("");
    try {
      await send();
    } catch (e) {
      setError(errorText(e));
      setPending(false);
    }
  };
  return (
    <dialog ref={dialog} onCancel={close} aria-labelledby={id}>
      <form onSubmit={(event) => void submit(event)}>
        <div className="grid gap-1">
          <h2 id={id} className="text-lg font-semibold">
            {title}
          </h2>
          {detail ? <p className="text-xs text-secondary">{detail}</p> : null}
        </div>
        {children}
        {error ? <Alert>{error}</Alert> : null}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" size="compact" onClick={close}>
            Cancel
          </Button>
          <Button type="submit" size="compact" disabled={pending || !ready}>
            {pending ? "Saving…" : action}
          </Button>
        </div>
      </form>
    </dialog>
  );
}

/** Asks for a group's name: when creating one and when renaming it. */
export function NameDialog({
  title,
  label = "Group name",
  detail,
  initial,
  action,
  submit,
  close,
}: {
  title: string;
  label?: string;
  /** What the group is for, under the title. */
  detail?: string;
  initial: string;
  action: string;
  submit: (name: string) => Promise<void>;
  close: () => void;
}) {
  const [name, setName] = useState(initial);
  return (
    <FormDialog
      id="group-name-title"
      title={title}
      detail={detail}
      action={action}
      ready={nameFits(name)}
      send={() => submit(name.trim())}
      close={close}
    >
      <NameField label={label} name={name} setName={setName} />
    </FormDialog>
  );
}

/** The most characters a group's or unit's name holds, as the daemon
 *  counts them. */
const MAX_NAME = 80;
const nameLength = (name: string) => [...name.trim()].length;

/** Whether a name can be saved: not empty, and within MAX_NAME. */
export const nameFits = (name: string) => name.trim() !== "" && nameLength(name) <= MAX_NAME;

/** A name's field. A longer name, pasted say, is kept as it is and the
 *  field says by how much it is over, rather than cutting it silently. */
export function NameField({
  label,
  name,
  setName,
}: {
  label: string;
  name: string;
  setName: (name: string) => void;
}) {
  const over = nameLength(name) - MAX_NAME;
  const id = useId();
  return (
    <div className="local-field-label">
      <label htmlFor={`${id}-name`}>{label}</label>
      <input
        id={`${id}-name`}
        type="text"
        className="local-field"
        autoFocus
        value={name}
        aria-invalid={over > 0 || undefined}
        aria-describedby={over > 0 ? `${id}-over` : undefined}
        onChange={(event) => setName(event.target.value)}
      />
      {over > 0 ? (
        <span id={`${id}-over`} className="local-field-error" role="status">
          A name has at most {MAX_NAME} characters: this one has {over} too many.
        </span>
      ) : null}
    </div>
  );
}
/** Asks before an action that cannot simply be taken back. */
export function ConfirmDialog({
  title,
  children,
  action,
  pending,
  confirm,
  close,
  danger = false,
}: {
  title: string;
  children: string;
  action: string;
  pending: boolean;
  /** The action removes something: drawn in the critical tone. */
  danger?: boolean;
  confirm: () => void;
  close: () => void;
}) {
  const dialog = useModal();
  const id = useId();
  // Named and described for assistive technology, which does not always
  // take a modal dialog's role from the element.
  return (
    <dialog
      ref={dialog}
      onCancel={close}
      role="dialog"
      aria-modal="true"
      aria-labelledby={`${id}-title`}
      aria-describedby={`${id}-text`}
    >
      <h2 id={`${id}-title`} className="text-lg font-semibold">
        {title}
      </h2>
      <p id={`${id}-text`} className="my-3">
        {children}
      </p>
      <div className="flex justify-end gap-2">
        <Button variant="ghost" size="compact" disabled={pending} onClick={close}>
          Cancel
        </Button>
        <Button
          size="compact"
          variant={danger ? "danger" : "primary"}
          disabled={pending}
          onClick={confirm}
        >
          {action}
        </Button>
      </div>
    </dialog>
  );
}

/** A group the list does not hold, read by its ID while `id` is set: a
 *  unit no longer shown whose saved reviews its page still shows (read
 *  only), or one the list has not caught up with yet. `group` is undefined
 *  while read and null when the daemon has none (404) or the read failed,
 *  which `error` then says; `retry` reads again. A failed read again keeps
 *  what was read. Read again with `revision`. */
export function useUnlistedGroup(id: string, revision: unknown) {
  const [read, setRead] = useState<{ id: string; group: ReviewGroup | null; error: string }>();
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!id) return;
    const abort = new AbortController();
    request<ReviewGroup>(`api/groups/${encodeURIComponent(id)}`, undefined, "GET", abort.signal)
      .then((group) => {
        // Only an answer that is this group counts.
        const found = group?.id === id && typeof group.repository === "string" ? group : null;
        if (!abort.signal.aborted) setRead({ id, group: found, error: "" });
      })
      .catch((e) => {
        if (abort.signal.aborted) return;
        // Only a 404 says the group is gone; another failure may pass.
        const missing = e instanceof LocalRequestError && e.status === 404;
        setRead((r) =>
          r?.id === id && !r.error ? r : { id, group: null, error: missing ? "" : errorText(e) },
        );
      });
    return () => abort.abort();
  }, [id, revision, attempt]);
  const current = id && read?.id === id ? read : undefined;
  return {
    group: current?.group,
    error: current?.error ?? "",
    retry: () => setAttempt((n) => n + 1),
  };
}

/** The page of a group id the daemon does not have, or no longer has. A
 *  unit combined into another says so and leads to it. */
export function GroupMissing() {
  const url = useUrlState();
  const back = backTo(url.search);
  const id = url.search.get("group") ?? "";
  // Undefined while the daemon is asked where the unit went.
  const [into, setInto] = useState<{ id: string; title: string } | null>();
  // The id was a unit's that was removed, not a group's, or one that holds
  // fewer than two pull requests now and so is no unit.
  const [removedUnit, setRemovedUnit] = useState<"removed" | "not_a_unit" | null>(null);
  useEffect(() => {
    setInto(undefined);
    setRemovedUnit(null);
    const abort = new AbortController();
    request<{ combined_into?: { id: string; title: string } }>(
      `api/units/${encodeURIComponent(id)}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then((answer) => {
        if (!abort.signal.aborted) setInto(answer.combined_into ?? null);
      })
      .catch((e) => {
        if (abort.signal.aborted) return;
        setRemovedUnit(
          e instanceof LocalRequestError && e.code === "unit_removed"
            ? "removed"
            : e instanceof LocalRequestError && e.code === "not_a_unit"
              ? "not_a_unit"
              : null,
        );
        setInto(null);
      });
    return () => abort.abort();
  }, [id]);
  const next = new URLSearchParams(url.search);
  if (into) next.set("group", into.id);
  return (
    <section>
      <PageBar
        title={
          into === undefined
            ? ""
            : into
              ? "Unit combined"
              : removedUnit
                ? "Review unit not found"
                : "Review group not found"
        }
        back={
          <ViewerLink
            href={back.href}
            className="local-page-back"
            aria-label={`Back to ${back.label}`}
            title={`Back to ${back.label} (Esc)`}
          >
            <ChevronLeftIcon size={18} />
            <kbd aria-hidden="true" className="key-hint">
              Esc
            </kbd>
          </ViewerLink>
        }
      />
      <div className="local-page-body">
        {into === undefined ? null : into ? (
          <Empty
            variant="page"
            title={`This unit was combined into “${into.title}”`}
            action={
              <ViewerLink href={appURL(`?${next}`)} className={SMALL}>
                Open {into.title}
              </ViewerLink>
            }
          >
            Its pull requests are in that unit now.
          </Empty>
        ) : (
          <Empty
            variant="page"
            title={`This review ${removedUnit ? "unit" : "group"} no longer exists`}
            action={
              <ViewerLink href={back.href} className={SMALL}>
                Go to {back.label}
              </ViewerLink>
            }
          >
            {removedUnit === "not_a_unit"
              ? "It holds fewer than two pull requests now, so it is no longer a unit. Its pull requests are kept."
              : "Its pull requests and saved reviews are kept."}
          </Empty>
        )}
      </div>
    </section>
  );
}
