import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCsrfToken } from "../api";
import { finishStepUp, stepUpPending } from "../auth/stepup";
import { ACTION_TITLES, confirmBlock, countdown, cut, execute, isExpired, MISMATCH_TEXT, msLeft, parseGvr, PROPOSAL_HEADER, STALE_TEXT, targetOf, UNAVAILABLE_TEXT, writeCall } from "./propose";
import type { Card } from "./wire";

const NOW = Date.parse("2026-11-29T10:00:00Z");
const later = (ms: number) => new Date(NOW + ms).toISOString();

const base: Card = {
  id: "prop-123",
  kind: "scale",
  gvr: "apps/v1/deployments",
  namespace: "default",
  name: "web",
  replicasFrom: 1,
  replicasTo: 3,
  reason: "",
  risk: "",
  undo: "",
  executable: true,
  typeName: false,
  expires: later(600_000),
};

interface Call {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: string | undefined;
}

function fakeFetch(answers: (Response | (() => Response))[] = []) {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    calls.push({ url, method: init.method ?? "GET", headers: init.headers as Record<string, string>, body: init.body as string | undefined });
    const a = answers.shift();
    return a ? (typeof a === "function" ? a() : a) : new Response("{}", { status: 200 });
  });
  return calls;
}
const err = (status: number, code: string, message = code) => new Response(JSON.stringify({ error: { code, message } }), { status });

