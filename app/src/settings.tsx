import { Avatar } from "@baum/viewer/components/avatar";
import { BrandMark } from "@baum/viewer/components/brand-logo";
import { cn } from "@baum/viewer/components/classnames";
import { DialogDetail, DialogHeader, DialogTitle } from "@baum/viewer/components/dialog-shell";
import { dialogClassName, fieldClassName } from "@baum/viewer/components/primitive-classes";
import { ListRow } from "@baum/viewer/components/list-row";
import { usePreferences, type HowItWorksChoice, type PageModifier } from "./preferences";
import { PlanUsageSettings } from "./plan-usage-settings";
import {
  Fragment,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentType,
  type FocusEvent,
  type ReactNode,
} from "react";
import type { ViewerLinkProps } from "@baum/viewer/navigation";
import {
  Alert,
  Badge,
  Button,
  CloseButton,
  LiveDot,
  SegmentedControl,
} from "@baum/viewer/components/ui";
import { Empty } from "@baum/viewer/components/states";
import {
  formatCount,
  formatDateTime,
  formatRelative,
  githubAvatarURL,
} from "@baum/viewer/components/format";
import {
  agentName,
  appURL,
  automaticNotice,
  homePath,
  isActiveJob,
  navigate,
  sameRepository,
  parseAgentRequests,
  request,
  saveAgentSettings,
  type Automatic,
  type AutomaticStatus,
  type Clone,
  DEFAULT_UNIT_SCOPERS,
  type UnitScoper,
  UNIT_SCOPERS,
  type Entry,
  type Job,
  type GitHubConnection,
  type Repository,
  type DiagnosticReport,
  type IssueParts,
  type DecisionSettings,
  type PromptEntry,
  type RepositoryPromptEntry,
} from "./api";
import {
  readPanelSettings,
  type PanelAgent,
  type PanelMode,
  type PanelSettings,
} from "./console-api";
import { onPanelSettingsChanged, panelSettingsChanged } from "./session-panel";
import {
  RepositoryPicker,
  CloneActions,
  earlierNamesWarning,
  useCloneActions,
} from "./repositories";
import { MenuButton, useContextMenu, type MenuItem } from "./context-menu";
import { ListSection } from "./list";
import { DecisionsRevision } from "./decisions";
import { IntegrationConnections, LinearConnectPrompt } from "./integrations";
import { GitHubConnectionSection } from "./github-connection";
import { OrganizationAccessNotice } from "./organization-access";
import { messages as githubMessages } from "./github-auth";
import { CodexHookWarning, type useCodexHookTrust } from "./codex-hooks";
import { DiagnosticsSection } from "./diagnostics";
import { pendingUpdate, UpdatesSection, type AppUpdates } from "./desktop/updates";
import { desktopShell, invoke } from "./desktop/native";
import { withCode } from "./desktop/code-terms";
import { Notice, PageBar, PanelHeader, RefreshButton } from "./shell";
import { listKeys, MAC, onBody, pageModifier, useRowFocus, useShortcuts } from "./shortcuts";
import {
  TerminalIcon,
  SessionsIcon,
  CheckIcon,
  SearchIcon,
  CloseIcon,
  PlusIcon,
  ChevronLeftIcon,
} from "@baum/viewer/components/icons";
import { DecisionsDisclosure, harnesses, harnessName, signIn } from "./desktop/reviews";
import { effortLabels, modelEfforts, supportedEffort } from "./model-effort";
import {
  describeCommand,
  commandMissing,
  commandMissingWarning,
  hooksMissing,
  hooksMissingWarning,
  describeAgent,
  agentConnected,
  agentUpdatable,
  agentHookNote,
  agentNeedsAction,
  agentUnsupported,
  terminalSetup,
  displayPath,
  type Agent,
  type SetupView,
  type Outcome,
  decisionModelDefaults,
  detectedHarnesses,
  agentStates,
  type AgentStates,
  modelName,
  modelPresets,
  type PullRequests,
  modeSettings,
  reviewMode,
  reviewModes,
  type ReviewMode,
  type Updates,
  type ReviewSettings,
} from "./desktop/setup-model";
import { CommandText, useCopy } from "./desktop/terminal-setup";
import { useModal } from "./modal";
import { ReportProblemDialog } from "./report-problem";
import { LoadingStatus } from "./nine-dots";
import { useVisibleInterval } from "./visible-interval";
import { isCustom, PromptList, promptsNeedAttention } from "./prompt-editor";
import { AppearanceSection } from "./settings-appearance";
import { LanguageSupportSection } from "./settings-language-support";
import { TileLibrarySection } from "./settings-tiles";
import { tileLibrary } from "./tile-library";

/** The settings' controls, in the shared field look; widths stay the page's
 *  (`settings-select`). */
const SELECT_FIELD = fieldClassName({ kind: "select" });
const INPUT_FIELD = fieldClassName();

/** The harness and model reviews use, and the ones fixes use: an empty
 *  `fix_backend` follows the review's. */
export type ReviewDefaults = {
  backend: string;
  model: string;
  /** Reasoning efforts; empty is the agent's own. */
  effort?: string;
  fix_backend?: string;
  fix_model?: string;
  fix_effort?: string;
  /** Whether the fix agent's commands get network access; absent is on. */
  fix_network?: boolean;
  /** The agent of reviews of several pull requests (units and groups); an
   *  empty `unit_backend` follows the review's. */
  unit_backend?: string;
  unit_model?: string;
  unit_effort?: string;
  /** Whose bot comments fixes act on: every bot except the listed ones, or
   *  only the listed ones; no logins is every bot. */
  fix_bots?: { mode: "except" | "only"; logins: string[] };
  /** The Claude Code configuration directories reviews and fixes run with;
   *  empty leaves it to the environment, which gives
   *  `default_claude_config_dir`. `claude_config_dirs` are the ones baum
   *  knows on this computer. */
  claude_config_dir?: string;
  fix_claude_config_dir?: string;
  default_claude_config_dir?: string;
  claude_config_dirs?: string[];
  /** The same for Codex: the CODEX_HOME reviews and fixes run with. */
  codex_home?: string;
  fix_codex_home?: string;
  default_codex_home?: string;
  codex_homes?: string[];
  /** The user's home directory, written as ~ in those paths. */
  home?: string;
};

function errorText(error: unknown) {
  return error instanceof Error ? error.message : "Local request failed.";
}

/** "auto" has no tile: it shows as the harness it runs first. */
function shownBackend(backend: string) {
  return backend === "auto" || !backend ? "claude" : backend;
}

/** Only Claude Code and Codex confine an agent with write access, so only
 *  they fix pull requests. */
const fixHarnesses = ["claude", "codex"];

/** The harnesses that can make data extraction's structured calls, those
 *  with a default decision model. */
const extractionHarnesses = Object.keys(decisionModelDefaults);

export const settingsSections = [
  "general",
  "appearance",
  "reviews",
  "fixes",
  "panel",
  "connections",
  "computer",
  "prompts",
  "tiles",
] as const;
export type SettingsSection = (typeof settingsSections)[number];
const sectionTitles: Record<SettingsSection, string> = {
  general: "General",
  appearance: "Appearance",
  reviews: "Reviews",
  fixes: "Fixes",
  panel: "Session panel",
  connections: "Connections",
  computer: "This computer",
  prompts: "Prompts",
  tiles: "Tile library",
};

/** The controls the keyboard steps through in the shown section, in reading
 *  order. */
const SECTION_CONTROLS = [
  "button:not(:disabled)",
  "input:not(:disabled):not([type='hidden'])",
  "select:not(:disabled)",
  "textarea:not(:disabled)",
  "a[href]",
  "summary",
].join(", ");

/** Settings' keys (`SETTINGS_SHORTCUTS`), beside Tab (`useTabStops`), as a
 *  review page's are: Shift+J/Shift+↓ and Shift+K/Shift+↑ move to the next or
 *  previous section from anywhere, and 1 to 9 jump to one. j/↓ and k/↑ step
 *  through the shown section's controls; from the section list j goes to its
 *  first control and k to its last, as Enter, l or → go to the first. Enter or
 *  Space changes the focused control, and Esc, h or ← go back to the list. Esc
 *  in a text field or select gives it up first (`useEscapeBlurs`), leaving the
 *  place in the section, so j and k go on from it. */
function useSettingsKeys<S extends string>(
  sections: readonly S[],
  section: S,
  setSection: (section: S) => void,
  /** Esc on the section list: where the page goes back to, if anywhere. */
  back?: () => void,
) {
  const nav = useRef<HTMLElement>(null);
  const content = useRef<HTMLDivElement>(null);
  // The control last focused in the section, kept while a field is given up.
  const at = useRef<HTMLElement | null>(null);
  const navItem = (id: S) =>
    nav.current?.querySelector<HTMLElement>(`[data-section="${id}"]`) ?? null;
  const controls = () =>
    Array.from(content.current?.querySelectorAll<HTMLElement>(SECTION_CONTROLS) ?? []).filter(
      (control) => !control.closest("[hidden], [inert], details:not([open]) > :not(summary)"),
    );
  const focus = (target: HTMLElement | null | undefined) => {
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: "nearest" });
  };
  const show = (next: S) => {
    at.current = null;
    setSection(next);
    focus(navItem(next));
  };
  // A section opened through navigation can leave focus on nothing;
  // it goes to the section's place in the list, so the keys go on from there.
  useEffect(() => {
    at.current = null;
    if (document.activeElement === document.body) navItem(section)?.focus({ preventScroll: true });
  }, [section]);
  useShortcuts((event) => {
    const key = event.key.length === 1 ? event.key.toLowerCase() : event.key;
    const step = key === "j" || key === "ArrowDown" ? 1 : key === "k" || key === "ArrowUp" ? -1 : 0;
    if (step && event.shiftKey) {
      event.preventDefault();
      const index = sections.indexOf(section);
      show(sections[Math.min(sections.length - 1, Math.max(0, index + step))]!);
      return;
    }
    if (event.shiftKey && key.length === 1) return;
    const active = document.activeElement;
    const inSection =
      active instanceof HTMLElement &&
      content.current?.contains(active) &&
      active !== content.current;
    const current = inSection
      ? active
      : onBody(event) && at.current?.isConnected && content.current?.contains(at.current)
        ? at.current
        : null;
    if (current) {
      // The arrow keys move within a group of radios, as a browser does.
      if (
        key.startsWith("Arrow") &&
        current instanceof HTMLInputElement &&
        current.type === "radio" &&
        current.closest('[role="radiogroup"]')
      )
        return;
      if (step) {
        event.preventDefault();
        const list = controls();
        const index = list.indexOf(current);
        focus(list[Math.min(list.length - 1, Math.max(0, index + step))] ?? list[0]);
      } else if (key === "Escape" || key === "h" || key === "ArrowLeft") {
        event.preventDefault();
        at.current = null;
        focus(navItem(section));
      } else if (
        key === "Enter" &&
        current instanceof HTMLInputElement &&
        (current.type === "checkbox" || current.type === "radio")
      ) {
        // Space already does this; Enter does too, as on a button.
        event.preventDefault();
        current.click();
      }
      return;
    }
    if (step) {
      const list = controls();
      const target = step > 0 ? list[0] : list[list.length - 1];
      if (!target) return;
      event.preventDefault();
      focus(target);
    } else if (/^[1-9]$/.test(key) && sections[Number(key) - 1]) {
      event.preventDefault();
      show(sections[Number(key) - 1]!);
    } else if (key === "Escape" && back) {
      event.preventDefault();
      back();
    } else if (key === "Enter" || key === "l" || key === "ArrowRight") {
      const first = controls()[0];
      if (!first) return;
      event.preventDefault();
      focus(first);
    }
  });
  return {
    nav,
    content,
    onFocus: (event: FocusEvent) => {
      if (event.target instanceof HTMLElement && event.target !== content.current)
        at.current = event.target;
    },
  };
}

/** The section a `section` query value names; anything else is General. */
export function settingsSection(value: string | null): SettingsSection {
  return settingsSections.includes(value as SettingsSection)
    ? (value as SettingsSection)
    : "general";
}

type Tone = "positive" | "caution" | "critical" | "neutral";

/** Where something stands, drawn as a coloured dot beside its words. */
function Dot({ tone }: { tone: Tone }) {
  return <span className="settings-dot" data-tone={tone} aria-hidden="true" />;
}

/** How the GitHub connection reads in the section list. */
function githubHealth(github: GitHubConnection | null): { tone: Tone; detail: string } {
  if (!github) return { tone: "neutral", detail: "Checking the connection…" };
  if (github.pending) return { tone: "caution", detail: "Waiting for you to finish signing in." };
  if (github.error)
    return {
      tone: "critical",
      detail: githubMessages[github.error] ?? "The connection needs attention.",
    };
  if (github.override)
    return { tone: "positive", detail: `Using a credential from ${github.source ?? "elsewhere"}.` };
  if (github.saved)
    return { tone: "positive", detail: `Signed in as ${github.login ?? "you"} on ${github.host}.` };
  return { tone: "critical", detail: "Not connected. baum needs GitHub to find pull requests." };
}

/** The agent that fixes, in words, and whether it can. */
function fixSummary(defaults: ReviewDefaults): { label: string; fixable: boolean } {
  if (defaults.fix_backend)
    return {
      label: [
        harnessName(defaults.fix_backend),
        defaults.fix_model && modelName(defaults.fix_model),
      ]
        .filter(Boolean)
        .join(" · "),
      fixable: true,
    };
  const review = shownBackend(defaults.backend);
  return {
    label: `Same as reviews (${harnessName(review)})`,
    fixable: fixHarnesses.includes(review),
  };
}

/** A setting on one line: its name and a sentence about it on the left, its
 *  control on the right; narrow, the control drops below. */
export function SettingRow({
  label,
  htmlFor,
  detail,
  children,
  pick = false,
}: {
  label: ReactNode;
  htmlFor?: string;
  detail?: ReactNode;
  children?: ReactNode;
  /** A row of choices (model, effort, which pull requests): its controls
   *  sit on the right beside the name and its sentence, and drop below them
   *  only when the panel is too narrow for both. */
  pick?: boolean;
}) {
  return (
    <div className={pick ? "settings-row settings-row-pick" : "settings-row"}>
      <div className="settings-row-text">
        {htmlFor ? (
          <label htmlFor={htmlFor} className="settings-row-label">
            {label}
          </label>
        ) : (
          <span className="settings-row-label">{label}</span>
        )}
        {detail ? <div className="settings-row-detail">{detail}</div> : null}
      </div>
      {children ? <div className="settings-row-control">{children}</div> : null}
    </div>
  );
}

/** A section's title and what it holds, with the outcome of its last save. */
export function SectionHead({
  id,
  title,
  detail,
  status,
}: {
  id: string;
  title: string;
  detail?: ReactNode;
  status?: ReactNode;
}) {
  return (
    <header className="settings-section-head">
      <div className="min-w-0">
        <h2 id={id}>{title}</h2>
        {detail ? <p>{detail}</p> : null}
      </div>
      {status}
    </header>
  );
}

/** Saves review, fix and data extraction choices as they change. Each section sends all of its
 *  choices, so one PUT runs at a time and a change made meanwhile replaces any
 *  other waiting one: an older choice never lands after a newer one. The app
 *  reads its state again once nothing waits, and `Saved` shows for a moment.
 *  `failures` counts failed saves, so a section puts its controls back. */
function useAutoSave(changed: () => Promise<void>, path = "api/automatic") {
  const [state, setState] = useState<"idle" | "saving" | "saved">("idle");
  const [error, setError] = useState("");
  const [failures, setFailures] = useState(0);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const waiting = useRef<Record<string, unknown> | null>(null);
  const busy = useRef(false);
  const pending = () => busy.current || waiting.current !== null;
  useEffect(() => () => clearTimeout(timer.current), []);
  const drain = async () => {
    busy.current = true;
    clearTimeout(timer.current);
    setState("saving");
    setError("");
    let failure = "";
    while (waiting.current) {
      const body = waiting.current;
      waiting.current = null;
      try {
        await request(path, body, "PUT");
        failure = "";
      } catch (e) {
        failure = errorText(e);
      }
      // Read the state even after a failure: an earlier save may have landed.
      if (!waiting.current) {
        await changed().catch((e: unknown) => {
          failure ||= errorText(e);
        });
      }
    }
    busy.current = false;
    setError(failure);
    if (failure) {
      setState("idle");
      setFailures((n) => n + 1);
    } else {
      setState("saved");
      timer.current = setTimeout(() => setState("idle"), 2000);
    }
  };
  const save = (body: Record<string, unknown>) => {
    // A save that waits keeps the fields of the one it replaces, so a control
    // that sends one field (such as fix_network) and one that sends a whole
    // section never drop each other's change.
    waiting.current = { ...waiting.current, ...body };
    if (!busy.current) void drain();
  };
  const status = (
    <p role="status" className="settings-saved">
      {state === "saving" ? "Saving…" : state === "saved" ? "Saved" : ""}
    </p>
  );
  return { save, pending, error, status, failures, saving: state === "saving" };
}

/** How many tile types the library holds, for the section list's line:
 *  read when Settings opens and again whenever the Tile library's open type
 *  changes (a change there goes back to the list or another type); null
 *  until read or when it cannot be. */
function useTileTypeCount(open: string | null | undefined) {
  const [count, setCount] = useState<number | null>(null);
  const [reads, setReads] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: `open` and `reads` ask for a new read
  useEffect(() => {
    let live = true;
    tileLibrary.list().then(
      (list) => {
        if (live) setCount(list.length);
      },
      () => {
        if (live) setCount(null);
      },
    );
    return () => {
      live = false;
    };
  }, [open, reads]);
  return { count, reload: () => setReads((n) => n + 1) };
}

/** The prompts baum uses, read once and kept in step with each save so the
 *  section list and the section agree. */
