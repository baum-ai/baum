import { memo, useEffect, useMemo, useRef, useState } from "react";
import { CodeDiff, type CodeDiffFile } from "@baum/viewer/components/code-diff";
import type {
  FileOpenRequest,
  ReviewFile,
  ReviewFilesSlot,
} from "@baum/viewer/components/review-viewer";
import { SideNavButton } from "@baum/viewer/components/side-nav";
import { parseFilePatch } from "@baum/viewer/patch";
import { type HunkChange, parseReviewFacts, type ReviewFacts } from "@baum/viewer/review-document";
import { mediaKind, MediaFile, MediaSides, wholeChange } from "./media-change";
import { LoadingStatus } from "./nine-dots";
import { LocalRequestError, request, selector } from "./api";

/** A pull request's facts while it has no saved review, as far as the page
 *  has them. A daemon that serves none (an older one, say) is unavailable,
 *  which the page does not call a failure. */
export type FactsLoad =
  | { state: "loading" }
  | { state: "ready"; facts: ReviewFacts }
  | { state: "unavailable" }
  | { state: "failed"; rateLimited: boolean };

/** Where the facts' own routes are, at the head of the facts the page
 *  shows: the daemon reads their sessions, commits and patches against the
 *  facts it last built, never a version, and answers 404 once those describe
 *  another head. */
export const factsQuery = (clone: string, pr: number, head: string) =>
  `${selector(clone, pr)}&head=${encodeURIComponent(head)}`;

/** Asks the daemon for the pull request's facts at the head the page shows,
 *  again each time `revision` changes; the daemon reads GitHub at most once
 *  per refresh window however often it is asked. Nothing is asked while
 *  `enabled` is false, and the facts asked for before are dropped. */
export function useFacts(
  clone: string,
  pr: number,
  head: string,
  revision: number,
  enabled: boolean,
): FactsLoad {
  const [load, setLoad] = useState<FactsLoad>({ state: "loading" });
  // A later answer about the same head refreshes the facts in place; a new
  // head or pull request starts from loading.
  const shown = useRef("");
  useEffect(() => {
    if (!enabled) {
      shown.current = "";
      setLoad({ state: "loading" });
      return;
    }
    const target = `${clone}\n${pr}\n${head}`;
    if (shown.current !== target) setLoad({ state: "loading" });
    const abort = new AbortController();
    request<unknown>(`api/facts?${factsQuery(clone, pr, head)}`, undefined, "GET", abort.signal)
      .then((body) => {
        const facts = parseReviewFacts(body);
        if (!facts) throw Error("Invalid facts");
        if (abort.signal.aborted) return;
        shown.current = target;
        setLoad({ state: "ready", facts });
      })
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        // Facts shown already stay while a refresh of them fails.
        if (shown.current === target) return;
        const local = error instanceof LocalRequestError ? error : null;
        setLoad(
          local?.code === "facts_unavailable" || local?.status === 404
            ? { state: "unavailable" }
            : { state: "failed", rateLimited: local?.code === "rate_limited" },
        );
      });
    return () => abort.abort();
  }, [clone, pr, head, revision, enabled]);
  return enabled ? load : { state: "loading" };
}

/** A changed file the facts list, with its line counts. */
export type FactsFile = ReviewFile & {
  additions: number;
  deletions: number;
  change: HunkChange;
};

/** The facts' changed files, in the order their hunks are indexed. */
export function factsFiles(facts: ReviewFacts): FactsFile[] {
  return indexFiles(facts.index.hunks);
}

/** The changed files of an index of hunks (the facts', or a saved review's,
 *  whose index holds every hunk of the change), in the order indexed, each
 *  with its lines added and removed summed. */
export function indexFiles(
  hunks: readonly {
    path: string;
    old_path?: string;
    additions: number;
    deletions: number;
    change: HunkChange;
  }[],
): FactsFile[] {
  const files = new Map<string, FactsFile>();
  for (const hunk of hunks) {
    const file = files.get(hunk.path) ?? {
      id: hunk.path,
      path: hunk.path,
      old_path: hunk.old_path,
      viewed: false,
      additions: 0,
      deletions: 0,
      change: hunk.change,
    };
    file.old_path ??= hunk.old_path;
    file.change = wholeChange([file.change, hunk.change]);
    file.additions += hunk.additions;
    file.deletions += hunk.deletions;
    files.set(hunk.path, file);
  }
  return [...files.values()];
}

/** Reads one file's patch; null when there is no text diff to show. */
export type FilePatchSource = (path: string) => Promise<string | null>;

/** The viewer's Files slot for the facts: the rail lists the changed files
 *  and the pane every file folded, each read from the daemon when it is
 *  opened. Files keep no viewed marks. */
export function factsFilesSlot(
  load: FactsLoad,
  retry: () => void,
  patches: FilePatchSource,
  pullRequestUrl: string,
  media: string,
): ReviewFilesSlot<FactsFile> {
  return filesSlot(
    load.state === "ready" ? factsFiles(load.facts) : null,
    { loading: load.state === "loading", failed: load.state === "failed", retry },
    patches,
    pullRequestUrl ? `${pullRequestUrl}/files` : "",
    media,
  );
}

/** The viewer's Files slot for a saved review, as GitHub's Files changed
 *  shows a pull request: every file its index holds, folded, each diff read
 *  when it is opened (`patches`). `href` is where a file's header links, and
 *  `media` the route of its changed images and videos. */
