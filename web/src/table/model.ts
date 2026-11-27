// Reactive wrapper around TableData. Each row has its own signal, so a diff
// only re-renders the rows it names; membership changes only touch the window.

import { batch, createMemo, createSelector, createSignal, type Accessor, type Signal } from "solid-js";
import { filterKeys, parseFilter } from "../filter";
import type { Col, Row, TableFrame } from "../ws/protocol";
import { TableData, type TableError } from "./data";

export const ROW_H = 20;

export interface TableModel {
  cols: Accessor<Col[]>;
  widths: Accessor<number[]>;
  /** Row keys after filtering, in display order. */
  keys: Accessor<readonly string[]>;
  total: Accessor<number>;
  row(key: string): Accessor<Row | undefined>;
  loading: Accessor<boolean>;
  error: Accessor<TableError | null>;
  filter: Accessor<string>;
  setFilter(f: string): void;
  wide: Accessor<boolean>;
  setWide(w: boolean): void;
  visibleCols: Accessor<number[]>;
  selectedIndex: Accessor<number>;
  selectedKey: Accessor<string | undefined>;
  isSelected(key: string): boolean;
  select(index: number): void;
  move(delta: number): void;
  moveTo(index: number): void;
  page(dir: 1 | -1): void;
  /** Viewport, written by the view. */
  setViewport(top: number, height: number): void;
  /** Installed by the view to scroll its element. */
  onScrollRequest?: (top: number) => void;
  apply(f: TableFrame): void;
  /** Drop everything and show the loading state (view switch). */
  clear(): void;
}

export function createTableModel(): TableModel {
  let data = new TableData();
  const rowSigs = new Map<string, Signal<Row>>();

  const [cols, setCols] = createSignal<Col[]>([]);
  const [widths, setWidths] = createSignal<number[]>([]);
  const [orderVer, setOrderVer] = createSignal(0);
  const [dataVer, setDataVer] = createSignal(0);
  const [total, setTotal] = createSignal(0);
  const [loading, setLoading] = createSignal(true);
  const [error, setError] = createSignal<TableError | null>(null);
  const [filter, setFilterRaw] = createSignal("");
  const [wide, setWide] = createSignal(false);
  const [selKey, setSelKey] = createSignal<string | undefined>(undefined);
  let lastIdx = 0;
  let viewTop = 0;
  let viewHeight = 0;

  const filterActive = createMemo(() => parseFilter(filter()) !== null);

  // equals:false because TableData mutates `order` in place.
  const keys = createMemo(
    () => {
      orderVer();
      if (filterActive()) dataVer(); // cell edits can change matches
      return filterKeys(data.order, data.text, filter());
    },
    undefined,
    { equals: false },
  );

  const visibleCols = createMemo(() => {
    const w = wide();
    return cols().flatMap((c, i) => (w || c.priority === 0 ? [i] : []));
  });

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

  function reset() {
    data = new TableData();
    rowSigs.clear();
  }

  const model: TableModel = {
    cols,
    widths,
    keys,
    total,
    loading,
    error,
    filter,
    wide,
    setWide,
    visibleCols,
    selectedIndex,
    selectedKey,
    isSelected,
    row(key) {
      const s = rowSigs.get(key);
      return s ? s[0] : () => undefined;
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
        for (const k of ch.removed) rowSigs.delete(k);
        if (ch.widths) setWidths([...data.widths]);
        if (ch.order) setOrderVer((v) => v + 1);
        if (ch.updated.length > 0) setDataVer((v) => v + 1);
        setTotal(data.order.length);
        setLoading(data.loading);
        setError(data.error);
      });
    },
    clear() {
      batch(() => {
        reset();
        setCols([]);
        setWidths([]);
        setTotal(0);
        setLoading(true);
        setError(null);
        setFilterRaw("");
        setSelKey(undefined);
        lastIdx = 0;
        setOrderVer((v) => v + 1);
      });
      model.onScrollRequest?.(0);
    },
  };
  return model;
}
