import { InlineMarkdown } from "@baum/viewer/components/markdown";
import {
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import pluralize from "pluralize";
import { CodeDiff, type CodeDiffFile, type CodeDiffHunk } from "@baum/viewer/components/code-diff";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { CARD_LABEL } from "@baum/viewer/components/editorial";
import { ChevronDownIcon, CloseIcon, SearchIcon } from "@baum/viewer/components/icons";
import { COMPARED_PANE } from "@baum/viewer/components/review-history";
import { fieldClassName } from "@baum/viewer/components/primitive-classes";
import { JumpLink } from "@baum/viewer/components/review-parts";
import type { ReviewPlaceContext } from "@baum/viewer/components/review-viewer";
import { NavRow } from "./nav-row";
import { Button } from "@baum/viewer/components/ui";
import { codeDiffHunk, indexedHunkFromFilePatch } from "@baum/viewer/patch";
import { hunkUrl, type IndexedHunk, type ReviewDocument } from "@baum/viewer/review-document";
import { isSvg, mediaKind, MediaFile, MediaSides, wholeChange } from "../media-change";
import { LoadingStatus } from "../nine-dots";
import { RepositoryFileView } from "../repository-file";
import { useRepositoryFileSource } from "../repository-file-source";
import {
  CodeIntelContext,
  type IntelLocation,
  displayOf,
  intelExternalSource,
  intelFileSource,
  useCodeIntel,
} from "./code-intel-api";
import { IntelStatusLine } from "./code-intel-status";
import { IntelSurface } from "./code-intel-surface";
import { type CodeTarget, formatCodeItem, lineInHunks } from "./code-place";
import { rememberHunkDiff } from "../comment-hunks";
import { MAC } from "../shortcuts";
import { FindBar } from "./find-bar";
import { filterFiles, matchPath } from "./file-search";
import { useFileFilter } from "./file-filter";
import { FileFilterButton } from "./file-filter-menu";
import { buildFileTree, treeFiles, visibleRows, type TreeRow } from "./file-tree";
import { REVIEW_BAR_PX } from "@baum/viewer/components/review-header";
import { scrollerOf } from "@baum/viewer/components/scroller";
import { EVERY_FILE, keptFiles, selectionOf, type ListedSection, type ViewFile } from "./model";

const basename = (path: string) => path.slice(path.lastIndexOf("/") + 1);

/** Brings `row` into view in the list that scrolls it, and only that list:
 *  the page and the panel around it stay where they are. */
function revealIn(list: HTMLElement, row: HTMLElement) {
  const box = list.getBoundingClientRect();
  const at = row.getBoundingClientRect();
  if (at.top < box.top) list.scrollTop -= box.top - at.top + 4;
  else if (at.bottom > box.bottom) list.scrollTop += at.bottom - box.bottom + 4;
}

/** The directories the reader closed in the tree, kept for the life of the
 *  page by review, so they stay closed when another tab is read and Files
 *  changed is come back to. */
const closedFolds = new Map<string, ReadonlySet<string>>();

/** The scroll of a place the reader left by going to a definition, so Back
 *  finds them where they were. Kept for the life of the page. */
const leftAt = new Map<string, { page: number; inner: number | null }>();

/** Where a place the daemon found opens in Files changed: in this pull
 *  request's diff when the line is in it, else the whole file. */
export function locationSelection(files: ViewFile[], location: IntelLocation) {
  const changed = location.where === "repo" && files.find((each) => each.path === location.path);
  return selectionOf({
    tab: "code",
    file: location.path,
    line: location.line,
    ...(location.where !== "repo"
      ? { whole: "external" as const }
      : changed && lineInHunks(changed.hunks, location.line)
        ? {}
        : { whole: "repo" as const }),
  });
}

/** The pane of the compared versions that last had a click or the focus. */
let lastPane: Element | null = null;

/** Whether a keydown is typed into something (a field, an editable). */
const typing = (target: EventTarget | null) =>
  target instanceof HTMLElement &&
  (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName));

/** Files changed: every changed file as a tree, in a list beside the one
 *  open, whose diff's header says which sections explain it. The list holds
 *  its place while the diff scrolls; the filter beside its search leaves out
 *  kinds of file or sections, a search narrows it, and a find bar searches
 *  the open file's code. */
