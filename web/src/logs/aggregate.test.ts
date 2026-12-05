import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PodLike } from "../containers";
import type { StreamHandlers, StreamOpen } from "../ws/client";
import type { LogsMsg, Row, StreamFrame, TableFrame } from "../ws/protocol";
import { linesText, PRESETS } from "./actions";
import { createAggregate, logContainers, MAX_STREAMS, type AggregateOpts } from "./aggregate";
import { LogBuffer } from "./buffer";
import type { FeedSink } from "./feed";

const TAIL = PRESETS[0]!;
const HEAD = PRESETS[1]!;
const COLS = ["NAME", "READY", "STATUS", "RESTARTS"].map((name) => ({ name, priority: 0 }));
const row = (name: string, status = "Running", restarts = 0, uid = name): Row => ({ uid, ns: "d", name, cells: [name, "1/1", status, restarts] });

interface Opened {
  msg: Omit<LogsMsg, "id">;
  h: StreamHandlers;
  closed: boolean;
}

function setup(opts: { containers?: (pod: string) => string[]; cap?: number; query?: AggregateOpts["query"]; getPod?: AggregateOpts["getPod"]; onePod?: string; init?: string[]; noClock?: boolean; onOpen?: (o: Opened) => void } = {}) {
  const opened: Opened[] = [];
  const subs: { gvr: string; ns: string; sel?: string; onFrame: (f: TableFrame) => void; off: boolean }[] = [];
  const got: string[] = [];
  const errors: string[] = [];
  let cut = 0;
  const buf = new LogBuffer(opts.cap ?? 1000);
  const sink: FeedSink = { buf, draw: () => {}, cut: () => cut++, error: (m) => errors.push(m) };
  const agg = createAggregate({
    ws: {
      subscribe: (gvr, ns, onFrame, sel) => {
        const s = { gvr, ns, sel: sel?.labelSelector ?? sel?.fieldSelector, onFrame, off: false };
        subs.push(s);
        return () => {
          s.off = true;
        };
      },
      openStream: (msg: StreamOpen, h: StreamHandlers) => {
        const o: Opened = { msg: msg as Omit<LogsMsg, "id">, h, closed: false };
        opened.push(o);
        opts.onOpen?.(o);
        return { id: String(opened.length), sendData: () => {}, resize: () => {}, close: () => void (o.closed = true) };
      },
    },
    scope: "d/web",
    kind: "deployment",
    fileName: "deployment-web",
    query: opts.query ?? (async () => ({ ns: "d", labelSelector: "app=web", label: "app=web" })),
    getPod:
      opts.getPod ??
      (async (_, name) => {
        got.push(name);
        return { spec: { initContainers: (opts.init ?? []).map((n) => ({ name: n })), containers: (opts.containers?.(name) ?? ["app"]).map((n) => ({ name: n })) } } as PodLike;
      }),
    cap: opts.cap ?? 1000,
    onePod: opts.onePod,
    ...(opts.noClock ? {} : { now: () => Date.now() }),
  });
  const table = (f: Record<string, unknown>) => subs.at(-1)!.onFrame({ id: "1", ...f } as unknown as TableFrame);
  const live = () => opened.filter((o) => !o.closed);
  const stream = (pod: string, container = "app") => {
    const o = live().findLast((x) => x.msg.pod === pod && x.msg.container === container);
    if (!o) throw new Error(`no stream for ${pod}/${container}`);
    return o;
  };
  const send = (o: Opened, f: Record<string, unknown>) => o.h.onFrame({ id: "x", ...f } as unknown as StreamFrame);
  const settle = () => vi.advanceTimersByTimeAsync(0);
  async function start(rows: Row[], preset = TAIL) {
    agg.start(preset, sink);
    await settle();
    table({ t: "cols", cols: COLS });
    table({ t: "rows", rows });
    await settle();
  }
  return { agg, buf, sink, opened, subs, got, errors, table, live, stream, send, settle, start, cuts: () => cut, text: () => linesText(buf, false, true) };
}

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

describe("logContainers", () => {
  it("takes the app containers and the sidecars", () => {
    expect(
      logContainers({
        spec: { initContainers: [{ name: "setup" }, { name: "proxy", restartPolicy: "Always" }], containers: [{ name: "app" }, { name: "side" }] },
      } as PodLike),
    ).toEqual(["proxy", "app", "side"]);
  });
});

