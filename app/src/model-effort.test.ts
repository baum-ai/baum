import { expect, it } from "vitest";
import shared from "../../internal/config/efforts.json";
import { modelEfforts, supportedEffort } from "./model-effort";

it("offers the levels the daemon and CLI accept (internal/config/efforts.json)", () => {
  expect(modelEfforts("claude", "")).toEqual(shared.standard);
  for (const [backend, models] of Object.entries(shared.delegated_models))
    for (const model of models) expect(modelEfforts(backend, model)).toEqual(shared.delegated);
});

it.each(["claude-haiku-5-5", "claude-sonnet-5-5", "claude-opus-5-5"])(
  "offers the five Claude Code effort levels for %s",
  (model) => {
    expect(modelEfforts("claude", model)).toEqual(["low", "medium", "high", "xhigh", "max"]);
  },
);

it("offers Ultra only on the Codex models that advertise delegation", () => {
  expect(modelEfforts("codex", "gpt-6-luna")).toEqual(["low", "medium", "high", "xhigh", "max"]);
  for (const model of ["gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra"])
    expect(modelEfforts("codex", model)).toEqual([
      "low",
      "medium",
      "high",
      "xhigh",
      "max",
      "ultra",
    ]);
});

it("offers the standard levels for unknown and custom models", () => {
  expect(modelEfforts("claude", "custom-model")).toEqual(["low", "medium", "high", "xhigh", "max"]);
  expect(modelEfforts("codex", "gpt-6-sol")).toEqual(["low", "medium", "high", "xhigh", "max"]);
  expect(modelEfforts("claude", "gpt-6-astra")).toEqual(["low", "medium", "high", "xhigh", "max"]);
});

it("offers the standard levels for the agent's default model, and none for other agents", () => {
  // No model is the agent's default, which takes the standard levels.
  expect(modelEfforts("codex", "")).toEqual(["low", "medium", "high", "xhigh", "max"]);
  expect(modelEfforts("cursor-agent", "custom-model")).toEqual([]);
  expect(supportedEffort("codex", "gpt-6-luna", "ultra")).toBe("");
  expect(supportedEffort("codex", "gpt-6.1-sol", "ultra")).toBe("ultra");
  expect(supportedEffort("claude", "claude-sonnet-5-5", "xhigh")).toBe("xhigh");
});
