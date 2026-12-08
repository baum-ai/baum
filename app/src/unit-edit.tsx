import { useId, useState } from "react";
import { Alert, Button } from "@baum/viewer/components/ui";
import { ViewerLink } from "@baum/viewer/navigation";
import {
  MAX_GROUP_MEMBERS,
  appURL,
  navigate,
  request,
  sameRepository,
  splitDone,
  type Entry,
  type ReviewGroup,
} from "./api";
import { MergeIcon } from "@baum/viewer/components/icons";
import { ConfirmDialog, FormDialog, NameDialog, NameField, nameFits } from "./group-dialogs";
import type { MemberRef, Unit } from "./units";

const errorText = (error: unknown) =>
  error instanceof Error ? error.message : "Local request failed.";

/** Whether a person changed the unit: it is theirs, and no scoper changes it. */
export const isPersons = (scoper: string | undefined) => scoper === "manual";

/** A unit's members as the split dialog lists them, each with its label
 *  and, for a pull request that is done, its state; their count also
 *  decides whether one can be removed or split off. */
function memberChoices(unit: Unit): { ref: MemberRef; label: string; done?: string }[] {
  return [
    ...unit.pull_requests.map((p) => ({
      ref: { type: "pull_request" as const, id: String(p.number) },
      label: `#${p.number} ${p.title}`,
      done: p.state === "merged" ? "Merged" : p.state === "closed" ? "Closed" : undefined,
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
        label: i.title ? `${i.key} ${i.title}` : i.key,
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
 *  leaves it as it is. `add` is the pull request picker and `actions` the
 *  buttons for the members' head, `settings` the link for their foot,
 *  `remove` takes one member out and `dialogs` are drawn beside the page. */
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
  const addId = useId();
  const [error, setError] = useState("");
  const [dialog, setDialog] = useState<"rename" | "combine" | "split" | null>(null);
  // The other grouping "Use this grouping" asks about.
  const [using, setUsing] = useState<Unit | null>(null);
  // A pull request picked from another unit, which moving here asks about.
  const [moving, setMoving] = useState<{ number: number; from: ReviewGroup } | null>(null);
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
  // A unit keeps at least one open pull request or commit: its last one
  // cannot be removed.
  const openWork = unit
    ? [
        ...splitDone(unit.pull_requests, []).open.map((p) => `pull_request:${p.number}`),
        ...(unit.commits ?? []).map((c) => `commit:${c.sha}`),
      ]
    : [];
  const removable = (ref: MemberRef) =>
    openWork.length > 1 || !openWork.includes(`${ref.type}:${ref.id}`);
  // A unit's last open work shows Remove disabled, saying why.
  const remove = unit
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
  // Another grouping of the unit's work becomes the person's chosen unit,
  // and this one a candidate: they go on to its page. One that breaks up
  // other units asks first, naming them.
  // They go on before the units are read again, so this page, whose unit
  // is shown no more, reads nothing of it.
  const switchTo = (id: string) =>
    void run(`use:${id}`, async () => {
      await request(`api/groups/${encodeURIComponent(id)}/use`, { from: group.id }, "POST");
      navigate(appURL(`?page=pulls&group=${encodeURIComponent(id)}`));
    });
  const use = unit
    ? (id: string) => {
        const other = unit.alternatives?.find((a) => a.id === id);
        if (other && brokenUp(group, other, others).length > 0) setUsing(other);
        else switchTo(id);
      }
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
  const combinable = others.filter(
    (g) => g.unit && g.id !== group.id && sameRepository(g.repository, group.repository),
  );
  // Those Combine offers: units with open work (a unit of merged work alone
  // adds nothing to review), by name.
  const toCombine = combinable
    .filter((g) => openPulls(g) > 0 || (g.unit?.commits ?? 0) > 0)
    .sort((a, b) => a.name.localeCompare(b.name));
  // A pull request in another unit moves here from it; one that is the
  // last open work of a unit of the person's cannot: they combine instead.
  const holder = (number: number) => combinable.find((g) => g.members.includes(number));
  const lastOpenWork = (g: ReviewGroup, number: number) =>
    isPersons(g.unit?.scoper) &&
    !g.unit?.commits &&
    g.members.every(
      (n) => n === number || g.unit?.merged?.includes(n) || g.unit?.closed?.includes(n),
    );
  const moves = addable.some(({ pull_request: p }) => holder(p.number));
  const addMember = (number: number) =>
    void run("add", () => request(path, { members: [...group.members, number] }, "PATCH"));
  const add =
    unit && addable.length > 0 && group.members.length < MAX_GROUP_MEMBERS ? (
      <div className="local-unit-add">
        <div className="local-unit-add-label">
          <label htmlFor={`${addId}-select`}>Add pull request</label>
          <select
            id={`${addId}-select`}
            aria-describedby={moves ? `${addId}-moves` : undefined}
            className="local-field local-group-add"
            value=""
            disabled={busy !== null}
            onChange={(event) => {
              const number = Number(event.target.value);
              if (!number) return;
              // One in another unit leaves it: ask first.
              const from = holder(number);
              if (from) setMoving({ number, from });
              else addMember(number);
            }}
          >
            <option value="">{busy === "add" ? "Adding…" : "Pick one…"}</option>
            {addable.map(({ pull_request: p }) => {
              const from = holder(p.number);
              const kept = from ? lastOpenWork(from, p.number) : false;
              return (
                <option key={p.number} value={p.number} disabled={kept}>
                  #{p.number} {p.title}
                  {from
                    ? kept
                      ? ` (the last open work of ${from.name}: combine it instead)`
                      : ` (in ${from.name})`
                    : ""}
                </option>
              );
            })}
          </select>
        </div>
        {moves ? (
          <span id={`${addId}-moves`} className="text-xs text-tertiary">
            Adding one that is in another unit moves it here.
          </span>
        ) : null}
      </div>
    ) : null;
  const settings = unit ? (
    <ViewerLink
      href={appURL(
        `?page=repositories&repository=${encodeURIComponent(group.repository)}&section=reviews`,
      )}
      className="mr-auto self-center px-2 text-xs text-secondary"
    >
      Change how units are made
    </ViewerLink>
  ) : null;
  const actions = unit ? (
    <>
      <Button
        variant="secondary"
        size="tiny"
        disabled={busy !== null}
        onClick={() => setDialog("rename")}
      >
        Rename
      </Button>
      {toCombine.length > 0 ? (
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
  // A dialog's change went through: no earlier error stands.
  const done = async () => {
    setError("");
    await changed();
    close();
  };
  const dialogs = moving ? (
    <ConfirmDialog
      title={`Move #${moving.number} to this unit?`}
      action="Move it here"
      pending={busy !== null}
      close={() => setMoving(null)}
      confirm={() => {
        setMoving(null);
        addMember(moving.number);
      }}
    >
      {`#${moving.number} is in \u201c${moving.from.name || "Review unit"}\u201d. Adding it here takes it out of that unit, which then no longer reviews it.`}
    </ConfirmDialog>
  ) : using ? (
    <ConfirmDialog
      title="Use this grouping?"
      action="Use this grouping"
      pending={busy !== null}
      close={() => setUsing(null)}
      confirm={() => {
        setUsing(null);
        switchTo(using.id);
      }}
    >
      {switchQuestion(group, using, others)}
    </ConfirmDialog>
  ) : dialog === "rename" ? (
    <NameDialog
      title="Rename unit"
      label="Unit name"
      detail="The unit becomes yours: the scoper no longer changes it."
      initial={group.name}
      action="Rename"
      close={close}
      submit={async (name) => {
        await request(path, { name }, "PATCH");
        await done();
      }}
    />
  ) : dialog === "combine" ? (
    <CombineDialog
      units={toCombine}
      close={close}
      submit={async (other) => {
        await request(`${path}/combine`, { unit: other }, "POST");
        await done();
      }}
    />
  ) : dialog === "split" && unit ? (
    <SplitDialog
      unit={unit}
      close={close}
      submit={async (name, picked) => {
        const made = await request<ReviewGroup>(`${path}/split`, { name, members: picked }, "POST");
        await done();
        // The new unit is where the person goes on.
        navigate(appURL(`?page=pulls&group=${encodeURIComponent(made.id)}`));
      }}
    />
  ) : null;
  return {
    add,
    actions,
    settings,
    remove,
    removable,
    use,
    removing: busy,
    error: error ? <Alert className="mx-3 my-2">{error}</Alert> : null,
    dialogs,
  };
}

/** The other units holding any of `other`'s open pull requests, which
 *  switching to it from `group`'s unit breaks up, by name. It goes by pull
 *  request number: commits are not compared. */
function brokenUp(group: ReviewGroup, other: Unit, others: ReviewGroup[]) {
  const open = splitDone(other.pull_requests, []).open.map((p) => p.number);
  return others
    .filter(
      (g) =>
        g.unit &&
        g.id !== group.id &&
        g.id !== other.id &&
        sameRepository(g.repository, group.repository) &&
        g.members.some((n) => open.includes(n)),
    )
    .map((g) => `\u201c${g.name || "Review unit"}\u201d`);
}

/** What "Use this grouping" asks before `other` takes the work of `group`'s
 *  unit: the person keeps that unit to switch back to, and the units it
 *  breaks up are named. */
function switchQuestion(group: ReviewGroup, other: Unit, others: ReviewGroup[]) {
  const broken = brokenUp(group, other, others);
  const list =
    broken.length === 1 ? broken[0] : `${broken.slice(0, -1).join(", ")} and ${broken.at(-1)}`;
  return `\u201c${other.title || "Review unit"}\u201d becomes your unit for its work, and \u201c${group.name}\u201d stays yours to switch back to. It breaks up ${list}, which share its pull requests: baum groups the rest of their work again.`;
}

/** How many of a unit's pull requests are open. */
function openPulls(g: ReviewGroup) {
  return g.members.filter((n) => !g.unit?.merged?.includes(n) && !g.unit?.closed?.includes(n))
    .length;
}

/** Picks another unit of the repository to add to this one; Filter narrows
 *  the list by title or pull request number. */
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
  const [filter, setFilter] = useState("");
  const words = filter.trim().toLowerCase().replace(/^#/, "");
  const shown = units.filter(
    (g) =>
      g.id === picked ||
      g.name.toLowerCase().includes(words) ||
      g.members.some((n) => String(n) === words),
  );
  return (
    <FormDialog
      id="unit-combine-title"
      title="Combine units"
      detail="The other unit's members join this one, which keeps its name and review history. The other unit goes away. Both become yours: the scoper no longer changes them."
      action="Combine"
      ready={picked !== ""}
      send={() => submit(picked)}
      close={close}
    >
      <label className="local-field-label">
        Filter
        <input
          type="search"
          className="local-field"
          placeholder="Title or #number"
          value={filter}
          onChange={(event) => setFilter(event.target.value)}
        />
      </label>
      <label className="local-field-label">
        Unit to add
        <select
          className="local-field"
          value={picked}
          onChange={(event) => setPicked(event.target.value)}
        >
          <option value="">
            {shown.length === 0 ? "No unit matches" : `Pick one of ${shown.length}…`}
          </option>
          {shown.map((g) => {
            const open = openPulls(g);
            return (
              <option key={g.id} value={g.id}>
                {g.name} ({open} open {open === 1 ? "pull request" : "pull requests"})
              </option>
            );
          })}
        </select>
      </label>
    </FormDialog>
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
    <FormDialog
      id="unit-split-title"
      title="Split unit"
      detail="The members you pick move to a new unit. This unit keeps the rest and its review history. Both become yours: the scoper no longer changes them."
      action="Split"
      ready={nameFits(name) && picked.size > 0 && picked.size < choices.length}
      send={() =>
        submit(
          name.trim(),
          choices.filter((c) => picked.has(key(c.ref))).map((c) => c.ref),
        )
      }
      close={close}
    >
      <NameField label="New unit's name" name={name} setName={setName} />
      <ul className="upnext-merges" aria-label="Members to move">
        {choices.map(({ ref, label, done }) => (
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
              {done ? (
                <span
                  className={
                    done === "Merged" ? "local-merged flex-none" : "flex-none text-tertiary"
                  }
                >
                  {done === "Merged" ? <MergeIcon size={13} className="flex-none" /> : null}
                  {done}
                </span>
              ) : null}
            </label>
          </li>
        ))}
      </ul>
    </FormDialog>
  );
}
