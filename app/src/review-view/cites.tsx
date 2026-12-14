import { useState } from "react";
import pluralize from "pluralize";
import { AnchorChips } from "@baum/viewer/components/review-parts";
import { CodeFileLink } from "@baum/viewer/components/code-file-link";
import { ChevronDownIcon } from "@baum/viewer/components/icons";
import {
  anchorFile,
  resolveAnchor,
  type Anchor,
  type ReviewDocument,
} from "@baum/viewer/review-document";

/** What a step, a risk or a tile rests on, folded into one quiet line ("3
 *  files") that opens its chips. The Code tab already pins each step and
 *  risk to the hunks it cites, so the citations stay out of the reading. */
export function Cites({
  document,
  anchors = [],
  preview = false,
}: {
  document: ReviewDocument;
  anchors: Anchor[] | undefined;
  preview?: boolean;
}) {
  const [open, setOpen] = useState(false);
  if (anchors.length === 0) return null;
  return (
    <div className="text-xs">
      <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((shown) => !shown)}
          className="inline-flex items-center gap-1 text-secondary hover:text-primary hover:underline"
          title={open ? "Collapse sources" : "Show all sources"}
        >
          {citesLabel(document, anchors)}
          {preview && (
            <ChevronDownIcon aria-hidden="true" className={open ? "size-4 rotate-180" : "size-4"} />
          )}
        </button>
        {preview && !open ? <SourceLinks document={document} anchors={anchors} /> : null}
      </div>
      {open ? <AnchorChips document={document} anchors={anchors} className="mt-1.5" /> : null}
    </div>
  );
}

/** A direct route to the first two cited locations on a diagram. Use
 * the same resolution and file navigation as the complete source list. */
function SourceLinks({ document, anchors }: { document: ReviewDocument; anchors: Anchor[] }) {
  const links = anchors.flatMap((a) => {
    const file = anchorFile(document, a);
    if (!file) return [];
    const basename = file.path.slice(file.path.lastIndexOf("/") + 1);
    const end = a.type === "hunk" ? a.lines?.[1] : undefined;
    const where = file.line ? ":" + file.line + (end && end > file.line ? "–" + end : "") : "";
    return [{ ...file, basename, where, a }];
  });
  return links.slice(0, 2).map(({ path, basename, line, where, a }, i) => {
    const ambiguous = links.some((other) => other.basename === basename && other.path !== path);
    return (
      <CodeFileLink
        key={i}
        path={path}
        line={line}
        href={resolveAnchor(document, a).href}
        title={path + where}
        className="inline-flex min-w-0 max-w-full items-center font-mono text-link hover:underline"
      >
        <span className="truncate">{ambiguous ? path : basename}</span>
        <span className="shrink-0">{where}</span>
      </CodeFileLink>
    );
  });
}

/** "2 files", "2 files and a prompt": the files the anchors name, each
 *  counted once, then whatever else they cite. */
function citesLabel(document: ReviewDocument, anchors: Anchor[]): string {
  const paths = new Set<string>();
  let others = 0;
  for (const anchor of anchors) {
    if (anchor.type === "hunk") {
      const hunk = document.index.hunks.find((each) => each.id === anchor.id);
      paths.add(hunk?.path ?? anchor.id);
    } else if (anchor.type === "file") paths.add(anchor.path);
    else others += 1;
  }
  const files = paths.size > 0 ? pluralize("file", paths.size, true) : "";
  const rest = others > 0 ? pluralize("source", others, true) : "";
  return files && rest ? `${files} and ${rest}` : files || rest;
}
