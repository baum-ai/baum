import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { HighlightWorkerReply, HighlightWorkerRequest } from "./highlight";

/** Stands in for the highlight worker: keeps what the page sends and lets a
 *  test answer, or fail as a worker that cannot load does. */
class FakeWorker extends EventTarget {
  static last: FakeWorker | null = null;
  sent: HighlightWorkerRequest[] = [];
  terminated = false;

  constructor() {
    super();
    FakeWorker.last = this;
  }

  postMessage(message: HighlightWorkerRequest) {
    this.sent.push(message);
  }

  reply(data: HighlightWorkerReply) {
    this.dispatchEvent(new MessageEvent("message", { data }));
  }

  fail() {
    this.dispatchEvent(new Event("error"));
  }

  terminate() {
    this.terminated = true;
  }
}

const jobs = (worker: FakeWorker) =>
  worker.sent.filter(
    (message): message is Extract<HighlightWorkerRequest, { code: string }> => "code" in message,
  );

/** The module afresh, so each test starts without a worker. */
async function load() {
  vi.resetModules();
  return import("./highlight");
}

beforeEach(() => {
  FakeWorker.last = null;
  vi.stubGlobal("Worker", FakeWorker);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("highlighting in a worker", () => {
  it("sends the text to the worker and answers with its tokens", async () => {
    const { highlightCode } = await load();
    const pending = highlightCode("const a = 1", "typescript");
    await vi.waitFor(() => expect(jobs(FakeWorker.last!)).toHaveLength(1));
    const [job] = jobs(FakeWorker.last!);
    expect(job).toMatchObject({ code: "const a = 1", lang: "typescript" });
    FakeWorker.last!.reply({ id: job!.id, tokens: [[{ content: "const a = 1", color: "red" }]] });
    expect(await pending).toEqual([[{ content: "const a = 1", color: "red" }]]);
  });

  it("asks the worker to drop a text the page no longer wants", async () => {
    const { highlightCode } = await load();
    const abort = new AbortController();
    const pending = highlightCode("let b = 2", "typescript", abort.signal);
    await vi.waitFor(() => expect(jobs(FakeWorker.last!)).toHaveLength(1));
    const [job] = jobs(FakeWorker.last!);
    abort.abort();
    expect(await pending).toBeNull();
    expect(FakeWorker.last!.sent).toContainEqual({ cancel: job!.id });
    // A late answer for it is ignored.
    FakeWorker.last!.reply({ id: job!.id, tokens: [] });
  });

  it("is null when the worker could not tokenise the text", async () => {
    const { highlightCode } = await load();
    const pending = highlightCode("var c = 3", "typescript");
    await vi.waitFor(() => expect(jobs(FakeWorker.last!)).toHaveLength(1));
    FakeWorker.last!.reply({ id: jobs(FakeWorker.last!)[0]!.id, error: "grammar failed" });
    expect(await pending).toBeNull();
  });

  it("tokenises on the page when the worker fails, starting with what waited for it", async () => {
    const { highlightCode } = await load();
    const pending = highlightCode("const d = 4", "typescript");
    await vi.waitFor(() => expect(jobs(FakeWorker.last!)).toHaveLength(1));
    const failed = FakeWorker.last!;
    failed.fail();
    expect(failed.terminated).toBe(true);
    const tokens = await pending;
    expect(tokens?.[0]?.map((token) => token.content).join("")).toBe("const d = 4");
    expect(tokens?.[0]?.some((token) => token.color)).toBe(true);
    // Later texts do not start another worker.
    FakeWorker.last = null;
    expect(await highlightCode("let e = 5", "typescript")).not.toBeNull();
    expect(FakeWorker.last).toBeNull();
  });
});
