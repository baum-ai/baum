import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { cn } from "@baum/viewer/components/classnames";
import {
  DialogActions,
  DialogDetail,
  DialogHeader,
  DialogTitle,
} from "@baum/viewer/components/dialog-shell";
import { ExternalLinkIcon } from "@baum/viewer/components/icons";
import { ImageViewer, type ViewedImage } from "@baum/viewer/components/image-viewer";
import { Markdown, type ResolvedMarkdownMedia } from "@baum/viewer/components/markdown";
import { dialogClassName } from "@baum/viewer/components/primitive-classes";
import { ActionLink, Alert, CloseButton } from "@baum/viewer/components/ui";
import { useAttachmentUrl, type AttachmentUrl } from "@baum/viewer/host";
import type { IndexedAttachment, ReviewDocument } from "@baum/viewer/review-document";
import { request } from "./api";
import { useModal } from "./modal";
import { LoadingStatus } from "./nine-dots";
import { RetryButton } from "./page-state";

type Description = { body: string; url: string };

const normalize = (text: string) => text.replace(/\s+/g, " ").trim().toLowerCase();

const UPLOAD_UUID = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/i;

function unsignedUrl(raw: string): string {
  return raw.split("#")[0]!.split("?")[0]!;
}

/** Extracts the asset UUID when `raw` points at one of GitHub's upload hosts,
 *  so a description URL still matches its stored copy across host forms or
 *  signed query tokens without ever matching unrelated third-party URLs. */
function githubUploadUuid(raw: string): string | null {
  try {
    const parsed = new URL(raw);
    if (parsed.protocol !== "https:") return null;
    const host = parsed.hostname.toLowerCase();
    const isUpload =
      (host === "github.com" && parsed.pathname.startsWith("/user-attachments/assets/")) ||
      host === "user-images.githubusercontent.com" ||
      host === "private-user-images.githubusercontent.com";
    if (!isUpload) return null;
    return UPLOAD_UUID.exec(parsed.pathname)?.[0]?.toLowerCase() ?? null;
  } catch {
    return null;
  }
}

/** Resolves a Markdown image or bare video URL in the PR description to the
 *  local copy already extracted into `document.index.attachments`. */
export function descriptionMediaResolver(
  document: ReviewDocument | null | undefined,
  resolveAttachment: AttachmentUrl | null,
): ((url: string) => ResolvedMarkdownMedia | null) | undefined {
  const attachments = document?.index.attachments;
  if (!document || !resolveAttachment || !attachments?.length) return undefined;
  const byUrl = new Map<string, IndexedAttachment>();
  const byUuid = new Map<string, IndexedAttachment>();
  for (const attachment of attachments) {
    const urls = [
      ...(attachment.source_url ? [attachment.source_url] : []),
      ...(attachment.source_urls ?? []),
    ];
    for (const url of urls) {
      const clean = unsignedUrl(url);
      if (clean && !byUrl.has(clean)) byUrl.set(clean, attachment);
      const uuid = githubUploadUuid(url);
      if (uuid && !byUuid.has(uuid)) byUuid.set(uuid, attachment);
    }
  }
  if (byUrl.size === 0 && byUuid.size === 0) return undefined;
  return (raw: string) => {
    const attachment =
      byUrl.get(unsignedUrl(raw)) ??
      (() => {
        const uuid = githubUploadUuid(raw);
        return uuid ? byUuid.get(uuid) : undefined;
      })();
    if (!attachment) return null;
    return {
      src: resolveAttachment(attachment.id, document),
      alt: attachment.alt || attachment.heading,
      width: attachment.width || undefined,
      height: attachment.height || undefined,
      video: attachment.content_type.startsWith("video/"),
    };
  };
}

/** The heading of the rendered description a review cited by name: an exact
 *  match first, else one that contains it. Best effort; null when none does. */
export function citedHeading(root: HTMLElement, section: string): HTMLElement | null {
  const wanted = normalize(section);
  if (!wanted) return null;
  const headings = [...root.querySelectorAll<HTMLElement>("h1, h2, h3, h4, h5, h6")];
  return (
    headings.find((heading) => normalize(heading.textContent ?? "") === wanted) ??
    headings.find((heading) => normalize(heading.textContent ?? "").includes(wanted)) ??
    null
  );
}

/** The pull request's description, read from GitHub and shown in the app,
 *  opened from the review header or a review's source chip instead of leaving
 *  for github.com. `section` is the heading the review cited: it is scrolled
 *  to and marked. */
