import { describe, expect, it } from "vitest";
import { adminRoute, adminSpec, parseSection, SECTIONS, sectionsFor, stepSection } from "./admin";
import { AUDIT_COLS, auditQueryString, auditRows, auditReadsNote, auditSourceNote, cycle, eventKey, mergeHead, outcomeClass, shortTime } from "./adminAudit";
import { changes, groupsOf, isGroupAction, isReadOnly, MANAGED_GROUPS_TEXT, MANAGED_SETTINGS_TEXT, movedTo, needsConfirm, normalize, putValues, secondsUntil, settingsErrorText, showValue, valueProblem, withEdit, withoutEdit } from "./adminSettings";
import { ApiError, type AuditEvent, type SettingInfo } from "./api";
import { completions, parseCommand } from "./command";
import { crumbsFor } from "./crumbs";
import { actionFor, bindingsFor, type KeyCtx } from "./keys";
import { Registry } from "./resources";
import { formatRoute, parseRoute } from "./router";
import { DISCOVERY } from "./test/fixtures";

const reg = new Registry(DISCOVERY);

describe("admin routes", () => {
  it("parses /ns/_/admin/<section>", () => {
    expect(parseRoute("/ns/_/admin/audit")).toEqual({ ns: "_", resource: "admin", name: "audit" });
    expect(formatRoute(adminRoute("security"))).toBe("/ns/_/admin/security");
  });
  it("maps a route to a section, a redirect or an error", () => {
    for (const s of ["users", "audit", "security", "server", "ai", "stats"] as const) expect(adminSpec(adminRoute(s))).toEqual({ kind: "admin", section: s });
    expect(adminSpec({ ns: "_", resource: "admin" })).toEqual({ kind: "redirect", route: adminRoute("users") });
    expect(adminSpec({ ns: "_", resource: "users" })).toEqual({ kind: "redirect", route: adminRoute("users") });
    expect(adminSpec({ ns: "_", resource: "admin", name: "nope" })).toMatchObject({ kind: "error", message: expect.stringContaining("unknown admin section") });
    expect(adminSpec({ ns: "_", resource: "admin", name: "audit", view: "yaml" })?.kind).toBe("error");
    expect(adminSpec({ ns: "default", resource: "pods" })).toBeNull();
    expect(adminSpec({ ns: "default", resource: "admin" })).toBeNull();
    expect(adminSpec({ ns: "_", resource: "nodes" })).toBeNull();
    expect(parseSection(undefined)).toBeNull();
    expect(sectionsFor(true).map((s) => s.id)).toContain("security");
    expect(sectionsFor(false).map((s) => s.id)).toEqual(["users", "clusters", "stats", "audit"]);
  });
  it("knows the section aliases and steps between sections", () => {
    expect(parseSection("settings")).toBe("security");
    expect(parseSection("Accounts")).toBe("users");
    expect(parseSection("x")).toBeNull();
    expect(stepSection("users", -1)).toBe("users");
    expect(stepSection("users", 1)).toBe("clusters");
    expect(stepSection("clusters", 1)).toBe("security");
    expect(stepSection("server", 1)).toBe("ai");
    expect(stepSection("ai", 1)).toBe("backup");
    expect(parseSection("Clusters")).toBe("clusters");
    expect(parseSection("statistics")).toBe("stats");
    expect(stepSection("backup", 1)).toBe("stats");
    expect(stepSection("stats", 1)).toBe("audit");
    expect(stepSection("audit", 1)).toBe("audit");
    // Sections in order, which are also the number keys 1 to 8.
    expect(SECTIONS.map((s) => s.id)).toEqual(["users", "clusters", "security", "server", "ai", "backup", "stats", "audit"]);
    expect(SECTIONS.map((s) => s.title)).toEqual(["Users", "Clusters", "Security", "Server", "AI", "Backup", "Statistics", "Audit log"]);
    expect(parseSection("backups")).toBe("backup");
  });
  it("has a crumb for the section", () => {
    const loc = { route: adminRoute("audit"), stack: [] };
    expect(crumbsFor(loc).map((c) => c.label)).toEqual(["admin", "audit"]);
  });
});

