// The tray's requests to the attached daemon's app API, over loopback HTTP.
//
// They authenticate like the health check: the launch capability from
// `credential.json` as a bearer token, which the daemon accepts on `/api/`
// routes only and for browsers never sends ambiently. The app holds that
// capability already (the window loads it), so this adds no privilege. A
// request that changes state also names the daemon's own origin and sends
// JSON, which the daemon requires of every non-GET request. The capability
// is only ever sent in an `Authorization` header, never in a URL or a log.
//
// Every request sends `Connection: close` and reads the body to the end.
//
// API (every function rejects with an `Error` whose message is safe to show):
//   request(launch, method, path, json, timeoutMs) -> { status, body }
//   get(launch, path, timeoutMs) -> body of a 200 answer
//   jobs(launch) -> raw JSON body of /api/jobs
//   catchUp(launch) -> POST /api/automatic/catch-up
//   POLL_TIMEOUT_MS
import { request as httpRequest } from "node:http";
import { isIP } from "node:net";

/** The daemon the app is attached to. `url` holds the credential in its
 *  fragment and `bearer()` returns the capability: never log either. */
export interface Launch {
  readonly url: URL;
  bearer(): string;
  /** Whether the daemon's process still runs (daemon.ts's `stillOurs`);
   *  once it has gone, another process may hold its port, so nothing
   *  carrying the credential is sent. Unchecked when absent. */
  running?(): boolean;
}

/** Why a request to a daemon whose process has gone was not sent. */
export const DAEMON_GONE = "the baum daemon has stopped";

/** Large enough for a long job journal, small enough to bound memory. */
const MAX_BODY = 16 << 20;

export const POLL_TIMEOUT_MS = 5_000;

export interface Response {
  status: number;
  body: Buffer;
}

/** The socket address a URL names, as Node connects to it and as the Host
 *  and Origin headers spell it; null unless it is an IP literal with a port. */
export function address(url: URL): { host: string; port: number; authority: string } | null {
  const host = url.hostname;
  const bare = host.startsWith("[") ? host.slice(1, -1) : host;
  if (url.port === "" || isIP(bare) === 0) return null;
  return { host: bare, port: Number(url.port), authority: `${host}:${url.port}` };
}

/** One request with a deadline per connect, read and write. */
export function request(
  launch: Launch,
  method: string,
  path: string,
  json: string | null,
  timeoutMs: number,
): Promise<Response> {
  const addr = address(launch.url);
  if (addr === null) return Promise.reject(new Error("the daemon's address is unusable"));
  if (launch.running?.() === false) {
    return Promise.reject(new Error(`cannot reach the baum daemon: ${DAEMON_GONE}`));
  }
  const headers: Record<string, string> = {
    Host: addr.authority,
    Authorization: `Bearer ${launch.bearer()}`,
    Connection: "close",
  };
  const body = json === null ? null : Buffer.from(json, "utf8");
  if (body !== null) {
    headers.Origin = `http://${addr.authority}`;
    headers["Content-Type"] = "application/json";
    headers["Content-Length"] = String(body.length);
  }
  return new Promise((resolve, reject) => {
    let settled = false;
    const fail = (e: unknown) => {
      if (settled) return;
      settled = true;
      const reason = e instanceof Error ? e.message : String(e);
      reject(new Error(`cannot reach the baum daemon: ${reason}`));
    };
    const req = httpRequest({
      host: addr.host,
      port: addr.port,
      method,
      path,
      headers,
      agent: false,
      timeout: timeoutMs,
    });
    req.on("timeout", () => req.destroy(new Error("timed out")));
    req.on("error", fail);
    req.on("response", (res) => {
      const chunks: Buffer[] = [];
      let size = 0;
      const finish = () => {
        if (settled) return;
        settled = true;
        resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks) });
      };
      res.on("data", (chunk: Buffer) => {
        chunks.push(chunk.subarray(0, MAX_BODY - size));
        size += chunk.length;
        if (size >= MAX_BODY) {
          finish();
          req.destroy();
        }
      });
      res.on("end", finish);
      res.on("error", fail);
      res.on("aborted", () => fail(new Error("connection closed early")));
    });
    req.end(body);
  });
}

/** A GET whose answer must be 200; resolves to its body. */
export async function get(launch: Launch, path: string, timeoutMs: number): Promise<Buffer> {
  const response = await request(launch, "GET", path, null, timeoutMs);
  if (response.status !== 200) throw new Error(`${path} answered ${response.status}`);
  return response.body;
}

export function jobs(launch: Launch): Promise<Buffer> {
  return get(launch, "/api/jobs", POLL_TIMEOUT_MS);
}

/** Asks the daemon to queue automatic reviews of the latest pull requests
 *  open when setup finished; it answers before it polls the repositories. */
export async function catchUp(launch: Launch): Promise<void> {
  const response = await request(launch, "POST", "/api/automatic/catch-up", "{}", POLL_TIMEOUT_MS);
  if (response.status !== 202)
    throw new Error(`/api/automatic/catch-up answered ${response.status}`);
}
