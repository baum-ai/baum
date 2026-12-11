import type { Brand } from "@baum/viewer/brands";
import { BrandMark } from "@baum/viewer/components/brand-logo";
import {
  createContext,
  memo,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type FormEvent,
  type MouseEvent,
  type ReactNode,
} from "react";
import { flushSync } from "react-dom";
import { formatRelative } from "@baum/viewer/components/format";
import { InlineMarkdown, Markdown } from "@baum/viewer/components/markdown";
import {
  CheckIcon,
  CircleCheckIcon,
  CircleDashedIcon,
  CommentsIcon,
  type IconProps,
  PaperPlaneIcon,
  WarningIcon,
} from "@baum/viewer/components/icons";
import { Badge, Button, LiveDot } from "@baum/viewer/components/ui";
import { JumpLink } from "@baum/viewer/components/review-parts";
import type { ViewerLinkProps } from "@baum/viewer/navigation";
import {
  agentName,
  answerRequest,
  appURL,
  cancelMessage,
  endSession,
  focusSession,
  messageSession,
  LocalRequestError,
  noAgentRequests,
  sendMessage,
  type AgentMessage,
  type AgentRequest,
  type AgentRequests,
  type AnswerBody,
  type LiveSession,
  type RequestQuestion,
  type WaitingReason,
} from "./api";
import { MenuButton, useContextMenu, type MenuItem } from "./context-menu";
import { ListHeading, type ListTone } from "./list";
import { useNow } from "./live";
import { useToast } from "./toast";
import { LiveSessionDecisions, type PullRequestDecisionsRead } from "./decisions";
import { listKeys, useRowFocus, useShortcuts } from "./shortcuts";
import { SMALL } from "./action-classes";
import { sessionPanel } from "./session-panel-state";
import { cn } from "@baum/viewer/components/classnames";

/** What marks a list row for the row focus (`useRowFocus`). */
const rowProps = (id: string, focused: boolean) => ({
  "data-row-id": id,
  "data-focused": focused || undefined,
});

/** A function that keeps its identity across renders but calls the latest
 *  one, so a memoised card does not re-render for a callback that closes over
 *  the page's state. */
function useStable<Args extends unknown[], Result>(fn: (...args: Args) => Result) {
  const latest = useRef(fn);
  latest.current = fn;
  return useCallback((...args: Args) => latest.current(...args), []);
}

const agentLogos: Partial<Record<string, Brand>> = {
  "claude-code": "claude",
  codex: "openai",
  cursor: "cursor",
  opencode: "opencode",
  antigravity: "antigravity",
};

/** How long a session ran, in whole units a person reads at a glance:
 *  "40 s", "25 min", "1 h 5 min". */
export function lasted(seconds: number): string {
  if (seconds < 60) return `${Math.max(0, Math.round(seconds))} s`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest ? `${hours} h ${rest} min` : `${hours} h`;
}

/** How long a session has waited: "under a minute", then as `lasted`. */
export function waited(seconds: number): string {
  return seconds < 60 ? "under a minute" : lasted(seconds);
}

/** The tooltip of a relative time: when it was, in the viewer's locale. */
export const absolute = (iso: string) => {
  const at = new Date(iso);
  return Number.isNaN(at.getTime()) ? String(at) : absoluteFormat.format(at);
};
// The options `toLocaleString()` defaults to, built once: a formatter per
// call is slow.
const absoluteFormat = new Intl.DateTimeFormat(undefined, {
  year: "numeric",
  month: "numeric",
  day: "numeric",
  hour: "numeric",
  minute: "numeric",
  second: "numeric",
});

/** Why a session waits on its user, in words. */
export const waitingReasons: Record<WaitingReason, string> = {
  permission: "Asking permission",
  input: "Waiting for your answer",
  turn_finished: "Finished its turn",
  quiet: "Went quiet",
};

const waitingSince = (s: LiveSession) => s.waiting_since ?? s.last_activity_at;

/** Whether a wait asks the person something (a permission or an answer),
 *  rather than only waiting for their next word (a finished turn, a quiet
 *  session): the one is Needs you, the other Waiting for you. */
export const asks = (reason?: WaitingReason) => reason === "permission" || reason === "input";

/** The sessions asking their user for a permission or an answer, which the
 *  sidebar counts in the caution tone. */
export const asksYou = (sessions: LiveSession[]) =>
  needsYou(sessions).filter((s) => asks(s.waiting_reason));

/** The sessions waiting on their user, the longest wait first: those that
 *  ask for a permission or an answer, finished their turn or went quiet. A
 *  session working, nor an ended one, is not one; nor is a session panel's,
 *  whose finished turn waits on the panel, not on the person. */
export function needsYou(sessions: LiveSession[]): LiveSession[] {
  return sessions
    .filter(
      (s) =>
        s.state !== "ended" && !inPanel(s) && s.waiting_reason && waitingReasons[s.waiting_reason],
    )
    .sort(
      (a, b) =>
        new Date(waitingSince(a)).getTime() - new Date(waitingSince(b)).getTime() ||
        sessionKey(a).localeCompare(sessionKey(b)),
    );
}

/** The key a session goes by in the app's URL: `agent:id`. */
export const sessionKey = (s: Pick<LiveSession, "agent" | "session_id">) =>
  `${s.agent}:${s.session_id}`;

/** Sessions with the session's card open: its peek, and its reply where it
 *  takes one, as a click on the card does. */
export const peekHref = (s: Pick<LiveSession, "agent" | "session_id">) =>
  appURL(`?page=sessions&peek=${encodeURIComponent(sessionKey(s))}`);

/** Where a session's transcript opens in the app, at its `turn` when one
 *  is named. */
export const transcriptHref = (s: Pick<LiveSession, "agent" | "session_id">, turn?: number) =>
  appURL(
    `?page=sessions&session=${encodeURIComponent(sessionKey(s))}` +
      (turn == null ? "" : `&turn=${turn}`),
  );

export function Agent({ agent }: { agent: string }) {
  const logo = agentLogos[agent];
  return (
    <span className="flex min-w-0 items-center gap-2 font-medium text-primary">
      {logo ? <BrandMark brand={logo} size={18} className="shrink-0" /> : null}
      {agentName(agent)}
    </span>
  );
}

/** The agent by its mark alone, its name for assistive technology; by name
 *  when it has no mark. */
export function AgentMark({ agent, size = 18 }: { agent: string; size?: number }) {
  const logo = agentLogos[agent];
  return logo ? (
    <span role="img" aria-label={agentName(agent)} title={agentName(agent)}>
      <BrandMark brand={logo} size={size} />
    </span>
  ) : (
    <span className="local-feed-agent">{agentName(agent)}</span>
  );
}

/** What the session is doing: working (with the live dot), waiting for its
 *  user, or ended. */
export function SessionState({ session }: { session: LiveSession }) {
  return (
    <span className="local-session-state">
      {session.state === "running" ? (
        <>
          <LiveDot className="text-status-positive" /> Working
        </>
      ) : session.state === "idle" ? (
        <>
          <CircleDashedIcon size={12} className="flex-none text-status-caution" /> Waiting for you
        </>
      ) : (
        "Ended"
      )}
    </span>
  );
}

/** Where the session works: the repository, its branch as a chip and the
 *  pull request it is on, linked into the app when the inbox knows it. */
export function SessionWhere({
  session: s,
  prHref,
  Link,
}: {
  session: LiveSession;
  prHref: (session: LiveSession) => string | null;
  Link: ComponentType<ViewerLinkProps>;
}) {
  // A stale link says nothing: it settles at the next lookup.
  const note =
    s.link_status === "ambiguous"
      ? "Several pull requests match"
      : s.link_status === "unavailable"
        ? "PR lookup unavailable"
        : s.link_status === "unknown_history"
          ? "Historical branch unknown"
          : null;
  return (
    <div className="local-session-where">
      {s.origin === "panel" ? <PanelMark /> : null}
      {s.repository ? (
        <span className="local-session-repo">{s.repository}</span>
      ) : s.link_status === "panel" ? (
        // A panel session in its own empty folder is in no repository.
        <span className="local-session-repo">Own folder</span>
      ) : null}
      {s.branch ? (
        <code className="local-session-branch" title={s.branch}>
          {s.branch}
        </code>
      ) : null}
      <SessionPR session={s} prHref={prHref} Link={Link} />
      {note ? <span className="local-session-pr">{note}</span> : null}
    </div>
  );
}

/** The pull request a session is on, linked into the app when the inbox
 *  knows it; nothing when it is on none. */
function SessionPR({
  session: s,
  prHref,
  Link,
}: {
  session: LiveSession;
  prHref: (session: LiveSession) => string | null;
  Link: ComponentType<ViewerLinkProps>;
}) {
  if (!s.pr) return null;
  const href = prHref(s);
  const state =
    s.pr_state === "MERGED"
      ? { label: "Merged", tone: "merged" as const }
      : s.pr_state === "CLOSED"
        ? { label: "Closed", tone: "critical" as const }
        : s.pr_state === "OPEN"
          ? { label: "Open", tone: "positive" as const }
          : { label: "Status unknown", tone: "neutral" as const };
  const pill = (
    <Badge tone={state.tone} size="compact" title={`PR #${s.pr} · ${state.label}`}>
      PR #{s.pr}
    </Badge>
  );
  return href ? (
    <Link href={href} className="local-session-pr" aria-label={`PR #${s.pr}, ${state.label}`}>
      {pill}
    </Link>
  ) : (
    <span className="local-session-pr">{pill}</span>
  );
}

