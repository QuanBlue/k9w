// The small charts of the overview (OverviewView.tsx), drawn as the header draws its meters: the
// tiles of the strip (text, coloured only when they need a look), a usage gauge,
// the pod phase bar, health badges, the reason chips of block 1 and the columns of the last
// hour of block 4. Hand-written SVG and CSS coloured by theme variables; every chart has a label
// for screen readers and its numbers in text beside it, so none reads by colour alone. The
// geometry comes from the Statistics charts (stats/chart.ts).

import { createEffect, createSignal, For, Show, type JSX } from "solid-js";
import { Portal } from "solid-js/web";
import { cursorPt, cursorTipStyle, type CursorPt } from "../components/cursorTip";
import type { Kpi, Level, Part, ReasonCount } from "../overview";
import { ONLY_FAILING, SLOTS } from "../overview";
import { fmtCount, niceTicks, shares, stackColumns, type Box } from "../stats/chart";

const pct = (v: number) => `${Math.round(Math.min(Math.max(v, 0), 1) * 1000) / 10}%`;

/** A thin horizontal bar of a share (0..1); the text is beside it, in the caller. */
export function MiniBar(props: { share: number; level?: Level; class?: string }): JSX.Element {
  return (
    <span class={`ov-minibar ${props.class ?? ""}`} classList={{ [`lv-${props.level}`]: !!props.level }} aria-hidden="true">
      <i style={{ width: pct(props.share) }} />
    </span>
  );
}

/** The strip of tiles above the blocks. A click on a tile focuses the card that says more, with its preset; a double click opens its detail. */
export function KpiStrip(props: { items: Kpi[]; onPick: (k: Kpi) => void; onOpen?: (k: Kpi) => void }): JSX.Element {
  return (
    <ul class="ov-kpis" aria-label="Cluster at a glance">
      <For each={props.items}>
        {(k) => (
          <li
            class={`ov-kpi lv-${k.level}`}
            data-kpi={k.key}
            title={k.title}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.onPick(k)}
            onDblClick={() => props.onOpen?.(k)}
          >
            <span class="ov-kpi-label">{k.label}:</span>
            <span class="ov-kpi-value">{k.value}</span>
            <Show when={k.gauge !== undefined}>
              <MiniBar share={k.gauge!} level={k.level} class="ov-kpi-bar" />
            </Show>
            <span class="sr-only">{k.title}</span>
          </li>
        )}
      </For>
    </ul>
  );
}

/** Used against allocatable, with a tick at the requests when known. */
export function Gauge(props: { label: string; used: number; alloc: number; req?: number; text: string; level: Level }): JSX.Element {
  const [hover, setHover] = createSignal(false);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const share = () => (props.alloc > 0 ? props.used / props.alloc : 0);
  const req = () => (props.req !== undefined && props.alloc > 0 ? Math.min(props.req / props.alloc, 1) : undefined);
  return (
    <span
      class="ov-gauge"
      role="img"
      aria-label={`${props.label}: ${props.text}`}
      onMouseEnter={(e) => {
        setHover(true);
        setPt(cursorPt(e));
      }}
      onMouseMove={(e) => setPt(cursorPt(e))}
      onMouseLeave={() => {
        setHover(false);
        setPt(null);
      }}
    >
      <span class={`ov-gauge-bar lv-${props.level}`} aria-hidden="true">
        <i style={{ width: pct(share()) }} />
        <Show when={req() !== undefined}>
          <b class="ov-gauge-req" style={{ left: pct(req()!) }} />
        </Show>
      </span>
      <span class="ov-gauge-text" aria-hidden="true">
        {props.text}
      </span>
      <Show when={hover()}>
        <span class="ov-chart-tip" role="status" style={pt() ? cursorTipStyle(pt()!, 240, 36) : undefined}>
          {`${props.label}: ${props.text}${req() !== undefined ? ` · requests ${Math.round(req()! * 100)}%` : ""}`}
        </span>
      </Show>
    </span>
  );
}