describe("admin commands", () => {
  it.each([
    ["admin", "users"],
    ["admin audit", "audit"],
    ["admin settings", "security"],
    ["admin server", "server"],
    ["users", "users"],
    ["accounts", "users"],
    ["audit", "audit"],
    ["settings", "security"],
    ["stats", "stats"],
    ["statistics", "stats"],
    ["admin stats", "stats"],
  ])("%j opens %s", (input, section) => {
    expect(parseCommand(input, reg)).toEqual({ kind: "admin", section });
  });
  it("refuses an unknown section", () => {
    expect(parseCommand("admin nope", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("usage: :admin") });
    expect(parseCommand("admin audit users", reg)?.kind).toBe("error");
  });
  it("completes the commands and the sections", () => {
    expect(completions("aud", reg, [])).toContain("audit");
    expect(completions("admin s", reg, [])).toEqual(["admin security", "admin server", "admin stats"]);
  });
});

describe("admin keys", () => {
  const side: KeyCtx[] = ["global", "nav", "admin", "adminSide"];
  const views: Record<string, KeyCtx[]> = {
    side,
    users: ["global", "nav", "table", "users", "admin"],
    audit: ["global", "nav", "table", "audit", "admin"],
    settings: ["global", "nav", "settings", "admin"],
    ai: ["global", "nav", "aiadmin", "admin"],
    stats: ["global", "nav", "stats", "admin"],
  };
  const ev = (key: string) => ({ key, ctrlKey: false, metaKey: false, altKey: false, target: { tagName: "DIV" } as unknown as EventTarget });
  it.each(Object.entries(views))("binds each key at most once in %s", (_n, ctxs) => {
    const all = bindingsFor(ctxs).flatMap((b) => b.keys);
    expect(new Set(all).size).toBe(all.length);
  });
  it("1-8 jump, Tab switches focus, the section keys work", () => {
    for (const k of ["1", "2", "3", "4", "5", "6"]) expect(actionFor(ev(k), views.audit)).toBe("adminSection");
    expect(actionFor(ev("7"), views.audit)).toBe("adminSection");
    expect(actionFor(ev("8"), views.audit)).toBe("adminSection");
    expect(actionFor(ev("9"), views.audit)).toBeNull();
    expect(actionFor(ev("0"), views.audit)).toBeNull();
    expect(actionFor(ev("Tab"), views.side)).toBe("adminFocus");
    expect(actionFor(ev("j"), views.side)).toBe("down");
    expect(actionFor(ev("Enter"), views.side)).toBe("select");
    expect(actionFor(ev("w"), views.stats)).toBe("statsWeek");
    expect(actionFor(ev("d"), views.stats)).toBe("statsDay");
    expect(actionFor(ev("u"), views.audit)).toBe("auditUser");
    expect(actionFor(ev("m"), views.audit)).toBe("auditMore");
    expect(actionFor(ev("a"), views.users)).toBe("userAdd");
    expect(actionFor(ev(" "), views.settings)).toBe("settingEdit");
    expect(actionFor(ev("s"), views.settings)).toBe("settingSave");
  });
});

const ev = (o: Partial<AuditEvent>): AuditEvent => ({
  time: "2026-11-29T10:00:00.123456789Z",
  user: "alice",
  sourceIP: "10.0.0.1",
  action: "delete",
  resource: "pods",
  namespace: "default",
  name: "web-0",
  outcome: "success",
  ...o,
});