export function usePrompts() {
  const [entries, setEntries] = useState<PromptEntry[] | null>(null);
  const [error, setError] = useState("");
  const load = () =>
    request<{ prompts: PromptEntry[] }>("api/settings/prompts")
      .then((body) => {
        setEntries(body.prompts ?? []);
        setError("");
      })
      .catch((e: unknown) => setError(errorText(e)));
  // biome-ignore lint/correctness/useExhaustiveDependencies: read once; saves return their entry
  useEffect(() => {
    void load();
  }, []);
  const replace = (entry: PromptEntry) =>
    setEntries((all) => all?.map((e) => (e.id === entry.id ? entry : e)) ?? all);
  return { entries, error, load, replace };
}

/** Settings › Prompts: every prompt baum uses for reviews, fixes and data
 *  extraction, replaceable as a whole. */
export function PromptsSection({ prompts }: { prompts: ReturnType<typeof usePrompts> }) {
  return (
    <section aria-labelledby="settings-prompts-heading" className="settings-section">
      <SectionHead
        id="settings-prompts-heading"
        title="Prompts"
        detail="The instructions baum gives its agents. A custom prompt replaces the built-in one in every repository without a prompt of its own, set on its page under Repositories. Custom prompts stay on this computer."
      />
      {prompts.error ? (
        <Alert>
          {prompts.error}{" "}
          <Button variant="secondary" size="compact" onClick={() => void prompts.load()}>
            Try again
          </Button>
        </Alert>
      ) : null}
      {prompts.entries ? (
        <PromptList entries={prompts.entries} replace={prompts.replace} />
      ) : prompts.error ? null : (
        <LoadingStatus block>Reading the prompts…</LoadingStatus>
      )}
    </section>
  );
}

/** One repository's prompts, read once and kept in step with each save so
 *  the section list and the section agree. */
export function useRepositoryPrompts(repository: string) {
  const [entries, setEntries] = useState<RepositoryPromptEntry[] | null>(null);
  const [error, setError] = useState("");
  const load = () =>
    request<{ prompts: RepositoryPromptEntry[] }>(`api/repositories/${repository}/prompts`)
      .then((body) => {
        setEntries(body.prompts ?? []);
        setError("");
      })
      .catch((e: unknown) => setError(errorText(e)));
  // biome-ignore lint/correctness/useExhaustiveDependencies: read once; saves return their entry
  useEffect(() => {
    void load();
  }, [repository]);
  const replace = (entry: PromptEntry) =>
    setEntries(
      (all) => all?.map((e) => (e.id === entry.id ? (entry as RepositoryPromptEntry) : e)) ?? all,
    );
  return { entries, error, load, replace };
}

/** A repository's Prompts section, each prompt saved straight to the daemon
 *  by its own editor. */
export function RepositoryPrompts({
  repository,
  prompts,
}: {
  repository: string;
  prompts: ReturnType<typeof useRepositoryPrompts>;
}) {
  return (
    <section aria-labelledby="repository-prompts-heading" className="settings-section">
      <SectionHead
        id="repository-prompts-heading"
        title="Prompts"
        detail="A prompt customised here replaces the global one for this repository only. Each saves on its own; unsaved text is lost when you leave this page."
      />
      {prompts.error ? (
        <Alert>
          {prompts.error}{" "}
          <Button variant="secondary" size="compact" onClick={() => void prompts.load()}>
            Try again
          </Button>
        </Alert>
      ) : null}
      {prompts.entries ? (
        <PromptList entries={prompts.entries} repository={repository} replace={prompts.replace} />
      ) : prompts.error ? null : (
        <LoadingStatus block>Reading the prompts…</LoadingStatus>
      )}
    </section>
  );
}

/** Why `work` will fail while `backend` is not installed or signed out, and
 *  what to do. */
function AgentCaution({
  backend,
  work,
  agents,
}: {
  backend: string;
  work: string;
  agents: AgentStates;
}) {
  return (
    <span className="settings-caution">
      {agents[backend] === "not installed" ? (
        `${harnessName(backend)} isn't installed on this computer, so ${work} will fail. Install it, or choose another agent.`
      ) : (
        <>
          {harnessName(backend)} isn't signed in, so {work} will fail. {signIn[backend]}.
        </>
      )}
    </span>
  );
}

const CUSTOM = "\u0000custom";

/** The sizes offered for the largest pull request reviewed automatically, in
 *  changed lines; 0 is no limit. A limit set elsewhere is listed as well. */
const LINE_LIMITS = [1000, 5000, 10000, 25000, 50000, 100000, 0];
const DEFAULT_MAX_LINES = 10000;
const lineLimitLabel = (lines: number) =>
  lines === 0 ? "No limit" : `${lines.toLocaleString("en-US")} lines`;

const scopes: { value: PullRequests; label: string }[] = [
  { value: "all", label: "All" },
  { value: "both", label: "Mine and requested" },
  { value: "authored", label: "Only mine" },
  { value: "requested", label: "Only requested" },
  { value: "inboxes", label: "In my inboxes" },
];

/** What tells one account of an agent from another: its configuration
 *  directory, as `GET api/settings` reports it per agent. */
const accounts: Record<
  string,
  {
    name: string;
    folder: string;
    placeholder: string;
    known: (d: ReviewDefaults) => string[] | undefined;
    fallback: (d: ReviewDefaults) => string | undefined;
  }
> = {
  claude: {
    name: "Claude Code account",
    folder: ".claude",
    placeholder: "~/.claude-work",
    known: (d) => d.claude_config_dirs,
    fallback: (d) => d.default_claude_config_dir,
  },
  codex: {
    name: "Codex account",
    folder: ".codex",
    placeholder: "~/.codex-work",
    known: (d) => d.codex_homes,
    fallback: (d) => d.default_codex_home,
  },
};

/** The draft field holding `backend`'s configuration directory. */
const accountField = (backend: string) =>
  backend === "codex" ? ("codex_home" as const) : ("claude_config_dir" as const);

/** The configuration directory (CLAUDE_CONFIG_DIR, CODEX_HOME) a use case
 *  runs its agent with, behind an Advanced disclosure that starts closed
 *  unless one is chosen: "" leaves it to the environment. An agent without
 *  one shows nothing. */
function AccountAdvanced({
  id,
  backend,
  value,
  defaults,
  onChange,
}: {
  id: string;
  backend: string;
  value: string;
  defaults: ReviewDefaults;
  onChange: (next: string) => void;
}) {
  const account = accounts[backend];
  const known = [
    ...new Set([...((account && account.known(defaults)) ?? []), ...(value ? [value] : [])]),
  ];
  const [custom, setCustom] = useState(false);
  const [text, setText] = useState("");
  // A saved choice ends the typing; a failed save keeps the field to correct.
  // biome-ignore lint/correctness/useExhaustiveDependencies: `value` changing is the signal
  useEffect(() => setCustom(false), [value]);
  if (!account) return null;
  const commit = () => {
    const next = text.trim();
    if (next && next !== value) onChange(next);
  };
  const fallback = account.fallback(defaults);
  // A daemon older than this page, still finishing its jobs after an update,
  // sends no home; the usual default directory then tells where it is.
  const home =
    defaults.home ||
    (fallback?.endsWith(`/${account.folder}`) ? fallback.slice(0, -account.folder.length - 1) : "");
  const display = (dir: string) => displayPath(dir, home);
  // The default is in the list under its own name, not a second time by path.
  const others = known.filter((dir) => dir !== fallback || dir === value);
  return (
    <details className="settings-advanced" open={value ? true : undefined}>
      <summary>Advanced</summary>
      <SettingRow
        pick
        label={account.name}
        htmlFor={id}
        detail={
          <>
            Pick another account's folder to run with its sign-in and plan
            {fallback ? (
              <>
                {" "}
                instead of <code>{display(fallback)}</code>
              </>
            ) : null}
            .
          </>
        }
      >
        <div className="settings-model">
          <select
            id={id}
            className={cn(SELECT_FIELD, "settings-select")}
            value={custom ? CUSTOM : value}
            onChange={(event) => {
              const next = event.target.value;
              setCustom(next === CUSTOM);
              if (next === CUSTOM) setText("");
              else if (next !== value) onChange(next);
            }}
          >
            <option value="">Default</option>
            {others.map((dir) => (
              <option key={dir} value={dir}>
                {display(dir)}
              </option>
            ))}
            <option value={CUSTOM}>Another directory…</option>
          </select>
          {custom ? (
            <input
              className={cn(INPUT_FIELD, "settings-select")}
              aria-label={`${account.name} folder`}
              placeholder={account.placeholder}
              value={text}
              spellCheck={false}
              onChange={(event) => setText(event.target.value)}
              onBlur={commit}
              onKeyDown={(event) => {
                if (event.key === "Enter") commit();
              }}
            />
          ) : null}
        </div>
      </SettingRow>
    </details>
  );
}

/** The harness and model a desktop app or daemon page shows, as one select
 *  per row. `same` adds a first choice that follows another setting. */
function AgentSelect({
  id,
  value,
  options,
  same,
  disabled,
  agents = {},
  onChange,
}: {
  id: string;
  value: string;
  options: string[];
  same?: string;
  disabled?: boolean;
  /** Agents the desktop app found not installed or signed out, labelled so. */
  agents?: AgentStates;
  onChange: (next: string) => void;
}) {
  // A saved harness the app no longer offers, such as a retired backend from
  // the config file, shows as chosen so choosing any offered one is a change.
  const unavailable = value !== "" && !options.includes(value) ? value : null;
  return (
    <select
      id={id}
      className={cn(SELECT_FIELD, "settings-select")}
      value={value}
      disabled={disabled}
      onChange={(event) => onChange(event.target.value)}
    >
      {same !== undefined ? <option value="">{same}</option> : null}
      {unavailable !== null ? (
        <option value={unavailable} disabled>
          {harnessName(unavailable)} (no longer offered)
        </option>
      ) : null}
      {options.map((option) => (
        <option key={option} value={option}>
          {harnessName(option)}
          {agents[option] ? ` (${agents[option]})` : ""}
        </option>
      ))}
    </select>
  );
}

/** The harness's models, after "Agent default" when offered, and a name
 *  typed in by hand, which is saved when the field is left or Enter is
 *  pressed. */
function ModelField({
  id,
  backend,
  value,
  disabled,
  agentDefault,
  onChange,
}: {
  id: string;
  backend: string;
  value: string;
  disabled?: boolean;
  /** Offers "Agent default" first, an empty model: the agent picks its own. */
  agentDefault?: boolean;
  onChange: (next: string) => void;
}) {
  const presets = modelPresets[backend] ?? [];
  const [custom, setCustom] = useState(!presets.includes(value) && !(agentDefault && !value));
  const [text, setText] = useState(value);
  useEffect(() => setText(value), [value]);
  const commit = () => {
    const next = text.trim();
    if (!next) setText(value);
    else if (next !== value) onChange(next);
  };
  return (
    <div className="settings-model">
      <select
        id={id}
        className={cn(SELECT_FIELD, "settings-select")}
        value={custom ? CUSTOM : value}
        disabled={disabled}
        onChange={(event) => {
          const next = event.target.value;
          setCustom(next === CUSTOM);
          if (next === CUSTOM) setText(presets.includes(value) ? "" : value);
          else onChange(next);
        }}
      >
        {agentDefault ? <option value="">Agent default</option> : null}
        {presets.map((model) => (
          <option key={model} value={model}>
            {modelName(model)}
          </option>
        ))}
        <option value={CUSTOM}>Custom…</option>
      </select>
      {custom ? (
        <input
          className={cn(INPUT_FIELD, "settings-select")}
          aria-label="Custom model"
          placeholder={`Model name, as ${harnessName(backend)} lists it`}
          value={text}
          disabled={disabled}
          spellCheck={false}
          onChange={(event) => setText(event.target.value)}
          onBlur={commit}
          onKeyDown={(event) => {
            if (event.key === "Enter") commit();
          }}
        />
      ) : null}
    </div>
  );
}

/** A use case's reasoning effort, beside its model: "" leaves it to the
 *  agent, then the levels onboarding offers for the model (modelEfforts).
 *  A saved level the list doesn't have still shows as chosen. */
function EffortSelect({
  id,
  label,
  backend,
  model,
  value,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  backend: string;
  model: string;
  value: string;
  disabled?: boolean;
  onChange: (next: string) => void;
}) {
  const levels = ["", ...modelEfforts(backend, model)];
  const items = (levels.includes(value) ? levels : [...levels, value]).map((level) => ({
    value: level,
    label: effortLabels[level] ?? level,
  }));
  return (
    <select
      id={id}
      aria-label={label}
      title="How hard the agent thinks. Default leaves it to the agent; higher thinks longer and costs more."
      className={cn(SELECT_FIELD, "settings-select settings-effort")}
      value={value}
      disabled={disabled}
      onChange={(event) => onChange(event.target.value)}
    >
      {items.map((item) => (
        <option key={item.value} value={item.value}>
          {item.value ? `${item.label} effort` : "Default effort"}
        </option>
      ))}
    </select>
  );
}

/** The global review settings: whether baum reviews on its own, which pull
 *  requests, and the agent, model and effort that write reviews. */
export function ReviewsSection({
  automatic,
  defaults,
  changed,
  available,
  agents = {},
}: {
  automatic: Automatic;
  defaults: ReviewDefaults;
  changed: () => Promise<void>;
  /** The agents found on this computer; undefined when the app cannot tell. */
  available?: readonly string[];
  /** Agents the desktop app found not installed or signed out. */
  agents?: AgentStates;
}) {
  const saved: ReviewSettings & {
    effort: string;
    auto: boolean;
    claude_config_dir: string;
    codex_home: string;
    max_lines: number;
  } = {
    // "auto" shows as the harness it would start with, but stays auto. No
    // model is the agent's default, which is what runs.
    backend: shownBackend(defaults.backend),
    model: defaults.backend === "auto" ? "" : defaults.model,
    automatic: automatic.enabled,
    updates: automatic.updates ?? "always",
    pull_requests: (automatic.pull_requests ?? "both") as PullRequests,
    max_lines: automatic.max_lines ?? DEFAULT_MAX_LINES,
    effort: defaults.effort ?? "",
    auto: defaults.backend === "auto" || !defaults.backend,
    claude_config_dir: defaults.claude_config_dir ?? "",
    codex_home: defaults.codex_home ?? "",
  };
  const key = JSON.stringify(saved);
  const [draft, setDraft] = useState(saved);
  const { save, error, status, failures } = useAutoSave(changed);
  // A save, another window or the tray changes what is saved; a failed save
  // puts the controls back.
  // biome-ignore lint/correctness/useExhaustiveDependencies: `key` stands for `saved`
  useEffect(() => setDraft(saved), [key, failures]);
  const change = (patch: Partial<typeof saved>) => {
    const next = { ...draft, ...patch };
    // Picking an agent or a model ends auto; any other change leaves it.
    if (patch.backend !== undefined || patch.model !== undefined) next.auto = false;
    // A new agent or model may not offer the effort that was chosen.
    next.effort = supportedEffort(next.backend, next.model, next.effort);
    setDraft(next);
    save({
      enabled: next.automatic,
      // Never leaves what a push does as it was.
      ...(next.automatic ? { updates: next.updates } : {}),
      backend: next.auto ? "auto" : next.backend,
      model: next.auto ? "" : next.model,
      effort: next.effort,
      pull_requests: next.pull_requests,
      // Sent only when it changes, so a daemon without the limit never sees it.
      ...(next.max_lines !== saved.max_lines ? { max_lines: next.max_lines } : {}),
      // Sent only when they change, so other saves never touch them.
      ...(next.claude_config_dir !== saved.claude_config_dir
        ? { claude_config_dir: next.claude_config_dir }
        : {}),
      ...(next.codex_home !== saved.codex_home ? { codex_home: next.codex_home } : {}),
    });
  };
  // "auto" has no tile; it shows as the harness it runs first, and stays auto
  // until the person picks one.
  const shown = shownBackend(draft.backend);
  const harness = harnesses.find((h) => h.id === shown);
  const mode = reviewMode(draft.automatic, draft.updates as Updates);
  return (
    <section aria-labelledby="settings-reviews-heading" className="settings-section">
      <SectionHead
        id="settings-reviews-heading"
        title="Reviews"
        detail="Which pull requests baum reviews on its own, the agent that writes the reviews, and how the review page reads."
        status={status}
      />
      {error ? <Alert>{error}</Alert> : null}
      {available?.length === 0 ? (
        <p role="status" className="settings-caution">
          Neither Claude Code nor Codex is installed on this computer, so baum can't write reviews.
          Install one and open it in your terminal to sign in; baum doesn't switch to another agent.
        </p>
      ) : null}
      <h3 className="settings-subhead">Automatic reviews</h3>
      <div className="local-panel settings-list">
        <SettingRow
          pick
          label="Review pull requests automatically"
          htmlFor="review-automatic"
          detail={`${reviewModes.find((m) => m.id === mode)!.detail} Drafts, forks and authors without write access are skipped.`}
        >
          <select
            id="review-automatic"
            className={cn(SELECT_FIELD, "settings-select settings-model-pick")}
            value={mode}
            onChange={(event) => change(modeSettings(event.target.value as ReviewMode))}
          >
            {reviewModes.map((m) => (
              <option key={m.id} value={m.id}>
                {m.label}
              </option>
            ))}
          </select>
        </SettingRow>
        {draft.automatic ? (
          <SettingRow
            pick
            label="Which pull requests"
            htmlFor="review-pull-requests"
            detail={
              draft.pull_requests === "all" ? (
                <span id="review-all-note">
                  Every pull request in your repositories gets reviewed, including your team's, so
                  reviews, notifications and cost grow with their activity.
                </span>
              ) : draft.pull_requests === "inboxes" ? (
                <span id="review-inboxes-note">
                  Pull requests in any inbox with Review automatically on get reviewed. Each inbox
                  has the switch on its edit page; it is on unless you turn it off.
                </span>
              ) : null
            }
          >
            <select
              id="review-pull-requests"
              className={cn(SELECT_FIELD, "settings-select settings-model-pick")}
              value={draft.pull_requests}
              onChange={(event) => change({ pull_requests: event.target.value as PullRequests })}
            >
              {scopes.map((scope) => (
                <option key={scope.value} value={scope.value}>
                  {scope.label}
                </option>
              ))}
            </select>
          </SettingRow>
        ) : null}
        {draft.automatic ? (
          <SettingRow
            pick
            label="Largest pull request to review automatically"
            htmlFor="review-max-lines"
            detail="Counts added and deleted lines. A larger pull request is reviewed only when you start it."
          >
            <select
              id="review-max-lines"
              className={cn(SELECT_FIELD, "settings-select settings-model-pick")}
              value={draft.max_lines}
              onChange={(event) => change({ max_lines: Number(event.target.value) })}
            >
              {(LINE_LIMITS.includes(draft.max_lines)
                ? LINE_LIMITS
                : [
                    ...LINE_LIMITS.filter((n) => n > 0 && n < draft.max_lines),
                    draft.max_lines,
                    ...LINE_LIMITS.filter((n) => n === 0 || n > draft.max_lines),
                  ]
              ).map((lines) => (
                <option key={lines} value={lines}>
                  {lineLimitLabel(lines)}
                </option>
              ))}
            </select>
          </SettingRow>
        ) : null}
      </div>
      <h3 className="settings-subhead">Agent and model</h3>
      <div className="local-panel settings-list">
        <SettingRow
          pick
          label="Agent"
          htmlFor="review-agent"
          detail={
            agents[shown] ? (
              <AgentCaution agents={agents} backend={shown} work="reviews" />
            ) : harness ? (
              `Uses ${harness.detail.replace(/^Your/, "your")}.`
            ) : null
          }
        >
          <AgentSelect
            id="review-agent"
            value={shown}
            options={harnesses.map((h) => h.id)}
            agents={agents}
            onChange={(backend) => change({ backend, model: "" })}
          />
        </SettingRow>
        <SettingRow pick label="Model" htmlFor="review-model">
          <div className="settings-pick">
            <ModelField
              // A new harness lists other models, so the field starts over.
              key={shown}
              id="review-model"
              backend={shown}
              value={draft.model}
              agentDefault
              onChange={(model) => change({ model })}
            />
            <EffortSelect
              id="review-effort"
              label="Review reasoning effort"
              backend={shown}
              model={draft.model}
              value={draft.effort}
              onChange={(effort) => change({ effort })}
            />
          </div>
        </SettingRow>
        <AccountAdvanced
          id={shown === "codex" ? "review-codex-home" : "review-claude-config-dir"}
          backend={shown}
          value={draft[accountField(shown)]}
          defaults={defaults}
          onChange={(dir) => change({ [accountField(shown)]: dir })}
        />
      </div>
      <p className="settings-footnote">
        Changes save as you make them and apply to the next review in every repository.
      </p>
      <h3 className="settings-subhead">Review page</h3>
      <div className="local-panel settings-list">
        <HowItWorksRow />
      </div>
    </section>
  );
}

