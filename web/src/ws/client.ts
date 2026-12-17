// One multiplexed WebSocket per tab with reconnect and re-subscribe.
// Table subscriptions are re-sent after a reconnect. Log and exec streams
// decide for themselves (see StreamHandlers.onReconnect).

import { createSignal, type Accessor } from "solid-js";
import { reportClusterGone } from "../api";
import { isApiServerWsReason } from "../apiProblem";
import {
  decodeBinary,
  encodeBinary,
  parseFrame,
  type ClientMsg,
  type DebugMsg,
  type ErrFrame,
  type AiMsg,
  type ExecMsg,
  type LogsMsg,
  type StatsFrame,
  type StatsMsg,
  type StreamFrame,
  type SubMsg,
  type TableFrame,
  type TermFrame,
} from "./protocol";

export type ConnState = "connecting" | "open" | "closed";
export type GateVerdict = "ok" | "retry" | "stop";

export interface Selectors {
  labelSelector?: string;
  fieldSelector?: string;
}

interface Sub {
  msg: SubMsg | StatsMsg;
  onFrame: (f: TableFrame | StatsFrame) => void;
  /** Times in a row the server refused it for its rate limit, and the pending ask. */
  refused?: number;
  /** Times the server ended it for falling behind (client_too_slow); only a reconnect resets it. */
  slow?: number;
  retry?: ReturnType<typeof setTimeout>;
}

export interface StreamHandlers {
  onFrame: (f: StreamFrame) => void;
  /** Binary payload (terminal output) for this stream. */
  onData?: (b: Uint8Array) => void;
  /**
   * Called when the socket came back after a drop while the stream was open.
   * Return the message to re-open the stream with, or null to end it; ending
   * delivers an err frame with reason "disconnected".
   */
  onReconnect?: () => LogsMsg | ExecMsg | DebugMsg | null;
  /** The terminal is ready: its session token for file transfers (exec and debug streams). */
  onTerm?: (f: TermFrame) => void;
}

export interface StreamHandle {
  readonly id: string;
  sendData(b: Uint8Array | string): void;
  resize(cols: number, rows: number): void;
  close(): void;
}

interface Stream {
  msg: LogsMsg | ExecMsg | DebugMsg | AiMsg;
  h: StreamHandlers;
  /** Sent on the current socket. */
  live: boolean;
  /** Sent on any socket. */
  sent: boolean;
}

const BACKOFF_MIN_MS = 500;
const BACKOFF_MAX_MS = 30_000;
/** A connection counts as healthy once it has delivered a frame or lived this long. */
const HEALTHY_AFTER_MS = 5_000;
/**
 * A subscription refused for the rate limit (it refills at 10 a second) is asked for again after
 * these waits. The view gets the error only when the last one is refused too.
 */
export const RATE_RETRY_MS: readonly number[] = [1_000, 2_000, 4_000, 8_000];

/**
 * A subscription the server ended for falling too far behind (client_too_slow) is asked for again
 * after these waits; the view keeps its rows meanwhile. A table that keeps outrunning the browser
 * gets the error after the last one, so it does not loop.
 */
export const SLOW_RETRY_MS: readonly number[] = [2_000, 10_000];

/** Terminal input goes in frames of at most this; the server drops one over 32 KiB. */
export const STDIN_CHUNK_BYTES = 16 * 1024;

export function backoffDelay(attempt: number, rand: () => number = Math.random): number {
  const base = Math.min(BACKOFF_MAX_MS, BACKOFF_MIN_MS * 2 ** attempt);
  return Math.round(base * (0.8 + 0.4 * rand()));
}

/** The socket of one cluster: /ws?cluster=<id> (no query for the primary one, docs/api.md G.1). */
export function wsURL(loc: { protocol: string; host: string }, base = "", cluster = "default"): string {
  const q = cluster && cluster !== "default" ? `?cluster=${encodeURIComponent(cluster)}` : "";
  return `${loc.protocol === "https:" ? "wss" : "ws"}://${loc.host}${base}/ws${q}`;
}

