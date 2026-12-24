// The "Object storage" panel of the Backup section: the client's pure helpers, the model (status,
// list, cursor, manual run, polling), the panel, and the restore from the bucket (the key, the
// preview, the typed confirmation, the result), mounted with the DOM-less renderer.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import type { Binding } from "../../keys";
import { EnvCtx, type Env, type ViewHandle } from "../env";

const KEY = "AGE-SECRET-KEY-1" + "QPZRY9X8GF2TVDW0S3JN54KHCE6MUA7L".repeat(2).slice(0, 58);
const KEY2 = "AGE-SECRET-KEY-1" + "L7AUM6ECHK45NJ3S0WDVT2FG8X9YRZPQ".repeat(2).slice(0, 58);

const h = vi.hoisted(() => ({
  status: { enabled: false } as Record<string, unknown>,
  objects: [] as Record<string, unknown>[],
  statusError: undefined as Error | undefined,
  objectsError: undefined as Error | undefined,
  statusCalls: 0,
  objectCalls: 0,
  runs: 0,
  runError: undefined as Error | undefined,
  listGates: [] as Promise<void>[],
  previews: [] as { key: string; identity: string }[],
  previewError: undefined as Error | undefined,
  restores: [] as { key: string; identity: string; token: string; sha256: string; confirm: string }[],
  restoreError: undefined as Error | undefined,
  restoreResult: undefined as Record<string, unknown> | undefined,
  stepUps: 0,
  gate: undefined as Promise<void> | undefined,
  gotBack: 0,
}));

vi.mock("../../api", async (orig) => {
  const real = await orig<typeof import("../../api")>();
  return {
    ...real,
    getBackupSettings: async () => ({ settings: [], pending: null, file: "/data/settings.json", restartedAt: "t0" }),
  };
});

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getBackupInfo: async () => ({ mode: "local", dir: "/data", externalURL: "http://localhost:9114/", confirm: "restore", maxUpload: 64 << 20, previewTTL: 600, minPassphrase: 16, safetyOnDisk: true }),
    getBucketStatus: async () => {
      h.statusCalls++;
      if (h.statusError) throw h.statusError;
      return structuredClone(h.status);
    },
    getBucketObjects: async () => {
      h.objectCalls++;
      if (h.objectsError) throw h.objectsError;
      // The answer is what the bucket held when asked, even when it arrives late.
      const objects = structuredClone(h.objects);
      const gate = h.listGates.shift();
      if (gate) await gate;
      return { bucket: "k9w-backups", prefix: "k9w/", objects };
    },
    runBucketBackup: async () => {
      h.runs++;
      if (h.runError) throw h.runError;
      return { id: "run-1", trigger: "manual", started: "2026-12-02T10:00:00Z" };
    },
    previewBucket: async (key: string, identity: string) => {
      h.previews.push({ key, identity });
      if (h.gate) await h.gate;
      if (h.previewError) throw h.previewError;
      return bucketAnswer(key);
    },
    restoreBucket: async (key: string, identity: string, token: string, sha256: string, confirm: string) => {
      h.restores.push({ key, identity, token, sha256, confirm });
      if (h.gate) await h.gate;
      if (h.restoreError) throw h.restoreError;
      return h.restoreResult ?? restored();
    },
    waitForServer: async () => void h.gotBack++,
  };
});

// A write goes through the step-up: it counts, and a stepup_required answer is retried once.
vi.mock("../../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => {
    h.stepUps++;
    try {
      return await fn();
    } catch (e) {
      if ((e as { code?: string }).code === "stepup_required") {
        h.stepUps++;
        return fn();
      }
      throw e;
    }
  },
}));

import { ApiError } from "../../api";
import BackupSection, { bucketShown, ConfirmRestoreDialog, PreviewDialog } from "./BackupSection";
import { BucketRestoreDialog, bucketSections, fitBackupMessage, IdentityDialog, relative, runText, shortKey } from "./BucketPanel";
import type { CustomSection } from "../SettingsView";
import { bucketFailure, bucketURL, identityKeys, identityText, keyName, refusalText, runProgress, type BucketObject, type BucketPreviewAnswer, type BucketStatus } from "./api";
import { BUSY_MS, createBucketModel, IDLE_MS, restorable } from "./bucket";

const run = (over: Record<string, unknown> = {}) => ({ id: "r0", trigger: "schedule", by: "k9w-0", started: "2026-12-02T02:00:00Z", finished: "2026-12-02T02:00:05Z", ok: true, key: "k9w/k9w-backup-20261202-020000.k9wb", bytes: 2048, sha256: "ab".repeat(32), deleted: 1, ...over });

const enabled = (over: Record<string, unknown> = {}) => ({
  enabled: true,
  endpoint: "http://127.0.0.1:9000",
  bucket: "k9w-backups",
  prefix: "k9w/",
  credentials: "files",
  schedule: "0 2 * * *",
  keep: 14,
  conversations: true,
  recipients: ["age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"],
  nextRun: new Date(Date.now() + 3600_000).toISOString(),
  last: run(),
  lastOK: run(),
  ...over,
});

const objs = (): Record<string, unknown>[] => [
  { key: "k9w/k9w-backup-20261202-020000.k9wb", size: 2048, lastModified: "2026-12-02T02:00:05Z", kind: "scheduled", version: "v1.2.3" },
  { key: "k9w/safety/k9w-safety-20261201-101500.k9wb", size: 1024, lastModified: "2026-12-01T10:15:00Z", kind: "safety" },
  { key: "k9w/notes.txt", size: 12, lastModified: "2026-11-30T00:00:00Z", kind: "other" },
];

function bucketAnswer(key: string): BucketPreviewAnswer {
  const s = { mode: "local", dir: "/data", users: 1, admins: 1, clusters: 0, conversations: 0, aiKeys: 0, aiProviders: [], settings: false };
  return {
    key,
    sha256: "cd".repeat(32),
    token: "tok-" + key,
    expiresAt: "2026-12-02T10:25:00Z",
    safetyPrefix: "k9w/safety/",
    preview: {
      backup: { ...s, version: "v1.2.3", installation: "inst-same-0001" },
      current: { ...s, users: 2, version: "v1.2.3", installation: "inst-same-0001" },
      parts: [{ name: "users", action: "replace" }],
      warnings: ["Every session ends: everyone signs in again."],
      valuesDiff: [],
      sameInstallation: true,
      confirm: "restore",
    },
  };
}

const restored = () => ({
  written: ["users", "ai", "keys"],
  skipped: ["settings: not used in in-cluster mode"],
  lockReleased: true,
  safety: "s3://k9w-backups/k9w/safety/k9w-safety-20261202-101500.k9wb",
  safetySHA256: "ef".repeat(32),
});

const flush = () => vi.advanceTimersByTimeAsync(10);

