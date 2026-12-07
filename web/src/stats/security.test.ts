import { describe, expect, it } from "vitest";
import { auditQueryString, presetAuditFilter, takeAuditPreset } from "../adminAudit";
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
});
