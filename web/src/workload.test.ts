import { afterEach, describe, expect, it, vi } from "vitest";
import {
  changedImages,
  containersOf,
  DRAIN_DEFAULTS,
  drainBody,
  drainFormError,
  getRollout,
  imageChanges,
  imageError,
  ndjson,
  planDrain,
  rolloutRows,
  runDrain,
  setImages,
  undoRollout,
  type DrainLine,
  type Revision,
} from "./workload";

const spec = { initContainers: [{ name: "init", image: "busybox:1" }], containers: [{ name: "app", image: "nginx:1" }] };
const both = [
  { name: "init", image: "busybox:1", init: true },
  { name: "app", image: "nginx:1", init: false },
];

describe("set image", () => {
  it("reads the containers of a pod, a workload and a CronJob, init containers first", () => {
    expect(containersOf({ group: "", resource: "pods" }, { spec })).toEqual(both);
    expect(containersOf({ group: "apps", resource: "deployments" }, { spec: { template: { spec } } })).toEqual(both);
    expect(containersOf({ group: "batch", resource: "cronjobs" }, { spec: { jobTemplate: { spec: { template: { spec } } } } })).toEqual(both);
    expect(containersOf({ group: "apps", resource: "deployments" }, {})).toEqual([]);
  });
  it("checks image references as the server does", () => {
    expect(imageError("registry.example.com:5000/a/b:1.2@sha256:abc")).toBeNull();
    for (const bad of ["", "a b", "a\n", "ảnh", "x".repeat(513)]) expect(imageError(bad), JSON.stringify(bad)).not.toBeNull();
    expect(imageError("x".repeat(512))).toBeNull();
  });
  it("sends only what changed", () => {
    expect(changedImages(both, ["busybox:1", "nginx:2"])).toEqual([{ name: "app", image: "nginx:2", init: false }]);
    expect(changedImages(both, ["busybox:1", "nginx:1"])).toEqual([]);
  });
});

describe("drain form", () => {
  it("defaults to the pods' own grace period, 2 minutes and DaemonSets ignored", () => {
    expect(drainFormError(DRAIN_DEFAULTS)).toBeNull();
    expect(drainBody(DRAIN_DEFAULTS, true)).toEqual({ dryRun: true, timeoutSeconds: 120, ignoreDaemonSets: true, deleteEmptyDirData: false, force: false });
    expect(drainBody({ ...DRAIN_DEFAULTS, grace: "30", force: true }, false)).toMatchObject({ gracePeriodSeconds: 30, force: true, dryRun: false });
  });
  it("bounds the grace period and the timeout", () => {
    for (const grace of ["0", "-1", "1.5", "86401", "x"]) expect(drainFormError({ ...DRAIN_DEFAULTS, grace }), grace).toMatch(/grace period/);
    for (const timeout of ["", "0", "601", "1m"]) expect(drainFormError({ ...DRAIN_DEFAULTS, timeout }), timeout).toMatch(/timeout/);
    expect(drainFormError({ ...DRAIN_DEFAULTS, grace: "1", timeout: "600" })).toBeNull();
  });
});

