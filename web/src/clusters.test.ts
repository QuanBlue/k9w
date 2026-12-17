import { describe, expect, it } from "vitest";
import type { AdminCluster } from "./api";
import { rowState, stateCols } from "./table/status";
import { alertCell, alertClass, ago, CLUSTER_COLS, clusterBody, clusterRows, emptyForm, errorDetail, errorRecovered, errorText, latencyText, nodesText, pctText, formOf, formProblems, matchClusters, splitFieldError, statusClass, statusLabel, testSummary, labelProblem, lookClass, CLUSTERS_CHANGED, notifyClustersChanged } from "./clusters";

const rowStateOf = (status: string) => rowState(stateCols(CLUSTER_COLS), ["id", "name", "", "server", "auth", "mode", status]);

const primary: AdminCluster = { id: "default", displayName: "kind-k9w", server: "https://127.0.0.1:6443", primary: true, status: "ok", version: "v1.34.0" };
const prod: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://k8s.example.com:6443",
  primary: false,
  status: "unreachable",
  authKind: "token",
  access: [
    { subject: "group", name: "k9w:ops", role: "editor", namespaces: [] },
    { subject: "user", name: "bob", role: "viewer", namespaces: ["team-a"] },
  ],
  rbacStale: true,
  updatedAt: "2026-01-01T00:00:00Z",
};

describe("status label", () => {
  it("shows a pending first check as checking, not unknown", () => {
    expect([statusLabel("unknown"), statusLabel("ok"), statusLabel("unreachable")]).toEqual(["checking…", "ok", "unreachable"]);
  });
});

