// The header's middle: CPU and memory of the whole cluster. Per metric, three rows:
//
//   CPU  13% ▕██▍░░░░░░░░░░░░░░░░░░░░░░░░░░▏ avg  12% max  15%
//    18┤        ▁▂▃▄▅▆▆▇▇███▇▆▅▄▄▃▃▂▂▂▃▃▄
//     7┤▃▄▅▆▇███████████████████████████
//
// The gauge shows the latest value from the first stats frame; the sparkline
// below it holds one sample (15 s) per character, newest on the right, on a y
// axis scaled to the data.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { Usage } from "./Header";
import { gauge, levelOf, spark, summary, type Level } from "./pulse";

const SPARK_ROWS = 2;
const AXIS = 4; // " 18┤"
const MIN_COLS = 30; // narrower than this, the rows say nothing
const MAX_COLS = 110;
const STATS = 17; // " avg 100% max 100%" without its leading space

function pct(v: number | null): string {
  return v === null ? "n/a" : `${v}%`;
}

/** Consecutive characters of the same level as one span each. */
function runs(text: string, levels: (Level | null)[]): { text: string; level: string }[] {
  const out: { text: string; level: string }[] = [];
  const chars = [...text];
  chars.forEach((ch, i) => {
    const level = levels[i] ?? "na";
    const last = out[out.length - 1];
    if (last && last.level === level) last.text += ch;
    else out.push({ text: ch, level });
  });
  return out;
}

function Metric(props: { name: string; samples: (number | null)[]; cols: number }): JSX.Element {
  const s = () => summary(props.samples);
  const level = () => (s().now === null ? "na" : levelOf(s().now!));
  const gaugeWidth = () => Math.max(4, props.cols - (3 + 1 + 4 + 1 + 2 + 1 + STATS));
  const g = () => gauge(s().now, gaugeWidth());
  const sp = () => spark(props.samples, props.cols - AXIS, SPARK_ROWS);
  const label = (r: number) => {
    const v = r === 0 ? sp().hi : r === SPARK_ROWS - 1 ? sp().lo : null;
    return (v === null ? "" : String(v)).padStart(AXIS - 1) + (v === null ? "│" : "┤");
  };
  return (
    <figure class="pulse-metric" aria-label={`${props.name} ${pct(s().now)}, average ${pct(s().avg)}, peak ${pct(s().max)}`}>
      <figcaption class="pulse-row">
        <span class="pulse-name">{props.name}</span>
        <span class={`pulse-now pl-${level()}`}>{" " + pct(s().now).padStart(4)}</span>
        {" "}
        <span class="pulse-edge">▕</span>
        <span class={`pl-${level()}`}>{g().fill}</span>
        <span class="pulse-rest">{g().rest}</span>
        <span class="pulse-edge">▏</span>
        <span class="pulse-stat">
          {" "}avg {pct(s().avg).padStart(4)} max {pct(s().max).padStart(4)}
        </span>
      </figcaption>
      <div aria-hidden="true">
        <For each={sp().rows}>
          {(row, r) => (
            <div class="pulse-row">
              <span class="pulse-axis">{label(r())}</span>
              <For each={runs(row, sp().levels)}>{(run) => <span class={`pl-${run.level}`}>{run.text}</span>}</For>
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
      setCols(Math.min(MAX_COLS, Math.floor(el.clientWidth / cw)));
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
      <Show when={cols() >= MIN_COLS}>
        <Show
          when={known() || props.history.length === 0}
          fallback={<p class="pulse-na">cluster usage n/a (needs metrics-server and RBAC to read node metrics)</p>}
        >
          <div class="pulse-stack">
            <Metric name="CPU" samples={cpu()} cols={cols()} />
            <Metric name="MEM" samples={mem()} cols={cols()} />
          </div>
        </Show>
      </Show>
    </div>
  );
}