/** Brings a running session forward: its terminal tab, tmux pane or Claude
 *  desktop conversation, or only the window it runs in, as the daemon said
 *  it can (`focus`). What could not be done, or why nothing could, shows
 *  beside it. Nothing for a session it cannot bring forward. */
export function FocusSession({
  session: s,
  children,
  hotkey = false,
}: {
  session: LiveSession;
  /** The actions after it; its note follows them, on its own line. */
  children?: ReactNode;
  /** `f` presses it, as on the Sessions page, its hint drawn on it. */
  hotkey?: boolean;
}) {
  const [state, setState] = useState<{ busy: boolean; note?: string; failed?: boolean }>({
    busy: false,
  });
  const button = useRef<HTMLButtonElement>(null);
  const offered = Boolean(s.focus) && s.state !== "ended";
  useEffect(() => {
    if (!hotkey || !offered) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "f" || event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.target !== document.body || document.querySelector("dialog[open]")) return;
      event.preventDefault();
      button.current?.click();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [hotkey, offered]);
  if (!offered) return children;
  const label = s.focus === "session" ? "Focus session" : "Show window";
  const focus = async () => {
    setState({ busy: true });
    try {
      const answer = await focusSession(s);
      setState({ busy: false, note: answer.message });
    } catch (error) {
      setState({
        busy: false,
        failed: true,
        note: error instanceof Error ? error.message : String(error),
      });
    }
  };
  return (
    <>
      <button
        ref={button}
        type="button"
        className={cn("local-session-focus", SMALL)}
        disabled={state.busy}
        aria-busy={state.busy}
        aria-label={labelFor(label, s)}
        onClick={() => void focus()}
      >
        {state.busy ? "Focusing…" : label}
        {hotkey ? (
          <kbd aria-hidden="true" className="key-hint">
            f
          </kbd>
        ) : null}
      </button>
      {children}
      {state.note ? (
        <span className="local-session-focus-note" role={state.failed ? "alert" : "status"}>
          {state.note}
        </span>
      ) : null}
    </>
  );
}

const reasonIcons: Record<WaitingReason, ComponentType<IconProps>> = {
  permission: WarningIcon,
  input: CommentsIcon,
  turn_finished: CircleCheckIcon,
  quiet: CircleDashedIcon,
};

/** Why the session waits, with its icon: a permission or a question in the
 *  caution tone, a finished turn quieter. */
function WaitingFor({ reason }: { reason: WaitingReason }) {
  const Icon = reasonIcons[reason];
  return (
    <span className={`local-session-state local-needs-reason ${reason}`}>
      <Icon size={12} className="flex-none" /> {waitingReasons[reason]}
    </span>
  );
}

/** What names a listed session in a pull request's Sessions list: its title,
 *  else its agent's name. */
export const liveSessionLabel = (s: Pick<LiveSession, "title" | "agent">) =>
  s.title || `${agentName(s.agent)} session`;

/** A session the daemon lists, as the PR page draws it: its agent and what it
 *  is doing, its title (a button that `open`s it, when given), branch, last
 *  activity or end, the way into its transcript on the Sessions page, and
 *  its decisions. */
export function LiveSessionCard({
  session: s,
  open,
  titled = true,
  Link,
  decisions,
}: {
  session: LiveSession;
  open?: () => void;
  /** False under a pane already headed by the session's title. */
  titled?: boolean;
  Link: ComponentType<ViewerLinkProps>;
  decisions?: PullRequestDecisionsRead | null;
}) {
  const now = useNow();
  return (
    <div className="local-pr-session">
      <span className="local-pr-session-who">
        <Agent agent={s.agent} />
        {s.state !== "running" && s.waiting_reason ? (
          <WaitingFor reason={s.waiting_reason} />
        ) : (
          <SessionState session={s} />
        )}
      </span>
      {open ? (
        <JumpLink tone="primary" className="local-pr-session-title font-medium" onClick={open}>
          {liveSessionLabel(s)}
        </JumpLink>
      ) : titled && s.title ? (
        <span className="local-pr-session-title" title={s.title}>
          {s.title}
        </span>
      ) : null}
      <span className="local-pr-session-meta">
        {s.origin === "panel" ? <PanelMark /> : null}
        {s.branch ? (
          <code className="local-session-branch" title={s.branch}>
            {s.branch}
          </code>
        ) : null}
        {s.state === "ended" && s.ended_at ? (
          <span title={absolute(s.ended_at)}>Ended {formatRelative(s.ended_at, now)}</span>
        ) : (
          <span title={absolute(s.last_activity_at)}>
            Last activity {formatRelative(s.last_activity_at, now)}
          </span>
        )}
        <Link
          href={transcriptHref(s)}
          aria-label={`Open transcript: ${agentName(s.agent)} on ${s.branch ?? s.repository}`}
        >
          Open transcript
        </Link>
        {inPanel(s) ? (
          <JumpLink tone="primary" onClick={() => sessionPanel.show(s.conversation)}>
            Open in panel
          </JumpLink>
        ) : null}
      </span>
      <LiveSessionDecisions session={s} read={decisions} />
    </div>
  );
}

/** A duration as a clock reads it: "41s", "7m 02s", "1h 05m". */
function clock(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds));
  if (total < 60) return `${total}s`;
  const minutes = Math.floor(total / 60);
  if (minutes < 60) return `${minutes}m ${String(total % 60).padStart(2, "0")}s`;
  return `${Math.floor(minutes / 60)}h ${String(minutes % 60).padStart(2, "0")}m`;
}

/** Seconds since `since`, ticking each second, in its own component so the
 *  card around it does not re-render with the clock. */
function Elapsed({
  since,
  format = clock,
}: {
  since: string;
  format?: (seconds: number) => string;
}) {
  const now = useNow(1000);
  return <>{format((now - new Date(since).getTime()) / 1000)}</>;
}

/** A relative time ("5 minutes ago") that keeps itself current, in its own
 *  component for the same reason as `Elapsed`. */
function Relative({ iso, interval }: { iso: string; interval?: number }) {
  return <>{formatRelative(iso, useNow(interval))}</>;
}

/** How long an ended session lasted, as the compact row shows it: "40 s",
 *  "25 min", "2.4 h". */
function span(seconds: number): string {
  if (seconds < 3600) return lasted(seconds);
  return `${(seconds / 3600).toFixed(1)} h`;
}

const filesTouched = (n: number) => `${n} ${n === 1 ? "file" : "files"} touched`;

/** What names the session on screen: its title, else its branch or repository. */
const sessionName = (
  s: Pick<LiveSession, "title" | "branch" | "repository" | "agent" | "origin">,
) => s.title || s.branch || s.repository || unplacedName(s);

/** What names a session with no title, branch or repository: a session
 *  panel's in its own empty folder, or one whose agent named nothing yet. */
const unplacedName = (s: Pick<LiveSession, "agent" | "origin">) =>
  s.origin === "panel" ? "Session panel" : `${agentName(s.agent)} session`;

/** Whether the session panel runs the session: it has no end, message or
 *  focus actions here, and opens in the panel instead. */
export const inPanel = (s: Pick<LiveSession, "origin" | "conversation">) =>
  s.origin === "panel" && !!s.conversation;

/** The boxed tag of a session panel's session. */
export function PanelMark() {
  return (
    <span className="local-session-origin" title="Runs in baum's session panel">
      Panel
    </span>
  );
}

/** The label a repeated button carries for assistive technology. */
const labelFor = (what: string, s: LiveSession) =>
  `${what}: ${agentName(s.agent)} on ${sessionName(s)}`;

const firstLine = (text: string, max = 60) => {
  const line = text.split("\n")[0]!.trim();
  return line.length > max ? `${line.slice(0, max - 1)}…` : line;
};

/** What a permission request would do, short enough for a notice. */
const subject = (r: AgentRequest) => firstLine(r.input[0]?.value ?? "") || r.tool || "the request";

/** The tool a step used, as its chip colour: Read, Edit (and the other
 *  writers), Bash, or neutral. */
function toolTone(tool: string): string {
  if (tool === "Read") return "read";
  if (tool === "Edit" || tool === "Write" || tool === "MultiEdit" || tool === "NotebookEdit")
    return "edit";
  if (tool === "Bash") return "bash";
  return "other";
}

/** What the page tells the person after they acted (as a toast): what
 *  happened, what it was about and on which session. */
type Notice = {
  title: string;
  detail?: string;
  agent?: string;
  session?: string;
  error?: boolean;
};

/** An agent marks the option it recommends in its label; the card shows that
 *  as a tag and answers with the label as given. */
const RECOMMENDED = /\s*\(recommended\)\s*$/i;

