// Framework-free table state driven by protocol frames. The Solid layer
// (model.ts) uses the returned Change to touch only what changed.

import { cellText, type Col, type Row, type TableFrame } from "../ws/protocol";
import { FIELD_SEP } from "../regex";
import { AGE_COLS, liveAge } from "./age";
import { formatCell } from "./format";
import { isEventTable } from "./columns";
import { compareValues, DEFAULT_SORT, naturalCompare, sortValue, type SortSpec } from "./sort";

export interface Change {
  /** A cols frame arrived: everything was dropped. */
  reset: boolean;
  /** Row membership or sort order changed. */
  order: boolean;
  /** Rows whose content was added or replaced. */
  updated: string[];
  /** Rows that were removed. */
  removed: string[];
  /** Column widths grew. */
  widths: boolean;
  /** Rows added ("add") or modified ("mod") by a diff, for the brief highlight. */
  flash: [string, "add" | "mod"][];
}

export interface TableError {
  code: number;
  message: string;
  reason?: string;
  group?: string;
  namespace?: string;
  role?: string;
}

const MAX_COL_CH = 48;
/** Image references (registry/path/name:tag, or @sha256:...) end with what tells them apart; give them more room. */
const MAX_IMAGE_COL_CH = 96;
const IMAGE_COL = /^IMAGES?$/;

/** The widest a column grows to (characters); longer cells end in an ellipsis and show in full on hover. */
export function maxColCh(c: Col | undefined): number {
  return c && IMAGE_COL.test(c.name.toUpperCase()) ? MAX_IMAGE_COL_CH : MAX_COL_CH;
}
const NS_COL: Col = { name: "NAMESPACE", priority: 0 };

function key(r: Row): string {
  return r.ns + "\u0000" + r.name;
}

function nonNegMs(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0;
}

export class TableData {
  cols: Col[] = [];
  /** UIDs in display order. */
  order: string[] = [];
  rows = new Map<string, Row>();
  /** Lower-cased searchable text per row, for the filter. */
  text = new Map<string, string>();
  /** Epoch ms each row (version) arrived, for live ages. */
  at = new Map<string, number>();
  /** Width in characters per column (grow-only until the next snapshot). */
  widths: number[] = [];
  /** True until the last page of the initial list has arrived. */
  loading = true;
  error: TableError | null = null;
  sort: SortSpec = DEFAULT_SORT;
  private sortIdx = -1;
  private sk = new Map<string, string | number>();

  /** @param withNs prepend a NAMESPACE column built from row.ns (all-namespaces view). */
  constructor(readonly withNs = false) {}

  /** Index of a column by upper-cased name, -1 if absent. */
  colIndex(name: string): number {
    return this.cols.findIndex((c) => c.name.toUpperCase() === name);
  }

  /** The row's cells for a regular expression filter: lower case, each cell a field of its own. */
  fields(uid: string): string {
    const r = this.rows.get(uid);
    if (!r) return "";
    return [r.ns, ...r.cells.map((v, i) => formatCell(this.cols[i], v))].join(FIELD_SEP).toLowerCase();
  }

  /** Whether any row has a figure in a usage column (false without metrics-server). */
  hasUsage(col: string): boolean {
    const i = this.colIndex(col);
    if (i < 0) return false;
    for (const r of this.rows.values()) if (!Number.isNaN(sortValue(col, cellText(r.cells[i])) as number)) return true;
    return false;
  }

  /** Returns false when the column does not exist. */
  setSort(s: SortSpec): boolean {
    const idx = s.col === "" ? -1 : this.colIndex(s.col);
    if (s.col !== "" && idx < 0 && this.cols.length > 0) return false;
    this.sort = s;
    this.sortIdx = s.col === "" ? this.defaultIdx() : idx;
    this.sk.clear();
    for (const [uid, r] of this.rows) this.sk.set(uid, this.sortKey(r));
    this.sortAll();
    return true;
  }

  apply(f: TableFrame): Change {
    const ch: Change = { reset: false, order: false, updated: [], removed: [], widths: false, flash: [] };
    switch (f.t) {
      case "cols":
        this.cols = this.withNs ? [NS_COL, ...f.cols] : f.cols;
        this.order = [];
        this.rows.clear();
        this.text.clear();
        this.at.clear();
        this.sk.clear();
        this.sortIdx = this.sort.col === "" ? this.defaultIdx() : this.colIndex(this.sort.col);
        this.widths = this.cols.map((c) => Math.min(c.name.length, maxColCh(c)));
        this.loading = true;
        this.error = null;
        ch.reset = ch.order = ch.widths = true;
        break;
      case "rows": {
        this.error = null;
        // Pages arrive in list order; append then sort once per page.
        const now = Date.now();
        const frameAge = nonNegMs(f.ageMs);
        const moved = new Set<string>();
        for (const r of f.rows) {
          if (this.put(this.shape(r), ch, now, frameAge)) moved.add(r.uid);
        }
        if (moved.size > 0) {
          this.order = this.without(moved);
          for (const uid of moved) this.order.push(uid);
          this.sortAll();
          ch.order = true;
        }
        if (!f.more) {
          this.loading = false;
          ch.order = true; // also covers an empty last page
        }
        break;
      }
      case "diff": {
        this.error = null;
        const now = Date.now();
        const frameAge = nonNegMs(f.ageMs);
        const moved = new Set<string>();
        const gone = new Set<string>();
        for (const r of f.add ?? []) {
          if (this.put(this.shape(r), ch, now, frameAge)) moved.add(r.uid);
          ch.flash.push([r.uid, "add"]);
        }
        for (const r of f.upd ?? []) {
          if (this.put(this.shape(r), ch, now, frameAge)) moved.add(r.uid);
          ch.flash.push([r.uid, "mod"]);
        }
        for (const uid of f.del ?? []) {
          if (!this.remove(uid, ch)) continue;
          moved.delete(uid);
          gone.add(uid);
        }
        if (moved.size > 0 || gone.size > 0) {
          this.place(moved, gone);
          ch.order = true;
        }
        break;
      }
      case "err":
        this.error = {
          code: f.code,
          message: f.message,
          ...(f.reason ? { reason: f.reason } : {}),
          ...(f.group ? { group: f.group } : {}),
          ...(f.namespace ? { namespace: f.namespace } : {}),
          ...(f.role ? { role: f.role } : {}),
        };
        this.loading = false;
        ch.order = true;
        break;
    }
    return ch;
  }

