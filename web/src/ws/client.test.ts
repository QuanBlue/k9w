import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { backoffDelay, RATE_RETRY_MS, SLOW_RETRY_MS, WsClient, wsURL, STDIN_CHUNK_BYTES } from "./client";
import { decodeBinary, encodeBinary, type TableFrame } from "./protocol";

class FakeWS {
  static OPEN = 1;
  static last: FakeWS | null = null;
  static count = 0;
  readyState = 0;
  sent: unknown[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: (() => void) | null = null;
  constructor(readonly url: string) {
    FakeWS.last = this;
    FakeWS.count++;
  }
  binaryType = "blob";
  bin: Uint8Array[] = [];
  send(s: string | Uint8Array) {
    if (typeof s === "string") this.sent.push(JSON.parse(s));
    else this.bin.push(s);
  }
  recvBinary(b: Uint8Array) {
    this.onmessage?.({ data: b.buffer });
  }
  close() {
    this.readyState = 3;
    this.onclose?.();
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  recv(o: unknown) {
    this.onmessage?.({ data: JSON.stringify(o) });
  }
}

const make = () => new WsClient("ws://x/ws", FakeWS as unknown as typeof WebSocket);

describe("WsClient", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeWS.count = 0;
  });
  afterEach(() => vi.useRealTimers());

  it("builds the socket URL from the page location", () => {
    expect(wsURL({ protocol: "https:", host: "k9w.example" })).toBe("wss://k9w.example/ws");
    expect(wsURL({ protocol: "http:", host: "localhost:5173" })).toBe("ws://localhost:5173/ws");
    expect(wsURL({ protocol: "https:", host: "admin.example" }, "/a/k9w")).toBe("wss://admin.example/a/k9w/ws");
    expect(wsURL({ protocol: "https:", host: "k" }, "", "prod eu")).toBe("wss://k/ws?cluster=prod%20eu");
    expect(wsURL({ protocol: "https:", host: "k" }, "", "")).toBe("wss://k/ws");
  });

  it("backs off exponentially with a cap", () => {
    const mid = () => 0.5;
    expect(backoffDelay(0, mid)).toBe(500);
    expect(backoffDelay(3, mid)).toBe(4000);
    expect(backoffDelay(20, mid)).toBe(30000);
  });

  it("subscribes on open, routes frames by id, re-subscribes after reconnect", () => {
    const c = make();
    const got: TableFrame[] = [];
    c.subscribe("v1/pods", "default", (f) => got.push(f));
    c.start();
    const ws1 = FakeWS.last!;
    expect(c.state()).toBe("connecting");
    ws1.open();
    expect(c.state()).toBe("open");
    expect(ws1.sent).toEqual([{ op: "sub", id: "1", gvr: "v1/pods", ns: "default" }]);

    ws1.recv({ id: "1", t: "cols", cols: [] });
    ws1.recv({ id: "99", t: "rows", rows: [] }); // unknown id: dropped
    expect(got.map((f) => f.t)).toEqual(["cols"]);

    ws1.close();
    expect(c.state()).toBe("closed");
    expect(c.retryAt()).not.toBeNull();
    vi.advanceTimersByTime(30_000);
    const ws2 = FakeWS.last!;
    expect(ws2).not.toBe(ws1);
    ws2.open();
    expect(ws2.sent).toEqual([{ op: "sub", id: "1", gvr: "v1/pods", ns: "default" }]);
  });

  it("drops a stream after err and does not re-subscribe it", () => {
    const c = make();
    const got: string[] = [];
    const unsub = c.subscribe("v1/pods", "x", (f) => got.push(f.t));
    c.start();
    FakeWS.last!.open();
    FakeWS.last!.recv({ id: "1", t: "err", code: 403, message: "no" });
    expect(got).toEqual(["err"]);
    unsub(); // no unsub is sent for a released id
    expect(FakeWS.last!.sent).toHaveLength(1);
    FakeWS.last!.close();
    vi.advanceTimersByTime(30_000);
    FakeWS.last!.open();
    expect(FakeWS.last!.sent).toEqual([]);
  });

  const limited = { id: "1", t: "err", code: 429, reason: "rate_limited", message: "too many subscription requests" };

