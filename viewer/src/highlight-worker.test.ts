import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { HighlightWorkerReply, HighlightWorkerRequest } from "./highlight";

/** One call to the stand-in for shiki: it stays loading until the test
 *  finishes it, then asks `wanted` as shiki does once its grammar is in. */
type Call = { code: string; finish: () => void };

const calls: Call[] = [];

vi.mock("./highlight-engine", () => {
  class TokenizeCancelled extends Error {}
  return {
    TokenizeCancelled,
    shikiTokens: (code: string, _lang: string, wanted: () => boolean = () => true) =>
      new Promise((resolve) => {
        calls.push({ code, finish: () => resolve(undefined) });
      }).then(() => {
        if (!wanted()) throw new TokenizeCancelled();
        return [[{ content: code }]];
      }),
  };
});

/** The worker's global scope: messages in, replies kept. */
class FakeScope extends EventTarget {
  replies: HighlightWorkerReply[] = [];
  postMessage(reply: HighlightWorkerReply) {
    this.replies.push(reply);
  }
  send(data: HighlightWorkerRequest) {
    this.dispatchEvent(new MessageEvent("message", { data }));
  }
}

let scope: FakeScope;

const job = (id: number): HighlightWorkerRequest => ({ id, code: `text ${id}`, lang: "go" });

beforeEach(async () => {
  calls.length = 0;
  scope = new FakeScope();
  vi.stubGlobal("self", scope);
  vi.resetModules();
  await import("./highlight.worker");
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("highlight worker", () => {
  it("starts one text at a time and drops one cancelled while another loads", async () => {
    scope.send(job(1));
    await vi.waitFor(() => expect(calls).toHaveLength(1));
    // Shiki is still loading for text 1: these wait in the queue.
    scope.send(job(2));
    scope.send(job(3));
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(calls).toHaveLength(1);
    scope.send({ cancel: 2 });
    calls[0]!.finish();
    await vi.waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1]!.code).toBe("text 3");
    calls[1]!.finish();
    await vi.waitFor(() => expect(scope.replies).toHaveLength(2));
    expect(scope.replies.map((reply) => reply.id)).toEqual([1, 3]);
  });

  it("does not tokenise or answer a text cancelled while its grammar loads", async () => {
    scope.send(job(1));
    await vi.waitFor(() => expect(calls).toHaveLength(1));
    scope.send({ cancel: 1 });
    scope.send(job(2));
    calls[0]!.finish();
    await vi.waitFor(() => expect(calls).toHaveLength(2));
    calls[1]!.finish();
    await vi.waitFor(() => expect(scope.replies).toHaveLength(1));
    expect(scope.replies[0]).toEqual({ id: 2, tokens: [[{ content: "text 2" }]] });
  });
});
