// The charts of the Statistics section: inline SVG, coloured by theme variables so every
// theme works. Each chart has an axis, grid lines, a legend, a hover box with the exact
// numbers (also reachable with the keyboard: focus the chart, Left/Right) and an empty state.

import { createSignal, For, onCleanup, Show, type JSX } from "solid-js";
import { cursorPt, cursorTipStyle, type CursorPt } from "../components/cursorTip";
import { fmtCount, fmtTick, fmtWhen, labelIndices, linePath, niceTicks, plotH, plotW, shares, stackColumns, type Box } from "./chart";

export interface Series {
  key: string;
  label: string;
  /** A CSS colour, normally var(--name). */
  color: string;
  values: number[];
}

const BOX: Box = { w: 640, h: 190, l: 46, r: 10, t: 10, b: 24 };

/** The plot box at the real width of the chart (1 unit = 1 px, so the text keeps its size) and the ref that measures it. */
function useBox(): [() => Box, (el: HTMLElement) => void] {
  const [w, setW] = createSignal(BOX.w);
  const ref = (el: HTMLElement) => {
    const set = () => {
      if (el.clientWidth > 0) setW(Math.max(Math.round(el.clientWidth), 280));
    };
    set();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(set);
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  };
  return [() => ({ ...BOX, w: w() }), ref];
}

function Legend(props: { items: { label: string; color: string }[] }): JSX.Element {
  return (
    <ul class="sc-legend" aria-hidden="true">
      <For each={props.items}>
        {(it) => (
          <li>
            <span class="sc-swatch" style={{ background: it.color }} /> {it.label}
          </li>
        )}
      </For>
    </ul>
  );
}

/** The box that follows the hovered column or cursor: the time and one line per series. */
function Tip(props: { box: Box; i: number | null; pt?: CursorPt | null; n: number; when: string; rows: { label: string; color: string; value: string }[] }): JSX.Element {
  const pct = () => ((props.box.l + ((props.i ?? 0) + 0.5) * (plotW(props.box) / Math.max(props.n, 1))) / props.box.w) * 100;
  return (
    <Show when={props.i !== null}>
      <div
        class="sc-tip"
        role="status"
        style={
          props.pt
            ? cursorTipStyle(props.pt, 220, 44 + props.rows.length * 20)
            : { left: `${pct()}%`, transform: pct() < 50 ? "translateX(-12%)" : "translateX(-88%)" }
        }
      >
        <b>{props.when}</b>
        <For each={props.rows}>
          {(r) => (
            <div>
              <span class="sc-swatch" style={{ background: r.color }} /> {r.label}: <b>{r.value}</b>
            </div>
          )}
        </For>
      </div>
    </Show>
  );
}

function Axes(props: { box: Box; ticks: number[]; max: number; fmt: (n: number) => string; times: number[]; step: "hour" | "day" }): JSX.Element {
  const b = () => props.box;
  const y = (v: number) => b().t + plotH(b()) - (v / props.max) * plotH(b());
  const slot = () => plotW(b()) / Math.max(props.times.length, 1);
  return (
    <>
      <For each={props.ticks}>
        {(v) => (
          <g>
            <line class="sc-grid" x1={b().l} x2={b().w - b().r} y1={y(v)} y2={y(v)} />
            <text class="sc-axis" x={b().l - 6} y={y(v) + 4} text-anchor="end">
              {props.fmt(v)}
            </text>
          </g>
        )}
      </For>
      <For each={labelIndices(props.times.length, Math.max(2, Math.min(props.step === "hour" ? 8 : 10, Math.floor(plotW(b()) / (props.step === "hour" ? 70 : 56)))))}>
        {(i) => (
          <text class="sc-axis" x={b().l + (i + 0.5) * slot()} y={b().h - 7} text-anchor="middle">
            {fmtTick(props.times[i]!, props.step)}
          </text>
        )}
      </For>
    </>
  );
}

function Empty(props: { text?: string }): JSX.Element {
  return <p class="sc-empty">{props.text ?? "no data yet"}</p>;
}

