import { useEffect, useState, type ReactNode } from "react";
import type { HunkPatchSource } from "@baum/viewer/components/hunk-evidence";
import { CodeFileLink } from "@baum/viewer/components/code-file-link";
import {
  CodeDiffTable,
  type CodeDiffFile,
  type CodeDiffLine,
} from "@baum/viewer/components/code-diff";
import { codeDiffHunk, indexedHunkFromFilePatch } from "@baum/viewer/patch";
import { hunkUrl, type IndexedHunk, type ReviewDocument } from "@baum/viewer/review-document";
import { rememberHunkDiff } from "../../comment-hunks";
import "./code-excerpt.css";

/** How many lines a long excerpt shows until it is opened. */
export const EXCERPT_SHOWN = 12;

/** The lines of a code tile's excerpt, as the Changed files tab draws its
 *  hunk: the hunk's lines from `lines[0]` to `lines[1]` on the new side,
 *  with the lines removed among and just before them, each line of `focus`
 *  marked. Without the hunk's diff, the host's text as unchanged lines. */
export function excerptLines(
  hunk: IndexedHunk,
  text: string,
  lines: [number, number] | undefined,
  focus: number[],
): CodeDiffLine[] {
  // An old review can name a blank line or a closing delimiter as its
  // highlight. Keep the code verbatim, without spotlighting punctuation.
  const marked = (line: CodeDiffLine): CodeDiffLine =>
    line.newLine !== undefined && focus.includes(line.newLine) && !/^[\s}\]),;]*$/.test(line.text)
      ? { ...line, focus: true }
      : line;
  const plain = () => {
    const first = lines?.[0] ?? hunk.new_range[0];
    return text
      .split("\n")
      .map((each, at) => marked({ kind: "context", newLine: first + at, text: each }));
  };
  if (!hunk.diff) return plain();
  const all = codeDiffHunk(hunk.diff).lines;
  if (!lines) return all.map(marked);
  const [first, last] = lines;
  const lastNew = all.reduce((most, line) => Math.max(most, line.newLine ?? 0), 0);
  // A removed line stands after the new line before it: kept from just
  // before the first line, and after the last only at the hunk's end.
  let before = (all.find((line) => line.newLine !== undefined)?.newLine ?? 1) - 1;
  const out: CodeDiffLine[] = [];
  for (const line of all) {
    if (line.newLine !== undefined) {
      before = line.newLine;
      if (line.newLine >= first && line.newLine <= last) out.push(marked(line));
    } else if (before >= first - 1 && (before < last || last >= lastNew)) out.push(line);
  }
  // Lines the index's diff doesn't hold: the host's text, as it read them.
  return out.some((line) => line.newLine !== undefined) ? out : plain();
}

/** The lines a folded excerpt shows: `EXCERPT_SHOWN` of them from the start,
 *  or from just above its first focused line when that lies further down,
 *  moved down to take in its last focused line when both fit. Folding one or two
 *  lines saves nothing, so a short excerpt never folds. */
export function foldedLines(lines: CodeDiffLine[]): CodeDiffLine[] | null {
  if (lines.length <= EXCERPT_SHOWN + 2) return null;
  const first = lines.findIndex((line) => line.focus);
  const last = lines.findLastIndex((line) => line.focus);
  let start = Math.max(0, Math.min(first - 2, lines.length - EXCERPT_SHOWN));
  if (last >= start + EXCERPT_SHOWN && last - first < EXCERPT_SHOWN)
    start = last - EXCERPT_SHOWN + 1;
  return lines.slice(start, start + EXCERPT_SHOWN);
}

/** The `@@` header of the lines drawn, with the hunk's own context after it
 *  (the function it is in), so its ranges agree with the numbers shown. */
export function excerptHeader(hunkHeader: string | undefined, lines: CodeDiffLine[]): string {
  // A side with no line drawn (only additions, or the host's text alone)
  // gives no range.
  const range = (sign: string, numbers: number[]) =>
    numbers.length > 0 ? [`${sign}${numbers[0]},${numbers.length}`] : [];
  const olds = lines.flatMap((line) => (line.oldLine === undefined ? [] : [line.oldLine]));
  const news = lines.flatMap((line) => (line.newLine === undefined ? [] : [line.newLine]));
  const context = hunkHeader?.replace(/^@@[^@]*@@/, "") ?? "";
  return ["@@", ...range("-", olds), ...range("+", news), `@@${context}`].join(" ");
}

