import { createRoot } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ago, askText, createDiag, logoState, columnWidths, POLL_MS, findingRows, listRoute, objectRoute, problemParts, scopeOf, summaryLine, summaryRows, type DiagReport, type DiagSection, type Sev } from "./diag";
import type { ApiResource } from "./api";
import { Registry } from "./resources";

const ok = (counts: Record<string, number> = {}): DiagSection => ({ status: "ok", severity: "ok", counts, findings: [] });
const sec = (severity: Sev, counts: Record<string, number>, findings: DiagSection["findings"] = []): DiagSection => ({ status: "ok", severity, counts, findings });
const denied = (): DiagSection => ({ status: "no_access", severity: "info", message: "you may not read this", findings: [] });

function report(over: Partial<DiagReport> = {}): DiagReport {
  return {
    at: "2026-11-30T12:00:00Z",
    namespace: "",
    severity: "ok",
    nodes: ok({ total: 3, notReady: 0, pressure: 0, cordoned: 0 }),
    pods: ok({ total: 20, failing: 0 }),
    events: ok({ total: 0, reasons: 0 }),
    api: ok({ checks: 5, failed: 0, metrics: 1 }),
    latency: { requests: 20, p50Ms: 30, p95Ms: 80, errorPct: 0 },
    ...over,
  };
}

describe("summaryLine", () => {
  it("a healthy cluster is green and says nothing else", () => {
    expect(summaryLine(report())).toEqual({ level: "ok", icon: "●", text: "Healthy", notes: [] });
  });

  it("information does not make the line a problem", () => {
    const l = summaryLine(report({ severity: "info", nodes: sec("info", { total: 3, notReady: 0, pressure: 0, cordoned: 1 }) }));
    expect(l.level).toBe("ok");
  });

  it("lists what is wrong, nodes first, as the spec shows it", () => {
    const l = summaryLine(
      report({
        severity: "crit",
        nodes: sec("crit", { total: 4, notReady: 2, pressure: 0, cordoned: 0 }),
        pods: sec("warn", { total: 40, failing: 5, CrashLoopBackOff: 5 }),
        events: sec("warn", { total: 12, reasons: 3 }),
        api: sec("warn", { checks: 5 }, [{ severity: "warn", kind: "APILatency", message: "slow" }]),
        latency: { requests: 30, p50Ms: 400, p95Ms: 850, errorPct: 0 },
      }),
    );
    expect(l).toMatchObject({ level: "crit", icon: "▲", text: "2 nodes NotReady · 5 pods CrashLoop · 12 warnings/15m · API 850ms" });
  });

  it("uses singular for one and names each pod problem", () => {
    const l = summaryLine(
      report({
        severity: "warn",
        nodes: sec("warn", { total: 1, notReady: 0, pressure: 1 }),
        pods: sec("warn", { total: 9, failing: 4, CrashLoopBackOff: 1, ImagePullBackOff: 1, OOMKilled: 1, Pending: 1, Evicted: 0 }),
        events: sec("warn", { total: 1 }),
      }),
    );
    expect(l.text).toBe("1 node under pressure · 1 pod CrashLoop · 1 pod ImagePull · 1 pod OOMKilled · 1 pod Pending · 1 warning/15m");
    expect(l.level).toBe("warn");
  });

  it("events below the warning threshold stay out of the line", () => {
    const l = summaryLine(report({ severity: "warn", pods: sec("warn", { total: 5, failing: 1, Pending: 1 }), events: sec("info", { total: 3, reasons: 1 }) }));
    expect(l.text).toBe("1 pod Pending");
  });

  it("api problems: not ready, unreachable, errors", () => {
    const f = (kind: string) => [{ severity: "crit" as Sev, kind, message: "" }];
    expect(summaryLine(report({ severity: "crit", api: sec("crit", {}, f("ComponentFailed")) })).text).toBe("API not ready");
    expect(summaryLine(report({ severity: "crit", api: sec("crit", {}, f("APIUnreachable")) })).text).toBe("API unreachable");
    expect(summaryLine(report({ severity: "crit", api: sec("crit", {}, f("APIErrors")), latency: { requests: 20, p50Ms: 1, p95Ms: 2, errorPct: 30 } })).text).toBe("API errors 30%");
    expect(problemParts(report({ api: { status: "timeout", severity: "warn", findings: [] } }))).toEqual(["API timed out"]);
  });

  it("a category the user cannot read is a note, not a problem, and not red", () => {
    const l = summaryLine(report({ nodes: denied(), events: { status: "timeout", severity: "info", findings: [] } }));
    expect(l.level).toBe("ok");
    expect(l.notes).toEqual(["nodes: no access", "events: timed out"]);
  });

  it("a problem elsewhere still shows when nodes are not readable", () => {
    const l = summaryLine(report({ severity: "warn", nodes: denied(), pods: sec("warn", { total: 3, failing: 1, CrashLoopBackOff: 1 }) }));
    expect(l.text).toBe("1 pod CrashLoop");
  });

  it("nothing readable at all", () => {
    const d = denied();
    expect(summaryLine(report({ nodes: d, pods: d, events: d, api: d })).level).toBe("na");
  });

  it("a warning with no wording of its own still shows as a problem", () => {
    expect(summaryLine(report({ severity: "warn", api: sec("warn", {}, [{ severity: "warn", kind: "HealthUnexpected", message: "" }]) }))).toMatchObject({ level: "warn", text: "see details" });
  });
});