describe("audit rows", () => {
  it("makes one row per event in the server's order", () => {
    const rows = auditRows([ev({}), ev({ user: "bob", outcome: "denied", namespace: undefined })]);
    expect(rows.map((r) => r.name)).toEqual(["0", "1"]);
    expect(AUDIT_COLS.map((c) => c.name).slice(0, 7)).toEqual(["TIME", "USER", "ACTION", "RESOURCE", "NAMESPACE", "NAME", "OUTCOME"]);
    expect(rows[1]!.cells.slice(1)).toEqual(["bob", "delete", "pods", "", "web-0", "denied", "10.0.0.1", ""]);
    expect(rows[0]!.cells[0]).toMatch(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$/);
  });
  it("shows local full timestamps, and bad ones as they are", () => {
    expect(shortTime("not a time")).toBe("not a time");
    const d = new Date(2026, 10, 5, 7, 8, 9);
    expect(shortTime(d.toISOString())).toBe("2026-11-05 07:08:09");
  });
  it("colours the outcome", () => {
    expect(outcomeClass("success")).toBe("oc-ok");
    expect(outcomeClass("denied")).toBe("oc-err");
    expect(outcomeClass("failure")).toBe("oc-err");
    expect(outcomeClass("unknown")).toBe("oc-warn");
    expect(outcomeClass("whatever")).toBe("oc-warn");
  });
  it("builds the query from the filters that are set", () => {
    expect(auditQueryString({})).toBe("limit=200");
    expect(auditQueryString({ user: "alice", action: "", outcome: "denied", q: "a b", before: "2026-11-29T10:00:00Z", limit: 50 })).toBe(
      "limit=50&before=2026-11-29T10%3A00%3A00Z&user=alice&outcome=denied&q=a+b",
    );
  });
  it("identifies an event across refreshes", () => {
    expect(eventKey(ev({}))).toBe(eventKey(ev({})));
    expect(eventKey(ev({}))).not.toBe(eventKey(ev({ name: "web-1" })));
  });
  it("merges a refreshed first page over the loaded events", () => {
    const at = (s: number) => ev({ time: `2026-11-29T10:00:${String(s).padStart(2, "0")}Z`, name: `n${s}` });
    const loaded = [at(50), at(40), at(30), at(20)];
    // Two new events; the page reaches back to 40: what is older stays.
    const m = mergeHead(loaded, true, [at(59), at(55), at(50), at(40)], true);
    expect(m.events.map((e) => e.name)).toEqual(["n59", "n55", "n50", "n40", "n30", "n20"]);
    expect(m.more).toBe(true);
    // The page is all there is: it replaces everything.
    expect(mergeHead(loaded, true, [at(59), at(50)], false)).toEqual({ events: [at(59), at(50)], more: false });
    // Nothing older was loaded: the page is the result.
    expect(mergeHead([at(50)], false, [at(55), at(50)], true)).toEqual({ events: [at(55), at(50)], more: true });
  });
  it("cycles a picker through all and each option", () => {
    expect(cycle(["a", "b"], "")).toBe("a");
    expect(cycle(["a", "b"], "a")).toBe("b");
    expect(cycle(["a", "b"], "b")).toBe("");
    expect(cycle(["a", "b"], "", -1)).toBe("b");
    expect(cycle([], "")).toBe("");
  });
});

const set = (o: Partial<SettingInfo>): SettingInfo => ({
  key: "read-only",
  group: "features",
  value: "false",
  default: "true",
  source: "web",
  confirm: false,
  kind: "bool",
  help: "",
  ...o,
});

