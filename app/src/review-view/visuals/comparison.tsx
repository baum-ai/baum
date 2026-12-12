import { useState, type CSSProperties } from "react";

import { Badge, Toggle } from "@baum/viewer/components/ui";
import type { ColumnItem, ColumnsData } from "../model";
import { toneOf, type Tone } from "../document";
import { Mark, Text } from "./common";
import "./comparison.css";

/** Text as lists compare it: the same words, whatever their case and
 *  spacing, are the same. */
const sameKey = (text: string) => text.trim().replace(/\s+/g, " ").toLowerCase();

/** The titles more than one column lists: what the columns have in common,
 *  so the items around them are what tells the columns apart. */
export function sharedTitles(data: ColumnsData): Set<string> {
  const seen = new Map<string, number>();
  for (const column of data.columns)
    for (const key of new Set((column.items ?? []).map((item) => sameKey(item.title))))
      seen.set(key, (seen.get(key) ?? 0) + 1);
  return new Set([...seen].filter(([, columns]) => columns > 1).map(([key]) => key));
}

/** Whether an arrow goes from one column to the next: from a muted column
 *  (how it was, or what is left alone) to a new or good one (what it is
 *  now). */
const leadsTo = (from: Tone, to: Tone) => from === "muted" && (to === "new" || to === "good");

export function ColumnsDiagram({ data }: { data: ColumnsData }) {
  return data.rows ? <ComparedColumns data={data} rows={data.rows} /> : <ColumnLists data={data} />;
}

type Column = ColumnsData["columns"][number];
function Heading({ column, count, arrow }: { column: Column; count?: number; arrow?: boolean }) {
  const tone = toneOf(column.tone);
  return (
    <h4 className="compare-heading" data-tone={tone}>
      <Text>{column.label}</Text>
      {count !== undefined ? (
        <Badge size="compact">
          {count}
          <span className="sr-only"> {count === 1 ? "item" : "items"}</span>
        </Badge>
      ) : null}
      {tone !== "muted" && tone !== "new" ? <Mark tone={tone} /> : null}
      {arrow ? (
        <span className="compare-heading-arrow" aria-hidden="true">
          →
        </span>
      ) : null}
    </h4>
  );
}

function dimensions(data: ColumnsData, rows?: number) {
  return { "--compare-count": data.columns.length, "--compare-rows": rows } as CSSProperties;
}

function ColumnLists({ data }: { data: ColumnsData }) {
  const tones = data.columns.map((c) => toneOf(c.tone));
  const shared = sharedTitles(data);
  const arrows = tones.map((t, i) => i + 1 < tones.length && leadsTo(t, tones[i + 1]!));
  const size = data.columns[0]?.items?.length;
  // Old reviews can put Before and After in separate lists. Start equally
  // long lists on the same baselines, without inferring a change between items.
  const align = size && arrows.some(Boolean) && data.columns.every((c) => c.items?.length === size);
  return (
    <div className="viz compare">
      <div
        className="compare-lists"
        data-align={align || undefined}
        data-many={tones.length > 2 || undefined}
        style={dimensions(data, size)}
      >
        {data.columns.map((column, i) => {
          const items = column.items ?? [];
          const note = items[0]?.note;
          const sharedNote =
            !align && items.length >= 3 && note && items.every((item) => item.note === note);
          return (
            <section
              key={i}
              aria-label={column.label}
              data-tone={tones[i]}
              className="compare-list"
            >
              <Heading column={column} count={align ? undefined : items.length} arrow={arrows[i]} />
              <ul>
                {sharedNote ? (
                  <li className="compare-shared">
                    <Text>{note}</Text>
                  </li>
                ) : null}
                {items.map((item, j) => (
                  <li key={j} data-same={shared.has(sameKey(item.title)) || undefined}>
                    <div className="compare-title">
                      <Text>{item.title}</Text>
                    </div>
                    {!sharedNote && item.note ? (
                      <div className="compare-note">
                        <Text>{item.note}</Text>
                      </div>
                    ) : null}
                  </li>
                ))}
              </ul>
            </section>
          );
        })}
      </div>
      {shared.size ? (
        <div className="compare-key">
          <span aria-hidden="true">=</span> also in another column
        </div>
      ) : null}
    </div>
  );
}