/** One bar split into parts (the pods by phase), each part's number in the legend. */
export function StackBar(props: { label: string; parts: Part[] }): JSX.Element {
  const [hi, setHi] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const total = () => props.parts.reduce((a, p) => a + p.value, 0);
  const xs = () => {
    let acc = 0;
    return shares(props.parts.map((p) => p.value)).map((v) => {
      const r = { x: acc * 100, w: v * 100 };
      acc += v;
      return r;
    });
  };
  return (
    <span
      class="ov-stack"
      role="img"
      aria-label={`${props.label}: ${props.parts.map((p) => `${p.label} ${p.value}`).join(", ")}`}
      onMouseMove={(e) => setPt(cursorPt(e))}
      onMouseLeave={() => {
        setHi(null);
        setPt(null);
      }}
    >
      <svg class="ov-stack-bar" viewBox="0 0 100 6" preserveAspectRatio="none" aria-hidden="true">
        <For each={props.parts}>
          {(p, i) => (
            <Show when={p.value > 0}>
              <rect
                x={xs()[i()]!.x}
                y="0"
                width={xs()[i()]!.w}
                height="6"
                fill={p.color}
                data-hot={hi() === i() ? "" : undefined}
                onMouseEnter={(e) => {
                  setHi(i());
                  setPt(cursorPt(e));
                }}
              />
            </Show>
          )}
        </For>
      </svg>
      <span class="ov-legend" aria-hidden="true">
        <For each={props.parts}>
          {(p, i) => (
            <span
              classList={{ "ov-zero": p.value === 0 }}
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
              <i class="ov-swatch" style={{ background: p.color }} />
              {p.label} <b>{p.value}</b>
            </span>
          )}
        </For>
      </span>
      <Show when={hi() !== null && props.parts[hi()!] && props.parts[hi()!]!.value > 0}>
        {(_) => {
          const p = () => props.parts[hi()!]!;
          const share = () => `${Math.round((p().value / Math.max(total(), 1)) * 1000) / 10}%`;
          return (
            <span class="ov-chart-tip" role="status" style={pt() ? cursorTipStyle(pt()!, 220, 36) : undefined}>
              <i class="ov-swatch" style={{ background: p().color }} />
              {p().label}: <b>{p().value}</b> of {total()} ({share()})
            </span>
          );
        }}
      </Show>
    </span>
  );
}

export function Badges(props: { items: { label: string; level: Level }[] }): JSX.Element {
  return (
    <span class="ov-badges" role="list">
      <For each={props.items}>
        {(b) => (
          <span class={`ov-badge lv-${b.level}`} role="listitem">
            {b.label}
          </span>
        )}
      </For>
    </span>
  );
}

/** The counts by reason of block 1, as text with coloured numbers; a click (or c) shows that reason only. */
export function ReasonChips(props: { items: ReasonCount[]; active: string; onPick: (reason: string) => void; always?: boolean; failing?: number }): JSX.Element {
  const pick = (e: MouseEvent, reason: string) => {
    e.stopPropagation(); // not the click of the card around
    props.onPick(reason);
  };
  return (
    <Show when={props.items.length > 1 || props.active || (props.always && props.items.length > 0)}>
      <div class="ov-chips" role="toolbar" aria-label="Filter by reason (c)">
        <button type="button" class="ov-chip" classList={{ on: !props.active }} aria-pressed={!props.active} tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={(e) => pick(e, "")}>
          All <b>{props.items.reduce((n, r) => n + r.count, 0)}</b>
        </button>
        <Show when={props.failing}>
          <button
            type="button"
            class="ov-chip lv-crit"
            classList={{ on: props.active === ONLY_FAILING }}
            aria-pressed={props.active === ONLY_FAILING}
            tabindex="-1"
            data-reason={ONLY_FAILING}
            onMouseDown={(e) => e.preventDefault()}
            onClick={(e) => pick(e, props.active === ONLY_FAILING ? "" : ONLY_FAILING)}
          >
            Failing pods <b>{props.failing}</b>
          </button>
        </Show>
        <For each={props.items}>
          {(r) => (
            <button
              type="button"
              class={`ov-chip lv-${r.level}`}
              classList={{ on: props.active === r.reason }}
              aria-pressed={props.active === r.reason}
              tabindex="-1"
              data-reason={r.reason}
              onMouseDown={(e) => e.preventDefault()}
              onClick={(e) => pick(e, props.active === r.reason ? "" : r.reason)}
            >
              {r.reason} <b>{r.count}</b>
            </button>
          )}
        </For>
      </div>
    </Show>
  );
}

const BOX: Box = { w: 120, h: 22, l: 0, r: 0, t: 1, b: 1 };

