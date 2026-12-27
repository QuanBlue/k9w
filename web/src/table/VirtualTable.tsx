// Hand-written virtual grid: fixed row height, only the visible window
// (plus overscan) is in the DOM. Rows are keyed by UID.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { openRowMenu } from "../components/ContextMenu";
import { fuzzyMatch, fuzzyRuns } from "../filter";
import { paintHits } from "./paintHits";
import { AGE_COLS, liveAge } from "./age";
import { formatCell, usedClass } from "./format";
import { NARROW_CH, narrowCols, OVERFLOW_RATIO } from "./columns";
import { columnTemplate, fitWidths, GAP_CH, isNumericCol, MIN_FIT_CH } from "./layout";
import { ROW_H, type TableModel } from "./model";
import { rowState, type RowState } from "./status";
import { createWheelStepper } from "./wheel";

const OVERSCAN = 10;

export interface VirtualTableProps {
  model: TableModel;
  /** Prefix for element ids (aria-activedescendant). */
  id: string;
  label: string;
  onActivate?: (key: string) => void;
  /** A click on a row, after the cursor went to it. */
  onRowClick?: (key: string, e: MouseEvent) => void;
  empty?: JSX.Element;
  /** Suppresses the empty-list note when the parent frame renders an inline waiting or problem panel. */
  hideEmpty?: boolean;
  /** An extra class for a cell, from its column name (upper case), its text and the key of its row. */
  cellClass?: (col: string, text: string, key: string) => string | undefined;
  /** What a cell shows instead of its plain text (the same words, styled); undefined: the text. */
  cellView?: (col: string, key: string) => JSX.Element | undefined;
  /** Overrides the whole-row state class derived from the table's STATUS/READY columns. */
  rowState?: (key: string) => RowState | undefined;
  /** Buttons shown on the selected or hovered row (the admin console). */
  rowActions?: (key: string) => JSX.Element;
  /** Rows can be marked for a bulk action: a click with ctrl or shift marks. */
  markable?: boolean;
  /** False disables clicking column headers to sort (e.g. XRay tree order). Defaults to true. */
  sortable?: boolean;
}