function byId(root: Node, id: string): Node & { value: string } {
  const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
  const hit = all(root).find((n) => n.props.id === id);
  if (!hit) throw new Error(`no #${id}`);
  return hit as Node & { value: string };
}
const byAttr = (root: Node, attr: string) => {
  const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
  return all(root).find((n) => n.props[attr] !== undefined);
};
const overlay = (root: Node) => findAll(root, "div").find((n) => n.props["data-modal"] !== undefined)!;
const form = (root: Node) => findAll(root, "form")[0]!;
const submit = (root: Node) => form(root).props.onSubmit({ preventDefault() {} });
const errText = (root: Node) => textOf(findAll(root, "div").find((n) => n.props.class === "auth-err")!);
const key = (k: string) => ({ key: k, preventDefault() {}, stopPropagation() {}, target: {} });
// The test renderer leaves the entities of the labels as written.
const plain = (b: Node) => textOf(b).replace(/&lt;/g, "<").replace(/&gt;/g, ">");
const button = (root: Node, label: string) => findAll(root, "button").find((b) => plain(b).includes(label))!;

let view: ViewHandle | null = null;
const flash = vi.fn();
const env = { me: { groups: ["k9w:super-admin"] }, flash, back: vi.fn(), setView: (v: ViewHandle | null) => (view = v), router: { setGuard: () => () => undefined } } as unknown as Env;
const act = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);

function renderSections(opts: Parameters<typeof bucketSections>[0]): { root: Node; dispose: () => void; sections: CustomSection[] } {
  let sections: CustomSection[] = [];
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          sections = bucketSections(opts);
          return sections.map((sec) => {
            const box = createNode("section");
            box.props = { "aria-label": sec.title, ...(sec.data ?? {}) };
            const rows = (sec.rows ?? []).map((r) => {
              const row = createNode("div");
              row.props = { id: `set-row-${r.id}`, ...(r.data ?? {}), onClick: () => r.onActivate?.() };
              const btns = (r.actions ?? []).map((a) => {
                const b = createNode("button", a.icon);
                b.props = { "data-act": a.act, "aria-label": a.label, title: a.title, disabled: a.disabled, onClick: a.onClick };
                return b;
              });
              return [row, createNode("span", r.name), r.badge ?? null, r.help ?? null, r.meta ?? null, r.note ?? null, r.control ?? null, ...btns];
            });
            return [box, createNode("h3", sec.title), sec.before ?? null, ...rows, sec.after ?? null];
          });
        },
      }) as any,
    root,
  );
  return { root, dispose, sections };
}

function mount(c: (p: any) => unknown, props: Record<string, unknown> = {}): Node {
  const root = createNode("root");
  render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(c as any, props);
        },
      }) as any,
    root,
  );
  return root;
}

beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(h, { status: { enabled: false }, objects: [], statusError: undefined, objectsError: undefined, statusCalls: 0, objectCalls: 0, runs: 0, runError: undefined, previewError: undefined, restoreError: undefined, restoreResult: undefined, stepUps: 0, gate: undefined, gotBack: 0 });
  h.previews.length = 0;
  h.restores.length = 0;
  view = null;
  flash.mockClear();
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {} });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the client's helpers", () => {
  it("finds the age keys in what was pasted: the key, an identity file, or a file whose lines ran together", () => {
    expect(identityKeys(KEY)).toEqual([KEY]);
    expect(identityKeys(`# created: 2026-12-02T00:00:00Z\n# public key: age1abc\n${KEY}\n`)).toEqual([KEY]);
    // A password field takes one line: the pasted file arrives without its line breaks.
    expect(identityKeys(`# created: 2026-12-02T00:00:00Z# public key: age1abc${KEY}`)).toEqual([KEY]);
    expect(identityKeys(`${KEY}\n${KEY2}\n${KEY}`)).toEqual([KEY, KEY2]);
    expect(identityKeys("")).toEqual([]);
    expect(identityKeys("AGE-SECRET-KEY-1TOOSHORT")).toEqual([]);
    expect(identityKeys("age1qqqqqqqq public key only")).toEqual([]);
    expect(identityText([KEY, KEY2])).toBe(`${KEY}\n${KEY2}`);
  });

  it("names an object by its file and the bucket by its URL", () => {
    expect(keyName("k9w/safety/k9w-safety-1.k9wb")).toBe("k9w-safety-1.k9wb");
    expect(keyName("plain.k9wb")).toBe("plain.k9wb");
    expect(bucketURL({ bucket: "b", prefix: "k9w/" })).toBe("s3://b/k9w/");
  });

  it("gives the server's words for a refusal, with the wait only when they do not say it", () => {
    expect(refusalText(new ApiError(429, "backup_busy", "another backup runs; try again in a few seconds", 5), "x")).toBe("another backup runs; try again in a few seconds");
    expect(refusalText(new ApiError(429, "rate_limited", "slow down", 12), "x")).toBe("slow down (try again in 12 s)");
    expect(refusalText(new ApiError(429, "backup_running", "a backup is running", 30), "x")).toBe("a backup is running (try again in 30 s)");
    expect(refusalText(new Error("boom"), "fallback")).toBe("fallback");
  });

  it("reads the failure of a restore that started from its 500 body, and nothing else", () => {
    const body = { error: "restore_failed", message: "writing ai: boom", part: "ai", written: ["users"], lockReleased: false, safety: "s3://b/k9w/safety/s.k9wb", safetySHA256: "aa", safetyNote: "left out" };
    const f = bucketFailure(new ApiError(500, "500", "writing ai: boom", undefined, body));
    expect(f).toEqual({ message: "writing ai: boom", part: "ai", written: ["users"], lockReleased: false, safety: "s3://b/k9w/safety/s.k9wb", safetySHA256: "aa", safetyNote: "left out" });
    expect(bucketFailure(new ApiError(500, "500", "x", undefined, { error: { code: "internal", message: "x" } }))).toBeUndefined();
    expect(bucketFailure(new ApiError(409, "backup_changed", "x"))).toBeUndefined();
    expect(bucketFailure(new Error("x"))).toBeUndefined();
  });

  it("follows a run from its claim to its result", () => {
    const st = (o: Partial<BucketStatus>) => ({ enabled: true, ...o }) as BucketStatus;
    expect(runProgress(st({}), "a")).toBe("waiting");
    expect(runProgress(st({ running: { id: "a", trigger: "manual", at: "t", ttlSeconds: 1800 } }), "a")).toBe("running");
    expect(runProgress(st({ running: { id: "b", trigger: "schedule", at: "t", ttlSeconds: 1800 } }), "a")).toBe("waiting");
    expect(runProgress(st({ last: run({ id: "a" }) as never }), "a")).toBe("ok");
    expect(runProgress(st({ last: run({ id: "a", ok: false, error: "x" }) as never }), "a")).toBe("failed");
  });

  it("says when a time is, and what a run did", () => {
    expect(relative("2026-12-02T10:00:00Z", Date.parse("2026-12-02T09:00:00Z"))).toBe("in 60m");
    expect(relative("2026-12-02T08:00:00Z", Date.parse("2026-12-02T09:00:00Z"))).toBe("60m ago");
    expect(relative(undefined)).toBe("");
    expect(shortKey("age1" + "q".repeat(58))).toMatch(/^age1q{8}…q{6}$/);
    expect(runText(run() as never)).toContain("uploaded k9w/k9w-backup-20261202-020000.k9wb (2 KiB), 1 old removed");
    expect(runText(run({ ok: false, error: "put: HTTP 403 AccessDenied" }) as never)).toContain("failed: put: HTTP 403 AccessDenied");
    expect(runText(run({ trigger: "manual", by: "alice" }) as never)).toContain("run now on alice");
    expect(restorable({ key: "k9w/x.k9wb" } as BucketObject)).toBe(true);
    expect(restorable({ key: "k9w/notes.txt" } as BucketObject)).toBe(false);
    expect(restorable(undefined)).toBe(false);
  });
});