export type StreamOpen = Omit<LogsMsg, "id"> | Omit<ExecMsg, "id"> | Omit<DebugMsg, "id"> | Omit<AiMsg, "id">;

export class WsClient {
  private stateSig = createSignal<ConnState>("closed");
  private retrySig = createSignal<number | null>(null);
  private errorSig = createSignal<string | null>(null);
  readonly state: Accessor<ConnState> = this.stateSig[0];
  /** Epoch ms of the next reconnect attempt while closed. */
  readonly retryAt: Accessor<number | null> = this.retrySig[0];
  /** Last connection-level error (bad frame, id ""). */
  readonly lastError: Accessor<string | null> = this.errorSig[0];
  private setState = this.stateSig[1];
  private setRetryAt = this.retrySig[1];
  private setLastError = this.errorSig[1];

  private ws: WebSocket | null = null;
  private subs = new Map<string, Sub>();
  private streams = new Map<string, Stream>();
  private nextId = 1;
  private attempt = 0;
  private retryTimer: ReturnType<typeof setTimeout> | undefined;
  private healthyTimer: ReturnType<typeof setTimeout> | undefined;
  private stopped = true;
  /** The session cookie changed after this socket was opened (see sessionReplaced). */
  private stale = false;
  /**
   * Asked before every reconnect (B.5: reconnect only after /api/me answers
   * 200). "retry" waits another backoff step and asks again; "stop" stops.
   */
  gate: (() => Promise<GateVerdict>) | undefined;

  constructor(
    private url: string,
    private WS: typeof WebSocket = WebSocket,
  ) {}

  start() {
    if (!this.stopped) return;
    this.stopped = false;
    this.connect();
  }

  /** Close the socket and forget every stream (logout, session end). */
  stop() {
    this.stopped = true;
    clearTimeout(this.retryTimer);
    clearTimeout(this.healthyTimer);
    const ws = this.ws;
    this.ws = null;
    ws?.close(1000);
    this.subs.clear();
    this.streams.clear();
    this.setState("closed");
    this.setRetryAt(null);
  }

  /**
   * Binds the client to another socket URL (another cluster). A socket belongs to one cluster, so
   * this closes it and forgets every subscription and stream; the caller starts it again.
   */
  rebind(url: string) {
    if (url === this.url) return;
    this.stop();
    this.url = url;
  }

  /** Skip the backoff wait, e.g. when the browser comes back online. */
  retryNow() {
    if (this.state() !== "closed" || this.stopped || this.gating) return;
    clearTimeout(this.retryTimer);
    void this.reconnect();
  }

  /**
   * Replaces the socket at once, so that the new upgrade carries the current
   * session cookie (a step-up replaced it). Streams opened from now on go to
   * the new socket.
   */
  restart() {
    // A reconnect in progress will open its socket with the new cookie anyway.
    if (this.stopped || this.gating) return;
    clearTimeout(this.retryTimer);
    clearTimeout(this.healthyTimer);
    const ws = this.ws;
    this.ws = null;
    ws?.close(1000);
    for (const s of this.streams.values()) s.live = false;
    this.attempt = 0;
    this.connect();
  }

  /**
   * A step-up replaced the session cookie, in this tab or another one. The server keeps what is open
   * on this socket but starts nothing new on it. So the socket is replaced at once when no stream is
   * open on it; otherwise when the last one ends, or when something new is asked for (log streams
   * then re-open, a shell ends).
   */
  sessionReplaced() {
    if (this.stopped) return;
    this.stale = true;
    this.restartIfIdle();
  }

  private restartIfIdle() {
    if (this.stale && ![...this.streams.values()].some((s) => s.live)) this.restart();
  }

  /** Before asking for something new: a socket of a replaced session would be refused and closed. */
  private renew() {
    if (this.stale) this.restart();
  }

  private gating = false;

