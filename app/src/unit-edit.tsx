import { useState, type FormEvent, type ReactNode } from "react";
import { Alert, Button } from "@baum/viewer/components/ui";
import { ViewerLink } from "@baum/viewer/navigation";
import {
  MAX_GROUP_MEMBERS,
  appURL,
  request,
  sameRepository,
  type Entry,
  type ReviewGroup,
} from "./api";
import { NameDialog } from "./group-dialogs";
import { useModal } from "./modal";
import type { MemberRef, Unit } from "./units";

const errorText = (error: unknown) =>
  error instanceof Error ? error.message : "Local request failed.";

/** Whether a person changed the unit: it is theirs, and no scoper changes it. */
export const isPersons = (scoper: string | undefined) => scoper === "manual";

/** A unit's members as the split dialog lists them, each with its label;
 *  their count also decides whether one can be removed or split off. */
function memberChoices(unit: Unit): { ref: MemberRef; label: string }[] {
  return [
    ...unit.pull_requests.map((p) => ({
      ref: { type: "pull_request" as const, id: String(p.number) },
      label: `#${p.number} ${p.title}`,
    })),
    ...(unit.commits ?? []).map((c) => ({
      ref: { type: "commit" as const, id: c.sha },
      label: `${c.sha.slice(0, 7)} ${c.title}`,
    })),
    // An issue key a pull request only names is no member of the unit.
    ...unit.issues
      .filter((i) => i.method !== "named_by")
      .map((i) => ({
        ref: { type: "linear_issue" as const, id: i.key },
        label: `${i.key} ${i.title}`,
      })),
    ...unit.sessions.map((s) => ({
      ref: { type: "session" as const, id: s.id },
      label: `Session ${s.title || s.id}`,
    })),
  ];
}

/** A unit's changes by a person: rename it, add and remove its members,
 *  combine another unit into it and split some of its members off. Each goes
 *  through the group routes and makes the unit the person's, so the scoper
 *  leaves it as it is. `add` is the pull request picker for the members'
 *  head, `actions` the buttons for their foot, `remove` takes one member out
 *  and `dialogs` are drawn beside the page. */
export function useUnitEdit({
  group,
  unit,
  entries,
  others,
  changed,
}: {
  group: ReviewGroup;
  unit: Unit | null;
  entries: Entry[];
  /** The other units, of any repository; those of the unit's can be combined. */
  others: ReviewGroup[];
  changed: () => Promise<void>;
}) {
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [dialog, setDialog] = useState<"rename" | "combine" | "split" | null>(null);
  const path = `api/groups/${encodeURIComponent(group.id)}`;
  const run = async (key: string, send: () => Promise<unknown>) => {
    setBusy(key);
    setError("");
    try {
      await send();
      await changed();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(null);
    }
  };
  const members = unit ? memberChoices(unit).length : 0;
  const remove =
    unit && members > 1
      ? (ref: MemberRef) =>
          void run(`${ref.type}:${ref.id}`, () =>
            request(
              path,
              ref.type === "pull_request"
                ? { members: group.members.filter((n) => String(n) !== ref.id) }
                : { remove: [ref] },
              "PATCH",
            ),
          )
      : undefined;
  const addable = [
    ...new Map(
      entries
        .filter(
          (e) =>
            sameRepository(e.pull_request.repository, group.repository) &&
            !e.historical &&
            e.pull_request.state.toUpperCase() === "OPEN" &&
            !group.members.includes(e.pull_request.number),
        )
        .map((e) => [e.pull_request.number, e]),
    ).values(),
  ];
  const add =
    unit && addable.length > 0 && group.members.length < MAX_GROUP_MEMBERS ? (
      <select
        aria-label="Add pull request"
        className="local-field local-group-add"
        value=""
        disabled={busy !== null}
        onChange={(event) => {
          const number = Number(event.target.value);
          if (number)
            void run("add", () => request(path, { members: [...group.members, number] }, "PATCH"));
        }}
      >
        <option value="">{busy === "add" ? "Adding…" : "Add pull request…"}</option>
        {addable.map((e) => (
          <option key={e.pull_request.number} value={e.pull_request.number}>
            #{e.pull_request.number} {e.pull_request.title}
          </option>
        ))}
      </select>
    ) : null;
  const combinable = others.filter(
    (g) => g.unit && g.id !== group.id && sameRepository(g.repository, group.repository),
  );
  const actions = unit ? (
    <>
      <ViewerLink
        href={appURL(
          `?page=repositories&repository=${encodeURIComponent(group.repository)}&section=reviews`,
        )}
        className="mr-auto self-center px-2 text-xs text-secondary"
      >
        Change how units are made
      </ViewerLink>
      <Button
        variant="secondary"
        size="tiny"
        disabled={busy !== null}
        onClick={() => setDialog("rename")}
      >
        Rename
      </Button>
      {combinable.length > 0 ? (
        <Button
          variant="secondary"
          size="tiny"
          disabled={busy !== null}
          onClick={() => setDialog("combine")}
        >
          Combine…
        </Button>
      ) : null}
      {members > 1 ? (
        <Button
          variant="secondary"
          size="tiny"
          disabled={busy !== null}
          onClick={() => setDialog("split")}
        >
          Split…
        </Button>
      ) : null}
    </>
  ) : null;
  const close = () => setDialog(null);
  const dialogs =
    dialog === "rename" ? (
      <NameDialog
        title="Rename unit"
        label="Unit name"
        detail="The unit becomes yours: the scoper no longer changes it."
        initial={group.name}
        action="Rename"
        close={close}
        submit={async (name) => {
          await request(path, { name }, "PATCH");
          await changed();
          close();
        }}
      />
    ) : dialog === "combine" ? (
      <CombineDialog
        units={combinable}
        close={close}
        submit={async (other) => {
          await request(`${path}/combine`, { unit: other }, "POST");
          await changed();
          close();
        }}
      />
    ) : dialog === "split" && unit ? (
      <SplitDialog
        unit={unit}
        close={close}
        submit={async (name, picked) => {
          await request(`${path}/split`, { name, members: picked }, "POST");
          await changed();
          close();
        }}
      />
    ) : null;
  return {
    add,
    actions,
    remove,
    removing: busy,
    error: error ? <Alert>{error}</Alert> : null,
    dialogs,
  };
}

