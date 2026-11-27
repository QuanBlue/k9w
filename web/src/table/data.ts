// Framework-free table state driven by protocol frames. The Solid layer
// (model.ts) uses the returned Change to touch only what changed.

import { cellText, type Col, type Row, type TableFrame } from "../ws/protocol";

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
}

export interface TableError {
  code: number;
  message: string;
}

const MAX_COL_CH = 48;

function key(r: Row): string {
  return r.ns + "\u0000" + r.name;
}

export class TableData {
  cols: Col[] = [];
  /** UIDs sorted by namespace then name. */
  order: string[] = [];
  rows = new Map<string, Row>();
  /** Lower-cased searchable text per row, for the filter. */
  text = new Map<string, string>();
  /** Width in characters per column (grow-only until the next snapshot). */
  widths: number[] = [];
  /** True until the last page of the initial list has arrived. */
  loading = true;
  error: TableError | null = null;

  apply(f: TableFrame): Change {
    const ch: Change = { reset: false, order: false, updated: [], removed: [], widths: false };
    switch (f.t) {
      case "cols":
        this.cols = f.cols;
        this.order = [];
        this.rows.clear();
        this.text.clear();
        this.widths = f.cols.map((c) => Math.min(c.name.length, MAX_COL_CH));
        this.loading = true;
        this.error = null;
        ch.reset = ch.order = ch.widths = true;
        break;
      case "rows": {
        // Pages arrive in list order; append then sort once per page.
        let appended = false;
        for (const r of f.rows) {
          if (this.put(r, ch, false)) appended = true;
        }
        if (appended) this.sortAll();
        if (!f.more) {
          this.loading = false;
          ch.order = true; // also covers an empty last page
        }
        break;
      }
      case "diff":
        for (const r of f.add ?? []) this.put(r, ch, true);
        for (const r of f.upd ?? []) this.put(r, ch, true);
        for (const uid of f.del ?? []) this.remove(uid, ch);
        break;
      case "err":
        this.error = { code: f.code, message: f.message };
        this.loading = false;
        ch.order = true;
        break;
    }
    return ch;
  }

  /** Insert or replace a row. Returns true when it was appended unsorted. */
  private put(r: Row, ch: Change, sorted: boolean): boolean {
    const prev = this.rows.get(r.uid);
    this.rows.set(r.uid, r);
    this.text.set(r.uid, (r.ns + " " + r.cells.map(cellText).join(" ")).toLowerCase());
    ch.updated.push(r.uid);
    this.grow(r, ch);
    if (prev && key(prev) === key(r)) return false;
    if (prev) this.order.splice(this.order.indexOf(r.uid), 1);
    ch.order = true;
    if (sorted) {
      this.order.splice(this.insertAt(r), 0, r.uid);
      return false;
    }
    this.order.push(r.uid);
    return true;
  }

  private remove(uid: string, ch: Change) {
    if (!this.rows.has(uid)) return;
    this.rows.delete(uid);
    this.text.delete(uid);
    const i = this.order.indexOf(uid);
    if (i >= 0) this.order.splice(i, 1);
    ch.removed.push(uid);
    ch.order = true;
  }

  private grow(r: Row, ch: Change) {
    for (let i = 0; i < this.widths.length; i++) {
      const n = Math.min(cellText(r.cells[i]).length, MAX_COL_CH);
      if (n > this.widths[i]!) {
        this.widths[i] = n;
        ch.widths = true;
      }
    }
  }

  private sortAll() {
    this.order.sort((a, b) => {
      const ka = key(this.rows.get(a)!);
      const kb = key(this.rows.get(b)!);
      return ka < kb ? -1 : ka > kb ? 1 : 0;
    });
  }

  private insertAt(r: Row): number {
    const k = key(r);
    let lo = 0;
    let hi = this.order.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (key(this.rows.get(this.order[mid]!)!) < k) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }
}
