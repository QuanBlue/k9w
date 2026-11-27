// Hand-written virtual grid: fixed row height, only the visible window
// (plus overscan) is in the DOM. Rows are keyed by UID.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { cellText } from "../ws/protocol";
import { ROW_H, type TableModel } from "./model";
import { statusClass } from "./status";

const OVERSCAN = 10;

export interface VirtualTableProps {
  model: TableModel;
  /** Prefix for element ids (aria-activedescendant). */
  id: string;
  label: string;
  onActivate?: (key: string) => void;
  empty?: JSX.Element;
}

export function VirtualTable(props: VirtualTableProps): JSX.Element {
  let el!: HTMLDivElement;
  const m = props.model;
  // Viewport in a signal so the window recomputes on scroll/resize.
  const [vp, setVp] = createSignal({ top: 0, height: 0 }, {
    equals: (a, b) => a.top === b.top && a.height === b.height,
  });

  const rowId = (k: string) => `${props.id}-r-${k.replace(/[^\w-]/g, "_")}`;

  const template = createMemo(() => {
    const w = m.widths();
    const vis = m.visibleCols();
    return vis.map((ci, n) => (n === vis.length - 1 ? `minmax(${w[ci]! + 2}ch, 1fr)` : `${w[ci]! + 2}ch`)).join(" ");
  });

  const statusCol = createMemo(() => m.cols().findIndex((c) => c.name.toUpperCase() === "STATUS"));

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
  }

  onMount(() => {
    m.onScrollRequest = (top) => {
      el.scrollTop = top;
      measure();
    };
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    measure();
    onCleanup(() => {
      ro.disconnect();
      m.onScrollRequest = undefined;
    });
  });

  return (
    <div
      ref={el}
      id={props.id}
      class="grid"
      role="grid"
      tabindex="0"
      aria-label={props.label}
      aria-rowcount={m.keys().length + 1}
      aria-colcount={m.visibleCols().length}
      aria-activedescendant={m.selectedKey() !== undefined ? rowId(m.selectedKey()!) : undefined}
      style={{ "--cols": template() }}
      onScroll={measure}
    >
      <div role="rowgroup" class="thead">
        <div role="row" class="tr th" aria-rowindex={1}>
          <For each={m.visibleCols()}>
            {(ci) => (
              <div role="columnheader" class="td">
                {m.cols()[ci]?.name}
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
              return (
                <div
                  role="row"
                  id={rowId(k)}
                  class="tr"
                  classList={{ sel: m.isSelected(k) }}
                  aria-selected={m.isSelected(k)}
                  aria-rowindex={win().first + i() + 2}
                  data-key={k}
                  onClick={() => m.select(win().first + i())}
                  onDblClick={() => props.onActivate?.(k)}
                >
                  <For each={m.visibleCols()}>
                    {(ci) => {
                      const text = () => cellText(row()?.cells[ci]);
                      return (
                        <div role="gridcell" class={ci === statusCol() ? `td ${statusClass(text())}` : "td"}>
                          {text()}
                        </div>
                      );
                    }}
                  </For>
                </div>
              );
            }}
          </For>
        </div>
        <Show when={m.keys().length === 0 && !m.loading()}>
          <div class="empty">{props.empty ?? "No rows"}</div>
        </Show>
      </div>
    </div>
  );
}
