import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../../keys";
import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "../env";
import * as backupApi from "./api";
import { createBucketModel } from "./bucket";
import { BucketRestoreDialog, bucketSections, RunNote } from "./BucketPanel";
import BackupSection, { PreviewDialog, RestoreDialog } from "./BackupSection";

const h = vi.hoisted(() => ({
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  releaseHold: vi.fn(),
  fetchMock: vi.fn(),
  windowListeners: new Map<string, Set<(e: any) => void>>(),
  replaceMock: vi.fn(),
}));

vi.mock("../../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  holdSessionLoss: () => h.releaseHold,
}));

function makeEnv(groups: string[] = ["k9w:super-admin"]) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const env = {
    me: { username: "admin", groups, mode: "local", inCluster: false, features: {}, csrfToken: "tok" },
    router: {
      route: () => ({ ns: "_", resource: "admin" }),
      navigate: vi.fn(),
      setGuard: () => () => {},
    },
    flash,
    back,
    setView: (v: ViewHandle | null) => {
      view = v;
    },
  } as unknown as Env;
  return { env, flash, back, view: () => view! };
}

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

function ndjsonResponse(lines: string[]) {
  const data = new TextEncoder().encode(lines.join("\n") + "\n");
  const stream = new ReadableStream({
    start(ctrl) {
      ctrl.enqueue(data);
      ctrl.close();
    },
  });
  return new Response(stream, { status: 200 });
}