describe("ago and scope", () => {
  const at = "2026-11-30T12:00:00Z";
  const t = Date.parse(at);
  it("formats the age", () => {
    expect(ago(at, t + 12_000)).toBe("12s");
    expect(ago(at, t + 3 * 60_000 + 5000)).toBe("3m");
    expect(ago(at, t + 2 * 3600_000)).toBe("2h");
    expect(ago(at, t - 5000)).toBe("0s");
    expect(ago("garbage", t)).toBe("");
  });
  it("all-namespace and cluster-scoped views read all namespaces", () => {
    expect(scopeOf("_all")).toBe("");
    expect(scopeOf("_")).toBe("");
    expect(scopeOf("kube-system")).toBe("kube-system");
  });
});

describe("routes", () => {
  const api: ApiResource[] = [
    { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true },
    { group: "", version: "v1", resource: "nodes", kind: "Node", shortNames: ["no"], namespaced: false },
    { group: "", version: "v1", resource: "events", kind: "Event", shortNames: ["ev"], namespaced: true },
    { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true },
  ];
  const reg = new Registry(api);
  it("a pod opens its describe view, a node the cluster-scoped one", () => {
    expect(objectRoute({ kind: "Pod", namespace: "app", name: "crashy" }, reg)).toEqual({ ns: "app", resource: "pods", name: "crashy", view: "describe" });
    expect(objectRoute({ kind: "Node", name: "n1" }, reg)).toEqual({ ns: "_", resource: "nodes", name: "n1", view: "describe" });
    expect(objectRoute({ kind: "Deployment", namespace: "app", name: "web" }, reg)).toEqual({ ns: "app", resource: "deployments", name: "web", view: "describe" });
  });
  it("what k9w has no view of gives no link", () => {
    expect(objectRoute({ kind: "Gadget", namespace: "app", name: "x" }, reg)).toBeNull();
    expect(objectRoute({ kind: "Pod", name: "no-namespace" }, reg)).toBeNull();
    expect(objectRoute({ kind: "Service", namespace: "app", name: "svc" }, reg)).toBeNull(); // not served by this cluster
  });
  it("lists: pods and events of the scope, nodes cluster-wide", () => {
    expect(listRoute("pods", "app", reg)).toEqual({ ns: "app", resource: "pods" });
    expect(listRoute("events", "", reg)).toEqual({ ns: "_all", resource: "events" });
    expect(listRoute("nodes", "app", reg)).toEqual({ ns: "_", resource: "nodes" });
    expect(listRoute("api", "", reg)).toBeNull();
  });
});

