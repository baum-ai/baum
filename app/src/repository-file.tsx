import {
  type Ref,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { cn } from "@baum/viewer/components/classnames";
import {
  CodeColourVariables,
  useColourVariables,
} from "@baum/viewer/components/code-colour-variables";
import { HighlightedText } from "@baum/viewer/components/highlighted-text";
import { ExternalLinkIcon } from "@baum/viewer/components/icons";
import { RetryButton } from "./page-state";
import { ActionLink, Alert, CloseButton } from "@baum/viewer/components/ui";
import { highlightCode, languageForPath, type HighlightedLine } from "@baum/viewer/highlight";
import type { ReviewContextRef } from "@baum/viewer/review-document";
import { request } from "./api";
import { LoadingStatus } from "./nine-dots";

/** GET /api/file's answer: the file at the document's head, null when it has
 *  no text to show (a directory, a binary file, a clone that cannot answer). */
type RepositoryFile = { path: string; content: string | null; truncated: boolean };

const escape = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

/** The 0-based line that defines `symbol` in `lines`, best effort: the first
 *  line that reads as its definition (`func Name`, `func (r T) Name`,
 *  `type Name`, `class Name`, `function Name`, `const Name`, `def Name`, …),
 *  preferring, for a qualified symbol such as `Worker.Run`, one that also
 *  names its qualifier; else the first line holding the name as a whole word.
 *  Null when no line does. */
export function symbolLine(lines: readonly string[], symbol: string | null): number | null {
  const parts = (symbol ?? "").split(/\.|::|#/).filter(Boolean);
  const name = parts.at(-1);
  if (!name) return null;
  const word = escape(name);
  const definition = new RegExp(
    [
      `\\bfunc\\s+(?:\\([^)]*\\)\\s*)?${word}\\b`,
      `\\b(?:type|class|interface|struct|enum|trait|impl|module|protocol|record|object)\\s+${word}\\b`,
      `\\b(?:function\\*?|def|fn|sub|proc)\\s+${word}\\b`,
      `\\b(?:const|let|var|val)\\s+${word}\\b`,
    ].join("|"),
  );
  const qualifier = parts.length > 1 ? parts.at(-2) : undefined;
  const qualified = qualifier ? new RegExp(`(?<![\\w$])${escape(qualifier)}(?![\\w$])`) : null;
  let first: number | null = null;
  for (const [index, line] of lines.entries()) {
    if (!definition.test(line)) continue;
    if (!qualified || qualified.test(line)) return index;
    first ??= index;
  }
  if (first !== null) return first;
  const whole = new RegExp(`(?<![\\w$])${word}(?![\\w$])`);
  const found = lines.findIndex((line) => whole.test(line));
  return found >= 0 ? found : null;
}

/** A file of the repository read from the clone at the review's head, whole
 *  (not its diff): numbered, coloured when its language is known, with the
 *  symbol's definition, when it is found, scrolled to and marked. `source`
 *  is the file route with its selector, which `&path=` follows: a pull
 *  request's `api/file?<selector>` or a group's
 *  `api/groups/<id>/file?version=<n>`. `fill` lets the code take the height
 *  its parent gives it (a side column) instead of a dialog's; `href`, the
 *  file on GitHub, is offered below it when given. */
export function RepositoryFileView({
  reference,
  source,
  href,
  fill = false,
  line: asked,
  changed,
}: {
  reference: ReviewContextRef;
  source: string;
  href?: string;
  fill?: boolean;
  /** The 1-based line to scroll to, mark and flash, in place of the
   *  symbol's definition. */
  line?: number;
  /** The 1-based lines this pull request changed, tinted. */
  changed?: ReadonlySet<number>;
}) {
  const code = useRef<HTMLDivElement>(null);
  // The code box as state too: a long file's lines mount with it, before its
  // ref is set, and draw once it is there.
  const [codeBox, setCodeBox] = useState<HTMLDivElement | null>(null);
  const codeRef = useCallback((node: HTMLDivElement | null) => {
    code.current = node;
    setCodeBox(node);
  }, []);
  const marked = useRef<HTMLDivElement>(null);
  const [file, setFile] = useState<RepositoryFile | null>(null);
  const [tokens, setTokens] = useState<HighlightedLine[] | null>(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const { path, symbol } = reference;
  useEffect(() => {
    const abort = new AbortController();
    setError("");
    setFile(null);
    setTokens(null);
    request<RepositoryFile>(
      `${source}&path=${encodeURIComponent(path)}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then(setFile)
      .catch((e) => {
        if (!abort.signal.aborted)
          setError(e instanceof Error ? e.message : "Local request failed.");
      });
    return () => abort.abort();
  }, [source, path, attempt]);
  const content = file?.content ?? null;
  // Colour the file when the viewer knows its language; until then, and when
  // it cannot, the text stays plain.
  useEffect(() => {
    const lang = languageForPath(path);
    if (content === null || !lang) return;
    const abort = new AbortController();
    void highlightCode(content, lang, abort.signal).then((lines) => {
      if (!abort.signal.aborted && lines) setTokens(lines);
    });
    return () => abort.abort();
  }, [content, path]);
  const lines = useMemo(
    () => (content === null ? [] : content.replace(/\n$/, "").split("\n")),
    [content],
  );
  const variables = useColourVariables(lines);
  const target = useMemo(() => {
    if (content === null) return null;
    if (asked) return Math.min(Math.max(asked - 1, 0), lines.length - 1);
    return symbolLine(lines, symbol);
  }, [content, lines, symbol, asked]);
  const drawAll = lines.length <= DRAW_ALL_UP_TO;
  // Only the code scrolls to the symbol: the page around it stays put. A long
  // file's lines scroll it themselves.
  useEffect(() => {
    const box = code.current;
    const line = marked.current;
    if (!drawAll || target === null || !box || !line) return;
    box.scrollTop = Math.max(0, line.offsetTop - box.clientHeight / 2);
  }, [drawAll, target, content]);
  return (
    <div className={cn("min-w-0", fill && "flex min-h-0 flex-1 flex-col")}>
      {!file && !error ? <LoadingStatus>Reading the file from this clone…</LoadingStatus> : null}
      {error ? (
        <div className="flex flex-col items-start gap-2">
          <Alert>{error}</Alert>
          <RetryButton onClick={() => setAttempt((n) => n + 1)} />
        </div>
      ) : null}
      {file && content === null ? (
        <p className="text-tertiary">This file has no text to show.</p>
      ) : null}
      {content !== null ? (
        <>
          {file?.truncated ? (
            <p className="local-file-truncated">Truncated: only the start of this file is shown.</p>
          ) : null}
          <div
            ref={codeRef}
            className="local-file-code"
            data-fill={fill ? "" : undefined}
            role="region"
            aria-label={`Contents of ${path}`}
          >
            <CodeColourVariables value={variables}>
              {drawAll ? (
                lines.map((line, index) => (
                  <FileLine
                    key={index}
                    index={index}
                    line={line}
                    tokens={tokens?.[index]}
                    marked={index === target}
                    flash={asked !== undefined && index === target}
                    changed={changed?.has(index + 1)}
                    rowRef={index === target ? marked : undefined}
                  />
                ))
              ) : (
                <VisibleLines
                  lines={lines}
                  tokens={tokens}
                  target={target}
                  flash={asked !== undefined}
                  changed={changed}
                  scroller={codeBox}
                />
              )}
            </CodeColourVariables>
          </div>
        </>
      ) : null}
      {href && (file || error) ? (
        <div className="local-dialog-actions mt-4">
          <ActionLink variant="ghost" size="compact" href={href} target="_blank" rel="noreferrer">
            View on GitHub
            <ExternalLinkIcon size={12} />
          </ActionLink>
        </div>
      ) : null}
    </div>
  );
}

/** Up to this many lines a file draws every line, so a selection can copy all
 *  of it. Past it only the lines in and near the code's view are drawn:
 *  drawing all 13,600 lines of a 500 kB file put 40,000 elements on the page,
 *  held it for up to 0.7 s and showed the text after 1.2–1.9 s. */
export const DRAW_ALL_UP_TO = 1_000;
/** Lines drawn past each edge of the view, so a quick scroll rarely shows a
 *  gap before the next lines are drawn. */
const OVERSCAN = 60;
/** A line's height until a drawn one is measured. Every line is one row of
 *  the same height: lines never wrap. */
const LINE_HEIGHT = 20;
/** Columns a tab takes at most (CSS's default `tab-size`). */
const TAB_COLUMNS = 8;

/** One numbered line: coloured when its tokens add up to its text, else
 *  plain. */
function FileLine({
  index,
  line,
  tokens,
  marked,
  flash,
  changed,
  rowRef,
}: {
  index: number;
  line: string;
  tokens: HighlightedLine | undefined;
  marked: boolean;
  flash?: boolean;
  changed?: boolean;
  rowRef?: Ref<HTMLDivElement>;
}) {
  const fits = tokens?.map((token) => token.content).join("") === line;
  return (
    <div
      ref={rowRef}
      className="local-file-line"
      data-line={index + 1}
      data-marked={marked ? "" : undefined}
      data-flash={flash && marked ? "" : undefined}
      data-changed={changed ? "" : undefined}
    >
      <span className="local-file-number" aria-hidden="true">
        {index + 1}
      </span>
      <span className="local-file-text">
        <HighlightedText text={line} tokens={fits ? tokens : null} />
      </span>
    </div>
  );
}

/** The columns the widest line takes, counting each tab as a whole tab stop. */
function widestLine(lines: readonly string[]): number {
  let widest = 0;
  for (const line of lines) {
    let tabs = 0;
    for (let at = line.indexOf("\t"); at >= 0; at = line.indexOf("\t", at + 1)) tabs++;
    widest = Math.max(widest, line.length + tabs * (TAB_COLUMNS - 1));
  }
  return widest;
}

/** A long file's lines, drawn only in and near the view of `scroller`, the
 *  code box that scrolls them. Its own component, so a scroll draws these
 *  rows again and not the file around them. The list is as tall as every
 *  line and as wide as the widest, so the scroll bars stay put; the symbol's
 *  line, when there is one, is scrolled to the middle and marked. The first
 *  row drawn gives every row's height, so positions stay exact without
 *  measuring each row. */
function VisibleLines({
  lines,
  tokens,
  target,
  flash,
  changed,
  scroller,
}: {
  lines: string[];
  tokens: HighlightedLine[] | null;
  target: number | null;
  flash: boolean;
  changed?: ReadonlySet<number>;
  scroller: HTMLDivElement | null;
}) {
  const list = useRef<HTMLDivElement>(null);
  const [rowHeight, setRowHeight] = useState<number | null>(null);
  const virtualizer = useVirtualizer({
    count: lines.length,
    getScrollElement: () => scroller,
    estimateSize: () => rowHeight ?? LINE_HEIGHT,
    overscan: OVERSCAN,
  });
  // Once, when the first rows are drawn.
  useLayoutEffect(() => {
    if (rowHeight !== null) return;
    const height = list.current?.querySelector(".local-file-line")?.getBoundingClientRect().height;
    if (height) setRowHeight(height);
  });
  useLayoutEffect(() => {
    if (rowHeight !== null) virtualizer.measure();
  }, [rowHeight, virtualizer]);
  const columns = useMemo(() => widestLine(lines), [lines]);
  // Again once the row height is known, which moves every line.
  useEffect(() => {
    if (target !== null && scroller) virtualizer.scrollToIndex(target, { align: "center" });
  }, [target, virtualizer, scroller, rowHeight]);
  const rows = virtualizer.getVirtualItems();
  return (
    <div
      ref={list}
      className="local-file-lines"
      style={{
        height: virtualizer.getTotalSize(),
        minWidth: `calc(var(--local-file-gutter) + ${columns}ch + var(--local-file-end))`,
      }}
    >
      <div style={{ transform: `translateY(${rows[0]?.start ?? 0}px)` }}>
        {rows.map((row) => (
          <FileLine
            key={row.key}
            index={row.index}
            line={lines[row.index] ?? ""}
            tokens={tokens?.[row.index]}
            marked={row.index === target}
            flash={flash && row.index === target}
            changed={changed?.has(row.index + 1)}
          />
        ))}
      </div>
    </div>
  );
}

/** A repository file opened over the page, for a context chip to open
 *  instead of leaving for GitHub. */
export function RepositoryFileDialog({
  reference,
  source,
  href,
  close,
}: {
  reference: ReviewContextRef;
  source: string;
  href: string;
  close: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    dialog.current?.showModal();
  }, []);
  const { path, symbol } = reference;
  return (
    <dialog
      ref={dialog}
      onCancel={close}
      aria-labelledby="repository-file-title"
      className="local-dialog-wide local-file-dialog"
    >
      <div className="local-dialog-head">
        <div className="min-w-0">
          <h2 id="repository-file-title" className="truncate" title={path}>
            {path}
          </h2>
          <p>{symbol ? `${symbol} · as of the review's head` : "As of the review's head"}</p>
        </div>
        <CloseButton onClick={close} />
      </div>
      <RepositoryFileView reference={reference} source={source} href={href} />
    </dialog>
  );
}
