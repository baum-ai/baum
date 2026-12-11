import { describe, expect, it } from "vitest";

import {
  clampWidth,
  CONVERSATION_LIMITS,
  CONVERSATION_MAX,
  CONVERSATION_MIN,
  RAIL_LIMITS,
} from "./use-conversation-width";

describe("clampWidth for the conversation pane", () => {
  it("keeps a width inside the pane's own range", () => {
    expect(clampWidth(500, CONVERSATION_LIMITS)).toBe(500);
    expect(clampWidth(10, CONVERSATION_LIMITS)).toBe(CONVERSATION_MIN);
    expect(clampWidth(5000, CONVERSATION_LIMITS)).toBe(CONVERSATION_MAX);
  });

  it("rounds a fractional pointer position", () => {
    expect(clampWidth(420.6, CONVERSATION_LIMITS)).toBe(421);
  });

  it("lowers the ceiling so the review pane keeps its minimum", () => {
    // 1000 shared, 520 reserved for the review pane, so 480 is the most the
    // conversation can take however far the reader drags.
    expect(clampWidth(900, CONVERSATION_LIMITS, 1000)).toBe(480);
  });

  it("never squeezes the conversation below its minimum, even on a narrow row", () => {
    expect(clampWidth(600, CONVERSATION_LIMITS, 600)).toBe(CONVERSATION_MIN);
  });
});

describe("clampWidth for the section rail", () => {
  it("starts at the rail's old fixed width and keeps to its own range", () => {
    expect(RAIL_LIMITS.fallback).toBe(264);
    expect(clampWidth(10, RAIL_LIMITS)).toBe(RAIL_LIMITS.min);
    expect(clampWidth(5000, RAIL_LIMITS)).toBe(RAIL_LIMITS.max);
  });

  it("leaves the review pane its minimum", () => {
    expect(clampWidth(470, RAIL_LIMITS, 900)).toBe(380);
  });
});