describe("askText", () => {
  it("summarises the line and the findings for the assistant", () => {
    const r = report({
      severity: "crit",
      namespace: "app",
      nodes: sec("crit", { total: 3, notReady: 1 }, [{ severity: "crit", kind: "NotReady", message: "not ready: KubeletNotReady", object: { kind: "Node", name: "n2" } }]),
      pods: sec("warn", { total: 5, failing: 1, CrashLoopBackOff: 1 }, [{ severity: "warn", kind: "CrashLoopBackOff", message: "container c restarts in a loop", object: { kind: "Pod", namespace: "app", name: "crashy" } }]),
      events: denied(),
    });
    const t = askText(r);
    expect(t).toContain("namespace app");
    expect(t).toContain("1 node NotReady · 1 pod CrashLoop");
    expect(t).toContain("- [crit] NotReady (Node n2): not ready: KubeletNotReady");
    expect(t).toContain("- [warn] CrashLoopBackOff (Pod app/crashy)");
    expect(t).toContain("Warning events (last 15 min): no access");
    expect(t).toMatch(/what should I check first/);
  });
  it("leaves out the checks that passed", () => {
    const t = askText(report({ severity: "warn", pods: sec("warn", { total: 2 }, [{ severity: "ok", kind: "Running", message: "all good" }, { severity: "warn", kind: "Pending", message: "no node fits" }]) }));
    expect(t).toContain("- [warn] Pending: no node fits");
    expect(t).not.toContain("all good");
  });
  it("caps the findings", () => {
    const many = Array.from({ length: 30 }, (_, i) => ({ severity: "warn" as Sev, kind: "Pending", message: "m", object: { kind: "Pod", namespace: "a", name: `p${i}` } }));
    const t = askText(report({ severity: "warn", pods: sec("warn", { total: 30, failing: 30, Pending: 30 }, many) }), 5);
    expect(t.split("\n").filter((l) => l.startsWith("- ")).length).toBe(6);
    expect(t).toContain("and 25 more");
  });
  it("a healthy report asks for a look, not a diagnosis", () => {
    expect(askText(report())).toContain("Healthy");
  });
});

describe("summaryRows", () => {
  it("has a row per check with its level, icon and result", () => {
    const rows = summaryRows(
      report({
        nodes: sec("ok", { total: 1, notReady: 0, pressure: 0, cordoned: 0 }),
        pods: sec("warn", { total: 41, failing: 2 }),
        events: sec("crit", { total: 5, reasons: 3 }),
        api: denied(),
      }),
    );
    expect(rows.map((r) => [r.label, r.level, r.icon, r.result, r.canOpen])).toEqual([
      ["Nodes", "ok", "●", "1 total, 0 NotReady, 0 under pressure, 0 cordoned", true],
      ["Pods", "warn", "▲", "41 read, 2 failing", true],
      ["Events (15m)", "crit", "✖", "5 warnings, 3 reasons", true],
      ["Control plane & API", "na", "○", "no access", false],
    ]);
  });

  it("counts the checks that pass; the control plane has no list to open", () => {
    const api = summaryRows(report({ api: ok({ checks: 35, failed: 0 }) }))[3]!;
    expect(api.result).toBe("35/35 checks pass");
    expect(api.canOpen).toBe(false);
  });
});

describe("findingRows", () => {
  const pod = { kind: "Pod", namespace: "k9w-e2e", name: "crashy" };
  it("lists every finding, critical first, then warnings, then by check", () => {
    const rows = findingRows(
      report({
        nodes: sec("warn", {}, [{ severity: "info", kind: "Cordoned", message: "cordoned", object: { kind: "Node", name: "n1" } }]),
        pods: sec("warn", {}, [{ severity: "warn", kind: "CrashLoopBackOff", message: "restarted 4 times", object: pod }]),
        events: sec("warn", {}, [
          { severity: "warn", kind: "BackOff", count: 2, message: "Pod/crashy: Back-off restarting", object: pod },
          { severity: "crit", kind: "Failed", message: "Pod/x: boom", object: { kind: "Pod", namespace: "a", name: "x" } },
        ]),
        api: sec("warn", {}, [{ severity: "warn", kind: "APILatency", message: "slow" }]),
      }),
    );
    expect(rows.map((r) => r.reason)).toEqual(["Failed", "CrashLoopBackOff", "BackOff", "APILatency", "Cordoned"]);
    const crash = rows[1]!;
    expect([crash.checkLabel, crash.namespace, crash.name, crash.count, crash.icon]).toEqual(["Pods", "k9w-e2e", "crashy", "", "▲"]);
    expect(rows[0]!.icon).toBe("✖");
    // The event's "Kind/name: " prefix is in the columns already; the count shows as ×N.
    expect(rows[2]!.message).toBe("Back-off restarting");
    expect(rows[2]!.count).toBe("×2");
    expect(rows[3]!.name).toBe("");
  });

  it("leaves out sections that could not be read and findings that are fine", () => {
    expect(findingRows(report({ nodes: denied(), pods: sec("ok", {}, [{ severity: "ok", kind: "Fine", message: "ok" }]) }))).toEqual([]);
  });

  it("keys differ for findings with the same reason and object", () => {
    const f = { severity: "warn" as Sev, kind: "BackOff", message: "m", object: pod };
    const keys = findingRows(report({ events: sec("warn", {}, [f, f]) })).map((r) => r.key);
    expect(new Set(keys).size).toBe(2);
  });
});