/** A single fold must not hide a second focus further down. Keep a little
 * context around each focus, joining adjacent windows and marking each gap. */
export function excerptWindows(lines: CodeDiffLine[]) {
  const folded = foldedLines(lines);
  if (!folded) return [lines];
  const marked = lines.flatMap((line, i) => (line.focus ? [i] : []));
  if (marked.length === 0 || folded.filter((line) => line.focus).length === marked.length) {
    const start = lines.indexOf(folded[0]!);
    const end = start + folded.length;
    return [lines.slice(start === 1 ? 0 : start, end === lines.length - 1 ? lines.length : end)];
  }
  const spans: { start: number; end: number }[] = [];
  for (const at of marked) {
    const start = Math.max(0, at - 2),
      end = Math.min(lines.length, at + 3);
    const last = spans.at(-1);
    if (last && start <= last.end + 1) last.end = end;
    else spans.push({ start, end });
  }
  return spans.map((s) =>
    lines.slice(s.start === 1 ? 0 : s.start, s.end === lines.length - 1 ? lines.length : s.end),
  );
}

type ExcerptProps = {
  review: ReviewDocument;
  hunk: IndexedHunk;
  lines?: [number, number];
  focus: number[];
  patches?: HunkPatchSource | null;
} & ({ text: string; fallback?: never } | { text?: never; fallback: ReactNode });

/** Keep lookups, disclosure and the reader's choice of side with the
 * specific comparison they belong to, even if the tile ID is reused. */
export function CodeExcerpt(props: ExcerptProps) {
  const { repository, pull_request, version, head } = props.review.review;
  const key = [repository, pull_request, version, head, props.hunk.path, props.hunk.id].join("\n");
  return <Excerpt key={key} {...props} />;
}

type Diff = NonNullable<IndexedHunk["diff"]>;

/** Never substitute a partial range or a different version's text for a
 * saved excerpt. The patch reader has already checked the hunk header
 * and change counts. Check the actual lines we are about to show too. */
function coversExcerpt(diff: Diff, [first, last]: [number, number], text?: string) {
  const content: string[] = [];
  for (const line of diff.lines) {
    if (line.kind === "remove" || line.new_line < first || line.new_line > last) continue;
    if (line.new_line !== first + content.length) return false;
    content.push(line.text);
  }
  return (
    content.length > 0 &&
    content.length === last - first + 1 &&
    (text === undefined || content.join("\n") === text)
  );
}

