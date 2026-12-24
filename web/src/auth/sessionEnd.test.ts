import { describe, expect, it } from "vitest";
import { canExtend, clockText, countdownText, endOf, leftText, noteSession, phaseAt, sessionEnd, WARN_BEFORE_MS } from "./sessionEnd";

const T = Date.parse("2026-03-04T10:00:00Z");

describe("session end", () => {
  it("takes the earlier of the absolute and idle end", () => {
    expect(endOf({ expiresAt: "2026-03-04T22:00:00Z", idleExpiresAt: "2026-03-04T10:30:00Z" })).toBe(T + 30 * 60_000);
    expect(endOf({ expiresAt: "2026-03-04T22:00:00Z" })).toBe(T + 12 * 3600_000);
    expect(endOf({})).toBeUndefined();
    expect(endOf({ expiresAt: "garbage" })).toBeUndefined();
  });

  it("is kept by noteSession and cleared by an answer without times (dev mode)", () => {
    noteSession({ expiresAt: "2026-03-04T22:00:00Z", idleExpiresAt: "2026-03-04T22:00:00Z" });
    expect(sessionEnd()).toBe(T + 12 * 3600_000);
    noteSession({});
    expect(sessionEnd()).toBeUndefined();
    noteSession(undefined);
    expect(sessionEnd()).toBeUndefined();
  });

  it("canExtend is true only when idle end is earlier and absolute lifetime has >1 min left", () => {
    noteSession({ expiresAt: "2026-03-04T22:00:00Z", idleExpiresAt: "2026-03-04T10:30:00Z" });
    expect(canExtend(T + 25 * 60_000)).toBe(true);
    // Only absolute expiry present -> cannot extend past cap
    noteSession({ expiresAt: "2026-03-04T22:00:00Z" });
    expect(canExtend(T + 11 * 3600_000)).toBe(false);
    // Idle and absolute end within 1 min of each other -> cannot extend
    noteSession({ expiresAt: "2026-03-04T10:30:30Z", idleExpiresAt: "2026-03-04T10:30:00Z" });
    expect(canExtend(T + 25 * 60_000)).toBe(false);
    noteSession(undefined);
    expect(canExtend(T)).toBe(false);
  });

  it("warns 10 minutes before the end and is over at it", () => {
    const end = T + 12 * 3600_000;
    expect(phaseAt(undefined, T)).toBe("none");
    expect(phaseAt(end, end - WARN_BEFORE_MS - 1)).toBe("ok");
    expect(phaseAt(end, end - WARN_BEFORE_MS)).toBe("warn");
    expect(phaseAt(end, end - 1)).toBe("warn");
    expect(phaseAt(end, end)).toBe("over");
    expect(phaseAt(end, end + 5000)).toBe("over");
  });

  it("says the time of day and the time left", () => {
    expect(clockText(new Date(2026, 2, 4, 7, 5).getTime())).toBe("07:05");
    expect(clockText(new Date(2026, 2, 4, 18, 42).getTime())).toBe("18:42");
    expect(leftText(T + 9 * 60_000, T)).toBe("9 minutes");
    expect(leftText(T + 61_000, T)).toBe("2 minutes");
    expect(leftText(T + 30_000, T)).toBe("1 minute");
    expect(leftText(T, T)).toBe("less than a minute");
  });

  it("counts down in h:mm:ss, then m:ss, never below zero", () => {
    expect(countdownText(T + (11 * 3600 + 59 * 60 + 8) * 1000, T)).toBe("11:59:08");
    expect(countdownText(T + 3600_000, T)).toBe("1:00:00");
    expect(countdownText(T + 545_900, T)).toBe("9:05");
    expect(countdownText(T + 999, T)).toBe("0:00");
    expect(countdownText(T - 5000, T)).toBe("0:00");
  });
  it("does not count a time it cannot read as an end that can be extended", () => {
    noteSession({ expiresAt: "garbage", idleExpiresAt: "2026-03-04T10:30:00Z" });
    expect(canExtend(T)).toBe(false);
    expect(sessionEnd()).toBe(T + 30 * 60_000);
  });

});
