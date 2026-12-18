import {
  createContext,
  Fragment,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { CLOSED, comboboxKey, type ComboboxState } from "@baum/viewer/combobox";
import { formatCount } from "@baum/viewer/components/format";
import {
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CloseIcon,
  FilterIcon,
  PlusIcon,
} from "@baum/viewer/components/icons";
import { SMALL_PRIMARY } from "./action-classes";
import { useDisclosure } from "@baum/viewer/components/use-disclosure";
import type { Entry } from "./api";
import {
  countValues,
  fieldsFor,
  hasValue,
  OP_LABELS,
  queryProblem,
  queryTerms,
  withoutTerm,
  suggest,
  tidyQuery,
  toggleValue,
  valuesOf,
  withText,
  type Field,
  type Known,
  type Op,
  type PageFilter,
  type Option,
} from "./pr-filter";
import { COMMAND, MAC, useShortcuts } from "./shortcuts";
import { useMenuFocus } from "./context-menu";
import { useTopLayer } from "./top-layer";
import { RetryButton } from "./page-state";
import "./filter-menu.css";

type Row =
  | { kind: "field"; field: Field }
  | { kind: "value"; field: Field; option: Option }
  | { kind: "add"; text: string }
  | { kind: "write" };

/** How far a menu row's values reach beside the menu. */
const SUBMENU_WIDTH = 256;
/** How many of a field's values its list shows before the search box takes over. */
const SUBMENU_VALUES = 100;

/** Whether the menu's "Write a query…" asked for the query box, so a
 *  `FilterBar` in its footer shows the box even with no filter. */
const WritingQuery = createContext(false);

/** Where an open menu's panel goes; null until measured. The panel sits on the
 *  window, not in the page, so no scrolling column clips it: under its
 *  button, its right edge on the button's (its left edge when the button is in
 *  the left half of the window), kept on screen. */
function usePanelPlace(
  button: RefObject<HTMLElement | null>,
  panel: RefObject<HTMLElement | null>,
  open: boolean,
) {
  const [place, setPlace] = useState<{ top: number; left: number } | null>(null);
  useLayoutEffect(() => {
    if (!open) return;
    const measure = () => {
      const icon = button.current?.getBoundingClientRect();
      const width = panel.current?.offsetWidth ?? 0;
      if (!icon) return;
      const preferred = icon.left < window.innerWidth / 2 ? icon.left : icon.right - width;
      setPlace({
        top: icon.bottom + 4,
        left: Math.max(8, Math.min(preferred, window.innerWidth - width - 8)),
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
  return place;
}

/** "+ Add …" and its menu, as the filter's Add filter is drawn: a search box
 *  over `options`, each with how many it holds. Picking one closes it. */
export function AddMenu({
  label,
  placeholder,
  options,
  onPick,
}: {
  label: string;
  placeholder: string;
  /** `words` are found by the search as the label is. */
  options: { value: string; label: string; words?: string; count?: number }[];
  onPick: (value: string) => void;
}) {
  const { detailsProps, close, open } = useDisclosure();
  const panel = useRef<HTMLDivElement>(null);
  useTopLayer(panel, open);
  const place = usePanelPlace(detailsProps.ref, panel, open);
  const ids = useId();
  const [search, setSearch] = useState("");
  const [pointed, setActive] = useState(0);
  const positioned = place !== null;
  useLayoutEffect(() => {
    if (!open) {
      setSearch("");
      setActive(0);
    } else if (positioned) panel.current?.querySelector("input")?.focus();
  }, [open, positioned]);
  const words = search.trim().toLowerCase();
  const rows = options.filter((each) =>
    `${each.label} ${each.words ?? ""}`.toLowerCase().includes(words),
  );
  // A refresh can leave fewer options than the one highlighted: the last then.
  const active = Math.min(pointed, rows.length - 1);
  const pick = (value: string) => {
    close();
    onPick(value);
  };
  // Its button can be low in a column: the list then takes the room left
  // below it, and the panel moves up once that is under 22rem.
  const top = place ? `max(8px, min(${place.top}px, 100vh - 22rem))` : "0px";
  return (
    <details
      {...detailsProps}
      className="filter-menu"
      // Tab out of it closes it, as a pointer elsewhere does.
      onBlur={(event) => {
        const next = event.relatedTarget as Node | null;
        if (next && !event.currentTarget.contains(next)) close();
      }}
    >
      <summary
        className="filter-menu-lead"
        onClick={(event) => {
          event.preventDefault();
          if (detailsProps.ref.current) detailsProps.ref.current.open = !open;
          detailsProps.onToggle();
        }}
      >
        <PlusIcon size={12} />
        {label}
      </summary>
      {open ? (
        <div
          ref={panel}
          className="filter-menu-panel"
          style={place ? { top, left: place.left } : { visibility: "hidden" }}
        >
          <input
            type="text"
            role="combobox"
            aria-label={label}
            aria-expanded="true"
            aria-controls={`${ids}-rows`}
            aria-activedescendant={rows.length > 0 ? `${ids}-row-${active}` : undefined}
            autoComplete="off"
            spellCheck={false}
            placeholder={placeholder}
            className="filter-menu-search"
            value={search}
            onChange={(event) => {
              setSearch(event.target.value);
              setActive(0);
            }}
            onKeyDown={(event) => {
              // Escape is the menu's own (`useDisclosure`).
              if (event.nativeEvent.isComposing || event.key === "Escape") return;
              const { state, action, handled } = comboboxKey(
                { open: true, active },
                event.key,
                rows.length,
              );
              if (!handled) return;
              event.preventDefault();
              if (action === "select") pick(rows[active]!.value);
              else if (state.open) {
                setActive(Math.max(state.active, 0));
                document
                  .getElementById(`${ids}-row-${state.active}`)
                  ?.scrollIntoView({ block: "nearest" });
              }
            }}
          />
          <div
            id={`${ids}-rows`}
            role="listbox"
            aria-label={label}
            className="filter-menu-rows"
            style={{ maxHeight: `min(26rem, calc(100vh - ${top} - 4.5rem))` }}
          >
            {rows.map((each, index) => (
              <div
                key={each.value}
                id={`${ids}-row-${index}`}
                role="option"
                aria-selected={index === active}
                tabIndex={-1}
                className={index === active ? "filter-menu-row active" : "filter-menu-row"}
                onMouseEnter={() => setActive(index)}
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => pick(each.value)}
              >
                <span className="filter-menu-label">{each.label}</span>
                {each.count === undefined ? null : (
                  <span className="filter-menu-count">{formatCount(each.count)}</span>
                )}
              </div>
            ))}
            {rows.length === 0 ? <p className="filter-menu-empty">Nothing by that name.</p> : null}
          </div>
        </div>
      ) : null}
    </details>
  );
}

/** The filter icon and its menu, as Linear draws one: a search box over the
 *  fields, each opening its values beside the menu, and the query itself at
 *  the foot (`footer`, the page's `FilterBar` with its saves). Picking a value
 *  adds it to the query, or takes it out again; the counts are how many of
 *  `entries` (the page before its filter) the query would leave with it. The
 *  icon is lit while `active`, a filter is in force. */
export function FilterButton({
  query,
  onChange,
  entries,
  active: lit = query !== "",
  kindOf,
  inbox = false,
  footer,
  openRequest = false,
  onOpened,
  onClosed,
  page,
  slashOpens = true,
  label,
  known,
}: {
  query: string;
  onChange: (next: string) => void;
  /** The pull requests before the filter, which the counts are of; a page
   *  with its own `fields` passes none and shows no counts. */
  entries: Entry[];
  /** More values to offer than `entries` hold, as every repository. */
  known?: Known;
  active?: boolean;
  /** What a pull request waits for in an inbox's queue, for `waiting`. */
  kindOf?: (entry: Entry) => string | undefined;
  /** An inbox's page: `waiting` is offered too. */
  inbox?: boolean;
  footer?: ReactNode;
  /** Opens the menu with Add filter focused; `onOpened` clears it. */
  openRequest?: boolean;
  onOpened?: () => void;
  onClosed?: () => void;
  /** Another page's filter, in place of the pull requests'. */
  page?: PageFilter;
  /** `/` opens the menu; false on a page whose `/` goes to its own search. */
  slashOpens?: boolean;
  /** Words beside the icon, where the button leads a `FilterBar` (its
   *  `lead`) as the page's main control. */
  label?: string;
}) {
  const { detailsProps, close, open } = useDisclosure();
  const panel = useRef<HTMLDivElement>(null);
  const given = page?.fields;
  const focusQuery = () =>
    panel.current?.querySelector<HTMLTextAreaElement>(".filter-menu-query textarea")?.focus();
  const [focusOnOpen, setFocusOnOpen] = useState(false);
  useShortcuts((event) => {
    if (!slashOpens || event.key !== "/") return;
    event.preventDefault();
    if (detailsProps.ref.current) detailsProps.ref.current.open = true;
    detailsProps.onToggle();
    panel.current?.querySelector<HTMLInputElement>(".filter-menu-search")?.focus();
  });
  useEffect(() => {
    if (!openRequest) return;
    if (detailsProps.ref.current) detailsProps.ref.current.open = true;
    setFocusOnOpen(true);
    onOpened?.();
  }, [openRequest]);
  useTopLayer(panel, open);
  const place = usePanelPlace(detailsProps.ref, panel, open);
  const wasOpen = useRef(false);
  const positioned = place !== null;
  useLayoutEffect(() => {
    if (open && positioned)
      panel.current?.querySelector<HTMLInputElement>(".filter-menu-search")?.focus();
  }, [open, positioned]);
  useEffect(() => {
    if (open && focusOnOpen) {
      panel.current?.querySelector<HTMLInputElement>(".filter-menu-search")?.focus();
      setFocusOnOpen(false);
    }
    if (!open && wasOpen.current) {
      detailsProps.ref.current?.querySelector("summary")?.blur();
      onClosed?.();
    }
    wasOpen.current = open;
  }, [open, focusOnOpen]);
  const ids = useId();
  const [search, setSearch] = useState("");
  useEffect(() => {
    if (open) page?.typed?.(null, search.trim());
  }, [open, search]);
  const [active, setActive] = useState(0);
  // The field whose values show beside the menu, where they hang, and
  // whether the keys move through them.
  const [sub, setSub] = useState<{ field: Field; top: number; side: string } | null>(null);
  const [inSub, setInSub] = useState(-1);
  // The operator the open field's values are picked with.
  const [op, setOp] = useState<Op>("=");
  // An empty query has no box until "Write a query…" shows it.
  const [writing, setWriting] = useState(false);
  useEffect(() => {
    if (open) return;
    setSearch("");
    setActive(0);
    setSub(null);
    setInSub(-1);
    setOp("=");
    setWriting(false);
  }, [open]);
  useEffect(() => {
    if (writing) focusQuery();
  }, [writing]);

  const fields = useMemo(() => given ?? fieldsFor(inbox), [given, inbox]);
  const on = (text: string, key: string, value: string, with_: Op = "=") =>
    hasValue(text, key, value, with_, given);
  const toggle = (key: string, value: string, with_: Op = "=") =>
    toggleValue(query, key, value, with_, given);
  const words = search.trim().toLowerCase();
  // "Write a query…" only shows the box, which a query already shows below.
  const offerWrite = !query.trim() && !writing && !!footer;
  // The values the typed words match, found again only when the words or
  // the pull requests change, not as the pointer moves over the rows.
  const valueRows = useMemo(() => {
    if (!words) return [];
    const fits = (option: Option) =>
      option.value.toLowerCase().includes(words) || option.label.toLowerCase().includes(words);
    return fields
      .flatMap((field) =>
        valuesOf(field, entries, known)
          .filter(fits)
          .map((option) => ({ kind: "value" as const, field, option })),
      )
      .slice(0, 30);
  }, [words, fields, entries, known]);
  const rows: Row[] = !words
    ? [
        ...fields.map((field) => ({ kind: "field" as const, field })),
        ...(offerWrite ? [{ kind: "write" as const }] : []),
      ]
    : [
        ...fields
          .filter(
            (field) => field.label.toLowerCase().includes(words) || field.key.startsWith(words),
          )
          .map((field) => ({ kind: "field" as const, field })),
        ...valueRows,
        { kind: "add", text: search.trim() },
      ];
  // The menu offers the plain comparisons; the bar takes `>` and `<` too.
  const ops: Op[] = sub
    ? (sub.field.ops ?? (["=", "!="] as Op[])).filter((one) => one !== ">" && one !== "<")
    : [];
  const subField = sub?.field;
  const allValues = useMemo(
    () =>
      subField
        ? valuesOf(subField, entries, known).filter((one) => !subField.check?.(one.value, op))
        : [],
    [subField, entries, known, op],
  );
  // A long list has a box of its own, which keeps the field and operator.
  const longList = allValues.length > SUBMENU_VALUES;
  const [subSearch, setSubSearch] = useState("");
  useEffect(() => setSubSearch(""), [subField]);
  const subWords = longList ? subSearch.trim().toLowerCase() : "";
  const everyValue = useMemo(
    () =>
      subWords
        ? allValues.filter(
            (one) =>
              one.value.toLowerCase().includes(subWords) ||
              one.label.toLowerCase().includes(subWords),
          )
        : allValues,
    [allValues, subWords],
  );
  // Of a long list the first SUBMENU_VALUES show, with any the query requires;
  // the box above them narrows the rest.
  const values = useMemo(
    () =>
      subField && everyValue.length > SUBMENU_VALUES
        ? everyValue.filter(
            (one, index) =>
              index < SUBMENU_VALUES || hasValue(query, subField.key, one.value, op, given),
          )
        : everyValue,
    [everyValue, subField, query, op, given],
  );
  const hidden = everyValue.length - values.length;
  // Count matches belonging to this option, not the union of every selected
  // value of its field. Other fields still narrow the count. All of a list in
  // one go, found again only when the pull requests, query or list change.
  // Callers pass `kindOf` inline, so it is read through a ref rather than
  // made a dependency; their `entries` change whenever what it reads does.
  const kinds = useRef(kindOf);
  kinds.current = kindOf;
  const subCounts = useMemo(
    () =>
      subField && !given
        ? countValues(query, subField.key, values, entries, op, kinds.current)
        : null,
    [subField, values, query, entries, op, given],
  );
  const searchCounts = useMemo(() => {
    const counts = new Map<string, Map<string, number>>();
    if (given) return counts;
    for (const field of new Set(valueRows.map((row) => row.field)))
      counts.set(
        field.key,
        countValues(
          query,
          field.key,
          valueRows.filter((row) => row.field === field).map((row) => row.option),
          entries,
          "=",
          kinds.current,
        ),
      );
    return counts;
  }, [valueRows, query, entries, given]);
  const countText = (counts: Map<string, number> | null | undefined, option: Option) =>
    counts?.has(option.value) ? formatCount(counts.get(option.value)!) : null;
  // Added only when the query still reads with it.
  const addable = (text: string) =>
    !(page ? page.problem : (one: string) => queryProblem(one, inbox))(withText(query, text));

  const openSub = (field: Field, row: HTMLElement | null, keys: boolean, hover = false) => {
    const box = panel.current?.getBoundingClientRect();
    const side = !box
      ? "inside"
      : box.right + SUBMENU_WIDTH <= window.innerWidth
        ? "right"
        : box.left >= SUBMENU_WIDTH
          ? "left"
          : "inside";
    // In the list's place the values open only when asked for, not as the
    // pointer passes.
    if (hover && side === "inside") return;
    if (sub?.field !== field) setOp("=");
    setSub({ field, top: side === "inside" ? 0 : (row?.offsetTop ?? 0), side });
    setInSub(keys ? 0 : -1);
  };
  const pick = (row: Row, element: HTMLElement | null, keys: boolean) => {
    if (row.kind === "field") openSub(row.field, element, keys);
    else if (row.kind === "value") onChange(toggle(row.field.key, row.option.value));
    else if (row.kind === "add") {
      if (!addable(row.text)) return;
      onChange(withText(query, row.text));
      close();
    } else {
      setWriting(true);
      focusQuery();
    }
  };
  const rowElement = (index: number) =>
    panel.current?.querySelector<HTMLElement>(`[data-filter-row="${index}"]`) ?? null;

  const onKeyDown = (event: React.KeyboardEvent) => {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) return;
    const inValues = sub && inSub >= 0;
    const length = inValues ? values.length : rows.length;
    const move = (step: number) => {
      event.preventDefault();
      if (!length) return;
      if (inValues) setInSub((inSub + step + length) % length);
      else {
        setActive((active + step + length) % length);
        setSub(null);
      }
    };
    if (event.key === "ArrowDown") move(1);
    else if (event.key === "ArrowUp") move(-1);
    else if (event.key === "ArrowRight" && !inValues && rows[active]?.kind === "field") {
      event.preventDefault();
      pick(rows[active]!, rowElement(active), true);
    } else if (event.key === "ArrowLeft" && sub) {
      event.preventDefault();
      setSub(null);
      setInSub(-1);
    } else if (event.key === "Tab" && sub && ops.length > 1) {
      // Tab moves the open field's operator along: is, is not, at least…
      event.preventDefault();
      setOp(ops[(ops.indexOf(op) + (event.shiftKey ? ops.length - 1 : 1)) % ops.length]!);
    } else if (event.key === "Escape" && sub) {
      // Steps out of the values first; the next Escape closes the menu.
      event.preventDefault();
      setSub(null);
      setInSub(-1);
    } else if (event.key === "Enter") {
      event.preventDefault();
      const option = inValues ? values[inSub] : undefined;
      if (sub && option) onChange(toggle(sub.field.key, option.value, op));
      else if (rows[active]) pick(rows[active]!, rowElement(active), true);
    }
  };

  const valueList = sub ? (
    <div
      role="listbox"
      aria-label={sub.field.label}
      aria-multiselectable="true"
      className={`filter-menu-sub ${sub.side}`}
      style={sub.side === "inside" ? undefined : { top: sub.top }}
    >
      {sub.side === "inside" ? (
        <button
          type="button"
          className="filter-menu-row filter-menu-back"
          onClick={() => setSub(null)}
        >
          ← {sub.field.label}
        </button>
      ) : null}
      {longList ? (
        <input
          type="search"
          className="filter-menu-sub-search"
          aria-label={`Find a ${sub.field.label} value`}
          placeholder="Find…"
          value={subSearch}
          onChange={(event) => {
            setSubSearch(event.target.value);
            setInSub(event.target.value.trim() ? 0 : -1);
          }}
          onKeyDown={(event) => {
            // Left and right move the caret here; Escape steps back to the menu's box.
            if (event.key === "ArrowLeft" || event.key === "ArrowRight") return;
            onKeyDown(event);
            if (event.key === "Escape")
              panel.current?.querySelector<HTMLInputElement>(".filter-menu-search")?.focus();
          }}
        />
      ) : null}
      <div
        role="radiogroup"
        aria-label={`How ${sub.field.label} compares`}
        className="filter-menu-ops"
        hidden={ops.length < 2}
      >
        {ops.map((one) => (
          <button
            key={one}
            type="button"
            role="radio"
            aria-checked={one === op}
            className={one === op ? "filter-menu-op on" : "filter-menu-op"}
            onMouseDown={(event) => event.preventDefault()}
            onClick={() => setOp(one)}
          >
            {OP_LABELS[one]}
          </button>
        ))}
      </div>
      {values.map((option, index) => {
        const ticked = on(query, sub.field.key, option.value, op);
        return (
          <div
            key={option.value}
            id={`${ids}-value-${index}`}
            role="option"
            aria-selected={ticked}
            tabIndex={-1}
            className={index === inSub ? "filter-menu-row active" : "filter-menu-row"}
            onMouseEnter={() => setInSub(index)}
            onMouseDown={(event) => event.preventDefault()}
            onClick={() => onChange(toggle(sub.field.key, option.value, op))}
          >
            <span className="filter-menu-tick">{ticked ? <CheckIcon size={13} /> : null}</span>
            <span className="filter-menu-label">{option.label}</span>
            {option.label !== option.value ? (
              <code className="filter-menu-key">{option.value}</code>
            ) : null}
            <span className="filter-menu-count">{countText(subCounts, option)}</span>
          </div>
        );
      })}
      {values.length === 0 ? <p className="filter-menu-empty">Nothing to pick yet.</p> : null}
      {hidden > 0 ? (
        <p className="filter-menu-empty">
          {hidden} more: type in the box above to narrow the list.
        </p>
      ) : null}
    </div>
  ) : null;

  return (
    <details
      {...detailsProps}
      className="filter-menu"
      onKeyDownCapture={(event) => {
        if (
          !open ||
          event.key.toLowerCase() !== "c" ||
          !(event.metaKey || event.ctrlKey) ||
          event.altKey ||
          event.shiftKey ||
          event.nativeEvent.isComposing
        )
          return;
        event.preventDefault();
        event.stopPropagation();
        const clear = panel.current?.querySelector<HTMLButtonElement>(".filter-bar-text-button");
        if (clear) clear.click();
        else onChange("");
        setSearch("");
        setActive(0);
        setSub(null);
        setInSub(-1);
        panel.current?.querySelector<HTMLInputElement>(".filter-menu-search")?.focus();
      }}
      // Tab past its last control (or before its first) leaves the menu,
      // which then closes, as a pointer elsewhere does.
      onBlur={(event) => {
        const next = event.relatedTarget as Node | null;
        if (next && !event.currentTarget.contains(next)) close();
      }}
    >
      <summary
        // A labelled button is named by its words.
        aria-label={label ? undefined : lit ? "Filter, in force" : "Filter"}
        title={`${lit ? `Filter: ${query}` : "Filter"}${slashOpens ? " (/)" : ""}`}
        aria-keyshortcuts={slashOpens ? "/" : undefined}
        className={
          label
            ? "filter-menu-lead"
            : lit
              ? "local-icon-button filter-menu-button on"
              : "local-icon-button filter-menu-button"
        }
        onClick={(event) => {
          event.preventDefault();
          if (detailsProps.ref.current) detailsProps.ref.current.open = !open;
          detailsProps.onToggle();
        }}
      >
        {label ? <PlusIcon size={12} /> : <FilterIcon size={16} />}
        {label}
        <kbd aria-hidden="true" className="key-hint">
          /
        </kbd>
        {lit && !label ? <span aria-hidden="true" className="filter-menu-dot" /> : null}
      </summary>
      {/* Drawn only while open: a closed menu's controls are no Tab stops. */}
      {open ? (
        <div
          ref={panel}
          className="filter-menu-panel"
          style={place ? { top: place.top, left: place.left } : { visibility: "hidden" }}
        >
          <input
            type="text"
            role="combobox"
            aria-label="Add filter"
            aria-expanded="true"
            aria-controls={`${ids}-rows`}
            aria-activedescendant={
              sub && inSub >= 0 ? `${ids}-value-${inSub}` : `${ids}-row-${active}`
            }
            autoComplete="off"
            spellCheck={false}
            // biome-ignore lint/a11y/noAutofocus: the menu opens to be typed in, as Linear's does
            autoFocus
            placeholder="Add filter…"
            value={search}
            onChange={(event) => {
              setSearch(event.target.value);
              setActive(0);
              setSub(null);
            }}
            onKeyDown={onKeyDown}
            className="filter-menu-search"
          />
          {sub?.side === "inside" ? (
            valueList
          ) : (
            <div
              id={`${ids}-rows`}
              role="listbox"
              aria-label="Filters"
              className="filter-menu-rows"
            >
              {rows.map((row, index) => {
                const key =
                  row.kind === "field"
                    ? `field:${row.field.key}`
                    : row.kind === "value"
                      ? `value:${row.field.key}:${row.option.value}`
                      : row.kind;
                const className = [
                  "filter-menu-row",
                  index === active ? "active" : "",
                  row.kind === "write" ? "filter-menu-write" : "",
                  row.kind === "add" && !addable(row.text) ? "disabled" : "",
                ]
                  .filter(Boolean)
                  .join(" ");
                return (
                  <div
                    key={key}
                    id={`${ids}-row-${index}`}
                    data-filter-row={index}
                    role="option"
                    aria-selected={index === active}
                    aria-haspopup={row.kind === "field" ? "listbox" : undefined}
                    aria-expanded={row.kind === "field" ? sub?.field === row.field : undefined}
                    tabIndex={-1}
                    className={className}
                    onMouseEnter={(event) => {
                      setActive(index);
                      if (row.kind === "field")
                        openSub(row.field, event.currentTarget, false, true);
                      else setSub(null);
                    }}
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={(event) => pick(row, event.currentTarget, false)}
                  >
                    {row.kind === "field" ? (
                      <>
                        <span className="filter-menu-label">{row.field.label}</span>
                        <code className="filter-menu-key">{row.field.key}</code>
                        <ChevronRightIcon size={12} className="filter-menu-chevron" />
                      </>
                    ) : row.kind === "value" ? (
                      <>
                        <span className="filter-menu-tick">
                          {on(query, row.field.key, row.option.value) ? (
                            <CheckIcon size={13} />
                          ) : null}
                        </span>
                        <span className="filter-menu-label">
                          {row.field.label}: {row.option.label}
                        </span>
                        <span className="filter-menu-count">
                          {countText(searchCounts.get(row.field.key), row.option)}
                        </span>
                      </>
                    ) : row.kind === "add" ? (
                      <span className="filter-menu-label">
                        {row.text.includes(":")
                          ? "Add "
                          : given
                            ? "Containing "
                            : "Titles containing "}
                        <q>{row.text}</q>
                      </span>
                    ) : (
                      <span className="filter-menu-label">Write a query…</span>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          {sub && sub.side !== "inside" ? valueList : null}
          {footer ? (
            <div className="filter-menu-query">
              <WritingQuery.Provider value={writing}>{footer}</WritingQuery.Provider>
            </div>
          ) : null}
        </div>
      ) : null}
    </details>
  );
}

/** The query as text, GitHub's way: it suggests fields, their values and
 *  the operators as it is typed, and applies each edit that reads (a moment
 *  after the last key). An edit that does not read says why and leaves the
 *  last filter in force. */
export function FilterBar({
  query,
  onChange,
  entries,
  inbox = false,
  actions,
  menu,
  clearable = true,
  placeholder,
  page,
  known,
}: {
  query: string;
  onChange: (next: string) => void;
  /** The page's pull requests before its filter, whose values are offered. */
  entries: Entry[];
  /** More values to offer than `entries` hold, as every repository. */
  known?: Known;
  /** An inbox's page: `waiting` is suggested too. */
  inbox?: boolean;
  /** Saving the filter, at the end of the bar. */
  actions?: ReactNode;
  /** The filter menu's button, quietly in the bar before Clear. */
  menu?: ReactNode;
  /** A Clear button empties the query; an inbox's pages leave it to the
   *  tokens' × and the menu's Command+C. */
  clearable?: boolean;
  /** Another page's filter, in place of the pull requests'. */
  page?: PageFilter;
  /** What an empty box says. With it the box always shows, even empty. */
  placeholder?: string;
}) {
  const id = useId();
  const writing = useContext(WritingQuery);
  const input = useRef<HTMLTextAreaElement>(null);
  // The box grows with the query, which wraps rather than scrolling sideways.
  const [text, setText] = useState(query);
  // Away from the box, the query it holds shows its terms as tokens, each
  // removed by its ×; the box, under them, takes a click and shows the text.
  const [focused, setFocused] = useState(false);
  const fields = page?.fields;
  const terms = !focused && tidyQuery(text) === query && query ? queryTerms(query, fields) : [];
  const tokens = terms.length > 0;
  useLayoutEffect(() => {
    const box = input.current;
    if (!box) return;
    if (tokens) {
      // It lies under the tokens, as tall as they are.
      box.style.height = "";
      return;
    }
    box.style.height = "auto";
    box.style.height = `${box.scrollHeight}px`;
  });
  const [caret, setCaret] = useState(query.length);
  // The value being typed, for a page that reads a field's values by prefix.
  useEffect(() => {
    const at = /(?:^|[\s(])-?([A-Za-z][A-Za-z-]*)(?:!=|=|:)(?:[^\s,]*,)*"?([^\s,"]*)$/.exec(
      text.slice(0, caret),
    );
    if (at) page?.typed?.(at[1]!.toLowerCase(), at[2]!);
  }, [text, caret]);
  const [state, setState] = useState<ComboboxState>(CLOSED);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  // The filter can change from outside (the menu, Clear, another window); the
  // text follows unless it already says the same.
  useEffect(() => {
    if (tidyQuery(text) !== query) setText(query);
  }, [query]);
  // An edit still waiting for its moment goes out when the bar goes.
  const pending = useRef<(() => void) | null>(null);
  useEffect(
    () => () => {
      clearTimeout(timer.current);
      pending.current?.();
    },
    [],
  );

  const problem = (one: string) => (page ? page.problem(one) : queryProblem(one, inbox));
  const error = problem(text);
  const at = state.open ? suggest(text, caret, entries, inbox, page?.fields, !page, known) : [];
  // The caret right after a whole filter (as on focus, which puts it at the
  // end): what may come next, as if a space were typed, the space with it.
  const ahead =
    state.open && at.length === 0 && caret === text.length && /\S$/.test(text) && !error;
  const options = (
    ahead ? suggest(`${text} `, caret + 1, entries, inbox, page?.fields, !page, known) : at
  ).slice(0, 12);
  const list = useRef<HTMLDivElement>(null);
  useTopLayer(list, options.length > 0);
  const apply = (next: string, now = false) => {
    clearTimeout(timer.current);
    pending.current = null;
    const tidy = tidyQuery(next);
    if (tidy === query || problem(tidy)) return;
    const send = () => {
      pending.current = null;
      onChange(tidy);
    };
    if (now) send();
    else {
      pending.current = send;
      timer.current = setTimeout(send, 250);
    }
  };
  const edit = (next: string, at: number, open = true) => {
    setText(next);
    setCaret(at);
    setState(open ? { open: true, active: -1 } : CLOSED);
    apply(next);
  };
  const take = (index: number) => {
    const option = options[index];
    if (!option) return;
    edit(option.query, option.caret, true);
    requestAnimationFrame(() => input.current?.setSelectionRange(option.caret, option.caret));
  };
  // Tab takes the highlighted suggestion, or the first while a word is being
  // typed (its index here, 0 for none); otherwise it moves on.
  const tabTakes =
    state.active >= 0 && options[state.active]
      ? state.active + 1
      : // What comes next is offered, not taken: Tab moves on from a whole filter.
        !ahead && options.length > 0 && /[^\s()]$/.test(text.slice(0, caret))
        ? 1
        : 0;

  if (!writing && placeholder === undefined && !query.trim() && !text.trim())
    return actions ? <div className="filter-bar-actions">{actions}</div> : null;

  return (
    <div className="filter-bar">
      <div role="search" className="filter-bar-field">
        <label htmlFor={id} className="sr-only">
          {page?.label ?? "Filter pull requests"}
        </label>
        {tokens ? (
          <div className="filter-bar-tokens">
            {terms.map((term, index) => (
              <Fragment key={term.start}>
                <span aria-hidden="true">
                  {query.slice(index === 0 ? 0 : terms[index - 1]!.end, term.start)}
                </span>
                <span className="filter-token" title={term.label}>
                  <span aria-hidden="true">{query.slice(term.start, term.end)}</span>
                  <button
                    type="button"
                    className="filter-token-remove"
                    aria-label={`Remove ${term.label}`}
                    // The box stays as it is: no focus moves to it first.
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={() => {
                      const next = withoutTerm(query, term.start, fields);
                      setText(next);
                      setCaret(next.length);
                      apply(next, true);
                    }}
                  >
                    <CloseIcon size={12} />
                  </button>
                </span>
              </Fragment>
            ))}
            <span aria-hidden="true">{query.slice(terms[terms.length - 1]!.end)}</span>
          </div>
        ) : null}
        <textarea
          ref={input}
          rows={1}
          id={id}
          role="combobox"
          aria-autocomplete="list"
          aria-expanded={options.length > 0}
          aria-controls={`${id}-list`}
          aria-activedescendant={state.active >= 0 ? `${id}-option-${state.active}` : undefined}
          aria-invalid={error ? true : undefined}
          data-own-tab={tabTakes ? "" : undefined}
          aria-describedby={error ? `${id}-error` : undefined}
          autoComplete="off"
          spellCheck={false}
          placeholder={placeholder}
          value={text}
          onChange={(event) =>
            edit(event.target.value, event.target.selectionStart ?? event.target.value.length)
          }
          onSelect={(event) => {
            const at = event.currentTarget.selectionStart ?? 0;
            if (at === caret) return;
            // The highlight belonged to the suggestions at the old caret.
            setCaret(at);
            setState((now) => ({ ...now, active: -1 }));
          }}
          // Clicked through the tokens, whose places differ from the text's:
          // the caret goes to the end, at once, before any key is typed.
          onMouseDown={
            tokens
              ? (event) => {
                  event.preventDefault();
                  const box = event.currentTarget;
                  box.focus();
                  box.setSelectionRange(box.value.length, box.value.length);
                }
              : undefined
          }
          onFocus={() => {
            setState({ open: true, active: -1 });
            setFocused(true);
          }}
          onBlur={() => {
            setState(CLOSED);
            setFocused(false);
            apply(text, true);
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) return;
            if (event.key === "Tab" && !event.shiftKey && tabTakes) {
              event.preventDefault();
              take(tabTakes - 1);
              return;
            }
            const result = comboboxKey(state, event.key, options.length);
            // Escape with the list closed is not the box's: a menu around it closes.
            if (result.handled && result.action !== "clear") event.preventDefault();
            setState(result.state);
            if (result.action === "select") take(state.active);
            else if (result.action === "commit") apply(text, true);
            else if (result.action === "clear") input.current?.blur();
          }}
          className={tokens ? "filter-bar-input filter-bar-input-under" : "filter-bar-input"}
        />
        <div
          ref={list}
          id={`${id}-list`}
          role="listbox"
          aria-label="Suggestions"
          hidden={options.length === 0}
          className="filter-bar-suggestions"
        >
          {options.map((option, index) => (
            <div
              key={`${option.label}:${index}`}
              id={`${id}-option-${index}`}
              role="option"
              aria-selected={index === state.active}
              tabIndex={-1}
              // Taken on press, before the box's blur would close the list.
              onMouseDown={(event) => {
                event.preventDefault();
                take(index);
              }}
              className={index === state.active ? "filter-menu-row active" : "filter-menu-row"}
            >
              <code className="filter-menu-label">{option.label}</code>
              {option.detail ? <span className="filter-menu-count">{option.detail}</span> : null}
            </div>
          ))}
        </div>
      </div>
      <div className="filter-bar-actions">
        {menu}
        {clearable ? (
          <button
            type="button"
            className="filter-bar-text-button"
            aria-keyshortcuts={`${MAC ? "Meta" : "Control"}+c`}
            onClick={() => {
              edit("", 0, false);
              apply("", true);
            }}
          >
            Clear
            <kbd aria-hidden="true" className="key-hint">
              {COMMAND}C
            </kbd>
          </button>
        ) : null}
        {actions}
      </div>
      {error && text.trim() ? (
        <p id={`${id}-error`} className="filter-bar-error" role="status">
          Not applied: {error}
        </p>
      ) : null}
    </div>
  );
}

export type SaveOption = { label: string; onSelect: () => void };

/** Saving the filter, as GitHub's merge button: the first option is the
 *  button, and the arrow beside it opens the rest. Nothing shows without an
 *  option, and a single one is a plain button. */
export function SaveButton({ options }: { options: SaveOption[] }) {
  const { detailsProps, close, open } = useDisclosure();
  const menuFocus = useMenuFocus(open, close);
  const [first, ...rest] = options;
  if (!first) return null;
  return (
    <div className="filter-save">
      <button
        type="button"
        className={`${SMALL_PRIMARY} filter-save-main`}
        // Taken on click, after the query's box has given up its last edit.
        onClick={first.onSelect}
      >
        {first.label}
        {first.label === "Create inbox" ? (
          <kbd aria-hidden="true" className="key-hint">
            {COMMAND}↵
          </kbd>
        ) : null}
      </button>
      {rest.length ? (
        <details {...detailsProps} className="filter-save-more">
          <summary aria-label="More ways to save" className={`${SMALL_PRIMARY} filter-save-arrow`}>
            <ChevronDownIcon size={12} />
          </summary>
          {open ? (
            <div role="menu" className="filter-save-menu" {...menuFocus}>
              {rest.map((option) => (
                <button
                  key={option.label}
                  type="button"
                  role="menuitem"
                  className="filter-menu-row"
                  onClick={() => {
                    close();
                    option.onSelect();
                  }}
                >
                  {option.label}
                  {option.label === "Create inbox" ? (
                    <span aria-hidden="true" className="key-hint filter-menu-key">
                      {COMMAND}↵
                    </span>
                  ) : null}
                </button>
              ))}
            </div>
          ) : null}
        </details>
      ) : null}
    </div>
  );
}

/** Why the page's filter could not be saved, with Retry. */
export function FilterSaveError({ error, retry }: { error: string; retry: () => Promise<void> }) {
  return error ? (
    <p role="alert" className="upnext-filter-error">
      {error}
      <RetryButton onClick={retry} />
    </p>
  ) : null;
}