/** One choice of a request: a row with the number of its key (1–9, on the
 *  focused card) or, unnumbered, a radio or check `mark`; its label, and
 *  what it means under it. Pressed while chosen among several, `danger` for
 *  a refusal and `quiet` for typing one's own. */
function Choice({
  n,
  mark,
  label,
  note,
  pressed,
  danger,
  quiet,
  ...button
}: {
  n?: number;
  mark?: "radio" | "check";
  label: string;
  note?: string;
  pressed?: boolean;
  danger?: boolean;
  quiet?: boolean;
  "aria-label": string;
  disabled: boolean;
  onClick: () => void;
}) {
  const recommended = RECOMMENDED.test(label);
  return (
    <li>
      <button
        type="button"
        className={["local-feed-choice", danger && "danger", quiet && "quiet"]
          .filter(Boolean)
          .join(" ")}
        aria-pressed={pressed}
        data-key={n ? String(n) : undefined}
        {...button}
      >
        {n || !mark ? (
          <kbd className="local-feed-key" aria-hidden="true">
            {n ?? ""}
          </kbd>
        ) : (
          <span className={`local-feed-mark ${mark}`} aria-hidden="true" />
        )}
        <span className="local-feed-choice-text">
          <span className="local-feed-choice-label">
            {label.replace(RECOMMENDED, "")}
            {recommended ? <span className="local-feed-choice-tag">Recommended</span> : null}
          </span>
          {note ? <span className="local-feed-choice-note">{note}</span> : null}
        </span>
      </button>
    </li>
  );
}

/** An answer of the person's own to a question: Enter gives it, Escape
 *  closes it. */
function AnswerField({
  question,
  disabled,
  close,
  answer,
  text,
  setText,
}: {
  question: string;
  disabled: boolean;
  close: () => void;
  answer: (text: string) => void;
  text: string;
  setText: (text: string) => void;
}) {
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), []);
  return (
    <form
      className="local-feed-compose"
      onSubmit={(event) => {
        event.preventDefault();
        if (text.trim()) answer(text.trim());
      }}
    >
      <label htmlFor={id} className="sr-only">
        Your answer to: {question}
      </label>
      <input
        ref={input}
        id={id}
        value={text}
        maxLength={2000}
        disabled={disabled}
        placeholder="Your answer…"
        onChange={(event) => setText(event.target.value)}
        onKeyDown={(event) => {
          if (event.key !== "Escape") return;
          event.preventDefault();
          close();
        }}
      />
      <span className="local-feed-compose-hint" aria-hidden="true">
        Enter to answer · Esc to close
      </span>
      <SendButton label="Answer" busy={false} disabled={disabled || text.trim() === ""} />
    </form>
  );
}

/** What a permission request asks for, in words. OpenCode names the
 *  permission (`shell`, `edit`, `external_directory`) rather than the tool. */
function permissionAsk(r: AgentRequest): string {
  if (r.tool === "Bash" || r.tool === "shell") return "Wants to run a command";
  if (["Edit", "Write", "MultiEdit", "NotebookEdit", "edit"].includes(r.tool))
    return "Wants to edit a file";
  if (r.tool === "external_directory") return "Wants to work outside its folder";
  return `Wants to use ${r.tool || "a tool"}`;
}

type Phase =
  | { kind: "idle" }
  | { kind: "pending" }
  | { kind: "sent" }
  | { kind: "gone" }
  | { kind: "error"; message: string };

/** Posts an answer, showing at once that it is on its way: the card's
 *  buttons are disabled before the request starts. It stays "sent" until the
 *  next `live` refresh drops the request and the card with it. */
function useAnswer(request: AgentRequest, onDone: (notice: Notice) => void) {
  const [phase, setPhase] = useState<Phase>({ kind: "idle" });
  useEffect(() => {
    if (phase.kind !== "gone") return;
    const timer = setTimeout(() => setPhase({ kind: "idle" }), 4000);
    return () => clearTimeout(timer);
  }, [phase.kind]);
  const answer = async (body: AnswerBody, done: Notice) => {
    setPhase({ kind: "pending" });
    try {
      await answerRequest(request.id, body);
      setPhase({ kind: "sent" });
      onDone(done);
    } catch (e) {
      if (e instanceof LocalRequestError && e.code === "request_gone") setPhase({ kind: "gone" });
      else
        setPhase({
          kind: "error",
          message: e instanceof Error ? e.message : "Could not send the answer.",
        });
    }
  };
  return {
    phase,
    answer,
    busy: phase.kind === "pending" || phase.kind === "sent" || phase.kind === "gone",
  };
}

function PhaseNote({ phase }: { phase: Phase }) {
  if (phase.kind === "pending") return <p className="local-feed-note">Sending…</p>;
  if (phase.kind === "sent") return <p className="local-feed-note">Sent</p>;
  if (phase.kind === "gone")
    return <p className="local-feed-note">Already answered in the terminal</p>;
  if (phase.kind === "error")
    return (
      <p role="alert" className="local-feed-note error">
        {phase.message}
      </p>
    );
  return null;
}

/** The latest message the user typed to the session, on one line. */
function LastPrompt({ session }: { session?: LiveSession }) {
  const prompt = session?.activity?.last_prompt;
  return prompt ? (
    <p className="local-feed-prompt" title={prompt}>
      <span className="local-feed-prompt-label">You</span> {prompt}
    </p>
  ) : null;
}

/** What an agent's message opens with: its first paragraph, where an agent
 *  says what it did or asks. The transcript has the rest. */
const opening = (message: string) => message.trim().split(/\n\s*\n/)[0]!;

/** A request card's head, as a waiting session's: the agent's mark, the
 *  session's title (its transcript's link, when the session is listed) and
 *  branch, and how long it has waited; then what the user last typed. */
function RequestHead({
  request,
  session,
  open,
  prLink,
  Link,
}: {
  request: AgentRequest;
  session?: LiveSession;
  open: (s: LiveSession, children: ReactNode) => ReactNode;
  prLink: string | null;
  Link: ComponentType<ViewerLinkProps>;
}) {
  return (
    <>
      <div className="local-feed-head">
        <AgentMark agent={request.agent} />
        <h3 className="local-feed-name">
          {session ? open(session, sessionName({ ...session, branch: undefined })) : request.tool}
        </h3>
        {session?.branch ? (
          <code className="local-feed-mono local-feed-branch" title={session.branch}>
            {session.branch}
          </code>
        ) : null}
        {session ? <SessionPR session={session} prHref={() => prLink} Link={Link} /> : null}
        <span className="local-feed-time local-feed-status waiting">
          waiting <Elapsed since={request.created_at} />
        </span>
        {session ? <SessionMenu.Consumer>{(more) => more(session)}</SessionMenu.Consumer> : null}
      </div>
      <LastPrompt session={session} />
    </>
  );
}

const PermissionCard = memo(function PermissionCard({
  request,
  session,
  onDone,
  rowId,
  focused,
  open,
  prLink,
  Link,
}: {
  request: AgentRequest;
  session?: LiveSession;
  onDone: (notice: Notice) => void;
  rowId: string;
  focused: boolean;
  open: (s: LiveSession, children: ReactNode) => ReactNode;
  /** Where its session's pull request opens in the app, if it is known. */
  prLink: string | null;
  Link: ComponentType<ViewerLinkProps>;
}) {
  const { phase, answer, busy } = useAnswer(request, onDone);
  const what = subject(request);
  const name = session ? sessionName(session) : request.tool;
  const label = (text: string) => `${text}: ${agentName(request.agent)} on ${name}`;
  const notice = (title: string, detail = what): Notice => ({
    title,
    detail,
    agent: request.agent,
    session: name,
  });
  return (
    <li className="list-row local-feed-card local-feed-ask" {...rowProps(rowId, focused)}>
      <RequestHead request={request} session={session} open={open} prLink={prLink} Link={Link} />
      <p className="local-feed-ask-text">{permissionAsk(request)}</p>
      {request.input.length > 0 ? (
        <div className="local-feed-inputs">
          {request.input.map((row, i) =>
            row.code && row.label === "Command" ? (
              <pre key={i} className="local-feed-code command">
                <span className="sr-only">{row.label}: </span>
                {row.value}
              </pre>
            ) : row.code ? (
              // Any other code row says what it is: "Other input" changes
              // what an approval does as much as the command.
              <div key={i} className="local-feed-code-row">
                <p className="local-feed-row">
                  <span>{row.label}</span>
                </p>
                <pre className="local-feed-code">{row.value}</pre>
              </div>
            ) : (
              <p key={i} className="local-feed-row">
                <span>{row.label}</span> {row.value}
              </p>
            ),
          )}
        </div>
      ) : null}
      <ul className="local-feed-choices">
        <Choice
          n={1}
          label="Allow once"
          aria-label={label("Allow once")}
          disabled={busy}
          onClick={() => void answer({ behavior: "allow" }, notice("Allowed once"))}
        />
        {request.suggestions.slice(0, 7).map((s, i) => (
          <Choice
            key={s.id}
            n={i + 2}
            label={s.label}
            aria-label={label(s.label)}
            disabled={busy}
            onClick={() =>
              void answer(
                { behavior: "allow", suggestion: s.id },
                notice("Always allowed", s.label.replace(/^Always allow /i, "")),
              )
            }
          />
        ))}
        <Choice
          n={Math.min(request.suggestions.length, 7) + 2}
          label="Deny"
          danger
          aria-label={label("Deny")}
          disabled={busy}
          onClick={() => void answer({ behavior: "deny" }, notice("Denied"))}
        />
      </ul>
      <PhaseNote phase={phase} />
    </li>
  );
});

