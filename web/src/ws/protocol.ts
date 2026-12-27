// Wire types for the /ws protocol (docs/api.md section 7, Appendix A.2 and B.4).

import type { AiEvent, ClientTurn } from "../ai/wire";
import type { DebugProfile } from "../api";

export type { DebugProfile };
export type DebugMode = "ephemeral" | "copy" | "node";
export type DebugCleanup = "deleted" | "kept" | "failed" | "ephemeral";

export interface DebugCopyOpts {
  shareProcesses: boolean;
  stripLabels: boolean;
  stripProbes: boolean;
  setImage?: Record<string, string>;
  replaceCommand?: { container: string; command: string[] };
  attachTo?: "debug" | string;
}

export interface DebugMsg {
  op: "debug";
  id: string;
  mode: DebugMode;
  ns?: string;
  pod?: string;
  node?: string;
  image: string;
  profile: DebugProfile;
  target?: string;
  command?: string[];
  cols: number;
  rows: number;
  copy?: DebugCopyOpts;
}

export interface Col {
  name: string;
  priority: number;
  type?: string;
  /** Keeps its natural width: no share of the frame's leftover width. */
  fixed?: boolean;
}

export interface Row {
  uid: string;
  ns: string;
  name: string;
  cells: unknown[];
  /** A tree row (the users view): the uid of the row it hangs under. A sort keeps it right below that row. */
  parent?: string;
  /** What a sort compares instead of the cell text, by column index (a tree row's cell may carry a fold mark). */
  sortText?: Record<number, string>;
  /** The uid of the controlling owner (Job rows only). */
  ctl?: string;
  /** Milliseconds elapsed on the server since this row's cells came from the API server (omitted when < 1 s). */
  ageMs?: number;
}

export interface SubMsg {
  op: "sub";
  id: string;
  gvr: string;
  ns: string;
  labelSelector?: string;
  fieldSelector?: string;
}

export interface UnsubMsg {
  op: "unsub";
  id: string;
}

export interface LogsMsg {
  op: "logs";
  id: string;
  ns: string;
  pod: string;
  container: string;
  follow: boolean;
  tailLines?: number;
  previous: boolean;
  timestamps?: boolean;
  sinceSeconds?: number;
}

export interface ExecMsg {
  op: "exec";
  id: string;
  ns: string;
  pod: string;
  container: string;
  command: string[];
  cols: number;
  rows: number;
}

export interface ResizeMsg {
  op: "resize";
  id: string;
  cols: number;
  rows: number;
}

export interface CloseMsg {
  op: "close";
  id: string;
}

/** Cluster CPU/MEM for the header (Appendix C.1). */
export interface StatsMsg {
  op: "stats";
  id: string;
}

/** One turn of the assistant (docs/plans/ai-assistant.md 2.5); the stream ends with an "ai" frame whose ev is "done". */
export interface AiMsg {
  op: "ai";
  id: string;
  ai: ClientTurn;
}

export type ClientMsg = SubMsg | UnsubMsg | LogsMsg | ExecMsg | DebugMsg | ResizeMsg | CloseMsg | StatsMsg | AiMsg;

export interface ColsFrame {
  id: string;
  t: "cols";
  cols: Col[];
}

export interface RowsFrame {
  id: string;
  t: "rows";
  rows: Row[];
  more?: boolean;
  /** Extra milliseconds this frame waited in a server replay backlog before sending (omitted when < 1 s). */
  ageMs?: number;
}

export interface DiffFrame {
  id: string;
  t: "diff";
  add?: Row[];
  upd?: Row[];
  del?: string[];
  /** Extra milliseconds this frame waited in a server replay backlog before sending (omitted when < 1 s). */
  ageMs?: number;
}

export interface ErrFrame {
  id: string;
  t: "err";
  code: number;
  message: string;
  reason?: string;
  group?: string;
  namespace?: string;
  role?: string;
  cleanup?: DebugCleanup;
}

/** The table is not being updated (the API server does not answer); fresh data ends it. */
export interface StaleFrame {
  id: string;
  t: "stale";
  code: number;
  message: string;
  reason?: string;
}

export interface LogFrame {
  id: string;
  t: "log";
  lines: string[];
}

export interface EndFrame {
  id: string;
  t: "end";
}

