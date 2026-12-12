import { useState } from "react";
import { type Column, Table } from "@baum/viewer/components/table";
import { InlineMarkdown } from "@baum/viewer/components/markdown";
import { Toggle } from "@baum/viewer/components/ui";
import type { TableCell, TableData } from "../model";
import { Text } from "./common";
import { ChevronDownIcon } from "@baum/viewer/components/icons";
import "../table.css";

/** A cell's text, whether or not it changed. */
const cellText = (cell: TableCell | undefined) =>
  cell === undefined ? "" : typeof cell === "string" ? cell : cell.text;

/** A short value read as a quantity: a number, with an optional unit
 *  ("65,535 bytes", "250 milliseconds", "1,000 req/s", "$2.00", "≤ 5%"). */
const QUANTITY = /^[~≈<>≤≥±+\-−]?\s?[$€£]?\d[\d,._]*(\s?[%A-Za-z/]{1,16})?$/;
const isQuantity = (text: string) => text.length <= 28 && QUANTITY.test(text);
/** A cell that stands for no value, which a number column may hold. */
const PLACEHOLDER = /^(?:[-–—−]|n\/?a|tbd|none)$/i;

/** How a column draws its cells: `label` (the first column, naming each
 *  row), `quantity` (every cell a number, right-aligned in tabular figures),
 *  `chips` (a few short values repeated down the column, each tinted with
 *  its own colour) or plain text. */
type ColumnKind =
  | { kind: "label" | "quantity" | "text" }
  | { kind: "chips"; tints: Map<string, number> };

/** How many tints a table has. Its columns share them, so no two values in
 *  one table have the same colour. */
const CHIP_TINTS = 4;

/** A column's distinct values, in order of first row, when they are a few
 *  short values repeated down it; otherwise null. */
function repeatedValues(texts: string[]): string[] | null {
  const values = [...new Set(texts)];
  return texts.length >= 4 &&
    values.length >= 2 &&
    values.length <= CHIP_TINTS &&
    values.length < texts.length &&
    values.every((value) => value.length <= 24)
    ? values
    : null;
}

/** How each column draws its cells. Tints are given across the table, in
 *  column order, so a value has one colour wherever it is. A table whose
 *  columns share a value (outcomes compared across cases) has no tints: the
 *  colours mean nothing there but would read as good and bad. */
function kindsOf(data: TableData): ColumnKind[] {
  const texts = data.columns.map((_, position) =>
    data.rows.map((row) => cellText(row[position]).trim()).filter(Boolean),
  );
  const kinds: (ColumnKind | { kind: "repeated"; values: string[] })[] = texts.map(
    (column, position) => {
      if (position === 0 && data.columns.length > 1) return { kind: "label" };
      if (column.length === 0) return { kind: "text" };
      const numbers = column.filter((text) => !PLACEHOLDER.test(text));
      if (numbers.length > 0 && numbers.every(isQuantity)) return { kind: "quantity" };
      const values = repeatedValues(column);
      return values ? { kind: "repeated", values } : { kind: "text" };
    },
  );
  // The column each value was first seen in, to spot one in two columns.
  const columnOf = new Map<string, number>();
  let shared = false;
  texts.forEach((column, position) => {
    if (kinds[position]?.kind === "label") return;
    for (const text of column) {
      const first = columnOf.get(text);
      if (first === undefined) columnOf.set(text, position);
      else if (first !== position) shared = true;
    }
  });
  const tints = new Map<string, number>();
  return kinds.map((kind) => {
    if (kind.kind !== "repeated") return kind;
    if (shared || tints.size + kind.values.length > CHIP_TINTS) return { kind: "text" };
    for (const value of kind.values) tints.set(value, tints.size);
    return { kind: "chips", tints };
  });
}

/** A repeated value, tinted so it reads apart from the column's other
 *  values. */
