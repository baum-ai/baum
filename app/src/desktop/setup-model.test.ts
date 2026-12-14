import { expect, it } from "vitest";
import {
  describeCommand,
  detectedHarnesses,
  displayPath,
  signedOutHarnesses,
  repositoryPath,
  savedModelFor,
  shownHarness,
  setupSave,
  shownFix,
  storedReviews,
  withModel,
  withEfforts,
} from "./setup-model";

const followsReviews = { fix_backend: "", fix_model: "", fix_effort: "" };

it("abbreviates only the current home and expands repository input for native actions", () => {
  expect(displayPath("Install /home/user/.local/bin/baum", "/home/user")).toBe(
    "Install ~/.local/bin/baum",
  );
  expect(displayPath("/tmp/home-other/repo", "/tmp/home")).toBe("/tmp/home-other/repo");
  expect(displayPath("/home/user/repo", null)).toBe("/home/user/repo");
  expect(displayPath("C:\\Users\\demo\\repo", "C:\\Users\\demo")).toBe("~\\repo");
  expect(repositoryPath("~/repo", "/home/user")).toBe("/home/user/repo");
  expect(repositoryPath("~-other/repo", "/home/user")).toBe("~-other/repo");
});

it("keeps a replacement's real path separate from its displayed text", () => {
  const found = { path: "/home/user/.local/bin/baum", resolved: "/old/baum", version: "1" };
  const command = describeCommand({
    installed: false,
    found,
    plan: { link: found.path, admin: false, on_path: true, replaces: found },
  });
  expect(displayPath(command.state, "/home/user")).toContain("~/.local/bin/baum");
  expect(command.replace).toBe(found.path);
  const installed = describeCommand({ installed: true, found, record: {} });
  expect(installed.state).toBe(`Installed at ${found.path}`);
  expect(installed.path).toBe(found.path);
});

it("keeps a chosen decision model out of onboarding saves", () => {
  const base = {
    backend: "codex",
    model: "gpt-6-sol",
    automatic: true,
    pull_requests: "both" as const,
  };
  expect(withModel({ ...base, decisions_model: "" }).decisions_model).toBe("gpt-6-luna");
  // Only the daemon says whether a model is used; the setup keeps it.
  expect(withModel({ ...base, decisions_model: "claude-haiku-5-5" }).decisions_model).toBe(
    "claude-haiku-5-5",
  );
  expect(storedReviews({ ...base, decisions_model: "gpt-6-luna" })).toEqual({
    ...base,
    ...followsReviews,
  });
  expect(
    storedReviews({
      ...base,
      decisions_model: "gpt-6-sol",
      decisions_effective_model: "gpt-6-sol",
      decisions_model_ignored: false,
    }),
  ).toEqual({ ...base, ...followsReviews });
});

it("saves fixes and gives extraction the review choice only when setup changes it", () => {
  const saved = {
    backend: "auto",
    model: "",
    effort: "",
    automatic: true,
    pull_requests: "both" as const,
    ...followsReviews,
    decisions_chosen_backend: "anthropic",
    decisions_model: "claude-sonnet-5-5",
    decisions_effort: "low",
  };
  const shown = withModel({ ...saved, backend: "codex" });
  // An unset model stays the agent's default, and extraction follows its own.
  expect(setupSave(shown, saved)).toMatchObject({
    backend: "codex",
    model: "",
    decisions_model: "",
    decisions_effort: "",
  });
  const chosen = { ...shown, model: "gpt-6.1-sol", effort: "high" };
  expect(setupSave(chosen, saved)).toMatchObject({
    decisions_model: "gpt-6.1-sol",
    decisions_effort: "high",
  });
  // Unchanged settings save nothing; a fix change alone leaves extraction be.
  expect(setupSave(chosen, chosen)).toBeNull();
  const fixes = withModel({ ...chosen, fix_backend: "claude", fix_model: "", fix_effort: "max" });
  expect(fixes).toMatchObject({ fix_model: "", fix_effort: "max" });
  const fixOnly = setupSave(fixes, chosen);
  expect(fixOnly).toMatchObject({
    fix_backend: "claude",
    fix_model: "",
    fix_effort: "max",
  });
  expect(fixOnly).not.toHaveProperty("decisions_model");
  // Following the reviews again clears the fixes' own model and effort.
  expect(storedReviews({ ...fixes, fix_backend: "" })).toMatchObject(followsReviews);
  expect(shownFix(fixes, ["codex"])).toMatchObject(followsReviews);
  expect(shownFix(fixes, ["claude"])).toBe(fixes);
});

