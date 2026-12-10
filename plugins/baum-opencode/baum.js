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
// It needs OpenCode 2's plugin API (a default export with `setup`).

import { spawn } from "node:child_process"
import { existsSync, readdirSync, readFileSync, renameSync, unlinkSync } from "node:fs"
import { homedir } from "node:os"
import { dirname, isAbsolute, join } from "node:path"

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
// Sessions remembered at most; the oldest ended ones go first.
const MAX_SESSIONS = 500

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

function run(event, payload, cwd) {
  return new Promise((resolve) => {
    let child
    try {
      child = spawn("sh", ["-c", dispatcher(event)], {
        cwd, detached: true, windowsHide: true, stdio: ["pipe", "ignore", "ignore"],
      })
    } catch {
      resolve()
      return
    }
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

  function lookup(id) {
    let s = sessions.get(id)
    if (s) return s.ready
    s = { id, dir: home, root: false, started: false, ended: false, waiting: false, lastTool: 0, queued: 0, chain: Promise.resolve(), created: 0 }
    s.ready = (async () => {
      try {
        const got = await Promise.race([ctx.session.get({ sessionID: id }), sleep(5_000)])
        const info = got?.data ?? got
        if (info && typeof info === "object" && info.id === id) {
          s.root = !info.parentID
          s.dir = info.location?.directory ?? info.directory ?? s.dir
          s.created = info.time?.created ?? 0
        }
      } catch {}
      return s
    })()
    sessions.set(id, s)
    if (sessions.size > MAX_SESSIONS) {
      for (const [key, old] of sessions) {
        if (old.ended || !old.started) {
          sessions.delete(key)
          break
        }
      }
    }
    return s.ready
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
        report(await lookup(id), "session-start", { hook_event_name: type })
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
      case "form.cancelled":
        if (sessions.has(id)) tool(await lookup(id), type)
        return
      case "permission.asked": {
        const s = await lookup(id)
        s.waiting = true
        report(s, "permission-request", { hook_event_name: type })
        return
      }
      case "form.created": {
        const s = await lookup(id)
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
    shuttingDown = Promise.all(open.map(async (s) => {
      s.ended = true
      await Promise.race([s.chain, sleep(END_WAIT_MS)])
      const payload = JSON.stringify({ session_id: s.id, cwd: s.dir, transcript_path: store, hook_event_name: "location.shutdown", reason: "shutdown" })
      run("session-end", payload, directory(s.dir)).catch(() => {})
    })).catch(() => {})
    return shuttingDown
  }

  // takeMessages prompts this server's sessions with the messages the baum
  // app left for them. A message is claimed by renaming it, so only one
  // server takes it, then removed before the prompt is sent.
  function takeMessages() {
    let names
    try { names = readdirSync(inbox) } catch { return }
    for (const name of names) {
      if (!name.endsWith(".json")) continue
      const s = sessions.get(name.slice(0, -".json".length))
      if (!s || !s.root || !s.started || s.ended) continue
      const claimed = join(inbox, name + "." + process.pid + ".taken")
      try { renameSync(join(inbox, name), claimed) } catch { continue }
      let text = ""
      try { text = JSON.parse(readFileSync(claimed, "utf8"))?.text } catch {}
      try { unlinkSync(claimed) } catch {}
      if (typeof text === "string" && text.trim()) {
        Promise.resolve().then(() => ctx.session.prompt({ sessionID: s.id, text })).catch(() => {})
      }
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
    try { takeMessages() } catch {}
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
      await shutdown()
      controller.abort()
      for (const r of registrations) {
        try { await r?.dispose?.() } catch {}
      }
      await Promise.race([consuming, sleep(1_000)])
    } catch {}
  }
}

export default { id: "baum", setup }
