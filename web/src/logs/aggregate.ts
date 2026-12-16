// The logs of every pod of a workload or a service. The pods come from a live table watch with the
// object's selector, so a rollout's new pods are picked up and removed ones end with a marker.
// Each container is an ordinary "logs" stream of the socket: the server checks every one of them
// like any other (RBAC by impersonation, protected namespaces). At most MAX_STREAMS are open.
// The same feed serves all containers of one pod (onePod), where the prefix is the container.

import type { PodLike } from "../containers";
import type { PodQuery } from "../drill";
import { cellText, type Col, type LogsMsg, type Row, type StreamFrame, type TableFrame } from "../ws/protocol";
import type { StreamHandle, WsClient } from "../ws/client";
import { headRoom, rangeOf, type Preset } from "./actions";
import type { LogTag } from "./buffer";
import type { FeedInfo, FeedSink, LogFeed } from "./feed";

/** Containers followed at once, over all pods. The server allows 32 subscriptions per socket. */
export const MAX_STREAMS = 20;
/** The waits before a stream that failed is opened again; the last one repeats. */
export const RETRY_MS = [1000, 2000, 4000, 8000, 15_000, 30_000];
/** Colours of the prefixes (.ll-tag-N in styles.css). */
export const TAG_COLOURS = 6;

/**
 * The containers worth following: the app containers, and the sidecars among the init containers.
 * init: the other init containers too (the logs of one pod show everything it ran).
 */
export function logContainers(pod: PodLike, init = false): string[] {
  return [
    ...(pod.spec?.initContainers ?? []).filter((c) => init || c.restartPolicy === "Always").map((c) => c.name),
    ...(pod.spec?.containers ?? []).map((c) => c.name),
  ];
}

interface Pod {
  uid: string;
  name: string;
  /** STATUS, READY and RESTARTS of its row: a change may mean there is something to read again. */
  sig: string;
  running: boolean;
  containers?: string[];
  fetching?: boolean;
  fetchTries: number;
  timer?: ReturnType<typeof setTimeout>;
}

interface Stream {
  pod: Pod;
  container: string;
  tag: LogTag;
  handle?: StreamHandle;
  /** live: open. done: it ended. wait: it failed and will be tried again. */
  state: "live" | "done" | "wait";
  /** The pod's sig when it was opened. */
  openedSig: string;
  lastLineAt: number;
  tries: number;
  /** A marker was written since the last line: do not write another. */
  said: boolean;
  timer?: ReturnType<typeof setTimeout>;
}

export interface AggregateOpts {
  ws: Pick<WsClient, "subscribe" | "openStream">;
  scope: string;
  kind: string;
  fileName: string;
  /** The object's pod selector, read once. */
  query(signal?: AbortSignal): Promise<PodQuery | { error: string }>;
  getPod(ns: string, name: string, signal?: AbortSignal): Promise<PodLike>;
  /** The name of the pod when the feed is one pod's containers. */
  onePod?: string;
  /** Lines the view keeps: a "head" range stops there. */
  cap: number;
  now?: () => number;
}