it("shows the resolved harness only when installed and limits setup to Claude Code and Codex", () => {
  const auto = { backend: "auto", model: "", automatic: true, pull_requests: "both" as const };
  expect(shownHarness({ ...auto, decisions_backend: "codex" }, ["claude", "codex"])).toBe("codex");
  expect(shownHarness({ ...auto, decisions_backend: "" }, ["claude"])).toBe("claude");
  expect(
    shownHarness({ ...auto, backend: "anthropic", decisions_backend: "codex" }, ["claude"]),
  ).toBe("claude");
  expect(shownHarness({ ...auto, backend: "cursor-agent" }, ["codex"])).toBe("codex");
  expect(shownHarness({ ...auto, decisions_backend: "anthropic" }, ["claude"])).toBe("claude");
  // Data extraction's own harness says nothing about the reviews'.
  expect(
    shownHarness({ ...auto, decisions_chosen_backend: "codex", decisions_backend: "codex" }, [
      "claude",
      "codex",
    ]),
  ).toBe("claude");
});

it("replaces a missing saved agent with an installed one and leaves neither selected when none are installed", () => {
  const saved = {
    backend: "claude",
    model: "claude-opus-5-5",
    automatic: true,
    pull_requests: "both" as const,
  };
  expect(shownHarness(saved, ["codex"])).toBe("codex");
  expect(shownHarness({ ...saved, backend: "codex" }, ["claude"])).toBe("claude");
  expect(shownHarness(saved, ["claude", "codex"])).toBe("claude");
  expect(shownHarness(saved, [])).toBe("");
  expect(shownHarness({ ...saved, backend: "auto", decisions_backend: "claude" }, ["codex"])).toBe(
    "codex",
  );
  expect(shownHarness({ ...saved, backend: "auto" }, [])).toBe("");
});

it("detects agent CLIs independently of whether their baum hooks are connected", () => {
  const base = { installed: false, enabled: false, plugin: "baum@baum" };
  expect(
    detectedHarnesses([
      { ...base, agent: "codex", name: "Codex", detected: true },
      { ...base, agent: "claude-code", name: "Claude Code", detected: false, installed: true },
    ]),
  ).toEqual(["codex"]);
  expect(detectedHarnesses([])).toEqual([]);
});

it("lists detected agents that report no sign-in, not those that could not say", () => {
  const base = { installed: false, enabled: false, plugin: "baum@baum", detected: true };
  expect(
    signedOutHarnesses([
      { ...base, agent: "codex", name: "Codex", signed_in: false },
      { ...base, agent: "claude-code", name: "Claude Code" },
    ]),
  ).toEqual(["codex"]);
  expect(
    signedOutHarnesses([
      { ...base, agent: "codex", name: "Codex", signed_in: true },
      { ...base, agent: "claude-code", name: "Claude Code", detected: false, signed_in: false },
    ]),
  ).toEqual([]);
});

it("keeps the decision model of an extraction harness Settings chose", () => {
  const own = {
    backend: "claude",
    model: "claude-opus-5-5",
    automatic: true,
    pull_requests: "both" as const,
    decisions_chosen_backend: "codex",
  };
  expect(withModel({ ...own, decisions_model: "" }).decisions_model).toBe("gpt-6-luna");
  expect(storedReviews({ ...own, decisions_model: "gpt-6-luna" })).toEqual({
    backend: "claude",
    model: "claude-opus-5-5",
    automatic: true,
    pull_requests: "both",
    ...followsReviews,
  });
  expect(storedReviews({ ...own, decisions_model: "gpt-6.1-sol" })).not.toHaveProperty(
    "decisions_model",
  );
});

it("resets an effort unsupported by a new model without filling an empty custom model", () => {
  const base = {
    backend: "codex",
    model: "gpt-6.1-sol",
    effort: "ultra",
    automatic: true,
    pull_requests: "both" as const,
    decisions_model: "gpt-6-luna",
    decisions_effort: "xhigh",
  };
  expect(withEfforts(base)).toEqual(base);
  expect(withEfforts({ ...base, model: "gpt-6-luna" }).effort).toBe("");
  expect(withEfforts({ ...base, model: "" })).toMatchObject({ model: "", effort: "" });
  expect(storedReviews(base)).toEqual({
    backend: "codex",
    model: "gpt-6.1-sol",
    effort: "ultra",
    automatic: true,
    pull_requests: "both",
    ...followsReviews,
  });
});

