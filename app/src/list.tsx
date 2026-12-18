import { useId, type ReactNode, type Ref } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { formatCount } from "@baum/viewer/components/format";
import { ChevronRightIcon } from "@baum/viewer/components/icons";

/** The tones of a section's dot. */
export const LIST_TONES = {
  caution: "text-status-caution",
  critical: "text-status-critical",
  positive: "text-status-positive",
  info: "text-status-info",
  quiet: "text-tertiary",
} as const;
export type ListTone = keyof typeof LIST_TONES;

type HeadingProps = {
  title: string;
  count?: number;
  /** Shows a count of 0, which is otherwise left out. */
  zero?: boolean;
  tone?: ListTone;
  hint?: string;
  collapsed?: boolean;
  /** Folds and unfolds the section; without it the heading does not fold. */
  toggle?: () => void;
  /** A control at the heading's end, such as a batch action. */
  action?: ReactNode;
  /** Drawn in place of the dot, such as an owner's avatar. */
  icon?: ReactNode;
  /** Makes the folding heading a row of the list's keys (`useRowFocus`),
   *  by this id. */
  rowId?: string;
  /** The heading's level, 2 unless the section sits in another. */
  level?: 2 | 3 | 4 | 5 | 6;
};

/** A list section's heading, as every list in the app draws one: a chevron
 *  when it folds, a dot in the section's tone, its name, how many it holds
 *  and a hint. `controls` names the rows it folds. */
export function ListHeading({
  title,
  count,
  zero = false,
  tone = "quiet",
  hint,
  collapsed = false,
  toggle,
  action,
  icon,
  rowId,
  level = 2,
  controls,
}: HeadingProps & { controls?: string }) {
  const Heading = `h${level}` as const;
  const label = (
    <>
      {toggle ? (
        <ChevronRightIcon size={12} className={cn("list-heading-chevron", !collapsed && "open")} />
      ) : null}
      {icon ?? <span aria-hidden="true" className={cn("list-heading-dot", LIST_TONES[tone])} />}
      <span>{title}</span>
      {count !== undefined && (count > 0 || zero) ? (
        <>
          {" "}
          <span className="list-heading-count">{formatCount(count)}</span>
        </>
      ) : null}
      {hint ? (
        <>
          {" "}
          <span className="list-heading-hint">· {hint}</span>
        </>
      ) : null}
    </>
  );
  return (
    <Heading className="list-heading" data-row-id={rowId}>
      {toggle ? (
        <button
          type="button"
          data-row-link={rowId === undefined ? undefined : ""}
          aria-expanded={!collapsed}
          aria-controls={controls}
          onClick={toggle}
          className={cn("list-heading-label", FOCUS_RING)}
        >
          {label}
        </button>
      ) : (
        <span className="list-heading-label">{label}</span>
      )}
      {action}
    </Heading>
  );
}

/** A list's section: its heading, then its rows (`<li className="list-row">`)
 *  between hairlines, hidden while the section is folded, then what is
 *  `after` them and the sections `nested` in it, folded with them. */
export function ListSection({
  id: sectionId,
  className,
  listClassName,
  listRef,
  description,
  after,
  nested,
  nestedClassName,
  children,
  ...heading
}: HeadingProps & {
  /** The section's id, which links scroll to. */
  id?: string;
  className?: string;
  listClassName?: string;
  listRef?: Ref<HTMLUListElement>;
  /** Shown under the heading, before the rows. */
  description?: ReactNode;
  /** Shown after the rows, folded with them. */
  after?: ReactNode;
  /** Sections inside this one, after `after`, folded with the rows and
   *  drawn only while open; the heading controls them too. */
  nested?: ReactNode;
  nestedClassName?: string;
  children: ReactNode;
}) {
  const id = useId();
  const nestedId = `${id}-nested`;
  return (
    <section id={sectionId} aria-label={heading.title} className={className}>
      <ListHeading {...heading} controls={nested ? `${id} ${nestedId}` : id} />
      {description}
      <ul ref={listRef} id={id} hidden={heading.collapsed} className={cn("list", listClassName)}>
        {children}
      </ul>
      {heading.collapsed ? null : after}
      {nested ? (
        <div id={nestedId} hidden={heading.collapsed} className={nestedClassName}>
          {heading.collapsed ? null : nested}
        </div>
      ) : null}
    </section>
  );
}
