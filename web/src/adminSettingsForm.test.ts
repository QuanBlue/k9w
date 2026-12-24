import { describe, expect, it } from "vitest";
import {
  changes,
  cidrListProblem,
  cidrProblem,
  durationParts,
  durationProblem,
  durationProblems,
  formatDuration,
  groupOptions,
  groupsOf,
  humanDuration,
  parseDuration,
  parseParts,
  partsSeconds,
  sameValue,
  showValue,
  toggleOption,
  unsavedTitle,
  withEdit,
} from "./adminSettings";
import type { SettingInfo } from "./api";
import { createRouter, type HistoryLike, type LeaveGuard } from "./router";

const dur = (key: string, value: string): SettingInfo => ({ key, group: "sessions", value, default: value, source: "default", confirm: false, kind: "duration", help: "" });

describe("durations as days, hours, minutes and seconds", () => {
  it("parses Go durations", () => {
    expect(parseDuration("30m0s")).toBe(1800);
    expect(parseDuration("12h0m0s")).toBe(43200);
    expect(parseDuration("1h30m")).toBe(5400);
    expect(parseDuration("90s")).toBe(90);
    expect(parseDuration("0s")).toBe(0);
    expect(parseDuration("0")).toBe(0);
    expect(parseDuration("1.5s")).toBe(1.5);
    expect(parseDuration("500ms")).toBe(0.5);
    expect(parseDuration("banana")).toBeNull();
    expect(parseDuration("")).toBeNull();
    expect(parseDuration("-5s")).toBeNull();
  });

  it("splits into d h m s (a day is 24 h) and joins back", () => {
    expect(durationParts(131400)).toEqual({ d: 1, h: 12, m: 30, s: 0 });
    expect(durationParts(90)).toEqual({ d: 0, h: 0, m: 1, s: 30 });
    expect(durationParts(1.5)).toBeNull();
    expect(partsSeconds({ d: 1, h: 12, m: 30, s: 5 })).toBe(131405);
  });

  it("writes the form Go itself writes, with days as hours", () => {
    expect(formatDuration(131400)).toBe("36h30m0s");
    expect(formatDuration(1800)).toBe("30m0s");
    expect(formatDuration(43200)).toBe("12h0m0s");
    expect(formatDuration(90)).toBe("1m30s");
    expect(formatDuration(0)).toBe("0s");
    expect(formatDuration(5)).toBe("5s");
  });

  it("round-trips whatever the server sends", () => {
    for (const v of ["30m0s", "12h0m0s", "1h30m0s", "720h0m0s", "1m30s", "15m0s", "0s", "45s"]) {
      const secs = parseDuration(v)!;
      const p = durationParts(secs)!;
      expect(formatDuration(partsSeconds(p))).toBe(formatDuration(secs));
      expect(parseDuration(formatDuration(partsSeconds(p)))).toBe(secs);
    }
    // ... and the text the fields hold.
    const p = parseParts({ d: "1", h: "12", m: "30", s: "" })!;
    expect(formatDuration(partsSeconds(p))).toBe("36h30m0s");
    expect(parseDuration("36h30m0s")).toBe(131400);
  });

  it("only accepts whole numbers of 0 or more in the fields", () => {
    expect(parseParts({ d: "0", h: "0", m: "5", s: "0" })).toEqual({ d: 0, h: 0, m: 5, s: 0 });
    for (const bad of ["-1", "1.5", "x", "1e3", "12345678901"]) expect(parseParts({ d: "0", h: "0", m: bad, s: "0" })).toBeNull();
  });

  it("says it in words", () => {
    expect(humanDuration(131400)).toBe("1 day 12 h 30 min");
    expect(humanDuration(172800)).toBe("2 days");
    expect(humanDuration(43200)).toBe("12 h");
    expect(humanDuration(90)).toBe("1 min 30 s");
    expect(humanDuration(0)).toBe("0 s");
    expect(showValue("duration", "12h0m0s")).toBe("12 h");
    expect(showValue("duration", "odd")).toBe("odd");
  });

  it("compares by length of time, so a re-spelled value is no change", () => {
    expect(sameValue("duration", "90s", "1m30s")).toBe(true);
    expect(sameValue("duration", "1h", "1h0m0s")).toBe(true);
    expect(sameValue("duration", "45m0s", "30m0s")).toBe(false);
    expect(sameValue("list", "b, a", "a,b")).toBe(true);
    expect(sameValue("list", "a", "a,b")).toBe(false);
    const s = dur("session-idle-timeout", "30m0s");
    expect(changes([s], withEdit({}, s, "30m"))).toEqual([]);
    expect(changes([s], withEdit({}, s, "45m0s")).map((c) => c.to)).toEqual(["45m0s"]);
  });

  it("mirrors the server's limits with friendly messages", () => {
    expect(durationProblem("session-idle-timeout", 30)).toBe("at least 1 min");
    expect(durationProblem("session-idle-timeout", 60)).toBe("");
    expect(durationProblem("session-idle-timeout", 7200, () => 3600)).toContain("not longer than the absolute timeout (1 h)");
    expect(durationProblem("session-absolute-timeout", 12 * 3600)).toBe("");
    expect(durationProblem("session-absolute-timeout", 12 * 3600 + 1)).toContain("at most 12 h");
    expect(durationProblem("session-absolute-timeout", 31 * 86400)).toContain("at most 12 h");
    expect(durationProblem("session-absolute-timeout", 600, () => 1800)).toContain("not shorter than the idle timeout");
    expect(durationProblem("exec-idle-timeout", 0)).toBe("between 1 s and 24 h");
    expect(durationProblem("exec-idle-timeout", 86401)).toBe("between 1 s and 24 h");
    expect(durationProblem("exec-idle-timeout", 900)).toBe("");
    expect(durationProblem("anything", 0)).toBe("");
  });

  it("checks both state timeouts in Server against edits and resets", () => {
    const state: SettingInfo[] = [
      { ...dur("state-read-timeout", "1m"), group: "state", source: "web", default: "20s" },
      { ...dur("state-unreadable-after", "2m"), group: "state" },
    ];
    expect(groupsOf("server", state)).toEqual([{ group: "state", items: state }]);
    expect(durationProblem("state-read-timeout", 4)).toContain("5 s");
    expect(durationProblem("state-read-timeout", 121)).toContain("2 min");
    expect(durationProblem("state-unreadable-after", 29)).toContain("30 s");
    expect(durationProblem("state-unreadable-after", 901)).toContain("15 min");
    expect(durationProblems(state, { "state-unreadable-after": "30s" })["state-unreadable-after"]).toContain("read timeout");
    expect(durationProblems(state, { "state-read-timeout": "2m", "state-unreadable-after": "1m" })["state-read-timeout"]).toContain("unreadable");
    expect(durationProblems(state, { "state-read-timeout": null, "state-unreadable-after": "30s" })).toEqual({});
    expect(durationProblems(state, { "state-read-timeout": "2m" })).toEqual({});
  });

  it("flags the edited durations that the server would refuse, using the other edits", () => {
    const all = [{ ...dur("session-idle-timeout", "30m0s"), source: "web" as const }, dur("session-absolute-timeout", "12h0m0s"), dur("exec-idle-timeout", "15m0s")];
    expect(durationProblems(all, {})).toEqual({});
    expect(Object.keys(durationProblems(all, { "session-idle-timeout": "5s", "exec-idle-timeout": "25h0m0s" }))).toEqual(["session-idle-timeout", "exec-idle-timeout"]);
    // idle against the edited absolute value
    expect(durationProblems(all, { "session-absolute-timeout": "10m0s" })["session-absolute-timeout"]).toContain("idle");
    expect(durationProblems(all, { "session-absolute-timeout": "2h0m0s" })).toEqual({});
    expect(durationProblems(all, { "session-idle-timeout": "2h0m0s", "session-absolute-timeout": "1h0m0s" })["session-idle-timeout"]).toContain("absolute");
    // an idle timeout left at its default follows a lowered absolute one (the server does the same)
    const dflt = [dur("session-idle-timeout", "12h0m0s"), dur("session-absolute-timeout", "12h0m0s")];
    expect(durationProblems(dflt, { "session-absolute-timeout": "4h0m0s" })).toEqual({});
    expect(durationProblems(dflt, { "session-absolute-timeout": "13h0m0s" })["session-absolute-timeout"]).toContain("12 h");
    // a reset has no value to check
    expect(durationProblems(all, { "session-idle-timeout": null })).toEqual({});
  });
});

