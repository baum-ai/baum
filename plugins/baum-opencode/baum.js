// baum-opencode-plugin 1.0.0
//
// baum's OpenCode plugin. `baum hooks install --user --agent opencode` writes
// this file into OpenCode's plugins folder; `baum hooks update --user` replaces
// it and `baum hooks uninstall --user` removes it, so edits here are lost.
//
// It tells the local baum daemon about the top-level sessions this OpenCode
// server runs, as baum's Claude Code and Codex plugins do: each event runs
// `baum hooks agent --user opencode EVENT` with a small JSON payload on its
// standard input (session id, working directory, OpenCode's database, the
// event's name). It never makes OpenCode wait: calls run in the background,
// one at a time per session so they arrive in order, each bounded, and every
// failure is ignored. With no baum on PATH, or before baum's daemon has run,
// the calls do nothing.
//
// It also:
// - exports BAUM_OPENCODE_PID (this server's process id) to the shell
//   commands OpenCode runs, beside OpenCode's own OPENCODE_SESSION_ID, so a
//   commit made by a session's command names the session;
// - delivers the messages the baum app sends a waiting session: baum writes
//   them to baum-inbox/<session id>.json beside OpenCode's database, and this
//   plugin takes the ones for sessions it runs and prompts the session.
//
// It needs OpenCode 2's plugin API (a default export with `setup`, OpenCode
// 2.5); `baum hooks install` refuses an older OpenCode.

import { spawn } from "node:child_process"
import { existsSync, linkSync, readdirSync, readFileSync, renameSync, statSync, unlinkSync } from "node:fs"
import { homedir } from "node:os"
import { delimiter, dirname, isAbsolute, join } from "node:path"

// The baum `baum hooks install` ran as, which install writes here: a
// background OpenCode service started by launchd or systemd may have no baum
// on its PATH, so its folder is added at the end of the calls' PATH.
const BAUM = ""

// How long one baum call may take before it is stopped.
const HOOK_TIMEOUT_MS = 10_000
// A session's tool calls are reported at most this often, unless it waited
// on its user: the daemon needs to see it work, not every call.
const TOOL_EVERY_MS = 15_000
// How often the inbox is looked at.
const INBOX_EVERY_MS = 1_000
// Calls waiting their turn for one session before tool reports are dropped.
const MAX_QUEUED = 8
// How long shutdown waits for a session's earlier calls before reporting its end.
const END_WAIT_MS = 1_500
// Sessions remembered at most; the least recently seen go first.
const MAX_SESSIONS = 500
// A session not heard of for this long is forgotten; if it comes back it is
// reported as resumed.
const FORGET_AFTER_MS = 24 * 60 * 60 * 1000
// At shutdown, the ends of at most this many sessions (the latest seen) are
// reported, this many at a time; the daemon expires the others.
const MAX_ENDS = 32
const ENDS_AT_ONCE = 4
// A message for a session this server has not seen since it started is left
// this long for the server that has, before this one looks the session up.
const UNKNOWN_MESSAGE_MS = 1_500
// Parents followed from a subagent session to its top-level session.
const MAX_DEPTH = 8

const noop = async () => {}

// The same check-then-run command baum's other plugins use, so a baum too old
// to know OpenCode, or one whose daemon never ran, stays quiet.
function dispatcher(event) {
  return "if command -v baum >/dev/null 2>&1 && baum hooks agent --check --user opencode " + event + " >/dev/null 2>&1; then exec baum hooks agent --user opencode " + event + "; fi"
}

// OpenCode's database: OPENCODE_DB when absolute, else opencode.db in its
// data folder. baum reads the session's transcript from it.
function storePath() {
  const db = process.env.OPENCODE_DB
  if (db && isAbsolute(db)) return db
  const xdg = process.env.XDG_DATA_HOME
  const data = xdg && isAbsolute(xdg) ? xdg : join(homedir(), ".local", "share")
  return join(data, "opencode", "opencode.db")
}