describe("aggregated logs", () => {
  it("watches the pods of the selector and follows each container", async () => {
    const t = setup({ containers: () => ["app", "side"] });
    await t.start([row("web-b"), row("web-a")]);
    expect(t.subs).toMatchObject([{ gvr: "v1/pods", ns: "d", sel: "app=web" }]);
    expect(t.live().map((o) => `${o.msg.pod}/${o.msg.container}`)).toEqual(["web-a/app", "web-a/side", "web-b/app", "web-b/side"]);
    expect(t.opened[0]!.msg).toMatchObject({ op: "logs", ns: "d", follow: true, previous: false, timestamps: true, tailLines: 200 });
    t.send(t.stream("web-b"), { t: "log", lines: ["2026-01-01T00:00:00Z one"] });
    t.send(t.stream("web-a", "side"), { t: "log", lines: ["2026-01-01T00:00:01Z two"] });
    expect(t.text()).toBe("web-b/app one\nweb-a/side two\n");
    expect(t.buf.at(0)!.tag!.colour).not.toBe(t.buf.at(1)!.tag!.colour);
    expect(t.agg.info()).toEqual({ extra: "<2 pods, 4 containers>", notice: null, problem: null });
  });

  it("caps the streams, reads no more pods than it needs, and fills a free slot", async () => {
    const t = setup({ containers: () => ["app", "side"] });
    const names = Array.from({ length: 25 }, (_, i) => `web-${String(i).padStart(2, "0")}`);
    await t.start(names.map((n) => row(n)));
    expect(t.live()).toHaveLength(MAX_STREAMS);
    expect(t.got.length).toBeLessThanOrEqual(MAX_STREAMS);
    expect(t.agg.info().notice).toBe("Capped at 20 log streams: following 10 of 25 pods.");
    t.table({ t: "diff", del: ["web-00"] });
    await t.settle();
    expect(t.live()).toHaveLength(MAX_STREAMS);
    expect(t.live().some((o) => o.msg.pod === "web-10")).toBe(true);
    expect(t.text()).toContain("── pod web-00 is gone ──");
  });

  it("picks up a rollout: new pods open, removed pods end with a marker", async () => {
    const t = setup();
    await t.start([row("web-old")]);
    const old = t.stream("web-old");
    t.table({ t: "diff", add: [row("web-new", "Pending")] });
    await t.settle();
    expect(t.stream("web-new")).toBeTruthy();
    t.table({ t: "diff", del: ["web-old"] });
    expect(old.closed).toBe(true);
    expect(t.text()).toContain("pod web-old is gone");
    expect(t.agg.info().extra).toBe("<1 pod, 1 container>");
  });

  it("drops pods a new snapshot does not name (after a reconnect)", async () => {
    const t = setup();
    await t.start([row("a"), row("b")]);
    t.table({ t: "cols", cols: COLS });
    t.table({ t: "rows", rows: [row("b")] });
    expect(t.live().map((o) => o.msg.pod)).toEqual(["b"]);
    expect(t.text()).toContain("pod a is gone");
  });

  it("retries a container that is not ready, and at once when its pod starts running", async () => {
    const t = setup();
    await t.start([row("a", "ContainerCreating")]);
    const first = t.stream("a");
    t.send(first, { t: "err", code: 400, message: "container is waiting to start" });
    expect(t.text()).toBe("── a/app: container is waiting to start (trying again) ──\n");
    await vi.advanceTimersByTimeAsync(1000);
    expect(t.opened).toHaveLength(2);
    t.send(t.stream("a"), { t: "err", code: 400, message: "container is waiting to start" });
    t.table({ t: "diff", upd: [row("a", "Running")] });
    expect(t.opened).toHaveLength(3);
    // Said once, not at every attempt.
    expect(t.buf.length).toBe(1);
  });

  it("resumes a stream that ended once the pod runs again, from the last line on", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.send(t.stream("a"), { t: "log", lines: ["x"] });
    t.send(t.stream("a"), { t: "end" });
    expect(t.text()).toContain("── a/app: stream ended ──");
    await vi.advanceTimersByTimeAsync(5000);
    expect(t.opened).toHaveLength(1);
    t.table({ t: "diff", upd: [row("a", "Running", 1)] });
    expect(t.opened).toHaveLength(2);
    expect(t.opened[1]!.msg.sinceSeconds).toBe(6);
    expect(t.opened[1]!.msg.tailLines).toBeUndefined();
  });

  it("resumes when the pod changed before the end of the stream arrived", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.table({ t: "diff", upd: [row("a", "Running", 1)] });
    t.send(t.stream("a"), { t: "end" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(t.opened).toHaveLength(2);
    // Nothing changed since then: this end is the end.
    t.send(t.stream("a"), { t: "end" });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(t.opened).toHaveLength(2);
  });

  it("does not retry what is refused", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.send(t.stream("a"), { t: "err", code: 403, message: "pods \"a\" is forbidden" });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(t.opened).toHaveLength(1);
    expect(t.agg.info().problem).toContain("forbidden");
    expect(t.errors).toHaveLength(1);
  });

  it("waits out a rate limit without a line", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.send(t.stream("a"), { t: "err", code: 429, reason: "rate_limited", message: "too many" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(t.opened).toHaveLength(2);
    expect(t.buf.length).toBe(0);
  });

  it("marks a reconnect once for all streams and resumes from the last line", async () => {
    const t = setup();
    await t.start([row("a"), row("b")]);
    t.send(t.stream("a"), { t: "log", lines: ["x"] });
    await vi.advanceTimersByTimeAsync(3000);
    const a = t.stream("a").h.onReconnect!() as LogsMsg;
    const b = t.stream("b").h.onReconnect!() as LogsMsg;
    expect(a.sinceSeconds).toBe(4);
    expect(b.tailLines).toBe(200);
    expect(t.text().match(/reconnected/g)).toHaveLength(1);
  });

  it("shares one head budget between the streams, then stops", async () => {
    const t = setup({ cap: 5 });
    await t.start([row("a"), row("b")], HEAD);
    expect(t.opened[0]!.msg.tailLines).toBeUndefined();
    expect(t.stream("a").h.onReconnect!()).toBeNull();
    t.send(t.stream("a"), { t: "log", lines: ["1", "2", "3"] });
    t.send(t.stream("b"), { t: "log", lines: ["4", "5", "6"] });
    expect(t.live()).toHaveLength(0);
    expect(t.cuts()).toBe(1);
    expect(t.buf.length).toBe(5);
    expect(t.text()).toContain("head: first 4 lines shown");
    t.table({ t: "diff", add: [row("c")] });
    await t.settle();
    expect(t.live()).toHaveLength(0);
  });

  it("starts again for another range with the pods it knows", async () => {
    const t = setup();
    await t.start([row("a")]);
    const first = t.stream("a");
    t.buf.clear();
    t.agg.start(PRESETS[2]!, t.sink);
    expect(first.closed).toBe(true);
    expect(t.stream("a").msg.sinceSeconds).toBe(60);
    expect(t.subs).toHaveLength(1);
  });

  it("says when there are no pods, and why there are none to watch", async () => {
    const t = setup();
    await t.start([]);
    expect(t.agg.info().notice).toContain("No pods match");
    const bad = setup({ query: async () => ({ error: "service x has no selector, so it selects no pods" }) });
    bad.agg.start(TAIL, bad.sink);
    await bad.settle();
    expect(bad.subs).toHaveLength(0);
    expect(bad.agg.info().problem).toContain("no selector");
  });

  it("closes everything on dispose", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.agg.dispose();
    expect(t.live()).toHaveLength(0);
    expect(t.subs[0]!.off).toBe(true);
    // Frames after dispose are ignored
    t.table({ t: "diff", add: [row("b")] });
    t.send(t.opened[0]!, { t: "log", lines: ["late"] });
  });

  it("retries failed pod reads and handles query rejection, stale frames, rate_limited watch, and watch errors", async () => {
    let failRead = 0;
    const t = setup({
      getPod: async () => {
        failRead++;
        if (failRead === 1) throw new Error("transient");
        if (failRead === 2) throw "string-err";
        return { spec: { containers: [{ name: "app" }] } };
      },
    });
    await t.start([row("a")]);
    expect(t.agg.info().problem).toContain("cannot read pod a: transient");
    await vi.advanceTimersByTimeAsync(1000);
    await t.settle();
    expect(t.agg.info().problem).toContain("cannot read pod a: string-err");
    await vi.advanceTimersByTimeAsync(2000);
    await t.settle();
    expect(t.live()).toHaveLength(1);

    // Stale frame and unknown del are ignored
    t.table({ t: "stale", code: 503, message: "lag" });
    t.table({ t: "diff", del: ["missing-uid"] });
    // Rate-limited watch retries after 2s; hard watch error sets problem
    t.table({ t: "err", code: 429, reason: "rate_limited", message: "slow down" });
    await vi.advanceTimersByTimeAsync(2000);
    expect(t.subs).toHaveLength(2);
    t.table({ t: "err", code: 0, message: "broken" });
    expect(t.agg.info().problem).toBe("cannot watch the pods: broken");

    // Query rejection resets asked and reports problem
    const qErr = setup({ query: async () => Promise.reject(new Error("boom")) });
    qErr.agg.start(TAIL, qErr.sink);
    await qErr.settle();
    expect(qErr.agg.info().problem).toContain("cannot read");
    const qStr = setup({ query: async () => Promise.reject("raw") });
    qStr.agg.start(TAIL, qStr.sink);
    await qStr.settle();
    expect(qStr.agg.info().problem).toContain("raw");
  });
});

