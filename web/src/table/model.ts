// Reactive wrapper around TableData. Each row has its own signal, so a diff
// only re-renders the rows it names; membership changes only touch the window.

import { batch, createMemo, createSelector, createSignal, type Accessor, type Signal } from "solid-js";
import { filterKeys, parseTableFilter, type ParsedFilter } from "../filter";
import type { Col, Row, TableFrame } from "../ws/protocol";
import { TableData, type TableError } from "./data";
import { defaultCols } from "./columns";
import { DEFAULT_SORT, toggleSort, type SortSpec } from "./sort";
import { stateCols, type StateCols } from "./status";

export const ROW_H = 18;
/** How long a row added or modified by a diff keeps its highlight. */
export const HIGHLIGHT_MS = 1500;

export type Highlight = "add" | "mod" | null;

export interface TableModel {
  cols: Accessor<Col[]>;
  stateCols: Accessor<StateCols>;
  widths: Accessor<number[]>;
  /** Row keys after filtering, in display order. */
  keys: Accessor<readonly string[]>;
  total: Accessor<number>;
  row(key: string): Accessor<Row | undefined>;
  /** When the current version of a row arrived (epoch ms). */
  receivedAt(key: string): number;
  highlight(key: string): Highlight;
  loading: Accessor<boolean>;
  error: Accessor<TableError | null>;
  filter: Accessor<string>;
  setFilter(f: string): void;
  /** The text of an active "-f" filter (lower case), whose characters the NAME cells highlight; else "". */
  fuzzy: Accessor<string>;
  /** The plain-text or expression filter (not inverted) whose matches the cells highlight; else null. */
  textFilter: Accessor<ParsedFilter | null>;
  wide: Accessor<boolean>;
  setWide(w: boolean): void;
  sort: Accessor<SortSpec>;
  /** Sort by a column (upper-case name); again reverses. Returns false if the column is absent. */
  toggleSort(col: string, descFirst?: boolean): boolean;
  /** Whether any row has a figure in a CPU or MEM column. */
  hasUsage(col: string): boolean;
  /** Sets the order, before or after the columns arrive (a link or a bookmark carries one). */
  setSort(s: SortSpec): void;
  visibleCols: Accessor<number[]>;
  selectedIndex: Accessor<number>;
  selectedKey: Accessor<string | undefined>;
  selectedRow: Accessor<Row | undefined>;
  isSelected(key: string): boolean;
  select(index: number): void;
  selectKeyWhere(pred: (r: Row) => boolean): void;
  move(delta: number): void;
  moveTo(index: number): void;
  page(dir: 1 | -1): void;
  /** Rows marked for a bulk action (k9s space), by key. A row that is gone loses its mark. */
  isMarked(key: string): boolean;
  markedCount: Accessor<number>;
  /** The marked rows in display order, those the filter hides last. */
  markedRows(): { key: string; row: Row }[];
  /** Marked rows that the filter does not show. */
  hiddenMarked(): number;
  toggleMark(key: string): void;
  /** Marks every row from the last one marked to the cursor, both included. */
  markRange(): void;
  /** Marks every row shown. */
  markAll(): void;
  unmark(keys: readonly string[]): void;
  clearMarks(): void;
  /** Viewport, written by the view. */
  setViewport(top: number, height: number): void;
  /** Installed by the view to scroll its element. */
  onScrollRequest?: (top: number) => void;
  apply(f: TableFrame): void;
  /** Since when (epoch ms) the rows are not updated, and why; null while they are. */
  stale: Accessor<{ since: number; message: string; code?: number; reason?: string } | null>;
  /** Drop everything and show the loading state (view switch). keep: the filter and the order stay. */
  clear(withNs?: boolean, keep?: boolean): void;
  dispose(): void;
}

