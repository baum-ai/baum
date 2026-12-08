import {
  createContext,
  Fragment,
  memo,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import ReactMarkdown, { type Components, type Options } from "react-markdown";
import rehypeRaw from "rehype-raw";
import rehypeSanitize from "rehype-sanitize";
import remarkBreaks from "remark-breaks";
import remarkGfm from "remark-gfm";
import {
  highlightCode,
  languageForFence,
  withinHighlightLimits,
  type HighlightedLine,
  type Lang,
} from "../highlight";
import type { ReviewRef } from "../review-document";
import { chipLinkClass } from "./chip-classes";
import { cn, FOCUS_RING } from "./classnames";
import { CodeFileLink } from "./code-file-link";
import { CodeColourVariables, useColourVariables } from "./code-colour-variables";
import { HighlightedText } from "./highlighted-text";
import { useReviewHunks, useReviewRefs, type ReviewHunk } from "./review-contexts";
import { ReviewRefChip } from "./review-ref-chip";

const REMARK_PLUGINS = [remarkGfm, remarkBreaks];
const INLINE_REMARK_PLUGINS = [remarkGfm];
const SANITIZE_ONLY = [rehypeSanitize];
/** Without a `<` there is no raw HTML node, so `rehype-raw` has nothing to
 *  parse. A `|` stands for a GFM table, whose whitespace between rows
 *  `rehype-raw` rewrites, so those keep it and render exactly as before. */
const NEEDS_RAW = /[<|]/;
const REHYPE_PLUGINS = [
  // GitHub comments routinely mix raw HTML into the markdown — bold tags,
  // `<details>` disclosures, automation markers hidden in HTML comments. Left
  // unparsed, React Markdown cannot tell an element from text and prints the
  // whole tag literally; `rehype-raw` parses it into real nodes instead
  // (which is also what makes an HTML comment disappear instead of printing).
  // `rehype-sanitize`'s default schema is itself modelled on GitHub's own
  // allow-list, so it keeps that formatting while dropping anything that
  // could execute — `<script>`, event handlers, `javascript:` links — none
  // of it authored by us. React Markdown never uses `dangerouslySetInnerHTML`,
  // so this is the only path raw HTML in a comment can reach the page.
  rehypeRaw,
  rehypeSanitize,
];

/** A hunk ID as a generated review sometimes writes it into its prose, beside
 *  the anchors that cite it properly. */
const HUNK_ID = /\bh_[0-9a-f]{12}\b/;

/** Every ID of a review that its prose may name, in the forms a review writes
 *  them: a hunk, a risk, evidence, a decision or a section, a check, a review
 *  thread, a session, and a comment as "comment 123". */
const REF_TOKEN = new RegExp(
  [
    HUNK_ID.source,
    String.raw`\b(?:rsk|ev|dec|sec)_[a-z0-9_]+\b`,
    String.raw`\b(?:check_run|status):\d+\b`,
    String.raw`\bchk_[A-Za-z0-9]+\b`,
    String.raw`\bPRRT_[A-Za-z0-9_-]+`,
    String.raw`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`,
    String.raw`\b[Cc]omment (\d+)\b`,
  ].join("|"),
);
const REF_TOKENS = new RegExp(REF_TOKEN.source, "g");
/** A code span that is a whole reference, or only a comment's number. */
const REF_SPAN = new RegExp(`^(?:${REF_TOKEN.source}|(\\d+))$`);
/** Whether text may hold a reference, for the cheap check before parsing. */
const MAY_REFER = new RegExp(`${REF_TOKEN.source}|\`\\d+\``);

type HastText = { type: "text"; value: string };
type HastElement = {
  type: "element";
  tagName: string;
  properties: Record<string, unknown>;
  children: HastNode[];
};
type HastNode =
  | HastText
  | HastElement
  | { type: "root" | "comment" | "doctype"; children?: HastNode[] };

/** The key a review's reference map knows a token by: a comment's number is
 *  `comment:<number>`, any other token is its own ID. */
function refKey(token: string, comment: string | undefined): string {
  return comment ? `comment:${comment}` : token;
}

function refNode(property: "dataHunkRef" | "dataRef", key: string, text: string): HastElement {
  return {
    type: "element",
    tagName: "a",
    properties: { [property]: key },
    children: [{ type: "text", value: text }],
  };
}

/** Turns each ID the review knows in the text, bare or as a whole code span,
 *  into a link the `a` component renders as a chip: a hunk as its file and
 *  line, anything else (an item, a check, a thread, a comment, a session) as
 *  what it is. It runs after sanitising, so only this pass makes such links:
 *  a comment's own `data-*` attributes never survive. Links and code blocks
 *  keep their text, and an unknown ID stays as written. */
function rehypeReviewRefs(
  hunks: ReadonlyMap<string, ReviewHunk> | null,
  refs: ReadonlyMap<string, ReviewRef> | null,
) {
  const link = (token: string, comment: string | undefined): HastElement | null => {
    if (/^h_[0-9a-f]{12}$/.test(token)) {
      return hunks?.has(token) ? refNode("dataHunkRef", token, token) : null;
    }
    const key = refKey(token, comment);
    return refs?.has(key) ? refNode("dataRef", key, token) : null;
  };
  const split = (value: string): HastNode[] | null => {
    const parts: HastNode[] = [];
    let last = 0;
    for (const match of value.matchAll(REF_TOKENS)) {
      const node = link(match[0], match[1]);
      if (!node) continue;
      if (match.index > last) parts.push({ type: "text", value: value.slice(last, match.index) });
      parts.push(node);
      last = match.index + match[0].length;
    }
    if (last === 0) return null;
    if (last < value.length) parts.push({ type: "text", value: value.slice(last) });
    return parts;
  };
  const walk = (node: HastNode) => {
    if (node.type === "text" || !node.children) return;
    node.children = node.children.flatMap((child): HastNode[] => {
      if (child.type === "text") return split(child.value) ?? [child];
      if (child.type !== "element") return [child];
      if (child.tagName === "a" || child.tagName === "pre") return [child];
      if (child.tagName === "code") {
        const [only] = child.children;
        const text = child.children.length === 1 && only?.type === "text" ? only.value.trim() : "";
        const match = REF_SPAN.exec(text);
        if (!match) return [child];
        // Digits alone name a comment.
        const chip = /^\d+$/.test(text) ? link(text, text) : link(match[0], match[1]);
        return [chip ?? child];
      }
      walk(child);
      return [child];
    });
  };
  return () => (tree: HastNode) => walk(tree);
}

type RehypePlugin = NonNullable<Options["rehypePlugins"]>[number];

/** A hunk the prose names, as a chip for its file and first line that opens
 *  the file view, or the diff on GitHub where the file view cannot. */
function HunkRef({ id }: { id: string }) {
  const hunk = useReviewHunks()?.get(id);
  if (!hunk) return <code>{id}</code>;
  const name = hunk.path.slice(hunk.path.lastIndexOf("/") + 1);
  return (
    <CodeFileLink
      path={hunk.path}
      line={hunk.line}
      href={hunk.href}
      title={hunk.title}
      // Clickable even in prose laid over a row's own link with pointer
      // events off (the risks overview), where only `a` gets them back.
      className={cn(chipLinkClass, "pointer-events-auto mx-0.5 align-baseline font-mono")}
    >
      {hunk.line ? `${name}:${hunk.line}` : name}
    </CodeFileLink>
  );
}

const linesText = (lines: readonly HighlightedLine[]) =>
  lines.map((line) => line.map((token) => token.content).join("")).join("\n");

/** The text of a code block's children when they are only text, else null: a
 *  block holding raw HTML elements is rendered as it is, never as a string. */
function textOf(children: ReactNode): string | null {
  if (typeof children === "string") return children;
  if (Array.isArray(children) && children.every((child) => typeof child === "string")) {
    return children.join("");
  }
  return null;
}

/** A fenced block in a known language. It renders the plain text on the server
 *  and the first client render, then colours it once the highlighter is ready;
 *  the text never changes, so nothing shifts. The tokens are only ever
 *  rendered as React text and `var(--syntax-*)` colours, never as markup. */
function HighlightedCodeBlock({
  code,
  lang,
  className,
}: {
  code: string;
  lang: Lang;
  className?: string;
}) {
  const [result, setResult] = useState<{ key: string; lines: HighlightedLine[] } | null>(null);
  const key = `${lang}\0${code}`;

  useEffect(() => {
    let current = true;
    void highlightCode(code, lang).then((lines) => {
      // Tokens that do not add up to the source would change what is shown.
      if (current && lines && linesText(lines) === code) setResult({ key, lines });
    });
    return () => {
      current = false;
    };
    // `key` stands for `lang` and `code`.
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  const codeLines = useMemo(() => code.split("\n"), [code]);
  const variables = useColourVariables(codeLines);
  const lines = result?.key === key ? result.lines : null;
  if (!lines) return <code className={className}>{code}</code>;
  return (
    <code className={className}>
      <CodeColourVariables value={variables}>
        {lines.map((tokens, index) => (
          <Fragment key={index}>
            {index > 0 ? "\n" : null}
            <HighlightedText text={tokens.map((token) => token.content).join("")} tokens={tokens} />
          </Fragment>
        ))}
      </CodeColourVariables>
    </code>
  );
}

/** Code outside Markdown (a code tile's excerpt), coloured as a fenced block
 *  is when `lang` is a language the highlighter knows and the code is within
 *  the limits; plain otherwise. */
export function HighlightedCode({
  code,
  lang,
  className,
}: {
  code: string;
  lang: Lang | null;
  className?: string;
}) {
  return lang && withinHighlightLimits(code.split("\n").length, code.length) ? (
    <HighlightedCodeBlock code={code} lang={lang} className={className} />
  ) : (
    <code className={className}>{code}</code>
  );
}

/** A fenced block's code, coloured when its fence names a language the
 *  highlighter knows and it is within the limits. */
function codeBlock(className: string | undefined, children: ReactNode) {
  // Only a fence's own `language-*` class names a language.
  const info = /(?:^|\s)language-(\S+)/.exec(className ?? "")?.[1];
  const lang = languageForFence(info);
  const code = textOf(children);
  // Over the limits it never schedules highlighting.
  const highlight =
    lang && code !== null && withinHighlightLimits(code.split("\n").length, code.length);
  return highlight ? (
    <HighlightedCodeBlock code={code} lang={lang} className={className} />
  ) : (
    <code className={className}>{children}</code>
  );
}

const COMPONENTS: Components = {
  a: ({ href, children, node }) => {
    const hunk = node?.properties?.dataHunkRef;
    if (typeof hunk === "string") return <HunkRef id={hunk} />;
    const ref = node?.properties?.dataRef;
    if (typeof ref === "string") return <ReviewRefChip refKey={ref} />;
    return (
      <a href={href} target="_blank" rel="noreferrer" className="text-link underline">
        {children}
      </a>
    );
  },
  // No pre-wrap: `remark-breaks` turns each line break into a <br> and keeps
  // the newline after it as text, so preserving whitespace would break twice.
  p: ({ children }) => <p>{children}</p>,
  ul: ({ children }) => <ul className="list-disc space-y-1 pl-5">{children}</ul>,
  ol: ({ children }) => <ol className="list-decimal space-y-1 pl-5">{children}</ol>,
  li: ({ children }) => <li>{children}</li>,
  hr: () => <hr className="border-subtle" />,
  blockquote: ({ children }) => (
    <blockquote className="border-l-2 border-default pl-3 text-secondary">{children}</blockquote>
  ),
  h1: ({ children }) => <p className="font-semibold">{children}</p>,
  h2: ({ children }) => <p className="font-semibold">{children}</p>,
  h3: ({ children }) => <p className="font-medium">{children}</p>,
  pre: ({ children }) => (
    <pre className="overflow-x-auto rounded-sm bg-code-fill p-2 text-base">{children}</pre>
  ),
  // React Markdown stopped passing an `inline` flag, and a fenced block
  // without a language sits in the exact same `className`-less state as an
  // inline span. A backtick span cannot itself contain a literal newline, so
  // that — not the class — is what actually tells them apart: a block keeps
  // its language class (if any) and leaves the box styling to `pre` above;
  // only a genuinely inline span gets its own pill.
  code: ({ className, children }) => {
    if (String(children).includes("\n")) return codeBlock(className, children);
    return <code className="rounded-sm bg-code-fill px-1 py-0.5 text-base">{children}</code>;
  },
  // A comment body usually breaks anywhere so a long path cannot widen the
  // pane; a table cell inheriting that shrinks to a letter a line on a phone.
  // It keeps whole words instead and scrolls inside its own positioned box.
  table: ({ children }) => (
    <div className="relative overflow-x-auto">
      <table className="text-base [overflow-wrap:normal]">{children}</table>
    </div>
  ),
  th: ({ children }) => (
    <th className="border border-subtle px-2 py-1 text-left font-medium">{children}</th>
  ),
  td: ({ children }) => <td className="border border-subtle px-2 py-1">{children}</td>,
  details: ({ children }) => (
    <details className="rounded-sm border border-subtle p-2">{children}</details>
  ),
  summary: ({ children }) => <summary className="cursor-pointer font-medium">{children}</summary>,
  // A comment's body is contributor-controlled, unmoderated text — an
  // `<img src>` in it would fetch that URL the moment this pane opens,
  // before anyone chose to look at anything, handing whoever controls the
  // URL the reviewer's IP and confirmation that they opened this (possibly
  // private) review. GitHub's own renderer avoids exactly this by proxying
  // every image through camo; nothing here does that, so this stays inert
  // text rather than fetching. It also deliberately isn't a link: GitHub
  // comments routinely use an image as the clickable face of a real link
  // (a bot's "Open in ..." badge), and a nested `<a>` here would split that
  // link in two instead of just adding an image-viewing shortcut. "View on
  // GitHub" on the comment above already opens the real, camo-proxied image.
  img: ({ alt }) => (
    <span className="inline-block rounded-sm border border-subtle px-2 py-1 text-tertiary italic">
      {alt || "Image"}
    </span>
  ),
};

/** Long text read on its own, such as an agent's reply in a transcript:
 *  headings set apart in the heading font with more room above them than
 *  below, code spans on a fainter fill, quieter list markers, and lists
 *  spaced by depth. */
const READING_COMPONENTS: Components = {
  ...COMPONENTS,
  // A reply's title, over the sections a level down: heavier, and ruled off.
  h1: ({ children }) => (
    <h3 className="mt-6 border-b border-subtle pb-2 font-(family-name:--font-heading) text-lg font-extrabold text-primary first:mt-0">
      {children}
    </h3>
  ),
  h2: ({ children }) => (
    <h3 className="mt-6 font-(family-name:--font-heading) text-lg font-bold text-primary first:mt-0">
      {children}
    </h3>
  ),
  h3: ({ children }) => (
    <h4 className="mt-5 text-base font-semibold text-primary first:mt-0">{children}</h4>
  ),
  h4: ({ children }) => (
    <h5 className="mt-4 text-base font-semibold text-primary first:mt-0">{children}</h5>
  ),
  ul: ({ children }) => (
    <ul className="list-disc space-y-1.5 pl-5 marker:text-tertiary [&_ol]:mt-1 [&_ol]:space-y-1 [&_ul]:mt-1 [&_ul]:space-y-1">
      {children}
    </ul>
  ),
  ol: ({ children }) => (
    <ol className="list-decimal space-y-1.5 pl-5 marker:text-tertiary [&_ol]:mt-1 [&_ol]:space-y-1 [&_ul]:mt-1 [&_ul]:space-y-1">
      {children}
    </ol>
  ),
  // Cells start at the top, the header on a faint fill. A path in a cell
  // breaks after its slashes (pathBreaks), so its column stays narrow
  // without splitting a name.
  table: ({ children }) => (
    <div className="relative overflow-x-auto">
      <table className="w-full border-collapse text-base [overflow-wrap:normal]">{children}</table>
    </div>
  ),
  th: ({ children }) => (
    <th className="border border-subtle bg-code-fill px-3 py-2 text-left align-bottom font-semibold">
      {children}
    </th>
  ),
  td: ({ children }) => (
    <td className="min-w-32 border border-subtle px-3 py-2 align-top">{children}</td>
  ),
  code: ({ className, children }) => {
    if (String(children).includes("\n")) return codeBlock(className, children);
    return (
      <code className="rounded-xs bg-code-fill px-1 py-px font-mono text-base text-primary">
        {pathBreaks(children)}
      </code>
    );
  },
};

/** A code span's text with a break allowed after each slash, so a long path
 *  wraps between its folders rather than overflowing or splitting a name. */
function pathBreaks(children: ReactNode): ReactNode {
  const text = textOf(children);
  if (text === null || !text.includes("/")) return children;
  return text.split(/(?<=\/)/).map((part, index) => (
    <Fragment key={index}>
      {index > 0 ? <wbr /> : null}
      {part}
    </Fragment>
  ));
}

/** A locally served image or video clip a host resolved for a Markdown URL
 *  (such as a pull request description's captured attachment). Without a
 *  resolver, Markdown keeps images as inert text so contributor-supplied URLs
 *  are never fetched automatically. */
export type ResolvedMarkdownMedia = {
  src: string;
  alt?: string;
  width?: number;
  height?: number;
  video?: boolean;
};

export type MarkdownImageOpen = {
  src: string;
  alt: string;
  width?: number;
  height?: number;
};

/** True while rendering inside a link, so a resolved image does not nest a
 *  button inside an anchor. */
const InsideLinkContext = createContext(false);

function InertImage({ alt }: { alt?: string }) {
  return (
    <span className="inline-block rounded-sm border border-subtle px-2 py-1 text-tertiary italic">
      {alt || "Image"}
    </span>
  );
}

/** A resolved Markdown image drawn from the host's stored copy, falling back
 *  to its alt text when it fails to load. Clicking opens it full size when
 *  `onOpen` is supplied and the image is not inside a link. */
function MarkdownImage({
  src,
  alt,
  width,
  height,
  onOpen,
}: {
  src: string;
  alt: string;
  width?: number;
  height?: number;
  onOpen?: (image: MarkdownImageOpen) => void;
}) {
  const [failed, setFailed] = useState(false);
  const insideLink = useContext(InsideLinkContext);
  useEffect(() => {
    setFailed(false);
  }, [src]);
  if (failed) return <InertImage alt={alt} />;
  const image = (
    <img
      src={src}
      alt={alt}
      width={width}
      height={height}
      loading="lazy"
      onError={() => setFailed(true)}
      className={cn(
        "block h-auto max-h-[min(32rem,60vh)] w-auto max-w-full bg-surface-sunken",
        insideLink || !onOpen ? "my-2 rounded-md border border-default" : "",
      )}
    />
  );
  if (insideLink || !onOpen) return image;
  return (
    <button
      type="button"
      aria-label={`View full size: ${alt || "Image"}`}
      onClick={() => onOpen({ src, alt, width, height })}
      className={cn(
        "my-2 block max-w-full cursor-zoom-in overflow-hidden rounded-md border border-default bg-surface-sunken text-left transition-opacity hover:opacity-95",
        FOCUS_RING,
      )}
    >
      {image}
    </button>
  );
}

export const Markdown = memo(function Markdown({
  children,
  className,
  title,
  html = true,
  reading = false,
  resolveMedia,
  onOpenImage,
}: {
  children: string;
  className?: string;
  title?: string;
  /** Parses raw HTML into elements, as GitHub does in a comment. Off for
   *  text that talks about markup rather than containing it, such as an
   *  agent's reply naming `<Button>`: the tag then reads as written. */
  html?: boolean;
  /** Long text read on its own (READING_COMPONENTS). */
  reading?: boolean;
  /** Resolves a Markdown image or bare video URL to a host-served copy.
   *  Unresolved URLs stay inert text and are never fetched. */
  resolveMedia?: (url: string) => ResolvedMarkdownMedia | null;
  /** Opens a resolved Markdown image at full size when clicked. */
  onOpenImage?: (image: MarkdownImageOpen) => void;
}) {
  const hunks = useReviewHunks();
  const refs = useReviewRefs();
  const sanitize = html ? (NEEDS_RAW.test(children) ? REHYPE_PLUGINS : SANITIZE_ONLY) : [];
  const rehypePlugins =
    (hunks?.size || refs?.size) && MAY_REFER.test(children)
      ? [...sanitize, rehypeReviewRefs(hunks, refs) as RehypePlugin]
      : html
        ? sanitize
        : undefined;
  const baseComponents = reading ? READING_COMPONENTS : COMPONENTS;
  const components = useMemo<Components>(() => {
    if (!resolveMedia) return baseComponents;
    return {
      ...baseComponents,
      a: ({ href, children: linkChildren, node }) => {
        const hunk = node?.properties?.dataHunkRef;
        if (typeof hunk === "string") return <HunkRef id={hunk} />;
        const ref = node?.properties?.dataRef;
        if (typeof ref === "string") return <ReviewRefChip refKey={ref} />;
        // GitHub embeds uploaded clips in Markdown as bare URLs on their own
        // line; show a captured clip in place rather than as a raw link.
        if (href && textOf(linkChildren)?.trim() === href.trim()) {
          const resolved = resolveMedia(href);
          if (resolved?.video) {
            return (
              <video
                src={resolved.src}
                aria-label={resolved.alt || "Video"}
                width={resolved.width}
                height={resolved.height}
                controls
                muted
                preload="metadata"
                className="my-2 block h-auto max-h-[min(32rem,60vh)] w-auto max-w-full rounded-md border border-default bg-surface-sunken"
              />
            );
          }
        }
        return (
          <a href={href} target="_blank" rel="noreferrer" className="text-link underline">
            <InsideLinkContext.Provider value={true}>{linkChildren}</InsideLinkContext.Provider>
          </a>
        );
      },
      img: ({ src, alt }) => {
        const resolved = src ? resolveMedia(src) : null;
        if (!resolved || resolved.video) return <InertImage alt={alt} />;
        return (
          <MarkdownImage
            src={resolved.src}
            alt={alt || resolved.alt || ""}
            width={resolved.width}
            height={resolved.height}
            onOpen={onOpenImage}
          />
        );
      },
    };
  }, [baseComponents, resolveMedia, onOpenImage]);
  return (
    <div className={cn(reading ? "space-y-3" : "space-y-2", className)} title={title}>
      {/* GitHub renders every line break in a comment body, not only ones
       *  followed by a blank line or two trailing spaces the way strict
       *  CommonMark does. Without `remark-breaks`, an ordinarily-typed
       *  multi-line comment collapses into a single run-on paragraph. */}
      <ReactMarkdown
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={rehypePlugins}
        components={components}
      >
        {children}
      </ReactMarkdown>
    </div>
  );
});

const INLINE_ELEMENTS = ["p", "strong", "em", "del", "code", "a", "br"];

const INLINE_COMPONENTS: Components = {
  // Paragraphs run together as one line of text: the inline form sits inside
  // a heading, a button or a sentence, where a block would not belong.
  // A space joins a paragraph to the one before it, so the line never ends
  // in one.
  p: ({ children, node }) => (
    <>
      {node?.position?.start.offset ? " " : null}
      {children}
    </>
  ),
  // Text only: inside a button or a link a nested link is invalid, and the
  // row it sits in already leads somewhere.
  a: ({ children }) => <>{children}</>,
  br: () => " ",
  code: ({ children }) => <code className="rounded-sm bg-code-fill px-1 py-0.5">{children}</code>,
};

/** Markdown for a short line inside other text, a heading or a button: the
 *  emphasis, strikethrough and code spans render, links read as their text,
 *  and anything block-level (lists, headings, quotes, fences) is unwrapped
 *  into its text. Raw HTML stays text. */
export const InlineMarkdown = memo(function InlineMarkdown({
  children,
  className,
}: {
  children: string;
  className?: string;
}) {
  return (
    <span className={className}>
      <ReactMarkdown
        remarkPlugins={INLINE_REMARK_PLUGINS}
        allowedElements={INLINE_ELEMENTS}
        unwrapDisallowed
        components={INLINE_COMPONENTS}
      >
        {children}
      </ReactMarkdown>
    </span>
  );
});