export interface ExitFrame {
  id: string;
  t: "exit";
  code: number;
  cleanup?: DebugCleanup;
}

/** Progress text emitted before a debug container attaches (ADR 0027). */
export interface DebugStatusFrame {
  id: string;
  t: "debugStatus";
  text: string;
}

/** Debug container is running and attached; terminal binary frames follow as for exec. */
export interface DebugReadyFrame {
  id: string;
  t: "debugReady";
  pod: string;
  container: string;
  ns: string;
}

/**
 * A shell (exec) or debug session is ready. `session` is an opaque token (128 bits, base64url) that names this live
 * session to the file transfer routes (POST /api/terminal/{session}/upload, GET /api/terminal/{session}/download); it
 * dies when the stream ends. `container` is empty when the shell runs in the pod's default container.
 */
export interface TermFrame {
  id: string;
  t: "term";
  session: string;
  cluster: string;
  ns: string;
  pod: string;
  container: string;
}

/** Percent of allocatable; null with a reason when metrics are unavailable or forbidden. */
export interface StatsFrame {
  id: string;
  t: "stats";
  cpu: number | null;
  mem: number | null;
  reason?: string;
  /** With the first figures only: the last hour, one sample per 15 s, the current one last. */
  history?: { cpu: number | null; mem: number | null }[];
}

/** A piece of an assistant turn (ev text, tool, question, proposal) or its end (ev done). */
export type AiFrame = { id: string; t: "ai" } & AiEvent;

export type TableFrame = ColsFrame | RowsFrame | DiffFrame | ErrFrame | StaleFrame;
export type StreamFrame = LogFrame | EndFrame | ExitFrame | ErrFrame | AiFrame | DebugStatusFrame | DebugReadyFrame | TermFrame;
export type ServerFrame = TableFrame | LogFrame | EndFrame | ExitFrame | StatsFrame | AiFrame | DebugStatusFrame | DebugReadyFrame | TermFrame;

const DEBUG_CLEANUPS: ReadonlySet<string> = new Set<DebugCleanup>(["deleted", "kept", "failed", "ephemeral"]);

export function parseDebugCleanup(v: unknown): DebugCleanup | undefined {
  return typeof v === "string" && DEBUG_CLEANUPS.has(v) ? (v as DebugCleanup) : undefined;
}

/** Parses a debugStatus frame object, or returns null when malformed. */
export function parseDebugStatus(f: Record<string, unknown>, id: string): DebugStatusFrame | null {
  return typeof f.text === "string" ? { id, t: "debugStatus", text: f.text } : null;
}

/** Parses a debugReady frame object, or returns null when malformed. */
export function parseDebugReady(f: Record<string, unknown>, id: string): DebugReadyFrame | null {
  return typeof f.pod === "string" && typeof f.container === "string" && typeof f.ns === "string"
    ? { id, t: "debugReady", pod: f.pod, container: f.container, ns: f.ns }
    : null;
}

/** Parses a term frame object, or returns null when malformed (no session token). */
export function parseTerm(f: Record<string, unknown>, id: string): TermFrame | null {
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  return typeof f.session === "string" && f.session !== ""
    ? { id, t: "term", session: f.session, cluster: str(f.cluster), ns: str(f.ns), pod: str(f.pod), container: str(f.container) }
    : null;
}