describe("the model", () => {
  it("not configured: it reads the status once, asks for no list, and runs nothing", async () => {
    const m = createBucketModel();
    await m.load();
    expect(m.status()).toEqual({ enabled: false });
    expect(h.objectCalls).toBe(0);
    expect(m.objects()).toEqual([]);
    await m.runNow();
    expect(h.runs).toBe(0);
    expect(m.run()).toBeNull();
    m.dispose();
  });

  it("configured: reads the list, keeps the cursor on its object after a refresh, and clamps it", async () => {
    h.status = enabled();
    h.objects = objs();
    const m = createBucketModel();
    await m.load();
    expect(m.objects().map((o) => o.kind)).toEqual(["scheduled", "safety", "other"]);
    m.move(1);
    expect(m.selected()?.kind).toBe("safety");
    m.move(10);
    expect(m.cursor()).toBe(2);
    m.move(-10);
    expect(m.cursor()).toBe(0);
    m.moveTo(1);
    // A newer backup comes on top: the cursor stays on the same object.
    h.objects = [{ key: "k9w/k9w-backup-20261203-020000.k9wb", size: 1, lastModified: "2026-12-03T02:00:00Z", kind: "scheduled" }, ...objs()];
    await m.load();
    expect(m.selected()?.key).toBe("k9w/safety/k9w-safety-20261201-101500.k9wb");
    m.dispose();
  });

  it("shows why the status or the list cannot be read, apart from each other", async () => {
    h.statusError = new ApiError(503, "backup_state_unavailable", "the state of the scheduled backups cannot be read; see the server log");
    const m = createBucketModel();
    await m.load();
    expect(m.error()).toContain("cannot be read");
    expect(m.status()).toBeNull();
    h.statusError = undefined;
    h.status = enabled();
    h.objectsError = new ApiError(502, "storage_error", "object storage: list: HTTP 403 AccessDenied");
    await m.load();
    expect(m.error()).toBe("");
    expect(m.listError()).toContain("AccessDenied");
    m.dispose();
  });

  it("run now: step-up, queued, running, done; the list is read again at the end", async () => {
    h.status = enabled({ last: run({ id: "r0" }) });
    h.objects = objs();
    const m = createBucketModel();
    await m.load();
    const listed = h.objectCalls;
    await m.runNow();
    expect(h.stepUps).toBe(1);
    expect(h.runs).toBe(1);
    expect(m.run()?.p).toBe("waiting");
    expect(m.busy()).toBe(true);
    // Busy: read again every 2 s.
    h.status = enabled({ running: { id: "run-1", trigger: "manual", by: "alice", at: "2026-12-02T10:00:00Z", ttlSeconds: 1800 }, last: run({ id: "r0" }) });
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    expect(m.run()?.p).toBe("running");
    h.status = enabled({ last: run({ id: "run-1", trigger: "manual", key: "k9w/k9w-backup-20261202-100001.k9wb" }) });
    h.objects = [{ key: "k9w/k9w-backup-20261202-100001.k9wb", size: 3000, lastModified: "2026-12-02T10:00:03Z", kind: "scheduled" }, ...objs()];
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    const r = m.run();
    expect(r?.p).toBe("done");
    expect(r?.p === "done" && r.run.key).toBe("k9w/k9w-backup-20261202-100001.k9wb");
    expect(h.objectCalls).toBeGreaterThan(listed);
    expect(m.objects()[0]?.size).toBe(3000);
    expect(m.busy()).toBe(false);
    // Idle: every 30 s.
    const calls = h.statusCalls;
    await vi.advanceTimersByTimeAsync(IDLE_MS - 100);
    expect(h.statusCalls).toBe(calls);
    await vi.advanceTimersByTimeAsync(200);
    expect(h.statusCalls).toBe(calls + 1);
    m.dispose();
  });

  it("a slow read of the list does not replace the answer of a newer one", async () => {
    h.status = enabled({ last: run({ id: "r0" }) });
    const old = objs();
    h.objects = old;
    const m = createBucketModel();
    await m.load();
    // A background read is slow (it saw the old list); a refresh asked for meanwhile is quick.
    let release!: () => void;
    h.listGates.push(new Promise<void>((r) => (release = r)));
    h.status = enabled({ last: run({ id: "r1" }) });
    const slow = m.load(true);
    await flush();
    h.objects = [{ key: "k9w/k9w-backup-20261202-100001.k9wb", size: 4000, lastModified: "2026-12-02T10:00:03Z", kind: "scheduled" }, ...old];
    await m.load();
    expect(m.objects()).toHaveLength(old.length + 1);
    release();
    await slow;
    await flush();
    expect(m.objects()).toHaveLength(old.length + 1);
    m.dispose();
  });

  it("run now: when another run's result replaced this one's between two reads, it says finished, not lost", async () => {
    h.status = enabled({ last: run({ id: "r0" }) });
    const m = createBucketModel();
    await m.load();
    await m.runNow();
    expect(m.run()?.p).toBe("waiting");
    // Its claim was never seen; a later run finished and is now the last one.
    h.status = enabled({ last: run({ id: "later", trigger: "schedule", started: "2026-12-02T10:00:04Z", finished: "2026-12-02T10:00:09Z" }) });
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    expect(m.run()?.p).toBe("finished");
    expect(m.busy()).toBe(false);
    m.dispose();
  });

  it("run now: an older last run and a run of another replica that is going on leave it waiting", async () => {
    h.status = enabled({ last: run({ id: "r0" }) });
    const m = createBucketModel();
    await m.load();
    await m.runNow();
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    expect(m.run()?.p).toBe("waiting");
    h.status = enabled({ running: { id: "other", trigger: "schedule", at: "2026-12-02T10:00:05Z", ttlSeconds: 1800 }, last: run({ id: "r1", finished: "2026-12-02T10:00:06Z" }) });
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    expect(m.run()?.p).toBe("waiting");
    m.dispose();
  });

  it("run now: a failed upload is the result, not an error of the call", async () => {
    h.status = enabled();
    const m = createBucketModel();
    await m.load();
    await m.runNow();
    h.status = enabled({ last: run({ id: "run-1", trigger: "manual", ok: false, key: "k9w/k9w-backup-x.k9wb", error: "object storage: put k9w/k9w-backup-x.k9wb: HTTP 403 AccessDenied: Access Denied" }) });
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    const r = m.run();
    expect(r?.p === "done" && r.run.ok).toBe(false);
    m.dispose();
  });

  it("run now: refused with the server's words (a run is going on; the step-up was cancelled)", async () => {
    h.status = enabled();
    const m = createBucketModel();
    await m.load();
    h.runError = new ApiError(429, "backup_running", "a backup to object storage is running (or a restore is); try again when it ends", 30);
    await m.runNow();
    expect(m.run()).toEqual({ p: "refused", message: "a backup to object storage is running (or a restore is); try again when it ends" });
    expect(m.busy()).toBe(false);
    // Once the refusal is gone, it can be asked again.
    h.runError = new ApiError(401, "stepup_required", "a two-factor verification is needed");
    await m.runNow();
    expect(h.stepUps).toBe(1 + 2);
    expect(m.run()?.p).toBe("refused");
    m.dispose();
  });

  it("run now: gives up waiting for a result after a while and says so, without stopping the reading", async () => {
    h.status = enabled();
    let t = 1_000_000;
    const m = createBucketModel(() => t);
    await m.load();
    await m.runNow();
    t += 13 * 60_000;
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    expect(m.run()?.p).toBe("lost");
    // The result shows up late: it is still taken.
    h.status = enabled({ last: run({ id: "run-1", trigger: "manual" }) });
    await m.load(true);
    expect(m.run()?.p).toBe("done");
    m.dispose();
  });

  it("a run another replica makes shows as busy; reading stops while paused and after dispose", async () => {
    h.status = enabled({ running: { id: "other", trigger: "schedule", at: "2026-12-02T02:00:00Z", ttlSeconds: 1800 } });
    const m = createBucketModel();
    await m.load();
    expect(m.busy()).toBe(true);
    await m.runNow();
    expect(h.runs).toBe(0);
    m.pause(true);
    const calls = h.statusCalls;
    await vi.advanceTimersByTimeAsync(IDLE_MS * 2);
    expect(h.statusCalls).toBe(calls);
    m.pause(false);
    await vi.advanceTimersByTimeAsync(BUSY_MS + 10);
    expect(h.statusCalls).toBe(calls + 1);
    m.dispose();
    await vi.advanceTimersByTimeAsync(IDLE_MS * 2);
    expect(h.statusCalls).toBe(calls + 1);
  });
});

