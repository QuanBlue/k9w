import { describe, expect, it } from "vitest";
import { completions, parseCommand } from "./command";
import { crumbsFor } from "./crumbs";
import { actionFor, bindingsFor, type KeyCtx } from "./keys";
import { clusterRoleText, parseSection, PROFILE_RES, profileRoute, profileSpec, SECTIONS, sectionsFor, securityBlockFor, stepSection } from "./profile";
import { Registry } from "./resources";
import { formatRoute, parseRoute } from "./router";
import { DISCOVERY } from "./test/fixtures";

const reg = new Registry(DISCOVERY);

describe("profile routes and sections", () => {
  it("parses /ns/_/k9w-profile/<section> and formats routes", () => {
    expect(parseRoute("/ns/_/k9w-profile/security")).toEqual({ ns: "_", resource: PROFILE_RES, name: "security" });
    expect(formatRoute(profileRoute("telegram"))).toBe("/ns/_/k9w-profile/telegram");
  });

  it("maps a route to a section, redirect, error or null", () => {
    for (const s of ["overview", "security", "telegram", "preferences", "ai", "activity", "stats"] as const) {
      expect(profileSpec(profileRoute(s))).toEqual({ kind: "profile", section: s });
    }
    expect(profileSpec({ ns: "_", resource: PROFILE_RES })).toEqual({ kind: "redirect", route: profileRoute("overview") });
    expect(profileSpec({ ns: "_", resource: PROFILE_RES }, "preferences")).toEqual({ kind: "redirect", route: profileRoute("preferences") });
    expect(profileSpec({ ns: "_", resource: PROFILE_RES, name: "nope" })).toMatchObject({
      kind: "error",
      message: expect.stringContaining('unknown profile section "nope"'),
    });
    expect(profileSpec({ ns: "_", resource: PROFILE_RES, name: "security", view: "yaml" })).toMatchObject({
      kind: "error",
      message: expect.stringContaining("no yaml view"),
    });
    expect(profileSpec({ ns: "default", resource: PROFILE_RES })).toBeNull();
    expect(profileSpec({ ns: "_", resource: "pods" })).toBeNull();
  });

  it("filters sections by local mode and AI feature", () => {
    expect(sectionsFor({ local: true, ai: true }).map((s) => s.id)).toEqual(["overview", "security", "telegram", "preferences", "ai", "activity", "stats"]);
    expect(sectionsFor({ local: true, ai: false }).map((s) => s.id)).toEqual(["overview", "security", "telegram", "preferences", "activity", "stats"]);
    expect(sectionsFor({ local: false, ai: true }).map((s) => s.id)).toEqual(["preferences"]);
    expect(sectionsFor({ local: false, ai: false }).map((s) => s.id)).toEqual(["preferences"]);
  });

  it("knows section aliases, security focus blocks, and steps between sections", () => {
    expect(parseSection(undefined)).toBeNull();
    expect(parseSection("x")).toBeNull();
    expect(parseSection("Overview")).toBe("overview");
    expect(parseSection("account")).toBe("overview");
    expect(parseSection("passkeys")).toBe("security");
    expect(parseSection("sessions")).toBe("security");
    expect(parseSection("passwd")).toBe("security");
    expect(parseSection("tg")).toBe("telegram");
    expect(parseSection("prefs")).toBe("preferences");
    expect(parseSection("theme")).toBe("preferences");
    expect(parseSection("assistant")).toBe("ai");
    expect(parseSection("activity")).toBe("activity");
    expect(parseSection("log")).toBe("activity");
    expect(parseSection("history")).toBe("activity");
    expect(parseSection("stats")).toBe("stats");
    expect(parseSection("statistics")).toBe("stats");
    expect(parseSection("mystats")).toBe("stats");

    expect(securityBlockFor("authenticator")).toBe("authenticator");
    expect(securityBlockFor("totp")).toBe("authenticator");
    expect(securityBlockFor("2fa")).toBe("authenticator");
    expect(securityBlockFor("recovery")).toBe("recovery");
    expect(securityBlockFor("codes")).toBe("recovery");
    expect(securityBlockFor("passkeys")).toBe("passkeys");
    expect(securityBlockFor("Passkey")).toBe("passkeys");
    expect(securityBlockFor("sessions")).toBe("sessions");
    expect(securityBlockFor("session")).toBe("sessions");
    expect(securityBlockFor("security")).toBeUndefined();
    expect(securityBlockFor(undefined)).toBeUndefined();

    expect(SECTIONS.map((s) => s.id)).toEqual(["overview", "security", "telegram", "preferences", "ai", "activity", "stats"]);
    expect(stepSection("overview", -1)).toBe("overview");
    expect(stepSection("overview", 1)).toBe("security");
    expect(stepSection("security", 1)).toBe("telegram");
    expect(stepSection("telegram", 1)).toBe("preferences");
    expect(stepSection("preferences", 1)).toBe("ai");
    expect(stepSection("ai", 1)).toBe("activity");
    expect(stepSection("activity", 1)).toBe("stats");
    expect(stepSection("stats", 1)).toBe("stats");
    expect(stepSection("preferences", 1, sectionsFor({ local: true, ai: false }))).toBe("activity");
  });

  it("formats cluster roles reusing access.ts role helpers", () => {
    expect(clusterRoleText({})).toBe("—");
    expect(clusterRoleText({ role: "viewer" })).toBe("viewer");
    expect(clusterRoleText({ role: "admin", all: true, namespaces: [] })).toBe("admin");
    expect(clusterRoleText({ role: "cluster-admin", all: true })).toBe("k9w cluster admin");
    expect(clusterRoleText({ role: "viewer", all: false, namespaces: ["team-b", "team-a"] })).toBe("viewer in team-a, team-b");
    expect(clusterRoleText({ role: "editor", all: true, namespaces: ["team-a"] })).toBe("editor (all namespaces); editor in team-a");
  });

  it("builds profile breadcrumbs", () => {
    expect(crumbsFor({ route: profileRoute("security"), stack: [] }).map((c) => c.label)).toEqual(["profile", "security"]);
    expect(crumbsFor({ route: profileRoute("activity"), stack: [] }).map((c) => c.label)).toEqual(["profile", "activity"]);
    expect(crumbsFor({ route: { ns: "_", resource: PROFILE_RES }, stack: [] }).map((c) => c.label)).toEqual(["profile"]);
  });
});

