// CPU and memory of the whole cluster. The info block has an htop meter per metric;
// the header's middle, next to the logo, has their history as btop dot graphs, three
// rows each, under a title that says what is measured and what the numbers are:
//
//   CPU 8%           last 18m: low 8%, high 18%
//   ⡀⣀⣀⣠⣤⣀⣀⣀⣀⣀⡀⣀⣀⣠⣤⣀⣀⣀⣀⣀⡀⣀⣀⣠⣤⣀⣀⣀⣀⣀⣠⣤⣀⣀⣀⣀
//   ⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿
//
// The meter's bars and the dots are drawn (the bundled font has no braille, and "|"
// leaves wide gaps): two dots per character, four per row. One sample per stats frame
// (15 s), newest on the right.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { cursorPt, cursorTipStyle, type CursorPt } from "./cursorTip";
import type { Usage } from "./Header";
import { dots, levelOf, metricsMissing, NO_METRICS_REASON, pulseFits, sampleAge, shown, summary, type Level } from "./pulse";

function pct(v: number | null): string {
  return v === null ? "n/a" : `${v}%`;
}

/** One SVG path of square dots per level, so a redraw is three elements, not hundreds. */
function dotPaths(cols: { n: number; v: number | null }[], px: number, py: number, h: number, size: number) {
  const out: Record<Level | "off", string> = { ok: "", warn: "", hot: "", off: "" };
  const d = (x: number, row: number) => `M${x} ${Math.round((h - (row + 1) * py + (py - size) / 2) * 10) / 10}h${size}v${size}h${-size}z`;
  cols.forEach((c, i) => {
    const x = Math.round((i * px + (px - size) / 2) * 10) / 10;
    if (c.n === 0) {
      out.off += d(x, 0); // a dim floor, so the graph's extent shows before data comes
      return;
    }
    const lv = levelOf(c.v!);
    for (let r = 0; r < c.n; r++) out[lv] += d(x, r);
  });
  return out;
}

/** htop meter for the header's info block: [||||||        14%], avg and peak as its tooltip. */
export function Meter(props: { name: string; samples: readonly (number | null)[]; now: number | null }): JSX.Element {
  const s = () => summary(props.samples);
  const now = () => props.now ?? s().now;
  const level = () => (now() === null ? "na" : levelOf(now()!));
  const fill = () => Math.min(100, Math.max(0, now() ?? 0));
  const text = () => `${props.name} ${pct(now())}, average ${pct(s().avg)}, peak ${pct(s().max)}`;
  return (
    <span class={`meter pl-${level()}`} role="img" title={`avg ${pct(s().avg)} max ${pct(s().max)}`} aria-label={text()}>
      [
      <span class="pulse-track" aria-hidden="true">
        {/* Any load shows at least one bar. */}
        <span class="pulse-fill" style={{ width: fill() > 0 ? `max(3px, ${fill()}%)` : "0" }} />
        <span class="pulse-now">{pct(now())}</span>
      </span>
      ]
    </span>
  );
}