/** Hover and keyboard state shared by the time charts. */
function useHover(n: () => number) {
  const [i, setI] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const move = (e?: MouseEvent) => setPt(cursorPt(e));
  const clear = () => {
    setI(null);
    setPt(null);
  };
  const key = (e: KeyboardEvent) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    e.stopPropagation();
    setPt(null);
    const cur = i();
    const d = e.key === "ArrowRight" ? 1 : -1;
    setI(cur === null ? (d > 0 ? 0 : n() - 1) : Math.min(Math.max(cur + d, 0), n() - 1));
  };
  return { i, setI, pt, move, clear, key };
}

/** Stacked columns over time. */
export function BarChart(props: { label: string; times: number[]; step: "hour" | "day"; series: Series[]; fmt: (n: number) => string; unit?: string }): JSX.Element {
  const [box, measure] = useBox();
  const n = () => props.times.length;
  const totals = () => props.times.map((_, i) => props.series.reduce((a, s) => a + (s.values[i] ?? 0), 0));
  const empty = () => totals().every((v) => v <= 0);
  const axis = () => niceTicks(Math.max(...totals(), 0), 4, props.fmt === fmtCount ? 1 : 0);
  const cols = () => stackColumns(props.series.map((s) => s.values), n(), axis().max, box());
  const h = useHover(n);
  const summary = () => `${props.label}: ${props.series.map((s) => `${s.label} ${props.fmt(s.values.reduce((a, b) => a + b, 0))}`).join(", ")} in total`;
  return (
    <figure class="sc-fig">
      <Legend items={props.series.map((s) => ({ label: s.label, color: s.color }))} />
      <Show when={!empty()} fallback={<Empty />}>
        <div class="sc-wrap" ref={measure} onMouseMove={(e) => h.move(e)} onMouseLeave={h.clear} tabindex="0" role="img" aria-label={summary()} onKeyDown={h.key} onBlur={h.clear}>
          <svg viewBox={`0 0 ${box().w} ${box().h}`} class="sc-svg" aria-hidden="true">
            <Axes box={box()} ticks={axis().ticks} max={axis().max} fmt={props.fmt} times={props.times} step={props.step} />
            <For each={cols()}>
              {(c, idx) => (
                <g classList={{ "sc-hot": h.i() === idx() }}>
                  <For each={c.segs}>{(s) => <rect x={c.x} y={s.y} width={c.w} height={s.h} fill={props.series[s.s]!.color} />}</For>
                  <rect
                    class="sc-hit"
                    x={c.x - 1}
                    y={box().t}
                    width={c.w + 2}
                    height={plotH(box())}
                    onMouseEnter={(e) => {
                      h.setI(idx());
                      h.move(e);
                    }}
                  />
                </g>
              )}
            </For>
          </svg>
          <Tip
            box={box()}
            i={h.i()}
            pt={h.pt()}
            n={n()}
            when={h.i() === null ? "" : fmtWhen(props.times[h.i()!]!, props.step)}
            rows={h.i() === null ? [] : props.series.map((s) => ({ label: s.label, color: s.color, value: props.fmt(s.values[h.i()!] ?? 0) + (props.unit ?? "") }))}
          />
        </div>
      </Show>
    </figure>
  );
}