describe("the panel", () => {
  it("not configured: says how to turn it on, with no button that would fail", async () => {
    const m = createBucketModel();
    await m.load();
    // Local mode, k9w:super-admin: c jumps to Object storage below; activating the row does too.
    let opened = 0;
    let r = renderSections({ m, now: Date.now(), onRestore() {}, onRun() {}, onRefresh() {}, onConfigure: () => void opened++ });
    let off = byAttr(r.root, "data-bucket-off")!;
    expect(textOf(off)).toContain("not configured");
    expect(textOf(off)).toContain("Press c to jump to Object storage");
    expect(textOf(off)).toContain("--backup-s3-bucket");
    expect(r.sections[0]!.rows![0]!.onActivate).toBeDefined();
    r.sections[0]!.rows![0]!.onActivate!();
    expect(opened).toBe(1);
    const jump = findAll(r.root, "button").find((b) => String(b.props.class ?? "").includes("banner-jump"))!;
    jump.props.onClick();
    expect(opened).toBe(2);
    expect(byAttr(r.root, "data-bucket-objects")).toBeUndefined();
    r.dispose();
    // A cluster: the Helm values; a cluster admin has no onActivate jump.
    r = renderSections({ m, now: Date.now(), inCluster: true, locked: true, onRestore() {}, onRun() {}, onRefresh() {}, onConfigure() {} });
    off = byAttr(r.root, "data-bucket-off")!;
    expect(textOf(off)).toContain("backup.objectStorage.enabled");
    expect(textOf(off)).not.toContain("c jumps");
    expect(r.sections[0]!.rows![0]!.onActivate).toBeUndefined();
    r.dispose();
    r = renderSections({ m, now: Date.now(), locked: true, onRestore() {}, onRun() {}, onRefresh() {}, onConfigure() {} });
    expect(textOf(byAttr(r.root, "data-bucket-off")!)).toContain("Only members of k9w:super-admin");
    expect(r.sections[0]!.rows![0]!.onActivate).toBeUndefined();
    r.dispose();
    m.dispose();
  });

  it("configured: the facts, a warning, the rows, and the row icon actions", async () => {
    h.status = enabled({ warning: "the last backup to object storage failed (2026-12-02T02:00:02Z): put: HTTP 403", last: run({ ok: false, error: "put: HTTP 403 AccessDenied", key: "k9w/k9w-backup-bad.k9wb" }) });
    h.objects = objs();
    const m = createBucketModel();
    await m.load();
    const onRestore = vi.fn();
    const onRun = vi.fn();
    const r = renderSections({ m, now: Date.now(), onRestore, onRun, onRefresh() {} });
    const text = textOf(r.root);
    expect(text).toContain("http://127.0.0.1:9000");
    expect(text).toContain("k9w-backups");
    expect(text).toContain("an access key from a mounted Secret");
    expect(text).toContain("0 2 * * *");
    expect(text).toContain("keeps the newest 14");
    expect(text).toContain("with the stored AI conversations");
    expect(text).toContain("failed: put: HTTP 403 AccessDenied");
    expect(textOf(byAttr(r.root, "data-bucket-warning")!)).toContain("failed");
    // Public keys only, shortened.
    expect(text).not.toContain("AGE-SECRET");
    const objRows = r.sections[1]!.rows!;
    expect(objRows.map((x) => x.data?.["data-kind"])).toEqual(["scheduled", "safety", "other"]);
    expect(objRows[0]!.name).toBe("k9w-backup-20261202-020000.k9wb");
    expect(text).toContain("v1.2.3");
    expect(objRows[1]!.name).toBe("safety/k9w-safety-20261201-101500.k9wb");
    const restoreBtns = findAll(r.root, "button").filter((b) => b.props["data-act"] === "restore");
    expect(restoreBtns).toHaveLength(3);
    restoreBtns[1]!.props.onClick();
    expect(onRestore).toHaveBeenCalledWith(expect.objectContaining({ key: "k9w/safety/k9w-safety-20261201-101500.k9wb" }));
    findAll(r.root, "button").find((b) => b.props["data-act"] === "run")!.props.onClick();
    expect(onRun).toHaveBeenCalledTimes(1);
    // A file that is not a backup has its restore icon disabled.
    expect(restoreBtns[2]!.props.disabled).toBe(true);
    r.dispose();
    m.dispose();
  });

  it("says a run is going on, and that the bucket has no backup yet", async () => {
    h.status = enabled({ last: undefined, lastOK: undefined, running: { id: "x", trigger: "manual", by: "k9w-0", at: "2026-12-02T10:00:00Z", ttlSeconds: 1800 } });
    const m = createBucketModel();
    await m.load();
    const r = renderSections({ m, now: Date.now(), onRestore() {}, onRun() {}, onRefresh() {} });
    expect(textOf(byAttr(r.root, "data-bucket-state")!)).toContain("running");
    expect(findAll(r.root, "button").find((b) => b.props["data-act"] === "run")!.props.disabled).toBe(true);
    expect(textOf(byAttr(r.root, "data-bucket-empty")!)).toContain("No backup in s3://k9w-backups/k9w/ yet");
    expect(textOf(byAttr(r.root, "data-bucket-last")!)).toBe("none yet");
    // Enter on the status row starts nothing while a run is going on.
    const onRun = vi.fn();
    const again = renderSections({ m, now: Date.now(), onRestore() {}, onRun, onRefresh() {} });
    again.sections[0]!.rows!.find((x) => x.actions?.some((a) => a.act === "run"))!.onActivate!();
    expect(onRun).not.toHaveBeenCalled();
    again.dispose();
    r.dispose();
    m.dispose();
  });
});

