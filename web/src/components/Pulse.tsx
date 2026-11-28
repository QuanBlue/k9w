// The header's middle: CPU and memory of the whole cluster over time, as block bar
// charts on the terminal grid. One sample per stats frame (15 s), newest on the right.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { Usage } from "./Header";
import { barCells, levelOf, summary, window } from "./pulse";

const BAR_ROWS = 5; // plus the title row: the header's six rows
const AXIS = ["100", "", " 50", "", "  0"]; // left labels, top row first
const AXIS_COLS = 5; // "100┤"+ space
const MIN_COLS = 12; // narrower than this, a chart says nothing

function pct(v: number | null): string {
  return v === null ? "n/a" : `${v}%`;
}

function Chart(props: { name: string; samples: (number | null)[]; cols: number }): JSX.Element {
  const s = () => summary(props.samples);
  const win = () => window(props.samples, props.cols);
  const rows = () => {
    const cols = win().map((v) => ({ cells: barCells(v, BAR_ROWS), level: v === null ? "ok" : levelOf(v) }));
    return Array.from({ length: BAR_ROWS }, (_, r) =>
      cols.map((c) => {
        const ch = c.cells[r]!;
        // The floor: a dotted line under empty columns, so the plot area reads as a chart.
        if (ch === " " && r === BAR_ROWS - 1) return { ch: "·", level: "na" };
        return { ch, level: c.level };
      }),
    );
  };
  return (
    <figure class="pulse-chart" aria-label={`${props.name} ${pct(s().now)}, average ${pct(s().avg)}, peak ${pct(s().max)}`}>
      <figcaption class="pulse-title">
        <span class="pulse-name">{props.name}</span> <span class={`pulse-now pl-${s().now === null ? "na" : levelOf(s().now!)}`}>{pct(s().now)}</span>
        <span class="pulse-stat">
          {" "}avg {pct(s().avg)} max {pct(s().max)}
        </span>
      </figcaption>
      <div class="pulse-bars" aria-hidden="true">
        <For each={rows()}>
          {(row, r) => (
            <div class="pulse-row">
              <span class="pulse-axis">{(AXIS[r()] ?? "").padStart(3)}{AXIS[r()] ? "┤" : "│"}</span>
              <For each={row}>{(c) => <span class={`pl-${c.level}`}>{c.ch}</span>}</For>
            </div>
          )}
        </For>
      </div>
    </figure>
  );
}

export function Pulse(props: { history: readonly Usage[] }): JSX.Element {
  let el!: HTMLDivElement;
  let probe!: HTMLSpanElement;
  const [cols, setCols] = createSignal(0);
  onMount(() => {
    const measure = () => {
      const cw = probe.getBoundingClientRect().width / 10 || 7.6;
      // Two charts with a 3-character gap between them.
      setCols(Math.floor((el.clientWidth / cw - 3) / 2) - AXIS_COLS);
    };
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    measure();
    onCleanup(() => ro.disconnect());
  });
  const cpu = () => props.history.map((u) => u.cpu);
  const mem = () => props.history.map((u) => u.mem);
  const known = () => props.history.some((u) => u.cpu !== null || u.mem !== null);
  return (
    <div ref={el} class="pulse" aria-label="Cluster usage over time">
      <span ref={probe} class="probe" aria-hidden="true">
        MMMMMMMMMM
      </span>
      <Show when={cols() >= MIN_COLS - AXIS_COLS}>
        <Show
          when={known() || props.history.length === 0}
          fallback={<p class="pulse-na">cluster usage n/a (needs metrics-server and RBAC to read node metrics)</p>}
        >
          <Chart name="CPU" samples={cpu()} cols={cols()} />
          <Chart name="MEM" samples={mem()} cols={cols()} />
        </Show>
      </Show>
    </div>
  );
}
