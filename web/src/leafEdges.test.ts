// Edge cases of small pure helpers that no view test reaches.
import { afterEach, describe, expect, it, vi } from "vitest";
import { canDebugPod, namespacePickerDecision, rowMissingAccessNamespaces } from "./access";
import { debugImageListProblem, normalize, visibleAncestor } from "./adminSettings";
import { fileSets, cursorField } from "./ai/admin/form";
import { alertOfRow, alertRows, askAboutAlert, groupKey, groupRows, NO_FILTER, safeHttpUrl, sortAlerts } from "./alertsView";
import { ageText } from "./auth/passkeys/rows";
import { saveFlashText } from "./components/clusterEdit";
import { focusables } from "./components/focusTrap";
import { parseCommand } from "./command";
import { crumbsFor } from "./crumbs";
import { Registry } from "./resources";
import { DISCOVERY } from "./test/fixtures";
import { sourceBadgeTip } from "./components/SourceBadge";
import { sectionFor } from "./guide/from";
import { pressKey } from "./pressKey";
import { deleteEvents, getEvents } from "./stats/eventsApi";
import { getUserPage, getUsers } from "./stats/usersApi";
import { describeStartPath, isValidStartPath } from "./startPage";

afterEach(() => vi.unstubAllGlobals());

describe("access helpers", () => {
  it("say nothing when the allowed namespaces are unknown or the input is blank", () => {
    expect(rowMissingAccessNamespaces({ role: "viewer", namespaces: ["a"] }, undefined)).toEqual([]);
    expect(namespacePickerDecision("   ", [], [], true)).toEqual({ kind: "empty" });
  });

  it("let a server without access details debug pods", () => {
    expect(canDebugPod({ features: { exec: true, debug: { enabled: true } } } as never)).toBe(true);
  });
});

describe("setting values", () => {
  it("keeps a debug image list it cannot read, and says why", () => {
    expect(normalize("json-list", " [{broken ")).toBe("[{broken");
    expect(debugImageListProblem('{"a":1}')).not.toBe("");
    expect(debugImageListProblem('[{"image":')).not.toBe("");
  });

  it("stops at the key itself when it has no parent switch", () => {
    expect(visibleAncestor("no-such-key", [], {})).toBe("no-such-key");
  });
});

describe("assistant settings rows", () => {
  it("name the configuration field a row edits", () => {
    expect(cursorField({ kind: "guard" } as never)).toBe("guard");
    expect(cursorField({ kind: "questionLog" } as never)).toBe("questionLog");
    expect(cursorField({ kind: "row", rows: "limits" } as never)).toBe("limits");
    expect(cursorField(undefined)).toBeUndefined();
    expect(fileSets({ fileFields: ["guard"] }, "guard")).toBe(true);
    expect(fileSets(null, "guard")).toBe(false);
  });
});

describe("links, ages and labels", () => {
  it("offers only web links and names a group by receiver and labels", () => {
    expect(safeHttpUrl("not a url")).toBeNull();
    expect(safeHttpUrl("javascript:alert(1)")).toBeNull();
    expect(groupKey({ labels: { b: "2", a: "1" } } as never)).toBe("|a=1,b=2");
  });

  it("counts an age in minutes, hours and days", () => {
    const now = Date.parse("2026-12-20T00:00:00Z");
    expect(ageText("2026-12-19T23:59:30Z", "-", now)).toBe("now");
    expect(ageText("2026-12-19T23:55:00Z", "-", now)).toBe("5m");
    expect(ageText("2026-12-19T21:00:00Z", "-", now)).toBe("3h");
    expect(ageText("2026-12-17T00:00:00Z", "-", now)).toBe("3d");
    expect(ageText("", "never", now)).toBe("never");
  });

  it("says who locked a setting outside a cluster", () => {
    expect(sourceBadgeTip({ state: "locked", localKind: "env" })).toContain("environment variable");
    expect(sourceBadgeTip({ state: "locked" })).toContain("configuration file");
    expect(sourceBadgeTip({ state: "locked", localKind: "flag" })).toContain("command-line flag");
  });

  it("opens the guide at the list or text section a screen belongs to", () => {
    expect(sectionFor({ title: "x", ctxs: ["helm"] })).toBe("helm");
    expect(sectionFor({ title: "x", ctxs: ["text"] })).toBe("text");
    expect(sectionFor({ title: "x", ctxs: ["table"] })).toBe("lists");
    expect(sectionFor({ title: "x", ctxs: [] })).toBe("start");
  });

  it("refuses a start path that is too short or cannot be decoded, and labels a cluster's overview", () => {
    expect(isValidStartPath("/ns/")).toBe(false);
    expect(isValidStartPath("/ns/%zz/pods")).toBe(false);
    expect(describeStartPath("/c/prod/ns/_/overview")).toBe("Overview (@prod)");
  });
});