describe("the key dialog", () => {
  const obj = objs()[0] as unknown as BucketObject;

  it("needs an age key, sends only the keys, and clears the field when the preview came", async () => {
    const onPreview = vi.fn();
    const onCancel = vi.fn();
    const root = mount(IdentityDialog, { obj, onPreview, onCancel });
    const field = byId(root, "bk-identity");
    // Not a password field: a browser would offer to save the key. A masked textarea (CSS) instead.
    expect(field.tag).toBe("textarea");
    expect(field.props.type).toBeUndefined();
    expect(field.props.autocomplete).toBe("off");
    field.value = "";
    await submit(root);
    expect(errText(root)).toContain("no age secret key");
    field.value = "not a key";
    await submit(root);
    expect(h.previews).toHaveLength(0);
    field.value = `# created: 2026\n# public key: age1xyz\n${KEY}\n`;
    await submit(root);
    await flush();
    expect(h.previews).toEqual([{ key: obj.key, identity: KEY }]);
    expect(h.stepUps).toBe(1);
    expect(field.value).toBe("");
    expect(onPreview).toHaveBeenCalledTimes(1);
    expect(onPreview.mock.calls[0]![0].sha256).toBe("cd".repeat(64 / 2));
    expect(onPreview.mock.calls[0]![1]).toBe(KEY);
    expect(textOf(root)).toContain("k9w-backup-20261202-020000.k9wb");
    overlay(root).props.onKeyDown(key("Escape"));
    expect(onCancel).toHaveBeenCalled();
  });

  it("Enter in the field checks the key, Shift+Enter and the other keys do not; a pasted file keeps its lines", async () => {
    const onPreview = vi.fn();
    const root = mount(IdentityDialog, { obj, onPreview, onCancel() {} });
    const field = byId(root, "bk-identity");
    field.value = `# created: 2026\n# public key: age1xyz\n${KEY}\n`;
    const prevented = vi.fn();
    field.props.onKeyDown({ key: "Enter", shiftKey: true, preventDefault: prevented });
    field.props.onKeyDown({ key: "a", shiftKey: false, preventDefault: prevented });
    await flush();
    expect(h.previews).toHaveLength(0);
    field.props.onKeyDown({ key: "Enter", shiftKey: false, preventDefault: prevented });
    await flush();
    expect(prevented).toHaveBeenCalledTimes(1);
    expect(h.previews).toEqual([{ key: obj.key, identity: KEY }]);
  });

  it("shows the server's words: wrong key (cleared), busy and rate limit (kept, with the wait)", async () => {
    const root = mount(IdentityDialog, { obj, onPreview() {}, onCancel() {} });
    const field = byId(root, "bk-identity");
    field.value = KEY;
    h.previewError = new ApiError(400, "wrong_identity", "the backup is not encrypted to this key");
    await submit(root);
    await flush();
    expect(errText(root)).toContain("not encrypted to this key");
    expect(field.value).toBe("");
    field.value = KEY;
    h.previewError = new ApiError(429, "backup_busy", "another backup is being exported, uploaded, checked or restored on this server; try again in a few seconds", 5);
    await submit(root);
    await flush();
    expect(errText(root)).toBe("another backup is being exported, uploaded, checked or restored on this server; try again in a few seconds");
    expect(field.value).toBe(KEY);
    h.previewError = new ApiError(429, "rate_limited", "too many restores checked (5 a minute per administrator)", 20);
    await submit(root);
    await flush();
    expect(errText(root)).toBe("too many restores checked (5 a minute per administrator) (try again in 20 s)");
    h.previewError = new ApiError(502, "storage_error", "object storage: get k9w/x.k9wb: HTTP 403 AccessDenied");
    await submit(root);
    await flush();
    expect(errText(root)).toContain("AccessDenied");
    expect(field.value).toBe("");
  });

  it("stays open while the server downloads and checks, and forgets the key when it goes away", async () => {
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const onCancel = vi.fn();
    const onPreview = vi.fn();
    const root = mount(IdentityDialog, { obj, onPreview, onCancel });
    byId(root, "bk-identity").value = KEY;
    void submit(root);
    await flush();
    overlay(root).props.onKeyDown(key("Escape"));
    overlay(root).props.onMouseDown({ target: overlay(root), preventDefault() {} });
    expect(onCancel).not.toHaveBeenCalled();
    expect(errText(root)).toContain("being downloaded and checked");
    open();
    await flush();
    expect(onPreview).toHaveBeenCalledTimes(1);
  });
});