  private scheduleReconnect() {
    const delay = backoffDelay(this.attempt++);
    this.setRetryAt(Date.now() + delay);
    this.retryTimer = setTimeout(() => void this.reconnect(), delay);
  }

  private async reconnect() {
    let verdict: GateVerdict = "ok";
    if (this.gate) {
      this.gating = true;
      this.setRetryAt(null);
      try {
        verdict = await this.gate();
      } catch {
        verdict = "retry";
      } finally {
        this.gating = false;
      }
    }
    if (this.stopped) return;
    if (verdict === "stop") this.stop();
    else if (verdict === "retry") this.scheduleReconnect();
    else this.connect();
  }

  subscribe(gvr: string, ns: string, onFrame: (f: TableFrame) => void, sel: Selectors = {}): () => void {
    this.renew();
    const id = String(this.nextId++);
    const msg: SubMsg = { op: "sub", id, gvr, ns };
    if (sel.labelSelector) msg.labelSelector = sel.labelSelector;
    if (sel.fieldSelector) msg.fieldSelector = sel.fieldSelector;
    this.subs.set(id, { msg, onFrame: onFrame as Sub["onFrame"] });
    this.send(msg);
    return () => {
      // After an err frame the server has already released the id.
      if (this.subs.delete(id)) this.send({ op: "unsub", id });
    };
  }

  /** Cluster CPU/MEM, now and every 15 s; re-sent after a reconnect like a table subscription. */
  stats(onFrame: (f: StatsFrame | ErrFrame) => void): () => void {
    this.renew();
    const id = String(this.nextId++);
    const msg: StatsMsg = { op: "stats", id };
    this.subs.set(id, { msg, onFrame: onFrame as Sub["onFrame"] });
    this.send(msg);
    return () => {
      if (this.subs.delete(id)) this.send({ op: "unsub", id });
    };
  }

  /** Opens a logs, exec, debug or ai stream. */
  openStream(open: StreamOpen, h: StreamHandlers): StreamHandle {
    this.renew();
    const id = String(this.nextId++);
    const msg = { ...open, id } as LogsMsg | ExecMsg | DebugMsg | AiMsg;
    const st: Stream = { msg, h, live: false, sent: false };
    this.streams.set(id, st);
    if (this.isOpen()) {
      this.send(msg);
      st.live = st.sent = true;
    }
    return {
      id,
      sendData: (b) => {
        if (!this.streams.get(id)?.live || !this.isOpen()) return;
        // A large paste is split; the server reads the frames as one byte stream.
        const bytes = typeof b === "string" ? new TextEncoder().encode(b) : b;
        for (let at = 0; at < bytes.length; at += STDIN_CHUNK_BYTES) {
          this.ws!.send(encodeBinary(id, bytes.subarray(at, at + STDIN_CHUNK_BYTES)));
        }
      },
      resize: (cols, rows) => {
        const s = this.streams.get(id);
        if (!s) return;
        if (s.msg.op === "exec" || s.msg.op === "debug") {
          s.msg.cols = cols;
          s.msg.rows = rows;
        }
        if (s.live) this.send({ op: "resize", id, cols, rows });
      },
      close: () => {
        const s = this.streams.get(id);
        if (!s) return;
        this.streams.delete(id);
        if (s.live) this.send({ op: "close", id });
        this.restartIfIdle();
      },
    };
  }

  private isOpen(): boolean {
    return this.ws?.readyState === this.WS.OPEN;
  }

  private send(msg: ClientMsg) {
    if (this.isOpen()) this.ws!.send(JSON.stringify(msg));
  }