it("uses the effective decision model's effort options when the saved model is ignored", () => {
  const base = {
    backend: "claude",
    model: "claude-sonnet-5-5",
    automatic: true,
    pull_requests: "both" as const,
    decisions_model: "gpt-6-luna",
    decisions_effort: "max",
    decisions_model_ignored: true,
    decisions_effective_model: "claude-haiku-5-5",
  };
  expect(withModel(base).decisions_effort).toBe("max");
  expect(withEfforts(base, "claude-haiku-5-5").decisions_effort).toBe("max");
});

it("only calls Codex connected when its hooks are enabled and trusted", async () => {
  const { agentConnected, describeAgent } = await import("./setup-model");
  const codex = {
    agent: "codex",
    name: "Codex",
    detected: true,
    installed: true,
    enabled: true,
    plugin: "baum@baum",
  };
  expect(agentConnected(codex)).toBe(false);
  expect(describeAgent(codex)).toBe("Hook approval could not be verified");
  expect(describeAgent({ ...codex, trust: { state: "untrusted" } })).toBe(
    "Needs approval in Codex",
  );
  expect(agentConnected({ ...codex, trust: { state: "trusted" } })).toBe(true);
  expect(agentConnected({ ...codex, enabled: false, trust: { state: "trusted" } })).toBe(false);
  expect(agentConnected({ ...codex, agent: "claude-code" })).toBe(true);
});

it("asks for the terminal's agents when baum finds one too old", async () => {
  const { describeAgent, terminalSetup } = await import("./setup-model");
  const codex = {
    agent: "codex",
    name: "Codex",
    detected: true,
    installed: false,
    enabled: false,
    plugin: "baum@baum",
    cli_path: "/usr/local/bin/codex",
    cli_version: "0.128.0",
    minimum_version: "0.156.1",
    supported: false,
    // The plugin command an old Codex lacks fails too.
    error: "codex plugin command failed: exit status 2",
  };
  const claude = { ...codex, agent: "claude-code", name: "Claude Code", supported: true };
  const command = "'/home/user/.local/share/ai.baum/bin/baum' desktop-setup";
  const view = {
    first_run: true,
    command: { installed: true },
    hooks: { agents: [codex, claude] },
    terminal_setup: command,
  };
  expect(describeAgent(codex)).toBe(
    "Codex 0.128.0 (/usr/local/bin/codex) is older than 0.156.1, which baum needs.",
  );
  expect(terminalSetup(view)).toEqual({
    text: "Your terminal may run a newer Codex than baum found. Run this command in your terminal, then check again:",
    command,
  });
  // Once recorded, the terminal's own copy is the old one.
  expect(
    terminalSetup({ ...view, hooks: { agents: [{ ...codex, recorded: true }, claude] } })?.text,
  ).toBe("Upgrade Codex in your terminal, then run this command there again and check again:");
  // Nothing to ask while every version is supported or unknown, or without a
  // command (Windows).
  expect(
    terminalSetup({ ...view, hooks: { agents: [claude, { ...codex, supported: null }] } }),
  ).toBeNull();
  expect(terminalSetup({ ...view, terminal_setup: null })).toBeNull();
  // No agent at all may be one set up only for interactive shells; one
  // missing beside another is someone who uses only that one.
  const missing = { ...codex, detected: false, supported: null, error: null };
  expect(
    terminalSetup({
      ...view,
      hooks: { agents: [missing, { ...missing, agent: "claude-code", name: "Claude Code" }] },
    }),
  ).toEqual({ text: "Already installed? Run this in your terminal, then check again:", command });
  expect(
    terminalSetup({ ...view, hooks: { agents: [missing, { ...claude, error: null }] } }),
  ).toBeNull();
  // Not when baum could not check.
  expect(terminalSetup({ ...view, hooks: { agents: [], error: "status failed" } })).toBeNull();
});