export function DescriptionDialog({
  repository,
  number,
  section,
  document,
  close,
}: {
  repository: string;
  number: number;
  section?: string;
  /** The review document on screen, whose extracted attachments render
   *  description images and clips without fetching external URLs. */
  document?: ReviewDocument | null;
  close: () => void;
}) {
  const dialog = useModal();
  const scroller = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const resolveAttachment = useAttachmentUrl();
  const resolveMedia = useMemo(
    () => descriptionMediaResolver(document, resolveAttachment),
    [document, resolveAttachment],
  );
  const [description, setDescription] = useState<Description | null>(null);
  const [viewing, setViewing] = useState<ViewedImage | null>(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  useLayoutEffect(() => {
    // The body, not its Close button, takes focus so arrow, page and j/k keys
    // scroll the description immediately.
    scroller.current?.focus({ preventScroll: true });
  }, []);
  useEffect(() => {
    const abort = new AbortController();
    setError("");
    setDescription(null);
    request<Description>(
      `api/prs/description?repository=${encodeURIComponent(repository)}&pr=${number}`,
      undefined,
      "GET",
      abort.signal,
    )
      .then(setDescription)
      .catch((e) => {
        if (!abort.signal.aborted)
          setError(e instanceof Error ? e.message : "Local request failed.");
      });
    return () => abort.abort();
  }, [repository, number, attempt]);
  useEffect(() => {
    if (!description || !section || !body.current) return;
    const heading = citedHeading(body.current, section);
    if (!heading) return;
    heading.classList.add("local-description-cited");
    heading.scrollIntoView?.({ block: "start" });
  }, [description, section]);
  return (
    <>
      <dialog
        ref={dialog}
        onCancel={close}
        onClick={(event) => {
          if (event.target === event.currentTarget) close();
        }}
        onKeyDown={(event) => {
          if (event.key !== "j" && event.key !== "k") return;
          if (event.metaKey || event.ctrlKey || event.altKey) return;
          const element = scroller.current;
          if (!element) return;
          event.preventDefault();
          const reduced = matchMedia?.("(prefers-reduced-motion: reduce)").matches ?? false;
          element.scrollBy?.({
            top: (event.key === "j" ? 1 : -1) * element.clientHeight * 0.33,
            behavior: reduced ? "instant" : "smooth",
          });
        }}
        aria-labelledby="description-title"
        className={cn(
          dialogClassName({ size: "wide" }),
          "overflow-hidden p-0 open:flex open:flex-col",
        )}
      >
        <DialogHeader
          className="mb-0 shrink-0 border-b border-subtle px-6 py-4"
          aside={<CloseButton onClick={close} />}
        >
          <DialogTitle id="description-title">Description of #{number}</DialogTitle>
          <DialogDetail>{repository}</DialogDetail>
        </DialogHeader>
        <div
          ref={scroller}
          tabIndex={-1}
          role="document"
          className="min-h-0 flex-1 overflow-y-auto px-6 py-5 outline-none"
        >
          {!description && !error ? (
            <LoadingStatus>Reading the description from GitHub…</LoadingStatus>
          ) : null}
          {error ? (
            <div className="flex flex-col items-start gap-2">
              <Alert>{error}</Alert>
              <RetryButton onClick={() => setAttempt((n) => n + 1)} />
            </div>
          ) : null}
          {description ? (
            <div ref={body}>
              {description.body ? (
                <Markdown reading resolveMedia={resolveMedia} onOpenImage={setViewing}>
                  {description.body}
                </Markdown>
              ) : (
                <p className="text-tertiary">This pull request has no description.</p>
              )}
            </div>
          ) : null}
        </div>
        {description?.url ? (
          <DialogActions ruled className="shrink-0 px-6 py-3">
            <ActionLink
              variant="ghost"
              size="compact"
              href={description.url}
              target="_blank"
              rel="noreferrer"
            >
              View on GitHub
              <ExternalLinkIcon size={12} />
            </ActionLink>
          </DialogActions>
        ) : null}
      </dialog>
      {viewing ? (
        <ImageViewer
          image={viewing}
          label={viewing.alt ? `Image: ${viewing.alt}` : `Image from #${number}`}
          caption={
            viewing.alt ? <p className="text-base text-primary">{viewing.alt}</p> : undefined
          }
          onClose={() => {
            setViewing(null);
            scroller.current?.focus({ preventScroll: true });
          }}
        />
      ) : null}
    </>
  );
}