/** How the review page lays out How it works, on this device. */
function HowItWorksRow() {
  const { preferences, update, ready } = usePreferences();
  return (
    <>
      <SettingRow
        label="How it works"
        htmlFor="how-it-works-layout"
        detail="A page per section suits reading with the keyboard. One scrolling page suits a mouse."
      >
        <select
          id="how-it-works-layout"
          disabled={!ready}
          className={cn(SELECT_FIELD, "settings-select")}
          value={preferences.how_it_works}
          onChange={(event) => update({ how_it_works: event.target.value as HowItWorksChoice })}
        >
          <option value="pages">A page per section</option>
          <option value="one_page">One scrolling page</option>
        </select>
      </SettingRow>
    </>
  );
}

/** A choice of an agent of its own beside the reviews' (fixes, unit
 *  reviews): the Agent row, "Same as reviews (model, or agent)" or Claude Code
 *  or Codex, and with one of its own the Model row with its effort. An empty
 *  model shows as "Agent default", the agent's own, which is what runs. A new
 *  agent starts on its default and keeps the effort; following the reviews
 *  again drops both. */
function OwnAgentRows({
  id,
  defaults,
  draft,
  effortLabel,
  agentDetail,
  agents,
  change,
}: {
  /** Prefixes the controls' ids: `<id>-agent`, `<id>-model`, `<id>-effort`. */
  id: string;
  defaults: ReviewDefaults;
  draft: { backend: string; model: string; effort: string };
  effortLabel: string;
  agentDetail: ReactNode;
  agents: AgentStates;
  change: (next: { backend: string; model: string; effort: string }) => void;
}) {
  // A known model's name says the agent too, and keeps the choice short.
  const reviewModel = defaults.backend === "auto" ? "" : defaults.model;
  const reviewAgent =
    reviewModel && modelName(reviewModel) !== reviewModel
      ? modelName(reviewModel)
      : [harnessName(shownBackend(defaults.backend)), reviewModel].filter(Boolean).join(" · ");
  return (
    <>
      <SettingRow pick label="Agent" htmlFor={`${id}-agent`} detail={agentDetail}>
        <AgentSelect
          id={`${id}-agent`}
          value={draft.backend}
          options={fixHarnesses}
          same={`Same as reviews (${reviewAgent})`}
          agents={agents}
          onChange={(backend) =>
            change({ backend, model: "", effort: backend ? draft.effort : "" })
          }
        />
      </SettingRow>
      {draft.backend ? (
        <SettingRow pick label="Model" htmlFor={`${id}-model`}>
          <div className="settings-pick">
            <ModelField
              key={draft.backend}
              id={`${id}-model`}
              backend={draft.backend}
              value={draft.model}
              agentDefault
              onChange={(model) => change({ ...draft, model })}
            />
            <EffortSelect
              id={`${id}-effort`}
              label={effortLabel}
              backend={draft.backend}
              model={draft.model}
              value={draft.effort}
              onChange={(effort) => change({ ...draft, effort })}
            />
          </div>
        </SettingRow>
      ) : null}
    </>
  );
}

/** The agent and model that fix pull requests: the review's, or one of the
 *  harnesses that can fix. */
function FixesSection({
  defaults,
  changed,
  agents = {},
}: {
  defaults: ReviewDefaults;
  changed: () => Promise<void>;
  /** Agents the desktop app found not installed or signed out. */
  agents?: AgentStates;
}) {
  const review = shownBackend(defaults.backend);
  const savedBackend = defaults.fix_backend ?? "";
  const saved = {
    backend: savedBackend,
    model: savedBackend ? (defaults.fix_model ?? "") : "",
    effort: savedBackend ? (defaults.fix_effort ?? "") : "",
    claude_config_dir: savedBackend ? (defaults.fix_claude_config_dir ?? "") : "",
    codex_home: savedBackend ? (defaults.fix_codex_home ?? "") : "",
  };
  const key = JSON.stringify(saved);
  const [draft, setDraft] = useState(saved);
  const { save, error, status, failures } = useAutoSave(changed);
  // biome-ignore lint/correctness/useExhaustiveDependencies: `key` stands for `saved`
  useEffect(() => setDraft(saved), [key, failures]);
  const savedNetwork = defaults.fix_network ?? true;
  const [network, setNetwork] = useState(savedNetwork);
  // biome-ignore lint/correctness/useExhaustiveDependencies: `savedNetwork` stands for the saved choice
  useEffect(() => setNetwork(savedNetwork), [savedNetwork, failures]);
  const changeNetwork = (fix_network: boolean) => {
    setNetwork(fix_network);
    save({ fix_network });
  };
  const savedBots = {
    mode: defaults.fix_bots?.mode ?? "except",
    logins: defaults.fix_bots?.logins ?? [],
  };
  const botsKey = JSON.stringify(savedBots);
  const [botMode, setBotMode] = useState(savedBots.mode);
  const [botText, setBotText] = useState(savedBots.logins.join(", "));
  // biome-ignore lint/correctness/useExhaustiveDependencies: `botsKey` stands for `savedBots`
  useEffect(() => {
    setBotMode(savedBots.mode);
    setBotText(savedBots.logins.join(", "));
  }, [botsKey, failures]);
  const saveBots = (mode: string, text: string) => {
    const logins = text.split(/[\s,]+/).filter(Boolean);
    setBotText(logins.join(", "));
    if (mode === savedBots.mode && logins.join(",") === savedBots.logins.join(",")) return;
    save({ fix_bots: { mode, logins } });
  };
  const change = (next: typeof saved) => {
    setDraft(next);
    save({
      fix_backend: next.backend,
      fix_model: next.model,
      fix_effort: next.effort,
      // Sent only when they change; following reviews again clears them anyway.
      ...(next.backend && next.claude_config_dir !== saved.claude_config_dir
        ? { fix_claude_config_dir: next.claude_config_dir }
        : {}),
      ...(next.backend && next.codex_home !== saved.codex_home
        ? { fix_codex_home: next.codex_home }
        : {}),
    });
  };
  return (
    <section aria-labelledby="settings-fixes-heading" className="settings-section">
      <SectionHead
        id="settings-fixes-heading"
        title="Fixes"
        detail="The agent that fixes conflicts, failing checks and review comments when you ask it to."
        status={status}
      />
      {error ? <Alert>{error}</Alert> : null}
      <div className="local-panel settings-list">
        <OwnAgentRows
          id="fix"
          defaults={defaults}
          draft={draft}
          effortLabel="Fix reasoning effort"
          agents={agents}
          agentDetail={
            !draft.backend && !fixHarnesses.includes(review) ? (
              <span className="settings-caution">
                Reviews use {harnessName(review)}, which can't fix pull requests. Choose Claude Code
                or Codex to fix them.
              </span>
            ) : agents[draft.backend || review] ? (
              <AgentCaution agents={agents} backend={draft.backend || review} work="fixes" />
            ) : (
              "Fixes run in a temporary copy of the pull request's branch."
            )
          }
          // A new agent keeps only its own account's directory.
          change={(next) =>
            change({
              ...draft,
              ...next,
              claude_config_dir: next.backend === "claude" ? draft.claude_config_dir : "",
              codex_home: next.backend === "codex" ? draft.codex_home : "",
            })
          }
        />
        <SettingRow
          label="Network access"
          htmlFor="fix-network"
          detail="Lets the agent install dependencies and fetch what builds and tests need. With it off, the agent can't install dependencies."
        >
          <input
            id="fix-network"
            type="checkbox"
            role="switch"
            className="local-switch"
            checked={network}
            onChange={(event) => changeNetwork(event.target.checked)}
          />
        </SettingRow>
        <SettingRow
          pick
          label="Review bots"
          htmlFor="fix-bots-logins"
          detail="Whose bot comments fixes act on. With no logins every bot counts, such as Copilot and CodeRabbit."
        >
          <div className="settings-pick">
            <select
              id="fix-bots-mode"
              aria-label="Which bots fixes act on"
              className={cn(SELECT_FIELD, "settings-select")}
              value={botMode}
              onChange={(event) => {
                setBotMode(event.target.value as "except" | "only");
                saveBots(event.target.value, botText);
              }}
            >
              <option value="except">Every bot except…</option>
              <option value="only">Only these bots…</option>
            </select>
            <input
              id="fix-bots-logins"
              className={cn(INPUT_FIELD, "settings-select")}
              placeholder="login, login"
              spellCheck={false}
              value={botText}
              onChange={(event) => setBotText(event.target.value)}
              onBlur={() => saveBots(botMode, botText)}
              onKeyDown={(event) => {
                if (event.key === "Enter") saveBots(botMode, botText);
              }}
            />
          </div>
        </SettingRow>
        <AccountAdvanced
          id={draft.backend === "codex" ? "fix-codex-home" : "fix-claude-config-dir"}
          backend={draft.backend}
          value={draft[accountField(draft.backend)]}
          defaults={defaults}
          onChange={(dir) => change({ ...draft, [accountField(draft.backend)]: dir })}
        />
      </div>
      <p className="settings-footnote">
        {draft.backend
          ? "Fixes use this agent in every repository."
          : "Fixes follow the review agent."}
      </p>
    </section>
  );
}

/** The agent and model that review several pull requests together, a review
 *  unit's or a group's: the review's, or one of its own. The units themselves
 *  are found by data extraction (below). */
function UnitReviewsSection({
  defaults,
  changed,
  agents = {},
}: {
  defaults: ReviewDefaults;
  changed: () => Promise<void>;
  /** Agents the desktop app found not installed or signed out. */
  agents?: AgentStates;
}) {
  const savedBackend = defaults.unit_backend ?? "";
  const saved = {
    backend: savedBackend,
    model: savedBackend ? (defaults.unit_model ?? "") : "",
    effort: savedBackend ? (defaults.unit_effort ?? "") : "",
  };
  const key = JSON.stringify(saved);
  const [draft, setDraft] = useState(saved);
  const { save, error, status, failures } = useAutoSave(changed);
  // biome-ignore lint/correctness/useExhaustiveDependencies: `key` stands for `saved`
  useEffect(() => setDraft(saved), [key, failures]);
  const change = (next: typeof saved) => {
    setDraft(next);
    save({ unit_backend: next.backend, unit_model: next.model, unit_effort: next.effort });
  };
  return (
    <section aria-labelledby="settings-units-heading" className="settings-section">
      <SectionHead
        id="settings-units-heading"
        title="Unit reviews"
        detail="The agent that reviews several pull requests together: a review unit's or a group's review."
        status={status}
      />
      {error ? <Alert>{error}</Alert> : null}
      <div className="local-panel settings-list">
        <OwnAgentRows
          id="unit"
          defaults={defaults}
          draft={draft}
          effortLabel="Unit review reasoning effort"
          agents={agents}
          agentDetail={
            agents[draft.backend] ? (
              <AgentCaution agents={agents} backend={draft.backend} work="unit reviews" />
            ) : null
          }
          change={change}
        />
      </div>
      <p className="settings-footnote">
        {draft.backend
          ? "Unit reviews use this agent in every repository. Data extraction finds the units."
          : "Unit reviews follow the review agent. Data extraction finds the units."}
      </p>
    </section>
  );
}

/** Settings › Reviews' Review units: each repository's levels in a line,
 *  changed in place with the setting its page has, through the same save.
 *  Both read the app's repositories, so a change in one shows in the other. */
export function ReviewUnitsSection({
  repositories,
  loading,
  error,
  automatic,
  changed,
  Link,
}: {
  repositories: Repository[];
  /** The first read of the repositories is under way. */
  loading: boolean;
  /** Why the repositories could not be read; "" when they were. */
  error: string;
  automatic: Automatic | null;
  changed: () => Promise<void>;
  Link: ComponentType<ViewerLinkProps>;
}) {
  const [open, setOpen] = useState<string[]>([]);
  const toggle = (name: string) =>
    setOpen((names) => (names.includes(name) ? names.filter((n) => n !== name) : [...names, name]));
  // The groupings each row's switches hold, ahead of what is stored.
  const [drafts, setDrafts] = useState<Record<string, UnitScoper[]>>({});
  const goalsOff = useSessionGoalsOff();
  // Each row's controls' ids, from its name; a name that reads the same once
  // its punctuation is dropped (acme/foo.bar, acme/foo-bar) takes its place.
  const ids: string[] = [];
  for (const [index, { repository }] of repositories.entries()) {
    const id = `settings-units-${repository.replace(/[^\w-]/g, "-")}`;
    ids.push(ids.includes(id) ? `${id}-${index}` : id);
  }
  const linear = repositories.some((repository) =>
    (drafts[repository.repository] ?? storedScopers(primaryClone(repository))).some(
      (scoper) => scoper === "linear_issue" || scoper === "linear_project",
    ),
  );
  const paused = automatic !== null && !automatic.enabled;
  return (
    <section aria-labelledby="settings-review-units-heading" className="settings-section">
      <SectionHead
        id="settings-review-units-heading"
        title="Review units"
        detail={`The groupings each repository makes review units by, also on its page. ${UNITS_OVERLAP}`}
      />
      {repositories.length > 0 ? (
        <ul
          aria-labelledby="settings-review-units-heading"
          className="local-panel settings-list settings-units-list"
        >
          {repositories.map((repository, index) => (
            <RepositoryUnitsRow
              key={repository.repository}
              id={ids[index]!}
              repository={repository}
              open={open.includes(repository.repository)}
              toggle={() => toggle(repository.repository)}
              paused={paused}
              goalsOff={goalsOff}
              changed={changed}
              drafted={(scopers) =>
                setDrafts((all) => ({ ...all, [repository.repository]: scopers }))
              }
              Link={Link}
            />
          ))}
        </ul>
      ) : loading ? (
        <LoadingStatus block>Reading the repositories…</LoadingStatus>
      ) : error ? (
        <Alert>
          Couldn't read the repositories: {error}{" "}
          <Button variant="secondary" size="compact" onClick={() => void changed()}>
            Try again
          </Button>
        </Alert>
      ) : (
        <div className="local-panel">
          <Empty title="No repositories yet">
            Pick one in <Link href={appURL("?page=repositories")}>Repositories</Link> to choose its
            review units here.
          </Empty>
        </div>
      )}
      {linear ? <LinearConnectPrompt needed={LINEAR_UNITS_NEEDED} /> : null}
    </section>
  );
}

/** One repository in Settings › Reviews' Review units: the groupings it has on
 *  and, opened, the switches its page has. */