export function CodeTab({
  document,
  files,
  file,
  target,
  list,
  idPrefix,
  context,
  historical,
}: {
  document: ReviewDocument;
  files: ViewFile[];
  file: ViewFile | undefined;
  /** What the address names beyond the file: a line, or a whole file. */
  target?: CodeTarget | null;
  list: ListedSection[];
  idPrefix: string;
  context: ReviewPlaceContext;
  /** An earlier version's tab. It has no code intelligence (the daemon reads
   *  the head being reviewed), and its find bar marks matches under slot 1. */
  historical: boolean;
}) {
  const hosted = useCodeIntel();
  const intel = historical ? null : hosted;
  const [query, setQuery] = useState("");
  const [cursor, setCursor] = useState(0);
  const foldKey = `${document.review.repository}#${document.review.pull_request}`;
  const [filter, setFilter] = useFileFilter(foldKey);
  const [closed, setClosedState] = useState<ReadonlySet<string>>(
    () => closedFolds.get(foldKey) ?? new Set(),
  );
  const setClosed = (update: (before: ReadonlySet<string>) => ReadonlySet<string>) =>
    setClosedState((before) => {
      const next = update(before);
      if (next !== before) closedFolds.set(foldKey, next);
      return next;
    });
  const tab = useRef<HTMLDivElement>(null);
  // Two compared versions each draw this tab: the keys go to the pane the
  // reader is in (its click or focus, else the current version's), and each
  // find bar marks its matches under a name of its own.
  // The slot follows the version, not the pane's attribute: turning Compare on
  // keeps an earlier version's tab mounted, so it must already hold its own.
  const slot = historical ? 1 : 0;
  const takesKeys = (target: EventTarget | null) => {
    const here = tab.current;
    const pane = here?.closest(`[${COMPARED_PANE}]`);
    if (!here || !pane) return true;
    const inPane = target instanceof Element ? target.closest(`[${COMPARED_PANE}]`) : null;
    if (inPane) return inPane === pane;
    if (lastPane?.isConnected) return lastPane === here;
    return pane.getAttribute(COMPARED_PANE) === "current";
  };
  const [finding, setFinding] = useState(false);
  const [findAsk, setFindAsk] = useState(0);
  const search = useRef<HTMLInputElement>(null);
  const searching = query.trim() !== "";
  const kept = useMemo(() => keptFiles(files, filter), [files, filter]);
  const filtered = kept.length < files.length;
  // Show all removes the button pressed, so the search field takes the focus.
  const showAll = () => {
    setFilter(EVERY_FILE);
    search.current?.focus();
  };
  const matched = useMemo(() => filterFiles(kept, query), [kept, query]);
  const tree = useMemo(() => buildFileTree(matched), [matched]);
  const openPath = file?.path;
  // The tree's rows: a search opens every directory with a match.
  const rows = useMemo(
    () => visibleRows(tree, (dir) => searching || !closed.has(dir.path)),
    [tree, closed, searching],
  );
  // The files in the order the list shows them: what the search's arrows and
  // Enter go through.
  const ordered = useMemo(() => treeFiles(tree), [tree]);
  const at = Math.min(cursor, Math.max(ordered.length - 1, 0));
  const cursorPath = searching ? ordered[at]?.path : undefined;
  // The list holds its place while the diff scrolls, so a file opened from
  // it, or by the keys, starts at its top, not where the last was left.
  const column = useRef<HTMLDivElement>(null);
  const showTop = () => {
    const diff = column.current;
    if (!diff) return;
    // The page scrolls itself on hosted, whose rect top is its scroll offset.
    const scroller = scrollerOf(diff);
    const edge =
      scroller === (globalThis.document.scrollingElement ?? globalThis.document.documentElement)
        ? 0
        : scroller.getBoundingClientRect().top;
    if (diff.getBoundingClientRect().top < edge) diff.scrollIntoView?.({ block: "start" });
  };
  const open = (path: string) => {
    context.select(selectionOf({ tab: "code", file: path }));
    showTop();
  };
  // Going to a definition: in this pull request's diff when the line is in
  // it, else the whole file. The place left keeps its scroll for Back.
  const placeKey = target ? formatCodeItem(target) : (file?.path ?? "");
  const leftKey = `${foldKey}|${placeKey}`;
  const restore = useMemo(() => leftAt.get(leftKey), [leftKey]);
  const openLocation = (location: IntelLocation) => {
    const diff = column.current;
    if (diff)
      leftAt.set(leftKey, {
        page: scrollerOf(diff).scrollTop,
        // A whole file scrolls in a box of its own.
        inner: diff.querySelector<HTMLElement>(".local-file-code")?.scrollTop ?? null,
      });
    context.select(locationSelection(files, location));
  };
  // Back returns to the scroll the place was left at, once what it scrolls
  // has loaded (the patch, the file's lines), and only once.
  // biome-ignore lint/correctness/useExhaustiveDependencies: a place is returned to once, as it is drawn
  useEffect(() => {
    if (!restore || !column.current) return;
    const scroller = scrollerOf(column.current);
    const started = performance.now();
    let frame = 0;
    const apply = () => {
      const box = column.current?.querySelector<HTMLElement>(".local-file-code");
      const room = (el: HTMLElement) => el.scrollHeight - el.clientHeight;
      const ready =
        room(scroller) >= restore.page &&
        (restore.inner === null || (!!box && room(box) >= restore.inner));
      if (ready || performance.now() - started > 3000) {
        scroller.scrollTop = restore.page;
        if (box && restore.inner !== null) box.scrollTop = restore.inner;
        leftAt.delete(leftKey);
        return;
      }
      frame = requestAnimationFrame(apply);
    };
    frame = requestAnimationFrame(apply);
    return () => cancelAnimationFrame(frame);
  }, [leftKey, restore]);
  // A search opens every directory with a match, so a fold made then would
  // not show: it is not made.
  const toggle = (path: string, open: boolean) => {
    if (searching) return;
    setClosed((before) => {
      const next = new Set(before);
      if (open) next.delete(path);
      else next.add(path);
      return next;
    });
  };
  // Opening a file opens the directories that hold it, once; the reader may
  // close them after.
  // biome-ignore lint/correctness/useExhaustiveDependencies: only the open file's change opens its directories
  useEffect(() => {
    if (!openPath) return;
    setClosed((before) => {
      const held = [...before].filter((dir) => openPath.startsWith(`${dir}/`));
      if (held.length === 0) return before;
      const next = new Set(before);
      for (const dir of held) next.delete(dir);
      return next;
    });
  }, [openPath]);
  // The characters of a file's name a search matched.
  const marksOf = (path: string) => {
    if (!searching) return undefined;
    const start = path.lastIndexOf("/") + 1;
    const found = matchPath(path, query)?.filter((index) => index >= start) ?? [];
    return new Set(found.map((index) => index - start));
  };

  // The open file's row stays in view in the list, as the keys step through
  // the files.
  const fileList = useRef<HTMLElement>(null);
  const hasFiles = files.length > 0;
  const whole = target?.whole;
  // Arriving on the tab is not opening a file: the place lands as any other.
  const shownPath = useRef(openPath);
  // biome-ignore lint/correctness/useExhaustiveDependencies: the open file's change moves the marked row
  useEffect(() => {
    const nav = fileList.current;
    const row = nav?.querySelector<HTMLElement>(':scope li [aria-pressed="true"]');
    const opened = shownPath.current !== openPath;
    shownPath.current = openPath;
    if (opened && !target?.line) showTop();
    if (!nav || !row) return;
    // Opening the first file takes the list back to its top; a change of
    // the filter does not.
    if (opened && row === nav.querySelector(":scope li [aria-pressed]")) nav.scrollTo?.({ top: 0 });
    else revealIn(nav, row);
  }, [openPath, filter]);
  // The search's row stays in view as the arrows move it.
  // biome-ignore lint/correctness/useExhaustiveDependencies: the cursor's change moves the marked row
  useEffect(() => {
    const nav = fileList.current;
    const row = nav?.querySelector<HTMLElement>("[data-cursor]");
    if (nav && row) revealIn(nav, row);
  }, [cursorPath]);
  // The list ends at the bottom of what is on screen, wherever its top is:
  // below the tab's head before the page scrolls, under the review's bar once
  // it holds its place. So its last rows are reached by scrolling the list
  // alone, never the page.
  useEffect(() => {
    const nav = fileList.current;
    if (!nav) return;
    const scroller = scrollerOf(nav);
    const page =
      scroller === (globalThis.document.scrollingElement ?? globalThis.document.documentElement);
    let frame = 0;
    let written = "";
    const size = () => {
      frame = 0;
      const area = page ? { top: 0, bottom: window.innerHeight } : scroller.getBoundingClientRect();
      const top = Math.max(nav.getBoundingClientRect().top, area.top + REVIEW_BAR_PX);
      const value = `${Math.max(120, Math.floor(area.bottom - top))}px`;
      if (value === written) return;
      written = value;
      nav.style.setProperty("--files-max", value);
    };
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(size);
    };
    size();
    window.addEventListener("scroll", schedule, { capture: true, passive: true });
    window.addEventListener("resize", schedule);
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(schedule);
    observer?.observe(scroller);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("scroll", schedule, { capture: true });
      window.removeEventListener("resize", schedule);
      observer?.disconnect();
    };
  }, [hasFiles]);

  // / and ⌘P go to the search, ⌘F to the find bar. (Ctrl+P is the readline
  // key for ↑ off a Mac, which the app takes before this.)
  const latestKeys = useRef({ takesKeys, shown: false });
  useEffect(() => {
    // A whole file has no find bar (it draws a long file's lines only near the
    // view, so a search of the page would miss some): Mod+F is left alone.
    latestKeys.current = { takesKeys, shown: !!openPath && !whole };
  });
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey) return;
      if (globalThis.document.querySelector("dialog[open]")) return;
      if (!latestKeys.current.takesKeys(event.target ?? globalThis.document.activeElement)) return;
      const command = MAC ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
      const key = event.key.toLowerCase();
      if (command && !event.shiftKey && key === "f") {
        if (!latestKeys.current.shown) return;
        event.preventDefault();
        setFinding(true);
        setFindAsk((count) => count + 1);
      } else if (
        (command && !event.shiftKey && key === "p") ||
        (event.key === "/" && !event.ctrlKey && !event.metaKey && !typing(event.target))
      ) {
        event.preventDefault();
        search.current?.focus();
        search.current?.select();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  if (files.length === 0)
    return <p className="text-base text-secondary">This pull request changes no files.</p>;
  const onSearchKey = (event: ReactKeyboardEvent<HTMLInputElement>) => {
    // The arrows and Enter are the search's only while there is one.
    if (!searching && event.key !== "Escape") return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : -1;
      setCursor(Math.min(Math.max(at + step, 0), Math.max(ordered.length - 1, 0)));
    } else if (event.key === "Enter") {
      event.preventDefault();
      const target = ordered[at];
      if (target) open(target.path);
    } else if (event.key === "Escape") {
      event.preventDefault();
      if (query) {
        setQuery("");
        setCursor(0);
      } else event.currentTarget.blur();
    }
  };
  const controls = `${idPrefix}review-view-file`;
  return (
    <CodeIntelContext.Provider value={intel}>
      <div
        ref={tab}
        onPointerDownCapture={() => {
          lastPane = tab.current;
        }}
        onFocusCapture={() => {
          lastPane = tab.current;
        }}
        className="grid min-w-0 gap-6 @lg:grid-cols-[13rem_minmax(0,1fr)] @3xl:grid-cols-[minmax(13rem,18rem)_minmax(0,1fr)]"
      >
        <nav
          ref={fileList}
          aria-label="Changed files"
          className="-m-1 min-w-0 scroll-py-1 space-y-3 self-start overflow-y-auto p-1 @max-lg:max-h-[22vh] @lg:sticky @lg:top-12 @lg:max-h-[var(--files-max,70vh)] [&::-webkit-scrollbar]:w-1.5 [&::-webkit-scrollbar-thumb]:rounded-sm [&::-webkit-scrollbar-thumb]:bg-(--text-tertiary)"
        >
          <IntelStatusLine />
          <div className="flex items-center gap-1.5">
            <div className="relative min-w-0 flex-1">
              <SearchIcon
                size={14}
                className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-tertiary"
              />
              <input
                ref={search}
                type="search"
                aria-label="Search changed files"
                placeholder="Search files"
                value={query}
                onChange={(event) => {
                  setQuery(event.target.value);
                  setCursor(0);
                }}
                onKeyDown={onSearchKey}
                className={cn(fieldClassName(), "w-full py-1 pl-8 text-base", query && "pr-8")}
              />
              {query ? (
                <button
                  type="button"
                  aria-label="Clear search"
                  title="Clear search"
                  // The field keeps the focus, ready for the next search.
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => {
                    setQuery("");
                    setCursor(0);
                    search.current?.focus();
                  }}
                  className={cn(
                    "absolute top-1/2 right-1.5 grid size-5 -translate-y-1/2 place-items-center rounded-sm text-tertiary hover:bg-surface-pressed hover:text-primary",
                    FOCUS_RING,
                  )}
                >
                  <CloseIcon size={12} />
                </button>
              ) : null}
            </div>
            <FileFilterButton files={files} list={list} filter={filter} onChange={setFilter} />
          </div>
          {ordered.length === 0 && (searching || filtered) ? (
            <div role="status" className="space-y-2 px-2.5 text-base text-secondary">
              <p>No files match</p>
              {filtered ? (
                <Button variant="secondary" size="compact" onClick={showAll}>
                  Show all files
                </Button>
              ) : null}
            </div>
          ) : (
            <>
              {/* The kinds left out carry over to the next pull request, so
                  the list says when the filter hides any files. */}
              {filtered ? (
                <p className="flex items-baseline justify-between gap-2 px-2.5 pb-1 text-xs text-secondary">
                  <span>
                    {files.length - kept.length} of {files.length} files hidden
                  </span>
                  <button
                    type="button"
                    onClick={showAll}
                    className={cn("shrink-0 rounded-sm text-link hover:underline", FOCUS_RING)}
                  >
                    Show all
                  </button>
                </p>
              ) : null}
              <FileTree
                rows={rows}
                openPath={openPath}
                cursorPath={cursorPath}
                controls={controls}
                marksOf={marksOf}
                onSelect={open}
                onToggle={toggle}
                canFold={!searching}
              />
            </>
          )}
        </nav>
        <div ref={column} className="min-w-0">
          {finding && file && !whole ? (
            <FindBar
              rootId={controls}
              path={file.path}
              generated={file.group === "Generated"}
              focus={findAsk}
              slot={slot}
              isActive={() => takesKeys(globalThis.document.activeElement)}
              onClose={() => setFinding(false)}
            />
          ) : null}
          {whole && target ? (
            <WholeFile
              key={`${whole}:${target.path}`}
              target={restore ? { ...target, line: undefined } : target}
              file={file}
              idPrefix={idPrefix}
              openLocation={openLocation}
              context={context}
            />
          ) : file ? (
            <FileView
              key={file.path}
              document={document}
              file={file}
              list={list}
              idPrefix={idPrefix}
              context={context}
              line={restore === undefined ? target?.line : undefined}
              openLocation={openLocation}
            />
          ) : null}
        </div>
      </div>
    </CodeIntelContext.Provider>
  );
}

