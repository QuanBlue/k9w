// The header's middle: CPU and memory of the whole cluster, three rows each.
//
//   CPU      12%  │  ╱╲___╱‾‾╲__        (area chart, y axis fitted to the data)
//   ██████░░░░░░  │
//   avg 12 max 16 │
//
// The left column has the latest value from the first stats frame; the chart
// keeps one sample per stats frame (15 s), newest on the right edge.

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { Usage } from "./Header";
import { levelOf, plot, summary } from "./pulse";

const MIN_WIDTH = 360; // px; narrower than this, the charts say nothing

function pct(v: number | null): string {
  return v === null ? "n/a" : `${v}%`;
}

function Metric(props: { name: string; samples: (number | null)[] }): JSX.Element {
  let box!: HTMLDivElement;
  const [size, setSize] = createSignal({ w: 0, h: 0 });
  onMount(() => {
    const ro = new ResizeObserver(() => setSize({ w: box.clientWidth, h: box.clientHeight }));
    ro.observe(box);
    onCleanup(() => ro.disconnect());
  });
  const s = () => summary(props.samples);
  const level = () => (s().now === null ? "na" : levelOf(s().now!));
  const p = () => plot(props.samples, size().w, size().h);
  return (
    <figure class={`pulse-metric pl-${level()}`} aria-label={`${props.name} ${pct(s().now)}, average ${pct(s().avg)}, peak ${pct(s().max)}`}>
      <figcaption class="pulse-side">
        <div class="pulse-row">
          <span class="pulse-name">{props.name}</span>
          <span class="pulse-now">{pct(s().now)}</span>
        </div>
        <div class="pulse-row">
          <div class="pulse-bar">
            <div style={{ width: `${Math.min(100, Math.max(0, s().now ?? 0))}%` }} />
          </div>
        </div>
        <div class="pulse-row pulse-stat">
          avg {pct(s().avg)} max {pct(s().max)}
        </div>
      </figcaption>
      <div ref={box} class="pulse-plot" aria-hidden="true">
        <Show when={size().w > 0 && p().line}>
          <svg width={size().w} height={size().h} viewBox={`0 0 ${size().w} ${size().h}`}>
            <line class="pulse-grid" x1="0" x2={size().w} y1={Math.round(size().h / 2) + 0.5} y2={Math.round(size().h / 2) + 0.5} />
            <path class="pulse-area" d={p().area} />
            <path class="pulse-line" d={p().line} />
          </svg>
          <span class="pulse-hi">{p().hi}%</span>
          <span class="pulse-lo">{p().lo}%</span>
        </Show>
        <Show when={!p().line}>
          <span class="pulse-wait">collecting…</span>
        </Show>
      </div>
    </figure>
  );
}

export function Pulse(props: { history: readonly Usage[] }): JSX.Element {
  let el!: HTMLDivElement;
  const [wide, setWide] = createSignal(false);
  onMount(() => {
    const ro = new ResizeObserver(() => setWide(el.clientWidth >= MIN_WIDTH));
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  });
  const cpu = () => props.history.map((u) => u.cpu);
  const mem = () => props.history.map((u) => u.mem);
  const known = () => props.history.some((u) => u.cpu !== null || u.mem !== null);
  return (
    <div ref={el} class="pulse" aria-label="Cluster usage over time">
      <Show when={wide()}>
        <Show
          when={known() || props.history.length === 0}
          fallback={<p class="pulse-na">cluster usage n/a (needs metrics-server and RBAC to read node metrics)</p>}
        >
          <div class="pulse-stack">
            <Metric name="CPU" samples={cpu()} />
            <Metric name="MEM" samples={mem()} />
          </div>
        </Show>
      </Show>
    </div>
  );
}