const QuestionCard = memo(function QuestionCard({
  request,
  session,
  onDone,
  rowId,
  focused,
  open,
  prLink,
  Link,
}: {
  request: AgentRequest;
  session?: LiveSession;
  onDone: (notice: Notice) => void;
  rowId: string;
  focused: boolean;
  open: (s: LiveSession, children: ReactNode) => ReactNode;
  /** Where its session's pull request opens in the app, if it is known. */
  prLink: string | null;
  Link: ComponentType<ViewerLinkProps>;
}) {
  const { phase, answer, busy } = useAnswer(request, onDone);
  const [picked, setPicked] = useState<Record<string, string[]>>({});
  // The question an answer is being typed for.
  const [typing, setTyping] = useState<string | null>(null);
  // What is typed for each question, kept while another question shows.
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const setDraft = (question: string, text: string) =>
    setDrafts((d) => ({ ...d, [question]: text }));
  // Several questions show one at a time, each its own tab.
  const [step, setStep] = useState(0);
  const questions = request.questions;
  const last = questions.length - 1;
  // One single-choice question is answered by its option; any other needs a
  // choice for every question and a Submit.
  const immediate = questions.length === 1 && !questions[0]!.multi_select;
  const name = session ? sessionName(session) : request.tool;
  const send = (chosen: Record<string, string[]>) =>
    answer(
      {
        behavior: "allow",
        answers: Object.fromEntries(
          Object.entries(chosen).map(([q, labels]) => [q, labels.join(", ")]),
        ),
      },
      {
        title: `Answered “${Object.values(chosen)
          .map((labels) => labels.join(", "))
          .join(" · ")}”`,
        detail: questions.map((q) => q.question).join(" · "),
        agent: request.agent,
        session: name,
      },
    );
  const has = (chosen: Record<string, string[]>, q: RequestQuestion) =>
    (chosen[q.question]?.length ?? 0) > 0;
  const choose = (q: RequestQuestion, option: string) => {
    if (immediate) {
      void send({ [q.question]: [option] });
      return;
    }
    const had = picked[q.question] ?? [];
    const next = {
      ...picked,
      [q.question]: q.multi_select
        ? had.includes(option)
          ? had.filter((o) => o !== option)
          : [...had, option]
        : [option],
    };
    setPicked(next);
    // A single choice answers its question: on to the next one unanswered.
    if (!q.multi_select) {
      const after = questions.findIndex((other, i) => i > step && !has(next, other));
      const any = questions.findIndex((other) => !has(next, other));
      if (after >= 0 || any >= 0) setStep(after >= 0 ? after : any);
    }
  };
  const answered = questions.filter((q) => has(picked, q)).length;
  const ready = answered === questions.length;
  const q = questions[Math.min(step, last)]!;
  const mark = q.multi_select ? "check" : "radio";
  return (
    <li className="list-row local-feed-card local-feed-ask" {...rowProps(rowId, focused)}>
      <RequestHead request={request} session={session} open={open} prLink={prLink} Link={Link} />
      {questions.length > 1 ? (
        <div className="local-feed-steps" role="tablist" aria-label="Questions">
          {questions.map((other, i) => (
            <button
              key={other.question}
              type="button"
              role="tab"
              className="local-feed-step"
              aria-selected={i === step}
              title={other.question}
              disabled={busy}
              onClick={() => setStep(i)}
            >
              <span className={`local-feed-step-mark${has(picked, other) ? " done" : ""}`}>
                {has(picked, other) ? <CheckIcon size={12} /> : i + 1}
              </span>
              {other.header || `Question ${i + 1}`}
            </button>
          ))}
        </div>
      ) : null}
      <div key={q.question} role="group" aria-label={q.question} className="local-feed-question">
        {q.header && questions.length === 1 ? (
          <p className="local-feed-ask-header">{q.header}</p>
        ) : null}
        <p className="local-feed-ask-text">{q.question}</p>
        {/* Each choice a row, numbered for its key, then a typed answer of
            the person's own. */}
        <ul className="local-feed-choices">
          {q.options.map((o, i) => (
            <Choice
              key={o.label}
              n={i < 9 ? i + 1 : undefined}
              mark={mark}
              label={o.label}
              note={o.description}
              pressed={immediate ? undefined : (picked[q.question]?.includes(o.label) ?? false)}
              aria-label={`${o.label}: ${agentName(request.agent)} on ${name}`}
              disabled={busy}
              onClick={() => choose(q, o.label)}
            />
          ))}
          {(picked[q.question] ?? [])
            .filter((answer) => !q.options.some((o) => o.label === answer))
            .map((answer) => (
              <Choice
                key={`typed:${answer}`}
                mark={mark}
                label={`“${answer}”`}
                pressed
                aria-label={`${answer}: ${agentName(request.agent)} on ${name}`}
                disabled={busy}
                onClick={() => choose(q, answer)}
              />
            ))}
          {typing === q.question ? (
            <li>
              <AnswerField
                question={q.question}
                disabled={busy}
                text={drafts[q.question] ?? ""}
                setText={(text) => setDraft(q.question, text)}
                close={() => {
                  setTyping(null);
                  setDraft(q.question, "");
                }}
                answer={(text) => {
                  setTyping(null);
                  setDraft(q.question, "");
                  choose(q, text);
                }}
              />
            </li>
          ) : (
            <Choice
              n={q.options.length < 9 ? q.options.length + 1 : undefined}
              label="Type an answer…"
              quiet
              aria-label={`Type an answer: ${agentName(request.agent)} on ${name}`}
              disabled={busy}
              onClick={() => setTyping(q.question)}
            />
          )}
        </ul>
      </div>
      {immediate ? null : (
        <div className="local-feed-actions local-feed-submit">
          {step > 0 ? (
            <Button
              variant="secondary"
              size="compact"
              aria-label={`Back: ${agentName(request.agent)} on ${name}`}
              disabled={busy}
              onClick={() => setStep(step - 1)}
            >
              Back
            </Button>
          ) : null}
          {step < last && !ready ? (
            <Button
              size="compact"
              aria-label={`Next question: ${agentName(request.agent)} on ${name}`}
              data-key="Enter"
              disabled={busy}
              onClick={() => setStep(step + 1)}
            >
              Next
            </Button>
          ) : (
            <Button
              size="compact"
              aria-label={`Submit: ${agentName(request.agent)} on ${name}`}
              data-key="Enter"
              disabled={busy || !ready}
              onClick={() => void send(picked)}
            >
              {busy ? "Submitting…" : "Submit"}
            </Button>
          )}
          {questions.length > 1 ? (
            <span className="local-feed-note">
              {answered} of {questions.length} answered
            </span>
          ) : null}
        </div>
      )}
      <PhaseNote phase={phase} />
    </li>
  );
});

/** A composer's send: a paper plane in a small green square, faded until there is
 *  something to send, named for assistive technology. */
function SendButton({
  label,
  busy,
  disabled,
}: {
  label: string;
  busy: boolean;
  disabled: boolean;
}) {
  return (
    <button
      type="submit"
      className="local-feed-send-button"
      aria-label={label}
      title="Send"
      aria-busy={busy || undefined}
      disabled={disabled}
    >
      <PaperPlaneIcon size={14} />
    </button>
  );
}

/** Text typed for a session, kept while its field is swapped for the other
 *  kind (a running session's box becomes the reply when its turn ends) or
 *  its card moves between sections, which remount the field. */
const replyDrafts = new Map<string, string>();
/** The fields mounted for each draft, so a change made by one that has since
 *  been replaced (a send that resolves after the swap clears the draft)
 *  reaches the field showing it now. */
const replyDraftListeners = new Map<string, Set<(text: string) => void>>();
function useReplyDraft(s: LiveSession): [string, (text: string) => void] {
  const key = `${s.agent}:${s.session_id}`;
  const [text, setText] = useState(() => replyDrafts.get(key) ?? "");
  useEffect(() => {
    let listeners = replyDraftListeners.get(key);
    if (!listeners) replyDraftListeners.set(key, (listeners = new Set()));
    listeners.add(setText);
    setText(replyDrafts.get(key) ?? "");
    return () => {
      listeners.delete(setText);
      if (listeners.size === 0) replyDraftListeners.delete(key);
    };
  }, [key]);
  return [
    text,
    (next) => {
      if (next === "") replyDrafts.delete(key);
      else replyDrafts.set(key, next);
      setText(next);
      for (const listener of replyDraftListeners.get(key) ?? []) listener(next);
    },
  ];
}

/** A reply to a session waiting at its prompt, where the daemon offers it
 *  (`messageable`), opened with r, a click on its card or from the card's
 *  menu: Enter sends it,
 *  starting the session's next turn in its own terminal (the card moves to
 *  Running now when its prompt hook arrives), and Escape closes it. */