describe("pressKey", () => {
  it("sends an Alt chord with the physical key code", () => {
    const sent: Record<string, unknown>[] = [];
    vi.stubGlobal(
      "KeyboardEvent",
      class {
        constructor(type: string, init: Record<string, unknown>) {
          Object.assign(this, { type }, init);
        }
      },
    );
    vi.stubGlobal("document", { dispatchEvent: (e: Record<string, unknown>) => sent.push(e) });
    for (const k of ["A-1", "A-t", "A-\\", "A-Enter"]) pressKey(k);
    expect(sent.map((e) => [e.key, e.code, e.altKey])).toEqual([
      ["1", "Digit1", true],
      ["t", "KeyT", true],
      ["\\", "Backslash", true],
      ["Enter", "Enter", true],
    ]);
  });
});

describe("statistics requests", () => {
  it("ask the admin endpoints and read an empty answer as empty", async () => {
    const calls: string[] = [];
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${path}`);
      return new Response("{}");
    });
    expect((await getEvents({} as never)).events).toEqual([]);
    await deleteEvents("a b");
    expect((await getUsers("24h")).users).toEqual([]);
    await getUserPage("a b", "7d");
    expect(calls[0]).toContain("/api/admin/stats/events");
    expect(calls[1]).toBe("DELETE /api/admin/stats/events/a%20b");
    expect(calls[2]).toContain("/api/admin/stats/users?");
    expect(calls[3]).toContain("/api/admin/stats/users/a%20b");
  });
});

describe("commands, crumbs and toasts", () => {
  it("say how :term is used and name the traffic crumb", () => {
    expect(parseCommand("term extra", new Registry(DISCOVERY))).toEqual({ kind: "error", message: expect.stringContaining("usage: :term") });
    expect(crumbsFor({ stack: [], route: { ns: "_all", resource: "traffic" } } as never).map((c) => c.label).join("/")).toContain("traffic");
  });

  it("say whether the traffic map is on after its settings are saved", () => {
    expect(saveFlashText("prod", ["traffic", "rightsizing"], { traffic: "Traffic", rightsizing: "Right-sizing" }, { trafficEnabled: true }).text).toContain("traffic map is on");
  });
});

describe("focusables", () => {
  it("is empty without a query, and leaves out hidden, unreachable and invisible controls", () => {
    expect(focusables({} as HTMLElement)).toEqual([]);
    const el = (o: Record<string, unknown>) => ({ offsetParent: {}, hasAttribute: () => false, getAttribute: () => null, tabIndex: 0, ...o });
    const shown = el({});
    const fixed = el({ offsetParent: null, fixed: true });
    const list = [el({ hasAttribute: () => true }), el({ tabIndex: -1 }), el({ getAttribute: () => "-1" }), el({ offsetParent: null }), shown, fixed];
    vi.stubGlobal("getComputedStyle", (e: { fixed?: boolean }) => ({ position: e.fixed ? "fixed" : "static" }));
    expect(focusables({ querySelectorAll: () => list } as unknown as HTMLElement)).toEqual([shown, fixed]);
  });
});

describe("the stored time zone at start", () => {
  it("is read back, and ignored when it is padded, unknown or unreadable", async () => {
    const load = async (raw: () => string | null) => {
      vi.resetModules();
      vi.stubGlobal("localStorage", { getItem: (k: string) => (k === "k9w.timezone" ? raw() : null), setItem() {}, removeItem() {} });
      return import("./timezone");
    };
    expect((await load(() => "browser")).personalTimezone()).toBe("browser");
    expect((await load(() => "Europe/Paris")).personalTimezone()).toBe("Europe/Paris");
    expect((await load(() => " UTC ")).personalTimezone()).toBe("");
    expect(
      (
        await load(() => {
          throw new Error("blocked");
        })
      ).personalTimezone(),
    ).toBe("");
  });
});

describe("alert groups and debug image lists", () => {
  it("shows the worst severity of a group", () => {
    const alert = (severity: string) => ({ labels: { alertname: "a", severity }, annotations: {}, startsAt: "2026-01-01T00:00:00Z", status: { state: "active", silencedBy: [], inhibitedBy: [] }, fingerprint: severity });
    const rows = groupRows([{ labels: {}, receiver: { name: "r" }, alerts: [alert("warning"), alert("critical")] } as never], { text: "" } as never);
    expect(JSON.stringify(rows)).toContain("critical");
  });

  it("names the problem of a list as a whole", () => {
    expect(debugImageListProblem(JSON.stringify(Array.from({ length: 100 }, (_, i) => ({ image: `img${i}:1`, description: "" }))))).not.toBe("");
  });
});

describe("alerts that leave fields out", () => {
  const bare = (fingerprint: string, over: Record<string, unknown> = {}) => ({ fingerprint, labels: {}, ...over }) as any;

  it("orders unnamed alerts of no known severity by fingerprint, after the ranked ones", () => {
    const crit = bare("c", { labels: { severity: "critical" }, status: {} });
    const odd = bare("a", { labels: { severity: "page" } });
    expect(sortAlerts([bare("b"), odd, crit]).map((a) => a.fingerprint)).toEqual(["c", "a", "b"]);
    expect(sortAlerts([bare("z"), bare("y")]).map((a) => a.fingerprint)).toEqual(["y", "z"]);
  });

  it("names a row by its fingerprint and says the age is unknown", () => {
    const [row] = alertRows([bare("f1")], NO_FILTER, 0);
    expect(row).toMatchObject({ uid: "f1", ns: "", name: "f1" });
    expect(row!.cells[5]).toBe("<unknown>");
  });

  it("builds a group without receiver, labels or alerts", () => {
    expect(groupRows([{} as any], NO_FILTER, 0)).toEqual([]);
    const g = { alerts: [bare("1"), bare("2", { status: { silencedBy: ["s"] } })] } as any;
    const [row] = groupRows([g], NO_FILTER, 0);
    expect(row).toMatchObject({ uid: "|", name: "|", ns: "" });
    expect(row!.cells.slice(0, 2)).toEqual(["mixed", ""]);
    expect(alertOfRow(groupKey(g), [], [g])!.fingerprint).toBe("1");
    expect(alertOfRow("|", [], [{} as any])).toBeUndefined();
  });

  it("cuts an over-long label in the question for the assistant", () => {
    const text = askAboutAlert(bare("f", { labels: { note: "x".repeat(400) } }));
    expect(text).toContain(`note: ${"x".repeat(300)}…`);
    expect(text).not.toContain("x".repeat(301));
  });
});

describe("groups of alerts that share no severity or labels", () => {
  it("keeps an unknown severity and blank columns", () => {
    const a = (sev: string, ns?: string) => ({ labels: { severity: sev, ...(ns ? { namespace: ns } : {}) }, annotations: {}, startsAt: "bad", status: { state: "active", silencedBy: [], inhibitedBy: [] }, fingerprint: sev });
    const [row] = groupRows([{ receiver: { name: "r" }, alerts: [a("odd", "x"), a("odder")] } as never], NO_FILTER, 0);
    expect(["odd", "odder"]).toContain(row!.cells[1]);
    expect(row!.ns).toBe("");
    const [same] = groupRows([{ receiver: { name: "r" }, alerts: [a("odd"), a("odd")] } as never], NO_FILTER, 0);
    expect(same!.ns).toBe("");
  });
});
