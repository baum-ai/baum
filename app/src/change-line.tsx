import { type ReactNode, useId } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { formatRelative } from "@baum/viewer/components/format";
import { ChevronDownIcon } from "@baum/viewer/components/icons";
import { ListRow } from "@baum/viewer/components/list-row";
import { ViewerLink } from "@baum/viewer/navigation";

/** One change record on a line, as a feature's page draws a decision: what
 *  changed, a note and when (under it in a narrow list), then its ⋯. A
 *  record naming a feature opens it by its title; the rest of the line opens
 *  the record in place, its reason then in full, over `children`. */
export function ChangeLine({
  kind,
  reason,
  link,
  note,
  at,
  expanded,
  onToggle,
  onContextMenu,
  action,
  detail,
  below,
  children,
}: {
  kind: string;
  reason: string;
  link?: { href: string; onClick: (event: React.MouseEvent) => void };
  note: ReactNode;
  at: string;
  expanded: boolean;
  onToggle: () => void;
  onContextMenu: (event: React.MouseEvent) => void;
  /** The row's ⋯, when it has one. */
  action?: ReactNode;
  /** A part of the line under its reason, whether or not it is open. */
  detail?: ReactNode;
  /** Shown under the line whether or not it is open. */
  below?: ReactNode;
  /** Rendered only while expanded. */
  children: ReactNode;
}) {
  const id = useId();
  const clamp = expanded ? "font-medium" : "line-clamp-2 @min-[40rem]:line-clamp-1";
  return (
    <ListRow
      data-change-kind={kind}
      className="p-0 hover:bg-transparent"
      onContextMenu={onContextMenu}
    >
      {/* Focused, the line is marked as a list's row is. */}
      <div className="relative flex items-start pr-4 hover:bg-surface-hover has-[>button:focus-visible]:bg-surface-sunken has-[>button:focus-visible]:shadow-[inset_3px_0_0_var(--text-primary)]">
        {/* Under the line, whose title is a control of its own. */}
        <button
          type="button"
          aria-labelledby={`${id}-line`}
          aria-expanded={expanded}
          aria-controls={`${id}-panel`}
          onClick={onToggle}
          className="absolute inset-0 cursor-pointer focus-visible:shadow-none focus-visible:outline-none"
        />
        <div
          id={`${id}-line`}
          className="pointer-events-none relative grid min-w-0 flex-1 grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2 py-2 pl-6 @min-[40rem]:grid-cols-[auto_minmax(0,1fr)_auto_6.5rem] @min-[40rem]:gap-x-3 [&_a]:pointer-events-auto"
        >
          <ChevronDownIcon
            size={14}
            className={cn(
              "mt-1 self-start text-tertiary transition-transform motion-reduce:transition-none",
              !expanded && "-rotate-90",
            )}
          />
          <span className="min-w-0 text-base break-words text-primary">
            {link ? (
              <ViewerLink
                className={cn("w-fit rounded-xs hover:underline", clamp, FOCUS_RING)}
                {...link}
              >
                {reason}
              </ViewerLink>
            ) : (
              <span className={clamp}>{reason}</span>
            )}
          </span>
          <span className="col-start-2 flex flex-wrap items-center gap-x-3 text-xs text-tertiary @min-[40rem]:contents">
            <span>{note}</span>
            <time
              dateTime={at}
              title={at}
              className="whitespace-nowrap tabular-nums @min-[40rem]:text-right"
            >
              {formatRelative(at)}
            </time>
          </span>
          {detail ? (
            <span className="col-start-2 -col-end-1 text-xs break-words text-secondary">
              {detail}
            </span>
          ) : null}
        </div>
        {/* Beside the first line of a reason over several. */}
        <span className="relative mt-1.5 ml-2 h-7 w-7 flex-none">{action}</span>
      </div>
      {below}
      <div
        id={`${id}-panel`}
        role="region"
        aria-labelledby={`${id}-line`}
        hidden={!expanded}
        className="flex flex-col gap-2 pt-1 pr-6 pb-4 pl-[2.875rem] @min-[40rem]:pl-[3.125rem]"
      >
        {expanded ? children : null}
      </div>
    </ListRow>
  );
}
