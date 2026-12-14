import type { ReactNode } from "react";
import type {
  ColumnItem,
  ColumnsData,
  DecisionData,
  FlowData,
  GraphData,
  MermaidData,
  PathData,
  SequenceData,
  TableCell,
  TableData,
  Tone,
} from "./model";
import { isRecord, isString } from "../tiles/types";
import { MermaidDiagram, validMermaid } from "./mermaid-tile";
import { Routes } from "./visuals/route-map";
import { flowMap } from "./visuals/routes";
import { Path } from "./visuals/path";
import { ColumnsDiagram } from "./visuals/comparison";
import { Network } from "./visuals/network";
import { Sequence } from "./visuals/sequence";
import { Decision } from "./visuals/decision";
import { Matrix } from "./visuals/matrix";

export const BLOCK_LABEL = "text-xs font-medium tracking-[0.08em] text-tertiary uppercase";
export const TONE_MEANS: Partial<Record<Tone, string>> = {
  good: "works or is allowed",
  bad: "fails or is refused",
  muted: "outside this change",
  missing: "doesn't exist yet",
};

/** The document can also be an older saved review or a streaming draft.
 * Check each tile before passing its data to its drawing. */
const isInt = (value: unknown): value is number => Number.isInteger(value);
const optString = (value: unknown) => value === undefined || isString(value);
const isItem = (item: unknown): item is ColumnItem =>
  isRecord(item) && isString(item.title) && optString(item.note);
const validCell = (cell: unknown): cell is TableCell =>
  isString(cell) ||
  (isRecord(cell) && isString(cell.text) && (cell.was === undefined || isString(cell.was)));

export function validFlow(data: unknown): data is FlowData {
  return (
    isRecord(data) &&
    Array.isArray(data.lanes) &&
    data.lanes.length > 0 &&
    data.lanes.every(
      (lane) =>
        isRecord(lane) &&
        optString(lane.label) &&
        Array.isArray(lane.steps) &&
        lane.steps.every(
          (step) =>
            isRecord(step) && isString(step.title) && optString(step.note) && optString(step.more),
        ),
    )
  );
}

export function validColumns(data: unknown): data is ColumnsData {
  if (!isRecord(data) || !Array.isArray(data.columns) || data.columns.length === 0) return false;
  const labelled = data.columns.every((column) => isRecord(column) && isString(column.label));
  if (data.rows !== undefined)
    return (
      labelled &&
      Array.isArray(data.rows) &&
      data.rows.length > 0 &&
      data.rows.every(
        (row) => Array.isArray(row) && row.every((item) => item === null || isItem(item)),
      )
    );
  return (
    labelled &&
    data.columns.every(
      (column) => Array.isArray(column.items) && (column.items as unknown[]).every(isItem),
    )
  );
}

export function validSequence(data: unknown): data is SequenceData {
  if (!isRecord(data) || !Array.isArray(data.actors) || !Array.isArray(data.steps)) return false;
  const actors = data.actors.length;
  return (
    actors >= 2 &&
    data.actors.every(isString) &&
    data.steps.every(
      (step) =>
        isRecord(step) &&
        isString(step.text) &&
        (step.was === undefined || isString(step.was)) &&
        Number.isInteger(step.from) &&
        Number.isInteger(step.to) &&
        (step.from as number) >= 0 &&
        (step.from as number) < actors &&
        (step.to as number) >= 0 &&
        (step.to as number) < actors,
    )
  );
}

export function validTable(data: unknown): data is TableData {
  return (
    isRecord(data) &&
    Array.isArray(data.columns) &&
    data.columns.every(isString) &&
    Array.isArray(data.rows) &&
    data.rows.every((row) => Array.isArray(row) && row.every(validCell))
  );
}

export function validPath(data: unknown): data is PathData {
  if (!isRecord(data) || !Array.isArray(data.steps) || data.steps.length < 2) return false;
  const count = data.steps.length;
  const step = (value: unknown) => isInt(value) && value >= 1 && value <= count;
  const list = (value: unknown, each: (item: Record<string, unknown>) => boolean) =>
    value === undefined ||
    (Array.isArray(value) && value.every((item) => isRecord(item) && each(item)));
  const { band } = data;
  return (
    data.steps.every((each) => isRecord(each) && isString(each.title) && optString(each.more)) &&
    list(
      data.exits,
      (exit) =>
        step(exit.after) && isString(exit.label) && isString(exit.outcome) && optString(exit.why),
    ) &&
    list(
      data.skips,
      (skip) =>
        step(skip.from) &&
        step(skip.to) &&
        (skip.to as number) > (skip.from as number) &&
        isString(skip.label) &&
        optString(skip.note),
    ) &&
    (band === undefined ||
      (isRecord(band) &&
        step(band.from) &&
        step(band.to) &&
        (band.to as number) >= (band.from as number) &&
        isString(band.label)))
  );
}

export function validGraph(data: unknown): data is GraphData {
  if (
    !isRecord(data) ||
    !Array.isArray(data.nodes) ||
    data.nodes.length < 2 ||
    !Array.isArray(data.edges) ||
    data.edges.length < 1
  )
    return false;
  const count = data.nodes.length;
  const node = (value: unknown) => isInt(value) && value >= 0 && value < count;
  return (
    data.nodes.every((each) => isRecord(each) && isString(each.title) && optString(each.note)) &&
    data.edges.every(
      (edge) =>
        isRecord(edge) &&
        node(edge.from) &&
        node(edge.to) &&
        edge.from !== edge.to &&
        optString(edge.label) &&
        (edge.dashed === undefined || typeof edge.dashed === "boolean"),
    )
  );
}

export function validDecision(data: unknown): data is DecisionData {
  return (
    isRecord(data) &&
    optString(data.subject) &&
    Array.isArray(data.rows) &&
    data.rows.length >= 2 &&
    data.rows.every(
      (row) =>
        isRecord(row) &&
        isString(row.when) &&
        isString(row.then) &&
        optString(row.when_note) &&
        optString(row.then_note),
    )
  );
}

const NATIVE: Record<
  string,
  { valid: (data: unknown) => boolean; draw: (data: unknown) => ReactNode }
> = {
  flow: { valid: validFlow, draw: (data) => <Routes map={flowMap(data as FlowData)} /> },
  columns: { valid: validColumns, draw: (data) => <ColumnsDiagram data={data as ColumnsData} /> },
  sequence: {
    valid: validSequence,
    draw: (data) => <Sequence data={data as SequenceData} />,
  },
  table: { valid: validTable, draw: (data) => <Matrix data={data as TableData} /> },
  path: { valid: validPath, draw: (data) => <Path data={data as PathData} /> },
  graph: { valid: validGraph, draw: (data) => <Network data={data as GraphData} /> },
  mermaid: {
    valid: validMermaid,
    draw: (data) => <MermaidDiagram data={data as MermaidData} />,
  },
  decision: {
    valid: validDecision,
    draw: (data) => <Decision data={data as DecisionData} />,
  },
};

// A saved type can have any name, including a property of Object.prototype.
export function nativeType(type: string) {
  return Object.hasOwn(NATIVE, type) ? NATIVE[type] : undefined;
}