describe("all containers of one pod", () => {
  const query = async () => ({ ns: "d", fieldSelector: "metadata.name=web-a", label: "web-a" });

  it("watches the pod by name, follows the init containers too and tags lines with the container", async () => {
    const t = setup({ onePod: "web-a", query, init: ["setup"], containers: () => ["app", "side"] });
    await t.start([row("web-a")]);
    expect(t.subs[0]!.sel).toBe("metadata.name=web-a");
    expect(t.live().map((o) => o.msg.container)).toEqual(["setup", "app", "side"]);
    t.send(t.stream("web-a", "side"), { t: "log", lines: ["hello"] });
    expect(t.text()).toBe("side hello\n");
    expect(t.agg.info().extra).toBe("<3 containers>");
  });

  it("is capped like the logs of many pods, and says when the pod is gone", async () => {
    const t = setup({ onePod: "web-a", query, containers: () => Array.from({ length: MAX_STREAMS + 2 }, (_, i) => `c${i}`) });
    await t.start([row("web-a")]);
    expect(t.live()).toHaveLength(MAX_STREAMS);
    expect(t.agg.info().notice).toMatch(/not all containers/);
    t.table({ t: "diff", del: ["web-a"] });
    expect(t.agg.info().notice).toBe("Pod web-a is not there. It is picked up if it appears.");
  });
});