  it("asks again for a rate-limited sub, and the view never sees the refusal", () => {
    const c = make();
    const got: string[] = [];
    c.subscribe("v1/pods", "x", (f) => got.push(f.t));
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    ws.recv(limited);
    expect(ws.sent).toHaveLength(1); // not at once
    vi.advanceTimersByTime(RATE_RETRY_MS[0]!);
    expect(ws.sent).toHaveLength(2);
    expect(ws.sent[1]).toEqual(ws.sent[0]);
    ws.recv({ id: "1", t: "cols", cols: [] });
    expect(got).toEqual(["cols"]);
    // An accepted frame starts the waits over.
    ws.recv(limited);
    vi.advanceTimersByTime(RATE_RETRY_MS[0]!);
    expect(ws.sent).toHaveLength(3);
  });

  it("asks again for a sub ended as too slow, a bounded number of times", () => {
    const c = make();
    const got: string[] = [];
    c.subscribe("v1/pods", "x", (f) => got.push(f.t));
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    const slow = { id: "1", t: "err", code: 503, reason: "client_too_slow", message: "narrow the view" };
    for (const wait of SLOW_RETRY_MS) {
      ws.recv({ id: "1", t: "cols", cols: [] }); // frames in between do not reset the count
      ws.recv(slow);
      vi.advanceTimersByTime(wait);
    }
    expect(ws.sent).toHaveLength(1 + SLOW_RETRY_MS.length);
    expect(ws.sent.at(-1)).toEqual(ws.sent[0]);
    expect(got).toEqual(SLOW_RETRY_MS.map(() => "cols"));
    ws.recv(slow);
    expect(got.at(-1)).toEqual("err");
    vi.advanceTimersByTime(60_000);
    expect(ws.sent).toHaveLength(1 + SLOW_RETRY_MS.length);
  });

  it("gives the view the rate limit error after the last try", () => {
    const c = make();
    const got: string[] = [];
    c.subscribe("v1/pods", "x", (f) => got.push(f.t));
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    for (const wait of RATE_RETRY_MS) {
      ws.recv(limited);
      vi.advanceTimersByTime(wait);
    }
    expect(ws.sent).toHaveLength(1 + RATE_RETRY_MS.length);
    expect(got).toEqual([]);
    ws.recv(limited);
    expect(got).toEqual(["err"]);
    vi.advanceTimersByTime(60_000);
    expect(ws.sent).toHaveLength(1 + RATE_RETRY_MS.length);
  });

  it("does not ask again after an unsubscribe, and asks once after a reconnect", () => {
    const c = make();
    const unsub = c.subscribe("v1/pods", "x", () => {});
    c.subscribe("v1/pods", "y", () => {});
    c.start();
    const ws1 = FakeWS.last!;
    ws1.open();
    ws1.recv(limited);
    ws1.recv({ ...limited, id: "2" });
    unsub();
    ws1.sent.length = 0;
    ws1.close();
    vi.advanceTimersByTime(600); // the reconnect, before the 1 s ask
    const ws2 = FakeWS.last!;
    expect(ws2).not.toBe(ws1);
    ws2.open();
    vi.advanceTimersByTime(60_000);
    expect(ws2.sent).toEqual([{ op: "sub", id: "2", gvr: "v1/pods", ns: "y" }]);
  });

  it("sends unsub and records connection-level errors", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const unsub = c.subscribe("v1/pods", "default", () => {});
    unsub();
    expect(FakeWS.last!.sent).toEqual([
      { op: "sub", id: "1", gvr: "v1/pods", ns: "default" },
      { op: "unsub", id: "1" },
    ]);
    FakeWS.last!.recv({ id: "", t: "err", code: 400, message: "bad" });
    expect(c.lastError()).toBe("400 bad");
  });

  it("stats: sends op stats, routes the frames, re-sends after a reconnect", () => {
    const c = make();
    const got: unknown[] = [];
    const stop = c.stats((f) => got.push(f));
    c.start();
    FakeWS.last!.open();
    expect(FakeWS.last!.sent).toEqual([{ op: "stats", id: "1" }]);
    FakeWS.last!.recv({ id: "1", t: "stats", cpu: 23.4, mem: 36 });
    FakeWS.last!.recv({ id: "1", t: "stats", cpu: null, mem: null, reason: "metrics_unavailable" });
    FakeWS.last!.recv({ id: "1", t: "stats", cpu: "x", mem: 5 });
    expect(got).toEqual([
      { id: "1", t: "stats", cpu: 23, mem: 36 },
      { id: "1", t: "stats", cpu: null, mem: null, reason: "metrics_unavailable" },
      { id: "1", t: "stats", cpu: null, mem: 5 },
    ]);
    FakeWS.last!.close();
    vi.advanceTimersByTime(30_000);
    FakeWS.last!.open();
    expect(FakeWS.last!.sent).toEqual([{ op: "stats", id: "1" }]);
    stop();
    expect(FakeWS.last!.sent).toEqual([{ op: "stats", id: "1" }, { op: "unsub", id: "1" }]);
  });
});

