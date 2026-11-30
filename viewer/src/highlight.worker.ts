/// <reference lib="webworker" />
import type { HighlightWorkerReply, HighlightWorkerRequest } from "./highlight";
import { shikiTokens, TokenizeCancelled } from "./highlight-engine";

/** Tokenises off the page's main thread, one text at a time in the order they
 *  came: the next text starts only once the one before has settled, so texts
 *  wait in the queue while shiki or a grammar loads. Each starts in a task of
 *  its own, so a cancel sent while texts wait is read before they start and
 *  they are dropped; a text cancelled while its grammar loads is dropped once
 *  it has loaded. A text already being tokenised runs to its end. */

const scope = self as unknown as DedicatedWorkerGlobalScope;
const queue: Extract<HighlightWorkerRequest, { code: string }>[] = [];
const cancelled = new Set<number>();
/** Set from the moment a text is scheduled until it has settled. */
let busy = false;

scope.addEventListener("message", (event: MessageEvent<HighlightWorkerRequest>) => {
  const message = event.data;
  if ("cancel" in message) {
    cancelled.add(message.cancel);
    return;
  }
  queue.push(message);
  schedule();
});

function schedule() {
  if (busy || queue.length === 0) return;
  busy = true;
  setTimeout(() => {
    void next().finally(() => {
      busy = false;
      schedule();
    });
  }, 0);
}

async function next() {
  const job = queue.shift();
  if (!job) return;
  try {
    if (cancelled.has(job.id)) return;
    let reply: HighlightWorkerReply;
    try {
      const tokens = await shikiTokens(job.code, job.lang, () => !cancelled.has(job.id));
      reply = { id: job.id, tokens };
    } catch (error) {
      // The page has already given up on a cancelled text.
      if (error instanceof TokenizeCancelled) return;
      reply = { id: job.id, error: error instanceof Error ? error.message : String(error) };
    }
    // The page that started the worker has no target origin to name.
    // oxlint-disable-next-line unicorn/require-post-message-target-origin
    scope.postMessage(reply);
  } finally {
    cancelled.delete(job.id);
  }
}