export function createAggregate(o: AggregateOpts): LogFeed & { dispose(): void } {
  const now = o.now ?? Date.now;
  const pods = new Map<string, Pod>();
  const streams = new Map<string, Stream>();
  const colours = new Map<string, number>();
  let sink: FeedSink | undefined;
  let preset: Preset;
  let ns = "";
  let selector: { labelSelector?: string; fieldSelector?: string } = {};
  let asked = false;
  let ready = false;
  let listed = false;
  let seen: Set<string> | null = null;
  let cols: Col[] = [];
  let unsub: (() => void) | undefined;
  let watchTimer: ReturnType<typeof setTimeout> | undefined;
  let problem: string | null = null;
  let cut = false;
  let taken = 0;
  let reconnected = false;
  let disposed = false;
  const ctrl = new AbortController();

  const sorted = () => [...pods.values()].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  const keyOf = (p: Pod, c: string) => `${p.uid}/${c}`;
  const mark = (text: string) => sink?.buf.mark(`── ${text} ──`);

  function fail(message: string) {
    if (problem !== message) sink?.error(message);
    problem = message;
  }

  // ---- the pods ----

  function watchPods() {
    unsub = o.ws.subscribe("v1/pods", ns, onPods, selector);
  }

  function onPods(f: TableFrame) {
    if (disposed || f.t === "stale") return; // the last known pods stay
    if (f.t === "err") {
      if (f.reason === "rate_limited") watchTimer = setTimeout(watchPods, 2000);
      else fail(`cannot watch the pods: ${f.code ? f.code + " " : ""}${f.message}`);
    } else if (f.t === "cols") {
      // A snapshot starts (the first one, or after a reconnect): pods it does not name are gone.
      problem = null;
      cols = f.cols;
      seen = new Set();
    } else if (f.t === "rows") {
      problem = null;
      for (const r of f.rows) {
        upsert(r);
        seen?.add(r.uid);
      }
      if (!f.more) {
        if (seen) for (const uid of [...pods.keys()]) if (!seen.has(uid)) remove(uid);
        seen = null;
        listed = true;
      }
    } else {
      problem = null;
      // Deletions first: a StatefulSet's new pod has the name of the one it replaces.
      for (const uid of f.del ?? []) remove(uid);
      for (const r of [...(f.add ?? []), ...(f.upd ?? [])]) upsert(r);
    }
    fill();
    sink?.draw();
  }

  function upsert(r: Row) {
    const cell = (name: string) => {
      const i = cols.findIndex((c) => c.name.toUpperCase() === name);
      return i < 0 ? "" : cellText(r.cells[i]);
    };
    const status = cell("STATUS");
    const sig = `${status}|${cell("READY")}|${cell("RESTARTS")}`;
    const running = status === "Running";
    const p = pods.get(r.uid);
    if (!p) {
      pods.set(r.uid, { uid: r.uid, name: r.name, sig, running, fetchTries: 0 });
      return;
    }
    const changed = p.sig !== sig;
    p.sig = sig;
    p.running = running;
    // Running again (a restart, a container that came up): read what is new at once.
    if (changed && running) for (const s of streams.values()) if (s.pod === p && s.state !== "live") reopen(s);
  }

  function remove(uid: string) {
    const p = pods.get(uid);
    if (!p) return;
    clearTimeout(p.timer);
    pods.delete(uid);
    let followed = false;
    for (const [k, s] of streams) {
      if (s.pod !== p) continue;
      followed = true;
      close(s);
      streams.delete(k);
    }
    if (followed) mark(`pod ${p.name} is gone`);
  }

  function readPod(p: Pod) {
    p.fetching = true;
    o.getPod(ns, p.name, ctrl.signal).then(
      (obj) => {
        p.fetching = false;
        if (disposed || pods.get(p.uid) !== p) return;
        p.containers = logContainers(obj, o.onePod !== undefined);
        fill();
        sink?.draw();
      },
      (e: unknown) => {
        if (disposed || pods.get(p.uid) !== p) return;
        fail(`cannot read pod ${p.name}: ${e instanceof Error ? e.message : String(e)}`);
        // Stays "fetching" until the wait is over, so that it is not asked in a loop.
        p.timer = setTimeout(
          () => {
            p.fetching = false;
            fill();
          },
          RETRY_MS[Math.min(p.fetchTries++, RETRY_MS.length - 1)],
        );
        sink?.draw();
      },
    );
  }

  // ---- the streams ----

  /** Opens what the cap still has room for, by pod name. Open streams are never pushed out. */
  function fill() {
    if (!sink || cut || disposed) return;
    let asking = 0;
    for (const p of sorted()) {
      if (streams.size >= MAX_STREAMS) return;
      if (!p.containers) {
        // Each pod needs at least one stream: read no more pods than there is room for.
        if (streams.size + asking >= MAX_STREAMS) continue;
        asking++;
        if (!p.fetching) readPod(p);
        continue;
      }
      for (const c of p.containers) {
        const k = keyOf(p, c);
        if (streams.has(k) || streams.size >= MAX_STREAMS) continue;
        const text = o.onePod === undefined ? `${p.name}/${c}` : c;
        let colour = colours.get(text);
        if (colour === undefined) colours.set(text, (colour = colours.size % TAG_COLOURS));
        const s: Stream = { pod: p, container: c, tag: { text, colour }, state: "live", openedSig: p.sig, lastLineAt: 0, tries: 0, said: false };
        streams.set(k, s);
        open(s);
        if (cut) return;
      }
    }
  }

  function message(s: Stream): Omit<LogsMsg, "id"> {
    const range: { tailLines?: number; sinceSeconds?: number } = s.lastLineAt
      ? { sinceSeconds: Math.max(1, Math.ceil((now() - s.lastLineAt) / 1000) + 1) }
      : rangeOf(preset);
    return { op: "logs", ns, pod: s.pod.name, container: s.container, follow: true, previous: false, timestamps: true, ...range };
  }

  function open(s: Stream) {
    s.state = "live";
    s.openedSig = s.pod.sig;
    s.handle = o.ws.openStream(message(s), {
      onFrame: (f) => onLog(s, f),
      onReconnect: () => {
        // A "head" range cannot resume: it would read the start again.
        if (preset.head) return null;
        if (!reconnected) {
          reconnected = true;
          mark("reconnected: lines written while offline may be repeated or missing");
          sink?.draw();
        }
        return { ...message(s), id: "" };
      },
    });
  }

  function onLog(s: Stream, f: StreamFrame) {
    if (disposed || !sink) return;
    if (f.t === "log") {
      s.lastLineAt = now();
      s.tries = 0;
      s.said = false;
      reconnected = false;
      if (!preset.head) sink.buf.push(f.lines, s.tag);
      else {
        // One head budget for all streams: the first lines to arrive, then everything stops.
        const n = headRoom(taken, o.cap - 1, f.lines.length);
        sink.buf.push(f.lines.slice(0, n), s.tag);
        taken += n;
        if (n < f.lines.length) {
          cut = true;
          for (const x of streams.values()) close(x);
          mark(`head: first ${taken} lines shown, the rest is cut (press 0 to tail)`);
          sink.cut();
        }
      }
    } else if (f.t === "end") {
      s.state = "done";
      if (!s.said) mark(`${s.tag.text}: stream ended`);
      s.said = true;
      // The change that will bring more lines may have been reported before this end.
      if (s.pod.running && s.pod.sig !== s.openedSig) s.timer = setTimeout(() => reopen(s), RETRY_MS[0]);
    } else if (f.t === "err") {
      if (f.code === 403) {
        // Kubernetes or k9w refuses: asking again does not help.
        s.state = "done";
        mark(`${s.tag.text}: ${f.code} ${f.message}`);
        fail(`${f.code} ${f.message}`);
      } else {
        s.state = "wait";
        // A rate limit passes by itself and is not worth a line.
        if (!s.said && f.reason !== "rate_limited" && f.reason !== "disconnected") {
          mark(`${s.tag.text}: ${f.message} (trying again)`);
          s.said = true;
        }
        if (!(preset.head && f.reason === "disconnected")) s.timer = setTimeout(() => reopen(s), RETRY_MS[Math.min(s.tries++, RETRY_MS.length - 1)]);
      }
    }
    sink.draw();
  }

  function close(s: Stream) {
    clearTimeout(s.timer);
    s.handle?.close();
    s.handle = undefined;
  }

  function reopen(s: Stream) {
    if (cut || disposed) return;
    close(s);
    open(s);
  }

  function closeAll() {
    for (const s of streams.values()) close(s);
    streams.clear();
  }

  // ---- the feed ----

  function info(): FeedInfo {
    const followed = new Set([...streams.values()].map((s) => s.pod.uid)).size;
    const missing = [...pods.values()].some((p) => !p.containers || p.containers.some((c) => !streams.has(keyOf(p, c))));
    let notice: string | null = null;
    const n = (count: number, what: string) => `${count} ${what}${count === 1 ? "" : "s"}`;
    if (o.onePod !== undefined) {
      if (streams.size >= MAX_STREAMS && missing) notice = `Capped at ${MAX_STREAMS} log streams: not all containers of the pod are followed.`;
      else if (ready && listed && pods.size === 0) notice = `Pod ${o.onePod} is not there. It is picked up if it appears.`;
      return { extra: ready && listed ? `<${n(streams.size, "container")}>` : "", notice, problem };
    }
    if (streams.size >= MAX_STREAMS && missing)
      notice = `Capped at ${MAX_STREAMS} log streams: following ${followed} of ${pods.size} pods${followed === pods.size ? ", not all of their containers" : ""}.`;
    else if (ready && listed && pods.size === 0) notice = "No pods match the selector yet: new ones are picked up as they appear.";
    return { extra: ready && listed ? `<${n(pods.size, "pod")}, ${n(streams.size, "container")}>` : "", notice, problem };
  }

  return {
    scope: o.scope,
    kind: o.kind,
    fileName: o.fileName,
    info,
    start(p, to) {
      closeAll();
      preset = p;
      sink = to;
      cut = false;
      taken = 0;
      reconnected = false;
      if (!asked) {
        asked = true;
        o.query(ctrl.signal).then(
          (q) => {
            if (disposed) return;
            if ("error" in q) fail(q.error);
            else {
              ns = q.ns;
              selector = q.fieldSelector ? { fieldSelector: q.fieldSelector } : { labelSelector: q.labelSelector ?? "" };
              ready = true;
              watchPods();
            }
            sink?.draw();
          },
          (e: unknown) => {
            asked = false;
            fail(`cannot read ${o.kind} ${o.scope}: ${e instanceof Error ? e.message : String(e)}`);
            sink?.draw();
          },
        );
        return;
      }
      fill();
    },
    dispose() {
      disposed = true;
      ctrl.abort();
      closeAll();
      for (const p of pods.values()) clearTimeout(p.timer);
      clearTimeout(watchTimer);
      unsub?.();
    },
  };
}