function RepositoryUnitsRow({
  id,
  repository,
  open,
  toggle,
  paused,
  goalsOff,
  changed,
  drafted,
  Link,
}: {
  /** Starts its controls' ids, unique on the page. */
  id: string;
  repository: Repository;
  open: boolean;
  toggle: () => void;
  paused: boolean;
  goalsOff: string;
  changed: () => Promise<void>;
  /** Called with the groupings its switches hold when they change. */
  drafted: (scopers: UnitScoper[]) => void;
  Link: ComponentType<ViewerLinkProps>;
}) {
  const clone = primaryClone(repository);
  const editor = useRepositoryReviewDraft(clone, changed);
  const { draft, saver } = editor;
  const scopersKey = draft.scopers.join();
  // biome-ignore lint/correctness/useExhaustiveDependencies: when the groupings change
  useEffect(() => drafted(draft.scopers), [scopersKey]);
  // The page link waits for a save under way, so the page opens on what it
  // saved, and stays here when the save fails so its error shows.
  const href = repositoryHref(repository.repository);
  const [leaving, setLeaving] = useState(false);
  useEffect(() => {
    if (!leaving || saver.saving) return;
    setLeaving(false);
    if (!saver.error) navigate(href);
  }, [leaving, saver.saving, saver.error, href]);
  const on = UNIT_SCOPERS.filter((s) => draft.scopers.includes(s.id)).map((s) =>
    s.id === "time_window" ? `${s.name} (${draft.windowDays / 7} wk)` : s.name,
  );
  return (
    <li className="settings-units-repository">
      <SettingRow
        label={
          <Link
            href={href}
            aria-busy={leaving || undefined}
            onClick={(event) => {
              if (!saver.saving) return;
              event.preventDefault();
              setLeaving(true);
            }}
          >
            {repository.repository}
          </Link>
        }
        detail={<span id={`${id}-summary`}>{on.length > 0 ? on.join(", ") : ALL_UNITS_OFF}</span>}
      >
        {saver.status}
        <Button
          variant="secondary"
          size="compact"
          aria-expanded={open}
          aria-controls={open ? id : undefined}
          aria-label={`${open ? "Done changing" : "Change"} review units of ${repository.repository}`}
          onClick={toggle}
        >
          {open ? "Done" : "Change"}
        </Button>
      </SettingRow>
      {saver.error ? (
        <div className="settings-row-notice">
          <Alert>{saver.error}</Alert>
        </div>
      ) : null}
      {open ? (
        <div id={id} className="settings-units-scopers">
          <UnitScoperRows
            id={id}
            clone={clone}
            editor={editor}
            paused={paused}
            goalsOff={goalsOff}
            linearNotice={false}
            className="settings-list"
            aria-label={`Review units of ${repository.repository}`}
          />
        </div>
      ) : null}
    </li>
  );
}

/** The session panel's agents by the harness the other settings name them. */
const panelHarness: Record<PanelAgent, string> = { "claude-code": "claude", codex: "codex" };
const panelAgentOf = (harness: string): PanelAgent | "" =>
  harness === "claude" ? "claude-code" : harness === "codex" ? "codex" : "";

const panelModes: { value: PanelMode; label: string }[] = [
  { value: "auto", label: "Auto" },
  { value: "full", label: "Full access" },
  { value: "workspace", label: "Workspace" },
];
const panelPositions: { value: PanelSettings["position"]; label: string }[] = [
  { value: "bottom", label: "Bottom" },
  { value: "top", label: "Top" },
  { value: "left", label: "Left" },
  { value: "right", label: "Right" },
];

/** Settings › Session panel: the agent and model a new session opens with
 *  (the fix agent's unless chosen), the access it gets and the edge of the
 *  window the panel opens from. */
export function SessionPanelSection({ agents = {} }: { agents?: AgentStates }) {
  const [saved, setSaved] = useState<PanelSettings | null>(null);
  const [loadError, setLoadError] = useState("");
  const load = () => readPanelSettings().then(setSaved);
  // biome-ignore lint/correctness/useExhaustiveDependencies: read once, and again when it changes
  useEffect(() => {
    load().catch((e: unknown) => setLoadError(errorText(e)));
    // A change to the fix or review agent changes what an unchosen agent follows.
    return onPanelSettingsChanged(() => void load().catch(() => {}));
  }, []);
  const { save, error, status, failures } = useAutoSave(async () => {
    await load();
    panelSettingsChanged();
  }, "api/settings/panel");
  // The agent is "" while it follows the fix agent; its model is then the
  // fix agent's too.
  const choice = saved && {
    agent: saved.agent_source === "panel" ? panelHarness[saved.agent] : "",
    model: saved.agent_source === "panel" ? saved.model : "",
    mode: saved.mode,
    position: saved.position,
  };
  const key = JSON.stringify(choice);
  const [draft, setDraft] = useState(choice);
  // biome-ignore lint/correctness/useExhaustiveDependencies: `key` stands for `choice`
  useEffect(() => setDraft(choice), [key, failures]);
  if (!saved || !draft) return loadError ? <Alert>{loadError}</Alert> : null;
  const change = (patch: Partial<typeof draft>) => {
    const next = { ...draft, ...patch };
    setDraft(next);
    save({
      agent: panelAgentOf(next.agent),
      // A chosen agent's model is saved with it; following the fix agent,
      // its model follows too.
      ...(next.agent ? { model: next.model } : {}),
      mode: next.mode,
      position: next.position,
    });
  };
  const following = `Now ${agentName(saved.agent)}${saved.model ? ` · ${modelName(saved.model)}` : ""}, the fix agent.`;
  return (
    <section aria-labelledby="settings-panel-heading" className="settings-section">
      <SectionHead
        id="settings-panel-heading"
        title="Session panel"
        detail={`The agent you open from any page with the panel's key (\`) or button. It works as your own agent does, sees the page you have open and asks you to save or confirm any change to baum.`}
        status={status}
      />
      {error ? <Alert>{error}</Alert> : null}
      <div className="local-panel settings-list">
        <SettingRow
          pick
          label="Agent"
          htmlFor="panel-agent"
          detail={
            agents[draft.agent || panelHarness[saved.agent]] ? (
              <AgentCaution
                agents={agents}
                backend={draft.agent || panelHarness[saved.agent]}
                work="the session panel"
              />
            ) : draft.agent ? null : (
              following
            )
          }
        >
          <AgentSelect
            id="panel-agent"
            value={draft.agent}
            options={fixHarnesses}
            same="Same as fixes"
            agents={agents}
            onChange={(agent) => change({ agent, model: "" })}
          />
        </SettingRow>
        {draft.agent ? (
          <SettingRow pick label="Model" htmlFor="panel-model">
            <ModelField
              key={draft.agent}
              id="panel-model"
              backend={draft.agent}
              value={draft.model}
              agentDefault
              onChange={(model) => change({ model })}
            />
          </SettingRow>
        ) : null}
        <SettingRow
          label="Access of a new session"
          detail={
            draft.mode === "auto"
              ? "Auto lets your agent's own reviewer approve each action or block the risky ones: Claude Code's auto mode, Codex's automatic review."
              : draft.mode === "full"
                ? "Full access runs your agent as you would with every prompt approved: it can push and use gh."
                : "Workspace lets it edit files in its folder; what it would have to ask for is refused."
          }
        >
          <SegmentedControl
            label="Access of a new session"
            value={draft.mode}
            items={panelModes}
            onChange={(mode) => change({ mode })}
          />
        </SettingRow>
        <SettingRow
          label="Opens from"
          detail="The edge of the window the session panel slides in from."
        >
          <SegmentedControl
            label="Opens from"
            value={draft.position}
            items={panelPositions}
            onChange={(position) => {
              // Saves only the position, so a model that follows the fix
              // agent's is not saved as the panel's own.
              setDraft({ ...draft, position });
              save({ position });
            }}
          />
        </SettingRow>
      </div>
      <p className="settings-footnote">
        Agent and access changes apply to the next session you start; a session keeps the agent and
        access it started with.
      </p>
    </section>
  );
}

/** Whether the baum CLI or every agent's hooks are missing, for the sidebar's
 *  Settings badge and the Sessions page. Only the desktop app can tell; it
 *  rechecks on returning to the window (at most every 5 minutes, as the native
 *  check runs the agent CLIs) and at once when Settings changes the setup. */
export const COMMAND_LINE_FOCUS_INTERVAL_MS = 5 * 60_000;

export function useCommandLineCheck() {
  const desktop = hasFolderPicker();
  const [missing, setMissing] = useState(false);
  const [noHooks, setNoHooks] = useState(false);
  const checked = useRef(0);
  const last = useRef("");
  const recheck = useCallback(async () => {
    if (!desktop) return;
    checked.current = Date.now();
    try {
      const view = await invoke<SetupView>("setup_state");
      const key = JSON.stringify(view);
      if (key === last.current) return;
      last.current = key;
      setMissing(commandMissing(view));
      setNoHooks(hooksMissing(view));
    } catch {
      // Keep the last answer until a check succeeds.
    }
  }, [desktop]);
  useEffect(() => {
    if (!desktop) return;
    void recheck();
    const focus = () => {
      if (Date.now() - checked.current >= COMMAND_LINE_FOCUS_INTERVAL_MS) void recheck();
    };
    window.addEventListener("focus", focus);
    return () => window.removeEventListener("focus", focus);
  }, [desktop, recheck]);
  return {
    missing,
    hooksMissing: noHooks,
    warning:
      [missing ? commandMissingWarning : null, noHooks ? hooksMissingWarning : null]
        .filter(Boolean)
        .join(" ") || null,
    recheck,
  };
}

/** The desktop app's view of the CLI and agent hooks, and the actions that
 *  change them. Outside the desktop app it stays empty. */
function useDesktopSetup(onChanged?: () => Promise<void>) {
  const desktop = hasFolderPicker();
  const [view, setView] = useState<SetupView | null>(null);
  const [busy, setBusy] = useState(false);
  // What the running action is, so only its own button changes its label.
  const [doing, setDoing] = useState("");
  const [error, setError] = useState("");
  const [output, setOutput] = useState("");
  const working = useRef(false);
  async function refresh() {
    setView(await invoke<SetupView>("setup_state"));
    void onChanged?.();
  }
  // biome-ignore lint/correctness/useExhaustiveDependencies: read once on mount
  useEffect(() => {
    if (desktop) void refresh().catch((cause) => setError(String(cause)));
  }, []);
  async function run(command?: string, args?: Record<string, unknown>) {
    if (working.current) return;
    working.current = true;
    setBusy(true);
    setDoing(command ? `${command}:${args?.agent ?? ""}` : "refresh");
    setError("");
    setOutput("");
    try {
      if (command) {
        const outcome = await invoke<Outcome>(command, args);
        if (outcome.ok) setOutput(outcome.lines.join("\n"));
        else setError(outcome.lines.join("\n"));
      }
      await refresh();
    } catch (cause) {
      setError(String(cause));
    } finally {
      working.current = false;
      setBusy(false);
    }
  }
  const display = (text: string) => displayPath(text, view?.home);
  const feedback = (
    <>
      {error ? <Alert>{display(error)}</Alert> : null}
      {output ? (
        <p role="status" className="whitespace-pre-wrap text-xs text-secondary">
          {display(output)}
        </p>
      ) : null}
    </>
  );
  return { desktop, view, busy, doing, run, display, feedback };
}
type DesktopSetup = ReturnType<typeof useDesktopSetup>;

function connectedState(label: string, connected: boolean, attention = false) {
  const tone = connected
    ? "text-status-positive"
    : attention
      ? "text-status-caution"
      : "text-tertiary";
  return (
    <span className={`inline-flex items-center gap-1.5 text-xs ${tone}`}>
      {connected ? <CheckIcon size={14} /> : attention ? <Dot tone="caution" /> : null}
      {label}
    </span>
  );
}

/** An agent's status badge: short, since the line below it explains a missing,
 *  too old or unreadable agent in full. */
function agentBadge(agent: Agent) {
  if (agentUnsupported(agent)) return "Needs a newer version";
  if (agent.error) return "Couldn't check";
  if (!agent.detected) return "Not found";
  return describeAgent(agent) || "Not connected";
}

/** The `baum desktop-setup` command for an agent baum found too old, with a
 *  button that copies it (setup's TerminalSetup). */
function TerminalSetupRow({ text, command }: { text: string; command: string }) {
  const { copied, copy } = useCopy();
  return (
    <div id="terminal-setup" className="border-t border-subtle px-5 py-4">
      <p className="text-xs text-secondary">{text}</p>
      <div className="terminal-command">
        <CommandText command={command} />
        <Button
          size="compact"
          variant="secondary"
          aria-label="Copy the command"
          onClick={() => void copy(command)}
        >
          {copied || "Copy"}
        </Button>
      </div>
    </div>
  );
}

/** Whether each coding agent's hooks are in, so baum can follow its work. */
/** The agents baum connects, shown while the first check runs. */
const checkingAgents = [
  { agent: "claude-code", name: "Claude Code" },
  { agent: "codex", name: "Codex" },
];

function AgentHooksPanel({ setup }: { setup: DesktopSetup }) {
  const { view, busy, doing, run, display } = setup;
  const terminal = view ? terminalSetup(view) : null;
  const missing = hooksMissing(view);
  // Checking shows beside each agent; the panel keeps its rows meanwhile.
  const checking = !view || (doing === "refresh" && busy);
  return (
    <>
      <section
        className="local-panel p-0!"
        aria-labelledby="hooks-heading"
        data-attention={missing ? "true" : undefined}
      >
        <PanelHeader
          id="hooks-heading"
          icon={<SessionsIcon size={20} />}
          title="Agent hooks"
          detail="Connect your coding agents so baum can follow their work."
          actions={
            <Button disabled={busy} size="tiny" variant="ghost" onClick={() => void run()}>
              {doing === "refresh" && busy ? "Checking…" : "Check again"}
            </Button>
          }
        />
        {view
          ? null
          : checkingAgents.map((agent) => (
              <div
                key={agent.agent}
                className="flex flex-wrap items-center justify-between gap-4 border-t border-subtle px-5 py-4"
              >
                <div className="flex min-w-0 flex-[1_1_16rem] items-center gap-3">
                  <BrandMark
                    brand={agent.agent === "codex" ? "openai" : "claude"}
                    size={24}
                    className="shrink-0"
                  />
                  <h3 className="text-base font-medium">{agent.name}</h3>
                  <div className="text-xs text-tertiary">
                    <LoadingStatus>Checking…</LoadingStatus>
                  </div>
                </div>
              </div>
            ))}
        {view?.hooks.agents.map((agent) => (
          <div
            key={agent.agent}
            className="flex flex-wrap items-center justify-between gap-4 border-t border-subtle px-5 py-4"
          >
            <div className="flex min-w-0 flex-[1_1_16rem] items-start gap-3">
              <BrandMark
                brand={agent.agent === "codex" ? "openai" : "claude"}
                size={24}
                className="mt-0.5 shrink-0"
              />
              <div className="min-w-0 space-y-1">
                <div className="flex flex-wrap items-center gap-3">
                  <h3 className="text-base font-medium">{agent.name}</h3>
                  {checking ? (
                    <div className="text-xs text-tertiary">
                      <LoadingStatus>Checking…</LoadingStatus>
                    </div>
                  ) : (
                    connectedState(
                      agentBadge(agent),
                      agentConnected(agent),
                      agentNeedsAction(agent) || agentUnsupported(agent),
                    )
                  )}
                  {agent.installed && agent.version ? (
                    <span className="text-xs text-tertiary">Plugin {agent.version}</span>
                  ) : null}
                </div>
                {(agent.error || !agent.installed || agentUnsupported(agent)) &&
                describeAgent(agent) ? (
                  <p className="text-xs text-secondary">{display(describeAgent(agent))}</p>
                ) : null}
                {agent.installed ? (
                  <p className="text-xs text-tertiary">
                    {withCode(agentHookNote(agent), ["/hooks"])}
                  </p>
                ) : null}
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {agent.detected &&
              !agent.error &&
              !agentUnsupported(agent) &&
              (!agent.installed || !agent.enabled) ? (
                <Button
                  disabled={busy}
                  size="compact"
                  variant={missing ? "primary" : "secondary"}
                  onClick={() => void run("install_hooks", { agent: agent.agent })}
                >
                  {doing === `install_hooks:${agent.agent}`
                    ? agent.installed
                      ? "Enabling…"
                      : "Connecting…"
                    : `${agent.installed ? "Enable" : "Connect"} ${agent.name}`}
                </Button>
              ) : null}
              {agentUpdatable(agent) ? (
                <Button
                  disabled={busy}
                  size="compact"
                  variant="secondary"
                  aria-label={`Update ${agent.name} hooks`}
                  onClick={() => void run("update_hooks", { agent: agent.agent })}
                >
                  {doing === `update_hooks:${agent.agent}` && busy ? "Updating…" : "Update"}
                </Button>
              ) : null}
              {agent.installed ? (
                <Button
                  disabled={busy}
                  size="compact"
                  variant="secondary"
                  aria-label={`Remove ${agent.name} hooks`}
                  onClick={() => void run("uninstall_hooks", { agent: agent.agent })}
                >
                  {doing === `uninstall_hooks:${agent.agent}` ? "Removing…" : "Remove"}
                </Button>
              ) : null}
            </div>
          </div>
        ))}
        {terminal ? <TerminalSetupRow {...terminal} /> : null}
      </section>
      {view?.hooks.error ? <Alert>{display(view.hooks.error)}</Alert> : null}
    </>
  );
}