describe("cluster rows", () => {
  it("lists the primary cluster first, marked, with no groups or age", () => {
    const rows = clusterRows([primary, prod], Date.parse("2026-01-01T02:00:00Z"));
    expect(rows[0]!.cells).toEqual(["default (primary)", "kind-k9w", "", "https://127.0.0.1:6443", "kubeconfig", "impersonation", "ok", "v1.34.0", "-", "-", "-", "-", "admins only", "ok", "-", "-", "-"]);
    expect(rows[1]!.cells).toEqual(["prod", "Production", "", "https://k8s.example.com:6443", "token", "-", "unreachable", "-", "-", "-", "-", "-", "3 entries (1 in namespaces)", "out of date", "-", "2h", "-"]);
    expect(rows.map((r) => r.uid)).toEqual(["default", "prod"]);
  });

  it("formats ALERTS cells and colours from alert summary", () => {
    const base = { cluster: "default", primary: true, enabled: true, enabledSource: "web" as const, deploymentEnabled: false, tokenSet: true, linked: true, open: 0 };
    expect(alertCell(undefined)).toBe("-");
    expect(alertCell({ ...base, enabled: false })).toBe("off");
    expect(alertCell({ ...base, lastError: "timeout" })).toBe("err");
    expect(alertCell({ ...base, lastError: "timeout", open: 2 })).toBe("err");
    expect(alertCell({ ...base, tokenSet: false })).toBe("on (no bot)");
    expect(alertCell({ ...base, tokenSet: false, lastError: "no bot token" })).toBe("on (no bot)");
    expect(alertCell({ ...base, linked: false })).toBe("on (unlinked)");
    expect(alertCell({ ...base, open: 3 })).toBe("on");
    expect(alertCell(base)).toBe("on");
    expect([alertClass("on"), alertClass("off"), alertClass("err"), alertClass("on (no bot)"), alertClass("on (unlinked)"), alertClass("-"), alertClass("other")]).toEqual([
      "cl-ok",
      "cl-bad",
      "cl-bad",
      "cl-warnc",
      "cl-warnc",
      "cl-dim",
      undefined,
    ]);
    const map = new Map([["default", base], ["prod", { ...base, cluster: "prod", primary: false, enabled: false }]]);
    const rows = clusterRows([primary, prod], Date.parse("2026-01-01T02:00:00Z"), map);
    expect(rows[0]!.cells[14]).toBe("on");
    expect(rows[1]!.cells[14]).toBe("off");

    // Mattermost-compatible compact states in ALERTS cell
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: false })).toBe("on (no mm)");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "ok", mmBotName: "bot_k9w" })).toBe("on · mm @bot_k9w");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "ok" })).toBe("on · mm");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "off" })).toBe("on (mm off)");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "error" })).toBe("err (mm)");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "suspended" })).toBe("err (mm suspended)");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "unauthorized" })).toBe("err (mm unauthorized)");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "mattermost", mmConfigured: true, mmState: "forbidden" })).toBe("err (mm forbidden)");
    expect(alertCell({ ...base, delivery: "both", mmConfigured: true, mmState: "ok", mmBotName: "bot_k9w" })).toBe("on · tg+mm @bot_k9w");
    expect(alertCell({ ...base, delivery: "both", mmConfigured: true, mmState: "ok" })).toBe("on · tg+mm");
    expect(alertCell({ ...base, delivery: "both", mmConfigured: true, mmState: "off" })).toBe("on (mm off)");
    expect(alertCell({ ...base, delivery: "both", tokenSet: false, mmConfigured: false })).toBe("on (no bot)");
    expect(alertCell({ ...base, delivery: "both", mmConfigured: false })).toBe("on (no mm)");
    expect(alertCell({ ...base, delivery: "both", tokenSet: false, mmConfigured: true, mmState: "ok" })).toBe("on (no tg bot)");
    expect(alertCell({ ...base, delivery: "both", linked: false, mmConfigured: true, mmState: "ok" })).toBe("on (tg unlinked)");
    expect(alertCell({ ...base, delivery: "both", lastError: "tg down", mmConfigured: true, mmState: "ok" })).toBe("err");
    expect(alertCell({ ...base, delivery: "both", mmConfigured: true, mmState: "suspended" })).toBe("err (mm suspended)");
    expect(alertCell({ ...base, delivery: "both", lastError: "tg down", mmConfigured: true, mmState: "error" })).toBe("err");
    expect(alertCell({ ...base, mmConfigured: true, mmState: "ok", mmBotName: "bot_k9w" })).toBe("on · mm @bot_k9w");
    expect(alertCell({ ...base, mmConfigured: true, mmState: "suspended" })).toBe("err (mm suspended)");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "", mmConfigured: true, mmState: "ok", mmBotName: "bot_k9w" })).toBe("on · mm @bot_k9w");
    expect(alertCell({ ...base, tokenSet: false, linked: false, delivery: "", mmConfigured: true, mmState: "off" })).toBe("on (mm off)");
    expect([alertClass("on · mm @bot_k9w"), alertClass("on · tg+mm"), alertClass("err (mm suspended)"), alertClass("on (no mm)")]).toEqual([
      "cl-ok",
      "cl-ok",
      "cl-bad",
      "cl-warnc",
    ]);

    // Multi-channel summaries take precedence when `channels` array is present.
    expect(alertCell({ ...base, channels: [] })).toBe("on (no channels)");
    expect(alertCell({ ...base, channels: [{ id: "tg-1", type: "telegram", enabled: false, ready: false }] })).toBe("on (channels off)");
    expect(
      alertCell({
        ...base,
        channels: [
          { id: "tg-1", type: "telegram", enabled: true, ready: true },
          { id: "tg-2", type: "telegram", enabled: true, ready: true },
        ],
      }),
    ).toBe("on · 2 tg");
    expect(
      alertCell({
        ...base,
        channels: [
          { id: "tg-1", type: "telegram", enabled: true, ready: true },
          { id: "mm-1", type: "mattermost", enabled: true, ready: true, botName: "bot_k9w", state: "ok" },
        ],
      }),
    ).toBe("on · tg+mm @bot_k9w");
    expect(
      alertCell({
        ...base,
        channels: [
          { id: "tg-1", type: "telegram", enabled: true, ready: false, lastError: "bad tok" },
          { id: "mm-1", type: "mattermost", enabled: true, ready: false, state: "unauthorized" },
        ],
      }),
    ).toBe("err");
    // 10(f): compute single enabled TG channel bot state from the channels list rather than top-level tokenSet.
    expect(
      alertCell({
        ...base,
        tokenSet: true,
        channels: [
          { id: "tg-1", type: "telegram", enabled: false, ready: true, tokenSet: true },
          { id: "tg-2", type: "telegram", enabled: true, ready: false, tokenSet: false },
        ],
      }),
    ).toBe("on (no bot)");
    expect(
      alertCell({
        ...base,
        tokenSet: false,
        channels: [
          { id: "tg-1", type: "telegram", enabled: false, ready: false, tokenSet: false },
          { id: "tg-2", type: "telegram", enabled: true, ready: false, tokenSet: true },
        ],
      }),
    ).toBe("on (unlinked)");
  });

  it("says all for a cluster without groups, and colours the status", () => {
    const row = clusterRows([{ ...prod, access: [], rbacStale: false, fromKubeconfig: true, authKind: "clientCert" }])[0]!;
    expect(row.cells.slice(4, 8)).toEqual(["kubeconfig (cert)", "-", "unreachable", "-"]);
    expect(row.cells.slice(12, 14)).toEqual(["admins only", "ok"]);
    expect([statusClass("ok"), statusClass("unreachable"), statusClass("unknown"), statusClass("x")]).toEqual(["cl-ok", "cl-bad", "cl-dim", undefined]);
  });

  it("shows ages", () => {
    const now = Date.parse("2026-01-02T00:00:00Z");
    expect([ago("2026-01-01T23:59:30Z", now), ago("2026-01-01T23:00:00Z", now), ago("2025-12-30T00:00:00Z", now), ago(undefined, now), ago("x", now)]).toEqual([
      "30s",
      "1h",
      "3d",
      "-",
      "-",
    ]);
  });
});