  /** Asks for a rate-limited subscription again later; false when it has used up its tries. */
  private retrySub(id: string, sub: Sub, slow = false): boolean {
    const n = (slow ? sub.slow : sub.refused) ?? 0;
    const wait = (slow ? SLOW_RETRY_MS : RATE_RETRY_MS)[n];
    if (wait === undefined) return false;
    if (slow) sub.slow = n + 1;
    else sub.refused = n + 1;
    clearTimeout(sub.retry);
    sub.retry = setTimeout(() => {
      // Not when the view unsubscribed (or the client stopped) in the meantime.
      if (this.subs.get(id) !== sub) return;
      // A replacement of the socket re-sends every subscription.
      if (this.stale) this.restart();
      else this.send(sub.msg);
    }, wait);
    return true;
  }

  private connect() {
    // The new upgrade carries the current cookie.
    this.stale = false;
    this.setState("connecting");
    this.setRetryAt(null);
    const ws = new this.WS(this.url);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.setState("open");
      this.setLastError(null);
      this.healthyTimer = setTimeout(() => (this.attempt = 0), HEALTHY_AFTER_MS);
      for (const s of this.subs.values()) {
        clearTimeout(s.retry);
        s.refused = 0;
        s.slow = 0;
        this.send(s.msg);
      }
      for (const [id, s] of [...this.streams]) {
        if (!s.sent) {
          this.send(s.msg);
          s.live = s.sent = true;
          continue;
        }
        const again = s.h.onReconnect?.() ?? null;
        if (again) {
          s.msg = { ...again, id } as LogsMsg | ExecMsg | DebugMsg;
          this.send(s.msg);
          s.live = true;
        } else {
          this.streams.delete(id);
          s.h.onFrame({ id, t: "err", code: 0, reason: "disconnected", message: "connection to the server was lost" });
        }
      }
    };
    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      this.attempt = 0;
      if (typeof ev.data !== "string") {
        const b = decodeBinary(ev.data as ArrayBuffer);
        if (b) this.streams.get(b.id)?.h.onData?.(b.payload);
        return;
      }
      const f = parseFrame(ev.data);
      if (!f) return;
      // The "term" frame of a terminal stream: its session token names it to the file transfer routes.
      if (f.t === "term") {
        this.streams.get(f.id)?.h.onTerm?.(f);
        return;
      }
      if (f.t === "err" && f.reason === "unknown_cluster") reportClusterGone();
      if (f.id === "") {
        if (f.t === "err") this.setLastError(`${f.code} ${f.message}`);
        return;
      }
      const sub = this.subs.get(f.id);
      if (sub) {
        if (f.t === "err") {
          // The rate limit passes by itself: ask again rather than leave the view in error.
          if (f.reason === "rate_limited" && this.retrySub(f.id, sub)) return;
          // Falling behind on a burst passes too; a fresh snapshot replaces the rows.
          if (f.reason === "client_too_slow" && this.retrySub(f.id, sub, true)) return;
          // Transient API server timeout/unavailability: the server keeps retrying and resumes
          // sending data on this subscription when the API server recovers.
          if (!isApiServerWsReason(f.reason)) this.subs.delete(f.id);
        } else sub.refused = 0;
        if (f.t === "cols" || f.t === "rows" || f.t === "diff" || f.t === "err" || f.t === "stale" || f.t === "stats") sub.onFrame(f);
        return;
      }
      const st = this.streams.get(f.id);
      if (!st) return; // late frame for a stream we already left
      // A turn of the assistant is one stream: its "done" frame is its last.
      if (f.t === "err" || f.t === "exit" || f.t === "end" || (f.t === "ai" && f.ev === "done")) this.streams.delete(f.id);
      if (f.t === "log" || f.t === "end" || f.t === "exit" || f.t === "err" || f.t === "ai" || f.t === "debugStatus" || f.t === "debugReady") st.h.onFrame(f);
      if (!this.streams.has(f.id)) this.restartIfIdle();
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      clearTimeout(this.healthyTimer);
      this.setState("closed");
      for (const s of this.streams.values()) s.live = false;
      // Covers a refused upgrade (401) and close 1008 "session ended": the
      // gate asks /api/me before any new socket is opened.
      this.scheduleReconnect();
    };
    // onerror is always followed by onclose; nothing extra to do.
  }
}