function Reply({
  session: s,
  onDone,
  close,
  docked = false,
  aside,
}: {
  session: LiveSession;
  onDone: (notice: Notice) => void;
  close: () => void;
  /** Beside the field, at the right: the way into the transcript. */
  aside?: ReactNode;
  /** Always open, at the foot of the session's transcript: it waits to be
   *  focused, Escape leaves it, and a reply sent empties it. */
  docked?: boolean;
}) {
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const [text, setText] = useReplyDraft(s);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    if (docked) return;
    input.current?.focus();
    input.current?.closest("form")?.scrollIntoView?.({ block: "nearest" });
  }, [docked]);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const message = text.trim();
    if (!message || busy) return;
    setBusy(true);
    setError("");
    try {
      await messageSession(s.agent, s.session_id, message);
      onDone({ title: "Replied", detail: message, agent: s.agent, session: sessionName(s) });
      setText("");
      close();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not reach the session.");
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="local-feed-send">
      <div className="local-feed-send-row">
        <form className="local-feed-compose" onSubmit={(event) => void submit(event)}>
          <label htmlFor={id} className="sr-only">
            Reply
          </label>
          <input
            ref={input}
            id={id}
            value={text}
            maxLength={10000}
            disabled={busy}
            placeholder="Reply…"
            onChange={(event) => setText(event.target.value)}
            onKeyDown={(event) => {
              if (event.key !== "Escape") return;
              event.preventDefault();
              if (docked) input.current?.blur();
              else close();
            }}
          />
          <span className="local-feed-compose-hint" aria-hidden="true">
            {docked ? "Enter to send" : "Enter to send · Esc to close"}
          </span>
          <SendButton
            label={labelFor("Send reply", s)}
            busy={busy}
            disabled={busy || text.trim() === ""}
          />
        </form>
        {aside}
      </div>
      {error ? (
        <p role="alert" className="local-feed-note error">
          {error}
        </p>
      ) : null}
    </div>
  );
}

/** What a session was started for, from the opening of its compaction
 *  summary (`summary`), without the label and quotes Claude Code writes it
 *  with ("Initial: \"…\""). */
const originalRequest = (summary: string) =>
  summary
    .replace(/^\s*(?:initial(?: request)?|primary request(?: and intent)?)\s*:\s*/i, "")
    .replace(/^["“](.*?)["”]?(\s*(?:…|\.\.\.))?$/s, "$1$2")
    .trim();

/** A session's preview under its row (Space), the row grown open: what it
 *  was started for, when its compaction summary says, and the agent's latest
 *  response, rendered, each beside its label, the way into its transcript
 *  beside the response for a pointer, as Enter is for the keys. What the user last
 *  wrote is on the row already. */
function SessionPeek({
  session: s,
  Link,
  withOpen,
}: {
  session: LiveSession;
  Link: ComponentType<ViewerLinkProps>;
  /** Whether it offers the transcript itself: not while the card's reply,
   *  which offers it beside the field, is open. */
  withOpen: boolean;
}) {
  const said = s.activity?.last_message;
  const asked = s.summary ? originalRequest(s.summary) : "";
  return (
    <div aria-label={`Preview of ${sessionName(s)}`} role="region">
      <dl className="local-feed-peek">
        {asked ? (
          <>
            <dt>Original request</dt>
            <dd className="local-feed-peek-asked">{asked}</dd>
          </>
        ) : null}
        <dt>Latest response</dt>
        <dd className="local-feed-peek-response">
          {said ? (
            <Markdown html={false} className="local-feed-peek-said">
              {said}
            </Markdown>
          ) : (
            <span className="local-feed-note">{agentName(s.agent)} has said nothing yet.</span>
          )}
          {withOpen ? <OpenTranscript session={s} Link={Link} hint /> : null}
        </dd>
      </dl>
    </div>
  );
}

/** The way into a session's transcript for a pointer, beside its reply or
 *  in its peek; `hint` draws Enter on it, the key that opens it from its
 *  row (in the reply, Enter sends). */
function OpenTranscript({
  session: s,
  Link,
  hint = false,
}: {
  session: LiveSession;
  Link: ComponentType<ViewerLinkProps>;
  hint?: boolean;
}) {
  return (
    <Link href={transcriptHref(s)} className={cn("local-feed-open-transcript", SMALL)}>
      Open transcript
      {hint ? (
        <kbd aria-hidden="true" className="key-hint">
          Enter
        </kbd>
      ) : null}
    </Link>
  );
}

/** What a waiting card says of a wait only its terminal can answer. A
 *  finished turn needs no note, nor a quiet one, whose muted dot and time say
 *  it. */
const waitNotes: Partial<Record<WaitingReason, string>> = {
  permission: "Asks permission in its terminal",
  input: "Asks a question in its terminal",
};

/** A session waiting without a request the app can answer: it finished its
 *  turn, asks for something only its terminal can answer, or went quiet. */
const WaitingCard = memo(function WaitingCard({
  session: s,
  since,
  open,
  Link,
  prLink,
  focused,
  onDone,
  replying,
  closeReply,
}: {
  session: LiveSession;
  since: string;
  open: (s: LiveSession, children: ReactNode) => ReactNode;
  Link: ComponentType<ViewerLinkProps>;
  prLink: string | null;
  focused: boolean;
  /** Whether its reply is open (Reply). */
  replying: boolean;
  closeReply: () => void;
  onDone: (notice: Notice) => void;
}) {
  const reason = s.waiting_reason!;
  const message = s.activity?.last_message;
  return (
    <li className="list-row local-feed-card quiet" {...rowProps(sessionKey(s), focused)}>
      {/* The agent by its mark, then the session by its title and branch:
       *  why it waits shows in what it said, or in the note below. */}
      <div className="local-feed-head">
        <AgentMark agent={s.agent} />
        <h3 className="local-feed-name">{open(s, sessionName({ ...s, branch: undefined }))}</h3>
        {s.origin === "panel" ? <PanelMark /> : null}
        {s.branch ? (
          <code className="local-feed-mono local-feed-branch" title={s.branch}>
            {s.branch}
          </code>
        ) : null}
        <SessionPR session={s} prHref={() => prLink} Link={Link} />
        <span
          className={`local-feed-time local-feed-status ${reason === "quiet" ? "quiet" : "waiting"}`}
          title={absolute(since)}
        >
          {reason === "quiet" ? "quiet" : "waiting"} <Elapsed since={since} />
        </span>
        <SessionMenu.Consumer>{(more) => more(s)}</SessionMenu.Consumer>
      </div>
      <LastPrompt session={s} />
      {message ? (
        reason === "turn_finished" || reason === "quiet" ? (
          <p className="local-feed-soft">
            <InlineMarkdown>{opening(message)}</InlineMarkdown>
          </p>
        ) : (
          <blockquote className="local-feed-quote">
            <InlineMarkdown>{`“${opening(message)}”`}</InlineMarkdown>
          </blockquote>
        )
      ) : null}
      {s.waiting_message ? <p className="local-needs-message">{s.waiting_message}</p> : null}
      {waitNotes[reason] ? <p className="local-feed-note">{waitNotes[reason]}</p> : null}
      {s.messageable && replying ? (
        <Reply
          session={s}
          onDone={onDone}
          close={closeReply}
          aside={<OpenTranscript session={s} Link={Link} />}
        />
      ) : null}
    </li>
  );
});

/** The message queued for a running session, or the box to write one: it is
 *  delivered when the session's turn ends. */
