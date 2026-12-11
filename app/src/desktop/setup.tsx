import { BrandMark } from "@baum/viewer/components/brand-logo";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEventHandler,
  type ReactNode,
} from "react";
import { invoke } from "./native";
import {
  describeAgent,
  agentConnected,
  agentHookNote,
  agentNeedsAction,
  agentUnsupported,
  agentUpdatable,
  terminalSetup,
  describeCommand,
  detectedHarnesses,
  signedOutHarnesses,
  displayPath,
  withModel,
  setupSave,
  shownFix,
  shownHarness,
  type Outcome,
  type ReviewSettings,
  type SetupView,
} from "./setup-model";
import { ReviewSettingsForm } from "./reviews";
import { withCode } from "./code-terms";
import { TerminalSetup } from "./terminal-setup";
import { GitHubStep } from "./github-step";
import { RepositoryPicker, setupRepositoryCall } from "../repositories";
import { Stumpy } from "@baum/viewer/components/stumpy";
import { LoadingStatus, NineDots } from "../nine-dots";
import onboardingLeaves from "./onboarding-leaves.png";

const steps = [
  [
    "Connect GitHub",
    "baum finds your repositories with your GitHub account.",
    "Connect GitHub",
    "Account and repositories",
  ],
  [
    "Configure your agents",
    "Choose which agents baum runs, and when.",
    "Configure your agents",
    "Reviews, fixes and decisions",
  ],
  [
    "Connect your agents",
    "Install the baum CLI and connect baum to each coding agent you use.",
    "Connect agents",
    "The baum CLI, Codex, Claude Code, OpenCode and Antigravity",
  ],
] as const;
const last = steps.length - 1;
const reviewStep = 1;
const agents = [
  {
    id: "codex",
    name: "Codex",
    brand: "openai" as const,
    about: "Reports Codex sessions to baum.",
  },
  {
    id: "claude-code",
    name: "Claude Code",
    brand: "claude" as const,
    about: "Reports Claude Code sessions to baum.",
  },
  {
    id: "opencode",
    name: "OpenCode",
    brand: "opencode" as const,
    about: "Reports OpenCode sessions to baum.",
  },
  {
    id: "antigravity",
    name: "Antigravity",
    brand: "antigravity" as const,
    about: "Reports Antigravity and agy sessions to baum.",
  },
];

