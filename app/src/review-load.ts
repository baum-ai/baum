import { useEffectEvent, useLayoutEffect, useRef } from "react";
import { appURL, pendingRequests, request } from "./api";
import { visibleInterval, visibleTimeout } from "./visible-interval";

type FetchTiming = { fetch: number; pending: number; send?: number; first?: number; end?: number };
type Outcome = "pending" | "committed" | "failed" | "left";

type Attempt = {
  number: number;
  document: FetchTiming;
  tiles?: FetchTiming;
  ready?: number;
  canceled?: number;
  reason?: "index" | "retry" | "left" | "replaced";
};

const sampleMs = 250;

function trackLoad(query: string) {
  const start = performance.now();
  const offset = (time = performance.now()) => Math.round(time - start);
  const load = crypto.getRandomValues(new Uint32Array(1))[0];
  const documentURL = new URL(appURL(`api/document?${query}`), location.href).href;
  const tilesURL = new URL(appURL(`api/tiles?${query}`), location.href).href;
  let attempts = 0;
  let aborts = 0;
  const reads: { began: number; attempt: Attempt }[] = [];
  let previousRevision = 0;
  let previousRetry = 0;
  let peakPending = pendingRequests();
  let lastTick = start;
  let maxDelay = 0;
  let delayedAt = 0;
  function sample() {
    const now = performance.now();
    const delay = Math.round(now - lastTick) - sampleMs;
    if (delay > maxDelay) {
      maxDelay = delay;
      delayedAt = offset(now);
    }
    lastTick = now;
    peakPending = Math.max(peakPending, pendingRequests());
  }
  const resetTick = () => {
    lastTick = performance.now();
  };
  document.addEventListener("visibilitychange", resetTick);
  const stopSampling = visibleInterval(sample, sampleMs);
  function fetchTiming() {
    const pending = pendingRequests();
    peakPending = Math.max(peakPending, pending);
    return { fetch: offset(), pending };
  }

  // A resource entry can arrive after a replacement read has started.
  function collect(entries: PerformanceEntry[]) {
    for (const entry of entries) {
      if (entry.name !== documentURL && entry.name !== tilesURL) continue;
      const read = reads.findLast(({ began }) => began <= entry.startTime);
      if (!read) continue;
      const { attempt } = read;
      if (attempt.canceled !== undefined && offset(entry.startTime) > attempt.canceled) continue;
      const timing = entry.name === documentURL ? attempt.document : attempt.tiles;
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
    sample();
    void request("api/debug/review-load", {
      load,
      outcome,
      elapsed,
      attempts,
      aborts,
      ...reads.at(-1)?.attempt,
      previous: reads.slice(0, -1).map(({ attempt }) => attempt),
      pending: pendingRequests(),
      peakPending,
      maxDelay,
      delayedAt,
    }).catch(() => {});
  }
  const stop = visibleTimeout(() => report("pending"), 2000);
  return {
    begin(signal: AbortSignal, revision: number, retry: number) {
      const previous = reads.at(-1)?.attempt;
      if (previous?.canceled !== undefined) {
        previous.reason =
          retry !== previousRetry ? "retry" : revision !== previousRevision ? "index" : "replaced";
      }
      previousRevision = revision;
      previousRetry = retry;
      const began = performance.now();
      const attempt: Attempt = { number: ++attempts, document: fetchTiming() };
      // Keep the first and latest reads even if refreshes never stop.
      if (reads.length === 16) reads.splice(1, 1);
      reads.push({ began, attempt });
      const canceled = () => {
        aborts++;
        attempt.canceled = offset();
        attempt.reason = "replaced";
      };
      signal.addEventListener("abort", canceled, { once: true });
      return {
        tiles() {
          if (!signal.aborted) attempt.tiles = fetchTiming();
        },
        ready() {
          signal.removeEventListener("abort", canceled);
          if (!signal.aborted) attempt.ready = offset();
        },
      };
    },
    finish(outcome: Outcome) {
      stop();
      stopSampling();
      document.removeEventListener("visibilitychange", resetTick);
      // Layout cleanup runs before the read effect aborts on unmount.
      const current = reads.at(-1)?.attempt;
      if (outcome === "left" && current && current.ready === undefined) {
        if (current.canceled === undefined) aborts++;
        current.canceled ??= offset();
        current.reason = "left";
      }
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
  return useEffectEvent((signal: AbortSignal, revision: number, retry: number) => {
    // A retry starts its fetch before setFailed(false) commits.
    if (state === "failed") current.current ??= trackLoad(query);
    return current.current?.begin(signal, revision, retry);
  });
}