describe("profile commands", () => {
  it.each([
    ["profile", { kind: "profile", section: "overview" }],
    ["me", { kind: "profile", section: "overview" }],
    ["profile security", { kind: "profile", section: "security" }],
    ["me prefs", { kind: "profile", section: "preferences" }],
    ["profile tg", { kind: "profile", section: "telegram" }],
    ["profile passkeys", { kind: "profile", section: "security", block: "passkeys" }],
    ["me sessions", { kind: "profile", section: "security", block: "sessions" }],
    ["profile ai", { kind: "profile", section: "ai" }],
    ["profile activity", { kind: "profile", section: "activity" }],
    ["profile stats", { kind: "profile", section: "stats" }],
    ["me statistics", { kind: "profile", section: "stats" }],
    ["activity", { kind: "activity" }],
  ])("%j -> %j", (input, want) => {
    expect(parseCommand(input, reg)).toEqual(want);
  });

  it("refuses unknown profile sections and extra args", () => {
    expect(parseCommand("profile nope", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("usage: :profile") });
    expect(parseCommand("me overview extra", reg)?.kind).toBe("error");
    expect(parseCommand("activity extra", reg)?.kind).toBe("error");
  });

  it("completes :profile, :me, :activity and section names", () => {
    expect(completions("pro", reg, [])).toContain("profile");
    expect(completions("act", reg, [])).toContain("activity");
    expect(completions("profile ", reg, [])).toEqual(["profile overview", "profile security", "profile telegram", "profile preferences", "profile activity", "profile stats"]);
    expect(completions("profile ", reg, [], { ai: true })).toContain("profile ai");
    expect(completions("me s", reg, [])).toEqual(["me security", "me stats"]);
  });
});

describe("profile keys", () => {
  const side: KeyCtx[] = ["global", "nav", "profile", "profileSide"];
  const content: KeyCtx[] = ["global", "nav", "profile"];
  const ev = (key: string) => ({ key, ctrlKey: false, metaKey: false, altKey: false, target: { tagName: "DIV" } as unknown as EventTarget });

  it.each([
    ["side", side],
    ["content", content],
  ])("binds each key at most once in %s", (_n, ctxs) => {
    const all = bindingsFor(ctxs).flatMap((b) => b.keys);
    expect(new Set(all).size).toBe(all.length);
  });

  it("maps 1-7, Tab, Escape, and Enter only in profileSide", () => {
    for (const k of ["1", "2", "3", "4", "5", "6", "7"]) expect(actionFor(ev(k), content)).toBe("profileSection");
    expect(actionFor(ev("8"), content)).toBeNull();
    expect(actionFor(ev("Tab"), side)).toBe("profileFocus");
    expect(actionFor(ev("Tab"), content)).toBe("profileFocus");
    expect(actionFor(ev("Escape"), side)).toBe("escape");
    expect(actionFor(ev("Escape"), content)).toBe("escape");
    expect(actionFor(ev("Enter"), side)).toBe("select");
    // Enter in content stays free for native buttons and checkboxes
    expect(actionFor(ev("Enter"), content)).toBeNull();
  });
});
