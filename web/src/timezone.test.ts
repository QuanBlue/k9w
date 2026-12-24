import { createEffect, createRoot } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { notifyPrefsApplied, setPrefChangedHandler } from "./prefsBus";
import {
  BROWSER_TIMEZONE,
  browserTimezone,
  canonicalTimezone,
  commonTimezones,
  currentTimezone,
  formatFileStamp,
  formatHM,
  formatHMS,
  formatLocaleDateTime,
  formatLocaleTime,
  formatLogTimestamp,
  formatMDHMS,
  formatYMD,
  formatYMDHM,
  formatYMDHMS,
  formatCompactYMD,
  isUtcOverride,
  isValidTimezone,
  noteServerTimezone,
  personalTimezone,
  profileTimezoneOptions,
  reloadPersonalTimezone,
  serverTimezone,
  setPersonalTimezone,
  setUtcOverrideMode,
  TIMEZONE_KEY,
  timezoneBadgeLabel,
  timezoneOffsetLabel,
  timezoneOptions,
  toggleUtcOverride,
} from "./timezone";

describe("timezone helpers", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    setPrefChangedHandler(undefined);
    setUtcOverrideMode(false);
    noteServerTimezone("");
    setPersonalTimezone("");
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

  it("handles invalid dates, empty/invalid zones, locale formatters, and browserTimezone errors", () => {
    const iso = "2026-11-30T14:05:09Z";
    const d = new Date(iso);

    expect(timezoneOffsetLabel("")).toBe("");
    expect(timezoneOffsetLabel("Mars/Olympus")).toBe("Mars/Olympus");
    expect(formatYMDHMS(iso, "Mars/Olympus")).toBe(formatYMDHMS(d, ""));

    expect(formatYMD("not-a-date")).toBe("not-a-date");
    expect(formatYMD(NaN)).toBe("");
    expect(formatYMD(NaN, undefined, "n/a")).toBe("n/a");

    expect(formatLogTimestamp("")).toBe("");
    expect(formatLogTimestamp("not-a-date")).toBe("not-a-date");

    expect(formatYMDHM("bad")).toBe("bad");
    expect(formatYMDHM(NaN)).toBe("");
    expect(formatYMDHM(NaN, undefined, "n/a")).toBe("n/a");

    expect(formatMDHMS("bad")).toBe("bad");
    expect(formatMDHMS(NaN)).toBe("");
    expect(formatMDHMS(NaN, undefined, "n/a")).toBe("n/a");

    expect(formatHM("bad")).toBe("");
    expect(formatHMS("bad")).toBe("");

    expect(formatLocaleDateTime("bad")).toBe("bad");
    expect(formatLocaleDateTime(NaN)).toBe("");
    expect(formatLocaleDateTime(d, "UTC")).toBe(d.toLocaleString(undefined, { timeZone: "UTC" }));
    expect(formatLocaleDateTime(d, "Mars/Olympus")).toBe(d.toLocaleString());

    expect(formatLocaleTime("bad")).toBe("bad");
    expect(formatLocaleTime(NaN)).toBe("");
    expect(formatLocaleTime(d, "UTC")).toBe(d.toLocaleTimeString(undefined, { timeZone: "UTC" }));
    expect(formatLocaleTime(d, "Mars/Olympus")).toBe(d.toLocaleTimeString());

    vi.spyOn(Intl, "DateTimeFormat").mockImplementation(() => {
      throw new Error("boom");
    });
    expect(browserTimezone()).toBe("");
  });

  it("applies personal > server > browser precedence, honors 'browser' override, and reacts to onPrefsApplied", () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    });
    const changed = vi.fn();
    setPrefChangedHandler(changed);

    const iso = "2026-11-30T14:05:09Z";
    const observed: string[] = [];
    const stop = createRoot((dispose) => {
      createEffect(() => {
        observed.push(`${currentTimezone()}|${formatYMDHMS(iso)}`);
      });
      return dispose;
    });

    // 1. Neither personal nor server -> browser local ("")
    expect(serverTimezone()).toBe("");
    expect(personalTimezone()).toBe("");
    expect(currentTimezone()).toBe("");

    // 2. Server timezone applies when personal is absent
    noteServerTimezone("Asia/Tokyo");
    expect(serverTimezone()).toBe("Asia/Tokyo");
    expect(currentTimezone()).toBe("Asia/Tokyo");
    expect(formatYMDHMS(iso)).toBe("2026-11-30 23:05:09");

    // 3. Personal IANA timezone overrides server timezone
    expect(setPersonalTimezone("America/New_York")).toBe(true);
    expect(store.get(TIMEZONE_KEY)).toBe("America/New_York");
    expect(changed).toHaveBeenCalledTimes(1);
    expect(currentTimezone()).toBe("America/New_York");
    expect(formatYMDHMS(iso)).toBe("2026-11-30 09:05:09");

    // 4. Personal "browser" forces browser local even when server sets Asia/Tokyo
    expect(setPersonalTimezone(BROWSER_TIMEZONE)).toBe(true);
    expect(store.get(TIMEZONE_KEY)).toBe("browser");
    expect(personalTimezone()).toBe("browser");
    expect(currentTimezone()).toBe("");
    expect(formatYMDHMS(iso)).toBe(formatYMDHMS(iso, ""));

    // 5. Clearing personal timezone ("") falls back to server timezone
    expect(setPersonalTimezone("")).toBe(true);
    expect(store.has(TIMEZONE_KEY)).toBe(false);
    expect(currentTimezone()).toBe("Asia/Tokyo");

    // 6. Invalid values rejected without touching state
    expect(setPersonalTimezone("Local")).toBe(false);
    expect(setPersonalTimezone("Mars/Olympus")).toBe(false);
    expect(setPersonalTimezone("../etc/UTC")).toBe(false);
    expect(currentTimezone()).toBe("Asia/Tokyo");

    // 7. Account prefs sync (notifyPrefsApplied) updates active timezone and re-runs reactive views
    store.set(TIMEZONE_KEY, "Europe/London");
    notifyPrefsApplied();
    expect(personalTimezone()).toBe("Europe/London");
    expect(currentTimezone()).toBe("Europe/London");
    expect(observed[observed.length - 1]).toBe("Europe/London|2026-11-30 14:05:09");

    // Bad stored value ignored on reload
    store.set(TIMEZONE_KEY, "Local");
    reloadPersonalTimezone();
    expect(personalTimezone()).toBe("");
    expect(currentTimezone()).toBe("Asia/Tokyo");

    // Profile options include Server default, Browser local, and canonical world zones
    const opts = profileTimezoneOptions("Asia/Saigon");
    expect(opts[0]!.value).toBe("");
    expect(opts[0]!.label).toContain("Server default (Asia/Tokyo)");
    expect(opts[1]!.value).toBe("browser");
    expect(opts[1]!.label).toContain("Browser local");
    expect(opts.some((o) => o.value === "Asia/Saigon")).toBe(true);

    // Without a server timezone, the default option uses a concise Auto (<local>) label (A-28)
    noteServerTimezone("");
    const autoOpts = profileTimezoneOptions();
    expect(autoOpts[0]!.label).toMatch(/^Auto \(/);

    stop();
  });
});

