import { InlineMarkdown } from "@baum/viewer/components/markdown";
import { CheckIcon, FilterIcon } from "@baum/viewer/components/icons";
import { useDisclosure } from "@baum/viewer/components/use-disclosure";
import { type KeyboardEvent, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { useTopLayer } from "../top-layer";
import {
  EVERY_FILE,
  FILE_GROUPS,
  type FileFilter,
  type FileGroup,
  keptFiles,
  type ListedSection,
  NO_SECTION,
  type ViewFile,
} from "./model";
import "../filter-menu.css";

type Choice = {
  key: string;
  label: string;
  markdown?: boolean;
  count: number;
  shown: boolean;
  toggle: (filter: FileFilter) => FileFilter;
  only: (filter: FileFilter) => FileFilter;
};

const without = <T,>(set: ReadonlySet<T>, value: T, out: boolean) => {
  const next = new Set(set);
  if (out) next.add(value);
  else next.delete(value);
  return next;
};

/** The choices of the menu: the kinds of file this pull request has, then
 *  the sections that explain its files and "Not in a section". */
function choicesOf(files: ViewFile[], list: ListedSection[], filter: FileFilter) {
  const kinds = FILE_GROUPS.flatMap((group): Choice[] => {
    const count = files.filter((file) => file.group === group).length;
    if (count === 0) return [];
    const present = FILE_GROUPS.filter((each) => files.some((file) => file.group === each));
    return [
      {
        key: `kind:${group}`,
        label: group,
        count,
        shown: !filter.hidden.has(group),
        toggle: (at) => ({ ...at, hidden: without(at.hidden, group, !at.hidden.has(group)) }),
        only: (at) => ({
          ...at,
          hidden: new Set<FileGroup>(present.filter((each) => each !== group)),
        }),
      },
    ];
  });
  const ids = [
    ...list
      .filter((section) => files.some((file) => file.sections.includes(section.id)))
      .map((section) => section.id),
    ...(files.some((file) => file.sections.length === 0) ? [NO_SECTION] : []),
  ];
  const sections = ids.map((id): Choice => {
    const section = list.find((each) => each.id === id);
    return {
      key: `section:${id}`,
      label: section?.title ?? "Not in a section",
      markdown: section !== undefined,
      count: files.filter((file) =>
        id === NO_SECTION ? file.sections.length === 0 : file.sections.includes(id),
      ).length,
      shown: !filter.hiddenSections.has(id),
      toggle: (at) => ({
        ...at,
        hiddenSections: without(at.hiddenSections, id, !at.hiddenSections.has(id)),
      }),
      only: (at) => ({ ...at, hiddenSections: new Set(ids.filter((each) => each !== id)) }),
    };
  });
  return { kinds, sections };
}

/** The filter icon beside the file search, and its menu of the kinds of file
 *  and the sections that explain them, each ticked while its files show.
 *  A click turns one on or off, "Only" shows it alone; the icon is lit while
 *  any files are left out. */
export function FileFilterButton({
  files,
  list,
  filter,
  onChange,
}: {
  files: ViewFile[];
  list: ListedSection[];
  filter: FileFilter;
  onChange: (next: FileFilter) => void;
}) {
  const { detailsProps, close, open } = useDisclosure();
  const panel = useRef<HTMLDivElement>(null);
  const ids = useId();
  const [active, setActive] = useState(0);
  const { kinds, sections } = choicesOf(files, list, filter);
  const all = [...kinds, ...sections];
  const shown = keptFiles(files, filter).length;
  const lit = shown < files.length;
  useTopLayer(panel, open);
  // The panel sits on the window under the icon, its left edge on the icon's,
  // kept on screen.
  const [place, setPlace] = useState<{ top: number; left: number } | null>(null);
  useLayoutEffect(() => {
    if (!open) {
      setPlace(null);
      return;
    }
    const measure = () => {
      const icon = detailsProps.ref.current?.getBoundingClientRect();
      const width = panel.current?.offsetWidth ?? 0;
      if (!icon) return;
      setPlace({
        top: icon.bottom + 4,
        left: Math.max(8, Math.min(icon.left, window.innerWidth - width - 8)),
      });
    };
    measure();
    window.addEventListener("resize", measure);
    window.addEventListener("scroll", measure, true);
    return () => {
      window.removeEventListener("resize", measure);
      window.removeEventListener("scroll", measure, true);
    };
  }, [open]);
  useLayoutEffect(() => {
    if (open && place) panel.current?.focus({ preventScroll: true });
  }, [open, place !== null]);
  const wasOpen = useRef(false);
  useEffect(() => {
    if (open) setActive(0);
    else if (wasOpen.current) detailsProps.ref.current?.querySelector("summary")?.blur();
    wasOpen.current = open;
  }, [open]);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.ctrlKey || event.metaKey || event.altKey || event.nativeEvent.isComposing) return;
    const choice = all[active];
    let handled = true;
    if (event.key === "ArrowDown" || event.key === "j")
      setActive((at) => (at + 1) % Math.max(all.length, 1));
    else if (event.key === "ArrowUp" || event.key === "k")
      setActive((at) => (at - 1 + all.length) % Math.max(all.length, 1));
    else if (event.key === "Home") setActive(0);
    else if (event.key === "End") setActive(Math.max(all.length - 1, 0));
    else if ((event.key === "Enter" || event.key === " ") && choice)
      onChange(choice.toggle(filter));
    else if (event.key === "o" && choice) onChange(choice.only(filter));
    else if (event.key === "Escape") {
      close();
      detailsProps.ref.current?.querySelector("summary")?.focus();
    } else handled = false;
    // The page's own keys (j, k, Escape) stay out while the menu has them.
    if (handled) {
      event.preventDefault();
      event.stopPropagation();
    }
  };

  const row = (choice: Choice, index: number) => (
    <div
      key={choice.key}
      id={`${ids}-${index}`}
      role="menuitemcheckbox"
      aria-checked={choice.shown}
      tabIndex={-1}
      className={index === active ? "filter-menu-row active group" : "filter-menu-row group"}
      onMouseEnter={() => setActive(index)}
      onMouseDown={(event) => event.preventDefault()}
      onClick={() => onChange(choice.toggle(filter))}
    >
      <span className="filter-menu-tick" aria-hidden="true">
        {choice.shown ? <CheckIcon size={12} /> : null}
      </span>
      <span className="filter-menu-label">
        {choice.markdown ? <InlineMarkdown>{choice.label}</InlineMarkdown> : choice.label}
      </span>
      <button
        type="button"
        tabIndex={-1}
        aria-label={`Only ${choice.label}`}
        className="file-filter-only"
        onMouseDown={(event) => event.preventDefault()}
        onClick={(event) => {
          event.stopPropagation();
          onChange(choice.only(filter));
        }}
      >
        Only
      </button>
      <span className="filter-menu-count">{choice.count}</span>
    </div>
  );

  return (
    <details
      {...detailsProps}
      className="filter-menu"
      // Tab out of the menu closes it, as a pointer elsewhere does.
      onBlur={(event) => {
        const next = event.relatedTarget as Node | null;
        if (next && !event.currentTarget.contains(next)) close();
      }}
    >
      <summary
        aria-label={lit ? `Filter files, ${shown} of ${files.length} shown` : "Filter files"}
        title={lit ? `Showing ${shown} of ${files.length} files` : "Filter files"}
        className={
          lit ? "local-icon-button filter-menu-button on" : "local-icon-button filter-menu-button"
        }
        onClick={(event) => {
          event.preventDefault();
          if (detailsProps.ref.current) detailsProps.ref.current.open = !open;
          detailsProps.onToggle();
        }}
      >
        <FilterIcon size={16} />
        {lit ? <span aria-hidden="true" className="filter-menu-dot" /> : null}
      </summary>
      {open ? (
        <div
          ref={panel}
          role="menu"
          aria-label="Show files"
          aria-activedescendant={all.length > 0 ? `${ids}-${active}` : undefined}
          tabIndex={-1}
          className="sort-menu-panel"
          style={place ? { top: place.top, left: place.left } : { visibility: "hidden" }}
          onKeyDown={onKeyDown}
        >
          <div className="sort-menu-head">
            <span className="sort-menu-title">Show files</span>
            {lit ? (
              <button
                type="button"
                className="file-filter-reset"
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => onChange(EVERY_FILE)}
              >
                Show all
              </button>
            ) : null}
          </div>
          <div className="filter-menu-rows sort-menu-rows">
            {kinds.length > 0 ? (
              // biome-ignore lint/a11y/useSemanticElements: a heading of the menu's rows
              <div role="group" aria-label="Kind" className="contents">
                <p className="file-filter-heading" aria-hidden="true">
                  Kind
                </p>
                {kinds.map((choice, at) => row(choice, at))}
              </div>
            ) : null}
            {sections.length > 0 ? (
              // biome-ignore lint/a11y/useSemanticElements: a heading of the menu's rows
              <div role="group" aria-label="Section" className="contents">
                <p className="file-filter-heading" aria-hidden="true">
                  Section
                </p>
                {sections.map((choice, at) => row(choice, kinds.length + at))}
              </div>
            ) : null}
          </div>
        </div>
      ) : null}
    </details>
  );
}