describe("settings edits", () => {
  const all = [
    set({}),
    set({ key: "session-idle-timeout", group: "sessions", kind: "duration", value: "30m0s", source: "default" }),
    set({ key: "groups", group: "access", kind: "list", value: "k9w:super-admin,k9w:viewer" }),
    set({ key: "listen", group: "network", kind: "string", value: ":8080", source: "flag", confirm: true }),
  ];

  it("normalizes values for comparison and sending", () => {
    expect(normalize("list", " a , b,, c ")).toBe("a,b,c");
    expect(normalize("bool", "True")).toBe("true");
    expect(normalize("bool", "no")).toBe("false");
    expect(normalize("duration", " 1h ")).toBe("1h");
  });

  it("is not a change when the text normalizes to the current value", () => {
    let e = withEdit({}, all[2]!, "k9w:super-admin, k9w:viewer,");
    expect(changes(all, e)).toEqual([]);
    e = withEdit(e, all[2]!, "k9w:super-admin, k9w:viewer, dev");
    expect(changes(all, e)).toEqual([{ key: "groups", kind: "list", from: "k9w:super-admin,k9w:viewer", to: "k9w:super-admin,k9w:viewer,dev", confirm: false }]);
  });

  it("lists changes in the order of the settings, with the body to send", () => {
    let e = withEdit({}, all[3]!, ":9090");
    e = withEdit(e, all[0]!, "true");
    e = withEdit(e, all[1]!, "45m");
    const cs = changes(all, e);
    expect(cs.map((c) => c.key)).toEqual(["read-only", "session-idle-timeout", "listen"]);
    expect(putValues(cs)).toEqual({ "read-only": "true", "session-idle-timeout": "45m", listen: ":9090" });
    expect(needsConfirm(cs)).toBe(true);
    expect(needsConfirm(cs.filter((c) => !c.confirm))).toBe(false);
  });

  it("resets only a web value", () => {
    const e = withEdit({}, all[0]!, null);
    expect(changes(all, e)).toEqual([{ key: "read-only", kind: "bool", from: "false", to: null, confirm: false }]);
    expect(putValues(changes(all, e))).toEqual({ "read-only": null });
    expect(withEdit({}, all[3]!, null)).toEqual({}); // from a flag: nothing to remove
    expect(changes(all, { listen: null })).toEqual([]);
    expect(withoutEdit(e, "read-only")).toEqual({});
  });

  it("ignores edits of keys the server does not list", () => {
    expect(changes(all, { gone: "x" })).toEqual([]);
  });

  it("splits the settings into the sections", () => {
    expect(groupsOf("security", all).map((g) => [g.group, g.items.map((s) => s.key)])).toEqual([
      ["sessions", ["session-idle-timeout"]],
      ["access", ["groups"]],
    ]);
    expect(groupsOf("server", all).map((g) => g.group)).toEqual(["features", "network"]);
    // The primary cluster's connection is edited in Admin > Clusters, not listed here.
    const kc = set({ key: "kubeconfig", group: "network", kind: "string" });
    expect(groupsOf("server", [...all, kc, set({ key: "context", group: "network", kind: "string" })]).flatMap((g) => g.items.map((s) => s.key))).toEqual(["read-only", "listen"]);
  });

  it("describes values, durations, deadlines and origins", () => {
    expect(showValue("bool", "true")).toBe("on");
    expect(showValue("string", "")).toBe("(empty)");
    expect(valueProblem(all[1]!, "1h30m")).toBe("");
    expect(valueProblem(all[1]!, "soon")).not.toBe("");
    expect(valueProblem(all[3]!, "anything")).toBe("");
    // A setting with a fixed set of values: anything outside it is a problem, and so is a blank.
    const level = set({ key: "log-level", kind: "string", value: "info", options: ["debug", "info", "warn", "error"] });
    expect(valueProblem(level, "debug")).toBe("");
    expect(valueProblem(level, "loud")).toBe("one of debug, info, warn, error");
    expect(valueProblem(level, "")).not.toBe("");
    expect(secondsUntil(10_500, 9_000)).toBe(2);
    expect(secondsUntil(1000, 9_000)).toBe(0);
    expect(movedTo("https://k9w.example.com/", "https://k9w.example.com")).toBe(false);
    expect(movedTo("https://k9w.example.com/k9w/", "https://k9w.example.com", "/k9w")).toBe(false);
    expect(movedTo("https://k9w.example.com/k9w", "https://k9w.example.com", "/k9w")).toBe(false);
    expect(movedTo("https://k9w.example.com/k9w/", "https://k9w.example.com", "")).toBe(true);
    expect(movedTo("https://k9w.example.com/", "https://k9w.example.com", "/k9w")).toBe(true);
    expect(movedTo("https://k9w.example.com/ops/k9w/", "https://k9w.example.com", "/k9w")).toBe(true);
    expect(movedTo("https://other.example.com", "https://k9w.example.com")).toBe(true);
    expect(movedTo("https://other.example.com/k9w/", "https://k9w.example.com", "/k9w")).toBe(true);
    expect(movedTo(undefined, "https://k9w.example.com")).toBe(false);
    expect(movedTo("::bad", "https://k9w.example.com")).toBe(false);
  });

  it("explains the server's refusals", () => {
    const err = (code: string, message: string) => new ApiError(409, code, message);
    expect(settingsErrorText(err("groups_in_use", "group k9w:ops is still used by: alice, bob"))).toContain("alice, bob");
    expect(settingsErrorText(err("groups_admin", "must contain k9w:super-admin"))).toContain("k9w:super-admin");
    expect(settingsErrorText(new ApiError(400, "invalid_setting", "--session-idle-timeout: bad"))).toContain("--session-idle-timeout");
    expect(settingsErrorText(new ApiError(400, "cluster_unreachable", "timeout"))).toContain("timeout");
    expect(settingsErrorText(new ApiError(400, "nothing_to_change", "x"))).toContain("nothing to change");
  });

  it("treats the settings of a cluster as read-only", () => {
    expect(isReadOnly({ readOnly: true })).toBe(true);
    expect(isReadOnly({ readOnly: false })).toBe(false);
    expect(isReadOnly({})).toBe(false);
    expect(isReadOnly(null)).toBe(false);
    expect(settingsErrorText(new ApiError(409, "settings_managed", "x"))).toBe(MANAGED_SETTINGS_TEXT);
    expect(settingsErrorText(new ApiError(409, "groups_managed", "x"))).toBe(MANAGED_GROUPS_TEXT);
    expect(MANAGED_SETTINGS_TEXT).toContain("helm upgrade");
    expect(MANAGED_GROUPS_TEXT).toContain("Helm");
  });

  it("knows the keys that manage groups", () => {
    for (const a of ["groupAdd", "groupDelete"]) expect(isGroupAction(a)).toBe(true);
    // The tree is shown in a cluster too (read-only, from the chart's groups): v still switches it.
    for (const a of ["userAdd", "userGroups", "select", "down", "treeToggle", "groupMembers", "memberRemove"]) expect(isGroupAction(a)).toBe(false);
  });
});