/** A dialog's form: its title and detail, its fields, an error and its
 *  Cancel and submit buttons. */
function EditDialog({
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
  detail: string;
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
          <p className="text-xs text-secondary">{detail}</p>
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

/** Picks another unit of the repository to add to this one. */
function CombineDialog({
  units,
  submit,
  close,
}: {
  units: ReviewGroup[];
  submit: (id: string) => Promise<void>;
  close: () => void;
}) {
  const [picked, setPicked] = useState("");
  return (
    <EditDialog
      id="unit-combine-title"
      title="Combine units"
      detail="The other unit's members join this one, which keeps its name and review history. The other unit goes away. Both become yours: the scoper no longer changes them."
      action="Combine"
      ready={picked !== ""}
      send={() => submit(picked)}
      close={close}
    >
      <label className="local-field-label">
        Unit to add
        <select
          className="local-field"
          value={picked}
          onChange={(event) => setPicked(event.target.value)}
        >
          <option value="">Pick a unit…</option>
          {units.map((g) => (
            <option key={g.id} value={g.id}>
              {g.name} ({g.members.length}{" "}
              {g.members.length === 1 ? "pull request" : "pull requests"})
            </option>
          ))}
        </select>
      </label>
    </EditDialog>
  );
}

/** Names a new unit and picks the members that move to it. */
function SplitDialog({
  unit,
  submit,
  close,
}: {
  unit: Unit;
  submit: (name: string, members: MemberRef[]) => Promise<void>;
  close: () => void;
}) {
  const choices = memberChoices(unit);
  const [name, setName] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const key = (ref: MemberRef) => `${ref.type}:${ref.id}`;
  return (
    <EditDialog
      id="unit-split-title"
      title="Split unit"
      detail="The members you pick move to a new unit with this one's intent. This unit keeps the rest and its review history. Both become yours: the scoper no longer changes them."
      action="Split"
      ready={name.trim() !== "" && picked.size > 0 && picked.size < choices.length}
      send={() =>
        submit(
          name.trim(),
          choices.filter((c) => picked.has(key(c.ref))).map((c) => c.ref),
        )
      }
      close={close}
    >
      <label className="local-field-label">
        New unit's name
        <input
          type="text"
          className="local-field"
          autoFocus
          value={name}
          maxLength={80}
          onChange={(event) => setName(event.target.value)}
        />
      </label>
      <ul className="upnext-merges" aria-label="Members to move">
        {choices.map(({ ref, label }) => (
          <li key={key(ref)}>
            <label className="unit-merge-pick">
              <input
                type="checkbox"
                checked={picked.has(key(ref))}
                onChange={(change) =>
                  setPicked((all) => {
                    const next = new Set(all);
                    if (change.target.checked) next.add(key(ref));
                    else next.delete(key(ref));
                    return next;
                  })
                }
              />
              <span className="block min-w-0 truncate">{label}</span>
            </label>
          </li>
        ))}
      </ul>
    </EditDialog>
  );
}
