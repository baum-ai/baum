import { Fragment, useLayoutEffect, useRef, useState } from "react";
import { InlineMarkdown } from "@baum/viewer/components/markdown";
import { toneOf, type Tone } from "../document";
import "./visuals.css";

export function Text({ children }: { children: string }) {
  // Long plain names can sit in narrow columns. Let the browser wrap
  // between identifier parts before splitting a word. <wbr> leaves the
  // selected text intact. Keep text with markup on the Markdown path.
  if (
    /\S{15}/.test(children) &&
    /^[\p{L}\p{N} .,():/+_…-]+$/u.test(children) &&
    !/(?:^|\s)_/.test(children)
  ) {
    const pieces = children.split(/(?<=[/_])|(?<=\w\.)(?=\w)|(?<=[a-z])(?=[A-Z][a-z])/);
    if (pieces.length > 1)
      return (
        <span>
          {pieces.map((piece, i) => (
            <Fragment key={i}>
              {i > 0 ? <wbr /> : null}
              {piece}
            </Fragment>
          ))}
        </span>
      );
  }
  return <InlineMarkdown>{children}</InlineMarkdown>;
}

export function ordinal(n: number): string {
  return String(n).padStart(2, "0");
}

const meanings: Partial<Record<Tone, string>> = {
  new: "New",
  good: "Allowed or successful",
  bad: "Refused or failed",
  missing: "Missing",
  muted: "Outside this change",
};

/** A second signal for colour, shared by nodes, messages and outcomes. */
export function Mark({ tone }: { tone?: Tone }) {
  const name = toneOf(tone);
  const label = meanings[name];
  if (!label) return null;
  return (
    <span className="viz-mark" data-tone={name} title={label}>
      {name === "new" || name === "missing" ? (
        label
      ) : (
        <>
          <span className="sr-only">{label}</span>
          <svg viewBox="0 0 16 16" aria-hidden="true">
            <path
              d={name === "good" ? "M3 8l3 3 7-7" : name === "bad" ? "M4 4l8 8m0-8-8 8" : "M4 8h8"}
            />
          </svg>
        </>
      )}
    </span>
  );
}

/** Use only for layouts whose geometry depends on the available space. */
export function useRoom() {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return;
    const measure = () => setWidth(element.clientWidth);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return { ref, width };
}