describe("lists with known values", () => {
  it("offers the allowlist, the defaults and the users' groups once each", () => {
    expect(groupOptions(["k9w:super-admin", "dev"], ["k9w:viewer", "k9w:super-admin"], ["dev", "ops"])).toEqual(["dev", "k9w:super-admin", "k9w:viewer", "ops"]);
  });

  it("toggles an option, keeps the required ones and the order of the options", () => {
    const opts = ["dev", "k9w:super-admin", "k9w:viewer"];
    expect(toggleOption(opts, ["k9w:super-admin"], "k9w:viewer", ["k9w:super-admin"])).toEqual(["k9w:super-admin", "k9w:viewer"]);
    expect(toggleOption(opts, ["k9w:super-admin", "k9w:viewer"], "k9w:viewer", ["k9w:super-admin"])).toEqual(["k9w:super-admin"]);
    expect(toggleOption(opts, ["k9w:super-admin"], "k9w:super-admin", ["k9w:super-admin"])).toEqual(["k9w:super-admin"]);
    expect(toggleOption(opts, [], "dev", ["k9w:super-admin"])).toEqual(["dev", "k9w:super-admin"]);
  });
});

describe("trusted-proxies entries", () => {
  it("accepts IPs and CIDRs as the server does", () => {
    for (const ok of ["10.0.0.0/8", "192.168.1.1", "172.16.0.0/12", "::1", "fd00::/8", "2001:db8::1", "::ffff:10.0.0.1"]) expect(cidrProblem(ok)).toBe("");
    expect(cidrListProblem("10.1.2.0/24, 10.9.0.0/16")).toBe("");
    expect(cidrListProblem("")).toBe("");
  });
  it("explains what is wrong", () => {
    expect(cidrProblem("10.0.0/8")).toBe("not an IP address or CIDR");
    expect(cidrProblem("300.1.1.1")).toBe("not an IP address or CIDR");
    expect(cidrProblem("10.0.0.0/33")).toContain("0-32");
    expect(cidrProblem("fd00::/129")).toContain("0-128");
    expect(cidrProblem("10.0.0.0/0")).toContain("defeats the purpose");
    expect(cidrProblem("10.0.0.0/8/8")).toBe("not an IP address or CIDR");
    expect(cidrProblem("example.com")).toBe("not an IP address or CIDR");
    expect(cidrListProblem("10.0.0.0/8, nope")).toBe('"nope": not an IP address or CIDR');
  });
});