describe("monitoring columns", () => {
  const healthy: AdminCluster = { ...prod, status: "ok", nodesReady: 1, nodesTotal: 1, cpuPct: 12.4, memPct: 40.6, latencyMs: 35, checkedAt: "2026-01-01T00:00:00Z" };

  it("fills NODES, CPU, MEM and LATENCY from the snapshot", () => {
    const cells = clusterRows([healthy])[0]!.cells;
    expect(cells.slice(8, 12)).toEqual(["1/1", "12%", "41%", "35ms"]);
    expect(CLUSTER_COLS.map((c) => c.name).slice(8, 12)).toEqual(["NODES", "CPU", "MEM", "LATENCY"]);
    expect(CLUSTER_COLS[CLUSTER_COLS.length - 1]!.name).toBe("LAST ERROR");
  });

  it("shows dashes before the first check or without metrics", () => {
    expect([nodesText(prod), pctText(undefined), latencyText(prod)]).toEqual(["-", "-", "-"]);
    expect(nodesText({ ...prod, nodesTotal: 3 })).toBe("0/3");
  });

  it("shortens the last error to one line and keeps the full one for the detail", () => {
    const long = { ...prod, lastError: `dial tcp: ${"x".repeat(80)}
second line`, lastErrorAt: "2026-01-01T00:00:00Z" };
    expect(errorText(long)).toHaveLength(48);
    expect(errorText(long).endsWith("…")).toBe(true);
    expect(errorText(prod)).toBe("-");
    const d = errorDetail(long, Date.parse("2026-01-01T00:05:00Z"));
    expect(d.startsWith("prod: dial tcp: ")).toBe(true);
    expect(d).toContain("second line");
    expect(d.endsWith("(5m ago)")).toBe(true);
    expect(errorDetail(prod)).toBe("");
    expect(errorDetail(undefined)).toBe("");
    // Answered since the error: said to be past.
    const back = { ...long, status: "ok" as const, checkedAt: "2026-01-01T00:04:00Z" };
    expect(errorRecovered(back)).toBe(true);
    expect(errorDetail(back, Date.parse("2026-01-01T00:05:00Z")).startsWith("prod: reachable again; the last error was (5m ago): dial tcp: ")).toBe(true);
    expect(errorRecovered({ ...back, status: "unreachable" as const })).toBe(false);
    expect(errorRecovered({ ...back, checkedAt: "2025-12-31T23:59:00Z" })).toBe(false);
    // Answering again and the error 10 minutes old: no longer shown.
    const tenMin = Date.parse("2026-01-01T00:10:00Z");
    expect(errorDetail(back, tenMin)).toBe("");
    expect(errorText(back, 48, tenMin)).toBe("-");
    // Still failing: shown however old.
    const down = { ...long, status: "unreachable" as const, checkedAt: "2026-01-01T00:04:00Z" };
    expect(errorDetail(down, tenMin).startsWith("prod: dial tcp: ")).toBe(true);
    expect(errorText(down, 48, tenMin)).not.toBe("-");
  });
});