describe("the preview and the confirmation of a bucket restore", () => {
  const obj = objs()[0] as unknown as BucketObject;

  it("shows where the backup was downloaded from, and no waiting time", () => {
    const a = bucketShown(obj, bucketAnswer(obj.key));
    expect(a.file).toEqual({ name: "k9w-backup-20261202-020000.k9wb", size: 2048, sha256: "cd".repeat(32) });
    const root = mount(PreviewDialog, { a, from: "s3://k9w-backups/" + obj.key, onGo() {}, onCancel() {} });
    expect(textOf(byAttr(root, "data-bucket-source")!)).toContain("s3://k9w-backups/k9w/k9w-backup-20261202-020000.k9wb");
    expect(textOf(root)).not.toContain("This check waits until");
    expect(textOf(byAttr(root, "data-origin")!)).toContain("made by this installation");
  });

  it("says the safety backup goes to the bucket, not to the browser, and asks the typed word", () => {
    const onConfirm = vi.fn();
    const a = bucketShown(obj, bucketAnswer(obj.key));
    const root = mount(ConfirmRestoreDialog, { a, toBucket: "k9w/safety/", onConfirm, onCancel() {}, onBack() {} });
    const safety = byAttr(root, "data-bucket-safety")!;
    expect(textOf(safety)).toContain("k9w/safety/");
    expect(textOf(safety)).toContain("does not come down to this browser");
    expect(textOf(root)).not.toContain("comes down to this browser as a safety backup");
    submit(root);
    expect(onConfirm).not.toHaveBeenCalled();
    byId(root, "bk-word").props.onInput({ currentTarget: { value: "restore" } });
    submit(root);
    expect(onConfirm).toHaveBeenCalledWith("restore");
  });
});

describe("the restore dialog", () => {
  const base = { objKey: "k9w/k9w-backup-20261202-020000.k9wb", identity: KEY, token: "tok-1", sha256: "cd".repeat(32), word: "restore" };
  const phase = (root: Node) => byAttr(root, "data-restore-phase")!.props["data-restore-phase"];

  it("restores with the confirmation word, the preview's token and hash, behind a step-up, and waits for the server", async () => {
    const root = mount(BucketRestoreDialog, { ...base, onClose() {} });
    expect(phase(root)).toBe("running");
    await flush();
    expect(h.restores).toEqual([{ key: base.objKey, identity: KEY, token: "tok-1", sha256: base.sha256, confirm: "restore" }]);
    expect(h.stepUps).toBe(1);
    expect(phase(root)).toBe("done");
    const text = textOf(root);
    expect(text).toContain("Restored: users, ai, keys.");
    expect(text).toContain("not restored: settings: not used in in-cluster mode");
    expect(text).toContain("Everyone is signed out");
    expect(textOf(byAttr(root, "data-safety-file")!)).toBe("k9w-safety-20261202-101500.k9wb");
    expect(text).toContain("ef".repeat(32));
    expect(byAttr(root, "data-safety-note")).toBeUndefined();
    expect(h.gotBack).toBe(1);
    const signIn = byAttr(root, "data-signin")!;
    expect(signIn.props.disabled).toBe(false);
  });

  it("shows the note when recipients were left out of the safety backup", async () => {
    h.restoreResult = { ...restored(), safetyNote: "the safety backup is encrypted to the key that opened this backup and the first 15 of the 20 configured recipients" };
    const root = mount(BucketRestoreDialog, { ...base, onClose() {} });
    await flush();
    expect(textOf(byAttr(root, "data-safety-note")!)).toContain("first 15 of the 20");
  });

  it("leaves to the sign-in page, and Esc does that too once it is done; not while it runs", async () => {
    const replace = vi.fn();
    vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {}, location: { replace } });
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const onClose = vi.fn();
    const root = mount(BucketRestoreDialog, { ...base, onClose });
    await flush();
    overlay(root).props.onKeyDown(key("Escape"));
    expect(replace).not.toHaveBeenCalled();
    expect(textOf(root)).toContain("the restore is running");
    open();
    await flush();
    overlay(root).props.onKeyDown(key("Escape"));
    expect(replace).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
  });

  it("a refusal before anything is written says so, with the server's words; a busy server can be asked again", async () => {
    h.restoreError = new ApiError(429, "backup_busy", "another backup is being exported, uploaded, checked or restored on this server; try again in a few seconds", 5);
    const onClose = vi.fn();
    const root = mount(BucketRestoreDialog, { ...base, onClose });
    await flush();
    expect(phase(root)).toBe("refused");
    expect(textOf(root)).toContain("The restore did not start: another backup is being exported");
    expect(textOf(root)).toContain("Nothing was written.");
    h.restoreError = undefined;
    button(root, "<Try again>").props.onClick();
    await flush();
    expect(h.restores).toHaveLength(2);
    expect(phase(root)).toBe("done");

    // Not a thing to wait out: only Close.
    h.restoreError = new ApiError(409, "backup_changed", "the object is not the file the preview showed (it changed in the bucket): preview it again");
    const root2 = mount(BucketRestoreDialog, { ...base, onClose });
    await flush();
    expect(textOf(root2)).toContain("preview it again");
    expect(findAll(root2, "button").map(plain)).toEqual(["<Close>"]);
    button(root2, "<Close>").props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("a failure part way names what was written, the safety backup and the way back", async () => {
    h.restoreError = new ApiError(500, "500", "writing ai: boom", undefined, {
      error: "restore_failed",
      message: "writing ai: boom",
      part: "ai",
      written: ["users"],
      lockReleased: false,
      safety: "s3://k9w-backups/k9w/safety/k9w-safety-1.k9wb",
      safetySHA256: "aa".repeat(32),
    });
    const root = mount(BucketRestoreDialog, { ...base, onClose() {} });
    await flush();
    expect(phase(root)).toBe("failed");
    const text = textOf(root);
    expect(text).toContain("The restore failed writing ai: writing ai: boom");
    expect(text).toContain("Written: users.");
    expect(text).toContain("k9w restore --from s3://k9w-backups/k9w/safety/k9w-safety-1.k9wb --identity FILE");
    expect(text).toContain("k9w restore --unlock");
    expect(byAttr(root, "data-signin")).toBeDefined();
    expect(h.gotBack).toBe(0);
  });

  it("a failure before the first write: nothing written, close", async () => {
    h.restoreError = new ApiError(500, "500", "backup: cannot write the safety backup", undefined, { error: "restore_failed", message: "backup: cannot write the safety backup", written: [], lockReleased: true });
    const onClose = vi.fn();
    const root = mount(BucketRestoreDialog, { ...base, onClose });
    await flush();
    expect(textOf(root)).toContain("Nothing was written; the state is as it was.");
    button(root, "<Close>").props.onClick();
    expect(onClose).toHaveBeenCalled();
  });

  it("a lost connection is not a failure: the restore may have run, so it leads to the sign-in", async () => {
    h.restoreError = new ApiError(0, "network", "server unreachable");
    const root = mount(BucketRestoreDialog, { ...base, onClose() {} });
    await flush();
    expect(phase(root)).toBe("unknown");
    expect(textOf(root)).toContain("may have finished or stopped part way");
    expect(byAttr(root, "data-signin")).toBeDefined();
  });
});