describe("the unsaved-changes dialog", () => {
  it("names the section and counts", () => {
    expect(unsavedTitle("Security", 3)).toBe("Unsaved changes in Security: 3 changes");
    expect(unsavedTitle("Server", 1)).toBe("Unsaved changes in Server: 1 change");
  });
});

describe("router leave guard", () => {
  function setup() {
    const entries: { url: string; state: unknown }[] = [{ url: "", state: null }];
    let i = 0;
    const h: HistoryLike = {
      get state() {
        return entries[i]!.state;
      },
      pushState: (s, _u, url) => {
        entries.splice(i + 1);
        entries.push({ url, state: s });
        i++;
      },
      replaceState: (s, _u, url) => {
        entries[i] = { url, state: s };
      },
      back: () => h.go(-1),
      go: (d) => {
        i = Math.max(0, Math.min(entries.length - 1, i + d));
        const e = entries[i]!;
        const [p, q] = e.url.split("?");
        r.sync(p!, q ? "?" + q : "", e.state);
      },
    };
    const r = createRouter(h, "/ns/_/admin/security");
    return { r, h, url: () => entries[i]!.url, count: () => entries.length };
  }
  const users = { ns: "_", resource: "admin", name: "users" };
  const server = { ns: "_", resource: "admin", name: "server" };

  it("lets everything through without a guard, and after it is removed", () => {
    const { r } = setup();
    const off = r.setGuard(() => false);
    off();
    r.navigate(users);
    expect(r.route().name).toBe("users");
  });

  it("leave() runs at once without a guard, and waits for it otherwise (sign out)", () => {
    const { r } = setup();
    let runs = 0;
    r.leave(() => runs++);
    expect(runs).toBe(1);
    let go: (() => void) | undefined;
    const off = r.setGuard((_to, proceed) => ((go = proceed), false));
    r.leave(() => runs++);
    expect(runs).toBe(1);
    go!();
    expect(runs).toBe(2);
    off();
    r.setGuard(() => true);
    r.leave(() => runs++);
    expect(runs).toBe(3);
  });

  it("blocks navigate until proceed is called, then makes the same move", () => {
    const { r, url } = setup();
    const asked: string[] = [];
    let go: (() => void) | undefined;
    r.setGuard((to, proceed) => {
      asked.push(to.name!);
      go = proceed;
      return false;
    });
    r.navigate(server, { replace: true });
    expect(r.route().name).toBe("security");
    expect(url()).toBe("/ns/_/admin/security");
    expect(asked).toEqual(["server"]);
    go!();
    expect(r.route().name).toBe("server");
    expect(url()).toBe("/ns/_/admin/server");
  });

  it("a guard that says yes lets it through; the same route is not asked", () => {
    const { r } = setup();
    let asked = 0;
    const g: LeaveGuard = () => (asked++, true);
    r.setGuard(g);
    r.navigate({ ns: "_", resource: "admin", name: "security" }, { replace: true });
    expect(asked).toBe(0);
    r.navigate(users);
    expect(asked).toBe(1);
    expect(r.route().name).toBe("users");
  });

  it("guards Esc: a child entry goes back with history, a top entry is replaced", () => {
    const { r, url } = setup();
    r.navigate({ ns: "default", resource: "pods" });
    r.navigate({ ns: "_", resource: "admin", name: "security" }, { child: true });
    let go: (() => void) | undefined;
    r.setGuard((_to, proceed) => ((go = proceed), false));
    expect(r.back()).toBe(true);
    expect(r.route().name).toBe("security");
    expect(url()).toBe("/ns/_/admin/security");
    go!();
    expect(r.route()).toEqual({ ns: "default", resource: "pods" });
    expect(url()).toBe("/ns/default/pods");
  });

  it("browser back that is refused puts the page back; proceed then lands on the target", () => {
    const { r, h, url, count } = setup();
    r.navigate(users);
    r.navigate({ ns: "_", resource: "admin", name: "security" });
    let go: (() => void) | undefined;
    r.setGuard((_to, proceed) => ((go = proceed), false));
    const before = count();
    h.back();
    expect(r.route().name).toBe("security");
    expect(url()).toBe("/ns/_/admin/security");
    expect(count()).toBe(before); // the page was pushed back over the entry the browser moved to
    go!();
    expect(r.route().name).toBe("users");
    expect(url()).toBe("/ns/_/admin/users");
  });

  it("settingsErrorText formats all remaining error codes and fallbacks", async () => {
    const { settingsErrorText } = await import("./adminSettings");
    const { ApiError } = await import("./api");
    expect(settingsErrorText(new ApiError(403, "stepup_required", "x"))).toContain("two-factor");
    expect(settingsErrorText(new ApiError(403, "admin_required", "x"))).toContain("k9w:super-admin");
    expect(settingsErrorText(new ApiError(400, "unknown_setting", "foo"))).toContain("foo");
    expect(settingsErrorText(new ApiError(400, "nothing_pending", "x"))).toContain("nothing to confirm");
    expect(settingsErrorText(new ApiError(400, "confirm_expired", "x"))).toContain("passed");
    expect(settingsErrorText(new ApiError(400, "endpoint_refused", "bad"))).toContain("bad");
    expect(settingsErrorText(new ApiError(400, "backup_credentials", "missing"))).toContain("missing");
    expect(settingsErrorText(new ApiError(403, "cluster_admin_required", "need ca"))).toBe("need ca");
    expect(settingsErrorText(new ApiError(500, "other", "boom"))).toBe("500 boom");
    expect(settingsErrorText(new ApiError(0, "network", "offline"))).toBe("offline");
    expect(settingsErrorText(new ApiError(409, "settings_managed", "backup.objectStorage is managed"))).toContain("backup.objectStorage");
    expect(settingsErrorText("plain string")).toBe("plain string");
    expect(settingsErrorText(new Error("err msg"))).toBe("err msg");

    const { humanDuration, durationProblem, durationProblems, cidrProblem } = await import("./adminSettings");
    expect(humanDuration(1.5)).toBe("1.5 s");
    expect(durationProblem("session-absolute-timeout", 30)).toContain("at least 1 min");
    expect(
      durationProblems(
        [{ key: "session-idle-timeout", section: "sessions", label: "Idle", kind: "duration", value: "30m", default: "30m", source: "file", description: "", help: "", restart: false } as any],
        { "session-idle-timeout": "2m" },
      ),
    ).toEqual({});
    expect(cidrProblem("::ffff:192.0.2.128/128")).toBe("");
    expect(cidrProblem("::ffff:999.0.2.128")).toContain("not an IP");
    expect(cidrProblem("1:2:3:4:5:6:7:8")).toBe("");
    expect(cidrProblem("gggg::1")).toContain("not an IP");
    expect(cidrProblem("12345::1")).toContain("not an IP");

    const { sameValue, changes, showValue } = await import("./adminSettings");
    expect(sameValue("duration", "bad", "30s")).toBe(false);
    expect(
      durationProblems(
        [{ key: "session-idle-timeout", section: "sessions", label: "Idle", kind: "duration", value: "30m", default: "30m", source: "file", description: "", help: "", restart: false } as any],
        { "session-idle-timeout": "not-a-dur" },
      ),
    ).toEqual({});
    const secretSet = { key: "k1", section: "backup", label: "K1", kind: "secret", value: "", set: true, default: "", source: "web", confirm: false } as any;
    const secretUnset = { key: "k2", section: "backup", label: "K2", kind: "secret", value: "", set: false, default: "", source: "default", confirm: false } as any;
    expect(changes([secretSet, secretUnset], { k1: null, k2: "abc" })).toEqual([
      { key: "k1", kind: "secret", from: "set", to: null, confirm: false },
      { key: "k2", kind: "secret", from: "", to: "abc", confirm: false },
    ]);
    expect(showValue("secret", "")).toBe("(not set)");
    expect(showValue("secret", "tok")).toBe("••••••••");
    expect(showValue("bool", "false")).toBe("off");

    const { presetSettingFocus, takeSettingFocus } = await import("./adminSettings");
    presetSettingFocus("feature-ai");
    expect(takeSettingFocus()).toBe("feature-ai");
    expect(takeSettingFocus()).toBeNull();
  });

  it("groups and validates the Debug settings section", async () => {
    const {
      debugImageListProblem,
      debugImageRowsProblems,
      debugNamespaceProblem,
      durationProblem,
      groupsOf,
      GROUP_TITLES,
      isSettingVisible,
      normalize,
      parseDebugImages,
      sameValue,
      settingDepth,
      showValue,
      visibleAncestor,
    } = await import("./adminSettings");
    const { MAX_DEBUG_IMAGE_DESC_LEN, MAX_DEBUG_IMAGES, normalizeImageRef } = await import("./imageRef");
    expect(GROUP_TITLES.debug).toBe("Debug");

    const defaultImgs = JSON.stringify([
      { image: "busybox:1.36", description: "basic shell tools" },
      { image: "alpine:3.21", description: "apk package manager" },
    ]);
    const dbgSettings: SettingInfo[] = [
      { key: "feature-exec", group: "features", kind: "bool", value: "true", default: "false", source: "web", confirm: false, help: "" },
      { key: "feature-debug", group: "debug", kind: "bool", value: "false", default: "false", source: "default", confirm: false, help: "" },
      { key: "debug-images", group: "debug", kind: "json-list", value: defaultImgs, default: defaultImgs, source: "default", confirm: false, help: "" },
      { key: "debug-sysadmin-profile", group: "debug", kind: "bool", value: "false", default: "false", source: "default", confirm: false, help: "" },
      { key: "debug-pod-ttl", group: "debug", kind: "duration", value: "1h0m0s", default: "1h0m0s", source: "default", confirm: false, help: "" },
      { key: "listen", group: "network", kind: "string", value: ":8080", default: ":8080", source: "default", confirm: true, help: "" },
    ];
    expect(groupsOf("server", dbgSettings).map((g) => [g.group, g.items.map((i) => i.key)])).toEqual([
      ["features", ["feature-exec"]],
      ["debug", ["feature-debug", "debug-images", "debug-sysadmin-profile", "debug-pod-ttl"]],
      ["network", ["listen"]],
    ]);

    // Nesting depth and parent-driven visibility (including unsaved edits); retired node keys are no longer parented
    expect(settingDepth("feature-debug")).toBe(0);
    expect(settingDepth("debug-images")).toBe(1);
    expect(settingDepth("debug-sysadmin-profile")).toBe(1);
    expect(settingDepth("debug-node-role")).toBe(1);
    expect(settingDepth("debug-pod-ttl")).toBe(1);
    expect(settingDepth("debug-node-enabled")).toBe(0);
    expect(settingDepth("debug-node-namespace")).toBe(0);
    expect(isSettingVisible("feature-debug", dbgSettings, {})).toBe(true);
    expect(isSettingVisible("debug-images", dbgSettings, {})).toBe(false);
    expect(isSettingVisible("debug-sysadmin-profile", dbgSettings, {})).toBe(false);
    expect(isSettingVisible("debug-pod-ttl", dbgSettings, {})).toBe(false);
    expect(visibleAncestor("debug-images", dbgSettings, {})).toBe("feature-debug");

    // Unsaved toggle of feature-debug ON reveals level-1 children
    expect(isSettingVisible("debug-images", dbgSettings, { "feature-debug": "true" })).toBe(true);
    expect(isSettingVisible("debug-sysadmin-profile", dbgSettings, { "feature-debug": "true" })).toBe(true);
    expect(isSettingVisible("debug-pod-ttl", dbgSettings, { "feature-debug": "true" })).toBe(true);
    expect(visibleAncestor("debug-images", dbgSettings, { "feature-debug": "true" })).toBe("debug-images");

    // Master switch off hides children again
    expect(isSettingVisible("debug-pod-ttl", dbgSettings, { "feature-debug": "false" })).toBe(false);

    // Normalisation, order sensitivity, and human summary for json-list
    expect(normalizeImageRef("busybox:1.36")).toBe("docker.io/library/busybox:1.36");
    expect(normalizeImageRef("index.docker.io/library/busybox:1.36")).toBe("docker.io/library/busybox:1.36");
    expect(normalizeImageRef("busybox")).toBe("docker.io/library/busybox:latest");
    expect(parseDebugImages("busybox:1.36, alpine:3.21")).toEqual([
      { image: "busybox:1.36", description: "" },
      { image: "alpine:3.21", description: "" },
    ]);
    const reordered = JSON.stringify([
      { image: "alpine:3.21", description: "apk package manager" },
      { image: "busybox:1.36", description: "basic shell tools" },
    ]);
    expect(sameValue("json-list", defaultImgs, reordered)).toBe(false);
    expect(
      sameValue(
        "json-list",
        defaultImgs,
        JSON.stringify([
          { image: " busybox:1.36 ", description: " basic shell tools " },
          { image: "alpine:3.21", description: "apk package manager" },
        ]),
      ),
    ).toBe(true);
    expect(normalize("json-list", '[{"image":" busybox:1.36 ","description":" tools "}]')).toBe(
      '[{"image":"busybox:1.36","description":"tools"}]',
    );
    expect(showValue("json-list", defaultImgs)).toBe("busybox:1.36 (basic shell tools), alpine:3.21 (apk package manager)");
    expect(showValue("json-list", "[]")).toBe("(empty)");

    // Validation: legacy comma list, JSON list, duplicates (normalised), descriptions, 32-row limit
    expect(debugImageListProblem("busybox:1.36, nicolaka/netshoot:v0.13, alpine:3.21")).toBe("");
    expect(debugImageListProblem(defaultImgs)).toBe("");
    expect(debugImageListProblem("busybox:1.36, bad image")).toContain("spaces");
    expect(debugImageListProblem("UPPER/img:1")).toContain("invalid image reference");
    expect(
      debugImageListProblem(
        JSON.stringify([
          { image: "busybox:1.36", description: "a" },
          { image: "docker.io/library/busybox:1.36", description: "b" },
        ]),
      ),
    ).toContain("duplicate image");
    expect(
      debugImageListProblem(JSON.stringify([{ image: "busybox:1.36", description: "x".repeat(MAX_DEBUG_IMAGE_DESC_LEN + 1) }])),
    ).toContain("at most 80");
    expect(
      debugImageListProblem(JSON.stringify([{ image: "busybox:1.36", description: "bad\nline" }])),
    ).toContain("printable");
    const over33 = Array.from({ length: MAX_DEBUG_IMAGES + 1 }, (_, i) => ({ image: `reg.local/img:${i}`, description: "" }));
    expect(debugImageRowsProblems(over33).list).toContain("at most 32");

    expect(debugNamespaceProblem("default")).toBe("");
    expect(debugNamespaceProblem("")).toContain("required");
    expect(debugNamespaceProblem("Bad_NS")).toContain("lowercase");
    expect(durationProblem("debug-pod-ttl", 0)).toBe("between 5 min and 24 h");
    expect(durationProblem("debug-pod-ttl", 299)).toBe("between 5 min and 24 h");
    expect(durationProblem("debug-pod-ttl", 300)).toBe("");
    expect(durationProblem("debug-pod-ttl", 3600)).toBe("");
    expect(durationProblem("debug-pod-ttl", 86400)).toBe("");
    expect(durationProblem("debug-pod-ttl", 86401)).toBe("between 5 min and 24 h");
  });
});


describe("a debug image list that is not valid JSON", () => {
  it("reads as no images rather than as one image per comma", async () => {
    const { parseDebugImages, showValue } = await import("./adminSettings");
    expect(parseDebugImages('[{"image": "busybox"')).toEqual([]);
    expect(showValue("json-list", "[{bad}]")).toBe("(empty)");
  });
});