/** Lines over time; a null value breaks the line. */
export function LineChart(props: { label: string; times: number[]; step: "hour" | "day"; lines: { key: string; label: string; color: string; values: (number | null)[] }[]; fmt: (n: number) => string }): JSX.Element {
  const [box, measure] = useBox();
  const n = () => props.times.length;
  const empty = () => props.lines.every((l) => l.values.every((v) => v === null || v <= 0));
  const axis = () => niceTicks(Math.max(0, ...props.lines.flatMap((l) => l.values.map((v) => v ?? 0))), 4, props.fmt === fmtCount ? 1 : 0);
  const h = useHover(n);
  const slot = () => plotW(box()) / Math.max(n(), 1);
  const summary = () => `${props.label}: ${props.lines.map((l) => l.label).join(", ")}`;
  return (
    <figure class="sc-fig">
      <Legend items={props.lines.map((s) => ({ label: s.label, color: s.color }))} />
      <Show when={!empty()} fallback={<Empty />}>
        <div class="sc-wrap" ref={measure} onMouseMove={(e) => h.move(e)} onMouseLeave={h.clear} tabindex="0" role="img" aria-label={summary()} onKeyDown={h.key} onBlur={h.clear}>
          <svg viewBox={`0 0 ${box().w} ${box().h}`} class="sc-svg" aria-hidden="true">
            <Axes box={box()} ticks={axis().ticks} max={axis().max} fmt={props.fmt} times={props.times} step={props.step} />
            <For each={props.lines}>
              {(l) => (
                <g>
                  <path d={linePath(l.values, axis().max, box())} fill="none" stroke={l.color} stroke-width="2" stroke-linejoin="round" />
                  <For each={l.values}>
                    {(v, idx) => (
                      <Show when={v !== null && v > 0}>
                        <circle cx={box().l + (idx() + 0.5) * slot()} cy={box().t + plotH(box()) - (Math.min(v!, axis().max) / axis().max) * plotH(box())} r="3" fill={l.color} />
                      </Show>
                    )}
                  </For>
                </g>
              )}
            </For>
            <For each={props.times}>
              {(_, idx) => (
                <rect
                  class="sc-hit"
                  classList={{ "sc-hot-col": h.i() === idx() }}
                  x={box().l + idx() * slot()}
                  y={box().t}
                  width={slot()}
                  height={plotH(box())}
                  onMouseEnter={(e) => {
                    h.setI(idx());
                    h.move(e);
                  }}
                />
              )}
            </For>
          </svg>
          <Tip
            box={box()}
            i={h.i()}
            pt={h.pt()}
            n={n()}
            when={h.i() === null ? "" : fmtWhen(props.times[h.i()!]!, props.step)}
            rows={h.i() === null ? [] : props.lines.map((l) => ({ label: l.label, color: l.color, value: l.values[h.i()!] === null ? "no data" : props.fmt(l.values[h.i()!]!) }))}
          />
        </div>
      </Show>
    </figure>
  );
}

/** One bar split into shares (100%): the outcomes of the turns. */
export function ShareBar(props: { label: string; parts: { key: string; label: string; color: string; value: number }[]; empty?: string }): JSX.Element {
  const [hi, setHi] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const total = () => props.parts.reduce((a, p) => a + p.value, 0);
  const sh = () => shares(props.parts.map((p) => p.value));
  const xs = () => {
    let acc = 0;
    return sh().map((v) => {
      const r = { x: acc, w: v * 100 };
      acc += v * 100;
      return r;
    });
  };
  const pct = (v: number) => `${Math.round((v / Math.max(total(), 1)) * 1000) / 10}%`;
  const mid = (i: number) => {
    const seg = xs()[i];
    return seg ? seg.x + seg.w / 2 : 50;
  };
  return (
    <figure class="sc-fig">
      <Show when={total() > 0} fallback={<Empty text={props.empty} />}>
        <div
          class="sc-share-wrap"
          onMouseMove={(e) => setPt(cursorPt(e))}
          onMouseLeave={() => {
            setHi(null);
            setPt(null);
          }}
        >
          <svg viewBox="0 0 100 9" preserveAspectRatio="none" class="sc-share" role="img" aria-label={`${props.label}: ${props.parts.filter((p) => p.value > 0).map((p) => `${p.label} ${pct(p.value)}`).join(", ")}`}>
            <For each={props.parts}>
              {(p, i) => (
                <Show when={p.value > 0}>
                  <rect
                    x={xs()[i()]!.x}
                    y="0"
                    width={xs()[i()]!.w}
                    height="9"
                    fill={p.color}
                    classList={{ "sc-hot-seg": hi() === i() }}
                    onMouseEnter={(e) => {
                      setHi(i());
                      setPt(cursorPt(e));
                    }}
                  />
                </Show>
              )}
            </For>
          </svg>
          <Show when={hi() !== null && props.parts[hi()!] && props.parts[hi()!]!.value > 0}>
            {(_) => {
              const idx = () => hi()!;
              const p = () => props.parts[idx()]!;
              const left = () => mid(idx());
              return (
                <div
                  class="sc-tip sc-tip-share"
                  role="status"
                  style={
                    pt()
                      ? cursorTipStyle(pt()!, 220, 36)
                      : {
                          left: `${left()}%`,
                          transform: left() > 55 ? "translateX(-88%)" : left() < 20 ? "translateX(-12%)" : "translateX(-50%)",
                        }
                  }
                >
                  <span class="sc-swatch" style={{ background: p().color }} /> {p().label}: <b>{p().value}</b> / {total()} ({pct(p().value)})
                </div>
              );
            }}
          </Show>
        </div>
        <ul class="sc-legend sc-legend-big">
          <For each={props.parts}>
            {(p, i) => (
              <li
                classList={{ "sc-zero": p.value === 0 }}
                data-hot={hi() === i() ? "" : undefined}
                onMouseEnter={(e) => {
                  if (p.value > 0) {
                    setHi(i());
                    setPt(cursorPt(e));
                  }
                }}
                onMouseMove={(e) => p.value > 0 && setPt(cursorPt(e))}
                onMouseLeave={() => {
                  setHi(null);
                  setPt(null);
                }}
              >
                <span class="sc-swatch" style={{ background: p.color }} /> {p.label} <b>{p.value}</b> <span class="sc-legend-extra">{pct(p.value)}</span>
              </li>
            )}
          </For>
        </ul>
      </Show>
    </figure>
  );
}