// Set once `sh` could not be started (Windows without a POSIX shell): the
// calls are skipped from then on.
let noShell = false

function run(event, payload, cwd) {
  return new Promise((resolve) => {
    if (noShell) {
      resolve()
      return
    }
    let child
    try {
      const env = BAUM ? { ...process.env, PATH: (process.env.PATH ? process.env.PATH + delimiter : "") + dirname(BAUM) } : process.env
      child = spawn("sh", ["-c", dispatcher(event)], {
        cwd, env, detached: true, windowsHide: true, stdio: ["pipe", "ignore", "ignore"],
      })
    } catch {
      resolve()
      return
    }
    child.on("error", (error) => {
      // Elsewhere sh exists, and ENOENT is a working folder gone meanwhile.
      if (error?.code === "ENOENT" && process.platform === "win32") noShell = true
    })
    const timer = setTimeout(() => {
      try { child.kill("SIGKILL") } catch {}
      resolve()
    }, HOOK_TIMEOUT_MS)
    timer.unref?.()
    const done = () => {
      clearTimeout(timer)
      resolve()
    }
    child.on("error", done)
    child.on("exit", done)
    child.stdin?.on("error", () => {})
    try { child.stdin?.end(payload) } catch {}
    child.unref?.()
  })
}

function sleep(ms) {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms)
    timer.unref?.()
  })
}

function sessionOf(type, data) {
  if (!data || typeof data !== "object") return ""
  if (type === "form.created") return data.form?.sessionID ?? ""
  return data.sessionID ?? data.info?.id ?? ""
}