/**
 * Columns of the last hour, 5 minutes each, the newest on the right; the total beside. `hi` is
 * the column under the pointer or the keyboard (a faint band, the bar brighter), `pinned` the one
 * the rows are filtered to; the Timeline around says what a column holds.
 */
export function Columns(props: { label: string; values: number[]; color: string; unit: string; hi?: number | null; pinned?: number; onHover?: (i: number | null) => void; onPick?: (i: number) => void }): JSX.Element {
  const total = () => props.values.reduce((a, b) => a + b, 0);
  const cols = () => stackColumns([props.values], props.values.length, niceTicks(Math.max(...props.values, 0), 2).max, BOX);
  return (
    <div class="ov-cols-chart">
      {/* In the chart's own colour: the two charts of the timeline tell apart at a glance. */}
      <span class="ov-cols-label" style={{ color: props.color }}>
        {props.label}
      </span>
      <svg class="ov-cols-svg" viewBox={`0 0 ${BOX.w} ${BOX.h}`} preserveAspectRatio="none" role="img" aria-label={`${props.label} per 5 minutes over the last hour, the oldest first: ${props.values.join(", ")}; ${total()} in all`}>
        <line class="ov-cols-base" x1="0" x2={BOX.w} y1={BOX.h - BOX.b} y2={BOX.h - BOX.b} />
        <For each={cols()}>
          {(c, i) => (
            <g class="ov-cols-slot" classList={{ hi: props.hi === i(), pinned: props.pinned === i() }} data-slot={i()}>
              <rect class="ov-cols-band" x={c.x} y="0" width={c.w} height={BOX.h} />
              <For each={c.segs}>{(s) => <rect class="ov-cols-bar" x={c.x} y={s.y} width={c.w} height={s.h} fill={props.color} />}</For>
              <rect
                class="ov-cols-hit"
                x={c.x}
                y="0"
                width={c.w}
                height={BOX.h}
                onMouseEnter={() => props.onHover?.(i())}
                onClick={(e) => {
                  e.stopPropagation(); // not the click of the card around
                  props.onPick?.(i());
                }}
              />
            </g>
          )}
        </For>
      </svg>
      <span class="ov-cols-total">
        <b>{fmtCount(total())}</b> {props.unit}
      </span>
    </div>
  );
}

/** The colours of the timeline's two charts: Warning events orange, changes blue. */
const WARN_COLOR = "var(--pending)";
const CHANGE_COLOR = "var(--std)";

/** The time axis under a chart of the timeline. */
function Axis(): JSX.Element {
  return (
    <div class="ov-cols-axis" aria-hidden="true">
      <span>60m ago</span>
      <span>now</span>
    </div>
  );
}

/** What the tooltip of a timeline slot says, line by line (OverviewView fills it from the report). */
export interface SlotInfo {
  window: string;
  /** head: a count ("5 warnings"); sub: one of what it holds, with its count at the right; hint: the last line, past a rule. */
  lines: { text: string; level?: Level; dim?: boolean; count?: string; head?: boolean; sub?: boolean; hint?: boolean }[];
}

/**
 * Block 4's chart: the Warning events and the changes per 5 minutes of the last hour. Hovering a
 * column (or the empty slot of one), or ←/→ while the chart has the focus, shows a themed
 * tooltip with the slot's time window, its counts and what happened most; a click filters the
 * rows to that slot (again: all). The tooltip lives on the body, fixed, so the card's overflow
 * never clips it, and is kept inside the window.
 */