function Metric(props: { name: string; what: string; samples: (number | null)[]; na?: boolean }): JSX.Element {
  let box!: HTMLDivElement;
  let probe!: HTMLSpanElement;
  const [size, setSize] = createSignal({ w: 0, h: 0, ch: 0, row: 0 });
  const [hi, setHi] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  onMount(() => {
    const ro = new ResizeObserver(() =>
      setSize({ w: box.clientWidth, h: box.clientHeight, ch: probe.getBoundingClientRect().width / 10, row: parseFloat(getComputedStyle(box).lineHeight) || 18 }),
    );
    ro.observe(box);
    onCleanup(() => ro.disconnect());
  });
  const s = () => summary(props.samples);
  const level = () => (s().now === null ? "na" : levelOf(s().now!));
  const g = createMemo(() => {
    const { w, h, ch, row } = size();
    if (w === 0 || ch === 0) return undefined;
    const px = ch / 2;
    const rows = Math.max(2, Math.floor(h / (row / 4)));
    const py = h / rows;
    const cols = Math.floor(w / px);
    const dd = dots(props.samples, cols, rows);
    return { paths: dotPaths(dd.cols, px, py, h, Math.max(1.5, Math.min(px, py) * 0.6)), shown: shown(props.samples, cols), cols: dd.cols, px };
  });
  const range = () => {
    const r = g()?.shown;
    return r ? `last ${r.minutes}m: low ${r.min}%, high ${r.max}%` : "";
  };
  const hovered = () => {
    const i = hi();
    const gg = g();
    if (i === null || !gg) return undefined;
    const c = gg.cols[i];
    if (!c || c.v === null) return undefined;
    return { i, v: c.v, len: gg.cols.length, px: gg.px };
  };
  const onMove = (e: MouseEvent) => {
    setPt(cursorPt(e));
    const gg = g();
    if (!gg || !gg.cols.length || gg.px <= 0) return;
    const left = box.getBoundingClientRect?.().left ?? 0;
    const idx = Math.min(Math.max(Math.floor((e.clientX - left) / gg.px), 0), gg.cols.length - 1);
    setHi(idx);
  };
  return (
    <figure
      class={`pulse-metric pl-${level()}`}
      classList={{ "pulse-metric-na": !!props.na }}
      data-metric={props.name.toLowerCase()}
      aria-label={props.na ? `${props.what}: n/a. ${NO_METRICS_REASON}` : `${props.what}: ${pct(s().now)} now, average ${pct(s().avg)}, peak ${pct(s().max)}`}
    >
      <figcaption
        class="pulse-head"
        aria-hidden="true"
        title={props.na ? NO_METRICS_REASON : `${props.what} of the whole cluster, in percent of what its nodes can allocate. One column every 15 s, newest on the right; the height is zoomed to the recent values, not 0-100%.`}
      >
        <span class="pulse-title">
          {props.name} <span class="pulse-value">{pct(s().now)}</span>
        </span>
        <span class="pulse-range">{range()}</span>
      </figcaption>
      <div
        ref={box}
        class="pulse-plot"
        aria-hidden="true"
        onMouseMove={onMove}
        onMouseLeave={() => {
          setHi(null);
          setPt(null);
        }}
      >
        <span ref={probe} class="probe">
          0000000000
        </span>
        <Show when={g()}>
          {(gg) => (
            <svg width={size().w} height={size().h} viewBox={`0 0 ${size().w} ${size().h}`}>
              <For each={["off", "ok", "warn", "hot"] as const}>{(k) => <path class={`pd-${k}`} d={gg().paths[k]} />}</For>
              <Show when={hovered()}>
                {(hv) => <line class="pd-cursor" x1={(hv().i + 0.5) * hv().px} x2={(hv().i + 0.5) * hv().px} y1="0" y2={size().h} />}
              </Show>
            </svg>
          )}
        </Show>
        <Show when={hovered()}>
          {(hv) => (
            <span
              class="pulse-tip"
              role="status"
              style={pt() ? cursorTipStyle(pt()!, 170, 32) : hv().i >= hv().len / 2 ? { left: "4px" } : { right: "4px" }}
            >
              {`${props.name} ${Math.round(hv().v)}% · ${sampleAge(hv().i, hv().len)}`}
            </span>
          )}
        </Show>
        <Show when={g() && !g()!.shown && !props.na}>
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
    const ro = new ResizeObserver(() => setWide(pulseFits(el.clientWidth)));
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  });
  const cpu = () => props.history.map((u) => u.cpu);
  const mem = () => props.history.map((u) => u.mem);
  // No metrics: the charts stay, empty with a dim floor, and say n/a; why is in their tooltip
  // and in the notice under them (Header), not over the charts.
  const na = () => metricsMissing(props.history);
  return (
    <div ref={el} class="pulse" aria-label="Cluster usage over time">
      <Show when={wide()}>
        <div class="pulse-stack">
          {/* n/a: an empty plot (the dim floor only), not the samples of before. */}
          <Metric name="CPU" what="CPU in use" samples={na() ? [] : cpu()} na={na()} />
          <Metric name="Memory" what="Memory in use" samples={na() ? [] : mem()} na={na()} />
        </div>
      </Show>
    </div>
  );
}