describe("the row colour of the STATUS column", () => {
  it("colours ok as healthy and unreachable as an error, as the table does for every STATUS column", () => {
    expect(rowStateOf("ok")).toBe("st-ok");
    expect(rowStateOf("unreachable")).toBe("st-err");
  });
});

describe("the picker filter", () => {
  const list = [primary, prod];
  it("matches the id, name or server, by the order of the letters", () => {
    expect(matchClusters(list, "").length).toBe(2);
    expect(matchClusters(list, "prd").map((c) => c.id)).toEqual(["prod"]);
    expect(matchClusters(list, "kind").map((c) => c.id)).toEqual(["default"]);
    expect(matchClusters(list, "example").map((c) => c.id)).toEqual(["prod"]);
    expect(matchClusters(list, "zzz")).toEqual([]);
  });
});

describe("the request body", () => {
  const f = () => ({ ...emptyForm(), id: " prod ", displayName: "Production" });

  it("an add with a kubeconfig carries it with the context", () => {
    expect(clusterBody({ ...f(), kubeconfig: "apiVersion: v1\n", context: "kind-a" }, false)).toEqual({
      id: "prod",
      displayName: "Production",
      insecure: false,
      kubeconfig: "apiVersion: v1\n",
      context: "kind-a",
    });
  });

  it("an add with a token or a certificate carries only that mode's fields", () => {
    expect(clusterBody({ ...f(), mode: "token", server: "https://x", caData: "CA", token: "T", kubeconfig: "ignored", clientCert: "ignored" }, false)).toEqual({
      id: "prod",
      displayName: "Production",
      insecure: false,
      server: "https://x",
      caData: "CA",
      token: "T",
    });
    expect(clusterBody({ ...f(), mode: "clientCert", server: "https://x", clientCert: "C", clientKey: "K", token: "ignored" }, false, true)).toEqual({
      id: "prod",
      displayName: "Production",
      insecure: false,
      server: "https://x",
      clientCert: "C",
      clientKey: "K",
      force: true,
    });
  });

  it("an update leaves empty credentials out, so the server keeps them, and never sends the id", () => {
    const e = formOf(prod);
    expect(clusterBody(e, true)).toEqual({ displayName: "Production", insecure: false, server: "https://k8s.example.com:6443" });
    expect(clusterBody({ ...e, token: "NEW" }, true)).toMatchObject({ token: "NEW" });
    // A context without a new kubeconfig is not sent: the server refuses it.
    expect(clusterBody({ ...formOf({ ...prod, fromKubeconfig: true }), context: "x" }, true)).toEqual({
      displayName: "Production",
      insecure: false,
    });
    // The access table has its own dialog: an update of the connection never carries it.
    expect(clusterBody(e, true)).not.toHaveProperty("allowedGroups");
    expect(clusterBody(e, true)).not.toHaveProperty("access");
  });
});