/** The baum CLI the desktop app installs, with install, update and removal. */
function CommandLinePanel({ setup }: { setup: DesktopSetup }) {
  const { view, busy, doing, run, display } = setup;
  const command = view ? describeCommand(view.command) : null;
  const missing = commandMissing(view);
  return (
    <section
      className="local-panel p-0!"
      aria-labelledby="cli-heading"
      data-attention={missing ? "true" : undefined}
    >
      <PanelHeader
        id="cli-heading"
        icon={<TerminalIcon size={20} />}
        title="Command line"
        detail="Use baum from your terminal. Updates come with the desktop app."
      />
      <div className="flex flex-wrap items-center justify-between gap-4 border-t border-subtle px-5 py-4">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-3">
            <h3 className="text-base font-medium">baum CLI</h3>
            {command
              ? connectedState(command.ok ? "Installed" : "Not installed", !!command.ok, missing)
              : null}
          </div>
          {command ? (
            <p className="break-all text-xs text-secondary">
              {withCode(display(command.state), [command.path && display(command.path)])}
            </p>
          ) : (
            <p role="status" className="text-xs text-secondary">
              Checking installation…
            </p>
          )}
          {command?.note ? <p className="text-xs text-secondary">{display(command.note)}</p> : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {command?.action ? (
            <Button
              disabled={busy}
              size="compact"
              variant={missing ? "primary" : "secondary"}
              onClick={() =>
                void run("install_command", command.replace ? { replace: command.replace } : {})
              }
            >
              {doing === "install_command:"
                ? command.replace
                  ? "Replacing…"
                  : "Installing…"
                : command.replace
                  ? `Replace ${display(command.replace)}`
                  : `${command.action} baum CLI`}
            </Button>
          ) : null}
          {view?.command.record ? (
            <Button
              disabled={busy}
              size="compact"
              variant="secondary"
              onClick={() => void run("uninstall_command")}
            >
              {doing === "uninstall_command:" ? "Removing…" : "Remove CLI"}
            </Button>
          ) : null}
        </div>
      </div>
    </section>
  );
}

/** How the agent hooks stand, for the section list: none connected is a caution
 *  only where an agent was found to connect. */
function hooksHealth(view: SetupView | null): { tone: Tone; detail: string } | null {
  if (!view) return null;
  const agents = view.hooks.agents;
  const connected = agents.filter(agentConnected);
  const waiting = agents.filter((a) => a.error || (a.detected && !agentConnected(a)));
  if (view.hooks.error || waiting.length > 0)
    return {
      tone: "caution",
      detail: `${waiting.map((a) => a.name).join(" and ") || "An agent"} ${waiting.length === 1 ? "isn't" : "aren't"} connected, so baum can't follow ${waiting.length === 1 ? "its" : "their"} sessions.`,
    };
  if (connected.length === 0)
    return { tone: "neutral", detail: "No coding agent found to connect." };
  return {
    tone: "positive",
    detail: `baum follows ${connected.map((a) => a.name).join(" and ")} sessions on this computer.`,
  };
}

const PlainLink = (props: ViewerLinkProps) => <a {...props} />;

export function SettingsPage({
  automatic,
  defaults,
  github,
  section,
  setSection,
  changed,
  problems,
  diagnosticsOpen,
  setDiagnosticsOpen,
  onDiagnostics,
  authChanged,
  codexTrust,
  commandLine,
  updates,
  tileType = null,
  openTileType = () => {},
  repositories = [],
  repositoriesLoading = false,
  repositoriesError = "",
  decisionsRevision = 0,
  Link = PlainLink,
}: {
  automatic: Automatic | null;
  defaults: ReviewDefaults | null;
  github: GitHubConnection | null;
  section: SettingsSection;
  setSection: (section: SettingsSection) => void;
  /** The tile type open in Settings › Tile library (`type` in the
   *  address), and how to open another or go back to the list. */
  tileType?: string | null;
  openTileType?: (type: string | null) => void;
  changed: () => Promise<void>;
  problems: number;
  diagnosticsOpen: boolean;
  setDiagnosticsOpen: (open: boolean) => void;
  onDiagnostics: (report: DiagnosticReport | null) => void;
  authChanged: () => void;
  codexTrust?: ReturnType<typeof useCodexHookTrust>;
  /** The app shell's CLI check, rechecked when Settings changes the setup. */
  commandLine?: ReturnType<typeof useCommandLineCheck>;
  /** The desktop app's updater, from the app shell. */
  updates?: AppUpdates;
  /** The app's repositories, for Reviews' Review units: read with them, and
   *  whether the first read is under way or why it failed. */
  repositories?: Repository[];
  repositoriesLoading?: boolean;
  repositoriesError?: string;
  /** The app's count of decision capture changes, for Review units' notes. */
  decisionsRevision?: number;
  Link?: ComponentType<ViewerLinkProps>;
}) {
  const setup = useDesktopSetup(async () => {
    await Promise.all([codexTrust?.recheck(), commandLine?.recheck()]);
  });
  const cliMissing = setup.desktop && commandMissing(setup.view);
  const noHooks = setup.desktop && hooksMissing(setup.view);
  const update = pendingUpdate(updates?.view ?? null);
  const prompts = usePrompts();
  const tileTypes = useTileTypeCount(section === "tiles" ? tileType : undefined);
  // Only the desktop app can ask the agent CLIs whether they are installed
  // and signed in.
  const agents =
    setup.desktop && setup.view
      ? agentStates(setup.view.hooks.agents, !setup.view.hooks.error)
      : {};
  const gh = githubHealth(github);
  const hooks = setup.desktop ? hooksHealth(setup.view) : null;
  const fix = defaults ? fixSummary(defaults) : null;
  // The session panel's agent follows the fix agent, and through it the
  // review agent, unless chosen: it reads its setting again after either.
  const agentsChanged = () => changed().finally(panelSettingsChanged);
  const connectionTone: Tone =
    gh.tone === "critical"
      ? "critical"
      : hooks?.tone === "caution" || codexTrust?.warning || noHooks
        ? "caution"
        : gh.tone;
  // `count` repeats the sidebar's Settings badge where it comes from.
  const nav: { id: SettingsSection; sub: string; tone?: Tone; count?: number }[] = [
    {
      id: "general",
      sub: "Keyboard, lists and plan usage",
    },
    {
      id: "appearance",
      sub: "Theme and colours",
    },
    {
      id: "reviews",
      sub: defaults
        ? `${automatic?.enabled ? "Automatic" : "When you ask"} · ${harnessName(shownBackend(defaults.backend))}`
        : "Reading…",
    },
    {
      id: "fixes",
      sub: defaults?.fix_backend ? harnessName(defaults.fix_backend) : "Same as reviews",
      tone: fix && !fix.fixable ? "caution" : undefined,
    },
    {
      id: "panel",
      sub: "Agent, access and position",
    },
    {
      id: "connections",
      sub: noHooks
        ? "No coding agent connected"
        : setup.desktop
          ? "GitHub and agent hooks"
          : "GitHub",
      tone:
        connectionTone === "critical" || connectionTone === "caution" ? connectionTone : undefined,
    },
    {
      id: "computer",
      sub:
        problems > 0
          ? `${problems} ${problems === 1 ? "problem" : "problems"} found`
          : cliMissing
            ? "baum CLI not installed"
            : update
              ? "Update available"
              : setup.desktop
                ? "Diagnostics, CLI, environment"
                : "Diagnostics, environment",
      tone: problems > 0 ? "critical" : cliMissing ? "caution" : undefined,
      count: update ? 1 : undefined,
    },
    {
      id: "prompts",
      sub: prompts.entries
        ? `${prompts.entries.filter(isCustom).length} custom`
        : prompts.error
          ? "Unavailable"
          : "Reading…",
      tone: prompts.entries && promptsNeedAttention(prompts.entries) ? "caution" : undefined,
    },
    {
      id: "tiles",
      sub:
        tileTypes.count === null
          ? "Your saved tile types"
          : tileTypes.count === 0
            ? "No saved tile types"
            : `${tileTypes.count} saved ${tileTypes.count === 1 ? "type" : "types"}`,
    },
  ];
  const keys = useSettingsKeys(
    nav.map((item) => item.id),
    section,
    setSection,
  );
  // Set by the Codex warning's button; the panel scrolls into view once shown.
  const [showHooks, setShowHooks] = useState(false);
  useEffect(() => {
    if (!showHooks || section !== "connections") return;
    document.getElementById("hooks-heading")?.scrollIntoView?.({ block: "start" });
    setShowHooks(false);
  }, [showHooks, section]);
  // Set by the CLI banner's button, the same way.
  const [showCommandLine, setShowCommandLine] = useState(false);
  useEffect(() => {
    if (!showCommandLine || section !== "computer") return;
    document.getElementById("cli-heading")?.scrollIntoView?.({ block: "center" });
    setShowCommandLine(false);
  }, [showCommandLine, section]);
  const loading = <LoadingStatus block>Reading your review settings…</LoadingStatus>;
  return (
    <section className="settings-page">
      <PageBar
        title="Settings"
        detail="How baum reviews and fixes pull requests on this computer"
      />
      {diagnosticsOpen ? (
        <DiagnosticsDialog close={() => setDiagnosticsOpen(false)} onReport={onDiagnostics} />
      ) : null}
      <div className="local-page-body settings-layout">
        <nav ref={keys.nav} aria-label="Settings sections" className="settings-nav">
          {nav.map((item, index) => (
            <button
              key={item.id}
              type="button"
              className="settings-nav-item"
              data-section={item.id}
              aria-current={item.id === section ? "page" : undefined}
              aria-keyshortcuts={String(index + 1)}
              onClick={() => setSection(item.id)}
            >
              <span className="settings-nav-text">
                <span className="settings-nav-label">
                  {sectionTitles[item.id]}{" "}
                  {item.tone ? (
                    <span
                      role="img"
                      aria-label="Needs attention"
                      title="Needs attention"
                      className="ml-2 inline-flex"
                    >
                      <Dot tone={item.tone} />
                    </span>
                  ) : null}
                  {item.count ? (
                    <span
                      className="settings-nav-count"
                      aria-hidden="true"
                      title="Update available"
                    >
                      {item.count}
                    </span>
                  ) : null}
                </span>
                <span className="settings-nav-sub" title={item.sub}>
                  {item.sub}
                </span>
              </span>
            </button>
          ))}
        </nav>
        <div ref={keys.content} className="settings-content" onFocus={keys.onFocus}>
          <CodexHookWarning
            check={codexTrust}
            open={
              setup.desktop
                ? () => {
                    setSection("connections");
                    setShowHooks(true);
                  }
                : undefined
            }
          />
          {noHooks ? (
            <Notice
              action={
                <button
                  type="button"
                  onClick={() => {
                    setSection("connections");
                    setShowHooks(true);
                  }}
                >
                  Connect an agent
                </button>
              }
            >
              {hooksMissingWarning}
            </Notice>
          ) : null}
          {cliMissing ? (
            <Notice
              action={
                <button
                  type="button"
                  onClick={() => {
                    setSection("computer");
                    setShowCommandLine(true);
                  }}
                >
                  Install the CLI
                </button>
              }
            >
              {commandMissingWarning}
            </Notice>
          ) : null}
          {section === "general" ? (
            <GeneralSection />
          ) : section === "appearance" ? (
            <AppearanceSection />
          ) : section === "reviews" ? (
            automatic && defaults ? (
              <>
                <ReviewsSection
                  automatic={automatic}
                  defaults={defaults}
                  changed={agentsChanged}
                  available={
                    setup.desktop && setup.view && !setup.view.hooks.error
                      ? detectedHarnesses(setup.view.hooks.agents)
                      : undefined
                  }
                  agents={agents}
                />
                <LanguageSupportSection />
                <UnitReviewsSection defaults={defaults} changed={agentsChanged} agents={agents} />
                <DecisionsRevision.Provider value={decisionsRevision}>
                  <ReviewUnitsSection
                    repositories={repositories}
                    loading={repositoriesLoading}
                    error={repositoriesError}
                    automatic={automatic}
                    changed={changed}
                    Link={Link}
                  />
                </DecisionsRevision.Provider>
                {/* A new review harness changes what capture resolves to. */}
                <DecisionSettingsSection
                  key={defaults.backend}
                  defaults={defaults}
                  agents={agents}
                  automaticOn={automatic.enabled}
                />
              </>
            ) : (
              loading
            )
          ) : section === "fixes" ? (
            defaults ? (
              <FixesSection defaults={defaults} changed={agentsChanged} agents={agents} />
            ) : (
              loading
            )
          ) : section === "panel" ? (
            <SessionPanelSection agents={agents} />
          ) : section === "prompts" ? (
            <PromptsSection prompts={prompts} />
          ) : section === "tiles" ? (
            <TileLibrarySection
              type={tileType}
              open={openTileType}
              onChanged={tileTypes.reload}
              head={(status) => (
                <SectionHead
                  id="settings-tiles-heading"
                  title="Tile library"
                  detail="Your own tile types, made in the session panel and saved. A saved type is offered to later reviews where it applies; its code and instructions stay on this computer."
                  status={status}
                />
              )}
            />
          ) : section === "connections" ? (
            <section aria-labelledby="settings-connections-heading" className="settings-section">
              <SectionHead
                id="settings-connections-heading"
                title="Connections"
                detail={
                  setup.desktop
                    ? "Manage connected services and the coding agents baum follows."
                    : "Manage the services connected to baum."
                }
              />
              <GitHubConnectionSection onChanged={authChanged} />
              <IntegrationConnections />
              {setup.desktop ? <AgentHooksPanel setup={setup} /> : null}
              {setup.feedback}
            </section>
          ) : (
            <section aria-labelledby="settings-computer-heading" className="settings-section">
              <SectionHead
                id="settings-computer-heading"
                title="This computer"
                detail="What baum needs here, and how it runs."
              />
              {updates ? <UpdatesSection updates={updates} /> : null}
              <div className="local-panel settings-list">
                <SettingRow
                  label="Diagnostics"
                  detail={
                    problems > 0
                      ? `${problems} ${problems === 1 ? "problem" : "problems"} found. Check this computer to see how to fix them.`
                      : "No problems found on this computer."
                  }
                >
                  <Button
                    variant="secondary"
                    size="compact"
                    onClick={() => setDiagnosticsOpen(true)}
                  >
                    Check this computer
                  </Button>
                </SettingRow>
                <SettingRow
                  label="Background reviews"
                  detail={
                    <>
                      The daemon keeps reviewing after you close this window. Quit the desktop app
                      with “Quit and stop background reviews”, or run <code>baum daemon stop</code>,
                      to stop it.
                    </>
                  }
                />
                <JobConcurrencyRow />
                <TimeLimitRows />
              </div>
              {setup.desktop ? (
                <>
                  <CommandLinePanel setup={setup} />
                  <ZoomSection />
                  {setup.feedback}
                </>
              ) : null}
              <AgentEnvSection />
              <AgentApprovalsSection />
            </section>
          )}
        </div>
      </div>
    </section>
  );
}

/** The most jobs the daemon runs at once (repos.MaxJobConcurrency). */
const MAX_JOB_CONCURRENCY = 4;

/** How many reviews, fixes and feature builds run at once; questions to a
 *  review's agent run beside them. The daemon applies a change at once. */
function JobConcurrencyRow() {
  const [value, setValue] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    request<{ job_concurrency?: number }>("api/settings").then(
      (settings) => setValue(settings.job_concurrency ?? MAX_JOB_CONCURRENCY),
      (e) => setError(errorText(e)),
    );
  }, []);
  async function choose(next: number) {
    if (saving) return;
    const before = value;
    setValue(next);
    setSaving(true);
    setError("");
    try {
      const answer = await request<{ job_concurrency: number }>(
        "api/settings/job-concurrency",
        { job_concurrency: next },
        "PUT",
      );
      setValue(answer.job_concurrency);
    } catch (e) {
      setValue(before);
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  }
  return (
    <SettingRow
      label="Jobs at once"
      htmlFor="job-concurrency"
      detail={
        error ? (
          <Alert>{error}</Alert>
        ) : (
          "How many reviews, fixes and feature builds run in parallel. Lower it if they slow this computer down; running jobs are not stopped."
        )
      }
    >
      <select
        id="job-concurrency"
        className={cn(SELECT_FIELD, "settings-select")}
        disabled={value === null || saving}
        value={value ?? MAX_JOB_CONCURRENCY}
        onChange={(e) => void choose(Number(e.target.value))}
      >
        {Array.from({ length: MAX_JOB_CONCURRENCY }, (_, i) => i + 1).map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
      </select>
    </SettingRow>
  );
}

type TimeLimits = {
  review_time_limit_minutes: number;
  run_time_limit_minutes: number;
  /** 0 is no limit. */
  session_time_limit_minutes: number;
};

/** The daemon's defaults (config.DefaultReviewTimeout, DefaultRunTimeout;
 *  the session panel has no limit unless one is set). */
const DEFAULT_TIME_LIMITS: TimeLimits = {
  review_time_limit_minutes: 10,
  run_time_limit_minutes: 30,
  session_time_limit_minutes: 0,
};

/** The minutes offered, up to repos.MaxTimeLimit. */
const TIME_LIMIT_CHOICES = [5, 10, 15, 20, 30, 45, 60, 90, 120, 180, 240];

/** How long a review, a fix or other agent run, and a turn of the session
 *  panel may take before it stops. Runs have no call or token limit; a
 *  change applies to runs started after it. */
function TimeLimitRows() {
  const [value, setValue] = useState<TimeLimits | null>(null);
  const [saving, setSaving] = useState(false);
  // The row whose change failed shows why; a failed load shows on the first.
  const [error, setError] = useState<{ key: keyof TimeLimits; text: string } | null>(null);
  useEffect(() => {
    request<Partial<TimeLimits>>("api/settings").then(
      (settings) =>
        setValue({
          review_time_limit_minutes:
            settings.review_time_limit_minutes ?? DEFAULT_TIME_LIMITS.review_time_limit_minutes,
          run_time_limit_minutes:
            settings.run_time_limit_minutes ?? DEFAULT_TIME_LIMITS.run_time_limit_minutes,
          session_time_limit_minutes:
            settings.session_time_limit_minutes ?? DEFAULT_TIME_LIMITS.session_time_limit_minutes,
        }),
      (e) => setError({ key: "review_time_limit_minutes", text: errorText(e) }),
    );
  }, []);
  async function choose(key: keyof TimeLimits, minutes: number) {
    if (!value || saving) return;
    const before = value;
    setValue({ ...value, [key]: minutes });
    setSaving(true);
    setError(null);
    try {
      setValue(
        await request<TimeLimits>("api/settings/time-limits", { ...value, [key]: minutes }, "PUT"),
      );
    } catch (e) {
      setValue(before);
      setError({ key, text: errorText(e) });
    } finally {
      setSaving(false);
    }
  }
  const row = (
    key: keyof TimeLimits,
    id: string,
    label: string,
    detail: string,
    noLimit = false,
  ) => {
    const current = value?.[key] ?? DEFAULT_TIME_LIMITS[key];
    const offered = noLimit ? [0, ...TIME_LIMIT_CHOICES] : TIME_LIMIT_CHOICES;
    const choices = offered.includes(current)
      ? offered
      : [...offered, current].sort((a, b) => a - b);
    return (
      <SettingRow
        label={label}
        htmlFor={id}
        detail={error?.key === key ? <Alert>{error.text}</Alert> : detail}
      >
        <select
          id={id}
          className={cn(SELECT_FIELD, "settings-select")}
          disabled={value === null || saving}
          value={current}
          onChange={(e) => void choose(key, Number(e.target.value))}
        >
          {choices.map((minutes) => (
            <option key={minutes} value={minutes}>
              {minutes === 0 ? "No limit" : `${minutes} min`}
            </option>
          ))}
        </select>
      </SettingRow>
    );
  };
  return (
    <>
      {row(
        "review_time_limit_minutes",
        "review-time-limit",
        "Review time limit",
        "How long a pull request review may run before it stops. A review group gets more time for each extra pull request. Reviews have no call or token limit.",
      )}
      {row(
        "run_time_limit_minutes",
        "run-time-limit",
        "Fix time limit",
        "How long a fix or a question to a review's agent may run before it stops. Feature builds save progress between separately bounded steps.",
      )}
      {row(
        "session_time_limit_minutes",
        "session-time-limit",
        "Session time limit",
        "How long one answer in the session panel may run before it stops. With no limit, it runs until it finishes or you stop it.",
        true,
      )}
    </>
  );
}

type ZoomState = { level: number; levels: number[] };

/** The desktop window's zoom, which the app saves; the shortcuts change it too. */
function ZoomSection() {
  const [zoom, setZoom] = useState<ZoomState | null>(null);
  const [hidden, setHidden] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    // A daemon newer or older than the app may serve this page without the
    // app offering zoom; the card then stays hidden.
    void invoke<ZoomState>("zoom_state").then(setZoom, () => setHidden(true));
    // The shortcuts announce each new level.
    const changed = (event: Event) => {
      const level = (event as CustomEvent<number>).detail;
      setZoom((current) => (current ? { ...current, level } : current));
    };
    window.addEventListener("baum:zoom", changed);
    return () => window.removeEventListener("baum:zoom", changed);
  }, []);
  async function choose(level: number) {
    setError("");
    try {
      const applied = await invoke<number>("set_zoom", { level });
      setZoom((current) => (current ? { ...current, level: applied } : current));
    } catch (cause) {
      setError(String(cause));
    }
  }
  if (hidden) return null;
  const mod = navigator.platform.startsWith("Mac") ? "⌘" : "Ctrl";
  return (
    <section className="local-panel p-0!" aria-labelledby="zoom-heading">
      <PanelHeader
        id="zoom-heading"
        icon={<SearchIcon size={20} />}
        title="Zoom"
        detail="Make everything in this window larger or smaller."
      />
      <div className="flex flex-wrap items-center justify-between gap-4 border-t border-subtle px-5 py-4">
        <p className="min-w-0 flex-1 text-xs text-secondary">
          {mod} + and {mod} − also change it, and {mod} 0 resets it to 100%.
        </p>
        <select
          className={SELECT_FIELD}
          aria-label="Zoom"
          disabled={!zoom}
          value={zoom?.level ?? 1}
          onChange={(e) => void choose(Number(e.target.value))}
        >
          {(zoom?.levels ?? [1]).map((level) => (
            <option key={level} value={level}>
              {Math.round(level * 100)}%
            </option>
          ))}
        </select>
      </div>
      {error ? (
        <div className="px-5 pb-4">
          <Alert>{error}</Alert>
        </div>
      ) : null}
    </section>
  );
}