export function documentFilesSlot(
  hunks: Parameters<typeof indexFiles>[0],
  patches: FilePatchSource,
  href: string,
  media: string,
): ReviewFilesSlot<FactsFile> {
  return filesSlot(
    indexFiles(hunks),
    { loading: false, failed: false, retry: () => {} },
    patches,
    href,
    media,
  );
}

function filesSlot(
  files: FactsFile[] | null,
  state: { loading: boolean; failed: boolean; retry: () => void },
  patches: FilePatchSource,
  href: string,
  media: string,
): ReviewFilesSlot<FactsFile> {
  return {
    files,
    ...state,
    tracksViewed: false,
    renderTree: ({ files, selected, onSelect }) => (
      <>
        {files.map((file) => (
          <SideNavButton
            key={file.id}
            depth={1}
            label={file.path}
            active={selected === file.id}
            controls="review-section"
            aside={
              <span className="font-mono text-xs text-tertiary">
                +{file.additions} −{file.deletions}
              </span>
            }
            description={`${file.additions} added, ${file.deletions} removed`}
            onSelect={() => onSelect(file)}
          />
        ))}
      </>
    ),
    renderFiles: ({ files, open }) => (
      <FactsFilesPane files={files} open={open} patches={patches} href={href} media={media} />
    ),
  };
}

/** Every changed file, folded until it is opened here or from the rail. */
function FactsFilesPane({
  files,
  open,
  patches,
  href,
  media,
}: {
  files: FactsFile[];
  open: FileOpenRequest;
  patches: FilePatchSource;
  href: string;
  media: string;
}) {
  const [opened, setOpened] = useState<ReadonlySet<string>>(() =>
    open ? new Set([open.id]) : new Set(),
  );
  const elements = useRef(new Map<string, HTMLElement>());
  useEffect(() => {
    if (!open) return;
    setOpened((current) => new Set(current).add(open.id));
    elements.current.get(open.id)?.scrollIntoView?.({ block: "start" });
  }, [open]);
  return (
    <section aria-label="Files changed" className="space-y-3">
      {files.map((file) => (
        <div
          key={file.id}
          ref={(element) => {
            if (element) elements.current.set(file.id, element);
            else elements.current.delete(file.id);
          }}
        >
          {opened.has(file.id) ? (
            <FilePatch
              path={file.path}
              additions={file.additions}
              deletions={file.deletions}
              patches={patches}
              href={href}
              media={media}
              oldPath={file.old_path}
              change={file.change}
            />
          ) : (
            <button
              type="button"
              aria-expanded={false}
              aria-label={`${file.path} code`}
              onClick={() => setOpened((current) => new Set(current).add(file.id))}
              className="flex w-full min-w-0 cursor-pointer items-center justify-between gap-2 rounded-sm border border-default bg-surface-wash px-3 py-2 text-left hover:bg-surface-hover"
            >
              <span className="truncate font-mono text-xs text-link">{file.path}</span>
              <span className="flex-none font-mono text-xs">
                <span className="text-status-positive">+{file.additions}</span>{" "}
                <span className="text-status-critical">−{file.deletions}</span>
              </span>
            </button>
          )}
        </div>
      ))}
    </section>
  );
}

/** One opened file: its patch from the clone, drawn as the review's code is.
 *  Memoised on primitives, so the host's unrelated renders (which rebuild the
 *  file objects) neither re-render nor re-parse an opened file. */
export const FilePatch = memo(function FilePatch({
  path,
  additions,
  deletions,
  patches,
  href,
  media,
  oldPath,
  change = "modified",
}: {
  path: string;
  additions: number;
  deletions: number;
  patches: FilePatchSource;
  href: string;
  /** The route of the change's images and videos; without one, neither is
   *  shown. */
  media?: string;
  oldPath?: string;
  change?: HunkChange;
}) {
  // The source whose file could not be shown: another version is tried again.
  const [unavailable, setUnavailable] = useState<string | null>(null);
  const [patch, setPatch] = useState<string | null | undefined>(undefined);
  useEffect(() => {
    let current = true;
    setPatch(undefined);
    void patches(path).then((text) => {
      if (current) setPatch(text);
    });
    return () => {
      current = false;
    };
  }, [path, patches]);
  const diff = useMemo<CodeDiffFile | null>(
    () =>
      patch
        ? { sourceIndex: 0, path, href, additions, deletions, hunks: parseFilePatch(patch) }
        : null,
    [patch, path, href, additions, deletions],
  );
  if (patch === undefined)
    return <LoadingStatus block>Reading {path} from the local clone…</LoadingStatus>;
  const changed = media && mediaKind(path) ? { path, oldPath, change, source: media } : null;
  const hasDiff = Boolean(diff && diff.hunks.length > 0);
  if (changed && !hasDiff) return <MediaFile media={changed} href={href} />;
  if (!diff || !hasDiff)
    return (
      <p className="rounded-sm border border-default px-3 py-2 text-base text-secondary">
        <span className="font-mono text-xs">{path}</span>: no text diff to show here.{" "}
        <a href={href} target="_blank" rel="noreferrer">
          View on GitHub
        </a>
      </p>
    );
  return (
    <CodeDiff
      bare
      files={[diff]}
      className="mt-0"
      intro={
        changed && unavailable !== changed.source
          ? () => (
              <MediaSides
                key={changed.source}
                media={changed}
                onUnavailable={() => setUnavailable(changed.source)}
              />
            )
          : undefined
      }
    />
  );
});