describe("WsClient streams (logs, exec)", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("restart: replaces the socket and sends later streams on the new one", () => {
    const c = make();
    c.start();
    const old = FakeWS.last!;
    old.open();
    c.subscribe("v1/pods", "d", () => {});
    c.restart();
    const next = FakeWS.last!;
    expect(next).not.toBe(old);
    expect(old.readyState).toBe(3);
    const h = c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }, { onFrame: () => {} });
    expect(old.sent).toHaveLength(1);
    next.open();
    expect(next.sent).toMatchObject([{ op: "sub" }, { op: "exec", id: h.id }]);
    vi.advanceTimersByTime(60_000);
    expect(FakeWS.last).toBe(next); // the old close schedules nothing
  });

  it("sessionReplaced: restarts at once with no stream, otherwise when the streams end", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    c.subscribe("v1/pods", "d", () => {});
    let ws = FakeWS.last!;
    c.sessionReplaced();
    expect(FakeWS.last).not.toBe(ws); // nothing to keep

    ws = FakeWS.last!;
    ws.open();
    const shell = c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }, { onFrame: () => {} });
    c.sessionReplaced();
    expect(FakeWS.last).toBe(ws); // the shell stays
    shell.sendData("ls\r");
    expect(ws.bin).toHaveLength(1);
    shell.close();
    expect(FakeWS.last).not.toBe(ws);
    expect(ws.sent.at(-1)).toEqual({ op: "close", id: shell.id });

    // A stream the server ends counts too.
    ws = FakeWS.last!;
    ws.open();
    const logs = c.openStream({ op: "logs", ns: "d", pod: "p", container: "c", follow: false, previous: false }, { onFrame: () => {} });
    c.sessionReplaced();
    ws.recv({ id: logs.id, t: "end" });
    expect(FakeWS.last).not.toBe(ws);
  });

  it("sessionReplaced: something new goes on a new socket, and the shell ends as disconnected", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const frames: string[] = [];
    c.openStream(
      { op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 },
      { onFrame: (f) => frames.push(f.t === "err" ? f.reason! : f.t) },
    );
    const old = FakeWS.last!;
    c.sessionReplaced();
    c.subscribe("v1/pods", "d", () => {});
    const next = FakeWS.last!;
    expect(next).not.toBe(old);
    expect(old.sent).toHaveLength(1); // only the exec: the new sub never reaches the old socket
    next.open();
    expect(next.sent).toMatchObject([{ op: "sub" }]);
    expect(frames).toEqual(["disconnected"]);
    c.subscribe("v1/services", "d", () => {});
    expect(FakeWS.last).toBe(next); // no longer stale
  });

  it("splits a large paste into stdin frames the server accepts", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const h = c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }, { onFrame: () => {} });
    const paste = "é".repeat(STDIN_CHUNK_BYTES + 7); // two bytes each
    h.sendData(paste);
    const parts = FakeWS.last!.bin.map((b) => decodeBinary(b)!);
    expect(parts.length).toBe(3);
    expect(parts.every((p) => p.id === h.id && p.payload.length <= STDIN_CHUNK_BYTES)).toBe(true);
    const all = new Uint8Array(parts.reduce((n, p) => n + p.payload.length, 0));
    let at = 0;
    for (const p of parts) {
      all.set(p.payload, at);
      at += p.payload.length;
    }
    expect(new TextDecoder().decode(all)).toBe(paste);
  });

  it("hands a term frame (the session token of a terminal) to its stream only", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const onTerm = vi.fn();
    const onFrame = vi.fn();
    const h = c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }, { onFrame, onTerm });
    FakeWS.last!.recv({ t: "term", id: h.id, session: "tok", cluster: "default", ns: "d", pod: "p", container: "c" });
    FakeWS.last!.recv({ t: "term", id: "nope", session: "x" });
    expect(onTerm).toHaveBeenCalledTimes(1);
    expect(onTerm).toHaveBeenCalledWith({ t: "term", id: h.id, session: "tok", cluster: "default", ns: "d", pod: "p", container: "c" });
    expect(onFrame).not.toHaveBeenCalled();
  });

  it("sends selectors on sub", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    c.subscribe("v1/pods", "d", () => {}, { labelSelector: "app=web" });
    expect(FakeWS.last!.sent.at(-1)).toEqual({ op: "sub", id: "1", gvr: "v1/pods", ns: "d", labelSelector: "app=web" });
  });

  it("opens an exec stream, routes binary output, sends stdin, resize and close", () => {
    const c = make();
    const out: string[] = [];
    const frames: string[] = [];
    c.start();
    const h = c.openStream(
      { op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 },
      { onFrame: (f) => frames.push(f.t), onData: (b) => out.push(new TextDecoder().decode(b)) },
    );
    const ws = FakeWS.last!;
    ws.open(); // queued until open
    expect(ws.sent).toEqual([{ op: "exec", id: h.id, ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }]);
    ws.recvBinary(encodeBinary(h.id, "$ "));
    ws.recvBinary(encodeBinary("99", "other"));
    expect(out).toEqual(["$ "]);
    h.sendData("ls\r");
    expect(decodeBinary(ws.bin[0]!)).toMatchObject({ id: h.id });
    h.resize(100, 30);
    expect(ws.sent.at(-1)).toEqual({ op: "resize", id: h.id, cols: 100, rows: 30 });
    ws.recv({ id: h.id, t: "exit", code: 0 });
    expect(frames).toEqual(["exit"]);
    h.close(); // already ended: nothing sent
    expect(ws.sent.at(-1)).toMatchObject({ op: "resize" });
  });

  it("close sends close; later frames are dropped", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const got: string[] = [];
    const h = c.openStream({ op: "logs", ns: "d", pod: "p", container: "c", follow: true, previous: false }, { onFrame: (f) => got.push(f.t) });
    FakeWS.last!.recv({ id: h.id, t: "log", lines: ["a"] });
    h.close();
    expect(FakeWS.last!.sent.at(-1)).toEqual({ op: "close", id: h.id });
    FakeWS.last!.recv({ id: h.id, t: "log", lines: ["b"] });
    expect(got).toEqual(["log"]);
  });

  it("after a reconnect, logs re-open via onReconnect and exec ends as disconnected", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const logs: string[] = [];
    const exec: string[] = [];
    const lh = c.openStream(
      { op: "logs", ns: "d", pod: "p", container: "c", follow: true, previous: false, tailLines: 200 },
      { onFrame: (f) => logs.push(f.t), onReconnect: () => ({ op: "logs", id: "", ns: "d", pod: "p", container: "c", follow: true, previous: false, sinceSeconds: 5 }) },
    );
    c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 1, rows: 1 }, { onFrame: (f) => exec.push(f.t === "err" ? f.reason ?? "" : f.t), onReconnect: () => null });
    FakeWS.last!.close();
    vi.advanceTimersByTime(30_000);
    FakeWS.last!.open();
    expect(FakeWS.last!.sent).toEqual([{ op: "logs", id: lh.id, ns: "d", pod: "p", container: "c", follow: true, previous: false, sinceSeconds: 5 }]);
    expect(exec).toEqual(["disconnected"]);
  });

  it("asks the gate (/api/me) before every reconnect and never opens a socket on stop", async () => {
    FakeWS.count = 0;
    const c = make();
    const verdicts: ("ok" | "retry" | "stop")[] = ["retry", "ok", "stop"];
    let asked = 0;
    c.gate = () => {
      asked++;
      return Promise.resolve(verdicts.shift()!);
    };
    c.start();
    FakeWS.last!.open();
    expect(FakeWS.count).toBe(1);
    FakeWS.last!.close(); // e.g. 1008 "session ended" or a refused upgrade
    await vi.advanceTimersByTimeAsync(1_000);
    expect(asked).toBe(1); // "retry": no socket yet
    expect(FakeWS.count).toBe(1);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(asked).toBe(2); // "ok": now reconnect
    expect(FakeWS.count).toBe(2);
    FakeWS.last!.close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(asked).toBe(3); // "stop": no more sockets, no more checks
    expect(FakeWS.count).toBe(2);
    await vi.advanceTimersByTimeAsync(120_000);
    expect(asked).toBe(3);
    expect(c.state()).toBe("closed");
  });

  it("stop() forgets everything and does not reconnect", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    c.subscribe("v1/pods", "d", () => {});
    const n = FakeWS.count;
    c.stop();
    vi.advanceTimersByTime(60_000);
    expect(FakeWS.count).toBe(n);
    c.start();
    FakeWS.last!.open();
    expect(FakeWS.last!.sent).toEqual([]);
  });

  it("rebind() is a no-op for same URL and resets socket/subs for a new URL", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    c.subscribe("v1/pods", "d", () => {});
    c.rebind("ws://x/ws");
    expect(c.state()).toBe("open");
    c.rebind("ws://y/ws?cluster=b");
    expect(c.state()).toBe("closed");
    c.start();
    expect(FakeWS.last!.url).toBe("ws://y/ws?cluster=b");
    FakeWS.last!.open();
    expect(FakeWS.last!.sent).toEqual([]);
  });

  it("retryNow() skips backoff when closed, and ignores when open, stopped, or gating", async () => {
    const c = make();
    // stopped -> ignored
    c.retryNow();
    expect(c.state()).toBe("closed");

    c.start();
    FakeWS.last!.open();
    // open -> ignored
    const before = FakeWS.count;
    c.retryNow();
    expect(FakeWS.count).toBe(before);

    // closed with gate that throws -> retries via scheduleReconnect
    let rejectGate!: (e: Error) => void;
    c.gate = () => new Promise((_, rej) => (rejectGate = rej));
    FakeWS.last!.close();
    c.retryNow(); // starts gating
    c.retryNow(); // already gating -> ignored
    rejectGate(new Error("network"));
    await Promise.resolve();
    await Promise.resolve();
    expect(c.state()).toBe("closed");
    expect(c.retryAt()).not.toBeNull();

    // now gate resolves ok and retryNow connects immediately
    c.gate = async () => "ok";
    c.retryNow();
    await Promise.resolve();
    await Promise.resolve();
    expect(c.state()).toBe("connecting");
  });

  it("handles stats, fieldSelector, Uint8Array sendData, non-exec resize, bad binary/JSON frames, and unknown_cluster", () => {
    const c = make();
    c.start();
    FakeWS.last!.open();
    const got: unknown[] = [];
    const unsub = c.stats((f) => got.push(f));
    expect(FakeWS.last!.sent.at(-1)).toEqual({ op: "stats", id: "1" });
    FakeWS.last!.recv({ id: "1", t: "stats", cpu: 10, mem: 20 });
    expect(got).toHaveLength(1);
    unsub();
    expect(FakeWS.last!.sent.at(-1)).toEqual({ op: "unsub", id: "1" });

    c.subscribe("v1/pods", "d", () => {}, { fieldSelector: "metadata.name=p" });
    expect(FakeWS.last!.sent.at(-1)).toEqual({ op: "sub", id: "2", gvr: "v1/pods", ns: "d", fieldSelector: "metadata.name=p" });

    const h = c.openStream({ op: "logs", ns: "d", pod: "p", container: "c", follow: true, previous: false }, { onFrame: () => {} });
    h.sendData(new Uint8Array([65, 66]));
    expect(FakeWS.last!.bin.length).toBe(1);
    h.resize(80, 24);
    expect(FakeWS.last!.sent.at(-1)).toEqual({ op: "resize", id: h.id, cols: 80, rows: 24 });
    h.close();
    h.resize(90, 30); // closed -> no-op
    h.sendData("ignored");

    // Bad binary frame and bad JSON frame are ignored
    FakeWS.last!.recvBinary(new Uint8Array([0]));
    FakeWS.last!.onmessage?.({ data: "not-json" } as MessageEvent);
    // Connection-level error and unknown_cluster
    FakeWS.last!.recv({ id: "", t: "err", code: 404, reason: "unknown_cluster", message: "gone" });
    expect(c.lastError()).toBe("404 gone");
    // Connection-level non-err frame
    FakeWS.last!.recv({ id: "", t: "end" });
    // AI done frame removes stream
    const aiFrames: string[] = [];
    const ah = c.openStream({ op: "ai", prompt: "hi", cluster: "default", ns: "d", kind: "pods", context: {} } as never, { onFrame: (f) => aiFrames.push(f.t) });
    FakeWS.last!.recv({ id: ah.id, t: "ai", ev: "done" });
    expect(aiFrames).toEqual(["ai"]);
    ah.close(); // already removed
  });

  it("ignores callbacks from a superseded socket", () => {
    const c = make();
    c.start();
    const oldWs = FakeWS.last!;
    c.stop();
    oldWs.open();
    oldWs.recv({ id: "", t: "err", code: 500, message: "late" });
    oldWs.close();
    expect(c.state()).toBe("closed");
    expect(c.lastError()).toBeNull();
  });
});