function SendWhenFinished({
  session: s,
  queued,
  onDone,
  replying,
  close,
  docked = false,
  aside,
}: {
  session: LiveSession;
  queued?: AgentMessage;
  onDone: (notice: Notice) => void;
  /** Whether its box is open: with r, a click on its card or from the
   *  card's menu, as a waiting session's Reply. A queued message shows
   *  either way. */
  replying: boolean;
  close: () => void;
  /** Always open, at the foot of the session's transcript, as a docked
   *  Reply. */
  docked?: boolean;
  /** Beside the field or the queued message, at the right. */
  aside?: ReactNode;
}) {
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const [text, setText] = useReplyDraft(s);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // What this card queued or cancelled shows until the `live` refresh
  // brings the daemon's own record.
  const [local, setLocal] = useState<string | null | undefined>(undefined);
  useEffect(() => setLocal(undefined), [queued?.text]);
  const shown = local !== undefined ? local : (queued?.text ?? null);
  useEffect(() => {
    if (!replying || docked) return;
    input.current?.focus();
    input.current?.closest("form")?.scrollIntoView?.({ block: "nearest" });
  }, [replying, docked]);
  const run = async (task: () => Promise<unknown>, after: () => void) => {
    setBusy(true);
    setError("");
    try {
      await task();
      after();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not reach the session.");
    } finally {
      setBusy(false);
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const message = text.trim();
    if (!message || busy) return;
    void run(
      () => sendMessage(s.agent, s.session_id, message),
      () => {
        setLocal(message);
        setText("");
        onDone({
          title: "Queued for when it finishes",
          detail: message,
          agent: s.agent,
          session: sessionName(s),
        });
        close();
      },
    );
  };
  return (
    <div className="local-feed-send">
      <div className="local-feed-send-row">
        {shown !== null ? (
          <div className="local-feed-queued">
            <p>Queued for when it finishes: “{shown}”</p>
            <Button
              variant="secondary"
              size="compact"
              aria-label={labelFor("Cancel queued message", s)}
              disabled={busy}
              onClick={() =>
                void run(
                  () => cancelMessage(s.agent, s.session_id),
                  () => setLocal(null),
                )
              }
            >
              {busy ? "Cancelling…" : "Cancel"}
            </Button>
          </div>
        ) : replying ? (
          <form className="local-feed-compose" onSubmit={submit}>
            <label htmlFor={id} className="sr-only">
              Send when it finishes
            </label>
            <input
              ref={input}
              id={id}
              value={text}
              maxLength={4000}
              disabled={busy}
              placeholder="Message for when its turn ends…"
              onChange={(event) => setText(event.target.value)}
              onKeyDown={(event) => {
                if (event.key !== "Escape") return;
                event.preventDefault();
                if (docked) input.current?.blur();
                else close();
              }}
            />
            <span className="local-feed-compose-hint" aria-hidden="true">
              {docked ? "Enter to send" : "Enter to send · Esc to close"}
            </span>
            <SendButton
              label={labelFor("Send message", s)}
              busy={busy}
              disabled={busy || text.trim() === ""}
            />
          </form>
        ) : null}
        {shown !== null || replying ? aside : null}
      </div>
      {error ? (
        <p role="alert" className="local-feed-note error">
          {error}
        </p>
      ) : null}
    </div>
  );
}

const RunningCard = memo(function RunningCard({
  session: s,
  queued,
  prLink,
  Link,
  open,
  onDone,
  focused,
  replying,
  closeReply,
  openInPanel,
}: {
  session: LiveSession;
  queued?: AgentMessage;
  prLink: string | null;
  Link: ComponentType<ViewerLinkProps>;
  open: (s: LiveSession, children: ReactNode) => ReactNode;
  onDone: (notice: Notice) => void;
  focused: boolean;
  replying: boolean;
  closeReply: () => void;
  /** Opens a session panel's session in the panel. */
  openInPanel?: (s: LiveSession) => void;
}) {
  const running = s.state === "running";
  const steps = s.activity?.steps ?? [];
  const current = steps.at(-1);
  const files = s.activity?.files_touched;
  // What the agent last said says more of what it is doing than its last
  // tool call (often a shell or a script); the call shows until it speaks.
  const said = s.activity?.last_message;
  return (
    <li className="list-row local-feed-card" {...rowProps(sessionKey(s), focused)}>
      <div className="local-feed-head">
        {open(s, <AgentMark agent={s.agent} />)}
        {s.title ? (
          <span className="local-feed-title" title={s.title}>
            {s.title}
          </span>
        ) : null}
        <SessionWhere session={s} prHref={() => prLink} Link={Link} />
        <span className="local-feed-time" title={absolute(s.started_at)}>
          {files ? <span className="local-feed-files">{filesTouched(files)} · </span> : null}
          {running ? (
            <Elapsed since={s.started_at} />
          ) : (
            <>
              Quiet for <Elapsed since={s.last_activity_at} format={lasted} />
            </>
          )}
        </span>
        <SessionMenu.Consumer>{(more) => more(s)}</SessionMenu.Consumer>
      </div>
      <LastPrompt session={s} />
      {said ? (
        <div className="local-feed-said">
          <InlineMarkdown className="local-feed-said-text">{opening(said)}</InlineMarkdown>
        </div>
      ) : current ? (
        <div className="local-feed-step" title={current.target}>
          <span className={`local-feed-tool ${toolTone(current.tool)}`}>{current.tool}</span>
          {current.target ? <span className="local-feed-target"> {current.target}</span> : null}
        </div>
      ) : (
        <p className="local-feed-note" title={absolute(s.last_activity_at)}>
          Active <Relative iso={s.last_activity_at} interval={1000} />
        </p>
      )}
      {inPanel(s) ? (
        <p className="local-feed-note">
          Runs in the session panel, which writes to it and stops it.{" "}
          {openInPanel ? (
            <JumpLink tone="primary" onClick={() => openInPanel(s)}>
              Open in panel
            </JumpLink>
          ) : null}
        </p>
      ) : running ? (
        <SendWhenFinished
          session={s}
          queued={queued}
          onDone={onDone}
          replying={replying}
          close={closeReply}
          aside={<OpenTranscript session={s} Link={Link} />}
        />
      ) : null}
    </li>
  );
});

/** One thing that waits on the person: a request to answer, or a session
 *  that finished or asks in its terminal. */
type Waiting = {
  key: string;
  since: string;
  session?: LiveSession;
  request?: AgentRequest;
};

type Section = "needs" | "waiting" | "running" | "ended";

/** A session's ⋯, which opens the menu a right click on its card opens; each
 *  card draws it at the end of its head. */
const SessionMenu = createContext<(s: LiveSession) => ReactNode>(() => null);

const endedAtOf = (s: LiveSession) => s.ended_at ?? s.last_activity_at;

/** The compact row of a session that ended. */
const EndedRow = memo(function EndedRow({
  session: s,
  open,
  focused,
}: {
  session: LiveSession;
  open: (s: LiveSession, children: ReactNode) => ReactNode;
  focused: boolean;
}) {
  const endedAt = endedAtOf(s);
  const seconds = Math.max(
    0,
    (new Date(endedAt).getTime() - new Date(s.started_at).getTime()) / 1000,
  );
  const files = s.activity?.files_touched;
  return (
    <li className="list-row local-feed-card compact" {...rowProps(sessionKey(s), focused)}>
      {open(s, <AgentMark agent={s.agent} />)}
      {s.title ? (
        <span className="local-feed-title" title={s.title}>
          {s.title}
        </span>
      ) : null}
      {s.origin === "panel" ? <PanelMark /> : null}
      <span className="local-feed-sub">
        {span(seconds)}
        {files ? ` · ${filesTouched(files)}` : ""}
      </span>
      <span className="local-feed-sub" title={absolute(endedAt)}>
        Ended <Relative iso={endedAt} />
      </span>
      <SessionMenu.Consumer>{(more) => more(s)}</SessionMenu.Consumer>
    </li>
  );
});

/** Which sections are folded, for as long as the app runs: Ended recently
 *  starts folded, since it is looked back at, not watched. */
const folded: Record<Section, boolean> = {
  needs: false,
  waiting: false,
  running: false,
  ended: true,
};
let collapsedSections = folded;
/** Folds the sections as a fresh start of the app does. */
export function forgetFoldedSections() {
  collapsedSections = folded;
}

const sectionTones: Record<Section, ListTone> = {
  needs: "caution",
  waiting: "info",
  running: "positive",
  ended: "quiet",
};

/** A section's heading, as every list's: a chevron that folds the section,
 *  its dot in the section's tone, its name and how many it holds. */
function SectionHead({
  section,
  title,
  count,
  collapsed,
  toggle,
}: {
  section: Section;
  title: string;
  count: number;
  collapsed: boolean;
  toggle: (section: Section) => void;
}) {
  return (
    <ListHeading
      title={title}
      count={count}
      tone={sectionTones[section]}
      collapsed={collapsed}
      toggle={() => toggle(section)}
      controls={`sessions-${section}`}
    />
  );
}

/** The sessions page: what waits on the person (answerable from here), what
 *  agents are doing on this computer now, and what ended in the last day.
 *  `prHref` is where a session's pull request opens in the app, or null when
 *  it is not one the app knows. A click on a card peeks at the session and
 *  opens its reply; its link opens the transcript. */
/** Says what was done to a session in a toast, under the session's name
 *  and its agent's mark. */
function useSessionNotice() {
  const toast = useToast();
  return useCallback(
    ({ agent, session, ...n }: Notice) => {
      const logo = agent ? agentLogos[agent] : undefined;
      toast({
        ...n,
        context: session,
        icon: logo ? { brand: logo, alt: agentName(agent!) } : undefined,
      });
    },
    [toast],
  );
}

/** The foot of a session's transcript: a reply to a session waiting at its
 *  prompt, or a message for when a running one's turn ends, the message
 *  already queued in its place; nothing for one that ended or takes no
 *  reply. `r` focuses it, as it opens a reply on the Sessions page. */
export function SessionReplyBar({
  session: s,
  queued,
}: {
  session: LiveSession;
  queued?: AgentMessage;
}) {
  const notify = useSessionNotice();
  const bar = useRef<HTMLDivElement>(null);
  // The panel writes to its own sessions.
  const open = !inPanel(s) && ((s.state === "idle" && s.messageable) || s.state === "running");
  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "r" || event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.target !== document.body || document.querySelector("dialog[open]")) return;
      const input = bar.current?.querySelector("input");
      if (!input) return;
      event.preventDefault();
      input.focus();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [open]);
  if (!open) return null;
  return (
    <div ref={bar} className="local-reply-bar">
      {s.state === "running" ? (
        <SendWhenFinished
          session={s}
          queued={queued}
          onDone={notify}
          replying
          close={() => {}}
          docked
        />
      ) : (
        <Reply session={s} onDone={notify} close={() => {}} docked />
      )}
    </div>
  );
}