export function Timeline(props: { warnings: number[] | null; changes: number[]; grow?: boolean; pinned: number; info: (i: number) => SlotInfo; onPick: (i: number) => void }): JSX.Element {
  const [hi, setHi] = createSignal<number | null>(null);
  const [kbd, setKbd] = createSignal(false);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  let box!: HTMLDivElement;
  let tip: HTMLDivElement | undefined;
  const at = () => hi() ?? (kbd() ? Math.max(props.pinned, 0) : null);
  const place = () => {
    const i = at();
    if (i === null || !tip) return;
    const w = tip.offsetWidth;
    const h = tip.offsetHeight;
    const p = pt();
    if (p) {
      const vw = typeof window !== "undefined" && window.innerWidth > 0 ? window.innerWidth : 1280;
      const vh = typeof window !== "undefined" && window.innerHeight > 0 ? window.innerHeight : 800;
      const left = p.x + 14 + w <= vw - 4 ? p.x + 14 : Math.max(4, p.x - 14 - w);
      const top = p.y - 12 - h >= 4 ? p.y - 12 - h : Math.min(vh - h - 4, p.y + 18);
      tip.style.left = `${Math.round(left)}px`;
      tip.style.top = `${Math.round(top)}px`;
      return;
    }
    const svg = box?.querySelector(".ov-cols-svg");
    if (!svg) return;
    const r = svg.getBoundingClientRect();
    const b = box.getBoundingClientRect();
    const x = r.left + ((i + 0.5) / SLOTS) * r.width;
    const left = Math.max(4, Math.min(window.innerWidth - w - 4, x - w / 2));
    // Above the chart when there is room, else below it.
    const top = b.top - h - 6 >= 4 ? b.top - h - 6 : Math.min(window.innerHeight - h - 4, b.bottom + 6);
    tip.style.left = `${Math.round(left)}px`;
    tip.style.top = `${Math.round(top)}px`;
  };
  createEffect(() => {
    if (at() === null) return;
    props.info(at()!); // re-place when the text changes
    queueMicrotask(place);
  });
  const key = (e: KeyboardEvent) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    e.stopPropagation(); // the chart's own keys, not the app's
    setPt(null);
    const cur = at() ?? (e.key === "ArrowLeft" ? SLOTS : -1);
    setKbd(true);
    setHi(Math.max(0, Math.min(SLOTS - 1, cur + (e.key === "ArrowLeft" ? -1 : 1))));
  };
  return (
    <div
      ref={box}
      class="ov-timeline"
      classList={{ "ov-timeline-grow": !!props.grow, "ov-timeline-side": !props.grow }}
      tabindex="0"
      aria-label="The last hour per 5 minutes: ← → move between the slots, a click shows the rows of one"
      onMouseLeave={() => {
        setPt(null);
        if (!kbd()) setHi(null);
      }}
      onMouseMove={(e) => {
        setKbd(false);
        const p = cursorPt(e);
        setPt(p);
        if (p) place();
      }}
      onMouseDown={(e) => {
        e.preventDefault();
        box.focus({ preventScroll: true }); // the arrows move from here on
      }}
      onBlur={() => {
        setKbd(false);
        setHi(null);
        setPt(null);
      }}
      on:keydown={key}
    >
      {/* In the card the two charts stack; in the full view, where the width is to spare, they sit
          side by side and taller, each with its own time axis. */}
      <Show
        when={!props.grow}
        fallback={
          <>
            <Show when={props.warnings}>{(w) => <Columns label="Warnings" values={w()} color={WARN_COLOR} unit="events" hi={at()} pinned={props.pinned} onHover={setHi} onPick={props.onPick} />}</Show>
            <Columns label="Changes" values={props.changes} color={CHANGE_COLOR} unit="changes" hi={at()} pinned={props.pinned} onHover={setHi} onPick={props.onPick} />
            <Axis />
          </>
        }
      >
        <Show when={props.warnings}>
          {(w) => (
            <div class="ov-tl-pane">
              <Columns label="Warnings" values={w()} color={WARN_COLOR} unit="events" hi={at()} pinned={props.pinned} onHover={setHi} onPick={props.onPick} />
              <Axis />
            </div>
          )}
        </Show>
        <div class="ov-tl-pane">
          <Columns label="Changes" values={props.changes} color={CHANGE_COLOR} unit="changes" hi={at()} pinned={props.pinned} onHover={setHi} onPick={props.onPick} />
          <Axis />
        </div>
      </Show>
      <Show when={at() !== null}>
        <Portal>
          <div ref={tip} class="ov-tip" role="tooltip" data-slot={at()}>
            <div class="ov-tip-when">{props.info(at()!).window}</div>
            <For each={props.info(at()!).lines}>
              {(l) => (
                <div class={`ov-tip-line lv-${l.level ?? "ok"}`} classList={{ "ov-tip-dim": !!l.dim, "ov-tip-head": !!l.head, "ov-tip-sub": !!l.sub, "ov-tip-hint": !!l.hint }}>
                  <span class="ov-tip-text">{l.text}</span>
                  <Show when={l.count}>
                    <span class="ov-tip-count">{l.count}</span>
                  </Show>
                </div>
              )}
            </For>
          </div>
        </Portal>
      </Show>
    </div>
  );
}