function Chip({ text, tint }: { text: string; tint: number }) {
  return (
    <span
      className="table-tint rounded-sm px-1 py-px box-decoration-clone text-primary"
      data-tint={tint}
    >
      <InlineMarkdown>{text}</InlineMarkdown>
    </span>
  );
}

function previous(cell: TableCell | undefined) {
  return typeof cell === "object" && cell.was !== cell.text ? cell.was : undefined;
}
const same = (a: TableCell | undefined, b: TableCell | undefined) =>
  cellText(a) === cellText(b) && previous(a) === previous(b);

type Row = { at: number; labels: TableCell[]; cells: TableCell[]; changed: boolean };

/** Only adjacent rows with exactly the same answers can share one row. Include
 * previous values in every comparison so two different changes stay separate. */
export function groupRows(data: TableData) {
  const rows: Row[] = [];
  const groups: Row[] = [];
  const history: string[] = [];
  for (const [at, cells] of data.rows.entries()) {
    const changes = cells.map(previous).filter((was) => was !== undefined);
    history.push(...changes);
    const row: Row = { at, labels: [cells[0] ?? ""], cells, changed: changes.length !== 0 };
    rows.push(row);
    const last = groups.at(-1);
    if (
      last &&
      cells.length > 1 &&
      cells.length === last.cells.length &&
      cells.every((cell, i) => !i || same(cell, last.cells[i])) &&
      previous(cells[0]) === undefined &&
      previous(last.cells[0]) === undefined
    ) {
      last.labels.push(cells[0] ?? "");
    } else groups.push({ ...row, labels: [...row.labels] });
  }
  // Keep at least one column of answers. The first column always names the row.
  const shared = data.columns.flatMap((_, i) =>
    i &&
    rows.length > 2 &&
    cellText(data.rows[0]?.[i]) &&
    rows.every((r) => same(r.cells[i], data.rows[0]?.[i]))
      ? [i]
      : [],
  );
  return {
    rows,
    groups,
    shared: shared.length < data.columns.length - 1 ? shared : [],
    was: repeated(history),
    prior: data.columns.map((_, i) =>
      repeated(
        groups.flatMap((row) => {
          const value = previous(row.cells[i]);
          return value === undefined ? [] : [value];
        }),
      ),
    ),
  };
}

// Three identical annotations interrupt a scan. Keep the earlier value
// beside the column label and leave a marker on each cell it applies to.
function repeated(values: string[]) {
  return values.length >= 3 && values[0]?.trim() && values.every((value) => value === values[0])
    ? values[0]
    : undefined;
}

/** A long row should be readable without tracing five columns across the
 * screen. Both selectors keep the full row name visible, even when it wraps. */
function Pair({ data, initial }: { data: TableData; initial: number }) {
  const [left, chooseLeft] = useState(0);
  const [right, chooseRight] = useState(initial);
  const pick = (index: number, other: number, choose: (i: number) => void, label: string) => (
    <label className="pair-pick">
      <select
        aria-label={label}
        value={index}
        onChange={(event) => choose(Number(event.target.value))}
      >
        {data.rows.map((row, i) => (
          <option key={i} value={i} disabled={i === other}>
            {cellText(row[0])}
          </option>
        ))}
      </select>
      <span className="pair-name">
        <Cell cell={data.rows[index]?.[0] ?? ""} />
      </span>
      <ChevronDownIcon aria-hidden="true" className="size-4 flex-none" />
    </label>
  );
  return (
    <div className="pair">
      <div className="pair-line pair-heading">
        <span>
          <Text>{data.columns[0] ?? ""}</Text>
        </span>
        {pick(left, right, chooseLeft, "First row")}
        {pick(right, left, chooseRight, "Second row")}
      </div>
      {data.columns.slice(1).map((field, i) => {
        const a = data.rows[left]?.[i + 1] ?? "";
        const b = data.rows[right]?.[i + 1] ?? "";
        return (
          <div key={i} className="pair-line">
            <span>
              <Text>{field}</Text>
            </span>
            {same(a, b) ? (
              <div className="pair-same">
                <span>Both</span>
                <Cell cell={a} />
              </div>
            ) : (
              <>
                <div>
                  <span className="sr-only">{cellText(data.rows[left]?.[0])} </span>
                  <Cell cell={a} />
                </div>
                <div>
                  <span className="sr-only">{cellText(data.rows[right]?.[0])} </span>
                  <Cell cell={b} />
                </div>
              </>
            )}
          </div>
        );
      })}
    </div>
  );
}