describe("a browser that tells no timezone", () => {
  afterEach(() => vi.restoreAllMocks());

  it("is offered as plain browser local", () => {
    const real = Intl.DateTimeFormat.prototype.resolvedOptions;
    vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockImplementation(function (this: Intl.DateTimeFormat) {
      return { ...real.call(this), timeZone: undefined as unknown as string };
    });
    expect(browserTimezone()).toBe("");
    noteServerTimezone("");
    const [auto, browser] = profileTimezoneOptions();
    expect([auto!.label, auto!.note, auto!.keywords]).toEqual(["Auto (browser local)", undefined, undefined]);
    expect([browser!.label, browser!.note]).toEqual(["Browser local", undefined]);
    const server = timezoneOptions()[0]!;
    expect([server.label, server.note, server.keywords]).toEqual(["Browser local", undefined, undefined]);
  });
});

describe("an engine with a partial Intl", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
    noteServerTimezone("");
  });

  it("offers zones without offset notes or search aliases when it cannot name offsets", () => {
    const Real = Intl.DateTimeFormat;
    const resolved = Real.prototype.resolvedOptions;
    vi.spyOn(Real.prototype, "resolvedOptions").mockImplementation(function (this: Intl.DateTimeFormat) {
      return { ...resolved.call(this), timeZone: "Asia/Tokyo" };
    });
    vi.spyOn(Intl, "DateTimeFormat").mockImplementation(function (locale?: Intl.LocalesArgument, o?: Intl.DateTimeFormatOptions) {
      if (o?.timeZoneName === "shortOffset") throw new RangeError("shortOffset");
      return new Real(locale, o);
    } as typeof Intl.DateTimeFormat);
    vi.spyOn(Intl as unknown as { supportedValuesOf: unknown }, "supportedValuesOf" as never, "get").mockReturnValue(undefined as never);
    noteServerTimezone("Asia/Bangkok");

    const zones = commonTimezones();
    expect(zones[0]).toBe("UTC");
    expect(zones).toContain("Pacific/Auckland");
    const [server, browser, custom] = profileTimezoneOptions("Antarctica/Troll");
    expect(custom).toEqual({ value: "Antarctica/Troll", label: "Antarctica/Troll", note: undefined });
    expect([server!.label, server!.keywords]).toEqual(["Server default (Asia/Bangkok)", undefined]);
    expect(browser!.keywords).toBeUndefined();
    const admin = timezoneOptions("Antarctica/Troll");
    expect(admin[0]!.keywords).toBeUndefined();
    expect(admin[1]).toEqual({ value: "Antarctica/Troll", label: "Antarctica/Troll", note: undefined });
    expect(admin.find((o) => o.value === "Pacific/Auckland")).toMatchObject({ note: undefined, keywords: undefined });
  });

  it("falls back to the zone name and local date fields when parts are missing", () => {
    vi.spyOn(Intl.DateTimeFormat.prototype, "formatToParts").mockReturnValue([]);
    const iso = "2026-11-30T14:05:09Z";
    expect(timezoneOffsetLabel("Pacific/Chatham")).toBe("Pacific/Chatham");
    expect(formatYMDHMS(iso, "Pacific/Chatham")).toBe(formatYMDHMS(iso, ""));
  });

  it("reads hour 24 as midnight", () => {
    vi.spyOn(Intl.DateTimeFormat.prototype, "formatToParts").mockReturnValue([{ type: "hour", value: "24" }]);
    expect(formatHM("2026-11-30T14:05:09Z", "Indian/Chagos").slice(0, 2)).toBe("00");
  });

  it("stamps invalid instants with the current time", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-03-04T05:06:07Z"));
    expect(formatCompactYMD("bad", "UTC")).toBe("20260304");
    expect(formatFileStamp("bad", "UTC")).toBe("20260304-050607");
    expect(formatYMDHMS(NaN)).toBe("");
  });

  it("labels the badge as plain Local when the browser tells no timezone", () => {
    const real = Intl.DateTimeFormat.prototype.resolvedOptions;
    vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockImplementation(function (this: Intl.DateTimeFormat) {
      return { ...real.call(this), timeZone: "" };
    });
    expect(timezoneBadgeLabel()).toBe("Local");
  });
});