/** What extraction and the groupings that read it say while automatic
 *  reviews are off globally (Never), which pauses them (the tray's pause
 *  turns it off too). */
const PAUSED_EXTRACTION =
  "Paused while Review pull requests automatically is Never: pick another choice above to extract again.";

/** Data extraction, decision capture and the feature log: the switch, the
 *  agent and the model, saved as they change like the review settings. */
function DecisionSettingsSection({
  defaults,
  agents = {},
  automaticOn = true,
}: {
  defaults: ReviewDefaults;
  /** Agents the desktop app found not installed or signed out. */
  agents?: AgentStates;
  /** Whether automatic reviews are on: off, the global switch pauses
   *  extraction too. */
  automaticOn?: boolean;
}) {
  const [saved, setSaved] = useState<DecisionSettings | null>(null);
  const [loadError, setLoadError] = useState("");
  const load = () =>
    request<{ decisions?: DecisionSettings }>("api/settings/decisions").then((settings) => {
      if (settings.decisions) setSaved(settings.decisions);
    });
  // biome-ignore lint/correctness/useExhaustiveDependencies: read once; saves read again
  useEffect(() => {
    load().catch((e: unknown) => setLoadError(errorText(e)));
  }, []);
  const { save, error, status, failures } = useAutoSave(load, "api/settings/decisions");
  // The agent is "" while it follows the reviews', the model "" while it is
  // the agent's default.
  const choice = saved && {
    enabled: saved.enabled,
    scope: saved.scope ?? true,
    backend: saved.backend,
    model: saved.model,
    effort: saved.effort ?? "",
    claude_config_dir: saved.claude_config_dir ?? "",
    codex_home: saved.codex_home ?? "",
  };
  const key = JSON.stringify(choice);
  const [draft, setDraft] = useState(choice);
  // biome-ignore lint/correctness/useExhaustiveDependencies: `key` stands for `choice`
  useEffect(() => setDraft(choice), [key, failures]);
  if (!saved || !draft) return loadError ? <Alert>{loadError}</Alert> : null;
  const review = shownBackend(defaults.backend);
  // The daemon resolves the harness extraction uses, auto included.
  const resolve = (chosen: string) =>
    chosen || (!saved.backend && saved.effective_backend) || review;
  const backend = resolve(draft.backend);
  const fallback = decisionModelDefaults[backend] ?? "";
  const change = (patch: Partial<typeof draft>) => {
    const next = { ...draft, ...patch };
    setDraft(next);
    // The default is saved as none, so it follows the agent.
    const model = next.model === decisionModelDefaults[resolve(next.backend)] ? "" : next.model;
    save({
      enabled: next.enabled,
      scope: next.scope,
      backend: next.backend,
      model,
      effort: next.effort,
      // Sent only when they change; following reviews again clears them anyway.
      ...(next.backend && next.claude_config_dir !== (saved.claude_config_dir ?? "")
        ? { claude_config_dir: next.claude_config_dir }
        : {}),
      ...(next.backend && next.codex_home !== (saved.codex_home ?? "")
        ? { codex_home: next.codex_home }
        : {}),
    });
  };
  // A saved model the daemon reports extraction ignores is shown as such.
  const ignored =
    saved.model_ignored && saved.model && draft.backend === saved.backend ? saved.model : "";
  const off = !draft.enabled;
  return (
    <section aria-labelledby="decisions-heading" className="settings-section">
      <SectionHead
        id="decisions-heading"
        title="Data extraction"
        detail="The agent that records the decisions of your agent sessions and keeps the feature log, in the background. A small model keeps this cheap."
        status={status}
      />
      {error ? <Alert>{error}</Alert> : null}
      <div className="local-panel settings-list">
        <SettingRow
          label="Extract decisions and features"
          htmlFor="decisions-enabled"
          detail={
            <>
              Shows the decisions beside each pull request and the features in Timeline.
              {automaticOn ? null : <span className="settings-caution"> {PAUSED_EXTRACTION}</span>}
            </>
          }
        >
          <input
            id="decisions-enabled"
            type="checkbox"
            role="switch"
            className="local-switch"
            checked={draft.enabled}
            onChange={(event) => change({ enabled: event.target.checked })}
          />
        </SettingRow>
        <SettingRow
          label="Extract session goals"
          htmlFor="decisions-scope"
          detail={
            <>
              Reads what each agent session set out to do, in every repository, to group its pull
              requests into review units. Turned off, session units come only from the goals already
              read, and new sessions get none. A repository's Agent sessions grouping only hides its
              session units.
              {automaticOn ? null : <span className="settings-caution"> {PAUSED_EXTRACTION}</span>}
            </>
          }
        >
          <input
            id="decisions-scope"
            type="checkbox"
            role="switch"
            className="local-switch"
            checked={draft.scope}
            disabled={off}
            onChange={(event) => change({ scope: event.target.checked })}
          />
        </SettingRow>
        <SettingRow
          pick
          label="Agent"
          htmlFor="decisions-agent"
          detail={
            !fallback ? (
              <span className="settings-caution">
                Reviews use {harnessName(backend)}, which can't extract decisions and features.
                Choose another agent.
              </span>
            ) : !saved.effective_backend && !draft.backend ? (
              saved.backend_undetermined ? (
                "The agent extraction uses could not be determined: its check did not answer in time."
              ) : (
                <span className="settings-caution">
                  No agent that can extract decisions and features is available on this computer, so
                  extraction does not run.
                </span>
              )
            ) : agents[backend] && !off ? (
              <AgentCaution agents={agents} backend={backend} work="extraction" />
            ) : null
          }
        >
          <AgentSelect
            id="decisions-agent"
            value={draft.backend}
            options={extractionHarnesses}
            same={`Same as reviews (${harnessName(resolve(""))})`}
            agents={agents}
            disabled={off}
            // A new harness lists other models, so the model starts over.
            onChange={(next) =>
              change({
                backend: next,
                model: "",
                claude_config_dir: next === "claude" ? draft.claude_config_dir : "",
                codex_home: next === "codex" ? draft.codex_home : "",
              })
            }
          />
        </SettingRow>
        {fallback ? (
          <SettingRow
            pick
            label="Model"
            htmlFor="decisions-model"
            detail={
              ignored && draft.model === ignored ? (
                <span className="settings-caution">
                  {harnessName(backend)} doesn't use {ignored}, so extraction uses {fallback}.
                  Choose a model to replace it.
                </span>
              ) : null
            }
          >
            <div className="settings-pick">
              <ModelField
                key={backend}
                id="decisions-model"
                backend={backend}
                value={draft.model || fallback}
                disabled={off}
                onChange={(model) => change({ model })}
              />
              <EffortSelect
                id="decisions-effort"
                label="Extraction reasoning effort"
                backend={backend}
                model={draft.model || fallback}
                value={draft.effort}
                disabled={off}
                onChange={(effort) => change({ effort })}
              />
            </div>
          </SettingRow>
        ) : null}
        {/* Only with an agent of its own: otherwise it follows the reviews'. */}
        {draft.backend && !off ? (
          <AccountAdvanced
            id={draft.backend === "codex" ? "decisions-codex-home" : "decisions-claude-config-dir"}
            backend={draft.backend}
            value={draft[accountField(draft.backend)]}
            defaults={defaults}
            onChange={(dir) => change({ [accountField(draft.backend)]: dir })}
          />
        ) : null}
      </div>
      <div className="settings-footnote">
        <DecisionsDisclosure />
      </div>
    </section>
  );
}

/** A variable being edited. `hidden` says its saved value, under `saved`,
 *  is a secret the daemon never shows: left empty, the save keeps it. */
type EnvRow = { id: number; name: string; value: string; hidden?: string; saved?: string };
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;
const ENV_MAX = 32;

const envRows = (env: Record<string, string>, masked: Record<string, string>): EnvRow[] =>
  Object.entries(env).map(([name, value], id) =>
    masked[name] ? { id, name, value: "", hidden: masked[name], saved: name } : { id, name, value },
  );

/** Whether a row keeps its hidden saved value: left empty, also when
 *  renamed, as the value follows the row. */
const keepsHidden = (row: EnvRow) => Boolean(row.hidden) && !row.value;

/** Why a list of variables cannot be saved, per row; empty when it can. */
function envProblems(rows: EnvRow[]): Record<number, string> {
  const problems: Record<number, string> = {};
  const seen = new Set<string>();
  for (const row of rows) {
    if (!ENV_NAME.test(row.name))
      problems[row.id] = row.name
        ? "Use letters, digits and underscores, not starting with a digit."
        : "Enter a name.";
    else if (seen.has(row.name)) problems[row.id] = "Another row has this name.";
    seen.add(row.name);
  }
  return problems;
}

/** Whether Codex approvals are answered from the Sessions page. Hidden
 *  while the daemon does not serve the setting (an older one). */
function AgentApprovalsSection() {
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    request<unknown>("api/agent-requests").then(
      (body) => setEnabled(parseAgentRequests(body).settings?.codex_approvals ?? null),
      () => setEnabled(null),
    );
  }, []);
  if (enabled === null) return null;
  const change = async (next: boolean) => {
    setEnabled(next);
    setPending(true);
    setError("");
    try {
      await saveAgentSettings({ codex_approvals: next });
    } catch (e) {
      setEnabled(!next);
      setError(errorText(e));
    } finally {
      setPending(false);
    }
  };
  return (
    <section aria-labelledby="agent-approvals-heading" className="local-panel settings-card p-0!">
      <PanelHeader
        id="agent-approvals-heading"
        icon={<SessionsIcon size={20} />}
        title="Answering agents"
        detail="Approve commands and answer questions from the Sessions page."
      />
      <div className="review-section px-5 pb-4">
        <label className="switch-row">
          <span>
            Answer Codex approvals from the app
            <small>
              While on, Codex hides its own approval prompt for up to 25 seconds while it waits for
              an answer here.
            </small>
          </span>
          <input
            type="checkbox"
            role="switch"
            checked={enabled}
            disabled={pending}
            onChange={(event) => void change(event.target.checked)}
          />
        </label>
        {error ? <Alert className="mt-3">{error}</Alert> : null}
      </div>
    </section>
  );
}

/** Variables set for every agent baum runs and for the git commands that
 *  commit and push a fix, kept by the daemon on this computer. */
function AgentEnvSection() {
  const [saved, setSaved] = useState<EnvRow[] | null>(null);
  const [source, setSource] = useState("");
  const [rows, setRows] = useState<EnvRow[]>([]);
  const [next, setNext] = useState(0);
  const [pending, setPending] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState("");
  const [loadError, setLoadError] = useState("");
  const load = (env: Record<string, string>, masked: Record<string, string>) => {
    const loaded = envRows(env, masked);
    setSaved(loaded);
    setRows(loaded);
    setNext(loaded.length);
  };
  useEffect(() => {
    request<{
      agent_env?: Record<string, string>;
      agent_env_masked?: Record<string, string>;
      agent_env_source?: string;
    }>("api/settings").then(
      (settings) => {
        load(settings.agent_env ?? {}, settings.agent_env_masked ?? {});
        setSource(settings.agent_env_source ?? "");
      },
      (e) => setLoadError(errorText(e)),
    );
  }, []);
  const problems = envProblems(rows);
  // A hidden value is never sent back: the daemon keeps it by name.
  const current = Object.fromEntries(
    rows.filter((row) => !keepsHidden(row)).map((row) => [row.name, row.value]),
  );
  const kept = rows.filter(keepsHidden);
  const keep = kept.filter((row) => row.name === row.saved).map((row) => row.name);
  const renamed = Object.fromEntries(
    kept.filter((row) => row.name !== row.saved).map((row) => [row.name, row.saved!]),
  );
  const dirty =
    saved !== null &&
    (rows.length !== saved.length ||
      rows.some((row, i) => row.name !== saved[i]!.name || row.value !== saved[i]!.value));
  const tooMany = rows.length > ENV_MAX;
  const edit = (id: number, change: Partial<EnvRow>) => {
    setDone(false);
    setRows((list) => list.map((row) => (row.id === id ? { ...row, ...change } : row)));
  };
  const save = async () => {
    setPending(true);
    setError("");
    setDone(false);
    try {
      const answer = await request<{
        agent_env?: Record<string, string>;
        agent_env_masked?: Record<string, string>;
      }>("api/settings/agent-env", { agent_env: current, keep, renamed }, "PUT");
      load(answer.agent_env ?? current, answer.agent_env_masked ?? {});
      setSource(rows.length ? "app" : Object.keys(answer.agent_env ?? {}).length ? "file" : "");
      setDone(true);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setPending(false);
    }
  };
  return (
    <section aria-labelledby="agent-env-heading" className="local-panel p-0!">
      <PanelHeader
        id="agent-env-heading"
        icon={<TerminalIcon size={20} />}
        title="Environment for agents"
        detail="Extra environment variables for the agents baum runs, and for the commit and push after a fix. Values can reference other environment variables. Stored on this computer; values that look secret, such as API keys, stay hidden once saved."
      />
      {loadError ? <Alert className="mx-5 mb-4">{loadError}</Alert> : null}
      {source === "file" ? (
        <p className="px-5 pb-3 text-xs text-tertiary">
          These come from the <code>[agent_env]</code> section of the config file. Saving here
          replaces them.
        </p>
      ) : null}
      {saved === null ? (
        loadError ? null : (
          <LoadingStatus block>Reading the environment…</LoadingStatus>
        )
      ) : (
        <div className="settings-env">
          {rows.length === 0 ? <p className="text-xs text-tertiary">No variables set.</p> : null}
          {rows.map((row) => (
            <div key={row.id} className="settings-env-row">
              <input
                aria-label="Variable name"
                placeholder="NAME"
                value={row.name}
                disabled={pending}
                aria-invalid={problems[row.id] ? true : undefined}
                spellCheck={false}
                onChange={(event) => edit(row.id, { name: event.target.value })}
              />
              <input
                aria-label={`Value of ${row.name || "the variable"}`}
                placeholder={
                  row.hidden
                    ? row.hidden === "set"
                      ? "Set, hidden. Type to replace"
                      : `Set, hidden, ${row.hidden}. Type to replace`
                    : "value"
                }
                value={row.value}
                disabled={pending}
                spellCheck={false}
                onChange={(event) => edit(row.id, { value: event.target.value })}
              />
              <Button
                variant="secondary"
                size="compact"
                aria-label={`Remove ${row.name || "variable"}`}
                disabled={pending}
                onClick={() => {
                  setDone(false);
                  setRows((list) => list.filter((r) => r.id !== row.id));
                }}
              >
                <CloseIcon size={14} />
              </Button>
              {problems[row.id] && row.name !== "" ? (
                <p className="settings-env-problem">{problems[row.id]}</p>
              ) : null}
            </div>
          ))}
          {error ? <Alert>{error}</Alert> : null}
          {tooMany ? <Alert>At most {ENV_MAX} variables.</Alert> : null}
        </div>
      )}
      <footer className="flex flex-wrap items-center justify-between gap-3 border-t border-subtle px-5 py-3">
        <Button
          variant="secondary"
          size="compact"
          className="inline-flex items-center gap-2"
          disabled={saved === null || pending || rows.length >= ENV_MAX}
          onClick={() => {
            setDone(false);
            setRows((list) => [...list, { id: next, name: "", value: "" }]);
            setNext(next + 1);
          }}
        >
          <PlusIcon size={14} />
          Add variable
        </Button>
        <div className="flex flex-wrap items-center gap-2">
          <p role="status" className="text-xs text-tertiary">
            {done
              ? "Saved. Applies to the next agent run."
              : dirty && Object.keys(problems).length > 0
                ? "Name every variable, or remove the empty row, to save."
                : dirty
                  ? "You have unsaved changes."
                  : ""}
          </p>
          <Button
            size="compact"
            disabled={!dirty || pending || tooMany || Object.keys(problems).length > 0}
            onClick={() => void save()}
          >
            {pending ? "Saving…" : "Save environment"}
          </Button>
        </div>
      </footer>
    </section>
  );
}

