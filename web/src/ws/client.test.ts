import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { backoffDelay, WsClient, wsURL } from "./client";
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
    expect(wsURL({ protocol: "https:", host: "w9s.example" })).toBe("wss://w9s.example/ws");
    expect(wsURL({ protocol: "http:", host: "localhost:5173" })).toBe("ws://localhost:5173/ws");
    expect(wsURL({ protocol: "https:", host: "admin.example" }, "/a/w9s")).toBe("wss://admin.example/a/w9s/ws");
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
});
