// One multiplexed WebSocket per tab with reconnect and re-subscribe.

import { createSignal, type Accessor } from "solid-js";
import { parseFrame, type ClientMsg, type SubMsg, type TableFrame } from "./protocol";

export type ConnState = "connecting" | "open" | "closed";

interface Sub {
  msg: SubMsg;
  onFrame: (f: TableFrame) => void;
}

const BACKOFF_MIN_MS = 500;
const BACKOFF_MAX_MS = 30_000;
/** A connection counts as healthy once it has delivered a frame or lived this long. */
const HEALTHY_AFTER_MS = 5_000;

export function backoffDelay(attempt: number, rand: () => number = Math.random): number {
  const base = Math.min(BACKOFF_MAX_MS, BACKOFF_MIN_MS * 2 ** attempt);
  return Math.round(base * (0.8 + 0.4 * rand()));
}

export function wsURL(loc: { protocol: string; host: string }): string {
  return `${loc.protocol === "https:" ? "wss" : "ws"}://${loc.host}/ws`;
}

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
  private nextId = 1;
  private attempt = 0;
  private retryTimer: ReturnType<typeof setTimeout> | undefined;
  private healthyTimer: ReturnType<typeof setTimeout> | undefined;
  private stopped = false;

  constructor(
    private url: string,
    private WS: typeof WebSocket = WebSocket,
  ) {}

  start() {
    this.stopped = false;
    this.connect();
  }

  stop() {
    this.stopped = true;
    clearTimeout(this.retryTimer);
    clearTimeout(this.healthyTimer);
    this.ws?.close(1000);
    this.ws = null;
    this.setState("closed");
  }

  /** Skip the backoff wait, e.g. when the browser comes back online. */
  retryNow() {
    if (this.state() !== "closed" || this.stopped) return;
    clearTimeout(this.retryTimer);
    this.connect();
  }

  subscribe(gvr: string, ns: string, onFrame: (f: TableFrame) => void): () => void {
    const id = String(this.nextId++);
    const msg: SubMsg = { op: "sub", id, gvr, ns };
    this.subs.set(id, { msg, onFrame });
    this.send(msg);
    return () => {
      // After an err frame the server has already released the id.
      if (this.subs.delete(id)) this.send({ op: "unsub", id });
    };
  }

  private send(msg: ClientMsg) {
    if (this.ws?.readyState === this.WS.OPEN) this.ws.send(JSON.stringify(msg));
  }

  private connect() {
    this.setState("connecting");
    this.setRetryAt(null);
    const ws = new this.WS(this.url);
    this.ws = ws;
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.setState("open");
      this.setLastError(null);
      this.healthyTimer = setTimeout(() => (this.attempt = 0), HEALTHY_AFTER_MS);
      for (const s of this.subs.values()) this.send(s.msg);
    };
    ws.onmessage = (ev) => {
      if (this.ws !== ws || typeof ev.data !== "string") return;
      this.attempt = 0;
      const f = parseFrame(ev.data);
      if (!f) return;
      if (f.id === "") {
        if (f.t === "err") this.setLastError(`${f.code} ${f.message}`);
        return;
      }
      const sub = this.subs.get(f.id);
      if (!sub) return; // late frame for a stream we already left
      if (f.t === "err") this.subs.delete(f.id);
      sub.onFrame(f);
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      clearTimeout(this.healthyTimer);
      this.setState("closed");
      if (this.stopped) return;
      const delay = backoffDelay(this.attempt++);
      this.setRetryAt(Date.now() + delay);
      this.retryTimer = setTimeout(() => this.connect(), delay);
    };
    // onerror is always followed by onclose; nothing extra to do.
  }
}