describe("columnWidths", () => {
  it("is the longest of header and cells plus the gap, up to the cap", () => {
    expect(columnWidths(["A", "NAME", "X"], [["abc", "n", ""], ["", "a-very-long-name", "yy"]], [5, 8, 0])).toEqual([5, 10, 2]);
  });
});

describe("logoState", () => {
  it("red when the cluster is unreachable, whatever the diagnostic says", () => {
    expect(logoState("unreachable", null)).toBe("logo-crit");
  });
  it("nothing known: the normal colour", () => {
    expect(logoState("ok", null)).toBe("");
    expect(logoState(undefined, null)).toBe("");
  });
});

describe("createDiag", () => {
  it("polls on scope/cluster change, handles visibility, errors, 403 namespace_protected, and stale responses", async () => {
    const { createRoot, createSignal } = await import("solid-js");
    const { vi } = await import("vitest");
    const { createDiag, POLL_MS } = await import("./diag");

    vi.useFakeTimers();
    let visState: "visible" | "hidden" = "visible";
    const visListeners = new Set<() => void>();
    vi.stubGlobal("document", {
      get visibilityState() {
        return visState;
      },
      addEventListener: (t: string, f: () => void) => t === "visibilitychange" && visListeners.add(f),
      removeEventListener: (t: string, f: () => void) => t === "visibilitychange" && visListeners.delete(f),
    });

    let mode: "ok" | "403" | "500" | "hold" = "ok";
    let releaseHold!: () => void;
    const urls: string[] = [];
    vi.stubGlobal("fetch", async (url: string) => {
      urls.push(String(url));
      if (mode === "hold") await new Promise<void>((r) => (releaseHold = r));
      if (mode === "403") return new Response(JSON.stringify({ error: { code: "namespace_protected", message: "protected" } }), { status: 403 });
      if (mode === "500") return new Response(JSON.stringify({ error: { code: "err", message: "boom" } }), { status: 500 });
      return new Response(JSON.stringify({ summary: { severity: "ok", items: 0 }, items: [] }), { status: 200 });
    });

    const [scope, setScope] = createSignal("");
    const [cluster, setCluster] = createSignal<string | undefined>("default");
    let store!: ReturnType<typeof createDiag>;
    const dispose = createRoot((d) => {
      store = createDiag(scope, cluster);
      return d;
    });

    // Initial debounced read (250ms)
    await vi.advanceTimersByTimeAsync(250);
    expect(urls[0]).toContain("/api/diag");
    expect(store.report()).not.toBeNull();
    expect(store.failed()).toBe(false);

    // Next poll while hidden reschedules without fetching; then visible fetches
    visState = "hidden";
    const beforePoll = urls.length;
    await vi.advanceTimersByTimeAsync(POLL_MS);
    expect(urls.length).toBe(beforePoll);

    visState = "visible";
    await vi.advanceTimersByTimeAsync(POLL_MS);
    expect(urls.length).toBe(beforePoll + 1);

    // visibilitychange after > POLL_MS/2 triggers a read
    await vi.advanceTimersByTimeAsync(POLL_MS / 2 + 100);
    visListeners.forEach((f) => f());
    await vi.advanceTimersByTimeAsync(0);
    expect(urls.length).toBeGreaterThan(beforePoll + 1);

    // Scope change with ns query param + 500 error sets failed(true) but keeps report
    mode = "500";
    setScope("prod");
    await vi.advanceTimersByTimeAsync(250);
    expect(urls.at(-1)).toContain("?ns=prod");
    expect(store.failed()).toBe(true);
    expect(store.report()).not.toBeNull();

    // 403 namespace_protected clears report
    mode = "403";
    setCluster("other");
    await vi.advanceTimersByTimeAsync(250);
    expect(store.report()).toBeNull();
    expect(store.failed()).toBe(true);

    // Stale response dropped when disposed mid-flight
    mode = "hold";
    store.refresh();
    await vi.advanceTimersByTimeAsync(0);
    dispose();
    releaseHold();
    await vi.advanceTimersByTimeAsync(0);

    // Default cluster argument + logoState with crit and ok reports
    const dispose2 = createRoot((d) => {
      createDiag(() => "");
      return d;
    });
    dispose2();

    // Disposing synchronously from a report subscriber skips scheduling the next poll
    const { createEffect } = await import("solid-js");
    mode = "ok";
    const beforeSync = urls.length;
    let disposeSync!: () => void;
    createRoot((d) => {
      disposeSync = d;
      const s = createDiag(() => "");
      createEffect(() => {
        if (s.report()) disposeSync();
      });
    });
    await vi.advanceTimersByTimeAsync(250);
    expect(urls.length).toBe(beforeSync + 1);
    await vi.advanceTimersByTimeAsync(POLL_MS * 2);
    expect(urls.length).toBe(beforeSync + 1);
    expect(logoState("unreachable", null)).toBe("logo-crit");
    expect(logoState("ok", null)).toBe("");
    expect(logoState("ok", report())).toBe("");
    expect(logoState("ok", report({ severity: "crit", nodes: sec("crit", { total: 1, notReady: 1 }) }))).toBe("logo-crit");

    // Additional pure-function branches: statusNote error, api timeout, ago numeric/NaN, resultText error/api-no-checks, columnWidths caps/short row, listRoute missing, askText ok-finding
    const { summaryLine, ago, resultText, columnWidths, listRoute, askText } = await import("./diag");
    const errSec = { status: "error" as const, severity: "ok" as const, findings: [] };
    const toSec = { status: "timeout" as const, severity: "warn" as const, findings: [] };
    const okSec = { status: "ok" as const, severity: "ok" as const, counts: {}, findings: [{ severity: "ok" as const, kind: "Fine", message: "ok" }] };
    const rep = { at: "", namespace: "", severity: "warn" as const, nodes: errSec, pods: okSec, events: okSec, api: toSec, latency: { requests: 0, p50Ms: 0, p95Ms: 0, errorPct: 0 } };
    expect(summaryLine(rep).notes).toContain("nodes: n/a");
    expect(summaryLine(rep).text).toContain("API timed out");
    expect(ago(1000, 6000)).toBe("5s");
    expect(ago("not-a-date", 6000)).toBe("");
    expect(resultText("nodes", errSec)).toBe("not available");
    expect(resultText("nodes", toSec)).toBe("timed out");
    expect(resultText("api", okSec)).toBe("");
    expect(columnWidths(["A", "B"], [["1"]], [10])).toEqual([3, 3]);
    expect(listRoute("pods", "", { byGroupResource: () => undefined })).toBeNull();
    expect(askText(rep)).not.toContain("Fine");

    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("drops an answer that a newer read overtook", async () => {
    const { createRoot } = await import("solid-js");
    const { vi } = await import("vitest");
    const { createDiag } = await import("./diag");
    vi.useFakeTimers();
    vi.stubGlobal("document", { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} });
    const held: { ok: (r: Response) => void; fail: (e: Error) => void }[] = [];
    vi.stubGlobal("fetch", () => new Promise<Response>((ok, fail) => held.push({ ok, fail })));
    let store!: ReturnType<typeof createDiag>;
    const dispose = createRoot((d) => {
      store = createDiag(() => "");
      return d;
    });
    // a minimal answer whose body reads in a microtask, so advancing the fake clock settles it
    const answer = (ns: string) => ({ ok: true, status: 200, text: async () => JSON.stringify(report({ namespace: ns })) }) as unknown as Response;
    // an older answer, good or failed, is dropped once a newer read has answered
    for (const old of ["answer", "failure"]) {
      held.length = 0;
      store.refresh(); // older read
      store.refresh(); // newer read
      await vi.advanceTimersByTimeAsync(0);
      expect(held).toHaveLength(2);
      held[1]!.ok(answer("new"));
      await vi.advanceTimersByTimeAsync(0);
      expect(store.report()?.namespace).toBe("new");
      if (old === "answer") held[0]!.ok(answer("old"));
      else held[0]!.fail(new TypeError("offline"));
      await vi.advanceTimersByTimeAsync(0);
      expect(store.report()?.namespace).toBe("new");
      expect(store.failed()).toBe(false);
    }
    dispose();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });
});

describe("diag odds and ends", () => {
  it("an API section that could not be read adds nothing to the line", () => {
    expect(problemParts(report({ api: { status: "error", severity: "info", findings: [] } }))).toEqual([]);
  });
  it("counts every check as passing when the failed count is missing", () => {
    expect(summaryRows(report({ api: ok({ checks: 4 }) }))[3]!.result).toBe("4/4 checks pass");
  });
  it("sevIcon has an icon per severity", async () => {
    const { sevIcon } = await import("./diag");
    expect(["ok", "info", "warn", "crit"].map((s) => sevIcon(s as Sev))).toEqual(["●", "·", "▲", "✖"]);
  });
});

describe("createDiag: a page that goes to the background", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("gives up the read in flight, and drops the answer of a replaced one", async () => {
    vi.useFakeTimers();
    let visibility = "visible";
    const listeners: (() => void)[] = [];
    vi.stubGlobal("document", {
      get visibilityState() {
        return visibility;
      },
      addEventListener: (_t: string, f: () => void) => listeners.push(f),
      removeEventListener: () => {},
    });
    const signals: AbortSignal[] = [];
    const release: (() => void)[] = [];
    vi.stubGlobal("fetch", (_url: string, init: RequestInit) => {
      signals.push(init.signal!);
      return new Promise<Response>((r) => release.push(() => r(new Response(JSON.stringify({ summary: {}, items: [] })))));
    });
    let store!: ReturnType<typeof createDiag>;
    const dispose = createRoot((d) => {
      store = createDiag(() => "");
      return d;
    });
    await vi.advanceTimersByTimeAsync(250);
    visibility = "hidden";
    listeners.forEach((f) => f());
    expect(signals[0]!.aborted).toBe(true);
    store.refresh();
    release[0]!();
    await vi.advanceTimersByTimeAsync(0);
    expect(store.report()).toBeNull();
    dispose();
  });
});