function Excerpt({ review, hunk: indexed, text, lines, focus, patches, fallback }: ExcerptProps) {
  const [open, setOpen] = useState(false);
  const [result, readResult] = useState<boolean | null>(null);
  const [loaded, setLoaded] = useState<Diff | null>();
  const { head, version } = review.review;
  // Saved text is immediately readable. Fetch the patch only when
  // requested, or when it's the only way to show the cited code.
  const loading =
    !!patches && !indexed.diff && loaded === undefined && (text === undefined || result === false);
  useEffect(() => {
    if (!loading || !patches) return;
    let current = true;
    void patches(indexed.path, version, indexed.id)
      .then((patch) => (patch ? indexedHunkFromFilePatch(patch, indexed) : null))
      .catch(() => null)
      .then((diff) => {
        if (current) setLoaded(diff);
      });
    return () => {
      current = false;
    };
  }, [loading, patches, indexed, version]);

  const [start, count] = indexed.new_range;
  const range: [number, number] = lines ?? [start, start + count - 1];
  const fetched =
    patches && !indexed.diff && loaded && coversExcerpt(loaded, range, text) ? loaded : null;
  useEffect(() => {
    if (fetched) rememberHunkDiff(head, indexed, fetched);
  }, [head, indexed, fetched]);
  const hunk = fetched ? { ...indexed, diff: fetched } : indexed;
  if (text === undefined) {
    if (loading)
      return (
        <p role="status" className="text-base text-secondary">
          Reading cited lines…
        </p>
      );
    if (!fetched && (!indexed.diff || !coversExcerpt(indexed.diff, range))) return fallback;
  }
  const diff = excerptLines(hunk, text ?? "", lines, focus);
  const additions = diff.filter((l) => l.kind === "add").length;
  const deletions = diff.filter((l) => l.kind === "remove").length;
  // A solid wall of additions says no more than the count. A deletion
  // longer than the excerpt can crowd out every line of the result.
  const changed = additions + deletions > 0;
  const canSwitch = changed && diff.some((l) => l.newLine !== undefined);
  const preferSource =
    additions === diff.length || (deletions > EXCERPT_SHOWN && deletions * 2 > diff.length);
  const source = !changed || (canSwitch && (result ?? preferSource));
  const unavailable = !!patches && !hunk.diff && loaded !== undefined;
  const action = source ? "Show diff" : "Read result";
  const all = source
    ? diff.flatMap((line): CodeDiffLine[] =>
        line.newLine === undefined ? [] : [{ ...line, kind: "context", oldLine: undefined }],
      )
    : diff;
  const windows = excerptWindows(all);
  const portions = open ? [all] : windows;
  const file: CodeDiffFile = {
    sourceIndex: 0,
    path: hunk.path,
    href: hunkUrl(review, hunk),
    additions,
    deletions,
    hunks: portions.map((lines) => ({ header: excerptHeader(hunk.diff?.header, lines), lines })),
  };
  const number =
    all.find((l) => l.focus)?.newLine ?? all.find((l) => l.newLine !== undefined)?.newLine;
  const gap = (start: number, end: number) => {
    if (end <= start) return null;
    const n = end - start;
    return (
      <button
        type="button"
        className="excerpt-gap"
        onClick={() => setOpen(true)}
        aria-label={`Show all ${all.length} lines including hidden rows ${start + 1}–${end}`}
        title={"Show all " + all.length + " lines"}
        aria-expanded={false}
      >
        <span aria-hidden="true">⋯</span> {n} {n === 1 ? "line" : "lines"} hidden
      </button>
    );
  };
  const groupGap = (i: number) =>
    gap(
      all.indexOf(portions[i]!.at(-1)!) + 1,
      i === portions.length - 1 ? all.length : all.indexOf(portions[i + 1]![0]!),
    );
  return (
    <article
      className="code-excerpt"
      aria-label={file.path + (source ? " excerpt" : " diff")}
      data-excerpt={source ? "source" : "diff"}
    >
      <header>
        <CodeFileLink
          path={file.path}
          href={file.href}
          line={number}
          title={file.path}
          className="inline-flex min-w-0 items-center gap-1 font-mono text-xs text-link hover:underline"
        >
          <span className="wrap-anywhere">{file.path}</span>
        </CodeFileLink>
        <div className="excerpt-meta">
          {changed ? (
            <span className="font-mono" title="Across the full excerpt">
              {additions > 0 ? <span className="text-status-positive">+{additions}</span> : null}{" "}
              {deletions > 0 ? <span className="text-status-critical">−{deletions}</span> : null}
            </span>
          ) : null}
          {unavailable ? <span role="status">Diff unavailable</span> : null}
          {canSwitch || (!hunk.diff && patches) ? (
            <button
              type="button"
              aria-busy={loading || undefined}
              aria-disabled={loading || undefined}
              onClick={() => {
                if (loading) return;
                if (!hunk.diff) setLoaded(undefined);
                readResult(!source);
              }}
              className="text-link hover:underline"
            >
              {loading ? "Reading diff…" : unavailable ? "Retry diff" : action}
            </button>
          ) : fetched && !changed ? (
            <span role="status">No changes in these lines</span>
          ) : null}
          {open && windows[0] !== all ? (
            <button
              type="button"
              aria-expanded={true}
              onClick={() => setOpen(false)}
              className="text-link hover:underline"
            >
              Show fewer lines
            </button>
          ) : null}
        </div>
      </header>
      {portions[0]?.[0] ? gap(0, all.indexOf(portions[0][0])) : null}
      <CodeDiffTable
        file={file}
        highlight
        excerpt={source ? "source" : "diff"}
        afterHunk={(_, i) => groupGap(i)}
      />
    </article>
  );
}
