// Framework-free table state driven by protocol frames. The Solid layer
// (model.ts) uses the returned Change to touch only what changed.

import { cellText, type Col, type Row, type TableFrame } from "../ws/protocol";
import { formatCell } from "./format";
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
}

const MAX_COL_CH = 48;
const NS_COL: Col = { name: "NAMESPACE", priority: 0 };

function key(r: Row): string {
  return r.ns + "\u0000" + r.name;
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

  /** Returns false when the column does not exist. */
  setSort(s: SortSpec): boolean {
    const idx = s.col === "" ? -1 : this.colIndex(s.col);
    if (s.col !== "" && idx < 0 && this.cols.length > 0) return false;
    this.sort = s;
    this.sortIdx = idx;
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
        this.sortIdx = this.sort.col === "" ? -1 : this.colIndex(this.sort.col);
        this.widths = this.cols.map((c) => Math.min(c.name.length, MAX_COL_CH));
        this.loading = true;
        this.error = null;
        ch.reset = ch.order = ch.widths = true;
        break;
      case "rows": {
        // Pages arrive in list order; append then sort once per page.
        let appended = false;
        for (const r of f.rows) {
          if (this.put(this.shape(r), ch, false)) appended = true;
        }
        if (appended) this.sortAll();
        if (!f.more) {
          this.loading = false;
          ch.order = true; // also covers an empty last page
        }
        break;
      }
      case "diff":
        for (const r of f.add ?? []) {
          this.put(this.shape(r), ch, true);
          ch.flash.push([r.uid, "add"]);
        }
        for (const r of f.upd ?? []) {
          this.put(this.shape(r), ch, true);
          ch.flash.push([r.uid, "mod"]);
        }
        for (const uid of f.del ?? []) this.remove(uid, ch);
        break;
      case "err":
        this.error = { code: f.code, message: f.message, ...(f.reason ? { reason: f.reason } : {}) };
        this.loading = false;
        ch.order = true;
        break;
    }
    return ch;
  }

  private shape(r: Row): Row {
    return this.withNs ? { ...r, cells: [r.ns, ...r.cells] } : r;
  }

  private sortKey(r: Row): string | number {
    if (this.sortIdx < 0) return 0;
    return sortValue(this.sort.col, r.sortText?.[this.sortIdx] ?? cellText(r.cells[this.sortIdx]));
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
      let c = compareValues(this.sk.get(a)!, this.sk.get(b)!);
      if (this.sort.desc) c = -c;
      if (c !== 0) return c;
    }
    const c = naturalCompare(key(ra), key(rb));
    return this.sortIdx < 0 && this.sort.desc ? -c : c;
  }

  /** Insert or replace a row. Returns true when it was appended unsorted. */
  private put(r: Row, ch: Change, sorted: boolean): boolean {
    const prev = this.rows.get(r.uid);
    const prevSk = this.sk.get(r.uid);
    const sk = this.sortKey(r);
    this.rows.set(r.uid, r);
    this.sk.set(r.uid, sk);
    this.text.set(r.uid, (r.ns + " " + r.cells.map((v, i) => formatCell(this.cols[i], v)).join(" ")).toLowerCase());
    this.at.set(r.uid, Date.now());
    ch.updated.push(r.uid);
    this.grow(r, ch);
    if (prev && key(prev) === key(r) && prevSk === sk) return false;
    if (prev) this.order.splice(this.order.indexOf(r.uid), 1);
    ch.order = true;
    if (sorted) {
      this.order.splice(this.insertAt(r.uid), 0, r.uid);
      return false;
    }
    this.order.push(r.uid);
    return true;
  }

  private remove(uid: string, ch: Change) {
    if (!this.rows.has(uid)) return;
    this.rows.delete(uid);
    this.text.delete(uid);
    this.at.delete(uid);
    this.sk.delete(uid);
    const i = this.order.indexOf(uid);
    if (i >= 0) this.order.splice(i, 1);
    ch.removed.push(uid);
    ch.order = true;
  }

  private grow(r: Row, ch: Change) {
    for (let i = 0; i < this.widths.length; i++) {
      const n = Math.min(formatCell(this.cols[i], r.cells[i]).length, MAX_COL_CH);
      if (n > this.widths[i]!) {
        this.widths[i] = n;
        ch.widths = true;
      }
    }
  }

  private sortAll() {
    this.order.sort(this.compare);
  }

  private insertAt(uid: string): number {
    let lo = 0;
    let hi = this.order.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (this.compare(this.order[mid]!, uid) < 0) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }
}
