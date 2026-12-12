import { useEffectEvent, useLayoutEffect, useRef } from "react";
import { appURL, request } from "./api";
import { visibleTimeout } from "./visible-interval";

type FetchTiming = { fetch: number; send?: number; first?: number; end?: number };
type Outcome = "pending" | "committed" | "failed" | "left";

// One clock for the whole placeholder, including reads interrupted by index
// refreshes. Only the most recent attempt's resource timings are retained.
function trackLoad(query: string) {
  const start = performance.now();
  const offset = (time = performance.now()) => Math.round(time - start);
  const load = crypto.getRandomValues(new Uint32Array(1))[0];
  const documentURL = new URL(appURL(`api/document?${query}`), location.href).href;
  const tilesURL = new URL(appURL(`api/tiles?${query}`), location.href).href;
  let attempts = 0;
  let aborts = 0;
  let ready: number | undefined;
  let doc: FetchTiming | undefined;
  let tiles: FetchTiming | undefined;
  let began = start;

  // Vite can fill the resource timing buffer before the page opens. Observe
  // only during this load and drain queued entries before the commit report.
  function collect(entries: PerformanceEntry[]) {
    for (const entry of entries) {
      if (entry.startTime < began) continue;
      const timing = entry.name === documentURL ? doc : entry.name === tilesURL ? tiles : undefined;
      if (!timing) continue;
      const resource = entry as PerformanceResourceTiming;
      if (resource.requestStart) timing.send = offset(resource.requestStart);
      if (resource.responseStart) timing.first = offset(resource.responseStart);
      if (resource.responseEnd) timing.end = offset(resource.responseEnd);
    }
  }
  const observer =
    typeof PerformanceObserver !== "undefined" &&
    PerformanceObserver.supportedEntryTypes?.includes("resource")
      ? new PerformanceObserver((list) => collect(list.getEntries()))
      : undefined;
  observer?.observe({ type: "resource" });

  function report(outcome: Outcome) {
    const elapsed = offset();
    if (elapsed < 2000 || document.hidden) return;
    if (observer) collect(observer.takeRecords());
    void request("api/debug/review-load", {
      load,
      outcome,
      elapsed,
      attempts,
      aborts,
      document: doc,
      tiles,
      ready,
    }).catch(() => {});
  }
  const stop = visibleTimeout(() => report("pending"), 2000);
  return {
    begin(signal: AbortSignal) {
      attempts++;
      began = performance.now();
      doc = { fetch: offset(began) };
      tiles = undefined;
      ready = undefined;
      const canceled = () => aborts++;
      signal.addEventListener("abort", canceled, { once: true });
      return {
        tiles() {
          if (!signal.aborted) tiles = { fetch: offset() };
        },
        ready() {
          signal.removeEventListener("abort", canceled);
          if (!signal.aborted) ready = offset();
        },
      };
    },
    finish(outcome: Outcome) {
      stop();
      report(outcome);
      observer?.disconnect();
    },
  };
}

export function useReviewLoad(query: string, state: "loading" | "committed" | "failed" | "left") {
  const current = useRef<ReturnType<typeof trackLoad> | null>(null);
  useLayoutEffect(() => {
    if (state === "loading") current.current ??= trackLoad(query);
    else {
      current.current?.finish(state);
      current.current = null;
    }
  }, [query, state]);
  useLayoutEffect(
    () => () => {
      current.current?.finish("left");
      current.current = null;
    },
    [],
  );
  return useEffectEvent((signal: AbortSignal) => {
    // A retry starts its fetch before setFailed(false) commits.
    if (state === "failed") current.current ??= trackLoad(query);
    return current.current?.begin(signal);
  });
}
