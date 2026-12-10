import { afterEach, describe, expect, it } from "vitest";
import {
  canonicalTimezone,
  commonTimezones,
  currentTimezone,
  formatFileStamp,
  formatHM,
  formatHMS,
  formatLogTimestamp,
  formatMDHMS,
  formatYMD,
  formatYMDHM,
  formatYMDHMS,
  formatCompactYMD,
  isUtcOverride,
  isValidTimezone,
  noteServerTimezone,
  setUtcOverrideMode,
  timezoneBadgeLabel,
  timezoneOffsetLabel,
  timezoneOptions,
  toggleUtcOverride,
} from "./timezone";

describe("timezone helpers", () => {
  afterEach(() => {
    setUtcOverrideMode(false);
    noteServerTimezone("");
  });

  it("tracks the server timezone signal", () => {
    expect(currentTimezone()).toBe("");
    noteServerTimezone("  Asia/Ho_Chi_Minh ");
    expect(currentTimezone()).toBe("Asia/Ho_Chi_Minh");
    noteServerTimezone(undefined);
    expect(currentTimezone()).toBe("");
  });

  it("validates IANA timezone names and rejects Local or unknown zones", () => {
    expect(isValidTimezone("")).toBe(true);
    expect(isValidTimezone("UTC")).toBe(true);
    expect(isValidTimezone("Asia/Ho_Chi_Minh")).toBe(true);
    expect(isValidTimezone("Local")).toBe(false);
    expect(isValidTimezone("local")).toBe(false);
    expect(isValidTimezone("Mars/Olympus")).toBe(false);
  });

  it("formats dates consistently in the configured timezone", () => {
    const iso = "2026-11-30T14:05:09Z";
    noteServerTimezone("Asia/Ho_Chi_Minh");
    expect(formatYMDHMS(iso)).toBe("2026-11-30 21:05:09");
    expect(formatYMDHM(iso)).toBe("2026-11-30 21:05");
    expect(formatMDHMS(iso)).toBe("11-30 21:05:09");
    expect(formatHM(iso)).toBe("21:05");
    expect(formatHMS(iso)).toBe("21:05:09");
    expect(formatFileStamp(iso)).toBe("20261130-210509");

    // Midnight rollover across UTC boundary in UTC+7
    expect(formatYMDHMS("2026-11-30T18:00:00Z")).toBe("2026-12-01 01:00:00");
    expect(timezoneOffsetLabel("UTC")).toBe("UTC");
    expect(timezoneOffsetLabel("Asia/Ho_Chi_Minh")).toBe("GMT+7");
    expect(canonicalTimezone("Asia/Saigon")).toBe("Asia/Ho_Chi_Minh");
    expect(canonicalTimezone("Europe/Kiev")).toBe("Europe/Kyiv");
    expect(canonicalTimezone("Asia/Ho_Chi_Minh")).toBe("Asia/Ho_Chi_Minh");
    const zones = commonTimezones();
    expect(zones[0]).toBe("UTC");
    expect(zones).toContain("Asia/Ho_Chi_Minh");
    expect(zones).toContain("Europe/Kyiv");
    expect(zones).not.toContain("Asia/Saigon");
    expect(zones).not.toContain("Europe/Kiev");
    const opts = timezoneOptions();
    expect(opts[0]!.value).toBe("");
    expect(opts[0]!.label).toContain("Browser local");
    const vnOpt = opts.find((o) => o.value === "Asia/Ho_Chi_Minh");
    expect(vnOpt?.note).toBe("GMT+7");
    expect(vnOpt?.keywords).toContain("Asia/Saigon");
    // Preserves a non-canonical stored setting in the option list so the button displays it
    const legacyOpts = timezoneOptions("Asia/Saigon");
    expect(legacyOpts.some((o) => o.value === "Asia/Saigon")).toBe(true);

    expect(formatYMD(iso)).toBe("2026-11-30");
    expect(formatCompactYMD(iso)).toBe("20261130");
    expect(formatLogTimestamp("2026-11-30T14:05:09.123456Z")).toBe("2026-11-30 21:05:09.123");
    expect(timezoneBadgeLabel(new Date(iso))).toBe("Asia/Ho_Chi_Minh (GMT+7)");
    expect(isUtcOverride()).toBe(false);
    expect(toggleUtcOverride()).toBe(true);
    expect(isUtcOverride()).toBe(true);
    expect(timezoneBadgeLabel(new Date(iso))).toBe("UTC (override)");
    expect(formatYMDHMS(iso)).toBe("2026-11-30 14:05:09");
    expect(formatLogTimestamp("2026-11-30T14:05:09.123Z")).toBe("2026-11-30 14:05:09.123");
    setUtcOverrideMode(false);
  });
});