function Value({ value }: { value: string }) {
  return /\S{19}/.test(value) ? (
    <span className="wrap-anywhere">
      <Text>{value}</Text>
    </span>
  ) : (
    <Text>{value}</Text>
  );
}

function Cell({ cell, kind, was }: { cell: TableCell; kind?: ColumnKind; was?: string }) {
  const text = cellText(cell);
  const old = previous(cell);
  if (old === undefined) {
    const tint = kind?.kind === "chips" ? kind.tints.get(text.trim()) : undefined;
    return tint === undefined ? <Value value={text} /> : <Chip text={text} tint={tint} />;
  }
  return (
    <span className="matrix-change" data-changed="" title={old === was ? "Was " + old : undefined}>
      <strong>
        <span className="sr-only">Now </span>
        <Value value={text} />
      </strong>
      <span className={old === was ? "sr-only" : "matrix-was"}>
        <span className="matrix-before">Before</span> <Value value={old} />
      </span>
    </span>
  );
}

function Labels({ row }: { row: Row }) {
  if (row.labels.length === 1) return <Value value={cellText(row.labels[0])} />;
  return (
    <ul className="matrix-labels">
      {row.labels.map((label, i) => (
        <li key={i}>
          <Value value={cellText(label)} />
        </li>
      ))}
    </ul>
  );
}

// Keep dense comparison tables to a scan. Short cells need less vertical space.
function firstPage(rows: Row[], columns: number[], prior: (string | undefined)[]) {
  if (rows.length <= 8 && columns.length <= 4 && prior.some(Boolean)) return rows.length;
  let lines = 0;
  for (const [at, row] of rows.entries()) {
    const longest = Math.max(
      ...columns.map(
        (i) =>
          cellText(row.cells[i]).length + (prior[i] ? 0 : (previous(row.cells[i])?.length ?? 0)),
      ),
    );
    lines += Math.max(row.labels.length, Math.ceil((longest * columns.length) / 86)) + 1;
    if ((at >= 4 && lines > 19) || at >= 8) return rows.length - at >= 2 ? at : rows.length;
  }
  return rows.length;
}