describe("carrying out a proposal", () => {
  beforeEach(() => setCsrfToken("csrf-1"));
  afterEach(() => {
    setCsrfToken("");
    vi.unstubAllGlobals();
  });

  it("scale: the existing scale call with the new count and the proposal header", async () => {
    const calls = fakeFetch();
    const r = await execute({ ...base, kind: "scale", replicasFrom: 1, replicasTo: 3 });
    expect(r).toEqual({ outcome: "done", detail: "" });
    expect(calls).toHaveLength(1);
    expect(calls[0]!.url).toBe("/api/scale/apps/v1/deployments/default/web");
    expect(calls[0]!.method).toBe("POST");
    expect(JSON.parse(calls[0]!.body!)).toEqual({ replicas: 3 });
    expect(calls[0]!.headers[PROPOSAL_HEADER]).toBe("prop-123");
    expect(calls[0]!.headers["X-CSRF-Token"]).toBe("csrf-1");
  });

  it("scale to zero is sent as zero", async () => {
    const calls = fakeFetch();
    await execute({ ...base, replicasTo: 0 });
    expect(JSON.parse(calls[0]!.body!)).toEqual({ replicas: 0 });
  });

  it("restart and delete use their existing calls", async () => {
    const calls = fakeFetch();
    await execute({ ...base, kind: "restart" });
    await execute({ ...base, kind: "delete", typeName: true });
    expect(calls.map((c) => [c.method, c.url])).toEqual([
      ["POST", "/api/restart/apps/v1/deployments/default/web"],
      ["DELETE", "/api/object/apps/v1/deployments/default/web"],
    ]);
    expect(calls.every((c) => c.headers[PROPOSAL_HEADER] === "prop-123")).toBe(true);
    expect(JSON.parse(calls[1]!.body!)).toEqual({});
  });

  it("core and cluster-scoped objects use the _ placeholders", async () => {
    const calls = fakeFetch();
    await execute({ ...base, kind: "delete", gvr: "v1/nodes", namespace: "", name: "n1" });
    await execute({ ...base, kind: "delete", gvr: "v1/pods", namespace: "kube-system", name: "p" });
    expect(calls.map((c) => c.url)).toEqual(["/api/object/_/v1/nodes/_/n1", "/api/object/_/v1/pods/kube-system/p"]);
  });

  it("apply: PUT with the proposed YAML byte for byte, in the editor's format", async () => {
    const after = "apiVersion: apps/v1\r\nkind: Deployment\n  spaces at the end   \n\n\ttabs and ünïcode ✓ \"quotes\" \\ back\n\n";
    const calls = fakeFetch();
    const r = await execute({ ...base, kind: "apply", before: "x", after });
    expect(r.outcome).toBe("done");
    expect(calls[0]!.method).toBe("PUT");
    expect(calls[0]!.url).toBe("/api/object/apps/v1/deployments/default/web?format=yaml");
    expect(calls[0]!.headers["Content-Type"]).toBe("application/json");
    expect(JSON.parse(calls[0]!.body!).yaml).toBe(after);
    expect(calls[0]!.headers[PROPOSAL_HEADER]).toBe("prop-123");
    // not forced: a conflict goes back to the assistant, not around the server
    expect(calls[0]!.url).not.toContain("force");
  });

  it("helm rollback: the existing rollback call with the target revision", async () => {
    const calls = fakeFetch();
    await execute({ ...base, kind: "helm_rollback", gvr: "", namespace: "prod", name: "shop", revisionFrom: 5, revisionTo: 3, typeName: true });
    expect(calls[0]!.url).toBe("/api/helm/prod/shop/rollback");
    expect(calls[0]!.method).toBe("POST");
    expect(JSON.parse(calls[0]!.body!)).toEqual({ revision: 3 });
    expect(calls[0]!.headers[PROPOSAL_HEADER]).toBe("prop-123");
  });

  it("connect: calls POST /api/connect/{ns}/{pod} and returns the server summary as detail", async () => {
    const calls = fakeFetch([
      new Response(JSON.stringify({ dns: "ok", tcp: "ok", tls: "ok", latencyMs: 11, summary: "DNS: ok, TCP: ok (11 ms), TLS: ok" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    ]);
    const r = await execute({
      ...base,
      kind: "connect",
      gvr: "v1/pods",
      namespace: "prod",
      name: "api-0",
      container: "app",
      host: "pg.db.svc",
      port: 5432,
      tls: true,
    });
    expect(calls[0]!.url).toBe("/api/connect/prod/api-0");
    expect(calls[0]!.method).toBe("POST");
    expect(JSON.parse(calls[0]!.body!)).toEqual({ container: "app", host: "pg.db.svc", port: 5432, tls: true });
    expect(calls[0]!.headers[PROPOSAL_HEADER]).toBe("prop-123");
    expect(r).toEqual({ outcome: "done", detail: "DNS: ok, TCP: ok (11 ms), TLS: ok" });
  });

  it("a 409 proposal_mismatch is reported as failed with a fixed text", async () => {
    fakeFetch([err(409, "proposal_mismatch", "request differs from the proposal")]);
    expect(await execute(base)).toEqual({ outcome: "failed", detail: MISMATCH_TEXT });
  });

  it("a 503 proposal_unavailable says nothing was changed", async () => {
    fakeFetch([err(503, "proposal_unavailable", "whatever the server said")]);
    expect(await execute(base)).toEqual({ outcome: "failed", detail: UNAVAILABLE_TEXT });
  });

  const applyCard: Card = { ...base, kind: "apply", gvr: "v1/configmaps", name: "cm", before: "a: 1\n", after: "a: 2\n" };

  it("a 409 apply_conflict returns the conflict state and is not reported as failed", async () => {
    const msg = "Apply failed with 1 conflict: conflict with \"kubectl\": .data.mode";
    const calls = fakeFetch([err(409, "apply_conflict", msg)]);
    const r = await execute(applyCard);
    expect(r).toEqual({ outcome: "failed", detail: msg, conflict: msg });
    expect(r.conflict).toBe(msg); // the caller keys on conflict: the proposal is still open
    expect(calls).toHaveLength(1);
    expect(calls[0]!.url).not.toContain("force");
  });

  it("the conflict state is only for an apply that was not forced", async () => {
    fakeFetch([err(409, "apply_conflict", "again")]);
    const r = await execute(applyCard, true);
    expect(r.conflict).toBeUndefined();
    expect(r.outcome).toBe("failed");
    fakeFetch([err(409, "apply_conflict", "not an apply")]);
    expect((await execute(base)).conflict).toBeUndefined();
  });

  it("the forced retry carries the same proposal header and the identical body, with force=true", async () => {
    const calls = fakeFetch([err(409, "apply_conflict", "conflict"), new Response("{}", { status: 200 })]);
    const first = await execute(applyCard);
    expect(first.conflict).toBe("conflict");
    expect(await execute(applyCard, true)).toEqual({ outcome: "done", detail: "" });
    expect(calls).toHaveLength(2);
    expect(calls[0]!.url).toBe("/api/object/_/v1/configmaps/default/cm?format=yaml");
    expect(calls[1]!.url).toBe(calls[0]!.url + "&force=true");
    expect(calls[1]!.method).toBe("PUT");
    expect(calls[1]!.body).toBe(calls[0]!.body);
    expect(JSON.parse(calls[1]!.body!)).toEqual({ yaml: "a: 2\n" });
    expect(calls[1]!.headers[PROPOSAL_HEADER]).toBe("prop-123");
    expect(calls[1]!.headers[PROPOSAL_HEADER]).toBe(calls[0]!.headers[PROPOSAL_HEADER]);
    expect(calls[1]!.headers["X-CSRF-Token"]).toBe(calls[0]!.headers["X-CSRF-Token"]);
  });

  it("a 409 proposal_stale makes the card unusable and reports failed with the server's text", async () => {
    fakeFetch([err(409, "proposal_stale", "the object changed after this proposal was made (resourceVersion 12 -> 15)")]);
    expect(await execute(applyCard)).toEqual({ outcome: "failed", detail: "the object changed after this proposal was made (resourceVersion 12 -> 15)" });
    expect(STALE_TEXT).toContain("changed after this proposal was made");
  });

  it("a 409 proposal_mismatch makes the card unusable, never a conflict", async () => {
    fakeFetch([err(409, "proposal_mismatch", "differs")]);
    const r = await execute(applyCard);
    expect(r).toEqual({ outcome: "failed", detail: MISMATCH_TEXT });
    expect(r.conflict).toBeUndefined();
  });

  it("other failures carry the user-facing error text", async () => {
    fakeFetch([err(403, "forbidden", "deployments.apps web is forbidden")]);
    const r = await execute(base);
    expect(r.outcome).toBe("failed");
    expect(r.detail).toBe("scale refused by Kubernetes (403): deployments.apps web is forbidden");
  });

  it("an unreachable server is a failure too", async () => {
    vi.stubGlobal("fetch", async () => {
      throw new TypeError("net");
    });
    const r = await execute(base);
    expect(r.outcome).toBe("failed");
    expect(r.detail).toContain("server unreachable");
  });

  it("a card that cannot be turned into a request fails without calling the server", async () => {
    const calls = fakeFetch();
    expect((await execute({ ...base, gvr: "nonsense" })).outcome).toBe("failed");
    expect((await execute({ ...base, kind: "scale", replicasTo: undefined })).outcome).toBe("failed");
    expect((await execute({ ...base, kind: "apply", after: undefined })).outcome).toBe("failed");
    expect(calls).toHaveLength(0);
  });

  it("a step-up is asked for, then the same request is repeated with the header", async () => {
    const calls = fakeFetch([err(401, "stepup_required")]);
    const p = execute(base);
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    finishStepUp(true);
    expect(await p).toEqual({ outcome: "done", detail: "" });
    expect(calls).toHaveLength(2);
    expect(calls.map((c) => c.headers[PROPOSAL_HEADER])).toEqual(["prop-123", "prop-123"]);
  });

  it("cancelling the step-up returns cancelled: true so the proposal can stay pending", async () => {
    fakeFetch([err(401, "stepup_required")]);
    const p = execute(base);
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    finishStepUp(false);
    const r = await p;
    expect(r.cancelled).toBe(true);
    expect(r.outcome).toBe("failed");
  });

  it("the detail never exceeds what the server takes", async () => {
    fakeFetch([err(500, "internal", "x".repeat(900))]);
    expect(Array.from((await execute(base)).detail)).toHaveLength(500);
    expect(cut("short")).toBe("short");
    expect(Array.from(cut("é".repeat(600)))).toHaveLength(500);
  });
});

describe("proposal facts", () => {
  it("parses wire gvrs", () => {
    expect(parseGvr("v1/pods")).toEqual({ group: "", version: "v1", resource: "pods" });
    expect(parseGvr("apps/v1/deployments")).toEqual({ group: "apps", version: "v1", resource: "deployments" });
    expect(parseGvr("_/v1/pods")).toEqual({ group: "", version: "v1", resource: "pods" });
    expect(parseGvr("")).toBeNull();
    expect(parseGvr("a/b/c/d")).toBeNull();
  });

  it("titles a card kind/namespace/name", () => {
    expect(targetOf(base)).toBe("deployments/default/web");
    expect(targetOf({ ...base, gvr: "v1/nodes", namespace: "", name: "n1" })).toBe("nodes/n1");
    expect(targetOf({ ...base, kind: "helm_rollback", gvr: "", namespace: "prod", name: "shop" })).toBe("helm/prod/shop");
    expect(ACTION_TITLES.apply).toBe("Apply");
  });

  it("counts down to the expiry and fails closed", () => {
    expect(msLeft(base, NOW)).toBe(600_000);
    expect(countdown(600_000)).toBe("10:00");
    expect(countdown(61_000)).toBe("1:01");
    expect(countdown(999)).toBe("0:01");
    expect(isExpired(base, NOW)).toBe(false);
    expect(isExpired({ expires: later(-1) }, NOW)).toBe(true);
    expect(isExpired({ expires: later(0) }, NOW)).toBe(true);
    expect(msLeft({ expires: "garbage" }, NOW)).toBe(0);
    expect(isExpired({ expires: "" }, NOW)).toBe(true);
  });

  it("confirm is blocked when not executable, expired, or the name is not typed", () => {
    expect(confirmBlock(base, "", NOW)).toBeNull();
    expect(confirmBlock({ ...base, executable: false, blocked: "server is read-only" }, "", NOW)).toBe("server is read-only");
    expect(confirmBlock({ ...base, executable: false }, "", NOW)).toContain("cannot");
    expect(confirmBlock({ ...base, expires: later(-1000) }, "", NOW)).toBe("expired");
    const del = { ...base, kind: "delete" as const, typeName: true };
    expect(confirmBlock(del, "", NOW)).toBe("type web to confirm");
    expect(confirmBlock(del, "we", NOW)).toBe("type web to confirm");
    expect(confirmBlock(del, "WEB", NOW)).toBe("type web to confirm");
    expect(confirmBlock(del, "web", NOW)).toBeNull();
    expect(confirmBlock({ ...del, expires: later(-1) }, "web", NOW)).toBe("expired");
  });
});

describe("propose remaining edge cases", () => {
  it("formats helm_rollback target, rejects missing revisionTo, and falls back to STALE_TEXT on empty message", async () => {
    expect(targetOf({ kind: "helm_rollback", gvr: "", namespace: "ns", name: "rel" })).toBe("helm/ns/rel");
    expect(() =>
      writeCall({
        id: "p1",
        kind: "helm_rollback",
        gvr: "",
        namespace: "ns",
        name: "rel",
        reason: "",
        risk: "",
        undo: "",
        executable: true,
        typeName: false,
        expires: new Date(Date.now() + 60_000).toISOString(),
      }),
    ).toThrow("revision");

    setCsrfToken("csrf-1");
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "proposal_stale", message: "" } }), { status: 409 }));
    const res = await execute({
      id: "p2",
      kind: "restart",
      gvr: "apps/v1/deployments",
      namespace: "default",
      name: "api",
      reason: "",
      risk: "",
      undo: "",
      executable: true,
      typeName: false,
      expires: new Date(Date.now() + 60_000).toISOString(),
    });
    expect(res).toEqual({ outcome: "failed", detail: STALE_TEXT });
    // No JSON body at all: the status text ("Conflict") is not shown either.
    vi.stubGlobal("fetch", async () => new Response("<html>", { status: 409, statusText: "Conflict" }));
    const card = {
      id: "p3",
      kind: "restart" as const,
      gvr: "apps/v1/deployments",
      namespace: "default",
      name: "api",
      reason: "",
      risk: "",
      undo: "",
      executable: true,
      typeName: false,
      expires: new Date(Date.now() + 60_000).toISOString(),
    };
    // A non-JSON 409 keeps the status as its code, so it is not a stale proposal: the generic write error.
    const plain = await execute(card);
    expect(plain.outcome).toBe("failed");
    expect(plain.detail).not.toBe(STALE_TEXT);
    vi.unstubAllGlobals();
    setCsrfToken("");
  });
});
