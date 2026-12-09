import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { ViewerLink } from "@baum/viewer/navigation";
import { useEffect, useState } from "react";
import { appURL } from "../api";
import { NineDots } from "../nine-dots";
import { visibleTimeout } from "../visible-interval";
import {
  type IntelLanguage,
  type IntelStatus,
  LANGUAGE_SUPPORT_HREF,
  intelStatus,
  useCodeIntel,
} from "./code-intel-api";

const POLL_MS = 2000;
const SLOW_MS = 30_000;
/** How long a language that has become ready says so before it goes. */
export const READY_MS = 4000;
const BUSY = new Set<IntelLanguage["state"]>(["installing", "preparing", "starting", "indexing"]);
const WORD: Record<IntelLanguage["state"], string> = {
  installing: "Installing",
  preparing: "Starting",
  starting: "Starting",
  indexing: "Indexing",
  ready: "Ready",
  unavailable: "Unavailable",
  failed: "Failed",
};

/** When each review's language (`source|id`) was first seen ready since it
 *  last was not, kept for the page so that coming back to the tab does not
 *  say "ready" again. */
const readySince = new Map<string, number>();

/** Notes the languages that became ready, and forgets those that are not. */
function noteReady(source: string, status: IntelStatus, now: number) {
  for (const language of status.languages) {
    const key = `${source}|${language.id}`;
    if (language.state !== "ready") readySince.delete(key);
    else if (!readySince.has(key)) readySince.set(key, now);
  }
}

/** What each language of the pull request's code has: its server is
 *  starting, indexing or ready, or it cannot be (the reason in its tooltip;
 *  a missing server links to Settings › Reviews › Language support). A
 *  language says it is ready for `READY_MS`, then goes; the other states
 *  stay. Read while any is not ready; it never holds the diff back. */
export function IntelStatusLine() {
  const source = useCodeIntel();
  const [status, setStatus] = useState<IntelStatus | null>(null);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!source) return;
    let live = true;
    let cancel = () => {};
    let failures = 0;
    const abort = new AbortController();
    // Busy languages are read soon; ready ones, slowly, since a server stops
    // when idle or crashes; a failed read is tried again after a longer wait.
    const read = async () => {
      let wait = SLOW_MS;
      try {
        const next = await intelStatus(source, abort.signal);
        if (!live) return;
        failures = 0;
        const at = Date.now();
        noteReady(source, next, at);
        setNow(at);
        setStatus(next);
        if (next.languages.some((language) => BUSY.has(language.state))) wait = POLL_MS;
        else if (next.languages.length === 0) return;
      } catch {
        if (!live) return;
        failures += 1;
        wait = Math.min(SLOW_MS, POLL_MS * 2 ** failures);
      }
      cancel = visibleTimeout(() => void read(), wait);
    };
    void read();
    return () => {
      live = false;
      abort.abort();
      cancel();
    };
  }, [source]);
  const readyAt = (language: IntelLanguage) =>
    language.state === "ready" ? readySince.get(`${source}|${language.id}`) : undefined;
  const fresh = (language: IntelLanguage) => {
    const at = readyAt(language);
    return at === undefined || now - at < READY_MS;
  };
  // Hide each ready language when its time is up.
  const nextExpiry = status?.languages
    .map(readyAt)
    .filter((at): at is number => at !== undefined && now - at < READY_MS)
    .reduce<number | undefined>((soonest, at) => Math.min(soonest ?? at, at), undefined);
  useEffect(() => {
    if (nextExpiry === undefined) return;
    const timer = setTimeout(() => setNow(Date.now()), nextExpiry + READY_MS - Date.now());
    return () => clearTimeout(timer);
  }, [nextExpiry]);
  if (!status) return null;
  if (status.languages.length === 0)
    return status.unavailable ? (
      <p title={status.unavailable} className="px-2.5 text-xs text-tertiary">
        Code intelligence is off
      </p>
    ) : null;
  const shown = status.languages.filter(fresh);
  if (shown.length === 0) return null;
  return (
    <ul aria-label="Code intelligence" className="flex flex-wrap gap-x-3 gap-y-1 px-2.5">
      {shown.map((language) => {
        const reason = language.detail?.split("\n")[0];
        const setup = language.state === "unavailable" && language.missing;
        return (
          <li
            key={language.id}
            title={reason ?? `${language.label}: ${WORD[language.state].toLowerCase()}`}
            className="flex items-center gap-1.5 text-xs text-secondary"
          >
            {BUSY.has(language.state) ? (
              <NineDots size={12} />
            ) : (
              <span
                aria-hidden
                className={cn(
                  "size-1.5 rounded-full",
                  language.state === "ready"
                    ? "bg-status-positive"
                    : language.state === "failed"
                      ? "bg-status-critical"
                      : "bg-status-caution",
                )}
              />
            )}
            {language.label}
            {setup ? (
              <ViewerLink
                href={appURL(LANGUAGE_SUPPORT_HREF)}
                className={cn("text-link hover:underline", FOCUS_RING)}
              >
                Set up
              </ViewerLink>
            ) : (
              <span className="text-tertiary">{WORD[language.state].toLowerCase()}</span>
            )}
          </li>
        );
      })}
    </ul>
  );
}