describe("the section", () => {
  async function section(): Promise<Node> {
    const root = mount(BackupSection);
    await flush();
    return root;
  }
  const selectObj = (root: Node, idx: number) => byId(root, `set-row-bk-obj-${idx}`).props.onClick({ target: { closest: () => null } });

  it("not configured: the keys that need a bucket do nothing but say so", async () => {
    const root = await section();
    expect(textOf(root)).toContain("not configured");
    act("backupRun");
    expect(flash).toHaveBeenCalledWith("scheduled backups to object storage are not configured", "warn");
    act("settingEdit");
    expect(textOf(root)).not.toContain("Restore from the bucket");
    expect(h.runs).toBe(0);
  });

  it("Enter on a focused button presses that button instead of opening the restore", async () => {
    h.status = enabled();
    h.objects = objs();
    const root = await section();
    selectObj(root, 0);
    const click = vi.fn();
    view!.act({ action: "settingEdit" } as Binding, { target: { closest: (sel: string) => (sel.includes("button") ? { click } : null) } } as unknown as KeyboardEvent);
    expect(click).toHaveBeenCalledTimes(1);
    expect(textOf(root)).not.toContain("Age secret key");
    expect(flash).not.toHaveBeenCalled();
    // Not on a button (the list itself has the focus): Enter restores the bucket object under the cursor.
    view!.act({ action: "settingEdit" } as Binding, { target: { closest: () => null } } as unknown as KeyboardEvent);
    await flush();
    expect(click).toHaveBeenCalledTimes(1);
    expect(textOf(root)).toContain("Age secret key");
  });

  it("n runs a backup; j k move the cursor; Enter opens the key dialog for the object under it; a note is not restorable", async () => {
    h.status = enabled();
    h.objects = objs();
    const root = await section();
    expect(view!.ctxs).toContain("backup");
    act("backupRun");
    await flush();
    expect(h.runs).toBe(1);
    expect(textOf(byAttr(root, "data-bucket-run")!)).toContain("queued");
    // A run is going on: the key does nothing.
    act("backupRun");
    expect(flash).toHaveBeenCalledWith("a backup is running already", "warn");
    selectObj(root, 0);
    act("down");
    act("down");
    act("settingEdit");
    expect(flash).toHaveBeenCalledWith("not a backup file (.k9wb)", "warn");
    act("up");
    act("up");
    act("settingEdit");
    await flush();
    expect(textOf(root)).toContain("Restore from the bucket");
    expect(textOf(root)).toContain("k9w-backup-20261202-020000.k9wb");
    // With a dialog open the section's keys do nothing.
    act("backupRun");
    expect(h.runs).toBe(1);
  });

  it("the whole way: key, preview, confirmation, restore; the key is sent twice and kept only until the dialogs close", async () => {
    h.status = enabled();
    h.objects = objs();
    const root = await section();
    selectObj(root, 1);
    act("settingEdit");
    await flush();
    const obj = objs()[1]!;
    const field = byId(root, "bk-identity");
    field.value = KEY;
    await submit(root);
    await flush();
    expect(h.previews).toEqual([{ key: obj.key, identity: KEY }]);
    // The preview: nothing written yet, from the bucket.
    expect(textOf(root)).toContain("nothing written yet");
    expect(textOf(byAttr(root, "data-bucket-source")!)).toContain("s3://k9w-backups/k9w/safety/k9w-safety-20261201-101500.k9wb");
    expect(h.restores).toHaveLength(0);
    // <Restore…>, then Back and again, then the typed word.
    button(overlay(root), "<Restore…>").props.onClick();
    await flush();
    expect(textOf(root)).toContain("Restore: replace everything");
    button(root, "<Back>").props.onClick();
    await flush();
    expect(textOf(root)).toContain("nothing written yet");
    button(overlay(root), "<Restore…>").props.onClick();
    await flush();
    byId(root, "bk-word").props.onInput({ currentTarget: { value: "restore" } });
    submit(root);
    await flush();
    expect(h.restores).toEqual([{ key: obj.key, identity: KEY, token: "tok-" + obj.key, sha256: "cd".repeat(32), confirm: "restore" }]);
    expect(textOf(root)).toContain("Restored: users, ai, keys.");
    expect(h.stepUps).toBe(2); // the preview, the restore
  });

  it("Esc in the preview or the confirmation closes the dialogs and drops the key; nothing was restored", async () => {
    h.status = enabled();
    h.objects = objs();
    const root = await section();
    selectObj(root, 0);
    act("settingEdit");
    await flush();
    byId(root, "bk-identity").value = KEY;
    await submit(root);
    await flush();
    overlay(root).props.onKeyDown(key("Escape"));
    await flush();
    expect(textOf(root)).not.toContain("nothing written yet");
    expect(h.restores).toHaveLength(0);
    // A click outside closes the key dialog too.
    selectObj(root, 0);
    act("settingEdit");
    await flush();
    overlay(root).props.onMouseDown({ target: overlay(root), preventDefault() {} });
    await flush();
    expect(textOf(root)).not.toContain("Restore from the bucket");
  });

  it("r reads the status and the list again; the status is not read while a dialog is open", async () => {
    h.status = enabled();
    h.objects = objs();
    const root = await section();
    const s = h.statusCalls;
    const o = h.objectCalls;
    act("backupRefresh");
    await flush();
    expect(h.statusCalls).toBe(s + 1);
    expect(h.objectCalls).toBe(o + 1);
    selectObj(root, 0);
    act("settingEdit");
    await flush();
    const s2 = h.statusCalls;
    await vi.advanceTimersByTimeAsync(IDLE_MS * 3);
    expect(h.statusCalls).toBe(s2);
  });
});

describe("the model: late and lost answers", () => {
  it("a lost run that shows up running again is followed; one already running stays as it was", async () => {
    h.status = enabled();
    let t = 1_000_000;
    const m = createBucketModel(() => t);
    await m.load();
    await m.runNow();
    t += 13 * 60_000;
    await vi.advanceTimersByTimeAsync(BUSY_MS);
    expect(m.run()?.p).toBe("lost");
    h.status = enabled({ running: { id: "run-1", trigger: "manual", at: "2026-12-02T10:00:00Z", ttlSeconds: 1800 } });
    await m.load(true);
    expect(m.run()).toMatchObject({ p: "running", id: "run-1", since: t });
    t += 5_000;
    await m.load(true);
    expect(m.run()).toMatchObject({ p: "running", since: t - 5_000 });
    m.dispose();
  });

  it("drops a list read that fails after the model is gone, and moves no cursor in an empty list", async () => {
    h.status = enabled();
    h.objects = [];
    let fail!: (e: Error) => void;
    h.listGates.push(new Promise<void>((_, r) => (fail = r)));
    const m = createBucketModel();
    const p = m.load();
    await vi.advanceTimersByTimeAsync(0);
    m.dispose();
    fail(new Error("late"));
    await p;
    expect(m.listError()).toBe("");

    const m2 = createBucketModel();
    await m2.load();
    m2.moveTo(3);
    expect(m2.cursor()).toBe(0);
    m2.dispose();
  });
});