type Piece = { tokens: string[]; mark?: "added" | "removed" };

const PIECES = /`[^`]*`|\s+|[^\s`]+|`/g;

/** Two texts split into pieces, with the words one has and the other lacks
 *  marked (by their longest run in common); unmarked when they share no
 *  word, where marking every word would say nothing. */
export function wordDiff(was: string, now: string): { was: Piece[]; now: Piece[] } {
  const split = (text: string) => text.match(PIECES) ?? [];
  const [a, b] = [split(was), split(now)];
  const words = (pieces: string[]) =>
    pieces.flatMap((piece, at) => (/^\s+$/.test(piece) ? [] : [at]));
  const [wa, wb] = [words(a), words(b)];
  // The longest common subsequence of the words, by dynamic programming.
  const table = Array.from({ length: wa.length + 1 }, () =>
    Array.from({ length: wb.length + 1 }, () => 0),
  );
  for (let i = wa.length - 1; i >= 0; i--)
    for (let j = wb.length - 1; j >= 0; j--)
      table[i]![j] =
        a[wa[i]!]! === b[wb[j]!]!
          ? table[i + 1]![j + 1]! + 1
          : Math.max(table[i + 1]![j]!, table[i]![j + 1]!);
  const keptA = new Set<number>();
  const keptB = new Set<number>();
  for (let i = 0, j = 0; i < wa.length && j < wb.length; ) {
    if (a[wa[i]!]! === b[wb[j]!]!) {
      keptA.add(wa[i]!);
      keptB.add(wb[j]!);
      i++;
      j++;
    } else if (table[i + 1]![j]! >= table[i]![j + 1]!) i++;
    else j++;
  }
  // Mark only texts mostly alike: where under half the words of the longer
  // are shared, the item was rewritten and marking every word says nothing.
  const common = keptA.size > 0 && keptA.size * 2 >= Math.max(wa.length, wb.length);
  const mark = (pieces: string[], kept: Set<number>, as: Piece["mark"]): Piece[] => {
    const marked = (at: number) =>
      common && at >= 0 && at < pieces.length && !kept.has(at) && !/^\s+$/.test(pieces[at]!);
    const out: Piece[] = [];
    for (const [at, text] of pieces.entries()) {
      // A run of marked words, with the spaces between them, is one mark.
      const inRun = marked(at) || (marked(at - 1) && marked(at + 1));
      const last = out.at(-1);
      if (last && Boolean(last.mark) === inRun) last.tokens.push(text);
      else out.push(inRun ? { tokens: [text], mark: as } : { tokens: [text] });
    }
    return out;
  };
  return { was: mark(a, keptA, "removed"), now: mark(b, keptB, "added") };
}

/** A word or code span of a compared item, code as code. */
function Token({ text }: { text: string }) {
  if (text.length > 1 && text.startsWith("`") && text.endsWith("`"))
    return <code className="rounded-sm bg-code-fill px-1 py-0.5">{text.slice(1, -1)}</code>;
  return text;
}

/** A compared item's text as the page draws it: plain, with code spans.
 *  The host has taken out links and bold; this takes out italics: a `*` or
 *  `_` pair around words outside code that opens after a space or the start
 *  and closes before a space, punctuation or the end, around text that starts
 *  and ends with a letter or digit. Identifiers, paths and
 *  globs (`__init__`, `snake_case`, `*.go,*.ts`) stay as written. */
export function comparedText(text: string): string {
  return text
    .split(/(`[^`]*`)/)
    .map((part, at) =>
      at % 2
        ? part
        : part.replace(/(^|[\s("'])([*_])([^\W_](?:[^*_]*[^\W_])?)\2(?=$|[\s.,;:!?)"'])/g, "$1$3"),
    )
    .join("");
}

/** Two alternatives can be contrasted without either being a removal.
 * Only use deletion and insertion marks along a directed change. */
function Pieces({ pieces, directed }: { pieces: Piece[]; directed: boolean }) {
  return pieces.map((piece, at) => {
    const body = piece.tokens.map((text, position) => <Token key={position} text={text} />);
    if (!piece.mark) return <span key={at}>{body}</span>;
    const Tag = !directed ? "mark" : piece.mark === "added" ? "ins" : "del";
    return (
      <Tag key={at} data-mark={piece.mark}>
        {body}
      </Tag>
    );
  });
}

function compareCells(cells: (ColumnItem | null)[], pair: number) {
  const field = (name: keyof ColumnItem) =>
    cells.map((c) => (c ? comparedText(c[name] ?? "") : ""));
  const titles = field("title"),
    notes = field("note");
  const same = cells.every((c, i) => c && titles[i] === titles[0] && notes[i] === notes[0]);
  const differences = (values: string[]) => {
    const words: Piece[][] = values.map((t) => (t ? [{ tokens: t.match(PIECES) ?? [] }] : []));
    const a = values[pair],
      b = values[pair + 1];
    if (a && b && a !== b) {
      const diff = wordDiff(a, b);
      words[pair] = diff.was;
      words[pair + 1] = diff.now;
    }
    return words;
  };
  return { cells, titles: differences(titles), notes: differences(notes), same };
}

function ComparedColumns({ data, rows }: { data: ColumnsData; rows: (ColumnItem | null)[][] }) {
  const [focused, setFocused] = useState(false);
  const count = data.columns.length;
  // A third column can name the case, not a third version of the answer.
  const direction = data.columns.findIndex(
    (c, i) => i + 1 < count && leadsTo(toneOf(c.tone), toneOf(data.columns[i + 1]?.tone)),
  );
  const pair = count === 2 ? 0 : direction;
  const compared = rows.map((row) =>
    compareCells(
      data.columns.map((_, at) => row[at] ?? null),
      pair,
    ),
  );
  const someSame = compared.some((row) => row.same);
  const toggle = someSame && compared.some((row) => !row.same);
  const shown = compared.filter((row) => !focused || !row.same);
  return (
    <div className="viz compare">
      {toggle ? (
        <div className="viz-actions">
          <span>
            {compared.filter((r) => !r.same).length} of {compared.length} rows differ
          </span>
          <Toggle checked={focused} onChange={setFocused} className="text-xs">
            {direction >= 0 ? "Show only changes" : "Show differences"}
          </Toggle>
        </div>
      ) : null}
      <div className="compare-rows" data-many={count > 2 || undefined} style={dimensions(data)}>
        <div className="compare-heads" aria-hidden="true">
          {data.columns.map((column, i) => (
            <Heading key={i} column={column} />
          ))}
        </div>
        <ol>
          {shown.map(({ cells, titles, notes, same }, index) => (
            <li key={index} data-same={same || undefined}>
              {cells.map((item, at) => {
                const change =
                  at === direction && item && !cells[at + 1]
                    ? "removed"
                    : direction >= 0 && at === direction + 1 && item && !cells[at - 1]
                      ? "added"
                      : null;
                return (
                  <div className="compare-cell" data-tone={toneOf(data.columns[at]?.tone)} key={at}>
                    <span className="compare-field sr-only">
                      <Text>{data.columns[at]?.label ?? ""}</Text>
                    </span>
                    {at > 0 && (at === direction + 1 || same) && cells[at - 1] && item ? (
                      <span className="compare-arrow" aria-hidden="true">
                        {same ? "=" : "→"}
                      </span>
                    ) : null}
                    {item ? (
                      <div data-change={change ?? undefined}>
                        {change ? (
                          <span className={"compare-change " + change}>Only here</span>
                        ) : null}
                        <div className="compare-title">
                          <Pieces pieces={titles[at]!} directed={direction >= 0} />
                        </div>
                        {notes[at]!.length ? (
                          <div className="compare-note">
                            <Pieces pieces={notes[at]!} directed={direction >= 0} />
                          </div>
                        ) : null}
                      </div>
                    ) : (
                      <span className="compare-empty" aria-label="No item">
                        —
                      </span>
                    )}
                  </div>
                );
              })}
            </li>
          ))}
        </ol>
      </div>
    </div>
  );
}
