import { BrandMark } from "@baum/viewer/components/brand-logo";
import { type ReactNode, useId, useState } from "react";
import {
  modeSettings,
  modelName,
  modelPresets,
  type PullRequests,
  type ReviewMode,
  type ReviewSettings,
  reviewMode,
  reviewModes,
} from "./setup-model";
import { effortLabels, modelEfforts, supportedEffort } from "../model-effort";
import { TerminalCommand } from "./terminal-setup";
import "./review-form.css";

export const harnesses = [
  { id: "claude", name: "Claude Code", detail: "Your Claude plan", brand: "claude" as const },
  { id: "codex", name: "Codex", detail: "Your ChatGPT plan", brand: "openai" as const },
];
const scopes: { id: PullRequests; label: string }[] = [
  { id: "all", label: "All" },
  { id: "both", label: "Mine and requested" },
  { id: "authored", label: "Only mine" },
  { id: "requested", label: "Only requested" },
  { id: "inboxes", label: "In my inboxes" },
];
const CUSTOM = "\u0000custom";
const INHERIT = "\u0000inherit";
/** Backends the app no longer offers; a job or config file may still name one. */
const retiredNames: Record<string, string> = {
  "cursor-agent": "Cursor Agent",
  anthropic: "Anthropic API",
};
export const harnessName = (id: string) =>
  harnesses.find((h) => h.id === id)?.name ?? retiredNames[id] ?? id;

/** How to sign in to each harness from a terminal. */
export const signIn: Record<string, ReactNode> = {
  claude: (
    <>
      Run <code>claude</code> in a terminal and sign in with <code>/login</code>
    </>
  ),
  codex: (
    <>
      Run <code>codex login</code> in a terminal
    </>
  ),
};

/** The harness tiles. With `inherit`, a first tile leaves the choice to the
 *  level above, and `value` is null while it is picked. `compact` tiles show
 *  only the name, unless the agent is missing or signed out. A chosen agent
 *  in `signedOut` gets a line saying how to sign in. */
export function HarnessPicker({
  value,
  onChange,
  disabled,
  inherit,
  legend = "Agent",
  description,
  compact = false,
  available,
  signedOut = [],
  missingLabel = "Not installed",
}: {
  value: string | null;
  onChange: (next: string | null) => void;
  disabled: boolean;
  inherit?: { label: string; detail?: string };
  legend?: string;
  description?: string;
  compact?: boolean;
  available?: readonly string[];
  signedOut?: readonly string[];
  missingLabel?: string;
}) {
  const name = useId();
  const descriptionId = useId();
  const options = [
    ...(inherit ? [{ id: INHERIT, name: inherit.label, detail: inherit.detail, brand: null }] : []),
    ...harnesses,
  ];
  return (
    <fieldset className="review-section" aria-describedby={description ? descriptionId : undefined}>
      <legend>{legend}</legend>
      {description ? (
        <p id={descriptionId} className="review-note harness-description">
          {description}
        </p>
      ) : null}
      <div className={inherit ? "harness-grid with-inherit" : "harness-grid"}>
        {options.map((harness) => {
          const missing =
            available !== undefined && harness.id !== INHERIT && !available.includes(harness.id);
          const detail = missing
            ? missingLabel
            : signedOut.includes(harness.id)
              ? "Not signed in"
              : compact
                ? undefined
                : harness.detail;
          return (
            <label key={harness.id} className="harness-option">
              <input
                type="radio"
                name={name}
                value={harness.id === INHERIT ? "" : harness.id}
                checked={(value ?? INHERIT) === harness.id}
                disabled={disabled || missing}
                onChange={() => onChange(harness.id === INHERIT ? null : harness.id)}
              />
              <span className="harness-tile">
                {harness.brand ? (
                  <BrandMark brand={harness.brand} size={20} />
                ) : (
                  <span className="harness-inherit" aria-hidden="true" />
                )}
                <span>
                  {harness.name}
                  {detail ? <small>{detail}</small> : null}
                </span>
              </span>
            </label>
          );
        })}
      </div>
      {value && signedOut.includes(value) ? (
        <p className="review-note harness-signin" role="status">
          {harnessName(value)} isn't signed in, so its jobs will fail. {signIn[value]}, then choose
          Check again.
        </p>
      ) : null}
    </fieldset>
  );
}

const effortNames: Record<string, string> = {
  "review-effort": "Review reasoning effort",
  "fix-effort": "Fix reasoning effort",
};

type EffortSelection = {
  value: string;
  onChange: (next: string) => void;
};