describe("the form checks and errors", () => {
  it("checks an add before it is sent", () => {
    expect(Object.keys(formProblems(emptyForm(), false)).sort()).toEqual(["id", "kubeconfig"]);
    expect(formProblems({ ...emptyForm(), id: "default", kubeconfig: "x" }, false).id).toContain("reserved");
    expect(formProblems({ ...emptyForm(), id: "Bad_Id", kubeconfig: "x" }, false).id).toBeTruthy();
    expect(formProblems({ ...emptyForm(), id: "ok", kubeconfig: "x" }, false)).toEqual({});
    expect(Object.keys(formProblems({ ...emptyForm(), id: "ok", mode: "token" }, false)).sort()).toEqual(["server", "token"]);
    expect(Object.keys(formProblems({ ...emptyForm(), id: "ok", mode: "clientCert", server: "https://x" }, false)).sort()).toEqual(["clientCert", "clientKey"]);
  });

  it("an update needs no credentials, but a certificate comes with its key", () => {
    expect(formProblems(formOf(prod), true)).toEqual({});
    expect(formProblems({ ...formOf(prod), mode: "clientCert", clientCert: "C" }, true).clientCert).toBeTruthy();
  });

  it("an edit that moves the stored credential to another endpoint asks for it again", () => {
    const tok = { ...prod, fromKubeconfig: false, authKind: "token" as const };
    const base = formOf(tok);
    expect(formProblems(base, true, tok)).toEqual({});
    expect(formProblems({ ...base, server: "https://evil.example" }, true, tok).token).toBeTruthy();
    expect(formProblems({ ...base, insecure: !base.insecure }, true, tok).token).toBeTruthy();
    expect(formProblems({ ...base, caData: "PEM" }, true, tok).token).toBeTruthy();
    expect(formProblems({ ...base, server: "https://evil.example", token: "t" }, true, tok)).toEqual({});
  });

  it("finds the field in an invalid_cluster message", () => {
    expect(splitFieldError("server: http is refused; use https")).toEqual({ field: "server", text: "http is refused; use https" });
    expect(splitFieldError('kubeconfig: the user of context "a" uses an exec plugin')).toMatchObject({ field: "kubeconfig" });
    expect(splitFieldError("something else: x")).toEqual({ field: null, text: "something else: x" });
    expect(splitFieldError("no colon").field).toBeNull();
  });

  it("sums up a test", () => {
    expect(testSummary({ ok: true, version: "v1.34.0", canImpersonate: true })).toBe("ok v1.34.0, can impersonate users and groups");
    expect(testSummary({ ok: true, canImpersonate: true, impersonatesAnyUser: true })).toMatch(/ANY user/);
    expect(testSummary({ ok: true, canImpersonate: false })).toContain("CANNOT");
    expect(testSummary({ ok: false, canImpersonate: false, error: "x509" })).toBe("failed: x509");
  });
});

describe("cluster look", () => {
  it("accepts only plain labels and known colours", () => {
    expect(labelProblem("PROD eu-1")).toBe("");
    expect(labelProblem("\u202eevil")).not.toBe("");
    expect(labelProblem("x".repeat(17))).not.toBe("");
    expect(lookClass("red")).toBe("look-red");
    expect(lookClass("red;x")).toBe("");
    expect(lookClass(undefined)).toBe("");
  });
});