describe("WsClient: less common turns", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeWS.count = 0;
  });
  afterEach(() => vi.useRealTimers());

  it("start() twice opens one socket; restart and sessionReplaced do nothing while stopped", () => {
    const c = make();
    c.start();
    c.start();
    expect(FakeWS.count).toBe(1);
    c.stop();
    c.restart();
    c.sessionReplaced();
    expect(FakeWS.count).toBe(1);
    expect(c.state()).toBe("closed");
  });

  it("restart waits for a reconnect that is asking the gate", async () => {
    const c = make();
    let answer!: (v: "ok") => void;
    c.gate = () => new Promise((r) => (answer = r));
    c.start();
    FakeWS.last!.open();
    FakeWS.last!.close();
    await vi.advanceTimersByTimeAsync(1_000); // the gate is asked
    c.restart(); // gating: the reconnect opens the new socket itself
    expect(FakeWS.count).toBe(1);
    answer("ok");
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeWS.count).toBe(2);
  });

  it("a stop while the gate is asked opens no socket", async () => {
    const c = make();
    let answer!: (v: "ok") => void;
    c.gate = () => new Promise((r) => (answer = r));
    c.start();
    FakeWS.last!.open();
    FakeWS.last!.close();
    await vi.advanceTimersByTimeAsync(1_000);
    c.stop();
    answer("ok");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(FakeWS.count).toBe(1);
  });

  it("an unsubscribe of stats after its err frame sends nothing", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    const got: string[] = [];
    const off = c.stats((f) => got.push(f.t));
    ws.recv({ id: "1", t: "err", code: 500, message: "no metrics" });
    off();
    expect(got).toEqual(["err"]);
    expect(ws.sent.filter((m) => (m as { op: string }).op === "unsub")).toEqual([]);
  });

  it("resize and close of a stream that is not live yet send nothing", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    const h = c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }, { onFrame: () => {} });
    h.resize(100, 30);
    h.close();
    ws.open();
    expect(ws.sent).toEqual([]);
  });

  it("a rate limit or a slow consumer as the first frame is retried", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    const got: string[] = [];
    c.subscribe("v1/pods", "d", (f) => got.push(f.t));
    c.subscribe("v1/nodes", "", (f) => got.push(f.t));
    ws.recv({ id: "1", t: "err", code: 429, reason: "rate_limited", message: "slow down" });
    ws.recv({ id: "2", t: "err", code: 503, reason: "client_too_slow", message: "behind" });
    vi.advanceTimersByTime(Math.max(RATE_RETRY_MS[0]!, SLOW_RETRY_MS[0]!));
    expect(got).toEqual([]);
    expect(ws.sent.filter((m) => (m as { op: string }).op === "sub").map((m) => (m as { id: string }).id)).toEqual(["1", "2", "1", "2"]);
  });

  it("a rate-limited subscription asked again after the session was replaced goes on a new socket", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    c.subscribe("v1/pods", "d", () => {});
    const shell = c.openStream({ op: "exec", ns: "d", pod: "p", container: "", command: ["sh"], cols: 80, rows: 24 }, { onFrame: () => {} });
    ws.recv({ id: "1", t: "err", code: 429, reason: "rate_limited", message: "slow down" });
    c.sessionReplaced(); // the shell keeps the socket for now
    expect(FakeWS.last).toBe(ws);
    vi.advanceTimersByTime(RATE_RETRY_MS[0]!);
    expect(FakeWS.last).not.toBe(ws);
    shell.close();
  });

  it("drops frames of a kind that does not belong to a subscription or a stream", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    const subGot: string[] = [];
    const streamGot: string[] = [];
    c.subscribe("v1/pods", "d", (f) => subGot.push(f.t));
    const h = c.openStream({ op: "logs", ns: "d", pod: "p", container: "c", follow: true, previous: false }, { onFrame: (f) => streamGot.push(f.t) });
    ws.recv({ id: "1", t: "log", lines: ["x"] });
    ws.recv({ id: h.id, t: "rows", rows: [] });
    expect(subGot).toEqual([]);
    expect(streamGot).toEqual([]);
  });

  it("keeps subscription registered on apiserver_timeout/apiserver_unavailable so recovery frames arrive", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    const got: string[] = [];
    const unsub = c.subscribe("v1/pods", "d", (f) => got.push(f.t === "err" ? `err:${f.reason}` : f.t));
    ws.recv({ id: "1", t: "err", code: 504, reason: "apiserver_timeout", message: "deadline" });
    ws.recv({ id: "1", t: "err", code: "apiserver_unavailable", message: "refused" });
    ws.recv({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    ws.recv({ id: "1", t: "rows", rows: [] });
    expect(got).toEqual(["err:apiserver_timeout", "err:apiserver_unavailable", "cols", "rows"]);
    unsub();
    expect(ws.sent.at(-1)).toEqual({ op: "unsub", id: "1" });
  });

  it("opens a debug stream, delivers debugStatus/debugReady/binary/exit frames, and resizes", () => {
    const c = make();
    c.start();
    const ws = FakeWS.last!;
    ws.open();
    const frames: unknown[] = [];
    const out: string[] = [];
    const h = c.openStream(
      {
        op: "debug",
        mode: "ephemeral",
        ns: "default",
        pod: "web-0",
        image: "busybox:1.36",
        profile: "general",
        target: "app",
        command: ["sh"],
        cols: 80,
        rows: 24,
      },
      {
        onFrame: (f) => frames.push(f),
        onData: (b) => out.push(new TextDecoder().decode(b)),
        onReconnect: () => null,
      },
    );
    expect(ws.sent[0]).toEqual({
      op: "debug",
      id: h.id,
      mode: "ephemeral",
      ns: "default",
      pod: "web-0",
      image: "busybox:1.36",
      profile: "general",
      target: "app",
      command: ["sh"],
      cols: 80,
      rows: 24,
    });
    ws.recv({ id: h.id, t: "debugStatus", text: "pulling image busybox:1.36" });
    ws.recv({ id: h.id, t: "debugReady", pod: "web-0", container: "debugger-ab12c", ns: "default" });
    ws.recvBinary(encodeBinary(h.id, "# "));
    h.sendData("id\r");
    h.resize(120, 40);
    expect(ws.sent.at(-1)).toEqual({ op: "resize", id: h.id, cols: 120, rows: 40 });
    ws.recv({ id: h.id, t: "exit", code: 0, cleanup: "ephemeral" });
    expect(frames).toEqual([
      { id: h.id, t: "debugStatus", text: "pulling image busybox:1.36" },
      { id: h.id, t: "debugReady", pod: "web-0", container: "debugger-ab12c", ns: "default" },
      { id: h.id, t: "exit", code: 0, cleanup: "ephemeral" },
    ]);
    expect(out).toEqual(["# "]);
    expect(decodeBinary(ws.bin[0]!)).toMatchObject({ id: h.id });
    // After exit the stream is removed; closing sends nothing further.
    const sentBeforeClose = ws.sent.length;
    h.close();
    expect(ws.sent.length).toBe(sentBeforeClose);
  });
});