function EffortPicker({
  backend,
  model,
  value,
  onChange,
  disabled,
  id,
}: EffortSelection & { backend: string; model: string; disabled: boolean; id: string }) {
  const levels = modelEfforts(backend, model);
  return (
    <div className="effort-field">
      <label htmlFor={id} className="review-label">
        Effort
      </label>
      <span className="select">
        <select
          id={id}
          value={supportedEffort(backend, model, value)}
          disabled={disabled || levels.length === 0}
          onChange={(event) => onChange(event.target.value)}
          aria-label={effortNames[id] ?? "Decision extraction reasoning effort"}
        >
          <option value="">Default</option>
          {levels.map((level) => (
            <option
              key={level}
              value={level}
              title={
                level === "ultra" ? "Allows Codex to delegate tasks automatically." : undefined
              }
            >
              {effortLabels[level]}
            </option>
          ))}
        </select>
      </span>
    </div>
  );
}

/** The model dropdown: "Agent default" (an empty model, which the agent
 *  runs as its own default), the harness's models and a custom name; an
 *  empty custom name is the agent's default too. With `inherit`, a first
 *  option leaves it to the level above (null). */
export function ModelPicker({
  backend,
  value,
  onChange,
  disabled,
  inherit,
  id,
  label = "Model",
  unused,
  effort,
}: {
  backend: string;
  value: string | null;
  onChange: (next: string | null) => void;
  disabled: boolean;
  inherit?: string;
  id: string;
  label?: string;
  /** A saved model the harness does not use, listed as its own option so
   *  it shows as chosen and choosing another is a change. */
  unused?: string;
  effort?: EffortSelection & { model?: string };
}) {
  const presets = [...(modelPresets[backend] ?? []), ...(unused ? [unused] : [])];
  const [custom, setCustom] = useState(value !== null && value !== "" && !presets.includes(value));
  const selected = value === null ? INHERIT : custom ? CUSTOM : value;
  return (
    <div className={`review-section model-settings${effort ? " with-effort" : ""}`}>
      <div className="model-field">
        <label htmlFor={id} className="review-label">
          {label}
        </label>
        <div className="model-row">
          <span className="select">
            <select
              id={id}
              value={selected}
              disabled={disabled}
              onChange={(event) => {
                const next = event.target.value;
                setCustom(next === CUSTOM);
                onChange(next === INHERIT ? null : next === CUSTOM ? "" : next);
              }}
            >
              {inherit ? <option value={INHERIT}>{inherit}</option> : null}
              <option value="">Agent default</option>
              {presets.map((model) => (
                <option key={model} value={model}>
                  {model === unused ? `${modelName(model)} (not used)` : modelName(model)}
                </option>
              ))}
              <option value={CUSTOM}>Custom…</option>
            </select>
          </span>
          {custom && value !== null ? (
            <input
              id={`${id}-custom`}
              aria-label="Custom model"
              placeholder="Model name"
              value={value}
              disabled={disabled}
              onChange={(event) => onChange(event.target.value)}
            />
          ) : null}
        </div>
        {custom && value !== null && !value.trim() ? (
          <p className="review-note">
            Enter the model's name as {harnessName(backend)} lists it, or leave it empty for the
            agent's default.
          </p>
        ) : null}
      </div>
      {effort ? (
        <EffortPicker
          id={id.replace(/-model$/, "-effort")}
          backend={backend}
          model={effort.model ?? value ?? ""}
          value={effort.value}
          onChange={effort.onChange}
          disabled={disabled}
        />
      ) : null}
    </div>
  );
}

/** What decision capture sends, said once wherever it is set up. */
export function DecisionsDisclosure() {
  return (
    <p className="review-note">
      Sends each session's prompts, the agent's replies and plans, and the names of edited files to
      the agent's provider, secrets masked; never tool output or file contents. Needs the agent
      hooks. You can turn it off per repository.
    </p>
  );
}

