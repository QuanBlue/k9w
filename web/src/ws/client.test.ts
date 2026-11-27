import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { backoffDelay, WsClient, wsURL } from "./client";
import type { TableFrame } from "./protocol";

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
  send(s: string) {
    this.sent.push(JSON.parse(s));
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
});