/** A horizontal bar list: name, bar, value. A flagged row is red; with onPick a row (but "other") opens something. */
export function BarList(props: {
  label: string;
  rows: { name: string; value: number; text: string; sub?: string; flagged?: boolean }[];
  color: string;
  empty?: string;
  onPick?: (name: string) => void;
  /** The name of the row picked last: marked, and found again (data-picked) when the page comes back. */
  picked?: string;
}): JSX.Element {
  const [hi, setHi] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const max = () => Math.max(1, ...props.rows.map((r) => r.value));
  const sum = () => props.rows.reduce((a, r) => a + r.value, 0);
  return (
    <Show when={props.rows.length > 0} fallback={<Empty text={props.empty} />}>
      <div
        class="sc-list-wrap"
        onMouseLeave={() => {
          setHi(null);
          setPt(null);
        }}
      >
        <ul class="sc-list" aria-label={props.label}>
          <For each={props.rows}>
            {(r, i) => {
              const pick = () => (props.onPick && r.name !== "other" ? () => props.onPick!(r.name) : undefined);
              return (
                <li
                  classList={{ "sc-flag": !!r.flagged, "sc-pick": !!pick(), "sc-picked": !!pick() && props.picked === r.name }}
                  data-hot={hi() === i() ? "" : undefined}
                  data-picked={pick() && props.picked === r.name ? "" : undefined}
                  aria-current={pick() && props.picked === r.name ? "true" : undefined}
                  tabindex={pick() ? 0 : undefined}
                  role={pick() ? "button" : undefined}
                  onMouseEnter={(e) => {
                    setHi(i());
                    setPt(cursorPt(e));
                  }}
                  onMouseMove={(e) => setPt(cursorPt(e))}
                  onFocus={() => {
                    setHi(i());
                    setPt(null);
                  }}
                  onBlur={() => setHi((cur) => (cur === i() ? null : cur))}
                  onClick={() => pick()?.()}
                  onKeyDown={(e) => {
                    const go = pick();
                    if (!go || (e.key !== "Enter" && e.key !== " ")) return;
                    e.preventDefault();
                    e.stopPropagation();
                    go();
                  }}
                >
                  <span class="sc-list-name">{r.name}</span>
                  <span class="sc-list-bar" aria-hidden="true">
                    <i style={{ width: `${Math.max((r.value / max()) * 100, r.value > 0 ? 1.5 : 0)}%`, background: r.flagged ? "var(--error)" : props.color }} />
                  </span>
                  <span class="sc-list-val">
                    {r.text}
                    <Show when={r.sub}>
                      <span class="sc-list-sub"> {r.sub}</span>
                    </Show>
                  </span>
                </li>
              );
            }}
          </For>
        </ul>
        <Show when={hi() !== null && props.rows[hi()!]}>
          {(_) => {
            const r = () => props.rows[hi()!]!;
            const share = () => (sum() > 0 ? `${Math.round((r().value / sum()) * 1000) / 10}%` : "");
            return (
              <div class="sc-tip sc-tip-list" role="status" style={pt() ? cursorTipStyle(pt()!, 260, 36) : undefined}>
                <span class="sc-swatch" style={{ background: r().flagged ? "var(--error)" : props.color }} /> <b>{r().name}</b>: {r().text}
                {r().sub ? ` · ${r().sub}` : ""}
                {share() ? ` (${share()})` : ""}
              </div>
            );
          }}
        </Show>
      </div>
    </Show>
  );
}
