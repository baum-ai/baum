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

/** What each language of the pull request's code has: its server is
 *  starting, indexing or ready, or it cannot be (the reason in its tooltip;
 *  a missing server links to Settings › Reviews › Language support).
 *  Read while any is not ready; it never holds the diff back. */
export function IntelStatusLine() {
  const source = useCodeIntel();
  const [status, setStatus] = useState<IntelStatus | null>(null);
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
  if (!status) return null;
  if (status.languages.length === 0)
    return status.unavailable ? (
      <p title={status.unavailable} className="px-2.5 text-xs text-tertiary">
        Code intelligence is off
      </p>
    ) : null;
  return (
    <ul aria-label="Code intelligence" className="flex flex-wrap gap-x-3 gap-y-1 px-2.5">
      {status.languages.map((language) => {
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
