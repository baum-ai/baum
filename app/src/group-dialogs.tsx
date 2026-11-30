import { useState, type FormEvent, type ReactNode } from "react";
import { ViewerLink, useUrlState } from "@baum/viewer/navigation";
import { Alert, Button } from "@baum/viewer/components/ui";
import { Empty } from "@baum/viewer/components/states";
import { ChevronLeftIcon } from "@baum/viewer/components/icons";
import { SMALL } from "./action-classes";
import { backTo } from "./api";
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
      ready={name.trim() !== ""}
      send={() => submit(name.trim())}
      close={close}
    >
      <label className="local-field-label">
        {label}
        <input
          type="text"
          className="local-field"
          autoFocus
          value={name}
          maxLength={80}
          onChange={(event) => setName(event.target.value)}
        />
      </label>
    </FormDialog>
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
  return (
    <dialog ref={dialog} onCancel={close} aria-label={title}>
      <h2 className="text-lg font-semibold">{title}</h2>
      <p className="my-3">{children}</p>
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

/** The page of a group id the daemon does not have, or no longer has. */
export function GroupMissing() {
  const back = backTo(useUrlState().search);
  return (
    <section>
      <PageBar
        title="Review group not found"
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
        <Empty
          variant="page"
          title="This review group no longer exists"
          action={
            <ViewerLink href={back.href} className={SMALL}>
              Go to {back.label}
            </ViewerLink>
          }
        >
          Its pull requests and saved reviews are kept.
        </Empty>
      </div>
    </section>
  );
}
