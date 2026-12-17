import { describe, expect, it } from "vitest";
import { auditQueryString, auditWindow, pageBefore, presetAuditFilter, takeAuditPreset } from "../adminAudit";
import { isEmpty, normalizeStats } from "./api";

describe("security stats", () => {
  it("reads the security object", () => {
    const v = normalizeStats(
      {
        security: {
          total: 4,
          flagged: true,
          points: [{ t: 10, kinds: { failed_login: 4 } }, null],
          kinds: [{ name: "failed_login", count: 4 }],
          ips: [{ name: "203.0.113.9", count: 4, flagged: true }],
          users: [{ name: "ann", count: 1 }],
        },
      },
      "24h",
    );
    expect(v.security).toEqual({
      total: 4,
      flagged: true,
      points: [{ t: 10, kinds: { failed_login: 4 } }],
      kinds: [{ name: "failed_login", count: 4 }],
      ips: [{ name: "203.0.113.9", count: 4, flagged: true }],
      users: [{ name: "ann", count: 1, flagged: false }],
    });
    // Only security events: there is something to draw.
    expect(isEmpty(v)).toBe(false);
  });

  it("is empty on a server that does not send it", () => {
    const v = normalizeStats({}, "7d");
    expect(v.security).toEqual({ total: 0, flagged: false, points: [], kinds: [], ips: [], users: [] });
    expect(isEmpty(v)).toBe(true);
  });

  it("hands a filter to the audit log once, and sends the address", () => {
    presetAuditFilter({ ip: "203.0.113.9" });
    expect(takeAuditPreset()).toEqual({ ip: "203.0.113.9" });
    expect(takeAuditPreset()).toEqual({});
    expect(auditQueryString({ ip: "203.0.113.9" })).toBe("limit=200&ip=203.0.113.9");
  });

  it("hands the window of the range over and keeps every page inside it", () => {
    const from = Date.UTC(2026, 11, 10, 17) / 1000;
    const to = Date.UTC(2026, 11, 17, 17) / 1000;
    const w = auditWindow(from, to);
    expect(w).toEqual({ after: "2026-12-10T17:00:00.000Z", before: "2026-12-17T17:00:00.000Z" });
    expect(auditWindow(0, 0)).toEqual({});
    expect(auditQueryString({ user: "tuannv112", ...w })).toBe("limit=200&before=2026-12-17T17%3A00%3A00.000Z&after=2026-12-10T17%3A00%3A00.000Z&user=tuannv112");
    // The first page ends with the window; older pages follow the cursor, never past the end.
    expect(pageBefore(undefined, w.before!)).toBe(w.before);
    expect(pageBefore("2026-12-12T00:00:00Z", w.before!)).toBe("2026-12-12T00:00:00Z");
    expect(pageBefore("2026-12-20T00:00:00Z", w.before!)).toBe(w.before);
    expect(pageBefore("2026-12-12T00:00:00Z", "")).toBe("2026-12-12T00:00:00Z");
    expect(pageBefore(undefined, "")).toBeUndefined();
  });
});