export function createTableModel(): TableModel {
  let data = new TableData();
  const rowSigs = new Map<string, Signal<Row>>();
  const hlSigs = new Map<string, Signal<Highlight>>();
  const hlUntil = new Map<string, number>();
  let hlTimer: ReturnType<typeof setInterval> | undefined;

  const [cols, setCols] = createSignal<Col[]>([]);
  const [widths, setWidths] = createSignal<number[]>([]);
  const [orderVer, setOrderVer] = createSignal(0);
  const [dataVer, setDataVer] = createSignal(0);
  const [total, setTotal] = createSignal(0);
  const [loading, setLoading] = createSignal(true);
  const [error, setError] = createSignal<TableError | null>(null);
  const [filter, setFilterRaw] = createSignal("");
  const [wide, setWide] = createSignal(false);
  const [sort, setSortSig] = createSignal<SortSpec>(DEFAULT_SORT);
  const [stale, setStale] = createSignal<{ since: number; message: string; code?: number; reason?: string } | null>(null);
  const [selKey, setSelKey] = createSignal<string | undefined>(undefined);
  const [marks, setMarks] = createSignal<ReadonlySet<string>>(new Set());
  /** The row the last mark was put on: ctrl-space marks from there. */
  let anchor: string | undefined;
  let lastIdx = 0;
  let viewTop = 0;
  let viewHeight = 0;

  const parsed = createMemo(() => parseTableFilter(filter()));
  const filterActive = createMemo(() => {
    const k = parsed()?.kind;
    return k === "text" || k === "fuzzy";
  });
  const fuzzy = createMemo(() => {
    const f = parsed();
    return f?.kind === "fuzzy" ? f.needle : "";
  });
  const textFilter = createMemo(() => {
    const f = parsed();
    return f?.kind === "text" && !f.text.invert ? f.text : null;
  });
  const sc = createMemo(() => stateCols(cols()));

  // equals:false because TableData mutates `order` in place.
  const keys = createMemo(
    () => {
      orderVer();
      if (filterActive()) dataVer(); // cell edits can change matches
      return filterKeys(
        data.order,
        data.text,
        filter(),
        (k) => data.rows.get(k)?.name ?? "",
        (k) => data.fields(k),
      );
    },
    undefined,
    { equals: false },
  );

  const visibleCols = createMemo(() => defaultCols(cols(), wide()));

  const selectedIndex = createMemo(() => {
    const ks = keys();
    if (ks.length === 0) return -1;
    const k = selKey();
    const i = k === undefined ? -1 : ks.indexOf(k);
    if (i >= 0) {
      lastIdx = i;
      return i;
    }
    // Selected row vanished (deleted or filtered out): keep the position.
    return Math.min(Math.max(lastIdx, 0), ks.length - 1);
  });
  const selectedKey = createMemo(() => {
    const i = selectedIndex();
    return i < 0 ? undefined : keys()[i];
  });
  const isSelected = createSelector(selectedKey);

  function addMarks(ks: readonly string[]) {
    setMarks((s) => new Set([...s, ...ks]));
  }

  const pageRows = () => Math.max(1, Math.floor(viewHeight / ROW_H) - 1);

  function ensureVisible(i: number) {
    const rowTop = i * ROW_H;
    let top = viewTop;
    if (rowTop < top) top = rowTop;
    else if (rowTop + ROW_H > top + viewHeight) top = rowTop + ROW_H - viewHeight;
    if (top !== viewTop) model.onScrollRequest?.(Math.max(0, top));
  }

  function moveTo(index: number) {
    const ks = keys();
    if (ks.length === 0) return;
    const i = Math.min(Math.max(index, 0), ks.length - 1);
    lastIdx = i;
    setSelKey(ks[i]);
    ensureVisible(i);
  }

  function hlSig(k: string): Signal<Highlight> {
    let s = hlSigs.get(k);
    if (!s) {
      s = createSignal<Highlight>(null);
      hlSigs.set(k, s);
    }
    return s;
  }

  function sweep() {
    const now = Date.now();
    batch(() => {
      for (const [k, t] of hlUntil) {
        if (t > now) continue;
        hlUntil.delete(k);
        hlSigs.get(k)?.[1](null);
      }
    });
    if (hlUntil.size === 0) {
      clearInterval(hlTimer);
      hlTimer = undefined;
    }
  }

  function reset(withNs: boolean) {
    data = new TableData(withNs);
    data.setSort(sort());
    rowSigs.clear();
    hlSigs.clear();
    hlUntil.clear();
  }

  const model: TableModel = {
    cols,
    stale,
    stateCols: sc,
    widths,
    keys,
    total,
    loading,
    error,
    filter,
    fuzzy,
    textFilter,
    wide,
    setWide,
    sort,
    visibleCols,
    selectedIndex,
    selectedKey,
    selectedRow: () => {
      const k = selectedKey();
      return k === undefined ? undefined : rowSigs.get(k)?.[0]();
    },
    isSelected,
    isMarked: (key) => marks().has(key),
    markedCount: () => marks().size,
    markedRows() {
      const shownKeys = keys().filter((k) => marks().has(k));
      const shownSet = new Set(shownKeys);
      return [...shownKeys, ...[...marks()].filter((k) => !shownSet.has(k))].flatMap((key) => {
        const row = data.rows.get(key);
        return row ? [{ key, row }] : [];
      });
    },
    hiddenMarked() {
      const shownKeys = new Set(keys());
      return [...marks()].filter((k) => !shownKeys.has(k)).length;
    },
    toggleMark(key) {
      const next = new Set(marks());
      if (next.delete(key)) {
        if (anchor === key) anchor = undefined;
      } else {
        next.add(key);
        anchor = key;
      }
      setMarks(next);
    },
    markRange() {
      const ks = keys();
      const to = selectedIndex();
      if (to < 0) return;
      const from = anchor === undefined ? -1 : ks.indexOf(anchor);
      if (from < 0) addMarks([ks[to]!]);
      else addMarks(ks.slice(Math.min(from, to), Math.max(from, to) + 1));
      anchor = ks[to];
    },
    markAll() {
      addMarks(keys());
    },
    unmark(ks) {
      const next = new Set(marks());
      for (const k of ks) next.delete(k);
      if (next.size !== marks().size) setMarks(next);
    },
    clearMarks() {
      anchor = undefined;
      if (marks().size) setMarks(new Set<string>());
    },
    row(key) {
      const s = rowSigs.get(key);
      return s ? s[0] : () => undefined;
    },
    receivedAt(key) {
      return data.at.get(key) ?? Date.now();
    },
    highlight(key) {
      return hlSig(key)[0]();
    },
    hasUsage: (col) => data.hasUsage(col),
    toggleSort(col, descFirst = false) {
      const cur = sort();
      const next = descFirst && cur.col !== col ? { col, desc: true } : toggleSort(cur, col);
      if (!data.setSort(next)) return false;
      const k = selectedKey();
      batch(() => {
        setSortSig(next);
        setOrderVer((v) => v + 1);
      });
      if (k !== undefined) {
        const i = keys().indexOf(k);
        if (i >= 0) moveTo(i);
      }
      return true;
    },
    setSort(s) {
      if (!data.setSort(s)) return;
      batch(() => {
        setSortSig(s);
        setOrderVer((v) => v + 1);
      });
    },
    setFilter(f) {
      batch(() => {
        setFilterRaw(f);
        lastIdx = 0;
        setSelKey(undefined);
      });
      model.onScrollRequest?.(0);
    },
    select: moveTo,
    selectKeyWhere(pred) {
      const ks = keys();
      const i = ks.findIndex((k) => {
        const r = data.rows.get(k);
        return r ? pred(r) : false;
      });
      if (i >= 0) moveTo(i);
    },
    moveTo,
    move(delta) {
      moveTo(Math.max(selectedIndex(), 0) + delta);
    },
    page(dir) {
      moveTo(Math.max(selectedIndex(), 0) + dir * pageRows());
    },
    setViewport(top, height) {
      viewTop = top;
      viewHeight = height;
    },
    apply(f) {
      if (f.t === "stale") {
        setStale(
          (s) =>
            s ?? {
              since: Date.now(),
              message: f.message,
              ...(f.code ? { code: f.code } : {}),
              ...(f.reason ? { reason: f.reason } : {}),
            },
        );
        return;
      }
      // Fresh data (cols, rows, diff) or an error ends the stale state.
      if (f.t === "cols" || f.t === "rows" || f.t === "diff" || f.t === "err") setStale(null);
      const ch = data.apply(f);
      batch(() => {
        if (ch.reset) {
          rowSigs.clear();
          setCols(data.cols);
        }
        for (const k of ch.updated) {
          const r = data.rows.get(k);
          if (!r) continue; // updated and deleted in the same frame
          const s = rowSigs.get(k);
          if (s) s[1](r);
          else rowSigs.set(k, createSignal(r, { equals: false }));
        }
        for (const k of ch.removed) {
          rowSigs.delete(k);
          hlSigs.delete(k);
          hlUntil.delete(k);
        }
        if (ch.flash.length > 0) {
          const until = Date.now() + HIGHLIGHT_MS;
          for (const [k, kind] of ch.flash) {
            if (!data.rows.has(k)) continue;
            hlSig(k)[1](kind);
            hlUntil.set(k, until);
          }
          if (!hlTimer) hlTimer = setInterval(sweep, 250);
        }
        if (ch.widths) setWidths([...data.widths]);
        if (ch.order) setOrderVer((v) => v + 1);
        if (ch.updated.length > 0) setDataVer((v) => v + 1);
        // A row that is gone is no longer marked (its replacement was never marked). While a
        // new snapshot is loading, the rows are not all there yet.
        if (!data.loading && marks().size) model.unmark([...marks()].filter((k) => !data.rows.has(k)));
        setTotal(data.order.length);
        setLoading(data.loading);
        setError(data.error);
      });
    },
    clear(withNs = false, keep = false) {
      batch(() => {
        if (!keep) setSortSig(DEFAULT_SORT);
        reset(withNs);
        setCols([]);
        setWidths([]);
        setTotal(0);
        setLoading(true);
        setError(null);
        setStale(null);
        if (!keep) setFilterRaw("");
        model.clearMarks();
        setSelKey(undefined);
        lastIdx = 0;
        setOrderVer((v) => v + 1);
      });
      model.onScrollRequest?.(0);
    },
    dispose() {
      clearInterval(hlTimer);
      hlTimer = undefined;
    },
  };
  return model;
}