async function setup(ctx) {
  // OpenCode also offers plugins to its terminal UI, with another context.
  if (typeof ctx?.event?.subscribe !== "function" || typeof ctx?.session?.get !== "function") return noop
  const store = storePath()
  const inbox = join(dirname(store), "baum-inbox")
  const home = ctx.location?.directory
  const sessions = new Map()
  let shuttingDown = null

  function directory(dir) {
    for (const candidate of [dir, home]) {
      if (typeof candidate === "string" && candidate && existsSync(candidate)) return candidate
    }
    return undefined
  }

  // lookup is the session with this id: what OpenCode says of it (from the
  // event that carried it, as session.created does, else asked once). A
  // session OpenCode could not say anything of is not remembered, so the
  // next event asks again; until then it is not reported.
  function lookup(id, given) {
    const now = Date.now()
    let s = sessions.get(id)
    if (s) {
      s.seen = now
      return s.ready
    }
    s = { id, dir: home, root: false, parent: "", known: false, started: false, ended: false, waiting: false, lastTool: 0, queued: 0, chain: Promise.resolve(), created: 0, seen: now }
    const learn = (info) => {
      if (!info || typeof info !== "object" || info.id !== id) return false
      s.parent = typeof info.parentID === "string" ? info.parentID : ""
      s.root = !s.parent
      s.dir = info.location?.directory ?? info.directory ?? s.dir
      s.created = info.time?.created ?? 0
      s.known = true
      return true
    }
    s.ready = learn(given) ? Promise.resolve(s) : (async () => {
      try {
        const got = await Promise.race([ctx.session.get({ sessionID: id }), sleep(5_000)])
        learn(got?.data ?? got)
      } catch {}
      if (!s.known && sessions.get(id) === s) sessions.delete(id)
      return s
    })()
    sessions.set(id, s)
    forget(now)
    return s.ready
  }

  // forget drops the sessions not heard of for a day, and the least recently
  // seen beyond MAX_SESSIONS, unless a call of theirs is still queued.
  function forget(now) {
    for (const [key, old] of sessions) {
      if (now - old.seen > FORGET_AFTER_MS && old.queued === 0) sessions.delete(key)
    }
    if (sessions.size <= MAX_SESSIONS) return
    const idle = [...sessions.values()].filter((old) => old.queued === 0).sort((a, b) => a.seen - b.seen)
    for (const old of idle.slice(0, sessions.size - MAX_SESSIONS)) sessions.delete(old.id)
  }

  // rootOf is the top-level session of a subagent's session (the session
  // itself when it is one), following its parents; undefined when one of
  // them is unknown. A subagent's waits are its top-level session's.
  async function rootOf(s) {
    for (let depth = 0; s && s.known && !s.root && depth < MAX_DEPTH; depth++) s = await lookup(s.parent)
    return s?.known && s.root ? s : undefined
  }

  function enqueue(s, event, extra) {
    if (event === "post-tool-use" && s.queued >= MAX_QUEUED) return
    const payload = JSON.stringify({ session_id: s.id, cwd: s.dir, transcript_path: store, ...extra })
    s.queued++
    s.chain = s.chain.then(() => run(event, payload, directory(s.dir))).catch(() => {}).then(() => { s.queued-- })
  }

  // report sends event for a top-level session, preceded by its start when
  // baum has not been told of it yet (a session this server resumed, or one
  // created before the plugin loaded).
  function report(s, event, extra = {}) {
    if (!s.root || s.ended || shuttingDown) return
    if (!s.started) {
      s.started = true
      const fresh = event === "session-start" || Date.now() - s.created < 60_000
      enqueue(s, "session-start", { hook_event_name: extra.hook_event_name ?? "session.created", source: fresh ? "startup" : "resume" })
      if (event === "session-start") return
    } else if (event === "session-start") {
      return
    }
    enqueue(s, event, extra)
  }

  function tool(s, name) {
    const now = Date.now()
    if (!s.waiting && now - s.lastTool < TOOL_EVERY_MS) return
    s.waiting = false
    s.lastTool = now
    report(s, "post-tool-use", { hook_event_name: name })
  }

  async function onEvent(type, data) {
    if (type === "location.shutdown") return shutdown()
    const id = sessionOf(type, data)
    if (typeof id !== "string" || !id) return
    switch (type) {
      case "session.created": {
        report(await lookup(id, data.info ?? data), "session-start", { hook_event_name: type })
        return
      }
      case "session.execution.started": {
        const s = await lookup(id)
        s.waiting = false
        s.lastTool = Date.now()
        report(s, "user-prompt-submit", { hook_event_name: type })
        return
      }
      case "session.tool.success":
      case "session.tool.failed":
      case "permission.replied":
      case "form.replied":
      case "form.cancelled": {
        if (!sessions.has(id)) return
        const s = await rootOf(await lookup(id))
        if (s) tool(s, type)
        return
      }
      case "permission.asked": {
        const s = await rootOf(await lookup(id))
        if (!s) return
        s.waiting = true
        report(s, "permission-request", { hook_event_name: type })
        return
      }
      case "form.created": {
        const s = await rootOf(await lookup(id))
        if (!s) return
        s.waiting = true
        // The first question, as the person reads it; the form's own title
        // is a generic "Questions".
        const field = Array.isArray(data.form?.fields) ? data.form.fields[0] : undefined
        const text = field?.description || field?.title || data.form?.title
        report(s, "notification", { hook_event_name: type, notification_type: "elicitation_dialog", message: typeof text === "string" ? text.slice(0, 300) : "" })
        return
      }
      case "session.execution.succeeded":
      case "session.execution.failed":
      case "session.execution.interrupted": {
        const s = await lookup(id)
        s.waiting = false
        report(s, "stop", { hook_event_name: type, reason: type.slice("session.execution.".length) })
        return
      }
      case "session.deleted": {
        const s = sessions.get(id)
        if (!s) return
        report(await s.ready, "session-end", { hook_event_name: type, reason: "deleted" })
        s.ended = true
        return
      }
    }
  }

  // shutdown reports the end of every session baum was told of, once their
  // earlier calls had a moment to finish: the server is going away.
  function shutdown() {
    if (shuttingDown) return shuttingDown
    const open = [...sessions.values()].filter((s) => s.started && !s.ended)
    for (const s of open) s.ended = true
    const ends = open.sort((a, b) => b.seen - a.seen).slice(0, MAX_ENDS)
    const end = async (s) => {
      await Promise.race([s.chain, sleep(END_WAIT_MS)])
      const payload = JSON.stringify({ session_id: s.id, cwd: s.dir, transcript_path: store, hook_event_name: "location.shutdown", reason: "shutdown" })
      await run("session-end", payload, directory(s.dir))
    }
    // A few at a time, so a server with many sessions does not start a
    // process for each at once.
    shuttingDown = Promise.all(Array.from({ length: ENDS_AT_ONCE }, async () => {
      for (let s = ends.shift(); s; s = ends.shift()) await end(s).catch(() => {})
    })).catch(() => {})
    return shuttingDown
  }

  // takeMessages prompts this server's sessions with the messages the baum
  // app left for them. A message is claimed by renaming it, so only one
  // server takes it; the claim is renamed to a .sent acknowledgement once
  // OpenCode accepted the prompt, and a prompt that failed puts the message back, which baum withdraws
  // when nothing takes it. A message past its expiry is removed unsent. A
  // session this server has not seen since it started (it restarted) is
  // looked up, once the server that has seen it had its chance.
  let taking = false
  async function takeMessages() {
    if (taking) return
    taking = true
    try {
      let names
      try { names = readdirSync(inbox) } catch { return }
      for (const name of names) {
        if (!name.endsWith(".json")) continue
        const message = join(inbox, name)
        const id = name.slice(0, -".json".length)
        let s = sessions.get(id)
        if (!s) {
          try {
            if (Date.now() - statSync(message).mtimeMs < UNKNOWN_MESSAGE_MS) continue
          } catch { continue }
          s = await lookup(id)
        }
        if (!s.known || !s.root || s.ended) continue
        const claimed = message + "." + process.pid + ".taken"
        try { renameSync(message, claimed) } catch { continue }
        let body
        try { body = JSON.parse(readFileSync(claimed, "utf8")) } catch {}
        const text = body?.text
        if (typeof text !== "string" || !text.trim() || (typeof body.expires === "number" && Date.now() > body.expires)) {
          try { unlinkSync(claimed) } catch {}
          continue
        }
        // Not awaited: one session's prompt does not hold the others'.
        Promise.resolve().then(() => ctx.session.prompt({ sessionID: s.id, text })).then(() => {
          // Acknowledged: baum reports the message sent only on this.
          try { renameSync(claimed, message + "." + process.pid + ".sent") } catch {}
        }, () => {
          // Back where baum looks, unless another message took its place.
          try { linkSync(claimed, message) } catch {}
          try { unlinkSync(claimed) } catch {}
        })
      }
    } finally {
      taking = false
    }
  }

  const registrations = []
  try {
    if (typeof ctx.shell?.hook === "function") {
      registrations.push(await ctx.shell.hook("create.before", (input) => {
        try {
          if (input?.env && typeof input.env === "object") input.env.BAUM_OPENCODE_PID = String(process.pid)
        } catch {}
      }))
    }
  } catch {}

  const poll = setInterval(() => {
    takeMessages().catch(() => {})
  }, INBOX_EVERY_MS)
  poll.unref?.()

  const controller = new AbortController()
  const consuming = (async () => {
    for await (const input of ctx.event.subscribe({ signal: controller.signal })) {
      if (controller.signal.aborted) break
      try { await onEvent(input?.type, input?.data) } catch {}
    }
  })().catch(() => {})

  return async () => {
    try {
      clearInterval(poll)
      await Promise.race([shutdown(), sleep(5_000)])
      controller.abort()
      for (const r of registrations) {
        try { await r?.dispose?.() } catch {}
      }
      await Promise.race([consuming, sleep(1_000)])
    } catch {}
  }
}

// OpenCode 2.5 requires the default export to be an object with `id` and
// `setup` (it refuses a function carrying them), so an older OpenCode cannot
// be given a no-op here: `baum hooks install` refuses OpenCode before 2.5.
export default { id: "baum", setup }