describe("the label and colour in the add / edit form", () => {
  const f = () => ({ ...emptyForm(), id: "prod", server: "https://x", mode: "token" as const, token: "T" });

  it("an add carries them when given, and refuses a label the server would", () => {
    expect(clusterBody({ ...f(), label: " PROD ", color: "red" }, false)).toMatchObject({ label: "PROD", color: "red" });
    expect(clusterBody(f(), false)).not.toHaveProperty("label");
    expect(clusterBody(f(), false)).not.toHaveProperty("color");
    expect(formProblems({ ...f(), label: "<b>" }, false).label).toBeTruthy();
  });

  it("an edit sends what changed, an emptied one included", () => {
    const was = { ...prod, label: "PROD", color: "red" };
    expect(clusterBody(formOf(was), true, false, was)).not.toHaveProperty("label");
    expect(clusterBody({ ...formOf(was), label: "", color: "" }, true, false, was)).toMatchObject({ label: "", color: "" });
  });

  it("the picker's filter finds a label", () => {
    expect(matchClusters([primary, { ...prod, label: "zq" }], "zq").map((c) => c.id)).toEqual(["prod"]);
  });

  it("ceilingText and testSummary cover shared mode and all ceiling variants", async () => {
    const { ceilingText, testSummary } = await import("./clusters");
    expect(ceilingText(undefined)).toContain("not known");
    expect(ceilingText({ known: false, listed: false, wide: "none", namespaces: [], hidden: 0 })).toContain("nobody has access");
    expect(ceilingText({ known: false, listed: false, error: "403", wide: "none", namespaces: [], hidden: 0 })).toContain("(403)");
    expect(ceilingText({ known: true, listed: true, wide: "none", namespaces: [], hidden: 0 })).toBe("no role can be given");
    expect(
      ceilingText({
        known: true,
        listed: true,
        wide: "viewer",
        namespaces: [
          { name: "team-a", max: "editor" },
          { name: "team-b", max: "viewer" },
          { name: "team-c", max: "admin" },
        ],
        hidden: 1,
      }),
    ).toBe("up to viewer on all namespaces, admin in team-c, editor in team-a; 1 namespace hidden");
    expect(ceilingText({ known: true, listed: true, wide: "none", namespaces: [{ name: "a", max: "viewer" }], hidden: 2 })).toBe(
      "up to viewer in a; 2 namespaces hidden",
    );
    expect(testSummary({ ok: true, canImpersonate: false, mode: "shared", version: "v1.30", ceiling: { known: true, listed: true, wide: "admin", namespaces: [], hidden: 0 } })).toContain(
      "ok v1.30",
    );
    expect(testSummary({ ok: true, canImpersonate: false, mode: "shared", ceiling: { known: true, listed: true, wide: "none", namespaces: [], hidden: 0 } })).toContain(
      "no role can be given",
    );

    const { authText, latencyText, modeClass, formOf, formProblems, emptyForm } = await import("./clusters");
    expect(authText({ primary: false, fromKubeconfig: true, authKind: "clientCert" } as any)).toBe("kubeconfig (cert)");
    expect(authText({ primary: false, fromKubeconfig: true, authKind: "token" } as any)).toBe("kubeconfig (token)");
    expect(authText({ primary: false, fromKubeconfig: false, authKind: "clientCert" } as any)).toBe("client cert");
    expect(authText({ primary: false, fromKubeconfig: false, authKind: "other" } as any)).toBe("-");
    expect(latencyText({ checkedAt: "2026-01-01T00:00:00Z" } as any)).toBe("0ms");
    expect(modeClass("shared identity")).toBe("cl-warnc");
    expect(modeClass("impersonation")).toBeUndefined();
    expect(formOf({ id: "c1", displayName: "C1", server: "https://a", fromKubeconfig: true, authKind: "token" } as any).mode).toBe("kubeconfig");
    expect(formOf({ id: "c2", displayName: "C2", server: "https://a", fromKubeconfig: false, authKind: "clientCert" } as any).mode).toBe("clientCert");
    expect(formProblems({ ...emptyForm(), id: "c1", displayName: "x".repeat(65), mode: "clientCert", server: "https://a" }, false)).toMatchObject({
      displayName: expect.stringContaining("64"),
      clientCert: expect.stringContaining("certificate"),
      clientKey: expect.stringContaining("key"),
    });
    expect(
      formProblems(
        { ...emptyForm(), id: "c1", mode: "clientCert", server: "https://new" },
        true,
        { id: "c1", server: "https://old", insecure: false, hasCA: false } as any,
      ).clientCert,
    ).toContain("certificate and key again");
    expect(testSummary({ ok: false, canImpersonate: false } as any)).toBe("failed: no answer");
    expect(ceilingText({ known: true, listed: true, wide: "unknown" as any, namespaces: [{ name: "a", max: "viewer" }], hidden: 0 })).toContain("viewer in a");
  });
});