  private shape(r: Row): Row {
    return this.withNs ? { ...r, cells: [r.ns, ...r.cells] } : r;
  }

  /** The column the default order sorts by: events are newest first (LAST SEEN), others by name (-1). */
  private defaultIdx(): number {
    return isEventTable(this.cols) ? this.colIndex("LAST SEEN") : -1;
  }

  private sortKey(r: Row): string | number {
    if (this.sortIdx < 0) return 0;
    const col = this.cols[this.sortIdx]?.name.toUpperCase() ?? this.sort.col;
    const text = r.sortText?.[this.sortIdx] ?? cellText(r.cells[this.sortIdx]);
    // AGE and LAST SEEN are ages when the row's cells were produced: compare points in time, not those strings.
    if (AGE_COLS.has(col)) return (sortValue(col, text.split(" ")[0]!) as number) - (this.at.get(r.uid) ?? 0) / 1000;
    return sortValue(col, text);
  }

  private compare = (a: string, b: string): number => {
    const ra = this.rows.get(a)!;
    const rb = this.rows.get(b)!;
    // A tree: members sort among themselves under their parent, parents among themselves.
    const pa = ra.parent !== undefined ? this.rows.get(ra.parent) : undefined;
    const pb = rb.parent !== undefined ? this.rows.get(rb.parent) : undefined;
    if (pa || pb) {
      const ta = pa ?? ra;
      const tb = pb ?? rb;
      if (ta !== tb) return this.compareFlat(ta.uid, tb.uid, ta, tb);
      if (!pa) return -1; // the parent first
      if (!pb) return 1;
    }
    return this.compareFlat(a, b, ra, rb);
  };

  private compareFlat(a: string, b: string, ra: Row, rb: Row): number {
    if (this.sortIdx >= 0) {
      const va = this.sk.get(a)!;
      const vb = this.sk.get(b)!;
      // No figure ("n/a"): last, whichever the direction.
      const na = Number.isNaN(va);
      if (na !== Number.isNaN(vb)) return na ? 1 : -1;
      let c = na ? 0 : compareValues(va, vb);
      if (this.sort.desc) c = -c;
      if (c !== 0) return c;
    }
    const c = naturalCompare(key(ra), key(rb));
    return this.sortIdx < 0 && this.sort.desc ? -c : c;
  }

  /**
   * Insert or replace a row. Returns true when its place in the order has to be
   * found: it is new, or its sort position may have changed.
   */
  private put(r: Row, ch: Change, now: number, frameAge: number): boolean {
    const prev = this.rows.get(r.uid);
    const prevSk = this.sk.get(r.uid);
    const rowAt = now - frameAge - nonNegMs(r.ageMs);
    this.at.set(r.uid, rowAt);
    const sk = this.sortKey(r);
    this.rows.set(r.uid, r);
    this.sk.set(r.uid, sk);
    this.text.set(r.uid, (r.ns + " " + r.cells.map((v, i) => formatCell(this.cols[i], v)).join(" ")).toLowerCase());
    ch.updated.push(r.uid);
    this.grow(r, ch, rowAt, now);
    return !prev || key(prev) !== key(r) || !Object.is(prevSk, sk);
  }

  /** Drop a row, leaving the order to the caller. Returns false if unknown. */
  private remove(uid: string, ch: Change): boolean {
    if (!this.rows.delete(uid)) return false;
    this.text.delete(uid);
    this.at.delete(uid);
    this.sk.delete(uid);
    ch.removed.push(uid);
    return true;
  }

  private without(a: Set<string>, b?: Set<string>): string[] {
    return this.order.filter((u) => !a.has(u) && !b?.has(u));
  }

  /**
   * Take the gone and the moved UIDs out of the order and put the moved ones
   * back in their places, in one pass over the order however many there are: a
   * metrics poll changes the sort key of most rows of a big table at once.
   */
  private place(moved: Set<string>, gone: Set<string>) {
    const rest = this.without(moved, gone);
    const next: string[] = [];
    let from = 0;
    for (const uid of [...moved].sort(this.compare)) {
      const to = this.insertAt(rest, uid, from);
      while (from < to) next.push(rest[from++]!);
      next.push(uid);
    }
    while (from < rest.length) next.push(rest[from++]!);
    this.order = next;
  }

  private grow(r: Row, ch: Change, rowAt: number, now: number) {
    for (let i = 0; i < this.widths.length; i++) {
      const col = this.cols[i];
      let text = formatCell(col, r.cells[i]);
      if (col && AGE_COLS.has(col.name.toUpperCase())) text = liveAge(text, rowAt, now);
      const n = Math.min(text.length, maxColCh(col));
      if (n > this.widths[i]!) {
        this.widths[i] = n;
        ch.widths = true;
      }
    }
  }

  private sortAll() {
    this.order.sort(this.compare);
  }

  /** Where uid goes in the sorted list, at or after from. */
  private insertAt(list: string[], uid: string, from: number): number {
    let lo = from;
    let hi = list.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (this.compare(list[mid]!, uid) < 0) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }
}