export function VirtualTable(props: VirtualTableProps): JSX.Element {
  let el!: HTMLDivElement;
  const m = props.model;
  // Viewport in a signal so the window recomputes on scroll/resize.
  const [vp, setVp] = createSignal(
    { top: 0, height: 0 },
    {
      equals: (a, b) => a.top === b.top && a.height === b.height,
    },
  );

  const rowId = (k: string) => `${props.id}-r-${k.replace(/[^\w-]/g, "_")}`;

  let probe!: HTMLSpanElement;
  // Room in the frame and the width of one character: columns share the leftover width (k9s).
  const [room, setRoom] = createSignal({ avail: 0, ch: 0 }, { equals: (a, b) => a.avail === b.avail && a.ch === b.ch });
  // Row buttons sit over the right end of their row: a last track as wide as the widest set of
  // buttons seen so far keeps them off the cells. Every rendered row lays its buttons out (hidden
  // unless selected or hovered), so a hovered row with more buttons than the selected one fits too.
  const [actsW, setActsW] = createSignal(0);
  createEffect(() => {
    m.selectedKey();
    win();
    if (!props.rowActions) {
      if (actsW() !== 0) setActsW(0);
      return;
    }
    queueMicrotask(() => {
      let w = 0;
      for (const a of el.querySelectorAll<HTMLElement>(".tr .adm-row-acts")) w = Math.max(w, Math.ceil(a.offsetWidth));
      if (w > actsW()) {
        setActsW(w);
        measure();
      }
      // The buttons show on the selected row: place them from the layout as it is now. An
      // earlier reading can be stale (the bar above the table changed height, a scrollbar came or went).
      visRight();
    });
  });
  // A narrow screen (or laptop frame overflowing >25%) keeps the columns that matter (columns.ts) instead of crushing NAME; "w" shows all.
  // Admin multi-button rows (>= 64px) keep their full columns and fitWidths; compact "⋯" buttons still collapse columns.
  const narrow = () => {
    if ((props.rowActions && actsW() >= 64) || m.wide() || room().ch <= 0) return false;
    const roomCh = (room().avail - actsW()) / room().ch;
    if (roomCh < NARROW_CH) return true;
    const natCh = m.visibleCols().reduce((a, ci) => a + (m.widths()[ci] ?? 0) + GAP_CH, 0);
    return natCh > roomCh * OVERFLOW_RATIO;
  };
  const shown = createMemo(() => (narrow() ? narrowCols(m.cols(), m.visibleCols(), m.widths(), (room().avail - actsW()) / room().ch) : m.visibleCols()));
  const template = createMemo(() => {
    const w = m.widths();
    const { avail, ch } = room();
    // Two characters of space between the last cell and the buttons.
    const reserve = actsW() > 0 ? actsW() + Math.ceil(2 * ch) : 0;
    // Wide mode uses natural widths with horizontal scrolling; non-wide tables with row buttons or narrow frames fit inside avail, protecting NAME last.
    const cols = m.cols();
    const vis = shown();
    const nat = vis.map((ci) => w[ci] ?? 0);
    const namePos = vis.findIndex((ci) => cols[ci]?.name.toUpperCase() === "NAME");
    const protectIdx = namePos >= 0 ? namePos : 0;
    const fit = !m.wide() && (!!props.rowActions || narrow());
    const t = columnTemplate(fit ? fitWidths(nat, avail, ch, reserve, protectIdx) : nat, Math.max(0, avail - reserve), ch, vis.map((ci) => cols[ci]?.fixed));
    return t && reserve > 0 ? `${t} ${reserve}px` : t;
  });
  /** A name with the characters a "-f" filter matched marked. */
  const marked = (text: string, needle: string) =>
    fuzzyRuns(text, fuzzyMatch(text, needle) ?? []).map((r) => (r.hit ? <mark class="fz">{r.text}</mark> : r.text));
  // The "/" filter's matches are painted over the cells' text (paintHits: no elements added).
  onMount(() => {
    const stop = paintHits(el, ".tbody [role=gridcell]", m.textFilter) as (() => void) & { repaint?: () => void };
    createEffect(() => {
      m.textFilter();
      stop.repaint?.();
    });
    onCleanup(stop);
  });
  const cellExtra = (col: string, text: string, key: string) => [usedClass(col, text), props.cellClass?.(col, text, key)].filter(Boolean).join(" ");
  const numeric = createMemo(() => new Set(shown().filter((ci) => isNumericCol(m.cols()[ci] ?? { name: "", priority: 0 }))));

  const sortIdx = createMemo(() => {
    const s = m.sort();
    return s.col === "" ? -1 : m.cols().findIndex((c) => c.name.toUpperCase() === s.col);
  });

  // AGE cells tick once a second, like k9s; only while such a column is shown.
  const ageCols = createMemo(() => new Set(shown().filter((ci) => AGE_COLS.has(m.cols()[ci]?.name.toUpperCase() ?? ""))));
  const [now, setNow] = createSignal(Date.now());
  createEffect(() => {
    if (ageCols().size === 0) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    onCleanup(() => clearInterval(t));
  });

  const win = createMemo(() => {
    const ks = m.keys();
    const { top, height } = vp();
    const first = Math.max(0, Math.floor(top / ROW_H) - OVERSCAN);
    const last = Math.min(ks.length, Math.ceil((top + height) / ROW_H) + OVERSCAN);
    return { first, keys: ks.slice(first, last) };
  });

  function measure() {
    const top = el.scrollTop;
    const height = Math.max(0, el.clientHeight - ROW_H); // minus sticky header
    m.setViewport(top, height);
    setVp({ top, height });
    setRoom({ avail: el.clientWidth, ch: probe.getBoundingClientRect().width / 50 });
    visRight();
  }
  // Row action buttons stick to the visible right edge, also when the row is
  // wider than the view (see .adm-row-acts).
  function visRight() {
    el.style.setProperty("--vis-right", `${Math.max(0, el.scrollWidth - el.clientWidth - el.scrollLeft)}px`);
  }
  // measure() runs before a new column template is laid out (a wider set of row buttons, a new
  // room): its scrollWidth is the old layout's. Read the edge again once the new one is drawn,
  // or the buttons stay shifted left over the last cells.
  createEffect(() => {
    template();
    // After the render effects: the new template is in the DOM, and reading scrollWidth lays it out.
    queueMicrotask(visRight);
  });

  const wheelStep = createWheelStepper();
  function onWheel(e: WheelEvent) {
    // Shift/Ctrl/Meta keep the browser's own behaviour (sideways scroll, zoom).
    if (e.shiftKey || e.ctrlKey || e.metaKey || e.deltaY === 0) return;
    e.preventDefault();
    const n = wheelStep(e.deltaY, e.deltaMode, e.timeStamp);
    if (n !== 0) m.move(n);
  }

  onMount(() => {
    // Not passive, so preventDefault stops the native scroll; moving the
    // selection scrolls the view to keep it visible.
    el.addEventListener("wheel", onWheel, { passive: false });
    onCleanup(() => el.removeEventListener("wheel", onWheel));
    m.onScrollRequest = (top) => {
      el.scrollTop = top;
      measure();
    };
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    // A character gets another width when its web font arrives. The selected row is bold, a font of
    // its own that can come last: the edge read before that is the one of a wider row.
    const fonts = document.fonts as FontFaceSet | undefined;
    fonts?.addEventListener("loadingdone", measure);
    measure();
    onCleanup(() => {
      ro.disconnect();
      fonts?.removeEventListener("loadingdone", measure);
      m.onScrollRequest = undefined;
    });
  });

  const sortable = () => props.sortable !== false;
  return (
    <div
      ref={el}
      id={props.id}
      class="grid"
      role="grid"
      tabindex="0"
      aria-label={props.label}
      aria-multiselectable={props.markable || undefined}
      aria-rowcount={m.keys().length + 1}
      aria-colcount={shown().length}
      aria-activedescendant={m.selectedKey() !== undefined ? rowId(m.selectedKey()!) : undefined}
      style={{ "--cols": template() }}
      onScroll={measure}
    >
      <span ref={probe} class="probe" aria-hidden="true">
        {"M".repeat(50)}
      </span>
      <div role="rowgroup" class="thead">
        <div role="row" class="tr th" aria-rowindex={1}>
          <For each={shown()}>
            {(ci) => (
              <div
                role="columnheader"
                class="td"
                classList={{ num: numeric().has(ci), nosort: !sortable() }}
                aria-sort={sortable() && sortIdx() === ci ? (m.sort().desc ? "descending" : "ascending") : undefined}
                title={sortable() ? "Click to sort" : undefined}
                onClick={() => {
                  if (!sortable()) return;
                  const c = m.cols()[ci];
                  if (c) m.toggleSort(c.name.toUpperCase());
                }}
              >
                {m.cols()[ci]?.name.toUpperCase()}
                <Show when={sortable() && sortIdx() === ci}>
                  <span class="sorter" aria-hidden="true">
                    {m.sort().desc ? "↓" : "↑"}
                  </span>
                </Show>
              </div>
            )}
          </For>
        </div>
      </div>
      <div role="rowgroup" class="tbody" style={{ height: `${m.keys().length * ROW_H}px` }}>
        <div role="presentation" class="win" style={{ transform: `translateY(${win().first * ROW_H}px)` }}>
          <For each={win().keys}>
            {(k, i) => {
              const row = m.row(k);
              const state = createMemo(() => {
                const r = row();
                return r ? (props.rowState?.(k) ?? rowState(m.stateCols(), r.cells)) : "st-ok";
              });
              const hl = () => m.highlight(k);
              return (
                <div
                  role="row"
                  id={rowId(k)}
                  class={`tr ${state()}${m.isSelected(k) ? " sel" : ""}${hl() ? ` hl-${hl()}` : ""}${m.isMarked(k) ? " mk" : ""}`}
                  data-marked={m.isMarked(k) ? "" : undefined}
                  aria-description={m.isMarked(k) ? "marked" : undefined}
                  aria-selected={m.isSelected(k)}
                  aria-rowindex={win().first + i() + 2}
                  data-key={k}
                  onMouseDown={(e) => props.markable && (e.shiftKey || e.ctrlKey || e.metaKey) && e.preventDefault()}
                  onClick={(e) => {
                    m.select(win().first + i());
                    props.onRowClick?.(k, e);
                    if (!props.markable) return;
                    if (e.shiftKey) m.markRange();
                    else if (e.ctrlKey || e.metaKey) m.toggleMark(k);
                  }}
                  onDblClick={() => props.onActivate?.(k)}
                  onContextMenu={(e) => {
                    // The cursor goes to the row first, as a click does: the actions are the row's.
                    e.preventDefault();
                    m.select(win().first + i());
                    openRowMenu({ x: e.clientX, y: e.clientY });
                  }}
                >
                  <For each={shown()}>
                    {(ci) => {
                      const text = () => {
                        const t = formatCell(m.cols()[ci], row()?.cells[ci]);
                        if (!ageCols().has(ci)) return t;
                        now(); // tick every second; use Date.now() so rows arriving mid-second render their live age immediately
                        return liveAge(t, m.receivedAt(k), Date.now());
                      };
                      return (
                        <div
                          role="gridcell"
                          class={`td${numeric().has(ci) ? " num" : ""} ${cellExtra(m.cols()[ci]?.name.toUpperCase() ?? "", text(), k)}`.trimEnd()}
                          title={text().length > MIN_FIT_CH ? text() : undefined}
                          onMouseEnter={(e) => {
                            const c = e.currentTarget;
                            if (c.scrollWidth > c.clientWidth) c.title = text();
                          }}
                        >
                          {props.cellView?.(m.cols()[ci]?.name ?? "", k) ?? (m.fuzzy() && m.cols()[ci]?.name.toUpperCase() === "NAME" ? marked(text(), m.fuzzy()) : text())}
                        </div>
                      );
                    }}
                  </For>
                  <Show when={props.rowActions}>{(ra) => ra()(k)}</Show>
                </div>
              );
            }}
          </For>
        </div>
      </div>
      {/* Under the headers, centred in the free area: the headers stay as in k9s. */}
      <Show when={!props.hideEmpty && m.keys().length === 0 && !m.loading() && !m.error()}>
        <div class="empty" role="status">
          {props.empty ?? "No resources"}
        </div>
      </Show>
    </div>
  );
}