/** The directories and files of the tree as rows, one under another, each
 *  level in from the one above it with a quiet guide down its side. */
function FileTree({
  rows,
  openPath,
  cursorPath,
  controls,
  marksOf,
  onSelect,
  onToggle,
  canFold,
}: {
  rows: TreeRow[];
  openPath: string | undefined;
  cursorPath: string | undefined;
  controls: string;
  marksOf: (path: string) => ReadonlySet<number> | undefined;
  onSelect: (path: string) => void;
  onToggle: (path: string, open: boolean) => void;
  /** Whether a directory can be folded (not while a search holds them open). */
  canFold: boolean;
}) {
  // ↑ and ↓ move between the rows on show, → opens a directory or goes into
  // it, ← closes it or goes out to the one holding it.
  const onKeyDown = (event: ReactKeyboardEvent<HTMLUListElement>) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const key = (event.target as HTMLElement).closest<HTMLElement>("[data-tree-key]")?.dataset
      .treeKey;
    const here = rows.findIndex((row) => row.key === key);
    const row = rows[here];
    if (!row) return;
    const go = (to: TreeRow | undefined) => {
      if (!to) return;
      const item = [...event.currentTarget.querySelectorAll<HTMLElement>("[data-tree-key]")].find(
        (each) => each.dataset.treeKey === to.key,
      );
      item?.querySelector("button")?.focus();
    };
    const dir = row.node.kind === "dir";
    if (event.key === "ArrowDown") go(rows[here + 1]);
    else if (event.key === "ArrowUp") go(rows[here - 1]);
    else if (event.key === "Home") go(rows[0]);
    else if (event.key === "End") go(rows.at(-1));
    else if (event.key === "ArrowRight") {
      if (dir && !row.open) onToggle(row.key, true);
      else if (dir) go(rows[here + 1]);
    } else if (event.key === "ArrowLeft") {
      if (dir && row.open && canFold) onToggle(row.key, false);
      else go(rows.find((each) => each.key === row.parent));
    } else return;
    // The page's own keys for these (the next file, the next section) stay out
    // of the way while the tree has the focus.
    event.preventDefault();
    event.stopPropagation();
  };
  return (
    // biome-ignore lint/a11y/noNoninteractiveElementInteractions: the keys of the buttons it holds
    <ul className="flex flex-col" onKeyDown={onKeyDown}>
      {rows.map((row) => {
        const { node } = row;
        return (
          <li
            key={row.key}
            data-tree-key={row.key}
            title={row.node.kind === "file" ? row.key : undefined}
            className="relative min-w-0"
            style={{ paddingLeft: `${row.depth * 0.75}rem` }}
          >
            {node.kind === "dir" ? (
              <button
                type="button"
                aria-expanded={row.open}
                onClick={() => onToggle(row.key, !row.open)}
                className={cn(
                  "flex w-full cursor-pointer items-center gap-1.5 rounded-sm py-1.5 pr-2 pl-2.5 text-left font-mono text-xs font-medium text-tertiary transition-colors duration-150 hover:bg-surface-hover hover:text-primary",
                  FOCUS_RING,
                )}
              >
                <ChevronDownIcon
                  size={12}
                  className={cn("flex-none transition-transform", !row.open && "-rotate-90")}
                />
                <span className="min-w-0 truncate">{node.name}</span>
              </button>
            ) : (
              <FileRow
                file={node.file}
                active={node.file.path === openPath}
                cursor={node.file.path === cursorPath}
                marks={marksOf(node.file.path)}
                controls={controls}
                onSelect={() => onSelect(node.file.path)}
              />
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** A changed file in the tree: its name and what changed in it. */
function FileRow({
  file,
  active,
  cursor,
  marks,
  controls,
  onSelect,
}: {
  file: ViewFile;
  active: boolean;
  cursor: boolean;
  marks: ReadonlySet<number> | undefined;
  controls: string;
  onSelect: () => void;
}) {
  const added = file.hunks.reduce((total, hunk) => total + hunk.additions, 0);
  const removed = file.hunks.reduce((total, hunk) => total + hunk.deletions, 0);
  return (
    <NavRow
      title={basename(file.path)}
      aside={
        added + removed > 0 ? (
          <span className="tabular-nums">
            <span className="text-status-positive">+{added}</span>{" "}
            <span className="text-status-critical">−{removed}</span>
          </span>
        ) : undefined
      }
      mono
      active={active}
      cursor={cursor}
      marks={marks}
      controls={controls}
      onSelect={onSelect}
    />
  );
}

/** The folded group of generated files: "Generated · 2 files". */
export function GeneratedToggle({
  open,
  files,
  onToggle,
  className,
}: {
  open: boolean;
  files: number;
  onToggle: () => void;
  className?: string;
}) {
  return (
    <button
      type="button"
      aria-expanded={open}
      onClick={onToggle}
      className={cn(
        CARD_LABEL,
        "flex w-full cursor-pointer items-center gap-1.5 rounded-sm text-left hover:text-secondary",
        FOCUS_RING,
        className,
      )}
    >
      <ChevronDownIcon size={12} className={cn("transition-transform", !open && "-rotate-90")} />
      Generated · {pluralize("file", files, true)}
    </button>
  );
}

function FileView({
  document,
  file,
  list,
  idPrefix,
  context,
  line,
  openLocation,
}: {
  document: ReviewDocument;
  file: ViewFile;
  list: ListedSection[];
  idPrefix: string;
  context: ReviewPlaceContext;
  /** The line to scroll to and flash. */
  line?: number;
  openLocation: (location: IntelLocation) => void;
}) {
  const intel = useCodeIntel();
  const [shown, setShown] = useState(file.group !== "Generated" || line !== undefined);
  useRevealLine(`${idPrefix}review-view-file`, line, shown);
  const removed = file.hunks.every((hunk) => hunk.change === "removed");
  const explained = file.sections.flatMap((id) => {
    const entry = list.find((section) => section.id === id);
    return entry ? [entry] : [];
  });
  const where =
    explained.length > 0 ? (
      <p className="text-xs text-secondary">
        Explained in{" "}
        {explained.map((section, at) => (
          <span key={section.id}>
            {at > 0 ? ", " : ""}
            <JumpLink onClick={() => context.select({ kind: "section", id: section.id })}>
              <InlineMarkdown>{section.title}</InlineMarkdown>
            </JumpLink>
          </span>
        ))}
      </p>
    ) : null;
  const note = (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      {where}
      {intel && !removed && (!mediaKind(file.path) || isSvg(file.path)) ? (
        <Button
          variant="ghost"
          size="compact"
          onClick={() =>
            context.select(selectionOf({ tab: "code", file: file.path, whole: "repo" }))
          }
        >
          View whole file
        </Button>
      ) : null}
    </div>
  );
  // The diff's header names the file, with where it is explained under its
  // path; without a diff on show, a heading says both.
  const heading = (
    <div className="space-y-1">
      <h2 className="font-mono text-base font-medium text-primary [overflow-wrap:anywhere]">
        {file.path}
      </h2>
      {note}
    </div>
  );
  return (
    <section
      id={`${idPrefix}review-view-file`}
      aria-label={file.path}
      className="min-w-0 space-y-3"
    >
      {shown ? (
        <IntelSurface path={file.path} open={openLocation}>
          <FileDiff document={document} file={file} context={context} header={{ heading, note }} />
        </IntelSurface>
      ) : (
        <>
          {heading}
          <div className="flex flex-wrap items-center gap-3 rounded-md border border-dashed border-default px-3 py-2">
            <p className="text-base text-secondary">This file is generated, so it's folded.</p>
            <Button variant="secondary" size="compact" onClick={() => setShown(true)}>
              Show the diff
            </Button>
          </div>
        </>
      )}
    </section>
  );
}

type Shown = { hunk: IndexedHunk; diff: CodeDiffHunk | null };

/** The file's hunks as the review indexed them. A hunk whose code the review
 *  left out is read from the compared version's patch (not while two
 *  versions are compared), each hunk from its own: a group's hunks of one
 *  file may come from different members' comparisons. An image or a video is
 *  shown itself, before and after; one with code too (an SVG) above its
 *  diff. */
export function FileDiff({
  document,
  file,
  context,
  header,
  intro,
}: {
  document: ReviewDocument;
  file: ViewFile;
  context: ReviewPlaceContext;
  /** The file's own heading, for when no diff is drawn, and a note for the
   *  diff's header under its path. */
  header?: { heading: ReactNode; note: ReactNode };
  /** Drawn under the diff's header, above its code. */
  intro?: ReactNode;
}) {
  const mediaSource = useRepositoryFileSource(document)?.media;
  // The source whose file could not be shown: another version is tried again.
  const [unavailable, setUnavailable] = useState<string | null>(null);
  const noPreview = unavailable !== null && unavailable === mediaSource;
  const missing = file.hunks.filter((hunk) => !hunk.diff).map((hunk) => hunk.id);
  const source = context.hunkPatches;
  // Each missing hunk's patch, by hunk; undefined while they are read. A
  // pull request's source answers one patch per file, read once.
  const [patches, setPatches] = useState<Record<string, string | null> | undefined>(
    missing.length > 0 && source ? undefined : {},
  );
  const version = document.review.version;
  const wanted = missing.join("\n");
  useEffect(() => {
    if (!wanted || !source) return;
    let current = true;
    setPatches(undefined);
    const ids = wanted.split("\n");
    void Promise.all(ids.map((id) => source(file.path, version, id).catch(() => null))).then(
      (texts) => current && setPatches(Object.fromEntries(ids.map((id, i) => [id, texts[i]!]))),
    );
    return () => {
      current = false;
    };
  }, [file.path, version, wanted, source]);
  const shown: Shown[] = file.hunks.map((hunk) => {
    if (hunk.diff) return { hunk, diff: codeDiffHunk(hunk.diff) };
    const patch = patches?.[hunk.id];
    const loaded = patch ? indexedHunkFromFilePatch(patch, hunk) : null;
    // So a comment on one of its removed lines can be checked against it.
    if (loaded) rememberHunkDiff(document.review.head, hunk, loaded);
    return { hunk, diff: loaded ? codeDiffHunk(loaded) : null };
  });
  const drawn = shown.filter((item): item is { hunk: IndexedHunk; diff: CodeDiffHunk } =>
    Boolean(item.diff),
  );
  const lost = shown.filter((item) => !item.diff);
  if (patches === undefined)
    return (
      <>
        {header?.heading}
        <LoadingStatus block>Reading {file.path}…</LoadingStatus>
      </>
    );
  const diff: CodeDiffFile | null =
    drawn.length > 0
      ? {
          sourceIndex: 0,
          path: file.path,
          href: hunkUrl(document, drawn[0]!.hunk),
          additions: drawn.reduce((total, item) => total + item.hunk.additions, 0),
          deletions: drawn.reduce((total, item) => total + item.hunk.deletions, 0),
          hunks: drawn.map((item) => item.diff),
        }
      : null;
  const media =
    mediaSource && mediaKind(file.path)
      ? {
          path: file.path,
          oldPath: file.hunks.find((hunk) => hunk.old_path)?.old_path,
          change: wholeChange(file.hunks.map((hunk) => hunk.change)),
          source: mediaSource,
        }
      : null;
  if (media && !diff && file.hunks[0])
    return <MediaFile media={media} href={hunkUrl(document, file.hunks[0])} note={header?.note} />;
  const above = (
    <>
      {media && diff && !noPreview ? (
        <MediaSides
          key={media.source}
          media={media}
          onUnavailable={() => setUnavailable(media.source)}
        />
      ) : null}
      {intro}
    </>
  );
  return (
    <div className="space-y-3">
      {diff ? null : header?.heading}
      {diff ? (
        <CodeDiff
          bare
          files={[diff]}
          className="mt-0"
          headerNote={header?.note ? () => header.note : undefined}
          intro={intro || (media && !noPreview) ? () => above : undefined}
        />
      ) : null}
      {lost.length > 0 ? (
        <p className="rounded-md border border-dashed border-default px-3 py-2 text-base text-secondary">
          {lost.length === file.hunks.length
            ? "This file's code isn't in the review."
            : `${pluralize("change", lost.length, true)} in this file ${lost.length === 1 ? "isn't" : "aren't"} in the review.`}{" "}
          <a href={hunkUrl(document, lost[0]!.hunk)} target="_blank" rel="noreferrer">
            View on GitHub
          </a>
        </p>
      ) : null}
    </div>
  );
}

/** Scrolls the open diff to the head's `line` and flashes it, once its rows
 *  are drawn (the patch may still be loading). */
function useRevealLine(rootId: string, line: number | undefined, shown: boolean) {
  useEffect(() => {
    if (!line || !shown) return;
    const started = performance.now();
    let frame = 0;
    let timer: number | undefined;
    let row: HTMLElement | null | undefined;
    const attempt = () => {
      row = globalThis.document
        .getElementById(rootId)
        ?.querySelector<HTMLElement>(`tr[data-new-line="${line}"]`);
      if (row) {
        row.scrollIntoView?.({ block: "center" });
        row.setAttribute("data-flash", "");
        const flashed = row;
        timer = window.setTimeout(() => flashed.removeAttribute("data-flash"), 1700);
      } else if (performance.now() - started < 4000) frame = requestAnimationFrame(attempt);
    };
    // On entry the containing pane scrolls to the top in its effect.
    // Reveal even an already loaded row after that move has finished.
    frame = requestAnimationFrame(attempt);
    return () => {
      cancelAnimationFrame(frame);
      window.clearTimeout(timer);
      row?.removeAttribute("data-flash");
    };
  }, [rootId, line, shown]);
}

/** A file of the repository, whole at the review's head (or outside it,
 *  read-only), scrolled to a line. The lines this pull request changed are
 *  tinted, and its names are navigable like the diff's. */
function WholeFile({
  target,
  file,
  idPrefix,
  openLocation,
  context,
}: {
  target: CodeTarget;
  file: ViewFile | undefined;
  idPrefix: string;
  openLocation: (location: IntelLocation) => void;
  context: ReviewPlaceContext;
}) {
  const hosted = useCodeIntel();
  const outside = target.whole === "external";
  const changed = useMemo(() => {
    const lines = new Set<number>();
    for (const hunk of file?.hunks ?? [])
      for (const each of hunk.diff?.lines ?? []) if (each.kind === "add") lines.add(each.new_line);
    return lines;
  }, [file]);
  if (!hosted) return <p className="text-base text-secondary">This file can't be read here.</p>;
  const name = outside ? displayOf(target.path) : target.path;
  return (
    <section id={`${idPrefix}review-view-file`} aria-label={name} className="min-w-0 space-y-3">
      <div className="space-y-1">
        <h2 className="font-mono text-base font-medium text-primary [overflow-wrap:anywhere]">
          {name}
        </h2>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <p className="text-xs text-secondary">
            {outside ? "Outside this repository" : "The whole file, as of the review's head"}
          </p>
          {file ? (
            <Button
              variant="ghost"
              size="compact"
              onClick={() => context.select(selectionOf({ tab: "code", file: file.path }))}
            >
              View the diff
            </Button>
          ) : null}
        </div>
      </div>
      <CodeIntelContext.Provider value={outside ? null : hosted}>
        <IntelSurface path={target.path} open={openLocation}>
          <RepositoryFileView
            reference={{ path: target.path, symbol: null }}
            source={outside ? intelExternalSource(hosted) : intelFileSource(hosted)}
            line={target.line}
            changed={changed}
          />
        </IntelSurface>
      </CodeIntelContext.Provider>
    </section>
  );
}