/** Parses a text frame. Returns null for anything unknown or malformed. */
export function parseFrame(text: string): ServerFrame | null {
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return null;
  }
  if (typeof v !== "object" || v === null) return null;
  const f = v as Record<string, unknown>;
  if (typeof f.id !== "string") return null;
  switch (f.t) {
    case "cols":
      return Array.isArray(f.cols) ? (f as unknown as ColsFrame) : null;
    case "rows":
      return Array.isArray(f.rows) ? (f as unknown as RowsFrame) : null;
    case "diff":
      return f as unknown as DiffFrame;
    case "err": {
      let code = typeof f.code === "number" ? f.code : 0;
      let reason = typeof f.reason === "string" && f.reason !== "" ? f.reason : undefined;
      if (typeof f.code === "string" && f.code !== "") {
        if (f.code === "apiserver_timeout") {
          code = 504;
          reason ??= "apiserver_timeout";
        } else if (f.code === "apiserver_unavailable") {
          code = 503;
          reason ??= "apiserver_unavailable";
        } else {
          const n = Number(f.code);
          if (Number.isFinite(n) && n > 0) code = n;
          else reason ??= f.code;
        }
      }
      const e: ErrFrame = {
        id: f.id,
        t: "err",
        code,
        message: typeof f.message === "string" ? f.message : "",
      };
      if (reason) e.reason = reason;
      if (typeof f.group === "string" && f.group !== "") e.group = f.group;
      if (typeof f.namespace === "string" && f.namespace !== "") e.namespace = f.namespace;
      if (typeof f.role === "string" && f.role !== "") e.role = f.role;
      const cl = parseDebugCleanup(f.cleanup);
      if (cl) e.cleanup = cl;
      return e;
    }
    case "stale": {
      let code = typeof f.code === "number" ? f.code : 0;
      let reason = typeof f.reason === "string" && f.reason !== "" ? f.reason : undefined;
      if (typeof f.code === "string" && f.code !== "") {
        if (f.code === "apiserver_timeout") {
          code = 504;
          reason ??= "apiserver_timeout";
        } else if (f.code === "apiserver_unavailable") {
          code = 503;
          reason ??= "apiserver_unavailable";
        } else {
          reason ??= f.code;
        }
      }
      const st: StaleFrame = {
        id: f.id,
        t: "stale",
        code,
        message: typeof f.message === "string" ? f.message : "",
      };
      if (reason) st.reason = reason;
      return st;
    }
    case "log":
      return Array.isArray(f.lines) ? { id: f.id, t: "log", lines: f.lines.map((l) => (typeof l === "string" ? l : String(l))) } : null;
    case "end":
      return { id: f.id, t: "end" };
    case "stats": {
      const pct = (x: unknown) => (typeof x === "number" && Number.isFinite(x) ? Math.round(x) : null);
      const st: StatsFrame = { id: f.id, t: "stats", cpu: pct(f.cpu), mem: pct(f.mem) };
      if (typeof f.reason === "string" && f.reason !== "") st.reason = f.reason;
      if (Array.isArray(f.history)) st.history = f.history.map((x) => (Array.isArray(x) ? { cpu: pct(x[0]), mem: pct(x[1]) } : { cpu: null, mem: null }));
      return st;
    }
    case "exit": {
      const ex: ExitFrame = { id: f.id, t: "exit", code: typeof f.code === "number" ? f.code : -1 };
      const cl = parseDebugCleanup(f.cleanup);
      if (cl) ex.cleanup = cl;
      return ex;
    }
    case "debugStatus":
      return parseDebugStatus(f, f.id);
    case "debugReady":
      return parseDebugReady(f, f.id);
    case "term":
      return parseTerm(f, f.id);
    case "ai":
      return typeof f.ev === "string" ? (f as unknown as AiFrame) : null;
    default:
      return null;
  }
}

// ---- Binary frames (B.4): [N][N bytes of ASCII id][payload] ----

const enc = new TextEncoder();

export function encodeBinary(id: string, payload: Uint8Array | string): Uint8Array<ArrayBuffer> {
  const idBytes = enc.encode(id);
  if (idBytes.length < 1 || idBytes.length > 255 || idBytes.length !== id.length) {
    throw new Error(`invalid stream id for a binary frame: ${JSON.stringify(id)}`);
  }
  const body = typeof payload === "string" ? enc.encode(payload) : payload;
  const out = new Uint8Array(1 + idBytes.length + body.length);
  out[0] = idBytes.length;
  out.set(idBytes, 1);
  out.set(body, 1 + idBytes.length);
  return out;
}

/** Returns null for a frame too short for its declared id length. */
export function decodeBinary(buf: ArrayBuffer | Uint8Array): { id: string; payload: Uint8Array } | null {
  const b = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  if (b.length < 1) return null;
  const n = b[0]!;
  if (n === 0 || b.length < 1 + n) return null;
  let id = "";
  for (let i = 1; i <= n; i++) {
    const c = b[i]!;
    if (c > 0x7e || c < 0x20) return null; // ids are printable ASCII
    id += String.fromCharCode(c);
  }
  return { id, payload: b.subarray(1 + n) };
}

/** Display text for a Table API cell value. */
export function cellText(v: unknown): string {
  if (v === null || v === undefined) return "<none>";
  if (typeof v === "string") return v;
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  return JSON.stringify(v);
}
