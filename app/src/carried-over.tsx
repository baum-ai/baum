import { type ReactNode, useEffect, useRef, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { formatCount } from "@baum/viewer/components/format";
import { Button } from "@baum/viewer/components/ui";
import { ViewerLink } from "@baum/viewer/navigation";
import type { AreaChange } from "./feature-areas";

/** What a rebuild of the history did with what people set (a
 *  `carried_over` record; see the decision log README's "Carry-over"), as
 *  groups of lines in its opened entry. */

/** A line: the feature it is about, opened by its name, between what comes
 *  before and after it. */
export type CarriedLine = { before?: string; id?: string; title?: string; after?: string };
export type CarriedGroup = { label: string; lines: CarriedLine[] };

type Feature = {
  feature: string;
  title?: string;
  created?: boolean;
  pull_requests?: number[];
  fields?: string[];
  area_override?: string;
};

type Detail = {
  features?: Feature[];
  no_feature?: number[];
  rejections?: {
    kind: string;
    item: string;
    item_title?: string;
    rejected: string;
    title?: string;
    retry?: boolean;
  }[];
  not_carried?: {
    what: string;
    feature: string;
    title?: string;
    value?: string;
    item?: string;
    item_title?: string;
    reason: string;
    waiting?: boolean;
  }[];
};

const list = <T,>(value: T[] | undefined | null): T[] => (Array.isArray(value) ? value : []);
const numbers = (value: number[] | undefined) =>
  list(value)
    .map((each) => `#${each}`)
    .join(", ");
const sentence = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/** The record's lines in groups, those without any left out: what is kept on
 *  each feature, the pull requests kept in none, what stays out of where a
 *  person said it does not belong, what waits for a later rebuild, and what
 *  is not carried, with why. `names` are the areas' by id. */
export function carriedGroups(change: AreaChange, names: Map<string, string>): CarriedGroup[] {
  const detail = (change.detail ?? {}) as Detail;
  const area = (id: string | undefined) => names.get(id ?? "") ?? "an area no longer on the map";
  /** "#12", a feature's name or paths: what a rejection is about. */
  const item = (kind: string, id: string, title?: string) =>
    kind === "pull"
      ? `#${id}`
      : kind === "area"
        ? id.split("\n").join(", ")
        : title || "Another change";
  // Several entries name one feature when pull requests kept on others, or
  // edits that waited, went to it: they are one line.
  const kept = new Map<string, Feature>();
  for (const each of list(detail.features)) {
    const had = kept.get(each.feature);
    kept.set(each.feature, {
      ...each,
      created: each.created || had?.created,
      pull_requests: [...list(had?.pull_requests), ...list(each.pull_requests)].sort(
        (a, b) => a - b,
      ),
      fields: [...list(had?.fields), ...list(each.fields)],
      area_override: each.area_override || had?.area_override,
    });
  }
  const missing = list(detail.not_carried).map((each) => {
    const left = { waiting: !!each.waiting };
    if (each.what === "rejection") {
      const [kind = "", ...id] = (each.item ?? "").split(":");
      return {
        ...left,
        before: `${item(kind, id.join(":"), each.item_title)} kept out of `,
        id: each.feature,
        title: each.title || "a change that is gone",
        after: `: ${each.reason}`,
      };
    }
    const value = each.what === "area" ? ` ${area(each.value)}` : "";
    return {
      ...left,
      before: `${sentence(each.what)}${value} of `,
      id: each.feature,
      title: each.title || "Untitled change",
      after: `: ${each.reason}`,
    };
  });
  return [
    {
      label: "Kept on changes",
      lines: [...kept.values()].map((each) => ({
        id: each.feature,
        title: each.title || "Untitled change",
        after: [
          list(each.fields).join(" and "),
          each.area_override ? `area ${area(each.area_override)}` : "",
          numbers(each.pull_requests),
          each.created ? "made again" : "",
        ]
          .filter(Boolean)
          .map((part) => ` · ${part}`)
          .join(""),
      })),
    },
    {
      label: "Kept out of any change",
      lines: list(detail.no_feature).length ? [{ before: numbers(detail.no_feature) }] : [],
    },
    {
      label: "Kept out of where it does not belong",
      lines: list(detail.rejections).map((each) => ({
        before: `${item(each.kind, each.item, each.item_title)} not in `,
        ...(each.kind === "area"
          ? { after: area(each.rejected) }
          : { id: each.rejected, title: each.title || "another change" }),
        ...(each.retry ? { after: " · to be placed again" } : {}),
      })),
    },
    { label: "Waiting for a later rebuild", lines: missing.filter((each) => each.waiting) },
    { label: "Not carried over", lines: missing.filter((each) => !each.waiting) },
  ].filter((group) => group.lines.length > 0);
}

/** The lines a group lists before its Show more. */
const SHOWN = 6;

/** The groups shown whole, by "id:group", so they are when the log is drawn
 *  again, as the records opened are. */
const whole = new Set<string>();

/** The groups of the carried_over record `id`, in its opened line. */
export function CarriedOver({
  id,
  groups,
  link,
}: {
  id: string;
  groups: CarriedGroup[];
  link: (feature: string) => { href: string; onClick: (event: React.MouseEvent) => void };
}) {
  return groups.map((group) => (
    <Group key={group.label} id={`${id}:${group.label}`} group={group} link={link} />
  ));
}

function Group({
  id,
  group,
  link,
}: {
  id: string;
  group: CarriedGroup;
  link: (feature: string) => { href: string; onClick: (event: React.MouseEvent) => void };
}) {
  const [all, setAll] = useState(() => whole.has(id));
  const asked = useRef(false);
  // The button goes with the rest shown: the focus goes to the first of them.
  const list = useRef<HTMLUListElement>(null);
  useEffect(() => {
    const first = asked.current ? list.current?.children[SHOWN] : null;
    if (first instanceof HTMLElement && document.activeElement === document.body)
      (first.querySelector("a") ?? first).focus({ preventScroll: true });
  }, [all]);
  const shown = all ? group.lines : group.lines.slice(0, SHOWN);
  const named = (line: CarriedLine): ReactNode =>
    line.id ? (
      <ViewerLink
        className={cn("rounded-xs text-primary underline-offset-2 hover:underline", FOCUS_RING)}
        {...link(line.id)}
      >
        {line.title}
      </ViewerLink>
    ) : null;
  return (
    <div className="text-base text-secondary">
      <p className="text-xs text-tertiary">{group.label}</p>
      <ul ref={list} aria-label={group.label} className="mt-0.5 flex flex-col gap-0.5">
        {shown.map((line, index) => (
          <li key={index} tabIndex={-1} className={cn("rounded-xs break-words", FOCUS_RING)}>
            {line.before}
            {named(line)}
            {line.after}
          </li>
        ))}
      </ul>
      {group.lines.length > shown.length ? (
        <Button
          variant="ghost"
          size="compact"
          className="-ml-3.5"
          onClick={() => {
            asked.current = true;
            whole.add(id);
            setAll(true);
          }}
        >
          Show {formatCount(group.lines.length - shown.length)} more
        </Button>
      ) : null}
    </div>
  );
}
