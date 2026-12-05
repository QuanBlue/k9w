import { describe, expect, it } from "vitest";
import { ACTIVITY_EVENTS, createKeepAlive, installKeepAlive } from "./keepalive";

function setup(start = 0) {
  let t = start;
  let last = start; // the boot /api/me
  const pings: number[] = [];
  const onActivity = createKeepAlive({
    now: () => t,
    lastRequest: () => last,
    ping: () => {
      pings.push(t);
      last = t;
      return Promise.resolve();
    },
  });
  return {
    onActivity,
    pings,
    at: (ms: number) => (t = ms),
    request: (ms: number) => (last = ms),
  };
}

const flush = () => new Promise((r) => setTimeout(r, 0));

describe("keep-alive", () => {
  it("pings at most once per minute while active", async () => {
    const k = setup();
    for (let s = 0; s <= 180; s += 5) {
      k.at(s * 1000);
      k.onActivity();
      await flush();
    }
    expect(k.pings).toEqual([60_000, 120_000, 180_000]);
  });

  it("sends nothing while idle, then pings on the next activity", async () => {
    const k = setup();
    k.at(10 * 60_000); // ten idle minutes: no calls at all
    expect(k.pings).toEqual([]);
    k.onActivity();
    await flush();
    expect(k.pings).toEqual([600_000]);
  });

  it("counts any recent API request as the keep-alive", async () => {
    const k = setup();
    k.request(50_000); // e.g. a describe
    k.at(70_000);
    k.onActivity();
    await flush();
    expect(k.pings).toEqual([]);
    k.at(111_000);
    k.onActivity();
    await flush();
    expect(k.pings).toEqual([111_000]);
  });

  it("does not stack pings while one is in flight", () => {
    let n = 0;
    const on = createKeepAlive({ now: () => 120_000, lastRequest: () => 0, ping: () => (n++, new Promise(() => {})) });
    on();
    on();
    on();
    expect(n).toBe(1);
  });

  it("clears inflight when a ping fails so later activity can ping again", async () => {
    let calls = 0;
    const on = createKeepAlive({
      now: () => 120_000,
      lastRequest: () => 0,
      ping: () => (++calls === 1 ? Promise.reject(new Error("offline")) : Promise.resolve()),
    });
    on();
    await flush();
    on();
    await flush();
    expect(calls).toBe(2);
  });

  it("uses Date.now and window by default", async () => {
    let pinged = 0;
    const on = createKeepAlive({ lastRequest: () => 0, ping: () => (++pinged, Promise.resolve()) });
    on();
    await flush();
    expect(pinged).toBe(1);

    const added: string[] = [];
    const removed: string[] = [];
    const prevWindow = globalThis.window;
    (globalThis as any).window = {
      addEventListener: (ev: string) => added.push(ev),
      removeEventListener: (ev: string) => removed.push(ev),
    };
    try {
      const off = installKeepAlive(() => {});
      expect(added).toEqual([...ACTIVITY_EVENTS]);
      off();
      expect(removed).toEqual([...ACTIVITY_EVENTS]);
    } finally {
      (globalThis as any).window = prevWindow;
    }
  });

  it("listens in the capture phase for every activity event and uninstalls", () => {
    const added: string[] = [];
    const removed: string[] = [];
    const target = {
      addEventListener: (ev: string, _f: unknown, o: { capture: boolean }) => o.capture && added.push(ev),
      removeEventListener: (ev: string) => removed.push(ev),
    } as unknown as Window;
    const off = installKeepAlive(() => {}, target);
    expect(added).toEqual([...ACTIVITY_EVENTS]);
    off();
    expect(removed).toEqual([...ACTIVITY_EVENTS]);
  });
});