export function ReviewSettingsForm({
  settings,
  disabled,
  onChange,
  className = "setup-card",
  available,
  signedOut,
  detectionError,
  terminal,
}: {
  settings: ReviewSettings;
  disabled: boolean;
  onChange: (next: ReviewSettings) => void;
  className?: string;
  available: readonly string[];
  signedOut?: readonly string[];
  detectionError?: string | null;
  /** The `baum desktop-setup` command, for an agent installed only where
   *  baum cannot see it (see terminalSetup). */
  terminal?: { text: string; command: string } | null;
}) {
  const mode = reviewMode(settings.automatic, settings.updates);
  const update = (patch: Partial<ReviewSettings>) => {
    const next = { ...settings, ...patch };
    onChange({
      ...next,
      effort: supportedEffort(next.backend, next.model, next.effort),
      fix_effort: next.fix_backend
        ? supportedEffort(next.fix_backend, next.fix_model ?? "", next.fix_effort)
        : "",
    });
  };
  const fix = settings.fix_backend || null;
  return (
    <div id="review-panel" className={`${className} review-card`}>
      <HarnessPicker
        legend="Reviews and extraction"
        description="Reviews pull requests and extracts decisions from your sessions."
        value={available.includes(settings.backend) ? settings.backend : null}
        disabled={disabled}
        available={available}
        signedOut={signedOut}
        missingLabel={detectionError ? "Not detected" : "Not installed"}
        onChange={(backend) =>
          update({
            backend: backend ?? "",
            model: "",
          })
        }
      />
      {available.length === 0 ? (
        <div id="agent-installation" className="review-section agent-installation" role="status">
          <h2>{detectionError ? "Check your installed agents" : "Install an agent to continue"}</h2>
          <p className="review-note">
            {detectionError
              ? "baum couldn't check which agents are installed. Choose Check again to retry."
              : "baum needs Claude Code or Codex to run reviews, fixes and decision extraction. Install one, open it in your terminal to sign in, then choose Check again."}
          </p>
          {!detectionError && (
            <div className="agent-install-links">
              <a
                href="https://code.claude.com/docs/en/setup#install-claude-code"
                target="_blank"
                rel="noreferrer"
              >
                Install Claude Code ↗
              </a>
              <a href="https://learn.chatgpt.com/docs/cli" target="_blank" rel="noreferrer">
                Install Codex ↗
              </a>
            </div>
          )}
          {!detectionError && terminal && (
            <div id="terminal-setup" className="agent-terminal-setup">
              <p className="review-note">{terminal.text}</p>
              <TerminalCommand command={terminal.command} />
            </div>
          )}
        </div>
      ) : (
        <>
          <ModelPicker
            // A new harness lists other models, so the dropdown starts over.
            key={settings.backend}
            id="review-model"
            backend={settings.backend}
            value={settings.model}
            disabled={disabled}
            onChange={(model) => update({ model: model ?? "" })}
            effort={{ value: settings.effort ?? "", onChange: (effort) => update({ effort }) }}
          />
          <HarnessPicker
            legend="Fixes"
            description="Resolves merge conflicts, failing CI and review comments."
            inherit={{ label: "Same as reviews" }}
            compact
            value={fix}
            disabled={disabled}
            available={available}
            signedOut={signedOut}
            missingLabel={detectionError ? "Not detected" : "Not installed"}
            onChange={(backend) =>
              update({
                fix_backend: backend ?? "",
                fix_model: "",
                fix_effort: backend ? settings.fix_effort : "",
              })
            }
          />
          {fix ? (
            <ModelPicker
              key={fix}
              id="fix-model"
              backend={fix}
              value={settings.fix_model ?? ""}
              disabled={disabled}
              onChange={(model) => update({ fix_model: model ?? "" })}
              effort={{
                value: settings.fix_effort ?? "",
                onChange: (fix_effort) => update({ fix_effort }),
              }}
            />
          ) : null}
          <div className="review-section">
            <fieldset className="scope" id="review-automatic">
              <legend className="review-label">Review pull requests automatically</legend>
              <div className="segmented">
                {reviewModes.map((choice) => (
                  <label key={choice.id}>
                    <input
                      type="radio"
                      name="review-mode"
                      value={choice.id}
                      checked={mode === choice.id}
                      disabled={disabled}
                      onChange={() => update(modeSettings(choice.id as ReviewMode))}
                    />
                    <span>{choice.label}</span>
                  </label>
                ))}
              </div>
              <p className="review-note">{reviewModes.find((c) => c.id === mode)!.detail}</p>
            </fieldset>
            {settings.automatic && (
              <fieldset
                className="scope"
                aria-describedby={
                  settings.pull_requests === "all"
                    ? "review-all-note"
                    : settings.pull_requests === "inboxes"
                      ? "review-inboxes-note"
                      : undefined
                }
              >
                <legend className="review-label">Which pull requests</legend>
                <div className="segmented">
                  {scopes.map((scope) => (
                    <label key={scope.id}>
                      <input
                        type="radio"
                        name="pull-requests"
                        value={scope.id}
                        checked={settings.pull_requests === scope.id}
                        disabled={disabled}
                        onChange={() => update({ pull_requests: scope.id })}
                      />
                      <span>{scope.label}</span>
                    </label>
                  ))}
                </div>
                {settings.pull_requests === "all" && (
                  <p id="review-all-note" className="review-note">
                    Every pull request in your repositories gets reviewed, including your team's, so
                    reviews, notifications and cost grow with their activity.
                  </p>
                )}
                {settings.pull_requests === "inboxes" && (
                  <p id="review-inboxes-note" className="review-note">
                    Pull requests in any inbox with Review automatically on get reviewed. Each inbox
                    has the switch on its edit page; it is on unless you turn it off.
                  </p>
                )}
                <p className="review-note">
                  Drafts, forks and authors without write access are never reviewed automatically.
                </p>
              </fieldset>
            )}
          </div>
        </>
      )}
    </div>
  );
}
