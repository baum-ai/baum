import { type ReactNode, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { CodeFileLink } from "@baum/viewer/components/code-file-link";
import { ImageViewer, type ViewedImage } from "@baum/viewer/components/image-viewer";
import type { HunkChange } from "@baum/viewer/review-document";
import { appURL } from "./api";

const KINDS: Record<string, "image" | "video"> = {
  png: "image",
  jpg: "image",
  jpeg: "image",
  gif: "image",
  webp: "image",
  avif: "image",
  bmp: "image",
  ico: "image",
  svg: "image",
  mp4: "video",
  m4v: "video",
  mov: "video",
  webm: "video",
};

/** Whether a changed file is an image or a video the app shows, by its
 *  name; the daemon serves one only when its bytes say so too. */
export function mediaKind(path: string): "image" | "video" | null {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const dot = name.lastIndexOf(".");
  return (dot >= 0 && KINDS[name.slice(dot + 1).toLowerCase()]) || null;
}

/** An image whose change also reads as code. */
export const isSvg = (path: string) => /\.svg$/i.test(path);

type Side = "before" | "after";

/** A changed image or video. `source` is the daemon's media route with its
 *  selector, which `&path=` follows. */
export type ChangedMedia = {
  path: string;
  oldPath?: string;
  change: HunkChange;
  source: string;
};

/** The change of a file's hunks or entries as one: added or removed when
 *  each is, since a group's members may each change it. */
export function wholeChange(changes: readonly HunkChange[]): HunkChange {
  const [first] = changes;
  if (first && changes.every((change) => change === first)) return first;
  // Mixed changes, such as a removal and a re-addition, may have both sides.
  return changes.includes("renamed") ? "renamed" : "modified";
}

/** The file before and after the change, side by side where there is room.
 *  An added file has only an after, a removed one only a before. A side that
 *  cannot be read here says so; `onUnavailable` is told once none can. */
export function MediaSides({
  media,
  onUnavailable,
}: {
  media: ChangedMedia;
  onUnavailable?: () => void;
}) {
  const { path, oldPath, change, source } = media;
  const sides: Side[] =
    change === "added" ? ["after"] : change === "removed" ? ["before"] : ["before", "after"];
  const [sizes, setSizes] = useState<Partial<Record<Side, string>>>({});
  const [failed, setFailed] = useState<ReadonlySet<Side>>(() => new Set());
  const [viewing, setViewing] = useState<ViewedImage | null>(null);
  const video = mediaKind(path) === "video";
  const fail = (side: Side) => {
    const next = new Set(failed).add(side);
    setFailed(next);
    if (sides.every((each) => next.has(each))) onUnavailable?.();
  };
  const size = (side: Side, width: number, height: number) => {
    if (width && height) setSizes((before) => ({ ...before, [side]: `${width} × ${height}` }));
  };
  return (
    <div className="@container">
      <div className={cn("grid gap-4 p-3", sides.length > 1 && "@md:grid-cols-2")}>
        {sides.map((side) => {
          const at = side === "before" ? oldPath || path : path;
          const src = appURL(`${source}&path=${encodeURIComponent(at)}&side=${side}`);
          const name =
            change === "added"
              ? "Added"
              : change === "removed"
                ? "Removed"
                : side === "before"
                  ? "Before"
                  : "After";
          const label = `${name}: ${at}`;
          return (
            <figure key={side} className="m-0 min-w-0 space-y-1.5">
              <figcaption className="text-xs text-secondary tabular-nums">
                {name}
                {sizes[side] ? <span className="text-tertiary"> · {sizes[side]}</span> : null}
              </figcaption>
              {failed.has(side) ? (
                <p
                  role="status"
                  className="rounded-md border border-dashed border-default px-3 py-2 text-base text-secondary"
                >
                  This {video ? "video" : "image"} can't be shown here.
                </p>
              ) : video ? (
                <video
                  src={src}
                  aria-label={label}
                  controls
                  muted
                  preload="metadata"
                  onLoadedMetadata={({ currentTarget: element }) =>
                    size(side, element.videoWidth, element.videoHeight)
                  }
                  onError={() => fail(side)}
                  className="block max-h-[70vh] max-w-full min-w-[min(100%,16rem)] rounded-md border border-default bg-surface-sunken"
                />
              ) : (
                <button
                  type="button"
                  aria-label={`View full size: ${label}`}
                  onClick={() => setViewing({ src, alt: label })}
                  className={cn(
                    "media-checkerboard block max-w-full cursor-zoom-in overflow-hidden rounded-md border border-default",
                    FOCUS_RING,
                  )}
                >
                  <img
                    src={src}
                    alt={label}
                    decoding="async"
                    onLoad={({ currentTarget: element }) =>
                      size(side, element.naturalWidth, element.naturalHeight)
                    }
                    onError={() => fail(side)}
                    className="block max-h-[70vh] max-w-full"
                  />
                </button>
              )}
            </figure>
          );
        })}
      </div>
      <ImageViewer
        image={viewing}
        label={viewing?.alt ?? "Image"}
        caption={viewing?.alt}
        onClose={() => setViewing(null)}
      />
    </div>
  );
}

/** A changed image or video with no code to draw, under the header a diff
 *  has: its path, then the host's note. */
export function MediaFile({
  media,
  href,
  note,
}: {
  media: ChangedMedia;
  href: string;
  note?: ReactNode;
}) {
  return (
    <article
      aria-label={`${media.path} diff`}
      className="min-w-0 overflow-hidden rounded-sm border border-default bg-surface-card"
    >
      <header className="space-y-1 border-b border-default bg-surface-wash px-3 py-2">
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
          <CodeFileLink
            path={media.path}
            href={href}
            className="inline-flex min-w-0 items-center gap-1 font-mono text-xs text-link hover:underline"
          >
            <span className="truncate">{media.path}</span>
          </CodeFileLink>
          {href ? (
            <a href={href} target="_blank" rel="noreferrer" className="flex-none text-xs">
              View on GitHub
            </a>
          ) : null}
        </div>
        {note}
      </header>
      <MediaSides key={media.source} media={media} />
    </article>
  );
}