export function Setup() {
  const [view, setView] = useState<SetupView | null>(null);
  const [step, setStep] = useState(0);
  const [pending, setPending] = useState<string | null>("initial");
  const [error, setError] = useState("");
  const [pickedCount, setPickedCount] = useState(0);
  const [reviews, setReviews] = useState<ReviewSettings | null>(null);
  const [savedReviews, setSavedReviews] = useState<ReviewSettings | null>(null);
  const [github, setGitHub] = useState(false);
  const working = useRef(false);
  const title = useRef<HTMLHeadingElement>(null);
  const formScroll = useRef<HTMLDivElement>(null);
  const log = useRef<HTMLPreElement>(null);
  const footerAction = useRef<{ focusedButton: HTMLButtonElement | null } | null>(null);
  const busy = pending !== null;
  const display = (value: string) => displayPath(value, view?.home);
  const refresh = useCallback(async () => {
    try {
      setView(await invoke<SetupView>("setup_state"));
    } catch (cause) {
      setError(String(cause));
    }
  }, []);
  useEffect(() => {
    let active = true;
    invoke<SetupView>("setup_state")
      .then((state) => {
        if (active) setView(state);
      })
      .catch((cause) => {
        if (active) setError(String(cause));
      })
      .finally(() => {
        if (active) setPending(null);
      });
    return () => {
      active = false;
    };
  }, []);
  useEffect(() => {
    if (!view || reviews) return;
    let active = true;
    invoke<ReviewSettings>("review_settings")
      .then((settings) => {
        if (!active) return;
        // "auto" and an unset model have no choice on screen: show the harness
        // "auto" picks and that harness's default model. They differ from what
        // is saved, so opening baum saves the explicit choice.
        const detected = detectedHarnesses(view.hooks.agents);
        const unknown = view.hooks.error && detected.length === 0;
        const backend = unknown ? settings.backend : shownHarness(settings, detected);
        const draft = unknown
          ? { ...settings, backend }
          : shownFix({ ...settings, backend }, detected);
        if (!backend || (settings.backend !== "auto" && settings.backend !== backend)) {
          draft.model = "";
          draft.effort = "";
        }
        setReviews(withModel(draft));
        setSavedReviews(settings);
      })
      .catch((cause) => {
        if (active) setError(String(cause));
      });
    return () => {
      active = false;
    };
  }, [step, reviews, view]);
  useEffect(() => {
    if (!view || (view.hooks.error && detectedHarnesses(view.hooks.agents).length === 0)) return;
    setReviews((current) => {
      if (!current) return current;
      const detected = detectedHarnesses(view.hooks.agents);
      const backend = shownHarness(current, detected);
      const next = shownFix(current, detected);
      return backend === current.backend
        ? next
        : withModel({ ...next, backend, model: "", effort: "" });
    });
  }, [view]);
  useEffect(() => {
    if (!view) return;
    if (formScroll.current) formScroll.current.scrollTop = 0;
    title.current?.focus();
  }, [step, Boolean(view)]);

  useEffect(() => {
    if (pending !== null || !footerAction.current) return;
    const { focusedButton } = footerAction.current;
    footerAction.current = null;
    if (!error) return;
    log.current?.scrollIntoView({ block: "nearest" });
    // The button is disabled while it runs. Give its focus back if it had it
    // and the person hasn't moved to another control.
    if (document.activeElement === document.body) focusedButton?.focus({ preventScroll: true });
  }, [pending, error]);

  useEffect(() => {
    if (step !== last) return;
    let checking = false;
    const focus = async () => {
      if (working.current || checking) return;
      checking = true;
      try {
        await refresh();
      } catch {
        /* Check again remains available. */
      } finally {
        checking = false;
      }
    };
    window.addEventListener("focus", focus);
    return () => window.removeEventListener("focus", focus);
  }, [step, refresh]);

  async function run(id: string, action: () => Promise<void>, footerButton?: HTMLButtonElement) {
    if (working.current) return;
    working.current = true;
    footerAction.current = footerButton
      ? { focusedButton: document.activeElement === footerButton ? footerButton : null }
      : null;
    setPending(id);
    setError("");
    try {
      await action();
    } catch (cause) {
      setError(String(cause));
    } finally {
      working.current = false;
      setPending(null);
    }
  }
  async function change(command: string, args?: Record<string, unknown>) {
    const outcome = await invoke<Outcome>(command, args);
    if (!outcome.ok) setError(outcome.lines.join("\n"));
    await refresh();
  }
  function button(
    id: string,
    children: ReactNode,
    onClick: MouseEventHandler<HTMLButtonElement>,
    className?: string,
    label?: string,
    blocked = false,
  ) {
    return (
      <button
        id={id}
        type="button"
        disabled={busy || blocked}
        className={`${className ?? ""}${pending === id ? " loading" : ""}`}
        aria-busy={pending === id || undefined}
        aria-label={label}
        onClick={onClick}
      >
        {pending === id && <NineDots size={14} tone="text" />}
        {children}
      </button>
    );
  }
  const command = view ? describeCommand(view.command) : null;
  const terminal = view ? terminalSetup(view) : null;
  const agentsDone =
    view !== null && view.hooks.agents.length > 0 && view.hooks.agents.every(agentConnected);
  const githubReady = github && pickedCount > 0;
  const available = view ? detectedHarnesses(view.hooks.agents) : [];
  const agentReady = reviews !== null && available.includes(reviews.backend);
  const selectedSignedOut =
    view !== null &&
    reviews !== null &&
    signedOutHarnesses(view.hooks.agents).includes(reviews.backend);
  const done = view
    ? [
        githubReady,
        agentReady && !view.hooks.error && !selectedSignedOut,
        Boolean(command?.ok) && agentsDone,
      ][step]
    : false;
  const modelMissing =
    reviews !== null &&
    (!reviews.model.trim() || (Boolean(reviews.fix_backend) && !reviews.fix_model?.trim()));
  async function finish() {
    if (!agentReady || modelMissing) return;
    const settings = reviews && savedReviews && setupSave(reviews, savedReviews);
    if (settings) {
      const outcome = await invoke<Outcome>("save_review_settings", { settings });
      if (!outcome.ok) {
        setError(outcome.lines.join("\n"));
        return;
      }
      setSavedReviews({ ...savedReviews!, ...settings });
    }
    await invoke<void>("finish_setup");
  }
  function navigate(next: number) {
    if (next > 0 && !githubReady) return;
    if (next > reviewStep && (!agentReady || modelMissing)) return;
    setError("");
    setStep(next);
  }

  return (
    <main className="onboarding">
      <aside className="setup-rail">
        <div className="wordmark">
          <Stumpy size={44} />
          baum
        </div>
        <ol className="step-list" aria-label="Setup progress">
          {steps.map((item, index) => (
            <li
              key={item[0]}
              data-step
              aria-current={index === step ? "step" : undefined}
              className={index < step ? "complete" : undefined}
            >
              <button
                type="button"
                className="step-link"
                disabled={
                  busy ||
                  !view ||
                  (index > 0 && !githubReady) ||
                  (index > reviewStep && (!agentReady || modelMissing))
                }
                onClick={() => navigate(index)}
              >
                <span className="step-number">{index < step ? "✓" : index + 1}</span>
                <div>
                  {item[2]}
                  <small>{item[3]}</small>
                </div>
              </button>
            </li>
          ))}
        </ol>
      </aside>
      <section className="setup-content">
        <div className="setup-scroll" ref={formScroll}>
          <div className="setup-banner" aria-hidden="true">
            <img src={onboardingLeaves} alt="" />
          </div>
          <header>
            <p id="step-label" className="eyebrow">
              STEP {step + 1} OF {steps.length}
            </p>
            <h1 id="title" ref={title} tabIndex={-1}>
              {steps[step]![0]}
            </h1>
            <p id="intro">{steps[step]![1]}</p>
          </header>
          {!view && !error && (
            <LoadingStatus id="checking" block>
              Checking this computer…
            </LoadingStatus>
          )}
          {view && command && (
            <div id="panels">
              {step === 0 && (
                <>
                  <GitHubStep onConnected={setGitHub} />
                  {/* Repositories come from the GitHub account, so they wait for it. */}
                  {github && (
                    <>
                      <h2 className="setup-section">Repositories</h2>
                      <p className="setup-section-note">
                        Pick the repositories that baum should monitor.
                      </p>
                      <div id="repo-panel" className="setup-card">
                        <RepositoryPicker
                          call={setupRepositoryCall}
                          home={view.home ?? undefined}
                          onPicked={setPickedCount}
                        />
                      </div>
                    </>
                  )}
                </>
              )}
              {step === reviewStep && reviews && (
                <>
                  <ReviewSettingsForm
                    settings={reviews}
                    disabled={busy}
                    onChange={setReviews}
                    available={available}
                    signedOut={signedOutHarnesses(view.hooks.agents)}
                    detectionError={view.hooks.error}
                    terminal={terminal}
                  />
                  {available.length > 0 && (
                    <p id="review-customise" className="repo-note">
                      You can customise the agent and model per task in Settings, and automatic
                      reviews per repository.
                    </p>
                  )}
                </>
              )}
              {step === reviewStep && !reviews && !error && (
                <LoadingStatus id="checking" block>
                  Reading your review settings…
                </LoadingStatus>
              )}
              {step === 2 && (
                <ul className="setup-card agent-list">
                  <li className="agent-row">
                    <span className="row-icon" aria-hidden="true">
                      <svg viewBox="0 0 24 24">
                        <rect x="3" y="4.5" width="18" height="15" rx="2.5" />
                        <path d="M7 10l3 2.5L7 15M12.5 15H17" />
                      </svg>
                    </span>
                    <div className="agent-info">
                      <h2>baum CLI</h2>
                      <p id="command-state" className={command.ok ? "ok" : undefined}>
                        {withCode(display(command.state), [command.path && display(command.path)])}
                      </p>
                      {!command.ok && (
                        <p className="agent-hint">
                          Agent hooks report to baum through this command.
                        </p>
                      )}
                      {command.note && (
                        <p id="command-note" className="callout">
                          {display(command.note)}
                        </p>
                      )}
                    </div>
                    <div className="actions">
                      {view.command.record &&
                        !view.first_run &&
                        button(
                          "command-remove",
                          "Remove",
                          () => void run("command-remove", () => change("uninstall_command")),
                          "quiet compact",
                          "Remove the baum CLI",
                        )}
                      {command.action &&
                        button(
                          "command-install",
                          command.action,
                          () =>
                            void run("command-install", () =>
                              change(
                                "install_command",
                                command.replace ? { replace: command.replace } : {},
                              ),
                            ),
                          "secondary compact",
                          command.replace ? undefined : `${command.action} the baum CLI`,
                        )}
                    </div>
                  </li>
                  {agents.map((definition) => {
                    const agent = view.hooks.agents.find((a) => a.agent === definition.id);
                    const connected = agent ? agentConnected(agent) : false;
                    const state = agent
                      ? describeAgent(agent)
                      : `${definition.name} status unavailable. Check again to retry.`;
                    const verb = agent?.installed ? "Enable" : "Connect";
                    return (
                      <li className="agent-row" key={definition.id}>
                        <BrandMark brand={definition.brand} size={44} className="agent-logo" />
                        <div className="agent-info">
                          <h2>
                            {definition.name}
                            {agent?.installed && agent.version && (
                              <span className="agent-version">Plugin {agent.version}</span>
                            )}
                          </h2>
                          <p
                            id={`${definition.id}-state`}
                            className={
                              connected
                                ? "ok"
                                : agent && (agentNeedsAction(agent) || agentUnsupported(agent))
                                  ? "attention"
                                  : undefined
                            }
                          >
                            {display(state || definition.about)}
                          </p>
                          {agent?.installed && (
                            <p id={`${definition.id}-hint`} className="agent-hint">
                              {withCode(agentHookNote(agent), [
                                "/hooks",
                                "opencode service restart",
                              ])}
                            </p>
                          )}
                        </div>
                        <div className="actions">
                          {agent?.installed &&
                            !view.first_run &&
                            button(
                              `${definition.id}-remove`,
                              "Remove",
                              () =>
                                void run(`${definition.id}-remove`, () =>
                                  change("uninstall_hooks", { agent: definition.id }),
                                ),
                              "quiet compact",
                              `Remove ${definition.name} hooks`,
                            )}
                          {agent?.detected &&
                            !agent.error &&
                            !agentUnsupported(agent) &&
                            (!agent.installed || !agent.enabled) &&
                            button(
                              `${definition.id}-install`,
                              verb,
                              () =>
                                void run(`${definition.id}-install`, () =>
                                  change("install_hooks", { agent: definition.id }),
                                ),
                              "secondary compact",
                              `${verb} ${definition.name}`,
                            )}
                          {agent &&
                            agentUpdatable(agent) &&
                            button(
                              `${definition.id}-update`,
                              "Update",
                              () =>
                                void run(`${definition.id}-update`, () =>
                                  change("update_hooks", { agent: definition.id }),
                                ),
                              "secondary compact",
                              `Update ${definition.name} hooks`,
                            )}
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )}
              {step === 2 && terminal && <TerminalSetup {...terminal} />}
              {step === 2 && view.hooks.error && (
                <p id="hooks-error" role="status">
                  {display(view.hooks.error)}
                </p>
              )}
            </div>
          )}
          {error && (
            <pre id="log" className="failed" role="alert" ref={log}>
              {display(error)}
            </pre>
          )}
        </div>
        <footer className="setup-footer">
          <div className="actions">
            {!done &&
              button(
                "refresh",
                "Check this computer again",
                (event) => void run("refresh", refresh, event.currentTarget),
                "secondary",
              )}
            <div className="setup-navigation">
              {step > 0 && button("back", "← Back", () => navigate(step - 1), "secondary")}
              {button(
                "continue",
                step === last ? "Open baum →" : "Continue →",
                (event) => {
                  if (!view) return;
                  if (step < last) navigate(step + 1);
                  else void run("continue", finish, event.currentTarget);
                },
                "",
                undefined,
                (step >= reviewStep && (!agentReady || modelMissing)) ||
                  (step === 0 && !githubReady),
              )}
            </div>
          </div>
          {step > 0 && !done && (step !== reviewStep || agentReady) && (
            <p id="skip-note">You can finish setup later in Settings.</p>
          )}
        </footer>
      </section>
    </main>
  );
}