/** What baum needs on this computer, in a dialog over the settings. */
function DiagnosticsDialog({
  close,
  onReport,
}: {
  close: () => void;
  onReport: (report: DiagnosticReport | null) => void;
}) {
  const [problem, setProblem] = useState<{ parts: IssueParts | null } | null>(null);
  const reportOpener = useRef<HTMLButtonElement>(null);
  const dialog = useModal(problem === null);
  const title = useRef<HTMLHeadingElement>(null);
  // Open on the title rather than on the close control, the first button.
  useEffect(() => title.current?.focus({ preventScroll: true }), []);
  // The report replaces Diagnostics in the top layer while it is open.
  // Return to its trigger when the Diagnostics dialog opens again.
  useLayoutEffect(() => {
    if (problem !== null) return;
    reportOpener.current?.focus({ preventScroll: true });
    reportOpener.current = null;
  }, [problem]);
  return (
    <>
      <dialog
        ref={dialog}
        onCancel={close}
        aria-labelledby="diagnostics-dialog-title"
        className={dialogClassName({ size: "wide" })}
      >
        <DialogHeader aside={<CloseButton onClick={close} />}>
          <DialogTitle
            ref={title}
            id="diagnostics-dialog-title"
            tabIndex={-1}
            className="outline-none"
          >
            Check this computer
          </DialogTitle>
          <DialogDetail>
            What baum needs here, what it found, and how to fix each problem.
          </DialogDetail>
        </DialogHeader>
        <DiagnosticsSection
          onReport={onReport}
          onProblem={(parts, opener) => {
            reportOpener.current = opener;
            setProblem({ parts });
          }}
        />
      </dialog>
      {problem ? (
        <ReportProblemDialog parts={problem.parts} close={() => setProblem(null)} />
      ) : null}
    </>
  );
}

export function RepositoriesPage({
  repositories,
  loading = false,
  automatic,
  github,
  entries = [],
  jobs = [],
  changed,
  Link,
}: {
  repositories: Repository[];
  /** Whether the first read of the repositories is still running. */
  loading?: boolean;
  automatic: Automatic | null;
  github?: GitHubConnection | null;
  /** The pull requests the app knows, for each repository's open count and
   *  latest review. */
  entries?: Entry[];
  /** The jobs, for the reviews running in each repository. */
  jobs?: Job[];
  /** Reads everything again; a refresh pressed again restarts the read. */
  changed: (how?: { restart?: boolean }) => Promise<void>;
  Link: ComponentType<ViewerLinkProps>;
}) {
  const [adding, setAdding] = useState(false);
  // The keyboard moves through the repositories as through any list, onto
  // each one's Settings; `a` opens or closes the picker and `/` searches it.
  // One section per owner, in the order the owners first appear.
  const owners = new Map<string, Repository[]>();
  for (const repository of repositories) {
    const owner = repository.repository.split("/")[0] ?? "";
    owners.set(owner, [...(owners.get(owner) ?? []), repository]);
  }
  const rows = useRowFocus<HTMLDivElement>(
    "settings-repositories",
    [...owners.values()].flat().map((r) => r.repository),
  );
  const page = useRef<HTMLElement>(null);
  const menu = useContextMenu();
  useShortcuts((event) => {
    if (listKeys(event, rows)) return;
    if (event.key === "a") {
      event.preventDefault();
      setAdding(!adding);
    } else if (event.key === "/") {
      event.preventDefault();
      if (adding)
        page.current?.querySelector<HTMLInputElement>(".repository-search input")?.focus();
      else setAdding(true);
    }
  });
  return (
    <section ref={page}>
      <PageBar
        title="Repositories"
        detail="GitHub repositories baum follows on this computer"
        actions={
          <>
            <Button size="compact" onClick={() => setAdding(!adding)}>
              {adding ? "Done" : "Add repositories"}
              <kbd aria-hidden="true" className="key-hint">
                a
              </kbd>
            </Button>
            <RefreshButton refresh={(run) => changed({ restart: run.restart })} />
          </>
        }
      />
      <div className="local-page-body local-list-page">
        {github?.organization_access ? (
          <div className="local-list-note">
            <OrganizationAccessNotice
              access={github.organization_access}
              recheck={async () => {
                await request("api/github-auth/retry", {});
                await changed();
              }}
            />
          </div>
        ) : null}
        {adding ? (
          <div className="local-list-note local-repo-adding">
            <RepositoryPicker changed={changed} autoFocus showOrganizations={false} />
          </div>
        ) : null}
        {repositories.length === 0 && loading ? (
          <LoadingStatus block>Loading repositories…</LoadingStatus>
        ) : repositories.length === 0 ? (
          <Empty variant="page" title="No repositories yet" className="px-6">
            Pick GitHub repositories to see their pull requests. baum finds their local clones for
            you.
          </Empty>
        ) : null}
        {menu.menu}
        {repositories.length > 0 ? (
          <div ref={rows.list}>
            {[...owners].map(([owner, owned]) => (
              <ListSection
                key={owner}
                title={owner}
                count={owned.length}
                icon={
                  <Avatar src={githubAvatarURL(owner, 32)} name={owner} size={16} shape="square" />
                }
              >
                {owned.map((repository) => (
                  <RepositoryRow
                    key={repository.repository}
                    menu={menu}
                    focused={rows.focused === repository.repository}
                    repository={repository}
                    activity={repositoryActivity(repository.repository, entries, jobs)}
                    automatic={automatic}
                    changed={changed}
                    Link={Link}
                  />
                ))}
              </ListSection>
            ))}
          </div>
        ) : null}
      </div>
    </section>
  );
}

/** How a repository's automatic reviews are set: by the global switch, or
 *  on or off for it alone. */
type AutomaticMode = "default" | "on" | "off";
const automaticMode = (clone: Clone): AutomaticMode =>
  clone.settings.automatic === null || clone.settings.automatic === undefined
    ? "default"
    : clone.settings.automatic
      ? "on"
      : "off";

/** A repository's review settings as its controls hold them, saved as they
 *  change: its page's Reviews section and Settings › Reviews' Review units
 *  both edit them through this. */
function useRepositoryReviewDraft(clone: Clone, changed: () => Promise<void>) {
  const saver = useAutoSave(changed, `api/repositories/${clone.repository}/settings`);
  const stored = () => ({
    mode: automaticMode(clone),
    decisions: clone.settings.decisions !== false,
    scopers: storedScopers(clone),
    windowDays: clone.settings.unit_window_days ?? 14,
  });
  const [draft, setDraft] = useState(stored);
  // What the controls hold now.
  const latest = useRef(draft);
  // A failed save puts the controls back to what is stored.
  // biome-ignore lint/correctness/useExhaustiveDependencies: only after a failure
  useEffect(() => {
    if (saver.failures) {
      latest.current = stored();
      setDraft(latest.current);
    }
  }, [saver.failures]);
  // Settings changed elsewhere (the other page, the assistant's saved
  // proposal, another window) show here, unless this page is saving.
  const storedKey = JSON.stringify(clone.settings);
  // biome-ignore lint/correctness/useExhaustiveDependencies: only when the stored settings change
  useEffect(() => {
    if (saver.pending()) return;
    latest.current = stored();
    setDraft(latest.current);
  }, [storedKey]);
  const change = (patch: Partial<ReturnType<typeof stored>>) => {
    const next = { ...latest.current, ...patch };
    latest.current = next;
    setDraft(next);
    // The daemon keeps the stored tile settings (the library types pinned
    // to the repository) when a save leaves them out.
    saver.save({
      automatic: next.mode === "default" ? null : next.mode === "on",
      decisions: next.decisions ? null : false,
      // Left out, the daemon keeps the stored scopers; sent on every change
      // of them, as the stored ones lag behind a save in flight.
      ...("scopers" in patch || next.scopers.join() !== storedScopers(clone).join()
        ? { unit_scopers: next.scopers }
        : {}),
      ...(next.windowDays === (clone.settings.unit_window_days ?? 14)
        ? {}
        : { unit_window_days: next.windowDays }),
    });
  };
  return { saver, draft, latest, change, storedKey };
}
type RepositoryReviewDraft = ReturnType<typeof useRepositoryReviewDraft>;

/** A repository's Reviews section, saved as it changes, as Settings' are. */
function RepositoryReviews({
  clone,
  automatic,
  status,
  changed,
}: {
  clone: Clone;
  automatic: Automatic | null;
  status?: AutomaticStatus;
  changed: () => Promise<void>;
}) {
  const editor = useRepositoryReviewDraft(clone, changed);
  const { saver, draft, change } = editor;
  const goalsOff = useSessionGoalsOff();
  const notice = status ? automaticNotice(status) : null;
  // The global switch off pauses decision capture and session goals, which
  // the session and feature groupings read.
  const paused = automatic !== null && !automatic.enabled;
  return (
    <section aria-labelledby="repository-reviews-heading" className="settings-section">
      <SectionHead
        id="repository-reviews-heading"
        title="Reviews"
        detail="How baum reviews this repository's pull requests and reads its agent sessions."
        status={saver.status}
      />
      {saver.error ? <Alert>{saver.error}</Alert> : null}
      {notice ? <Notice>{notice}</Notice> : null}
      <div className="local-panel settings-list">
        {automatic ? (
          <SettingRow
            label="Automatic reviews"
            htmlFor="repository-automatic"
            detail={
              status ? (
                <span role="status">
                  {status.enabled
                    ? "On for this repository."
                    : clone.settings.automatic === false
                      ? "Off for this repository."
                      : `Paused by the global switch${
                          clone.settings.automatic ? ", although this repository is set to On" : ""
                        }. Turn them on in Settings to resume them.`}
                  {status.pending ? ` ${status.pending} waiting to start.` : ""}
                </span>
              ) : (
                "New pushes and review requests in this repository."
              )
            }
          >
            <select
              id="repository-automatic"
              className={cn(SELECT_FIELD, "settings-select")}
              value={draft.mode}
              onChange={(e) => change({ mode: e.target.value as AutomaticMode })}
            >
              <option value="default">Global setting ({automatic.enabled ? "on" : "off"})</option>
              <option value="on">
                {automatic.enabled ? "On" : "On (paused by the global switch)"}
              </option>
              <option value="off">Off</option>
            </select>
          </SettingRow>
        ) : null}
        <SettingRow
          label="Capture decisions"
          htmlFor="repository-decisions"
          detail={
            <>
              Read the decisions of agent sessions in this repository.
              {paused ? <span className="settings-caution"> {PAUSED_IN_SETTINGS}</span> : null}
            </>
          }
        >
          <input
            id="repository-decisions"
            type="checkbox"
            role="switch"
            className="local-switch"
            checked={draft.decisions}
            onChange={(event) => change({ decisions: event.target.checked })}
          />
        </SettingRow>
      </div>
      <div className="settings-subhead-block">
        <h3 id="repository-units-heading" className="settings-subhead">
          Review units
        </h3>
        <p id="repository-units-detail" className="settings-row-detail">
          {UNITS_OVERLAP} Stacks and groups you make are always units.
        </p>
      </div>
      <UnitScoperRows
        id="repository"
        clone={clone}
        editor={editor}
        paused={paused}
        goalsOff={goalsOff}
        aria-labelledby="repository-units-heading"
        aria-describedby="repository-units-detail"
      />
      <p
        id="repository-units-none"
        role="status"
        className="settings-row-detail settings-caution settings-live"
      >
        {draft.scopers.length === 0 ? ALL_UNITS_OFF : null}
      </p>
    </section>
  );
}

const UNITS_OVERLAP =
  "Each grouping on makes its own units. Where they overlap, baum shows one per piece of work, preferring the firmest link and whole units over parts; a unit's page lists the others.";
const ALL_UNITS_OFF = "With every grouping off, only stacks and groups you make are units.";
const LINEAR_UNITS_NEEDED =
  "Linear issues and Linear projects make no units until Linear is connected.";

/** Why session goals are not read in Settings › Reviews: data extraction or
 *  Extract session goals off; "" while they are. Read again on the decision
 *  capture settings' events. */
function useSessionGoalsOff() {
  const decisionEvents = useContext(DecisionsRevision);
  const [goalsOff, setGoalsOff] = useState("");
  useEffect(() => {
    request<{ decisions?: DecisionSettings }>("api/settings/decisions").then(
      (settings) =>
        setGoalsOff(
          settings.decisions?.enabled === false
            ? "Data extraction"
            : settings.decisions?.scope === false
              ? "Extract session goals"
              : "",
        ),
      () => {},
    );
  }, [decisionEvents]);
  return goalsOff;
}

/** A repository's Review units setting: a switch per unit scoper, each saying
 *  what it groups and what keeps it from making units, and Sprint length
 *  while sprints are on. Its page and Settings › Reviews both draw it. */
function UnitScoperRows({
  id,
  clone,
  editor,
  paused,
  goalsOff,
  className = "local-panel settings-list",
  linearNotice = true,
  ...group
}: {
  /** Starts the controls' ids, unique on the page. */
  id: string;
  clone: Clone;
  editor: RepositoryReviewDraft;
  paused: boolean;
  /** What keeps session goals from being read (useSessionGoalsOff). */
  goalsOff: string;
  className?: string;
  /** The offer to connect Linear under the Linear rows, unless the page
   *  shows it once for several repositories. */
  linearNotice?: boolean;
  "aria-label"?: string;
  "aria-labelledby"?: string;
  "aria-describedby"?: string;
}) {
  const { draft, latest, change, storedKey } = editor;
  const failures = useScoperFailures(clone.repository, storedKey);
  return (
    <div role="group" className={className} {...group}>
      {UNIT_SCOPERS.map(({ id: scoper, name, detail }) => (
        <Fragment key={scoper}>
          <SettingRow
            label={name}
            htmlFor={`${id}-unit-scoper-${scoper}`}
            detail={
              <>
                {/* Both groupings read decision capture: off says so,
                    else the global switch's pause does. */}
                {!draft.decisions && (scoper === "session" || scoper === "feature")
                  ? `${detail} Needs Capture decisions.`
                  : detail}
                {paused && draft.decisions && (scoper === "session" || scoper === "feature") ? (
                  <span className="settings-caution"> {PAUSED_IN_SETTINGS}</span>
                ) : null}
                {scoper === "session" && draft.decisions && !paused && goalsOff ? (
                  <span className="settings-caution">
                    {" "}
                    {goalsOff} is off in Settings › Reviews: only sessions whose goal was already
                    read make units.
                  </span>
                ) : null}
                {draft.scopers.includes(scoper) && failures[scoper] ? (
                  <span className="settings-caution" role="status">
                    {" "}
                    Its last run failed: {failures[scoper]}
                  </span>
                ) : null}
              </>
            }
          >
            <input
              id={`${id}-unit-scoper-${scoper}`}
              type="checkbox"
              role="switch"
              className="local-switch"
              checked={draft.scopers.includes(scoper)}
              onChange={(event) =>
                change({
                  scopers: UNIT_SCOPERS.map((s) => s.id).filter((other) =>
                    other === scoper
                      ? event.target.checked
                      : latest.current.scopers.includes(other),
                  ),
                })
              }
            />
          </SettingRow>
          {linearNotice &&
          scoper === "linear_project" &&
          (draft.scopers.includes("linear_issue") || draft.scopers.includes("linear_project")) ? (
            <div className="settings-row-notice">
              <LinearConnectPrompt needed={LINEAR_UNITS_NEEDED} />
            </div>
          ) : null}
        </Fragment>
      ))}
      {draft.scopers.includes("time_window") ? (
        <SettingRow
          label="Sprint length"
          htmlFor={`${id}-unit-window`}
          detail="Used when Linear has no cycles for this repository."
        >
          <select
            id={`${id}-unit-window`}
            className={cn(SELECT_FIELD, "settings-select")}
            value={draft.windowDays}
            onChange={(e) => change({ windowDays: Number(e.target.value) })}
          >
            {[7, 14, 21, 28].map((days) => (
              <option key={days} value={days}>
                {days / 7} {days === 7 ? "week" : "weeks"}
              </option>
            ))}
          </select>
        </SettingRow>
      ) : null}
    </div>
  );
}

