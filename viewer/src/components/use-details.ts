import { useCallback, useEffect, useRef, useState } from "react";

/** A detail by id: its answer, or that it is loading or failed. */
export type Known<S> = Record<string, S | { status: "loading" } | { status: "failed" }>;

/** Details read once per revision and kept, so closing and reopening one
 *  costs no request; a retry (`force`) reads one again. A read for a newer
 *  revision keeps the detail shown until its answer lands, so a log that
 *  changes often does not flash its open details back to loading. */
export function useDetails<S extends { status: string }>(
  read: (id: string, signal: AbortSignal) => Promise<S>,
  revision: number,
): [Known<S>, (id: string, force?: boolean) => void] {
  const [states, setStates] = useState<Known<S>>({});
  const shown = useRef(states);
  shown.current = states;
  // Each id's latest request, which alone may write its state: a newer one
  // (a new revision or a retry) aborts it.
  const requests = useRef(new Map<string, { revision: number; abort: AbortController }>());
  useEffect(
    () => () => {
      for (const each of requests.current.values()) each.abort.abort();
      // A remount of the effect reads them again rather than waiting on
      // aborted requests.
      requests.current.clear();
    },
    [],
  );
  const load = useCallback(
    (id: string, force = false) => {
      const previous = requests.current.get(id);
      if (previous?.revision === revision && !force) return;
      previous?.abort.abort();
      const request = { revision, abort: new AbortController() };
      requests.current.set(id, request);
      const set = (state: Known<S>[string]) => {
        if (requests.current.get(id) !== request) return;
        setStates((current) => ({ ...current, [id]: state }));
      };
      // An answer from an earlier revision stays until this one replaces it;
      // should this read fail, it stays.
      const status = shown.current[id]?.status;
      const refresh = !force && status !== undefined && status !== "loading" && status !== "failed";
      if (!refresh) set({ status: "loading" });
      read(id, request.abort.signal)
        .then(set)
        .catch(() => {
          if (!request.abort.signal.aborted && !refresh) set({ status: "failed" });
        });
    },
    [read, revision],
  );
  return [states, load];
}