describe("drain stream", () => {
  afterEach(() => vi.unstubAllGlobals());
  const stream = (chunks: string[]) =>
    new Response(
      new ReadableStream({
        start(c) {
          for (const s of chunks) c.enqueue(new TextEncoder().encode(s));
          c.close();
        },
      }),
      { status: 200, headers: { "Content-Type": "application/x-ndjson" } },
    );

  it("splits lines and keeps what is unfinished", () => {
    expect(ndjson('{"a":1}\n\n{"b":')).toEqual({ lines: [{ a: 1 }], rest: '{"b":' });
  });
  it("reports each line, across chunk borders, and resolves with the last one", async () => {
    const f = vi.fn(async () =>
      stream(['{"type":"start","pods":[]}\n{"type":"po', 'd","pod":{"namespace":"a","name":"p","status":"evicted"}}\n', '{"type":"done","ok":true,"message":"drained"}\n']),
    );
    vi.stubGlobal("fetch", f);
    const seen: string[] = [];
    const done = await runDrain("core/v1/nodes/_/n1", DRAIN_DEFAULTS, new AbortController().signal, (l: DrainLine) => seen.push(l.type));
    expect(seen).toEqual(["start", "pod", "done"]);
    expect(done).toMatchObject({ ok: true, message: "drained" });
    const [url, init] = f.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/drain/core/v1/nodes/_/n1");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body as string)).toMatchObject({ dryRun: false, timeoutSeconds: 120 });
    expect(init.signal).toBeInstanceOf(AbortSignal);
  });
  it("a stream that ends without its last line has an unknown outcome", async () => {
    vi.stubGlobal("fetch", async () => stream(['{"type":"start"}\n']));
    await expect(runDrain("p", DRAIN_DEFAULTS, new AbortController().signal, () => {})).rejects.toMatchObject({ code: "outcome_unknown" });
  });
  it("a refusal is the error of the server", async () => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "drain_blocked", message: "nothing was changed" } }), { status: 409 }));
    await expect(runDrain("p", DRAIN_DEFAULTS, new AbortController().signal, () => {})).rejects.toMatchObject({ status: 409, code: "drain_blocked" });
  });
});

describe("rollout history", () => {
  const rev = (revision: number, image: string, current = false): Revision => ({
    revision,
    name: `web-${revision}`,
    created: "2026-01-01T00:00:00Z",
    images: [{ name: "app", image }],
    changeCause: "",
    current,
  });
  it("makes one row per revision", () => {
    const now = Date.parse("2026-01-02T00:00:00Z");
    expect(rolloutRows("ns", [rev(2, "nginx:2", true)], now)).toEqual([{ uid: "2", ns: "ns", name: "2", cells: [2, "yes", "24h", "nginx:2", "<none>"] }]);
  });
  it("says what a roll back changes", () => {
    const from = { ...rev(2, "nginx:2", true), images: [{ name: "app", image: "nginx:2" }, { name: "side", image: "s:1" }] };
    const to = { ...rev(1, "nginx:1"), images: [{ name: "app", image: "nginx:1" }, { name: "new", image: "n:1" }] };
    expect(imageChanges(from, to)).toEqual(["app: nginx:2 → nginx:1", "new: added with n:1", "side: removed"]);
    expect(imageChanges(from, from)).toEqual(["app: nginx:2 (unchanged)", "side: s:1 (unchanged)"]);
    expect(imageChanges(undefined, to)).toEqual(["app: added with nginx:1", "new: added with n:1"]);
  });

  it("covers fallback fields, rollout unknown age, and workload API helpers", async () => {
    expect(containersOf({ group: "", resource: "pods" }, { spec: { containers: [{}] } })).toEqual([{ name: "", image: "", init: false }]);
    const rows = rolloutRows("ns", [{ revision: 1, name: "r1", created: "bad", images: [], changeCause: "", current: false }], 0);
    expect(rows[0]!.cells[2]).toBe("<unknown>");
    expect(rows[0]!.cells[4]).toBe("<none>");

    const calls: string[] = [];
    vi.stubGlobal("fetch", async (url: string) => {
      calls.push(url);
      return new Response(JSON.stringify({ revisions: [], revision: 2, pods: [], unschedulable: false }));
    });
    await setImages("apps/v1/namespaces/ns/deployments/web", [{ name: "app", image: "nginx:2", init: false }]);
    await planDrain("v1/nodes/n1", DRAIN_DEFAULTS);
    await getRollout("apps/v1/namespaces/ns/deployments/web");
    await undoRollout("apps/v1/namespaces/ns/deployments/web", 2);
    expect(calls).toHaveLength(4);
    vi.unstubAllGlobals();
  });

  it("handles reader error in runDrain as outcome_unknown", async () => {
    vi.stubGlobal("fetch", async () => ({
      ok: true,
      status: 200,
      headers: new Headers(),
      body: {
        getReader: () => ({
          read: async () => {
            throw new Error("reset");
          },
        }),
      },
    }));
    await expect(runDrain("v1/nodes/n1", DRAIN_DEFAULTS, new AbortController().signal, () => {})).rejects.toThrow("outcome_unknown" in {} ? "" : "connection ended");
    vi.unstubAllGlobals();
  });
});