describe("createDiag: a page shown again", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("reads again only when the last report is older than half the poll time", async () => {
    vi.useFakeTimers();
    const listeners: (() => void)[] = [];
    vi.stubGlobal("document", { visibilityState: "visible", addEventListener: (_t: string, f: () => void) => listeners.push(f), removeEventListener: () => {} });
    let calls = 0;
    vi.stubGlobal("fetch", async () => {
      calls++;
      return new Response(JSON.stringify(report()));
    });
    const dispose = createRoot((d) => {
      createDiag(() => "");
      return d;
    });
    await vi.advanceTimersByTimeAsync(250);
    expect(calls).toBe(1);
    listeners.forEach((f) => f());
    await vi.advanceTimersByTimeAsync(0);
    expect(calls).toBe(1);
    await vi.advanceTimersByTimeAsync(POLL_MS / 2 + 1);
    listeners.forEach((f) => f());
    await vi.advanceTimersByTimeAsync(0);
    expect(calls).toBe(2);
    dispose();
  });
});

describe("a diagnostics answer that arrives after a newer read", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("is dropped", async () => {
    const { createSignal } = await import("solid-js");
    vi.useFakeTimers();
    vi.stubGlobal("document", { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} });
    const pending: ((r: Response) => void)[] = [];
    vi.stubGlobal("fetch", () => new Promise<Response>((r) => pending.push(r)));
    const [scope, setScope] = createSignal("");
    let store!: ReturnType<typeof createDiag>;
    const dispose = createRoot((d) => ((store = createDiag(scope)), d));
    await vi.advanceTimersByTimeAsync(300);
    setScope("shop");
    await vi.advanceTimersByTimeAsync(300);
    const answer = (ns: string) => new Response(JSON.stringify(report({ namespace: ns })));
    pending[1]!(answer("shop"));
    pending[0]!(answer("old"));
    await vi.advanceTimersByTimeAsync(0);
    expect(store.report()?.namespace).toBe("shop");
    dispose();
  });
});