describe("the MARK column", () => {
  it("shows the label, else the colour, next to the name", () => {
    expect(CLUSTER_COLS.map((c) => c.name).slice(0, 4)).toEqual(["ID", "NAME", "MARK", "SERVER"]);
    expect(clusterRows([{ ...prod, label: "PROD", color: "red" }])[0]!.cells[2]).toBe("PROD");
    expect(clusterRows([{ ...prod, color: "blue" }])[0]!.cells[2]).toBe("blue");
    expect(clusterRows([prod])[0]!.cells[2]).toBe("");
  });

  it("rbacClass warns on a stale manifest and dims n/a", async () => {
    const { rbacClass } = await import("./clusters");
    expect(rbacClass("out of date")).toBe("cl-warnc");
    expect(rbacClass("n/a")).toBe("cl-dim");
    expect(rbacClass("applied")).toBeUndefined();
  });

  it("a new client-cert cluster needs only what is missing of the certificate and key", async () => {
    const { formProblems, emptyForm } = await import("./clusters");
    const base = { ...emptyForm(), id: "c1", mode: "clientCert" as const, server: "https://a" };
    expect(formProblems({ ...base, clientCert: "C" }, false)).toEqual({ clientKey: "the client key is required" });
    expect(formProblems({ ...base, clientKey: "K" }, false)).toEqual({ clientCert: "the client certificate is required" });
    expect(formProblems({ ...base, clientCert: "C", clientKey: "K" }, false)).toEqual({});
  });

  it("ceilingText leaves out a namespace role of a name it does not know", async () => {
    const { ceilingText } = await import("./clusters");
    expect(ceilingText({ known: true, listed: true, wide: "unknown" as any, namespaces: [{ name: "a", max: "viewer" }], hidden: 0 })).toBe("up to unknown on all namespaces, viewer in a");
  });

  it("formats short last errors without ellipsis and error details without a timestamp", async () => {
    const { errorDetail, errorText } = await import("./clusters");
    expect(errorText({ ...prod, lastError: "dial tcp refused" })).toBe("dial tcp refused");
    expect(errorDetail({ ...prod, lastError: "dial tcp refused", lastErrorAt: undefined })).toBe("prod: dial tcp refused");
  });

  it("marks config-managed clusters in ID and renders Go zero updatedAt as -", () => {
    const row = clusterRows([{ ...prod, managed: true, updatedAt: "0001-01-01T00:00:00Z" }])[0]!;
    expect(row.cells[0]).toBe("prod (config)");
    expect(row.cells[15]).toBe("-");
  });

  it("stores and clears a one-shot cluster edit preset", async () => {
    const { presetClusterEdit, takeClusterEditPreset } = await import("./clusters");
    expect(takeClusterEditPreset()).toBeNull();
    presetClusterEdit({ clusterId: "prod", tab: "alerts" });
    expect(takeClusterEditPreset()).toEqual({ clusterId: "prod", tab: "alerts" });
    expect(takeClusterEditPreset()).toBeNull();
  });
});

describe("notifyClustersChanged", () => {
  it("sends the clusters-changed window event the header listens for", () => {
    const target = new EventTarget();
    const g = globalThis as { window?: unknown };
    const had = "window" in g;
    const prev = g.window;
    g.window = target;
    let seen = 0;
    target.addEventListener(CLUSTERS_CHANGED, () => seen++);
    try {
      notifyClustersChanged();
    } finally {
      if (had) g.window = prev;
      else delete g.window;
    }
    expect(seen).toBe(1);
  });
});
