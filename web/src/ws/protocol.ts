// Wire types for the /ws protocol (docs/api.md section 7 and Appendix A.2).

export interface Col {
  name: string;
  priority: number;
  type?: string;
}

export interface Row {
  uid: string;
  ns: string;
  name: string;
  cells: unknown[];
}

export interface SubMsg {
  op: "sub";
  id: string;
  gvr: string;
  ns: string;
}

export interface UnsubMsg {
  op: "unsub";
  id: string;
}

export type ClientMsg = SubMsg | UnsubMsg;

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
}

export interface DiffFrame {
  id: string;
  t: "diff";
  add?: Row[];
  upd?: Row[];
  del?: string[];
}

export interface ErrFrame {
  id: string;
  t: "err";
  code: number;
  message: string;
}

export type TableFrame = ColsFrame | RowsFrame | DiffFrame | ErrFrame;

/** Parses a text frame. Returns null for anything that is not a known table frame. */
export function parseFrame(text: string): TableFrame | null {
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
    case "err":
      return {
        id: f.id,
        t: "err",
        code: typeof f.code === "number" ? f.code : 0,
        message: typeof f.message === "string" ? f.message : "",
      };
    default:
      return null; // log/exit and unknown frames are not table frames
  }
}

/** Display text for a Table API cell value. */
export function cellText(v: unknown): string {
  if (v === null || v === undefined) return "<none>";
  if (typeof v === "string") return v;
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  return JSON.stringify(v);
}