export function Matrix({ data }: { data: TableData }) {
  const [full, setFull] = useState(false);
  const [more, setMore] = useState(false);
  const [focused, setFocused] = useState(false);
  const { rows, groups, shared, was, prior } = groupRows(data);
  const [compare, pair] = useState(false);
  const labels = rows.map((row) => cellText(row.cells[0]).trim());
  const canCompare =
    rows.length >= 3 &&
    data.columns.length >= 3 &&
    labels.every(Boolean) &&
    new Set(labels).size === rows.length;
  const kinds = kindsOf(data);
  const history = full ? undefined : was;
  const label = data.columns.length > 1;
  const compact =
    groups.length < rows.length || shared.length > 0 || was !== undefined || prior.some(Boolean);
  const filtered = (full ? rows : groups).filter((row) => !focused || row.changed);
  const count = rows.filter((r) => r.changed).length;
  const canFocus = count > 0 && count < rows.length;
  const indexes = data.columns.flatMap((_, i) => (!full && shared.includes(i) ? [] : [i]));
  const before = prior.map((value) => (full ? undefined : (history ?? value)));
  const limit = firstPage(filtered, indexes, before);
  const rest = filtered.slice(limit);
  const hidden = rest.reduce((n, r) => n + r.labels.length, 0);
  const changes = rest.reduce((n, r) => n + (r.changed ? r.labels.length : 0), 0);
  const columns: Column<Row>[] = indexes.map((i) => {
    const kind = kinds[i];
    return {
      key: String(i),
      header: (
        <>
          <Text>{data.columns[i] ?? ""}</Text>
          {before[i] && !history && (
            <span className="matrix-baseline">
              Changes from <Text>{before[i]}</Text>
            </span>
          )}
        </>
      ),
      align: kind?.kind === "quantity" ? "right" : undefined,
      className:
        kind?.kind === "label"
          ? "matrix-label"
          : kind?.kind === "quantity"
            ? "matrix-quantity"
            : undefined,
      cell: (row) =>
        i === 0 && label && previous(row.cells[0]) === undefined ? (
          <Labels row={row} />
        ) : (
          <Cell cell={row.cells[i] ?? ""} kind={kind} was={before[i]} />
        ),
    };
  });
  return (
    <div className="viz matrix">
      {compact || canFocus || canCompare ? (
        <div className="viz-actions matrix-actions">
          {!compare && count > 0 ? (
            <span className="matrix-key">
              <span aria-hidden="true" />
              {history !== undefined ? (
                <>
                  <span>
                    Changes from “<Text>{history}</Text>”
                  </span>
                </>
              ) : count === 1 ? (
                "1 changed row"
              ) : (
                count + " changed rows"
              )}
            </span>
          ) : null}

          <div className="matrix-controls">
            {canCompare ? (
              <button
                type="button"
                className="viz-link"
                aria-pressed={compare}
                onClick={() => pair(!compare)}
              >
                {compare ? (
                  <>
                    <span aria-hidden="true">←</span> Back to table
                  </>
                ) : (
                  <>
                    <svg
                      className="size-4"
                      aria-hidden="true"
                      viewBox="0 0 16 16"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.3"
                    >
                      <rect x="1.5" y="2.5" height="11" width="5" rx="1" />
                      <rect x="9.5" y="2.5" height="11" width="5" rx="1" />
                    </svg>
                    Compare rows
                  </>
                )}
              </button>
            ) : null}
            {!compare ? (
              <>
                {compact ? (
                  <button
                    type="button"
                    className="viz-link"
                    aria-pressed={full}
                    onClick={() => {
                      setFull(!full);
                      setFocused(false);
                    }}
                  >
                    {full ? "Group repeats" : "Full table"}
                  </button>
                ) : null}
                {canFocus ? (
                  <Toggle checked={focused} onChange={setFocused} className="text-xs">
                    Show only changes
                  </Toggle>
                ) : null}
              </>
            ) : null}
          </div>
        </div>
      ) : null}
      {compare ? (
        <Pair data={data} initial={groups[1]?.at ?? 1} />
      ) : (
        <>
          <Table
            columns={columns}
            rows={full || more || focused ? filtered : filtered.slice(0, limit)}
            rowKey={(row) => String(row.at)}
            minWidth={0}
            density="compact"
            framed={false}
          />
          {!full && !focused && hidden > 0 ? (
            <button
              type="button"
              className="viz-link matrix-more"
              aria-expanded={more}
              onClick={() => setMore(!more)}
            >
              {more
                ? "Show fewer rows"
                : "Show " + hidden + " more rows" + (changes ? " · " + changes + " changed" : "")}
            </button>
          ) : null}
          {!full && shared.length ? (
            <div className="matrix-shared">
              <span className="viz-kicker">All {data.rows.length} rows</span>
              <dl>
                {shared.map((i) => (
                  <div key={i}>
                    <dt>
                      <Text>{data.columns[i] ?? ""}</Text>
                    </dt>
                    <dd>
                      <Cell cell={data.rows[0]?.[i] ?? ""} was={history} />
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}
