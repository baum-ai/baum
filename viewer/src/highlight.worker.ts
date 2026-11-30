/// <reference lib="webworker" />
import type { HighlightWorkerReply, HighlightWorkerRequest } from "./highlight";
import { shikiTokens } from "./highlight-engine";

/** Tokenises off the page's main thread, one text at a time in the order they
 *  came. Each text starts in a task of its own, so a cancel sent while texts
 *  wait is read before they start and they are dropped. A text already being
 *  tokenised runs to its end. */

const scope = self as unknown as DedicatedWorkerGlobalScope;
const queue: Extract<HighlightWorkerRequest, { code: string }>[] = [];
const cancelled = new Set<number>();
let scheduled = false;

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
  if (scheduled || queue.length === 0) return;
  scheduled = true;
  setTimeout(() => {
    scheduled = false;
    void next().finally(schedule);
  }, 0);
}

async function next() {
  const job = queue.shift();
  if (!job) return;
  if (cancelled.delete(job.id)) return;
  let reply: HighlightWorkerReply;
  try {
    reply = { id: job.id, tokens: await shikiTokens(job.code, job.lang) };
  } catch (error) {
    reply = { id: job.id, error: error instanceof Error ? error.message : String(error) };
  }
  cancelled.delete(job.id);
  // The page that started the worker has no target origin to name.
  // oxlint-disable-next-line unicorn/require-post-message-target-origin
  scope.postMessage(reply);
}
