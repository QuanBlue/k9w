import { afterEach, describe, expect, it } from "vitest";
import {
  commonTimezones,
  currentTimezone,
  formatFileStamp,
  formatHM,
  formatHMS,
  formatMDHMS,
  formatYMDHM,
  formatYMDHMS,
  isValidTimezone,
  noteServerTimezone,
  timezoneOffsetLabel,
} from "./timezone";

describe("timezone helpers", () => {
  afterEach(() => {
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
    expect(commonTimezones()).toContain("UTC");
  });
});