describe("audit source note", () => {
  it("explains the pod's memory log, and says nothing for the file", () => {
    expect(auditSourceNote({ source: "file" })).toBeNull();
    expect(auditSourceNote({})).toBeNull();
    expect(auditSourceNote(null)).toBeNull();
    const note = auditSourceNote({ source: "memory", since: "2026-01-02T03:04:05Z" });
    expect(note).toContain("since this pod started");
    expect(note).toContain("kubectl -n <namespace> logs deploy/k9w");
    expect(auditSourceNote({ source: "memory" })).toContain("since this pod started:");
  });

  it("names the audit file of a cluster, and where the whole log goes", () => {
    const one = auditSourceNote({ source: "file", cluster: true });
    expect(one).toContain("Read from the audit file on k9w's volume");
    expect(one).toContain("The full log is the pod's stdout (kubectl -n <namespace> logs deploy/k9w).");
    const hooked = auditSourceNote({ source: "file", cluster: true, webhook: "logs.example.com:8443" });
    expect(hooked).toContain("goes to the webhook at logs.example.com:8443 and to the pod's stdout");
  });

  it("says it shows one replica's recent events when there are several", () => {
    const memory = auditSourceNote({ source: "memory", cluster: true, replica: "k9w-b", replicas: 2, since: "2026-01-02T03:04:05Z" });
    expect(memory).toContain("Recent events of this replica only (k9w-b, 1 of 2)");
    expect(memory).toContain("kept in memory");
    expect(memory).toContain("logs -l app.kubernetes.io/name=k9w --prefix");
    const hooked = auditSourceNote({ source: "memory", cluster: true, replica: "k9w-a", replicas: 3, webhook: "collector:9000" });
    expect(hooked).toContain("goes to the webhook at collector:9000 and to the stdout of the pods");
  });

  it("fills empty strings for optional audit row fields", () => {
    const rows = auditRows([
      { time: "not-a-date", user: "ann", action: "login", resource: "session", outcome: "success" },
      { time: "2026-01-02T03:04:05Z", user: "bob", action: "get", resource: "pods", namespace: "shop", name: "web", outcome: "denied", sourceIP: "10.0.0.1" },
    ]);
    expect(rows[0]!.cells.slice(4)).toEqual(["", "", "success", "", ""]);
    expect(rows[1]!.cells.slice(4)).toEqual(["shop", "web", "denied", "10.0.0.1", ""]);
  });
});

describe("the note on reads", () => {
  it("says where they are, only while they are recorded", () => {
    expect(auditReadsNote(undefined, "logs.example.com")).toBe("");
    expect(auditReadsNote("objects", undefined)).toBe("Reads (object_read) are not in this list: they go to standard output only.");
    expect(auditReadsNote("all", "logs.example.com")).toBe("Reads (object_read) are not in this list: they go to standard output and the webhook only.");
  });
});