it("tells a status from the action that resolves it", async () => {
  const { agentHookNote, agentNeedsAction, describeAgent } = await import("./setup-model");
  const agent = { detected: true, installed: true, enabled: true, plugin: "baum@baum" };
  const missing = { ...agent, agent: "codex", name: "Codex", trust: { state: "missing" as const } };
  expect(describeAgent(missing)).toBe("Some baum hooks are missing");
  expect(agentHookNote(missing)).toBe(
    "Update adds the missing hooks. Then approve them with /hooks in Codex.",
  );
  expect(agentNeedsAction(missing)).toBe(true);
  const untrusted = { ...missing, trust: { state: "untrusted" as const } };
  expect(agentHookNote(untrusted)).toBe("Review hook trust with /hooks in Codex.");
  const claude = { ...agent, agent: "claude-code", name: "Claude Code", update_available: true };
  expect(describeAgent(claude)).toBe("Connected · update available");
  expect(agentNeedsAction(claude)).toBe(false);
  expect(agentNeedsAction({ ...claude, installed: false })).toBe(false);
});

it("calls OpenCode connected once its plugin file is in", async () => {
  const { agentConnected, agentHookNote, agentNeedsAction, agentUpdatable, describeAgent } =
    await import("./setup-model");
  const opencode = {
    agent: "opencode",
    name: "OpenCode",
    detected: true,
    installed: true,
    enabled: true,
    plugin: "baum@baum",
  };
  expect(agentConnected(opencode)).toBe(true);
  expect(describeAgent(opencode)).toBe("Connected");
  expect(agentNeedsAction(opencode)).toBe(false);
  expect(agentHookNote(opencode)).toContain("opencode service restart");
  expect(agentUpdatable({ ...opencode, update_available: true })).toBe(true);
  // A baum.js baum did not write is reported, not replaced.
  const foreign = { ...opencode, installed: false, enabled: false, error: "not baum's plugin" };
  expect(agentConnected(foreign)).toBe(false);
  expect(describeAgent(foreign)).toBe("not baum's plugin");
});

it("calls Antigravity connected once its plugin is in", async () => {
  const { agentConnected, agentHookNote, agentNeedsAction, agentUpdatable, describeAgent } =
    await import("./setup-model");
  const antigravity = {
    agent: "antigravity",
    name: "Antigravity",
    detected: true,
    installed: true,
    enabled: true,
    plugin: "baum@baum",
  };
  expect(agentConnected(antigravity)).toBe(true);
  expect(describeAgent(antigravity)).toBe("Connected");
  expect(agentNeedsAction(antigravity)).toBe(false);
  expect(agentHookNote(antigravity)).toContain("new session");
  expect(agentUpdatable({ ...antigravity, update_available: true })).toBe(true);
});

it("calls Claude Code connected unless its settings stop baum's hooks", async () => {
  const { agentConnected, describeAgent, agentHookNote } = await import("./setup-model");
  const claude = {
    agent: "claude-code",
    name: "Claude Code",
    detected: true,
    installed: true,
    enabled: true,
    plugin: "baum@baum",
  } as const;
  const ready = { ...claude, trust: { state: "ready" as const } };
  expect(agentConnected(ready)).toBe(true);
  expect(describeAgent(ready)).toBe("Connected");
  expect(agentHookNote(ready)).toBe("Hooks run in folders you trust in Claude Code.");
  const off = { ...claude, trust: { state: "hooks_disabled" as const } };
  expect(agentConnected(off)).toBe(false);
  expect(describeAgent(off)).toBe("Hooks turned off in Claude Code");
  expect(agentHookNote(off)).toContain("disableAllHooks");
  const managed = { ...claude, trust: { state: "managed_only" as const } };
  expect(describeAgent(managed)).toBe("Blocked by your organization");
  const unknown = { ...claude, trust: { state: "unknown" as const } };
  expect(describeAgent(unknown)).toBe("Claude Code settings could not be read");
});

it("keeps the saved model and effort while the saved agent is the one shown", () => {
  const saved = {
    backend: "codex",
    model: "gpt-6.1-sol",
    effort: "ultra",
    automatic: true,
    pull_requests: "both" as const,
  };
  expect(savedModelFor("codex", saved)).toEqual({ model: "gpt-6.1-sol", effort: "ultra" });
  // A saved auto keeps its model and effort for the agent it picks.
  expect(savedModelFor("claude", { ...saved, backend: "auto", model: "" })).toEqual({
    model: "",
    effort: "ultra",
  });
  // Another agent, or none, starts at the agent's default.
  expect(savedModelFor("claude", saved)).toEqual({ model: "", effort: "" });
  expect(savedModelFor("", saved)).toEqual({ model: "", effort: "" });
  expect(savedModelFor("codex", null)).toEqual({ model: "", effort: "" });
});
