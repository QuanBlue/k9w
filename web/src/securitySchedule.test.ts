import { afterEach, expect, it } from "vitest";
import { describeScanSchedule, readScanSchedule } from "./securitySchedule";
import { BROWSER_TIMEZONE, browserTimezone, noteServerTimezone, setPersonalTimezone } from "./timezone";

afterEach(() => {
  setPersonalTimezone("");
  noteServerTimezone();
});

it("uses the personal, server, or browser timezone in display preference order", () => {
  noteServerTimezone("Asia/Tokyo");
  expect(describeScanSchedule("0 2 * * *")).toBe("Daily at 11:00 (Asia/Tokyo)");
  setPersonalTimezone("Asia/Ho_Chi_Minh");
  expect(describeScanSchedule("0 2 * * *")).toBe("Daily at 09:00 (Asia/Ho_Chi_Minh)");
  expect(describeScanSchedule("CRON_TZ=UTC 0 2 * * *")).toBe("Daily at 02:00 (UTC)");
  setPersonalTimezone("");
  noteServerTimezone();
  expect(readScanSchedule("off").zone).toBe(browserTimezone() || "UTC");
  noteServerTimezone("Asia/Tokyo");
  setPersonalTimezone(BROWSER_TIMEZONE);
  expect(readScanSchedule("off").zone).toBe(browserTimezone() || "UTC");
});

it("converts the next weekly run across a local day boundary using the offset on that date", () => {
  setPersonalTimezone("America/New_York");
  expect(readScanSchedule("0 2 * * MON", new Date("2026-03-07T00:00:00Z")))
    .toMatchObject({ mode: "weekly", time: "22:00", day: 0 });
  setPersonalTimezone("Asia/Ho_Chi_Minh");
  expect(describeScanSchedule("30 23 * * SAT")).toBe("Sunday at 06:30 (Asia/Ho_Chi_Minh)");
  expect(describeScanSchedule("*/15 * * * *")).toBe("*/15 * * * *");
});