describe("the panel and dialogs: the remaining wordings", () => {
  function mountD(c: (p: any) => unknown, props: Record<string, unknown> = {}): { root: Node; dispose: () => void } {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(c as any, props);
          },
        }) as any,
      root,
    );
    return { root, dispose };
  }

  it("words a run with and without its replica, key, size and error", () => {
    const base = { id: "r", started: "2026-12-02T02:00:00Z" };
    expect(runText({ ...base, trigger: "manual", ok: true } as any)).toBe("-, run now: uploaded ");
    expect(runText({ ...base, trigger: "manual", by: "pod-1", ok: true, key: "k", bytes: 2048, deleted: 2, finished: "2026-12-02T02:00:05Z" } as any)).toMatch(/run now on pod-1: uploaded k \(2(\.0)? KiB\), 2 old removed$/);
    expect(runText({ ...base, trigger: "schedule", by: "pod-2", ok: false } as any)).toBe("-, scheduled on pod-2: failed: unknown error");
    expect(runText({ ...base, trigger: "schedule", ok: false, error: "x" } as any)).toBe("-, scheduled: failed: x");
  });

  it("the facts: no credentials named, a scheduled run going on, two keys; a run done without a key or an error", async () => {
    h.status = enabled({ credentials: undefined, recipients: ["age1aaaa", "age1bbbb"], running: { id: "other", trigger: "schedule", at: "2026-12-02T02:00:00Z", ttlSeconds: 1800 } });
    const m = createBucketModel();
    await m.load();
    const p = renderSections({ m, now: Date.now(), onRestore() {}, onRun() {}, onRefresh() {} });
    const text = textOf(p.root);
    expect(text).toContain("running (scheduled, since");
    expect(text).not.toContain(", on ");
    expect(text).toContain("2 age public keys");
    expect(text).toContain("age1aaaa, age1bbbb");
    expect(text).toContain("credentials: -");
    p.dispose();
    m.dispose();

    for (const [last, want] of [
      [{ id: "run-1", trigger: "manual", ok: true }, "Backup done:  ("],
      [{ id: "run-1", trigger: "manual", ok: false }, "The backup failed: unknown error"],
    ] as const) {
      h.status = enabled();
      const m2 = createBucketModel();
      await m2.load();
      await m2.runNow();
      h.status = enabled({ last });
      await m2.load(true);
      expect(m2.run()?.p).toBe("done");
      const q = renderSections({ m: m2, now: Date.now(), onRestore() {}, onRun() {}, onRefresh() {} });
      expect(textOf(q.root)).toContain(want);
      q.dispose();
      m2.dispose();
    }
  });

  it("the key dialog: a second submit while checking does nothing; closing it drops the answer", async () => {
    const obj = objs()[0] as unknown as BucketObject;
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const onPreview = vi.fn();
    const d = mountD(IdentityDialog, { obj, onPreview, onCancel() {} });
    byId(d.root, "bk-identity").value = KEY;
    void submit(d.root);
    void submit(d.root);
    await flush();
    expect(h.previews).toHaveLength(1);
    d.dispose();
    open();
    await flush();
    expect(onPreview).not.toHaveBeenCalled();
  });

  it("the restore: a 502 from the proxy is a lost answer; a failure with nothing written and the lock held; Esc after a failure that wrote", async () => {
    const base = { objKey: "k9w/x.k9wb", identity: KEY, token: "t", sha256: "cd".repeat(32), word: "restore" };
    const phase = (root: Node) => byAttr(root, "data-restore-phase")!.props["data-restore-phase"];
    h.restoreError = new ApiError(502, "502", "bad gateway");
    const a = mountD(BucketRestoreDialog, { ...base, onClose() {} });
    await flush();
    expect(phase(a.root)).toBe("unknown");
    a.dispose();

    h.restoreError = new ApiError(500, "500", "x", undefined, { error: "restore_failed", message: "x", written: [], lockReleased: false });
    const b = mountD(BucketRestoreDialog, { ...base, onClose() {} });
    await flush();
    expect(textOf(b.root)).toContain("Nothing was written; the state is as it was (the lock expires within 10 minutes).");
    b.dispose();

    const replace = vi.fn();
    vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {}, location: { replace } });
    h.restoreError = new ApiError(500, "500", "y", undefined, { error: "restore_failed", message: "y", written: ["users"], lockReleased: false });
    const onClose = vi.fn();
    const c = mountD(BucketRestoreDialog, { ...base, onClose });
    await flush();
    expect(phase(c.root)).toBe("failed");
    overlay(c.root).props.onKeyDown(key("Escape"));
    expect(replace).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    c.dispose();

    // Without window.addEventListener (e.g. non-browser environment), beforeunload guard is skipped cleanly
    vi.stubGlobal("window", { location: { replace } });
    h.restoreError = new ApiError(502, "502", "bad gateway");
    const d = mountD(BucketRestoreDialog, { ...base, onClose() {} });
    await flush();
    expect(phase(d.root)).toBe("unknown");
    d.dispose();
  });
});

describe("the panel: web identity and a cluster's unlocked hint", () => {
  it("names a web identity, and tells a super-admin in a cluster that c jumps to the values", async () => {
    h.status = enabled({ credentials: "web identity" });
    const m = createBucketModel();
    await m.load();
    const r1 = renderSections({ m, now: Date.now(), onRestore() {}, onRun() {}, onRefresh() {} });
    expect(textOf(r1.root)).toContain("a web identity token (IRSA)");
    r1.dispose();
    m.dispose();
    h.status = { enabled: false };
    const off = createBucketModel();
    await off.load();
    const r2 = renderSections({ m: off, now: Date.now(), inCluster: true, onRestore() {}, onRun() {}, onRefresh() {}, onConfigure() {} });
    expect(textOf(byAttr(r2.root, "data-bucket-off")!)).toContain("c jumps to the settings and Helm values snippet below.");
    r2.dispose();
    off.dispose();
  });

  it("rewrites self-referential Admin > Backup notices inside Backup", async () => {
    expect(fitBackupMessage("an access key set in Admin > Backup (local mode)")).toBe("an access key set in Object storage below (local mode)");
    h.status = enabled({ warning: "set it again in Admin > Backup" });
    const m = createBucketModel();
    await m.load();
    const r = renderSections({ m, now: Date.now(), onRestore() {}, onRun() {}, onRefresh() {} });
    expect(textOf(r.root)).toContain("set it again in Object storage below");
    expect(textOf(r.root)).not.toContain("Admin > Backup");
    r.dispose();
    m.dispose();
  });
});
