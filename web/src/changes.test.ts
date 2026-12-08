import { afterEach, describe, expect, it, vi } from "vitest";
import { authorText, changeRows, changeText, getHistory, getSecretHistory, historyNote, putSecretHistory, restoreVersion, timeText, type ObjectHistory, type ObjectVersion } from "./changes";
import { BINDINGS } from "./keys";
import { disabledReason, isHistoryRes } from "./writes";

const v = (more: Partial<ObjectVersion>): ObjectVersion => ({ id: "a", time: "2026-01-02T03:04:05Z", user: "", changes: [], hash: "h", yaml: "a: 1\n", ...more });

afterEach(() => vi.unstubAllGlobals());

describe("change history texts", () => {
  it("names the author", () => {
    expect(authorText(v({ user: "alice", via: "scale" }))).toBe("alice (scale)");
    expect(authorText(v({ user: "alice" }))).toBe("alice");
    expect(authorText(v({ manager: "helm" }))).toBe("outside k9w (helm)");
    expect(authorText(v({}))).toBe("outside k9w");
    expect(authorText(v({ baseline: true, manager: "helm" }))).toBe("-");
  });

  it("summarises the change and lists rows", () => {
    expect(changeText(v({ changes: ["spec.replicas 3→5", "data.k added"] }))).toBe("spec.replicas 3→5, data.k added");
    expect(changeText(v({}))).toBe("changed");
    expect(changeText(v({ baseline: true }))).toBe("oldest known state");
    expect(timeText("2026-01-02T03:04:05Z")).toMatch(/^2026-01-0\d \d\d:\d\d:05$/);
    expect(timeText("nonsense")).toBe("nonsense");
    const rows = changeRows("default", [v({ id: "x", user: "bob", changes: ["data.k changed"] })]);
    expect(rows[0]!.name).toBe("x");
    expect(rows[0]!.cells.slice(1)).toEqual(["bob", "data.k changed"]);
  });

  it("says what is not recorded", () => {
    const h = (more: Partial<ObjectHistory>): ObjectHistory => ({ recording: true, restorable: true, versions: [], ...more });
    expect(historyNote(h({ watch: "ok" }), "configmaps")).toBeNull();
    expect(historyNote(h({ watch: "forbidden" }), "secrets")).toContain("history of secrets is not recorded: k9w may not watch it");
    expect(historyNote(h({ watch: "unavailable" }), "jobs")).toContain("not seen");
    expect(historyNote(h({ recording: false, reason: "disabled" }), "jobs")).toContain("turned off");
    expect(historyNote(h({ recording: false, reason: "remote" }), "jobs")).toContain("k9w runs in");
    expect(historyNote(h({ recording: false, reason: "own" }), "jobs")).toContain("own objects");
    expect(historyNote(h({ recording: false }), "jobs")).toContain("nothing is recorded");
  });
});

describe("change history rules", () => {
  it("knows the kinds, the key and who can restore", () => {
    expect(isHistoryRes({ group: "apps", resource: "deployments" })).toBe(true);
    expect(isHistoryRes({ group: "", resource: "secrets" })).toBe(true);
    expect(isHistoryRes({ group: "apps", resource: "replicasets" })).toBe(false);
    expect(isHistoryRes({ group: "", resource: "pods" })).toBe(false);
    expect(BINDINGS.find((b) => b.ctx === "changes")?.keys).toEqual(["H"]);
    const cm = { group: "", resource: "configmaps" };
    expect(disabledReason("restore", cm, { readOnly: false } as never)).toBeNull();
    expect(disabledReason("restore", cm, { readOnly: true } as never)).toContain("read-only");
    expect(disabledReason("restore", { group: "", resource: "secrets" }, { readOnly: false } as never)).toContain("not recorded");
  });
});

describe("change history requests", () => {
  it("reads and restores", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({ recording: true, versions: [] }), { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetch);
    await expect(getHistory("_/v1/configmaps/default/cm")).resolves.toEqual({ recording: true, versions: [] });
    await restoreVersion("_/v1/configmaps/default/cm", "id1", "h1");
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls[0]![0]).toContain("/api/history/_/v1/configmaps/default/cm");
    expect(calls[1]![0]).toContain("/api/restore/_/v1/configmaps/default/cm");
    expect(calls[1]![1].method).toBe("POST");
    expect(calls[1]![1].body).toBe(JSON.stringify({ version: "id1", current: "h1" }));

    await getSecretHistory();
    await getSecretHistory({ background: true });
    await putSecretHistory(true);
    expect(calls[2]![0]).toContain("/api/admin/history");
    expect((calls[3]![1].headers as Record<string, string>)["X-K9w-Background"]).toBe("1");
    expect(calls[4]![1].method).toBe("PUT");
    expect(calls[4]![1].body).toBe(JSON.stringify({ secrets: true }));
  });
});

describe("the Secret history notes", () => {
  const h = { recording: false, restorable: false, versions: [] };
  it("says where to turn it on, and what k9w lacks", () => {
    expect(historyNote({ ...h, reason: "secrets_off" }, "secrets")).toBe("Secret history is off (Admin → Security → Record Secret history)");
    expect(historyNote({ ...h, reason: "secrets_forbidden" }, "secrets")).toContain("set history.secrets=true in the chart");
  });
});