/** What the repository settings say while automatic reviews are off
 *  globally (Never). */
const PAUSED_IN_SETTINGS = "Paused while automatic reviews are set to Never in Settings › Reviews.";

/** What failed in the last run of each of a repository's unit scopers, by
 *  scoper: read with its settings and every 10 seconds while shown, as the
 *  scopers run in the background after a change. A failed read, or an
 *  older daemon, has none. */
function useScoperFailures(repository: string, revision: string) {
  const [failures, setFailures] = useState<Record<string, string>>({});
  const read = useCallback(
    () =>
      request<{ failures?: Record<string, string> }>(
        `api/units/scopers?repository=${encodeURIComponent(repository)}`,
      )
        .then((answer) => setFailures(answer.failures ?? {}))
        .catch(() => setFailures({})),
    [repository],
  );
  useEffect(() => {
    void read();
  }, [read, revision]);
  useVisibleInterval(() => void read(), 10_000);
  return failures;
}

/** The scopers a repository runs, in the setting's order: the daemon
 *  stores the default set as absent, and an older app's pick is on too. */
function storedScopers(clone: Clone): UnitScoper[] {
  const stored = clone.settings.unit_scopers ?? DEFAULT_UNIT_SCOPERS;
  const picked = clone.settings.unit_scoper;
  return UNIT_SCOPERS.map((s) => s.id).filter((id) => id === picked || stored.includes(id));
}

/** What a repository has going on: its open pull requests, when baum last
 *  reviewed one of them, and how many reviews are running now. */
type RepositoryActivity = { open: number; reviewed: string | null; running: number };

function repositoryActivity(repository: string, entries: Entry[], jobs: Job[]): RepositoryActivity {
  const own = entries.filter((e) => sameRepository(e.pull_request.repository, repository));
  const reviewed = own
    .map((e) => e.latest?.generated_at)
    .filter((at): at is string => !!at)
    .sort()
    .at(-1);
  return {
    // The index lists a pull request once per clone store, so count each
    // pull request once however many registered clones see it.
    open: new Set(own.filter((e) => !e.historical).map((e) => e.pull_request.number)).size,
    reviewed: reviewed ?? null,
    running: jobs.filter(
      (job) => !job.kind && isActiveJob(job) && sameRepository(job.repository, repository),
    ).length,
  };
}

/** One registered repository: what it does at a glance; its name opens its
 *  page. */
function RepositoryRow({
  repository,
  activity,
  menu,
  focused,
  automatic,
  changed,
  Link,
}: {
  repository: Repository;
  activity: RepositoryActivity;
  /** The list's menu, which the row's ⋯ and a right click open. */
  menu: ReturnType<typeof useContextMenu>;
  focused: boolean;
  automatic: Automatic | null;
  changed: () => Promise<void>;
  Link: ComponentType<ViewerLinkProps>;
}) {
  // The panel that lists the registered clones and adds another.
  const [changing, setChanging] = useState(false);
  const [cloneError, setCloneError] = useState("");
  const [removingClone, setRemovingClone] = useState("");
  const clone = primaryClone(repository);
  const href = repositoryHref(repository.repository);
  const name = clone.repository.split("/").slice(1).join("/");
  const status = automatic?.repositories.find(
    (item) => item.repository === clone.repository.toLowerCase(),
  );
  // A repository without a clone is offered one from its menu; what that
  // starts (a path form, a running clone) shows under the row.
  const cloneActions = useCloneActions({ repository: repository.repository, changed });
  // The row opens its settings; the rest is in its menu.
  const actions = (): MenuItem[] => {
    const items: MenuItem[] = [{ label: "Settings", hint: "↵", onSelect: () => navigate(href) }];
    if (clone.available)
      items.push({
        label: changing ? "Hide local clones" : "Change local clone…",
        onSelect: () => setChanging(!changing),
      });
    else if (!cloneActions.busy && !cloneActions.running)
      items.push(
        { label: "Choose folder…", onSelect: cloneActions.choose },
        { label: "Clone it…", onSelect: cloneActions.clone },
      );
    return items;
  };
  const cloneState =
    !clone.available && (cloneActions.progress || cloneActions.form || cloneActions.errors);
  return (
    <ListRow
      data-row-id={repository.repository}
      data-focused={focused || undefined}
      className="local-repo-row"
      onContextMenu={(event) => menu.open(event, actions(), clone.repository)}
    >
      <div className="local-repo-main">
        <h3>
          <Link
            href={href}
            className="local-repo-name"
            data-row-link=""
            aria-label={`Settings for ${clone.repository}`}
          >
            {name}
          </Link>
        </h3>
        {clone.available ? (
          <p className="truncate" title={clone.path}>
            {homePath(clone.path)}
          </p>
        ) : (
          <p className="local-repo-missing">
            {cloneActions.busy && cloneActions.doing === "choose"
              ? "Choosing a folder…"
              : cloneActions.busy && cloneActions.doing === "clone"
                ? "Preparing the clone…"
                : "Needs a local clone"}
          </p>
        )}
        {clone.available && repository.earlier_names?.length ? (
          <p className="repository-warning">{earlierNamesWarning(repository.earlier_names)}</p>
        ) : null}
      </div>
      <span className="local-repo-state">
        {activity.running ? (
          <>
            <LiveDot className="text-status-positive" />
            {activity.running === 1 ? "Reviewing" : `Reviewing ${formatCount(activity.running)}`}
          </>
        ) : status?.pending ? (
          `${formatCount(status.pending)} waiting`
        ) : status && !status.enabled ? (
          // Only the exception is marked: automatic reviews are on by default.
          <Badge size="compact">
            {clone.settings.automatic === false
              ? "Automatic reviews off"
              : "Automatic reviews paused"}
          </Badge>
        ) : null}
      </span>
      <span className="local-repo-figure">
        {activity.open === 0
          ? "No open PRs"
          : `${formatCount(activity.open)} open ${activity.open === 1 ? "PR" : "PRs"}`}
      </span>
      <span
        className="local-repo-figure"
        title={activity.reviewed ? formatDateTime(activity.reviewed) : undefined}
      >
        {activity.reviewed ? `Reviewed ${formatRelative(activity.reviewed)}` : "Not reviewed yet"}
      </span>
      <div className="local-repo-actions">
        <MenuButton label={clone.repository} items={actions} menu={menu} />
      </div>
      {cloneError ? (
        <p role="alert" className="local-repo-panel">
          {cloneError}
        </p>
      ) : null}
      {cloneState ? (
        <div className="local-repo-panel repository-actions">
          {cloneActions.progress}
          {cloneActions.form}
          {cloneActions.errors}
        </div>
      ) : null}
      {clone.available && changing ? (
        <div className="local-repo-panel local-repo-clones">
          <p>
            Keep the clone you want baum to use registered. Removing a registration leaves its files
            and saved reviews on disk.
          </p>
          <ul>
            {repository.clones.map((c) => (
              <li key={c.id}>
                <code className="truncate" title={c.path}>
                  {c.path}
                </code>
                {c.available ? null : <span className="local-pill">Unavailable</span>}
                <Button
                  size="compact"
                  variant="secondary"
                  className="text-base"
                  disabled={removingClone !== ""}
                  onClick={() => {
                    setRemovingClone(c.id);
                    setCloneError("");
                    void request(`api/repos/${c.id}`, {}, "DELETE")
                      .then(changed)
                      .catch((e) => setCloneError(errorText(e)))
                      .finally(() => setRemovingClone(""));
                  }}
                >
                  {removingClone === c.id ? "Removing…" : "Remove registration"}
                </Button>
              </li>
            ))}
          </ul>
          <CloneActions repository={repository.repository} changed={changed} />
          <Button
            variant="ghost"
            size="compact"
            className="justify-self-start"
            onClick={() => setChanging(false)}
          >
            Done
          </Button>
        </div>
      ) : null}
    </ListRow>
  );
}

/** The clone baum uses for a repository: an available one, else the first,
 *  else a stand-in for one that has none. */
function primaryClone(repository: Repository): Clone {
  return (
    repository.clones.find((c) => c.available) ??
    repository.clones[0] ?? {
      id: repository.repository,
      path: "Needs a local clone",
      repository: repository.repository,
      available: false,
      settings: repository.settings,
    }
  );
}

/** The address of a repository's page. */
export const repositoryHref = (repository: string) =>
  appURL(`?page=repositories&repository=${encodeURIComponent(repository)}`);

const repositorySections = ["reviews", "prompts", "registration"] as const;
export type RepositorySection = (typeof repositorySections)[number];
const repositorySectionTitles: Record<RepositorySection, string> = {
  reviews: "Reviews",
  prompts: "Prompts",
  registration: "Registration",
};
/** A section named in the address, else the first. */
export const repositorySection = (value: string | null): RepositorySection =>
  repositorySections.find((s) => s === value) ?? "reviews";

/** `?page=repositories&repository=<owner/name>&section=`: one repository's
 *  settings, drawn as Settings is, its sections in a list down the left. */
export function RepositoryPage({
  name,
  repositories,
  loading,
  automatic,
  changed,
  section,
  setSection,
  Link,
}: {
  /** The repository in the address. */
  name: string;
  repositories: Repository[];
  loading: boolean;
  automatic: Automatic | null;
  changed: () => Promise<void>;
  section: RepositorySection;
  setSection: (section: RepositorySection) => void;
  Link: ComponentType<ViewerLinkProps>;
}) {
  const repository = repositories.find((r) => sameRepository(r.repository, name));
  const prompts = useRepositoryPrompts(repository?.repository ?? name);
  const [error, setError] = useState("");
  const [removing, setRemoving] = useState(false);
  const toList = () => navigate(appURL("?page=repositories"));
  const keys = useSettingsKeys(repositorySections, section, setSection, toList);
  const back = (
    <Link
      href={appURL("?page=repositories")}
      className="local-page-back"
      aria-label="Back to repositories"
      title="Back to repositories (Esc)"
    >
      <ChevronLeftIcon size={18} />
      <kbd aria-hidden="true" className="key-hint">
        Esc
      </kbd>
    </Link>
  );
  if (!repository)
    return (
      <section>
        <PageBar title={name} back={back} />
        <div className="local-page-body">
          {loading ? (
            <LoadingStatus block>Reading the repositories…</LoadingStatus>
          ) : (
            <Empty variant="page" title="This repository is not registered">
              <Link href={appURL("?page=repositories")}>Go to Repositories</Link>
            </Empty>
          )}
        </div>
      </section>
    );
  const clone = primaryClone(repository);
  const status = automatic?.repositories.find(
    (item) => item.repository === clone.repository.toLowerCase(),
  );
  const remove = () => {
    setRemoving(true);
    setError("");
    void request(`api/repositories/${repository.repository}`, {}, "DELETE")
      .then(async () => {
        await changed();
        toList();
      })
      .catch((e: unknown) => {
        setError(errorText(e));
        setRemoving(false);
      });
  };
  const mode = automaticMode(clone);
  const nav: { id: RepositorySection; sub: string; tone?: Tone }[] = [
    {
      id: "reviews",
      sub: [
        status ? (status.enabled ? "Automatic" : "When you ask") : null,
        mode === "default" ? null : "set here",
        clone.settings.decisions === false ? "no decisions" : null,
      ]
        .filter(Boolean)
        .join(" · "),
    },
    {
      id: "prompts",
      sub: prompts.entries
        ? `${prompts.entries.filter(isCustom).length} custom`
        : prompts.error
          ? "Unavailable"
          : "Reading…",
      tone: prompts.entries && promptsNeedAttention(prompts.entries) ? "caution" : undefined,
    },
    {
      id: "registration",
      sub: clone.available ? homePath(clone.path) : "Needs a local clone",
      tone: clone.available ? undefined : "caution",
    },
  ];
  return (
    <section className="settings-page" aria-label={`Repository ${repository.repository}`}>
      <PageBar
        title={repository.repository}
        detail={
          clone.available
            ? homePath(clone.path)
            : repository.clones.length === 0
              ? "Needs a local clone"
              : `${clone.path} · unavailable; history retained`
        }
        back={back}
      />
      <div className="local-page-body settings-layout">
        <nav ref={keys.nav} aria-label="Repository sections" className="settings-nav">
          {nav.map((item, index) => (
            <button
              key={item.id}
              type="button"
              className="settings-nav-item"
              data-section={item.id}
              aria-current={item.id === section ? "page" : undefined}
              aria-keyshortcuts={String(index + 1)}
              onClick={() => setSection(item.id)}
            >
              <span className="settings-nav-text">
                <span className="settings-nav-label">
                  {repositorySectionTitles[item.id]}{" "}
                  {item.tone ? (
                    <span
                      role="img"
                      aria-label="Needs attention"
                      title="Needs attention"
                      className="ml-2 inline-flex"
                    >
                      <Dot tone={item.tone} />
                    </span>
                  ) : null}
                </span>
                {item.sub ? (
                  <span className="settings-nav-sub" title={item.sub}>
                    {item.sub}
                  </span>
                ) : null}
              </span>
            </button>
          ))}
        </nav>
        <div ref={keys.content} className="settings-content" onFocus={keys.onFocus}>
          {error ? <Alert>{error}</Alert> : null}
          {section === "reviews" ? (
            <RepositoryReviews
              key={repository.repository}
              clone={clone}
              automatic={automatic}
              status={status}
              changed={changed}
            />
          ) : section === "prompts" ? (
            <RepositoryPrompts repository={repository.repository} prompts={prompts} />
          ) : (
            <section aria-labelledby="repository-registration-heading" className="settings-section">
              <SectionHead
                id="repository-registration-heading"
                title="Registration"
                detail="The local clone baum reads this repository from."
              />
              <div className="local-panel settings-list">
                <SettingRow
                  label={clone.available ? "Local clone" : "No local clone"}
                  detail={
                    clone.available
                      ? clone.path
                      : "Choose a folder or clone it from the repository's menu in Repositories."
                  }
                />
                <SettingRow
                  label="Remove registration"
                  detail="baum stops reviewing this repository. Its files and saved reviews stay on disk."
                >
                  <Button
                    variant="danger-outline"
                    size="compact"
                    disabled={removing}
                    onClick={remove}
                  >
                    {removing ? "Removing…" : "Remove registration"}
                  </Button>
                </SettingRow>
              </div>
            </section>
          )}
        </div>
      </div>
    </section>
  );
}

/** Whether the daemon page runs in the desktop app. */
function hasFolderPicker() {
  return Boolean(desktopShell());
}

function GeneralSection() {
  const { preferences, update, ready, error, refresh } = usePreferences();
  return (
    <section aria-labelledby="settings-general-heading" className="settings-section">
      <SectionHead
        id="settings-general-heading"
        title="General"
        detail="Keyboard, lists and plan usage preferences on this device."
      />
      {error ? (
        <Alert>
          {error}
          <Button variant="secondary" size="compact" onClick={refresh}>
            Try again
          </Button>
        </Alert>
      ) : null}
      <div className="local-panel settings-list">
        <SettingRow
          label="Page shortcut modifier"
          htmlFor="page-modifier"
          detail="The key held with 1 to 8 to open the sidebar's pages."
        >
          <select
            id="page-modifier"
            disabled={!ready}
            className={cn(SELECT_FIELD, "settings-select")}
            value={pageModifier(preferences.page_modifier)}
            onChange={(event) => update({ page_modifier: event.target.value as PageModifier })}
          >
            {MAC ? <option value="meta">⌘ Command</option> : null}
            <option value="ctrl">{MAC ? "⌃ Control" : "Ctrl"}</option>
            <option value="alt">{MAC ? "⌥ Option" : "Alt"}</option>
          </select>
        </SettingRow>
        <SettingRow
          label={`Show keyboard shortcuts with ${MAC ? "Option" : "Alt"}`}
          htmlFor="keyboard-hints"
          detail={`Hold ${MAC ? "Option" : "Alt"} to show shortcut hints.`}
        >
          <input
            id="keyboard-hints"
            disabled={!ready}
            type="checkbox"
            role="switch"
            className="local-switch"
            checked={preferences.key_hints}
            onChange={(event) => update({ key_hints: event.target.checked })}
          />
        </SettingRow>
      </div>
      <h3 className="settings-subhead">Pull requests</h3>
      <div className="local-panel settings-list">
        <SettingRow
          label="Group review units"
          htmlFor="pull-request-units"
          detail="Show the pull requests of a review unit as one row in the Pull requests list. The Inbox always does."
        >
          <input
            id="pull-request-units"
            disabled={!ready}
            type="checkbox"
            role="switch"
            className="local-switch"
            checked={preferences.pull_request_units}
            onChange={(event) => update({ pull_request_units: event.target.checked })}
          />
        </SettingRow>
      </div>
      <h3 className="settings-subhead">Plan usage</h3>
      <PlanUsageSettings />
    </section>
  );
}