describe("aggregated logs: less common turns", () => {
  it("a pod with no spec has no containers", () => {
    expect(logContainers({} as PodLike)).toEqual([]);
    expect(logContainers({ spec: {} } as PodLike, true)).toEqual([]);
  });

  it("uses the real clock when none is given", async () => {
    vi.setSystemTime(new Date("2026-01-01T00:00:00Z"));
    const t = setup({ noClock: true });
    await t.start([row("a")]);
    t.send(t.stream("a"), { t: "log", lines: ["x"] });
    vi.setSystemTime(new Date("2026-01-01T00:00:09Z"));
    expect((t.stream("a").h.onReconnect!() as LogsMsg).sinceSeconds).toBe(10);
  });

  it("two pods of one name (a StatefulSet replacement) both get followed", async () => {
    const t = setup();
    await t.start([row("db-0", "Running", 0, "u1"), row("db-0", "Running", 0, "u2"), row("a")]);
    expect(t.live().map((o) => o.msg.pod)).toEqual(["a", "db-0", "db-0"]);
  });

  it("says a watch error once, with its code", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.table({ t: "err", code: 500, message: "broken" });
    t.table({ t: "err", code: 500, message: "broken" });
    expect(t.agg.info().problem).toBe("cannot watch the pods: 500 broken");
    expect(t.errors).toEqual(["cannot watch the pods: 500 broken"]);
  });

  it("waits for the last page of a snapshot, and takes a page with no snapshot start as it is", async () => {
    const t = setup();
    t.agg.start(TAIL, t.sink);
    await t.settle();
    t.table({ t: "cols", cols: COLS });
    t.table({ t: "rows", rows: [row("a")], more: true });
    expect(t.agg.info().extra).toBe("");
    t.table({ t: "rows", rows: [row("b")] });
    await t.settle();
    expect(t.agg.info().extra).toBe("<2 pods, 2 containers>");
    // a further page without a cols frame first drops nothing
    t.table({ t: "rows", rows: [row("c")] });
    await t.settle();
    expect(t.live().map((o) => o.msg.pod)).toEqual(["a", "b", "c"]);
  });

  it("a status column the watch does not send reads as empty", async () => {
    const t = setup();
    t.agg.start(TAIL, t.sink);
    await t.settle();
    t.table({ t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.table({ t: "rows", rows: [{ uid: "a", ns: "d", name: "a", cells: ["a"] }] });
    await t.settle();
    // not Running: an ended stream is not resumed
    t.send(t.stream("a"), { t: "end" });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(t.opened).toHaveLength(1);
  });

  it("a pod that goes before its streams opened leaves no marker", async () => {
    let answer!: (p: PodLike) => void;
    const t = setup({ getPod: () => new Promise<PodLike>((r) => (answer = r)) });
    await t.start([row("a")]);
    t.table({ t: "diff", del: ["a"] });
    answer({ spec: { containers: [{ name: "app" }] } } as PodLike);
    await t.settle();
    expect(t.opened).toHaveLength(0);
    expect(t.buf.length).toBe(0);
  });

  it("a pod read that fails after the pod went, or after dispose, is not reported", async () => {
    let fail!: (e: Error) => void;
    const t = setup({ getPod: () => new Promise<PodLike>((_, f) => (fail = f)) });
    await t.start([row("a")]);
    t.table({ t: "diff", del: ["a"] });
    fail(new Error("late"));
    await t.settle();
    expect(t.agg.info().problem).toBeNull();

    let answer!: (p: PodLike) => void;
    const u = setup({ getPod: () => new Promise<PodLike>((r) => (answer = r)) });
    await u.start([row("a")]);
    u.agg.dispose();
    answer({ spec: { containers: [{ name: "app" }] } } as PodLike);
    await u.settle();
    expect(u.opened).toHaveLength(0);
  });

  it("ignores other stream frames", async () => {
    const t = setup();
    await t.start([row("a")]);
    t.send(t.stream("a"), { t: "exit", code: 0 });
    expect(t.buf.length).toBe(0);
    expect(t.live()).toHaveLength(1);
  });

  it("a head range does not retry a dropped connection, but retries other failures", async () => {
    const t = setup();
    await t.start([row("a"), row("b")], HEAD);
    t.send(t.stream("a"), { t: "err", code: 0, reason: "disconnected", message: "gone" });
    t.send(t.stream("b"), { t: "err", code: 500, message: "boom" });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(t.opened.map((o) => o.msg.pod)).toEqual(["a", "b", "b"]);
  });

  it("after a head range was cut, a pod running again opens nothing", async () => {
    const t = setup({ cap: 3 });
    await t.start([row("a"), row("b")], HEAD);
    t.send(t.stream("a"), { t: "end" });
    t.send(t.stream("b"), { t: "log", lines: ["1", "2", "3"] });
    expect(t.cuts()).toBe(1);
    t.table({ t: "diff", upd: [row("a", "Running", 1)] });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(t.opened).toHaveLength(2);
  });

  it("stops opening streams once a head range is cut while it opens them", async () => {
    // A stream that answers at once (as a mock can) fills the budget during the fill.
    const t = setup({ cap: 3, containers: () => ["app", "side"], onOpen: (o) => o.msg.container === "app" && o.h.onFrame({ id: "x", t: "log", lines: ["1", "2", "3"] } as StreamFrame) });
    await t.start([row("a")], HEAD);
    expect(t.opened.map((o) => o.msg.container)).toEqual(["app"]);
    expect(t.cuts()).toBe(1);
  });

  it("one pod: no count before the pod list is read", async () => {
    let q!: (v: { ns: string; fieldSelector: string; label: string }) => void;
    const t = setup({ onePod: "web-a", query: () => new Promise((r) => (q = r)) });
    t.agg.start(TAIL, t.sink);
    expect(t.agg.info()).toEqual({ extra: "", notice: null, problem: null });
    q({ ns: "d", fieldSelector: "metadata.name=web-a", label: "web-a" });
    await t.settle();
    expect(t.subs).toHaveLength(1);
  });

  it("capped with every pod followed says not all of their containers are", async () => {
    const t = setup({ containers: () => Array.from({ length: MAX_STREAMS + 1 }, (_, i) => `c${i}`) });
    await t.start([row("a")]);
    expect(t.agg.info().notice).toBe(`Capped at ${MAX_STREAMS} log streams: following 1 of 1 pods, not all of their containers.`);
  });

  it("a query answered after dispose starts no watch; one with no selector watches everything", async () => {
    let q!: (v: { ns: string; label: string }) => void;
    const t = setup({ query: () => new Promise((r) => (q = r)) });
    t.agg.start(TAIL, t.sink);
    t.agg.dispose();
    q({ ns: "d", label: "" });
    await t.settle();
    expect(t.subs).toHaveLength(0);

    const u = setup({ query: async () => ({ ns: "d", label: "all" }) });
    await u.start([row("a")]);
    expect(u.subs).toMatchObject([{ gvr: "v1/pods", ns: "d", sel: "" }]);
  });
});