export function SessionsPage({
  sessions,
  requests = noAgentRequests,
  prHref,
  Link,
  navigate = (href) => window.location.assign(href),
  peekKey = null,
  openInPanel,
}: {
  /** A session's key (`peek=`) whose card opens as the page shows it. */
  peekKey?: string | null;
  sessions: LiveSession[];
  requests?: AgentRequests;
  prHref: (session: LiveSession) => string | null;
  Link: ComponentType<ViewerLinkProps>;
  /** Goes to a page of the app, as its links do. */
  navigate?: (href: string) => void;
  /** Opens a session panel conversation in the panel, by its id. */
  openInPanel?: (conversation: string) => void;
}) {
  const notify = useSessionNotice();
  const showInPanel = useCallback(
    (s: LiveSession) => {
      if (s.conversation) openInPanel?.(s.conversation);
    },
    [openInPanel],
  );
  const menu = useContextMenu();
  const { waiting, asking, idle, active, ended } = useMemo(() => {
    const live = sessions.filter((s) => s.state !== "ended");
    const find = (agent: string, id: string) =>
      live.find((s) => s.agent === agent && s.session_id === id);
    // A request is answered where it is; its session shows no second card.
    const asked = new Set<string>();
    const waiting: Waiting[] = [];
    for (const r of requests.requests) {
      const session = find(r.agent, r.session_id);
      if (!session && sessions.some((s) => s.agent === r.agent && s.session_id === r.session_id))
        continue;
      asked.add(`${r.agent}:${r.session_id}`);
      waiting.push({ key: `request:${r.id}`, since: r.created_at, session, request: r });
    }
    for (const s of needsYou(sessions))
      if (!asked.has(sessionKey(s)))
        waiting.push({ key: sessionKey(s), since: waitingSince(s), session: s });
    // What the app can answer leads, then the longest wait.
    waiting.sort(
      (a, b) =>
        Number(!a.request) - Number(!b.request) ||
        new Date(a.since).getTime() - new Date(b.since).getTime() ||
        a.key.localeCompare(b.key),
    );
    // What asks something of the person leads (Needs you); what only waits for
    // their next word follows (Waiting for you).
    const asking = waiting.filter((w) => w.request || asks(w.session?.waiting_reason));
    const idle = waiting.filter((w) => !asking.includes(w));
    const waitingKeys = new Set(waiting.flatMap((w) => (w.session ? [sessionKey(w.session)] : [])));
    // A session in Needs you is not listed again under Running now, which
    // lists the sessions by the user's latest prompt, newest first, so a busy
    // agent's every step does not move it.
    const promptedAt = (s: LiveSession) => s.last_prompt_at ?? s.started_at;
    const active = live
      .filter((s) => !waitingKeys.has(sessionKey(s)))
      .sort((a, b) => promptedAt(b).localeCompare(promptedAt(a)));
    const ended = sessions
      .filter((s) => s.state === "ended")
      .sort((a, b) => endedAtOf(b).localeCompare(endedAtOf(a)));
    return { waiting, asking, idle, active, ended };
  }, [sessions, requests]);
  const queuedFor = (s: LiveSession) =>
    requests.messages.find((m) => m.agent === s.agent && m.session_id === s.session_id);
  const [collapsed, setCollapsed] = useState(collapsedSections);
  const toggle = (section: Section) => {
    collapsedSections = { ...collapsed, [section]: !collapsed[section] };
    setCollapsed(collapsedSections);
  };
  // The keys move through the rows on show only.
  const waitingKey = (w: Waiting) => (w.session ? sessionKey(w.session) : w.key);
  const rows = useRowFocus<HTMLDivElement>("sessions", [
    ...(collapsed.needs ? [] : asking.map(waitingKey)),
    ...(collapsed.waiting ? [] : idle.map(waitingKey)),
    ...(collapsed.running ? [] : active.map(sessionKey)),
    ...(collapsed.ended ? [] : ended.map(sessionKey)),
  ]);
  // The session peeked at under its row (Space or a click), by its key, at
  // most one.
  const [peeking, setPeeking] = useState<string | null>(null);
  const peek = (s: LiveSession) =>
    setPeeking((current) => (current === sessionKey(s) ? null : sessionKey(s)));
  const peekRow = (s?: LiveSession) =>
    s && peeking === sessionKey(s) ? (
      <li key={`peek:${sessionKey(s)}`} className="local-feed-peek-row">
        <SessionPeek session={s} Link={Link} withOpen={replying !== sessionKey(s)} />
      </li>
    ) : null;
  // The reply open on a card, by its session's key, at most one.
  const [replying, setReplying] = useState<string | null>(null);
  // Closing a reply puts the keys back on its card.
  const closeReply = useStable(() => {
    if (replying) rows.rowLink(replying)?.focus();
    setReplying(null);
  });
  // A waiting session takes a reply now; a working one, when it finishes,
  // unless a message for then is queued already.
  const working = (s: LiveSession) => s.state === "running" && active.includes(s);
  const takesReply = (s: LiveSession) =>
    !inPanel(s) && (s.messageable || (working(s) && !queuedFor(s)));
  const reply = (s: LiveSession) => {
    if (!takesReply(s)) return false;
    setReplying(sessionKey(s));
    return true;
  };
  // A link that names a session opens its card once it is listed.
  const opened = useRef<string | null>(null);
  useEffect(() => {
    if (!peekKey || opened.current === peekKey) return;
    const s = sessions.find((x) => sessionKey(x) === peekKey);
    if (!s) return;
    // A collapsed section opens first, so the card is there to open.
    const holds = (w: Waiting) => waitingKey(w) === peekKey;
    const section: Section = asking.some(holds)
      ? "needs"
      : idle.some(holds)
        ? "waiting"
        : s.state === "ended"
          ? "ended"
          : "running";
    if (collapsed[section]) {
      toggle(section);
      return;
    }
    opened.current = peekKey;
    rows.setFocused(peekKey);
    setPeeking(peekKey);
    reply(s);
    document
      .querySelector(`[data-row-id="${CSS.escape(peekKey)}"]`)
      ?.scrollIntoView?.({ block: "nearest" });
  }, [peekKey, sessions, collapsed]);
  useShortcuts((event) => {
    // Escape closes a peek before it clears the row.
    if (event.key === "Escape" && peeking) {
      event.preventDefault();
      setPeeking(null);
      return;
    }
    if (event.key === " " && rows.focused) {
      const s = sessions.find((x) => sessionKey(x) === rows.focused);
      if (s) {
        event.preventDefault();
        peek(s);
        return;
      }
    }
    // A request card's choices answer to their keys (1–9, Enter to submit
    // several), before the list's own.
    const card = rows.focused
      ? [...(rows.list.current?.querySelectorAll<HTMLElement>("[data-row-id]") ?? [])].find(
          (el) => el.dataset.rowId === rows.focused,
        )
      : undefined;
    const choice = card?.querySelector<HTMLButtonElement>(
      `button[data-key="${CSS.escape(event.key)}"]`,
    );
    // Enter on a focused control already does what it says. The row's link,
    // where the keys leave the focus, is not one: on a request card Enter
    // answers the card, not opens its transcript.
    const onControl =
      event.key === "Enter" &&
      event.target instanceof HTMLElement &&
      event.target.closest("a, button, input, textarea") &&
      !event.target.closest("[data-row-link]");
    const plain = !event.metaKey && !event.ctrlKey && !event.altKey;
    if (choice && !onControl && plain) {
      event.preventDefault();
      if (!choice.disabled) choice.click();
      return;
    }
    // A request card with nothing on Enter, such as a permission, keeps it.
    if (
      event.key === "Enter" &&
      !onControl &&
      plain &&
      card?.querySelector(".local-feed-choices")
    ) {
      event.preventDefault();
      return;
    }
    if (listKeys(event, rows) || !rows.focused) return;
    if (event.key === "r") {
      const s = sessions.find((x) => sessionKey(x) === rows.focused);
      // The key opens the box; it is not typed into it.
      if (s && reply(s)) event.preventDefault();
      return;
    }
    if (event.key === "f") {
      const s = sessions.find((x) => sessionKey(x) === rows.focused);
      if (s && focusable(s)) {
        event.preventDefault();
        focus(s);
      }
      return;
    }
    if (event.key !== "p") return;
    const pr = rows
      .rowLink(rows.focused)
      ?.closest("[data-row-id]")
      ?.querySelector<HTMLElement>(".local-session-pr");
    if (!pr) return;
    event.preventDefault();
    pr.click();
  });
  // A session's card opens its transcript by its link, which the keys focus
  // and follow (Enter). A click on it peeks, as anywhere on the card does:
  // the transcript opens from the peek or the reply beside it.
  const open = useCallback(
    (s: LiveSession, children: ReactNode) => (
      <Link
        href={transcriptHref(s)}
        data-row-link=""
        className="local-feed-open"
        aria-label={labelFor("Open transcript", s)}
        onClick={(event) => {
          // A pointer's click, not one the keys made (detail 0), nor one asking
          // for another window.
          if (
            event.detail > 0 &&
            event.button === 0 &&
            !event.metaKey &&
            !event.ctrlKey &&
            !event.shiftKey
          )
            event.preventDefault();
        }}
      >
        {children}
      </Link>
    ),
    [Link],
  );
  // A running session the daemon can bring forward is, from its menu or
  // its key; what could not be done is told as a notice.
  const focusable = (s: LiveSession) => Boolean(s.focus) && s.state !== "ended";
  const focus = (s: LiveSession) =>
    void focusSession(s).then(
      (answer) => {
        if (answer.message)
          notify({
            title: answer.focused === "session" ? "Focused the session" : "Showed the window",
            detail: answer.message,
            agent: s.agent,
            session: sessionName(s),
          });
      },
      (e: unknown) =>
        notify({
          title: "Could not bring the session forward",
          detail: e instanceof Error ? e.message : "The request failed.",
          agent: s.agent,
          session: sessionName(s),
          error: true,
        }),
    );
  // A click anywhere else on the card, unless it lands on something of its
  // own to press or type in (its reply box included), or selects text, opens
  // its peek and its reply where it takes one, closing another card's; a
  // click on a card with both open closes them.
  const openCard = (event: MouseEvent) => {
    const target = event.target as HTMLElement;
    // The title's link peeks too (open); every other control does its own.
    const control = target.closest(
      "a, button, input, textarea, select, label, summary, .local-feed-send, .local-feed-compose",
    );
    if (control && !control.matches(".local-feed-open")) return;
    if (window.getSelection()?.toString()) return;
    const id = target.closest("[data-row-id]")?.getAttribute("data-row-id");
    const s = id ? sessions.find((x) => sessionKey(x) === id) : undefined;
    if (!s) return;
    const key = sessionKey(s);
    if (peeking === key && (replying === key || !takesReply(s))) {
      setPeeking(null);
      if (replying === key) closeReply();
      return;
    }
    // The keys follow the click, and settle on its link before its box
    // takes the focus.
    flushSync(() => rows.setFocused(key));
    setPeeking(key);
    // A box open already (with r) has lost the focus to the click; it takes
    // it back.
    if (replying === key)
      target
        .closest("[data-row-id]")
        ?.querySelector<HTMLInputElement>(".local-feed-compose input")
        ?.focus();
    else if (!reply(s)) setReplying(null);
  };
  // A right click on a session's card offers what can be done with it.
  const actionsFor = (s: LiveSession): MenuItem[] => {
    const items: MenuItem[] = [];
    // The panel runs its own sessions: it writes to them, stops them and
    // shows them, in place of the reply, focus and end a session has here.
    if (inPanel(s) && openInPanel)
      items.push({ label: "Open in panel", onSelect: () => showInPanel(s) });
    if (s.messageable && !inPanel(s))
      items.push({ label: "Reply", hint: "r", onSelect: () => reply(s) });
    else if (takesReply(s))
      items.push({ label: "Reply when it finishes", hint: "r", onSelect: () => reply(s) });
    if (focusable(s) && !inPanel(s))
      items.push({
        label: s.focus === "session" ? "Focus session" : "Show window",
        hint: "f",
        onSelect: () => focus(s),
      });
    items.push({ label: "Open transcript", onSelect: () => navigate(transcriptHref(s)) });
    items.push({ label: "Peek", hint: "Space", onSelect: () => peek(s) });
    const pr = prHref(s);
    if (pr)
      items.push({
        label: s.pr ? `Open pull request #${s.pr}` : "Open pull request",
        onSelect: () => navigate(pr),
      });
    if (s.endable && !inPanel(s))
      items.push({
        label: "End session",
        danger: true,
        onSelect: () =>
          void endSession(s.agent, s.session_id).then(
            () => notify({ title: "Ended the session", agent: s.agent, session: sessionName(s) }),
            (e: unknown) =>
              notify({
                title: "Could not end the session",
                detail: e instanceof Error ? e.message : "The request failed.",
                agent: s.agent,
                session: sessionName(s),
                error: true,
              }),
          ),
      });
    else if (s.end_blocked === "running_command")
      items.push({
        label: "End session",
        danger: true,
        disabled: true,
        note: "A background command is still running",
        onSelect: () => undefined,
      });
    return items;
  };
  const cardMenu = (event: MouseEvent) => {
    const id = (event.target as HTMLElement).closest("[data-row-id]")?.getAttribute("data-row-id");
    const s = id ? sessions.find((x) => sessionKey(x) === id) : undefined;
    if (s) menu.open(event, actionsFor(s), sessionName(s));
  };
  const actions = useStable(actionsFor);
  // The button reads the menu's anchor to show itself open; the rest of the
  // menu's value is the same from render to render.
  const menuRef = useRef(menu);
  if (menuRef.current.anchor !== menu.anchor) menuRef.current = menu;
  const menuNow = menuRef.current;
  const more = useCallback(
    (s: LiveSession) => (
      <MenuButton label={sessionName(s)} items={() => actions(s)} menu={menuNow} />
    ),
    [actions, menuNow],
  );

  // What waits on the person, drawn the same in both of its sections.
  const waitingRows = (list: Waiting[]) =>
    list.flatMap((w) => [
      w.request?.kind === "permission" ? (
        <PermissionCard
          key={w.key}
          request={w.request}
          session={w.session}
          onDone={notify}
          rowId={waitingKey(w)}
          focused={rows.focused === waitingKey(w)}
          open={open}
          prLink={w.session ? prHref(w.session) : null}
          Link={Link}
        />
      ) : w.request ? (
        <QuestionCard
          key={w.key}
          request={w.request}
          session={w.session}
          onDone={notify}
          rowId={waitingKey(w)}
          focused={rows.focused === waitingKey(w)}
          open={open}
          prLink={w.session ? prHref(w.session) : null}
          Link={Link}
        />
      ) : (
        <WaitingCard
          key={w.key}
          session={w.session!}
          since={w.since}
          open={open}
          Link={Link}
          prLink={prHref(w.session!)}
          focused={rows.focused === sessionKey(w.session!)}
          onDone={notify}
          replying={replying === sessionKey(w.session!)}
          closeReply={closeReply}
        />
      ),
      peekRow(w.session),
    ]);
  return (
    <div ref={rows.list} className="local-feed" onClick={openCard} onContextMenu={cardMenu}>
      <SessionMenu.Provider value={more}>
        {menu.menu}
        {asking.length > 0 ? (
          <section aria-label="Needs you" className="local-feed-section needs">
            <SectionHead
              section="needs"
              title="Needs you"
              count={asking.length}
              collapsed={collapsed.needs}
              toggle={toggle}
            />
            <ul id="sessions-needs" className="list local-feed-cards" hidden={collapsed.needs}>
              {waitingRows(asking)}
            </ul>
          </section>
        ) : null}
        {idle.length > 0 ? (
          <section aria-label="Waiting for you" className="local-feed-section waiting">
            <SectionHead
              section="waiting"
              title="Waiting for you"
              count={idle.length}
              collapsed={collapsed.waiting}
              toggle={toggle}
            />
            <ul id="sessions-waiting" className="list local-feed-cards" hidden={collapsed.waiting}>
              {waitingRows(idle)}
            </ul>
          </section>
        ) : null}
        <section aria-label="Running now" className="local-feed-section running">
          <SectionHead
            section="running"
            title="Running now"
            count={active.length}
            collapsed={collapsed.running}
            toggle={toggle}
          />
          {collapsed.running ? null : active.length === 0 ? (
            <p className="local-sessions-empty">
              {waiting.length > 0
                ? "No other agent sessions are running."
                : "No agent sessions are running. Sessions of connected agents in your repositories show here while they work."}
            </p>
          ) : (
            <ul id="sessions-running" className="list local-feed-cards">
              {active.flatMap((s) => [
                <RunningCard
                  key={sessionKey(s)}
                  session={s}
                  queued={queuedFor(s)}
                  prLink={prHref(s)}
                  Link={Link}
                  open={open}
                  onDone={notify}
                  focused={rows.focused === sessionKey(s)}
                  replying={replying === sessionKey(s)}
                  closeReply={closeReply}
                  openInPanel={openInPanel ? showInPanel : undefined}
                />,
                peekRow(s),
              ])}
            </ul>
          )}
        </section>
        <section aria-label="Ended recently" className="local-feed-section ended">
          <SectionHead
            section="ended"
            title="Ended recently"
            count={ended.length}
            collapsed={collapsed.ended}
            toggle={toggle}
          />
          {collapsed.ended ? null : ended.length === 0 ? (
            <p className="local-sessions-empty">No sessions ended in the last day.</p>
          ) : (
            <ul id="sessions-ended" className="list local-feed-cards">
              {ended.flatMap((s) => [
                <EndedRow
                  key={sessionKey(s)}
                  session={s}
                  open={open}
                  focused={rows.focused === sessionKey(s)}
                />,
                peekRow(s),
              ])}
            </ul>
          )}
        </section>
      </SessionMenu.Provider>
    </div>
  );
}