beforeEach(() => {
  vi.useFakeTimers();
  h.withStepUp.mockImplementation((fn: () => Promise<unknown>) => fn());
  h.releaseHold.mockReset();
  h.fetchMock.mockReset();
  h.windowListeners.clear();
  h.replaceMock.mockReset();

  vi.stubGlobal("fetch", h.fetchMock);
  vi.stubGlobal("window", {
    addEventListener: (ev: string, fn: (e: any) => void) => {
      if (!h.windowListeners.has(ev)) h.windowListeners.set(ev, new Set());
      h.windowListeners.get(ev)!.add(fn);
    },
    removeEventListener: (ev: string, fn: (e: any) => void) => {
      h.windowListeners.get(ev)?.delete(fn);
    },
    location: { replace: h.replaceMock, origin: "https://k9w.local" },
  });
  vi.stubGlobal("navigator", {
    clipboard: { writeText: vi.fn().mockResolvedValue(undefined) },
  });
  vi.stubGlobal("URL", {
    createObjectURL: vi.fn(() => "blob:test"),
    revokeObjectURL: vi.fn(),
  });
  vi.stubGlobal("document", {
    activeElement: null,
    body: { appendChild: vi.fn() },
    querySelector: () => null,
    getElementById: () => ({ focus: vi.fn(), scrollIntoView: vi.fn() }),
    createElement: vi.fn(() => ({ href: "", download: "", rel: "", style: {}, click: vi.fn(), remove: vi.fn() })),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("backup/api.ts full coverage", () => {
  it("covers API client wrappers, saveBlob, sha256Hex, strength, readRestore null body, and waitForServer", async () => {
    h.fetchMock
      .mockResolvedValueOnce(jsonResponse({ mode: "local", dir: "/data", externalURL: "", confirm: "RESTORE", maxUpload: 1024, previewTTL: 300, safetyOnDisk: true, safetyDir: "/data" }))
      .mockResolvedValueOnce(new Response("zipdata", { status: 200, headers: { "Content-Disposition": 'attachment; filename="b.k9wb"' } }))
      .mockResolvedValueOnce(jsonResponse({ token: "t1", expiresAt: "2026-12-06T00:00:00Z", file: { name: "f", size: 1, sha256: "a" }, preview: { parts: [], valuesDiff: [], confirm: "RESTORE" } }))
      .mockResolvedValueOnce(jsonResponse({}))
      .mockResolvedValueOnce(new Response("ok", { status: 200 }))
      .mockResolvedValueOnce(jsonResponse({ enabled: true }))
      .mockResolvedValueOnce(jsonResponse({ objects: [] }))
      .mockResolvedValueOnce(jsonResponse({ id: "r1", trigger: "manual", started: "2026-12-05T00:00:00Z" }))
      .mockResolvedValueOnce(jsonResponse({ key: "k", token: "t", sha256: "s", preview: {} }))
      .mockResolvedValueOnce(jsonResponse({ ok: true, written: [], lockReleased: true, safety: "s", safetySHA256: "h" }));

    await backupApi.getBackupInfo();
    const exp = await backupApi.exportBackup("passphrase-123456", true);
    expect(exp.name).toBe("b.k9wb");
    await backupApi.previewBackup(new File(["x"], "a.k9wb"), "pass");
    await backupApi.cancelPreview("t1");
    await backupApi.startRestore("t1", "RESTORE");
    await backupApi.getBucketStatus();
    await backupApi.getBucketObjects();
    await backupApi.runBucketBackup();
    await backupApi.previewBucket("k", "id");
    await backupApi.restoreBucket("k", "id", "t", "s", "RESTORE");

    // readRestore with null body
    const nullRes = await backupApi.readRestore(new Response(null), () => {});
    expect(nullRes.unknown).toBe(true);

    // saveBlob
    backupApi.saveBlob(new Blob(["abc"]), "x.k9wb");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:test");

    // sha256Hex with and without subtle
    const hex = await backupApi.sha256Hex(new Blob(["hello"]));
    expect(hex).toMatch(/^[0-9a-f]{64}$/);
    vi.stubGlobal("crypto", {});
    expect(await backupApi.sha256Hex(new Blob(["hello"]))).toBe("");

    // strength: non-ASCII + fair level (60..89 bits)
    expect(backupApi.strength("café-1234567890-!").level).toBeGreaterThanOrEqual(2);
    expect(backupApi.strength("aaaaaaaaaaaaaaaa").level).toBe(1);
    expect(backupApi.strength("abcdefghijklmnop").level).toBe(2);

    // waitForServer: 503 -> throw -> 200 (default wait & alive)
    h.fetchMock
      .mockResolvedValueOnce(new Response("", { status: 503 }))
      .mockRejectedValueOnce(new Error("reloading"))
      .mockResolvedValueOnce(new Response("{}", { status: 200 }));
    const pWait = backupApi.waitForServer();
    await vi.advanceTimersByTimeAsync(2000);
    await vi.advanceTimersByTimeAsync(2000);
    await pWait;

    // waitForServer: timeout after 120s
    h.fetchMock.mockResolvedValue(new Response("", { status: 503 }));
    const pTimeout = backupApi.waitForServer(() => true, async (ms) => {
      vi.advanceTimersByTime(ms);
    });
    await pTimeout;
  });
});

describe("backup/bucket.ts stale/disposed paths", () => {
  it("handles load/runNow after dispose and stale responses", async () => {
    let res1!: (v: Response) => void;
    let rej2!: (e: unknown) => void;
    h.fetchMock
      .mockImplementationOnce(() => new Promise<Response>((r) => (res1 = r)))
      .mockImplementationOnce(() => new Promise<Response>((_, rej) => (rej2 = rej)));

    const m = createBucketModel();
    const p1 = m.load(false);
    const p2 = m.load(false);
    m.dispose();
    res1(jsonResponse({ enabled: true }));
    rej2(new Error("fail"));
    await Promise.all([p1, p2]);
    // load after dispose is a no-op
    await m.load(false);

    // load while paused hits schedule() early return
    h.fetchMock.mockResolvedValueOnce(jsonResponse({ enabled: false }));
    const m4 = createBucketModel();
    m4.pause(true);
    await m4.load(false);
    m4.dispose();

    // runNow disposed before resolve and before reject
    h.fetchMock.mockResolvedValueOnce(jsonResponse({ enabled: true })).mockResolvedValueOnce(jsonResponse({ objects: [] }));
    const m2 = createBucketModel();
    await m2.load(false);
    let resRun!: (v: Response) => void;
    h.fetchMock.mockImplementationOnce(() => new Promise<Response>((r) => (resRun = r)));
    const pr1 = m2.runNow();
    m2.dispose();
    resRun(jsonResponse({ id: "r1", trigger: "manual", started: "2026-12-05T00:00:00Z" }));
    await pr1;

    h.fetchMock.mockResolvedValueOnce(jsonResponse({ enabled: true })).mockResolvedValueOnce(jsonResponse({ objects: [] }));
    const m3 = createBucketModel();
    await m3.load(false);
    let rejRun!: (e: unknown) => void;
    h.fetchMock.mockImplementationOnce(() => new Promise<Response>((_, rej) => (rejRun = rej)));
    const pr2 = m3.runNow();
    m3.dispose();
    rejRun(new Error("fail"));
    await pr2;
  });
});

describe("inline storage settings remaining paths", () => {
  it("covers test error, double-test warn, test row icon click, and helm copy success/failure", async () => {
    const { env, flash } = makeEnv();
    h.fetchMock.mockImplementation(async (url: string) => {
      const path = String(url).split("?")[0]!;
      if (path.endsWith("/api/admin/backup")) return jsonResponse({ mode: "local", dir: "/data", externalURL: "", confirm: "RESTORE", maxUpload: 1024, previewTTL: 300, safetyOnDisk: true });
      if (path.endsWith("/api/admin/backup/bucket")) return jsonResponse({ enabled: false });
      if (path.endsWith("/api/admin/backup/settings")) {
        return jsonResponse({
          settings: [{ key: "backup-s3-bucket", group: "backup", kind: "string", value: "b", default: "", source: "web", confirm: false, help: "" }],
          restartedAt: "t1",
          file: "/data/s.json",
          pending: null,
          helm: "backup:\n  s3:\n    bucket: b\n",
        });
      }
      if (path.endsWith("/api/admin/users")) return jsonResponse({ groups: [], users: [] });
      throw new Error(`unexpected ${path}`);
    });

    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(BackupSection as any, {});
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    // Click test row icon while inflight -> second test warns; then reject -> error banner
    let rejTest!: (e: unknown) => void;
    h.fetchMock.mockImplementationOnce(() => new Promise<Response>((_, rej) => (rejTest = rej)));
    const testBtn = findAll(root, "button").find((b) => b.props["data-act"] === "test")!;
    testBtn.props.onClick({ stopPropagation: vi.fn() });
    testBtn.props.onClick({ stopPropagation: vi.fn() });
    expect(flash).toHaveBeenLastCalledWith("a test is running", "warn");
    rejTest(new Error("s3 timeout"));
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("server unreachable");

    // Copy Helm values icon: success then failure
    const copyBtn = findAll(root, "button").find((b) => b.props["data-act"] === "copy-helm")!;
    copyBtn.props.onClick({ stopPropagation: vi.fn() });
    await vi.advanceTimersByTimeAsync(10);
    expect(flash).toHaveBeenLastCalledWith("copied the Helm values");

    (navigator.clipboard.writeText as any).mockRejectedValueOnce(new Error("no clip"));
    copyBtn.props.onClick({ stopPropagation: vi.fn() });
    await vi.advanceTimersByTimeAsync(10);
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("could not copy"), "warn");

    dispose();
  });
});

describe("bucketSections & BucketRestoreDialog remaining paths", () => {
  it("renders all RunNote states, lastOK/pruneError, listError, row actions, and activations", async () => {
    const onRun = vi.fn();
    const onRestore = vi.fn();
    const onRefresh = vi.fn();
    const onConfigure = vi.fn();
    let runState: any = { p: "refused", message: "busy" };
    const status = {
      enabled: true,
      endpoint: "https://s3",
      bucket: "bk",
      prefix: "k9w/",
      credentials: "static" as const,
      schedule: "0 3 * * *",
      nextRun: "2026-12-06T03:00:00Z",
      keep: 7,
      conversations: true,
      recipients: ["age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"],
      last: { id: "r2", trigger: "scheduled" as const, started: "2026-12-05T03:00:00Z", finished: "2026-12-05T03:01:00Z", ok: false, error: "disk" },
      lastOK: { id: "r1", trigger: "scheduled" as const, started: "2026-12-04T03:00:00Z", finished: "2026-12-04T03:01:00Z", ok: true, key: "k9w/a.k9wb", bytes: 100, pruneError: "403" },
    };
    const obj = { key: "k9w/a.k9wb", size: 100, lastModified: "2026-12-04T03:01:00Z", kind: "backup" as const, version: "1.0" };
    const model: any = {
      status: () => status,
      error: () => "",
      objects: () => [obj],
      listError: () => "list failed",
      loading: () => false,
      cursor: () => 0,
      selected: () => obj,
      run: () => runState,
      busy: () => false,
    };

    for (const rs of [
      { p: "starting" },
      { p: "refused", message: "busy" },
      { p: "waiting", id: "r1" },
      { p: "running", id: "r1", since: 0, started: "" },
      { p: "finished", id: "r1" },
      { p: "lost", id: "r1", started: "" },
      { p: "done", run: { id: "r1", ok: true, key: "k9w/a.k9wb", bytes: 2048 } },
      { p: "done", run: { id: "r2", ok: false, error: "boom" } },
    ]) {
      runState = rs;
      const root = createNode("root");
      let secs: ReturnType<typeof bucketSections> = [];
      const d = render(() => {
        secs = bucketSections({ m: model, now: Date.now(), onRun, onRestore, onRefresh, onConfigure });
        return [
          createComponent(RunNote as any, { run: rs }),
          ...secs.flatMap((s) => [s.before ?? null, ...(s.rows ?? []).flatMap((r) => [r.help ?? null, r.meta ?? null, r.note ?? null, r.control ?? null]), s.after ?? null]),
        ] as any;
      }, root);
      if (rs.p === "refused") {
        expect(textOf(root)).toContain("old backups were not removed: 403");
        expect(textOf(root)).toContain("list failed");
        secs[0]!.rows![0]!.actions!.find((a) => a.act === "run")!.onClick();
        secs[0]!.rows![0]!.actions!.find((a) => a.act === "refresh")!.onClick();
        secs[0]!.rows![0]!.onActivate!();
        secs[1]!.rows![0]!.actions!.find((a) => a.act === "restore")!.onClick();
        secs[1]!.rows![0]!.onActivate!();
        await vi.advanceTimersByTimeAsync(30_000);
      }
      d();
    }
    expect(onRefresh).toHaveBeenCalled();
    expect(onRun).toHaveBeenCalledTimes(2);
    expect(onRestore).toHaveBeenCalledTimes(2);
  });

  it("covers BucketRestoreDialog beforeunload, cancel on refused, and unmount during restore", async () => {
    let res1!: (v: Response) => void;
    h.fetchMock.mockImplementationOnce(() => new Promise<Response>((r) => (res1 = r)));
    const onClose = vi.fn();
    const root = createNode("root");
    const d1 = render(
      () => createComponent(BucketRestoreDialog as any, { objKey: "k", identity: "id", token: "t", sha256: "s", word: "RESTORE", onClose }),
      root,
    );
    // Fire beforeunload while running
    const ev = { preventDefault: vi.fn(), returnValue: false };
    for (const fn of h.windowListeners.get("beforeunload") ?? []) fn(ev);
    expect(ev.preventDefault).toHaveBeenCalled();
    expect(ev.returnValue).toBe(true);
    // Dispose while inflight -> resolve after unmount is ignored
    d1();
    res1(jsonResponse({ ok: true, written: [], lockReleased: true, safety: "s", safetySHA256: "h" }));
    await vi.advanceTimersByTimeAsync(10);

    // Reject after unmount is ignored
    let rej2!: (e: unknown) => void;
    h.fetchMock.mockImplementationOnce(() => new Promise<Response>((_, rej) => (rej2 = rej)));
    const d2 = render(
      () => createComponent(BucketRestoreDialog as any, { objKey: "k", identity: "id", token: "t", sha256: "s", word: "RESTORE", onClose }),
      createNode("root"),
    );
    d2();
    rej2(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);

    // OK restore -> waitForServer resolves (ready=true)
    h.fetchMock
      .mockResolvedValueOnce(jsonResponse({ ok: true, written: ["users"], lockReleased: true, safety: "s", safetySHA256: "h" }))
      .mockResolvedValueOnce(new Response("{}", { status: 200 }));
    const rootOk = createNode("root");
    const dOk = render(
      () => createComponent(BucketRestoreDialog as any, { objKey: "k", identity: "id", token: "t", sha256: "s", word: "RESTORE", onClose }),
      rootOk,
    );
    await vi.advanceTimersByTimeAsync(20);
    dOk();

    // Refused -> Escape on modal calls cancel -> onClose
    h.fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: "conflict", message: "locked" } }, 409));
    const root3 = createNode("root");
    const d3 = render(
      () => createComponent(BucketRestoreDialog as any, { objKey: "k", identity: "id", token: "t", sha256: "s", word: "RESTORE", onClose }),
      root3,
    );
    await vi.advanceTimersByTimeAsync(10);
    const modal3 = findAll(root3, "div").find((x) => x.props["data-modal"] !== undefined)!;
    modal3.props.onKeyDown?.({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    const closeBtn = findAll(root3, "button").find((b) => textOf(b).includes("Close"))!;
    closeBtn.props.onClick();
    expect(onClose).toHaveBeenCalled();
    d3();
  });
});

describe("BackupSection, PreviewDialog, and RestoreDialog full coverage", () => {
  const samplePreview = {
    token: "tok1",
    expiresAt: "2026-12-06T00:00:00Z",
    file: { name: "b.k9wb", size: 4096, sha256: "abc123" },
    preview: {
      sameInstallation: true,
      backup: { created: "2026-12-05T00:00:00Z", version: "1.0.0", mode: "local", externalURL: "https://k9w.local", installation: "inst-1" },
      current: { mode: "local", externalURL: "https://k9w.local", installation: "inst-1", users: 1, groups: 1, clusters: 1, conversations: 0 },
      confirm: "RESTORE",
      parts: [
        { name: "users", action: "replace", items: 2 },
        { name: "extra", action: "skip", items: 1 },
      ],
      counts: { users: 2, groups: 1, clusters: 1, conversations: 0 },
      reach: [
        { id: "c1", name: "Prod", ok: true },
        { id: "c2", name: "Stage", ok: false, error: "timeout" },
      ],
      reachNotChecked: 3,
      valuesDiff: ["external-url: a → b"],
      warnings: [],
      problems: [],
    },
  } as unknown as backupApi.PreviewAnswer;

  it("covers PreviewDialog reach, reachNotChecked, valuesDiff, others, and cancel", () => {
    const onCancel = vi.fn();
    const onGo = vi.fn();
    const root = createNode("root");
    const d = render(
      () => createComponent(PreviewDialog as any, { a: samplePreview, onCancel, onGo }),
      root,
    );
    const txt = textOf(root);
    expect(txt).toContain("extra skip");
    expect(txt).toContain("c1 (Prod): answers");
    expect(txt).toContain("c2 (Stage): does not answer: timeout");
    expect(txt).toContain("3 more were not tested");
    expect(txt).toContain("external-url: a → b");
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onCancel).toHaveBeenCalled();
    d();
  });

  it("covers RestoreDialog across running, refused, ok (with safety mismatch + skipped + !lockReleased + saveAgain + signIn), failed (written & unwritten), and unknown", async () => {
    // 1. Refused
    h.fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: "conflict", message: "locked" } }, 409));
    const onClose = vi.fn();
    const rRef = createNode("root");
    const dRef = render(() => createComponent(RestoreDialog as any, { a: samplePreview, word: "RESTORE", onClose }), rRef);
    // Escape while running sets note (lines 809, 918-919)
    const modalRunning = findAll(rRef, "div").find((x) => x.props["data-modal"] !== undefined)!;
    modalRunning.props.onKeyDown?.({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(textOf(rRef)).toContain("the restore is running");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rRef)).toContain("The restore did not start: 409 locked");
    modalRunning.props.onKeyDown?.({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    findAll(rRef, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    expect(onClose).toHaveBeenCalled();
    dRef();

    // 2. OK with safety backup + sha256 mismatch + skipped + !lockReleased + saveAgain + waitForServer + signIn
    vi.stubGlobal("crypto", { subtle: { digest: async () => new Uint8Array(32).buffer } });
    const safetyB64 = btoa("safety-bytes");
    h.fetchMock
      .mockResolvedValueOnce(
        ndjsonResponse([
          JSON.stringify({ start: { name: "safe.k9wb", path: "/data/safe.k9wb" } }),
          JSON.stringify({ safety: safetyB64 }),
          JSON.stringify({ safetyDone: { name: "safe.k9wb", sha256: "wrong-sha" } }),
          JSON.stringify({ done: { written: ["users", "conv-0"], skipped: ["audit"], lockReleased: false } }),
        ]),
      )
      .mockResolvedValueOnce(new Response("{}", { status: 200 })); // waitForServer

    const rOk = createNode("root");
    const dOk = render(() => createComponent(RestoreDialog as any, { a: samplePreview, word: "RESTORE", onClose }), rOk);
    // Fire beforeunload while running
    const ev = { preventDefault: vi.fn(), returnValue: false };
    for (const fn of h.windowListeners.get("beforeunload") ?? []) fn(ev);
    expect(ev.preventDefault).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(50);
    const okTxt = textOf(rOk);
    expect(okTxt).toContain("Restored");
    expect(okTxt).toContain("not restored: audit");
    expect(okTxt).toContain("The lock could not be removed");
    expect(okTxt).toContain("differs from the one the server sent");
    findAll(rOk, "button").find((b) => textOf(b).includes("Save safety backup again"))!.props.onClick();
    const modalOk = findAll(rOk, "div").find((x) => x.props["data-modal"] !== undefined)!;
    modalOk.props.onKeyDown?.({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    findAll(rOk, "button").find((b) => b.props["data-signin"] !== undefined)!.props.onClick();
    expect(h.replaceMock).toHaveBeenCalled();
    dOk();

    // 3. Failed with written parts & safety without safetyDone (fallback saveBlob)
    h.fetchMock.mockResolvedValueOnce(
      ndjsonResponse([
        JSON.stringify({ start: { name: "safe2.k9wb" } }),
        JSON.stringify({ safety: safetyB64 }),
        JSON.stringify({ failed: { part: "groups", message: "io error", written: ["users"], lockReleased: false } }),
      ]),
    );
    const rFail = createNode("root");
    const dFail = render(() => createComponent(RestoreDialog as any, { a: samplePreview, word: "RESTORE", onClose }), rFail);
    await vi.advanceTimersByTimeAsync(50);
    expect(textOf(rFail)).toContain("The restore failed writing groups: io error");
    expect(textOf(rFail)).toContain("Written: users.");
    dFail();

    // 4. Failed with nothing written -> Close button
    h.fetchMock.mockResolvedValueOnce(
      ndjsonResponse([JSON.stringify({ failed: { message: "bad checksum", written: [], lockReleased: true } })]),
    );
    const rFail0 = createNode("root");
    const dFail0 = render(() => createComponent(RestoreDialog as any, { a: samplePreview, word: "RESTORE", onClose }), rFail0);
    await vi.advanceTimersByTimeAsync(50);
    expect(textOf(rFail0)).toContain("Nothing was written");
    findAll(rFail0, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    dFail0();

    // 5. Unknown outcome (connection dropped before result)
    h.fetchMock.mockResolvedValueOnce(new Response(null));
    const rUnk = createNode("root");
    const dUnk = render(() => createComponent(RestoreDialog as any, { a: samplePreview, word: "RESTORE", onClose }), rUnk);
    await vi.advanceTimersByTimeAsync(50);
    expect(textOf(rUnk)).toContain("The connection ended before the result came");
    dUnk();
  });

  it("restore: no window events to hold, a matching safety checksum, Esc signs in after written parts or an unknown end, a lock left on failure", async () => {
    const onClose = vi.fn();
    const esc = (root: ReturnType<typeof createNode>) =>
      findAll(root, "div").find((x) => x.props["data-modal"] !== undefined)!.props.onKeyDown?.({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    const run = async (res: Response) => {
      h.fetchMock.mockResolvedValueOnce(res);
      const root = createNode("root");
      const dispose = render(() => createComponent(RestoreDialog as any, { a: samplePreview, word: "RESTORE", onClose }), root);
      await vi.advanceTimersByTimeAsync(50);
      return { root, dispose };
    };

    // A window without addEventListener: the unload guard is skipped, the restore still runs.
    vi.stubGlobal("window", { location: { replace: h.replaceMock, origin: "https://k9w.local" } });
    vi.stubGlobal("crypto", { subtle: { digest: async () => new Uint8Array(32).buffer } });
    const same = await run(
      ndjsonResponse([
        JSON.stringify({ start: { name: "safe.k9wb" } }),
        JSON.stringify({ safety: btoa("x") }),
        JSON.stringify({ safetyDone: { name: "safe.k9wb", sha256: "00".repeat(32) } }),
        JSON.stringify({ failed: { part: "groups", message: "io error", written: ["users"], lockReleased: true } }),
      ]),
    );
    expect(textOf(same.root)).not.toContain("differs from the one the server sent");
    esc(same.root);
    expect(h.replaceMock).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    same.dispose();

    const unk = await run(new Response(null));
    esc(unk.root);
    expect(h.replaceMock).toHaveBeenCalledTimes(2);
    unk.dispose();

    const locked = await run(ndjsonResponse([JSON.stringify({ failed: { message: "bad checksum", written: [], lockReleased: false } })]));
    expect(textOf(locked.root)).toContain("Nothing was written; the state is as it was (the lock expires within 10 minutes).");
    esc(locked.root);
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(h.replaceMock).toHaveBeenCalledTimes(2);
    locked.dispose();
  });

  it("covers BackupSection error banner, restoreLock, inline storage jump, navigation keys, row icons, and locked restoreFromBucket", async () => {
    const { env, flash, view } = makeEnv(["k9w:super-admin"]);
    // First load fails -> error banner; bucket disabled; storage settings loaded
    let infoOk = false;
    h.fetchMock.mockImplementation(async (url: string) => {
      const path = String(url).split("?")[0]!;
      if (path.endsWith("/api/admin/backup")) {
        if (!infoOk) throw new Error("info fail");
        return jsonResponse({
          mode: "local",
          dir: "/data",
          externalURL: "",
          confirm: "RESTORE",
          maxUpload: 1024,
          previewTTL: 300,
          safetyOnDisk: false,
          safetyDir: "",
          restoreLock: { by: "alice", until: "2026-12-05T12:00:00Z" },
        });
      }
      if (path.endsWith("/api/admin/backup/bucket")) return jsonResponse({ enabled: false });
      if (path.endsWith("/api/admin/backup/settings")) {
        return jsonResponse({
          settings: [{ key: "backup-s3-bucket", group: "backup", kind: "string", value: "", default: "", source: "default", confirm: false, help: "" }],
          restartedAt: "t1",
          file: "/data/s.json",
          pending: null,
        });
      }
      if (path.endsWith("/api/admin/users")) return jsonResponse({ groups: [], users: [] });
      if (path.endsWith("/api/admin/backup/preview")) return jsonResponse(samplePreview);
      if (path.endsWith("/api/admin/backup/restore")) return jsonResponse({ error: { code: "conflict", message: "locked" } }, 409);
      if (path.endsWith("/api/admin/backup/preview/cancel")) throw new Error("ignore");
      throw new Error(`unexpected ${path}`);
    });
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(BackupSection as any, {});
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("server unreachable");

    // Navigation keys move across rows
    for (const a of ["down", "up", "top", "bottom", "pageDown", "pageUp"]) {
      view().act({ action: a } as Binding, {} as KeyboardEvent);
    }

    // Refresh loads restoreLock banner
    infoOk = true;
    view().act({ action: "backupRefresh" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("A restore holds the lock (started by alice");

    // c moves cursor to the first Object storage setting row (inline, no sub-page)
    view().act({ action: "backupConfigure" } as Binding, {} as KeyboardEvent);
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-backup-s3-bucket")!.props["aria-selected"]).toBe(true);

    // Row action icons for export & import
    const expBtn = findAll(root, "button").find((b) => b.props["data-act"] === "export")!;
    expBtn.props.onClick({ stopPropagation: vi.fn() });
    expect(textOf(root)).toContain("Export");
    // Cancel export
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    // Import -> Preview -> Confirm (Back -> Go -> Confirm -> Restore) full flow inside BackupSection
    const impBtn = findAll(root, "button").find((b) => b.props["data-act"] === "import")!;
    impBtn.props.onClick({ stopPropagation: vi.fn() });
    expect(textOf(root)).toContain("Import");
    const fileIn = findAll(root, "input").find((i) => i.props.type === "file")!;
    fileIn.props.onChange({ currentTarget: { files: [new File(["data"], "b.k9wb")] } });
    const passIn = findAll(root, "input").find((i) => i.props.type === "password")! as any;
    passIn.value = "passphrase-123456";
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("external-url: a → b");
    // Preview -> Go -> Confirm -> Back -> Go -> Confirm -> Restore
    findAll(root, "button").find((b) => textOf(b).includes("Restore…"))!.props.onClick();
    findAll(root, "button").find((b) => textOf(b).includes("Back"))!.props.onClick();
    findAll(root, "button").find((b) => textOf(b).includes("Restore…"))!.props.onClick();
    const wordIn = findAll(root, "input").find((i) => i.props.id === "bk-word")!;
    wordIn.props.onInput({ currentTarget: { value: "RESTORE" } });
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("The restore did not start");
    findAll(root, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();

    // Preview Cancel calls cancelPreview
    impBtn.props.onClick({ stopPropagation: vi.fn() });
    findAll(root, "input").find((i) => i.props.type === "file")!.props.onChange({ currentTarget: { files: [new File(["data"], "b.k9wb")] } });
    (findAll(root, "input").find((i) => i.props.type === "password")! as any).value = "passphrase-123456";
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.advanceTimersByTimeAsync(20);
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    await vi.advanceTimersByTimeAsync(10);

    // Confirm Cancel calls cancelPreview
    impBtn.props.onClick({ stopPropagation: vi.fn() });
    findAll(root, "input").find((i) => i.props.type === "file")!.props.onChange({ currentTarget: { files: [new File(["data"], "b.k9wb")] } });
    (findAll(root, "input").find((i) => i.props.type === "password")! as any).value = "passphrase-123456";
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.advanceTimersByTimeAsync(20);
    findAll(root, "button").find((b) => textOf(b).includes("Restore…"))!.props.onClick();
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    await vi.advanceTimersByTimeAsync(10);

    dispose();

    // Locked user trying to restore from bucket or save settings -> warns
    const { env: envLocked, flash: flashLocked, view: viewLocked } = makeEnv(["k9w:viewer"]);
    h.fetchMock.mockImplementation(async (url: string) => {
      const path = String(url).split("?")[0]!;
      if (path.endsWith("/api/admin/backup")) return jsonResponse({ mode: "local", dir: "/data", externalURL: "", confirm: "RESTORE", maxUpload: 1024, previewTTL: 300, safetyOnDisk: false, safetyDir: "" });
      if (path.endsWith("/api/admin/backup/bucket")) return jsonResponse({ enabled: true, endpoint: "https://s3", bucket: "b", schedule: "0 0 * * *", nextRun: "2026-12-06T00:00:00Z", keep: 7, conversations: false, credentials: "static" });
      if (path.endsWith("/api/admin/backup/bucket/objects")) return jsonResponse({ objects: [{ key: "a.k9wb", size: 10, lastModified: "2026-12-05T00:00:00Z", kind: "backup" }] });
      throw new Error(`unexpected ${path}`);
    });
    const rootLocked = createNode("root");
    const dLocked = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envLocked,
          get children() {
            return createComponent(BackupSection as any, {});
          },
        }) as any,
      rootLocked,
    );
    await vi.advanceTimersByTimeAsync(20);
    findAll(rootLocked, "div").find((d) => d.props.id === "set-row-bk-obj-0")!.props.onClick({ target: { closest: () => null } });
    viewLocked().act({ action: "settingEdit" } as Binding, {} as KeyboardEvent);
    expect(flashLocked).toHaveBeenCalledWith(expect.stringContaining("k9w:super-admin"), "warn");
    viewLocked().act({ action: "settingSave" } as Binding, {} as KeyboardEvent);
    expect(flashLocked).toHaveBeenLastCalledWith(expect.stringContaining("k9w:super-admin"), "warn");
    dLocked();
    void flash;
  });
});

describe("BackupSection: the remaining paths", () => {
  const route = (map: Record<string, () => Response>) =>
    h.fetchMock.mockImplementation(async (url: string) => {
      const path = String(url).split("?")[0]!;
      const k = Object.keys(map).find((p) => path.endsWith(p));
      if (!k) throw new Error(`unexpected ${path}`);
      return map[k]!();
    });
  const info = (over: Record<string, unknown> = {}) => ({ mode: "local", dir: "/data", externalURL: "", confirm: "RESTORE", maxUpload: 1024, previewTTL: 300, safetyOnDisk: true, ...over });
  const bucketOn = {
    enabled: true,
    endpoint: "http://s3",
    bucket: "bk",
    prefix: "k9w/",
    credentials: "files",
    recipients: [],
    last: null,
  };
  const objects = { bucket: "bk", prefix: "k9w/", objects: [0, 1, 2].map((i) => ({ key: `k9w/k9w-backup-2026120${i}-020000.k9wb`, size: 10, lastModified: "2026-12-02T02:00:05Z", kind: "scheduled" })) };

  function mountSection(groups: string[] = ["k9w:super-admin"], inCluster = false) {
    const e = makeEnv(groups);
    (e.env.me as any).inCluster = inCluster;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: e.env,
          get children() {
            return createComponent(BackupSection as any, {});
          },
        }) as any,
      root,
    );
    return { ...e, root, dispose };
  }

  it("a cluster admin may not open the storage settings; a namespace and a lock of the CLI are named", async () => {
    route({
      "/api/admin/backup": () => jsonResponse(info({ mode: "in-cluster", namespace: "k9w", restoreLock: { by: "", until: "2026-12-05T12:00:00Z" } })),
      "/api/admin/backup/bucket": () => jsonResponse({ enabled: false }),
    });
    const t = mountSection(["k9w:viewer"], true);
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(t.root)).toContain("namespace k9w");
    expect(textOf(t.root)).toContain("started by the CLI");
    t.view().act({ action: "backupConfigure" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("k9w:super-admin"), "warn");
    t.dispose();
  });

  it("with listed objects k and G move the cursor; the row refresh icon reads the bucket again", async () => {
    let reads = 0;
    route({
      "/api/admin/backup": () => jsonResponse(info({ dir: undefined })),
      "/api/admin/backup/bucket": () => (reads++, jsonResponse(bucketOn)),
      "/api/admin/backup/bucket/objects": () => jsonResponse(objects),
      "/api/admin/backup/settings": () => jsonResponse({ settings: [], restartedAt: "t1", file: "", pending: null }),
      "/api/admin/users": () => jsonResponse({ groups: [], users: [] }),
    });
    const t = mountSection();
    await vi.advanceTimersByTimeAsync(20);
    const rows = () => findAll(t.root, "div").filter((r) => r.props["data-bucket-obj"] !== undefined);
    const sel = () => rows().find((r) => r.props["aria-selected"] === true)?.props["data-key"];
    expect(rows().length).toBe(3);
    expect(textOf(t.root)).toContain("local · data directory ");
    t.view().act({ action: "bottom" } as Binding, {} as KeyboardEvent);
    // Last row is Test object storage; moving up lands on the last bucket object row.
    t.view().act({ action: "up" } as Binding, {} as KeyboardEvent);
    const last = sel();
    expect(last).toBeDefined();
    t.view().act({ action: "up" } as Binding, {} as KeyboardEvent);
    expect(sel()).not.toBe(last);
    const before = reads;
    findAll(t.root, "button").find((b) => b.props["data-act"] === "refresh")!.props.onClick({ stopPropagation: vi.fn() });
    await vi.advanceTimersByTimeAsync(20);
    expect(reads).toBe(before + 1);
    t.dispose();
  });

  it("the import before the info came uses the default upload limit", async () => {
    route({
      "/api/admin/backup": () => {
        throw new Error("down");
      },
      "/api/admin/backup/bucket": () => jsonResponse({ enabled: false }),
      "/api/admin/backup/settings": () => jsonResponse({ settings: [], restartedAt: "t1", file: "", pending: null }),
      "/api/admin/users": () => jsonResponse({ groups: [], users: [] }),
    });
    const t = mountSection();
    await vi.advanceTimersByTimeAsync(20);
    t.view().act({ action: "backupImport" } as Binding, {} as KeyboardEvent);
    findAll(t.root, "input").find((i) => i.props.type === "file")!.props.onChange({ currentTarget: { files: [{ name: "big.k9wb", size: (64 << 20) + 1 }] } });
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("the file is larger than 64");
    t.dispose();
  });
});
